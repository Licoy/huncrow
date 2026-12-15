package agents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/acp"
)

var (
	// ErrEmptyText indicates a successful turn without non-whitespace text.
	ErrEmptyText = errors.New("agents: background agent returned no text")
	// ErrTextTooLarge indicates that the raw response exceeded 16 KiB.
	ErrTextTooLarge = errors.New("agents: background agent text exceeds 16 KiB")
	// ErrUnexpectedTool indicates that a background session tried to use a tool.
	ErrUnexpectedTool = errors.New("agents: background agent used a tool")
	// ErrOptionUnavailable indicates that the requested option or value was not advertised.
	ErrOptionUnavailable = errors.New("agents: background agent option is unavailable")
)

const maxTextBytes = 16 << 10

// TurnStoppedError reports a background turn that ended without completing.
// Treat Reason as read-only when sharing the error across goroutines.
type TurnStoppedError struct {
	Reason acp.StopReason
}

func (e *TurnStoppedError) Error() string {
	switch e.Reason {
	case acp.StopRefusal, acp.StopMaxTokens, acp.StopMaxTurnRequests:
		return "agents: background turn stopped: " + string(e.Reason)
	default:
		return "agents: background turn stopped with an unrecognized reason"
	}
}

// TextRequest describes a background ACP turn. The caller keeps Agent's
// mutable fields read-only during the call. Empty option values use agent defaults.
type TextRequest struct {
	Agent        Agent
	Prompt       string
	Model        string
	ThoughtLevel string
}

// GenerateText creates a private session on the reusable background process.
// It returns an empty string on error and may be called concurrently.
func (s *Service) GenerateText(ctx context.Context, req TextRequest) (string, error) {
	var text string
	err := s.withTextSession(ctx, req.Agent, func(ctx context.Context, p *textProcess, turn *textTurn) error {
		if err := p.applyTextOption(ctx, turn, "model", req.Model); err != nil {
			return err
		}
		if err := p.applyTextOption(ctx, turn, "thought_level", req.ThoughtLevel); err != nil {
			return err
		}
		var err error
		text, err = p.promptText(ctx, turn, req.Prompt)
		return err
	})
	if err != nil {
		return "", err
	}
	return text, nil
}

// ProbeTextOptions reads the normalized settings of a fresh private session.
// An explicit model is applied before returning the complete option snapshot.
func (s *Service) ProbeTextOptions(ctx context.Context, agent Agent, model string) ([]acp.ConfigOption, error) {
	var options []acp.ConfigOption
	err := s.withTextSession(ctx, agent, func(ctx context.Context, p *textProcess, turn *textTurn) error {
		if err := p.applyTextOption(ctx, turn, "model", model); err != nil {
			return err
		}
		p.updateMu.Lock()
		defer p.updateMu.Unlock()
		options = cloneOptions(turn.options)
		return turn.toolError()
	})
	if err != nil {
		return nil, err
	}
	return options, nil
}

func (s *Service) withTextSession(ctx context.Context, agent Agent, run func(context.Context, *textProcess, *textTurn) error) error {
	if agent.ProviderID != "" {
		return acp.ErrNotSupported
	}
	if agent.Status != Ready || agent.ID == "" || agent.Launch.Command == "" {
		return errors.New("agents: background agent is not ready")
	}
	if s.opts.PrivateSessionDir == "" {
		return errors.New("agents: private session directory is required")
	}
	select {
	case s.text.serial <- struct{}{}:
		defer func() { <-s.text.serial }()
	case <-ctx.Done():
		return ctx.Err()
	}
	p, err := s.acquireText(ctx, agent)
	if err != nil {
		return err
	}
	defer s.releaseText(p)
	request, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(p.ctx, func() { cancel(acp.ErrClosed) })
	defer stop()
	err = s.runTextSession(request, p, run)
	return sessionError(p.conn, agent.ID, err)
}

func (s *Service) runTextSession(ctx context.Context, p *textProcess, run func(context.Context, *textProcess, *textTurn) error) error {
	turn := &textTurn{early: make(map[string]*earlyTextUpdate), tool: make(chan struct{})}
	p.updateMu.Lock()
	p.turn = turn
	p.updateMu.Unlock()
	defer func() {
		p.updateMu.Lock()
		p.turn = nil
		p.updateMu.Unlock()
	}()
	state, err := s.newPrivateSession(ctx, p)
	if err != nil {
		if errors.Is(err, context.Canceled) && p.ctx.Err() != nil {
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			return acp.ErrClosed
		}
		return err
	}
	defer p.closeTextSession(state.SessionID)
	p.updateMu.Lock()
	turn.sessionID = state.SessionID
	if early := turn.early[state.SessionID]; early != nil {
		turn.sessionOptions = early.sessionOptions
		if early.tool {
			close(turn.tool)
		}
	}
	turn.early = nil
	turn.initOptions(state)
	p.updateMu.Unlock()
	if err := context.Cause(ctx); err != nil {
		return err
	}
	return run(ctx, p, turn)
}

func (p *textProcess) closeTextSession(sessionID string) {
	if p.ctx.Err() != nil || p.conn.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(p.ctx, textGrace)
	defer cancel()
	err := p.conn.CloseSession(ctx, sessionID)
	if err == nil || errors.Is(err, acp.ErrNotSupported) || p.ctx.Err() != nil {
		return
	}
	var rpcErr *acp.RPCError
	if !errors.As(err, &rpcErr) {
		p.cancel()
	}
	slog.Warn("ACP background session cleanup failed", "error", err)
}

func (p *textProcess) applyTextOption(ctx context.Context, turn *textTurn, category, value string) error {
	if err := turn.toolError(); err != nil || value == "" {
		return err
	}
	p.updateMu.Lock()
	option, ok := acp.FindOption(turn.options, category)
	modern, rev := turn.modern, turn.configRev
	p.updateMu.Unlock()
	if !ok || option.ID == "" || option.Type != "select" || !slices.ContainsFunc(option.Values(), func(v acp.ConfigSelectOption) bool {
		return v.Value == value
	}) {
		return fmt.Errorf("%w: %s", ErrOptionUnavailable, category)
	}
	options, err := (optionTarget{p.conn, turn.sessionID}).set(ctx, modern, option, value)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			p.cancel()
			return cause
		}
		return err
	}
	p.updateMu.Lock()
	defer p.updateMu.Unlock()
	switch {
	case modern && options != nil:
		turn.options = options
	case modern && turn.configRev == rev:
		return errors.New("agents: background agent did not return updated session options")
	case !modern && turn.configRev == rev:
		turn.options, _ = setSyntheticOptionCurrent(turn.options, option.ID, value)
	}
	return turn.toolError()
}

func textResult(turn *textTurn, reason acp.StopReason) (string, error) {
	switch {
	case reason == acp.StopCancelled:
		return "", context.Canceled
	case reason != acp.StopEndTurn:
		return "", &TurnStoppedError{Reason: reason}
	case turn.tooLarge:
		return "", ErrTextTooLarge
	case strings.TrimSpace(turn.text.String()) == "":
		return "", ErrEmptyText
	default:
		return turn.text.String(), nil
	}
}
