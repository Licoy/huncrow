package document

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectKind(t *testing.T) {
	tests := []struct {
		path string
		raw  string
		kind Kind
	}{
		{"picture.PNG", "\x89PNG\r\n\x1a\n\x00", Image},
		{"picture.jpg", "\xff\xd8\xff\x00", Image},
		{"picture.jpeg", "\xff\xd8\xff\x00", Image},
		{"picture.gif", "GIF87a\x00", Image},
		{"picture.GIF", "GIF89a\x00", Image},
		{"picture.webp", "RIFF\x00\x00\x00\x00WEBP", Image},
		{"picture.SVG", "<svg/>", Text},
		{"picture.ico", "\x00\x00\x01\x00", Image},
		{"picture.bmp", "BM\x00", Image},
		{"picture.png", "plain text", Text},
		{"picture.jpg", "GIF89a\x00", Binary},
		{"picture.webp", "RIFF\x00\x00\x00\x00WAVE", Binary},
		{"picture.dat", "\x89PNG\r\n\x1a\n\x00", Binary},
		{"empty.txt", "", Text},
		{"ascii-utf16-without-bom.txt", "A\x00", Binary},
		{"utf8.txt", "\xef\xbb\xbfA\x00", Binary},
		{"little-endian.txt", "\xff\xfeA\x00", Text},
		{"big-endian.txt", "\xfe\xff\x00A", Text},
		{"nul-at-probe-end.txt", strings.Repeat("a", 8191) + "\x00", Binary},
		{"nul-after-probe.txt", strings.Repeat("a", 8192) + "\x00", Text},
		{"server.log", "start\n\x00\x00\x00\nend\n", Text},
		{"SERVER.LOG", "\x00\x00\x00resumed\n", Text},
		{filepath.Join("logs", "app.log.1"), "a\x00b", Text},
		{"app.log.2026-12-09", "a\x00b", Text},
		{"app.log.gz", "\x1f\x8b\x08\x00", Binary},
		{"catalog", "a\x00b", Binary},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := detectKind(tt.path, []byte(tt.raw)); got != tt.kind {
				t.Errorf("detectKind(%q) = %v, want %v", tt.path, got, tt.kind)
			}
		})
	}
}

func TestIsLogName(t *testing.T) {
	for name, want := range map[string]bool{
		"app.log":            true,
		"App.LOG":            true,
		"app.log.1":          true,
		"app.log.2026-12-09": true,
		"app.log.1.gz":       false,
		"app.log.gz":         false,
		"app.log.":           false,
		"app.logs":           false,
		"catalog":            false,
		"changelog.md":       false,
		".log":               false,
		"":                   false,
	} {
		if got := IsLogName(name); got != want {
			t.Errorf("IsLogName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestNormalizeEOL(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		text   string
		eol    EOL
		breaks LineBreaks
	}{
		{"no-line-endings", "alpha\rbeta", "alpha\rbeta", LF, BreaksNone},
		{"lf-only", "a\nb\n", "a\nb\n", LF, BreaksLF},
		{"crlf-only", "a\r\nb", "a\nb", CRLF, BreaksCRLF},
		{"lf-majority", "a\nb\r\nc\n", "a\nb\nc\n", LF, BreaksMixed},
		{"crlf-majority", "a\r\nb\r\nc\n", "a\nb\nc\n", CRLF, BreaksMixed},
		{"tie", "a\nb\r\n", "a\nb\n", LF, BreaksMixed},
		{"stray-cr", "a\r\r\nb\rc\r\n", "a\r\nb\rc\n", CRLF, BreaksCRLF},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text, eol, breaks := normalizeEOL(tt.raw)
			if text != tt.text || eol != tt.eol || breaks != tt.breaks {
				t.Errorf("normalizeEOL = (%q, %q, %d), want (%q, %q, %d)", text, eol, breaks, tt.text, tt.eol, tt.breaks)
			}
		})
	}
}

func TestDetectIndent(t *testing.T) {
	tests := []struct {
		name string
		text string
		want Indent
	}{
		{"no-indent", "a\nb\n \t \nc\n", Indent{}},
		{"tabs-majority", "a\n b\n\t c\n \td\ne\n", Indent{Tabs: true}},
		{"tabs-tie", "a\n    b\n\tc\n", Indent{Size: 4}},
		{"two-spaces", "a\n  b\n      c\n    d\ne\n  f\n", Indent{Size: 2}},
		{"four-spaces", "a\n    b\n      c\n    d\ne\n    f\n", Indent{Size: 4}},
		{"eight-spaces", "a\n        b\n                c\n        d\n", Indent{Size: 8}},
		{"ignore-blank-lines", "a\n\t \n  b\n     \n    c", Indent{Size: 2}},
		{"choose-smaller-width-on-tie", "a\n    b\n      c\n", Indent{Size: 2}},
		{"no-width-evidence", "  a\n  b\n", Indent{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := detectIndent(tt.text); got != tt.want {
				t.Errorf("detectIndent = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestConvertIndent(t *testing.T) {
	spaces2, spaces4 := Indent{Size: 2}, Indent{Size: 4}
	tabs2, tabs4 := Indent{Tabs: true, Size: 2}, Indent{Tabs: true, Size: 4}
	tests := []struct {
		name string
		text string
		from Indent
		to   Indent
		want string
	}{
		{"expand-tabs", "\ta\n\t\tb\n", tabs4, spaces4, "    a\n        b\n"},
		{"mixed-prefix-tab-stops", "  \ta\n    \tb\n\t \tc", spaces4, spaces2, "    a\n        b\n        c"},
		{"spaces-to-tabs", "    a\n      b\n   c", spaces4, tabs4, "\ta\n\t  b\n   c"},
		{"spaces-two-to-tabs-two", "  a\n     b", spaces2, tabs2, "\ta\n\t\t b"},
		{"increase-space-width", " a\n  b\n     c", spaces2, spaces4, " a\n    b\n         c"},
		{"decrease-space-width", "   a\n    b\n           c", spaces4, spaces2, "   a\n  b\n       c"},
		{"decrease-width-of-space-prefix-with-tabs-source", "    a\n\tb", tabs4, spaces2, "  a\n    b"},
		{"mixed-prefix-to-tabs", "  \t a\n\t\tb", tabs4, tabs2, "\t\t a\n\t\t\t\tb"},
		{"keep-content-bytes", "\tmsg := \" \t界\xff \" \t\n\u2003\tfoo", tabs4, spaces4, "    msg := \" \t界\xff \" \t\n\u2003\tfoo"},
		{"mixed-endings-and-blank-lines", "\r\n    a\r\n\n    \r\n        \nplain\r\n", spaces4, tabs4, "\r\n\ta\r\n\n\t\r\n\t\t\nplain\r\n"},
		{"unterminated-whitespace-line", "a\n    ", spaces4, tabs4, "a\n\t"},
		{"empty", "", spaces4, tabs4, ""},
		{"invalid-target-zero", "\t a\r\n", tabs4, Indent{}, "\t a\r\n"},
		{"invalid-target-negative", "    a", spaces4, Indent{Tabs: true, Size: -1}, "    a"},
		{"default-source-zero", "\ta\n   b", Indent{Tabs: true}, spaces2, "  a\n   b"},
		{"default-source-negative", "  \ta", Indent{Size: -1}, tabs2, "\t\ta"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ConvertIndent(tt.text, tt.from, tt.to); got != tt.want {
				t.Errorf("ConvertIndent = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSaveTextCleanup(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		eol     EOL
		options SaveOptions
		raw     string
	}{
		{"trim-trailing-space", " a \t\n\tb\t\n\tc ", LF, SaveOptions{TrimTrailingSpace: true}, " a\n\tb\n\tc"},
		{"add-final-newline", "abc", LF, SaveOptions{FinalNewline: true}, "abc\n"},
		{"empty-text", "", CRLF, SaveOptions{FinalNewline: true}, ""},
		{"one-final-crlf", "first \t\n second\r \t\n\n\n", CRLF, SaveOptions{TrimTrailingSpace: true, FinalNewline: true}, "first\r\n second\r\r\n"},
		{"keep-stray-cr", "a\r\nb\rc\n", CRLF, SaveOptions{}, "a\r\nb\rc\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "saved.txt")
			if _, err := Save(path, tt.text, UTF8, tt.eol, Stamp{}, tt.options); err != nil {
				t.Fatal(err)
			}
			assertEncodingFixture(t, path, tt.raw)
		})
	}
}

func TestPrepareText(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		options SaveOptions
		want    string
	}{
		{"normalize-mixed-eol", "a\nb\r\nc\rd\r\n", SaveOptions{}, "a\nb\nc\rd\n"},
		{"trim", " a \t\r\n\tb\t\n\tc ", SaveOptions{TrimTrailingSpace: true}, " a\n\tb\n\tc"},
		{"final-newline", "abc \t", SaveOptions{FinalNewline: true}, "abc \t\n"},
		{"trim-and-final-newline", "first \r\n second\r \t\n\n\n", SaveOptions{TrimTrailingSpace: true, FinalNewline: true}, "first\n second\r\n"},
		{"empty", "", SaveOptions{TrimTrailingSpace: true, FinalNewline: true}, ""},
		{"trim-to-empty", " \t", SaveOptions{TrimTrailingSpace: true, FinalNewline: true}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PrepareText(tt.text, tt.options); got != tt.want {
				t.Errorf("PrepareText = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSaveMatchesPreparedText(t *testing.T) {
	const text = "café \t\r\n\tolé  \r\n\r\n"
	options := SaveOptions{TrimTrailingSpace: true, FinalNewline: true}
	prepared := PrepareText(text, options)
	for _, tt := range []struct {
		eol EOL
		raw string
	}{
		{LF, "caf\xe9\n\tol\xe9\n"},
		{CRLF, "caf\xe9\r\n\tol\xe9\r\n"},
	} {
		t.Run(string(tt.eol), func(t *testing.T) {
			wantText := prepared
			if tt.eol == CRLF {
				wantText = strings.ReplaceAll(wantText, "\n", "\r\n")
			}
			want, err := encodeText(wantText, Latin1)
			if err != nil {
				t.Fatal(err)
			}
			if string(want) != tt.raw {
				t.Fatalf("encoded PrepareText = %x, want %x", want, tt.raw)
			}
			path := filepath.Join(t.TempDir(), "saved.txt")
			if _, err := Save(path, text, Latin1, tt.eol, Stamp{}, options); err != nil {
				t.Fatal(err)
			}
			assertEncodingFixture(t, path, string(want))
			doc, err := Load(path, LoadOptions{Fallback: Latin1})
			if err != nil {
				t.Fatal(err)
			}
			if doc.Text != prepared || doc.EOL != tt.eol || doc.Encoding != Latin1 {
				t.Errorf("Load = (%q, %q, %q), want (%q, %q, %q)", doc.Text, doc.EOL, doc.Encoding, prepared, tt.eol, Latin1)
			}
		})
	}
}
