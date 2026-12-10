package workspace_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestWorkspaceRename(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	writeWorkspaceFile(t, w.Root(), "MixedCase.txt", "keep")
	writeWorkspaceFile(t, w.Root(), "other.txt", "other")

	workspaceExpect(t, w.Rename("MixedCase.txt", "MixedCase.txt"), workspace.ErrExists)
	workspaceExpect(t, w.Rename("MixedCase.txt", "other.txt"), workspace.ErrExists)
	workspaceExpect(t, w.Rename("missing", "missing"), fs.ErrNotExist)
	workspaceRequire(t, w.Rename("MixedCase.txt", "MIXEDCASE.txt"))

	entries, err := w.List(".")
	workspaceRequire(t, err)
	if len(entries) != 2 || entries[0].Name != "MIXEDCASE.txt" {
		t.Errorf("rename result and temporary entries = %v", entries)
	}
	workspaceFileContents(t, filepath.Join(w.Root(), "MIXEDCASE.txt"), "keep")
	workspaceFileContents(t, filepath.Join(w.Root(), "other.txt"), "other")

	workspaceRequire(t, os.Link(filepath.Join(w.Root(), "other.txt"), filepath.Join(w.Root(), "hardlink.txt")))
	workspaceExpect(t, w.Rename("other.txt", "hardlink.txt"), workspace.ErrExists)
	insensitive, err := fsutil.CaseInsensitiveFS(w.Root())
	workspaceRequire(t, err)
	if !insensitive {
		workspaceRequire(t, os.Link(filepath.Join(w.Root(), "other.txt"), filepath.Join(w.Root(), "OTHER.txt")))
		workspaceExpect(t, w.Rename("other.txt", "OTHER.txt"), workspace.ErrExists)
		workspaceFileContents(t, filepath.Join(w.Root(), "other.txt"), "other")
	}
}

func TestWorkspaceMoveBatch(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	workspaceRequire(t, w.CreateDir("target"))
	for _, path := range []string{"first", "second", "existing", "target/existing"} {
		writeWorkspaceFile(t, w.Root(), path, path)
	}
	got, err := w.Move([]string{"first", "missing", "existing", "../out", "second"}, "target")
	wants := []string{filepath.Join(w.Root(), "target", "first"), filepath.Join(w.Root(), "target", "second")}
	if !slices.Equal(got, wants) {
		t.Errorf("Move paths = %v, want %v", got, wants)
	}
	workspaceExpect(t, err, workspace.ErrExists)
	workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
	workspaceExpect(t, err, fs.ErrNotExist)
	checkErrorPaths(t, err, "missing", "existing", "../out")
	workspaceFileContents(t, filepath.Join(w.Root(), "existing"), "existing")
	workspaceFileContents(t, filepath.Join(w.Root(), "target", "existing"), "target/existing")
	for _, path := range []string{"first", "second"} {
		_, err := os.Stat(filepath.Join(w.Root(), path))
		workspaceExpect(t, err, fs.ErrNotExist)
	}

	got, err = w.Move([]string{"target/first", "target/missing"}, "target")
	workspaceExpect(t, err, fs.ErrNotExist)
	if !slices.Equal(got, wants[:1]) {
		t.Errorf("Move within same parent = %v, want %v", got, wants[:1])
	}
}

func TestWorkspaceMoveAndCopyIntoSelf(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	workspaceRequire(t, w.CreateDir("tree/branch"))
	workspaceRequire(t, w.CreateFile("tree/keep"))
	for _, dir := range []string{"tree", "tree/branch"} {
		_, err := w.Move([]string{"tree"}, dir)
		workspaceExpect(t, err, workspace.ErrIntoSelf)
		_, err = w.Copy([]string{"tree"}, dir)
		workspaceExpect(t, err, workspace.ErrIntoSelf)
	}
	workspaceExpect(t, w.Rename("tree", "tree/branch/new"), workspace.ErrIntoSelf)
	workspaceSymlink(t, filepath.Join(w.Root(), "tree", "branch"), filepath.Join(w.Root(), "alias"))
	_, err := w.Move([]string{"tree"}, "alias")
	workspaceExpect(t, err, workspace.ErrIntoSelf)
	_, err = w.Copy([]string{"tree"}, "alias")
	workspaceExpect(t, err, workspace.ErrIntoSelf)
	workspaceFileContents(t, filepath.Join(w.Root(), "tree", "keep"), "")
}

func TestWorkspaceCopyNamesAndBatch(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	for _, name := range []string{"a.txt", "a copy.txt", ".env", "archive.tar.gz", "bz.tar.bz2", "xz.tar.xz", "types.d.ts", "multi.a.b"} {
		writeWorkspaceFile(t, w.Root(), name, name)
	}
	workspaceRequire(t, w.CreateDir("folder.ext/nested"))
	workspaceRequire(t, w.CreateFile("folder.ext/nested/child"))
	srcs := []string{"a.txt", "missing", ".env", "archive.tar.gz", "bz.tar.bz2", "xz.tar.xz", "types.d.ts", "multi.a.b", "folder.ext"}
	paths, err := w.Copy(srcs, ".")
	workspaceExpect(t, err, fs.ErrNotExist)
	checkErrorPaths(t, err, "missing")
	wantNames := []string{"a copy 2.txt", ".env copy", "archive copy.tar.gz", "bz copy.tar.bz2", "xz copy.tar.xz", "types copy.d.ts", "multi.a copy.b", "folder.ext copy"}
	var gotNames []string
	for _, path := range paths {
		gotNames = append(gotNames, filepath.Base(path))
	}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("Copy paths = %v, want %v", gotNames, wantNames)
	}
	workspaceFileContents(t, paths[0], "a.txt")
	workspaceFileContents(t, filepath.Join(paths[7], "nested", "child"), "")
}

func TestWorkspaceCopyAndRenameLinks(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	workspaceRequire(t, w.CreateDir("tree/payload"))
	writeWorkspaceFile(t, w.Root(), "tree/payload/file", "content")
	tree := filepath.Join(w.Root(), "tree")
	workspaceSymlink(t, "payload", filepath.Join(tree, "0-dir-link"))
	workspaceSymlink(t, filepath.Join("payload", "file"), filepath.Join(tree, "1-file-link"))
	workspaceSymlink(t, "missing", filepath.Join(tree, "dangling"))
	workspaceSymlink(t, "dangling", filepath.Join(tree, "chained-dangling"))
	outside := filepath.Join(t.TempDir(), "missing")
	workspaceSymlink(t, outside, filepath.Join(tree, "outer-dangling"))
	workspaceExpect(t, w.CreateFile("tree/dangling"), workspace.ErrExists)
	workspaceExpect(t, w.CreateDir("tree/chained-dangling"), workspace.ErrExists)
	workspaceExpect(t, w.CreateFile("tree/outer-dangling"), workspace.ErrExists)
	workspaceRequire(t, w.Rename("tree/dangling", "tree/dangling-renamed"))

	paths, err := w.Copy([]string{"tree"}, ".")
	workspaceRequire(t, err)
	if len(paths) != 1 {
		t.Fatalf("Copy paths = %v", paths)
	}
	for _, name := range []string{"0-dir-link", "1-file-link", "dangling-renamed", "chained-dangling", "outer-dangling"} {
		original, err := os.Readlink(filepath.Join(tree, name))
		workspaceRequire(t, err)
		got, err := os.Readlink(filepath.Join(paths[0], name))
		if err != nil || got != original {
			t.Errorf("copied link %q = %q, %v, want %q", name, got, err, original)
		}
	}
	workspaceFileContents(t, filepath.Join(paths[0], "0-dir-link", "file"), "content")
	_, err = os.Stat(outside)
	workspaceExpect(t, err, fs.ErrNotExist)
}

type recordingTrasher struct {
	paths []string
	err   error
}

func (r *recordingTrasher) Trash(path string) error {
	r.paths = append(r.paths, path)
	if filepath.Base(path) == "fail" {
		return r.err
	}
	return os.RemoveAll(path)
}

func TestWorkspaceTrashBatch(t *testing.T) {
	failure := errors.New("platform trash failed")
	trasher := &recordingTrasher{err: failure}
	w := fileWorkspace(t, workspace.Options{Trasher: trasher})
	for _, path := range []string{"before", "fail", "after"} {
		workspaceRequire(t, w.CreateFile(path))
	}
	err := w.Trash([]string{"before", "fail", "../out", "missing", "after"})
	workspaceExpect(t, err, failure)
	workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
	workspaceExpect(t, err, fs.ErrNotExist)
	checkErrorPaths(t, err, "fail", "../out", "missing")
	want := []string{filepath.Join(w.Root(), "before"), filepath.Join(w.Root(), "fail"), filepath.Join(w.Root(), "after")}
	if !slices.Equal(trasher.paths, want) {
		t.Errorf("Trasher paths = %v, want %v", trasher.paths, want)
	}
	entries, err := w.List(".")
	workspaceRequire(t, err)
	if len(entries) != 1 || entries[0].Name != "fail" {
		t.Errorf("entries after trash = %v, want only fail", entries)
	}

	noTrash, err := workspace.Open(w.Root(), workspace.Options{})
	workspaceRequire(t, err)
	err = noTrash.Trash([]string{"fail"})
	if err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Errorf("unavailable trash error = %v", err)
	}
	workspaceFileContents(t, filepath.Join(w.Root(), "fail"), "")
}

func TestWorkspaceConcurrentDestination(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	other, err := workspace.Open(w.Root(), workspace.Options{})
	workspaceRequire(t, err)
	workspaceRequire(t, w.CreateDir("target"))
	workspaceRequire(t, w.CreateDir("from"))
	writeWorkspaceFile(t, w.Root(), "from/item", "move source")
	writeWorkspaceFile(t, w.Root(), "renamed", "rename source")

	type result struct {
		source string
		data   string
		err    error
	}
	start := make(chan struct{})
	done := make(chan result, 2)
	go func() {
		<-start
		_, err := w.Move([]string{"from/item"}, "target")
		done <- result{"from/item", "move source", err}
	}()
	go func() {
		<-start
		err := other.Rename("renamed", "target/item")
		done <- result{"renamed", "rename source", err}
	}()
	close(start)
	successes := 0
	for range 2 {
		r := <-done
		if r.err == nil {
			successes++
			workspaceFileContents(t, filepath.Join(w.Root(), "target/item"), r.data)
		} else {
			workspaceExpect(t, r.err, workspace.ErrExists)
			workspaceFileContents(t, filepath.Join(w.Root(), r.source), r.data)
		}
	}
	if successes != 1 {
		t.Fatalf("successful transfers = %d, want 1", successes)
	}
}

func TestWorkspaceRenameKeepsExistingDirectory(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	for _, dir := range []string{"source", "target"} {
		workspaceRequire(t, w.CreateDir(dir))
	}
	workspaceExpect(t, w.Rename("source", "target"), workspace.ErrExists)
	for _, dir := range []string{"source", "target"} {
		_, err := os.Stat(filepath.Join(w.Root(), dir))
		workspaceRequire(t, err)
	}
}

func TestWorkspaceCopyContext(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	workspaceRequire(t, w.CreateDir("dst"))
	writeWorkspaceFile(t, w.Root(), "note.txt", "hello")

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := w.CopyContext(canceled, []string{"note.txt"}, "dst"); !errors.Is(err, context.Canceled) || len(got) != 0 {
		t.Fatalf("CopyContext(canceled) = (%v, %v), want ([], context.Canceled)", got, err)
	}
	if _, err := os.Stat(filepath.Join(w.Root(), "dst", "note.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("canceled CopyContext created destination file: %v", err)
	}

	got, err := w.CopyContext(t.Context(), []string{"note.txt"}, "dst")
	workspaceRequire(t, err)
	if !slices.Equal(got, []string{filepath.Join(w.Root(), "dst", "note.txt")}) {
		t.Fatalf("CopyContext paths = %v", got)
	}
	workspaceFileContents(t, got[0], "hello")
}

func TestWorkspaceImportContext(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	workspaceRequire(t, w.CreateDir("dst"))
	writeWorkspaceFile(t, filepath.Join(w.Root(), "dst"), "note.txt", "inside")
	writeWorkspaceFile(t, w.Root(), "local.txt", "local")

	outside := t.TempDir()
	writeWorkspaceFile(t, outside, "note.txt", "outside")
	workspaceRequire(t, os.MkdirAll(filepath.Join(outside, "folder", "nested"), 0o755))
	writeWorkspaceFile(t, filepath.Join(outside, "folder", "nested"), "child", "child")

	srcs := []string{
		filepath.Join(outside, "note.txt"),
		filepath.Join(outside, "missing"),
		filepath.Join(outside, "folder"),
		"relative.txt",
		filepath.Join(w.Root(), "local.txt"),
	}
	got, err := w.ImportContext(t.Context(), srcs, "dst")
	workspaceExpect(t, err, fs.ErrNotExist)
	workspaceExpect(t, err, fs.ErrInvalid)
	checkErrorPaths(t, err, srcs[1], "relative.txt")
	want := []string{
		filepath.Join(w.Root(), "dst", "note copy.txt"),
		filepath.Join(w.Root(), "dst", "folder"),
		filepath.Join(w.Root(), "dst", "local.txt"),
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ImportContext paths = %v, want %v", got, want)
	}
	workspaceFileContents(t, filepath.Join(w.Root(), "dst", "note.txt"), "inside")
	workspaceFileContents(t, want[0], "outside")
	workspaceFileContents(t, filepath.Join(want[1], "nested", "child"), "child")
	workspaceFileContents(t, want[2], "local")
	workspaceFileContents(t, filepath.Join(outside, "note.txt"), "outside")
}

func TestWorkspaceImportIntoSelfAndCanceled(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "project")
	workspaceRequire(t, os.MkdirAll(filepath.Join(root, "sub"), 0o755))
	w, err := workspace.Open(root, workspace.Options{})
	workspaceRequire(t, err)

	got, err := w.ImportContext(t.Context(), []string{w.Root()}, "sub")
	workspaceExpect(t, err, workspace.ErrIntoSelf)
	if len(got) != 0 {
		t.Fatalf("ImportContext(into self) = %v", got)
	}

	writeWorkspaceFile(t, parent, "note.txt", "hello")
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := w.ImportContext(canceled, []string{filepath.Join(parent, "note.txt")}, "sub"); !errors.Is(err, context.Canceled) || len(got) != 0 {
		t.Fatalf("ImportContext(canceled) = (%v, %v), want ([], context.Canceled)", got, err)
	}
	if _, err := os.Stat(filepath.Join(w.Root(), "sub", "note.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("canceled ImportContext created destination file: %v", err)
	}
	_, err = w.ImportContext(t.Context(), []string{filepath.Join(parent, "note.txt")}, "../outside")
	workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
}
