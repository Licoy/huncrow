package app

import (
	"context"
	"errors"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/fileicons"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/search"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// searchDelay is how long the search waits for the typing to pause.
const searchDelay = 150 * time.Millisecond

// searchFlush is how often the results found come to the view while the
// search goes on.
const searchFlush = 80 * time.Millisecond

// previewLead is how many characters of a match's line the preview keeps
// before the match.
const previewLead = 12

// searchState is the search view: the query, its options and filters,
// and the results of the search last run.
type searchState struct {
	query, replace     string
	caseSens, word, re bool
	showReplace        bool
	include, exclude   string
	showInclude        bool
	showExclude        bool
	queryIn            ui.Handle
	// focus asks the query's input for the focus, with its text selected.
	focus bool

	// asked is the query the results are of; pending the one waiting for
	// the typing to pause, since pendingAt.
	asked, pending string
	pendingAt      time.Time
	gen            uint64
	cancel         context.CancelFunc
	running        bool
	completed      bool
	resultQuery    search.Query
	files          []*searchFile
	rows           []searchRow
	summary        search.Summary
	err            error
	list           ui.ListState
	replacing      bool
	replaceGen     uint64
	replaceCancel  context.CancelFunc
}

// searchFile is a file of the results.
type searchFile struct {
	res       search.FileResult
	name, dir string
	closed    bool
}

// searchRow is a row of the results: a file's, with match -1, or one of
// its matches.
type searchRow struct{ file, match int }

// searchRoots returns per-folder SearchRoot entries for multi-root search and
// file indexing, using disambiguated folder labels and per-folder trust.
func (w *Workbench) searchRoots() []search.SearchRoot {
	if w.ws == nil {
		return nil
	}
	folders := w.ws.Folders()
	labels := w.ws.DisambiguatedFolderLabels()
	roots := make([]search.SearchRoot, 0, len(folders))
	for _, f := range folders {
		sub, ok := w.ws.SubWorkspace(f.Root)
		if !ok {
			sub = w.ws
		}
		roots = append(roots, search.SearchRoot{
			Name:      labels[f.Root],
			Root:      f.Root,
			Workspace: sub,
			GitTrust:  w.trustIdentityFor(f.Root),
		})
	}
	return roots
}

// searchQuery is the query of the view's text and options, with the
// folders and files the settings exclude.
func (w *Workbench) searchQuery() search.Query {
	s := &w.search
	q := search.Query{
		Workspace:      w.ws,
		PathStyle:      w.pathStyle(),
		Remote:         w.remoteSearchBackend(),
		Pattern:        s.query,
		Regex:          s.re,
		CaseSensitive:  s.caseSens,
		WholeWord:      s.word,
		Include:        globs(s.include),
		Exclude:        slices.Concat(w.set.FilesExclude, w.set.SearchExclude, globs(s.exclude)),
		UseIgnoreFiles: w.set.SearchUseIgnore,
		WorkspaceOnly:  true,
	}
	if q.Remote == nil {
		q.Git, q.GitBin, q.Env, q.GitTrust = w.searchGit()
		q.Svn = svnClient(q.GitTrust)
	}
	return q
}

// globs splits a list of globs separated by commas.
func globs(s string) []string {
	var out []string
	for g := range strings.SplitSeq(s, ",") {
		if g = strings.TrimSpace(g); g != "" {
			out = append(out, g)
		}
	}
	return out
}

// signature is what a search's results depend on.
func (s *searchState) signature() string {
	b := func(v bool) string {
		if v {
			return "1"
		}
		return "0"
	}
	return strings.Join([]string{s.query, b(s.caseSens), b(s.word), b(s.re), s.include, s.exclude}, "\x00")
}

// focusSearch shows the search view with the focus in its query, which
// the editor's selection fills when it has one on one line.
func (w *Workbench) focusSearch() {
	w.showView(viewSearch)
	if t := w.activeTab(); t != nil && t.st != nil {
		if sel := t.st.SelectedText(); sel != "" && !strings.Contains(sel, "\n") {
			w.search.query = sel
		}
	}
	w.search.focus = true
}

// searchFor searches the folder for query, as the omnibar's # asks.
func (w *Workbench) searchFor(query string) {
	w.showView(viewSearch)
	w.search.query = query
	w.search.focus = true
	w.runSearch()
}

// pollSearch runs the search once the typing paused, as the query
// changes.
func (w *Workbench) pollSearch(c *ui.Context) {
	s := &w.search
	sig := s.signature()
	if sig == s.asked && sameSearchQuery(s.resultQuery, w.searchQuery()) {
		s.pending = ""
		return
	}
	if sig != s.pending {
		s.pending, s.pendingAt = sig, c.Now()
	}
	if wait := searchDelay - c.Now().Sub(s.pendingAt); wait > 0 {
		c.After(wait)
		return
	}
	w.runSearch()
}

// runSearch searches the folder in the background, in place of the search
// under way: the results come in batches as they are found.
func (w *Workbench) runSearch() {
	s := &w.search
	w.stopSearch()
	s.asked, s.pending = s.signature(), ""
	s.files, s.rows, s.err, s.summary = nil, nil, nil, search.Summary{}
	if s.list.Selected != nil {
		*s.list.Selected = -1
	}
	s.list.ScrollTo(0, ui.Start)
	s.resultQuery = w.searchQuery()
	if s.query == "" || w.ws == nil || w.wsCtx == nil {
		return
	}
	s.gen++
	gen := s.gen
	ctx, cancel := context.WithCancel(w.wsCtx)
	s.cancel, s.running = cancel, true
	q := s.resultQuery
	q.Overlay = w.unsavedTexts()
	s.resultQuery = q
	root := w.ws.Root()
	var multiRoots []search.SearchRoot
	if q.Remote == nil && len(w.ws.Roots()) > 1 {
		multiRoots = w.searchRoots()
	}
	go func() {
		var mu sync.Mutex
		var batch []search.FileResult
		publish := func(found []search.FileResult) {
			w.update(func() {
				if gen == w.search.gen {
					w.addResults(found)
				}
			})
		}
		flush := func() {
			mu.Lock()
			found := batch
			batch = nil
			mu.Unlock()
			if len(found) > 0 {
				publish(found)
			}
		}
		done, tickerDone := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(tickerDone)
			tick := time.NewTicker(searchFlush)
			defer tick.Stop()
			for {
				select {
				case <-tick.C:
					flush()
				case <-done:
					return
				}
			}
		}()
		first := true
		emit := func(r search.FileResult) {
			mu.Lock()
			defer mu.Unlock()
			if first {
				first = false
				publish([]search.FileResult{r})
				return
			}
			batch = append(batch, r)
		}
		var sum search.Summary
		var err error
		if len(multiRoots) > 1 {
			sum, err = search.RunMulti(ctx, multiRoots, q, emit)
		} else {
			sum, err = search.Run(ctx, root, q, emit)
		}
		close(done)
		<-tickerDone
		w.update(func() {
			defer cancel()
			if gen != w.search.gen {
				return
			}
			s := &w.search
			w.addResults(batch)
			s.cancel = nil
			s.running, s.summary = false, sum
			s.completed = err == nil && !sum.Truncated
			if err != nil && !errors.Is(err, context.Canceled) {
				s.err = err
				w.logf(outputApp, true, locales.SearchFailed(err.Error()))
			}
		})
	}()
}

// unsavedTexts is the text of the tabs with unsaved changes, by their
// files' paths, for the search to find what the editor shows rather than
// what is on disk; nil for none. The strings are the buffers' copies, which
// the search may read while the editor changes.
func (w *Workbench) unsavedTexts() map[string]string {
	var texts map[string]string
	for _, t := range w.tabs {
		if t.kind != kindText || t.st == nil || t.path == "" || t.access != workspaceDocument || !t.dirty() {
			continue
		}
		if texts == nil {
			texts = map[string]string{}
		}
		texts[t.path] = t.st.Buffer.String()
	}
	return texts
}

// stopSearch cancels the search under way, whose results are dropped.
func (w *Workbench) stopSearch() {
	s := &w.search
	s.gen++
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.running, s.completed = false, false
}

// dropResults drops the results, as the folder closes: the search runs
// again in the folder opened next.
func (w *Workbench) dropResults() {
	w.stopSearch()
	w.stopReplacement()
	s := &w.search
	s.asked, s.pending = "", ""
	s.resultQuery = search.Query{}
	s.files, s.rows, s.err, s.summary = nil, nil, nil, search.Summary{}
	s.list.ScrollTo(0, ui.Start)
}

// clearSearch forgets the query and the results.
func (w *Workbench) clearSearch() {
	w.stopSearch()
	s := &w.search
	s.query, s.replace = "", ""
	s.asked, s.pending = s.signature(), ""
	s.resultQuery = w.searchQuery()
	s.files, s.rows, s.err, s.summary = nil, nil, nil, search.Summary{}
	s.focus = true
}

// addResults adds files found to the results.
func (w *Workbench) addResults(found []search.FileResult) {
	s := &w.search
	style := w.pathStyle()
	for _, r := range found {
		rel := w.relPath(r.Path)
		f := &searchFile{res: r, name: style.Base(r.Path)}
		if i := strings.LastIndexByte(rel, '/'); i >= 0 {
			f.dir = rel[:i]
		}
		s.files = append(s.files, f)
	}
	w.layoutResults()
}

// layoutResults makes the rows of the results: each file's, then its
// matches unless it is closed.
func (w *Workbench) layoutResults() {
	s := &w.search
	s.rows = s.rows[:0]
	for i, f := range s.files {
		s.rows = append(s.rows, searchRow{i, -1})
		if f.closed {
			continue
		}
		for j := range f.res.Matches {
			s.rows = append(s.rows, searchRow{i, j})
		}
	}
}

// matchCount counts the matches of the results.
func (s *searchState) matchCount() int {
	n := 0
	for _, f := range s.files {
		n += len(f.res.Matches)
	}
	return n
}

// searchView is the search view: the query and its options, the filters,
// what was found, and the results.
func (w *Workbench) searchView(c *ui.Context, p *theme.Palette) {
	s := &w.search
	w.pollSearch(c)
	ui.Column(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		w.searchBox(c, p)
		w.searchFilters(c, p)
		w.searchSummary(c, p)
		if len(s.rows) > 0 {
			w.searchResults(c, p)
		} else if s.query == "" && !s.running {
			emptyState(c, p, icons.Search, locales.SearchEmptyTitle(), locales.SearchEmptyHint())
		}
	})
}

// searchBox is the box of the query and the replacement, with the
// query's options at its end.
func (w *Workbench) searchBox(c *ui.Context, p *theme.Palette) {
	s := &w.search
	box := ui.Column(c).Shrink(0).Margin(0, theme.Space10, theme.Space8, theme.Space10).AlignItems(ui.Stretch).
		Radius(theme.RadiusL).Background(p.Elev).Border(theme.Hairline, p.Line).Clip()
	if s.queryIn.FocusWithin(c) {
		box.BorderColor(p.Accent)
	}
	box.Children(func() {
		ui.Row(c).Height(theme.SearchBoxRow).Padding(0, theme.Space4, 0, theme.Space4).Gap(theme.Space3).
			Children(func() {
				chevron := icons.ChevronRight
				if s.showReplace {
					chevron = icons.ChevronDown
				}
				IconButton{Icon: chevron, Label: locales.SearchToggleReplace(), On: false}.
					Build(c.Key("search-toggle-replace")).Cursor(ui.CursorPointer).OnClick(func() { s.showReplace = !s.showReplace })
				in := ui.TextInputBase(c.Key("search-query"), &s.query).Bind(&s.queryIn).Grow(1).MinWidth(0).
					FontSize(theme.FontUI).TextColor(p.Text).Placeholder(locales.SearchPlaceholder()).
					PlaceholderColor(p.Text3).Label(locales.SearchPlaceholder())
				if s.focus {
					s.focus = false
					w.selectAllControl(c, &s.queryIn)
				}
				if in.Submitted() {
					w.runSearch()
				}
				searchToggle(c.Key("search-case"), p, locales.SearchCaseGlyph(), locales.SearchMatchCase(), &s.caseSens)
				searchToggle(c.Key("search-word"), p, locales.SearchWordGlyph(), locales.SearchWholeWord(), &s.word)
				searchToggle(c.Key("search-regex"), p, locales.SearchRegexGlyph(), locales.SearchRegex(), &s.re)
			})
		if !s.showReplace {
			return
		}
		ui.Row(c).Height(theme.SearchBoxRow).Padding(0, theme.Space4, 0, theme.Space10).Gap(theme.Space3).
			BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(p.Line).Children(func() {
			ui.Icon(c, icons.Replace).FontSize(theme.SearchInputIcon).TextColor(p.Text3).Margin(0, theme.Space4, 0, 0)
			ui.TextInputBase(c.Key("search-replace"), &s.replace).Grow(1).MinWidth(0).
				FontSize(theme.FontUI).TextColor(p.Text).Placeholder(locales.SearchReplacePlaceholder()).
				PlaceholderColor(p.Text3).Label(locales.SearchReplacePlaceholder())
			replaceAllDisabled := !w.canReplaceSearchResults()
			replaceAllBtn := IconButton{Icon: icons.ReplaceAll, Label: locales.SearchReplaceAll(),
				Disabled: replaceAllDisabled}.Build(c.Key("search-replace-all"))
			if !replaceAllDisabled {
				replaceAllBtn.Cursor(ui.CursorPointer)
			}
			replaceAllBtn.OnClick(func() { w.replaceResults(nil) })
		})
	})
}

// searchToggle is a toggle of the query's options, showing its text, as
// Aa: on, the text glyph is in the accent.
func searchToggle(c *ui.Context, p *theme.Palette, text, label string, on *bool) {
	b := ui.ToggleBase(c, on).Size(theme.SearchToggleW, theme.SearchToggleH).Center().Radius(theme.RadiusS).
		Border(theme.Hairline, ui.Transparent).Cursor(ui.CursorPointer).Label(label).Tooltip(label)
	color := p.Text2
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
	}
	if *on {
		color = p.AccentText
	}
	b.Children(func() {
		ui.Text(c, text).Font(theme.CodeFont).FontSize(theme.FontToggle).TextColor(color).SingleLine()
	})
}

// searchFilters are the chips of the files to include and exclude, each
// opening its input of globs.
func (w *Workbench) searchFilters(c *ui.Context, p *theme.Palette) {
	s := &w.search
	ui.Row(c).Shrink(0).Gap(theme.Space6).Margin(0, theme.Space10, theme.Space8, theme.Space10).Children(func() {
		filterChip(c.Key("search-include"), p, icons.Add, locales.SearchInclude(), s.include != "", &s.showInclude)
		filterChip(c.Key("search-exclude"), p, icons.Exclude, locales.SearchExclude(), s.exclude != "", &s.showExclude)
	})
	for _, f := range []struct {
		key, label string
		show       bool
		text       *string
	}{
		{"search-include-input", locales.SearchInclude(), s.showInclude, &s.include},
		{"search-exclude-input", locales.SearchExclude(), s.showExclude, &s.exclude},
	} {
		if !f.show {
			continue
		}
		ui.Row(c).Shrink(0).Height(theme.SearchFilterRowH).Margin(0, theme.Space10, theme.Space6, theme.Space10).
			Padding(0, theme.Space8).Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).
			Children(func() {
				ui.TextInputBase(c.Key(f.key), f.text).Grow(1).MinWidth(0).FontSize(theme.FontSmall).
					TextColor(p.Text).Placeholder(locales.SearchGlobPlaceholder()).PlaceholderColor(p.Text3).
					Label(f.label)
			})
	}
}

// filterChip is a chip opening the input of a filter: dashed while the
// filter is empty, in the accent while it filters.
func filterChip(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, active bool, open *bool) {
	b := ui.ButtonBase(c).Height(theme.ChipHeight).Padding(0, theme.Space8).Gap(theme.Space3).Radius(theme.RadiusM).
		Border(theme.Hairline, p.Line).BorderStyle(ui.BorderDashed).Cursor(ui.CursorPointer).Label(label).Expanded(*open)
	color := p.Text2
	if active {
		b.BorderStyle(ui.BorderSolid).BorderColor(p.Accent)
		color = p.Text
	}
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
	}
	b.Children(func() {
		ui.Icon(c, icon).FontSize(theme.IconSmall).TextColor(color)
		ui.Text(c, label).FontSize(theme.FontCaption).TextColor(color).SingleLine()
	})
	b.OnClick(func() { *open = !*open })
}

// searchSummary tells what the search found, or that it goes on, or why
// it failed.
func (w *Workbench) searchSummary(c *ui.Context, p *theme.Palette) {
	s := &w.search
	var msg string
	var syntaxErr *syntax.Error
	color := p.Text3
	switch {
	case s.query == "":
		return
	case w.ws == nil:
		msg = locales.SearchNoFolder()
	case s.running:
		msg = locales.SearchRunning(s.matchCount(), len(s.files))
	case s.pending != "":
		return
	case errors.As(s.err, &syntaxErr):
		msg, color = locales.SearchInvalidRegex(), p.Deleted
	case s.err != nil:
		msg, color = locales.SearchFailed(s.err.Error()), p.Deleted
	case len(s.files) == 0:
		msg = locales.SearchNoResults()
	default:
		msg = locales.SearchSummary(s.matchCount(), len(s.files))
	}
	ui.Column(c).Shrink(0).Padding(theme.Space2, theme.Space16, theme.Space6, theme.Space16).Gap(theme.Space2).Children(func() {
		ui.Text(c, msg).FontSize(theme.FontCaption).TextColor(color).Role(ui.RoleStatus)
		if s.summary.Truncated && !s.running {
			ui.Text(c, locales.SearchTruncated(s.matchCount())).FontSize(theme.FontCaption).TextColor(p.Warning)
		}
		if s.summary.Skipped > 0 && !s.running {
			ui.Text(c, locales.SearchSkipped(s.summary.Skipped)).FontSize(theme.FontCaption).TextColor(p.Warning)
		}
	})
}

// searchResults lists the results, grouped by file: a virtual list whose
// files' rows stay at its top while their matches scroll under them.
func (w *Workbench) searchResults(c *ui.Context, p *theme.Palette) {
	s := &w.search
	rows := s.rows
	selected := keyboardRows(&s.list)
	s.list.Header = func(i int) bool { return i < len(rows) && rows[i].match < 0 }
	s.list.Key = func(i int) any { return rows[i] }
	s.list.Label = func(i int) string {
		r := rows[i]
		f := s.files[r.file]
		if r.match < 0 {
			return f.name
		}
		return f.res.Matches[r.match].Preview
	}
	listTheme(c, p).Children(func() {
		ui.List(c.Key("search-results"), &s.list, len(rows)).Grow(1).MinHeight(0).
			Padding(0, theme.ScrollbarGutter, theme.Space6, theme.Space6).
			Label(locales.SearchResults()).OnSubmit(func() {
			if *selected >= 0 && *selected < len(rows) {
				r := rows[*selected]
				if r.match >= 0 {
					f := s.files[r.file]
					w.openMatch(f.res.Path, f.res.Matches[r.match], false)
				}
			}
		}).Rows(func(row ui.ListRow) {
			r := rows[row.Index]
			f := s.files[r.file]
			if r.match < 0 {
				w.searchFileRow(row, p, f)
			} else {
				w.searchHitRow(row, p, f, r.match)
			}
		})
	})
}

// searchFileRow is a file's row: its chevron, icon, name and folder, and
// the count of its matches, with the replacement in it while the
// replacement shows.
func (w *Workbench) searchFileRow(row ui.ListRow, p *theme.Palette, f *searchFile) {
	c := row.Context
	s := &w.search
	r := ui.Row(c).Height(theme.SearchFileRow).Padding(0, theme.Space6, 0, theme.Space4).Gap(theme.Space6).
		Radius(theme.RadiusM).Background(p.Base).FontSize(theme.FontUI).TextColor(p.Text).
		Cursor(ui.CursorPointer).Label(f.name).Focusable().Expanded(!f.closed)
	hot := row.Hovered() || r.Focused()
	if hot {
		r.Background(p.Hover.Over(p.Base))
	}
	r.Children(func() {
		chevron := icons.ChevronDown
		if f.closed {
			chevron = icons.ChevronRight
		}
		ui.Icon(c, chevron).FontSize(theme.TreeChevron).TextColor(p.Text3)
		ui.Image(c, fileicons.Lookup(f.name, false, false)).Size(theme.FileIconSize, theme.FileIconSize).Shrink(0)
		ui.Text(c, f.name).FontWeight(theme.WeightSemibold).SingleLine().Shrink(0).MaxWidth(theme.TabTitleMax)
		ui.Text(c, f.dir).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
		ui.Spacer(c)
		if s.showReplace && hot {
			replaceDisabled := !w.canReplaceSearchResults()
			rb := IconButton{Icon: icons.ReplaceInFile, Label: locales.SearchReplaceInFile(),
				Disabled: replaceDisabled}.Build(c.Key("replace-file"))
			if replaceDisabled {
				rb.Cursor(ui.CursorDefault)
			} else {
				rb.Cursor(ui.CursorPointer)
			}
			rb.OnClick(func() { w.replaceResults(f) })
		}
		ui.Row(c).MinWidth(theme.CountHeight).Height(theme.CountHeight).Padding(0, theme.Space5).Justify(ui.Center).
			Radius(theme.RadiusFull).Background(p.Hover).Children(func() {
			ui.Text(c, strconv.Itoa(len(f.res.Matches))).FontSize(theme.FontCount).FontWeight(theme.WeightSemibold).
				TextColor(p.Text2).SingleLine()
		})
	})
	if r.RowClicked() || r.Shortcut(0, ui.KeyEnter) {
		f.closed = !f.closed
		w.layoutResults()
	}
}

// searchHitRow is a match's row: its line's number, and its line with the
// match highlighted, struck through before its replacement while one is
// typed.
func (w *Workbench) searchHitRow(row ui.ListRow, p *theme.Palette, f *searchFile, i int) {
	c := row.Context
	s := &w.search
	m := f.res.Matches[i]
	r := ui.Row(c).Height(theme.SearchHitRow).Padding(0, theme.Space8, 0, 0).Radius(theme.RadiusM).
		Font(theme.CodeFont).FontSize(theme.FontHit).TextColor(p.Text2).Cursor(ui.CursorPointer).Label(m.Preview)
	if row.Hovered() {
		r.Background(p.Hover)
	}
	r.Children(func() {
		color := p.Text3
		if row.Selected() {
			color = p.AccentText
		}
		ui.Text(c, strconv.Itoa(m.Line+1)).FontSize(theme.FontLineNo).TextColor(color).Width(theme.SearchLineNo).
			TextAlign(ui.End).Padding(0, theme.Space10, 0, 0).Shrink(0).SingleLine()
		before, match, after := previewParts(m)
		spans := []ui.Span{{Text: before}}
		if s.showReplace && s.replace != "" && !s.re && w.canReplaceSearchResults() {
			spans = append(spans,
				ui.Span{Text: match, Background: p.ErrSoft, Radius: theme.RadiusXS, Strikethrough: true, Color: p.Text},
				ui.Span{Text: s.replace, Background: p.Select, Radius: theme.RadiusXS, Color: p.Text})
		} else {
			spans = append(spans, ui.Span{Text: match, Background: p.Select, Radius: theme.RadiusXS, Color: p.Text})
		}
		spans = append(spans, ui.Span{Text: after})
		ui.RichText(c, spans...).SingleLine().MinWidth(0).Shrink(1)
	})
	if r.RowClicked() {
		w.openMatch(f.res.Path, m, true)
	}
}

// previewParts splits a match's preview at the match, keeping a few
// characters of the line before it, and none of its indentation.
func previewParts(m search.Match) (before, match, after string) {
	text := m.Preview
	col := min(max(m.PreviewCol, 0), len(text))
	end := min(col+m.Len, len(text))
	before, match, after = text[:col], text[col:end], text[end:]
	trimmed := strings.TrimLeft(before, " \t")
	if n := utf8.RuneCountInString(trimmed); n > previewLead {
		cut := 0
		for range n - previewLead {
			_, size := utf8.DecodeRuneInString(trimmed[cut:])
			cut += size
		}
		trimmed = "…" + trimmed[cut:]
	}
	return trimmed, match, after
}

// openMatch opens path, in the preview tab unless pinned, selects the match,
// and moves focus into the editor when opening a match with Enter.
func (w *Workbench) openMatch(path string, m search.Match, preview bool) {
	t := w.openFile(path, preview)
	if t == nil {
		return
	}
	ensureMarkdownSourceVisible(t)
	if !preview && (t.kind == kindLoading || (t.kind == kindText && t.mdMode != mdModePreview)) {
		t.focusEditor = true
	}
	pos := editor.Pos{Line: m.Line, Col: m.Col}
	if t.st != nil && t.kind == kindText {
		selectRange(t.st, pos, m.Len)
		return
	}
	t.goTo, t.goLen = &pos, m.Len
}

// selectRange selects n bytes from pos in st, scrolled into view.
func selectRange(st *editor.State, pos editor.Pos, n int) {
	st.GoTo(pos)
	start := st.Buffer.Offset(pos)
	st.Select(start, min(start+n, st.Buffer.Len()))
}
