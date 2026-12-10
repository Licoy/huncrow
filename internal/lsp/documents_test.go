package lsp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/workspace"
)

func TestIncrementalEditsPreserveDocumentText(t *testing.T) {
	tests := []struct {
		name, previous, full string
		edits                []Edit
		wantChanges          int
	}{
		{
			name: "endpoints touching", previous: "a😀p", full: "替yz",
			edits: []Edit{{Range{5, 6}, "z"}, {Range{0, 1}, "替"}, {Range{1, 5}, "y"}}, wantChanges: 3,
		},
		{
			name: "inserts at same point", previous: "a😀p", full: "a12😀p",
			edits: []Edit{{Range{1, 1}, "1"}, {Range{1, 1}, "2"}}, wantChanges: 2,
		},
		{
			name: "overlapping ranges", previous: "abc", full: "d",
			edits: []Edit{{Range{0, 2}, "d"}, {Range{1, 3}, "c"}}, wantChanges: 1,
		},
		{
			name: "edits from skipped version", previous: "abc", full: "axy",
			edits: []Edit{{Range{2, 3}, "y"}}, wantChanges: 1,
		},
		{
			name: "standalone CR becomes CRLF", previous: "a\rX", full: "a-\nX",
			edits: []Edit{{Range{1, 2}, "-"}, {Range{2, 2}, "\n"}}, wantChanges: 1,
		},
		{
			name: "CRLF midpoint", previous: "a\r\nX", full: "a\nX",
			edits: []Edit{{Range{1, 2}, ""}}, wantChanges: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			changes := incrementalChanges(tc.previous, tc.full, tc.edits, PositionUTF16)
			got := tc.previous
			for _, change := range changes {
				if change.Range == nil {
					t.Fatal("incremental content change needs a range")
				}
				r := change.Range.offsets(got, PositionUTF16)
				got = got[:r.Start] + change.Text + got[r.End:]
			}
			if got != tc.full || len(changes) != tc.wantChanges {
				t.Errorf("wire edits result %q (%d edits), want %q (%d edits)", got, len(changes), tc.full, tc.wantChanges)
			}
		})
	}
}

func TestManagerDefinitionUsesOpenTargetText(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "main.go")
	target := filepath.Join(root, "target.custom")
	if err := os.WriteFile(target, []byte("disk"), 0600); err != nil {
		t.Fatal(err)
	}
	m, _ := fakeManager(t, root, fakeConfig{DefinitionURI: fileURI(target)})
	m.Open(source, "go", 1, "source")
	m.Open(target, "custom", 1, "old")
	m.Change(target, 2, nil, "界")
	m.Save(target, "界")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	if _, err := m.Completion(ctx, target, 0); err == nil {
		t.Error("completion on a language without a server succeeded")
	}
	for _, end := range []int{len("界"), 1} {
		got, err := m.Definition(ctx, source, 0)
		want := []Location{{Path: target, Range: Range{End: end}}}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("definition = %+v, %v, want %+v", got, err, want)
		}
		m.Close(target)
	}
	if _, err := m.targetText(root); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("directory target error = %v, want regular file validation", err)
	}
	if _, err := m.targetText(filepath.Join(root, "missing.target")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing target error = %v, want os.ErrNotExist", err)
	}
}

func TestManagerDefinitionReadsTargetOutsideWorkspace(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "main.go")
	target := filepath.Join(t.TempDir(), "mod@v1.0.0", "lib.go")
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("界"), 0400); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Open(root, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	m, _ := fakeManager(t, root, fakeConfig{DefinitionURI: fileURI(target)})
	m.SetWorkspaceFiles(ws)
	m.Open(source, "go", 1, "source")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	got, err := m.Definition(ctx, source, 0)
	want := []Location{{Path: target, Range: Range{End: len("界")}}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("definition = %+v, %v, want %+v", got, err, want)
	}
	if _, err := m.targetTextContext(ctx, target); !errors.Is(err, workspace.ErrOutsideWorkspace) {
		t.Errorf("edit target outside workspace error = %v, want ErrOutsideWorkspace", err)
	}
}
