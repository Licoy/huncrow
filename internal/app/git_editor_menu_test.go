package app

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/transfer"

	"github.com/Licoy/huncrow/locales"
)

func TestFileTreeMenuChecksPasteOnlyOnOpen(t *testing.T) {
	w := newTestWorkbench(t, "linux")
	root := attachTestWorkspace(t, w, map[string]string{"a.txt": "a"})
	tt, _ := newFileTreeTester(t, w)
	open := func() {
		t.Helper()
		if err := tt.RightClick("a.txt"); err != nil {
			t.Fatal(err)
		}
	}
	checkPaste := func(enabled bool) {
		t.Helper()
		entry, ok := findMenuEntry(resolvedMenuEntries(w.menu.entries), locales.ActionPaste())
		if !ok || entry.Disabled == enabled {
			t.Fatalf("Paste found=%t disabled=%t, want enabled=%t", ok, entry.Disabled, enabled)
		}
	}

	open()
	checkPaste(false)
	files, err := transfer.FileData(filepath.Join(root, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(files)
	tt.Frame()
	checkPaste(false)
	w.closePopupMenu()
	tt.Frame()
	open()
	checkPaste(true)
}

func TestFileTreeMenuRefreshesGitTrackingWhileOpen(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"a.txt": "a"})
	repo, real, _ := initTempGitAt(t, root, map[string]string{"a.txt": "a"})
	w.git.repo, w.git.wsRoot, w.git.real, w.git.sub, w.git.loaded = repo, root, real, ".", true
	tt, updates := newFileTreeTester(t, w)
	if err := tt.RightClick("a.txt"); err != nil {
		t.Fatal(err)
	}
	history := func() menuEntry {
		t.Helper()
		git, ok := findMenuEntry(resolvedMenuEntries(w.menu.entries), locales.GitMenu())
		if !ok {
			t.Fatal("missing Git menu")
		}
		entry, ok := findMenuEntry(git.Sub, locales.GitFileHistory())
		if !ok {
			t.Fatal("missing Git history action")
		}
		return entry
	}
	if entry := history(); !entry.Disabled || entry.Note != locales.GitLoading() {
		t.Fatalf("expected pending Git history, got disabled=%t note=%q", entry.Disabled, entry.Note)
	}
	drainFileTreeUpdates(t, updates, tt, func() bool { return w.git.treeTracking.known }, "Git tracking")
	if entry := history(); entry.Disabled {
		t.Fatalf("Git history still disabled after tracking resolved: %q", entry.Note)
	}
}
