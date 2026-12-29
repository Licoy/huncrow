package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

const (
	definitionTimeout      = 10 * time.Second
	referencesTimeout      = 30 * time.Second
	implementationTimeout  = 30 * time.Second
	definitionPendingDelay = 300 * time.Millisecond
	definitionResultTTL    = 2 * time.Second
)

// defPhase is the lifecycle phase of an inline go-to-definition feedback popover.
type defPhase int

const (
	defIdle defPhase = iota
	defWaiting
	defPending
	defEmpty
	defTimeout
	defError
	defPeeking
)

// lookupKind is what a symbol lookup asks the language server for.
type lookupKind int

const (
	lookupDefinition lookupKind = iota
	lookupUsages
	lookupImplementation
	lookupPeekDefinition
	lookupPeekImplementation
)

// lookupText holds the user-facing wording of one kind of symbol lookup.
type lookupText struct {
	pending, timeout, empty func() string
	noServer                func() string // no language server takes the request
	unsupported             func() string // nil reports it as any other error
	emptyBusy               func(server, title string) string
	failed                  func(err string) string
	title                   func(count int) string
}

var lookupTexts = [...]lookupText{
	lookupDefinition: {
		pending: locales.LspDefinitionPending, timeout: locales.LspDefinitionTimeout,
		empty: locales.LspNoDefinition, noServer: locales.LspNoDefinition,
		emptyBusy: locales.LspNoDefinitionBusy, failed: locales.LspDefinitionFailed,
		title: locales.LspDefinitionsTitle,
	},
	lookupUsages: {
		pending: locales.LspUsagesPending, timeout: locales.LspUsagesTimeout,
		empty: locales.LspNoUsages, noServer: locales.LspNoUsages,
		emptyBusy: locales.LspNoUsagesBusy, failed: locales.LspUsagesFailed,
		title: locales.LspUsagesTitle,
	},
	lookupImplementation: {
		pending: locales.LspImplementationPending, timeout: locales.LspImplementationTimeout,
		empty: locales.LspNoImplementation, noServer: locales.LspImplementationNoServer,
		unsupported: locales.LspImplementationUnsupported,
		emptyBusy:   locales.LspNoImplementationBusy, failed: locales.LspImplementationFailed,
		title: locales.LspImplementationsTitle,
	},
}

func (k lookupKind) peek() bool { return k == lookupPeekDefinition || k == lookupPeekImplementation }

func (k lookupKind) text() *lookupText {
	switch k {
	case lookupPeekDefinition:
		return &lookupTexts[lookupDefinition]
	case lookupPeekImplementation:
		return &lookupTexts[lookupImplementation]
	}
	return &lookupTexts[k]
}

// defState is a UI-independent state machine tracking the timing, generation,
// and result feedback of a symbol lookup.
type defState struct {
	gen        uint64
	phase      defPhase
	startedAt  time.Time
	expireAt   time.Time
	tab        *docTab
	offset     int
	cursorPos  int
	bufVersion uint64
	message    string
	tooltip    string
	kind       lookupKind
	peek       *symbolPeek
	// shown is the phase last shown in the editor's hover card.
	shown defPhase
}

func (s *defState) begin(now time.Time, tab *docTab, offset, cursorPos int, bufVersion uint64, kind lookupKind) uint64 {
	s.gen++
	s.phase = defWaiting
	s.kind = kind
	s.peek = nil
	if kind.peek() {
		s.peek = &symbolPeek{source: tab.st, path: tab.path}
	}
	s.shown = defIdle
	s.startedAt = now
	s.expireAt = time.Time{}
	s.tab = tab
	s.offset = offset
	s.cursorPos = cursorPos
	s.bufVersion = bufVersion
	s.message = ""
	s.tooltip = ""
	return s.gen
}

func (s *defState) showNoServer(now time.Time, tab *docTab, offset, cursorPos int, bufVersion uint64, kind lookupKind) {
	s.gen++
	s.phase = defEmpty
	s.kind = kind
	s.shown = defIdle
	s.startedAt = time.Time{}
	s.expireAt = now.Add(definitionResultTTL)
	s.tab = tab
	s.offset = offset
	s.cursorPos = cursorPos
	s.bufVersion = bufVersion
	s.message = kind.text().noServer()
	s.tooltip = ""
}

// switchToUsages marks an in-flight definition lookup that fell back to
// finding usages, so pending and result feedback use the usages wording.
func (s *defState) switchToUsages(gen uint64) {
	if gen != s.gen || !s.inFlight() {
		return
	}
	s.kind = lookupUsages
	if s.phase == defPending {
		s.message = s.kind.text().pending()
	}
}

func (s *defState) tick(now time.Time) bool {
	switch {
	case s.phase == defWaiting && !now.Before(s.startedAt.Add(definitionPendingDelay)):
		s.phase = defPending
		s.message = s.kind.text().pending()
		return true
	case s.isResult() && !s.expireAt.IsZero() && !now.Before(s.expireAt):
		s.clear()
		return true
	default:
		return false
	}
}

func (s *defState) nextWakeup(now time.Time) (time.Duration, bool) {
	switch {
	case s.phase == defWaiting:
		return max(0, s.startedAt.Add(definitionPendingDelay).Sub(now)), true
	case s.isResult() && !s.expireAt.IsZero():
		return max(0, s.expireAt.Sub(now)), true
	default:
		return 0, false
	}
}

func (s *defState) finishFound(gen uint64) bool {
	if gen != s.gen {
		return false
	}
	s.clear()
	return true
}

func (s *defState) finishEmpty(gen uint64, now time.Time, serverName string, progress []lsp.Progress) bool {
	if gen != s.gen {
		return false
	}
	s.phase = defEmpty
	s.startedAt = time.Time{}
	s.expireAt = now.Add(definitionResultTTL)
	s.tooltip = ""
	if serverName != "" && len(progress) > 0 {
		if title := singleLineText(progress[len(progress)-1].Title); title != "" {
			s.message = s.kind.text().emptyBusy(serverName, title)
			return true
		}
	}
	s.message = s.kind.text().empty()
	return true
}

// finishUnsupported reports that the server does not offer this lookup.
func (s *defState) finishUnsupported(gen uint64, now time.Time) bool {
	if !s.finishEmpty(gen, now, "", nil) {
		return false
	}
	s.message = s.kind.text().unsupported()
	return true
}

func (s *defState) finishTimeout(gen uint64, now time.Time) bool {
	if gen != s.gen {
		return false
	}
	s.phase = defTimeout
	s.startedAt = time.Time{}
	s.expireAt = now.Add(definitionResultTTL)
	s.message = s.kind.text().timeout()
	s.tooltip = ""
	return true
}

func (s *defState) finishError(gen uint64, now time.Time, errMsg string) bool {
	if gen != s.gen {
		return false
	}
	s.phase = defError
	s.startedAt = time.Time{}
	s.expireAt = now.Add(definitionResultTTL)
	full := strings.TrimSpace(errMsg)
	s.message = s.kind.text().failed(singleLineText(full))
	s.tooltip = full
	return true
}

func (s *defState) cancel() {
	s.gen++
	s.clear()
}

func (s *defState) dismissResult() {
	if s.isResult() {
		s.clear()
	}
}

func (s *defState) clear() {
	s.phase = defIdle
	s.shown = defIdle
	s.startedAt = time.Time{}
	s.expireAt = time.Time{}
	s.tab = nil
	s.peek = nil
	s.message = ""
	s.tooltip = ""
	s.kind = lookupDefinition
}

func (s *defState) inFlight() bool {
	return s.phase == defWaiting || s.phase == defPending
}

func (s *defState) isResult() bool {
	return s.phase == defEmpty || s.phase == defTimeout || s.phase == defError
}

func (s *defState) showPopover() bool {
	return s.phase == defPending || s.isResult()
}

func (s *defState) showStatus() bool {
	return s.phase == defPending
}

func (s *defState) popoverKey() string {
	if s.phase == defPending {
		return "definition-pending"
	}
	return "definition-empty"
}

// defTarget is one candidate location shown in the multi-definition picker.
type defTarget struct {
	loc     lsp.Location
	line    int // 1-based line number
	preview string
}

// defPicker holds state for the popover choosing between several locations
// of a symbol lookup.
type defPicker struct {
	open  bool
	kind  lookupKind
	items []defTarget
	sel   int
	list  ui.ListState
}

func (w *Workbench) cancelDefinition() {
	w.lsp.def.cancel()
	if w.lsp.defCancel != nil {
		w.lsp.defCancel()
		w.lsp.defCancel = nil
	}
}

func (w *Workbench) lspStatusForTab(t *docTab) (lsp.ServerStatus, bool) {
	if !lspEligible(t) {
		return lsp.ServerStatus{}, false
	}
	return selectLSPStatusForLang(w.lsp.statuses, w.lspLanguageForPath(t.path))
}

// goToDefinition requests definition locations at offset in t. At a
// declaration, where the definition is the symbol itself, it lists the
// symbol's usages instead.
func (w *Workbench) goToDefinition(t *docTab, offset int) {
	w.lookupSymbol(t, offset, lookupDefinition)
}

// findUsages lists the usages of the symbol at offset in t.
func (w *Workbench) findUsages(t *docTab, offset int) {
	w.lookupSymbol(t, offset, lookupUsages)
}

func (w *Workbench) findUsagesInActiveTab() {
	if t := w.activeTab(); t != nil && t.st != nil {
		w.findUsages(t, t.st.Cursor())
	}
}

// goToImplementation goes to the implementation of the symbol at offset in t,
// or lists them when there are several.
func (w *Workbench) goToImplementation(t *docTab, offset int) {
	w.lookupSymbol(t, offset, lookupImplementation)
}

func (w *Workbench) goToImplementationInActiveTab() {
	if t := w.activeTab(); t != nil && t.st != nil {
		w.goToImplementation(t, t.st.Cursor())
	}
}

func (w *Workbench) lookupSymbol(t *docTab, offset int, kind lookupKind) {
	if !lspEligible(t) {
		return
	}
	w.syncTabDocument(t)
	w.cancelDefinition()
	w.lsp.defPicker.open = false

	if !w.canRequestDefinition(t) {
		if kind != lookupDefinition && kind != lookupPeekDefinition {
			w.lsp.def.showNoServer(time.Now(), t, offset, t.st.Cursor(), t.st.Buffer.Version(), kind)
			return
		}
		w.goToSameFileDefinition(t, offset, kind)
		return
	}

	if kind.peek() {
		w.queryPeek(t, kind)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	w.lsp.defCancel = cancel
	gen := w.lsp.def.begin(time.Now(), t, offset, t.st.Cursor(), t.st.Buffer.Version(), kind)
	lspGen := w.lsp.gen
	mgr := w.lsp.mgr
	path := t.path
	loadOpts := document.LoadOptions{Fallback: w.fallbackEncoding()}
	ws := w.ws
	style := w.pathStyle()

	// Capture snapshots of open buffers so preview extraction uses unsaved
	// text without touching UI state from the background goroutine.
	openTexts := make(map[string]string, len(w.tabs))
	for _, tab := range w.tabs {
		if lspEligible(tab) && tab.access == workspaceDocument {
			openTexts[style.Clean(tab.path)] = tab.st.Buffer.String()
		}
	}

	go func() {
		defer cancel()
		res := lookupLocations(ctx, mgr, style, path, offset, kind, func() {
			w.update(func() { w.lsp.def.switchToUsages(gen) })
		})
		if res.canceled {
			return
		}
		var targets []defTarget
		if res.err == nil && !res.timedOut && len(res.locs) > 1 {
			targets = buildDefTargets(res.locs, openTexts, loadOpts, ws)
		}

		w.update(func() { w.finishLookup(t, lspGen, gen, res, targets) })
	}()
}

// finishLookup shows the requested preview, jump, list or feedback for the
// lookup started in t. Results of a superseded lookup are dropped.
func (w *Workbench) finishLookup(t *docTab, lspGen, gen uint64, res lookupResult, targets []defTarget) {
	if lspGen != w.lsp.gen || gen != w.lsp.def.gen || !w.hasTab(t) {
		return
	}
	w.lsp.defCancel = nil
	d := &w.lsp.def
	if d.kind.peek() && !w.lookupCurrent() {
		w.cancelDefinition()
		return
	}
	d.kind = res.kind
	doneAt := time.Now()
	if res.timedOut {
		d.finishTimeout(gen, doneAt)
		return
	}
	if res.err != nil {
		if errors.Is(res.err, lsp.ErrUnsupported) && res.kind.text().unsupported != nil {
			d.finishUnsupported(gen, doneAt)
			return
		}
		d.finishError(gen, doneAt, res.err.Error())
		return
	}
	if len(res.peek) > 0 {
		w.showPeek(res.peek)
		return
	}
	if len(res.locs) == 0 {
		var serverName string
		var progress []lsp.Progress
		if st, ok := w.lspStatusForTab(t); ok && st.State == lsp.Ready {
			serverName = st.Name
			progress = st.Progress
		}
		d.finishEmpty(gen, doneAt, serverName, progress)
		return
	}
	if !d.finishFound(gen) {
		return
	}
	if len(res.locs) == 1 {
		w.jumpToLocation(res.locs[0])
		return
	}
	w.lsp.defPicker.open = true
	w.lsp.defPicker.kind = res.kind
	w.lsp.defPicker.items = targets
	w.lsp.defPicker.sel = 0
	w.lsp.defPicker.list.ScrollIntoView(0)
}

// symbolLocator is the part of the LSP manager a symbol lookup needs.
type symbolLocator interface {
	Definition(ctx context.Context, path string, offset int) ([]lsp.Location, error)
	References(ctx context.Context, path string, offset int) ([]lsp.Location, error)
	Implementation(ctx context.Context, path string, offset int) ([]lsp.Location, error)
}

// lookupResult is the outcome of a symbol lookup.
type lookupResult struct {
	locs     []lsp.Location
	peek     []lsp.PeekLocation
	kind     lookupKind // what locs are, usages after a definition lookup fell back
	err      error
	timedOut bool
	canceled bool
}

// lookupLocations asks for the locations kind names.
// A go-to-definition lookup that lands on the symbol itself, or finds nothing,
// falls back to usages; onUsages runs when it does. If the server cannot list
// usages, or lists none where no definition was found either, the definition
// result stands.
func lookupLocations(ctx context.Context, l symbolLocator, style fsutil.PathStyle, path string, offset int, kind lookupKind, onUsages func()) lookupResult {
	references := func() lookupResult {
		res := lookupCall(ctx, style, referencesTimeout, func(ctx context.Context) ([]lsp.Location, error) {
			return l.References(ctx, path, offset)
		})
		res.kind = lookupUsages
		return res
	}
	switch kind {
	case lookupUsages:
		return references()
	case lookupImplementation:
		res := lookupCall(ctx, style, implementationTimeout, func(ctx context.Context) ([]lsp.Location, error) {
			return l.Implementation(ctx, path, offset)
		})
		res.kind = lookupImplementation
		return res
	}
	def := lookupCall(ctx, style, definitionTimeout, func(ctx context.Context) ([]lsp.Location, error) {
		return l.Definition(ctx, path, offset)
	})
	if def.canceled || def.timedOut || def.err != nil || !atDeclaration(style, path, offset, def.locs) {
		return def
	}
	if onUsages != nil {
		onUsages()
	}
	refs := references()
	switch {
	case refs.canceled || refs.timedOut:
		return refs
	case refs.err != nil, len(refs.locs) == 0 && len(def.locs) == 0:
		return def
	}
	return refs
}

func lookupCall(ctx context.Context, style fsutil.PathStyle, timeout time.Duration, call func(context.Context) ([]lsp.Location, error)) lookupResult {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	locs, err := call(callCtx)
	switch {
	case ctx.Err() != nil:
		return lookupResult{canceled: true}
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded):
		return lookupResult{timedOut: true}
	case err != nil:
		return lookupResult{err: err}
	}
	return lookupResult{locs: dedupLocationsWithStyle(style, locs)}
}

// atDeclaration reports whether a definition result means the lookup started
// at the declaration itself: no target, or a single target covering offset in
// the same file.
func atDeclaration(style fsutil.PathStyle, path string, offset int, locs []lsp.Location) bool {
	if len(locs) == 0 {
		return true
	}
	loc := locs[0]
	return len(locs) == 1 && style.Equal(loc.Path, path) && loc.Range.Start <= offset && offset <= loc.Range.End
}

func (w *Workbench) canRequestDefinition(t *docTab) bool {
	if w.lsp.mgr == nil || !t.lspOpen {
		return false
	}
	// lspOpen means the document is tracked, including when its server is missing.
	status, ok := selectLSPStatusForLang(w.lsp.mgr.Status(), t.lspLang)
	return ok && (status.State == lsp.Starting || status.State == lsp.Ready)
}

func (w *Workbench) goToSameFileDefinition(t *docTab, offset int, kind lookupKind) {
	st := t.st
	snap := st.Buffer.Snapshot()
	cursor, path := st.Cursor(), t.path
	gen := w.lsp.def.gen
	if kind.peek() {
		gen = w.lsp.def.begin(time.Now(), t, offset, cursor, snap.Version(), kind)
	}
	lang := completionLanguageForPath(path, w.lspLanguageForPath(path))
	ctx, cancel := context.WithCancel(context.Background())
	w.lsp.defCancel = cancel
	go func() {
		defer cancel()
		start, end, ok := kind.sameFileDefinition(snap.String(), offset, func(word string) bool {
			return completion.IsKeyword(lang, word)
		})
		if ctx.Err() != nil {
			return
		}
		w.updateLive(func() {
			if gen != w.lsp.def.gen {
				return
			}
			w.lsp.defCancel = nil
			if w.activeTab() != t || t.path != path || t.st != st || st.Buffer.Version() != snap.Version() || st.Cursor() != cursor {
				w.cancelDefinition()
				return
			}
			if !ok {
				w.lsp.def.showNoServer(time.Now(), t, offset, cursor, snap.Version(), kind)
				return
			}
			if kind.peek() {
				a, b := snap.Pos(start), snap.Pos(end)
				w.showPeek([]lsp.PeekLocation{{
					Path: path, Encoding: lsp.PositionUTF8,
					Start: lsp.Position{Line: a.Line, Character: a.Col},
					End:   lsp.Position{Line: b.Line, Character: b.Col},
				}})
				return
			}
			w.nav.Visit(w.place())
			applyByteRange(st, lsp.Range{Start: start, End: end})
		})
	}()
}

func (w *Workbench) lookupCurrent() bool {
	d := &w.lsp.def
	t := d.tab
	return t != nil && w.hasTab(t) && w.activeTab() == t && t.st != nil &&
		t.st.Buffer.Version() == d.bufVersion && t.st.Cursor() == d.cursorPos &&
		(d.peek == nil || w.peekCurrent(d.peek))
}

// syncDefinitionFeedback cancels or clears definition feedback when the active
// tab, buffer version, or cursor changes, advances pending/expiry timers,
// shows the feedback as the editor's hover card at the symbol, and schedules
// the next UI wakeup.
func (w *Workbench) syncDefinitionFeedback(c *ui.Context) {
	d := &w.lsp.def
	if d.phase == defIdle {
		return
	}
	t := d.tab
	if !w.lookupCurrent() {
		if d.inFlight() || d.phase == defPeeking {
			w.cancelDefinition()
		} else {
			d.clear()
		}
		return
	}
	now := c.Now()
	d.tick(now)
	if d.showPopover() && d.shown != d.phase && t.mdMode != mdModePreview {
		// The editor places its hover card at the text and closes it on
		// pointer presses, scrolling, edits and Escape; renderHover draws
		// the feedback into it while t.hover.def holds.
		d.shown = d.phase
		off := max(0, min(d.offset, t.st.Buffer.Len()))
		pos := t.st.Buffer.Pos(off)
		start, end := identRange(t.st.Buffer.Line(pos.Line), pos.Col)
		t.hover.def = true
		// A hover with neither text nor content is never built, so give it
		// empty content.
		t.st.ShowHover(off-pos.Col+start, off-pos.Col+end, "", func(*ui.Context) {})
	}
	if wait, ok := d.nextWakeup(now); ok {
		c.After(wait)
	}
}

// identRange returns the byte range of the identifier around col in line, or
// col..col when there is none.
func identRange(line string, col int) (start, end int) {
	return identRangeMatching(line, col, func(r rune) bool { return r == '$' || definitionIdent(r) })
}

func definitionIdent(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func identRangeMatching(line string, col int, isIdent func(rune) bool) (start, end int) {
	col = max(0, min(col, len(line)))
	start, end = col, col
	for start > 0 {
		r, n := utf8.DecodeLastRuneInString(line[:start])
		if !isIdent(r) {
			break
		}
		start -= n
	}
	for end < len(line) {
		r, n := utf8.DecodeRuneInString(line[end:])
		if !isIdent(r) {
			break
		}
		end += n
	}
	return start, end
}

// Only navigation falls back to the first whole-word occurrence. A peek
// requires a declaration and may show the one under the caret.
func (kind lookupKind) sameFileDefinition(text string, offset int, keywords func(string) bool) (start, end int, ok bool) {
	if offset < 0 || offset > len(text) {
		return 0, 0, false
	}
	for offset > 0 && offset < len(text) && !utf8.RuneStart(text[offset]) {
		offset--
	}
	current, wordEnd := identRangeMatching(text, offset, definitionIdent)
	word := text[current:wordEnd]
	if word == "" || (keywords != nil && keywords(word)) {
		return 0, 0, false
	}
	code := maskDefinitionNonCode(text)
	if code[current:wordEnd] != word {
		return 0, 0, false
	}
	found, declared := firstDefinitionMatch(code, word, keywords)
	if found < 0 || kind.peek() && !declared || !kind.peek() && found == current {
		return 0, 0, false
	}
	return found, found + len(word), true
}

func firstDefinitionMatch(code, word string, keywords func(string) bool) (int, bool) {
	first, lineStart := -1, 0
	for rawLine := range strings.Lines(code) {
		line := strings.TrimRightFunc(rawLine, unicode.IsSpace)
		for i := 0; i < len(line); {
			index := strings.Index(line[i:], word)
			if index < 0 {
				break
			}
			start := i + index
			i = start + len(word)
			before, _ := utf8.DecodeLastRuneInString(line[:start])
			after, _ := utf8.DecodeRuneInString(line[i:])
			if definitionIdent(before) || definitionIdent(after) {
				continue
			}
			if first < 0 {
				first = lineStart + start
			}
			if looksLikeDefinition(line, start, i, keywords) {
				return lineStart + start, true
			}
		}
		lineStart += len(rawLine)
	}
	return first, false
}

// ponytail: declaration shapes only. Use LSP for scope and type resolution.
func looksLikeDefinition(line string, start, end int, keywords func(string) bool) bool {
	after := strings.TrimLeftFunc(line[end:], unicode.IsSpace)
	if after == "" {
		return false
	}
	switch after[0] {
	case '(':
		if strings.HasSuffix(line, ";") {
			return false
		}
	case '=', ';', ',', '[', ')':
	default:
		return false
	}
	return hasDefinitionType(line[:start], keywords)
}

func hasDefinitionType(before string, keywords func(string) bool) bool {
	before = strings.TrimRightFunc(before, unicode.IsSpace)
	for strings.HasSuffix(before, "::") {
		qualifier := strings.TrimRightFunc(strings.TrimSuffix(before, "::"), unicode.IsSpace)
		start, _ := identRangeMatching(qualifier, len(qualifier), definitionIdent)
		if start == len(qualifier) {
			return false
		}
		before = strings.TrimRightFunc(qualifier[:start], unicode.IsSpace)
	}
	typed := strings.TrimRightFunc(before, func(r rune) bool {
		return unicode.IsSpace(r) || r == '*' || r == '&'
	})
	start, _ := identRangeMatching(typed, len(typed), definitionIdent)
	name := typed[start:]
	switch name {
	case "", "return", "co_return", "co_await", "co_yield", "throw", "new", "delete", "sizeof", "alignof", "case", "goto", "else", "do", "yield":
		return false
	}
	r, _ := utf8.DecodeRuneInString(name)
	if unicode.IsDigit(r) {
		return false
	}
	if len(typed) == len(before) || (keywords != nil && keywords(name)) {
		return true
	}
	// An unqualified name preceding * or & could be an expression operand.
	qualifiers := strings.TrimRightFunc(typed[:start], unicode.IsSpace)
	tag, _ := identRangeMatching(qualifiers, len(qualifiers), definitionIdent)
	switch qualifiers[tag:] {
	case "struct", "union", "enum", "class", "typename":
		return true
	}
	return false
}

// maskDefinitionNonCode replaces comments and quoted literals with spaces
// while retaining line breaks and byte positions.
func maskDefinitionNonCode(text string) string {
	var masked strings.Builder
	copied := 0
	for i := 0; i < len(text); {
		n := definitionNonCodeLen(text[i:])
		if n == 0 {
			i++
			continue
		}
		if copied == 0 {
			masked.Grow(len(text))
		}
		masked.WriteString(text[copied:i])
		end := i + n
		for ; i < end; i++ {
			if text[i] == '\n' {
				masked.WriteByte('\n')
			} else {
				masked.WriteByte(' ')
			}
		}
		copied = end
	}
	if copied == 0 {
		return text
	}
	masked.WriteString(text[copied:])
	return masked.String()
}

func definitionNonCodeLen(text string) int {
	switch {
	case strings.HasPrefix(text, "//"):
		if end := strings.IndexByte(text, '\n'); end >= 0 {
			return end
		}
	case strings.HasPrefix(text, "/*"):
		if end := strings.Index(text[2:], "*/"); end >= 0 {
			return end + 4
		}
	case text[0] == '"' || text[0] == '\'':
		for i := 1; i < len(text); i++ {
			switch text[i] {
			case '\n':
				return i
			case '\\':
				i++
			default:
				if text[i] == text[0] {
					return i + 1
				}
			}
		}
	default:
		return 0
	}
	return len(text)
}

// renderDefFeedback draws the pending or result feedback of a lookup into
// the editor's hover panel, styled as the hover card.
func (w *Workbench) renderDefFeedback(c *ui.Context, p *theme.Palette, panel ui.Element) {
	d := &w.lsp.def
	msg := d.message
	theme.ShadowPopover.On(panel, p).Background(p.Elev).Border(theme.Hairline, p.Line).
		Radius(theme.RadiusL).Padding(theme.Space6, theme.Space10).MaxWidth(theme.DefFeedbackMaxWidth).
		Margin(0, 0, theme.Space4, 0).Role(ui.RoleStatus).Label(msg)
	if d.tooltip != "" {
		panel.Tooltip(d.tooltip)
	}
	phase := d.phase
	panel.Children(func() {
		ui.Row(c.Key(d.popoverKey())).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			switch phase {
			case defPending:
				ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.Text2).Label(msg)
				ui.Text(c, msg).FontSize(theme.FontSmall).TextColor(p.Text).SingleLine()
			case defError:
				ui.Text(c, msg).FontSize(theme.FontSmall).TextColor(p.Deleted).SingleLine()
			default:
				ui.Text(c, msg).FontSize(theme.FontSmall).TextColor(p.Text2).SingleLine()
			}
		})
	})
}

// dedupLocations removes duplicate definition locations while preserving order.
func dedupLocations(locs []lsp.Location) []lsp.Location {
	return dedupLocationsWithStyle(fsutil.LocalStyle(), locs)
}

func dedupLocationsWithStyle(style fsutil.PathStyle, locs []lsp.Location) []lsp.Location {
	if len(locs) <= 1 {
		return locs
	}
	out := make([]lsp.Location, 0, len(locs))
	for _, loc := range locs {
		dup := false
		for _, prev := range out {
			if style.Equal(prev.Path, loc.Path) && prev.Range == loc.Range {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, loc)
		}
	}
	return out
}

func buildDefTargets(locs []lsp.Location, openTexts map[string]string, opts document.LoadOptions, ws *workspace.Workspace) []defTarget {
	style := fsutil.LocalStyle()
	if ws != nil {
		style = ws.Style()
	}
	cache := make(map[string]string, len(locs))
	textFor := func(p string) string {
		clean := style.Clean(p)
		if s, ok := openTexts[clean]; ok {
			return s
		}
		if s, ok := cache[clean]; ok {
			return s
		}
		doc, err := locationFile(ws, p).Load(opts)
		if err != nil || doc == nil || doc.Kind != document.Text {
			cache[clean] = ""
			return ""
		}
		cache[clean] = doc.Text
		return doc.Text
	}

	targets := make([]defTarget, 0, len(locs))
	for _, loc := range locs {
		line, preview := lineAndPreviewAtOffset(textFor(loc.Path), loc.Range.Start)
		targets = append(targets, defTarget{
			loc:     loc,
			line:    line,
			preview: preview,
		})
	}
	return targets
}

// lineAndPreviewAtOffset returns the 1-based line number and trimmed line text
// for byte offset in text.
func lineAndPreviewAtOffset(text string, offset int) (int, string) {
	if text == "" {
		return 1, ""
	}
	off := max(0, min(offset, len(text)))
	line := strings.Count(text[:off], "\n") + 1
	start := strings.LastIndexByte(text[:off], '\n') + 1
	end := strings.IndexByte(text[off:], '\n')
	if end < 0 {
		end = len(text)
	} else {
		end += off
	}
	return line, strings.TrimSpace(text[start:end])
}

// jumpToLocation navigates to loc, pushing the current cursor location onto
// navigation history and selecting the target range when non-empty.
func (w *Workbench) jumpToLocation(loc lsp.Location) *docTab {
	if loc.Path == "" {
		return nil
	}
	w.lsp.defPicker.open = false
	w.nav.Visit(w.place())
	var t *docTab
	switch {
	case w.ws != nil && !w.ws.Contains(loc.Path):
		t = w.openLocationOutside(loc.Path)
	case w.ws != nil && w.ws.IsRemote():
		t = w.openRemoteExternalFile(loc.Path, false)
	default:
		t = w.openFile(loc.Path, false)
	}
	if t == nil {
		return nil
	}
	ensureMarkdownSourceVisible(t)
	r := loc.Range
	if t.st != nil && t.kind == kindText {
		applyByteRange(t.st, r)
	} else {
		t.goRange = &r
	}
	return t
}

// openLocationOutside opens path, a location outside the workspace, as a
// read-only library file, unless the active group shows it as a file the
// user opened.
func (w *Workbench) openLocationOutside(path string) *docTab {
	if t := w.scopedTab(path, w.activeGroup, externalDocument); t != nil {
		w.activate(t.id, true)
		return t
	}
	return w.openDocument(path, false, w.activeGroup, libraryDocument)
}

// applyByteRange scrolls st to r.Start and selects [r.Start, r.End] when non-empty.
func applyByteRange(st *editor.State, r lsp.Range) {
	n := st.Buffer.Len()
	start := max(0, min(r.Start, n))
	end := max(start, min(r.End, n))
	st.GoTo(st.Buffer.Pos(start))
	if end > start {
		st.Select(start, end)
	}
}

// defPickerView renders the anchored chooser popover when a symbol lookup
// returns more than one location.
func (w *Workbench) defPickerView(c *ui.Context, p *theme.Palette, anchor ui.Element) {
	dp := &w.lsp.defPicker
	if !dp.open || len(dp.items) == 0 {
		return
	}
	if dp.sel < 0 || dp.sel >= len(dp.items) {
		dp.sel = 0
	}
	title := dp.kind.text().title(len(dp.items))

	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("lsp-def-picker")).
			AttachTo(anchor, ui.AnchorTop, ui.AnchorTop).
			Margin(theme.Space12, 0, 0, 0).
			Width(theme.DefPickerWidth).AlignItems(ui.Stretch).
			Background(p.Elev).Border(theme.Hairline, p.Line).Radius(theme.RadiusL).Clip().
			Role(ui.RoleDialog).Label(title)
		theme.ShadowPopover.On(panel, p)

		panel.Children(func() {
			ui.Row(c).Padding(theme.Space8, theme.Space12).Children(func() {
				ui.Text(c, title).FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).TextColor(p.Text2)
			})
			ui.Box(c).Height(theme.Hairline).Background(p.Line)

			items := dp.items
			dp.list.Label = func(i int) string {
				if i < 0 || i >= len(items) {
					return ""
				}
				return fmt.Sprintf("%s:%d", w.relPath(items[i].loc.Path), items[i].line)
			}
			ui.List(c.Key("lsp-def-list"), &dp.list, len(items)).MaxHeight(theme.DefPickerListMax).
				Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
				Label(title).AutoFocus().Rows(func(row ui.ListRow) {
				i := row.Index
				it := items[i]
				rc := row.Context
				rel := w.relPath(it.loc.Path)
				name := w.pathStyle().Base(it.loc.Path)

				b := ui.ButtonBase(rc).Justify(ui.Start).Height(theme.DefPickerRowHeight).Padding(0, theme.Space8).
					Gap(theme.Space8).Radius(theme.RadiusS).AlignItems(ui.Center).Cursor(ui.CursorPointer).
					Label(fmt.Sprintf("%s:%d", rel, it.line)).Selected(i == dp.sel).Background(ui.Transparent)
				if row.Hovered() || b.Hovered() {
					b.Background(p.Hover)
				}
				color := p.Text
				if i == dp.sel {
					b.Background(p.Select)
					color = p.AccentText
				}
				b.Children(func() {
					ui.Image(rc, w.fileIcons(p).File(name)).Size(theme.TabIconSize, theme.TabIconSize).TextColor(color).Shrink(0)
					ui.Text(rc, fmt.Sprintf("%s:%d", rel, it.line)).FontSize(theme.FontSmall).
						TextColor(color).SingleLine().Shrink(0)
					if it.preview != "" {
						ui.Text(rc, it.preview).Font(theme.CodeFont).FontSize(theme.FontCaption).
							TextColor(p.Text3).SingleLine().Grow(1).MinWidth(0)
					}
				})
				if b.Clicked() {
					w.jumpToLocation(it.loc)
				}
			})
		})

		switch {
		case panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape):
			dp.open = false
		case panel.OverlayShortcut(0, ui.KeyDown):
			dp.sel = (dp.sel + 1) % len(dp.items)
			dp.list.ScrollIntoView(dp.sel)
		case panel.OverlayShortcut(0, ui.KeyUp):
			dp.sel = (dp.sel - 1 + len(dp.items)) % len(dp.items)
			dp.list.ScrollIntoView(dp.sel)
		case panel.OverlayShortcut(0, ui.KeyEnter):
			if dp.sel >= 0 && dp.sel < len(dp.items) {
				w.jumpToLocation(dp.items[dp.sel].loc)
			}
		}
	})
}
