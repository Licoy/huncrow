package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/shellenv"
)

const (
	renameUse  = "package sample\n\nfunc use() { local := Item{}; local.Run() }\n"
	renameDecl = "package sample\n\ntype Item struct{}\nfunc (Item) Run() {}\n"
)

func renameWorkbench(t *testing.T) (*Workbench, *docTab, string) {
	t.Helper()
	w, ws, root := newCodeActionTestWorkbench(t)
	for name, text := range map[string]string{"go.mod": "module example.org/sample\n\ngo 1.23\n", "use.go": renameUse, "decl.go": renameDecl} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tab := &docTab{id: w.nextID, path: filepath.Join(root, "use.go"), scope: ws, access: workspaceDocument}
	w.nextID++
	w.active, w.tabs = tab.id, []*docTab{tab}
	doc, err := tab.documentFile().Load(document.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	w.loaded(tab, doc, nil, false, nil, false)
	return w, tab, filepath.Join(root, "decl.go")
}

func startRenameGopls(t *testing.T, w *Workbench) func() {
	t.Helper()
	env := os.Environ()
	if _, err := shellenv.LookPath(env, "gopls"); err != nil {
		t.Skipf("gopls unavailable: %v", err)
	}
	root := w.ws.Root()
	env = append(env, "GOENV=off", "GOFLAGS=", "GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOPLSCACHE="+root)
	mgr := lsp.NewManager(root, env, nil)
	mgr.SetWorkspaceFiles(w.ws)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := mgr.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	updates := make(chan func(), 32)
	w.updateFn = func(fn func()) { updates <- fn }
	w.lsp.mgr, w.lsp.specs, w.lsp.settingsLoaded = mgr, lsp.Builtin(), true
	tab := w.activeTab()
	w.lspOpenTab(tab)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := mgr.Hover(ctx, tab.path, strings.Index(renameUse, "Item")); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		deadline := time.After(35 * time.Second)
		for {
			select {
			case fn := <-updates:
				fn()
				if w.lsp.rename == nil || w.form != nil && !w.form.running {
					return
				}
			case <-deadline:
				t.Fatalf("missing rename result: %+v", w.toasts)
			}
		}
	}
}

func TestSymbolRenameGoplsConfirmCancelUndo(t *testing.T) {
	w, tab, decl := renameWorkbench(t)
	next := startRenameGopls(t, w)
	const dirty = renameUse + "// unsaved\n"
	tab.st.Buffer.Set(dirty)
	start := strings.Index(dirty, "Item")
	tab.st.Select(start, start+4)
	request := func() {
		t.Helper()
		if !w.editorInputFor(tab, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyF2}) {
			t.Fatal("F2 not handled")
		}
		next()
		if w.form == nil || w.lsp.rename.name != "Item" || w.form.canSubmit() {
			t.Fatalf("input: %+v, %+v", w.form, w.toasts)
		}
		w.lsp.rename.name = "Record"
		w.form.trySubmit()
		next()
		if w.form == nil || w.form.id != "confirm-symbol-rename" || !w.form.canSubmit() {
			t.Fatalf("confirmation: %+v, %+v", w.form, w.toasts)
		}
		if len(w.tabs) != 1 || tab.st.Buffer.String() != dirty {
			t.Fatal("mutated before confirmation")
		}
	}
	request()
	w.dismissForm(w.form)
	if w.lsp.rename != nil || len(w.tabs) != 1 || tab.st.Buffer.String() != dirty {
		t.Fatal("cancel changed content")
	}
	request()
	w.form.trySubmit()
	next()
	if w.form != nil || w.activeTab() != tab || len(w.tabs) != 2 {
		t.Fatalf("commit: %d tabs, %+v", len(w.tabs), w.toasts)
	}
	for path, original := range map[string]string{tab.path: dirty, decl: renameDecl} {
		changed := w.tabForPath(path)
		if changed == nil || !changed.dirty() || changed.st.Buffer.String() != strings.ReplaceAll(original, "Item", "Record") {
			t.Fatalf("rename failed in %s", path)
		}
		if !changed.st.Buffer.Undo() || changed.st.Buffer.String() != original || changed.dirty() != (changed == tab) {
			t.Fatalf("undo failed in %s", path)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != strings.TrimSuffix(original, "// unsaved\n") {
			t.Fatalf("disk changed in %s: %q, %v", path, data, err)
		}
	}
}

func TestSymbolRenameGoplsSingleFileAndSwitch(t *testing.T) {
	w, tab, _ := renameWorkbench(t)
	next := startRenameGopls(t, w)
	at := strings.Index(renameUse, "local")
	tab.st.Select(at, at)
	w.startSymbolRename(tab)
	w.newUntitledTab()
	w.activate(tab.id, false)
	next()
	if w.form != nil || w.lsp.rename != nil {
		t.Fatal("late prepare survived switching tabs")
	}
	at = strings.Index(renameUse, "Run")
	tab.st.Select(at, at)
	w.startSymbolRename(tab)
	next()
	if w.form == nil || w.lsp.rename.name != "Run" {
		t.Fatalf("missing method: %+v", w.toasts)
	}
	w.lsp.rename.name = "Start"
	w.form.trySubmit()
	next()
	if w.form == nil || w.form.id != "confirm-symbol-rename" {
		t.Fatalf("missing method confirmation: %+v", w.toasts)
	}
	w.dismissForm(w.form)
	at = strings.Index(renameUse, "local")
	tab.st.Select(at, at)
	w.startSymbolRename(tab)
	next()
	if w.form == nil || w.lsp.rename.name != "local" {
		t.Fatalf("input missing: %+v", w.toasts)
	}
	w.lsp.rename.name = "value"
	w.form.trySubmit()
	next()
	if w.form != nil || tab.st.Buffer.String() != strings.ReplaceAll(renameUse, "local", "value") {
		t.Fatalf("rename failed: %q, %+v", tab.st.Buffer.String(), w.toasts)
	}
}

func renameEdits(path, text string) lsp.FileEdit {
	start := strings.Index(text, "Item")
	return lsp.FileEdit{Path: path, Text: text, Edits: []lsp.TextEdit{{Start: start, End: start + 4, NewText: "Record"}}}
}

func TestSymbolRenameRejectsChangedBatch(t *testing.T) {
	w, tab, decl := renameWorkbench(t)
	batch := w.newRenameBatch()
	batch.edit.Files = []lsp.FileEdit{renameEdits(tab.path, renameUse), renameEdits(decl, renameDecl)}
	docs, err := batch.loadTargets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	tab.st.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: " "})
	if !tab.st.Buffer.Undo() {
		t.Fatal("undo failed")
	}
	if err := w.commitSymbolRename(batch, docs); !errors.Is(err, lsp.ErrStaleRename) {
		t.Fatalf("stale buffer: %v", err)
	}
	if len(w.tabs) != 1 || tab.st.Buffer.String() != renameUse {
		t.Fatal("partial rename")
	}
	if err := os.WriteFile(decl, []byte(renameDecl+"// external edit"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := batch.loadTargets(t.Context()); err == nil {
		t.Fatal("accepted external edit")
	}
	if err := os.Chmod(decl, 0o400); err != nil {
		t.Fatal(err)
	}
	var applyErr codeActionApplyError
	if _, err := batch.loadTargets(t.Context()); !errors.As(err, &applyErr) || applyErr.kind != applyErrReadOnlyTarget {
		t.Fatalf("read-only target: %v", err)
	}
	if data, err := os.ReadFile(decl); err != nil || string(data) != renameDecl+"// external edit" {
		t.Fatalf("overwrote external edit: %q, %v", data, err)
	}
}
