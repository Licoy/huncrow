package app

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/locales"
)

func tabIDsOf(tabs []*docTab) []int {
	ids := make([]int, len(tabs))
	for i, t := range tabs {
		ids[i] = t.id
	}
	return ids
}

func TestStickyTabsFirstAndReorder(t *testing.T) {
	mk := func() []*docTab {
		// Group 0: 1 2(s) 3 4(s) 5; group 1: 6 7(s), interleaved.
		return []*docTab{
			{id: 1}, {id: 2, sticky: true}, {id: 6, group: 1}, {id: 3},
			{id: 4, sticky: true}, {id: 7, group: 1, sticky: true}, {id: 5},
		}
	}
	tabs := mk()
	stickyTabsFirst(tabs)
	g0 := func(tabs []*docTab) []int {
		var ids []int
		for _, t := range tabs {
			if t.group == 0 {
				ids = append(ids, t.id)
			}
		}
		return ids
	}
	if got := g0(tabs); !slices.Equal(got, []int{2, 4, 1, 3, 5}) {
		t.Fatalf("stickyTabsFirst group 0 = %v; want [2 4 1 3 5]", got)
	}

	for _, tc := range []struct {
		name     string
		src, dst int
		want     []int
		changed  bool
	}{
		{"unpinned before pinned clamps to first unpinned", 5, 2, []int{2, 4, 5, 1, 3}, true},
		{"pinned after unpinned clamps to last pinned", 2, 5, []int{4, 2, 1, 3, 5}, true},
		{"pinned reorder among pinned", 4, 2, []int{4, 2, 1, 3, 5}, true},
		{"unpinned moves right after target", 1, 5, []int{2, 4, 3, 5, 1}, true},
		{"unpinned moves left before target", 5, 1, []int{2, 4, 5, 1, 3}, true},
		{"no-op onto self", 3, 3, []int{2, 4, 1, 3, 5}, false},
		{"other group refused", 1, 7, []int{2, 4, 1, 3, 5}, false},
		{"missing tab refused", 99, 1, []int{2, 4, 1, 3, 5}, false},
		{"first unpinned onto last pinned stays", 1, 4, []int{2, 4, 1, 3, 5}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tabs := mk()
			stickyTabsFirst(tabs)
			changed := reorderTab(tabs, tc.src, tc.dst)
			if got := g0(tabs); !slices.Equal(got, tc.want) || changed != tc.changed {
				t.Fatalf("reorderTab(%d, %d) = %v, changed %v; want %v, %v", tc.src, tc.dst, got, changed, tc.want, tc.changed)
			}
			var g1 []int
			for _, t := range tabs {
				if t.group == 1 {
					g1 = append(g1, t.id)
				}
			}
			if !slices.Equal(g1, []int{7, 6}) {
				t.Fatalf("group 1 order = %v; want [7 6]", g1)
			}
		})
	}
}

func TestTabCloseHelpersSkipSticky(t *testing.T) {
	dirty := makeTestTab(4, true)
	tabs := []*docTab{
		{id: 1, sticky: true}, {id: 2, sticky: true}, {id: 3}, dirty, {id: 5},
	}
	if got := tabCloseAllIDs(tabs); !slices.Equal(got, []int{3, 4, 5}) {
		t.Errorf("tabCloseAllIDs = %v; want [3 4 5]", got)
	}
	if got := tabCloseOtherIDs(tabs, 3); !slices.Equal(got, []int{4, 5}) {
		t.Errorf("tabCloseOtherIDs(3) = %v; want [4 5]", got)
	}
	if got := tabCloseOtherIDs(tabs, 1); !slices.Equal(got, []int{3, 4, 5}) {
		t.Errorf("tabCloseOtherIDs(1) = %v; want [3 4 5]", got)
	}
	if got := tabCloseRightIDs(tabs, 1); !slices.Equal(got, []int{3, 4, 5}) {
		t.Errorf("tabCloseRightIDs(1) = %v; want [3 4 5]", got)
	}
	if got := tabCloseSavedIDs(tabs); !slices.Equal(got, []int{3, 5}) {
		t.Errorf("tabCloseSavedIDs = %v; want [3 5]", got)
	}
}

func TestStickyTabsWorkbench(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"a.go": "package a\n", "b.go": "package b\n", "c.go": "package c\n", "d.go": "package d\n"})
	p := func(name string) string { return filepath.Join(root, name) }
	a := w.openFile(p("a.go"), false)
	b := w.openFile(p("b.go"), false)
	c := w.openFile(p("c.go"), true)
	if !c.preview {
		t.Fatal("single-click open should be a preview by default")
	}

	// Pinning the preview ends it and moves the tab to the front.
	w.setTabSticky(c, true)
	if c.preview || !c.sticky || !slices.Equal(tabIDsOf(w.groupTabs(0)), []int{c.id, a.id, b.id}) {
		t.Fatalf("after pin: preview=%v sticky=%v order=%v", c.preview, c.sticky, tabIDsOf(w.groupTabs(0)))
	}

	// The next preview open never replaces the pinned tab; new tabs open
	// after the pinned ones even when a pinned tab is active.
	w.activate(c.id, false)
	d := w.openFile(p("d.go"), true)
	if d == c || w.tab(c.id) == nil || c.path != p("c.go") {
		t.Fatal("preview open replaced a pinned tab")
	}
	if got := tabIDsOf(w.groupTabs(0)); got[0] != c.id || got[1] != d.id {
		t.Fatalf("new tab should follow pinned tabs: %v", got)
	}

	// Close Tab (the action) leaves a pinned tab; an explicit close closes it.
	w.activate(c.id, false)
	w.run("tab.close")
	if w.tab(c.id) == nil {
		t.Fatal("tab.close closed a pinned tab")
	}
	w.run(actionTabPin)
	if c.sticky {
		t.Fatal("tab.pin did not toggle the active tab")
	}
	if got := tabIDsOf(w.groupTabs(0)); got[0] != c.id {
		t.Fatalf("unpinned tab should lead the unpinned tabs: %v", got)
	}
	w.setTabSticky(c, true)

	// Session state keeps pinned and preview apart, and restores order.
	st := w.sessionState()
	var stickyPaths []string
	for _, tab := range st.Tabs {
		if tab.Sticky {
			stickyPaths = append(stickyPaths, tab.Path)
			if !tab.Pinned {
				t.Fatal("a sticky tab must also be saved as pinned (non-preview)")
			}
		}
	}
	if !slices.Equal(stickyPaths, []string{p("c.go")}) {
		t.Fatalf("saved sticky tabs = %v", stickyPaths)
	}
	w2 := newTestWorkbench(t, "")
	w2.ws = w.ws
	// Out of order on disk: restore still puts the pinned tab first.
	w2.restoreSession(session.State{Version: 1, Root: root, Active: [2]int{0, -1}, Tabs: []session.Tab{
		{Path: p("a.go"), Pinned: true},
		{Path: p("c.go"), Pinned: false, Sticky: true},
		{Path: p("b.go")},
	}})
	g := w2.groupTabs(0)
	if len(g) != 3 || g[0].path != p("c.go") || !g[0].sticky || g[0].preview || g[1].path != p("a.go") || !g[2].preview {
		t.Fatalf("restored tabs = %+v", g)
	}

	// Moving a pinned tab to the other group keeps it pinned and first.
	w2.moveTabToOtherGroup(g[2].id)
	w2.moveTabToOtherGroup(g[0].id)
	g1 := w2.groupTabs(1)
	if len(g1) != 2 || g1[0].path != p("c.go") || !g1[0].sticky {
		t.Fatalf("group 1 after moves = %v", tabIDsOf(g1))
	}
}

func TestDisablePreviewOpensRegularTabs(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"a.go": "package a\n", "b.go": "package b\n", "c.go": "package c\n"})
	a := w.openFile(filepath.Join(root, "a.go"), true)
	if !a.preview {
		t.Fatal("want a preview tab with the default settings")
	}
	old := w.set
	w.set.WorkbenchEnablePreview = false
	w.settingsChanged(old, w.set)
	if a.preview {
		t.Fatal("turning previews off should end the existing preview tab")
	}
	b := w.openFile(filepath.Join(root, "b.go"), true)
	c := w.openFile(filepath.Join(root, "c.go"), true)
	if b.preview || c.preview || b == c || len(w.groupTabs(0)) != 3 {
		t.Fatalf("with previews off want 3 regular tabs, got %d (b.preview=%v c.preview=%v)", len(w.groupTabs(0)), b.preview, c.preview)
	}
}

func TestSplitPinnedTabPinsTarget(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"a.go": "package a\n", "b.go": "package b\n"})
	a := w.openFile(filepath.Join(root, "a.go"), false)
	b := w.openFile(filepath.Join(root, "b.go"), false)

	// A new tab beside a pinned source is pinned and leads its group.
	w.setTabSticky(b, true)
	w.openFileInGroup(filepath.Join(root, "a.go"), false, 1)
	w.splitTab(b.id)
	g1 := w.groupTabs(1)
	if len(g1) != 2 || g1[0].path != b.path || !g1[0].sticky || g1[0].preview {
		t.Fatalf("split of pinned tab: group 1 = %+v", tabIDsOf(g1))
	}

	// A preview tab of the same file already there is pinned too.
	pv := g1[1]
	pv.preview = true
	w.setTabSticky(a, true)
	w.splitTab(a.id)
	if !pv.sticky || pv.preview || w.groupTabs(1)[1] != pv || w.active != pv.id {
		t.Fatalf("existing peer: sticky=%v preview=%v order=%v active=%d", pv.sticky, pv.preview, tabIDsOf(w.groupTabs(1)), w.active)
	}
}

func TestCloseMenuAvailabilityWithPinnedTabs(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"a.go": "package a\n", "b.go": "package b\n"})
	a := w.openFile(filepath.Join(root, "a.go"), false)
	b := w.openFile(filepath.Join(root, "b.go"), false)
	if !w.canCloseActiveTab() || !w.hasUnpinnedTabs() {
		t.Fatal("unpinned tabs should be closable")
	}
	w.setTabSticky(b, true)
	w.activate(b.id, false)
	if w.canCloseActiveTab() || !w.hasUnpinnedTabs() {
		t.Fatal("a pinned active tab should gray out Close Tab only")
	}
	w.setTabSticky(a, true)
	if w.hasUnpinnedTabs() {
		t.Fatal("with only pinned tabs Close All should be grayed out")
	}
	for _, e := range w.tabContextMenuEntries(b.id) {
		if e.Label == locales.ActionCloseTab() && e.Shortcut != "" {
			t.Fatalf("pinned tab Close shows keys %q", e.Shortcut)
		}
		if e.Label == locales.ActionCloseAllTabs() && !e.Disabled {
			t.Fatal("Close All should be disabled with only pinned tabs")
		}
	}
}

// The menu groups what is used less, and shows Keep Open for previews only.
func TestTabContextMenuGroupsEntries(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	root := attachTestWorkspace(t, w, map[string]string{"a.go": "package a\n"})
	path := filepath.Join(root, "a.go")
	tab := w.openFile(path, true)
	entries := w.tabContextMenuEntries(tab.id)
	has := func(entries []menuEntry, label string) bool {
		_, ok := findMenuEntry(entries, label)
		return ok
	}
	for _, label := range []string{locales.ActionCloseTab(), locales.ActionCloseOtherTabs(),
		locales.ActionCloseTabsToRight(), locales.ActionCloseSavedTabs(), locales.ActionCloseAllTabs(), locales.ActionPinTab()} {
		if !has(entries, label) {
			t.Errorf("first level lacks %q", label)
		}
	}
	for parent, subs := range map[string][]string{
		locales.ActionSplitEditor(): {splitLabelSplitRight(), splitLabelMoveOtherGroup()},
		locales.ActionCopyPath():    {locales.MenuPathAbsolute(), locales.MenuPathRelative()},
		locales.MenuOpenIn():        {locales.ActionRevealInFiles(), locales.ActionRevealFinder()},
	} {
		e, ok := findMenuEntry(entries, parent)
		if !ok || len(e.Sub) != len(subs) {
			t.Fatalf("submenu %q = %+v, want %v", parent, e.Sub, subs)
		}
		for i, sub := range subs {
			if e.Sub[i].Label != sub {
				t.Errorf("%q[%d] = %q, want %q", parent, i, e.Sub[i].Label, sub)
			}
			if has(entries, sub) {
				t.Errorf("%q is on the first level too", sub)
			}
		}
	}

	keep, ok := findMenuEntry(entries, locales.ActionKeepOpen())
	if !ok {
		t.Fatal("a preview tab lacks Keep Open")
	}
	keep.Do()
	if tab.preview || has(w.tabContextMenuEntries(tab.id), locales.ActionKeepOpen()) {
		t.Fatal("Keep Open should pin the preview and leave the menu")
	}
}
