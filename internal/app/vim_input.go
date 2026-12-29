package app

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/vim"
)

func (w *Workbench) configureVimInput(t *docTab) {
	if v := w.vimViewFor(t); v != nil {
		t.st.NoInputMethod = v.hostNoIME || v.commandMode()
		v.configureSearchHighlights()
	}
}

func (v *vimView) commandMode() bool { return v.session.Status().Mode != vim.Insert }

func (w *Workbench) vimCommandView(t *docTab) *vimView {
	if v := w.vimViewFor(t); v != nil && v.commandMode() {
		return v
	}
	return nil
}

func (w *Workbench) vimInputView(t *docTab, kind ui.InputKind) *vimView {
	// MyGo delivers these events to the current text client or input handler.
	// State.Focused only reflects the last build, which may show another side.
	switch kind {
	case ui.InputKeyDown, ui.InputKeyUp, ui.InputText, ui.InputCompose, ui.InputCommand:
	default:
		return nil
	}
	if w.hasModalOrOverlay() {
		return nil
	}
	v := w.vimViewFor(t)
	if v != nil && w.activeTab() != t && w.activeTabIn(t.group) == t {
		w.setActiveGroup(t.group)
	}
	if v != nil && w.activeTab() == t {
		v.bodyFocused, v.promptFocused, v.focusLost = true, false, false
		v.syncHostSelection()
		return v
	}
	return nil
}

func (w *Workbench) focusedEditorTab(c *ui.Context) *docTab {
	if c == nil || w.hasModalOrOverlay() {
		return nil
	}
	for gi := range w.editorHandles {
		if t := w.activeTabIn(gi); t.vimState() != nil && t.editorHandle.Focused(c) {
			return t
		}
	}
	return nil
}

func (w *Workbench) feedVim(v *vimView, key vim.Key) bool {
	w.syncVimActivity()
	before := v.session.Status()
	if key.Kind != vim.KeyEscape && before.Mode != vim.Insert && len(v.state.Selections()) > 1 {
		v.session.CancelPending()
		v.cancelPrompt()
		v.notice = vim.Message{}
		v.session.Finish(vim.Result{Message: vim.Message{Code: VimMultipleSelections, Severity: vim.SeverityError}})
		return true
	}
	v.clearTransientMessage()
	req, used := v.session.Feed(key)
	if !used {
		return false
	}
	// Execute reports errors through the session snapshot.
	_ = w.executeVim(v.tab, req)
	after := v.session.Status()
	if after.PendingKeys != "" {
		v.pendingSelection = v.selectionStamp()
	}
	if before.PromptKind == vim.PromptNone && after.PromptKind != vim.PromptNone {
		v.promptGen++
	}
	if before.Mode == vim.Insert && after.Mode != vim.Insert {
		w.cancelTabCompletion(v.tab)
	}
	return true
}

func (w *Workbench) vimControlInput(v *vimView, key keymap.Key) bool {
	control, ok := keymap.VimControl(key)
	if !ok || !v.commandMode() {
		return false
	}
	w.pending = nil
	w.modifierChord = modifierChordState{}
	w.doubleShift.cancel()
	v.nativeChord = keymap.Key{}
	v.cancelPrompt()
	return w.feedVim(v, vim.Key{Kind: vimControlKey[control]})
}

var vimControlKey = map[keymap.VimControlCommand]vim.KeyKind{
	keymap.VimRedo: vim.KeyRedo, keymap.VimHalfDown: vim.KeyHalfDown, keymap.VimHalfUp: vim.KeyHalfUp,
}

func (w *Workbench) vimEscape(v *vimView, now time.Time) bool {
	if w.chordExpired() {
		w.pending = nil
	}
	modifier := w.modifierChord
	hasModifierPrefix := w.modifierChordTab == v.tab && modifier.prefix.Mods != 0 &&
		(modifier.repeating || now.Before(modifier.deadline))
	if len(w.pending) != 0 || v.nativeChord != (keymap.Key{}) || hasModifierPrefix {
		w.pending = nil
		w.modifierChord = modifierChordState{}
		v.nativeChord = keymap.Key{}
		return true
	}
	if !v.commandMode() {
		return v.state.Run(editor.Cancel) || w.feedVim(v, vim.Key{Kind: vim.KeyEscape})
	}
	if len(v.state.Selections()) > 1 {
		v.session.CancelPending()
		v.cancelPrompt()
		v.clearTransientMessage()
		v.state.Run(editor.Cancel)
		return true
	}
	return w.feedVim(v, vim.Key{Kind: vim.KeyEscape})
}

// vimInputFirst handles the Vim keys that take precedence over the application.
func (w *Workbench) vimInputFirst(v *vimView, ev ui.InputEvent) bool {
	if v.session.MappingPrefix() != "" && interruptVimMapping(ev) {
		v.flushVimInsert()
		if ev.Key != ui.KeyEscape {
			v.session.CancelPending()
		}
	}
	switch ev.Kind {
	case ui.InputKeyDown:
		k, ok := editorInputKey(ev)
		if ok && w.vimControlInput(v, k) {
			w.suppressEditorText = v.tab
			return true
		}
		if ev.Mods == 0 && ev.Key == ui.KeyEscape {
			return w.vimEscape(v, ev.Time)
		}
		if ok && v.nativeChord != (keymap.Key{}) {
			first := v.nativeChord
			v.nativeChord = keymap.Key{}
			runEditorChord(v.state, first, k)
			w.suppressEditorText = v.tab
			return true
		}
	case ui.InputText:
		if v.commandMode() {
			w.modifierChord = modifierChordState{}
		}
		if w.vimMappingText(v, ev.Text) {
			return true
		}
		if v.commandMode() {
			w.feedVim(v, vim.Key{Text: ev.Text})
			return true
		}
	case ui.InputCompose:
		return v.commandMode()
	}
	return false
}

func (w *Workbench) vimKeyDown(v *vimView, ev ui.InputEvent) bool {
	if !v.commandMode() {
		return false
	}
	if k, ok := editorInputKey(ev); ok && nativeEditorPrefix(v.state, k) {
		v.nativeChord = k
		w.suppressEditorText = v.tab
		return true
	}
	if ev.Mods == 0 {
		switch ev.Key {
		case ui.KeyLeft, ui.KeyDown, ui.KeyUp, ui.KeyRight:
			w.feedVim(v, vim.Key{Kind: vimDirectionKey[ev.Key]})
			return true
		case ui.KeyEnter, ui.KeyBackspace, ui.KeyDelete, ui.KeyTab:
			return true
		}
	}
	return ev.Key == ui.KeyTab && ev.Mods == ui.Shift
}

var vimDirectionKey = map[ui.Key]vim.KeyKind{
	ui.KeyLeft: vim.KeyLeft, ui.KeyDown: vim.KeyDown, ui.KeyUp: vim.KeyUp, ui.KeyRight: vim.KeyRight,
}

var nativeEditorBindings = editor.DefaultBindings()

// Own the prefix in command mode, since a pending MyGo chord takes its next
// key before State.OnInput can give Vim its Control keys.
func nativeEditorPrefix(st *editor.State, first keymap.Key) bool {
	mods, key, ok := uiKey(first)
	if !ok {
		return false
	}
	for _, bindings := range [][]editor.Binding{st.Bindings, nativeEditorBindings} {
		prefix := false
		for _, b := range bindings {
			if b.Mods == mods && b.Key == key {
				if b.ThenKey == ui.KeyUnknown {
					return false
				}
				prefix = true
			}
		}
		if prefix {
			return true
		}
	}
	return false
}

func runEditorChord(st *editor.State, first, second keymap.Key) bool {
	m1, k1, ok1 := uiKey(first)
	m2, k2, ok2 := uiKey(second)
	if !ok1 || !ok2 {
		return false
	}
	for _, bindings := range [][]editor.Binding{st.Bindings, nativeEditorBindings} {
		for _, b := range bindings {
			if b.Mods == m1 && b.Key == k1 && b.ThenMods == m2 && b.ThenKey == k2 {
				return b.Command == editor.NoCommand || st.Run(b.Command)
			}
		}
	}
	return false
}
