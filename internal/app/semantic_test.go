package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
)

func semanticOf(src, name string, kind lsp.SemanticKind) lsp.SemanticToken {
	start := strings.Index(src, name)
	return lsp.SemanticToken{Range: lsp.Range{Start: start, End: start + len(name)}, Kind: kind}
}

// lineKind returns the kind buf's language gives name on line.
func lineKind(t *testing.T, buf *editor.Buffer, h editor.Highlighter, line int, name string) editor.TokenKind {
	t.Helper()
	snap := buf.Snapshot()
	h.Highlight(snap.LineCount()-1, time.Second)
	toks, _ := h.Tokens(line, snap.Line(line), nil)
	return tokenKindForSubstring(t, snap.Line(line), toks, name)
}

func TestApplySemanticTokens(t *testing.T) {
	const text, func_, str, constant = editor.TokenText, editor.TokenFunction, editor.TokenString, editor.TokenConstant
	base := []editor.Token{{End: 4, Kind: text}, {End: 8, Kind: str}, {End: 10, Kind: constant}}
	tests := []struct {
		name   string
		tokens []lsp.SemanticToken
		want   []editor.Token
	}{
		{"other lines", []lsp.SemanticToken{{Range: lsp.Range{Start: 90, End: 100}, Kind: lsp.SemanticType}, {Range: lsp.Range{Start: 112, End: 115}, Kind: lsp.SemanticType}}, base},
		{"splits a token", []lsp.SemanticToken{{Range: lsp.Range{Start: 101, End: 103}, Kind: lsp.SemanticFunction}},
			[]editor.Token{{End: 1, Kind: text}, {End: 3, Kind: func_}, {End: 4, Kind: text}, {End: 8, Kind: str}, {End: 10, Kind: constant}, {End: 12, Kind: text}}},
		{"leaves strings and constants", []lsp.SemanticToken{{Range: lsp.Range{Start: 103, End: 110}, Kind: lsp.SemanticVariable}},
			[]editor.Token{{End: 3, Kind: text}, {End: 4, Kind: editor.TokenVariable}, {End: 8, Kind: str}, {End: 10, Kind: constant}, {End: 12, Kind: text}}},
		{"past the last token and the line", []lsp.SemanticToken{{Range: lsp.Range{Start: 111, End: 130}, Kind: lsp.SemanticType}},
			[]editor.Token{{End: 4, Kind: text}, {End: 8, Kind: str}, {End: 10, Kind: constant}, {End: 11, Kind: text}, {End: 12, Kind: editor.TokenType}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := editor.Token{End: 1, Kind: editor.TokenLink}
			got := applySemanticTokens([]editor.Token{before}, base, 12, 100, tc.tokens)
			if len(got) != len(tc.want)+1 || got[0] != before {
				t.Fatalf("tokens = %v, want %v after %v", got, tc.want, before)
			}
			for i, tok := range tc.want {
				if got[i+1] != tok {
					t.Fatalf("tokens = %v, want %v", got[1:], tc.want)
				}
			}
		})
	}
}

func TestSemanticLayerFollowsEdits(t *testing.T) {
	const src = "package p\n\nvar a, b = One, Two\n"
	buf := editor.NewBuffer(src)
	made := 0
	base := &editor.Language{Name: "Test", Highlighter: func(text editor.Snapshot, _ func()) editor.Highlighter {
		made++
		return editor.NewTokenHighlighter(languageFor("main.go").Tokenizer, text)
	}}
	tokens := []lsp.SemanticToken{semanticOf(src, "One", lsp.SemanticFunction), semanticOf(src, "Two", lsp.SemanticProperty)}
	layer := newSemanticLayer(base, tokens, buf.Version(), nil)
	snap := buf.Snapshot()
	h := layer.wrapped.Highlighter(snap, func() {})
	edit := func(start, end int, text string) {
		t.Helper()
		old := buf.Snapshot()
		buf.Edit(editor.Edit{Start: start, End: end, Text: text})
		next := buf.Snapshot()
		h.Edit(old, next, []editor.Change{{
			OldStart: start, OldEnd: end, NewStart: start, NewEnd: start + len(text),
		}})
	}
	edit(0, 0, "// first\n")
	if got := lineKind(t, buf, h, 3, "One"); got != editor.TokenFunction {
		t.Fatalf("One after an insertion = %v, want a function", got)
	}
	one := strings.Index(buf.String(), "One")
	edit(one, one+len("One"), "X")
	if got := lineKind(t, buf, h, 3, "Two"); got != editor.TokenProperty {
		t.Fatalf("Two after a replacement = %v, want a property", got)
	}
	if got := lineKind(t, buf, h, 3, "X"); got == editor.TokenFunction {
		t.Fatal("the text replacing One kept its kind")
	}
	if tokens[0].Start != strings.Index(src, "One") {
		t.Fatal("following edits changed the server's tokens")
	}

	// New tokens for the same text keep what was tokenized; for another text
	// the language starts over.
	next := newSemanticLayer(base, nil, buf.Version(), layer)
	next.wrapped.Highlighter(buf.Snapshot(), func() {})
	if made != 1 {
		t.Fatalf("base highlighters made = %d, want the first one reused", made)
	}
	buf.Edit(editor.Edit{Text: " "})
	next.wrapped.Highlighter(buf.Snapshot(), func() {})
	if made != 2 {
		t.Fatalf("base highlighters made = %d, want another for text it did not follow", made)
	}
}

func semanticWorkbench(t *testing.T, src string) (*Workbench, *docTab) {
	t.Helper()
	buf := editor.NewBuffer(src)
	buf.SetLanguage(languageFor("main.go"))
	tab := &docTab{id: 1, path: "/ws/main.go", kind: kindText, st: &editor.State{Buffer: buf}, lspOpen: true, lspLang: "go"}
	w := &Workbench{tabs: []*docTab{tab}, active: tab.id, set: settings.Defaults(), ctx: t.Context()}
	w.lsp.statuses = []lsp.ServerStatus{{Name: "gopls", Languages: []string{"go"}, State: lsp.Ready}}
	mgr := lsp.NewManager(t.TempDir(), nil, []lsp.ServerSpec{})
	t.Cleanup(func() { _ = mgr.Shutdown(context.Background()) })
	w.lsp.mgr = mgr
	return w, tab
}

func TestSemanticTokensAndUnnecessaryCode(t *testing.T) {
	const src = "package p\n\nfunc f() { used(gone) }\n"
	w, tab := semanticWorkbench(t, src)
	buf := tab.st.Buffer
	base := buf.Language()
	gone := semanticOf(src, "gone", lsp.SemanticProperty)
	w.setBufferUnnecessary(buf, []editor.Range{{Start: gone.Start, End: gone.End}})
	w.semantic = map[*editor.Buffer]*semanticBuffer{buf: {inFlight: true, reqVersion: buf.Version()}}
	w.applySemanticResult(buf, 0, []lsp.SemanticToken{semanticOf(src, "used", lsp.SemanticType), gone}, src, nil)

	h := buf.Language().Highlighter(buf.Snapshot(), func() {})
	if got := lineKind(t, buf, h, 2, "used"); got != editor.TokenType {
		t.Fatalf("used = %v, want a type", got)
	}
	if got, want := lineKind(t, buf, h, 2, "gone"), theme.DimTokenKind(editor.TokenProperty, theme.UnnecessaryTokensFull); got != want {
		t.Fatalf("gone = %v, want a dimmed property %v", got, want)
	}
	if w.bufferBaseLanguage(buf) != base {
		t.Fatal("base language is not the file's")
	}

	w.clearBufferUnnecessary(buf)
	h = buf.Language().Highlighter(buf.Snapshot(), func() {})
	if got := lineKind(t, buf, h, 2, "gone"); got != editor.TokenProperty {
		t.Fatalf("gone once used = %v, want a property", got)
	}
	w.setBufferUnnecessary(buf, []editor.Range{{Start: gone.Start, End: gone.End}})

	other := languageFor("main.js")
	w.setTabLanguage(tab, other)
	if w.bufferBaseLanguage(buf) != other || len(w.semantic) != 0 {
		t.Fatal("another language kept the semantic tokens")
	}
	if w.bufferUnnecessaryMode(buf) == theme.UnnecessaryTokensNone {
		t.Fatal("another language lost the dimmed code")
	}
}

func TestSemanticResultStates(t *testing.T) {
	const src = "package p\n"
	tokens := []lsp.SemanticToken{semanticOf(src, "p\n", lsp.SemanticVariable)}
	setup := func() (*Workbench, *editor.Buffer, *semanticBuffer) {
		w, tab := semanticWorkbench(t, src)
		sb := &semanticBuffer{gen: 2, inFlight: true, reqVersion: tab.st.Buffer.Version()}
		w.semantic = map[*editor.Buffer]*semanticBuffer{tab.st.Buffer: sb}
		return w, tab.st.Buffer, sb
	}

	w, buf, sb := setup()
	base := buf.Language()
	w.applySemanticResult(buf, 1, tokens, src, nil)
	if !sb.inFlight || buf.Language() != base {
		t.Fatal("a stale result was used")
	}
	buf.Edit(editor.Edit{Text: " "})
	w.applySemanticResult(buf, 2, tokens, src, nil)
	if sb.inFlight || sb.settled || buf.Language() != base {
		t.Fatal("a result for the text before an edit was used")
	}

	w, buf, sb = setup()
	w.applySemanticResult(buf, 2, tokens, src, nil)
	wrapped := buf.Language()
	if !sb.settled || sb.layer == nil || wrapped != sb.layer.wrapped {
		t.Fatal("tokens were not used")
	}
	wrapped.Highlighter(buf.Snapshot(), func() {})
	w.applySemanticResult(buf, 2, tokens, src, nil)
	if buf.Language() != wrapped {
		t.Fatal("the same tokens laid the text out again")
	}
	w.applySemanticResult(buf, 2, nil, "", errors.New("failed"))
	if !sb.settled || buf.Language() != wrapped {
		t.Fatal("a failure dropped the tokens shown")
	}

	w, buf, sb = setup()
	for i := range maxSemanticRetries + 1 {
		if sb.settled {
			t.Fatalf("gave up after %d attempts", i)
		}
		w.applySemanticResult(buf, 2, tokens, "other text", nil)
	}
	if !sb.settled || sb.layer != nil {
		t.Fatal("kept asking about text the server does not have")
	}

	w, buf, _ = setup()
	w.applySemanticResult(buf, 2, nil, "", lsp.ErrUnsupported)
	if got := w.semantic[buf]; got == nil || !got.unsupported {
		t.Fatal("a server without semantic tokens would be asked again")
	}
}

func TestSyncSemanticTokens(t *testing.T) {
	w, tab := semanticWorkbench(t, "package p\n")
	buf := tab.st.Buffer
	base := buf.Language()
	updates := make(chan func(), 4)
	w.updateFn = func(fn func()) { updates <- fn }
	settle := func() *semanticBuffer {
		t.Helper()
		w.syncSemanticTokens(tab)
		sb := w.semantic[buf]
		if sb == nil || !sb.inFlight {
			t.Fatal("no request was made")
		}
		gen := sb.gen
		w.syncSemanticTokens(tab)
		if sb.gen != gen {
			t.Fatal("a second request replaced one for the same text")
		}
		select {
		case fn := <-updates: // The manager has no such document.
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("no result")
		}
		w.syncSemanticTokens(tab)
		if sb.inFlight || !sb.settled {
			t.Fatal("asked again though nothing changed")
		}
		return sb
	}
	settle()
	buf.Edit(editor.Edit{Text: " "})
	settle()
	w.refreshSemanticTokens([]string{"python"})
	w.syncSemanticTokens(tab)
	if w.semantic[buf].inFlight {
		t.Fatal("another language's refresh asked again")
	}
	w.refreshSemanticTokens([]string{"go"})
	sb := settle()

	sb.layer = newSemanticLayer(base, nil, buf.Version(), nil)
	w.setBufferSyntaxLanguage(buf, sb.layer.wrapped)
	w.set.EditorSemanticTokens = false
	w.syncSemanticTokens(tab)
	if buf.Language() != base || len(w.semantic) != 0 {
		t.Fatal("turning the setting off kept the tokens")
	}

	w.set.EditorSemanticTokens = true
	sb = settle()
	sb.layer = newSemanticLayer(base, nil, buf.Version(), nil)
	w.setBufferSyntaxLanguage(buf, sb.layer.wrapped)
	w.lspCloseTab(tab)
	if buf.Language() != base || len(w.semantic) != 0 {
		t.Fatal("closing the document kept the tokens")
	}
}
