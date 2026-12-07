package workspace_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/recovery"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestWorkspaceWindowsTrashUsesPlatformTrashByDefault(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	platform := &recordingTrasher{}
	w := fileWorkspace(t, workspace.Options{Trasher: platform})
	writeWorkspaceFile(t, w.Root(), "file.txt", "file contents")
	workspaceRequire(t, os.Mkdir(filepath.Join(w.Root(), "folder"), 0o700))
	writeWorkspaceFile(t, w.Root(), "folder/child.txt", "child contents")

	workspaceRequire(t, w.Trash([]string{"file.txt", "folder"}))
	want := []string{filepath.Join(w.Root(), "file.txt"), filepath.Join(w.Root(), "folder")}
	if len(platform.paths) != len(want) || platform.paths[0] != want[0] || platform.paths[1] != want[1] {
		t.Fatalf("Trasher paths = %v, want %v", platform.paths, want)
	}
	entries, err := w.List(".")
	workspaceRequire(t, err)
	if len(entries) != 0 {
		t.Fatalf("entries after trash = %+v, want empty", entries)
	}
	items, err := recovery.List(w.Root())
	workspaceRequire(t, err)
	if len(items) != 0 {
		t.Fatalf("default trash unexpectedly wrote recovery items = %+v", items)
	}
}

func TestWorkspaceWindowsTrashRecoversFilesAndDirectories(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	platform := &recordingTrasher{}
	w := fileWorkspace(t, workspace.Options{Trasher: platform, Quarantine: recovery.Quarantine})
	writeWorkspaceFile(t, w.Root(), "file.txt", "file contents")
	workspaceRequire(t, os.Mkdir(filepath.Join(w.Root(), "folder"), 0o700))
	writeWorkspaceFile(t, w.Root(), "folder/child.txt", "child contents")
	err := w.Trash([]string{"file.txt", "file.txt", "folder"})
	workspaceExpect(t, err, fs.ErrNotExist)
	if !strings.Contains(err.Error(), "Huncrow-Recovery") || len(platform.paths) != 0 {
		t.Fatalf("partial trash = %v, platform calls = %v", err, platform.paths)
	}
	items, err := recovery.List(w.Root())
	workspaceRequire(t, err)
	if len(items) != 2 {
		t.Fatalf("recoverable entries = %+v", items)
	}
	for _, item := range items {
		workspaceRequire(t, recovery.Restore(w.Root(), item.ID))
	}
	workspaceFileContents(t, filepath.Join(w.Root(), "file.txt"), "file contents")
	workspaceFileContents(t, filepath.Join(w.Root(), "folder", "child.txt"), "child contents")
}
