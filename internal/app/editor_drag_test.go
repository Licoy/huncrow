package app

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func editorDragPoint(t *testing.T, tt *ui.Tester, st *editor.State, off int) ui.Point {
	t.Helper()
	st.Select(off, off)
	tt.Frame()
	r, ok := tt.TextCaret()
	if !ok {
		t.Fatal("editor has no input caret")
	}
	return ui.Point{X: r.X, Y: r.Y + r.H/2}
}

func TestEditorDragNative(t *testing.T) {
	const src = "你好 world\n!"
	for _, tc := range []struct{ mode, gesture string }{
		{"line", "drag"}, {"line", "double click"}, {"column", "double click"},
	} {
		t.Run(tc.mode+"/"+tc.gesture, func(t *testing.T) {
			w, tab := makeColumnTestWorkbench(src, tc.mode)
			tab.focusEditor = true
			tt := ui.NewTester(w.View, 900, 600)
			st := tab.st
			start := editorDragPoint(t, tt, st, len("你好 "))
			inside := editorDragPoint(t, tt, st, len("你好 wo"))
			end := editorDragPoint(t, tt, st, len("你好 world"))
			to := editorDragPoint(t, tt, st, len(src))
			if tc.gesture == "drag" {
				tt.Press(start.X, start.Y)
				tt.Move(end.X, end.Y)
				tt.Release(end.X, end.Y)
			} else {
				tt.ClickAt(inside.X, inside.Y)
				tt.ClickAt(inside.X, inside.Y)
			}
			if got := st.SelectedText(); got != "world" {
				t.Fatalf("initial selection %q", got)
			}
			tt.Advance(time.Second)
			tt.Press(inside.X, inside.Y)
			tt.Move(start.X, start.Y)
			tt.Move(to.X, to.Y)
			tt.Release(to.X, to.Y)
			if got := st.Buffer.String(); got != "你好 \n!world" || st.SelectedText() != "world" {
				t.Fatalf("drop produced %q with selection %q", got, st.SelectedText())
			}
			if !st.Run(editor.Undo) || st.Buffer.String() != src || st.Buffer.CanUndo() {
				t.Fatalf("expected a single undo step, got %q", st.Buffer.String())
			}
		})
	}
}

func TestEditorDragCancel(t *testing.T) {
	const src = "alpha bravo"
	for _, how := range []string{"escape", "capture", "focus", "outside", "overlap", "readonly", "version", "buffer", "peer"} {
		t.Run(how, func(t *testing.T) {
			w, tab := makeColumnTestWorkbench(src, "line")
			tab.focusEditor = true
			tt := ui.NewTester(w.View, 900, 600)
			st := tab.st
			from := editorDragPoint(t, tt, st, 2)
			to := editorDragPoint(t, tt, st, len(src))
			st.Select(5, 0)
			tt.Frame()
			tt.Press(from.X, from.Y)
			tt.Move(to.X, to.Y)
			if tab.textDrag == nil || !tab.textDrag.moving {
				t.Fatal("drag did not start")
			}
			want := src
			switch how {
			case "escape":
				tt.Key(0, ui.KeyEscape)
				tt.Move(from.X, from.Y)
			case "capture":
				tt.CancelPress()
			case "focus":
				tt.SetFocused(false)
			case "outside":
				to = ui.Point{}
			case "overlap":
				to = from
			case "readonly":
				st.ReadOnly = true
			case "version":
				want = "changed"
				st.Buffer.Reset(want)
			case "buffer":
				want = "new"
				st.Buffer = editor.NewBuffer(want)
			case "peer":
				tab.st = &editor.State{Buffer: st.Buffer}
				tab.st.Select(len(src), len(src))
			}
			tt.Release(to.X, to.Y)
			if how == "peer" && tab.st.Cursor() != len(src) {
				t.Fatal("drag changed another view of the same buffer")
			}
			if got := st.Buffer.String(); got != want || st.Buffer.CanUndo() || tab.textDrag != nil {
				t.Fatalf("cancel left %q, drag %+v", got, tab.textDrag)
			}
			if want == src && tab.st == st && !slices.Equal(st.Selections(), []editor.Selection{{Anchor: 5, Head: 0}}) {
				t.Fatalf("cancel lost selection: %+v", st.Selections())
			}
		})
	}
}

func TestEditorDragClickRouting(t *testing.T) {
	for _, goos := range []string{"linux", "windows", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			w, tab := makeColumnTestWorkbench("alpha bravo", "line")
			w.goos = goos
			tab.focusEditor = true
			st := tab.st
			var jumps []int
			st.OnDefinition = func(off int) { jumps = append(jumps, off) }
			tt := ui.NewTester(w.View, 900, 600)
			inside := editorDragPoint(t, tt, st, 2)
			outside := editorDragPoint(t, tt, st, 8)
			st.Select(0, 5)
			tt.Frame()
			tt.ClickAt(inside.X, inside.Y)
			if st.Selection() != (editor.Selection{Anchor: 2, Head: 2}) {
				t.Fatalf("click did not collapse the selection: %+v", st.Selections())
			}
			st.Select(0, 5)
			tt.Frame()
			tt.ClickAtWith(ui.Alt, outside.X, outside.Y)
			if !slices.Equal(st.Selections(), []editor.Selection{{Head: 5}, {Anchor: 8, Head: 8}}) {
				t.Fatalf("Alt-click lost the extra cursor: %+v", st.Selections())
			}
			if goos != "darwin" {
				for _, p := range []ui.Point{inside, outside} {
					st.Select(0, 5)
					tt.Frame()
					tt.ClickAtWith(ui.Ctrl, p.X, p.Y)
				}
				if !slices.Equal(jumps, []int{2, 8}) {
					t.Fatalf("Ctrl-click jumped to %v", jumps)
				}
			}
			if st.Buffer.CanUndo() {
				t.Fatal("click edited the buffer")
			}
		})
	}
}

func TestEditorDragCopy(t *testing.T) {
	for _, goos := range []string{"windows", "linux", "darwin"} {
		for _, drop := range []int{0, 5, 8} {
			w, tab := makeColumnTestWorkbench("ab你cd!", "line")
			w.goos = goos
			st := tab.st
			st.OnDefinition = func(off int) { t.Fatalf("copy triggered a definition jump to %d", off) }
			tab.editorBounds = ui.Rect{W: 100, H: 100}
			mod := ui.Ctrl
			if goos == "darwin" {
				mod = ui.Alt
			} else {
				st.NoDefinitionClick = true
			}
			source := editor.Selection{Anchor: 7, Head: 2}
			st.SetSelections(source)
			st.OnInput(ui.InputEvent{Kind: ui.InputPointerDown, Clicks: 1, Mods: mod})
			// Replay the native selection changes between OnInput callbacks.
			setGesture := func(head int) {
				gesture := editor.Selection{Anchor: 5, Head: head}
				if mod == ui.Alt {
					st.SetSelections(source, gesture)
				} else {
					st.SetSelections(gesture)
				}
			}
			setGesture(5)
			st.OnInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 10})
			setGesture(drop)
			st.OnInput(ui.InputEvent{Kind: ui.InputPointerUp, X: 10})
			want := map[int]string{0: "你cdab你cd!", 5: "ab你cd!", 8: "ab你cd!你cd"}[drop]
			if got := st.Buffer.String(); got != want || st.SelectedText() != "你cd" || st.Buffer.CanUndo() != (drop != 5) {
				t.Fatalf("%s drop at %d: got %q selection %q", goos, drop, got, st.SelectedText())
			}
		}
	}
}
