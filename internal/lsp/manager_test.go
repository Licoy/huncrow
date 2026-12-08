package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"
)

func fakeManager(t *testing.T, root string, config fakeConfig) (*Manager, string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	value, transcript := fakeServerConfig(t, config)
	m := NewManager(root, append(os.Environ(), fakeServerEnv+"="+value), []ServerSpec{{
		Name: "fake", Languages: []string{"go", "javascript"}, Command: []string{executable},
		RootMarkers: []string{"marker"}, InitOptions: json.RawMessage(`{"test":true}`), InstallHint: "install fake",
		FileTypes: map[string]string{".go": "go", ".js": "javascript"},
	}})
	cleanupManager(t, m)
	return m, transcript
}

func fakeServerConfig(t *testing.T, config fakeConfig) (value, transcript string) {
	t.Helper()
	config.Transcript = filepath.Join(t.TempDir(), "transcript.jsonl")
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), config.Transcript
}

func cleanupManager(t *testing.T, m *Manager) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = m.Shutdown(ctx)
	})
}

func waitFor(t *testing.T, timeout time.Duration, description string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func events(t *testing.T, transcript string) []fakeEvent {
	t.Helper()
	result, err := readFakeEvents(transcript)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func matchingEvents(t *testing.T, transcript, method string) []fakeEvent {
	t.Helper()
	var selected []fakeEvent
	for _, event := range events(t, transcript) {
		if event.Method == method {
			selected = append(selected, event)
		}
	}
	return selected
}

func decodeParams[T any](t *testing.T, event fakeEvent) T {
	t.Helper()
	var params T
	if err := json.Unmarshal(event.Params, &params); err != nil {
		t.Fatal(err)
	}
	return params
}

func managerReady(t *testing.T, m *Manager) ServerStatus {
	t.Helper()
	waitFor(t, 5*time.Second, "Ready state", func() bool { return m.Status()[0].State == Ready })
	return m.Status()[0]
}

func testFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
}

type changeParams struct {
	TextDocument   struct{ Version int }
	ContentChanges []contentChange
}

func TestManagerStartupSyncAndFeatures(t *testing.T) {
	root := t.TempDir()
	module := filepath.Join(root, "nested # 模块")
	path := filepath.Join(module, "src", "main.go")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	testFile(t, filepath.Join(module, "marker"))
	gate := filepath.Join(root, "initialize")
	m, transcript := fakeManager(t, root, fakeConfig{
		Gate: gate, Sync: json.RawMessage(`{"openClose":true,"change":2,"save":{"includeText":true}}`),
		Diagnostic: new(1),
	})
	diagnostics := make(chan Diagnostic, 1)
	m.OnDiagnostics(func(gotPath string, version int, items []Diagnostic) {
		_ = m.Status()
		if gotPath == path && version == 1 && len(items) == 1 {
			diagnostics <- items[0]
		}
	})
	statuses := make(chan State, 4)
	m.OnStatus(func(status []ServerStatus) {
		_ = m.Status()
		statuses <- status[0].State
	})

	m.Open(path, "go", 1, "a😀b")
	waitFor(t, 5*time.Second, "initialize request", func() bool {
		return len(matchingEvents(t, transcript, "initialize")) != 0
	})
	if state := m.Status()[0].State; state != Starting {
		t.Fatalf("state with initialize blocked is %v, want Starting", state)
	}

	m.Change(path, 2, []Edit{{Range{0, 1}, "z"}, {Range{5, 6}, "X"}}, "z😀X")
	m.Change(path, 1, nil, "old")
	m.Save(path, "z😀X")
	secondary := filepath.Join(module, "script.js")
	m.Open(secondary, "", 3, "old js")
	m.Close(secondary)
	m.Change(secondary, 4, nil, "unopened")
	waitCtx, cancelWait := context.WithTimeout(t.Context(), 50*time.Millisecond)
	_, waitErr := m.Hover(waitCtx, path, 0)
	cancelWait()
	if !errors.Is(waitErr, context.DeadlineExceeded) {
		t.Errorf("waiting query = %v, want deadline exceeded", waitErr)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	query := make(chan error, 1)
	go func() {
		result, err := m.Completion(ctx, path, 5)
		if err == nil && (len(result) != 1 || result[0].Label != "fake" || result[0].InsertText != "fake()") {
			err = errors.New("unexpected completion response")
		}
		query <- err
	}()
	select {
	case err := <-query:
		t.Fatalf("query returned before initialize completed: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	testFile(t, gate)
	if err := <-query; err != nil {
		t.Fatal(err)
	}

	if status := managerReady(t, m); status.Version != "1.2.3" || status.Restarts != 0 {
		t.Fatalf("ready status = %+v", status)
	}
	verifyStartupTranscript(t, transcript, module)
	select {
	case got := <-diagnostics:
		want := Diagnostic{Range: Range{1, 5}, Severity: 2, Message: "fake diagnostic", Source: "test", Code: "42"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("diagnostic from version 1 = %+v, want %+v", got, want)
		}
	case <-ctx.Done():
		t.Fatal("missing diagnostics for pre-change snapshot")
	}
	for _, want := range []State{Starting, Ready} {
		select {
		case got := <-statuses:
			if got != want {
				t.Errorf("status callback = %v, want %v", got, want)
			}
		case <-ctx.Done():
			t.Fatal("missing status callback")
		}
	}
	hover, err := m.Hover(ctx, path, 1)
	if err != nil || hover == nil || hover.Contents != "**fake**" || !hover.Markdown {
		t.Errorf("hover = %+v, %v", hover, err)
	}
	definition, err := m.Definition(ctx, path, 1)
	if err != nil || !slices.Equal(definition, []Location{{path, Range{0, 1}}}) {
		t.Errorf("definition = %+v, %v", definition, err)
	}
	if err := m.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	all := events(t, transcript)
	if last := all[len(all)-2:]; last[0].Method != "shutdown" || last[1].Method != "exit" {
		t.Errorf("shutdown sequence = %+v", last)
	}
}

func verifyStartupTranscript(t *testing.T, transcript, root string) {
	t.Helper()
	want := []string{
		"start", "initialize", "initialized", "textDocument/didOpen", "textDocument/didChange",
		"textDocument/didSave", "textDocument/didOpen", "textDocument/didClose", "textDocument/completion",
	}
	all := events(t, transcript)
	var methods []string
	for _, event := range all {
		methods = append(methods, event.Method)
	}
	if !slices.Equal(methods, want) {
		t.Fatalf("wire sequence = %v, want %v", methods, want)
	}
	init := decodeParams[struct {
		RootURI               string
		InitializationOptions map[string]bool
		Capabilities          struct {
			General struct{ PositionEncodings []PosEncoding }
			Window  struct{ WorkDoneProgress bool }
		}
	}](t, all[1])
	if init.RootURI != fileURI(root) || !init.InitializationOptions["test"] ||
		!init.Capabilities.Window.WorkDoneProgress ||
		!slices.Equal(init.Capabilities.General.PositionEncodings, []PosEncoding{PositionUTF8, PositionUTF16}) {
		t.Errorf("initialize = %+v", init)
	}
	change := decodeParams[changeParams](t, all[4])
	if change.TextDocument.Version != 2 || len(change.ContentChanges) != 2 {
		t.Fatalf("change = %+v", change)
	}
	a, b := change.ContentChanges[0], change.ContentChanges[1]
	if a.Text != "X" || a.Range == nil || a.Range.Start.Character != 3 ||
		b.Text != "z" || b.Range == nil || b.Range.Start.Character != 0 {
		t.Errorf("unexpected UTF-16 changes: %+v", change)
	}
	if save := decodeParams[struct{ Text string }](t, all[5]); save.Text != "z😀X" {
		t.Errorf("save text = %q", save.Text)
	}
}

func TestManagerFullSyncAndUTF8(t *testing.T) {
	root := t.TempDir()
	m, transcript := fakeManager(t, root, fakeConfig{Sync: json.RawMessage("1"), Encoding: PositionUTF8})
	path := filepath.Join(root, "main.go")
	m.Open(path, "go", 1, "a")
	managerReady(t, m)
	m.Change(path, 2, []Edit{{Range{1, 1}, "😀"}}, "a😀")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := m.Completion(ctx, path, 5); err != nil {
		t.Fatal(err)
	}
	changes := matchingEvents(t, transcript, "textDocument/didChange")
	if len(changes) != 1 {
		t.Fatalf("got %d changes, want 1", len(changes))
	}
	change := decodeParams[changeParams](t, changes[0])
	if len(change.ContentChanges) != 1 || change.ContentChanges[0].Range != nil || change.ContentChanges[0].Text != "a😀" {
		t.Errorf("full-sync changes = %+v", change.ContentChanges)
	}
	req := matchingEvents(t, transcript, "textDocument/completion")
	pos := decodeParams[struct{ Position Position }](t, req[0])
	if pos.Position != (Position{Character: 5}) {
		t.Errorf("negotiated UTF-8 position = %+v", pos)
	}
}

func TestManagerConcurrentQueriesAndEdits(t *testing.T) {
	root := t.TempDir()
	m, transcript := fakeManager(t, root, fakeConfig{})
	path := filepath.Join(root, "file.go")
	m.Open(path, "go", 1, "a")
	managerReady(t, m)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var workers sync.WaitGroup
	for i := range 32 {
		workers.Go(func() {
			m.Change(path, i+2, nil, "a😀")
			if _, err := m.Completion(ctx, path, 5); err != nil {
				t.Errorf("completion: %v", err)
			}
		})
	}
	workers.Wait()
	previous := 1
	for _, event := range matchingEvents(t, transcript, "textDocument/didChange") {
		change := decodeParams[changeParams](t, event)
		if version := change.TextDocument.Version; version <= previous {
			t.Errorf("non-monotonic wire version %d after %d", version, previous)
		}
		previous = change.TextDocument.Version
	}
	if previous != 33 {
		t.Fatalf("last version = %d, want 33", previous)
	}
}
