package app

import (
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestFileErrorCountFollowsDiagnosticsAndUndo(t *testing.T) {
	tab := makeEditorTab(1, filepath.Join(t.TempDir(), "main.go"), "package main\n")
	w := setupSplitWorkbench(tab)
	t.Cleanup(w.shutdown)
	tab.st.Buffer.Set("package\n")
	broken := lspVersion(tab.st.Buffer.Version())
	diagnostics := []lsp.Diagnostic{
		{Severity: 1, Message: "missing package name"},
		{Severity: 1, Message: "bad package declaration"},
		{Severity: 2, Message: "warning"},
		{Severity: 3, Message: "info"},
		{Severity: 4, Message: "hint"},
	}
	w.onDiagnostics(tab.path, broken, diagnostics)
	if got := w.fileErrorCount(tab.path); got != 2 || w.problems.warnings != 1 || w.problemCount() != 5 {
		t.Fatalf("file errors = %d, warnings = %d, total = %d", got, w.problems.warnings, w.problemCount())
	}
	if !tab.st.Buffer.Undo() {
		t.Fatal("undo failed")
	}
	clean := lspVersion(tab.st.Buffer.Version())
	w.onDiagnostics(tab.path, clean, diagnostics[2:])
	w.onDiagnostics(tab.path, broken, diagnostics)
	if w.fileErrorCount(tab.path) != 0 || w.problemCount() != 3 {
		t.Fatal("warnings or a stale result restored the error indicator")
	}
	w.toggleProblemFile(tab.path)
	w.onDiagnostics(tab.path, clean, nil)
	if w.problemCount() != 0 || len(w.problems.collapsed) != 0 || len(w.problems.index) != 0 {
		t.Fatal("empty diagnostic update retained file state")
	}
}

func TestFileErrorCountRespectsPathStyle(t *testing.T) {
	w := newTestWorkbench(t, "")
	errList := []lsp.Diagnostic{{Severity: 1, Message: "broken"}}
	w.onDiagnostics("/workspace/App.go", 0, errList)
	if w.fileErrorCount("/workspace/nested/../App.go") != 1 {
		t.Fatal("local lookup did not clean the path")
	}
	if (w.fileErrorCount("/workspace/app.go") == 0) != w.pathStyle().CaseSensitive() {
		t.Fatal("local lookup ignored filesystem case semantics")
	}
	w.clearAllProblems()
	w.remote.authority = "dev-box"
	w.onDiagnostics("/workspace/App.go", 0, errList)
	w.onDiagnostics("/workspace/app.go", 0, []lsp.Diagnostic{{Severity: 2}})
	w.onDiagnostics(`/workspace/dir\App.go`, 0, errList)
	if w.fileErrorCount("/workspace/./App.go") != 1 || w.fileErrorCount("/workspace/app.go") != 0 ||
		w.fileErrorCount("/workspace/dir/App.go") != 0 || w.fileErrorCount(`/workspace/dir\App.go`) != 1 {
		t.Fatalf("remote path normalization mixed files: %+v", w.problems.index)
	}
	w.clearFileProblems("/workspace/./App.go")
	if w.fileErrorCount("/workspace/App.go") != 0 || w.problems.errors != 1 || w.problems.warnings != 1 {
		t.Fatalf("clearing a remote file affected its neighbors: %+v", w.problems)
	}
}

func TestFileErrorsClearedOnMoveAndRemoval(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{
		"src/a.go": "package a", "src/b.go": "package b", "src2/c.go": "package c",
	})
	old, next := filepath.Join(root, "src"), filepath.Join(root, "renamed")
	a, b, c := filepath.Join(old, "a.go"), filepath.Join(old, "b.go"), filepath.Join(root, "src2", "c.go")
	tab := w.openFile(a, false)
	for _, path := range []string{a, b, c} {
		w.onDiagnostics(path, 0, []lsp.Diagnostic{{Severity: 1, Message: "error"}})
	}
	if err := w.ws.Rename(old, next); err != nil {
		t.Fatal(err)
	}
	w.moved(old, next)
	if tab.path != filepath.Join(next, "a.go") || len(tab.st.Diagnostics()) != 0 ||
		w.fileErrorCount(a) != 0 || w.fileErrorCount(b) != 0 || w.fileErrorCount(tab.path) != 0 || w.fileErrorCount(c) != 1 {
		t.Fatalf("directory move did not isolate old diagnostics: %+v", w.problems.index)
	}
	w.applyChanges([]workspace.Change{{Op: workspace.Renamed, OldPath: c, Path: c + ".bak"}})
	if w.fileErrorCount(c) != 0 {
		t.Fatal("external rename left an unopened file's error behind")
	}
	w.onDiagnostics(c, 0, []lsp.Diagnostic{{Severity: 1}})
	w.applyChanges([]workspace.Change{{Op: workspace.Removed, Path: c}})
	if w.problemCount() != 0 {
		t.Fatal("removed file retained diagnostics")
	}
}

func TestFileErrorCountClearsOnlyOwningServer(t *testing.T) {
	dir := t.TempDir()
	goTab := makeEditorTab(1, filepath.Join(dir, "a.go"), "package a")
	pyTab := makeEditorTab(2, filepath.Join(dir, "b.py"), "pass")
	goTab.lspLang, pyTab.lspLang = "go", "python"
	w := setupSplitWorkbench(goTab, pyTab)
	t.Cleanup(w.shutdown)
	server := func(name, lang string, state lsp.State) lsp.ServerStatus {
		return lsp.ServerStatus{Name: name, Languages: []string{lang}, State: state}
	}
	primary := server("primary", "go", lsp.Ready)
	other := server("other", "python", lsp.Ready)
	w.onLSPStatus([]lsp.ServerStatus{primary, server("secondary", "go", lsp.Ready), other})
	for _, tab := range w.tabs {
		w.onDiagnostics(tab.path, 1, []lsp.Diagnostic{{Severity: 1, Message: "error"}})
	}
	secondary := server("secondary", "go", lsp.Stopped)
	w.onLSPStatus([]lsp.ServerStatus{primary, secondary, other})
	if w.problems.errors != 2 || len(goTab.st.Diagnostics()) != 1 {
		t.Fatal("stopping an overlapping server cleared another provider's diagnostics")
	}
	primary.State = lsp.Starting
	w.onLSPStatus([]lsp.ServerStatus{primary, secondary, other})
	if w.fileErrorCount(goTab.path) != 0 || len(goTab.st.Diagnostics()) != 0 ||
		w.fileErrorCount(pyTab.path) != 1 || len(pyTab.st.Diagnostics()) != 1 {
		t.Fatalf("restart cleared the wrong files: %+v", w.problems.index)
	}
	w.stopLSP()
	if len(w.problems.index) != 0 || w.fileErrorCount(pyTab.path) != 0 || len(pyTab.st.Diagnostics()) != 0 {
		t.Fatal("stopped services left diagnostics behind")
	}
}
