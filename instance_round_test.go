// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"seehuhn.de/go/geom/matrix"
	"seehuhn.de/go/postscript/funit"
	"seehuhn.de/go/sfnt/cff"
	"seehuhn.de/go/sfnt/glyph"
	"seehuhn.de/go/sfnt/hvar"
	"seehuhn.de/go/sfnt/mvar"
	"seehuhn.de/go/sfnt/variation"
)

// TestApplyMVARNegativeHalfTie checks that an MVAR delta landing on an exact
// negative half-integer tie rounds with OpenType's otRound convention
// (toward +Inf), not Go's math.Round (away from zero): an Ascent of 0 with
// an accumulated delta of -0.5 must become 0, not -1.
func TestApplyMVARNegativeHalfTie(t *testing.T) {
	store := &variation.ItemVariationStore{
		Regions: []variation.Region{
			{{Start: 0, Peak: 0x4000, End: 0x4000}}, // 1-axis region, peak 1.0
		},
		Data: []*variation.ItemVariationData{
			{
				RegionIndexes: []uint16{0},
				Deltas:        [][]int32{{-1}}, // at scalar 1.0, delta -1
			},
		},
	}
	mv := &mvar.Table{
		Store:   store,
		Records: []mvar.Record{{Tag: "hasc", OuterIndex: 0, InnerIndex: 0}},
	}

	out := &Font{Ascent: 0}
	// coord 0.5 against peak 1.0 gives scalar 0.5, so the delta is -0.5
	applyMVAR(out, mv, []variation.F2Dot14{0x2000})

	if out.Ascent != 0 {
		t.Errorf("Ascent = %d, want 0", out.Ascent)
	}
}

// TestApplyMVARClippingMetrics checks the MVAR tags for OS/2 Windows metrics.
func TestApplyMVARClippingMetrics(t *testing.T) {
	mv := &mvar.Table{
		Store: &variation.ItemVariationStore{
			Regions: []variation.Region{
				{{Start: 0, Peak: 0x4000, End: 0x4000}},
			},
			Data: []*variation.ItemVariationData{
				{
					RegionIndexes: []uint16{0},
					Deltas:        [][]int32{{20}, {-10}},
				},
			},
		},
		Records: []mvar.Record{
			{Tag: "hcla", OuterIndex: 0, InnerIndex: 0},
			{Tag: "hcld", OuterIndex: 0, InnerIndex: 1},
		},
	}
	out := &Font{WinAscent: 1000, WinDescent: 300}

	applyMVAR(out, mv, []variation.F2Dot14{0x4000})

	if out.WinAscent != 1020 || out.WinDescent != 290 {
		t.Errorf("Windows metrics = (%d, %d), want (1020, 290)",
			out.WinAscent, out.WinDescent)
	}
}

// TestApplyMVARHheaSync checks that the hhea metrics follow the typographic
// metrics when both were equal before instancing, and stay put otherwise.
func TestApplyMVARHheaSync(t *testing.T) {
	mv := &mvar.Table{
		Store: &variation.ItemVariationStore{
			Regions: []variation.Region{
				{{Start: 0, Peak: 0x4000, End: 0x4000}},
			},
			Data: []*variation.ItemVariationData{
				{
					RegionIndexes: []uint16{0},
					Deltas:        [][]int32{{20}, {-10}, {5}},
				},
			},
		},
		Records: []mvar.Record{
			{Tag: "hasc", OuterIndex: 0, InnerIndex: 0},
			{Tag: "hdsc", OuterIndex: 0, InnerIndex: 1},
			{Tag: "hlgp", OuterIndex: 0, InnerIndex: 2},
		},
	}
	norm := []variation.F2Dot14{0x4000}

	synced := &Font{
		Ascent: 1000, Descent: -300, LineGap: 100,
		HheaAscent: 1000, HheaDescent: -300, HheaLineGap: 100,
	}
	applyMVAR(synced, mv, norm)
	if synced.HheaAscent != 1020 || synced.HheaDescent != -310 || synced.HheaLineGap != 105 {
		t.Errorf("synced hhea metrics = (%d, %d, %d), want (1020, -310, 105)",
			synced.HheaAscent, synced.HheaDescent, synced.HheaLineGap)
	}

	separate := &Font{
		Ascent: 1000, Descent: -300, LineGap: 100,
		HheaAscent: 900, HheaDescent: -250, HheaLineGap: 20,
	}
	applyMVAR(separate, mv, norm)
	if separate.Ascent != 1020 || separate.Descent != -310 || separate.LineGap != 105 {
		t.Errorf("typographic metrics = (%d, %d, %d), want (1020, -310, 105)",
			separate.Ascent, separate.Descent, separate.LineGap)
	}
	if separate.HheaAscent != 900 || separate.HheaDescent != -250 || separate.HheaLineGap != 20 {
		t.Errorf("separate hhea metrics = (%d, %d, %d), want (900, -250, 20)",
			separate.HheaAscent, separate.HheaDescent, separate.HheaLineGap)
	}
}

// TestInstanceCFF2HVARHalfTie checks that an HVAR delta of +0.5 is added to
// the stored "hmtx" width, rather than to a value reconstructed from the
// design width which may fall just short of it.  At a scale of 0.001 and
// 1000 units per em, 4007 design units convert back to 4006.9999999999995.
func TestInstanceCFF2HVARHalfTie(t *testing.T) {
	f := &Font{
		UnitsPerEm: 1000,
		FontMatrix: matrix.Matrix{0.001, 0, 0, 0.001, 0, 0},
		Hvar: &hvar.Table{
			Store: &variation.ItemVariationStore{
				Regions: []variation.Region{
					{{Start: 0, Peak: 0x4000, End: 0x4000}},
				},
				Data: []*variation.ItemVariationData{
					{RegionIndexes: []uint16{0}, Deltas: [][]int32{{1}}},
				},
			},
		},
	}
	outlines := &cff.OutlinesCFF2{
		Glyphs:   []*cff.GlyphCFF2{{}},
		Widths:   []float64{4007},
		Private:  []*cff.PrivateCFF2{{}},
		FDSelect: func(glyph.ID) int { return 0 },
	}

	// coord 0.5 against peak 1.0 gives scalar 0.5, so the delta is +0.5
	out := &Font{}
	err := instanceCFF2(f, out, outlines, []variation.F2Dot14{0x2000})
	if err != nil {
		t.Fatal(err)
	}
	if got := out.Outlines.(*cff.Outlines).Glyphs[0].Width; got != 4008 {
		t.Errorf("advance = %v, want 4008 (otRound(4007.5))", got)
	}
}

// TestApplyMVARUnderlineRounding checks that the underline metrics are
// rounded with otRound like the other metrics: -120 plus a delta of -0.5
// is -120, not -121.
func TestApplyMVARUnderlineRounding(t *testing.T) {
	mv := &mvar.Table{
		Store: &variation.ItemVariationStore{
			Regions: []variation.Region{
				{{Start: 0, Peak: 0x4000, End: 0x4000}},
			},
			Data: []*variation.ItemVariationData{
				{
					RegionIndexes: []uint16{0},
					Deltas:        [][]int32{{-1}, {1}},
				},
			},
		},
		Records: []mvar.Record{
			{Tag: "undo", OuterIndex: 0, InnerIndex: 0},
			{Tag: "unds", OuterIndex: 0, InnerIndex: 1},
		},
	}
	out := &Font{UnderlinePosition: -120, UnderlineThickness: 50}
	if err := applyMVAR(out, mv, []variation.F2Dot14{0x2000}); err != nil {
		t.Fatal(err)
	}
	if out.UnderlinePosition != -120 {
		t.Errorf("UnderlinePosition = %v, want -120", out.UnderlinePosition)
	}
	if out.UnderlineThickness != 51 {
		t.Errorf("UnderlineThickness = %v, want 51", out.UnderlineThickness)
	}
}

// TestApplyMVARNewMetrics checks the MVAR tags for the strikeout,
// subscript, superscript and caret values.
func TestApplyMVARNewMetrics(t *testing.T) {
	tags := []string{
		"strs", "stro", "sbxs", "sbys", "sbxo", "sbyo", "spxs", "spys", "spxo", "spyo",
		"hcrs", "hcrn", "hcof",
	}
	deltas := make([][]int32, len(tags))
	records := make([]mvar.Record, len(tags))
	for i, tag := range tags {
		deltas[i] = []int32{int32(i + 1)}
		records[i] = mvar.Record{Tag: tag, OuterIndex: 0, InnerIndex: uint16(i)}
	}
	mv := &mvar.Table{
		Store: &variation.ItemVariationStore{
			Regions: []variation.Region{{{Start: 0, Peak: 0x4000, End: 0x4000}}},
			Data: []*variation.ItemVariationData{
				{RegionIndexes: []uint16{0}, Deltas: deltas},
			},
		},
		Records: records,
	}
	out := &Font{
		StrikeoutSize: 100, StrikeoutPosition: 200,
		Subscript:      ScriptMetrics{XSize: 10, YSize: 20, XOffset: 30, YOffset: 40},
		Superscript:    ScriptMetrics{XSize: 50, YSize: 60, XOffset: 70, YOffset: 80},
		CaretSlopeRise: 100, CaretSlopeRun: 29, CaretOffset: -5,
	}
	if err := applyMVAR(out, mv, []variation.F2Dot14{0x4000}); err != nil {
		t.Fatal(err)
	}
	type metrics struct {
		Strikeout              [2]funit.Int16
		Subscript, Superscript ScriptMetrics
		CaretSlope             [2]int16
		CaretOffset            funit.Int16
	}
	get := func(f *Font) metrics {
		return metrics{
			[2]funit.Int16{f.StrikeoutSize, f.StrikeoutPosition},
			f.Subscript, f.Superscript,
			[2]int16{f.CaretSlopeRise, f.CaretSlopeRun}, f.CaretOffset,
		}
	}
	want := metrics{
		[2]funit.Int16{101, 202},
		ScriptMetrics{XSize: 13, YSize: 24, XOffset: 35, YOffset: 46},
		ScriptMetrics{XSize: 57, YSize: 68, XOffset: 79, YOffset: 90},
		[2]int16{111, 41}, 8,
	}
	if diff := cmp.Diff(want, get(out)); diff != "" {
		t.Errorf("wrong metrics (-want +got):\n%s", diff)
	}
}
