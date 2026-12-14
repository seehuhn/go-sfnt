// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package name

import (
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"seehuhn.de/go/membudget"
	"seehuhn.de/go/sfnt/cmap"
	"seehuhn.de/go/sfnt/parser"
)

func TestUTF16(t *testing.T) {
	cases := []string{
		"",
		"hello",
		"♠♡♢♣",
	}
	for _, c := range cases {
		buf := utf16Encode(c)
		d := utf16Decode(buf)
		if d != c {
			t.Errorf("%q -> % x -> %q", c, buf, d)
		}
	}
}

func TestUTF16Decode(t *testing.T) {
	for _, tc := range []struct {
		in   []byte
		want string
	}{
		{[]byte{0xD8, 0x3D, 0xDE, 0x00}, "\U0001F600"}, // surrogate pair
		{[]byte{0xD8, 0x3D, 0x00, 0x41}, "\uFFFDA"},    // unpaired high surrogate
		{[]byte{0xDE, 0x00, 0x00, 0x41}, "\uFFFDA"},    // unpaired low surrogate
		{[]byte{0xD8, 0x3D}, "\uFFFD"},                 // high surrogate at the end
		{[]byte{0x00, 0x41, 0x00}, "A"},                // odd trailing byte
	} {
		if got := utf16Decode(tc.in); got != tc.want {
			t.Errorf("% x: got %q, want %q", tc.in, got, tc.want)
		}
		if got := utf16Len(tc.in); got != len(tc.want) {
			t.Errorf("% x: length %d, want %d", tc.in, got, len(tc.want))
		}
	}
}

func TestMacRomanDecode(t *testing.T) {
	in := []byte{'A', 0x8A, 0xAA, 0xDB}
	want := "Aä™€"
	if got := macRomanDecode(in); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := macRomanLen(in); got != len(want) {
		t.Errorf("length %d, want %d", got, len(want))
	}
}

// sharedStorage returns a "name" table with as many records as the header
// allows, each with its own name ID, all pointing at the same string of
// almost 64 KiB.
func sharedStorage(platformID, encodingID, languageID uint16, fill []byte) []byte {
	numRec := (0xFFFF - 6) / 12
	storageOffset := 6 + 12*numRec
	data := make([]byte, storageOffset+0xFFFE)
	binary.BigEndian.PutUint16(data[2:], uint16(numRec))
	binary.BigEndian.PutUint16(data[4:], uint16(storageOffset))
	for i := range numRec {
		rec := data[6+12*i:]
		binary.BigEndian.PutUint16(rec[0:], platformID)
		binary.BigEndian.PutUint16(rec[2:], encodingID)
		binary.BigEndian.PutUint16(rec[4:], languageID)
		binary.BigEndian.PutUint16(rec[6:], uint16(256+i))
		binary.BigEndian.PutUint16(rec[8:], 0xFFFE)
	}
	for i := storageOffset; i < len(data); i += len(fill) {
		copy(data[i:], fill)
	}
	return data
}

// Records which share their string storage cost the budget once.
func TestDecodeSharedStorage(t *testing.T) {
	data := sharedStorage(3, 1, 0x0409, []byte{0x20, 0xAC})
	info, err := decode(data)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Repeat("€", 0xFFFE/2)
	tbl := info.Windows["en-US"]
	if tbl == nil || len(tbl.Extra) != (0xFFFF-6)/12 {
		t.Fatal("records lost")
	}
	for id, val := range tbl.Extra {
		if val != want {
			t.Fatalf("name %d changed", id)
		}
	}

	back, err := decode(mustEncode(t, info))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(info, back); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}
}

// Overlapping strings cannot make the decoded names exceed the budget.
func TestDecodeOverlapExceedsBudget(t *testing.T) {
	for _, tc := range []struct {
		label                            string
		platformID, encodingID, language uint16
		fill                             []byte
	}{
		{"Unicode", 0, 4, 0, []byte{0x20, 0xAC}},
		{"Macintosh", 1, 0, 0, []byte{0xAA}},
		{"Macintosh Chinese", 1, 25, 33, []byte{0xd6, 0xd0}},
		{"Windows", 3, 1, 0x0409, []byte{0x20, 0xAC}},
	} {
		data := sharedStorage(tc.platformID, tc.encodingID, tc.language, tc.fill)
		// each record starts one character later than the one before
		step := len(tc.fill)
		numRec := int(binary.BigEndian.Uint16(data[2:]))
		for i := range numRec {
			rec := data[6+12*i:]
			binary.BigEndian.PutUint16(rec[8:], uint16(0xFFFE-step*i))
			binary.BigEndian.PutUint16(rec[10:], uint16(step*i))
		}

		_, err := decode(data)
		if !errors.Is(err, membudget.ErrExceeded) {
			t.Errorf("%s: error %v, want %v", tc.label, err, membudget.ErrExceeded)
		}
	}
}

func TestLanguageTagsRoundTrip(t *testing.T) {
	info := &Info{
		Unicode: Tables{"und": {Family: "字😀"}, "zh-Hant-HK": {Family: "字體"}},
		Mac:     Tables{"en-x-test": {Family: "Grüße"}},
		Windows: Tables{"en-x-test": {Family: "字😀"}, "zh-Hant-HK": {Family: "字體"}},
	}
	for _, enc := range []uint16{0, 1, 10} {
		data, err := info.Encode(enc)
		if err != nil {
			t.Fatal(err)
		}
		if binary.BigEndian.Uint16(data) != 1 {
			t.Fatal("expected format 1 for custom language tags")
		}
		back, err := decode(data)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(info, back); diff != "" {
			t.Errorf("encoding %d (-want +got):\n%s", enc, diff)
		}
	}
}

func FuzzNames(f *testing.F) {
	info := &Info{
		Mac: Tables{
			"en": {
				Copyright:   "Copyright (c) 2022 Jochen Voss <voss@seehuhn.de>",
				Description: "This is a test.",
			},
			"de": {
				Copyright:   "Copyright (c) 2022 Jochen Voss <voss@seehuhn.de>",
				Description: "Dies ist ein Test.",
			},
		},
		Windows: Tables{
			"en-US": {
				Copyright:   "Copyright (c) 2022 Jochen Voss <voss@seehuhn.de>",
				Description: "This is a test.",
			},
			"de-DE": {
				Copyright:   "Copyright (c) 2022 Jochen Voss <voss@seehuhn.de>",
				Description: "Dies ist ein Test.",
			},
		},
	}
	f.Add(mustEncode(f, info))
	info.Unicode = Tables{"und": {Family: "字体"}, "zh-Hant-HK": {Family: "字體"}}
	f.Add(mustEncode(f, info))

	f.Fuzz(func(t *testing.T, in []byte) {
		n1, err := decode(in)
		if err != nil {
			return
		}

		ss := make(cmap.Table)
		ss[cmap.Key{PlatformID: 3, EncodingID: 1}] = nil

		buf, err := n1.Encode(1)
		if err == ErrTooLarge {
			// overlapping strings can make a table which cannot be rebuilt
			return
		} else if err != nil {
			t.Fatal(err)
		}
		n2, err := decode(buf)
		if err != nil {
			t.Fatal(err)
		}

		if diff := cmp.Diff(n1, n2); diff != "" {
			t.Errorf("different (-old +new):\n%s", diff)
		}
	})
}

// Substituting characters outside MacRoman would make the Macintosh and
// Windows PostScript names disagree.
func TestEncodeOmitsUnrepresentableMacRecords(t *testing.T) {
	for _, tc := range []struct {
		label  string
		psName string
		wantIn bool // is the Macintosh record expected?
	}{
		{"ASCII", "Foo-Regular", true},
		{"Latin-1, which MacRoman covers", "Grüße-Regular", true},
		{"outside MacRoman", "宋体-Regular", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			tbl := &Table{PostScriptName: tc.psName}
			info := &Info{
				Mac:     Tables{"en": tbl},
				Windows: Tables{"en-US": tbl},
			}

			back, err := decode(mustEncode(t, info))
			if err != nil {
				t.Fatal(err)
			}

			var macName string
			if got := back.Mac["en"]; got != nil {
				macName = got.PostScriptName
			}
			if tc.wantIn {
				if macName != tc.psName {
					t.Errorf("the Macintosh record says %q, want %q", macName, tc.psName)
				}
			} else if macName != "" {
				t.Errorf("the Macintosh record says %q, want no record", macName)
			}

			winName := back.Windows["en-US"].PostScriptName
			if winName != tc.psName {
				t.Errorf("the Windows record says %q, want %q", winName, tc.psName)
			}
			if macName != "" && macName != winName {
				t.Errorf("the records disagree: %q and %q", macName, winName)
			}
		})
	}
}

// mustEncode returns the binary form of info.
func mustEncode(t testing.TB, info *Info) []byte {
	t.Helper()
	data, err := info.Encode(1)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Names which exceed the 16-bit lengths and offsets of the table are
// rejected.
func TestEncodeTooLarge(t *testing.T) {
	tag := "x" + strings.Repeat("-a", 20000)
	info := &Info{Unicode: Tables{tag: {Family: "A"}}}
	if _, err := info.Encode(1); err != ErrTooLarge {
		t.Errorf("long language tag: error %v, want ErrTooLarge", err)
	}

	long := strings.Repeat("x", 40000) // 80000 bytes in UTF-16
	manyIDs := make(map[ID]string)
	for i := range 6000 {
		manyIDs[ID(256+i)] = "x"
	}
	for _, tc := range []struct {
		label string
		table *Table
	}{
		{"one long string", &Table{Copyright: long}},
		{"strings beyond the reach of an offset", &Table{
			Copyright: long[:20000], License: long[:20001], Description: long[:20002],
			SampleText: long[:20003],
		}},
		{"too many records", &Table{Extra: manyIDs}},
	} {
		info := &Info{Windows: Tables{"en-US": tc.table}}
		if _, err := info.Encode(1); err != ErrTooLarge {
			t.Errorf("%s: error %v, want ErrTooLarge", tc.label, err)
		}
	}
}

// Strings which fit into the table only if the longest one comes last are
// stored.
func TestEncodeLongestLast(t *testing.T) {
	short := strings.Repeat("a", 16000) // 32000 bytes in UTF-16
	long := strings.Repeat("b", 30000)  // 60000 bytes in UTF-16
	tbl := &Table{Copyright: long, License: short, Description: short + "c"}
	info := &Info{Windows: Tables{"en-US": tbl}}

	back, err := decode(mustEncode(t, info))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(tbl, back.Windows["en-US"]); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}
}

// decode decodes a "name" table with a budget sized as for reading a font.
func decode(data []byte) (*Info, error) {
	return Decode(data, parser.NewBudget(int64(len(data))))
}
