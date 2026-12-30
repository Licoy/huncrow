package app

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/outline"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	structureMarkdownDebounce = 150 * time.Millisecond
	structureLSPDebounce      = 300 * time.Millisecond
	structureLSPTimeout       = 10 * time.Second
	maxStructureTextRetries   = 3
	maxStructureErrRunes      = 120
	mdLineAnchorPrefix        = "\x00line:"
)

// structureSource identifies how a tab's document structure is produced.
type structureSource uint8

const (
	structureSourceNone structureSource = iota
	structureSourceMarkdown
	structureSourceLSP
)

// structureStatus reports the readiness of a tab's cached document structure.
type structureStatus uint8

const (
	structureIdle structureStatus = iota
	structureLoading
	structureReady
	structureNoLSP
	structureUnsupported
	structureError
)

// structureSnapshot is a read-only snapshot of a tab's cached structure,
// returned by Workbench.tabStructure for the structure panel and omnibar "@"
// symbol mode.
type structureSnapshot struct {
	Symbols []outline.Symbol
	Version uint64
	Source  structureSource
	Status  structureStatus
	Err     string
	Loading bool
}

// tabStructureState caches document symbols and in-flight refresh state for
// one text docTab.
type tabStructureState struct {
	symbols   []outline.Symbol
	version   uint64
	source    structureSource
	status    structureStatus
	errMsg    string
	errFull   string
	hasResult bool
	treeVer   uint64

	lspGen   uint64
	restarts int

	gen          uint64
	reqVersion   uint64
	reqSource    structureSource
	inFlight     bool
	cancel       context.CancelFunc
	textRetries  int
	retryVersion uint64
	exhausted    bool
	exhaustedVer uint64

	collapsed  map[string]bool
	previewKey string
}

// structureNode is one flattened tree node backing the structure panel's
// ui.Outline.
type structureNode struct {
	key      string
	sym      outline.Symbol
	parent   string
	children []string
	depth    int
	path     []int
}

// structurePanelState holds the UI state of the right-side Structure panel.
type structurePanelState struct {
	outline       ui.OutlineState[string]
	selected      int
	doubled       bool
	tabID         int
	treeVer       uint64
	roots         []string
	nodes         map[string]*structureNode
	pathToKey     map[string]string
	hasBranches   bool
	outlineGen    uint64
	lastActiveKey string
	lastTabID     int
}

// structureOpenFor keeps Markdown overrides out of the saved workspace layout.
func (w *Workbench) structureOpenFor(t *docTab) *bool {
	if t != nil && t.mdOutlineOpen != nil && (t.kind == kindLoading || isMarkdownTab(t)) {
		return t.mdOutlineOpen
	}
	return &w.structureOpen
}

func (w *Workbench) structureVisible() bool {
	return *w.structureOpenFor(w.activeTab())
}

// toggleStructure opens or closes the right-side Structure panel.
func (w *Workbench) toggleStructure() {
	open := w.structureOpenFor(w.activeTab())
	*open = !*open
	if *open {
		w.bottomMax = false
	}
}

// tabStructure returns t's cached structure and asks for a refresh when the
// buffer changed; the result may be stale or still loading.
func (w *Workbench) tabStructure(t *docTab) structureSnapshot {
	if t == nil || t.kind != kindText || t.st == nil || t.st.Buffer == nil {
		return structureSnapshot{Source: structureSourceNone, Status: structureIdle}
	}
	if isMarkdownTab(t) {
		return w.tabMarkdownStructure(t)
	}
	return w.tabLSPStructure(t)
}

func (w *Workbench) tabMarkdownStructure(t *docTab) structureSnapshot {
	st := &t.structure
	if st.source != structureSourceNone && st.source != structureSourceMarkdown {
		w.invalidateTabStructure(t)
	}
	st.source = structureSourceMarkdown
	bufVer := t.st.Buffer.Version()
	if st.hasResult && st.version == bufVer && st.status == structureReady {
		return st.snapshot()
	}
	if w.win == nil {
		// Headless tests have no window event loop for Window.Update; compute
		// Markdown headings synchronously so callers see up-to-date symbols.
		snap := t.st.Buffer.Snapshot()
		syms := outline.Markdown(snap.String())
		w.cancelStructureJob(st)
		st.symbols = syms
		st.version = snap.Version()
		st.source = structureSourceMarkdown
		st.status = structureReady
		st.errMsg, st.errFull = "", ""
		st.hasResult = true
		st.treeVer++
		return st.snapshot()
	}
	if !st.inFlight || st.reqVersion != bufVer || st.reqSource != structureSourceMarkdown {
		delay := structureMarkdownDebounce
		if !st.hasResult && !st.inFlight {
			delay = 0
		}
		w.scheduleMarkdownStructure(t, delay)
	}
	return st.snapshot()
}

func (w *Workbench) tabLSPStructure(t *docTab) structureSnapshot {
	st := &t.structure
	if st.source != structureSourceNone && st.source != structureSourceLSP {
		w.invalidateTabStructure(t)
	}
	if st.source == structureSourceLSP && st.lspGen != w.lsp.gen {
		w.invalidateTabStructure(t)
	}
	st.source = structureSourceLSP

	if !lspEligible(t) || !w.set.LSPEnabled || w.lsp.mgr == nil || !lspAccess(t.access) {
		w.resetTabStructureStatus(t, structureSourceLSP, structureNoLSP)
		return st.snapshot()
	}
	lang := w.lspLanguageForPath(t.path)
	if lang == "" {
		w.resetTabStructureStatus(t, structureSourceLSP, structureNoLSP)
		return st.snapshot()
	}
	srv, hasSrv := selectLSPStatusForLang(w.lsp.statuses, lang)
	if !hasSrv {
		w.resetTabStructureStatus(t, structureSourceLSP, structureNoLSP)
		return st.snapshot()
	}
	if !w.lsp.settingsLoaded {
		w.cancelStructureJob(st)
		if !st.hasResult {
			st.status = structureLoading
		}
		return st.snapshot()
	}
	if !t.lspOpen {
		w.resetTabStructureStatus(t, structureSourceLSP, structureNoLSP)
		return st.snapshot()
	}
	if st.lspGen == w.lsp.gen && st.restarts != srv.Restarts {
		w.invalidateTabStructure(t)
		st.source = structureSourceLSP
	}

	switch srv.State {
	case lsp.Starting:
		w.cancelStructureJob(st)
		st.lspGen = w.lsp.gen
		st.restarts = srv.Restarts
		if !st.hasResult {
			st.status = structureLoading
		}
		return st.snapshot()
	case lsp.Stopped:
		// Manager.Open transitions a Stopped server to Starting asynchronously.
		w.cancelStructureJob(st)
		st.lspGen = w.lsp.gen
		st.restarts = srv.Restarts
		if !st.hasResult {
			st.status = structureLoading
		}
		return st.snapshot()
	case lsp.Ready:
	default:
		// Missing, Crashed, or other non-ready terminal states.
		w.resetTabStructureStatus(t, structureSourceLSP, structureNoLSP)
		return st.snapshot()
	}

	bufVer := t.st.Buffer.Version()
	if st.retryVersion != bufVer {
		st.textRetries = 0
		st.retryVersion = bufVer
	}
	if st.exhausted && st.exhaustedVer != bufVer {
		st.exhausted = false
	}

	if st.lspGen == w.lsp.gen && st.restarts == srv.Restarts {
		switch st.status {
		case structureUnsupported:
			return st.snapshot()
		case structureReady:
			if st.hasResult && st.version == bufVer {
				return st.snapshot()
			}
		case structureError:
			if st.version == bufVer && !st.inFlight {
				return st.snapshot()
			}
		}
	}
	if st.exhausted && st.exhaustedVer == bufVer {
		return st.snapshot()
	}

	if !st.inFlight || st.reqVersion != bufVer || st.reqSource != structureSourceLSP ||
		st.lspGen != w.lsp.gen || st.restarts != srv.Restarts {
		delay := structureLSPDebounce
		if !st.hasResult && !st.inFlight && st.textRetries == 0 && st.status != structureError {
			delay = 0
		}
		w.scheduleLSPStructure(t, srv.Restarts, delay)
	}
	return st.snapshot()
}

func (st *tabStructureState) snapshot() structureSnapshot {
	status := st.status
	if st.inFlight && !st.hasResult && status == structureIdle {
		status = structureLoading
	}
	return structureSnapshot{
		Symbols: st.symbols,
		Version: st.version,
		Source:  st.source,
		Status:  status,
		Err:     st.errMsg,
		Loading: st.inFlight || status == structureLoading,
	}
}

func (w *Workbench) scheduleMarkdownStructure(t *docTab, delay time.Duration) {
	st := &t.structure
	w.cancelStructureJob(st)

	snap := t.st.Buffer.Snapshot()
	ver := snap.Version()
	st.gen++
	gen := st.gen
	wsGen := w.wsGen

	ctx, cancel := context.WithCancel(w.ctx)
	st.cancel = cancel
	st.reqVersion = ver
	st.reqSource = structureSourceMarkdown
	st.inFlight = true
	st.source = structureSourceMarkdown
	if !st.hasResult {
		st.status = structureLoading
	}

	go func() {
		defer cancel()
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			return
		}
		symbols := outline.Markdown(snap.String())
		if ctx.Err() != nil {
			return
		}
		w.updateLive(func() {
			w.applyMarkdownStructureResult(t, wsGen, gen, ver, symbols)
		})
	}()
}

func (w *Workbench) applyMarkdownStructureResult(t *docTab, wsGen, gen, ver uint64, symbols []outline.Symbol) {
	if !w.hasTab(t) || t.st == nil || t.st.Buffer == nil || wsGen != w.wsGen || t.structure.gen != gen {
		return
	}
	st := &t.structure
	st.inFlight = false
	st.cancel = nil
	if !isMarkdownTab(t) || t.st.Buffer.Version() != ver {
		return
	}
	st.symbols = symbols
	st.version = ver
	st.source = structureSourceMarkdown
	st.status = structureReady
	st.errMsg, st.errFull = "", ""
	st.hasResult = true
	st.treeVer++
	w.notifyStructureUpdated(t)
}

func (w *Workbench) scheduleLSPStructure(t *docTab, restarts int, delay time.Duration) {
	w.syncTabDocument(t)
	st := &t.structure
	w.cancelStructureJob(st)

	ver := t.st.Buffer.Version()
	st.gen++
	gen := st.gen
	wsGen := w.wsGen
	lspGen := w.lsp.gen
	mgr := w.lsp.mgr
	path := t.path

	ctx, cancel := context.WithCancel(w.ctx)
	st.cancel = cancel
	st.reqVersion = ver
	st.reqSource = structureSourceLSP
	st.lspGen = lspGen
	st.restarts = restarts
	st.inFlight = true
	st.source = structureSourceLSP
	if !st.hasResult {
		st.status = structureLoading
	}
	if w.win == nil {
		// Headless callers cannot receive Window.Update; leave request unstarted.
		cancel()
		st.cancel = nil
		st.inFlight = false
		return
	}

	go func() {
		defer cancel()
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			return
		}
		lctx, lcancel := context.WithTimeout(ctx, structureLSPTimeout)
		defer lcancel()
		raw, text, err := mgr.DocumentSymbols(lctx, path)
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		var symbols []outline.Symbol
		if err == nil {
			symbols = outline.FromLSP(raw, text)
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		w.updateLive(func() {
			w.applyLSPStructureResult(t, wsGen, lspGen, restarts, gen, ver, symbols, text, err)
		})
	}()
}

func (w *Workbench) applyLSPStructureResult(
	t *docTab, wsGen, lspGen uint64, restarts int, gen, ver uint64,
	symbols []outline.Symbol, text string, err error,
) {
	if !w.hasTab(t) || t.st == nil || t.st.Buffer == nil ||
		wsGen != w.wsGen || lspGen != w.lsp.gen || t.structure.gen != gen {
		return
	}
	st := &t.structure
	st.inFlight = false
	st.cancel = nil
	if isMarkdownTab(t) || st.reqSource != structureSourceLSP {
		return
	}
	if errors.Is(err, lsp.ErrUnsupported) {
		st.symbols = nil
		st.hasResult = false
		st.status = structureUnsupported
		st.errMsg, st.errFull = "", ""
		st.version = ver
		st.lspGen = lspGen
		st.restarts = restarts
		st.textRetries = 0
		st.exhausted = false
		st.treeVer++
		w.notifyStructureUpdated(t)
		return
	}
	curVer := t.st.Buffer.Version()
	if err != nil {
		if curVer != ver {
			return
		}
		st.symbols = nil
		st.hasResult = false
		st.status = structureError
		st.errFull = strings.TrimSpace(err.Error())
		st.errMsg = shortStructureError(st.errFull)
		st.version = ver
		st.lspGen = lspGen
		st.restarts = restarts
		st.textRetries = 0
		st.treeVer++
		w.notifyStructureUpdated(t)
		return
	}
	if curVer != ver {
		return
	}
	if text != t.st.Buffer.String() {
		if st.retryVersion != curVer {
			st.textRetries = 0
			st.retryVersion = curVer
		}
		if st.textRetries < maxStructureTextRetries {
			st.textRetries++
			w.syncTabDocument(t)
			w.notifyStructureUpdated(t)
			// Next rebuild (triggered by this Window.Update) will call
			// tabStructure if still needed and schedule a debounced retry.
			return
		}
		st.exhausted = true
		st.exhaustedVer = curVer
		if !st.hasResult {
			st.status = structureIdle
		}
		w.notifyStructureUpdated(t)
		return
	}
	st.symbols = symbols
	st.version = curVer
	st.source = structureSourceLSP
	st.status = structureReady
	st.errMsg, st.errFull = "", ""
	st.hasResult = true
	st.lspGen = lspGen
	st.restarts = restarts
	st.textRetries = 0
	st.exhausted = false
	st.treeVer++
	w.notifyStructureUpdated(t)
}

func (w *Workbench) notifyStructureUpdated(t *docTab) {
	if w.omni.open && strings.HasPrefix(w.omni.text, prefixSymbols) && w.activeTab() == t {
		w.omni.stale = true
	}
}

func (w *Workbench) cancelStructureJob(st *tabStructureState) {
	st.gen++
	st.inFlight = false
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
}

// invalidateTabStructure cancels any pending structure refresh for t and
// discards its cached symbols while keeping UI fold preferences intact.
func (w *Workbench) invalidateTabStructure(t *docTab) {
	if t == nil {
		return
	}
	st := &t.structure
	w.cancelStructureJob(st)
	st.symbols = nil
	st.version = 0
	st.source = structureSourceNone
	st.status = structureIdle
	st.errMsg, st.errFull = "", ""
	st.hasResult = false
	st.textRetries = 0
	st.retryVersion = 0
	st.exhausted = false
	st.exhaustedVer = 0
	st.treeVer++
}

// cancelTabStructure discards all cached structure and UI state for a closing
// or replaced tab.
func (w *Workbench) cancelTabStructure(t *docTab) {
	if t == nil {
		return
	}
	w.invalidateTabStructure(t)
	t.csv.reset()
	t.structure.collapsed = nil
	t.structure.previewKey = ""
	// A replaced preview tab keeps its id and restarts treeVer, so the panel
	// could not tell the next file's tree from this one's.
	if w.structure.tabID == t.id {
		w.structure.reset()
	}
}

func (w *Workbench) resetTabStructureStatus(t *docTab, source structureSource, status structureStatus) {
	st := &t.structure
	w.cancelStructureJob(st)
	if st.hasResult || len(st.symbols) > 0 || st.status != status || st.source != source {
		st.symbols = nil
		st.hasResult = false
		st.version = 0
		st.errMsg, st.errFull = "", ""
		st.textRetries = 0
		st.exhausted = false
		st.treeVer++
	}
	st.source = source
	st.status = status
}

// invalidateLSPStructure discards LSP-backed structure caches across all tabs,
// called when the LSP manager stops or restarts.
func (w *Workbench) invalidateLSPStructure() {
	for _, t := range w.tabs {
		if t.structure.source == structureSourceLSP || t.structure.reqSource == structureSourceLSP {
			w.invalidateTabStructure(t)
			w.notifyStructureUpdated(t)
		}
	}
}

// invalidateLSPStructureForLanguages discards LSP-backed structure caches for
// tabs served by any language in langs (for example, when a server becomes Ready).
func (w *Workbench) invalidateLSPStructureForLanguages(langs []string) {
	if len(langs) == 0 {
		return
	}
	for _, t := range w.tabs {
		if isMarkdownTab(t) || !lspEligible(t) {
			continue
		}
		lang := w.lspLanguageForPath(t.path)
		if lang != "" && slices.Contains(langs, lang) {
			w.invalidateTabStructure(t)
			w.notifyStructureUpdated(t)
		}
	}
}

// resetStructureOnWorkspaceChange clears cached structure across tabs and
// resets the structure panel's tree view state when changing or closing a workspace.
func (w *Workbench) resetStructureOnWorkspaceChange() {
	for _, t := range w.tabs {
		w.cancelTabStructure(t)
	}
	w.structure.reset()
}

// reset forgets the tree shown and its selection, folds and scroll position.
func (ps *structurePanelState) reset() {
	ps.outline.Open.Clear()
	ps.outline.List.ScrollTo(0, ui.Start)
	ps.selected = -1
	ps.doubled = false
	ps.tabID = 0
	ps.treeVer = 0
	ps.roots = nil
	ps.nodes = nil
	ps.pathToKey = nil
	ps.hasBranches = false
	ps.lastActiveKey = ""
	ps.lastTabID = 0
	ps.outlineGen++
}

func shortStructureError(raw string) string {
	s := singleLineText(raw)
	if utf8.RuneCountInString(s) > maxStructureErrRunes {
		runes := []rune(s)
		return string(runes[:maxStructureErrRunes-1]) + "…"
	}
	return s
}

// --- Markdown preview anchor resolution ---

func formatMarkdownLineAnchor(line int) string {
	return mdLineAnchorPrefix + strconv.Itoa(line)
}

func parseMarkdownLineAnchor(name string) (int, bool) {
	rest, ok := strings.CutPrefix(name, mdLineAnchorPrefix)
	if !ok {
		return 0, false
	}
	line, err := strconv.Atoi(rest)
	if err != nil || line < 1 {
		return 0, false
	}
	return line, true
}

// findHeadingBlockAtLine returns the index of the parser.Heading block in d
// whose Start offset falls on 1-based targetLine, or -1 if none exists.
func findHeadingBlockAtLine(d *parser.Document, targetLine int) int {
	if d == nil || targetLine < 1 {
		return -1
	}
	src := d.Source()
	line := 1
	pos := 0
	for i := 1; i < d.Len(); i++ {
		b := d.Block(i)
		if b.Kind != parser.Heading {
			continue
		}
		start := min(max(b.Start, 0), len(src))
		if start < pos {
			line, pos = 1, 0
		}
		for pos < start {
			switch src[pos] {
			case '\n':
				line++
				pos++
			case '\r':
				line++
				pos++
				if pos < start && src[pos] == '\n' {
					pos++
				}
			default:
				pos++
			}
		}
		if line == targetLine {
			return i
		}
		if line > targetLine {
			return -1
		}
	}
	return -1
}

// findSymbolLineByAnchor finds the 1-based line of the heading matching anchor
// name (supporting deduplicated slugs such as "foo-1"), or 0 when not found.
func findSymbolLineByAnchor(symbols []outline.Symbol, name string) int {
	want := strings.TrimPrefix(name, "#")
	if decoded, err := url.PathUnescape(want); err == nil {
		want = decoded
	}
	want = strings.ToLower(want)
	if want == "" {
		return 0
	}
	var walk func([]outline.Symbol) int
	walk = func(level []outline.Symbol) int {
		for i := range level {
			if level[i].Anchor == want && level[i].Line > 0 {
				return level[i].Line
			}
			if line := walk(level[i].Children); line > 0 {
				return line
			}
		}
		return 0
	}
	return walk(symbols)
}

// resolveMarkdownAnchorBlock resolves internal "\x00line:<n>" jump anchors and
// deduplicated heading slugs (such as "#foo-1") for MyGo's markdown.Options.AnchorBlock.
func (w *Workbench) resolveMarkdownAnchorBlock(t *docTab, d *parser.Document, name string) int {
	if d == nil || name == "" {
		return -1
	}
	if line, ok := parseMarkdownLineAnchor(name); ok {
		return findHeadingBlockAtLine(d, line)
	}
	var symbols []outline.Symbol
	if t != nil && t.structure.source == structureSourceMarkdown && t.structure.hasResult &&
		t.st != nil && t.st.Buffer != nil && t.structure.version == t.st.Buffer.Version() {
		symbols = t.structure.symbols
	} else {
		symbols = outline.Markdown(d.Source())
	}
	if line := findSymbolLineByAnchor(symbols, name); line > 0 {
		return findHeadingBlockAtLine(d, line)
	}
	return -1
}

// --- Navigation ---

// jumpToOutlineSymbol navigates t to sym in its current display mode:
//   - Edit mode: moves caret to Select.Start, reveals it, and focuses the editor.
//   - Split mode: moves caret and focuses the editor, and scrolls the Markdown
//     preview to the heading while suppressing proportional scroll override.
//   - Preview mode: scrolls only the Markdown preview without switching modes.
func (w *Workbench) jumpToOutlineSymbol(t *docTab, sym outline.Symbol) {
	if !w.hasTab(t) || t.kind != kindText || t.st == nil || t.st.Buffer == nil {
		return
	}
	w.activate(t.id, true)
	if t.mdMode == mdModePreview && (isSVGTab(t) || isCSVTab(t)) {
		// An SVG or table preview has nowhere to scroll to: show the source.
		t.mdMode = mdModeEdit
	}
	if t.mdMode == mdModePreview {
		if isMarkdownTab(t) && sym.Line > 0 {
			w.scrollMarkdownPreviewToLine(t, sym.Line, false)
		}
		return
	}
	w.nav.Visit(w.place())
	start := min(max(sym.Select.Start, 0), t.st.Buffer.Len())
	t.st.GoTo(t.st.Buffer.Pos(start))
	t.focusEditor = true
	if t.mdMode == mdModeSplit && isMarkdownTab(t) && sym.Line > 0 {
		w.scrollMarkdownPreviewToLine(t, sym.Line, true)
	}
}

func (w *Workbench) jumpToStructureNode(c *ui.Context, t *docTab, key string) {
	node := w.structure.nodes[key]
	if node == nil {
		return
	}
	t.structure.previewKey = key
	w.structure.lastActiveKey = key
	w.jumpToOutlineSymbol(t, node.sym)
	if c != nil && t.mdMode != mdModePreview {
		t.editorHandle.Focus(c)
	}
}

// --- Tree flattening & panel view ---

func formatIndexPath(path []int) string {
	if len(path) == 0 {
		return ""
	}
	var b strings.Builder
	for i, idx := range path {
		if i > 0 {
			b.WriteByte('/')
		}
		b.WriteString(strconv.Itoa(idx))
	}
	return b.String()
}

func structureSymbolSig(kind outline.Kind, name string) string {
	return strconv.Itoa(int(kind)) + ":" + name
}

func structureNodeKey(parentKey, sig string, occ int) string {
	return parentKey + "/" + sig + "#" + strconv.Itoa(occ)
}

func buildStructureTree(symbols []outline.Symbol) (roots []string, nodes map[string]*structureNode, pathToKey map[string]string, hasBranches bool) {
	nodes = make(map[string]*structureNode)
	pathToKey = make(map[string]string)
	var walk func(level []outline.Symbol, parentKey string, parentPath []int, depth int) []string
	walk = func(level []outline.Symbol, parentKey string, parentPath []int, depth int) []string {
		if len(level) == 0 {
			return nil
		}
		seen := make(map[string]int, len(level))
		keys := make([]string, 0, len(level))
		for i := range level {
			sym := level[i]
			sig := structureSymbolSig(sym.Kind, sym.Name)
			occ := seen[sig]
			seen[sig] = occ + 1
			key := structureNodeKey(parentKey, sig, occ)
			p := append(slices.Clone(parentPath), i)
			kids := walk(sym.Children, key, p, depth+1)
			if len(kids) > 0 {
				hasBranches = true
			}
			nodes[key] = &structureNode{
				key:      key,
				sym:      sym,
				parent:   parentKey,
				children: kids,
				depth:    depth,
				path:     p,
			}
			pathToKey[formatIndexPath(p)] = key
			keys = append(keys, key)
		}
		return keys
	}
	roots = walk(symbols, "", nil, 0)
	return roots, nodes, pathToKey, hasBranches
}

func (ps *structurePanelState) children(key string) []string {
	if n := ps.nodes[key]; n != nil && len(n.children) > 0 {
		return n.children
	}
	return nil
}

// visibleKeyFor returns key if all of its ancestors are expanded, or the
// highest collapsed ancestor so the highlight remains visible when folded.
func (ps *structurePanelState) visibleKeyFor(key string) string {
	if key == "" || ps.nodes[key] == nil {
		return ""
	}
	var chain []string
	for k := key; k != ""; {
		n := ps.nodes[k]
		if n == nil {
			break
		}
		chain = append(chain, k)
		k = n.parent
	}
	for i := len(chain) - 1; i >= 0; i-- {
		k := chain[i]
		if i > 0 && !ps.outline.Open.Has(k) {
			return k
		}
	}
	return key
}

// rowIndexOf returns the visible row index of target in the current open tree,
// or -1 if not visible.
func (ps *structurePanelState) rowIndexOf(target string) int {
	if target == "" {
		return -1
	}
	idx := 0
	var walk func([]string) int
	walk = func(keys []string) int {
		for _, k := range keys {
			if k == target {
				return idx
			}
			idx++
			if n := ps.nodes[k]; n != nil && len(n.children) > 0 && ps.outline.Open.Has(k) {
				if found := walk(n.children); found >= 0 {
					return found
				}
			}
		}
		return -1
	}
	return walk(ps.roots)
}

func (w *Workbench) syncStructureCollapsed(t *docTab) {
	ps := &w.structure
	if t == nil || ps.tabID != t.id || len(ps.nodes) == 0 {
		return
	}
	for k, n := range ps.nodes {
		if len(n.children) == 0 {
			continue
		}
		if ps.outline.Open.Has(k) {
			delete(t.structure.collapsed, k)
		} else {
			if t.structure.collapsed == nil {
				t.structure.collapsed = make(map[string]bool)
			}
			t.structure.collapsed[k] = true
		}
	}
}

func (w *Workbench) syncStructureTree(t *docTab, snap structureSnapshot) {
	ps := &w.structure
	if ps.tabID != 0 {
		if prev := w.tab(ps.tabID); prev != nil {
			w.syncStructureCollapsed(prev)
		}
	}
	needRebuild := ps.tabID != t.id || ps.treeVer != t.structure.treeVer || (len(snap.Symbols) > 0 && len(ps.roots) == 0)
	if !needRebuild {
		return
	}
	ps.roots, ps.nodes, ps.pathToKey, ps.hasBranches = buildStructureTree(snap.Symbols)
	ps.tabID = t.id
	ps.treeVer = t.structure.treeVer
	ps.outline.Open.Clear()
	for k, n := range ps.nodes {
		if len(n.children) > 0 && !t.structure.collapsed[k] {
			ps.outline.Open.Add(k)
		}
	}
	ps.outlineGen++
	if ps.lastTabID != t.id {
		ps.lastTabID = t.id
		ps.lastActiveKey = ""
		ps.selected = -1
		ps.outline.List.Choose(-1)
		ps.outline.List.ScrollTo(0, ui.Start)
	}
}

func (w *Workbench) collapseAllStructure() {
	ps := &w.structure
	ps.outline.Open.Clear()
	if t := w.tab(ps.tabID); t != nil {
		if t.structure.collapsed == nil {
			t.structure.collapsed = make(map[string]bool)
		}
		for k, n := range ps.nodes {
			if len(n.children) > 0 {
				t.structure.collapsed[k] = true
			}
		}
	}
	ps.outlineGen++
}

func (w *Workbench) activeStructureKey(t *docTab, snap structureSnapshot) string {
	ps := &w.structure
	if t == nil || len(snap.Symbols) == 0 {
		return ""
	}
	if t.mdMode == mdModePreview {
		return ps.visibleKeyFor(t.structure.previewKey)
	}
	if t.st == nil {
		return ""
	}
	path := outline.Enclosing(snap.Symbols, t.st.Cursor())
	if len(path) == 0 {
		return ""
	}
	return ps.visibleKeyFor(ps.pathToKey[formatIndexPath(path)])
}

// structurePanel renders the right-side Structure panel showing headings for
// Markdown files and LSP document symbols for code files.
func (w *Workbench) structurePanel(c *ui.Context, p *theme.Palette, width float32) {
	ps := &w.structure
	if ps.tabID != 0 {
		if prev := w.tab(ps.tabID); prev != nil {
			w.syncStructureCollapsed(prev)
		}
	}
	t := w.activeTab()
	var snap structureSnapshot
	hasText := t != nil && t.kind == kindText && t.st != nil && t.st.Buffer != nil
	if hasText {
		snap = w.tabStructure(t)
		if len(snap.Symbols) > 0 {
			w.syncStructureTree(t, snap)
		}
	}
	canCollapse := hasText && len(snap.Symbols) > 0 && ps.hasBranches

	ui.Column(c.Key("structure-panel")).Width(width).Shrink(0).MinHeight(0).AlignItems(ui.Stretch).
		Background(p.CanvasFill()).Role(ui.RoleComplementary).Label(locales.ViewStructure()).Children(func() {
		ui.Row(c).Height(theme.DockHeadHeight).Shrink(0).Padding(0, theme.Space8, 0, theme.Space10).Gap(theme.Space4).
			BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
			ui.Text(c, locales.ViewStructure()).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).
				TextColor(p.Text).Padding(0, 0, 0, theme.Space4).SingleLine()
			ui.Spacer(c)
			ui.Row(c).Children(func() {
				IconButton{
					Icon:     icons.CollapseAll,
					Label:    locales.ActionCollapseAll(),
					Disabled: !canCollapse,
				}.Build(c.Key("structure-collapse")).OnClick(w.collapseAllStructure)
				IconButton{
					Icon:  icons.Close,
					Label: locales.ActionCloseStructure(),
					Keys:  w.shortcut("view.structure"),
				}.Build(c.Key("structure-close")).OnClick(func() { *w.structureOpenFor(t) = false })
			})
		})

		if !hasText {
			if t != nil && t.kind == kindLoading {
				structureEmptyState(c, p, locales.StructureLoading(), "", true)
			} else {
				structureEmptyState(c, p, locales.StructureEmptyNoFile(), "", false)
			}
			return
		}
		if len(snap.Symbols) == 0 {
			w.structureEmptyForSnapshot(c, p, t, snap)
			return
		}
		w.structureTreeView(c, p, t, snap)
	})
}

func (w *Workbench) structureEmptyForSnapshot(c *ui.Context, p *theme.Palette, t *docTab, snap structureSnapshot) {
	switch snap.Status {
	case structureLoading:
		structureEmptyState(c, p, locales.StructureLoading(), "", true)
	case structureNoLSP:
		structureEmptyState(c, p, locales.StructureNoLSP(), "", false)
	case structureUnsupported:
		structureEmptyState(c, p, locales.StructureUnsupported(), "", false)
	case structureError:
		structureEmptyState(c, p, locales.StructureError(snap.Err), t.structure.errFull, false)
	default:
		if snap.Source == structureSourceMarkdown {
			structureEmptyState(c, p, locales.StructureEmptyMarkdown(), "", false)
		} else {
			structureEmptyState(c, p, locales.StructureEmptySymbols(), "", false)
		}
	}
}

func structureEmptyState(c *ui.Context, p *theme.Palette, text, tip string, loading bool) {
	box := ui.Column(c).Grow(1).MinHeight(0).Center().Gap(theme.Space6).Padding(theme.Space20)
	if tip != "" {
		box.Tooltip(tip)
	}
	box.Children(func() {
		if loading {
			ui.Spinner(c).FontSize(theme.IconSize).TextColor(p.Text3).Label(text)
		}
		ui.Text(c, text).FontSize(theme.FontSmall).TextColor(p.Text3).TextAlign(ui.Center)
	})
}

func (w *Workbench) structureTreeView(c *ui.Context, p *theme.Palette, t *docTab, snap structureSnapshot) {
	ps := &w.structure
	ps.outline.List.Selected = &ps.selected
	ps.outline.Generation = ps.outlineGen
	ps.outline.List.Label = func(i int) string {
		if i < 0 || i >= ps.outline.Rows() {
			return ""
		}
		if n := ps.nodes[ps.outline.Item(i)]; n != nil {
			return n.sym.Name
		}
		return ""
	}
	ps.outline.Prefix = func(r ui.OutlineRow) { treePrefix(c, p, r) }
	ps.doubled = false

	outlineFocused := ps.outline.List.Handle.FocusWithin(c)
	if !outlineFocused {
		activeKey := w.activeStructureKey(t, snap)
		rowIdx := ps.rowIndexOf(activeKey)
		if ps.selected != rowIdx {
			ps.outline.List.Choose(rowIdx)
		}
		if activeKey != ps.lastActiveKey {
			ps.lastActiveKey = activeKey
			if rowIdx >= 0 {
				ps.outline.List.ScrollIntoView(rowIdx)
			}
		}
	}

	var outlineEl ui.Element
	ui.Themed(c, theme.Tree(c.Theme(), p)).Grow(1).MinHeight(0).AlignItems(ui.Stretch).
		Background(ui.Transparent).Children(func() {
		outlineEl = ui.Outline(c.Key("structure-outline"), &ps.outline, ps.roots, ps.children, func(key string) {
			w.structureRow(c, p, t, key)
		}).Grow(1).Padding(theme.Space4, theme.ScrollbarGutter, theme.Space6, theme.Space6).Label(locales.ViewStructure())
	})

	if outlineEl.Submitted() && !ps.doubled {
		if ps.selected >= 0 && ps.selected < ps.outline.Rows() {
			w.jumpToStructureNode(c, t, ps.outline.Item(ps.selected))
		}
	} else if t.mdMode != mdModePreview && ps.outline.List.Shortcut(c, 0, ui.KeyEscape) {
		t.focusEditor = true
		t.editorHandle.Focus(c)
	}
	w.syncStructureCollapsed(t)
}

func (w *Workbench) structureRow(c *ui.Context, p *theme.Palette, t *docTab, key string) {
	ps := &w.structure
	node := ps.nodes[key]
	if node == nil {
		return
	}
	sym := node.sym
	detail := singleLineText(sym.Detail)
	selected := ps.selected >= 0 && ps.selected < ps.outline.Rows() && ps.outline.Item(ps.selected) == key
	row := ui.Row(c).Grow(1).MinWidth(0).Height(theme.TreeRowHeight).Gap(theme.Space6).
		Padding(0, theme.Space8, 0, theme.Space6).AlignItems(ui.Center).
		FontSize(theme.FontBody).TextColor(p.Text).Cursor(ui.CursorPointer).
		Tooltip(symbolTooltip(sym.Name, detail))
	iconColor := outlineKindColor(sym.Kind, p)
	nameColor := p.Text
	if selected {
		iconColor = p.AccentText
		nameColor = p.AccentText
	}
	row.Children(func() {
		ui.Icon(c, outlineKindIcon(sym.Kind)).FontSize(theme.CompletionIconSize).
			TextColor(iconColor).Shrink(0)
		name := symbolText(c, p, sym.Name, nil, detail, theme.FontCaption).TextColor(nameColor)
		if selected {
			name.FontWeight(theme.WeightSemibold)
		}
	})
	switch {
	case row.RowDoubleClicked():
		ps.doubled = true
		w.jumpToStructureNode(c, t, key)
	case row.RowClicked():
		w.jumpToStructureNode(c, t, key)
	}
}

func outlineKindIcon(k outline.Kind) *ui.SVG {
	switch k {
	case outline.KindHeading:
		return icons.KindConstant
	case outline.KindFunction, outline.KindMethod, outline.KindConstructor:
		return icons.KindFunction
	case outline.KindVariable, outline.KindArray:
		return icons.KindVariable
	case outline.KindField, outline.KindProperty, outline.KindEnumMember:
		return icons.KindField
	case outline.KindFile, outline.KindModule, outline.KindNamespace, outline.KindPackage:
		return icons.KindModule
	case outline.KindInterface:
		return icons.KindInterface
	case outline.KindClass, outline.KindStruct, outline.KindEnum, outline.KindObject, outline.KindTypeParameter:
		return icons.KindType
	case outline.KindConstant, outline.KindNumber, outline.KindBoolean:
		return icons.KindConstant
	case outline.KindKey, outline.KindOperator:
		return icons.KindKeyword
	case outline.KindEvent:
		return icons.KindSnippet
	default:
		return icons.KindText
	}
}

func outlineKindColor(k outline.Kind, p *theme.Palette) ui.Color {
	switch k {
	case outline.KindHeading:
		return p.Syntax.Function
	case outline.KindFunction, outline.KindMethod, outline.KindConstructor:
		return p.Syntax.Function
	case outline.KindVariable:
		return p.Modified
	case outline.KindField, outline.KindProperty, outline.KindEnumMember:
		return p.Syntax.Type
	case outline.KindFile, outline.KindModule, outline.KindNamespace, outline.KindPackage:
		return p.Syntax.String
	case outline.KindClass, outline.KindInterface, outline.KindStruct, outline.KindEnum, outline.KindArray, outline.KindObject, outline.KindTypeParameter:
		return p.Syntax.Type
	case outline.KindConstant, outline.KindNumber, outline.KindBoolean:
		return p.Syntax.Number
	case outline.KindString:
		return p.Syntax.String
	case outline.KindKey, outline.KindOperator:
		return p.Syntax.Keyword
	case outline.KindEvent:
		return p.AccentText
	default:
		return p.Text3
	}
}
