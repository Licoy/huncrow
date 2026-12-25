package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
)

func TestTrustedWorkspaceGit(t *testing.T) {
	repo := newTestRepo(t)
	putGitFile(t, repo, "root.txt", "root")
	repoGit(t, repo, "add", ".")
	repoGit(t, repo, "commit", "-m", "initial")
	linked := filepath.Join(t.TempDir(), "linked")
	repoGit(t, repo, "worktree", "add", "-b", "linked", linked)
	sub := filepath.Join(linked, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "note.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := InspectWorkspace(sub)
	if err != nil {
		t.Fatal(err)
	}
	if id.Workspace.Path != filepath.Join(id.Worktree.Path, "sub") || id.GitDir == id.CommonDir ||
		id.CommonDir.Path != repo.CommonDir() {
		t.Fatalf("incorrect scope: %+v", id)
	}
	git := repo.git
	git.Env = append(slices.Clone(git.Env), "GIT_DIR="+repo.GitDir(), "GIT_WORK_TREE="+repo.Root())
	opened, err := git.OpenTrusted(t.Context(), id)
	if err != nil || opened.GitDir() != id.GitDir.Path {
		t.Fatalf("open linked worktree: %v, %v", opened, err)
	}
	out, err := git.ListWorkspaceFiles(t.Context(), id)
	if err != nil || strings.TrimSuffix(string(out), "\x00") != "note.txt" {
		t.Fatalf("list from subfolder: %q, %v", out, err)
	}
	if err := os.Rename(sub, sub+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := opened.run(t.Context(), "status", "--short"); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("changed workspace should prevent Git status: %v", err)
	}
}

func testGitProxyLocalOperationsAndTrust(t *testing.T) {
	service, secrets := testAuthenticatedGitProxy(t)
	secrets.values = nil // Simulate credentials disappearing before the operation starts.
	seed := newTestRepo(t)
	putGitFile(t, seed, "proof.txt", "proof\n")
	repoGit(t, seed, "add", "proof.txt")
	repoGit(t, seed, "commit", "-m", "proof")
	git := seed.git.WithProxy(service)
	git.Env = slices.Concat(git.Env, []string{"GIT_DIR=" + filepath.Join(t.TempDir(), "bogus"), "GIT_WORK_TREE=" + t.TempDir()})
	id, err := InspectWorkspace(seed.Root())
	if err != nil {
		t.Fatal(err)
	}
	repo, err := git.OpenTrusted(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if status, err := repo.Status(t.Context()); err != nil || status.Branch != "main" {
		t.Fatalf("trusted status: %+v, %v", status, err)
	}
	if log, err := repo.Log(t.Context(), LogOptions{Scope: LogHead, Limit: 1}); err != nil || len(log.Commits) != 1 {
		t.Fatalf("trusted log: %+v, %v", log, err)
	}
	if files, err := git.ListWorkspaceFiles(t.Context(), id); err != nil || string(files) != "proof.txt\x00" {
		t.Fatalf("isolated ls-files: %q, %v", files, err)
	}
	if err := repo.SubmoduleSync(t.Context(), nil, true); err != nil {
		t.Fatal(err)
	}
	if secrets.reads != 0 {
		t.Fatalf("local Git operations read proxy credentials %d times", secrets.reads)
	}
	assertGitProxyFailureAndTrust(t, repo, secrets)
}

func assertGitProxyFailureAndTrust(t *testing.T, repo *Repo, secrets *gitTestSecrets) {
	t.Helper()
	var proxyErr *netproxy.Error
	err := repo.Fetch(t.Context(), RemoteOptions{}, nil)
	if !errors.As(err, &proxyErr) || proxyErr.Kind != netproxy.KindCredentialMissing || secrets.reads != 1 {
		t.Fatalf("fetch with missing proxy credential: %v, credential reads %d", err, secrets.reads)
	}
	replaceGitTestWorkspace(t, repo.Root())
	if err := repo.Fetch(t.Context(), RemoteOptions{}, nil); !errors.Is(err, ErrWorkspaceChanged) || secrets.reads != 1 {
		t.Fatalf("fetch must validate trust before reading credentials: %v, credential reads %d", err, secrets.reads)
	}
}

func replaceGitTestWorkspace(t *testing.T, dir string) {
	t.Helper()
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func testGitProxyRechecksWorkspaceAfterCredentialRead(t *testing.T) {
	seed := newTestRepo(t)
	id, err := InspectWorkspace(seed.Root())
	if err != nil {
		t.Fatal(err)
	}
	service, secrets := testAuthenticatedGitProxy(t)
	capture := filepath.Join(t.TempDir(), "capture.json")
	git := gitTestHelper(t, "proxy-env", testProxyCapture+"="+capture).WithProxy(service)
	repo, err := git.OpenTrusted(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(capture); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	secrets.beforeRead = func() {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	var fetchErr error
	go func() {
		defer close(finished)
		fetchErr = repo.Fetch(ctx, RemoteOptions{Remote: "origin"}, nil)
	}()
	defer func() {
		cancel()
		<-finished
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("fetch did not start reading proxy credentials")
	}
	replaceGitTestWorkspace(t, repo.Root())
	close(release)
	<-finished
	if !errors.Is(fetchErr, ErrWorkspaceChanged) {
		t.Fatalf("fetch used the replaced workspace: %v", fetchErr)
	}
	if _, err := os.Stat(capture); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fetch started Git after the workspace changed: %v", err)
	}
}

func TestWorkspaceIdentityCovers(t *testing.T) {
	base := t.TempDir()
	dir := func(file uint64, elem ...string) DirectoryIdentity {
		return DirectoryIdentity{Path: filepath.Join(append([]string{base}, elem...)...), File: [2]uint64{1, file}}
	}
	plain := WorkspaceIdentity{Workspace: dir(1, "ws")}
	repo := WorkspaceIdentity{Workspace: dir(1, "ws"), Worktree: dir(1, "ws"), GitDir: dir(2, "ws", ".git"), CommonDir: dir(2, "ws", ".git")}
	// The workspace is a folder of a linked worktree, whose Git directories
	// are outside it.
	linked := WorkspaceIdentity{Workspace: dir(1, "ws"), Worktree: dir(5, "."), GitDir: dir(6, "main", "wt"), CommonDir: dir(7, "main")}
	change := func(id WorkspaceIdentity, edit func(*WorkspaceIdentity)) WorkspaceIdentity {
		edit(&id)
		return id
	}
	for _, tt := range []struct {
		name        string
		id, current WorkspaceIdentity
		want        bool
	}{
		{"same", linked, linked, true},
		{"zero", WorkspaceIdentity{}, WorkspaceIdentity{}, false},
		{"another device number", linked, change(linked, func(id *WorkspaceIdentity) {
			id.Workspace.File[0], id.Worktree.File[0], id.GitDir.File[0], id.CommonDir.File[0] = 9, 9, 9, 9
		}), true},
		{"repository created inside", plain, repo, true},
		{"repository removed", repo, plain, true},
		{"repository created anew inside", repo, change(repo, func(id *WorkspaceIdentity) { id.GitDir.File[1], id.CommonDir.File[1] = 8, 8 }), true},
		{"folder replaced", plain, WorkspaceIdentity{Workspace: dir(3, "ws")}, false},
		{"other folder", plain, WorkspaceIdentity{Workspace: dir(1, "ws2")}, false},
		{"repository around", plain, linked, false},
		{"metadata moved outside", repo, change(repo, func(id *WorkspaceIdentity) { id.GitDir = dir(2, "elsewhere") }), false},
		{"shared metadata moved outside", repo, change(repo, func(id *WorkspaceIdentity) { id.CommonDir = dir(2, "ws-other", ".git") }), false},
		{"metadata outside replaced", linked, change(linked, func(id *WorkspaceIdentity) { id.CommonDir.File[1] = 70 }), false},
		{"other host", plain, change(plain, func(id *WorkspaceIdentity) { id.RemoteAuthority = "dev-box" }), false},
	} {
		if got := tt.id.Covers(tt.current); got != tt.want {
			t.Errorf("%s: Covers = %v, want %v", tt.name, got, tt.want)
		}
	}
}
