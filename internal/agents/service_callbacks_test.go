package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
)

func init() {
	serviceFakeScenarios["permissions"] = fakeServicePermissions
	serviceFakeScenarios["files"] = fakeServiceFiles
}

func TestServicePermissions(t *testing.T) {
	root := t.TempDir()
	host := newServiceTestHost(t)
	svc, ctx := newTestService(t, host), newServiceTestContext(t)
	chat := openCallbackChat(t, ctx, svc, "permissions", root)
	var prior PermissionID
	for _, action := range []string{"select", "cancel", "context"} {
		t.Run(action, func(t *testing.T) {
			turnCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			completed := make(chan servicePromptResult, 1)
			go func() {
				stop, err := svc.Prompt(turnCtx, chat.ID, []acp.ContentBlock{acp.TextBlock(action)})
				completed <- servicePromptResult{stop, err}
			}()
			event := host.next(t)
			request, ok := event.(EventPermission)
			if !ok || request.Chat != chat.ID || request.ID == "" || request.ID == prior ||
				request.Request.SessionID != chat.SessionID || request.Request.ToolCall.ToolCallID != action ||
				len(request.Request.Options) != 1 || request.Request.Options[0].OptionID != "approve" {
				t.Fatalf("permission event = %#v", event)
			}
			prior = request.ID
			switch action {
			case "select":
				svc.RespondPermission(request.ID, acp.PermissionOutcome{OptionID: "approve"})
			case "cancel":
				if err := svc.Cancel(chat.ID); err != nil {
					t.Fatal(err)
				}
			case "context":
				cancel()
			}
			if event := host.next(t); event != (EventPermissionDone{ID: request.ID}) {
				t.Fatalf("permission completion = %#v", event)
			}
			svc.RespondPermission(request.ID, acp.PermissionOutcome{OptionID: "approve"})
			assertServicePermissionTurn(t, ctx, action, completed)
		})
	}
	// The fake only handles this prompt after validating the cancelled response.
	if stop, err := svc.Prompt(ctx, chat.ID, nil); err != nil || stop != acp.StopEndTurn {
		t.Fatalf("prompt after permission cancellation = %q, %v", stop, err)
	}
}

type servicePromptResult struct {
	stop acp.StopReason
	err  error
}

func assertServicePermissionTurn(t *testing.T, ctx context.Context, action string, completed <-chan servicePromptResult) {
	t.Helper()
	want := servicePromptResult{stop: acp.StopEndTurn}
	switch action {
	case "cancel":
		want.stop = acp.StopCancelled
	case "context":
		want.stop, want.err = "", context.Canceled
	}
	select {
	case result := <-completed:
		if result.stop != want.stop || !errors.Is(result.err, want.err) {
			t.Fatalf("permission prompt = %q, %v; want %q, %v", result.stop, result.err, want.stop, want.err)
		}
	case <-ctx.Done():
		t.Fatalf("permission prompt did not finish: %v", ctx.Err())
	}
}

func fakeServicePermissions(w *serviceFakeWire) error {
	if err := fakeOpenCallbackChat(w, "permissions"); err != nil {
		return err
	}
	var confirm json.RawMessage
	for i, action := range []string{"select", "cancel", "context"} {
		promptID, err := w.request("session/prompt", nil)
		if err != nil {
			return err
		}
		id := 100 + i
		request := acp.PermissionRequest{
			SessionID: "permissions", ToolCall: acp.UpdateToolCallUpdate{ToolCallID: action},
			Options: []acp.PermissionOption{{OptionID: "approve", Name: "Allow once", Kind: "allow_once"}},
		}
		if err := w.sendRequest(id, "session/request_permission", request); err != nil {
			return err
		}
		nextPrompt, err := readServicePermissionReply(w, id, action)
		if err != nil {
			return err
		}
		if nextPrompt != nil {
			confirm = nextPrompt
		}
		stop := acp.StopEndTurn
		if action != "select" {
			stop = acp.StopCancelled
		}
		if err := w.reply(promptID, map[string]acp.StopReason{"stopReason": stop}); err != nil {
			return err
		}
	}
	if confirm == nil {
		var err error
		confirm, err = w.request("session/prompt", nil)
		if err != nil {
			return err
		}
	}
	if err := w.reply(confirm, map[string]acp.StopReason{"stopReason": acp.StopEndTurn}); err != nil {
		return err
	}
	return w.expectClose()
}

func readServicePermissionReply(w *serviceFakeWire, id int, action string) (json.RawMessage, error) {
	wantOutcome, wantOption := "cancelled", ""
	if action == "select" {
		wantOutcome, wantOption = "selected", "approve"
	}
	var confirm json.RawMessage
	for replied, cancelled := false, action != "cancel"; !replied || !cancelled; {
		msg, err := w.read()
		if err != nil {
			return nil, err
		}
		if !cancelled && msg.Method == "session/cancel" && msg.ID == nil {
			var params map[string]string
			if err := json.Unmarshal(msg.Params, &params); err != nil || params["sessionId"] != "permissions" {
				return nil, fmt.Errorf("invalid cancel notification: %s, %v", msg.Params, err)
			}
			cancelled = true
			continue
		}
		if action == "context" && confirm == nil && msg.Method == "session/prompt" && msg.ID != nil {
			confirm = msg.ID
			continue
		}
		if replied || msg.Method != "" || string(msg.ID) != strconv.Itoa(id) || msg.Error != nil {
			return nil, fmt.Errorf("invalid permission response for %s: %+v", action, msg)
		}
		var result map[string]map[string]string
		if err := json.Unmarshal(msg.Result, &result); err != nil || result["outcome"]["outcome"] != wantOutcome || result["outcome"]["optionId"] != wantOption {
			return nil, fmt.Errorf("permission response for %s = %s, %v; want %q, %q", action, msg.Result, err, wantOutcome, wantOption)
		}
		replied = true
	}
	return confirm, nil
}

func TestServiceFileCallbacks(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	openPath, diskPath, newPath := callbackPaths(root)
	if err := os.WriteFile(openPath, []byte("disk copy of open document"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(diskPath, []byte("stored content"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Open(diskPath)
	if err != nil {
		t.Fatal(err)
	}
	original, statErr := before.Stat()
	if err := errors.Join(statErr, before.Close()); err != nil {
		t.Fatal(err)
	}
	host := &fileCallbackHost{serviceTestHost: newServiceTestHost(t), path: openPath, text: "first\r\nbuffer line\r\nlast\r\n"}
	svc, ctx := newTestService(t, host), newServiceTestContext(t)
	chat := openCallbackChat(t, ctx, svc, "files", root)
	if stop, err := svc.Prompt(ctx, chat.ID, nil); err != nil || stop != acp.StopEndTurn {
		t.Fatalf("file callbacks prompt = %q, %v", stop, err)
	}
	if got, ok := host.OpenDocument(openPath); !ok || got != "updated open buffer" {
		t.Fatalf("open buffer = %q, %t", got, ok)
	}
	assertServiceDiskFile(t, openPath, "disk copy of open document", 0o600)
	after := assertServiceDiskFile(t, diskPath, "updated stored content", 0o600)
	if os.SameFile(original, after) {
		t.Fatal("existing file was overwritten in place")
	}
	assertServiceDiskFile(t, newPath, "new stored content", 0o644)
	for _, path := range []string{openPath, diskPath, newPath} {
		if event := host.next(t); event != (EventFileWritten{Chat: chat.ID, Path: path}) {
			t.Fatalf("file write event for %q = %#v", path, event)
		}
	}
}

type fileCallbackHost struct {
	*serviceTestHost
	path string
	mu   sync.Mutex
	text string
}

func (h *fileCallbackHost) OpenDocument(path string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if path != h.path {
		return "", false
	}
	return h.text, true
}

func (h *fileCallbackHost) ApplyToOpenDocument(path, content string) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if path != h.path {
		return false, nil
	}
	h.text = content
	return true, nil
}

func assertServiceDiskFile(t *testing.T, path, text string, mode fs.FileMode) fs.FileInfo {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != text {
		t.Fatalf("reading %q = %q, %v; want %q", path, data, err, text)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != mode {
		t.Fatalf("permissions of %q = %v, want %v", path, info.Mode().Perm(), mode)
	}
	return info
}

func callbackPaths(root string) (openPath, diskPath, newPath string) {
	return filepath.Join(root, "open.txt"), filepath.Join(root, "stored.txt"), filepath.Join(root, "sub", "deep", "created.txt")
}

func fakeServiceFiles(w *serviceFakeWire) error {
	if err := fakeOpenCallbackChat(w, "files"); err != nil {
		return err
	}
	prompt, err := w.request("session/prompt", nil)
	if err != nil {
		return err
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	openPath, diskPath, newPath := callbackPaths(root)
	if err := fakeServiceRead(w, acp.ReadTextFileRequest{SessionID: "files", Path: openPath, Line: new(2), Limit: new(1)}, "buffer line\r\n"); err != nil {
		return err
	}
	if err := fakeServiceRead(w, acp.ReadTextFileRequest{SessionID: "files", Path: diskPath}, "stored content"); err != nil {
		return err
	}
	for i, write := range []acp.WriteTextFileRequest{
		{SessionID: "files", Path: openPath, Content: "updated open buffer"},
		{SessionID: "files", Path: diskPath, Content: "updated stored content"},
		{SessionID: "files", Path: newPath, Content: "new stored content"},
	} {
		if err := w.call(200+i, "fs/write_text_file", write, nil); err != nil {
			return err
		}
	}
	if err := w.reply(prompt, map[string]acp.StopReason{"stopReason": acp.StopEndTurn}); err != nil {
		return err
	}
	return w.expectClose()
}

func fakeServiceRead(w *serviceFakeWire, req acp.ReadTextFileRequest, want string) error {
	var result struct {
		Content string `json:"content"`
	}
	if err := w.call(170, "fs/read_text_file", req, &result); err != nil {
		return err
	}
	if result.Content != want {
		return fmt.Errorf("read %q = %q; want %q", req.Path, result.Content, want)
	}
	return nil
}

func fakeOpenCallbackChat(w *serviceFakeWire, sessionID string) error {
	if err := w.initialize(nil); err != nil {
		return err
	}
	return fakeServiceOpenWithState(w, map[string]any{"sessionId": sessionID})
}

func openCallbackChat(t *testing.T, ctx context.Context, svc *Service, scenario, root string) ChatInfo {
	t.Helper()
	chat, err := svc.Open(ctx, serviceFakeAgent(t, scenario), Workspace{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	return chat
}
