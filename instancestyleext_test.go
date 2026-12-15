// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt_test

import (
	"bytes"
	"testing"

	"github.com/google/go-cmp/cmp"

	"seehuhn.de/go/sfnt"
	"seehuhn.de/go/sfnt/fvar"
	"seehuhn.de/go/sfnt/internal/debug"
	"seehuhn.de/go/sfnt/stat"
)

// styleOf returns the style name of f within its typographic family.
func styleOf(f *sfnt.Font) string {
	if f.Names.Choose().TypographicSubfamily != "" {
		return f.Names.Choose().TypographicSubfamily
	}
	return f.Names.Choose().Subfamily
}

// The style of an instance without a named instance is composed from the
// STAT table, and from the coordinates where STAT names nothing.
func TestInstantiateStatStyle(t *testing.T) {
	const elide = stat.ElidableAxisValueName
	axes := []stat.DesignAxis{
		{Tag: "wght", Ordering: 0},
		{Tag: "wdth", Ordering: 1},
	}
	normal := &stat.Format1{AxisIndex: 1, Value: 100, Name: "Normal", Flags: elide}

	type test struct {
		name   string
		stat   *stat.Table
		coords map[string]float64
		want   string
	}
	tests := []test{
		{
			name: "axis ordering",
			stat: &stat.Table{
				DesignAxes: []stat.DesignAxis{{Tag: "wght", Ordering: 1}, {Tag: "wdth", Ordering: 0}},
				AxisValues: []stat.AxisValue{
					&stat.Format1{AxisIndex: 0, Value: 600, Name: "Semibold"},
					&stat.Format1{AxisIndex: 1, Value: 75, Name: "Condensed"},
				},
			},
			coords: map[string]float64{"wght": 600, "wdth": 75},
			want:   "Condensed Semibold",
		},
		{
			name: "elidable label",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format1{AxisIndex: 0, Value: 400, Name: "Regular", Flags: elide},
					&stat.Format1{AxisIndex: 1, Value: 75, Name: "Condensed"},
				},
			},
			coords: map[string]float64{"wght": 400, "wdth": 75},
			want:   "Condensed",
		},
		{
			name: "elided fallback name",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format1{AxisIndex: 0, Value: 450, Name: "Plain", Flags: elide},
					normal,
				},
				ElidedFallbackName: "Book",
			},
			coords: map[string]float64{"wght": 450},
			want:   "Book",
		},
		{
			name: "everything elidable, no fallback name",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format1{AxisIndex: 0, Value: 450, Name: "Plain", Flags: elide},
					normal,
				},
			},
			coords: map[string]float64{"wght": 450},
			want:   "Plain Normal",
		},
		{
			name: "range",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format2{AxisIndex: 0, Nominal: 600, Min: 550, Max: 650, Name: "Semibold"},
					normal,
				},
			},
			coords: map[string]float64{"wght": 620},
			want:   "Semibold",
		},
		{
			name: "touching ranges use the higher one",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format2{AxisIndex: 0, Nominal: 400, Min: 300, Max: 500, Name: "Plain"},
					&stat.Format2{AxisIndex: 0, Nominal: 600, Min: 500, Max: 700, Name: "Semibold"},
					normal,
				},
			},
			coords: map[string]float64{"wght": 500},
			want:   "Semibold",
		},
		{
			name: "touching ranges, nominal value of the lower one",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format2{AxisIndex: 0, Nominal: 600, Min: 500, Max: 700, Name: "Semibold"},
					&stat.Format2{AxisIndex: 0, Nominal: 500, Min: 300, Max: 500, Name: "Medium"},
					normal,
				},
			},
			coords: map[string]float64{"wght": 500},
			want:   "Medium",
		},
		{
			name: "nested ranges use the larger one",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format2{AxisIndex: 0, Nominal: 600, Min: 500, Max: 700, Name: "Semibold"},
					&stat.Format2{AxisIndex: 0, Nominal: 400, Min: 100, Max: 900, Name: "Text"},
					normal,
				},
			},
			coords: map[string]float64{"wght": 600},
			want:   "Text",
		},
		{
			name: "exact value before a range",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format2{AxisIndex: 0, Nominal: 600, Min: 500, Max: 700, Name: "Semibold"},
					&stat.Format1{AxisIndex: 0, Value: 650, Name: "Demibold"},
					normal,
				},
			},
			coords: map[string]float64{"wght": 650},
			want:   "Demibold",
		},
		{
			name: "range starting at its nominal value before an exact value",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format1{AxisIndex: 0, Value: 500, Name: "Medium"},
					&stat.Format2{AxisIndex: 0, Nominal: 500, Min: 500, Max: 700, Name: "Book"},
					normal,
				},
			},
			coords: map[string]float64{"wght": 500},
			want:   "Book",
		},
		{
			name: "combination of axes",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format1{AxisIndex: 0, Value: 600, Name: "Semibold"},
					&stat.Format1{AxisIndex: 1, Value: 75, Name: "Condensed"},
					&stat.Format4{Name: "Compact", Values: []stat.AxisValueEntry{
						{AxisIndex: 0, Value: 600}, {AxisIndex: 1, Value: 75},
					}},
				},
			},
			coords: map[string]float64{"wght": 600, "wdth": 75},
			want:   "Compact",
		},
		{
			name: "combination of axes which does not match",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format1{AxisIndex: 0, Value: 600, Name: "Semibold"},
					&stat.Format4{Name: "Compact", Values: []stat.AxisValueEntry{
						{AxisIndex: 0, Value: 600}, {AxisIndex: 1, Value: 75},
					}},
					normal,
				},
			},
			coords: map[string]float64{"wght": 600},
			want:   "Semibold",
		},
		{
			name: "axis outside fvar",
			stat: &stat.Table{
				DesignAxes: append(axes, stat.DesignAxis{Tag: "opsz", Ordering: 2}),
				AxisValues: []stat.AxisValue{
					&stat.Format1{AxisIndex: 2, Value: 72, Name: "Display"},
					&stat.Format1{AxisIndex: 0, Value: 600, Name: "Semibold"},
					normal,
				},
			},
			coords: map[string]float64{"wght": 600},
			want:   "Semibold Display",
		},
		{
			name: "axis outside fvar with several values",
			stat: &stat.Table{
				DesignAxes: append(axes, stat.DesignAxis{Tag: "opsz", Ordering: 2}),
				AxisValues: []stat.AxisValue{
					&stat.Format1{AxisIndex: 2, Value: 72, Name: "Display"},
					&stat.Format1{AxisIndex: 2, Value: 8, Name: "Caption"},
					&stat.Format1{AxisIndex: 0, Value: 600, Name: "Semibold"},
					normal,
				},
			},
			coords: map[string]float64{"wght": 600},
			want:   "Semibold",
		},
		{
			name: "label of an older sibling font",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format1{AxisIndex: 0, Value: 600, Name: "Semibold", Flags: stat.OlderSiblingFontAttribute},
					normal,
				},
			},
			coords: map[string]float64{"wght": 600},
			want:   "600wght",
		},
		{
			name: "axis without a STAT record",
			stat: &stat.Table{
				DesignAxes: axes[:1],
				AxisValues: []stat.AxisValue{
					&stat.Format1{AxisIndex: 0, Value: 600, Name: "Semibold"},
				},
			},
			coords: map[string]float64{"wght": 600, "wdth": 87.5},
			want:   "Semibold 87.5wdth",
		},
		{
			name: "tables for axes which do not exist",
			stat: &stat.Table{
				DesignAxes: axes,
				AxisValues: []stat.AxisValue{
					&stat.Format1{AxisIndex: 5, Value: 600, Name: "Semibold"},
					&stat.Format4{Name: "Compact", Values: []stat.AxisValueEntry{
						{AxisIndex: 0, Value: 600}, {AxisIndex: 7, Value: 75},
					}},
				},
			},
			coords: map[string]float64{"wght": 600},
			want:   "600wght 100wdth",
		},
		{
			name:   "no STAT table",
			coords: map[string]float64{"wght": 600},
			want:   "600wght 100wdth",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := debug.MakeVarFont()
			f.Fvar.Instances = nil
			f.Stat = tc.stat
			inst, err := f.Instantiate(tc.coords)
			if err != nil {
				t.Fatal(err)
			}
			if got := styleOf(inst); got != tc.want {
				t.Errorf("style = %q, want %q", got, tc.want)
			}
		})
	}
}

// A named instance without a name gets a composed style.
func TestInstantiateUnnamedInstance(t *testing.T) {
	f := debug.MakeVarFont()
	f.Fvar.Instances = []fvar.Instance{
		{Coordinates: []float64{600, 100}, PostScriptNameID: 0xFFFF},
	}
	inst, err := f.Instantiate(map[string]float64{"wght": 600})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := styleOf(inst), "600wght Normal"; got != want {
		t.Errorf("style = %q, want %q", got, want)
	}
}

// The composed names of an instance survive a write-read cycle.
func TestInstantiateStatStyleWriteRead(t *testing.T) {
	f := debug.MakeVarFont()
	inst, err := f.Instantiate(map[string]float64{"wght": 650, "wdth": 87.5})
	if err != nil {
		t.Fatal(err)
	}
	buf := &bytes.Buffer{}
	if _, err := inst.Write(buf); err != nil {
		t.Fatal(err)
	}
	g := readBack(t, buf.Bytes())
	if diff := cmp.Diff(namesOf(inst), namesOf(g)); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}
	gNames := g.Names.Choose()
	if gNames.Subfamily == "" || gNames.FullName == "" {
		gNames := g.Names.Choose()
		t.Errorf("subfamily %q, full name %q: want both", gNames.Subfamily, gNames.FullName)
	}
}
