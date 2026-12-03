// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package go5250

import (
	"errors"
	"reflect"
	"testing"
)

func TestDisplayAttributeProperties(t *testing.T) {
	tests := []DisplayAttributeProperties{
		{Color: FieldColorGreen},
		{Color: FieldColorGreen, Reverse: true},
		{Color: FieldColorWhite},
		{Color: FieldColorWhite, Reverse: true},
		{Color: FieldColorGreen, Underline: true},
		{Color: FieldColorGreen, Reverse: true, Underline: true},
		{Color: FieldColorWhite, Underline: true},
		{Nondisplay: true},
		{Color: FieldColorRed},
		{Color: FieldColorRed, Reverse: true},
		{Color: FieldColorRed, Blink: true},
		{Color: FieldColorRed, Reverse: true, Blink: true},
		{Color: FieldColorRed, Underline: true},
		{Color: FieldColorRed, Reverse: true, Underline: true},
		{Color: FieldColorRed, Blink: true, Underline: true},
		{Nondisplay: true},
		{Color: FieldColorCyan, ColumnSeparator: true},
		{Color: FieldColorCyan, Reverse: true, ColumnSeparator: true},
		{Color: FieldColorYellow, ColumnSeparator: true},
		{Color: FieldColorYellow, Reverse: true, ColumnSeparator: true},
		{Color: FieldColorCyan, Underline: true, ColumnSeparator: true},
		{Color: FieldColorCyan, Reverse: true, Underline: true, ColumnSeparator: true},
		{Color: FieldColorYellow, Underline: true, ColumnSeparator: true},
		{Nondisplay: true},
		{Color: FieldColorPink},
		{Color: FieldColorPink, Reverse: true},
		{Color: FieldColorBlue},
		{Color: FieldColorBlue, Reverse: true},
		{Color: FieldColorPink, Underline: true},
		{Color: FieldColorPink, Reverse: true, Underline: true},
		{Color: FieldColorBlue, Underline: true},
		{Nondisplay: true},
	}
	for i, want := range tests {
		attribute := DisplayAttribute(0x20 + i)
		t.Run(attributeName(attribute), func(t *testing.T) {
			if !attribute.Valid() {
				t.Fatalf("%#02x is not a valid display attribute", byte(attribute))
			}
			if got := attribute.Properties(); !reflect.DeepEqual(got, want) {
				t.Fatalf("Properties(%#02x) = %+v, want %+v", byte(attribute), got, want)
			}
		})
	}
	for _, attribute := range []DisplayAttribute{0x00, 0x1f, 0x40, 0xff} {
		if attribute.Valid() {
			t.Errorf("%#02x unexpectedly identified as a display attribute", byte(attribute))
		}
		if got := attribute.Properties(); got != (DisplayAttributeProperties{}) {
			t.Errorf("Properties(%#02x) = %+v, want zero value", byte(attribute), got)
		}
	}
}

func attributeName(attribute DisplayAttribute) string {
	properties := attribute.Properties()
	if properties.Nondisplay {
		return "nondisplay"
	}
	return properties.Color.String()
}

func TestFieldFormatSemantics(t *testing.T) {
	field := Field{
		Format1: 0x4f,
		Format2: 0xe6,
		Attrib:  0x27,
		ControlWords: []FieldControlWord{
			{Selector: FieldControlHighlightedEntry, Value: 0x21},
		},
	}
	if !field.IsInput() {
		t.Fatal("field with FFW identifier was not recognized as input")
	}
	if !field.IsWritable() {
		t.Fatal("ordinary input field was not writable")
	}
	if field.Shift() != FieldShiftSignedNumeric {
		t.Fatalf("Shift() = %v, want signed numeric", field.Shift())
	}
	if field.Adjustment() != FieldAdjustmentRightBlank {
		t.Fatalf("Adjustment() = %v, want right blank", field.Adjustment())
	}
	if !field.IsAutoEnter() || !field.IsFieldExitRequired() || !field.IsMonocase() {
		t.Fatal("Format2 boolean flags were not decoded")
	}
	if !field.IsNondisplay() {
		t.Fatal("0x27 was not recognized as nondisplay")
	}
	if field.Color() != FieldColorNone || field.IsReverse() || field.IsBlink() ||
		field.IsUnderline() || field.HasColumnSeparator() {
		t.Fatal("nondisplay field has unexpected visual properties")
	}
	if !field.HasControlWord(FieldControlHighlightedEntry) {
		t.Fatal("highlighted entry FCW was not preserved")
	}

	field.Format1 |= byte(FieldFormatBypass)
	field.Format1 |= byte(FieldFormatModified)
	if !field.IsBypass() || field.IsWritable() || !field.IsModified() {
		t.Fatal("bypass or MDT semantics were not decoded")
	}

	output := Field{Format1: 0x20, Attrib: 0x20}
	if output.IsInput() || output.IsWritable() {
		t.Fatal("display-only field was treated as input")
	}
}

func TestParserPreservesFieldControlWordsAndRejectsBypassEntry(t *testing.T) {
	screen := NewScreen()
	payload := []byte{
		CmdESC, CmdClearUnit,
		CmdESC, CmdWriteDisplay, 0, 0,
		OCSetBufferAddress, 1, 1,
		OCStartField, 0x60, 0x20, 0x89, 0x21, 0x27, 0, 2,
		CmdESC, CmdReadMDT, 0, 0,
	}
	if err := screen.Parse5250(screenRecord(t, OPPutGet, payload)); err != nil {
		t.Fatal(err)
	}

	fields := screen.InputFields()
	if len(fields) != 1 {
		t.Fatalf("InputFields() has %d fields, want 1", len(fields))
	}
	field := fields[0]
	if !field.IsBypass() || field.IsWritable() {
		t.Fatalf("field writability = %v, want bypass/read-only", field.IsWritable())
	}
	if got := field.ControlWords; !reflect.DeepEqual(got, []FieldControlWord{{
		Selector: FieldControlHighlightedEntry,
		Value:    0x21,
	}}) {
		t.Fatalf("ControlWords = %+v", got)
	}
	if err := screen.SetField(1, 2, "OK"); err == nil {
		t.Fatal("SetField unexpectedly updated a bypass field")
	}

	fields[0].ControlWords[0].Value = 0xff
	if got := screen.InputFields()[0].ControlWords[0].Value; got != 0x21 {
		t.Fatalf("InputFields did not deep-copy control words: got %#02x", got)
	}
}

func TestSetFieldRejectsTransparentFields(t *testing.T) {
	screen := NewScreen()
	payload := []byte{
		CmdESC, CmdClearUnit,
		CmdESC, CmdWriteDisplay, 0, 0,
		OCSetBufferAddress, 1, 1,
		OCStartField, 0x40, 0, 0x84, 0, 0x20, 0, 2,
		CmdESC, CmdReadMDT, 0, 0,
	}
	if err := screen.Parse5250(screenRecord(t, OPPutGet, payload)); err != nil {
		t.Fatal(err)
	}
	field := screen.InputFields()[0]
	if !field.IsTransparent() {
		t.Fatal("transparent FCW was not preserved")
	}
	if err := screen.SetField(1, 2, "OK"); !errors.Is(err, ErrUnsupported5250Operation) {
		t.Fatalf("SetField() = %v, want unsupported operation", err)
	}
}
