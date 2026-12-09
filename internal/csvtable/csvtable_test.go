package csvtable

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func parse(t *testing.T, text string, delim byte, lim Limits) *Table {
	t.Helper()
	tb, err := Parse(context.Background(), text, delim, lim)
	if err != nil {
		t.Fatalf("Parse(%q) error: %v", text, err)
	}
	return tb
}

func TestParseQuotes(t *testing.T) {
	cases := []struct {
		name, text string
		want       [][]string
	}{
		{"plain", "a,b,c\n1,2,3\n", [][]string{{"a", "b", "c"}, {"1", "2", "3"}}},
		{"quoted delimiter", `name,note` + "\n" + `x,"a, b"`, [][]string{{"name", "note"}, {"x", "a, b"}}},
		{"escaped quote", `"say ""hi""",2`, [][]string{{`say "hi"`, "2"}}},
		{"only escaped quotes", `""""`, [][]string{{`"`}}},
		{"empty quoted", `"",x`, [][]string{{"", "x"}}},
		{"multiline field", "id,text\n1,\"line one\nline two\"\n2,z\n", [][]string{{"id", "text"}, {"1", "line one\nline two"}, {"2", "z"}}},
		{"crlf multiline field", "1,\"a\r\nb\"\r\n2,c\r\n", [][]string{{"1", "a\nb"}, {"2", "c"}}},
		{"text after closing quote", `"ab"cd,e`, [][]string{{"abcd", "e"}}},
		{"quote inside unquoted field", `5" disk,x`, [][]string{{`5" disk`, "x"}}},
		{"unterminated quote", "a,\"open\nrest", [][]string{{"a", "open\nrest"}}},
		{"trailing delimiter", "a,b,\n", [][]string{{"a", "b", ""}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parse(t, tc.text, Comma, Limits{}).Rows; !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("rows = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseIrregularRows(t *testing.T) {
	tb := parse(t, "a,b\n1\n1,2,3,4\n\n\n5,6\n", Comma, Limits{})
	want := [][]string{{"a", "b"}, {"1"}, {"1", "2", "3", "4"}, {"5", "6"}}
	if !reflect.DeepEqual(tb.Rows, want) {
		t.Fatalf("rows = %q, want %q", tb.Rows, want)
	}
	if tb.Columns != 4 {
		t.Fatalf("Columns = %d, want 4", tb.Columns)
	}
	if !reflect.DeepEqual(tb.Widest, []string{"a", "b", "3", "4"}) {
		t.Fatalf("Widest = %q", tb.Widest)
	}
}

func TestParseBOMAndLineEnds(t *testing.T) {
	tb := parse(t, "\ufeffh1;h2\r\nx;y\rz;w", Semicolon, Limits{})
	want := [][]string{{"h1", "h2"}, {"x", "y"}, {"z", "w"}}
	if !reflect.DeepEqual(tb.Rows, want) {
		t.Fatalf("rows = %q, want %q", tb.Rows, want)
	}
}

func TestParseTabs(t *testing.T) {
	tb := parse(t, "a\tb, c\n\"x\ty\"\t2\n", Tab, Limits{})
	want := [][]string{{"a", "b, c"}, {"x\ty", "2"}}
	if !reflect.DeepEqual(tb.Rows, want) {
		t.Fatalf("rows = %q, want %q", tb.Rows, want)
	}
}

func TestParseLimits(t *testing.T) {
	tb := parse(t, "a,b,c\n1,2,3\n4,5,6\n", Comma, Limits{Rows: 2, Columns: 2})
	want := [][]string{{"a", "b"}, {"1", "2"}}
	if !reflect.DeepEqual(tb.Rows, want) {
		t.Fatalf("rows = %q, want %q", tb.Rows, want)
	}
	if !tb.MoreRows || !tb.MoreColumns || tb.Columns != 2 {
		t.Fatalf("MoreRows=%v MoreColumns=%v Columns=%d", tb.MoreRows, tb.MoreColumns, tb.Columns)
	}
	// Blank lines after the last row read are not more rows.
	tb = parse(t, "a\nb\n\n\n", Comma, Limits{Rows: 2})
	if tb.MoreRows {
		t.Fatal("MoreRows with only blank lines left")
	}
}

func TestParseCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Parse(ctx, strings.Repeat("a,b\n", 10), Comma, Limits{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestParseEmpty(t *testing.T) {
	for _, text := range []string{"", "\ufeff", "\n\r\n"} {
		tb := parse(t, text, Comma, Limits{})
		if len(tb.Rows) != 0 || tb.Columns != 0 {
			t.Fatalf("Parse(%q) = %+v, want no rows", text, tb)
		}
	}
}

func TestDetect(t *testing.T) {
	cases := []struct {
		name, text string
		want       byte
	}{
		{"comma", "a,b,c\n1,2,3\n", Comma},
		{"semicolon with decimal commas", "a;b;c\n1,5;2,25;3\n4;5,5;6\n", Semicolon},
		{"pipe", "a|b\n1|2\n3|4\n", Pipe},
		{"tab", "a\tb\tc\n1\t2\t3\n", Tab},
		{"quoted semicolons", "a,b\n\"x;y;z\",1\n\"p;q\",2\n", Comma},
		{"no delimiter", "just text\nmore text\n", Comma},
		{"empty", "", Comma},
		{"bom", "\ufeffa;b\n1;2\n", Semicolon},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Detect(tc.text); got != tc.want {
				t.Fatalf("Detect = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDelimiter(t *testing.T) {
	cases := []struct {
		name, text string
		want       byte
	}{
		{"data.csv", "a;b\n1;2\n", Semicolon},
		{"data.CSV", "a,b\n", Comma},
		{"data.tsv", "a,b\n", Tab},
		{`C:\dir\data.TAB`, "a;b\n", Tab},
	}
	for _, tc := range cases {
		if got := Delimiter(tc.name, tc.text); got != tc.want {
			t.Fatalf("Delimiter(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
	if !IsTablePath("x.csv") || !IsTablePath("x.Tsv") || !IsTablePath("x.tab") || IsTablePath("x.txt") || IsTablePath("csv") {
		t.Fatal("IsTablePath")
	}
}

// scanLines scans lines one after another as an editor does.
func scanLines(lines []string, delim byte) ([][]Span, []State) {
	var spans [][]Span
	var states []State
	var st State
	for _, line := range lines {
		var s []Span
		s, st = ScanLine(line, delim, st, nil)
		spans = append(spans, s)
		states = append(states, st)
	}
	return spans, states
}

func TestScanLine(t *testing.T) {
	spans, states := scanLines([]string{`a,"b,c",,d`}, Comma)
	want := []Span{{1, 0}, {2, -1}, {7, 1}, {8, -1}, {9, -1}, {10, 3}}
	if !reflect.DeepEqual(spans[0], want) || states[0] != 0 {
		t.Fatalf("spans = %v state = %v, want %v", spans[0], states[0], want)
	}
	// Escaped quotes stay in the field.
	spans, _ = scanLines([]string{`"x"",y",z`}, Comma)
	if want := []Span{{7, 0}, {8, -1}, {9, 1}}; !reflect.DeepEqual(spans[0], want) {
		t.Fatalf("spans = %v, want %v", spans[0], want)
	}
	// A quote inside an unquoted field opens nothing.
	_, states = scanLines([]string{`5" disk,x`}, Comma)
	if states[0] != 0 {
		t.Fatalf("state = %v, want 0", states[0])
	}
}

func TestScanLineMultiline(t *testing.T) {
	spans, states := scanLines([]string{`1,"first`, `still, second`, `end",3`, `4,5`}, Comma)
	if !states[0].Quoted() || states[0].Column() != 1 {
		t.Fatalf("state after line 0 = quoted %v column %d", states[0].Quoted(), states[0].Column())
	}
	if want := []Span{{13, 1}}; !reflect.DeepEqual(spans[1], want) || states[1] != states[0] {
		t.Fatalf("line 1 spans = %v state = %v", spans[1], states[1])
	}
	if want := []Span{{4, 1}, {5, -1}, {6, 2}}; !reflect.DeepEqual(spans[2], want) || states[2] != 0 {
		t.Fatalf("line 2 spans = %v state = %v", spans[2], states[2])
	}
	if want := []Span{{1, 0}, {2, -1}, {3, 1}}; !reflect.DeepEqual(spans[3], want) {
		t.Fatalf("line 3 spans = %v", spans[3])
	}
}

func TestCell(t *testing.T) {
	cases := []struct {
		in    string
		limit int
		want  string
	}{
		{"plain", 0, "plain"},
		{"a\nb\r\nc\td", 0, "a↵b↵c d"},
		{"abcdef", 4, "abc…"},
		{"abcd", 4, "abcd"},
		{"中文字段", 5, "中文…"},
		{"中文", 4, "中文"},
	}
	for _, tc := range cases {
		if got := Cell(tc.in, tc.limit); got != tc.want {
			t.Fatalf("Cell(%q, %d) = %q, want %q", tc.in, tc.limit, got, tc.want)
		}
	}
	if w := Width("中a\n", 0); w != 4 {
		t.Fatalf("Width = %d, want 4", w)
	}
	if w := Width(strings.Repeat("x", 50), 10); w != 10 {
		t.Fatalf("Width with limit = %d, want 10", w)
	}
}
