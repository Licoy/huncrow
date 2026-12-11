package session

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestStateRoundTrip(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(t.TempDir(), "state")
	main := filepath.Join(root, "main.go")
	readme := filepath.Join(root, "README.md")
	writeSessionFixture(t, main, "package main")
	writeSessionFixture(t, readme, "# project")
	want := State{
		Version: 1, Root: root,
		Tabs: []Tab{
			{Path: main, Pinned: true, Group: 0, Line: 12, Col: 4, Scroll: 6.5},
			{Path: readme, Group: 1, Line: 3, Col: 1, Scroll: 2.5},
		},
		Active: [2]int{0, 1}, Split: true, SplitRatio: 0.375,
		SidebarW: 250, SidebarOpen: true, PanelH: 145, PanelOpen: true,
		StructureW: 310.5, StructureOpen: true,
		AIW: 412.5, AIOpen: true,
		PanelView: "terminal", View: "search",
		Expanded: []string{"internal/session", "test"}, SearchQuery: "workspace",
		GitUpdateMethod: "rebase", GitUpdateAutoStash: true, GitUpdateSkipDialog: true,
	}
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir, root)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load() = %+v, %v, want %+v", got, err, want)
	}
	path := sessionFixturePath(t, dir, root)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "{\n  \"version\": 1,") || !strings.HasSuffix(string(data), "}\n") {
		t.Fatalf("workspace JSON missing two-space indentation or final newline: %s", data)
	}
	if strings.Contains(string(data), `"markdownMode"`) {
		t.Fatalf("expected empty markdownMode to be omitted from JSON: %s", data)
	}
	if strings.Contains(string(data), `"pythonEnv"`) {
		t.Fatalf("expected empty pythonEnv to be omitted from JSON: %s", data)
	}
}

func TestStatePythonEnvRoundTrip(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(t.TempDir(), "state")
	want := State{
		Version:   1,
		Root:      root,
		Active:    [2]int{-1, -1},
		PythonEnv: filepath.Join(root, ".venv", "bin", "python"),
	}
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir, root)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load() = %+v, %v; want %+v", got, err, want)
	}
}

func TestStateTabMarkdownModeRoundTrip(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(t.TempDir(), "state")
	docA := filepath.Join(root, "README.md")
	docB := filepath.Join(root, "GUIDE.md")
	writeSessionFixture(t, docA, "# A")
	writeSessionFixture(t, docB, "# B")
	want := State{
		Version: 1,
		Root:    root,
		Tabs: []Tab{
			{Path: docA, Pinned: true, Group: 0, MarkdownMode: "preview"},
			{Path: docB, Pinned: true, Group: 0, MarkdownMode: "split"},
		},
		Active: [2]int{0, -1},
	}
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir, root)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load() = %+v, %v; want %+v", got, err, want)
	}
}

func TestStateTabStickyRoundTrip(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(t.TempDir(), "state")
	docA := filepath.Join(root, "a.go")
	docB := filepath.Join(root, "b.go")
	writeSessionFixture(t, docA, "package a")
	writeSessionFixture(t, docB, "package b")
	want := State{
		Version: 1,
		Root:    root,
		Tabs: []Tab{
			{Path: docA, Pinned: true, Sticky: true, Group: 0},
			{Path: docB, Pinned: true, Group: 0},
		},
		Active: [2]int{1, -1},
	}
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir, root)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load() = %+v, %v; want %+v", got, err, want)
	}
	data, err := os.ReadFile(sessionFixturePath(t, dir, root))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), `"sticky": true`); n != 1 {
		t.Fatalf("expected sticky only on the sticky tab, found %d in %s", n, data)
	}
}

func TestStateTabWithoutStickyLoads(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	path := filepath.Join(root, "old.go")
	writeSessionFixture(t, path, "package old")
	data, err := json.Marshal(map[string]any{
		"version": 1,
		"tabs":    []map[string]any{{"path": path, "pinned": true, "group": 0}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeSessionFixture(t, sessionFixturePath(t, dir, root), string(data))
	got, err := Load(dir, root)
	if err != nil || len(got.Tabs) != 1 || !got.Tabs[0].Pinned || got.Tabs[0].Sticky {
		t.Fatalf("Load() = %+v, %v; want one pinned, non-sticky tab", got, err)
	}
}

func TestStateFilePath(t *testing.T) {
	t.Chdir(t.TempDir())
	parent, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	input := filepath.FromSlash("Unused/../Project/./Source/")
	canonical := filepath.Join(parent, "Project", "Source")

	for _, goos := range []string{"linux", "darwin", "windows"} {
		t.Run(goos, func(t *testing.T) {
			hashInput := canonical
			if goos != "linux" {
				hashInput = strings.ToLower(hashInput)
			}
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte(hashInput)))
			want := filepath.Join(dir, "workspaces", hash[:16]+".json")
			got, err := stateFilePath(dir, input, goos)
			if err != nil || got != want {
				t.Fatalf("stateFilePath(%q, %q) = %q, %v, want %q", input, goos, got, err, want)
			}
		})
	}
}

func TestStateLoadMissing(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	got, err := Load(dir, root)
	want := State{Root: root, Version: 1, Active: [2]int{-1, -1}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load() = %+v, %v, want %+v, nil", got, err, want)
	}
}

func TestStateLoadCorrupt(t *testing.T) {
	for _, source := range []string{`{"version":`, `{"version":"1"}`, `null`} {
		t.Run(source, func(t *testing.T) {
			dir, root := t.TempDir(), t.TempDir()
			writeSessionFixture(t, sessionFixturePath(t, dir, root), source)
			got, err := Load(dir, root)
			want := State{Root: root, Version: 1, Active: [2]int{-1, -1}}
			if !errors.Is(err, ErrCorrupt) || !reflect.DeepEqual(got, want) {
				t.Fatalf("Load() = %+v, %v, want %+v and ErrCorrupt", got, err, want)
			}
		})
	}
}

func TestStateLoadReadError(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	path := sessionFixturePath(t, dir, root)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir, root)
	var readErr *os.PathError
	if !errors.As(err, &readErr) || errors.Is(err, ErrCorrupt) || readErr.Path != path {
		t.Fatalf("Load() error = %v, want an I/O error for %q", err, path)
	}
}

func TestStateLoadCleanup(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	a := Tab{Path: filepath.Join(root, "a.txt"), Group: 1}
	b := Tab{Path: filepath.Join(root, "b.txt"), Group: 0}
	writeSessionFixture(t, a.Path, "a")
	writeSessionFixture(t, b.Path, "b")
	state := State{
		Root: root, Version: 1, Active: [2]int{4, 2},
		Tabs: []Tab{
			{Path: filepath.Join(root, "missing-first"), Group: 0},
			a,
			{Path: filepath.Join(root, "missing-active"), Group: 1},
			{Path: filepath.Join(a.Path, "missing-child"), Group: 0},
			b,
		},
		Expanded: []string{"src", "src/sub", "src", "docs", "src/sub"},
	}
	if err := Save(dir, state); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir, root)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Tab{a, b}; !reflect.DeepEqual(got.Tabs, want) {
		t.Fatalf("Tabs = %+v, want %+v", got.Tabs, want)
	}
	if want := [2]int{1, -1}; got.Active != want {
		t.Fatalf("Active = %v, want %v", got.Active, want)
	}
	if want := []string{"src", "src/sub", "docs"}; !reflect.DeepEqual(got.Expanded, want) {
		t.Fatalf("Expanded = %v, want %v", got.Expanded, want)
	}
}

func TestStateLoadForwardCompatible(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	path := filepath.Join(root, "note.txt")
	writeSessionFixture(t, path, "note")
	data, err := json.Marshal(map[string]any{
		"version": 42, "view": "git", "searchQuery": "todo", "futureSetting": true,
		"tabs": []map[string]any{{"path": path, "line": 3, "futureTabSetting": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeSessionFixture(t, sessionFixturePath(t, dir, root), string(data))
	got, err := Load(dir, root)
	want := State{
		Version: 42, Root: root, Tabs: []Tab{{Path: path, Line: 3}},
		Active: [2]int{-1, -1}, View: "git", SearchQuery: "todo",
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load() = %+v, %v, want %+v", got, err, want)
	}
}

func TestStateDelete(t *testing.T) {
	dir, root, other := t.TempDir(), t.TempDir(), t.TempDir()
	for _, workspace := range []string{root, other} {
		if err := Save(dir, State{Root: workspace, Version: 1, SearchQuery: "persisted"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := Delete(dir, root); err != nil {
		t.Fatal(err)
	}
	if err := Delete(dir, root); err != nil {
		t.Fatalf("deleting missing state: %v", err)
	}
	if _, err := os.Stat(sessionFixturePath(t, dir, root)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted state file still present or inaccessible: %v", err)
	}
	if got, err := Load(dir, other); err != nil || got.SearchQuery != "persisted" {
		t.Fatalf("Load() for undeleted workspace = %+v, %v", got, err)
	}
}

func sessionFixturePath(t *testing.T, dir, root string) string {
	t.Helper()
	path, err := stateFilePath(dir, root, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func writeSessionFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
