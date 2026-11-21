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
	"encoding/binary"
	"errors"
	"fmt"
)

const gdsRecordType = 0x12a0

// ErrUnsupported5250Operation indicates that a valid record requires behavior
// not yet implemented by the screen emulator.
var ErrUnsupported5250Operation = errors.New("unsupported 5250 operation")

// GDS is the 5250 General Data Stream record header.
type GDS struct {
	LRL      uint16
	RecType  uint16
	Reserved uint16
	VarLen   uint8
	Flags    uint16
	OpCode   uint8
}

// DecodeGDS validates a complete unescaped record. The returned payload aliases
// data. Variable headers other than the documented four-byte form are rejected.
func DecodeGDS(data []byte) (GDS, []byte, error) {
	if len(data) < 10 {
		return GDS{}, nil, fmt.Errorf("5250 record header requires 10 bytes, got %d", len(data))
	}
	header := GDS{
		LRL:      binary.BigEndian.Uint16(data[0:2]),
		RecType:  binary.BigEndian.Uint16(data[2:4]),
		Reserved: binary.BigEndian.Uint16(data[4:6]),
		VarLen:   data[6],
		Flags:    binary.BigEndian.Uint16(data[7:9]),
		OpCode:   data[9],
	}
	if int(header.LRL) != len(data) {
		return GDS{}, nil, fmt.Errorf("5250 record length %d does not match %d bytes", header.LRL, len(data))
	}
	if header.RecType != gdsRecordType {
		return GDS{}, nil, fmt.Errorf("invalid 5250 record type 0x%04x", header.RecType)
	}
	if header.VarLen < 4 || 6+int(header.VarLen) > len(data) {
		return GDS{}, nil, fmt.Errorf("invalid 5250 variable header length %d", header.VarLen)
	}
	if header.VarLen != 4 {
		return GDS{}, nil, fmt.Errorf("%w: variable header length %d", ErrUnsupported5250Operation, header.VarLen)
	}
	return header, data[10:], nil
}

// EncodeGDS builds an unescaped GDS record with a four-byte variable header.
// The returned record does not include a Telnet EOR marker.
func EncodeGDS(flags uint16, opcode byte, payload []byte) ([]byte, error) {
	if len(payload) > maxRecordSize-10 {
		return nil, fmt.Errorf("5250 record exceeds %d bytes", maxRecordSize)
	}
	data := make([]byte, 10+len(payload))
	binary.BigEndian.PutUint16(data[0:2], uint16(len(data)))
	binary.BigEndian.PutUint16(data[2:4], gdsRecordType)
	data[6] = 4
	binary.BigEndian.PutUint16(data[7:9], flags)
	data[9] = opcode
	copy(data[10:], payload)
	return data, nil
}
