package app

import (
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/csvtable"
	"github.com/Licoy/huncrow/internal/outline"
	"github.com/Licoy/huncrow/internal/theme"
)

func TestCSVLanguages(t *testing.T) {
	cases := []struct {
		path, text string
		name       string
		delim      byte
	}{
		{"/tmp/data.csv", "a,b\n1,2\n", "CSV", csvtable.Comma},
		{"/tmp/data.CSV", "a;b\n1;2\n", "CSV", csvtable.Semicolon},
		{"/tmp/data.csv", "a|b\n1|2\n", "CSV", csvtable.Pipe},
		{"/tmp/data.tsv", "a,b\n", "TSV", csvtable.Tab},
		{`C:\data\x.tab`, "a;b\n", "TSV", csvtable.Tab},
	}
	for _, tc := range cases {
		l := languageForDoc(tc.path, tc.text)
		d, ok := csvLanguageDelimiter(l)
		if l == nil || l.Name != tc.name || !ok || d != tc.delim {
			t.Errorf("languageForDoc(%q) = %v delim %q, want %s %q", tc.path, l, d, tc.name, tc.delim)
		}
	}
	if l := languageFor("/tmp/data.csv"); l != csvLanguage(csvtable.Comma) {
		t.Errorf("languageFor(.csv) = %v, want comma CSV", l)
	}
	if !csvLanguage(csvtable.Tab).HardTabs {
		t.Error("TSV types tabs")
	}
	if _, ok := csvLanguageDelimiter(languageFor("/tmp/main.go")); ok {
		t.Error("Go is not CSV")
	}
	var names []string
	for _, l := range allLanguages() {
		if _, ok := csvLanguageDelimiter(l); ok {
			names = append(names, l.Name)
		}
	}
	if !reflect.DeepEqual(names, []string{"CSV", "TSV"}) {
		t.Errorf("CSV languages in the menu = %v", names)
	}
}

func TestCSVTokenizerColorsColumns(t *testing.T) {
	tk := csvLanguage(csvtable.Comma).Tokenizer
	n := len(theme.CSVColumnTokens)
	var cells []string
	for i := range n + 1 {
		cells = append(cells, strings.Repeat("x", i+1))
	}
	line := strings.Join(cells, ",")
	tokens, state := tk.Tokenize(line, 0, nil)
	if state != 0 {
		t.Fatalf("state = %d, want 0", state)
	}
	var kinds []editor.TokenKind
	for _, tok := range tokens {
		kinds = append(kinds, tok.Kind)
	}
	var want []editor.TokenKind
	for i := range n + 1 {
		if i > 0 {
			want = append(want, editor.TokenPunctuation)
		}
		want = append(want, theme.CSVColumnTokens[i%n])
	}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("kinds = %v, want %v", kinds, want)
	}
	if tokens[len(tokens)-1].End != len(line) {
		t.Fatalf("tokens end at %d, want %d", tokens[len(tokens)-1].End, len(line))
	}

	// A quoted field going on to the next line keeps its column's color.
	_, state = tk.Tokenize(`a,"open`, 0, nil)
	tokens, state = tk.Tokenize(`still",b`, state, nil)
	if state != 0 || len(tokens) != 3 || tokens[0].Kind != theme.CSVColumnTokens[1] || tokens[2].Kind != theme.CSVColumnTokens[2] {
		t.Fatalf("tokens = %v, state = %d", tokens, state)
	}
}

func TestCSVPreviewModes(t *testing.T) {
	w := New(Options{})
	csvTab := makeEditorTab(1, "/tmp/data.csv", "a,b\n1,2\n")
	tsvTab := makeEditorTab(2, "/tmp/data.tsv", "a\tb\n")
	txtTab := makeEditorTab(3, "/tmp/notes.txt", "a,b\n")
	w.tabs = []*docTab{csvTab, tsvTab, txtTab}
	w.active = csvTab.id

	if !isCSVTab(csvTab) || !isCSVTab(tsvTab) || !isPreviewTab(csvTab) || isCSVTab(txtTab) || isPreviewTab(txtTab) {
		t.Fatal("only .csv and .tsv tabs have the table preview")
	}
	if w.initialMarkdownMode(csvTab.path) != mdModeEdit {
		t.Fatal("a CSV opens in source edit")
	}
	txtTab.st.Buffer.SetLanguage(csvLanguage(csvtable.Semicolon))
	if !isCSVTab(txtTab) {
		t.Fatal("text set to the CSV language previews as a table")
	}
	w.toggleMarkdownSplit(csvTab)
	if csvTab.mdMode != mdModeSplit {
		t.Fatalf("toggle split = %v, want split", csvTab.mdMode)
	}
	w.toggleMarkdownPreview(csvTab)
	if csvTab.mdMode != mdModePreview {
		t.Fatalf("toggle preview = %v, want preview", csvTab.mdMode)
	}

	csvCmds := 0
	for _, cmd := range w.omniCommands() {
		if strings.HasPrefix(cmd.name, "CSV") {
			csvCmds++
		}
	}
	if csvCmds != 3 {
		t.Fatalf("CSV omnibar commands = %d, want 3", csvCmds)
	}

	w.jumpToOutlineSymbol(csvTab, outline.Symbol{})
	if csvTab.mdMode != mdModeEdit {
		t.Fatal("going to a symbol of a CSV in preview shows its source")
	}

	for _, mode := range []markdownMode{mdModeEdit, mdModeSplit, mdModePreview} {
		if got := parseMarkdownModeForPath(csvTab.path, markdownModeName(csvTab.path, mode)); got != mode {
			t.Errorf("mode %v restores as %v", mode, got)
		}
	}
}

func TestCSVPreviewReset(t *testing.T) {
	canceled := false
	s := csvPreview{gen: 4, parsed: true, parsing: true, table: &csvtable.Table{}, cancel: func() { canceled = true }}
	s.reset()
	if !canceled || s.gen != 5 || s.parsed || s.parsing || s.table != nil || s.cancel != nil {
		t.Fatalf("after reset: canceled=%v %+v", canceled, s)
	}
}

func TestCSVLimitText(t *testing.T) {
	if got := csvLimitText(&csvtable.Table{Rows: make([][]string, 3), Columns: 2}); got != "" {
		t.Fatalf("no limit = %q", got)
	}
	rows := csvLimitText(&csvtable.Table{Rows: make([][]string, 3), MoreRows: true})
	cols := csvLimitText(&csvtable.Table{Columns: 2, MoreColumns: true})
	both := csvLimitText(&csvtable.Table{Rows: make([][]string, 3), Columns: 2, MoreRows: true, MoreColumns: true})
	if rows == "" || cols == "" || both != rows+" "+cols {
		t.Fatalf("rows %q cols %q both %q", rows, cols, both)
	}
}
