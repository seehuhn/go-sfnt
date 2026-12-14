// Copyright 2023 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"seehuhn.de/go/geom/matrix"
	"seehuhn.de/go/postscript/cid"
	"seehuhn.de/go/postscript/type1"
	"seehuhn.de/go/sfnt/cff"
	"seehuhn.de/go/sfnt/cmap"
	"seehuhn.de/go/sfnt/glyf"
	"seehuhn.de/go/sfnt/glyph"
	"seehuhn.de/go/sfnt/header"
	"seehuhn.de/go/sfnt/hmtx"
	"seehuhn.de/go/sfnt/name"
	"seehuhn.de/go/sfnt/opentype/classdef"
	"seehuhn.de/go/sfnt/opentype/coverage"
	"seehuhn.de/go/sfnt/opentype/gdef"
	"seehuhn.de/go/sfnt/opentype/gtab"
	"seehuhn.de/go/sfnt/parser"
)

// TestFDSelect tests that the FDSelect function in subsetted fonts is correct.
func TestFDSelect(t *testing.T) {
	// Construct a CID-keyed CFF font with several FDs.
	o1 := &cff.Outlines{}
	for i := range 10 {
		g := cff.NewGlyph(fmt.Sprintf("orig%d", i), 100*float64(i))
		g.MoveTo(0, 0)
		g.LineTo(100*float64(i), 0)
		g.LineTo(100*float64(i), 500)
		g.LineTo(0, 500)
		o1.Glyphs = append(o1.Glyphs, g)
		o1.Private = append(o1.Private, &type1.PrivateDict{
			StdHW: float64(10*i + 1),
		})
		o1.FontMatrices = append(o1.FontMatrices, matrix.Identity)
	}
	o1.FDSelect = func(gid glyph.ID) int {
		return int(gid) % 10
	}
	o1.ROS = &cid.SystemInfo{
		Registry:   "Seehuhn",
		Ordering:   "Sonderbar",
		Supplement: 0,
	}
	o1.GIDToCID = make([]cid.CID, 10)
	for i := range 10 {
		o1.GIDToCID[i] = cid.CID(i)
	}
	i1 := &Font{
		Names:      name.English(name.Table{Family: "Test"}),
		UnitsPerEm: 1000,
		Outlines:   o1,
	}

	ss := []glyph.ID{0, 3, 5, 4}
	i2, err := i1.Subset(ss)
	if err != nil {
		t.Fatal(err)
	}
	o2 := i2.Outlines.(*cff.Outlines)

	if len(o2.Private) != len(ss) {
		t.Fatalf("expected %d FDs, got %d", len(ss), len(o2.Private))
	}
	if len(o2.GIDToCID) != len(ss) {
		t.Fatalf("expected %d Gid2Cid entries, got %d", len(ss), len(o2.GIDToCID))
	}
	for i, info := range []*Font{i1, i2} {
		o := info.Outlines.(*cff.Outlines)
		for gidInt, cid := range o.GIDToCID {
			gid := glyph.ID(gidInt)
			w := info.GlyphWidth(gid)
			if math.Abs(w-100*float64(cid)) > 0.5 {
				t.Errorf("%d: wrong glyph %s@%d, expected width %v, got %v",
					i, o.Glyphs[gid].Name, gid, 100*cid, w)
				continue
			}
			fd := o.Private[o.FDSelect(gid)]
			if fd.StdHW != float64(10*int(cid)+1) {
				t.Errorf("%d: wrong FD for glyph %s@%d, expected StdHW %d, got %f",
					i, o.Glyphs[gid].Name, gid, 10*int(cid)+1, fd.StdHW)
			}
		}
	}
}

// TestCIDPerFDMatrixRoundTrip checks that a CID-keyed CFF font whose FDs
// use distinct FontMatrices survives an OpenType round-trip with correct
// hmtx widths.  The hmtx table is in UnitsPerEm; before per-FD matrices
// were composed in WidthsPDF/makeHmtx, hmtx widths were emitted in
// FD-local CFF units instead, and glyphs in any FD whose matrix differed
// from the typical 1/1000 had wrong advances.
//
// A pure round-trip would be symmetrically broken (read inverts write), so
// this test inspects the intermediate hmtx table to confirm the encoded
// widths are in UnitsPerEm.  The glyph widths in CFF design units are
// also checked after re-reading.
func TestCIDPerFDMatrixRoundTrip(t *testing.T) {
	// FD 0: standard 1/1000 matrix.
	// FD 1: 2/1000 matrix -- a CFF design unit in FD 1 spans twice as much
	// text space as a CFF design unit in FD 0.
	o := &cff.Outlines{
		ROS: &cid.SystemInfo{
			Registry:   "Test",
			Ordering:   "Identity",
			Supplement: 0,
		},
		Private: []*type1.PrivateDict{
			{StdHW: 50},
			{StdHW: 50},
		},
		FontMatrices: []matrix.Matrix{
			{0.001, 0, 0, 0.001, 0, 0},
			{0.002, 0, 0, 0.002, 0, 0},
		},
		FDSelect: func(gid glyph.ID) int {
			return int(gid) & 1
		},
	}
	// Width values chosen so that every glyph advances 0.5 em in text space,
	// i.e. hmtx widths should all be 500 for UnitsPerEm = 1000.
	cffWidths := []float64{500, 250, 500, 250}
	for i, w := range cffWidths {
		g := cff.NewGlyph(fmt.Sprintf("c%d", i), w)
		g.MoveTo(0, 0)
		g.LineTo(w, 0)
		g.LineTo(w, 100)
		g.LineTo(0, 100)
		o.Glyphs = append(o.Glyphs, g)
	}
	o.GIDToCID = []cid.CID{0, 1, 2, 3}

	src := &Font{
		FontName:   "Test",
		Names:      name.English(name.Table{Family: "Test"}),
		UnitsPerEm: 1000,
		FontMatrix: matrix.Identity,
		Ascent:     800,
		Descent:    -200,
		Outlines:   o,
	}

	var buf bytes.Buffer
	if _, err := src.Write(&buf); err != nil {
		t.Fatal(err)
	}

	// inspect intermediate hmtx
	dir, err := header.Read(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	hheaData, err := dir.ReadTableBytes(bytes.NewReader(buf.Bytes()), "hhea")
	if err != nil {
		t.Fatal(err)
	}
	hmtxData, err := dir.ReadTableBytes(bytes.NewReader(buf.Bytes()), "hmtx")
	if err != nil {
		t.Fatal(err)
	}
	hm, err := hmtx.Decode(hheaData, hmtxData)
	if err != nil {
		t.Fatal(err)
	}
	for gid := range cffWidths {
		// expected = round(text-space advance * UnitsPerEm) = 0.5 * 1000
		if hm.Widths[gid] != 500 {
			t.Errorf("hmtx[%d] = %d, want 500", gid, hm.Widths[gid])
		}
	}

	// round-trip
	dstData := buf.Bytes()
	dst, err := Read(bytes.NewReader(dstData), parser.NewBudget(int64(len(dstData))))
	if err != nil {
		t.Fatal(err)
	}
	dstOutlines, ok := dst.Outlines.(*cff.Outlines)
	if !ok {
		t.Fatalf("expected CFF outlines after round trip, got %T", dst.Outlines)
	}
	if !dstOutlines.IsCIDKeyed() {
		t.Fatal("CID-keyed structure lost on round trip")
	}
	for gid, want := range cffWidths {
		if got := dstOutlines.Glyphs[gid].Width; math.Abs(got-want) > 0.5 {
			t.Errorf("gid %d: CFF width %g, want %g", gid, got, want)
		}
	}

	// per-glyph PDF advance preserved
	for gid := range cffWidths {
		want := src.GlyphWidthPDF(glyph.ID(gid))
		got := dst.GlyphWidthPDF(glyph.ID(gid))
		if math.Abs(got-want) > 0.5 {
			t.Errorf("gid %d: GlyphWidthPDF = %g, want %g", gid, got, want)
		}
	}
}

// TestSubsetCMap checks that cmap subtables retain mappings for included glyphs,
// remap their glyph IDs, and survive an OpenType round trip.
func TestSubsetCMap(t *testing.T) {
	key4 := cmap.Key{PlatformID: 3, EncodingID: 1}
	key12 := cmap.Key{PlatformID: 3, EncodingID: 10}

	font := ttfFixture(t)
	font.CMapTable = cmap.Table{
		key4: mustEncodeCMap(t, cmap.Format4{
			'A': 3,
			'B': 7,
			'C': 9,
			'D': 11,
		}),
		key12: mustEncodeCMap(t, cmap.Format12{
			0x1F600: 7,
			0x1F601: 9,
			0x1F602: 11,
		}),
	}

	subset, err := font.Subset([]glyph.ID{0, 9, 3, 7})
	if err != nil {
		t.Fatal(err)
	}

	check := func(t *testing.T, font *Font) {
		t.Helper()
		if len(font.CMapTable) != 2 {
			t.Fatalf("got %d cmap subtables, want 2", len(font.CMapTable))
		}

		format4, err := font.CMapTable.Get(key4)
		if err != nil {
			t.Fatal(err)
		}
		for char, want := range map[rune]glyph.ID{
			'A': 2,
			'B': 3,
			'C': 1,
			'D': 0,
		} {
			if got := format4.Lookup(char); got != want {
				t.Errorf("format 4 lookup %U = %d, want %d", char, got, want)
			}
		}

		format12, err := font.CMapTable.Get(key12)
		if err != nil {
			t.Fatal(err)
		}
		for char, want := range map[rune]glyph.ID{
			0x1F600: 3,
			0x1F601: 1,
			0x1F602: 0,
		} {
			if got := format12.Lookup(char); got != want {
				t.Errorf("format 12 lookup %U = %d, want %d", char, got, want)
			}
		}
	}

	t.Run("subset", func(t *testing.T) {
		check(t, subset)
	})
	t.Run("round trip", func(t *testing.T) {
		check(t, writeReadTTF(t, subset))
	})
}

// TestSubsetPreservesVerticalMetrics checks that subsetting does not replace
// the hhea or OS/2 Windows metrics with typographic or glyph bounding-box values.
func TestSubsetPreservesVerticalMetrics(t *testing.T) {
	font := ttfFixture(t)
	font.Ascent = 800
	font.Descent = -200
	font.LineGap = 40
	font.HheaAscent = 900
	font.HheaDescent = -250
	font.HheaLineGap = 20
	font.WinAscent = 1000
	font.WinDescent = 300

	subset, err := font.Subset([]glyph.ID{0, 1})
	if err != nil {
		t.Fatal(err)
	}
	got := writeReadTTF(t, subset)

	if got.Ascent != font.Ascent || got.Descent != font.Descent || got.LineGap != font.LineGap {
		t.Errorf("typographic metrics = (%d, %d, %d), want (%d, %d, %d)",
			got.Ascent, got.Descent, got.LineGap,
			font.Ascent, font.Descent, font.LineGap)
	}
	if got.HheaAscent != font.HheaAscent || got.HheaDescent != font.HheaDescent || got.HheaLineGap != font.HheaLineGap {
		t.Errorf("hhea metrics = (%d, %d, %d), want (%d, %d, %d)",
			got.HheaAscent, got.HheaDescent, got.HheaLineGap,
			font.HheaAscent, font.HheaDescent, font.HheaLineGap)
	}
	if got.WinAscent != font.WinAscent || got.WinDescent != font.WinDescent {
		t.Errorf("Windows metrics = (%d, %d), want (%d, %d)",
			got.WinAscent, got.WinDescent,
			font.WinAscent, font.WinDescent)
	}
}

// TestIsFixedPitchCIDPerFDMatrix checks that IsFixedPitch sees through
// per-FD font matrices: glyphs whose CFF design-unit widths differ but
// whose text-space advances are equal must count as fixed pitch.
func TestIsFixedPitchCIDPerFDMatrix(t *testing.T) {
	o := &cff.Outlines{
		ROS: &cid.SystemInfo{Registry: "T", Ordering: "I"},
		Private: []*type1.PrivateDict{
			{StdHW: 50},
			{StdHW: 50},
		},
		FontMatrices: []matrix.Matrix{
			{0.001, 0, 0, 0.001, 0, 0},
			{0.002, 0, 0, 0.002, 0, 0},
		},
		FDSelect: func(gid glyph.ID) int { return int(gid) & 1 },
	}
	for i, w := range []float64{500, 250, 500, 250} {
		o.Glyphs = append(o.Glyphs, cff.NewGlyph(fmt.Sprintf("c%d", i), w))
	}
	o.GIDToCID = []cid.CID{0, 1, 2, 3}
	f := &Font{
		Names:      name.English(name.Table{Family: "Test"}),
		UnitsPerEm: 1000,
		FontMatrix: matrix.Identity,
		Outlines:   o,
	}
	if !f.IsFixedPitch() {
		t.Errorf("IsFixedPitch=false, want true (all glyphs advance 0.5 em)")
	}

	// Sanity check: a varying-width version should be detected as variable.
	o.Glyphs[2].Width = 600
	if f.IsFixedPitch() {
		t.Errorf("IsFixedPitch=true, want false (gid 2 advances 0.6 em)")
	}
}

// TestSubsetCMapMac checks that subsetting keeps the character codes of
// Macintosh cmap subtables, which use Mac Roman rather than Unicode codes,
// and that a format 0 subtable is subset rather than causing a panic.
func TestSubsetCMapMac(t *testing.T) {
	key := cmap.Key{PlatformID: 1, EncodingID: 0}

	// glyphs 10, ..., 299 fill the subset, so that old glyph 3 gets the
	// new glyph ID 292, which a format 0 subtable cannot hold
	glyphs := []glyph.ID{0, 7, 12}
	for gid := glyph.ID(10); gid < 300; gid++ {
		if gid != 12 {
			glyphs = append(glyphs, gid)
		}
	}
	glyphs = append(glyphs, 3)

	type testCase struct {
		name  string
		table []byte
		want  map[rune]glyph.ID
	}
	format0 := &cmap.Format0{}
	format0.Data['A'] = 7
	format0.Data[0x80] = 12 // Mac Roman 0x80 is 'Ä'
	format0.Data['B'] = 3
	format0.Data['C'] = 5
	cases := []testCase{
		{
			name: "format 4",
			table: mustEncodeCMap(t, cmap.Format4{
				'A':  7,
				0x80: 12,
				'B':  3,
				'C':  5,
			}),
			want: map[rune]glyph.ID{'A': 1, 'Ä': 2, 'B': 292, 'C': 0},
		},
		{
			name:  "format 0",
			table: mustEncodeCMap(t, format0),
			want:  map[rune]glyph.ID{'A': 1, 'Ä': 2, 'B': 0, 'C': 0},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			font := ttfFixture(t)
			font.CMapTable = cmap.Table{key: tc.table}

			orig, err := font.CMapTable.Get(key)
			if err != nil {
				t.Fatal(err)
			}
			if orig.Lookup('Ä') != 12 {
				t.Fatalf("test setup: 'Ä' maps to %d", orig.Lookup('Ä'))
			}

			subset, err := font.Subset(glyphs)
			if err != nil {
				t.Fatal(err)
			}
			subset = writeReadTTF(t, subset)
			sub, err := subset.CMapTable.Get(key)
			if err != nil {
				t.Fatal(err)
			}
			for r, want := range tc.want {
				if got := sub.Lookup(r); got != want {
					t.Errorf("lookup %q = %d, want %d", r, got, want)
				}
			}
		})
	}
}

// compositeFixture returns a TrueType font in which glyph 10 is built from
// glyph 20, glyph 30 from glyph 40, and glyph 10 is substituted by glyph 30
// in GSUB.  GDEF classes the components as marks, and GPOS adjusts them.
func compositeFixture(t *testing.T) *Font {
	t.Helper()

	font := ttfFixture(t)
	outlines := font.Outlines.(*glyf.Outlines)
	composite := func(component glyph.ID) *glyf.Glyph {
		return &glyf.Glyph{
			Rect16: outlines.Glyphs[component].Rect16,
			Data: glyf.CompositeGlyph{Components: []glyf.GlyphComponent{{
				Flags:      glyf.FlagArgsAreXYValues,
				GlyphIndex: component,
				Data:       []byte{0, 0},
			}}},
		}
	}
	outlines.Glyphs[10] = composite(20)
	outlines.Glyphs[30] = composite(40)

	font.Gsub = wrapLookup(1, &gtab.Gsub1_2{
		Cov:                coverage.Table{10: 0},
		SubstituteGlyphIDs: []glyph.ID{30},
	})
	font.Gpos = wrapLookup(1, &gtab.Gpos1_1{
		Cov:    coverage.Table{20: 0, 40: 1},
		Adjust: &gtab.GposValueRecord{XPlacement: 5},
	})
	font.Gdef = &gdef.Table{
		GlyphClass: classdef.Table{
			10: gdef.GlyphClassBase,
			20: gdef.GlyphClassMark,
			30: gdef.GlyphClassBase,
			40: gdef.GlyphClassMark,
		},
	}
	return font
}

// TestSubsetCompositeComponents checks that glyphs pulled into a subset as
// composite components, also those of GSUB outputs, keep their GDEF and GPOS
// data.
func TestSubsetCompositeComponents(t *testing.T) {
	font := compositeFixture(t)

	subset, err := font.Subset([]glyph.ID{0, 10})
	if err != nil {
		t.Fatal(err)
	}

	// 0 → 0, 10 → 1, GSUB output 30 → 2, components 20 → 3 and 40 → 4
	outlines := subset.Outlines.(*glyf.Outlines)
	if len(outlines.Glyphs) != 5 {
		t.Fatalf("got %d glyphs, want 5", len(outlines.Glyphs))
	}
	if diff := cmp.Diff([]glyph.ID{3}, outlines.Glyphs[1].Components()); diff != "" {
		t.Errorf("components of glyph 1 (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]glyph.ID{4}, outlines.Glyphs[2].Components()); diff != "" {
		t.Errorf("components of glyph 2 (-want +got):\n%s", diff)
	}

	wantClass := classdef.Table{
		1: gdef.GlyphClassBase,
		2: gdef.GlyphClassBase,
		3: gdef.GlyphClassMark,
		4: gdef.GlyphClassMark,
	}
	if diff := cmp.Diff(wantClass, subset.Gdef.GlyphClass); diff != "" {
		t.Errorf("GDEF glyph classes (-want +got):\n%s", diff)
	}

	if len(subset.Gpos.LookupList) != 1 {
		t.Fatalf("got %d GPOS lookups, want 1", len(subset.Gpos.LookupList))
	}
	wantCov := coverage.Table{3: 0, 4: 1}
	gpos := subset.Gpos.LookupList[0].Subtables[0].(*gtab.Gpos1_1)
	if diff := cmp.Diff(wantCov, gpos.Cov); diff != "" {
		t.Errorf("GPOS coverage (-want +got):\n%s", diff)
	}
}

// TestSubsetDeterministic checks that the glyphs added to a subset, as GSUB
// outputs or as composite components, come in a fixed order.
func TestSubsetDeterministic(t *testing.T) {
	font := ttfFixture(t)
	outlines := font.Outlines.(*glyf.Outlines)
	var components []glyf.GlyphComponent
	for gid := glyph.ID(100); gid < 120; gid++ {
		components = append(components, glyf.GlyphComponent{
			Flags:      glyf.FlagArgsAreXYValues,
			GlyphIndex: gid,
			Data:       []byte{0, 0},
		})
	}
	outlines.Glyphs[10] = &glyf.Glyph{
		Rect16: outlines.Glyphs[100].Rect16,
		Data:   glyf.CompositeGlyph{Components: components},
	}
	sub := &gtab.Gsub1_2{Cov: coverage.Table{}}
	for i, gid := range []glyph.ID{11, 12, 13, 14, 15, 16, 17, 18, 19} {
		sub.Cov[gid] = i
		sub.SubstituteGlyphIDs = append(sub.SubstituteGlyphIDs, 200+gid)
	}
	font.Gsub = wrapLookup(1, sub)

	var first []string
	for i := range 20 {
		subset, err := font.Subset([]glyph.ID{0, 10, 19, 15, 11, 17, 13, 12, 18, 14, 16})
		if err != nil {
			t.Fatal(err)
		}
		names := subset.Outlines.(*glyf.Outlines).Names
		if i == 0 {
			first = names
		} else if diff := cmp.Diff(first, names); diff != "" {
			t.Fatalf("glyph order differs between runs (-first +now):\n%s", diff)
		}
	}
}

// TestSubsetCMapFormat6 checks that a format 6 subtable keeps its character
// codes, with unmapped codes at both ends trimmed.
func TestSubsetCMapFormat6(t *testing.T) {
	s := newSubsetter(0, 7, 5)
	c := &cmap.Format6{FirstCode: 10, GlyphIDs: []glyph.ID{0, 3, 5, 0, 7, 9, 0}}
	want := &cmap.Format6{FirstCode: 12, GlyphIDs: []glyph.ID{2, 0, 1}}
	if diff := cmp.Diff(want, s.SubsetCMap(c)); diff != "" {
		t.Errorf("wrong subtable (-want +got):\n%s", diff)
	}

	c = &cmap.Format6{FirstCode: 0xFFF0, GlyphIDs: []glyph.ID{3, 9}}
	if diff := cmp.Diff(&cmap.Format6{}, s.SubsetCMap(c)); diff != "" {
		t.Errorf("wrong empty subtable (-want +got):\n%s", diff)
	}
}

// TestSubsetVerticalMetrics checks that subsetting renumbers the vertical
// metrics, does not share them with the original font, and gives a font
// which survives a write/read cycle.
func TestSubsetVerticalMetrics(t *testing.T) {
	for _, c := range []struct {
		name string
		font *Font
	}{
		{"glyf", ttfFixture(t)},
		{"cff", cffFixture()},
	} {
		t.Run(c.name, func(t *testing.T) {
			font := c.font
			font.Vertical = verticalFixture(font)
			orig := *font.Vertical
			orig.Heights = slices.Clone(orig.Heights)
			orig.OriginY = slices.Clone(orig.OriginY)

			keep := []glyph.ID{0, 5, 2, 4}
			subset, err := font.Subset(keep)
			if err != nil {
				t.Fatal(err)
			}
			checkSubsetVertical(t, font, subset, keep)

			// the subset owns its slices
			subset.Vertical.Heights[0]++
			subset.Vertical.OriginY[0]++
			if diff := cmp.Diff(&orig, font.Vertical); diff != "" {
				t.Errorf("original font modified (-want +got):\n%s", diff)
			}
			subset.Vertical.Heights[0]--
			subset.Vertical.OriginY[0]--

			got := writeReadTTF(t, subset)
			if diff := cmp.Diff(subset.Vertical, got.Vertical); diff != "" {
				t.Errorf("round trip failed (-want +got):\n%s", diff)
			}
		})
	}
}

// checkSubsetVertical checks that the vertical metrics of subset are those
// of the glyphs it was built from.  Subset places the glyphs of keep at the
// first positions; the glyphs it adds after them are not checked.
func checkSubsetVertical(t *testing.T, font, subset *Font, keep []glyph.ID) {
	t.Helper()

	sv := subset.Vertical
	if sv == nil {
		t.Fatal("subset has no vertical metrics")
	}
	n := subset.NumGlyphs()
	if len(sv.Heights) != n || len(sv.OriginY) != n {
		t.Fatalf("vertical metrics for %d/%d glyphs, want %d",
			len(sv.Heights), len(sv.OriginY), n)
	}
	v := font.Vertical
	if sv.Ascent != v.Ascent || sv.Descent != v.Descent || sv.LineGap != v.LineGap ||
		sv.CaretSlopeRise != v.CaretSlopeRise || sv.CaretSlopeRun != v.CaretSlopeRun ||
		sv.CaretOffset != v.CaretOffset {
		t.Errorf("vhea values changed: %+v vs %+v", sv, v)
	}
	for newGid, oldGid := range keep {
		if sv.Heights[newGid] != v.Heights[oldGid] || sv.OriginY[newGid] != v.OriginY[oldGid] {
			t.Errorf("glyph %d (was %d): metrics (%d, %d), want (%d, %d)",
				newGid, oldGid, sv.Heights[newGid], sv.OriginY[newGid],
				v.Heights[oldGid], v.OriginY[oldGid])
		}
	}
}
