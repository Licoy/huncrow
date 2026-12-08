package lsp

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPublishDiagnosticsDecodesTags(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "unused.go")
	src := "import foo\nlet money = 3\nlet old = 1\n"
	m, _ := fakeManager(t, root, fakeConfig{})
	m.Open(path, "go", 1, src)
	managerReady(t, m)

	m.mu.Lock()
	s, session := m.servers[0], m.servers[0].session
	m.mu.Unlock()
	gotCh := make(chan []Diagnostic, 1)
	m.OnDiagnostics(func(gotPath string, version int, items []Diagnostic) {
		if gotPath == path && version == 1 {
			gotCh <- slices.Clone(items)
		}
	})

	params, err := json.Marshal(map[string]any{
		"uri": fileURI(path), "version": 1,
		"diagnostics": []map[string]any{
			{
				"range":    protocolRange{Start: Position{Line: 0, Character: 0}, End: Position{Line: 0, Character: 10}},
				"severity": 4, "message": "unused import", "source": "ts", "code": 6192,
				"tags": []int{1},
			},
			{
				"range":    protocolRange{Start: Position{Line: 1, Character: 4}, End: Position{Line: 1, Character: 9}},
				"severity": 4, "message": "unused variable", "source": "ts", "code": 6133,
				"tags": []int{1, 2},
			},
			{
				"range":    protocolRange{Start: Position{Line: 2, Character: 4}, End: Position{Line: 2, Character: 7}},
				"severity": 2, "message": "empty tags", "source": "ts",
				"tags": []int{},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.notification(s, session, "textDocument/publishDiagnostics", params)

	var got []Diagnostic
	select {
	case got = <-gotCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for tagged diagnostics")
	}

	want := []Diagnostic{
		{
			Range: Range{0, 10}, Severity: 4, Message: "unused import", Source: "ts", Code: "6192",
			Tags: []DiagnosticTag{DiagnosticTagUnnecessary},
		},
		{
			Range: Range{15, 20}, Severity: 4, Message: "unused variable", Source: "ts", Code: "6133",
			Tags: []DiagnosticTag{DiagnosticTagUnnecessary, DiagnosticTagDeprecated},
		},
		{
			Range: Range{29, 32}, Severity: 2, Message: "empty tags", Source: "ts",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("diagnostics = %+v, want %+v", got, want)
	}
	if !got[0].HasTag(DiagnosticTagUnnecessary) || got[0].HasTag(DiagnosticTagDeprecated) {
		t.Errorf("got[0].HasTag mismatch: %+v", got[0].Tags)
	}
	if !got[1].HasTag(DiagnosticTagUnnecessary) || !got[1].HasTag(DiagnosticTagDeprecated) {
		t.Errorf("got[1].HasTag mismatch: %+v", got[1].Tags)
	}
	if got[2].HasTag(DiagnosticTagUnnecessary) {
		t.Errorf("got[2] unexpectedly marked unnecessary: %+v", got[2].Tags)
	}
}

func TestPullDiagnosticsDecodesTags(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "unused.go")
	m, _ := fakeManager(t, root, fakeConfig{
		Capabilities: json.RawMessage(tsgoPullCapabilities),
		PullDiagnostics: []fakePullResponse{{
			Result: json.RawMessage(`{
				"kind": "full",
				"resultId": "tags-1",
				"items": [{
					"range": {"start":{"line":0,"character":4},"end":{"line":0,"character":9}},
					"severity": 4,
					"code": 6133,
					"source": "ts",
					"message": "'money' is declared but its value is never read.",
					"tags": [1]
				}]
			}`),
		}},
	})
	diags := captureDiagnostics(m)
	m.Open(path, "go", 1, "let money = 3")
	ev := receiveDiag(t, diags)
	want := []Diagnostic{{
		Range: Range{4, 9}, Severity: 4, Message: "'money' is declared but its value is never read.",
		Source: "ts", Code: "6133", Tags: []DiagnosticTag{DiagnosticTagUnnecessary},
	}}
	if !reflect.DeepEqual(ev.items, want) {
		t.Fatalf("pull diagnostics = %+v, want %+v", ev.items, want)
	}
}

func TestPublishDiagnosticsMatchesWindowsDriveLetterCase(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("drive-letter case differences are Windows-specific")
	}
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	testFile(t, path)
	m, _ := fakeManager(t, root, fakeConfig{})
	m.Open(path, "go", 1, "package main")
	managerReady(t, m)

	m.mu.Lock()
	s, session := m.servers[0], m.servers[0].session
	m.mu.Unlock()
	got := make(chan string, 1)
	m.OnDiagnostics(func(gotPath string, version int, items []Diagnostic) {
		if version == 1 && len(items) == 1 && items[0].Message == "boom" {
			got <- gotPath
		}
	})

	// Volar-based servers lower-case the drive letter in file URIs.
	uri := fileURI(path)
	const prefix = "file:///"
	lowerURI := prefix + strings.ToLower(uri[len(prefix):len(prefix)+1]) + uri[len(prefix)+1:]
	params, err := json.Marshal(map[string]any{
		"uri": lowerURI, "version": 1,
		"diagnostics": []map[string]any{{
			"range":    protocolRange{Start: Position{}, End: Position{Character: 4}},
			"severity": 1, "message": "boom", "source": "ts", "code": 2322,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.notification(s, session, "textDocument/publishDiagnostics", params)
	select {
	case gotPath := <-got:
		if gotPath != path {
			t.Errorf("diagnostic path = %q, want the opened path %q", gotPath, path)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("diagnostics for a differently-cased drive letter were dropped")
	}
}
