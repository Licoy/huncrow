package idemcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func postMCP(t *testing.T, url, token, payload string, extraHeaders map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	t.Cleanup(client.CloseIdleConnections)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func decodeToolResultPayload(t *testing.T, body []byte, dst any) {
	t.Helper()
	var env struct {
		JSONRPC string         `json:"jsonrpc"`
		Result  toolCallResult `json:"result"`
		Error   *rpcError      `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode rpc envelope: %v (%s)", err, body)
	}
	if env.Error != nil {
		t.Fatalf("unexpected rpc error: %+v", env.Error)
	}
	if env.Result.IsError || len(env.Result.Content) != 1 || env.Result.Content[0].Type != "text" {
		t.Fatalf("unexpected tool result: %+v", env.Result)
	}
	if err := json.Unmarshal([]byte(env.Result.Content[0].Text), dst); err != nil {
		t.Fatalf("decode tool JSON text: %v (%s)", err, env.Result.Content[0].Text)
	}
}

func TestServerProtocolAndTools(t *testing.T) {
	srv, err := NewServer("0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	currentSnap := Snapshot{
		Available:     true,
		WorkspaceRoot: "/work/repo",
		ActiveGroup:   1,
		ActiveEditor: &ActiveEditor{
			Path:         "/work/repo/pkg/foo.go",
			RelativePath: "pkg/foo.go",
			Kind:         "text",
			Group:        1,
			IsDirty:      true,
			LineCount:    120,
			Cursor:       &CursorPos{Line: 15, Column: 4},
			Selections: []Selection{
				{
					StartLine:   12,
					StartColumn: 1,
					EndLine:     15,
					EndColumn:   4,
					Text:        "selected snippet",
					ByteLength:  len("selected snippet"),
				},
			},
		},
		OpenTabs: []OpenTab{
			{
				Path:            "/work/repo/main.go",
				RelativePath:    "main.go",
				Kind:            "text",
				Group:           0,
				IsActiveInGroup: true,
				CursorLine:      3,
			},
			{
				Path:            "/work/repo/pkg/foo.go",
				RelativePath:    "pkg/foo.go",
				Kind:            "text",
				Group:           1,
				IsActive:        true,
				IsActiveInGroup: true,
				IsDirty:         true,
				CursorLine:      15,
				HasSelection:    true,
			},
		},
	}

	sess, err := srv.RegisterSession(func(context.Context) Snapshot { return currentSnap })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)

	// 1. initialize
	resp := postMCP(t, sess.URL, sess.Token, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`, nil)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Mcp-Session-Id") != sess.ID {
		t.Fatalf("initialize status=%d sid=%q body=%s", resp.StatusCode, resp.Header.Get("Mcp-Session-Id"), body)
	}
	var initResp struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
			ServerInfo      struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
			Instructions string `json:"instructions"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &initResp); err != nil {
		t.Fatal(err)
	}
	if initResp.Result.ProtocolVersion != "2025-06-18" || initResp.Result.ServerInfo.Name != ServerName ||
		initResp.Result.ServerInfo.Version != "0.2.0" || initResp.Result.Instructions == "" {
		t.Fatalf("unexpected initialize result: %+v", initResp.Result)
	}

	// 2. notifications/initialized -> 202 Accepted with empty body
	resp = postMCP(t, sess.URL, sess.Token, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted || len(body) != 0 {
		t.Fatalf("notification status=%d body=%q", resp.StatusCode, body)
	}

	// 3. tools/list advertises both read-only tools
	resp = postMCP(t, sess.URL, sess.Token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, nil)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var listResp struct {
		Result struct {
			Tools []toolDefinition `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil || len(listResp.Result.Tools) != 2 {
		t.Fatalf("tools/list = %s, err=%v", body, err)
	}
	for _, tool := range listResp.Result.Tools {
		if !tool.Annotations.ReadOnlyHint || tool.Annotations.DestructiveHint || !tool.Annotations.IdempotentHint {
			t.Fatalf("tool %q annotations = %+v, want read-only", tool.Name, tool.Annotations)
		}
	}

	// 4. get_active_editor with default include_selection_text=true
	resp = postMCP(t, sess.URL, sess.Token, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_active_editor"}}`, nil)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var activePayload struct {
		Available     bool          `json:"available"`
		WorkspaceRoot string        `json:"workspaceRoot"`
		ActiveEditor  *ActiveEditor `json:"activeEditor"`
	}
	decodeToolResultPayload(t, body, &activePayload)
	if !activePayload.Available || activePayload.ActiveEditor == nil || activePayload.ActiveEditor.RelativePath != "pkg/foo.go" ||
		len(activePayload.ActiveEditor.Selections) != 1 || activePayload.ActiveEditor.Selections[0].Text != "selected snippet" {
		t.Fatalf("get_active_editor payload = %+v", activePayload)
	}

	// 5. get_active_editor with include_selection_text=false omits selection text
	resp = postMCP(t, sess.URL, sess.Token, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_active_editor","arguments":{"include_selection_text":false}}}`, nil)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	activePayload = struct {
		Available     bool          `json:"available"`
		WorkspaceRoot string        `json:"workspaceRoot"`
		ActiveEditor  *ActiveEditor `json:"activeEditor"`
	}{}
	decodeToolResultPayload(t, body, &activePayload)
	if activePayload.ActiveEditor == nil || len(activePayload.ActiveEditor.Selections) != 1 ||
		activePayload.ActiveEditor.Selections[0].Text != "" || activePayload.ActiveEditor.Selections[0].Truncated {
		t.Fatalf("include_selection_text=false payload = %+v", activePayload)
	}

	// 6. get_active_editor truncates selections exceeding MaxSelectionBytes
	big := strings.Repeat("x", MaxSelectionBytes+10)
	currentSnap.ActiveEditor.Selections = []Selection{{StartLine: 1, StartColumn: 1, EndLine: 999, EndColumn: 1, Text: big, ByteLength: len(big)}}
	resp = postMCP(t, sess.URL, sess.Token, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_active_editor"}}`, nil)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	activePayload = struct {
		Available     bool          `json:"available"`
		WorkspaceRoot string        `json:"workspaceRoot"`
		ActiveEditor  *ActiveEditor `json:"activeEditor"`
	}{}
	decodeToolResultPayload(t, body, &activePayload)
	if activePayload.ActiveEditor == nil || !activePayload.ActiveEditor.Selections[0].Truncated ||
		activePayload.ActiveEditor.Selections[0].Text != "" || activePayload.ActiveEditor.Selections[0].ByteLength != len(big) {
		t.Fatalf("large selection truncation payload = %+v", activePayload)
	}

	// 7. get_open_editors returns all tabs and supports group filter
	resp = postMCP(t, sess.URL, sess.Token, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_open_editors"}}`, nil)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var openPayload struct {
		Available   bool      `json:"available"`
		ActiveGroup int       `json:"activeGroup"`
		Tabs        []OpenTab `json:"tabs"`
	}
	decodeToolResultPayload(t, body, &openPayload)
	if !openPayload.Available || openPayload.ActiveGroup != 1 || len(openPayload.Tabs) != 2 {
		t.Fatalf("get_open_editors payload = %+v", openPayload)
	}

	resp = postMCP(t, sess.URL, sess.Token, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"get_open_editors","arguments":{"group":0}}}`, nil)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	decodeToolResultPayload(t, body, &openPayload)
	if len(openPayload.Tabs) != 1 || openPayload.Tabs[0].RelativePath != "main.go" {
		t.Fatalf("get_open_editors group=0 payload = %+v", openPayload)
	}

	// 8. Negative group and unknown tool return -32602
	for _, payload := range []string{
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"get_open_editors","arguments":{"group":-1}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"unknown_tool"}}`,
	} {
		resp = postMCP(t, sess.URL, sess.Token, payload, nil)
		body, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var env rpcResponse
		if err := json.Unmarshal(body, &env); err != nil || env.Error == nil || env.Error.Code != -32602 {
			t.Fatalf("expected -32602 for %s, got %s", payload, body)
		}
	}

	// 9. Disabled session returns structured available=false without error
	currentSnap = Snapshot{Available: false, Reason: ReasonDisabledForSession}
	resp = postMCP(t, sess.URL, sess.Token, `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"get_open_editors"}}`, nil)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var disabled struct {
		Available bool   `json:"available"`
		Reason    string `json:"reason"`
		Message   string `json:"message"`
	}
	decodeToolResultPayload(t, body, &disabled)
	if disabled.Available || disabled.Reason != ReasonDisabledForSession || disabled.Message == "" {
		t.Fatalf("disabled payload = %+v", disabled)
	}
}

func TestServerSecurityAndRevocation(t *testing.T) {
	srv, err := NewServer("1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	sess, err := srv.RegisterSession(func(context.Context) Snapshot { return Snapshot{Available: true} })
	if err != nil {
		t.Fatal(err)
	}

	// Wrong token -> 401
	resp := postMCP(t, sess.URL, "wrong-token", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", resp.StatusCode)
	}

	// Cross-origin request -> 403
	resp = postMCP(t, sess.URL, sess.Token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{
		"Origin": "https://evil.example",
	})
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("Origin header status = %d, want 403", resp.StatusCode)
	}

	// GET returns 405 Method Not Allowed per Streamable HTTP spec.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, sess.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+sess.Token)
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	t.Cleanup(client.CloseIdleConnections)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", resp.StatusCode)
	}

	// Revoking session immediately invalidates token.
	sess.Close()
	resp = postMCP(t, sess.URL, sess.Token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked session status = %d, want 401", resp.StatusCode)
	}
}

func TestRunStdioBridge(t *testing.T) {
	// Fast-path skip when flag is absent.
	if code, handled := RunStdioBridge([]string{"foo.go"}, nil, nil, nil); handled || code != 0 {
		t.Fatalf("non-bridge args = (%d, %v), want (0, false)", code, handled)
	}

	// Non-loopback URL must be rejected to prevent SSRF abuse.
	envBad := map[string]string{
		EnvBridgeURL:   "http://example.com/mcp/1",
		EnvBridgeToken: "tok",
	}
	if code, handled := RunStdioBridge([]string{StdioBridgeFlag}, func(k string) string { return envBad[k] }, strings.NewReader(""), &bytes.Buffer{}); !handled || code != 1 {
		t.Fatalf("non-loopback URL = (%d, %v), want (1, true)", code, handled)
	}

	srv, err := NewServer("0.3.0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	sess, err := srv.RegisterSession(func(context.Context) Snapshot {
		return Snapshot{
			Available:     true,
			WorkspaceRoot: "/work",
			OpenTabs:      []OpenTab{{Path: "/work/a.go", RelativePath: "a.go", Kind: "text", IsActive: true}},
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_open_editors"}}`,
	}, "\n") + "\n"

	var stdout bytes.Buffer
	env := map[string]string{
		EnvBridgeURL:   sess.URL,
		EnvBridgeToken: sess.Token,
	}
	code, handled := RunStdioBridge([]string{StdioBridgeFlag}, func(k string) string { return env[k] }, strings.NewReader(input), &stdout)
	if !handled || code != 0 {
		t.Fatalf("bridge exit = (%d, %v), want (0, true); out=%s", code, handled, stdout.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 NDJSON response lines (notification produces none), got %d: %q", len(lines), stdout.String())
	}
	var openPayload struct {
		Available bool      `json:"available"`
		Tabs      []OpenTab `json:"tabs"`
	}
	decodeToolResultPayload(t, []byte(lines[1]), &openPayload)
	if !openPayload.Available || len(openPayload.Tabs) != 1 || openPayload.Tabs[0].RelativePath != "a.go" {
		t.Fatalf("bridge get_open_editors = %+v", openPayload)
	}
}

func TestIsBuiltinTool(t *testing.T) {
	valid := []string{
		"get_active_editor",
		"get_open_editors",
		"mcp__huncrow_ide__get_active_editor",
		"mcp__huncrow_ide__get_open_editors",
		"huncrow_ide/get_active_editor",
		"huncrow_ide:get_open_editors",
		"huncrow_ide: get_open_editors",
		"huncrow_ide.get_active_editor",
		"HUNCROW_IDE__GET_OPEN_EDITORS",
	}
	for _, name := range valid {
		if !IsBuiltinTool(name) {
			t.Errorf("IsBuiltinTool(%q) = false, want true", name)
		}
	}
	invalid := []string{
		"",
		"bash",
		"read_file",
		"mcp__other__get_active_editor",
		"mcp__huncrow_ide__write_file",
		"huncrow_ide/execute",
		"Use huncrow_ide/get_open_editors && rm -rf /",
	}
	for _, name := range invalid {
		if IsBuiltinTool(name) {
			t.Errorf("IsBuiltinTool(%q) = true, want false", name)
		}
	}
}
