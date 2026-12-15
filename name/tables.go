// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package name

import (
	"iter"
	"maps"
	"slices"
	"sort"
	"strings"

	"golang.org/x/text/language"
)

// English returns a set of names with a single Windows en-US record.
func English(t Table) Info {
	return Info{Windows: Tables{"en-US": &t}}
}

// Key identifies a language table in an [Info].
type Key struct {
	PlatformID uint16 // 0: Unicode, 1: Macintosh, 3: Windows
	Language   string // BCP 47 language tag
}

func (info Info) tables(platformID uint16) Tables {
	switch platformID {
	case 0:
		return info.Unicode
	case 1:
		return info.Mac
	case 3:
		return info.Windows
	}
	return nil
}

// Get returns the table for key, or nil if it is absent.
func (info Info) Get(key Key) *Table {
	return info.tables(key.PlatformID)[key.Language]
}

// All visits the Windows, Unicode and Macintosh records, in that order.
// Records are ordered by language tag within each platform.
// The tables belong to info.
func (info Info) All() iter.Seq2[Key, *Table] {
	return func(yield func(Key, *Table) bool) {
		for _, platformID := range []uint16{3, 0, 1} {
			tables := info.tables(platformID)
			for _, tag := range slices.Sorted(maps.Keys(tables)) {
				if t := tables[tag]; t != nil && !yield(Key{platformID, tag}, t) {
					return
				}
			}
		}
	}
}

// Prune removes language records with no remaining strings.
func (info Info) Prune() {
	for _, tt := range []Tables{info.Windows, info.Unicode, info.Mac} {
		maps.DeleteFunc(tt, func(_ string, t *Table) bool {
			return t == nil || t.IsEmpty()
		})
	}
}

// Clone returns an independent copy, including the font-specific names.
func (info Info) Clone() Info {
	clone := func(tt Tables) Tables {
		out := maps.Clone(tt)
		for tag, t := range tt {
			if t != nil {
				c := *t
				c.Extra = maps.Clone(t.Extra)
				out[tag] = &c
			}
		}
		return out
	}
	return Info{Windows: clone(info.Windows), Unicode: clone(info.Unicode), Mac: clone(info.Mac)}
}

// Choose returns a copy of the names best matching prefs, or an empty
// table if there are no names.
//
// With no preferences, Choose looks for American English on Windows,
// Unicode and Macintosh, in that order.  The first close match wins;
// otherwise the best match wins, with ties broken in platform order.
// Other platforms may supply missing strings unless unrelated to English.
//
// With explicit preferences, Choose matches across all platforms and
// fills gaps only from close matches to the selected language.
func (info Info) Choose(prefs ...language.Tag) *Table {
	if len(prefs) == 0 {
		return info.chooseDefault()
	}
	var tags []language.Tag
	var records []*Table
	for _, tables := range []Tables{info.Windows, info.Unicode, info.Mac} {
		for _, key := range tables.sortedKeys() {
			tag, err := language.Parse(key)
			if err == nil {
				tags = append(tags, tag)
				records = append(records, tables[key])
			}
		}
	}
	if len(tags) == 0 {
		return &Table{}
	}
	_, i, _ := language.NewMatcher(tags).Match(prefs...)
	result := Merged(records[i], nil)
	for _, tables := range []Tables{info.Windows, info.Unicode, info.Mac} {
		if t, conf := tables.Choose(tags[i]); t != records[i] && conf >= language.High {
			result = Merged(result, t)
		}
	}
	return result
}

func (info Info) chooseDefault() *Table {
	var primary *Table
	var best language.Confidence
	var matches []*Table
	for _, tables := range []Tables{info.Windows, info.Unicode, info.Mac} {
		t, conf := tables.Choose(language.AmericanEnglish)
		if primary == nil || best < language.High && conf > best {
			primary, best = t, conf
		}
		if conf >= language.Low {
			matches = append(matches, t)
		}
	}
	if primary == nil {
		return &Table{}
	}
	result := Merged(primary, nil)
	for _, t := range matches {
		if t != primary {
			result = Merged(result, t)
		}
	}
	return result
}

// Tables maps BCP 47 language tags to the names for one platform.
type Tables map[string]*Table

// GetOrCreate returns the editable table for tag, creating it if necessary.
func (tt *Tables) GetOrCreate(tag string) *Table {
	if *tt == nil {
		*tt = make(Tables)
	}
	if (*tt)[tag] == nil {
		(*tt)[tag] = &Table{}
	}
	return (*tt)[tag]
}

func (tt Tables) sortedKeys() []string {
	var keys []string

	pref := make(map[string]int)
	for key, t := range tt {
		if t == nil {
			continue
		}
		keys = append(keys, key)
		numFilled := 10 * len(t.keys())
		if key == "en-US" {
			numFilled += 55
		} else if key == "en" || strings.HasPrefix(key, "en-") {
			numFilled += 5
		}
		pref[key] = numFilled
	}

	sort.Slice(keys, func(i, j int) bool {
		keyI := keys[i]
		prefI := pref[keyI]
		keyJ := keys[j]
		prefJ := pref[keyJ]
		if prefI != prefJ {
			return prefI > prefJ
		}
		return keyI < keyJ
	})

	return keys
}

// Choose returns the best matching table in tt, or nil if none is available.
// Unlike [Info.Choose], it returns the original table, not a copy.
func (tt Tables) Choose(prefs ...language.Tag) (*Table, language.Confidence) {
	var keys []string
	var tags []language.Tag
	for _, key := range tt.sortedKeys() {
		if tag, err := language.Parse(key); err == nil {
			keys = append(keys, key)
			tags = append(tags, tag)
		}
	}
	if len(keys) == 0 {
		return nil, language.No
	}
	matcher := language.NewMatcher(tags)

	_, index, confidence := matcher.Match(prefs...)
	return tt[keys[index]], confidence
}
