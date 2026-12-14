// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

// Package name reads and writes "name" tables.
// These tables contain localized strings associated with a font.
// https://docs.microsoft.com/en-us/typography/opentype/spec/name
package name

import (
	"encoding/binary"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/text/language"
	"seehuhn.de/go/membudget"
	"seehuhn.de/go/sfnt/mac"
	"seehuhn.de/go/sfnt/parser"
)

// Info contains information from the "name" table, keyed by BCP 47 tag.
// Unicode language ID zero is "und".  Unknown numeric language IDs use
// private-use tags of the form x-sfnt-P-hhhh (platform and hexadecimal ID).
type Info struct {
	Unicode Tables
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

	res := &Info{Unicode: make(Tables), Mac: make(Tables), Windows: make(Tables)}
	storage := data[storageOffset:]

	// Records may share their string storage.  Each stored string is
	// decoded and charged once, so that a table cannot amplify its size by
	// pointing many records at the same bytes.
	type span struct {
		codec          int // -1 for UTF-16BE, otherwise Macintosh encoding ID
		offset, length int
	}
	type cached struct {
		text       string
		checkedTag bool
	}
	decoded := make(map[span]cached)
	read := func(record []byte, codec int, tag bool) (string, error) {
		length := int(binary.BigEndian.Uint16(record))
		offset := int(binary.BigEndian.Uint16(record[2:]))
		if offset+length > len(storage) || tag && length%2 != 0 {
			return "", errMalformedNames
		}
		sp := span{codec, offset, length}
		val, seen := decoded[sp]
		if !seen {
			buf := storage[offset : offset+length]
			strLen, strDecode := utf16Len, utf16Decode
			if codec == 0 {
				strLen, strDecode = macRomanLen, macRomanDecode
			} else if codec > 0 {
				strLen, strDecode = macCJKSize, macCJK(codec).decode
			}
			if err := budget.Charge(strLen(buf) + membudget.MapEntryOverhead); err != nil {
				return "", err
			}
			val.text = strDecode(buf)
		}
		if tag && !val.checkedTag {
			if val.text == "" {
				return "", errMalformedNames
			}

			if _, err := language.Parse(val.text); err != nil {
				return "", errMalformedNames
			}
			val.checkedTag = true
		}
		decoded[sp] = val
		return val.text, nil
	}

	langRecords := data[endOfHeader-4*numLang : endOfHeader]
	for i := range numLang {
		r := langRecords[4*i:]
		if int(binary.BigEndian.Uint16(r))+int(binary.BigEndian.Uint16(r[2:])) > len(storage) {
			return nil, errMalformedNames
		}
	}
	for i := range numRec {
		pos := recBase + i*12
		platformID := uint16(data[pos])<<8 | uint16(data[pos+1])
		encodingID := uint16(data[pos+2])<<8 | uint16(data[pos+3])
		languageID := uint16(data[pos+4])<<8 | uint16(data[pos+5])
		nameID := ID(data[pos+6])<<8 | ID(data[pos+7])
		var tables Tables
		codec := -1
		switch {
		case platformID == 0 && encodingID <= 6:
			tables = res.Unicode
		case platformID == 1:
			if encodingID != 0 && encodingID != uint16(macScripts[languageID]) {
				continue
			}
			codec = int(encodingID)
			tables = res.Mac
		case platformID == 3 && (encodingID == 0 || encodingID == 1 || encodingID == 10):
			tables = res.Windows
		default:
			continue
		}

		var key string
		if version == 1 && languageID >= 0x8000 {
			idx := int(languageID) - 0x8000
			if idx >= numLang {
				return nil, errMalformedNames
			}
			var err error
			key, err = read(langRecords[4*idx:], -1, true)
			if err != nil {
				return nil, err
			}
		} else {
			key = platformTags[platformID][languageID]
			if key == "" {
				if err := budget.Charge(len("x-sfnt-0-0000")); err != nil {
					return nil, err
				}
				key = numericTag(platformID, languageID)
			}
		}
		val, err := read(data[pos+8:], codec, false)
		if err != nil {
			return nil, err
		}
		if val == "" {
			continue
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

	return res, nil
}

// ErrTooLarge indicates that the names do not fit into a "name" table, whose
// lengths and offsets are 16-bit values.
var ErrTooLarge = errors.New("sfnt/name: names exceed the size of a name table")

// Encode converts a "name" table into its binary form.  If the names do not
// fit into the table, Encode returns [ErrTooLarge].  windowsEncodingID
// should match the Windows cmap encoding (0, 1 or 10).  Tags without a
// platform language ID use format 1.  Macintosh strings which cannot be
// encoded without loss are omitted.
func (info *Info) Encode(windowsEncodingID uint16) ([]byte, error) {
	type recInfo struct {
		PlatformID uint16
		EncodingID uint16
		LanguageID uint16
		NameID     uint16
		tag        string
		data       []byte
		offset     int
	}
	var records []*recInfo

	// Many records may hold the same string.  Each distinct string is
	// encoded once and its bytes shared, so that the cost of encoding grows
	// with the size of the table written rather than with the number of
	// records.
	type macKey struct {
		script macCJK
		text   string
	}
	macData := make(map[macKey][]byte) // nil if not representable
	encodeMac := func(script macCJK, val string) []byte {
		key := macKey{script, val}
		data, ok := macData[key]
		if !ok {
			if script != 0 {
				data = script.encode(val)
			} else if mac.CanEncode(val) {
				data = mac.Encode(val)
			}
			macData[key] = data
		}
		return data
	}
	unicodeData := make(map[string][]byte)
	encodeUTF16 := func(val string) []byte {
		data, ok := unicodeData[val]
		if !ok {
			data = utf16Encode(val)
			unicodeData[val] = data
		}
		return data
	}

	tagIDs := make(map[string]uint16)
	for _, p := range []struct {
		platform, encoding uint16
		tables             Tables
	}{
		{0, 4, info.Unicode},
		{1, 0, info.Mac},
		{3, windowsEncodingID, info.Windows},
	} {
		for tag, t := range p.tables {
			if t == nil {
				continue
			}
			id, numeric := numericID(p.platform, tag)
			for _, nameID := range t.keys() {
				val := t.get(nameID)
				var data []byte
				encoding := p.encoding
				if p.platform == 1 {

					data = encodeMac(0, val)
					if script := macScripts[id]; data == nil && script != 0 {
						encoding = uint16(script)
						data = encodeMac(script, val)
					}
					if data == nil {
						continue
					}
				} else {
					data = encodeUTF16(val)
				}
				if len(data) > 0xffff || len(records) >= (0xffff-6)/12 {
					return nil, ErrTooLarge
				}
				rec := &recInfo{PlatformID: p.platform, EncodingID: encoding,
					LanguageID: id, NameID: uint16(nameID), data: data}
				if !numeric {
					rec.tag = tag
					tagIDs[tag] = 0
				}
				records = append(records, rec)
			}
		}
	}

	// In format 1, IDs >= 0x8000 refer to language tags.  Preserve numeric
	// IDs in this range from format 0 as private-use tags.
	if len(tagIDs) > 0 {
		for _, rec := range records {
			if rec.LanguageID >= 0x8000 {
				rec.tag = numericTag(rec.PlatformID, rec.LanguageID)
				tagIDs[rec.tag] = 0
			}
		}
	}

	var langRecords []*recInfo
	for i, tag := range slices.Sorted(maps.Keys(tagIDs)) {
		if len(encodeUTF16(tag)) > 0xffff {
			return nil, ErrTooLarge
		}
		if _, err := language.Parse(tag); tag == "" || err != nil {
			return nil, errMalformedNames
		}
		tagIDs[tag] = uint16(0x8000 + i)
		langRecords = append(langRecords, &recInfo{data: encodeUTF16(tag)})
	}
	for _, rec := range records {
		if rec.tag != "" {
			rec.LanguageID = tagIDs[rec.tag]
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
	if len(langRecords) > 0 {
		startOfStrings += 2 + 4*len(langRecords)
	}
	if startOfStrings > 0xFFFF {
		return nil, ErrTooLarge
	}

	// Only the start of a string must lie within reach of a 16-bit offset,
	// so the strings are stored shortest first.  Records with the same
	// string share its storage.
	byLength := slices.Concat(records, langRecords)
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
	if len(langRecords) > 0 {
		res[1] = 1
		pos := startOfRecords + numRec*12
		binary.BigEndian.PutUint16(res[pos:], uint16(len(langRecords)))
		pos += 2
		for _, rec := range langRecords {
			binary.BigEndian.PutUint16(res[pos:], uint16(len(rec.data)))
			binary.BigEndian.PutUint16(res[pos+2:], uint16(rec.offset))
			pos += 4
		}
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
