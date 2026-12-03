// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt_test

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"seehuhn.de/go/sfnt"
	"seehuhn.de/go/sfnt/avar"
	"seehuhn.de/go/sfnt/cff"
	"seehuhn.de/go/sfnt/glyph"
	"seehuhn.de/go/sfnt/internal/debug"
	"seehuhn.de/go/sfnt/opentype/gdef"
	"seehuhn.de/go/sfnt/parser"
	"seehuhn.de/go/sfnt/variation"
)

func TestWriteVariationAxisChecks(t *testing.T) {
	cases := []struct {
		name   string
		cff2   bool
		modify func(f *sfnt.Font)
	}{
		{"default below min", false, func(f *sfnt.Font) {
			f.Fvar.Axes[0].Default = f.Fvar.Axes[0].Min - 1
		}},
		{"default above max", false, func(f *sfnt.Font) {
			f.Fvar.Axes[0].Default = f.Fvar.Axes[0].Max + 1
		}},
		{"duplicate axis tag", false, func(f *sfnt.Font) {
			f.Fvar.Axes[1].Tag = f.Fvar.Axes[0].Tag
		}},
		{"bad axis tag", false, func(f *sfnt.Font) {
			f.Fvar.Axes[1].Tag = "ab"
		}},
		{"instance coordinate count", false, func(f *sfnt.Font) {
			f.Fvar.Instances = append(f.Fvar.Instances, f.Fvar.Instances[0])
			f.Fvar.Instances[len(f.Fvar.Instances)-1].Coordinates = []float64{400}
		}},
		{"no axes", false, func(f *sfnt.Font) {
			f.Fvar.Axes = nil
			f.Fvar.Instances = nil
		}},
		{"avar axis count", false, func(f *sfnt.Font) {
			f.Avar = &avar.Table{SegmentMaps: []avar.SegmentMap{nil}}
		}},
		{"gvar axis count", false, func(f *sfnt.Font) { f.Gvar.AxisCount = 1 }},
		{"gvar shared tuple", false, func(f *sfnt.Font) {
			f.Gvar.SharedTuples = [][]variation.F2Dot14{{0}}
		}},
		{"HVAR region axes", false, func(f *sfnt.Font) {
			f.Hvar.Store.Regions[0] = f.Hvar.Store.Regions[0][:1]
		}},
		{"MVAR region axes", false, func(f *sfnt.Font) {
			f.Mvar.Store.Regions[0] = f.Mvar.Store.Regions[0][:1]
		}},
		{"GDEF region axes", false, func(f *sfnt.Font) {
			f.Gdef.ItemVarStore.Regions[0] = f.Gdef.ItemVarStore.Regions[0][:1]
		}},
		{"region out of range", false, func(f *sfnt.Font) {
			r := slices.Clone(f.Hvar.Store.Regions[0])
			r[0].Peak, r[0].End = 0x7000, 0x7000
			f.Hvar.Store.Regions[0] = r
		}},
		{"region start after peak", false, func(f *sfnt.Font) {
			r := slices.Clone(f.Hvar.Store.Regions[0])
			r[0] = variation.RegionAxis{Start: 0x2000, Peak: 0x1000, End: 0x3000}
			f.Hvar.Store.Regions[0] = r
		}},
		{"avar without fvar", false, func(f *sfnt.Font) {
			f.Fvar = nil
			clearVariationData(f)
			f.Avar = &avar.Table{}
		}},
		{"HVAR without fvar", false, func(f *sfnt.Font) {
			f.Fvar = nil
			clearVariationData(f)
			f.Hvar = debug.MakeVarFont().Hvar
		}},
		{"gvar without fvar", false, func(f *sfnt.Font) {
			f.Fvar = nil
			clearVariationData(f)
			f.Gvar = debug.MakeVarFont().Gvar
		}},
		{"GDEF store without fvar", false, func(f *sfnt.Font) {
			f.Fvar = nil
			clearVariationData(f)
			f.Gdef = &gdef.Table{ItemVarStore: debug.MakeVarFont().Hvar.Store}
		}},
		{"CFF2 region axes", true, func(f *sfnt.Font) {
			r := f.Outlines.(*cff.OutlinesCFF2).VarStore.Regions
			r[0] = r[0][:1]
		}},
		{"CFF2 store without fvar", true, func(f *sfnt.Font) {
			f.Fvar = nil
			clearVariationData(f)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var f *sfnt.Font
			if c.cff2 {
				f = debug.MakeVarCFF2Font()
			} else {
				f = debug.MakeVarFont()
			}
			c.modify(f)
			if _, err := f.Write(&bytes.Buffer{}); err == nil {
				t.Error("Write succeeded, want an error")
			}
		})
	}
}

// clearVariationData removes every variation table of f except fvar.
func clearVariationData(f *sfnt.Font) {
	f.Avar, f.Gvar, f.Cvar, f.Hvar, f.Mvar = nil, nil, nil, nil, nil
	if f.Gdef != nil {
		g := *f.Gdef
		g.ItemVarStore = nil
		f.Gdef = &g
	}
}

func TestWriteVariableFontsValid(t *testing.T) {
	for _, f := range []*sfnt.Font{debug.MakeVarFont(), debug.MakeVarCFF2Font()} {
		buf := &bytes.Buffer{}
		if _, err := f.Write(buf); err != nil {
			t.Fatal(err)
		}
		if _, err := sfnt.Read(bytes.NewReader(buf.Bytes()), parser.NewBudget(int64(buf.Len()))); err != nil {
			t.Fatal(err)
		}
	}
}

// tableOffset returns the file offset of the named table.
func tableOffset(t *testing.T, data []byte, tag string) int {
	t.Helper()
	numTables := int(binary.BigEndian.Uint16(data[4:]))
	for i := range numTables {
		rec := data[12+16*i:]
		if string(rec[:4]) == tag {
			return int(binary.BigEndian.Uint32(rec[8:]))
		}
	}
	t.Fatalf("no %s table", tag)
	return 0
}

// A font whose fvar axis has its default outside min..max reads with the
// range widened to include the default.
func TestReadWidensFvarRange(t *testing.T) {
	buf := &bytes.Buffer{}
	src := debug.MakeVarFont()
	if _, err := src.Write(buf); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()

	// the default value of the first axis, set above its maximum
	off := tableOffset(t, data, "fvar")
	oldDefault := binary.BigEndian.Uint32(data[off+16+12:])
	newDefault := oldDefault + 1000<<16
	binary.BigEndian.PutUint32(data[off+16+8:], newDefault)

	f, err := sfnt.Read(bytes.NewReader(data), parser.NewBudget(int64(len(data))))
	if err != nil {
		t.Fatal(err)
	}
	if !f.IsVariable() || f.Hvar == nil || f.Gvar == nil {
		t.Fatal("variation data lost")
	}
	a := f.Fvar.Axes[0]
	if a.Default != float64(newDefault>>16) || a.Max != a.Default || a.Min != src.Fvar.Axes[0].Min {
		t.Errorf("axis range %v..%v..%v", a.Min, a.Default, a.Max)
	}

	buf.Reset()
	if _, err := f.Write(buf); err != nil {
		t.Fatal(err)
	}
	f2, err := sfnt.Read(bytes.NewReader(buf.Bytes()), parser.NewBudget(int64(buf.Len())))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(f.Fvar, f2.Fvar); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}
}

// A font with fvar axes which cannot be repaired reads as a static font.
func TestReadDropsInvalidFvar(t *testing.T) {
	buf := &bytes.Buffer{}
	if _, err := debug.MakeVarFont().Write(buf); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()

	// make the tag of the second axis a duplicate of the first
	off := tableOffset(t, data, "fvar")
	copy(data[off+16+20:], data[off+16:off+16+4])

	f, err := sfnt.Read(bytes.NewReader(data), parser.NewBudget(int64(len(data))))
	if err != nil {
		t.Fatal(err)
	}
	if f.IsVariable() || f.Hvar != nil || f.Gvar != nil {
		t.Error("variation data retained")
	}
	if _, err := f.Write(&bytes.Buffer{}); err != nil {
		t.Error(err)
	}
}

// writeVarFontPatched writes f and replaces region axes of the HVAR store,
// given as region index, axis index and new values.
func writeVarFontPatched(t *testing.T, f *sfnt.Font, patches map[[2]int]variation.RegionAxis) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	if _, err := f.Write(buf); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	hvarOff := tableOffset(t, data, "HVAR")
	store := hvarOff + int(binary.BigEndian.Uint32(data[hvarOff+4:]))
	list := store + int(binary.BigEndian.Uint32(data[store+2:]))
	axes := int(binary.BigEndian.Uint16(data[list:]))
	for k, a := range patches {
		pos := list + 4 + 6*(k[0]*axes+k[1])
		binary.BigEndian.PutUint16(data[pos:], uint16(a.Start))
		binary.BigEndian.PutUint16(data[pos+2:], uint16(a.Peak))
		binary.BigEndian.PutUint16(data[pos+4:], uint16(a.End))
	}
	return data
}

func readVarFont(t *testing.T, data []byte) *sfnt.Font {
	t.Helper()
	f, err := sfnt.Read(bytes.NewReader(data), parser.NewBudget(int64(len(data))))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func checkHvarAdvances(t *testing.T, got, want *sfnt.Font) {
	t.Helper()
	var steps []variation.F2Dot14
	for _, v := range []float64{-1, -0.6, -0.25, 0, 0.3, 0.8, 1} {
		steps = append(steps, variation.F2Dot14FromFloat(v))
	}
	for _, a := range steps {
		for _, b := range steps {
			coords := []variation.F2Dot14{a, b}
			for gid := range got.NumGlyphs() {
				g := got.Hvar.AdvanceDelta(glyph.ID(gid), coords)
				w := want.Hvar.AdvanceDelta(glyph.ID(gid), coords)
				if g != w {
					t.Errorf("gid %d at %v: advance delta %v, want %v", gid, coords, g, w)
				}
			}
		}
	}
}

func checkReadWriteRead(t *testing.T, f *sfnt.Font) {
	t.Helper()
	buf := &bytes.Buffer{}
	if _, err := f.Write(buf); err != nil {
		t.Fatal(err)
	}
	f2 := readVarFont(t, buf.Bytes())
	if diff := cmp.Diff(f.Hvar, f2.Hvar); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}
}

// HVAR regions which can be rewritten without changing their effect are
// repaired when the font is read.
func TestReadRepairsRegionsExactly(t *testing.T) {
	src := debug.MakeVarFont()
	data := writeVarFontPatched(t, src, map[[2]int]variation.RegionAxis{
		{0, 0}: {Start: 0, Peak: 0x4000, End: 0x6000},      // unreachable end
		{0, 1}: {Start: 0x2000, Peak: 0x1000, End: 0x4000}, // start after peak
		{1, 0}: {Start: 0x3000, Peak: 0x2000, End: 0x1000}, // peak after end
		{1, 1}: {Start: -0x6000, Peak: -0x4000, End: 0},    // unreachable start
	})
	f := readVarFont(t, data)
	if f.Hvar == nil {
		t.Fatal("HVAR dropped")
	}
	checkHvarAdvances(t, f, src)
	checkReadWriteRead(t, f)

	coords := []map[string]float64{{"wght": 900}, {"wght": 613, "wdth": 97}, {"wdth": 75}}
	for _, c := range coords {
		want, err := src.Instantiate(c)
		if err != nil {
			t.Fatal(err)
		}
		got, err := f.Instantiate(c)
		if err != nil {
			t.Fatal(err)
		}
		for gid := range want.NumGlyphs() {
			if got.GlyphWidth(glyph.ID(gid)) != want.GlyphWidth(glyph.ID(gid)) {
				t.Errorf("%v gid %d: width %v, want %v", c, gid,
					got.GlyphWidth(glyph.ID(gid)), want.GlyphWidth(glyph.ID(gid)))
			}
		}
	}
}

// An HVAR region which cannot be rewritten is removed, but the rest of the
// table is kept.
func TestReadRemovesRegion(t *testing.T) {
	src := debug.MakeVarFont()
	data := writeVarFontPatched(t, src, map[[2]int]variation.RegionAxis{
		{1, 1}: {Start: -0x7000, Peak: -0x6000, End: 0}, // peak below -1
	})
	f := readVarFont(t, data)
	if f.Hvar == nil {
		t.Fatal("HVAR dropped")
	}

	want := debug.MakeVarFont()
	for _, d := range want.Hvar.Store.Data {
		for _, row := range d.Deltas {
			row[1] = 0
		}
	}
	checkHvarAdvances(t, f, want)
	checkReadWriteRead(t, f)
}
