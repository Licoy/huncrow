package completion

import (
	"slices"
	"testing"
)

func TestMergeSourcePriority(t *testing.T) {
	lsp := []Item{
		{Label: "open", Detail: "server first", SortText: "z"},
		{Label: "open", Detail: "server second", SortText: "a"},
	}
	builtin := []Item{
		{Label: "open", Source: FromKeyword},
		{Label: "while", Source: FromWord},
		{Label: "while", Source: FromKeyword},
		{Label: "return", Source: FromWord},
		{Label: "return", Source: FromKeyword, Detail: "keyword first"},
		{Label: "return", Source: FromKeyword, Detail: "keyword second"},
		{Label: "token", Source: FromWord, Detail: "word first"},
		{Label: "token", Source: FromWord, Detail: "word second"},
	}
	originalLSP, originalBuiltin := slices.Clone(lsp), slices.Clone(builtin)
	want := []Item{lsp[0], builtin[6], builtin[2], builtin[4]}
	want[0].Source = FromLSP
	got := Merge("", lsp, builtin, 10)
	if !slices.Equal(got, want) {
		t.Fatalf("Merge = %#v, want %#v", got, want)
	}
	got[0].Label = "edited"
	got[1].Label = "edited"
	if !slices.Equal(lsp, originalLSP) || !slices.Equal(builtin, originalBuiltin) {
		t.Fatal("Merge modified an input or returned an alias of one")
	}
}

func TestMergeRanking(t *testing.T) {
	lsp := []Item{
		{Label: "goLast", SortText: "z"},
		{Label: "goStableB", SortText: "a"},
		{Label: "goStableA", SortText: "a"},
		{Label: "goDefault"},
		{Label: "GoFold"},
		{Label: "GiantOak"},
		{Label: "dog"},
	}
	builtin := []Item{
		{Label: "goé", Source: FromWord},
		{Label: "go漢", Source: FromSnippet},
		{Label: "goal", Source: FromKeyword},
		{Label: "goa", Source: FromWord},
		{Label: "Go", Source: FromKeyword},
		{Label: "gallop", Source: FromWord},
		{Label: "go", Source: FromKeyword},
		{Label: "goUser", Source: FromUserSnippet},
		{Label: "GoCustom", Source: FromUserSnippet},
	}
	want := []string{
		"goStableB", "goStableA", "goDefault", "goLast", "goUser", "go漢", "go", "goa", "goé", "goal",
		"GoFold", "GoCustom", "Go", "GiantOak", "gallop",
	}
	for _, n := range []int{len(want) + 10, 5, 0, -1} {
		got := itemLabels(Merge("go", lsp, builtin, n))
		expected := want[:min(max(n, 0), len(want))]
		if !slices.Equal(got, expected) {
			t.Fatalf("Merge with n=%d = %v, want %v", n, got, expected)
		}
	}
	if got := Merge("zzz", lsp, builtin, 10); len(got) != 0 {
		t.Fatalf("Merge with no match = %v", got)
	}
}

func TestMergeSnippetDeduplication(t *testing.T) {
	user := Item{Label: "func", Detail: "User function", Insert: "user $0", Source: FromUserSnippet, Snippet: true}
	builtin := Item{Label: "func", Detail: "Built-in function", Insert: "builtin $0", Source: FromSnippet, Snippet: true}
	project := Item{Label: "func", Detail: "Workspace function", Insert: "project $0", Source: FromUserSnippet, Snippet: true}
	otherUser := Item{Label: "func", Detail: "Another function", Insert: "another $0", Source: FromUserSnippet, Snippet: true}
	sameNameProject := project
	sameNameProject.Detail = user.Detail
	sameNameBuiltin := builtin
	sameNameBuiltin.Detail = user.Detail
	server := Item{Label: "func", Detail: user.Detail, Source: FromLSP, Kind: KindKeyword}
	keyword := Item{Label: "func", Source: FromKeyword}
	emptyDetail := Item{Label: "func", Source: FromSnippet, Snippet: true}
	for _, tt := range []struct {
		name  string
		lsp   []Item
		items []Item
		want  []Item
	}{
		{"user and built-in", nil, []Item{builtin, user}, []Item{user, builtin}},
		{"project and user", nil, []Item{project, user}, []Item{project, user}},
		{"different names at the same level", nil, []Item{user, otherUser}, []Item{user, otherUser}},
		{"same-label LSP keyword", []Item{server}, []Item{user}, []Item{server, user}},
		{"same-label local keyword and word", nil, []Item{{Label: "func", Source: FromWord}, keyword, emptyDetail}, []Item{emptyDetail, keyword}},
		{"identical project and user key", nil, []Item{sameNameProject, user}, []Item{sameNameProject}},
		{"identical built-in and user key", nil, []Item{sameNameBuiltin, user}, []Item{user}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := Merge("f", tt.lsp, tt.items, 10); !slices.Equal(got, tt.want) {
				t.Fatalf("Merge = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestMatchQuality(t *testing.T) {
	for _, tt := range []struct {
		label  string
		prefix string
		want   int
	}{
		{"κόσμος", "κό", exactPrefixMatch},
		{"Key", "ke", foldedPrefixMatch},
		{"Key", "KE", foldedPrefixMatch},
		{"Σίσυφος", "σίσ", foldedPrefixMatch},
		{"ſearch", "Se", foldedPrefixMatch},
		{"Maße", "mse", 0},
		{"ConfigureΣerver", "cςe", subsequenceMatch},
		{"GoTool", "gtol", subsequenceMatch},
		{"GoTool", "lg", 0},
		{"go", "goto", 0},
		{"", "go", 0},
		{"", "", exactPrefixMatch},
	} {
		if got := MatchQuality(tt.label, tt.prefix); got != tt.want {
			t.Errorf("MatchQuality(%q, %q) = %d, want %d", tt.label, tt.prefix, got, tt.want)
		}
	}
}

func itemLabels(items []Item) []string {
	labels := make([]string, len(items))
	for i := range items {
		labels[i] = items[i].Label
	}
	return labels
}

func TestMergeDistinctImportEdits(t *testing.T) {
	first := Item{Label: "log", LSPIndex: 0, EditKey: "import log", SortText: "b", Source: FromLSP}
	second := Item{Label: "log", LSPIndex: 1, EditKey: "import other/log", SortText: "a", Source: FromLSP}
	word := Item{Label: "log", Source: FromWord}
	server := []Item{first, second, first}
	if got := Merge("lo", server, []Item{word}, 5); !slices.Equal(got, []Item{second, first}) {
		t.Fatalf("imports = %+v", got)
	}
	local := Item{Label: "log", LSPIndex: 3, Source: FromLSP, SortText: "0"}
	if got := Merge("lo", append(server, local), []Item{word}, 5); !slices.Equal(got, []Item{local, second, first}) {
		t.Fatalf("existing symbol and imports = %+v", got)
	}
}
