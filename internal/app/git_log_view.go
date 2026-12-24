package app

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) gitLogView(c *ui.Context, p *theme.Palette) {
	s := &w.git.log
	repos := w.ensureGitLogRepos()
	if len(repos) == 0 {
		emptyState(c, p, icons.Repo, locales.GitNotRepoTitle(), "")
		return
	}
	if !s.debounce.IsZero() {
		if delay := time.Until(s.debounce); delay > 0 {
			c.After(delay)
		} else {
			if s.dirty {
				w.loadGitLogMetadata()
			}
			w.loadGitLog(true, true)
		}
	} else if s.dirty || !s.loaded && !s.loading {
		w.loadGitLog(true, false)
		w.loadGitLogMetadata()
	}
	// ui.SplitPercent takes percentages; anything outside (1, 99) is unset
	// or a stale fraction and falls back to the default.
	if s.state.BranchRatio <= 1 || s.state.BranchRatio >= 99 {
		s.state.BranchRatio = theme.GitLogBranchRatio
	}
	if s.state.DetailRatio <= 1 || s.state.DetailRatio >= 99 {
		s.state.DetailRatio = theme.GitLogDetailRatio
	}
	root := ui.Column(c.Key("git-log")).Bind(&s.pane).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Clip()
	s.focused = s.pane.FocusWithin(c)
	w.gitScopedKeys(c, &s.pane, "gitLogFocus")
	root.Children(func() {
		w.gitLogFilters(c, p)
		ui.SplitPercent(c.Key("git-log-branch-split"), &s.state.BranchRatio,
			func() { w.gitLogBranches(c, p) },
			func() {
				ui.SplitPercent(c.Key("git-log-detail-split"), &s.state.DetailRatio,
					func() { w.gitLogTable(c, p) },
					func() { w.gitLogDetails(c, p) }).
					Grow(1).MinWidth(0).MinHeight(0).SplitReset(theme.GitLogDetailRatio)
			}).Grow(1).MinWidth(0).MinHeight(0).SplitReset(theme.GitLogBranchRatio)
	})
}

func (w *Workbench) gitLogBranches(c *ui.Context, p *theme.Palette) {
	s := &w.git.log
	if s.collapsed == nil {
		s.collapsed = map[string]bool{}
	}
	b := branchPicker{branches: s.metadata.branches, tags: s.metadata.tags, remotes: s.metadata.remotes, collapsed: s.collapsed}
	items := append([]branchItem{{id: "all"}, {id: "head"}}, b.branchItems()...)
	listTheme(c, p).Children(func() {
		ui.List(c.Key("git-log-branches"), &s.branchesList, len(items)).Grow(1).MinHeight(0).
			Label(locales.GitLogBranches()).ItemKey(func(i int) any { return items[i].id }).
			Rows(func(row ui.ListRow) { w.gitLogBranchRow(row.Context, p, items[row.Index]) })
	})
}

func (w *Workbench) gitLogBranchRow(c *ui.Context, p *theme.Palette, it branchItem) {
	s := &w.git.log
	e := menuEntry{}
	switch {
	case it.id == "all":
		e.Label, e.Icon, e.Checked = locales.GitLogAll(), icons.Repo, !s.state.Head && len(s.state.Refs) == 0
		e.Do = func() { s.state.Refs, s.state.Head = nil, false; w.gitLogFilterChanged() }
	case it.id == "head":
		e.Label, e.Icon, e.Checked = "HEAD", icons.Commit, s.state.Head
		e.Do = func() { s.state.Refs, s.state.Head = nil, true; w.gitLogFilterChanged() }
	case it.header != "":
		e.Label, e.Icon = it.header, icons.ChevronDown
		if s.collapsed[it.id] {
			e.Icon = icons.ChevronRight
		}
		e.Do = func() { s.collapsed[it.id] = !s.collapsed[it.id] }
	default:
		e.Label, e.Icon, e.Checked = it.name(), icons.Branch, slices.Contains(s.state.Refs, it.ref())
		if it.tag.Name != "" {
			e.Icon = icons.KindField
		}
	}
	button := branchMenuButton(c.Key(it.id), p, e).AlignSelf(ui.Stretch).
		Margin(0, 0, 0, gitLogBranchInset(it))
	if e.Do != nil {
		button.OnClick(e.Do)
		return
	}
	if !s.multi && button.DoubleClicked() {
		services := c.Services()
		w.chooseBranch(it)
		services.Invalidate()
	} else if button.Clicked() {
		s.state.Head = false
		if button.ClickModifiers()&w.gitLogMod() != 0 {
			s.state.Refs = toggleGitLogValue(s.state.Refs, it.ref())
		} else {
			s.state.Refs = []string{it.ref()}
		}
		w.gitLogFilterChanged()
	}
	if !s.multi {
		w.contextMenu(button, func() []menuEntry { return w.branchSubmenuEntries(it) })
	}
}

// gitLogBranchInset steps a log branch row in from the section headers.
// A local branch, a tag, and a remote's own header take one step, so
// "origin 分支" sits under "远程分支". A branch on that remote takes a
// second step.
func gitLogBranchInset(it branchItem) float32 {
	return float32(gitLogBranchLevel(it)) * theme.Space12
}

func gitLogBranchLevel(it branchItem) int {
	switch {
	case it.id == "all" || it.id == "head":
		return 0
	case it.header != "":
		if strings.HasPrefix(it.id, "remote:") {
			return 1
		}
		return 0
	case it.remote != "":
		return 2
	default:
		return 1
	}
}

func (w *Workbench) gitLogMod() ui.Modifiers {
	if w.goos == "darwin" {
		return ui.Super
	}
	return ui.Ctrl
}

func (s *gitLogState) tableCommits() []gitx.LogCommit {
	if s.pinned == nil || slices.ContainsFunc(s.commits, func(cm gitx.LogCommit) bool { return cm.Hash == s.pinned.Hash }) {
		return s.commits
	}
	return append([]gitx.LogCommit{*s.pinned}, s.commits...)
}

func (w *Workbench) gitLogTable(c *ui.Context, p *theme.Palette) {
	s := &w.git.log
	defaultRepo := w.gitLogSingleRepo()
	rows := s.tableEntries(defaultRepo)
	baseLen := len(s.commits)
	if s.multi {
		baseLen = len(s.entries)
	}
	pinned := len(rows) > baseLen
	if s.exactEntry != nil {
		entry := *s.exactEntry
		cm := entry.commit
		branchMenuButton(c.Key("git-log-exact"), p, menuEntry{Icon: icons.Focus, Label: locales.GitLogJump(cm.Short, cm.Subject)}).
			OnClick(func() { w.selectGitLogEntry(entry) })
	} else if s.exact != nil {
		cm := *s.exact
		branchMenuButton(c.Key("git-log-exact"), p, menuEntry{Icon: icons.Focus, Label: locales.GitLogJump(cm.Short, cm.Subject)}).
			OnClick(func() { w.selectGitLogCommit(cm) })
	}
	head := w.gitLogTableHeader(c, p)
	if s.err != "" || len(rows) == 0 {
		label, color := s.err, p.Deleted
		if label == "" {
			label, color = locales.GitNoCommits(), p.Text2
			if s.loading {
				label = locales.GitGraphLoading()
			}
		}
		ui.Text(c, label).FontSize(theme.FontUI).TextColor(color).Padding(theme.Space8)
		if len(rows) == 0 {
			return
		}
	}
	at := keyboardRows(&s.list)
	if s.scrollMode != gitLogScrollNone {
		first, last := s.list.Visible()
		target := s.scrollTargetEntry(rows, first, last)
		if s.scrollMode == gitLogScrollCommit && target < len(rows) && rows[target].key() == s.scrollHash {
			s.list.Choose(target)
		}
		s.list.ScrollTo(target, ui.Start)
		s.scrollMode, s.scrollHash = gitLogScrollNone, ""
	}
	if pinned && s.selected.Has(rows[0].key()) && s.selected.Len() > 1 {
		if *at == 0 {
			s.selected.Clear()
			s.selected.Add(rows[0].key())
		} else {
			s.selected.Remove(rows[0].key())
		}
	}
	if *at >= 0 && *at < len(rows) && s.selected.Has(rows[*at].key()) {
		w.loadGitLogDetailEntry(rows[*at])
	} else {
		for _, entry := range rows {
			if s.selected.Has(entry.key()) {
				w.loadGitLogDetailEntry(entry)
				break
			}
		}
		if s.selected.Len() == 0 && (s.detailKey != "" || s.detailHash != "") {
			s.detailGeneration++
			s.detailRepo, s.detailRepoGen = nil, 0
			s.detailKey, s.detailHash, s.detailError, s.detail = "", "", "", gitx.CommitDetail{}
		}
	}
	s.list.EndReached = func(_ int) { w.loadGitLog(false, false) }
	s.list.NearEnd = 3
	listTheme(c, p).Children(func() {
		list := ui.List(c.Key("git-log-table"), &s.list, len(rows)).Bind(&s.table).Grow(1).MinHeight(0).
			Label(locales.GitLogTitle()).ItemKey(func(i int) any { return rows[i].key() }).Selection(&s.selected).
			TrackScroll(&s.scroll).Padding(0, theme.ScrollbarGutter, 0, 0).
			RowWidth(gitLogRowMinWidth(s.graphWidth, s.multi, gitLogShowsPath(s.state), s.state.Columns))
		head.ScrollWith(list)
		if s.focusTable {
			s.table.Focus(c)
			s.focusTable = false
		}
		w.gitScopedKeys(c, &s.table, "gitLogTableFocus")
		list.OnShortcut(0, ui.KeyEnter, w.openFirstGitLogFile)
		list.Rows(func(row ui.ListRow) { w.gitLogCommitRow(row, p, rows[row.Index], pinned) })
	})
}

func (w *Workbench) gitLogTableHeader(c *ui.Context, p *theme.Palette) ui.Element {
	s := &w.git.log
	head := ui.Row(c.Key("git-log-columns")).Height(theme.GitRowHeight).Shrink(0).Gap(theme.Space6).
		AlignItems(ui.Stretch).Clip().
		Padding(0, theme.ScrollbarGutter, 0, theme.Space6).Background(p.InsetChrome())
	head.Children(func() {
		if s.multi {
			ui.Box(c).Width(theme.GitLogRepoBarWidth).Shrink(0).AlignSelf(ui.Center)
		} else {
			ui.Row(c).Width(s.graphWidth).Shrink(0).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Branch).FontSize(theme.IconSmall).TextColor(p.Text2).Label(locales.GitGroupGraph())
			})
		}
		cols := gitLogColumns(s.multi, gitLogShowsPath(s.state))
		for i, col := range cols {
			w.gitLogHeaderColumn(c, p, col, i == len(cols)-1)
		}
	})
	return head
}

func gitLogCell(c *ui.Context, color ui.Color, label string, width float32) ui.Element {
	t := ui.Text(c, label).FontSize(theme.FontCaption).TextColor(color).SingleLine().MinWidth(0)
	if width == 0 {
		return t.Grow(1)
	}
	return t.Width(width).Shrink(1)
}

func (w *Workbench) gitLogCommitRow(row ui.ListRow, p *theme.Palette, entry gitLogEntry, pinned bool) {
	c, s := row.Context, &w.git.log
	cm := entry.commit
	key := entry.key()
	bg, color := p.Base, p.Text
	line := ui.Row(c.Key("git-log-commit-"+key)).Height(theme.GitGraphRowHeight).Gap(theme.Space6).
		AlignItems(ui.Stretch).
		Padding(0, 0, 0, theme.Space6).Radius(theme.RadiusS).Cursor(ui.CursorPointer).
		Tooltip(commitTooltip(cm, time.Now())).Label(cm.Subject)
	switch {
	case row.Selected():
		bg, color = p.Select.Over(bg), p.AccentText
	case row.Hovered():
		bg = p.Hover.Over(bg)
	}
	i := row.Index
	if pinned {
		i--
	}
	line.Children(func() {
		if s.multi {
			colorIdx := entry.repoIndex
			if entry.repo != nil {
				colorIdx = w.gitLogRepoColorIndex(entry.repo)
			}
			barTip := entry.repoTip
			if barTip == "" {
				barTip = entry.repoName
			}
			ui.Box(c.Key("repo-bar")).Width(theme.GitLogRepoBarWidth).Height(theme.GitRefHeight).
				Radius(theme.RadiusFull).Background(p.GraphColor(colorIdx)).Shrink(0).
				Label(entry.repoName).Tooltip(barTip)
			repoColor := p.Text3
			if row.Selected() {
				repoColor = p.AccentText
			}
			w.gitLogDataColumn(c, gitLogColumnSpec(gitLogColRepo)).Tooltip(barTip).Children(func() {
				ui.Text(c, entry.repoName).FontSize(theme.FontCaption).TextColor(repoColor).SingleLine().MinWidth(0)
			})
		} else {
			graph := ui.Box(c).Width(s.graphWidth).Height(theme.GitGraphRowHeight).Shrink(0).Clip()
			if i >= 0 && i < len(s.graph) {
				gr := s.graph[i]
				graph.Draw(func(pt *ui.Painter, r ui.Rect) { drawCommitGraph(pt, r, gr, p, bg) })
			}
		}
		w.gitLogSubject(c, p, color, key, cm, w.gitLogDataColumn(c, gitLogColumnSpec(gitLogColSubject)))
		w.gitLogDataColumn(c, gitLogColumnSpec(gitLogColAuthor)).Children(func() {
			ui.Text(c, cm.Author).FontSize(theme.FontCaption).TextColor(color).SingleLine().MinWidth(0)
		})
		w.gitLogDataColumn(c, gitLogColumnSpec(gitLogColDate)).Tooltip(historyDisplayDate(cm.When)).Children(func() {
			ui.Text(c, relTime(cm.When, time.Now())).FontSize(theme.FontCaption).TextColor(color).SingleLine().MinWidth(0)
		})
		w.gitLogDataColumn(c, gitLogColumnSpec(gitLogColHash)).Children(func() {
			ui.Text(c, cm.Short).FontSize(theme.FontCaption).TextColor(color).SingleLine().MinWidth(0).Font(theme.CodeFont)
		})
		if s.state.Follow && gitLogCanFollow(s.state.Paths) {
			w.gitLogDataColumn(c, gitLogColumnSpec(gitLogColPath)).Children(func() {
				ui.Text(c, cm.Path).FontSize(theme.FontCaption).TextColor(color).SingleLine().MinWidth(0)
			})
		} else if folder := historyFolder(s.state); folder != "" {
			w.gitLogDataColumn(c, gitLogColumnSpec(gitLogColPath)).Children(func() {
				ui.Text(c, folder).FontSize(theme.FontCaption).TextColor(color).SingleLine().MinWidth(0)
			})
		}
	})
	w.contextMenu(line, func() []menuEntry {
		if !s.selected.Has(key) {
			s.selected.Clear()
			s.selected.Add(key)
			s.list.Choose(row.Index)
		}
		return w.gitCommitMenuForEntries(s.selectedEntries(w.gitLogSingleRepo()))
	})
}

func (w *Workbench) gitLogSubject(c *ui.Context, p *theme.Palette, color ui.Color, key string, cm gitx.LogCommit, box ui.Element) {
	box.Gap(theme.Space4).Clip().Children(func() {
		if pushed, known := w.git.log.pushed[key]; known && !pushed {
			ui.Box(c).Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).Background(p.Accent).
				Shrink(0).Label(locales.GitLogUnpushed()).Tooltip(locales.GitLogUnpushed())
		}
		// The subject keeps its content width and shrinks before the badges
		// only down to a readable minimum; badges then shrink to theirs.
		label := ui.Text(c, cm.Subject).FontSize(theme.FontCaption).TextColor(color).SingleLine().
			MinWidth(min(theme.GitLogSubjectMinWidth, gitLogTextWidth(c, cm.Subject))).Shrink(1)
		if cm.IsHead {
			label.FontWeight(theme.WeightBold)
		}
		gitLogRefBadges(c, p, cm.Refs)
	})
}

func gitLogTextWidth(c *ui.Context, text string) float32 {
	w, _ := c.MeasureText(0, ui.Span{Text: text, Size: theme.FontCaption})
	return w
}

func (w *Workbench) selectGitLogCommit(cm gitx.LogCommit) {
	rs := w.gitLogSingleRepo()
	w.selectGitLogEntry(gitLogEntry{repo: rs, commit: cm})
}

func (w *Workbench) selectGitLogEntry(entry gitLogEntry) {
	s := &w.git.log
	if entry.repo == nil {
		entry.repo = w.gitLogSingleRepo()
	}
	if s.multi && entry.repoKey == "" && entry.repo != nil {
		entry.repoKey = gitLogRepoKey(entry.repo)
		entry.repoName = entry.repo.displayName()
		entry.repoTip = gitLogRepoTooltip(entry.repo)
		entry.repoIndex = w.gitLogRepoColorIndex(entry.repo)
	}
	key := entry.key()
	base := s.baseEntries(w.gitLogSingleRepo())
	index := slices.IndexFunc(base, func(v gitLogEntry) bool { return v.key() == key })
	if index < 0 {
		cp := entry
		cm := entry.commit
		s.pinnedEntry, s.pinned, index = &cp, &cm, 0
	} else {
		s.pinnedEntry, s.pinned = nil, nil
	}
	s.selected.Clear()
	s.selected.Add(key)
	keyboardRows(&s.list)
	s.list.Choose(index)
	s.scrollMode, s.scrollHash = gitLogScrollCommit, key
	s.focusTable = true
	w.loadGitLogDetailEntry(entry)
}
