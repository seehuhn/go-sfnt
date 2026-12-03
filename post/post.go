// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

// Package post reads and writes "post" tables.
// https://docs.microsoft.com/en-us/typography/opentype/spec/post
package post

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"seehuhn.de/go/membudget"
	"seehuhn.de/go/postscript/funit"

	"seehuhn.de/go/sfnt/parser"
)

// Info contains information from the "post" table.
type Info struct {
	ItalicAngle        float64     // Italic angle in degrees
	UnderlinePosition  funit.Int16 // Underline position (negative)
	UnderlineThickness funit.Int16 // Underline thickness
	IsFixedPitch       bool

	// Names, if non-nil, holds the glyph names, indexed by glyph ID.  Each
	// entry is either a valid glyph name, as described at
	// [IsValidGlyphName], or the empty string for a glyph without a name.
	// The name of glyph 0 is normally ".notdef".  No other glyph is named
	// ".notdef", since this name is how the table marks a glyph without a
	// name.
	Names []string
}

// Read reads the "post" table from r.  Allocations are charged against budget.
// The slice in the .Names field in the returned structure, if non-nil,
// must not be modified.
// The function may read r beyond the end of the table.
//
// A glyph other than glyph 0 which the table names ".notdef", or whose name
// is not a valid glyph name, reads as a glyph without a name.  Glyph 0 reads
// as ".notdef" if its name is not a valid glyph name.
func Read(r parser.ReadSeekSizer, budget *membudget.Budget) (*Info, error) {
	p := parser.New(r, budget)

	post := &postEnc{}
	if err := binary.Read(p, binary.BigEndian, post); err != nil {
		return nil, err
	}

	info := &Info{
		ItalicAngle:        float64(post.ItalicAngle) / 65536,
		UnderlinePosition:  post.UnderlinePosition,
		UnderlineThickness: post.UnderlineThickness,
		IsFixedPitch:       post.IsFixedPitch != 0,
	}

	switch post.Version {
	case 0x00010000:
		info.Names = macGlyphNames

	case 0x00020000:
		glyphNameIndex, err := p.ReadUint16Slice()
		if err != nil {
			return nil, err
		}
		numGlyphs := len(glyphNameIndex)

		var names []string

		info.Names, err = p.Budget.AllocSlice[string](numGlyphs)
		if err != nil {
			return nil, err
		}
		nMac := len(macGlyphNames)
		for i, idx := range glyphNameIndex {
			idx := int(idx)
			if idx < nMac {
				info.Names[i] = macGlyphNames[idx]
			} else {
				idx -= nMac
				for len(names) <= idx {
					l, err := p.ReadUint8()
					if err != nil {
						return nil, err
					}
					buf, err := p.ReadBytes(int(l))
					if err != nil {
						return nil, err
					}
					names = append(names, string(buf))
				}
				info.Names[i] = names[idx]
			}
			if name := info.Names[i]; name == ".notdef" || !IsValidGlyphName(name) {
				// a nameless glyph 0 is written, and hence read, as ".notdef"
				if i == 0 {
					info.Names[i] = ".notdef"
				} else {
					info.Names[i] = ""
				}
			}
		}

	case 0x00030000:
		// pass

	case 0x00040000:
		// https://developer.apple.com/fonts/TrueType-Reference-Manual/RM06/Chap6post.html
		// pass

	default:
		return nil, &parser.NotSupportedError{
			SubSystem: "sfnt/post",
			Feature:   fmt.Sprintf("table version %08x", post.Version),
		}
	}

	return info, nil
}

// Encode encodes the "post" table.  An error is returned if a glyph name is
// not valid, or if the names do not fit into the table.
func (info *Info) Encode() ([]byte, error) {
	var version uint32
	if info.Names == nil {
		version = 0x00030000
	} else if isMacGlyphOrder(info.Names) {
		version = 0x00010000
	} else {
		version = 0x00020000
	}

	header := &postEnc{
		Version:            version,
		ItalicAngle:        int32(math.Round(info.ItalicAngle * 65536)),
		UnderlinePosition:  info.UnderlinePosition,
		UnderlineThickness: info.UnderlineThickness,
	}
	if info.IsFixedPitch {
		header.IsFixedPitch = 1
	}
	buf := new(bytes.Buffer)
	_ = binary.Write(buf, binary.BigEndian, header)

	if version == 0x00020000 {
		numGlyphs := len(info.Names)
		if numGlyphs > math.MaxUint16 {
			return nil, fmt.Errorf("post: too many glyphs (%d)", numGlyphs)
		}
		buf.Write([]byte{byte(numGlyphs >> 8), byte(numGlyphs)})

		// the empty name is written as .notdef, index 0
		index := make(map[string]int, len(macGlyphNames)+1)
		for i, name := range macGlyphNames {
			index[name] = i
		}
		index[""] = 0

		var stringData []byte
		numStrings := 0
		for i, name := range info.Names {
			if i > 0 && name == ".notdef" {
				return nil, fmt.Errorf("post: glyph %d named .notdef", i)
			}
			idx, ok := index[name]
			if !ok {
				if !IsValidGlyphName(name) {
					return nil, fmt.Errorf("post: invalid glyph name %q", name)
				}
				idx = len(macGlyphNames) + numStrings
				if idx > math.MaxUint16 {
					return nil, errTooManyNames
				}
				index[name] = idx
				stringData = append(stringData, byte(len(name)))
				stringData = append(stringData, name...)
				numStrings++
			}
			buf.Write([]byte{byte(idx >> 8), byte(idx)})
		}
		buf.Write(stringData)
	}

	return buf.Bytes(), nil
}

var errTooManyNames = errors.New("post: too many distinct glyph names")

// maxGlyphNameLength is the maximum length of a glyph name.
const maxGlyphNameLength = 63

// IsValidGlyphName reports whether s can be stored as a glyph name in a
// "post" table: a non-empty string of at most 63 characters from the set
// A-Z, a-z, 0-9, "." and "_".
func IsValidGlyphName(s string) bool {
	if len(s) == 0 || len(s) > maxGlyphNameLength {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '.' || c == '_') {
			return false
		}
	}
	return true
}

type postEnc struct {
	Version            uint32
	ItalicAngle        int32
	UnderlinePosition  funit.Int16
	UnderlineThickness funit.Int16
	IsFixedPitch       uint32
	MinMemType42       uint32
	MaxMemType42       uint32
	MinMemType1        uint32
	MaxMemType1        uint32
}
