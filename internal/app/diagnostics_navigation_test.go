package app

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/locales"
)

func TestProblemNavigationCommands(t *testing.T) {
	w := newTestWorkbench(t, "")
	commands := w.omniCommands()
	for action, mods := range map[string]ui.Modifiers{actionNextProblem: 0, actionPreviousProblem: ui.Shift} {
		i := slices.IndexFunc(commands, func(c omniCommand) bool { return c.action == action })
		if i < 0 || commands[i].disabled || commands[i].name != actionName(action) {
			t.Fatalf("unavailable problem command %q", action)
		}
		if w.termKey(&termSession{}, mods, ui.KeyF8) {
			t.Fatalf("terminal lost %s", action)
		}
		before := len(w.toasts)
		commands[i].run()
		if len(w.toasts) != before+1 || w.toasts[before].Title != locales.ProblemsEmptyTitle() || w.activeTab() != nil {
			t.Fatalf("%s with no problems changed tabs or missed the empty notice", action)
		}
	}
}

func TestProblemNavigationWorkspace(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"a.go": "猫 test", "b.go": "clean", "c.go": "abcdef"})
	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }
	a, b, c := filepath.Join(root, "a.go"), filepath.Join(root, "b.go"), filepath.Join(root, "c.go")
	w.onDiagnostics(root+filepath.FromSlash("/./a.go"), 0, []lsp.Diagnostic{
		{Range: lsp.Range{Start: 4, End: 8}, Severity: 1},
		{Range: lsp.Range{Start: 0, End: 3}, Severity: 2},
	})
	w.onDiagnostics(c, 0, []lsp.Diagnostic{{Range: lsp.Range{Start: 2, End: 2}, Severity: 4}})
	w.toggleProblemFile(a)
	expect := func(path string, start, end int) {
		t.Helper()
		tab := w.activeTab()
		if tab == nil || tab.path != path || tab.preview || !tab.focusEditor {
			t.Fatalf("wanted focused, pinned %q, got %+v", path, tab)
		}
		pumpUpdatesUntil(t, updates, func() bool { return tab.kind == kindText })
		if sel := tab.st.Selection(); sel.Anchor != start || sel.Head != end {
			t.Fatalf("%s selection = %+v, want %d..%d", path, sel, start, end)
		}
	}
	w.run(actionPreviousProblem)
	expect(c, 2, 2)
	for _, tc := range []struct {
		mods       ui.Modifiers
		path       string
		start, end int
	}{
		{0, a, 0, 3}, {0, a, 4, 8}, {ui.Shift, a, 0, 3}, {ui.Shift, c, 2, 2},
	} {
		if !w.editorInput(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyF8, Mods: tc.mods}) {
			t.Fatal("editor did not handle problem shortcut")
		}
		expect(tc.path, tc.start, tc.end)
	}
	if !w.problems.collapsed[a] || !w.nav.CanBack() {
		t.Fatal("navigation changed panel expansion or omitted history")
	}
	clean := w.openFile(b, false)
	pumpUpdatesUntil(t, updates, func() bool { return clean.kind == kindText })
	w.run(actionNextProblem)
	expect(c, 2, 2)
	w.activate(clean.id, true)
	w.run(actionPreviousProblem)
	expect(a, 4, 8)
}

func TestProblemNavigationSelection(t *testing.T) {
	tab := makeEditorTab(1, "a.go", "0123456789")
	entries := []problemEntry{
		{start: 1, end: 3}, {start: 1, end: 3}, {start: 1, end: 8}, {start: 4, end: 6},
		{start: 8, end: 8}, {start: 9, end: 15}, {start: 13, end: 16}, {start: 20, end: 21},
	}
	for _, tc := range []struct {
		anchor, head, prev, next int
	}{
		{0, 0, -1, 0}, {3, 3, 2, 3}, {7, 3, 2, 3}, // caret or arbitrary selection
		{1, 3, -1, 2}, {3, 1, -1, 2}, // duplicate ranges, both selection directions
		{1, 8, 1, 3}, {4, 6, 2, 4}, {8, 8, 3, 5}, // nested and empty ranges
		{9, 10, 4, 6}, {10, 10, 5, len(entries)}, // clamped after opening a shorter file
	} {
		tab.st.Select(tc.anchor, tc.head)
		if got := adjacentProblemIndex(entries, tab, 1); got != tc.next {
			t.Errorf("next from %d..%d = %d, want %d", tc.anchor, tc.head, got, tc.next)
		}
		if got := adjacentProblemIndex(entries, tab, -1); got != tc.prev {
			t.Errorf("previous from %d..%d = %d, want %d", tc.anchor, tc.head, got, tc.prev)
		}
	}
}

func TestProblemNavigationDuringLoad(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"main.go": "abc\ndef\n"})
	path := filepath.Join(root, "main.go")
	updates := make(chan func(), 32)
	w.updateFn = func(fn func()) { updates <- fn }
	w.openWait = 0
	w.onDiagnostics(path, 0, []lsp.Diagnostic{
		{Range: lsp.Range{Start: 0, End: 3}},
		{Range: lsp.Range{Start: 0, End: 3}},
		{Range: lsp.Range{Start: 4, End: 7}},
	})
	w.run(actionNextProblem)
	tab := w.activeTab()
	if tab == nil || tab.kind != kindLoading || tab.goRange == nil || *tab.goRange != (lsp.Range{Start: 0, End: 3}) {
		t.Fatalf("expected pending first diagnostic, got %+v", tab)
	}
	tab.cliLocation, tab.hasScroll = [2]int{1, 1}, true
	w.run(actionNextProblem)
	pumpUpdatesUntil(t, updates, func() bool { return tab.kind == kindText })
	if tab != w.activeTab() || tab.goRange != nil || tab.hasScroll || !tab.focusEditor || tab.st.SelectedText() != "def" {
		t.Fatalf("latest problem did not win on load, selection = %+v", tab.st.Selection())
	}
	w.run(actionPreviousProblem)
	if sel := tab.st.Selection(); sel != (editor.Selection{Anchor: 0, Head: 3}) {
		t.Fatalf("previous = %+v, want 0..3", sel)
	}
	w.run(actionPreviousProblem)
	if tab.st.SelectedText() != "def" {
		t.Fatal("previous got stuck on a duplicate instead of wrapping")
	}
}
