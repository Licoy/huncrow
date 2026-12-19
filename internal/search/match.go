package search

import (
	"context"
	"io"
	"iter"
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode/utf8"
)

const (
	nonWord        = `[^\pL\pN_]`
	runeCheckEvery = 4096
)

type lineMatcher struct {
	original     *regexp.Regexp
	first        *regexp.Regexp
	next         *regexp.Regexp
	word         bool
	mayMatchLine func(string) bool
}

func newLineMatcher(q Query) (lineMatcher, error) {
	pattern := q.Pattern
	if !q.Regex {
		pattern = regexp.QuoteMeta(pattern)
	}
	if !q.CaseSensitive {
		pattern = `(?i)` + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return lineMatcher{}, err
	}
	m := lineMatcher{original: re, first: re, word: q.WholeWord}
	needsPrevious := q.Regex && (strings.Contains(q.Pattern, "^") || strings.Contains(q.Pattern, `\A`) ||
		strings.Contains(q.Pattern, `\b`) || strings.Contains(q.Pattern, `\B`))
	if !q.WholeWord && !needsPrevious {
		return m, nil
	}
	if q.Regex {
		// Reformat before embedding a regex. In the original syntax, \Q may
		// quote to the end of the pattern without an explicit closing \E.
		parsed, err := syntax.Parse(pattern, syntax.Perl)
		if err != nil {
			return lineMatcher{}, err
		}
		pattern = parsed.String()
	}
	if q.WholeWord {
		// Consume the boundary runes outside the user's match. The capture also
		// lets the regexp try alternatives or backtrack to satisfy whole-word.
		body := `(` + pattern + `)(?:` + nonWord + `|\z)`
		m.first, err = regexp.Compile(`(?:\A|` + nonWord + `)` + body)
		if err == nil {
			m.next, err = regexp.Compile(nonWord + body)
		}
	} else {
		m.next, err = regexp.Compile(`(?s:.)(?:` + pattern + `)`)
	}
	return m, err
}

type textHit struct {
	line    string
	number  int
	offset  int
	indices []int
}

func (m lineMatcher) matches(ctx context.Context, source string, capture bool) iter.Seq[textHit] {
	return func(yield func(textHit) bool) {
		number, offset := 0, 0
		for line := range strings.SplitSeq(source, "\n") {
			if ctx.Err() != nil {
				return
			}
			for indices := range m.inLine(ctx, line, capture) {
				if !yield(textHit{line: line, number: number, offset: offset, indices: indices}) {
					return
				}
			}
			number++
			offset += len(line) + 1
		}
	}
}

func (m lineMatcher) inLine(ctx context.Context, line string, capture bool) iter.Seq[[]int] {
	return func(yield func([]int) bool) {
		// Long lines use the cancellable regexp reader.
		if m.mayMatchLine != nil && len(line) <= runeCheckEvery && !m.mayMatchLine(line) {
			return
		}
		previousEnd := -1
		for start := 0; start <= len(line) && ctx.Err() == nil; {
			indices := m.find(ctx, line, start, capture)
			if indices == nil || ctx.Err() != nil {
				return
			}
			end := indices[1]
			empty := indices[0] == end
			// Like regexp.FindAll, omit an empty match abutting the previous one.
			if (!empty || end != previousEnd) && !yield(indices) {
				return
			}
			previousEnd, start = end, end
			if empty {
				if end == len(line) {
					return
				}
				_, width := utf8.DecodeRuneInString(line[end:])
				start += width
			}
		}
	}
}

func (m lineMatcher) find(ctx context.Context, line string, start int, capture bool) []int {
	re, offset := m.first, start
	withPrevious := start > 0 && m.next != nil
	if withPrevious {
		// Supply the actual preceding rune to preserve ^, \A, \b and \B
		// semantics even though regexp takes a string starting at byte zero.
		_, width := utf8.DecodeLastRuneInString(line[:start])
		re, offset = m.next, start-width
	}
	indices := findMatch(ctx, re, line[offset:], capture || m.word)
	if indices == nil {
		return nil
	}
	if m.word {
		indices = indices[2:] // Drop the match that includes boundary runes.
	} else if withPrevious {
		_, width := utf8.DecodeRuneInString(line[offset+indices[0]:])
		indices[0] += width
	}
	for i, pos := range indices {
		if pos >= 0 {
			indices[i] = offset + pos
		}
	}
	return indices
}

func findMatch(ctx context.Context, re *regexp.Regexp, line string, capture bool) []int {
	// Use the string fast path for short input and fixed case-sensitive patterns.
	// Long regex scans read runes in increments so cancellation can interrupt a
	// single match that runs to the end of a very large line.
	if _, fixed := re.LiteralPrefix(); len(line) <= runeCheckEvery || fixed {
		if capture {
			return re.FindStringSubmatchIndex(line)
		}
		return re.FindStringIndex(line)
	}
	reader := searchRuneReader{ctx: ctx, rest: line, untilCheck: runeCheckEvery}
	if capture {
		return re.FindReaderSubmatchIndex(&reader)
	}
	return re.FindReaderIndex(&reader)
}

type searchRuneReader struct {
	ctx        context.Context
	rest       string
	untilCheck int
}

func (r *searchRuneReader) ReadRune() (rune, int, error) {
	if r.rest == "" {
		return 0, 0, io.EOF
	}
	if r.untilCheck == 0 {
		if err := r.ctx.Err(); err != nil {
			return 0, 0, err
		}
		r.untilCheck = runeCheckEvery
	}
	r.untilCheck--
	ch, width := utf8.DecodeRuneInString(r.rest)
	r.rest = r.rest[width:]
	return ch, width, nil
}
