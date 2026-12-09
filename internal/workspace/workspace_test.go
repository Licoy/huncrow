package workspace_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

func fileWorkspace(t *testing.T, opts workspace.Options) *workspace.Workspace {
	t.Helper()
	w, err := workspace.Open(t.TempDir(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func writeWorkspaceFile(t *testing.T, dir, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func workspaceFileContents(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("ReadFile(%q) = %q, %v, want %q", path, data, err, want)
	}
}

func workspaceSymlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		if runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(1314)) || errors.Is(err, syscall.Errno(50))) {
			t.Skipf("symbolic links unavailable: %v", err)
		}
		t.Fatal(err)
	}
}

func workspaceRequire(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func workspaceExpect(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestWorkspaceOpenAndCreate(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	var err error
	_, err = workspace.Open(filepath.Join(w.Root(), "missing"), workspace.Options{})
	workspaceExpect(t, err, fs.ErrNotExist)
	workspaceRequire(t, w.CreateDir(filepath.Join("folder", "nested")))
	workspaceRequire(t, w.CreateFile(filepath.Join(w.Root(), "folder", "new", "empty")))
	workspaceFileContents(t, filepath.Join(w.Root(), "folder", "new", "empty"), "")
	workspaceExpect(t, w.CreateDir("folder/nested"), workspace.ErrExists)
	workspaceExpect(t, w.CreateFile("folder/nested"), fs.ErrExist)

	writeWorkspaceFile(t, w.Root(), "keep", "original")
	workspaceExpect(t, w.CreateFile("keep"), workspace.ErrExists)
	workspaceFileContents(t, filepath.Join(w.Root(), "keep"), "original")
	if _, err := workspace.Open(filepath.Join(w.Root(), "keep"), workspace.Options{}); err == nil {
		t.Fatal("Open accepted a regular file")
	}
}

func TestWorkspaceListOrderAndExclude(t *testing.T) {
	excludes := []string{"**/{cache,skip}", "**/*.tmp", "dir2/private/"}
	w := fileWorkspace(t, workspace.Options{Exclude: excludes})
	excludes[0] = "**"
	for _, dir := range []string{"dir2/private/a", "Dir10", "cache", "nested/skip", "nested/visible"} {
		workspaceRequire(t, w.CreateDir(dir))
	}
	for _, name := range []string{"file10", "file02", "File2", "file1", "a.tmp", "nested/visible/item.tmp", "nested/visible/keep"} {
		writeWorkspaceFile(t, w.Root(), name, filepath.Base(name))
	}
	entries, err := w.List(".")
	workspaceRequire(t, err)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name)
		if entry.Path != filepath.Join(w.Root(), entry.Name) || entry.ModTime.IsZero() || entry.IsSymlink {
			t.Errorf("unexpected entry: %#v", entry)
		}
	}
	if want := []string{"dir2", "Dir10", "nested", "file1", "File2", "file02", "file10"}; !slices.Equal(names, want) {
		t.Errorf("entry order = %v, want %v", names, want)
	}
	for _, dir := range []string{"dir2/private/a", "nested/skip"} {
		entries, err := w.List(dir)
		if err != nil || len(entries) != 0 {
			t.Errorf("List(%q) = %v, %v, want no visible entries", dir, entries, err)
		}
	}
	entries, err = w.List("nested/visible")
	workspaceRequire(t, err)
	if len(entries) != 1 || entries[0].Name != "keep" || entries[0].Size != 4 {
		t.Errorf("List nested = %v, want only a four-byte keep file", entries)
	}
	_, err = w.List("missing.tmp")
	workspaceExpect(t, err, fs.ErrNotExist)
	if _, err := w.List("a.tmp"); err == nil {
		t.Error("List accepted an excluded regular file")
	}
}

func TestWorkspaceExcludeNameAtAnyDepth(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{Exclude: []string{".DS_Store", "/top", "logs/"}})
	for _, dir := range []string{"a/b", "a/top", "logs", "a/logs"} {
		workspaceRequire(t, w.CreateDir(dir))
	}
	for _, name := range []string{".DS_Store", "a/.DS_Store", "a/b/.DS_Store", "top", "a/b/keep", "a/b/logs"} {
		writeWorkspaceFile(t, w.Root(), name, "x")
	}
	for dir, want := range map[string][]string{".": {"a"}, "a": {"b", "top"}, "a/b": {"keep", "logs"}} {
		entries, err := w.List(dir)
		workspaceRequire(t, err)
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name)
		}
		if !slices.Equal(names, want) {
			t.Errorf("List(%q) = %v, want %v", dir, names, want)
		}
	}
}

func TestWorkspaceListSymlinks(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{Exclude: []string{"hidden", "ignored-loop", "enter/"}})
	workspaceRequire(t, w.CreateDir("visible/sub"))
	workspaceRequire(t, w.CreateDir("hidden/sub"))
	workspaceRequire(t, w.CreateFile("visible/sub/file"))
	workspaceRequire(t, w.CreateFile("hidden/sub/file"))

	workspaceSymlink(t, t.TempDir(), filepath.Join(w.Root(), "Adir"))
	workspaceSymlink(t, "missing", filepath.Join(w.Root(), "dangling"))
	workspaceSymlink(t, filepath.Join("visible", "sub", "file", "child"), filepath.Join(w.Root(), "other-dangling"))
	workspaceSymlink(t, "visible", filepath.Join(w.Root(), "enter"))
	workspaceSymlink(t, "hidden", filepath.Join(w.Root(), "hidden-alias"))
	if runtime.GOOS != "windows" {
		workspaceSymlink(t, "ignored-loop", filepath.Join(w.Root(), "ignored-loop"))
	}

	entries, err := w.List("")
	workspaceRequire(t, err)
	if len(entries) != 5 {
		t.Fatalf("List root = %v", entries)
	}
	var outside workspace.Entry
	for _, entry := range entries {
		if entry.Name == "Adir" {
			outside = entry
		}
	}
	if outside.Outside || !outside.IsDir || !outside.IsSymlink {
		t.Errorf("out-of-root directory symlink = %#v", outside)
	}
	for i, name := range []string{"dangling", "other-dangling"} {
		if entry := entries[len(entries)-2+i]; entry.Name != name || entry.IsDir || !entry.IsSymlink {
			t.Errorf("dangling symlink = %#v, want %q", entry, name)
		}
	}
	for _, path := range []string{"hidden-alias/sub", "enter/sub"} {
		entries, err := w.List(path)
		if err != nil || len(entries) != 0 {
			t.Errorf("List(%q) = %v, %v, want no visible descendants", path, entries, err)
		}
	}
}

func TestWorkspaceRejectsEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "Root")
	workspaceRequire(t, os.Mkdir(root, 0o700))
	workspaceRequire(t, os.Mkdir(filepath.Join(base, "outside"), 0o700))
	w, err := workspace.Open(root, workspace.Options{})
	workspaceRequire(t, err)
	writeWorkspaceFile(t, w.Root(), "keep", "original")

	for _, outside := range []string{filepath.Join(base, "outside"), "../outside"} {
		_, err := w.List(outside)
		workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
		workspaceExpect(t, w.CreateFile(filepath.Join(outside, "file")), workspace.ErrOutsideWorkspace)
		workspaceExpect(t, w.CreateDir(filepath.Join(outside, "dir", "sub")), workspace.ErrOutsideWorkspace)
		workspaceExpect(t, w.Rename("keep", filepath.Join(outside, "file")), workspace.ErrOutsideWorkspace)
		_, err = w.Move([]string{"keep"}, outside)
		workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
		_, err = w.Copy([]string{"keep"}, outside)
		workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
	}
	insensitive, err := fsutil.CaseInsensitiveFS(base)
	workspaceRequire(t, err)
	if !insensitive {
		workspaceRequire(t, os.Mkdir(filepath.Join(base, "ROOT"), 0o700))
		workspaceExpect(t, w.CreateFile(filepath.Join(base, "ROOT", "file")), workspace.ErrOutsideWorkspace)
	}
	if runtime.GOOS == "windows" {
		for _, name := range []string{`C:relative`, `\rooted`, "NUL", "COM1.txt", "file:stream"} {
			if err := w.CreateFile(name); err == nil {
				t.Errorf("CreateFile(%q) accepted a device or ambiguous path", name)
			}
		}
	}
	entries, err := os.ReadDir(filepath.Join(base, "outside"))
	workspaceRequire(t, err)
	if len(entries) != 0 {
		t.Errorf("external directory contains %v", entries)
	}
	workspaceFileContents(t, filepath.Join(w.Root(), "keep"), "original")
}

func TestWorkspaceRejectsWindowsDevicePaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path rules")
	}
	w := fileWorkspace(t, workspace.Options{})
	for _, path := range []string{
		"CoN.log", "prn .txt", "AUX  ", "nul... ", "COM0.log", "lpT9.txt", "COM¹", "LPT².txt", "com³. ",
		`nested\LPT0/child`, `dir/COM1.txt\../safe`, `dir/file:stream/../safe`,
	} {
		for _, input := range []string{path, w.Root() + string(filepath.Separator) + path} {
			t.Run(input, func(t *testing.T) {
				workspaceExpect(t, w.CreateFile(input), workspace.ErrOutsideWorkspace)
				_, err := w.List(input)
				workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
			})
		}
	}
	for _, path := range []string{`C:relative`, `\rooted`, "/rooted"} {
		workspaceExpect(t, w.CreateFile(path), workspace.ErrOutsideWorkspace)
	}
	for _, input := range []string{"COM1.txt", w.Root() + `\COM1.txt`, w.Root() + `\COM1.txt\..`, `\\.\NUL`} {
		t.Run("open "+input, func(t *testing.T) {
			_, err := workspace.Open(input, workspace.Options{})
			workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
		})
	}
	entries, err := w.List(".")
	workspaceRequire(t, err)
	if len(entries) != 0 {
		t.Fatalf("invalid paths left entries: %v", entries)
	}
	for _, path := range []string{"console.txt", "COM10", "LPT10", ".nul"} {
		workspaceRequire(t, w.CreateFile(path))
	}
}

func TestWorkspaceSymlinkTraversal(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	outside := t.TempDir()
	deep := filepath.Join(outside, "deep")
	workspaceRequire(t, os.Mkdir(deep, 0o700))
	workspaceSymlink(t, deep, filepath.Join(w.Root(), "outside-link"))
	workspaceSymlink(t, filepath.Join(outside, "missing"), filepath.Join(w.Root(), "outside-missing"))
	workspaceSymlink(t, filepath.Join(w.Root(), "keep"), filepath.Join(outside, "inside-link"))
	workspaceRequire(t, w.CreateFile("keep"))
	workspaceRequire(t, w.CreateDir("inner/deep"))
	workspaceSymlink(t, filepath.Join(w.Root(), "inner", "deep"), filepath.Join(w.Root(), "inner-link"))

	sep := string(filepath.Separator)
	err := w.CreateFile("outside-link" + sep + ".." + sep + "leak")
	workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
	workspaceExpect(t, err, fsutil.ErrOutside)
	workspaceExpect(t, w.CreateFile("outside-missing"), workspace.ErrExists)
	// A link to a directory outside opens that directory, not its parent.
	workspaceRequire(t, w.CreateFile("outside-link/leak"))
	workspaceFileContents(t, filepath.Join(deep, "leak"), "")
	workspaceExpect(t, w.Rename(filepath.Join(outside, "inside-link"), "rename"), workspace.ErrOutsideWorkspace)
	workspaceRequire(t, w.CreateFile("inner-link"+sep+".."+sep+"new"))
	workspaceFileContents(t, filepath.Join(w.Root(), "inner", "new"), "")
	if _, err := os.Stat(filepath.Join(w.Root(), "new")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("lexically normalized path was written: %v", err)
	}
	entries, err := os.ReadDir(outside)
	workspaceRequire(t, err)
	if len(entries) != 2 {
		t.Errorf("outside directory was changed: %v", entries)
	}

	alias := filepath.Join(outside, "root-alias")
	workspaceSymlink(t, w.Root(), alias)
	opened, err := workspace.Open(alias, workspace.Options{})
	workspaceRequire(t, err)
	if opened.Root() != w.Root() {
		t.Errorf("resolved Root = %q, want %q", opened.Root(), w.Root())
	}
}

func TestWorkspaceConcurrentListAndCreate(t *testing.T) {
	w := fileWorkspace(t, workspace.Options{})
	var group sync.WaitGroup
	for worker := range 4 {
		group.Go(func() {
			for i := range 20 {
				if err := w.CreateFile(fmt.Sprintf("worker%d-%d", worker, i)); err != nil {
					t.Error(err)
				}
				if _, err := w.List("."); err != nil {
					t.Error(err)
				}
			}
		})
	}
	group.Wait()
	entries, err := w.List(".")
	workspaceRequire(t, err)
	if len(entries) != 80 {
		t.Errorf("final entries = %d, want 80", len(entries))
	}
}

func TestWorkspaceReplacementRootRejected(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "root")
	workspaceRequire(t, os.Mkdir(dir, 0o700))
	w, err := workspace.Open(dir, workspace.Options{})
	workspaceRequire(t, err)
	workspaceRequire(t, os.Rename(dir, filepath.Join(base, "original")))
	workspaceRequire(t, os.Mkdir(dir, 0o700))
	workspaceExpect(t, w.CreateFile("file"), workspace.ErrOutsideWorkspace)
	_, err = w.List(".")
	workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
}

func checkErrorPaths(t *testing.T, err error, paths ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("missing batch error")
	}
	for _, path := range paths {
		if !strings.Contains(err.Error(), fmt.Sprintf("%q", path)) {
			t.Errorf("batch error %v is missing path %q", err, path)
		}
	}
}
