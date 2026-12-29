package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/vim"
)

// Only the focused editor's committed text enters the mapper. Native Vim
// arguments and failed prefixes go straight to Feed, never back through a map.
func (w *Workbench) vimMappingText(v *vimView, text string) bool {
	mappings := w.set.EditorVimMappings
	if len(mappings) == 0 || len(v.state.Selections()) != 1 {
		return false
	}
	if v.session.MappingPrefix() != "" && !time.Now().Before(v.mappingDeadline) {
		w.replayVimPrefix(v)
	}
	m, handled := v.session.MapText(text, mappings)
	if !handled && v.session.MappingPrefix() != "" {
		if !w.replayVimPrefix(v) {
			return true
		}
		m, handled = v.session.MapText(text, mappings)
	}
	if !handled {
		return false
	}
	switch {
	case v.session.MappingPrefix() != "":
		v.pendingSelection = v.selectionStamp()
		v.mappingDeadline = time.Now().Add(chordTimeout)
	case m.Command != "":
		if !keymap.VimEditorAction(m.Command) || w.cmds[m.Command] == nil {
			v.session.Finish(vim.Result{Message: vim.Message{
				Code: vim.UnknownCommand, Args: []string{m.Command}, Severity: vim.SeverityError,
			}})
			return true
		}
		w.run(m.Command)
	}
	return true
}

func (w *Workbench) replayVimPrefix(v *vimView) bool {
	for _, r := range v.session.TakeMappingPrefix() {
		if !w.feedVim(v, vim.Key{Text: string(r)}) || v.session.Status().Message.Severity == vim.SeverityError {
			return false
		}
	}
	return true
}

func (w *Workbench) syncVimMapping(c *ui.Context, v *vimView) {
	if v.session.MappingPrefix() == "" {
		return
	}
	if remaining := time.Until(v.mappingDeadline); remaining > 0 {
		c.After(remaining)
		return
	}
	w.replayVimPrefix(v)
}

func interruptVimMapping(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputCompose, ui.InputCommand, ui.InputPointerDown:
		return true
	case ui.InputKeyDown:
		return ev.Mods&^ui.Shift != 0 || ev.Key != ui.KeySpace && len(keyCodes[ev.Key]) > 1
	}
	return false
}
