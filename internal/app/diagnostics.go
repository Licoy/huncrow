package app

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/fileicons"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// problemEntry is one diagnostic shown in the Problems panel.
type problemEntry struct {
	path     string
	severity editor.Severity
	message  string
	source   string
	code     string
	line     int // 0-based line
	col      int // 0-based byte column
	col1     int // 1-based rune column for display
	start    int // UTF-8 byte offset
	end      int // UTF-8 byte offset
}

// problemsState holds all active workspace diagnostics grouped by file.
type problemsState struct {
	byFile    map[string][]problemEntry
	index     map[string]problemFileSummary
	collapsed map[string]bool
	errors    int
	warnings  int
	total     int
	list      ui.ListState
}

// problemRow is one flattened row in the Problems panel list (either a file
// group header or a diagnostic item).
type problemRow struct {
	isFile bool
	path   string
	rel    string
	count  int
	entry  problemEntry
}

// problemCount returns the total number of diagnostics for the Problems pill.
func (w *Workbench) problemCount() int {
	return w.problems.total
}

func (w *Workbench) clearAllProblems() {
	w.problems.byFile = nil
	w.problems.index = nil
	w.problems.collapsed = nil
	w.problems.errors = 0
	w.problems.warnings = 0
	w.problems.total = 0
}

func (w *Workbench) clearFileProblems(path string) {
	if path == "" || len(w.problems.byFile) == 0 {
		return
	}
	key := w.problemFileKey(path)
	if _, ok := w.problems.byFile[key]; !ok {
		return
	}
	delete(w.problems.byFile, key)
	delete(w.problems.collapsed, key)
	w.recountProblems()
}

func (w *Workbench) recountProblems() {
	if w.problems.index == nil {
		w.problems.index = make(map[string]problemFileSummary)
	}
	clear(w.problems.index)
	errs, warns, total := 0, 0, 0
	for path, entries := range w.problems.byFile {
		before := errs
		for _, e := range entries {
			total++
			switch e.severity {
			case editor.SeverityError:
				errs++
			case editor.SeverityWarning:
				warns++
			}
		}
		w.problems.index[w.problemIndexKey(path)] = problemFileSummary{path: path, errors: errs - before}
	}
	w.problems.errors = errs
	w.problems.warnings = warns
	w.problems.total = total
}

// onDiagnostics applies diagnostics published by lsp.Manager on the UI thread.
func (w *Workbench) onDiagnostics(path string, version int, diags []lsp.Diagnostic) {
	t := w.tabForPath(path)
	if t != nil && t.st != nil {
		if version > 0 && version < t.diagVer {
			return
		}
		bufVer := t.st.Buffer.Version()
		diagBufVer := bufVer
		if version > 0 {
			v := uint64(version - 1)
			if v > bufVer {
				v = bufVer
			}
			diagBufVer = v
			t.diagVer = version
		}

		ordered := slices.Clone(diags)
		slices.SortStableFunc(ordered, func(a, b lsp.Diagnostic) int {
			return cmp.Compare(a.Range.Start, b.Range.Start)
		})

		edDiags := make([]editor.Diagnostic, 0, len(ordered))
		bufLen := t.st.Buffer.Len()
		for _, d := range ordered {
			start := max(0, d.Range.Start)
			end := max(start, d.Range.End)
			if diagBufVer == bufVer {
				start = min(start, bufLen)
				end = max(start, min(end, bufLen))
			}
			edDiags = append(edDiags, editor.Diagnostic{
				Start:    start,
				End:      end,
				Severity: mapDiagnosticSeverity(d.Severity),
				Message:  d.Message,
				Source:   formatDiagSource(d.Source, d.Code),
			})
		}
		t.st.SetDiagnostics(diagBufVer, edDiags)
		moved := t.st.Diagnostics()
		if unnecessary, ok := unnecessaryRangesFromDiagnostics(ordered, edDiags, moved, bufLen); ok {
			w.setBufferUnnecessary(t.st.Buffer, unnecessary)
		}
		t.syncGitEditorInlays()
		// LineBackgrounds depend on the active palette and are synced in configure;
		// invalidate cached version so the next frame refreshes them immediately.
		t.diagBgVer = ^uint64(0)

		if t.access == libraryDocument {
			// A library file's diagnostics show in its editor, not
			// among the project's problems.
			w.clearFileProblems(t.path)
			return
		}
		w.setFileProblems(t.path, buildProblemEntries(t.path, t.st.Buffer, ordered, moved))
		return
	}

	// Diagnostics for a file that is not currently open as a tab: remove if
	// empty, or keep minimal entries with line 0 fallback.
	if len(diags) == 0 {
		w.clearFileProblems(path)
		return
	}
	entries := make([]problemEntry, 0, len(diags))
	for _, d := range diags {
		entries = append(entries, problemEntry{
			path:     path,
			severity: mapDiagnosticSeverity(d.Severity),
			message:  d.Message,
			source:   d.Source,
			code:     d.Code,
			col1:     1,
			start:    max(0, d.Range.Start),
			end:      max(max(0, d.Range.Start), d.Range.End),
		})
	}
	w.setFileProblems(path, entries)
}

func (w *Workbench) setFileProblems(path string, entries []problemEntry) {
	if path == "" {
		return
	}
	key := w.problemFileKey(path)
	if len(entries) == 0 {
		if w.problems.byFile != nil {
			delete(w.problems.byFile, key)
			delete(w.problems.collapsed, key)
		}
		w.recountProblems()
		return
	}
	if w.problems.byFile == nil {
		w.problems.byFile = make(map[string][]problemEntry)
	}
	slices.SortFunc(entries, compareProblemEntry)
	w.problems.byFile[key] = entries
	w.recountProblems()
}

func compareProblemEntry(a, b problemEntry) int {
	// Closed files have byte offsets but no line or column yet. Keep equal
	// ranges together so navigation can visit each distinct location once.
	if c := cmp.Compare(a.start, b.start); c != 0 {
		return c
	}
	if c := cmp.Compare(a.end, b.end); c != 0 {
		return c
	}
	if c := cmp.Compare(a.severity, b.severity); c != 0 {
		return c
	}
	return strings.Compare(a.message, b.message)
}

func buildProblemEntries(path string, buf *editor.Buffer, raw []lsp.Diagnostic, moved []editor.Diagnostic) []problemEntry {
	if len(raw) == 0 {
		return nil
	}
	// Map raw source/code alongside moved ranges (when counts align; fall back
	// to raw clamped offsets otherwise).
	entries := make([]problemEntry, 0, len(raw))
	bufLen := buf.Len()
	for i, d := range raw {
		start := max(0, min(d.Range.Start, bufLen))
		end := max(start, min(d.Range.End, bufLen))
		if i < len(moved) && moved[i].Message == d.Message {
			start, end = moved[i].Start, moved[i].End
		}
		pos := buf.Pos(start)
		lineText := buf.Line(pos.Line)
		col1 := utf8.RuneCountInString(lineText[:min(pos.Col, len(lineText))]) + 1
		entries = append(entries, problemEntry{
			path:     path,
			severity: mapDiagnosticSeverity(d.Severity),
			message:  d.Message,
			source:   d.Source,
			code:     d.Code,
			line:     pos.Line,
			col:      pos.Col,
			col1:     col1,
			start:    start,
			end:      end,
		})
	}
	return entries
}

func mapDiagnosticSeverity(s lsp.Severity) editor.Severity {
	switch s {
	case 2:
		return editor.SeverityWarning
	case 3:
		return editor.SeverityInfo
	case 4:
		return editor.SeverityHint
	default:
		return editor.SeverityError
	}
}

func formatDiagSource(source, code string) string {
	source = strings.TrimSpace(source)
	code = strings.TrimSpace(code)
	switch {
	case source != "" && code != "":
		return source + " [" + code + "]"
	case source != "":
		return source
	default:
		return code
	}
}

// firstDiagLine returns the first non-empty trimmed line of a diagnostic
// message for single-line inline hints and Problems list rows.
func firstDiagLine(msg string) string {
	for line := range strings.SplitSeq(msg, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			return s
		}
	}
	return ""
}

// problemSeverityName is the untranslated severity word of a copied problem
// line, as compilers and linters print it, so the text reads the same to
// tools and search engines whatever the UI language.
func problemSeverityName(s editor.Severity) string {
	switch s {
	case editor.SeverityWarning:
		return "warning"
	case editor.SeverityInfo:
		return "info"
	case editor.SeverityHint:
		return "hint"
	default:
		return "error"
	}
}

// formatProblemLine formats one diagnostic as a single clipboard line:
//
//	rel:line:col: severity: message (source [code])
//
// Line and column are 1-based as the Problems panel shows them; a multi-line
// message is joined into one line, and the source part is left out when the
// diagnostic has none.
func formatProblemLine(rel string, e problemEntry) string {
	var lines []string
	for line := range strings.SplitSeq(e.message, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			lines = append(lines, s)
		}
	}
	out := fmt.Sprintf("%s:%d:%d: %s: %s", rel, e.line+1, max(1, e.col1),
		problemSeverityName(e.severity), strings.Join(lines, " "))
	if src := formatDiagSource(e.source, e.code); src != "" {
		out += " (" + src + ")"
	}
	return out
}

// formatProblemLines formats every diagnostic of one file, one per line, in
// the order given.
func formatProblemLines(rel string, entries []problemEntry) string {
	lines := make([]string, len(entries))
	for i, e := range entries {
		lines[i] = formatProblemLine(rel, e)
	}
	return strings.Join(lines, "\n")
}

// copyProblemText writes text to the system clipboard and confirms it.
func (w *Workbench) copyProblemText(text string) {
	if text == "" {
		return
	}
	w.services.WriteClipboard(text)
	w.toast(locales.ProblemsCopied())
}

// problemItemMenu is the context menu of one diagnostic row.
func (w *Workbench) problemItemMenu(e problemEntry) []menuEntry {
	return []menuEntry{
		{Icon: icons.Copy, Label: locales.ProblemsCopyMessage(), Do: func() { w.copyProblemText(e.message) }},
		{Icon: icons.Copy, Label: locales.ProblemsCopyProblem(), Do: func() {
			w.copyProblemText(formatProblemLine(w.relPath(e.path), e))
		}},
	}
}

// problemFileMenu is the context menu of one file group row.
func (w *Workbench) problemFileMenu(r problemRow) []menuEntry {
	return []menuEntry{
		{Icon: icons.Copy, Label: locales.ProblemsCopyAll(), Do: func() {
			w.copyProblemText(formatProblemLines(r.rel, w.problems.byFile[r.path]))
		}},
	}
}

// inlineDiagSummary is the highest-severity diagnostic chosen for one line.
type inlineDiagSummary struct {
	line     int
	severity editor.Severity
	message  string
}

// summarizeLineDiagnostics selects the highest-severity first diagnostic for
// each line that has at least one diagnostic.
func summarizeLineDiagnostics(buf *editor.Buffer, diags []editor.Diagnostic) []inlineDiagSummary {
	if buf == nil || len(diags) == 0 {
		return nil
	}
	byLine := make(map[int]inlineDiagSummary)
	for _, d := range diags {
		line := buf.Pos(max(0, min(d.Start, buf.Len()))).Line
		msg := firstDiagLine(d.Message)
		if msg == "" {
			continue
		}
		if cur, ok := byLine[line]; !ok || d.Severity < cur.severity {
			byLine[line] = inlineDiagSummary{line: line, severity: d.Severity, message: msg}
		}
	}
	out := make([]inlineDiagSummary, 0, len(byLine))
	for _, s := range byLine {
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b inlineDiagSummary) int { return cmp.Compare(a.line, b.line) })
	return out
}

func inlineSeverityGlyph(s editor.Severity) string {
	switch s {
	case editor.SeverityWarning:
		return "▲"
	case editor.SeverityInfo:
		return "●"
	case editor.SeverityHint:
		return "○"
	default:
		return "✕"
	}
}

// buildInlineDiagnostics builds end-of-line trailing inlays showing the
// highest-severity diagnostic on each diagnosed line.
func buildInlineDiagnostics(buf *editor.Buffer, diags []editor.Diagnostic) []editor.Inlay {
	summaries := summarizeLineDiagnostics(buf, diags)
	if len(summaries) == 0 {
		return nil
	}
	inlays := make([]editor.Inlay, 0, len(summaries))
	lineCount := buf.LineCount()
	for _, s := range summaries {
		if s.line < 0 || s.line >= lineCount {
			continue
		}
		end := buf.Offset(editor.Pos{Line: s.line, Col: len(buf.Line(s.line))})
		inlays = append(inlays, editor.Inlay{
			Offset:   end,
			Text:     "   " + inlineSeverityGlyph(s.severity) + " " + s.message,
			Trailing: true,
			Ellipsis: "…",
		})
	}
	return inlays
}

// buildDiagLineBackgrounds returns soft tinted line backgrounds for diagnosed
// lines matching the active palette's ErrSoft/WarnSoft/InfoSoft/HintSoft tokens.
func buildDiagLineBackgrounds(buf *editor.Buffer, diags []editor.Diagnostic, p *theme.Palette) []editor.LineBackground {
	summaries := summarizeLineDiagnostics(buf, diags)
	if len(summaries) == 0 {
		return nil
	}
	bgs := make([]editor.LineBackground, 0, len(summaries))
	for _, s := range summaries {
		bgs = append(bgs, editor.LineBackground{
			First: s.line,
			Last:  s.line,
			Color: diagSeveritySoftColor(s.severity, p),
		})
	}
	return bgs
}

// syncEditorDiagBackgrounds updates t.st.LineBackgrounds whenever diagnostics,
// buffer version, or the light/dark palette changes.
func (w *Workbench) syncEditorDiagBackgrounds(t *docTab, p *theme.Palette) {
	if t == nil || t.st == nil {
		return
	}
	ver := t.st.Buffer.Version()
	if t.diagBgVer == ver && t.diagBgDark == p.Dark {
		return
	}
	t.diagBgVer = ver
	t.diagBgDark = p.Dark
	t.st.LineBackgrounds = buildDiagLineBackgrounds(t.st.Buffer, t.st.Diagnostics(), p)
}

func diagSeverityColor(s editor.Severity, p *theme.Palette) ui.Color {
	switch s {
	case editor.SeverityWarning:
		return p.Warning
	case editor.SeverityInfo:
		return p.Info
	case editor.SeverityHint:
		return p.Hint
	default:
		return p.Deleted
	}
}

func diagSeveritySoftColor(s editor.Severity, p *theme.Palette) ui.Color {
	switch s {
	case editor.SeverityWarning:
		return p.WarnSoft
	case editor.SeverityInfo:
		return p.InfoSoft
	case editor.SeverityHint:
		return p.HintSoft
	default:
		return p.ErrSoft
	}
}

func diagSeverityIcon(s editor.Severity) (*ui.SVG, string) {
	switch s {
	case editor.SeverityWarning:
		return icons.Warning, locales.ProblemsSeverityWarning()
	case editor.SeverityInfo:
		return icons.Info, locales.ProblemsSeverityInfo()
	case editor.SeverityHint:
		return icons.Info, locales.ProblemsSeverityHint()
	default:
		return icons.Error, locales.ProblemsSeverityError()
	}
}

// buildProblemRows flattens per-file diagnostics into ordered group headers
// and child rows for virtualized list rendering.
func buildProblemRows(byFile map[string][]problemEntry, collapsed map[string]bool, rel func(string) string) []problemRow {
	if len(byFile) == 0 {
		return nil
	}
	groups := sortedProblemGroups(byFile, rel)
	rows := make([]problemRow, 0, len(groups)*2)
	for _, g := range groups {
		rows = append(rows, problemRow{
			isFile: true,
			path:   g.path,
			rel:    g.rel,
			count:  len(g.entries),
		})
		if collapsed != nil && collapsed[g.path] {
			continue
		}
		for _, e := range g.entries {
			rows = append(rows, problemRow{entry: e})
		}
	}
	return rows
}

// problemsView renders the bottom panel's Problems section grouped by file.
func (w *Workbench) problemsView(c *ui.Context, p *theme.Palette) {
	if w.problems.total == 0 {
		action := w.withKeys(locales.ActionGoToFile(), "omnibar.files")
		if w.ws == nil {
			action = w.withKeys(locales.ActionOpenFolder(), "folder.open")
		}
		emptyState(c, p, icons.Check, locales.ProblemsEmptyTitle(),
			locales.ProblemsEmpty(action))
		return
	}
	rows := buildProblemRows(w.problems.byFile, w.problems.collapsed, w.relPath)
	selected := keyboardRows(&w.problems.list)
	w.problems.list.Label = func(i int) string {
		if i < 0 || i >= len(rows) {
			return ""
		}
		if rows[i].isFile {
			return rows[i].rel
		}
		return firstDiagLine(rows[i].entry.message)
	}
	listTheme(c, p).Children(func() {
		list := ui.List(c.Key("problems-list"), &w.problems.list, len(rows)).Grow(1).MinHeight(0).
			Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space6).
			Label(locales.PanelProblems())
		if list.Focused() && list.Shortcut(0, ui.KeyEnter) && *selected >= 0 && *selected < len(rows) {
			r := rows[*selected]
			if r.isFile {
				w.toggleProblemFile(r.path)
			} else {
				w.openProblem(r.entry)
			}
		}
		list.Rows(func(row ui.ListRow) {
			r := rows[row.Index]
			if r.isFile {
				w.problemFileRow(row, p, r)
				return
			}
			w.problemItemRow(row, p, r.entry)
		})
	})
}

func (w *Workbench) problemFileRow(row ui.ListRow, p *theme.Palette, r problemRow) {
	c := row.Context
	collapsed := w.problems.collapsed[r.path]
	chev := icons.ChevronDown
	if collapsed {
		chev = icons.ChevronRight
	}
	name := w.pathStyle().Base(r.path)
	dir := ""
	if idx := strings.LastIndexByte(r.rel, '/'); idx > 0 {
		dir = r.rel[:idx]
	}

	b := ui.ButtonBase(c).Justify(ui.Start).Height(theme.ProblemFileRow).Padding(0, theme.Space8).Gap(theme.Space6).
		Radius(theme.RadiusS).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(r.rel).
		Description(locales.ProblemCount(r.count)).Expanded(!collapsed)
	if row.Hovered() || b.Hovered() {
		b.Background(p.Hover)
	}
	b.Children(func() {
		color := p.Text3
		if row.Selected() {
			color = p.AccentText
		}
		ui.Icon(c, chev).FontSize(theme.IconSmall).TextColor(color).Shrink(0)
		ui.Image(c, fileicons.Lookup(name, false, false)).Size(theme.TabIconSize, theme.TabIconSize).Shrink(0)
		ui.Text(c, name).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).TextColor(p.Text).SingleLine().Shrink(0)
		if dir != "" {
			ui.Text(c, dir).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
		}
		ui.Spacer(c)
		ui.Row(c).Height(theme.CountHeight).MinWidth(theme.CountHeight).Padding(0, theme.Space5).
			Radius(theme.RadiusFull).Background(p.Hover).Center().Shrink(0).Children(func() {
			ui.Text(c, strconv.Itoa(r.count)).FontSize(theme.FontCount).FontWeight(theme.WeightSemibold).
				TextColor(p.Text2)
		})
	})
	w.contextMenu(b, func() []menuEntry { return w.problemFileMenu(r) })
	if b.Clicked() {
		w.toggleProblemFile(r.path)
	}
}

func (w *Workbench) toggleProblemFile(path string) {
	if w.problems.collapsed == nil {
		w.problems.collapsed = make(map[string]bool)
	}
	w.problems.collapsed[path] = !w.problems.collapsed[path]
}

func (w *Workbench) problemItemRow(row ui.ListRow, p *theme.Palette, e problemEntry) {
	c := row.Context
	icon, sevLabel := diagSeverityIcon(e.severity)
	sevColor := diagSeverityColor(e.severity, p)
	msg := firstDiagLine(e.message)
	src := formatDiagSource(e.source, e.code)
	loc := fmt.Sprintf("%d:%d", e.line+1, max(1, e.col1))

	b := ui.ButtonBase(c).Justify(ui.Start).Height(theme.ProblemItemRow).Padding(0, theme.Space8, 0, theme.Space24).
		Gap(theme.Space8).Radius(theme.RadiusS).AlignItems(ui.Center).Cursor(ui.CursorPointer).
		Label(locales.ProblemSeverityMessage(sevLabel, msg))
	if row.Hovered() || b.Hovered() {
		b.Background(p.Hover)
	}
	b.Children(func() {
		ui.Icon(c, icon).FontSize(theme.IconSmall).TextColor(sevColor).Shrink(0)
		ui.Text(c, msg).FontSize(theme.FontUI).TextColor(p.Text).SingleLine().Grow(1).MinWidth(0)
		if src != "" {
			ui.Text(c, src).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
		}
		color := p.Text3
		if row.Selected() {
			color = p.AccentText
		}
		ui.Text(c, loc).Font(theme.CodeFont).FontSize(theme.FontSmall).TextColor(color).
			MinWidth(theme.ProblemLocWidth).TextAlign(ui.End).SingleLine().Shrink(0)
	})
	w.contextMenu(b, func() []menuEntry { return w.problemItemMenu(e) })
	if b.Clicked() {
		w.openProblem(e)
	}
}

func (w *Workbench) openProblem(e problemEntry) {
	path := w.problemFileKey(e.path)
	if tab := w.tabForPathInGroup(path, w.activeGroup); tab != nil {
		path = tab.path
	}
	t := w.jumpToLocation(lsp.Location{Path: path, Range: lsp.Range{Start: e.start, End: e.end}})
	if t != nil && (t.kind == kindText || t.kind == kindLoading) {
		t.focusEditor = true
		// A later load or session restore must not override this jump.
		t.goTo, t.goLen = nil, 0
		t.cliLocation, t.hasScroll = [2]int{}, false
	}
}
