package app

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
)

func TestLanguageForArkTS(t *testing.T) {
	want := languageFor("a.ets")
	if want == nil || want.Name != "ArkTS" {
		t.Fatalf("languageFor(\"a.ets\") = %v, want ArkTS", want)
	}
	for _, path := range []string{
		"a.ets",
		"A.ETS",
		"x.d.ets",
		"Index.D.ETS",
		"src/pages/Index.ets",
		`src\pages\Index.ets`,
	} {
		got := languageFor(path)
		if got != want {
			t.Errorf("languageFor(%q) = %p (%v), want same ArkTS pointer %p", path, got, got, want)
		}
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := languageFor("concurrent.ETS"); got != want {
				t.Errorf("concurrent languageFor = %p, want %p", got, want)
			}
		}()
	}
	wg.Wait()

	if !slices.Equal(want.Extensions, []string{".ets"}) {
		t.Errorf("ArkTS Extensions = %v, want [.ets]", want.Extensions)
	}
	if want.Filenames != nil {
		t.Errorf("ArkTS Filenames = %v, want nil", want.Filenames)
	}
	if want.Interpreters != nil {
		t.Errorf("ArkTS Interpreters = %v, want nil", want.Interpreters)
	}
	if want.LineComment != "//" {
		t.Errorf("ArkTS LineComment = %q, want //", want.LineComment)
	}
	if len(want.AutoClose) == 0 {
		t.Error("expected ArkTS AutoClose brackets to be inherited from TypeScript")
	}

	for _, tc := range []struct {
		path string
		want string
	}{
		{"a.ts", "TypeScript"},
		{"a.go", "Go"},
		{"dir.ets/main.ts", "TypeScript"},
	} {
		got := languageFor(tc.path)
		if got == nil || got.Name != tc.want {
			t.Errorf("languageFor(%q) = %v, want %q", tc.path, got, tc.want)
		}
	}
	for _, path := range []string{"a.unknown", "a.ets.bak", ""} {
		if got := languageFor(path); got != nil {
			t.Errorf("languageFor(%q) = %v, want nil", path, got)
		}
	}

	// Verify TypeScript's own Language was not mutated.
	ts := editor.LanguageFor("x.ts")
	if ts == nil || ts.Name != "TypeScript" {
		t.Fatalf("editor.LanguageFor(\"x.ts\") = %v, want TypeScript", ts)
	}
	if !slices.Contains(ts.Extensions, ".ts") || slices.Contains(ts.Extensions, ".ets") {
		t.Errorf("TypeScript Extensions mutated: %v", ts.Extensions)
	}
	if len(ts.Interpreters) == 0 {
		t.Errorf("TypeScript Interpreters mutated: %v", ts.Interpreters)
	}

	if got := languageForText("a.ets", ""); got != want {
		t.Errorf("languageForText(\"a.ets\", \"\") = %p, want %p", got, want)
	}
	if got := languageForText("a.ets", "#!/usr/bin/env python3\n"); got != want {
		t.Errorf("languageForText(\"a.ets\", shebang) = %p, want %p", got, want)
	}
	if got := languageForText("script", "#!/usr/bin/env deno\n"); got == nil || got.Name != "TypeScript" {
		t.Errorf("languageForText(deno shebang) = %v, want TypeScript", got)
	}
	if got := languageForText("a.unknown", "plain"); got != nil {
		t.Errorf("languageForText(\"a.unknown\", \"plain\") = %v, want nil", got)
	}
}

func TestAllLanguagesIncludesArkTSAndAstro(t *testing.T) {
	base := editor.Languages()
	all := allLanguages()
	if len(all) != len(base)+5 {
		t.Fatalf("len(allLanguages()) = %d, want %d", len(all), len(base)+5)
	}

	for _, want := range []struct{ name, path string }{{"ArkTS", "a.ets"}, {"Astro", "a.astro"}, {"CMake", "CMakeLists.txt"}, {"CSV", "a.csv"}, {"TSV", "a.tsv"}} {
		count := 0
		var ptr *editor.Language
		for _, l := range all {
			if l != nil && l.Name == want.name {
				count++
				ptr = l
			}
		}
		if count != 1 {
			t.Fatalf("%s count in allLanguages() = %d, want 1", want.name, count)
		}
		if ptr != languageFor(want.path) {
			t.Errorf("%s pointer in allLanguages() = %p, want %p", want.name, ptr, languageFor(want.path))
		}
	}

	// Mutating the slice returned by allLanguages() must not corrupt future calls.
	all[0] = nil
	fresh := allLanguages()
	if fresh[0] == nil || len(fresh) != len(base)+5 {
		t.Fatal("mutating allLanguages() result affected subsequent calls")
	}

	sorted := sortedLanguages()
	for _, name := range []string{"ArkTS", "Astro", "CMake", "CSV", "TSV"} {
		if !slices.ContainsFunc(sorted, func(l *editor.Language) bool { return l != nil && l.Name == name }) {
			t.Fatalf("sortedLanguages() missing %s", name)
		}
	}

	w := New(Options{})
	t.Cleanup(w.shutdown)
	etsBuf := editor.NewBuffer("@Entry\n@Component\nstruct Index {}\n")
	etsBuf.SetLanguage(languageFor("Index.ets"))
	etsTab := &docTab{
		id: 1, path: "/tmp/Index.ets", kind: kindText,
		st:       &editor.State{Buffer: etsBuf},
		enc:      document.UTF8,
		eol:      document.LF,
		savedEnc: document.UTF8,
		savedEOL: document.LF,
	}
	entries := w.statusLanguageMenuEntries(etsTab)
	idx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Label == "ArkTS" })
	if idx < 0 {
		t.Fatal("statusLanguageMenuEntries missing ArkTS")
	}
	if !entries[idx].Checked {
		t.Error("expected ArkTS menu entry to be checked for .ets tab")
	}

	plainTab := makeEditorTab(2, "/tmp/notes.txt", "struct Index {}\n")
	plainEntries := w.statusLanguageMenuEntries(plainTab)
	pIdx := slices.IndexFunc(plainEntries, func(e menuEntry) bool { return e.Label == "ArkTS" })
	if pIdx < 0 || plainEntries[pIdx].Do == nil {
		t.Fatal("statusLanguageMenuEntries missing clickable ArkTS entry")
	}
	plainEntries[pIdx].Do()
	if got := plainTab.st.Buffer.Language(); got != languageFor("a.ets") {
		t.Errorf("after choosing ArkTS, buffer language = %v, want ArkTS", got)
	}
}

func tokenSpanKinds(line string, toks []editor.Token) []struct {
	text string
	kind editor.TokenKind
} {
	out := make([]struct {
		text string
		kind editor.TokenKind
	}, 0, len(toks))
	start := 0
	for _, tk := range toks {
		out = append(out, struct {
			text string
			kind editor.TokenKind
		}{text: line[start:tk.End], kind: tk.Kind})
		start = tk.End
	}
	return out
}

func findTokenKind(line string, toks []editor.Token, word string) (editor.TokenKind, bool) {
	for _, sp := range tokenSpanKinds(line, toks) {
		if sp.text == word {
			return sp.kind, true
		}
	}
	return 0, false
}

func TestArkTSTokenizer(t *testing.T) {
	ark := languageFor("Index.ets")
	ts := editor.LanguageFor("x.ts")
	if ark == nil || ark.Tokenizer == nil || ts == nil || ts.Tokenizer == nil {
		t.Fatal("missing ArkTS or TypeScript tokenizer")
	}

	line := "struct Index {"
	arkToks, _ := ark.Tokenizer.Tokenize(line, 0, nil)
	tsToks, _ := ts.Tokenizer.Tokenize(line, 0, nil)
	if got, ok := findTokenKind(line, arkToks, "struct"); !ok || got != editor.TokenKeyword {
		t.Errorf("ArkTS %q: struct kind = (%v, %v), want TokenKeyword", line, got, ok)
	}
	if got, ok := findTokenKind(line, tsToks, "struct"); !ok || got != editor.TokenVariable {
		t.Errorf("TS %q: struct kind = (%v, %v), want TokenVariable (TypeScript must stay unchanged)", line, got, ok)
	}
	if got, ok := findTokenKind(line, arkToks, "Index"); !ok || got != editor.TokenType {
		t.Errorf("ArkTS %q: Index kind = (%v, %v), want TokenType", line, got, ok)
	}

	// @Component matches TypeScript tokenizer's kind.
	decLine := "@Component"
	arkDec, _ := ark.Tokenizer.Tokenize(decLine, 0, nil)
	tsDec, _ := ts.Tokenizer.Tokenize(decLine, 0, nil)
	if !slices.Equal(arkDec, tsDec) {
		t.Errorf("%q tokens = %v, want %v", decLine, arkDec, tsDec)
	}
	if got, ok := findTokenKind(decLine, arkDec, "@Component"); !ok || got != editor.TokenMeta {
		t.Errorf("%q: kind = (%v, %v), want TokenMeta", decLine, got, ok)
	}

	// Identifier containing "struct", strings, comments, property access, calls must match TS.
	for _, unchanged := range []string{
		"let structure = 1",
		"const s = 'struct'",
		`const s = "struct"`,
		"const s = `struct`",
		"// struct Index {",
		"/* struct */",
		"obj.struct",
		"struct()",
	} {
		got, gotState := ark.Tokenizer.Tokenize(unchanged, 0, nil)
		want, wantState := ts.Tokenizer.Tokenize(unchanged, 0, nil)
		if !slices.Equal(got, want) || gotState != wantState {
			t.Errorf("%q: got (%v, %d), want (%v, %d)", unchanged, got, gotState, want, wantState)
		}
	}

	// UTF-8 prefix before struct and indentation.
	utf8Line := `const 消息 = "x"; struct Foo {`
	arkUTF8, _ := ark.Tokenizer.Tokenize(utf8Line, 0, nil)
	if got, ok := findTokenKind(utf8Line, arkUTF8, "struct"); !ok || got != editor.TokenKeyword {
		t.Errorf("%q: struct kind = (%v, %v), want TokenKeyword", utf8Line, got, ok)
	}
	if got, ok := findTokenKind(utf8Line, arkUTF8, "Foo"); !ok || got != editor.TokenType {
		t.Errorf("%q: Foo kind = (%v, %v), want TokenType", utf8Line, got, ok)
	}

	// Multiline comment and template string pass state through unchanged.
	for _, seq := range []struct {
		lines      []string
		expectKind []editor.TokenKind
	}{
		{
			lines:      []string{"/*", "struct", "*/ struct Index {"},
			expectKind: []editor.TokenKind{0, editor.TokenComment, editor.TokenKeyword},
		},
		{
			lines:      []string{"const s = `hello", "struct", "`"},
			expectKind: []editor.TokenKind{0, editor.TokenString, 0},
		},
	} {
		var arkState, tsState uint64
		for i, l := range seq.lines {
			var arkLineToks []editor.Token
			arkLineToks, arkState = ark.Tokenizer.Tokenize(l, arkState, nil)
			_, tsState = ts.Tokenizer.Tokenize(l, tsState, nil)
			if arkState != tsState {
				t.Errorf("line %d (%q): arkState=%d != tsState=%d", i, l, arkState, tsState)
			}
			if strings.Contains(l, "struct") {
				if got, ok := findTokenKind(l, arkLineToks, "struct"); !ok || got != seq.expectKind[i] {
					t.Errorf("line %d (%q): struct kind = (%v, %v), want %v", i, l, got, ok, seq.expectKind[i])
				}
			}
		}
	}

	// Pre-existing tokens in dst must remain untouched while newly appended tokens are checked.
	pre := []editor.Token{{End: 0, Kind: editor.TokenComment}}
	appended, _ := ark.Tokenizer.Tokenize("struct Index {", 0, pre)
	if len(appended) < 2 || appended[0] != (editor.Token{End: 0, Kind: editor.TokenComment}) {
		t.Fatalf("existing prefix token mutated: %v", appended)
	}
	if got, ok := findTokenKind("struct Index {", appended[1:], "struct"); !ok || got != editor.TokenKeyword {
		t.Errorf("appended struct kind = (%v, %v), want TokenKeyword", got, ok)
	}
}

// tokenKindAt returns the kind of the token covering byte offset in tokens.
func tokenKindAt(tokens []editor.Token, offset int) (editor.TokenKind, bool) {
	for _, token := range tokens {
		if offset < token.End {
			return token.Kind, true
		}
	}
	return editor.TokenText, false
}

func TestLanguageForPathRecognizesAstro(t *testing.T) {
	for _, path := range []string{"src/pages/index.astro", `C:\proj\index.ASTRO`, "component.Astro"} {
		if got := languageFor(path); got == nil || got.Name != "Astro" {
			t.Errorf("languageFor(%q) = %v; want Astro", path, got)
		}
	}
	if got := languageFor("src/App.svelte"); got == nil || got.Name != "Svelte" {
		t.Errorf("languageFor(svelte) = %v; want Svelte", got)
	}
	if got := languageFor("main.go"); got == nil || got.Name != "Go" {
		t.Errorf("languageFor(go) = %v; want Go", got)
	}
	if got := languageForText("index.astro", ""); got == nil || got.Name != "Astro" {
		t.Errorf("languageForText(astro) = %v; want Astro", got)
	}
	if got := languageForText("run", "#!/usr/bin/env node\n"); got == nil || got.Name != "JavaScript" {
		t.Errorf("languageForText(shebang) = %v; want JavaScript", got)
	}
}

func TestAstroTokenizerFrontmatterAndMarkup(t *testing.T) {
	tokenize := astroLanguage.Tokenizer.Tokenize
	var tokens []editor.Token
	var state uint64

	tokens, state = tokenize("---", state, nil)
	if len(tokens) != 1 || tokens[0].End != 3 || tokens[0].Kind != editor.TokenMeta {
		t.Fatalf("opening fence tokens = %+v; want one meta token", tokens)
	}
	if state&astroFrontmatterState == 0 {
		t.Fatalf("opening fence state %#x; want frontmatter state", state)
	}

	line := `import Layout from "../layouts/Layout.astro";`
	tokens, state = tokenize(line, state, nil)
	if kind, ok := tokenKindAt(tokens, 0); !ok || kind != editor.TokenKeyword {
		t.Errorf("frontmatter import kind = %v; want keyword", kind)
	}
	if quote := strings.Index(line, `"`); quote >= 0 {
		if kind, ok := tokenKindAt(tokens, quote); !ok || kind != editor.TokenString {
			t.Errorf("frontmatter string kind = %v; want string", kind)
		}
	}
	line = "const n = 42;"
	tokens, state = tokenize(line, state, nil)
	if kind, ok := tokenKindAt(tokens, 10); !ok || kind != editor.TokenNumber {
		t.Errorf("frontmatter number kind = %v; want number", kind)
	}

	tokens, state = tokenize("---", state, nil)
	if len(tokens) != 1 || tokens[0].End != 3 || tokens[0].Kind != editor.TokenMeta {
		t.Fatalf("closing fence tokens = %+v; want one meta token", tokens)
	}
	if state&astroFrontmatterState != 0 || state&astroStartedState == 0 {
		t.Fatalf("closing fence state %#x; want markup state", state)
	}

	line = `<h1 class="title">{title}</h1>`
	tokens, state = tokenize(line, state, nil)
	if kind, ok := tokenKindAt(tokens, 1); !ok || kind != editor.TokenTag {
		t.Errorf("markup tag kind = %v; want tag", kind)
	}
	if kind, ok := tokenKindAt(tokens, strings.Index(line, "class")); !ok || kind != editor.TokenAttribute {
		t.Errorf("markup attribute kind = %v; want attribute", kind)
	}
	brace := strings.Index(line, "{")
	if kind, ok := tokenKindAt(tokens, brace); !ok || kind != editor.TokenPunctuation {
		t.Errorf("expression brace kind = %v; want punctuation", kind)
	}
	if kind, ok := tokenKindAt(tokens, brace+1); !ok || kind != editor.TokenVariable {
		t.Errorf("expression identifier kind = %v; want variable", kind)
	}
}

func TestAstroTokenizerKeepsFrontmatterState(t *testing.T) {
	tokenize := astroLanguage.Tokenizer.Tokenize
	_, state := tokenize("---", 0, nil)

	tokens, state := tokenize("/* note", state, nil)
	if kind, ok := tokenKindAt(tokens, 0); !ok || kind != editor.TokenComment {
		t.Fatalf("block comment kind = %v; want comment", kind)
	}
	tokens, _ = tokenize("still comment */", state, nil)
	if kind, ok := tokenKindAt(tokens, 0); !ok || kind != editor.TokenComment {
		t.Errorf("continued block comment kind = %v; want comment", kind)
	}
}

func TestAstroTokenizerKeepsExpressionState(t *testing.T) {
	tokenize := astroLanguage.Tokenizer.Tokenize
	_, state := tokenize("<p>{count", 0, nil)
	tokens, _ := tokenize("+ 1}</p>", state, nil)
	if kind, ok := tokenKindAt(tokens, 0); !ok || kind != editor.TokenOperator {
		t.Errorf("continued expression kind = %v; want operator", kind)
	}
}

func TestAstroTokenizerFenceOnlyOpensFrontmatter(t *testing.T) {
	tokenize := astroLanguage.Tokenizer.Tokenize

	_, state := tokenize("<div>hello</div>", 0, nil)
	tokens, state := tokenize("---", state, nil)
	if kind, ok := tokenKindAt(tokens, 0); !ok || kind != editor.TokenText {
		t.Errorf("dashes after markup kind = %v; want text", kind)
	}
	if state&astroFrontmatterState != 0 {
		t.Errorf("dashes after markup entered frontmatter: state %#x", state)
	}
}
