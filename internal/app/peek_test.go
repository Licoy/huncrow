package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func beginPeekTest(w *Workbench, kind lookupKind) uint64 {
	t := w.activeTab()
	return w.lsp.def.begin(time.Now(), t, t.st.Cursor(), t.st.Cursor(), t.st.Buffer.Version(), kind)
}

func TestPeekSameFileRequiresDeclaration(t *testing.T) {
	if _, _, ok := lookupPeekDefinition.sameFileDefinition("use(value);\nuse(value);", 16, nil); ok {
		t.Fatal("a usage was presented as a definition")
	}
	a, b, ok := lookupPeekDefinition.sameFileDefinition("int value;\nuse(value);", 5, nil)
	if !ok || a != 4 || b != 9 {
		t.Fatalf("definition at the declaration = %d..%d, found=%t", a, b, ok)
	}
}

func TestPeekSameFileEscapeAndJump(t *testing.T) {
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	updates := make(chan func(), 64)
	w.updateFn = func(f func()) { updates <- f }
	text := "int value;\n" + strings.Repeat("// code\n", 100) + "int main() { return value; }"
	src := makeEditorTab(1, filepath.Join(t.TempDir(), "main.c"), text)
	src.access, src.focusEditor = standaloneDocument, true
	src.st.OnInput = func(ev ui.InputEvent) bool { return w.editorInputFor(src, ev) }
	w.tabs, w.active = []*docTab{src}, src.id
	tt := ui.NewTester(w.View, theme.WindowMinWidth, theme.WindowMinHeight)
	offset := strings.LastIndex(text, "value")
	src.st.Select(offset, offset+1)
	tt.Frame()
	before, scroll, selection := w.place(), src.st.ScrollY(), src.st.Selection()
	open := func() {
		w.run(actionPeekDefinition)
		pumpUpdatesUntil(t, updates, func() bool { return !w.lsp.def.inFlight() })
		tt.Frame()
		s := w.lsp.def.peek
		if w.lsp.def.phase != defPeeking || s == nil || s.st == nil || !s.st.ReadOnly ||
			s.st == src.st || s.line != 1 || s.st.Buffer != src.st.Buffer {
			t.Fatalf("same-file preview = %+v, message = %q", s, w.lsp.def.message)
		}
	}
	open()
	tt.Key(0, ui.KeyPageDown)
	tt.Type("x")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if w.lsp.def.phase != defIdle || !src.st.Focused() || src.st.ScrollY() != scroll ||
		src.st.Selection() != selection || src.st.Buffer.String() != text || w.nav.CanBack() {
		t.Fatalf("Escape changed the source or history: focus=%t scroll=%v selection=%v", src.st.Focused(), src.st.ScrollY(), src.st.Selection())
	}
	open()
	tt.Key(0, ui.KeyEnter)
	if src.st.SelectedText() != "value" || src.st.CursorPos().Line != 0 || w.lsp.def.phase != defIdle {
		t.Fatalf("Enter did not select the definition: %+v", src.st.Selection())
	}
	if got, ok := w.nav.Back(w.place()); !ok || got != before {
		t.Fatalf("navigation back = %+v, %t, want %+v", got, ok, before)
	}
}

func TestPeekImplementationSwitchesAndUsesUnsavedText(t *testing.T) {
	w, src, path, updates := implementationWorkbench(t)
	target := w.openFile(path, false)
	pumpUpdatesUntil(t, updates, func() bool { return target.kind == kindText })
	target.st.Buffer.Edit(editor.Edit{Start: 0, End: target.st.Buffer.Len(), Text: "package p\n/* 🚀 */type Box struct{}\n"})
	w.activate(src.id, false)
	tt := ui.NewTester(w.View, theme.WindowMinWidth, theme.WindowMinHeight)
	locs := []lsp.PeekLocation{
		{Path: src.path, Start: lsp.Position{Line: 2}, End: lsp.Position{Line: 2, Character: 4}},
		{Path: path, Start: lsp.Position{Line: 1, Character: 13}, End: lsp.Position{Line: 1, Character: 16}, Encoding: lsp.PositionUTF16},
	}
	gen := beginPeekTest(w, lookupPeekImplementation)
	w.finishLookup(src, w.lsp.gen, gen, lookupResult{kind: lookupPeekImplementation, peek: locs}, nil)
	tt.Frame()
	s := w.lsp.def.peek
	if w.lsp.defPicker.open || s == nil || s.target != src || s.sel != 0 || s.line != 3 {
		t.Fatalf("unexpected implementation preview: %+v", s)
	}
	tt.Key(0, ui.KeyUp)
	if s.sel != 1 || s.line != 2 || s.target != target || s.st.Buffer != target.st.Buffer || w.activeTab() != src {
		t.Fatalf("Up did not preview unsaved target: %+v", s)
	}
	tt.Key(0, ui.KeyDown)
	if s.sel != 0 {
		t.Fatalf("Down did not wrap to first target: %d", s.sel)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if w.activeTab() != target || target.st.SelectedText() != "Box" || w.lsp.def.phase != defIdle {
		t.Fatalf("Enter opened the wrong target or range: %s %q", w.activeTab().path, target.st.SelectedText())
	}
}

func TestPeekDiscardsCanceledAndSupersededReads(t *testing.T) {
	w, ws, root := newCodeActionTestWorkbench(t)
	updates := make(chan func(), 8)
	w.updateFn = func(f func()) { updates <- f }
	src := makeWorkspaceTextTab(1, ws, filepath.Join(root, "source.go"), "package p")
	w.tabs, w.active = []*docTab{src}, src.id
	first := filepath.Join(root, "first.go")
	if err := os.WriteFile(first, []byte("package p\nfunc First() {}"), 0600); err != nil {
		t.Fatal(err)
	}
	gen := beginPeekTest(w, lookupPeekDefinition)
	locs := []lsp.PeekLocation{{Path: first}, {Path: src.path}}
	w.finishLookup(src, w.lsp.gen, gen, lookupResult{kind: lookupPeekDefinition, peek: locs}, nil)
	queuedRead := func() func() {
		select {
		case f := <-updates:
			return f
		case <-time.After(5 * time.Second):
			t.Fatal("missing peek read callback")
			return nil
		}
	}
	old := queuedRead()
	w.movePeek(1)
	old()
	if s := w.lsp.def.peek; s.sel != 1 || s.st.Buffer != src.st.Buffer {
		t.Fatalf("late response replaced the selected preview: %+v", s)
	}
	w.movePeek(-1)
	closed := queuedRead()
	w.jumpToPeek()
	w.closePeek()
	closed()
	if w.lsp.def.peek != nil || w.lsp.defCancel != nil || w.activeTab() != src || len(w.tabs) != 1 {
		t.Fatal("a canceled preview reopened or jumped to its file")
	}
}

func TestPeekLoadFailureAndEarlyEnter(t *testing.T) {
	w, src, target, updates := implementationWorkbench(t)
	locs := []lsp.PeekLocation{
		{Path: filepath.Join(w.ws.Root(), "missing.go")},
		{Path: target, Start: lsp.Position{Line: 2, Character: 5}, End: lsp.Position{Line: 2, Character: 11}},
	}
	gen := beginPeekTest(w, lookupPeekImplementation)
	w.finishLookup(src, w.lsp.gen, gen, lookupResult{kind: lookupPeekImplementation, peek: locs}, nil)
	s := w.lsp.def.peek
	pumpUpdatesUntil(t, updates, func() bool { return s.message != "" })
	if s.st != nil || w.activeTab() != src {
		t.Fatalf("failed read left the preview: %+v", s)
	}
	w.movePeek(1)
	w.jumpToPeek()
	pumpUpdatesUntil(t, updates, func() bool { return w.activeTab() != src && w.activeTab().kind == kindText })
	if got := w.activeTab().st.SelectedText(); got != "Square" {
		t.Fatalf("jump while loading selected %q, want Square", got)
	}
}

func TestPeekRejectsEmptyStaleAndCanceledLookups(t *testing.T) {
	w, src, _, _ := implementationWorkbench(t)
	gen := beginPeekTest(w, lookupPeekDefinition)
	w.finishLookup(src, w.lsp.gen, gen, lookupResult{kind: lookupPeekDefinition}, nil)
	if d := &w.lsp.def; d.phase != defEmpty || d.message != locales.LspNoDefinition() {
		t.Fatalf("empty definition: %v, %q", d.phase, d.message)
	}
	w.run(actionPeekImplementation)
	if d := &w.lsp.def; d.phase != defEmpty || d.message != locales.LspImplementationNoServer() {
		t.Fatalf("implementation without server: %v, %q", d.phase, d.message)
	}
	res := lookupResult{kind: lookupPeekDefinition, peek: []lsp.PeekLocation{{Path: src.path}}}
	gen = beginPeekTest(w, lookupPeekDefinition)
	src.st.Select(1, 1)
	w.finishLookup(src, w.lsp.gen, gen, res, nil)
	if w.lsp.def.phase != defIdle {
		t.Fatal("lookup survived a moved cursor")
	}
	gen = beginPeekTest(w, lookupPeekDefinition)
	ctx, cancel := context.WithCancel(t.Context())
	w.lsp.defCancel = cancel
	w.observeWindowInput(nil, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEscape})
	w.finishLookup(src, w.lsp.gen, gen, res, nil)
	if ctx.Err() != context.Canceled || w.lsp.def.phase != defIdle || w.lsp.def.peek != nil {
		t.Fatal("Escape did not cancel the pending lookup")
	}
}
