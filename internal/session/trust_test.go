package session

import (
	"os"
	"path/filepath"
	"slices"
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

func TestListWorkspaceTrust(t *testing.T) {
	state, parent := t.TempDir(), t.TempDir()
	if roots, err := ListWorkspaceTrust(state); err != nil || len(roots) != 0 {
		t.Fatalf("no records: %v, %v", roots, err)
	}
	var want []string
	for _, name := range []string{"b", "a"} {
		root := filepath.Join(parent, name)
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
		id, _, err := LoadWorkspaceTrust(state, root)
		if err != nil {
			t.Fatal(err)
		}
		if err := SaveWorkspaceTrust(state, id); err != nil {
			t.Fatal(err)
		}
		want = append(want, id.Workspace.Path)
	}
	const uri = "ssh://dev-box/srv/repo"
	remote := gitx.WorkspaceIdentity{Workspace: gitx.DirectoryIdentity{Path: "/srv/repo", File: [2]uint64{1, 2}}}
	if err := SaveRemoteWorkspaceTrust(state, uri, remote); err != nil {
		t.Fatal(err)
	}
	want = append(want, uri)
	slices.Sort(want)

	// Neither damaged records nor copies under another name are listed.
	data, err := os.ReadFile(mustTrustPath(t, state, uri))
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{"copy.json": data, "damaged.json": []byte("{")} {
		if err := os.WriteFile(filepath.Join(state, "trust", name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if roots, err := ListWorkspaceTrust(state); err != nil || !slices.Equal(roots, want) {
		t.Fatalf("roots = %v, %v, want %v", roots, err, want)
	}

	// Each root listed can be revoked, even once its folder is gone.
	if err := os.RemoveAll(parent); err != nil {
		t.Fatal(err)
	}
	for _, root := range want {
		if err := RevokeWorkspaceTrust(state, root); err != nil {
			t.Fatal(err)
		}
	}
	if roots, err := ListWorkspaceTrust(state); err != nil || len(roots) != 0 {
		t.Fatalf("after revoking: %v, %v", roots, err)
	}
}

func mustTrustPath(t *testing.T, dir, root string) string {
	t.Helper()
	path, err := trustPath(dir, root)
	if err != nil {
		t.Fatal(err)
	}
	return path
}
