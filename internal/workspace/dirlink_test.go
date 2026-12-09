package workspace_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

// A directory link is a symlink, or a junction on Windows.
func TestWorkspaceDirectoryLink(t *testing.T) {
	trasher := &recordingTrasher{}
	w := fileWorkspace(t, workspace.Options{Trasher: trasher})
	workspaceRequire(t, w.CreateDir("target/sub"))
	writeWorkspaceFile(t, w.Root(), "target/sub/file.txt", "inside")
	outside := t.TempDir()
	writeWorkspaceFile(t, outside, "file.txt", "outside")
	workspaceDirLink(t, filepath.Join(w.Root(), "target"), filepath.Join(w.Root(), "link"))
	workspaceDirLink(t, outside, filepath.Join(w.Root(), "outside"))

	entries, err := w.List(".")
	workspaceRequire(t, err)
	got := map[string]workspace.Entry{}
	for _, entry := range entries {
		got[entry.Name] = entry
	}
	if e := got["link"]; !e.IsDir || !e.IsSymlink || e.Outside {
		t.Errorf("in-root directory link = %#v", e)
	}
	if e := got["outside"]; e.IsDir || !e.IsSymlink || !e.Outside {
		t.Errorf("out-of-root directory link = %#v", e)
	}

	children, err := w.List("link")
	workspaceRequire(t, err)
	if len(children) != 1 || children[0].Name != "sub" || !children[0].IsDir ||
		children[0].Path != filepath.Join(w.Root(), "link", "sub") {
		t.Fatalf("List(link) = %#v", children)
	}
	read, err := w.ReadFile(t.Context(), filepath.Join(w.Root(), "link", "sub", "file.txt"), workspace.ReadFileOptions{})
	workspaceRequire(t, err)
	if string(read.Data) != "inside" || read.Target != filepath.Join("target", "sub", "file.txt") {
		t.Fatalf("ReadFile through link = %q, target %q", read.Data, read.Target)
	}
	_, err = w.ReadFile(t.Context(), filepath.Join(w.Root(), "outside", "file.txt"), workspace.ReadFileOptions{})
	workspaceExpect(t, err, workspace.ErrOutsideWorkspace)

	workspaceRequire(t, w.Rename("link", "renamed"))
	info, err := os.Lstat(filepath.Join(w.Root(), "renamed"))
	workspaceRequire(t, err)
	if info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("renamed link mode = %v", info.Mode())
	}
	workspaceRequire(t, w.Trash([]string{"renamed"}))
	if want := []string{filepath.Join(w.Root(), "renamed")}; !slices.Equal(trasher.paths, want) {
		t.Fatalf("trashed %v, want the link %v", trasher.paths, want)
	}
	if _, err := os.Lstat(filepath.Join(w.Root(), "renamed")); !os.IsNotExist(err) {
		t.Fatalf("link after trash: %v", err)
	}
	// Like other paths that resolve outside, the link is left alone.
	workspaceExpect(t, w.Trash([]string{"outside"}), workspace.ErrOutsideWorkspace)
	workspaceFileContents(t, filepath.Join(w.Root(), "target", "sub", "file.txt"), "inside")
	workspaceFileContents(t, filepath.Join(outside, "file.txt"), "outside")
}

// An absolute link target may spell the workspace root with another case,
// as a junction target with a lowercase drive letter does.
func TestWorkspaceDirectoryLinkRootCase(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	insensitive, err := fsutil.CaseInsensitiveFS(w.Root())
	workspaceRequire(t, err)
	if !insensitive {
		t.Skip("case-sensitive filesystem")
	}
	workspaceRequire(t, w.CreateDir("target/sub"))
	root := strings.ToLower(w.Root())
	if root == w.Root() {
		root = strings.ToUpper(root)
	}
	workspaceDirLink(t, filepath.Join(root, "target"), filepath.Join(w.Root(), "link"))

	entries, err := w.List(".")
	workspaceRequire(t, err)
	i := slices.IndexFunc(entries, func(e workspace.Entry) bool { return e.Name == "link" })
	if i < 0 || !entries[i].IsDir || entries[i].Outside {
		t.Fatalf("List(.) = %#v", entries)
	}
	children, err := w.List("link")
	workspaceRequire(t, err)
	if len(children) != 1 || children[0].Name != "sub" {
		t.Fatalf("List(link) = %#v", children)
	}
}
