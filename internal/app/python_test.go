package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/pythonenv"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/termsvc"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func createTestPythonVenv(t *testing.T, root, relDir, version string) string {
	t.Helper()
	venvDir := filepath.Join(root, relDir)
	binDir := filepath.Join(venvDir, "bin")
	exeName := "python"
	if runtime.GOOS == "windows" {
		binDir = filepath.Join(venvDir, "Scripts")
		exeName = "python.exe"
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "home = /usr/bin\ninclude-system-site-packages = false\n"
	if version != "" {
		cfg += "version = " + version + "\n"
	}
	if err := os.WriteFile(filepath.Join(venvDir, "pyvenv.cfg"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(binDir, exeName)
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func createTestStandalonePython(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		name += ".exe"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, name)
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestPythonEnvWorkspacePersistenceAcrossSwitch(t *testing.T) {
	stateDir := t.TempDir()
	projA := appTestFolder(t)
	projB := appTestFolder(t)
	exeA := createTestPythonVenv(t, projA, ".venvA", "3.11.7")
	exeB := createTestPythonVenv(t, projB, ".venvB", "3.12.2")
	saveTestLocalTrust(t, stateDir, projA)
	saveTestLocalTrust(t, stateDir, projB)

	w, drain := newSyncWorkbench(t, Options{
		StateDir: stateDir,
		HomeDir:  t.TempDir(),
		Environ:  func() []string { return []string{"PATH="} },
		LoginEnv: func(context.Context) ([]string, error) { return []string{"PATH="}, nil },
	})

	openSyncLocalFolder(t, w, drain, projA)
	w.setWorkspacePythonEnv(".venvA", true)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.python.hasResolved && w.python.resolved.Path == exeA && w.python.resolved.Source == pythonenv.SourceConfigured
	}, "projA python env resolved")

	if got := w.sessionState().PythonEnv; got != ".venvA" {
		t.Fatalf("sessionState().PythonEnv = %q, want .venvA", got)
	}
	// Persist immediately so reopening projA loads from session storage on disk.
	if err := session.Save(stateDir, w.sessionState()); err != nil {
		t.Fatalf("session.Save(projA): %v", err)
	}

	openSyncLocalFolder(t, w, drain, projB)
	if w.python.configured != "" {
		t.Fatalf("projB leaked configured PythonEnv = %q, want empty", w.python.configured)
	}
	w.setWorkspacePythonEnv(".venvB", true)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.python.hasResolved && w.python.resolved.Path == exeB
	}, "projB python env resolved")
	if err := session.Save(stateDir, w.sessionState()); err != nil {
		t.Fatalf("session.Save(projB): %v", err)
	}

	// Switch back to projA and verify persisted workspace Python env is restored.
	openSyncLocalFolder(t, w, drain, projA)
	if w.python.configured != ".venvA" {
		t.Fatalf("restored projA python.configured = %q, want .venvA", w.python.configured)
	}
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.python.hasResolved && w.python.resolved.Path == exeA && w.python.resolved.Version == "3.11.7"
	}, "projA restored python env resolved")

	// Closing the folder clears workspace-scoped Python state.
	w.finishCloseFolder()
	if w.python.configured != "" || w.python.hasResolved || w.python.resolveErr != nil {
		t.Fatalf("after closeFolder: configured=%q hasResolved=%v err=%v", w.python.configured, w.python.hasResolved, w.python.resolveErr)
	}
}

func TestPythonRunUsesConfiguredWorkspaceEnv(t *testing.T) {
	stateDir := t.TempDir()
	proj := appTestFolder(t)
	_ = createTestPythonVenv(t, proj, ".venv", "3.10.0")
	customExe := createTestPythonVenv(t, proj, "custom-env", "3.12.4")
	subDir := filepath.Join(proj, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(subDir, "hello world.py")
	if err := os.WriteFile(scriptPath, []byte("print('hi')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	saveTestLocalTrust(t, stateDir, proj)

	w, drain := newSyncWorkbench(t, Options{
		StateDir: stateDir,
		HomeDir:  t.TempDir(),
		Environ:  func() []string { return []string{"PATH="} },
		LoginEnv: func(context.Context) ([]string, error) { return []string{"PATH="}, nil },
	})

	var started []*termSession
	w.term.startFn = func(s *termSession, _ func() error) {
		started = append(started, s)
	}

	openSyncLocalFolder(t, w, drain, proj)
	w.setWorkspacePythonEnv("custom-env", false)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.python.hasResolved && w.python.resolved.Path == customExe
	}, "custom-env resolved")

	tab := makeEditorTab(1, scriptPath, "print('hi')\n")
	tab.scope = w.ws
	w.tabs = []*docTab{tab}
	w.active = tab.id

	w.runPythonTab(tab)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return len(started) == 1
	}, "python terminal started")

	s := started[0]
	if s.dir != proj {
		t.Fatalf("terminal cwd = %q, want workspace root %q", s.dir, proj)
	}
	if s.pythonEnv != customExe {
		t.Fatalf("terminal pythonEnv = %q, want %q", s.pythonEnv, customExe)
	}
	if s.pythonRunEnv == nil || s.pythonRunEnv.Root != filepath.Join(proj, "custom-env") {
		t.Fatalf("terminal pythonRunEnv = %+v, want root %q", s.pythonRunEnv, filepath.Join(proj, "custom-env"))
	}
	if s.sendForShell == nil {
		t.Fatal("expected sendForShell callback on python terminal session")
	}

	// Check POSIX command formatting (cross-platform: Windows paths containing '\' are quoted).
	posixBytes, err := s.sendForShell("zsh", "/bin/zsh")
	if err != nil {
		t.Fatalf("sendForShell(zsh): %v", err)
	}
	wantPosixCmd, err := pythonenv.FormatRunCommand(pythonenv.ShellPOSIX, customExe, scriptPath)
	if err != nil {
		t.Fatalf("FormatRunCommand(POSIX): %v", err)
	}
	if wantPosix := wantPosixCmd + "\r"; string(posixBytes) != wantPosix {
		t.Fatalf("zsh command = %q, want %q", string(posixBytes), wantPosix)
	}

	// Check Fish command formatting.
	fishBytes, err := s.sendForShell("fish", "/usr/bin/fish")
	if err != nil {
		t.Fatalf("sendForShell(fish): %v", err)
	}
	wantFishCmd, err := pythonenv.FormatRunCommand(pythonenv.ShellFish, customExe, scriptPath)
	if err != nil {
		t.Fatalf("FormatRunCommand(Fish): %v", err)
	}
	if wantFish := wantFishCmd + "\r"; string(fishBytes) != wantFish {
		t.Fatalf("fish command = %q, want %q", string(fishBytes), wantFish)
	}

	// Check PowerShell & Cmd command formatting.
	pwshBytes, err := s.sendForShell("pwsh", `C:\Program Files\PowerShell\7\pwsh.exe`)
	if err != nil {
		t.Fatalf("sendForShell(pwsh): %v", err)
	}
	wantPwshCmd, err := pythonenv.FormatRunCommand(pythonenv.ShellPowerShell, customExe, scriptPath)
	if err != nil {
		t.Fatalf("FormatRunCommand(PowerShell): %v", err)
	}
	if wantPwsh := wantPwshCmd + "\r"; string(pwshBytes) != wantPwsh {
		t.Fatalf("pwsh command = %q, want %q", string(pwshBytes), wantPwsh)
	}

	cmdBytes, err := s.sendForShell("cmd", `C:\Windows\System32\cmd.exe`)
	if err != nil {
		t.Fatalf("sendForShell(cmd): %v", err)
	}
	wantCmdStr, err := pythonenv.FormatRunCommand(pythonenv.ShellCmd, customExe, scriptPath)
	if err != nil {
		t.Fatalf("FormatRunCommand(Cmd): %v", err)
	}
	if wantCmd := wantCmdStr + "\r"; string(cmdBytes) != wantCmd {
		t.Fatalf("cmd command = %q, want %q", string(cmdBytes), wantCmd)
	}

	// Check activation environment applied by terminalEnvironment.prepare.
	termEnv := terminalEnvironment{
		dir:       s.dir,
		version:   "test",
		goos:      runtime.GOOS,
		inherited: []string{"PATH=/usr/bin"},
		pythonEnv: s.pythonRunEnv,
	}
	launch, err := termEnv.prepare(t.Context(), termsvc.Shell{ID: "bash", Path: "/bin/bash"}, []string{"PATH=/usr/bin"})
	if err != nil {
		t.Fatalf("termEnv.prepare: %v", err)
	}
	wantVenv := "VIRTUAL_ENV=" + filepath.Join(proj, "custom-env")
	if !slices.Contains(launch.env, wantVenv) {
		t.Fatalf("launch.env missing %q: %v", wantVenv, launch.env)
	}
	binDir := filepath.Dir(customExe)
	foundPath := false
	for _, kv := range launch.env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "PATH") {
			if strings.HasPrefix(v, binDir+string(os.PathListSeparator)) {
				foundPath = true
			}
		}
	}
	if !foundPath {
		t.Fatalf("launch.env PATH does not prepend %q: %v", binDir, launch.env)
	}
}

func TestPythonRunSavesModifiedFileAndGuardsConflict(t *testing.T) {
	stateDir := t.TempDir()
	proj := appTestFolder(t)
	venvExe := createTestPythonVenv(t, proj, ".venv", "3.12.0")
	scriptPath := filepath.Join(proj, "main.py")
	if err := os.WriteFile(scriptPath, []byte("print('old')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	saveTestLocalTrust(t, stateDir, proj)

	w, drain := newSyncWorkbench(t, Options{
		StateDir: stateDir,
		HomeDir:  t.TempDir(),
		Environ:  func() []string { return []string{"PATH="} },
		LoginEnv: func(context.Context) ([]string, error) { return []string{"PATH="}, nil },
	})

	var started []*termSession
	w.term.startFn = func(s *termSession, _ func() error) {
		started = append(started, s)
	}

	openSyncLocalFolder(t, w, drain, proj)
	w.setWorkspacePythonEnv(".venv", false)

	w.openFile(scriptPath, true)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.activeTab() != nil && w.activeTab().path == scriptPath && w.activeTab().st != nil
	}, "open main.py")

	tab := w.activeTab()
	tab.st.Buffer.Edit(editor.Edit{Start: 0, End: tab.st.Buffer.Len(), Text: "print('new')\n"})
	if !tab.dirty() {
		t.Fatal("expected modified tab to be dirty")
	}

	w.runPythonTab(tab)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return len(started) == 1 && !tab.dirty()
	}, "save and run dirty python tab")

	diskBytes, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(diskBytes) != "print('new')\n" {
		t.Fatalf("disk content = %q, want saved new content", string(diskBytes))
	}
	if started[0].pythonEnv != venvExe {
		t.Fatalf("started pythonEnv = %q, want %q", started[0].pythonEnv, venvExe)
	}

	// Disk conflict blocks execution and surfaces toast without starting a terminal.
	tab.conflict = true
	tab.deleted = false
	w.runPythonTab(tab)
	drain()
	if len(started) != 1 {
		t.Fatalf("started count = %d, want still 1 when tab has disk conflict", len(started))
	}
	if len(w.toasts) == 0 || w.toasts[len(w.toasts)-1].Title != locales.PythonRunSaveConflict() {
		t.Fatalf("expected save conflict toast, got %+v", w.toasts)
	}
}

func TestPythonRunMissingConfiguredEnvReportsErrorWithoutFallback(t *testing.T) {
	stateDir := t.TempDir()
	proj := appTestFolder(t)
	_ = createTestPythonVenv(t, proj, ".venv", "3.12.0")
	sysBin := filepath.Join(t.TempDir(), "sysbin")
	_ = createTestStandalonePython(t, sysBin, "python3")
	scriptPath := filepath.Join(proj, "app.py")
	if err := os.WriteFile(scriptPath, []byte("print(1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	saveTestLocalTrust(t, stateDir, proj)

	w, drain := newSyncWorkbench(t, Options{
		StateDir: stateDir,
		HomeDir:  t.TempDir(),
		Environ:  func() []string { return []string{"PATH=" + sysBin} },
		LoginEnv: func(context.Context) ([]string, error) { return []string{"PATH=" + sysBin}, nil },
	})

	var started []*termSession
	w.term.startFn = func(s *termSession, _ func() error) {
		started = append(started, s)
	}

	openSyncLocalFolder(t, w, drain, proj)
	w.setWorkspacePythonEnv("./missing-venv/bin/python", false)

	tab := makeEditorTab(1, scriptPath, "print(1)\n")
	tab.scope = w.ws
	w.tabs = []*docTab{tab}
	w.active = tab.id

	w.runPythonTab(tab)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return len(w.toasts) > 0 && w.python.resolveErr != nil
	}, "missing configured env error")

	if len(started) != 0 {
		t.Fatalf("expected NO terminal started for missing configured env, got %d", len(started))
	}
	lastToast := w.toasts[len(w.toasts)-1]
	if lastToast.Action != locales.PythonEnvConfigure() {
		t.Fatalf("toast Action = %q, want %q", lastToast.Action, locales.PythonEnvConfigure())
	}
	lines := w.output.lines(outputApp)
	hasErrLine := false
	for _, line := range lines {
		if line.err && strings.Contains(line.text, "missing-venv") {
			hasErrLine = true
			break
		}
	}
	if !hasErrLine {
		t.Fatalf("expected outputApp error log mentioning missing-venv, got %+v", lines)
	}
}

func TestPythonRunUnconfiguredAutoDetectRespectsTrust(t *testing.T) {
	stateDir := t.TempDir()
	proj := appTestFolder(t)
	venvExe := createTestPythonVenv(t, proj, ".venv", "3.12.1")
	sysBin := filepath.Join(t.TempDir(), "sysbin")
	sysExe := createTestStandalonePython(t, sysBin, "python3")
	scriptPath := filepath.Join(proj, "script.py")
	if err := os.WriteFile(scriptPath, []byte("print(42)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, drain := newSyncWorkbench(t, Options{
		StateDir: stateDir,
		HomeDir:  t.TempDir(),
		Environ:  func() []string { return []string{"PATH=" + sysBin} },
		LoginEnv: func(context.Context) ([]string, error) { return []string{"PATH=" + sysBin}, nil },
	})

	var started []*termSession
	w.term.startFn = func(s *termSession, _ func() error) {
		started = append(started, s)
	}

	// Open WITHOUT saving workspace trust -> untrusted workspace must NOT auto-run workspace .venv.
	openSyncLocalFolder(t, w, drain, proj)
	if w.trust.ctx != nil {
		t.Fatal("expected workspace to be untrusted initially")
	}

	tab := makeEditorTab(1, scriptPath, "print(42)\n")
	tab.scope = w.ws
	w.tabs = []*docTab{tab}
	w.active = tab.id

	w.runPythonTab(tab)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return len(started) == 1
	}, "untrusted run without workspace venv")
	if started[0].pythonEnv == "" || started[0].pythonEnv == venvExe {
		t.Fatalf("untrusted workspace ran %q, must not auto-run workspace .venv %q", started[0].pythonEnv, venvExe)
	}
	if started[0].pythonRunEnv != nil && started[0].pythonRunEnv.Source == pythonenv.SourceWorkspace {
		t.Fatalf("untrusted workspace used workspace-sourced env %+v", started[0].pythonRunEnv)
	}
	_ = sysExe

	// Now trust the workspace and re-run -> auto-detect uses workspace .venv.
	saveTestLocalTrust(t, stateDir, proj)
	openSyncLocalFolder(t, w, drain, proj)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.trust.ctx != nil && w.python.hasResolved && w.python.resolved.Path == venvExe
	}, "trusted workspace resolved .venv")

	tab.scope = w.ws
	w.runPythonTab(tab)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return len(started) == 2
	}, "trusted run with workspace .venv")
	if started[1].pythonEnv != venvExe {
		t.Fatalf("trusted workspace ran %q, want workspace .venv %q", started[1].pythonEnv, venvExe)
	}
}

func TestPythonEnvUpdatesLSPWorkspaceConfiguration(t *testing.T) {
	root := t.TempDir()
	vscodeExe := createTestPythonVenv(t, root, "vscode-venv", "3.11.0")
	customExe := createTestPythonVenv(t, root, "custom-venv", "3.12.3")
	writeWorkspaceSettings(t, root, `{"python.defaultInterpreterPath":"${workspaceFolder}/vscode-venv/bin/python"}`)
	if runtime.GOOS == "windows" {
		writeWorkspaceSettings(t, root, `{"python.defaultInterpreterPath":"${workspaceFolder}/vscode-venv/Scripts/python.exe"}`)
	}

	// Explicit workspace Python env (directory path!) overrides .vscode/settings.json.
	raw, err := readLSPWorkspaceConfigurationWithPython(t.Context(), nil, root, runtime.GOOS, "custom-venv", t.TempDir(), nil)
	if err != nil {
		t.Fatalf("readLSPWorkspaceConfigurationWithPython(custom): %v", err)
	}
	var got map[string]map[string]string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if py := got["python"]; py["pythonPath"] != customExe || py["defaultInterpreterPath"] != customExe {
		t.Fatalf("custom python LSP config = %s, want %q", raw, customExe)
	}

	// Clearing workspace Python env falls back to .vscode/settings.json.
	rawFallback, err := readLSPWorkspaceConfigurationWithPython(t.Context(), nil, root, runtime.GOOS, "", t.TempDir(), nil)
	if err != nil {
		t.Fatalf("readLSPWorkspaceConfigurationWithPython(empty): %v", err)
	}
	var gotFallback map[string]map[string]string
	if err := json.Unmarshal(rawFallback, &gotFallback); err != nil {
		t.Fatalf("unmarshal fallback: %v", err)
	}
	if py := gotFallback["python"]; py["pythonPath"] != vscodeExe || py["defaultInterpreterPath"] != vscodeExe {
		t.Fatalf("fallback python LSP config = %s, want %q", rawFallback, vscodeExe)
	}

	// Missing explicit workspace Python env returns nil, nil (no fallback to .vscode, no bogus .vscode parse error).
	rawMissing, err := readLSPWorkspaceConfigurationWithPython(t.Context(), nil, root, runtime.GOOS, "./no-such-env", t.TempDir(), nil)
	if err != nil || rawMissing != nil {
		t.Fatalf("missing configured python LSP config = (%s, %v), want (nil, nil)", rawMissing, err)
	}
}

func TestPythonActionsMenusOmnibarAndSettingsSearch(t *testing.T) {
	w := New(Options{HomeDir: t.TempDir()})
	for _, action := range []string{actionPythonRunFile, actionPythonSelectEnv} {
		if !slices.Contains(keymap.Actions(), action) {
			t.Fatalf("keymap.Actions() missing %q", action)
		}
		if actionNames[action] == nil || actionName(action) == action {
			t.Fatalf("actionNames missing localized label for %q", action)
		}
		if w.cmds[action] == nil {
			t.Fatalf("commands() missing handler for %q", action)
		}
	}

	goTab := makeEditorTab(1, "/tmp/main.go", "package main\n")
	pyTab := makeEditorTab(2, "/tmp/app.py", "print('ok')\n")
	w.tabs = []*docTab{goTab, pyTab}
	w.active = goTab.id

	findCmd := func(action string) (omniCommand, bool) {
		for _, c := range w.omniCommands() {
			if c.action == action {
				return c, true
			}
		}
		return omniCommand{}, false
	}

	runCmd, ok := findCmd(actionPythonRunFile)
	if !ok || !runCmd.disabled {
		t.Fatalf("python.runFile on .go tab = (%+v, %v), want present & disabled", runCmd, ok)
	}
	selectCmd, ok := findCmd(actionPythonSelectEnv)
	if !ok || !selectCmd.disabled {
		t.Fatalf("python.selectEnv without workspace = (%+v, %v), want present & disabled", selectCmd, ok)
	}

	// Switch to .py tab: run command enabled, context menus contain Run Python File.
	w.active = pyTab.id
	runCmd, ok = findCmd(actionPythonRunFile)
	if !ok || runCmd.disabled {
		t.Fatalf("python.runFile on .py tab = (%+v, %v), want present & enabled", runCmd, ok)
	}
	hasMenuLabel := func(entries []menuEntry, label string) bool {
		for _, e := range entries {
			if e.Label == label {
				return true
			}
		}
		return false
	}
	if !hasMenuLabel(w.editorContextMenuEntries(pyTab), locales.ActionPythonRunFile()) {
		t.Fatal("editorContextMenuEntries missing Run Python File for .py tab")
	}
	if hasMenuLabel(w.editorContextMenuEntries(goTab), locales.ActionPythonRunFile()) {
		t.Fatal("editorContextMenuEntries should not include Run Python File for .go tab")
	}
	if !hasMenuLabel(w.tabContextMenuEntries(pyTab.id), locales.ActionPythonRunFile()) {
		t.Fatal("tabContextMenuEntries missing Run Python File for .py tab")
	}
	if hasMenuLabel(w.tabContextMenuEntries(goTab.id), locales.ActionPythonRunFile()) {
		t.Fatal("tabContextMenuEntries should not include Run Python File for .go tab")
	}

	// Settings search matches Python section in catLSP and nowhere else.
	matchAll := func(needle string) func(...string) bool {
		return func(texts ...string) bool {
			for _, s := range texts {
				if strings.Contains(strings.ToLower(s), needle) {
					return true
				}
			}
			return false
		}
	}
	if !w.pythonSettingsMatches(catLSP, matchAll("python")) || !w.pythonSettingsMatches(catLSP, matchAll("conda")) {
		t.Fatal("pythonSettingsMatches(catLSP) should match python and conda")
	}
	if w.pythonSettingsMatches(catEditor, matchAll("python")) {
		t.Fatal("pythonSettingsMatches(catEditor) must be false")
	}

	// WSL path translation on Windows (including path with spaces).
	cmd, err := formatPythonTerminalCommand("wsl:Ubuntu", "wsl.exe", "windows", false, `\\wsl.localhost\Ubuntu\home\dev\.venv\bin\python`, `\\wsl.localhost\Ubuntu\home\dev\my app\app.py`)
	if err != nil {
		t.Fatalf("formatPythonTerminalCommand(wsl): %v", err)
	}
	wantWSL := "/home/dev/.venv/bin/python '/home/dev/my app/app.py'\r"
	if cmd != wantWSL {
		t.Fatalf("WSL command = %q, want %q", cmd, wantWSL)
	}

	// PowerShell command quoting on Windows.
	psCmd, err := formatPythonTerminalCommand("pwsh", `C:\Program Files\PowerShell\7\pwsh.exe`, "windows", false, `C:\Users\dev\.venv\Scripts\python.exe`, `C:\Users\dev\my app\run.py`)
	if err != nil {
		t.Fatalf("formatPythonTerminalCommand(pwsh): %v", err)
	}
	wantPS := `& 'C:\Users\dev\.venv\Scripts\python.exe' 'C:\Users\dev\my app\run.py'` + "\r"
	if psCmd != wantPS {
		t.Fatalf("PowerShell command = %q, want %q", psCmd, wantPS)
	}
}

func TestPythonRunErrorsAndMessages(t *testing.T) {
	// Verify all sentinel resolve errors produce clear localized messages.
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"notFound", &pythonenv.ResolveError{Path: "/missing/python", Err: pythonenv.ErrNotFound}, locales.PythonEnvErrNotFound("/missing/python")},
		{"noInterpInDir", &pythonenv.ResolveError{Path: "/empty/dir", Err: pythonenv.ErrNoInterpreterInDir}, locales.PythonEnvErrNoInterpreterInDir("/empty/dir")},
		{"notExecutable", &pythonenv.ResolveError{Path: "/tmp/readme.txt", Err: pythonenv.ErrNotExecutable}, locales.PythonEnvErrNotExecutable("/tmp/readme.txt")},
		{"noInterpreter", pythonenv.ErrNoInterpreter, locales.PythonEnvErrNoInterpreter()},
		{"invalidPath", &pythonenv.ResolveError{Path: "bad\npath", Err: pythonenv.ErrInvalidPath}, locales.PythonEnvErrInvalidPath()},
	} {
		if got := formatPythonResolveError(tc.err); got != tc.want {
			t.Errorf("%s: formatPythonResolveError = %q, want %q", tc.name, got, tc.want)
		}
	}

	// Configuring a directory that contains no Python executable must fail explicitly on Run.
	stateDir := t.TempDir()
	proj := appTestFolder(t)
	emptyDir := filepath.Join(proj, "not-a-venv")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(proj, "lonely.py")
	if err := os.WriteFile(scriptPath, []byte("print('hi')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	saveTestLocalTrust(t, stateDir, proj)

	w, drain := newSyncWorkbench(t, Options{
		StateDir: stateDir,
		HomeDir:  t.TempDir(),
		Environ:  func() []string { return []string{"PATH="} },
		LoginEnv: func(context.Context) ([]string, error) { return []string{"PATH="}, nil },
	})
	var started []*termSession
	w.term.startFn = func(s *termSession, _ func() error) {
		started = append(started, s)
	}

	openSyncLocalFolder(t, w, drain, proj)
	w.setWorkspacePythonEnv("not-a-venv", false)
	tab := makeEditorTab(1, scriptPath, "print('hi')\n")
	tab.scope = w.ws
	w.tabs = []*docTab{tab}
	w.active = tab.id
	w.nextID = 2

	w.runPythonTab(tab)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return len(w.toasts) > 0 && w.python.resolveErr != nil
	}, "dir without interpreter error")

	if len(started) != 0 {
		t.Fatalf("expected no terminal started when configured dir has no interpreter, got %d", len(started))
	}
	if got, want := w.toasts[len(w.toasts)-1].Title, locales.PythonEnvErrNoInterpreterInDir(emptyDir); got != want {
		t.Fatalf("toast Title = %q, want %q", got, want)
	}
}

func TestPythonEnvPickerSettingsAndRunButtonUI(t *testing.T) {
	stateDir := t.TempDir()
	proj := appTestFolder(t)
	venvExe := createTestPythonVenv(t, proj, ".venv", "3.12.5")
	pyPath := filepath.Join(proj, "app.py")
	goPath := filepath.Join(proj, "main.go")
	if err := os.WriteFile(pyPath, []byte("print('hello')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goPath, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	saveTestLocalTrust(t, stateDir, proj)

	w, drain := newSyncWorkbench(t, Options{
		StateDir: stateDir,
		HomeDir:  t.TempDir(),
		Environ:  func() []string { return []string{"PATH="} },
		LoginEnv: func(context.Context) ([]string, error) { return []string{"PATH="}, nil },
	})
	var started []*termSession
	w.term.startFn = func(s *termSession, _ func() error) {
		started = append(started, s)
	}

	openSyncLocalFolder(t, w, drain, proj)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.python.hasResolved && w.python.resolved.Path == venvExe
	}, "workspace .venv auto-resolved")

	// Picker & menu entries expose discovered env and apply selection.
	w.discoverPythonEnvs(true)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.python.discoveredLoaded && len(w.python.discovered) > 0
	}, "python envs discovered")

	pickerItems := w.pythonEnvPickerItems("")
	var pickVenv *omniItem
	for i := range pickerItems {
		if pickerItems[i].tooltip == venvExe {
			pickVenv = &pickerItems[i]
			break
		}
	}
	if pickVenv == nil {
		t.Fatalf("pythonEnvPickerItems missing %q: %+v", venvExe, pickerItems)
	}
	pickVenv.run(false)
	if w.python.configured != venvExe {
		t.Fatalf("after picker run: configured = %q, want %q", w.python.configured, venvExe)
	}

	// Settings input rejects missing path without overwriting configured env.
	w.python.settingsInput = "./bad-missing-env"
	w.applySettingsPythonEnvInput()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return !w.python.settingsApplying && w.python.settingsErr != ""
	}, "settings input error")
	if w.python.configured != venvExe {
		t.Fatalf("invalid settings input overwrote configured env: got %q, want %q", w.python.configured, venvExe)
	}

	// Render full Workbench in light and dark themes:
	// Run button appears for .py tab, clicking it triggers execution, and it disappears on .go tab.
	pyTab := makeEditorTab(1, pyPath, "print('hello')\n")
	pyTab.scope = w.ws
	goTab := makeEditorTab(2, goPath, "package main\n")
	goTab.scope = w.ws
	w.tabs = []*docTab{pyTab, goTab}
	w.nextID = 3
	w.active = pyTab.id

	tt := ui.NewTester(w.View, 1280, 720)
	for _, mode := range []theme.Mode{theme.ModeLight, theme.ModeDark} {
		w.mode = mode
		tt.Frame()
		if _, ok := tt.AccessByRole(ui.RoleButton, locales.ActionPythonRunFile()); !ok {
			t.Fatalf("mode %v: expected Run Python File button on .py tab", mode)
		}
	}

	if err := tt.Click(locales.ActionPythonRunFile()); err != nil {
		t.Fatalf("Click Run Python File: %v", err)
	}
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return len(started) == 1
	}, "run button clicked")
	if started[0].pythonEnv != venvExe {
		t.Fatalf("run button started pythonEnv = %q, want %q", started[0].pythonEnv, venvExe)
	}

	// Switch to .go tab: Run Python File button must not be shown.
	w.active = goTab.id
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, locales.ActionPythonRunFile()); ok {
		t.Fatal("Run Python File button should not be shown on .go tab")
	}

	// Open Settings -> Language Services (Python Environment section) in both themes.
	w.openPythonEnvSettings()
	for _, mode := range []theme.Mode{theme.ModeLight, theme.ModeDark} {
		w.mode = mode
		tt.Frame()
		if _, ok := tt.Find(locales.PythonEnvTitle()); !ok {
			t.Fatalf("mode %v: Settings missing %q section", mode, locales.PythonEnvTitle())
		}
	}
}

func TestPythonSettingsApplyStaleGenerationAndSyncValidation(t *testing.T) {
	stateDir := t.TempDir()
	proj := appTestFolder(t)
	_ = createTestPythonVenv(t, proj, ".venvA", "3.11.0")
	exeB := createTestPythonVenv(t, proj, ".venvB", "3.12.0")
	saveTestLocalTrust(t, stateDir, proj)

	// Gate the first applySettingsPythonEnvInput validation in flight while the
	// user switches the workspace Python env to .venvB via setWorkspacePythonEnv.
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	canceled := make(chan struct{}, 1)
	var gateOn atomic.Bool
	w, drain := newSyncWorkbench(t, Options{
		StateDir: stateDir,
		HomeDir:  t.TempDir(),
		Environ:  func() []string { return []string{"PATH="} },
		LoginEnv: func(ctx context.Context) ([]string, error) {
			if gateOn.Load() {
				select {
				case started <- struct{}{}:
				default:
				}
				select {
				case <-ctx.Done():
					select {
					case canceled <- struct{}{}:
					default:
					}
				case <-release:
				}
			}
			return []string{"PATH="}, nil
		},
	})

	ws, err := workspace.Open(proj, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	w.ws = ws
	w.wsCtx = t.Context()
	// Ensure gitEnv is empty so applySettingsPythonEnvInput invokes LoginEnv
	// without interference from unrelated workspace startup jobs.
	w.gitEnv.env = nil
	gateOn.Store(true)
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()

	w.python.settingsInput = ".venvA"
	w.applySettingsPythonEnvInput()
	if !w.python.settingsApplying {
		t.Fatal("expected settingsApplying=true while async validation is in flight")
	}

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for applySettingsPythonEnvInput goroutine to start")
	}

	// User picks .venvB before .venvA validation finishes: must cancel stale apply
	// and never let .venvA overwrite .venvB.
	gateOn.Store(false)
	w.setWorkspacePythonEnv(".venvB", false)
	if w.python.settingsApplying {
		t.Fatal("setWorkspacePythonEnv must reset settingsApplying")
	}
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("expected stale applySettingsPythonEnvInput context to be canceled")
	}
	released = true
	close(release)

	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.python.hasResolved && w.python.resolved.Path == exeB
	}, ".venvB resolved after stale apply canceled")

	if w.python.configured != ".venvB" {
		t.Fatalf("stale apply overwrote configured env: got %q, want .venvB", w.python.configured)
	}
	if w.python.settingsErr != "" {
		t.Fatalf("stale apply wrote settingsErr = %q, want empty", w.python.settingsErr)
	}

	// Synchronous branch (win == nil && updateFn == nil) must also validate paths
	// and refuse non-existent environments instead of persisting them unvalidated.
	wSync := New(Options{
		StateDir: stateDir,
		HomeDir:  t.TempDir(),
		Environ:  func() []string { return []string{"PATH="} },
		LoginEnv: func(context.Context) ([]string, error) { return []string{"PATH="}, nil },
	})
	wSync.ws = w.ws
	wSync.wsCtx = w.wsCtx
	wSync.python.configured = ".venvB"
	wSync.python.settingsInput = "./definitely-missing-env"
	wSync.applySettingsPythonEnvInput()
	if wSync.python.configured != ".venvB" {
		t.Fatalf("sync invalid apply overwrote configured = %q, want .venvB", wSync.python.configured)
	}
	if wSync.python.settingsErr == "" {
		t.Fatal("sync invalid apply should populate settingsErr")
	}
}
