// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package go5250

import (
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/encoding/charmap"
)

// Command layouts follow IBM 5494 Functions Reference, SC30-3533, chapter 15.
// This limited subset intentionally rejects commands it cannot render.
type displayParser struct {
	screen         *Screen
	data           []byte
	offset         int
	displayWritten bool
}

// take extracts the next n bytes from the display data, advancing the offset, or returns an error if insufficient data remains.
func (p *displayParser) take(n int) ([]byte, error) {
	if n > len(p.data)-p.offset {
		return nil, fmt.Errorf("truncated 5250 command at payload offset %d: %w", p.offset, io.ErrUnexpectedEOF)
	}
	data := p.data[p.offset : p.offset+n]
	p.offset += n
	return data, nil
}

// unsupported returns an error indicating that a particular 5250 operation is not supported.
func (p *displayParser) unsupported(kind string, value byte) error {
	return fmt.Errorf("%w: %s 0x%02x at payload offset %d", ErrUnsupported5250Operation, kind, value, p.offset-1)
}

// parse interprets the 5250 display data stream, updating the screen state according to the commands encountered.
func (p *displayParser) parse() error {
	for p.offset < len(p.data) {
		command, err := p.take(2)
		if err != nil {
			return err
		}
		if command[0] != CmdESC {
			return fmt.Errorf("expected 5250 escape at payload offset %d", p.offset-2)
		}
		switch command[1] {
		case CmdClearUnit:
			p.screen.row, p.screen.col = 24, 80
			invited := p.screen.invited
			p.screen.resetState()
			p.screen.invited = invited
		case CmdClearUnitAlternate:
			parameter, err := p.take(1)
			if err != nil {
				return err
			}
			if parameter[0] != 0 && parameter[0] != 0x80 {
				return p.unsupported("clear unit alternate parameter", parameter[0])
			}
			p.screen.row, p.screen.col = 27, 132
			invited := p.screen.invited
			p.screen.resetState()
			p.screen.invited = invited
		case CmdWriteDisplay:
			p.screen.readPending = false
			p.screen.readCommand = 0
			p.screen.clearErrorLine()
			if err := p.controls(); err != nil {
				return err
			}
			if err := p.writeDisplay(); err != nil {
				return err
			}
			p.screen.displayed = true
			p.displayWritten = true
		case CmdWriteError:
			if err := p.writeErrorLine(); err != nil {
				return err
			}
		case CmdReadMDT, CmdReadMDTAlternate, CmdReadInput:
			if err := p.controls(); err != nil {
				return err
			}
			if p.offset != len(p.data) {
				return fmt.Errorf("5250 read command must end the record")
			}
			p.screen.readPending = true
			p.screen.readCommand = command[1]
		case CmdWriteStructured:
			if err := p.writeStructuredField(); err != nil {
				return err
			}
		default:
			return p.unsupported("command", command[1])
		}
	}
	return nil
}

// controls parses the two control characters following a 5250 command and applies their effects to the screen state.
func (p *displayParser) controls() error {
	cc, err := p.take(2)
	if err != nil {
		return err
	}
	if cc[0]&^byte(0xe0) != 0 {
		return p.unsupported("control character 1", cc[0])
	}
	if cc[1]&0x08 != 0 {
		p.screen.keyboardUnlocked = true
	}
	p.applyFieldControl(cc[0])
	if cc[1]&^byte(0x7f) != 0 {
		return p.unsupported("control character 2", cc[1])
	}
	switch {
	case cc[1]&0x01 != 0:
		p.screen.messageWaiting = true
	case cc[1]&0x02 != 0:
		p.screen.messageWaiting = false
	}
	return nil
}

// applyFieldControl applies the effects of the first control character to all input fields on the screen.
func (p *displayParser) applyFieldControl(cc1 byte) {
	for i := range p.screen.inputFields {
		field := &p.screen.inputFields[i]
		nonBypass := !field.IsBypass()
		switch cc1 & 0xe0 {
		case 0x40:
			if nonBypass {
				field.locallyModified = false
			}
		case 0x60:
			field.locallyModified = false
		case 0x80:
			if nonBypass && field.locallyModified {
				p.clearFieldValue(field)
			}
		case 0xa0:
			if nonBypass {
				p.clearFieldValue(field)
				field.locallyModified = false
			}
		case 0xc0:
			if nonBypass && field.locallyModified {
				p.clearFieldValue(field)
			}
			if nonBypass {
				field.locallyModified = false
			}
		case 0xe0:
			field.locallyModified = false
			if nonBypass {
				p.clearFieldValue(field)
			}
		}
	}
}

// clearFieldValue clears the input value of the specified field and updates the screen buffer accordingly.
func (p *displayParser) clearFieldValue(field *Field) {
	start := (field.Row-1)*p.screen.col + field.Col - 1
	for i := start; i < start+field.Length; i++ {
		p.screen.buffer[i] = ' '
	}
	field.inputValue = strings.Repeat(" ", field.Length)
}

// writeStructuredField parses and processes a 5250 structured field from the input data.
func (p *displayParser) writeStructuredField() error {
	length, err := p.take(2)
	if err != nil {
		return err
	}
	size := int(binary.BigEndian.Uint16(length))
	if size < 2 {
		return fmt.Errorf("invalid 5250 structured field length %d", size)
	}
	data, err := p.take(size - 2)
	if err != nil {
		return err
	}
	if len(data) < 2 {
		return fmt.Errorf("truncated 5250 structured field")
	}
	if data[0] == 0xd9 && data[1] == 0x70 {
		p.screen.queryPending = true
		return nil
	}
	return p.unsupported("structured field class", data[0])
}

// address calculates the linear buffer address corresponding to the given row and column on the screen.
func (p *displayParser) address(row, col byte) (int, error) {
	if row == 0 || col == 0 || int(row) > p.screen.row || int(col) > p.screen.col {
		return 0, fmt.Errorf("invalid 5250 address: row %d, column %d (%dx%d screen)", row, col, p.screen.row, p.screen.col)
	}
	return (int(row)-1)*p.screen.col + int(col) - 1, nil
}

// put writes a single byte to the current screen address, interpreting it as either a display character or an attribute.
func (p *displayParser) put(b byte) error {
	text, attribute, err := decodeDisplayByte(b)
	if err != nil {
		return fmt.Errorf("display byte at payload offset %d: %w", p.offset-1, err)
	}
	s := p.screen
	s.buffer[s.address] = text
	s.attributes[s.address] = attribute
	s.address = (s.address + 1) % len(s.buffer)
	return nil
}

// decodeDisplayByte interprets a single byte from the 5250 display data, returning the corresponding text character and attribute.
func decodeDisplayByte(b byte) (text rune, attribute byte, err error) {
	text = rune(' ')
	switch {
	case b == 0:
	case b&0xe0 == 0x20:
		attribute = b
	case b >= 0x40:
		text = charmap.CodePage037.DecodeByte(b)
		if unicode.IsControl(text) {
			return 0, 0, fmt.Errorf("%w: display character 0x%02x",
				ErrUnsupported5250Operation, b)
		}
	default:
		return 0, 0, fmt.Errorf("%w: display byte 0x%02x", ErrUnsupported5250Operation, b)
	}
	return text, attribute, nil
}

// writeErrorLine reads a line of display data from the payload and stores it as the error line on the screen.
func (p *displayParser) writeErrorLine() error {
	data, err := p.take(p.screen.col)
	if err != nil {
		return err
	}
	line := make([]rune, len(data))
	attributes := make([]byte, len(data))
	for i, b := range data {
		text, attribute, err := decodeDisplayByte(b)
		if err != nil {
			return fmt.Errorf("5250 write error at payload offset %d: %w",
				p.offset-len(data)+i, err)
		}
		line[i] = text
		attributes[i] = attribute
	}
	p.screen.errorLine = line
	p.screen.errorAttributes = attributes
	return nil
}

// writeDisplay processes the 5250 display orders and characters, updating the screen buffer accordingly.
func (p *displayParser) writeDisplay() error {
	for p.offset < len(p.data) && p.data[p.offset] != CmdESC {
		order, err := p.take(1)
		if err != nil {
			return err
		}
		switch order[0] {
		case OCStartHeader:
			length, err := p.take(1)
			if err != nil {
				return err
			}
			if length[0] > 7 {
				return fmt.Errorf("invalid 5250 header length %d", length[0])
			}
			header, err := p.take(int(length[0]))
			if err != nil {
				return err
			}
			p.screen.headerData = append([]byte(nil), header...)
			p.screen.inputFields = nil
		case OCSetBufferAddress:
			position, err := p.take(2)
			if err != nil {
				return err
			}
			address, err := p.address(position[0], position[1])
			if err != nil {
				return err
			}
			p.screen.address = address
		case OCInsertCursor, OCMoveCursor:
			position, err := p.take(2)
			if err != nil {
				return err
			}
			cursor, err := p.address(position[0], position[1])
			if err != nil {
				return err
			}
			p.screen.cursor = cursor
		case OCEraseAddress:
			if err := p.eraseToAddress(); err != nil {
				return err
			}
		case OCWriteDisplayField:
			if err := p.writeDisplayField(); err != nil {
				return err
			}
		case OCRepeatAddress:
			repeat, err := p.take(3)
			if err != nil {
				return err
			}
			end, err := p.address(repeat[0], repeat[1])
			if err != nil {
				return err
			}
			if end < p.screen.address {
				return fmt.Errorf("5250 repeat address precedes current address")
			}
			count := end - p.screen.address + 1
			for range count {
				if err := p.put(repeat[2]); err != nil {
					return err
				}
			}
		case OCStartField:
			if err := p.startField(); err != nil {
				return err
			}
		default:
			if err := p.put(order[0]); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeDisplayField parses and processes a 5250 write display field order, updating the screen buffer and attributes accordingly.
func (p *displayParser) writeDisplayField() error {
	lengthBytes, err := p.take(2)
	if err != nil {
		return err
	}
	length := int(binary.BigEndian.Uint16(lengthBytes))
	if length < 4 {
		return fmt.Errorf("invalid 5250 write display field length %d", length)
	}
	data, err := p.take(length - 2)
	if err != nil {
		return err
	}
	if data[0] != 0xd9 {
		return fmt.Errorf("%w: write display field class 0x%02x", ErrUnsupported5250Operation, data[0])
	}
	if data[1] != 0x51 {
		return fmt.Errorf("%w: write display field type 0x%02x", ErrUnsupported5250Operation, data[1])
	}
	// Create Window is GUI presentation metadata. The screen image and fields
	// are still carried by the surrounding display orders.
	if len(data) < 7 {
		return fmt.Errorf("invalid 5250 create window field length %d", length)
	}
	return nil
}

// eraseToAddress erases the screen content from the current address up to the specified address, applying the given attributes.
func (p *displayParser) eraseToAddress() error {
	position, err := p.take(2)
	if err != nil {
		return err
	}
	end, err := p.address(position[0], position[1])
	if err != nil {
		return err
	}
	if end < p.screen.address {
		return fmt.Errorf("5250 erase address precedes current address")
	}
	length, err := p.take(1)
	if err != nil {
		return err
	}
	if length[0] < 2 || length[0] > 5 {
		return fmt.Errorf("invalid 5250 erase attribute length %d", length[0])
	}
	attributes, err := p.take(int(length[0]) - 1)
	if err != nil {
		return err
	}
	eraseAll := slices.Contains(attributes, 0xff)
	if !eraseAll {
		return fmt.Errorf("%w: selective erase attributes", ErrUnsupported5250Operation)
	}
	for i := p.screen.address; i <= end; i++ {
		p.screen.buffer[i] = ' '
		p.screen.attributes[i] = 0
	}
	p.screen.address = (end + 1) % len(p.screen.buffer)
	return nil
}

// startField parses and processes a 5250 start field order, setting up the field attributes and input properties on the screen.
func (p *displayParser) startField() error {
	first, err := p.take(1)
	if err != nil {
		return err
	}
	attribute := first[0]
	inputFormat := FieldFormat1(first[0])
	input := inputFormat.IsInput()
	var format1, format2 byte
	var controlWords []FieldControlWord
	if input {
		format1 = first[0]
		format, err := p.take(1)
		if err != nil {
			return err
		}
		format2 = format[0]
		for {
			next, err := p.take(1)
			if err != nil {
				return err
			}
			attribute = next[0]
			if DisplayAttribute(attribute).Valid() {
				break
			}
			selector := FieldControlWordSelector(attribute)
			if !selector.Valid() {
				return p.unsupported("field control word", attribute)
			}
			value, err := p.take(1)
			if err != nil {
				return err
			}
			controlWords = append(controlWords, FieldControlWord{
				Selector: selector,
				Value:    value[0],
			})
		}
	} else if !DisplayAttribute(attribute).Valid() {
		return p.unsupported("field format", first[0])
	}
	lengthBytes, err := p.take(2)
	if err != nil {
		return err
	}
	length := int(binary.BigEndian.Uint16(lengthBytes))
	start := p.screen.address + 1
	if length == 0 || start >= len(p.screen.buffer) || length > len(p.screen.buffer)-start ||
		(input && length >= len(p.screen.buffer)-1) {
		return fmt.Errorf("invalid 5250 field length %d at address %d", length, start)
	}
	if err := p.put(attribute); err != nil {
		return err
	}
	if !input {
		return nil
	}
	field := Field{
		Row: start/p.screen.col + 1, Col: start%p.screen.col + 1,
		Format1: format1, Format2: format2, Attrib: attribute, Length: length,
		ControlWords: controlWords,
	}
	replaced := false
	for i, existing := range p.screen.inputFields {
		if existing.Row == field.Row && existing.Col == field.Col {
			field.locallyModified = existing.locallyModified
			field.inputValue = existing.inputValue
			p.screen.inputFields[i] = field
			replaced = true
			break
		}
	}
	if !replaced {
		if len(p.screen.inputFields) >= 256 {
			return fmt.Errorf("5250 screen exceeds 256 input fields")
		}
		p.screen.inputFields = append(p.screen.inputFields, field)
	}
	// Input fields have a normal attribute immediately after their data.
	end := (start + length) % len(p.screen.buffer)
	p.screen.buffer[end] = ' '
	p.screen.attributes[end] = 0x20
	return nil
}
