// Copyright 2026 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package sfnt_test

import (
	"bytes"
	"testing"

	"github.com/google/go-cmp/cmp"

	"seehuhn.de/go/sfnt"
	"seehuhn.de/go/sfnt/internal/debug"
	"seehuhn.de/go/sfnt/name"
)

func TestSetNames(t *testing.T) {
	for _, tc := range []struct {
		style                 string
		bold, italic, oblique bool
		want                  instanceNames
		regular               bool
	}{
		{
			style:   "Regular",
			want:    instanceNames{Family: "Quire Sans", Subfamily: "Regular", Full: "Quire Sans"},
			regular: true,
		},
		{
			style: "Bold Italic", bold: true, italic: true,
			want: instanceNames{Family: "Quire Sans", Subfamily: "Bold Italic", Full: "Quire Sans Bold Italic"},
		},
		// the other words of the style move into the four-style family, and
		// the font is not the regular style
		{
			style: "Light Narrow",
			want: instanceNames{
				Family: "Quire Sans Light Narrow", Subfamily: "Regular", Full: "Quire Sans Light Narrow",
				TypoFamily: "Quire Sans", TypoSubfamily: "Light Narrow",
			},
		},
		// the style gains the styles which the flags claim
		{
			style: "Narrow", bold: true, italic: true,
			want: instanceNames{
				Family: "Quire Sans Narrow", Subfamily: "Bold Italic", Full: "Quire Sans Bold Narrow Italic",
				TypoFamily: "Quire Sans", TypoSubfamily: "Bold Narrow Italic",
			},
		},
		{
			style: "Regular", bold: true,
			want: instanceNames{Family: "Quire Sans", Subfamily: "Bold", Full: "Quire Sans Bold"},
		},
		// an oblique style is italic in the four-style model
		{
			style: "Oblique", italic: true,
			want: instanceNames{
				Family: "Quire Sans", Subfamily: "Italic", Full: "Quire Sans Oblique",
				TypoSubfamily: "Oblique",
			},
		},
		// an oblique font gains "Oblique", not "Italic"
		{
			style: "Condensed", italic: true, oblique: true,
			want: instanceNames{
				Family: "Quire Sans Condensed", Subfamily: "Italic", Full: "Quire Sans Condensed Oblique",
				TypoFamily: "Quire Sans", TypoSubfamily: "Condensed Oblique",
			},
		},
		// without a style, only the family is known
		{
			style: "", bold: true,
			want: instanceNames{Family: "Quire Sans"},
		},
	} {
		f := &sfnt.Font{
			IsBold:    tc.bold,
			IsItalic:  tc.italic,
			IsOblique: tc.oblique,
			IsRegular: !tc.regular,
			Names: name.English(name.Table{
				Family:               "Old",
				Subfamily:            "Old",
				FullName:             "Old",
				TypographicFamily:    "Old",
				TypographicSubfamily: "Old",
				WWSFamily:            "Old",
				WWSSubfamily:         "Old",
			}),
		}
		f.SetNames("Quire Sans", tc.style)
		if diff := cmp.Diff(tc.want, namesOf(f)); diff != "" {
			t.Errorf("%q: names (-want +got):\n%s", tc.style, diff)
		}
		if f.IsRegular != tc.regular {
			t.Errorf("%q: IsRegular = %t, want %t", tc.style, f.IsRegular, tc.regular)
		}
	}
}

// The names set by SetNames survive a write-read cycle.
func TestSetNamesWriteRead(t *testing.T) {
	f := debug.MakeSimpleFont()
	f.IsBold = false
	f.IsItalic = false
	f.SetNames("Quire Sans", "Light Narrow")

	buf := &bytes.Buffer{}
	if _, err := f.Write(buf); err != nil {
		t.Fatal(err)
	}
	g := readBack(t, buf.Bytes())
	if diff := cmp.Diff(namesOf(f), namesOf(g)); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}
}
