package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func setupSplitWorkbench(tabs ...*docTab) *Workbench {
	w := New(Options{})
	w.tabs = tabs
	maxID := 0
	for _, t := range tabs {
		if t.id > maxID {
			maxID = t.id
		}
	}
	w.nextID = maxID + 1
	if len(tabs) > 0 {
		w.activeGroup = tabs[0].group
		w.groupActive[tabs[0].group] = tabs[0].id
		w.active = tabs[0].id
	}
	return w
}

func TestSplitTabSharesBufferAndSyncsEdits(t *testing.T) {
	t1 := makeEditorTab(1, "/tmp/proj/main.go", "package main\n\nfunc main() {}\n")
	t1.st.GoTo(editor.Pos{Line: 2, Col: 5})
	base := editor.NewBuffer("package main\n")
	t1.st.DiffBase = base
	w := setupSplitWorkbench(t1)

	w.run("editor.split")

	if !w.splitOpen {
		t.Fatal("expected splitOpen=true after editor.split")
	}
	if w.activeGroup != 1 {
		t.Fatalf("activeGroup = %d; want 1", w.activeGroup)
	}
	g0 := w.groupTabs(0)
	g1 := w.groupTabs(1)
	if len(g0) != 1 || len(g1) != 1 {
		t.Fatalf("group counts = (%d, %d); want (1, 1)", len(g0), len(g1))
	}
	peer := g1[0]
	if w.active != peer.id || w.groupActive[1] != peer.id || w.groupActive[0] != t1.id {
		t.Fatalf("active invariants broken: active=%d groupActive=%v", w.active, w.groupActive)
	}
	if peer.st == nil || peer.st.Buffer != t1.st.Buffer {
		t.Fatal("split peer must share *editor.Buffer with source tab")
	}
	if peer.st == t1.st {
		t.Fatal("split peer must have its own independent *editor.State")
	}
	if peer.st.DiffBase != base {
		t.Fatal("split peer should inherit DiffBase")
	}
	if got := peer.st.CursorPos(); got != (editor.Pos{Line: 2, Col: 5}) {
		t.Fatalf("peer initial cursor = %+v; want {2 5}", got)
	}

	// Independent cursor movement in peer does not move source cursor.
	peer.st.GoTo(editor.Pos{Line: 0, Col: 0})
	if got := t1.st.CursorPos(); got != (editor.Pos{Line: 2, Col: 5}) {
		t.Fatalf("source cursor changed to %+v after moving peer cursor", got)
	}

	// Editing via group 0 is immediately visible in group 1 and vice versa.
	t1.st.Buffer.Edit(textEdit(t1.st.Buffer.String(), "package main\n// edited\nfunc main() {}\n"))
	if peer.st.Buffer.String() != "package main\n// edited\nfunc main() {}\n" {
		t.Fatalf("peer buffer did not reflect edit: %q", peer.st.Buffer.String())
	}
	if !t1.dirty() || !peer.dirty() {
		t.Fatal("both peer views should report dirty after shared buffer edit")
	}

	// Splitting the same file again into group 1 simply activates the existing peer.
	w.setActiveGroup(0)
	w.splitTab(t1.id)
	if len(w.groupTabs(1)) != 1 || w.active != peer.id || w.activeGroup != 1 {
		t.Fatalf("re-splitting same file should activate existing peer: g1=%d active=%d activeGroup=%d",
			len(w.groupTabs(1)), w.active, w.activeGroup)
	}
}

func TestMoveTabAndAutoCollapseGroups(t *testing.T) {
	t1 := makeEditorTab(1, "/tmp/proj/a.go", "package a\n")
	t2 := makeEditorTab(2, "/tmp/proj/b.go", "package b\n")
	w := setupSplitWorkbench(t1, t2)

	// Move t2 from group 0 -> group 1 opens split.
	w.moveTabToOtherGroup(t2.id)
	if !w.splitOpen || t2.group != 1 || t1.group != 0 {
		t.Fatalf("after move to other group: splitOpen=%v groups=(%d,%d)", w.splitOpen, t1.group, t2.group)
	}
	if w.activeGroup != 1 || w.active != t2.id || w.groupActive[0] != t1.id || w.groupActive[1] != t2.id {
		t.Fatalf("unexpected active state after move: activeGroup=%d active=%d groupActive=%v",
			w.activeGroup, w.active, w.groupActive)
	}

	// Focus other group toggles back and forth.
	w.run("editor.focusOtherGroup")
	if w.activeGroup != 0 || w.active != t1.id {
		t.Fatalf("focusOtherGroup -> activeGroup=%d active=%d; want 0, %d", w.activeGroup, w.active, t1.id)
	}
	w.run("editor.focusOtherGroup")
	if w.activeGroup != 1 || w.active != t2.id {
		t.Fatalf("second focusOtherGroup -> activeGroup=%d active=%d; want 1, %d", w.activeGroup, w.active, t2.id)
	}

	// Closing last tab in group 1 auto-collapses split back to group 0.
	w.closeActive()
	if w.splitOpen || w.activeGroup != 0 || w.active != t1.id || w.groupActive[1] != 0 {
		t.Fatalf("closing last tab in group 1 should collapse split: splitOpen=%v activeGroup=%d active=%d groupActive=%v",
			w.splitOpen, w.activeGroup, w.active, w.groupActive)
	}

	// Re-split with a third tab in group 1, then close last tab in group 0:
	// group 1 tabs must promote to group 0 and split must collapse.
	t3 := makeEditorTab(3, "/tmp/proj/c.go", "package c\n")
	t3.group = 1
	w.tabs = append(w.tabs, t3)
	w.splitOpen = true
	w.groupActive[1] = t3.id
	w.setActiveGroup(0)
	w.closeTabs([]int{t1.id})
	if w.splitOpen {
		t.Fatal("closing last tab in group 0 should collapse split")
	}
	if t3.group != 0 || w.activeGroup != 0 || w.active != t3.id || w.groupActive[0] != t3.id || w.groupActive[1] != 0 {
		t.Fatalf("group 1 should promote to group 0: t3.group=%d activeGroup=%d active=%d groupActive=%v",
			t3.group, w.activeGroup, w.active, w.groupActive)
	}

	// Moving the only tab when not split is a no-op.
	w.moveTabToOtherGroup(t3.id)
	if w.splitOpen || t3.group != 0 {
		t.Fatalf("moving sole tab while unsplit should be a no-op: splitOpen=%v group=%d", w.splitOpen, t3.group)
	}
}

func TestDirtySharedBufferCloseAndSaveSync(t *testing.T) {
	t1 := makeEditorTab(1, "/tmp/proj/doc.go", "package doc\n")
	w := setupSplitWorkbench(t1)
	w.splitTab(t1.id)
	peer := w.groupTabs(1)[0]

	// Edit the shared buffer so both views are dirty.
	t1.st.Buffer.Edit(textEdit("package doc\n", "package doc\n// unsaved\n"))
	if !t1.dirty() || !peer.dirty() {
		t.Fatal("expected both views dirty")
	}

	// dirtyTabs() deduplicates shared buffer so saveAll writes once.
	if dirty := w.dirtyTabs(); len(dirty) != 1 {
		t.Fatalf("len(dirtyTabs()) = %d; want 1", len(dirty))
	}

	// Closing one view while peer remains open does NOT prompt and preserves edits.
	w.closeTabs([]int{peer.id})
	if w.confirm != nil {
		t.Fatal("closing one view of a dirty shared buffer must not prompt while peer remains open")
	}
	if w.splitOpen || len(w.tabs) != 1 || w.tabs[0].id != t1.id {
		t.Fatalf("expected only t1 remaining after closing peer, splitOpen=%v tabs=%d", w.splitOpen, len(w.tabs))
	}
	if !t1.dirty() || t1.st.Buffer.String() != "package doc\n// unsaved\n" {
		t.Fatalf("closing peer must preserve unsaved edits in remaining tab: dirty=%v text=%q", t1.dirty(), t1.st.Buffer.String())
	}

	// Closing the LAST view of the dirty buffer DOES prompt.
	w.closeTabs([]int{t1.id})
	if w.confirm == nil || len(w.confirm.dirty) != 1 || w.confirm.dirty[0] != t1.id {
		t.Fatalf("closing last view of dirty buffer must prompt, got confirm=%+v", w.confirm)
	}
	w.confirm = nil

	// Re-split and close ALL tabs at once -> prompts ONCE for the shared buffer.
	w.splitTab(t1.id)
	peer2 := w.groupTabs(1)[0]
	w.closeTabs([]int{t1.id, peer2.id})
	if w.confirm == nil || len(w.confirm.dirty) != 1 {
		t.Fatalf("closing both views at once should deduplicate prompt to 1 dirty entry, got %+v", w.confirm)
	}
	w.confirm = nil

	// Saving either peer clears dirty state, conflict/deleted/force flags, and updates stamp on BOTH.
	t1.deleted, peer2.deleted = true, true
	t1.conflict, peer2.conflict = true, true
	t1.force, peer2.force = true, true
	text := peer2.st.Buffer.String()
	before := snapshotReload(peer2)
	newStamp := document.Stamp{Size: int64(len(text))}
	w.saved(peer2, saveResult{before: before, text: text, written: text, enc: document.UTF8, eol: document.LF, stamp: newStamp})

	if t1.dirty() || peer2.dirty() {
		t.Fatalf("saving peer should clear dirty on both: t1=%v peer=%v", t1.dirty(), peer2.dirty())
	}
	if t1.stamp != newStamp || peer2.stamp != newStamp {
		t.Fatalf("stamp not synced across peers: t1=%+v peer=%+v", t1.stamp, peer2.stamp)
	}
	if t1.deleted || t1.conflict || t1.force || peer2.deleted || peer2.conflict || peer2.force {
		t.Fatal("deleted/conflict/force flags should be cleared on both peers after save")
	}
}

func TestSplitContextAndMoreMenus(t *testing.T) {
	t1 := makeEditorTab(1, "/tmp/proj/a.go", "package a\n")
	t2 := makeEditorTab(2, "/tmp/proj/b.go", "package b\n")
	w := setupSplitWorkbench(t1, t2)

	// Unsplit context menu: Split Right + Move to Other Group (enabled because 2 tabs), no Close Group.
	entries := w.tabContextMenuEntries(t1.id)
	hasSplit, hasMove, moveDisabled, hasCloseGroup := false, false, true, false
	if e, ok := findMenuEntry(entries, locales.ActionSplitEditor()); ok {
		entries = append(entries, e.Sub...)
	}
	for _, e := range entries {
		switch e.Label {
		case splitLabelSplitRight():
			hasSplit = true
		case splitLabelMoveOtherGroup():
			hasMove = true
			moveDisabled = e.Disabled
		case splitLabelCloseGroup():
			hasCloseGroup = true
		}
	}
	if !hasSplit || !hasMove || moveDisabled || hasCloseGroup {
		t.Fatalf("unsplit context menu flags: split=%v move=%v moveDisabled=%v closeGroup=%v",
			hasSplit, hasMove, moveDisabled, hasCloseGroup)
	}

	// More menu unsplit: has Split Right enabled, no Close Group.
	more := w.tabsMenuEntriesFor(0)
	if len(more) == 0 || more[0].Label != splitLabelSplitRight() || more[0].Disabled {
		t.Fatalf("unsplit more menu first entry = %+v; want enabled Split Right", more[0])
	}
	for _, e := range more {
		if e.Label == splitLabelCloseGroup() {
			t.Fatal("unsplit more menu should not include Close Group")
		}
	}

	// Split t2 into group 1: both context menu and more menu now include Close Group,
	// and Close Other Tabs in group 0 is scoped to group 0 only.
	w.splitTab(t2.id)
	t3 := makeEditorTab(3, "/tmp/proj/c.go", "package c\n")
	t3.group = 1
	w.tabs = append(w.tabs, t3)

	ctx0 := w.tabContextMenuEntries(t1.id)
	foundCloseGroup := false
	for _, e := range ctx0 {
		if e.Label == splitLabelCloseGroup() {
			foundCloseGroup = true
		}
	}
	if !foundCloseGroup {
		t.Fatal("split context menu missing Close Group")
	}

	more1 := w.tabsMenuEntriesFor(1)
	foundCloseGroup = false
	for _, e := range more1 {
		if e.Label == splitLabelCloseGroup() {
			foundCloseGroup = true
			e.Do()
		}
	}
	if !foundCloseGroup {
		t.Fatal("split more menu missing Close Group")
	}
	if w.splitOpen || len(w.groupTabs(1)) != 0 || len(w.groupTabs(0)) != 2 {
		t.Fatalf("Close Group on group 1 failed: splitOpen=%v g0=%d g1=%d",
			w.splitOpen, len(w.groupTabs(0)), len(w.groupTabs(1)))
	}
}

func TestSessionSplitRoundTrip(t *testing.T) {
	dir := t.TempDir()
	fa := filepath.Join(dir, "a.go")
	fb := filepath.Join(dir, "b.go")
	fc := filepath.Join(dir, "c.go")
	for _, p := range []string{fa, fb, fc} {
		if err := os.WriteFile(p, []byte("package demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ws, err := workspace.Open(dir, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	w := New(Options{})
	w.ws = ws
	tA := makeEditorTab(1, fa, "package demo\n")
	tB := makeEditorTab(2, fb, "package demo\n")
	tA2 := makeEditorTab(3, fa, "package demo\n")
	tA2.group = 1
	tC := makeEditorTab(4, fc, "package demo\n")
	tC.group = 1
	tC.preview = true
	w.tabs = []*docTab{tA, tB, tA2, tC}
	w.nextID = 5
	w.splitOpen = true
	w.splitRatio = 0.35
	w.groupActive = [2]int{tB.id, tA2.id}
	w.activeGroup = 1
	w.active = tA2.id

	snap := w.sessionState()
	if !snap.Split || snap.SplitRatio != 0.35 {
		t.Fatalf("sessionState split=(%v, %v); want (true, 0.35)", snap.Split, snap.SplitRatio)
	}
	if len(snap.Tabs) != 4 {
		t.Fatalf("sessionState len(Tabs) = %d; want 4", len(snap.Tabs))
	}
	if snap.Tabs[0].Group != 0 || snap.Tabs[1].Group != 0 || snap.Tabs[2].Group != 1 || snap.Tabs[3].Group != 1 {
		t.Fatalf("unexpected tab groups in session: %+v", snap.Tabs)
	}
	if snap.Active != [2]int{1, 2} {
		t.Fatalf("sessionState Active = %v; want [1 2]", snap.Active)
	}

	// Restore into a fresh Workbench (same file fa open in BOTH groups!).
	w2 := New(Options{})
	w2.ws = ws
	w2.restoreSession(snap)
	if !w2.splitOpen || w2.splitRatio != 0.35 {
		t.Fatalf("restored split=(%v, %v); want (true, 0.35)", w2.splitOpen, w2.splitRatio)
	}
	g0 := w2.groupTabs(0)
	g1 := w2.groupTabs(1)
	if len(g0) != 2 || len(g1) != 2 {
		t.Fatalf("restored group counts = (%d, %d); want (2, 2)", len(g0), len(g1))
	}
	if g0[0].path != fa || g0[1].path != fb || g1[0].path != fa || g1[1].path != fc {
		t.Fatalf("restored tab paths mismatch: g0=(%s,%s) g1=(%s,%s)", g0[0].path, g0[1].path, g1[0].path, g1[1].path)
	}
	if w2.activeTabIn(0).path != fb || w2.activeTabIn(1).path != fa {
		t.Fatalf("restored active tabs = (%s, %s); want (%s, %s)",
			w2.activeTabIn(0).path, w2.activeTabIn(1).path, fb, fa)
	}
	if !g1[1].preview || g0[0].preview {
		t.Fatalf("restored preview flags = (g0[0]=%v, g1[1]=%v); want (false, true)", g0[0].preview, g1[1].preview)
	}

	// Verify loaded() links peer tabs sharing the same path onto one *editor.Buffer.
	doc := &document.Doc{Kind: document.Text, Text: "package demo\n", Encoding: document.UTF8, EOL: document.LF}
	w2.loaded(g0[0], doc, nil, false, nil, false)
	w2.loaded(g1[0], doc, nil, false, nil, false)
	if g0[0].st == nil || g1[0].st == nil || g0[0].st.Buffer != g1[0].st.Buffer {
		t.Fatal("restored peer tabs for the same file must share *editor.Buffer after loaded()")
	}

	// Restoring a session where all group 1 files disappeared auto-collapses split.
	snapMissing := session.State{
		Version:    1,
		Root:       dir,
		Split:      true,
		SplitRatio: 0.4,
		Tabs:       []session.Tab{{Path: fa, Pinned: true, Group: 0}},
		Active:     [2]int{0, -1},
	}
	w3 := New(Options{})
	w3.ws = ws
	w3.restoreSession(snapMissing)
	if w3.splitOpen || len(w3.groupTabs(0)) != 1 || w3.active != w3.groupTabs(0)[0].id {
		t.Fatalf("restoring split session with empty group 1 should collapse: splitOpen=%v tabs=%d", w3.splitOpen, len(w3.tabs))
	}
}

func TestSplitRatioClampingAndLayout(t *testing.T) {
	if got := clampSplitRatio(0); got != 0.5 {
		t.Errorf("clampSplitRatio(0) = %v; want 0.5", got)
	}
	if got := clampSplitRatio(1); got != 0.5 {
		t.Errorf("clampSplitRatio(1) = %v; want 0.5", got)
	}
	if got := clampSplitRatio(0.05); got != 0.2 {
		t.Errorf("clampSplitRatio(0.05) = %v; want 0.2", got)
	}
	if got := clampSplitRatio(0.95); got != 0.8 {
		t.Errorf("clampSplitRatio(0.95) = %v; want 0.8", got)
	}
	spec := computeEditorSplitLayout(1000, 0.3)
	if spec.leftW != 300 || spec.minW != 200 || spec.maxW != 800 || spec.resetW != 500 {
		t.Fatalf("computeEditorSplitLayout(1000, 0.3) = %+v", spec)
	}
}

func TestOpenFileToSideAndMoveDuplicate(t *testing.T) {
	for _, mode := range []string{"standalone", "workspace", "external with workspace"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			w := setupSplitWorkbench()
			if mode != "standalone" {
				ws, err := workspace.Open(root, workspace.Options{})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { ws.Close() })
				w.ws, root = ws, ws.Root()
			}
			if mode == "external with workspace" {
				root = t.TempDir()
			}
			path := filepath.Join(root, "a.go")
			if err := os.WriteFile(path, []byte("package a\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			open := w.openExternalFile
			if mode == "workspace" {
				open = w.openFile
			}
			tab := open(path, false)
			doc, err := tab.documentFile().Load(document.LoadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			w.loaded(tab, doc, nil, false, nil, false)
			t2 := makeEditorTab(w.nextID, filepath.Join(root, "b.go"), "package b\n")
			w.nextID++
			w.tabs = append(w.tabs, t2)
			assertOpenFileToSideAndMoveDuplicate(t, w, tab)
		})
	}
}

func assertOpenFileToSideAndMoveDuplicate(t *testing.T, w *Workbench, t1 *docTab) {
	t.Helper()

	// openFileToSide of already-open file shares buffer immediately without disk load.
	w.openFileToSide(t1.path, false)
	if !w.splitOpen || w.activeGroup != 1 || len(w.groupTabs(1)) != 1 {
		t.Fatalf("openFileToSide failed: splitOpen=%v activeGroup=%d g1=%d", w.splitOpen, w.activeGroup, len(w.groupTabs(1)))
	}
	peer := w.groupTabs(1)[0]
	if peer.st == nil || peer.st.Buffer != t1.st.Buffer {
		t.Fatal("openFileToSide on an already-open file must share its *editor.Buffer")
	}
	if peer.scope != t1.scope || peer.access != t1.access {
		t.Fatal("the peer must retain the source's access scope")
	}

	// Edit buffer, then move t1 from group 0 to group 1 (which already has peer):
	// duplicate is dropped without prompting and unsaved edits remain in peer.
	t1.st.Buffer.Edit(textEdit("package a\n", "package a // dirty\n"))
	w.moveTabToOtherGroup(t1.id)
	if w.confirm != nil {
		t.Fatal("moving duplicate tab to group that already has peer must not prompt")
	}
	if len(w.groupTabs(0)) != 1 || len(w.groupTabs(1)) != 1 {
		t.Fatalf("after moving duplicate: g0=%d g1=%d; want (1, 1)", len(w.groupTabs(0)), len(w.groupTabs(1)))
	}
	if w.active != peer.id || peer.st.Buffer.String() != "package a // dirty\n" {
		t.Fatalf("peer should stay active with edits preserved: active=%d text=%q", w.active, peer.st.Buffer.String())
	}
}

func TestOpenFileToSideKeepsWorkspaceScope(t *testing.T) {
	w := setupSplitWorkbench(makeEditorTab(1, filepath.Join(t.TempDir(), "a.go"), "package a\n"))
	w.openFileToSide(filepath.Join(t.TempDir(), "unopened.go"), false)
	if w.splitOpen || len(w.tabs) != 1 {
		t.Fatal("an unopened path must not open without a workspace")
	}

	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	w.ws = ws
	out := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(out, []byte("package outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(ws.Root(), "link.go")
	if err := os.Symlink(out, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	external := w.openExternalFile(link, false)
	doc, err := external.documentFile().Load(document.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	w.loaded(external, doc, nil, false, nil, false)
	w.fileItem("link.go", nil).run(true)
	peer := w.activeTab()
	if peer == external || peer.access != workspaceDocument || peer.scope != ws || peer.st != nil {
		t.Fatal("workbench search must open a scoped tab even when an authorized external tab exists")
	}
	if _, err := peer.documentFile().Load(document.LoadOptions{}); !errors.Is(err, workspace.ErrOutsideWorkspace) {
		t.Fatalf("workspace-derived link load: %v", err)
	}
}
