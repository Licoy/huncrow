package agents

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/llm"
)

func providerCalls(calls ...llm.ToolCall) string {
	var parts []string
	for _, c := range calls {
		parts = append(parts, fmt.Sprintf(`{"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}`, c.ID, c.Name, c.Arguments))
	}
	return `{"choices":[{"message":{"role":"assistant","tool_calls":[` + strings.Join(parts, ",") + `]},"finish_reason":"tool_calls"}]}`
}

type providerTestHost struct {
	*serviceTestHost
	mu         sync.Mutex
	path, text string
	edits      int
}

func (h *providerTestHost) OpenProviderDocument(ctx context.Context, path string) (string, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.text, path == h.path, ctx.Err()
}

func (h *providerTestHost) ApplyProviderEdit(ctx context.Context, path, expected, content string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if h.path != path || h.text != expected {
		return ErrProviderFileChanged
	}
	h.text = content
	h.edits++
	return nil
}

func (h *providerTestHost) permission(t *testing.T) EventPermission {
	t.Helper()
	var tr Transcript
	for {
		switch ev := h.next(t).(type) {
		case EventUpdate:
			tr.Apply(ev.Update)
		case EventPermission:
			tr.SetPermission(ev)
			last := tr.Entries[len(tr.Entries)-1].Tool
			opts := last.Permission.Options
			if last.ID != ev.Request.ToolCall.ToolCallID || last.Kind != "edit" || last.Status != "in_progress" ||
				len(opts) != 2 || opts[0].Kind != "allow_once" || opts[1].Kind != "reject_once" ||
				len(last.Content) != 1 || last.Content[0].Type != "diff" {
				t.Fatalf("permission transcript = %+v, options = %+v", last, opts)
			}
			return ev
		default:
			t.Fatalf("unexpected event awaiting permission: %+v", ev)
		}
	}
}

func (h *providerTestHost) checkWrite(t *testing.T, ev EventPermission) {
	t.Helper()
	if got := h.next(t); got != (EventPermissionDone{ID: ev.ID}) {
		t.Fatalf("permission done = %+v", got)
	}
	path := (*ev.Request.ToolCall.Content)[0].Path
	if got := h.next(t); got != (EventFileWritten{Chat: ev.Chat, Path: path}) {
		t.Fatalf("file written = %+v", got)
	}
	h.checkStatus(t, ev, "completed")
}

func (h *providerTestHost) checkStatus(t *testing.T, ev EventPermission, want string) {
	t.Helper()
	event := h.next(t).(EventUpdate)
	update := event.Update.(acp.UpdateToolCallUpdate)
	if event.Chat != ev.Chat || update.ToolCallID != ev.Request.ToolCall.ToolCallID || update.Status == nil {
		t.Fatalf("unexpected tool update = %+v", event)
	}
	if *update.Status != want {
		t.Fatalf("tool status = %q, want %q", *update.Status, want)
	}
}

func providerFixture(t *testing.T, agent Agent) (*Service, *providerTestHost, ChatInfo) {
	t.Helper()
	root := t.TempDir()
	host := &providerTestHost{serviceTestHost: newServiceTestHost(t), path: filepath.Join(root, "a"), text: "unsaved abc"}
	if err := os.WriteFile(host.path, []byte("disk abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := newTestService(t, host)
	chat, err := svc.Open(t.Context(), agent, Workspace{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	return svc, host, chat
}

func TestProviderToolsAndApproval(t *testing.T) {
	agent := providerServer(t, func(w http.ResponseWriter, _ *http.Request, req providerTestRequest) {
		if len(req.Messages) == 2 {
			fmt.Fprint(w, providerCalls(
				llm.ToolCall{ID: "list", Name: "list_directory", Arguments: `{"path":"."}`},
				llm.ToolCall{ID: "read", Name: "read_file", Arguments: `{"path":"a"}`},
				llm.ToolCall{ID: "edit", Name: "edit_file", Arguments: `{"path":"a","old_text":"abc","new_text":"xyz"}`},
				llm.ToolCall{ID: "write", Name: "write_file", Arguments: `{"path":"sub/b","content":"created"}`},
			))
			return
		}
		if len(req.Messages) != 7 || req.Messages[3].Content != "a" || req.Messages[4].Content != "unsaved abc" ||
			req.Messages[5].ToolID != "edit" || req.Messages[6].ToolID != "write" {
			t.Errorf("tool result history = %+v", req.Messages)
		}
		fmt.Fprint(w, providerDone)
	})
	svc, host, chat := providerFixture(t, agent)
	done := startProviderTest(t, svc, chat.ID, "change two files")
	one := host.permission(t)
	diff := (*one.Request.ToolCall.Content)[0]
	if diff.Path != host.path || diff.OldText == nil || *diff.OldText != "unsaved abc" || diff.NewText != "unsaved xyz" {
		t.Fatalf("buffer preview = %+v", diff)
	}
	svc.RespondPermission(one.ID, acp.PermissionOutcome{OptionID: "allow_once"})
	host.checkWrite(t, one)
	two := host.permission(t)
	diff = (*two.Request.ToolCall.Content)[0]
	if two.ID == one.ID || diff.OldText != nil || diff.NewText != "created" || diff.Path != filepath.Join(filepath.Dir(host.path), "sub", "b") {
		t.Fatalf("creation preview = %+v", diff)
	}
	if _, err := os.Stat(filepath.Dir(diff.Path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory already created before approval: %v", err)
	}
	svc.RespondPermission(two.ID, acp.PermissionOutcome{OptionID: "allow_once"})
	host.checkWrite(t, two)
	if result := <-done; result.err != nil || result.stop != acp.StopEndTurn || host.edits != 1 || host.text != "unsaved xyz" {
		t.Fatalf("result = %+v, edits = %d, buffer = %q", result, host.edits, host.text)
	}
	assertServiceDiskFile(t, host.path, "disk abc", 0o600)
	assertServiceDiskFile(t, diff.Path, "created", 0o644)
}

func TestProviderRejectAndStop(t *testing.T) {
	agent := providerServer(t, func(w http.ResponseWriter, _ *http.Request, req providerTestRequest) {
		if len(req.Messages) != 2 {
			t.Error("unexpected follow-up request")
		}
		fmt.Fprint(w, providerCalls(llm.ToolCall{ID: "call", Name: "write_file", Arguments: `{"path":"a","content":"new"}`}))
	})
	for _, action := range []string{"reject_once", "allow_always", "cancel", "close", "shutdown", "buffer changed", "closed buffer"} {
		t.Run(action, func(t *testing.T) {
			s, h, chat := providerFixture(t, agent)
			turn := startProviderTest(t, s, chat.ID, "edit")
			ev := h.permission(t)
			outcome := acp.PermissionOutcome{OptionID: "allow_once"}
			want, status := context.Canceled, "cancelled"
			switch action {
			case "cancel":
				if err := s.Cancel(chat.ID); err != nil {
					t.Fatal(err)
				}
			case "close":
				s.CloseChat(chat.ID)
			case "shutdown":
				s.Shutdown()
			case "buffer changed", "closed buffer":
				h.mu.Lock()
				if action == "buffer changed" {
					h.text = "changed by user"
				} else {
					h.path = ""
				}
				h.mu.Unlock()
				want, status = ErrProviderFileChanged, "failed"
			default:
				outcome.OptionID, want = action, ErrProviderPermissionDenied
			}
			s.RespondPermission(ev.ID, outcome)
			s.RespondPermission(ev.ID, acp.PermissionOutcome{OptionID: "allow_once"})
			if got := <-turn; !errors.Is(got.err, want) || h.edits != 0 {
				t.Fatalf("result = %+v, want %v, edits = %d", got, want, h.edits)
			}
			if got := h.next(t); got != (EventPermissionDone{ID: ev.ID}) {
				t.Fatalf("dismiss = %+v", got)
			}
			h.checkStatus(t, ev, status)
			assertServiceDiskFile(t, (*ev.Request.ToolCall.Content)[0].Path, "disk abc", 0o600)
		})
	}
}

func TestProviderDiskChangesDuringApproval(t *testing.T) {
	agent := providerServer(t, func(w http.ResponseWriter, _ *http.Request, req providerTestRequest) {
		if len(req.Messages) == 2 {
			fmt.Fprint(w, providerCalls(llm.ToolCall{ID: "call", Name: "write_file", Arguments: `{"path":"b","content":"approved"}`}))
		} else {
			fmt.Fprint(w, providerDone)
		}
	})
	for _, action := range []string{"changed", "created", "opened", "approved"} {
		t.Run(action, func(t *testing.T) {
			s, h, chat := providerFixture(t, agent)
			path := filepath.Join(filepath.Dir(h.path), "b")
			if action != "created" {
				if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			turn := startProviderTest(t, s, chat.ID, "replace")
			ev := h.permission(t)
			wantText, wantErr := "original", ErrProviderFileChanged
			switch action {
			case "opened":
				h.mu.Lock()
				h.path, h.text = path, "original"
				h.mu.Unlock()
			case "changed", "created":
				wantText = "external"
				if err := os.WriteFile(path, []byte(wantText), 0o600); err != nil {
					t.Fatal(err)
				}
			case "approved":
				wantText, wantErr = "approved", nil
			}
			s.RespondPermission(ev.ID, acp.PermissionOutcome{OptionID: "allow_once"})
			if got := <-turn; !errors.Is(got.err, wantErr) || h.edits != 0 {
				t.Fatalf("result = %+v, want %v, edits = %d", got, wantErr, h.edits)
			}
			assertServiceDiskFile(t, path, wantText, 0o600)
		})
	}
}

func TestProviderPathReplacedDuringApproval(t *testing.T) {
	agent := providerServer(t, func(w http.ResponseWriter, _ *http.Request, req providerTestRequest) {
		if len(req.Messages) != 2 {
			t.Error("path replacement should end the turn")
		}
		fmt.Fprint(w, providerCalls(llm.ToolCall{ID: "write", Name: "write_file", Arguments: `{"path":"sub/new","content":"changed"}`}))
	})
	s, h, chat := providerFixture(t, agent)
	defer s.Shutdown()
	parent := filepath.Join(filepath.Dir(h.path), "sub")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	turn := startProviderTest(t, s, chat.ID, "add file")
	ev := h.permission(t)
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, parent); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	s.RespondPermission(ev.ID, acp.PermissionOutcome{OptionID: "allow_once"})
	if got := <-turn; !errors.Is(got.err, ErrProviderFileChanged) {
		t.Fatalf("result = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("outside target = %v", err)
	}
}
