// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt_test

import (
	"bytes"
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"seehuhn.de/go/geom/matrix"
	"seehuhn.de/go/postscript/funit"

	"seehuhn.de/go/sfnt"
	"seehuhn.de/go/sfnt/avar"
	"seehuhn.de/go/sfnt/cff"
	"seehuhn.de/go/sfnt/fvar"
	"seehuhn.de/go/sfnt/glyf"
	"seehuhn.de/go/sfnt/glyph"
	"seehuhn.de/go/sfnt/hmtx"
	"seehuhn.de/go/sfnt/internal/debug"
	"seehuhn.de/go/sfnt/opentype/device"
	"seehuhn.de/go/sfnt/opentype/gtab"
	"seehuhn.de/go/sfnt/opentype/mathtable"
	"seehuhn.de/go/sfnt/os2"
	"seehuhn.de/go/sfnt/parser"
)

func simplePoints(t *testing.T, g *glyf.Glyph) []glyf.Point {
	t.Helper()
	sg, ok := g.Data.(glyf.SimpleGlyph)
	if !ok {
		t.Fatalf("glyph is not simple: %T", g.Data)
	}
	su, err := sg.Unpack()
	if err != nil {
		t.Fatal(err)
	}
	if len(su.Contours) != 1 {
		t.Fatalf("expected 1 contour, got %d", len(su.Contours))
	}
	return su.Contours[0]
}

func componentOffset(t *testing.T, g *glyf.Glyph, idx int) (float64, float64) {
	t.Helper()
	cg, ok := g.Data.(glyf.CompositeGlyph)
	if !ok {
		t.Fatalf("glyph is not composite: %T", g.Data)
	}
	cu, err := cg.Components[idx].Unpack()
	if err != nil {
		t.Fatal(err)
	}
	return cu.Trfm[4], cu.Trfm[5]
}

func cvtValues(data []byte) []int16 {
	out := make([]int16, len(data)/2)
	for i := range out {
		out[i] = int16(binary.BigEndian.Uint16(data[2*i:]))
	}
	return out
}

// TestInstantiateInstance pins the wght=900/wdth=75 instance against the
// hand-computed expectations in the fixture.
func TestInstantiateInstance(t *testing.T) {
	f := debug.MakeVarFont()
	exp := debug.MakeVarFontExpect()

	inst, err := f.Instantiate(map[string]float64{"wght": 900, "wdth": 75})
	if err != nil {
		t.Fatal(err)
	}

	if inst.IsVariable() {
		t.Error("instanced font is still variable")
	}

	o := inst.Outlines.(*glyf.Outlines)

	// IUP glyph outline
	if diff := cmp.Diff(exp.IUPPoints, simplePoints(t, o.Glyphs[debug.VarGidIUP])); diff != "" {
		t.Errorf("IUP glyph points (-want +got):\n%s", diff)
	}

	// composite component offset and recomputed bounding box
	dx, dy := componentOffset(t, o.Glyphs[debug.VarGidComp], 1)
	if dx != 500 || dy != -50 {
		t.Errorf("composite component offset = (%v, %v), want (500, -50)", dx, dy)
	}
	wantBBox := funit.Rect16{LLx: 100, LLy: -50, URx: 1140, URy: 900}
	if got := o.Glyphs[debug.VarGidComp].Rect16; got != wantBBox {
		t.Errorf("composite bbox = %+v, want %+v", got, wantBBox)
	}

	// advances: HVAR takes precedence over the (zero) phantom deltas
	if got, want := o.Widths[debug.VarGidRect], exp.RectAdvanceInstance; got != want {
		t.Errorf("Rect advance = %d, want %d (HVAR precedence)", got, want)
	}
	if got, want := o.Widths[debug.VarGidComp], exp.CompAdvanceInstance; got != want {
		t.Errorf("Comp advance = %d, want %d", got, want)
	}

	// MVAR: hasc adds +50 to Ascent, cpht adds -15 to CapHeight
	if got, want := inst.Ascent, funit.Int16(800+exp.HascDelta); got != want {
		t.Errorf("Ascent = %d, want %d", got, want)
	}
	if got, want := inst.CapHeight, funit.Int16(700+exp.CphtDelta); got != want {
		t.Errorf("CapHeight = %d, want %d", got, want)
	}

	// cvar
	if got := cvtValues(o.Tables["cvt "]); !slicesEqualInt16(got, exp.CVTInstance) {
		t.Errorf("cvt = %v, want %v", got, exp.CVTInstance)
	}

	// FeatureVariations substitution applied, then dropped
	if inst.Gsub.Variations != nil {
		t.Error("GSUB Variations not cleared")
	}
	if got := inst.Gsub.FeatureList[0].Lookups; len(got) != 1 || got[0] != 0 {
		t.Errorf("GSUB feature lookups = %v, want [0]", got)
	}

	// GPOS kern pair: static -40 folded with the +15 VariationIndex delta
	kern := inst.Gpos.LookupList[0].Subtables[0].(*gtab.Gpos2_1)
	pair := kern.Adjust[glyph.Pair{Left: debug.VarGidRect, Right: debug.VarGidIUP}]
	if pair.First.XAdvanceDev != nil {
		t.Error("GPOS device table not baked out")
	}
	wantKern := funit.Int16(exp.KernXAdvance) + funit.Int16(exp.KernDeltaInstance)
	if pair.First.XAdvance != wantKern {
		t.Errorf("kern XAdvance = %d, want %d", pair.First.XAdvance, wantKern)
	}
	if inst.Gdef.ItemVarStore != nil {
		t.Error("GDEF ItemVarStore not cleared")
	}

	// OS/2 classes
	if inst.Weight != 900 {
		t.Errorf("Weight = %d, want 900", inst.Weight)
	}
	if inst.Width != os2.Width(3) {
		t.Errorf("Width = %d, want 3", inst.Width)
	}
}

// TestInstantiateAvar pins the avar arithmetic at wght=650: normalized 0.5
// maps through avar to 0.75, so the all-points Rect glyph moves by 0.75x its
// tuple delta.
func TestInstantiateAvar(t *testing.T) {
	f := debug.MakeVarFont()

	inst, err := f.Instantiate(map[string]float64{"wght": 650})
	if err != nil {
		t.Fatal(err)
	}

	// Rect (gid 1) has an all-points wght tuple whose top corners rise by 200
	// at wght = +1.  The scalar at avar-mapped 0.75 is 0.75.
	const scalar = 0.75
	orig := [][2]funit.Int16{{100, 0}, {400, 0}, {400, 700}, {100, 700}}
	deltaY := []float64{0, 0, 200, 200}
	want := make([]glyf.Point, 4)
	for i, p := range orig {
		want[i] = glyf.Point{
			X:       p[0],
			Y:       p[1] + funit.Int16(math.Round(scalar*deltaY[i])),
			OnCurve: true,
		}
	}

	o := inst.Outlines.(*glyf.Outlines)
	if diff := cmp.Diff(want, simplePoints(t, o.Glyphs[debug.VarGidRect])); diff != "" {
		t.Errorf("Rect glyph points at wght=650 (-want +got):\n%s", diff)
	}
}

// TestInstantiateDefaults checks that pinning at the defaults reproduces the
// original outlines and drops the variation machinery.
func TestInstantiateDefaults(t *testing.T) {
	f := debug.MakeVarFont()
	orig := f.Outlines.(*glyf.Outlines)

	inst, err := f.Instantiate(nil)
	if err != nil {
		t.Fatal(err)
	}

	o := inst.Outlines.(*glyf.Outlines)
	for gid := range orig.Glyphs {
		og := orig.Glyphs[gid]
		ng := o.Glyphs[gid]
		if _, ok := og.Data.(glyf.SimpleGlyph); ok {
			if diff := cmp.Diff(simplePoints(t, og), simplePoints(t, ng)); diff != "" {
				t.Errorf("gid %d outline changed at defaults:\n%s", gid, diff)
			}
		}
	}
	for gid, w := range orig.Widths {
		if o.Widths[gid] != w {
			t.Errorf("gid %d width = %d, want %d", gid, o.Widths[gid], w)
		}
	}

	if inst.Fvar != nil || inst.Avar != nil || inst.Stat != nil || inst.Gvar != nil ||
		inst.Cvar != nil || inst.Hvar != nil || inst.Mvar != nil {
		t.Error("variation tables not fully dropped")
	}
	if inst.Ascent != f.Ascent || inst.CapHeight != f.CapHeight {
		t.Error("metrics changed at defaults")
	}
}

// TestInstantiateNoGvar checks that Instantiate tolerates a variable font
// whose gvar table is missing (Read sets Gvar to nil when it fails to
// decode, or on an axis-count mismatch, while leaving Fvar in place): glyph
// outlines and widths pass through unchanged instead of panicking.
func TestInstantiateNoGvar(t *testing.T) {
	f := debug.MakeVarFont()
	f.Gvar = nil
	f.Hvar = nil
	orig := f.Outlines.(*glyf.Outlines)

	inst, err := f.Instantiate(map[string]float64{"wght": 900, "wdth": 75})
	if err != nil {
		t.Fatal(err)
	}

	o := inst.Outlines.(*glyf.Outlines)
	for gid := range orig.Glyphs {
		og := orig.Glyphs[gid]
		ng := o.Glyphs[gid]
		if _, ok := og.Data.(glyf.SimpleGlyph); ok {
			if diff := cmp.Diff(simplePoints(t, og), simplePoints(t, ng)); diff != "" {
				t.Errorf("gid %d outline changed without gvar:\n%s", gid, diff)
			}
		}
	}
	for gid, w := range orig.Widths {
		if o.Widths[gid] != w {
			t.Errorf("gid %d width = %d, want %d", gid, o.Widths[gid], w)
		}
	}
}

// TestInstantiateReceiverUnmodified verifies that Instantiate does not mutate
// the receiver by comparing against an independent identical fixture.
func TestInstantiateReceiverUnmodified(t *testing.T) {
	f := debug.MakeVarFont()
	ref := debug.MakeVarFont()

	if _, err := f.Instantiate(map[string]float64{"wght": 900, "wdth": 75}); err != nil {
		t.Fatal(err)
	}

	opts := cmp.Options{cmpopts.IgnoreUnexported(sfnt.Font{})}
	if diff := cmp.Diff(ref, f, opts); diff != "" {
		t.Errorf("receiver mutated by Instantiate (-ref +f):\n%s", diff)
	}
}

// instanceNames holds the family and style names of a font.
type instanceNames struct {
	Family, Subfamily, Full, TypoFamily, TypoSubfamily, WWSFamily, WWSSubfamily string
}

func namesOf(f *sfnt.Font) instanceNames {
	names := f.Names.Choose()
	return instanceNames{
		names.Family, names.Subfamily, names.FullName,
		names.TypographicFamily, names.TypographicSubfamily, names.WWSFamily, names.WWSSubfamily,
	}
}

// styleFlags holds the style-linking flags of a font.
type styleFlags struct {
	Regular, Bold, Italic, Oblique bool
}

func flagsOf(f *sfnt.Font) styleFlags {
	return styleFlags{f.IsRegular, f.IsBold, f.IsItalic, f.IsOblique}
}

// varFontWithAxis returns the debug variable font with its second axis
// replaced by ax and with the given named instances.
func varFontWithAxis(ax fvar.Axis, instances ...fvar.Instance) *sfnt.Font {
	f := debug.MakeVarFont()
	f.Fvar.Axes[1] = ax
	f.Fvar.Instances = instances
	return f
}

func TestInstantiateNaming(t *testing.T) {
	// A named instance outside the four basic styles keeps its full style
	// name in the typographic names, and the other words of the style move
	// into the four-style family name.  The family is the typographic family
	// of the variable font, not the four-style family of its default instance.
	t.Run("named-instance", func(t *testing.T) {
		f := debug.MakeVarFont()
		f.Names.Windows.GetOrCreate("en-US").Family = "QuireVar Light"
		f.Names.Windows.GetOrCreate("en-US").TypographicFamily = "QuireVar"
		f.Names.Windows.GetOrCreate("en-US").TypographicSubfamily = "Light"
		inst, err := f.Instantiate(map[string]float64{"wght": 700, "wdth": 75})
		if err != nil {
			t.Fatal(err)
		}
		if got := inst.FontName; got != "QuireVar-BoldNarrow" {
			t.Errorf("PostScriptName = %q, want QuireVar-BoldNarrow", got)
		}
		want := instanceNames{
			Family:        "QuireVar Narrow",
			Subfamily:     "Bold",
			Full:          "QuireVar Bold Narrow",
			TypoFamily:    "QuireVar",
			TypoSubfamily: "Bold Narrow",
		}
		if diff := cmp.Diff(want, namesOf(inst)); diff != "" {
			t.Errorf("names (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(styleFlags{Bold: true}, flagsOf(inst)); diff != "" {
			t.Errorf("style flags (-want +got):\n%s", diff)
		}
	})

	// The names of a four-style instance need no typographic names.
	t.Run("four-style-instance", func(t *testing.T) {
		f := debug.MakeVarFont()
		f.Fvar.Instances = []fvar.Instance{
			{Coordinates: []float64{400, 100}, PostScriptNameID: 0xFFFF, Name: "Regular"},
			{Coordinates: []float64{700, 100}, PostScriptNameID: 0xFFFF, Name: "Bold"},
		}
		for _, tc := range []struct {
			wght  float64
			want  instanceNames
			flags styleFlags
		}{
			{400, instanceNames{Family: "QuireVar", Subfamily: "Regular", Full: "QuireVar"}, styleFlags{Regular: true}},
			{700, instanceNames{Family: "QuireVar", Subfamily: "Bold", Full: "QuireVar Bold"}, styleFlags{Bold: true}},
		} {
			inst, err := f.Instantiate(map[string]float64{"wght": tc.wght})
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.want, namesOf(inst)); diff != "" {
				t.Errorf("wght %g: names (-want +got):\n%s", tc.wght, diff)
			}
			if diff := cmp.Diff(tc.flags, flagsOf(inst)); diff != "" {
				t.Errorf("wght %g: style flags (-want +got):\n%s", tc.wght, diff)
			}
		}
	})

	// An instance outside the four basic styles has the four-style subfamily
	// "Regular", but is not the regular style.
	t.Run("qualified-regular", func(t *testing.T) {
		f := debug.MakeVarFont()
		f.Fvar.Instances = []fvar.Instance{
			{Coordinates: []float64{300, 75}, PostScriptNameID: 0xFFFF, Name: "Light Narrow"},
		}
		inst, err := f.Instantiate(map[string]float64{"wght": 300, "wdth": 75})
		if err != nil {
			t.Fatal(err)
		}
		want := instanceNames{
			Family:        "QuireVar Light Narrow",
			Subfamily:     "Regular",
			Full:          "QuireVar Light Narrow",
			TypoFamily:    "QuireVar",
			TypoSubfamily: "Light Narrow",
		}
		if diff := cmp.Diff(want, namesOf(inst)); diff != "" {
			t.Errorf("names (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(styleFlags{}, flagsOf(inst)); diff != "" {
			t.Errorf("style flags (-want +got):\n%s", diff)
		}
	})

	// The ital and slnt axes determine the italic and oblique flags, and the
	// four-style name agrees with them.
	t.Run("slope-axes", func(t *testing.T) {
		ital := varFontWithAxis(fvar.Axis{Tag: "ital", Min: 0, Default: 0, Max: 1, Name: "Italic"},
			fvar.Instance{Coordinates: []float64{700, 1}, PostScriptNameID: 0xFFFF, Name: "Bold Italic"})
		slnt := varFontWithAxis(fvar.Axis{Tag: "slnt", Min: -12, Default: 0, Max: 0, Name: "Slant"},
			fvar.Instance{Coordinates: []float64{600, -12}, PostScriptNameID: 0xFFFF, Name: "Semibold Oblique"})
		for _, tc := range []struct {
			f      *sfnt.Font
			coords map[string]float64
			want   instanceNames
			flags  styleFlags
		}{
			{
				ital, map[string]float64{"wght": 700, "ital": 1},
				instanceNames{Family: "QuireVar", Subfamily: "Bold Italic", Full: "QuireVar Bold Italic"},
				styleFlags{Bold: true, Italic: true},
			},
			{
				slnt, map[string]float64{"wght": 600, "slnt": -12},
				instanceNames{
					Family: "QuireVar Semibold", Subfamily: "Italic", Full: "QuireVar Semibold Oblique",
					TypoFamily: "QuireVar", TypoSubfamily: "Semibold Oblique",
				},
				styleFlags{Italic: true, Oblique: true},
			},
		} {
			inst, err := tc.f.Instantiate(tc.coords)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.want, namesOf(inst)); diff != "" {
				t.Errorf("%v: names (-want +got):\n%s", tc.coords, diff)
			}
			if diff := cmp.Diff(tc.flags, flagsOf(inst)); diff != "" {
				t.Errorf("%v: style flags (-want +got):\n%s", tc.coords, diff)
			}
		}
	})

	// The slant of the "slnt" axis is the italic angle of the instance, and
	// an unset caret slope follows it.
	t.Run("slant-angle", func(t *testing.T) {
		f := varFontWithAxis(fvar.Axis{Tag: "slnt", Min: -12, Default: 0, Max: 0, Name: "Slant"})
		f.CaretSlopeRise, f.CaretSlopeRun = 0, 0
		for _, slant := range []float64{0, -6.5, -12} {
			inst, err := f.Instantiate(map[string]float64{"slnt": slant})
			if err != nil {
				t.Fatal(err)
			}
			if inst.ItalicAngle != slant {
				t.Errorf("slnt %g: ItalicAngle = %g", slant, inst.ItalicAngle)
			}
			rise, run := hmtx.CaretSlope(slant / 180 * math.Pi)
			if inst.CaretSlopeRise != rise || inst.CaretSlopeRun != run {
				t.Errorf("slnt %g: caret slope %d/%d, want %d/%d",
					slant, inst.CaretSlopeRise, inst.CaretSlopeRun, rise, run)
			}
			if got := readBack(t, writeFont(t, inst)).ItalicAngle; got != slant {
				t.Errorf("slnt %g: ItalicAngle after round trip = %g", slant, got)
			}
		}
	})

	// Without an axis which determines a flag, the instance keeps the flag of
	// the variable font, and all style names mention the style.
	t.Run("inherited-flags", func(t *testing.T) {
		italic := debug.MakeVarFont()
		italic.IsItalic = true
		bold := debug.MakeVarFont()
		bold.Fvar.Axes[0].Tag = "XWGT"
		bold.Fvar.Instances = []fvar.Instance{
			{Coordinates: []float64{400, 75}, PostScriptNameID: 0xFFFF, Name: "Narrow"},
		}
		bold.IsBold = true
		for _, tc := range []struct {
			f      *sfnt.Font
			coords map[string]float64
			want   instanceNames
			flags  styleFlags
		}{
			{
				italic, map[string]float64{"wght": 700, "wdth": 75},
				instanceNames{
					Family: "QuireVar Narrow", Subfamily: "Bold Italic", Full: "QuireVar Bold Narrow Italic",
					TypoFamily: "QuireVar", TypoSubfamily: "Bold Narrow Italic",
				},
				styleFlags{Bold: true, Italic: true},
			},
			{
				bold, map[string]float64{"XWGT": 400, "wdth": 75},
				instanceNames{
					Family: "QuireVar Narrow", Subfamily: "Bold", Full: "QuireVar Bold Narrow",
					TypoFamily: "QuireVar", TypoSubfamily: "Bold Narrow",
				},
				styleFlags{Bold: true},
			},
		} {
			inst, err := tc.f.Instantiate(tc.coords)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.want, namesOf(inst)); diff != "" {
				t.Errorf("%v: names (-want +got):\n%s", tc.coords, diff)
			}
			if diff := cmp.Diff(tc.flags, flagsOf(inst)); diff != "" {
				t.Errorf("%v: style flags (-want +got):\n%s", tc.coords, diff)
			}
		}
	})

	t.Run("generated", func(t *testing.T) {
		f := debug.MakeVarFont()
		f.Names.Windows.GetOrCreate("en-US").Family = "QuireVar Light"
		f.Names.Windows.GetOrCreate("en-US").TypographicFamily = "QuireVar"
		f.Names.Windows.GetOrCreate("en-US").TypographicSubfamily = "Light"
		inst, err := f.Instantiate(map[string]float64{"wght": 650})
		if err != nil {
			t.Fatal(err)
		}
		if got := inst.FontName; got != "QuireVar_650wght_100wdth" {
			t.Errorf("PostScriptName = %q, want QuireVar_650wght_100wdth", got)
		}
		// no named instance and no STAT label for wght 650: the style is
		// composed from the coordinate and the label of wdth 100, and the
		// variable font's own style names do not carry over
		want := instanceNames{
			Family:        "QuireVar 650wght Normal",
			Subfamily:     "Regular",
			Full:          "QuireVar 650wght Normal",
			TypoFamily:    "QuireVar",
			TypoSubfamily: "650wght Normal",
		}
		if diff := cmp.Diff(want, namesOf(inst)); diff != "" {
			t.Errorf("names (-want +got):\n%s", diff)
		}
		if inst.IsRegular {
			t.Error("generated instance claims to be the regular style")
		}
	})

	// The WWS flag survives only if every axis is a WWS axis.  A face outside
	// the WWS model keeps its WWS family across such axes, but the style name
	// of an instance can carry qualifiers for any other axis, so there the
	// WWS names of the variable font do not describe it.
	t.Run("wws", func(t *testing.T) {
		wws := debug.MakeVarFont()
		wws.IsWWS = true
		caption := debug.MakeVarFont()
		caption.Names.Windows.GetOrCreate("en-US").WWSFamily = "QuireVar Caption"
		caption.Names.Windows.GetOrCreate("en-US").WWSSubfamily = "Regular"
		opsz := varFontWithAxis(fvar.Axis{Tag: "opsz", Min: 6, Default: 12, Max: 72, Name: "Optical Size"},
			fvar.Instance{Coordinates: []float64{400, 6}, PostScriptNameID: 0xFFFF, Name: "Caption"})
		opsz.Names.Windows.GetOrCreate("en-US").WWSFamily = "QuireVar Caption"
		opsz.Names.Windows.GetOrCreate("en-US").WWSSubfamily = "Regular"
		// a WWS subfamily without a WWS family names nothing
		noFamily := debug.MakeVarFont()
		noFamily.Names.Windows.GetOrCreate("en-US").WWSSubfamily = "Regular"
		for _, tc := range []struct {
			f                 *sfnt.Font
			coords            map[string]float64
			want              bool
			family, subfamily string
		}{
			{wws, map[string]float64{"wght": 700, "wdth": 75}, true, "", ""},
			{caption, map[string]float64{"wght": 700, "wdth": 75}, false, "QuireVar Caption", "Bold Narrow"},
			{opsz, map[string]float64{"opsz": 6}, false, "", ""},
			{noFamily, map[string]float64{"wght": 700, "wdth": 75}, false, "", ""},
		} {
			inst, err := tc.f.Instantiate(tc.coords)
			if err != nil {
				t.Fatal(err)
			}
			if inst.IsWWS != tc.want {
				t.Errorf("%v: IsWWS = %t, want %t", tc.coords, inst.IsWWS, tc.want)
			}
			names := inst.Names.Choose()
			if names.WWSFamily != tc.family || names.WWSSubfamily != tc.subfamily {
				t.Errorf("%v: WWS names %q, %q, want %q, %q", tc.coords,
					names.WWSFamily, names.WWSSubfamily, tc.family, tc.subfamily)
			}
		}
	})

	// The variable font's range of optical sizes does not describe an
	// instance with a pinned opsz axis, but applies to every instance of a font
	// without one.
	t.Run("optical-size", func(t *testing.T) {
		size := os2.OpticalSize{Lower: 120, Upper: 1440}
		plain := debug.MakeVarFont()
		plain.OpticalSize = size
		opsz := varFontWithAxis(fvar.Axis{Tag: "opsz", Min: 6, Default: 12, Max: 72, Name: "Optical Size"})
		opsz.OpticalSize = size

		inst, err := plain.Instantiate(map[string]float64{"wght": 700})
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(size, inst.OpticalSize); diff != "" {
			t.Errorf("optical size (-want +got):\n%s", diff)
		}
		inst, err = opsz.Instantiate(map[string]float64{"opsz": 8})
		if err != nil {
			t.Fatal(err)
		}
		want := os2.AllSizes
		if diff := cmp.Diff(want, inst.OpticalSize); diff != "" {
			t.Errorf("pinned opsz axis: optical size (-want +got):\n%s", diff)
		}
	})

	// an instance which matches the coordinates but carries no PostScript name
	// of its own cannot supply one, so the generated name is used
	t.Run("nameless-instance", func(t *testing.T) {
		f := debug.MakeVarFont()
		for i := range f.Fvar.Instances {
			f.Fvar.Instances[i].PostScriptName = ""
		}
		inst, err := f.Instantiate(map[string]float64{"wght": 700, "wdth": 75})
		if err != nil {
			t.Fatal(err)
		}
		if got := inst.FontName; got != "QuireVar_700wght_75wdth" {
			t.Errorf("PostScriptName = %q, want QuireVar_700wght_75wdth", got)
		}
	})

	t.Run("fractional", func(t *testing.T) {
		f := debug.MakeVarFont()
		inst, err := f.Instantiate(map[string]float64{"wdth": 87.5})
		if err != nil {
			t.Fatal(err)
		}
		if got := inst.FontName; got != "QuireVar_400wght_87.5wdth" {
			t.Errorf("PostScriptName = %q, want QuireVar_400wght_87.5wdth", got)
		}
	})

	t.Run("long-name-fallback", func(t *testing.T) {
		f := debug.MakeVarFont()
		f.VariationsPostScriptName = ""
		f.Names.Windows.GetOrCreate("en-US").Family = strings.Repeat("A", 200)
		inst, err := f.Instantiate(map[string]float64{"wght": 650})
		if err != nil {
			t.Fatal(err)
		}
		got := inst.FontName
		if len(got) > 127 {
			t.Errorf("PostScriptName length = %d, want <= 127", len(got))
		}
		if len(got) < 9 || got[len(got)-9] != '-' {
			t.Errorf("PostScriptName = %q, want an 8-hex-char hash suffix", got)
		}
	})

	// The hash fallback slices the prefix on its own, so the result must
	// still be a name the instance can be written with.
	t.Run("long-prefix-fallback", func(t *testing.T) {
		f := debug.MakeVarFont()
		f.Fvar.Instances = nil
		f.VariationsPostScriptName = strings.Repeat("x", 140)

		inst, err := f.Instantiate(nil)
		if err != nil {
			t.Fatal(err)
		}
		got := inst.FontName
		if len(got) < 9 || got[len(got)-9] != '-' {
			t.Errorf("PostScriptName = %q, want an 8-hex-char hash suffix", got)
		}
		if _, err := inst.Write(&bytes.Buffer{}); err != nil {
			t.Errorf("instance is not writable: %v", err)
		}
	})

	// A prefix outside the ASCII letters and digits cannot be reduced to one
	// without standing for a different family, so the family name is used.
	t.Run("non-ascii-prefix", func(t *testing.T) {
		f := debug.MakeVarFont()
		f.Fvar.Instances = nil
		f.Names.Windows.GetOrCreate("en-US").Family = "Quire Var"
		f.VariationsPostScriptName = "宋体"

		inst, err := f.Instantiate(nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := inst.FontName; got != "QuireVar_400wght_100wdth" {
			t.Errorf("PostScriptName = %q, want QuireVar_400wght_100wdth", got)
		}
	})

	// A prefix the caller supplied may hold anything.
	t.Run("invalid-prefix", func(t *testing.T) {
		f := debug.MakeVarFont()
		f.Fvar.Instances = nil
		f.VariationsPostScriptName = "Quire Var (draft)"

		inst, err := f.Instantiate(nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := inst.FontName; got != "QuireVardraft_400wght_100wdth" {
			t.Errorf("PostScriptName = %q, want QuireVardraft_400wght_100wdth", got)
		}
	})
}

// TestInstantiateRoundTrip checks that an instance of each glyph flavour
// survives a read-write-read cycle, and that instancing a CFF2 font yields a
// static CFF font rather than something which still needs a variation store.
func TestInstantiateRoundTrip(t *testing.T) {
	flavours := []struct {
		name    string
		build   func() *sfnt.Font
		wantCFF bool // CFF2 outlines instance to static CFF
	}{
		{"glyf", debug.MakeVarFont, false},
		{"cff2", debug.MakeVarCFF2Font, true},
	}
	instances := []struct {
		name   string
		coords map[string]float64
	}{
		{"defaults", nil},
		{"extremes", map[string]float64{"wght": 900, "wdth": 75}},
	}

	for _, f := range flavours {
		for _, in := range instances {
			t.Run(f.name+"/"+in.name, func(t *testing.T) {
				inst, err := f.build().Instantiate(in.coords)
				if err != nil {
					t.Fatal(err)
				}
				if f.wantCFF {
					if !inst.IsCFF() || inst.AsCFF() == nil {
						t.Fatalf("instance holds %T, want CFF outlines", inst.Outlines)
					}
					// Instantiate emits a CID-keyed CFF, so that the glyphs
					// keep their identity without a charset of names.
					if !inst.AsCFF().Outlines.IsCIDKeyed() {
						t.Error("instanced CFF is not CID-keyed")
					}
				}
				instanceRoundTrip(t, inst)
			})
		}
	}
}

// instanceRoundTrip writes inst, reads it back, then writes and reads it once
// more, and checks that the two reads agree.
//
// The comparison is between the two reads rather than against inst: the first
// write settles whatever the file format cannot express, and from there on the
// file has to be stable.  It also checks that what comes back is a static
// font, since an instance which kept its variation tables would round-trip
// perfectly well and still be wrong.
func instanceRoundTrip(t *testing.T, inst *sfnt.Font) {
	t.Helper()

	write := func(f *sfnt.Font) []byte {
		t.Helper()
		buf := &bytes.Buffer{}
		if _, err := f.Write(buf); err != nil {
			t.Fatalf("write failed: %v", err)
		}
		return buf.Bytes()
	}
	read := func(data []byte) *sfnt.Font {
		t.Helper()
		f, err := sfnt.Read(bytes.NewReader(data), parser.NewBudget(int64(len(data))))
		if err != nil {
			t.Fatalf("read failed: %v", err)
		}
		return f
	}

	if inst.IsVariable() {
		t.Error("instance is still variable")
	}

	// The first write is not compared: an in-memory instance may encode a
	// value more loosely than the reader hands it back, so writing what was
	// read can be a byte or two shorter without anything having been lost.
	// From the first read on, the file has to be stable.
	font1 := read(write(inst))
	data2 := write(font1)
	font2 := read(data2)

	if font1.IsVariable() {
		t.Error("the font read back is variable")
	}
	if font1.IsCFF2() {
		t.Error("the font read back is CFF2")
	}
	if data3 := write(font2); !bytes.Equal(data2, data3) {
		t.Errorf("writing is not a fixpoint: %d bytes, then %d", len(data2), len(data3))
	}
	if diff := cmp.Diff(font1, font2, fontCmpOptions(font1)...); diff != "" {
		t.Errorf("round trip failed (-first +second):\n%s", diff)
	}
}

func TestInstantiateErrors(t *testing.T) {
	t.Run("not-variable", func(t *testing.T) {
		f := debug.MakeVarFont()
		f.Fvar = nil
		if _, err := f.Instantiate(nil); err != sfnt.ErrNotVariable {
			t.Errorf("err = %v, want ErrNotVariable", err)
		}
	})

	t.Run("unknown-tag", func(t *testing.T) {
		f := debug.MakeVarFont()
		if _, err := f.Instantiate(map[string]float64{"zzzz": 1}); err == nil {
			t.Error("expected an error for an unknown axis tag")
		}
	})

	t.Run("feature-variations-raw", func(t *testing.T) {
		f := debug.MakeVarFont()
		f.Gsub.Variations = nil
		f.Gsub.VariationsRaw = []byte{0, 1}
		if _, err := f.Instantiate(nil); err == nil {
			t.Error("expected an error for unresolvable feature variations")
		}
	})

	t.Run("avar-v2", func(t *testing.T) {
		f := debug.MakeVarFont()
		f.Avar = &avar.Table{Raw: []byte{0, 2, 0, 0}}
		if _, err := f.Instantiate(nil); err == nil {
			t.Error("expected an error for an unsupported avar version")
		}
	})

	t.Run("cff2-outlines", func(t *testing.T) {
		f := debug.MakeVarFont()
		f.Outlines = &cff.Outlines{}
		if _, err := f.Instantiate(nil); err == nil {
			t.Error("expected an error for CFF outlines")
		}
	})
}

// TestInstantiateCompositeChain instances a font whose composite glyphs form a
// chain, each level referencing the next one twice.  Expanding such a chain
// costs exponential time in its depth; recomputing the composite boxes must
// not.  The depth is far beyond any real font.
func TestInstantiateCompositeChain(t *testing.T) {
	const depth = 64

	square := &glyf.SimpleUnpacked{Contours: []glyf.Contour{{
		{X: 0, Y: 0, OnCurve: true},
		{X: 100, Y: 0, OnCurve: true},
		{X: 100, Y: 100, OnCurve: true},
		{X: 0, Y: 100, OnCurve: true},
	}}}
	base := square.AsGlyph()

	glyphs := make(glyf.Glyphs, depth+1)
	glyphs[depth] = &base
	for i := depth - 1; i >= 0; i-- {
		next := glyph.ID(i + 1)
		glyphs[i] = &glyf.Glyph{
			Data: glyf.CompositeGlyph{Components: []glyf.GlyphComponent{
				(&glyf.ComponentUnpacked{Child: next, Trfm: matrix.Matrix{1, 0, 0, 1, 0, 0}}).Pack(),
				(&glyf.ComponentUnpacked{Child: next, Trfm: matrix.Matrix{1, 0, 0, 1, 10, 0}}).Pack(),
			}},
		}
	}

	f := debug.MakeVarFont()
	o := *f.Outlines.(*glyf.Outlines)
	o.Glyphs = glyphs
	o.Widths = make([]funit.Uint16, len(glyphs))
	o.Names = nil
	f.Outlines = &o
	f.Gvar.PerGlyph = nil // the gvar table stays, with no per-glyph data

	buf := &bytes.Buffer{}
	if _, err := f.Write(buf); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	f, err := sfnt.Read(bytes.NewReader(data), parser.NewBudget(int64(len(data))))
	if err != nil {
		t.Fatal(err)
	}

	inst, err := f.Instantiate(map[string]float64{"wght": 700})
	if err != nil {
		t.Fatal(err)
	}

	got := inst.Outlines.(*glyf.Outlines).Glyphs
	for i := range depth {
		want := funit.Rect16{URx: funit.Int16(100 + 10*(depth-i)), URy: 100}
		if got[i].Rect16 != want {
			t.Errorf("glyph %d: bbox = %+v, want %+v", i, got[i].Rect16, want)
		}
	}
}

// FuzzInstantiate feeds arbitrary sfnt data through Read and, for variable
// fonts, Instantiate.  It checks that Instantiate never panics or hangs, and
// that a successful instantiation round-trips through Write/Read as a
// non-variable font.
func FuzzInstantiate(f *testing.F) {
	varBuf := &bytes.Buffer{}
	if _, err := debug.MakeVarFont().Write(varBuf); err != nil {
		f.Fatal(err)
	}
	f.Add(varBuf.Bytes(), uint16(0), uint16(0))
	f.Add(varBuf.Bytes(), uint16(0xFFFF), uint16(0xFFFF))
	f.Add(varBuf.Bytes(), uint16(0x8000), uint16(0x4000))

	otherBuf := &bytes.Buffer{}
	if _, err := makeVariableFont(f).Write(otherBuf); err != nil {
		f.Fatal(err)
	}
	f.Add(otherBuf.Bytes(), uint16(0), uint16(0xFFFF))

	cff2Buf := &bytes.Buffer{}
	if _, err := debug.MakeVarCFF2Font().Write(cff2Buf); err != nil {
		f.Fatal(err)
	}
	f.Add(cff2Buf.Bytes(), uint16(0), uint16(0))
	f.Add(cff2Buf.Bytes(), uint16(0xFFFF), uint16(0xFFFF))

	f.Fuzz(func(t *testing.T, data []byte, c1, c2 uint16) {
		font, err := sfnt.Read(bytes.NewReader(data), parser.NewBudget(int64(len(data))))
		if err != nil || !font.IsVariable() {
			return
		}

		// scale c1, c2 into the ranges of the first two axes; any further
		// axes are left at their default value.
		coords := make(map[string]float64)
		axes := font.VariationAxes()
		for i, u := range []uint16{c1, c2} {
			if i >= len(axes) {
				break
			}
			ax := axes[i]
			frac := float64(u) / 0xFFFF
			coords[ax.Tag] = ax.Min + frac*(ax.Max-ax.Min)
		}

		inst, err := font.Instantiate(coords)
		if err != nil {
			return
		}

		instanceRoundTrip(t, inst)
	})
}

func slicesEqualInt16(a, b []int16) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestInstantiatePhantomAdvancesMatchHVAR checks that the two routes to an
// instanced advance width agree.
//
// A font with TrueType outlines can describe advance variation twice over:
// HVAR states it directly, and the gvar deltas for the advance phantom point
// imply it.  Both are legitimate sources, and [sfnt.Font.Instantiate] uses
// HVAR where there is one and the phantom points otherwise, so a font whose
// two answers differ lays out differently depending on which a consumer
// happens to read.  Nothing in the file format ties the two together, which
// leaves the job to the font — and, for the fixture, to this test.
//
// The comparison is exact.  Both routes scale integer deltas by the same
// region scalars, accumulate in float64 and round once at the end, so inputs
// which agree produce identical results with no tolerance needed.
func TestInstantiatePhantomAdvancesMatchHVAR(t *testing.T) {
	// coordinates between the axis extremes as well as on them, so that the
	// region scalars are fractions rather than only 0 and 1
	coords := []map[string]float64{
		nil,
		{"wght": 900},
		{"wght": 700},
		{"wght": 433},
		{"wdth": 75},
		{"wdth": 88},
		{"wght": 900, "wdth": 75},
		{"wght": 613, "wdth": 97},
	}

	// guard against a fixture which lost its advance variation, and with it
	// any ability to tell the two routes apart
	seen := make(map[float64]bool)

	for _, c := range coords {
		withHVAR, err := debug.MakeVarFont().Instantiate(c)
		if err != nil {
			t.Fatal(err)
		}

		noHVAR := debug.MakeVarFont()
		noHVAR.Hvar = nil
		viaPhantom, err := noHVAR.Instantiate(c)
		if err != nil {
			t.Fatal(err)
		}

		for gid := range withHVAR.NumGlyphs() {
			want := withHVAR.GlyphWidth(glyph.ID(gid))
			got := viaPhantom.GlyphWidth(glyph.ID(gid))
			if got != want {
				t.Errorf("%v gid %d: HVAR gives %v, the phantom points give %v",
					c, gid, want, got)
			}
			seen[want] = true
		}
	}

	if len(seen) <= debug.MakeVarFont().NumGlyphs() {
		t.Errorf("%d distinct advances over %d instances; no advance varies",
			len(seen), len(coords))
	}
}

// TestInstantiateKeepsVertical pins the current behaviour for vertical
// metrics: a variable font keeps them through a write/read cycle, and
// Instantiate and ConvertCFF2 carry the values of the default instance
// unchanged, since "VVAR" is not supported.
func TestInstantiateKeepsVertical(t *testing.T) {
	coords := map[string]float64{"wght": 900, "wdth": 75}
	for _, c := range []struct {
		name    string
		font    *sfnt.Font
		convert func(f *sfnt.Font) (*sfnt.Font, error)
	}{
		{"glyf/Instantiate", debug.MakeVarFont(), func(f *sfnt.Font) (*sfnt.Font, error) {
			return f.Instantiate(coords)
		}},
		{"CFF2/Instantiate", debug.MakeVarCFF2Font(), func(f *sfnt.Font) (*sfnt.Font, error) {
			return f.Instantiate(coords)
		}},
		{"CFF2/ConvertCFF2", debug.MakeVarCFF2Font(), (*sfnt.Font).ConvertCFF2},
		{"static CFF2/ConvertCFF2", makeCFF2Font(), (*sfnt.Font).ConvertCFF2},
	} {
		t.Run(c.name, func(t *testing.T) {
			font := c.font
			font.Vertical = sfnt.VerticalFixture(font)

			buf := &bytes.Buffer{}
			if _, err := font.Write(buf); err != nil {
				t.Fatal(err)
			}
			font1, err := sfnt.Read(bytes.NewReader(buf.Bytes()), parser.NewBudget(int64(buf.Len())))
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(font.Vertical, font1.Vertical); diff != "" {
				t.Fatalf("variable font round trip (-want +got):\n%s", diff)
			}

			inst, err := c.convert(font1)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(font.Vertical, inst.Vertical); diff != "" {
				t.Errorf("instance (-want +got):\n%s", diff)
			}

			buf.Reset()
			if _, err := inst.Write(buf); err != nil {
				t.Fatal(err)
			}
			inst2, err := sfnt.Read(bytes.NewReader(buf.Bytes()), parser.NewBudget(int64(buf.Len())))
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(font.Vertical, inst2.Vertical); diff != "" {
				t.Errorf("instance round trip (-want +got):\n%s", diff)
			}
		})
	}
}

// TestInstantiateRange checks that Instantiate fails where a value with its
// variation delta added does not fit into 16 bits, and succeeds at the
// default instance.
func TestInstantiateRange(t *testing.T) {
	cases := []struct {
		name string
		make func() *sfnt.Font
	}{
		{"MATH value", func() *sfnt.Font {
			// +25 at wght=900
			vi := &device.Table{DeltaFormat: device.VariationIndexFormat}
			f := debug.MakeVarFont()
			f.Math = &mathtable.Info{}
			f.Math.Constants.AxisHeight = mathtable.Value{V: 32760, Device: vi}
			return f
		}},
		{"GPOS value", func() *sfnt.Font {
			// the kern pair carries the same delta as the MATH value
			f := debug.MakeVarFont()
			adj := f.Gpos.LookupList[0].Subtables[0].(*gtab.Gpos2_1).Adjust
			for _, a := range adj {
				a.First.XAdvance = 32760
			}
			return f
		}},
		{"ascent", func() *sfnt.Font {
			// MVAR adds 50 at wght=900
			f := debug.MakeVarFont()
			f.Ascent = 32760
			return f
		}},
		{"advance width", func() *sfnt.Font {
			// HVAR adds 80 to glyph Rect at wght=900
			f := debug.MakeVarFont()
			f.Outlines.(*glyf.Outlines).Widths[debug.VarGidRect] = 65500
			return f
		}},
		{"CFF2 advance width", func() *sfnt.Font {
			// HVAR adds 50 to glyph 1 at wght=900
			f := debug.MakeVarCFF2Font()
			f.Outlines.(*cff.OutlinesCFF2).Widths[1] = 65500
			return f
		}},
		{"composite bounding box", func() *sfnt.Font {
			// gvar moves component 1 by +200 and the right edge of its
			// child by +40 at wght=900, so the box reaches x = 32840 while
			// the offset still fits
			f := debug.MakeVarFont()
			g := f.Outlines.(*glyf.Outlines).Glyphs[debug.VarGidComp]
			comps := g.Data.(glyf.CompositeGlyph).Components
			u, err := comps[1].Unpack()
			if err != nil {
				t.Fatal(err)
			}
			u.Trfm[4] = 32000
			comps[1] = u.Pack()
			return f
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := c.make().Instantiate(map[string]float64{"wght": 400}); err != nil {
				t.Errorf("default instance: %v", err)
			}
			if _, err := c.make().Instantiate(map[string]float64{"wght": 900}); err == nil {
				t.Error("out-of-range value accepted")
			}
		})
	}
}

// TestInstantiateStoredHeightZero checks that MVAR deltas apply to the stored
// cap height, even where that is 0 and the font has glyphs to measure.
func TestInstantiateStoredHeightZero(t *testing.T) {
	f := debug.MakeVarFont()
	exp := debug.MakeVarFontExpect()
	f.CapHeight = 0

	inst, err := f.Instantiate(map[string]float64{"wght": 900, "wdth": 75})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := inst.CapHeight, funit.Int16(math.Floor(exp.CphtDelta+0.5)); got != want {
		t.Errorf("CapHeight = %d, want %d", got, want)
	}
}
