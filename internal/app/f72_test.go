package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
)

func makeEditorTab(id int, path, text string) *docTab {
	buf := editor.NewBuffer(text)
	buf.SetLanguage(editor.LanguageFor(path))
	return &docTab{
		id:       id,
		path:     path,
		kind:     kindText,
		st:       &editor.State{Buffer: buf},
		enc:      document.UTF8,
		eol:      document.LF,
		savedEnc: document.UTF8,
		savedEOL: document.LF,
	}
}

func TestMarkdownTaskToggle(t *testing.T) {
	src := strings.Join([]string{
		"# Todo",
		"- [ ] First item",
		"  * [x] Nested done",
		"> 1. [X] Quoted ordered",
		"- Plain bullet [ ] not task",
	}, "\n")

	got, ok := toggleMarkdownTask(src, 2, true)
	if !ok || !strings.Contains(got, "- [x] First item") {
		t.Fatalf("toggle line 2 failed: ok=%v got=%q", ok, got)
	}
	got, ok = toggleMarkdownTask(got, 3, false)
	if !ok || !strings.Contains(got, "  * [ ] Nested done") {
		t.Fatalf("toggle line 3 failed: ok=%v got=%q", ok, got)
	}
	got, ok = toggleMarkdownTask(got, 4, false)
	if !ok || !strings.Contains(got, "> 1. [ ] Quoted ordered") {
		t.Fatalf("toggle line 4 failed: ok=%v got=%q", ok, got)
	}
	if _, ok := toggleMarkdownTask(src, 5, true); ok {
		t.Fatal("non-task bullet should not match checkbox")
	}
	if _, ok := toggleMarkdownTask(src, 99, true); ok {
		t.Fatal("out-of-range line should return false")
	}

	w := New(Options{})
	tab := makeEditorTab(1, "/tmp/demo.md", "- [ ] Ship F7-2\n")
	tab.preview = true
	w.applyMarkdownTask(tab, 1, true)
	if tab.st.Buffer.String() != "- [x] Ship F7-2\n" {
		t.Fatalf("buffer = %q; want checked task", tab.st.Buffer.String())
	}
	if tab.preview {
		t.Error("toggling a task should pin preview tab")
	}
	tab.st.ReadOnly = true
	w.applyMarkdownTask(tab, 1, false)
	if tab.st.Buffer.String() != "- [x] Ship F7-2\n" {
		t.Error("read-only buffer should not be modified by task toggle")
	}
}

func TestMarkdownEligibilityModesAndCommands(t *testing.T) {
	w := New(Options{})
	mdTab := makeEditorTab(1, "/tmp/README.md", "# Hi\n")
	txtTab := makeEditorTab(2, "/tmp/notes.txt", "# Plain\n")
	w.tabs = []*docTab{mdTab, txtTab}
	w.active = mdTab.id

	if !isMarkdownTab(mdTab) {
		t.Fatal("README.md should support Markdown preview")
	}
	if isMarkdownTab(txtTab) {
		t.Fatal("notes.txt should not support Markdown preview by default")
	}

	w.toggleMarkdownSplit(mdTab)
	if mdTab.mdMode != mdModeSplit {
		t.Fatalf("mdMode = %v; want mdModeSplit", mdTab.mdMode)
	}
	w.toggleMarkdownPreview(mdTab)
	if mdTab.mdMode != mdModePreview {
		t.Fatalf("mdMode = %v; want mdModePreview", mdTab.mdMode)
	}
	w.toggleMarkdownPreview(mdTab)
	if mdTab.mdMode != mdModeEdit {
		t.Fatalf("mdMode = %v; want mdModeEdit", mdTab.mdMode)
	}

	// Manually switching a plain text file to Markdown enables preview.
	mdLang := editor.LanguageFor("doc.md")
	if mdLang == nil {
		t.Fatal("expected built-in Markdown language")
	}
	w.setTabLanguage(txtTab, mdLang)
	if !isMarkdownTab(txtTab) {
		t.Fatal("tab switched to Markdown language should support preview")
	}
	w.setMarkdownMode(txtTab, mdModePreview)
	if txtTab.mdMode != mdModePreview {
		t.Fatal("expected mdModePreview on Markdown-overridden tab")
	}
	w.setTabLanguage(txtTab, nil)
	if isMarkdownTab(txtTab) || txtTab.mdMode != mdModeEdit {
		t.Fatalf("switching back to plain text should disable preview and reset mode, got mode=%v", txtTab.mdMode)
	}

	// Omnibar commands include the 3 Markdown commands when a Markdown tab is active.
	w.active = mdTab.id
	cmds := w.omniCommands()
	mdCmdCount := 0
	for _, cmd := range cmds {
		if strings.Contains(cmd.name, "Markdown") {
			mdCmdCount++
		}
	}
	if mdCmdCount < 3 {
		t.Fatalf("expected at least 3 Markdown omnibar commands, got %d", mdCmdCount)
	}

	// Theme token helper builds distinct light/dark themes without nil code colors.
	light := theme.Markdown(&theme.Light, 0, "")
	dark := theme.Markdown(&theme.Dark, 15, "monospace")
	if light.CodeColors == nil || dark.CodeColors == nil || light.Text == dark.Text {
		t.Fatal("theme.Markdown must produce valid light and dark palettes")
	}
}

func TestMarkdownScrollSyncTarget(t *testing.T) {
	if got := syncScrollTarget(0, 100, 500); got != 0 {
		t.Errorf("ratio 0 = %v; want 0", got)
	}
	if got := syncScrollTarget(50, 100, 500); got != 250 {
		t.Errorf("ratio 0.5 = %v; want 250", got)
	}
	if got := syncScrollTarget(200, 100, 500); got != 500 {
		t.Errorf("clamped high = %v; want 500", got)
	}
	if got := syncScrollTarget(-20, 100, 500); got != 0 {
		t.Errorf("clamped low = %v; want 0", got)
	}
	if got := syncScrollTarget(50, 0, 500); got != 0 {
		t.Errorf("zero editorMax = %v; want 0", got)
	}
}

func TestStatusBarIndentAndConvert(t *testing.T) {
	w := New(Options{})
	w.set.EditorDetectIndent = false
	w.set.EditorInsertSpaces = true
	w.set.EditorTabSize = 4

	tab := makeEditorTab(1, "/tmp/main.go", "func f() {\n\tif true {\n\t\tprintln(1)\n\t}\n}\n")
	tab.indent = document.Indent{Tabs: true, Size: 4}
	w.setTabIndent(tab, true, 4)
	size, style := w.indentOf(tab)
	if size != 4 || style != editor.IndentTabs {
		t.Fatalf("indentOf = (%d, %v); want (4, Tabs)", size, style)
	}

	w.setTabIndent(tab, true, 2)
	if size, style = w.indentOf(tab); size != 2 || style != editor.IndentTabs {
		t.Fatalf("after size override: indentOf = (%d, %v); want (2, Tabs)", size, style)
	}

	w.convertTabIndent(tab, false)
	wantSpaces := "func f() {\n  if true {\n    println(1)\n  }\n}\n"
	if got := tab.st.Buffer.String(); got != wantSpaces {
		t.Fatalf("convert to spaces = %q; want %q", got, wantSpaces)
	}
	if size, style = w.indentOf(tab); size != 2 || style != editor.IndentSpaces {
		t.Fatalf("after convert to spaces: indentOf = (%d, %v); want (2, Spaces)", size, style)
	}
	if !tab.st.Buffer.CanUndo() {
		t.Error("indent conversion should be undoable")
	}

	w.convertTabIndent(tab, true)
	wantTabs := "func f() {\n\tif true {\n\t\tprintln(1)\n\t}\n}\n"
	if got := tab.st.Buffer.String(); got != wantTabs {
		t.Fatalf("convert to tabs = %q; want %q", got, wantTabs)
	}

	entries := w.statusIndentMenuEntries(tab)
	if len(entries) != 6 || len(entries[2].Sub) != 3 {
		t.Fatalf("unexpected indent menu shape: len=%d sub=%d", len(entries), len(entries[2].Sub))
	}
}

func TestStatusBarEOLEncodingAndLanguage(t *testing.T) {
	w := New(Options{})
	tab := makeEditorTab(1, "/tmp/sample.txt", "a\nb\n")
	w.tabs = []*docTab{tab}
	w.active = tab.id

	if tab.dirty() {
		t.Fatal("fresh tab should be clean")
	}
	w.setTabEOL(tab, document.CRLF)
	if tab.eol != document.CRLF || !tab.dirty() {
		t.Fatalf("expected CRLF and dirty tab, got eol=%v dirty=%v", tab.eol, tab.dirty())
	}
	// Switching back to original disk EOL clears metadata dirty flag.
	w.setTabEOL(tab, document.LF)
	if tab.eol != document.LF || tab.dirty() {
		t.Fatalf("reverting EOL should restore clean state, got eol=%v dirty=%v", tab.eol, tab.dirty())
	}

	// Dirty tab prompts before reopening with another encoding.
	w.setTabEOL(tab, document.CRLF)
	w.requestReopenWithEncoding(tab, document.GBK)
	if w.ask == nil || !w.ask.danger || w.ask.do == nil {
		t.Fatalf("expected danger confirmation dialog before reopening dirty tab, got %+v", w.ask)
	}
	w.ask = nil

	// Encoding menu exposes both Reopen and Save submenus with all document.Encodings().
	encEntries := w.statusEncodingMenuEntries(tab)
	wantEncs := len(document.Encodings())
	if len(encEntries) != 2 || len(encEntries[0].Sub) != wantEncs || len(encEntries[1].Sub) != wantEncs {
		t.Fatalf("unexpected encoding menu structure: %+v", encEntries)
	}

	// Language menu is searchable and includes Plain Text + sorted built-in languages.
	langEntries := w.statusLanguageMenuEntries(tab)
	searchPtr, _, rest := extractMenuSearch(langEntries)
	if searchPtr != &w.statusLangSearch {
		t.Fatal("language menu missing search input")
	}
	filtered := filterMenuEntries(rest, "markdown")
	if len(filtered) == 0 || filtered[0].Label != "Markdown" {
		t.Fatalf("language filter('markdown') = %+v; want Markdown", filtered)
	}
	filtered[0].Do()
	if got := tab.st.Buffer.Language(); got == nil || got.Name != "Markdown" {
		t.Fatalf("language after selection = %v; want Markdown", got)
	}
}

func TestTabOverflowMenuAndWrapSetting(t *testing.T) {
	if got := clampTabScrollX(-10, 120); got != 0 {
		t.Errorf("clampTabScrollX(-10, 120) = %v; want 0", got)
	}
	if got := clampTabScrollX(80, 120); got != 80 {
		t.Errorf("clampTabScrollX(80, 120) = %v; want 80", got)
	}
	if got := clampTabScrollX(200, 120); got != 120 {
		t.Errorf("clampTabScrollX(200, 120) = %v; want 120", got)
	}
	if got := clampTabScrollX(50, 0); got != 0 {
		t.Errorf("clampTabScrollX(50, 0) = %v; want 0", got)
	}

	w := New(Options{})
	t1 := makeEditorTab(1, "/tmp/proj/README.md", "# Hello\n")
	t2 := makeEditorTab(2, "/tmp/proj/cmd/main.go", "package main\n")
	t2.st.Buffer.Edit(textEdit("package main\n", "package main // edited\n"))
	w.tabs = []*docTab{t1, t2}
	w.active = t1.id

	// Markdown tab context menu starts with the submenu of the 3 preview modes.
	ctxEntries := w.tabContextMenuEntries(t1.id)
	if len(ctxEntries) < 2 || len(ctxEntries[0].Sub) != 3 || !ctxEntries[0].Sub[2].Checked || !ctxEntries[1].Sep {
		t.Fatalf("expected the Markdown preview submenu + separator at start of context menu, got %+v", ctxEntries[:min(2, len(ctxEntries))])
	}

	// Overflow dropdown lists all tabs, marks dirty/active, and activates + reveals on click.
	overflow := w.tabOverflowMenuEntries()
	searchPtr, _, rest := extractMenuSearch(overflow)
	if searchPtr != &w.tabOverflowSearch {
		t.Fatal("overflow menu missing search input")
	}
	filtered := filterMenuEntries(rest, "main.go")
	if len(filtered) != 1 || filtered[0].Label != "main.go" || filtered[0].Note == "" {
		t.Fatalf("overflow filter('main.go') = %+v", filtered)
	}
	filtered[0].Do()
	if w.active != t2.id || w.tabRevealID != t2.id {
		t.Fatalf("after choosing tab from overflow: active=%d reveal=%d; want %d", w.active, w.tabRevealID, t2.id)
	}

	// workbench.tabsWrap setting is wired to Appearance category and boolSetting.
	s := settings.Defaults()
	if categoryOf("workbench.tabsWrap") != catAppearance {
		t.Fatal("workbench.tabsWrap must be in catAppearance")
	}
	if ptr := boolSetting(&s, "workbench.tabsWrap"); ptr != &s.WorkbenchTabsWrap {
		t.Fatal("boolSetting missing workbench.tabsWrap")
	}
}
