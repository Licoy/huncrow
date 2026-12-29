package app

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestEditorDragColumnNative(t *testing.T) {
	const src = "abcdef\nABCDEF\n123456\n.\n"
	w, tab := makeColumnTestWorkbench(src, "column")
	tab.focusEditor = true
	tt := ui.NewTester(w.View, 900, 600)
	st := tab.st
	point := func(line, col int) ui.Point {
		return editorDragPoint(t, tt, st, st.Buffer.Offset(editor.Pos{Line: line, Col: col}))
	}
	start, end, inside, dest := point(0, 1), point(1, 3), point(1, 2), point(2, 4)
	tt.Press(start.X, start.Y)
	tt.Move(end.X, end.Y)
	tt.Release(end.X, end.Y)
	original := st.Selections()
	if got := st.SelectedText(); got != "bc\nBC" {
		t.Fatalf("expected a rectangular selection, got %q", got)
	}
	tt.Advance(time.Second)
	tt.Press(inside.X, inside.Y)
	tt.Move(dest.X, dest.Y)
	tt.CancelPress()
	if !slices.Equal(st.Selections(), original) || len(tab.colSel.validSpans(st)) != len(original) {
		t.Fatalf("lost rectangle after cancel: %+v", st.Selections())
	}
	tt.Advance(time.Second)
	tt.Press(inside.X, inside.Y)
	tt.Move(start.X, start.Y)
	tt.Move(dest.X, dest.Y)
	tt.Release(dest.X, dest.Y)
	if got := st.Buffer.String(); got != "adef\nADEF\n1234bc56\n.   BC\n" || st.SelectedText() != "bc\nBC" {
		t.Fatalf("drop produced %q, selected %q", got, st.SelectedText())
	}
	if !st.Run(editor.Undo) || st.Buffer.String() != src || st.Buffer.CanUndo() {
		t.Fatalf("expected single undo back to %q, got %q", src, st.Buffer.String())
	}
}

type editorBlockDropCase struct {
	name, src   string
	top, bottom int
	left, right int
	mod         ui.Modifiers
	target      editor.Pos
	want        string
}

func TestEditorDragColumnDrop(t *testing.T) {
	for _, tc := range []editorBlockDropCase{
		{"right", "abcdef\nABCDEF", 0, 1, 1, 3, 0, editor.Pos{Line: 0, Col: 5}, "adebcf\nADEBCF"},
		{"left", "abcdef\nABCDEF", 0, 1, 2, 4, 0, editor.Pos{}, "cdabef\nCDABEF"},
		{"shift shared row", "abcdef\nABCDEF\n123456", 0, 1, 1, 3, 0, editor.Pos{Line: 1, Col: 5}, "adef\nADEbcF\n12345BC6"},
		{"append", "abcd\nEFGH\nx", 0, 1, 1, 3, 0, editor.Pos{Line: 2, Col: 1}, "ad\nEH\nxbc\n FG"},
		{"inside tab", "abcdef\nABCDEF\n1234\n\tz", 0, 1, 1, 3, 0, editor.Pos{Line: 2, Col: 2}, "adef\nADEF\n12bc34\nBC\tz"},
		{"wide and short", "ab你z\nx\n12😀!\n----\nabcde\nq", 0, 2, 2, 4, 0, editor.Pos{Line: 3, Col: 3}, "abz\nx\n12!\n---你-\nabcde\nq  😀"},
		{"copy up", "X\nY\nabcd\nEFGH", 2, 3, 1, 3, ui.Alt, editor.Pos{Line: 0, Col: 1}, "Xbc\nYFG\nabcd\nEFGH"},
		{"copy down", "abcd\nEFGH\nX", 0, 1, 1, 3, ui.Alt, editor.Pos{Line: 2, Col: 1}, "abcd\nEFGH\nXbc\n FG"},
		{"copy right", "abcdef\nABCDEF", 0, 1, 1, 3, ui.Ctrl, editor.Pos{Line: 0, Col: 5}, "abcdebcf\nABCDEBCF"},
		{"partial overlap", "xyz\nabcdef\nABCDEF", 1, 2, 1, 3, 0, editor.Pos{Line: 0, Col: 2}, "xyz\nabcdef\nABCDEF"},
		{"same block", "abcdef\nABCDEF", 0, 1, 1, 3, ui.Alt, editor.Pos{Line: 0, Col: 2}, "abcdef\nABCDEF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tab, selected := replayEditorBlockDrop(t, tc)
			st := tab.st
			if got := st.Buffer.String(); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if spans := tab.colSel.validSpans(st); len(spans) != tc.bottom-tc.top+1 {
				t.Fatalf("invalid rectangle %+v", spans)
			}
			for i, sel := range st.Selections() {
				if got := st.Buffer.Slice(sel.Start(), sel.End()); got != selected[i] {
					t.Fatalf("row %d selected unrelated bytes %q", i, got)
				}
			}
			if st.Buffer.CanUndo() != (tc.src != tc.want) {
				t.Fatal("overlap created an edit or valid drop was lost")
			}
			if tc.src != tc.want && (!st.Run(editor.Undo) || st.Buffer.String() != tc.src || st.Buffer.CanUndo()) {
				t.Fatalf("single undo lost text: %q", st.Buffer.String())
			}
		})
	}
}

func replayEditorBlockDrop(t *testing.T, tc editorBlockDropCase) (*docTab, []string) {
	t.Helper()
	w, tab := makeColumnTestWorkbench(tc.src, "column")
	st := tab.st
	st.TabSize = 4
	tab.editorBounds = ui.Rect{W: 100, H: 100}
	w.goos = "linux"
	if tc.mod == ui.Alt {
		w.goos = "darwin"
	}
	tab.colSel = columnSelState{anchorLine: tc.bottom, anchorCol: tc.right, headLine: tc.top, headCol: tc.left}
	tab.colSel.setRect(st, st.Buffer.Snapshot())
	original := st.Selections()
	selected := make([]string, len(original))
	for i, s := range original {
		selected[i] = st.Buffer.Slice(s.Start(), s.End())
	}
	from := original[len(original)-1].Start()
	setGesture := func(head int) {
		gesture := editor.Selection{Anchor: from, Head: head}
		if tc.mod == ui.Alt {
			st.SetSelections(append(original, gesture)...)
		} else {
			st.SetSelections(gesture)
		}
	}
	st.OnInput(ui.InputEvent{Kind: ui.InputPointerDown, Clicks: 1, Mods: tc.mod})
	setGesture(from)
	w.syncColumnDrag(tab)
	st.OnInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 10})
	if tab.textDrag == nil || !tab.textDrag.moving {
		t.Fatal("column drag did not start")
	}
	setGesture(st.Buffer.Offset(tc.target))
	w.syncColumnDrag(tab)
	st.OnInput(ui.InputEvent{Kind: ui.InputPointerUp, X: 10})
	return tab, selected
}
