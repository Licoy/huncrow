package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/workspace"
)

type fakeSessionRemoteBackend struct {
	mu             sync.Mutex
	files          map[string]workspace.FileStat
	external       map[string]workspace.FileStat
	statBatchCalls int
	statExtCalls   int
}

func (b *fakeSessionRemoteBackend) List(context.Context, string) ([]workspace.Entry, error) {
	return nil, nil
}
func (b *fakeSessionRemoteBackend) CreateFile(context.Context, string) error     { return nil }
func (b *fakeSessionRemoteBackend) CreateDir(context.Context, string) error      { return nil }
func (b *fakeSessionRemoteBackend) Rename(context.Context, string, string) error { return nil }
func (b *fakeSessionRemoteBackend) Move(context.Context, []string, string) ([]string, error) {
	return nil, nil
}
func (b *fakeSessionRemoteBackend) Copy(context.Context, []string, string) ([]string, error) {
	return nil, nil
}
func (b *fakeSessionRemoteBackend) Trash(context.Context, []string) error { return nil }
func (b *fakeSessionRemoteBackend) Readme(context.Context) string         { return "" }
func (b *fakeSessionRemoteBackend) ReadFile(context.Context, string, workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	return workspace.FileReadResult{}, errors.ErrUnsupported
}
func (b *fakeSessionRemoteBackend) StatFile(ctx context.Context, p string) (workspace.FileStat, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if st, ok := b.files[path.Clean(p)]; ok {
		return st, nil
	}
	return workspace.FileStat{}, fs.ErrNotExist
}
func (b *fakeSessionRemoteBackend) StatBatch(ctx context.Context, paths []string) (map[string]workspace.FileStat, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.statBatchCalls++
	out := make(map[string]workspace.FileStat, len(paths))
	for _, p := range paths {
		if st, ok := b.files[path.Clean(p)]; ok {
			out[p] = st
		} else {
			out[p] = workspace.FileStat{Path: p}
		}
	}
	return out, nil
}
func (b *fakeSessionRemoteBackend) CheckFile(context.Context, string, workspace.FileStamp) (workspace.FileCheckResult, error) {
	return workspace.FileCheckResult{}, errors.ErrUnsupported
}
func (b *fakeSessionRemoteBackend) WriteFile(context.Context, string, []byte, *workspace.FileStamp, workspace.WriteFileOptions) (workspace.FileStamp, error) {
	return workspace.FileStamp{}, errors.ErrUnsupported
}
func (b *fakeSessionRemoteBackend) Watch(context.Context, func([]workspace.Change)) error {
	return nil
}
func (b *fakeSessionRemoteBackend) WatchDirs([]string) {}
func (b *fakeSessionRemoteBackend) Close() error       { return nil }

func (b *fakeSessionRemoteBackend) ReadExternal(context.Context, string, workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	return workspace.FileReadResult{}, errors.ErrUnsupported
}
func (b *fakeSessionRemoteBackend) StatExternal(ctx context.Context, p string) (workspace.FileStat, error) {
	if err := ctx.Err(); err != nil {
		return workspace.FileStat{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.statExtCalls++
	if st, ok := b.external[path.Clean(p)]; ok {
		return st, nil
	}
	return workspace.FileStat{}, fs.ErrNotExist
}

func TestRecentSSHURIs(t *testing.T) {
	dir := t.TempDir()
	local := t.TempDir()

	if err := AddRecent(dir, "ssh:///missing-host"); err == nil {
		t.Fatal("AddRecent accepted malformed SSH URI")
	}
	if err := AddRecent(dir, "ssh://DEV-BOX/home/alice/Repo/"); err != nil {
		t.Fatal(err)
	}
	if err := AddRecent(dir, "ssh://dev-box/home/alice/repo"); err != nil {
		t.Fatal(err)
	}
	if err := AddRecent(dir, local); err != nil {
		t.Fatal(err)
	}
	// Re-adding host-case variant deduplicates against canonical entry.
	if err := AddRecent(dir, "ssh://dev-box/home/alice/Repo"); err != nil {
		t.Fatal(err)
	}

	got := Recent(dir)
	if len(got) != 3 {
		t.Fatalf("Recent() = %+v, want 3 entries", got)
	}
	wantPaths := []string{
		"ssh://dev-box/home/alice/Repo",
		local,
		"ssh://dev-box/home/alice/repo",
	}
	for i, want := range wantPaths {
		if got[i].Path != want || got[i].Missing {
			t.Fatalf("Recent()[%d] = %+v, want Path=%q Missing=false", i, got[i], want)
		}
	}

	// MergeRecent deduplicates host-case variants and preserves POSIX path case.
	added, err := MergeRecent(dir, []RecentEntry{
		{Path: "ssh://DEV-BOX/home/alice/repo", Opened: time.Now().UTC().Add(time.Minute)},
		{Path: "ssh://alice@10.0.0.5:2222/srv/app", Opened: time.Now().UTC().Add(2 * time.Minute)},
	})
	if err != nil || added != 1 {
		t.Fatalf("MergeRecent = (%d, %v), want (1, nil)", added, err)
	}
	if err := RemoveRecent(dir, "ssh://DEV-BOX/home/alice/Repo"); err != nil {
		t.Fatal(err)
	}
	after := Recent(dir)
	for _, e := range after {
		if e.Path == "ssh://dev-box/home/alice/Repo" {
			t.Fatalf("RemoveRecent did not remove %q", e.Path)
		}
	}
}

func TestOpenWindowsSSHURIs(t *testing.T) {
	dir := t.TempDir()
	local := t.TempDir()
	roots := []string{
		"ssh://DEV-BOX/home/alice/Repo/",
		"ssh://dev-box/home/alice/Repo", // Duplicate after host normalization.
		"ssh://dev-box/home/alice/repo", // Distinct POSIX path case.
		"ssh:///bad",                    // Malformed SSH URI skipped.
		local,
		filepath.Join(local, "missing"), // Missing local skipped.
	}
	if err := SaveOpenWindows(dir, roots); err != nil {
		t.Fatal(err)
	}
	got := OpenWindows(dir)
	want := []string{
		"ssh://dev-box/home/alice/Repo",
		"ssh://dev-box/home/alice/repo",
		local,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("OpenWindows = %v, want %v", got, want)
	}
}

func TestStateRemoteURIHashAndLoadWorkspaceStatBatch(t *testing.T) {
	dir := t.TempDir()
	const uriUpper = "ssh://DEV-BOX/remote-only/alice/Repo/"
	const uriCanon = "ssh://dev-box/remote-only/alice/Repo"
	const uriLower = "ssh://dev-box/remote-only/alice/repo"

	// Hash must match canonical URI across all OSes without lowercasing POSIX path.
	wantSum := sha256.Sum256([]byte(uriCanon))
	wantPath := filepath.Join(dir, "workspaces", hex.EncodeToString(wantSum[:8])+".json")
	for _, goos := range []string{"linux", "darwin", "windows"} {
		got, err := stateFilePath(dir, uriUpper, goos)
		if err != nil || got != wantPath {
			t.Fatalf("stateFilePath(%q, %q) = (%q, %v), want %q", uriUpper, goos, got, err, wantPath)
		}
		gotLower, err := stateFilePath(dir, uriLower, goos)
		if err != nil || gotLower == wantPath {
			t.Fatalf("stateFilePath lower-case POSIX path collided with upper-case on %s: %q", goos, gotLower)
		}
	}
	if _, err := stateFilePath(dir, "ssh:///bad", "linux"); err == nil {
		t.Fatal("stateFilePath accepted malformed SSH URI")
	}

	// Build a remote workspace with StatBatch + StatExternal.
	const remoteRoot = "/remote-only/alice/Repo"
	localShadow := filepath.Join(t.TempDir(), "shadow.go")
	if err := os.WriteFile(localShadow, []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &fakeSessionRemoteBackend{
		files: map[string]workspace.FileStat{
			remoteRoot + "/main.go": {Path: remoteRoot + "/main.go", IsRegular: true, Exists: true},
			remoteRoot + "/sub":     {Path: remoteRoot + "/sub", IsDir: true, Exists: true},
		},
		external: map[string]workspace.FileStat{
			"/usr/local/go/src/fmt/print.go": {Path: "/usr/local/go/src/fmt/print.go", IsRegular: true, ReadOnly: true, Exists: true},
		},
	}
	ws, err := workspace.OpenRemote(uriCanon, remoteRoot, fsutil.POSIXStyle(), backend, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	saved := State{
		Version: stateVersion,
		Root:    ws.ID(),
		Tabs: []Tab{
			{Path: remoteRoot + "/missing.go", Group: 0},
			{Path: remoteRoot + "/main.go", Group: 0, Pinned: true},
			{Path: remoteRoot + "/sub", Group: 0},
			{Path: "/etc/outside.go", Group: 0},
			{Path: "/usr/local/go/src/fmt/print.go", External: true, Group: 1},
			{Path: "/etc/remote-missing-external.go", External: true, Group: 1}, // Valid POSIX external path missing on remote -> pruned via StatExternal.
			{Path: filepath.ToSlash(localShadow), External: true, Group: 1},     // Exists locally, NOT on remote -> must be pruned without hitting local disk!
		},
		Active: [2]int{1, 4},
	}
	if err := Save(dir, saved); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadWorkspace(dir, ws)
	if err != nil {
		t.Fatal(err)
	}
	wantTabs := []Tab{
		{Path: remoteRoot + "/main.go", Group: 0, Pinned: true},
		{Path: "/usr/local/go/src/fmt/print.go", External: true, Group: 1},
	}
	if !reflect.DeepEqual(loaded.Tabs, wantTabs) || loaded.Active != [2]int{0, 1} {
		t.Fatalf("LoadWorkspace remote = (tabs=%+v, active=%v), want (tabs=%+v, active=[0 1])", loaded.Tabs, loaded.Active, wantTabs)
	}
	wantExtCalls := 3
	if runtime.GOOS == "windows" {
		// On Windows, filepath.ToSlash(localShadow) is "C:/..." which POSIXStyle rejects before calling StatExternal.
		wantExtCalls = 2
	}
	if backend.statBatchCalls != 1 || backend.statExtCalls != wantExtCalls {
		t.Fatalf("backend calls = (statBatch=%d, statExt=%d), want (1, %d)", backend.statBatchCalls, backend.statExtCalls, wantExtCalls)
	}

	// Local LoadWorkspace also works via StatBatch (pruning missing/dir/outside-link tabs).
	localDir := t.TempDir()
	localKeep := filepath.Join(localDir, "keep.go")
	writeSessionFixture(t, localKeep, "package main")
	if err := os.Mkdir(filepath.Join(localDir, "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	localWS, err := workspace.Open(localDir, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer localWS.Close()
	if err := Save(dir, State{
		Version: stateVersion,
		Root:    localWS.ID(),
		Tabs: []Tab{
			{Path: filepath.Join(localWS.Root(), "keep.go"), Group: 0},
			{Path: filepath.Join(localWS.Root(), "folder"), Group: 0},
			{Path: filepath.Join(localWS.Root(), "missing.go"), Group: 0},
		},
		Active: [2]int{0, -1},
	}); err != nil {
		t.Fatal(err)
	}
	localLoaded, err := LoadWorkspace(dir, localWS)
	if err != nil || len(localLoaded.Tabs) != 1 || localLoaded.Tabs[0].Path != filepath.Join(localWS.Root(), "keep.go") {
		t.Fatalf("LoadWorkspace local = (%+v, %v)", localLoaded.Tabs, err)
	}
}

func TestDraftsRemoteSSHAndPOSIXPaths(t *testing.T) {
	dir := t.TempDir()
	const uriUpper = "ssh://DEV-BOX/remote-only/alice/repo/"
	const uriCanon = "ssh://dev-box/remote-only/alice/repo"
	const remoteRoot = "/remote-only/alice/repo"

	ws, err := workspace.OpenRemote(uriCanon, remoteRoot, fsutil.POSIXStyle(), &fakeSessionRemoteBackend{}, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	// Both case variants and POSIX backslash filename must be valid and distinct.
	snap := DraftSnapshot{
		Sequence: 1,
		Drafts: []Draft{
			{Path: remoteRoot + "/Main.go", Text: "upper", Encoding: document.UTF8, EOL: document.LF},
			{Path: remoteRoot + "/main.go", Text: "lower", Encoding: document.UTF8, EOL: document.LF},
			{Path: remoteRoot + `/dir\file.txt`, Text: "backslash", Encoding: document.UTF8, EOL: document.LF},
			{Untitled: 1, Text: "untitled"},
		},
	}
	if err := SaveWorkspaceDrafts(dir, ws, snap); err != nil {
		t.Fatal(err)
	}
	// Host-case variant URI accesses the exact same canonical draft store.
	loaded, err := LoadDrafts(dir, uriUpper)
	if err != nil || !reflect.DeepEqual(loaded, snap) {
		t.Fatalf("LoadDrafts(uriUpper) = (%+v, %v), want %+v", loaded, err, snap)
	}
	loadedWS, err := LoadWorkspaceDrafts(dir, ws)
	if err != nil || !reflect.DeepEqual(loadedWS, snap) {
		t.Fatalf("LoadWorkspaceDrafts = (%+v, %v), want %+v", loadedWS, err, snap)
	}

	// Ownership lock excludes concurrent writers on SSH workspace.
	owner, err := ClaimWorkspaceDrafts(dir, ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveDrafts(dir, uriUpper, DraftSnapshot{Sequence: 2}); !errors.Is(err, ErrDraftsInUse) {
		t.Fatalf("concurrent SaveDrafts on SSH workspace = %v, want ErrDraftsInUse", err)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}

	// Reject invalid draft paths for POSIX workspace (uncleaned, relative, Windows drive).
	for _, bad := range []string{"relative/main.go", "/remote-only/alice/repo/../x.go", `C:\repo\main.go`} {
		if err := SaveWorkspaceDrafts(dir, ws, DraftSnapshot{
			Sequence: 2,
			Drafts:   []Draft{{Path: bad, Text: "bad"}},
		}); err == nil {
			t.Errorf("SaveWorkspaceDrafts accepted invalid POSIX draft path %q", bad)
		}
	}
	if _, err := LoadDrafts(dir, "ssh:///malformed"); err == nil {
		t.Fatal("LoadDrafts accepted malformed SSH URI")
	}
}

func TestRemoteWorkspaceTrustPersistsAndRevokes(t *testing.T) {
	dir := t.TempDir()
	const uriUpper = "ssh://DEV-BOX/remote-only/alice/Repo/"
	const uriCanon = "ssh://dev-box/remote-only/alice/Repo"
	const uriLower = "ssh://dev-box/remote-only/alice/repo"
	const uriOtherHost = "ssh://other-box/remote-only/alice/Repo"

	remoteID := gitx.WorkspaceIdentity{
		Workspace: gitx.DirectoryIdentity{Path: "/remote-only/alice/Repo", File: [2]uint64{10, 200}},
		Worktree:  gitx.DirectoryIdentity{Path: "/remote-only/alice/Repo", File: [2]uint64{10, 200}},
		GitDir:    gitx.DirectoryIdentity{Path: "/remote-only/alice/Repo/.git", File: [2]uint64{10, 201}},
		CommonDir: gitx.DirectoryIdentity{Path: "/remote-only/alice/Repo/.git", File: [2]uint64{10, 201}},
	}

	if trusted, err := LoadRemoteWorkspaceTrust(dir, uriCanon, remoteID); err != nil || trusted {
		t.Fatalf("initial remote trust = (%v, %v), want (false, nil)", trusted, err)
	}
	if err := SaveRemoteWorkspaceTrust(dir, uriUpper, remoteID); err != nil {
		t.Fatal(err)
	}
	if trusted, err := LoadRemoteWorkspaceTrust(dir, uriCanon, remoteID); err != nil || !trusted {
		t.Fatalf("reopened remote trust = (%v, %v), want (true, nil)", trusted, err)
	}

	// Case-different POSIX path or different host must NOT match.
	if trusted, err := LoadRemoteWorkspaceTrust(dir, uriLower, remoteID); err != nil || trusted {
		t.Fatalf("different POSIX path case trusted = (%v, %v), want (false, nil)", trusted, err)
	}
	if trusted, err := LoadRemoteWorkspaceTrust(dir, uriOtherHost, remoteID); err != nil || trusted {
		t.Fatalf("different SSH authority trusted = (%v, %v), want (false, nil)", trusted, err)
	}

	// Remounting the remote volume or creating the repository anew inside the
	// trusted folder keeps trust; Git metadata from elsewhere invalidates it.
	keptID := remoteID
	keptID.Workspace.File[0], keptID.Worktree.File[0] = 11, 11
	keptID.GitDir.File, keptID.CommonDir.File = [2]uint64{11, 999}, [2]uint64{11, 999}
	if trusted, err := LoadRemoteWorkspaceTrust(dir, uriCanon, keptID); err != nil || !trusted {
		t.Fatalf("remounted remote folder trusted = (%v, %v), want (true, nil)", trusted, err)
	}
	changedID := remoteID
	changedID.GitDir = gitx.DirectoryIdentity{Path: "/remote-only/alice/other/.git", File: [2]uint64{10, 999}}
	if trusted, err := LoadRemoteWorkspaceTrust(dir, uriCanon, changedID); err != nil || trusted {
		t.Fatalf("changed remote Git identity trusted = (%v, %v), want (false, nil)", trusted, err)
	}

	// Revoke clears remote trust.
	if err := RevokeWorkspaceTrust(dir, uriUpper); err != nil {
		t.Fatal(err)
	}
	if trusted, err := LoadRemoteWorkspaceTrust(dir, uriCanon, remoteID); err != nil || trusted {
		t.Fatalf("revoked remote trust = (%v, %v), want (false, nil)", trusted, err)
	}

	// Invalid inputs fail explicitly.
	if err := SaveRemoteWorkspaceTrust(dir, "ssh:///bad", remoteID); err == nil {
		t.Fatal("SaveRemoteWorkspaceTrust accepted invalid URI")
	}
	if err := SaveRemoteWorkspaceTrust(dir, uriCanon, gitx.WorkspaceIdentity{Workspace: gitx.DirectoryIdentity{Path: "relative"}}); err == nil {
		t.Fatal("SaveRemoteWorkspaceTrust accepted relative workspace path")
	}
}
