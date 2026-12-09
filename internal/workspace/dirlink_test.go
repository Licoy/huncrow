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
	workspaceDirLink(t, filepath.Join(w.Root(), "target"), filepath.Join(w.Root(), "link"))

	entries, err := w.List(".")
	workspaceRequire(t, err)
	i := slices.IndexFunc(entries, func(e workspace.Entry) bool { return e.Name == "link" })
	if i < 0 || !entries[i].IsDir || !entries[i].IsSymlink || entries[i].Outside {
		t.Fatalf("in-root directory link = %#v", entries)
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
	workspaceFileContents(t, filepath.Join(w.Root(), "target", "sub", "file.txt"), "inside")
}

// A directory link to a directory outside the workspace opens that directory
// in its own root. Entries in it can be edited, and the link itself is
// renamed and trashed like any other entry.
func TestWorkspaceExternalDirectoryLink(t *testing.T) {
	trasher := &recordingTrasher{}
	w := fileWorkspace(t, workspace.Options{Trasher: trasher})
	outside := t.TempDir()
	workspaceRequire(t, os.Mkdir(filepath.Join(outside, "module"), 0o700))
	writeWorkspaceFile(t, outside, "module/file.txt", "outside")
	writeWorkspaceFile(t, outside, "secret", "secret")
	workspaceDirLink(t, filepath.Join(outside, "module"), filepath.Join(w.Root(), "module"))
	ext, err := filepath.EvalSymlinks(filepath.Join(outside, "module"))
	workspaceRequire(t, err)

	entries, err := w.List(".")
	workspaceRequire(t, err)
	got := map[string]workspace.Entry{}
	for _, entry := range entries {
		got[entry.Name] = entry
	}
	if e := got["module"]; !e.IsDir || !e.IsSymlink || e.Outside {
		t.Errorf("external directory link = %#v", e)
	}
	children, err := w.List("module")
	workspaceRequire(t, err)
	if len(children) != 1 || children[0].Name != "file.txt" ||
		children[0].Path != filepath.Join(w.Root(), "module", "file.txt") {
		t.Fatalf("List(module) = %#v", children)
	}

	file := filepath.Join(w.Root(), "module", "file.txt")
	read, err := w.ReadFile(t.Context(), file, workspace.ReadFileOptions{})
	workspaceRequire(t, err)
	if string(read.Data) != "outside" || read.Target != filepath.Join("module", "file.txt") {
		t.Fatalf("ReadFile = %q, target %q", read.Data, read.Target)
	}
	stamp := workspace.FileStamp{Size: read.Size, ModTime: read.ModTime, Sum: read.Sum, Target: read.Target}
	_, err = w.WriteFile(t.Context(), file, []byte("edited"), &stamp, workspace.WriteFileOptions{})
	workspaceRequire(t, err)
	workspaceFileContents(t, filepath.Join(ext, "file.txt"), "edited")
	stat, err := w.StatFile(t.Context(), file)
	workspaceRequire(t, err)
	if stat.Path != file || stat.Target != read.Target || stat.Size != int64(len("edited")) {
		t.Fatalf("StatFile = %#v", stat)
	}

	workspaceRequire(t, w.CreateDir("module/pkg"))
	workspaceRequire(t, w.CreateFile("module/pkg/new.txt"))
	workspaceRequire(t, w.Rename("module/pkg/new.txt", "module/pkg/renamed.txt"))
	workspaceFileContents(t, filepath.Join(ext, "pkg", "renamed.txt"), "")
	moved, err := w.Move([]string{"module/pkg/renamed.txt"}, ".")
	workspaceRequire(t, err)
	if want := []string{filepath.Join(w.Root(), "renamed.txt")}; !slices.Equal(moved, want) {
		t.Fatalf("Move out = %v, want %v", moved, want)
	}
	moved, err = w.Move([]string{"renamed.txt"}, "module")
	workspaceRequire(t, err)
	if want := []string{filepath.Join(w.Root(), "module", "renamed.txt")}; !slices.Equal(moved, want) {
		t.Fatalf("Move in = %v, want %v", moved, want)
	}
	workspaceFileContents(t, filepath.Join(ext, "renamed.txt"), "")
	_, err = w.Move([]string{"module/pkg"}, "module/pkg")
	workspaceExpect(t, err, workspace.ErrIntoSelf)
	workspaceRequire(t, w.Trash([]string{"module/pkg"}))
	if want := []string{filepath.Join(ext, "pkg")}; !slices.Equal(trasher.paths, want) {
		t.Fatalf("trashed %v, want %v", trasher.paths, want)
	}

	sep := string(filepath.Separator)
	for _, path := range []string{"module" + sep + ".." + sep + "secret", "module" + sep + ".."} {
		_, err := w.ReadFile(t.Context(), path, workspace.ReadFileOptions{})
		workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
	}
	workspaceExpect(t, w.CreateFile("module/../escape"), workspace.ErrOutsideWorkspace)
	workspaceExpect(t, w.Trash([]string{"module/."}), workspace.ErrOutsideWorkspace)

	trasher.paths = nil
	workspaceRequire(t, w.Rename("module", "linked"))
	workspaceRequire(t, w.Trash([]string{"linked"}))
	if want := []string{filepath.Join(w.Root(), "linked")}; !slices.Equal(trasher.paths, want) {
		t.Fatalf("trashed %v, want the link %v", trasher.paths, want)
	}
	workspaceFileContents(t, filepath.Join(ext, "file.txt"), "edited")
	workspaceFileContents(t, filepath.Join(outside, "secret"), "secret")
}

// Links to files outside the workspace, and links that do not resolve, are
// still refused; only the links themselves can be removed.
func TestWorkspaceExternalLinksRefused(t *testing.T) {
	trasher := &recordingTrasher{}
	w := fileWorkspace(t, workspace.Options{Trasher: trasher})
	outside := t.TempDir()
	writeWorkspaceFile(t, outside, "secret", "secret")
	workspaceSymlink(t, filepath.Join(outside, "secret"), filepath.Join(w.Root(), "file-link"))
	workspaceSymlink(t, filepath.Join(outside, "missing"), filepath.Join(w.Root(), "dangling"))

	entries, err := w.List(".")
	workspaceRequire(t, err)
	for _, e := range entries {
		if e.IsDir || !e.IsSymlink || !e.Outside {
			t.Errorf("external link = %#v", e)
		}
	}
	for _, name := range []string{"file-link", "dangling", "dangling/child"} {
		_, err := w.ReadFile(t.Context(), name, workspace.ReadFileOptions{})
		workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
	}
	_, err = w.WriteFile(t.Context(), "file-link", []byte("x"), nil, workspace.WriteFileOptions{Force: true})
	workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
	workspaceRequire(t, w.Trash([]string{"file-link"}))
	if want := []string{filepath.Join(w.Root(), "file-link")}; !slices.Equal(trasher.paths, want) {
		t.Fatalf("trashed %v, want the link %v", trasher.paths, want)
	}
	workspaceFileContents(t, filepath.Join(outside, "secret"), "secret")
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
