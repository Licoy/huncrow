package app

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/outline"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func TestOmnibarSymbolFlattenAndDetail(t *testing.T) {
	mdSyms := outline.Markdown("# 安装\n\n## macOS\n\n### Homebrew\n\n## macOS\n")
	entries := flattenOmniSymbols(mdSyms)
	if len(entries) != 4 {
		t.Fatalf("len(entries) = %d, want 4", len(entries))
	}

	wantNames := []string{"安装", "macOS", "Homebrew", "macOS"}
	wantDepths := []int{0, 1, 2, 1}
	wantDetails := []string{"", "安装", "安装 › macOS", "安装"}
	for i, e := range entries {
		if e.sym.Name != wantNames[i] || e.depth != wantDepths[i] || e.detail != wantDetails[i] {
			t.Errorf("entry %d = (%q, depth=%d, detail=%q), want (%q, depth=%d, detail=%q)",
				i, e.sym.Name, e.depth, e.detail, wantNames[i], wantDepths[i], wantDetails[i])
		}
	}
	if entries[1].key == entries[3].key {
		t.Fatalf("duplicate sibling headings produced identical key %q", entries[1].key)
	}

	_, nodes, _, _ := buildStructureTree(mdSyms)
	for i, e := range entries {
		if nodes[e.key] == nil {
			t.Errorf("entry %d key %q missing from buildStructureTree", i, e.key)
		}
	}

	codeSyms := []outline.Symbol{
		{
			Name:   "Server",
			Kind:   outline.KindStruct,
			Detail: "struct",
			Children: []outline.Symbol{
				{Name: "Start", Kind: outline.KindMethod, Detail: "(ctx context.Context)\n  error"},
				{Name: "Stop", Kind: outline.KindMethod},
			},
		},
		{Name: "main", Kind: outline.KindFunction, Detail: "()"},
	}
	codeEntries := flattenOmniSymbols(codeSyms)
	wantCodeDetails := []string{
		"struct",
		"Server · (ctx context.Context) error",
		"Server",
		"()",
	}
	for i, want := range wantCodeDetails {
		if codeEntries[i].detail != want {
			t.Errorf("code entry %d detail = %q, want %q", i, codeEntries[i].detail, want)
		}
	}
}

func TestOmnibarSymbolFilterAndSort(t *testing.T) {
	syms := []outline.Symbol{
		{
			Name: "Alpha",
			Kind: outline.KindHeading,
			Children: []outline.Symbol{
				{Name: "Setup", Kind: outline.KindHeading},
				{Name: "setup_extra_long", Kind: outline.KindHeading},
			},
		},
		{
			Name: "Beta",
			Kind: outline.KindHeading,
			Children: []outline.Symbol{
				{Name: "Setup", Kind: outline.KindHeading},
			},
		},
		{Name: "parseLineCol", Kind: outline.KindFunction},
		{Name: "policeman", Kind: outline.KindFunction},
	}
	entries := flattenOmniSymbols(syms)

	// Empty query keeps document order without highlights.
	all := rankOmniSymbols(entries, "")
	if len(all) != len(entries) {
		t.Fatalf("empty query returned %d matches, want %d", len(all), len(entries))
	}
	for i, m := range all {
		if m.entry.sym != entries[i].sym || len(m.hl) != 0 {
			t.Fatalf("empty query item %d mismatch: %+v", i, m)
		}
	}

	// Score sorting puts tighter/shorter exact matches first, and preserves
	// document order on equal scores (Alpha > Setup before Beta > Setup).
	setupMatches := rankOmniSymbols(entries, "setup")
	if len(setupMatches) != 3 {
		t.Fatalf("query 'setup' returned %d matches, want 3", len(setupMatches))
	}
	if setupMatches[0].entry.detail != "Alpha" || setupMatches[1].entry.detail != "Beta" {
		t.Fatalf("tied scores did not keep document order: first=%q second=%q",
			setupMatches[0].entry.detail, setupMatches[1].entry.detail)
	}
	if setupMatches[2].entry.sym.Name != "setup_extra_long" {
		t.Fatalf("third match = %q, want setup_extra_long", setupMatches[2].entry.sym.Name)
	}
	if !slices.Equal(setupMatches[0].hl, []int{0, 1, 2, 3, 4}) {
		t.Fatalf("highlight positions = %v, want [0 1 2 3 4]", setupMatches[0].hl)
	}

	// CamelCase word starts rank above mid-word matches.
	camelMatches := rankOmniSymbols(entries, "plc")
	if len(camelMatches) != 2 || camelMatches[0].entry.sym.Name != "parseLineCol" {
		t.Fatalf("camelCase query 'plc' matches = %+v, want parseLineCol first", camelMatches)
	}
	if !slices.Equal(camelMatches[0].hl, []int{0, 5, 9}) {
		t.Fatalf("camelCase highlights = %v, want [0 5 9]", camelMatches[0].hl)
	}

	if none := rankOmniSymbols(entries, "zzzzzz"); len(none) != 0 {
		t.Fatalf("non-matching query returned %d matches, want 0", len(none))
	}
}

func TestOmnibarSymbolStatesEnclosingAndJump(t *testing.T) {
	w := newTestWorkbench(t, "darwin")

	// 1. No open tab.
	w.openOmni(prefixSymbols)
	w.refreshOmni()
	if len(w.omni.items) != 1 || !w.omni.items[0].disabled || w.omni.items[0].title != locales.StructureEmptyNoFile() {
		t.Fatalf("no-tab items = %+v, want disabled StructureEmptyNoFile", w.omni.items)
	}

	// 2. Loading tab and non-text tab.
	loadingTab := &docTab{id: 1, path: filepath.Join(t.TempDir(), "wait.go"), kind: kindLoading}
	w.tabs = []*docTab{loadingTab}
	w.active = loadingTab.id
	w.groupActive[0] = loadingTab.id
	w.openOmni(prefixSymbols)
	w.refreshOmni()
	if len(w.omni.items) != 1 || !w.omni.items[0].disabled || !w.omni.items[0].loading || w.omni.items[0].title != locales.StructureLoading() {
		t.Fatalf("loading-tab items = %+v, want disabled StructureLoading", w.omni.items)
	}

	binTab := &docTab{id: 2, path: filepath.Join(t.TempDir(), "bin.dat"), kind: kindBinary}
	w.tabs = append(w.tabs, binTab)
	w.active = binTab.id
	w.groupActive[0] = binTab.id
	w.openOmni(prefixSymbols)
	w.refreshOmni()
	if len(w.omni.items) != 1 || !w.omni.items[0].disabled || w.omni.items[0].title != locales.StructureEmptyNoFile() {
		t.Fatalf("binary-tab items = %+v, want disabled StructureEmptyNoFile", w.omni.items)
	}

	// 3. Empty Markdown document.
	emptyMD := makeEditorTab(3, filepath.Join(t.TempDir(), "empty.md"), "Just plain text.\n")
	w.tabs = append(w.tabs, emptyMD)
	w.active = emptyMD.id
	w.groupActive[0] = emptyMD.id
	w.openOmni(prefixSymbols)
	w.refreshOmni()
	if len(w.omni.items) != 1 || !w.omni.items[0].disabled || w.omni.items[0].title != locales.StructureEmptyMarkdown() {
		t.Fatalf("empty-md items = %+v, want disabled StructureEmptyMarkdown", w.omni.items)
	}

	// 4. Markdown document with headings: enclosing selection, filtering, edit & preview jump.
	mdSrc := "# Intro\n\nHello\n\n# Install\n\n## macOS\n\nbrew install huncrow\n\n## Linux\n"
	mdTab := makeEditorTab(4, filepath.Join(t.TempDir(), "guide.md"), mdSrc)
	w.tabs = append(w.tabs, mdTab)
	w.active = mdTab.id
	w.groupActive[0] = mdTab.id
	// Place cursor inside "## macOS" section.
	mdTab.st.GoTo(mdTab.st.Buffer.Pos(len("# Intro\n\nHello\n\n# Install\n\n## macOS\n\nbrew")))

	w.openOmni(prefixSymbols)
	w.refreshOmni()
	if len(w.omni.items) != 4 {
		t.Fatalf("md symbol items = %d, want 4", len(w.omni.items))
	}
	if w.omni.sel != 2 {
		t.Fatalf("default enclosing sel = %d, want 2 (macOS)", w.omni.sel)
	}
	if !w.omni.items[2].on || w.omni.items[2].title != "macOS" || w.omni.items[2].detail != "Install" || w.omni.items[2].indent != 1 {
		t.Fatalf("enclosing item = %+v, want macOS with on=true detail=Install indent=1", w.omni.items[2])
	}

	// Filter in @ mode clears indent, selects top match, and highlights matched characters.
	w.omni.text = "@lin"
	w.refreshOmni()
	if len(w.omni.items) != 1 || w.omni.items[0].title != "Linux" || w.omni.items[0].indent != 0 || w.omni.sel != 0 {
		t.Fatalf("filtered @lin items = %+v (sel=%d), want Linux at 0 with indent 0", w.omni.items, w.omni.sel)
	}
	if !slices.Equal(w.omni.items[0].hl, []int{0, 1, 2}) {
		t.Fatalf("filtered @lin hl = %v, want [0 1 2]", w.omni.items[0].hl)
	}

	// Jump in edit mode sets caret to Select.Start and requests editor focus.
	w.chooseOmni(0, false)
	if w.omni.open {
		t.Fatal("expected omnibar closed after choosing symbol")
	}
	wantLinuxStart := outline.Markdown(mdSrc)[1].Children[1].Select.Start
	if got := mdTab.st.Cursor(); got != wantLinuxStart {
		t.Fatalf("edit jump cursor = %d, want %d", got, wantLinuxStart)
	}
	if !mdTab.focusEditor {
		t.Fatal("expected focusEditor set after edit-mode symbol jump")
	}

	// Jump in preview mode scrolls preview without switching mode or moving caret.
	mdTab.mdMode = mdModePreview
	mdTab.focusEditor = false
	mdTab.st.GoTo(mdTab.st.Buffer.Pos(0))
	w.openOmni(prefixSymbols)
	w.omni.text = "@mac"
	w.refreshOmni()
	w.chooseOmni(0, false)
	if mdTab.mdMode != mdModePreview {
		t.Fatalf("preview jump switched mdMode to %v", mdTab.mdMode)
	}
	if mdTab.st.Cursor() != 0 {
		t.Fatalf("preview jump moved caret to %d, want 0", mdTab.st.Cursor())
	}
	if mdTab.mdAnchor != formatMarkdownLineAnchor(7) {
		t.Fatalf("preview jump mdAnchor = %q, want %q", mdTab.mdAnchor, formatMarkdownLineAnchor(7))
	}

	// Reopening @ in preview mode selects the heading jumped to.
	w.openOmni(prefixSymbols)
	w.refreshOmni()
	if w.omni.sel != 2 || !w.omni.items[2].on {
		t.Fatalf("reopened @ in preview mode: sel=%d on=%v, want sel=2 on=true", w.omni.sel, w.omni.items[2].on)
	}

	// Non-matching query shows disabled OmniNoSymbols.
	w.omni.text = "@nonexistent"
	w.refreshOmni()
	if len(w.omni.items) != 1 || !w.omni.items[0].disabled || w.omni.items[0].title != locales.OmniNoSymbols() {
		t.Fatalf("no-match items = %+v, want disabled OmniNoSymbols", w.omni.items)
	}

	// 5. Go file without LSP, then LSP states (loading, unsupported, error, empty, ready + notifyStructureUpdated).
	goSrc := "package main\n\ntype App struct {\n\tPort int\n}\n\nfunc (a *App) Run() {}\n"
	goTab := makeEditorTab(5, filepath.Join(t.TempDir(), "main.go"), goSrc)
	w.tabs = append(w.tabs, goTab)
	w.active = goTab.id
	w.groupActive[0] = goTab.id

	w.openOmni(prefixSymbols)
	w.refreshOmni()
	if len(w.omni.items) != 1 || !w.omni.items[0].disabled || w.omni.items[0].title != locales.StructureNoLSP() {
		t.Fatalf("go without LSP items = %+v, want disabled StructureNoLSP", w.omni.items)
	}

	// Simulate in-flight loading followed by LSP result notification.
	w.lsp.mgr = lsp.NewManager(t.TempDir(), nil, nil)
	w.lsp.specs = lsp.Specs(nil, "")
	t.Cleanup(func() { _ = w.lsp.mgr.Shutdown(t.Context()) })
	w.lsp.settingsLoaded = true
	w.lsp.statuses = []lsp.ServerStatus{{Name: "gopls", Languages: []string{"go"}, State: lsp.Ready}}
	goTab.lspOpen = true
	goTab.structure.source = structureSourceLSP
	goTab.structure.reqSource = structureSourceLSP
	goTab.structure.gen = 1
	goTab.structure.inFlight = true
	goTab.structure.status = structureLoading
	w.openOmni(prefixSymbols)
	w.refreshOmni()
	if len(w.omni.items) != 1 || !w.omni.items[0].disabled || !w.omni.items[0].loading || w.omni.items[0].title != locales.StructureLoading() {
		t.Fatalf("go loading items = %+v, want disabled StructureLoading", w.omni.items)
	}

	goVer := goTab.st.Buffer.Version()
	w.applyLSPStructureResult(goTab, w.wsGen, w.lsp.gen, 0, 1, goVer, nil, "", lsp.ErrUnsupported)
	if !w.omni.stale {
		t.Fatal("expected notifyStructureUpdated to mark omni.stale after ErrUnsupported")
	}
	w.refreshOmni()
	if len(w.omni.items) != 1 || !w.omni.items[0].disabled || w.omni.items[0].title != locales.StructureUnsupported() {
		t.Fatalf("go unsupported items = %+v, want disabled StructureUnsupported", w.omni.items)
	}

	w.applyLSPStructureResult(goTab, w.wsGen, w.lsp.gen, 0, 1, goVer, nil, "", errors.New("boom\ndetails"))
	w.refreshOmni()
	if len(w.omni.items) != 1 || !w.omni.items[0].disabled || w.omni.items[0].title != locales.StructureError("boom details") || w.omni.items[0].tooltip != "boom\ndetails" {
		t.Fatalf("go error items = %+v, want StructureError with full tooltip", w.omni.items)
	}

	w.applyLSPStructureResult(goTab, w.wsGen, w.lsp.gen, 0, 1, goVer, nil, goSrc, nil)
	w.refreshOmni()
	if len(w.omni.items) != 1 || !w.omni.items[0].disabled || w.omni.items[0].title != locales.StructureEmptySymbols() {
		t.Fatalf("go empty symbols items = %+v, want StructureEmptySymbols", w.omni.items)
	}

	appStart := len("package main\n\n")
	portStart := len("package main\n\ntype App struct {\n\t")
	appEnd := len("package main\n\ntype App struct {\n\tPort int\n}")
	runStart := appEnd + 2
	goSyms := []outline.Symbol{
		{
			Name:   "App",
			Kind:   outline.KindStruct,
			Range:  outline.Range{Start: appStart, End: appEnd},
			Select: outline.Range{Start: appStart + len("type "), End: appStart + len("type App")},
			Children: []outline.Symbol{
				{
					Name:   "Port",
					Kind:   outline.KindField,
					Detail: "int",
					Range:  outline.Range{Start: portStart, End: portStart + len("Port int")},
					Select: outline.Range{Start: portStart, End: portStart + len("Port")},
				},
			},
		},
		{
			Name:   "Run",
			Kind:   outline.KindMethod,
			Detail: "()",
			Range:  outline.Range{Start: runStart, End: len(goSrc)},
			Select: outline.Range{Start: runStart + len("func (a *App) "), End: runStart + len("func (a *App) Run")},
		},
	}
	goTab.st.GoTo(goTab.st.Buffer.Pos(portStart + 2))
	w.applyLSPStructureResult(goTab, w.wsGen, w.lsp.gen, 0, 1, goVer, goSyms, goSrc, nil)
	w.refreshOmni()
	if len(w.omni.items) != 3 || w.omni.sel != 1 || !w.omni.items[1].on {
		t.Fatalf("go ready items = %+v (sel=%d), want 3 items with Port selected", w.omni.items, w.omni.sel)
	}
	if w.omni.items[1].detail != "App · int" || !w.omni.items[1].hasKind || w.omni.items[1].kind != outline.KindField || w.omni.items[1].indent != 1 {
		t.Fatalf("go Port item = %+v", w.omni.items[1])
	}
	w.omni.items[2].run(false)
	if got := goTab.st.Cursor(); got != runStart+len("func (a *App) ") {
		t.Fatalf("go Run jump cursor = %d, want %d", got, runStart+len("func (a *App) "))
	}

	// 6. Help list includes updated @ description.
	help := w.helpItems()
	var symHelp string
	for _, it := range help {
		if it.prefix == prefixSymbols {
			symHelp = it.title
			break
		}
	}
	if symHelp != locales.OmniHelpSymbols() || symHelp == "" {
		t.Fatalf("help symbol item title = %q, want %q", symHelp, locales.OmniHelpSymbols())
	}
}

func TestOmnibarSymbolRowTellsWholeSymbol(t *testing.T) {
	const name, detail = "(*ViolationCenterServiceImpl).QueryViolationList", "func(ctx context.Context) error"
	if got := symbolTooltip(name, ""); got != name {
		t.Fatalf("tooltip without a detail = %q, want %q", got, name)
	}
	pos, _, ok := fuzzy("QueryViolation", name)
	if !ok {
		t.Fatal("the method's name should match")
	}
	w := newTestWorkbench(t, "darwin")
	chosen := false
	w.omni.open = true
	w.omni.items = []omniItem{{
		title: name, hl: pos, detail: detail, tooltip: symbolTooltip(name, detail),
		hasKind: true, kind: outline.KindMethod, icon: outlineKindIcon(outline.KindMethod),
		run: func(bool) { chosen = true },
	}}
	// Too narrow for the name: the row still tells, and opens, the symbol.
	tt := ui.NewTester(func(c *ui.Context) { w.omniList(c, theme.Apply(c, theme.ModeLight)) }, 200, 100)
	row, ok := tt.AccessByRole(ui.RoleButton, name)
	if !ok || row.Description != name+"\n"+detail {
		t.Fatalf("row = %+v, want it described by the whole name and detail", row)
	}
	if err := tt.Click(name); err != nil || !chosen {
		t.Fatalf("click: err=%v chosen=%v", err, chosen)
	}
}
