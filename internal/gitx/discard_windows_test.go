package gitx

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/recovery"
	"golang.org/x/sys/windows"
)

func TestDiscardWindowsUsesPlatformTrashByDefault(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	repo := discardTestRepo(t, "tracked")
	putGitFile(t, repo, "untracked", "trash me")
	var trashed []string
	repo.SetTrasher(discardTestTrash(func(path string) error {
		trashed = append(trashed, path)
		return os.Remove(path)
	}))

	undo, err := repo.Discard(t.Context(), "untracked")
	if err != nil {
		t.Fatalf("Discard = %v", err)
	}
	if !undo.Empty() {
		t.Fatal("trash-only discard unexpectedly returned a recovery backup")
	}
	want := filepath.Join(repo.Root(), "untracked")
	if len(trashed) != 1 || trashed[0] != want {
		t.Fatalf("trashed = %v, want [%s]", trashed, want)
	}
	items, err := recovery.List(repo.Root())
	if err != nil || len(items) != 0 {
		t.Fatalf("default discard unexpectedly wrote recovery items = %+v, %v", items, err)
	}
}

func TestDiscardWindowsQuarantinePartialFailure(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	repo := discardTestRepo(t, "tracked")
	putGitFile(t, repo, "tracked", "edited")
	putGitFile(t, repo, "untracked", "recover this")
	putGitFile(t, repo, "locked", "leave this")
	repo.SetTrasher(discardTestTrash(func(path string) error {
		t.Errorf("platform trash called for %s", path)
		return nil
	}))
	repo.SetQuarantine(recovery.Quarantine)
	path, err := windows.UTF16PtrFromString(filepath.Join(repo.Root(), "locked"))
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(handle) })

	undo, err := repo.Discard(t.Context(), "tracked", "untracked", "locked")
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || !strings.Contains(err.Error(), "Huncrow-Recovery") {
		t.Fatalf("partial discard = %v", err)
	}
	wantWorktree(t, repo, "tracked", "head tracked")
	wantWorktree(t, repo, "locked", "leave this")
	if _, err := os.Stat(filepath.Join(repo.Root(), "untracked")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("untracked file after discard: %v", err)
	}
	items, err := recovery.List(repo.Root())
	if err != nil || len(items) != 1 || filepath.Base(items[0].Path) != "untracked" {
		t.Fatalf("recovery listing = %+v, %v", items, err)
	}
	if undo.Empty() {
		t.Fatal("no undo available for partial discard")
	}
	if err := undo.Restore(); err != nil {
		t.Fatal(err)
	}
	wantWorktree(t, repo, "tracked", "edited")
	wantWorktree(t, repo, "untracked", "recover this")
	if !undo.Empty() {
		t.Fatal("restored undo still available")
	}
}
