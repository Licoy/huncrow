package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/gitx"
)

func TestWorkspaceTrustPersistsAndRevokes(t *testing.T) {
	state, root := t.TempDir(), filepath.Join(t.TempDir(), "workspace")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Save(state, State{Root: root}); err != nil {
		t.Fatal(err)
	}
	id, trusted, err := LoadWorkspaceTrust(state, root)
	if err != nil || trusted {
		t.Fatalf("legacy workspace state: trusted=%v, err=%v", trusted, err)
	}
	if err := SaveWorkspaceTrust(state, id); err != nil {
		t.Fatal(err)
	}
	if current, trusted, err := LoadWorkspaceTrust(state, root); err != nil || !trusted || current != id {
		t.Fatalf("reopened workspace: %v, trusted=%v, err=%v", current, trusted, err)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Trusting a folder includes the Git metadata inside it, now or later.
	if current, trusted, err := LoadWorkspaceTrust(state, root); err != nil || !trusted || current.GitDir.Path == "" {
		t.Fatalf("new Git metadata: %+v, trusted=%v, err=%v", current, trusted, err)
	}
	if err := os.Remove(filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := RevokeWorkspaceTrust(state, id.Workspace.Path); err != nil {
		t.Fatal(err)
	}
	if _, trusted, err := LoadWorkspaceTrust(state, root); err != nil || trusted {
		t.Fatalf("revoked workspace: trusted=%v, err=%v", trusted, err)
	}
	if id == (gitx.WorkspaceIdentity{}) {
		t.Fatal("workspace identity was empty")
	}
}
