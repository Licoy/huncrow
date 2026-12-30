package app

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/outline"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestStructureLineAnchorParsing(t *testing.T) {
	anchor := formatMarkdownLineAnchor(42)
	if !strings.HasPrefix(anchor, mdLineAnchorPrefix) {
		t.Fatalf("formatMarkdownLineAnchor(42) = %q, want prefix %q", anchor, mdLineAnchorPrefix)
	}
	if line, ok := parseMarkdownLineAnchor(anchor); !ok || line != 42 {
		t.Fatalf("parseMarkdownLineAnchor(%q) = (%d, %v), want (42, true)", anchor, line, ok)
	}
	for _, bad := range []string{"", "#foo", "foo-1", "line:5", mdLineAnchorPrefix, mdLineAnchorPrefix + "0", mdLineAnchorPrefix + "-3", mdLineAnchorPrefix + "abc"} {
		if line, ok := parseMarkdownLineAnchor(bad); ok || line != 0 {
			t.Errorf("parseMarkdownLineAnchor(%q) = (%d, %v), want (0, false)", bad, line, ok)
		}
	}
}

func TestStructureResolveMarkdownAnchorBlock(t *testing.T) {
	src := strings.Join([]string{
		"---",
		"title: Demo",
		"---",
		"",
		"# Foo",
		"",
		"Paragraph",
		"",
		"> ### Quoted",
		"",
		"# Foo",
		"",
		"Setext",
		"======",
		"",
		"# Foo",
	}, "\n")
	doc := parser.Parse(src)
	w := New(Options{})
	tab := makeEditorTab(1, filepath.Join(t.TempDir(), "guide.md"), src)
	w.tabs = []*docTab{tab}

	// Internal line anchors must resolve to exact heading blocks, including
	// quoted, setext, and duplicate headings after front matter.
	for _, tc := range []struct {
		name string
		line int
		want string
	}{
		{"first foo", 5, "Foo"},
		{"quoted", 9, "Quoted"},
		{"second foo", 11, "Foo"},
		{"setext", 13, "Setext"},
		{"third foo", 16, "Foo"},
	} {
		idx := w.resolveMarkdownAnchorBlock(tab, doc, formatMarkdownLineAnchor(tc.line))
		if idx <= 0 || idx >= doc.Len() {
			t.Fatalf("%s (line %d): got invalid block index %d", tc.name, tc.line, idx)
		}
		if b := doc.Block(idx); b.Kind != parser.Heading {
			t.Fatalf("%s (line %d): block %d kind = %v, want Heading", tc.name, tc.line, idx, b.Kind)
		}
		if got := parser.PlainText(doc.Inlines(idx)); got != tc.want {
			t.Errorf("%s (line %d): heading text = %q, want %q", tc.name, tc.line, got, tc.want)
		}
	}

	if got := findHeadingBlockAtLine(doc, 7); got != -1 {
		t.Errorf("non-heading line 7 resolved to block %d, want -1", got)
	}
	if got := findHeadingBlockAtLine(doc, 999); got != -1 {
		t.Errorf("out-of-range line 999 resolved to block %d, want -1", got)
	}

	// Deduplicated slug resolution must work both before and after the tab's
	// structure cache is populated.
	firstIdx := findHeadingBlockAtLine(doc, 5)
	secondIdx := findHeadingBlockAtLine(doc, 11)
	thirdIdx := findHeadingBlockAtLine(doc, 16)
	if firstIdx == secondIdx || secondIdx == thirdIdx {
		t.Fatalf("duplicate headings did not yield distinct block indices: %d, %d, %d", firstIdx, secondIdx, thirdIdx)
	}
	for _, pass := range []string{"uncached", "cached"} {
		if pass == "cached" {
			_ = w.tabStructure(tab)
		}
		if got := w.resolveMarkdownAnchorBlock(tab, doc, "foo-1"); got != secondIdx {
			t.Errorf("%s: resolve #foo-1 = %d, want %d", pass, got, secondIdx)
		}
		if got := w.resolveMarkdownAnchorBlock(tab, doc, "FOO-2"); got != thirdIdx {
			t.Errorf("%s: resolve #FOO-2 = %d, want %d", pass, got, thirdIdx)
		}
		if got := w.resolveMarkdownAnchorBlock(tab, doc, "no-such-heading"); got != -1 {
			t.Errorf("%s: resolve unknown slug = %d, want -1", pass, got)
		}
	}
}

func TestStructureCacheAndInvalidation(t *testing.T) {
	w := New(Options{})
	mdTab := makeEditorTab(1, filepath.Join(t.TempDir(), "notes.md"), "# First\n## Child\n")
	goTab := makeEditorTab(2, filepath.Join(t.TempDir(), "main.go"), "package main\nfunc main() {}\n")
	w.tabs = []*docTab{mdTab, goTab}
	w.active = mdTab.id

	// Markdown tab computes headings and refreshes when buffer version changes.
	snap := w.tabStructure(mdTab)
	if snap.Source != structureSourceMarkdown || snap.Status != structureReady || len(snap.Symbols) != 1 || snap.Symbols[0].Name != "First" {
		t.Fatalf("initial markdown snapshot = %+v", snap)
	}
	ver0 := snap.Version
	mdTab.st.Buffer.Edit(editor.Edit{Start: mdTab.st.Buffer.Len(), End: mdTab.st.Buffer.Len(), Text: "\n# Second\n"})
	snap = w.tabStructure(mdTab)
	if snap.Version == ver0 || len(snap.Symbols) != 2 || snap.Symbols[1].Name != "Second" {
		t.Fatalf("updated markdown snapshot = %+v", snap)
	}

	// Stale generation and stale buffer version results are discarded.
	mdTab.structure.gen = 5
	w.applyMarkdownStructureResult(mdTab, w.wsGen, 4, snap.Version, nil)
	if len(mdTab.structure.symbols) != 2 {
		t.Fatal("stale generation overwrote markdown cache")
	}
	w.applyMarkdownStructureResult(mdTab, w.wsGen, 5, snap.Version+99, nil)
	if len(mdTab.structure.symbols) != 2 {
		t.Fatal("stale buffer version overwrote markdown cache")
	}

	// Non-Markdown tab without LSP reports structureNoLSP.
	goSnap := w.tabStructure(goTab)
	if goSnap.Source != structureSourceLSP || goSnap.Status != structureNoLSP {
		t.Fatalf("go snapshot without LSP = %+v, want Source=LSP Status=structureNoLSP", goSnap)
	}

	// Simulate LSP document symbol responses, retries, ErrUnsupported, and invalidation.
	goTab.structure.reqSource = structureSourceLSP
	goTab.structure.source = structureSourceLSP
	goTab.structure.gen = 10
	goVer := goTab.st.Buffer.Version()
	goText := goTab.st.Buffer.String()

	// Text mismatch retries are capped at maxStructureTextRetries.
	for i := range maxStructureTextRetries {
		w.applyLSPStructureResult(goTab, w.wsGen, w.lsp.gen, 0, 10, goVer, nil, "outdated text", nil)
		if goTab.structure.textRetries != i+1 || goTab.structure.exhausted {
			t.Fatalf("retry %d: textRetries=%d exhausted=%v", i+1, goTab.structure.textRetries, goTab.structure.exhausted)
		}
	}
	w.applyLSPStructureResult(goTab, w.wsGen, w.lsp.gen, 0, 10, goVer, nil, "outdated text", nil)
	if !goTab.structure.exhausted || goTab.structure.exhaustedVer != goVer {
		t.Fatalf("expected retry cap exhaustion, got exhausted=%v ver=%d", goTab.structure.exhausted, goTab.structure.exhaustedVer)
	}

	// Matching text stores symbols and clears retry exhaustion.
	wantSyms := []outline.Symbol{{Name: "main", Kind: outline.KindFunction, Line: 2}}
	w.applyLSPStructureResult(goTab, w.wsGen, w.lsp.gen, 0, 10, goVer, wantSyms, goText, nil)
	if goTab.structure.status != structureReady || len(goTab.structure.symbols) != 1 || goTab.structure.exhausted {
		t.Fatalf("after matching LSP result: status=%v len=%d exhausted=%v", goTab.structure.status, len(goTab.structure.symbols), goTab.structure.exhausted)
	}

	// ErrUnsupported maps to structureUnsupported.
	w.applyLSPStructureResult(goTab, w.wsGen, w.lsp.gen, 0, 10, goVer, nil, "", lsp.ErrUnsupported)
	if goTab.structure.status != structureUnsupported || len(goTab.structure.symbols) != 0 {
		t.Fatalf("after ErrUnsupported: status=%v len=%d", goTab.structure.status, len(goTab.structure.symbols))
	}

	// Generic error maps to single-line structureError.
	w.applyLSPStructureResult(goTab, w.wsGen, w.lsp.gen, 0, 10, goVer, nil, "", errors.New("boom\nsecond line"))
	if goTab.structure.status != structureError || goTab.structure.errMsg != "boom second line" {
		t.Fatalf("after error: status=%v errMsg=%q", goTab.structure.status, goTab.structure.errMsg)
	}

	// invalidateLSPStructure clears LSP tabs without touching Markdown tabs.
	w.invalidateLSPStructure()
	if goTab.structure.status != structureIdle || goTab.structure.hasResult {
		t.Fatalf("go tab should be invalidated, got status=%v hasResult=%v", goTab.structure.status, goTab.structure.hasResult)
	}
	if !mdTab.structure.hasResult || len(mdTab.structure.symbols) != 2 {
		t.Fatal("invalidateLSPStructure unexpectedly cleared markdown tab cache")
	}

	// Workspace reset clears all tabs and panel state.
	w.resetStructureOnWorkspaceChange()
	if mdTab.structure.hasResult || len(mdTab.structure.symbols) != 0 {
		t.Fatal("resetStructureOnWorkspaceChange did not clear markdown tab cache")
	}
}

func TestStructureTreeAndVisibility(t *testing.T) {
	symbols := []outline.Symbol{
		{
			Name: "Dup", Kind: outline.KindHeading, Level: 1, Line: 1,
			Children: []outline.Symbol{
				{Name: "Child", Kind: outline.KindHeading, Level: 2, Line: 2},
			},
		},
		{Name: "Dup", Kind: outline.KindHeading, Level: 1, Line: 5},
	}
	roots, nodes, pathToKey, hasBranches := buildStructureTree(symbols)
	if len(roots) != 2 || !hasBranches {
		t.Fatalf("roots=%d hasBranches=%v, want 2, true", len(roots), hasBranches)
	}
	if roots[0] == roots[1] {
		t.Fatalf("duplicate sibling names produced identical key %q", roots[0])
	}
	childKey := pathToKey["0/0"]
	if childKey == "" || nodes[childKey] == nil {
		t.Fatalf("missing child node for path 0/0: key=%q", childKey)
	}

	var ps structurePanelState
	ps.roots, ps.nodes, ps.pathToKey, ps.hasBranches = roots, nodes, pathToKey, hasBranches
	ps.outline.Open.Add(roots[0])

	if got := ps.visibleKeyFor(childKey); got != childKey {
		t.Errorf("expanded visibleKeyFor(child) = %q, want %q", got, childKey)
	}
	if got := ps.rowIndexOf(childKey); got != 1 {
		t.Errorf("expanded rowIndexOf(child) = %d, want 1", got)
	}
	if got := ps.rowIndexOf(roots[1]); got != 2 {
		t.Errorf("expanded rowIndexOf(second root) = %d, want 2", got)
	}

	// Collapsing parent maps child highlight to its visible parent.
	ps.outline.Open.Remove(roots[0])
	if got := ps.visibleKeyFor(childKey); got != roots[0] {
		t.Errorf("collapsed visibleKeyFor(child) = %q, want parent %q", got, roots[0])
	}
	if got := ps.rowIndexOf(roots[1]); got != 1 {
		t.Errorf("collapsed rowIndexOf(second root) = %d, want 1", got)
	}
}

func TestStructureFollowsReusedPreviewTab(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{
		"a.md": "# Alpha\n\n## Shared\n",
		"b.md": "# Beta\n\n## Shared\n",
		"c.go": "package c\n",
	})
	ps := &w.structure
	show := func(name string) *docTab {
		t.Helper()
		tab := w.openFile(filepath.Join(root, name), true)
		if snap := w.tabStructure(tab); len(snap.Symbols) > 0 {
			w.syncStructureTree(tab, snap)
		}
		return tab
	}
	check := func(want string) {
		t.Helper()
		if len(ps.roots) != 1 || ps.nodes[ps.roots[0]].sym.Name != want {
			t.Fatalf("panel roots = %v, want only %q", ps.roots, want)
		}
		if !ps.outline.Open.Has(ps.roots[0]) || ps.selected != -1 {
			t.Fatalf("%s took over the previous file's folds or selection (selected = %d)", want, ps.selected)
		}
	}

	first := show("a.md")
	check("Alpha")
	late := first.structure
	w.collapseAllStructure()
	ps.selected = 0

	if second := show("b.md"); second != first {
		t.Fatal("the preview tab was not reused")
	}
	check("Beta")
	w.applyMarkdownStructureResult(first, w.wsGen, late.gen, late.version, late.symbols)
	if got := first.structure.symbols[0].Name; got != "Beta" {
		t.Fatalf("a late result of the replaced file was applied: %q", got)
	}

	// A file whose structure is not there yet must not leave the old tree.
	show("c.go")
	if len(ps.nodes) != 0 {
		t.Fatalf("panel kept %d nodes of the replaced file", len(ps.nodes))
	}
	show("a.md")
	check("Alpha")
}

func TestStructureSessionPersistence(t *testing.T) {
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	w := New(Options{})
	w.ws = ws
	w.structureOpen = true
	w.structureWidth = 312

	st := w.sessionState()
	if !st.StructureOpen || st.StructureW != 312 {
		t.Fatalf("sessionState() = open:%v w:%v, want true, 312", st.StructureOpen, st.StructureW)
	}
	if !hasSavedSession(session.State{StructureOpen: true}) {
		t.Fatal("hasSavedSession should recognize StructureOpen")
	}
	if sessionEqual(st, session.State{StructureOpen: false, StructureW: 312}) {
		t.Fatal("sessionEqual failed to detect StructureOpen difference")
	}

	// Restore clamps out-of-range widths and falls back to default when 0.
	w2 := New(Options{})
	w2.ws = ws
	w2.restoreSession(session.State{StructureOpen: true, StructureW: 9999})
	if !w2.structureOpen || w2.structureWidth != theme.StructurePanelMax {
		t.Fatalf("restored max clamp = open:%v w:%v, want true, %v", w2.structureOpen, w2.structureWidth, theme.StructurePanelMax)
	}
	w2.restoreSession(session.State{StructureOpen: true, StructureW: 40})
	if !w2.structureOpen || w2.structureWidth != theme.StructurePanelMin {
		t.Fatalf("restored min clamp = open:%v w:%v, want true, %v", w2.structureOpen, w2.structureWidth, theme.StructurePanelMin)
	}
	w2.restoreSession(session.State{SidebarOpen: true, StructureOpen: false, StructureW: 0})
	if w2.structureOpen || w2.structureWidth != theme.StructurePanelWidth {
		t.Fatalf("restored zero width = open:%v w:%v, want false, %v", w2.structureOpen, w2.structureWidth, theme.StructurePanelWidth)
	}
}

func TestStructureJumpAndSplitScrollSuppress(t *testing.T) {
	src := "# One\n\nBody\n\n## Two\n"
	w := New(Options{})
	tab := makeEditorTab(1, filepath.Join(t.TempDir(), "doc.md"), src)
	w.tabs = []*docTab{tab}
	w.active = tab.id
	w.groupActive[0] = tab.id

	syms := outline.Markdown(src)
	if len(syms) != 1 || len(syms[0].Children) != 1 {
		t.Fatalf("unexpected symbols: %+v", syms)
	}
	target := syms[0].Children[0]

	// Edit mode moves caret to Select.Start and requests editor focus.
	tab.mdMode = mdModeEdit
	w.jumpToOutlineSymbol(tab, target)
	if got := tab.st.Cursor(); got != target.Select.Start {
		t.Errorf("edit jump cursor = %d, want %d", got, target.Select.Start)
	}
	if !tab.focusEditor {
		t.Error("edit jump should request editor focus")
	}
	if tab.mdAnchor != "" {
		t.Errorf("edit jump unexpectedly set mdAnchor=%q", tab.mdAnchor)
	}

	// Split mode moves caret, sets line anchor, and suppresses split scroll sync.
	tab.st.GoTo(editor.Pos{})
	tab.focusEditor = false
	tab.mdMode = mdModeSplit
	tab.mdScroll.Y = 123
	tab.mdScroll.MaxY = 500
	w.jumpToOutlineSymbol(tab, target)
	if got := tab.st.Cursor(); got != target.Select.Start {
		t.Errorf("split jump cursor = %d, want %d", got, target.Select.Start)
	}
	if !tab.mdSyncSuppress || tab.mdAnchor != formatMarkdownLineAnchor(target.Line) {
		t.Fatalf("split jump state: suppress=%v anchor=%q", tab.mdSyncSuppress, tab.mdAnchor)
	}
	// The anchor starts from the end so MyGo's nearest-edge reveal lines the
	// heading up with the top; the suppressed sync must leave that alone.
	if tab.mdScroll.Y != 500 {
		t.Errorf("anchor jump mdScroll.Y = %v, want MaxY 500", tab.mdScroll.Y)
	}
	w.syncMarkdownSplitScroll(tab)
	if tab.mdScroll.Y != 500 {
		t.Errorf("suppressed split scroll overwrote mdScroll.Y = %v, want 500", tab.mdScroll.Y)
	}

	// Preview mode only scrolls preview and does not switch mode or move caret.
	tab.st.GoTo(editor.Pos{})
	tab.mdAnchor = ""
	tab.mdSyncSuppress = false
	tab.focusEditor = false
	tab.mdMode = mdModePreview
	w.jumpToOutlineSymbol(tab, target)
	if tab.mdMode != mdModePreview {
		t.Errorf("preview jump switched mode to %v", tab.mdMode)
	}
	if got := tab.st.Cursor(); got != 0 {
		t.Errorf("preview jump moved caret to %d, want 0", got)
	}
	if tab.mdAnchor != formatMarkdownLineAnchor(target.Line) {
		t.Errorf("preview jump mdAnchor = %q, want %q", tab.mdAnchor, formatMarkdownLineAnchor(target.Line))
	}
}
