package app

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/theme"
)

// OnInput runs before MyGo handles each event. Keep the original selection
// while its native gesture maps the press and subsequent moves to byte
// offsets, including wrapping, folds, inlays and scrolling.
type editorTextDrag struct {
	buf              *editor.Buffer
	version          uint64
	source           editor.Selection
	x, y             float32
	mods             ui.Modifiers
	definition       bool
	checked, hit     bool
	moving, canceled bool
	press            int
}

func (w *Workbench) canDragText(t *docTab) bool {
	st := t.st
	return t.kind == kindText && !st.ReadOnly && !editorSelectionModeIsColumn(w.set.EditorSelectionMode) &&
		!st.Selection().Empty() && len(st.Selections()) == 1
}

// editor.View snapshots these options. Keep the native gesture intact so
// mouse moves do not add entries to MyGo's selection undo history.
func (w *Workbench) editableEditorView(c *ui.Context, t *docTab) ui.Element {
	st, d := t.st, t.textDrag
	// MyGo otherwise opens the definition on Ctrl-down, disabling its
	// gesture. Defer only while a selection could be copied with Ctrl.
	st.NoDefinitionClick = w.goos != "darwin" && st.OnDefinition != nil && w.canDragText(t)
	if d == nil || !d.moving || d.canceled || !d.current(st) {
		return editor.View(c, st)
	}

	base, backgrounds := st.Theme, st.TextBackgrounds
	preview := *base
	preview.Selection = base.Selection.Alpha(0)
	st.Theme = &preview
	st.TextBackgrounds = append(slices.Clip(backgrounds), editor.TextBackground{
		Start: d.source.Start(), End: d.source.End(), Color: base.Selection,
	})
	e := editor.View(c, st)
	st.Theme, st.TextBackgrounds = base, backgrounds
	if d.mods != 0 {
		return e.Cursor(ui.CursorCopy)
	}
	return e.Cursor(ui.CursorMove)
}

func (w *Workbench) beginEditorDrag(t *docTab, ev ui.InputEvent) *editorTextDrag {
	copyMod := ui.Ctrl
	if w.goos == "darwin" {
		copyMod = ui.Alt
	}
	if ev.Button != 0 || ev.Clicks != 1 || ev.Pointer != ui.PointerMouse ||
		ev.Mods != 0 && ev.Mods != copyMod || t.st == nil || t.st.Buffer == nil || !w.canDragText(t) {
		return nil
	}
	st := t.st
	return &editorTextDrag{
		buf: st.Buffer, version: st.Buffer.Version(), source: st.Selection(),
		x: ev.X, y: ev.Y, mods: ev.Mods,
		definition: ev.Mods == ui.Ctrl && st.NoDefinitionClick,
	}
}

func (d *editorTextDrag) current(st *editor.State) bool {
	return st != nil && d.buf == st.Buffer && d.version == d.buf.Version()
}

func (d *editorTextDrag) contains(off int) bool {
	return off >= d.source.Start() && off <= d.source.End()
}

// A normal press leaves one caret. Option adds one instead, which MyGo
// merges with the selection it touches, retaining the newest direction.
func (d *editorTextDrag) checkPress(st *editor.State) bool {
	if !d.checked {
		s := st.Selection()
		d.checked, d.press = true, s.Head
		if d.mods == ui.Alt {
			d.hit = s.Start() == d.source.Start() && s.End() == d.source.End()
		} else {
			d.hit = s.Empty() && d.contains(s.Head)
			d.definition = d.definition && s.Empty()
		}
	}
	return d.hit || d.definition
}

func (w *Workbench) editorDragInput(t *docTab, ev ui.InputEvent) bool {
	if ev.Kind == ui.InputPointerDown {
		t.textDrag = w.beginEditorDrag(t, ev)
		return false
	}
	d := t.textDrag
	if d == nil {
		return false
	}
	if !d.current(t.st) {
		t.textDrag = nil
		return false
	}
	switch ev.Kind {
	case ui.InputPointerMove, ui.InputScroll:
		if d.canceled {
			return true
		}
		if !d.checkPress(t.st) {
			t.textDrag = nil
			return false
		}
		dx, dy := ev.X-d.x, ev.Y-d.y
		d.moving = d.hit && (d.moving || ev.Kind == ui.InputScroll || dx*dx+dy*dy >= theme.Space4*theme.Space4)
		return !d.hit
	case ui.InputPointerUp:
		if ev.Button == 0 {
			t.textDrag = nil
			if d.checkPress(t.st) {
				d.finish(t, ev)
			}
		}
	case ui.InputKeyDown, ui.InputCommand, ui.InputText:
		if (ev.Kind != ui.InputKeyDown || ev.Key != ui.KeyUnknown) && !d.canceled && d.checkPress(t.st) {
			d.canceled = true
			t.st.SetSelections(d.source)
			return ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape
		}
	}
	return false // MyGo must receive the release to end pointer capture.
}

func (d *editorTextDrag) finish(t *docTab, ev ui.InputEvent) {
	st := t.st
	bounds := ui.Rect{W: t.editorBounds.W, H: t.editorBounds.H}
	if ev.Canceled || d.canceled || st.ReadOnly || !bounds.Contains(ev.X, ev.Y) {
		st.SetSelections(d.source)
		return
	}
	if !d.moving {
		if d.definition && st.OnDefinition != nil {
			st.Select(d.press, d.press)
			st.OnDefinition(d.press)
		}
		return
	}
	drop := st.Cursor()
	if d.contains(drop) {
		st.SetSelections(d.source)
		return
	}
	start, end := d.source.Start(), d.source.End()
	text := d.buf.Slice(start, end)
	edits := []editor.Edit{{Start: drop, End: drop, Text: text}}
	if d.mods == 0 {
		edits = append(edits, editor.Edit{Start: start, End: end})
		if drop > end {
			drop -= len(text)
		}
	}
	d.buf.Edit(edits...)
	st.Select(drop, drop+len(text))
}
