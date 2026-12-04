package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func TestRemoteSSHPathFormatting(t *testing.T) {
	p := "ssh://alice@DevBox:2222/home/alice/project"
	if got := projectBaseName(p); got != "project" {
		t.Fatalf("projectBaseName(%q) = %q, want project", p, got)
	}
	if got := projectBaseName("ssh://devbox/"); got != "devbox" {
		t.Fatalf("projectBaseName(root) = %q, want devbox", got)
	}
	wantDisplay := locales.RemoteSSHPathBadge("alice@devbox:2222", "/home/alice/project")
	if got := formatDisplayPath(p, "/Users/local"); got != wantDisplay {
		t.Fatalf("formatDisplayPath(%q) = %q, want %q", p, got, wantDisplay)
	}
	wantParent := locales.RemoteSSHPathBadge("alice@devbox:2222", "/home/alice")
	if got := formatParentPath(p, "/Users/local"); got != wantParent {
		t.Fatalf("formatParentPath(%q) = %q, want %q", p, got, wantParent)
	}
}

func TestRemoteSSHWindowTitleAndHelpers(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	if w.isRemote() {
		t.Fatal("new local workbench reported isRemote() == true")
	}
	if w.pathStyle() != fsutil.LocalStyle() {
		t.Fatalf("local pathStyle() = %v, want LocalStyle", w.pathStyle())
	}
	if w.workspaceID() != "" {
		t.Fatalf("empty workspaceID() = %q, want empty", w.workspaceID())
	}
	if got := w.windowTitle(); got != locales.AppName() {
		t.Fatalf("local windowTitle() = %q, want %q", got, locales.AppName())
	}

	w.remote.authority = "devbox"
	if !w.isRemote() {
		t.Fatal("expected isRemote() == true when remote.authority is set")
	}
	if w.remoteAuthority() != "devbox" {
		t.Fatalf("remoteAuthority() = %q, want devbox", w.remoteAuthority())
	}
	if !w.pathStyle().IsPOSIX() {
		t.Fatal("expected POSIX pathStyle() for remote window")
	}
	wantApp := locales.AppName() + " [" + locales.RemoteSSHStatusConnected("devbox") + "]"
	if got := w.windowTitle(); got != wantApp {
		t.Fatalf("remote windowTitle() = %q, want %q", got, wantApp)
	}

	tab := &docTab{id: 1, path: "/home/alice/proj/main.go", group: 0}
	w.tabs = []*docTab{tab}
	w.active = tab.id
	w.groupActive[0] = tab.id
	wantFile := "main.go [" + locales.RemoteSSHStatusConnected("devbox") + "]"
	if got := w.windowTitle(); got != wantFile {
		t.Fatalf("remote file windowTitle() = %q, want %q", got, wantFile)
	}

	w.remoteSSHClose()
	if w.isRemote() || w.remoteAuthority() != "" {
		t.Fatalf("remoteSSHClose did not clear remote state: authority=%q", w.remoteAuthority())
	}
}

func TestRemoteSSHActionsOutputAndMenus(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	w.cmds = w.commands()
	actions := []string{
		actionRemoteSSHConnect,
		actionRemoteSSHOpenFolder,
		actionRemoteSSHClose,
		actionRemoteSSHReconnect,
		actionRemoteSSHNewTerminal,
		actionRemoteSSHEditConfig,
		actionRemoteSSHPortForward,
	}
	for _, act := range actions {
		if !w.supportsAction(act) {
			t.Errorf("supportsAction(%q) = false, want true", act)
		}
		if w.cmds[act] == nil {
			t.Errorf("commands()[%q] is nil", act)
		}
		if name := actionName(act); name == act || name == "" {
			t.Errorf("actionName(%q) = %q, want localized label", act, name)
		}
	}

	if got := outputChannelName(outputRemote); got != locales.RemoteSSHOutputChannel() {
		t.Fatalf("outputChannelName(outputRemote) = %q, want %q", got, locales.RemoteSSHOutputChannel())
	}
	w.logf(outputRemote, false, "ssh connected")
	if lines := w.output.lines(outputRemote); len(lines) != 1 || lines[0].text != "ssh connected" {
		t.Fatalf("outputRemote lines = %+v, want single logged line", lines)
	}

	if e, ok := findMenuEntry(w.appFileMenuEntries(false), actionName(actionRemoteSSHConnect)); !ok || e.Do == nil {
		t.Fatalf("appFileMenuEntries missing %q", actionName(actionRemoteSSHConnect))
	}
	foundNative := false
	for _, item := range w.nativeFileMenuItems() {
		if item != nil && item.Label == actionName(actionRemoteSSHConnect) {
			foundNative = true
			break
		}
	}
	if !foundNative {
		t.Fatalf("nativeFileMenuItems missing %q", actionName(actionRemoteSSHConnect))
	}

	recent := dockRecentPaths([]session.RecentEntry{
		{Path: "ssh://devbox/home/alice/repo"},
		{Path: "/Users/alice/local-a"},
		{Path: "ssh://prod/srv/app"},
		{Path: "/Users/alice/local-b"},
	})
	wantRecent := []string{"/Users/alice/local-a", "/Users/alice/local-b"}
	if !slices.Equal(recent, wantRecent) {
		t.Fatalf("dockRecentPaths() = %v, want %v (SSH URIs skipped)", recent, wantRecent)
	}
}

func TestRemoteSSHEditConfigPathAndOpen(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(sshDir, "config")
	if err := os.WriteFile(cfgPath, []byte("Host devbox\n  HostName 10.0.0.2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := New(Options{HomeDir: home, SkipOnboarding: true})
	t.Cleanup(w.shutdown)

	if got := w.remoteSSHConfigPath(); got != cfgPath {
		t.Fatalf("default remoteSSHConfigPath() = %q, want %q", got, cfgPath)
	}
	w.set.RemoteSSHConfigFile = "~/custom_ssh_config"
	if got := w.remoteSSHConfigPath(); got != filepath.Join(home, "custom_ssh_config") {
		t.Fatalf("tilde remoteSSHConfigPath() = %q, want %q", got, filepath.Join(home, "custom_ssh_config"))
	}
	w.set.RemoteSSHConfigFile = ""
}

func TestRemoteSSHSettingsCategoryAndRendering(t *testing.T) {
	remoteKeys := []string{
		"remote.ssh.path",
		"remote.ssh.configFile",
		"remote.ssh.connectTimeout",
		"remote.ssh.keepAliveInterval",
		"remote.ssh.serverInstallMode",
		"remote.ssh.serverDownloadURL",
		"remote.ssh.daemonIdleTimeout",
	}
	for _, key := range remoteKeys {
		if got := categoryOf(key); got != catRemote {
			t.Errorf("categoryOf(%q) = %v, want catRemote (%v)", key, got, catRemote)
		}
		if _, ok := settingTexts[key]; !ok {
			t.Errorf("settingTexts missing %q", key)
		}
	}
	if got := categoryName(catRemote); got != locales.SettingsCatRemote() {
		t.Fatalf("categoryName(catRemote) = %q, want %q", got, locales.SettingsCatRemote())
	}

	for _, tc := range []struct {
		name string
		mode theme.Mode
	}{{"light", theme.ModeLight}, {"dark", theme.ModeDark}} {
		t.Run(tc.name, func(t *testing.T) {
			w := New(Options{HomeDir: t.TempDir(), SkipOnboarding: true})
			t.Cleanup(w.shutdown)
			w.setMode(tc.mode)
			w.openSettingsPage()

			tt := ui.NewTester(w.View, 1200, 760)
			tt.Frame()

			navInfo, ok := tt.AccessByRole(ui.RoleNavigation, locales.SettingsTitle())
			if !ok {
				t.Fatal("missing settings navigation region")
			}
			var catBtnBounds ui.Rect
			foundCat := false
			for _, a := range tt.AccessAll() {
				if a.Role == ui.RoleButton && a.Name == locales.SettingsCatRemote() &&
					a.Bounds.X >= navInfo.Bounds.X && a.Bounds.X+a.Bounds.W <= navInfo.Bounds.X+navInfo.Bounds.W {
					catBtnBounds = a.Bounds
					foundCat = true
					break
				}
			}
			if !foundCat {
				t.Fatalf("missing settings category button %q", locales.SettingsCatRemote())
			}
			tt.ClickAt(catBtnBounds.X+catBtnBounds.W/2, catBtnBounds.Y+catBtnBounds.H/2)
			tt.Frame()
			if w.page.cat != catRemote {
				t.Fatalf("w.page.cat = %v, want catRemote (%v)", w.page.cat, catRemote)
			}

			// Verify text inputs and segmented install mode pills render.
			if _, ok := tt.AccessByRole(ui.RoleTextField, locales.SettingRemoteSSHPath()); !ok {
				t.Errorf("missing text input for %s", locales.SettingRemoteSSHPath())
			}
			if _, ok := tt.AccessByRole(ui.RoleTextField, locales.SettingRemoteSSHConfigFile()); !ok {
				t.Errorf("missing text input for %s", locales.SettingRemoteSSHConfigFile())
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, actionName(actionRemoteSSHEditConfig)); !ok {
				t.Errorf("missing edit config icon button %q", actionName(actionRemoteSSHEditConfig))
			}

			// Switch serverInstallMode pill to remoteDownload.
			var remoteBtn ui.Rect
			foundPill := false
			for _, a := range tt.AccessAll() {
				if a.Name == locales.SettingRemoteSSHServerInstallRemoteDownload() {
					remoteBtn = a.Bounds
					foundPill = true
					break
				}
			}
			if !foundPill {
				t.Fatalf("missing serverInstallMode pill %q", locales.SettingRemoteSSHServerInstallRemoteDownload())
			}
			tt.ClickAt(remoteBtn.X+remoteBtn.W/2, remoteBtn.Y+remoteBtn.H/2)
			tt.Frame()
			if w.set.RemoteSSHServerInstallMode != settings.RemoteSSHServerInstallRemoteDownload {
				t.Fatalf("RemoteSSHServerInstallMode = %q, want %q",
					w.set.RemoteSSHServerInstallMode, settings.RemoteSSHServerInstallRemoteDownload)
			}
		})
	}
}

func TestRemoteSSHStatusBarRendering(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode theme.Mode
	}{{"light", theme.ModeLight}, {"dark", theme.ModeDark}} {
		t.Run(tc.name, func(t *testing.T) {
			w := New(Options{SkipOnboarding: true})
			t.Cleanup(w.shutdown)
			w.setMode(tc.mode)
			tt := ui.NewTester(w.View, 1100, 720)
			tt.Frame()

			// Local state renders compact IconButton with Remote label.
			localBtn, ok := tt.AccessByRole(ui.RoleButton, locales.RemoteStatusLocalLabel())
			if !ok {
				t.Fatalf("missing local status remote button %q", locales.RemoteStatusLocalLabel())
			}
			// Welcome screen includes Connect via SSH button.
			if _, ok := tt.AccessByRole(ui.RoleButton, locales.WelcomeConnectSSH()); !ok {
				t.Fatalf("missing welcome SSH connect button %q", locales.WelcomeConnectSSH())
			}
			// Clicking local remote button opens popup menu with Connect to SSH Host.
			tt.ClickAt(localBtn.Bounds.X+localBtn.Bounds.W/2, localBtn.Bounds.Y+localBtn.Bounds.H/2)
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleMenuItem, actionName(actionRemoteSSHConnect)); !ok {
				t.Fatalf("local remote popup menu missing %q", actionName(actionRemoteSSHConnect))
			}

			// Close popup and switch to connecting state.
			w.closePopupMenu()
			w.remote.authority = "devbox"
			w.remote.connecting = true
			w.remote.stage = remotessh.StageConnecting
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleButton, locales.RemoteSSHStatusConnecting("devbox")); !ok {
				t.Fatalf("missing connecting SSH badge %q", locales.RemoteSSHStatusConnecting("devbox"))
			}

			// Connected state badge and popup menu.
			w.remote.connecting = false
			tt.Frame()
			connBtn, ok := tt.AccessByRole(ui.RoleButton, locales.RemoteSSHStatusConnected("devbox"))
			if !ok {
				t.Fatalf("missing connected SSH badge %q", locales.RemoteSSHStatusConnected("devbox"))
			}
			tt.ClickAt(connBtn.Bounds.X+connBtn.Bounds.W/2, connBtn.Bounds.Y+connBtn.Bounds.H/2)
			tt.Frame()
			for _, label := range []string{
				actionName(actionRemoteSSHOpenFolder),
				locales.RemoteSSHNewTerminalInHost("devbox"),
				actionName(actionRemoteSSHPortForward),
				actionName(actionRemoteSSHReconnect),
				actionName(actionRemoteSSHClose),
				actionName(actionRemoteSSHEditConfig),
			} {
				if _, ok := tt.AccessByRole(ui.RoleMenuItem, label); !ok {
					t.Errorf("connected SSH popup menu missing %q", label)
				}
			}

			// Disconnected state badge.
			w.closePopupMenu()
			w.remote.disconnected = true
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleButton, locales.RemoteSSHStatusDisconnected("devbox")); !ok {
				t.Fatalf("missing disconnected SSH badge %q", locales.RemoteSSHStatusDisconnected("devbox"))
			}
		})
	}
}

func TestRemoteSSHCanonicalFolderAndCLIRouting(t *testing.T) {
	raw := "ssh://alice@DevBox/home/alice/./repo/../proj/"
	want := "ssh://alice@devbox/home/alice/proj"
	if got := canonicalFolder(raw); got != want {
		t.Fatalf("canonicalFolder(%q) = %q, want %q", raw, got, want)
	}
	if !sameFolder(raw, want) {
		t.Fatalf("sameFolder(%q, %q) = false, want true", raw, want)
	}
	if sameFolder(want, "ssh://alice@devbox/home/alice/Proj") {
		t.Fatal("sameFolder treated different POSIX path cases as equal")
	}
	if got := cliWorkspacePath(want, "ssh://alice@DevBox/home/alice/proj/cmd/main.go"); got != "/home/alice/proj/cmd/main.go" {
		t.Fatalf("cliWorkspacePath() = %q, want /home/alice/proj/cmd/main.go", got)
	}
	if got := cliWorkspacePath(want, "ssh://other@devbox/home/alice/proj/cmd/main.go"); got != "" {
		t.Fatalf("cliWorkspacePath(different authority) = %q, want empty", got)
	}

	// Route ssh:// folder URI and deduplicate by canonical SSH URI.
	a := makeWindowTestApp(Options{})
	a.Start(cli.Request{
		RemoteAuthority: "DevBox",
		Folders:         []string{"ssh://DevBox/home/alice/proj/"},
		Files:           []cli.Target{{Path: "ssh://DevBox/home/alice/proj/main.go", Line: 12}},
	})
	if len(a.created) != 1 {
		t.Fatalf("created %d windows, want 1", len(a.created))
	}
	w1 := a.created[0]
	if w1.opening != "ssh://devbox/home/alice/proj" {
		t.Fatalf("w1.opening = %q, want canonical ssh://devbox/home/alice/proj", w1.opening)
	}
	if len(w1.files) != 1 || !strings.HasSuffix(w1.files[0].Path, "/main.go") {
		t.Fatalf("w1.files = %+v", w1.files)
	}

	// Second invocation for same SSH folder with different host casing reuses w1.
	a.Open(cli.Request{
		Folders: []string{"ssh://DEVBOX/home/alice/./proj"},
	})
	if len(a.created) != 1 {
		t.Fatalf("duplicate SSH folder opened %d windows, want 1", len(a.created))
	}

	// Empty-folder --remote ssh-remote+<authority> routes to remote authority window.
	a.Open(cli.Request{RemoteAuthority: "prod"})
	if len(a.created) != 2 {
		t.Fatalf("created %d windows for new --remote authority, want 2", len(a.created))
	}
	w2 := a.created[1]
	if w2.remoteAuth != "prod" {
		t.Fatalf("w2.remoteAuth = %q, want prod", w2.remoteAuth)
	}

	// Repeating --remote ssh-remote+PROD focuses existing prod window.
	a.Open(cli.Request{RemoteAuthority: "PROD"})
	if len(a.created) != 2 {
		t.Fatalf("repeating --remote authority created %d windows, want 2", len(a.created))
	}

	// -n --remote ssh-remote+prod opens a new window.
	a.Open(cli.Request{RemoteAuthority: "prod", NewWindow: true})
	if len(a.created) != 3 {
		t.Fatalf("-n --remote authority created %d windows, want 3", len(a.created))
	}
}
