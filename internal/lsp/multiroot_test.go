package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestInitializeParamsMultiRootWorkspaceFolders(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "frontend")
	dirB := filepath.Join(base, "backend")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	rt := serverRuntime{}
	folders := []WorkspaceFolder{
		{Path: dirA, Name: "frontend"},
		{Path: dirB, Name: "API"},
	}
	params, err := initializeParamsForRuntimeWithFolders(rt, dirA, folders, nil)
	if err != nil {
		t.Fatalf("initializeParamsForRuntimeWithFolders: %v", err)
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		RootURI          string `json:"rootUri"`
		WorkspaceFolders []struct {
			URI  string `json:"uri"`
			Name string `json:"name"`
		} `json:"workspaceFolders"`
		Capabilities struct {
			Workspace struct {
				WorkspaceFolders bool `json:"workspaceFolders"`
			} `json:"workspace"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.Capabilities.Workspace.WorkspaceFolders {
		t.Fatal("expected capabilities.workspace.workspaceFolders = true")
	}
	if len(decoded.WorkspaceFolders) != 2 {
		t.Fatalf("len(workspaceFolders) = %d, want 2", len(decoded.WorkspaceFolders))
	}
	if decoded.WorkspaceFolders[0].Name != "frontend" || decoded.WorkspaceFolders[1].Name != "API" {
		t.Fatalf("workspaceFolders = %+v", decoded.WorkspaceFolders)
	}
	if decoded.WorkspaceFolders[1].URI != rt.FileURI(dirB) {
		t.Errorf("folder 1 uri = %q, want %q", decoded.WorkspaceFolders[1].URI, rt.FileURI(dirB))
	}
}

func TestManagerFolderRootFor(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "a")
	dirB := filepath.Join(base, "b")
	dirNested := filepath.Join(dirA, "nested")
	for _, d := range []string{dirA, dirB, dirNested} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	mgr := NewManager(dirA, nil, []ServerSpec{})
	defer mgr.Shutdown(t.Context())
	mgr.SetWorkspaceFolders([]WorkspaceFolder{
		{Path: dirA, Name: "a"},
		{Path: dirNested, Name: "nested"},
		{Path: dirB, Name: "b"},
	})

	resolvedB, _ := resolveManagerRoot(dirB, mgr.currentRuntime())
	resolvedNested, _ := resolveManagerRoot(dirNested, mgr.currentRuntime())
	resolvedA, _ := resolveManagerRoot(dirA, mgr.currentRuntime())

	if got := mgr.folderRootFor(filepath.Join(resolvedB, "main.go")); got != resolvedB {
		t.Errorf("folderRootFor(b/main.go) = %q, want %q", got, resolvedB)
	}
	if got := mgr.folderRootFor(filepath.Join(resolvedNested, "sub.go")); got != resolvedNested {
		t.Errorf("folderRootFor(nested/sub.go) = %q, want %q", got, resolvedNested)
	}
	if got := mgr.folderRootFor(filepath.Join(base, "outside.go")); got != resolvedA {
		t.Errorf("folderRootFor(outside.go) = %q, want fallback %q", got, resolvedA)
	}
}
