package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/lsp"
)

// completionEdit keeps the server's original replacement, independent of
// the shared popup anchor. Only the item actually accepted may apply it.
type completionEdit struct {
	text    string
	request editor.CompletionRequest
	replace lsp.Range
	extra   []lsp.TextEdit
	snippet *editor.Snippet
}

func completionEditKey(edits []lsp.TextEdit) string {
	var b strings.Builder
	for _, e := range edits {
		fmt.Fprintf(&b, "%d:%d:%q;", e.Start, e.End, e.NewText)
	}
	return b.String()
}

func newCompletionEdit(item lsp.CompletionItem, text string, req editor.CompletionRequest) *completionEdit {
	r := lsp.Range{Start: req.Offset - len(req.Prefix), End: req.Offset}
	if item.Replace != nil {
		r = *item.Replace
	}
	if r.Start < 0 || r.Start > req.Offset || req.Offset > r.End || r.End > len(text) ||
		validateTextEdits(text, item.AdditionalTextEdits) != nil {
		return nil
	}
	for _, e := range item.AdditionalTextEdits {
		if r.OverlapsEdit(e) {
			return nil
		}
	}
	return &completionEdit{text: text, request: req, replace: r, extra: item.AdditionalTextEdits}
}

// Use a literal template for plain text too. Each parsed snippet identifies
// one candidate even if several have identical labels, details and kinds.
func (e *completionEdit) prepare(it editor.Completion) (editor.Completion, bool) {
	if it.Snippet == nil {
		snippet, err := editor.ParseSnippet(escapeSnippetLiteral(it.Insert))
		if err != nil {
			return it, false
		}
		it.Snippet = snippet
	}
	if it.Detail == "" {
		it.Detail = strings.TrimSpace(e.extra[0].NewText)
	}
	e.snippet = it.Snippet
	return it, true
}

// A frame can receive several keys before RenderCompletions runs again.
// Track the editor's wrapped arrow selection in the exact filtered order
// it gave us. Leave navigation and ordinary candidates to the editor.
func (w *Workbench) completionInput(t *docTab, ev ui.InputEvent) bool {
	menu := &t.comp
	n := len(menu.rendered)
	switch completionCommand(t.st, ev) {
	case editor.MoveUp:
		menu.selected = (menu.selected + n - 1) % n
	case editor.MoveDown:
		menu.selected = (menu.selected + 1) % n
	case editor.Cancel:
		menu.rendered = nil
	case editor.Tab, editor.Newline:
		item := menu.rendered[menu.selected]
		menu.rendered = nil
		if edit := menu.meta[completionMetaKeyFor(item)].edit; edit != nil {
			w.acceptCompletionEdit(t, edit)
			return true
		}
	}
	return false
}

// Match the editor's own commands after application and Vim bindings.
func completionCommand(st *editor.State, ev ui.InputEvent) editor.Command {
	for _, bindings := range [][]editor.Binding{st.Bindings, nativeEditorBindings} {
		chord := false
		for _, b := range bindings {
			if b.Mods != ev.Mods || b.Key != ev.Key {
				continue
			}
			if b.ThenKey == ui.KeyUnknown {
				return b.Command
			}
			chord = true
		}
		if chord {
			break
		}
	}
	return editor.NoCommand
}

func (w *Workbench) acceptCompletionEdit(t *docTab, edit *completionEdit) {
	st := t.st
	if st == nil || st.Buffer != t.comp.buffer || !w.hasTab(t) {
		return
	}
	st.ShowCompletions(-1, nil)
	defer w.clearTabCompletionState(t)
	if st.ReadOnly || t.comp.menuGen != t.comp.gen || t.comp.lspGen != w.lsp.gen || t.comp.wsGen != w.wsGen {
		return
	}
	selection := st.Selection()
	snap := st.Buffer.Snapshot()
	if !selection.Empty() || !edit.current(snap, selection.Head) {
		return
	}
	primary := edit.replace
	delta := selection.Head - edit.request.Offset
	primary.End += delta
	extra := toEditorEdits(edit.extra)
	for i := range extra {
		if extra[i].Start >= edit.replace.End {
			extra[i].Start += delta
			extra[i].End += delta
		}
	}
	targets := completionTargets(st, primary, extra)
	if len(targets) == 0 {
		return
	}
	// State maps selections through external edits. Apply them first since an
	// external buffer edit after InsertSnippet would end the tab-stop session.
	st.Buffer.Transact(func() {
		st.SetSelections(targets...)
		st.Buffer.Edit(extra...)
		st.InsertSnippet(edit.snippet)
	})
}

// MyGo can filter an open menu locally as the word grows. Reuse its edits
// only while all text outside that word still matches the request snapshot.
func (e *completionEdit) current(snap editor.Snapshot, caret int) bool {
	if snap.Version() == e.request.Version {
		return caret == e.request.Offset
	}
	start := max(e.replace.Start, e.request.Offset-len(e.request.Prefix))
	return start <= caret && snap.Len()-caret == len(e.text)-e.request.Offset &&
		snap.Slice(0, start) == e.text[:start] && snap.Slice(caret, snap.Len()) == e.text[e.request.Offset:]
}

// Match MyGo's multi-caret completion rule: replace the same prefix where
// present, insert at the other selections, and apply imports only once.
func completionTargets(st *editor.State, primary lsp.Range, extra []editor.Edit) []editor.Selection {
	caret := st.Cursor()
	typed := st.Buffer.Slice(primary.Start, caret)
	var targets []editor.Selection
	for _, s := range st.Selections() {
		if s.Head == caret {
			continue
		}
		start := s.Head - len(typed)
		if start >= 0 && st.Buffer.Slice(start, s.Head) == typed {
			s = editor.Selection{Anchor: start, Head: s.End()}
		}
		for _, e := range extra {
			if (lsp.Range{Start: s.Start(), End: s.End()}).OverlapsEdit(lsp.TextEdit{Start: e.Start, End: e.End}) {
				return nil
			}
		}
		targets = append(targets, s)
	}
	return append(targets, editor.Selection{Anchor: primary.Start, Head: primary.End})
}
