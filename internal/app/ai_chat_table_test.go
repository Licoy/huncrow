package app

import (
	"testing"

	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/Licoy/huncrow/internal/theme"
)

func TestAITableColumnCap(t *testing.T) {
	p := theme.Light
	th := theme.AIMarkdown(&p, theme.FontBody, "", false)
	limit := float32(int(th.TableMaxColumn * th.FontSize))
	least := float32(int(theme.AITableMinColumn * th.FontSize))
	total := func(natural []float32, limit float32) float32 {
		sum := 2 * theme.Hairline
		for _, width := range natural {
			sum += min(width, limit) + 2*th.TableCellPadding[0]*th.FontSize + theme.Hairline
		}
		return sum
	}
	for _, tc := range []struct {
		name    string
		natural []float32
		avail   float32
		want    float32 // 0 when only the bounds matter
	}{
		{"everything fits", []float32{40, 60}, 600, limit},
		{"no columns", nil, 300, limit},
		{"one long column takes what short ones leave", []float32{40, 900}, 270, 0},
		{"long columns share", []float32{52, 400, 200, 39}, 350, 0},
		{"too narrow stops at the readable minimum", []float32{300, 300, 300, 300, 300}, 270, least},
	} {
		got := aiTableColumnCap(tc.natural, tc.avail, th)
		if tc.want != 0 {
			if got != tc.want {
				t.Errorf("%s: cap = %v, want %v", tc.name, got, tc.want)
			}
			continue
		}
		if got <= least || got >= limit {
			t.Errorf("%s: cap = %v, want between %v and %v", tc.name, got, least, limit)
		}
		if w := total(tc.natural, got); w > tc.avail || w < tc.avail-float32(len(tc.natural)) {
			t.Errorf("%s: table takes %v of %v", tc.name, w, tc.avail)
		}
	}
}

func TestAITableSourceAndDocumentReferences(t *testing.T) {
	find := func(src string) (*parser.Document, int) {
		d := parser.Parse(src)
		for i := range d.Len() {
			if d.Block(i).Kind == parser.Table {
				return d, i
			}
		}
		t.Fatalf("no table in %q", src)
		return nil, 0
	}
	const table = "| a | b |\n|---|---|\n| 1 | [x](https://example.com) |"
	for _, src := range []string{
		"intro\n\n" + table + "\n\nend",
		"- item\n\n  | a | b |\n  |---|---|\n  | 1 | [x](https://example.com) |\n",
		"> | a | b |\n> |---|---|\n> | 1 | [x](https://example.com) |\n",
	} {
		d, i := find(src)
		got := parser.Parse(aiTableSource(d, i)).HTML()
		if want := parser.Parse(table).HTML(); got != want {
			t.Errorf("table of %q = %q, want %q", src, got, want)
		}
		if aiTableNeedsDocument(d, i) {
			t.Errorf("%q should stand on its own", src)
		}
	}
	for _, src := range []string{
		"| a |\n|---|\n| [x][1] |\n\n[1]: https://example.com",
		"| a |\n|---|\n| x[^1] |\n\n[^1]: note",
	} {
		if d, i := find(src); !aiTableNeedsDocument(d, i) {
			t.Errorf("%q refers outside its table", src)
		}
	}
}
