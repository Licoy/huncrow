package vim

import "context"

func (kind PromptKind) searchDirection() Direction {
	switch kind {
	case PromptForward:
		return Forward
	case PromptBackward:
		return Backward
	default:
		return DirectionNone
	}
}

// IncrementalSearch reports whether the active prompt previews its draft.
func (s *Session) IncrementalSearch() bool {
	return s.options.incSearch && s.promptKind.searchDirection() != DirectionNone
}

// PreviewSearch captures the current draft for a worker without changing the
// cursor or search history. A nil computation means no preview is requested.
func (s *Session) PreviewSearch(frame Frame) func(context.Context) (Match, error) {
	if !s.IncrementalSearch() || s.promptText == "" {
		return nil
	}
	options := s.options
	q := SearchRequest{
		Query: s.promptText, Direction: s.promptKind.searchDirection(),
		Origin: activityOffset(frame, s.mode, s.cursor), Count: 1,
	}
	return func(ctx context.Context) (Match, error) {
		return options.findLiteral(ctx, frame.Text, q)
	}
}
