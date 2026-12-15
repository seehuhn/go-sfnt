// SPDX-License-Identifier: BSD-3-Clause

package name

import (
	"bytes"
	"encoding/binary"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

// Info retains the language but not the Macintosh script. Only accept
// script/language pairs we can reconstruct from the language alone.
type macCJK uint16

var macScripts = map[uint16]macCJK{
	11: 1,  // Japanese
	19: 2,  // Traditional Chinese
	23: 3,  // Korean
	33: 25, // Simplified Chinese
}

var macCodecs = map[macCJK]encoding.Encoding{
	1:  japanese.ShiftJIS,
	2:  traditionalchinese.Big5,
	3:  korean.EUCKR,
	25: simplifiedchinese.GBK,
}

// These codecs are not the Macintosh encodings. Restrict them to common
// text ranges; even a reversible mapping may disagree on symbols and
// vendor extensions.
func (c macCJK) common(pair uint16) bool {
	lo := byte(pair)
	switch c {
	case 1: // JIS X 0208 kana and kanji
		return pair >= 0x829f && pair <= 0x82f1 || pair >= 0x8340 && pair <= 0x8396 ||
			pair >= 0x889f && pair <= 0x9ffc || pair >= 0xe040 && pair <= 0xeaa4
	case 2: // Big5 standard ideographs
		return pair >= 0xa440 && pair <= 0xc67e || pair >= 0xc940 && pair <= 0xf9d5
	case 3: // KS X 1001 Hangul
		return pair >= 0xb0a1 && pair <= 0xc8fe && lo >= 0xa1 && lo <= 0xfe
	case 25: // GB 2312 ideographs
		return pair >= 0xb0a1 && pair <= 0xf7fe && lo >= 0xa1 && lo <= 0xfe
	}
	return false
}

// Each accepted pair yields at most three UTF-8 bytes. Charge for the
// decode buffer, its string copy and the round-trip buffer before allocation.
func macCJKSize(buf []byte) int { return 4 * len(buf) }

func (c macCJK) decode(buf []byte) string {
	for p := buf; len(p) > 0; {
		if p[0] < 0x80 {
			// Backslash and tilde can denote currency signs or overline.
			if (c == 1 || c == 3) && (p[0] == '\\' || p[0] == '~') {
				return ""
			}
			p = p[1:]
		} else {
			if len(p) < 2 || !c.common(binary.BigEndian.Uint16(p)) {
				return ""
			}
			p = p[2:]
		}
	}

	enc := macCodecs[c]
	text := make([]byte, 3*len(buf)/2)
	n, _, err := enc.NewDecoder().Transform(text, buf, true)
	if err != nil || bytes.ContainsRune(text[:n], utf8.RuneError) {
		return ""
	}
	back := make([]byte, len(buf))
	m, _, err := enc.NewEncoder().Transform(back, text[:n], true)
	if err != nil || !bytes.Equal(back[:m], buf) {
		return ""
	}
	return string(text[:n])
}

func (c macCJK) encode(s string) []byte {
	buf, err := macCodecs[c].NewEncoder().Bytes([]byte(s))
	if err != nil || c.decode(buf) != s {
		return nil
	}
	return buf
}
