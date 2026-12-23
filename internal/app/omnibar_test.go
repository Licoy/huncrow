package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/search"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func newTestWorkbench(t *testing.T, goos string) *Workbench {
	t.Helper()
	w := New(Options{})
	t.Cleanup(w.shutdown)
	if goos != "" && w.goos != goos {
		w.goos = goos
		w.rebuildKeymap()
	}
	return w
}

func modFor(goos string) ui.Modifiers {
	if goos == "darwin" {
		return ui.Super
	}
	return ui.Ctrl
}

func attachTestWorkspace(t *testing.T, w *Workbench, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	ws, err := workspace.Open(dir, workspace.Options{})
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}
	w.ws = ws
	t.Cleanup(func() { _ = ws.Close() })

	ix := search.NewIndex(ws.Root(), search.IndexOptions{})
	if err := ix.Refresh(context.Background()); err != nil {
		t.Fatalf("index refresh: %v", err)
	}
	w.index = &fileIndex{ix: ix, stop: func() {}, ready: true}

	entries, err := ws.List(ws.Root())
	if err != nil {
		t.Fatalf("ws.List: %v", err)
	}
	w.tree.reset()
	w.tree.setEntries(ws.Root(), entries)
	return ws.Root()
}

func tapShift(tt *ui.Tester, code ui.KeyCode, hold time.Duration) {
	tt.CodeDown(ui.Shift, code)
	if hold > 0 {
		tt.Advance(hold)
	}
	tt.CodeUp(0, code)
}

// TestOmnibarEntryBesidePanel presses the part of the entry that shows
// beside the panel, which stays in the middle of the window where the menu
// bar moves the entry aside.
func TestOmnibarEntryBesidePanel(t *testing.T) {
	w := newTestWorkbench(t, "windows")
	tt := ui.NewTester(w.View, int(theme.TitleBarMenuMinWidth), 720)
	entry, ok := tt.Find(locales.OmnibarPlaceholder())
	if !ok {
		t.Fatal("missing omnibar entry")
	}
	w.openOmni(prefixHelp)
	tt.Frame()
	x, y := entry.X+entry.W-theme.Space5, entry.Y+entry.H/2
	if panel, ok := tt.AccessByRole(ui.RoleDialog, locales.OmnibarPlaceholder()); !ok || x <= panel.Bounds.X+panel.Bounds.W {
		t.Fatalf("the entry at %.0f should show beside the panel, %+v", x, panel.Bounds)
	}
	tt.Press(x, y)
	if !w.omni.open {
		t.Fatal("pressing the entry closed the omnibar")
	}
	tt.Release(x, y)
	if !w.omni.open || w.omni.text != "" || !tt.Focused(locales.OmnibarPlaceholder()) {
		t.Fatalf("clicking the entry: open=%v text=%q; want the omnibar anew", w.omni.open, w.omni.text)
	}
	tt.ClickAt(entry.X+entry.W+theme.Space24, y)
	if w.omni.open {
		t.Fatal("clicking the title bar should close the omnibar")
	}
}

func TestCommandPOpensOmnibarAcrossContexts(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			w := newTestWorkbench(t, goos)
			mod := modFor(goos)
			tt := ui.NewTester(w.View, 1100, 720)

			// 1. From Welcome screen.
			tt.Key(mod, ui.KeyP)
			if !w.omni.open {
				t.Fatalf("expected omnibar open from Welcome screen on %s", goos)
			}
			if !tt.Focused(locales.OmnibarPlaceholder()) {
				t.Fatalf("expected omni-input focused after %s+P", goos)
			}

			// 2. Switch between Command Palette (Mod+Shift+P) and Files (Mod+P) while open.
			// Note: on macOS host, MyGo's TextInputBase claims Ctrl+P as the Cocoa/Emacs
			// cursor-up shortcut, so only test in-input Mod+P switching when goos matches
			// the host platform's modifier semantics.
			if (goos == "darwin") == (runtime.GOOS == "darwin") {
				tt.Key(mod|ui.Shift, ui.KeyP)
				if !w.omni.open || w.omni.text != prefixCommands {
					t.Fatalf("Mod+Shift+P while open: open=%v text=%q; want %q", w.omni.open, w.omni.text, prefixCommands)
				}
				if !tt.Focused(locales.OmnibarPlaceholder()) {
					t.Fatalf("expected omni-input focused after Mod+Shift+P")
				}
				tt.Type("theme")
				if w.omni.text != ">theme" {
					t.Fatalf("typing after Mod+Shift+P: text=%q; want %q", w.omni.text, ">theme")
				}

				tt.Key(mod, ui.KeyP)
				if !w.omni.open || w.omni.text != "" {
					t.Fatalf("Mod+P while open: open=%v text=%q; want empty", w.omni.open, w.omni.text)
				}
				if !tt.Focused(locales.OmnibarPlaceholder()) {
					t.Fatalf("expected omni-input focused after switching back via Mod+P")
				}
			}

			// Close with Escape.
			tt.Key(0, ui.KeyEscape)
			if w.omni.open {
				t.Fatalf("expected omnibar closed after Escape")
			}

			// 3. From focused Editor.
			tab := makeEditorTab(1, "/tmp/demo.go", "package main\nfunc main() {}\n")
			tab.st.OnInput = w.editorInput
			tab.st.Label = tab.name()
			w.tabs = []*docTab{tab}
			w.active = tab.id
			w.nextID = 2
			tt.Frame()
			if err := tt.Click(tab.name()); err != nil {
				// Click the editor region directly if tab label matches tab bar first.
				r, ok := tt.Find(tab.name())
				if !ok {
					t.Fatalf("find tab: %v", err)
				}
				tt.ClickAt(r.X+r.W/2, r.Y+120)
			}
			tt.ClickAt(600, 360)
			tt.Key(mod, ui.KeyP)
			if !w.omni.open {
				t.Fatalf("expected omnibar open from focused Editor on %s", goos)
			}
			if !tt.Focused(locales.OmnibarPlaceholder()) {
				t.Fatalf("expected omni-input focused from Editor")
			}
			tt.Key(0, ui.KeyEscape)

			// 4. While a popup menu is open, Mod+P closes the popup menu and opens omnibar.
			w.openContextMenu(200, 200, []menuEntry{{Label: "Dummy Item", Do: func() {}}})
			tt.Frame()
			if !w.menu.ctx {
				t.Fatalf("expected context menu open")
			}
			tt.Key(mod, ui.KeyP)
			if !w.omni.open {
				t.Fatalf("expected omnibar open when popup menu was open")
			}
			if w.menu.ctx || w.menu.id != "" {
				t.Fatalf("expected popup menu closed when omnibar opened")
			}

			// 5. Clicking the titlebar omnibar entry focuses omni-input even when already open.
			if err := tt.Click(locales.OmnibarPlaceholder()); err != nil {
				t.Fatalf("click titlebar omnibar entry: %v", err)
			}
			if !w.omni.open {
				t.Fatalf("expected omnibar still open after clicking entry")
			}
			if !tt.Focused(locales.OmnibarPlaceholder()) {
				t.Fatalf("expected omni-input focused after clicking entry")
			}

			// 6. Non-US layout physical-key fallback (KeyUnknown + PhysicalKey=KeyP).
			tt.Key(0, ui.KeyEscape)
			tt.KeyAt(mod, ui.KeyP)
			if !w.omni.open {
				t.Fatalf("expected omnibar open via physical key fallback on %s", goos)
			}
		})
	}
}

func TestOmnibarClickingHelpPrefixesAndTyping(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	attachTestWorkspace(t, w, map[string]string{
		"main.go":       "package main\nfunc main() {}\n",
		"pkg/helper.go": "package pkg\nfunc Help() {}\n",
	})
	tab := makeEditorTab(1, filepath.Join(w.ws.Root(), "main.go"), "package main\nfunc main() {}\n")
	tab.st.OnInput = w.editorInput
	w.tabs = []*docTab{tab}
	w.active = tab.id
	w.nextID = 2

	tt := ui.NewTester(w.View, 1100, 720)
	tt.Key(ui.Super, ui.KeyP)
	if !w.omni.open {
		t.Fatal("expected omnibar open")
	}

	// Click "> Run Command", verify text updated, items refreshed, input stays focused, typing works immediately.
	if err := tt.Click(locales.OmniHelpCommands()); err != nil {
		t.Fatalf("click %q: %v", locales.OmniHelpCommands(), err)
	}
	if !w.omni.open || w.omni.text != prefixCommands {
		t.Fatalf("after clicking commands help: open=%v text=%q; want %q", w.omni.open, w.omni.text, prefixCommands)
	}
	if len(w.omni.items) == 0 || w.omni.items[0].help {
		t.Fatalf("expected command items after clicking %q, got %+v", locales.OmniHelpCommands(), w.omni.items)
	}
	if !tt.Focused(locales.OmnibarPlaceholder()) {
		t.Fatal("expected omni-input focused after clicking commands help")
	}
	tt.Type("theme")
	if w.omni.text != ">theme" {
		t.Fatalf("typing immediately after clicking commands help: text=%q; want %q", w.omni.text, ">theme")
	}

	// Re-open help list and click ": Go to Line".
	tt.Key(ui.Super, ui.KeyP)
	if err := tt.Click(locales.OmniHelpLine()); err != nil {
		t.Fatalf("click %q: %v", locales.OmniHelpLine(), err)
	}
	if w.omni.text != prefixLine {
		t.Fatalf("after clicking line help: text=%q; want %q", w.omni.text, prefixLine)
	}
	if !tt.Focused(locales.OmnibarPlaceholder()) {
		t.Fatal("expected omni-input focused after clicking line help")
	}
	tt.Type("2")
	if w.omni.text != ":2" {
		t.Fatalf("typing immediately after clicking line help: text=%q; want %q", w.omni.text, ":2")
	}
	if len(w.omni.items) != 1 || w.omni.items[0].disabled {
		t.Fatalf("expected actionable go-to-line item for :2, got %+v", w.omni.items)
	}

	// Re-open help list and click "# Search in Folder".
	tt.Key(ui.Super, ui.KeyP)
	if err := tt.Click(locales.OmniHelpSearch()); err != nil {
		t.Fatalf("click %q: %v", locales.OmniHelpSearch(), err)
	}
	if w.omni.text != prefixSearch {
		t.Fatalf("after clicking search help: text=%q; want %q", w.omni.text, prefixSearch)
	}
	if !tt.Focused(locales.OmnibarPlaceholder()) {
		t.Fatal("expected omni-input focused after clicking search help")
	}
	tt.Type("Help")
	if w.omni.text != "#Help" {
		t.Fatalf("typing after clicking search help: text=%q; want %q", w.omni.text, "#Help")
	}

	// Re-open help list and click "? Show These Prefixes".
	tt.Key(ui.Super, ui.KeyP)
	if err := tt.Click(locales.OmniHelpHelp()); err != nil {
		t.Fatalf("click %q: %v", locales.OmniHelpHelp(), err)
	}
	if w.omni.text != prefixHelp {
		t.Fatalf("after clicking prefix help: text=%q; want %q", w.omni.text, prefixHelp)
	}
	if !tt.Focused(locales.OmnibarPlaceholder()) {
		t.Fatal("expected omni-input focused after clicking prefix help")
	}

	// Click "... Go to File" from the help list: immediately shows workspace files and keeps input focused.
	if err := tt.Click(locales.OmniHelpFiles()); err != nil {
		t.Fatalf("click %q: %v", locales.OmniHelpFiles(), err)
	}
	if !w.omni.open || !w.omni.filesMode || w.omni.text != "" {
		t.Fatalf("after clicking files help: open=%v filesMode=%v text=%q", w.omni.open, w.omni.filesMode, w.omni.text)
	}
	if len(w.omni.items) != 2 || w.omni.items[0].help {
		t.Fatalf("expected 2 workspace file items, got %+v", w.omni.items)
	}
	if !tt.Focused(locales.OmnibarPlaceholder()) {
		t.Fatal("expected omni-input focused after clicking files help")
	}

	// Clicking a file result opens that file and closes the omnibar.
	if err := tt.Click("helper.go"); err != nil {
		t.Fatalf("click file result helper.go: %v", err)
	}
	if w.omni.open {
		t.Fatal("expected omnibar closed after clicking file result")
	}
	wantPath := filepath.Join(w.ws.Root(), "pkg", "helper.go")
	if got := w.activeTab(); got == nil || got.path != wantPath {
		t.Fatalf("active tab after clicking file result = %v; want %s", got, wantPath)
	}

	// Clicking a command that opens a picker keeps omnibar open and focused; clicking a choice closes it.
	tt.Key(ui.Super|ui.Shift, ui.KeyP)
	tt.Type(locales.CommandPickTheme())
	if err := tt.Click(locales.CommandPickTheme()); err != nil {
		t.Fatalf("click command %q: %v", locales.CommandPickTheme(), err)
	}
	if !w.omni.open || w.omni.picker != pickTheme {
		t.Fatalf("expected theme picker open, got open=%v picker=%v", w.omni.open, w.omni.picker)
	}
	if !tt.Focused(locales.CommandPickTheme()) {
		t.Fatal("expected picker input focused")
	}
	// Choose a built-in color theme from the omnibar theme picker.
	tt.Type("Dracula")
	if err := tt.Click("Dracula"); err != nil {
		t.Fatalf("click theme %q: %v", "Dracula", err)
	}
	if w.omni.open {
		t.Fatal("expected omnibar closed after choosing theme")
	}
	if w.set.ColorTheme != "dracula" {
		t.Fatalf("ColorTheme = %q; want dracula", w.set.ColorTheme)
	}

	// Clicking a workbench command executes it and closes the omnibar.
	wasLeftOpen := w.leftOpen
	tt.Key(ui.Super|ui.Shift, ui.KeyP)
	tt.Type(actionName("panel.left"))
	if err := tt.Click(actionName("panel.left")); err != nil {
		t.Fatalf("click command %q: %v", actionName("panel.left"), err)
	}
	if w.omni.open {
		t.Fatal("expected omnibar closed after running panel.left command")
	}
	if w.leftOpen == wasLeftOpen {
		t.Fatalf("expected panel.left command to toggle leftOpen from %v", wasLeftOpen)
	}
}

func TestOmnibarGoToFileWithoutFolderShowsFeedback(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	tt := ui.NewTester(w.View, 1100, 720)

	tt.Key(ui.Super, ui.KeyP)
	if err := tt.Click(locales.OmniHelpFiles()); err != nil {
		t.Fatalf("click %q: %v", locales.OmniHelpFiles(), err)
	}
	if !w.omni.open || !w.omni.filesMode {
		t.Fatalf("expected omnibar open in filesMode, got open=%v filesMode=%v", w.omni.open, w.omni.filesMode)
	}
	if len(w.omni.items) != 1 || w.omni.items[0].title != locales.OmniNoFolder() || !w.omni.items[0].disabled {
		t.Fatalf("expected no-folder item when no workspace open, got %+v", w.omni.items)
	}
	if !tt.Focused(locales.OmnibarPlaceholder()) {
		t.Fatal("expected omni-input focused")
	}
}

func TestDoubleShiftOpensFileSearch(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	root := attachTestWorkspace(t, w, map[string]string{
		"alpha.go": "package alpha\n",
		"beta.go":  "package beta\n",
	})
	tt := ui.NewTester(w.View, 1100, 720)

	// 1. From Welcome screen (CodeShiftLeft): single tap must NOT open (no double-counting).
	tapShift(tt, ui.CodeShiftLeft, 40*time.Millisecond)
	if w.omni.open {
		t.Fatal("single Shift tap must not open file search (would indicate double-counting)")
	}
	tt.Advance(150 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 40*time.Millisecond)
	if !w.omni.open || w.omni.text != "" {
		t.Fatalf("double Left Shift on Welcome screen: open=%v text=%q; want open with empty text", w.omni.open, w.omni.text)
	}
	if !tt.Focused(locales.OmnibarPlaceholder()) {
		t.Fatal("expected omni-input focused after double-Shift")
	}

	// Double-Shift while omnibar is already open with a query must not clobber it.
	tt.Type(">abc")
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	if w.omni.text != ">abc" {
		t.Fatalf("double-Shift while omnibar open clobbered text to %q; want %q", w.omni.text, ">abc")
	}

	// Close omnibar; a 3rd single Shift tap must NOT immediately reopen it.
	tt.Key(0, ui.KeyEscape)
	if w.omni.open {
		t.Fatal("expected omnibar closed after Escape")
	}
	tt.Advance(80 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 40*time.Millisecond)
	if w.omni.open {
		t.Fatal("3rd consecutive Shift tap should not trigger file search")
	}

	// Let previous tap expire, then test CodeShiftRight from focused Editor.
	tt.Advance(500 * time.Millisecond)
	tab := makeEditorTab(1, filepath.Join(root, "alpha.go"), "package alpha\n")
	tab.st.OnInput = w.editorInput
	w.tabs = []*docTab{tab}
	w.active = tab.id
	w.nextID = 2
	tt.Frame()
	tt.ClickAt(600, 360) // focus editor
	tapShift(tt, ui.CodeShiftRight, 50*time.Millisecond)
	tt.Advance(120 * time.Millisecond)
	tapShift(tt, ui.CodeShiftRight, 50*time.Millisecond)
	if !w.omni.open {
		t.Fatal("double Right Shift from focused Editor should open file search")
	}
	tt.Key(0, ui.KeyEscape)

	// 3. From focused File Tree.
	tt.Advance(500 * time.Millisecond)
	if err := tt.Click("alpha.go"); err != nil {
		t.Fatalf("click file tree row alpha.go: %v", err)
	}
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftRight, 30*time.Millisecond)
	if !w.omni.open {
		t.Fatal("double Shift from focused File Tree should open file search")
	}
}

func TestDoubleShiftRejectsNonGestures(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	tt := ui.NewTester(w.View, 1100, 720)

	// 1. Shift+A followed by Shift tap must NOT trigger.
	tt.CodeDown(ui.Shift, ui.CodeShiftLeft)
	tt.Advance(30 * time.Millisecond)
	tt.TypeKey(ui.Shift, ui.KeyA, "A")
	tt.Advance(30 * time.Millisecond)
	tt.CodeUp(0, ui.CodeShiftLeft)
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	if w.omni.open {
		t.Fatal("Shift+A followed by Shift tap must not trigger file search")
	}

	// 2. Super+Shift+P must NOT trigger double-Shift (and must not pollute next tap).
	tt.Advance(500 * time.Millisecond)
	tt.CodeDown(ui.Super, ui.CodeSuperLeft)
	tt.CodeDown(ui.Super|ui.Shift, ui.CodeShiftLeft)
	tt.Key(ui.Super|ui.Shift, ui.KeyP)
	tt.CodeUp(ui.Super, ui.CodeShiftLeft)
	tt.CodeUp(0, ui.CodeSuperLeft)
	// Super+Shift+P opens command palette with ">", close it.
	if w.omni.open {
		tt.Key(0, ui.KeyEscape)
	}
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	if w.omni.open {
		t.Fatal("Shift tap after Super+Shift+P must not trigger file search")
	}

	// 3. Slow Shift (>400ms between taps) must NOT trigger.
	tt.Advance(500 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 40*time.Millisecond)
	tt.Advance(450 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 40*time.Millisecond)
	if w.omni.open {
		t.Fatal("slow double-Shift (>400ms) must not trigger file search")
	}

	// 4. Held Shift (>350ms hold) must NOT trigger.
	tt.Advance(500 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 400*time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 40*time.Millisecond)
	if w.omni.open {
		t.Fatal("held first Shift (>350ms) must not trigger file search")
	}

	tt.Advance(500 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 40*time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 400*time.Millisecond)
	if w.omni.open {
		t.Fatal("held second Shift (>350ms) must not trigger file search")
	}

	// 5. Overlapping Left+Right Shift must NOT trigger.
	tt.Advance(500 * time.Millisecond)
	tt.CodeDown(ui.Shift, ui.CodeShiftLeft)
	tt.Advance(20 * time.Millisecond)
	tt.CodeDown(ui.Shift, ui.CodeShiftRight)
	tt.Advance(20 * time.Millisecond)
	tt.CodeUp(ui.Shift, ui.CodeShiftLeft)
	tt.Advance(20 * time.Millisecond)
	tt.CodeUp(0, ui.CodeShiftRight)
	if w.omni.open {
		t.Fatal("overlapping Left+Right Shift must not trigger file search")
	}

	// 6. Pointer click between two Shift taps cancels the first tap.
	tt.Advance(500 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	tt.Advance(80 * time.Millisecond)
	tt.ClickAt(500, 400)
	tt.Advance(80 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	if w.omni.open {
		t.Fatal("Shift tap interrupted by pointer click must not trigger file search")
	}

	// 7. Modal dialog open suppresses Double-Shift.
	tt.Advance(500 * time.Millisecond)
	w.ask = &askRequest{title: "Confirm", confirm: "OK", open: true}
	tt.Frame()
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tapShift(tt, ui.CodeShiftLeft, 30*time.Millisecond)
	if w.omni.open {
		t.Fatal("double-Shift must not open omnibar while modal dialog is open")
	}
	w.ask = nil
	tt.Frame()

	// Verify direct state machine unit invariants (OS repeat cancels + clean double-tap triggers + third tap ignored).
	var ds doubleShiftState
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ds.shiftDown(t0, false, false)
	ds.shiftDown(t0.Add(20*time.Millisecond), true, false) // OS repeat cancels held key
	if ds.shiftUp(t0.Add(50*time.Millisecond), false) {
		t.Fatal("repeated press must not trigger")
	}
	ds.shiftDown(t0.Add(100*time.Millisecond), false, false)
	if ds.shiftUp(t0.Add(140*time.Millisecond), false) {
		t.Fatal("first clean tap after cancelled repeat must not trigger")
	}
	ds.shiftDown(t0.Add(240*time.Millisecond), false, false)
	if !ds.shiftUp(t0.Add(280*time.Millisecond), false) {
		t.Fatal("second clean tap within 400ms should trigger")
	}
	ds.shiftDown(t0.Add(340*time.Millisecond), false, false)
	if ds.shiftUp(t0.Add(370*time.Millisecond), false) {
		t.Fatal("third consecutive tap must not trigger")
	}
}
