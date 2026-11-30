// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package name

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"seehuhn.de/go/sfnt/cmap"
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

	f.Fuzz(func(t *testing.T, in []byte) {
		n1, err := Decode(in)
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
		n2, err := Decode(buf)
		if err != nil {
			t.Fatal(err)
		}

		if diff := cmp.Diff(n1, n2); diff != "" {
			t.Errorf("different (-old +new):\n%s", diff)
		}
	})
}

// A Macintosh record is written in MacRoman, which covers the Latin scripts
// only, and [mac.Encode] substitutes for what it cannot represent rather than
// failing.  Such a string is left out of the Macintosh record, since a reader
// would otherwise take the substitutions for the name.  This also keeps the
// Macintosh and Windows records of name ID 6 saying the same thing, which the
// OpenType specification requires of them.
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

			back, err := Decode(mustEncode(t, info))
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

	back, err := Decode(mustEncode(t, info))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(tbl, back.Windows["en-US"]); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}
}
