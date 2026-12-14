// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"bytes"
	"io"
	"math"
	"strings"
	"testing"

	"seehuhn.de/go/geom/matrix"
	"seehuhn.de/go/postscript/funit"
	"seehuhn.de/go/sfnt/glyph"

	"github.com/google/go-cmp/cmp"
	"golang.org/x/image/font/gofont/goregular"
	"seehuhn.de/go/postscript/type1"
	"seehuhn.de/go/sfnt/cff"
	"seehuhn.de/go/sfnt/glyf"
	"seehuhn.de/go/sfnt/os2"
	"seehuhn.de/go/sfnt/parser"
	"seehuhn.de/go/sfnt/stat"
)

func TestCheckNameID6(t *testing.T) {
	valid := []string{
		"", "Foo-Regular", "ABCDEF+Foo", "Foo.Bar", "a_b",
		strings.Repeat("x", maxNameID6Len),
	}
	for _, s := range valid {
		if err := checkNameID6(s); err != nil {
			t.Errorf("checkNameID6(%q) = %v, want nil", s, err)
		}
	}

	invalid := []string{
		// the ten delimiters and white space
		"Foo Bar", "Foo(Bar)", "Foo/Bar", "Foo%Bar", "Foo[Bar]", "Foo{Bar}",
		"Foo<Bar>", "Foo\x00Bar", "Foo\nBar",
		// outside the printable ASCII subset
		"Grüße", "宋体", "Foo\x01Bar", "Foo\x7fBar",
		// longer than the entry may be
		strings.Repeat("x", maxNameID6Len+1),
	}
	for _, s := range invalid {
		if err := checkNameID6(s); err == nil {
			t.Errorf("checkNameID6(%q) = nil, want error", s)
		}
	}
}

// The "name" table cannot hold a name outside its ASCII subset, so such a name
// is dropped rather than reduced to the characters which fit: a name missing
// its non-ASCII characters would stand for a different font.
func TestRepairNameID6(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"", ""},
		{"Foo-Regular", "Foo-Regular"},
		{"ABCDEF+Foo", "ABCDEF+Foo"},
		{"Foo Bar (draft)", "FooBardraft"},
		{"Foo\x00\x01Bar", "FooBar"},

		// dropped, not cut down to the ASCII characters
		{"Grüße", ""},
		{"宋体", ""},
		{"Grüße-Regular", ""},

		// over the limit even after filtering: dropped, not truncated
		{strings.Repeat("x", maxNameID6Len), strings.Repeat("x", maxNameID6Len)},
		{strings.Repeat("x", maxNameID6Len+1), ""},
		// filtering brings it back under the limit
		{strings.Repeat("x", maxNameID6Len) + " ", strings.Repeat("x", maxNameID6Len)},
	} {
		got := repairNameID6(tc.in)
		if got != tc.want {
			t.Errorf("repairNameID6(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if err := checkNameID6(got); err != nil {
			t.Errorf("repairNameID6(%q) = %q, which is not writable: %v", tc.in, got, err)
		}
	}
}

// The variations PostScript name prefix allows only ASCII letters and digits.
// The separators a font name conventionally uses carry no meaning in a prefix
// and are removed, whereas a prefix needing more than ASCII is dropped.
func TestVariationsName(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"", ""},
		{"QuireVar", "QuireVar"},
		{"QuireVar-", "QuireVar"},
		{"Quire.Var_2", "QuireVar2"},
		{"Quire Var", "QuireVar"},

		// not expressible in the entry's character set at all
		{"Grüße", ""},
		{"宋体", ""},
		{"Quire\xffVar", ""},
	} {
		got := repairVariationsName(tc.in)
		if got != tc.want {
			t.Errorf("repairVariationsName(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if err := checkVariationsName(got); err != nil {
			t.Errorf("repairVariationsName(%q) = %q, which is not writable: %v",
				tc.in, got, err)
		}
	}

	for _, s := range []string{"QuireVar-", "Quire Var", "Grüße", "a_b"} {
		if err := checkVariationsName(s); err == nil {
			t.Errorf("checkVariationsName(%q) = nil, want error", s)
		}
	}
}

// The limit on a font name depends on which place has to carry it: a CFF Name
// INDEX takes any PostScript font name, whereas the "name" table is narrower.
func TestMaxFontNameLen(t *testing.T) {
	glyfFont := &Font{Outlines: &glyf.Outlines{}}
	if got, want := glyfFont.MaxFontNameLen(), maxNameID6Len; got != want {
		t.Errorf("glyf: MaxFontNameLen() = %d, want %d", got, want)
	}
	cffFont := &Font{Outlines: &cff.Outlines{}}
	if got, want := cffFont.MaxFontNameLen(), type1.MaxFontNameLen; got != want {
		t.Errorf("cff: MaxFontNameLen() = %d, want %d", got, want)
	}
	cff2Font := &Font{Outlines: &cff.OutlinesCFF2{}}
	if got, want := cff2Font.MaxFontNameLen(), maxNameID6Len; got != want {
		t.Errorf("cff2: MaxFontNameLen() = %d, want %d", got, want)
	}
}

// A name a font cannot carry is rejected on write rather than quietly left
// out, and the same name is accepted where a CFF Name INDEX can hold it.
func TestCheckFontName(t *testing.T) {
	const unicodeName = "宋体-Regular"

	glyfFont := &Font{Outlines: &glyf.Outlines{}}
	if err := glyfFont.CheckFontName(unicodeName); err == nil {
		t.Error("glyf: a name the font cannot carry was accepted")
	}
	if err := glyfFont.CheckFontName(strings.Repeat("x", maxNameID6Len+1)); err == nil {
		t.Error("glyf: an over-long name was accepted")
	}

	cffFont := &Font{Outlines: &cff.Outlines{}}
	if err := cffFont.CheckFontName(unicodeName); err != nil {
		t.Errorf("cff: %v", err)
	}

	// the empty string means "no name" and is allowed everywhere
	for _, f := range []*Font{glyfFont, cffFont} {
		if err := f.CheckFontName(""); err != nil {
			t.Errorf("the empty name was rejected: %v", err)
		}
	}
}

// Reading a font, writing it and reading it again must give the same name.  A
// "name" table holds entry 6 in a restricted ASCII form, so a font with
// TrueType outlines cannot be given a name outside that at all.
func TestPostScriptNameSurvivesWriteRead(t *testing.T) {
	for _, name := range []string{"Foo-Regular", "ABCDEF+Foo-Regular"} {
		f := ttfFixture(t)
		f.FontName = name

		var buf bytes.Buffer
		if _, err := f.WriteTrueTypePDF(&buf); err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		data := buf.Bytes()
		g, err := Read(bytes.NewReader(data), parser.NewBudget(int64(len(data))))
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if got := g.FontName; got != name {
			t.Errorf("wrote %q, read back %q", name, got)
		}
	}

	// A TrueType font has nowhere to put a name the "name" table cannot hold,
	// so writing one fails rather than silently losing it.
	for _, name := range []string{"Grüße-Regular", "宋体-Regular"} {
		f := ttfFixture(t)
		f.FontName = name

		var buf bytes.Buffer
		if _, err := f.WriteTrueTypePDF(&buf); err == nil {
			t.Errorf("%q: a name the font cannot carry was written", name)
		}
	}
}

// The style names a font file carries are stored, not derived, so they survive
// a write-read cycle even where they disagree with the style flags.
func TestStyleNamesSurviveWriteRead(t *testing.T) {
	f := ttfFixture(t)
	f.Names.Windows.GetOrCreate("en-US").Subfamily = "Book"
	f.Names.Windows.GetOrCreate("en-US").FullName = "Go Regular Book"

	g := writeReadTTF(t, f)

	if got := g.Names.Choose().Subfamily; got != "Book" {
		t.Errorf("subfamily = %q, want %q", got, "Book")
	}
	if got := g.Names.Choose().FullName; got != "Go Regular Book" {
		t.Errorf("full name = %q, want %q", got, "Go Regular Book")
	}
}

// Nothing derives a style name, so a font which names no style writes no
// "name" table entry for one.
func TestStyleNamesOmitted(t *testing.T) {
	f := ttfFixture(t)
	for _, names := range f.Names.All() {
		names.Subfamily, names.FullName = "", ""
	}

	g := writeReadTTF(t, f)

	if got := g.Names.Choose().Subfamily; got != "" {
		t.Errorf("subfamily = %q, want %q", got, "")
	}
	if got := g.Names.Choose().FullName; got != "" {
		t.Errorf("full name = %q, want %q", got, "")
	}
}

// The typographic and WWS names, the WWS flag and the optical size range
// survive a write-read cycle.
func TestNamesAndOpticalSizeSurviveWriteRead(t *testing.T) {
	// a caption face differs from Regular in more than weight, width and
	// slope, so it has WWS names and the WWS flag is clear
	caption := ttfFixture(t)
	caption.Names.Windows.GetOrCreate("en-US").TypographicFamily = "Go Text"
	caption.Names.Windows.GetOrCreate("en-US").TypographicSubfamily = "Caption Bold"
	caption.Names.Windows.GetOrCreate("en-US").WWSFamily = "Go Text Caption"
	caption.Names.Windows.GetOrCreate("en-US").WWSSubfamily = "Bold"
	caption.OpticalSize = os2.OpticalSize{Lower: 120, Upper: 200}

	// a bold face differs from Regular only in weight
	bold := ttfFixture(t)
	bold.Names.Windows.GetOrCreate("en-US").TypographicFamily = "Go Text"
	bold.Names.Windows.GetOrCreate("en-US").TypographicSubfamily = "Bold"
	bold.IsWWS = true

	// the zero value is a shorthand for os2.AllSizes
	plain := ttfFixture(t)
	plain.OpticalSize = os2.OpticalSize{}

	for _, f := range []*Font{caption, bold, plain} {
		g := writeReadTTF(t, f)
		fNames := f.Names.Choose()
		want := []string{fNames.TypographicFamily, fNames.TypographicSubfamily, fNames.WWSFamily, fNames.WWSSubfamily}
		gNames := g.Names.Choose()
		got := []string{gNames.TypographicFamily, gNames.TypographicSubfamily, gNames.WWSFamily, gNames.WWSSubfamily}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("names changed (-want +got):\n%s", diff)
		}
		if g.IsWWS != f.IsWWS {
			t.Errorf("IsWWS = %t, want %t", g.IsWWS, f.IsWWS)
		}
		wantSize := f.OpticalSize
		if wantSize == (os2.OpticalSize{}) {
			wantSize = os2.AllSizes
		}
		if diff := cmp.Diff(wantSize, g.OpticalSize); diff != "" {
			t.Errorf("optical size changed (-want +got):\n%s", diff)
		}
	}
}

// A font with the WWS flag has no separate WWS names.
func TestWriteWWSNamesWithFlag(t *testing.T) {
	for _, names := range [][2]string{{"Go Text Caption", ""}, {"", "Bold"}, {"Go Text Caption", "Bold"}} {
		f := ttfFixture(t)
		f.IsWWS = true
		f.Names.Windows.GetOrCreate("en-US").WWSFamily, f.Names.Windows.GetOrCreate("en-US").WWSSubfamily = names[0], names[1]
		if _, err := f.Write(io.Discard); err == nil {
			t.Errorf("WWS names %q accepted with the WWS flag", names)
		}
	}
}

func TestWriteInvalidOpticalSize(t *testing.T) {
	for _, o := range []os2.OpticalSize{{Lower: 100, Upper: 100}, {Lower: 200, Upper: 100}, {Lower: 0, Upper: 1}} {
		f := ttfFixture(t)
		f.OpticalSize = o
		if _, err := f.Write(io.Discard); err == nil {
			t.Errorf("optical size %v accepted", o)
		}
	}
}

// A static font keeps its STAT table.
func TestStaticStatSurvivesWriteRead(t *testing.T) {
	f := ttfFixture(t)
	f.Stat = &stat.Table{
		DesignAxes: []stat.DesignAxis{
			{Tag: "opsz", Name: "Optical Size"},
			{Tag: "wght", Ordering: 1, Name: "Weight"},
		},
		AxisValues: []stat.AxisValue{
			&stat.Format1{AxisIndex: 0, Value: 8, Name: "Caption"},
			&stat.Format1{AxisIndex: 1, Value: 700, Name: "Bold"},
		},
		ElidedFallbackName: "Regular",
	}

	g := writeReadTTF(t, f)

	if g.Stat == nil {
		t.Fatal("STAT lost")
	}
	if len(g.Stat.DesignAxes) != 2 || g.Stat.DesignAxes[0].Name != "Optical Size" ||
		len(g.Stat.AxisValues) != 2 || g.Stat.ElidedFallbackName != "Regular" {
		t.Fatalf("STAT names not resolved: %v", g.Stat)
	}
	if v, ok := g.Stat.AxisValues[0].(*stat.Format1); !ok || v.Name != "Caption" {
		t.Errorf("STAT axis value changed: %v", g.Stat.AxisValues[0])
	}

	h := writeReadTTF(t, g)
	if diff := cmp.Diff(g.Stat, h.Stat); diff != "" {
		t.Errorf("second round trip changed STAT (-want +got):\n%s", diff)
	}
}

// A STAT table without an elided fallback name refers to name ID 0, the
// copyright notice, which is not a style name.
func TestStatNoElidedFallbackName(t *testing.T) {
	f := ttfFixture(t)
	f.Names.Windows.GetOrCreate("en-US").Copyright = "Copyright notice"
	f.Stat = &stat.Table{
		DesignAxes: []stat.DesignAxis{{Tag: "wght", Name: "Weight"}},
		AxisValues: []stat.AxisValue{
			&stat.Format1{AxisIndex: 0, Value: 400, Name: "Regular"},
		},
	}

	g := writeReadTTF(t, f)

	if g.Stat == nil {
		t.Fatal("STAT lost")
	}
	if got := g.Stat.ElidedFallbackName; got != "" {
		t.Errorf("elided fallback name = %q, want none", got)
	}
}

// Writing a font without a PostScript name, or without a usable font
// matrix, fails.
func TestWriteRequiredFields(t *testing.T) {
	for _, c := range []struct {
		name   string
		modify func(f *Font)
	}{
		{"no name", func(f *Font) { f.FontName = "" }},
		{"singular matrix", func(f *Font) { f.FontMatrix = matrix.Matrix{1, 1, 1, 1, 0, 0} }},
		// invertible, but the advance width scale overflows
		{"advance scale overflows", func(f *Font) { f.FontMatrix = matrix.Matrix{1, 1e305, 1, 2e-6, 0, 0} }},
	} {
		t.Run(c.name, func(t *testing.T) {
			fixtures := map[string]*Font{
				"glyf": ttfFixture(t),
				"CFF":  cffFixture(),
			}
			for kind, f := range fixtures {
				c.modify(f)
				if _, err := f.Write(io.Discard); err == nil {
					t.Errorf("%s: invalid font accepted", kind)
				}
			}
		})
	}
}

// On write, the zero font matrix stands for the matrix which scales by
// 1/UnitsPerEm.
func TestWriteZeroFontMatrix(t *testing.T) {
	fixtures := map[string]*Font{
		"glyf": ttfFixture(t),
		"CFF":  cffFixture(),
	}
	for kind, f := range fixtures {
		t.Run(kind, func(t *testing.T) {
			q := 1 / float64(f.UnitsPerEm)
			f.FontMatrix = matrix.Scale(q, q)
			want := &bytes.Buffer{}
			if _, err := f.Write(want); err != nil {
				t.Fatal(err)
			}
			wantPDF := &bytes.Buffer{}
			if err := writePDF(f, wantPDF); err != nil {
				t.Fatal(err)
			}

			f.FontMatrix = matrix.Zero
			got := &bytes.Buffer{}
			if _, err := f.Write(got); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.Bytes(), want.Bytes()) {
				t.Error("zero matrix written differently from 1/UnitsPerEm")
			}
			gotPDF := &bytes.Buffer{}
			if err := writePDF(f, gotPDF); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(gotPDF.Bytes(), wantPDF.Bytes()) {
				t.Error("PDF: zero matrix written differently from 1/UnitsPerEm")
			}
		})
	}
}

// writePDF writes f in the form used for embedding in PDF files.
func writePDF(f *Font, w io.Writer) error {
	if f.IsGlyf() {
		_, err := f.WriteTrueTypePDF(w)
		return err
	}
	return f.WriteOpenTypeCFFPDF(w)
}

// A font file with glyf outlines has no font matrix: the outlines are in
// units of 1/UnitsPerEm.  Writing such a font with any other font matrix
// fails.
func TestWriteRejectsGlyfFontMatrix(t *testing.T) {
	f := ttfFixture(t)
	if _, err := f.Write(io.Discard); err != nil {
		t.Fatal(err)
	}

	q := 1 / float64(f.UnitsPerEm)
	for _, m := range []matrix.Matrix{
		matrix.Scale(q/2, q/2),
		matrix.Scale(q, 2*q),
		{q, 0, 0, q, 1, 0},
		matrix.Identity,
	} {
		f.FontMatrix = m
		if _, err := f.Write(io.Discard); err == nil {
			t.Errorf("font matrix %v accepted", m)
		}
		if _, err := f.WriteTrueTypePDF(io.Discard); err == nil {
			t.Errorf("PDF: font matrix %v accepted", m)
		}
	}
}

// writeReadTTF writes f as a TrueType font and reads the result back.
func writeReadTTF(t *testing.T, f *Font) *Font {
	t.Helper()

	var buf bytes.Buffer
	if _, err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	g, err := Read(bytes.NewReader(data), parser.NewBudget(int64(len(data))))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// ttfFixture returns a TrueType font to write out and read back.
func ttfFixture(t *testing.T) *Font {
	t.Helper()

	f, err := Read(bytes.NewReader(goregular.TTF), parser.NewBudget(int64(len(goregular.TTF))))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestGlyphVerticalPDF(t *testing.T) {
	f := &Font{
		UnitsPerEm: 2048,
		Ascent:     1900,
		Descent:    -500,
		Outlines:   &glyf.Outlines{Glyphs: glyf.Glyphs{nil, nil}},
	}

	// without vertical metrics: origin at the ascender, advance from
	// ascender to descender
	for gid := range glyph.ID(2) {
		advance, originY := f.GlyphVerticalPDF(gid)
		if want := 2400 * 1000 / 2048.0; advance != want {
			t.Errorf("fallback advance = %g, want %g", advance, want)
		}
		if want := 1900 * 1000 / 2048.0; originY != want {
			t.Errorf("fallback originY = %g, want %g", originY, want)
		}
	}

	f.Vertical = &VerticalMetrics{
		Heights: []funit.Uint16{2048, 1024},
		OriginY: []funit.Int16{1800, -512},
	}
	cases := []struct {
		gid             glyph.ID
		advance, origin float64
	}{
		{0, 1000, 1800 * 1000 / 2048.0},
		{1, 500, -250},
	}
	for _, c := range cases {
		advance, originY := f.GlyphVerticalPDF(c.gid)
		if advance != c.advance || originY != c.origin {
			t.Errorf("glyph %d: got (%g, %g), want (%g, %g)",
				c.gid, advance, originY, c.advance, c.origin)
		}
	}
}

// TestGlyphVerticalPDFExtremeFallback checks that the fallback advance does
// not overflow for extreme ascender and descender values.
func TestGlyphVerticalPDFExtremeFallback(t *testing.T) {
	f := &Font{
		UnitsPerEm: 1000,
		Ascent:     math.MaxInt16,
		Descent:    math.MinInt16,
		Outlines:   &glyf.Outlines{Glyphs: glyf.Glyphs{nil}},
	}
	advance, _ := f.GlyphVerticalPDF(0)
	if want := float64(math.MaxInt16) - math.MinInt16; advance != want {
		t.Errorf("advance = %g, want %g", advance, want)
	}
}

func TestGlyphTop(t *testing.T) {
	f := cffFixture()
	if got := f.glyphTop(0); got != 700 {
		t.Errorf("top of glyph 0 = %d, want 700", got)
	}
	if got := f.glyphTop(3); got != 0 {
		t.Errorf("top of blank glyph = %d, want 0", got)
	}

	// a malformed font matrix gives tops beyond the int16 range
	for _, c := range []struct {
		m    matrix.Matrix
		want int
	}{
		{matrix.Matrix{1e10, 0, 0, 1e10, 0, 0}, topLimit},
		{matrix.Matrix{1, 0, 0, 1, 0, -1e10}, -topLimit},
		{matrix.Matrix{1, 0, 0, math.NaN(), 0, 0}, topLimit},
	} {
		f := cffFontWithMatrix(c.m)
		if got := f.glyphTop(0); got != c.want {
			t.Errorf("matrix %v: top = %d, want %d", c.m, got, c.want)
		}
	}
}
