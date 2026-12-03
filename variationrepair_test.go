// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"math"
	"testing"

	"seehuhn.de/go/sfnt/variation"
)

func f2dot14(x float64) variation.F2Dot14 { return variation.F2Dot14FromFloat(x) }

func regionAxis(start, peak, end float64) variation.RegionAxis {
	return variation.RegionAxis{Start: f2dot14(start), Peak: f2dot14(peak), End: f2dot14(end)}
}

// coordGrid returns coordinate vectors in [-1,1]^n, including the values
// used by r.
func coordGrid(r variation.Region, n int) [][]variation.F2Dot14 {
	vals := map[variation.F2Dot14]bool{}
	for _, v := range []float64{-1, -0.75, -0.5, -0.25, 0, 0.25, 0.5, 0.75, 1} {
		vals[f2dot14(v)] = true
	}
	for _, a := range r {
		for _, v := range []variation.F2Dot14{a.Start, a.Peak, a.End} {
			if v >= -f2dot14One && v <= f2dot14One {
				vals[v] = true
			}
		}
	}
	var axisVals []variation.F2Dot14
	for v := range vals {
		axisVals = append(axisVals, v)
	}
	grid := [][]variation.F2Dot14{nil}
	for range n {
		var next [][]variation.F2Dot14
		for _, c := range grid {
			for _, v := range axisVals {
				next = append(next, append(append([]variation.F2Dot14(nil), c...), v))
			}
		}
		grid = next
	}
	return grid
}

func TestRepairRegion(t *testing.T) {
	const n = 2
	cases := []struct {
		name      string
		region    variation.Region
		unchanged bool
		removed   bool
		zero      bool // the original is zero on the grid
	}{
		{"valid", variation.Region{regionAxis(0, 1, 1), regionAxis(-1, -0.5, 0)}, true, false, false},
		{"valid zero peak", variation.Region{regionAxis(-0.5, 0, 0.5), regionAxis(0, 0, 0)}, true, false, false},
		{"start after peak", variation.Region{regionAxis(0.5, 0.25, 1), regionAxis(0, 0.5, 1)}, false, false, false},
		{"peak after end", variation.Region{regionAxis(0, 0.75, 0.5), regionAxis(-1, -1, 0)}, false, false, false},
		{"zero crossing", variation.Region{regionAxis(-0.5, 0.5, 1), regionAxis(0, 1, 1)}, false, false, false},
		{"zero peak, bad range", variation.Region{regionAxis(0.25, 0, 0.5), regionAxis(0, 1, 1)}, false, false, false},
		{"fewer axes", variation.Region{regionAxis(0, 0.5, 1)}, false, false, false},
		{"no axes", variation.Region{}, false, false, false},
		{"extra axis zero peak", variation.Region{regionAxis(0, 1, 1), regionAxis(0, 0, 0), regionAxis(0, 0, 0)}, false, false, false},
		{"extra axis ignored", variation.Region{regionAxis(0, 1, 1), regionAxis(0, 0, 0), regionAxis(0.5, 0.25, 1)}, false, false, false},
		{"extra axis active", variation.Region{regionAxis(0, 1, 1), regionAxis(0, 0, 0), regionAxis(0, 1, 1)}, false, true, true},
		{"extra axis active negative", variation.Region{regionAxis(0, 1, 1), regionAxis(0, 0, 0), regionAxis(-1, -0.5, 0)}, false, true, true},
		{"end beyond peak 1", variation.Region{regionAxis(0, 1, 1.5), regionAxis(0, 0, 0)}, false, false, false},
		{"start beyond peak -1", variation.Region{regionAxis(-1.5, -1, -0.5), regionAxis(0, 0, 0)}, false, false, false},
		{"start beyond peak -1, end 0", variation.Region{regionAxis(0, 0, 0), regionAxis(-1.9, -1, 0)}, false, false, false},
		{"peak above 1", variation.Region{regionAxis(0, 1.5, 1.9), regionAxis(0, 0, 0)}, false, true, false},
		{"end beyond peak below 1", variation.Region{regionAxis(0, 0.5, 1.5), regionAxis(0, 0, 0)}, false, true, false},
		{"peak below -1", variation.Region{regionAxis(0, 0, 0), regionAxis(-1.9, -1.5, 0)}, false, true, false},
		{"start beyond peak above -1", variation.Region{regionAxis(-1.5, -0.5, 0), regionAxis(0, 0, 0)}, false, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := repairRegion(c.region, n)
			if ok == c.removed {
				t.Fatalf("ok = %v, want %v", ok, !c.removed)
			}
			grid := coordGrid(c.region, n)
			if c.zero {
				for _, co := range grid {
					if s := c.region.Scalar(co); s != 0 {
						t.Fatalf("original scalar %v at %v, want 0", s, co)
					}
				}
			}
			if !ok {
				return
			}
			s := &variation.ItemVariationStore{Regions: []variation.Region{got}}
			if err := checkStore(s, n); err != nil {
				t.Fatal(err)
			}
			if c.unchanged && len(got) == len(c.region) {
				for i := range got {
					if got[i] != c.region[i] {
						t.Errorf("region changed: %v -> %v", c.region, got)
					}
				}
			}
			for _, co := range grid {
				want := c.region.Scalar(co)
				if have := got.Scalar(co); math.Abs(have-want) > 1e-12 {
					t.Errorf("scalar at %v: got %v, want %v", co, have, want)
				}
			}
		})
	}
}

func TestRepairStoreZeroesRemovedColumns(t *testing.T) {
	s := &variation.ItemVariationStore{
		Regions: []variation.Region{
			{regionAxis(0, 1, 1)},
			{regionAxis(0, 1.5, 1.9)}, // cannot be repaired
		},
		Data: []*variation.ItemVariationData{
			{RegionIndexes: []uint16{0, 1}, Deltas: [][]int32{{3, 4}, {5, 6}}},
			{RegionIndexes: []uint16{1}, Deltas: [][]int32{{7}}},
		},
	}
	removed := repairStore(s, 1)
	if len(removed) != 2 || removed[0] || !removed[1] {
		t.Fatalf("removed = %v", removed)
	}
	if err := checkStore(s, 1); err != nil {
		t.Fatal(err)
	}
	if s.Data[0].Deltas[0][0] != 3 || s.Data[0].Deltas[1][1] != 0 || s.Data[1].Deltas[0][0] != 0 {
		t.Errorf("deltas = %v %v", s.Data[0].Deltas, s.Data[1].Deltas)
	}
}
