// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt_test

import (
	"bytes"
	"io"
	"math"
	"testing"

	"github.com/google/go-cmp/cmp"

	"seehuhn.de/go/postscript/funit"
	"seehuhn.de/go/sfnt"
	"seehuhn.de/go/sfnt/hmtx"
	"seehuhn.de/go/sfnt/internal/debug"
	"seehuhn.de/go/sfnt/os2"
)

// metadataFont returns a font with all OS/2 and hhea metadata set.
func metadataFont() *sfnt.Font {
	f := debug.MakeSimpleFont()
	f.IsRegular = false
	f.IsItalic = true
	f.ItalicAngle = -16.2
	f.IsSerif = true
	f.FamilyClass = 5<<8 | 2
	f.Panose = [10]byte{2, 11, 6, 4, 2, 2, 2, 2, 2, 4}
	f.Vendor = "ABC"
	f.StrikeoutSize = 51
	f.StrikeoutPosition = 265
	f.Subscript = sfnt.ScriptMetrics{XSize: 650, YSize: 600, XOffset: 10, YOffset: 75}
	f.Superscript = sfnt.ScriptMetrics{XSize: 640, YSize: 590, XOffset: -20, YOffset: 350}
	f.DefaultChar = 0x25A1
	f.BreakChar = 32
	f.PermNoSubsetting = true
	f.PermOnlyBitmap = true
	f.CaretSlopeRise = 100
	f.CaretSlopeRun = 29
	f.CaretOffset = -7
	return f
}

func TestMetadataRoundTrip(t *testing.T) {
	f1 := metadataFont()
	buf := &bytes.Buffer{}
	if _, err := f1.Write(buf); err != nil {
		t.Fatal(err)
	}
	f2 := readBack(t, buf.Bytes())

	type fields struct {
		FamilyClass                  int16
		IsSerif, IsScript            bool
		Panose                       [10]byte
		Vendor                       string
		StrikeoutSize                funit.Int16
		StrikeoutPosition            funit.Int16
		Subscript, Superscript       sfnt.ScriptMetrics
		DefaultChar, BreakChar       uint16
		PermNoSubsetting, PermOnlyBM bool
		Rise, Run                    int16
		Offset                       funit.Int16
	}
	get := func(f *sfnt.Font) fields {
		return fields{
			f.FamilyClass, f.IsSerif, f.IsScript, f.Panose, f.Vendor,
			f.StrikeoutSize, f.StrikeoutPosition,
			f.Subscript, f.Superscript, f.DefaultChar, f.BreakChar,
			f.PermNoSubsetting, f.PermOnlyBitmap,
			f.CaretSlopeRise, f.CaretSlopeRun, f.CaretOffset,
		}
	}
	want := get(f1)
	want.IsSerif = true // set from the family class
	if diff := cmp.Diff(want, get(f2)); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}

	buf.Reset()
	if _, err := f2.Write(buf); err != nil {
		t.Fatal(err)
	}
	f3 := readBack(t, buf.Bytes())
	if diff := cmp.Diff(get(f2), get(f3)); diff != "" {
		t.Errorf("second round trip failed (-want +got):\n%s", diff)
	}
}

func TestCaretSlopeDerived(t *testing.T) {
	f := debug.MakeSimpleFont()
	f.ItalicAngle = -10
	f.CaretSlopeRise, f.CaretSlopeRun = 0, 0
	f2 := writeAndRead(t, f)
	rise, run := hmtx.CaretSlope(-10 * math.Pi / 180)
	if f2.CaretSlopeRise != rise || f2.CaretSlopeRun != run {
		t.Errorf("got slope %d/%d, want %d/%d",
			f2.CaretSlopeRise, f2.CaretSlopeRun, rise, run)
	}
	f3 := writeAndRead(t, f2)
	if f3.CaretSlopeRise != rise || f3.CaretSlopeRun != run {
		t.Errorf("slope changed in second round trip: %d/%d",
			f3.CaretSlopeRise, f3.CaretSlopeRun)
	}
}

func TestFamilyClassDerived(t *testing.T) {
	for _, tc := range []struct {
		serif, script bool
		class         int16
	}{{false, false, 0}, {true, false, 3 << 8}, {false, true, 10 << 8}} {
		f := debug.MakeSimpleFont()
		f.IsSerif, f.IsScript, f.FamilyClass = tc.serif, tc.script, 0
		f2 := writeAndRead(t, f)
		if f2.FamilyClass != tc.class || f2.IsSerif != tc.serif || f2.IsScript != tc.script {
			t.Errorf("got class %d serif %v script %v, want class %d serif %v script %v",
				f2.FamilyClass, f2.IsSerif, f2.IsScript, tc.class, tc.serif, tc.script)
		}
	}
}

func TestWriteRejectsInvalid(t *testing.T) {
	for _, v := range []string{"ABCDE", "A\x00", "é", "A\x7f"} {
		f := debug.MakeSimpleFont()
		f.Vendor = v
		if _, err := f.Write(io.Discard); err == nil {
			t.Errorf("vendor %q accepted", v)
		}
	}
	for _, v := range []string{"", "A", "ABCD", "A B"} {
		f := debug.MakeSimpleFont()
		f.Vendor = v
		if _, err := f.Write(io.Discard); err != nil {
			t.Errorf("vendor %q rejected: %v", v, err)
		}
	}

	f := debug.MakeSimpleFont()
	f.IsRegular, f.IsItalic = true, true
	if _, err := f.Write(io.Discard); err == nil {
		t.Error("IsRegular with IsItalic accepted")
	}
	f.IsItalic, f.IsOblique = false, true
	if _, err := f.Write(io.Discard); err == nil {
		t.Error("IsRegular with IsOblique accepted")
	}
	f.IsOblique, f.IsBold = false, true
	if _, err := f.Write(io.Discard); err == nil {
		t.Error("IsRegular with IsBold accepted")
	}
}

// A file with the REGULAR bit together with ITALIC, OBLIQUE or BOLD reads as
// a font which can be written, and the second read agrees with the first.
func TestReadRegularWithItalicBold(t *testing.T) {
	for _, bits := range []uint16{0x0041, 0x0060, 0x0061, 0x0240} {
		font := debug.MakeSimpleFont()
		data := editTables(t, font, func(tables map[string][]byte) {
			info, err := os2.Read(bytes.NewReader(tables["OS/2"]))
			if err != nil {
				t.Fatal(err)
			}
			enc, err := info.Encode()
			if err != nil {
				t.Fatal(err)
			}
			enc[62], enc[63] = byte(bits>>8), byte(bits)
			tables["OS/2"] = enc
		})
		f1 := readBack(t, data)
		if f1.IsRegular && (f1.IsItalic || f1.IsOblique || f1.IsBold) {
			t.Errorf("%#x: IsRegular read together with another style flag", bits)
		}
		f2 := writeAndRead(t, f1)
		if f1.IsRegular != f2.IsRegular || f1.IsItalic != f2.IsItalic ||
			f1.IsOblique != f2.IsOblique || f1.IsBold != f2.IsBold {
			t.Errorf("%#x: style flags changed in round trip", bits)
		}
	}
}
