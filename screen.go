// Copyright 2023 Cory Lutton
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//  http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package go5250

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

// AIDKeys maps 5250 AID key names to their protocol codes.
var AIDKeys = map[string]byte{
	"CLEAR":      0xBD,
	"ENTER":      0xF1,
	"HELP":       0xF3,
	"ROLL_UP":    0xF4,
	"ROLL_DOWN":  0xF5,
	"ROLL_LEFT":  0xD9,
	"ROLL_RIGHT": 0xDA,
	"PRINT":      0xF6,
	"F1":         0x31,
	"F2":         0x32,
	"F3":         0x33,
	"F4":         0x34,
	"F5":         0x35,
	"F6":         0x36,
	"F7":         0x37,
	"F8":         0x38,
	"F9":         0x39,
	"F10":        0x3A,
	"F11":        0x3B,
	"F12":        0x3C,
	"F13":        0xB1,
	"F14":        0xB2,
	"F15":        0xB3,
	"F16":        0xB4,
	"F17":        0xB5,
	"F18":        0xB6,
	"F19":        0xB7,
	"F20":        0xB8,
	"F21":        0xB9,
	"F22":        0xBA,
	"F23":        0xBB,
	"F24":        0xBC,
}

const (
	OPNone          = 0x00
	OPInvite        = 0x01
	OPOutput        = 0x02
	OPPutGet        = 0x03
	OPSave          = 0x04
	OPRestore       = 0x05
	OPReadImmediate = 0x06
	OPReserved1     = 0x07
	OPReadScreen    = 0x08
	OPReserved2     = 0x09
	OPCancelInvite  = 0x0A
	OPMessageOn     = 0x0B
	OPMessageOff    = 0x0C

	CmdESC                 = 0x04
	CmdClearFormat         = 0x50
	CmdClearUnit           = 0x40
	CmdWriteDisplay        = 0x11
	CmdReadMDT             = 0x52
	CmdSaveImmediate       = 0x02
	CmdReadImmediate       = 0x72
	CmdReadInput           = 0x42
	CmdReadScreenImmediate = 0x62
	CmdRoll                = 0x23
	CmdWriteError          = 0x21
	CmdWriteStructured     = 0xF3

	OCSetBufferAddress  = 0x11
	OCInsertCursor      = 0x13
	OCMoveCursor        = 0x14
	OCRepeatAddress     = 0x02
	OCEraseAddress      = 0x03
	OCStartHeader       = 0x01
	OCTransparentData   = 0x10
	OCWriteAttribute    = 0x12
	OCStartField        = 0x1D
	OCWriteDisplayField = 0x15
	OCClearAlternate    = 0x20
)

var ErrAIDSendNotImplemented = errors.New("5250 AID key sending is not implemented")

// Screen represents a 5250 terminal screen.
type Screen struct {
	Host       string
	Port       int
	Row        int
	Col        int
	Fields     []Field
	Indicators []string

	buffer     []rune
	connection *Connection
}

// NewScreen creates an unconnected screen with 27-by-132 dimensions.
func NewScreen(host string, port int) *Screen {
	s := &Screen{Host: host, Port: port, Row: 27, Col: 132}
	s.reset()
	return s
}

// Connect opens a Telnet connection and attempts to process the first record.
// Display operations are currently unsupported.
func (s *Screen) Connect() error {
	if s.connection != nil {
		return errors.New("5250 screen is already connected")
	}
	conn, err := Dial(s.Host, s.Port)
	if err != nil {
		return err
	}
	s.connection = conn
	s.reset()
	if err := s.load(); err != nil {
		_ = conn.Close()
		s.connection = nil
		s.reset()
		return err
	}
	return nil
}

// Disconnect closes the connection and clears the local screen state.
func (s *Screen) Disconnect() error {
	var err error
	if s.connection != nil {
		err = s.connection.Close()
		s.connection = nil
	}
	s.reset()
	return err
}

// Read returns the entire screen as rows separated by newlines.
func (s *Screen) Read() string {
	var out strings.Builder
	for row := 0; row < s.Row; row++ {
		start := row * s.Col
		out.WriteString(string(s.buffer[start : start+s.Col]))
		out.WriteByte('\n')
	}
	return out.String()
}

// ReadRange returns length characters starting at the zero-based screen
// position row, col.
func (s *Screen) ReadRange(row, col, length int) string {
	if row < 0 || col < 0 || length <= 0 || row >= s.Row || col >= s.Col {
		return ""
	}
	start := row*s.Col + col
	end := start + length
	if end < start || end > len(s.buffer) {
		end = len(s.buffer)
	}
	return string(s.buffer[start:end])
}

// Send reports that AID transmission is not yet implemented.
func (s *Screen) Send(aidKey byte) error {
	for _, key := range AIDKeys {
		if key == aidKey {
			return ErrAIDSendNotImplemented
		}
	}
	return fmt.Errorf("unknown 5250 AID key 0x%02x", aidKey)
}

// Write updates the local screen buffer at a zero-based position.
func (s *Screen) Write(row, col int, data string) error {
	if row < 0 || col < 0 || row >= s.Row || col >= s.Col {
		return fmt.Errorf("screen position out of range: row %d, column %d", row, col)
	}
	start := row*s.Col + col
	text := []rune(data)
	if start+len(text) > len(s.buffer) {
		return fmt.Errorf("write extends beyond screen buffer")
	}
	copy(s.buffer[start:], text)
	return nil
}

// Parse5250 validates an unescaped GDS record. Display operations are not yet
// implemented and return ErrUnsupported5250Operation.
func (s *Screen) Parse5250(data []byte) error {
	gds, payload, err := DecodeGDS(data)
	if err != nil {
		return err
	}
	if gds.OpCode == OPNone && gds.Flags == 0 && len(payload) == 0 {
		return nil
	}
	return fmt.Errorf("%w: opcode 0x%02x, flags 0x%04x, payload %d bytes", ErrUnsupported5250Operation, gds.OpCode, gds.Flags, len(payload))
}

// EncodeEBCDIC converts UTF-8 text to IBM code page 037.
func EncodeEBCDIC(data string) ([]byte, error) {
	encoded, err := charmap.CodePage037.NewEncoder().Bytes([]byte(data))
	if err != nil {
		return nil, fmt.Errorf("encode EBCDIC text: %w", err)
	}
	return encoded, nil
}

func (s *Screen) load() error {
	if s.connection == nil {
		return errConnectionClosed
	}
	data, err := s.connection.ReadRecord()
	if err != nil {
		return fmt.Errorf("read 5250 screen: %w", err)
	}
	if err := s.Parse5250(data); err != nil {
		return fmt.Errorf("parse 5250 screen: %w", err)
	}
	return nil
}

func (s *Screen) reset() {
	s.Fields = nil
	s.Indicators = nil
	s.resetBuffer()
}

func (s *Screen) resetBuffer() {
	s.buffer = make([]rune, s.Row*s.Col)
	for i := range s.buffer {
		s.buffer[i] = ' '
	}
}
