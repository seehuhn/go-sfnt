// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

// Package name reads and writes "name" tables.
// These tables contain localized strings associated with a font.
// https://docs.microsoft.com/en-us/typography/opentype/spec/name
package name

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"seehuhn.de/go/membudget"
	"seehuhn.de/go/sfnt/mac"
	"seehuhn.de/go/sfnt/parser"
)

// Info contains information from the "name" table.
type Info struct {
	Mac     Tables
	Windows Tables
}

// Decode extracts information from the "name" table.  Allocations are
// charged against budget.
func Decode(data []byte, budget *membudget.Budget) (*Info, error) {
	if len(data) < 6 {
		return nil, errMalformedNames
	}
	version := uint16(data[0])<<8 | uint16(data[1])
	numRec := int(data[2])<<8 | int(data[3])
	storageOffset := int(data[4])<<8 | int(data[5])

	if version > 1 {
		// all fonts on my laptop use version 0 of the table
		return nil, errMalformedNames
	}

	recBase := 6
	endOfHeader := recBase + 12*numRec
	if endOfHeader > len(data) {
		return nil, errMalformedNames
	}

	numLang := 0
	if version > 0 {
		if endOfHeader+2 > len(data) {
			return nil, errMalformedNames
		}
		numLang = int(data[endOfHeader])<<8 | int(data[endOfHeader+1])
		endOfHeader += 2 + numLang*4
	}
	if storageOffset < endOfHeader || storageOffset > len(data) {
		return nil, errMalformedNames
	}

	macTables := make(map[string]*Table)
	msTables := make(map[string]*Table)

	// Records may share their string storage.  Each stored string is
	// decoded and charged once, so that a table cannot amplify its size by
	// pointing many records at the same bytes.
	type span struct {
		platformID     uint16 // selects the encoding
		offset, length int
	}
	decoded := make(map[span]string)

recLoop:
	for i := range numRec {
		pos := recBase + i*12
		platformID := uint16(data[pos])<<8 | uint16(data[pos+1])
		encodingID := uint16(data[pos+2])<<8 | uint16(data[pos+3])
		languageID := uint16(data[pos+4])<<8 | uint16(data[pos+5])
		nameID := ID(data[pos+6])<<8 | ID(data[pos+7])
		nameLen := int(data[pos+8])<<8 | int(data[pos+9])
		nameOffset := int(data[pos+10])<<8 | int(data[pos+11])

		// We only use records where we understand platformID and languageID.
		var key string
		switch platformID {
		case 1: // Macintosh
			key = appleBCP[languageID]
		case 3: // Windows
			key = msBCP[languageID]
		}
		if key == "" {
			continue
		}

		if storageOffset+nameOffset+nameLen > len(data) {
			return nil, errMalformedNames
		}
		nameBytes := data[storageOffset+nameOffset : storageOffset+nameOffset+nameLen]

		// We ignore encodings we don't understand.
		// TODO(voss): implement some more encodings
		// https://unicode.org/Public/MAPPINGS/VENDORS/APPLE/ReadMe.txt
		if !(platformID == 3 && encodingID == 1) && // Windows, Unicode BMP
			!(platformID == 1 && encodingID == 0) { // Macintosh, Roman
			continue recLoop
		}

		sp := span{platformID, storageOffset + nameOffset, nameLen}
		val, seen := decoded[sp]
		if !seen {
			strLen, strDecode := macRomanLen, macRomanDecode
			if platformID == 3 {
				strLen, strDecode = utf16Len, utf16Decode
			}
			if err := budget.Charge(strLen(nameBytes)); err != nil {
				return nil, err
			}
			if err := budget.Charge(membudget.MapEntryOverhead); err != nil {
				return nil, err
			}
			val = strDecode(nameBytes)
			decoded[sp] = val
		}
		if val == "" {
			continue recLoop
		}

		tables := msTables
		if platformID == 1 {
			tables = macTables
		}
		t := tables[key]
		if t == nil {
			if err := budget.Charge(int(unsafe.Sizeof(Table{})) + membudget.MapEntryOverhead); err != nil {
				return nil, err
			}
			t = &Table{}
			tables[key] = t
		}
		// a record adds at most one entry to t.Extra
		if err := budget.Charge(membudget.MapEntryOverhead); err != nil {
			return nil, err
		}
		t.set(nameID, val)
	}

	res := &Info{
		Mac:     macTables,
		Windows: msTables,
	}

	return res, nil
}

// ErrTooLarge indicates that the names do not fit into a "name" table, whose
// lengths and offsets are 16-bit values.
var ErrTooLarge = errors.New("sfnt/name: names exceed the size of a name table")

// Encode converts a "name" table into its binary form.  If the names do not
// fit into the table, Encode returns [ErrTooLarge].
func (info *Info) Encode(windowsEncodingID uint16) ([]byte, error) {
	type recInfo struct {
		PlatformID uint16
		EncodingID uint16
		LanguageID uint16
		NameID     uint16
		data       []byte
		offset     int
	}
	var records []*recInfo

	// Many records may hold the same string.  Each distinct string is
	// encoded once and its bytes shared, so that the cost of encoding grows
	// with the size of the table written rather than with the number of
	// records.
	macData := make(map[string][]byte) // nil if not representable
	winData := make(map[string][]byte)

	// platform ID 1 (Macintosh)
	for languageID, tag := range appleBCP {
		t := info.Mac[tag]
		if t == nil {
			continue
		}
		for _, nameID := range t.keys() {
			val := t.get(nameID)
			data, seen := macData[val]
			if !seen {
				// A Macintosh record is written in MacRoman, which covers
				// the Latin scripts only.  Where the string needs more than
				// that, the record is left out rather than written with the
				// characters replaced: a reader would take the replacements
				// for the name.
				if mac.CanEncode(val) {
					data = mac.Encode(val)
				}
				macData[val] = data
			}
			if data == nil {
				continue
			}
			rec := &recInfo{
				PlatformID: 1, // Macintosh
				EncodingID: 0, // Roman
				LanguageID: languageID,
				NameID:     uint16(nameID),
				data:       data,
			}
			records = append(records, rec)
		}
	}

	// Platform ID 3 (Windows).
	// Encoding IDs for platform 3 'name' entries must match the encoding IDs
	// used for platform 3 subtables in the 'cmap' table.
	for languageID, tag := range msBCP {
		t := info.Windows[tag]
		if t == nil {
			continue
		}
		for _, nameID := range t.keys() {
			val := t.get(nameID)
			// TODO(voss): implement support for different encodings
			data, seen := winData[val]
			if !seen {
				data = utf16Encode(val)
				winData[val] = data
			}
			rec := &recInfo{
				PlatformID: 3, // Windows
				EncodingID: windowsEncodingID,
				LanguageID: languageID,
				NameID:     uint16(nameID),
				data:       data,
			}
			records = append(records, rec)
		}
	}

	sort.Slice(records, func(i, j int) bool {
		if records[i].PlatformID != records[j].PlatformID {
			return records[i].PlatformID < records[j].PlatformID
		}
		if records[i].EncodingID != records[j].EncodingID {
			return records[i].EncodingID < records[j].EncodingID
		}
		if records[i].LanguageID != records[j].LanguageID {
			return records[i].LanguageID < records[j].LanguageID
		}
		return records[i].NameID < records[j].NameID
	})

	numRec := len(records)
	startOfRecords := 6
	startOfStrings := startOfRecords + numRec*12
	if startOfStrings > 0xFFFF {
		return nil, ErrTooLarge
	}

	// Only the start of a string must lie within reach of a 16-bit offset,
	// so the strings are stored shortest first.  Records with the same
	// string share its storage.
	byLength := slices.Clone(records)
	slices.SortStableFunc(byLength, func(a, b *recInfo) int {
		return len(a.data) - len(b.data)
	})
	var storage []byte
	stored := make(map[string]int)
	for _, rec := range byLength {
		if len(rec.data) > 0xFFFF {
			return nil, ErrTooLarge
		}
		offset, ok := stored[string(rec.data)]
		if !ok {
			offset = len(storage)
			if offset > 0xFFFF {
				return nil, ErrTooLarge
			}
			stored[string(rec.data)] = offset
			storage = append(storage, rec.data...)
		}
		rec.offset = offset
	}

	res := make([]byte, startOfStrings+len(storage))

	res[2] = byte(numRec >> 8)
	res[3] = byte(numRec)
	res[4] = byte(startOfStrings >> 8)
	res[5] = byte(startOfStrings)
	for i := range numRec {
		rec := records[i]
		base := startOfRecords + i*12
		res[base] = byte(rec.PlatformID >> 8)
		res[base+1] = byte(rec.PlatformID)
		res[base+2] = byte(rec.EncodingID >> 8)
		res[base+3] = byte(rec.EncodingID)
		res[base+4] = byte(rec.LanguageID >> 8)
		res[base+5] = byte(rec.LanguageID)
		res[base+6] = byte(rec.NameID >> 8)
		res[base+7] = byte(rec.NameID)
		res[base+8] = byte(len(rec.data) >> 8)
		res[base+9] = byte(len(rec.data))
		res[base+10] = byte(rec.offset >> 8)
		res[base+11] = byte(rec.offset)
	}
	copy(res[startOfStrings:], storage)

	return res, nil
}

func utf16Encode(s string) []byte {
	rr := utf16.Encode([]rune(s))
	res := make([]byte, len(rr)*2)
	for i, r := range rr {
		res[i*2] = byte(r >> 8)
		res[i*2+1] = byte(r)
	}
	return res
}

// utf16Decode decodes a UTF-16BE string.  Unpaired surrogates become
// U+FFFD, and a trailing odd byte is ignored.
func utf16Decode(buf []byte) string {
	var b strings.Builder
	b.Grow(utf16Len(buf))
	for i := 0; i+1 < len(buf); {
		r, n := utf16Rune(buf, i)
		b.WriteRune(r)
		i += n
	}
	return b.String()
}

// utf16Len returns the length in bytes of the UTF-8 form of the UTF-16BE
// string buf, as decoded by utf16Decode.
func utf16Len(buf []byte) int {
	total := 0
	for i := 0; i+1 < len(buf); {
		r, n := utf16Rune(buf, i)
		total += utf8.RuneLen(r)
		i += n
	}
	return total
}

// utf16Rune decodes the UTF-16BE character starting at buf[i], which must be
// followed by at least one more byte.  It returns the character and the
// number of bytes it occupies.
func utf16Rune(buf []byte, i int) (rune, int) {
	r := rune(buf[i])<<8 | rune(buf[i+1])
	if !utf16.IsSurrogate(r) {
		return r, 2
	}
	if i+3 < len(buf) {
		r2 := rune(buf[i+2])<<8 | rune(buf[i+3])
		if pair := utf16.DecodeRune(r, r2); pair != utf8.RuneError {
			return pair, 4
		}
	}
	return utf8.RuneError, 2
}

// macRomanDecode decodes a MacRoman string.
func macRomanDecode(buf []byte) string {
	var b strings.Builder
	b.Grow(macRomanLen(buf))
	for _, c := range buf {
		b.WriteRune(mac.DecodeOne(c))
	}
	return b.String()
}

// macRomanLen returns the length in bytes of the UTF-8 form of the MacRoman
// string buf.
func macRomanLen(buf []byte) int {
	total := 0
	for _, c := range buf {
		total += utf8.RuneLen(mac.DecodeOne(c))
	}
	return total
}

var errMalformedNames = &parser.InvalidFontError{
	SubSystem: "sfnt/name",
	Reason:    "malformed name table",
}
