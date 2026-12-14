// SPDX-License-Identifier: BSD-3-Clause

package name

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"seehuhn.de/go/membudget"
)

func TestLanguageTagsRoundTrip(t *testing.T) {
	info := &Info{
		Unicode: Tables{"und": {Family: "字😀"}, "zh-Hant-HK": {Family: "字體"}},
		Mac:     Tables{"en-x-test": {Family: "Grüße"}},
		Windows: Tables{"en-x-test": {Family: "字😀"}, "zh-Hant-HK": {Family: "字體"}},
	}
	for _, enc := range []uint16{0, 1, 10} {
		data, err := info.Encode(enc)
		if err != nil {
			t.Fatal(err)
		}
		if binary.BigEndian.Uint16(data) != 1 {
			t.Fatal("expected format 1 for custom language tags")
		}
		back, err := decode(data)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(info, back); diff != "" {
			t.Fatal(diff)
		}
	}
}

// A numeric language ID in format 0 can fall in the range reserved for
// language tag references in format 1.
func TestHighLanguageID(t *testing.T) {
	data := []byte{0, 0, 0, 1, 0, 18, 0, 3, 0, 1, 0xfe, 0xdc, 0, 15, 0, 2, 0, 0, 0, 'A'}
	info, err := decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := mustEncode(t, info); !bytes.Equal(got, data) {
		t.Fatalf("format 0: %x", got)
	}
	info.Unicode["en"] = &Table{Family: "B"}
	back, err := decode(mustEncode(t, info))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(info, back); diff != "" {
		t.Fatal(diff)
	}
}

func TestLanguageTagBounds(t *testing.T) {
	info := &Info{Unicode: Tables{"de": {Family: "de"}}}
	data := mustEncode(t, info)
	// One name record, followed by the tag count and the tag record.
	for _, pos := range []int{10, 18, 20, 22} {
		bad := bytes.Clone(data)
		binary.BigEndian.PutUint16(bad[pos:], 0xffff)
		if _, err := decode(bad); err == nil {
			t.Errorf("accepted invalid language tag reference at byte %d", pos)
		}
	}
}

func TestLanguageTagSize(t *testing.T) {
	tag := "x" + strings.Repeat("-a", 16383)
	info := &Info{Unicode: Tables{tag: {Family: "A"}}}
	data := mustEncode(t, info)
	if _, err := Decode(data, membudget.New(1024)); !errors.Is(err, membudget.ErrExceeded) {
		t.Fatalf("tag not charged: %v", err)
	}
	info.Unicode[tag+"-a"] = &Table{Family: "B"}
	if _, err := info.Encode(1); err != ErrTooLarge {
		t.Fatalf("oversize tag: %v", err)
	}
}
