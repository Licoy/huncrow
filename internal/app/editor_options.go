package app

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/textcol"
	"github.com/Licoy/huncrow/internal/vim"
)

// columnSelState tracks active rectangular column selection state for a tab
// when editor.selectionMode is "column".
type columnSelState struct {
	// Keyboard or committed rectangular selection range in visual columns.
	active     bool
	anchorLine int
	anchorCol  int
	headLine   int
	headCol    int
	bufVer     uint64
	lastSels   []editor.Selection
	spans      []textcol.Span

	// Primary mouse drag state for converting pointer drags into column blocks.
	mousePending   bool
	mouseDown      bool
	mouseDragDirty bool
	mouseBufVer    uint64
	mouseAnchorOff int
	mouseAnchor    editor.Pos
}

func (s *columnSelState) reset() {
	*s = columnSelState{}
}

// applyEditorOptions maps the workbench's editor display settings onto st.
func applyEditorOptions(st *editor.State, s settings.Settings, wrap bool, vimStatus VimStatus) {
	st.SoftWrap = wrap
	st.WrapColumn = s.EditorWordWrapColumn
	st.Whitespace = editorWhitespaceOf(s.EditorRenderWhitespace)
	st.CursorShape = editorCursorShape(s.EditorCursorShape, vimStatus)
	st.NoIndentGuides = !s.EditorIndentGuides
	st.NoScrollPastEnd = !s.EditorScrollPastEnd
}

// editorCursorShape returns the effective caret shape for userShape and status.
func editorCursorShape(userShape string, status VimStatus) editor.CursorShape {
	if status.Active {
		switch status.Mode {
		case vim.Normal, vim.Visual, vim.VisualLine:
			return editor.CursorBlock
		}
	}
	return editorCursorShapeOf(userShape)
}

// editorWhitespaceOf maps editor.renderWhitespace to MyGo's editor.Whitespace.
func editorWhitespaceOf(mode string) editor.Whitespace {
	switch mode {
	case "none":
		return editor.WhitespaceNone
	case "all":
		return editor.WhitespaceAll
	case "trailing":
		return editor.WhitespaceTrailing
	case "boundary":
		return editor.WhitespaceBoundary
	default:
		return editor.WhitespaceSelection
	}
}

// editorCursorShapeOf maps editor.cursorShape to MyGo's editor.CursorShape.
func editorCursorShapeOf(shape string) editor.CursorShape {
	switch shape {
	case "block":
		return editor.CursorBlock
	case "underline":
		return editor.CursorUnderline
	default:
		return editor.CursorBar
	}
}

// editorSelectionModeIsColumn reports whether column selection mode is active.
func editorSelectionModeIsColumn(mode string) bool {
	return mode == "column"
}

// MyGo's immutable buffer snapshot already provides the textcol.Lines view.
var _ textcol.Lines = editor.Snapshot{}

func (s *columnSelState) clearRect() {
	s.active, s.lastSels, s.spans = false, nil, nil
}

func (s *columnSelState) validSpans(st *editor.State) []textcol.Span {
	if s.active && (s.bufVer != st.Buffer.Version() || !slices.Equal(st.Selections(), s.lastSels)) {
		s.clearRect()
	}
	return s.spans
}

func (s *columnSelState) setRect(st *editor.State, buf editor.Snapshot) {
	s.spans = textcol.Rect(buf, s.anchorLine, s.anchorCol, s.headLine, s.headCol, st.TabSize)
	s.applySpans(st, buf)
}

func (s *columnSelState) applySpans(st *editor.State, buf editor.Snapshot) {
	sels := make([]editor.Selection, len(s.spans))
	for i, span := range s.spans {
		start := buf.LineStart(span.Line)
		sels[i] = editor.Selection{Anchor: start + span.Anchor, Head: start + span.Head}
	}
	st.SetSelections(sels...)
	s.active, s.bufVer, s.lastSels = true, buf.Version(), st.Selections()
}

// columnSelectionInput hooks keyboard and pointer input before MyGo's editor.
func (w *Workbench) columnSelectionInput(t *docTab, ev ui.InputEvent) bool {
	if t == nil || t.st == nil || t.st.Buffer == nil {
		return false
	}
	mod := ui.Ctrl
	if w.goos == "darwin" {
		mod = ui.Super
	}
	t.multiBlock.input(t.st, ev, mod)
	cs := &t.colSel
	if !editorSelectionModeIsColumn(w.set.EditorSelectionMode) {
		cs.reset()
		return false
	}
	switch ev.Kind {
	case ui.InputPointerDown:
		cs.reset()
		cs.mousePending = ev.Button == 0 && ev.Mods == 0 && ev.Clicks <= 1
	case ui.InputPointerMove:
		if cs.mousePending {
			cs.captureMouseAnchor(t.st)
		}
		if cs.mouseDown && ev.Button == 0 {
			cs.mouseDragDirty = true
		}
	case ui.InputScroll:
		if cs.mouseDown {
			cs.mouseDragDirty = true
		}
	case ui.InputPointerUp:
		if ev.Button != 0 {
			break
		}
		if ev.Canceled && (cs.mousePending || cs.mouseDown) {
			cs.reset()
			break
		}
		cs.syncDrag(t.st)
		cs.mousePending, cs.mouseDown = false, false
	case ui.InputText:
		return cs.insert(t.st, ev.Text)
	case ui.InputKeyDown:
		if ev.Mods == ui.Shift {
			switch ev.Key {
			case ui.KeyUp, ui.KeyDown, ui.KeyLeft, ui.KeyRight:
				return w.stepColumnSelection(t, ev.Key)
			}
		}
		switch ev.Key {
		case ui.KeyUp, ui.KeyDown, ui.KeyLeft, ui.KeyRight,
			ui.KeyHome, ui.KeyEnd, ui.KeyPageUp, ui.KeyPageDown,
			ui.KeyEscape, ui.KeyBackspace, ui.KeyDelete, ui.KeyEnter, ui.KeyTab:
			cs.clearRect()
		}
	}
	return false
}

func (s *columnSelState) insert(st *editor.State, text string) bool {
	spans := s.validSpans(st)
	defer s.clearRect()
	if st.ReadOnly || text == "" || strings.ContainsAny(text, "\r\n") {
		return false
	}
	if !slices.ContainsFunc(spans, func(span textcol.Span) bool { return span.Pad > 0 }) {
		return false
	}
	return replaceEditorSpans(st, spans, []string{text}, len(spans)-1)
}

// captureMouseAnchor records the caret placed by MyGo on an unmodified
// primary click. Non-empty selections, such as gutter clicks, stay native.
func (s *columnSelState) captureMouseAnchor(st *editor.State) {
	s.mousePending = false
	sels := st.Selections()
	if len(sels) == 1 && sels[0].Empty() {
		s.mouseDown = true
		s.mouseBufVer = st.Buffer.Version()
		s.mouseAnchorOff = sels[0].Anchor
		s.mouseAnchor = st.Buffer.Pos(sels[0].Anchor)
	}
}

// syncColumnDrag runs after native pointer handling, before the editor renders.
func (w *Workbench) syncColumnDrag(t *docTab) {
	t.multiBlock.sync(t.st)
	if editorSelectionModeIsColumn(w.set.EditorSelectionMode) {
		if t.colSel.mousePending {
			t.colSel.captureMouseAnchor(t.st)
		}
		t.colSel.syncDrag(t.st)
		t.colSel.validSpans(t.st)
	}
}

func (s *columnSelState) syncDrag(st *editor.State) {
	if !s.mouseDown || !s.mouseDragDirty {
		return
	}
	s.mouseDragDirty = false
	buf := st.Buffer.Snapshot()
	if buf.Version() != s.mouseBufVer {
		s.reset()
		return
	}
	sels := st.Selections()
	if len(sels) != 1 || sels[0].Anchor != s.mouseAnchorOff {
		return
	}
	a, h := s.mouseAnchor, buf.Pos(sels[0].Head)
	s.anchorLine, s.headLine = a.Line, h.Line
	s.anchorCol = textcol.ColAt(buf.Line(a.Line), a.Col, st.TabSize)
	s.headCol = textcol.ColAt(buf.Line(h.Line), h.Col, st.TabSize)
	if s.anchorLine == s.headLine && s.anchorCol == s.headCol {
		s.clearRect()
		return
	}
	s.setRect(st, buf)
}

func (w *Workbench) stepColumnSelection(t *docTab, key ui.Key) bool {
	st, cs := t.st, &t.colSel
	buf := st.Buffer.Snapshot()
	if cs.validSpans(st) == nil {
		primary := st.Selection()
		a, h := buf.Pos(primary.Anchor), buf.Pos(primary.Head)
		cs.anchorLine, cs.headLine = a.Line, h.Line
		cs.anchorCol = textcol.ColAt(buf.Line(a.Line), a.Col, st.TabSize)
		cs.headCol = textcol.ColAt(buf.Line(h.Line), h.Col, st.TabSize)
	}
	switch key {
	case ui.KeyUp:
		cs.headLine = max(0, cs.headLine-1)
	case ui.KeyDown:
		cs.headLine = min(buf.LineCount()-1, cs.headLine+1)
	case ui.KeyLeft:
		cs.headCol = textcol.PrevCol(buf.Line(cs.headLine), cs.headCol, st.TabSize)
	case ui.KeyRight:
		line := buf.Line(cs.headLine)
		if cs.headCol < textcol.LineCols(line, st.TabSize) {
			cs.headCol = textcol.NextCol(line, cs.headCol, st.TabSize)
		} else if cs.headCol < textcol.MaxCols(buf, cs.anchorLine, cs.headLine, st.TabSize) {
			cs.headCol++
		}
	default:
		return false
	}
	cs.setRect(st, buf)
	return true
}

type multiBlockDrag struct {
	before        []editor.Selection
	beforePrimary editor.Selection
	applied       []editor.Selection
	primary       editor.Selection
	version       uint64
}

func (d *multiBlockDrag) input(st *editor.State, ev ui.InputEvent, mod ui.Modifiers) {
	switch ev.Kind {
	case ui.InputPointerDown:
		if ev.Button == 0 && ev.Clicks == 1 && ev.Mods == mod|ui.Alt|ui.Shift {
			sels, primary := st.Selections(), st.Selection()
			*d = multiBlockDrag{before: sels, beforePrimary: primary, applied: sels, primary: primary, version: st.Buffer.Version()}
		}
	case ui.InputPointerUp:
		if ev.Button != 0 || d.before == nil {
			return
		}
		if ev.Canceled {
			if d.version == st.Buffer.Version() {
				st.SetSelections(primaryLast(slices.Clone(d.before), d.beforePrimary)...)
			}
		} else {
			d.sync(st)
		}
		*d = multiBlockDrag{}
	case ui.InputKeyDown:
		if ev.Key == ui.KeyEscape {
			*d = multiBlockDrag{}
		}
	}
}

func (d *multiBlockDrag) sync(st *editor.State) {
	if d.before == nil {
		return
	}
	if d.version != st.Buffer.Version() {
		*d = multiBlockDrag{}
		return
	}
	sels, primary := st.Selections(), st.Selection()
	if slices.Equal(sels, d.applied) && primary == d.primary {
		return
	}
	sels = primaryLast(sels, primary)
	combined := make([]editor.Selection, 0, len(d.before)+len(sels))
	combined = append(combined, d.before...)
	st.SetSelections(append(combined, sels...)...)
	d.applied, d.primary = st.Selections(), st.Selection()
}

// primaryLast prepares an owned slice for SetSelections, whose last item is
// the primary even though MyGo subsequently stores selections in text order.
func primaryLast(sels []editor.Selection, primary editor.Selection) []editor.Selection {
	i := slices.Index(sels, primary)
	copy(sels[i:], sels[i+1:])
	sels[len(sels)-1] = primary
	return sels
}
