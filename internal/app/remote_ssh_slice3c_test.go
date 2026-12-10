package app

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/locales"
)

func openTestRemoteWorkbench(t *testing.T, projDir string) (*Workbench, func(), *remotessh.Session) {
	t.Helper()
	w, drain := newSyncWorkbench(t, Options{StateDir: t.TempDir(), AppVersion: "0.0.0-test"})
	sess := startTestRemoteSession(t, "testbox")
	w.remote.connectFn = func(_ context.Context, _ remotessh.ConnectOptions) (*remotessh.Session, error) {
		return sess, nil
	}
	projPOSIX := filepath.ToSlash(projDir)
	w.connectSSHHost(remotessh.HostTarget{Host: "testbox"}, projPOSIX)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return w.ws != nil && w.ws.IsRemote() && w.remote.wsBackend != nil
	}, "remote workspace open")
	return w, drain, sess
}

func TestRemoteSSHSearchReplaceAndIndex(t *testing.T) {
	base := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	projDir := filepath.Join(base, "repo")
	subDir := filepath.Join(projDir, "pkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	alphaPath := filepath.Join(projDir, "alpha.go")
	betaPath := filepath.Join(subDir, "beta.go")
	if err := os.WriteFile(alphaPath, []byte("package repo\nconst Val = \"OLD_TOKEN\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(betaPath, []byte("package pkg\n// OLD_TOKEN in pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, drain, _ := openTestRemoteWorkbench(t, projDir)

	// 1. Remote file index populates via IndexSnapshot without local os.OpenRoot.
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.index != nil && w.index.ready && w.index.err == nil
	}, "remote file index ready")
	hits := w.index.ix.Find("beta", 10)
	if len(hits) == 0 || hits[0].Path != "pkg/beta.go" {
		t.Fatalf("remote index Find(beta) = %+v, want pkg/beta.go", hits)
	}

	// 2. Remote text search runs via remoteSearchBackend.
	w.search.query = "OLD_TOKEN"
	w.runSearch()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return !w.search.running && w.search.completed
	}, "remote search complete")
	if w.search.err != nil {
		t.Fatalf("remote search err = %v", w.search.err)
	}
	if len(w.search.files) != 2 {
		t.Fatalf("remote search matched %d files, want 2: %+v", len(w.search.files), w.search.files)
	}

	// 3. Remote batch replace updates remote files cleanly.
	w.search.replace = "NEW_TOKEN"
	w.replaceResults(nil)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return !w.search.replacing && !w.search.running && len(w.search.files) == 0
	}, "remote batch replace complete")

	alphaBytes, err := os.ReadFile(alphaPath)
	if err != nil {
		t.Fatal(err)
	}
	betaBytes, err := os.ReadFile(betaPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(alphaBytes), "NEW_TOKEN") || !strings.Contains(string(betaBytes), "NEW_TOKEN") {
		t.Fatalf("remote replace did not update files:\nalpha=%q\nbeta=%q", alphaBytes, betaBytes)
	}
}

func TestRemoteSSHTerminalAndLinkClick(t *testing.T) {
	base := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	projDir := filepath.Join(base, "proj")
	srcDir := filepath.Join(projDir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	helloPath := filepath.Join(srcDir, "hello.go")
	outsidePath := filepath.Join(base, "outside.txt")
	if err := os.WriteFile(helloPath, []byte("package src\n\nfunc Hello() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsidePath, []byte("line 1\nline 2 remote\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, drain, _ := openTestRemoteWorkbench(t, projDir)

	// Intercept terminal.New so we exercise the real remote PTY transport over
	// huncrow-remote without requiring a GPU/native Ghostty view in tests.
	var capturedOpts terminal.Options
	w.term.newRemoteTermFn = func(o terminal.Options) (*terminal.Terminal, error) {
		capturedOpts = o
		return nil, nil
	}

	w.remoteSSHNewTerminal()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return len(w.term.sessions) == 1 && w.term.sessions[0].remotePTY != nil
	}, "remote PTY session started")

	sess := w.term.sessions[0]
	if !sess.remote {
		t.Fatal("expected remote termSession")
	}
	if capturedOpts.Conn != sess.remotePTY {
		t.Fatal("terminal.Options.Conn did not receive the RemotePTYConn")
	}

	// Verify real remote shell I/O + exit propagation through RemotePTYConn.
	ptyConn := sess.remotePTY
	if _, err := ptyConn.Write([]byte("echo HUNCROW_REMOTE_PTY_OK\nexit 0\n")); err != nil {
		t.Fatalf("write remote PTY: %v", err)
	}
	var outBuf bytes.Buffer
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 4096)
		for {
			n, err := ptyConn.Read(buf)
			if n > 0 {
				outBuf.Write(buf[:n])
			}
			if err != nil {
				if err != io.EOF {
					// Stream closed after process exit.
				}
				return
			}
		}
	}()
	waitRemoteUntil(t, drain, 10*time.Second, func() bool { return sess.exited }, "remote PTY exit callback")
	<-readDone
	if !strings.Contains(outBuf.String(), "HUNCROW_REMOTE_PTY_OK") {
		t.Fatalf("remote PTY output missing marker: %q", outBuf.String())
	}
	if sess.code != 0 {
		t.Fatalf("remote PTY exit code = %d, want 0", sess.code)
	}

	// Link click inside remote workspace opens remote file at :line:col.
	if !w.openTerminalLink(sess, "src/hello.go:3:5") {
		t.Fatal("openTerminalLink(src/hello.go:3:5) returned false")
	}
	wantHello := fsutil.POSIXStyle().Join(w.ws.Root(), "src/hello.go")
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		tab := w.tabForPath(wantHello)
		return tab != nil && tab.kind == kindText && tab.st != nil
	}, "remote link click workspace file open")
	helloTab := w.tabForPath(wantHello)
	if pos := helloTab.st.CursorPos(); pos.Line != 2 || pos.Col != 4 {
		t.Fatalf("helloTab cursor = %+v, want Line:2 Col:4", pos)
	}

	// Link click outside remote workspace opens with ExternalRemote=true.
	outsidePOSIX := filepath.ToSlash(outsidePath)
	if !w.openTerminalLink(sess, outsidePOSIX+":2") {
		t.Fatal("openTerminalLink(outside.txt:2) returned false")
	}
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		tab := w.tabForPath(outsidePOSIX)
		return tab != nil && tab.kind == kindText && tab.st != nil
	}, "remote link click external file open")
	extTab := w.tabForPath(outsidePOSIX)
	if !extTab.documentFile().ExternalRemote {
		t.Fatal("expected ExternalRemote=true for terminal link outside remote workspace")
	}
	if pos := extTab.st.CursorPos(); pos.Line != 1 {
		t.Fatalf("extTab cursor = %+v, want Line:1", pos)
	}

	// Link click on remote directory reveals it in file tree.
	if !w.openTerminalLink(sess, "src") {
		t.Fatal("openTerminalLink(src) returned false")
	}
	wantSrc := fsutil.POSIXStyle().Join(w.ws.Root(), "src")
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.tree.reveal == wantSrc
	}, "remote link click directory reveal")

	// Teardown closes remote terminal sessions cleanly.
	w.closeRemoteSessions()
	if len(w.term.sessions) != 0 {
		t.Fatalf("closeRemoteSessions left %d sessions", len(w.term.sessions))
	}
}

func TestRemoteSSHPhase23Guards(t *testing.T) {
	base := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	projDir := filepath.Join(base, "guarded")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "a.go"), []byte("package p\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, drain, _ := openTestRemoteWorkbench(t, projDir)

	if wantID, _ := remoteuri.Format("testbox", filepath.ToSlash(projDir)); w.workspaceID() != wantID {
		t.Fatalf("workspaceID() = %q, want %q", w.workspaceID(), wantID)
	}

	// Exercise Phase 2/3 entrypoints on an UNTRUSTED remote workspace:
	// restricted mode blocks Git/LSP/Format/ACP while exposing the remote trust
	// banner and remote-backed snippet workspace.
	w.detectGit()
	w.discoverRepos()
	w.startLSP()
	w.startProjectSnippetsWatch()
	w.reloadSnippets()
	drain()

	if w.gitReady {
		t.Fatal("detectGit must not run on an untrusted remote workspace")
	}
	if w.lsp.mgr != nil {
		t.Fatal("startLSP must not start LSP manager on an untrusted remote workspace")
	}
	if w.aiCanConnect() {
		t.Fatal("aiCanConnect must be false on remote workspace until Slice 5B remote ACP wiring")
	}
	if !w.trustBannerShown() {
		t.Fatal("trustBannerShown must be true on an untrusted remote workspace")
	}
	if dirs := w.snippetDirs(); dirs.Workspace != w.ws || dirs.ProjectRoot != w.ws.Root() {
		t.Fatalf("snippetDirs() = %+v, want Workspace=w.ws ProjectRoot=%q", dirs, w.ws.Root())
	}

	// startFormat on an untrusted remote tab must reject external formatting
	// and still invoke the save continuation cleanly.
	tab := w.openFile(fsutil.POSIXStyle().Join(w.ws.Root(), "a.go"), false)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return tab.kind == kindText && tab.st != nil }, "a.go load")
	saveDone := false
	w.startFormat(tab, format.Candidate{Kind: format.KindExternal, Name: "gofmt"}, nil, func() { saveDone = true })
	if !saveDone {
		t.Fatal("startFormat on untrusted remote tab did not invoke save continuation")
	}
}

func TestRemoteSSHCloseWithUnsavedChangesConfirmAndCancel(t *testing.T) {
	base := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	projDir := filepath.Join(base, "closeproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(projDir, "note.txt")
	if err := os.WriteFile(filePath, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, drain, _ := openTestRemoteWorkbench(t, projDir)
	tab := w.openFile(fsutil.POSIXStyle().Join(w.ws.Root(), "note.txt"), false)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return tab.kind == kindText && tab.st != nil }, "note.txt load")

	// Make unsaved edit and invoke remoteSSHClose.
	tab.st.Buffer.Edit(editor.Edit{Start: 0, End: len("before\n"), Text: "saved before disconnect\n"})
	w.remoteSSHClose()
	drain()

	if w.confirm == nil {
		t.Fatal("expected unsaved-changes confirmation dialog on remoteSSHClose")
	}
	if w.remote.session == nil || !w.isRemote() || w.ws == nil {
		t.Fatal("remoteSSHClose tore down SSH session before user confirmed unsaved changes")
	}

	// Cancel: both remote workspace and SSH session must remain completely intact.
	tt := ui.NewTester(w.View, 1100, 720)
	tt.Frame()
	cancelBtn, ok := tt.AccessByRole(ui.RoleButton, locales.ActionCancel())
	if !ok {
		t.Fatal("missing Cancel button on unsaved close dialog")
	}
	tt.ClickAt(cancelBtn.Bounds.X+cancelBtn.Bounds.W/2, cancelBtn.Bounds.Y+cancelBtn.Bounds.H/2)
	tt.Frame()
	drain()

	if w.confirm != nil {
		t.Fatal("confirm dialog still open after Cancel")
	}
	if w.remote.session == nil || w.remoteAuthority() != "testbox" || w.ws == nil {
		t.Fatalf("Cancel left inconsistent remote state: sess=%v auth=%q ws=%v", w.remote.session != nil, w.remoteAuthority(), w.ws != nil)
	}

	// Retry remoteSSHClose and click Save: save must succeed over the live SSH session, then teardown.
	w.remoteSSHClose()
	tt.Frame()
	saveBtn, ok := tt.AccessByRole(ui.RoleButton, locales.ActionSave())
	if !ok {
		t.Fatal("missing Save button on unsaved close dialog")
	}
	tt.ClickAt(saveBtn.Bounds.X+saveBtn.Bounds.W/2, saveBtn.Bounds.Y+saveBtn.Bounds.H/2)
	tt.Frame()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.ws == nil && w.remote.session == nil && !w.isRemote()
	}, "remote save and teardown after close confirm")

	savedBytes, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(savedBytes) != "saved before disconnect\n" {
		t.Fatalf("saved remote file = %q, want %q", string(savedBytes), "saved before disconnect\n")
	}
}

func TestRemoteSSHCLIUsernameCaseAndExternalFile(t *testing.T) {
	// Username case must be preserved while host casing is case-insensitive.
	rootURI := "ssh://alice@devbox/home/alice/proj"
	if got := cliWorkspacePath(rootURI, "ssh://Alice@devbox/home/alice/proj/a.go"); got != "" {
		t.Fatalf("cliWorkspacePath folded username case: got %q, want empty", got)
	}
	if got := cliWorkspacePath(rootURI, "ssh://alice@DEVBOX/home/alice/proj/a.go"); got != "/home/alice/proj/a.go" {
		t.Fatalf("cliWorkspacePath host case-insensitive match = %q, want /home/alice/proj/a.go", got)
	}

	base := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	projDir := filepath.Join(base, "cliws")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsidePath := filepath.Join(base, "cli_outside.txt")
	if err := os.WriteFile(outsidePath, []byte("first\nsecond line\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, drain, _ := openTestRemoteWorkbench(t, projDir)
	outsidePOSIX := filepath.ToSlash(outsidePath)
	matchingURI, err := remoteuri.Format("TESTBOX", outsidePOSIX)
	if err != nil {
		t.Fatal(err)
	}
	mismatchURI, err := remoteuri.Format("OtherUser@testbox", outsidePOSIX)
	if err != nil {
		t.Fatal(err)
	}

	w.openCLIFiles([]cli.Target{
		{Path: matchingURI, Line: 2, Column: 4},
		{Path: mismatchURI, Line: 1, Column: 1},
	})
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		tab := w.tabForPath(outsidePOSIX)
		return tab != nil && tab.kind == kindText && tab.st != nil
	}, "external remote CLI file open")

	extTab := w.tabForPath(outsidePOSIX)
	if !extTab.documentFile().ExternalRemote || extTab.documentFile().Workspace != w.ws {
		t.Fatalf("CLI external remote tab documentFile = %+v, want ExternalRemote=true Workspace=w.ws", extTab.documentFile())
	}
	if got := extTab.st.Buffer.String(); got != "first\nsecond line\n" {
		t.Fatalf("CLI external remote tab content = %q", got)
	}
	if pos := extTab.st.CursorPos(); pos.Line != 1 || pos.Col != 3 {
		t.Fatalf("CLI external remote tab cursor = %+v, want Line:1 Col:3", pos)
	}
	for _, tab := range w.tabs {
		if strings.HasPrefix(tab.path, "ssh://") {
			t.Fatalf("raw ssh:// URI leaked into local standalone tab: %q", tab.path)
		}
	}
}
