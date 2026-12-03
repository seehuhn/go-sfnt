// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

// Package hmtx reads and writes "hhea" and "hmtx" tables.
// https://docs.microsoft.com/en-us/typography/opentype/spec/hhea
package hmtx

// Glyph metrics used for horizontal text layout include:
//   - glyph advance widths,
//   - side bearings
//   - X-direction min and max values (xMin, xMax).
// These are derived using a combination of the glyph outline data ('glyf',
// 'CFF ' or CFF2) and the horizontal metrics table ('hmtx').  The 'hmtx'
// table provides glyph advance widths and left side bearings.

// OpenType:
//
// In a font with CFF version 1 outline data, the 'CFF ' table does include
// advance widths. These values are used by PostScript processors, but are not
// used in OpenType layout.  In an OpenType context, the 'hmtx' table is
// required and must be used for advance widths.  In a font with CFF outlines,
// xMin (= left side bearing) and xMax values can be obtained from the CFF
// rasterizer. Some layout engines may use left side bearing values in the
// 'hmtx' table, however; hence, font production tools should ensure that the
// left side bearing values in the 'hmtx' table match the implicit xMin values
// reflected in the CharString data.

// TrueType:
//
// In a font with TrueType outline data, the 'glyf' table provides xMin and
// xMax values, but not advance widths or side bearings.  The advance width is
// always obtained from the 'hmtx' table.  In some fonts the left side bearings
// may be the same as the xMin values in the 'glyf' table, though this is not
// true for all fonts. (See the description of bit 1 of the flags field in the
// 'head' table.) For this reason, left side bearings are provided in the
// 'hmtx' table.
//
// In a font with TrueType outlines, xMin and xMax values for each glyph are
// given in the 'glyf' table.  The advance width (“aw”) and left side bearing
// (“lsb”) can be derived from the glyph “phantom points”, which are computed
// by the TrueType rasterizer.

// If a glyph has no contours, xMax/xMin are not defined. The left side bearing
// indicated in the 'hmtx' table for such glyphs should be zero.
//
// The right side bearing is always derived using advance width and left side
// bearing values from the 'hmtx' table, plus bounding-box information in the
// glyph description:
//
//     rsb = aw - (lsb + xMax - xMin)

import (
	"fmt"
	"math"

	"seehuhn.de/go/postscript/funit"
	"seehuhn.de/go/sfnt/internal/lmetrics"
)

// Info contains information from the "hhea" and "hmtx" tables.
type Info struct {
	Widths       []funit.Uint16
	GlyphExtents []funit.Rect16
	LSB          []funit.Int16

	Ascent  funit.Int16
	Descent funit.Int16 // negative
	LineGap funit.Int16

	// CaretSlopeRise and CaretSlopeRun give the slope of the text cursor.
	// A vertical caret has rise 1 and run 0.  The slope (0, 0) means that
	// the table gives no slope; Decode returns it as stored, and Encode
	// writes it unchanged.
	CaretSlopeRise int16
	CaretSlopeRun  int16
	CaretOffset    funit.Int16
}

// Decode extracts information from the "hhea" and "hmtx" tables.
func Decode(hheaData, hmtxData []byte) (*Info, error) {
	hheaEnc, err := lmetrics.ParseHeader(hheaData)
	if err != nil {
		return nil, err
	}
	if hheaEnc.Version != 0x00010000 {
		return nil, fmt.Errorf("unsupported hhea version %08x", hheaEnc.Version)
	}
	if hheaEnc.MetricDataFmt != 0 {
		return nil, fmt.Errorf("unsupported metric data format %d", hheaEnc.MetricDataFmt)
	}

	info := &Info{
		Ascent:         hheaEnc.Ascent,
		Descent:        hheaEnc.Descent,
		LineGap:        hheaEnc.LineGap,
		CaretSlopeRise: hheaEnc.CaretSlopeRise,
		CaretSlopeRun:  hheaEnc.CaretSlopeRun,
		CaretOffset:    hheaEnc.CaretOffset,
	}

	if hmtxData == nil {
		return info, nil
	}

	widths, lsbs, err := lmetrics.Decode(hmtxData, int(hheaEnc.NumLong))
	if err != nil {
		return nil, err
	}
	info.Widths = widths
	info.LSB = lsbs

	return info, nil
}

// Encode creates the "hhea" and "hmtx" tables.
func (info *Info) Encode() (hheaData []byte, hmtxData []byte) {
	hhea := &lmetrics.Header{
		Version: 0x00010000, // 1.0
		Ascent:  info.Ascent,
		Descent: info.Descent,
		LineGap: info.LineGap,

		CaretSlopeRise: info.CaretSlopeRise,
		CaretSlopeRun:  info.CaretSlopeRun,
		CaretOffset:    info.CaretOffset,
	}

	if info.Widths != nil {
		for _, w := range info.Widths {
			if w > hhea.AdvanceMax {
				hhea.AdvanceMax = w
			}
		}
	}

	if info.GlyphExtents != nil && info.Widths != nil {
		if len(info.GlyphExtents) != len(info.Widths) {
			panic("len(info.GlyphExtents) != len(info.Widths)")
		}
	}

	lsbs := info.LSB
	if lsbs == nil && info.GlyphExtents != nil {
		lsbs = make([]funit.Int16, len(info.GlyphExtents))
		for i, ext := range info.GlyphExtents {
			lsbs[i] = ext.LLx
		}
	}
	first := true
	for i, lsb := range lsbs {
		if info.GlyphExtents != nil && info.GlyphExtents[i].IsZero() {
			continue
		}
		if first || lsb < hhea.MinBearing1 {
			hhea.MinBearing1 = lsb
			first = false
		}
	}

	if info.GlyphExtents != nil && info.Widths != nil {
		first = true
		for i, ext := range info.GlyphExtents {
			if ext.IsZero() {
				continue
			}
			rsb := funit.Int16(int(info.Widths[i]) - int(ext.URx))
			if first || rsb < hhea.MinBearing2 {
				hhea.MinBearing2 = rsb
			}
			first = false
		}
	}

	if info.GlyphExtents != nil {
		first = true
		for _, ext := range info.GlyphExtents {
			if ext.IsZero() {
				continue
			}
			if first || ext.URx > hhea.MaxExtent {
				hhea.MaxExtent = ext.URx
			}
			first = false
		}
	}

	if info.Widths == nil || lsbs == nil {
		return hhea.Bytes(), nil
	}

	hmtxData, numLong := lmetrics.Encode(info.Widths, lsbs)
	hhea.NumLong = uint16(numLong)
	return hhea.Bytes(), hmtxData
}

// CaretAngle returns the angle, in radians counterclockwise from vertical,
// of a caret with the given slope.  The angle is zero for a vertical caret
// (rise 1, run 0) and negative for a caret leaning to the right.  Rise and
// run must not both be zero.
func CaretAngle(rise, run int16) float64 {
	// slope = rise / run (rise = 1, run = 0 for vertical)
	// angle = 0 for vertical, angle<0 for italic

	// avoid numbers with no negative
	if rise == -32768 {
		rise = -32767
	}
	if run == -32768 {
		run = -32767
	}

	caretAngle := math.Atan2(
		float64(rise),
		float64(run),
	) - math.Pi/2
	return caretAngle
}

// CaretSlope returns the caret slope which best approximates the given angle,
// in radians counterclockwise from vertical.  It is the inverse of
// [CaretAngle].
func CaretSlope(caretAngle float64) (rise, run int16) {
	phi := caretAngle + math.Pi/2
	s := math.Sin(phi)
	c := math.Cos(phi)
	if math.Abs(c) <= 0.5/32767.0 {
		if s >= 0 {
			return 1, 0
		}
		return -1, 0
	}
	rise0, run0 := bestRationalApproximation(s/c, 32767)
	if s*float64(rise0) < 0 {
		rise0, run0 = -rise0, -run0
	}
	return int16(rise0), int16(run0)
}

// bestRationalApproximation returns a rational approximation of x
// with abs(p)<=N and 0<q<= N and p/q ≈ x.
func bestRationalApproximation(x float64, N int) (p int, q int) {
	sign := 1
	if x < 0 {
		x = -x
		sign = -1
	}

	// x ≈ p/q

	Nf := float64(N)
	if x < 0.5/Nf {
		return 0, sign
	} else if x > Nf-0.5 {
		return sign * N, 1
	}

	maxDenom := N
	if x > 1 {
		// we need round(x*maxDenom) <= N
		// i.e. x * maxDenom < N+0.5
		maxDenom = int(math.Floor((Nf + 0.5) / x))
	}
	bestDist := math.Inf(1)
	bestDenom := 0
	bestNumerator := 0
	for denom := 1; denom <= maxDenom; denom++ {
		numerator := int(math.Round(x * float64(denom)))
		if numerator > N {
			continue
		}
		y := float64(numerator) / float64(denom)
		dist := math.Abs(x - y)
		if dist < bestDist {
			bestDist = dist
			bestDenom = denom
			bestNumerator = numerator
		}
	}
	return sign * bestNumerator, bestDenom
}
