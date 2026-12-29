package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/vim"
)

func TestVimEditorCommandMappings(t *testing.T) {
	tab := makeEditorTab(1, "mappings", "abc\ndef\nghi")
	w, _ := vimTestWorkbench(tab)
	last := ""
	for from, command := range map[string]string{
		"gd": "editor.definition", "gi": "editor.implementation", "gr": "editor.references",
		"gD": actionPeekDefinition, "gI": actionPeekImplementation,
	} {
		if w.cmds[command] == nil {
			t.Fatalf("missing action %s", command)
		}
		w.cmds[command] = func() { last = command }
		w.set.EditorVimMappings = append(w.set.EditorVimMappings, vim.Mapping{Mode: "normal", From: from, Command: command})
	}
	w.set.EditorVimMappings = append(w.set.EditorVimMappings,
		vim.Mapping{Mode: "visual", From: "gd", Command: actionPeekDefinition},
		vim.Mapping{Mode: "visualLine", From: "gd", Command: actionPeekImplementation})
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	for _, m := range w.set.EditorVimMappings {
		if key := map[string]string{"visual": "v", "visualLine": "V"}[m.Mode]; key != "" {
			tt.Type(key)
		}
		last = ""
		tt.Type("g")
		if last != "" || tab.vim.session.Status().PendingKeys != "g" {
			t.Fatalf("premature action %q, pending %+v", last, tab.vim.session.Status())
		}
		tt.Type(m.From[1:])
		if last != m.Command || tab.vim.session.Status().PendingKeys != "" {
			t.Fatalf("%+v ran %q with status %+v", m, last, tab.vim.session.Status())
		}
		tt.Key(0, ui.KeyEscape)
	}
}

func TestVimMappingBoundaries(t *testing.T) {
	tab := makeEditorTab(1, "boundaries", "agd\nbgd\ncgd")
	w, _ := vimTestWorkbench(tab)
	w.set.EditorVimMappings = []vim.Mapping{{Mode: "normal", From: "gd", Command: "editor.definition"}}
	w.cmds["editor.definition"] = func() { t.Fatal("unexpected definition action") }
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	tab.st.Select(8, 8)
	tt.Type("2")
	tt.Type("g")
	tt.Type("g")
	if tab.st.Cursor() != 4 {
		t.Fatalf("native 2gg ended at %d", tab.st.Cursor())
	}
	tt.Type("f")
	tt.Type("g")
	if tab.st.Cursor() != 5 {
		t.Fatalf("native fg ended at %d", tab.st.Cursor())
	}
	tt.Type("3")
	tt.Type("g")
	tt.Type("d")
	if st := tab.vim.session.Status(); st.Message.Code != vim.UnsupportedCount || st.PendingKeys != "" {
		t.Fatalf("counted editor command = %+v", st)
	}
	tt.Type("g")
	tt.Key(0, ui.KeyEscape)
	if st := tab.vim.session.Status(); st.PendingKeys != "" || st.Message.Code != "" {
		t.Fatalf("escape = %+v", st)
	}
	tt.Type("g")
	tab.vim.mappingDeadline = time.Now().Add(-chordTimeout)
	tt.Frame()
	if st := tab.vim.session.Status(); st.Awaiting != vim.AwaitingSecondG {
		t.Fatalf("timed out g = %+v", st)
	}
	tt.Type("g")
	if tab.st.Cursor() != 0 {
		t.Fatalf("gg ended at %d", tab.st.Cursor())
	}
}

func TestVimMappingCancellation(t *testing.T) {
	tab := makeEditorTab(1, "cancel", "abc\ndef")
	w, _ := vimTestWorkbench(tab)
	w.set.EditorVimMappings = []vim.Mapping{{Mode: "normal", From: "gd", Command: "editor.definition"}}
	w.applySettings(w.set)
	tt := vimRoutingTester(w)
	tt.ClickAt(110, 10)
	tab.st.Select(0, 0)
	for _, cancel := range []func(){
		func() { tt.Key(ui.Cmd, ui.KeyC) },
		func() { tt.Key(0, ui.KeyRight) },
		func() { tab.st.Select(4, 4); tt.Frame() },
		func() {
			if err := tt.Click("Other control"); err != nil {
				t.Fatal(err)
			}
			tt.ClickAt(110, 10)
		},
		func() { next := w.set.Clone(); next.EditorVimMappings[0].From = "gi"; w.applySettings(next) },
	} {
		tt.Type("g")
		if tab.vim.session.MappingPrefix() != "g" {
			t.Fatal("did not start prefix")
		}
		cancel()
		if st := tab.vim.session.Status(); st.PendingKeys != "" {
			t.Fatalf("pending after cancel = %+v", st)
		}
	}
}
