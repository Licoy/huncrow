package idemcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	defaultProtocolVersion = "2025-03-26"
	maxHTTPRequestBytes    = 64 * 1024
	httpReadHeaderTimeout  = 5 * time.Second
	httpIdleTimeout        = 60 * time.Second
	httpShutdownTimeout    = 2 * time.Second
)

var supportedProtocolVersions = []string{
	"2025-11-25",
	"2025-06-18",
	"2025-03-26",
	"2024-11-05",
}

// SessionHandle represents one registered chat session endpoint on a Server.
// Close unregisters the session and invalidates its bearer token immediately.
type SessionHandle struct {
	ID     string
	URL    string
	Token  string
	server *Server
}

// Close unregisters the session from its Server. Safe to call multiple times.
func (h SessionHandle) Close() {
	if h.server != nil && h.ID != "" {
		h.server.unregisterSession(h.ID)
	}
}

type registeredSession struct {
	id       string
	token    string
	provider Provider
}

// Server hosts an authenticated loopback Streamable HTTP MCP server for
// Huncrow's built-in read-only editor context tools. Safe for concurrent use.
type Server struct {
	version  string
	listener net.Listener
	httpSrv  *http.Server
	baseURL  string

	mu       sync.RWMutex
	closed   bool
	sessions map[string]*registeredSession

	closeOnce sync.Once
	closeErr  error
	wg        sync.WaitGroup
}

// NewServer starts a loopback HTTP MCP server bound to 127.0.0.1:0.
func NewServer(version string) (*Server, error) {
	if strings.TrimSpace(version) == "" {
		version = "0.0.0"
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("idemcp: listen loopback: %w", err)
	}
	s := &Server{
		version:  version,
		listener: ln,
		baseURL:  "http://" + ln.Addr().String(),
		sessions: make(map[string]*registeredSession),
	}
	s.httpSrv = &http.Server{
		Handler:           http.HandlerFunc(s.serveHTTP),
		ReadHeaderTimeout: httpReadHeaderTimeout,
		IdleTimeout:       httpIdleTimeout,
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		_ = s.httpSrv.Serve(ln)
	}()
	return s, nil
}

// RegisterSession allocates an isolated URL and 256-bit bearer token backed by provider.
func (s *Server) RegisterSession(provider Provider) (SessionHandle, error) {
	if provider == nil {
		return SessionHandle{}, errors.New("idemcp: provider is required")
	}
	id, err := randomHex(16)
	if err != nil {
		return SessionHandle{}, fmt.Errorf("idemcp: generate session id: %w", err)
	}
	token, err := randomHex(32)
	if err != nil {
		return SessionHandle{}, fmt.Errorf("idemcp: generate token: %w", err)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return SessionHandle{}, errors.New("idemcp: server is closed")
	}
	s.sessions[id] = &registeredSession{
		id:       id,
		token:    token,
		provider: provider,
	}
	s.mu.Unlock()
	return SessionHandle{
		ID:     id,
		URL:    s.baseURL + "/mcp/" + id,
		Token:  token,
		server: s,
	}, nil
}

func (s *Server) unregisterSession(id string) {
	s.mu.Lock()
	delete(s.sessions, id)
	s.mu.Unlock()
}

// Close shuts down the HTTP listener and revokes all registered sessions.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		clear(s.sessions)
		s.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
		defer cancel()
		err := s.httpSrv.Shutdown(ctx)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		s.wg.Wait()
		s.closeErr = err
	})
	return s.closeErr
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackHost(r.Host) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	// Reject browser cross-origin / DNS rebinding attempts outright; local MCP
	// clients do not send Origin headers.
	if r.Header.Get("Origin") != "" {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	sessionID, ok := strings.CutPrefix(r.URL.Path, "/mcp/")
	if !ok || sessionID == "" || strings.ContainsRune(sessionID, '/') {
		http.NotFound(w, r)
		return
	}
	sess := s.lookupSession(sessionID)
	if sess == nil {
		http.Error(w, "unknown session", http.StatusUnauthorized)
		return
	}
	if !authorizeBearer(r.Header.Get("Authorization"), sess.token) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	switch r.Method {
	case http.MethodGet:
		// This server does not emit unsolicited server-initiated SSE streams.
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost:
	default:
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxHTTPRequestBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		writeJSONRPC(w, http.StatusBadRequest, sess.id, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error"},
		})
		return
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		writeJSONRPC(w, http.StatusBadRequest, sess.id, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "empty body"},
		})
		return
	}

	if trimmed[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(trimmed, &batch); err != nil || len(batch) == 0 {
			writeJSONRPC(w, http.StatusBadRequest, sess.id, rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32600, Message: "invalid batch request"},
			})
			return
		}
		responses := make([]rpcResponse, 0, len(batch))
		for _, item := range batch {
			if resp, hasResp := s.handleRawMessage(r.Context(), sess, item); hasResp {
				responses = append(responses, resp)
			}
		}
		if len(responses) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSONRPC(w, http.StatusOK, sess.id, responses)
		return
	}

	resp, hasResp := s.handleRawMessage(r.Context(), sess, trimmed)
	if !hasResp {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSONRPC(w, http.StatusOK, sess.id, resp)
}

func (s *Server) lookupSession(id string) *registeredSession {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil
	}
	return s.sessions[id]
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *Server) handleRawMessage(ctx context.Context, sess *registeredSession, raw []byte) (rpcResponse, bool) {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error"},
		}, true
	}
	isNotification := len(bytes.TrimSpace(req.ID)) == 0
	if req.JSONRPC != "2.0" || req.Method == "" {
		if isNotification {
			return rpcResponse{}, false
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32600, Message: "invalid request"},
		}, true
	}

	switch req.Method {
	case "initialize":
		result := s.handleInitialize(req.Params)
		if isNotification {
			return rpcResponse{}, false
		}
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result}, true

	case "notifications/initialized", "notifications/cancelled", "notifications/roots/list_changed":
		return rpcResponse{}, false

	case "ping":
		if isNotification {
			return rpcResponse{}, false
		}
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true

	case "tools/list":
		if isNotification {
			return rpcResponse{}, false
		}
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": toolDefinitions()}}, true

	case "tools/call":
		if isNotification {
			return rpcResponse{}, false
		}
		res, rpcErr := s.handleToolCall(ctx, sess, req.Params)
		if rpcErr != nil {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}, true
		}
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: res}, true

	default:
		if isNotification || strings.HasPrefix(req.Method, "notifications/") {
			return rpcResponse{}, false
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method %q not found", req.Method)},
		}, true
	}
}

func (s *Server) handleInitialize(rawParams json.RawMessage) map[string]any {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(rawParams, &params)
	version := defaultProtocolVersion
	if slices.Contains(supportedProtocolVersions, params.ProtocolVersion) {
		version = params.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities": map[string]any{
			"tools": map[string]any{
				"listChanged": false,
			},
		},
		"serverInfo": map[string]any{
			"name":    ServerName,
			"title":   "Huncrow IDE",
			"version": s.version,
		},
		"instructions": ServerInstructions,
	}
}

type toolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    bool   `json:"readOnlyHint"`
	DestructiveHint bool   `json:"destructiveHint"`
	IdempotentHint  bool   `json:"idempotentHint"`
	OpenWorldHint   bool   `json:"openWorldHint"`
}

type toolDefinition struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description"`
	InputSchema map[string]any  `json:"inputSchema"`
	Annotations toolAnnotations `json:"annotations"`
}

func toolDefinitions() []toolDefinition {
	return []toolDefinition{
		{
			Name:        ToolGetActiveEditor,
			Title:       "Get Active Editor",
			Description: "Get the currently active file, cursor position, and selected text in the Huncrow editor. Call this whenever the user refers to the current file, selected code, cursor location, or says things like 'this code' or 'here' without naming a file. Does not return the full file contents; read the file separately if needed.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"include_selection_text": map[string]any{
						"type":        "boolean",
						"description": "Whether to include selected text content when a selection is active. Defaults to true.",
					},
				},
				"additionalProperties": false,
			},
			Annotations: toolAnnotations{
				Title:           "Get Active Editor",
				ReadOnlyHint:    true,
				DestructiveHint: false,
				IdempotentHint:  true,
				OpenWorldHint:   false,
			},
		},
		{
			Name:        ToolGetOpenEditors,
			Title:       "Get Open Editors",
			Description: "List all files currently open as tabs in the Huncrow editor workspace, including background tabs and split groups. Returns file paths and lightweight metadata only (no file contents). Call this when the user mentions open tabs, other open files, or related files they have open.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"group": map[string]any{
						"type":        "integer",
						"minimum":     0,
						"description": "Optional editor split group index to filter tabs (0 is primary, 1 is secondary). Omit to return all groups.",
					},
				},
				"additionalProperties": false,
			},
			Annotations: toolAnnotations{
				Title:           "Get Open Editors",
				ReadOnlyHint:    true,
				DestructiveHint: false,
				IdempotentHint:  true,
				OpenWorldHint:   false,
			},
		},
	}
}

type toolCallResult struct {
	Content []toolContentBlock `json:"content"`
	IsError bool               `json:"isError"`
}

type toolContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func (s *Server) handleToolCall(ctx context.Context, sess *registeredSession, rawParams json.RawMessage) (toolCallResult, *rpcError) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil || params.Name == "" {
		return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid tool call parameters"}
	}

	switch params.Name {
	case ToolGetActiveEditor:
		return s.callGetActiveEditor(ctx, sess, params.Arguments)
	case ToolGetOpenEditors:
		return s.callGetOpenEditors(ctx, sess, params.Arguments)
	default:
		return toolCallResult{}, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool %q", params.Name)}
	}
}

func (s *Server) callGetActiveEditor(ctx context.Context, sess *registeredSession, rawArgs json.RawMessage) (toolCallResult, *rpcError) {
	includeText := true
	if trimmed := bytes.TrimSpace(rawArgs); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var args struct {
			IncludeSelectionText *bool `json:"include_selection_text"`
		}
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid arguments for %s: %v", ToolGetActiveEditor, err)}
		}
		if args.IncludeSelectionText != nil {
			includeText = *args.IncludeSelectionText
		}
	}

	snap := sess.provider(ctx)
	if !snap.Available {
		return marshalToolJSON(disabledPayload(snap.Reason))
	}

	var active *ActiveEditor
	if snap.ActiveEditor != nil {
		cp := *snap.ActiveEditor
		if snap.ActiveEditor.Cursor != nil {
			cur := *snap.ActiveEditor.Cursor
			cp.Cursor = &cur
		}
		if len(snap.ActiveEditor.Selections) > 0 {
			cp.Selections = formatSelections(snap.ActiveEditor.Selections, includeText)
		}
		active = &cp
	}

	payload := struct {
		Available     bool          `json:"available"`
		WorkspaceRoot string        `json:"workspaceRoot,omitempty"`
		ActiveEditor  *ActiveEditor `json:"activeEditor"`
	}{
		Available:     true,
		WorkspaceRoot: snap.WorkspaceRoot,
		ActiveEditor:  active,
	}
	return marshalToolJSON(payload)
}

func (s *Server) callGetOpenEditors(ctx context.Context, sess *registeredSession, rawArgs json.RawMessage) (toolCallResult, *rpcError) {
	var filterGroup *int
	if trimmed := bytes.TrimSpace(rawArgs); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var args struct {
			Group *int `json:"group"`
		}
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid arguments for %s: %v", ToolGetOpenEditors, err)}
		}
		if args.Group != nil {
			if *args.Group < 0 {
				return toolCallResult{}, &rpcError{Code: -32602, Message: "group must be non-negative"}
			}
			filterGroup = args.Group
		}
	}

	snap := sess.provider(ctx)
	if !snap.Available {
		return marshalToolJSON(disabledPayload(snap.Reason))
	}

	tabs := make([]OpenTab, 0, len(snap.OpenTabs))
	for _, tab := range snap.OpenTabs {
		if filterGroup != nil && tab.Group != *filterGroup {
			continue
		}
		tabs = append(tabs, tab)
	}

	payload := struct {
		Available     bool      `json:"available"`
		WorkspaceRoot string    `json:"workspaceRoot,omitempty"`
		ActiveGroup   int       `json:"activeGroup"`
		Tabs          []OpenTab `json:"tabs"`
	}{
		Available:     true,
		WorkspaceRoot: snap.WorkspaceRoot,
		ActiveGroup:   snap.ActiveGroup,
		Tabs:          tabs,
	}
	return marshalToolJSON(payload)
}

func formatSelections(in []Selection, includeText bool) []Selection {
	out := make([]Selection, len(in))
	totalBytes := 0
	for _, sel := range in {
		n := sel.ByteLength
		if n == 0 {
			n = len(sel.Text)
		}
		totalBytes += n
	}
	tooLarge := totalBytes > MaxSelectionBytes
	for i, sel := range in {
		if sel.ByteLength == 0 {
			sel.ByteLength = len(sel.Text)
		}
		if !includeText {
			sel.Text = ""
			sel.Truncated = false
		} else if tooLarge || sel.Truncated {
			sel.Text = ""
			sel.Truncated = true
		}
		out[i] = sel
	}
	return out
}

func disabledPayload(reason string) map[string]any {
	if reason == "" {
		reason = ReasonUnavailable
	}
	msg := "Editor context is currently unavailable."
	switch reason {
	case ReasonDisabledInSettings:
		msg = "Editor context sharing is disabled in Huncrow settings."
	case ReasonDisabledForSession:
		msg = "Editor context sharing is paused by the user for this chat."
	case ReasonInactiveChat:
		msg = "This chat session is no longer active."
	}
	return map[string]any{
		"available": false,
		"reason":    reason,
		"message":   msg,
	}
}

func marshalToolJSON(v any) (toolCallResult, *rpcError) {
	data, err := json.Marshal(v)
	if err != nil {
		return toolCallResult{}, &rpcError{Code: -32603, Message: fmt.Sprintf("marshal tool result: %v", err)}
	}
	return toolCallResult{
		Content: []toolContentBlock{{Type: "text", Text: string(data)}},
		IsError: false,
	}, nil
}

func writeJSONRPC(w http.ResponseWriter, status int, sessionID string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if sessionID != "" {
		w.Header().Set("Mcp-Session-Id", sessionID)
	}
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func authorizeBearer(header, token string) bool {
	got, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || len(got) != len(token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

func isLoopbackHost(hostport string) bool {
	if hostport == "" {
		return false
	}
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func randomHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
