package vim

import (
	"context"
	"iter"
)

// HighlightQuery is an immutable, comparable snapshot for background work.
// Its zero value requests no highlighting.
type HighlightQuery struct {
	query                 string
	ignoreCase, smartCase bool
}

// HighlightQuery keeps the option separate from :noh's temporary suppression.
func (s *Session) HighlightQuery() HighlightQuery {
	if !s.options.hlSearch || s.options.hidden || s.lastQuery == "" {
		return HighlightQuery{}
	}
	return HighlightQuery{s.lastQuery, s.options.ignoreCase, s.options.smartCase}
}

// LineRange is an inclusive interval of zero-based logical line numbers.
type LineRange struct{ First, Last int }

// Matches yields every grapheme-aligned occurrence on the requested lines,
// including overlaps, with the same literal and case rules used by n and N.
func (q HighlightQuery) Matches(ctx context.Context, text Text, lines LineRange) iter.Seq2[Span, error] {
	return func(yield func(Span, error) bool) {
		if q.query == "" {
			return
		}
		if lines.First < 0 || lines.Last >= text.LineCount() || lines.Last < lines.First {
			yield(Span{}, commandError(InvalidRange))
			return
		}
		options := searchOptions{ignoreCase: q.ignoreCase, smartCase: q.smartCase}
		pattern := options.pattern(q.query)
		for line := lines.First; line <= lines.Last; line++ {
			if err := searchContextError(ctx); err != nil {
				yield(Span{}, err)
				return
			}
			start := text.LineStart(line)
			content := text.Slice(start, text.LineEnd(line))
			for span, err := range pattern.lineMatches(ctx, content, Span{End: len(content)}, Forward) {
				if err != nil {
					yield(Span{}, err)
					return
				}
				if !yield(Span{Start: start + span.Start, End: start + span.End}, nil) {
					return
				}
			}
		}
	}
}
