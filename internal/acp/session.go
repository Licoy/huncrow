package acp

import (
	"context"
	"encoding/json"
	"fmt"
)

// SystemPromptMode controls how client-provided system prompt instructions are
// combined with the agent's built-in instructions.
type SystemPromptMode string

const (
	// SystemPromptAppend appends instructions to the agent's default prompt.
	SystemPromptAppend SystemPromptMode = "append"
	// SystemPromptOverride replaces the agent's default prompt when supported.
	SystemPromptOverride SystemPromptMode = "override"
)

// SystemPrompt carries client-provided system-level instructions for a session.
// It is only transmitted when the agent advertised sessionCapabilities.systemPrompt.
type SystemPrompt struct {
	Mode    SystemPromptMode `json:"mode"`
	Content []ContentBlock   `json:"content"`
}

// NewSessionRequest describes the workspace and optional MCP servers for a new session.
// Each MCP server is a JSON object in the ACP schema.
type NewSessionRequest struct {
	CWD                   string            `json:"cwd"`
	AdditionalDirectories []string          `json:"additionalDirectories,omitempty"`
	MCPServers            []json.RawMessage `json:"mcpServers"`
	SystemPrompt          *SystemPrompt     `json:"systemPrompt,omitempty"`
}

// LoadSessionRequest describes the session and workspace to restore.
// Each MCP server is a JSON object in the ACP schema.
type LoadSessionRequest struct {
	SessionID             string            `json:"sessionId"`
	CWD                   string            `json:"cwd"`
	AdditionalDirectories []string          `json:"additionalDirectories,omitempty"`
	MCPServers            []json.RawMessage `json:"mcpServers"`
	SystemPrompt          *SystemPrompt     `json:"systemPrompt,omitempty"`
}

// ListSessionsRequest optionally filters sessions by an absolute working directory
// and continues a previous list request using its opaque cursor.
type ListSessionsRequest struct {
	CWD    string `json:"cwd,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

// ListSessionsResponse is one page of session summaries. An empty NextCursor
// ends pagination. Use the mutable fields from one goroutine at a time.
type ListSessionsResponse struct {
	Sessions   []SessionSummary `json:"sessions"`
	NextCursor string           `json:"nextCursor,omitempty"`
}

// SessionSummary describes one listed session. Optional metadata is nil when
// absent, and UpdatedAt preserves the wire timestamp. Use the pointed-to
// values from one goroutine at a time.
type SessionSummary struct {
	SessionID string  `json:"sessionId"`
	CWD       string  `json:"cwd"`
	Title     *string `json:"title,omitempty"`
	UpdatedAt *string `json:"updatedAt,omitempty"`
}

// SessionState is the initial state returned when a session is created or loaded.
type SessionState struct {
	SessionID     string         `json:"sessionId"`
	ConfigOptions []ConfigOption `json:"configOptions"`
	Modes         *ModeState     `json:"modes"`
	Models        *ModelState    `json:"models"`
}

// ModeState describes the current and available modes in the legacy modes API.
type ModeState struct {
	CurrentModeID  string `json:"currentModeId"`
	AvailableModes []Mode `json:"availableModes"`
}

// Mode is a selectable operating mode.
type Mode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// ModelState describes the current and available models in the legacy models API.
type ModelState struct {
	CurrentModelID  string  `json:"currentModelId"`
	AvailableModels []Model `json:"availableModels"`
}

// Model is a selectable model.
type Model struct {
	ModelID     string `json:"modelId"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// StopReason describes why the agent ended a prompt turn.
type StopReason string

const (
	// StopEndTurn indicates the agent completed the turn.
	StopEndTurn StopReason = "end_turn"
	// StopMaxTokens indicates the agent reached its token limit.
	StopMaxTokens StopReason = "max_tokens"
	// StopMaxTurnRequests indicates the agent reached its request limit.
	StopMaxTurnRequests StopReason = "max_turn_requests"
	// StopRefusal indicates the agent refused to continue.
	StopRefusal StopReason = "refusal"
	// StopCancelled indicates the agent cancelled the turn.
	StopCancelled StopReason = "cancelled"
)

// NewSession starts a new conversation using an absolute working directory.
func (c *Conn) NewSession(ctx context.Context, req NewSessionRequest) (SessionState, error) {
	dirs, err := c.sessionDirectories(req.CWD, req.AdditionalDirectories)
	if err != nil {
		return SessionState{}, err
	}
	params := req
	params.AdditionalDirectories = dirs
	if c.textOnly || params.MCPServers == nil {
		params.MCPServers = []json.RawMessage{}
	}
	params.SystemPrompt = c.sessionSystemPrompt(req.SystemPrompt)
	var result SessionState
	if err := c.call(ctx, "session/new", params, &result); err != nil {
		return SessionState{}, err
	}
	if result.SessionID == "" {
		return SessionState{}, fmt.Errorf("acp: session/new response is missing sessionId")
	}
	return result, nil
}

// LoadSession restores an existing conversation. The agent streams replayed
// history through the Client's SessionUpdate callback.
func (c *Conn) LoadSession(ctx context.Context, req LoadSessionRequest) (SessionState, error) {
	if !c.agent.AgentCapabilities.LoadSession {
		return SessionState{}, ErrNotSupported
	}
	dirs, err := c.sessionDirectories(req.CWD, req.AdditionalDirectories)
	if err != nil {
		return SessionState{}, err
	}
	params := req
	params.AdditionalDirectories = dirs
	if c.textOnly || params.MCPServers == nil {
		params.MCPServers = []json.RawMessage{}
	}
	params.SystemPrompt = c.sessionSystemPrompt(req.SystemPrompt)
	var result SessionState
	if err := c.call(ctx, "session/load", params, &result); err != nil {
		return SessionState{}, err
	}
	result.SessionID = req.SessionID
	return result, nil
}

// ListSessions retrieves one page when the agent advertised session listing.
// CWD is returned as reported so callers can filter by session ID before
// validating workspace metadata.
func (c *Conn) ListSessions(ctx context.Context, req ListSessionsRequest) (ListSessionsResponse, error) {
	if c.agent.AgentCapabilities.SessionCapabilities.List == nil {
		return ListSessionsResponse{}, ErrNotSupported
	}
	if req.CWD != "" && !c.pathStyle.IsAbs(req.CWD) {
		return ListSessionsResponse{}, fmt.Errorf("acp: cwd must be absolute: %q", req.CWD)
	}
	var result ListSessionsResponse
	if err := c.call(ctx, "session/list", req, &result); err != nil {
		return ListSessionsResponse{}, err
	}
	if result.Sessions == nil {
		return ListSessionsResponse{}, fmt.Errorf("acp: session/list response is missing a sessions array")
	}
	for _, session := range result.Sessions {
		if session.SessionID == "" {
			return ListSessionsResponse{}, fmt.Errorf("acp: session/list response is missing a sessionId")
		}
	}
	return result, nil
}

func (c *Conn) sessionDirectories(cwd string, additional []string) ([]string, error) {
	if !c.pathStyle.IsAbs(cwd) {
		return nil, fmt.Errorf("acp: cwd must be absolute: %q", cwd)
	}
	if c.textOnly || c.agent.AgentCapabilities.SessionCapabilities.AdditionalDirectories == nil {
		return nil, nil
	}
	for _, dir := range additional {
		if !c.pathStyle.IsAbs(dir) {
			return nil, fmt.Errorf("acp: additional directory must be absolute: %q", dir)
		}
	}
	return additional, nil
}

func (c *Conn) sessionSystemPrompt(sp *SystemPrompt) *SystemPrompt {
	if c.textOnly || sp == nil || len(sp.Content) == 0 {
		return nil
	}
	caps := c.agent.AgentCapabilities.SessionCapabilities.SystemPrompt
	if caps == nil {
		return nil
	}
	switch sp.Mode {
	case SystemPromptAppend:
	case SystemPromptOverride:
		if caps.Mode == nil || caps.Mode.Override == nil {
			return nil
		}
	default:
		return nil
	}
	cloned := *sp
	cloned.Content = append([]ContentBlock(nil), sp.Content...)
	return &cloned
}

// CloseSession releases a session when the agent advertised session closing.
func (c *Conn) CloseSession(ctx context.Context, sessionID string) error {
	if c.agent.AgentCapabilities.SessionCapabilities.Close == nil {
		return ErrNotSupported
	}
	return c.call(ctx, "session/close", map[string]string{"sessionId": sessionID}, nil)
}

// Prompt starts a prompt turn and waits for the agent's stop reason. A session
// can have one active prompt at a time. Select optional content types using
// the agent's negotiated PromptCapabilities.
func (c *Conn) Prompt(ctx context.Context, sessionID string, blocks []ContentBlock) (StopReason, error) {
	finish, err := c.beginPrompt(ctx, sessionID)
	if err != nil {
		return "", err
	}
	defer finish()
	var result promptResult
	if err := c.call(ctx, "session/prompt", promptParams(sessionID, blocks), &result); err != nil {
		return "", err
	}
	return result.reason()
}

type promptResult struct {
	StopReason StopReason `json:"stopReason"`
}

func (result promptResult) reason() (StopReason, error) {
	if result.StopReason == "" {
		return "", fmt.Errorf("acp: session/prompt response is missing stopReason")
	}
	return result.StopReason, nil
}

func promptParams(sessionID string, blocks []ContentBlock) map[string]any {
	if blocks == nil {
		blocks = []ContentBlock{}
	}
	return map[string]any{"sessionId": sessionID, "prompt": blocks}
}

// SetMode selects an operating mode through the legacy session API.
func (c *Conn) SetMode(ctx context.Context, sessionID, modeID string) error {
	return c.call(ctx, "session/set_mode", map[string]string{"sessionId": sessionID, "modeId": modeID}, nil)
}

// SetModel selects a model through the legacy unstable session API.
func (c *Conn) SetModel(ctx context.Context, sessionID, modelID string) error {
	return c.call(ctx, "session/set_model", map[string]string{"sessionId": sessionID, "modelId": modelID}, nil)
}
