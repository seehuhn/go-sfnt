// SPDX-License-Identifier: BSD-3-Clause

package name

import (
	"fmt"
	"strconv"
)

var platformTags = map[uint16]map[uint16]string{
	0: {0: "und"},
	1: appleBCP,
	3: msBCP,
}

var platformIDs = func() map[uint16]map[string]uint16 {
	res := make(map[uint16]map[string]uint16)
	for platform, tags := range platformTags {
		ids := make(map[string]uint16)
		for id, tag := range tags {
			// Prefer the modern sort for Spanish (0x0c0a over 0x040a).
			if prev, ok := ids[tag]; !ok || id > prev {
				ids[tag] = id
			}
		}
		res[platform] = ids
	}
	return res
}()

func numericTag(platform, id uint16) string {
	return fmt.Sprintf("x-sfnt-%d-%04x", platform, id)
}

func numericID(platform uint16, tag string) (uint16, bool) {
	if id, ok := platformIDs[platform][tag]; ok {
		return id, true
	}

	if len(tag) == len("x-sfnt-0-0000") {
		n, err := strconv.ParseUint(tag[len(tag)-4:], 16, 16)
		id := uint16(n)
		if err == nil && platformTags[platform][id] == "" && numericTag(platform, id) == tag {
			return id, true
		}
	}
	return 0, false
}
