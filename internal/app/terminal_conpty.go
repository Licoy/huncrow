package app

import (
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// MyGo v0.10.0 calls OnKey before its copy binding, then OnCopy synchronously
// only if it copied a selection. An unconditional copy binding keeps Ctrl+C
// out of the Kitty encoder even when there is no selection. In that case send
// ETX after the binding runs, before the next input reaches this terminal.
type conPTYControls struct {
	session *termSession
	pending *terminal.Terminal
	copied  bool
}

func (w *Workbench) withConPTYControls(s *termSession, opts terminal.Options) terminal.Options {
	keys := &conPTYControls{session: s}
	s.controls = keys
	opts.Keybinds = []terminal.Keybind{{Mods: ui.Ctrl, Key: ui.KeyC, Action: terminal.ActionCopy}}
	opts.OnCopy = func(_ string, by terminal.CopySource) {
		if by == terminal.CopyUser && keys.pending != nil {
			keys.pending, keys.copied = nil, true
		}
	}
	onKey := opts.OnKey
	opts.OnKey = func(mods ui.Modifiers, key ui.Key) bool {
		if onKey(mods, key) {
			return true
		}
		if s.closed || s.exited || s.term == nil {
			return false
		}
		switch {
		case mods == 0 && key == ui.KeyEscape:
			s.term.Send([]byte{0x1b})
			return true
		case mods == ui.Ctrl && key == ui.KeyC:
			// A non-performable copy retains the highlight. As with the
			// Windows binding, the next Ctrl+C interrupts until reselected.
			if keys.copied {
				s.term.Send([]byte{0x03})
				return true
			}
			keys.pending = s.term
			w.updateLive(keys.flush)
		}
		return false
	}
	return opts
}

func (k *conPTYControls) observe(ev ui.InputEvent) {
	k.flush()
	if ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputCommand ||
		ev.Kind == ui.InputKeyDown && ev.Key != ui.KeyUnknown && (ev.Key != ui.KeyC || ev.Mods != ui.Ctrl) {
		k.copied = false
	}
}

func (k *conPTYControls) flush() {
	term := k.pending
	k.pending = nil
	if term != nil && term == k.session.term && !k.session.closed && !k.session.exited {
		term.Send([]byte{0x03})
	}
}
