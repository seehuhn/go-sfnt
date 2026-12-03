// Copyright 2023 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"fmt"
	"slices"
	"strings"

	"seehuhn.de/go/postscript/type1/names"

	"seehuhn.de/go/sfnt/cff"
	"seehuhn.de/go/sfnt/glyf"
	"seehuhn.de/go/sfnt/glyph"
	"seehuhn.de/go/sfnt/opentype/gtab"
	"seehuhn.de/go/sfnt/post"
)

// EnsureGlyphNames makes sure that all glyphs in the font have a name.
// If all names are present, the function does nothing.
// Otherwise, the function tries to infer the missing glyph names from
// the "cmap" and "gsub" tables.
func (f *Font) EnsureGlyphNames() {
	glyphNames := f.MakeGlyphNames()

	switch f := f.Outlines.(type) {
	case *cff.Outlines:
		for gid := range f.Glyphs {
			f.SetGlyphName(glyph.ID(gid), glyphNames[gid])
		}
	case *cff.OutlinesCFF2:
		f.Names = glyphNames
	case *glyf.Outlines:
		f.Names = glyphNames
	default:
		panic("unexpected font type")
	}
}

// MakeGlyphNames returns a list of glyph names which can be used for the font.
// The names are distinct, and each is a valid glyph name as described at
// [post.IsValidGlyphName].  Existing names are kept where they meet these
// conditions.  The remaining names are inferred from the "cmap" and "GSUB"
// tables where possible.
func (f *Font) MakeGlyphNames() []string {
	glyphNames := make([]string, f.NumGlyphs())
	switch f := f.Outlines.(type) {
	case *cff.Outlines:
		for gid, g := range f.Glyphs {
			glyphNames[gid] = g.Name
		}
	case *cff.OutlinesCFF2:
		if len(f.Names) == len(f.Glyphs) {
			copy(glyphNames, f.Names)
		}
	case *glyf.Outlines:
		if len(f.Names) == len(f.Glyphs) {
			copy(glyphNames, f.Names)
		}
	default:
		panic("unexpected font type")
	}
	glyphNames[0] = ".notdef"

	used := make(map[string]bool)
	for gid, name := range glyphNames {
		if used[name] || !post.IsValidGlyphName(name) {
			glyphNames[gid] = ""
		} else {
			used[name] = true
		}
	}

	complete := !slices.Contains(glyphNames, "")
	if complete {
		return glyphNames
	}

	// The cmap and GSUB tables of a malformed font can refer to glyphs which
	// do not exist; such glyphs are skipped.
	inRange := func(gid glyph.ID) bool {
		return int(gid) < len(glyphNames)
	}

	if cmap, _ := f.CMapTable.GetBest(); cmap != nil {
		a, b := cmap.CodeRange()
		for r := a; r <= b; r++ {
			gid := cmap.Lookup(r)
			if !inRange(gid) || glyphNames[gid] != "" {
				// This includes the case of unmapped runes (gid == 0).
				continue
			}
			name := names.FromUnicode(string(r))
			if !used[name] {
				glyphNames[gid] = name
				used[name] = true
			}
		}
	}

	if f.Gsub != nil {
		for _, lookup := range f.Gsub.LookupList {
			for _, subtable := range lookup.Subtables {
				switch subtable := subtable.(type) {
				case *gtab.Gsub1_1:
					for _, origGid := range subtable.Cov.Glyphs() {
						newGid := origGid + subtable.Delta
						if !inRange(origGid) || !inRange(newGid) {
							continue
						}
						if glyphNames[origGid] == "" || glyphNames[newGid] != "" {
							continue
						}
						glyphNames[newGid] = makeVariant(used, glyphNames[origGid])
					}
				case *gtab.Gsub1_2:
					for _, origGid := range subtable.Cov.Glyphs() {
						idx := subtable.Cov[origGid]
						newGid := subtable.SubstituteGlyphIDs[idx]
						if !inRange(origGid) || !inRange(newGid) {
							continue
						}
						if glyphNames[origGid] == "" || glyphNames[newGid] != "" {
							continue
						}
						glyphNames[newGid] = makeVariant(used, glyphNames[origGid])
					}
				case *gtab.Gsub3_1:
					for _, origGid := range subtable.Cov.Glyphs() {
						idx := subtable.Cov[origGid]
						if !inRange(origGid) || glyphNames[origGid] == "" {
							continue
						}
						for _, newGid := range subtable.Alternates[idx] {
							if !inRange(newGid) {
								continue
							}
							if glyphNames[newGid] == "" {
								glyphNames[newGid] = makeVariant(used, glyphNames[origGid])
							}
						}
					}
				case *gtab.Gsub4_1:
					var nn []string
					for _, origGid := range subtable.Cov.Glyphs() {
						idx := subtable.Cov[origGid]
						if !inRange(origGid) {
							continue
						}
						name := glyphNames[origGid]
						if name == "" {
							continue
						}
						nn = append(nn[:0], name)
					replLoop:
						for _, lig := range subtable.Repl[idx] {
							if !inRange(lig.Out) || glyphNames[lig.Out] != "" {
								continue
							}
							nn = nn[:1]
							for _, gid := range lig.In {
								if !inRange(gid) {
									continue replLoop
								}
								if name := glyphNames[gid]; name != "" {
									nn = append(nn, name)
								} else {
									continue replLoop
								}
							}
							newName := strings.Join(nn, "_")
							glyphNames[lig.Out] = makeVariant(used, newName)
						}
					}
				}
			}
		}
	}

	k := 1
	for i, name := range glyphNames {
		if name != "" {
			continue
		}
		for {
			name := fmt.Sprintf("orn%03d", k)
			k++
			if !used[name] {
				used[name] = true
				glyphNames[i] = name
				break
			}
		}
	}
	return glyphNames
}

// makeVariant returns an unused glyph name derived from basename, and marks
// it as used.  The result is empty if no valid name can be formed.
func makeVariant(used map[string]bool, basename string) string {
	try := 0
	name := basename
	for used[name] {
		try++
		name = fmt.Sprintf("%s.%d", basename, try)
	}
	if !post.IsValidGlyphName(name) {
		return ""
	}
	used[name] = true
	return name
}
