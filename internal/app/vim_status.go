package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/vim"
)

// ViewID identifies the lifetime of one workbench editor view.
type ViewID struct {
	tab      *docTab
	instance uint64
}

// PromptID identifies a particular draft in a single editor view.
type PromptID struct {
	View       ViewID
	Generation uint64
}

// VimMultipleSelections is reported when a command needs a single caret.
const (
	VimMultipleSelections   vim.MessageCode = "MultipleSelections"
	vimMessageSaved         vim.MessageCode = "Saved"
	vimMessageSearchWrapBot vim.MessageCode = "SearchWrappedBottom"
	vimMessageSearchWrapTop vim.MessageCode = "SearchWrappedTop"
)

// VimSearchOutcome records the most recently applied Vim search on a view.
type VimSearchOutcome struct {
	Seq       uint64
	Direction vim.Direction
	Wrapped   bool
}

// VimStatus is the view state consumed by the Vim status and command UI.
type VimStatus struct {
	Enabled, Active, ReadOnly bool
	Focused, PromptFocused    bool
	MultiSelection            bool
	SuspendedReason           VimSuspendedReason
	PromptID                  PromptID
	PendingAction             vim.Action
	SearchOutcome             VimSearchOutcome
	vim.Status
}

func (w *Workbench) vimViewID(t *docTab) ViewID {
	if v := w.vimViewFor(t); v != nil {
		return v.viewID
	}
	return ViewID{tab: t}
}

func (w *Workbench) vimStatus(id ViewID) VimStatus {
	if !w.set.EditorVimMode {
		return VimStatus{}
	}
	status := VimStatus{Enabled: true, SuspendedReason: VimSuspendedNonEditor}
	if t := id.tab; t != nil && w.hasTab(t) {
		status.SuspendedReason = t.vimSuspendedReason()
		if t.vimState() != nil && w.vimColumnMode() {
			status.SuspendedReason = VimSuspendedColumnMode
		}
		if v := t.vim; v != nil && v.viewID == id && w.ownsVimView(v) {
			return v.status()
		}
	}
	return status
}

func (v *vimView) status() VimStatus {
	v.syncHostSelection()
	frame := v.Read()
	st := v.session.Status()
	if st.Message.Code == "" && v.notice.Code != "" {
		st.Message = v.notice
	}
	status := VimStatus{
		Enabled: true, Active: true, ReadOnly: frame.ReadOnly, Focused: v.bodyFocused, PromptFocused: v.promptFocused,
		MultiSelection: frame.SelectionCount > 1, PendingAction: v.pendingAction,
		SearchOutcome: v.searchOutcome, Status: st,
	}
	if status.PromptKind != vim.PromptNone {
		status.PromptID = PromptID{View: v.viewID, Generation: v.promptGen}
	}
	return status
}

func (w *Workbench) vimPrompt(id PromptID) *vimView {
	t := id.View.tab
	if t == nil || t != w.activeTab() || t.vim == nil {
		return nil
	}
	v := t.vim
	if !w.ownsVimView(v) || w.hasModalOrOverlay() && !w.vimPromptMenuOpen(v) || v.focusLost || v.viewID != id.View || v.promptGen != id.Generation ||
		v.session.Status().PromptKind == vim.PromptNone {
		return nil
	}
	if v.preview != nil && v.preview.origin != v.selectionStamp() {
		v.cancelPrompt()
		return nil
	}
	return v
}

func (w *Workbench) focusedVimPrompt(c *ui.Context) bool {
	t := w.activeTab()
	return t != nil && t.vim != nil && w.ownsVimView(t.vim) && t.vim.prompt.Focused(c) && !w.hasModalOrOverlay()
}

// vimPromptHandle gives the native command input the same focus scope as its editor.
func (w *Workbench) vimPromptHandle(id PromptID) *ui.Handle {
	if v := w.vimPrompt(id); v != nil {
		return &v.prompt
	}
	return nil
}

func (w *Workbench) setVimPromptText(id PromptID, text string) {
	if v := w.vimPrompt(id); v != nil && v.session.Status().PromptText != text {
		v.session.SetPromptText(text)
		v.updateSearchPreview()
	}
}

func (w *Workbench) submitVimPrompt(id PromptID) {
	if v := w.vimPrompt(id); v != nil {
		v.cancelSearchPreview()
		req, _ := v.session.SubmitPrompt()
		// Execute records errors in the status snapshot for the command UI.
		_ = w.executeVim(v.tab, req)
	}
}

func (w *Workbench) cancelVimPrompt(id PromptID) {
	if v := w.vimPrompt(id); v != nil {
		v.cancelPrompt()
	}
}
