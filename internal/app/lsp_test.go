package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestComputeLSPEdit(t *testing.T) {
	tests := []struct {
		name    string
		old     string
		new     string
		changed bool
	}{
		{"identical", "hello 世界", "hello 世界", false},
		{"insert middle", "fmt.Pr", "fmt.Println", true},
		{"delete middle", "hello world", "helo world", true},
		{"utf8 multibyte replace", "你好世界😀!", "你好地球😀!", true},
		{"utf8 shared leading byte", "é", "è", true},
		{"empty to text", "", "package main\n", true},
		{"text to empty", "abc", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			edits, changed := computeLSPEdit(tc.old, tc.new)
			if changed != tc.changed {
				t.Fatalf("changed = %v, want %v", changed, tc.changed)
			}
			if !changed {
				if len(edits) != 0 {
					t.Fatalf("expected no edits, got %+v", edits)
				}
				return
			}
			if len(edits) != 1 {
				t.Fatalf("expected 1 edit, got %d", len(edits))
			}
			e := edits[0]
			got := tc.old[:e.Range.Start] + e.Text + tc.old[e.Range.End:]
			if got != tc.new {
				t.Fatalf("applying %+v produced %q, want %q", e, got, tc.new)
			}
		})
	}
}

func TestLSPSpecsOverrides(t *testing.T) {
	specs := lsp.Specs(map[string]settings.LSPServer{
		"go":      {Command: []string{"/custom/gopls", "-remote=auto"}},
		"pyright": {Command: []string{"/custom/pyright-langserver", "--stdio"}},
		"zig":     {Command: []string{"zls"}},
	}, "linux")
	byName := make(map[string]lsp.ServerSpec, len(specs))
	for _, s := range specs {
		byName[s.Name] = s
	}
	if got := byName["gopls"].Command; !slices.Equal(got, []string{"/custom/gopls", "-remote=auto"}) {
		t.Fatalf("gopls command = %v", got)
	}
	if got := byName["pyright"].Command; !slices.Equal(got, []string{"/custom/pyright-langserver", "--stdio"}) {
		t.Fatalf("pyright command = %v", got)
	}
	if got := byName["zig"].Command; !slices.Equal(got, []string{"zls"}) {
		t.Fatalf("zig command = %v", got)
	}
	if got := byName["zig"].Languages; !slices.Equal(got, []string{"zig"}) {
		t.Fatalf("zig languages = %v", got)
	}
}

func TestShortLSPVersion(t *testing.T) {
	goplsJSON := `{"GoVersion":"go1.25.0","Path":"golang.org/x/tools/gopls","Main":{"Path":"golang.org/x/tools/gopls","Version":"v0.21.1"}}`
	if got := shortLSPVersion(goplsJSON); got != "v0.21.1" {
		t.Fatalf("shortLSPVersion(goplsJSON) = %q, want v0.21.1", got)
	}
	if got := shortLSPVersion("1.2.3\nextra line"); got != "1.2.3" {
		t.Fatalf("shortLSPVersion(multiline) = %q, want 1.2.3", got)
	}
	if got := shortLSPVersion(""); got != "" {
		t.Fatalf("shortLSPVersion(empty) = %q", got)
	}
	long := strings.Repeat("a", 40)
	if got := shortLSPVersion(long); !strings.HasSuffix(got, "…") {
		t.Fatalf("expected truncation ellipsis, got %q", got)
	}
}

func TestSelectLSPStatusForLang(t *testing.T) {
	statuses := []lsp.ServerStatus{
		{Name: "gopls", Languages: []string{"go"}, State: lsp.Ready},
		{Name: "ts", Languages: []string{"typescript", "javascript"}, State: lsp.Missing},
	}
	st, ok := selectLSPStatusForLang(statuses, "javascript")
	if !ok || st.Name != "ts" || st.State != lsp.Missing {
		t.Fatalf("got (%+v, %v), want ts Missing", st, ok)
	}
	if _, ok := selectLSPStatusForLang(statuses, "python"); ok {
		t.Fatal("expected no match for python")
	}
	if _, ok := selectLSPStatusForLang(statuses, ""); ok {
		t.Fatal("expected no match for empty language")
	}
}

func TestCompletionLanguageUsesActiveLSPSpecsUntilStopped(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	id, err := gitx.InspectWorkspace(ws.Root())
	if err != nil {
		t.Fatal(err)
	}
	w := &Workbench{ws: ws, set: settings.Defaults(), gitReady: true, trust: workspaceTrust{id: id, ctx: t.Context()}}
	w.set.LSPServers["custom-markdown"] = settings.LSPServer{
		Command:   []string{"markdown-lsp"},
		FileTypes: []string{".md"},
	}
	const path = "README.md"
	check := func(want string) {
		t.Helper()
		if got := completionLanguageForPath(path, w.lspLanguageForPath(path)); got != want {
			t.Fatalf("completion language = %q, want %q", got, want)
		}
	}
	check("custom-markdown")

	w.startLSP()
	t.Cleanup(w.stopLSP)
	delete(w.set.LSPServers, "custom-markdown")
	check("custom-markdown")

	w.stopLSP()
	check("markdown")
}

func TestShouldTriggerCompletion(t *testing.T) {
	cases := []struct {
		text     string
		prefix   string
		explicit bool
		want     bool
	}{
		{"fmt.", "", false, true},
		{"std::", "", false, true},
		{"ptr->", "", false, true},
		{"x :", "", false, false},
		{"a >", "", false, false},
		{"fmt.Pr", "Pr", false, true},
		{"   ", "", true, true},
		{"   ", "", false, false},
	}
	for _, tc := range cases {
		got := shouldTriggerCompletion(tc.text, len(tc.text), tc.prefix, tc.explicit)
		if got != tc.want {
			t.Errorf("shouldTriggerCompletion(%q, %q, %v) = %v, want %v", tc.text, tc.prefix, tc.explicit, got, tc.want)
		}
	}
}

func TestMergeCompletionsAndReplaceMapping(t *testing.T) {
	t.Run("LSP prioritized and snippet parsed", func(t *testing.T) {
		text := "fmt.Pr"
		req := editor.CompletionRequest{Offset: len(text), Prefix: "Pr", Version: 1}
		replace := lsp.Range{Start: 4, End: 6}
		lspRaw := []lsp.CompletionItem{
			{
				Label:         "Println",
				Detail:        "func(a ...any) (n int, err error)",
				Documentation: "Println formats using default formats.",
				Kind:          int(completion.KindFunction),
				InsertText:    "Println(${1:a})",
				Snippet:       true,
				Replace:       &replace,
				SortText:      "00001",
			},
			{
				Label:      "Printf",
				Kind:       int(completion.KindFunction),
				InsertText: "Printf(${1|a,b|})", // unsupported choice syntax -> fallback
				Snippet:    true,
				Replace:    &replace,
				SortText:   "00002",
			},
		}
		builtin := []completion.Item{
			{Label: "Println", Detail: "word in file", Kind: completion.KindText, Insert: "Println", Source: completion.FromWord},
			{Label: "PrefixWord", Detail: "word in file", Kind: completion.KindText, Insert: "PrefixWord", Source: completion.FromWord},
		}

		start, items, meta := mergeCompletions("go", text, req, lspRaw, builtin, 50)
		if start != 4 {
			t.Fatalf("start = %d, want 4", start)
		}
		if len(items) != 3 {
			t.Fatalf("len(items) = %d, want 3: %+v", len(items), items)
		}
		if items[0].Label != "Println" || items[0].Snippet == nil {
			t.Fatalf("items[0] = %+v, want Println with parsed Snippet", items[0])
		}
		if items[1].Label != "Printf" || items[1].Snippet != nil || strings.Contains(items[1].Insert, "$") {
			t.Fatalf("items[1] fallback failed: %+v", items[1])
		}
		if items[2].Label != "PrefixWord" {
			t.Fatalf("items[2] = %+v, want PrefixWord last", items[2])
		}
		if m := meta[completionMetaKeyFor(items[0])]; m.source != completion.FromLSP || m.kind != completion.KindFunction {
			t.Fatalf("meta[Println] = %+v", m)
		}
	})

	t.Run("Replace narrower than wordStart prepends lead", func(t *testing.T) {
		text := "myFunc"
		req := editor.CompletionRequest{Offset: len(text), Prefix: "myFunc"}
		r := lsp.Range{Start: 2, End: 6} // replaces only "Func"
		lspRaw := []lsp.CompletionItem{{Label: "myFunction", InsertText: "Function", Replace: &r}}
		start, items, _ := mergeCompletions("go", text, req, lspRaw, nil, 50)
		if start != 0 {
			t.Fatalf("start = %d, want 0", start)
		}
		if len(items) != 1 || items[0].Insert != "myFunction" {
			t.Fatalf("got %+v, want Insert=myFunction", items)
		}
	})

	t.Run("Replace wider than wordStart strips matching prefix", func(t *testing.T) {
		text := "fmt.Pr"
		req := editor.CompletionRequest{Offset: len(text), Prefix: "Pr"}
		r := lsp.Range{Start: 3, End: 6} // includes "."
		lspRaw := []lsp.CompletionItem{{Label: "Println", InsertText: ".Println", Replace: &r}}
		start, items, _ := mergeCompletions("go", text, req, lspRaw, nil, 50)
		if start != 4 {
			t.Fatalf("start = %d, want 4", start)
		}
		if len(items) != 1 || items[0].Insert != "Println" {
			t.Fatalf("got %+v, want Insert=Println", items)
		}
	})

	t.Run("Replace wider without matching prefix pulls start back", func(t *testing.T) {
		text := `"fmt/Pr`
		req := editor.CompletionRequest{Offset: len(text), Prefix: "Pr"}
		r := lsp.Range{Start: 1, End: len(text)}
		lspRaw := []lsp.CompletionItem{{Label: "PrintPkg", InsertText: "other/PrintPkg", Replace: &r}}
		start, items, _ := mergeCompletions("go", text, req, lspRaw, nil, 50)
		if start != 1 {
			t.Fatalf("start = %d, want 1", start)
		}
		if len(items) != 1 || items[0].Insert != "other/PrintPkg" {
			t.Fatalf("got %+v", items)
		}
	})
}

func TestHighlightCompletionLabel(t *testing.T) {
	p := &theme.Light
	spans := highlightCompletionLabel("Println", "pr", p)
	if len(spans) != 2 {
		t.Fatalf("len(spans) = %d, want 2: %+v", len(spans), spans)
	}
	if spans[0].Text != "Pr" || spans[0].Weight != theme.WeightSemibold || spans[0].Color != p.AccentText {
		t.Fatalf("unexpected highlighted span: %+v", spans[0])
	}
	if spans[1].Text != "intln" || spans[1].Weight != 0 {
		t.Fatalf("unexpected tail span: %+v", spans[1])
	}

	sub := completionMatchPositions("OpenFolder", "of")
	if !slices.Equal(sub, []int{0, 4}) {
		t.Fatalf("subsequence positions = %v, want [0 4]", sub)
	}
}

func TestParseMarkdown(t *testing.T) {
	src := "```go\nfunc Println(a ...any) (n int, err error)\n```\n\n### Summary\n\nPrints `values` with **bold** and [`fmt.Println` on pkg.go.dev](https://pkg.go.dev/fmt#Println).\n\n---\n- item one\n"
	blocks := parseMarkdown(src)
	if len(blocks) != 5 {
		t.Fatalf("len(blocks) = %d, want 5: %+v", len(blocks), blocks)
	}
	if blocks[0].kind != mdCode || blocks[0].lang != "go" || !strings.Contains(blocks[0].text, "func Println") {
		t.Fatalf("block[0] = %+v", blocks[0])
	}
	if blocks[1].kind != mdHeading || blocks[1].text != "Summary" {
		t.Fatalf("block[1] = %+v", blocks[1])
	}
	if blocks[2].kind != mdParagraph {
		t.Fatalf("block[2] = %+v", blocks[2])
	}
	if blocks[3].kind != mdRule {
		t.Fatalf("block[3] = %+v", blocks[3])
	}
	if blocks[4].kind != mdParagraph || blocks[4].text != "• item one" {
		t.Fatalf("block[4] = %+v", blocks[4])
	}

	spans := parseMarkdownInline(blocks[2].text)
	var kinds []mdInlineKind
	for _, s := range spans {
		kinds = append(kinds, s.kind)
	}
	wantKinds := []mdInlineKind{mdSpanText, mdSpanCode, mdSpanText, mdSpanBold, mdSpanText, mdSpanLink, mdSpanText}
	if !slices.Equal(kinds, wantKinds) {
		t.Fatalf("inline kinds = %v, want %v (spans=%+v)", kinds, wantKinds, spans)
	}
	if spans[5].text != "fmt.Println on pkg.go.dev" {
		t.Fatalf("link label = %q, want fmt.Println on pkg.go.dev", spans[5].text)
	}
}

func TestDiagnosticsSummaryInlaysAndGrouping(t *testing.T) {
	src := "package main\n\nfunc main() {\n\tvar x int = \"bad\"\n}\n"
	buf := editor.NewBuffer(src)
	line3Start := strings.Index(src, "var x")
	line3End := strings.Index(src, "\"bad\"") + len("\"bad\"")
	diags := []editor.Diagnostic{
		{Start: line3Start, End: line3Start + 3, Severity: editor.SeverityWarning, Message: "unused var x"},
		{Start: line3Start + 12, End: line3End, Severity: editor.SeverityError, Message: "cannot use \"bad\" as int\nmore details"},
	}

	inlays := buildInlineDiagnostics(buf, diags)
	if len(inlays) != 1 {
		t.Fatalf("len(inlays) = %d, want 1", len(inlays))
	}
	if !inlays[0].Trailing || !strings.Contains(inlays[0].Text, "cannot use \"bad\" as int") || strings.Contains(inlays[0].Text, "more details") {
		t.Fatalf("unexpected inlay: %+v", inlays[0])
	}

	lightBgs := buildDiagLineBackgrounds(buf, diags, &theme.Light)
	darkBgs := buildDiagLineBackgrounds(buf, diags, &theme.Dark)
	if len(lightBgs) != 1 || lightBgs[0].First != 3 || lightBgs[0].Color != theme.Light.ErrSoft {
		t.Fatalf("lightBgs = %+v", lightBgs)
	}
	if len(darkBgs) != 1 || darkBgs[0].Color != theme.Dark.ErrSoft {
		t.Fatalf("darkBgs = %+v", darkBgs)
	}

	byFile := map[string][]problemEntry{
		"/ws/b.go": {{path: "/ws/b.go", severity: editor.SeverityWarning, message: "warn b", line: 1, col1: 2}},
		"/ws/a.go": {
			{path: "/ws/a.go", severity: editor.SeverityError, message: "err a1", line: 0, col1: 1},
			{path: "/ws/a.go", severity: editor.SeverityInfo, message: "info a2", line: 4, col1: 3},
		},
	}
	rel := func(p string) string { return strings.TrimPrefix(p, "/ws/") }
	rows := buildProblemRows(byFile, map[string]bool{"/ws/b.go": true}, rel)
	if len(rows) != 4 {
		t.Fatalf("len(rows) = %d, want 4: %+v", len(rows), rows)
	}
	if !rows[0].isFile || rows[0].rel != "a.go" || rows[0].count != 2 {
		t.Fatalf("rows[0] = %+v", rows[0])
	}
	if rows[1].isFile || rows[1].entry.message != "err a1" {
		t.Fatalf("rows[1] = %+v", rows[1])
	}
	if rows[2].isFile || rows[2].entry.message != "info a2" {
		t.Fatalf("rows[2] = %+v", rows[2])
	}
	if !rows[3].isFile || rows[3].rel != "b.go" || rows[3].count != 1 {
		t.Fatalf("rows[3] = %+v", rows[3])
	}
}

func TestDedupLocationsAndLinePreview(t *testing.T) {
	locs := []lsp.Location{
		{Path: "/a/foo.go", Range: lsp.Range{Start: 10, End: 15}},
		{Path: "/a/foo.go", Range: lsp.Range{Start: 10, End: 15}},
		{Path: "/a/bar.go", Range: lsp.Range{Start: 20, End: 25}},
	}
	got := dedupLocations(locs)
	if len(got) != 2 {
		t.Fatalf("len(dedupLocations) = %d, want 2", len(got))
	}

	line, preview := lineAndPreviewAtOffset("package main\n\n\tfunc Hello() {}\n", 16)
	if line != 3 || preview != "func Hello() {}" {
		t.Fatalf("got (%d, %q), want (3, %q)", line, preview, "func Hello() {}")
	}

	if got := formatDiagSource("compiler", "UndeclaredName"); got != "compiler [UndeclaredName]" {
		t.Fatalf("formatDiagSource = %q", got)
	}
}
