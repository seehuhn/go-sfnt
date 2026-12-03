// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt_test

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"golang.org/x/image/font/gofont/goregular"

	"seehuhn.de/go/sfnt"
	"seehuhn.de/go/sfnt/cmap"
	"seehuhn.de/go/sfnt/glyf"
	"seehuhn.de/go/sfnt/glyph"
)

func TestInstallCMapFormat12(t *testing.T) {
	for name, tc := range map[string]cmap.Format12{
		"bmp":           {'A': 1, 'B': 2, 0xFFFF: 5},
		"supplementary": {'A': 1, 'B': 2, 0x1F600: 7},
		"only high":     {0x1F600: 7},
	} {
		t.Run(name, func(t *testing.T) {
			f := &sfnt.Font{}
			if err := f.InstallCMap(tc); err != nil {
				t.Fatal(err)
			}
			for _, k := range []cmap.Key{{PlatformID: 0, EncodingID: 4}, {PlatformID: 3, EncodingID: 10}} {
				s, err := f.CMapTable.Get(k)
				if err != nil {
					t.Fatal(err)
				}
				if _, ok := s.(cmap.Format12); !ok {
					t.Errorf("%v: got %T", k, s)
				}
				for r, g := range tc {
					if s.Lookup(rune(r)) != g {
						t.Errorf("%v: lookup %U wrong", k, r)
					}
				}
			}
			wantBMP := map[uint16]glyph.ID{}
			for r, g := range tc {
				if r <= 0xFFFF {
					wantBMP[uint16(r)] = g
				}
			}
			for _, k := range []cmap.Key{{PlatformID: 0, EncodingID: 3}, {PlatformID: 3, EncodingID: 1}} {
				s, err := f.CMapTable.Get(k)
				if len(wantBMP) == 0 {
					if err == nil {
						t.Errorf("%v: unexpected subtable", k)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				f4, ok := s.(cmap.Format4)
				if !ok {
					t.Fatalf("%v: got %T", k, s)
				}
				if diff := cmp.Diff(cmap.Format4(wantBMP), f4); diff != "" {
					t.Errorf("%v differs (-want +got):\n%s", k, diff)
				}
			}
			if s, err := f.CMapTable.GetBest(); err != nil {
				t.Error(err)
			} else {
				for r, g := range tc {
					if s.Lookup(rune(r)) != g {
						t.Errorf("best: lookup %U wrong", r)
					}
				}
			}
		})
	}
}

func TestInstallCMapFormat4(t *testing.T) {
	f := &sfnt.Font{}
	if err := f.InstallCMap(cmap.Format4{'A': 1, 'B': 2}); err != nil {
		t.Fatal(err)
	}
	if len(f.CMapTable) != 2 {
		t.Fatalf("got %d subtables", len(f.CMapTable))
	}
	for _, k := range []cmap.Key{{PlatformID: 0, EncodingID: 3}, {PlatformID: 3, EncodingID: 1}} {
		s, err := f.CMapTable.Get(k)
		if err != nil {
			t.Fatal(err)
		}
		if s.Lookup('B') != 2 {
			t.Errorf("%v: lookup wrong", k)
		}
	}
}

// TestInstallCMapFormat12Large checks that a format 12 subtable is installed
// on its own when its BMP mappings do not fit into a format 4 subtable.
func TestInstallCMapFormat12Large(t *testing.T) {
	s := cmap.Format12{0x1F600: 1}
	for c := uint32(0x20); c < 0xD800; c++ {
		s[c] = glyph.ID(c*7919%60000 + 1)
	}
	bmp := cmap.Format4{}
	for c, gid := range s {
		if c <= 0xFFFF {
			bmp[uint16(c)] = gid
		}
	}
	if _, err := bmp.Encode(0); err == nil {
		t.Fatal("test mapping fits into format 4")
	}

	f := &sfnt.Font{}
	if err := f.InstallCMap(s); err != nil {
		t.Fatal(err)
	}
	best, err := f.CMapTable.GetBest()
	if err != nil {
		t.Fatal(err)
	}
	for c, gid := range s {
		if got := best.Lookup(rune(c)); got != gid {
			t.Fatalf("lookup %U: got %d, want %d", c, got, gid)
		}
	}
}

// Glyph names survive a round trip, including glyphs without a name, and
// names which cannot be stored in the "post" table are rejected.
func TestWriteGlyphNames(t *testing.T) {
	f := readBack(t, goregular.TTF)
	o := f.Outlines.(*glyf.Outlines)
	names := make([]string, len(o.Glyphs))
	names[0] = ".notdef"
	for i := 1; i < len(names); i++ {
		if i%3 != 0 {
			names[i] = fmt.Sprintf("g%d", i)
		}
	}
	names[1] = strings.Repeat("x", 63)
	o.Names = names

	got := writeAndRead(t, f).Outlines.(*glyf.Outlines).Names
	if diff := cmp.Diff(names, got); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}

	for _, bad := range []string{"a b", strings.Repeat("x", 64), "é"} {
		o.Names = slices.Clone(names)
		o.Names[2] = bad
		if _, err := f.Write(io.Discard); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
	}
}
