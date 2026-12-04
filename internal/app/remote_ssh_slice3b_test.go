package app

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

var (
	testRemoteBinOnce sync.Once
	testRemoteBinPath string
	testRemoteBinErr  error
)

func buildTestRemoteServerBinary(t *testing.T) string {
	t.Helper()
	testRemoteBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "huncrow-app-remote-bin-*")
		if err != nil {
			testRemoteBinErr = err
			return
		}
		binName := "huncrow-remote"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		bin := filepath.Join(dir, binName)
		cmd := exec.Command("go", "build", "-o", bin, "../../cmd/huncrow-remote")
		if out, err := cmd.CombinedOutput(); err != nil {
			testRemoteBinErr = &exec.Error{Name: string(out), Err: err}
			return
		}
		testRemoteBinPath = bin
	})
	if testRemoteBinErr != nil {
		t.Fatalf("build huncrow-remote: %v", testRemoteBinErr)
	}
	return testRemoteBinPath
}

type stdioPipeRWC struct {
	r   io.ReadCloser
	w   io.WriteCloser
	cmd *exec.Cmd
}

func (p *stdioPipeRWC) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *stdioPipeRWC) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *stdioPipeRWC) Close() error {
	_ = p.w.Close()
	_ = p.r.Close()
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
	}
	return nil
}

func startTestRemoteSession(t *testing.T, authority string) *remotessh.Session {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration test requires Unix host")
	}
	bin := buildTestRemoteServerBinary(t)
	cmd := exec.Command(bin, "stdio")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start huncrow-remote stdio: %v", err)
	}
	rwc := &stdioPipeRWC{r: stdout, w: stdin, cmd: cmd}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sess, err := remotessh.ConnectTransport(ctx, rwc, remotessh.ConnectOptions{
		Authority:         authority,
		AppVersion:        "0.0.0-test",
		KeepAliveInterval: -1,
	})
	if err != nil {
		_ = rwc.Close()
		t.Fatalf("ConnectTransport: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess
}

func newSyncWorkbench(t *testing.T, opts Options) (*Workbench, func()) {
	t.Helper()
	opts.SkipOnboarding = true
	w := New(opts)
	queue := make(chan func(), 256)
	w.updateFn = func(fn func()) {
		queue <- fn
	}
	drain := func() {
		for {
			select {
			case fn := <-queue:
				fn()
			default:
				return
			}
		}
	}
	t.Cleanup(func() {
		drain()
		w.shutdown()
		drain()
	})
	return w, drain
}

func waitRemoteUntil(t *testing.T, drain func(), timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		drain()
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	drain()
	if !cond() {
		t.Fatalf("timed out waiting for %s", desc)
	}
}

func TestRemoteSSHHostPickerAndAddHost(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(sshDir, "config")
	if err := os.WriteFile(cfgPath, []byte("Host devbox\n  HostName 10.0.0.2\n  User alice\n  Port 2222\n\nHost prod\n  HostName prod.internal\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w, drain := newSyncWorkbench(t, Options{HomeDir: home})
	w.recentFolders = []session.RecentEntry{
		{Path: "ssh://devbox/home/alice/repo"},
		{Path: "/Users/local/proj"},
	}

	w.openRemoteHostPicker()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return !w.remote.hostPicker.loading }, "ssh config load")

	items := w.sshHostPickerItems("")
	// devbox from recent (deduplicated against config), prod from config, plus Add Host and Edit Config.
	if len(items) < 4 {
		t.Fatalf("sshHostPickerItems(\"\") returned %d items, want >= 4: %+v", len(items), items)
	}
	if items[0].title != "devbox" || !strings.Contains(items[0].detail, "/home/alice/repo") {
		t.Fatalf("items[0] = %+v, want recent devbox with /home/alice/repo", items[0])
	}
	if items[1].title != "prod" || !strings.Contains(items[1].detail, "prod.internal") {
		t.Fatalf("items[1] = %+v, want config prod", items[1])
	}

	// Ad-hoc user@host:port query produces a direct-connect row.
	adhoc := w.sshHostPickerItems("bob@10.0.0.9:2200")
	wantDirect := locales.RemoteSSHPickConnectDirect("bob@10.0.0.9:2200")
	foundDirect := slices.ContainsFunc(adhoc, func(it omniItem) bool { return it.title == wantDirect })
	if !foundDirect {
		t.Fatalf("ad-hoc query missing %q in %+v", wantDirect, adhoc)
	}

	// Add-Host dialog renders and writes a new Host entry to ~/.ssh/config.
	w.openRemoteAddHostDialog("carol@10.0.0.5:2222")
	tt := ui.NewTester(w.View, 1100, 720)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleDialog, locales.RemoteSSHAddHostTitle()); !ok {
		t.Fatalf("missing Add SSH Host dialog %q", locales.RemoteSSHAddHostTitle())
	}
	w.remote.addHost.alias = "staging"
	w.submitRemoteAddHost(w.remote.addHost)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return w.remote.addHost == nil }, "add host save")

	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawCfg), "Host staging") || !strings.Contains(string(rawCfg), "HostName 10.0.0.5") {
		t.Fatalf("ssh config missing saved host:\n%s", rawCfg)
	}
}

func TestRemoteSSHAskPassDialogs(t *testing.T) {
	w, drain := newSyncWorkbench(t, Options{})
	tt := ui.NewTester(w.View, 1100, 720)

	// 1. HostKey verification approve flow.
	hostKeyCh := make(chan remotessh.PromptResponse, 1)
	go func() {
		resp, err := w.promptRemoteAskPass(context.Background(), 0, "devbox", remotessh.PromptRequest{
			Kind:        remotessh.PromptHostKey,
			Host:        "devbox",
			KeyType:     "ED25519",
			Fingerprint: "SHA256:abcdef123456",
		})
		if err != nil {
			t.Errorf("promptRemoteAskPass(HostKey) err = %v", err)
		}
		hostKeyCh <- resp
	}()
	waitRemoteUntil(t, drain, 3*time.Second, func() bool { return w.remote.askPass != nil }, "host key modal open")
	tt.Frame()

	if _, ok := tt.AccessByRole(ui.RoleAlertDialog, locales.RemoteSSHAskPassHostKeyTitle()); !ok {
		t.Fatalf("missing HostKey alert dialog %q", locales.RemoteSSHAskPassHostKeyTitle())
	}
	trustBtn, ok := tt.AccessByRole(ui.RoleButton, locales.RemoteSSHAskPassTrustConnect())
	if !ok {
		t.Fatalf("missing Trust & Connect button")
	}
	tt.ClickAt(trustBtn.Bounds.X+trustBtn.Bounds.W/2, trustBtn.Bounds.Y+trustBtn.Bounds.H/2)
	tt.Frame()

	select {
	case resp := <-hostKeyCh:
		if !resp.Approved || string(resp.Value) != "yes" {
			t.Fatalf("host key response = %+v, want Approved=true Value=yes", resp)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for host key response")
	}

	// 2. Masked Password submit flow — verify secret returned, cleared, and never logged.
	passCh := make(chan remotessh.PromptResponse, 1)
	go func() {
		resp, err := w.promptRemoteAskPass(context.Background(), 0, "devbox", remotessh.PromptRequest{
			Kind:      remotessh.PromptPassword,
			Host:      "devbox",
			RawPrompt: "alice@devbox's password:",
			Secret:    true,
		})
		if err != nil {
			t.Errorf("promptRemoteAskPass(Password) err = %v", err)
		}
		passCh <- resp
	}()
	waitRemoteUntil(t, drain, 3*time.Second, func() bool { return w.remote.askPass != nil }, "password modal open")
	tt.Frame()

	if _, ok := tt.AccessByRole(ui.RoleTextField, locales.RemoteSSHAskPassPasswordTitle("devbox")); !ok {
		t.Fatalf("missing masked password text field")
	}
	const secret = "s3cr3t-passphrase-value"
	w.remote.askPass.input = secret
	tt.Frame()
	submitBtn, ok := tt.AccessByRole(ui.RoleButton, locales.RemoteSSHAskPassSubmit())
	if !ok {
		t.Fatalf("missing AskPass submit button")
	}
	tt.ClickAt(submitBtn.Bounds.X+submitBtn.Bounds.W/2, submitBtn.Bounds.Y+submitBtn.Bounds.H/2)
	tt.Frame()

	select {
	case resp := <-passCh:
		if !resp.Approved || string(resp.Value) != secret {
			t.Fatalf("password response = Approved:%v len:%d, want Approved:true secret", resp.Approved, len(resp.Value))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for password response")
	}
	for ch := range outputChannelCount {
		for _, line := range w.output.lines(ch) {
			if strings.Contains(line.text, secret) {
				t.Fatalf("secret leaked into output channel %d: %q", ch, line.text)
			}
		}
	}

	// 3. Cancel flow returns Approved=false.
	cancelCh := make(chan remotessh.PromptResponse, 1)
	go func() {
		resp, _ := w.promptRemoteAskPass(context.Background(), 0, "devbox", remotessh.PromptRequest{
			Kind:      remotessh.PromptOTP,
			Host:      "devbox",
			RawPrompt: "Verification code:",
		})
		cancelCh <- resp
	}()
	waitRemoteUntil(t, drain, 3*time.Second, func() bool { return w.remote.askPass != nil }, "otp modal open")
	tt.Frame()
	cancelBtn, ok := tt.AccessByRole(ui.RoleButton, locales.ActionCancel())
	if !ok {
		t.Fatalf("missing AskPass cancel button")
	}
	tt.ClickAt(cancelBtn.Bounds.X+cancelBtn.Bounds.W/2, cancelBtn.Bounds.Y+cancelBtn.Bounds.H/2)
	tt.Frame()
	select {
	case resp := <-cancelCh:
		if resp.Approved {
			t.Fatal("canceled AskPass returned Approved=true")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for canceled AskPass response")
	}
}

func TestRemoteSSHPathPickerAndPermanentDeleteAndWorkspaceE2E(t *testing.T) {
	remoteBase := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(remoteBase); err == nil {
		remoteBase = resolved
	}
	projDir := filepath.Join(remoteBase, "proj")
	subDir := filepath.Join(projDir, "pkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	readmePath := filepath.Join(projDir, "README.md")
	mainPath := filepath.Join(subDir, "main.go")
	delPath := filepath.Join(projDir, "temp.txt")
	outsidePath := filepath.Join(remoteBase, "outside.txt")
	if err := os.WriteFile(readmePath, []byte("# Remote Proj\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainPath, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(delPath, []byte("delete me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsidePath, []byte("external remote content\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stateDir := t.TempDir()
	w, drain := newSyncWorkbench(t, Options{StateDir: stateDir, AppVersion: "0.0.0-test"})
	sess := startTestRemoteSession(t, "testbox")

	// 1. Wire connectSSHHost with progress stages and verify outputRemote logging.
	w.remote.connectFn = func(_ context.Context, opts remotessh.ConnectOptions) (*remotessh.Session, error) {
		if opts.Bootstrap.OnProgress != nil {
			opts.Bootstrap.OnProgress(remotessh.BootstrapProgress{Stage: remotessh.StageProbing})
			opts.Bootstrap.OnProgress(remotessh.BootstrapProgress{Stage: remotessh.StageUploading, Done: 50, Total: 100})
			opts.Bootstrap.OnProgress(remotessh.BootstrapProgress{Stage: remotessh.StageStartingDaemon})
			opts.Bootstrap.OnProgress(remotessh.BootstrapProgress{Stage: remotessh.StageReady})
		}
		return sess, nil
	}

	projPOSIX := filepath.ToSlash(projDir)
	w.connectSSHHost(remotessh.HostTarget{Host: "testbox"}, projPOSIX)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool { return w.ws != nil && w.ws.IsRemote() }, "remote workspace open")

	if wantID, _ := remoteuri.Format("testbox", projPOSIX); w.workspaceID() != wantID {
		t.Fatalf("workspaceID() = %q, want %q", w.workspaceID(), wantID)
	}
	if !w.pathStyle().IsPOSIX() {
		t.Fatal("expected POSIX pathStyle for remote workspace")
	}
	// Verify bootstrap stages were logged to outputRemote.
	var logJoined strings.Builder
	for _, l := range w.output.lines(outputRemote) {
		logJoined.WriteString(l.text)
		logJoined.WriteByte('\n')
	}
	if !strings.Contains(logJoined.String(), locales.RemoteSSHStageProbing()) ||
		!strings.Contains(logJoined.String(), locales.RemoteSSHStageStartingDaemon()) {
		t.Fatalf("outputRemote missing bootstrap stages:\n%s", logJoined.String())
	}

	// Verify file tree listed remote entries.
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return len(w.tree.entries[w.ws.Root()]) > 0 }, "remote tree list")

	// Verify local-only Reveal action is hidden on remote tree menu while Copy Remote Path & Open in Remote Terminal exist.
	treeMenu := w.treeRowMenuEntries(fsutil.POSIXStyle().Join(w.ws.Root(), "README.md"))
	if _, hasReveal := findMenuEntry(treeMenu, w.revealLabel()); hasReveal {
		t.Fatalf("remote treeMenuEntries unexpectedly includes %q", w.revealLabel())
	}
	if _, hasCopy := findMenuEntry(treeMenu, locales.ActionCopyRemotePath()); !hasCopy {
		t.Fatalf("remote treeMenuEntries missing %q", locales.ActionCopyRemotePath())
	}
	if _, hasTerm := findMenuEntry(treeMenu, locales.ActionOpenInRemoteTerminal()); !hasTerm {
		t.Fatalf("remote treeMenuEntries missing %q", locales.ActionOpenInRemoteTerminal())
	}

	// 2. Open remote workspace file, edit, save, and verify remote disk contents + drafts roundtrip.
	remoteMain := fsutil.POSIXStyle().Join(w.ws.Root(), "pkg/main.go")
	tab := w.openFile(remoteMain, false)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return tab.kind == kindText && tab.st != nil }, "remote main.go load")
	if got := tab.st.Buffer.String(); got != "package pkg\n" {
		t.Fatalf("loaded remote main.go = %q, want %q", got, "package pkg\n")
	}
	tab.st.Buffer.Edit(editor.Edit{Start: 0, End: len("package pkg\n"), Text: "package pkg\n// edited\n"})
	w.saveTab(tab, true)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return !tab.dirty() && w.savingTab(tab) == nil }, "remote save")
	diskBytes, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(diskBytes) != "package pkg\n// edited\n" {
		t.Fatalf("remote saved file = %q, want updated content", string(diskBytes))
	}

	// Make an unsaved edit and flush remote workspace drafts.
	tab.st.Buffer.Edit(editor.Edit{Start: len(diskBytes), End: len(diskBytes), Text: "// draft\n"})
	if err := w.flushDrafts(); err != nil {
		t.Fatalf("flushDrafts: %v", err)
	}
	snap, err := session.LoadWorkspaceDrafts(stateDir, w.ws)
	if err != nil {
		t.Fatalf("LoadWorkspaceDrafts: %v", err)
	}
	if len(snap.Drafts) != 1 || !strings.Contains(snap.Drafts[0].Text, "// draft\n") {
		t.Fatalf("remote workspace drafts = %+v, want saved draft for main.go", snap.Drafts)
	}

	// 3. Open remote file OUTSIDE workspace root — verify ExternalRemote=true and loads remote content.
	outsidePOSIX := filepath.ToSlash(outsidePath)
	extTab := w.openRemoteExternalFile(outsidePOSIX, false)
	if extTab == nil {
		t.Fatal("openRemoteExternalFile returned nil")
	}
	if !extTab.documentFile().ExternalRemote || extTab.documentFile().Workspace != w.ws {
		t.Fatalf("external remote tab documentFile = %+v, want ExternalRemote=true Workspace=w.ws", extTab.documentFile())
	}
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return extTab.kind == kindText && extTab.st != nil }, "external remote file load")
	if got := extTab.st.Buffer.String(); got != "external remote content\n" {
		t.Fatalf("external remote file content = %q", got)
	}

	// 4. Remote Path Picker navigation (list -> enter subdir -> Up -> confirm) in Light & Dark themes.
	for _, tc := range []struct {
		name string
		mode theme.Mode
	}{{"light", theme.ModeLight}, {"dark", theme.ModeDark}} {
		t.Run("picker_"+tc.name, func(t *testing.T) {
			w.setMode(tc.mode)
			picked := ""
			w.openRemotePathPicker(remotePickFolder, projPOSIX, func(p string) { picked = p }, nil)
			waitRemoteUntil(t, drain, 5*time.Second, func() bool { return !w.remote.picker.loading && len(w.remote.picker.entries) > 0 }, "remote picker list")

			tt := ui.NewTester(w.View, 1200, 760)
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleDialog, locales.RemotePathPickFolderTitle("testbox")); !ok {
				t.Fatalf("missing remote path picker dialog")
			}
			// Click into "pkg" subdirectory.
			pkgBtn, ok := tt.AccessByRole(ui.RoleButton, "pkg")
			if !ok {
				t.Fatalf("missing pkg folder row in remote path picker")
			}
			tt.ClickAt(pkgBtn.Bounds.X+pkgBtn.Bounds.W/2, pkgBtn.Bounds.Y+pkgBtn.Bounds.H/2)
			waitRemoteUntil(t, drain, 5*time.Second, func() bool {
				return !w.remote.picker.loading && w.remote.picker.dir == fsutil.POSIXStyle().Join(projPOSIX, "pkg")
			}, "enter pkg subdir")
			tt.Frame()

			// Navigate back Up to proj.
			upBtn, ok := tt.AccessByRole(ui.RoleButton, locales.RemotePathPickUp())
			if !ok {
				t.Fatalf("missing Up button in remote path picker")
			}
			tt.ClickAt(upBtn.Bounds.X+upBtn.Bounds.W/2, upBtn.Bounds.Y+upBtn.Bounds.H/2)
			waitRemoteUntil(t, drain, 5*time.Second, func() bool {
				return !w.remote.picker.loading && w.remote.picker.dir == projPOSIX
			}, "navigate up to proj")
			tt.Frame()

			// Confirm Open.
			openBtn, ok := tt.AccessByRole(ui.RoleButton, locales.RemotePathPickOpen())
			if !ok {
				t.Fatalf("missing Open confirm button")
			}
			tt.ClickAt(openBtn.Bounds.X+openBtn.Bounds.W/2, openBtn.Bounds.Y+openBtn.Bounds.H/2)
			tt.Frame()
			if picked != projPOSIX {
				t.Fatalf("picked = %q, want %q", picked, projPOSIX)
			}
		})
	}

	// 5. Permanent Delete Danger Dialog — verify default focus is on Cancel and confirm deletes file on remote.
	remoteDel := fsutil.POSIXStyle().Join(w.ws.Root(), "temp.txt")
	w.trash(remoteDel)
	if w.ask == nil || !w.ask.danger || w.ask.title != locales.RemoteDeleteDialogTitle() {
		t.Fatalf("w.ask = %+v, want danger remote permanent delete dialog", w.ask)
	}
	tt := ui.NewTester(w.View, 1200, 760)
	tt.Frame()
	cancelInfo, ok := tt.AccessByRole(ui.RoleButton, locales.ActionCancel())
	if !ok {
		t.Fatal("missing Cancel button in permanent delete dialog")
	}
	if !cancelInfo.Focused {
		t.Fatal("expected default focus on Cancel button in remote permanent delete danger dialog")
	}
	confirmInfo, ok := tt.AccessByRole(ui.RoleButton, locales.RemoteDeleteConfirm())
	if !ok {
		t.Fatal("missing Delete Permanently button")
	}
	if confirmInfo.Focused {
		t.Fatal("Delete Permanently button must not have default focus")
	}
	tt.ClickAt(confirmInfo.Bounds.X+confirmInfo.Bounds.W/2, confirmInfo.Bounds.Y+confirmInfo.Bounds.H/2)
	tt.Frame()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		_, err := os.Stat(delPath)
		return os.IsNotExist(err)
	}, "remote permanent delete")

	// 6. Remote Save As via built-in Remote Path Picker writes new file on remote host.
	uTab := w.newUntitledTab()
	uTab.st.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: "saved via remote picker\n"})
	w.saveAs(uTab)
	if !w.remote.picker.open || w.remote.picker.mode != remotePickSave {
		t.Fatalf("saveAs on remote did not open remotePickSave picker: open=%v mode=%v", w.remote.picker.open, w.remote.picker.mode)
	}
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return !w.remote.picker.loading }, "save-as picker list")
	w.remote.picker.dir = w.ws.Root()
	w.remote.picker.pathInput = w.ws.Root()
	w.remote.picker.saveName = "created_remote.txt"
	w.confirmRemotePathPicker(w.remotePickerConfirmPath())
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return !uTab.isUntitled() && !uTab.dirty() }, "remote save-as complete")
	createdBytes, err := os.ReadFile(filepath.Join(projDir, "created_remote.txt"))
	if err != nil {
		t.Fatalf("read remote saved-as file: %v", err)
	}
	if string(createdBytes) != "saved via remote picker\n" {
		t.Fatalf("saved-as remote file = %q", string(createdBytes))
	}

	// 7. Disconnect banner renders in both Light & Dark themes with Reconnect button.
	w.remote.disconnected = true
	for _, mode := range []theme.Mode{theme.ModeLight, theme.ModeDark} {
		w.setMode(mode)
		tt.Frame()
		if _, ok := tt.AccessByRole(ui.RoleButton, locales.RemoteSSHReconnectAction()); !ok {
			t.Fatalf("missing Reconnect button in disconnect banner (mode=%v)", mode)
		}
	}
}
