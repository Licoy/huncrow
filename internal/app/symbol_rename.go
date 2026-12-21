package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

const actionRenameSymbol = "editor.rename"

// All phases belong to the original editor selection and LSP generation.
type symbolRename struct {
	tab           *docTab
	source        renameBuffer
	selection     editor.Selection
	gen           uint64
	cancel        context.CancelFunc
	form          *formDialog
	target        lsp.RenameTarget
	oldName, name string
}

func (w *Workbench) renameUnavailable(t *docTab) string {
	if !lspEligible(t) || t.access != workspaceDocument || w.ws == nil || w.lsp.mgr == nil || !t.lspOpen {
		return locales.LspRenameUnavailable()
	}
	if !t.canSaveOriginal() || t.mdMode == mdModePreview {
		return locales.LspCodeActionReadOnlyTarget(w.relPath(t.path))
	}
	if t.conflict || t.deleted || t.force {
		return locales.LspCodeActionConflict(w.relPath(t.path))
	}
	ready, supported := w.lsp.mgr.RenameSupport(t.path)
	if !ready {
		return locales.LspRenameUnavailable()
	}
	if !supported {
		return locales.LspRenameUnsupported()
	}
	return ""
}

func (w *Workbench) startSymbolRename(t *docTab) {
	w.cancelSymbolRename()
	if reason := w.renameUnavailable(t); reason != "" {
		w.toast(reason)
		return
	}
	if w.activeTab() != t || w.hasModalDialog() {
		return
	}
	w.cancelCodeActions()
	w.lsp.defPicker.open = false
	w.syncTabDocument(t)
	r := &symbolRename{tab: t, source: renameSnapshot(t), selection: t.st.Selection(), gen: w.lsp.gen}
	w.lsp.rename = r
	mgr, path, offset := w.lsp.mgr, t.path, r.selection.Start()
	w.runRenameStep(r, func(ctx context.Context) (func(), error) {
		target, err := mgr.PrepareRename(ctx, path, offset)
		return func() {
			r.target = target
			w.showRenameInput(r)
		}, err
	})
}

func (w *Workbench) cancelSymbolRename() {
	r := w.lsp.rename
	if r == nil {
		return
	}
	w.lsp.rename = nil
	if r.cancel != nil {
		r.cancel()
	}
	if r.form != nil && w.form == r.form {
		w.form = nil
	}
	if w.activeTab() == r.tab {
		r.tab.focusEditor = true
	}
}

func (w *Workbench) renameCurrent(r *symbolRename) bool {
	t := r.tab
	return w.lsp.rename == r && r.gen == w.lsp.gen && w.activeTab() == t &&
		t.canSaveOriginal() && t.st.Buffer != nil && renameSnapshot(t) == r.source &&
		t.st.Selection() == r.selection && !t.conflict && !t.deleted && !t.force && t.lspOpen &&
		w.form == r.form && w.pendingClose() == nil &&
		(r.form == nil || w.lsp.mgr.RenameCurrent(r.target))
}

// Each step returns a continuation for the UI thread. Dismissal cancels even
// a running request, including a disk check after confirmation.
func (w *Workbench) runRenameStep(r *symbolRename, work func(context.Context) (func(), error)) {
	if !w.renameCurrent(r) {
		w.renameError(lsp.ErrStaleRename)
		return
	}
	if r.form != nil {
		r.form.running = true
	}
	ctx, cancel := context.WithTimeout(w.codeActionContext(), 30*time.Second)
	r.cancel = cancel
	go func() {
		defer cancel()
		next, err := work(ctx)
		if err == nil {
			err = ctx.Err()
		}
		w.update(func() {
			if w.shutDown || w.lsp.rename != r {
				return
			}
			if !w.renameCurrent(r) {
				w.renameError(lsp.ErrStaleRename)
				return
			}
			if err != nil {
				w.renameError(err)
				return
			}
			if r.form != nil {
				r.form.running = false
			}
			next()
		})
	}()
}

func (w *Workbench) renameError(err error) {
	w.cancelSymbolRename()
	var applyErr codeActionApplyError
	var msg string
	switch {
	case errors.Is(err, context.Canceled):
		return
	case errors.Is(err, context.DeadlineExceeded):
		msg = locales.LspRenameTimeout()
	case errors.Is(err, lsp.ErrCannotRename):
		msg = locales.LspRenameNoSymbol()
	case errors.Is(err, lsp.ErrUnsupported):
		msg = locales.LspRenameUnsupported()
	case errors.Is(err, lsp.ErrStaleRename):
		msg = locales.LspCodeActionStale()
	case errors.As(err, &applyErr), errors.Is(err, workspace.ErrOutsideWorkspace):
		msg = w.formatApplyError(err)
	default:
		msg = locales.LspRenameFailed(err.Error())
	}
	w.logf(outputLSP, true, msg)
	w.toast(msg)
}

func (w *Workbench) showRenameInput(r *symbolRename) {
	if w.hasModalOrOverlay() {
		w.cancelSymbolRename()
		return
	}
	r.oldName = r.target.Placeholder
	if r.oldName == "" {
		buf := r.tab.st.Buffer
		pos := buf.Pos(r.selection.Start())
		r.oldName = wordAtOffset(buf.Snapshot().Line(pos.Line), pos.Col, editorWordRuneFunc(buf.Language()))
	}
	if r.oldName == "" {
		w.renameError(lsp.ErrCannotRename)
		return
	}
	r.name = r.oldName
	var input ui.Handle
	focus := true
	d := &formDialog{id: "rename-symbol", title: locales.ActionEditorRename(), primary: locales.ActionRename()}
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		label := locales.LspRenameName()
		ui.Text(c, label).FontSize(theme.FontSmall).TextColor(p.Text2)
		d.input(c.Key("symbol-name"), p, label, &r.name, true).Bind(&input).OnSubmit(d.trySubmit)
		if focus {
			w.selectAllControl(c, &input)
			focus = false
		}
	}
	d.available = func() bool {
		return strings.TrimSpace(r.name) != "" && r.name != r.oldName && !strings.ContainsAny(r.name, "\r\n\x00")
	}
	d.submit = func() { w.requestRenameEdits(r) }
	d.cancel, d.cancelRunning = w.cancelSymbolRename, w.cancelSymbolRename
	r.form = d
	w.showForm(d)
}

func (w *Workbench) requestRenameEdits(r *symbolRename) {
	w.syncOpenDocuments()
	mgr, target, name := w.lsp.mgr, r.target, r.name
	batch := w.newRenameBatch()
	w.runRenameStep(r, func(ctx context.Context) (func(), error) {
		edit, err := mgr.Rename(ctx, target, name)
		if err != nil {
			return nil, err
		}
		slices.SortFunc(edit.Files, func(a, b lsp.FileEdit) int { return strings.Compare(a.Path, b.Path) })
		return func() {
			if len(edit.Files) == 0 {
				w.cancelSymbolRename()
				w.toast(locales.LspRenameNone())
				return
			}
			batch.edit = *edit
			if _, err := w.planRename(batch); err != nil {
				w.renameError(err)
				return
			}
			if len(edit.Files) == 1 && w.pathStyle().Equal(edit.Files[0].Path, r.source.path) {
				w.applyRename(r, batch)
				return
			}
			w.confirmRename(r, batch)
		}, nil
	})
}

func (w *Workbench) confirmRename(r *symbolRename, batch renameBatch) {
	d := &formDialog{id: "confirm-symbol-rename", title: locales.LspRenamePreview(r.oldName, r.name), primary: locales.ActionRename(), danger: true}
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		ui.Text(c, locales.LspRenameFiles(len(batch.edit.Files))).FontSize(theme.FontUI).TextColor(p.Text2)
		ui.Scroll(c).MaxHeight(theme.DialogListMax).Padding(theme.Space8, theme.ScrollbarGutter, theme.Space8, theme.Space8).
			Radius(theme.RadiusM).Background(p.Base).Border(theme.Hairline, p.Line).Gap(theme.Space4).Children(func() {
			for _, file := range batch.edit.Files {
				ui.Row(c).Gap(theme.Space8).Children(func() {
					ui.Text(c, w.relPath(file.Path)).FontSize(theme.FontUI).TextColor(p.Text).Grow(1).MinWidth(0)
					ui.Text(c, locales.LspRenameEdits(len(file.Edits))).FontSize(theme.FontSmall).TextColor(p.Text2).Shrink(0)
				})
			}
		})
	}
	d.submit = func() { w.applyRename(r, batch) }
	d.cancel, d.cancelRunning = w.cancelSymbolRename, w.cancelSymbolRename
	r.form = d
	w.showForm(d)
}
