// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"time"

	"seehuhn.de/go/geom/matrix"
	"seehuhn.de/go/postscript/funit"

	"seehuhn.de/go/sfnt/cff"
	"seehuhn.de/go/sfnt/cmap"
	"seehuhn.de/go/sfnt/fvar"
	"seehuhn.de/go/sfnt/glyf"
	"seehuhn.de/go/sfnt/glyph"
	"seehuhn.de/go/sfnt/head"
	"seehuhn.de/go/sfnt/header"
	"seehuhn.de/go/sfnt/hmtx"
	"seehuhn.de/go/sfnt/internal/clamp"
	"seehuhn.de/go/sfnt/maxp"
	"seehuhn.de/go/sfnt/name"
	"seehuhn.de/go/sfnt/opentype/gtab"
	"seehuhn.de/go/sfnt/os2"
	"seehuhn.de/go/sfnt/post"
	"seehuhn.de/go/sfnt/stat"
	"seehuhn.de/go/sfnt/vmtx"
	"seehuhn.de/go/sfnt/vorg"
)

// Write writes the binary form of the font to the given writer.
//
// The font must have a non-empty FontName, a valid UnitsPerEm and a
// FontMatrix which follows the rule for the kind of glyph outlines used, or
// is zero; see [Font.FontMatrix].
// The GDEF, GSUB, GPOS and MATH tables must refer only to glyphs which the
// font has, and to lookups, features and mark filtering sets which these
// tables define.
//
// The following values are derived from other fields:
//   - The advance widths in the "hmtx" table are the glyph widths in
//     UnitsPerEm units.  The widths of CFF and CFF2 glyphs are converted from
//     glyph design units using FontMatrix.
//   - The font bounding box in the "head" table, and the glyph extents in the
//     "hhea" table, are those of the glyph outlines (the ink, not the line
//     metrics).
//   - If WinAscent and WinDescent are both zero, they are taken from the
//     font bounding box.
//   - If HheaAscent, HheaDescent and HheaLineGap are all zero, the
//     typographic metrics Ascent, Descent and LineGap are used.
//   - The average character width in the "OS/2" table is the mean advance
//     width over all glyphs of positive width, including .notdef.
//   - The fixed-pitch flag of the "post" table is [Font.IsFixedPitch].
//   - The PostScript name record in the "name" table is FontName, where the
//     record can hold it; see [Font.FontName].
func (f *Font) Write(w io.Writer) (int64, error) {
	f = f.expandFontMatrix()
	if err := f.checkPSNames(); err != nil {
		return 0, err
	}
	if f.FontName == "" {
		return 0, errors.New("sfnt: missing font name")
	}
	if err := f.checkUnitsPerEm(); err != nil {
		return 0, err
	}
	if err := f.checkFontMatrix(); err != nil {
		return 0, err
	}
	if err := f.checkNumGlyphs(); err != nil {
		return 0, err
	}
	if err := f.checkStyleFlags(); err != nil {
		return 0, err
	}
	if f.IsWWS && (f.WWSFamily != "" || f.WWSSubfamily != "") {
		return 0, errors.New("sfnt: WWS names given for a font with the WWS flag")
	}

	tableData := make(map[string][]byte)

	// name-ID coordination for the variation tables must precede makeName so
	// that the allocated strings can be registered in the "name" table.  The
	// returned tables are clones; the caller's Font is never mutated.
	if err := f.checkExtraNames(); err != nil {
		return 0, err
	}
	fvarTable, statTable, nameExtra, err := f.assignVariationNameIDs()
	if err != nil {
		return 0, err
	}

	// computed once, since for CFF outlines this walks every glyph path
	extents := f.glyphExtents()

	hheaData, hmtxData, err := f.makeHmtx(extents)
	if err != nil {
		return 0, err
	}
	tableData["hhea"] = hheaData
	tableData["hmtx"] = hmtxData

	if f.Vertical != nil {
		vheaData, vmtxData, err := f.makeVmtx(extents)
		if err != nil {
			return 0, err
		}
		tableData["vhea"] = vheaData
		tableData["vmtx"] = vmtxData
		// the vertical origins of CFF and CFF2 glyphs are stored explicitly
		if !f.IsGlyf() {
			tableData["VORG"] = vorg.FromOrigins(f.Vertical.OriginY).Encode()
		}
	}

	if f.CMapTable != nil {
		tableData["cmap"] = f.CMapTable.Encode()
	}

	tableData["OS/2"], err = f.makeOS2()
	if err != nil {
		return 0, err
	}
	nameData, err := f.makeName(nameExtra)
	if err != nil {
		return 0, err
	}
	tableData["name"] = nameData
	postData, err := f.makePost()
	if err != nil {
		return 0, err
	}
	tableData["post"] = postData

	var locaFormat int16
	var scalerType uint32
	var maxpTtf *maxp.TTFInfo
	switch outlines := f.Outlines.(type) {
	case *cff.Outlines:
		cffData, err := f.makeCFF(outlines)
		if err != nil {
			return 0, err
		}
		tableData["CFF "] = cffData
		scalerType = header.ScalerTypeCFF
	case *cff.OutlinesCFF2:
		cff2Data, err := f.makeCFF2(outlines)
		if err != nil {
			return 0, err
		}
		tableData["CFF2"] = cff2Data
		scalerType = header.ScalerTypeCFF
	case *glyf.Outlines:
		enc := outlines.Glyphs.Encode()
		tableData["glyf"] = enc.GlyfData
		tableData["loca"] = enc.LocaData
		locaFormat = enc.LocaFormat
		maps.Copy(tableData, outlines.Tables)
		scalerType = header.ScalerTypeTrueType
		maxpTtf = outlines.Maxp
	default:
		panic("unexpected font type")
	}

	maxpInfo := &maxp.Info{
		NumGlyphs: f.NumGlyphs(),
		TTF:       maxpTtf,
	}
	tableData["maxp"] = maxpInfo.Encode()

	tableData["head"] = f.makeHead(locaFormat)

	if err := f.checkVariationAxes(); err != nil {
		return 0, err
	}
	if err := f.checkVariations(); err != nil {
		return 0, err
	}
	if f.Gdef != nil {
		tableData["GDEF"], err = f.Gdef.Encode()
		if err != nil {
			return 0, err
		}
	}
	if f.Math != nil {
		tableData["MATH"], err = f.Math.Encode()
		if err != nil {
			return 0, err
		}
	}
	if f.Gsub != nil {
		tableData["GSUB"], err = f.Gsub.Encode(gtab.TypeGsub)
		if err != nil {
			return 0, fmt.Errorf("sfnt: GSUB: %w", err)
		}
	}
	if f.Gpos != nil {
		tableData["GPOS"], err = f.Gpos.Encode(gtab.TypeGpos)
		if err != nil {
			return 0, fmt.Errorf("sfnt: GPOS: %w", err)
		}
	}
	// The encoders have verified the structure of the layout tables, which
	// the checks of the glyph references rely on.
	if err := f.checkGlyphRefs(); err != nil {
		return 0, err
	}

	if fvarTable != nil {
		tableData["fvar"] = fvarTable.Encode()
	}
	if f.Avar != nil {
		tableData["avar"] = f.Avar.Encode()
	}
	if statTable != nil {
		tableData["STAT"] = statTable.Encode()
	}
	// gvar applies only to glyf outlines, mirroring the read gate.
	if _, ok := f.Outlines.(*glyf.Outlines); ok && f.Gvar != nil {
		gvarData, err := f.Gvar.Encode()
		if err != nil {
			return 0, err
		}
		tableData["gvar"] = gvarData
	}
	// cvar applies only to glyf fonts with a "cvt " table, mirroring the
	// read gate.
	if o, ok := f.Outlines.(*glyf.Outlines); ok && f.Cvar != nil {
		if cvt, ok := o.Tables["cvt "]; ok {
			cvarData, err := f.Cvar.Encode(len(cvt) / 2)
			if err != nil {
				return 0, err
			}
			tableData["cvar"] = cvarData
		}
	}
	if f.Hvar != nil {
		tableData["HVAR"] = f.Hvar.Encode()
	}
	if f.Mvar != nil {
		mvarData, err := f.Mvar.Encode()
		if err != nil {
			return 0, err
		}
		tableData["MVAR"] = mvarData
	}

	return header.Write(w, scalerType, tableData)
}

// assignVariationNameIDs returns copies of the font's "fvar" and "STAT"
// tables with deterministic "name" table IDs (>= 256) assigned to their name
// strings, together with the strings to register in the "name" table, keyed
// by ID; the font's ExtraNames are included.
//
// IDs used by ExtraNames or referred to by feature parameters are not
// allocated, so that reading the font back assigns the same IDs.
func (f *Font) assignVariationNameIDs() (*fvar.Table, *stat.Table, map[name.ID]string, error) {
	fp := featureParamNameSet(f.Gsub, f.Gpos)
	fv, st, extra, err := cloneVariationNames(f.Fvar, f.Stat, reservedNameIDs(f.ExtraNames, fp))
	if err != nil {
		return nil, nil, nil, err
	}
	if len(f.ExtraNames) > 0 {
		if extra == nil {
			extra = make(map[name.ID]string, len(f.ExtraNames))
		}
		maps.Copy(extra, f.ExtraNames)
	}
	return fv, st, extra, nil
}

// checkExtraNames verifies that the keys and values of ExtraNames can be
// stored in the "name" table.
func (f *Font) checkExtraNames() error {
	if len(f.ExtraNames) == 0 {
		return nil
	}
	preserved := preservedVariationNameIDs(f.Fvar, f.Stat)
	for id, val := range f.ExtraNames {
		if preserved[id] {
			return fmt.Errorf("sfnt: extra name ID %d is used by a variation table", id)
		}
		if id < minExtraNameID || id > maxExtraNameID {
			return fmt.Errorf("sfnt: extra name ID %d out of range", id)
		}
		if val == "" {
			return fmt.Errorf("sfnt: empty string for extra name ID %d", id)
		}
	}
	return nil
}

// WriteTrueTypePDF writes the binary form of a TrueType font to the given
// writer.  The output contains the tables required by PDF (head, hhea, hmtx,
// loca, maxp, glyf, and cmap when present), any tables in
// outlines.Tables (typically cvt, fpgm, prep, gasp), a "post" table
// when outlines.Names is non-nil, and a minimal "name" table holding the
// font's PostScript name.  All other tables are omitted, as PDF embedding
// does not require them.
//
// If the font does not use TrueType outlines, the function returns an error.
// The font needs a valid UnitsPerEm and a FontMatrix as for [Font.Write].
//
// The optional arguments, if given, must be a sequence of pairs of strings and
// byte slices.  Each pair is interpreted as the name of a table and the
// corresponding data.  These tables are included in the output and override
// the default tables, where applicable.
func (f *Font) WriteTrueTypePDF(w io.Writer, extraTables ...any) (int64, error) {
	outlines, ok := f.Outlines.(*glyf.Outlines)
	if !ok {
		return 0, errors.New("sfnt: WriteTrueTypePDF requires TrueType outlines")
	}
	f = f.expandFontMatrix()
	if err := f.CheckFontName(f.FontName); err != nil {
		return 0, err
	}
	if err := f.checkUnitsPerEm(); err != nil {
		return 0, err
	}
	if err := f.checkFontMatrix(); err != nil {
		return 0, err
	}
	if err := f.checkNumGlyphs(); err != nil {
		return 0, err
	}

	tableData := make(map[string][]byte)

	if f.CMapTable != nil {
		tableData["cmap"] = f.CMapTable.Encode()
	}
	hheaData, hmtxData, err := f.makeHmtx(f.glyphExtents())
	if err != nil {
		return 0, err
	}
	tableData["hhea"] = hheaData
	tableData["hmtx"] = hmtxData
	enc := outlines.Glyphs.Encode()
	tableData["glyf"] = enc.GlyfData
	tableData["loca"] = enc.LocaData
	maps.Copy(tableData, outlines.Tables)

	maxpInfo := &maxp.Info{
		NumGlyphs: f.NumGlyphs(),
		TTF:       outlines.Maxp,
	}
	tableData["maxp"] = maxpInfo.Encode()

	tableData["head"] = f.makeHead(enc.LocaFormat)

	if outlines.Names != nil {
		postData, err := f.makePost()
		if err != nil {
			return 0, err
		}
		tableData["post"] = postData
	}

	nameData, err := f.makeMinimalName()
	if err != nil {
		return 0, err
	} else if nameData != nil {
		tableData["name"] = nameData
	}

	for i := 0; i+1 < len(extraTables); i += 2 {
		tableData[extraTables[i].(string)] = extraTables[i+1].([]byte)
	}

	return header.Write(w, header.ScalerTypeTrueType, tableData)
}

// WriteOpenTypeCFFPDF writes a minimal OpenType file, which includes only the
// tables required for PDF embedding.
//
// CFF2 outlines cannot be embedded this way (PDF supports static CFF only) and
// the function returns an error for them.  The font needs a valid UnitsPerEm
// and a FontMatrix as for [Font.Write].
func (f *Font) WriteOpenTypeCFFPDF(w io.Writer) error {
	outlines, ok := f.Outlines.(*cff.Outlines)
	if !ok {
		return errors.New("sfnt: WriteOpenTypeCFFPDF requires CFF outlines")
	}
	f = f.expandFontMatrix()
	if err := f.CheckFontName(f.FontName); err != nil {
		return err
	}
	if err := f.checkUnitsPerEm(); err != nil {
		return err
	}
	if err := f.checkFontMatrix(); err != nil {
		return err
	}

	tableData := make(map[string][]byte)

	if f.CMapTable != nil {
		tableData["cmap"] = f.CMapTable.Encode()
	}

	cffData, err := f.makeCFF(outlines)
	if err != nil {
		return err
	}
	tableData["CFF "] = cffData

	_, err = header.Write(w, header.ScalerTypeCFF, tableData)
	return err
}

// checkNumGlyphs verifies that the number of glyphs can be stored in the
// "maxp" table, which holds a uint16 glyph count.
func (f *Font) checkNumGlyphs() error {
	if n := f.NumGlyphs(); n < 1 || n > 0xFFFF {
		return fmt.Errorf("sfnt: %d glyphs, need 1...65535", n)
	}
	return nil
}

// checkStyleFlags verifies that the regular flag is not combined with the
// italic, oblique or bold flag, which the "OS/2" table cannot express.
func (f *Font) checkStyleFlags() error {
	if f.IsRegular && (f.IsItalic || f.IsOblique || f.IsBold) {
		return errors.New("sfnt: IsRegular set with IsItalic, IsOblique or IsBold")
	}
	return nil
}

// checkUnitsPerEm verifies that the units per em of the font can be stored in
// the "head" table.  Fonts read from a file are repaired on read, so a failure
// here means the caller supplied an unusable value.
func (f *Font) checkUnitsPerEm() error {
	if !validUnitsPerEm(float64(f.UnitsPerEm)) {
		return fmt.Errorf("sfnt: UnitsPerEm %d outside %d...%d",
			f.UnitsPerEm, MinUnitsPerEm, MaxUnitsPerEm)
	}
	return nil
}

func (f *Font) makeHead(locaFormat int16) []byte {
	headInfo := head.Info{
		FontRevision:  f.Version,
		HasYBaseAt0:   true,
		HasXBaseAt0:   true,
		UnitsPerEm:    f.UnitsPerEm,
		Created:       f.CreationTime,
		Modified:      f.ModificationTime,
		FontBBox:      clamp.Rect16(f.FontBBox()),
		IsBold:        f.IsBold,
		IsItalic:      f.IsItalic,
		LowestRecPPEM: 7, // TODO(voss)
		LocaFormat:    locaFormat,
	}
	return headInfo.Encode()
}

// makeHmtx builds the "hhea" and "hmtx" tables.  An advance width the "hmtx"
// table cannot hold is an error; fonts read from a file are repaired on read,
// so such a width came from the caller.  The glyph extents are those returned
// by [Font.glyphExtents].
func (f *Font) makeHmtx(extents []funit.Rect16) ([]byte, []byte, error) {
	// The hmtx table stores widths and bboxes in UnitsPerEm units.  For CFF
	// outlines that requires applying the (possibly per-FD) font matrix; the
	// PDF helpers handle this, so derive UnitsPerEm values from there.
	upm := float64(f.UnitsPerEm)
	widths := make([]funit.Uint16, f.NumGlyphs())
	for i, w := range f.WidthsPDF() {
		h, ok := hmtxAdvance(w, upm)
		if !ok {
			return nil, nil, fmt.Errorf("sfnt: advance width %g of glyph %d outside the hmtx range", w*upm, i)
		}
		widths[i] = h
	}

	hheaAscent, hheaDescent, hheaLineGap := f.hheaMetrics()

	rise, run := f.CaretSlopeRise, f.CaretSlopeRun
	if rise == 0 && run == 0 {
		rise, run = hmtx.CaretSlope(f.ItalicAngle / 180 * math.Pi)
	}

	hmtxInfo := &hmtx.Info{
		Widths:       widths,
		GlyphExtents: extents,
		Ascent:       hheaAscent,
		Descent:      hheaDescent,
		LineGap:      hheaLineGap,

		CaretSlopeRise: rise,
		CaretSlopeRun:  run,
		CaretOffset:    f.CaretOffset,
	}

	hheaData, hmtxData := hmtxInfo.Encode()
	return hheaData, hmtxData, nil
}

// glyphExtents returns the glyph bounding boxes in UnitsPerEm units, as the
// "hhea" and "vhea" summary fields use them.
func (f *Font) glyphExtents() []funit.Rect16 {
	bboxScale := float64(f.UnitsPerEm) / 1000
	extents := make([]funit.Rect16, f.NumGlyphs())
	for i, b := range f.GlyphBBoxesPDF() {
		extents[i] = funit.Rect16{
			LLx: clamp.Int16[funit.Int16](math.Round(b.LLx * bboxScale)),
			LLy: clamp.Int16[funit.Int16](math.Round(b.LLy * bboxScale)),
			URx: clamp.Int16[funit.Int16](math.Round(b.URx * bboxScale)),
			URy: clamp.Int16[funit.Int16](math.Round(b.URy * bboxScale)),
		}
	}
	return extents
}

// makeVmtx builds the "vhea" and "vmtx" tables from f.Vertical.  The top side
// bearings are derived from the vertical origins and the glyph outlines.  It
// is an error if the per-glyph slices do not have one entry per glyph, or if
// a top side bearing does not fit into 16 bits.  The glyph extents are those
// returned by [Font.glyphExtents]; they only feed the "vhea" summary fields.
//
// The bearings use [Font.glyphTop] rather than the extents, since the reader
// derives the vertical origins from glyphTop and the extents, computed at a
// different scale, need not round to the same value.
func (f *Font) makeVmtx(extents []funit.Rect16) ([]byte, []byte, error) {
	v := f.Vertical
	n := f.NumGlyphs()
	if len(v.Heights) != n || len(v.OriginY) != n {
		return nil, nil, fmt.Errorf("sfnt: vertical metrics for %d/%d glyphs, want %d",
			len(v.Heights), len(v.OriginY), n)
	}

	tsb := make([]funit.Int16, n)
	for i, y := range v.OriginY {
		t := int(y) - f.glyphTop(glyph.ID(i))
		if !fitsInt16(t) {
			return nil, nil, fmt.Errorf("sfnt: top side bearing %d of glyph %d out of range", t, i)
		}
		tsb[i] = funit.Int16(t)
	}

	info := &vmtx.Info{
		Ascent:         v.Ascent,
		Descent:        v.Descent,
		LineGap:        v.LineGap,
		CaretSlopeRise: v.CaretSlopeRise,
		CaretSlopeRun:  v.CaretSlopeRun,
		CaretOffset:    v.CaretOffset,
		// non-nil, so that a font without glyphs still gets a "vmtx" table
		Heights:      append([]funit.Uint16{}, v.Heights...),
		TSB:          tsb,
		GlyphExtents: extents,
	}
	vheaData, vmtxData := info.Encode()
	return vheaData, vmtxData, nil
}

func (f *Font) makeOS2() ([]byte, error) {
	// OS/2 xAvgCharWidth is in UnitsPerEm units.
	upm := float64(f.UnitsPerEm)
	avgGlyphWidth := 0
	count := 0
	for _, w := range f.WidthsPDF() {
		if w > 0 {
			avgGlyphWidth += int(math.Round(w * upm))
			count++
		}
	}
	if count > 0 {
		avgGlyphWidth = (avgGlyphWidth + count/2) / count
	}

	familyClass := f.FamilyClass
	if familyClass == 0 {
		if f.IsSerif {
			familyClass = 3 << 8
		} else if f.IsScript {
			familyClass = 10 << 8
		}
	}

	var firstCharIndex, lastCharIndex uint16
	if cmap, _ := f.CMapTable.GetBest(); cmap != nil {
		low, high := cmap.CodeRange()
		firstCharIndex = uint16(low)
		if low > 0xFFFF {
			firstCharIndex = 0xFFFF
		}
		lastCharIndex = uint16(high)
		if high > 0xFFFF {
			lastCharIndex = 0xFFFF
		}
	}

	winAscent, winDescent := f.winMetrics()

	os2Info := &os2.Info{
		WeightClass: f.Weight,
		WidthClass:  f.Width,

		IsBold:    f.IsBold,
		IsItalic:  f.IsItalic,
		IsRegular: f.IsRegular,
		IsOblique: f.IsOblique,
		IsWWS:     f.IsWWS,

		OpticalSize: f.OpticalSize,

		FirstCharIndex: firstCharIndex,
		LastCharIndex:  lastCharIndex,

		Ascent:     f.Ascent,
		Descent:    f.Descent,
		LineGap:    f.LineGap,
		WinAscent:  winAscent,
		WinDescent: winDescent,
		CapHeight:  f.CapHeight,
		XHeight:    f.XHeight,

		AvgGlyphWidth: clamp.Int16[funit.Int16](float64(avgGlyphWidth)),

		SubscriptXSize:     f.Subscript.XSize,
		SubscriptYSize:     f.Subscript.YSize,
		SubscriptXOffset:   f.Subscript.XOffset,
		SubscriptYOffset:   f.Subscript.YOffset,
		SuperscriptXSize:   f.Superscript.XSize,
		SuperscriptYSize:   f.Superscript.YSize,
		SuperscriptXOffset: f.Superscript.XOffset,
		SuperscriptYOffset: f.Superscript.YOffset,
		StrikeoutSize:      f.StrikeoutSize,
		StrikeoutPosition:  f.StrikeoutPosition,

		FamilyClass: familyClass,
		Panose:      f.Panose,
		Vendor:      f.Vendor,

		DefaultChar: f.DefaultChar,
		BreakChar:   f.BreakChar,

		CodePageRange: f.CodePageRange,
		UnicodeRange:  f.UnicodeRange,

		PermUse:          f.PermUse,
		PermNoSubsetting: f.PermNoSubsetting,
		PermOnlyBitmap:   f.PermOnlyBitmap,
	}
	return os2Info.Encode()
}

// makeName builds the "name" table.  extra carries additional strings keyed by
// their allocated name ID (>= 256), typically from assignVariationNameIDs.
func (f *Font) makeName(extra map[name.ID]string) ([]byte, error) {
	day := f.ModificationTime
	if day.IsZero() {
		day = f.CreationTime
	}
	if day.IsZero() {
		day = time.Now()
	}
	dayString := day.Format("2006-01-02")

	// the unique identifier names the font, so it is left out when the font
	// carries no name to put in it
	var identifier string
	if unique := f.FullName; unique != "" {
		identifier = unique + "; " + f.Version.String() + "; " + dayString
	}

	nameTable := &name.Table{
		Family:               f.FamilyName,
		Subfamily:            f.Subfamily,
		TypographicFamily:    f.TypographicFamily,
		TypographicSubfamily: f.TypographicSubfamily,
		WWSFamily:            f.WWSFamily,
		WWSSubfamily:         f.WWSSubfamily,
		Description:          f.Description,
		Copyright:            f.Copyright,
		Trademark:            f.Trademark,
		License:              f.License,
		LicenseURL:           f.LicenseURL,
		Identifier:           identifier,
		FullName:             f.FullName,
		Version:              "Version " + f.Version.String(),
		PostScriptName:       nameID6(f),
		SampleText:           f.SampleText,

		VariationsPostScriptName: f.VariationsPostScriptName,
		Extra:                    extra,
	}
	nameInfo := &name.Info{
		Mac: name.Tables{
			"en": nameTable,
		},
		Windows: name.Tables{
			"en-US": nameTable,
		},
	}

	return nameInfo.Encode(1)
}

func (f *Font) makePost() ([]byte, error) {
	r := func(x funit.Float64) funit.Int16 {
		return funit.Int16(math.Round(float64(x)))
	}
	postInfo := &post.Info{
		ItalicAngle:        f.ItalicAngle,
		UnderlinePosition:  r(f.UnderlinePosition),
		UnderlineThickness: r(f.UnderlineThickness),
		IsFixedPitch:       f.IsFixedPitch(),
	}
	var names []string
	switch o := f.Outlines.(type) {
	case *glyf.Outlines:
		names = o.Names
	case *cff.OutlinesCFF2:
		names = o.Names
	}
	if names != nil {
		if len(names) != f.NumGlyphs() {
			return nil, fmt.Errorf("sfnt: glyph name count %d does not match glyph count %d",
				len(names), f.NumGlyphs())
		}
		postInfo.Names = names
	}
	return postInfo.Encode()
}

func (f *Font) makeCFF2(outlines *cff.OutlinesCFF2) ([]byte, error) {
	myCff := &cff.FontCFF2{
		FontMatrix:   f.FontMatrix,
		OutlinesCFF2: outlines,
	}

	buf := &bytes.Buffer{}
	if err := myCff.Write(buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (f *Font) makeCFF(outlines *cff.Outlines) ([]byte, error) {
	fontInfo := f.GetFontInfo()
	myCff := &cff.Font{
		FontInfo: fontInfo,
		Outlines: outlines,
	}

	buf := &bytes.Buffer{}
	err := myCff.Write(buf)
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// InstallCMap replaces the cmap table in the font with the given subtable.
//
// A [cmap.Format12] subtable is installed for the Unicode platform (0, 4)
// and for Windows (3, 10).  If it maps any code points in the Basic
// Multilingual Plane, and if these mappings fit into a format 4 subtable,
// this subtable is also installed for (0, 3) and (3, 1).  All other
// subtables are installed unchanged for (0, 3) and (3, 1) if they only use
// code points up to 0xFFFF, and for (0, 4) and (3, 10) otherwise.
//
// If a subtable cannot be encoded, for example because the mapping does not
// fit into the subtable format, an error is returned and the font is
// unchanged.
func (f *Font) InstallCMap(s cmap.Subtable) error {
	var res cmap.Table
	if s12, ok := s.(cmap.Format12); ok {
		data, err := s12.Encode(0)
		if err != nil {
			return err
		}
		res = cmap.Table{
			{PlatformID: 0, EncodingID: 4}:  data,
			{PlatformID: 3, EncodingID: 10}: data,
		}

		bmp := cmap.Format4{}
		for code, gid := range s12 {
			if code <= 0xFFFF {
				bmp[uint16(code)] = gid
			}
		}
		if len(bmp) > 0 {
			// the format 4 subtable is recommended, but not required
			data4, err := bmp.Encode(0)
			if err == nil {
				res[cmap.Key{PlatformID: 0, EncodingID: 3}] = data4
				res[cmap.Key{PlatformID: 3, EncodingID: 1}] = data4
			} else if !errors.Is(err, cmap.ErrTooLarge) {
				return err
			}
		}
	} else {
		uniEncoding := uint16(3)
		winEncoding := uint16(1)
		if _, high := s.CodeRange(); high > 0xFFFF {
			uniEncoding = 4
			winEncoding = 10
		}
		data, err := s.Encode(0)
		if err != nil {
			return err
		}
		res = cmap.Table{
			{PlatformID: 0, EncodingID: uniEncoding}: data,
			{PlatformID: 3, EncodingID: winEncoding}: data,
		}
	}
	f.CMapTable = res
	return nil
}

// makeMinimalName builds a "name" table holding the font's PostScript name and
// nothing else, or nil if the font has no name.
//
// PDF does not need the "name" table and does not require it to be present,
// but without it a font program read back out of a PDF file has lost its name:
// nothing else in the file records what the font calls itself.  Of the entries
// the table can hold, a PDF processor consults only the PostScript name, so
// only that one is written; the copyright, licence and version strings a full
// table carries would cost far more than the rest of the subset.
func (f *Font) makeMinimalName() ([]byte, error) {
	psName := nameID6(f)
	if psName == "" {
		return nil, nil
	}
	info := &name.Info{
		Windows: name.Tables{
			"en-US": &name.Table{PostScriptName: psName},
		},
	}
	return info.Encode(1)
}

// nameID6 returns the PostScript name to write to the "name" table, or the
// empty string where the font's name cannot be written there.
//
// The entry is optional, so omitting it leaves a conforming font, whereas a
// name outside the restricted set the entry allows would not be one; see
// [nameID6Forbidden].  This only happens for a font with CFF outlines, whose
// Name INDEX carries the name instead; anywhere else [Font.CheckFontName] has
// already refused the name.
func nameID6(f *Font) string {
	psName := f.FontName
	if !canBeNameID6(psName) {
		return ""
	}
	return psName
}

// expandFontMatrix returns f, or, if the font matrix of f is zero, a shallow
// copy of f with the matrix which the zero matrix stands for on write.
func (f *Font) expandFontMatrix() *Font {
	if f.FontMatrix != matrix.Zero {
		return f
	}
	g := *f
	q := 1 / float64(f.UnitsPerEm)
	g.FontMatrix = matrix.Scale(q, q)
	return &g
}

// checkFontMatrix verifies that the font matrix of a font with glyf outlines
// can be written.
//
// A font file with glyf outlines has no font matrix: the outlines are in units
// of 1/UnitsPerEm, so this scale is the only matrix such a font can have.  The
// matrices of CFF and CFF2 outlines are checked when the CFF or CFF2 table is
// encoded, using the test a reader uses to repair them.
func (f *Font) checkFontMatrix() error {
	if !f.IsGlyf() {
		return nil
	}
	q := 1 / float64(f.UnitsPerEm)
	if f.FontMatrix != matrix.Scale(q, q) {
		return errors.New("sfnt: font matrix does not scale by 1/UnitsPerEm")
	}
	return nil
}
