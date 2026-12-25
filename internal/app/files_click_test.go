package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// clickTreeRow clicks the row labeled label n times in quick succession and
// returns whether dir was open after each click.
func clickTreeRow(t *testing.T, w *Workbench, tt *ui.Tester, label, dir string, mods ui.Modifiers, n int) []bool {
	t.Helper()
	tt.Advance(time.Second)
	var open []bool
	for range n {
		if err := tt.ClickWith(mods, label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tt.Frame()
		open = append(open, w.tree.state.Open.Has(dir))
	}
	return open
}

func TestFileTreeQuickClicksToggleFolder(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			w := newTestWorkbench(t, goos)
			root := attachTestWorkspace(t, w, map[string]string{"dir/nested.txt": "n", "z.txt": "z"})
			dir := filepath.Join(root, "dir")
			tt, _ := newFileTreeTester(t, w)

			// The second click of the double click changes nothing, so that a
			// double click still opens the folder.
			got := clickTreeRow(t, w, tt, "dir", dir, 0, 6)
			if want := []bool{true, true, false, true, false, true}; !slices.Equal(got, want) {
				t.Fatalf("quick clicks open = %v, want %v", got, want)
			}
			if paths := w.treeSelectedPaths(); !slices.Equal(paths, []string{dir}) {
				t.Fatalf("selected = %v, want the folder", paths)
			}

			// Slow clicks toggle each time, as before.
			for i, want := range []bool{false, true} {
				if got := clickTreeRow(t, w, tt, "dir", dir, 0, 1); got[0] != want {
					t.Fatalf("slow click %d open = %v, want %v", i+1, got[0], want)
				}
			}

			// Clicks with a modifier only change the selection.
			for _, mods := range []ui.Modifiers{modFor(goos), ui.Shift} {
				if got := clickTreeRow(t, w, tt, "dir", dir, mods, 5); slices.Contains(got, false) {
					t.Fatalf("clicks with %v toggled the folder: %v", mods, got)
				}
			}
			if w.tree.edit != nil {
				t.Fatal("clicks with modifiers started an edit")
			}
		})
	}
}

func TestFileTreeQuickClicksBeforeFrame(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"dir/nested.txt": "n"})
	dir := filepath.Join(root, "dir")
	w.updateFn = func(func()) {}
	// Input sent while a frame builds waits for the next one, as when a slow
	// frame gets several clicks at once.
	var events func()
	tt := ui.NewTester(func(c *ui.Context) {
		w.services = c.Services()
		if send := events; send != nil {
			events = nil
			send()
		}
		w.filesView(c, theme.Apply(c, theme.ModeLight))
	}, 320, 480)
	tt.Frame()
	r, ok := tt.Find("dir")
	if !ok {
		t.Fatal("folder row not found")
	}
	x, y := r.X+r.W/2, r.Y+r.H/2
	tt.Move(x, y)
	for i, tc := range []struct {
		clicks int
		open   bool
	}{{2, true}, {3, true}, {4, false}, {1, true}} {
		tt.Advance(time.Second)
		events = func() {
			for range tc.clicks {
				tt.ClickAt(x, y)
			}
		}
		tt.Frame()
		tt.Frame()
		if got := w.tree.state.Open.Has(dir); got != tc.open {
			t.Fatalf("step %d: %d clicks in one frame open = %v, want %v", i+1, tc.clicks, got, tc.open)
		}
	}
}

func TestFileTreeQuickPressDragOrLeaveKeepsFolder(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"dir/nested.txt": "n", "other/x.txt": "x"})
	dir, other := filepath.Join(root, "dir"), filepath.Join(root, "other")
	tt, _ := newFileTreeTester(t, w)
	clickTreeRow(t, w, tt, "other", other, 0, 1)
	clickTreeRow(t, w, tt, "dir", dir, 0, 2)
	r, ok := tt.Find("dir")
	if !ok {
		t.Fatal("folder row not found")
	}
	x, y := r.X+r.W/2, r.Y+r.H/2

	// The third press starts a drag that ends on the same row.
	tt.Press(x, y)
	tt.Move(x+20, y)
	tt.Move(x, y)
	tt.Release(x, y)
	tt.Frame()
	if !w.tree.state.Open.Has(dir) {
		t.Fatal("a drag onto its own row toggled the folder")
	}

	// The third press leaves the row before it lets go.
	clickTreeRow(t, w, tt, "dir", dir, 0, 1)
	clickTreeRow(t, w, tt, "dir", dir, 0, 2)
	if !w.tree.state.Open.Has(dir) {
		t.Fatal("double click left the folder closed")
	}
	tt.Press(x, y)
	tt.Release(x, y+1000)
	tt.Frame()
	if !w.tree.state.Open.Has(dir) {
		t.Fatal("a press let go outside the row toggled the folder")
	}
}

func TestFileTreeQuickClicksKeepFileBehavior(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"a.txt": "a"})
	path := filepath.Join(root, "a.txt")
	tt, _ := newFileTreeTester(t, w)
	if err := tt.Click("a.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tab := w.activeTab(); tab == nil || tab.path != path || !tab.preview {
		t.Fatalf("single click tab = %+v, want a preview", tab)
	}
	if err := tt.Click("a.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tab := w.activeTab()
	if tab == nil || tab.path != path || tab.preview {
		t.Fatalf("double click tab = %+v, want it pinned", tab)
	}
	// Later clicks of the run open nothing: the closed tab stays closed.
	w.closeTabs([]int{tab.id})
	for range 3 {
		if err := tt.Click("a.txt"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if len(w.tabs) != 0 {
		t.Fatalf("later quick clicks opened %d tabs", len(w.tabs))
	}
}

func TestFileTreeQuickClicksToggleWorkspaceRoot(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			base := evalTempDir(t)
			dirA, dirB := filepath.Join(base, "alpha"), filepath.Join(base, "beta")
			for _, d := range []string{dirA, dirB} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			ws, _, err := workspace.OpenMulti(workspace.MultiOptions{Folders: []workspace.FolderSpec{{Path: dirA}, {Path: dirB}}}, workspace.Options{})
			if err != nil {
				t.Fatal(err)
			}
			w := newTestWorkbench(t, goos)
			t.Cleanup(func() { _ = ws.Close() })
			w.ws = ws
			w.tree.reset()
			for _, d := range []string{dirA, dirB} {
				entries, err := ws.List(d)
				if err != nil {
					t.Fatal(err)
				}
				w.tree.setEntries(d, entries)
			}
			tt, _ := newFileTreeTester(t, w)
			got := clickTreeRow(t, w, tt, "alpha", dirA, 0, 6)
			if want := []bool{true, true, false, true, false, true}; !slices.Equal(got, want) {
				t.Fatalf("quick clicks open = %v, want %v", got, want)
			}
		})
	}
}

func TestFileTreeMenuFitsWithoutScrolling(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	root := attachTestWorkspace(t, w, map[string]string{"dir/a.txt": "a", "b.txt": "b"})
	tt, _ := newFileTreeTester(t, w)
	for name, entries := range map[string][]menuEntry{
		"folder": w.treeRowMenuEntries(filepath.Join(root, "dir")),
		"file":   w.treeRowMenuEntries(filepath.Join(root, "b.txt")),
		"root":   w.treeRootMenuEntries(root),
		"multi":  w.treeMultiRootMenuEntries(root),
	} {
		if h := menuContentHeight(entries); h > theme.MenuMaxHeight {
			t.Errorf("%s menu is %v tall, over %v", name, h, theme.MenuMaxHeight)
		}
		openIn, ok := findMenuEntry(entries, locales.MenuOpenIn())
		if !ok || len(openIn.Sub) != 2 {
			t.Errorf("%s menu Open In = %+v, want the file manager and the terminal", name, openIn)
		}
	}

	// The keys reach the items of the submenus, for all the entries chosen.
	w.tree.selectVisible([]string{filepath.Join(root, "dir"), filepath.Join(root, "b.txt")}, filepath.Join(root, "b.txt"))
	if err := tt.RightClick("b.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for i := 0; w.menu.entries[max(w.menu.hi, 0)].Label != locales.ActionCopyPath(); i++ {
		if i > len(w.menu.entries) {
			t.Fatal("the keys did not reach Copy Path")
		}
		tt.Key(0, ui.KeyDown)
		tt.Frame()
	}
	for _, key := range []ui.Key{ui.KeyRight, ui.KeyDown, ui.KeyEnter} {
		tt.Key(0, key)
		tt.Frame()
	}
	if got := w.services.ReadClipboard(); got != "dir\nb.txt" {
		t.Fatalf("Copy Path submenu wrote %q", got)
	}
}

func TestFileTreeRootFoldsOnClick(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"dir/nested.txt": "n", "z.txt": "z"})
	tt, _ := newFileTreeTester(t, w)
	name := w.projectName()
	click := func(n int) []bool {
		t.Helper()
		tt.Advance(time.Second)
		var closed []bool
		for range n {
			if err := tt.Click(name); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			closed = append(closed, w.tree.rootClosed)
		}
		return closed
	}

	w.tree.selectOnly(filepath.Join(root, "z.txt"))
	if got := click(1); !got[0] || w.tree.state.Rows() != 0 {
		t.Fatalf("click left the root open with %d rows", w.tree.state.Rows())
	}
	if paths := w.treeSelectedPaths(); len(paths) != 0 {
		t.Fatalf("selected = %v, want the root alone", paths)
	}
	if got := click(1); got[0] || w.tree.state.Rows() != 2 {
		t.Fatalf("second click left the root closed with %d rows", w.tree.state.Rows())
	}
	// A double click leaves the root as one click does.
	if got := click(2); !slices.Equal(got, []bool{true, true}) {
		t.Fatalf("double click closed = %v, want it to stay closed", got)
	}

	// Creating an entry opens the root for its input.
	w.startCreateAt(root, false)
	tt.Frame()
	if w.tree.rootClosed || w.tree.state.Rows() != 3 {
		t.Fatalf("creating a file: closed = %v, rows = %d", w.tree.rootClosed, w.tree.state.Rows())
	}
}

func TestRevealActiveFileOpensRoot(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"dir/nested.txt": "n", "z.txt": "z"})
	tt, updates := newFileTreeTester(t, w)
	if w.activeTreeFile() != "" {
		t.Fatal("no tab is open, yet there is a file to reveal")
	}
	outside := makeEditorTab(900, filepath.Join(t.TempDir(), "other.txt"), "o")
	w.tabs = append(w.tabs, outside)
	w.active = outside.id
	if got := w.activeTreeFile(); got != "" {
		t.Fatalf("file outside the workspace = %q, want none", got)
	}

	path := filepath.Join(root, "dir", "nested.txt")
	w.openFile(path, false)
	w.tree.toggleRoot()
	w.revealActiveFile()
	tt.Frame()
	drainFileTreeUpdates(t, updates, tt, func() bool {
		return slices.Equal(w.treeSelectedPaths(), []string{path})
	}, "the active file to be selected")
	if w.tree.rootClosed {
		t.Fatal("revealing a file left the root closed")
	}

	// Folding the root cancels a reveal still waiting for its row.
	w.revealPath(filepath.Join(root, "dir", "missing.txt"))
	w.tree.toggleRoot()
	if w.tree.reveal != "" || !w.tree.rootClosed {
		t.Fatalf("reveal = %q, closed = %v after folding", w.tree.reveal, w.tree.rootClosed)
	}
}
