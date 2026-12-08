package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

const (
	actionQuickFix        = "editor.quickFix"
	actionOrganizeImports = "editor.organizeImports"

	codeActionTimeout        = 5 * time.Second
	codeActionApplyTimeout   = 5 * time.Second
	codeActionKindQuickFix   = "quickfix"
	codeActionKindRefactor   = "refactor"
	codeActionKindSource     = "source"
	codeActionKindOrgImports = "source.organizeImports"
)

// codeActionState holds the active Quick Fix overlay and in-flight code action
// request/execution state.
type codeActionState struct {
	open        bool
	gen         uint64
	applyGen    uint64
	cancel      context.CancelFunc
	applyCancel context.CancelFunc
	tab         *docTab
	tabPath     string
	tabPathGen  uint64
	bufVer      uint64
	anchorLine  int
	title       string
	items       []lsp.CodeAction
	sel         int
	list        ui.ListState
}

type applyErrKind uint8

const (
	applyErrOther applyErrKind = iota
	applyErrOutsideWorkspace
	applyErrStale
	applyErrConflict
	applyErrReadOnlyTarget
)

type codeActionApplyError struct {
	kind applyErrKind
	path string
	err  error
}

func (e codeActionApplyError) Error() string {
	if e.err != nil {
		return e.err.Error()
	}
	return fmt.Sprintf("code action apply error (%d): %s", e.kind, e.path)
}

func (e codeActionApplyError) Unwrap() error { return e.err }

type openFileEditPlan struct {
	fe   lsp.FileEdit
	tabs []*docTab
	buf  *editor.Buffer
}

type workspaceEditPlan struct {
	ws       *workspace.Workspace
	open     []openFileEditPlan
	unopened []lsp.FileEdit
}

func (w *Workbench) codeActionContext() context.Context {
	if w.trust.ctx != nil {
		return w.trust.ctx
	}
	if w.ctx != nil {
		return w.ctx
	}
	return context.Background()
}

// cancelCodeActions cancels any in-flight code action list query and hides the
// Quick Fix picker without interrupting an already-chosen apply/command job.
func (w *Workbench) cancelCodeActions() {
	ca := &w.lsp.codeActions
	ca.gen++
	if ca.cancel != nil {
		ca.cancel()
		ca.cancel = nil
	}
	ca.open = false
	ca.title = ""
	ca.items = nil
	ca.sel = 0
	ca.tab = nil
	ca.tabPath = ""
	ca.tabPathGen = 0
	ca.bufVer = 0
}

// cancelAllCodeActions cancels both code action queries and in-flight
// resolve/apply/command executions (used on LSP shutdown/restart).
func (w *Workbench) cancelAllCodeActions() {
	w.cancelCodeActions()
	ca := &w.lsp.codeActions
	ca.applyGen++
	if ca.applyCancel != nil {
		ca.applyCancel()
		ca.applyCancel = nil
	}
}

func (w *Workbench) closeCodeActionPicker(refocus bool) {
	ca := &w.lsp.codeActions
	target := ca.tab
	ca.open = false
	ca.title = ""
	ca.items = nil
	ca.sel = 0
	ca.tab = nil
	ca.tabPath = ""
	ca.tabPathGen = 0
	ca.bufVer = 0
	if refocus && target != nil && w.hasTab(target) {
		target.focusEditor = true
	}
}

// canQuickFixTab reports whether t is a writable workspace tab whose active
// language server is ready and advertises code action support.
func (w *Workbench) canQuickFixTab(t *docTab) bool {
	if !lspEligible(t) || !t.canSaveOriginal() || t.mdMode == mdModePreview ||
		t.access != workspaceDocument || w.ws == nil || w.lsp.mgr == nil || !t.lspOpen {
		return false
	}
	sup := w.lsp.mgr.CodeActionSupport(t.path)
	return sup.Ready && sup.Supported
}

// canOrganizeImportsTab reports whether t is a writable workspace tab whose
// active language server is ready and may provide source.organizeImports.
func (w *Workbench) canOrganizeImportsTab(t *docTab) bool {
	return w.canQuickFixTab(t) && w.lsp.mgr.SupportsCodeActionKind(t.path, codeActionKindOrgImports)
}

func (w *Workbench) supportsAnyCodeActionKind(path string, only []string) bool {
	if len(only) == 0 {
		return true
	}
	if w.lsp.mgr == nil {
		return false
	}
	for _, kind := range only {
		if w.lsp.mgr.SupportsCodeActionKind(path, kind) {
			return true
		}
	}
	return false
}

// requestQuickFix queries LSP code actions for t at span (or the current
// selection/caret when span is nil) and opens the Quick Fix picker.
func (w *Workbench) requestQuickFix(t *docTab, span *lsp.Range) {
	w.requestCodeActions(t, span, nil, false)
}

// runOrganizeImports runs the LSP source.organizeImports code action on t.
func (w *Workbench) runOrganizeImports(t *docTab) {
	if t == nil || t.st == nil || t.st.Buffer == nil {
		w.toast(locales.FormatErrorNoFile())
		return
	}
	span := lsp.Range{Start: 0, End: t.st.Buffer.Len()}
	w.requestCodeActions(t, &span, []string{codeActionKindOrgImports}, true)
}

func (w *Workbench) requestCodeActions(t *docTab, span *lsp.Range, only []string, autoApplySingle bool) {
	if !w.hasTab(t) || t == nil || t.path == "" || t.st == nil || t.st.Buffer == nil {
		w.toast(locales.FormatErrorNoFile())
		return
	}
	if !t.canSaveOriginal() || t.mdMode == mdModePreview {
		w.toast(locales.LspCodeActionReadOnly())
		return
	}
	if !lspEligible(t) || t.access != workspaceDocument || w.ws == nil || w.lsp.mgr == nil || !t.lspOpen {
		w.toast(locales.LspCodeActionUnavailable())
		return
	}
	sup := w.lsp.mgr.CodeActionSupport(t.path)
	if !sup.Server || !sup.Ready {
		w.toast(locales.LspCodeActionUnavailable())
		return
	}
	if !sup.Supported {
		w.toast(locales.LspCodeActionUnsupported())
		return
	}
	if len(only) > 0 && !w.supportsAnyCodeActionKind(t.path, only) {
		if autoApplySingle {
			w.toast(locales.LspCodeActionOrganizeImportsUnsupported())
		} else {
			w.toast(locales.LspCodeActionUnsupported())
		}
		return
	}

	w.syncTabDocument(t)
	w.lsp.defPicker.open = false
	w.cancelCodeActions()

	n := t.st.Buffer.Len()
	reqSpan := lsp.Range{}
	if span != nil {
		reqSpan.Start = max(0, min(span.Start, n))
		reqSpan.End = max(reqSpan.Start, min(span.End, n))
	} else {
		sel := t.st.Selection()
		reqSpan.Start = max(0, min(min(sel.Anchor, sel.Head), n))
		reqSpan.End = max(reqSpan.Start, min(max(sel.Anchor, sel.Head), n))
	}

	ca := &w.lsp.codeActions
	gen := ca.gen
	lspGen := w.lsp.gen
	mgr := w.lsp.mgr
	path := t.path
	pathGen := t.pathGen
	bufVer := t.st.Buffer.Version()
	anchorLine := t.st.Buffer.Pos(reqSpan.Start).Line

	ctx, cancel := context.WithTimeout(w.codeActionContext(), codeActionTimeout)
	ca.cancel = cancel
	opts := lsp.CodeActionOptions{
		Only:        only,
		TriggerKind: lsp.CodeActionTriggerInvoked,
	}

	go func() {
		defer cancel()
		res, err := mgr.CodeActions(ctx, path, reqSpan, opts)
		w.update(func() {
			if w.shutDown || lspGen != w.lsp.gen || w.lsp.codeActions.gen != gen {
				return
			}
			w.lsp.codeActions.cancel = nil
			if !w.hasTab(t) || t.path != path || t.pathGen != pathGen ||
				t.st == nil || t.st.Buffer == nil || t.st.Buffer.Version() != bufVer {
				return
			}
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				w.logf(outputLSP, true, locales.LspCodeActionLogFailed(w.relPath(path), err.Error()))
				w.toast(codeActionErrorToast(err, autoApplySingle))
				return
			}
			if len(res.Actions) == 0 {
				if autoApplySingle {
					w.toast(locales.LspCodeActionOrganizeImportsNone())
				} else {
					w.toast(locales.LspCodeActionNone())
				}
				return
			}
			if autoApplySingle && len(res.Actions) == 1 {
				w.executeCodeActionWithNoOp(t, res.Actions[0], locales.LspCodeActionOrganizeImportsNone())
				return
			}
			if w.splitOpen && t.group != w.activeGroup {
				w.setActiveGroup(t.group)
			}
			ca := &w.lsp.codeActions
			ca.open = true
			ca.tab = t
			ca.tabPath = path
			ca.tabPathGen = pathGen
			ca.bufVer = bufVer
			ca.anchorLine = anchorLine
			if autoApplySingle {
				ca.title = locales.ActionEditorOrganizeImports()
			} else {
				ca.title = ""
			}
			ca.items = res.Actions
			ca.sel = 0
			ca.list.ScrollIntoView(0)
		})
	}()
}

func codeActionErrorToast(err error, organizeImports bool) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return locales.LspCodeActionTimeout()
	case errors.Is(err, lsp.ErrUnsupported):
		if organizeImports {
			return locales.LspCodeActionOrganizeImportsUnsupported()
		}
		return locales.LspCodeActionUnsupported()
	default:
		return locales.LspCodeActionFailed(err.Error())
	}
}

func (w *Workbench) formatApplyError(err error) string {
	var ae codeActionApplyError
	if errors.As(err, &ae) {
		switch ae.kind {
		case applyErrOutsideWorkspace:
			return locales.LspCodeActionOutsideWorkspace()
		case applyErrStale:
			return locales.LspCodeActionStale()
		case applyErrConflict:
			return locales.LspCodeActionConflict(w.relPath(ae.path))
		case applyErrReadOnlyTarget:
			return locales.LspCodeActionReadOnlyTarget(w.relPath(ae.path))
		}
	}
	switch {
	case errors.Is(err, workspace.ErrOutsideWorkspace), errors.Is(err, fsutil.ErrOutside):
		return locales.LspCodeActionOutsideWorkspace()
	case errors.Is(err, document.ErrConflict):
		return locales.LspCodeActionApplyFailed(err.Error())
	default:
		return locales.LspCodeActionApplyFailed(err.Error())
	}
}

// executeCodeAction resolves (when needed), applies the WorkspaceEdit, and runs
// the optional Command for a chosen code action.
func (w *Workbench) executeCodeAction(t *docTab, action lsp.CodeAction) {
	w.executeCodeActionWithNoOp(t, action, "")
}

func (w *Workbench) executeCodeActionWithNoOp(t *docTab, action lsp.CodeAction, noOpToast string) {
	if w.lsp.mgr == nil || w.ws == nil || !w.hasTab(t) || t.st == nil {
		w.toast(locales.LspCodeActionUnavailable())
		return
	}
	w.syncTabDocument(t)

	ca := &w.lsp.codeActions
	ca.applyGen++
	if ca.applyCancel != nil {
		ca.applyCancel()
		ca.applyCancel = nil
	}
	applyGen := ca.applyGen
	lspGen := w.lsp.gen
	mgr := w.lsp.mgr
	path := t.path
	label := action.Title
	if label == "" {
		label = locales.LspCodeActionTitle()
	}
	support := mgr.CodeActionSupport(path)

	needsResolve := action.Edit == nil && support.Resolve && action.NeedsResolve()
	if !needsResolve {
		w.applyResolvedCodeAction(lspGen, applyGen, mgr, path, label, action, noOpToast)
		return
	}

	ctx, cancel := context.WithTimeout(w.codeActionContext(), codeActionTimeout)
	ca.applyCancel = cancel
	go func() {
		defer cancel()
		resolved, err := mgr.ResolveCodeAction(ctx, path, action)
		w.update(func() {
			if w.shutDown || lspGen != w.lsp.gen || w.lsp.codeActions.applyGen != applyGen {
				return
			}
			w.lsp.codeActions.applyCancel = nil
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				w.logf(outputLSP, true, locales.LspCodeActionLogFailed(w.relPath(path), err.Error()))
				w.toast(codeActionErrorToast(err, false))
				return
			}
			w.applyResolvedCodeAction(lspGen, applyGen, mgr, path, label, resolved, noOpToast)
		})
	}()
}

func (w *Workbench) applyResolvedCodeAction(lspGen, applyGen uint64, mgr *lsp.Manager, path, label string, action lsp.CodeAction, noOpToast string) {
	runCmd := func() {
		if action.Command == nil {
			return
		}
		cmd := *action.Command
		ctx, cancel := context.WithTimeout(w.codeActionContext(), codeActionTimeout)
		w.lsp.codeActions.applyCancel = cancel
		go func() {
			defer cancel()
			err := mgr.ExecuteCommand(ctx, path, cmd)
			if err == nil || errors.Is(err, context.Canceled) {
				return
			}
			w.update(func() {
				if w.shutDown || lspGen != w.lsp.gen || w.lsp.codeActions.applyGen != applyGen {
					return
				}
				w.lsp.codeActions.applyCancel = nil
				w.logf(outputLSP, true, locales.LspCodeActionLogFailed(w.relPath(path), err.Error()))
				w.toast(codeActionErrorToast(err, false))
			})
		}()
	}

	hasEdits := action.Edit != nil && len(action.Edit.Files) > 0
	if !hasEdits && action.Command == nil {
		if noOpToast != "" {
			w.toast(noOpToast)
		}
		return
	}
	if !hasEdits {
		runCmd()
		return
	}

	w.applyWorkspaceEditAsync(lspGen, applyGen, label, *action.Edit, runCmd)
}

func (w *Workbench) applyWorkspaceEditAsync(lspGen, applyGen uint64, label string, edit lsp.WorkspaceEdit, onApplied func()) {
	plan, err := w.planWorkspaceEdit(edit)
	if err != nil {
		reason := w.formatApplyError(err)
		w.logf(outputLSP, true, locales.LspCodeActionLogApplyFailed(label, reason))
		w.toast(reason)
		return
	}
	if len(plan.unopened) == 0 {
		if err := w.commitOpenEdits(plan); err != nil {
			reason := w.formatApplyError(err)
			w.logf(outputLSP, true, locales.LspCodeActionLogApplyFailed(label, reason))
			w.toast(reason)
			return
		}
		if onApplied != nil {
			onApplied()
		}
		return
	}

	ctx, cancel := context.WithTimeout(w.codeActionContext(), codeActionApplyTimeout)
	w.lsp.codeActions.applyCancel = cancel
	go func() {
		defer cancel()
		saved, diskErr := applyUnopenedFileEdits(ctx, plan.ws, plan.unopened)
		w.update(func() {
			if w.shutDown || lspGen != w.lsp.gen || w.lsp.codeActions.applyGen != applyGen {
				return
			}
			w.lsp.codeActions.applyCancel = nil
			if diskErr != nil {
				if errors.Is(diskErr, context.Canceled) {
					return
				}
				reason := w.formatApplyError(diskErr)
				w.logf(outputLSP, true, locales.LspCodeActionLogApplyFailed(label, reason))
				w.toast(reason)
				return
			}
			if err := w.commitOpenEdits(plan); err != nil {
				reason := w.formatApplyError(err)
				w.logf(outputLSP, true, locales.LspCodeActionLogApplyFailed(label, reason))
				w.toast(reason)
				return
			}
			if saved > 0 {
				w.toast(locales.LspCodeActionAppliedFiles(saved))
			}
			if onApplied != nil {
				onApplied()
			}
		})
	}()
}

// handleLSPApplyEdit services server-initiated workspace/applyEdit requests.
// It runs on a background goroutine from lsp.Manager and marshals UI-thread
// checks and buffer edits through w.update with a bounded timeout.
func (w *Workbench) handleLSPApplyEdit(gen uint64, label string, edit lsp.WorkspaceEdit) (bool, string) {
	if label == "" {
		label = locales.LspCodeActionTitle()
	}

	type phase1Result struct {
		applied  bool
		reason   string
		needDisk bool
		plan     workspaceEditPlan
		ctx      context.Context
	}

	ch1 := make(chan phase1Result, 1)
	w.update(func() {
		if w.shutDown || gen != w.lsp.gen || w.ws == nil {
			ch1 <- phase1Result{reason: locales.LspCodeActionUnavailable()}
			return
		}
		plan, err := w.planWorkspaceEdit(edit)
		if err != nil {
			reason := w.formatApplyError(err)
			w.logf(outputLSP, true, locales.LspCodeActionLogApplyFailed(label, reason))
			w.toast(reason)
			ch1 <- phase1Result{reason: reason}
			return
		}
		if len(plan.unopened) == 0 {
			if err := w.commitOpenEdits(plan); err != nil {
				reason := w.formatApplyError(err)
				w.logf(outputLSP, true, locales.LspCodeActionLogApplyFailed(label, reason))
				w.toast(reason)
				ch1 <- phase1Result{reason: reason}
				return
			}
			ch1 <- phase1Result{applied: true}
			return
		}
		ch1 <- phase1Result{needDisk: true, plan: plan, ctx: w.codeActionContext()}
	})

	timer := time.NewTimer(codeActionApplyTimeout)
	defer timer.Stop()
	var r1 phase1Result
	select {
	case r1 = <-ch1:
	case <-timer.C:
		return false, locales.LspCodeActionTimeout()
	}
	if !r1.needDisk {
		return r1.applied, r1.reason
	}

	ctx, cancel := context.WithTimeout(r1.ctx, codeActionApplyTimeout)
	defer cancel()
	saved, diskErr := applyUnopenedFileEdits(ctx, r1.plan.ws, r1.plan.unopened)

	type phase2Result struct {
		applied bool
		reason  string
	}
	ch2 := make(chan phase2Result, 1)
	w.update(func() {
		if w.shutDown || gen != w.lsp.gen {
			ch2 <- phase2Result{reason: locales.LspCodeActionUnavailable()}
			return
		}
		if diskErr != nil {
			reason := w.formatApplyError(diskErr)
			w.logf(outputLSP, true, locales.LspCodeActionLogApplyFailed(label, reason))
			w.toast(reason)
			ch2 <- phase2Result{reason: reason}
			return
		}
		if err := w.commitOpenEdits(r1.plan); err != nil {
			reason := w.formatApplyError(err)
			w.logf(outputLSP, true, locales.LspCodeActionLogApplyFailed(label, reason))
			w.toast(reason)
			ch2 <- phase2Result{reason: reason}
			return
		}
		if saved > 0 {
			w.toast(locales.LspCodeActionAppliedFiles(saved))
		}
		ch2 <- phase2Result{applied: true}
	})

	timer2 := time.NewTimer(codeActionApplyTimeout)
	defer timer2.Stop()
	select {
	case r2 := <-ch2:
		return r2.applied, r2.reason
	case <-timer2.C:
		return false, locales.LspCodeActionTimeout()
	}
}

// planWorkspaceEdit validates every target file on the UI thread without
// performing disk I/O and partitions targets into open buffers and unopened
// workspace files.
func (w *Workbench) planWorkspaceEdit(edit lsp.WorkspaceEdit) (workspaceEditPlan, error) {
	if w.ws == nil {
		return workspaceEditPlan{}, codeActionApplyError{kind: applyErrOutsideWorkspace}
	}
	roots := w.ws.Roots()
	style := w.pathStyle()
	plan := workspaceEditPlan{ws: w.ws}

	for _, fe := range edit.Files {
		inAnyRoot := false
		if fe.Path != "" {
			for _, root := range roots {
				if pathLexicallyInsideWithStyle(style, fe.Path, root) {
					inAnyRoot = true
					break
				}
			}
		}
		if !inAnyRoot {
			return workspaceEditPlan{}, codeActionApplyError{kind: applyErrOutsideWorkspace, path: fe.Path}
		}
		if err := validateTextEdits(fe.Text, fe.Edits); err != nil {
			return workspaceEditPlan{}, err
		}
		tabs := w.openTabsMatchingPath(fe.Path)
		if len(tabs) > 0 {
			var sharedBuf *editor.Buffer
			for _, t := range tabs {
				if t.access != workspaceDocument {
					return workspaceEditPlan{}, codeActionApplyError{kind: applyErrOutsideWorkspace, path: fe.Path}
				}
				if t.kind != kindText || t.st == nil || t.st.Buffer == nil || !t.canSaveOriginal() {
					return workspaceEditPlan{}, codeActionApplyError{kind: applyErrReadOnlyTarget, path: fe.Path}
				}
				if sharedBuf == nil {
					sharedBuf = t.st.Buffer
				}
				if !matchesSavedText(t.st.Buffer, fe.Text) {
					return workspaceEditPlan{}, codeActionApplyError{kind: applyErrStale, path: fe.Path}
				}
			}
			plan.open = append(plan.open, openFileEditPlan{fe: fe, tabs: tabs, buf: sharedBuf})
		} else {
			plan.unopened = append(plan.unopened, fe)
		}
	}
	return plan, nil
}

// commitOpenEdits re-verifies every planned open buffer and applies all edits
// as one Undo step per buffer, then synchronizes open tabs with LSP.
func (w *Workbench) commitOpenEdits(plan workspaceEditPlan) error {
	for _, item := range plan.open {
		if item.buf == nil {
			return codeActionApplyError{kind: applyErrReadOnlyTarget, path: item.fe.Path}
		}
		alive := false
		for _, t := range item.tabs {
			if !w.hasTab(t) {
				continue
			}
			if t.kind != kindText || t.st == nil || t.st.Buffer != item.buf || !t.canSaveOriginal() {
				return codeActionApplyError{kind: applyErrReadOnlyTarget, path: item.fe.Path}
			}
			alive = true
		}
		if !alive {
			return codeActionApplyError{kind: applyErrStale, path: item.fe.Path}
		}
		if !matchesSavedText(item.buf, item.fe.Text) {
			return codeActionApplyError{kind: applyErrStale, path: item.fe.Path}
		}
	}

	editedBufs := make(map[*editor.Buffer]bool, len(plan.open))
	for _, item := range plan.open {
		if len(item.fe.Edits) == 0 {
			continue
		}
		if !editedBufs[item.buf] {
			item.buf.Edit(toEditorEdits(item.fe.Edits)...)
			editedBufs[item.buf] = true
		}
		for _, t := range item.tabs {
			if w.hasTab(t) {
				w.syncTabDocument(t)
			}
		}
	}
	return nil
}

func (w *Workbench) openTabsMatchingPath(path string) []*docTab {
	if path == "" {
		return nil
	}
	style := w.pathStyle()
	var out []*docTab
	for _, t := range w.tabs {
		if t.path != "" && style.Equal(t.path, path) {
			out = append(out, t)
		}
	}
	return out
}

// applyUnopenedFileEdits loads, validates, and atomically saves all unopened
// workspace files with Stamp conflict checks.
func applyUnopenedFileEdits(ctx context.Context, ws *workspace.Workspace, files []lsp.FileEdit) (int, error) {
	if ws == nil {
		return 0, codeActionApplyError{kind: applyErrOutsideWorkspace}
	}
	type preparedFile struct {
		file     document.File
		doc      *document.Doc
		newText  string
		hasEdits bool
	}
	prepared := make([]preparedFile, 0, len(files))

	for _, fe := range files {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		f := document.File{Path: fe.Path, Workspace: ws}
		doc, err := f.Load(document.LoadOptions{})
		if err != nil {
			if errors.Is(err, workspace.ErrOutsideWorkspace) || errors.Is(err, fsutil.ErrOutside) {
				return 0, codeActionApplyError{kind: applyErrOutsideWorkspace, path: fe.Path, err: err}
			}
			return 0, err
		}
		if doc.Kind != document.Text {
			return 0, document.ErrNotText
		}
		if doc.ReadOnly || doc.Lossy {
			return 0, codeActionApplyError{kind: applyErrReadOnlyTarget, path: fe.Path, err: document.ErrReadOnly}
		}
		if doc.Text != fe.Text {
			return 0, codeActionApplyError{kind: applyErrStale, path: fe.Path}
		}
		newText, err := applyTextEdits(doc.Text, fe.Edits)
		if err != nil {
			return 0, err
		}
		prepared = append(prepared, preparedFile{
			file:     f,
			doc:      doc,
			newText:  newText,
			hasEdits: len(fe.Edits) > 0,
		})
	}

	saved := 0
	for _, item := range prepared {
		if !item.hasEdits {
			continue
		}
		if err := ctx.Err(); err != nil {
			return saved, err
		}
		_, err := item.file.Save(item.newText, item.doc.Encoding, item.doc.EOL, item.doc.Stamp, document.SaveOptions{
			Context:        ctx,
			SourceEncoding: item.doc.Encoding,
		})
		if err != nil {
			switch {
			case errors.Is(err, document.ErrConflict):
				return saved, codeActionApplyError{kind: applyErrConflict, path: item.file.Path, err: err}
			case errors.Is(err, workspace.ErrOutsideWorkspace), errors.Is(err, fsutil.ErrOutside):
				return saved, codeActionApplyError{kind: applyErrOutsideWorkspace, path: item.file.Path, err: err}
			case errors.Is(err, document.ErrReadOnly):
				return saved, codeActionApplyError{kind: applyErrReadOnlyTarget, path: item.file.Path, err: err}
			default:
				return saved, err
			}
		}
		saved++
	}
	return saved, nil
}

func pathLexicallyInside(path, root string) bool {
	return pathLexicallyInsideWithStyle(fsutil.LocalStyle(), path, root)
}

func pathLexicallyInsideWithStyle(style fsutil.PathStyle, path, root string) bool {
	if path == "" || root == "" {
		return false
	}
	cleanPath := style.Clean(path)
	cleanRoot := style.Clean(root)
	if !style.IsAbs(cleanPath) || !style.IsAbs(cleanRoot) {
		return false
	}
	if style.Equal(cleanPath, cleanRoot) {
		return false
	}
	for cur := style.Dir(cleanPath); ; {
		if style.Equal(cur, cleanRoot) {
			return true
		}
		parent := style.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

func normalizeEditText(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func validateTextEdits(text string, edits []lsp.TextEdit) error {
	prevEnd := 0
	for i, e := range edits {
		if e.Start < 0 || e.End < e.Start || e.End > len(text) {
			return fmt.Errorf("code action edit %d out of range [%d, %d) for %d-byte document", i, e.Start, e.End, len(text))
		}
		if e.Start < prevEnd {
			return fmt.Errorf("code action edit %d overlaps previous edit at byte %d", i, e.Start)
		}
		if (e.Start < len(text) && !utf8.RuneStart(text[e.Start])) || (e.End < len(text) && !utf8.RuneStart(text[e.End])) {
			return fmt.Errorf("code action edit %d splits UTF-8 rune", i)
		}
		prevEnd = e.End
	}
	return nil
}

func applyTextEdits(text string, edits []lsp.TextEdit) (string, error) {
	if err := validateTextEdits(text, edits); err != nil {
		return "", err
	}
	if len(edits) == 0 {
		return text, nil
	}
	var b strings.Builder
	b.Grow(len(text))
	pos := 0
	for _, e := range edits {
		b.WriteString(text[pos:e.Start])
		b.WriteString(normalizeEditText(e.NewText))
		pos = e.End
	}
	b.WriteString(text[pos:])
	return b.String(), nil
}

func toEditorEdits(edits []lsp.TextEdit) []editor.Edit {
	out := make([]editor.Edit, len(edits))
	for i, e := range edits {
		out[i] = editor.Edit{Start: e.Start, End: e.End, Text: normalizeEditText(e.NewText)}
	}
	return out
}

func codeActionIcon(kind string) *ui.SVG {
	switch {
	case kind == codeActionKindRefactor || strings.HasPrefix(kind, codeActionKindRefactor+"."):
		return icons.Wrench
	case kind == codeActionKindSource || strings.HasPrefix(kind, codeActionKindSource+"."):
		return icons.Code
	default:
		return icons.Thinking
	}
}

func codeActionKindLabel(kind string) string {
	switch {
	case kind == codeActionKindQuickFix || strings.HasPrefix(kind, codeActionKindQuickFix+"."):
		return locales.LspCodeActionKindQuickFix()
	case kind == codeActionKindRefactor || strings.HasPrefix(kind, codeActionKindRefactor+"."):
		return locales.LspCodeActionKindRefactor()
	case kind == codeActionKindSource || strings.HasPrefix(kind, codeActionKindSource+"."):
		return locales.LspCodeActionKindSource()
	default:
		return ""
	}
}

// codeActionAnchorRect computes a window-space anchor rectangle on the cursor
// line inside t.editorBounds so AttachTo can position the Quick Fix overlay
// below the line, flip it above near the bottom, and clamp it inside the
// viewport.
func codeActionAnchorRect(t *docTab, line int) (x, y, h float32, ok bool) {
	if t == nil || t.st == nil || t.st.Buffer == nil {
		return 0, 0, 0, false
	}
	b := t.editorBounds
	if b.W <= 0 || b.H <= 0 {
		return 0, 0, 0, false
	}
	lineCount := t.st.Buffer.LineCount()
	if lineCount <= 0 {
		return 0, 0, 0, false
	}
	line = max(0, min(line, lineCount-1))
	top := float32(t.st.LineTop(line) - t.st.ScrollY())
	bottom := float32(t.st.LineTop(line+1) - t.st.ScrollY())
	lineH := max(bottom-top, theme.FontCode)
	if top+lineH < 0 || top > b.H {
		return 0, 0, 0, false
	}
	relY := max(float32(0), min(top, max(float32(0), b.H-lineH)))
	relX := min(theme.GitGutterOffset, max(float32(0), b.W-theme.Space24))
	return b.X + relX, b.Y + relY, lineH, true
}

// codeActionPickerView renders the Quick Fix / Code Action chooser overlay.
func (w *Workbench) codeActionPickerView(c *ui.Context, p *theme.Palette, anchor ui.Element) {
	ca := &w.lsp.codeActions
	if !ca.open || len(ca.items) == 0 {
		return
	}
	if w.omni.open || w.menu.ctx || w.hasModalDialog() ||
		ca.tab == nil || !w.hasTab(ca.tab) ||
		ca.tab.st == nil || ca.tab.st.Buffer == nil ||
		ca.tab.path != ca.tabPath || ca.tab.pathGen != ca.tabPathGen ||
		ca.tab.st.Buffer.Version() != ca.bufVer {
		w.closeCodeActionPicker(false)
		return
	}
	if ca.sel < 0 || ca.sel >= len(ca.items) {
		ca.sel = 0
	}
	title := ca.title
	if title == "" {
		title = locales.LspCodeActionTitle()
	}
	items := ca.items
	chosen := -1

	ui.Overlay(c, func() {
		var panel ui.Element
		if ax, ay, ah, ok := codeActionAnchorRect(ca.tab, ca.anchorLine); ok {
			lineAnchor := ui.Box(c.Key("lsp-code-action-anchor")).Absolute().
				Left(ax).Top(ay).Size(theme.Hairline, ah).PassThrough()
			panel = ui.Column(c.Key("lsp-code-action-picker")).
				AttachTo(lineAnchor, ui.AnchorBottomStart, ui.AnchorTopStart).
				AttachEdgeMargin(theme.Space8).
				Margin(theme.Space4, 0, theme.Space4, 0)
		} else {
			panel = ui.Column(c.Key("lsp-code-action-picker")).
				AttachTo(anchor, ui.AnchorTop, ui.AnchorTop).
				AttachEdgeMargin(theme.Space8).
				Margin(theme.Space12, 0, 0, 0)
		}

		panel.Width(theme.DefPickerWidth).AlignItems(ui.Stretch).
			Background(p.Elev).Border(theme.Hairline, p.Line).Radius(theme.RadiusL).Clip().
			Role(ui.RoleDialog).Label(title)
		theme.ShadowPopover.On(panel, p)

		panel.Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(theme.Space6).Padding(theme.Space8, theme.Space12).Children(func() {
				ui.Icon(c, icons.Thinking).FontSize(theme.IconSmall).TextColor(p.AccentText).Shrink(0)
				ui.Text(c, title).FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).TextColor(p.Text2)
			})
			ui.Box(c).Height(theme.Hairline).Background(p.Line)

			ca.list.Label = func(i int) string {
				if i < 0 || i >= len(items) {
					return ""
				}
				return items[i].Title
			}
			ui.List(c.Key("lsp-code-action-list"), &ca.list, len(items)).
				ItemKey(func(i int) any { return i }).
				MaxHeight(theme.DefPickerListMax).
				Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
				Label(title).AutoFocus().Rows(func(row ui.ListRow) {
				i := row.Index
				it := items[i]
				rc := row.Context
				selected := i == ca.sel

				b := ui.ButtonBase(rc).Justify(ui.Start).Height(theme.DefPickerRowHeight).Padding(0, theme.Space8).
					Gap(theme.Space8).Radius(theme.RadiusS).AlignItems(ui.Center).Cursor(ui.CursorPointer).
					Label(it.Title).Selected(selected).Background(ui.Transparent)
				if row.Hovered() || b.Hovered() {
					b.Background(p.Hover)
				}
				textColor := p.Text
				iconColor := p.Text2
				metaColor := p.Text3
				if selected {
					b.Background(p.Select)
					textColor = p.AccentText
					iconColor = p.AccentText
					metaColor = p.AccentText
				}
				b.Children(func() {
					ui.Icon(rc, codeActionIcon(it.Kind)).FontSize(theme.IconSmall).TextColor(iconColor).Shrink(0)
					ui.Text(rc, it.Title).FontSize(theme.FontSmall).
						TextColor(textColor).SingleLine().Grow(1).MinWidth(0)
					if it.IsPreferred {
						ui.Text(rc, locales.LspCodeActionPreferred()).FontSize(theme.FontCaption).
							TextColor(p.AccentText).SingleLine().Shrink(0)
					} else if kindLabel := codeActionKindLabel(it.Kind); kindLabel != "" {
						ui.Text(rc, kindLabel).FontSize(theme.FontCaption).
							TextColor(metaColor).SingleLine().Shrink(0)
					}
				})
				if b.Clicked() {
					chosen = i
				}
			})
		})

		switch {
		case panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape):
			w.closeCodeActionPicker(true)
		case panel.OverlayShortcut(0, ui.KeyDown):
			ca.sel = (ca.sel + 1) % len(items)
			ca.list.ScrollIntoView(ca.sel)
		case panel.OverlayShortcut(0, ui.KeyUp):
			ca.sel = (ca.sel - 1 + len(items)) % len(items)
			ca.list.ScrollIntoView(ca.sel)
		case panel.OverlayShortcut(0, ui.KeyEnter):
			if ca.sel >= 0 && ca.sel < len(items) {
				chosen = ca.sel
			}
		}
	})

	if chosen >= 0 && chosen < len(items) {
		action := items[chosen]
		target := ca.tab
		noOpToast := ""
		if ca.title == locales.ActionEditorOrganizeImports() {
			noOpToast = locales.LspCodeActionOrganizeImportsNone()
		}
		w.closeCodeActionPicker(true)
		w.executeCodeActionWithNoOp(target, action, noOpToast)
	}
}
