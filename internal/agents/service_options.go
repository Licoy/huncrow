package agents

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"

	"github.com/Licoy/huncrow/internal/acp"
)

const (
	syntheticModeID  = "_huncrow_mode"
	syntheticModelID = "_huncrow_model"
)

// AuthRequiredError describes the login flows the agent offered. Its mutable
// fields should be used by one goroutine at a time unless synchronized.
type AuthRequiredError struct {
	AgentID string
	Methods []acp.AuthMethod
	cause   error
}

func (e *AuthRequiredError) Error() string {
	return fmt.Sprintf("agents: %q requires authentication", e.AgentID)
}

func (e *AuthRequiredError) Unwrap() error { return e.cause }

// Authenticate invokes an advertised agent-managed sign-in flow.
func (s *Service) Authenticate(ctx context.Context, agent Agent, ws Workspace, methodID string) error {
	c, err := s.connection(ctx, agent, ws)
	if err != nil {
		return err
	}
	for _, method := range c.conn.Agent().AuthMethods {
		if method.ID == methodID {
			return c.conn.Authenticate(ctx, methodID)
		}
	}
	return fmt.Errorf("%w: authentication method %q was not advertised", acp.ErrNotSupported, methodID)
}

func (c *serviceConn) sessionError(err error) error {
	return sessionError(c.conn, c.agentID, err)
}

func sessionError(conn *acp.Conn, agentID string, err error) error {
	if acp.IsAuthRequired(err) {
		var methods []acp.AuthMethod
		if conn != nil {
			methods = conn.Agent().AuthMethods
			for i := range methods {
				methods[i].Name = conn.RedactDiagnostic(methods[i].Name)
				methods[i].Description = conn.RedactDiagnostic(methods[i].Description)
			}
		}
		return &AuthRequiredError{AgentID: agentID, Methods: methods, cause: err}
	}
	return err
}

// TerminalLogin constructs the interactive launch for a terminal authentication
// method by extending the agent's configured arguments and environment.
func TerminalLogin(agent Agent, method acp.AuthMethod) (LaunchCommand, bool) {
	if agent.Status != Ready || agent.Launch.Command == "" || method.Type != "terminal" {
		return LaunchCommand{}, false
	}
	launch := agent.Launch
	launch.Args = append(slices.Clone(launch.Args), method.Args...)
	launch.Env = slices.Clone(launch.Env)
	if len(method.Env) != 0 {
		if launch.Env == nil {
			launch.Env = os.Environ()
		}
		launch.Env = launchEnv(launch.Env, method.Env)
	}
	return launch, true
}

// SetOption applies a setting and returns a snapshot of the complete option list.
func (s *Service) SetOption(ctx context.Context, id ChatID, optionID, value string) ([]acp.ConfigOption, error) {
	chat, err := s.liveChat(id)
	if err != nil {
		return nil, err
	}
	if chat.provider != nil {
		return nil, acp.ErrNotSupported
	}
	ctx, end := chat.requestContext(ctx)
	defer end()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case chat.setOption <- struct{}{}:
		defer func() { <-chat.setOption }()
	}
	return chat.changeOption(ctx, optionID, value)
}

func (chat *serviceChat) changeOption(ctx context.Context, optionID, value string) ([]acp.ConfigOption, error) {
	s := chat.conn.service
	s.mu.Lock()
	idx := slices.IndexFunc(chat.options, func(o acp.ConfigOption) bool { return o.ID == optionID })
	if idx < 0 {
		s.mu.Unlock()
		return nil, fmt.Errorf("agents: option %q was not advertised", optionID)
	}
	modern, option := chat.modern, chat.options[idx]
	configRev, modeRev := chat.configRev, chat.modeRev
	s.mu.Unlock()

	options, err := (optionTarget{chat.conn.conn, chat.sessionID}).set(ctx, modern, option, value)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if chat.configRev == configRev {
		switch {
		case modern:
			chat.options = options
		case optionID != syntheticModeID || chat.modeRev == modeRev:
			chat.options, _ = setSyntheticOptionCurrent(chat.options, optionID, value)
		}
	}
	return cloneOptions(chat.options), nil
}

type optionTarget struct {
	conn      *acp.Conn
	sessionID string
}

func (t optionTarget) set(ctx context.Context, modern bool, option acp.ConfigOption, value string) ([]acp.ConfigOption, error) {
	if !modern {
		switch option.ID {
		case syntheticModeID:
			return nil, t.conn.SetMode(ctx, t.sessionID, value)
		case syntheticModelID:
			return nil, t.conn.SetModel(ctx, t.sessionID, value)
		default:
			return nil, acp.ErrNotSupported
		}
	}
	var wire any = value
	if option.Type == "boolean" {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return nil, fmt.Errorf("agents: invalid value for boolean option %q: %w", option.ID, err)
		}
		wire = parsed
	}
	return t.conn.SetConfigOption(ctx, t.sessionID, option.ID, wire)
}

// sessionOptions merges notifications that can precede a session response.
// The owning session must serialize access.
type sessionOptions struct {
	options    []acp.ConfigOption
	modern     bool
	configRev  uint64
	modeRev    uint64
	latestMode string
}

func (chat *sessionOptions) initOptions(state acp.SessionState) {
	if chat.modern {
		return
	}
	if state.ConfigOptions != nil {
		chat.modern = true
		chat.options = state.ConfigOptions
		return
	}
	if modes := state.Modes; modes != nil {
		option := acp.ConfigOption{ID: syntheticModeID, Type: "select", Category: "mode", CurrentValue: modes.CurrentModeID}
		for _, m := range modes.AvailableModes {
			option.Options = append(option.Options, acp.ConfigSelectOption{Value: m.ID, Name: m.Name, Description: m.Description})
		}
		chat.options = append(chat.options, option)
		if chat.modeRev > 0 {
			chat.options, _ = setSyntheticOptionCurrent(chat.options, syntheticModeID, chat.latestMode)
		}
	}
	if models := state.Models; models != nil {
		option := acp.ConfigOption{ID: syntheticModelID, Type: "select", Category: "model", CurrentValue: models.CurrentModelID}
		for _, m := range models.AvailableModels {
			option.Options = append(option.Options, acp.ConfigSelectOption{Value: m.ModelID, Name: m.Name, Description: m.Description})
		}
		chat.options = append(chat.options, option)
	}
}

func (chat *sessionOptions) updateOptions(u acp.Update) {
	switch change := u.(type) {
	case acp.UpdateConfigOptions:
		chat.modern = true
		chat.configRev++
		chat.options = cloneOptions(change.Options)
	case acp.UpdateCurrentMode:
		if !chat.modern {
			chat.modeRev++
			chat.latestMode = change.ModeID
			chat.options, _ = setSyntheticOptionCurrent(chat.options, syntheticModeID, change.ModeID)
		}
	}
}
