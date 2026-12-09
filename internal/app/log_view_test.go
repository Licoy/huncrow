package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/document"
)

// openLoaded opens path in a new tab of w and finishes loading it.
func openLoaded(t *testing.T, w *Workbench, path, text string) *docTab {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	w.openCLIFiles([]cli.Target{{Path: path}})
	tab := w.activeTab()
	doc, err := tab.documentFile().Load(document.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	w.loaded(tab, doc, nil, false, nil, false)
	return tab
}

func TestLogOpensAtEnd(t *testing.T) {
	w := New(Options{})
	t.Cleanup(w.shutdown)
	w.openWait = 0
	dir := t.TempDir()
	text := "first\nsecond\nlast\n"
	log := openLoaded(t, w, filepath.Join(dir, "server.log"), text)
	if got := log.st.Cursor(); got != len(text) {
		t.Fatalf("log caret = %d, want the end %d", got, len(text))
	}
	plain := openLoaded(t, w, filepath.Join(dir, "notes.txt"), text)
	if got := plain.st.Cursor(); got != 0 {
		t.Fatalf("text caret = %d, want the start", got)
	}
}

func TestLogExplicitLocationWinsOverEnd(t *testing.T) {
	w := New(Options{})
	t.Cleanup(w.shutdown)
	w.openWait = 0
	path := filepath.Join(t.TempDir(), "server.log")
	if err := os.WriteFile(path, []byte("first\nsecond\nlast\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.openCLIFiles([]cli.Target{{Path: path, Line: 2, Column: 1}})
	tab := w.activeTab()
	doc, err := tab.documentFile().Load(document.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	w.loaded(tab, doc, nil, false, nil, false)
	if got := tab.st.CursorPos(); got != (editor.Pos{Line: 1}) {
		t.Fatalf("caret = %+v, want the requested line", got)
	}
}

func TestLogReloadFollowsEndOnlyFromEnd(t *testing.T) {
	w := New(Options{})
	t.Cleanup(w.shutdown)
	w.openWait = 0
	tab := openLoaded(t, w, filepath.Join(t.TempDir(), "server.log"), "one\n")
	grown := &document.Doc{Kind: document.Text, Text: "one\ntwo\n", Encoding: document.UTF8, EOL: document.LF}
	w.loaded(tab, grown, nil, false, nil, true)
	if got := tab.st.Cursor(); got != len(grown.Text) {
		t.Fatalf("caret after append = %d, want the new end %d", got, len(grown.Text))
	}
	tab.st.Select(1, 1)
	w.loaded(tab, &document.Doc{Kind: document.Text, Text: "one\ntwo\nthree\n", Encoding: document.UTF8, EOL: document.LF}, nil, false, nil, true)
	if got := tab.st.Cursor(); got != 1 {
		t.Fatalf("caret moved away from the end = %d, want it kept at 1", got)
	}
}
