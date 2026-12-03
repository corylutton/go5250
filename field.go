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

import "fmt"

// Field describes a field on the 5250 screen. Row and Col are 1-based.
type Field struct {
	Row          int
	Col          int
	Format1      byte
	Format2      byte
	Attrib       byte
	Length       int
	Value        string
	ControlWords []FieldControlWord

	locallyModified bool
	inputValue      string
}

func (f Field) FieldFormat1() FieldFormat1 {
	return FieldFormat1(f.Format1)
}

func (f Field) FieldFormat2() FieldFormat2 {
	return FieldFormat2(f.Format2)
}

func (f Field) DisplayAttribute() DisplayAttribute {
	return DisplayAttribute(f.Attrib)
}

func (f Field) IsInput() bool {
	return f.FieldFormat1().IsInput()
}

func (f Field) IsBypass() bool {
	return f.IsInput() && f.FieldFormat1().IsBypass()
}

func (f Field) IsDupEnabled() bool {
	return f.FieldFormat1().IsDupEnabled()
}

func (f Field) IsWritable() bool {
	return f.IsInput() && !f.IsBypass()
}

func (f Field) Shift() FieldShift {
	return f.FieldFormat1().Shift()
}

func (f Field) Adjustment() FieldAdjustment {
	return f.FieldFormat2().Adjustment()
}

func (f Field) IsAutoEnter() bool {
	return f.FieldFormat2().IsAutoEnter()
}

func (f Field) IsFieldExitRequired() bool {
	return f.FieldFormat2().IsFieldExitRequired()
}

func (f Field) IsMonocase() bool {
	return f.FieldFormat2().IsMonocase()
}

func (f Field) IsMandatoryEnter() bool {
	return f.FieldFormat2().IsMandatoryEnter()
}

func (f Field) IsModified() bool {
	// This is the host-provided FFW flag. Screen.SetField tracks local changes
	// separately for Read MDT serialization.
	return f.FieldFormat1().IsModified()
}

func (f Field) IsNondisplay() bool {
	return f.DisplayAttribute().IsNondisplay()
}

func (f Field) AttributeProperties() DisplayAttributeProperties {
	return f.DisplayAttribute().Properties()
}

func (f Field) Color() FieldColor {
	return f.AttributeProperties().Color
}

func (f Field) IsReverse() bool {
	return f.AttributeProperties().Reverse
}

func (f Field) IsBlink() bool {
	return f.AttributeProperties().Blink
}

func (f Field) IsUnderline() bool {
	return f.AttributeProperties().Underline
}

func (f Field) HasColumnSeparator() bool {
	return f.AttributeProperties().ColumnSeparator
}

func (f Field) IsTransparent() bool {
	return f.HasControlWord(FieldControlTransparent)
}

func (f Field) HasControlWord(selector FieldControlWordSelector) bool {
	for _, word := range f.ControlWords {
		if word.Selector == selector {
			return true
		}
	}
	return false
}

func (f Field) String() string {
	return fmt.Sprintf("Field-R/C-%d:%d-Len-%d-Val-%s", f.Row, f.Col, f.Length, f.Value)
}

func cloneFields(fields []Field) []Field {
	clone := append([]Field(nil), fields...)
	for i := range clone {
		clone[i].ControlWords = append([]FieldControlWord(nil), fields[i].ControlWords...)
	}
	return clone
}

// FieldFormat1 is the first byte of the 5250 Field Format Word.
type FieldFormat1 byte

const (
	FieldFormatIdentifierMask FieldFormat1 = 0xc0
	FieldFormatIdentifier     FieldFormat1 = 0x40
	FieldFormatBypass         FieldFormat1 = 0x20
	FieldFormatDupEnabled     FieldFormat1 = 0x10
	FieldFormatModified       FieldFormat1 = 0x08
	FieldFormatShiftMask      FieldFormat1 = 0x07
)

func (f FieldFormat1) IsInput() bool {
	return f&FieldFormatIdentifierMask == FieldFormatIdentifier
}

func (f FieldFormat1) IsBypass() bool {
	return f&FieldFormatBypass != 0
}

func (f FieldFormat1) IsModified() bool {
	return f&FieldFormatModified != 0
}

func (f FieldFormat1) IsDupEnabled() bool {
	return f&FieldFormatDupEnabled != 0
}

func (f FieldFormat1) Shift() FieldShift {
	return FieldShift(f & FieldFormatShiftMask)
}

// FieldShift identifies the keyboard shift and data-editing rules for a field.
type FieldShift byte

const (
	FieldShiftAlpha FieldShift = iota
	FieldShiftAlphaOnly
	FieldShiftNumeric
	FieldShiftNumericOnly
	FieldShiftKatakana
	FieldShiftDigitsOnly
	FieldShiftIO
	FieldShiftSignedNumeric
)

func (s FieldShift) String() string {
	switch s {
	case FieldShiftAlpha:
		return "alpha shift"
	case FieldShiftAlphaOnly:
		return "alpha only"
	case FieldShiftNumeric:
		return "numeric shift"
	case FieldShiftNumericOnly:
		return "numeric only"
	case FieldShiftKatakana:
		return "Katakana shift"
	case FieldShiftDigitsOnly:
		return "digits only"
	case FieldShiftIO:
		return "I/O feature"
	case FieldShiftSignedNumeric:
		return "signed numeric"
	default:
		return fmt.Sprintf("field shift 0x%02x", byte(s))
	}
}

// FieldFormat2 is the second byte of the 5250 Field Format Word.
type FieldFormat2 byte

const (
	FieldFormatAutoEnter         FieldFormat2 = 0x80
	FieldFormatFieldExitRequired FieldFormat2 = 0x40
	FieldFormatMonocase          FieldFormat2 = 0x20
	FieldFormatMandatoryEnter    FieldFormat2 = 0x08
	FieldFormatAdjustmentMask    FieldFormat2 = 0x07
)

func (f FieldFormat2) IsAutoEnter() bool {
	return f&FieldFormatAutoEnter != 0
}

func (f FieldFormat2) IsFieldExitRequired() bool {
	return f&FieldFormatFieldExitRequired != 0
}

func (f FieldFormat2) IsMonocase() bool {
	return f&FieldFormatMonocase != 0
}

func (f FieldFormat2) IsMandatoryEnter() bool {
	return f&FieldFormatMandatoryEnter != 0
}

func (f FieldFormat2) Adjustment() FieldAdjustment {
	return FieldAdjustment(f & FieldFormatAdjustmentMask)
}

// FieldAdjustment describes the adjustment or mandatory-fill behavior.
type FieldAdjustment byte

const (
	FieldAdjustmentNone FieldAdjustment = iota
	FieldAdjustmentReserved1
	FieldAdjustmentReserved2
	FieldAdjustmentReserved3
	FieldAdjustmentReserved4
	FieldAdjustmentRightZero
	FieldAdjustmentRightBlank
	FieldAdjustmentMandatoryFill
)

func (a FieldAdjustment) String() string {
	switch a {
	case FieldAdjustmentNone:
		return "none"
	case FieldAdjustmentReserved1:
		return "reserved 1"
	case FieldAdjustmentReserved2:
		return "reserved 2"
	case FieldAdjustmentReserved3:
		return "reserved 3"
	case FieldAdjustmentReserved4:
		return "reserved 4"
	case FieldAdjustmentRightZero:
		return "right, zero fill"
	case FieldAdjustmentRightBlank:
		return "right, blank fill"
	case FieldAdjustmentMandatoryFill:
		return "mandatory fill"
	default:
		return fmt.Sprintf("field adjustment 0x%02x", byte(a))
	}
}

// DisplayAttribute is the primary 5250 field/display attribute byte.
type DisplayAttribute byte

const (
	AttributeGreen                 DisplayAttribute = 0x20
	AttributeGreenReverse          DisplayAttribute = 0x21
	AttributeWhite                 DisplayAttribute = 0x22
	AttributeWhiteReverse          DisplayAttribute = 0x23
	AttributeGreenUnderline        DisplayAttribute = 0x24
	AttributeGreenReverseUnderline DisplayAttribute = 0x25
	AttributeWhiteUnderline        DisplayAttribute = 0x26
	AttributeNondisplay            DisplayAttribute = 0x27
	AttributeRed                   DisplayAttribute = 0x28
	AttributeRedReverse            DisplayAttribute = 0x29
	AttributeRedBlink              DisplayAttribute = 0x2a
	AttributeRedReverseBlink       DisplayAttribute = 0x2b
	AttributeRedUnderline          DisplayAttribute = 0x2c
	AttributeRedReverseUnderline   DisplayAttribute = 0x2d
	AttributeRedBlinkUnderline     DisplayAttribute = 0x2e
	AttributeNondisplay2           DisplayAttribute = 0x2f
	AttributeCyanColumnSeparator   DisplayAttribute = 0x30
	AttributeCyanReverseColumn     DisplayAttribute = 0x31
	AttributeYellowColumnSeparator DisplayAttribute = 0x32
	AttributeYellowReverseColumn   DisplayAttribute = 0x33
	AttributeCyanUnderlineColumn   DisplayAttribute = 0x34
	AttributeCyanReverseUnderline  DisplayAttribute = 0x35
	AttributeYellowUnderlineColumn DisplayAttribute = 0x36
	AttributeNondisplay3           DisplayAttribute = 0x37
	AttributePink                  DisplayAttribute = 0x38
	AttributePinkReverse           DisplayAttribute = 0x39
	AttributeBlue                  DisplayAttribute = 0x3a
	AttributeBlueReverse           DisplayAttribute = 0x3b
	AttributePinkUnderline         DisplayAttribute = 0x3c
	AttributePinkReverseUnderline  DisplayAttribute = 0x3d
	AttributeBlueUnderline         DisplayAttribute = 0x3e
	AttributeNondisplay4           DisplayAttribute = 0x3f
	DisplayAttributeMask           DisplayAttribute = 0xe0
	DisplayAttributeIdentifier     DisplayAttribute = 0x20
)

// FieldColor is the foreground color selected by a display attribute.
type FieldColor byte

const (
	FieldColorNone FieldColor = iota
	FieldColorGreen
	FieldColorWhite
	FieldColorRed
	FieldColorCyan
	FieldColorYellow
	FieldColorPink
	FieldColorBlue
)

func (c FieldColor) String() string {
	switch c {
	case FieldColorNone:
		return "none"
	case FieldColorGreen:
		return "green"
	case FieldColorWhite:
		return "white"
	case FieldColorRed:
		return "red"
	case FieldColorCyan:
		return "cyan"
	case FieldColorYellow:
		return "yellow"
	case FieldColorPink:
		return "pink"
	case FieldColorBlue:
		return "blue"
	default:
		return fmt.Sprintf("field color 0x%02x", byte(c))
	}
}

// DisplayAttributeProperties contains the decoded visual behavior of an
// attribute byte. Nondisplay attributes do not have a foreground color.
type DisplayAttributeProperties struct {
	Color           FieldColor
	Reverse         bool
	Blink           bool
	Underline       bool
	Nondisplay      bool
	ColumnSeparator bool
}

var displayAttributeProperties = [32]DisplayAttributeProperties{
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

func (a DisplayAttribute) Valid() bool {
	return a&DisplayAttributeMask == DisplayAttributeIdentifier
}

func (a DisplayAttribute) Properties() DisplayAttributeProperties {
	if !a.Valid() {
		return DisplayAttributeProperties{}
	}
	return displayAttributeProperties[int(a&^DisplayAttributeIdentifier)]
}

func (a DisplayAttribute) IsNondisplay() bool {
	return a.Valid() && a.Properties().Nondisplay
}

// FieldControlWordSelector identifies a two-byte 5250 Field Control Word.
type FieldControlWordSelector byte

const (
	FieldControlResequencing      FieldControlWordSelector = 0x80
	FieldControlSelector          FieldControlWordSelector = 0x81
	FieldControlIdeographic       FieldControlWordSelector = 0x82
	FieldControlTransparent       FieldControlWordSelector = 0x84
	FieldControlForwardEdge       FieldControlWordSelector = 0x85
	FieldControlContinuedEntry    FieldControlWordSelector = 0x86
	FieldControlCursorProgression FieldControlWordSelector = 0x88
	FieldControlHighlightedEntry  FieldControlWordSelector = 0x89
	FieldControlPointerSelection  FieldControlWordSelector = 0x8a
	FieldControlSelfCheck         FieldControlWordSelector = 0xb1
)

func (s FieldControlWordSelector) Valid() bool {
	switch s {
	case FieldControlResequencing, FieldControlSelector, FieldControlIdeographic,
		FieldControlTransparent, FieldControlForwardEdge, FieldControlContinuedEntry,
		FieldControlCursorProgression, FieldControlHighlightedEntry,
		FieldControlPointerSelection, FieldControlSelfCheck:
		return true
	default:
		return false
	}
}

// FieldControlWord is an optional selector/value pair following an input
// field's two-byte Field Format Word.
type FieldControlWord struct {
	Selector FieldControlWordSelector
	Value    byte
}

func (w FieldControlWord) Code() uint16 {
	return uint16(w.Selector)<<8 | uint16(w.Value)
}
