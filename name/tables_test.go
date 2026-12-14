// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package name

import (
	"maps"
	"testing"

	"golang.org/x/text/language"
)

func TestAll(t *testing.T) {
	shared := &Table{Family: "Example"}
	info := Info{
		Unicode: Tables{"en-US": shared},
		Mac:     Tables{"en": {Family: "Mac Example"}},
		Windows: Tables{"en-US": shared},
	}
	got := maps.Collect(info.All())
	for _, key := range []Key{{0, "en-US"}, {1, "en"}, {3, "en-US"}} {
		if got[key] == nil || got[key] != info.Get(key) {
			t.Errorf("missing or incorrect table for %v", key)
		}
	}
}

func TestChooseAcrossPlatforms(t *testing.T) {
	var info Info

	info.Windows.GetOrCreate("en-US").Family = "Example"

	info.Unicode.GetOrCreate("zh-Hans").Family = "示例"
	info.Windows.GetOrCreate("zh-CN").Extra = map[ID]string{300: "字重"}

	got := info.Choose(language.SimplifiedChinese, language.AmericanEnglish)
	if got.Family != "示例" || got.Extra[300] != "字重" {
		t.Fatalf("unexpected Chinese names: %v", got)
	}
	got.Extra[300] = "other"
	if info.Windows["zh-CN"].Extra[300] != "字重" {
		t.Error("Choose returned shared data")
	}
}

func TestChoose(t *testing.T) {
	tt := Tables{}
	makeTable := func(lang string, numEntries int) {
		t := &Table{}
		for i := range numEntries {
			t.set(ID(i), "x")
		}
		t.set(1000, lang)
		tt[lang] = t
	}
	makeTable("en-GB", 3)
	makeTable("en-US", 2)

	table, conf := tt.Choose(language.AmericanEnglish)
	if got := table.get(1000); got != "en-US" || conf != language.Exact {
		t.Errorf("%q %d", got, conf)
	}

	table, conf = tt.Choose(language.BritishEnglish)
	if got := table.get(1000); got != "en-GB" || conf != language.Exact {
		t.Errorf("%q %d", got, conf)
	}

	table, conf = tt.Choose(language.MustParse("en-NZ"))
	if got := table.get(1000); got != "en-GB" || conf != language.High {
		t.Errorf("%q %d", got, conf)
	}

	table, conf = tt.Choose(language.German)
	if got := table.get(1000); got != "en-US" || conf != language.No {
		t.Errorf("%q %d", got, conf)
	}
}
