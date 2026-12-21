package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGoplsRename(t *testing.T) {
	const source = `package smoke

func use() {
    _ = "😀 Target"; _ = Target(); _ = TargetExtra()
    { Target := 1; _ = Target }
}
`
	const target = `package smoke

func Target() int { return 1 }
func TargetExtra() int { return 2 }
`
	m, root := newGoplsSmoke(t, source, target)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	path := filepath.Join(root, "source.go")
	m.Open(path, "go", 1, source)
	offset := strings.Index(source, "Target()")
	position, err := m.PrepareRename(ctx, path, offset+2)
	if err != nil || position.Placeholder != "Target" {
		t.Fatalf("prepare = %q, %v", position.Placeholder, err)
	}
	if ready, supported := m.RenameSupport(path); !ready || !supported {
		t.Fatal("rename unavailable")
	}
	result, err := m.Rename(ctx, position, "Changed")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 2 {
		t.Fatalf("files: %+v", result.Files)
	}
	expected := map[string]string{path: source, filepath.Join(root, "target.go"): target}
	for _, file := range result.Files {
		original := expected[file.Path]
		at := strings.Index(original, "Target()")
		want := TextEdit{Start: at, End: at + len("Target"), NewText: "Changed"}
		if file.Text != original || len(file.Edits) != 1 || file.Edits[0] != want {
			t.Fatalf("expected only %v in %s, got %+v", want, file.Path, file)
		}
		delete(expected, file.Path)
	}
	if len(expected) != 0 {
		t.Fatalf("missing files: %v", expected)
	}
	if _, err := m.Rename(ctx, position, "TargetExtra"); err == nil {
		t.Fatal("name conflict was accepted")
	}
	m.Change(path, 2, nil, source+"\n")
	if _, err := m.Rename(ctx, position, "Next"); !errors.Is(err, ErrStaleRename) {
		t.Fatalf("stale error: %v", err)
	}
}

func TestPrepareRenameResponses(t *testing.T) {
	const span = `{"start":{"line":0,"character":2},"end":{"line":0,"character":5}}`
	for _, tt := range []struct {
		raw, want string
		reject    bool
	}{
		{span, "foo", false},
		{`{"range":` + span + `,"placeholder":"name"}`, "name", false},
		{`{"defaultBehavior":true}`, "", false},
		{`null`, "", true},
		{`{"defaultBehavior":false}`, "", true},
		{`{"start":{"line":0,"character":1},"end":{"line":0,"character":5}}`, "", true},
		{`{"start":{"line":0,"character":2},"end":{"line":0,"character":6}}`, "", true},
	} {
		got, err := decodePrepareRename(json.RawMessage(tt.raw), "😀foo", PositionUTF16)
		if got != tt.want || (err != nil) != tt.reject {
			t.Errorf("%s: got %q %v", tt.raw, got, err)
		}
	}
}

func TestRenameCapabilities(t *testing.T) {
	for _, raw := range []string{"true", "false", "{}"} {
		t.Run(raw, func(t *testing.T) {
			m, transcript := fakeManager(t, t.TempDir(), fakeConfig{Capabilities: json.RawMessage(`{"renameProvider":` + raw + `}`)})
			m.Open("main.go", "go", 1, "package main")
			target, err := m.PrepareRename(t.Context(), "main.go", 10)
			if raw == "false" {
				if !errors.Is(err, ErrUnsupported) {
					t.Fatal(err)
				}
			} else if err != nil || target.Placeholder != "" {
				t.Fatalf("prepare: %q, %v", target.Placeholder, err)
			}
			if got := matchingEvents(t, transcript, "textDocument/prepareRename"); len(got) != 0 {
				t.Fatal("unexpected prepare request")
			}
		})
	}
}
