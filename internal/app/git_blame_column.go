package app

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type blameAge uint8

const (
	blameRecent blameAge = iota
	blameThisYear
	blameOld
	blameWorking
)

type blameCell struct {
	text string
	age  blameAge
}

type blamePresentation struct {
	options session.GitBlame
	locale  string
	day     int
	width   float32
	cells   map[int]blameCell
}

type blameGeometry struct {
	line      int
	y, height float32
}

func editorBlameOptions(k blameKey) gitx.BlameOptions {
	return gitx.BlameOptions{Rev: k.rev, IgnoreWhitespace: k.ignoreSpace, DetectMoves: k.detectMoves}
}

func uncommittedBlame(text string) gitx.Blame {
	lines := make([]gitx.BlameLine, len(gitTextLines(text)))
	for i := range lines {
		lines[i] = gitx.BlameLine{Line: i, OrigLine: i, Uncommitted: true}
	}
	return gitx.Blame{Lines: lines}
}

func blameAt(lines []gitx.BlameLine, line int) (gitx.BlameLine, bool) {
	i, found := slices.BinarySearchFunc(lines, line, func(l gitx.BlameLine, n int) int { return cmp.Compare(l.Line, n) })
	if found {
		return lines[i], true
	}
	return gitx.BlameLine{}, false
}

func buildBlameCells(data gitx.Blame, o session.GitBlame, now time.Time) map[int]blameCell {
	rows := make(map[int]blameCell, len(data.Lines))
	var previous gitx.BlameLine
	previous.Line = -2
	for _, line := range data.Lines {
		commit := data.Commits[line.Commit]
		cell := blameCell{age: blameCommitAge(line, commit.When, now)}
		if o.EveryLine || line.Line != previous.Line+1 || line.Commit != previous.Commit || line.Uncommitted != previous.Uncommitted {
			cell.text = blameCellText(line, commit, o)
		}
		rows[line.Line] = cell
		previous = line
	}
	return rows
}

func blameCommitAge(line gitx.BlameLine, date, now time.Time) blameAge {
	switch age := now.Sub(date); {
	case line.Uncommitted:
		return blameWorking
	case age < 30*24*time.Hour:
		return blameRecent
	case age < 365*24*time.Hour:
		return blameThisYear
	default:
		return blameOld
	}
}

func blameCellText(line gitx.BlameLine, commit gitx.BlameCommit, o session.GitBlame) string {
	if line.Uncommitted {
		return locales.GitBlameUncommitted()
	}
	var parts []string
	if !o.HideDate {
		parts = append(parts, commit.When.Local().Format(locales.GitBlameShortDateLayout()))
	}
	if !o.HideAuthor {
		parts = append(parts, shortBlameAuthor(commit.Author))
	}
	if o.ShowHash {
		parts = append(parts, commit.Short)
	}
	return strings.Join(parts, "  ")
}

func shortBlameAuthor(s string) string {
	parts := strings.Fields(s)
	if len(parts) < 2 {
		return s
	}
	initial, _ := utf8.DecodeRuneInString(parts[len(parts)-1])
	return parts[0] + " " + string(initial) + "."
}

func blameInlineText(line gitx.BlameLine, commit gitx.BlameCommit, now time.Time) string {
	if line.Uncommitted {
		return locales.GitBlameUncommittedChanges()
	}
	when := blameRelativeTime(commit.When, now)
	if commit.Subject == "" {
		return locales.GitBlameInlineIdentity(commit.Author, when)
	}
	return locales.GitBlameInlineLine(commit.Author, when, commit.Subject)
}

func blameRelativeTime(date, now time.Time) string {
	days := int(now.Sub(date) / (24 * time.Hour))
	switch {
	case days >= 365:
		return locales.TimeYearsAgo(days / 365)
	case days >= 30:
		return locales.TimeMonthsAgo(days / 30)
	default:
		return relTime(date, now)
	}
}

func (w *Workbench) blameColumn(c *ui.Context, p *theme.Palette, t *docTab) {
	b := &t.blame
	w.measureBlameColumn(c, b)
	st, services := t.st, c.Services()
	column := ui.Box(c.Key("blame-column")).Width(b.presentation.width).Shrink(0).Clip().
		BorderWidth(0, theme.Hairline, 0, 0).BorderColor(p.Line).Background(p.InsetFill()).ZIndex(1).
		HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputScroll {
				return false
			}
			before := st.ScrollY()
			st.SetScrollY(before + float64(ev.DY))
			return st.ScrollY() != before
		})
	if !b.ready {
		column.Children(func() {
			filler := ui.Box(c.Key("blame-loading-options")).WidthPercent(100).HeightPercent(100)
			w.contextMenu(filler, func() []menuEntry { return w.blameMenu(t, gitx.BlameLine{Uncommitted: true}) })
			filler.Children(func() {
				if st.Buffer.LineCount() >= theme.BlameLoadingLines {
					ui.Text(c, locales.GitBlameLoading()).FontSize(theme.FontCaption).TextColor(p.Text2).
						Margin(theme.Space4, theme.Space6, 0, theme.Space6).SingleLine()
				}
			})
		})

		return
	}
	_, hoverY, hovered := column.PointerPosition()
	rows := b.geometry
	column.Draw(func(pt *ui.Painter, r ui.Rect) {
		geometry := visibleBlameGeometry(t, r.H)
		pt.Clip(r, 0, func() { paintBlameRows(pt, r, p, b.presentation.cells, geometry, hoverY, hovered) })
		now := pt.Now().Local()
		tomorrow := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
		pt.After(tomorrow.Sub(now))
		if !slices.Equal(b.geometry, geometry) || b.presentation.day != now.YearDay() {
			b.geometry = geometry
			services.Invalidate()
		}
	}).Children(func() {
		for _, row := range rows {
			line, ok := blameAt(b.data.Lines, row.line)
			if ok {
				w.blameHitRow(c, p, t, row, line)
			}
		}
	})
}

func (w *Workbench) measureBlameColumn(c *ui.Context, b *blameViewState) {
	o, locale, now := w.git.blame, w.set.Locale, c.Now().Local()
	m := &b.presentation
	if m.width > 0 && m.options == o && m.locale == locale && m.day == now.YearDay() {
		return
	}
	*m = blamePresentation{options: o, locale: locale, day: now.YearDay(), width: theme.BlameMinWidth}
	if !b.ready {
		return
	}
	m.cells = buildBlameCells(b.data, o, now)
	seen := make(map[string]bool)
	for _, cell := range m.cells {
		if cell.text == "" || seen[cell.text] {
			continue
		}
		seen[cell.text] = true
		width, _ := c.MeasureText(0, ui.Span{Text: cell.text, Size: theme.FontCaption})
		m.width = max(m.width, min(theme.BlameMaxWidth, width+2*theme.Space6))
		if m.width == theme.BlameMaxWidth {
			break
		}
	}
}

func visibleBlameGeometry(t *docTab, height float32) []blameGeometry {
	st := t.st
	first, last := st.VisibleLines()
	var rows []blameGeometry
	for i := max(0, first); i <= min(st.Buffer.LineCount()-1, last); i++ {
		top, bottom := float32(st.LineTop(i)-st.ScrollY()), float32(st.LineTop(i+1)-st.ScrollY())
		if bottom > top && bottom > 0 && top < height {
			rows = append(rows, blameGeometry{i, top, bottom - top})
		}
	}
	return rows
}

func paintBlameRows(pt *ui.Painter, r ui.Rect, p *theme.Palette, cells map[int]blameCell, rows []blameGeometry, hoverY float32, hovered bool) {
	for _, row := range rows {
		cell, ok := cells[row.line]
		if !ok {
			continue
		}
		y := r.Y + row.y
		fill, text := p.Modified.Alpha(theme.BlameWorkingAlpha), p.Text2
		if cell.age != blameWorking {
			fill, text = p.Accent.Alpha(theme.BlameAgeAlpha[cell.age]), p.Text
		}
		if hovered && hoverY >= row.y && hoverY < row.y+row.height {
			fill = p.Hover.Over(fill)
		}
		pt.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: row.height}, fill, 0)
		if cell.text != "" {
			pt.Text(r.X+theme.Space6, y+theme.Space2, cell.text, theme.FontCaption, text)
		}
	}
}

func (w *Workbench) blameHitRow(c *ui.Context, p *theme.Palette, t *docTab, box blameGeometry, line gitx.BlameLine) {
	commit := t.blame.data.Commits[line.Commit]
	tip := locales.GitBlameUncommittedChanges()
	if !line.Uncommitted {
		tip = locales.GitBlameTooltip(commit.Hash, commit.Author, commit.Email,
			commit.When.Local().Format(locales.GitBlameLongDateLayout()), commit.Subject)
	}
	button := ui.ButtonBase(c.Key("blame-line-" + strconv.Itoa(line.Line))).Absolute().Top(box.y).
		Left(0).Right(0).Height(box.height).Cursor(ui.CursorPointer).Label(tip)
	ui.TooltipBase(c, button, func(panel ui.Element) {
		winWidth, _ := c.Size()
		bounds := button.Bounds()
		room := max(bounds.X, winWidth-bounds.X-bounds.W) - 2*theme.Space8
		panel.AttachTo(button, ui.AnchorRight, ui.AnchorLeft).Margin(0, 0, 0, theme.Space6).
			MaxWidth(min(theme.MenuMaxWidth, room)).Padding(theme.Space4, theme.Space8).
			Radius(theme.RadiusS).Background(p.Elev).Border(theme.Hairline, p.Line).
			FontSize(theme.FontSmall).TextColor(p.Text).Children(func() { ui.Text(c, tip) })
	})
	if !line.Uncommitted {
		button.OnClick(func() { w.showBlameCommitFor(w.tabBlameRepo(t), line.Commit) })
	}
	w.contextMenu(button, func() []menuEntry { return w.blameMenu(t, line) })
}

func (w *Workbench) tabBlameRepo(t *docTab) *repoState {
	if t != nil {
		if t.blame.key.repo != nil {
			return t.blame.key.repo
		}
		if t.revision != nil && t.revision.repo != nil {
			return t.revision.repo
		}
		if rs := w.git.repoFor(t.path); rs != nil {
			return rs
		}
	}
	return w.git.repoState
}

func (w *Workbench) showBlameCommit(hash string) {
	w.showBlameCommitFor(w.git.repoState, hash)
}

func (w *Workbench) showBlameCommitFor(rs *repoState, hash string) {
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil || rs.repo == nil {
		return
	}
	w.bindGitLogRepo(rs)
	w.showGitLog()
	w.jumpGitLogParent(hash)
}

func (w *Workbench) blameMenu(t *docTab, line gitx.BlameLine) []menuEntry {
	var entries []menuEntry
	rs := w.tabBlameRepo(t)
	cm := t.blame.data.Commits[line.Commit]
	if !line.Uncommitted {
		entries = []menuEntry{
			{Icon: icons.Copy, Label: locales.GitCopyHash(), Do: func() { w.services.WriteClipboard(line.Commit) }},
			{Icon: icons.Focus, Label: locales.GitBlameShowInLog(), Do: func() { w.showBlameCommitFor(rs, line.Commit) }},
			{Icon: icons.Diff, Label: locales.GitShowDiff(), Do: func() { w.showBlameCommitDiffFor(rs, line) }},
			{Dynamic: func() []menuEntry { return w.hostingCommitEntriesFor(rs, line.Commit) }},
		}
	}
	if !line.Uncommitted || cm.Previous != "" && cm.PreviousPath != "" {
		entries = append(entries, menuEntry{Icon: icons.Recent, Label: locales.GitBlamePrevious(), Disabled: cm.Previous == "" || cm.PreviousPath == "",
			Do: func() { w.openGitRevisionFileFor(rs, cm.Previous, cm.PreviousPath, true, line.OrigLine) }}, menuEntry{Sep: true})
	}
	prefs := &w.git.blame
	return append(entries,
		blameOption(locales.GitBlameIgnoreWhitespace(), &prefs.IgnoreWhitespace, false),
		blameOption(locales.GitBlameDetectMoves(), &prefs.DetectMoves, false),
		menuEntry{Label: locales.GitBlameDisplayOptions(), Header: true},
		blameOption(locales.GitBlameShowAuthor(), &prefs.HideAuthor, true),
		blameOption(locales.GitBlameShowDate(), &prefs.HideDate, true),
		blameOption(locales.GitBlameShowHash(), &prefs.ShowHash, false),
		blameOption(locales.GitBlameEveryLine(), &prefs.EveryLine, false),
	)
}

func blameOption(label string, value *bool, inverted bool) menuEntry {
	return menuEntry{Label: label, Checked: *value != inverted, Do: func() { *value = !*value }}
}
