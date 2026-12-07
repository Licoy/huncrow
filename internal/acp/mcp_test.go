package acp

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func init() {
	fakeAgentInitialize["session-mcp-system-prompt"] = json.RawMessage(`{
		"protocolVersion":1,
		"agentCapabilities":{
			"loadSession":true,
			"mcpCapabilities":{"http":true},
			"sessionCapabilities":{"systemPrompt":{}}
		}
	}`)
	fakeAgentModes["session-mcp-system-prompt"] = fakeSessionMCPAndSystemPrompt

	fakeAgentInitialize["session-no-system-prompt"] = json.RawMessage(`{
		"protocolVersion":1,
		"agentCapabilities":{"loadSession":true}
	}`)
	fakeAgentModes["session-no-system-prompt"] = fakeSessionWithoutSystemPrompt
}

func fakeSessionMCPAndSystemPrompt(w *testWire) error {
	check := func(p map[string]json.RawMessage) bool {
		var servers []map[string]any
		if err := json.Unmarshal(p["mcpServers"], &servers); err != nil || len(servers) != 1 {
			return false
		}
		if servers[0]["type"] != "http" || servers[0]["name"] != "huncrow_ide" {
			return false
		}
		var sp SystemPrompt
		if err := json.Unmarshal(p["systemPrompt"], &sp); err != nil {
			return false
		}
		return sp.Mode == SystemPromptAppend && len(sp.Content) == 1 && sp.Content[0].Text == "use ide tools"
	}
	msg, err := expectSessionRequest(w, "session/new", check)
	if err != nil {
		return err
	}
	if err := w.send(testMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"sessionId":"s1"}`)}); err != nil {
		return err
	}
	msg, err = expectSessionRequest(w, "session/load", func(p map[string]json.RawMessage) bool {
		return check(p) && string(p["sessionId"]) == `"s1"`
	})
	if err != nil {
		return err
	}
	if err := w.send(testMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{}`)}); err != nil {
		return err
	}
	// Override mode is not advertised by this fixture, so systemPrompt must be omitted.
	msg, err = expectSessionRequest(w, "session/new", func(p map[string]json.RawMessage) bool {
		_, hasSP := p["systemPrompt"]
		return !hasSP
	})
	if err != nil {
		return err
	}
	return w.send(testMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"sessionId":"s2"}`)})
}

func fakeSessionWithoutSystemPrompt(w *testWire) error {
	msg, err := expectSessionRequest(w, "session/new", func(p map[string]json.RawMessage) bool {
		if _, hasSP := p["systemPrompt"]; hasSP {
			return false
		}
		var servers []map[string]any
		if err := json.Unmarshal(p["mcpServers"], &servers); err != nil || len(servers) != 1 {
			return false
		}
		_, hasType := servers[0]["type"]
		return !hasType && servers[0]["name"] == "huncrow_ide"
	})
	if err != nil {
		return err
	}
	return w.send(testMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"sessionId":"stdio-1"}`)})
}

func TestMCPEncoders(t *testing.T) {
	if _, err := StdioMCPServer("", "/bin/huncrow", nil, nil); err == nil {
		t.Fatal("expected error for empty stdio server name")
	}
	if _, err := StdioMCPServer("huncrow_ide", "", nil, nil); err == nil {
		t.Fatal("expected error for empty stdio command")
	}
	rawStdio, err := StdioMCPServer("huncrow_ide", "/abs/huncrow", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var stdioObj map[string]any
	if err := json.Unmarshal(rawStdio, &stdioObj); err != nil {
		t.Fatal(err)
	}
	if _, hasType := stdioObj["type"]; hasType {
		t.Fatalf("stdio MCP server must omit type in ACP v1: %s", rawStdio)
	}
	if stdioObj["name"] != "huncrow_ide" || stdioObj["command"] != "/abs/huncrow" {
		t.Fatalf("unexpected stdio fields: %s", rawStdio)
	}
	if string(rawStdio) != `{"name":"huncrow_ide","command":"/abs/huncrow","args":[],"env":[]}` {
		t.Fatalf("unexpected stdio JSON: %s", rawStdio)
	}

	if _, err := HTTPMCPServer("", "http://127.0.0.1:9999/mcp", nil); err == nil {
		t.Fatal("expected error for empty HTTP server name")
	}
	if _, err := HTTPMCPServer("huncrow_ide", "", nil); err == nil {
		t.Fatal("expected error for empty HTTP server url")
	}
	rawHTTP, err := HTTPMCPServer("huncrow_ide", "http://127.0.0.1:9999/mcp", []HTTPHeader{
		{Name: "Authorization", Value: "Bearer secret"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(rawHTTP) != `{"type":"http","name":"huncrow_ide","url":"http://127.0.0.1:9999/mcp","headers":[{"name":"Authorization","value":"Bearer secret"}]}` {
		t.Fatalf("unexpected HTTP JSON: %s", rawHTTP)
	}
}

func TestSessionMCPAndSystemPromptNegotiation(t *testing.T) {
	cwd := t.TempDir()
	httpSrv, err := HTTPMCPServer("huncrow_ide", "http://127.0.0.1:12345/mcp", nil)
	if err != nil {
		t.Fatal(err)
	}
	appendSP := &SystemPrompt{
		Mode:    SystemPromptAppend,
		Content: []ContentBlock{TextBlock("use ide tools")},
	}
	overrideSP := &SystemPrompt{
		Mode:    SystemPromptOverride,
		Content: []ContentBlock{TextBlock("override")},
	}

	conn, ctx := startSessionFixture(t, "session-mcp-system-prompt", nil)
	if _, err := conn.NewSession(ctx, NewSessionRequest{
		CWD:          cwd,
		MCPServers:   []json.RawMessage{httpSrv},
		SystemPrompt: appendSP,
	}); err != nil {
		t.Fatalf("NewSession with HTTP MCP + append systemPrompt: %v", err)
	}
	if _, err := conn.LoadSession(ctx, LoadSessionRequest{
		SessionID:    "s1",
		CWD:          cwd,
		MCPServers:   []json.RawMessage{httpSrv},
		SystemPrompt: appendSP,
	}); err != nil {
		t.Fatalf("LoadSession with HTTP MCP + append systemPrompt: %v", err)
	}
	if _, err := conn.NewSession(ctx, NewSessionRequest{
		CWD:          cwd,
		SystemPrompt: overrideSP,
	}); err != nil {
		t.Fatalf("NewSession omitting unsupported override systemPrompt: %v", err)
	}

	stdioSrv, err := StdioMCPServer("huncrow_ide", filepath.Join(cwd, "huncrow"), []string{"--huncrow-mcp-stdio"}, []EnvVariable{
		{Name: "HUNCROW_MCP_TOKEN", Value: "tok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	conn2, ctx2 := startSessionFixture(t, "session-no-system-prompt", nil)
	if _, err := conn2.NewSession(ctx2, NewSessionRequest{
		CWD:          cwd,
		MCPServers:   []json.RawMessage{stdioSrv},
		SystemPrompt: appendSP,
	}); err != nil {
		t.Fatalf("NewSession with stdio MCP and unadvertised systemPrompt: %v", err)
	}

	// Ensure textOnly still strips both MCPServers and SystemPrompt.
	spec := fakeSpec(t, "text-capabilities")
	conn3, ctx3 := startTextTestConn(t, spec, nil, WithTextOnly())
	if _, err := conn3.NewSession(ctx3, NewSessionRequest{
		CWD:          spec.Dir,
		MCPServers:   []json.RawMessage{httpSrv},
		SystemPrompt: appendSP,
	}); err != nil {
		t.Fatalf("textOnly NewSession: %v", err)
	}
	_ = fmt.Sprint(conn3.Agent().ProtocolVersion)
}
