// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"strings"
	"testing"

	"seehuhn.de/go/sfnt/cmap"
	"seehuhn.de/go/sfnt/glyf"
	"seehuhn.de/go/sfnt/glyph"
	"seehuhn.de/go/sfnt/opentype/coverage"
	"seehuhn.de/go/sfnt/opentype/gtab"
	"seehuhn.de/go/sfnt/post"
)

// makeNameTestFont returns a three-glyph font where the last glyph has no
// name, so that MakeGlyphNames tries to infer the missing name.
func makeNameTestFont() *Font {
	return &Font{
		UnitsPerEm: 1000,
		Outlines: &glyf.Outlines{
			Glyphs: glyf.Glyphs{{}, {}, {}},
			Names:  []string{".notdef", "A", ""},
		},
	}
}

// TestMakeGlyphNamesInvalidCMap tests that glyph IDs beyond the end of the
// font are ignored when names are inferred from the cmap table.
func TestMakeGlyphNamesInvalidCMap(t *testing.T) {
	f := makeNameTestFont()
	f.CMapTable = cmap.Table{
		{PlatformID: 3, EncodingID: 1}: mustEncodeCMap(t, cmap.Format4{'B': glyph.ID(5000)}),
	}

	names := f.MakeGlyphNames()
	if len(names) != 3 {
		t.Fatalf("got %d names, want 3", len(names))
	}
}

// TestMakeGlyphNamesInvalidGsub tests that glyph IDs beyond the end of the
// font are ignored when names are inferred from the GSUB table.
func TestMakeGlyphNamesInvalidGsub(t *testing.T) {
	subtables := []gtab.Subtable{
		&gtab.Gsub1_1{
			Cov:   coverage.Set{1: true, 5000: true},
			Delta: 5000,
		},
		&gtab.Gsub1_2{
			Cov:                coverage.Table{1: 0, 5000: 1},
			SubstituteGlyphIDs: []glyph.ID{5001, 2},
		},
		&gtab.Gsub3_1{
			Cov:        coverage.Table{1: 0, 5000: 1},
			Alternates: [][]glyph.ID{{5002}, {2}},
		},
		&gtab.Gsub4_1{
			Cov: coverage.Table{1: 0, 5000: 1},
			Repl: [][]gtab.Ligature{
				{{In: []glyph.ID{5003}, Out: 2}, {In: []glyph.ID{1}, Out: 5004}},
				{{In: []glyph.ID{1}, Out: 2}},
			},
		},
	}

	for _, subtable := range subtables {
		f := makeNameTestFont()
		f.Gsub = &gtab.Info{
			LookupList: gtab.LookupList{
				&gtab.LookupTable{Subtables: []gtab.Subtable{subtable}},
			},
		}

		names := f.MakeGlyphNames()
		if len(names) != 3 {
			t.Fatalf("%T: got %d names, want 3", subtable, len(names))
		}
	}
}

// TestMakeGlyphNamesValid checks that MakeGlyphNames returns distinct, valid
// glyph names, keeps the valid existing names, and never renames a glyph
// which has a name.
func TestMakeGlyphNamesValid(t *testing.T) {
	long := strings.Repeat("a", 40)
	f := &Font{
		UnitsPerEm: 1000,
		Outlines: &glyf.Outlines{
			Glyphs: glyf.Glyphs{{}, {}, {}, {}, {}, {}},
			Names:  []string{".notdef", "bad name", long, "", "keep", "keep"},
		},
		Gsub: &gtab.Info{
			LookupList: gtab.LookupList{
				&gtab.LookupTable{Subtables: []gtab.Subtable{
					&gtab.Gsub4_1{
						Cov: coverage.Table{2: 0},
						Repl: [][]gtab.Ligature{{
							// the derived name long+"_"+long has 81 characters, too many
							{In: []glyph.ID{2}, Out: 3},
							// glyph 4 already has a name
							{In: []glyph.ID{2, 2}, Out: 4},
						}},
					},
				}},
			},
		},
	}

	names := f.MakeGlyphNames()
	if len(names) != 6 {
		t.Fatalf("got %d names, want 6", len(names))
	}
	seen := make(map[string]bool)
	for gid, name := range names {
		if !post.IsValidGlyphName(name) {
			t.Errorf("glyph %d: invalid name %q", gid, name)
		}
		if seen[name] {
			t.Errorf("glyph %d: duplicate name %q", gid, name)
		}
		seen[name] = true
	}
	if names[2] != long || names[4] != "keep" {
		t.Errorf("existing names not kept: %q", names)
	}
}
