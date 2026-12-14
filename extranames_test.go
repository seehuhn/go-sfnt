// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/google/go-cmp/cmp"
	"golang.org/x/text/language"

	"seehuhn.de/go/sfnt"
	"seehuhn.de/go/sfnt/internal/debug"
	"seehuhn.de/go/sfnt/name"
	"seehuhn.de/go/sfnt/opentype/coverage"
	"seehuhn.de/go/sfnt/opentype/gtab"
)

func addStylisticSet(f *sfnt.Font, id uint16) {
	if f.Gsub == nil {
		f.Gsub = &gtab.Info{
			ScriptList: gtab.ScriptListInfo{},
			LookupList: gtab.LookupList{{
				Meta: &gtab.LookupMetaInfo{LookupType: 1},
				Subtables: []gtab.Subtable{
					&gtab.Gsub1_1{Cov: coverage.Set{1: true}, Delta: 1},
				},
			}},
		}
	}
	idx := gtab.FeatureIndex(len(f.Gsub.FeatureList))
	f.Gsub.FeatureList = append(f.Gsub.FeatureList, &gtab.Feature{
		Tag:     "ss01",
		Lookups: []gtab.LookupIndex{0},
		Params:  &gtab.FeatureParamsStylisticSet{UINameID: id},
	})
	lang := language.MustParse("und-Grek")
	sf := f.Gsub.ScriptList[lang]
	if sf == nil {
		sf = &gtab.Features{}
		f.Gsub.ScriptList[lang] = sf
	}
	sf.Optional = append(sf.Optional, idx)
}

func writeRead(t *testing.T, f *sfnt.Font) *sfnt.Font {
	t.Helper()
	buf := &bytes.Buffer{}
	if _, err := f.Write(buf); err != nil {
		t.Fatal(err)
	}
	return readBack(t, buf.Bytes())
}

func ss01ID(t *testing.T, f *sfnt.Font) name.ID {
	t.Helper()
	for _, feat := range f.Gsub.FeatureList {
		if p, ok := feat.Params.(*gtab.FeatureParamsStylisticSet); ok {
			return name.ID(p.UINameID)
		}
	}
	t.Fatal("no stylistic set feature")
	return 0
}

func TestExtraNamesRoundTrip(t *testing.T) {
	f := debug.MakeSimpleFont()
	addStylisticSet(f, 256)
	f.Names.Windows.GetOrCreate("en-US").Extra = map[name.ID]string{256: "Alternate a", 300: "Unreferenced"}

	f1 := writeRead(t, f)
	if diff := cmp.Diff(f.Names.Windows["en-US"].Extra, f1.Names.Windows["en-US"].Extra); diff != "" {
		t.Errorf("extra names differ (-want +got):\n%s", diff)
	}
	if id := ss01ID(t, f1); id != 256 {
		t.Errorf("name ID changed to %d", id)
	}

	f2 := writeRead(t, f1)
	if diff := cmp.Diff(f1.Names.Windows["en-US"].Extra, f2.Names.Windows["en-US"].Extra); diff != "" {
		t.Errorf("second read differs (-want +got):\n%s", diff)
	}
}

func TestExtraNamesVariationCollision(t *testing.T) {
	f := debug.MakeVarFont()
	addStylisticSet(f, 256)
	f.Names.Windows.GetOrCreate("en-US").Extra = map[name.ID]string{256: "Alternate a"}

	f1 := writeRead(t, f)
	f2 := writeRead(t, f1)
	for i, g := range []*sfnt.Font{f1, f2} {
		id := ss01ID(t, g)
		if got := g.Names.Windows["en-US"].Extra[id]; got != "Alternate a" {
			t.Errorf("read %d: name %d = %q", i+1, id, got)
		}
		if g.Fvar.Axes[0].Name != f.Fvar.Axes[0].Name {
			t.Errorf("read %d: axis name %q", i+1, g.Fvar.Axes[0].Name)
		}
		if g.Fvar.Axes[0].NameID == uint16(id) {
			t.Errorf("read %d: axis shares name ID %d", i+1, id)
		}
	}
	if diff := cmp.Diff(f1.Names.Windows["en-US"].Extra, f2.Names.Windows["en-US"].Extra); diff != "" {
		t.Errorf("extra names differ (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(f1.Fvar, f2.Fvar); diff != "" {
		t.Errorf("fvar differs (-want +got):\n%s", diff)
	}
}

// TestExtraNamesFeatureParamsReserved checks that the names of the
// variation tables never take a name ID which a feature parameter refers to,
// also where the string equals one of the variation names.
func TestExtraNamesFeatureParamsReserved(t *testing.T) {
	f := writeRead(t, debug.MakeVarFont())
	axisName := f.Fvar.Axes[0].Name
	id := f.Fvar.Axes[0].NameID
	addStylisticSet(f, id)
	f.Names.Windows.GetOrCreate("en-US").Extra = map[name.ID]string{name.ID(id): axisName}
	f.Names.Windows.GetOrCreate("de-DE").Extra = map[name.ID]string{name.ID(id): "Gewicht"}

	f2 := writeRead(t, f)
	f3 := writeRead(t, f2)
	for i, g := range []*sfnt.Font{f2, f3} {
		feature, axis := ss01ID(t, g), name.ID(g.Fvar.Axes[0].NameID)
		de := g.Names.Windows["de-DE"]
		if feature == axis || de == nil || de.Get(feature) != "Gewicht" || de.Get(axis) != "Gewicht" {
			t.Errorf("read %d: expected separate German labels for feature %d and axis %d, got %v", i+2, feature, axis, de)
		}
		if got := g.Names.Windows["en-US"].Extra[feature]; got != axisName {
			t.Errorf("read %d: label %q, want %q", i+2, got, axisName)
		}
		if g.Fvar.Axes[0].Name != axisName {
			t.Errorf("read %d: axis name %q", i+2, g.Fvar.Axes[0].Name)
		}
	}
	if diff := cmp.Diff(f2.Names.Windows["en-US"].Extra, f3.Names.Windows["en-US"].Extra); diff != "" {
		t.Errorf("extra names differ (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(f2.Fvar, f3.Fvar); diff != "" {
		t.Errorf("fvar differs (-want +got):\n%s", diff)
	}
}

// addCharacterVariant adds a feature "cv01" whose named parameters use the
// name IDs first, first+1, ..., first+n-1.
func addCharacterVariant(f *sfnt.Font, first, n uint16) {
	addStylisticSet(f, 256)
	feat := f.Gsub.FeatureList[len(f.Gsub.FeatureList)-1]
	feat.Tag = "cv01"
	feat.Params = &gtab.FeatureParamsCharacterVariants{
		NumNamedParameters:      n,
		FirstParamUILabelNameID: first,
	}
}

// TestExtraNamesCharacterVariantRange checks that the names of the variation
// tables avoid the whole range of named parameters of a character variant
// feature, including IDs for which the font has no string, so that a
// read-write-read cycle is stable.
func TestExtraNamesCharacterVariantRange(t *testing.T) {
	f := writeRead(t, debug.MakeVarFont())
	addCharacterVariant(f, 256, 5)
	f.Names.Windows.GetOrCreate("en-US").Extra = map[name.ID]string{256: "One", 257: "Two", 258: "Three"}

	f2 := writeRead(t, f)
	if diff := cmp.Diff(f.Names.Windows["en-US"].Extra, f2.Names.Windows["en-US"].Extra); diff != "" {
		t.Errorf("extra names differ (-want +got):\n%s", diff)
	}
	f3 := writeRead(t, f2)
	if diff := cmp.Diff(f2.Names.Windows["en-US"].Extra, f3.Names.Windows["en-US"].Extra); diff != "" {
		t.Errorf("second read differs (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(f2.Fvar, f3.Fvar); diff != "" {
		t.Errorf("fvar differs (-want +got):\n%s", diff)
	}
}

// TestWriteNoFreeNameIDs checks that Write fails when the feature parameters
// leave no name ID for the variation names.
func TestWriteNoFreeNameIDs(t *testing.T) {
	f := writeRead(t, debug.MakeVarFont())
	addCharacterVariant(f, 256, 32767-256+1)
	if _, err := f.Write(io.Discard); err == nil {
		t.Error("Write succeeded")
	}
}

// TestReadNoFreeNameIDs checks a file whose character variant feature
// refers to the whole font-specific range of name IDs, so that the
// variation names cannot be assigned IDs.  The read must succeed
// without duplicating variation names in the default table, and a
// read-write-read cycle must be stable.
func TestReadNoFreeNameIDs(t *testing.T) {
	f := writeRead(t, debug.MakeVarFont())
	addCharacterVariant(f, 256, 5)
	f.Names.Windows.GetOrCreate("en-US").Extra = map[name.ID]string{256: "One", 257: "Two", 258: "Three"}
	buf := &bytes.Buffer{}
	if _, err := f.Write(buf); err != nil {
		t.Fatal(err)
	}

	// numNamedParameters 5 and firstParamUiLabelNameId 256, followed by
	// an empty character list
	data := buf.Bytes()
	pattern := []byte{0, 5, 1, 0, 0, 0}
	if bytes.Count(data, pattern) != 1 {
		t.Fatal("character variant parameters not found")
	}
	pos := bytes.Index(data, pattern)
	data[pos], data[pos+1] = 0xFF, 0xFF

	f1 := readBack(t, data)
	variationNames := make(map[string]bool)
	for _, a := range f1.Fvar.Axes {
		variationNames[a.Name] = true
	}
	for _, inst := range f1.Fvar.Instances {
		variationNames[inst.Name] = true
		variationNames[inst.PostScriptName] = true
	}
	for id, s := range f1.Names.Windows["en-US"].Extra {
		if variationNames[s] {
			t.Errorf("Extra[%d] = %q is a variation name", id, s)
		}
	}

	f2 := writeRead(t, f1)
	if diff := cmp.Diff(f1.Names.Windows["en-US"].Extra, f2.Names.Windows["en-US"].Extra); diff != "" {
		t.Errorf("extra names differ (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(f1.Fvar, f2.Fvar); diff != "" {
		t.Errorf("fvar differs (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(f1.Gsub, f2.Gsub); diff != "" {
		t.Errorf("GSUB differs (-want +got):\n%s", diff)
	}
}

func TestExtraNamesInvalid(t *testing.T) {
	for _, extra := range []map[name.ID]string{
		{255: "x"},
		{0: "x"},
		{32768: "x"},
		{300: ""},
	} {
		f := debug.MakeSimpleFont()
		f.Names.Windows.GetOrCreate("en-US").Extra = extra
		if _, err := f.Write(io.Discard); err == nil {
			t.Errorf("%v: write succeeded", extra)
		}
	}

	// an fvar entry without a name string keeps its ID
	f := writeRead(t, debug.MakeVarFont())
	f.Fvar.Axes[0].Name = ""
	f.Names.Windows.GetOrCreate("en-US").Extra = map[name.ID]string{name.ID(f.Fvar.Axes[0].NameID): "x"}
	if _, err := f.Write(io.Discard); err == nil {
		t.Error("write succeeded with an ID kept by fvar")
	}
}
