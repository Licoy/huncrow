package app

import (
	"context"
	"slices"
	"sync/atomic"
	"time"
	"weak"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/vim"
)

type vimWindow struct {
	active   *vimView
	register vim.Register
	bufferID map[weak.Pointer[editor.Buffer]]vim.BufferID
	bar      vimCommandBarState
}

var nextVimBufferID atomic.Uint64
var nextVimViewID atomic.Uint64

type vimView struct {
	vimEditor
	w                *Workbench
	viewID           ViewID
	session          vim.Session
	prompt           ui.Handle
	promptGen        uint64
	bodyFocused      bool
	promptFocused    bool
	focusLost        bool
	hostNoIME        bool
	nativeChord      keymap.Key
	visual           vimSelectionStamp
	pendingSelection vimSelectionStamp
	mappingDeadline  time.Time
	generation       uint64
	job              *vimJob
	visibleRows      int
	writeQuit        *vimWriteQuit
	pendingAction    vim.Action
	actionGen        uint64
	notice           vim.Message
	vimSearchState
}

type vimJob struct {
	frame      vim.Frame
	selections []editor.Selection
	group      int
	cancel     context.CancelFunc
}

type VimSuspendedReason uint8

const (
	VimNotSuspended VimSuspendedReason = iota
	VimSuspendedDiff
	VimSuspendedMerge
	VimSuspendedSelectionHistory
	VimSuspendedNonEditor
	VimSuspendedColumnMode
)

func (t *docTab) vimSuspendedReason() VimSuspendedReason {
	if t != nil {
		switch t.kind {
		case kindDiff:
			return VimSuspendedDiff
		case kindMerge:
			return VimSuspendedMerge
		case kindSelectionHistory:
			return VimSuspendedSelectionHistory
		}
	}
	return VimSuspendedNonEditor
}

func (t *docTab) vimState() *editor.State {
	if t == nil || t.st == nil || t.st.Buffer == nil {
		return nil
	}
	// Diff and merge use DiffView, whose private side editors cannot expose
	// per-side input or character selections in MyGo v0.10.0.
	if t.kind == kindRevision || t.kind == kindText && t.mdMode != mdModePreview {
		return t.st
	}
	return nil
}

func (w *Workbench) vimViewFor(t *docTab) *vimView {
	st := t.vimState()
	if !w.set.EditorVimMode || w.shutDown || st == nil || w.vimColumnMode() || !w.hasTab(t) {
		return nil
	}
	if view := t.vim; view != nil {
		if view.current() {
			return view
		}
		t.resetVim()
	}
	key := weak.Make(st.Buffer)
	id := w.vim.bufferID[key]
	if id == 0 {
		if w.vim.bufferID == nil {
			w.vim.bufferID = make(map[weak.Pointer[editor.Buffer]]vim.BufferID)
		}
		for known := range w.vim.bufferID {
			if known.Value() == nil {
				delete(w.vim.bufferID, known)
			}
		}
		id = vim.BufferID(nextVimBufferID.Add(1))
		w.vim.bufferID[key] = id
	}
	t.vim = &vimView{
		vimEditor: vimEditor{tab: t, state: st, buffer: st.Buffer, id: id},
		w:         w,
		viewID:    ViewID{tab: t, instance: nextVimViewID.Add(1)}, hostNoIME: st.NoInputMethod,
	}
	w.cancelTabCompletion(t)
	st.ShowCompletions(-1, nil)
	return t.vim
}

func (v *vimView) cancelPrompt() {
	if v == nil {
		return
	}
	v.cancelSearchPreview()
	v.prompt.CancelFocus()
	v.session.CancelPrompt()
	if v.w != nil && v.w.vim.bar.promptID.View == v.viewID {
		v.w.vim.bar.clearPrompt()
	}
}

func (v *vimView) clearTransientMessage() {
	if v == nil {
		return
	}
	v.notice = vim.Message{}
	if v.session.Status().Message.Code != "" {
		v.session.Finish(vim.Result{})
	}
}

func (w *Workbench) cancelVimPromptForTab(t *docTab) {
	if t == nil {
		return
	}
	if t.vim != nil {
		t.vim.cancelPrompt()
	}
	if w.vim.bar.promptID.View.tab == t {
		w.vim.bar.clearPrompt()
	}
}

func (w *Workbench) cancelActiveVimPrompt() {
	if w.vim.active != nil {
		w.vim.active.cancelPrompt()
	}
	if t := w.activeTab(); t != nil && t.vim != nil && t.vim != w.vim.active {
		t.vim.cancelPrompt()
	}
	w.vim.bar.clearPrompt()
}

func (w *Workbench) cancelVimPromptUnless(h *ui.Handle) {
	if v := w.vim.active; v != nil && &v.prompt != h {
		v.cancelPrompt()
	}
	if t := w.activeTab(); t != nil && t.vim != nil && t.vim != w.vim.active && &t.vim.prompt != h {
		t.vim.cancelPrompt()
	}
}

func (t *docTab) resetVim() {
	if v := t.vim; v != nil {
		v.flushVimInsert()
		if v.current() && v.visualCurrent() {
			head := v.session.Status().Cursor.Head
			v.state.Select(head, head)
		}
		v.state.NoInputMethod = v.hostNoIME
		v.cancelPrompt()
		v.cancelWork()
		v.EndInsertGroup()
		v.session.Reset()
		v.notice = vim.Message{}
		v.clearHighlights()
		v.searchOutcome = VimSearchOutcome{}
		if v.w != nil && v.w.vim.active == v {
			v.w.vim.active = nil
		}
		t.vim = nil
	}
}

func (w *Workbench) resetVimViews() {
	for _, tab := range w.tabs {
		tab.resetVim()
	}
	w.vim.active = nil
	w.vim.bar.clearPrompt()
}

func (w *Workbench) vimColumnMode() bool {
	return editorSelectionModeIsColumn(w.set.EditorSelectionMode)
}

func (w *Workbench) syncVimActivity() {
	t := w.activeTab()
	var active *vimView
	if t != nil {
		active = t.vim
		if active != nil && !active.current() {
			t.resetVim()
			active = nil
		}
	}
	if old := w.vim.active; old != nil && old != active {
		old.clearTransientMessage()
		w.leaveVimFocus(old)
	}
	w.vim.active = active
	if barTab := w.vim.bar.promptID.View.tab; barTab != nil && (!w.hasTab(barTab) || barTab.vim == nil || barTab.vim.viewID != w.vim.bar.promptID.View) {
		w.vim.bar.clearPrompt()
	}
	if active != nil && active.job != nil && !active.job.matches(active) {
		active.cancelWork()
	}
}

func (w *Workbench) syncVimFocus(c *ui.Context) {
	if t := w.suppressEditorText; t != nil && !t.editorHandle.Focused(c) {
		w.suppressEditorText = nil
	}
	w.syncVimActivity()
	if v := w.vim.active; v != nil && !w.vimPromptMenuOpen(v) {
		body := v.tab.editorHandle.Focused(c)
		prompt := v.prompt.Focused(c)
		if w.hasModalOrOverlay() || !body && !prompt {
			if !v.focusLost {
				w.leaveVimFocus(v)
			}
		} else {
			v.bodyFocused, v.promptFocused, v.focusLost = body, prompt, false
		}
		v.syncHostSelection()
		w.syncVimMapping(c, v)
	}
}

// vimPromptMenuOpen reports whether the editing menu shows on v's command input,
// which keeps its prompt while the menu has the focus.
func (w *Workbench) vimPromptMenuOpen(v *vimView) bool {
	return v.promptFocused && w.editMenu.open()
}

func (w *Workbench) leaveVimFocus(v *vimView) {
	v.flushVimInsert()
	v.focusLost, v.bodyFocused, v.promptFocused = true, false, false
	v.nativeChord = keymap.Key{}
	w.pending = nil
	v.session.CancelPending()
	v.cancelPrompt()
	v.cancelWork()
	v.EndInsertGroup()
}

func (v *vimView) cancelWork() {
	if v.job != nil {
		v.job.cancel()
		v.job = nil
	}
	v.generation++
	v.session.CancelWork()
}

func (job *vimJob) matches(v *vimView) bool {
	current := v.Read()
	return current.BufferID != 0 && current.BufferID == job.frame.BufferID &&
		current.Text.Version() == job.frame.Text.Version() &&
		v.tab.group == job.group && slices.Equal(v.state.Selections(), job.selections) && !v.focusLost
}

func (w *Workbench) cancelVimInput(t *docTab, ev ui.InputEvent) {
	if t == nil || t.vim == nil {
		return
	}
	v := t.vim
	if isVimMessageDismissInput(ev) {
		v.clearTransientMessage()
	}
	if ev.Kind == ui.InputPointerDown {
		v.flushVimInsert()
		v.session.CancelPending()
		v.cancelPrompt()
		v.nativeChord = keymap.Key{}
	}
	if v.job == nil {
		return
	}
	switch ev.Kind {
	case ui.InputKeyDown, ui.InputText, ui.InputCommand, ui.InputPointerDown:
		v.cancelWork()
	}
}

func (w *Workbench) vimReadOnlyInput(t *docTab, e ui.Element) {
	if w.set.EditorVimMode && !w.vimColumnMode() && t.vimState() != nil && t.st.ReadOnly {
		e.TextCaret(ui.Rect{}).InputMethod(false)
	}
}

// executeVim is the document request entry point. Key routing is separate.
func (w *Workbench) executeVim(t *docTab, req vim.Request) error {
	v := w.vimViewFor(t)
	if v == nil && w.set.EditorVimMode && w.activeTab() == t && t != nil && (t.vimState() == nil || w.vimColumnMode()) {
		return vimError(vim.Suspended)
	}
	if v == nil || w.activeTab() != t {
		return vimError(vim.StaleSnapshot)
	}
	w.syncVimActivity()
	if req.Kind != vim.RequestNone {
		v.notice = vim.Message{}
		v.cancelWork()
	}
	err := v.session.Execute(req, vim.Host{
		Editor: v, Actions: vimActions{w: w, view: v}, Register: &w.vim.register,
		HalfPage: v.halfPage,
		Search: func(frame vim.Frame, compute func(context.Context) (vim.SearchResult, error), done func(vim.SearchResult, error)) {
			dir := req.Direction
			ctx, publish := w.startVimJob(v, frame)
			go func() {
				result, err := compute(ctx)
				publish(func() {
					done(result, err)
					if err != nil {
						v.notice = vim.Message{}
						return
					}
					if st := v.session.Status(); st.Match != nil && st.Message.Code == "" {
						v.matchVersion = frame.Text.Version()
						v.searchOutcome = VimSearchOutcome{
							Seq:       v.searchOutcome.Seq + 1,
							Direction: dir,
							Wrapped:   st.Match.Wrapped,
						}
						if st.Match.Wrapped {
							code := vimMessageSearchWrapBot
							if dir == vim.Backward {
								code = vimMessageSearchWrapTop
							}
							v.notice = vim.Message{Code: code, Severity: vim.SeverityInfo}
						} else {
							v.notice = vim.Message{}
						}
					}
				})
			}()
		},
		Resolve: func(frame vim.Frame, req vim.Request, cursor vim.CursorState, done func(vim.Target, error)) {
			ctx, publish := w.startVimJob(v, frame)
			go func() {
				target, err := vim.ResolveTargetContext(ctx, frame, req, cursor)
				publish(func() { done(target, err) })
			}()
		},
	})
	if err == nil {
		v.rememberVisual()
	}
	return err
}

func (w *Workbench) ownsVimView(v *vimView) bool {
	return !w.shutDown && w.set.EditorVimMode && !w.vimColumnMode() && w.hasTab(v.tab) && v.tab.vim == v && v.current()
}

func (w *Workbench) vimJobContext() (context.Context, context.CancelFunc) {
	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	return context.WithCancel(parent)
}

func (w *Workbench) startVimJob(v *vimView, frame vim.Frame) (context.Context, func(func())) {
	ctx, cancel := w.vimJobContext()
	v.job = &vimJob{frame: frame, selections: v.state.Selections(), group: v.tab.group, cancel: cancel}
	generation := v.generation
	return ctx, func(done func()) {
		w.update(func() {
			if v.generation != generation || v.job == nil {
				return
			}
			if !w.ownsVimView(v) || w.activeTab() != v.tab || !v.job.matches(v) {
				v.cancelWork()
				return
			}
			v.job.cancel()
			v.job = nil
			done()
			v.rememberVisual()
		})
	}
}
