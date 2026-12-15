// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt_test

import (
	"bytes"
	"testing"

	"github.com/google/go-cmp/cmp"
	"golang.org/x/image/font/gofont/goregular"

	"seehuhn.de/go/sfnt"
	"seehuhn.de/go/sfnt/fvar"
	"seehuhn.de/go/sfnt/internal/debug"
	"seehuhn.de/go/sfnt/name"
	"seehuhn.de/go/sfnt/parser"
)

func TestLocalizedInstance(t *testing.T) {
	f := debug.MakeVarFont()
	f.Fvar.Instances[0].NameID = 400
	zh := f.Names.Windows.GetOrCreate("zh-CN")
	zh.Family, zh.FullName = "示例", "示例 常规"
	zh.Extra = map[name.ID]string{400: "粗窄体", 401: "其他"}
	g, err := f.Instantiate(map[string]float64{"wght": 700, "wdth": 75})
	if err != nil {
		t.Fatal(err)
	}
	got := writeRead(t, g).Names.Windows["zh-CN"]
	if got == nil || got.TypographicSubfamily != "粗窄体" || got.FullName != "示例 粗窄体" {
		t.Fatalf("unexpected instance names: %v", got)
	}
	if diff := cmp.Diff(map[name.ID]string{401: "其他"}, got.Extra); diff != "" {
		t.Errorf("instance extra names (-want +got):\n%s", diff)
	}
}

func TestDefaultInstanceNames(t *testing.T) {
	f := writeRead(t, debug.MakeVarFont())
	f.Names.Windows["en-US"].TypographicSubfamily = "Regular"
	f.Names.Windows["zh-CN"] = &name.Table{Subfamily: "常规", TypographicSubfamily: "标准"}
	data := editTables(t, f, func(tables map[string][]byte) {
		// The default instance and STAT fallback refer to standard names.
		f.Fvar.Instances = []fvar.Instance{{Coordinates: []float64{400, 100}, NameID: 2, PostScriptNameID: 6}}
		f.Stat.ElidedFallbackNameID = 17
		tables["fvar"] = f.Fvar.Encode()
		tables["STAT"] = f.Stat.Encode()
	})
	g := writeRead(t, readBack(t, data))
	inst := g.Fvar.Instances[0]
	if inst.PostScriptName != f.FontName {
		t.Errorf("instance PostScript name = %q, want %q", inst.PostScriptName, f.FontName)
	}
	zh := g.Names.Windows["zh-CN"]
	if zh == nil || zh.Get(name.ID(inst.NameID)) != "常规" || zh.Get(name.ID(g.Stat.ElidedFallbackNameID)) != "标准" {
		t.Errorf("lost translated subfamily references: %v", zh)
	}
}

// Both axes are called Weight in English, but their translations differ.
func TestLocalizedVariationNames(t *testing.T) {
	f := debug.MakeVarFont()
	f.Fvar.Axes[0].NameID = 400
	f.Stat.DesignAxes[0].NameID = 401
	f.Names.Windows.GetOrCreate("de-DE").Extra = map[name.ID]string{
		400: "Gewicht", 401: "Strichstärke",
	}
	g := writeRead(t, f)
	de := g.Names.Windows["de-DE"]
	if de == nil {
		t.Fatal("lost German names")
	}
	if got := de.Get(name.ID(g.Fvar.Axes[0].NameID)); got != "Gewicht" {
		t.Errorf("fvar axis: got %q, want Gewicht", got)
	}
	if got := de.Get(name.ID(g.Stat.DesignAxes[0].NameID)); got != "Strichstärke" {
		t.Errorf("STAT axis: got %q, want Strichstärke", got)
	}
}

// TestCanonicalizeVariationNamesPreservedIDCollision reconstructs a
// malformed font where the "fvar" axis at index 0 stores name ID 256 but
// the "name" table has no entry for that ID (so the resolved Name is
// empty).  Before the fix, the allocator handed out IDs from 256 upward
// without checking preserved numeric IDs, so the axis "Width" collided
// with the preserved ID 256; on the next read the empty entry's Name
// flipped to "Width", breaking the read-write-read invariant.
func TestCanonicalizeVariationNamesPreservedIDCollision(t *testing.T) {
	f, err := sfnt.Read(bytes.NewReader(goregular.TTF), parser.NewBudget(int64(len(goregular.TTF))))
	if err != nil {
		t.Fatal(err)
	}

	f.Fvar = &fvar.Table{
		Axes: []fvar.Axis{
			// axis0: NameID 256 with no corresponding "name" table entry,
			// as decoded from a malformed font; the resolved Name is empty.
			{Tag: "wght", Min: 100, Default: 400, Max: 900, NameID: 256, Name: ""},
			// axis1: a resolved name that must not be allocated ID 256.
			{Tag: "wdth", Min: 75, Default: 100, Max: 125, Name: "Width"},
		},
	}

	buf1 := &bytes.Buffer{}
	if _, err := f.Write(buf1); err != nil {
		t.Fatal(err)
	}
	b1 := buf1.Bytes()

	f2, err := sfnt.Read(bytes.NewReader(b1), parser.NewBudget(int64(len(b1))))
	if err != nil {
		t.Fatal(err)
	}

	if f2.Fvar.Axes[0].NameID != 256 || f2.Fvar.Axes[0].Name != "" {
		t.Errorf("axis0 = %+v, want NameID 256 with empty Name preserved", f2.Fvar.Axes[0])
	}
	if f2.Fvar.Axes[1].Name != "Width" {
		t.Errorf("axis1 name = %q, want %q", f2.Fvar.Axes[1].Name, "Width")
	}
	if f2.Fvar.Axes[1].NameID == 256 {
		t.Error("axis1 was allocated NameID 256, colliding with the preserved axis0 entry")
	}

	// a full read-write-read cycle on the malformed font must be a fixpoint
	buf2 := &bytes.Buffer{}
	if _, err := f2.Write(buf2); err != nil {
		t.Fatal(err)
	}
	b2 := buf2.Bytes()
	if !bytes.Equal(b1, b2) {
		t.Errorf("second write not byte-identical: %d vs %d bytes", len(b1), len(b2))
	}

	f3, err := sfnt.Read(bytes.NewReader(b2), parser.NewBudget(int64(len(b2))))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(f2.Fvar, f3.Fvar); diff != "" {
		t.Errorf("fvar not stable (-f2 +f3):\n%s", diff)
	}
}
