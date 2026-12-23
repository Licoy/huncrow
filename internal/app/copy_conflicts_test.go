package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// moveTrasher stands in for the system trash: it moves entries into a folder.
type moveTrasher string

func (d moveTrasher) Trash(path string) error {
	return os.Rename(path, filepath.Join(string(d), filepath.Base(path)))
}

// conflictFixture opens a workspace of files whose trash is a folder, with a
// folder outside it holding the files to paste.
func conflictFixture(t *testing.T, files, outsideFiles map[string]string) (w *Workbench, root, outside, trash string) {
	t.Helper()
	w = newTestWorkbench(t, "")
	root = attachTestWorkspace(t, w, files)
	outside, trash = t.TempDir(), t.TempDir()
	for name, body := range outsideFiles {
		path := filepath.Join(outside, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := workspace.Open(root, workspace.Options{Trasher: moveTrasher(trash)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	w.ws = ws
	return w, root, outside, trash
}

func pasteFiles(t *testing.T, w *Workbench, tt *ui.Tester, dir string, paths ...string) {
	t.Helper()
	data, err := treeClipboardData(paths)
	if err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(data)
	w.pasteTreeInto(dir)
}

func wantFiles(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	for name, body := range want {
		if got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name))); err != nil || string(got) != body {
			t.Errorf("%s = %q, %v, want %q", name, got, err, body)
		}
	}
}

func clickButton(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %q: %v", label, err)
	}
	tt.Frame()
}

func TestCopyConflictCancelHasFocus(t *testing.T) {
	w, root, outside, trash := conflictFixture(t, map[string]string{"a.txt": "old a", "b.txt": "old b"},
		map[string]string{"a.txt": "new a", "b.txt": "new b"})
	tt, updates := newFileTreeTester(t, w)
	a, b := filepath.Join(outside, "a.txt"), filepath.Join(outside, "b.txt")
	asked := func() bool { return w.copyAsk != nil }

	for name, dismiss := range map[string]func(){
		"Enter": func() { tt.Key(0, ui.KeyEnter) },
		// Enter cancels for the second question too, whichever button
		// answered the first.
		"Enter after Replace": func() { clickButton(t, tt, locales.CopyConflictReplace()); tt.Key(0, ui.KeyEnter) },
		"Escape":              func() { tt.Key(0, ui.KeyEscape) },
		"another folder":      func() { w.wsGen++ },
	} {
		pasteFiles(t, w, tt, root, a, b)
		drainFileTreeUpdates(t, updates, tt, asked, "question")
		if len(w.tree.changing) != 0 {
			t.Fatalf("%s: paths stay reserved while asking: %v", name, w.tree.changing)
		}
		if !w.hasModalDialog() {
			t.Fatalf("%s: shortcuts of the window stay active while asking", name)
		}
		dismiss()
		tt.Frame()
		if w.copyAsk != nil {
			t.Fatalf("%s left the question open", name)
		}
	}
	wantFiles(t, root, map[string]string{"a.txt": "old a", "b.txt": "old b"})
	for _, dir := range []string{root, trash} {
		if entries, _ := os.ReadDir(dir); dir == root && len(entries) != 2 || dir == trash && len(entries) != 0 {
			t.Fatalf("%s holds %v after canceling", dir, entries)
		}
	}
}

func TestCopyConflictApplyToRest(t *testing.T) {
	// box holds the source of the box pasted, so it cannot be replaced.
	w, root, outside, trash := conflictFixture(t,
		map[string]string{"a.txt": "old a", "b.txt": "old b", "c.txt": "old c", "box/box/x.txt": "x"},
		map[string]string{"a.txt": "new a", "b.txt": "new b", "c.txt": "new c", "free.txt": "free"})
	tt, updates := newFileTreeTester(t, w)
	pasteFiles(t, w, tt, root, filepath.Join(outside, "a.txt"), filepath.Join(outside, "b.txt"),
		filepath.Join(root, "box", "box"), filepath.Join(outside, "c.txt"), filepath.Join(outside, "free.txt"))
	drainFileTreeUpdates(t, updates, tt, func() bool { return w.copyAsk != nil }, "question")

	if !tt.HasText(locales.CopyConflictPosition(1, 4)) || !tt.HasText(locales.CopyConflictApplyRest(3)) {
		t.Fatalf("first question shows %v", tt.Texts())
	}
	clickButton(t, tt, locales.CopyConflictSkip())
	clickButton(t, tt, locales.CopyConflictApplyRest(2))
	clickButton(t, tt, locales.CopyConflictReplace())
	if w.copyAsk == nil || !tt.HasText(locales.CopyConflictPosition(3, 4)) || !tt.HasText(locales.CopyConflictBlocked()) {
		t.Fatalf("the folder that cannot be replaced is not asked about: %v", tt.Texts())
	}
	if err := tt.Click(locales.CopyConflictReplace()); err == nil {
		t.Fatal("the question offers to replace what cannot be")
	}
	clickButton(t, tt, locales.CopyConflictKeepBoth())
	drainFileTreeUpdates(t, updates, tt, func() bool { return w.copyAsk == nil && len(w.tree.changing) == 0 }, "copy")
	wantFiles(t, root, map[string]string{
		"a.txt": "old a", "b.txt": "new b", "c.txt": "new c", "free.txt": "free", "box/box/x.txt": "x", "box copy/x.txt": "x",
	})
	wantFiles(t, trash, map[string]string{"b.txt": "old b", "c.txt": "old c"})
	if len(w.toasts) != 0 {
		t.Fatalf("toasts = %+v", w.toasts)
	}
}

func TestCopyConflictReplaceKeepsUnsavedChanges(t *testing.T) {
	w, root, outside, trash := conflictFixture(t, map[string]string{"dir/dirty.txt": "old", "dir/clean.txt": "old"},
		map[string]string{"dir/dirty.txt": "new", "dir/clean.txt": "new"})
	w.set.FilesAutoSave = autoSaveAfterDelay
	tt, updates := newFileTreeTester(t, w)
	open := func(name string) *docTab {
		tab := w.openFile(filepath.Join(root, "dir", name), false)
		drainFileTreeUpdates(t, updates, tt, func() bool { return tab.kind == kindText }, "open "+name)
		return tab
	}
	clean, dirty := open("clean.txt"), open("dirty.txt")
	dirty.st.Insert("mine ")
	if !dirty.dirty() || !w.canAutoSave(dirty) {
		t.Fatal("fixture is not an unsaved tab")
	}

	pasteFiles(t, w, tt, root, filepath.Join(outside, "dir"))
	drainFileTreeUpdates(t, updates, tt, func() bool { return w.copyAsk != nil }, "question")
	if !tt.HasText(locales.CopyConflictFolderHint()) || !tt.HasText(locales.CopyConflictUnsaved()) {
		t.Fatalf("question shows %v", tt.Texts())
	}
	if w.canAutoSave(dirty) {
		t.Fatal("auto save writes the file the user is asked about")
	}
	before := dirty.st.Buffer.String()
	clickButton(t, tt, locales.CopyConflictReplace())
	drainFileTreeUpdates(t, updates, tt, func() bool {
		return len(w.tree.changing) == 0 && dirty.conflict && clean.st != nil && clean.st.Buffer.String() == "new"
	}, "replace")
	if got := dirty.st.Buffer.String(); got != before || !dirty.dirty() {
		t.Fatalf("unsaved text = %q, want %q kept", got, before)
	}
	wantFiles(t, root, map[string]string{"dir/dirty.txt": "new", "dir/clean.txt": "new"})
	wantFiles(t, trash, map[string]string{"dir/dirty.txt": "old", "dir/clean.txt": "old"})
}

func TestCopyConflictOnDrop(t *testing.T) {
	w, root, _, trash := conflictFixture(t, map[string]string{"a.txt": "top", "dir/a.txt": "inner"}, nil)
	tt, updates := newFileTreeTester(t, w)
	source, dir := filepath.Join(root, "a.txt"), filepath.Join(root, "dir")

	w.dropOn(treeDrag{source}, dir, true)
	drainFileTreeUpdates(t, updates, tt, func() bool { return w.copyAsk != nil }, "question")
	// The existing file changes before the answer: nothing is overwritten.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("edited since"), 0o644); err != nil {
		t.Fatal(err)
	}
	clickButton(t, tt, locales.CopyConflictReplace())
	drainFileTreeUpdates(t, updates, tt, func() bool { return len(w.toasts) > 0 && len(w.tree.changing) == 0 }, "failure")
	if !hasToastContaining(w, locales.ErrorTargetChanged()) {
		t.Fatalf("toasts = %+v", w.toasts)
	}
	wantFiles(t, dir, map[string]string{"a.txt": "edited since"})

	w.dropOn(treeDrag{source}, dir, true)
	drainFileTreeUpdates(t, updates, tt, func() bool { return w.copyAsk != nil }, "second question")
	clickButton(t, tt, locales.CopyConflictReplace())
	drainFileTreeUpdates(t, updates, tt, func() bool { return len(w.tree.changing) == 0 }, "replace")
	wantFiles(t, dir, map[string]string{"a.txt": "top"})
	wantFiles(t, root, map[string]string{"a.txt": "top"})
	wantFiles(t, trash, map[string]string{"a.txt": "edited since"})

	// A copy into the entry's own folder is a duplicate, without a question.
	w.dropOn(treeDrag{source}, root, true)
	drainFileTreeUpdates(t, updates, tt, func() bool { return len(w.tree.changing) == 0 }, "duplicate")
	wantFiles(t, root, map[string]string{"a.txt": "top", "a copy.txt": "top"})
	if w.copyAsk != nil {
		t.Fatal("a duplicate asked a question")
	}
}
