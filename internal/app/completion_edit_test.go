package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
)

const completionSource = "package p\n\nfunc f() { _ = byt.NewReader(nil) }\n"

func importCompletion(path string) lsp.CompletionItem {
	return lsp.CompletionItem{
		Label: "bytes", InsertText: "bytes", Kind: int(completion.KindModule),
		AdditionalTextEdits: []lsp.TextEdit{{Start: 11, End: 11, NewText: "import \"" + path + "\"\n\n"}},
	}
}

func completionEditTester(t *testing.T, items ...lsp.CompletionItem) (*ui.Tester, *docTab) {
	t.Helper()
	tab := makeEditorTab(1, "source.go", completionSource)
	st := tab.st
	w := setupSplitWorkbench(tab)
	w.attachEditorLSP(tab)
	st.OnInput = func(ev ui.InputEvent) bool { return w.editorInputFor(tab, ev) }
	tab.focusEditor = true
	tt := ui.NewTester(func(c *ui.Context) {
		w.codeEditorView(c, theme.Of(c), tab, "source")
	}, 900, 400)
	cursor := strings.Index(completionSource, ".NewReader")
	req := editor.CompletionRequest{Offset: cursor, Prefix: "byt", Version: st.Buffer.Version()}
	st.Select(cursor, cursor)
	start, candidates, meta := mergeCompletions("go", completionSource, req, items, nil, completionLimit)
	tab.comp.anchor, tab.comp.wordStart, tab.comp.meta = start, start, meta
	tab.comp.buffer = st.Buffer
	st.ShowCompletions(start, candidates)
	tt.Frame()
	if len(tab.comp.rendered) == 0 || st.Buffer.String() != completionSource || st.Buffer.CanUndo() {
		t.Fatalf("opening menu rendered=%v, text=%q", tab.comp.rendered, st.Buffer.String())
	}
	return tt, tab
}

func TestCompletionAcceptsAutoImport(t *testing.T) {
	for _, tc := range []string{"tab", "enter", "click", "typed", "down"} {
		t.Run(tc, func(t *testing.T) {
			raw := []lsp.CompletionItem{importCompletion("bytes")}
			if tc == "click" {
				raw = append([]lsp.CompletionItem{{Label: "byte", InsertText: "byte"}}, raw...)
			}
			if tc == "down" {
				raw = append([]lsp.CompletionItem{importCompletion("other/bytes")}, raw...)
			}
			tt, tab := completionEditTester(t, raw...)
			st := tab.st
			before := completionSource
			switch tc {
			case "tab":
				tt.Key(0, ui.KeyTab)
			case "enter":
				tt.Key(0, ui.KeyEnter)
			case "click":
				if err := tt.Click("bytes"); err != nil {
					t.Fatal(err)
				}
			case "typed":
				tt.Type("e")
				before = strings.Replace(completionSource, "byt.", "byte.", 1)
				tt.Key(0, ui.KeyTab)
			case "down":
				tt.Key(0, ui.KeyDown)
				tt.Key(0, ui.KeyTab)
			}
			want := "package p\n\nimport \"bytes\"\n\nfunc f() { _ = bytes.NewReader(nil) }\n"
			if got := st.Buffer.String(); got != want || st.Cursor() != strings.Index(want, ".NewReader") {
				t.Fatalf("got %q caret %d, want %q", got, st.Cursor(), want)
			}
			if !st.Run(editor.Undo) || st.Buffer.String() != before {
				t.Fatalf("one undo = %q, want %q", st.Buffer.String(), before)
			}
			if !st.Run(editor.Redo) || st.Buffer.String() != want {
				t.Fatalf("one redo = %q, want %q", st.Buffer.String(), want)
			}
		})
	}
}

func TestCompletionImportSnippetAndReplacement(t *testing.T) {
	raw := importCompletion("bytes")
	raw.InsertText = "bytes.NewReader(${1:data})$0"
	raw.Snippet = true
	start := strings.Index(completionSource, "byt")
	raw.Replace = &lsp.Range{Start: start, End: start + len("byt.NewReader(nil)")}
	end := len(completionSource)
	raw.AdditionalTextEdits = append(raw.AdditionalTextEdits, lsp.TextEdit{Start: end, End: end, NewText: "// $0\r\n"})
	tt, tab := completionEditTester(t, raw)
	tt.Key(0, ui.KeyEnter)
	st := tab.st
	want := "package p\n\nimport \"bytes\"\n\nfunc f() { _ = bytes.NewReader(data) }\n// $0\n"
	if got := st.Buffer.String(); got != want || st.SelectedText() != "data" {
		t.Fatalf("snippet %q selection %q", got, st.SelectedText())
	}
	tt.Key(0, ui.KeyTab)
	if st.Cursor() != strings.Index(want, " }") || !st.Selection().Empty() {
		t.Fatalf("final stop = %+v", st.Selection())
	}
	if !st.Run(editor.Undo) || st.Buffer.String() != completionSource {
		t.Fatalf("undo = %q", st.Buffer.String())
	}
}

func TestCompletionImportStaleAndDismissed(t *testing.T) {
	t.Run("external change", func(t *testing.T) {
		tt, tab := completionEditTester(t, importCompletion("bytes"))
		tab.st.Buffer.Edit(editor.Edit{Start: 8, End: 9, Text: "q"})
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		if got := tab.st.Buffer.String(); got != strings.Replace(completionSource, "package p", "package q", 1) {
			t.Fatalf("stale edits applied: %q", got)
		}
	})
	t.Run("cancel request", func(t *testing.T) {
		tt, tab := completionEditTester(t, importCompletion("bytes"))
		tab.comp.gen++
		tt.Key(0, ui.KeyTab)
		if got := tab.st.Buffer.String(); got != completionSource {
			t.Fatalf("obsolete request applied: %q", got)
		}
	})
	for _, key := range []ui.Key{ui.KeyTab, ui.KeyEnter} {
		t.Run("escape then native key", func(t *testing.T) {
			tt, tab := completionEditTester(t, importCompletion("bytes"))
			tt.Key(0, ui.KeyEscape)
			tt.Key(0, key)
			if got := tab.st.Buffer.String(); got == completionSource || strings.Contains(got, "bytes") {
				t.Fatalf("native key %v after dismissal: %q", key, got)
			}
		})
	}
}

func TestCompletionImportMultipleCarets(t *testing.T) {
	tt, tab := completionEditTester(t, importCompletion("bytes"))
	st := tab.st
	offset := strings.Index(completionSource, "nil")
	st.SetSelections(editor.Selection{Anchor: offset, Head: offset + 3}, st.Selection())
	tt.Key(0, ui.KeyTab)
	want := "package p\n\nimport \"bytes\"\n\nfunc f() { _ = bytes.NewReader(bytes) }\n"
	if got := st.Buffer.String(); got != want || st.Cursor() != strings.Index(want, ".NewReader") {
		t.Fatalf("multiple carets = %q, %+v", got, st.Selections())
	}
	if !st.Run(editor.Undo) || st.Buffer.String() != completionSource {
		t.Fatalf("undo = %q", st.Buffer.String())
	}
}

func TestCompletionImportBatchedNavigation(t *testing.T) {
	plain := lsp.CompletionItem{Label: "byte", InsertText: "byte"}
	auto := importCompletion("bytes")
	for _, tc := range []struct {
		name string
		keys []ui.Key
		want string
	}{
		{"down tab", []ui.Key{ui.KeyDown, ui.KeyTab}, "package p\n\nimport \"bytes\"\n\nfunc f() { _ = bytes.NewReader(nil) }\n"},
		{"up enter", []ui.Key{ui.KeyUp, ui.KeyEnter}, "package p\n\nimport \"bytes\"\n\nfunc f() { _ = bytes.NewReader(nil) }\n"},
		{"back to plain", []ui.Key{ui.KeyUp, ui.KeyEnter}, strings.Replace(completionSource, "byt.", "byte.", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tt, tab := completionEditTester(t, plain, auto)
			if tc.name == "back to plain" {
				tt.Key(0, ui.KeyDown)
			}
			// Dispatch the next command immediately, without building a frame.
			for _, key := range tc.keys {
				ev := ui.InputEvent{Kind: ui.InputKeyDown, Key: key}
				if !tab.st.OnInput(ev) {
					tab.st.Run(completionCommand(tab.st, ev))
				}
			}
			if got := tab.st.Buffer.String(); got != tc.want {
				t.Fatalf("batch = %q, want %q", got, tc.want)
			}
		})
	}
}
