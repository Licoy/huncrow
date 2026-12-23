package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/workspace"
)

func TestManagerImplementation(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "file.go")
	other := filepath.Join(root, "other.go")
	missing := filepath.Join(root, "missing.go")
	library := filepath.Join(t.TempDir(), "lib.go")
	for path, text := range map[string]string{other: "package p\nfunc (T) f() {}\n", library: "界 f"} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := workspace.Open(root, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	link := func(uri string, line, start, end int) string {
		at := fmt.Sprintf(`{"start":{"line":%d,"character":%d},"end":{"line":%d,"character":%d}}`, line, start, line, end)
		full := fmt.Sprintf(`{"start":{"line":%d,"character":0},"end":{"line":%d,"character":0}}`, line, line+1)
		return fmt.Sprintf(`{"targetUri":%q,"targetRange":%s,"targetSelectionRange":%s}`, uri, full, at)
	}
	inOther := Location{Path: other, Range: Range{19, 20}}
	inSource := Location{Path: source, Range: Range{10, 11}}
	inLibrary := Location{Path: library, Range: Range{4, 5}}

	for _, tc := range []struct {
		name, provider, response string
		want                     []Location
	}{
		{"location", `true`, referenceAt(fileURI(other), 1, 9, 10), []Location{inOther}},
		{"locations", `{}`, "[" + strings.Join([]string{
			referenceAt(fileURI(other), 1, 9, 10),
			referenceAt(fileURI(missing), 0, 0, 1),
			referenceAt(fileURI(source), 1, 0, 1),
			referenceAt(fileURI(other), 1, 9, 10),
			referenceAt(fileURI(library), 0, 2, 3),
		}, ",") + "]", []Location{inOther, inSource, inLibrary}},
		{"links", `{"workDoneProgress":true}`, "[" + link(fileURI(library), 0, 2, 3) + "," + link(fileURI(other), 1, 9, 10) + "]", []Location{inLibrary, inOther}},
		{"empty", `true`, `[]`, nil},
		{"null", `true`, `null`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, transcript := fakeManager(t, root, fakeConfig{
				Capabilities:   json.RawMessage(`{"implementationProvider":` + tc.provider + `,"textDocumentSync":2}`),
				Implementation: json.RawMessage(tc.response),
			})
			m.SetWorkspaceFiles(ws)
			// The open buffer is unsaved: offsets come from it, not from disk.
			m.Open(source, "go", 1, "package p\nf()\n")
			managerReady(t, m)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			got, err := m.Implementation(ctx, source, 10)
			if err != nil || len(got) != len(tc.want) || len(got) > 0 && !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("implementations = %+v, %v, want %+v", got, err, tc.want)
			}
			requests := matchingEvents(t, transcript, implementationMethod)
			if len(requests) != 1 {
				t.Fatalf("implementation requests = %d, want 1", len(requests))
			}
			params := decodeParams[struct {
				TextDocument struct{ URI string }
				Position     Position
			}](t, requests[0])
			if params.TextDocument.URI != fileURI(source) || params.Position != (Position{Line: 1}) {
				t.Errorf("implementation params = %s, want %s at 1:0", requests[0].Params, fileURI(source))
			}
		})
	}
}

func TestManagerImplementationUnsupported(t *testing.T) {
	for _, capabilities := range []string{`{"textDocumentSync":2}`, `{"implementationProvider":false,"textDocumentSync":2}`} {
		root := t.TempDir()
		source := filepath.Join(root, "file.go")
		m, transcript := fakeManager(t, root, fakeConfig{Capabilities: json.RawMessage(capabilities)})
		m.Open(source, "go", 1, "package p")
		managerReady(t, m)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		if _, err := m.Implementation(ctx, source, 0); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("%s: implementation error = %v, want ErrUnsupported", capabilities, err)
		}
		// A later response confirms the server has consumed preceding requests.
		if _, err := m.Hover(ctx, source, 0); err != nil {
			t.Fatal(err)
		}
		if got := len(matchingEvents(t, transcript, implementationMethod)); got != 0 {
			t.Errorf("%s: implementation requests = %d, want none", capabilities, got)
		}
	}
}

func TestManagerImplementationServerError(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "file.go")
	m, _ := fakeManager(t, root, fakeConfig{
		Capabilities:        json.RawMessage(`{"implementationProvider":true,"textDocumentSync":2}`),
		ImplementationError: &rpcError{Code: -32603, Message: "no package metadata"},
	})
	m.Open(source, "go", 1, "package p")
	managerReady(t, m)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := m.Implementation(ctx, source, 0); err == nil || !strings.Contains(err.Error(), "no package metadata") {
		t.Fatalf("implementation error = %v, want the server's message", err)
	}
}

func TestInitializeDeclaresImplementation(t *testing.T) {
	params, err := initializeParamsFor("", t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	document := params["capabilities"].(map[string]any)["textDocument"].(map[string]any)
	want := map[string]any{"dynamicRegistration": false, "linkSupport": true}
	if got := document["implementation"]; !reflect.DeepEqual(got, want) {
		t.Errorf("implementation capability = %v, want %v", got, want)
	}
}
