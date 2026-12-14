package gitx

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"sync"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
)

type fakeRemoteBackend struct {
	mu          sync.Mutex
	version     string
	versionErr  error
	identities  map[string]WorkspaceIdentity
	discovery   Discovery
	discoverErr error
	files       map[string][]byte
	dirs        map[string]bool
	resolved    map[string]string
	runHandler  func(ctx context.Context, cmd RemoteCommand) (RemoteCommandResult, error)
	commands    []RemoteCommand
}

func (f *fakeRemoteBackend) Version(_ context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.version, f.versionErr
}

func (f *fakeRemoteBackend) InspectWorkspace(_ context.Context, workspacePath string) (WorkspaceIdentity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.identities[workspacePath]
	if !ok {
		return WorkspaceIdentity{}, fs.ErrNotExist
	}
	return id, nil
}

func (f *fakeRemoteBackend) DiscoverRepositories(_ context.Context, _ WorkspaceIdentity, _ DiscoverOptions) (Discovery, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.discoverErr != nil {
		return Discovery{}, f.discoverErr
	}
	out := f.discovery
	out.Repos = append([]DiscoveredRepo(nil), f.discovery.Repos...)
	return out, nil
}

func (f *fakeRemoteBackend) RunCommand(ctx context.Context, cmd RemoteCommand) (RemoteCommandResult, error) {
	f.mu.Lock()
	f.commands = append(f.commands, cmd)
	handler := f.runHandler
	f.mu.Unlock()
	if handler != nil {
		return handler(ctx, cmd)
	}
	return RemoteCommandResult{}, nil
}

func (f *fakeRemoteBackend) ReadFile(_ context.Context, p string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.files[p]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return append([]byte(nil), data...), nil
}

func (f *fakeRemoteBackend) Stat(_ context.Context, p string) (RemoteStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dirs[p] {
		return RemoteStat{Exists: true, IsDir: true}, nil
	}
	if data, ok := f.files[p]; ok {
		return RemoteStat{Exists: true, IsRegular: true, Size: int64(len(data))}, nil
	}
	return RemoteStat{}, fs.ErrNotExist
}

func (f *fakeRemoteBackend) ResolvePath(_ context.Context, p string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.resolved[p]; ok {
		return r, nil
	}
	return fsutil.POSIXStyle().Clean(p), nil
}

func TestDetectRemoteContext(t *testing.T) {
	ctx := context.Background()

	t.Run("valid full version string", func(t *testing.T) {
		b := &fakeRemoteBackend{version: "git version 2.45.2"}
		g, err := DetectRemoteContext(ctx, "dev@linux-box", b)
		if err != nil {
			t.Fatalf("DetectRemoteContext: %v", err)
		}
		if !g.IsRemote() {
			t.Fatal("expected IsRemote() == true")
		}
		if g.RemoteAuthority() != "dev@linux-box" {
			t.Fatalf("RemoteAuthority() = %q, want %q", g.RemoteAuthority(), "dev@linux-box")
		}
		if g.Remote() != b {
			t.Fatal("Remote() mismatch")
		}
		if g.Version != "2.45.2" {
			t.Fatalf("Version = %q, want 2.45.2", g.Version)
		}
	})

	t.Run("bare version number", func(t *testing.T) {
		b := &fakeRemoteBackend{version: "2.43.0"}
		g, err := DetectRemoteContext(ctx, "host", b)
		if err != nil {
			t.Fatalf("DetectRemoteContext: %v", err)
		}
		if g.Version != "2.43.0" {
			t.Fatalf("Version = %q, want 2.43.0", g.Version)
		}
	})

	t.Run("too old", func(t *testing.T) {
		b := &fakeRemoteBackend{version: "git version 2.20.0"}
		_, err := DetectRemoteContext(ctx, "host", b)
		if !errors.Is(err, ErrGitTooOld) {
			t.Fatalf("err = %v, want ErrGitTooOld", err)
		}
	})

	t.Run("missing git", func(t *testing.T) {
		b := &fakeRemoteBackend{versionErr: fs.ErrNotExist}
		_, err := DetectRemoteContext(ctx, "host", b)
		if !errors.Is(err, ErrGitMissing) {
			t.Fatalf("err = %v, want ErrGitMissing", err)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		if _, err := DetectRemoteContext(ctx, "host", nil); err == nil {
			t.Fatal("expected error for nil backend")
		}
		if _, err := DetectRemoteContext(ctx, "", &fakeRemoteBackend{version: "2.45.0"}); err == nil {
			t.Fatal("expected error for empty authority")
		}
	})
}

func TestWorkspaceIdentityRemoteJSONAndValidate(t *testing.T) {
	local := WorkspaceIdentity{
		Workspace: DirectoryIdentity{Path: "/tmp/local", File: [2]uint64{1, 2}},
	}
	rawLocal, err := json.Marshal(local)
	if err != nil {
		t.Fatalf("marshal local: %v", err)
	}
	if strings.Contains(string(rawLocal), "RemoteAuthority") {
		t.Fatalf("local JSON unexpectedly contains RemoteAuthority: %s", rawLocal)
	}
	if local.IsRemote() {
		t.Fatal("local identity should not report IsRemote()")
	}

	remote := WorkspaceIdentity{
		Workspace:       DirectoryIdentity{Path: "/remote-only/nonexistent/repo", File: [2]uint64{10, 20}},
		Worktree:        DirectoryIdentity{Path: "/remote-only/nonexistent/repo", File: [2]uint64{10, 20}},
		GitDir:          DirectoryIdentity{Path: "/remote-only/nonexistent/repo/.git", File: [2]uint64{10, 21}},
		CommonDir:       DirectoryIdentity{Path: "/remote-only/nonexistent/repo/.git", File: [2]uint64{10, 21}},
		RemoteAuthority: "alice@prod.example:2222",
	}
	rawRemote, err := json.Marshal(remote)
	if err != nil {
		t.Fatalf("marshal remote: %v", err)
	}
	if !strings.Contains(string(rawRemote), `"RemoteAuthority":"alice@prod.example:2222"`) {
		t.Fatalf("remote JSON missing RemoteAuthority: %s", rawRemote)
	}
	var decoded WorkspaceIdentity
	if err := json.Unmarshal(rawRemote, &decoded); err != nil {
		t.Fatalf("unmarshal remote: %v", err)
	}
	if decoded != remote {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", decoded, remote)
	}
	if !decoded.IsRemote() {
		t.Fatal("decoded remote identity should report IsRemote()")
	}
	// Validate must not touch local filesystem for remote identities.
	if err := decoded.Validate(); err != nil {
		t.Fatalf("remote Validate() failed on virtual POSIX path: %v", err)
	}
	badRemote := decoded
	badRemote.Workspace.Path = "relative/path"
	if err := badRemote.Validate(); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("relative remote Validate() = %v, want ErrWorkspaceChanged", err)
	}
}

func TestRemoteGitOpenStatusCommitOperationAndPaths(t *testing.T) {
	ctx := context.Background()
	const (
		authority = "dev@remote-linux"
		wsPath    = "/remote-only/nonexistent/project"
		gitDir    = "/remote-only/nonexistent/project/.git"
	)
	identity := WorkspaceIdentity{
		Workspace:       DirectoryIdentity{Path: wsPath, File: [2]uint64{7, 100}},
		Worktree:        DirectoryIdentity{Path: wsPath, File: [2]uint64{7, 100}},
		GitDir:          DirectoryIdentity{Path: gitDir, File: [2]uint64{7, 101}},
		CommonDir:       DirectoryIdentity{Path: gitDir, File: [2]uint64{7, 101}},
		RemoteAuthority: authority,
	}

	var failIdentityCommit bool
	backend := &fakeRemoteBackend{
		version: "git version 2.46.0",
		identities: map[string]WorkspaceIdentity{
			wsPath: {
				// Leave RemoteAuthority blank to verify Git.InspectWorkspace fills it.
				Workspace: identity.Workspace,
				Worktree:  identity.Worktree,
				GitDir:    identity.GitDir,
				CommonDir: identity.CommonDir,
			},
		},
		discovery: Discovery{
			Repos: []DiscoveredRepo{
				{
					Kind:     RepoEnclosing,
					Root:     wsPath,
					Rel:      ".",
					Identity: WorkspaceIdentity{Workspace: identity.Workspace, Worktree: identity.Worktree, GitDir: identity.GitDir, CommonDir: identity.CommonDir},
				},
			},
		},
		files: map[string][]byte{
			gitDir + "/MERGE_HEAD":  []byte("0123456789abcdef0123456789abcdef01234567\n"),
			gitDir + "/MERGE_MSG":   []byte("Merge branch 'feature' into main\n"),
			wsPath + "/src/main.go": []byte("package main\n// worktree\n"),
		},
		dirs: map[string]bool{
			wsPath: true,
			gitDir: true,
		},
	}

	backend.runHandler = func(_ context.Context, cmd RemoteCommand) (RemoteCommandResult, error) {
		args := strings.Join(cmd.Args, " ")
		switch {
		case strings.Contains(args, "rev-parse --is-inside-work-tree"):
			return RemoteCommandResult{Stdout: []byte("true\n")}, nil
		case strings.Contains(args, "status --porcelain=v2"):
			out := "# branch.oid 0123456789abcdef0123456789abcdef01234567\x00# branch.head main\x001 M. N... 100644 100644 100644 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb src/main.go\x00"
			return RemoteCommandResult{Stdout: []byte(out)}, nil
		case strings.Contains(args, "rev-parse --verify --quiet HEAD"):
			return RemoteCommandResult{Stdout: []byte("0123456789abcdef0123456789abcdef01234567\n")}, nil
		case strings.Contains(args, "rev-parse --short "):
			return RemoteCommandResult{Stdout: []byte("0123456\n")}, nil
		case strings.Contains(args, "ls-files --stage -z"):
			return RemoteCommandResult{Stdout: []byte("100644 bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb 0\tsrc/main.go\x00")}, nil
		case strings.Contains(args, "ls-tree -z --full-tree"):
			return RemoteCommandResult{Stdout: []byte("100644 blob aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\tsrc/main.go\x00")}, nil
		case strings.Contains(args, "cat-file blob aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"):
			return RemoteCommandResult{Stdout: []byte("package main\n// head\n")}, nil
		case strings.Contains(args, "cat-file blob bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"):
			return RemoteCommandResult{Stdout: []byte("package main\n// index\n")}, nil
		case strings.Contains(args, "ls-files -co --exclude-standard -z"):
			return RemoteCommandResult{Stdout: []byte("src/main.go\x00README.md\x00")}, nil
		case strings.Contains(args, "commit -F -"):
			if failIdentityCommit {
				return RemoteCommandResult{
					ExitCode: 128,
					Stderr:   []byte("Author identity unknown\n\n*** Please tell me who you are.\n\nRun\n"),
				}, nil
			}
			return RemoteCommandResult{Stdout: []byte("[main 1234567] test\n")}, nil
		case strings.Contains(args, "symbolic-ref -q HEAD"):
			return RemoteCommandResult{Stdout: []byte("refs/heads/main\n")}, nil
		case strings.Contains(args, "branch -d -- feature"):
			return RemoteCommandResult{
				ExitCode: 1,
				Stderr:   []byte("error: the branch 'feature' is not fully merged.\n"),
			}, nil
		default:
			return RemoteCommandResult{ExitCode: 2, Stderr: []byte("unexpected test git command: " + args)}, nil
		}
	}

	g, err := DetectRemoteContext(ctx, authority, backend)
	if err != nil {
		t.Fatalf("DetectRemoteContext: %v", err)
	}

	// InspectWorkspace fills RemoteAuthority automatically.
	gotID, err := g.InspectWorkspace(ctx, wsPath)
	if err != nil {
		t.Fatalf("InspectWorkspace: %v", err)
	}
	if gotID != identity {
		t.Fatalf("InspectWorkspace = %+v, want %+v", gotID, identity)
	}

	// DiscoverRepositories delegates without local OS calls and sets RemoteAuthority.
	disc, err := g.DiscoverRepositories(ctx, gotID, DiscoverOptions{MaxDepth: 2})
	if err != nil {
		t.Fatalf("DiscoverRepositories: %v", err)
	}
	if len(disc.Repos) != 1 || disc.Repos[0].Identity.RemoteAuthority != authority {
		t.Fatalf("DiscoverRepositories = %+v, want 1 repo with authority %q", disc.Repos, authority)
	}

	// OpenTrusted on virtual nonexistent remote POSIX path.
	repo, err := g.OpenTrusted(ctx, gotID)
	if err != nil {
		t.Fatalf("OpenTrusted: %v", err)
	}
	if !repo.IsRemote() {
		t.Fatal("expected repo.IsRemote() == true")
	}
	if repo.Style() != fsutil.POSIXStyle() {
		t.Fatalf("repo.Style() = %v, want POSIXStyle", repo.Style())
	}

	// Status + remote Operation detection (MERGE_HEAD / MERGE_MSG) with zero local os.OpenRoot.
	st, err := repo.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Branch != "main" || len(st.Files) != 1 || st.Files[0].Path != "src/main.go" {
		t.Fatalf("unexpected Status: %+v", st)
	}
	if !st.Merging || st.Operation.Kind != OpMerge {
		t.Fatalf("expected OpMerge in progress, got merging=%v op=%+v", st.Merging, st.Operation)
	}
	if st.Operation.Message != "Merge branch 'feature' into main\n" || st.Operation.Head != "feature" {
		t.Fatalf("Operation = %+v, want merge message + Head=feature", st.Operation)
	}

	// Commit success and ErrNoIdentity classification from RemoteExitError.
	if err := repo.Commit(ctx, "hello remote", CommitOptions{}); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	failIdentityCommit = true
	if err := repo.Commit(ctx, "hello remote", CommitOptions{}); !errors.Is(err, ErrNoIdentity) {
		t.Fatalf("Commit without identity = %v, want ErrNoIdentity", err)
	}

	// DeleteBranch ErrNotMerged classification from RemoteExitError.
	if err := repo.DeleteBranch(ctx, "feature", false); !errors.Is(err, ErrNotMerged) {
		t.Fatalf("DeleteBranch = %v, want ErrNotMerged", err)
	}

	// FileVersions reads HEAD + Index via git and Worktree via RemoteBackend without os.OpenRoot.
	versions, err := repo.FileVersions(ctx, "src/main.go")
	if err != nil {
		t.Fatalf("FileVersions: %v", err)
	}
	if !versions.InHead || string(versions.Head) != "package main\n// head\n" {
		t.Fatalf("unexpected Head version: %+v", versions)
	}
	if !versions.InIndex || string(versions.Index) != "package main\n// index\n" {
		t.Fatalf("unexpected Index version: %+v", versions)
	}
	if !versions.InWorktree || string(versions.Worktree) != "package main\n// worktree\n" {
		t.Fatalf("unexpected Worktree version: %+v", versions)
	}

	// ListWorkspaceFiles runs through remote backend.
	listed, err := g.ListWorkspaceFiles(ctx, gotID)
	if err != nil {
		t.Fatalf("ListWorkspaceFiles: %v", err)
	}
	if string(listed) != "src/main.go\x00README.md\x00" {
		t.Fatalf("ListWorkspaceFiles = %q", listed)
	}

	// Repo.Rel & Repo.Abs use POSIXStyle (case-sensitive, no local EvalSymlinks/os.Stat).
	if relRoot, err := repo.Rel(wsPath); err != nil || relRoot != "." {
		t.Fatalf("Rel(root) = (%q, %v), want (., nil)", relRoot, err)
	}
	relUpper, err := repo.Rel(wsPath + "/src/Main.go")
	if err != nil || relUpper != "src/Main.go" {
		t.Fatalf("Rel(upper) = (%q, %v), want (src/Main.go, nil)", relUpper, err)
	}
	relLower, err := repo.Rel(wsPath + "/src/main.go")
	if err != nil || relLower != "src/main.go" {
		t.Fatalf("Rel(lower) = (%q, %v), want (src/main.go, nil)", relLower, err)
	}
	for _, outside := range []string{
		"/remote-only/other/file.go",
		wsPath + "-other/file.go",
		wsPath + "/../outside",
		"src/main.go",
	} {
		if _, err := repo.Rel(outside); !errors.Is(err, ErrOutsideRepo) {
			t.Fatalf("Rel(%q) = %v, want ErrOutsideRepo", outside, err)
		}
	}
	abs, err := repo.Abs("src/main.go")
	if err != nil || abs != wsPath+"/src/main.go" {
		t.Fatalf("Abs(src/main.go) = (%q, %v)", abs, err)
	}
	for _, badRel := range []string{"../escape", ".git/config", `src\bad`} {
		if _, err := repo.Abs(badRel); !errors.Is(err, ErrOutsideRepo) {
			t.Fatalf("Abs(%q) = %v, want ErrOutsideRepo", badRel, err)
		}
	}

	// ValidateIdentity detects remote drift and authority mismatch.
	wrongAuthority := gotID
	wrongAuthority.RemoteAuthority = "other@host"
	if err := g.ValidateIdentity(ctx, wrongAuthority); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("ValidateIdentity(wrong authority) = %v, want ErrWorkspaceChanged", err)
	}
	backend.mu.Lock()
	backend.identities[wsPath] = WorkspaceIdentity{
		Workspace: DirectoryIdentity{Path: wsPath, File: [2]uint64{99, 999}},
	}
	backend.mu.Unlock()
	if err := g.ValidateIdentity(ctx, gotID); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("ValidateIdentity(drifted) = %v, want ErrWorkspaceChanged", err)
	}
}

func TestRemoteGitInitTrusted(t *testing.T) {
	ctx := context.Background()
	const (
		authority = "dev@remote-linux"
		wsPath    = "/remote-only/new-repo"
		gitDir    = "/remote-only/new-repo/.git"
	)
	wsDir := DirectoryIdentity{Path: wsPath, File: [2]uint64{3, 42}}
	before := WorkspaceIdentity{
		Workspace:       wsDir,
		RemoteAuthority: authority,
	}
	after := WorkspaceIdentity{
		Workspace:       wsDir,
		Worktree:        wsDir,
		GitDir:          DirectoryIdentity{Path: gitDir, File: [2]uint64{3, 43}},
		CommonDir:       DirectoryIdentity{Path: gitDir, File: [2]uint64{3, 43}},
		RemoteAuthority: authority,
	}

	backend := &fakeRemoteBackend{
		version: "git version 2.46.0",
		identities: map[string]WorkspaceIdentity{
			wsPath: before,
		},
	}
	backend.runHandler = func(_ context.Context, cmd RemoteCommand) (RemoteCommandResult, error) {
		if strings.Contains(strings.Join(cmd.Args, " "), "init -- .") {
			backend.mu.Lock()
			backend.identities[wsPath] = after
			backend.mu.Unlock()
		}
		return RemoteCommandResult{}, nil
	}

	g, err := DetectRemoteContext(ctx, authority, backend)
	if err != nil {
		t.Fatalf("DetectRemoteContext: %v", err)
	}
	got, err := g.InitTrusted(ctx, before)
	if err != nil {
		t.Fatalf("InitTrusted: %v", err)
	}
	if got != after {
		t.Fatalf("InitTrusted = %+v, want %+v", got, after)
	}
}

type fakeRemoteTempBackend struct {
	*fakeRemoteBackend
	removed []string
}

func (f *fakeRemoteTempBackend) WriteTemp(_ context.Context, dir, pattern string, data []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := fsutil.POSIXStyle().Join(dir, pattern)
	if f.files == nil {
		f.files = make(map[string][]byte)
	}
	f.files[p] = append([]byte(nil), data...)
	return p, nil
}

func (f *fakeRemoteTempBackend) Remove(_ context.Context, p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, p)
	delete(f.files, p)
	return nil
}

func TestRemoteGitCommitTemplate(t *testing.T) {
	ctx := context.Background()
	const (
		authority = "dev@remote-linux"
		wsPath    = "/remote-only/template-repo"
		gitDir    = "/remote-only/template-repo/.git"
	)
	identity := WorkspaceIdentity{
		Workspace:       DirectoryIdentity{Path: wsPath, File: [2]uint64{11, 1}},
		Worktree:        DirectoryIdentity{Path: wsPath, File: [2]uint64{11, 1}},
		GitDir:          DirectoryIdentity{Path: gitDir, File: [2]uint64{11, 2}},
		CommonDir:       DirectoryIdentity{Path: gitDir, File: [2]uint64{11, 2}},
		RemoteAuthority: authority,
	}

	templateCfg := ".gitmessage"
	backend := &fakeRemoteBackend{
		version:    "git version 2.46.0",
		identities: map[string]WorkspaceIdentity{wsPath: identity},
		files: map[string][]byte{
			wsPath + "/.gitmessage":       []byte("# comment\nfeat: remote\n# another\nbody\n"),
			"/remote-only/shared/tpl.txt": []byte("; ignored\nfix: abs\n"),
		},
	}
	commentChar := "#"
	backend.runHandler = func(_ context.Context, cmd RemoteCommand) (RemoteCommandResult, error) {
		args := strings.Join(cmd.Args, " ")
		switch {
		case strings.Contains(args, "rev-parse --is-inside-work-tree"):
			return RemoteCommandResult{Stdout: []byte("true\n")}, nil
		case strings.Contains(args, "commit.template"):
			return RemoteCommandResult{Stdout: []byte(templateCfg + "\x00")}, nil
		case strings.Contains(args, "core.commentchar"):
			return RemoteCommandResult{Stdout: []byte(commentChar + "\x00")}, nil
		default:
			return RemoteCommandResult{ExitCode: 2, Stderr: []byte("unexpected: " + args)}, nil
		}
	}

	g, err := DetectRemoteContext(ctx, authority, backend)
	if err != nil {
		t.Fatalf("DetectRemoteContext: %v", err)
	}
	repo, err := g.OpenTrusted(ctx, identity)
	if err != nil {
		t.Fatalf("OpenTrusted: %v", err)
	}

	// Relative template path resolved under remote r.root.
	got, err := repo.CommitTemplate(ctx)
	if err != nil {
		t.Fatalf("CommitTemplate(relative): %v", err)
	}
	if got != "feat: remote\nbody\n" {
		t.Fatalf("CommitTemplate(relative) = %q, want %q", got, "feat: remote\nbody\n")
	}

	// Absolute POSIX template path with custom commentChar.
	templateCfg = "/remote-only/shared/tpl.txt"
	commentChar = ";"
	got, err = repo.CommitTemplate(ctx)
	if err != nil {
		t.Fatalf("CommitTemplate(abs): %v", err)
	}
	if got != "fix: abs\n" {
		t.Fatalf("CommitTemplate(abs) = %q, want %q", got, "fix: abs\n")
	}

	// Missing template returns empty string, nil error.
	templateCfg = "/remote-only/missing.txt"
	got, err = repo.CommitTemplate(ctx)
	if err != nil || got != "" {
		t.Fatalf("CommitTemplate(missing) = (%q, %v), want (\"\", nil)", got, err)
	}
}

func TestRemoteGitSubmodules(t *testing.T) {
	ctx := context.Background()
	const (
		authority = "dev@remote-linux"
		wsPath    = "/remote-only/super-repo"
		gitDir    = "/remote-only/super-repo/.git"
		subDir    = "/remote-only/super-repo/libs/foo"
		subGitDir = "/remote-only/super-repo/.git/modules/libs/foo"
	)
	parentID := WorkspaceIdentity{
		Workspace:       DirectoryIdentity{Path: wsPath, File: [2]uint64{21, 1}},
		Worktree:        DirectoryIdentity{Path: wsPath, File: [2]uint64{21, 1}},
		GitDir:          DirectoryIdentity{Path: gitDir, File: [2]uint64{21, 2}},
		CommonDir:       DirectoryIdentity{Path: gitDir, File: [2]uint64{21, 2}},
		RemoteAuthority: authority,
	}
	subID := WorkspaceIdentity{
		Workspace:       DirectoryIdentity{Path: subDir, File: [2]uint64{21, 3}},
		Worktree:        DirectoryIdentity{Path: subDir, File: [2]uint64{21, 3}},
		GitDir:          DirectoryIdentity{Path: subGitDir, File: [2]uint64{21, 4}},
		CommonDir:       DirectoryIdentity{Path: subGitDir, File: [2]uint64{21, 4}},
		RemoteAuthority: authority,
	}

	backend := &fakeRemoteBackend{
		version: "git version 2.46.0",
		identities: map[string]WorkspaceIdentity{
			wsPath: parentID,
			subDir: subID,
		},
		files: map[string][]byte{},
	}
	backend.runHandler = func(_ context.Context, cmd RemoteCommand) (RemoteCommandResult, error) {
		args := strings.Join(cmd.Args, " ")
		switch {
		case strings.Contains(args, "rev-parse --is-inside-work-tree"):
			return RemoteCommandResult{Stdout: []byte("true\n")}, nil
		case strings.Contains(args, "config --no-includes --file - --null --list"):
			out := "submodule.foo.path\nlibs/foo\x00submodule.foo.url\nhttps://example.com/foo.git\x00submodule.bar.path\nlibs/bar\x00submodule.bar.url\nhttps://example.com/bar.git\x00"
			return RemoteCommandResult{Stdout: []byte(out)}, nil
		case strings.Contains(args, "ls-files --stage -z"):
			out := "160000 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 0\tlibs/foo\x00160000 bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb 0\tlibs/bar\x00"
			return RemoteCommandResult{Stdout: []byte(out)}, nil
		case strings.Contains(args, "rev-parse --verify --quiet HEAD") && cmd.Dir == subDir:
			return RemoteCommandResult{Stdout: []byte("cccccccccccccccccccccccccccccccccccccccc\n")}, nil
		default:
			return RemoteCommandResult{ExitCode: 2, Stderr: []byte("unexpected: " + args)}, nil
		}
	}

	g, err := DetectRemoteContext(ctx, authority, backend)
	if err != nil {
		t.Fatalf("DetectRemoteContext: %v", err)
	}
	repo, err := g.OpenTrusted(ctx, parentID)
	if err != nil {
		t.Fatalf("OpenTrusted: %v", err)
	}

	// Without .gitmodules -> returns nil, nil cleanly with zero local FS calls.
	mods, err := repo.Submodules(ctx)
	if err != nil || mods != nil {
		t.Fatalf("Submodules(no .gitmodules) = (%+v, %v), want (nil, nil)", mods, err)
	}

	// Add .gitmodules and initialized libs/foo/.git (libs/bar remains uninitialized).
	backend.mu.Lock()
	backend.files[wsPath+"/.gitmodules"] = []byte("[submodule \"foo\"]\n\tpath = libs/foo\n")
	backend.files[subDir+"/.git"] = []byte("gitdir: ../../.git/modules/libs/foo\n")
	backend.mu.Unlock()

	mods, err = repo.Submodules(ctx)
	if err != nil {
		t.Fatalf("Submodules: %v", err)
	}
	if len(mods) != 2 {
		t.Fatalf("len(Submodules) = %d, want 2: %+v", len(mods), mods)
	}
	// Sorted by path: libs/bar then libs/foo.
	if mods[0].Path != "libs/bar" || mods[0].Status != SubmoduleUninitialized || mods[0].Checked != "" {
		t.Fatalf("mods[0] = %+v, want libs/bar SubmoduleUninitialized", mods[0])
	}
	if mods[1].Path != "libs/foo" || mods[1].Status != SubmoduleOutOfDate || mods[1].Checked != "cccccccccccccccccccccccccccccccccccccccc" {
		t.Fatalf("mods[1] = %+v, want libs/foo SubmoduleOutOfDate with checked HEAD", mods[1])
	}
}

func TestRemoteGitDiscard(t *testing.T) {
	ctx := context.Background()
	const (
		authority = "dev@remote-linux"
		wsPath    = "/remote-only/discard-repo"
		gitDir    = "/remote-only/discard-repo/.git"
	)
	identity := WorkspaceIdentity{
		Workspace:       DirectoryIdentity{Path: wsPath, File: [2]uint64{31, 1}},
		Worktree:        DirectoryIdentity{Path: wsPath, File: [2]uint64{31, 1}},
		GitDir:          DirectoryIdentity{Path: gitDir, File: [2]uint64{31, 2}},
		CommonDir:       DirectoryIdentity{Path: gitDir, File: [2]uint64{31, 2}},
		RemoteAuthority: authority,
	}

	newBase := func() (*fakeRemoteBackend, *[]string) {
		var ran []string
		b := &fakeRemoteBackend{
			version:    "git version 2.46.0",
			identities: map[string]WorkspaceIdentity{wsPath: identity},
			files: map[string][]byte{
				wsPath + "/src/main.go":   []byte("modified"),
				wsPath + "/added.txt":     []byte("staged new"),
				wsPath + "/untracked.tmp": []byte("scratch"),
			},
		}
		b.runHandler = func(_ context.Context, cmd RemoteCommand) (RemoteCommandResult, error) {
			args := strings.Join(cmd.Args, " ")
			switch {
			case strings.Contains(args, "rev-parse --is-inside-work-tree"):
				return RemoteCommandResult{Stdout: []byte("true\n")}, nil
			case strings.Contains(args, "config --bool --get core.ignorecase"):
				return RemoteCommandResult{ExitCode: 1}, nil
			case strings.Contains(args, "ls-files --stage -z"):
				out := "100644 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 0\tsrc/main.go\x00100644 bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb 0\tadded.txt\x00"
				return RemoteCommandResult{Stdout: []byte(out)}, nil
			case strings.Contains(args, "rev-parse --verify --quiet HEAD"):
				return RemoteCommandResult{Stdout: []byte("0123456789abcdef0123456789abcdef01234567\n")}, nil
			case strings.Contains(args, "ls-tree -rt -z --full-tree"):
				out := "100644 blob aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\tsrc/main.go\x00"
				return RemoteCommandResult{Stdout: []byte(out)}, nil
			case strings.Contains(args, "--literal-pathspecs restore --worktree -- src/main.go"):
				ran = append(ran, "index:src/main.go")
				return RemoteCommandResult{}, nil
			case strings.Contains(args, "--literal-pathspecs restore --worktree --source=HEAD -- added.txt"):
				ran = append(ran, "head:added.txt")
				return RemoteCommandResult{}, nil
			default:
				return RemoteCommandResult{ExitCode: 2, Stderr: []byte("unexpected: " + args)}, nil
			}
		}
		return b, &ran
	}

	// Without RemoteTempWriter: tracked & added-only succeed; untracked returns ErrUnsupported.
	base, ran := newBase()
	g, err := DetectRemoteContext(ctx, authority, base)
	if err != nil {
		t.Fatalf("DetectRemoteContext: %v", err)
	}
	repo, err := g.OpenTrusted(ctx, identity)
	if err != nil {
		t.Fatalf("OpenTrusted: %v", err)
	}
	if _, err := repo.Discard(ctx, "src/main.go", "added.txt"); err != nil {
		t.Fatalf("Discard tracked+added: %v", err)
	}
	if strings.Join(*ran, ",") != "index:src/main.go,head:added.txt" {
		t.Fatalf("unexpected discard commands: %v", *ran)
	}
	if _, err := repo.Discard(ctx, "untracked.tmp"); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("Discard untracked without RemoteTempWriter = %v, want ErrUnsupported", err)
	}

	// With RemoteTempWriter: untracked file is removed via RemoteTempWriter.Remove.
	base2, _ := newBase()
	tempBackend := &fakeRemoteTempBackend{fakeRemoteBackend: base2}
	g2, err := DetectRemoteContext(ctx, authority, tempBackend)
	if err != nil {
		t.Fatalf("DetectRemoteContext(temp): %v", err)
	}
	repo2, err := g2.OpenTrusted(ctx, identity)
	if err != nil {
		t.Fatalf("OpenTrusted(temp): %v", err)
	}
	if _, err := repo2.Discard(ctx, "untracked.tmp"); err != nil {
		t.Fatalf("Discard untracked with RemoteTempWriter: %v", err)
	}
	if len(tempBackend.removed) != 1 || tempBackend.removed[0] != wsPath+"/untracked.tmp" {
		t.Fatalf("removed = %v, want [%s/untracked.tmp]", tempBackend.removed, wsPath)
	}
}

func TestRemoteGitWorktreesLegacyFlags(t *testing.T) {
	ctx := context.Background()
	const (
		authority  = "dev@remote-linux"
		wsPath     = "/remote-only/wt-main"
		gitDir     = "/remote-only/wt-main/.git"
		wtLocked   = "/remote-only/wt-locked"
		wtPrunable = "/remote-only/wt-gone"
	)
	identity := WorkspaceIdentity{
		Workspace:       DirectoryIdentity{Path: wsPath, File: [2]uint64{41, 1}},
		Worktree:        DirectoryIdentity{Path: wsPath, File: [2]uint64{41, 1}},
		GitDir:          DirectoryIdentity{Path: gitDir, File: [2]uint64{41, 2}},
		CommonDir:       DirectoryIdentity{Path: gitDir, File: [2]uint64{41, 2}},
		RemoteAuthority: authority,
	}

	backend := &fakeRemoteBackend{
		// Version < 2.31 triggers legacyWorktreeFlags + readLegacyWorktreeFlags.
		version:    "git version 2.28.0",
		identities: map[string]WorkspaceIdentity{wsPath: identity},
		files: map[string][]byte{
			wtLocked + "/.git":                     []byte("gitdir: " + gitDir + "/worktrees/wt-locked\n"),
			gitDir + "/worktrees/wt-locked/gitdir": []byte(wtLocked + "/.git\n"),
			gitDir + "/worktrees/wt-locked/locked": []byte("held\n"),
			gitDir + "/worktrees/wt-gone/gitdir":   []byte(wtPrunable + "/.git\n"),
		},
	}
	backend.runHandler = func(_ context.Context, cmd RemoteCommand) (RemoteCommandResult, error) {
		args := strings.Join(cmd.Args, " ")
		switch {
		case strings.Contains(args, "rev-parse --is-inside-work-tree"):
			return RemoteCommandResult{Stdout: []byte("true\n")}, nil
		case strings.Contains(args, "worktree list --porcelain"):
			out := strings.Join([]string{
				"worktree " + wsPath,
				"HEAD 0123456789abcdef0123456789abcdef01234567",
				"branch refs/heads/main",
				"",
				"worktree " + wtLocked,
				"HEAD 1111111111111111111111111111111111111111",
				"branch refs/heads/feature",
				"",
				"worktree " + wtPrunable,
				"HEAD 2222222222222222222222222222222222222222",
				"detached",
				"",
			}, "\n")
			return RemoteCommandResult{Stdout: []byte(out)}, nil
		case strings.Contains(args, "worktree prune --dry-run --verbose --expire=now"):
			return RemoteCommandResult{Stdout: []byte("Removing worktrees/wt-gone: gitdir file points to non-existent location\n")}, nil
		default:
			return RemoteCommandResult{ExitCode: 2, Stderr: []byte("unexpected: " + args)}, nil
		}
	}

	g, err := DetectRemoteContext(ctx, authority, backend)
	if err != nil {
		t.Fatalf("DetectRemoteContext: %v", err)
	}
	repo, err := g.OpenTrusted(ctx, identity)
	if err != nil {
		t.Fatalf("OpenTrusted: %v", err)
	}

	trees, err := repo.Worktrees(ctx)
	if err != nil {
		t.Fatalf("Worktrees: %v", err)
	}
	if len(trees) != 3 {
		t.Fatalf("len(trees) = %d, want 3: %+v", len(trees), trees)
	}
	if !trees[0].Main || trees[0].Path != wsPath {
		t.Fatalf("trees[0] = %+v", trees[0])
	}
	if trees[1].Path != wtLocked || !trees[1].Locked || trees[1].Prunable {
		t.Fatalf("trees[1] = %+v, want Locked=true Prunable=false", trees[1])
	}
	if trees[2].Path != wtPrunable || trees[2].Locked || !trees[2].Prunable || !trees[2].Detached {
		t.Fatalf("trees[2] = %+v, want Locked=false Prunable=true Detached=true", trees[2])
	}
}
