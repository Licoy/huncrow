package markdown

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseFrontMatterBounds(t *testing.T) {
	tests := []struct {
		name, src string
		ok        bool
		format    FrontMatterFormat
		endLine   int
		rest, raw string
	}{
		{"yaml", "---\na: 1\n---\n# Doc", true, FrontMatterYAML, 3, "# Doc", "a: 1"},
		{"yaml dots", "---\na: 1\n...\nbody", true, FrontMatterYAML, 3, "body", "a: 1"},
		{"toml", "+++\na = 1\n+++\nbody", true, FrontMatterTOML, 3, "body", "a = 1"},
		{"toml needs plus", "+++\na = 1\n---\n...\n", false, 0, 0, "", ""},
		{"empty", "---\n---\nbody", true, FrontMatterYAML, 2, "body", ""},
		{"at eof", "---\na: 1\n---", true, FrontMatterYAML, 3, "", "a: 1"},
		{"crlf", "---\r\na: 1\r\nb: 2\r\n---\r\nbody", true, FrontMatterYAML, 4, "body", "a: 1\nb: 2"},
		{"cr", "---\ra: 1\r---\rbody", true, FrontMatterYAML, 3, "body", "a: 1"},
		{"bom", "\uFEFF---\na: 1\n---\nbody", true, FrontMatterYAML, 3, "body", "a: 1"},
		{"trailing blanks", "--- \t\na: 1\n---  \nbody", true, FrontMatterYAML, 3, "body", "a: 1"},
		{"unclosed", "---\na: 1\n", false, 0, 0, "", ""},
		{"opener only", "---", false, 0, 0, "", ""},
		{"indented opener", " ---\na: 1\n---\n", false, 0, 0, "", ""},
		{"not first line", "\n---\na: 1\n---\n", false, 0, 0, "", ""},
		{"longer rule", "----\na: 1\n----\n", false, 0, 0, "", ""},
		{"empty source", "", false, 0, 0, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fm, ok := ParseFrontMatter(tt.src)
			if ok != tt.ok {
				t.Fatalf("ok = %v, want %v", ok, tt.ok)
			}
			if !ok {
				return
			}
			if fm.Format != tt.format || fm.EndLine != tt.endLine || fm.Raw != tt.raw {
				t.Errorf("got format %d, end line %d, raw %q", fm.Format, fm.EndLine, fm.Raw)
			}
			if got := tt.src[fm.End:]; got != tt.rest {
				t.Errorf("rest = %q, want %q", got, tt.rest)
			}
		})
	}
}

func TestFrontMatterBlankKeepsLines(t *testing.T) {
	src := "---\r\ntitle: x\r\ntags:\r\n  - a\r\n---\r\n# Doc\r\n- [ ] task\r\n"
	fm, ok := ParseFrontMatter(src)
	if !ok {
		t.Fatal("no front matter")
	}
	body := fm.Blank(src)
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	if lines[5] != "# Doc" || lines[6] != "- [ ] task" {
		t.Fatalf("lines moved: %q", lines)
	}
	for _, line := range lines[:5] {
		if line != "" {
			t.Fatalf("front matter not blanked: %q", lines)
		}
	}
	doc := Parse(body)
	if len(doc.Blocks) != 2 || doc.Blocks[0].Kind != BlockHeading || doc.Blocks[0].StartLine != 6 {
		t.Fatalf("blocks = %+v", doc.Blocks)
	}
}

func TestFrontMatterYAMLFields(t *testing.T) {
	tests := []struct {
		name, body string
		want       []FrontMatterField
	}{
		{"issue 80", "name: codebase-design\ndescription: Shared vocabulary for designing deep modules.",
			[]FrontMatterField{{Key: "name", Value: "codebase-design"},
				{Key: "description", Value: "Shared vocabulary for designing deep modules."}}},
		{"quotes and comments", "# top\na: \"x: \\\"y\\\"\" # c\nb: 'it''s'\nc: plain # note\nd: url#frag\n'e f': 1\ng:",
			[]FrontMatterField{{Key: "a", Value: `x: "y"`}, {Key: "b", Value: "it's"}, {Key: "c", Value: "plain"},
				{Key: "d", Value: "url#frag"}, {Key: "e f", Value: "1"}, {Key: "g"}}},
		{"list and map", "tags:\n  - go\n  - ui\nauthor:\n  name: A\n  links:\n    - x\nflat:\n- one\n- two",
			[]FrontMatterField{{Key: "tags", Value: "- go\n- ui", Multiline: true},
				{Key: "author", Value: "name: A\nlinks:\n  - x", Multiline: true},
				{Key: "flat", Value: "- one\n- two", Multiline: true}}},
		{"block scalars", "lit: |\n  line 1\n\n  line 2\n\nfold: >-\n  a\n  b\nempty: |",
			[]FrontMatterField{{Key: "lit", Value: "line 1\n\nline 2", Multiline: true},
				{Key: "fold", Value: "a\nb", Multiline: true}, {Key: "empty", Value: "|", Multiline: true}}},
		{"plain continuation", "title: first\n  second", []FrontMatterField{{Key: "title", Value: "first\nsecond", Multiline: true}}},
		{"flow", "tags: [a, b]\nmeta: {x: 1}", []FrontMatterField{{Key: "tags", Value: "[a, b]"}, {Key: "meta", Value: "{x: 1}"}}},
		{"only comments", "# nothing\n\n", []FrontMatterField{}},
		{"empty", "", []FrontMatterField{}},
		{"orphan indent", "  a: 1", nil},
		{"no key", "just text", nil},
		{"no space after colon", "a:b", nil},
		{"directive", "%YAML 1.2", nil},
		{"anchor key", "&x a: 1", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fm, ok := ParseFrontMatter("---\n" + tt.body + "\n---\n")
			if !ok {
				t.Fatal("no front matter")
			}
			if !reflect.DeepEqual(fm.Fields, tt.want) {
				t.Errorf("fields = %#v\nwant %#v", fm.Fields, tt.want)
			}
		})
	}
}

func TestFrontMatterTOMLFields(t *testing.T) {
	tests := []struct {
		name, body string
		want       []FrontMatterField
	}{
		{"scalars", "# c\ntitle = \"Hello\" # note\npath = 'C:\\dir'\ndraft = false\n\"a b\" = 1\nsite.name = x",
			[]FrontMatterField{{Key: "title", Value: "Hello"}, {Key: "path", Value: `C:\dir`}, {Key: "draft", Value: "false"},
				{Key: "a b", Value: "1"}, {Key: "site.name", Value: "x"}}},
		{"arrays", "tags = [\"a\", \"b\"]\nlist = [\n  \"x\", # ]\n  \"]\",\n]\nnext = 1",
			[]FrontMatterField{{Key: "tags", Value: `["a", "b"]`},
				{Key: "list", Value: "list = [\n  \"x\", # ]\n  \"]\",\n]"[len("list = "):], Multiline: true},
				{Key: "next", Value: "1"}}},
		{"multi-line string", "s = \"\"\"\nline 1\nline 2\"\"\"\none = '''x'''",
			[]FrontMatterField{{Key: "s", Value: "line 1\nline 2", Multiline: true}, {Key: "one", Value: "x"}}},
		{"table", "title = 1\n[params]\nx = 2", nil},
		{"unclosed array", "a = [\n1,", nil},
		{"unclosed string", "a = \"\"\"\nx", nil},
		{"no value", "a =", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fm, ok := ParseFrontMatter("+++\n" + tt.body + "\n+++\n")
			if !ok {
				t.Fatal("no front matter")
			}
			if !reflect.DeepEqual(fm.Fields, tt.want) {
				t.Errorf("fields = %#v\nwant %#v", fm.Fields, tt.want)
			}
		})
	}
}
