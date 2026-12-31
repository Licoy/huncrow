package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/locales"
)

func reopenWorkbench(t *testing.T) (*Workbench, <-chan func()) {
	t.Helper()
	w := newTestWorkbench(t, "darwin")
	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }
	w.openWait = 0
	return w, updates
}

func TestReopenClosedTabHistory(t *testing.T) {
	w, updates := reopenWorkbench(t)
	files := map[string]string{}
	for n := range 22 {
		files[fmt.Sprintf("%d.txt", n)] = "text"
	}
	root := attachTestWorkspace(t, w, files)
	path := func(n int) string { return filepath.Join(root, fmt.Sprintf("%d.txt", n)) }
	for n := range len(files) {
		tab := w.openFile(path(n), false)
		pumpUpdatesUntil(t, updates, func() bool { return tab.kind == kindText })
	}
	w.closeTabs(w.tabIDs())
	if len(w.tabs) != 0 || len(w.nav.closed) != 20 || newTestWorkbench(t, "").canReopenClosedTab() {
		t.Fatal("expected 20 entries confined to the closing window")
	}
	for n := 21; n >= 2; n-- {
		w.run(actionTabReopenClosed)
		tab := w.activeTab()
		if tab == nil || tab.path != path(n) || tab.scope != w.ws || tab.preview {
			t.Fatalf("expected regular tab %d in reverse order, got %+v", n, tab)
		}
		pumpUpdatesUntil(t, updates, func() bool { return tab.kind == kindText })
	}
	w.run(actionTabReopenClosed)
	if len(w.tabs) != 20 || w.canReopenClosedTab() {
		t.Fatal("empty history reopened an evicted tab")
	}
}

func TestReopenClosedTabStandalone(t *testing.T) {
	w, updates := reopenWorkbench(t)
	check := func(enabled bool) {
		t.Helper()
		cmds := w.omniCommands()
		i := slices.IndexFunc(cmds, func(c omniCommand) bool { return c.action == actionTabReopenClosed })
		label := locales.ActionTabReopenClosed()
		custom, ok := findMenuEntry(w.appFileMenuEntries(true), label)
		native := findNativeItem(w.nativeFileMenuItems(), label)
		if i < 0 || cmds[i].disabled == enabled || cmds[i].name != label ||
			!ok || custom.Disabled == enabled || custom.Shortcut == "" ||
			native == nil || native.Disabled == enabled || native.Accelerator == "" ||
			w.nativeMenuState().canReopenTab != enabled {
			t.Fatalf("command and file menus should agree on enabled=%t", enabled)
		}
	}
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.newUntitledTab()
	tab := w.openExternalFile(path, false)
	pumpUpdatesUntil(t, updates, func() bool { return tab.kind == kindText })
	check(false)
	w.run("tab.close")
	check(true)
	item, _ := findMenuEntry(w.appFileMenuEntries(false), locales.ActionTabReopenClosed())
	item.Do()
	check(false)
	got := w.activeTab()
	if got == nil || got.access != standaloneDocument || got.scope != nil || got.path != path || !got.focusEditor {
		t.Fatalf("standalone file reopened with the wrong scope: %+v", got)
	}
	pumpUpdatesUntil(t, updates, func() bool { return got.kind == kindText })
	if got.st.Buffer.String() != "notes" {
		t.Fatal("standalone file contents changed")
	}
}

func TestReopenClosedTabDiscardAndCancel(t *testing.T) {
	w, updates := reopenWorkbench(t)
	root := attachTestWorkspace(t, w, map[string]string{"a.txt": "one\ntwo\nthree"})
	path := filepath.Join(root, "a.txt")
	tab := w.openFile(path, false)
	pumpUpdatesUntil(t, updates, func() bool { return tab.kind == kindText })
	tab.st.Insert("discard me")
	pos := editor.Pos{Line: 1, Col: 2}
	tab.st.GoTo(pos)
	tab.goScroll, tab.hasScroll = 42, true
	w.closeActive()
	req := w.confirm
	if req == nil || len(w.nav.closed) != 0 {
		t.Fatal("pending confirmation recorded a close")
	}
	w.confirm = nil
	req.cancelClose()
	w.run(actionTabReopenClosed)
	if w.activeTab() != tab || w.canReopenClosedTab() || !tab.dirty() {
		t.Fatal("cancel changed the open tab or history")
	}
	w.closeActive()
	w.discardClose(w.confirm)
	if err := os.WriteFile(path, []byte("new\ndisk"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.run(actionTabReopenClosed)
	got := w.activeTab()
	if got == nil || got.goTo == nil || *got.goTo != pos || !got.hasScroll || got.goScroll != 42 {
		t.Fatalf("missing pending view state after reopen: %+v", got)
	}
	pumpUpdatesUntil(t, updates, func() bool { return got.kind == kindText })
	if got.st.Buffer == tab.st.Buffer || got.st.Buffer.String() != "new\ndisk" || got.dirty() || got.st.CursorPos() != pos {
		t.Fatal("reopen did not read the current file at the saved caret")
	}
	got.restoreEditorScroll()
	if !got.hasScroll || got.goScroll != 42 || got.closedView().scroll != 42 {
		t.Fatal("loading a file consumed its saved scroll before the editor was ready")
	}
}

func TestReopenClosedTabExclusions(t *testing.T) {
	w, updates := reopenWorkbench(t)
	root := attachTestWorkspace(t, w, map[string]string{"a.txt": "first", "b.txt": "second"})
	a := w.openFile(filepath.Join(root, "a.txt"), true)
	pumpUpdatesUntil(t, updates, func() bool { return a.kind == kindText })
	b := w.openFile(filepath.Join(root, "b.txt"), true)
	pumpUpdatesUntil(t, updates, func() bool { return b.kind == kindText })
	if b != a || len(w.nav.closed) != 0 {
		t.Fatal("automatic preview replacement should not record a close")
	}
	w.dropTabs([]int{b.id})
	w.newUntitledTab()
	w.openSettingsPage()
	w.closeTabs(w.tabIDs())
	w.openFile(filepath.Join(root, "a.txt"), false)
	w.askCloseWithSave(w.tabIDs(), true, nil)
	if len(w.tabs) != 0 || len(w.nav.closed) != 0 {
		t.Fatal("internal cleanup, special tabs or shutdown entered history")
	}
	w.openFile(filepath.Join(root, "a.txt"), true)
	w.closeActive()
	if !w.canReopenClosedTab() {
		t.Fatal("an explicit preview close should enter history")
	}
	w.closeFolder()
	if w.canReopenClosedTab() {
		t.Fatal("history survived leaving the workspace")
	}
}

func TestReopenClosedTabSplit(t *testing.T) {
	for _, side := range []int{0, 1} {
		t.Run(fmt.Sprint(side), func(t *testing.T) {
			w, updates := reopenWorkbench(t)
			root := attachTestWorkspace(t, w, map[string]string{"a.txt": "first\nsecond"})
			a := w.openFile(filepath.Join(root, "a.txt"), false)
			pumpUpdatesUntil(t, updates, func() bool { return a.kind == kindText })
			w.splitTab(a.id)
			closing, peer := w.activeTabIn(side), w.activeTabIn(1-side)
			peer.st.Insert("changed ")
			pos := editor.Pos{Line: 1, Col: 2}
			closing.st.GoTo(pos)
			other := peer.st.CursorPos()
			w.closeTabs([]int{closing.id})
			if w.splitOpen || w.activeTab() != peer || w.confirm != nil {
				t.Fatal("closing one view should preserve the dirty peer")
			}
			w.run(actionTabReopenClosed)
			got := w.activeTab()
			if !w.splitOpen || w.activeGroup != side || w.activeTabIn(1-side) != peer || got == nil ||
				got.st == peer.st || got.st.Buffer != peer.st.Buffer || !got.dirty() ||
				got.st.CursorPos() != pos || peer.st.CursorPos() != other {
				t.Fatal("reopen should restore each view in place with its own caret and one live buffer")
			}
			got.restoreEditorScroll()
			if !got.hasScroll || got.goScroll != 0 || peer.hasScroll {
				t.Fatal("the reopened view must retain its pending scroll to the top independently")
			}
		})
	}
}

func TestReopenClosedTabBothGroups(t *testing.T) {
	w, updates := reopenWorkbench(t)
	root := attachTestWorkspace(t, w, map[string]string{"a.txt": "first\nsecond"})
	left := w.openFile(filepath.Join(root, "a.txt"), false)
	pumpUpdatesUntil(t, updates, func() bool { return left.kind == kindText })
	w.splitTab(left.id)
	right := w.activeTab()
	right.st.GoTo(editor.Pos{Line: 1, Col: 2})
	w.closeTabs([]int{left.id, right.id})
	w.reopenClosedTab()
	reopened := w.activeTab()
	if reopened == nil || w.splitOpen || reopened.group != 0 {
		t.Fatal("the first reopen should not leave an empty editor group")
	}
	pumpUpdatesUntil(t, updates, func() bool { return reopened.kind == kindText })
	w.reopenClosedTab()
	got := w.activeTab()
	if got == nil || got.group != 0 || w.activeTabIn(1) != reopened ||
		got.st.CursorPos() != left.st.CursorPos() || reopened.st.CursorPos() != right.st.CursorPos() {
		t.Fatal("reopening both groups should restore their independent positions")
	}
}

func TestReopenClosedTabMissingFile(t *testing.T) {
	w, updates := reopenWorkbench(t)
	root := attachTestWorkspace(t, w, map[string]string{"missing.txt": "text"})
	path := filepath.Join(root, "missing.txt")
	tab := w.openFile(path, false)
	pumpUpdatesUntil(t, updates, func() bool { return tab.kind == kindText })
	w.closeActive()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	w.run(actionTabReopenClosed)
	got := w.activeTab()
	pumpUpdatesUntil(t, updates, func() bool { return got.kind != kindLoading })
	if got.kind != kindFailed || !errors.Is(got.err, fs.ErrNotExist) {
		t.Fatalf("missing file should surface the normal read error, got %v", got.err)
	}
	w.closeActive()
	if w.canReopenClosedTab() {
		t.Fatal("a failed read should not trap reopen on a missing file")
	}
}

func TestReopenClosedTabRemoteExternal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(path, []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, drain := openPhase2RemoteWorkbench(t, t.TempDir(), "reopen", t.TempDir(), nil)
	wait := func(tab *docTab) {
		t.Helper()
		waitRemoteUntil(t, drain, 5*time.Second, func() bool { return tab != nil && tab.kind == kindText }, "text file")
	}
	local := w.openExternalFile(path, false)
	wait(local)
	local.st.Insert("local ")
	remote := w.openRemoteExternalFile(path, false)
	wait(remote)
	if remote.st.Buffer == local.st.Buffer || remote.st.Buffer.String() != "disk" {
		t.Fatal("remote and local external files with the same path shared a buffer")
	}
	w.splitTab(remote.id)
	if !w.activeTab().externalRemote {
		t.Fatal("split lost the external file's remote source")
	}
	w.closeTabs([]int{w.active, remote.id})
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return len(w.tabs) == 1 }, "close remote views")
	w.run(actionTabReopenClosed)
	got := w.activeTab()
	wait(got)
	if got == local || !got.externalRemote || got.scope != w.ws || !got.st.ReadOnly ||
		got.st.Buffer.String() != "disk" || local.st.Buffer.String() != "local disk" {
		t.Fatal("remote reopen used or overwrote the local file")
	}
	w.closeTabs([]int{local.id})
	if w.confirm == nil {
		t.Fatal("closing the local file should prompt for its independent edits")
	}
	w.discardClose(w.confirm)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return !w.hasTab(local) }, "discard local edits")
	w.run(actionTabReopenClosed)
	reopened := w.activeTab()
	wait(reopened)
	if reopened == got || reopened.externalRemote || reopened.scope != nil || reopened.st.ReadOnly ||
		reopened.st.Buffer == got.st.Buffer || reopened.st.Buffer.String() != "disk" {
		t.Fatal("local reopen reused the remote view or the discarded local buffer")
	}
}
