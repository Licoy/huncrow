package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestLeftPanelStartupMapping(t *testing.T) {
	tests := []struct {
		mode        string
		wantInitial bool
		wantTrue    bool
		wantFalse   bool
	}{
		{settings.LeftPanelStartupRemember, true, true, false},
		{settings.LeftPanelStartupOpen, true, true, true},
		{settings.LeftPanelStartupClosed, false, false, false},
		{"", true, true, false},
		{"unknown", true, true, false},
	}
	for _, tc := range tests {
		if got := initialLeftOpenFor(tc.mode); got != tc.wantInitial {
			t.Errorf("initialLeftOpenFor(%q) = %v, want %v", tc.mode, got, tc.wantInitial)
		}
		if got := restoredLeftOpenFor(tc.mode, true); got != tc.wantTrue {
			t.Errorf("restoredLeftOpenFor(%q, true) = %v, want %v", tc.mode, got, tc.wantTrue)
		}
		if got := restoredLeftOpenFor(tc.mode, false); got != tc.wantFalse {
			t.Errorf("restoredLeftOpenFor(%q, false) = %v, want %v", tc.mode, got, tc.wantFalse)
		}
	}
}

func TestLeftPanelStartupSettingWiring(t *testing.T) {
	const key = "workbench.leftPanelStartup"
	if got := categoryOf(key); got != catAppearance {
		t.Fatalf("categoryOf(%q) = %v, want %v", key, got, catAppearance)
	}
	if settingName(key) != locales.SettingWorkbenchLeftPanelStartup() {
		t.Fatalf("settingName(%q) = %q, want %q", key, settingName(key), locales.SettingWorkbenchLeftPanelStartup())
	}
	if settingHint(key) != locales.SettingWorkbenchLeftPanelStartupHint() {
		t.Fatalf("settingHint(%q) = %q, want %q", key, settingHint(key), locales.SettingWorkbenchLeftPanelStartupHint())
	}
	s := settings.Defaults()
	if ptr := stringSetting(&s, key); ptr != &s.WorkbenchLeftPanelStartup {
		t.Fatalf("stringSetting(%q) did not return &WorkbenchLeftPanelStartup", key)
	}
	for value, want := range map[string]string{
		settings.LeftPanelStartupRemember: locales.SettingWorkbenchLeftPanelStartupRemember(),
		settings.LeftPanelStartupOpen:     locales.SettingWorkbenchLeftPanelStartupOpen(),
		settings.LeftPanelStartupClosed:   locales.SettingWorkbenchLeftPanelStartupClosed(),
	} {
		if got := enumLabel(key, value); got != want {
			t.Errorf("enumLabel(%q, %q) = %q, want %q", key, value, got, want)
		}
	}

	w := New(Options{})
	defer w.shutdown()
	for _, query := range []string{"leftpanel", "sidebar", "closed"} {
		matches := func(texts ...string) bool {
			for _, text := range texts {
				if strings.Contains(strings.ToLower(text), query) {
					return true
				}
			}
			return false
		}
		if !w.settingMatches(key, matches) {
			t.Errorf("settingMatches(%q) did not match query %q", key, query)
		}
	}
}

func TestLeftPanelStartupSettingsPageControl(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode theme.Mode
	}{
		{name: "light", mode: theme.ModeLight},
		{name: "dark", mode: theme.ModeDark},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			w := New(Options{UserData: dir})
			defer w.shutdown()
			w.mode = tc.mode
			w.page.cat = catAppearance
			w.page.filter = "workbench.leftPanelStartup"

			tt := ui.NewTester(func(c *ui.Context) {
				p := w.applyTheme(c)
				w.settingsView(c, p)
			}, 960, 640)
			tt.Frame()

			for _, step := range []struct {
				label string
				want  string
			}{
				{locales.SettingWorkbenchLeftPanelStartupClosed(), settings.LeftPanelStartupClosed},
				{locales.SettingWorkbenchLeftPanelStartupOpen(), settings.LeftPanelStartupOpen},
				{locales.SettingWorkbenchLeftPanelStartupRemember(), settings.LeftPanelStartupRemember},
			} {
				if err := tt.Click(step.label); err != nil {
					t.Fatalf("click %q: %v", step.label, err)
				}
				tt.Frame()
				if w.set.WorkbenchLeftPanelStartup != step.want {
					t.Fatalf("after clicking %q: setting = %q, want %q", step.label, w.set.WorkbenchLeftPanelStartup, step.want)
				}
				w.flushSettingsWrites()
				loaded, warnings, err := settings.Load(SettingsPath(dir))
				if err != nil || len(warnings) != 0 || loaded.WorkbenchLeftPanelStartup != step.want {
					t.Fatalf("persisted after %q = %q, warnings=%v, err=%v; want %q",
						step.label, loaded.WorkbenchLeftPanelStartup, warnings, err, step.want)
				}
			}
		})
	}
}

func TestLeftPanelStartupNewWindowAndManualToggles(t *testing.T) {
	tests := []struct {
		name     string
		mode     string
		wantOpen bool
	}{
		{name: "default missing file", mode: "", wantOpen: true},
		{name: "remember", mode: settings.LeftPanelStartupRemember, wantOpen: true},
		{name: "open", mode: settings.LeftPanelStartupOpen, wantOpen: true},
		{name: "closed", mode: settings.LeftPanelStartupClosed, wantOpen: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.mode != "" {
				s := settings.Defaults()
				s.WorkbenchLeftPanelStartup = tc.mode
				if err := settings.Save(SettingsPath(dir), s); err != nil {
					t.Fatal(err)
				}
			}
			w := New(Options{UserData: dir})
			defer w.shutdown()

			if w.leftOpen != tc.wantOpen {
				t.Fatalf("New() leftOpen = %v, want %v", w.leftOpen, tc.wantOpen)
			}
			if snap := w.nativeMenuState(); snap.leftOpen != tc.wantOpen {
				t.Fatalf("nativeMenuState().leftOpen = %v, want %v", snap.leftOpen, tc.wantOpen)
			}

			// Manual toggles (Mod+B / rail click / view command) must still work.
			w.run("panel.left")
			if w.leftOpen == tc.wantOpen {
				t.Fatalf("after panel.left: leftOpen = %v, want toggled from %v", w.leftOpen, tc.wantOpen)
			}
			w.pickView(viewFiles)
			w.showView(viewGit)
			if !w.leftOpen || w.view != viewGit {
				t.Fatalf("after showView(viewGit): leftOpen=%v view=%v, want true/viewGit", w.leftOpen, w.view)
			}
			w.pickView(viewGit)
			if w.leftOpen {
				t.Fatal("second click on active rail view must collapse left panel")
			}
		})
	}
}

func TestLeftPanelStartupRestoreSessionAndCloseFolder(t *testing.T) {
	openWS := func(t *testing.T) *workspace.Workspace {
		t.Helper()
		ws, err := workspace.Open(t.TempDir(), workspace.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return ws
	}

	t.Run("first open without saved session", func(t *testing.T) {
		for _, tc := range []struct {
			mode     string
			wantOpen bool
		}{
			{settings.LeftPanelStartupRemember, true},
			{settings.LeftPanelStartupOpen, true},
			{settings.LeftPanelStartupClosed, false},
		} {
			t.Run(tc.mode, func(t *testing.T) {
				w := New(Options{})
				defer w.shutdown()
				s := settings.Defaults()
				s.WorkbenchLeftPanelStartup = tc.mode
				w.applySettings(s)
				w.ws = openWS(t)

				w.restoreSession(session.State{Root: w.ws.ID(), Version: 1, Active: [2]int{-1, -1}})
				if w.leftOpen != tc.wantOpen || w.view != viewFiles {
					t.Errorf("mode=%q empty session: leftOpen=%v view=%v, want %v/viewFiles", tc.mode, w.leftOpen, w.view, tc.wantOpen)
				}
			})
		}
	})

	t.Run("saved session restores width and view while applying startup mode", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			mode        string
			sidebarOpen bool
			wantOpen    bool
		}{
			{"remember open", settings.LeftPanelStartupRemember, true, true},
			{"remember closed", settings.LeftPanelStartupRemember, false, false},
			{"always open overrides saved closed", settings.LeftPanelStartupOpen, false, true},
			{"always closed overrides saved open", settings.LeftPanelStartupClosed, true, false},
			{"always closed keeps closed", settings.LeftPanelStartupClosed, false, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := New(Options{})
				defer w.shutdown()
				s := settings.Defaults()
				s.WorkbenchLeftPanelStartup = tc.mode
				w.applySettings(s)
				w.ws = openWS(t)

				st := session.State{
					Root:        w.ws.ID(),
					Version:     1,
					Active:      [2]int{-1, -1},
					SidebarOpen: tc.sidebarOpen,
					SidebarW:    320,
					View:        "git",
				}
				w.restoreSession(st)
				if w.leftOpen != tc.wantOpen {
					t.Fatalf("leftOpen = %v, want %v", w.leftOpen, tc.wantOpen)
				}
				if w.leftWidth != 320 || w.view != viewGit {
					t.Fatalf("restored leftWidth=%v view=%v, want 320/viewGit", w.leftWidth, w.view)
				}
			})
		}
	})

	t.Run("same folder reload preserves live leftOpen", func(t *testing.T) {
		dir := t.TempDir()
		s := settings.Defaults()
		s.WorkbenchLeftPanelStartup = settings.LeftPanelStartupClosed
		if err := settings.Save(SettingsPath(dir), s); err != nil {
			t.Fatal(err)
		}
		w := New(Options{UserData: dir})
		defer w.shutdown()
		ws := openWS(t)

		w.setWorkspace(ws, 1, session.State{Root: ws.ID(), Version: 1, Active: [2]int{-1, -1}}, false)
		if w.leftOpen {
			t.Fatal("initial workspace open under closed preset should keep leftOpen false")
		}
		w.run("panel.left")
		if !w.leftOpen {
			t.Fatal("manual toggle should open left panel")
		}
		// Reloading the same workspace (e.g. files.exclude changed) must not close the panel.
		w.setWorkspace(ws, 2, session.State{}, true)
		if !w.leftOpen {
			t.Fatal("reloading same workspace must preserve live leftOpen")
		}
	})

	t.Run("closing folder respects closed startup preset", func(t *testing.T) {
		for _, tc := range []struct {
			mode     string
			wantOpen bool
		}{
			{settings.LeftPanelStartupRemember, true},
			{settings.LeftPanelStartupOpen, true},
			{settings.LeftPanelStartupClosed, false},
		} {
			t.Run(tc.mode, func(t *testing.T) {
				w := New(Options{})
				defer w.shutdown()
				s := settings.Defaults()
				s.WorkbenchLeftPanelStartup = tc.mode
				w.applySettings(s)
				w.ws = openWS(t)
				w.leftOpen = true

				w.finishCloseFolder()
				if w.leftOpen != tc.wantOpen {
					t.Errorf("mode=%q after finishCloseFolder: leftOpen=%v, want %v", tc.mode, w.leftOpen, tc.wantOpen)
				}
			})
		}
	})

	t.Run("live settings change does not close active window immediately", func(t *testing.T) {
		dir := t.TempDir()
		w := New(Options{UserData: dir})
		defer w.shutdown()
		if !w.leftOpen {
			t.Fatal("default new window should start with leftOpen true")
		}
		w.set.WorkbenchLeftPanelStartup = settings.LeftPanelStartupClosed
		w.commitSettings()
		if !w.leftOpen {
			t.Fatal("changing startup setting must not abruptly close the active window's open panel")
		}
		w.flushSettingsWrites()

		w2 := New(Options{UserData: dir})
		defer w2.shutdown()
		if w2.leftOpen {
			t.Fatal("subsequent new window must read persisted closed startup setting")
		}
	})
}
