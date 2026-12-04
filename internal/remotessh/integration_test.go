package remotessh_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/markdown"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/workspace"
)

func buildRemoteBinary(t *testing.T) string {
	t.Helper()
	binName := "huncrow-remote"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", binPath, "../../cmd/huncrow-remote")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build cmd/huncrow-remote: %v\n%s", err, string(out))
	}
	return binPath
}

// cmdPipeRWC wraps a subprocess's stdin/stdout pipes as an io.ReadWriteCloser.
type cmdPipeRWC struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *bytes.Buffer
	once   sync.Once
}

func startRemoteSubprocess(t *testing.T, bin string, args ...string) *cmdPipeRWC {
	t.Helper()
	cmd := exec.Command(bin, args...)
	// Use /bin/sh so env/resolve tests never depend on slow personal .zshrc/.bashrc dotfiles.
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "SHELL=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "SHELL=/bin/sh")
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s %v: %v", bin, args, err)
	}
	p := &cmdPipeRWC{cmd: cmd, stdin: stdin, stdout: stdout, stderr: &stderr}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func (p *cmdPipeRWC) Read(b []byte) (int, error)  { return p.stdout.Read(b) }
func (p *cmdPipeRWC) Write(b []byte) (int, error) { return p.stdin.Write(b) }
func (p *cmdPipeRWC) Kill() {
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}
func (p *cmdPipeRWC) Close() error {
	p.once.Do(func() {
		_ = p.stdin.Close()
		_ = p.stdout.Close()
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		_ = p.cmd.Wait()
	})
	return nil
}

func TestRemoteStdioEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX remote server integration test requires Unix host")
	}

	bin := buildRemoteBinary(t)
	proc := startRemoteSubprocess(t, bin, "stdio")

	ctx := t.Context()
	sess, err := remotessh.ConnectTransport(ctx, proc, remotessh.ConnectOptions{
		Authority:         "dev-box",
		AppVersion:        "0.2.0-test",
		KeepAliveInterval: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("ConnectTransport(stdio): %v (stderr=%s)", err, proc.stderr.String())
	}
	defer sess.Close()

	if sess.State() != remotessh.StateConnected {
		t.Fatalf("State() = %q, want connected", sess.State())
	}
	if _, err := sess.Ping(ctx); err != nil {
		t.Fatalf("Ping() = %v", err)
	}

	parentDir := t.TempDir()
	wsDir := filepath.Join(parentDir, "repo")
	if err := os.MkdirAll(filepath.Join(wsDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	helloPath := filepath.Join(wsDir, "hello.txt")
	if err := os.WriteFile(helloPath, []byte("hello remote world\nsecond line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "README.md"), []byte("# Repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	extPath := filepath.Join(parentDir, "stdlib.go")
	if err := os.WriteFile(extPath, []byte("package stdlib\nconst External = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wb, ws, err := sess.OpenWorkspace(ctx, wsDir, remotessh.RemoteWorkspaceOptions{})
	if err != nil {
		t.Fatalf("OpenWorkspace: %v", err)
	}
	defer ws.Close()

	if !ws.IsRemote() || !ws.Style().IsPOSIX() {
		t.Fatalf("expected remote POSIX workspace: IsRemote=%v IsPOSIX=%v", ws.IsRemote(), ws.Style().IsPOSIX())
	}
	if !strings.HasPrefix(ws.ID(), "ssh://dev-box/") {
		t.Fatalf("ws.ID() = %q, want ssh://dev-box/...", ws.ID())
	}
	if readme := ws.Readme(); filepath.Base(readme) != "README.md" {
		t.Errorf("ws.Readme() = %q, want README.md", readme)
	}

	// Resolve symlinked temp dirs (e.g. /var -> /private/var on macOS) from ws.Root().
	remoteRoot := ws.Root()
	remoteHello := remoteRoot + "/hello.txt"

	t.Run("DocumentLoadCheckSaveAndConflict", func(t *testing.T) {
		f := document.File{Path: remoteHello, Workspace: ws}
		doc, err := f.Load(document.LoadOptions{Context: ctx})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if doc.Text != "hello remote world\nsecond line\n" || doc.ReadOnly {
			t.Fatalf("loaded doc = %q readOnly=%v", doc.Text, doc.ReadOnly)
		}

		// Remote CheckFile (SHA-256 on server without transferring body).
		state, err := f.CheckContext(ctx, doc.Stamp)
		if err != nil || state != document.Unchanged {
			t.Fatalf("CheckContext unchanged = (%v, %v), want (Unchanged, nil)", state, err)
		}

		// Save with matching stamp succeeds.
		savedStamp, err := f.Save("updated text\n", doc.Encoding, doc.EOL, doc.Stamp, document.SaveOptions{Context: ctx})
		if err != nil {
			t.Fatalf("Save: %v", err)
		}

		// Stale stamp triggers ErrConflict.
		if _, err := f.Save("stale overwrite\n", doc.Encoding, doc.EOL, doc.Stamp, document.SaveOptions{Context: ctx}); !errors.Is(err, document.ErrConflict) || !errors.Is(err, workspace.ErrConflict) {
			t.Fatalf("stale Save err = %v, want ErrConflict", err)
		}

		// External modification on remote disk detected by CheckContext.
		if err := os.WriteFile(helloPath, []byte("disk changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		state, err = f.CheckContext(ctx, savedStamp)
		if err != nil || state != document.Modified {
			t.Fatalf("CheckContext modified = (%v, %v), want (Modified, nil)", state, err)
		}

		// Not-found error translates cleanly to os.ErrNotExist.
		if _, err := (document.File{Path: remoteRoot + "/does-not-exist.txt", Workspace: ws}).Load(document.LoadOptions{Context: ctx}); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing Load err = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("LargeAndExternalFiles", func(t *testing.T) {
		// >20 MiB read-only threshold (compressible data transfers quickly over gzipped RPC).
		bigPath := filepath.Join(wsDir, "over20mb.txt")
		bigData := bytes.Repeat([]byte("a"), (20<<20)+16)
		if err := os.WriteFile(bigPath, bigData, 0o644); err != nil {
			t.Fatal(err)
		}
		bigDoc, err := (document.File{Path: remoteRoot + "/over20mb.txt", Workspace: ws}).Load(document.LoadOptions{Context: ctx})
		if err != nil {
			t.Fatalf("Load >20MiB: %v", err)
		}
		if bigDoc.Kind != document.Text || !bigDoc.ReadOnly {
			t.Fatalf(">20MiB doc Kind=%v ReadOnly=%v, want Text/true", bigDoc.Kind, bigDoc.ReadOnly)
		}
		_ = os.Remove(bigPath)

		// >256 MiB sparse file -> TooLarge without transferring bytes.
		hugePath := filepath.Join(wsDir, "over256mb.bin")
		hf, err := os.Create(hugePath)
		if err != nil {
			t.Fatal(err)
		}
		if err := hf.Truncate((256 << 20) + 1); err != nil {
			_ = hf.Close()
			t.Fatal(err)
		}
		_ = hf.Close()
		hugeDoc, err := (document.File{Path: remoteRoot + "/over256mb.bin", Workspace: ws}).Load(document.LoadOptions{Context: ctx})
		if err != nil {
			t.Fatalf("Load >256MiB: %v", err)
		}
		if hugeDoc.Kind != document.TooLarge || !hugeDoc.ReadOnly {
			t.Fatalf(">256MiB doc Kind=%v ReadOnly=%v, want TooLarge/true", hugeDoc.Kind, hugeDoc.ReadOnly)
		}
		_ = os.Remove(hugePath)

		// ExternalRemote read-only outside workspace.
		resolvedExt, _ := filepath.EvalSymlinks(extPath)
		if resolvedExt == "" {
			resolvedExt = extPath
		}
		extFile := document.File{Path: resolvedExt, Workspace: ws, ExternalRemote: true}
		extDoc, err := extFile.Load(document.LoadOptions{Context: ctx})
		if err != nil {
			t.Fatalf("ExternalRemote Load: %v", err)
		}
		if !extDoc.ReadOnly || !strings.Contains(extDoc.Text, "const External = true") {
			t.Fatalf("ExternalRemote doc = %q readOnly=%v", extDoc.Text, extDoc.ReadOnly)
		}
		if st, err := extFile.CheckContext(ctx, extDoc.Stamp); err != nil || st != document.Unchanged {
			t.Fatalf("ExternalRemote CheckContext = (%v, %v), want Unchanged", st, err)
		}
		if _, err := extFile.Save("hack", extDoc.Encoding, extDoc.EOL, extDoc.Stamp, document.SaveOptions{Context: ctx}); !errors.Is(err, document.ErrReadOnly) || !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("ExternalRemote Save err = %v, want ErrReadOnly + ErrPermission", err)
		}
	})

	t.Run("WorkspaceMutationsAndMarkdownPreviewImage", func(t *testing.T) {
		// Create, rename, copy, move, permanent delete.
		if err := ws.CreateDir(remoteRoot + "/newdir"); err != nil {
			t.Fatalf("CreateDir: %v", err)
		}
		if err := ws.CreateFile(remoteRoot + "/newdir/a.txt"); err != nil {
			t.Fatalf("CreateFile: %v", err)
		}
		if err := ws.Rename(remoteRoot+"/newdir/a.txt", remoteRoot+"/newdir/b.txt"); err != nil {
			t.Fatalf("Rename: %v", err)
		}
		copied, err := ws.Copy([]string{remoteRoot + "/newdir/b.txt"}, remoteRoot+"/sub")
		if err != nil || len(copied) != 1 {
			t.Fatalf("Copy = (%v, %v)", copied, err)
		}
		if err := ws.Trash([]string{remoteRoot + "/newdir"}); err != nil {
			t.Fatalf("Trash: %v", err)
		}
		if _, err := ws.StatFile(ctx, remoteRoot+"/newdir"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected deleted newdir, stat err = %v", err)
		}

		// Markdown PreviewImages loading a PNG from remote workspace.
		var pngBuf bytes.Buffer
		img := image.NewRGBA(image.Rect(0, 0, 4, 4))
		img.Set(0, 0, color.RGBA{R: 242, G: 169, B: 59, A: 255})
		if err := png.Encode(&pngBuf, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wsDir, "logo.png"), pngBuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		preview := markdown.NewPreviewImages(ctx, ws, remoteRoot+"/README.md", nil)
		var decoded image.Image
		if err := preview.Load("logo.png", func(got image.Image) { decoded = got }); err != nil {
			t.Fatalf("PreviewImages.Load: %v", err)
		}
		if decoded == nil || decoded.Bounds().Dx() != 4 || decoded.Bounds().Dy() != 4 {
			t.Fatalf("decoded image = %v, want 4x4", decoded)
		}
	})

	t.Run("WorkspaceWatchEvents", func(t *testing.T) {
		watchCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		var (
			mu      sync.Mutex
			changes []workspace.Change
			notify  = make(chan struct{}, 16)
		)
		if err := ws.Watch(watchCtx, func(batch []workspace.Change) {
			mu.Lock()
			changes = append(changes, batch...)
			mu.Unlock()
			select {
			case notify <- struct{}{}:
			default:
			}
		}); err != nil {
			t.Fatalf("ws.Watch: %v", err)
		}

		waitForOp := func(targetPath string, wantOp workspace.ChangeOp) {
			t.Helper()
			deadline := time.After(5 * time.Second)
			for {
				mu.Lock()
				for _, c := range changes {
					if c.Path == targetPath && c.Op == wantOp {
						mu.Unlock()
						return
					}
				}
				mu.Unlock()
				select {
				case <-notify:
				case <-deadline:
					mu.Lock()
					t.Fatalf("timed out waiting for watch %v on %s; got %+v", wantOp, targetPath, changes)
				}
			}
		}

		watchedFile := filepath.Join(wsDir, "watched.txt")
		remoteWatched := remoteRoot + "/watched.txt"
		if err := os.WriteFile(watchedFile, []byte("v1"), 0o644); err != nil {
			t.Fatal(err)
		}
		waitForOp(remoteWatched, workspace.Created)

		// Ensure mtime/size changes for polling watcher on non-Linux hosts.
		if err := os.WriteFile(watchedFile, []byte("v2-longer-content"), 0o644); err != nil {
			t.Fatal(err)
		}
		waitForOp(remoteWatched, workspace.Modified)

		if err := os.Remove(watchedFile); err != nil {
			t.Fatal(err)
		}
		waitForOp(remoteWatched, workspace.Removed)
	})

	t.Run("SearchReplaceIndexAndClientOps", func(t *testing.T) {
		// ListDirs on parentDir finds "repo".
		dirs, err := sess.ListDirs(ctx, parentDir)
		if err != nil {
			t.Fatalf("ListDirs: %v", err)
		}
		if !slices.ContainsFunc(dirs, func(e remoteproto.FSEntry) bool { return e.Name == "repo" && e.IsDir }) {
			t.Fatalf("ListDirs(%s) missing repo: %+v", parentDir, dirs)
		}

		// DetectShells & ResolveLink & ResolveEnv.
		shells, err := sess.DetectShells(ctx, wb.HandleID())
		if err != nil || len(shells) == 0 {
			t.Fatalf("DetectShells = (%v, %v)", shells, err)
		}
		linkRes, err := sess.ResolveLink(ctx, remoteproto.ResolveLinkParams{
			WorkspaceID: wb.HandleID(),
			Link:        "README.md:1",
			Cwd:         remoteRoot,
		})
		if err != nil || !linkRes.Found || linkRes.Line != 1 {
			t.Fatalf("ResolveLink = (%+v, %v)", linkRes, err)
		}
		env, err := sess.ResolveEnv(ctx, wb.HandleID(), 3*time.Second)
		if err != nil || len(env) == 0 {
			t.Fatalf("ResolveEnv = (len=%d, %v)", len(env), err)
		}

		// SearchRun + SearchReplace + IndexSnapshot.
		if err := os.WriteFile(filepath.Join(wsDir, "search_target.txt"), []byte("foo alpha\nfoo beta\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var results []remoteproto.SearchResultNotification
		summary, err := sess.SearchRun(ctx, remoteproto.SearchRunParams{
			WorkspaceID: wb.HandleID(),
			Pattern:     "foo",
		}, func(n remoteproto.SearchResultNotification) {
			results = append(results, n)
		})
		if err != nil {
			t.Fatalf("SearchRun: %v", err)
		}
		if summary.Files != 1 || summary.Matches != 2 || len(results) != 1 {
			t.Fatalf("SearchRun summary=%+v results=%+v", summary, results)
		}

		repRes, err := sess.SearchReplace(ctx, remoteproto.SearchReplaceParams{
			WorkspaceID: wb.HandleID(),
			Pattern:     "foo",
			Replacement: "bar",
			Targets: []remoteproto.SearchReplaceTargetDTO{
				{Path: results[0].Path, Stamp: results[0].Stamp},
			},
		})
		if err != nil {
			t.Fatalf("SearchReplace: %v", err)
		}
		if repRes.Files != 1 || repRes.Replacements != 2 {
			t.Fatalf("SearchReplace = %+v", repRes)
		}
		afterRep, err := os.ReadFile(filepath.Join(wsDir, "search_target.txt"))
		if err != nil || string(afterRep) != "bar alpha\nbar beta\n" {
			t.Fatalf("after SearchReplace = %q, err=%v", string(afterRep), err)
		}

		snap, err := sess.IndexSnapshot(ctx, remoteproto.IndexSnapshotParams{
			WorkspaceID: wb.HandleID(),
		})
		if err != nil {
			t.Fatalf("IndexSnapshot: %v", err)
		}
		if snap.Root != remoteRoot || !slices.Contains(snap.Files, "search_target.txt") {
			t.Fatalf("IndexSnapshot = (root=%q, files=%v), want root=%q containing search_target.txt", snap.Root, snap.Files, remoteRoot)
		}

		// SetRestricted toggles restricted mode seamlessly.
		if err := sess.SetRestricted(ctx, wb.HandleID(), true); err != nil {
			t.Fatalf("SetRestricted(true): %v", err)
		}
		if _, err := sess.ResolveEnv(ctx, wb.HandleID(), 2*time.Second); !errors.Is(err, remoteproto.ErrRestricted) {
			t.Fatalf("restricted ResolveEnv err = %v, want ErrRestricted", err)
		}
		if _, err := sess.OpenPTY(ctx, remotessh.PTYOptions{WorkspaceID: wb.HandleID(), Shell: "/bin/sh"}); !errors.Is(err, remoteproto.ErrRestricted) {
			t.Fatalf("restricted OpenPTY err = %v, want ErrRestricted", err)
		}
		if err := sess.SetRestricted(ctx, wb.HandleID(), false); err != nil {
			t.Fatalf("SetRestricted(false): %v", err)
		}
		if _, err := sess.ResolveEnv(ctx, wb.HandleID(), 2*time.Second); err != nil {
			t.Fatalf("unrestricted ResolveEnv err = %v", err)
		}
	})
}

func TestRemoteDaemonProxyReconnectAndPTY(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX daemon/PTY reconnect integration test requires Unix host")
	}

	bin := buildRemoteBinary(t)

	// Keep Unix socket path short for macOS 104-byte sun_path limit.
	sockDir, err := os.MkdirTemp("/tmp", "hc-e2e-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "d.sock")
	tokenFile := filepath.Join(sockDir, "d.tok")
	token := strings.Repeat("ab", 32)
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		proxyMu    sync.Mutex
		curProxy   *cmdPipeRWC
		dialCount  int
		statesMu   sync.Mutex
		states     []remotessh.SessionState
		disconnect = make(chan error, 4)
	)

	ctx := t.Context()
	sess, err := remotessh.Connect(ctx, remotessh.ConnectOptions{
		Authority:         "daemon-host",
		AppVersion:        "0.2.0-test",
		Token:             token,
		KeepAliveInterval: 100 * time.Millisecond,
		DialTransport: func(context.Context) (io.ReadWriteCloser, error) {
			proxyMu.Lock()
			defer proxyMu.Unlock()
			dialCount++
			p := startRemoteSubprocess(t, bin, "proxy", "--socket", sockPath, "--token-file", tokenFile, "--idle-timeout", "30s")
			curProxy = p
			return p, nil
		},
		OnStateChange: func(st remotessh.SessionState, _ error) {
			statesMu.Lock()
			states = append(states, st)
			statesMu.Unlock()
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

	daemonID := sess.Info().DaemonID
	if daemonID == "" {
		t.Fatal("expected non-empty DaemonID")
	}

	// Open workspace + watch to verify watch survives reconnect.
	wsDir := t.TempDir()
	_, ws, err := sess.OpenWorkspace(ctx, wsDir, remotessh.RemoteWorkspaceOptions{})
	if err != nil {
		t.Fatalf("OpenWorkspace: %v", err)
	}
	defer ws.Close()
	remoteRoot := ws.Root()

	watchCh := make(chan workspace.Change, 32)
	if err := ws.Watch(ctx, func(batch []workspace.Change) {
		for _, c := range batch {
			select {
			case watchCh <- c:
			default:
			}
		}
	}); err != nil {
		t.Fatalf("ws.Watch: %v", err)
	}

	// Open live remote PTY running /bin/sh.
	ptyConn, err := sess.OpenPTY(ctx, remotessh.PTYOptions{
		Dir:        remoteRoot,
		Shell:      "/bin/sh",
		Cols:       80,
		Rows:       24,
		CellWidth:  8,
		CellHeight: 16,
	})
	if err != nil {
		t.Fatalf("OpenPTY: %v", err)
	}
	defer ptyConn.Close()

	exitedCode := make(chan int, 1)
	ptyConn.OnExit(func(code int) {
		select {
		case exitedCode <- code:
		default:
		}
	})

	// Continuous background reader mimicking MyGo plugins/terminal.
	var (
		outMu     sync.Mutex
		outBuf    bytes.Buffer
		outNotify = make(chan struct{}, 64)
		readDone  = make(chan error, 1)
	)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := ptyConn.Read(buf)
			if n > 0 {
				outMu.Lock()
				outBuf.Write(buf[:n])
				outMu.Unlock()
				select {
				case outNotify <- struct{}{}:
				default:
				}
			}
			if rerr != nil {
				readDone <- rerr
				return
			}
		}
	}()

	waitOutput := func(substr string) {
		t.Helper()
		deadline := time.After(6 * time.Second)
		for {
			outMu.Lock()
			got := outBuf.String()
			outMu.Unlock()
			if strings.Contains(got, substr) {
				return
			}
			select {
			case <-outNotify:
			case rerr := <-readDone:
				outMu.Lock()
				t.Fatalf("PTY reader exited early (%v) before seeing %q; output=%q", rerr, substr, outBuf.String())
			case <-deadline:
				outMu.Lock()
				t.Fatalf("timed out waiting for PTY output %q; got=%q", substr, outBuf.String())
			}
		}
	}

	// Verify ResizePixels and shell state before disconnect.
	if err := ptyConn.ResizePixels(100, 30, 9, 18); err != nil {
		t.Fatalf("ResizePixels: %v", err)
	}
	if _, err := ptyConn.Write([]byte("HUNCROW_PERSIST=survived_reconnect\necho SIZE:$(stty size)\necho BEFORE:$HUNCROW_PERSIST\n")); err != nil {
		t.Fatalf("PTY write before disconnect: %v", err)
	}
	waitOutput("SIZE:30 100")
	waitOutput("BEFORE:survived_reconnect")

	// Simulate abrupt SSH drop by killing the first proxy subprocess.
	proxyMu.Lock()
	firstProxy := curProxy
	proxyMu.Unlock()
	firstProxy.Kill()

	select {
	case <-disconnect:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for OnDisconnect after killing proxy")
	}

	// Verify PTY reader did NOT die on disconnect.
	select {
	case rerr := <-readDone:
		t.Fatalf("PTY reader died on transient disconnect: %v", rerr)
	default:
	}

	// Reconnect spawns a second proxy to the SAME daemon, reattaching PTY & watch.
	if err := sess.Reconnect(ctx); err != nil {
		t.Fatalf("Reconnect: %v", err)
	}
	if sess.State() != remotessh.StateConnected {
		t.Fatalf("State after Reconnect = %q, want connected", sess.State())
	}
	if sess.Info().DaemonID != daemonID {
		t.Fatalf("DaemonID changed across reconnect: got %q, want %q", sess.Info().DaemonID, daemonID)
	}

	// Send a command to the SAME RemotePTYConn — shell variable proves it's the exact same live shell!
	if _, err := ptyConn.Write([]byte("echo AFTER:$HUNCROW_PERSIST\n")); err != nil {
		t.Fatalf("PTY write after reconnect: %v", err)
	}
	waitOutput("AFTER:survived_reconnect")

	// Verify re-subscribed workspace watch delivers post-reconnect file creation.
	postFile := filepath.Join(wsDir, "after_reconnect.txt")
	if err := os.WriteFile(postFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-watchCh:
			if ev.Path == remoteRoot+"/after_reconnect.txt" && ev.Op == workspace.Created {
				goto watchOK
			}
		case <-deadline:
			t.Fatal("timed out waiting for post-reconnect watch event")
		}
	}
watchOK:

	// Exit shell with status 42 and confirm OnExit + clean EOF.
	if _, err := ptyConn.Write([]byte("exit 42\n")); err != nil {
		t.Fatalf("PTY exit write: %v", err)
	}
	select {
	case code := <-exitedCode:
		if code != 42 {
			t.Fatalf("PTY exit code = %d, want 42", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for PTY OnExit")
	}
	select {
	case rerr := <-readDone:
		if !errors.Is(rerr, io.EOF) {
			t.Fatalf("PTY reader end err = %v, want io.EOF", rerr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for PTY reader EOF after exit")
	}
}
