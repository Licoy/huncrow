package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/snippets"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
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

func buildPhase2HelperBin(t *testing.T, name, src string) string {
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
	cmd := exec.Command("go", "build", "-o", binPath, srcPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", name, err, string(out))
	}
	return binPath
}

func openPhase2RemoteWorkbench(t *testing.T, userData, authority, localDir string, configure func(*Workbench)) (*Workbench, func()) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration tests require Unix host")
	}
	resolved := localDir
	if r, err := filepath.EvalSymlinks(localDir); err == nil {
		resolved = r
	}
	sess := startTestRemoteSession(t, authority)
	w, drain := newSyncWorkbench(t, Options{
		UserData: userData,
	})
	if configure != nil {
		configure(w)
	}
	uri, err := remoteuri.Format(authority, filepath.ToSlash(resolved))
	if err != nil {
		t.Fatalf("remoteuri.Format: %v", err)
	}
	w.attachRemoteSession(sess, authority, filepath.ToSlash(resolved))
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return w.ws != nil && w.ws.IsRemote() && !w.openingWorkspace && w.ws.ID() == uri
	}, "remote workspace open")
	return w, drain
}

func trustRemoteWorkbenchViaUI(t *testing.T, w *Workbench, drain func()) {
	t.Helper()
	w.manageWorkspaceTrust()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.ask != nil && w.ask.do != nil
	}, "remote trust confirmation dialog")
	do := w.ask.do
	w.ask = nil
	do()
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return w.trust.ctx != nil && !w.trust.changing && w.remote.wsBackend != nil && !w.remote.wsBackend.Restricted()
	}, "remote workspace trusted and daemon unlocked")
}

func TestRemoteSSHPhase2TrustAndRestrictedMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration test requires Unix host")
	}
	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r
	}
	userData := filepath.Join(base, "userdata")
	projDir := filepath.Join(base, "trustproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, projDir, "init")
	runTestGit(t, projDir, "config", "user.name", "Huncrow Test")
	runTestGit(t, projDir, "config", "user.email", "test@huncrow.local")
	if err := os.WriteFile(filepath.Join(projDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, projDir, "add", "main.go")
	runTestGit(t, projDir, "commit", "-m", "initial")

	w, drain := openPhase2RemoteWorkbench(t, userData, "trustbox", projDir, func(wb *Workbench) {
		wb.set.LSPEnabled = true
		wb.set.FormatFormatters = map[string]settings.Formatter{
			"upper": {Command: []string{"cat"}, Languages: []string{"go"}},
		}
	})

	// 1. Untrusted by default: daemon is restricted, banner shown, Git/LSP/Format blocked.
	if w.trust.ctx != nil {
		t.Fatal("new remote workspace must open untrusted")
	}
	if w.remote.wsBackend == nil || !w.remote.wsBackend.Restricted() {
		t.Fatal("new remote workspace backend must open Restricted=true")
	}
	if !w.trustBannerShown() {
		t.Fatal("trustBannerShown() = false on untrusted remote workspace, want true")
	}
	if w.gitReady || w.lsp.mgr != nil {
		t.Fatalf("untrusted remote workspace started Git (%v) or LSP (%v)", w.gitReady, w.lsp.mgr != nil)
	}

	tab := w.openFile(fsutil.POSIXStyle().Join(w.ws.Root(), "main.go"), false)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return tab.kind == kindText && tab.st != nil }, "main.go load")
	res, _ := w.formatResolution(tab)
	if res.Err != errFormatRestricted {
		t.Fatalf("untrusted remote formatResolution err = %v, want errFormatRestricted", res.Err)
	}

	// 2. Trust interactively: InspectWorkspace succeeds while restricted, then SaveRemoteWorkspaceTrust + SetRestricted(false).
	trustRemoteWorkbenchViaUI(t, w, drain)
	if w.trustBannerShown() {
		t.Fatal("trustBannerShown() = true after trusting remote workspace")
	}
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return w.gitReady && w.git.repo != nil && w.git.repo.IsRemote() && w.lsp.mgr != nil
	}, "remote Git + LSP started after trust")

	savedID := w.trust.id
	savedWSID := w.ws.ID()
	trusted, err := session.LoadRemoteWorkspaceTrust(w.stateDir(), savedWSID, savedID)
	if err != nil || !trusted {
		t.Fatalf("LoadRemoteWorkspaceTrust after trust = (%v, %v), want (true, nil)", trusted, err)
	}

	// 3. Close first window and reopen same remote workspace with same UserData -> automatically trusted and daemon unlocked!
	w.shutdown()
	drain()
	w2, drain2 := openPhase2RemoteWorkbench(t, userData, "trustbox", projDir, func(wb *Workbench) {
		wb.set.LSPEnabled = true
	})
	if w2.trust.ctx == nil {
		t.Fatal("reopened trusted remote workspace should automatically be trusted")
	}
	if w2.remote.wsBackend == nil || w2.remote.wsBackend.Restricted() {
		t.Fatal("reopened trusted remote workspace must unlock remote daemon (Restricted=false)")
	}
	waitRemoteUntil(t, drain2, 10*time.Second, func() bool {
		return w2.gitReady && w2.git.repo != nil && w2.git.repo.IsRemote() && w2.lsp.mgr != nil
	}, "reopened remote workspace Git + LSP ready")

	// Add a synthetic auto-terminal bound to workspace root to verify revoke drops it.
	autoTerm := &termSession{id: 999, dir: w2.ws.Root(), autoRoot: w2.ws.Root(), remote: true}
	w2.term.sessions = append(w2.term.sessions, autoTerm)

	// 4. Revoke trust: stops Git/LSP/auto-terminals, removes trust record, and re-restricts remote daemon.
	w2.revokeWorkspaceTrust()
	if w2.trust.ctx != nil || w2.lsp.mgr != nil || w2.git.repo != nil {
		t.Fatalf("revokeWorkspaceTrust left active state: trust=%v lsp=%v repo=%v", w2.trust.ctx != nil, w2.lsp.mgr != nil, w2.git.repo != nil)
	}
	if slices.Contains(w2.term.sessions, autoTerm) {
		t.Fatal("revokeWorkspaceTrust did not drop remote auto-terminal")
	}
	waitRemoteUntil(t, drain2, 5*time.Second, func() bool {
		return !w2.trust.changing && w2.remote.wsBackend != nil && w2.remote.wsBackend.Restricted()
	}, "remote daemon re-restricted after revoke")

	trusted, err = session.LoadRemoteWorkspaceTrust(w2.stateDir(), savedWSID, savedID)
	if err != nil || trusted {
		t.Fatalf("LoadRemoteWorkspaceTrust after revoke = (%v, %v), want (false, nil)", trusted, err)
	}
}

func TestRemoteSSHPhase2GitMultiRepoWatchAndDiscard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration test requires Unix host")
	}
	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r
	}
	userData := filepath.Join(base, "userdata")
	wsDir := filepath.Join(base, "multirepo")
	repoADir := filepath.Join(wsDir, "repo-a")
	repoBDir := filepath.Join(wsDir, "repo-b")
	for _, dir := range []string{repoADir, repoBDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, dir, "init")
		runTestGit(t, dir, "config", "user.name", "Huncrow Test")
		runTestGit(t, dir, "config", "user.email", "test@huncrow.local")
		if err := os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, dir, "add", "readme.txt")
		runTestGit(t, dir, "commit", "-m", "init "+filepath.Base(dir))
	}

	w, drain := openPhase2RemoteWorkbench(t, userData, "gitbox", wsDir, nil)
	trustRemoteWorkbenchViaUI(t, w, drain)

	// Wait for multi-repo discovery and both repos to open.
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return len(w.git.discovery.Repos) == 2 && len(w.git.openRepoStates()) == 2
	}, "multi-repo remote discovery & open")

	posix := fsutil.POSIXStyle()
	repoARoot := posix.Join(w.ws.Root(), "repo-a")
	repoBRoot := posix.Join(w.ws.Root(), "repo-b")

	rsA := w.git.repoFor(posix.Join(repoARoot, "readme.txt"))
	rsB := w.git.repoFor(posix.Join(repoBRoot, "readme.txt"))
	if rsA == nil || rsB == nil || rsA == rsB {
		t.Fatalf("repoFor failed to distinguish multi-repo files: rsA=%v rsB=%v", rsA, rsB)
	}
	if !rsA.repo.IsRemote() || !rsB.repo.IsRemote() {
		t.Fatal("discovered remote repos must report IsRemote() == true")
	}

	// Verify POSIX case-sensitive repoFor matching (even when client runs on macOS!).
	if got := w.git.repoFor(posix.Join(w.ws.Root(), "REPO-A", "readme.txt")); got != nil {
		t.Fatalf("POSIX repoFor matched wrong-case path REPO-A: got %v, want nil", got.real)
	}

	// Modify file in repo-a, wait for status refresh, then stage & commit via remote Git.
	if err := os.WriteFile(filepath.Join(repoADir, "readme.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.refreshGit()
	waitRemoteUntil(t, drain, 8*time.Second, func() bool {
		return len(rsA.status.Files) == 1 && rsA.status.Files[0].Path == "readme.txt"
	}, "remote status detects modified readme.txt")

	ctx := context.Background()
	if err := rsA.repo.Stage(ctx, "readme.txt"); err != nil {
		t.Fatalf("remote Stage: %v", err)
	}
	if err := rsA.repo.Commit(ctx, "remote commit", gitx.CommitOptions{}); err != nil {
		t.Fatalf("remote Commit: %v", err)
	}
	w.refreshGit()
	waitRemoteUntil(t, drain, 8*time.Second, func() bool {
		return len(rsA.status.Files) == 0 && rsA.last.Subject == "remote commit"
	}, "remote status reflects commit")

	// External commit on remote host must trigger remote .git watcher and refresh status/history!
	if err := os.WriteFile(filepath.Join(repoADir, "watch.txt"), []byte("watched\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repoADir, "add", "watch.txt")
	runTestGit(t, repoADir, "commit", "-m", "external watch commit")
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return rsA.last.Subject == "external watch commit"
	}, "remote .git watch refreshed after external commit")

	// Modify tracked file in repo-b and Discard via UI method: restores file and NEVER writes to local stateDir/discard.
	if err := os.WriteFile(filepath.Join(repoBDir, "readme.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.refreshGit()
	waitRemoteUntil(t, drain, 8*time.Second, func() bool {
		return len(rsB.status.Files) == 1
	}, "repo-b dirty before discard")

	w.discardFor(rsB, []string{"readme.txt"})
	waitRemoteUntil(t, drain, 8*time.Second, func() bool {
		return !rsB.busy && len(rsB.status.Files) == 0
	}, "remote discard completed")

	got, err := os.ReadFile(filepath.Join(repoBDir, "readme.txt"))
	if err != nil || string(got) != "v1\n" {
		t.Fatalf("after remote discard readme.txt = %q (err=%v), want %q", string(got), err, "v1\n")
	}
	if _, err := os.Stat(filepath.Join(w.stateDir(), "discard")); !os.IsNotExist(err) {
		t.Fatalf("remote discard must NOT write local client discard backup dir, stat err = %v", err)
	}
}

func TestRemoteSSHPhase2LSPExternalGoToDefAndInstallHint(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration test requires Unix host")
	}
	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r
	}
	userData := filepath.Join(base, "userdata")
	wsDir := filepath.Join(base, "lspproj")
	extDir := filepath.Join(base, "stdlib")
	if err := os.MkdirAll(filepath.Join(wsDir, ".vscode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "main.go"), []byte("package demo\nfunc main() { RemoteDef() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	extFile := filepath.Join(extDir, "print.go")
	extContent := "package stdlib\nfunc RemoteDef() {}\n"
	if err := os.WriteFile(extFile, []byte(extContent), 0o644); err != nil {
		t.Fatal(err)
	}
	vscodeJSON := `{"python.defaultInterpreterPath": "/opt/venv/bin/python", "terminal.integrated.env.linux": {"REMOTE_FROM_VSCODE": "yes"}, "terminal.integrated.env.osx": {"REMOTE_FROM_VSCODE": "yes"}}`
	if err := os.WriteFile(filepath.Join(wsDir, ".vscode", "settings.json"), []byte(vscodeJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	fakeLSPBin := buildPhase2HelperBin(t, "fake-remote-lsp", phase2FakeLSPSource)

	w, drain := openPhase2RemoteWorkbench(t, userData, "lspbox", wsDir, func(wb *Workbench) {
		wb.set.LSPEnabled = true
		// Seed a local lspinstall command override to verify remote lspSpecs() ignores it.
		wb.lsp.install = &lspInstallState{
			snapshot: lspInstallSnapshot{
				commands: map[string][]string{
					"gopls": {"/local/client/only/gopls"},
				},
			},
		}
		wb.set.LSPServers = map[string]settings.LSPServer{
			"gopls": {
				Command: []string{fakeLSPBin},
				Env:     map[string]string{"FAKE_LSP_DEF_TARGET": filepath.ToSlash(extFile)},
			},
		}
	})

	// Verify local lspinstall binary path is NOT merged into remote specs.
	for _, spec := range w.lspSpecs() {
		if spec.Name == "gopls" && len(spec.Command) > 0 && spec.Command[0] == "/local/client/only/gopls" {
			t.Fatalf("remote lspSpecs leaked local lspinstall binary path: %+v", spec.Command)
		}
	}

	trustRemoteWorkbenchViaUI(t, w, drain)

	// Wait for remote LSP manager and .vscode/settings.json configuration to load.
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return w.lsp.mgr != nil && w.lsp.settingsLoaded && w.lsp.hasConfiguration
	}, "remote LSP manager + .vscode/settings.json configuration")

	// Open main.go -> triggers remote fake LSP start + diagnostics.
	mainPath := fsutil.POSIXStyle().Join(w.ws.Root(), "main.go")
	tab := w.openFile(mainPath, false)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		if tab.kind != kindText || tab.st == nil || !tab.lspOpen {
			return false
		}
		st, ok := w.lspStatusForTab(tab)
		return ok && st.State == lsp.Ready
	}, "remote LSP Ready for main.go")

	// Go-to-Definition jumps to external remote file outside workspace root via ExternalRemote tab.
	offset := strings.Index(tab.st.Buffer.String(), "RemoteDef")
	if offset < 0 {
		t.Fatal("RemoteDef not found in main.go")
	}
	extPOSIX := filepath.ToSlash(extFile)
	tab.st.Select(offset, offset)
	w.run(actionPeekDefinition)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		s := w.lsp.def.peek
		return s != nil && s.st != nil
	}, "peek loaded the external source over the remote workspace")
	s := w.lsp.def.peek
	if s.location().Path != extPOSIX || s.line != 2 || !s.st.ReadOnly || s.st.Buffer.String() != extContent ||
		w.activeTab() != tab || len(w.tabs) != 1 {
		t.Fatalf("external peek = %+v, active tab = %s", s, w.activeTab().path)
	}
	if file := locationFile(w.ws, extPOSIX); !file.ExternalRemote || file.Workspace != w.ws {
		t.Fatalf("external peek lost its remote scope: %+v", file)
	}
	w.closePeek()
	w.goToDefinition(tab, offset)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		cur := w.activeTab()
		return cur != nil && cur.path == extPOSIX && cur.kind == kindText && cur.st != nil
	}, "goToDefinition opened external remote file")

	extTab := w.activeTab()
	if !extTab.externalRemote || extTab.access != libraryDocument || extTab.scope != w.ws {
		t.Fatalf("external remote definition tab = (externalRemote=%v access=%v scope=%v), want ExternalRemote=true libraryDocument scope=w.ws",
			extTab.externalRemote, extTab.access, extTab.scope == w.ws)
	}
	if !extTab.st.ReadOnly {
		t.Fatal("external remote definition tab must be read-only")
	}
	if got := extTab.st.Buffer.String(); got != extContent {
		t.Fatalf("external remote definition content = %q, want %q", got, extContent)
	}

	// Missing remote LSP: suppresses local lspinstall modal and provides remote install hint + terminal action.
	missingSt := lsp.ServerStatus{
		Name:        "pyright",
		State:       lsp.Missing,
		InstallHint: "npm install -g pyright",
	}
	w.openLSPInstallDialog(missingSt)
	if w.lsp.installDialog != nil {
		t.Fatal("openLSPInstallDialog must suppress local modal on remote workspace")
	}
	if w.lspInstallActionsForName("pyright") != 0 {
		t.Fatal("lspInstallActionsForName must return 0 on remote workspace")
	}
	entries := w.remoteMissingLSPMenuEntries(missingSt, ui.Services{})
	wantNotice := locales.LspMissingInRemoteSSH("pyright", w.remoteAuthority())
	wantRun := locales.LspRemoteInstallInTerminal("pyright")
	var foundNotice bool
	var runEntry *menuEntry
	for i := range entries {
		if entries[i].Label == wantNotice && entries[i].Disabled {
			foundNotice = true
		}
		if entries[i].Label == wantRun && entries[i].Do != nil {
			runEntry = &entries[i]
		}
	}
	if !foundNotice {
		t.Fatalf("remoteMissingLSPMenuEntries missing remote notice %q", wantNotice)
	}
	if runEntry == nil {
		t.Fatalf("remoteMissingLSPMenuEntries missing install action %q", wantRun)
	}

	// Intercept terminal start so we verify one-click action sends the install command to a remote terminal.
	var startedTerm *termSession
	w.term.startFn = func(s *termSession, _ func() error) {
		s.remote = true
		startedTerm = s
	}
	runEntry.Do()
	if startedTerm == nil || string(startedTerm.send) != missingSt.InstallHint {
		t.Fatalf("remote install terminal action started=%v send=%q, want %q", startedTerm != nil, string(startedTerm.send), missingSt.InstallHint)
	}
}

func TestRemoteSSHPhase2FormatterAndProjectSnippets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration test requires Unix host")
	}
	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r
	}
	userData := filepath.Join(base, "userdata")
	wsDir := filepath.Join(base, "fmtproj")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "sample.go"), []byte("hello remote\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fakeFmtBin := buildPhase2HelperBin(t, "fake-remote-fmt", phase2FakeFmtSource)

	w, drain := openPhase2RemoteWorkbench(t, userData, "fmtbox", wsDir, func(wb *Workbench) {
		wb.set.FormatFormatters = map[string]settings.Formatter{
			"stdin-upper": {
				Command:   []string{fakeFmtBin, "--stdin"},
				Languages: []string{"go"},
			},
			"file-upper": {
				Command:   []string{fakeFmtBin, "--file", "${file}"},
				Input:     "file",
				Languages: []string{"go"},
			},
		}
	})
	trustRemoteWorkbenchViaUI(t, w, drain)
	waitRemoteUntil(t, drain, 15*time.Second, func() bool { return w.gitReady }, "remote gitReady")

	// 1. Remote formatter lookup via format.LookRemote.
	w.lookUpFormatters()
	waitRemoteUntil(t, drain, 8*time.Second, func() bool {
		r1 := w.formatSettings.results["stdin-upper"]
		r2 := w.formatSettings.results["file-upper"]
		return r1.checked && r1.found && r2.checked && r2.found
	}, "remote LookRemote formatter lookup")

	// 2. Remote formatting: stdin mode & file mode.
	samplePath := fsutil.POSIXStyle().Join(w.ws.Root(), "sample.go")
	tab := w.openFile(samplePath, false)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return tab.kind == kindText && tab.st != nil }, "sample.go load")

	stdinDone := false
	w.startFormat(tab, format.Candidate{
		Kind:      format.KindExternal,
		Name:      "stdin-upper",
		Formatter: w.set.FormatFormatters["stdin-upper"],
	}, nil, func() { stdinDone = true })
	waitRemoteUntil(t, drain, 8*time.Second, func() bool { return stdinDone }, "remote stdin format")
	if got := tab.st.Buffer.String(); got != "HELLO REMOTE\n" {
		t.Fatalf("after remote stdin format = %q, want %q", got, "HELLO REMOTE\n")
	}

	tab.st.Buffer.Edit(editor.Edit{Start: 0, End: tab.st.Buffer.Len(), Text: "file mode text\n"})
	fileDone := false
	w.startFormat(tab, format.Candidate{
		Kind:      format.KindExternal,
		Name:      "file-upper",
		Formatter: w.set.FormatFormatters["file-upper"],
	}, nil, func() { fileDone = true })
	waitRemoteUntil(t, drain, 8*time.Second, func() bool { return fileDone }, "remote file format")
	if got := tab.st.Buffer.String(); got != "FILE MODE TEXT\n" {
		t.Fatalf("after remote file format = %q, want %q", got, "FILE MODE TEXT\n")
	}

	// 3. Remote Project Snippets: create remote .huncrow/snippets/*.code-snippets, reload on applyChanges, expand with POSIX PathStyle, save & delete via remote Workspace.
	snipDir := filepath.Join(wsDir, ".huncrow", "snippets")
	if err := os.MkdirAll(snipDir, 0o755); err != nil {
		t.Fatal(err)
	}
	snipJSON := `{
		"Remote Header": {
			"scope": "go",
			"prefix": "rhdr",
			"body": ["// ${TM_FILENAME} in ${WORKSPACE_NAME} (${RELATIVE_FILEPATH})"]
		}
	}`
	snipPathLocal := filepath.Join(snipDir, "remote.code-snippets")
	if err := os.WriteFile(snipPathLocal, []byte(snipJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	snipPathRemote := fsutil.POSIXStyle().Join(w.ws.Root(), ".huncrow", "snippets", "remote.code-snippets")
	w.applyChanges([]workspace.Change{{Op: workspace.Created, Path: snipPathRemote}})
	waitRemoteUntil(t, drain, 8*time.Second, func() bool {
		lib := w.snippetLibrary()
		if lib == nil {
			return false
		}
		for _, s := range lib.For("go", false) {
			if s.Level == snippets.LevelProject && s.Name == "Remote Header" {
				return true
			}
		}
		return false
	}, "remote project snippet loaded after applyChanges")

	vars := w.buildSnippetVars(tab, editor.Pos{Line: 0, Col: 0}, "", "", "", false)
	if !vars.PathStyle.IsPOSIX() {
		t.Fatal("buildSnippetVars on remote workspace must set POSIX PathStyle")
	}
	expanded, _, ok := expandAndReindentSnippet("// ${TM_FILENAME} in ${WORKSPACE_NAME} (${RELATIVE_FILEPATH})", vars, "", true, 4)
	if !ok || expanded != "// sample.go in fmtproj (sample.go)" {
		t.Fatalf("remote snippet expansion = (%q, %v), want %q", expanded, ok, "// sample.go in fmtproj (sample.go)")
	}

	// Save & Delete a project snippet through w.snippetDirs() (Workspace = remote ws).
	saved, err := snippets.Save(context.Background(), w.snippetDirs(), nil, snippets.Snippet{
		Level:     snippets.LevelProject,
		Name:      "Remote Saved",
		Languages: []string{"go"},
		Prefixes:  []string{"rsave"},
		Body:      "fmt.Println($1)",
	})
	if err != nil {
		t.Fatalf("snippets.Save remote project snippet: %v", err)
	}
	if !strings.HasPrefix(saved.File, fsutil.POSIXStyle().Join(w.ws.Root(), ".huncrow", "snippets")) {
		t.Fatalf("saved remote snippet file = %q, want under remote .huncrow/snippets", saved.File)
	}
	if err := snippets.Delete(context.Background(), w.snippetDirs(), saved); err != nil {
		t.Fatalf("snippets.Delete remote project snippet: %v", err)
	}
}

const phase2FakeLSPSource = `package main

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
			n, err := strconv.Atoi(strings.TrimSpace(line[len("content-length:"):]))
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

func main() {
	br := bufio.NewReader(os.Stdin)
	bw := bufio.NewWriter(os.Stdout)
	send := func(v any) {
		b, _ := json.Marshal(v)
		_ = writeFrame(bw, b)
	}
	defTarget := os.Getenv("FAKE_LSP_DEF_TARGET")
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
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"serverInfo": map[string]any{"name": "fake-remote-lsp", "version": "1.0.0"},
					"capabilities": map[string]any{
						"positionEncoding":   "utf-8",
						"textDocumentSync":   map[string]any{"openClose": true, "change": 1},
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
						"message":  "remote-phase2-diag",
					}},
				},
			})
		case "textDocument/definition":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"uri": (&url.URL{Scheme: "file", Path: defTarget}).String(),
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

const phase2FakeFmtSource = `package main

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
	default:
		os.Exit(1)
	}
}
`
