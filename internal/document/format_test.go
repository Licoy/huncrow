package document

import (
	"bytes"
	"testing"
)

func TestDocFormat(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want TextFormat
		ok   bool
	}{
		{"empty", "", TextFormat{UTF8, BreaksNone}, true},
		{"lf", "a\nb\n", TextFormat{UTF8, BreaksLF}, true},
		{"crlf-bom", "\xef\xbb\xbfa\r\nb\r\n", TextFormat{UTF8BOM, BreaksCRLF}, true},
		{"mixed", "a\r\nb\nc", TextFormat{UTF8, BreaksMixed}, true},
		{"lossy", "a\xff\n", TextFormat{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := Decode("a.txt", []byte(tt.raw), LoadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			got, ok := doc.Format()
			if got != tt.want || ok != tt.ok {
				t.Errorf("Format = %+v, %v; want %+v, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
	if _, ok := (&Doc{Kind: Binary}).Format(); ok {
		t.Error("binary document has a text format")
	}
	if _, ok := (*Doc)(nil).Format(); ok {
		t.Error("nil document has a text format")
	}
}

func TestEOLBreaks(t *testing.T) {
	for eol, want := range map[EOL]LineBreaks{LF: BreaksLF, CRLF: BreaksCRLF, "": BreaksLF} {
		if got := eol.Breaks(); got != want {
			t.Errorf("%q.Breaks() = %d, want %d", eol, got, want)
		}
	}
}

func TestCompareFormats(t *testing.T) {
	tests := []struct {
		name          string
		old, new      string
		fallback      Encoding
		eol, encoding bool
	}{
		{name: "identical", old: "a\nb\n", new: "a\nb\n"},
		{name: "lf-to-crlf", old: "a\nb\n", new: "a\r\nb\r\n", eol: true},
		{name: "crlf-to-lf", old: "a\r\nb", new: "a\nb", eol: true},
		{name: "mixed-to-mixed", old: "a\r\nb\nc\n", new: "a\nb\r\nc\n", eol: true},
		{name: "add-bom", old: "a\n", new: "\xef\xbb\xbfa\n", encoding: true},
		{name: "bom-and-crlf", old: "a\n", new: "\xef\xbb\xbfa\r\n", eol: true, encoding: true},
		{name: "gbk-to-utf8", old: "\xd6\xd0\xce\xc4\n", new: "中文\n", fallback: GBK, encoding: true},
		{name: "no-line-breaks-bom", old: "a", new: "\xef\xbb\xbfa", encoding: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := LoadOptions{Fallback: tt.fallback}
			old, err := Decode("a.txt", []byte(tt.old), opts)
			if err != nil {
				t.Fatal(err)
			}
			next, err := Decode("a.txt", []byte(tt.new), opts)
			if err != nil {
				t.Fatal(err)
			}
			if old.Text != next.Text {
				t.Fatalf("texts differ: %q, %q", old.Text, next.Text)
			}
			oldFormat, _ := old.Format()
			newFormat, _ := next.Format()
			got := CompareFormats(oldFormat, newFormat, !bytes.Equal([]byte(tt.old), []byte(tt.new)))
			if got.EOL != tt.eol || got.Encoding != tt.encoding || got.Changed() != (tt.eol || tt.encoding) {
				t.Errorf("CompareFormats = %+v, want EOL %v, Encoding %v", got, tt.eol, tt.encoding)
			}
			if got.Old != oldFormat || got.New != newFormat {
				t.Errorf("CompareFormats formats = %+v, %+v", got.Old, got.New)
			}
		})
	}
}

func TestCompareFormatsUnknownBytes(t *testing.T) {
	mixed := TextFormat{UTF8, BreaksMixed}
	if got := CompareFormats(mixed, mixed, false); got.Changed() {
		t.Errorf("same formats with bytes not known to differ changed: %+v", got)
	}
	if got := CompareFormats(TextFormat{"", BreaksLF}, TextFormat{UTF8, BreaksLF}, false); got.Changed() {
		t.Errorf("empty encoding differs from UTF-8: %+v", got)
	}
}
