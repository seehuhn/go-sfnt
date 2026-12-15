// Copyright 2023 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

// Font-info shows information about a font file.
package main

import (
	"fmt"
	"log"
	"os"

	"seehuhn.de/go/sfnt"
	"seehuhn.de/go/sfnt/cff"
	"seehuhn.de/go/sfnt/glyf"
)

func main() {
	fileNames := os.Args[1:]
	if len(fileNames) == 0 {
		fmt.Fprintf(os.Stderr, "usage: %s font.ttf font.otf ...\n", os.Args[0])
	}

	for _, fileName := range fileNames {
		fmt.Println(fileName)
		info, err := sfnt.ReadFile(fileName)
		if err != nil {
			log.Fatal(err)
		}

		names := info.Names.Choose()
		fmt.Println("  FamilyName:", names.Family)
		fmt.Println("  Width:", info.Width)
		fmt.Println("  Weight:", info.Weight)
		fmt.Println("  IsItalic:", info.IsItalic)
		fmt.Println("  IsBold:", info.IsBold)
		fmt.Println("  IsRegular:", info.IsRegular)
		fmt.Println("  IsOblique:", info.IsOblique)
		fmt.Println("  IsSerif:", info.IsSerif)
		fmt.Println("  IsScript:", info.IsScript)
		fmt.Println("  Version:", info.Version)
		fmt.Println("  CreationTime:", info.CreationTime)
		fmt.Println("  ModificationTime:", info.ModificationTime)
		if names.Description != "" {
			fmt.Println("  Description:", names.Description)
		}
		if names.SampleText != "" {
			fmt.Println("  SampleText:", names.SampleText)
		}
		if names.Copyright != "" {
			fmt.Println("  Copyright:", names.Copyright)
		}
		if names.Trademark != "" {
			fmt.Println("  Trademark:", names.Trademark)
		}
		if names.License != "" {
			fmt.Println("  License:", names.License)
		}
		if names.LicenseURL != "" {
			fmt.Println("  LicenseURL:", names.LicenseURL)
		}
		fmt.Println("  PermUse:", info.PermUse)
		fmt.Println("  UnitsPerEm:", info.UnitsPerEm)
		fmt.Println("  Ascent:", info.Ascent)
		fmt.Println("  Descent:", info.Descent)
		fmt.Println("  LineGap:", info.LineGap)
		fmt.Println("  CapHeight:", info.CapHeight)
		fmt.Println("  XHeight:", info.XHeight)
		fmt.Println("  ItalicAngle:", info.ItalicAngle)
		fmt.Println("  UnderlinePosition:", info.UnderlinePosition)
		fmt.Println("  UnderlineThickness:", info.UnderlineThickness)

		//
		//		CMap     cmap.Subtable

		switch outlines := info.Outlines.(type) {
		case *cff.Outlines:
			fmt.Println("  Outlines: CFF")
			if outlines.IsCIDKeyed() {
				fmt.Println("  ROS:", outlines.ROS)
			}
		case *glyf.Outlines:
			fmt.Println("  Outlines: TrueType")
		}

		// Gdef * gdef.Table
		// Gsub * gtab.Info
		// Gpos * gtab.Info

		fmt.Println()
	}
}
