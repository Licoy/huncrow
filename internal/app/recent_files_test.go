package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestRecentFilesRecordedOnOpenAndSaveAndSkipsReadme(t *testing.T) {
	stateDir := t.TempDir()
	w := New(Options{StateDir: stateDir})
	w.updateFn = func(fn func()) { fn() }

	root := attachTestWorkspace(t, w, map[string]string{
		"README.md": "# Hello\n",
		"main.go":   "package main\n",
	})
	readmePath := filepath.Join(root, "README.md")
	mainPath := filepath.Join(root, "main.go")
	standalonePath := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(standalonePath, []byte("notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Automatic README preview on empty folder open must not pollute recent files.
	w.openReadme(readmePath)
	w.recentJobs.Wait()
	if entries := session.RecentFiles(stateDir); len(entries) != 0 {
		t.Fatalf("openReadme should not record recent files, got %+v", entries)
	}

	// Explicitly opening a workspace file and an external file records both.
	w.openFile(mainPath, false)
	w.recentJobs.Wait()
	w.openExternalFile(standalonePath, false)
	w.recentJobs.Wait()

	entries := session.RecentFiles(stateDir)
	if len(entries) != 2 {
		t.Fatalf("RecentFiles() len = %d; want 2 (%+v)", len(entries), entries)
	}
	if !fsutil.EqualPath(entries[0].Path, standalonePath) || !fsutil.EqualPath(entries[1].Path, mainPath) {
		t.Fatalf("RecentFiles() order = %+v; want [%q, %q]", entries, standalonePath, mainPath)
	}
	if !fsutil.EqualPath(entries[1].Workspace, root) {
		t.Fatalf("workspace file entry Workspace = %q; want %q", entries[1].Workspace, root)
	}

	// Workspace session state preserves workspace-relative recent files.
	st := w.sessionState()
	if !slices.Contains(st.RecentFiles, "main.go") {
		t.Fatalf("sessionState().RecentFiles = %v; want main.go", st.RecentFiles)
	}

	w.shutdown()
}

func TestRecentFilesMenusAndClearAll(t *testing.T) {
	dir := t.TempDir()
	fileA := filepath.Join(dir, "alpha.go")
	if err := os.WriteFile(fileA, []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingFile := filepath.Join(dir, "gone.go")

	w := newMenuTestWorkbench("darwin")
	w.recentFolders = []session.RecentEntry{{Path: dir}}
	w.recentFiles = []session.RecentFileEntry{
		{Path: fileA},
		{Path: missingFile, Missing: true},
	}

	// macOS native Open Recent submenu includes both folders and files with headers.
	nativeItems := w.nativeRecentMenuItems()
	if findNativeItem(nativeItems, locales.MenuRecentFolders()) == nil {
		t.Fatal("native Open Recent submenu missing Folders header")
	}
	if findNativeItem(nativeItems, locales.MenuRecentFiles()) == nil {
		t.Fatal("native Open Recent submenu missing Files header")
	}
	alphaNative := findNativeItem(nativeItems, "alpha.go")
	if alphaNative == nil || alphaNative.Disabled {
		t.Fatalf("native alpha.go item = %+v; want enabled item", alphaNative)
	}
	goneNative := findNativeItem(nativeItems, "gone.go")
	if goneNative == nil || !goneNative.Disabled {
		t.Fatalf("native gone.go item = %+v; want disabled item", goneNative)
	}

	// Windows/Linux custom Open Recent submenu includes file items with icons and Clear All.
	customItems := w.appRecentMenuEntries()
	alphaCustom, ok := findMenuEntry(customItems, "alpha.go")
	if !ok || alphaCustom.Disabled || alphaCustom.Image == nil {
		t.Fatalf("custom alpha.go entry = %+v (ok=%v); want enabled with file icon", alphaCustom, ok)
	}
	clearEntry, ok := findMenuEntry(customItems, locales.ActionClearRecent())
	if !ok || clearEntry.Disabled {
		t.Fatalf("custom Clear Recent entry = %+v (ok=%v); want enabled", clearEntry, ok)
	}
	clearEntry.Do()
	if len(w.recentFolders) != 0 || len(w.recentFiles) != 0 {
		t.Fatalf("clearAllRecent left folders=%d files=%d; want 0, 0", len(w.recentFolders), len(w.recentFiles))
	}

	// File menu exposes Open Recent File… and Reload File from Disk (disabled without file tab).
	fileEntries := w.appFileMenuEntries(true)
	if _, ok := findMenuEntry(fileEntries, locales.ActionFileOpenRecent()); !ok {
		t.Fatal("File menu missing Open Recent File…")
	}
	reloadEntry, ok := findMenuEntry(fileEntries, locales.ActionFileReload())
	if !ok || !reloadEntry.Disabled {
		t.Fatalf("File menu Reload entry without active file = %+v (ok=%v); want disabled", reloadEntry, ok)
	}
}

func TestRecentFilePickerAndNoWorkspaceOmnibar(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	projDir := filepath.Join(home, "work", "proj")
	fileA := filepath.Join(projDir, "server.go")
	fileB := filepath.Join(home, "notes", "todo.md")
	missingFile := filepath.Join(home, "archive", "deleted.txt")
	if err := os.MkdirAll(filepath.Dir(fileA), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(fileB), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileA, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("# todo\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := newTestWorkbench(t, "darwin")
	w.opts.HomeDir = home

	// Empty recent file picker shows disabled hint.
	w.openPicker(pickRecentFile)
	w.refreshOmni()
	if len(w.omni.items) != 1 || w.omni.items[0].title != locales.OmniNoRecentFiles() || !w.omni.items[0].disabled {
		t.Fatalf("empty recentFilePicker items = %+v", w.omni.items)
	}

	w.recentFolders = []session.RecentEntry{{Path: projDir}}
	w.recentFiles = []session.RecentFileEntry{
		{Path: missingFile, Missing: true},
		{Path: fileA},
		{Path: fileB},
	}

	// Dedicated recent file picker lists and filters recent files, skipping leading Missing item.
	w.openPicker(pickRecentFile)
	w.refreshOmni()
	if len(w.omni.items) != 3 || w.omni.sel != 1 {
		t.Fatalf("recentFilePicker items=%d sel=%d; want 3, 1", len(w.omni.items), w.omni.sel)
	}
	if w.omni.items[1].file != "server.go" || !strings.Contains(w.omni.items[0].detail, locales.RecentMissing()) {
		t.Fatalf("unexpected recentFilePicker rows: %+v", w.omni.items)
	}

	// Ctrl+R (pickProject) combines recent folders and recent files in search.
	w.openPicker(pickProject)
	w.refreshOmni()
	if len(w.omni.items) != 4 {
		t.Fatalf("combined pickProject items = %d; want 4", len(w.omni.items))
	}
	if w.omni.items[0].icon != icons.Project || w.omni.items[2].file != "server.go" {
		t.Fatalf("unexpected combined pickProject rows: %+v", w.omni.items)
	}
	w.omni.text = "todo"
	w.refreshOmni()
	if len(w.omni.items) != 1 || w.omni.items[0].title != "todo.md" {
		t.Fatalf("pickProject query %q = %+v; want todo.md", "todo", w.omni.items)
	}

	// Without a workspace, Cmd+P falls back to global recent files for both empty and typed queries.
	w.openOmni("")
	w.refreshOmni()
	if len(w.omni.items) < 2 || w.omni.items[0].title != "server.go" || w.omni.items[1].title != "todo.md" {
		t.Fatalf("no-workspace omnibar recent items = %+v; want server.go, todo.md first", w.omni.items)
	}
	w.omni.text = "serv"
	w.refreshOmni()
	if len(w.omni.items) != 1 || w.omni.items[0].title != "server.go" {
		t.Fatalf("no-workspace omnibar search %q = %+v; want server.go", "serv", w.omni.items)
	}
}

func TestOpenRecentFileRoutingAndWelcomeSwitcher(t *testing.T) {
	wsDir := t.TempDir()
	wsFile := filepath.Join(wsDir, "inside.go")
	outsideFile := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(wsFile, []byte("package inside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte("package outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(wsDir, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	w := newTestWorkbench(t, "darwin")
	w.ws = ws

	// Missing recent file shows toast without opening a tab.
	w.openRecentFile(session.RecentFileEntry{Path: filepath.Join(wsDir, "missing.go"), Missing: true}, false)
	if len(w.tabs) != 0 || len(w.toasts) == 0 || w.toasts[0].Title != locales.RecentFileMissingToast() {
		t.Fatalf("missing recent file: tabs=%d toasts=%+v", len(w.tabs), w.toasts)
	}

	// Workspace file opens with workspaceDocument scope.
	w.openRecentFile(session.RecentFileEntry{Path: wsFile}, false)
	wantWSFile := filepath.Join(ws.Root(), "inside.go")
	if tab := w.activeTab(); tab == nil || tab.access != workspaceDocument || !fsutil.EqualPath(tab.path, wantWSFile) {
		t.Fatalf("workspace recent file tab = %+v; want workspaceDocument %q", tab, wantWSFile)
	}

	// Outside file opens as externalDocument to the side without closing the workspace.
	w.openRecentFile(session.RecentFileEntry{Path: outsideFile}, true)
	if w.ws != ws || !w.splitOpen {
		t.Fatalf("opening outside file to side: ws=%v splitOpen=%v", w.ws, w.splitOpen)
	}
	if tab := w.activeTab(); tab == nil || tab.access != externalDocument || tab.group != 1 || !fsutil.EqualPath(tab.path, outsideFile) {
		t.Fatalf("outside file to side tab = %+v; want externalDocument in group 1", tab)
	}

	// Welcome page segmented switcher toggles between Projects and Files views.
	w2 := newTestWorkbench(t, "darwin")
	w2.recentFiles = []session.RecentFileEntry{{Path: outsideFile}}
	tt := ui.NewTester(func(c *ui.Context) {
		p := theme.Apply(c, theme.ModeLight)
		w2.services = c.Services()
		ui.Column(c).Fill().Children(func() {
			w2.recentProjects(c, p)
		})
	}, 700, 500)
	if tt.HasText("outside.go") {
		t.Fatal("default Projects tab should not list recent files")
	}
	if err := tt.Click(locales.WelcomeRecentFiles()); err != nil {
		t.Fatalf("click welcome Files segment: %v", err)
	}
	if w2.welcomeRecentTab != 1 || !tt.HasText("outside.go") {
		t.Fatalf("after clicking Files segment: tab=%d texts=%v", w2.welcomeRecentTab, tt.Texts())
	}
}

func TestDockRecentCombinedPaths(t *testing.T) {
	base := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	folders := []session.RecentEntry{
		{Path: "/proj/old", Opened: base},
		{Path: "/proj/new", Opened: base.Add(2 * time.Minute)},
		{Path: "ssh://dev@host/srv/app", Opened: base.Add(5 * time.Minute)},
	}
	files := []session.RecentFileEntry{
		{Path: "/files/latest.go", Opened: base.Add(3 * time.Minute)},
		{Path: "/files/missing.go", Missing: true, Opened: base.Add(4 * time.Minute)},
		{Path: "/files/mid.go", Opened: base.Add(time.Minute)},
		{Path: "ssh://dev@host/srv/app/main.go", Opened: base.Add(6 * time.Minute)},
	}
	got := dockRecentCombinedPaths(folders, files)
	want := []string{"/files/latest.go", "/proj/new", "/files/mid.go", "/proj/old"}
	if !slices.Equal(got, want) {
		t.Fatalf("dockRecentCombinedPaths() = %v; want %v", got, want)
	}
}
