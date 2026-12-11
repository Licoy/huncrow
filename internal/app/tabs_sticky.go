package app

import (
	"slices"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/locales"
)

// actionTabPin toggles whether the active tab is pinned (sticky).
const actionTabPin = "tab.pin"

// tabDrag is a tab dragged within its tab bar to reorder it.
type tabDrag struct{ id int }

// previewEnabled tells whether single-click opens use preview tabs, which
// the next such open replaces (workbench.enablePreview).
func (w *Workbench) previewEnabled() bool { return w.set.WorkbenchEnablePreview }

// endPreviewTabs turns every preview tab into a regular tab, as turning
// workbench.enablePreview off does.
func (w *Workbench) endPreviewTabs() {
	for _, t := range w.tabs {
		t.preview = false
	}
}

// stickyTabsFirst reorders tabs in place so that, within every editor group,
// sticky tabs come before the others; each kind keeps its relative order.
func stickyTabsFirst(tabs []*docTab) {
	slices.SortStableFunc(tabs, func(a, b *docTab) int {
		switch {
		case a.sticky == b.sticky:
			return 0
		case a.sticky:
			return -1
		default:
			return 1
		}
	})
}

// normalizeTabOrder restores the invariant that pinned tabs lead their group.
func (w *Workbench) normalizeTabOrder() { stickyTabsFirst(w.tabs) }

// reorderTab moves tab srcID onto the place of tab dstID of the same editor
// group: after it when moving right, before it when moving left. A tab
// dropped across the boundary between pinned and other tabs stays in its own
// region, at the edge nearest the drop. It reports whether tabs changed.
func reorderTab(tabs []*docTab, srcID, dstID int) bool {
	si := slices.IndexFunc(tabs, func(t *docTab) bool { return t.id == srcID })
	di := slices.IndexFunc(tabs, func(t *docTab) bool { return t.id == dstID })
	if si < 0 || di < 0 || si == di || tabs[si].group != tabs[di].group {
		return false
	}
	src := tabs[si]
	before := slices.Clone(tabs)
	rest := slices.Delete(slices.Clone(tabs), si, si+1)
	at := slices.IndexFunc(rest, func(t *docTab) bool { return t.id == dstID })
	if si < di {
		at++
	}
	moved := slices.Insert(rest, at, src)
	stickyTabsFirst(moved)
	copy(tabs, moved)
	return !slices.Equal(before, tabs)
}

// moveTabOnto reorders tab srcID onto dstID in the tab bar.
func (w *Workbench) moveTabOnto(srcID, dstID int) {
	if reorderTab(w.tabs, srcID, dstID) {
		if t := w.tab(srcID); t != nil {
			w.tabGroup[t.group].tabRevealID = t.id
		}
	}
}

// setTabSticky pins or unpins t. Pinning also ends its preview; the tab
// moves to the end of its group's pinned tabs, or, unpinned, to the start
// of the others.
func (w *Workbench) setTabSticky(t *docTab, on bool) {
	if t == nil || !w.hasTab(t) {
		return
	}
	t.sticky = on
	if on {
		t.preview = false
	}
	w.normalizeTabOrder()
	if t.group == 0 || t.group == 1 {
		w.tabGroup[t.group].tabRevealID = t.id
	}
}

// toggleActiveTabSticky pins or unpins the active group's active tab.
func (w *Workbench) toggleActiveTabSticky() {
	if t := w.activeTabIn(w.activeGroup); t != nil {
		w.setTabSticky(t, !t.sticky)
	}
}

// tabStickyMenuEntry is the tab context menu item pinning or unpinning tab id.
func (w *Workbench) tabStickyMenuEntry(t *docTab) menuEntry {
	id := t.id
	e := menuEntry{
		Icon:     icons.Pin,
		Label:    locales.ActionPinTab(),
		Shortcut: w.shortcut(actionTabPin).Text,
		Do: func() {
			if tab := w.tab(id); tab != nil {
				w.setTabSticky(tab, !tab.sticky)
			}
		},
	}
	if t.sticky {
		e.Icon, e.Label = icons.PinOff, locales.ActionUnpinTab()
	}
	return e
}

// tabCloseAllIDs returns the IDs of tabs that Close All closes: all but the
// pinned ones.
func tabCloseAllIDs(tabs []*docTab) []int {
	var ids []int
	for _, t := range tabs {
		if !t.sticky {
			ids = append(ids, t.id)
		}
	}
	return ids
}

// canCloseActiveTab tells whether Close Tab (tab.close) would close the
// active group's active tab: there is one and it is not pinned.
func (w *Workbench) canCloseActiveTab() bool {
	t := w.activeTabIn(w.activeGroup)
	return t != nil && !t.sticky
}

// hasUnpinnedTabs tells whether Close All has a tab to close.
func (w *Workbench) hasUnpinnedTabs() bool {
	for _, t := range w.tabs {
		if !t.sticky {
			return true
		}
	}
	return false
}
