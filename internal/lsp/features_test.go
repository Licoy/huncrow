package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLSPCompletionDecodesTextEditsAndDocumentation(t *testing.T) {
	const text = "a中😀x"
	insert := Range{1, 4}
	insertReplace := Range{4, 8}
	want := []CompletionItem{
		{Label: "plain", Detail: "details", Documentation: "plain docs", Kind: 3, InsertText: "plain", SortText: "1", FilterText: "p"},
		{Label: "edit", Documentation: "**docs**", InsertText: "replacement", Replace: &insert},
		{Label: "snippet", InsertText: "fn(${1:x})$0", Snippet: true, Replace: &insertReplace},
		{Label: "explicit empty", InsertText: ""},
	}
	const array = `[
		{"label":"plain","detail":"details","documentation":"plain docs","kind":3,"sortText":"1","filterText":"p"},
		{"label":"edit","documentation":{"kind":"markdown","value":"**docs**"},"insertText":"ignored",
			"textEdit":{"newText":"replacement","range":{"start":{"line":0,"character":1},"end":{"line":0,"character":2}}}},
		{"label":"snippet","insertTextFormat":2,
			"textEdit":{"newText":"fn(${1:x})$0","insert":{"start":{"line":0,"character":2},"end":{"line":0,"character":4}},
			"replace":{"start":{"line":0,"character":2},"end":{"line":0,"character":5}}}},
		{"label":"explicit empty","insertText":"","documentation":null}
	]`
	for _, response := range []string{array, `{"isIncomplete":true,"items":` + array + `}`} {
		items, err := decodeCompletion(json.RawMessage(response), text, PositionUTF16)
		if err != nil || !reflect.DeepEqual(items, want) {
			t.Fatalf("completion got %+v with %v, want %+v", items, err, want)
		}
	}
	if items, err := decodeCompletion(json.RawMessage(`null`), text, PositionUTF16); items != nil || err != nil {
		t.Fatalf("null completion got %v with %v", items, err)
	}
	for _, response := range []string{`{}`, `[{}]`, `[{"label":"x","textEdit":{"newText":"y"}}]`} {
		if _, err := decodeCompletion(json.RawMessage(response), text, PositionUTF16); err == nil {
			t.Errorf("accepted malformed completion %s", response)
		}
	}
}

func TestLSPHoverDecodesMarkupAndMarkedStrings(t *testing.T) {
	span := Range{4, 8}
	cases := []struct {
		response string
		want     *HoverResult
	}{
		{`{"contents":{"kind":"markdown","value":"**md**"},"range":{"start":{"line":0,"character":2},"end":{"line":0,"character":4}}}`, &HoverResult{"**md**", true, &span}},
		{`{"contents":{"kind":"plaintext","value":"plain"}}`, &HoverResult{"plain", false, nil}},
		{`{"contents":"*legacy*"}`, &HoverResult{"*legacy*", true, nil}},
		{`{"contents":{"language":"go","value":"func x()"}}`, &HoverResult{"```go\nfunc x()\n```", true, nil}},
		{`{"contents":[{"language":"go","value":"func x()"},"doc"]}`, &HoverResult{"```go\nfunc x()\n```\n\ndoc", true, nil}},
		{`null`, nil},
	}
	for _, c := range cases {
		hover, err := decodeHover(json.RawMessage(c.response), "a中😀", PositionUTF16)
		if err != nil || !reflect.DeepEqual(hover, c.want) {
			t.Errorf("hover %s got %+v with %v, want %+v", c.response, hover, err, c.want)
		}
	}
	if _, err := decodeHover(json.RawMessage(`{"contents":{}}`), "", PositionUTF16); err == nil {
		t.Fatal("accepted malformed hover")
	}
}

func TestLSPDefinitionDecodesLocationAndLocationLink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a #中.go")
	text := func(target string) (string, error) {
		if target != path {
			return "", fmt.Errorf("resolved %q, want %q", target, path)
		}
		return "a中😀x", nil
	}
	uri := fileURI(path)
	const selection = `{"start":{"line":0,"character":2},"end":{"line":0,"character":4}}`
	location := fmt.Sprintf(`{"uri":%q,"range":%s}`, uri, selection)
	link := fmt.Sprintf(`[{"targetUri":%q,"targetSelectionRange":%s,"targetRange":{"start":{"line":0,"character":0},"end":{"line":0,"character":5}}}]`, uri, selection)
	want := []Location{{Path: path, Range: Range{4, 8}}}
	for _, response := range []string{location, `[` + location + `]`, link} {
		locations, err := decodeDefinition(context.Background(), json.RawMessage(response), PositionUTF16, text)
		if err != nil || !reflect.DeepEqual(locations, want) {
			t.Errorf("definition got %v with %v, want %v", locations, err, want)
		}
	}
	if locations, err := decodeDefinition(context.Background(), json.RawMessage(`null`), PositionUTF16, text); locations != nil || err != nil {
		t.Fatalf("null definition got %v with %v", locations, err)
	}
	missing := func(path string) (string, error) {
		return "", &os.PathError{Op: "open", Path: path, Err: os.ErrNotExist}
	}
	if _, err := decodeDefinition(context.Background(), json.RawMessage(location), PositionUTF16, missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing target: %v", err)
	}
	invalidURI := fmt.Sprintf(`{"uri":"https://example.com/file","range":%s}`, selection)
	if _, err := decodeDefinition(context.Background(), json.RawMessage(invalidURI), PositionUTF16, text); err == nil {
		t.Fatal("accepted a non-file definition target")
	}
}

func TestLSPCompletionAdditionalEdits(t *testing.T) {
	const text = "😀\r\nbyt"
	const main = `"textEdit":{"range":{"start":{"line":1,"character":0},"end":{"line":1,"character":3}},"newText":"bytes"}`
	insert := func(line, char int) string {
		pos := fmt.Sprintf(`{"line":%d,"character":%d}`, line, char)
		return fmt.Sprintf(`{"range":{"start":%s,"end":%s},"newText":"import"}`, pos, pos)
	}
	decode := func(extras string) ([]CompletionItem, error) {
		json := `[{"label":"bytes",` + main + `,"additionalTextEdits":[` + extras + `]}]`
		return decodeCompletion([]byte(json), text, PositionUTF16)
	}
	got, err := decode(insert(0, 2) + "," + insert(0, 0))
	want := []TextEdit{{Start: 0, End: 0, NewText: "import"}, {Start: 4, End: 4, NewText: "import"}}
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].AdditionalTextEdits, want) {
		t.Fatalf("edits = %+v error %v", got, err)
	}
	for _, invalid := range []string{
		`{"newText":"import"}`, insert(0, 1), insert(0, -1),
		insert(1, 1), insert(1, 0), insert(0, 2) + "," + insert(0, 2),
	} {
		if _, err := decode(invalid); err == nil {
			t.Errorf("accepted invalid additional edits: %s", invalid)
		}
	}
}
