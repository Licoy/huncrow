package search

import (
	"bytes"
	"regexp"
	"regexp/syntax"
	"unicode"
	"unicode/utf8"
)

// utf8Candidate finds a literal that every match must contain. Search matches
// one line at a time, so CRLF normalization cannot manufacture that literal.
func utf8Candidate(re *regexp.Regexp) func([]byte) bool {
	expr, err := syntax.Parse(re.String(), syntax.Perl)
	if err != nil {
		return nil
	}
	parts := []*syntax.Regexp{expr}
	if expr.Op == syntax.OpConcat {
		parts = expr.Sub
	}
	var literal []rune
	var fold bool
	for _, part := range parts {
		if part.Op != syntax.OpLiteral {
			continue
		}
		chars := part.Rune
		caseFold := part.Flags&syntax.FoldCase != 0
		if caseFold {
			chars = asciiFoldRun(chars)
		}
		if len(chars) > len(literal) {
			literal, fold = chars, caseFold
		}
	}
	if len(literal) == 0 {
		return nil
	}
	needle := []byte(string(literal))
	if !fold {
		return func(data []byte) bool { return bytes.Contains(data, needle) }
	}
	// Bound the work per candidate when the input repeats the needle's prefix.
	needle = needle[:min(len(needle), 16)]
	first := rune(needle[0])
	other := unicode.SimpleFold(first)
	return func(data []byte) bool {
		return containsFolded(data, needle, byte(first)) ||
			(other != first && containsFolded(data, needle, byte(other)))
	}
}

// asciiFoldRun retains the longest contiguous run whose case variants are all
// single-byte ASCII. A folded K can otherwise match K and S can match ſ.
func asciiFoldRun(chars []rune) []rune {
	var best []rune
	start := 0
	for i, r := range chars {
		if r < utf8.RuneSelf && unicode.SimpleFold(r) < utf8.RuneSelf &&
			unicode.SimpleFold(unicode.SimpleFold(r)) == r {
			continue
		}
		if i-start > len(best) {
			best = chars[start:i]
		}
		start = i + 1
	}
	if len(chars)-start > len(best) {
		best = chars[start:]
	}
	return best
}

func containsFolded(data, needle []byte, first byte) bool {
	for len(data) >= len(needle) {
		i := bytes.IndexByte(data[:len(data)-len(needle)+1], first)
		if i < 0 {
			return false
		}
		if bytes.EqualFold(data[i:i+len(needle)], needle) {
			return true
		}
		data = data[i+1:]
	}
	return false
}
