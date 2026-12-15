package app

import (
	"errors"
	"io/fs"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/workspace"
)

type recoveredDraft struct {
	draft session.Draft
	doc   *document.Doc
	state document.State
	err   error
}

type draftKey struct {
	path     string
	untitled int
}

func draftKeyFor(d session.Draft) draftKey {
	return draftKey{path: d.Path, untitled: d.Untitled}
}

func inspectDrafts(snapshot session.DraftSnapshot, fallback document.Encoding, ws *workspace.Workspace) []recoveredDraft {
	records := make([]recoveredDraft, 0, len(snapshot.Drafts))
	for _, draft := range snapshot.Drafts {
		record := recoveredDraft{draft: draft, state: document.Unchanged}
		if draft.Untitled > 0 {
			records = append(records, record)
			continue
		}
		file := document.File{Path: draft.Path}
		if !draft.External {
			file.Workspace = ws
		} else if ws != nil && ws.IsRemote() {
			file.Workspace = ws
			file.ExternalRemote = true
		}
		doc, err := file.Load(document.LoadOptions{
			Encoding: draft.SavedEncoding, Fallback: fallback,
		})
		switch {
		case errors.Is(err, fs.ErrNotExist):
			record.state = document.Deleted
		case err != nil:
			record.state, record.err = document.Modified, err
		default:
			record.doc = &document.Doc{Stamp: doc.Stamp, Indent: doc.Indent, ReadOnly: doc.ReadOnly, Lossy: doc.Lossy}
			target := draft.Stamp.WorkspaceTarget
			if target == "" && file.Workspace != nil && !file.ExternalRemote {
				target, _ = file.Workspace.Style().Rel(file.Workspace.Root(), draft.Path)
			}
			if draft.Stamp == (document.Stamp{}) || doc.Stamp.WorkspaceTarget != target || doc.Stamp.Size != draft.Stamp.Size ||
				doc.Stamp.Sum != draft.Stamp.Sum || doc.Kind != document.Text {
				record.state = document.Modified
			}
		}
		records = append(records, record)
	}
	return records
}

// Keep disk draft numbers while moving conflicting live buffers and their split views.
func (w *Workbench) reserveUntitledDraftNumbers(records []recoveredDraft, access documentAccess) {
	reserved := make(map[int]bool)
	for _, record := range records {
		if n := record.draft.Untitled; n > 0 {
			reserved[n] = true
		}
	}
	for _, tab := range w.tabs {
		if !reserved[tab.untitled] || (tab.access == access && w.canReuseUntitledDraftTab(tab)) {
			continue
		}
		n := w.nextUntitledNumber(reserved)
		for _, view := range append(w.peerTabs(tab), tab) {
			view.untitled = n
			if view.st != nil {
				view.st.Label = view.name()
			}
		}
	}
}

func (w *Workbench) canReuseUntitledDraftTab(tab *docTab) bool {
	return !tab.dirty() && !tab.metaDirty && !tab.langOverride && !tab.indentOverride &&
		(tab.st == nil || tab.st.Buffer.Version() == 0) && w.savingTab(tab) == nil && !w.isQueuedForSaveAs(tab)
}

func (w *Workbench) installDrafts(drafts loadedDrafts, standalone bool) {
	s := &draftState{owner: drafts.owner, committed: drafts.snapshot.Sequence, latest: drafts.snapshot}
	if standalone {
		w.standaloneDrafts = s
	} else {
		w.drafts = s
	}
	w.reserveUntitledDraftNumbers(drafts.records, untitledDocumentAccess(standalone))
	restored := make(map[draftKey]bool, len(drafts.records))
	for _, record := range drafts.records {
		w.installDraft(record, standalone)
		restored[draftKeyFor(record.draft)] = true
	}
	for _, view := range w.draftViews(nil, standalone) {
		if restored[draftKeyFor(view.data)] {
			s.views = append(s.views, view)
		}
	}
}

func (w *Workbench) installDraft(record recoveredDraft, standalone bool) {
	d := record.draft
	access := storedDocumentAccess(d.External)
	switch {
	case d.Untitled > 0:
		access = untitledDocumentAccess(standalone)
	case standalone:
		access = standaloneDocument
	}
	var views []*docTab
	for _, t := range w.tabs {
		if t.access != access {
			continue
		}
		sameUntitled := d.Untitled > 0 && t.untitled == d.Untitled
		sameFile := t.path != "" && fsutil.EqualPath(t.path, d.Path)
		if sameUntitled || sameFile {
			views = append(views, t)
		}
	}
	if len(views) == 0 {
		t := &docTab{id: w.nextID, group: w.activeGroup, path: d.Path, untitled: d.Untitled, access: access}
		t.mdOutlineOpen = w.initialMarkdownOutline(d.Path)
		if access == workspaceDocument {
			t.scope = w.ws
		}
		w.nextID++
		w.tabs = append(w.tabs, t)
		views = append(views, t)
	}
	tab := views[0]
	for _, view := range views {
		if view.st != nil {
			tab = view
			break
		}
	}
	doc := document.Doc{Text: d.Text, Encoding: d.SavedEncoding, EOL: d.SavedEOL, Stamp: d.Stamp}
	if record.doc != nil {
		doc.Indent, doc.ReadOnly, doc.Lossy = record.doc.Indent, record.doc.ReadOnly, record.doc.Lossy
		if record.state == document.Unchanged {
			doc.Stamp = record.doc.Stamp
		}
	}
	w.gen++
	tab.loadGen = w.gen
	tab.path = d.Path
	w.loaded(tab, &doc, nil, d.Untitled == 0 && longestLine(d.Text) > longLineSize, nil, tab.st != nil)
	tab.enc, tab.eol = d.Encoding, d.EOL
	tab.updateMetaDirty()
	tab.preview, tab.recovered = false, d.Untitled == 0
	tab.deleted, tab.conflict = record.state == document.Deleted, record.state == document.Modified
	tab.err = record.err
	for _, view := range views {
		if view != tab {
			w.populatePeerTab(view, tab)
			view.preview = false
			if view.goTo != nil {
				view.st.GoTo(*view.goTo)
				view.goTo = nil
			}
		}
	}
	if w.activeTab() == nil {
		w.activate(tab.id, false)
	}
}
