package session

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestMultiRootSessionAndDraftsPersistence(t *testing.T) {
	stateDir := t.TempDir()
	base := t.TempDir()
	dirA := filepath.Join(base, "proj-a")
	dirB := filepath.Join(base, "proj-b")
	if err := os.MkdirAll(filepath.Join(dirA, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dirB, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(dirA, "a.go")
	fileB := filepath.Join(dirB, "b.go")
	if err := os.WriteFile(fileA, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, _, err := workspace.OpenMulti(workspace.MultiOptions{
		Folders: []workspace.FolderSpec{{Path: dirA}, {Path: dirB}},
	}, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	roots := ws.Roots()
	saved := State{
		Version: stateVersion,
		Root:    ws.ID(),
		Tabs: []Tab{
			{Path: filepath.Join(roots[0], "a.go"), Pinned: true},
			{Path: filepath.Join(roots[1], "b.go"), Pinned: true},
			{Path: filepath.Join(roots[1], "gone.go"), Pinned: true},
		},
		Active:        [2]int{1, -1},
		ExpandedPaths: []string{roots[0], filepath.Join(roots[0], "sub"), roots[0], roots[1]},
	}
	if err := Save(stateDir, saved); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := LoadWorkspace(stateDir, ws)
	if err != nil {
		t.Fatalf("LoadWorkspace: %v", err)
	}
	if len(loaded.Tabs) != 2 || loaded.Active[0] != 1 {
		t.Fatalf("loaded tabs=%+v active=%v, want 2 surviving tabs with active=1", loaded.Tabs, loaded.Active)
	}
	if len(loaded.ExpandedPaths) != 3 {
		t.Fatalf("ExpandedPaths = %v, want 3 deduplicated entries", loaded.ExpandedPaths)
	}

	// Draft ownership works for untitled multi-root workspaces too.
	owner, err := ClaimWorkspaceDrafts(stateDir, ws)
	if err != nil {
		t.Fatalf("ClaimWorkspaceDrafts: %v", err)
	}
	snap := DraftSnapshot{
		Sequence: 1,
		Drafts: []Draft{{
			Path:     filepath.Join(roots[1], "b.go"),
			Text:     "package b // edited\n",
			Encoding: document.UTF8,
			EOL:      document.LF,
		}},
	}
	if err := owner.Save(snap); err != nil {
		t.Fatalf("owner.Save: %v", err)
	}
	if err := owner.Close(); err != nil {
		t.Fatalf("owner.Close: %v", err)
	}
	gotSnap, err := LoadWorkspaceDrafts(stateDir, ws)
	if err != nil || len(gotSnap.Drafts) != 1 || gotSnap.Drafts[0].Text != "package b // edited\n" {
		t.Fatalf("LoadWorkspaceDrafts = (%+v, %v)", gotSnap, err)
	}
}

func TestMultiRootRecentAndOpenWindows(t *testing.T) {
	stateDir := t.TempDir()
	base := t.TempDir()
	dirA := filepath.Join(base, "a")
	dirB := filepath.Join(base, "b")
	dirC := filepath.Join(base, "c")
	for _, d := range []string{dirA, dirB, dirC} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wsFile := filepath.Join(base, "team.code-workspace")
	if err := workspace.WriteWorkspaceFile(wsFile, []workspace.FolderSpec{{Path: dirA}, {Path: dirB}}, nil); err != nil {
		t.Fatal(err)
	}

	untitledID := workspace.UntitledID([]string{dirA, dirB})
	if err := AddRecentWorkspace(stateDir, untitledID, []string{dirA, dirB}); err != nil {
		t.Fatalf("AddRecentWorkspace untitled: %v", err)
	}
	if err := AddRecentWorkspace(stateDir, wsFile, nil); err != nil {
		t.Fatalf("AddRecentWorkspace file: %v", err)
	}
	entries := Recent(stateDir)
	if len(entries) != 2 {
		t.Fatalf("Recent len = %d, want 2", len(entries))
	}
	if entries[0].Path != wsFile || entries[0].Missing || len(entries[0].Folders()) != 0 {
		t.Errorf("entries[0] = %+v, folders=%v", entries[0], entries[0].Folders())
	}
	if entries[1].Path != untitledID || entries[1].Missing || !slices.Equal(entries[1].Folders(), []string{dirA, dirB}) {
		t.Errorf("entries[1] = %+v, folders=%v", entries[1], entries[1].Folders())
	}

	// Replacing old untitled workspace with expanded untitled workspace drops old one.
	nextID := workspace.UntitledID([]string{dirA, dirB, dirC})
	if err := ReplaceRecentWorkspace(stateDir, untitledID, nextID, []string{dirA, dirB, dirC}); err != nil {
		t.Fatalf("ReplaceRecentWorkspace: %v", err)
	}
	entries = Recent(stateDir)
	if len(entries) != 2 || entries[0].Path != nextID {
		t.Fatalf("after ReplaceRecentWorkspace entries = %+v", entries)
	}

	// OpenWindowEntries preserves single folder, .code-workspace, and untitled multi-root.
	wantWindows := []OpenWindow{
		{Path: dirC},
		{Path: wsFile},
		{Path: untitledID, Folders: []string{dirA, dirB}},
	}
	if err := SaveOpenWindowEntries(stateDir, wantWindows); err != nil {
		t.Fatalf("SaveOpenWindowEntries: %v", err)
	}
	gotWindows := OpenWindowEntries(stateDir)
	if len(gotWindows) != 3 {
		t.Fatalf("OpenWindowEntries = %+v, want 3", gotWindows)
	}
	if gotWindows[0].Path != dirC || gotWindows[1].Path != wsFile || !slices.Equal(gotWindows[2].Folders, []string{dirA, dirB}) {
		t.Fatalf("OpenWindowEntries mismatch: %+v", gotWindows)
	}

	// Removing one folder of a 2-folder untitled window downgrades it cleanly to single-root.
	if err := os.RemoveAll(dirB); err != nil {
		t.Fatal(err)
	}
	gotAfterRemove := OpenWindowEntries(stateDir)
	if len(gotAfterRemove) != 3 || gotAfterRemove[2].Path != dirA || len(gotAfterRemove[2].Folders) != 0 {
		t.Fatalf("expected downgrade to single folder dirA, got %+v", gotAfterRemove)
	}
}
