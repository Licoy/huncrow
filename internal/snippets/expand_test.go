package snippets

import (
	"bytes"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/completion"
)

func TestExpandVariables(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "project")
	path := filepath.Join(root, "src", "some.test.go")
	now := time.Date(2024, time.February, 29, 13, 5, 7, 0, time.FixedZone("east", 5*3600+30*60))
	vars := Vars{
		FilePath: path, WorkspaceRoot: root, CurrentLine: "the current line", CurrentWord: "word", LineIndex: 7,
		SelectedText: "selected", Clipboard: "copied", LineComment: "//", BlockComment: [2]string{"/*", "*/"}, Now: now,
	}
	want := map[string]string{
		"BLOCK_COMMENT_END": "*/", "BLOCK_COMMENT_START": "/*", "CLIPBOARD": "copied",
		"CURRENT_DATE": "29", "CURRENT_DAY_NAME": "Thursday", "CURRENT_DAY_NAME_SHORT": "Thu",
		"CURRENT_HOUR": "13", "CURRENT_MINUTE": "05", "CURRENT_MONTH": "02", "CURRENT_MONTH_NAME": "February",
		"CURRENT_MONTH_NAME_SHORT": "Feb", "CURRENT_SECOND": "07", "CURRENT_SECONDS_UNIX": strconv.FormatInt(now.Unix(), 10),
		"CURRENT_TIMEZONE_OFFSET": "+05:30", "CURRENT_YEAR": "2024", "CURRENT_YEAR_SHORT": "24", "LINE_COMMENT": "//",
		"RANDOM": "000258", "RANDOM_HEX": "000102", "RELATIVE_FILEPATH": filepath.Join("src", "some.test.go"),
		"SELECTION": "selected", "TM_CURRENT_LINE": "the current line", "TM_CURRENT_WORD": "word",
		"TM_DIRECTORY": filepath.Dir(path), "TM_FILENAME": "some.test.go", "TM_FILENAME_BASE": "some.test", "TM_FILEPATH": path,
		"TM_LINE_INDEX": "7", "TM_LINE_NUMBER": "8", "TM_SELECTED_TEXT": "selected",
		"UUID": "00010203-0405-4607-8809-0a0b0c0d0e0f", "WORKSPACE_FOLDER": root, "WORKSPACE_NAME": "project",
	}
	names := Variables()
	if len(names) != len(want) || !slices.IsSorted(names) || !slices.Equal(names, Variables()) {
		t.Fatalf("Variables() = %v", names)
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			value, ok := want[name]
			if !ok {
				t.Fatalf("unexpected variable %q", name)
			}
			vars.Rand = bytes.NewReader([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15})
			out := Expand("${"+name+"}", vars)
			if text := requireMyGoText(t, out); text != value {
				t.Errorf("Expand(%q) = %q, want %q", name, text, value)
			}
		})
	}
	names[0] = "changed"
	if Variables()[0] == "changed" {
		t.Fatal("Variables exposes shared memory")
	}
}

func TestExpand(t *testing.T) {
	tests := []struct {
		name string
		body string
		vars Vars
		want string
	}{
		{name: "plain", body: "main {\r\n\t$0\r\n}", want: "main {\n\t$0\n\\}"},
		{name: "text and variable escaping", body: `\$WORD \} \\ \q $SELECTION`, vars: Vars{SelectedText: "${1}\\\r\n"}, want: `\$WORD \} \\ \\q \${1\}\\` + "\n"},
		{name: "empty file", body: `${TM_FILENAME:untitled}/${TM_FILENAME_BASE:none}/${TM_DIRECTORY:none}/${TM_FILEPATH:none}/${RELATIVE_FILEPATH:none}`, want: "untitled/none/none/none/none"},
		{name: "relative without workspace and hidden stem", body: `$RELATIVE_FILEPATH $TM_FILENAME_BASE`, vars: Vars{FilePath: filepath.Join("src", ".env")}, want: ".env .env"},
		{name: "nested variable default", body: `${CLIPBOARD:${1:Hi ${2:${TM_CURRENT_WORD:there}}} $3 \}}`, vars: Vars{CurrentWord: "go"}, want: `Hi go  \}`},
		{name: "populated variable", body: `${CLIPBOARD:${1:ignored}}$0`, vars: Vars{Clipboard: "present"}, want: "present$0"},
		{name: "empty random reader", body: `${UUID:empty}`, vars: Vars{Rand: strings.NewReader("")}, want: "empty"},
		{name: "unknown variable numbers", body: `$X ${Y} $X ${Z:ignored} ${2:foo ${3:bar}} $1`, want: `${4:X} ${5:Y} $4 ${6:Z} ${2:foo bar} $1`},
		{name: "default then bare mirrors", body: `$1 ${01:first} ${1:other} ${1|abc,def|} $1 ${0:end}`, want: `$1 ${1:first} $1 $1 $1 ${0:end}`},
		{name: "choice escapes", body: `${1|a\,b\|c\\d$SELECTION},ignored|} $1`, want: `${1:a,b|c\\d\$SELECTION\}} $1`},
		{name: "nested default and choice", body: `${1:foo ${2:bar} $3 ${4|a,b|}}`, want: `${1:foo bar  a}`},
		{name: "nested default at first occurrence", body: `${1:foo ${2:bar}} ${2:outer} ${2:again}`, want: `${1:foo bar} ${2:bar} $2`},
		{name: "nested defaults share first declaration", body: `${2:alpha} ${1:${2:beta} ${2|gamma,delta|}}`, want: `${2:alpha} ${1:alpha alpha}`},
		{name: "nested bare and forward references", body: `${1:$2} ${2:err} ${3:$2}`, want: `${1:err} ${2:err} ${3:err}`},
		{name: "self and mutual cycles", body: `${1:x$1}${2:y$3}${3:z$2}`, want: `${1:x}${2:yz}${3:zy}`},
		{name: "nested cycles", body: `${1:${2:a$2}$1}`, want: `${1:a}`},
		{name: "nested references do not recursively copy aliases", body: `${1:$2$2}${2:a$3$3}${3:x}`, want: `${1:aa}${2:axx}${3:x}`},
		{name: "referenced variables are evaluated once", body: `${1:$2}${2:$RANDOM_HEX}`, vars: Vars{Rand: bytes.NewReader([]byte{1, 2, 3, 4, 5, 6})}, want: `${1:010203}${2:010203}`},
		{name: "number followed by literal digits", body: `${2147483647}1$1${CLIPBOARD}2${X}$X${SELECTION}3`, want: `${2147483647}1${1}2${2:X}${2}3`},
		{name: "tabstop transform", body: `${5/a/$1/}${1:${5:abc}}${5}`, want: `$5${1:abc}${5:abc}`},
		{name: "invalid syntax literal", body: `${1|a,b} ${1|x,,y|} ${2147483648:x} $2147483648 $-2 ${} ${CLIPBOARD:open $3`, want: `\${1|a,b\} \${1|x,,y|\} \${2147483648:x\} \$2147483648 \$-2 \${\} \${CLIPBOARD:open \$3`},
		{name: "invalid utf8", body: "\xff $CLIPBOARD", vars: Vars{Clipboard: "\xfe"}, want: "� �"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := Expand(tt.body, tt.vars)
			requireMyGoText(t, out)
			if out != tt.want {
				t.Errorf("Expand(%q) = %q, want %q", tt.body, out, tt.want)
			}
		})
	}
}

func TestExpandTransforms(t *testing.T) {
	tests := []struct{ body, value, want string }{
		{`${TM_CURRENT_WORD/(.*)\..+$/$1/}`, "some.test.go", "some.test"},
		{`${TM_CURRENT_WORD/([a-z]+)/${1:/upcase}/}`, "foo.bar", "FOO.bar"},
		{`${TM_CURRENT_WORD/(.*)/${1:/downcase}/}`, "MiXeD", "mixed"},
		{`${TM_CURRENT_WORD/(.*)/${1:/capitalize}/}`, "éléMent", "ÉléMent"},
		{`${TM_CURRENT_WORD/(.*)/${1:/camelcase}/}`, "Foo-bar baz", "fooBarBaz"},
		{`${TM_CURRENT_WORD/(.*)/${1:/pascalcase}/}`, "some-file_name", "SomeFileName"},
		{`${TM_CURRENT_WORD/(a)?(b)/${1:+present}-${1:-missing}-${1:?yes:no}-${2:-other}/}`, "b", "-missing-no-b"},
		{`${TM_CURRENT_WORD/(a)?(b)/${1:+present}-${1:-missing}-${1:?yes:no}-${2:other}/}`, "ab", "present-a-yes-b"},
		{`${TM_CURRENT_WORD/(a)/${1:?y\:es:no}/}`, "a", "y:es"},
		{`${TM_CURRENT_WORD/(a)/${1:?yes:no}/}`, "b", "no"},
		{`${TM_CURRENT_WORD/(a)/${1:+yes}/}`, "b", "b"},
		{`${TM_CURRENT_WORD/([a])/[$1]/gi}`, "aAbA", "[a][A]b[A]"},
		{`${TM_CURRENT_WORD/^(.)/<${1}>/gm}`, "a\r\nb", "<a>\n<b>"},
		{`${TM_CURRENT_WORD/([.])/\/${0}\$5/}`, "a.b", "a/.$5b"},
		{`${TM_CURRENT_WORD/\/([a-z]+)/<$1>/}`, "a/b", "a<b>"},
		{`${TM_CURRENT_WORD/([[])/[$1]/}`, "a[b", "a[[]b"},
		{`${TM_CURRENT_WORD/[/changed/}`, "same", "same"},
		{`${TM_CURRENT_WORD/(a)\1/changed/}`, "aa", "aa"},
		{`${TM_CURRENT_WORD/[a]//g}`, "aabac", "bc"},
	}
	for _, tt := range tests {
		t.Run(tt.body+"/"+tt.value, func(t *testing.T) {
			out := Expand(tt.body, Vars{CurrentWord: tt.value})
			if text := requireMyGoText(t, out); text != tt.want {
				t.Errorf("Expand(%q) has text %q (%q), want %q", tt.body, text, out, tt.want)
			}
		})
	}
}

func TestExpandBuiltinSnippets(t *testing.T) {
	for _, lang := range completion.Languages() {
		for _, snippet := range completion.Snippets(lang) {
			t.Run(lang+"/"+snippet.Prefix, func(t *testing.T) {
				text := requireMyGoText(t, Expand(snippet.Body, Vars{}))
				if lang == "go" && snippet.Prefix == "iferr" && !strings.Contains(text, "return err\n") {
					t.Errorf("iferr initial text = %q", text)
				}
			})
		}
	}
}

func TestValidateAndUsesVariables(t *testing.T) {
	for _, body := range []string{`x $ x \}${1:${SELECTION}}`, `${1|one,two|}`, `${TM_FILENAME/(.*)/${1:/upcase}/ig}`, `$2147483647`} {
		if err := Validate(body); err != nil {
			t.Errorf("Validate(%q) = %v, want nil", body, err)
		}
	}
	for _, body := range []string{`${`, `${1:foo`, `${1|a,b}`, `${1|,b|}`, `${1|a,|}`, `${0|a,b|}`, `$-1`, `${1x}`, `$2147483648`, `${2/x/y/g`, `${2/x/${1:?yes}/}`, "\xff"} {
		if err := Validate(body); err == nil {
			t.Errorf("Validate(%q) = nil, want error", body)
		}
	}
	for _, body := range []string{`$SELECTION`, `${TM_SELECTED_TEXT:empty}`, `${1:${TM_SELECTED_TEXT}}`, `${SELECTION/(.*)/$1/}`, `\\$SELECTION`} {
		if !UsesSelection(body) {
			t.Errorf("UsesSelection(%q) = false", body)
		}
	}
	for _, body := range []string{`\$SELECTION`, `\${TM_SELECTED_TEXT}`, `$SELECTION_EXTRA`, `${1|$SELECTION,x|}`, `${CLIPBOARD/(.*)/$SELECTION/}`, `${1:${SELECTION}`, `${-1:$SELECTION}`} {
		if UsesSelection(body) {
			t.Errorf("UsesSelection(%q) = true", body)
		}
	}
}

func TestBodyUsesVariable(t *testing.T) {
	tests := []struct {
		body string
		want bool
	}{
		{`$CLIPBOARD`, true},
		{`${CLIPBOARD}`, true},
		{`${CLIPBOARD:default}`, true},
		{`${1:${2:${CLIPBOARD}}}`, true},
		{`${CLIPBOARD/(.*)/${1:/upcase}/}`, true},
		{`\\$CLIPBOARD`, true},
		{`CLIPBOARD`, false},
		{`\$CLIPBOARD ${CLIPBOARD2}`, false},
		{`\${CLIPBOARD}`, false},
		{`${1|$CLIPBOARD,${CLIPBOARD}|}`, false},
		{`${SELECTION/(.*)/$CLIPBOARD/}`, false},
		{`${1:${CLIPBOARD}`, false},
	}
	for _, tt := range tests {
		if got := BodyUsesVariable(tt.body, "CLIPBOARD"); got != tt.want {
			t.Errorf("BodyUsesVariable(%q, CLIPBOARD) = %t, want %t", tt.body, got, tt.want)
		}
	}
}

func TestReindent(t *testing.T) {
	body := Expand("\tfirst\n\tsecond\n\n\t\t${1:third\n\tfourth\n fifth}\n", Vars{})
	spaces := Reindent(body, "  ", false, 2)
	if want := "\tfirst\n    second\n\n      ${1:third\n    fourth\n   fifth}\n"; spaces != want {
		t.Errorf("Reindent with spaces = %q, want %q", spaces, want)
	}
	tabs := Reindent(body, "\t", true, 6)
	if want := "\tfirst\n\t\tsecond\n\n\t\t\t${1:third\n\t\tfourth\n\t fifth}\n"; tabs != want {
		t.Errorf("Reindent with tabs = %q, want %q", tabs, want)
	}
	requireMyGoText(t, spaces)
	requireMyGoText(t, tabs)
}

func FuzzExpand(f *testing.F) {
	for _, seed := range []string{
		"", "a $0\r\n}", "\xff", "${2147483647}$SELECTION", "$CLIPBOARD",
		`${1:${TM_FILENAME:else} $SELECTION $3}`, `${1|a\|b,c|} ${2:\}} $X ${Y} $X`,
		`${TM_CURRENT_WORD/(a)?b/${1:?yes:no}/gi}`, `${1:cycle $2} ${2:cycle $1}`, `${1:unclosed $0`,
	} {
		f.Add(seed, "12$1\\}\r\n\xff")
	}
	f.Fuzz(func(t *testing.T, body, input string) {
		vars := Vars{
			SelectedText: input, Clipboard: input, CurrentLine: input, CurrentWord: input,
			Now: time.Unix(0, 0), Rand: bytes.NewReader(make([]byte, 22)),
		}
		out := Expand(body, vars)
		if strings.Contains(out, "\r\n") {
			t.Fatalf("Expand(%q) returned CRLF in %q", body, out)
		}
		requireMyGoText(t, out)
	})
}

func TestExpandedCatalogTriggers(t *testing.T) {
	lib, problems := Load(t.Context(), Dirs{})
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	for _, tc := range []struct{ lang, trigger, text string }{
		{"markdown", "link", "[selected](https://example.com)"},
		{"html", "wrap", "<div>selected</div>"},
		{"shellscript", "for", "for arg in \"$@\"; do\n  printf '%s\\n' \"$arg\"\n  \ndone"},
		{"css", "var", "var(--color, currentColor)"},
		{"go", "pf", "fmt.Printf(\"%v\\n\", value)"},
		{"python", "comp", "[item for item in items if condition]"},
		{"javascriptreact", "map", "items.map((item) => item.value)"},
		{"typescriptreact", "log", "console.log(value);"},
		{"rust", "println", "println!(\"{:?}\", value);"},
		{"c", "sizeofarr", "sizeof(array) / sizeof(array[0])"},
		{"cpp", "sort", "std::sort(values.begin(), values.end());"},
	} {
		t.Run(tc.lang+"/"+tc.trigger, func(t *testing.T) {
			items := lib.Items(tc.lang, tc.trigger, true)
			items = append(items, completion.KeywordItems(tc.lang, tc.trigger)...)
			top := completion.Merge(tc.trigger, nil, items, 1)
			if len(top) != 1 || top[0].Source != completion.FromSnippet || top[0].Label != tc.trigger {
				t.Fatalf("unexpected first completion: %+v", top)
			}
			expanded := Expand(top[0].Insert, Vars{SelectedText: "selected"})
			if got := requireMyGoText(t, expanded); got != tc.text || !strings.Contains(expanded, "$0") {
				t.Fatalf("expanded %q into %q, want %q and final tab stop", expanded, got, tc.text)
			}
		})
	}
}
