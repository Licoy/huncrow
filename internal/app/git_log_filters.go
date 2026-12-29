package app

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) gitLogFilters(c *ui.Context, p *theme.Palette) {
	s := &w.git.log
	ui.Column(c.Key("git-log-filter")).Shrink(0).AlignItems(ui.Stretch).Padding(theme.Space4, theme.Space8).
		BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Gap(theme.Space4).Children(func() {
		ui.Row(c.Key("git-log-filter-controls")).MinWidth(0).Gap(theme.Space4).Children(func() {
			in := (&formDialog{}).input(c.Key("git-log-search"), p, locales.GitLogSearch(), &s.state.Text, false).
				Bind(&s.filter).Placeholder(locales.GitLogSearchHint()).OnChange(w.gitLogFilterChanged)
			in.OnSubmit(func() {
				if s.exactEntry != nil && s.debounce.IsZero() {
					w.selectGitLogEntry(*s.exactEntry)
					return
				}
				if s.exact != nil && s.debounce.IsZero() {
					w.selectGitLogCommit(*s.exact)
					return
				}
				if s.loading || !s.debounce.IsZero() {
					s.jumpExact = true
				}
				if !s.debounce.IsZero() {
					w.loadGitLog(true, true)
				}
			})
			if s.focusFilter {
				s.filter.Focus(c)
				s.focusFilter = false
			}
			IconButton{Icon: icons.Code, Label: locales.GitLogRegex(), On: s.state.Regex}.
				Build(c.Key("git-log-regex")).OnClick(func() { s.state.Regex = !s.state.Regex; w.gitLogFilterChanged() })
			IconButton{Icon: icons.KindText, Label: locales.GitLogMatchCase(), On: s.state.MatchCase}.
				Build(c.Key("git-log-case")).OnClick(func() { s.state.MatchCase = !s.state.MatchCase; w.gitLogFilterChanged() })
			if w.git.isMultiRepoOpen() {
				w.gitLogRepoFilterMenu(c, p)
			}
			w.gitLogFilterMenu(c, p, "log-filter-branch", locales.GitLogBranches(), icons.Branch, w.gitLogRefEntries)
			w.gitLogWorktreeMenu(c, p, false)
			w.gitLogFilterMenu(c, p, "log-filter-author", locales.GitLogAuthor(), icons.Signoff, w.gitLogAuthorEntries)
			w.gitLogFilterMenu(c, p, "log-filter-date", locales.GitLogDate(), icons.Recent, w.gitLogDateEntries)
			branchMenuButton(c.Key("log-filter-path"), p, menuEntry{Label: locales.GitLogPath(), Icon: icons.Files}).OnClick(w.openGitLogPathForm)
			if gitLogCanFollow(s.state.Paths) {
				IconButton{Icon: icons.Blame, Label: locales.GitLogFollow(), On: s.state.Follow}.
					Build(c.Key("git-log-follow")).OnClick(func() { s.state.Follow = !s.state.Follow; w.gitLogFilterChanged() })
			}
			w.gitLogToolbar(c, p)
		})
		w.gitLogFilterChips(c, p)
	})
}

func (w *Workbench) gitLogFilterMenu(c *ui.Context, p *theme.Palette, id, label string, icon *ui.SVG, entries func() []menuEntry) {
	btn := branchMenuButton(c.Key(id), p, menuEntry{Label: label, Icon: icon})
	w.popupMenu(c, p, btn, popupMenuOptions{
		ID:        id,
		At:        ui.AnchorBottomStart,
		Self:      ui.AnchorTopStart,
		MarginTop: theme.Space4,
		MaxHeight: theme.MenuMaxHeight,
	}, entries)
}

func (w *Workbench) gitLogRepoFilterMenu(c *ui.Context, p *theme.Palette) {
	open := w.git.orderedOpenRepos()
	selected := w.gitLogRepos()
	label, icon := locales.GitLogRepos(), icons.Repo
	switch {
	case len(selected) == 1:
		label = selected[0].displayName()
		icon = repoIcon(selected[0].target)
	case len(selected) >= len(open) && len(open) > 0:
		label = locales.GitLogAllRepos()
	case len(selected) > 1:
		label = locales.GitLogReposCount(len(selected))
	}
	names := make([]string, 0, len(selected))
	for _, rs := range selected {
		names = append(names, rs.displayName())
	}
	tip := locales.GitLogRepos()
	if len(names) > 0 {
		tip = locales.GitLogRepos() + ": " + strings.Join(names, ", ")
	}
	btn := branchMenuButton(c.Key("log-filter-repo"), p, menuEntry{Label: label, Icon: icon}).Tooltip(tip)
	w.popupMenu(c, p, btn, popupMenuOptions{ID: "log-filter-repo", At: ui.AnchorBottomStart, Self: ui.AnchorTopStart, MaxHeight: theme.MenuMaxHeight}, func() []menuEntry {
		return w.gitLogRepoEntries(p)
	})
}

func (w *Workbench) gitLogRepoEntries(p *theme.Palette) []menuEntry {
	open := w.git.orderedOpenRepos()
	if len(open) == 0 {
		return nil
	}
	allSelected := true
	for _, rs := range open {
		if rs != nil && !rs.closed && rs.repo != nil && !w.gitLogRepoSelected(rs) {
			allSelected = false
			break
		}
	}
	entries := make([]menuEntry, 0, len(open)+2)
	entries = append(entries,
		menuEntry{
			Key:      "repo-all",
			Icon:     icons.Repo,
			Label:    locales.GitLogAllRepos(),
			Checked:  allSelected,
			Selected: allSelected,
			KeepOpen: true,
			Do:       func() { w.selectAllGitLogRepos() },
		},
		menuEntry{Sep: true},
	)
	for i, rs := range open {
		if rs == nil || rs.closed || rs.repo == nil {
			continue
		}
		target := rs
		on := w.gitLogRepoSelected(target)
		entries = append(entries, menuEntry{
			Key:      "repo-" + gitLogRepoKey(target),
			Icon:     repoIcon(target.target),
			Tint:     p.GraphColor(i),
			Label:    target.displayName(),
			Note:     repoRelLabel(target.target),
			Tooltip:  gitLogRepoTooltip(target),
			Checked:  on,
			Selected: on,
			KeepOpen: true,
			Do:       func() { w.toggleGitLogRepo(target) },
		})
	}
	return entries
}

func (w *Workbench) toggleGitLogRef(ref string) {
	s := &w.git.log
	if s.worktree != nil {
		w.setGitLogRefs([]string{ref}, false)
		return
	}
	w.setGitLogRefs(toggleGitLogValue(s.state.Refs, ref), false)
}

func (w *Workbench) gitLogRefEntries() []menuEntry {
	s := &w.git.log
	items := (&branchPicker{branches: s.metadata.branches, tags: s.metadata.tags, remotes: s.metadata.remotes}).branchItems()
	entries := []menuEntry{
		{Label: locales.GitLogAll(), Checked: s.worktree == nil && !s.state.Head && len(s.state.Refs) == 0, Do: func() { w.setGitLogRefs(nil, false) }},
		{Label: "HEAD", Checked: s.worktree == nil && s.state.Head, Do: func() { w.setGitLogRefs(nil, true) }},
	}
	for _, it := range items {
		if it.header != "" {
			entries = append(entries, menuEntry{Header: true, Label: it.header})
			continue
		}
		ref := it.ref()
		entries = append(entries, menuEntry{Label: it.name(), Checked: s.worktree == nil && slices.Contains(s.state.Refs, ref), KeepOpen: true, Do: func() {
			w.toggleGitLogRef(ref)
		}})
	}
	return entries
}

func (w *Workbench) gitLogAuthorEntries() []menuEntry {
	s := &w.git.log
	items := []menuEntry{{Search: &s.authorQuery, Label: locales.GitLogSearchAuthors()}}
	add := func(label, email string) {
		value := "<" + email + ">"
		items = append(items, menuEntry{Label: label, Note: email, Checked: slices.Contains(s.state.Authors, value), KeepOpen: true, Do: func() {
			s.state.Authors = toggleGitLogValue(s.state.Authors, value)
			w.gitLogFilterChanged()
		}})
	}
	if s.metadata.email != "" {
		add(locales.GitLogMe(), s.metadata.email)
	}
	for _, author := range s.metadata.authors {
		add(author.Name, author.Email)
	}
	if len(items) == 1 {
		items = append(items, menuEntry{Label: locales.GitLogNoAuthors(), Disabled: true})
	}
	return items
}

func gitLogDateLabel(value string) string {
	switch value {
	case "24h":
		return locales.GitLogLastDay()
	case "7d":
		return locales.GitLogLastWeek()
	case "30d":
		return locales.GitLogLastMonth()
	case "custom":
		return locales.GitLogCustomDate()
	default:
		return locales.GitLogAll()
	}
}

func (w *Workbench) gitLogDateEntries() []menuEntry {
	s := &w.git.log
	items := make([]menuEntry, 0, 5)
	for _, value := range []string{"", "24h", "7d", "30d", "custom"} {
		items = append(items, menuEntry{Label: gitLogDateLabel(value), Checked: s.state.Date == value, Do: func() {
			if value == "custom" {
				w.openGitLogDates()
				return
			}
			s.state.Date = value
			w.gitLogFilterChanged()
		}})
	}
	return items
}

func (w *Workbench) openGitLogDates() {
	s := &w.git.log
	st := s.state
	d := &formDialog{id: "git-log-date-dialog", title: locales.GitLogCustomDate(), primary: locales.GitLogApply()}
	d.rules = []formRule{
		{value: &st.Since, check: func() string { return gitLogDateProblem(st) }},
		{value: &st.Until, check: func() string { return gitLogDateProblem(st) }},
	}
	st.Date = "custom"
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		d.field(c, p, "git-log-since", locales.GitLogSince(), &st.Since, true, locales.GitLogDateFormat())
		d.field(c, p, "git-log-until", locales.GitLogUntil(), &st.Until, false, locales.GitLogDateFormat())
	}
	d.submit = func() {
		s.state.Date, s.state.Since, s.state.Until = st.Date, st.Since, st.Until
		w.dismissForm(d)
		w.gitLogFilterChanged()
	}
	w.showGitForm(d)
}

// gitLogWithoutFilters keeps the workspace's layout when replacing the query.
func gitLogWithoutFilters(f session.GitLog) session.GitLog {
	return session.GitLog{
		BranchRatio: f.BranchRatio, DetailRatio: f.DetailRatio, MessageRatio: f.MessageRatio,
		FileTree: f.FileTree, Columns: f.Columns,
	}
}

func (w *Workbench) gitLogFilterChips(c *ui.Context, p *theme.Palette) {
	s := &w.git.log
	f := s.state
	if s.worktree != nil {
		f.Head, f.Refs = false, nil
	}
	chips := gitLogChips(f)
	if s.worktree != nil {
		tree := s.worktree.tree
		label := locales.GitWorktreesTitle() + " · " + s.repo.pathStyle().Base(tree.Path) + " · " + describeWorktree(tree)
		chips = append(chips, gitLogChip{"worktree", tree.Path, label})
	}
	if len(chips) == 0 {
		return
	}
	ui.Row(c.Key("git-log-filter-chips")).Shrink(0).Gap(theme.Space4).Clip().Children(func() {
		ui.ScrollHorizontal(c.Key("git-log-chips-list")).Grow(1).MinWidth(0).Row().Gap(theme.Space4).Children(func() {
			for _, chip := range chips {
				branchMenuButton(c.Key(chip.kind+":"+chip.value), p, menuEntry{Label: chip.label, Icon: icons.Close, Checked: true}).
					Tooltip(locales.GitLogRemoveFilter(chip.label)).OnClick(func() {
					if chip.kind == "worktree" {
						w.clearGitLogWorktree()
						return
					}
					chip.remove(&s.state)
					w.gitLogFilterChanged()
				})
			}
		})
		IconButton{Icon: icons.Clear, Label: locales.GitLogClearFilters()}.Build(c.Key("git-log-clear")).OnClick(func() {
			w.clearGitLogWorktree()
			s.state = gitLogWithoutFilters(s.state)
			w.gitLogFilterChanged()
		})
	})
}

type gitLogChip struct{ kind, value, label string }

func gitLogChips(f session.GitLog) []gitLogChip {
	var chips []gitLogChip
	if f.Text != "" {
		chips = append(chips, gitLogChip{"text", f.Text, f.Text})
	}
	if f.Regex {
		chips = append(chips, gitLogChip{"regex", "", locales.GitLogRegex()})
	}
	if f.MatchCase {
		chips = append(chips, gitLogChip{"case", "", locales.GitLogMatchCase()})
	}
	if f.Head {
		chips = append(chips, gitLogChip{"head", "", "HEAD"})
	}
	for _, ref := range f.Refs {
		chips = append(chips, gitLogChip{"ref", ref, strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/"), "refs/tags/")})
	}
	for _, author := range f.Authors {
		chips = append(chips, gitLogChip{"author", author, strings.Trim(author, "<>")})
	}
	if f.Date != "" {
		chips = append(chips, gitLogChip{"date", f.Date, gitLogDateLabel(f.Date)})
	}
	for _, path := range f.Paths {
		chips = append(chips, gitLogChip{"path", path, path})
	}
	if f.Follow && gitLogCanFollow(f.Paths) {
		chips = append(chips, gitLogChip{"follow", "", locales.GitLogFollow()})
	}
	return chips
}

func (c gitLogChip) remove(f *session.GitLog) {
	switch c.kind {
	case "text":
		f.Text = ""
	case "regex":
		f.Regex = false
	case "case":
		f.MatchCase = false
	case "head":
		f.Head = false
	case "ref":
		f.Refs = deleteGitLogValue(f.Refs, c.value)
	case "author":
		f.Authors = deleteGitLogValue(f.Authors, c.value)
	case "date":
		f.Date, f.Since, f.Until = "", "", ""
	case "path":
		f.Paths = deleteGitLogValue(f.Paths, c.value)
	case "follow":
		f.Follow = false
	}
}

func deleteGitLogValue(items []string, value string) []string {
	if i := slices.Index(items, value); i >= 0 {
		return slices.Concat(items[:i], items[i+1:])
	}
	return items
}
