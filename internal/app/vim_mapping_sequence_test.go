package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/vim"
)

func TestVimNonRecursiveMappings(t *testing.T) {
	tab := makeEditorTab(1, "remap", "abc\ndef\nghi\njkl")
	w, _ := vimTestWorkbench(tab)
	w.set.EditorVimMappings = []vim.Mapping{
		{Mode: "normal", From: "j", To: "k"},
		{Mode: "normal", From: "k", To: "j"},
		{Mode: "normal", From: "H", To: "gg"},
		{Mode: "normal", From: "Q", To: "iok<Esc>"},
		{Mode: "normal", From: "z", To: "dd"},
		{Mode: "visual", From: "H", To: "0"},
	}
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	tab.st.Select(0, 0)
	tt.Type("3")
	tt.Type("k")
	if tab.st.Cursor() != 12 {
		t.Fatalf("3k did not produce 3j: %d", tab.st.Cursor())
	}
	tt.Type("j")
	if tab.st.Cursor() != 8 {
		t.Fatalf("j did not produce k: %d", tab.st.Cursor())
	}
	tt.Type("2")
	tt.Type("H")
	if tab.st.Cursor() != 4 {
		t.Fatalf("2H did not produce 2gg: %d", tab.st.Cursor())
	}
	tt.Type("z")
	if text := tab.st.Buffer.String(); text != "abc\nghi\njkl" {
		t.Fatalf("dd = %q", text)
	}
	tt.Type("Q")
	if text := tab.st.Buffer.String(); text != "abc\nokghi\njkl" || tab.vim.session.Status().Mode != vim.Normal {
		t.Fatalf("insert sequence = %q, %+v", text, tab.vim.session.Status())
	}
	tt.Type("v")
	tt.Type("H")
	if st := tab.vim.session.Status(); st.Mode != vim.Visual || st.Cursor.Head != 4 {
		t.Fatalf("visual H = %+v", st)
	}
}

func vimInsertMappingTester(tab *docTab) (*Workbench, *ui.Tester, *uiQueue) {
	w, q := vimTestWorkbench(tab)
	w.set.EditorVimMappings = []vim.Mapping{
		{Mode: "insert", From: "jk", To: "<Esc>"},
		{Mode: "insert", From: "!", To: "jk"},
	}
	w.applySettings(w.set)
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	tab.st.Select(0, 0)
	tt.Type("i")
	return w, tt, q
}

func TestVimInsertMapping(t *testing.T) {
	tab := makeEditorTab(1, "insert", "abc")
	_, tt, _ := vimInsertMappingTester(tab)
	tt.TypeKey(0, ui.KeyJ, "j")
	tt.TypeKey(0, ui.KeyK, "k")
	if st := tab.vim.session.Status(); st.Mode != vim.Normal || st.PendingKeys != "" || tab.dirty() || tab.st.Buffer.CanUndo() {
		t.Fatalf("jk changed history or failed to exit Insert: %+v, %q", st, tab.st.Buffer.String())
	}
	tt.Type("i")
	tt.Type("!")
	tt.Type("j")
	tt.Type("X")
	tt.Type("jk") // Multi-character input belongs to the editor.
	tt.Type("j")
	tt.Compose("ni", 2)
	tt.Type("你")
	tt.Type("j")
	tt.Type("j")
	tt.Type("k")
	if text := tab.st.Buffer.String(); text != "jkjXjkj你jabc" || tab.vim.session.Status().Mode != vim.Normal {
		t.Fatalf("native input or overlapping prefix failed: %q, %+v", text, tab.vim.session.Status())
	}
}

func TestVimInsertMappingInterruptions(t *testing.T) {
	for _, scenario := range []string{"timeout", "escape", "focus", "tab", "selection", "reload", "disable"} {
		t.Run(scenario, func(t *testing.T) {
			tab := makeEditorTab(1, "insert", "abc")
			w, tt, _ := vimInsertMappingTester(tab)
			tt.Type("j")
			if tab.vim.session.MappingPrefix() != "j" {
				t.Fatal("missing Insert prefix")
			}
			switch scenario {
			case "timeout":
				tab.vim.mappingDeadline = time.Now().Add(-vimInsertMappingTimeout)
				tt.Frame()
			case "escape":
				tt.Key(0, ui.KeyEscape)
			case "focus":
				if err := tt.Click("Other control"); err != nil {
					t.Fatal(err)
				}
			case "tab":
				other := w.newUntitledTab()
				tt.Frame()
				if other.st.Buffer.String() != "" {
					t.Fatal("Insert prefix moved to another tab")
				}
			case "selection":
				tab.st.Select(1, 3)
				tt.Frame()
			case "reload":
				next := w.set.Clone()
				next.EditorVimMappings = nil
				w.applySettings(next)
			case "disable":
				next := w.set.Clone()
				next.EditorVimMode = false
				w.applySettings(next)
			}
			checkVimInsertPrefix(t, tab)
		})
	}
}

func TestVimInsertMappingNativeCommands(t *testing.T) {
	for _, scenario := range []string{"menu", "close", "undo", "copy"} {
		t.Run(scenario, func(t *testing.T) {
			tab := makeEditorTab(1, "insert", "abc")
			w, tt, _ := vimInsertMappingTester(tab)
			tt.Type("j")
			switch scenario {
			case "copy":
				tt.Key(ui.Cmd, ui.KeyA)
				tt.Key(ui.Cmd, ui.KeyC)
				if tt.Clipboard() != "jabc" {
					t.Fatalf("clipboard = %q", tt.Clipboard())
				}
			case "menu":
				w.menuClick(func() {
					if tab.st.Buffer.String() != "jabc" {
						t.Fatal("menu action received stale buffer")
					}
				})(nil, nil)
			case "close":
				w.closeActive()
				if w.confirm == nil || !w.hasTab(tab) {
					t.Fatal("close discarded pending input")
				}
			case "undo":
				tt.Command("undo")
				if tab.st.Buffer.String() != "abc" {
					t.Fatal("undo did not undo pending text")
				}
				tt.Command("redo")
			}
			checkVimInsertPrefix(t, tab)
		})
	}
}

func checkVimInsertPrefix(t *testing.T, tab *docTab) {
	t.Helper()
	if text := tab.st.Buffer.String(); text != "jabc" || tab.vim != nil && tab.vim.session.MappingPrefix() != "" {
		t.Fatalf("uncommitted prefix or bad text: %q", text)
	}
}

func TestVimInsertMappingSave(t *testing.T) {
	tab := vimFile(t, "original\n")
	w, tt, q := vimInsertMappingTester(tab)
	tt.Type("j")
	w.saveActive()
	pumpUpdatesUntil(t, q.ch, func() bool { return !tab.saving })
	checkFormatSavedFile(t, tab.path, "joriginal\n")
}

func TestVimMappingStopsOnFailure(t *testing.T) {
	tab := makeEditorTab(1, "errors", "abc")
	w, _ := vimTestWorkbench(tab)
	w.set.EditorVimMappings = []vim.Mapping{
		{Mode: "normal", From: "Y", To: "xl"},
		{Mode: "normal", From: "Q", To: "iHELLO<Esc>"},
		{Mode: "normal", From: "S", Command: "file.save"},
	}
	w.cmds["file.save"] = func() { t.Fatal("non-editor action dispatched") }
	tab.st.ReadOnly = true
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	tab.st.Select(0, 0)
	for _, key := range []string{"Y", "Q", "S"} {
		tt.Type(key)
		want := vim.ReadOnly
		if key == "S" {
			want = vim.UnknownCommand
		}
		if st := tab.vim.session.Status(); st.Message.Code != want || st.Mode != vim.Normal || tab.st.Cursor() != 0 || tab.st.Buffer.String() != "abc" {
			t.Fatalf("mapping %q ignored failure: %+v, %q", key, st, tab.st.Buffer.String())
		}
	}
}
