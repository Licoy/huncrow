package vim

import (
	"context"
	"iter"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	NotFound MessageCode = "NotFound"
	Canceled MessageCode = "Canceled"
)

// SearchRequest describes a literal search on one snapshot.
// Origin is a UTF-8 byte offset, and Count is the one-based occurrence to seek.
type SearchRequest struct {
	Query     string
	Direction Direction
	Origin    int
	Count     int
}

// FindLiteral finds the Count-th grapheme-aligned match strictly after or
// before Origin, comparing match starts. It wraps across the document ends.
// A match may start at Origin after wrapping. Canceled errors wrap ctx.Err().
func FindLiteral(ctx context.Context, text Text, q SearchRequest) (Match, error) {
	return searchOptions{}.findLiteral(ctx, text, q)
}

func (options searchOptions) findLiteral(ctx context.Context, text Text, q SearchRequest) (Match, error) {
	if err := searchContextError(ctx); err != nil {
		return Match{}, err
	}
	if q.Query == "" || strings.ContainsAny(q.Query, "\r\n") || !utf8.ValidString(q.Query) {
		return Match{}, commandError(UnsupportedArgument, q.Query)
	}
	if q.Direction != Forward && q.Direction != Backward {
		return Match{}, commandError(UnsupportedArgument, "direction")
	}
	if q.Origin < 0 || q.Origin > text.Len() {
		return Match{}, commandError(UnsupportedArgument, "origin")
	}
	if q.Count < 1 {
		return Match{}, commandError(UnsupportedArgument, "count")
	}

	pattern := options.pattern(q.Query)
	var matches []Match
	for match, err := range pattern.searchCycle(ctx, text, q) {
		if err != nil {
			return Match{}, err
		}
		if len(matches) == q.Count-1 {
			return match, nil
		}
		matches = append(matches, match)
	}
	if err := searchContextError(ctx); err != nil {
		return Match{}, err
	}
	if len(matches) == 0 {
		return Match{}, commandError(NotFound, q.Query)
	}
	// A complete cycle has the same hit order on every subsequent lap.
	match := matches[(q.Count-1)%len(matches)]
	match.Wrapped = true
	return match, nil
}

func searchContextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		failure := commandError(Canceled)
		failure.cause = err
		return failure
	}
	return nil
}

type literalPattern struct {
	needle string
	fold   bool
}

func (options searchOptions) pattern(query string) literalPattern {
	if options.ignoreCaseFor(query) {
		return literalPattern{needle: strings.Map(foldRune, query), fold: true}
	}
	return literalPattern{needle: query}
}

// searchCycle yields matches until the traversal returns to its starting point.
// The origin line is visited in two parts, split by the match start offset.
func (p literalPattern) searchCycle(ctx context.Context, text Text, q SearchRequest) iter.Seq2[Match, error] {
	return func(yield func(Match, error) bool) {
		lineCount := text.LineCount()
		if lineCount == 0 {
			return
		}
		originLine := text.LineOf(q.Origin)
		step := 1
		if q.Direction == Backward {
			step = -1
		}
		for line, wrapped := originLine, false; ; {
			if err := searchContextError(ctx); err != nil {
				yield(Match{}, err)
				return
			}
			start := text.LineStart(line)
			lineText := text.Slice(start, text.LineEnd(line))
			starts := Span{End: len(lineText)}
			if line == originLine {
				cut := q.Origin - start
				if q.Direction == Forward {
					cut++
				}
				if (q.Direction == Forward) != wrapped {
					starts.Start = cut
				} else {
					starts.End = min(starts.End, cut)
				}
			}
			for span, err := range p.lineMatches(ctx, lineText, starts, q.Direction) {
				if err != nil {
					yield(Match{}, err)
					return
				}
				match := Match{Start: start + span.Start, End: start + span.End, Wrapped: wrapped}
				if !yield(match, nil) {
					return
				}
			}
			if wrapped && line == originLine {
				return
			}
			line += step
			if line == lineCount {
				line, wrapped = 0, true
			}
			if line < 0 {
				line, wrapped = lineCount-1, true
			}
		}
	}
}

func (p literalPattern) lineMatches(ctx context.Context, line string, starts Span, dir Direction) iter.Seq2[Span, error] {
	return func(yield func(Span, error) bool) {
		if err := searchContextError(ctx); err != nil {
			yield(Span{}, err)
			return
		}
		if starts.Start >= starts.End {
			return
		}
		text := line
		var offsets foldOffsets
		if p.fold {
			text, offsets = foldLine(line)
		}
		bounds := starts
		if len(offsets) > 0 {
			bounds = Span{End: len(text)}
		}
		var boundaries []int
		for hit := range p.candidates(text, bounds, dir) {
			if err := searchContextError(ctx); err != nil {
				yield(Span{}, err)
				return
			}
			span := hit
			if len(offsets) > 0 {
				span = Span{Start: offsets.original(hit.Start), End: offsets.original(hit.End)}
			}
			if span.Start < starts.Start || span.Start >= starts.End {
				continue
			}
			if boundaries == nil {
				var err error
				boundaries, err = searchBoundaries(ctx, line)
				if err != nil {
					yield(Span{}, err)
					return
				}
			}
			if searchAligned(boundaries, span) && !yield(span, nil) {
				return
			}
		}
	}
}

// Every byte in an ASCII logical line starts a grapheme. An empty index
// avoids allocating and binary-searching one entry per byte for these lines.
func searchBoundaries(ctx context.Context, line string) ([]int, error) {
	if strings.IndexFunc(line, func(r rune) bool { return r >= utf8.RuneSelf }) < 0 {
		return []int{}, searchContextError(ctx)
	}
	boundaries, err := graphemeBoundaries(line)
	if err != nil {
		return nil, err
	}
	return boundaries, searchContextError(ctx)
}

func searchAligned(boundaries []int, span Span) bool {
	if len(boundaries) == 0 {
		return true
	}
	_, start := slices.BinarySearch(boundaries, span.Start)
	_, end := slices.BinarySearch(boundaries, span.End)
	return start && end
}

// Advance by start position so overlapping occurrences stay eligible.
func (p literalPattern) candidates(text string, starts Span, dir Direction) iter.Seq[Span] {
	return func(yield func(Span) bool) {
		index := strings.Index
		if dir == Backward {
			index = strings.LastIndex
		}
		end := min(len(text), starts.End+len(p.needle)-1)
		for start := starts.Start; start < end; {
			at := index(text[start:end], p.needle)
			if at < 0 {
				return
			}
			at += start
			if !yield(Span{Start: at, End: at + len(p.needle)}) {
				return
			}
			if dir == Forward {
				start = at + 1
			} else {
				end = at + len(p.needle) - 1
			}
		}
	}
}
