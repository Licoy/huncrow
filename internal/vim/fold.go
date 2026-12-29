package vim

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Choose the smallest rune in each Unicode simple-fold cycle, including
// multi-member cycles like K, k and K. This agrees with strings.EqualFold.
func foldRune(r rune) rune {
	if r < utf8.RuneSelf {
		if 'a' <= r && r <= 'z' {
			return r - ('a' - 'A')
		}
		return r
	}
	smallest := r
	for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
		smallest = min(next, smallest)
	}
	return smallest
}

type foldShift struct{ end, delta int }

type foldOffsets []foldShift

// Only width changes need a mapping. A folded UTF-8 match's start and end
// always lie on rune boundaries, so no offsets inside a rune are needed.
func foldLine(line string) (string, foldOffsets) {
	var offsets foldOffsets
	var original, folded int
	text := strings.Map(func(r rune) rune {
		f := foldRune(r)
		n, m := utf8.RuneLen(r), utf8.RuneLen(f)
		original += n
		folded += m
		if n != m {
			offsets = append(offsets, foldShift{folded, original - folded})
		}
		return f
	}, line)
	return text, offsets
}

func (offsets foldOffsets) original(pos int) int {
	i := sort.Search(len(offsets), func(i int) bool { return offsets[i].end > pos })
	if i == 0 {
		return pos
	}
	return pos + offsets[i-1].delta
}
