package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceFileRoundTripAndJSONC(t *testing.T) {
	base := t.TempDir()
	projA := filepath.Join(base, "proj-a")
	projB := filepath.Join(base, "sub", "proj-b")
	if err := os.MkdirAll(projA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projB, 0o755); err != nil {
		t.Fatal(err)
	}
	wsPath := filepath.Join(base, "dev.code-workspace")
	jsonc := "\xef\xbb\xbf{\n" +
		"  // VS Code workspace file\n" +
		"  \"folders\": [\n" +
		"    { \"path\": \"proj-a\" },\n" +
		"    { \"path\": \"sub/proj-b\", \"name\": \"Backend\", },\n" +
		"  ],\n" +
		"  /* preserved settings */\n" +
		"  \"settings\": {\n" +
		"    \"editor.tabSize\": 4,\n" +
		"  },\n" +
		"  \"extensions\": {\n" +
		"    \"recommendations\": [\"golang.go\"],\n" +
		"  },\n" +
		"}\n"
	if err := os.WriteFile(wsPath, []byte(jsonc), 0o644); err != nil {
		t.Fatal(err)
	}

	if !IsWorkspaceFile(wsPath) {
		t.Fatalf("IsWorkspaceFile(%q) = false, want true", wsPath)
	}
	if IsWorkspaceFile(filepath.Join(base, "notes.json")) {
		t.Fatal("IsWorkspaceFile returned true for .json")
	}
	if got := WorkspaceFileName(wsPath); got != "dev" {
		t.Fatalf("WorkspaceFileName = %q, want %q", got, "dev")
	}

	wf, err := ReadWorkspaceFile(wsPath)
	if err != nil {
		t.Fatalf("ReadWorkspaceFile: %v", err)
	}
	if len(wf.Folders) != 2 {
		t.Fatalf("len(wf.Folders) = %d, want 2", len(wf.Folders))
	}
	if wf.Folders[0].Path != "proj-a" || wf.Folders[0].Name != "" {
		t.Errorf("folder 0 = %+v", wf.Folders[0])
	}
	if wf.Folders[1].Path != "sub/proj-b" || wf.Folders[1].Name != "Backend" {
		t.Errorf("folder 1 = %+v", wf.Folders[1])
	}
	if _, ok := wf.Raw["settings"]; !ok {
		t.Fatal("expected settings to be preserved in Raw")
	}

	resolved, err := ResolveWorkspaceFolders(wf)
	if err != nil {
		t.Fatalf("ResolveWorkspaceFolders: %v", err)
	}
	wantA, _ := filepath.EvalSymlinks(projA)
	wantB, _ := filepath.EvalSymlinks(projB)
	if resolved[0].Path != wantA || resolved[1].Path != wantB || resolved[1].Name != "Backend" {
		t.Fatalf("resolved = %+v, want %q and %q", resolved, wantA, wantB)
	}

	// Add a third folder and rewrite while preserving settings and extensions.
	projC := filepath.Join(base, "proj-c")
	if err := os.MkdirAll(projC, 0o755); err != nil {
		t.Fatal(err)
	}
	nextFolders := append(resolved, FolderSpec{Path: projC, Name: "proj-c"})
	if err := WriteWorkspaceFile(wsPath, nextFolders, wf.Raw); err != nil {
		t.Fatalf("WriteWorkspaceFile: %v", err)
	}

	wf2, err := ReadWorkspaceFile(wsPath)
	if err != nil {
		t.Fatalf("ReadWorkspaceFile after write: %v", err)
	}
	if len(wf2.Folders) != 3 {
		t.Fatalf("len(wf2.Folders) = %d, want 3", len(wf2.Folders))
	}
	if wf2.Folders[0].Path != "proj-a" || wf2.Folders[1].Path != "sub/proj-b" || wf2.Folders[1].Name != "Backend" || wf2.Folders[2].Path != "proj-c" || wf2.Folders[2].Name != "" {
		t.Errorf("rewritten folders = %+v", wf2.Folders)
	}
	var settingsMap map[string]any
	if err := json.Unmarshal(wf2.Raw["settings"], &settingsMap); err != nil || settingsMap["editor.tabSize"] != float64(4) {
		t.Errorf("preserved settings = %s, err=%v", string(wf2.Raw["settings"]), err)
	}
	if _, ok := wf2.Raw["extensions"]; !ok {
		t.Error("expected extensions key to survive WriteWorkspaceFile")
	}
}

func TestReadWorkspaceFileErrors(t *testing.T) {
	base := t.TempDir()
	cases := []struct {
		name    string
		content string
	}{
		{"missing-folders", `{"settings":{}}`},
		{"non-object", `["a"]`},
		{"empty-path", `{"folders":[{"path":"  "}]}`},
		{"unterminated-comment", `{"folders":[] /* oops`},
		{"invalid-json", `{"folders":[`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(base, tc.name+".code-workspace")
			if err := os.WriteFile(p, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadWorkspaceFile(p); err == nil {
				t.Fatalf("ReadWorkspaceFile(%s) succeeded, want error", tc.name)
			}
		})
	}
	if _, err := ReadWorkspaceFile(base); err == nil {
		t.Fatal("ReadWorkspaceFile on directory succeeded, want error")
	}
}

func TestOpenMultiAndOperations(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "alpha", "app")
	dirB := filepath.Join(base, "beta", "app")
	dirNested := filepath.Join(dirA, "nested")
	for _, d := range []string{dirA, dirB, dirNested} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	missingDir := filepath.Join(base, "does-not-exist")

	ws, skipped, err := OpenMulti(MultiOptions{
		Folders: []FolderSpec{
			{Path: dirA},
			{Path: dirB, Name: "Beta App"},
			{Path: dirA}, // duplicate should be ignored
			{Path: dirNested},
			{Path: missingDir},
		},
	}, Options{})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	defer ws.Close()

	if !ws.IsMultiRoot() {
		t.Fatal("expected IsMultiRoot() == true")
	}
	if !IsUntitledID(ws.ID()) {
		t.Fatalf("expected untitled ID, got %q", ws.ID())
	}
	if len(skipped) != 1 || skipped[0].Spec.Path != missingDir {
		t.Fatalf("skipped = %+v, want 1 missing entry", skipped)
	}
	folders := ws.Folders()
	if len(folders) != 3 {
		t.Fatalf("len(folders) = %d, want 3", len(folders))
	}
	if folders[1].Name != "Beta App" {
		t.Errorf("folder 1 name = %q, want %q", folders[1].Name, "Beta App")
	}

	rootA, rootB, rootNested := folders[0].Root, folders[1].Root, folders[2].Root
	if ws.Root() != rootA {
		t.Errorf("Root() = %q, want %q", ws.Root(), rootA)
	}
	if !ws.IsRoot(rootA) || !ws.IsRoot(rootB) || !ws.IsRoot(rootNested) || ws.IsRoot(base) {
		t.Errorf("unexpected IsRoot results")
	}

	// Longest-prefix match: file inside dirNested belongs to rootNested, not rootA.
	nestedFile := filepath.Join(rootNested, "inside.txt")
	if err := ws.CreateFile(nestedFile); err != nil {
		t.Fatalf("CreateFile nested: %v", err)
	}
	if got, ok := ws.FolderFor(nestedFile); !ok || got.Root != rootNested {
		t.Fatalf("FolderFor(nestedFile) = (%+v, %v), want %q", got, ok, rootNested)
	}
	if f, rel, ok := ws.RelPath(nestedFile); !ok || f.Root != rootNested || rel != "inside.txt" {
		t.Fatalf("RelPath(nestedFile) = (%+v, %q, %v)", f, rel, ok)
	}

	// File ops across roots.
	fileA := filepath.Join(rootA, "a.txt")
	fileB := filepath.Join(rootB, "b.txt")
	if err := ws.CreateFile(fileA); err != nil {
		t.Fatalf("CreateFile A: %v", err)
	}
	if err := ws.CreateFile(fileB); err != nil {
		t.Fatalf("CreateFile B: %v", err)
	}
	ctx := context.Background()
	if _, err := ws.WriteFile(ctx, fileA, []byte("hello A"), nil, WriteFileOptions{Force: true}); err != nil {
		t.Fatalf("WriteFile A: %v", err)
	}
	if _, err := ws.WriteFile(ctx, fileB, []byte("hello B"), nil, WriteFileOptions{Force: true}); err != nil {
		t.Fatalf("WriteFile B: %v", err)
	}
	resB, err := ws.ReadFile(ctx, fileB, ReadFileOptions{})
	if err != nil || string(resB.Data) != "hello B" {
		t.Fatalf("ReadFile B = (%q, %v)", string(resB.Data), err)
	}

	// StatBatch spans roots and marks out-of-workspace paths as non-existent.
	outside := filepath.Join(base, "outside.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	stats, err := ws.StatBatch(ctx, []string{fileA, fileB, outside})
	if err != nil {
		t.Fatalf("StatBatch: %v", err)
	}
	if !stats[fileA].Exists || !stats[fileB].Exists || stats[outside].Exists {
		t.Fatalf("StatBatch = %+v", stats)
	}

	// Cross-root rename must fail with ErrOutsideWorkspace.
	if err := ws.Rename(fileA, filepath.Join(rootB, "a-renamed.txt")); !errors.Is(err, ErrOutsideWorkspace) {
		t.Fatalf("cross-root Rename err = %v, want ErrOutsideWorkspace", err)
	}

	// Cross-root copy.
	copied, err := ws.CopyContext(ctx, []string{fileA}, rootB)
	if err != nil || len(copied) != 1 {
		t.Fatalf("cross-root Copy = (%v, %v)", copied, err)
	}
	gotCopy, err := ws.ReadFile(ctx, copied[0], ReadFileOptions{})
	if err != nil || string(gotCopy.Data) != "hello A" {
		t.Fatalf("ReadFile copied = (%q, %v)", string(gotCopy.Data), err)
	}
	// Copying again appends " copy" suffix.
	copied2, err := ws.CopyContext(ctx, []string{fileA}, rootB)
	if err != nil || len(copied2) != 1 || filepath.Base(copied2[0]) != "a copy.txt" {
		t.Fatalf("second cross-root Copy = (%v, %v)", copied2, err)
	}

	// Cross-root move.
	moveSrc := filepath.Join(rootA, "move-me.txt")
	if _, err := ws.WriteFile(ctx, moveSrc, []byte("moved"), nil, WriteFileOptions{CreateOnly: true}); err != nil {
		t.Fatal(err)
	}
	moved, err := ws.Move([]string{moveSrc}, rootB)
	if err != nil || len(moved) != 1 {
		t.Fatalf("cross-root Move = (%v, %v)", moved, err)
	}
	if _, err := os.Stat(moveSrc); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected source removed after cross-root Move, err=%v", err)
	}
	gotMoved, err := ws.ReadFile(ctx, moved[0], ReadFileOptions{})
	if err != nil || string(gotMoved.Data) != "moved" {
		t.Fatalf("ReadFile moved = (%q, %v)", string(gotMoved.Data), err)
	}

	// SubWorkspace returns a borrowed view whose Close does not close the parent.
	subB, ok := ws.SubWorkspace(rootB)
	if !ok || subB.Root() != rootB || subB.IsMultiRoot() {
		t.Fatalf("SubWorkspace(rootB) = (%v, %v)", subB, ok)
	}
	if err := subB.Close(); err != nil {
		t.Fatalf("subB.Close: %v", err)
	}
	if _, err := ws.List(rootB); err != nil {
		t.Fatalf("parent ws.List(rootB) after subB.Close failed: %v", err)
	}
}

func TestDisambiguatedFolderLabels(t *testing.T) {
	base := t.TempDir()
	dir1 := filepath.Join(base, "team1", "web")
	dir2 := filepath.Join(base, "team2", "web")
	dir3 := filepath.Join(base, "api")
	for _, d := range []string{dir1, dir2, dir3} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ws, _, err := OpenMulti(MultiOptions{
		Folders: []FolderSpec{{Path: dir1}, {Path: dir2}, {Path: dir3}},
	}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	labels := ws.DisambiguatedFolderLabels()
	roots := ws.Roots()
	if labels[roots[0]] != "web (team1)" {
		t.Errorf("label[0] = %q, want %q", labels[roots[0]], "web (team1)")
	}
	if labels[roots[1]] != "web (team2)" {
		t.Errorf("label[1] = %q, want %q", labels[roots[1]], "web (team2)")
	}
	if labels[roots[2]] != "api" {
		t.Errorf("label[2] = %q, want %q", labels[roots[2]], "api")
	}
}

func TestMultiRootWatch(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "a")
	dirB := filepath.Join(base, "b")
	subA := filepath.Join(dirA, "sub")
	if err := os.MkdirAll(subA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	started := make(chan *fakeMultiWatcher, 8)
	fakeWatch := func(ctx context.Context, dir string, o WatchOptions) (Watcher, error) {
		w := &fakeMultiWatcher{dir: dir, ch: make(chan []WatchEvent, 4)}
		started <- w
		return w, nil
	}

	ws, _, err := OpenMulti(MultiOptions{
		Folders: []FolderSpec{{Path: dirA}, {Path: dirB}},
	}, Options{Watcher: fakeWatch})
	if err != nil {
		t.Fatal(err)
	}
	roots := ws.Roots()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gotChanges := make(chan []Change, 8)
	if err := ws.Watch(ctx, func(changes []Change) {
		gotChanges <- changes
	}); err != nil {
		t.Fatalf("Watch: %v", err)
	}
	ws.WatchDirs([]string{roots[0], filepath.Join(roots[0], "sub"), roots[1]})

	// Wait until both root watchers are actually started by their background goroutines.
	watchers := make(map[string]*fakeMultiWatcher, len(roots))
	deadline := time.After(5 * time.Second)
	for len(watchers) < len(roots) {
		select {
		case fw := <-started:
			watchers[fw.dir] = fw
		case <-deadline:
			t.Fatalf("timed out waiting for watchers; started = %v, want %v", watchers, roots)
		}
	}
	for _, r := range roots {
		if watchers[r] == nil {
			t.Fatalf("missing watcher for root %q; started = %v", r, watchers)
		}
	}

	// Emit one event on each root watcher and verify both aggregate through ws.Watch.
	wantA := filepath.Join(roots[0], "a.txt")
	wantB := filepath.Join(roots[1], "b.txt")
	watchers[roots[0]].ch <- []WatchEvent{{Op: Created, Path: "a.txt"}}
	watchers[roots[1]].ch <- []WatchEvent{{Op: Modified, Path: "b.txt"}}

	seen := make(map[string]ChangeOp, 2)
	eventDeadline := time.After(5 * time.Second)
	for len(seen) < 2 {
		select {
		case batch := <-gotChanges:
			for _, ch := range batch {
				if ch.Path == wantA || ch.Path == wantB {
					seen[ch.Path] = ch.Op
				}
			}
		case <-eventDeadline:
			t.Fatalf("timed out waiting for multi-root watch changes; seen = %v", seen)
		}
	}
	if seen[wantA] != Created || seen[wantB] != Modified {
		t.Fatalf("unexpected change ops: %v", seen)
	}

	cancel()
	if err := ws.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

type fakeMultiWatcher struct {
	dir string
	ch  chan []WatchEvent
}

func (f *fakeMultiWatcher) Next(ctx context.Context) ([]WatchEvent, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case evs := <-f.ch:
		return evs, nil
	}
}

func (f *fakeMultiWatcher) Close() error { return nil }

func TestOpenMultiAllMissingFails(t *testing.T) {
	base := t.TempDir()
	_, skipped, err := OpenMulti(MultiOptions{
		Folders: []FolderSpec{{Path: filepath.Join(base, "missing")}},
	}, Options{})
	if err == nil || len(skipped) != 1 {
		t.Fatalf("expected error and 1 skipped entry, got err=%v skipped=%+v", err, skipped)
	}
	if strings.TrimSpace(err.Error()) == "" {
		t.Fatal("expected descriptive error")
	}
}

func TestMultiImportContext(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "alpha")
	dirB := filepath.Join(base, "beta")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{dirA, dirB, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "note.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, _, err := OpenMulti(MultiOptions{Folders: []FolderSpec{{Path: dirA}, {Path: dirB}}}, Options{})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	defer ws.Close()
	rootB := ws.Folders()[1].Root
	got, err := ws.ImportContext(t.Context(), []string{filepath.Join(outside, "note.txt")}, rootB)
	if err != nil {
		t.Fatalf("ImportContext: %v", err)
	}
	if want := []string{filepath.Join(rootB, "note.txt")}; !slices.Equal(got, want) {
		t.Fatalf("ImportContext paths = %v, want %v", got, want)
	}
	if data, err := os.ReadFile(got[0]); err != nil || string(data) != "hello" {
		t.Fatalf("imported file = %q, %v", data, err)
	}
}
