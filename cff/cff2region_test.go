// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package cff

import (
	"slices"
	"testing"

	"seehuhn.de/go/sfnt/variation"
)

func TestClearRegionDeltas(t *testing.T) {
	o := &OutlinesCFF2{
		VarStore: &variation.ItemVariationStore{
			Regions: make([]variation.Region, 3),
			Data: []*variation.ItemVariationData{
				{RegionIndexes: []uint16{0, 1}},
				{RegionIndexes: []uint16{2, 1}},
			},
		},
		Glyphs: []*GlyphCFF2{
			{
				VSIndex: 1,
				HStem:   []Blend{{Default: 1, Deltas: []float64{1, 2}}},
				Cmds: []GlyphOpCFF2{{Op: OpMoveTo, Args: []Blend{
					{Default: 3, Deltas: []float64{3, 4}},
					{Default: 5},
				}}},
			},
		},
		Private: []*PrivateCFF2{
			{VSIndex: 0, StdHW: Blend{Default: 1, Deltas: []float64{5, 6}}},
		},
	}
	o.ClearRegionDeltas([]bool{false, true, false})

	g := o.Glyphs[0]
	if !slices.Equal(g.HStem[0].Deltas, []float64{1, 0}) {
		t.Errorf("stem deltas %v", g.HStem[0].Deltas)
	}
	if !slices.Equal(g.Cmds[0].Args[0].Deltas, []float64{3, 0}) || g.Cmds[0].Args[1].Deltas != nil {
		t.Errorf("arg deltas %v", g.Cmds[0].Args)
	}
	if !slices.Equal(o.Private[0].StdHW.Deltas, []float64{5, 0}) {
		t.Errorf("private deltas %v", o.Private[0].StdHW.Deltas)
	}
}
