package completion

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	subsequenceMatch = iota + 1
	foldedPrefixMatch
	exactPrefixMatch
)

type rankedItem struct {
	Item
	quality int
	length  int
}

type itemKey struct {
	label   string
	detail  string
	snippet bool
}

// Merge returns up to n matching items. Snippets deduplicate by label and detail
// among themselves. LSP items with distinct edits share a label, suppressing
// local words and keywords with that label. Duplicates keep the item
// from the highest-priority source, or the first item when sources have equal priority.
// Matching tiers are case-sensitive prefix, case-insensitive prefix, and subsequence.
// Items from lsp are returned with Source set to FromLSP. Both inputs are read-only.
func Merge(prefix string, lsp, builtin []Item, n int) []Item {
	if n <= 0 {
		return nil
	}
	capacity := len(lsp) + len(builtin)
	indices := make(map[itemKey]int, capacity)
	withEdits := make(map[string]bool)
	matches := make([]rankedItem, 0, capacity)
	add := func(item Item) {
		quality := MatchQuality(cmp.Or(item.FilterText, item.Label), prefix)
		if quality == 0 {
			return
		}
		candidate := rankedItem{Item: item, quality: quality}
		if item.Source != FromLSP {
			candidate.length = utf8.RuneCountInString(item.Label)
		}
		key := itemKey{label: item.Label}
		if item.Source == FromSnippet || item.Source == FromUserSnippet {
			key.detail = item.Detail
			key.snippet = true
		} else if item.Source == FromLSP && item.EditKey != "" {
			key.detail = item.EditKey
			withEdits[item.Label] = true
		} else if item.Source != FromLSP && withEdits[item.Label] {
			return
		}
		if i, ok := indices[key]; ok {
			if sourcePriority(item.Source) > sourcePriority(matches[i].Source) {
				matches[i] = candidate
			}
			return
		}
		indices[key] = len(matches)
		matches = append(matches, candidate)
	}
	for _, item := range lsp {
		item.Source = FromLSP
		add(item)
	}
	for _, item := range builtin {
		add(item)
	}
	slices.SortStableFunc(matches, compareItems)
	items := make([]Item, min(n, len(matches)))
	for i := range items {
		items[i] = matches[i].Item
	}
	return items
}

func sourcePriority(source Source) int {
	switch source {
	case FromLSP:
		return 5
	case FromUserSnippet:
		return 4
	case FromSnippet:
		return 3
	case FromKeyword:
		return 2
	case FromWord:
		return 1
	default:
		return 0
	}
}

func compareItems(a, b rankedItem) int {
	if byMatch := cmp.Compare(b.quality, a.quality); byMatch != 0 {
		return byMatch
	}
	if a.Source == FromLSP && b.Source == FromLSP {
		return strings.Compare(cmp.Or(a.SortText, a.Label), cmp.Or(b.SortText, b.Label))
	}
	// Keywords, words, and other sources share a ranking tier.
	aPriority := max(sourcePriority(a.Source), sourcePriority(FromKeyword))
	bPriority := max(sourcePriority(b.Source), sourcePriority(FromKeyword))
	if bySource := cmp.Compare(bPriority, aPriority); bySource != 0 {
		return bySource
	}
	if byLength := cmp.Compare(a.length, b.length); byLength != 0 {
		return byLength
	}
	return strings.Compare(a.Label, b.Label)
}

// MatchQuality ranks label against prefix, returning zero for no match. A
// higher score indicates a better match: exact prefix, folded prefix, then subsequence.
func MatchQuality(label, prefix string) int {
	if quality := prefixQuality(label, prefix); quality != 0 {
		return quality
	}
	want, size := utf8.DecodeRuneInString(prefix)
	for _, got := range label {
		if !equalFoldRune(got, want) {
			continue
		}
		prefix = prefix[size:]
		if prefix == "" {
			return subsequenceMatch
		}
		want, size = utf8.DecodeRuneInString(prefix)
	}
	return 0
}

func prefixQuality(label, prefix string) int {
	if strings.HasPrefix(label, prefix) {
		return exactPrefixMatch
	}
	// Compare ASCII bytes directly until a Unicode fold may be needed.
	matched := 0
	for matched < min(len(label), len(prefix)) {
		got, want := label[matched], prefix[matched]
		if got >= utf8.RuneSelf || want >= utf8.RuneSelf {
			break
		}
		if !equalFoldASCII(rune(got), rune(want)) {
			return 0
		}
		matched++
	}
	label, prefix = label[matched:], prefix[matched:]
	for _, want := range prefix {
		got, size := utf8.DecodeRuneInString(label)
		if size == 0 || !equalFoldRune(got, want) {
			return 0
		}
		label = label[size:]
	}
	return foldedPrefixMatch
}

func equalFoldASCII(a, b rune) bool {
	low, high := min(a, b), max(a, b)
	return low == high || ('A' <= low && low <= 'Z' && high == low+('a'-'A'))
}

func equalFoldRune(a, b rune) bool {
	if a == b {
		return true
	}
	if a < utf8.RuneSelf && b < utf8.RuneSelf {
		return equalFoldASCII(a, b)
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}
