package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

type testClient struct {
	mux *remoteproto.Mux
	rpc *remoteproto.RPCConn
}

func startInProcessServer(t *testing.T, token string) (*testClient, *Server) {
	t.Helper()
	cConn, sConn := net.Pipe()
	srv := newServer(serverOptions{
		Token:     token,
		Version:   "test-ver",
		SingleUse: true,
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.ServeConn(ctx, sConn)
	}()

	cMux := remoteproto.NewMux(cConn, false)
	cRPC := remoteproto.NewRPCConnFromMux(cMux)
	t.Cleanup(func() {
		cancel()
		_ = cRPC.Close()
		_ = cMux.Close()
		_ = srv.Close()
		<-done
	})
	return &testClient{mux: cMux, rpc: cRPC}, srv
}

func (c *testClient) hello(t *testing.T, token string) remoteproto.HelloResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var res remoteproto.HelloResult
	err := c.rpc.Call(ctx, remoteproto.MethodHello, remoteproto.HelloParams{
		ProtocolVersion: remoteproto.ProtocolVersion,
		AppVersion:      "test-client",
		Token:           token,
	}, &res)
	if err != nil {
		t.Fatalf("hello failed: %v", err)
	}
	return res
}

func TestServerAuthAndHandshake(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	client, _ := startInProcessServer(t, secret)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// Unauthenticated call before hello must be rejected.
	if err := client.rpc.Call(ctx, remoteproto.MethodTermDetectShell, nil, nil); !errors.Is(err, remoteproto.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized before hello, got %v", err)
	}

	// Wrong token must be rejected.
	err := client.rpc.Call(ctx, remoteproto.MethodHello, remoteproto.HelloParams{
		ProtocolVersion: remoteproto.ProtocolVersion,
		Token:           "wrong-token",
	}, nil)
	if !errors.Is(err, remoteproto.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized on wrong token, got %v", err)
	}

	// Valid token succeeds.
	res := client.hello(t, secret)
	if res.OS != runtime.GOOS || res.Arch != runtime.GOARCH || res.DaemonID == "" || res.PID == 0 {
		t.Fatalf("unexpected hello result: %+v", res)
	}
}

func TestServerWorkspaceFSAndWatch(t *testing.T) {
	client, _ := startInProcessServer(t, "")
	client.hello(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	rootDir := t.TempDir()
	extDir := t.TempDir()
	extFile := filepath.Join(extDir, "stdlib.go")
	if err := os.WriteFile(extFile, []byte("package stdlib\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "README.md"), []byte("# Hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var openRes remoteproto.WorkspaceOpenResult
	if err := client.rpc.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{Root: rootDir}, &openRes); err != nil {
		t.Fatalf("workspace/open: %v", err)
	}
	wsID := openRes.WorkspaceID

	// Readme discovery.
	var readmeRes remoteproto.ReadmeResult
	if err := client.rpc.Call(ctx, remoteproto.MethodFSReadme, remoteproto.ReadmeParams{WorkspaceID: wsID}, &readmeRes); err != nil {
		t.Fatalf("fs/readme: %v", err)
	}
	if filepath.Base(readmeRes.Path) != "README.md" {
		t.Fatalf("readme = %q, want README.md", readmeRes.Path)
	}

	// Mutate: createDir + createFile.
	if err := client.rpc.Call(ctx, remoteproto.MethodFSMutate, remoteproto.MutateParams{
		WorkspaceID: wsID, Op: remoteproto.MutateCreateDir, Path: "src",
	}, nil); err != nil {
		t.Fatalf("createDir: %v", err)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodFSMutate, remoteproto.MutateParams{
		WorkspaceID: wsID, Op: remoteproto.MutateCreateFile, Path: "src/app.go",
	}, nil); err != nil {
		t.Fatalf("createFile: %v", err)
	}

	// WriteFile update with conflict check.
	var statRes remoteproto.StatFileResult
	if err := client.rpc.Call(ctx, remoteproto.MethodFSStatFile, remoteproto.StatFileParams{
		WorkspaceID: wsID, Path: "src/app.go", IncludeSum: true,
	}, &statRes); err != nil {
		t.Fatalf("statFile: %v", err)
	}

	v1 := []byte("package main\nfunc main() {}\n")
	var writeRes remoteproto.WriteFileResult
	if err := client.rpc.Call(ctx, remoteproto.MethodFSWriteFile, remoteproto.WriteFileParams{
		WorkspaceID: wsID, Path: "src/app.go", Data: v1, Expect: &statRes.Stamp,
	}, &writeRes); err != nil {
		t.Fatalf("writeFile v1: %v", err)
	}

	// ReadFile back and verify bytes + stamp.
	var readRes remoteproto.ReadFileResult
	if err := client.rpc.Call(ctx, remoteproto.MethodFSReadFile, remoteproto.ReadFileParams{
		WorkspaceID: wsID, Path: "src/app.go",
	}, &readRes); err != nil {
		t.Fatalf("readFile: %v", err)
	}
	if !bytes.Equal(readRes.Data, v1) || readRes.Stamp.Sum != writeRes.Stamp.Sum {
		t.Fatalf("readFile mismatch: data=%q sum=%x", readRes.Data, readRes.Stamp.Sum)
	}

	// CheckFile unchanged -> external change -> modified -> stale write conflict!
	var checkRes remoteproto.CheckFileResult
	if err := client.rpc.Call(ctx, remoteproto.MethodFSCheckFile, remoteproto.CheckFileParams{
		WorkspaceID: wsID, Path: "src/app.go", Expect: readRes.Stamp,
	}, &checkRes); err != nil {
		t.Fatalf("checkFile unchanged: %v", err)
	}
	if checkRes.State != remoteproto.FileUnchanged {
		t.Fatalf("expected unchanged, got %s", checkRes.State)
	}

	if err := os.WriteFile(filepath.Join(openRes.Root, "src/app.go"), []byte("external edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodFSCheckFile, remoteproto.CheckFileParams{
		WorkspaceID: wsID, Path: "src/app.go", Expect: readRes.Stamp,
	}, &checkRes); err != nil {
		t.Fatalf("checkFile modified: %v", err)
	}
	if checkRes.State != remoteproto.FileModified {
		t.Fatalf("expected modified, got %s", checkRes.State)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodFSWriteFile, remoteproto.WriteFileParams{
		WorkspaceID: wsID, Path: "src/app.go", Data: []byte("stale"), Expect: &readRes.Stamp,
	}, nil); !errors.Is(err, remoteproto.ErrConflict) {
		t.Fatalf("expected ErrConflict on stale stamp write, got %v", err)
	}

	// StatBatch covers existing + missing.
	var batchRes remoteproto.StatBatchResult
	if err := client.rpc.Call(ctx, remoteproto.MethodFSStatBatch, remoteproto.StatBatchParams{
		WorkspaceID: wsID, Paths: []string{"src/app.go", "missing.txt"}, IncludeSum: false,
	}, &batchRes); err != nil {
		t.Fatalf("statBatch: %v", err)
	}
	if !batchRes.Files["src/app.go"].Exists || batchRes.Files["missing.txt"].Exists {
		t.Fatalf("unexpected statBatch result: %+v", batchRes.Files)
	}

	// Outside-workspace path rejected by fs/readFile, allowed read-only by fs/readExternal.
	if err := client.rpc.Call(ctx, remoteproto.MethodFSReadFile, remoteproto.ReadFileParams{
		WorkspaceID: wsID, Path: extFile,
	}, nil); !errors.Is(err, remoteproto.ErrOutsideWorkspace) {
		t.Fatalf("expected ErrOutsideWorkspace, got %v", err)
	}
	var extRead remoteproto.ReadFileResult
	if err := client.rpc.Call(ctx, remoteproto.MethodFSReadExternal, remoteproto.ReadFileParams{
		Path: extFile,
	}, &extRead); err != nil {
		t.Fatalf("fs/readExternal: %v", err)
	}
	if !extRead.ReadOnly || string(extRead.Data) != "package stdlib\n" {
		t.Fatalf("unexpected readExternal result: %+v", extRead)
	}

	// Rename, copy, move, remove, list.
	if err := client.rpc.Call(ctx, remoteproto.MethodFSMutate, remoteproto.MutateParams{
		WorkspaceID: wsID, Op: remoteproto.MutateRename, From: "src/app.go", To: "src/main.go",
	}, nil); err != nil {
		t.Fatalf("rename: %v", err)
	}
	var copyRes remoteproto.MutateResult
	if err := client.rpc.Call(ctx, remoteproto.MethodFSMutate, remoteproto.MutateParams{
		WorkspaceID: wsID, Op: remoteproto.MutateCopy, Sources: []string{"src/main.go"}, DstDir: "src",
	}, &copyRes); err != nil || len(copyRes.Paths) != 1 {
		t.Fatalf("copy: res=%+v err=%v", copyRes, err)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodFSMutate, remoteproto.MutateParams{
		WorkspaceID: wsID, Op: remoteproto.MutateRemove, Sources: copyRes.Paths, Permanent: true,
	}, nil); err != nil {
		t.Fatalf("remove: %v", err)
	}
	var listRes remoteproto.ListResult
	if err := client.rpc.Call(ctx, remoteproto.MethodFSList, remoteproto.ListParams{
		WorkspaceID: wsID, Dir: "src",
	}, &listRes); err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(listRes.Entries) != 1 || listRes.Entries[0].Name != "main.go" {
		t.Fatalf("unexpected list entries: %+v", listRes.Entries)
	}

	// Watch notifications.
	watchCh := make(chan remoteproto.WatchEventNotification, 8)
	client.rpc.HandleNotification(remoteproto.NotifyWatchEvents, func(_ context.Context, raw json.RawMessage) {
		var n remoteproto.WatchEventNotification
		if json.Unmarshal(raw, &n) == nil {
			watchCh <- n
		}
	})
	var watchStart remoteproto.WatchStartResult
	if err := client.rpc.Call(ctx, remoteproto.MethodWatchStart, remoteproto.WatchStartParams{WorkspaceID: wsID}, &watchStart); err != nil {
		t.Fatalf("watch/start: %v", err)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodWatchDirs, remoteproto.WatchDirsParams{
		WorkspaceID: wsID, Dirs: []string{openRes.Root},
	}, nil); err != nil {
		t.Fatalf("watch/dirs: %v", err)
	}
	if err := os.WriteFile(filepath.Join(openRes.Root, "watched.txt"), []byte("ping"), 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(4 * time.Second)
	sawWatch := false
	for !sawWatch {
		select {
		case n := <-watchCh:
			for _, ev := range n.Events {
				if filepath.Base(ev.Path) == "watched.txt" {
					sawWatch = true
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for watch/events notification")
		}
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodWatchStop, remoteproto.WatchStopParams{
		WorkspaceID: wsID, WatchID: watchStart.WatchID,
	}, nil); err != nil {
		t.Fatalf("watch/stop: %v", err)
	}
}

func TestServerSearchReplaceAndIndex(t *testing.T) {
	client, _ := startInProcessServer(t, "")
	client.hello(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	rootDir := t.TempDir()
	fileA := filepath.Join(rootDir, "a.go")
	fileB := filepath.Join(rootDir, "b.go")
	if err := os.WriteFile(fileA, []byte("package a\nconst greeting = \"hello\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("package b\nconst other = \"world\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var openRes remoteproto.WorkspaceOpenResult
	if err := client.rpc.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{Root: rootDir}, &openRes); err != nil {
		t.Fatalf("workspace/open: %v", err)
	}

	var mu sync.Mutex
	var results []remoteproto.SearchResultNotification
	client.rpc.HandleNotification(remoteproto.NotifySearchResult, func(_ context.Context, raw json.RawMessage) {
		var n remoteproto.SearchResultNotification
		if json.Unmarshal(raw, &n) == nil {
			mu.Lock()
			results = append(results, n)
			mu.Unlock()
		}
	})

	var summary remoteproto.SearchSummaryResult
	if err := client.rpc.Call(ctx, remoteproto.MethodSearchRun, remoteproto.SearchRunParams{
		WorkspaceID: openRes.WorkspaceID,
		SearchID:    "s1",
		Pattern:     "hello",
	}, &summary); err != nil {
		t.Fatalf("search/run: %v", err)
	}
	if summary.Files != 1 || summary.Matches != 1 {
		t.Fatalf("unexpected search summary: %+v", summary)
	}

	// Wait briefly for ordered notification worker to deliver search/result.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(results)
		mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	if len(results) != 1 || results[0].SearchID != "s1" {
		mu.Unlock()
		t.Fatalf("expected 1 search notification, got %+v", results)
	}
	target := remoteproto.SearchReplaceTargetDTO{Path: results[0].Path, Stamp: results[0].Stamp}
	mu.Unlock()

	// Replace using the stamp returned by search/run.
	var replRes remoteproto.SearchReplaceResult
	if err := client.rpc.Call(ctx, remoteproto.MethodSearchReplace, remoteproto.SearchReplaceParams{
		WorkspaceID: openRes.WorkspaceID,
		Pattern:     "hello",
		Replacement: "bonjour",
		Targets:     []remoteproto.SearchReplaceTargetDTO{target},
	}, &replRes); err != nil {
		t.Fatalf("search/replace: %v", err)
	}
	if replRes.Files != 1 || replRes.Replacements != 1 {
		t.Fatalf("unexpected replace result: %+v", replRes)
	}
	gotA, _ := os.ReadFile(fileA)
	if !strings.Contains(string(gotA), "bonjour") {
		t.Fatalf("fileA not updated: %q", string(gotA))
	}

	// Index snapshot.
	var idxRes remoteproto.IndexSnapshotResult
	if err := client.rpc.Call(ctx, remoteproto.MethodIndexSnapshot, remoteproto.IndexSnapshotParams{
		WorkspaceID: openRes.WorkspaceID,
	}, &idxRes); err != nil {
		t.Fatalf("index/snapshot: %v", err)
	}
	if len(idxRes.Files) != 2 {
		t.Fatalf("expected 2 indexed files, got %+v", idxRes.Files)
	}
}

func TestServerRestrictedMode(t *testing.T) {
	client, _ := startInProcessServer(t, "")
	client.hello(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	rootDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(rootDir, "note.txt"), []byte("safe read"), 0o644); err != nil {
		t.Fatal(err)
	}

	var openRes remoteproto.WorkspaceOpenResult
	if err := client.rpc.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{
		Root:       rootDir,
		Restricted: true,
	}, &openRes); err != nil {
		t.Fatalf("workspace/open restricted: %v", err)
	}

	// Privileged exec/env features must be rejected with ErrRestricted.
	s, err := client.mux.OpenStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := client.rpc.Call(ctx, remoteproto.MethodPTYOpen, remoteproto.PTYOpenParams{
		WorkspaceID: openRes.WorkspaceID, StreamID: s.ID(),
	}, nil); !errors.Is(err, remoteproto.ErrRestricted) {
		t.Fatalf("expected ErrRestricted for pty/open, got %v", err)
	}
	if err := client.rpc.Call(ctx, remoteproto.MethodEnvResolve, remoteproto.EnvResolveParams{
		WorkspaceID: openRes.WorkspaceID,
	}, nil); !errors.Is(err, remoteproto.ErrRestricted) {
		t.Fatalf("expected ErrRestricted for env/resolve, got %v", err)
	}
	for _, method := range []string{remoteproto.MethodGitRun, remoteproto.MethodLSPStart, remoteproto.MethodFormatRun} {
		if err := client.rpc.Call(ctx, method, map[string]string{"workspaceId": openRes.WorkspaceID}, nil); !errors.Is(err, remoteproto.ErrRestricted) {
			t.Fatalf("expected ErrRestricted for %s, got %v", method, err)
		}
	}

	// Safe FS reads still succeed in restricted mode.
	var readRes remoteproto.ReadFileResult
	if err := client.rpc.Call(ctx, remoteproto.MethodFSReadFile, remoteproto.ReadFileParams{
		WorkspaceID: openRes.WorkspaceID, Path: "note.txt",
	}, &readRes); err != nil || string(readRes.Data) != "safe read" {
		t.Fatalf("safe readFile in restricted mode failed: res=%+v err=%v", readRes, err)
	}
}

func TestServerTerminalHelpers(t *testing.T) {
	client, _ := startInProcessServer(t, "")
	client.hello(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var shells remoteproto.DetectShellsResult
	if err := client.rpc.Call(ctx, remoteproto.MethodTermDetectShell, nil, &shells); err != nil {
		t.Fatalf("term/detectShells: %v", err)
	}
	if len(shells.Shells) == 0 {
		t.Fatal("expected at least one detected shell")
	}

	rootDir := t.TempDir()
	f := filepath.Join(rootDir, "foo.go")
	if err := os.WriteFile(f, []byte("package foo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var link remoteproto.ResolveLinkResult
	if err := client.rpc.Call(ctx, remoteproto.MethodTermResolveLink, remoteproto.ResolveLinkParams{
		Link: "foo.go:12:4", Cwd: rootDir,
	}, &link); err != nil {
		t.Fatalf("term/resolveLink: %v", err)
	}
	if !link.Found || link.Line != 12 || link.Column != 4 || filepath.Base(link.Path) != "foo.go" {
		t.Fatalf("unexpected resolveLink: %+v", link)
	}
}

func TestDaemonPersistenceReattachAndIdleShutdown(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("unix daemon + PTY test")
	}

	// Use short /tmp dir to stay well under Unix socket sun_path (104-byte) limit on macOS.
	sockDir, err := os.MkdirTemp("", "hc-d-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	subDir := filepath.Join(sockDir, "run")
	sockPath := filepath.Join(subDir, "agent.sock")
	tokenFile := filepath.Join(subDir, "agent.token")

	daemonCtx, daemonCancel := context.WithCancel(t.Context())
	defer daemonCancel()
	ready := make(chan struct{})
	daemonErr := make(chan error, 1)
	go func() {
		daemonErr <- runDaemon(daemonCtx, daemonConfig{
			SocketPath:  sockPath,
			TokenFile:   tokenFile,
			IdleTimeout: 300 * time.Millisecond,
			OnReady:     func() { close(ready) },
		})
	}()

	select {
	case <-ready:
	case err := <-daemonErr:
		t.Fatalf("daemon exited before ready: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("daemon failed to start")
	}

	// Verify 0700 directory and 0600 socket/token permissions.
	if info, err := os.Stat(subDir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("socket dir perms = %v (err=%v), want 0700", info.Mode().Perm(), err)
	}
	if info, err := os.Stat(tokenFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("token file perms = %v (err=%v), want 0600", info.Mode().Perm(), err)
	}
	tokBytes, err := os.ReadFile(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(tokBytes))
	if len(token) != 64 {
		t.Fatalf("expected 64-char (256-bit) hex token, got len=%d", len(token))
	}

	dial := func() (*remoteproto.Mux, *remoteproto.RPCConn, remoteproto.HelloResult) {
		conn, err := net.DialTimeout("unix", sockPath, 2*time.Second)
		if err != nil {
			t.Fatalf("dial daemon: %v", err)
		}
		m := remoteproto.NewMux(conn, false)
		r := remoteproto.NewRPCConnFromMux(m)
		var hello remoteproto.HelloResult
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := r.Call(ctx, remoteproto.MethodHello, remoteproto.HelloParams{
			ProtocolVersion: remoteproto.ProtocolVersion,
			Token:           token,
		}, &hello); err != nil {
			t.Fatalf("daemon hello: %v", err)
		}
		return m, r, hello
	}

	// Client 1 opens a PTY and disconnects while the shell stays running.
	m1, r1, h1 := dial()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	st1, err := m1.OpenStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ptyRes remoteproto.PTYOpenResult
	if err := r1.Call(ctx, remoteproto.MethodPTYOpen, remoteproto.PTYOpenParams{
		StreamID: st1.ID(),
		Shell:    "/bin/sh",
		Dir:      sockDir,
		Cols:     80,
		Rows:     24,
	}, &ptyRes); err != nil {
		t.Fatalf("pty/open client 1: %v", err)
	}
	_, _ = st1.Write([]byte("echo SESSION_ONE\n"))
	buf := make([]byte, 4096)
	var out1 bytes.Buffer
	for !strings.Contains(out1.String(), "SESSION_ONE") {
		n, err := st1.Read(buf)
		if err != nil {
			t.Fatalf("read client 1 pty: %v", err)
		}
		out1.Write(buf[:n])
	}

	// Disconnect client 1 (daemon stays alive for IdleTimeout=300ms).
	_ = r1.Close()
	_ = m1.Close()

	// Client 2 reconnects within idle timeout and reattaches to the SAME PTY!
	m2, r2, h2 := dial()
	if h2.DaemonID != h1.DaemonID {
		t.Fatalf("daemon ID changed across reconnect: %q vs %q", h1.DaemonID, h2.DaemonID)
	}
	st2, err := m2.OpenStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var reattachRes remoteproto.PTYOpenResult
	if err := r2.Call(ctx, remoteproto.MethodPTYOpen, remoteproto.PTYOpenParams{
		PTYID:    ptyRes.PTYID,
		StreamID: st2.ID(),
		Cols:     90,
		Rows:     30,
	}, &reattachRes); err != nil {
		t.Fatalf("pty/open reattach client 2: %v", err)
	}
	if !reattachRes.Reattached || reattachRes.PID != ptyRes.PID {
		t.Fatalf("unexpected reattach result: %+v", reattachRes)
	}

	_, _ = st2.Write([]byte("echo SESSION_TWO\nexit 0\n"))
	out2, _ := io.ReadAll(st2)
	if !strings.Contains(string(out2), "SESSION_TWO") {
		t.Fatalf("reattached PTY missing SESSION_TWO output:\n%s", string(out2))
	}

	// Disconnect client 2 and verify idle timeout shuts down daemon cleanly!
	_ = r2.Close()
	_ = m2.Close()

	select {
	case err := <-daemonErr:
		if err != nil {
			t.Fatalf("daemon returned error on idle exit: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("daemon did not exit after idle timeout")
	}
	if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("expected daemon socket to be cleaned up, stat err=%v", err)
	}
}

func TestProxyAutoStartsDaemonAndBridges(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("unix proxy test")
	}

	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "huncrow-remote-test")
	build := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build huncrow-remote for proxy test: %v\n%s", err, out)
	}

	sockDir, err := os.MkdirTemp("", "hc-p-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "daemon.sock")
	tokenFile := filepath.Join(sockDir, "daemon.token")

	// Bridge client <-> proxy via in-memory pipes simulating SSH stdin/stdout.
	clientToProxyR, clientToProxyW := io.Pipe()
	proxyToClientR, proxyToClientW := io.Pipe()

	proxyCtx, proxyCancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer proxyCancel()

	proxyDone := make(chan error, 1)
	go func() {
		err := runProxy(proxyCtx, proxyConfig{
			SocketPath:   sockPath,
			TokenFile:    tokenFile,
			IdleTimeout:  2 * time.Second,
			DaemonBinary: binPath,
		}, clientToProxyR, proxyToClientW)
		_ = proxyToClientW.Close()
		proxyDone <- err
	}()

	// Wait until daemon socket and token file are auto-created by proxy.
	deadline := time.Now().Add(5 * time.Second)
	var token string
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(tokenFile); err == nil && len(strings.TrimSpace(string(data))) > 0 {
			token = strings.TrimSpace(string(data))
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if token == "" {
		t.Fatal("proxy did not create token file for auto-started daemon")
	}

	clientRWC := &pipeRWC{r: proxyToClientR, w: clientToProxyW}
	mux := remoteproto.NewMux(clientRWC, false)
	rpc := remoteproto.NewRPCConnFromMux(mux)

	var hello remoteproto.HelloResult
	if err := rpc.Call(proxyCtx, remoteproto.MethodHello, remoteproto.HelloParams{
		ProtocolVersion: remoteproto.ProtocolVersion,
		Token:           token,
	}, &hello); err != nil {
		t.Fatalf("hello via proxy failed: %v", err)
	}
	if hello.DaemonID == "" {
		t.Fatalf("empty DaemonID via proxy: %+v", hello)
	}

	// Shut down the auto-started daemon cleanly so no background process lingers.
	if err := rpc.Call(proxyCtx, remoteproto.MethodShutdown, nil, nil); err != nil {
		t.Fatalf("shutdown via proxy: %v", err)
	}
	_ = rpc.Close()
	_ = mux.Close()

	select {
	case err := <-proxyDone:
		if err != nil {
			t.Fatalf("proxy exited with error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("proxy did not exit cleanly after shutdown")
	}
}

type pipeRWC struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (p *pipeRWC) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *pipeRWC) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pipeRWC) Close() error                { return errors.Join(p.w.Close(), p.r.Close()) }

func TestCLIVersionAndStdio(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := runCLI([]string{"version"}, io.NopCloser(bytes.NewReader(nil)), &out, &errBuf)
	if code != 0 {
		t.Fatalf("version exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "huncrow-remote ") || !strings.Contains(out.String(), runtime.GOOS+"/"+runtime.GOARCH) {
		t.Fatalf("unexpected version output: %q", out.String())
	}

	// Test stdio subcommand end-to-end with token authentication.
	clientToSrvR, clientToSrvW := io.Pipe()
	srvToClientR, srvToClientW := io.Pipe()

	const tok = "stdio-secret-token"
	done := make(chan int, 1)
	go func() {
		var stderr bytes.Buffer
		done <- runCLI([]string{"stdio", "--token", tok}, clientToSrvR, srvToClientW, &stderr)
		_ = srvToClientW.Close()
	}()

	mux := remoteproto.NewMux(&pipeRWC{r: srvToClientR, w: clientToSrvW}, false)
	rpc := remoteproto.NewRPCConnFromMux(mux)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var hello remoteproto.HelloResult
	if err := rpc.Call(ctx, remoteproto.MethodHello, remoteproto.HelloParams{
		ProtocolVersion: remoteproto.ProtocolVersion,
		Token:           tok,
	}, &hello); err != nil {
		t.Fatalf("stdio hello: %v", err)
	}
	if hello.OS != runtime.GOOS {
		t.Fatalf("stdio hello OS = %q want %q", hello.OS, runtime.GOOS)
	}

	_ = rpc.Close()
	_ = mux.Close()

	select {
	case exitCode := <-done:
		if exitCode != 0 {
			t.Fatalf("stdio exited with code %d", exitCode)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stdio command did not exit after client closed")
	}
}
