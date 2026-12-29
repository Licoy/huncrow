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

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestSameFileDefinition(t *testing.T) {
	keyword := func(word string) bool { return completion.IsKeyword("c", word) }
	for _, tc := range []struct {
		name, source, symbol string
	}{
		{"definition before use", "int @df() {\n}\nint main() { d^f(); }", "df"},
		{"definition after use", "int main() { ^df(); }\nint @df() {\n}", "df"},
		{"prototype before definition", "int df(); // declaration\nint main() { df^(); }\nint @df()\n{\n}", "df"},
		{"variable after use", "int main() { return len^gth; }\nint @length = 0;", "length"},
		{"typedef variable", "consume(va^lue);\nValue @value = 0;", "value"},
		{"pointer parameter", "consume(va^lue);\nvoid test(char const * @value) {}", "value"},
		{"tagged pointer", "consume(va^lue);\nstruct Value * @value = NULL;", "value"},
		{"array parameter", "int main(int argc, char * @argv[]) {\n    f(ar^gv);\n}", "argv"},
		{"ordinary calls", "return df()\nelse df()\n*p * df()\nint x = ns::df()\nobj.df()\nint @df() {\n}\n^df();", "df"},
		{"qualified definition", "return Foo::^df()\nx = ns::df()\nFoo::df()\nint Foo::@df() {\n}", "df"},
		{"nested qualified definition", "ns::Foo::^df();\nint ns::Foo :: @df() {\n}", "df"},
		{"whole word fallback", "_df df_helper df2 好df\n@df;\n^df;", "df"},
		{"keyword", "int a;\n^int b;", "int"},
		{"at definition", "int d^f() {\n}\nint main() { df(); }", "df"},
		{"at first fallback", "d^f;\ndf;", "df"},
		{"inside comment", "int df() {\n}\n/* ^df */", "df"},
		{"inside literal", `int df() {} puts("escaped \" ^df");`, "df"},
		{"comment and literal matches", "// int df() {}\r\n/*\nint df(){}\n*/\nputs(\"escaped \\\" df\");\n'df';\n@df;\n^df;", "df"},
		{"trailing comment", "int @df() { // ;\n}\n^df();", "df"},
		{"unicode offsets", "// 注释\nint @变量_2;   \n return 变^量_2;", "变量_2"},
		{"no symbol", "int df() {}\n  ^ ", "df"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := strings.NewReplacer("@", "", "^", "").Replace(tc.source)
			cursor := strings.IndexByte(strings.ReplaceAll(tc.source, "@", ""), '^')
			want := strings.IndexByte(strings.ReplaceAll(tc.source, "^", ""), '@')
			start, end, ok := lookupDefinition.sameFileDefinition(source, cursor, keyword)
			if ok != (want >= 0) || ok && (start != want || end != want+len(tc.symbol)) {
				t.Fatalf("sameFileDefinition(%q, %d) = (%d, %d, %t), want start %d and symbol %q", source, cursor, start, end, ok, want, tc.symbol)
			}
		})
	}
}

func TestGoToDefinitionWithoutLanguageServer(t *testing.T) {
	for _, access := range []documentAccess{standaloneDocument, workspaceDocument} {
		name := "standalone"
		if access == workspaceDocument {
			name = "missing clangd"
		}
		t.Run(name, func(t *testing.T) {
			const text = "int df() {\n}\nint main() { df(); }"
			root := t.TempDir()
			w := New(Options{})
			tab := makeEditorTab(1, filepath.Join(root, "main.c"), text)
			tab.access = access
			w.tabs, w.active = []*docTab{tab}, tab.id
			if access == workspaceDocument {
				openWithMissingDefinitionServer(t, w, tab, root)
			}
			updates := make(chan func(), 1)
			w.updateFn = func(f func()) { updates <- f }
			offset := strings.LastIndex(text, "df")
			tab.st.Select(offset, offset)
			from := w.place()
			w.goToDefinition(tab, tab.st.Cursor())
			select {
			case update := <-updates:
				update()
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for same-file definition")
			}
			selection := tab.st.Selection()
			if selection.Anchor != 4 || selection.Head != 6 {
				t.Fatalf("selection = %d..%d, want 4..6", selection.Anchor, selection.Head)
			}
			if back, ok := w.nav.Back(w.place()); !ok || back != from {
				t.Fatalf("navigation record = (%+v, %v), want %+v", back, ok, from)
			}
		})
	}
}

func openWithMissingDefinitionServer(t *testing.T, w *Workbench, tab *docTab, root string) {
	t.Helper()
	specs := []lsp.ServerSpec{{
		Name: "clangd", Command: []string{filepath.Join(root, "missing-clangd")},
		Languages: []string{"c"}, FileTypes: map[string]string{".c": "c"},
	}}
	mgr := lsp.NewManager(root, nil, specs)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := mgr.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	missing := make(chan struct{}, 1)
	mgr.OnStatus(func(statuses []lsp.ServerStatus) {
		if statuses[0].State == lsp.Missing {
			missing <- struct{}{}
		}
	})
	w.lsp.mgr, w.lsp.specs, w.lsp.settingsLoaded = mgr, specs, true
	w.lspOpenTab(tab)
	if !tab.lspOpen {
		t.Fatal("document was not registered with the language server manager")
	}
	select {
	case <-missing:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for missing server")
	}
}

func TestJumpToLocationOutsideWorkspaceOpensLibraryFile(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	source := filepath.Join(ws.Root(), "main.go")
	library := filepath.Join(t.TempDir(), "mod@v1.0.0", "lib.go")
	for path, text := range map[string]string{source: "package main\n", library: "package lib\n\nfunc F() {}\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.ws, w.wsCtx = ws, t.Context()
	updates := make(chan func(), 64)
	w.updateFn = func(f func()) { updates <- f }

	src := w.openFile(source, false)
	pumpUpdatesUntil(t, updates, func() bool { return src.kind == kindText })
	from := w.place()
	start := strings.Index("package lib\n\nfunc F() {}\n", "F")
	w.jumpToLocation(lsp.Location{Path: library, Range: lsp.Range{Start: start, End: start + 1}})
	lib := w.activeTab()
	if lib == nil || lib.path != library || lib.access != libraryDocument || lib.scope != nil {
		t.Fatalf("active tab = %+v, want library document %s", lib, library)
	}
	pumpUpdatesUntil(t, updates, func() bool { return lib.kind == kindText })
	if !lib.st.ReadOnly || lib.info != infoLibrary {
		t.Fatalf("library tab read-only = %v, info = %v, want read-only infoLibrary", lib.st.ReadOnly, lib.info)
	}
	if sel := lib.st.Selection(); sel.Anchor != start || sel.Head != start+1 {
		t.Fatalf("selection = %d..%d, want %d..%d", sel.Anchor, sel.Head, start, start+1)
	}

	specs := []lsp.ServerSpec{{
		Name: "gopls", Command: []string{filepath.Join(ws.Root(), "missing-gopls")},
		Languages: []string{"go"}, FileTypes: map[string]string{".go": "go"},
	}}
	mgr := lsp.NewManager(ws.Root(), nil, specs)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = mgr.Shutdown(ctx)
	})
	w.lsp.mgr, w.lsp.specs, w.lsp.settingsLoaded = mgr, specs, true
	w.lspOpenTab(lib)
	if !lib.lspOpen || lib.lspLang != "go" {
		t.Fatalf("library tab lspOpen = %v, lang = %q, want open to go", lib.lspOpen, lib.lspLang)
	}

	var saved session.Tab
	for _, tab := range w.sessionState().Tabs {
		if tab.Path == library {
			saved = tab
		}
	}
	if !saved.External || !saved.Library {
		t.Fatalf("saved library tab = %+v, want External and Library", saved)
	}

	w.goBack()
	if got := w.place(); got != from {
		t.Fatalf("back = %+v, want %+v", got, from)
	}
	w.jumpToLocation(lsp.Location{Path: library})
	if n := len(w.tabs); n != 2 || w.activeTab() != lib {
		t.Fatalf("jumping to an open library file left %d tabs, active %p, want 2 with %p", n, w.activeTab(), lib)
	}
}

func TestLookupFeedbackShowsInEditor(t *testing.T) {
	const diagnostic = "unused package"
	for _, diagnosed := range []bool{false, true} {
		w := New(Options{SkipOnboarding: true})
		t.Cleanup(w.shutdown)
		w.updateFn = func(func()) {}
		tab := makeEditorTab(1, filepath.Join(t.TempDir(), "main.go"), "package main\n")
		w.attachEditorLSP(tab)
		if diagnosed {
			tab.st.SetDiagnostics(tab.st.Buffer.Version(), []editor.Diagnostic{{Start: 0, End: 7, Message: diagnostic}})
		}
		w.tabs, w.active = []*docTab{tab}, tab.id
		tt := ui.NewTester(w.View, 900, 600)

		w.findUsages(tab, tab.st.Cursor())
		tt.Frame()
		tt.Frame()
		if !tt.HasText(locales.LspNoUsages()) || tt.HasText(diagnostic) {
			t.Fatalf("diagnosed=%t: want only feedback %q shown, texts = %q", diagnosed, locales.LspNoUsages(), tt.Texts())
		}
		// The feedback starts on the real clock, a little after the Tester's.
		tt.Advance(definitionResultTTL + time.Second)
		if tt.HasText(locales.LspNoUsages()) || tt.HasText(diagnostic) {
			t.Fatalf("diagnosed=%t: a card outlived the feedback, texts = %q", diagnosed, tt.Texts())
		}

		// A hover asked for afterwards shows as usual.
		w.requestHover(tab, editor.HoverRequest{Version: tab.st.Buffer.Version()})
		tab.st.ShowHover(0, 7, "", nil)
		tt.Frame()
		tt.Frame()
		if tt.HasText(diagnostic) != diagnosed {
			t.Fatalf("diagnosed=%t: diagnostic shown on hover = %t", diagnosed, !diagnosed)
		}
	}
}
