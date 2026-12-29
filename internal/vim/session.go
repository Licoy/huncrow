package vim

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Session owns one view's Vim state and can only be used by one goroutine.
// Its zero value starts in Normal mode. The host owns write permissions and
// the shared register, and publishes register changes after successful edits.
type Session struct {
	mode          Mode
	pending       pendingCommand
	promptKind    PromptKind
	promptText    string
	options       searchOptions
	lastQuery     string
	lastDirection Direction
	searching     bool
	match         *Match
	message       Message
	cursor        CursorState
	charFind      CharFind
	scrollLines   int
	computation   uint64
}

// Status returns a snapshot with independent match and message data.
func (s *Session) Status() Status {
	message := s.message
	message.Args = slices.Clone(message.Args)
	return Status{
		Mode:          s.mode,
		PendingKeys:   s.pending.keys,
		Count:         s.pending.countValue(),
		Operator:      s.pending.operator,
		Awaiting:      s.pending.awaiting,
		PromptKind:    s.promptKind,
		PromptText:    s.promptText,
		LastQuery:     s.lastQuery,
		LastDirection: s.lastDirection,
		Searching:     s.searching,
		Match:         cloneMatch(s.match),
		Message:       message,
		Cursor:        s.cursor,
		CharFind:      s.charFind,
		ScrollLines:   s.scrollLines,
	}
}

// Finish applies the host's execution result. Failed operations can update the
// message or finish a search while leaving the mode, cursor and scroll intact.
func (s *Session) Finish(result Result) {
	s.message = result.Message
	s.message.Args = slices.Clone(result.Message.Args)
	if result.SearchDone {
		s.searching = false
		if result.Success {
			s.match = cloneMatch(result.Match)
		}
	}
	if !result.Success {
		return
	}
	if result.Mode != nil {
		s.mode = *result.Mode
	}
	if result.Cursor != nil {
		s.cursor = *result.Cursor
	}
	if result.ScrollLines != nil {
		s.scrollLines = *result.ScrollLines
	}
}

func cloneMatch(value *Match) *Match {
	if value == nil {
		return nil
	}
	match := *value
	return &match
}

// Reset clears all state for the view.
func (s *Session) Reset() { *s = Session{computation: s.computation + 1} }

// CancelWork invalidates the current search or target calculation.
func (s *Session) CancelWork() {
	s.computation++
	s.searching = false
}

// CancelPending clears only the unfinished Vim key sequence.
func (s *Session) CancelPending() { s.pending = pendingCommand{} }

// SetPromptText receives the entire current draft from the host's input field.
func (s *Session) SetPromptText(text string) {
	if s.promptKind != PromptNone {
		s.promptText = text
	}
}

// CancelPrompt drops the draft, leaving search history and the view intact.
func (s *Session) CancelPrompt() {
	s.promptKind = PromptNone
	s.promptText = ""
}

// SubmitPrompt consumes an active draft exactly once. Search history is recorded
// on valid submission so navigation can repeat a query that failed to match.
func (s *Session) SubmitPrompt() (Request, bool) {
	kind, text := s.promptKind, s.promptText
	if kind == PromptNone {
		return Request{}, false
	}
	s.CancelPrompt()
	if kind == PromptEx {
		if strings.TrimSpace(text) == "" {
			return Request{}, true
		}
		return s.complete(Request{Kind: RequestAction, PromptKind: kind, PromptText: text})
	}
	if text == "" {
		text = s.lastQuery
	}
	if text == "" {
		return s.reject(NoPreviousSearch)
	}
	if strings.ContainsAny(text, "\r\n") {
		return s.reject(UnsupportedArgument, text)
	}
	if !utf8.ValidString(text) {
		return s.reject(UnsupportedArgument, text)
	}
	direction := Forward
	if kind == PromptBackward {
		direction = Backward
	}
	s.lastQuery, s.lastDirection = text, direction
	return s.startSearch(kind, text, direction)
}

func (s *Session) openPrompt(kind PromptKind) (Request, bool) {
	if s.pending.countOverflow || s.pending.countValue() != 0 {
		return s.reject(UnsupportedCount, s.pending.keys)
	}
	s.promptKind = kind
	s.message = Message{}
	return Request{}, true
}

func (s *Session) startSearch(kind PromptKind, text string, direction Direction) (Request, bool) {
	req, consumed := s.complete(Request{Kind: RequestSearch, PromptKind: kind, PromptText: text, Direction: direction})
	if req.Kind == RequestSearch {
		s.options.hidden = false
		s.searching = true
		s.match = nil
	}
	return req, consumed
}

func reverse(direction Direction) Direction {
	if direction == Forward {
		return Backward
	}
	return Forward
}

func (s *Session) complete(req Request) (Request, bool) {
	if s.pending.countOverflow {
		return s.reject(CountTooLarge)
	}
	req.Mode = s.mode
	req.Count = s.pending.countValue()
	req.HasCount = req.Count != 0
	if !req.HasCount {
		req.Count = 1
	}
	s.CancelPending()
	s.message = Message{}
	return req, true
}

func (s *Session) reject(code MessageCode, args ...string) (Request, bool) {
	if s.pending.countOverflow {
		code, args = CountTooLarge, []string{s.pending.keys}
	}
	s.CancelPending()
	s.message = Message{Code: code, Args: args, Severity: SeverityError}
	return Request{}, true
}
