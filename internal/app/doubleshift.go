package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/keymap"
)

// doubleShiftState tracks consecutive clean Shift taps to trigger the action
// bound to "shift shift" in the active keymap, plus the last observed
// modifiers for unfocused-root fallback.
type doubleShiftState struct {
	tracker  keymap.DoubleShift
	lastMods ui.Modifiers
}

// shiftDown records a Shift key press at now. repeat reports OS key-repeat;
// otherMods reports whether any non-Shift modifier is held.
func (d *doubleShiftState) shiftDown(now time.Time, repeat, otherMods bool) {
	if now.IsZero() {
		now = time.Now()
	}
	d.tracker.ShiftDown(now, repeat, otherMods)
}

// shiftUp records a Shift key release at now and reports whether a double-Shift
// gesture completed. otherMods reports whether any non-Shift modifier is held.
func (d *doubleShiftState) shiftUp(now time.Time, otherMods bool) bool {
	if now.IsZero() {
		now = time.Now()
	}
	return d.tracker.ShiftUp(now, otherMods)
}

// cancel aborts any in-progress tap or pending first tap.
func (d *doubleShiftState) cancel() {
	d.tracker.Cancel()
}

func isShiftCode(code ui.KeyCode) bool {
	return code == ui.CodeShiftLeft || code == ui.CodeShiftRight
}

// hasModalDialog reports whether a modal dialog is currently open.
func (w *Workbench) hasModalDialog() bool {
	return w.confirm != nil || w.form != nil || w.ask != nil || w.copyAsk != nil || w.mdLightbox != nil || w.isRecordingShortcut() || w.lsp.installDialog != nil || w.formatSettings.presetPicker != nil || w.snippets.picker != nil || w.snippets.page.hasModalDialog() || w.recoveryDialog != nil || w.git.conflictDialog != nil ||
		w.remote.askPass != nil || w.remote.addHost != nil || w.remote.picker.open || w.remote.ports.open ||
		w.hasSetupDialog()
}

// hasModalOrOverlay reports whether any modal dialog or non-modal overlay is open.
func (w *Workbench) hasModalOrOverlay() bool {
	return w.hasModalDialog() ||
		w.omni.open ||
		w.menu.ctx ||
		w.menu.id != "" ||
		w.editMenu.open() ||
		w.gitGutter != nil ||
		w.branches.open ||
		w.repoPicker.open ||
		w.projects.open ||
		w.lsp.defPicker.open ||
		w.lsp.def.phase == defPeeking ||
		w.lsp.codeActions.open ||
		w.ai.comp.open ||
		w.ai.history.open ||
		w.mdWidthPop[0].open ||
		w.mdWidthPop[1].open
}

func (w *Workbench) editorFocused(c *ui.Context) bool {
	if c == nil || w.hasModalOrOverlay() {
		return false
	}
	for gi := range w.editorHandles {
		if t := w.activeTabIn(gi); t != nil && t.st != nil && t.editorHandle.Focused(c) {
			return true
		}
	}
	return false
}

func (w *Workbench) doubleShiftContext(c *ui.Context) keymap.Context {
	t := w.activeTab()
	inTerminal := w.termHasFocus && !w.omni.open
	inEditor := !inTerminal && w.editorFocused(c)
	gitLog := w.gitLogFocused(c)
	return keymap.Context{
		"editorFocus":      inEditor,
		treeFocus:          w.treeFocused(c),
		commitFocus:        w.commitBoxFocused(c),
		gitChangesFocus:    w.gitChangesFocused(c),
		"gitLogFocus":      gitLog,
		"gitLogTableFocus": gitLog && c != nil && w.git.log.table.FocusWithin(c),
		mergeFocus:         t != nil && t.merge != nil && !w.omni.open,
		diffFocus:          !inEditor && !inTerminal && w.hasDiffFocus(c),
		aiInputFocus:       w.aiInputFocused(c),
		terminalFocus:      inTerminal,
	}
}

func (w *Workbench) triggerDoubleShift(c *ui.Context) {
	if w.keys == nil || w.hasModalDialog() || w.omni.open {
		return
	}
	chord := keymap.DoubleShiftChord()
	if w.termHasFocus && !w.keys.PassToApp(chord) {
		return
	}
	action, _ := w.keys.Resolve(chord, w.doubleShiftContext(c))
	if action == "" {
		return
	}
	w.pending = nil
	w.run(action)
}

func (w *Workbench) hasDoubleShiftBinding() bool {
	return w.keys != nil && len(w.keys.DoubleShiftBindings()) > 0
}

// observeWindowInput sees events before dispatch to track shortcut text, clean
// double-Shift taps, and go-to-definition feedback.
func (w *Workbench) observeWindowInput(c *ui.Context, ev ui.InputEvent) {
	w.observeVimInsert(ev)
	switch ev.Kind {
	case ui.InputKeyDown:
		w.suppressEditorText = nil
		w.claimWindowKeyText(c, ev)
		if w.lsp.def.inFlight() && ev.Key == ui.KeyEscape {
			w.cancelDefinition()
		} else if w.lsp.def.isResult() && ev.Key != ui.KeyUnknown {
			w.lsp.def.dismissResult()
		}
	case ui.InputKeyUp:
		w.suppressEditorText = nil
	case ui.InputPointerDown:
		if w.lsp.def.isResult() {
			w.lsp.def.dismissResult()
		}
	}
	if w.hasModalDialog() || w.omni.open || !w.hasDoubleShiftBinding() {
		w.doubleShift.cancel()
		w.doubleShift.lastMods = ev.Mods
		return
	}
	switch ev.Kind {
	case ui.InputKeyDown:
		w.doubleShift.lastMods = ev.Mods
		if isShiftCode(ev.Code) {
			w.doubleShift.shiftDown(ev.Time, ev.Repeat, ev.Mods&^ui.Shift != 0)
		} else {
			w.doubleShift.cancel()
		}
	case ui.InputKeyUp:
		w.doubleShift.lastMods = ev.Mods
		if isShiftCode(ev.Code) {
			if w.doubleShift.shiftUp(ev.Time, ev.Mods&^ui.Shift != 0) {
				w.triggerDoubleShift(c)
			}
		}
	case ui.InputText, ui.InputCompose, ui.InputPointerDown:
		w.doubleShift.cancel()
	}
}

// syncDoubleShiftMods is a secondary safety net for modifier-only transitions
// when no element inside rootHandle had focus yet. While rootHandle has focus
// within it, observeWindowInput handles raw Shift events directly and this
// method only keeps lastMods synchronized so there is zero double-counting.
func (w *Workbench) syncDoubleShiftMods(c *ui.Context) {
	mods := c.Modifiers()
	if w.hasModalOrOverlay() || !w.hasDoubleShiftBinding() {
		w.doubleShift.cancel()
		w.doubleShift.lastMods = mods
		return
	}
	if w.rootFocusWithin(c) {
		w.doubleShift.lastMods = mods
		return
	}
	prev := w.doubleShift.lastMods
	w.doubleShift.lastMods = mods
	if mods == prev {
		return
	}
	now := c.Now()
	otherMods := mods&^ui.Shift != 0
	prevShift := prev&ui.Shift != 0
	curShift := mods&ui.Shift != 0
	switch {
	case otherMods:
		w.doubleShift.cancel()
	case !prevShift && curShift:
		w.doubleShift.shiftDown(now, false, false)
	case prevShift && !curShift:
		if w.doubleShift.shiftUp(now, false) {
			w.triggerDoubleShift(c)
		}
	}
}
