package app

import (
	"slices"

	"github.com/egoist/mygo/ui/editor"
)

const (
	actionTabReopenClosed = "tab.reopenClosed"
	closedTabLimit        = 20
)

// Only keep the file identity and view state. A discarded buffer must never
// come back with a tab, but a surviving split view still owns its live buffer.
type closedTab struct {
	tabFileKey
	id, group int
	rightID   int
	pos       *editor.Pos
	scroll    float32
	mdMode    markdownMode
}

func (w *Workbench) rememberClosedTabs(ids []int) {
	for _, id := range ids {
		t := w.tab(id)
		if t == nil || t.path == "" || t.isUntitled() {
			continue
		}
		switch t.kind {
		case kindLoading, kindText, kindImage, kindVideo, kindAudio, kindBinary, kindTooLarge:
		default:
			continue
		}
		entry := t.closedView()
		if t.group == 0 {
			entry.rightID = w.activeTabIDIn(1)
		}
		if len(w.nav.closed) == closedTabLimit {
			w.nav.closed = slices.Delete(w.nav.closed, 0, 1)
		}
		w.nav.closed = append(w.nav.closed, entry)
	}
}

func (t *docTab) closedView() closedTab {
	entry := closedTab{tabFileKey: t.fileKey(), id: t.id, group: t.group, mdMode: t.mdMode}
	if t.st != nil {
		pos := t.st.CursorPos()
		entry.pos, entry.scroll = &pos, float32(t.st.ScrollY())
	} else if t.goTo != nil {
		pos := *t.goTo
		entry.pos = &pos
	}
	if t.hasScroll {
		entry.scroll = t.goScroll
	}
	return entry
}

func (w *Workbench) canReopenClosedTab() bool {
	return len(w.nav.closed) > 0 && w.pendingClose() == nil
}

func (w *Workbench) reopenClosedTab() {
	if !w.canReopenClosedTab() {
		return
	}
	i := len(w.nav.closed) - 1
	entry := w.nav.closed[i]
	w.nav.closed = slices.Delete(w.nav.closed, i, i+1)

	gi := entry.group
	if len(w.tabs) == 0 {
		gi = 0
	}
	// If closing the last left tab promoted the right group, open beside
	// that group first so an existing view isn't mistaken for the closed one.
	promoted := !w.splitOpen && entry.rightID != 0 && w.tab(entry.rightID) != nil
	if promoted {
		gi = 1
	}
	nextID := w.nextID
	var t *docTab
	if entry.externalRemote {
		t = w.openRemoteDocument(entry.path, false, gi, entry.access)
	} else {
		t = w.openDocument(entry.path, false, gi, entry.access)
	}
	if t == nil {
		return
	}
	if promoted {
		w.restoreLeftGroup()
	}
	// The right tab may itself have just reopened after a bulk close.
	for j, older := range w.nav.closed {
		if older.rightID == entry.id {
			w.nav.closed[j].rightID = t.id
		}
	}
	w.tabGroup[t.group].tabRevealID = t.id
	t.focusEditor = true
	if t.id == nextID {
		entry.restoreView(t)
	}
}

func (w *Workbench) restoreLeftGroup() {
	for _, tab := range w.tabs {
		tab.group = 1 - tab.group
	}
	w.groupActive[0], w.groupActive[1] = w.groupActive[1], w.groupActive[0]
	w.tabGroup[0], w.tabGroup[1] = w.tabGroup[1], w.tabGroup[0]
	w.setActiveGroup(0)
}

// A peer or fast read can provide the editor synchronously. Otherwise use
// the same pending position and post-layout scroll as session restoration.
func (entry closedTab) restoreView(t *docTab) {
	t.mdMode = entry.mdMode
	if entry.pos == nil {
		return
	}
	if t.st != nil {
		t.st.GoTo(*entry.pos)
	} else if t.kind == kindLoading {
		t.goTo = entry.pos
	} else {
		return
	}
	t.goScroll, t.hasScroll = entry.scroll, true
}
