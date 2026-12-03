// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package os2

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func FuzzOS2(f *testing.F) {
	data, err := (&Info{IsWWS: true, OpticalSize: OpticalSize{Lower: 120, Upper: 200}}).Encode()
	if err != nil {
		f.Fatal(err)
	}
	f.Add(data)
	f.Fuzz(func(t *testing.T, in []byte) {
		i1, err := Read(bytes.NewReader(in))
		if err != nil {
			return
		}

		buf, err := i1.Encode()
		if err != nil {
			t.Fatal(err)
		}
		i2, err := Read(bytes.NewReader(buf))
		if err != nil {
			t.Fatal(err)
		}

		if diff := cmp.Diff(i1, i2); diff != "" {
			t.Errorf("round trip failed (-want +got):\n%s", diff)
		}
	})
}

// TestWinMetricsUnsigned checks that usWinAscent and usWinDescent values
// beyond the int16 range are read and written correctly.
func TestWinMetricsUnsigned(t *testing.T) {
	info := &Info{WinAscent: 40000, WinDescent: 65535}
	got, err := Read(bytes.NewReader(encode(t, info)))
	if err != nil {
		t.Fatal(err)
	}
	if got.WinAscent != 40000 || got.WinDescent != 65535 {
		t.Errorf("got WinAscent %d, WinDescent %d; want 40000, 65535",
			got.WinAscent, got.WinDescent)
	}
}

func TestOpticalSizeRoundTrip(t *testing.T) {
	info := &Info{
		Vendor:      "ABCD",
		IsWWS:       true,
		OpticalSize: OpticalSize{Lower: 80, Upper: 240},
	}
	got, err := Read(bytes.NewReader(encode(t, info)))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(info, got); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}
}

// With the zero value, and with AllSizes, the table has version 4 and reads
// back as AllSizes, the range from 0 to 0xFFFF.
func TestOpticalSizeUnrestricted(t *testing.T) {
	want := OpticalSize{Lower: 0, Upper: 0xFFFF}
	for _, size := range []OpticalSize{{}, {Lower: 0, Upper: 0xFFFF}} {
		data := encode(t, &Info{OpticalSize: size})
		if version := uint16(data[0])<<8 | uint16(data[1]); version != 4 {
			t.Errorf("%v: version = %d, want 4", size, version)
		}
		got, err := Read(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got.OpticalSize); diff != "" {
			t.Errorf("%v: optical size (-want +got):\n%s", size, diff)
		}
		if got.IsWWS {
			t.Errorf("%v: unexpected WWS flag", size)
		}
	}
}

// encode encodes info, failing the test on error.
func encode(t *testing.T, info *Info) []byte {
	t.Helper()
	data, err := info.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// checkReadWriteRead checks that data can be read and that a read-write-read
// cycle is stable.
func checkReadWriteRead(t *testing.T, data []byte) {
	t.Helper()
	i1, err := Read(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	i2, err := Read(bytes.NewReader(encode(t, i1)))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(i1, i2); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}
}

func TestOpticalSizeMalformed(t *testing.T) {
	cases := []OpticalSize{
		{Lower: 100, Upper: 100},
		{Lower: 200, Upper: 100},
		{Lower: 0, Upper: 0},
		{Lower: 0, Upper: 1},
	}
	data := encode(t, &Info{OpticalSize: OpticalSize{Lower: 80, Upper: 240}})
	n := len(data)
	for _, c := range cases {
		binary.BigEndian.PutUint16(data[n-4:], c.Lower)
		binary.BigEndian.PutUint16(data[n-2:], c.Upper)
		checkReadWriteRead(t, data)
	}
}

func TestEncodeInvalidOpticalSize(t *testing.T) {
	info := &Info{OpticalSize: OpticalSize{Lower: 200, Upper: 100}}
	if _, err := info.Encode(); err == nil {
		t.Error("invalid optical size range accepted")
	}
}

// TestStyleFlags checks that the style flags are read back as written, and
// that IsRegular cannot be combined with IsBold or IsItalic.
func TestStyleFlags(t *testing.T) {
	valid := []*Info{
		{IsRegular: true},
		{IsRegular: true, IsOblique: true},
		{IsBold: true},
		{IsItalic: true},
		{IsBold: true, IsItalic: true, IsOblique: true},
	}
	for _, info := range valid {
		got, err := Read(bytes.NewReader(encode(t, info)))
		if err != nil {
			t.Fatal(err)
		}
		if got.IsRegular != info.IsRegular || got.IsBold != info.IsBold ||
			got.IsItalic != info.IsItalic || got.IsOblique != info.IsOblique {
			t.Errorf("style flags of %+v not preserved", info)
		}
	}

	invalid := []*Info{
		{IsRegular: true, IsBold: true},
		{IsRegular: true, IsItalic: true},
	}
	for _, info := range invalid {
		if _, err := info.Encode(); err == nil {
			t.Errorf("IsRegular=%t IsBold=%t IsItalic=%t accepted",
				info.IsRegular, info.IsBold, info.IsItalic)
		}
	}
}

func TestVendor(t *testing.T) {
	for _, v := range []string{"", "A", "AB C", "ABCD"} {
		got, err := Read(bytes.NewReader(encode(t, &Info{Vendor: v})))
		if err != nil {
			t.Fatal(err)
		}
		if got.Vendor != v {
			t.Errorf("vendor %q read back as %q", v, got.Vendor)
		}
	}
	for _, v := range []string{"ABCDE", "AB\x01", "\u00e9"} {
		if _, err := (&Info{Vendor: v}).Encode(); err == nil {
			t.Errorf("vendor %q accepted", v)
		}
	}
}

// A vendor identifier with bytes outside printable ASCII can be read, and a
// read-write-read cycle is stable.
func TestVendorMalformed(t *testing.T) {
	data := encode(t, &Info{Vendor: "ABCD"})
	off := bytes.Index(data, []byte("ABCD"))
	data[off+1] = 0x01
	checkReadWriteRead(t, data)
}

// A table which ends inside a group of fields can be read.
func TestTruncated(t *testing.T) {
	data := encode(t, &Info{
		Vendor:      "ABCD",
		WeightClass: 700,
		OpticalSize: OpticalSize{Lower: 80, Upper: 240},
	})
	for n := binary.Size(&v0Data{}); n < len(data); n++ {
		checkReadWriteRead(t, data[:n])
	}
}

// oldVersion returns data, which must be a version 4 table, as a table of the
// given older version.
func oldVersion(data []byte, version uint16) []byte {
	n := binary.Size(&v0Data{}) + binary.Size(&v0MsData{})
	if version >= 1 {
		n += 8 // code page range
	}
	if version >= 2 {
		n = len(data)
	}
	data = bytes.Clone(data[:n])
	binary.BigEndian.PutUint16(data, version)
	return data
}

// A version 1 table has a code page range.
func TestVersion1CodePageRange(t *testing.T) {
	info := &Info{CodePageRange: 1<<0 | 1<<20 | 1<<40}
	got, err := Read(bytes.NewReader(oldVersion(encode(t, info), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if got.CodePageRange != info.CodePageRange {
		t.Errorf("CodePageRange = %x, want %x", got.CodePageRange, info.CodePageRange)
	}
}

// The fsType bits 8 and 9 are defined from version 2 on.
func TestEmbeddingBits(t *testing.T) {
	data := encode(t, &Info{PermNoSubsetting: true, PermOnlyBitmap: true})
	for _, tc := range []struct {
		version uint16
		want    bool
	}{{1, false}, {2, true}, {4, true}} {
		got, err := Read(bytes.NewReader(oldVersion(data, tc.version)))
		if err != nil {
			t.Fatal(err)
		}
		if got.PermNoSubsetting != tc.want || got.PermOnlyBitmap != tc.want {
			t.Errorf("version %d: no subsetting %t, only bitmap %t, want %t",
				tc.version, got.PermNoSubsetting, got.PermOnlyBitmap, tc.want)
		}
	}
}
