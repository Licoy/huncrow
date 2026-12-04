package commitmsg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

const testAPIKey = "fake-key-for-commitmsg-tests"

type testSecrets struct {
	loads atomic.Int32
	err   error
}

func (s *testSecrets) Get(account string) ([]byte, error) {
	s.loads.Add(1)
	if !strings.HasPrefix(account, "ai.provider.") || !strings.HasSuffix(account, ".abc") {
		return nil, errors.New("unexpected test credential account")
	}
	return []byte(testAPIKey), s.err
}

func (*testSecrets) Set(string, []byte) error { return errors.New("unexpected secret write") }
func (*testSecrets) Delete(string) error      { return errors.New("unexpected secret delete") }

func TestBackendsAndErrors(t *testing.T) {
	t.Run("ACP adapter", testACPBackend)
	t.Run("provider adapters", testProviderBackend)
	t.Run("provider failures", testProviderFailure)
	t.Run("provider protocol errors", testProviderProtocolErrors)
	t.Run("classification and display", testErrorClassification)
}

func testProviderProtocolErrors(t *testing.T) {
	secrets := &testSecrets{}
	store, err := llm.NewKeyStore(t.TempDir(), secrets)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":"invalid response shape"}`)
	}))
	defer srv.Close()
	for _, tc := range []struct {
		name, format, thoughtLevel, detail string
	}{
		{name: "invalid format before key load", format: "invalid", detail: "The provider API format is invalid"},
		{name: "invalid thought before key load", thoughtLevel: "agent-defined", detail: "The provider thought level is invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := TargetSpec{Kind: BackendProvider, ProviderID: "test", Model: "chosen", ThoughtLevel: tc.thoughtLevel,
				Provider: settings.AIProvider{Format: tc.format, BaseURL: srv.URL, CredentialRef: "abc"}}
			text, err := NewBackend(target, nil, store, nil).Generate(t.Context(), PromptInput{User: "changes"})
			if text != "" || !errors.Is(err, ErrNotConfigured) || ClassifyError(err) != ErrKindNotConfigured ||
				ErrorDetail(err) != tc.detail || secrets.loads.Load() != 0 || calls.Load() != 0 {
				t.Fatalf("text = %q, error = %v, detail = %q, key reads = %d, HTTP calls = %d",
					text, err, ErrorDetail(err), secrets.loads.Load(), calls.Load())
			}
		})
	}
	t.Run("malformed provider response", func(t *testing.T) {
		target := TargetSpec{Kind: BackendProvider, ProviderID: "test", Model: "chosen",
			Provider: settings.AIProvider{BaseURL: srv.URL}}
		text, err := NewBackend(target, nil, nil, nil).Generate(t.Context(), PromptInput{User: "changes"})
		if text != "" || !errors.Is(err, llm.ErrProtocol) || ClassifyError(err) != ErrKindBadOutput || calls.Load() != 1 {
			t.Fatalf("text = %q, error = %v, kind = %d, HTTP calls = %d", text, err, ClassifyError(err), calls.Load())
		}
	})
}

func testProviderBackend(t *testing.T) {
	for _, tc := range []struct {
		format, path, response, fields string
	}{
		{llm.FormatChat, "/v1/chat/completions",
			`{"choices":[{"message":{"content":"draft"},"finish_reason":"stop"}]}`,
			`{"messages":[{"role":"system","content":"rules"},{"role":"user","content":"material"}],"reasoning_effort":"low"}`},
		{llm.FormatResponses, "/v1/responses",
			`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"draft"}]}]}`,
			`{"instructions":"rules","input":"material","reasoning":{"effort":"low"}}`},
		{llm.FormatAnthropic, "/v1/messages",
			`{"content":[{"type":"text","text":"draft"}],"stop_reason":"end_turn"}`,
			`{"system":"rules","messages":[{"role":"user","content":"material"}],"output_config":{"effort":"low"}}`},
	} {
		t.Run(tc.format, func(t *testing.T) {
			secrets := &testSecrets{}
			keyStore, err := llm.NewKeyStore(t.TempDir(), secrets)
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				inspectProviderRequest(t, r, tc.format, tc.path, tc.fields)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, tc.response)
			}))
			defer srv.Close()
			target := TargetSpec{Kind: BackendProvider, ProviderID: "test", Model: "chosen-model", ThoughtLevel: "low",
				Provider: settings.AIProvider{Format: tc.format, BaseURL: srv.URL + "/v1", Model: "default-model",
					CredentialRef: "abc", Headers: map[string]string{"X-Provider-Test": "original"}}}
			loads := int32(1)
			if tc.format == llm.FormatResponses {
				target.Provider.CredentialRef, keyStore, loads = "", nil, 0
			}
			backend := NewBackend(target, nil, keyStore, nil)
			target.Provider.Headers["X-Provider-Test"] = "changed"
			if secrets.loads.Load() != 0 || calls.Load() != 0 {
				t.Fatal("constructing the backend performed I/O")
			}
			text, err := backend.Generate(t.Context(), PromptInput{System: "rules", User: "material"})
			if err != nil || text != "draft" || calls.Load() != 1 || secrets.loads.Load() != loads {
				t.Fatalf("text = %q, calls = %d, key reads = %d, error = %v", text, calls.Load(), secrets.loads.Load(), err)
			}
		})
	}
}

func inspectProviderRequest(t *testing.T, r *http.Request, format, path, fields string) {
	t.Helper()
	if r.Method != http.MethodPost || r.URL.Path != path || r.Header.Get("X-Provider-Test") != "original" {
		t.Errorf("request = %s %s, custom header = %q", r.Method, r.URL.Path, r.Header.Get("X-Provider-Test"))
	}
	auth, apiKey := r.Header.Get("Authorization"), r.Header.Get("X-API-Key")
	if (format == llm.FormatChat && (auth != "Bearer "+testAPIKey || apiKey != "")) ||
		(format == llm.FormatResponses && (auth != "" || apiKey != "")) ||
		(format == llm.FormatAnthropic && (auth != "" || apiKey != testAPIKey)) {
		t.Errorf("unexpected auth headers for %s", format)
	}
	var payload, expected map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		t.Error(err)
		return
	}
	if err := json.Unmarshal([]byte(fields), &expected); err != nil {
		t.Error(err)
		return
	}
	expected["model"] = json.RawMessage(`"chosen-model"`)
	expected["stream"] = json.RawMessage("true")
	for key, want := range expected {
		if string(payload[key]) != string(want) {
			t.Errorf("payload field %s = %s, want %s", key, payload[key], want)
		}
	}
}

func testProviderFailure(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "untrusted diff material with "+testAPIKey, http.StatusUnauthorized)
	}))
	defer srv.Close()
	target := TargetSpec{Kind: BackendProvider, ProviderID: "test", Model: "chosen",
		Provider: settings.AIProvider{BaseURL: srv.URL, CredentialRef: "abc"}}
	request := PromptInput{User: "untrusted diff material"}
	if _, err := NewBackend(target, nil, nil, nil).Generate(t.Context(), request); !errors.Is(err, llm.ErrKeyStoreUnavailable) {
		t.Fatalf("nil key store: %v", err)
	}
	for _, fail := range []error{llm.ErrSecretNotFound, errors.New("fake secret store failure")} {
		secrets := &testSecrets{err: fail}
		store, err := llm.NewKeyStore(t.TempDir(), secrets)
		if err != nil {
			t.Fatal(err)
		}
		text, err := NewBackend(target, nil, store, nil).Generate(t.Context(), request)
		if text != "" || !errors.Is(err, fail) || ClassifyError(err) != ErrKindNotConfigured ||
			secrets.loads.Load() != 1 || calls.Load() != 0 {
			t.Fatalf("credential failure: text = %q, HTTP calls = %d, error = %v", text, calls.Load(), err)
		}
	}
	store, err := llm.NewKeyStore(t.TempDir(), &testSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	text, err := NewBackend(target, nil, store, nil).Generate(t.Context(), request)
	var apiErr *llm.APIError
	if text != "" || !errors.As(err, &apiErr) || ClassifyError(err) != ErrKindAuthRequired ||
		ErrorDetail(err) != "HTTP 401" || strings.Contains(err.Error(), testAPIKey) || calls.Load() != 1 {
		t.Fatalf("HTTP failure: text = %q, error = %v, detail = %q", text, err, ErrorDetail(err))
	}
	t.Run("proxy configuration is used", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(`{"network.proxy":{"mode":"invalid"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		proxy, err := netproxy.New(netproxy.Options{Path: path})
		if proxy == nil || err == nil {
			t.Fatalf("proxy fixture = %v, error = %v", proxy, err)
		}
		target.Provider.CredentialRef = ""
		text, err := NewBackend(target, nil, nil, proxy).Generate(context.Background(), request)
		var proxyErr *netproxy.Error
		if text != "" || !errors.As(err, &proxyErr) || ClassifyError(err) != ErrKindNetwork || calls.Load() != 1 {
			t.Fatalf("proxy failure: text = %q, error = %v, calls = %d", text, err, calls.Load())
		}
	})
}
