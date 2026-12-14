package app

import (
	"errors"
	"io/fs"
	"os"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/snippets"
	"github.com/Licoy/huncrow/locales"
)

func TestSnippetImportPreviewGenerationAndCancellation(t *testing.T) {
	w := New(Options{UserData: t.TempDir()})
	t.Cleanup(w.shutdown)
	updates := make(chan func(), 8)
	w.updateFn = func(fn func()) { updates <- fn }
	pg := &w.snippets.page
	path := writeSnippetTestFile(t, t.TempDir(), "team.json", `{"User Log":{"prefix":"log","body":"$0"}}`)
	pg.importer = &snippetImportDialog{path: path}
	w.previewSnippetImport("")
	drainUpdate(t, updates)
	if pg.importer.canImport() || !pg.hasModalDialog() {
		t.Fatal("unknown filename must require an explicit choice")
	}
	w.previewSnippetImport("go")
	stale := takeUpdate(t, updates)
	w.previewSnippetImport("python")
	drainUpdate(t, updates)
	stale()
	if !pg.importer.canImport() || pg.importer.preview.Language != "python" {
		t.Fatalf("out-of-date language preview: %+v", pg.importer)
	}
	w.previewSnippetImport("javascript")
	afterCancel := takeUpdate(t, updates)
	w.cancelSnippetImport()
	afterCancel()
	if pg.hasModalDialog() || pg.saving || pg.importer != nil {
		t.Fatal("canceled import reappeared")
	}
	if _, err := os.Stat(w.snippetsDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("preview created user snippets: %v", err)
	}
}

func TestSnippetImportSaveReloadAndDraft(t *testing.T) {
	w := New(Options{UserData: t.TempDir()})
	t.Cleanup(w.shutdown)
	updates := make(chan func(), 8)
	w.updateFn = func(fn func()) { updates <- fn }
	pg := &w.snippets.page
	pg.form.startNew(snippets.LevelUser)
	pg.form.name = "unsaved work"
	pg.form.setBodyText("draft")
	pg.query, pg.langFilter = "keep", "go"
	snapshot := pg.form.draftSnapshot()
	path := writeSnippetTestFile(t, t.TempDir(), "javascript.json", `{
	  "User Log":{"prefix":["log", "print"], "body":"console.info(${1:value});$0"},
	  "Bad":{"prefix":"bad"}
	}`)
	pg.importer = &snippetImportDialog{path: path}
	w.previewSnippetImport("")
	drainUpdate(t, updates)
	if !pg.importer.canImport() || len(pg.importer.preview.Invalid) != 1 {
		t.Fatalf("unexpected preview: %+v", pg.importer)
	}
	w.saveSnippetImport()
	drainUpdate(t, updates)
	if pg.hasModalDialog() || pg.saving || pg.opCancel != nil || len(w.toasts) == 0 ||
		w.toasts[len(w.toasts)-1].Title != locales.VsCodeImportPartResult(locales.VsCodeImportSnippets(), 1, 1) {
		t.Fatalf("unexpected save state, dialog=%v saving=%v toasts=%+v", pg.hasModalDialog(), pg.saving, w.toasts)
	}
	drainUpdate(t, updates)
	if !pg.form.matchesDraftSnapshot(snapshot) || pg.query != "keep" || pg.langFilter != "go" {
		t.Fatal("import modified a draft or its filters")
	}
	items := completion.Merge("log", nil, w.snippetLibrary().Items("javascript", "log", true), 2)
	if len(items) != 2 || items[0].Source != completion.FromUserSnippet || items[0].Detail != "User Log" ||
		items[1].Source != completion.FromSnippet || items[1].Label != "log" {
		t.Fatalf("new snippet unavailable or out of order: %+v", items)
	}
}

func TestSnippetImportDetectsChangedUserFile(t *testing.T) {
	w := New(Options{UserData: t.TempDir()})
	t.Cleanup(w.shutdown)
	updates := make(chan func(), 8)
	w.updateFn = func(fn func()) { updates <- fn }
	pg := &w.snippets.page
	path := writeSnippetTestFile(t, t.TempDir(), "go.json", `{"Log":{"prefix":"log","body":"other"}}`)
	pg.importer = &snippetImportDialog{path: path}
	w.previewSnippetImport("")
	drainUpdate(t, updates)
	writeSnippetTestFile(t, w.snippetsDir(), "go.json", `{"Log":{"prefix":"log","body":"mine"}}`)
	w.saveSnippetImport()
	drainUpdate(t, updates)
	if pg.hasModalDialog() || pg.saving || len(w.toasts) == 0 || w.toasts[len(w.toasts)-1].Title != locales.SnippetsImportChanged() {
		t.Fatalf("missing conflict warning, dialog=%v saving=%v toasts=%+v", pg.hasModalDialog(), pg.saving, w.toasts)
	}
	if files, err := os.ReadDir(w.snippetsDir()); err != nil || len(files) != 1 {
		t.Fatalf("stale preview saved to user directory: %+v, %v", files, err)
	}
}

func TestBuiltinSnippetCatalogParsesInEditor(t *testing.T) {
	for _, lang := range completion.Languages() {
		for _, snippet := range completion.Snippets(lang) {
			body := snippets.Expand(snippet.Body, snippets.Vars{SelectedText: "selected ${2} text"})
			if _, err := editor.ParseSnippet(body); err != nil {
				t.Errorf("%s/%s body %q: %v", lang, snippet.Prefix, body, err)
			}
		}
	}
}
