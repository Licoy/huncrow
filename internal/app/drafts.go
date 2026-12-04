package app

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/locales"
)

// draftState belongs to one draft store and is owned by the UI thread.
type draftState struct {
	owner                      *session.DraftOwner
	committed, failed, writing uint64
	views                      []draftView
	retained                   []draftView
	latest                     session.DraftSnapshot
}

type draftView struct {
	data    session.Draft
	buffer  *editor.Buffer
	version uint64
}

type draftClose struct {
	*closeRequest
	before  map[int]reloadSnapshot
	prompts []int
	exclude []int
	keep    map[*editor.Buffer]*draftState
}

func (w *Workbench) draftViews(exclude []int, standalone bool) []draftView {
	var views []draftView
	if s := w.draftStore(standalone); s != nil {
		views = slices.Clone(s.retained)
	}
	seenPaths := make(map[string]bool)
	seenBuffers := make(map[*editor.Buffer]bool)
	for _, tab := range w.tabs {
		if (tab.access == standaloneDocument) != standalone || tab.kind != kindText || tab.st == nil ||
			slices.Contains(exclude, tab.id) {
			continue
		}
		buffer := tab.st.Buffer
		if seenBuffers[buffer] {
			continue
		}
		data := session.Draft{Encoding: tab.enc, EOL: tab.eol, SavedEncoding: tab.savedEnc, SavedEOL: tab.savedEOL}
		if tab.isUntitled() {
			if !tab.dirty() {
				continue
			}
			data.Untitled = tab.untitled
		} else {
			style := tab.pathStyle()
			if !style.IsAbs(tab.path) || (!tab.needsClosePrompt() && w.savingTab(tab) == nil) {
				continue
			}
			path := style.Clean(tab.path)
			if seenPaths[path] {
				continue
			}
			seenPaths[path] = true
			data.Path, data.External, data.Stamp = path, tab.access != workspaceDocument, tab.stamp
		}
		seenBuffers[buffer] = true
		views = append(views, draftView{data: data, buffer: buffer, version: buffer.Version()})
	}
	slices.SortFunc(views, func(a, b draftView) int {
		if a.data.Untitled == 0 && b.data.Untitled == 0 {
			return strings.Compare(a.data.Path, b.data.Path)
		}
		return cmp.Compare(a.data.Untitled, b.data.Untitled)
	})
	return views
}

// captureDrafts allocates the sequence on the UI thread alongside its contents.
func (s *draftState) capture(views []draftView) {
	if slices.Equal(s.views, views) {
		return
	}
	s.views = views
	items := make([]session.Draft, 0, len(views))
	for _, view := range views {
		item := view.data
		if view.buffer != nil {
			item.Text = view.buffer.String()
		}
		items = append(items, item)
	}
	s.latest = session.DraftSnapshot{Sequence: s.latest.Sequence + 1, Drafts: items}
}

func (w *Workbench) syncDrafts() {
	if w.shutDown {
		return
	}
	closing := w.draftClosing
	if closing != nil && w.draftCloseChanged(closing) {
		w.draftClosing = nil
		w.requestClose(closing.closeRequest)
		if w.draftClosing != nil || w.pendingClose() == nil {
			return
		}
		closing = nil
	}
	var exclude []int
	if closing != nil {
		exclude = closing.exclude
	}
	ready := true
	for _, s := range w.draftStates() {
		if s != nil && (closing == nil || closing.writes(s)) {
			s.capture(w.draftViews(exclude, s == w.standaloneDrafts))
			w.writeDrafts(s)
			ready = ready && s.committed == s.latest.Sequence && s.writing == 0
		}
	}
	if ready && closing != nil {
		w.draftClosing = nil
		if closing.approve != nil {
			w.approveQuit(closing)
		} else {
			w.finalizeClose(closing)
		}
	}
}

func (w *Workbench) draftStore(standalone bool) *draftState {
	s := w.drafts
	if standalone {
		s = w.standaloneDrafts
	}
	if s == nil || s.owner == nil || standalone && w.standaloneBusy {
		return nil
	}
	return s
}

func (w *Workbench) draftStates() [2]*draftState {
	return [2]*draftState{w.draftStore(false), w.draftStore(true)}
}

func (w *Workbench) untitledDraftStore(tab *docTab) *draftState {
	if tab.isUntitled() && tab.dirty() {
		return w.draftStore(tab.access == standaloneDocument)
	}
	return nil
}

func (w *Workbench) writeDrafts(s *draftState) {
	snapshot := s.latest
	if s.writing != 0 || snapshot.Sequence == s.committed || snapshot.Sequence == s.failed {
		return
	}
	s.writing = snapshot.Sequence
	go func() {
		err := s.owner.Save(snapshot)
		w.update(func() { w.draftsWritten(s, snapshot.Sequence, err) })
	}()
}

// flushDrafts captures the UI's final revision before releasing the owners.
// Each owner serializes its write with any background snapshot already in flight.
func (w *Workbench) flushDrafts() (err error) {
	var exclude []int
	if closing := w.draftClosing; closing != nil && !w.draftCloseChanged(closing) {
		exclude = closing.exclude
	}
	for _, s := range w.draftStates() {
		if s != nil {
			s.capture(w.draftViews(exclude, s == w.standaloneDrafts))
			if s.latest.Sequence != s.committed {
				err = errors.Join(err, s.owner.Flush(s.latest))
			}
		}
	}
	return err
}

func (w *Workbench) draftsWritten(s *draftState, sequence uint64, err error) {
	if (w.drafts != s && w.standaloneDrafts != s) || w.shutDown || s.writing != sequence {
		return
	}
	s.writing = 0
	if err != nil {
		s.failed = sequence
		msg := locales.DraftWriteFailed(err.Error())
		w.logf(outputApp, true, msg)
		w.toast(msg)
		if closing := w.draftClosing; closing != nil && closing.writes(s) {
			w.draftClosing = nil
			closing.cancelClose()
		}
	} else {
		s.committed = sequence
	}
	w.syncDrafts()
}

func (w *Workbench) closeAfterDrafts(req *closeRequest) {
	closing := &draftClose{
		closeRequest: req,
		before:       make(map[int]reloadSnapshot, len(req.ids)),
		keep:         make(map[*editor.Buffer]*draftState),
	}
	if req.approve != nil {
		closing.prompts = w.dirtyTabsForClose(req.ids, true)
	}
	discarded := make(map[*editor.Buffer]bool)
	for _, id := range req.dirty {
		if tab := w.tab(id); tab.isUntitled() && tab.st != nil {
			discarded[tab.st.Buffer] = true
		}
	}
	for _, id := range req.ids {
		tab := w.tab(id)
		if tab != nil && (req.approve == nil || tab.isUntitled() || slices.Contains(closing.prompts, id)) {
			closing.before[id] = snapshotReload(tab)
		}
		if s := w.untitledDraftStore(tab); req.saveSession && s != nil && !discarded[tab.st.Buffer] {
			closing.keep[tab.st.Buffer] = s
		} else if req.approve == nil {
			closing.exclude = append(closing.exclude, id)
		}
	}
	w.draftClosing = closing
	// Retrying an explicit close may retry the same snapshot after a write error.
	for _, s := range w.draftStates() {
		if s != nil && closing.writes(s) {
			s.failed = 0
		}
	}
	w.syncDrafts()
}

// A quit approval persists the live snapshot for stores with untitled drafts.
// Other windows can still cancel quit, so approved discards are deferred.
func (req *draftClose) writes(s *draftState) bool {
	if req.approve == nil {
		return true
	}
	for _, keep := range req.keep {
		if keep == s {
			return true
		}
	}
	return false
}

// Keep committed untitled drafts in later snapshots after their tabs are gone.
func (s *draftState) retain(keep map[*editor.Buffer]*draftState) {
	for i, view := range s.views {
		if keep[view.buffer] == s {
			view.data.Text = view.buffer.String()
			retained := draftView{data: view.data}
			s.retained = append(s.retained, retained)
			s.views[i] = retained
		}
	}
}

func (w *Workbench) draftCloseChanged(req *draftClose) bool {
	if !req.canProceed() {
		return true
	}
	if req.saveSession && !slices.Equal(req.ids, w.tabIDs()) {
		return true
	}
	if w.closeBlocked(req.closeRequest) ||
		req.approve != nil && !slices.Equal(req.prompts, w.dirtyTabsForClose(req.ids, true)) {
		return true
	}
	for id, old := range req.before {
		t := w.tab(id)
		if t == nil {
			continue
		}
		now := snapshotReload(t)
		if !sameAutoSaveRevision(old, now) || old.deleted != now.deleted ||
			old.conflict != now.conflict || old.force != now.force {
			return true
		}
		if t.st != nil && req.keep[t.st.Buffer] != nil && req.keep[t.st.Buffer] != w.untitledDraftStore(t) {
			return true
		}
	}
	return false
}

func (w *Workbench) draftsNeedClose() bool {
	for _, s := range w.draftStates() {
		if s != nil && (s.writing != 0 || len(s.views) > len(s.retained) || s.latest.Sequence != s.committed) {
			return true
		}
	}
	return false
}
