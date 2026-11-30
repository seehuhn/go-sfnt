// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"math"
	"slices"
	"strings"

	"seehuhn.de/go/sfnt/stat"
)

// instanceStyle composes the style name of the instance of the variable font
// f at the given user coordinates, one per axis of f.Fvar.  The result is
// never empty.
//
// The words of the name are the labels of the "STAT" axis value tables which
// match the instance, in the axis ordering of the STAT table, with elidable
// labels left out.  An fvar axis which no axis value table matches
// contributes its coordinate instead, written as in a generated PostScript
// name, for example "650wght".  If every label is elidable, the style is the
// elided fallback name, or all labels if the table has none.
//
// An axis of the STAT table which is not an fvar axis has a single value for
// all instances.  This value is known if exactly one single-axis table refers
// to the axis.
func instanceStyle(f *Font, userValues []float64) string {
	st := f.Stat
	if st == nil {
		st = &stat.Table{}
	}
	nStat := len(st.DesignAxes)

	// the value of each STAT axis at the instance, where known
	known := make([]bool, nStat)
	pinned := make([]bool, nStat)
	value := make([]int64, nStat)
	statIndex := make([]int, len(f.Fvar.Axes)) // STAT axis of each fvar axis, or -1
	fvarByTag := make(map[string][]int)
	for i, ax := range f.Fvar.Axes {
		statIndex[i] = -1
		fvarByTag[ax.Tag] = append(fvarByTag[ax.Tag], i)
	}
	for s, da := range st.DesignAxes {
		free := fvarByTag[da.Tag]
		if len(free) == 0 {
			continue
		}
		i := free[0]
		fvarByTag[da.Tag] = free[1:]
		statIndex[i] = s
		known[s], pinned[s] = true, true
		value[s] = toFixed(userValues[i])
	}

	// the tables which can name this font, the single-axis ones by axis
	var multi []*stat.Format4
	byAxis := make([][]stat.AxisValue, nStat)
	for _, av := range st.AxisValues {
		name, flags := axisValueLabel(av)
		if name == "" || flags&stat.OlderSiblingFontAttribute != 0 {
			continue
		}
		if t, ok := av.(*stat.Format4); ok {
			if len(t.Values) > 0 {
				multi = append(multi, t)
			}
		} else if s, _, ok := singleAxisValue(av); ok && s < nStat {
			byAxis[s] = append(byAxis[s], av)
		}
	}

	// axes outside fvar
	for s := range nStat {
		if !pinned[s] && len(byAxis[s]) == 1 {
			_, v, _ := singleAxisValue(byAxis[s][0])
			known[s] = true
			value[s] = toFixed(v)
		}
	}

	type word struct {
		text     string
		order    int
		elidable bool
	}
	var words []word
	covered := make([]bool, nStat)

	// format 4 tables, the most specific first
	slices.SortStableFunc(multi, func(a, b *stat.Format4) int {
		return len(b.Values) - len(a.Values)
	})
	for _, t := range multi {
		match := true
		order := math.MaxInt
		for _, e := range t.Values {
			s := int(e.AxisIndex)
			if s >= nStat || !known[s] || covered[s] || toFixed(e.Value) != value[s] {
				match = false
				break
			}
			order = min(order, int(st.DesignAxes[s].Ordering))
		}
		if !match {
			continue
		}
		for _, e := range t.Values {
			covered[e.AxisIndex] = true
		}
		words = append(words, word{t.Name, order, t.Flags&stat.ElidableAxisValueName != 0})
	}

	for s := range nStat {
		if covered[s] || !known[s] {
			continue
		}
		if av := matchAxisValue(byAxis[s], value[s]); av != nil {
			covered[s] = true
			name, flags := axisValueLabel(av)
			words = append(words, word{name, int(st.DesignAxes[s].Ordering), flags&stat.ElidableAxisValueName != 0})
		}
	}

	// fvar axes which no table names, those outside STAT last
	tags := axisTagNames(f.Fvar.Axes)
	for i := range f.Fvar.Axes {
		s := statIndex[i]
		order := math.MaxUint16 + 1
		if s >= 0 {
			if covered[s] {
				continue
			}
			order = int(st.DesignAxes[s].Ordering)
		}
		words = append(words, word{renderFixed(userValues[i]) + tags[i], order, false})
	}

	slices.SortStableFunc(words, func(a, b word) int { return a.order - b.order })
	var parts []string
	for _, w := range words {
		if !w.elidable {
			parts = append(parts, w.text)
		}
	}
	if len(parts) == 0 {
		if st.ElidedFallbackName != "" {
			return st.ElidedFallbackName
		}
		for _, w := range words {
			parts = append(parts, w.text)
		}
	}
	return strings.Join(parts, " ")
}

// matchAxisValue returns the table among the single-axis tables of one axis
// which names the value v, on the 16.16 grid, or nil if there is none.
//
// A table for the exact value takes precedence over a range, except over a
// range which starts at v and has v as its nominal value.
func matchAxisValue(tables []stat.AxisValue, v int64) stat.AxisValue {
	var exact stat.AxisValue
	var rng *stat.Format2
	for _, av := range tables {
		switch t := av.(type) {
		case *stat.Format1:
			if toFixed(t.Value) == v && exact == nil {
				exact = t
			}
		case *stat.Format3:
			if toFixed(t.Value) == v && exact == nil {
				exact = t
			}
		case *stat.Format2:
			if toFixed(t.Min) <= v && v <= toFixed(t.Max) &&
				(rng == nil || betterRange(t, rng, v)) {
				rng = t
			}
		}
	}
	if exact != nil && (rng == nil || toFixed(rng.Min) != v || toFixed(rng.Nominal) != v) {
		return exact
	}
	if rng != nil {
		return rng
	}
	return nil
}

// betterRange reports whether the range a, rather than the range b, names
// the value v, which lies in both.
//
// Of two identical ranges, the first one applies.  Of two nested ranges, the
// larger one applies.  Otherwise the higher range applies, except where the
// ranges touch at v and only the lower one has v as its nominal value.
func betterRange(a, b *stat.Format2, v int64) bool {
	aMin, aMax := toFixed(a.Min), toFixed(a.Max)
	bMin, bMax := toFixed(b.Min), toFixed(b.Max)
	switch {
	case aMin == bMin && aMax == bMax:
		return false
	case aMin <= bMin && bMax <= aMax:
		return true
	case bMin <= aMin && aMax <= bMax:
		return false
	}

	lo, hi := a, b
	if aMin > bMin {
		lo, hi = b, a
	}
	useLo := toFixed(lo.Max) == v && toFixed(hi.Min) == v &&
		toFixed(lo.Nominal) == v && toFixed(hi.Nominal) > v
	return (lo == a) == useLo
}

// singleAxisValue returns the axis and the (nominal) value of a single-axis
// table.
func singleAxisValue(av stat.AxisValue) (int, float64, bool) {
	switch t := av.(type) {
	case *stat.Format1:
		return int(t.AxisIndex), t.Value, true
	case *stat.Format2:
		return int(t.AxisIndex), t.Nominal, true
	case *stat.Format3:
		return int(t.AxisIndex), t.Value, true
	}
	return 0, 0, false
}

// axisValueLabel returns the name and the flags of an axis value table.
func axisValueLabel(av stat.AxisValue) (string, uint16) {
	switch t := av.(type) {
	case *stat.Format1:
		return t.Name, t.Flags
	case *stat.Format2:
		return t.Name, t.Flags
	case *stat.Format3:
		return t.Name, t.Flags
	case *stat.Format4:
		return t.Name, t.Flags
	}
	return "", 0
}

// toFixed returns v on the 16.16 grid of the font file, in units of 1/65536.
func toFixed(v float64) int64 {
	return int64(math.Round(v * 65536))
}
