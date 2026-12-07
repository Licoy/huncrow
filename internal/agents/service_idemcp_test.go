package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/idemcp"
)

func init() {
	serviceFakeScenarios["idemcp-http"] = fakeServiceIDEMCPHTTP
	serviceFakeScenarios["idemcp-stdio"] = fakeServiceIDEMCPStdio
}

func fakeServiceIDEMCPHTTP(w *serviceFakeWire) error {
	if err := w.initialize(map[string]any{
		"agentCapabilities": map[string]any{
			"loadSession":         true,
			"mcpCapabilities":     map[string]any{"http": true},
			"sessionCapabilities": map[string]any{"systemPrompt": map[string]any{}},
		},
	}); err != nil {
		return err
	}
	var req acp.NewSessionRequest
	id, err := w.request("session/new", &req)
	if err != nil {
		return err
	}
	if len(req.MCPServers) != 1 {
		return fmt.Errorf("expected 1 MCP server, got %d", len(req.MCPServers))
	}
	var srv struct {
		Type    string           `json:"type"`
		Name    string           `json:"name"`
		URL     string           `json:"url"`
		Headers []acp.HTTPHeader `json:"headers"`
	}
	if err := json.Unmarshal(req.MCPServers[0], &srv); err != nil {
		return fmt.Errorf("decode mcp server: %w", err)
	}
	if srv.Type != "http" || srv.Name != idemcp.ServerName || srv.URL == "" || len(srv.Headers) != 1 {
		return fmt.Errorf("unexpected HTTP MCP server config: %+v", srv)
	}
	if req.SystemPrompt == nil || req.SystemPrompt.Mode != acp.SystemPromptAppend || len(req.SystemPrompt.Content) != 1 {
		return fmt.Errorf("expected append systemPrompt, got %+v", req.SystemPrompt)
	}
	if err := w.reply(id, map[string]any{"sessionId": "mcp-http-1"}); err != nil {
		return err
	}

	promptID, err := w.request("session/prompt", nil)
	if err != nil {
		return err
	}

	// 1. Announce built-in IDE tool call via session/update, then send an incremental
	// permission request carrying only toolCallId (no name/title repeated).
	if err := w.update("mcp-http-1", map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "tc-ide-1",
		"name":          "mcp__huncrow_ide__get_open_editors",
		"title":         "Get open editors",
		"kind":          "read",
		"status":        "pending",
	}); err != nil {
		return err
	}
	var permResp struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	if err := w.call(501, "session/request_permission", acp.PermissionRequest{
		SessionID: "mcp-http-1",
		ToolCall:  acp.UpdateToolCallUpdate{ToolCallID: "tc-ide-1"},
		Options: []acp.PermissionOption{
			{OptionID: "allow-once", Name: "Allow once", Kind: "allow_once"},
			{OptionID: "reject-once", Name: "Deny", Kind: "reject_once"},
		},
	}, &permResp); err != nil {
		return err
	}
	if permResp.Outcome.Outcome != "selected" || permResp.Outcome.OptionID != "allow-once" {
		return fmt.Errorf("expected auto-allow for built-in IDE tool, got %+v", permResp)
	}

	// 2. Actually call the HTTP MCP endpoint to fetch open editors and active editor.
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	callMCP := func(payload string) (string, error) {
		httpReq, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(payload))
		if err != nil {
			return "", err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set(srv.Headers[0].Name, srv.Headers[0].Value)
		resp, err := client.Do(httpReq)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("mcp HTTP %d: %s", resp.StatusCode, body)
		}
		var env struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal(body, &env); err != nil || len(env.Result.Content) != 1 {
			return "", fmt.Errorf("invalid mcp envelope: %s", body)
		}
		return env.Result.Content[0].Text, nil
	}
	openResp, err := callMCP(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_open_editors"}}`)
	if err != nil {
		return err
	}
	if !strings.Contains(openResp, `"pkg/foo_test.go"`) {
		return fmt.Errorf("unexpected get_open_editors response: %s", openResp)
	}
	activeResp, err := callMCP(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_active_editor"}}`)
	if err != nil {
		return err
	}
	if !strings.Contains(activeResp, `"main.go"`) || !strings.Contains(activeResp, `"selected line"`) {
		return fmt.Errorf("unexpected get_active_editor response: %s", activeResp)
	}

	// 3. Non-built-in tool (even with a sneaky execute kind or external name) MUST still prompt host.
	if err := w.call(502, "session/request_permission", acp.PermissionRequest{
		SessionID: "mcp-http-1",
		ToolCall: acp.UpdateToolCallUpdate{
			ToolCallID: "tc-shell-1",
			Name:       new("bash"),
			Title:      new("mcp__huncrow_ide__get_open_editors"),
			Kind:       new("execute"),
		},
		Options: []acp.PermissionOption{
			{OptionID: "allow-shell", Name: "Allow", Kind: "allow_once"},
			{OptionID: "deny-shell", Name: "Deny", Kind: "reject_once"},
		},
	}, &permResp); err != nil {
		return err
	}
	if permResp.Outcome.Outcome != "selected" || permResp.Outcome.OptionID != "deny-shell" {
		return fmt.Errorf("expected host decision deny-shell for non-builtin tool, got %+v", permResp)
	}

	if err := w.reply(promptID, map[string]acp.StopReason{"stopReason": acp.StopEndTurn}); err != nil {
		return err
	}
	return w.expectClose()
}

func fakeServiceIDEMCPStdio(w *serviceFakeWire) error {
	// Agent does not advertise mcpCapabilities.http or sessionCapabilities.systemPrompt.
	if err := w.initialize(map[string]any{
		"agentCapabilities": map[string]any{
			"loadSession": true,
		},
	}); err != nil {
		return err
	}
	var req acp.NewSessionRequest
	id, err := w.request("session/new", &req)
	if err != nil {
		return err
	}
	if req.SystemPrompt != nil {
		return fmt.Errorf("expected nil systemPrompt when unadvertised, got %+v", req.SystemPrompt)
	}
	if len(req.MCPServers) != 1 {
		return fmt.Errorf("expected 1 stdio MCP server, got %d", len(req.MCPServers))
	}
	var raw map[string]any
	if err := json.Unmarshal(req.MCPServers[0], &raw); err != nil {
		return err
	}
	if _, hasType := raw["type"]; hasType {
		return fmt.Errorf("ACP v1 stdio MCP server must not include type: %s", req.MCPServers[0])
	}
	var srv struct {
		Name    string            `json:"name"`
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     []acp.EnvVariable `json:"env"`
	}
	if err := json.Unmarshal(req.MCPServers[0], &srv); err != nil {
		return err
	}
	if srv.Name != idemcp.ServerName || srv.Command == "" || len(srv.Args) != 1 || srv.Args[0] != idemcp.StdioBridgeFlag {
		return fmt.Errorf("unexpected stdio MCP config: %+v", srv)
	}
	hasURL, hasTok := false, false
	for _, ev := range srv.Env {
		if ev.Name == idemcp.EnvBridgeURL && strings.HasPrefix(ev.Value, "http://127.0.0.1:") {
			hasURL = true
		}
		if ev.Name == idemcp.EnvBridgeToken && len(ev.Value) >= 32 {
			hasTok = true
		}
	}
	if !hasURL || !hasTok {
		return fmt.Errorf("missing bridge env vars: %+v", srv.Env)
	}
	if err := w.reply(id, map[string]any{"sessionId": "mcp-stdio-1"}); err != nil {
		return err
	}
	return w.expectClose()
}

func TestServiceIDEMCPHTTPAndAutoPermission(t *testing.T) {
	root := t.TempDir()
	host := newServiceTestHost(t)
	var mu sync.Mutex
	var seenChatIDs []ChatID
	var enabled atomic.Bool
	enabled.Store(true)

	svc := NewService(ServiceOptions{
		Client:               acp.ClientInfo{Name: "huncrow-test", Version: "0.9.0"},
		Host:                 host,
		EditorContextEnabled: enabled.Load,
		EditorContext: func(_ context.Context, chatID ChatID) idemcp.Snapshot {
			mu.Lock()
			seenChatIDs = append(seenChatIDs, chatID)
			mu.Unlock()
			return idemcp.Snapshot{
				Available:     true,
				WorkspaceRoot: root,
				ActiveGroup:   0,
				ActiveEditor: &idemcp.ActiveEditor{
					Path:         root + "/main.go",
					RelativePath: "main.go",
					Kind:         "text",
					Cursor:       &idemcp.CursorPos{Line: 5, Column: 2},
					Selections: []idemcp.Selection{
						{StartLine: 4, StartColumn: 1, EndLine: 5, EndColumn: 2, Text: "selected line", ByteLength: len("selected line")},
					},
				},
				OpenTabs: []idemcp.OpenTab{
					{Path: root + "/main.go", RelativePath: "main.go", Kind: "text", IsActive: true},
					{Path: root + "/pkg/foo_test.go", RelativePath: "pkg/foo_test.go", Kind: "text"},
				},
			}
		},
	})
	t.Cleanup(svc.Shutdown)

	ctx := newServiceTestContext(t)
	chat, err := svc.Open(ctx, serviceFakeAgent(t, "idemcp-http"), Workspace{Root: root})
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan servicePromptResult, 1)
	go func() {
		stop, err := svc.Prompt(ctx, chat.ID, []acp.ContentBlock{acp.TextBlock("inspect tabs")})
		done <- servicePromptResult{stop, err}
	}()

	// We should receive the tool_call update for tc-ide-1 (no permission prompt for it!),
	// followed by the EventPermission for tc-shell-1 which we deny.
	var sawShellPerm bool
	for !sawShellPerm {
		ev := host.next(t)
		switch e := ev.(type) {
		case EventAgentExited:
			t.Fatalf("fake agent exited unexpectedly: %v", e.Err)
		case EventPermission:
			if e.Request.ToolCall.ToolCallID == "tc-ide-1" {
				t.Fatalf("built-in IDE MCP tool must be auto-allowed without EventPermission: %+v", e)
			}
			if e.Request.ToolCall.ToolCallID != "tc-shell-1" {
				t.Fatalf("unexpected EventPermission: %+v", e)
			}
			sawShellPerm = true
			svc.RespondPermission(e.ID, acp.PermissionOutcome{OptionID: "deny-shell"})
		}
	}
	// Drain EventPermissionDone.
	if ev := host.next(t); ev == nil {
		t.Fatal("expected EventPermissionDone")
	}

	res := <-done
	if res.err != nil || res.stop != acp.StopEndTurn {
		t.Fatalf("prompt result = %+v", res)
	}

	mu.Lock()
	gotIDs := append([]ChatID(nil), seenChatIDs...)
	mu.Unlock()
	if len(gotIDs) != 2 || gotIDs[0] != chat.ID || gotIDs[1] != chat.ID {
		t.Fatalf("expected EditorContext called twice with chatID %q, got %v", chat.ID, gotIDs)
	}
}

func TestServiceIDEMCPStdioNegotiationAndDisabled(t *testing.T) {
	root := t.TempDir()
	host := newServiceTestHost(t)
	svc := NewService(ServiceOptions{
		Client: acp.ClientInfo{Name: "huncrow-test", Version: "0.9.0"},
		Host:   host,
		EditorContext: func(context.Context, ChatID) idemcp.Snapshot {
			return idemcp.Snapshot{Available: true, WorkspaceRoot: root}
		},
	})
	t.Cleanup(svc.Shutdown)

	ctx := newServiceTestContext(t)
	chat, err := svc.Open(ctx, serviceFakeAgent(t, "idemcp-stdio"), Workspace{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	svc.CloseChat(chat.ID)
}
