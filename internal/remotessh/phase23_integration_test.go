package remotessh_test

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/search"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/workspace"
)

func buildTestGoBinary(t *testing.T, name, src string) string {
	t.Helper()
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(srcPath, []byte(src), 0o600); err != nil {
		t.Fatalf("write %s source: %v", name, err)
	}
	binName := name
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(dir, binName)
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", binPath, srcPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", name, err, string(out))
	}
	return binPath
}

func runLocalGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Huncrow Test",
		"GIT_AUTHOR_EMAIL=test@huncrow.local",
		"GIT_COMMITTER_NAME=Huncrow Test",
		"GIT_COMMITTER_EMAIL=test@huncrow.local",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, string(out))
	}
	return string(out)
}

func startTCPEchoServer(t *testing.T) (int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp echo: %v", err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
				if tc, ok := conn.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
			}(c)
		}
	}()
	stop := func() {
		_ = ln.Close()
		wg.Wait()
	}
	t.Cleanup(stop)
	return ln.Addr().(*net.TCPAddr).Port, stop
}

type phase23AgentHost struct {
	mu      sync.Mutex
	open    map[string]string
	applied map[string]string
	events  []agents.Event
}

func (h *phase23AgentHost) OpenDocument(p string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.open[p]
	return v, ok
}

func (h *phase23AgentHost) ApplyToOpenDocument(p, content string) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.open[p]; !ok {
		return false, nil
	}
	h.open[p] = content
	if h.applied == nil {
		h.applied = make(map[string]string)
	}
	h.applied[p] = content
	return true, nil
}

func (h *phase23AgentHost) Event(ev agents.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, ev)
}

func TestPhase23AdaptersEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX remote server integration test requires Unix host")
	}

	bin := buildRemoteBinary(t)
	proc := startRemoteSubprocess(t, bin, "stdio")

	ctx := t.Context()
	sess, err := remotessh.ConnectTransport(ctx, proc, remotessh.ConnectOptions{
		Authority:         "phase23-host",
		AppVersion:        "0.2.0-test",
		KeepAliveInterval: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("ConnectTransport(stdio): %v (stderr=%s)", err, proc.stderr.String())
	}
	defer sess.Close()

	parentDir := t.TempDir()
	wsDir := filepath.Join(parentDir, "project")
	if err := os.MkdirAll(filepath.Join(wsDir, "subpkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "go.mod"), []byte("module example.com/demo\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "disk.go"), []byte("package demo\n// original disk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "open.go"), []byte("package demo\n// disk copy of open\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "notes.txt"), []byte("needle one\nneedle two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "overlay.txt"), []byte("stale disk text\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	extPath := filepath.Join(parentDir, "remote_stdlib.go")
	extContent := "package stdlib\nfunc RemoteDef() {}\n"
	if err := os.WriteFile(extPath, []byte(extContent), 0o644); err != nil {
		t.Fatal(err)
	}
	resolvedExtPath, err := filepath.EvalSymlinks(extPath)
	if err != nil {
		resolvedExtPath = extPath
	}

	wb, ws, err := sess.OpenWorkspace(ctx, wsDir, remotessh.RemoteWorkspaceOptions{})
	if err != nil {
		t.Fatalf("OpenWorkspace: %v", err)
	}
	defer ws.Close()
	remoteRoot := ws.Root()

	t.Run("SearchBackend", func(t *testing.T) {
		sb := sess.SearchBackend(wb.HandleID())

		var got []search.FileResult
		summary, err := search.Run(ctx, remoteRoot, search.Query{
			Workspace: ws,
			Remote:    sb,
			PathStyle: fsutil.POSIXStyle(),
			Pattern:   "needle",
			Overlay: map[string]string{
				remoteRoot + "/overlay.txt": "needle from unsaved buffer\n",
			},
		}, func(r search.FileResult) {
			got = append(got, r)
		})
		if err != nil {
			t.Fatalf("search.Run remote: %v", err)
		}
		if summary.Files != 2 || summary.Matches != 3 || len(got) != 2 {
			t.Fatalf("search.Run summary=%+v got=%+v", summary, got)
		}

		var notesTarget search.ReplaceTarget
		for _, r := range got {
			if r.Path == remoteRoot+"/notes.txt" {
				notesTarget = search.ReplaceTarget{Path: r.Path, Stamp: r.Stamp}
			}
		}
		if notesTarget.Path == "" {
			t.Fatalf("notes.txt missing from results: %+v", got)
		}

		repSum, err := search.Replace(ctx, remoteRoot, search.Query{
			Workspace: ws,
			Remote:    sb,
			PathStyle: fsutil.POSIXStyle(),
			Pattern:   "needle",
		}, "pin", []search.ReplaceTarget{notesTarget})
		if err != nil {
			t.Fatalf("search.Replace remote: %v", err)
		}
		if repSum.Files != 1 || repSum.Replacements != 2 || len(repSum.Skipped) != 0 {
			t.Fatalf("search.Replace summary = %+v", repSum)
		}
		diskAfter, err := os.ReadFile(filepath.Join(wsDir, "notes.txt"))
		if err != nil || string(diskAfter) != "pin one\npin two\n" {
			t.Fatalf("notes.txt after replace = %q (err=%v)", string(diskAfter), err)
		}

		// Re-running replace with the now-stale stamp reports a conflict skip.
		staleSum, err := search.Replace(ctx, remoteRoot, search.Query{
			Workspace: ws,
			Remote:    sb,
			PathStyle: fsutil.POSIXStyle(),
			Pattern:   "pin",
		}, "nail", []search.ReplaceTarget{notesTarget})
		if err != nil {
			t.Fatalf("search.Replace stale: %v", err)
		}
		if staleSum.Files != 0 || len(staleSum.Skipped) != 1 || !errors.Is(staleSum.Skipped[0].Reason, document.ErrConflict) {
			t.Fatalf("stale replace = %+v, want 1 ErrConflict skip", staleSum)
		}

		// Index Refresh + Find + lexical Apply.
		idx := search.NewIndex(remoteRoot, search.IndexOptions{
			Workspace:      ws,
			Remote:         sb,
			UseIgnoreFiles: true,
		})
		if err := idx.Refresh(ctx); err != nil {
			t.Fatalf("idx.Refresh: %v", err)
		}
		if matches := idx.Find("notes.txt", 5); len(matches) == 0 || matches[0].Path != "notes.txt" {
			t.Fatalf("idx.Find(notes.txt) = %+v", matches)
		}
		idx.Apply([]workspace.Change{
			{Op: workspace.Created, Path: remoteRoot + "/subpkg/virtual_added.go"},
			{Op: workspace.Removed, Path: remoteRoot + "/notes.txt"},
		})
		if idx.NeedsRefresh() {
			t.Fatal("lexical Apply unexpectedly dirtied remote index")
		}
		if matches := idx.Find("virtual_added.go", 5); len(matches) == 0 || matches[0].Path != "subpkg/virtual_added.go" {
			t.Fatalf("idx.Find(virtual_added.go) = %+v", matches)
		}
	})

	t.Run("GitBackend", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git binary not available")
		}

		gitParent := t.TempDir()
		subOrigin := filepath.Join(gitParent, "sub-origin")
		if err := os.MkdirAll(subOrigin, 0o755); err != nil {
			t.Fatal(err)
		}
		runLocalGit(t, subOrigin, "init", "-b", "main")
		if err := os.WriteFile(filepath.Join(subOrigin, "lib.txt"), []byte("sub v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runLocalGit(t, subOrigin, "add", "lib.txt")
		runLocalGit(t, subOrigin, "commit", "-m", "init submodule")

		repoDir := filepath.Join(gitParent, "repo")
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		runLocalGit(t, repoDir, "init", "-b", "main")
		runLocalGit(t, repoDir, "config", "user.name", "Huncrow Test")
		runLocalGit(t, repoDir, "config", "user.email", "test@huncrow.local")
		if err := os.WriteFile(filepath.Join(repoDir, "tracked.txt"), []byte("v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runLocalGit(t, repoDir, "add", "tracked.txt")
		runLocalGit(t, repoDir, "commit", "-m", "initial commit")
		runLocalGit(t, repoDir, "-c", "protocol.file.allow=always", "submodule", "add", subOrigin, "libs/sub")
		runLocalGit(t, repoDir, "commit", "-m", "add submodule")

		gitWB, gitWS, err := sess.OpenWorkspace(ctx, repoDir, remotessh.RemoteWorkspaceOptions{})
		if err != nil {
			t.Fatalf("OpenWorkspace(git): %v", err)
		}
		defer gitWS.Close()
		gitRoot := gitWS.Root()

		g, err := sess.Git(ctx, gitWB.HandleID())
		if err != nil {
			t.Fatalf("sess.Git: %v", err)
		}
		if !g.IsRemote() || g.RemoteAuthority() != "phase23-host" || g.Version == "" {
			t.Fatalf("unexpected remote git handle: isRemote=%v auth=%q ver=%q", g.IsRemote(), g.RemoteAuthority(), g.Version)
		}

		id, err := g.InspectWorkspace(ctx, gitRoot)
		if err != nil {
			t.Fatalf("InspectWorkspace: %v", err)
		}
		if !id.IsRemote() || id.RemoteAuthority != "phase23-host" || id.Worktree.Path != gitRoot {
			t.Fatalf("InspectWorkspace = %+v", id)
		}

		disc, err := g.DiscoverRepositories(ctx, id, gitx.DiscoverOptions{MaxDepth: 4, Submodules: true})
		if err != nil {
			t.Fatalf("DiscoverRepositories: %v", err)
		}
		var sawMain, sawSub bool
		for _, r := range disc.Repos {
			if r.Identity.RemoteAuthority != "phase23-host" {
				t.Fatalf("discovered repo missing RemoteAuthority: %+v", r)
			}
			if r.Root == gitRoot {
				sawMain = true
			}
			if r.Rel == "libs/sub" {
				sawSub = true
			}
		}
		if !sawMain || !sawSub {
			t.Fatalf("DiscoverRepositories repos=%+v, want main + libs/sub", disc.Repos)
		}

		repo, err := g.OpenTrusted(ctx, id)
		if err != nil {
			t.Fatalf("OpenTrusted: %v", err)
		}
		mods, err := repo.Submodules(ctx)
		if err != nil || len(mods) != 1 || mods[0].Path != "libs/sub" {
			t.Fatalf("Submodules = (%+v, %v)", mods, err)
		}

		// Modify tracked file, stage, commit, verify LastCommit.
		if err := os.WriteFile(filepath.Join(repoDir, "tracked.txt"), []byte("v2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		st, err := repo.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if !slices.ContainsFunc(st.Files, func(f gitx.FileStatus) bool { return f.Path == "tracked.txt" }) {
			t.Fatalf("Status missing tracked.txt: %+v", st.Files)
		}
		if err := repo.Stage(ctx, "tracked.txt"); err != nil {
			t.Fatalf("Stage: %v", err)
		}
		if err := repo.Commit(ctx, "remote commit msg", gitx.CommitOptions{}); err != nil {
			t.Fatalf("Commit: %v", err)
		}
		last, err := repo.LastCommit(ctx)
		if err != nil || !strings.Contains(last.Subject, "remote commit msg") {
			t.Fatalf("LastCommit = (%+v, %v)", last, err)
		}

		// Discard tracked modification + untracked file (exercises RemoteTempWriter.Remove).
		if err := os.WriteFile(filepath.Join(repoDir, "tracked.txt"), []byte("dirty\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		scratchPath := filepath.Join(repoDir, "scratch.tmp")
		if err := os.WriteFile(scratchPath, []byte("throwaway\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.Discard(ctx, "tracked.txt", "scratch.tmp"); err != nil {
			t.Fatalf("Discard: %v", err)
		}
		restored, err := os.ReadFile(filepath.Join(repoDir, "tracked.txt"))
		if err != nil || string(restored) != "v2\n" {
			t.Fatalf("tracked.txt after Discard = %q, err=%v", string(restored), err)
		}
		if _, err := os.Stat(scratchPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("scratch.tmp still exists after Discard: stat err=%v", err)
		}

		// Direct WriteTemp / ReadFile / Stat / ResolvePath / Remove round-trip.
		gb := sess.GitBackend(gitWB.HandleID())
		tmpFile, err := gb.WriteTemp(ctx, gitRoot, "huncrow-tmp-*.txt", []byte("temp payload"))
		if err != nil {
			t.Fatalf("WriteTemp: %v", err)
		}
		gotData, err := gb.ReadFile(ctx, tmpFile)
		if err != nil || string(gotData) != "temp payload" {
			t.Fatalf("ReadFile(temp) = (%q, %v)", string(gotData), err)
		}
		rs, err := gb.Stat(ctx, tmpFile)
		if err != nil || !rs.Exists || !rs.IsRegular || rs.Size != int64(len("temp payload")) {
			t.Fatalf("Stat(temp) = (%+v, %v)", rs, err)
		}
		resolvedTmp, err := gb.ResolvePath(ctx, tmpFile)
		if err != nil || resolvedTmp == "" {
			t.Fatalf("ResolvePath(temp) = (%q, %v)", resolvedTmp, err)
		}
		if err := gb.Remove(ctx, tmpFile); err != nil {
			t.Fatalf("Remove(temp): %v", err)
		}

		// WatchGitDir receives a change event when a new branch ref is written.
		watchCtx, cancelWatch := context.WithCancel(ctx)
		defer cancelWatch()
		watchCh := make(chan struct{}, 8)
		if err := gb.WatchGitDir(watchCtx, repo.GitDir(), func() {
			select {
			case watchCh <- struct{}{}:
			default:
			}
		}); err != nil {
			t.Fatalf("WatchGitDir: %v", err)
		}
		runLocalGit(t, repoDir, "branch", "watch-probe")
		select {
		case <-watchCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for WatchGitDir notification")
		}
	})

	t.Run("LSPRuntime", func(t *testing.T) {
		fakeLSPBin := buildTestGoBinary(t, "fake-lsp", fakeLSPSource)
		rt := sess.LSPRuntime(wb.HandleID())

		if !rt.IsRemote() || !rt.PathStyle().IsPOSIX() {
			t.Fatalf("LSPRuntime IsRemote=%v IsPOSIX=%v", rt.IsRemote(), rt.PathStyle().IsPOSIX())
		}
		uri := rt.FileURI(remoteRoot + "/main.go")
		if gotPath, ok := rt.URIPath(uri); !ok || gotPath != remoteRoot+"/main.go" {
			t.Fatalf("FileURI/URIPath roundtrip: uri=%q got=(%q, %v)", uri, gotPath, ok)
		}

		looked, err := rt.LookCommand(ctx, nil, fakeLSPBin)
		if err != nil || looked == "" {
			t.Fatalf("LookCommand(fake-lsp) = (%q, %v)", looked, err)
		}
		if _, err := rt.LookCommand(ctx, nil, "definitely-missing-lsp-cmd-xyz"); !errors.Is(err, exec.ErrNotFound) {
			t.Fatalf("LookCommand(missing) err = %v, want exec.ErrNotFound", err)
		}

		if err := os.WriteFile(filepath.Join(wsDir, "subpkg", "pyproject.toml"), []byte("[project]\nname = \"demo\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		foundRoot, err := rt.FindServerRoot(ctx, remoteRoot, []string{"go.mod"})
		if err != nil || foundRoot != remoteRoot {
			t.Fatalf("FindServerRoot(root, go.mod) = (%q, %v), want %q", foundRoot, err, remoteRoot)
		}
		foundSubRoot, err := rt.FindServerRoot(ctx, remoteRoot, []string{"pyproject.toml"})
		if err != nil || foundSubRoot != remoteRoot+"/subpkg" {
			t.Fatalf("FindServerRoot(root, pyproject.toml) = (%q, %v), want %q", foundSubRoot, err, remoteRoot+"/subpkg")
		}

		spec := lsp.ServerSpec{
			Name:      "fake-lsp",
			Languages: []string{"go"},
			Command:   []string{fakeLSPBin},
			Env:       []string{"FAKE_LSP_DEF_TARGET=" + resolvedExtPath},
		}
		probeRes, err := lsp.ProbeWithOptions(ctx, lsp.ProbeOptions{
			Spec:    spec,
			Root:    remoteRoot,
			Runtime: rt,
		})
		if err != nil {
			t.Fatalf("lsp.ProbeWithOptions(remote): %v", err)
		}
		if probeRes.ServerName != "fake-lsp" || probeRes.Executable == "" {
			t.Fatalf("unexpected remote probe result: %+v", probeRes)
		}
		mgr := lsp.NewManagerWithRuntime(remoteRoot, nil, []lsp.ServerSpec{spec}, rt)
		defer func() {
			shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := mgr.Shutdown(shutCtx); err != nil {
				t.Errorf("lsp.Manager.Shutdown: %v", err)
			}
		}()

		diagCh := make(chan []lsp.Diagnostic, 4)
		mgr.OnDiagnostics(func(p string, _ int, diags []lsp.Diagnostic) {
			if p == remoteRoot+"/main.go" && len(diags) > 0 {
				diagCh <- diags
			}
		})

		mgr.Open(remoteRoot+"/main.go", "go", 1, "package demo\nfunc main() {}\n")

		waitCtx, cancelWait := context.WithTimeout(ctx, 8*time.Second)
		defer cancelWait()

		select {
		case diags := <-diagCh:
			if diags[0].Message != "fake-remote-diag" {
				t.Fatalf("unexpected diagnostic: %+v", diags[0])
			}
		case <-waitCtx.Done():
			t.Fatal("timed out waiting for remote LSP diagnostics")
		}

		mgr.Change(remoteRoot+"/main.go", 2, nil, "package demo\nfunc main() { _ = 1 }\n")

		hover, err := mgr.Hover(waitCtx, remoteRoot+"/main.go", 15)
		if err != nil {
			t.Fatalf("Hover: %v", err)
		}
		wantHover := "pid=nil root=" + lsp.POSIXFileURI(remoteRoot)
		if hover == nil || hover.Contents != wantHover {
			t.Fatalf("Hover = %+v, want %q", hover, wantHover)
		}

		// Definition points outside workspace root; Manager must call rt.ReadTargetFile.
		locs, err := mgr.Definition(waitCtx, remoteRoot+"/main.go", 15)
		if err != nil {
			t.Fatalf("Definition: %v", err)
		}
		// "package stdlib\nfunc RemoteDef() {}\n" -> line 1 col 5..14 == byte 20..29 ("RemoteDef")
		if len(locs) != 1 || locs[0].Path != resolvedExtPath || locs[0].Range != (lsp.Range{Start: 20, End: 29}) {
			t.Fatalf("Definition = %+v, want path=%q range={20 29}", locs, resolvedExtPath)
		}
	})

	t.Run("FormatRunner", func(t *testing.T) {
		fakeFmtBin := buildTestGoBinary(t, "fake-fmt", fakeFmtSource)
		fr := sess.FormatRunner(wb.HandleID())

		resolved, err := format.LookRemote(ctx, fr, remoteRoot, settings.Formatter{Command: []string{fakeFmtBin}})
		if err != nil || resolved == "" {
			t.Fatalf("LookRemote = (%q, %v)", resolved, err)
		}
		if _, err := format.LookRemote(ctx, fr, remoteRoot, settings.Formatter{Command: []string{"missing-formatter-xyz"}}); !errors.Is(err, exec.ErrNotFound) {
			t.Fatalf("LookRemote(missing) = %v, want exec.ErrNotFound", err)
		}

		// Stdin mode.
		out, err := format.Run(ctx, format.Job{
			Name:      "fake-stdin",
			Formatter: settings.Formatter{Command: []string{fakeFmtBin, "--stdin"}},
			Path:      remoteRoot + "/main.go",
			Workspace: remoteRoot,
			Text:      "hello remote\n",
			Remote:    fr,
		})
		if err != nil {
			t.Fatalf("format.Run(stdin): %v", err)
		}
		if out != "HELLO REMOTE\n" {
			t.Fatalf("format.Run(stdin) = %q, want %q", out, "HELLO REMOTE\n")
		}
		if edits := format.Edits("hello remote\n", out); len(edits) == 0 {
			t.Fatal("expected non-empty format.Edits")
		}

		// File mode (remote temp file).
		outFile, err := format.Run(ctx, format.Job{
			Name: "fake-file",
			Formatter: settings.Formatter{
				Command: []string{fakeFmtBin, "--file", "${file}"},
				Input:   "file",
			},
			Path:      remoteRoot + "/main.go",
			Workspace: remoteRoot,
			Text:      "file mode text\n",
			Remote:    fr,
		})
		if err != nil {
			t.Fatalf("format.Run(file): %v", err)
		}
		if outFile != "FILE MODE TEXT\n" {
			t.Fatalf("format.Run(file) = %q, want %q", outFile, "FILE MODE TEXT\n")
		}

		// Non-zero exit yields *format.RunError with ExitCode and Stderr.
		_, err = format.Run(ctx, format.Job{
			Name:      "fake-fail",
			Formatter: settings.Formatter{Command: []string{fakeFmtBin, "--fail"}},
			Path:      remoteRoot + "/main.go",
			Workspace: remoteRoot,
			Text:      "bad syntax\n",
			Remote:    fr,
		})
		runErr, ok := errors.AsType[*format.RunError](err)
		if !ok || runErr.ExitCode != 2 || !strings.Contains(runErr.Stderr, "formatter boom") {
			t.Fatalf("format.Run(--fail) err = %#v, want *RunError exit 2 + stderr", err)
		}

		// Empty output on non-empty input yields format.ErrEmptyOutput.
		_, err = format.Run(ctx, format.Job{
			Name:      "fake-empty",
			Formatter: settings.Formatter{Command: []string{fakeFmtBin, "--empty"}},
			Path:      remoteRoot + "/main.go",
			Workspace: remoteRoot,
			Text:      "non-empty\n",
			Remote:    fr,
		})
		if !errors.Is(err, format.ErrEmptyOutput) {
			t.Fatalf("format.Run(--empty) err = %v, want format.ErrEmptyOutput", err)
		}
	})

	t.Run("ACPRuntime", func(t *testing.T) {
		fakeACPBin := buildTestGoBinary(t, "fake-acp", fakeACPSource)
		starter, detector, acpFS := sess.ACPRuntime(wb.HandleID(), wb)

		looked, err := detector.LookPath(nil, fakeACPBin)
		if err != nil || looked == "" {
			t.Fatalf("ACPDetector.LookPath = (%q, %v)", looked, err)
		}
		if _, err := detector.LookPath(nil, "missing-acp-agent-xyz"); !errors.Is(err, exec.ErrNotFound) {
			t.Fatalf("ACPDetector.LookPath(missing) = %v, want exec.ErrNotFound", err)
		}

		openPath := remoteRoot + "/open.go"
		diskPath := remoteRoot + "/disk.go"
		nestedNewPath := remoteRoot + "/nested/sub/created.txt"

		host := &phase23AgentHost{
			open: map[string]string{openPath: "unsaved local editor text"},
		}
		svc := agents.NewService(agents.ServiceOptions{
			Client:        acp.ClientInfo{Name: "huncrow-test", Version: "0.2.0"},
			Host:          host,
			RemoteStarter: starter,
			RemoteStyle:   fsutil.POSIXStyle(),
			RemoteFS:      acpFS,
		})
		defer svc.Shutdown()

		agent := agents.Agent{
			ID:     "fake-remote-agent",
			Status: agents.Ready,
			Launch: agents.LaunchCommand{
				Command: fakeACPBin,
				Env: []string{
					"FAKE_ACP_OPEN=" + openPath,
					"FAKE_ACP_DISK=" + diskPath,
					"FAKE_ACP_CREATE=" + nestedNewPath,
				},
			},
		}
		chat, err := svc.Open(ctx, agent, agents.Workspace{Root: remoteRoot})
		if err != nil {
			t.Fatalf("agents.Service.Open: %v", err)
		}
		reason, err := svc.Prompt(ctx, chat.ID, []acp.ContentBlock{acp.TextBlock("run checks")})
		if err != nil || reason != acp.StopEndTurn {
			t.Fatalf("agents.Service.Prompt = (%q, %v)", reason, err)
		}

		// Open buffer stayed in Host; remote disk copy untouched.
		host.mu.Lock()
		gotApplied := host.applied[openPath]
		host.mu.Unlock()
		if gotApplied != "buffer edited:unsaved local editor text" {
			t.Fatalf("Host.ApplyToOpenDocument = %q", gotApplied)
		}
		rawOpenOnDisk, err := os.ReadFile(filepath.Join(wsDir, "open.go"))
		if err != nil || string(rawOpenOnDisk) != "package demo\n// disk copy of open\n" {
			t.Fatalf("open.go on disk unexpectedly modified: %q (err=%v)", string(rawOpenOnDisk), err)
		}

		// Closed existing file read + overwritten via ACPFS.
		rawDisk, err := os.ReadFile(filepath.Join(wsDir, "disk.go"))
		if err != nil || string(rawDisk) != "disk edited:package demo\n// original disk\n" {
			t.Fatalf("disk.go on remote disk = %q (err=%v)", string(rawDisk), err)
		}

		// Nested new file created with parent dirs via ACPFS.
		rawCreated, err := os.ReadFile(filepath.Join(wsDir, "nested", "sub", "created.txt"))
		if err != nil || string(rawCreated) != "outside_err=-32602" {
			t.Fatalf("created.txt = %q (err=%v), want outside_err=-32602", string(rawCreated), err)
		}
	})

	t.Run("PortForwardManager", func(t *testing.T) {
		echoPort, _ := startTCPEchoServer(t)
		pfm := sess.PortForwards()

		info, err := pfm.Forward(ctx, "127.0.0.1:0", "127.0.0.1", echoPort)
		if err != nil {
			t.Fatalf("PortForwards.Forward: %v", err)
		}
		if info.ID == "" || info.LocalPort == 0 || info.RemotePort != echoPort {
			t.Fatalf("unexpected PortForwardInfo: %+v", info)
		}
		if listed := pfm.List(); len(listed) != 1 || listed[0].ID != info.ID {
			t.Fatalf("List() = %+v", listed)
		}

		// Bidirectional echo with half-close.
		conn, err := net.DialTimeout("tcp", info.LocalAddr, 3*time.Second)
		if err != nil {
			t.Fatalf("dial local forward %s: %v", info.LocalAddr, err)
		}
		payload := "hello multiplexed tcp tunnel!\n"
		if _, err := io.WriteString(conn, payload); err != nil {
			t.Fatalf("write to forward: %v", err)
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		echoed, err := io.ReadAll(conn)
		_ = conn.Close()
		if err != nil || string(echoed) != payload {
			t.Fatalf("echoed = (%q, %v), want %q", string(echoed), err, payload)
		}

		// Idle forwarded connection must NOT block PortForwardManager.Close(id).
		idleConn, err := net.DialTimeout("tcp", info.LocalAddr, 3*time.Second)
		if err != nil {
			t.Fatalf("dial idle forward: %v", err)
		}
		defer idleConn.Close()
		// Push 1 byte to confirm tunnel is established end-to-end before leaving it idle.
		if _, err := idleConn.Write([]byte("x")); err != nil {
			t.Fatalf("write idle probe: %v", err)
		}
		probe := make([]byte, 1)
		_ = idleConn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, err := io.ReadFull(idleConn, probe); err != nil || probe[0] != 'x' {
			t.Fatalf("read idle probe = (%q, %v)", string(probe), err)
		}

		closeDone := make(chan error, 1)
		go func() {
			closeDone <- pfm.Close(info.ID)
		}()
		select {
		case err := <-closeDone:
			if err != nil {
				t.Fatalf("PortForwards.Close: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("PortForwards.Close deadlocked with an active idle connection")
		}
		if listed := pfm.List(); len(listed) != 0 {
			t.Fatalf("List after Close = %+v, want empty", listed)
		}

		// ListRemoteListening succeeds without error (Linux returns ports; macOS returns empty slice).
		if _, err := pfm.ListRemoteListening(ctx); err != nil {
			t.Fatalf("ListRemoteListening: %v", err)
		}
	})

	t.Run("RestrictedModeBlocksPhase23Exec", func(t *testing.T) {
		if err := sess.SetRestricted(ctx, wb.HandleID(), true); err != nil {
			t.Fatalf("SetRestricted(true): %v", err)
		}
		t.Cleanup(func() {
			_ = sess.SetRestricted(context.Background(), wb.HandleID(), false)
		})

		gb := sess.GitBackend(wb.HandleID())
		// InspectWorkspace stays allowed in Restricted mode.
		id, err := gb.InspectWorkspace(ctx, remoteRoot)
		if err != nil {
			t.Fatalf("restricted InspectWorkspace failed: %v", err)
		}
		if _, err := gb.DiscoverRepositories(ctx, id, gitx.DiscoverOptions{}); !errors.Is(err, remoteproto.ErrRestricted) {
			t.Fatalf("restricted DiscoverRepositories = %v, want ErrRestricted", err)
		}
		if _, err := gb.RunCommand(ctx, gitx.RemoteCommand{Dir: remoteRoot, Args: []string{"status"}}); !errors.Is(err, remoteproto.ErrRestricted) {
			t.Fatalf("restricted Git.RunCommand = %v, want ErrRestricted", err)
		}
		if _, err := gb.WriteTemp(ctx, remoteRoot, "x-*", []byte("a")); !errors.Is(err, remoteproto.ErrRestricted) {
			t.Fatalf("restricted Git.WriteTemp = %v, want ErrRestricted", err)
		}
		if err := gb.Remove(ctx, remoteRoot+"/notes.txt"); !errors.Is(err, remoteproto.ErrRestricted) {
			t.Fatalf("restricted Git.Remove = %v, want ErrRestricted", err)
		}

		lspRT := sess.LSPRuntime(wb.HandleID())
		if _, err := lspRT.StartProcess(ctx, lsp.ServerSpec{Name: "sh", Command: []string{"/bin/sh"}}, remoteRoot, nil, nil); !errors.Is(err, remoteproto.ErrRestricted) {
			t.Fatalf("restricted LSP.StartProcess = %v, want ErrRestricted", err)
		}

		fr := sess.FormatRunner(wb.HandleID())
		if _, err := fr.Run(ctx, format.Job{
			Name:      "sh",
			Formatter: settings.Formatter{Command: []string{"/bin/sh"}},
			Path:      remoteRoot + "/notes.txt",
			Workspace: remoteRoot,
			Text:      "a\n",
		}); !errors.Is(err, remoteproto.ErrRestricted) {
			t.Fatalf("restricted FormatRunner.Run = %v, want ErrRestricted", err)
		}

		starter, _, _ := sess.ACPRuntime(wb.HandleID(), wb)
		if _, err := starter.Start(ctx, acp.LaunchSpec{Command: "/bin/sh", Dir: remoteRoot}); !errors.Is(err, remoteproto.ErrRestricted) {
			t.Fatalf("restricted ACPStarter.Start = %v, want ErrRestricted", err)
		}
	})
}

func TestPortForwardAndGitWatchSurviveReconnect(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX daemon/proxy reconnect test requires Unix host")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}

	bin := buildRemoteBinary(t)
	echoPort, _ := startTCPEchoServer(t)

	sockDir, err := os.MkdirTemp("/tmp", "hc-pf-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "d.sock")
	tokenFile := filepath.Join(sockDir, "d.tok")
	token := strings.Repeat("cd", 32)
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		proxyMu    sync.Mutex
		curProxy   *cmdPipeRWC
		disconnect = make(chan error, 4)
	)
	ctx := t.Context()
	sess, err := remotessh.Connect(ctx, remotessh.ConnectOptions{
		Authority:         "pf-daemon-host",
		AppVersion:        "0.2.0-test",
		Token:             token,
		KeepAliveInterval: 100 * time.Millisecond,
		DialTransport: func(context.Context) (io.ReadWriteCloser, error) {
			proxyMu.Lock()
			defer proxyMu.Unlock()
			p := startRemoteSubprocess(t, bin, "proxy", "--socket", sockPath, "--token-file", tokenFile, "--idle-timeout", "30s")
			curProxy = p
			return p, nil
		},
	})
	if err != nil {
		t.Fatalf("Connect(daemon+proxy): %v", err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = sess.ShutdownRemoteDaemon(shutCtx)
		cancel()
		_ = sess.Close()
	}()
	sess.OnDisconnect(func(err error) {
		select {
		case disconnect <- err:
		default:
		}
	})

	// Set up git repo + watch.
	repoDir := t.TempDir()
	runLocalGit(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("init\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runLocalGit(t, repoDir, "add", "a.txt")
	runLocalGit(t, repoDir, "commit", "-m", "init")

	wb, ws, err := sess.OpenWorkspace(ctx, repoDir, remotessh.RemoteWorkspaceOptions{})
	if err != nil {
		t.Fatalf("OpenWorkspace: %v", err)
	}
	defer ws.Close()

	gb := sess.GitBackend(wb.HandleID())
	g, err := sess.Git(ctx, wb.HandleID())
	if err != nil {
		t.Fatalf("sess.Git: %v", err)
	}
	id, err := g.InspectWorkspace(ctx, ws.Root())
	if err != nil {
		t.Fatalf("InspectWorkspace: %v", err)
	}
	repo, err := g.OpenTrusted(ctx, id)
	if err != nil {
		t.Fatalf("OpenTrusted: %v", err)
	}

	gitWatchCh := make(chan struct{}, 8)
	if err := gb.WatchGitDir(ctx, repo.GitDir(), func() {
		select {
		case gitWatchCh <- struct{}{}:
		default:
		}
	}); err != nil {
		t.Fatalf("WatchGitDir: %v", err)
	}

	// Start port forward and confirm traffic works before reconnect.
	pfInfo, err := sess.PortForwards().Forward(ctx, "127.0.0.1:0", "127.0.0.1", echoPort)
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	roundTripEcho := func(msg string) {
		t.Helper()
		c, err := net.DialTimeout("tcp", pfInfo.LocalAddr, 3*time.Second)
		if err != nil {
			t.Fatalf("dial %s: %v", pfInfo.LocalAddr, err)
		}
		defer c.Close()
		if _, err := io.WriteString(c, msg); err != nil {
			t.Fatalf("write: %v", err)
		}
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		got, err := io.ReadAll(c)
		if err != nil || string(got) != msg {
			t.Fatalf("echo = (%q, %v), want %q", string(got), err, msg)
		}
	}
	roundTripEcho("before-reconnect\n")

	// Kill proxy to drop SSH transport, then Reconnect.
	proxyMu.Lock()
	firstProxy := curProxy
	proxyMu.Unlock()
	firstProxy.Kill()

	select {
	case <-disconnect:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for OnDisconnect")
	}
	if err := sess.Reconnect(ctx); err != nil {
		t.Fatalf("Reconnect: %v", err)
	}

	// 1. Existing local port forward listener survives reconnect and dials over the new Mux.
	roundTripEcho("after-reconnect\n")

	// 2. Restored WatchGitDir still fires on post-reconnect .git mutation.
	for len(gitWatchCh) > 0 {
		<-gitWatchCh
	}
	runLocalGit(t, repoDir, "branch", "after-reconnect-branch")
	select {
	case <-gitWatchCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for post-reconnect WatchGitDir notification")
	}

	// 3. Session.Close automatically closes all port forward listeners.
	shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = sess.ShutdownRemoteDaemon(shutCtx)
	cancel()
	if err := sess.Close(); err != nil {
		t.Fatalf("sess.Close: %v", err)
	}
	if c, err := net.DialTimeout("tcp", pfInfo.LocalAddr, 500*time.Millisecond); err == nil {
		_ = c.Close()
		t.Fatalf("port forward listener %s still accepting connections after Session.Close", pfInfo.LocalAddr)
	}
}

const fakeLSPSource = `package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
)

func readFrame(r *bufio.Reader) ([]byte, error) {
	contentLen := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if strings.HasPrefix(strings.ToLower(line), "content-length:") {
			v := strings.TrimSpace(line[len("content-length:"):])
			n, err := strconv.Atoi(v)
			if err != nil {
				return nil, err
			}
			contentLen = n
		}
	}
	if contentLen < 0 {
		return nil, io.EOF
	}
	buf := make([]byte, contentLen)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func writeFrame(w *bufio.Writer, body []byte) error {
	if _, err := fmt.Fprintf(w, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
		return err
	}
	if _, err := w.Write(body); err != nil {
		return err
	}
	return w.Flush()
}

func posixFileURI(p string) string {
	return (&url.URL{Scheme: "file", Path: p}).String()
}

func main() {
	br := bufio.NewReader(os.Stdin)
	bw := bufio.NewWriter(os.Stdout)
	send := func(v any) {
		b, _ := json.Marshal(v)
		_ = writeFrame(bw, b)
	}
	initPIDStr := "missing"
	initRootURI := ""
	defTarget := os.Getenv("FAKE_LSP_DEF_TARGET")
	fmt.Fprintln(os.Stderr, "fake-lsp started")

	for {
		raw, err := readFrame(br)
		if err != nil {
			return
		}
		var msg struct {
			ID     json.RawMessage ` + "`json:\"id\"`" + `
			Method string          ` + "`json:\"method\"`" + `
			Params json.RawMessage ` + "`json:\"params\"`" + `
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			var p map[string]any
			_ = json.Unmarshal(msg.Params, &p)
			if v, ok := p["processId"]; ok {
				if v == nil {
					initPIDStr = "nil"
				} else {
					initPIDStr = fmt.Sprint(v)
				}
			}
			if r, ok := p["rootUri"].(string); ok {
				initRootURI = r
			}
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"serverInfo": map[string]any{"name": "fake-lsp", "version": "1.0.0"},
					"capabilities": map[string]any{
						"positionEncoding":   "utf-8",
						"textDocumentSync":   map[string]any{"openClose": true, "change": 1},
						"hoverProvider":      true,
						"definitionProvider": true,
					},
				},
			})
		case "textDocument/didOpen":
			var p struct {
				TextDocument struct {
					URI     string ` + "`json:\"uri\"`" + `
					Version int    ` + "`json:\"version\"`" + `
				} ` + "`json:\"textDocument\"`" + `
			}
			_ = json.Unmarshal(msg.Params, &p)
			send(map[string]any{
				"jsonrpc": "2.0",
				"method":  "textDocument/publishDiagnostics",
				"params": map[string]any{
					"uri":     p.TextDocument.URI,
					"version": p.TextDocument.Version,
					"diagnostics": []map[string]any{{
						"range": map[string]any{
							"start": map[string]int{"line": 0, "character": 0},
							"end":   map[string]int{"line": 0, "character": 7},
						},
						"severity": 2,
						"message":  "fake-remote-diag",
					}},
				},
			})
		case "textDocument/hover":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"contents": map[string]any{
						"kind":  "markdown",
						"value": "pid=" + initPIDStr + " root=" + initRootURI,
					},
				},
			})
		case "textDocument/definition":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"uri": posixFileURI(defTarget),
					"range": map[string]any{
						"start": map[string]int{"line": 1, "character": 5},
						"end":   map[string]int{"line": 1, "character": 14},
					},
				},
			})
		case "shutdown":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
		case "exit":
			return
		}
	}
}
`

const fakeFmtSource = `package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(1)
	}
	switch os.Args[1] {
	case "--stdin":
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			os.Exit(1)
		}
		_, _ = os.Stdout.WriteString(strings.ToUpper(string(data)))
	case "--file":
		if len(os.Args) < 3 {
			os.Exit(1)
		}
		data, err := os.ReadFile(os.Args[2])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := os.WriteFile(os.Args[2], []byte(strings.ToUpper(string(data))), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "--fail":
		fmt.Fprintln(os.Stderr, "formatter boom")
		os.Exit(2)
	case "--empty":
		_, _ = io.Copy(io.Discard, os.Stdin)
	default:
		os.Exit(1)
	}
}
`

const fakeACPSource = `package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
)

func main() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	send := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = os.Stdout.Write(append(b, '\n'))
	}
	openPath := os.Getenv("FAKE_ACP_OPEN")
	diskPath := os.Getenv("FAKE_ACP_DISK")
	createPath := os.Getenv("FAKE_ACP_CREATE")
	fmt.Fprintln(os.Stderr, "fake-acp started")

	readResp := func() (string, int) {
		if !sc.Scan() {
			return "", 0
		}
		var r struct {
			Result struct {
				Content string ` + "`json:\"content\"`" + `
			} ` + "`json:\"result\"`" + `
			Error *struct {
				Code int ` + "`json:\"code\"`" + `
			} ` + "`json:\"error\"`" + `
		}
		_ = json.Unmarshal(sc.Bytes(), &r)
		if r.Error != nil {
			return "", r.Error.Code
		}
		return r.Result.Content, 0
	}

	for sc.Scan() {
		var msg struct {
			ID     json.RawMessage ` + "`json:\"id\"`" + `
			Method string          ` + "`json:\"method\"`" + `
		}
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentInfo":       map[string]any{"name": "fake-remote-acp"},
				},
			})
		case "session/new":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"sessionId": "s-remote-1"},
			})
		case "session/prompt":
			// 1. Read + edit open editor buffer.
			send(map[string]any{
				"jsonrpc": "2.0", "id": 100, "method": "fs/read_text_file",
				"params": map[string]any{"sessionId": "s-remote-1", "path": openPath},
			})
			openContent, _ := readResp()
			send(map[string]any{
				"jsonrpc": "2.0", "id": 101, "method": "fs/write_text_file",
				"params": map[string]any{
					"sessionId": "s-remote-1",
					"path":      openPath,
					"content":   "buffer edited:" + openContent,
				},
			})
			_, _ = readResp()

			// 2. Read + overwrite closed remote disk file.
			send(map[string]any{
				"jsonrpc": "2.0", "id": 102, "method": "fs/read_text_file",
				"params": map[string]any{"sessionId": "s-remote-1", "path": diskPath},
			})
			diskContent, _ := readResp()
			send(map[string]any{
				"jsonrpc": "2.0", "id": 103, "method": "fs/write_text_file",
				"params": map[string]any{
					"sessionId": "s-remote-1",
					"path":      diskPath,
					"content":   "disk edited:" + diskContent,
				},
			})
			_, _ = readResp()

			// 3. Outside-root read must be rejected with -32602.
			send(map[string]any{
				"jsonrpc": "2.0", "id": 104, "method": "fs/read_text_file",
				"params": map[string]any{"sessionId": "s-remote-1", "path": "/etc/passwd"},
			})
			_, outsideCode := readResp()

			// 4. Create brand-new nested remote file via ACPFS.
			send(map[string]any{
				"jsonrpc": "2.0", "id": 105, "method": "fs/write_text_file",
				"params": map[string]any{
					"sessionId": "s-remote-1",
					"path":      createPath,
					"content":   fmt.Sprintf("outside_err=%d", outsideCode),
				},
			})
			_, _ = readResp()

			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"stopReason": "end_turn"},
			})
		}
	}
}
`
