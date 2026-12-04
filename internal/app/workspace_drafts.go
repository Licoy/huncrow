package app

import (
	"errors"
	"log/slog"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

type loadedDrafts struct {
	owner    *session.DraftOwner
	snapshot session.DraftSnapshot
	records  []recoveredDraft
	err      error
}

func openWorkspaceDrafts(dir string, ws *workspace.Workspace, fallback document.Encoding) loadedDrafts {
	owner, err := session.ClaimWorkspaceDrafts(dir, ws)
	return readDraftOwner(owner, err, ws, fallback)
}

func readDraftOwner(owner *session.DraftOwner, err error, ws *workspace.Workspace, fallback document.Encoding) loadedDrafts {
	if err != nil || owner == nil {
		return loadedDrafts{err: err}
	}
	snapshot, err := owner.Load()
	if err != nil {
		return loadedDrafts{owner: owner, err: err}
	}
	return loadedDrafts{owner: owner, snapshot: snapshot, records: inspectDrafts(snapshot, fallback, ws)}
}

func (w *Workbench) draftOpenError(root string, drafts loadedDrafts) string {
	if errors.Is(drafts.err, session.ErrDraftsInUse) {
		return locales.WorkspaceDraftsInUse(root)
	}
	if drafts.err != nil {
		return locales.DraftRestoreFailed(drafts.err.Error())
	}
	if w.ws == nil {
		for _, record := range drafts.records {
			tab := w.scopedTab(record.draft.Path, -1, storedDocumentAccess(record.draft.External))
			if tab != nil && tab.needsClosePrompt() {
				return locales.DraftOpenConflict(tab.name())
			}
		}
	}
	return ""
}

func (w *Workbench) closeDrafts() {
	if w.drafts != nil {
		closeDraftOwner(w.drafts.owner)
		w.drafts = nil
	}
}

func closeDraftOwner(owner *session.DraftOwner) {
	if owner != nil {
		if err := owner.Close(); err != nil {
			slog.Error("release editor drafts", "error", err)
		}
	}
}
