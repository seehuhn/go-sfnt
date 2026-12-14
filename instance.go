// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"seehuhn.de/go/membudget"
	"seehuhn.de/go/postscript/funit"

	"seehuhn.de/go/sfnt/cff"
	"seehuhn.de/go/sfnt/fvar"
	"seehuhn.de/go/sfnt/glyf"
	"seehuhn.de/go/sfnt/glyph"
	"seehuhn.de/go/sfnt/hmtx"
	"seehuhn.de/go/sfnt/internal/vardelta"
	"seehuhn.de/go/sfnt/mvar"
	"seehuhn.de/go/sfnt/name"
	"seehuhn.de/go/sfnt/opentype/gtab"
	"seehuhn.de/go/sfnt/os2"
	"seehuhn.de/go/sfnt/variation"
)

// ErrNotVariable is returned by [Font.Instantiate] when the font defines no
// variation axes.
var ErrNotVariable = errors.New("sfnt: font is not variable")

// Instantiate pins every axis of a variable font and returns a new static
// font.  coords maps axis tags to user-scale values; axes omitted from coords
// keep their default value, and an unknown tag causes an error.
//
// Each user-scale value is first clamped to the range of its axis, and the
// normalised coordinates are rounded to F2Dot14 precision.  Values which the
// font stores as integers are rounded by the OpenType rounding rule; the
// outline coordinates and private dictionary values of CFF2 outlines are
// blended without rounding.
//
// The receiver is left unmodified.  The returned font carries no variation
// tables: the glyph outlines, advance widths, "cvt " values, font-wide
// metrics and GPOS/GDEF/MATH device adjustments are all resolved to the
// pinned instance, and its PostScript name follows Adobe Technical Note
// #5902.  The vertical metrics in [Font.Vertical], if any, are carried over
// unchanged from the default instance.
//
// The "wght", "ital" and "slnt" axes set the bold, italic and oblique flags:
// the instance is bold at weight 700, italic at ital 1 or at a non-zero
// slant, and oblique at a non-zero slant unless ital is 1.  A font without
// one of these axes keeps the corresponding flags.  The "slnt" axis also sets
// [Font.ItalicAngle] to the slant of the instance.  The caret slope is that
// of the variable font, adjusted by the MVAR deltas; an unset slope is first
// derived from the italic angle of the instance.
//
// The family and style names, and the regular flag, are set as by
// [Font.SetNames], with the typographic family of the variable font as the
// family.  At a named instance, the style is the name of the instance.
// Elsewhere, the style consists of the labels of the "STAT" axis value tables
// which match the coordinates, in the axis ordering of the STAT table and
// without the elidable labels.  An axis which no axis value table matches
// contributes its coordinate in the form used for generated PostScript names,
// for example "650wght".  If every label is elidable, the style is the elided
// fallback name of the STAT table, or all labels if it has none.
//
// The WWS flag survives only if every axis is "wght", "wdth", "ital" or
// "slnt".  If every axis is one of these and the font has a WWS family name,
// the instance keeps the WWS family and takes its style name, as set by
// [Font.SetNames], as its WWS subfamily; otherwise the WWS names are cleared.
// If the font has an "opsz" axis, the optical size range of the instance is
// [os2.AllSizes].
//
// If a value of the instance does not fit into the 16-bit field which stores
// it in a font file, Instantiate returns an error.
func (f *Font) Instantiate(coords map[string]float64) (*Font, error) {
	// step 1: guards
	if !f.IsVariable() {
		return nil, ErrNotVariable
	}
	if f.Avar != nil && !f.Avar.IsSupported() {
		return nil, errors.New("sfnt: avar version 2 not supported")
	}
	if (f.Gsub != nil && f.Gsub.VariationsRaw != nil) ||
		(f.Gpos != nil && f.Gpos.VariationsRaw != nil) {
		return nil, errors.New("sfnt: unresolvable feature variations")
	}
	switch f.Outlines.(type) {
	case *glyf.Outlines, *cff.OutlinesCFF2:
		// supported outline flavors
	default:
		// plain CFF outlines are not variable
		return nil, errors.New("sfnt: outlines are not variable")
	}

	// step 2: normalize the axis coordinates
	norm, err := f.Fvar.Normalize(coords)
	if err != nil {
		return nil, err
	}
	if f.Avar != nil {
		norm = f.Avar.Map(norm)
	}

	// effective clamped user-scale value per axis, for OS/2 classes and naming
	userValues := make([]float64, len(f.Fvar.Axes))
	for i, ax := range f.Fvar.Axes {
		v := ax.Default
		if c, ok := coords[ax.Tag]; ok {
			v = c
		}
		userValues[i] = clampFloat(v, ax.Min, ax.Max)
	}

	// step 3: the result is a copy; every structure we mutate is deep-copied
	// below so the receiver stays untouched.
	out := *f

	// steps 4–6: resolve the glyph outlines, advance widths and cvt values to
	// the pinned instance.  The flavor-specific arm sets out.Outlines; the
	// shared tail below (steps 7–12) is flavor-agnostic.
	switch o := f.Outlines.(type) {
	case *glyf.Outlines:
		if err := instanceGlyf(f, &out, o, norm); err != nil {
			return nil, err
		}
	case *cff.OutlinesCFF2:
		if err := instanceCFF2(f, &out, o, norm); err != nil {
			return nil, err
		}
	}

	// The "slnt" axis gives the slant in degrees counterclockwise from
	// vertical, as ItalicAngle does.  This precedes step 7, which derives an
	// unset caret slope from the italic angle.
	for i, ax := range f.Fvar.Axes {
		if ax.Tag == "slnt" {
			out.ItalicAngle = math.Round(userValues[i]*65536) / 65536
		}
	}

	// step 7: MVAR font-wide metrics
	if err := applyMVAR(&out, f.Mvar, norm); err != nil {
		return nil, err
	}

	// Step 8: OS/2 weight and width classes, and the style-linking flags of
	// the axes which determine them.  Without such an axis the instance keeps
	// the flags of the variable font.
	var hasItal, hasSlnt, hasOpsz bool
	var italValue, slntValue float64
	allWWS := true
	for i, ax := range f.Fvar.Axes {
		switch ax.Tag {
		case "wght":
			out.Weight = os2.Weight(clampInt(int(math.Round(userValues[i])), 1, 1000))
			out.IsBold = out.Weight == os2.WeightBold
		case "wdth":
			out.Width = widthClass(userValues[i])
		case "ital":
			hasItal, italValue = true, userValues[i]
		case "slnt":
			hasSlnt, slntValue = true, userValues[i]
		case "opsz":
			hasOpsz = true
			allWWS = false
		default:
			allWWS = false
		}
	}
	if hasItal || hasSlnt {
		cursive := hasItal && italValue == 1
		slanted := hasSlnt && slntValue != 0
		out.IsItalic = cursive || slanted
		out.IsOblique = slanted && !cursive
	}

	// an instance name can carry qualifiers for non-WWS axes, and the
	// optical size range of the variable font does not describe an instance
	// with a pinned opsz axis
	out.IsWWS = f.IsWWS && allWWS
	if hasOpsz {
		out.OpticalSize = os2.AllSizes
	}

	// steps 9 & 10: GSUB/GPOS feature variations and GPOS/GDEF/MATH device baking
	resolve := func(outer, inner uint16) int64 {
		if f.Gdef == nil || f.Gdef.ItemVarStore == nil {
			return 0
		}
		return int64(variation.OTRound(f.Gdef.ItemVarStore.Evaluate(outer, inner, norm)))
	}
	if f.Gsub != nil {
		c := *f.Gsub
		c.FeatureList = applyFeatureVariations(f.Gsub.FeatureList, f.Gsub.Variations, norm)
		c.Variations = nil
		out.Gsub = &c
	}
	if f.Gpos != nil {
		c := *f.Gpos
		c.FeatureList = applyFeatureVariations(f.Gpos.FeatureList, f.Gpos.Variations, norm)
		c.Variations = nil
		ll, err := f.Gpos.LookupList.BakeVariationDevices(resolve)
		if err != nil {
			return nil, err
		}
		c.LookupList = ll
		out.Gpos = &c
	}
	if f.Gdef != nil {
		g, err := f.Gdef.BakeVariationDevices(resolve)
		if err != nil {
			return nil, err
		}
		g.ItemVarStore = nil
		out.Gdef = g
	}
	if f.Math != nil {
		m, err := f.Math.BakeVariationDevices(resolve)
		if err != nil {
			return nil, err
		}
		out.Math = m
	}

	// step 11: drop the variation tables
	out.Fvar = nil
	out.Avar = nil
	out.Stat = nil
	out.Gvar = nil
	out.Cvar = nil
	out.Hvar = nil
	out.Mvar = nil

	// Step 12: the names of the pinned instance.  A named instance supplies
	// its PostScript name (Adobe TN #5902) and its style name; elsewhere in
	// the design space the style name is composed from the STAT table.  The
	// names of the variable font itself do not describe the instance.
	inst := namedInstance(f, userValues)
	out.FontName = instanceName(f, inst, userValues, out.MaxFontNameLen())
	out.VariationsPostScriptName = ""
	var style string
	if inst != nil {
		style = inst.Name
	}
	if style == "" {
		style = instanceStyle(f, userValues)
	}
	setInstanceNames(&out, f, inst, style, allWWS)

	return &out, nil
}

// setInstanceNames sets the family and style names of an instance of the
// variable font f.  style is the non-empty style name of the instance, and
// allWWS reports whether every axis of f is a weight, width or slope axis.
// The style-linking flags of out must already describe the instance.
//
// The WWS family of f carries over where the axes vary only weight, width
// and slope, with the style name as the WWS subfamily.
func setInstanceNames(out *Font, f *Font, inst *fvar.Instance, style string, allWWS bool) {
	names := f.Names.Choose()
	family := names.Family
	if names.TypographicFamily != "" {
		family = names.TypographicFamily
	}
	out.Names = f.Names.Clone()
	out.SetNames(family, style)

	en := out.Names.Windows["en-US"]
	if allWWS && names.WWSFamily != "" {
		en.WWSFamily = names.WWSFamily
		en.WWSSubfamily = out.styleName()
	}

	// The English four-style rules cannot split a translated instance
	// name into family and subfamily.  Keep the translation intact.
	owned := variationNameIDs(f.Fvar, f.Stat)
	fp := featureParamNameSet(out.Gsub, out.Gpos)
	localize := func(src, dst name.Tables) {
		for tag, t := range dst {
			if t == en {
				continue
			}
			orig := src[tag]
			t.TypographicFamily = orig.TypographicFamily
			if t.TypographicFamily == "" {
				t.TypographicFamily = orig.Family
			}
			if en.Family == family {
				t.Family = t.TypographicFamily
			}
			if inst != nil {
				t.TypographicSubfamily = orig.Extra[name.ID(inst.NameID)]
				if en.Subfamily == style {
					t.Subfamily = t.TypographicSubfamily
				}
				if t.TypographicFamily != "" && t.TypographicSubfamily != "" {
					t.FullName = fullName(t.TypographicFamily, t.TypographicSubfamily)
				}
			}
			if allWWS && orig.WWSFamily != "" {
				t.WWSFamily, t.WWSSubfamily = orig.WWSFamily, t.TypographicSubfamily
			}
			maps.DeleteFunc(t.Extra, func(id name.ID, _ string) bool {
				return owned[id] && !fp.Contains(id)
			})
			if len(t.Extra) == 0 {
				t.Extra = nil
			}
		}
	}
	localize(f.Names.Windows, out.Names.Windows)
	localize(f.Names.Mac, out.Names.Mac)
	localize(f.Names.Unicode, out.Names.Unicode)
	out.Names.Prune()
}

// ConvertCFF2 returns a copy of the font with its CFF2 glyph outlines
// converted to static CFF outlines.  For a variable font this pins all
// axes at their default values (like Instantiate with no coordinates);
// use Instantiate to select other coordinates.  The vertical metrics in
// [Font.Vertical], if any, are carried over unchanged from the default
// instance.  ConvertCFF2 returns an error if the font does not use CFF2
// outlines.
func (f *Font) ConvertCFF2() (*Font, error) {
	o, ok := f.Outlines.(*cff.OutlinesCFF2)
	if !ok {
		return nil, errors.New("sfnt: font does not use CFF2 outlines")
	}
	if f.IsVariable() {
		return f.Instantiate(nil)
	}

	// static font: no axes to pin, so metrics and naming stay untouched.
	out := *f
	out.Names = f.Names.Clone()
	if err := instanceCFF2(f, &out, o, nil); err != nil {
		return nil, err
	}
	return &out, nil
}

// instanceGlyf resolves the TrueType glyph outlines, advance widths and cvt
// values of out to the instance at norm (steps 4–6 of Instantiate).
func instanceGlyf(f *Font, out *Font, outlines *glyf.Outlines, norm []variation.F2Dot14) error {
	// step 4: instance the glyph outlines
	numGlyphs := len(outlines.Glyphs)
	newGlyphs := make(glyf.Glyphs, numGlyphs)
	phantomAdvances := make([]funit.Uint16, numGlyphs)

	if f.Gvar != nil {
		var totalGvar int64
		for _, gd := range f.Gvar.PerGlyph {
			totalGvar += int64(len(gd.Data))
		}
		workBudget := min(int64(64)*totalGvar+(1<<20), 1<<28)

		for gid := range numGlyphs {
			var gvarLen int64
			if gid < len(f.Gvar.PerGlyph) {
				gvarLen = int64(len(f.Gvar.PerGlyph[gid].Data))
			}
			// A fresh per-glyph budget bounds one glyph's scratch (proportional to
			// its point count and gvar block); the cumulative work budget bounds
			// total CPU across all glyphs.
			budget := membudget.New(int64(1<<24) + 64*gvarLen)
			res, err := f.Gvar.Apply(outlines.Glyphs, outlines.Widths, glyph.ID(gid), norm, budget, &workBudget)
			if err != nil {
				return err
			}
			newGlyphs[gid] = res.Glyph
			phantomAdvances[gid] = res.Advance
		}
		if err := newGlyphs.RecomputeCompositeBBoxes(); err != nil {
			return err
		}
	} else {
		// no gvar table: glyph outlines and advances are unaffected by the
		// variation coordinates.
		copy(newGlyphs, outlines.Glyphs)
		copy(phantomAdvances, outlines.Widths)
	}

	newOutlines := *outlines
	newOutlines.Glyphs = newGlyphs

	// step 5: advance widths (HVAR takes precedence over phantom advances)
	if f.Hvar != nil || outlines.Widths != nil {
		newWidths := make([]funit.Uint16, numGlyphs)
		for gid := range numGlyphs {
			if f.Hvar != nil {
				var base float64
				if gid < len(outlines.Widths) {
					base = float64(outlines.Widths[gid])
				}
				w, err := vardelta.Uint16[funit.Uint16](variation.OTRound(base + f.Hvar.AdvanceDelta(glyph.ID(gid), norm)))
				if err != nil {
					return err
				}
				newWidths[gid] = w
			} else {
				newWidths[gid] = phantomAdvances[gid]
			}
		}
		newOutlines.Widths = newWidths
	}

	// step 6: cvt via cvar
	if f.Cvar != nil {
		if cvt, ok := outlines.Tables["cvt "]; ok {
			tables := maps.Clone(outlines.Tables)
			newCvt, err := f.Cvar.Apply(cvt, norm)
			if err != nil {
				return err
			}
			tables["cvt "] = newCvt
			newOutlines.Tables = tables
		}
	}
	out.Outlines = &newOutlines
	return nil
}

// instanceCFF2 resolves the CFF2 glyph outlines and advance widths of out to
// the instance at norm (steps 4–6 of Instantiate), producing static CID-keyed
// CFF outlines.  The top-level font matrix (out.FontMatrix, copied from the
// receiver) is unchanged, so the rendering transform matches the CFF2 font.
func instanceCFF2(f *Font, out *Font, outlines *cff.OutlinesCFF2, norm []variation.F2Dot14) error {
	// advance widths in design units; HVAR overrides the static widths when
	// present.  outlines.Widths is in design units, but HVAR deltas are in
	// hmtx (UnitsPerEm) units, so the delta is applied to the hmtx width and
	// the result, rounded and checked against the hmtx range as for a font
	// with TrueType outlines, is converted back to design units.
	var widths []float64
	if f.Hvar != nil {
		widths = make([]float64, len(outlines.Glyphs))
		upm := float64(f.UnitsPerEm)
		for gid := range widths {
			q := outlines.GlyphAdvanceScale(f.FontMatrix, glyph.ID(gid))
			// the hmtx width, rounded as the writer does; for a width read
			// from a file, this also undoes the conversion error
			var base float64
			if gid < len(outlines.Widths) {
				base = math.Round(outlines.Widths[gid] * q * upm)
			}
			delta := f.Hvar.AdvanceDelta(glyph.ID(gid), norm)
			h, err := vardelta.Uint16[funit.Uint16](variation.OTRound(base + delta))
			if err != nil {
				return err
			}
			widths[gid] = advanceFromHmtx(h, q, upm)
		}
	}

	out.Outlines = outlines.Instance(norm, widths)
	return nil
}

// applyFeatureVariations returns feats with the substitutions of the first
// matching variation record applied.  Features named by the winning record get
// their lookup lists replaced wholesale; every other feature is shared with
// feats.  If no record matches (or there are none), feats is returned as is.
func applyFeatureVariations(feats gtab.FeatureListInfo, vars []gtab.FeatureVariationRecord, norm []variation.F2Dot14) gtab.FeatureListInfo {
	if len(vars) == 0 {
		return feats
	}
	var rec *gtab.FeatureVariationRecord
	for i := range vars {
		if vars[i].Matches(norm) {
			rec = &vars[i]
			break
		}
	}
	if rec == nil {
		return feats
	}
	out := slices.Clone(feats)
	for _, sub := range rec.Substitutions {
		idx := int(sub.FeatureIndex)
		if idx < 0 || idx >= len(out) {
			continue
		}
		feat := *out[idx]
		feat.Lookups = slices.Clone(sub.Lookups)
		out[idx] = &feat
	}
	return out
}

// applyMVAR folds the supported MVAR deltas into the metric fields of out.
// It returns an error if a metric no longer fits into its 16-bit field.
func applyMVAR(out *Font, mv *mvar.Table, norm []variation.F2Dot14) error {
	if mv == nil {
		return nil
	}
	m := &mvarDeltas{mv: mv, norm: norm}
	// MVAR has no tags for the hhea ascent, descent and line gap.  Where
	// they equal the typographic metrics, they follow those, so that the two
	// sets stay equal in every instance.
	hheaSynced := out.HheaAscent == out.Ascent &&
		out.HheaDescent == out.Descent &&
		out.HheaLineGap == out.LineGap
	addInt16(m, &out.Ascent, "hasc")
	addInt16(m, &out.Descent, "hdsc")
	addInt16(m, &out.LineGap, "hlgp")
	if hheaSynced {
		out.HheaAscent = out.Ascent
		out.HheaDescent = out.Descent
		out.HheaLineGap = out.LineGap
	}
	addUint16(m, &out.WinAscent, "hcla")
	addUint16(m, &out.WinDescent, "hcld")
	addInt16(m, &out.CapHeight, "cpht")
	addInt16(m, &out.XHeight, "xhgt")
	addFloat(m, &out.UnderlinePosition, "undo")
	addFloat(m, &out.UnderlineThickness, "unds")
	addInt16(m, &out.StrikeoutSize, "strs")
	addInt16(m, &out.StrikeoutPosition, "stro")
	addInt16(m, &out.Subscript.XSize, "sbxs")
	addInt16(m, &out.Subscript.YSize, "sbys")
	addInt16(m, &out.Subscript.XOffset, "sbxo")
	addInt16(m, &out.Subscript.YOffset, "sbyo")
	addInt16(m, &out.Superscript.XSize, "spxs")
	addInt16(m, &out.Superscript.YSize, "spys")
	addInt16(m, &out.Superscript.XOffset, "spxo")
	addInt16(m, &out.Superscript.YOffset, "spyo")
	// a slope given as (0, 0) is derived from the italic angle on writing,
	// and the deltas apply to the derived slope
	if out.CaretSlopeRise == 0 && out.CaretSlopeRun == 0 {
		out.CaretSlopeRise, out.CaretSlopeRun = hmtx.CaretSlope(out.ItalicAngle / 180 * math.Pi)
	}
	addInt16(m, &out.CaretSlopeRise, "hcrs")
	addInt16(m, &out.CaretSlopeRun, "hcrn")
	addInt16(m, &out.CaretOffset, "hcof")
	return m.err
}

// mvarDeltas holds the state of [applyMVAR]: the table, the normalised
// location, and the first error.
type mvarDeltas struct {
	mv   *mvar.Table
	norm []variation.F2Dot14
	err  error
}

// addInt16 adds the delta for tag to *field.
func addInt16[T ~int16](m *mvarDeltas, field *T, tag string) {
	if d, ok := m.mv.Delta(tag, m.norm); ok && m.err == nil {
		*field, m.err = vardelta.Int16[T](variation.OTRound(float64(*field) + d))
	}
}

// addUint16 adds the delta for tag to *field.
func addUint16[T ~uint16](m *mvarDeltas, field *T, tag string) {
	if d, ok := m.mv.Delta(tag, m.norm); ok && m.err == nil {
		*field, m.err = vardelta.Uint16[T](variation.OTRound(float64(*field) + d))
	}
}

// addFloat adds the delta for tag to *field.
func addFloat(m *mvarDeltas, field *funit.Float64, tag string) {
	if d, ok := m.mv.Delta(tag, m.norm); ok {
		*field = funit.Float64(variation.OTRound(float64(*field) + d))
	}
}

// widthClassTable maps the wdth axis percentage to an OS/2 usWidthClass value.
var widthClassTable = [...]struct {
	pct float64
	cls os2.Width
}{
	{50, 1}, {62.5, 2}, {75, 3}, {87.5, 4}, {100, 5},
	{112.5, 6}, {125, 7}, {150, 8}, {200, 9},
}

// widthClass returns the OS/2 usWidthClass nearest to the wdth percentage pct.
// Ties resolve toward the smaller (narrower) class.
func widthClass(pct float64) os2.Width {
	best := widthClassTable[0].cls
	bestDiff := math.Abs(pct - widthClassTable[0].pct)
	for _, e := range widthClassTable[1:] {
		if d := math.Abs(pct - e.pct); d < bestDiff {
			bestDiff = d
			best = e.cls
		}
	}
	return best
}

// namedInstance returns the named instance sitting at the given user
// coordinates, or nil if the font has none there.
func namedInstance(f *Font, userValues []float64) *fvar.Instance {
	for i := range f.Fvar.Instances {
		inst := &f.Fvar.Instances[i]
		if len(inst.Coordinates) != len(userValues) {
			continue
		}
		match := true
		for j, c := range inst.Coordinates {
			if math.Abs(c-userValues[j]) > 1.0/65536 {
				match = false
				break
			}
		}
		if match {
			return inst
		}
	}
	return nil
}

// instanceName derives the PostScript name of the instance following Adobe
// Technical Note #5902.  inst is the named instance at these coordinates, or
// nil if there is none, and maxLen is the greatest number of bytes the
// instanced font can carry.
//
// Every part of a generated name is confined to the characters the "name"
// table allows, so the result is always a name the instanced font can be
// written with.
func instanceName(f *Font, inst *fvar.Instance, userValues []float64, maxLen int) string {
	// a named instance whose coordinates match exactly wins
	if inst != nil && inst.PostScriptName != "" {
		return inst.PostScriptName
	}

	// generated name: prefix + one "_<value><tag>" group per axis in fvar order.
	// The prefix is filtered here rather than only as part of the assembled
	// name, because the length fallback below slices it on its own and a raw
	// prefix would put the removed characters back.
	prefix := repairVariationsName(f.VariationsPostScriptName)
	if prefix == "" {
		// no prefix of its own: fall back to the family name, stripped down to
		// the same character set
		prefix = keepAlnum(f.Names.Choose().Family)
	}
	tags := axisTagNames(f.Fvar.Axes)
	var b strings.Builder
	b.WriteString(prefix)
	for i := range f.Fvar.Axes {
		b.WriteByte('_')
		b.WriteString(renderFixed(userValues[i]))
		b.WriteString(tags[i])
	}
	name := b.String()

	// keep PostScript names within the length limit; over the limit we fall
	// back to a deterministic hash, which TN #5902 permits as an
	// implementation-defined last resort.
	if len(name) > maxLen {
		sum := sha256.Sum256([]byte(name))
		suffix := "-" + hex.EncodeToString(sum[:])[:8]
		// the prefix is ASCII letters and digits, so a byte is a character
		keep := min(max(maxLen-len(suffix), 0), len(prefix))
		name = prefix[:keep] + suffix
	}
	return name
}

// axisTagNames returns the strings standing for the axis tags in a generated
// instance name.
//
// A tag is used as it stands only where it already consists of ASCII letters
// and digits.  Removing the offending characters from the others would not do,
// because two different tags can reduce to the same string and the name would
// then no longer tell the axes apart; a substitute built from the position of
// the axis is used instead.  A substitute which clashes with a tag the font
// already uses is lengthened until it does not.
func axisTagNames(axes []fvar.Axis) []string {
	names := make([]string, len(axes))
	used := make(map[string]bool)
	for i, ax := range axes {
		if isAlnum(ax.Tag) {
			names[i] = ax.Tag
			used[ax.Tag] = true
		}
	}
	for i := range axes {
		if names[i] != "" {
			continue
		}
		name := "X" + strconv.Itoa(i)
		for used[name] {
			name = "X" + name
		}
		names[i] = name
		used[name] = true
	}
	return names
}

// renderFixed renders a user-scale axis value as a minimal decimal, rounding to
// the 16.16 grid, without trailing zeros and without a point for integers.
func renderFixed(v float64) string {
	fixed := toFixed(v)
	if fixed%65536 == 0 {
		return strconv.FormatInt(fixed/65536, 10)
	}
	return strconv.FormatFloat(float64(fixed)/65536, 'f', -1, 64)
}

func clampFloat(v, lo, hi float64) float64 {
	return math.Max(lo, math.Min(v, hi))
}

func clampInt(v, lo, hi int) int {
	return max(lo, min(v, hi))
}
