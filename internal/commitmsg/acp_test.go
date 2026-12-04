package commitmsg

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
)

const helperACPEnv = "HUNCROW_COMMITMSG_TEST_ACP"

func testACPBackend(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	svc := agents.NewService(agents.ServiceOptions{
		Client: acp.ClientInfo{Name: "commitmsg test"}, PrivateSessionDir: t.TempDir(),
	})
	t.Cleanup(svc.Shutdown)
	agent := agents.Agent{ID: "test-agent", Launch: agents.LaunchCommand{
		Command: executable, Args: []string{"-test.run=^TestCommitmsgACPHelper$"},
		Env: []string{helperACPEnv + "=1", "GORACE=atexit_sleep_ms=0", "HOME=" + home,
			"XDG_CONFIG_HOME=" + home, "USERPROFILE=" + home},
	}}
	target := TargetSpec{Kind: BackendACP, Agent: agent, Model: "chosen-model", ThoughtLevel: "high"}
	backend := NewBackend(target, svc, nil, nil)
	agent.Launch.Args[0] = "-test.run=^nonexistent$"
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	text, err := backend.Generate(ctx, PromptInput{System: "rules", User: "material"})
	if err != nil || text != "draft from ACP" {
		t.Fatalf("text = %q, error = %v", text, err)
	}
}

func TestCommitmsgACPHelper(t *testing.T) {
	if os.Getenv(helperACPEnv) != "1" {
		t.Skip("ACP subprocess helper")
	}
	if err := runACPHelper(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runACPHelper() error {
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	steps := []string{"initialize", "session/new", "session/set_config_option", "session/set_config_option",
		"session/prompt", "session/close"}
	for i, method := range steps {
		var req struct {
			ID     json.RawMessage
			Method string
			Params struct {
				SessionID, ConfigID, Value string
				Prompt                     []acp.ContentBlock
			}
		}
		if err := dec.Decode(&req); err != nil {
			return err
		}
		if req.Method != method || (i >= 2 && req.Params.SessionID != "private-1") {
			return fmt.Errorf("unexpected method or session at step %d: %s", i, req.Method)
		}
		result := acpHelperResult(i)
		switch i {
		case 2:
			if req.Params.ConfigID != "model-id" || req.Params.Value != "chosen-model" {
				return fmt.Errorf("unexpected ACP model option")
			}
		case 3:
			if req.Params.ConfigID != "effort-id" || req.Params.Value != "high" {
				return fmt.Errorf("unexpected ACP thought option")
			}
		case 4:
			if p := req.Params.Prompt; len(p) != 1 || p[0].Type != "text" || p[0].Text != "rules\n\nmaterial" {
				return fmt.Errorf("unexpected ACP prompt")
			}
			if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": "private-1", "update": map[string]any{
					"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock("draft from ACP"),
				},
			}}); err != nil {
				return err
			}
		}
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
			return err
		}
	}
	return nil
}

func acpHelperResult(step int) json.RawMessage {
	const options = `"configOptions":[
		{"id":"model-id","type":"select","category":"model","currentValue":"basic","options":[{"value":"chosen-model"}]},
		{"id":"effort-id","type":"select","category":"thought_level","currentValue":"low","options":[{"value":"high"}]}
	]`
	switch step {
	case 0:
		return json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"close":{}}}}`)
	case 1:
		return json.RawMessage(`{"sessionId":"private-1",` + options + `}`)
	case 2, 3:
		return json.RawMessage(`{` + options + `}`)
	case 4:
		return json.RawMessage(`{"stopReason":"end_turn"}`)
	default:
		return json.RawMessage(`{}`)
	}
}
