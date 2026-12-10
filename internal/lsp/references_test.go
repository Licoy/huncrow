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
	"time"
)

func referenceAt(uri string, line, start, end int) string {
	return fmt.Sprintf(`{"uri":%q,"range":{"start":{"line":%d,"character":%d},"end":{"line":%d,"character":%d}}}`,
		uri, line, start, line, end)
}

func TestManagerReferences(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "file.go")
	other := filepath.Join(root, "other.go")
	missing := filepath.Join(root, "missing.go")
	if err := os.WriteFile(other, []byte("package p\nfunc g() { f(); f() }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	response := "[" + referenceAt(fileURI(source), 1, 0, 1) + "," +
		referenceAt(fileURI(other), 1, 11, 12) + "," +
		referenceAt(fileURI(missing), 0, 0, 1) + "," +
		referenceAt(fileURI(other), 1, 16, 17) + "]"
	m, transcript := fakeManager(t, root, fakeConfig{
		Capabilities: json.RawMessage(`{"referencesProvider":true,"textDocumentSync":2}`),
		References:   json.RawMessage(response),
	})
	// The open buffer is unsaved: offsets come from it, not from disk.
	m.Open(source, "go", 1, "package p\nf()\n")
	managerReady(t, m)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	got, err := m.References(ctx, source, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []Location{
		{Path: source, Range: Range{10, 11}},
		{Path: other, Range: Range{21, 22}},
		{Path: other, Range: Range{26, 27}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("references = %+v, want %+v (unreadable file skipped)", got, want)
	}

	requests := matchingEvents(t, transcript, referencesMethod)
	if len(requests) != 1 {
		t.Fatalf("references requests = %d, want 1", len(requests))
	}
	params := decodeParams[struct {
		Position Position
		Context  *struct{ IncludeDeclaration *bool }
	}](t, requests[0])
	if params.Position != (Position{Line: 1}) || params.Context == nil ||
		params.Context.IncludeDeclaration == nil || *params.Context.IncludeDeclaration {
		t.Errorf("references params = %s, want position 1:0 excluding the declaration", requests[0].Params)
	}
}

func TestManagerReferencesUnsupported(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "file.go")
	m, transcript := fakeManager(t, root, fakeConfig{Capabilities: json.RawMessage(`{"textDocumentSync":2}`)})
	m.Open(source, "go", 1, "package p")
	managerReady(t, m)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	if _, err := m.References(ctx, source, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("references error = %v, want ErrUnsupported", err)
	}
	// A later response confirms the server has consumed preceding requests.
	if _, err := m.Hover(ctx, source, 0); err != nil {
		t.Fatal(err)
	}
	if got := len(matchingEvents(t, transcript, referencesMethod)); got != 0 {
		t.Errorf("references requests = %d, want none", got)
	}
}

func TestDecodeReferences(t *testing.T) {
	text := func(string) (string, error) { return "abc", nil }
	for _, raw := range []string{`null`, `[]`} {
		got, err := decodeReferences(context.Background(), json.RawMessage(raw), PositionUTF16, uriPath, text)
		if err != nil || len(got) != 0 {
			t.Errorf("%s: references = %v, %v, want none", raw, got, err)
		}
	}
	if _, err := decodeReferences(context.Background(), json.RawMessage(`{}`), PositionUTF16, uriPath, text); err == nil {
		t.Error("accepted a non-array references result")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	raw := json.RawMessage("[" + referenceAt(fileURI(filepath.Join(t.TempDir(), "a.go")), 0, 0, 1) + "]")
	if _, err := decodeReferences(ctx, raw, PositionUTF16, uriPath, text); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled decode error = %v, want context.Canceled", err)
	}
}
