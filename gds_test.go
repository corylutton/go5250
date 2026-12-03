// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package go5250

import (
	"bytes"
	"errors"
	"testing"
)

func TestGDSRFCExamples(t *testing.T) {
	examples := []struct {
		record  []byte
		opcode  byte
		payload []byte
	}{
		{[]byte{0, 10, 0x12, 0xa0, 0, 0, 4, 0, 0, 0x0b}, OPMessageOn, nil},
		{[]byte{0, 17, 0x12, 0xa0, 0, 0, 4, 0, 0, 3, 4, 0xf3, 0, 5, 0xd9, 0x70, 0}, OPPutGet, []byte{4, 0xf3, 0, 5, 0xd9, 0x70, 0}},
		{[]byte{0, 10, 0x12, 0xa0, 0, 0, 4, 4, 0, 0}, OPNone, nil},
	}
	for _, example := range examples {
		header, payload, err := DecodeGDS(example.record)
		if err != nil || header.OpCode != example.opcode || !bytes.Equal(payload, example.payload) {
			t.Fatalf("decodeGDS(%x) = %+v, %x, %v", example.record, header, payload, err)
		}
		encoded, err := EncodeGDS(header.Flags, header.OpCode, payload)
		if err != nil || !bytes.Equal(encoded, example.record) {
			t.Fatalf("encodeGDS() = %x, %v, want %x", encoded, err, example.record)
		}
	}
}

func TestGDSStartupFlow(t *testing.T) {
	record := []byte{
		0x00, 0x49, 0x12, 0xa0, 0x90, 0x00,
		0x05, 0x60, 0x06, 0x00, 0x20,
		0xc0, 0x00, 0x3d, 0x00, 0x00,
		0xc9, 0xf9, 0xf0, 0xf2,
	}
	for len(record) < 0x49 {
		record = append(record, 0)
	}
	header, payload, err := DecodeGDS(record)
	if err != nil {
		t.Fatal(err)
	}
	if header.FlowType != GDSFlowStartup {
		t.Fatalf("flow type = 0x%04x, want startup", header.FlowType)
	}
	if !bytes.Equal(header.VariableHeader, []byte{0x60, 0x06, 0x00, 0x20}) {
		t.Fatalf("variable header = %x", header.VariableHeader)
	}
	if !bytes.Equal(payload, record[11:]) {
		t.Fatalf("payload = %x, want %x", payload, record[11:])
	}
	encoded, err := EncodeGDSFlow(header.FlowType, header.VariableHeader, payload)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encoded, record) {
		t.Fatalf("encoded startup = %x, want %x", encoded, record)
	}
}

func TestGDSRejectsInvalidHeaders(t *testing.T) {
	valid := []byte{0, 10, 0x12, 0xa0, 0, 0, 4, 0, 0, 0}
	for n := 0; n < len(valid); n++ {
		if _, _, err := DecodeGDS(valid[:n]); err == nil {
			t.Fatalf("accepted %d-byte header", n)
		}
	}
	tests := []struct {
		name string
		data []byte
		want error
	}{
		{"length", []byte{0, 11, 0x12, 0xa0, 0, 0, 4, 0, 0, 0}, nil},
		{"type", []byte{0, 10, 0, 0, 0, 0, 4, 0, 0, 0}, nil},
		{"short variable header", []byte{0, 10, 0x12, 0xa0, 0, 0, 3, 0, 0, 0}, nil},
		{"variable header beyond record", []byte{0, 10, 0x12, 0xa0, 0, 0, 5, 0, 0, 0}, nil},
		{"unsupported display extension", []byte{0, 12, 0x12, 0xa0, 0, 0, 5, 0, 0, 0, 0, 0}, ErrUnsupported5250Operation},
		{"unsupported flow type", []byte{0, 10, 0x12, 0xa0, 0x91, 0, 4, 0, 0, 0}, ErrUnsupported5250Operation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := DecodeGDS(tt.data)
			if err == nil || (tt.want != nil && !errors.Is(err, tt.want)) {
				t.Fatalf("decodeGDS() = %v", err)
			}
		})
	}
	if _, err := EncodeGDS(0, 0, make([]byte, maxRecordSize-9)); err == nil {
		t.Fatal("accepted oversized GDS record")
	}
	if _, err := EncodeGDSFlow(GDSFlowStartup, []byte{1, 2, 3}, nil); err == nil {
		t.Fatal("accepted invalid startup variable header")
	}
	if _, err := EncodeGDSFlow(0x91, []byte{1, 2, 3}, nil); !errors.Is(err, ErrUnsupported5250Operation) {
		t.Fatalf("unsupported flow encode = %v", err)
	}
	maximum, err := EncodeGDS(0, 0, make([]byte, maxRecordSize-10))
	if err != nil {
		t.Fatal(err)
	}
	header, _, err := DecodeGDS(maximum)
	if err != nil || int(header.LRL) != maxRecordSize {
		t.Fatalf("maximum record: header %+v, error %v", header, err)
	}
}

func FuzzDecodeGDS(f *testing.F) {
	f.Add([]byte{0, 10, 0x12, 0xa0, 0, 0, 4, 0, 0, 0})
	f.Add([]byte{0, 17, 0x12, 0xa0, 0, 0, 4, 0, 0, 3, 4, 0xf3, 0, 5, 0xd9, 0x70, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		header, payload, err := DecodeGDS(data)
		if err == nil && (int(header.LRL) != len(data) || len(payload) != len(data)-6-int(header.VarLen)) {
			t.Fatalf("inconsistent decoded record: %+v, %d bytes", header, len(payload))
		}
	})
}
