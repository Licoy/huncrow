package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
)

const (
	textFakeLog        = "HUNCROW_TEXT_TEST_LOG"
	textFakeMode       = "HUNCROW_TEXT_TEST_MODE"
	textFakeNewGate    = "HUNCROW_TEXT_TEST_NEW_GATE"
	textFakeTurnGate   = "HUNCROW_TEXT_TEST_TURN_GATE"
	textFakeSensitive  = "fixture-private-prompt-model-or-credential"
	textFakeEarlyReply = "early-prompt-reply"
)

type textWireEvent struct {
	Method, Session, Value, Dir string
	PID                         int
}

type textFake struct {
	*serviceFakeWire
	private bool
	dir     string
	mode    string
	next    int
	active  string
}

func init() { serviceFakeScenarios["text-service"] = fakeServiceText }

func fakeServiceText(w *serviceFakeWire) error {
	f := &textFake{serviceFakeWire: w, mode: os.Getenv(textFakeMode)}
	if err := f.initializeText(); err != nil {
		return err
	}
	for {
		msg, err := w.read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := f.handle(msg); err != nil {
			return err
		}
		if f.private && f.mode == textFakeEarlyReply && msg.Method == "session/new" {
			return f.replyBeforeReadingPrompt()
		}
	}
}

func (f *textFake) initializeText() error {
	var params struct {
		ProtocolVersion int            `json:"protocolVersion"`
		Client          acp.ClientInfo `json:"clientInfo"`
		Caps            struct {
			Files    map[string]bool `json:"fs"`
			Terminal *bool           `json:"terminal"`
			Auth     map[string]bool `json:"auth"`
		} `json:"clientCapabilities"`
	}
	id, err := f.request("initialize", &params)
	if err != nil {
		return err
	}
	read, hasRead := params.Caps.Files["readTextFile"]
	write, hasWrite := params.Caps.Files["writeTextFile"]
	auth, hasAuth := params.Caps.Auth["terminal"]
	if params.ProtocolVersion != 1 || params.Client.Name == "" || !hasRead || !hasWrite || !hasAuth ||
		read != write || read != auth || params.Caps.Terminal == nil || *params.Caps.Terminal {
		return errors.New("unexpected client capability flags")
	}
	f.private = !read
	f.dir, err = os.Getwd()
	if err != nil {
		return err
	}
	if err := f.log("initialize", "", strconv.FormatBool(f.private)); err != nil {
		return err
	}
	closeCapability := map[string]any{}
	if f.mode == "no-close" || f.mode == textFakeEarlyReply {
		closeCapability = nil
	}
	return f.reply(id, map[string]any{
		"protocolVersion": 1,
		"agentCapabilities": map[string]any{"sessionCapabilities": map[string]any{
			"close": closeCapability, "list": map[string]any{}, "additionalDirectories": map[string]any{},
		}},
		"agentInfo":   acp.ClientInfo{Name: "text fixture", Version: strconv.Itoa(os.Getpid())},
		"authMethods": []map[string]string{{"id": "login", "name": "Test sign-in"}},
	})
}

func (f *textFake) log(method, session, value string) error {
	file, err := os.OpenFile(os.Getenv(textFakeLog), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(file).Encode(textWireEvent{method, session, value, f.dir, os.Getpid()})
	return errors.Join(err, file.Close())
}

func (f *textFake) handle(msg serviceFakeMessage) error {
	var req struct {
		SessionID string             `json:"sessionId"`
		ConfigID  string             `json:"configId"`
		Value     string             `json:"value"`
		ModelID   string             `json:"modelId"`
		Prompt    []acp.ContentBlock `json:"prompt"`
	}
	if err := json.Unmarshal(msg.Params, &req); err != nil {
		return err
	}
	switch msg.Method {
	case "session/new":
		return f.newSession(msg)
	case "session/list":
		return f.listSessions(msg)
	case "session/close", "session/cancel", "session/prompt", "session/set_config_option", "session/set_model":
		if req.SessionID == "" || req.SessionID != f.active {
			return errors.New("request did not target the current session")
		}
	default:
		return fmt.Errorf("unexpected request method %q", msg.Method)
	}
	switch msg.Method {
	case "session/close":
		if f.mode == "no-close" {
			return errors.New("session/close was not advertised")
		}
		f.active = ""
		if err := f.log("close", req.SessionID, ""); err != nil {
			return err
		}
		return f.reply(msg.ID, map[string]any{})
	case "session/cancel":
		return f.log("cancel", req.SessionID, "after prompt reply")
	case "session/set_model":
		if err := f.log("set_model", req.SessionID, req.ModelID); err != nil {
			return err
		}
		return f.reply(msg.ID, map[string]any{})
	case "session/set_config_option":
		return f.setOption(msg, req.ConfigID, req.Value)
	case "session/prompt":
		if len(req.Prompt) != 1 || req.Prompt[0].Type != "text" {
			return errors.New("expected one text prompt block")
		}
		return f.prompt(msg, req.Prompt[0].Text)
	default:
		return errors.New("unhandled request")
	}
}

func (f *textFake) newSession(msg serviceFakeMessage) error {
	var req acp.NewSessionRequest
	if err := json.Unmarshal(msg.Params, &req); err != nil {
		return err
	}
	if !filepath.IsAbs(req.CWD) || req.MCPServers == nil || len(req.MCPServers) != 0 {
		return errors.New("invalid session/new paths or MCP servers")
	}
	if f.private {
		// Resolve both sides: Windows runners report TEMP as an 8.3 short
		// path, which EvalSymlinks expands but Getwd keeps.
		cwd, err := filepath.EvalSymlinks(req.CWD)
		dir, wdErr := filepath.EvalSymlinks(f.dir)
		entries, dirErr := os.ReadDir(req.CWD)
		if err != nil || wdErr != nil || dirErr != nil || !strings.EqualFold(cwd, dir) || len(entries) != 0 || len(req.AdditionalDirectories) != 0 {
			return errors.New("background session did not use an empty private working directory")
		}
		if f.active != "" && f.mode != "no-close" {
			return errors.New("prior session was not closed")
		}
	}
	f.next++
	f.active = fmt.Sprintf("%d-%d", os.Getpid(), f.next)
	if err := f.log("new", f.active, strconv.FormatBool(f.private)); err != nil {
		return err
	}
	if f.private {
		if err := textFakeWaitGate(os.Getenv(textFakeNewGate)); err != nil {
			return err
		}
	}
	if f.mode == "auth-new" {
		return f.replyError(msg.ID, acp.RPCError{Code: -32000, Message: textFakeSensitive, Data: json.RawMessage(`"` + textFakeSensitive + `"`)})
	}
	state, err := f.sessionOptions()
	if err != nil {
		return err
	}
	state["sessionId"] = f.active
	if err := f.chunk(f.active, "agent_message_chunk", acp.TextBlock("before prompt")); err != nil {
		return err
	}
	return f.reply(msg.ID, state)
}

func (f *textFake) sessionOptions() (map[string]any, error) {
	state := make(map[string]any)
	switch f.mode {
	case "early-tool":
		if f.next == 1 {
			return state, f.update(f.active, map[string]string{"sessionUpdate": "tool_call", "toolCallId": "early-tool"})
		}
	case "modern":
		// The model option exists only in the update sent before the response.
		state["configOptions"] = []any{}
		return state, f.update(f.active, map[string]any{
			"sessionUpdate": "config_option_update", "configOptions": fakeModernOptions("basic", "low"),
		})
	case "legacy":
		state["models"] = map[string]any{"currentModelId": "basic", "availableModels": []map[string]string{
			{"modelId": "basic", "name": "Basic"}, {"modelId": "advanced", "name": "Advanced"},
		}}
		state["modes"] = map[string]any{"currentModeId": "default", "availableModes": []map[string]string{
			{"id": "default", "name": "Default"},
		}}
	}
	return state, nil
}

func fakeModernOptions(model, effort string) []any {
	choices := []map[string]string{{"value": "low"}}
	if model == "advanced" {
		choices = []map[string]string{{"value": "medium"}, {"value": "high"}}
	}
	return []any{
		map[string]any{"id": "model-id", "type": "select", "category": "model", "currentValue": model,
			"options": []any{map[string]string{"value": "basic"}, map[string]any{
				"group": "premium", "name": "Premium", "options": []map[string]string{{"value": "advanced"}},
			}}},
		map[string]any{"id": "effort-id", "type": "select", "category": "thought_level", "currentValue": effort, "options": choices},
		map[string]any{"id": "speed-id", "type": "select", "category": "speed", "currentValue": "normal", "options": []map[string]string{{"value": "normal"}}},
	}
}

func (f *textFake) setOption(msg serviceFakeMessage, id, value string) error {
	if err := f.log("set_config_option", f.active, id+"="+value); err != nil {
		return err
	}
	var opts []any
	switch {
	case id == "model-id" && value == "advanced":
		if err := f.update(f.active, map[string]any{
			"sessionUpdate": "config_option_update", "configOptions": fakeModernOptions("basic", "low"),
		}); err != nil {
			return err
		}
		opts = fakeModernOptions(value, "medium")
	case id == "effort-id" && value == "high":
		opts = fakeModernOptions("advanced", value)
	case id == "effort-id" && value == "low":
		opts = fakeModernOptions("basic", value)
	default:
		return errors.New("invalid option RPC")
	}
	return f.reply(msg.ID, map[string]any{"configOptions": opts})
}

func textFakeWaitGate(path string) error {
	if path == "" {
		return nil
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		time.Sleep(time.Millisecond)
	}
	return errors.New("timed out waiting for test gate")
}
