package vim

import (
	"context"
	"errors"
)

// Actions dispatches Ex commands against the view that started the request.
// The callback runs on the session's goroutine, at most once.
type Actions interface {
	Dispatch(Action, func(ActionResult))
}

type ActionDisposition uint8

const (
	ActionCompleted ActionDisposition = iota
	CloseRequested
	Closed
)

type ActionResult struct {
	Disposition ActionDisposition
	Err         error
}

// Host supplies the view, window register and work dispatchers. Dispatchers
// deliver results on the session's goroutine while the originating view owns
// the request. Search runs its computation using a cancellable context.
type Host struct {
	Editor   Editor
	Actions  Actions
	Register *Register
	Search   func(Frame, func(context.Context) (SearchResult, error), func(SearchResult, error))
	Resolve  func(Frame, Request, CursorState, func(Target, error))
	HalfPage func(Frame, Request, CursorState, int) (HalfPageTarget, error)
}

// SearchResult contains the hit and the selection to apply to its snapshot.
type SearchResult struct {
	Match  Match
	Target Target
}

const ActionFailed MessageCode = "ActionFailed"

// Execute applies a complete request or dispatches work for its original view.
func (s *Session) Execute(req Request, host Host) error {
	if req.Kind == RequestNone {
		return nil
	}
	s.CancelWork()
	frame := host.Editor.Read()
	if frame.BufferID == 0 || frame.Text == nil {
		return s.finishError(commandError(StaleSnapshot), EditFailed, false)
	}
	if req.Kind == RequestAction {
		return s.executeAction(req, host, frame)
	}
	if frame.ReadOnly && writesEditor(req) {
		return s.finishError(commandError(ReadOnly), EditFailed, false)
	}
	switch {
	case req.Kind == RequestSearch:
		s.executeSearch(req, host, frame)
	case req.Motion == MotionMatchPair && (req.Kind == RequestMove || req.Kind == RequestEdit):
		s.executePair(req, host, frame)
	case req.Motion == MotionHalfDown || req.Motion == MotionHalfUp:
		target, err := host.HalfPage(frame, req, s.cursor, s.scrollLines)
		if err != nil {
			return s.finishError(err, EditFailed, false)
		}
		s.Finish(Result{Success: true, Cursor: &target.Cursor, ScrollLines: &target.ScrollLines})
	case req.Kind == RequestMove || req.Kind == RequestSelect:
		target, err := ResolveTarget(frame, req, s.cursor)
		if err != nil {
			return s.finishError(err, EditFailed, false)
		}
		return s.applyTarget(host.Editor, frame, req, target, Result{})
	default:
		return s.executeHostEdit(req, host, frame)
	}
	return nil
}

func (s *Session) executeHostEdit(req Request, host Host, frame Frame) error {
	reg, err := s.executeEditWithFrame(host.Editor, frame, req, *host.Register)
	if err == nil {
		*host.Register = reg
	}
	return err
}

func (s *Session) executeAction(req Request, host Host, frame Frame) error {
	action, err := s.applyEx(req.PromptText)
	switch {
	case err != nil:
		return s.finishError(err, ActionFailed, false)
	case action == ActionNone:
		return nil
	case action == Redo:
		return s.executeHostEdit(req, host, frame)
	case frame.ReadOnly && action != Close:
		return s.finishError(commandError(ReadOnly), ActionFailed, false)
	}
	host.Actions.Dispatch(action, func(result ActionResult) {
		if result.Err != nil {
			s.finishError(result.Err, ActionFailed, false)
		}
	})
	return nil
}

func (s *Session) executeSearch(req Request, host Host, frame Frame) {
	s.searching, s.match = true, nil
	generation, cursor, options := s.computation, s.cursor, s.options
	query := SearchRequest{
		Query: req.PromptText, Direction: req.Direction,
		Origin: activityOffset(frame, req.Mode, cursor), Count: max(1, req.Count),
	}
	compute := func(ctx context.Context) (SearchResult, error) {
		return options.resolveSearch(ctx, frame.Text, query, req.Mode, cursor)
	}
	host.Search(frame, compute, func(result SearchResult, err error) {
		if !s.ownsComputation(generation, host.Editor, frame) {
			return
		}
		if err != nil {
			s.finishError(err, EditFailed, true)
			return
		}
		s.applyTarget(host.Editor, frame, req, result.Target, Result{SearchDone: true, Match: &result.Match})
	})
}

func (options searchOptions) resolveSearch(ctx context.Context, snapshot Text, query SearchRequest, mode Mode, cursor CursorState) (SearchResult, error) {
	match, err := options.findLiteral(ctx, snapshot, query)
	if err != nil {
		return SearchResult{}, err
	}
	if !isVisual(mode) {
		return SearchResult{Match: match, Target: caretTarget(match.Start)}, nil
	}
	text, err := newTargetText(ctx, snapshot)
	if err != nil {
		return SearchResult{}, err
	}
	point, err := text.point(match.Start)
	if err != nil {
		return SearchResult{}, err
	}
	target, err := visualTarget(text, mode, cursor, point)
	if err != nil {
		return SearchResult{}, err
	}
	return SearchResult{Match: match, Target: target}, nil
}

func (s *Session) executePair(req Request, host Host, frame Frame) {
	generation := s.computation
	host.Resolve(frame, req, s.cursor, func(target Target, err error) {
		if !s.ownsComputation(generation, host.Editor, frame) {
			return
		}
		if err != nil {
			s.finishError(err, EditFailed, false)
			return
		}
		if req.Kind == RequestMove {
			s.applyTarget(host.Editor, frame, req, target, Result{})
			return
		}
		plan, err := PlanEdit(frame, EditRequest{Request: req, Target: target}, *host.Register)
		if err != nil {
			s.finishError(err, EditFailed, false)
			return
		}
		result, reg, err := s.commitEdit(host.Editor, frame, req, plan, *host.Register)
		if err != nil {
			s.finishError(err, EditFailed, false)
			return
		}
		*host.Register = reg
		s.Finish(result)
	})
}

func (s *Session) ownsComputation(generation uint64, editor Editor, frame Frame) bool {
	if s.computation != generation {
		return false
	}
	s.CancelWork()
	return sameFrame(editor.Read(), frame)
}

func (s *Session) applyTarget(editor Editor, frame Frame, req Request, target Target, result Result) error {
	if !sameFrame(editor.Read(), frame) {
		return s.finishError(commandError(StaleSnapshot), EditFailed, result.SearchDone)
	}
	if err := editor.Select(target.Selection); err != nil {
		return s.finishError(err, EditFailed, result.SearchDone)
	}
	result.Success, result.Cursor = true, &target.Cursor
	if req.Kind == RequestSelect {
		result.Mode = &req.TargetMode
	}
	s.Finish(result)
	return nil
}

func (s *Session) finishError(err error, code MessageCode, searchDone bool) error {
	result := Result{Success: err == nil, SearchDone: searchDone}
	if err != nil {
		result.Message = Message{Code: code, Args: []string{err.Error()}, Severity: SeverityError}
		var rejected *CommandError
		if errors.As(err, &rejected) {
			result.Message = rejected.Message
		}
	}
	s.Finish(result)
	return err
}
