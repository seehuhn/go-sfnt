// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"

	"seehuhn.de/go/sfnt/fvar"
	"seehuhn.de/go/sfnt/name"
	"seehuhn.de/go/sfnt/opentype/gtab"
	"seehuhn.de/go/sfnt/stat"
)

// canonicalizeVariationNames assigns deterministic "name" table IDs (>= 256)
// to the fvar/STAT name strings in fv and st, in the order: fvar axes, fvar
// instances (name, then PostScript name), STAT design axes, STAT axis
// values, then the STAT elided fallback name.  Identical strings share
// an ID only if this cannot conflate different translations.  Entries
// with no resolved name retain their IDs, which remain reserved.
//
// fv and st are modified in place; either may be nil.  Read and Write share
// this function, through [cloneVariationNames], so that a font's stored
// NameIDs always end up identical to the ones Write would assign, keeping
// read-write-read round trips stable.
//
// New IDs avoid all extra names and feature parameter references.  If the
// font-specific range 256 to 32767 has too few free IDs left, an error is
// returned and the contents of fv and st are unspecified.
//
// The return value carries the allocated strings keyed by ID, for
// registration in the "name" table; it is nil when no strings were
// allocated.
func canonicalizeVariationNames(fv *fvar.Table, st *stat.Table, ids *variationIDs) (map[name.ID]string, error) {
	preserved := preservedVariationNameIDs(fv, st)
	reserved := func(id name.ID) bool {
		return preserved[id] || ids.extra[id] != "" || ids.fp.Contains(id)
	}

	extra := make(map[name.ID]string)
	next := minExtraNameID
	type key struct {
		source name.ID // zero for names without translations
		text   string
	}
	seen := make(map[key]name.ID)
	full := false
	alloc := func(old uint16, s string) uint16 {
		k := key{text: s}
		id := name.ID(old)
		if ids.localized[id] {
			// Keep translations at their original ID unless another use needs
			// that ID, or two formerly shared names have diverged.
			if id >= minExtraNameID && !reserved(id) && (extra[id] == "" || extra[id] == s) {
				extra[id] = s
				return old
			}
			k.source = id
		}
		if id, ok := seen[k]; ok {
			return uint16(id)
		}
		for next <= maxExtraNameID && (ids.localized[next] || reserved(next)) {
			next++
		}
		if next > maxExtraNameID {
			full = true
			return 0
		}
		id = next
		next++
		seen[k] = id
		if k.source != 0 {
			ids.copies[k.source] = append(ids.copies[k.source], id)
		}
		extra[id] = s
		return uint16(id)
	}

	if fv != nil {
		for i := range fv.Axes {
			if fv.Axes[i].Name != "" {
				fv.Axes[i].NameID = alloc(fv.Axes[i].NameID, fv.Axes[i].Name)
			}
		}
		for i := range fv.Instances {
			inst := &fv.Instances[i]
			if inst.Name != "" {
				inst.NameID = alloc(inst.NameID, inst.Name)
			}
			if inst.PostScriptName != "" {
				inst.PostScriptNameID = alloc(inst.PostScriptNameID, inst.PostScriptName)
			}
		}
	}

	if st != nil {
		for i := range st.DesignAxes {
			if st.DesignAxes[i].Name != "" {
				st.DesignAxes[i].NameID = alloc(st.DesignAxes[i].NameID, st.DesignAxes[i].Name)
			}
		}
		for i, av := range st.AxisValues {
			st.AxisValues[i] = assignAxisValueName(av, alloc)
		}
		if st.ElidedFallbackName != "" {
			st.ElidedFallbackNameID = alloc(st.ElidedFallbackNameID, st.ElidedFallbackName)
		}
	}

	if full {
		return nil, errNoFreeNameID
	}
	if len(extra) == 0 {
		return nil, nil
	}
	return extra, nil
}

var errNoFreeNameID = errors.New("sfnt: too many name table entries")

// variationIDs tracks existing references separately from the default
// variation strings, which live in fvar and STAT rather than Table.Extra.
type variationIDs struct {
	extra     map[name.ID]string
	fp        nameIDSet
	localized map[name.ID]bool
	copies    map[name.ID][]name.ID
}

func (f *Font) variationIDs() *variationIDs {
	ids := &variationIDs{
		fp:        featureParamNameSet(f.Gsub, f.Gpos),
		localized: make(map[name.ID]bool),
		copies:    make(map[name.ID][]name.ID),
	}
	for key, t := range f.Names.All() {
		if key == defaultNameKey {
			ids.extra = t.Extra
			continue
		}
		// The default instance and STAT fallback can refer to the
		// standard subfamily names rather than font-specific names.
		if t.Subfamily != "" {
			ids.localized[2] = true
		}
		if t.TypographicSubfamily != "" {
			ids.localized[17] = true
		}
		for id := range t.Extra {
			ids.localized[id] = true
		}
	}
	return ids
}

// Copy rather than move: a feature may still refer to the old ID.
func (ids *variationIDs) copyTranslations(names name.Info) {
	if len(ids.copies) == 0 {
		return
	}
	for key, t := range names.All() {
		if key == defaultNameKey {
			continue
		}
		for id, dests := range ids.copies {
			text := t.Get(id)
			if text == "" {
				continue
			}
			if t.Extra == nil {
				t.Extra = make(map[name.ID]string)
			}
			for _, dest := range dests {
				t.Extra[dest] = text
			}
		}
	}
}

// readNames assigns the same variation IDs as Write.  If the IDs run out,
// drop feature references, extra names and variation names in that order.
func (f *Font) readNames() {
	owned := variationNameIDs(f.Fvar, f.Stat)
	for _, t := range f.Names.All() {
		maps.DeleteFunc(t.Extra, func(id name.ID, val string) bool {
			return id < minExtraNameID || id > maxExtraNameID || val == ""
		})
	}
	if f.canonicalizeNames(owned) {
		return
	}

	dropFeatureParamNames(f.Gsub)
	dropFeatureParamNames(f.Gpos)
	if f.canonicalizeNames(owned) {
		return
	}

	for _, t := range f.Names.All() {
		t.Extra = nil
	}
	if f.canonicalizeNames(owned) {
		return
	}

	// Without names, no IDs are allocated and the remaining IDs are kept
	// as they are, so no canonicalization is needed.
	f.Stat = nil
	if fv := f.Fvar; fv != nil {
		for i := range fv.Axes {
			fv.Axes[i].Name = ""
		}
		for i := range fv.Instances {
			fv.Instances[i].Name = ""
			fv.Instances[i].PostScriptName = ""
		}
	}
}

// canonicalizeNames removes default variation strings unless a feature
// still needs them.  On failure the original variation IDs remain intact.
func (f *Font) canonicalizeNames(owned map[name.ID]bool) bool {
	ids := f.variationIDs()
	if en := f.Names.Windows["en-US"]; en != nil {
		maps.DeleteFunc(en.Extra, func(id name.ID, _ string) bool {
			return owned[id] && !ids.fp.Contains(id)
		})
		if len(en.Extra) == 0 {
			en.Extra = nil
		}
	}
	fv, st, _, err := cloneVariationNames(f.Fvar, f.Stat, ids)
	if err != nil {
		return false
	}
	ids.copyTranslations(f.Names)
	f.Fvar, f.Stat = fv, st
	return true
}

// cloneVariationNames returns copies of fv and st with the name IDs assigned
// by [canonicalizeVariationNames], together with the allocated strings.
// Either table may be nil.  Only ids.copies is modified.
func cloneVariationNames(fv *fvar.Table, st *stat.Table, ids *variationIDs) (*fvar.Table, *stat.Table, map[name.ID]string, error) {
	if fv != nil {
		fv = cloneFvar(fv)
	}
	if st != nil {
		st = cloneStat(st)
	}
	extra, err := canonicalizeVariationNames(fv, st, ids)
	if err != nil {
		return nil, nil, nil, err
	}
	return fv, st, extra, nil
}

// dropFeatureParamNames removes the references to entries of the "name"
// table from the feature parameters.  A stylistic set has no parameters
// without its name, so its parameters are removed altogether.
func dropFeatureParamNames(g *gtab.Info) {
	if g == nil {
		return
	}
	for i, feat := range g.FeatureList {
		c := *feat
		switch p := feat.Params.(type) {
		case *gtab.FeatureParamsSize:
			// a zero subfamily ID marks the remaining fields as unused
			c.Params = &gtab.FeatureParamsSize{DesignSize: p.DesignSize}
		case *gtab.FeatureParamsStylisticSet:
			c.Params = nil
		case *gtab.FeatureParamsCharacterVariants:
			c.Params = &gtab.FeatureParamsCharacterVariants{
				Format:     p.Format,
				Characters: p.Characters,
			}
		default:
			continue
		}
		g.FeatureList[i] = &c
	}
}

// preservedVariationNameIDs collects the numeric name IDs of entries whose
// resolved Name is empty.  canonicalizeVariationNames leaves those IDs
// untouched, so its allocator must avoid handing any of them out to a
// different entry.
func preservedVariationNameIDs(fv *fvar.Table, st *stat.Table) map[name.ID]bool {
	preserved := make(map[name.ID]bool)

	if fv != nil {
		for i := range fv.Axes {
			if fv.Axes[i].Name == "" {
				preserved[name.ID(fv.Axes[i].NameID)] = true
			}
		}
		for i := range fv.Instances {
			inst := &fv.Instances[i]
			if inst.Name == "" {
				preserved[name.ID(inst.NameID)] = true
			}
			// PostScriptNameID 0xFFFF marks "absent", not a preserved ID.
			if inst.PostScriptName == "" && inst.PostScriptNameID != 0xFFFF {
				preserved[name.ID(inst.PostScriptNameID)] = true
			}
		}
	}

	if st != nil {
		for i := range st.DesignAxes {
			if st.DesignAxes[i].Name == "" {
				preserved[name.ID(st.DesignAxes[i].NameID)] = true
			}
		}
		for _, av := range st.AxisValues {
			if id, ok := emptyAxisValueNameID(av); ok {
				preserved[id] = true
			}
		}
		if st.ElidedFallbackName == "" {
			preserved[name.ID(st.ElidedFallbackNameID)] = true
		}
	}

	return preserved
}

// emptyAxisValueNameID returns av's NameID and true when its resolved Name
// is empty.
func emptyAxisValueNameID(av stat.AxisValue) (name.ID, bool) {
	switch v := av.(type) {
	case *stat.Format1:
		if v.Name == "" {
			return name.ID(v.NameID), true
		}
	case *stat.Format2:
		if v.Name == "" {
			return name.ID(v.NameID), true
		}
	case *stat.Format3:
		if v.Name == "" {
			return name.ID(v.NameID), true
		}
	case *stat.Format4:
		if v.Name == "" {
			return name.ID(v.NameID), true
		}
	}
	return 0, false
}

func cloneFvar(t *fvar.Table) *fvar.Table {
	c := *t
	c.Axes = slices.Clone(t.Axes)
	c.Instances = slices.Clone(t.Instances)
	for i := range c.Instances {
		c.Instances[i].Coordinates = slices.Clone(t.Instances[i].Coordinates)
	}
	return &c
}

func cloneStat(t *stat.Table) *stat.Table {
	c := *t
	c.DesignAxes = slices.Clone(t.DesignAxes)
	c.AxisValues = slices.Clone(t.AxisValues) // elements replaced by the caller
	return &c
}

// assignAxisValueName returns a copy of av with its NameID reassigned when its
// resolved Name is non-empty.
func assignAxisValueName(av stat.AxisValue, alloc func(uint16, string) uint16) stat.AxisValue {
	switch v := av.(type) {
	case *stat.Format1:
		c := *v
		if c.Name != "" {
			c.NameID = alloc(c.NameID, c.Name)
		}
		return &c
	case *stat.Format2:
		c := *v
		if c.Name != "" {
			c.NameID = alloc(c.NameID, c.Name)
		}
		return &c
	case *stat.Format3:
		c := *v
		if c.Name != "" {
			c.NameID = alloc(c.NameID, c.Name)
		}
		return &c
	case *stat.Format4:
		c := *v
		c.Values = slices.Clone(v.Values)
		if c.Name != "" {
			c.NameID = alloc(c.NameID, c.Name)
		}
		return &c
	default:
		return av
	}
}

// variationNameIDs returns the name IDs referred to by fv and st.
func variationNameIDs(fv *fvar.Table, st *stat.Table) map[name.ID]bool {
	ids := make(map[name.ID]bool)
	if fv != nil {
		for i := range fv.Axes {
			ids[name.ID(fv.Axes[i].NameID)] = true
		}
		for i := range fv.Instances {
			inst := &fv.Instances[i]
			ids[name.ID(inst.NameID)] = true
			if inst.PostScriptNameID != 0xFFFF {
				ids[name.ID(inst.PostScriptNameID)] = true
			}
		}
	}
	if st != nil {
		for i := range st.DesignAxes {
			ids[name.ID(st.DesignAxes[i].NameID)] = true
		}
		for _, av := range st.AxisValues {
			switch v := av.(type) {
			case *stat.Format1:
				ids[name.ID(v.NameID)] = true
			case *stat.Format2:
				ids[name.ID(v.NameID)] = true
			case *stat.Format3:
				ids[name.ID(v.NameID)] = true
			case *stat.Format4:
				ids[name.ID(v.NameID)] = true
			}
		}
		ids[name.ID(st.ElidedFallbackNameID)] = true
	}
	return ids
}

// nameIDSet is a set of name IDs, stored as sorted, disjoint intervals so
// that a range of IDs from a file costs constant space.
type nameIDSet []nameIDRange

// nameIDRange is the half-open interval [lo, hi) of name IDs.
type nameIDRange struct{ lo, hi int }

// newNameIDSet sorts and merges the given intervals.
func newNameIDSet(rr []nameIDRange) nameIDSet {
	slices.SortFunc(rr, func(a, b nameIDRange) int { return cmp.Compare(a.lo, b.lo) })
	var res nameIDSet
	for _, r := range rr {
		if r.lo >= r.hi {
			continue
		}
		if n := len(res); n > 0 && r.lo <= res[n-1].hi {
			res[n-1].hi = max(res[n-1].hi, r.hi)
			continue
		}
		res = append(res, r)
	}
	return res
}

// Contains reports whether id is in the set.
func (s nameIDSet) Contains(id name.ID) bool {
	i, _ := slices.BinarySearchFunc(s, int(id), func(r nameIDRange, id int) int {
		return cmp.Compare(r.hi-1, id)
	})
	return i < len(s) && s[i].lo <= int(id)
}

// featureParamNameSet returns the set of name IDs referred to by the feature
// parameters of the given GSUB and GPOS tables.
func featureParamNameSet(gsub, gpos *gtab.Info) nameIDSet {
	return newNameIDSet(featureParamNameIDs(featureParamNameIDs(nil, gsub), gpos))
}

// featureParamNameIDs appends to rr the intervals of name IDs referred to by
// the feature parameters of the given GSUB or GPOS table.
func featureParamNameIDs(rr []nameIDRange, g *gtab.Info) []nameIDRange {
	if g == nil {
		return rr
	}
	one := func(id uint16) nameIDRange { return nameIDRange{int(id), int(id) + 1} }
	for _, feat := range g.FeatureList {
		switch p := feat.Params.(type) {
		case *gtab.FeatureParamsSize:
			rr = append(rr, one(p.SubfamilyNameID))
		case *gtab.FeatureParamsStylisticSet:
			rr = append(rr, one(p.UINameID))
		case *gtab.FeatureParamsCharacterVariants:
			rr = append(rr,
				one(p.FeatUILabelNameID),
				one(p.FeatUITooltipTextNameID),
				one(p.SampleTextNameID))
			lo := int(p.FirstParamUILabelNameID)
			hi := min(lo+int(p.NumNamedParameters), 1<<16)
			rr = append(rr, nameIDRange{lo, hi})
		}
	}
	return rr
}

// Valid range for font-specific name IDs.
const (
	minExtraNameID name.ID = 256
	maxExtraNameID name.ID = 32767
)

// assignVariationNameIDs prepares copies of fvar, STAT and name for writing.
func (f *Font) assignVariationNameIDs() (*fvar.Table, *stat.Table, name.Info, error) {
	ids := f.variationIDs()
	fv, st, extra, err := cloneVariationNames(f.Fvar, f.Stat, ids)
	if err != nil {
		return nil, nil, name.Info{}, err
	}
	names := f.Names.Clone()
	ids.copyTranslations(names)
	if len(extra) > 0 {
		en := names.Windows.GetOrCreate("en-US")
		maps.Copy(extra, en.Extra)
		en.Extra = extra
	}
	return fv, st, names, nil
}

func (f *Font) checkExtraNames() error {
	preserved := preservedVariationNameIDs(f.Fvar, f.Stat)
	for key, t := range f.Names.All() {
		for id, val := range t.Extra {
			if key == defaultNameKey && preserved[id] {
				return fmt.Errorf("sfnt: extra name ID %d is used by a variation table", id)
			}
			if id < minExtraNameID || id > maxExtraNameID {
				return fmt.Errorf("sfnt: extra name ID %d out of range", id)
			}
			if val == "" {
				return fmt.Errorf("sfnt: empty string for extra name ID %d", id)
			}
		}
	}
	return nil
}
