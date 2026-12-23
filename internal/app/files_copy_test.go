package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func newFileTreeTester(t *testing.T, w *Workbench) (*ui.Tester, <-chan func()) {
	t.Helper()
	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }
	tt := ui.NewTester(func(c *ui.Context) {
		w.services = c.Services()
		p := theme.Apply(c, theme.ModeLight)
		w.filesView(c, p)
		w.contextMenuView(c, p)
		w.copyConflictDialog(c, p)
	}, 320, 480)
	tt.Frame()
	return tt, updates
}

func drainFileTreeUpdates(t *testing.T, updates <-chan func(), tt *ui.Tester, cond func() bool, desc string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case fn := <-updates:
			fn()
			if tt != nil {
				tt.Frame()
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", desc)
		}
	}
	for {
		select {
		case fn := <-updates:
			fn()
			if tt != nil {
				tt.Frame()
			}
		default:
			return
		}
	}
}

func TestFileTreeMultiSelectAndShiftKeyboardNavigation(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{
		"dir/nested.txt": "nested",
		"a.txt":          "a",
		"b.txt":          "b",
		"c.txt":          "c",
		"d.txt":          "d",
	})
	dirPath := filepath.Join(root, "dir")
	nestedPath := filepath.Join(dirPath, "nested.txt")
	aPath := filepath.Join(root, "a.txt")
	bPath := filepath.Join(root, "b.txt")
	cPath := filepath.Join(root, "c.txt")
	dPath := filepath.Join(root, "d.txt")

	dirEntries, err := w.ws.List(dirPath)
	if err != nil {
		t.Fatal(err)
	}
	w.tree.setEntries(dirPath, dirEntries)
	w.tree.state.Open.Add(dirPath)

	tt, _ := newFileTreeTester(t, w)
	click := func(label string, mods ui.Modifiers) {
		t.Helper()
		if err := tt.ClickWith(mods, label); err != nil {
			t.Fatalf("click %q (%v): %v", label, mods, err)
		}
		tt.Frame()
	}

	// 1. Plain click single-selects and opens preview tab.
	click("a.txt", 0)
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath}) {
		t.Fatalf("plain click selected = %v, want [%s]", got, aPath)
	}
	preview := w.activeTab()
	if preview == nil || preview.path != aPath || !preview.preview {
		t.Fatalf("plain click tab = %+v, want preview of %s", preview, aPath)
	}

	// 2. Mod+click toggles selection without opening the clicked file.
	click("c.txt", ui.Cmd)
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath, cPath}) {
		t.Fatalf("Mod+click selected = %v, want [%s %s]", got, aPath, cPath)
	}
	if w.activeTab() != preview {
		t.Fatalf("Mod+click unexpectedly changed active tab to %+v", w.activeTab())
	}

	// 3. Mod+click again removes c.txt from selection.
	click("c.txt", ui.Cmd)
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath}) {
		t.Fatalf("Mod+click toggle-off selected = %v, want [%s]", got, aPath)
	}

	// 4. Mod+click on the sole selected item leaves no active selection.
	click("a.txt", ui.Cmd)
	if got := w.treeSelectedPaths(); len(got) != 0 || w.selectedPath() != "" {
		t.Fatalf("Mod+click deselect all = paths:%v selectedPath:%q, want empty", got, w.selectedPath())
	}

	// 5. Shift+click selects contiguous visible range from anchor.
	tt.Advance(time.Second)
	click("a.txt", 0)
	click("d.txt", ui.Shift)
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath, bPath, cPath, dPath}) {
		t.Fatalf("Shift+click range = %v, want [a..d]", got)
	}
	click("b.txt", ui.Shift)
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath, bPath}) {
		t.Fatalf("Shift+click shrink = %v, want [a b]", got)
	}

	// 6. Shift+Down / Shift+Up sequentially expand, shrink, and cross the anchor.
	tt.Advance(time.Second)
	click("a.txt", 0)
	tt.Key(ui.Shift, ui.KeyDown)
	tt.Frame()
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath, bPath}) {
		t.Fatalf("first Shift+Down = %v, want [a b]", got)
	}
	tt.Key(ui.Shift, ui.KeyDown)
	tt.Frame()
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath, bPath, cPath}) {
		t.Fatalf("second Shift+Down = %v, want [a b c]", got)
	}
	tt.Key(ui.Shift, ui.KeyUp)
	tt.Frame()
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath, bPath}) {
		t.Fatalf("Shift+Up shrink = %v, want [a b]", got)
	}
	tt.Key(ui.Shift, ui.KeyUp)
	tt.Frame()
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath}) {
		t.Fatalf("Shift+Up back to anchor = %v, want [a]", got)
	}
	tt.Key(ui.Shift, ui.KeyUp)
	tt.Frame()
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{nestedPath, aPath}) {
		t.Fatalf("Shift+Up across anchor = %v, want [dir/nested.txt a.txt]", got)
	}

	// 7. Plain Down / Up return to single-selection movement.
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath}) {
		t.Fatalf("plain Down = %v, want [a.txt]", got)
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{nestedPath}) {
		t.Fatalf("plain Up = %v, want [dir/nested.txt]", got)
	}

	// 8. Enter key still triggers tree's Enter action (rename on darwin, open elsewhere).
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	enterAction := "tree.open"
	if w.goos == "darwin" {
		enterAction = "tree.rename"
	}
	enterRan := false
	w.cmds[enterAction] = func() { enterRan = true }
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !enterRan {
		t.Fatalf("Enter on focused tree did not run %q", enterAction)
	}

	// 9. Collapsing a folder prunes hidden descendants from multi-selection.
	tt.Advance(time.Second)
	click("nested.txt", 0)
	click("b.txt", ui.Cmd)
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{nestedPath, bPath}) {
		t.Fatalf("before collapse selected = %v, want [nested b]", got)
	}
	w.tree.state.Open.Remove(dirPath)
	tt.Frame()
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{bPath}) {
		t.Fatalf("after collapse selected = %v, want [b.txt] only", got)
	}
	if w.tree.selection.Has(nestedPath) {
		t.Fatal("collapsed descendant remained in tree selection set")
	}
}

func TestFileTreeContextMenuSelectionAndAnchor(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{
		"a.txt": "a",
		"b.txt": "b",
		"c.txt": "c",
		"d.txt": "d",
	})
	aPath := filepath.Join(root, "a.txt")
	bPath := filepath.Join(root, "b.txt")
	cPath := filepath.Join(root, "c.txt")
	dPath := filepath.Join(root, "d.txt")

	tt, _ := newFileTreeTester(t, w)
	if err := tt.ClickWith(0, "a.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ClickWith(ui.Shift, "b.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Right-clicking an item already inside the selection opens the context menu
	// and keeps the multi-selection intact.
	if err := tt.RightClick("a.txt"); err != nil {
		t.Fatalf("right-click selected a.txt: %v", err)
	}
	tt.Frame()
	if !w.menu.ctx {
		t.Fatal("right-click on a.txt did not open context menu")
	}
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath, bPath}) {
		t.Fatalf("right-click inside selection = %v, want [a b]", got)
	}
	w.closePopupMenu()
	tt.Frame()
	multiMenu := w.treeRowMenuEntries(aPath)
	copyEntry, ok := findMenuEntry(multiMenu, locales.ActionCopy())
	if !ok || copyEntry.Disabled {
		t.Fatalf("multi-select row menu Copy = %+v (found=%v), want enabled", copyEntry, ok)
	}
	pasteEntry, ok := findMenuEntry(multiMenu, locales.ActionPaste())
	if !ok || !pasteEntry.Disabled {
		t.Fatalf("multi-select row menu Paste = %+v (found=%v), want disabled when clipboard empty", pasteEntry, ok)
	}
	renameEntry, ok := findMenuEntry(multiMenu, locales.ActionRename())
	if !ok || !renameEntry.Disabled {
		t.Fatalf("multi-select row menu Rename = %+v (found=%v), want disabled", renameEntry, ok)
	}

	// Right-clicking an unselected item opens the context menu and switches to
	// single-selecting that item.
	if err := tt.RightClick("c.txt"); err != nil {
		t.Fatalf("right-click unselected c.txt: %v", err)
	}
	tt.Frame()
	if !w.menu.ctx {
		t.Fatal("right-click on c.txt did not open context menu")
	}
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{cPath}) {
		t.Fatalf("right-click unselected item = %v, want [c.txt]", got)
	}
	w.closePopupMenu()
	tt.Frame()
	singleMenu := w.treeRowMenuEntries(cPath)
	if renameSingle, ok := findMenuEntry(singleMenu, locales.ActionRename()); !ok || renameSingle.Disabled {
		t.Fatalf("single-select row menu Rename = %+v (found=%v), want enabled", renameSingle, ok)
	}

	// Shift+Down after right-clicking unselected c.txt uses c.txt as the anchor,
	// not the earlier a.txt anchor.
	tt.Key(ui.Shift, ui.KeyDown)
	tt.Frame()
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{cPath, dPath}) {
		t.Fatalf("Shift+Down after right-click unselected = %v, want [c d]", got)
	}
	tt.Key(ui.Shift, ui.KeyUp)
	tt.Frame()
	tt.Key(ui.Shift, ui.KeyUp)
	tt.Frame()
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{bPath, cPath}) {
		t.Fatalf("Shift+Up crossing right-click anchor = %v, want [b c]", got)
	}

	// Shift+Click after right-clicking unselected a.txt also anchors at a.txt.
	if err := tt.RightClick("a.txt"); err != nil {
		t.Fatalf("right-click unselected a.txt: %v", err)
	}
	tt.Frame()
	w.closePopupMenu()
	tt.Frame()
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath}) {
		t.Fatalf("right-click unselected a.txt = %v, want [a.txt]", got)
	}
	if err := tt.ClickWith(ui.Shift, "c.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := w.treeSelectedPaths(); !slices.Equal(got, []string{aPath, bPath, cPath}) {
		t.Fatalf("Shift+Click after right-click unselected = %v, want [a b c]", got)
	}
}

func TestFileTreeCopyPasteLocalAndConflicts(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{
		"a.txt":            "alpha",
		"b.txt":            "beta",
		"src/inner.txt":    "inside",
		"src/sub/deep.txt": "deep",
		"dest/keep.txt":    "keep",
	})
	aPath := filepath.Join(root, "a.txt")
	bPath := filepath.Join(root, "b.txt")
	srcDir := filepath.Join(root, "src")
	innerPath := filepath.Join(srcDir, "inner.txt")
	destDir := filepath.Join(root, "dest")
	destKeep := filepath.Join(destDir, "keep.txt")

	tt, updates := newFileTreeTester(t, w)

	// Empty clipboard: paste is disabled and a safe no-op.
	if w.canPasteTree() {
		t.Fatal("canPasteTree = true before copying anything")
	}
	w.pasteTree()

	// 1. Copy single file and paste onto a directory -> copies into directory.
	if !w.copyTreePaths([]string{aPath}) {
		t.Fatal("copyTreePaths(a.txt) failed")
	}
	if !w.canPasteTree() {
		t.Fatal("canPasteTree = false after copying a.txt")
	}
	if got := w.resolvePasteDir(destDir); got != destDir {
		t.Fatalf("resolvePasteDir(dir) = %q, want %q", got, destDir)
	}
	if got := w.resolvePasteDir(destKeep); got != destDir {
		t.Fatalf("resolvePasteDir(file) = %q, want %q", got, destDir)
	}
	if got := w.resolvePasteDir(""); got != root {
		t.Fatalf("resolvePasteDir(\"\") = %q, want %q", got, root)
	}

	w.pasteTreeInto(w.resolvePasteDir(destDir))
	copiedInDest := filepath.Join(destDir, "a.txt")
	drainFileTreeUpdates(t, updates, tt, func() bool {
		_, err := os.Stat(copiedInDest)
		return err == nil && len(w.tree.changing) == 0 && w.tree.loaded(destDir)
	}, "paste a.txt into dest")
	data, err := os.ReadFile(copiedInDest)
	if err != nil || string(data) != "alpha" {
		t.Fatalf("copied dest/a.txt = %q, %v", string(data), err)
	}

	// 2. Paste onto a regular file in the same directory generates conflict-free copy names
	//    and preserves clipboard for repeated pastes.
	w.pasteTreeInto(w.resolvePasteDir(aPath))
	copy1 := filepath.Join(root, "a copy.txt")
	drainFileTreeUpdates(t, updates, tt, func() bool {
		_, err := os.Stat(copy1)
		return err == nil && len(w.tree.changing) == 0 && w.tree.reveal == ""
	}, "same-dir paste 1")
	w.pasteTreeInto(w.resolvePasteDir(aPath))
	copy2 := filepath.Join(root, "a copy 2.txt")
	drainFileTreeUpdates(t, updates, tt, func() bool {
		_, err := os.Stat(copy2)
		return err == nil && len(w.tree.changing) == 0 && w.tree.reveal == ""
	}, "same-dir paste 2")
	for _, p := range []string{copy1, copy2} {
		got, err := os.ReadFile(p)
		if err != nil || string(got) != "alpha" {
			t.Fatalf("conflict copy %s = %q, %v", p, string(got), err)
		}
	}

	// 3. Multi-selection containing both a directory and its child deduplicates the child
	//    and recursively copies the directory alongside sibling files.
	if !w.copyTreePaths([]string{srcDir, innerPath, bPath}) {
		t.Fatal("copyTreePaths(multi) failed")
	}
	if got := clipboardFilesOf(t, tt); !slices.Equal(got, []string{srcDir, bPath}) {
		t.Fatalf("normalized clipboard = %v, want [%s %s]", got, srcDir, bPath)
	}
	if got, want := tt.Clipboard(), srcDir+"\n"+bPath; got != want {
		t.Fatalf("clipboard text = %q, want %q", got, want)
	}
	w.pasteTreeInto(destDir)
	drainFileTreeUpdates(t, updates, tt, func() bool {
		_, err1 := os.Stat(filepath.Join(destDir, "src", "sub", "deep.txt"))
		_, err2 := os.Stat(filepath.Join(destDir, "b.txt"))
		return err1 == nil && err2 == nil && len(w.tree.changing) == 0
	}, "multi paste into dest")
	if _, err := os.Stat(filepath.Join(destDir, "inner.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("nested child was unexpectedly duplicated at top level of dest: %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(destDir, "src", "sub", "deep.txt")); err != nil || string(raw) != "deep" {
		t.Fatalf("copied nested file = %q, %v", string(raw), err)
	}

	// 4. Pasting a directory into itself surfaces a visible error toast (never silently swallowed).
	w.toasts = nil
	if !w.copyTreePaths([]string{srcDir}) {
		t.Fatal("copyTreePaths(srcDir) failed")
	}
	w.pasteTreeInto(srcDir)
	drainFileTreeUpdates(t, updates, tt, func() bool {
		return len(w.toasts) > 0 && len(w.tree.changing) == 0
	}, "into-self error toast")
	wantToast := locales.CopyFailed(locales.ErrorIntoSelf())
	if w.toasts[len(w.toasts)-1].Title != wantToast {
		t.Fatalf("into-self toast = %q, want %q", w.toasts[len(w.toasts)-1].Title, wantToast)
	}

	// 5. Files stay on the system clipboard across workspaces, as other
	//    windows and apps paste them.
	w.tree.forgetAll()
	if !w.canPasteTree() {
		t.Fatal("forgetAll dropped the files on the system clipboard")
	}
}

// clipboardFilesOf returns the local files on the tester's clipboard.
func clipboardFilesOf(t *testing.T, tt *ui.Tester) []string {
	t.Helper()
	files, err := tt.ClipboardData().Files()
	if err != nil {
		t.Fatalf("clipboard files: %v", err)
	}
	return files
}

func TestFileTreePasteFilesFromOtherApps(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{
		"dest/note.txt": "inside",
	})
	destDir := filepath.Join(root, "dest")
	outside := t.TempDir()
	notePath := filepath.Join(outside, "note.txt")
	if err := os.WriteFile(notePath, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(outside, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "folder", "child.txt"), []byte("child"), 0o600); err != nil {
		t.Fatal(err)
	}

	tt, updates := newFileTreeTester(t, w)

	// Text alone, such as a copied path, is nothing to paste.
	tt.SetClipboard(notePath)
	if w.canPasteTree() {
		t.Fatal("canPasteTree = true with only text on the clipboard")
	}

	// Files a file manager copied paste into the workspace.
	files, err := transfer.FileData(notePath, filepath.Join(outside, "folder"))
	if err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(files)
	if !w.canPasteTree() {
		t.Fatal("canPasteTree = false with files on the clipboard")
	}
	w.pasteTreeInto(destDir)
	drainFileTreeUpdates(t, updates, tt, func() bool { return w.copyAsk != nil }, "question about note.txt")
	if err := tt.Click(locales.CopyConflictKeepBoth()); err != nil {
		t.Fatal(err)
	}
	drainFileTreeUpdates(t, updates, tt, func() bool {
		_, err := os.Stat(filepath.Join(destDir, "folder", "child.txt"))
		return err == nil && len(w.tree.changing) == 0
	}, "paste files from another app")
	for path, want := range map[string]string{
		filepath.Join(destDir, "note.txt"):            "inside",
		filepath.Join(destDir, "note copy.txt"):       "outside",
		filepath.Join(destDir, "folder", "child.txt"): "child",
		notePath: "outside",
	} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v, want %q", path, got, err, want)
		}
	}
}

func TestFileTreeRootMenuCopyTwoPathsAndPaste(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{
		"a.txt": "alpha",
		"b.txt": "beta",
	})
	aPath := filepath.Join(root, "a.txt")
	bPath := filepath.Join(root, "b.txt")

	tt, updates := newFileTreeTester(t, w)

	rootMenu := w.treeRootMenuEntries(root)
	copyPathMenu, _ := findMenuEntry(rootMenu, locales.ActionCopyPath())
	copyPathEntry, ok := findMenuEntry(copyPathMenu.Sub, locales.MenuPathAbsolute())
	if !ok || copyPathEntry.Disabled {
		t.Fatalf("root menu Copy Path = %+v (found=%v), want enabled", copyPathEntry, ok)
	}
	copyRelEntry, ok := findMenuEntry(copyPathMenu.Sub, locales.MenuPathRelative())
	if !ok || copyRelEntry.Disabled {
		t.Fatalf("root menu Copy Relative Path = %+v (found=%v), want enabled", copyRelEntry, ok)
	}
	pasteEntry, ok := findMenuEntry(rootMenu, locales.ActionPaste())
	if !ok || !pasteEntry.Disabled {
		t.Fatalf("root menu Paste before copy = %+v (found=%v), want disabled", pasteEntry, ok)
	}

	copyPathEntry.Do()
	if got := w.services.ReadClipboard(); got != root {
		t.Fatalf("root Copy Path wrote %q, want %q", got, root)
	}
	copyRelEntry.Do()
	if got := w.services.ReadClipboard(); got != "." {
		t.Fatalf("root Copy Relative Path wrote %q, want %q", got, ".")
	}

	// Copy a file, then verify root menu Paste is enabled with shortcut text and pastes into root.
	if !w.copyTreePaths([]string{aPath}) {
		t.Fatal("copyTreePaths failed")
	}
	rootMenu = w.treeRootMenuEntries(root)
	pasteEntry, ok = findMenuEntry(rootMenu, locales.ActionPaste())
	if !ok || pasteEntry.Disabled || pasteEntry.Shortcut != w.shortcut(actionTreePaste).Text {
		t.Fatalf("root menu Paste after copy = %+v (found=%v), want enabled with shortcut %q", pasteEntry, ok, w.shortcut(actionTreePaste).Text)
	}
	pasteEntry.Do()
	copied := filepath.Join(root, "a copy.txt")
	drainFileTreeUpdates(t, updates, tt, func() bool {
		_, err := os.Stat(copied)
		return err == nil && len(w.tree.changing) == 0
	}, "root menu paste")

	// Multi-select Copy Path / Copy Relative Path writes newline-joined paths.
	w.tree.selectVisible([]string{aPath, bPath}, bPath)
	rowMenu := w.treeRowMenuEntries(aPath)
	rowCopyPath, _ := findMenuEntry(rowMenu, locales.ActionCopyPath())
	rowCopyAbs, _ := findMenuEntry(rowCopyPath.Sub, locales.MenuPathAbsolute())
	rowCopyAbs.Do()
	if got, want := w.services.ReadClipboard(), aPath+"\n"+bPath; got != want {
		t.Fatalf("multi Copy Path = %q, want %q", got, want)
	}
	rowCopyRel, _ := findMenuEntry(rowCopyPath.Sub, locales.MenuPathRelative())
	rowCopyRel.Do()
	if got, want := w.services.ReadClipboard(), "a.txt\nb.txt"; got != want {
		t.Fatalf("multi Copy Relative Path = %q, want %q", got, want)
	}
}

type fakeRemoteTreeCopyBackend struct {
	mu          sync.Mutex
	entries     map[string][]workspace.Entry
	copyCalls   int
	lastSrcs    []string
	lastDst     string
	lastCtxNil  bool
	copyErr     error
	copiedPaths []string
}

func (b *fakeRemoteTreeCopyBackend) List(_ context.Context, dir string) ([]workspace.Entry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.entries[dir]), nil
}
func (b *fakeRemoteTreeCopyBackend) CreateFile(context.Context, string) error     { return nil }
func (b *fakeRemoteTreeCopyBackend) CreateDir(context.Context, string) error      { return nil }
func (b *fakeRemoteTreeCopyBackend) Rename(context.Context, string, string) error { return nil }
func (b *fakeRemoteTreeCopyBackend) Move(context.Context, []string, string) ([]string, error) {
	return nil, nil
}
func (b *fakeRemoteTreeCopyBackend) Copy(ctx context.Context, srcs []string, dstDir string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.copyCalls++
	b.lastSrcs = slices.Clone(srcs)
	b.lastDst = dstDir
	b.lastCtxNil = ctx == nil
	if b.copyErr != nil {
		return nil, b.copyErr
	}
	return slices.Clone(b.copiedPaths), nil
}
func (b *fakeRemoteTreeCopyBackend) Trash(context.Context, []string) error { return nil }
func (b *fakeRemoteTreeCopyBackend) Readme(context.Context) string         { return "" }
func (b *fakeRemoteTreeCopyBackend) ReadFile(context.Context, string, workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	return workspace.FileReadResult{}, errors.ErrUnsupported
}
func (b *fakeRemoteTreeCopyBackend) StatFile(context.Context, string) (workspace.FileStat, error) {
	return workspace.FileStat{}, errors.ErrUnsupported
}
func (b *fakeRemoteTreeCopyBackend) StatBatch(context.Context, []string) (map[string]workspace.FileStat, error) {
	return nil, errors.ErrUnsupported
}
func (b *fakeRemoteTreeCopyBackend) CheckFile(context.Context, string, workspace.FileStamp) (workspace.FileCheckResult, error) {
	return workspace.FileCheckResult{}, errors.ErrUnsupported
}
func (b *fakeRemoteTreeCopyBackend) WriteFile(context.Context, string, []byte, *workspace.FileStamp, workspace.WriteFileOptions) (workspace.FileStamp, error) {
	return workspace.FileStamp{}, errors.ErrUnsupported
}
func (b *fakeRemoteTreeCopyBackend) Watch(context.Context, func([]workspace.Change)) error {
	return nil
}
func (b *fakeRemoteTreeCopyBackend) WatchDirs([]string) {}
func (b *fakeRemoteTreeCopyBackend) Close() error       { return nil }

func TestFileTreeCopyPasteAndRootPathsRemoteWorkspace(t *testing.T) {
	const remoteRoot = "/srv/proj"
	remoteFile := "/srv/proj/main.go"
	remoteDir := "/srv/proj/pkg"
	copiedFile := "/srv/proj/pkg/main.go"

	backend := &fakeRemoteTreeCopyBackend{
		entries: map[string][]workspace.Entry{
			remoteRoot: {
				{Name: "pkg", Path: remoteDir, IsDir: true},
				{Name: "main.go", Path: remoteFile},
			},
			remoteDir: {
				{Name: "main.go", Path: copiedFile},
			},
		},
		copiedPaths: []string{copiedFile},
	}
	ws, err := workspace.OpenRemote("ssh://dev"+remoteRoot, remoteRoot, fsutil.POSIXStyle(), backend, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	w := newTestWorkbench(t, "")
	w.ws = ws
	w.wsCtx, w.wsCancel = context.WithCancel(t.Context())
	t.Cleanup(w.wsCancel)
	w.tree.reset()
	w.tree.setEntries(remoteRoot, backend.entries[remoteRoot])

	tt, updates := newFileTreeTester(t, w)

	// Remote root menu provides both Copy Remote Path and Copy Relative Path plus Paste.
	rootMenu := w.treeRootMenuEntries(remoteRoot)
	copyPathMenu, _ := findMenuEntry(rootMenu, locales.ActionCopyRemotePath())
	copyRemote, ok := findMenuEntry(copyPathMenu.Sub, locales.MenuPathAbsolute())
	if !ok || copyRemote.Disabled {
		t.Fatalf("remote root menu missing Copy Remote Path: %+v", rootMenu)
	}
	copyRel, ok := findMenuEntry(copyPathMenu.Sub, locales.MenuPathRelative())
	if !ok || copyRel.Disabled {
		t.Fatalf("remote root menu missing Copy Relative Path: %+v", rootMenu)
	}
	copyRemote.Do()
	if got := w.services.ReadClipboard(); got != remoteRoot {
		t.Fatalf("remote root Copy Remote Path = %q, want %q", got, remoteRoot)
	}
	copyRel.Do()
	if got := w.services.ReadClipboard(); got != "." {
		t.Fatalf("remote root Copy Relative Path = %q, want %q", got, ".")
	}
	// A remote folder opens in a terminal alone, without a submenu.
	if _, ok := findMenuEntry(rootMenu, locales.MenuOpenIn()); ok {
		t.Fatal("remote root menu has a submenu of one item")
	}
	if term, ok := findMenuEntry(rootMenu, locales.ActionOpenInRemoteTerminal()); !ok || term.Do == nil {
		t.Fatalf("remote root menu missing the terminal: %+v", rootMenu)
	}

	// Copy & paste remote file into remote directory via backend.Copy(ctx, ...).
	if !w.copyTreePaths([]string{remoteFile}) {
		t.Fatal("copyTreePaths(remoteFile) failed")
	}
	w.pasteTreeInto(remoteDir)
	drainFileTreeUpdates(t, updates, tt, func() bool {
		backend.mu.Lock()
		calls := backend.copyCalls
		backend.mu.Unlock()
		return calls == 1 && len(w.tree.changing) == 0 && w.tree.loaded(remoteDir)
	}, "remote paste")
	backend.mu.Lock()
	gotSrcs, gotDst, gotCtxNil := slices.Clone(backend.lastSrcs), backend.lastDst, backend.lastCtxNil
	backend.mu.Unlock()
	if gotCtxNil || !slices.Equal(gotSrcs, []string{remoteFile}) || gotDst != remoteDir {
		t.Fatalf("remote backend Copy = (ctxNil=%v srcs=%v dst=%q), want (false [%s] %q)", gotCtxNil, gotSrcs, gotDst, remoteFile, remoteDir)
	}

	// Remote copy failure surfaces CopyFailed toast instead of being swallowed.
	backend.mu.Lock()
	backend.copyErr = workspace.ErrIntoSelf
	backend.mu.Unlock()
	w.toasts = nil
	w.pasteTreeInto(remoteDir)
	drainFileTreeUpdates(t, updates, tt, func() bool {
		return len(w.toasts) > 0 && len(w.tree.changing) == 0
	}, "remote copy error toast")
	if got, want := w.toasts[len(w.toasts)-1].Title, locales.CopyFailed(locales.ErrorIntoSelf()); got != want {
		t.Fatalf("remote copy failure toast = %q, want %q", got, want)
	}
	if got := tt.Clipboard(); got != remoteFile {
		t.Fatalf("remote copy clipboard text = %q, want %q", got, remoteFile)
	}

	// Local files copied in another app upload instead of copying remotely.
	local := filepath.Join(t.TempDir(), "local.txt")
	if err := os.WriteFile(local, []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	files, err := transfer.FileData(local)
	if err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(files)
	w.toasts = nil
	w.pasteTreeInto(remoteDir)
	drainFileTreeUpdates(t, updates, tt, func() bool { return len(w.toasts) > 0 }, "remote upload toast")
	if got := w.toasts[len(w.toasts)-1].Title; !strings.Contains(got, "local.txt") {
		t.Fatalf("remote upload toast = %q, want the uploaded file named", got)
	}
	backend.mu.Lock()
	calls := backend.copyCalls
	backend.mu.Unlock()
	if calls != 2 {
		t.Fatalf("remote backend Copy calls = %d, want 2 (upload must not copy remotely)", calls)
	}
}

func TestFileTreeCopyPasteShortcutScopeAndKeyRecorder(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{
		"a.txt": "alpha",
	})
	aPath := filepath.Join(root, "a.txt")

	tt, updates := newFileTreeTester(t, w)

	// 1. Focus file tree, select a.txt, press Mod+C -> copies to tree clipboard.
	if err := tt.ClickWith(0, "a.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if got := clipboardFilesOf(t, tt); !w.canPasteTree() || !slices.Equal(got, []string{aPath}) {
		t.Fatalf("Mod+C in focused tree clipboard = %v, want [%s]", got, aPath)
	}

	// 2. Click root row (clears child selection and keeps tree focused), press Mod+V -> pastes into root.
	if err := tt.ClickWith(0, w.projectName()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	copied := filepath.Join(root, "a copy.txt")
	drainFileTreeUpdates(t, updates, tt, func() bool {
		_, err := os.Stat(copied)
		return err == nil && len(w.tree.changing) == 0
	}, "Mod+V paste into workspace root")

	// 3. Inline rename input disables tree shortcuts so Mod+C/Mod+V remain text editing keys.
	tt.SetClipboard("")
	w.startRename(aPath)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if w.canPasteTree() {
		t.Fatal("Mod+C during inline rename unexpectedly triggered tree.copy")
	}
	w.tree.edit = nil
	w.tree.gen++
	tt.Frame()

	// 4. Editor and terminal scopes do not resolve Mod+C / Mod+V to tree.copy / tree.paste.
	modKey := keymap.Ctrl
	if w.goos == "darwin" {
		modKey = keymap.Meta
	}
	for _, code := range []string{"c", "v"} {
		k := keymap.Key{Mods: modKey, Code: code}
		if w.pressContext(k, true, false) {
			t.Fatalf("editor scope unexpectedly matched tree shortcut for %s", code)
		}
		if w.pressContext(k, false, true) {
			t.Fatalf("terminal scope unexpectedly matched tree shortcut for %s", code)
		}
		if w.keys.PassToApp(keymap.Chord{k}) {
			t.Fatalf("PassToApp unexpectedly true for Mod+%s", strings.ToUpper(code))
		}
	}

	// 5. Action table, command palette, and key recorder integration.
	if actionName(actionTreeCopy) != locales.ActionTreeCopy() || actionName(actionTreePaste) != locales.ActionTreePaste() {
		t.Fatalf("actionNames mismatch: copy=%q paste=%q", actionName(actionTreeCopy), actionName(actionTreePaste))
	}
	cmds := w.omniCommands()
	findCmd := func(id string) (omniCommand, bool) {
		for _, c := range cmds {
			if c.action == id {
				return c, true
			}
		}
		return omniCommand{}, false
	}
	if cmd, ok := findCmd(actionTreePaste); !ok || !cmd.disabled {
		t.Fatalf("omniCommand(tree.paste) with empty clipboard = %+v (found=%v), want disabled", cmd, ok)
	}

	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		action, cmdName, want string
		key                   ui.Key
	}{
		{actionTreeCopy, "copy", "mod+c", ui.KeyC},
		{actionTreePaste, "paste", "mod+v", ui.KeyV},
	} {
		d := &keyRecorderDialog{open: true, action: tc.action}
		d.handleEvent(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Super, Key: tc.key, Time: t0}, "darwin")
		if got := keymap.FormatConfig(d.chord, "darwin"); got != tc.want || d.err != "" {
			t.Fatalf("%s KeyDown: chord=%q err=%q, want %q", tc.action, got, d.err, tc.want)
		}
		d.clear()
		d.handleEvent(ui.InputEvent{Kind: ui.InputCommand, Text: tc.cmdName, Time: t0}, "darwin")
		if got := keymap.FormatConfig(d.chord, "darwin"); got != tc.want || d.err != "" {
			t.Fatalf("%s InputCommand(%s): chord=%q err=%q, want %q", tc.action, tc.cmdName, got, d.err, tc.want)
		}
	}
}
