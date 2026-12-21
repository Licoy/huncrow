package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

type projectPickerTestHost struct {
	windowHost
	opened []string
}

func (h *projectPickerTestHost) openFolderInNewWindow(dir string) {
	h.opened = append(h.opened, dir)
}

func (h *projectPickerTestHost) folderOpenElsewhere(*Workbench, string) bool {
	return false
}

func (h *projectPickerTestHost) isActive(*Workbench) bool { return true }

func TestProjectPickerShortcutAndCommandPalette(t *testing.T) {
	for _, tc := range []struct {
		goos   string
		preset keymap.Preset
		opens  bool
	}{
		{"darwin", keymap.PresetVSCode, true},
		{"linux", keymap.PresetVSCode, true},
		{"windows", keymap.PresetVSCode, true},
		{"darwin", keymap.PresetJetBrains, true},
		{"linux", keymap.PresetJetBrains, false},
		{"windows", keymap.PresetJetBrains, false},
	} {
		t.Run(string(tc.preset)+"/"+tc.goos, func(t *testing.T) {
			w := newTestWorkbench(t, tc.goos)
			if w.set.WorkbenchKeymap != string(tc.preset) {
				w.set.WorkbenchKeymap = string(tc.preset)
				w.rebuildKeymap()
			}
			tt := ui.NewTester(w.View, 1100, 720)
			tt.Key(ui.Ctrl, ui.KeyR)
			if tc.opens {
				if !w.omni.open || w.omni.picker != pickProject {
					t.Fatalf("Ctrl+R: open=%v picker=%v; want true, pickProject", w.omni.open, w.omni.picker)
				}
				if !tt.Focused(locales.OmniProjectPlaceholder()) {
					t.Fatalf("expected project picker input %q focused", locales.OmniProjectPlaceholder())
				}
				tt.Key(0, ui.KeyEscape)
				if w.omni.open {
					t.Fatal("expected Escape to close project picker")
				}
			} else if w.omni.open {
				t.Fatalf("Ctrl+R unexpectedly opened omnibar in %s/%s", tc.preset, tc.goos)
			}
		})
	}

	// Terminal focus retains Ctrl+R for shell history search (passToApp=false).
	termDir := t.TempDir()
	w := newTestWorkbench(t, "darwin")
	s := &termSession{id: 1, dir: termDir}
	w.term.sessions = []*termSession{s}
	w.term.active = 1
	w.bottomOpen = true
	w.section = sectionTerminal
	w.termHasFocus = true
	if w.termKey(s, ui.Ctrl, ui.KeyR) {
		t.Fatal("Ctrl+R should pass to terminal instead of opening project picker")
	}
	if w.omni.open {
		t.Fatal("omnibar should stay closed when Ctrl+R is pressed in terminal")
	}

	// Command palette lists project.openRecent and opens pickProject.
	w2 := newTestWorkbench(t, "darwin")
	tt := ui.NewTester(w2.View, 1100, 720)
	tt.Key(ui.Super|ui.Shift, ui.KeyP)
	tt.Type(locales.ActionProjectOpenRecent())
	if err := tt.Click(locales.ActionProjectOpenRecent()); err != nil {
		t.Fatalf("click command %q: %v", locales.ActionProjectOpenRecent(), err)
	}
	if !w2.omni.open || w2.omni.picker != pickProject {
		t.Fatalf("command palette did not open project picker: open=%v picker=%v", w2.omni.open, w2.omni.picker)
	}
	if !tt.Focused(locales.OmniProjectPlaceholder()) {
		t.Fatal("expected project picker input focused after choosing command")
	}
}

func TestProjectPickerListingAndFiltering(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	currentDir := filepath.Join(home, "work", "alpha-service")
	otherDir := filepath.Join(home, "clients", "beta")
	pathOnlyDir := filepath.Join(home, "alpha", "gamma")
	missingDir := filepath.Join(home, "archive", "old-app")

	wsDir := t.TempDir()
	ws, err := workspace.Open(wsDir, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	currentDir = ws.Root()

	w := newTestWorkbench(t, "darwin")
	w.opts.HomeDir = home

	// 1. Empty recentFolders shows disabled empty hint.
	w.openPicker(pickProject)
	w.refreshOmni()
	if len(w.omni.items) != 1 {
		t.Fatalf("empty recentFolders items = %d; want 1", len(w.omni.items))
	}
	emptyRow := w.omni.items[0]
	if emptyRow.title != locales.OmniNoRecentProjects() || !emptyRow.disabled || emptyRow.icon != icons.Info {
		t.Fatalf("empty hint row = %+v; want disabled OmniNoRecentProjects with Info icon", emptyRow)
	}

	// 2. Non-empty recentFolders preserves recent order on empty query, marks current and missing.
	w.ws = ws
	w.recentFolders = []session.RecentEntry{
		{Path: missingDir, Missing: true},
		{Path: currentDir},
		{Path: pathOnlyDir},
		{Path: otherDir},
	}
	w.openPicker(pickProject)
	w.refreshOmni()
	if len(w.omni.items) != 4 {
		t.Fatalf("items len = %d; want 4", len(w.omni.items))
	}
	// First item is disabled (Missing), so sel advances to the first enabled item.
	if w.omni.sel != 1 {
		t.Fatalf("sel = %d; want 1 (skipping leading Missing item)", w.omni.sel)
	}
	gotMissing := w.omni.items[0]
	if !gotMissing.disabled || gotMissing.on || gotMissing.icon != icons.Project ||
		gotMissing.title != "old-app" ||
		!strings.Contains(gotMissing.detail, locales.RecentMissing()) ||
		!strings.Contains(gotMissing.detail, filepath.Join("~", "archive", "old-app")) {
		t.Fatalf("missing item = %+v", gotMissing)
	}
	gotCurrent := w.omni.items[1]
	if !gotCurrent.on || gotCurrent.disabled || gotCurrent.icon != icons.Project ||
		gotCurrent.title != filepath.Base(currentDir) || gotCurrent.detail != tildePath(currentDir, home) {
		t.Fatalf("current item = %+v", gotCurrent)
	}
	gotOther := w.omni.items[3]
	if gotOther.on || gotOther.disabled || gotOther.title != "beta" ||
		gotOther.detail != filepath.Join("~", "clients", "beta") {
		t.Fatalf("other item = %+v", gotOther)
	}

	// 3. Name match takes precedence over path-only match and fills hl (not dhl).
	namedAlpha := filepath.Join(home, "work", "alpha-service")
	w.recentFolders = []session.RecentEntry{
		{Path: pathOnlyDir}, // ~/alpha/gamma (matches "alpha" only in path)
		{Path: namedAlpha},  // ~/work/alpha-service (matches "alpha" in project name)
		{Path: otherDir},
	}
	w.omni.text = "alpha"
	w.refreshOmni()
	if len(w.omni.items) != 2 {
		t.Fatalf("query %q items = %d; want 2", "alpha", len(w.omni.items))
	}
	if w.omni.items[0].title != "alpha-service" || len(w.omni.items[0].hl) == 0 || len(w.omni.items[0].dhl) != 0 {
		t.Fatalf("first match = %+v; want name match alpha-service with hl only", w.omni.items[0])
	}
	if w.omni.items[1].title != "gamma" || len(w.omni.items[1].hl) != 0 || len(w.omni.items[1].dhl) == 0 {
		t.Fatalf("second match = %+v; want path-fallback gamma with dhl only", w.omni.items[1])
	}

	// 4. Path fallback works on its own, including shifted dhl for Missing entries.
	w.recentFolders = []session.RecentEntry{
		{Path: missingDir, Missing: true},
		{Path: otherDir},
	}
	w.omni.text = "archive"
	w.refreshOmni()
	if len(w.omni.items) != 1 || w.omni.items[0].title != "old-app" {
		t.Fatalf("query %q items = %+v; want old-app via path fallback", "archive", w.omni.items)
	}
	item := w.omni.items[0]
	var matched []byte
	for _, off := range item.dhl {
		matched = append(matched, item.detail[off])
	}
	if string(matched) != "archive" {
		t.Fatalf("shifted dhl highlights %q in %q; want %q", string(matched), item.detail, "archive")
	}

	// 5. Non-empty recentFolders with no matches shows disabled OmniNoProjects hint.
	w.omni.text = "definitely-not-a-project"
	w.refreshOmni()
	if len(w.omni.items) != 1 {
		t.Fatalf("no-match items = %d; want 1", len(w.omni.items))
	}
	noMatch := w.omni.items[0]
	if noMatch.title != locales.OmniNoProjects() || !noMatch.disabled || noMatch.icon != icons.Info {
		t.Fatalf("no-match hint = %+v; want disabled OmniNoProjects with Info icon", noMatch)
	}
}

func TestProjectPickerSelectionActions(t *testing.T) {
	currentDir := t.TempDir()
	otherDir := t.TempDir()
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")

	ws, err := workspace.Open(currentDir, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	// 1. Choosing the current project closes omnibar and does not reload or open a new window.
	host := &projectPickerTestHost{}
	w := newTestWorkbench(t, "darwin")
	w.host = host
	w.ws = ws
	w.recentFolders = []session.RecentEntry{
		{Path: ws.Root()},
		{Path: otherDir},
		{Path: missingDir, Missing: true},
	}
	tt := ui.NewTester(w.View, 1100, 720)
	tt.Key(ui.Ctrl, ui.KeyR)
	if !w.omni.open || w.omni.picker != pickProject {
		t.Fatal("expected project picker open")
	}
	tt.Key(0, ui.KeyEnter)
	if w.omni.open {
		t.Fatal("expected omnibar closed after Enter on current project")
	}
	if w.folderLoad != 0 || w.openingWorkspace || len(host.opened) != 0 {
		t.Fatalf("current project should not open folder or new window: load=%d opening=%v opened=%v",
			w.folderLoad, w.openingWorkspace, host.opened)
	}

	// 2. The current-window preference applies to Enter.
	w.set.WorkbenchRecentProjectWindow = settings.RecentProjectWindowCurrent
	tt.Key(ui.Ctrl, ui.KeyR)
	tt.Type(filepath.Base(otherDir))
	tt.Key(0, ui.KeyEnter)
	if w.omni.open {
		t.Fatal("expected omnibar closed after Enter on project")
	}
	if w.folderLoad == 0 || !w.openingWorkspace || !fsutil.EqualPath(w.openingRoot, canonicalFolder(otherDir)) {
		t.Fatalf("open in current window: load=%d opening=%v root=%q want %q",
			w.folderLoad, w.openingWorkspace, w.openingRoot, canonicalFolder(otherDir))
	}
	if len(host.opened) != 0 {
		t.Fatalf("unexpected new window open: %v", host.opened)
	}

	// 3. Choosing another project with Mod+Enter (split) opens it in a new window.
	for _, goos := range []string{"darwin", "linux"} {
		t.Run("split/"+goos, func(t *testing.T) {
			splitDir := t.TempDir()
			h := &projectPickerTestHost{}
			ws2, err := workspace.Open(currentDir, workspace.Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ws2.Close() })

			wb := newTestWorkbench(t, goos)
			wb.host = h
			wb.ws = ws2
			wb.set.WorkbenchRecentProjectWindow = settings.RecentProjectWindowCurrent
			wb.recentFolders = []session.RecentEntry{
				{Path: splitDir},
			}
			tester := ui.NewTester(wb.View, 1100, 720)
			tester.Key(ui.Ctrl, ui.KeyR)
			tester.Key(modFor(goos), ui.KeyEnter)
			if wb.omni.open {
				t.Fatal("expected omnibar closed after Mod+Enter")
			}
			if !slices.Equal(h.opened, []string{splitDir}) {
				t.Fatalf("split open requests = %v; want [%q]", h.opened, splitDir)
			}
			if wb.folderLoad != 0 {
				t.Fatalf("split open should not load in current window (folderLoad=%d)", wb.folderLoad)
			}
		})
	}

	// 4. Clicking Missing row inside omnibar is ignored by disabled button; picker stays open.
	ws3, err := workspace.Open(currentDir, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws3.Close() })
	w3 := newTestWorkbench(t, "darwin")
	w3.host = &projectPickerTestHost{}
	w3.ws = ws3
	w3.recentFolders = []session.RecentEntry{{Path: missingDir, Missing: true}}
	tt3 := ui.NewTester(w3.View, 1100, 720)
	tt3.Key(ui.Ctrl, ui.KeyR)
	if err := tt3.Click("does-not-exist"); err != nil {
		t.Fatalf("click missing row: %v", err)
	}
	if !w3.omni.open || w3.folderLoad != 0 {
		t.Fatalf("clicking disabled missing row should do nothing: open=%v folderLoad=%d", w3.omni.open, w3.folderLoad)
	}

	// 5. Clicking a valid project row opens it in the current window and closes omnibar.
	clickDir := t.TempDir()
	ws4, err := workspace.Open(currentDir, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws4.Close() })
	w4 := newTestWorkbench(t, "darwin")
	w4.host = &projectPickerTestHost{}
	w4.ws = ws4
	w4.set.WorkbenchRecentProjectWindow = settings.RecentProjectWindowCurrent
	w4.recentFolders = []session.RecentEntry{{Path: clickDir}}
	tt4 := ui.NewTester(w4.View, 1100, 720)
	tt4.Key(ui.Ctrl, ui.KeyR)
	if err := tt4.Click(filepath.Base(clickDir)); err != nil {
		t.Fatalf("click project row: %v", err)
	}
	if w4.omni.open || w4.folderLoad == 0 || !fsutil.EqualPath(w4.openingRoot, canonicalFolder(clickDir)) {
		t.Fatalf("clicking project row: open=%v load=%d root=%q want %q",
			w4.omni.open, w4.folderLoad, w4.openingRoot, canonicalFolder(clickDir))
	}
}
