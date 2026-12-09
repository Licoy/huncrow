package workspace_test

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/recovery"
	"github.com/Licoy/huncrow/internal/workspace"
)

// workspaceDirLink links path to the directory target with a junction, which
// needs no privileges.
func workspaceDirLink(t *testing.T, target, path string) {
	t.Helper()
	out, err := exec.Command("cmd", "/c", "mklink", "/J", path, target).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J %s %s: %v: %s", path, target, err, out)
	}
}

func TestWorkspaceJunctionResolvesAsSymlink(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	workspaceRequire(t, os.MkdirAll(filepath.Join(target, "sub"), 0o700))
	link := filepath.Join(base, "link")
	workspaceDirLink(t, target, link)

	info, err := os.Lstat(link)
	workspaceRequire(t, err)
	if info.Mode()&fs.ModeSymlink == 0 || info.IsDir() {
		t.Fatalf("Lstat(junction).Mode() = %v, want a symlink (godebug winsymlink=0)", info.Mode())
	}
	got, err := filepath.EvalSymlinks(filepath.Join(link, "sub"))
	workspaceRequire(t, err)
	want, err := filepath.EvalSymlinks(filepath.Join(target, "sub"))
	workspaceRequire(t, err)
	if got != want {
		t.Fatalf("EvalSymlinks through junction = %q, want %q", got, want)
	}

	w, err := workspace.Open(link, workspace.Options{})
	workspaceRequire(t, err)
	if w.Root() != filepath.Dir(want) {
		t.Fatalf("Open(junction).Root() = %q, want %q", w.Root(), filepath.Dir(want))
	}
}

func TestWorkspaceJunctionQuarantineMovesOnlyTheLink(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	w := fileWorkspace(t, workspace.Options{Trasher: &recordingTrasher{}, Quarantine: recovery.Quarantine})
	workspaceRequire(t, w.CreateDir("target/sub"))
	writeWorkspaceFile(t, w.Root(), "target/sub/file.txt", "kept")
	link := filepath.Join(w.Root(), "link")
	workspaceDirLink(t, filepath.Join(w.Root(), "target"), link)

	workspaceRequire(t, w.Trash([]string{"link"}))
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("junction after trash: %v", err)
	}
	workspaceFileContents(t, filepath.Join(w.Root(), "target", "sub", "file.txt"), "kept")

	items, err := recovery.List(w.Root())
	workspaceRequire(t, err)
	if len(items) != 1 {
		t.Fatalf("recovery items = %+v", items)
	}
	workspaceRequire(t, recovery.Restore(w.Root(), items[0].ID))
	info, err := os.Lstat(link)
	workspaceRequire(t, err)
	if info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("restored junction mode = %v", info.Mode())
	}
	workspaceFileContents(t, filepath.Join(link, "sub", "file.txt"), "kept")
}
