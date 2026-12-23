package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Licoy/huncrow/internal/acp"
)

const (
	serviceCloseMarkerEnv = "HUNCROW_SERVICE_TEST_CLOSE_MARKER"
	serviceCrashMessage   = "fake agent crashed on request"
	serviceReplayTail     = "one more question<ide_context kind=\"file\" path=\"/work/view.go\" line=\"2\" implicit=\"true\">\nThe user is viewing"
)

func init() {
	serviceFakeScenarios["lifecycle"] = fakeServiceLifecycle
	serviceFakeScenarios["replay"] = fakeServiceReplay
	serviceFakeScenarios["sessions"] = fakeServiceSessions
	serviceFakeScenarios["background-updates"] = fakeServiceBackgroundUpdates
}

func fakeServiceLifecycle(w *serviceFakeWire) error {
	if err := w.initialize(map[string]any{
		"agentInfo":         acp.ClientInfo{Name: "lifecycle-fixture", Version: strconv.Itoa(os.Getpid())},
		"agentCapabilities": map[string]any{"sessionCapabilities": map[string]any{"additionalDirectories": map[string]any{}}},
	}); err != nil {
		return err
	}
	nextSession := 0
	for {
		msg, err := w.read()
		if err == io.EOF {
			if marker := os.Getenv(serviceCloseMarkerEnv); marker != "" {
				return os.WriteFile(marker, []byte("closed"), 0o600)
			}
			return nil
		}
		if err != nil {
			return err
		}
		switch msg.Method {
		case "session/new":
			var req acp.NewSessionRequest
			if err := json.Unmarshal(msg.Params, &req); err != nil {
				return err
			}
			if !filepath.IsAbs(req.CWD) || req.MCPServers == nil {
				return fmt.Errorf("unexpected session/new params: %s", msg.Params)
			}
			nextSession++
			if err := w.reply(msg.ID, map[string]any{"sessionId": strconv.Itoa(nextSession)}); err != nil {
				return err
			}
		case "session/prompt":
			if err := fakeLifecyclePrompt(w, msg); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unexpected lifecycle request %q", msg.Method)
		}
	}
}

func fakeLifecyclePrompt(w *serviceFakeWire, msg serviceFakeMessage) error {
	var req struct {
		SessionID string             `json:"sessionId"`
		Prompt    []acp.ContentBlock `json:"prompt"`
	}
	if err := json.Unmarshal(msg.Params, &req); err != nil {
		return err
	}
	if req.SessionID == "" || len(req.Prompt) != 1 || req.Prompt[0].Type != "text" {
		return fmt.Errorf("unexpected prompt params: %s", msg.Params)
	}
	switch req.Prompt[0].Text {
	case "crash":
		return errors.New(serviceCrashMessage)
	case "alive":
		return w.reply(msg.ID, map[string]any{"stopReason": "end_turn"})
	default:
		return fmt.Errorf("unexpected prompt: %q", req.Prompt[0].Text)
	}
}

func fakeServiceReplay(w *serviceFakeWire) error {
	if err := w.initialize(map[string]any{"agentCapabilities": map[string]any{"loadSession": true}}); err != nil {
		return err
	}
	id, err := w.request("session/new", nil)
	if err != nil {
		return err
	}
	if err := w.update("live", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"early 1"}}`)); err != nil {
		return err
	}
	if err := w.update("live", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"early 2"}}`)); err != nil {
		return err
	}
	if err := w.reply(id, map[string]any{"sessionId": "live"}); err != nil {
		return err
	}
	if err := w.update("live", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"live 3"}}`)); err != nil {
		return err
	}
	var load acp.LoadSessionRequest
	id, err = w.request("session/load", &load)
	if err != nil {
		return err
	}
	if load.SessionID != "history" || !filepath.IsAbs(load.CWD) {
		return fmt.Errorf("unexpected load request: %+v", load)
	}
	if err := w.update("history", json.RawMessage(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"previous question"}}`)); err != nil {
		return err
	}
	if err := w.update("history", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"previous answer"}}`)); err != nil {
		return err
	}
	if err := w.update("history", map[string]any{
		"sessionUpdate": "user_message_chunk", "content": acp.TextBlock(serviceReplayTail),
	}); err != nil {
		return err
	}
	if err := w.reply(id, map[string]any{}); err != nil {
		return err
	}
	return w.expectClose()
}

func fakeServiceSessions(w *serviceFakeWire) error {
	if err := w.initialize(map[string]any{
		"agentCapabilities": map[string]any{"sessionCapabilities": map[string]any{"list": map[string]any{}}},
	}); err != nil {
		return err
	}
	var cwd string
	for _, page := range []struct{ cursor, sessionID, nextCursor string }{
		{sessionID: "first", nextCursor: "cursor+2="},
		{cursor: "cursor+2=", sessionID: "second"},
	} {
		var req acp.ListSessionsRequest
		id, err := w.request("session/list", &req)
		if err != nil {
			return err
		}
		if req.Cursor != page.cursor || !filepath.IsAbs(req.CWD) || (cwd != "" && req.CWD != cwd) {
			return fmt.Errorf("unexpected list request: %+v", req)
		}
		cwd = req.CWD
		result := acp.ListSessionsResponse{Sessions: []acp.SessionSummary{{SessionID: page.sessionID, CWD: cwd}}, NextCursor: page.nextCursor}
		if err := w.reply(id, result); err != nil {
			return err
		}
	}
	return w.expectClose()
}

// fakeServiceBackgroundUpdates reports on a session it already has while opening
// another, whose response waits for the client to have received that report.
func fakeServiceBackgroundUpdates(w *serviceFakeWire) error {
	if err := w.initialize(nil); err != nil {
		return err
	}
	id, err := w.request("session/new", nil)
	if err != nil {
		return err
	}
	if err := w.reply(id, map[string]any{"sessionId": "first"}); err != nil {
		return err
	}
	if id, err = w.request("session/new", nil); err != nil {
		return err
	}
	for _, u := range [][2]string{{"second", "early 1"}, {"first", "busy 1"}, {"second", "early 2"}, {"first", "busy 2"}} {
		if err := w.update(u[0], map[string]any{"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock(u[1])}); err != nil {
			return err
		}
	}
	if msg, err := w.read(); err != nil || msg.Method != "session/cancel" {
		return fmt.Errorf("expected the client's cancel, got %q: %v", msg.Method, err)
	}
	if err := w.reply(id, map[string]any{"sessionId": "second"}); err != nil {
		return err
	}
	return w.expectClose()
}
