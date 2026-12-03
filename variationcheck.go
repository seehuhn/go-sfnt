// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"errors"
	"fmt"

	"seehuhn.de/go/sfnt/cff"
	"seehuhn.de/go/sfnt/fvar"
	"seehuhn.de/go/sfnt/glyf"
	"seehuhn.de/go/sfnt/variation"
)

// The variation tables of a font must agree with the axes in the "fvar"
// table.  A font read from a file loses the variation data which does not
// agree, and a font is only written if all of its variation data does.

// f2dot14One is the F2Dot14 representation of 1.0.
const f2dot14One = 0x4000

// axisCount returns the number of variation axes of f.
func (f *Font) axisCount() int {
	if f.Fvar == nil {
		return 0
	}
	return len(f.Fvar.Axes)
}

// checkFvar returns an error if the axes or instances of t cannot be
// written.
func checkFvar(t *fvar.Table) error {
	if len(t.Axes) == 0 {
		return errors.New("sfnt: fvar without axes")
	}
	if len(t.Axes) > variation.MaxAxisCount {
		return errors.New("sfnt: too many variation axes")
	}
	seen := make(map[string]bool, len(t.Axes))
	for i := range t.Axes {
		a := &t.Axes[i]
		if len(a.Tag) != 4 {
			return fmt.Errorf("sfnt: invalid axis tag %q", a.Tag)
		}
		for j := range len(a.Tag) {
			if c := a.Tag[j]; c < 0x20 || c > 0x7E {
				return fmt.Errorf("sfnt: invalid axis tag %q", a.Tag)
			}
		}
		if seen[a.Tag] {
			return fmt.Errorf("sfnt: duplicate axis %q", a.Tag)
		}
		seen[a.Tag] = true
		if !(a.Min <= a.Default && a.Default <= a.Max) {
			return fmt.Errorf("sfnt: axis %q: need min <= default <= max", a.Tag)
		}
	}
	for i := range t.Instances {
		if len(t.Instances[i].Coordinates) != len(t.Axes) {
			return fmt.Errorf("sfnt: instance %d has %d coordinates, want %d",
				i, len(t.Instances[i].Coordinates), len(t.Axes))
		}
	}
	return nil
}

// validRegionAxis reports whether a can be written as part of a region.
func validRegionAxis(a variation.RegionAxis) bool {
	ok := -f2dot14One <= a.Start && a.End <= f2dot14One &&
		a.Start <= a.Peak && a.Peak <= a.End
	if a.Peak != 0 {
		ok = ok && (a.End <= 0 || a.Start >= 0)
	}
	return ok
}

// checkStore returns an error if s does not have one valid region axis per
// variation axis.
func checkStore(s *variation.ItemVariationStore, axisCount int) error {
	for i, r := range s.Regions {
		if len(r) != axisCount {
			return fmt.Errorf("sfnt: region %d has %d axes, want %d", i, len(r), axisCount)
		}
		for _, a := range r {
			if !validRegionAxis(a) {
				return fmt.Errorf("sfnt: invalid region %d", i)
			}
		}
	}
	return nil
}

// hasRegions reports whether s defines any variation regions.
func hasRegions(s *variation.ItemVariationStore) bool {
	return s != nil && len(s.Regions) > 0
}

// checkVariationAxes returns an error if the variation data of f does not
// agree with the "fvar" table.
func (f *Font) checkVariationAxes() error {
	n := f.axisCount()
	if f.Fvar != nil {
		if err := checkFvar(f.Fvar); err != nil {
			return err
		}
	}

	needFvar := func(table string) error {
		if f.Fvar == nil {
			return fmt.Errorf("sfnt: %s without fvar", table)
		}
		return nil
	}

	if f.Avar != nil {
		if err := needFvar("avar"); err != nil {
			return err
		}
		if f.Avar.IsSupported() && len(f.Avar.SegmentMaps) != n {
			return fmt.Errorf("sfnt: avar has %d axes, want %d", len(f.Avar.SegmentMaps), n)
		}
	}

	// gvar and cvar are written only for the outlines they apply to
	if o, ok := f.Outlines.(*glyf.Outlines); ok {
		if f.Gvar != nil {
			if err := needFvar("gvar"); err != nil {
				return err
			}
			if err := checkGvarAxes(f, n); err != nil {
				return err
			}
		}
		if f.Cvar != nil {
			if _, ok := o.Tables["cvt "]; ok {
				if err := needFvar("cvar"); err != nil {
					return err
				}
				if err := checkCvarAxes(f, n); err != nil {
					return err
				}
			}
		}
	}

	if f.Hvar != nil {
		if err := needFvar("HVAR"); err != nil {
			return err
		}
		if f.Hvar.Store != nil {
			if err := checkStore(f.Hvar.Store, n); err != nil {
				return fmt.Errorf("HVAR: %w", err)
			}
		}
	}
	if f.Mvar != nil {
		if err := needFvar("MVAR"); err != nil {
			return err
		}
		if f.Mvar.Store != nil {
			if err := checkStore(f.Mvar.Store, n); err != nil {
				return fmt.Errorf("MVAR: %w", err)
			}
		}
	}

	if f.Gdef != nil && hasRegions(f.Gdef.ItemVarStore) {
		if err := needFvar("GDEF variation store"); err != nil {
			return err
		}
		if err := checkStore(f.Gdef.ItemVarStore, n); err != nil {
			return fmt.Errorf("GDEF: %w", err)
		}
	}
	if o, ok := f.Outlines.(*cff.OutlinesCFF2); ok && hasRegions(o.VarStore) {
		if err := needFvar("CFF2 variation store"); err != nil {
			return err
		}
		if err := checkStore(o.VarStore, n); err != nil {
			return fmt.Errorf("CFF2: %w", err)
		}
	}
	return nil
}

func checkGvarAxes(f *Font, n int) error {
	g := f.Gvar
	if g.AxisCount != n {
		return fmt.Errorf("sfnt: gvar has %d axes, want %d", g.AxisCount, n)
	}
	for _, t := range g.SharedTuples {
		if len(t) != n {
			return fmt.Errorf("sfnt: gvar shared tuple has %d axes, want %d", len(t), n)
		}
	}
	return nil
}

func checkCvarAxes(f *Font, n int) error {
	c := f.Cvar
	if c.AxisCount != n {
		return fmt.Errorf("sfnt: cvar has %d axes, want %d", c.AxisCount, n)
	}
	for i := range c.Tuples {
		tv := &c.Tuples[i]
		if len(tv.Peak) != n {
			return fmt.Errorf("sfnt: cvar tuple %d has %d axes, want %d", i, len(tv.Peak), n)
		}
		if tv.IntermediateStart != nil || tv.IntermediateEnd != nil {
			if len(tv.IntermediateStart) != n || len(tv.IntermediateEnd) != n {
				return fmt.Errorf("sfnt: cvar tuple %d has a bad region", i)
			}
		}
	}
	return nil
}

// widenAxisRanges extends the range of every axis of t which does not
// contain its default, so that the default lies inside the range.
func widenAxisRanges(t *fvar.Table) {
	for i := range t.Axes {
		a := &t.Axes[i]
		a.Min = min(a.Min, a.Default)
		a.Max = max(a.Max, a.Default)
	}
}

// repairRegionAxis returns an axis which passes validRegionAxis and which
// has the same scalar as a for all coordinates in [-1, 1].  The result is
// false if there is no such axis.
func repairRegionAxis(a variation.RegionAxis) (variation.RegionAxis, bool) {
	if validRegionAxis(a) {
		return a, true
	}
	// axes which the scalar ignores
	if a.Peak == 0 || a.Start > a.Peak || a.Peak > a.End || (a.Start < 0 && a.End > 0) {
		return variation.RegionAxis{}, true
	}
	// Now start <= peak <= end, peak != 0, and the support lies on one side
	// of zero.  A bound beyond a peak at +-1 is never reached.
	switch a.Peak {
	case f2dot14One:
		a.End = min(a.End, f2dot14One)
	case -f2dot14One:
		a.Start = max(a.Start, -f2dot14One)
	}
	return a, validRegionAxis(a)
}

// repairRegion returns a region with n axes which passes checkStore and
// has the same scalar as r for all coordinates in [-1, 1].  Axes beyond n
// are evaluated at coordinate 0.  The result is false if r cannot be
// replaced like this: either r is zero at every such coordinate, or its
// scalar cannot be written as a region with valid coordinates.
func repairRegion(r variation.Region, n int) (variation.Region, bool) {
	res := make(variation.Region, n)
	for i, a := range r {
		a, ok := repairRegionAxis(a)
		if !ok {
			return nil, false
		}
		if i < n {
			res[i] = a
		} else if a.Peak != 0 {
			// zero at coordinate 0
			return nil, false
		}
	}
	return res, true
}

// repairStore makes the regions of s valid for n variation axes.  A region
// which cannot be repaired is replaced by an all-zero region, and the deltas
// of every column which refers to it are set to zero.  The result reports
// the replaced regions, or is nil if there are none.
func repairStore(s *variation.ItemVariationStore, n int) []bool {
	var removed []bool
	for i, r := range s.Regions {
		fixed, ok := repairRegion(r, n)
		if !ok {
			if removed == nil {
				removed = make([]bool, len(s.Regions))
			}
			removed[i] = true
			fixed = make(variation.Region, n)
		}
		s.Regions[i] = fixed
	}
	if removed == nil {
		return nil
	}
	for _, d := range s.Data {
		for col, ri := range d.RegionIndexes {
			if !removed[ri] {
				continue
			}
			for _, row := range d.Deltas {
				row[col] = 0
			}
		}
	}
	return removed
}

// dropInvalidVariations repairs the variation data of f which does not
// agree with the "fvar" table.  The "fvar", "avar", "gvar" and "cvar" tables
// are checked as they are read.  Without "fvar" the stores in the GDEF and
// CFF2 tables cannot be used.
func (f *Font) dropInvalidVariations() {
	n := f.axisCount()
	if f.Hvar != nil && f.Hvar.Store != nil {
		repairStore(f.Hvar.Store, n)
	}
	if f.Mvar != nil && f.Mvar.Store != nil {
		repairStore(f.Mvar.Store, n)
	}

	if g := f.Gdef; g != nil && hasRegions(g.ItemVarStore) {
		if n == 0 {
			c := *g
			c.ItemVarStore = nil
			f.Gdef = &c
			f.dropMissingVariations()
		} else {
			repairStore(g.ItemVarStore, n)
		}
	}

	if o, ok := f.Outlines.(*cff.OutlinesCFF2); ok && hasRegions(o.VarStore) {
		if n == 0 {
			// outlines which cannot vary are pinned to the default instance
			c := *o
			c.VarStore = nil
			f.Outlines = c.Instance(nil, nil)
		} else if removed := repairStore(o.VarStore, n); removed != nil {
			o.ClearRegionDeltas(removed)
		}
	}
}
