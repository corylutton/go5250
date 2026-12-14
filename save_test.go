// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package go5250

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"reflect"
	"strings"
	"testing"
)

func TestSavedStateRoundTrip(t *testing.T) {
	for _, dimensions := range [][2]int{{24, 80}, {27, 132}} {
		t.Run(fmt.Sprintf("%dx%d", dimensions[0], dimensions[1]), func(t *testing.T) {
			rows, cols := dimensions[0], dimensions[1]
			buffer := make([]rune, rows*cols)
			attributes := make([]byte, len(buffer))
			for i := range buffer {
				buffer[i] = ' '
			}
			copy(buffer, []rune("STATE"))
			for i := cols; i < cols+300; i++ {
				buffer[i] = 'A'
			}
			attributes[0] = 0x24
			attributes[cols+10] = 0x28
			state := screenState{
				Row:              rows,
				Col:              cols,
				Buffer:           buffer,
				Attributes:       attributes,
				HeaderData:       []byte{0, 1, 2, 3, 4, 5, 6},
				Address:          cols + 2,
				Cursor:           cols + 10,
				Displayed:        true,
				ReadPending:      true,
				Invited:          true,
				ReadCommand:      CmdReadMDTAlternate,
				KeyboardUnlocked: true,
				InputFields: []Field{{
					Row:             2,
					Col:             3,
					Format1:         0x4f,
					Format2:         0xe6,
					Attrib:          0x27,
					Length:          12,
					Value:           "ABC  ",
					ControlWords:    []FieldControlWord{{Selector: FieldControlHighlightedEntry, Value: 0x21}},
					locallyModified: true,
					inputValue:      "ABC",
				}},
			}
			data, err := encodeSavedState(state)
			if err != nil {
				t.Fatal(err)
			}
			got, err := decodeSavedState(data)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, state) {
				t.Fatal("saved state did not round trip")
			}
		})
	}
}

func TestSavedStateValidation(t *testing.T) {
	screen := NewScreen()
	state := screen.saveSnapshotForTest()
	data, err := encodeSavedState(state)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := append([]byte(nil), data...)
	corrupt[len(corrupt)-1] ^= 1
	if _, err := decodeSavedState(corrupt); err == nil {
		t.Fatal("accepted corrupt checksum")
	}

	for _, test := range []struct {
		name   string
		offset int
		value  byte
		want   string
	}{
		{"version", 5, savedStateVersion + 1, "unsupported saved screen version"},
		{"dimensions", 6, 0xff, "invalid saved screen dimensions"},
		{"flags", 14, 0x80, "invalid saved screen flags"},
		{"read command", 15, 0xff, "invalid saved read command"},
	} {
		t.Run(test.name, func(t *testing.T) {
			invalid := append([]byte(nil), data...)
			invalid[test.offset] = test.value
			body := invalid[:len(invalid)-4]
			binary.BigEndian.PutUint32(invalid[len(invalid)-4:], crc32.ChecksumIEEE(body))
			_, err := decodeSavedState(invalid)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("decode = %v, want %q", err, test.want)
			}
		})
	}
}

func TestSavedByteCompression(t *testing.T) {
	tests := [][]byte{
		nil,
		{1},
		{1, 2},
		{1, 1, 1},
		bytes.Repeat([]byte{0x40}, 300),
		bytes.Repeat([]byte{1, 2}, 300),
		append(bytes.Repeat([]byte{1}, 3), bytes.Repeat([]byte{2}, 600)...),
		append([]byte{0, 1, 2, 3, 4}, bytes.Repeat([]byte{5}, 2)...),
	}
	for _, data := range tests {
		compressed := compressSavedBytes(data)
		decoded, err := decompressSavedBytes(compressed, len(data))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(decoded, data) {
			t.Fatalf("round trip = %x, want %x", decoded, data)
		}
	}
	if _, err := decompressSavedBytes([]byte{0, 2, 0x40}, 2); err == nil {
		t.Fatal("accepted short repeated run")
	}
	if _, err := decompressSavedBytes([]byte{3, 1, 2}, 3); err == nil {
		t.Fatal("accepted truncated literal run")
	}
}
