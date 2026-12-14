// SPDX-License-Identifier: BSD-3-Clause

package name

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"seehuhn.de/go/membudget"
)

func TestMacCJK(t *testing.T) {
	for _, tc := range []struct {
		enc, lang byte
		tag, text string
		raw       string
	}{
		{1, 11, "ja", "日本あア", "\x93\xfa\x96\x7b\x82\xa0\x83\x41"},
		{2, 19, "zh-Hant", "中文", "\xa4\xa4\xa4\xe5"},
		{3, 23, "ko", "한글", "\xc7\xd1\xb1\xdb"},
		{25, 33, "zh-Hans", "中文", "\xd6\xd0\xce\xc4"},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			data := append([]byte{0, 0, 0, 1, 0, 18, 0, 1, 0, tc.enc, 0, tc.lang, 0, 1, 0, byte(len(tc.raw)), 0, 0}, tc.raw...)
			info, err := decode(data)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mac[tc.tag]; got == nil || got.Family != tc.text {
				t.Fatalf("got %+v, want %q", got, tc.text)
			}
			if got := mustEncode(t, info); !bytes.Equal(got, data) {
				t.Fatalf("round trip: %x, want %x", got, data)
			}
		})
	}
}

func TestMacCJKSharedStorage(t *testing.T) {
	data := []byte{0, 0, 0, 2, 0, 30,
		0, 1, 0, 3, 0, 23, 0, 1, 0, 2, 0, 0,
		0, 1, 0, 25, 0, 33, 0, 4, 0, 2, 0, 0,
		0xb0, 0xa1}
	info, err := decode(data)
	if err != nil {
		t.Fatal(err)
	}
	// The same bytes encode different characters in Korean and Chinese.
	ko, zh := info.Mac["ko"], info.Mac["zh-Hans"]
	if ko == nil || zh == nil || ko.Family != "가" || zh.FullName != "啊" {
		t.Errorf("shared strings decoded with the wrong script: %v", info.Mac)
	}
}

func TestMacCJKBudget(t *testing.T) {
	text := strings.Repeat("中", 1000)
	info := &Info{Mac: Tables{"ja": {Family: text}, "zh-Hans": {Family: text}}}
	data := mustEncode(t, info)
	if _, err := Decode(data, membudget.New(4096)); !errors.Is(err, membudget.ErrExceeded) {
		t.Fatalf("budget: %v", err)
	}

}

func TestMacCJKUnsupported(t *testing.T) {
	for _, tc := range []struct {
		enc, lang byte
		raw       string
	}{
		{25, 33, "A\xb0"},    // truncated character
		{25, 19, "\xb0\xa1"}, // script and language disagree
		{1, 11, "\x81\x60"},  // ambiguous punctuation
		{2, 19, "\xfa\x40"},  // vendor extension
	} {
		data := append([]byte{0, 0, 0, 1, 0, 18, 0, 1, 0, tc.enc, 0, tc.lang, 0, 1, 0, byte(len(tc.raw)), 0, 0}, tc.raw...)
		info, err := decode(data)
		if err != nil || len(info.Mac) != 0 {
			t.Errorf("%x: %+v, %v", data, info, err)
		}
	}
	info := &Info{Mac: Tables{"zh-Hans": {Family: "Grüße", FullName: "中😀"}}}
	back, err := decode(mustEncode(t, info))
	if err != nil {
		t.Fatal(err)
	}
	if got := back.Mac["zh-Hans"]; got == nil || got.Family != "Grüße" || got.FullName != "" {
		t.Errorf("unexpected Macintosh names: %v", got)
	}
}
