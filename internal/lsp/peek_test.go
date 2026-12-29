package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestPeekReturnsUnopenedLocations(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source.go")
	// Neither target exists. The location list must not read or drop them.
	first := filepath.Join(root, "first.go")
	second := filepath.Join(t.TempDir(), "library.go")
	item := referenceAt(fileURI(first), 2, 5, 9)
	link := fmt.Sprintf(`{"targetUri":%q,"targetSelectionRange":{"start":{"line":6,"character":1},"end":{"line":6,"character":2}}}`, fileURI(second))
	m, transcript := fakeManager(t, root, fakeConfig{
		Capabilities:   json.RawMessage(`{"positionEncoding":"utf-16","implementationProvider":true,"referencesProvider":true,"textDocumentSync":2}`),
		Implementation: json.RawMessage("[" + item + "," + link + "," + item + "]"),
	})
	m.Open(source, "go", 1, "f()")
	managerReady(t, m)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	defs, err := m.PeekDefinition(ctx, source, 0)
	if err != nil || len(defs) != 1 || defs[0].Path != source || defs[0].End.Character != 1 {
		t.Fatalf("definition at declaration = %v, %v", defs, err)
	}
	got, err := m.PeekImplementation(ctx, source, 0)
	if err != nil || len(got) != 2 || got[0].Path != first || got[1].Path != second ||
		got[0].Encoding != PositionUTF16 || got[0].Start != (Position{Line: 2, Character: 5}) || got[1].Start.Line != 6 {
		t.Fatalf("peek implementations = %v, %v", got, err)
	}
	if len(matchingEvents(t, transcript, referencesMethod)) != 0 {
		t.Fatal("definition preview requested references")
	}
}

func TestPeekPropagatesInvalidTargetAndUnsupportedImplementation(t *testing.T) {
	root := t.TempDir()
	m, _ := fakeManager(t, root, fakeConfig{DefinitionURI: "https://invalid.example/test.go"})
	source := filepath.Join(root, "source.go")
	m.Open(source, "go", 1, "f()")
	managerReady(t, m)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := m.PeekDefinition(ctx, source, 0); err == nil {
		t.Fatal("accepted a non-file URI")
	}
	if _, err := m.PeekImplementation(ctx, source, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("peek implementation error = %v, want ErrUnsupported", err)
	}
}
