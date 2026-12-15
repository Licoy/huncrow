package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/settings"
)

type providerTestRequest struct {
	Model     string
	MaxTokens int `json:"max_tokens"`
	Tools     []struct{ Function struct{ Name string } }
	Messages  []struct {
		Role, Content string
		ToolID        string `json:"tool_call_id"`
	}
}

const providerDone = `{"choices":[{"message":{"role":"assistant","content":"Done"},"finish_reason":"stop"}]}`

func providerServer(t *testing.T, handler func(http.ResponseWriter, *http.Request, providerTestRequest)) Agent {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req providerTestRequest
		err := json.NewDecoder(r.Body).Decode(&req)
		if err != nil || len(req.Messages) < 2 || len(req.Tools) != 4 || req.Model != "local" ||
			r.URL.Path != "/v1/chat/completions" || req.Messages[0].Role != "system" {
			t.Errorf("invalid provider request to %q: %+v, %v", r.URL.Path, req, err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		handler(w, r, req)
	}))
	t.Cleanup(server.Close)
	return Agent{
		ID: "provider:test", ProviderID: "test",
		Provider: settings.AIProvider{BaseURL: server.URL + "/v1", Model: "local"},
	}
}

func openProviderTest(t *testing.T, svc *Service, a Agent) ChatID {
	t.Helper()
	chat, err := svc.Open(t.Context(), a, Workspace{Root: t.TempDir()})
	if err != nil || chat.ID == "" || chat.SessionID != "" || chat.AgentID != a.ID ||
		chat.Agent.AgentCapabilities.PromptCapabilities.EmbeddedContext {
		t.Fatalf("Open = %+v, %v", chat, err)
	}
	return chat.ID
}

func sendProviderTest(t *testing.T, svc *Service, id ChatID, text string) error {
	t.Helper()
	stop, err := svc.Prompt(newServiceTestContext(t), id, []acp.ContentBlock{acp.TextBlock(text)})
	if err == nil && stop != acp.StopEndTurn {
		t.Fatalf("Prompt stop = %s", stop)
	}
	return err
}

type providerSecrets struct{ reads atomic.Int32 }

func (k *providerSecrets) Get(account string) ([]byte, error) {
	k.reads.Add(1)
	if !strings.HasSuffix(account, ".abc") {
		return nil, llm.ErrSecretNotFound
	}
	return []byte("temporary-test-value"), nil
}

func (*providerSecrets) Set(string, []byte) error { return errors.ErrUnsupported }
func (*providerSecrets) Delete(string) error      { return errors.ErrUnsupported }

func TestProviderLazyCredentials(t *testing.T) {
	temp := &providerSecrets{}
	store, err := llm.NewKeyStore(t.TempDir(), temp)
	if err != nil {
		t.Fatal(err)
	}
	agent := providerServer(t, func(w http.ResponseWriter, r *http.Request, req providerTestRequest) {
		if r.Header.Get("Authorization") != "Bearer temporary-test-value" ||
			r.Header.Get("X-Local") != "initial" || req.MaxTokens != providerMaxTokens {
			t.Error("provider did not use the snapshotted headers, credential and legacy token field")
		}
		fmt.Fprint(w, providerDone)
	})
	agent.Provider.CredentialRef = "abc"
	agent.Provider.Headers = map[string]string{"X-Local": "initial"}
	agent.Provider.LegacyMaxTokens = true
	var loads int
	svc := NewService(ServiceOptions{KeyStore: func() (*llm.KeyStore, error) {
		loads++
		return store, nil
	}})
	t.Cleanup(svc.Shutdown)
	id := openProviderTest(t, svc, agent)
	agent.Provider.Headers["X-Local"] = "later"
	if loads != 0 || temp.reads.Load() != 0 || len(svc.connections) != 0 {
		t.Fatal("Open read credentials or started an ACP agent")
	}
	if err := sendProviderTest(t, svc, id, "first"); err != nil || loads != 1 || temp.reads.Load() != 1 {
		t.Fatalf("Prompt = %v, loads = %d, reads = %d", err, loads, temp.reads.Load())
	}
	agent.Provider.CredentialRef = "def"
	other := openProviderTest(t, svc, agent)
	if err := sendProviderTest(t, svc, other, "second"); !errors.Is(err, llm.ErrSecretNotFound) {
		t.Fatalf("missing credential = %v", err)
	}
}

func providerHistoryServer(t *testing.T, started chan struct{}) Agent {
	t.Helper()
	return providerServer(t, func(w http.ResponseWriter, r *http.Request, req providerTestRequest) {
		switch req.Messages[len(req.Messages)-1].Content {
		case "wait":
			close(started)
			<-r.Context().Done()
			return
		case "fail":
			http.Error(w, "failed", http.StatusBadGateway)
			return
		case "again":
			if len(req.Messages) != 4 || req.Messages[1].Content != "first" || req.Messages[2].Content != "Done" {
				t.Errorf("failed or cancelled turn entered history: %+v", req.Messages)
			}
		default:
			if len(req.Messages) != 2 {
				t.Errorf("unexpected shared history: %+v", req.Messages)
			}
		}
		fmt.Fprint(w, providerDone)
	})
}

func TestProviderHistoryAndCancellation(t *testing.T) {
	started := make(chan struct{})
	agent := providerHistoryServer(t, started)
	host := newServiceTestHost(t)
	svc := newTestService(t, host)
	id := openProviderTest(t, svc, agent)
	if err := sendProviderTest(t, svc, id, "first"); err != nil {
		t.Fatal(err)
	}
	checkServiceChunks(t, host, id, [][2]string{{"agent", "Done"}})
	if err := sendProviderTest(t, svc, id, "fail"); err == nil {
		t.Fatal("missing API error")
	}
	turn := startProviderTest(t, svc, id, "wait")
	select {
	case <-started:
	case <-newServiceTestContext(t).Done():
		t.Fatal("request did not start")
	}
	if err := sendProviderTest(t, svc, id, "busy"); !errors.Is(err, ErrProviderBusy) {
		t.Fatalf("concurrent prompt = %v", err)
	}
	if err := sendProviderTest(t, svc, openProviderTest(t, svc, agent), "other"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Cancel(id); err != nil {
		t.Fatal(err)
	}
	assertProviderCancelled(t, turn)
	if err := sendProviderTest(t, svc, id, "again"); err != nil {
		t.Fatal(err)
	}
}

func startProviderTest(t *testing.T, s *Service, id ChatID, text string) <-chan servicePromptResult {
	t.Helper()
	ctx := newServiceTestContext(t)
	done := make(chan servicePromptResult, 1)
	go func() {
		stop, err := s.Prompt(ctx, id, []acp.ContentBlock{acp.TextBlock(text)})
		done <- servicePromptResult{stop, err}
	}()
	return done
}

func assertProviderCancelled(t *testing.T, done <-chan servicePromptResult) {
	t.Helper()
	select {
	case result := <-done:
		if result.stop != acp.StopCancelled || !errors.Is(result.err, context.Canceled) {
			t.Fatalf("cancelled result = %+v", result)
		}
	case <-newServiceTestContext(t).Done():
		t.Fatal("cancellation did not finish")
	}
}

func TestProviderBoundedRequests(t *testing.T) {
	var count atomic.Int32
	agent := providerServer(t, func(w http.ResponseWriter, _ *http.Request, req providerTestRequest) {
		n := count.Add(1)
		if n > 1 {
			last := req.Messages[len(req.Messages)-1]
			if last.Role != "tool" || last.ToolID != fmt.Sprint(n-1) || !strings.HasPrefix(last.Content, "Error:") {
				t.Errorf("tool error = %+v", last)
			}
		}
		fmt.Fprint(w, providerCalls(llm.ToolCall{ID: fmt.Sprint(n), Name: "shell", Arguments: "{}"}))
	})
	svc := newTestService(t, nil)
	id := openProviderTest(t, svc, agent)
	if err := sendProviderTest(t, svc, id, strings.Repeat("x", providerContextBytes+1)); !errors.Is(err, ErrProviderContextLimit) {
		t.Fatalf("oversize = %v", err)
	}
	if err := sendProviderTest(t, svc, id, "no shell"); !errors.Is(err, ErrProviderToolLimit) || count.Load() != providerMaxRounds {
		t.Fatalf("bounded turn = %v, requests = %d", err, count.Load())
	}
}

func TestProviderLocalOnly(t *testing.T) {
	agent := providerServer(t, func(http.ResponseWriter, *http.Request, providerTestRequest) {
		t.Error("validation should not send requests")
	})
	ctx, ws := t.Context(), Workspace{Root: t.TempDir()}
	remote := NewService(ServiceOptions{RemoteStyle: fsutil.POSIXStyle()})
	defer remote.Shutdown()
	if _, err := remote.Open(ctx, agent, ws); !errors.Is(err, ErrProviderWorkspace) {
		t.Fatalf("remote = %v", err)
	}
	svc := newTestService(t, nil)
	id := openProviderTest(t, svc, agent)
	if _, err := svc.Resume(ctx, agent, ws, "old"); !errors.Is(err, acp.ErrNotSupported) {
		t.Fatalf("Resume = %v", err)
	}
	if _, err := svc.Sessions(ctx, agent, ws); !errors.Is(err, acp.ErrNotSupported) {
		t.Fatalf("Sessions = %v", err)
	}
	if _, err := svc.SetOption(ctx, id, "model", "other"); !errors.Is(err, acp.ErrNotSupported) {
		t.Fatalf("SetOption = %v", err)
	}
	svc.CloseChat(id)
	if err := svc.Cancel(id); !errors.Is(err, ErrChatNotFound) || len(svc.connections) != 0 {
		t.Fatalf("Cancel = %v, connections = %d", err, len(svc.connections))
	}
}
