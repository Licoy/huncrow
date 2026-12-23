package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func newCodeActionTestWorkbench(t *testing.T) (*Workbench, *workspace.Workspace, string) {
	t.Helper()
	root := t.TempDir()
	ws, err := workspace.Open(root, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	w := New(Options{SkipOnboarding: true, Environ: func() []string { return nil }})
	t.Cleanup(w.shutdown)
	w.ws = ws
	w.trust.ctx = context.Background()
	w.updateFn = func(fn func()) { fn() }
	return w, ws, ws.Root()
}

func makeWorkspaceTextTab(id int, ws *workspace.Workspace, path, text string) *docTab {
	tab := makeEditorTab(id, path, text)
	tab.scope = ws
	tab.access = workspaceDocument
	return tab
}

func TestCodeActionApplyOpenTabSingleUndoStep(t *testing.T) {
	w, ws, root := newCodeActionTestWorkbench(t)
	filePath := filepath.Join(root, "app.ts")
	original := "const x = foo()\nconst y = bar()\n"
	tab := makeWorkspaceTextTab(1, ws, filePath, original)
	w.tabs, w.active = []*docTab{tab}, tab.id
	// Split into a second pane sharing the same buffer to verify deduplicated apply.
	w.splitTab(tab.id)
	peer := w.groupTabs(1)[0]

	edit := lsp.WorkspaceEdit{
		Files: []lsp.FileEdit{{
			Path: filePath,
			Text: original,
			Edits: []lsp.TextEdit{
				{Start: 0, End: 0, NewText: "import { foo, bar } from './lib'\r\n"},
				{Start: strings.Index(original, "foo"), End: strings.Index(original, "foo") + 3, NewText: "fooFixed"},
				{Start: strings.Index(original, "bar"), End: strings.Index(original, "bar") + 3, NewText: "barFixed"},
			},
		}},
	}

	applied, reason := w.handleLSPApplyEdit(w.lsp.gen, "Add imports", edit)
	if !applied || reason != "" {
		t.Fatalf("handleLSPApplyEdit = (%v, %q), want (true, \"\")", applied, reason)
	}
	want := "import { foo, bar } from './lib'\nconst x = fooFixed()\nconst y = barFixed()\n"
	if got := tab.st.Buffer.String(); got != want {
		t.Fatalf("buffer = %q, want %q", got, want)
	}
	if peer.st.Buffer.String() != want {
		t.Fatalf("peer buffer = %q, want %q", peer.st.Buffer.String(), want)
	}
	if !tab.st.Buffer.Undo() || tab.st.Buffer.String() != original || tab.st.Buffer.CanUndo() {
		t.Fatalf("single Undo should restore original text; got %q, CanUndo=%v", tab.st.Buffer.String(), tab.st.Buffer.CanUndo())
	}
}

func TestCodeActionRejectsStaleOpenTabText(t *testing.T) {
	w, ws, root := newCodeActionTestWorkbench(t)
	filePath := filepath.Join(root, "app.ts")
	snapshot := "const a = 1\n"
	tab := makeWorkspaceTextTab(1, ws, filePath, snapshot)
	w.tabs, w.active = []*docTab{tab}, tab.id

	// Simulate user typing before edit arrives.
	tab.st.Buffer.Edit(editor.Edit{Start: len(snapshot), End: len(snapshot), Text: "const b = 2\n"})
	mutated := tab.st.Buffer.String()

	applied, reason := w.handleLSPApplyEdit(w.lsp.gen, "Stale fix", lsp.WorkspaceEdit{
		Files: []lsp.FileEdit{{
			Path:  filePath,
			Text:  snapshot,
			Edits: []lsp.TextEdit{{Start: 0, End: 5, NewText: "let"}},
		}},
	})
	if applied || reason != locales.LspCodeActionStale() {
		t.Fatalf("handleLSPApplyEdit = (%v, %q), want (false, %q)", applied, reason, locales.LspCodeActionStale())
	}
	if got := tab.st.Buffer.String(); got != mutated {
		t.Fatalf("stale edit mutated buffer: got %q, want %q", got, mutated)
	}
	if len(w.toasts) == 0 {
		t.Fatal("expected error toast for stale edit")
	}
}

func TestCodeActionRejectsOutsideWorkspaceAndSymlinkEscape(t *testing.T) {
	w, ws, root := newCodeActionTestWorkbench(t)
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.ts")
	if err := os.WriteFile(outsideFile, []byte("const s = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Direct outside-workspace path rejected before any disk access.
	applied, reason := w.handleLSPApplyEdit(w.lsp.gen, "Outside", lsp.WorkspaceEdit{
		Files: []lsp.FileEdit{{
			Path:  outsideFile,
			Text:  "const s = 1\n",
			Edits: []lsp.TextEdit{{Start: 0, End: 5, NewText: "let"}},
		}},
	})
	if applied || reason != locales.LspCodeActionOutsideWorkspace() {
		t.Fatalf("outside path: got (%v, %q), want (false, %q)", applied, reason, locales.LspCodeActionOutsideWorkspace())
	}

	// 2. Standalone open tab inside workspace path rejected.
	standalonePath := filepath.Join(root, "standalone.ts")
	standaloneTab := makeEditorTab(2, standalonePath, "const x = 1\n")
	standaloneTab.access = standaloneDocument
	w.tabs = []*docTab{standaloneTab}
	applied, reason = w.handleLSPApplyEdit(w.lsp.gen, "Standalone", lsp.WorkspaceEdit{
		Files: []lsp.FileEdit{{
			Path:  standalonePath,
			Text:  "const x = 1\n",
			Edits: []lsp.TextEdit{{Start: 0, End: 5, NewText: "let"}},
		}},
	})
	if applied || reason != locales.LspCodeActionOutsideWorkspace() {
		t.Fatalf("standalone tab: got (%v, %q), want (false, %q)", applied, reason, locales.LspCodeActionOutsideWorkspace())
	}
	w.tabs = nil

	// 3. Symlink inside workspace escaping outside workspace rejected by workspace.FileRoot.
	linkPath := filepath.Join(root, "escape.ts")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink unavailable: %v", err)
		}
		t.Fatal(err)
	}
	applied, reason = w.handleLSPApplyEdit(w.lsp.gen, "Symlink escape", lsp.WorkspaceEdit{
		Files: []lsp.FileEdit{{
			Path:  linkPath,
			Text:  "const s = 1\n",
			Edits: []lsp.TextEdit{{Start: 0, End: 5, NewText: "let"}},
		}},
	})
	if applied || reason != locales.LspCodeActionOutsideWorkspace() {
		t.Fatalf("symlink escape: got (%v, %q), want (false, %q)", applied, reason, locales.LspCodeActionOutsideWorkspace())
	}
	data, err := os.ReadFile(outsideFile)
	if err != nil || string(data) != "const s = 1\n" {
		t.Fatalf("outside file was modified: %q, err=%v", string(data), err)
	}

	_ = ws
}

func TestCodeActionUnopenedFileSaveAndConflictChecks(t *testing.T) {
	w, ws, root := newCodeActionTestWorkbench(t)

	// 1. Unopened CRLF file is updated atomically preserving CRLF line endings.
	unopenedPath := filepath.Join(root, "helper.ts")
	if err := os.WriteFile(unopenedPath, []byte("export const a = 1\r\nexport const b = 2\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lfSnapshot := "export const a = 1\nexport const b = 2\n"
	applied, reason := w.handleLSPApplyEdit(w.lsp.gen, "Update helper", lsp.WorkspaceEdit{
		Files: []lsp.FileEdit{{
			Path:  unopenedPath,
			Text:  lfSnapshot,
			Edits: []lsp.TextEdit{{Start: 13, End: 14, NewText: "alpha"}},
		}},
	})
	if !applied || reason != "" {
		t.Fatalf("unopened save = (%v, %q), want (true, \"\")", applied, reason)
	}
	raw, err := os.ReadFile(unopenedPath)
	if err != nil {
		t.Fatal(err)
	}
	wantDisk := "export const alpha = 1\r\nexport const b = 2\r\n"
	if string(raw) != wantDisk {
		t.Fatalf("disk content = %q, want %q", string(raw), wantDisk)
	}

	// 2. Stale unopened file snapshot is rejected without touching disk or sibling open tab.
	openPath := filepath.Join(root, "main.ts")
	openText := "import { alpha } from './helper'\n"
	tab := makeWorkspaceTextTab(1, ws, openPath, openText)
	w.tabs, w.active = []*docTab{tab}, tab.id

	applied, reason = w.handleLSPApplyEdit(w.lsp.gen, "Mixed stale edit", lsp.WorkspaceEdit{
		Files: []lsp.FileEdit{
			{
				Path:  openPath,
				Text:  openText,
				Edits: []lsp.TextEdit{{Start: 9, End: 14, NewText: "beta"}},
			},
			{
				Path:  unopenedPath,
				Text:  lfSnapshot, // Outdated: file on disk now has "alpha".
				Edits: []lsp.TextEdit{{Start: 13, End: 14, NewText: "beta"}},
			},
		},
	})
	if applied || reason != locales.LspCodeActionStale() {
		t.Fatalf("mixed stale edit = (%v, %q), want (false, %q)", applied, reason, locales.LspCodeActionStale())
	}
	if got := tab.st.Buffer.String(); got != openText {
		t.Fatalf("open tab was mutated despite unopened file failure: %q", got)
	}

	// 3. Direct Stamp conflict error maps to localized conflict message.
	f := document.File{Path: unopenedPath, Workspace: ws}
	doc, err := f.Load(document.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unopenedPath, []byte("export const changed = 9\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, saveErr := f.Save("export const stale = 0\n", doc.Encoding, doc.EOL, doc.Stamp, document.SaveOptions{SourceEncoding: doc.Encoding})
	if !errors.Is(saveErr, document.ErrConflict) {
		t.Fatalf("expected document.ErrConflict, got %v", saveErr)
	}
	conflictMsg := w.formatApplyError(codeActionApplyError{kind: applyErrConflict, path: unopenedPath, err: saveErr})
	if conflictMsg != locales.LspCodeActionConflict(w.relPath(unopenedPath)) {
		t.Fatalf("conflictMsg = %q, want %q", conflictMsg, locales.LspCodeActionConflict(w.relPath(unopenedPath)))
	}

	// 4. Read-only unopened file is rejected without modification.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		roPath := filepath.Join(root, "readonly.ts")
		if err := os.WriteFile(roPath, []byte("const ro = 1\n"), 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(roPath, 0o600) })
		applied, reason = w.handleLSPApplyEdit(w.lsp.gen, "Read-only edit", lsp.WorkspaceEdit{
			Files: []lsp.FileEdit{{
				Path:  roPath,
				Text:  "const ro = 1\n",
				Edits: []lsp.TextEdit{{Start: 0, End: 5, NewText: "let"}},
			}},
		})
		wantRO := locales.LspCodeActionReadOnlyTarget(w.relPath(roPath))
		if applied || reason != wantRO {
			t.Fatalf("read-only edit = (%v, %q), want (false, %q)", applied, reason, wantRO)
		}
	}
}

func TestCodeActionHandleLSPApplyEditRejectsStaleGeneration(t *testing.T) {
	w, ws, root := newCodeActionTestWorkbench(t)
	filePath := filepath.Join(root, "app.ts")
	original := "const x = 1\n"
	tab := makeWorkspaceTextTab(1, ws, filePath, original)
	w.tabs, w.active = []*docTab{tab}, tab.id
	w.lsp.gen = 7

	applied, reason := w.handleLSPApplyEdit(6, "Old gen", lsp.WorkspaceEdit{
		Files: []lsp.FileEdit{{
			Path:  filePath,
			Text:  original,
			Edits: []lsp.TextEdit{{Start: 0, End: 5, NewText: "let"}},
		}},
	})
	if applied || reason != locales.LspCodeActionUnavailable() {
		t.Fatalf("stale generation = (%v, %q), want (false, %q)", applied, reason, locales.LspCodeActionUnavailable())
	}
	if tab.st.Buffer.String() != original {
		t.Fatalf("stale generation mutated buffer: %q", tab.st.Buffer.String())
	}
}

func TestCodeActionPickerNavigationSelectionAndDismiss(t *testing.T) {
	w, ws, root := newCodeActionTestWorkbench(t)
	filePath := filepath.Join(root, "index.ts")
	original := "const value = missingSymbol\n"
	tab := makeWorkspaceTextTab(1, ws, filePath, original)
	tab.editorBounds = ui.Rect{X: 20, Y: 40, W: 600, H: 400}
	w.tabs, w.active = []*docTab{tab}, tab.id

	// Need non-nil mgr for executeCodeAction check.
	mgr := lsp.NewManager(root, nil, nil)
	t.Cleanup(func() { _ = mgr.Shutdown(context.Background()) })
	w.lsp.mgr = mgr

	actions := []lsp.CodeAction{
		{
			Title:       "Import missingSymbol from './symbols'",
			Kind:        "quickfix",
			IsPreferred: true,
			Edit: &lsp.WorkspaceEdit{
				Files: []lsp.FileEdit{{
					Path:  filePath,
					Text:  original,
					Edits: []lsp.TextEdit{{Start: 0, End: 0, NewText: "import { missingSymbol } from './symbols'\n"}},
				}},
			},
		},
		{
			Title: "Extract to constant",
			Kind:  "refactor.extract",
			Edit: &lsp.WorkspaceEdit{
				Files: []lsp.FileEdit{{
					Path:  filePath,
					Text:  original,
					Edits: []lsp.TextEdit{{Start: 0, End: 5, NewText: "let"}},
				}},
			},
		},
	}

	openPicker := func() {
		w.lsp.codeActions = codeActionState{
			open:       true,
			tab:        tab,
			tabPath:    filePath,
			tabPathGen: tab.pathGen,
			bufVer:     tab.st.Buffer.Version(),
			anchorLine: 0,
			items:      slices.Clone(actions),
			sel:        0,
		}
	}

	build := func(c *ui.Context) {
		anchor := ui.Column(c.Key("test-editor-area")).Fill()
		w.codeActionPickerView(c, &theme.Light, anchor)
	}

	// 1. Keyboard Up/Down wraps and Escape dismisses + refocuses editor.
	openPicker()
	tt := ui.NewTester(build, 800, 600)
	tt.Key(0, ui.KeyDown)
	if w.lsp.codeActions.sel != 1 {
		t.Fatalf("sel after Down = %d, want 1", w.lsp.codeActions.sel)
	}
	tt.Key(0, ui.KeyDown)
	if w.lsp.codeActions.sel != 0 {
		t.Fatalf("sel after wrap Down = %d, want 0", w.lsp.codeActions.sel)
	}
	tt.Key(0, ui.KeyUp)
	if w.lsp.codeActions.sel != 1 {
		t.Fatalf("sel after wrap Up = %d, want 1", w.lsp.codeActions.sel)
	}
	tt.Key(0, ui.KeyEscape)
	if w.lsp.codeActions.open {
		t.Fatal("Escape did not close Quick Fix picker")
	}
	if !tab.focusEditor {
		t.Fatal("Escape should request editor refocus")
	}

	// 2. Pressing Enter applies the currently selected action and closes the picker.
	openPicker()
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if w.lsp.codeActions.open {
		t.Fatal("Enter did not close Quick Fix picker")
	}
	if got := tab.st.Buffer.String(); got != "let value = missingSymbol\n" {
		t.Fatalf("Enter applied wrong edit: got %q", got)
	}

	// 3. Clicking a row applies that action.
	tab.st.Buffer.Undo()
	openPicker()
	tt.Frame()
	tt.Click(actions[0].Title)
	if w.lsp.codeActions.open {
		t.Fatal("Click did not close Quick Fix picker")
	}
	wantImported := "import { missingSymbol } from './symbols'\n" + original
	if got := tab.st.Buffer.String(); got != wantImported {
		t.Fatalf("Click applied wrong edit: got %q, want %q", got, wantImported)
	}

	// 4. Stale buffer version automatically closes picker on next frame.
	openPicker()
	tab.st.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: "// edited\n"})
	tt.Frame()
	if w.lsp.codeActions.open {
		t.Fatal("picker should auto-close after buffer version changes")
	}
}

func TestCodeActionAnchorRectAndHelpers(t *testing.T) {
	tab := makeEditorTab(1, "/tmp/demo.ts", "line1\nline2\nline3\n")
	if _, _, _, ok := codeActionAnchorRect(tab, 0); ok {
		t.Fatal("expected ok=false when editorBounds is empty")
	}
	tab.editorBounds = ui.Rect{X: 100, Y: 50, W: 500, H: 300}
	x, y, h, ok := codeActionAnchorRect(tab, 1)
	if !ok || x < tab.editorBounds.X || y < tab.editorBounds.Y || h <= 0 {
		t.Fatalf("codeActionAnchorRect = (%v, %v, %v, %v), want valid anchor inside editorBounds", x, y, h, ok)
	}
	if codeActionIcon("refactor.extract") != icons.Wrench {
		t.Fatal("refactor action should use Wrench icon")
	}
	if codeActionIcon("source.organizeImports") != icons.Code {
		t.Fatal("source action should use Code icon")
	}
	if codeActionIcon("quickfix") != icons.Thinking {
		t.Fatal("quickfix action should use Thinking icon")
	}
}

func TestEditorContextMenuQuickFixEntry(t *testing.T) {
	w := New(Options{SkipOnboarding: true, Environ: func() []string { return nil }})
	t.Cleanup(w.shutdown)
	w.goos = "darwin"
	w.set.WorkbenchKeymap = string(keymap.PresetVSCode)
	w.rebuildKeymap()

	tab := makeEditorTab(1, "/tmp/sample.ts", "const a = 1\n")
	tab.st.OnDefinition = func(int) {}

	entries := w.editorContextMenuEntries(tab)
	defIdx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Label == locales.ActionEditorDefinition() })
	implIdx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Label == locales.ActionEditorImplementation() })
	refIdx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Label == locales.ActionEditorReferences() })
	qfIdx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Label == locales.ActionEditorQuickFix() })
	orgIdx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Label == locales.ActionEditorOrganizeImports() })
	if defIdx < 0 || implIdx != defIdx+1 || refIdx != implIdx+1 || qfIdx != refIdx+1 {
		t.Fatalf("expected Go to Definition, Go to Implementation, Find Usages, Quick Fix in order; defIdx=%d implIdx=%d refIdx=%d qfIdx=%d", defIdx, implIdx, refIdx, qfIdx)
	}
	if got := entries[implIdx].Shortcut; got != w.shortcut("editor.implementation").Text || got == "" {
		t.Fatalf("Go to Implementation shortcut = %q, want %q", got, w.shortcut("editor.implementation").Text)
	}
	if entries[refIdx].Shortcut != w.shortcut("editor.references").Text || entries[refIdx].Shortcut == "" {
		t.Fatalf("Find Usages shortcut = %q, want %q", entries[refIdx].Shortcut, w.shortcut("editor.references").Text)
	}
	if orgIdx != qfIdx+1 {
		t.Fatalf("expected Organize Imports directly under Quick Fix; qfIdx=%d orgIdx=%d", qfIdx, orgIdx)
	}
	if entries[qfIdx].Shortcut != w.shortcut(actionQuickFix).Text || entries[qfIdx].Shortcut == "" {
		t.Fatalf("Quick Fix shortcut = %q, want %q", entries[qfIdx].Shortcut, w.shortcut(actionQuickFix).Text)
	}
	if entries[orgIdx].Shortcut != w.shortcut(actionOrganizeImports).Text || entries[orgIdx].Shortcut == "" {
		t.Fatalf("Organize Imports shortcut = %q, want %q", entries[orgIdx].Shortcut, w.shortcut(actionOrganizeImports).Text)
	}
	if !entries[qfIdx].Disabled {
		t.Fatal("Quick Fix context menu entry should be disabled without ready LSP code action support")
	}
	if !entries[orgIdx].Disabled {
		t.Fatal("Organize Imports context menu entry should be disabled without ready LSP code action support")
	}

	tab.st.ReadOnly = true
	entries = w.editorContextMenuEntries(tab)
	if slices.ContainsFunc(entries, func(e menuEntry) bool { return e.Label == locales.ActionEditorQuickFix() }) {
		t.Fatal("Quick Fix context menu entry should be omitted when ReadOnly")
	}
	if slices.ContainsFunc(entries, func(e menuEntry) bool { return e.Label == locales.ActionEditorOrganizeImports() }) {
		t.Fatal("Organize Imports context menu entry should be omitted when ReadOnly")
	}
}

func TestCodeActionEndToEndWithFakeLSPServer(t *testing.T) {
	const helperArg = "code-action-fake-lsp-helper"
	if len(os.Args) > 0 && os.Args[len(os.Args)-1] == helperArg {
		runCodeActionFakeLSPServer()
		os.Exit(0)
	}

	w, ws, root := newCodeActionTestWorkbench(t)
	w.goos = "darwin"
	w.set.WorkbenchKeymap = string(keymap.PresetVSCode)
	w.rebuildKeymap()

	filePath := filepath.Join(root, "app.ts")
	original := "const x = missingFn()\n"
	if err := os.WriteFile(filePath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	specs := []lsp.ServerSpec{{
		Name:      "fake-tsgo",
		Command:   []string{exe, "-test.run=^TestCodeActionEndToEndWithFakeLSPServer$", "--", helperArg},
		Languages: []string{"typescript"},
		FileTypes: map[string]string{".ts": "typescript"},
	}}
	mgr := lsp.NewManager(root, []string{"GORACE=atexit_sleep_ms=0"}, specs)
	mgr.SetWorkspaceFiles(ws)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = mgr.Shutdown(ctx)
	})

	updates := make(chan func(), 32)
	w.updateFn = func(fn func()) { updates <- fn }

	ready := make(chan struct{}, 1)
	diagReady := make(chan struct{}, 4)
	w.lsp.gen = 1
	gen := w.lsp.gen
	w.lsp.mgr = mgr
	w.lsp.specs = specs
	w.lsp.settingsLoaded = true
	mgr.OnStatus(func(statuses []lsp.ServerStatus) {
		for _, st := range statuses {
			if st.State == lsp.Ready {
				select {
				case ready <- struct{}{}:
				default:
				}
			}
		}
	})
	mgr.OnDiagnostics(func(path string, version int, diags []lsp.Diagnostic) {
		w.update(func() {
			w.onDiagnostics(path, version, diags)
			select {
			case diagReady <- struct{}{}:
			default:
			}
		})
	})
	mgr.OnApplyEdit(func(label string, edit lsp.WorkspaceEdit) (bool, string) {
		return w.handleLSPApplyEdit(gen, label, edit)
	})

	tab := makeWorkspaceTextTab(1, ws, filePath, original)
	w.attachEditorLSP(tab)
	w.tabs, w.active = []*docTab{tab}, tab.id
	w.lspOpenTab(tab)

	drainUntil := func(cond func() bool, desc string) {
		t.Helper()
		deadline := time.After(8 * time.Second)
		for !cond() {
			select {
			case fn := <-updates:
				fn()
			case <-deadline:
				t.Fatalf("timed out waiting for %s", desc)
			}
		}
	}

	// Wait for server readiness and pull diagnostics (with integer code 2304).
	select {
	case <-ready:
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for fake-tsgo to become Ready")
	}
	drainUntil(func() bool { return len(tab.st.Diagnostics()) == 1 }, "pull diagnostic")
	if !w.canQuickFixTab(tab) {
		t.Fatal("expected canQuickFixTab to be true once server is Ready with codeActionProvider")
	}

	// Verify hover renders Quick Fix button with dynamic shortcut and clicking it triggers CodeActions.
	diagStart := strings.Index(original, "missingFn")
	diagEnd := diagStart + len("missingFn")
	tab.st.ShowHover(diagStart, diagEnd, "Cannot find name 'missingFn'.", nil)

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			editor.View(c.Key("ed"), tab.st).Grow(1)
			anchor := ui.Column(c.Key("anchor"))
			w.codeActionPickerView(c, &theme.Light, anchor)
		})
	}, 800, 600)

	// Pressing Cmd+. in the focused editor while hover is visible opens Quick Fix.
	tab.st.OnInput = func(ev ui.InputEvent) bool { return w.editorInputFor(tab, ev) }
	tab.st.Select(diagStart, diagEnd)
	if !w.editorInputFor(tab, ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Super, Key: ui.KeyPeriod, PhysicalKey: ui.KeyPeriod}) {
		t.Fatal("expected Cmd+. in editorInputFor to handle editor.quickFix")
	}
	drainUntil(func() bool { return w.lsp.codeActions.open }, "Quick Fix picker open after Cmd+.")
	if len(w.lsp.codeActions.items) != 2 {
		t.Fatalf("expected 2 code actions after Cmd+., got %d: %+v", len(w.lsp.codeActions.items), w.lsp.codeActions.items)
	}
	w.closeCodeActionPicker(false)
	tab.st.ShowHover(diagStart, diagEnd, "Cannot find name 'missingFn'.", nil)

	// Hover should show Quick Fix button; clicking it opens the Quick Fix picker asynchronously.
	tt.Click(locales.ActionEditorQuickFix())
	drainUntil(func() bool { return w.lsp.codeActions.open }, "Quick Fix picker open after hover click")
	if len(w.lsp.codeActions.items) != 2 {
		t.Fatalf("expected 2 code actions, got %d: %+v", len(w.lsp.codeActions.items), w.lsp.codeActions.items)
	}
	if !w.lsp.codeActions.items[0].IsPreferred || !w.lsp.codeActions.items[0].NeedsResolve() {
		t.Fatalf("first action should be preferred and lazy-resolved, got %+v", w.lsp.codeActions.items[0])
	}

	// Render frame while picker is open: hover card is suppressed so overlays do not stack.
	tt.Frame()

	// Select first action (lazy resolve via codeAction/resolve).
	tt.Key(0, ui.KeyEnter)
	wantResolved := "import { missingFn } from './mod'\n" + original
	drainUntil(func() bool { return tab.st.Buffer.String() == wantResolved }, "resolved quick fix edit")
	w.syncTabDocument(tab)

	// Re-open Quick Fix and choose second action (workspace/executeCommand -> workspace/applyEdit).
	w.requestQuickFix(tab, &lsp.Range{Start: diagStart, End: diagEnd})
	drainUntil(func() bool { return w.lsp.codeActions.open }, "second Quick Fix picker open")
	w.lsp.codeActions.sel = 1
	act := w.lsp.codeActions.items[1]
	w.closeCodeActionPicker(false)
	w.executeCodeAction(tab, act)
	drainUntil(func() bool { return strings.Contains(tab.st.Buffer.String(), "// command applied") }, "workspace/applyEdit from executeCommand")
	w.syncTabDocument(tab)

	// Organize Imports runs single returned source.organizeImports action directly.
	w.runOrganizeImports(tab)
	drainUntil(func() bool { return strings.Contains(tab.st.Buffer.String(), "// organized") }, "organizeImports edit")
}

// runCodeActionFakeLSPServer implements a minimal LSP 3.17 stdio server in a
// test subprocess exercising pull diagnostics (integer code 2304),
// textDocument/codeAction, codeAction/resolve, workspace/executeCommand,
// workspace/applyEdit, and source.organizeImports.
func runCodeActionFakeLSPServer() {
	r := bufio.NewReader(os.Stdin)
	writeMsg := func(v any) {
		body, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(body), body)
	}
	readMsg := func() ([]byte, error) {
		contentLen := 0
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return nil, err
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Content-Length") {
				contentLen, _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
		buf := make([]byte, contentLen)
		_, err := io.ReadFull(r, buf)
		return buf, err
	}

	var docURI string
	nextServerID := 1000
	for {
		raw, err := readMsg()
		if err != nil {
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(raw, &req) != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"capabilities": map[string]any{
						"textDocumentSync":   1,
						"diagnosticProvider": map[string]any{"identifier": "typescript", "interFileDependencies": true},
						"codeActionProvider": map[string]any{"resolveProvider": true},
					},
				},
			})
		case "textDocument/didOpen":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(req.Params, &p)
			docURI = p.TextDocument.URI
		case "textDocument/diagnostic":
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"kind":     "full",
					"resultId": "r1",
					"items": []map[string]any{{
						"range": map[string]any{
							"start": map[string]int{"line": 0, "character": 10},
							"end":   map[string]int{"line": 0, "character": 19},
						},
						"severity": 1,
						"code":     2304,
						"source":   "ts",
						"message":  "Cannot find name 'missingFn'.",
					}},
				},
			})
		case "textDocument/codeAction":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				Context struct {
					Only        []string          `json:"only"`
					Diagnostics []json.RawMessage `json:"diagnostics"`
				} `json:"context"`
			}
			_ = json.Unmarshal(req.Params, &p)
			uri := p.TextDocument.URI
			if uri == "" {
				uri = docURI
			}
			if slices.Contains(p.Context.Only, "source.organizeImports") {
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []map[string]any{{
						"title": "Organize Imports",
						"kind":  "source.organizeImports",
						"edit": map[string]any{
							"changes": map[string]any{
								uri: []map[string]any{{
									"range": map[string]any{
										"start": map[string]int{"line": 0, "character": 0},
										"end":   map[string]int{"line": 0, "character": 0},
									},
									"newText": "// organized\n",
								}},
							},
						},
					}},
				})
				continue
			}
			// Verify integer code 2304 was preserved losslessly in context.diagnostics (tsgo requirement).
			hasInt2304 := false
			for _, d := range p.Context.Diagnostics {
				var diag struct {
					Code json.RawMessage `json:"code"`
				}
				if json.Unmarshal(d, &diag) == nil && string(diag.Code) == "2304" {
					hasInt2304 = true
				}
			}
			if !hasInt2304 {
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": []any{}})
				continue
			}
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": []map[string]any{
					{
						"title":       "Add import from './mod'",
						"kind":        "quickfix",
						"isPreferred": true,
						"data":        map[string]any{"uri": uri},
					},
					{
						"title": "Run server fix command",
						"kind":  "refactor",
						"command": map[string]any{
							"title":     "Run server fix command",
							"command":   "tsgo.applyFix",
							"arguments": []string{uri},
						},
					},
				},
			})
		case "codeAction/resolve":
			var p struct {
				Title string `json:"title"`
				Kind  string `json:"kind"`
				Data  struct {
					URI string `json:"uri"`
				} `json:"data"`
			}
			_ = json.Unmarshal(req.Params, &p)
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"title": p.Title,
					"kind":  p.Kind,
					"edit": map[string]any{
						"changes": map[string]any{
							p.Data.URI: []map[string]any{{
								"range": map[string]any{
									"start": map[string]int{"line": 0, "character": 0},
									"end":   map[string]int{"line": 0, "character": 0},
								},
								"newText": "import { missingFn } from './mod'\n",
							}},
						},
					},
				},
			})
		case "workspace/executeCommand":
			var p struct {
				Arguments []string `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			uri := docURI
			if len(p.Arguments) > 0 {
				uri = p.Arguments[0]
			}
			nextServerID++
			applyID := nextServerID
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      applyID,
				"method":  "workspace/applyEdit",
				"params": map[string]any{
					"label": "Server fix",
					"edit": map[string]any{
						"changes": map[string]any{
							uri: []map[string]any{{
								"range": map[string]any{
									"start": map[string]int{"line": 0, "character": 0},
									"end":   map[string]int{"line": 0, "character": 0},
								},
								"newText": "// command applied\n",
							}},
						},
					},
				},
			})
			// Read client reply to workspace/applyEdit before replying to executeCommand.
			_, _ = readMsg()
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": nil})
		case "shutdown":
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": nil})
		case "exit":
			return
		}
	}
}

func TestOrganizeImportsShortcutsAndEdgeCases(t *testing.T) {
	const helperArg = "organize-imports-fake-lsp-helper"
	if len(os.Args) >= 2 && os.Args[len(os.Args)-2] == helperArg {
		runOrganizeImportsFakeLSPServer(os.Args[len(os.Args)-1])
		os.Exit(0)
	}

	startFake := func(t *testing.T, mode string, preset keymap.Preset, goos string, initial string) (*Workbench, *docTab, func(func() bool, string)) {
		t.Helper()
		w, ws, root := newCodeActionTestWorkbench(t)
		w.goos = goos
		w.set.WorkbenchKeymap = string(preset)
		w.rebuildKeymap()

		filePath := filepath.Join(root, "app.ts")
		if err := os.WriteFile(filePath, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		specs := []lsp.ServerSpec{{
			Name:      "fake-org",
			Command:   []string{exe, "-test.run=^TestOrganizeImportsShortcutsAndEdgeCases$", "--", helperArg, mode},
			Languages: []string{"typescript"},
			FileTypes: map[string]string{".ts": "typescript"},
		}}
		mgr := lsp.NewManager(root, []string{"GORACE=atexit_sleep_ms=0"}, specs)
		mgr.SetWorkspaceFiles(ws)
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = mgr.Shutdown(ctx)
		})

		updates := make(chan func(), 32)
		w.updateFn = func(fn func()) { updates <- fn }
		ready := make(chan struct{}, 1)
		w.lsp.gen = 1
		gen := w.lsp.gen
		w.lsp.mgr = mgr
		w.lsp.specs = specs
		w.lsp.settingsLoaded = true
		mgr.OnStatus(func(statuses []lsp.ServerStatus) {
			for _, st := range statuses {
				if st.State == lsp.Ready {
					select {
					case ready <- struct{}{}:
					default:
					}
				}
			}
		})
		mgr.OnApplyEdit(func(label string, edit lsp.WorkspaceEdit) (bool, string) {
			return w.handleLSPApplyEdit(gen, label, edit)
		})

		tab := makeWorkspaceTextTab(1, ws, filePath, initial)
		saved := initial
		tab.savedText = &saved
		w.attachEditorLSP(tab)
		w.tabs, w.active = []*docTab{tab}, tab.id
		w.lspOpenTab(tab)

		select {
		case <-ready:
		case <-time.After(8 * time.Second):
			t.Fatalf("timed out waiting for fake-org (%s) to become Ready", mode)
		}

		drainUntil := func(cond func() bool, desc string) {
			t.Helper()
			deadline := time.After(8 * time.Second)
			for !cond() {
				select {
				case fn := <-updates:
					fn()
				case <-deadline:
					t.Fatalf("timed out waiting for %s (toasts=%v)", desc, w.toasts)
				}
			}
		}
		return w, tab, drainUntil
	}

	lastToast := func(w *Workbench) string {
		if len(w.toasts) == 0 {
			return ""
		}
		return w.toasts[len(w.toasts)-1].Title
	}

	t.Run("VS Code Shift+Alt+O applies edit, suppresses macOS Option text, preserves undo and dirty state", func(t *testing.T) {
		original := "import b from 'b'\nimport a from 'a'\n"
		w, tab, drainUntil := startFake(t, "edit", keymap.PresetVSCode, "darwin", original)

		if !w.canOrganizeImportsTab(tab) {
			t.Fatal("canOrganizeImportsTab = false, want true")
		}
		// Command palette exposes Organize Imports with its default shortcut.
		cmdItems := w.commandItems(locales.ActionEditorOrganizeImports())
		orgCmdIdx := slices.IndexFunc(cmdItems, func(it omniItem) bool { return it.title == locales.ActionEditorOrganizeImports() })
		if orgCmdIdx < 0 || cmdItems[orgCmdIdx].keys != w.shortcut(actionOrganizeImports).Text || cmdItems[orgCmdIdx].keys == "" {
			t.Fatalf("command palette Organize Imports item = %+v, want shortcut %q", cmdItems, w.shortcut(actionOrganizeImports).Text)
		}
		// Context menu entry is enabled when server supports source.organizeImports.
		entries := w.editorContextMenuEntries(tab)
		orgMenuIdx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Label == locales.ActionEditorOrganizeImports() })
		if orgMenuIdx < 0 || entries[orgMenuIdx].Disabled {
			t.Fatalf("context menu Organize Imports should be enabled; idx=%d", orgMenuIdx)
		}

		// Shift+Alt+O in editorInputFor triggers Organize Imports and suppresses macOS "Ø" text event.
		if !w.editorInputFor(tab, ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Shift | ui.Alt, Key: ui.KeyO, PhysicalKey: ui.KeyO}) {
			t.Fatal("expected Shift+Alt+O to be handled in editorInputFor")
		}
		if !w.editorInputFor(tab, ui.InputEvent{Kind: ui.InputText, Text: "Ø"}) {
			t.Fatal("expected companion InputText(\"Ø\") to be suppressed after Shift+Alt+O")
		}
		want := "import a from 'a'\nimport b from 'b'\n"
		drainUntil(func() bool { return tab.st.Buffer.String() == want }, "organizeImports edit applied")
		if !tab.dirty() {
			t.Fatal("tab should be dirty after Organize Imports edit")
		}
		if !tab.st.Buffer.Undo() || tab.st.Buffer.String() != original || tab.st.Buffer.CanUndo() {
			t.Fatalf("single Undo should restore original text; got %q, CanUndo=%v", tab.st.Buffer.String(), tab.st.Buffer.CanUndo())
		}
		if tab.dirty() {
			t.Fatal("tab should be clean after undoing back to savedText")
		}
	})

	t.Run("JetBrains Ctrl+Alt+O triggers Organize Imports command -> applyEdit", func(t *testing.T) {
		original := "import b from 'b'\nimport a from 'a'\n"
		w, tab, drainUntil := startFake(t, "command", keymap.PresetJetBrains, "linux", original)

		if !w.editorInputFor(tab, ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Ctrl | ui.Alt, Key: ui.KeyO, PhysicalKey: ui.KeyO}) {
			t.Fatal("expected Ctrl+Alt+O to be handled in editorInputFor for JetBrains preset")
		}
		want := "import a from 'a'\nimport b from 'b'\n"
		drainUntil(func() bool { return tab.st.Buffer.String() == want }, "organizeImports command applyEdit")
	})

	t.Run("lazy resolve returning empty edit shows Organize Imports no-op toast", func(t *testing.T) {
		original := "import a from 'a'\n"
		w, tab, drainUntil := startFake(t, "lazy-empty", keymap.PresetVSCode, "linux", original)

		w.runOrganizeImports(tab)
		drainUntil(func() bool { return lastToast(w) == locales.LspCodeActionOrganizeImportsNone() }, "lazy-empty no-op toast")
		if tab.st.Buffer.String() != original || tab.dirty() {
			t.Fatalf("buffer unexpectedly modified: %q dirty=%v", tab.st.Buffer.String(), tab.dirty())
		}
	})

	t.Run("multiple organizeImports actions open picker with Organize Imports title", func(t *testing.T) {
		original := "import b from 'b'\nimport a from 'a'\n"
		w, tab, drainUntil := startFake(t, "multiple", keymap.PresetVSCode, "darwin", original)

		w.runOrganizeImports(tab)
		drainUntil(func() bool { return w.lsp.codeActions.open }, "multiple organizeImports picker")
		if w.lsp.codeActions.title != locales.ActionEditorOrganizeImports() {
			t.Fatalf("picker title = %q, want %q", w.lsp.codeActions.title, locales.ActionEditorOrganizeImports())
		}
		if len(w.lsp.codeActions.items) != 2 {
			t.Fatalf("picker items = %d, want 2", len(w.lsp.codeActions.items))
		}
	})

	t.Run("server ignoring only filter does not apply unrelated quickfix", func(t *testing.T) {
		original := "const x = 1\n"
		w, tab, drainUntil := startFake(t, "unrelated-only", keymap.PresetVSCode, "darwin", original)

		w.runOrganizeImports(tab)
		drainUntil(func() bool { return lastToast(w) == locales.LspCodeActionOrganizeImportsNone() }, "filtered-out no-op toast")
		if tab.st.Buffer.String() != original || tab.dirty() {
			t.Fatalf("unrelated quickfix mutated buffer: %q dirty=%v", tab.st.Buffer.String(), tab.dirty())
		}
	})

	t.Run("server advertising only quickfix reports Organize Imports unsupported", func(t *testing.T) {
		original := "const x = 1\n"
		w, tab, _ := startFake(t, "quickfix-only", keymap.PresetVSCode, "darwin", original)

		if !w.canQuickFixTab(tab) {
			t.Fatal("canQuickFixTab = false, want true")
		}
		if w.canOrganizeImportsTab(tab) {
			t.Fatal("canOrganizeImportsTab = true, want false when server only advertises quickfix")
		}
		entries := w.editorContextMenuEntries(tab)
		orgMenuIdx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Label == locales.ActionEditorOrganizeImports() })
		if orgMenuIdx < 0 || !entries[orgMenuIdx].Disabled {
			t.Fatalf("context menu Organize Imports should be disabled for quickfix-only server; idx=%d", orgMenuIdx)
		}
		w.runOrganizeImports(tab)
		if got := lastToast(w); got != locales.LspCodeActionOrganizeImportsUnsupported() {
			t.Fatalf("toast = %q, want %q", got, locales.LspCodeActionOrganizeImportsUnsupported())
		}
	})

	t.Run("server without codeActionProvider reports code actions unsupported", func(t *testing.T) {
		original := "const x = 1\n"
		w, tab, _ := startFake(t, "no-code-action", keymap.PresetVSCode, "darwin", original)

		if w.canOrganizeImportsTab(tab) {
			t.Fatal("canOrganizeImportsTab = true, want false")
		}
		w.runOrganizeImports(tab)
		if got := lastToast(w); got != locales.LspCodeActionUnsupported() {
			t.Fatalf("toast = %q, want %q", got, locales.LspCodeActionUnsupported())
		}
	})

	t.Run("nil, untitled, read-only, and missing LSP tabs show user-visible toasts", func(t *testing.T) {
		w, ws, root := newCodeActionTestWorkbench(t)
		w.runOrganizeImports(nil)
		if got := lastToast(w); got != locales.FormatErrorNoFile() {
			t.Fatalf("nil tab toast = %q, want %q", got, locales.FormatErrorNoFile())
		}

		untitled := makeEditorTab(1, "", "const a = 1\n")
		w.tabs = []*docTab{untitled}
		w.runOrganizeImports(untitled)
		if got := lastToast(w); got != locales.FormatErrorNoFile() {
			t.Fatalf("untitled tab toast = %q, want %q", got, locales.FormatErrorNoFile())
		}

		roTab := makeWorkspaceTextTab(2, ws, filepath.Join(root, "ro.ts"), "const a = 1\n")
		roTab.st.ReadOnly = true
		w.tabs = []*docTab{roTab}
		w.runOrganizeImports(roTab)
		if got := lastToast(w); got != locales.LspCodeActionReadOnly() {
			t.Fatalf("read-only tab toast = %q, want %q", got, locales.LspCodeActionReadOnly())
		}

		noLSPTab := makeWorkspaceTextTab(3, ws, filepath.Join(root, "plain.ts"), "const a = 1\n")
		w.tabs = []*docTab{noLSPTab}
		w.runOrganizeImports(noLSPTab)
		if got := lastToast(w); got != locales.LspCodeActionUnavailable() {
			t.Fatalf("missing LSP tab toast = %q, want %q", got, locales.LspCodeActionUnavailable())
		}
	})
}

func runOrganizeImportsFakeLSPServer(mode string) {
	r := bufio.NewReader(os.Stdin)
	writeMsg := func(v any) {
		body, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(body), body)
	}
	readMsg := func() ([]byte, error) {
		contentLen := 0
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return nil, err
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Content-Length") {
				contentLen, _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
		buf := make([]byte, contentLen)
		_, err := io.ReadFull(r, buf)
		return buf, err
	}

	var docURI string
	nextServerID := 2000
	for {
		raw, err := readMsg()
		if err != nil {
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(raw, &req) != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			caps := map[string]any{"textDocumentSync": 1}
			switch mode {
			case "no-code-action":
				caps["codeActionProvider"] = false
			case "quickfix-only":
				caps["codeActionProvider"] = map[string]any{"codeActionKinds": []string{"quickfix"}}
			case "lazy-empty":
				caps["codeActionProvider"] = map[string]any{
					"codeActionKinds": []string{"source.organizeImports"},
					"resolveProvider": true,
				}
			default:
				caps["codeActionProvider"] = map[string]any{
					"codeActionKinds": []string{"quickfix", "source.organizeImports"},
					"resolveProvider": true,
				}
			}
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"capabilities": caps}})
		case "textDocument/didOpen":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(req.Params, &p)
			docURI = p.TextDocument.URI
		case "textDocument/codeAction":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(req.Params, &p)
			uri := p.TextDocument.URI
			if uri == "" {
				uri = docURI
			}
			switch mode {
			case "edit":
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []map[string]any{{
						"title": "Organize Imports",
						"kind":  "source.organizeImports",
						"edit": map[string]any{
							"changes": map[string]any{
								uri: []map[string]any{{
									"range": map[string]any{
										"start": map[string]int{"line": 0, "character": 0},
										"end":   map[string]int{"line": 2, "character": 0},
									},
									"newText": "import a from 'a'\nimport b from 'b'\n",
								}},
							},
						},
					}},
				})
			case "command":
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []map[string]any{{
						"title": "Organize Imports",
						"kind":  "source.organizeImports",
						"command": map[string]any{
							"title":     "Organize Imports",
							"command":   "ts.organizeImports",
							"arguments": []string{uri},
						},
					}},
				})
			case "lazy-empty":
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []map[string]any{{
						"title": "Organize Imports",
						"kind":  "source.organizeImports",
						"data":  map[string]any{"uri": uri},
					}},
				})
			case "multiple":
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []map[string]any{
						{"title": "Organize Imports (Ruff)", "kind": "source.organizeImports.ruff", "isPreferred": true, "data": map[string]any{"uri": uri}},
						{"title": "Organize Imports (Pyright)", "kind": "source.organizeImports", "data": map[string]any{"uri": uri}},
					},
				})
			case "unrelated-only":
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": []map[string]any{{
						"title": "Unrelated Quick Fix",
						"kind":  "quickfix",
						"edit": map[string]any{
							"changes": map[string]any{
								uri: []map[string]any{{
									"range": map[string]any{
										"start": map[string]int{"line": 0, "character": 0},
										"end":   map[string]int{"line": 0, "character": 5},
									},
									"newText": "let",
								}},
							},
						},
					}},
				})
			default:
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": []any{}})
			}
		case "codeAction/resolve":
			var p struct {
				Title string `json:"title"`
				Kind  string `json:"kind"`
			}
			_ = json.Unmarshal(req.Params, &p)
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"title": p.Title,
					"kind":  p.Kind,
					"edit":  map[string]any{},
				},
			})
		case "workspace/executeCommand":
			var p struct {
				Arguments []string `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			uri := docURI
			if len(p.Arguments) > 0 {
				uri = p.Arguments[0]
			}
			nextServerID++
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      nextServerID,
				"method":  "workspace/applyEdit",
				"params": map[string]any{
					"label": "Organize Imports",
					"edit": map[string]any{
						"changes": map[string]any{
							uri: []map[string]any{{
								"range": map[string]any{
									"start": map[string]int{"line": 0, "character": 0},
									"end":   map[string]int{"line": 2, "character": 0},
								},
								"newText": "import a from 'a'\nimport b from 'b'\n",
							}},
						},
					},
				},
			})
			_, _ = readMsg()
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": nil})
		case "shutdown":
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": nil})
		case "exit":
			return
		}
	}
}
