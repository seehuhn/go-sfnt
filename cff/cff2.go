// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package cff

import (
	"iter"
	"slices"

	"seehuhn.de/go/geom/matrix"
	"seehuhn.de/go/geom/path"
	"seehuhn.de/go/geom/rect"
	"seehuhn.de/go/geom/vec"
	"seehuhn.de/go/postscript/type1"

	"seehuhn.de/go/sfnt/glyph"
	"seehuhn.de/go/sfnt/variation"
)

// Blend is a blendable number: a default value plus one delta per region of
// the item variation data subtable selected by the effective vsindex.
//
// Values are stored in absolute coordinates with absolute deltas.  The
// charstring decoder converts relative charstring operands into absolute
// positions by prefix-summing Default and each Deltas[i] independently;
// blending is linear, so this is exact.  The Deltas slice is aligned to the
// region list of the ItemVariationData subtable selected by the glyph's or
// dict's VSIndex, not the global region list.
type Blend struct {
	Default float64
	Deltas  []float64 // nil == does not vary
}

// At returns the blended value for the given per-region scalars.
//
// A length mismatch between scalars and Deltas is tolerated: only the common
// prefix contributes.
func (b Blend) At(scalars []float64) float64 {
	v := b.Default
	n := min(len(scalars), len(b.Deltas))
	for i := range n {
		v += scalars[i] * b.Deltas[i]
	}
	return v
}

// GlyphOpCFF2 mirrors GlyphOp with blendable arguments.
type GlyphOpCFF2 struct {
	Op   GlyphOpType // reuse OpMoveTo/OpLineTo/OpCurveTo/OpHintMask/OpCntrMask
	Args []Blend
}

// GlyphCFF2 is one glyph of a CFF2 font.  Glyphs have no charstring width;
// widths live in OutlinesCFF2.Widths (from hmtx).
type GlyphCFF2 struct {
	Cmds    []GlyphOpCFF2
	HStem   []Blend // blended stem edges, absolute positions
	VStem   []Blend
	VSIndex int // effective item variation data subtable index
}

// PrivateCFF2 holds a CFF2 private dict with blendable values.
//
// Each entry is a value at the default instance plus one delta per active
// variation region.  Only BlueValues, OtherBlues, StdHW, StdVW, StemSnapH and
// StemSnapV may carry deltas; the remaining entries are the same for every
// instance, and the writer refuses deltas on them.
//
// The alignment zone arrays hold an even number of values, taken in pairs
// whose first value does not exceed the second, at most seven pairs for
// BlueValues and FamilyBlues and five for OtherBlues and FamilyOtherBlues.
// The stem snap arrays hold at most twelve values each.  A zero BlueScale
// stands for the default, so that a dict left at its zero value can be
// written.
type PrivateCFF2 struct {
	BlueValues, OtherBlues, FamilyBlues, FamilyOtherBlues []Blend
	BlueScale, BlueShift, BlueFuzz                        Blend
	StdHW, StdVW                                          Blend
	StemSnapH, StemSnapV                                  []Blend
	LanguageGroup                                         int32
	ExpansionFactor                                       Blend
	VSIndex                                               int // dict-level vsindex (op 22), default 0
}

// newPrivateCFF2 returns a CFF2 private dict initialised with the spec default
// values for the scalar blend entries.
func newPrivateCFF2() *PrivateCFF2 {
	return &PrivateCFF2{
		BlueScale:       Blend{Default: type1.DefaultBlueScale},
		BlueShift:       Blend{Default: type1.DefaultBlueShift},
		BlueFuzz:        Blend{Default: type1.DefaultBlueFuzz},
		ExpansionFactor: Blend{Default: defaultExpansionFactor},
	}
}

// OutlinesCFF2 stores the glyph data of a CFF2 font.
type OutlinesCFF2 struct {
	// Glyphs contains the glyph outlines of the font, indexed by glyph ID.
	// All entries must be non-nil.
	Glyphs []*GlyphCFF2

	// Names, if non-nil, contains the glyph names.  The slice then has one
	// entry per glyph; an empty string denotes a glyph with no name.  The
	// other entries must be valid glyph names, as described at
	// [seehuhn.de/go/sfnt/post.IsValidGlyphName], and only glyph 0 may be
	// named ".notdef".  CFF2 itself stores no names; they are kept in the
	// "post" table of the enclosing OpenType font.
	Names []string

	Widths       []float64      // advance widths in design units, from hmtx; may be nil
	Private      []*PrivateCFF2 // one per Font DICT; len >= 1
	FDSelect     FDSelectFn
	FontMatrices []matrix.Matrix               // per-FD matrices (identity where absent)
	VarStore     *variation.ItemVariationStore // nil for a non-variable CFF2 font
}

// FontCFF2 pairs CFF2 outlines with the top-DICT font matrix.
type FontCFF2 struct {
	FontMatrix matrix.Matrix
	*OutlinesCFF2
}

// NumGlyphs returns the number of glyphs in the font.
func (o *OutlinesCFF2) NumGlyphs() int {
	return len(o.Glyphs)
}

// Path returns the glyph outline as a path.Path iterator, rendering the
// default instance (using each argument's Default value only).
func (o *OutlinesCFF2) Path(gid glyph.ID) path.Path {
	return o.Glyphs[gid].Path()
}

// Path returns the default-instance glyph outline as a path.Path iterator,
// converting the CFF2 glyph commands (including Bézier control points) to path
// commands using each argument's Default value only.
func (g *GlyphCFF2) Path() path.Path {
	return func(yield func(path.Command, []vec.Vec2) bool) {
		var buf [3]vec.Vec2
		hasSubpath := false // a drawing command has opened a sub-path

		for _, cmd := range g.Cmds {
			switch cmd.Op {
			case OpMoveTo:
				if len(cmd.Args) >= 2 {
					// in CFF, MoveTo implicitly closes the previous subpath
					if hasSubpath {
						if !yield(path.CmdClose, nil) {
							return
						}
					}
					buf[0] = vec.Vec2{X: cmd.Args[0].Default, Y: cmd.Args[1].Default}
					if !yield(path.CmdMoveTo, buf[:1]) {
						return
					}
					hasSubpath = false
				}
			case OpLineTo:
				if len(cmd.Args) >= 2 {
					buf[0] = vec.Vec2{X: cmd.Args[0].Default, Y: cmd.Args[1].Default}
					if !yield(path.CmdLineTo, buf[:1]) {
						return
					}
					hasSubpath = true
				}
			case OpCurveTo:
				if len(cmd.Args) >= 6 {
					buf[0] = vec.Vec2{X: cmd.Args[0].Default, Y: cmd.Args[1].Default} // control point 1
					buf[1] = vec.Vec2{X: cmd.Args[2].Default, Y: cmd.Args[3].Default} // control point 2
					buf[2] = vec.Vec2{X: cmd.Args[4].Default, Y: cmd.Args[5].Default} // end point
					if !yield(path.CmdCubeTo, buf[:3]) {
						return
					}
					hasSubpath = true
				}
			}
		}

		// close the final subpath
		if hasSubpath {
			if !yield(path.CmdClose, nil) {
				return
			}
		}
	}
}

// GlyphBBox computes the bounding box of the default-instance glyph, after the
// matrix M has been applied to the glyph outline.  M must already include the
// per-FD font matrix; use [OutlinesCFF2.GlyphMatrix] to compose it.
//
// For a glyph which draws nothing, the zero rectangle is returned.
func (o *OutlinesCFF2) GlyphBBox(M matrix.Matrix, gid glyph.ID) rect.Rect {
	bbox, _ := o.Path(gid).Transform([6]float64(M)).TightBBox()
	return bbox
}

// GlyphBBoxPDF computes the bounding box of the default-instance glyph in PDF
// glyph space units (1/1000th of a text space unit).  The font matrix M is
// applied to the glyph outline.
//
// For a glyph which draws nothing, the zero rectangle is returned.
func (o *OutlinesCFF2) GlyphBBoxPDF(M matrix.Matrix, gid glyph.ID) (bbox rect.Rect) {
	M = o.GlyphMatrix(M, gid).Mul(matrix.Scale(1000, 1000))
	return o.GlyphBBox(M, gid)
}

// GlyphMatrix returns the effective font matrix for the given glyph, composing
// any per-FD matrix with the supplied top-level font matrix.  When the
// selected FD has no per-FD matrix, the top matrix is returned unchanged.
func (o *OutlinesCFF2) GlyphMatrix(top matrix.Matrix, gid glyph.ID) matrix.Matrix {
	fd := 0
	if o.FDSelect != nil {
		fd = o.FDSelect(gid)
	}
	return o.FDMatrix(fd, top)
}

// FDMatrix returns the effective font matrix for FD index fd, composing the
// per-FD matrix with the supplied top-level font matrix.  If the font has no
// per-FD matrix for fd, the top matrix is returned unchanged.
func (o *OutlinesCFF2) FDMatrix(fd int, top matrix.Matrix) matrix.Matrix {
	if fd >= 0 && fd < len(o.FontMatrices) {
		return o.FontMatrices[fd].Mul(top)
	}
	return top
}

// GlyphAdvanceScale returns the scalar factor that converts a glyph's CFF2
// design-unit advance width to text space units.  It accounts for any per-FD
// font matrix as well as shear in the supplied top-level matrix.
//
// Multiply by 1000 to obtain PDF glyph space units.
func (o *OutlinesCFF2) GlyphAdvanceScale(top matrix.Matrix, gid glyph.ID) float64 {
	return advanceScale(o.GlyphMatrix(top, gid))
}

// Clone returns a copy of the font which can be modified without changing the
// original.  The font matrix is copied and the outlines are cloned; see
// [OutlinesCFF2.Clone] for what the copy shares with the font it was made
// from.
func (f *FontCFF2) Clone() *FontCFF2 {
	return &FontCFF2{
		FontMatrix:   f.FontMatrix,
		OutlinesCFF2: f.OutlinesCFF2.Clone(),
	}
}

// Clone returns a copy of the outlines which can be re-encoded without
// changing the original.
//
// The slices are copied, but the glyphs and private dictionaries they point to
// are shared, as is the item variation store.
func (o *OutlinesCFF2) Clone() *OutlinesCFF2 {
	other := *o
	other.Glyphs = slices.Clone(o.Glyphs)
	other.Names = slices.Clone(o.Names)
	other.Widths = slices.Clone(o.Widths)
	other.Private = slices.Clone(o.Private)
	other.FontMatrices = slices.Clone(o.FontMatrices)
	return &other
}

// ClearRegionDeltas sets to zero all deltas of all values which belong to a
// region r of VarStore with removed[r] true.  The slice removed has one entry
// per region of VarStore.
func (o *OutlinesCFF2) ClearRegionDeltas(removed []bool) {
	if len(o.VarStore.Data) == 0 {
		// no value has deltas, and the vsindex 0 selects no subtable
		return
	}
	zero := func(vsindex int, blends iter.Seq[Blend]) {
		indexes := o.VarStore.Data[vsindex].RegionIndexes
		for b := range blends {
			if b.Deltas == nil {
				continue
			}
			for col, ri := range indexes {
				if removed[ri] {
					b.Deltas[col] = 0
				}
			}
		}
	}
	for _, g := range o.Glyphs {
		zero(g.VSIndex, func(yield func(Blend) bool) {
			for _, s := range [][]Blend{g.HStem, g.VStem} {
				for _, b := range s {
					if !yield(b) {
						return
					}
				}
			}
			for _, cmd := range g.Cmds {
				for _, b := range cmd.Args {
					if !yield(b) {
						return
					}
				}
			}
		})
	}
	for _, p := range o.Private {
		zero(p.VSIndex, privateBlendsCFF2(p))
	}
}
