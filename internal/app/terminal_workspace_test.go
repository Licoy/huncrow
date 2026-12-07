package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/termsvc"
)

func saveTestLocalTrust(t *testing.T, stateDir, root string) {
	t.Helper()
	id, err := gitx.InspectWorkspace(root)
	if err != nil {
		t.Fatalf("InspectWorkspace(%q): %v", root, err)
	}
	if err := session.SaveWorkspaceTrust(stateDir, id); err != nil {
		t.Fatalf("SaveWorkspaceTrust(%q): %v", root, err)
	}
}

func saveTestRemoteTrust(t *testing.T, stateDir string, sess *remotessh.Session, remotePath string) {
	t.Helper()
	wb, ws, err := sess.OpenWorkspace(t.Context(), remotePath, remotessh.RemoteWorkspaceOptions{Restricted: true})
	if err != nil {
		t.Fatalf("OpenWorkspace(%q): %v", remotePath, err)
	}
	defer ws.Close()
	remoteGit := (gitx.Git{}).WithRemote(sess.Authority(), sess.GitBackend(wb.HandleID()))
	id, err := remoteGit.InspectWorkspace(t.Context(), ws.Root())
	if err != nil {
		t.Fatalf("remote InspectWorkspace(%q): %v", ws.Root(), err)
	}
	if err := session.SaveRemoteWorkspaceTrust(stateDir, ws.ID(), id); err != nil {
		t.Fatalf("SaveRemoteWorkspaceTrust(%q): %v", ws.ID(), err)
	}
}

func openSyncLocalFolder(t *testing.T, w *Workbench, drain func(), dir string) {
	t.Helper()
	canon := canonicalFolder(dir)
	w.openFolder(dir)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return !w.openingWorkspace && w.ws != nil && !w.ws.IsRemote() && sameFolder(w.ws.ID(), canon)
	}, "open local folder "+canon)
}

func TestSwitchLocalProjectClosesOldTerminalsAndAutoStartsWhenOpen(t *testing.T) {
	stateDir := t.TempDir()
	projA := appTestFolder(t)
	projB := appTestFolder(t)
	subA := filepath.Join(projA, "sub")
	if err := os.MkdirAll(subA, 0o755); err != nil {
		t.Fatal(err)
	}
	saveTestLocalTrust(t, stateDir, projA)
	saveTestLocalTrust(t, stateDir, projB)

	w, drain := newSyncWorkbench(t, Options{StateDir: stateDir})
	var started []*termSession
	w.term.startFn = func(s *termSession, check func() error) {
		if check != nil {
			if err := check(); err != nil {
				t.Errorf("unexpected trust check error for %q: %v", s.dir, err)
			}
		}
		started = append(started, s)
	}

	openSyncLocalFolder(t, w, drain, projA)

	sA1 := w.newTerminal(projA)
	sA2 := w.newTerminal(subA)
	sACmd := &termSession{id: 99, dir: projA, name: "agent-login"}
	w.term.sessions = append(w.term.sessions, sACmd)
	w.term.nextID = max(w.term.nextID, sACmd.id)
	w.startRenameSession(sA1.id)
	w.bottomHeight = 320
	w.termHasFocus = true
	if len(w.term.sessions) != 3 || !w.bottomOpen || w.section != sectionTerminal {
		t.Fatalf("unexpected initial terminal state: sessions=%d open=%v section=%d", len(w.term.sessions), w.bottomOpen, w.section)
	}

	openSyncLocalFolder(t, w, drain, projB)

	if !sA1.closed || !sA2.closed || !sACmd.closed {
		t.Fatalf("old sessions not marked closed: sA1=%v sA2=%v sACmd=%v", sA1.closed, sA2.closed, sACmd.closed)
	}
	if w.term.rename != nil {
		t.Fatalf("term rename state leaked across workspace switch: %+v", w.term.rename)
	}
	if w.termHasFocus {
		t.Fatal("termHasFocus was not cleared on workspace switch")
	}
	if !w.bottomOpen || w.section != sectionTerminal || w.bottomHeight != 320 {
		t.Fatalf("bottom panel state = (open=%v section=%d height=%v), want (true, terminal, 320)", w.bottomOpen, w.section, w.bottomHeight)
	}
	if len(w.term.sessions) != 1 {
		t.Fatalf("len(sessions) after switch = %d, want 1", len(w.term.sessions))
	}
	sB := w.term.sessions[0]
	if sB == sA1 || sB == sA2 || sB == sACmd || sB.id <= sACmd.id {
		t.Fatalf("expected fresh monotonically increasing session id > %d, got %+v", sACmd.id, sB)
	}
	if sB.dir != projB || sB.autoRoot != projB || sB.remote {
		t.Fatalf("new session = (dir=%q autoRoot=%q remote=%v), want (%q, %q, false)", sB.dir, sB.autoRoot, sB.remote, projB, projB)
	}
	if w.term.active != sB.id || w.term.focus {
		t.Fatalf("active=%d focus=%v, want active=%d focus=false", w.term.active, w.term.focus, sB.id)
	}
	if len(started) != 3 || started[2] != sB {
		t.Fatalf("started sessions = %d, want 3 ending with new session", len(started))
	}
}

func TestSwitchLocalProjectWithCollapsedOrOtherSectionDoesNotAutoStart(t *testing.T) {
	for _, tc := range []struct {
		name       string
		bottomOpen bool
		section    int
	}{
		{name: "collapsed panel", bottomOpen: false, section: sectionTerminal},
		{name: "output section visible", bottomOpen: true, section: sectionOutput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := t.TempDir()
			projA := appTestFolder(t)
			projB := appTestFolder(t)
			saveTestLocalTrust(t, stateDir, projA)
			saveTestLocalTrust(t, stateDir, projB)

			w, drain := newSyncWorkbench(t, Options{StateDir: stateDir})
			var started []*termSession
			w.term.startFn = func(s *termSession, _ func() error) {
				started = append(started, s)
			}

			openSyncLocalFolder(t, w, drain, projA)
			sA := w.newTerminal(projA)
			w.bottomOpen = tc.bottomOpen
			w.section = tc.section

			openSyncLocalFolder(t, w, drain, projB)

			if !sA.closed {
				t.Fatal("old terminal session was not closed")
			}
			if len(w.term.sessions) != 0 || w.term.active != 0 || w.term.focus {
				t.Fatalf("unexpected terminal sessions after switch: sessions=%d active=%d focus=%v", len(w.term.sessions), w.term.active, w.term.focus)
			}
			if w.bottomOpen {
				t.Fatal("bottom panel unexpectedly opened for fresh project when terminal was not visible")
			}
			if len(started) != 1 {
				t.Fatalf("started count = %d, want 1 (no auto-start)", len(started))
			}

			// Re-opening the terminal later creates a clean terminal in projB.
			w.showTerminal()
			if len(w.term.sessions) != 1 || w.term.sessions[0].dir != projB {
				t.Fatalf("showTerminal after switch = %+v, want single session in %q", w.term.sessions, projB)
			}
			if !w.bottomOpen || w.section != sectionTerminal || !w.term.focus {
				t.Fatalf("showTerminal panel/focus = (open=%v section=%d focus=%v)", w.bottomOpen, w.section, w.term.focus)
			}
		})
	}
}

func TestSwitchProjectRespectsSavedSessionPanelState(t *testing.T) {
	stateDir := t.TempDir()
	projA := appTestFolder(t)
	projB := appTestFolder(t)
	saveTestLocalTrust(t, stateDir, projA)
	saveTestLocalTrust(t, stateDir, projB)

	if err := session.Save(stateDir, session.State{
		Version:     sessionStateVersion,
		Root:        projA,
		Active:      [2]int{-1, -1},
		SidebarOpen: true,
		PanelOpen:   true,
		PanelView:   "terminal",
	}); err != nil {
		t.Fatal(err)
	}
	if err := session.Save(stateDir, session.State{
		Version:     sessionStateVersion,
		Root:        projB,
		Active:      [2]int{-1, -1},
		SidebarOpen: true,
		PanelOpen:   false,
		PanelView:   "terminal",
	}); err != nil {
		t.Fatal(err)
	}

	w, drain := newSyncWorkbench(t, Options{StateDir: stateDir})
	w.term.startFn = func(*termSession, func() error) {}

	// Opening projA restores its open terminal panel and starts a session in projA.
	openSyncLocalFolder(t, w, drain, projA)
	if !w.bottomOpen || w.section != sectionTerminal || len(w.term.sessions) != 1 || w.term.sessions[0].dir != projA {
		t.Fatalf("projA restore = (open=%v section=%d sessions=%+v)", w.bottomOpen, w.section, w.term.sessions)
	}
	sA := w.term.sessions[0]

	// Switching to projB closes projA's terminal and honors projB's saved PanelOpen=false.
	openSyncLocalFolder(t, w, drain, projB)
	if !sA.closed || len(w.term.sessions) != 0 || w.bottomOpen {
		t.Fatalf("switch to projB = (sA.closed=%v sessions=%d bottomOpen=%v)", sA.closed, len(w.term.sessions), w.bottomOpen)
	}

	// Switching back to projA restores projA's saved PanelOpen=true and auto-starts in projA.
	openSyncLocalFolder(t, w, drain, projA)
	if !w.bottomOpen || w.section != sectionTerminal || len(w.term.sessions) != 1 || w.term.sessions[0].dir != projA || w.term.sessions[0] == sA {
		t.Fatalf("switch back to projA = (open=%v section=%d sessions=%+v)", w.bottomOpen, w.section, w.term.sessions)
	}
}

func TestSwitchToUntrustedProjectClearsOldAndStartsAfterTrust(t *testing.T) {
	stateDir := t.TempDir()
	projA := appTestFolder(t)
	projB := appTestFolder(t)
	saveTestLocalTrust(t, stateDir, projA)

	w, drain := newSyncWorkbench(t, Options{StateDir: stateDir})
	w.term.startFn = func(s *termSession, check func() error) {
		if check != nil {
			if err := check(); err != nil {
				t.Errorf("unexpected trust check failure for %q: %v", s.dir, err)
			}
		}
	}

	openSyncLocalFolder(t, w, drain, projA)
	sA := w.newTerminal(projA)

	// Switch to untrusted projB while terminal panel is open.
	openSyncLocalFolder(t, w, drain, projB)
	if !sA.closed {
		t.Fatal("old terminal was not closed when switching to untrusted project")
	}
	if w.trust.ctx != nil {
		t.Fatal("projB should open untrusted")
	}
	if !w.bottomOpen || w.section != sectionTerminal {
		t.Fatalf("panel state = (open=%v section=%d), want open terminal empty state", w.bottomOpen, w.section)
	}
	if len(w.term.sessions) != 0 {
		t.Fatalf("untrusted project auto-started %d terminal(s)", len(w.term.sessions))
	}

	// Explicitly trusting projB immediately auto-starts a clean terminal in projB.
	w.manageWorkspaceTrust()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return w.ask != nil && w.ask.do != nil }, "trust dialog")
	do := w.ask.do
	w.ask = nil
	do()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return w.trust.ctx != nil && !w.trust.changing }, "trust saved")
	if len(w.term.sessions) != 1 || w.term.sessions[0].dir != projB || w.term.sessions[0].autoRoot != projB {
		t.Fatalf("sessions after trusting projB = %+v, want auto session in %q", w.term.sessions, projB)
	}
}

func TestCloseProjectClearsTerminalsAndCancelPreservesThem(t *testing.T) {
	stateDir := t.TempDir()
	projA := appTestFolder(t)
	saveTestLocalTrust(t, stateDir, projA)
	notePath := filepath.Join(projA, "note.txt")
	if err := os.WriteFile(notePath, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w, drain := newSyncWorkbench(t, Options{StateDir: stateDir, HomeDir: t.TempDir()})
	w.term.startFn = func(*termSession, func() error) {}

	openSyncLocalFolder(t, w, drain, projA)
	tab := w.openFile(notePath, false)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return tab.kind == kindText && tab.st != nil }, "note.txt load")
	tab.st.Buffer.Edit(editor.Edit{Start: 0, End: 5, Text: "dirty"})

	s1 := w.newTerminal(projA)
	s2 := w.newTerminal(projA)

	// Cancelling closeFolder on dirty tab keeps both terminals intact.
	w.closeFolder()
	if w.confirm == nil {
		t.Fatal("expected close confirmation for dirty tab")
	}
	cancel := w.confirm
	w.confirm = nil
	cancel.cancelClose()
	if w.ws == nil || s1.closed || s2.closed || len(w.term.sessions) != 2 {
		t.Fatalf("cancelling closeFolder damaged terminals: ws=%v s1.closed=%v s2.closed=%v len=%d", w.ws != nil, s1.closed, s2.closed, len(w.term.sessions))
	}

	// Mark clean and close the project: all terminals close and empty terminal panel collapses.
	tab.st.Buffer.MarkSaved()
	w.closeFolder()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return w.ws == nil }, "close folder")
	if !s1.closed || !s2.closed || len(w.term.sessions) != 0 || w.term.active != 0 || w.term.focus || w.termHasFocus {
		t.Fatalf("closeFolder left stale terminal state: s1=%v s2=%v len=%d active=%d", s1.closed, s2.closed, len(w.term.sessions), w.term.active)
	}
	if w.bottomOpen {
		t.Fatal("closeFolder left empty terminal panel open on welcome view")
	}

	// Opening a terminal on the welcome view (HomeDir) and then opening projA replaces it.
	sHome := w.newTerminal("")
	if sHome.dir != w.opts.HomeDir {
		t.Fatalf("welcome terminal dir = %q, want %q", sHome.dir, w.opts.HomeDir)
	}
	openSyncLocalFolder(t, w, drain, projA)
	if !sHome.closed {
		t.Fatal("welcome-page HomeDir terminal survived opening a project")
	}
	if len(w.term.sessions) != 1 || w.term.sessions[0].dir != projA {
		t.Fatalf("sessions after opening projA from welcome = %+v, want single session in %q", w.term.sessions, projA)
	}
}

func TestReopeningSameLocalProjectPreservesRunningTerminals(t *testing.T) {
	stateDir := t.TempDir()
	projA := appTestFolder(t)
	saveTestLocalTrust(t, stateDir, projA)

	w, drain := newSyncWorkbench(t, Options{StateDir: stateDir})
	w.term.startFn = func(*termSession, func() error) {}

	openSyncLocalFolder(t, w, drain, projA)
	sA := w.newTerminal(projA)
	sA.name = "build-watcher"

	// 1. Recent project picker entry pointing to the same folder is a no-op.
	w.openRecentProject(session.RecentEntry{Path: projA}, false)
	drain()
	if sA.closed || len(w.term.sessions) != 1 || w.term.sessions[0] != sA {
		t.Fatal("openRecentProject killed terminal for the same folder")
	}

	// 2. CLI openFolderWithFiles targeting the same folder is a no-op.
	w.openFolderWithFiles(projA, nil, true)
	drain()
	if sA.closed || len(w.term.sessions) != 1 || w.term.sessions[0] != sA {
		t.Fatal("openFolderWithFiles killed terminal for the same folder")
	}

	// 3. Direct openFolder reload (e.g. file dialog, menu, drag-drop, or files.exclude reload).
	openSyncLocalFolder(t, w, drain, projA)
	if sA.closed || len(w.term.sessions) != 1 || w.term.sessions[0] != sA || sA.name != "build-watcher" || w.term.active != sA.id {
		t.Fatalf("same-folder openFolder reload damaged terminal: closed=%v sessions=%+v active=%d", sA.closed, w.term.sessions, w.term.active)
	}
}

func TestSwitchProjectCancelsInFlightTerminalStartup(t *testing.T) {
	stateDir := t.TempDir()
	projA := appTestFolder(t)
	projB := appTestFolder(t)
	saveTestLocalTrust(t, stateDir, projA)
	saveTestLocalTrust(t, stateDir, projB)
	writeWorkspaceSettings(t, projA, "{") // malformed workspace settings must not log into projB

	gate := terminalProxySecretGate{started: make(chan struct{}, 1), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(gate.release) })
	t.Cleanup(release)

	w, drain := newSyncWorkbench(t, Options{StateDir: stateDir})
	// Disable unrelated background LSP startup so projA's async LSP workspace
	// settings read cannot race with output checks while projB is still loading.
	w.set.LSPEnabled = false
	w.opts.Proxy = newTerminalTestProxy(t, gate)
	saveTerminalTestProxy(t, w.opts.Proxy, settings.ProxyModeHTTP, true, []byte("fixture-credential"))
	t.Setenv("MYGO_GHOSTTY_VT", " ")

	openSyncLocalFolder(t, w, drain, projA)
	w.gitEnv.env = []string{"PATH="}
	w.set.TerminalShell = "zsh"

	sA := w.newTerminal(projA)
	if sA.startCancel == nil {
		t.Fatal("expected startCancel to be registered for in-flight terminal startup")
	}
	canceled := false
	origCancel := sA.startCancel
	sA.startCancel = func() {
		canceled = true
		origCancel()
	}
	waitSignal(t, gate.started, "in-flight terminal proxy credential lookup")

	// Collapse panel so switching to projB only exercises cleanup of the in-flight terminal.
	w.bottomOpen = false
	w.toasts = nil
	w.output.clear(outputApp)
	openSyncLocalFolder(t, w, drain, projB)

	if !canceled || !sA.closed || sA.startCancel != nil || len(w.term.sessions) != 0 {
		t.Fatalf("in-flight terminal not cancelled on switch: canceled=%v closed=%v hasCancel=%v sessions=%d", canceled, sA.closed, sA.startCancel != nil, len(w.term.sessions))
	}
	release()
	drain()
	if len(w.term.sessions) != 0 {
		t.Fatalf("cancelled old session reappeared: %+v", w.term.sessions)
	}
	if len(w.toasts) != 0 {
		t.Fatalf("cancelled old terminal produced toast in new project: %+v", w.toasts)
	}
	for _, line := range w.output.lines(outputApp) {
		if line.err {
			t.Fatalf("cancelled old terminal logged error into new project: %+v", line)
		}
	}

	// Also verify a startup goroutine that completes strictly AFTER the switch
	// finishes is silently discarded without errors or stale workspace logs.
	checkEntered := make(chan struct{}, 1)
	checkRelease := make(chan struct{})
	releaseCheck := sync.OnceFunc(func() { close(checkRelease) })
	t.Cleanup(releaseCheck)
	w.opts.Proxy = newTerminalTestProxy(t, nil)
	openSyncLocalFolder(t, w, drain, projA)
	w.gitEnv.env = []string{"PATH="}
	w.term.startFn = func(s *termSession, _ func() error) {
		w.startTerminal(s, func() error {
			checkEntered <- struct{}{}
			<-checkRelease
			return nil
		})
	}
	sLate := w.newTerminal(projA)
	waitSignal(t, checkEntered, "late terminal startup check")
	w.bottomOpen = false
	w.toasts = nil
	w.output.clear(outputApp)
	openSyncLocalFolder(t, w, drain, projB)
	if !sLate.closed {
		t.Fatal("late session was not closed on workspace switch")
	}
	// Sentinel cleared by startTerminal's deferred w.update callback once checkRelease unblocks.
	sLate.startCancel = func() {}
	releaseCheck()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return sLate.startCancel == nil
	}, "late terminal completion callback")
	if len(w.term.sessions) != 0 || len(w.toasts) != 0 {
		t.Fatalf("late completion polluted new project: sessions=%d toasts=%+v", len(w.term.sessions), w.toasts)
	}
	for _, line := range w.output.lines(outputApp) {
		if line.err {
			t.Fatalf("late completion logged error into new project: %+v", line)
		}
	}
}

func TestSwitchProjectUsesNewWorkspaceEnvAndShellConfig(t *testing.T) {
	stateDir := t.TempDir()
	projA := appTestFolder(t)
	projB := appTestFolder(t)
	saveTestLocalTrust(t, stateDir, projA)
	saveTestLocalTrust(t, stateDir, projB)

	writeWorkspaceSettings(t, projA, `{
		"terminal.integrated.env.osx":{"PROJECT_TOKEN":"from-A"},
		"terminal.integrated.env.linux":{"PROJECT_TOKEN":"from-A"},
		"terminal.integrated.env.windows":{"PROJECT_TOKEN":"from-A"}
	}`)
	writeWorkspaceSettings(t, projB, `{
		"terminal.integrated.env.osx":{"PROJECT_TOKEN":"from-B"},
		"terminal.integrated.env.linux":{"PROJECT_TOKEN":"from-B"},
		"terminal.integrated.env.windows":{"PROJECT_TOKEN":"from-B"}
	}`)

	w, drain := newSyncWorkbench(t, Options{StateDir: stateDir})
	w.term.startFn = func(*termSession, func() error) {}

	openSyncLocalFolder(t, w, drain, projA)
	w.gitEnv.env = []string{"OLD_PROJECT_GIT_ENV=stale"}
	_ = w.newTerminal(projA)

	openSyncLocalFolder(t, w, drain, projB)
	if len(w.gitEnv.env) != 0 {
		t.Fatalf("gitEnv.env leaked across workspace switch: %v", w.gitEnv.env)
	}
	if len(w.term.sessions) != 1 || w.term.sessions[0].dir != projB {
		t.Fatalf("expected auto session in projB, got %+v", w.term.sessions)
	}

	wsEnv, ignored, err := readTerminalWorkspaceEnv(w.ws.Root(), w.goos, w.trust.ctx != nil)
	if err != nil || ignored || wsEnv["PROJECT_TOKEN"] != "from-B" {
		t.Fatalf("new project workspace env = (%v, ignored=%v, err=%v), want PROJECT_TOKEN=from-B", wsEnv, ignored, err)
	}
	env := terminalEnvironment{dir: w.term.sessions[0].dir, version: "test", goos: w.goos, project: wsEnv}
	resolved := env.resolve([]string{"PATH=/usr/bin"}, wsEnv)
	if !slices.Contains(resolved, "PROJECT_TOKEN=from-B") || slices.Contains(resolved, "PROJECT_TOKEN=from-A") {
		t.Fatalf("resolved env for projB = %v", resolved)
	}
	if !slices.Contains(resolved, "PWD="+projB) {
		t.Fatalf("resolved PWD = %v, want PWD=%s", resolved, projB)
	}

	// Switching between WSL UNC root and native directory changes ForDir target.
	wslPath := `\\wsl.localhost\Ubuntu\home\dev\app`
	envWSL := terminalEnvironment{dir: wslPath, version: "test", goos: "windows"}
	resolvedWSL := envWSL.resolve([]string{"PATH=C:\\Windows"}, nil)
	if !slices.Contains(resolvedWSL, "PWD=/home/dev/app") {
		t.Fatalf("WSL terminal PWD = %v, want /home/dev/app", resolvedWSL)
	}
	_, hostDir := termsvc.ForDir("", []string{"PATH=/usr/bin"}, projB)
	if hostDir != projB {
		t.Fatalf("ForDir local dir = %q, want %q", hostDir, projB)
	}
}

func TestRemoteSSHProjectSwitchAndCloseTerminalLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration test requires Unix host")
	}

	stateDir := t.TempDir()
	localA := appTestFolder(t)
	localB := appTestFolder(t)
	remote1 := appTestFolder(t)
	remote2 := appTestFolder(t)
	remote1POSIX := filepath.ToSlash(remote1)
	remote2POSIX := filepath.ToSlash(remote2)

	saveTestLocalTrust(t, stateDir, localA)
	saveTestLocalTrust(t, stateDir, localB)

	sess1 := startTestRemoteSession(t, "box1")
	sess2 := startTestRemoteSession(t, "box2")
	saveTestRemoteTrust(t, stateDir, sess1, remote1POSIX)
	saveTestRemoteTrust(t, stateDir, sess1, remote2POSIX)
	saveTestRemoteTrust(t, stateDir, sess2, remote1POSIX)

	w, drain := newSyncWorkbench(t, Options{StateDir: stateDir, AppVersion: "0.0.0-test"})
	w.term.newRemoteTermFn = func(terminal.Options) (*terminal.Terminal, error) {
		return nil, nil
	}
	var localStarts []*termSession
	w.term.startFn = func(s *termSession, check func() error) {
		if w.isRemote() && s.shellOverride == "" {
			w.startRemoteTerminal(s, check)
			return
		}
		localStarts = append(localStarts, s)
	}
	w.remote.connectFn = func(_ context.Context, opts remotessh.ConnectOptions) (*remotessh.Session, error) {
		switch opts.Authority {
		case "box1":
			return sess1, nil
		case "box2":
			return sess2, nil
		default:
			t.Fatalf("unexpected SSH authority %q", opts.Authority)
			return nil, nil
		}
	}

	// 1. Open localA with terminal panel expanded and a local terminal running.
	openSyncLocalFolder(t, w, drain, localA)
	sLocalA := w.newTerminal(localA)
	if len(localStarts) != 1 || sLocalA.remote {
		t.Fatalf("expected local terminal in localA: %+v", sLocalA)
	}

	// 2. Local -> Remote (box1/remote1): closes local terminal and auto-starts remote PTY in remote1.
	uriBox1R1, err := remoteuri.Format("box1", remote1POSIX)
	if err != nil {
		t.Fatal(err)
	}
	w.openFolder(uriBox1R1)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return !w.openingWorkspace && w.ws != nil && w.ws.IsRemote() && w.ws.ID() == uriBox1R1 &&
			len(w.term.sessions) == 1 && w.term.sessions[0].remotePTY != nil
	}, "local -> remote1 terminal auto-start")
	if !sLocalA.closed {
		t.Fatal("local terminal was not closed when switching to remote project")
	}
	sR1 := w.term.sessions[0]
	ptyR1 := sR1.remotePTY
	if !sR1.remote || sR1.dir != remote1POSIX {
		t.Fatalf("remote1 terminal = (remote=%v dir=%q), want (true, %q)", sR1.remote, sR1.dir, remote1POSIX)
	}

	// 3. Reopening the same remote project (box1/remote1) preserves the running remote terminal.
	w.openFolder(uriBox1R1)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return !w.openingWorkspace }, "same remote folder reload")
	if sR1.closed || len(w.term.sessions) != 1 || w.term.sessions[0] != sR1 {
		t.Fatalf("same remote project reload killed remote terminal: closed=%v sessions=%+v", sR1.closed, w.term.sessions)
	}
	select {
	case <-ptyR1.Done():
		t.Fatal("same remote project reload closed underlying RemotePTYConn")
	default:
	}

	// 4. Remote (box1/remote1) -> Remote (box1/remote2) on same host: closes ptyR1 and starts remote2 PTY.
	uriBox1R2, err := remoteuri.Format("box1", remote2POSIX)
	if err != nil {
		t.Fatal(err)
	}
	w.openFolder(uriBox1R2)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return !w.openingWorkspace && w.ws != nil && w.ws.ID() == uriBox1R2 &&
			len(w.term.sessions) == 1 && w.term.sessions[0] != sR1 && w.term.sessions[0].remotePTY != nil
	}, "remote1 -> remote2 terminal auto-start")
	if !sR1.closed {
		t.Fatal("remote1 session not closed when switching to remote2")
	}
	waitSignal(t, ptyR1.Done(), "remote1 PTY close on same-host switch")
	sR2 := w.term.sessions[0]
	ptyR2 := sR2.remotePTY
	if !sR2.remote || sR2.dir != remote2POSIX {
		t.Fatalf("remote2 terminal = (remote=%v dir=%q), want (true, %q)", sR2.remote, sR2.dir, remote2POSIX)
	}

	// Also open an extra local shell override terminal while in remote2 to ensure ALL sessions clear on switch.
	sLocalExtra := w.newTerminalWithShell(localA, "/bin/sh")

	// 5. Remote (box1/remote2) -> Remote (box2/remote1) across hosts: closes both ptyR2 and extra local terminal.
	uriBox2R1, err := remoteuri.Format("box2", remote1POSIX)
	if err != nil {
		t.Fatal(err)
	}
	w.openFolder(uriBox2R1)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return !w.openingWorkspace && w.ws != nil && w.ws.ID() == uriBox2R1 &&
			len(w.term.sessions) == 1 && w.term.sessions[0].remotePTY != nil
	}, "box1 -> box2 terminal auto-start")
	if !sR2.closed || !sLocalExtra.closed {
		t.Fatalf("cross-host switch left sessions open: sR2=%v sLocalExtra=%v", sR2.closed, sLocalExtra.closed)
	}
	waitSignal(t, ptyR2.Done(), "box1 PTY close on cross-host switch")
	sBox2 := w.term.sessions[0]
	ptyBox2 := sBox2.remotePTY
	if !sBox2.remote || sBox2.dir != remote1POSIX {
		t.Fatalf("box2 terminal = (remote=%v dir=%q), want (true, %q)", sBox2.remote, sBox2.dir, remote1POSIX)
	}

	// 6. Remote (box2/remote1) -> Local (localB): closes remote PTY and auto-starts local terminal in localB.
	openSyncLocalFolder(t, w, drain, localB)
	if !sBox2.closed {
		t.Fatal("remote terminal not closed when switching to local project")
	}
	waitSignal(t, ptyBox2.Done(), "remote PTY close when switching to local project")
	if w.isRemote() {
		t.Fatal("window still marked remote after switching to local project")
	}
	if len(w.term.sessions) != 1 || w.term.sessions[0].remote || w.term.sessions[0].dir != localB {
		t.Fatalf("localB terminal = %+v, want single local session in %q", w.term.sessions, localB)
	}

	// 7. Closing a remote project via remoteSSHClose terminates its remote PTY and collapses empty terminal panel.
	sess3 := startTestRemoteSession(t, "box3")
	saveTestRemoteTrust(t, stateDir, sess3, remote1POSIX)
	w.remote.connectFn = func(_ context.Context, _ remotessh.ConnectOptions) (*remotessh.Session, error) {
		return sess3, nil
	}
	uriBox3R1, err := remoteuri.Format("box3", remote1POSIX)
	if err != nil {
		t.Fatal(err)
	}
	w.openFolder(uriBox3R1)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return !w.openingWorkspace && w.ws != nil && w.ws.ID() == uriBox3R1 &&
			len(w.term.sessions) == 1 && w.term.sessions[0].remotePTY != nil
	}, "box3 remote open")
	sBox3 := w.term.sessions[0]
	ptyBox3 := sBox3.remotePTY

	w.remoteSSHClose()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.ws == nil && !w.isRemote()
	}, "remoteSSHClose")
	if !sBox3.closed || len(w.term.sessions) != 0 || w.bottomOpen {
		t.Fatalf("remoteSSHClose left state: closed=%v sessions=%d bottomOpen=%v", sBox3.closed, len(w.term.sessions), w.bottomOpen)
	}
	waitSignal(t, ptyBox3.Done(), "remote PTY close on remoteSSHClose")
}
