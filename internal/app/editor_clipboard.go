package app

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/textcol"
)

// blockClipboard is what this window last copied from two or more
// selections. lines is set only when the selections form a block (one
// single-line selection per distinct line). native reports that MyGo wrote
// the clipboard in its own format, so it can distribute the pieces itself.
type blockClipboard struct {
	text   string
	lines  []string
	native bool
}

// copiedEditorBlock mirrors MyGo's copy format, including whole-line pieces
// from empty selections. Only selections on distinct lines form a block.
func copiedEditorBlock(buf editor.Snapshot, sels []editor.Selection) blockClipboard {
	if len(sels) < 2 {
		return blockClipboard{}
	}
	var text strings.Builder
	lines := make([]string, 0, len(sels))
	block := true
	prevLine := -1
	prevWhole := true
	for _, sel := range sels {
		line := buf.LineOf(sel.Start())
		if line == prevLine || line != buf.LineOf(sel.End()) {
			block = false
		}
		if !prevWhole {
			text.WriteByte('\n')
		}
		piece := buf.Slice(sel.Start(), sel.End())
		if sel.Empty() {
			piece = buf.Line(line)
		}
		lines = append(lines, piece)
		text.WriteString(piece)
		if sel.Empty() {
			text.WriteByte('\n')
		}
		prevLine, prevWhole = line, sel.Empty()
	}
	if !block {
		lines = nil
	}
	return blockClipboard{text: text.String(), lines: lines}
}

type editorPasteKind uint8

const (
	editorPasteDefault editorPasteKind = iota
	editorPasteDistributed
	editorPasteBlock
)

// editorPasteChoice picks how to paste text into n selections. virtual reports
// a live column-mode block with padded short lines. Text this window copied
// from several selections is left to MyGo, which distributes its pieces itself
// and keeps whole-line pieces as lines, unless short lines need padding.
func editorPasteChoice(n int, emptyCaret, virtual bool, text string, block blockClipboard) (editorPasteKind, []string) {
	if n >= 2 && !virtual && block.native && block.text != "" && text == block.text {
		return editorPasteDefault, nil
	}
	if lines, ok := textcol.Distribute(text, n); ok {
		return editorPasteDistributed, lines
	}
	if n == 1 && emptyCaret && len(block.lines) >= 2 && text == block.text {
		return editorPasteBlock, block.lines
	}
	return editorPasteDefault, nil
}

// runEditorCommand is shared by keyboard input and editor/application menus.
func (w *Workbench) runEditorCommand(t *docTab, cmd editor.Command) bool {
	st := t.st
	switch cmd {
	case editor.Copy, editor.Cut:
		if cmd == editor.Cut && st.ReadOnly {
			return false
		}
		w.blockClipboard = blockClipboard{}
		if w.copyColumnBlock(t, cmd == editor.Cut) {
			return true
		}
		if !st.ReadOnly {
			w.blockClipboard = copiedEditorBlock(st.Buffer.Snapshot(), st.Selections())
			w.blockClipboard.native = true
		}
	case editor.Paste:
		if st.ReadOnly {
			return false
		}
		if w.pasteEditorBlock(t, w.services.ReadClipboard()) {
			return true
		}
	case editor.Find, editor.FindReplace:
		t.focusEditor = false
		if w.focusGroupPending == t.group+1 {
			w.focusGroupPending = 0
		}
	}
	return st.Run(cmd)
}

// copyColumnBlock copies, and with cut deletes, a column-mode block that is
// wider than a column. Unlike MyGo, whose empty selections copy (and cut)
// their whole line, a line too short to reach the block contributes nothing.
func (w *Workbench) copyColumnBlock(t *docTab, cut bool) bool {
	st, cs := t.st, &t.colSel
	spans := cs.validSpans(st)
	if len(spans) < 2 || cs.anchorCol == cs.headCol {
		return false
	}
	buf := st.Buffer.Snapshot()
	ordered := slices.Clone(spans)
	slices.SortFunc(ordered, func(a, b textcol.Span) int { return a.Line - b.Line })
	lines := make([]string, len(ordered))
	for i, span := range ordered {
		start := buf.LineStart(span.Line)
		lines[i] = buf.Slice(start+min(span.Anchor, span.Head), start+max(span.Anchor, span.Head))
	}
	text := strings.Join(lines, "\n")
	w.services.WriteClipboard(text)
	w.blockClipboard = blockClipboard{text: text, lines: lines}
	if cut && !st.ReadOnly {
		cuts := slices.Clone(spans)
		for i := range cuts {
			cuts[i].Pad = 0
		}
		replaceEditorSpans(st, cuts, []string{""}, len(cuts)-1)
		cs.clearRect()
	}
	return true
}

func (w *Workbench) pasteEditorBlock(t *docTab, text string) bool {
	st := t.st
	sels := st.Selections()
	spans := t.colSel.validSpans(st)
	virtual := slices.ContainsFunc(spans, func(span textcol.Span) bool { return span.Pad > 0 })
	kind, lines := editorPasteChoice(len(sels), len(sels) == 1 && sels[0].Empty(), virtual, text, w.blockClipboard)
	switch kind {
	case editorPasteDistributed:
		primary := slices.Index(sels, st.Selection())
		if spans == nil {
			// A span on line zero with absolute offsets also handles selections
			// crossing line breaks. The returned caret offsets are absolute.
			spans = make([]textcol.Span, len(sels))
			for i, sel := range sels {
				spans[i] = textcol.Span{Anchor: sel.Anchor, Head: sel.Head}
			}
		} else if t.colSel.headLine < t.colSel.anchorLine {
			spans = slices.Clone(spans)
			slices.Reverse(spans)
		}
		defer t.colSel.clearRect()
		return replaceEditorSpans(st, spans, lines, primary)
	case editorPasteBlock:
		buf := st.Buffer.Snapshot()
		pos := buf.Pos(sels[0].Head)
		col := textcol.ColAt(buf.Line(pos.Line), pos.Col, st.TabSize)
		edits, caret, ok := textcol.PasteBlock(buf, pos.Line, col, st.TabSize, lines)
		if !ok {
			return false
		}
		applyEditorColumnEdits(st, edits, []textcol.Caret{caret})
		t.colSel.clearRect()
		return true
	default:
		return false
	}
}

func replaceEditorSpans(st *editor.State, spans []textcol.Span, texts []string, primary int) bool {
	edits, carets, ok := textcol.ReplaceSpans(spans, texts)
	if !ok {
		return false
	}
	if primary >= 0 && primary < len(carets)-1 {
		caret := carets[primary]
		copy(carets[primary:], carets[primary+1:])
		carets[len(carets)-1] = caret
	}
	applyEditorColumnEdits(st, edits, carets)
	return true
}

func absoluteColumnEdits(before editor.Snapshot, edits []textcol.Edit) []editor.Edit {
	absolute := make([]editor.Edit, len(edits))
	for i, edit := range edits {
		start := before.LineStart(edit.Line)
		absolute[i] = editor.Edit{Start: start + edit.Start, End: start + edit.End, Text: edit.Text}
	}
	return absolute
}

func applyEditorColumnEdits(st *editor.State, edits []textcol.Edit, carets []textcol.Caret) {
	buf := st.Buffer
	buf.Edit(absoluteColumnEdits(buf.Snapshot(), edits)...)
	after := buf.Snapshot()
	sels := make([]editor.Selection, len(carets))
	for i, caret := range carets {
		off := after.LineStart(caret.Line) + caret.Col
		sels[i] = editor.Selection{Anchor: off, Head: off}
	}
	st.SetSelections(sels...)
}

func editorClipboardCommand(ev ui.InputEvent) editor.Command {
	switch ev.Kind {
	case ui.InputCommand:
		// MyGo forwards the platform Edit menu Roles to the focused control.
		switch ev.Text {
		case "copy":
			return editor.Copy
		case "cut":
			return editor.Cut
		case "paste", "pasteAndMatchStyle":
			return editor.Paste
		}
	case ui.InputKeyDown:
		for _, binding := range editorClipboardBindings {
			if ev.Mods == binding.Mods && (ev.Key == binding.Key ||
				ev.Key == ui.KeyUnknown && ev.PhysicalKey == binding.Key) {
				return binding.Command
			}
		}
	}
	return editor.NoCommand
}

var editorClipboardBindings = slices.DeleteFunc(editor.DefaultBindings(), func(b editor.Binding) bool {
	return b.ThenKey != ui.KeyUnknown || (b.Command != editor.Copy && b.Command != editor.Cut && b.Command != editor.Paste)
})
