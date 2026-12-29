package app

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/vim"
)

// Keep letters available for a short Insert chord without editing the
// document or polluting undo history when the chord succeeds.
const vimInsertMappingTimeout = 500 * time.Millisecond

// Native menu actions and IME composition can bypass editor.State.OnInput.
// Commit pending input to the originating editor before either takes over.
func (v *vimView) flushVimInsert() {
	if v == nil || v.session.MappingPrefix() == "" || v.commandMode() {
		return
	}
	text := v.session.TakeMappingPrefix()
	stamp := v.pendingSelection
	if v.current() && !v.state.ReadOnly && v.selectionStamp() == stamp {
		v.state.Insert(text)
		return
	}
	// A programmatically moved selection must not replace the text at the
	// new caret. Use the original insertion point in the original buffer.
	at := stamp.selection.Head
	if v.buffer.Version() != stamp.version {
		if !v.current() {
			v.w.toast(vimMessageText(vim.Message{Code: vim.StaleSnapshot, Severity: vim.SeverityError}))
			return
		}
		at = v.state.Cursor() // MyGo tracks this caret through intervening edits.
	}
	if v.state.ReadOnly {
		v.w.toast(vimMessageText(vim.Message{Code: vim.ReadOnly, Severity: vim.SeverityError}))
		return
	}
	v.buffer.Edit(editor.Edit{Start: at, End: at, Text: text})
}

func (w *Workbench) observeVimInsert(ev ui.InputEvent) {
	if v := w.vim.active; v != nil && v.session.MappingPrefix() != "" && interruptVimMapping(ev) {
		v.flushVimInsert()
	}
}
