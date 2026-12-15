package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

func TestAIChatProviderBufferEdit(t *testing.T) {
	w := newTrustedAIContextWorkbench(t, t.TempDir())
	w.updateFn = func(fn func()) { fn() }
	host := &aiChatHost{w: w}
	path := filepath.Join(w.ws.Root(), "draft.txt")
	if err := os.WriteFile(path, []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	tab := makeEditorTab(1, path, "draft")
	tab.preview = true
	w.tabs = []*docTab{tab}
	if text, open, err := host.OpenProviderDocument(t.Context(), path); err != nil || !open || text != "draft" {
		t.Fatalf("open = %q, %v, %v", text, open, err)
	}
	if err := host.ApplyProviderEdit(t.Context(), path, "disk", "wrong"); !errors.Is(err, agents.ErrProviderFileChanged) {
		t.Fatalf("stale edit = %v", err)
	}
	tab.st.ReadOnly = true
	if err := host.ApplyProviderEdit(t.Context(), path, "draft", "wrong"); !errors.Is(err, errProviderEditorReadOnly) {
		t.Fatalf("read-only edit = %v", err)
	}
	tab.st.ReadOnly = false
	if err := host.ApplyProviderEdit(t.Context(), path, "draft", "new\r\ntext"); err != nil {
		t.Fatal(err)
	}
	buf := tab.st.Buffer
	if tab.preview || buf.String() != "new\ntext" || !buf.Undo() || buf.String() != "draft" {
		t.Fatalf("edit was not a single undoable change: %q", buf.String())
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "disk" {
		t.Fatalf("editor edit touched the file: %q, %v", data, err)
	}
	w.tabs = nil
	if _, open, err := host.OpenProviderDocument(t.Context(), path); err != nil || open {
		t.Fatalf("closed file = %v, %v", open, err)
	}
	if err := host.ApplyProviderEdit(t.Context(), path, "draft", "wrong"); !errors.Is(err, agents.ErrProviderFileChanged) {
		t.Fatalf("editor closed during approval = %v", err)
	}
}

func TestAIChatProviderHostCancellation(t *testing.T) {
	w, q := providerChatWorkbench(t)
	path := filepath.Join(w.ws.Root(), "test.txt")
	tab := makeEditorTab(1, path, "before")
	w.tabs = []*docTab{tab}
	host := &aiChatHost{w: w, timeout: time.Millisecond}
	if err := host.ApplyProviderEdit(t.Context(), path, "before", "late"); !errors.Is(err, errProviderEditorUnavailable) {
		t.Fatalf("timeout = %v", err)
	}
	q.runOne(t)
	if tab.st.Buffer.String() != "before" {
		t.Fatal("timed-out callback applied an edit")
	}
	w.updateFn = func(fn func()) { fn() }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if text, open, err := host.OpenProviderDocument(ctx, path); text != "" || open || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read = %q, %v, %v", text, open, err)
	}
	if _, _, err := host.OpenProviderDocument(t.Context(), filepath.Join(t.TempDir(), "outside")); !errors.Is(err, agents.ErrProviderWorkspace) {
		t.Fatalf("outside workspace = %v", err)
	}
	w.trust.ctx = nil
	if err := host.ApplyProviderEdit(t.Context(), path, "before", "untrusted"); !errors.Is(err, agents.ErrProviderWorkspace) {
		t.Fatalf("edit after trust revoked = %v", err)
	}
}

func TestAIChatProviderHostClaimedCallback(t *testing.T) {
	w, q := providerChatWorkbench(t)
	host := &aiChatHost{w: w}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan bool, 1)
	var finished bool
	go func() {
		ran := host.runOnMainCtx(ctx, func() {
			cancel()
			finished = true
		})
		done <- ran && finished
	}()
	q.runOne(t)
	if !<-done {
		t.Fatal("cancellation lost the result of a callback already running on the main thread")
	}
}

func TestAIChatProviderToolApproval(t *testing.T) {
	for _, choice := range []string{"allow_once", "reject_once", "cancel"} {
		t.Run(choice, func(t *testing.T) {
			w, q := providerChatWorkbench(t)
			tab := makeEditorTab(1, filepath.Join(w.ws.Root(), "draft.txt"), "before")
			w.tabs = []*docTab{tab}
			w.set.AIProviders["test"] = settings.AIProvider{BaseURL: providerEditServer(t), Model: "local"}
			w.aiSelectAgent("provider:test")
			q.runOne(t)
			chat := w.ai.chat
			if !w.aiSend("edit") {
				t.Fatal("send did not start")
			}
			for chat.running() && w.aiPendingPermissionCount() == 0 {
				q.runOne(t)
			}
			pending := aiPendingPermissions(chat.transcript)
			if len(pending) != 1 || tab.st.Buffer.String() != "before" {
				t.Fatalf("edits require approval: pending=%v, errors=%+v", pending, chat.turnErrors)
			}
			title, content, _ := w.aiResolvedToolDetails(pending[0])
			if title != locales.AiChatToolEdit() || len(content) != 1 || content[0].Type != "diff" ||
				content[0].OldText == nil || *content[0].OldText != "before" || content[0].NewText != "after" {
				t.Fatalf("approval = %q, %+v", title, content)
			}
			if choice == "cancel" {
				w.aiCancel()
			} else {
				w.aiRespondPermission(pending[0].Permission.ID, choice)
			}
			for chat.running() {
				q.runOne(t)
			}
			want := "before"
			if choice == "allow_once" {
				want = "after"
			}
			if w.aiPendingPermissionCount() != 0 || tab.st.Buffer.String() != want || len(chat.turnErrors) != 0 {
				t.Fatalf("approval result = %q, errors=%+v", tab.st.Buffer.String(), chat.turnErrors)
			}
			if choice == "reject_once" && (len(w.toasts) == 0 || w.toasts[len(w.toasts)-1].Title != locales.AiChatProviderDenied()) {
				t.Fatal("declining an edit should give localized feedback")
			}
		})
	}
}

func providerEditServer(t *testing.T) string {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			fmt.Fprintf(w, `{"choices":[{"message":{"tool_calls":[{"id":"a","type":"function","function":{"name":"edit_file","arguments":%q}}]},"finish_reason":"tool_calls"}]}`,
				`{"path":"draft.txt","old_text":"before","new_text":"after"}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"done"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1"
}

type chatProviderRequest struct {
	Model    string
	Messages []struct{ Role, Content string }
}

func providerChatServer(t *testing.T) (string, <-chan chatProviderRequest) {
	t.Helper()
	requests := make(chan chatProviderRequest, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatProviderRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		requests <- req
		fmt.Fprint(w, `{"choices":[{"message":{"content":"received"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1", requests
}

func TestAIChatProviderNetworkIsolation(t *testing.T) {
	baseURL, requests := providerChatServer(t)
	w, q := providerChatWorkbench(t)
	w.set.AIProviders = map[string]settings.AIProvider{
		"a": {BaseURL: baseURL, Model: "model1", Models: []string{"model2"}},
		"b": {BaseURL: baseURL, Model: "model3"},
	}
	w.aiSelectAgent("provider:a")
	q.runOne(t)
	send := func(text, model string, count int) {
		t.Helper()
		if !w.aiSend(text) {
			t.Fatal("send was not accepted")
		}
		for w.ai.chat.running() {
			q.runOne(t)
		}
		if len(w.ai.chat.turnErrors) != 0 {
			t.Fatalf("direct chat failed: %+v", w.ai.chat.turnErrors)
		}
		got := <-requests
		if got.Model != model || len(got.Messages) != count || got.Messages[count-1].Content != text {
			t.Fatalf("unexpected model or conversation history: %+v", got)
		}
	}
	send("first", "model1", 2)
	send("second", "model1", 4)
	choice, ok := findMenuEntry(w.aiProviderChatModelEntries(w.ai.chat, false), "model2")
	if !ok {
		t.Fatal("missing cached model")
	}
	choice.Do()
	q.runOne(t)
	send("switched model", "model2", 2)
	w.aiSelectAgent("provider:b")
	q.runOne(t)
	send("switched provider", "model3", 2)
}
