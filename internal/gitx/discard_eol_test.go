package gitx

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscardAutoCRLF(t *testing.T) {
	for _, tc := range []struct{ auto, restored string }{
		{"true", "a\r\nb\r\n"},
		{"false", "a\nb\n"},
	} {
		t.Run(tc.auto, func(t *testing.T) {
			repo := newTestRepo(t)
			repo.SetBackupDir(t.TempDir())
			repoGit(t, repo, "config", "core.autocrlf", tc.auto)
			putGitFile(t, repo, "f.txt", "a\nb\n")
			repoGit(t, repo, "add", "f.txt")
			repoGit(t, repo, "commit", "-qm", "root")
			putGitFile(t, repo, "f.txt", "a\nchanged\n")
			if before := readGitStatus(t, repo); len(before.Files) != 1 || before.Files[0].Worktree != 'M' {
				t.Fatalf("expected the LF edit: %+v", before.Files)
			}
			undo, err := repo.Discard(t.Context(), "f.txt")
			if err != nil {
				t.Fatal(err)
			}
			wantWorktree(t, repo, "f.txt", tc.restored)
			if after := readGitStatus(t, repo); len(after.Files) != 0 {
				t.Fatalf("discard left status %+v, diff %q", after.Files, repoGit(t, repo, "diff", "--stat"))
			}
			if err := undo.Restore(); err != nil {
				t.Fatal(err)
			}
			wantWorktree(t, repo, "f.txt", "a\nchanged\n")
		})
	}
}

func TestDiscardMixedIndexSources(t *testing.T) {
	for _, backend := range []string{"local", "remote"} {
		t.Run(backend, func(t *testing.T) {
			repo := newTestRepo(t)
			repo.SetBackupDir(t.TempDir())
			repoGit(t, repo, "config", "core.autocrlf", "true")
			for _, name := range []string{"plain", "staged", "deleted"} {
				putGitFile(t, repo, name, "head\n")
			}
			repoGit(t, repo, "add", ".")
			repoGit(t, repo, "commit", "-qm", "root")
			putGitFile(t, repo, "staged", "staged\n")
			putGitFile(t, repo, "added", "addition\n")
			repoGit(t, repo, "add", "staged", "added")
			repoGit(t, repo, "rm", "-q", "--", "deleted")
			for _, name := range []string{"plain", "staged", "added"} {
				putGitFile(t, repo, name, "edited\n")
			}
			before := repoGit(t, repo, "ls-files", "--stage", "-z")
			target := repo
			if backend == "remote" {
				target = remoteDiscardRepo(t, repo)
			}
			undo, err := target.Discard(t.Context(), "plain", "staged", "added", "deleted")
			if err != nil {
				t.Fatal(err)
			}
			checkDiscardMixedFiles(t, repo, before)
			if backend == "local" {
				if err := undo.Restore(); err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{"plain", "staged", "added"} {
					wantWorktree(t, repo, name, "edited\n")
				}
				if _, err := os.Stat(filepath.Join(repo.Root(), "deleted")); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("undo did not restore the staged deletion: %v", err)
				}
			}
		})
	}
}

func checkDiscardMixedFiles(t *testing.T, repo *Repo, before []byte) {
	t.Helper()
	for _, name := range []string{"plain", "staged", "deleted"} {
		wantWorktree(t, repo, name, "head\r\n")
	}
	if _, err := os.Stat(filepath.Join(repo.Root(), "added")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staged addition remained in the worktree: %v", err)
	}
	if after := repoGit(t, repo, "ls-files", "--stage", "-z"); !bytes.Equal(before, after) {
		t.Errorf("discard changed the staged entries: %q -> %q", before, after)
	}
	for _, f := range readGitStatus(t, repo).Files {
		if f.Path == "plain" {
			t.Errorf("unstaged file still marked changed: %+v", f)
		}
	}
}

// Delegate the remote Git command path to a real isolated repository. The
// transport provides the remote identity and stat calls, without using SSH.
func remoteDiscardRepo(t *testing.T, repo *Repo) *Repo {
	t.Helper()
	const root = "/remote-only/discard"
	id := WorkspaceIdentity{
		Workspace:       DirectoryIdentity{Path: root, File: [2]uint64{1, 1}},
		Worktree:        DirectoryIdentity{Path: root, File: [2]uint64{1, 1}},
		GitDir:          DirectoryIdentity{Path: root + "/.git", File: [2]uint64{1, 2}},
		CommonDir:       DirectoryIdentity{Path: root + "/.git", File: [2]uint64{1, 2}},
		RemoteAuthority: "test",
	}
	toLocal := func(args []string) []string {
		mapped := make([]string, len(args))
		for i, arg := range args {
			mapped[i] = strings.ReplaceAll(arg, root, repo.Root())
		}
		return mapped
	}
	b := &fakeRemoteBackend{
		identities: map[string]WorkspaceIdentity{root: id},
		files:      map[string][]byte{root + "/plain": {}, root + "/staged": {}, root + "/added": {}},
		runHandler: func(ctx context.Context, cmd RemoteCommand) (RemoteCommandResult, error) {
			out, err := repo.runWith(ctx, commandOptions{env: toLocal(cmd.Env)}, toLocal(cmd.Args)...)
			if code, stderr, ok := exitInfo(err); ok {
				return RemoteCommandResult{Stdout: out, Stderr: stderr, ExitCode: code}, nil
			}
			return RemoteCommandResult{Stdout: out}, err
		},
	}
	remote, err := repo.git.WithRemote(id.RemoteAuthority, b).OpenTrusted(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return remote
}

func TestDiscardRemoteUnbornPreflight(t *testing.T) {
	repo := newTestRepo(t)
	putGitFile(t, repo, "added", "addition")
	repoGit(t, repo, "add", "added")
	remote := remoteDiscardRepo(t, repo)
	if _, err := remote.Discard(t.Context(), "added"); !errors.Is(err, ErrNoCommits) {
		t.Fatalf("remote discard without HEAD = %v, want ErrNoCommits", err)
	}
	wantWorktree(t, repo, "added", "addition")
	if got := string(repoGit(t, repo, "show", ":added")); got != "addition" {
		t.Fatalf("staged addition after failed preflight = %q", got)
	}
}

func TestDiscardIndexSourceSelection(t *testing.T) {
	oid := strings.Repeat("a", 40)
	index := "100644 " + oid + " 0\tfile\x00"
	head := "100644 blob " + oid + "\tfile\x00"
	for _, tc := range []struct {
		name, index, head string
		want              bool
	}{
		{"same", index, head, true},
		{"executable", strings.Replace(index, "100644", "100755", 1), strings.Replace(head, "100644", "100755", 1), true},
		{"changed mode", strings.Replace(index, "100644", "100755", 1), head, false},
		{"different blob", strings.Replace(index, oid, strings.Repeat("b", 40), 1), head, false},
		{"case change", strings.Replace(index, "file", "File", 1), head, false},
		{"unmerged", strings.Replace(index, " 0\t", " 2\t", 1), head, false},
		{"duplicate index", index + index, head, false},
		{"duplicate head", index, head + head, false},
		{"staged addition", index, "", false},
		{"staged deletion", "", head, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &discardPathState{requested: "file"}
			modes := discardModes{wanted: map[string]*discardPathState{"file": state}, ignoreCase: true}
			if err := modes.read([]byte(tc.index), true); err != nil {
				t.Fatal(err)
			}
			if err := modes.read([]byte(tc.head), false); err != nil {
				t.Fatal(err)
			}
			if state.fromIndex != tc.want {
				t.Errorf("fromIndex = %v, want %v", state.fromIndex, tc.want)
			}
		})
	}
}

func TestDiscardPreservesUnmergedStages(t *testing.T) {
	repo := discardTestRepo(t, "file")
	repoGit(t, repo, "update-index", "--force-remove", "--", "file")
	setConflictTestStages(t, repo, "file", conflictTestObjects(t, repo), 1, 2, 3)
	putGitFile(t, repo, "file", "unresolved")
	before := repoGit(t, repo, "ls-files", "-u", "-z")
	if bytes.Count(before, []byte{0}) != 3 {
		t.Fatalf("expected three conflict stages, got %q", before)
	}
	undo, err := repo.Discard(t.Context(), "file")
	if err != nil {
		t.Fatal(err)
	}
	wantWorktree(t, repo, "file", "head file")
	if after := repoGit(t, repo, "ls-files", "-u", "-z"); !bytes.Equal(before, after) {
		t.Fatalf("discard changed conflict stages: %q -> %q", before, after)
	}
	if err := undo.Restore(); err != nil {
		t.Fatal(err)
	}
	wantWorktree(t, repo, "file", "unresolved")
}
