// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package go5250

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"

	"golang.org/x/text/encoding/charmap"
)

const (
	savedStateVersion   = 1
	maxSavedFieldCount  = 256
	maxControlWordCount = 32
	// The unescaped GDS header is 10 bytes and the save envelope is 2.
	maxSavedStateSize = maxRecordSize - 12
)

// RFC 1205 section 4.3 does not specify the screen-image representation.
// This versioned, checksummed format is specific to go5250; restore expects
// the server to return the image produced by this client.
var savedStateMagic = [5]byte{'G', '5', '2', '5', 'S'}

func encodeSavedState(state screenState) ([]byte, error) {
	size := state.Row * state.Col
	if (state.Row != 24 || state.Col != 80) && (state.Row != 27 || state.Col != 132) ||
		size != len(state.Buffer) || size != len(state.Attributes) {
		return nil, fmt.Errorf("invalid saved screen dimensions %dx%d", state.Row, state.Col)
	}
	if state.Address < 0 || state.Address >= size || state.Cursor < 0 || state.Cursor >= size {
		return nil, fmt.Errorf("invalid saved screen address or cursor")
	}
	if len(state.InputFields) > maxSavedFieldCount {
		return nil, fmt.Errorf("saved screen has %d fields, maximum is %d", len(state.InputFields), maxSavedFieldCount)
	}
	if len(state.HeaderData) > 0xffff {
		return nil, fmt.Errorf("saved screen header is %d bytes, maximum is %d", len(state.HeaderData), 0xffff)
	}
	switch state.ReadCommand {
	case 0, CmdReadMDT, CmdReadMDTAlternate, CmdReadInput:
	default:
		return nil, fmt.Errorf("invalid saved read command 0x%02x", state.ReadCommand)
	}
	screen, err := encodeScreenBytes(state.Buffer)
	if err != nil {
		return nil, fmt.Errorf("encode saved screen characters: %w", err)
	}
	encodedScreen := compressSavedBytes(screen)
	encodedAttributes := compressSavedBytes(state.Attributes)

	data := make([]byte, 0, len(encodedScreen)+len(encodedAttributes)+128)
	data = append(data, savedStateMagic[:]...)
	data = append(data, savedStateVersion)
	data = binary.BigEndian.AppendUint16(data, uint16(state.Row))
	data = binary.BigEndian.AppendUint16(data, uint16(state.Col))
	data = binary.BigEndian.AppendUint16(data, uint16(state.Address))
	data = binary.BigEndian.AppendUint16(data, uint16(state.Cursor))
	var flags byte
	if state.Displayed {
		flags |= 1
	}
	if state.ReadPending {
		flags |= 1 << 1
	}
	if state.Invited {
		flags |= 1 << 2
	}
	if state.KeyboardUnlocked {
		flags |= 1 << 3
	}
	data = append(data, flags, state.ReadCommand)
	data = binary.BigEndian.AppendUint32(data, uint32(len(encodedScreen)))
	data = append(data, encodedScreen...)
	data = binary.BigEndian.AppendUint32(data, uint32(len(encodedAttributes)))
	data = append(data, encodedAttributes...)
	data = binary.BigEndian.AppendUint16(data, uint16(len(state.HeaderData)))
	data = append(data, state.HeaderData...)
	data = binary.BigEndian.AppendUint16(data, uint16(len(state.InputFields)))
	for _, field := range state.InputFields {
		if err := appendSavedField(&data, field, state.Row, state.Col); err != nil {
			return nil, err
		}
	}
	data = binary.BigEndian.AppendUint32(data, crc32.ChecksumIEEE(data))
	if len(data) > maxSavedStateSize {
		return nil, fmt.Errorf("saved screen state is %d bytes, maximum is %d", len(data), maxSavedStateSize)
	}
	return data, nil
}

func decodeSavedState(data []byte) (screenState, error) {
	const checksumSize = 4
	if len(data) < len(savedStateMagic)+1+checksumSize {
		return screenState{}, io.ErrUnexpectedEOF
	}
	body, checksum := data[:len(data)-checksumSize], data[len(data)-checksumSize:]
	if crc32.ChecksumIEEE(body) != binary.BigEndian.Uint32(checksum) {
		return screenState{}, fmt.Errorf("saved screen checksum mismatch")
	}
	reader := savedStateReader{data: body}
	magic, err := reader.take(len(savedStateMagic))
	if err != nil {
		return screenState{}, err
	}
	if !bytes.Equal(magic, savedStateMagic[:]) {
		return screenState{}, fmt.Errorf("invalid saved screen marker")
	}
	version, err := reader.byte()
	if err != nil {
		return screenState{}, err
	}
	if version != savedStateVersion {
		return screenState{}, fmt.Errorf("unsupported saved screen version %d", version)
	}
	row, err := reader.uint16()
	if err != nil {
		return screenState{}, err
	}
	col, err := reader.uint16()
	if err != nil {
		return screenState{}, err
	}
	if (row != 24 || col != 80) && (row != 27 || col != 132) {
		return screenState{}, fmt.Errorf("invalid saved screen dimensions %dx%d", row, col)
	}
	address, err := reader.uint16()
	if err != nil {
		return screenState{}, err
	}
	cursor, err := reader.uint16()
	if err != nil {
		return screenState{}, err
	}
	flags, err := reader.byte()
	if err != nil {
		return screenState{}, err
	}
	if flags&^byte(0x0f) != 0 {
		return screenState{}, fmt.Errorf("invalid saved screen flags 0x%02x", flags)
	}
	readCommand, err := reader.byte()
	if err != nil {
		return screenState{}, err
	}
	switch readCommand {
	case 0, CmdReadMDT, CmdReadMDTAlternate, CmdReadInput:
	default:
		return screenState{}, fmt.Errorf("invalid saved read command 0x%02x", readCommand)
	}
	size := int(row) * int(col)
	if int(address) >= size || int(cursor) >= size {
		return screenState{}, fmt.Errorf("invalid saved screen address or cursor")
	}
	screenData, err := reader.sizedBytes()
	if err != nil {
		return screenState{}, fmt.Errorf("saved screen character data: %w", err)
	}
	screen, err := decompressSavedBytes(screenData, size)
	if err != nil {
		return screenState{}, fmt.Errorf("saved screen character data: %w", err)
	}
	buffer, err := decodeScreenBytes(screen)
	if err != nil {
		return screenState{}, fmt.Errorf("saved screen character data: %w", err)
	}
	attributeData, err := reader.sizedBytes()
	if err != nil {
		return screenState{}, fmt.Errorf("saved screen attributes: %w", err)
	}
	attributes, err := decompressSavedBytes(attributeData, size)
	if err != nil {
		return screenState{}, fmt.Errorf("saved screen attributes: %w", err)
	}
	headerData, err := reader.shortBytes()
	if err != nil {
		return screenState{}, fmt.Errorf("saved screen header: %w", err)
	}
	fieldCount, err := reader.uint16()
	if err != nil {
		return screenState{}, err
	}
	if fieldCount > maxSavedFieldCount {
		return screenState{}, fmt.Errorf("saved screen has %d fields, maximum is %d", fieldCount, maxSavedFieldCount)
	}
	var fields []Field
	if fieldCount != 0 {
		fields = make([]Field, int(fieldCount))
		for i := range fields {
			field, err := reader.field(int(row), int(col))
			if err != nil {
				return screenState{}, fmt.Errorf("saved screen field %d: %w", i, err)
			}
			fields[i] = field
		}
	}
	if reader.remaining() != 0 {
		return screenState{}, fmt.Errorf("saved screen has %d trailing bytes", reader.remaining())
	}
	return screenState{
		Row:              int(row),
		Col:              int(col),
		Buffer:           buffer,
		Attributes:       attributes,
		HeaderData:       headerData,
		Address:          int(address),
		Cursor:           int(cursor),
		Displayed:        flags&1 != 0,
		ReadPending:      flags&(1<<1) != 0,
		Invited:          flags&(1<<2) != 0,
		ReadCommand:      readCommand,
		KeyboardUnlocked: flags&(1<<3) != 0,
		InputFields:      fields,
	}, nil
}

func encodeScreenBytes(buffer []rune) ([]byte, error) {
	return EncodeEBCDIC(string(buffer))
}

func decodeScreenBytes(data []byte) ([]rune, error) {
	decoded, err := charmap.CodePage037.NewDecoder().Bytes(data)
	if err != nil {
		return nil, err
	}
	return []rune(string(decoded)), nil
}

// compressSavedBytes encodes literals as length + bytes and repeated runs as
// 00 + count + byte. This is part of go5250's format, not a 5250 order.
func compressSavedBytes(data []byte) []byte {
	out := make([]byte, 0, len(data))
	for offset := 0; offset < len(data); {
		run := 1
		for offset+run < len(data) && data[offset+run] == data[offset] && run < 255 {
			run++
		}
		if run >= 3 {
			out = append(out, 0, byte(run), data[offset])
			offset += run
			continue
		}
		start := offset
		offset += run
		for offset < len(data) && offset-start < 255 {
			next := 1
			for offset+next < len(data) && data[offset+next] == data[offset] && next < 255 {
				next++
			}
			if next >= 3 {
				break
			}
			if remaining := 255 - (offset - start); next > remaining {
				offset += remaining
				break
			}
			offset += next
		}
		out = append(out, byte(offset-start))
		out = append(out, data[start:offset]...)
	}
	return out
}

func decompressSavedBytes(data []byte, expected int) ([]byte, error) {
	out := make([]byte, 0, expected)
	for offset := 0; offset < len(data); {
		count := int(data[offset])
		offset++
		if count == 0 {
			if len(data)-offset < 2 {
				return nil, io.ErrUnexpectedEOF
			}
			count = int(data[offset])
			value := data[offset+1]
			offset += 2
			if count < 3 {
				return nil, fmt.Errorf("invalid repeated-byte count %d", count)
			}
			if len(out)+count > expected {
				return nil, fmt.Errorf("decompressed size exceeds %d bytes", expected)
			}
			out = append(out, bytes.Repeat([]byte{value}, count)...)
			continue
		}
		if len(data)-offset < count {
			return nil, io.ErrUnexpectedEOF
		}
		if len(out)+count > expected {
			return nil, fmt.Errorf("decompressed size exceeds %d bytes", expected)
		}
		out = append(out, data[offset:offset+count]...)
		offset += count
	}
	if len(out) != expected {
		return nil, fmt.Errorf("decompressed size %d, want %d", len(out), expected)
	}
	return out, nil
}

func appendSavedField(data *[]byte, field Field, rows, cols int) error {
	if field.Row < 1 || field.Row > rows || field.Col < 1 || field.Col > cols ||
		field.Length <= 0 || field.Length > rows*cols {
		return fmt.Errorf("invalid saved field at row %d column %d length %d", field.Row, field.Col, field.Length)
	}
	start := (field.Row-1)*cols + field.Col - 1
	if start+field.Length > rows*cols {
		return fmt.Errorf("saved field at row %d column %d exceeds screen bounds", field.Row, field.Col)
	}
	if len(field.ControlWords) > maxControlWordCount {
		return fmt.Errorf("saved field has %d control words, maximum is %d", len(field.ControlWords), maxControlWordCount)
	}
	value := []byte(field.Value)
	inputValue := []byte(field.inputValue)
	if len(value) > 0xffff || len(inputValue) > 0xffff {
		return fmt.Errorf("saved field value is too large")
	}
	*data = binary.BigEndian.AppendUint16(*data, uint16(field.Row))
	*data = binary.BigEndian.AppendUint16(*data, uint16(field.Col))
	*data = append(*data, field.Format1, field.Format2, field.Attrib)
	*data = binary.BigEndian.AppendUint16(*data, uint16(field.Length))
	if field.locallyModified {
		*data = append(*data, 1)
	} else {
		*data = append(*data, 0)
	}
	*data = append(*data, byte(len(field.ControlWords)))
	for _, word := range field.ControlWords {
		*data = append(*data, byte(word.Selector), word.Value)
	}
	*data = binary.BigEndian.AppendUint16(*data, uint16(len(value)))
	*data = append(*data, value...)
	*data = binary.BigEndian.AppendUint16(*data, uint16(len(inputValue)))
	*data = append(*data, inputValue...)
	return nil
}

type savedStateReader struct {
	data   []byte
	offset int
}

func (r *savedStateReader) remaining() int {
	return len(r.data) - r.offset
}

func (r *savedStateReader) take(size int) ([]byte, error) {
	if size < 0 || size > r.remaining() {
		return nil, io.ErrUnexpectedEOF
	}
	value := r.data[r.offset : r.offset+size]
	r.offset += size
	return value, nil
}

func (r *savedStateReader) byte() (byte, error) {
	value, err := r.take(1)
	if err != nil {
		return 0, err
	}
	return value[0], nil
}

func (r *savedStateReader) uint16() (uint16, error) {
	value, err := r.take(2)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(value), nil
}

func (r *savedStateReader) sizedBytes() ([]byte, error) {
	value, err := r.take(4)
	if err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(value)
	return r.take(int(size))
}

func (r *savedStateReader) shortBytes() ([]byte, error) {
	size, err := r.uint16()
	if err != nil {
		return nil, err
	}
	if size == 0 {
		return nil, nil
	}
	return r.take(int(size))
}

func (r *savedStateReader) field(rows, cols int) (Field, error) {
	row, err := r.uint16()
	if err != nil {
		return Field{}, err
	}
	col, err := r.uint16()
	if err != nil {
		return Field{}, err
	}
	format, err := r.take(3)
	if err != nil {
		return Field{}, err
	}
	length, err := r.uint16()
	if err != nil {
		return Field{}, err
	}
	modified, err := r.byte()
	if err != nil {
		return Field{}, err
	}
	if modified > 1 {
		return Field{}, fmt.Errorf("invalid modified flag %d", modified)
	}
	controlCount, err := r.byte()
	if err != nil {
		return Field{}, err
	}
	if int(controlCount) > maxControlWordCount {
		return Field{}, fmt.Errorf("field has %d control words, maximum is %d", controlCount, maxControlWordCount)
	}
	controlData, err := r.take(int(controlCount) * 2)
	if err != nil {
		return Field{}, err
	}
	var controlWords []FieldControlWord
	if controlCount != 0 {
		controlWords = make([]FieldControlWord, controlCount)
		for i := range controlWords {
			controlWords[i] = FieldControlWord{
				Selector: FieldControlWordSelector(controlData[i*2]),
				Value:    controlData[i*2+1],
			}
		}
	}
	value, err := r.shortBytes()
	if err != nil {
		return Field{}, err
	}
	inputValue, err := r.shortBytes()
	if err != nil {
		return Field{}, err
	}
	field := Field{
		Row:             int(row),
		Col:             int(col),
		Format1:         format[0],
		Format2:         format[1],
		Attrib:          format[2],
		Length:          int(length),
		Value:           string(value),
		ControlWords:    controlWords,
		locallyModified: modified != 0,
		inputValue:      string(inputValue),
	}
	start := (field.Row-1)*cols + field.Col - 1
	if field.Row < 1 || field.Row > rows || field.Col < 1 || field.Col > cols ||
		field.Length <= 0 || start < 0 || start+field.Length > rows*cols {
		return Field{}, fmt.Errorf("invalid field bounds row %d column %d length %d", field.Row, field.Col, field.Length)
	}
	return field, nil
}
