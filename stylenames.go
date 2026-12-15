// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt

import (
	"slices"
	"strings"
)

// SetNames sets the family and style names of the font from the name of its
// typographic family and its style name, for example "Quire Sans" and
// "Semibold Italic".  The flags IsBold, IsItalic and IsOblique must already
// describe the font.
//
// The style name gains "Bold" if IsBold is set and it lacks "Bold", gains
// "Oblique" if IsOblique is set, or else "Italic" if IsItalic is set, where
// it has neither "Italic" nor "Oblique", and loses "Regular" if it has
// several words.
// Family and Subfamily follow the four-style model:
// Subfamily is "Regular", "Bold", "Italic" or "Bold Italic", agreeing with the
// flags, and the other words of the style name join the family name.
// FullName combines the family and the style name, leaving out a style
// of "Regular".  The typographic names hold the family and the style name,
// where these differ from the four-style names.  IsRegular is set if and only
// if the style name is "Regular".  The WWS names are cleared.
//
// If style is empty, only the family name is set, and IsRegular is cleared.
//
// SetNames replaces the family and style names in all languages with
// a Windows en-US record.  Other localized strings are retained.
// The PostScript name, the "STAT" table and the WWS flag are left unchanged.
func (f *Font) SetNames(family, style string) {
	for _, t := range f.Names.All() {
		t.Family, t.Subfamily, t.FullName, t.MacFullName = "", "", "", ""
		t.TypographicFamily, t.TypographicSubfamily = "", ""
		t.WWSFamily, t.WWSSubfamily = "", ""
	}
	names := f.Names.Windows.GetOrCreate("en-US")
	names.Family = family
	f.IsRegular = false
	if style == "" {
		return
	}

	// the style name mentions every style which the flags claim
	words := strings.Fields(style)
	if f.IsBold && !slices.Contains(words, "Bold") {
		words = append([]string{"Bold"}, words...)
	}
	if f.IsItalic && !slices.Contains(words, "Italic") && !slices.Contains(words, "Oblique") {
		if f.IsOblique {
			words = append(words, "Oblique")
		} else {
			words = append(words, "Italic")
		}
	}
	if len(words) > 1 {
		words = slices.DeleteFunc(words, func(w string) bool { return w == "Regular" })
	}
	style = strings.Join(words, " ")

	var rest []string
	for _, word := range words {
		switch {
		case word == "Regular":
		case word == "Bold" && f.IsBold:
		case (word == "Italic" || word == "Oblique") && f.IsItalic:
		default:
			rest = append(rest, word)
		}
	}
	switch {
	case f.IsBold && f.IsItalic:
		names.Subfamily = "Bold Italic"
	case f.IsBold:
		names.Subfamily = "Bold"
	case f.IsItalic:
		names.Subfamily = "Italic"
	default:
		names.Subfamily = "Regular"
		// a style such as "Light" is not the regular style, even though
		// its four-style subfamily is "Regular"
		f.IsRegular = len(rest) == 0
	}
	if len(rest) > 0 {
		names.Family = fullName(family, strings.Join(rest, " "))
	}
	names.FullName = fullName(family, style)

	if family != names.Family {
		names.TypographicFamily = family
	}
	if style != names.Subfamily {
		names.TypographicSubfamily = style
	}
}

// styleName returns the style name of the font within its typographic family.
func (f *Font) styleName() string {
	names := f.Names.Choose()
	if names.TypographicSubfamily != "" {
		return names.TypographicSubfamily
	}
	return names.Subfamily
}

// fullName builds the full name of a font from its family and style names.  A
// style of "Regular" tells the reader nothing the family name does not already
// say, so it is left out.
func fullName(family, subfamily string) string {
	if family == "" {
		return subfamily
	}
	if subfamily == "" || subfamily == "Regular" {
		return family
	}
	return family + " " + subfamily
}
