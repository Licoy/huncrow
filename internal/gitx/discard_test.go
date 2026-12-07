package gitx

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type discardTestTrash func(string) error

func (trash discardTestTrash) Trash(name string) error { return trash(name) }

func TestDiscardTrackedRetainsIndex(t *testing.T) {
	const file = "tracked[1].txt"
	repo := discardTestRepo(t, file, "tracked1.txt")
	backupDir := filepath.Join(t.TempDir(), "cache", "discard")
	repo.SetBackupDir(backupDir)
	putGitFile(t, repo, file, "staged")
	if err := repo.Stage(t.Context(), file); err != nil {
		t.Fatal(err)
	}
	putGitFile(t, repo, file, "working")
	putGitFile(t, repo, "tracked1.txt", "sibling working")
	absolute := filepath.Join(repo.Root(), file)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(absolute, 0o751); err != nil {
			t.Fatal(err)
		}
	}
	undo, err := repo.Discard(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	copiedUndo := undo
	if undo.Empty() {
		t.Fatal("tracked discard returned no recoverable backup")
	}
	wantWorktree(t, repo, file, "head "+file)
	wantWorktree(t, repo, "tracked1.txt", "sibling working")
	if got := repoGit(t, repo, "show", ":"+file); string(got) != "staged" {
		t.Fatalf("retained index = %q", got)
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("backup directory entries = %v, %v", entries, err)
	}
	if err := copiedUndo.Restore(); err != nil {
		t.Fatal(err)
	}
	if !undo.Empty() || !copiedUndo.Empty() {
		t.Fatal("a successful Restore left a recoverable backup")
	}
	wantWorktree(t, repo, file, "working")
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(absolute); err != nil || info.Mode().Perm() != 0o751 {
			t.Fatalf("restored permissions = %v, %v", info, err)
		}
	}
}

func TestDiscardStagedAdditionAndMissingFile(t *testing.T) {
	repo := discardTestRepo(t, "deleted")
	added := filepath.Join(repo.Root(), "added")
	deleted := filepath.Join(repo.Root(), "deleted")
	putGitFile(t, repo, "added", "staged new file")
	if err := repo.Stage(t.Context(), "added"); err != nil {
		t.Fatal(err)
	}
	putGitFile(t, repo, "added", "edited new file")
	if err := os.Remove(deleted); err != nil {
		t.Fatal(err)
	}
	undo, err := repo.Discard(t.Context(), "added", "deleted")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(added); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("worktree staged addition was not removed: %v", err)
	}
	if got := repoGit(t, repo, "show", ":added"); string(got) != "staged new file" {
		t.Fatalf("staged addition = %q", got)
	}
	wantWorktree(t, repo, "deleted", "head deleted")
	if err := undo.Restore(); err != nil {
		t.Fatal(err)
	}
	wantWorktree(t, repo, "added", "edited new file")
	if _, err := os.Stat(deleted); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("undo did not restore absence: %v", err)
	}
}

func TestDiscardUndoPreservesNewContentAfterRestoringMissingFile(t *testing.T) {
	repo := discardTestRepo(t, "deleted")
	if err := os.Remove(filepath.Join(repo.Root(), "deleted")); err != nil {
		t.Fatal(err)
	}
	undo, err := repo.Discard(t.Context(), "deleted")
	if err != nil {
		t.Fatal(err)
	}
	putGitFile(t, repo, "deleted", "new work after discard")
	if err := undo.Restore(); err == nil || !strings.Contains(err.Error(), "changed file") {
		t.Fatalf("Undo changed working-tree file = %v", err)
	}
	wantWorktree(t, repo, "deleted", "new work after discard")
}

func TestDiscardRestoresLeafSymlink(t *testing.T) {
	repo := discardTestRepo(t, "link")
	link := filepath.Join(repo.Root(), "link")
	target := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(target, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip(err)
		}
		t.Fatal(err)
	}
	undo, err := repo.Discard(t.Context(), "link")
	if err != nil {
		t.Fatal(err)
	}
	wantWorktree(t, repo, "link", "head link")
	if err := undo.Restore(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf("restored link = %q, %v", got, err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "outside" {
		t.Fatalf("outside file = %q, %v", got, err)
	}
}

func TestDiscardBackupAndUnbornPreflight(t *testing.T) {
	repo := discardTestRepo(t, "tracked")
	putGitFile(t, repo, "tracked", "working")
	putGitFile(t, repo, "untracked", "untracked")
	repo.SetTrasher(discardTestTrash(func(name string) error {
		t.Errorf("Trash called before completing preflight: %s", name)
		return nil
	}))
	backupFile := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(backupFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, backup := range []string{"", backupFile} {
		repo.SetBackupDir(backup)
		if _, err := repo.Discard(t.Context(), "untracked", "tracked"); err == nil {
			t.Fatalf("Discard with backup directory %q succeeded", backup)
		}
		wantWorktree(t, repo, "tracked", "working")
		wantWorktree(t, repo, "untracked", "untracked")
	}
	unborn := newTestRepo(t)
	unborn.SetTrasher(repo.trasher)
	putGitFile(t, unborn, "staged", "staged")
	putGitFile(t, unborn, "untracked", "untracked")
	if err := unborn.Stage(t.Context(), "staged"); err != nil {
		t.Fatal(err)
	}
	if _, err := unborn.Discard(t.Context(), "untracked", "staged"); !errors.Is(err, ErrNoCommits) {
		t.Fatalf("Discard staged file without HEAD = %v", err)
	}
	wantWorktree(t, unborn, "staged", "staged")
	wantWorktree(t, unborn, "untracked", "untracked")
}

func TestDiscardTracksPartialTrashError(t *testing.T) {
	repo := discardTestRepo(t, "tracked")
	putGitFile(t, repo, "tracked", "working")
	putGitFile(t, repo, "discarded", "gone")
	putGitFile(t, repo, "failed", "preserved")
	refused := errors.New("platform refused trash")
	var trashed []string
	repo.SetTrasher(discardTestTrash(func(name string) error {
		trashed = append(trashed, name)
		if filepath.Base(name) == "failed" {
			return refused
		}
		return os.Remove(name)
	}))
	undo, err := repo.Discard(t.Context(), "tracked", "discarded", "failed")
	if !errors.Is(err, refused) || len(trashed) != 2 || trashed[0] != filepath.Join(repo.Root(), "discarded") {
		t.Fatalf("Discard = %v, trash calls = %v", err, trashed)
	}
	reopened := reopenDiscardRepo(t, repo)
	found, err := reopened.ListDiscardBackups()
	if err != nil || len(found) != 1 || len(found[0].Files) != 1 || found[0].Files[0].Path != "tracked" {
		t.Fatalf("backup after partial discard = %+v, %v", found, err)
	}
	wantWorktree(t, repo, "tracked", "head tracked")
	wantWorktree(t, repo, "failed", "preserved")
	if err := undo.Restore(); err == nil || !strings.Contains(err.Error(), "platform trash: discarded") {
		t.Fatalf("Restore = %v", err)
	}
	wantWorktree(t, repo, "tracked", "working")
}

func TestDiscardUsesTrashForUntrackedReplacement(t *testing.T) {
	repo := discardTestRepo(t, "file")
	repo.SetBackupDir("")
	repoGit(t, repo, "rm", "--", "file")
	putGitFile(t, repo, "file", "untracked replacement")
	var called bool
	repo.SetTrasher(discardTestTrash(func(name string) error {
		called = true
		wantWorktree(t, repo, "file", "untracked replacement")
		return os.Remove(name)
	}))
	undo, err := repo.Discard(t.Context(), "file")
	if err != nil || !called {
		t.Fatalf("Discard = %v, trash called = %v", err, called)
	}
	if !undo.Empty() {
		t.Fatal("trash-only discard returned a recoverable backup")
	}
	if status := readGitStatus(t, repo); len(status.Files) != 1 || status.Files[0] != (FileStatus{Path: "file", Index: 'D', Worktree: '.'}) {
		t.Fatalf("staged deletion after trash = %+v", status)
	}
	if err := undo.Restore(); err == nil || !strings.Contains(err.Error(), "platform trash: file") {
		t.Fatalf("Restore = %v", err)
	}
}

func TestDiscardUndoEmptyWithoutTargets(t *testing.T) {
	if !(Undo{}).Empty() {
		t.Fatal("zero-value Undo contains a recoverable backup")
	}
	repo := newTestRepo(t)
	undo, err := repo.Discard(t.Context())
	if err != nil || !undo.Empty() {
		t.Fatalf("Discard without paths returned a backup or error: %v", err)
	}
}

func TestDiscardUndoResumesAfterPartialRestore(t *testing.T) {
	repo := discardTestRepo(t, "first", "second")
	putGitFile(t, repo, "first", "working first")
	putGitFile(t, repo, "second", "working second")
	undo, err := repo.Discard(t.Context(), "first", "second")
	if err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(repo.Root(), "second")
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(second, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := undo.Restore(); err == nil {
		t.Fatal("Restore overwrote a directory")
	}
	if undo.Empty() {
		t.Fatal("partial Restore lost a remaining backup")
	}
	wantWorktree(t, repo, "first", "working first")
	putGitFile(t, repo, "first", "new edit after restore")
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if err := undo.Restore(); err != nil {
		t.Fatal(err)
	}
	wantWorktree(t, repo, "first", "new edit after restore")
	wantWorktree(t, repo, "second", "working second")
}

func TestDiscardPreservesFileEditedAfterBackup(t *testing.T) {
	repo := discardTestRepo(t, "tracked")
	putGitFile(t, repo, "tracked", "captured content")
	putGitFile(t, repo, "untracked", "trash content")
	repo.SetTrasher(discardTestTrash(func(name string) error {
		putGitFile(t, repo, "tracked", "longer edited content after backup")
		return os.Remove(name)
	}))
	undo, err := repo.Discard(t.Context(), "untracked", "tracked")
	if err == nil || !strings.Contains(err.Error(), "changed after preflight") {
		t.Fatalf("Discard raced with a working-tree edit = %v", err)
	}
	wantWorktree(t, repo, "tracked", "longer edited content after backup")
	if err := undo.Restore(); err == nil || !strings.Contains(err.Error(), "platform trash: untracked") {
		t.Fatalf("Restore = %v", err)
	}
	wantWorktree(t, repo, "tracked", "longer edited content after backup")
}

func discardTestRepo(t *testing.T, files ...string) *Repo {
	t.Helper()
	repo := newTestRepo(t)
	repo.SetBackupDir(t.TempDir())
	for _, file := range files {
		putGitFile(t, repo, file, "head "+file)
	}
	if err := repo.Stage(t.Context(), files...); err != nil {
		t.Fatal(err)
	}
	if err := repo.Commit(t.Context(), "root", CommitOptions{AllowEmpty: true}); err != nil {
		t.Fatal(err)
	}
	return repo
}

func wantWorktree(t *testing.T, repo *Repo, file, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo.Root(), filepath.FromSlash(file)))
	if err != nil || string(data) != want {
		t.Fatalf("worktree file %q = %q, %v, want %q", file, data, err, want)
	}
}
