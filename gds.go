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
const gdsClientFlags uint16 = 0x0080

// GDS flow types occupy bytes four and five of the fixed header.
const (
	GDSFlowDisplay uint16 = 0x0000
	GDSFlowStartup uint16 = 0x9000
)

// ErrUnsupported5250Operation indicates that a valid record requires behavior
// not yet implemented by the screen emulator.
var ErrUnsupported5250Operation = errors.New("unsupported 5250 operation")

// GDS is the 5250 General Data Stream record header.
type GDS struct {
	LRL            uint16
	RecType        uint16
	FlowType       uint16
	VarLen         uint8
	Flags          uint16
	OpCode         uint8
	VariableHeader []byte
}

// DecodeGDS validates a complete unescaped record. The returned variable
// header and payload alias data.
func DecodeGDS(data []byte) (GDS, []byte, error) {
	const fixedHeaderLen = 6
	if len(data) < fixedHeaderLen+1 {
		return GDS{}, nil, fmt.Errorf("5250 record fixed header requires %d bytes, got %d", fixedHeaderLen+1, len(data))
	}
	header := GDS{
		LRL:      binary.BigEndian.Uint16(data[0:2]),
		RecType:  binary.BigEndian.Uint16(data[2:4]),
		FlowType: binary.BigEndian.Uint16(data[4:6]),
		VarLen:   data[6],
	}
	if int(header.LRL) != len(data) {
		return GDS{}, nil, fmt.Errorf("5250 record length %d does not match %d bytes", header.LRL, len(data))
	}
	if header.RecType != gdsRecordType {
		return GDS{}, nil, fmt.Errorf("invalid 5250 record type 0x%04x", header.RecType)
	}
	headerLen := fixedHeaderLen + int(header.VarLen)
	if int(header.VarLen) < 1 || headerLen > len(data) {
		return GDS{}, nil, fmt.Errorf("invalid 5250 variable header length %d", header.VarLen)
	}
	header.VariableHeader = data[fixedHeaderLen+1 : headerLen]
	switch header.FlowType {
	case GDSFlowDisplay:
		if header.VarLen != 4 {
			return GDS{}, nil, fmt.Errorf("%w: display variable header length %d", ErrUnsupported5250Operation, header.VarLen)
		}
		header.Flags = binary.BigEndian.Uint16(header.VariableHeader[0:2])
		header.OpCode = header.VariableHeader[2]
	case GDSFlowStartup:
		if header.VarLen != 5 {
			return GDS{}, nil, fmt.Errorf("%w: startup variable header length %d", ErrUnsupported5250Operation, header.VarLen)
		}
	default:
		return GDS{}, nil, fmt.Errorf("%w: flow type 0x%04x", ErrUnsupported5250Operation, header.FlowType)
	}
	return header, data[headerLen:], nil
}

// EncodeGDS builds an unescaped GDS record with a four-byte variable header.
// The returned record does not include a Telnet EOR marker.
func EncodeGDS(flags uint16, opcode byte, payload []byte) ([]byte, error) {
	variableHeader := []byte{byte(flags >> 8), byte(flags), opcode}
	return EncodeGDSFlow(GDSFlowDisplay, variableHeader, payload)
}

// EncodeGDSFlow builds an unescaped GDS record for a supported flow type.
// The variableHeader excludes the one-byte variable-header length.
func EncodeGDSFlow(flowType uint16, variableHeader, payload []byte) ([]byte, error) {
	switch flowType {
	case GDSFlowDisplay:
		if len(variableHeader) != 3 {
			return nil, fmt.Errorf("display variable header requires 3 bytes, got %d", len(variableHeader))
		}
	case GDSFlowStartup:
		if len(variableHeader) != 4 {
			return nil, fmt.Errorf("startup variable header requires 4 bytes, got %d", len(variableHeader))
		}
	default:
		return nil, fmt.Errorf("%w: flow type 0x%04x", ErrUnsupported5250Operation, flowType)
	}
	headerLen := 7 + len(variableHeader)
	if len(payload) > maxRecordSize-headerLen {
		return nil, fmt.Errorf("5250 record exceeds %d bytes", maxRecordSize)
	}
	data := make([]byte, headerLen+len(payload))
	binary.BigEndian.PutUint16(data[0:2], uint16(len(data)))
	binary.BigEndian.PutUint16(data[2:4], gdsRecordType)
	binary.BigEndian.PutUint16(data[4:6], flowType)
	data[6] = byte(len(variableHeader) + 1)
	copy(data[7:headerLen], variableHeader)
	copy(data[headerLen:], payload)
	return data, nil
}

// gdsOpCodeName returns a human-readable name for the given GDS operation code.
func gdsOpCodeName(opcode byte) string {
	switch opcode {
	case OPNone:
		return "No Operation"
	case OPInvite:
		return "Invite"
	case OPOutput:
		return "Output"
	case OPPutGet:
		return "Put/Get"
	case OPSave:
		return "Save Screen"
	case OPRestore:
		return "Restore Screen"
	case OPReadImmediate:
		return "Read Immediate"
	case OPReadScreen:
		return "Read Screen"
	case OPCancelInvite:
		return "Cancel Invite"
	case OPMessageOn:
		return "Message On"
	case OPMessageOff:
		return "Message Off"
	default:
		return "Unknown"
	}
}
