// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package cff

import (
	"seehuhn.de/go/geom/matrix"

	"seehuhn.de/go/postscript/cid"
	"seehuhn.de/go/postscript/type1"

	"seehuhn.de/go/sfnt/glyph"
	"seehuhn.de/go/sfnt/variation"
)

// Instance collapses all blends at the given normalized coordinates and
// returns static CFF outlines.
//
// If o.Names holds a valid set of glyph names and the font has a single
// Font DICT with an identity font matrix, the result is a name-keyed font
// carrying the glyph names.  The names are valid if there is one per glyph,
// the first is ".notdef", and they are non-empty and pairwise distinct.
// Otherwise the result is CID-keyed, using the Adobe-Identity-0 character
// collection with an identity GIDToCID map, so that a composite embedder can
// consume it natively as CIDFontType0C.
//
// widths supplies per-glyph advance widths in design units; a nil slice falls
// back to o.Widths.  Negative widths are clamped to zero, mirroring the CFF
// read convention.
//
// The receiver is left unmodified.
func (o *OutlinesCFF2) Instance(coords []variation.F2Dot14, widths []float64) *Outlines {
	// per-vsindex region-scalar vectors, computed lazily.  scalarsFor(vsi)
	// returns one scalar per region column of IVD subtable vsi, aligned to the
	// Blend.Deltas of every value that selects that subtable.
	var scalarCache map[int][]float64
	scalarsFor := func(vsi int) []float64 {
		if o.VarStore == nil {
			return nil
		}
		if s, ok := scalarCache[vsi]; ok {
			return s
		}
		var s []float64
		if vsi >= 0 && vsi < len(o.VarStore.Data) {
			ivd := o.VarStore.Data[vsi]
			s = make([]float64, len(ivd.RegionIndexes))
			for i, ri := range ivd.RegionIndexes {
				if int(ri) < len(o.VarStore.Regions) {
					s[i] = o.VarStore.Regions[ri].Scalar(coords)
				}
			}
		}
		if scalarCache == nil {
			scalarCache = make(map[int][]float64)
		}
		scalarCache[vsi] = s
		return s
	}

	n := len(o.Glyphs)
	nameKeyed := o.canBeNameKeyed()
	glyphs := make([]*Glyph, n)
	for gid := range o.Glyphs {
		g := o.Glyphs[gid]
		sc := scalarsFor(g.VSIndex)
		ng := &Glyph{
			Cmds:  instanceCmds(g.Cmds, sc),
			HStem: instanceStems(g.HStem, sc),
			VStem: instanceStems(g.VStem, sc),
		}

		var w float64
		if widths != nil {
			if gid < len(widths) {
				w = widths[gid]
			}
		} else if gid < len(o.Widths) {
			w = o.Widths[gid]
		}
		if w < 0 {
			w = 0
		}
		ng.Width = w
		if nameKeyed {
			ng.Name = o.Names[gid]
		}

		glyphs[gid] = ng
	}

	private := make([]*type1.PrivateDict, len(o.Private))
	for i, p := range o.Private {
		private[i] = instancePrivateDict(p, scalarsFor(privateVSIndex(p)))
	}

	if nameKeyed {
		return &Outlines{
			Glyphs:   glyphs,
			Private:  private,
			FDSelect: func(glyph.ID) int { return 0 },
		}
	}

	fdSelect := o.FDSelect
	if fdSelect == nil {
		fdSelect = func(glyph.ID) int { return 0 }
	}

	gidToCID := make([]cid.CID, n)
	for i := range gidToCID {
		gidToCID[i] = cid.CID(i)
	}

	fontMatrices := make([]matrix.Matrix, len(private))
	for i := range fontMatrices {
		if i < len(o.FontMatrices) {
			fontMatrices[i] = o.FontMatrices[i]
		} else {
			fontMatrices[i] = matrix.Identity
		}
	}

	return &Outlines{
		Glyphs:       glyphs,
		Private:      private,
		FDSelect:     fdSelect,
		ROS:          &cid.SystemInfo{Registry: "Adobe", Ordering: "Identity", Supplement: 0},
		GIDToCID:     gidToCID,
		FontMatrices: fontMatrices,
	}
}

// canBeNameKeyed reports whether the glyph names allow the instance to be
// represented as a name-keyed CFF font.
func (o *OutlinesCFF2) canBeNameKeyed() bool {
	n := len(o.Glyphs)
	if o.Names == nil || len(o.Names) != n || n == 0 || o.Names[0] != ".notdef" {
		return false
	}
	if len(o.Private) != 1 {
		return false
	}
	if len(o.FontMatrices) > 0 && o.FontMatrices[0] != matrix.Identity {
		return false
	}
	seen := make(map[string]bool, n)
	for _, name := range o.Names {
		if name == "" || seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}

// privateVSIndex returns the dict-level vsindex of p, or 0 when p is nil.
func privateVSIndex(p *PrivateCFF2) int {
	if p == nil {
		return 0
	}
	return p.VSIndex
}

// instanceCmds evaluates the drawing commands of a CFF2 glyph at scalars,
// producing static CFF1 commands.  Hintmask/cntrmask operands are raw mask
// bytes and are copied verbatim; all other operands are blended and clamped to
// the 16.16 value domain.
func instanceCmds(cmds []GlyphOpCFF2, scalars []float64) []GlyphOp {
	if len(cmds) == 0 {
		return nil
	}
	res := make([]GlyphOp, len(cmds))
	for i, cmd := range cmds {
		out := GlyphOp{Op: cmd.Op, Args: make([]float64, len(cmd.Args))}
		switch cmd.Op {
		case OpHintMask, OpCntrMask:
			for j, a := range cmd.Args {
				out.Args[j] = a.Default
			}
		default:
			for j, a := range cmd.Args {
				out.Args[j] = fix(a.At(scalars))
			}
		}
		res[i] = out
	}
	return res
}

// instanceStems evaluates blended stem edges at scalars.  Stems are stored as
// edge pairs; a pair whose second edge precedes the first after evaluation is
// swapped so the instanced stem stays valid.  The list length and order are
// otherwise preserved, so the hintmask bit numbering (which depends on the
// stem count) survives unchanged.
func instanceStems(stems []Blend, scalars []float64) []float64 {
	if len(stems) == 0 {
		return nil
	}
	res := make([]float64, len(stems))
	for i, s := range stems {
		res[i] = fix(s.At(scalars))
	}
	for i := 0; i+1 < len(res); i += 2 {
		if res[i+1] < res[i] {
			res[i], res[i+1] = res[i+1], res[i]
		}
	}
	return res
}

// instancePrivateDict evaluates a CFF2 private dict at scalars into a static
// Type 1 private dict.
//
// type1.PrivateDict has no fields for the CFF2 FamilyBlues, FamilyOtherBlues,
// StemSnapH/V, LanguageGroup or ExpansionFactor entries, so those values are
// dropped, mirroring the Type 1 multiple-master conversion.  ForceBold is
// absent in CFF2 and left false.
func instancePrivateDict(p *PrivateCFF2, scalars []float64) *type1.PrivateDict {
	if p == nil {
		return &type1.PrivateDict{}
	}
	res := &type1.PrivateDict{
		BlueValues: instanceBlueArray(p.BlueValues, scalars),
		OtherBlues: instanceBlueArray(p.OtherBlues, scalars),
		BlueScale:  p.BlueScale.At(scalars),
		BlueShift:  p.BlueShift.At(scalars),
		BlueFuzz:   p.BlueFuzz.At(scalars),
		StdHW:      p.StdHW.At(scalars),
		StdVW:      p.StdVW.At(scalars),
	}
	// A blendable operand is constrained at each instance rather than in the
	// stored value, so the repair belongs here, where the blend becomes the
	// scalar the CFF writer will emit.
	res.Repair()
	return res
}

// instanceBlueArray evaluates a list of blended blue-zone edges at scalars.
// The order is preserved.
func instanceBlueArray(vals []Blend, scalars []float64) []float64 {
	if len(vals) == 0 {
		return nil
	}
	res := make([]float64, len(vals))
	for i, v := range vals {
		res[i] = v.At(scalars)
	}
	return res
}
