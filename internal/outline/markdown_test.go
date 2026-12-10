package outline

import (
	"strings"
	"testing"
)

func TestMarkdownHeadingTree(t *testing.T) {
	src := `intro
## Start
> ### Quote
> - #### Nested List
>   ##### Item Continuation
>   ###### Sixth

- #### Another List

~~~md
# Fenced
~~~

    # Indented

  Top level
======
body

  ### Jump
tail

Child title
-----------

# Last`
	want := []struct {
		name               string
		level, line, depth int
	}{
		{"Start", 2, 2, 0},
		{"Quote", 3, 3, 1},
		{"Nested List", 4, 4, 2},
		{"Item Continuation", 5, 5, 3},
		{"Sixth", 6, 6, 4},
		{"Another List", 4, 8, 2},
		{"Top level", 1, 16, 0},
		{"Jump", 3, 20, 1},
		{"Child title", 2, 23, 1},
		{"Last", 1, 26, 0},
	}
	items := Flatten(Markdown(src))
	if len(items) != len(want) {
		t.Fatalf("got %d headings, want %d", len(items), len(want))
	}
	for i, heading := range want {
		item := items[i]
		symbol := item.Symbol
		if symbol.Name != heading.name || symbol.Kind != KindHeading || symbol.Level != heading.level ||
			symbol.Line != heading.line || item.Depth != heading.depth {
			t.Errorf("heading %d = %+v at depth %d, want %+v", i, symbol, item.Depth, heading)
		}
	}
}

func TestMarkdownSourceOffsets(t *testing.T) {
	const first = "  # Hé\xff\xfead  ##  "
	const child = " > - ### 日本"
	const setext = "  Two\xfa\xfb "
	const last = "  # End"
	src := "preface\xff\xfe\r\n" + first + "\r\n" + child + "\r" +
		"body\xff\xfe\n\n" + setext + "\r\n----\r\n" + last
	want := []struct {
		raw, name, endAt string
		line, indent     int
	}{
		{first, "Hé�ad", last, 2, 2},
		{child, "日本", setext, 3, 1},
		{setext, "Two�", last, 6, 0},
		{last, "End", "", 8, 2},
	}
	items := Flatten(Markdown(src))
	if len(items) != len(want) {
		t.Fatalf("got %d headings, want %d", len(items), len(want))
	}
	for i, heading := range want {
		start := strings.Index(src, heading.raw)
		end := len(src)
		if heading.endAt != "" {
			end = strings.Index(src, heading.endAt)
		}
		wantRange := Range{Start: start, End: end}
		wantSelect := Range{Start: start + heading.indent, End: start + len(heading.raw)}
		symbol := items[i].Symbol
		if symbol.Range != wantRange || symbol.Select != wantSelect || symbol.Line != heading.line || symbol.Name != heading.name {
			t.Errorf("heading %d = %+v, want name %q, line %d, range %v, select %v", i, symbol, heading.name, heading.line, wantRange, wantSelect)
		}
	}
}

func TestMarkdownFrontMatter(t *testing.T) {
	tests := []struct {
		name, src string
		lines     []int
	}{
		{"yaml dashes", "---\r\n# Visible\r\n---\r\n# Visible", []int{4}},
		{"yaml dots", "---\n# Visible\n-- -\n...\n# Visible", []int{5}},
		{"yaml setext", "---\ntitle: x\n---", nil},
		{"toml", "+++\n# Visible\n---\n+++\n# Visible", []int{5}},
		{"unclosed yaml", "---\n# Visible\n", []int{2}},
		{"unclosed toml", "+++\n# Visible\n", []int{2}},
		{"trailing blanks", "--- \n# Visible\n---\t\n# Visible", []int{4}},
		{"indented opener", " ---\n# Visible\n---\n# Visible", []int{2, 4}},
		{"later delimiter", "Prelude\n\n---\n# Visible\n---\n# Visible", []int{4, 6}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items := Flatten(Markdown(tt.src))
			if len(items) != len(tt.lines) {
				t.Fatalf("got %d headings, want %d", len(items), len(tt.lines))
			}
			for i, line := range tt.lines {
				anchor := "visible"
				if i == 1 {
					anchor = "visible-1"
				}
				symbol := items[i].Symbol
				start := strings.LastIndex(tt.src, "# Visible")
				if i == 0 && len(tt.lines) == 2 {
					start = strings.Index(tt.src, "# Visible")
				}
				if symbol.Name != "Visible" || symbol.Anchor != anchor || symbol.Line != line || symbol.Range.Start != start {
					t.Errorf("heading %d = %+v, want Visible with anchor %q at line %d, byte %d", i, symbol, anchor, line, start)
				}
			}
		})
	}
}

func TestMarkdownHeadingNamesAndAnchors(t *testing.T) {
	src := "# **Strong** \t*em* ~~old~~ `a  b` [**link**](/dest) ![*alt*   text](pic.png) ###\n" +
		"# Foo\n#\n# [](dest) ![](pic.png)\n# &#x2003;\n### Child\n" +
		"# foo\n# foo-1\n# foo\n# !!!\n# Section\n\nMulti  \nline\ntitle\n=====\n"
	want := []struct {
		name, anchor string
		depth        int
	}{
		{"Strong em old a b link alt text", "strong-em-old-a-b-link-alt-text", 0},
		{"Foo", "foo", 0},
		{"Child", "child", 1},
		{"foo", "foo-1", 0},
		{"foo-1", "foo-1-1", 0},
		{"foo", "foo-2", 0},
		{"!!!", "section", 0},
		{"Section", "section-1", 0},
		{"Multi line title", "multi-line-title", 0},
	}
	items := Flatten(Markdown(src))
	if len(items) != len(want) {
		t.Fatalf("got %d headings, want %d", len(items), len(want))
	}
	for i, heading := range want {
		item := items[i]
		symbol := item.Symbol
		if symbol.Name != heading.name || symbol.Anchor != heading.anchor || item.Depth != heading.depth {
			t.Errorf("heading %d = %+v at depth %d, want %+v", i, symbol, item.Depth, heading)
		}
	}
	if foo, child := items[1].Symbol, items[2].Symbol; foo.Range.End != child.Range.End {
		t.Errorf("Foo range %v should include the entire Child range %v", foo.Range, child.Range)
	}
}

func BenchmarkMarkdown100KLines(b *testing.B) {
	const section = `# Guide [A](guide.md)

The guide describes the steps to work with a document.
The same workflow applies when editing other files.

> ### Notes
> - **First:** read the current settings.
>   Some settings are specific to a workspace.
> - #### Details
>   Review the changes before saving.

~~~sh
# This is a comment.
go test ./...
~~~

Configuration:
- Option A
- Option B

`
	const repetitions = 5_000
	src := strings.Repeat(section, repetitions)
	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	for b.Loop() {
		if roots := Markdown(src); len(roots) != repetitions {
			b.Fatalf("got %d roots, want %d", len(roots), repetitions)
		}
	}
}
