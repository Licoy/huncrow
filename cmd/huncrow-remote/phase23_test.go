package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

func runLocalGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestServerGitHandlersAndWatch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	repoDir := t.TempDir()
	runLocalGit(t, repoDir, "init")
	if err := os.WriteFile(filepath.Join(repoDir, "hello.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runLocalGit(t, repoDir, "add", "hello.txt")
	runLocalGit(t, repoDir, "commit", "-m", "initial")

	client, _ := startInProcessServer(t, "")
	client.hello(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	var openRes remoteproto.WorkspaceOpenResult
	if err := client.rpc.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{
		Root: repoDir,
	}, &openRes); err != nil {
		t.Fatalf("workspace/open: %v", err)
	}
	wsID := openRes.WorkspaceID

	// 1. git/version
	var verRes remoteproto.GitVersionResult
	if err := client.rpc.Call(ctx, remoteproto.MethodGitVersion, remoteproto.GitVersionParams{
		WorkspaceID: wsID,
	}, &verRes); err != nil {
		t.Fatalf("git/version: %v", err)
	}
	if verRes.Version == "" || verRes.Path == "" {
		t.Fatalf("unexpected git/version result: %+v", verRes)
	}

	// 2. git/inspectWorkspace
	var inspectRes remoteproto.GitInspectWorkspaceResult
	if err := client.rpc.Call(ctx, remoteproto.MethodGitInspectWorkspace, remoteproto.GitInspectWorkspaceParams{
		WorkspaceID: wsID,
		Path:        openRes.Root,
	}, &inspectRes); err != nil {
		t.Fatalf("git/inspectWorkspace: %v", err)
	}
	if inspectRes.Identity.Worktree.Path != openRes.Root || inspectRes.Identity.GitDir.Path == "" {
		t.Fatalf("unexpected git/inspectWorkspace result: %+v", inspectRes)
	}

	// 3. git/discoverRepositories
	inspectRes.Identity.RemoteAuthority = "dev@test-host"
	var discRes remoteproto.GitDiscoverRepositoriesResult
	if err := client.rpc.Call(ctx, remoteproto.MethodGitDiscoverRepositories, remoteproto.GitDiscoverRepositoriesParams{
		WorkspaceID: wsID,
		Trusted:     inspectRes.Identity,
		Options:     remoteproto.GitDiscoverOptionsDTO{MaxDepth: 2},
	}, &discRes); err != nil {
		t.Fatalf("git/discoverRepositories: %v", err)
	}
	if len(discRes.Repos) != 1 || discRes.Repos[0].Root != openRes.Root || discRes.Repos[0].Identity.RemoteAuthority != "dev@test-host" {
		t.Fatalf("unexpected discover result: %+v", discRes)
	}

	// 4. git/runCommand (success, stdin commit, non-zero exit code, cancel)
	var runRes remoteproto.GitRunCommandResult
	if err := client.rpc.Call(ctx, remoteproto.MethodGitRunCommand, remoteproto.GitRunCommandParams{
		WorkspaceID: wsID,
		Dir:         openRes.Root,
		Args:        []string{"rev-parse", "--is-inside-work-tree"},
	}, &runRes); err != nil {
		t.Fatalf("git/runCommand: %v", err)
	}
	if runRes.ExitCode != 0 || strings.TrimSpace(string(runRes.Stdout)) != "true" {
		t.Fatalf("unexpected rev-parse result: %+v", runRes)
	}

	if err := os.WriteFile(filepath.Join(openRes.Root, "hello.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodGitRunCommand, remoteproto.GitRunCommandParams{
		WorkspaceID: wsID,
		Dir:         openRes.Root,
		Args:        []string{"add", "hello.txt"},
	}, &runRes); err != nil || runRes.ExitCode != 0 {
		t.Fatalf("git add failed: res=%+v err=%v", runRes, err)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodGitRunCommand, remoteproto.GitRunCommandParams{
		WorkspaceID: wsID,
		Dir:         openRes.Root,
		Args:        []string{"commit", "-F", "-"},
		Env: []string{
			"GIT_AUTHOR_NAME=Remote User",
			"GIT_AUTHOR_EMAIL=remote@example.com",
			"GIT_COMMITTER_NAME=Remote User",
			"GIT_COMMITTER_EMAIL=remote@example.com",
		},
		Stdin: []byte("commit from remote stdin\n"),
	}, &runRes); err != nil || runRes.ExitCode != 0 {
		t.Fatalf("git commit via stdin failed: res=%+v err=%v", runRes, err)
	}

	// Non-zero exit code returns ExitCode != 0 with nil RPC error.
	if err := client.rpc.Call(ctx, remoteproto.MethodGitRunCommand, remoteproto.GitRunCommandParams{
		WorkspaceID: wsID,
		Dir:         openRes.Root,
		Args:        []string{"rev-parse", "--verify", "refs/heads/does-not-exist"},
	}, &runRes); err != nil {
		t.Fatalf("expected non-zero exit without RPC error, got %v", err)
	}
	if runRes.ExitCode == 0 {
		t.Fatal("expected non-zero exit code for missing ref")
	}

	// $/cancelRequest cancels an in-flight git/runCommand promptly.
	cancelCtx, cancelSlow := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancelSlow()
	startCancel := time.Now()
	err := client.rpc.Call(cancelCtx, remoteproto.MethodGitRunCommand, remoteproto.GitRunCommandParams{
		WorkspaceID: wsID,
		Dir:         openRes.Root,
		Args:        []string{"-c", "alias.slow=!sleep 10", "slow"},
	}, &runRes)
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) && !errors.Is(err, remoteproto.ErrCanceled) {
		t.Fatalf("expected cancellation error for slow git/runCommand, got %v", err)
	}
	if elapsed := time.Since(startCancel); elapsed > 2*time.Second {
		t.Fatalf("slow git/runCommand cancellation took too long: %v", elapsed)
	}

	// 5. git/readFile, git/stat, git/resolvePath
	var readRes remoteproto.GitReadFileResult
	if err := client.rpc.Call(ctx, remoteproto.MethodGitReadFile, remoteproto.GitReadFileParams{
		WorkspaceID: wsID,
		Path:        filepath.Join(inspectRes.Identity.GitDir.Path, "HEAD"),
	}, &readRes); err != nil {
		t.Fatalf("git/readFile: %v", err)
	}
	if !strings.HasPrefix(string(readRes.Data), "ref: ") {
		t.Fatalf("unexpected HEAD content: %q", readRes.Data)
	}

	var statRes remoteproto.GitStatResult
	if err := client.rpc.Call(ctx, remoteproto.MethodGitStat, remoteproto.GitStatParams{
		WorkspaceID: wsID,
		Path:        filepath.Join(inspectRes.Identity.GitDir.Path, "MERGE_HEAD"),
	}, &statRes); err != nil {
		t.Fatalf("git/stat missing: %v", err)
	}
	if statRes.Exists {
		t.Fatalf("expected MERGE_HEAD not to exist: %+v", statRes)
	}

	var resolveRes remoteproto.GitResolvePathResult
	if err := client.rpc.Call(ctx, remoteproto.MethodGitResolvePath, remoteproto.GitResolvePathParams{
		WorkspaceID: wsID,
		Path:        filepath.Join(repoDir, "nonexistent-child"),
	}, &resolveRes); err != nil {
		t.Fatalf("git/resolvePath: %v", err)
	}
	if resolveRes.Path != filepath.Join(openRes.Root, "nonexistent-child") {
		t.Fatalf("git/resolvePath = %q, want %q", resolveRes.Path, filepath.Join(openRes.Root, "nonexistent-child"))
	}

	// 6. git/writeTemp (0600) + git/remove (temp + workspace file; blocks outside & .git)
	var tmpRes remoteproto.GitWriteTempResult
	if err := client.rpc.Call(ctx, remoteproto.MethodGitWriteTemp, remoteproto.GitWriteTempParams{
		WorkspaceID: wsID,
		Pattern:     "rebase-todo-*",
		Data:        []byte("pick 123456\n"),
	}, &tmpRes); err != nil {
		t.Fatalf("git/writeTemp: %v", err)
	}
	info, err := os.Stat(tmpRes.Path)
	if err != nil {
		t.Fatalf("stat temp file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("temp file perm = %o, want 0600", info.Mode().Perm())
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodGitRemove, remoteproto.GitRemoveParams{
		WorkspaceID: wsID,
		Path:        tmpRes.Path,
	}, nil); err != nil {
		t.Fatalf("git/remove temp: %v", err)
	}
	if _, err := os.Stat(tmpRes.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected temp file removed, err=%v", err)
	}

	untracked := filepath.Join(openRes.Root, "untracked.tmp")
	if err := os.WriteFile(untracked, []byte("bye"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodGitRemove, remoteproto.GitRemoveParams{
		WorkspaceID: wsID,
		Path:        untracked,
	}, nil); err != nil {
		t.Fatalf("git/remove untracked: %v", err)
	}
	// Reject removing inside .git or outside workspace.
	if err := client.rpc.Call(ctx, remoteproto.MethodGitRemove, remoteproto.GitRemoveParams{
		WorkspaceID: wsID,
		Path:        filepath.Join(inspectRes.Identity.GitDir.Path, "HEAD"),
	}, nil); !errors.Is(err, remoteproto.ErrOutsideWorkspace) {
		t.Fatalf("expected ErrOutsideWorkspace removing .git/HEAD, got %v", err)
	}
	outsideFile := filepath.Join(t.TempDir(), "keep.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodGitRemove, remoteproto.GitRemoveParams{
		WorkspaceID: wsID,
		Path:        outsideFile,
	}, nil); !errors.Is(err, remoteproto.ErrOutsideWorkspace) {
		t.Fatalf("expected ErrOutsideWorkspace removing outside file, got %v", err)
	}

	// 7. git/watchStart + git/watchStop (ignores .lock, emits on ref/HEAD changes)
	gitEvents := make(chan remoteproto.GitWatchEventNotification, 8)
	client.rpc.HandleNotification(remoteproto.NotifyGitWatchEvent, func(_ context.Context, raw json.RawMessage) {
		var n remoteproto.GitWatchEventNotification
		if json.Unmarshal(raw, &n) == nil {
			gitEvents <- n
		}
	})
	var gwRes remoteproto.GitWatchStartResult
	if err := client.rpc.Call(ctx, remoteproto.MethodGitWatchStart, remoteproto.GitWatchStartParams{
		WorkspaceID: wsID,
		GitDir:      inspectRes.Identity.GitDir.Path,
	}, &gwRes); err != nil {
		t.Fatalf("git/watchStart: %v", err)
	}
	lockPath := filepath.Join(inspectRes.Identity.GitDir.Path, "index.lock")
	if err := os.WriteFile(lockPath, []byte("lock"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(lockPath)

	refPath := filepath.Join(inspectRes.Identity.GitDir.Path, "refs", "heads", "watch-test")
	if err := os.WriteFile(refPath, []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(4 * time.Second)
	sawRef := false
	for !sawRef {
		select {
		case ev := <-gitEvents:
			for _, p := range ev.Paths {
				if strings.HasSuffix(p, ".lock") {
					t.Fatalf("received ignored .lock event: %+v", ev)
				}
				if strings.Contains(p, "watch-test") {
					sawRef = true
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for git/watchEvent notification")
		}
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodGitWatchStop, remoteproto.GitWatchStopParams{
		WatchID: gwRes.WatchID,
	}, nil); err != nil {
		t.Fatalf("git/watchStop: %v", err)
	}
}

func TestServerLSPHandlers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("huncrow-remote Unix shell/process-group test requires Unix host")
	}
	wsDir := t.TempDir()
	subDir := filepath.Join(wsDir, "backend", "pkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "backend", "go.mod"), []byte("module example.com/b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(t.TempDir(), "stdlib.go")
	if err := os.WriteFile(targetFile, []byte("package stdlib\nfunc Helper() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	binDir := t.TempDir()
	fakeLSP := filepath.Join(binDir, "fake-lsp")
	script := "#!/bin/sh\necho \"lsp-stderr-ready\" >&2\nwhile IFS= read -r line; do\n  echo \"ECHO:$line\"\ndone\n"
	if err := os.WriteFile(fakeLSP, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	client, _ := startInProcessServer(t, "")
	client.hello(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var openRes remoteproto.WorkspaceOpenResult
	if err := client.rpc.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{
		Root: wsDir,
	}, &openRes); err != nil {
		t.Fatalf("workspace/open: %v", err)
	}
	wsID := openRes.WorkspaceID

	// 1. lsp/lookCommand
	var lookRes remoteproto.LSPLookCommandResult
	if err := client.rpc.Call(ctx, remoteproto.MethodLSPLookCommand, remoteproto.LSPLookCommandParams{
		WorkspaceID: wsID,
		Command:     "fake-lsp",
		Env:         []string{"PATH=" + binDir + ":/usr/bin:/bin"},
	}, &lookRes); err != nil {
		t.Fatalf("lsp/lookCommand: %v", err)
	}
	if lookRes.Path != fakeLSP {
		t.Fatalf("lsp/lookCommand = %q, want %q", lookRes.Path, fakeLSP)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodLSPLookCommand, remoteproto.LSPLookCommandParams{
		WorkspaceID: wsID,
		Command:     "definitely-missing-lsp-xyz",
	}, nil); !errors.Is(err, remoteproto.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing lsp, got %v", err)
	}

	// 2. lsp/findServerRoot (file-targeted & workspace-level BFS)
	var rootRes remoteproto.LSPFindServerRootResult
	if err := client.rpc.Call(ctx, remoteproto.MethodLSPFindServerRoot, remoteproto.LSPFindServerRootParams{
		WorkspaceID:   wsID,
		WorkspaceRoot: openRes.Root,
		FilePath:      filepath.Join(openRes.Root, "backend", "pkg", "main.go"),
		Markers:       []string{"go.mod"},
	}, &rootRes); err != nil {
		t.Fatalf("lsp/findServerRoot(file): %v", err)
	}
	wantSubRoot := filepath.Join(openRes.Root, "backend")
	if rootRes.Root != wantSubRoot {
		t.Fatalf("findServerRoot(file) = %q, want %q", rootRes.Root, wantSubRoot)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodLSPFindServerRoot, remoteproto.LSPFindServerRootParams{
		WorkspaceID:   wsID,
		WorkspaceRoot: openRes.Root,
		Markers:       []string{"go.mod"},
	}, &rootRes); err != nil {
		t.Fatalf("lsp/findServerRoot(bfs): %v", err)
	}
	if rootRes.Root != wantSubRoot {
		t.Fatalf("findServerRoot(bfs) = %q, want %q", rootRes.Root, wantSubRoot)
	}

	// 3. lsp/readTargetFile (outside workspace + directory rejection)
	var readTargetRes remoteproto.LSPReadTargetFileResult
	if err := client.rpc.Call(ctx, remoteproto.MethodLSPReadTargetFile, remoteproto.LSPReadTargetFileParams{
		WorkspaceID: wsID,
		Path:        targetFile,
	}, &readTargetRes); err != nil {
		t.Fatalf("lsp/readTargetFile: %v", err)
	}
	if string(readTargetRes.Data) != "package stdlib\nfunc Helper() {}\n" {
		t.Fatalf("unexpected target file data: %q", readTargetRes.Data)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodLSPReadTargetFile, remoteproto.LSPReadTargetFileParams{
		WorkspaceID: wsID,
		Path:        wsDir,
	}, nil); !errors.Is(err, remoteproto.ErrNotRegular) {
		t.Fatalf("expected ErrNotRegular for directory, got %v", err)
	}

	// 4. lsp/start + stream bridge + stderr + lsp/kill + exit notification
	stderrCh := make(chan remoteproto.LSPStderrNotification, 8)
	exitCh := make(chan remoteproto.LSPExitNotification, 4)
	client.rpc.HandleNotification(remoteproto.NotifyLSPStderr, func(_ context.Context, raw json.RawMessage) {
		var n remoteproto.LSPStderrNotification
		if json.Unmarshal(raw, &n) == nil {
			stderrCh <- n
		}
	})
	client.rpc.HandleNotification(remoteproto.NotifyLSPExit, func(_ context.Context, raw json.RawMessage) {
		var n remoteproto.LSPExitNotification
		if json.Unmarshal(raw, &n) == nil {
			exitCh <- n
		}
	})

	st, err := client.mux.OpenStream(ctx)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	var startRes remoteproto.LSPStartResult
	if err := client.rpc.Call(ctx, remoteproto.MethodLSPStart, remoteproto.LSPStartParams{
		WorkspaceID: wsID,
		Language:    "go",
		Command:     "fake-lsp",
		Dir:         wantSubRoot,
		EnvList:     []string{"PATH=" + binDir + ":/usr/bin:/bin"},
		StreamID:    st.ID(),
	}, &startRes); err != nil {
		t.Fatalf("lsp/start: %v", err)
	}
	if startRes.ServerID == "" || startRes.PID <= 0 {
		t.Fatalf("unexpected lsp/start result: %+v", startRes)
	}

	if _, err := io.WriteString(st, "hello-lsp\n"); err != nil {
		t.Fatalf("write stream: %v", err)
	}
	br := bufio.NewReader(st)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read stream: %v", err)
	}
	if line != "ECHO:hello-lsp\n" {
		t.Fatalf("unexpected lsp echo: %q", line)
	}

	select {
	case n := <-stderrCh:
		if n.ServerID != startRes.ServerID || !strings.Contains(n.Data, "lsp-stderr-ready") {
			t.Fatalf("unexpected lsp/stderr: %+v", n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for lsp/stderr")
	}

	if err := client.rpc.Call(ctx, remoteproto.MethodLSPKill, remoteproto.LSPKillParams{
		ServerID: startRes.ServerID,
	}, nil); err != nil {
		t.Fatalf("lsp/kill: %v", err)
	}

	select {
	case ev := <-exitCh:
		if ev.ServerID != startRes.ServerID {
			t.Fatalf("unexpected lsp/exit ServerID: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for lsp/exit")
	}
}

func TestServerFormatHandlers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("huncrow-remote Unix shell/process-group test requires Unix host")
	}
	wsDir := t.TempDir()
	binDir := t.TempDir()

	stdinFmt := filepath.Join(binDir, "fmt-stdin")
	if err := os.WriteFile(stdinFmt, []byte("#!/bin/sh\ntr 'a-z' 'A-Z'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fileFmt := filepath.Join(binDir, "fmt-file")
	if err := os.WriteFile(fileFmt, []byte("#!/bin/sh\ntmp=\"$1.out\"\ntr 'a-z' 'A-Z' < \"$1\" > \"$tmp\"\nmv \"$tmp\" \"$1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	failFmt := filepath.Join(binDir, "fmt-fail")
	if err := os.WriteFile(failFmt, []byte("#!/bin/sh\necho \"syntax boom\" >&2\nexit 7\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	client, _ := startInProcessServer(t, "")
	client.hello(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var openRes remoteproto.WorkspaceOpenResult
	if err := client.rpc.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{
		Root: wsDir,
	}, &openRes); err != nil {
		t.Fatalf("workspace/open: %v", err)
	}
	wsID := openRes.WorkspaceID
	pathEnv := []string{"PATH=" + binDir + ":/usr/bin:/bin"}

	// 1. format/look
	var lookRes remoteproto.FormatLookResult
	if err := client.rpc.Call(ctx, remoteproto.MethodFormatLook, remoteproto.FormatLookParams{
		WorkspaceID: wsID,
		Workspace:   openRes.Root,
		Formatter:   remoteproto.FormatterDTO{Command: []string{"fmt-stdin"}},
		Env:         pathEnv,
	}, &lookRes); err != nil {
		t.Fatalf("format/look: %v", err)
	}
	if lookRes.Path != stdinFmt {
		t.Fatalf("format/look = %q, want %q", lookRes.Path, stdinFmt)
	}

	// 2. format/run stdin mode
	var runRes remoteproto.FormatRunResult
	if err := client.rpc.Call(ctx, remoteproto.MethodFormatRun, remoteproto.FormatRunParams{
		WorkspaceID: wsID,
		Name:        "fmt-stdin",
		Formatter:   &remoteproto.FormatterDTO{Command: []string{"fmt-stdin"}, Input: "stdin"},
		Path:        filepath.Join(openRes.Root, "main.go"),
		Workspace:   openRes.Root,
		Text:        "hello stdin\n",
		EnvList:     pathEnv,
	}, &runRes); err != nil {
		t.Fatalf("format/run(stdin): %v", err)
	}
	if runRes.ExitCode != 0 || runRes.Text != "HELLO STDIN\n" {
		t.Fatalf("unexpected stdin format result: %+v", runRes)
	}

	// 3. format/run file mode (native temp file creation + ${file} + readback)
	if err := client.rpc.Call(ctx, remoteproto.MethodFormatRun, remoteproto.FormatRunParams{
		WorkspaceID: wsID,
		Name:        "fmt-file",
		Formatter:   &remoteproto.FormatterDTO{Command: []string{"fmt-file", "${file}"}, Input: "file"},
		Path:        filepath.Join(openRes.Root, "main.go"),
		Workspace:   openRes.Root,
		Text:        "hello file\n",
		EnvList:     pathEnv,
	}, &runRes); err != nil {
		t.Fatalf("format/run(file): %v", err)
	}
	if runRes.ExitCode != 0 || runRes.Text != "HELLO FILE\n" {
		t.Fatalf("unexpected file format result: %+v", runRes)
	}

	// 4. format/run failure preserves ExitCode & Stderr cleanly.
	if err := client.rpc.Call(ctx, remoteproto.MethodFormatRun, remoteproto.FormatRunParams{
		WorkspaceID: wsID,
		Name:        "fmt-fail",
		Formatter:   &remoteproto.FormatterDTO{Command: []string{"fmt-fail"}},
		Path:        filepath.Join(openRes.Root, "main.go"),
		Workspace:   openRes.Root,
		Text:        "bad\n",
		EnvList:     pathEnv,
	}, &runRes); err != nil {
		t.Fatalf("format/run(fail) returned RPC error: %v", err)
	}
	if runRes.ExitCode != 7 || !strings.Contains(string(runRes.Stderr), "syntax boom") {
		t.Fatalf("unexpected fail format result: %+v", runRes)
	}
}

func TestServerACPHandlers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("huncrow-remote Unix shell/process-group test requires Unix host")
	}
	wsDir := t.TempDir()
	binDir := t.TempDir()
	fakeACP := filepath.Join(binDir, "fake-acp")
	script := "#!/bin/sh\necho \"acp-log\" >&2\nwhile IFS= read -r line; do\n  echo \"ACP:$line\"\ndone\n"
	if err := os.WriteFile(fakeACP, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	client, _ := startInProcessServer(t, "")
	client.hello(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var openRes remoteproto.WorkspaceOpenResult
	if err := client.rpc.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{
		Root: wsDir,
	}, &openRes); err != nil {
		t.Fatalf("workspace/open: %v", err)
	}
	wsID := openRes.WorkspaceID
	pathEnv := []string{"PATH=" + binDir + ":/usr/bin:/bin"}

	var lookRes remoteproto.ACPLookCommandResult
	if err := client.rpc.Call(ctx, remoteproto.MethodACPLookCommand, remoteproto.ACPLookCommandParams{
		WorkspaceID: wsID,
		Command:     "fake-acp",
		Env:         pathEnv,
	}, &lookRes); err != nil {
		t.Fatalf("acp/lookCommand: %v", err)
	}
	if lookRes.Path != fakeACP {
		t.Fatalf("acp/lookCommand = %q, want %q", lookRes.Path, fakeACP)
	}

	stderrCh := make(chan remoteproto.ACPStderrNotification, 8)
	exitCh := make(chan remoteproto.ACPExitNotification, 4)
	client.rpc.HandleNotification(remoteproto.NotifyACPStderr, func(_ context.Context, raw json.RawMessage) {
		var n remoteproto.ACPStderrNotification
		if json.Unmarshal(raw, &n) == nil {
			stderrCh <- n
		}
	})
	client.rpc.HandleNotification(remoteproto.NotifyACPExit, func(_ context.Context, raw json.RawMessage) {
		var n remoteproto.ACPExitNotification
		if json.Unmarshal(raw, &n) == nil {
			exitCh <- n
		}
	})

	st, err := client.mux.OpenStream(ctx)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	var startRes remoteproto.ACPStartResult
	if err := client.rpc.Call(ctx, remoteproto.MethodACPStart, remoteproto.ACPStartParams{
		WorkspaceID: wsID,
		Command:     "fake-acp",
		Dir:         openRes.Root,
		Env:         pathEnv,
		StreamID:    st.ID(),
	}, &startRes); err != nil {
		t.Fatalf("acp/start: %v", err)
	}
	if startRes.ProcessID == "" || startRes.PID <= 0 {
		t.Fatalf("unexpected acp/start result: %+v", startRes)
	}

	if _, err := io.WriteString(st, "{\"jsonrpc\":\"2.0\"}\n"); err != nil {
		t.Fatalf("write acp stream: %v", err)
	}
	br := bufio.NewReader(st)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read acp stream: %v", err)
	}
	if line != "ACP:{\"jsonrpc\":\"2.0\"}\n" {
		t.Fatalf("unexpected acp echo: %q", line)
	}

	select {
	case n := <-stderrCh:
		if n.ProcessID != startRes.ProcessID || !strings.Contains(n.Data, "acp-log") {
			t.Fatalf("unexpected acp/stderr: %+v", n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for acp/stderr")
	}

	if err := client.rpc.Call(ctx, remoteproto.MethodACPKill, remoteproto.ACPKillParams{
		ProcessID: startRes.ProcessID,
	}, nil); err != nil {
		t.Fatalf("acp/kill: %v", err)
	}

	select {
	case ev := <-exitCh:
		if ev.ProcessID != startRes.ProcessID {
			t.Fatalf("unexpected acp/exit: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for acp/exit")
	}
}

func TestServerPortForwardDialAndProcNetParser(t *testing.T) {
	// Live loopback TCP echo server testing bidirectional piping + CloseWrite half-close.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				_, _ = io.Copy(conn, conn)
				if tc, ok := conn.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
			}(c)
		}
	}()

	tcpAddr := ln.Addr().(*net.TCPAddr)
	client, _ := startInProcessServer(t, "")
	client.hello(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	st, err := client.mux.OpenStream(ctx)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	var dialRes remoteproto.PortForwardDialResult
	if err := client.rpc.Call(ctx, remoteproto.MethodPortForwardDial, remoteproto.PortForwardDialParams{
		Port:     uint16(tcpAddr.Port), // Empty Host defaults to 127.0.0.1.
		StreamID: st.ID(),
	}, &dialRes); err != nil {
		t.Fatalf("portForward/dial: %v", err)
	}
	if dialRes.ForwardID == "" {
		t.Fatalf("empty ForwardID: %+v", dialRes)
	}

	payload := "port-forward-ping-1234567890"
	if _, err := io.WriteString(st, payload); err != nil {
		t.Fatalf("write stream: %v", err)
	}
	if err := st.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite: %v", err)
	}
	got, err := io.ReadAll(st)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != payload {
		t.Fatalf("portForward echo = %q, want %q", got, payload)
	}
	_ = st.Close()

	// portForward/listListening succeeds cleanly on all platforms.
	var listRes remoteproto.PortForwardListListeningResult
	if err := client.rpc.Call(ctx, remoteproto.MethodPortForwardListListening, remoteproto.PortForwardListListeningParams{}, &listRes); err != nil {
		t.Fatalf("portForward/listListening: %v", err)
	}

	// Unit test Linux /proc/net/tcp & /proc/net/tcp6 parser.
	tcpSample := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 12345 1",
		"   1: 00000000:0BB8 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 12346 1",
		"   2: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 12347 1",
		"   3: 0100007F:9999 0100007F:1F90 01 00000000:00000000 00:00000000 00000000  1000        0 12348 1",
	}, "\n")
	v4 := parseProcNetTCP([]byte(tcpSample), false)
	wantV4 := []remoteproto.ListeningPortDTO{
		{Host: "0.0.0.0", Port: 3000, Protocol: "tcp"},
		{Host: "127.0.0.1", Port: 8080, Protocol: "tcp"},
	}
	if !slices.Equal(v4, wantV4) {
		t.Fatalf("parseProcNetTCP(v4):\ngot  %+v\nwant %+v", v4, wantV4)
	}

	tcp6Sample := strings.Join([]string{
		"  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 00000000000000000000000001000000:1435 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 20001 1",
		"   1: 0000000000000000FFFF00000100007F:2328 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 20002 1",
		"   2: 00000000000000000000000000000000:0050 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 20003 1",
		"   3: 00000000000000000000000001000000:1436 00000000000000000000000001000000:9999 06 00000000:00000000 00:00000000 00000000  1000        0 20004 1",
	}, "\n")
	v6 := parseProcNetTCP([]byte(tcp6Sample), true)
	wantV6 := []remoteproto.ListeningPortDTO{
		{Host: "::", Port: 80, Protocol: "tcp6"},
		{Host: "::1", Port: 5173, Protocol: "tcp6"},
		{Host: "127.0.0.1", Port: 9000, Protocol: "tcp6"},
	}
	if !slices.Equal(v6, wantV6) {
		t.Fatalf("parseProcNetTCP(v6):\ngot  %+v\nwant %+v", v6, wantV6)
	}
}

func TestServerPhase23RestrictedMode(t *testing.T) {
	wsDir := t.TempDir()
	client, _ := startInProcessServer(t, "")
	client.hello(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var openRes remoteproto.WorkspaceOpenResult
	if err := client.rpc.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{
		Root:       wsDir,
		Restricted: true,
	}, &openRes); err != nil {
		t.Fatalf("workspace/open restricted: %v", err)
	}
	wsID := openRes.WorkspaceID

	// git/inspectWorkspace MUST be allowed even in Restricted mode so client can verify trust identity.
	var inspectRes remoteproto.GitInspectWorkspaceResult
	if err := client.rpc.Call(ctx, remoteproto.MethodGitInspectWorkspace, remoteproto.GitInspectWorkspaceParams{
		WorkspaceID: wsID,
		Path:        openRes.Root,
	}, &inspectRes); err != nil {
		t.Fatalf("git/inspectWorkspace should succeed in Restricted mode, got %v", err)
	}
	if inspectRes.Identity.Workspace.Path != openRes.Root {
		t.Fatalf("unexpected restricted inspect identity: %+v", inspectRes)
	}

	// Privileged Phase 2/3 RPCs MUST be rejected with ErrRestricted.
	restrictedCalls := []struct {
		method string
		params any
	}{
		{remoteproto.MethodGitRunCommand, remoteproto.GitRunCommandParams{WorkspaceID: wsID, Dir: openRes.Root, Args: []string{"status"}}},
		{remoteproto.MethodGitDiscoverRepositories, remoteproto.GitDiscoverRepositoriesParams{WorkspaceID: wsID, Trusted: inspectRes.Identity}},
		{remoteproto.MethodGitWriteTemp, remoteproto.GitWriteTempParams{WorkspaceID: wsID, Data: []byte("x")}},
		{remoteproto.MethodGitRemove, remoteproto.GitRemoveParams{WorkspaceID: wsID, Path: filepath.Join(openRes.Root, "x")}},
		{remoteproto.MethodLSPStart, remoteproto.LSPStartParams{WorkspaceID: wsID, Command: "gopls", StreamID: 1}},
		{remoteproto.MethodFormatLook, remoteproto.FormatLookParams{WorkspaceID: wsID, Formatter: remoteproto.FormatterDTO{Command: []string{"gofmt"}}}},
		{remoteproto.MethodFormatRun, remoteproto.FormatRunParams{WorkspaceID: wsID, Command: "gofmt"}},
		{remoteproto.MethodACPStart, remoteproto.ACPStartParams{WorkspaceID: wsID, Command: "echo", StreamID: 1}},
	}
	for _, tc := range restrictedCalls {
		if err := client.rpc.Call(ctx, tc.method, tc.params, nil); !errors.Is(err, remoteproto.ErrRestricted) {
			t.Fatalf("%s in Restricted mode = %v, want ErrRestricted", tc.method, err)
		}
	}
}

func TestServerGitWriteTempBoundaryAndCleanup(t *testing.T) {
	wsDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wsDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Create symlinks (existing target and dangling target) inside workspace pointing outside allowed roots.
	escapeTarget := "/usr"
	danglingTarget := "/etc/huncrow-nonexistent-escape"
	if runtime.GOOS == "windows" {
		if sysRoot := os.Getenv("SystemRoot"); sysRoot != "" {
			escapeTarget = sysRoot
		} else {
			escapeTarget = filepath.Join(filepath.VolumeName(wsDir)+string(filepath.Separator), "Windows")
		}
		danglingTarget = filepath.Join(filepath.VolumeName(wsDir)+string(filepath.Separator), "huncrow-nonexistent-escape")
	}
	escapeLink := filepath.Join(wsDir, "escape")
	if err := os.Symlink(escapeTarget, escapeLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	danglingLink := filepath.Join(wsDir, "dangling-escape")
	if err := os.Symlink(danglingTarget, danglingLink); err != nil {
		t.Fatalf("dangling symlink: %v", err)
	}

	client, srv := startInProcessServer(t, "")
	client.hello(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var openRes remoteproto.WorkspaceOpenResult
	if err := client.rpc.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{
		Root: wsDir,
	}, &openRes); err != nil {
		t.Fatalf("workspace/open: %v", err)
	}
	wsID := openRes.WorkspaceID

	// Reject arbitrary directory outside allowed roots.
	disallowedAbs := "/etc/huncrow-disallowed-test"
	if runtime.GOOS == "windows" {
		disallowedAbs = filepath.Join(filepath.VolumeName(openRes.Root)+string(filepath.Separator), "huncrow-disallowed-test")
	}
	for _, badDir := range []string{
		disallowedAbs,
		filepath.Join(openRes.Root, ".git"),
		filepath.Join(openRes.Root, ".git", "hooks"),
		filepath.Join(openRes.Root, "escape", "sub"),
		filepath.Join(openRes.Root, "dangling-escape", "sub"),
	} {
		if err := client.rpc.Call(ctx, remoteproto.MethodGitWriteTemp, remoteproto.GitWriteTempParams{
			WorkspaceID: wsID,
			Dir:         badDir,
			Data:        []byte("nope"),
		}, nil); !errors.Is(err, remoteproto.ErrOutsideWorkspace) {
			t.Fatalf("git/writeTemp(dir=%q) = %v, want ErrOutsideWorkspace", badDir, err)
		}
	}

	// Default dir succeeds and is automatically removed on Server.Close().
	var tmpRes remoteproto.GitWriteTempResult
	if err := client.rpc.Call(ctx, remoteproto.MethodGitWriteTemp, remoteproto.GitWriteTempParams{
		WorkspaceID: wsID,
		Pattern:     "cleanup-test-*",
		Data:        []byte("orphan"),
	}, &tmpRes); err != nil {
		t.Fatalf("git/writeTemp default: %v", err)
	}
	if _, err := os.Stat(tmpRes.Path); err != nil {
		t.Fatalf("expected temp file to exist: %v", err)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("Server.Close: %v", err)
	}
	if _, err := os.Stat(tmpRes.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected temp file cleaned up on Server.Close(), stat err=%v", err)
	}
}

func TestServerShortLivedLSPAndACPNoMapLeak(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("huncrow-remote Unix shell/process-group test requires Unix host")
	}
	wsDir := t.TempDir()
	binDir := t.TempDir()
	fastBin := filepath.Join(binDir, "fast-exit")
	if err := os.WriteFile(fastBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	client, _ := startInProcessServer(t, "")
	client.hello(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var openRes remoteproto.WorkspaceOpenResult
	if err := client.rpc.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{
		Root: wsDir,
	}, &openRes); err != nil {
		t.Fatalf("workspace/open: %v", err)
	}
	wsID := openRes.WorkspaceID
	pathEnv := []string{"PATH=" + binDir + ":/usr/bin:/bin"}

	lspExits := make(chan string, 16)
	acpExits := make(chan string, 16)
	client.rpc.HandleNotification(remoteproto.NotifyLSPExit, func(_ context.Context, raw json.RawMessage) {
		var n remoteproto.LSPExitNotification
		if json.Unmarshal(raw, &n) == nil {
			lspExits <- n.ServerID
		}
	})
	client.rpc.HandleNotification(remoteproto.NotifyACPExit, func(_ context.Context, raw json.RawMessage) {
		var n remoteproto.ACPExitNotification
		if json.Unmarshal(raw, &n) == nil {
			acpExits <- n.ProcessID
		}
	})

	const runs = 5
	for i := 0; i < runs; i++ {
		st1, err := client.mux.OpenStream(ctx)
		if err != nil {
			t.Fatalf("OpenStream lsp[%d]: %v", i, err)
		}
		var lspRes remoteproto.LSPStartResult
		if err := client.rpc.Call(ctx, remoteproto.MethodLSPStart, remoteproto.LSPStartParams{
			WorkspaceID: wsID,
			Language:    "go",
			Command:     "fast-exit",
			EnvList:     pathEnv,
			StreamID:    st1.ID(),
		}, &lspRes); err != nil {
			t.Fatalf("lsp/start[%d]: %v", i, err)
		}
		select {
		case id := <-lspExits:
			if id != lspRes.ServerID {
				t.Fatalf("unexpected lsp exit id %q != %q", id, lspRes.ServerID)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for fast lsp/exit[%d]", i)
		}
		_ = st1.Close()

		st2, err := client.mux.OpenStream(ctx)
		if err != nil {
			t.Fatalf("OpenStream acp[%d]: %v", i, err)
		}
		var acpRes remoteproto.ACPStartResult
		if err := client.rpc.Call(ctx, remoteproto.MethodACPStart, remoteproto.ACPStartParams{
			WorkspaceID: wsID,
			Command:     "fast-exit",
			Env:         pathEnv,
			StreamID:    st2.ID(),
		}, &acpRes); err != nil {
			t.Fatalf("acp/start[%d]: %v", i, err)
		}
		select {
		case id := <-acpExits:
			if id != acpRes.ProcessID {
				t.Fatalf("unexpected acp exit id %q != %q", id, acpRes.ProcessID)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for fast acp/exit[%d]", i)
		}
		_ = st2.Close()
	}
}

func TestStreamProcessReapedBeforeOnExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("huncrow-remote Unix shell/process-group test requires Unix host")
	}
	binDir := t.TempDir()
	fastBin := filepath.Join(binDir, "quick")
	if err := os.WriteFile(fastBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	c1, c2 := net.Pipe()
	clientMux := remoteproto.NewMux(c1, false)
	serverMux := remoteproto.NewMux(c2, true)
	defer func() {
		_ = clientMux.Close()
		_ = serverMux.Close()
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var serverStream *remoteproto.Stream
	acceptDone := make(chan error, 1)
	go func() {
		var err error
		serverStream, err = serverMux.AcceptStream(ctx)
		acceptDone <- err
	}()
	clientStream, err := clientMux.OpenStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = clientStream.Close() }()
	if err := <-acceptDone; err != nil {
		t.Fatal(err)
	}

	onExitCalled := make(chan struct{})
	releaseOnExit := make(chan struct{})
	var proc *streamProcess
	proc, err = startStreamProcess(streamProcessOptions{
		ID:     "reap-test",
		Path:   fastBin,
		Stream: serverStream,
		OnExit: func(exitCode int, _ string, _ string) {
			close(onExitCalled)
			<-releaseOnExit
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	<-onExitCalled
	// At the moment OnExit starts, p.reaped MUST already be closed while p.done is still open.
	select {
	case <-proc.reaped:
	default:
		t.Fatal("expected proc.reaped to be closed before OnExit runs")
	}
	select {
	case <-proc.done:
		t.Fatal("expected proc.done to remain open while OnExit is blocked")
	default:
	}
	// Kill during OnExit must return cleanly without signaling a reaped PID.
	proc.Kill()
	close(releaseOnExit)
	proc.Wait()
}
