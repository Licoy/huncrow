package app

import (
	"path"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fileicons"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// gitGraphSplitSpec describes the pixel metrics for splitting the Git changes
// area above the collapsible commit history graph pane.
type gitGraphSplitSpec struct {
	graphH       float32
	minGraph     float32
	maxGraph     float32
	resetGraph   float32
	showSplitter bool
}

// computeGitGraphSplitLayout computes the height and splitter bounds for the
// commit graph section when both changes and graph sections are expanded.
func computeGitGraphSplitLayout(availH, graphRatio float32, changesOpen, graphOpen bool, minChanges, minGraph float32) gitGraphSplitSpec {
	if !changesOpen || !graphOpen {
		return gitGraphSplitSpec{}
	}
	if availH <= 0 {
		availH = minChanges + minGraph
	}
	// A ratio of 1 lets the graph cover a pane whose minimum is zero, such
	// as the empty changes hint. Anything outside (0, 1] falls back to the
	// default split.
	if graphRatio <= 0 || graphRatio > 1 {
		graphRatio = 0.45
	}
	totalMin := minChanges + minGraph
	if totalMin > availH && totalMin > 0 {
		scale := availH / totalMin
		minChanges *= scale
		minGraph *= scale
	}
	maxGraph := max(minGraph, availH-minChanges)
	resetGraph := max(minGraph, min(availH*0.45, maxGraph))
	graphH := max(minGraph, min(availH*graphRatio, maxGraph))
	return gitGraphSplitSpec{
		graphH:       graphH,
		minGraph:     minGraph,
		maxGraph:     maxGraph,
		resetGraph:   resetGraph,
		showSplitter: true,
	}
}

const (
	gitGraphTab = iota
	gitStashTab
)

const gitGraphPrefetchRows = 3

// gitGraphHeader renders the header for commit history and stashes.
func (w *Workbench) gitGraphHeader(c *ui.Context, p *theme.Palette) {
	g := &w.git
	title := locales.GitGroupGraph()
	chev := icons.ChevronDown
	if g.graphCollapsed {
		chev = icons.ChevronRight
	}
	ui.Row(c.Key("git-head-graph-row")).Height(theme.GitGroupHeight).Shrink(0).
		Padding(0, theme.Space6, 0, theme.Space8).Gap(theme.Space2).AlignItems(ui.Center).Children(func() {
		if n := len(g.stash.items); n > 0 {
			IconButton{Icon: chev, Label: title}.Build(c.Key("git-head-graph")).Expanded(!g.graphCollapsed).
				OnClick(func() { g.graphCollapsed = !g.graphCollapsed })
			Pills(c.Key("git-graph-tabs"), title, &g.stash.tab, []Pill{
				{Text: title},
				{Text: locales.GitStashSectionCount(n)},
			}).OnChange(func() { g.graphCollapsed = false })
			if g.stash.tab == gitStashTab {
				ui.Spacer(c)
				more := IconButton{Icon: icons.More, Label: locales.ActionMore(), Disabled: g.writeBlocked()}.
					Build(c.Key("git-stash-more"))
				w.popupMenu(c, p, more, popupMenuOptions{ID: "stash-commands", At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd}, func() []menuEntry {
					return []menuEntry{{Icon: icons.Delete, Label: locales.GitStashClear(), Danger: true, Do: w.askClearStash}}
				})
			}
			return
		}
		toggle := ui.ButtonBase(c.Key("git-head-graph")).Grow(1).MinWidth(0).Height(theme.GitGroupHeight).
			Gap(theme.Space6).Justify(ui.Start).Cursor(ui.CursorPointer).
			Role(ui.RoleHeading).Label(title).Expanded(!g.graphCollapsed)
		if toggle.Hovered() || toggle.Pressed() {
			toggle.Background(p.Hover).Radius(theme.RadiusS)
		}
		toggle.Children(func() {
			ui.Icon(c, chev).FontSize(theme.TreeChevron).TextColor(p.Text3).Shrink(0)
			ui.Text(c, title).FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).
				TextColor(p.Text2).SingleLine().MinWidth(0).Shrink(1)
		})
		toggle.OnClick(func() { g.graphCollapsed = !g.graphCollapsed })
		w.gitGraphTools(c, p)
	})
}

func (w *Workbench) gitGraphTools(c *ui.Context, p *theme.Palette) {
	g := &w.git
	if g.repo != nil {
		IconButton{Icon: icons.Maximize, Label: locales.GitLogOpen(), Keys: w.shortcut("git.showLog")}.
			Build(c.Key("git-graph-open-log")).OnClick(w.showGitLog)
	}
	scopeLabel := locales.GitGraphScopeAll()
	if g.historyScope == gitx.LogHead {
		scopeLabel = locales.GitGraphScopeCurrent()
	}
	scopeBtn := ui.ButtonBase(c.Key("git-graph-scope")).Height(theme.IconButtonSmall).
		Padding(0, theme.Space5).Gap(theme.Space4).Radius(theme.RadiusS).Shrink(0).
		Cursor(ui.CursorPointer).Label(locales.GitGraphScopeToggle()).Tooltip(locales.GitGraphScopeToggle())
	if scopeBtn.Hovered() || scopeBtn.Pressed() {
		scopeBtn.Background(p.Hover)
	}
	scopeBtn.Children(func() {
		ui.Icon(c, icons.Branch).FontSize(theme.IconSmall).TextColor(p.Text2).Shrink(0)
		ui.Text(c, scopeLabel).FontSize(theme.FontCaption).TextColor(p.Text2).SingleLine()
	})
	scopeBtn.OnClick(w.toggleHistoryScope)

	IconButton{
		Icon:     icons.Focus,
		Label:    locales.GitGraphLocateHead(),
		Disabled: len(g.history) == 0,
	}.Build(c.Key("git-graph-locate")).OnClick(w.locateHeadCommit)

	IconButton{
		Icon:     icons.Refresh,
		Label:    locales.GitGraphRefresh(),
		Disabled: g.historyLoading,
	}.Build(c.Key("git-graph-refresh")).OnClick(w.refreshGit)
}

// gitGraphPane renders the expanded Git commit history graph section.
func (w *Workbench) gitGraphPane(c *ui.Context, p *theme.Palette, fixedH float32, grow bool) {
	g := &w.git
	pane := ui.Column(c.Key("git-pane-graph")).AlignItems(ui.Stretch).MinHeight(0)
	if grow {
		pane.Grow(1)
	} else {
		pane.Height(fixedH).Shrink(0)
	}
	pane.Children(func() {
		w.gitGraphHeader(c, p)
		stash := len(g.stash.items) > 0 && g.stash.tab == gitStashTab
		waitingForStatus := g.repoState != nil && g.repoState.repo != nil && !g.repoState.loaded && g.repoState.sched != nil && g.repoState.readErr == ""
		if !stash && !waitingForStatus && (g.historyDirty || (!g.historyLoaded && !g.historyLoading && g.historyErr == "")) {
			w.loadGitHistory(true)
		}
		if len(g.stash.items) > 0 && !stash {
			ui.Row(c.Key("git-graph-tools")).Height(theme.GitGroupHeight).Shrink(0).Justify(ui.End).
				Padding(0, theme.Space6, 0, theme.Space8).Gap(theme.Space2).Children(func() { w.gitGraphTools(c, p) })
		}
		switch {
		case stash:
			w.gitStashPane(c, p)
		case !g.historyLoaded && (g.historyLoading || waitingForStatus):
			ui.Column(c).Grow(1).MinHeight(0).Center().Padding(theme.Space8).Children(func() {
				ui.Text(c, locales.GitGraphLoading()).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine()
			})
		case g.historyErr != "" && len(g.history) == 0:
			ui.Column(c).Grow(1).MinHeight(0).Center().Padding(theme.Space8).Children(func() {
				ui.Text(c, g.historyErr).FontSize(theme.FontCaption).TextColor(p.Deleted).TextAlign(ui.Center)
			})
		case len(g.history) == 0:
			ui.Column(c).Grow(1).MinHeight(0).Center().Padding(theme.Space8).Children(func() {
				ui.Text(c, locales.GitNoCommits()).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine()
			})
		default:
			w.gitGraphList(c, p)
		}
	})
}

func gitChangedFileButton(c *ui.Context, p *theme.Palette, f gitx.CommitFile, selected ...bool) ui.Element {
	b := gitChangedFileStyle(ui.ButtonBase(c)).Label(f.Path).Tooltip(f.Path)
	color := markColor(p, commitFileMark(f.Status).kind)
	switch {
	case len(selected) > 0 && selected[0]:
		color = p.AccentText
	case b.Hovered() || b.Pressed():
		b.Background(p.Hover)
	}
	b.Children(func() {
		gitChangedFileContent(c, p, f, f.Path, color)
	})
	return b
}

func gitChangedFileStyle(row ui.Element) ui.Element {
	return row.Height(theme.GitRowHeight).Padding(0, theme.Space6).Radius(theme.RadiusS).
		Gap(theme.Space6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
}

func gitChangedFileContent(c *ui.Context, p *theme.Palette, f gitx.CommitFile, name string, color ui.Color) {
	mark := commitFileMark(f.Status)
	ui.Image(c, fileicons.Lookup(path.Base(f.Path), false, false)).Size(theme.FileIconSize, theme.FileIconSize).Shrink(0)
	ui.Text(c, name).FontSize(theme.FontUI).TextColor(color).SingleLine().MinWidth(0).Grow(1)
	ui.Text(c, mark.letter).Font(theme.CodeFont).FontSize(theme.FontLetter).TextColor(markColor(p, mark.kind)).
		Width(theme.GitLetterWidth).TextAlign(ui.Center).Shrink(0).Label(markName(mark)).Tooltip(markName(mark))
}

func (r gitGraphRow) key() string {
	switch r.kind {
	case graphRowCommit:
		return "c:" + r.hash
	case graphRowDetailLoading:
		return "l:" + r.hash
	case graphRowDetailError:
		return "e:" + r.hash
	case graphRowDetailMeta:
		return "m:" + r.hash
	case graphRowDetailFile:
		return "f:" + r.hash + ":" + r.file.Path
	default:
		return "more"
	}
}

// Restore the last laid-out position when a refresh changes the row order.
// The last key closure owns the immutable rows of that layout, including
// when the graph was hidden through multiple refreshes.
func (g *gitState) restoreGraphView(previous []gitGraphRow) {
	first, last := g.historyList.Visible()
	key, rows := g.historyList.Key, g.graphRows
	if key == nil || last < first || len(rows) == 0 {
		return
	}
	at := key(first).(string)
	if first < len(rows) && first < len(previous) && key(0) == rows[0].key() &&
		previous[0].key() == rows[0].key() && at == rows[first].key() && previous[first].key() == at {
		return
	}
	target := 0
	if g.historyScroll.Y > 0 {
		target = graphAnchorRow(rows, at, first)
	}
	g.historyList.ScrollTo(target, ui.Start)
}

func graphAnchorRow(rows []gitGraphRow, key string, oldIndex int) int {
	commitKey := ""
	if parts := strings.SplitN(key, ":", 3); len(parts) > 1 {
		commitKey = "c:" + parts[1]
	}
	commit := -1
	for i, row := range rows {
		k := row.key()
		if k == key {
			return i
		}
		if k == commitKey {
			commit = i
		}
	}
	if commit >= 0 {
		return commit
	}
	return min(oldIndex, len(rows)-1)
}

func (w *Workbench) gitGraphList(c *ui.Context, p *theme.Palette) {
	g := &w.git
	rows := g.graphRows
	selected := keyboardRows(&g.historyList)
	g.historyList.Key = func(i int) any { return rows[i].key() }
	g.historyList.Label = func(i int) string {
		r := rows[i]
		switch r.kind {
		case graphRowCommit:
			if r.commitIdx < len(g.history) {
				return g.history[r.commitIdx].Subject
			}
		case graphRowDetailFile:
			return r.file.Path
		case graphRowLoadMore:
			return locales.GitGraphLoadMore()
		}
		return ""
	}
	g.historyList.NearEnd = gitGraphPrefetchRows
	g.historyList.EndReached = func(_ int) {
		if g.historyErr == "" {
			w.loadGitHistory(false)
		}
	}
	listTheme(c, p).Children(func() {
		list := ui.List(c.Key("git-list-graph"), &g.historyList, len(rows)).Grow(1).MinHeight(0).
			TrackScroll(&g.historyScroll).Padding(0, theme.ScrollbarGutter, theme.Space4, 0).
			Label(locales.GitGroupGraph())
		if list.Focused() && list.Shortcut(0, ui.KeyEnter) && *selected >= 0 && *selected < len(rows) {
			w.activateGitGraphRow(rows[*selected])
		}
		list.Rows(func(row ui.ListRow) { w.gitGraphRow(row, p, rows[row.Index]) })
	})
}

func (w *Workbench) gitGraphRow(row ui.ListRow, p *theme.Palette, r gitGraphRow) {
	switch r.kind {
	case graphRowCommit:
		w.gitCommitRow(row, p, r.commitIdx)
	case graphRowDetailLoading:
		w.gitCommitLoadingRow(row, p)
	case graphRowDetailError:
		w.gitCommitErrorRow(row, p)
	case graphRowDetailMeta:
		w.gitCommitMetaRow(row, p, r.hash)
	case graphRowDetailFile:
		w.gitCommitFileRow(row, p, r.hash, r.file)
	case graphRowLoadMore:
		w.gitLoadMoreRow(row, p)
	}
}

func (w *Workbench) activateGitGraphRow(row gitGraphRow) {
	switch row.kind {
	case graphRowCommit:
		w.toggleCommitExpand(row.hash)
	case graphRowDetailFile:
		if detail, ok := w.git.details[row.hash]; ok {
			w.openCommitDiff(detail, row.file)
		}
	case graphRowLoadMore:
		if !w.git.historyMoreBusy {
			w.loadGitHistory(false)
		}
	}
}

func (w *Workbench) gitCommitRow(row ui.ListRow, p *theme.Palette, idx int) {
	c := row.Context
	g := &w.git
	if idx < 0 || idx >= len(g.history) || idx >= len(g.historyGraph) {
		return
	}
	cm := g.history[idx]
	gr := g.historyGraph[idx]
	expanded := g.expandedHash == cm.Hash
	hovered := row.Hovered()

	rowBg := p.Base
	if hovered {
		rowBg = p.Hover.Over(rowBg)
	}

	tip := commitTooltip(cm, time.Now())
	e := ui.Row(c).Height(theme.GitGraphRowHeight).Padding(0, theme.Space6, 0, 0).Gap(theme.Space4).
		Radius(theme.RadiusS).FontSize(theme.FontCaption).TextColor(p.Text).
		Cursor(ui.CursorPointer).Label(cm.Subject).Tooltip(tip).Expanded(expanded)
	if hovered {
		e.Background(p.Hover)
	}

	graphW := theme.GitGraphPadLeft + float32(gr.MaxLane+1)*theme.GitGraphLaneWidth
	primaryRef, hasPrimaryRef := primaryCommitRef(cm.Refs)

	e.Children(func() {
		ui.Box(c).Width(graphW).Height(theme.GitGraphRowHeight).Shrink(0).Draw(func(pt *ui.Painter, rect ui.Rect) {
			drawCommitGraph(pt, rect, gr, p, rowBg)
		})
		subj := ui.Text(c, cm.Subject).FontSize(theme.FontCaption).TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1).Grow(1)
		if expanded || row.Selected() {
			subj.TextColor(p.AccentText)
		}
		if cm.IsHead {
			subj.FontWeight(theme.WeightSemibold)
		}
		if hasPrimaryRef {
			refBg, refColor := p.Hover, p.Text2
			if primaryRef.Kind == gitx.RefHead {
				refBg, refColor = p.Select, p.AccentText
			} else if primaryRef.Kind == gitx.RefTag {
				refBg, refColor = p.WarnSoft, p.Warning
			}
			ui.Row(c).Height(theme.GitRefHeight).MaxWidth(theme.GitRefMaxWidth).Padding(0, theme.Space5).
				Center().Radius(theme.RadiusS).Background(refBg).Shrink(0).Children(func() {
				ui.Text(c, primaryRef.Name).FontSize(theme.FontCount).FontWeight(theme.WeightSemibold).
					TextColor(refColor).SingleLine().MinWidth(0).Shrink(1)
			})
		}
	})
	if e.RowClicked() {
		w.toggleCommitExpand(cm.Hash)
	}
	w.contextMenu(e, func() []menuEntry { g.historyList.Choose(row.Index); return w.commitContextMenuEntries(cm) })
}

func (w *Workbench) commitContextMenuEntries(cm gitx.LogCommit) []menuEntry {
	return w.gitCommitMenuForEntries([]gitLogEntry{{repo: w.git.repoState, commit: cm}})
}

func (w *Workbench) gitCommitLoadingRow(row ui.ListRow, p *theme.Palette) {
	c := row.Context
	ui.Row(c).Padding(theme.Space4, theme.Space8, theme.Space4, theme.Space16).Children(func() {
		ui.Text(c, locales.GitCommitLoading()).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine()
	})
}

func (w *Workbench) gitCommitErrorRow(row ui.ListRow, p *theme.Palette) {
	c := row.Context
	ui.Row(c).Padding(theme.Space4, theme.Space8, theme.Space4, theme.Space16).Children(func() {
		ui.Text(c, w.git.detailErr).FontSize(theme.FontCaption).TextColor(p.Deleted).SingleLine().MinWidth(0).Shrink(1)
	})
}

func (w *Workbench) gitCommitMetaRow(row ui.ListRow, p *theme.Palette, hash string) {
	c := row.Context
	detail, ok := w.git.details[hash]
	if !ok {
		return
	}
	ui.Column(c).Margin(theme.Space2, theme.Space4, theme.Space4, theme.Space10).
		Padding(theme.Space6, theme.Space8).Gap(theme.Space3).AlignItems(ui.Stretch).
		Radius(theme.RadiusS).Background(p.Elev).Border(theme.Hairline, p.Line).Children(func() {
		ui.Row(c).Gap(theme.Space6).Children(func() {
			ui.Text(c, detail.Short).Font(theme.CodeFont).FontSize(theme.FontCaption).
				FontWeight(theme.WeightSemibold).TextColor(p.AccentText).SingleLine().Shrink(0).
				Tooltip(detail.Hash)
			IconButton{Icon: icons.Copy, Label: locales.GitCopyHash()}.Build(c.Key("copy-hash")).
				OnClick(func() {
					w.services.WriteClipboard(detail.Hash)
					w.toast(locales.GitHashCopied(detail.Short))
				})
			ui.Spacer(c)
			ui.Text(c, relTime(detail.When, time.Now())).FontSize(theme.FontCaption).
				TextColor(p.Text3).SingleLine().Shrink(0).
				Tooltip(historyDisplayDate(detail.When))
		})
		authorTip := detail.Author
		if detail.Email != "" {
			authorTip = detail.Author + " <" + detail.Email + ">"
		}
		ui.Text(c, detail.Author).FontSize(theme.FontCaption).TextColor(p.Text2).
			SingleLine().MinWidth(0).Shrink(1).Tooltip(authorTip)
		if detail.Body != "" {
			ui.Text(c, detail.Body).FontSize(theme.FontCaption).TextColor(p.Text2).MinWidth(0)
		}
		filesSummary := locales.GitCommitNoFiles()
		if len(detail.Files) > 0 {
			filesSummary = locales.GitCommitFilesCount(len(detail.Files))
		}
		ui.Text(c, filesSummary).FontSize(theme.FontCount).TextColor(p.Text3).SingleLine()
	})
}

func (w *Workbench) gitCommitFileRow(row ui.ListRow, p *theme.Palette, hash string, f gitx.CommitFile) {
	c := row.Context
	detail, ok := w.git.details[hash]
	if !ok {
		return
	}
	mark := commitFileMark(f.Status)
	name, dir := path.Base(f.Path), path.Dir(f.Path)
	if dir == "." {
		dir = ""
	}
	ui.Row(c).Height(theme.GitRowHeight).Margin(0, theme.Space4, 0, theme.Space10).Gap(theme.Space6).Children(func() {
		ui.Box(c).Width(theme.Hairline).Height(theme.GitRowHeight).Background(p.Guide).Shrink(0)
		e := ui.Row(c).Grow(1).MinWidth(0).Height(theme.GitRowHeight).
			Padding(0, theme.Space6, 0, theme.Space6).Gap(theme.Space6).
			Radius(theme.RadiusS).FontSize(theme.FontUI).TextColor(p.Text).
			Cursor(ui.CursorPointer).Label(name).Tooltip(f.Path)
		if row.Hovered() {
			e.Background(p.Hover)
		}
		e.Children(func() {
			ui.Image(c, fileicons.Lookup(name, false, false)).Size(theme.FileIconSize, theme.FileIconSize).Shrink(0)
			title := ui.Text(c, name).TextColor(markColor(p, mark.kind)).SingleLine().MinWidth(0).Shrink(0).
				MaxWidth(theme.TabTitleMax)
			if row.Selected() {
				title.TextColor(p.AccentText)
			}
			if mark.kind == markDeleted {
				title.Strikethrough()
			}
			ui.Text(c, dir).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
			ui.Spacer(c)
			ui.Text(c, mark.letter).Font(theme.CodeFont).FontSize(theme.FontLetter).TextColor(markColor(p, mark.kind)).
				Width(theme.GitLetterWidth).TextAlign(ui.Center).Shrink(0).Label(markName(mark)).Tooltip(markName(mark))
		})
		if e.RowClicked() {
			w.openCommitDiff(detail, f)
		}
	})
}

func (w *Workbench) gitLoadMoreRow(row ui.ListRow, p *theme.Palette) {
	c := row.Context
	g := &w.git
	loading := g.historyLoading || g.historyMoreBusy
	ui.Column(c).MinHeight(theme.GitGraphRowHeight).Center().Padding(0, theme.Space8).Children(func() {
		IconButton{Icon: icons.ChevronDown, Label: locales.GitGraphLoadMore(), Disabled: loading}.
			Build(c.Key("git-load-more")).OnClick(func() { w.loadGitHistory(false) })
		if loading {
			ui.Text(c, locales.GitGraphLoadingMore()).FontSize(theme.FontCaption).TextColor(p.Text3).
				SingleLine().Role(ui.RoleStatus)
		}
	})
}

// commitFileMark maps a git diff-tree status byte to a gitMark.
func commitFileMark(status byte) gitMark {
	switch status {
	case 'A':
		return gitMark{markAdded, "A"}
	case 'D':
		return gitMark{markDeleted, "D"}
	case 'R', 'C':
		return gitMark{markModified, "R"}
	default:
		return gitMark{markModified, "M"}
	}
}

// primaryCommitRef selects the most informative ref badge to show inline on a
// compact commit row (preferring HEAD, then local branch, tag, remote).
func primaryCommitRef(refs []gitx.CommitRef) (gitx.CommitRef, bool) {
	if len(refs) == 0 {
		return gitx.CommitRef{}, false
	}
	best := refs[0]
	rank := func(k gitx.CommitRefKind) int {
		switch k {
		case gitx.RefHead:
			return 0
		case gitx.RefLocal:
			return 1
		case gitx.RefTag:
			return 2
		default:
			return 3
		}
	}
	for _, r := range refs[1:] {
		if rank(r.Kind) < rank(best.Kind) {
			best = r
		}
	}
	return best, true
}

func commitTooltip(cm gitx.LogCommit, now time.Time) string {
	var b strings.Builder
	b.WriteString(cm.Short)
	if len(cm.Refs) > 0 {
		b.WriteString(" (")
		for i, r := range cm.Refs {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(r.Name)
		}
		b.WriteByte(')')
	}
	b.WriteString("\n")
	b.WriteString(cm.Subject)
	b.WriteString("\n")
	b.WriteString(cm.Author)
	b.WriteString(" · ")
	b.WriteString(relTime(cm.When, now))
	return b.String()
}

// drawCommitGraph paints the commit graph lanes, curves, and commit node for
// one row into rect.
func drawCommitGraph(pt *ui.Painter, rect ui.Rect, gr gitx.GraphRow, p *theme.Palette, rowBg ui.Color) {
	laneX := func(col int) float32 {
		return rect.X + theme.GitGraphPadLeft + float32(col)*theme.GitGraphLaneWidth
	}
	topY := rect.Y
	midY := rect.Y + rect.H/2
	botY := rect.Y + rect.H
	strokeW := theme.GitGraphStroke
	cornerR := min(theme.GitGraphLaneWidth*theme.GitGraphCornerRatio, (rect.H/2)*theme.GitGraphCornerRatio)

	var path ui.Path
	for _, e := range gr.Edges {
		col := p.GraphColor(e.Color)
		x0 := laneX(e.FromCol)
		x1 := laneX(e.ToCol)
		switch e.Kind {
		case gitx.GraphPass:
			if e.FromCol == e.ToCol {
				pt.Line(x0, topY, x0, botY, strokeW, col)
			} else {
				path.Reset().Cap(ui.ButtCap).
					MoveTo(x0, topY).
					CubeTo(x0, midY, x1, midY, x1, botY)
				pt.StrokePath(&path, strokeW, col)
			}
		case gitx.GraphTop:
			if e.FromCol == e.ToCol {
				pt.Line(x0, topY, x0, midY, strokeW, col)
			} else {
				dx := x1 - x0
				dir := float32(1)
				if dx < 0 {
					dir = -1
					dx = -dx
				}
				cr := min(cornerR, dx)
				path.Reset().Cap(ui.ButtCap).
					MoveTo(x0, topY).
					LineTo(x0, midY-cr).
					QuadTo(x0, midY, x0+dir*cr, midY).
					LineTo(x1, midY)
				pt.StrokePath(&path, strokeW, col)
			}
		case gitx.GraphBottom:
			if e.FromCol == e.ToCol {
				pt.Line(x0, midY, x0, botY, strokeW, col)
			} else {
				dx := x1 - x0
				dir := float32(1)
				if dx < 0 {
					dir = -1
					dx = -dx
				}
				cr := min(cornerR, dx)
				path.Reset().Cap(ui.ButtCap).
					MoveTo(x0, midY).
					LineTo(x1-dir*cr, midY).
					QuadTo(x1, midY, x1, midY+cr).
					LineTo(x1, botY)
				pt.StrokePath(&path, strokeW, col)
			}
		}
	}

	cx := laneX(gr.Lane)
	cy := midY
	nodeCol := p.GraphColor(gr.Color)
	if gr.IsMerge || gr.IsHead {
		haloR := theme.GitGraphRingRadius + theme.GitGraphHaloExtra
		fillCircle(pt, cx, cy, haloR, rowBg)
		strokeCircle(pt, cx, cy, theme.GitGraphRingRadius, strokeW, nodeCol)
		fillCircle(pt, cx, cy, theme.GitGraphInnerRadius, nodeCol)
	} else {
		haloR := theme.GitGraphDotRadius + theme.GitGraphHaloExtra
		fillCircle(pt, cx, cy, haloR, rowBg)
		fillCircle(pt, cx, cy, theme.GitGraphDotRadius, nodeCol)
	}
}

func fillCircle(pt *ui.Painter, cx, cy, r float32, c ui.Color) {
	pt.Fill(ui.Rect{X: cx - r, Y: cy - r, W: r * 2, H: r * 2}, c, r)
}

func strokeCircle(pt *ui.Painter, cx, cy, r, w float32, c ui.Color) {
	pt.Stroke(ui.Rect{X: cx - r, Y: cy - r, W: r * 2, H: r * 2}, c, r, w)
}
