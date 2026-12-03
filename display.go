package go5250

import (
	"encoding/binary"
	"fmt"
	"io"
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

func (p *displayParser) take(n int) ([]byte, error) {
	if n > len(p.data)-p.offset {
		return nil, fmt.Errorf("truncated 5250 command at payload offset %d: %w", p.offset, io.ErrUnexpectedEOF)
	}
	data := p.data[p.offset : p.offset+n]
	p.offset += n
	return data, nil
}

func (p *displayParser) unsupported(kind string, value byte) error {
	return fmt.Errorf("%w: %s 0x%02x at payload offset %d", ErrUnsupported5250Operation, kind, value, p.offset-1)
}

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
			p.screen.Row, p.screen.Col = 24, 80
			invited := p.screen.invited
			p.screen.resetState()
			p.screen.invited = invited
		case CmdWriteDisplay:
			p.screen.readPending = false
			p.screen.readCommand = 0
			if err := p.controls(); err != nil {
				return err
			}
			if err := p.writeDisplay(); err != nil {
				return err
			}
			p.screen.displayed = true
			p.displayWritten = true
		case CmdReadMDT, CmdReadInput:
			if err := p.controls(); err != nil {
				return err
			}
			if p.offset != len(p.data) {
				return fmt.Errorf("5250 read command must end the record")
			}
			p.screen.readPending = true
			p.screen.readCommand = command[1]
		default:
			return p.unsupported("command", command[1])
		}
	}
	return nil
}

func (p *displayParser) controls() error {
	cc, err := p.take(2)
	if err != nil {
		return err
	}
	// Only no field mutation, alarm, and keyboard unlock are supported.
	if cc[0] != 0 {
		return p.unsupported("control character 1", cc[0])
	}
	if cc[1]&^byte(0x18) != 0 {
		return p.unsupported("control character 2", cc[1])
	}
	return nil
}

func (p *displayParser) address(row, col byte) (int, error) {
	if row == 0 || col == 0 || int(row) > p.screen.Row || int(col) > p.screen.Col {
		return 0, fmt.Errorf("invalid 5250 address: row %d, column %d (%dx%d screen)", row, col, p.screen.Row, p.screen.Col)
	}
	return (int(row)-1)*p.screen.Col + int(col) - 1, nil
}

func (p *displayParser) put(b byte) error {
	s := p.screen
	text := rune(' ')
	attribute := byte(0)
	switch {
	case b == 0:
	case b&0xe0 == 0x20:
		attribute = b
	case b >= 0x40:
		text = charmap.CodePage037.DecodeByte(b)
		if unicode.IsControl(text) {
			return p.unsupported("display character", b)
		}
	default:
		return p.unsupported("display order", b)
	}
	s.buffer[s.address] = text
	s.attributes[s.address] = attribute
	s.address = (s.address + 1) % len(s.buffer)
	return nil
}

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
			for i := 0; i < count; i++ {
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
		Row: start/p.screen.Col + 1, Col: start%p.screen.Col + 1,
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
