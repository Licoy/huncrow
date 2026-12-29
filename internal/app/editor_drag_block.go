package app

import (
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/textcol"
)

// dropBlock inserts each row at the drop's visual column. MyGo orders the
// source selections by offset even for a block selected bottom to top.
func (d *editorTextDrag) dropBlock(t *docTab, drop int) {
	before := d.buf.Snapshot()
	at := before.Pos(drop)
	col := textcol.ColAt(before.Line(at.Line), at.Col, t.st.TabSize)
	lines := make([]string, len(d.sources))
	for i, s := range d.sources {
		lines[i] = before.Slice(s.Start(), s.End())
	}

	inserts, _, ok := textcol.PasteBlock(before, at.Line, col, t.st.TabSize, lines)
	if !ok {
		d.restore(t)
		return
	}
	placed, ok := d.blockDestination(before, inserts, col)
	if !ok {
		d.restore(t)
		return
	}
	edits := absoluteColumnEdits(before, inserts)
	if d.mods == 0 {
		for _, s := range d.sources {
			if !s.Empty() {
				edits = append(edits, editor.Edit{Start: s.Start(), End: s.End()})
			}
		}
	}
	d.buf.Edit(edits...)
	t.colSel.selectDroppedBlock(t.st, placed)
}

// PasteBlock emits one insertion per existing row and a single tail for
// new lines. Exclude padding from the selected bytes. On shared rows a
// deletion to the left shifts the insertion, one across it cancels the drop.
func (d *editorTextDrag) blockDestination(before editor.Snapshot, inserts []textcol.Edit, col int) ([]textcol.Span, bool) {
	top := before.LineOf(d.sources[0].Start())
	placed := make([]textcol.Span, len(d.sources))
	for i, source := range d.sources {
		line := inserts[0].Line + i
		size := source.End() - source.Start()
		start := col
		if line < before.LineCount() {
			insert := inserts[i]
			start = insert.Start + len(insert.Text) - size
		}
		if j := line - top; j >= 0 && j < len(d.sources) {
			other := d.sources[j]
			pos := before.LineStart(line) + inserts[i].Start
			if !other.Empty() && pos >= other.Start() && pos <= other.End() {
				return nil, false
			}
			if d.mods == 0 && pos > other.End() {
				start -= other.End() - other.Start()
			}
		}
		placed[i] = textcol.Span{Line: line, Anchor: start, Head: start + size}
	}
	return placed, true
}

// A moved block can have ragged edges: recomputing it with Rect would
// select unrelated text next to a short source row or a tab.
func (s *columnSelState) selectDroppedBlock(st *editor.State, spans []textcol.Span) {
	buf := st.Buffer.Snapshot()
	first := spans[0]
	*s = columnSelState{
		anchorLine: first.Line, headLine: spans[len(spans)-1].Line, spans: spans,
		anchorCol: textcol.ColAt(buf.Line(first.Line), first.Anchor, st.TabSize),
	}
	for _, span := range spans {
		line := buf.Line(span.Line)
		s.anchorCol = min(s.anchorCol, textcol.ColAt(line, span.Anchor, st.TabSize))
		s.headCol = max(s.headCol, textcol.ColAt(line, span.Head, st.TabSize))
	}
	s.applySpans(st, buf)
}
