package app

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestShutdownPersistsRecentWorkspace(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		w := New(Options{StateDir: dir})
		w.noteWorkspaceOpened(root)
		w.shutdown()

		entries := session.Recent(dir)
		if len(entries) != 1 || entries[0].Path != root || entries[0].Missing {
			t.Fatalf("recent workspaces after shutdown = %+v; want %q", entries, root)
		}
	})
}

type recentTestHost struct {
	windowHost
	opened []string
}

func (h *recentTestHost) openFolderInNewWindow(dir string) {
	h.opened = append(h.opened, dir)
}

type reopenTestHost struct {
	windowHost
	first windowWorkbench
	roots []string
}

func (h *reopenTestHost) reopenWindows(first windowWorkbench, roots []string) {
	h.first, h.roots = first, roots
}

func TestLoadRecentReopensRememberedWindows(t *testing.T) {
	dir := t.TempDir()
	first, second, recent := t.TempDir(), t.TempDir(), t.TempDir()
	if err := session.AddRecent(dir, recent); err != nil {
		t.Fatal(err)
	}
	if err := session.SaveOpenWindows(dir, []string{first, second}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name     string
		autoOpen bool
		want     []string
	}{
		{name: "startup", autoOpen: true, want: []string{first, second}},
		{name: "refresh", autoOpen: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			host := &reopenTestHost{}
			w := New(Options{StateDir: dir})
			w.host = host
			updates := make(chan func(), 1)
			w.updateFn = func(fn func()) { updates <- fn }
			w.loadRecent(tt.autoOpen)
			(<-updates)()
			if !slices.Equal(host.roots, tt.want) || tt.want != nil && host.first != windowWorkbench(w) {
				t.Errorf("reopened %v from %v; want %v from the startup window", host.roots, host.first, tt.want)
			}
			if w.folderLoad != 0 {
				t.Error("remembered windows must replace opening the most recent folder")
			}
			w.shutdown()
		})
	}
}

func TestRecentMenuEntries(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w := Workbench{ws: ws, goos: "darwin"}
	labels := []string{
		locales.ActionOpenInCurrentWindow(), locales.ActionOpenInNewWindow(), "",
		locales.ActionCopyPath(), locales.ActionRevealFinder(), "",
		locales.ActionRemoveRecent(), locales.ActionClearRecent(),
	}
	for _, tt := range []struct {
		name     string
		entry    session.RecentEntry
		disabled []int
	}{
		{name: "ordinary", entry: session.RecentEntry{Path: t.TempDir()}},
		{name: "current", entry: session.RecentEntry{Path: ws.Root()}, disabled: []int{0, 1}},
		{name: "missing", entry: session.RecentEntry{Path: filepath.Join(ws.Root(), "missing"), Missing: true}, disabled: []int{0, 1, 4}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			entries := w.recentMenuEntries(tt.entry)
			if len(entries) != len(labels) {
				t.Fatalf("got %d entries, want %d", len(entries), len(labels))
			}
			for i, e := range entries {
				if e.Label != labels[i] || e.Sep != (labels[i] == "") || e.Disabled != slices.Contains(tt.disabled, i) || e.Shortcut != "" {
					t.Errorf("unexpected menu entry %d: %+v", i, e)
				}
			}
		})
	}
}

func TestRecentMenuActions(t *testing.T) {
	host := &recentTestHost{}
	w := Workbench{host: host, projects: projectPicker{open: true}}
	tt := ui.NewTester(func(c *ui.Context) { w.services = c.Services() }, 400, 300)
	e := session.RecentEntry{Path: t.TempDir()}
	entries := w.recentMenuEntries(e)
	entries[3].Do()
	if got := tt.Clipboard(); got != e.Path || !w.projects.open {
		t.Fatalf("copy path got %q, project panel open = %t", got, w.projects.open)
	}
	entries[1].Do()
	if !slices.Equal(host.opened, []string{e.Path}) || w.projects.open {
		t.Fatalf("new window requests = %v, project panel open = %t", host.opened, w.projects.open)
	}
}

func TestOpenMissingRecentInNewWindow(t *testing.T) {
	host := &recentTestHost{}
	w := Workbench{host: host, projects: projectPicker{open: true}}
	w.openRecentInNewWindow(session.RecentEntry{Path: "missing", Missing: true})
	if len(w.toasts) != 1 || w.toasts[0].Title != locales.RecentMissingToast() ||
		len(host.opened) != 0 || !w.projects.open {
		t.Fatalf("missing folder: toasts = %v, requests = %v, project panel open = %t",
			w.toasts, host.opened, w.projects.open)
	}
}

func recentPopoverTester(w *Workbench) *ui.Tester {
	w.projects.open = true
	return ui.NewTester(func(c *ui.Context) {
		p := theme.Apply(c, theme.ModeLight)
		w.services = c.Services()
		ui.Column(c).Fill().Children(func() {
			anchor := ui.ButtonBase(c).Label("Project picker").Size(90, 30)
			w.projectPanel(c, p, anchor)
			ui.Spacer(c)
			ui.ButtonBase(c).Label("Outside project overlays").Size(200, 30)
		})
		hadContextMenu := w.menu.ctx
		w.contextMenuView(c, p)
		w.finishProjectPanel(c, hadContextMenu)
	}, 750, 500)
}

func TestProjectPopoverOpensAtTop(t *testing.T) {
	var entries []session.RecentEntry
	for i := range 40 {
		entries = append(entries, session.RecentEntry{Path: filepath.FromSlash(fmt.Sprintf("/recent/project-%02d", i))})
	}
	// newest is the list as the background refresh returns it, with
	// another project sorted first.
	newest := slices.Concat(entries[30:31], entries[:30], entries[31:])
	setup := func(t *testing.T) (*Workbench, *ui.Tester) {
		w := New(Options{})
		t.Cleanup(w.shutdown)
		w.recentFolders = entries
		tt := recentPopoverTester(w)
		w.projects.open = false
		tt.Frame()
		w.toggleProjects()
		tt.Frame()
		return w, tt
	}
	wantTop := func(t *testing.T, w *Workbench) {
		t.Helper()
		if first, _ := w.projects.list.Visible(); first != 0 || w.projects.scroll.Y != 0 || w.projects.selected != 0 {
			t.Fatalf("first visible = %d, scrolled = %.1f, selected = %d; want the top", first, w.projects.scroll.Y, w.projects.selected)
		}
	}
	reopen := func(w *Workbench, tt *ui.Tester) {
		w.toggleProjects()
		tt.Frame()
		w.toggleProjects()
		tt.Frame()
	}

	t.Run("reopened after scrolling", func(t *testing.T) {
		w, tt := setup(t)
		r, ok := tt.Find("project-01")
		if !ok {
			t.Fatal("missing recent project")
		}
		tt.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, 400)
		if w.projects.scroll.Y == 0 {
			t.Fatal("the list did not scroll")
		}
		reopen(w, tt)
		wantTop(t, w)
	})
	t.Run("reopened after selecting", func(t *testing.T) {
		w, tt := setup(t)
		tt.Key(0, ui.KeyEnd)
		if w.projects.selected != len(entries)-1 {
			t.Fatalf("selected = %d after End", w.projects.selected)
		}
		reopen(w, tt)
		wantTop(t, w)
	})
	t.Run("refresh of an untouched list", func(t *testing.T) {
		w, tt := setup(t)
		w.setRecentFolders(newest)
		tt.Frame()
		wantTop(t, w)
	})
	t.Run("refresh before the first frame", func(t *testing.T) {
		w, tt := setup(t)
		tt.Key(0, ui.KeyEnd)
		w.toggleProjects()
		tt.Frame()
		w.toggleProjects()
		w.setRecentFolders(newest)
		tt.Frame()
		wantTop(t, w)
	})
	t.Run("refresh after scrolling", func(t *testing.T) {
		w, tt := setup(t)
		r, _ := tt.Find("project-01")
		// Less than a row, so the first one still shows.
		tt.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, 6)
		before := w.projects.scroll.Y
		if before == 0 {
			t.Fatal("the list did not scroll")
		}
		w.setRecentFolders(newest)
		tt.Frame()
		if w.projects.scroll.Y < before {
			t.Fatalf("scrolled back from %.1f to %.1f", before, w.projects.scroll.Y)
		}
	})
	t.Run("refresh after selecting", func(t *testing.T) {
		w, tt := setup(t)
		tt.Key(0, ui.KeyDown)
		tt.Key(0, ui.KeyDown)
		w.setRecentFolders(newest)
		tt.Frame()
		if got := w.recentFolders[w.projects.selected].Path; got != entries[2].Path {
			t.Fatalf("selected %q, want the project chosen, %q", got, entries[2].Path)
		}
	})
}

func TestRecentProjectContextMenuOverPopover(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recent-folder")
	w := New(Options{})
	t.Cleanup(w.shutdown)
	w.recentFolders = []session.RecentEntry{{Path: path}}
	tt := recentPopoverTester(w)
	if err := tt.RightClick("recent-folder"); err != nil {
		t.Fatal(err)
	}
	if !w.projects.open || !w.menu.ctx {
		t.Fatal("right-click should open the context menu over the project panel")
	}
	if err := tt.Click(locales.ActionCopyPath()); err != nil {
		t.Fatal(err)
	}
	if !w.projects.open || w.menu.ctx || tt.Clipboard() != path {
		t.Fatalf("copy path got %q, project panel open = %t, context menu open = %t",
			tt.Clipboard(), w.projects.open, w.menu.ctx)
	}
	if err := tt.RightClick("recent-folder"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEscape)
	if !w.projects.open || w.menu.ctx {
		t.Fatal("first Escape should dismiss the context menu only")
	}
	tt.Key(0, ui.KeyEscape)
	if w.projects.open {
		t.Fatal("second Escape should dismiss the project panel")
	}
}

func TestRecentProjectContextMenuFromListKeyboard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "second-folder")
	for _, tt := range []struct {
		name string
		mods ui.Modifiers
		key  ui.Key
	}{
		{name: "Shift+F10", mods: ui.Shift, key: ui.KeyF10},
		{name: "ContextMenu", key: ui.KeyContextMenu},
	} {
		t.Run(tt.name, func(t *testing.T) {
			host := &recentTestHost{}
			w := New(Options{})
			t.Cleanup(w.shutdown)
			w.host = host
			w.recentFolders = []session.RecentEntry{{Path: "first-folder"}, {Path: path}}
			tester := recentPopoverTester(w)
			tester.Key(0, ui.KeyDown)
			tester.Key(tt.mods, tt.key)
			if !w.projects.open || !w.menu.ctx {
				t.Fatal("keyboard context menu should open over the project panel")
			}
			if err := tester.Click(locales.ActionOpenInNewWindow()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(host.opened, []string{path}) || w.projects.open || w.menu.ctx {
				t.Fatalf("requests = %v, project panel open = %t, context menu open = %t", host.opened, w.projects.open, w.menu.ctx)
			}
		})
	}
}

func TestWelcomeRecentProjectContextMenuAndNewWindowButton(t *testing.T) {
	host := &recentTestHost{}
	w := &Workbench{host: host}
	e := session.RecentEntry{Path: filepath.Join(t.TempDir(), "welcome-project")}
	tt := ui.NewTester(func(c *ui.Context) {
		p := theme.Apply(c, theme.ModeLight)
		ui.Column(c).Fill().Children(func() {
			w.recentProjectRow(c, p, e, false)
		})
		w.contextMenuView(c, p)
	}, 750, 500)
	tt.Key(0, ui.KeyTab)
	tt.Key(0, ui.KeyContextMenu)
	if !w.menu.ctx {
		t.Fatal("the focused row's open button should support the ContextMenu key")
	}
	tt.Key(0, ui.KeyEscape)

	row, ok := tt.Find("welcome-project")
	if !ok {
		t.Fatal("welcome recent project row is missing")
	}
	tt.Move(row.X+row.W/2, row.Y+row.H/2)
	label := locales.ActionOpenInNewWindow()
	if err := tt.RightClick(label); err != nil {
		t.Fatal(err)
	}
	if !w.menu.ctx || len(host.opened) != 0 {
		t.Fatal("right-clicking the new window button should open the row menu only")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Move(row.X+row.W/2, row.Y+row.H/2)
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(host.opened, []string{e.Path}) || w.menu.ctx {
		t.Fatalf("new window requests = %v, context menu open = %t", host.opened, w.menu.ctx)
	}
}

func TestRecentProjectContextMenuDismissal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "second-project")
	for _, mode := range []string{"outside press", "hover tooltip", "focused button"} {
		t.Run(mode, func(t *testing.T) {
			w := New(Options{})
			t.Cleanup(w.shutdown)
			w.recentFolders = []session.RecentEntry{{Path: "first-project"}, {Path: path}}
			tt := recentPopoverTester(w)
			switch mode {
			case "hover tooltip":
				row, ok := tt.Find("second-project")
				if !ok {
					t.Fatal("second project row is missing")
				}
				tt.Move(row.X+row.W/2, row.Y+row.H/2)
				tt.Advance(time.Second)
				if !tt.HasText(path) {
					t.Fatal("the hovered project's tooltip should be visible")
				}
			case "focused button":
				tt.Key(0, ui.KeyTab)
				if !tt.Focused("first-project") {
					t.Fatal("Tab should focus the first project's open button")
				}
			}
			tt.Key(ui.Shift, ui.KeyF10)
			if !w.projects.open || !w.menu.ctx {
				t.Fatal("Shift+F10 should open the context menu over the project panel")
			}
			if mode == "outside press" {
				if err := tt.Click("Outside project overlays"); err != nil {
					t.Fatal(err)
				}
			} else {
				tt.Key(0, ui.KeyEscape)
				if !w.projects.open || w.menu.ctx {
					t.Fatal("first Escape should dismiss only the context menu")
				}
				tt.Key(0, ui.KeyEscape)
			}
			if w.projects.open || w.menu.ctx {
				t.Fatalf("project panel open = %t, context menu open = %t", w.projects.open, w.menu.ctx)
			}
		})
	}
}
