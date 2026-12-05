package completion

import (
	"slices"
	"strings"
	"testing"
)

func TestBuiltInLanguages(t *testing.T) {
	want := strings.Fields("go typescript javascript typescriptreact javascriptreact python rust c cpp json yaml markdown html css shell")
	if got := Languages(); !slices.Equal(got, want) {
		t.Fatalf("Languages() = %v, want %v", got, want)
	}
	for _, lang := range want {
		t.Run(lang, func(t *testing.T) {
			words := Keywords(lang)
			if len(words) == 0 {
				t.Fatal("empty keyword list")
			}
			seen := make(map[string]bool, len(words))
			for _, word := range words {
				if seen[word] || word == "" {
					t.Errorf("empty or duplicate keyword %q", word)
				}
				seen[word] = true
			}
		})
	}
	if len(Keywords("unknown")) != 0 || len(Snippets("unknown")) != 0 {
		t.Fatal("unknown language has built-in completions")
	}
}

func TestBuiltInKeywords(t *testing.T) {
	tests := map[string]string{
		"go":         "select fallthrough chan interface append clear len make nil true false comparable",
		"typescript": "asserts constructor defer immediate keyof satisfies namespace using Promise Record",
		"javascript": "as async await enum false from let meta of static target yield Object Promise undefined",
		"python":     "False None True __import__ async case frozendict lambda lazy match sentinel type _",
		"rust":       "_ 'static crate dyn gen macro_rules raw safe union Self usize Option println",
		"c":          "_Alignas _BitInt _Decimal128 _Generic constexpr restrict typeof_unqual NULL printf",
		"cpp":        "and_eq char8_t consteval co_await final import module override requires std vector",
		"json":       "true false null",
		"yaml":       "true FALSE Null .nan",
		"markdown":   "# > []()",
		"html":       "div input template",
		"css":        "@media display flex",
		"shell":      "esac select then while printf",
	}
	for lang, list := range tests {
		t.Run(lang, func(t *testing.T) {
			keywords := Keywords(lang)
			for _, word := range strings.Fields(list) {
				if !slices.Contains(keywords, word) {
					t.Errorf("missing keyword %q", word)
				}
			}
		})
	}
	if slices.Contains(Keywords("javascript"), "satisfies") || slices.Contains(Keywords("cpp"), "_Generic") {
		t.Fatal("keywords leaked across languages")
	}
}

func TestIsKeyword(t *testing.T) {
	for _, tc := range []struct {
		lang, word string
		want       bool
	}{
		{"c", "int", true},
		{"c", "Int", false},
		{"c", "df", false},
		{"cpp", "typename", true},
		{"c", "typename", false},
		{"typescriptreact", "satisfies", true},
		{"unknown", "int", false},
	} {
		if got := IsKeyword(tc.lang, tc.word); got != tc.want {
			t.Errorf("IsKeyword(%q, %q) = %v, want %v", tc.lang, tc.word, got, tc.want)
		}
	}
}

func TestBuiltInSnippets(t *testing.T) {
	core := []string{"go", "typescript", "javascript", "python", "rust", "c", "cpp"}
	for _, lang := range Languages() {
		t.Run(lang, func(t *testing.T) {
			snippets := Snippets(lang)
			if slices.Contains(core, lang) && len(snippets) < 10 {
				t.Errorf("got %d snippets, want at least 10", len(snippets))
			}
			checkBuiltInSnippets(t, snippets)
		})
	}
}

func checkBuiltInSnippets(t *testing.T, snippets []Snippet) {
	t.Helper()
	seen := make(map[string]bool, len(snippets))
	for _, snippet := range snippets {
		prefix := snippet.Prefix
		if prefix == "" || !strings.HasPrefix(snippet.Label, prefix) {
			t.Errorf("snippet %q has invalid trigger %q", snippet.Label, prefix)
		}
		if seen[prefix] {
			t.Errorf("duplicate trigger %q", prefix)
		}
		seen[prefix] = true
		if snippet.Description == "" || snippet.Body == "" {
			t.Errorf("snippet %q is missing description or body", prefix)
		}
		if err := validateSnippet(snippet.Body); err != nil {
			t.Errorf("snippet %q: %v", prefix, err)
		}
	}
}

func TestBuiltInInheritance(t *testing.T) {
	for _, pair := range [][2]string{
		{"typescriptreact", "typescript"},
		{"javascriptreact", "javascript"},
	} {
		child, parent := pair[0], pair[1]
		if !slices.Equal(Snippets(child), Snippets(parent)) || !slices.Equal(Keywords(child), Keywords(parent)) {
			t.Errorf("%s does not inherit %s", child, parent)
		}
	}
	c, cpp := Snippets("c"), Snippets("cpp")
	if len(cpp)-len(c) < 10 {
		t.Errorf("got %d C++-specific snippets, want at least 10", len(cpp)-len(c))
	}
	for _, snippet := range c {
		if !slices.Contains(cpp, snippet) {
			t.Errorf("C++ does not inherit C template %q", snippet.Prefix)
		}
	}
}

func TestBuiltInCopies(t *testing.T) {
	languages := Languages()
	firstLanguage := languages[0]
	languages[0] = "mutated"
	if Languages()[0] != firstLanguage {
		t.Fatal("mutating Languages result changed the catalog")
	}

	keywords := Keywords("typescriptreact")
	firstKeyword := keywords[0]
	keywords[0] = "mutated"
	if Keywords("typescript")[0] != firstKeyword {
		t.Fatal("mutating TSX Keywords result changed the TypeScript catalog")
	}

	snippets := Snippets("cpp")
	firstSnippet := snippets[0]
	snippets[0].Body = "mutated"
	if Snippets("cpp")[0] != firstSnippet {
		t.Fatal("mutating Snippets result changed the catalog")
	}
}

func TestKeywordItems(t *testing.T) {
	want := Item{Label: "make", Kind: KindKeyword, Insert: "make", Source: FromKeyword}
	if got := KeywordItems("go", "Mk"); !slices.Equal(got, []Item{want}) {
		t.Errorf("KeywordItems(go, Mk) = %#v, want %#v", got, want)
	}
	if len(KeywordItems("unknown", "")) != 0 || len(KeywordItems("go", "zzzzzz")) != 0 {
		t.Error("got keyword completions for an unknown language or unmatched input")
	}
	if got, want := len(KeywordItems("go", "")), len(Keywords("go")); got != want {
		t.Errorf("empty prefix returned %d keywords, want %d", got, want)
	}
}

func TestSnippetItems(t *testing.T) {
	snippets := Snippets("go")
	i := slices.IndexFunc(snippets, func(snippet Snippet) bool { return snippet.Prefix == "func" })
	if i < 0 {
		t.Fatal("Go function snippet missing")
	}
	snippet := snippets[i]
	want := Item{
		Label:         snippet.Label,
		Detail:        snippet.Prefix,
		Documentation: snippet.Description,
		Kind:          KindSnippet,
		Insert:        snippet.Body,
		Snippet:       true,
		Source:        FromSnippet,
	}
	for _, prefix := range []string{"fu", "FUNC", "fndcl"} {
		items := SnippetItems("go", prefix)
		if !slices.Contains(items, want) {
			t.Errorf("SnippetItems(go, %q) = %#v, want %#v included", prefix, items, want)
		}
		if merged := Merge(prefix, nil, items, len(items)); !slices.Contains(merged, want) {
			t.Errorf("Merge(%q, ...) discarded the function snippet", prefix)
		}
	}
	if len(SnippetItems("unknown", "")) != 0 || len(SnippetItems("go", "zzzzzz")) != 0 {
		t.Error("got snippets for an unknown language or unmatched input")
	}
	if got, want := len(SnippetItems("go", "")), len(snippets); got != want {
		t.Errorf("empty prefix returned %d snippets, want %d", got, want)
	}
}

func TestShellScriptAliases(t *testing.T) {
	wantKeywords := Keywords("shell")
	if len(wantKeywords) == 0 {
		t.Fatal("shell keyword catalog is empty")
	}
	for _, alias := range []string{"shellscript", "bash", "sh", "zsh"} {
		if got := Keywords(alias); !slices.Equal(got, wantKeywords) {
			t.Errorf("Keywords(%q) = %v, want shell keywords", alias, got)
		}
		items := KeywordItems(alias, "ec")
		if !slices.ContainsFunc(items, func(it Item) bool { return it.Label == "echo" }) {
			t.Errorf("KeywordItems(%q, \"ec\") missing echo: %+v", alias, items)
		}
	}
}
