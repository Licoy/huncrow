package search

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/workspace"
)

func TestRunMultiAndReplace(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "alpha")
	dirB := filepath.Join(base, "beta")
	dirNested := filepath.Join(dirA, "nested")
	for _, d := range []string{dirA, dirB, dirNested} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dirA, "one.txt"), []byte("hello needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirNested, "nest.txt"), []byte("nested needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "two.txt"), []byte("beta needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, _, err := workspace.OpenMulti(workspace.MultiOptions{
		Folders: []workspace.FolderSpec{{Path: dirA}, {Path: dirNested}, {Path: dirB}},
	}, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	roots := make([]SearchRoot, 0, len(ws.Folders()))
	for _, f := range ws.Folders() {
		sub, _ := ws.SubWorkspace(f.Root)
		roots = append(roots, SearchRoot{Name: f.Name, Root: f.Root, Workspace: sub})
	}

	var found []FileResult
	sum, err := RunMulti(context.Background(), roots, Query{Pattern: "needle", Workspace: ws}, func(r FileResult) {
		found = append(found, r)
	})
	if err != nil {
		t.Fatalf("RunMulti: %v", err)
	}
	// nested/nest.txt must only be emitted once despite overlapping roots.
	if len(found) != 3 || sum.Matches < 3 {
		t.Fatalf("found=%d sum=%+v, want 3 unique files", len(found), sum)
	}

	// Replace works across all roots through the multi-root workspace.
	targets := make([]ReplaceTarget, len(found))
	for i, f := range found {
		targets[i] = ReplaceTarget{Path: f.Path, Stamp: f.Stamp}
	}
	repSum, err := Replace(context.Background(), ws.Root(), Query{Pattern: "needle", Workspace: ws}, "REPLACED", targets)
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if repSum.Files != 3 || repSum.Replacements != 3 {
		t.Fatalf("Replace summary = %+v, want 3 files / 3 replacements", repSum)
	}
	for _, f := range found {
		data, rerr := os.ReadFile(f.Path)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if string(data) != "hello REPLACED\n" && string(data) != "nested REPLACED\n" && string(data) != "beta REPLACED\n" {
			t.Errorf("unexpected content in %s: %q", f.Path, string(data))
		}
	}
}

func TestMultiIndexFindAndApply(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "svc-a")
	dirB := filepath.Join(base, "svc-b")
	if err := os.MkdirAll(filepath.Join(dirA, "cmd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dirB, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirA, "cmd", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "pkg", "main.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, _, err := workspace.OpenMulti(workspace.MultiOptions{
		Folders: []workspace.FolderSpec{{Path: dirA}, {Path: dirB}},
	}, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	roots := make([]SearchRoot, 0, len(ws.Folders()))
	for _, f := range ws.Folders() {
		sub, _ := ws.SubWorkspace(f.Root)
		roots = append(roots, SearchRoot{Name: f.Name, Root: f.Root, Workspace: sub})
	}
	ix := NewMultiIndex(roots, IndexOptions{WorkspaceOnly: true})
	if err := ix.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if ix.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", ix.Len())
	}

	matches := ix.Find("main.go", 10)
	if len(matches) != 2 {
		t.Fatalf("Find(main.go) = %+v, want 2 matches", matches)
	}
	gotPaths := []string{matches[0].Path, matches[1].Path}
	if !slices.Contains(gotPaths, "svc-a/cmd/main.go") || !slices.Contains(gotPaths, "svc-b/pkg/main.go") {
		t.Fatalf("Find(main.go) paths = %v", gotPaths)
	}

	// Folder-qualified search narrows to svc-b.
	bMatches := ix.Find("svc-b/main", 10)
	if len(bMatches) != 1 || bMatches[0].Path != "svc-b/pkg/main.go" || bMatches[0].Root != ws.Roots()[1] || bMatches[0].Rel != "pkg/main.go" {
		t.Fatalf("Find(svc-b/main) = %+v", bMatches)
	}

	// Incremental change applies to the matching sub-index.
	newFile := filepath.Join(ws.Roots()[1], "pkg", "extra.go")
	if err := os.WriteFile(newFile, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ix.Apply([]workspace.Change{{Op: workspace.Created, Path: newFile}})
	if got := ix.Find("extra.go", 10); len(got) != 1 || got[0].Path != "svc-b/pkg/extra.go" {
		t.Fatalf("Find(extra.go) after Apply = %+v", got)
	}
}
