package app

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// openEditMenu opens the editing menu of the field that has the keyboard,
// at its caret.
func openEditMenu(t *testing.T, tt *ui.Tester) {
	t.Helper()
	caret, ok := tt.TextCaret()
	if !ok {
		t.Fatal("no field has the keyboard")
	}
	tt.RightClickAt(caret.X, caret.Y+caret.H/2)
	tt.Frame()
	if len(tt.Menu()) == 0 {
		t.Fatal("no editing menu on the field")
	}
}

// newWindowTester shows the whole window of w, past its first screen and with
// its files loaded.
func newWindowTester(t *testing.T, w *Workbench) *ui.Tester {
	t.Helper()
	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }
	w.onboarding.open = false
	tt := ui.NewTester(w.View, 1100, 720)
	tt.SetLocale("en") // the menu's items are found by name
	tt.Frame()
	if w.ws != nil {
		drainFileTreeUpdates(t, updates, tt, func() bool { return w.tree.loaded(w.ws.Root()) }, "files")
	}
	return tt
}

func TestEditMenuKeepsTreeRenameOpen(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"a.txt": "a"})
	tt := newWindowTester(t, w)
	w.startRename(filepath.Join(root, "a.txt"))
	tt.Frame()
	tt.Frame()

	openEditMenu(t, tt)
	if w.tree.edit == nil {
		t.Fatal("opening the menu committed the rename")
	}
	if !w.hasModalOrOverlay() {
		t.Fatal("the open menu is not known as an overlay")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if w.tree.edit == nil {
		t.Fatal("Escape in the menu ended the rename")
	}
	if w.hasModalOrOverlay() {
		t.Fatal("the closed menu still counts as an overlay")
	}

	tt.Command("selectAll")
	openEditMenu(t, tt)
	if err := tt.ChooseMenuItem("Cut"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if w.tree.edit == nil || w.tree.edit.text != "" || tt.Clipboard() != "a.txt" {
		t.Fatalf("after cut: edit = %+v, clipboard = %q", w.tree.edit, tt.Clipboard())
	}
	tt.Type("b")
	if w.tree.edit == nil || w.tree.edit.text != "b" {
		t.Fatalf("the field lost the keyboard: edit = %+v", w.tree.edit)
	}
	w.tree.edit.text = "a.txt"

	// Leaving the field still ends the edit.
	tt.ClickAt(700, 500)
	tt.Frame()
	if w.tree.edit != nil {
		t.Fatal("leaving the field no longer ends the rename")
	}
}

func TestEditMenuKeepsTerminalRenameOpen(t *testing.T) {
	w := newTestWorkbench(t, "")
	w.term.sessions = []*termSession{{id: 1, name: "one", exited: true}}
	w.term.active, w.term.nextID = 1, 1
	w.bottomOpen, w.section = true, sectionTerminal
	tt := newWindowTester(t, w)
	for range 2 {
		if err := tt.Click("one"); err != nil {
			t.Fatal(err)
		}
	}
	tt.Frame()

	openEditMenu(t, tt)
	if w.term.rename == nil {
		t.Fatal("opening the menu committed the rename")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if w.term.rename == nil {
		t.Fatal("Escape in the menu ended the rename")
	}
	tt.Key(0, ui.KeyEscape)
	if w.term.rename != nil {
		t.Fatal("Escape no longer ends the rename")
	}
}

func TestEditMenuKeepsOverlaysOpen(t *testing.T) {
	w := newTestWorkbench(t, "")
	attachTestWorkspace(t, w, map[string]string{"a.txt": "a"})
	tt := newWindowTester(t, w)

	w.openOmni("query")
	tt.Frame()
	tt.Frame()
	tt.Command("selectAll")
	openEditMenu(t, tt)
	item, ok := tt.AccessByRole(ui.RoleMenuItem, "Cut")
	if !ok {
		t.Fatalf("Cut is not drawn in the window, menu = %q", tt.Menu())
	}
	// The press is over the menu, outside of the omnibar's own panel.
	tt.ClickAt(item.Bounds.X+item.Bounds.W/2, item.Bounds.Y+item.Bounds.H/2)
	tt.Frame()
	if !w.omni.open || w.omni.text != "" || tt.Clipboard() != "query" {
		t.Fatalf("after cut: open = %v, text = %q, clipboard = %q", w.omni.open, w.omni.text, tt.Clipboard())
	}
	tt.Type("b")
	if w.omni.text != "b" {
		t.Fatalf("the omnibar lost the keyboard: text = %q", w.omni.text)
	}
}

func TestEditMenuKeepsVimPromptOpen(t *testing.T) {
	tab := makeEditorTab(1, "a.txt", "alpha foo\nbeta foo\n")
	w, _ := vimTestWorkbench(tab)
	t.Cleanup(w.shutdown)
	tab.st.OnInput = func(ev ui.InputEvent) bool { return w.editorInputFor(tab, ev) }
	tt := newWindowTester(t, w)
	tt.ClickAt(700, 400)
	tt.Frame()
	tt.Type("/")
	tt.Type("beta")
	if w.vim.bar.draft != "beta" {
		t.Fatalf("prompt draft = %q", w.vim.bar.draft)
	}

	openEditMenu(t, tt)
	if w.vim.bar.promptID == (PromptID{}) {
		t.Fatal("opening the menu canceled the prompt")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if w.vim.bar.promptID == (PromptID{}) || w.vim.bar.draft != "beta" {
		t.Fatalf("Escape in the menu ended the prompt: %+v", w.vim.bar)
	}
	tt.Type("s")
	if w.vim.bar.draft == "beta" {
		t.Fatal("the prompt lost the keyboard")
	}
	tt.Key(0, ui.KeyEscape)
	if w.vim.bar.promptID != (PromptID{}) {
		t.Fatal("Escape no longer cancels the prompt")
	}
}
