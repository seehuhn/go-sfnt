// Copyright 2022 Jochen Voss <voss@seehuhn.de>
// SPDX-License-Identifier: BSD-3-Clause

package post

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"seehuhn.de/go/sfnt/parser"
)

func FuzzPost(f *testing.F) {
	for _, info := range []*Info{
		{ItalicAngle: -9, UnderlinePosition: -50, UnderlineThickness: 10},
		{
			ItalicAngle:        -9,
			UnderlinePosition:  -50,
			UnderlineThickness: 10,
			Names:              []string{".notdef", "sonderbar", "", "merkwuerdig", "dcroat"},
		},
	} {
		data, err := info.Encode()
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}

	f.Fuzz(func(t *testing.T, in []byte) {
		i1, err := Read(bytes.NewReader(in), parser.NewBudget(int64(len(in))))
		if err != nil {
			return
		}

		buf, err := i1.Encode()
		if err != nil {
			t.Fatal(err)
		}

		i2, err := Read(bytes.NewReader(buf), parser.NewBudget(int64(len(buf))))
		if err != nil {
			t.Fatal(err)
		}

		if !reflect.DeepEqual(i1, i2) {
			fmt.Printf("%#v\n", i1)
			fmt.Printf("%#v\n", i2)
			t.Fatal("not equal")
		}
	})
}

func TestNamesRoundTrip(t *testing.T) {
	long := strings.Repeat("x", 63)
	info := &Info{Names: []string{".notdef", "a", "", long, "a", "space", ""}}
	data, err := info.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Read(bytes.NewReader(data), parser.NewBudget(int64(len(data))))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(info.Names, got.Names); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}
}

// A table with names which are not valid glyph names can be read and
// written back.
func TestReadInvalidNames(t *testing.T) {
	names := []string{"bad name", "x", strings.Repeat("y", 200), ".notdef", "\xff", ""}

	// a version 2.0 table with every name in the string data
	data := make([]byte, 32)
	binary.BigEndian.PutUint32(data, 0x00020000)
	data = binary.BigEndian.AppendUint16(data, uint16(len(names)))
	for i := range names {
		data = binary.BigEndian.AppendUint16(data, uint16(len(macGlyphNames)+i))
	}
	for _, name := range names {
		data = append(data, byte(len(name)))
		data = append(data, name...)
	}

	i1, err := Read(bytes.NewReader(data), parser.NewBudget(int64(len(data))))
	if err != nil {
		t.Fatal(err)
	}
	if len(i1.Names) != len(names) {
		t.Fatalf("got %d names, want %d", len(i1.Names), len(names))
	}
	if i1.Names[1] != "x" {
		t.Errorf("valid name %q not kept", i1.Names[1])
	}
	buf, err := i1.Encode()
	if err != nil {
		t.Fatal(err)
	}
	i2, err := Read(bytes.NewReader(buf), parser.NewBudget(int64(len(buf))))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(i1, i2); diff != "" {
		t.Errorf("round trip failed (-want +got):\n%s", diff)
	}
}

func TestEncodeInvalidNames(t *testing.T) {
	for _, name := range []string{"bad name", strings.Repeat("x", 64), "caf\u00e9", "a-b"} {
		info := &Info{Names: []string{".notdef", name}}
		if _, err := info.Encode(); err == nil {
			t.Errorf("%q: expected an error", name)
		}
	}
}

func TestEncodeNotdefNotFirst(t *testing.T) {
	info := &Info{Names: []string{".notdef", "A", ".notdef"}}
	if _, err := info.Encode(); err == nil {
		t.Error("expected an error")
	}
}

func TestEncodeTooManyNames(t *testing.T) {
	names := make([]string, math.MaxUint16)
	for i := range names {
		names[i] = fmt.Sprintf("g%d", i)
	}
	if _, err := (&Info{Names: names}).Encode(); err == nil {
		t.Error("expected an error")
	}
}
