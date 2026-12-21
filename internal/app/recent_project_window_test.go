package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestRecentProjectWindowSetting(t *testing.T) {
	const key = "workbench.recentProjectWindow"
	if categoryOf(key) != catGeneral || settingName(key) != locales.SettingWorkbenchRecentProjectWindow() ||
		settingHint(key) != locales.SettingWorkbenchRecentProjectWindowHint() {
		t.Fatal("recent project setting should appear in General with its description")
	}
	w := New(Options{UserData: t.TempDir()})
	t.Cleanup(w.shutdown)
	w.page.filter = key
	tt := ui.NewTester(func(c *ui.Context) { w.settingsView(c, w.applyTheme(c)) }, 960, 640)
	for _, choice := range []struct{ label, mode string }{
		{locales.SettingWorkbenchRecentProjectWindowCurrent(), settings.RecentProjectWindowCurrent},
		{locales.SettingWorkbenchRecentProjectWindowNew(), settings.RecentProjectWindowNew},
		{locales.SettingWorkbenchRecentProjectWindowAuto(), settings.RecentProjectWindowAuto},
	} {
		if err := tt.Click(enumLabel(key, w.set.WorkbenchRecentProjectWindow)); err != nil {
			t.Fatal(err)
		}
		if err := tt.Click(choice.label); err != nil {
			t.Fatal(err)
		}
		if got := w.set.WorkbenchRecentProjectWindow; got != choice.mode {
			t.Fatalf("after selecting %q got %q, want %q", choice.label, got, choice.mode)
		}
		w.flushSettingsWrites()
		s, warnings, err := settings.Load(w.settingsPath())
		if err != nil || len(warnings) != 0 || s.WorkbenchRecentProjectWindow != choice.mode {
			t.Fatalf("saved mode = %q, warnings=%v, err=%v, want %q", s.WorkbenchRecentProjectWindow, warnings, err, choice.mode)
		}
	}
}

func recentProjectTest(t *testing.T) (*Workbench, *projectPickerTestHost, string) {
	t.Helper()
	path := t.TempDir()
	w := newTestWorkbench(t, "darwin")
	host := &projectPickerTestHost{}
	w.host = host
	w.recentFolders = []session.RecentEntry{{Path: path}}
	return w, host, path
}

func invokeAppRecentProject(t *testing.T, w *Workbench, path string) {
	t.Helper()
	item, ok := findMenuEntry(w.appRecentMenuEntries(), filepath.Base(path))
	if !ok || item.Disabled || item.Do == nil {
		t.Fatal("missing project menu action")
	}
	item.Do()
}

func TestRecentProjectAutoWithWorkspace(t *testing.T) {
	for _, action := range []string{"picker click", "picker enter", "popover click", "popover enter", "native menu", "app menu"} {
		t.Run(action, func(t *testing.T) {
			w, host, path := recentProjectTest(t)
			current := attachTestWorkspace(t, w, nil)
			var tt *ui.Tester
			switch action {
			case "picker click", "picker enter":
				tt = ui.NewTester(w.View, 1100, 720)
				tt.Key(ui.Ctrl, ui.KeyR)
			case "popover click", "popover enter":
				tt = recentPopoverTester(w)
			case "native menu":
				item := findNativeItem(w.nativeRecentMenuItems(), filepath.Base(path))
				if item == nil || item.Disabled || item.Click == nil {
					t.Fatal("missing native project menu action")
				}
				item.Click(item, nil)
			case "app menu":
				invokeAppRecentProject(t, w, path)
			}
			switch action {
			case "picker enter", "popover enter":
				tt.Key(0, ui.KeyEnter)
			case "picker click", "popover click":
				if err := tt.Click(filepath.Base(path)); err != nil {
					t.Fatal(err)
				}
			}
			if w.projects.open || w.omni.open || w.folderLoad != 0 || w.ws.ID() != current || !slices.Equal(host.opened, []string{path}) {
				t.Fatalf("popover=%v picker=%v load=%d opened=%v, want only a new window for %q",
					w.projects.open, w.omni.open, w.folderLoad, host.opened, path)
			}
		})
	}
}

func TestRecentProjectAutoWithoutWorkspace(t *testing.T) {
	for _, name := range []string{"welcome", "standalone file"} {
		t.Run(name, func(t *testing.T) {
			w, host, path := recentProjectTest(t)
			if name == "welcome" {
				tt := ui.NewTester(w.View, 1100, 720)
				if err := tt.Click(filepath.Base(path)); err != nil {
					t.Fatal(err)
				}
			} else {
				file := filepath.Join(t.TempDir(), "notes.txt")
				if err := os.WriteFile(file, []byte("notes"), 0o600); err != nil {
					t.Fatal(err)
				}
				if tab := w.openStandaloneFile(file, false); tab == nil || tab.access != standaloneDocument {
					t.Fatal("expected standalone document")
				}
				invokeAppRecentProject(t, w, path)
			}
			if !w.openingWorkspace || !sameFolder(w.openingRoot, canonicalFolder(path)) || len(host.opened) != 0 {
				t.Fatalf("opening=%q new windows=%v, want %q in this window", w.openingRoot, host.opened, path)
			}
		})
	}
}

func TestRecentProjectExplicitWindowActions(t *testing.T) {
	w, host, path := recentProjectTest(t)
	w.set.WorkbenchRecentProjectWindow = settings.RecentProjectWindowNew
	w.openRecentProject(w.recentFolders[0], false)
	if w.folderLoad != 0 || !slices.Equal(host.opened, []string{path}) {
		t.Fatalf("always new without a project: load=%d opened=%v", w.folderLoad, host.opened)
	}

	current := attachTestWorkspace(t, w, nil)
	w.projects.open = true
	w.openRecentProject(session.RecentEntry{Path: current}, true)
	if w.projects.open || w.folderLoad != 0 || len(host.opened) != 1 {
		t.Fatalf("current project reopened: popover=%v load=%d opened=%v", w.projects.open, w.folderLoad, host.opened)
	}

	w.set.WorkbenchRecentProjectWindow = settings.RecentProjectWindowCurrent
	other := session.RecentEntry{Path: t.TempDir()}
	w.recentMenuEntries(other)[1].Do()
	if w.folderLoad != 0 || !slices.Equal(host.opened, []string{path, other.Path}) {
		t.Fatalf("explicit new: load=%d opened=%v", w.folderLoad, host.opened)
	}

	w.projects.open = true
	w.set.WorkbenchRecentProjectWindow = settings.RecentProjectWindowNew
	w.recentMenuEntries(w.recentFolders[0])[0].Do()
	if w.projects.open || !sameFolder(w.openingRoot, canonicalFolder(path)) || len(host.opened) != 2 {
		t.Fatalf("explicit current: popover=%v opening=%q opened=%v", w.projects.open, w.openingRoot, host.opened)
	}
}

func TestRecentProjectRestoreIgnoresWindowSetting(t *testing.T) {
	dir, path := t.TempDir(), t.TempDir()
	if err := session.AddRecent(dir, path); err != nil {
		t.Fatal(err)
	}
	w := New(Options{StateDir: dir})
	t.Cleanup(w.shutdown)
	host := &projectPickerTestHost{}
	w.host = host
	w.set.WorkbenchRecentProjectWindow = settings.RecentProjectWindowNew
	updates := make(chan func(), 1)
	w.updateFn = func(fn func()) { updates <- fn }
	w.loadRecent(true)
	(<-updates)()
	if !sameFolder(w.openingRoot, canonicalFolder(path)) || len(host.opened) != 0 {
		t.Fatalf("restoring recent project: opening=%q opened=%v, want %q in startup window", w.openingRoot, host.opened, path)
	}
}

type recentMultiRootHost struct {
	multiRootReopenHost
	roots []string
}

func (h *recentMultiRootHost) openMultiRootInNewWindow(roots []string) { h.roots = roots }

func TestRecentProjectAutoMultiRootAndSSH(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	attachTestWorkspace(t, w, nil)
	multi := &recentMultiRootHost{}
	w.host = multi
	roots := []string{t.TempDir(), t.TempDir()}
	entry := session.RecentEntry{Path: workspace.UntitledID(roots)}.WithFolders(roots)
	w.openRecentProject(entry, false)
	if w.folderLoad != 0 || !slices.Equal(multi.roots, roots) {
		t.Fatalf("multi-root load=%d roots=%v, want %v", w.folderLoad, multi.roots, roots)
	}

	app := makeWindowTestApp(Options{})
	w.host = app
	const uri = "ssh://dev/home/user/project"
	w.openRecentProject(session.RecentEntry{Path: uri}, false)
	if len(app.created) != 1 || app.created[0].opening != uri || w.folderLoad != 0 {
		t.Fatalf("expected a new window for %q, got %+v", uri, app.created)
	}
	app.newWindow()
	w.openRecentProject(session.RecentEntry{Path: uri}, false)
	if len(app.created) != 2 || app.active().wb != app.created[0] {
		t.Fatal("expected the existing remote window to regain focus")
	}
}
