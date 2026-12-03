// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"math"
	"strings"
	"time"

	"seehuhn.de/go/geom/matrix"
	"seehuhn.de/go/geom/path"
	"seehuhn.de/go/geom/rect"
	"seehuhn.de/go/postscript/funit"
	"seehuhn.de/go/postscript/type1"

	"seehuhn.de/go/sfnt/avar"
	"seehuhn.de/go/sfnt/cff"
	"seehuhn.de/go/sfnt/cmap"
	"seehuhn.de/go/sfnt/cvar"
	"seehuhn.de/go/sfnt/fvar"
	"seehuhn.de/go/sfnt/glyf"
	"seehuhn.de/go/sfnt/glyph"
	"seehuhn.de/go/sfnt/gvar"
	"seehuhn.de/go/sfnt/head"
	"seehuhn.de/go/sfnt/hvar"
	"seehuhn.de/go/sfnt/internal/clamp"
	"seehuhn.de/go/sfnt/mvar"
	"seehuhn.de/go/sfnt/name"
	"seehuhn.de/go/sfnt/opentype/gdef"
	"seehuhn.de/go/sfnt/opentype/gtab"
	"seehuhn.de/go/sfnt/opentype/mathtable"
	"seehuhn.de/go/sfnt/os2"
	"seehuhn.de/go/sfnt/stat"
)

// TODO(voss): read https://github.com/googlefonts/gf-docs/tree/main/VerticalMetrics

// The range of units per em a font file can store.
const (
	MinUnitsPerEm = 16
	MaxUnitsPerEm = 16384
)

// validUnitsPerEm reports whether x units per em can be written to a font
// file.  The value is rounded first, since that is what the writer stores.
func validUnitsPerEm(x float64) bool {
	r := math.Round(x)
	return r >= MinUnitsPerEm && r <= MaxUnitsPerEm
}

// hmtxAdvance returns the value the "hmtx" table stores for an advance width
// of w text space units, in a font with upm units per em.  The second result
// is false if the rounded value does not fit the table's unsigned 16-bit
// field.
func hmtxAdvance(w, upm float64) (funit.Uint16, bool) {
	h := math.Round(w * upm)
	if !(h >= 0 && h <= math.MaxUint16) { // the negated test also rejects NaN
		return 0, false
	}
	return funit.Uint16(h), true
}

// advanceFromHmtx converts the "hmtx" advance width h of a CFF or CFF2 glyph
// to the glyph design units the outlines hold.  The glyph's design units map
// to text space units by the factor q (see [cff.Outlines.GlyphAdvanceScale]),
// and upm is the units per em of the font.
//
// The result is a width the CFF writer stores unchanged and turns back into
// h, so that a font read from a file survives a write/read cycle.  Where the
// font matrix leaves no such width, the width is dropped and 0 is returned.
func advanceFromHmtx(h funit.Uint16, q, upm float64) float64 {
	w := cff.RoundWidth(float64(h) / (q * upm))
	if !cff.ValidWidth(w) {
		return 0
	}
	// w*q is the text space width, computed as [Font.WidthsPDF] does
	if back, ok := hmtxAdvance(w*q, upm); !ok || back != h {
		return 0
	}
	return w
}

// Outlines represents the glyph data of a TrueType or OpenType font.
// This must be one of [*glyf.Outlines] or [*cff.Outlines].
type Outlines interface {
	// NumGlyphs returns the number of glyphs in the font.
	NumGlyphs() int

	// GlyphMatrix returns the effective font matrix for the given glyph.
	// For CID-keyed CFF fonts this composes the per-FD font matrix with the
	// top-level matrix; otherwise the top-level matrix is returned unchanged.
	GlyphMatrix(top matrix.Matrix, gid glyph.ID) matrix.Matrix

	// GlyphBBox returns a bounding box which contains the glyph with the
	// given ID, after the matrix m has been applied to the glyph outline.
	// The matrix must already account for any per-glyph matrix, see
	// GlyphMatrix.  The box need not be tight: for TrueType outlines it is
	// the box the font records in the glyph header.  For a glyph which draws
	// nothing, the zero rectangle is returned.
	GlyphBBox(m matrix.Matrix, gid glyph.ID) (bbox rect.Rect)

	// GlyphBBoxPDF returns a bounding box which contains the glyph with the
	// given ID, in PDF glyph space units.  The same caveats as for GlyphBBox
	// apply.
	GlyphBBoxPDF(m matrix.Matrix, gid glyph.ID) (bbox rect.Rect)

	// Path returns the glyph outline as a path, in font design units.
	Path(gid glyph.ID) path.Path
}

// Font contains information about a TrueType or OpenType font.
//
// [Font.Write] requires FontName, UnitsPerEm, Outlines with at least one
// glyph, and a FontMatrix which is zero or follows the rules given for the
// field; all other fields are optional, and zero values stand for absent
// information or, where documented, for values derived on writing.
type Font struct {
	// FontName is the PostScript name of the font.  [Font.Write] requires a
	// name, whereas [Font.WriteTrueTypePDF] and [Font.WriteOpenTypeCFFPDF]
	// accept the empty string, which stands for an unnamed font.  Fonts read
	// from a file always have a name: where the file gives none, one is
	// derived from the other names of the font where possible.
	//
	// The rules for the name depend on the kind of glyph outlines the font
	// uses:
	//
	//   - For a font with CFF outlines, the name may be at most 127 bytes of
	//     UTF-8, and may hold neither white space, nor a character which
	//     cannot be shown, nor any of "%", "(", ")", "<", ">", "[", "]",
	//     "{", "}" and "/".
	//   - For a font with glyf or CFF2 outlines, the name may be at most 63
	//     characters, taken from the ASCII codes 33 to 126 with the same ten
	//     characters left out.
	//
	// [Font.CheckFontName] reports whether a name obeys these rules, and
	// [Font.MaxFontNameLen] gives the length limit.
	//
	// A font with CFF outlines can carry a name the "name" table cannot hold,
	// since its Name INDEX records the name instead; such a font is written
	// without a PostScript name entry in the "name" table.
	FontName string

	// FamilyName (optional) is the name of the family the font belongs to,
	// for example "MyFont 72".
	FamilyName string

	// Subfamily (optional) is the style name of the font within its family,
	// for example "Bold Italic".
	Subfamily string

	// FullName (optional) is the human-readable name of the font,
	// for example "MyFont 72 Smallcaps Book".
	FullName string

	// TypographicFamily (optional) is the family name used to group fonts
	// into families which are not limited to four styles, for example
	// "MyFont".  The empty string means the font has no such name.
	TypographicFamily string

	// TypographicSubfamily (optional) is the style name within the
	// typographic family, for example "Caption Bold".  The empty string means
	// the font has no such name.
	TypographicSubfamily string

	// WWSFamily (optional) is the family name for a font family which
	// differs only in weight, width and slope.  The empty string means the
	// font has no such name.  If IsWWS is set, this must be empty.
	WWSFamily string

	// WWSSubfamily (optional) is the style name within the WWS family, for
	// example "Bold Italic".  The empty string means the font has no such
	// name.  If IsWWS is set, this must be empty.
	WWSSubfamily string

	Width  os2.Width
	Weight os2.Weight

	// OpticalSize is the range of point sizes the font is designed for.  The
	// range [os2.AllSizes] means that the font is not designed for a specific
	// range of sizes.  [Read] always returns a valid range.  For Write, the
	// zero value is a shorthand for os2.AllSizes, and any other value must
	// be valid in the sense of [os2.OpticalSize.Valid].
	OpticalSize os2.OpticalSize

	IsRegular bool // glyphs are in the standard weight/style for the font
	IsBold    bool // glyphs are emboldened
	// IsItalic indicates that the font contains italic or oblique glyphs.
	// Read sets it for every font which is marked italic or oblique, or
	// which has a non-zero ItalicAngle.
	IsItalic bool

	// IsOblique indicates that the font is an oblique style, as opposed to a
	// classic italic design, for processes which make this distinction.
	// Oblique fonts normally also have IsItalic set; Read sets IsItalic for
	// every oblique font.
	IsOblique bool

	// IsWWS indicates that the family and subfamily names follow the
	// weight/width/slope model, so that they also serve as the WWS names.
	IsWWS bool

	// IsSerif and IsScript describe the glyph shapes: serifs, and cursive
	// handwriting.  They determine the OS/2 family class only if FamilyClass
	// is zero.
	IsSerif  bool
	IsScript bool

	// FamilyClass is the OS/2 sFamilyClass value: the class in the high byte
	// and the subclass in the low byte.  If it is zero, the value written
	// is derived from IsSerif and IsScript.  Read sets IsSerif and IsScript
	// from the class, so that for fonts read from a file all three agree.
	FamilyClass int16

	// Panose is the OS/2 PANOSE classification.
	Panose [10]byte

	// Vendor is the OS/2 vendor identifier: at most four printable ASCII
	// characters, written padded with spaces.  Trailing spaces are removed
	// on read, and an identifier containing other characters reads as empty.
	Vendor string

	// PermNoSubsetting indicates that the font must not be subsetted before
	// embedding, and PermOnlyBitmap that only bitmaps in the font may be
	// embedded.
	PermNoSubsetting bool
	PermOnlyBitmap   bool

	// DefaultChar and BreakChar are the Unicode code points of the OS/2
	// usDefaultChar and usBreakChar fields: the character used for
	// characters missing from the font, and the word break character.
	// The value 0 means that the font gives none.
	DefaultChar uint16
	BreakChar   uint16

	// CodePageRange records which code pages the font declares coverage for,
	// as reported by the OS/2 table.  These bits are an advisory hint set by
	// the font's author and are not guaranteed to match the actual cmap
	// coverage.
	CodePageRange os2.CodePageRange

	// UnicodeRange records which Unicode blocks the font declares coverage
	// for, as reported by the OS/2 table.  These bits are an advisory hint
	// set by the font's author and are not guaranteed to match the actual
	// cmap coverage.
	UnicodeRange os2.UnicodeRange

	// Version is the font revision.  [head.VersionFromString] parses
	// a version string.
	Version          head.Version
	CreationTime     time.Time
	ModificationTime time.Time
	Description      string
	SampleText       string

	// ExtraNames (optional) holds the font-specific strings of the "name"
	// table, keyed by name ID.  The keys lie in the range 256 to 32767.  The
	// strings are the targets of name IDs stored elsewhere in the font, for
	// example the UI labels of stylistic sets and character variants in the
	// GSUB and GPOS feature parameters.  Strings which belong to the "fvar"
	// and "STAT" tables are held in the Name fields of those tables and are
	// not listed here, except where the font also refers to the same ID from
	// a feature parameter.
	//
	// The values must be non-empty, and no key may be the NameID of an
	// "fvar" or "STAT" entry whose Name is empty.  The keys keep their
	// meaning when the font is written, while the names of the "fvar" and
	// "STAT" tables may be given new IDs.
	ExtraNames map[name.ID]string

	Copyright  string
	Trademark  string
	License    string
	LicenseURL string
	PermUse    os2.Permissions

	// UnitsPerEm is the number of font design units per em square.  Values
	// from [MinUnitsPerEm] to [MaxUnitsPerEm] can be written to a font file.
	UnitsPerEm uint16

	// Typographic metrics from the OS/2 table, in font design units.
	// LineGap = Leading - Ascent + Descent.
	Ascent  funit.Int16
	Descent funit.Int16 // negative
	LineGap funit.Int16

	// Metrics from the hhea table.  Fonts constructed in memory may leave
	// all three values zero, in which case the typographic metrics are
	// written in their place.
	HheaAscent  funit.Int16
	HheaDescent funit.Int16 // negative
	HheaLineGap funit.Int16

	// Windows clipping metrics from the OS/2 table.  Fonts constructed in
	// memory may leave both values zero, in which case the values are
	// derived from the font bounding box when writing.
	WinAscent  funit.Uint16
	WinDescent funit.Uint16 // positive

	// CapHeight and XHeight are the heights stored in the OS/2 table, in
	// font design units.  The value 0 means that the font gives none; see
	// [Font.CapHeightOrMeasured] and [Font.XHeightOrMeasured].
	CapHeight funit.Int16
	XHeight   funit.Int16

	UnderlinePosition  funit.Float64 // negative
	UnderlineThickness funit.Float64

	// StrikeoutSize and StrikeoutPosition give the thickness of the strikeout
	// stroke and the position of its upper edge above the baseline, in font
	// design units.  They are stored in the OS/2 table.
	StrikeoutSize     funit.Int16
	StrikeoutPosition funit.Int16

	// Subscript and Superscript are the recommended size and offset of
	// subscripts and superscripts, stored in the OS/2 table.
	Subscript   ScriptMetrics
	Superscript ScriptMetrics

	// CaretSlopeRise and CaretSlopeRun give the slope of the text cursor
	// for horizontal text, as stored in the hhea table.  A vertical caret has
	// rise 1 and run 0.  For Write, the slope (0, 0) means that the slope is
	// derived from ItalicAngle.  Read never gives the slope (0, 0).
	CaretSlopeRise int16
	CaretSlopeRun  int16

	// CaretOffset is the amount, in font design units, by which a slanted
	// highlight on a glyph is shifted to produce the best appearance.
	CaretOffset funit.Int16

	// FontMatrix maps glyph design units, as used by the outline
	// data, to text space units.
	//
	// The rules for the matrix depend on the kind of glyph outlines the font
	// uses:
	//
	//   - For a font with glyf outlines, the matrix must be the one which
	//     scales by 1/UnitsPerEm in both directions,
	//     matrix.Scale(1/float64(UnitsPerEm), 1/float64(UnitsPerEm)).  The
	//     outlines are in UnitsPerEm units, and a font file has no place for
	//     any other matrix.
	//   - For a font with CFF or CFF2 outlines, the matrix must have an
	//     inverse, and the factor which converts advance widths to text space
	//     must not overflow.  Where the outlines carry per-glyph font
	//     matrices, this applies to the matrix combined with each of them;
	//     [cff.UsableFontMatrix] performs the test.  Usually the matrix is the
	//     one which scales by 1/UnitsPerEm in both directions.  The exception
	//     is a CID-keyed CFF font, which normally has the identity here, since
	//     its per-FD font matrices carry the scale.
	//
	// On write, the zero matrix can be used as a shorthand for the matrix
	// which scales by 1/UnitsPerEm in both directions, whatever the kind of
	// outlines; a CID-keyed CFF font whose top matrix is the identity must
	// give it explicitly.  Fonts read from a file never have the zero matrix.
	FontMatrix matrix.Matrix

	// ItalicAngle is the angle of the italic or oblique slant, in degrees
	// counterclockwise from vertical.  It is zero for upright fonts.  It is
	// written to the post table, independently of IsItalic and IsOblique,
	// and gives the caret slope where CaretSlopeRise and CaretSlopeRun are
	// both zero.
	ItalicAngle float64

	// Outlines contains the glyph data of the font.
	// This must be one of [*glyf.Outlines] or [*cff.Outlines].
	Outlines Outlines

	CMapTable cmap.Table

	Gdef *gdef.Table
	Gsub *gtab.Info
	Gpos *gtab.Info

	// Math (optional) holds the data for typesetting mathematical formulas,
	// from the "MATH" table.
	Math *mathtable.Info

	Fvar *fvar.Table
	Avar *avar.Table
	Stat *stat.Table
	Gvar *gvar.Table
	Cvar *cvar.Table
	Hvar *hvar.Table
	Mvar *mvar.Table

	// Vertical (optional) holds the metrics for vertical text layout.  It is
	// nil for fonts without vertical metrics.
	Vertical *VerticalMetrics

	// VariationsPostScriptName (optional) is the prefix from which
	// the PostScript name of a variable font instance is built.  It may hold
	// ASCII letters and digits only, and must be empty for non-variable fonts.
	VariationsPostScriptName string
}

// ScriptMetrics is the recommended size and offset of subscript or
// superscript glyphs, in font design units.
type ScriptMetrics struct {
	XSize   funit.Int16
	YSize   funit.Int16
	XOffset funit.Int16
	YOffset funit.Int16
}

// VerticalMetrics describes the layout of a font in vertical writing mode,
// as stored in the "vhea", "vmtx" and "VORG" tables.  All values are in font
// design units (UnitsPerEm per em).
//
// The top side bearing of a glyph, which the "vmtx" table stores, is the
// distance from the vertical origin down to the top of the glyph bounding
// box.  It is derived from OriginY and the glyph outline when the font is
// written, and must fit into a signed 16-bit integer.
type VerticalMetrics struct {
	// Ascent, Descent and LineGap are the vertical typographic metrics.  The
	// vertical line extends Ascent units to the right and -Descent units to
	// the left of the vertical centre line.
	Ascent  funit.Int16
	Descent funit.Int16
	LineGap funit.Int16

	// CaretSlopeRise and CaretSlopeRun give the slope of the text cursor.
	// A vertical font normally has rise 0 and run 1.  A slope of (0, 0) is
	// written as (0, 1).
	CaretSlopeRise int16
	CaretSlopeRun  int16

	// CaretOffset is the amount by which a slanted highlight on a glyph is
	// shifted to produce the best appearance.
	CaretOffset funit.Int16

	// Heights gives the advance height of each glyph, indexed by glyph ID.
	// It must have one entry per glyph.
	Heights []funit.Uint16

	// OriginY gives the y coordinate of the vertical origin of each glyph,
	// indexed by glyph ID.  It must have one entry per glyph.
	OriginY []funit.Int16
}

// Clone makes a shallow copy of the font object.
func (f *Font) Clone() *Font {
	f2 := *f
	return &f2
}

// GetFontInfo returns an Adobe FontInfo structure for the given font.
// The result is a newly allocated structure and is not shared with the font.
func (f *Font) GetFontInfo() *type1.FontInfo {
	fontInfo := &type1.FontInfo{
		FontName:   f.FontName,
		FullName:   f.FullName,
		FamilyName: f.FamilyName,
		Weight:     f.Weight.String(),
		Version:    f.Version.String(),

		Copyright: strings.ReplaceAll(f.Copyright, "©", "(c)"),
		Notice:    f.Trademark,

		ItalicAngle:  f.ItalicAngle,
		IsFixedPitch: f.IsFixedPitch(),

		UnderlinePosition:  f.UnderlinePosition,
		UnderlineThickness: f.UnderlineThickness,

		FontMatrix: f.FontMatrix,
	}
	return fontInfo
}

// IsGlyf returns true if the font contains TrueType glyph outlines.
func (f *Font) IsGlyf() bool {
	_, ok := f.Outlines.(*glyf.Outlines)
	return ok
}

// IsCFF returns true if the font contains CFF glyph outlines.
func (f *Font) IsCFF() bool {
	_, ok := f.Outlines.(*cff.Outlines)
	return ok
}

// AsCFF returns the CFF font data for the given font.
// Returns nil if the font does not contain CFF outlines.
func (f *Font) AsCFF() *cff.Font {
	outlines, ok := f.Outlines.(*cff.Outlines)
	if !ok {
		return nil
	}
	return &cff.Font{
		FontInfo: f.GetFontInfo(),
		Outlines: outlines,
	}
}

// IsCFF2 returns true if the font contains CFF2 glyph outlines.
func (f *Font) IsCFF2() bool {
	_, ok := f.Outlines.(*cff.OutlinesCFF2)
	return ok
}

// AsCFF2 returns the CFF2 font data for the given font.
// Returns nil if the font does not contain CFF2 outlines.
func (f *Font) AsCFF2() *cff.FontCFF2 {
	outlines, ok := f.Outlines.(*cff.OutlinesCFF2)
	if !ok {
		return nil
	}
	return &cff.FontCFF2{
		FontMatrix:   f.FontMatrix,
		OutlinesCFF2: outlines,
	}
}

// FontBBox returns the bounding box of the font, in font design units.
// This is the smallest rectangle enclosing all individual glyph bounding
// boxes.
func (f *Font) FontBBox() rect.Rect {
	return f.fontBBox(float64(f.UnitsPerEm))
}

// hheaMetrics returns the ascent, descent and line gap for the hhea table,
// falling back to the typographic metrics when the hhea values are unset.
func (f *Font) hheaMetrics() (ascent, descent, lineGap funit.Int16) {
	if f.HheaAscent == 0 && f.HheaDescent == 0 && f.HheaLineGap == 0 {
		return f.Ascent, f.Descent, f.LineGap
	}
	return f.HheaAscent, f.HheaDescent, f.HheaLineGap
}

// winMetrics returns the Windows ascent and descent for the OS/2 table,
// deriving them from the font bounding box when the values are unset.
func (f *Font) winMetrics() (ascent, descent funit.Uint16) {
	if f.WinAscent == 0 && f.WinDescent == 0 {
		// TODO(voss): larger values may be needed, if GPOS rules move some
		// glyphs outside this range.
		bbox := f.FontBBox()
		ascent = clamp.Uint16[funit.Uint16](math.Ceil(bbox.URy))
		descent = clamp.Uint16[funit.Uint16](math.Ceil(-bbox.LLy))
		return ascent, descent
	}
	return f.WinAscent, f.WinDescent
}

// FontBBoxPDF returns the font bounding box in PDF glyph space units.
// This is the smallest rectangle enclosing all individual glyphs bounding boxes.
func (f *Font) FontBBoxPDF() rect.Rect {
	return f.fontBBox(1000)
}

// fontBBox returns the smallest rectangle enclosing all glyph bounding boxes,
// with the outlines scaled so that one em spans unitsPerEm units.
func (f *Font) fontBBox(unitsPerEm float64) (bbox rect.Rect) {
	for i := range f.NumGlyphs() {
		bbox.Extend(f.glyphBBox(unitsPerEm, glyph.ID(i)))
	}
	return bbox
}

// glyphBBox returns the bounding box of a single glyph, with the outline
// scaled so that one em spans unitsPerEm units.
//
// Outlines already drawn on the target grid are reproduced exactly.  Glyf
// outlines are drawn on the UnitsPerEm grid, so only the ratio of the two
// grids is applied.  For CFF and CFF2 outlines the scale is composed into the
// font matrix rather than applied afterwards.
func (f *Font) glyphBBox(unitsPerEm float64, gid glyph.ID) rect.Rect {
	if f.IsGlyf() {
		q := unitsPerEm / float64(f.UnitsPerEm)
		return f.Outlines.GlyphBBox(matrix.Scale(q, q), gid)
	}
	M := f.Outlines.GlyphMatrix(f.FontMatrix, gid)
	return f.Outlines.GlyphBBox(M.Mul(matrix.Scale(unitsPerEm, unitsPerEm)), gid)
}

// NumGlyphs returns the number of glyphs in the font.
func (f *Font) NumGlyphs() int {
	return f.Outlines.NumGlyphs()
}

func (f *Font) BuiltinEncoding() []string {
	switch f := f.Outlines.(type) {
	case *cff.Outlines:
		return f.BuiltinEncoding()
	default:
		return nil
	}
}

// Widths returns the advance widths of the glyphs in the font
// in glyph design units.
func (f *Font) Widths() []float64 {
	widths := make([]float64, f.NumGlyphs())
	switch outlines := f.Outlines.(type) {
	case *cff.Outlines:
		for gid, g := range outlines.Glyphs {
			widths[gid] = g.Width
		}
		return widths
	case *cff.OutlinesCFF2:
		if outlines.Widths == nil {
			return widths
		}
		copy(widths, outlines.Widths)
		return widths
	case *glyf.Outlines:
		for i := range widths {
			widths[i] = float64(outlines.Widths[i])
		}
		return widths
	default:
		panic("unexpected font type")
	}
}

// WidthsPDF returns the advance widths of the glyphs in the font,
// in PDF text space units.
//
// For CID-keyed CFF fonts, per-FD font matrices are composed with the
// top-level font matrix.
func (f *Font) WidthsPDF() []float64 {
	widths := make([]float64, f.NumGlyphs())
	switch o := f.Outlines.(type) {
	case *cff.Outlines:
		for gid, g := range o.Glyphs {
			q := o.GlyphAdvanceScale(f.FontMatrix, glyph.ID(gid))
			widths[gid] = g.Width * q
		}
		return widths
	case *cff.OutlinesCFF2:
		if o.Widths == nil {
			return nil
		}
		for gid, w := range o.Widths {
			q := o.GlyphAdvanceScale(f.FontMatrix, glyph.ID(gid))
			widths[gid] = w * q
		}
		return widths
	case *glyf.Outlines:
		if o.Widths == nil {
			return nil
		}
		for gid, w := range o.Widths {
			widths[gid] = float64(w) / float64(f.UnitsPerEm)
		}
	default:
		panic("unexpected font type")
	}
	return widths
}

// WidthsMapPDF returns a map of glyph names to advance widths in PDF glyph
// space units (1/1000th of a text space unit).
//
// If the font does not contain CFF outlines or is CID-keyed, nil is returned.
func (f *Font) WidthsMapPDF() map[string]float64 {
	o, isCFF := f.Outlines.(*cff.Outlines)
	if !isCFF || o.IsCIDKeyed() {
		return nil
	}

	q := o.GlyphAdvanceScale(f.FontMatrix, 0) * 1000

	widths := make(map[string]float64)
	for _, glyph := range o.Glyphs {
		widths[glyph.Name] = glyph.Width * q
	}
	return widths
}

// GlyphBBoxesPDF returns per-glyph bounding boxes in PDF glyph space units
// (1/1000 of a text space unit).
//
// For CID-keyed CFF fonts, per-FD font matrices are composed with the
// top-level font matrix.
func (f *Font) GlyphBBoxesPDF() []rect.Rect {
	n := f.NumGlyphs()
	extents := make([]rect.Rect, n)
	for i := range n {
		extents[i] = f.glyphBBox(1000, glyph.ID(i))
	}
	return extents
}

// GlyphWidth returns the advance width of the glyph with the given glyph ID,
// in font design units.
func (f *Font) GlyphWidth(gid glyph.ID) float64 {
	switch o := f.Outlines.(type) {
	case *cff.Outlines:
		return o.Glyphs[gid].Width
	case *cff.OutlinesCFF2:
		if o.Widths == nil {
			return 0
		}
		return o.Widths[gid]
	case *glyf.Outlines:
		if o.Widths == nil {
			return 0
		}
		return float64(o.Widths[gid])
	default:
		panic("unexpected font type")
	}
}

// GlyphWidthPDF returns the advance width in PDF glyph space units.
func (f *Font) GlyphWidthPDF(gid glyph.ID) float64 {
	switch o := f.Outlines.(type) {
	case *cff.Outlines:
		q := o.GlyphAdvanceScale(f.FontMatrix, gid)
		return o.Glyphs[gid].Width * (q * 1000)

	case *cff.OutlinesCFF2:
		if o.Widths == nil {
			return 0
		}
		q := o.GlyphAdvanceScale(f.FontMatrix, gid)
		return o.Widths[gid] * (q * 1000)

	case *glyf.Outlines:
		if o.Widths == nil {
			return 0
		}
		return float64(o.Widths[gid]) / (float64(f.UnitsPerEm) / 1000)

	default:
		panic("unexpected font type")
	}
}

// GlyphVerticalPDF returns the vertical metrics of a glyph, in PDF glyph
// space units (1000 per em).  The advance is the advance height, and originY
// is the y coordinate of the glyph's vertical origin, measured from the
// horizontal origin.
//
// For a font without vertical metrics ([Font.Vertical] is nil), the vertical
// origin lies at the typographic ascender [Font.Ascent], and the advance
// height is Ascent - Descent.
func (f *Font) GlyphVerticalPDF(gid glyph.ID) (advance, originY float64) {
	q := 1000 / float64(f.UnitsPerEm)
	if f.Vertical == nil {
		return (float64(f.Ascent) - float64(f.Descent)) * q, float64(f.Ascent) * q
	}
	return float64(f.Vertical.Heights[gid]) * q, float64(f.Vertical.OriginY[gid]) * q
}

// GlyphBBox returns the glyph bounding box for one glyph in font design
// units.
func (f *Font) GlyphBBox(gid glyph.ID) rect.Rect {
	return f.glyphBBox(float64(f.UnitsPerEm), gid)
}

// glyphHeight returns the height of the glyph's ink, in font design units.
//
// A malformed font matrix can push the result out of range; such heights are
// clamped, and a height which is not a positive number is reported as zero.
func (f *Font) glyphHeight(gid glyph.ID) funit.Int16 {
	h := math.Round(f.GlyphBBox(gid).URy)
	if !(h > 0) { // the negated test also rejects NaN
		return 0
	}
	return clamp.Int16[funit.Int16](h)
}

// topLimit bounds the values returned by [Font.glyphTop].  It is large
// enough that every top side bearing or vertical origin derived from a
// saturated value lies outside the 16-bit range.
const topLimit = 1 << 17

// glyphTop returns the top of the glyph's bounding box, rounded to font
// design units, or 0 for a blank glyph.  The reader and the writer derive
// top side bearings from this value, so that the two agree.
//
// Values beyond ±topLimit, which a malformed font matrix can produce, are
// saturated, and NaN is reported as topLimit.  For CFF and CFF2 outlines
// this walks the glyph path.
func (f *Font) glyphTop(gid glyph.ID) int {
	top := math.Round(f.GlyphBBox(gid).URy)
	switch {
	case top >= -topLimit && top <= topLimit:
		return int(top)
	case top < 0:
		return -topLimit
	default: // also NaN
		return topLimit
	}
}

// CapHeightOrMeasured returns the cap height of the font, in font design
// units.  It is [Font.CapHeight] if that is non-zero.  Otherwise the height
// is measured from the glyph of the first of the characters in
// [type1.CapHeightChars] which the font maps to a non-blank glyph.  The
// result is 0 if the font gives no cap height and no such glyph exists.
func (f *Font) CapHeightOrMeasured() funit.Int16 {
	if f.CapHeight != 0 {
		return f.CapHeight
	}
	return f.measureHeight(type1.CapHeightChars)
}

// XHeightOrMeasured returns the x-height of the font, in font design units.
// It is [Font.XHeight] if that is non-zero.  Otherwise the height is
// measured from the glyph of the first of the characters in
// [type1.XHeightChars] which the font maps to a non-blank glyph.  The result
// is 0 if the font gives no x-height and no such glyph exists.
func (f *Font) XHeightOrMeasured() funit.Int16 {
	if f.XHeight != 0 {
		return f.XHeight
	}
	return f.measureHeight(type1.XHeightChars)
}

// measureHeight returns the height of the first of the given characters the
// font has a non-blank glyph for, in font design units.
func (f *Font) measureHeight(chars string) funit.Int16 {
	subtable, _ := f.CMapTable.GetBest()
	if subtable == nil {
		return 0
	}
	for _, r := range chars {
		gid := subtable.Lookup(r)
		if gid == 0 || int(gid) >= f.NumGlyphs() {
			continue
		}
		if h := f.glyphHeight(gid); h > 0 {
			return h
		}
	}
	return 0
}

// GlyphName returns the name of a glyph.
// If the name is not known, the empty string is returned.
func (f *Font) GlyphName(gid glyph.ID) string {
	switch o := f.Outlines.(type) {
	case *cff.Outlines:
		return o.Glyphs[gid].Name
	case *cff.OutlinesCFF2:
		if o.Names == nil {
			return ""
		}
		return o.Names[gid]
	case *glyf.Outlines:
		if o.Names == nil {
			return ""
		}
		return o.Names[gid]
	default:
		panic("unexpected font type")
	}
}

// IsFixedPitch returns true if all glyphs in the font have the same width.
func (f *Font) IsFixedPitch() bool {
	ww := f.WidthsPDF()
	if len(ww) == 0 {
		return false
	}

	// Two widths count as equal if they round to the same hmtx UnitsPerEm
	// value.  WidthsPDF is in text space units (1 em), so the threshold is
	// half a UnitsPerEm step.
	tol := 0.5 / float64(f.UnitsPerEm)
	var width float64
	for _, w := range ww {
		if w == 0 {
			continue
		}
		if width == 0 {
			width = w
		} else if math.Abs(width-w) >= tol {
			return false
		}
	}

	return true
}
