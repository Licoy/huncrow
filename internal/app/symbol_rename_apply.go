package app

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/workspace"
)

type renameBuffer struct {
	path             string
	pathGen, version uint64
	buf              *editor.Buffer
}

func renameSnapshot(t *docTab) renameBuffer {
	return renameBuffer{path: t.path, pathGen: t.pathGen, version: t.st.Buffer.Version(), buf: t.st.Buffer}
}

type renameBatch struct {
	ws      *workspace.Workspace
	edit    lsp.WorkspaceEdit
	started time.Time
	buffers map[*docTab]renameBuffer
	stamps  map[string]document.Stamp
}

// Snapshot before dispatch, including inactive editors. A server may return
// unversioned edits for any of them.
func (w *Workbench) newRenameBatch() renameBatch {
	batch := renameBatch{
		ws: w.ws, started: time.Now(),
		buffers: make(map[*docTab]renameBuffer),
		stamps:  make(map[string]document.Stamp),
	}
	for _, t := range w.tabs {
		if t.kind == kindText && t.st != nil && t.st.Buffer != nil && t.path != "" {
			batch.buffers[t] = renameSnapshot(t)
			batch.stamps[batch.pathKey(t.path)] = t.stamp
		}
	}
	return batch
}

func (b renameBatch) pathKey(path string) string {
	if b.ws.Style().CaseSensitive() {
		return path
	}
	return strings.ToLower(path)
}

// Run both before showing the preview and immediately before committing.
// A tab that was closed, opened, reloaded or edited invalidates its target.
func (w *Workbench) planRename(batch renameBatch) (workspaceEditPlan, error) {
	if w.ws != batch.ws {
		return workspaceEditPlan{}, lsp.ErrStaleRename
	}
	plan, err := w.planWorkspaceEdit(batch.edit)
	if err != nil {
		return workspaceEditPlan{}, err
	}
	for _, item := range plan.open {
		for _, t := range item.tabs {
			if t.scope != w.ws || batch.buffers[t] != renameSnapshot(t) || t.st.Buffer != item.buf ||
				batch.stamps[batch.pathKey(t.path)] != t.stamp || t.saving || w.tree.changingPath(t.path) {
				return workspaceEditPlan{}, lsp.ErrStaleRename
			}
			if t.deleted || t.conflict || t.force {
				return workspaceEditPlan{}, codeActionApplyError{kind: applyErrConflict, path: t.path}
			}
		}
	}
	for _, fe := range plan.unopened {
		if _, wasOpen := batch.stamps[batch.pathKey(fe.Path)]; wasOpen || w.tree.changingPath(fe.Path) {
			return workspaceEditPlan{}, lsp.ErrStaleRename
		}
	}
	return plan, nil
}

func (w *Workbench) applyRename(r *symbolRename, batch renameBatch) {
	w.runRenameStep(r, func(ctx context.Context) (func(), error) {
		docs, err := batch.loadTargets(ctx)
		return func() {
			if err := w.commitSymbolRename(batch, docs); err != nil {
				w.renameError(err)
				return
			}
			w.cancelSymbolRename()
		}, err
	})
}

// The worker reads only immutable snapshots. Open editors may have unsaved
// text, so compare their disk stamps, not their current text, to disk.
func (b renameBatch) loadTargets(ctx context.Context) (map[string]*document.Doc, error) {
	unopened := make(map[string]*document.Doc)
	resolved := make(map[string]bool)
	for _, fe := range b.edit.Files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f := document.File{Path: fe.Path, Workspace: b.ws}
		doc, err := f.Load(document.LoadOptions{Context: ctx, TextOnly: true})
		if err != nil {
			return nil, err
		}
		if doc.Kind != document.Text || doc.ReadOnly || doc.Lossy || longestLine(doc.Text) > longLineSize {
			return nil, codeActionApplyError{kind: applyErrReadOnlyTarget, path: fe.Path}
		}
		target := b.pathKey(b.ws.Style().Join(b.ws.RootFor(fe.Path), doc.Stamp.WorkspaceTarget))
		if resolved[target] {
			return nil, codeActionApplyError{kind: applyErrConflict, path: fe.Path}
		}
		resolved[target] = true
		if stamp, open := b.stamps[b.pathKey(fe.Path)]; open {
			if stamp != doc.Stamp {
				return nil, codeActionApplyError{kind: applyErrConflict, path: fe.Path}
			}
			continue
		}
		// Closed documents are usually unversioned. Reject local writes during
		// the request as well as any difference from the decoded server edit.
		if doc.Text != fe.Text || (!b.ws.IsRemote() && doc.Stamp.ModTime.After(b.started)) {
			return nil, codeActionApplyError{kind: applyErrConflict, path: fe.Path}
		}
		unopened[fe.Path] = doc
	}
	return unopened, nil
}

// Only after every read and precondition succeeds, open missing files in the
// background and apply the same undoable buffer transaction to every target.
// Saving stays on the normal editor path with the original conflict stamps.
func (w *Workbench) commitSymbolRename(batch renameBatch, docs map[string]*document.Doc) error {
	plan, err := w.planRename(batch)
	if err != nil {
		return err
	}
	for _, fe := range plan.unopened {
		if doc := docs[fe.Path]; doc == nil || doc.Kind != document.Text || doc.ReadOnly || doc.Lossy || doc.Text != fe.Text {
			return lsp.ErrStaleRename
		}
	}
	for _, fe := range plan.unopened {
		t := &docTab{id: w.nextID, group: w.activeGroup, path: fe.Path, scope: w.ws, access: workspaceDocument, mdOutlineOpen: w.initialMarkdownOutline(fe.Path)}
		w.nextID++
		w.tabs = slices.Insert(w.tabs, w.insertIndexForGroup(t.group), t)
		w.loaded(t, docs[fe.Path], nil, false, nil, false)
		plan.open = append(plan.open, openFileEditPlan{fe: fe, tabs: []*docTab{t}, buf: t.st.Buffer})
	}
	if err := w.commitOpenEdits(plan); err != nil {
		return err
	}
	for _, item := range plan.open {
		for _, t := range item.tabs {
			t.preview = false
		}
	}
	return nil
}
