package app

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitmulti"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type branchPickerView int

const (
	// branchViewRepo shows one repository's branches (zero value preserves
	// single-repository behavior and tests).
	branchViewRepo branchPickerView = iota
	// branchViewAll shows all open repositories at the top and shared branches
	// for participating repositories below.
	branchViewAll
	// branchViewRepos shows the list of open repositories in non-sync mode.
	branchViewRepos
)

type branchPicker struct {
	open, loading    bool
	view             branchPickerView
	repo             *repoState
	repoGen          uint64
	originRepo       *repoState
	originRepoGen    uint64
	text, built      string
	input            ui.Handle
	sel, subSel      int
	list             ui.ListState
	repoScroll       ui.ScrollState
	divergedExpanded bool
	divergedScroll   ui.ScrollState
	branches         []gitx.Branch
	tags             []gitx.Tag
	remotes          []gitx.Remote
	hostingDefaults  map[string]string
	recent           []string
	common           gitmulti.CommonBranches
	commonRepos      []gitmulti.RepoBranches
	collapsed        map[string]bool
	sub              branchItem
	err              string
	gen              uint64
	lastBatch        *branchBatchReport
}

type branchItem struct {
	id, group, header, remote string
	branch                    gitx.Branch
	tag                       gitx.Tag
	hl                        []int
	common                    bool
}

func (it branchItem) name() string {
	if it.tag.Name != "" {
		return it.tag.Name
	}
	return it.branch.Name
}

func (it branchItem) ref() string {
	switch {
	case it.tag.Name != "":
		return "refs/tags/" + it.tag.Name
	case it.branch.Remote:
		return "refs/remotes/" + it.branch.Name
	default:
		return "refs/heads/" + it.branch.Name
	}
}

func branchLabel(st gitx.Status) string {
	if st.Detached || st.Branch == "" {
		return st.Head[:min(7, len(st.Head))]
	}
	return st.Branch
}

func branchDisplayLabel(st gitx.Status) string {
	if st.Detached && st.Operation.Kind == gitx.OpRebase {
		return locales.GitRebaseBranch(nonempty(st.Operation.Head, branchLabel(st)))
	}
	return branchLabel(st)
}

func (w *Workbench) branchRepo() *repoState {
	b := &w.branches
	if b.repo != nil && w.git.repoValid(b.repo, b.repoGen) {
		return b.repo
	}
	return w.git.repoState
}

func (w *Workbench) toggleBranches() {
	w.toggleBranchesFor(w.statusRepo())
}

func (w *Workbench) toggleBranchesFor(rs *repoState) {
	b := &w.branches
	if b.open {
		b.open = false
		return
	}
	if rs == nil {
		rs = w.git.repoState
	}
	w.repoPicker.open = false
	b.open, b.text, b.built, b.sel, b.err = true, "", "", -1, ""
	b.repo, b.repoGen = rs, 0
	b.originRepo, b.originRepoGen = rs, 0
	if rs != nil {
		b.repoGen = rs.gen
		b.originRepoGen = rs.gen
	}
	b.common = gitmulti.CommonBranches{}
	b.commonRepos = nil
	if w.isBranchSyncMode() {
		b.view = branchViewAll
	} else {
		b.view = branchViewRepo
	}
	b.sub = branchItem{}
	b.list.ScrollTo(0, ui.Start)
	b.repoScroll.Y = 0
	b.divergedExpanded = false
	b.divergedScroll.Y = 0
	b.collapsed = map[string]bool{"tags": true}
	w.loadBranches()
}

func (w *Workbench) enterBranchRepo(rs *repoState) {
	if rs == nil || rs.closed {
		return
	}
	b := &w.branches
	b.view = branchViewRepo
	b.repo, b.repoGen = rs, rs.gen
	b.text, b.built, b.sel, b.err = "", "", -1, ""
	b.sub = branchItem{}
	b.divergedExpanded = false
	b.divergedScroll.Y = 0
	b.branches, b.tags, b.remotes, b.recent, b.hostingDefaults = nil, nil, nil, nil, nil
	b.list.ScrollTo(0, ui.Start)
	if b.collapsed == nil {
		b.collapsed = map[string]bool{"tags": true}
	}
	w.loadBranches()
}

func (w *Workbench) leaveBranchRepo() {
	b := &w.branches
	b.text, b.built, b.sel, b.err = "", "", -1, ""
	b.sub = branchItem{}
	b.divergedExpanded = false
	b.divergedScroll.Y = 0
	b.list.ScrollTo(0, ui.Start)
	if b.originRepo != nil && w.git.repoValid(b.originRepo, b.originRepoGen) {
		b.repo, b.repoGen = b.originRepo, b.originRepoGen
	} else if rs := w.statusRepo(); rs != nil {
		b.repo, b.repoGen = rs, rs.gen
	}
	if w.isBranchSyncMode() {
		b.view = branchViewAll
		w.loadBranches()
		return
	}
	if w.hasMultiRepoBranchPicker() {
		b.view = branchViewRepos
		b.loading = false
		return
	}
	b.view = branchViewRepo
	w.loadBranches()
}

func (w *Workbench) openBranchReposView() {
	if !w.hasMultiRepoBranchPicker() {
		return
	}
	b := &w.branches
	b.view = branchViewRepos
	b.sub = branchItem{}
	b.repoScroll.Y = 0
	b.divergedExpanded = false
	b.divergedScroll.Y = 0
}

func (w *Workbench) loadBranches() {
	b, g := &w.branches, &w.git
	if b.view == branchViewAll {
		w.loadCommonBranches()
		return
	}
	if b.view == branchViewRepos {
		b.loading = false
		return
	}
	rs := w.branchRepo()
	b.gen++
	b.loading = (rs == g.repoState && g.opening) || (rs != nil && rs.repo != nil)
	if rs == nil || rs.repo == nil {
		return
	}
	seq, gen, repo, ctx := b.gen, rs.gen, rs.repo, rs.ctx
	go func() {
		branches, tags, remotes, recent, err := readBranchPicker(ctx, repo)
		defaults, defaultErrs := readHostingDefaults(ctx, repo, remotes, branches)
		w.updateRepo(rs, gen, func() {
			if seq != b.gen || !b.open || b.view != branchViewRepo || w.branchRepo() != rs {
				return
			}
			b.loading = false
			if err != nil {
				b.err = gitMessage(err)
				return
			}
			b.err = ""
			for _, readErr := range defaultErrs {
				w.logf(outputGit, true, locales.OutputGitCommandFailed("rev-parse", gitMessage(readErr)))
			}
			b.applyBranchPickerRows(branches, tags, remotes, recent, defaults)
		})
	}()
}

func (w *Workbench) loadCommonBranches() {
	b := &w.branches
	syncRepos := w.git.syncBranchRepos()
	b.gen++
	seq := b.gen
	targets := make([]gitmulti.Target, 0, len(syncRepos))
	meta := make([]branchBatchTarget, 0, len(syncRepos))
	// Snapshot repo handles and generations on the main thread; the background
	// goroutine must not read repoState fields.
	for _, rs := range syncRepos {
		if rs == nil || rs.repo == nil {
			continue
		}
		name := rs.displayName()
		targets = append(targets, gitmulti.Target{Repo: rs.repo, Name: name})
		meta = append(meta, branchBatchTarget{rs: rs, gen: rs.gen, name: name})
	}
	b.loading = len(targets) > 0
	b.err = ""
	if len(targets) == 0 {
		b.common = gitmulti.CommonBranches{}
		b.commonRepos = nil
		return
	}
	ctx := w.trust.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		repos := gitmulti.ReadBranches(ctx, targets, branchSyncReadConcurrency)
		common := gitmulti.Common(repos)
		w.update(func() {
			if seq != b.gen || !b.open || b.view != branchViewAll {
				return
			}
			for _, m := range meta {
				if !w.git.repoValid(m.rs, m.gen) {
					return
				}
			}
			b.loading = false
			var firstErr error
			okCount := 0
			for _, r := range repos {
				if r.Err == nil {
					okCount++
					continue
				}
				if errors.Is(r.Err, context.Canceled) {
					continue
				}
				if firstErr == nil {
					firstErr = r.Err
				}
				w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(r.Target.Name, "branch", gitMessage(r.Err)))
			}
			if okCount == 0 && firstErr != nil {
				b.err = gitMessage(firstErr)
				b.common = gitmulti.CommonBranches{}
				b.commonRepos = nil
				return
			}
			b.err = ""
			b.applyCommonBranches(repos, common)
		})
	}()
}

func (b *branchPicker) applyCommonBranches(repos []gitmulti.RepoBranches, common gitmulti.CommonBranches) {
	old := b.commonBranchItems()
	first, _ := b.list.Visible()
	selected := ""
	if b.sel >= 0 && b.sel < len(old) {
		selected = old[b.sel].id
	}
	b.commonRepos, b.common = repos, common
	next := b.commonBranchItems()
	b.sel = slices.IndexFunc(next, func(it branchItem) bool { return it.id == selected })
	if first >= 0 && first < len(old) {
		if row := slices.IndexFunc(next, func(it branchItem) bool { return it.id == old[first].id }); row >= 0 && row != first {
			b.list.ScrollTo(row, ui.Start)
		}
	}
}

func (b *branchPicker) applyBranchPickerRows(branches []gitx.Branch, tags []gitx.Tag, remotes []gitx.Remote, recent []string, defaults map[string]string) {
	old := b.branchItems()
	first, _ := b.list.Visible()
	selected := ""
	if b.sel >= 0 && b.sel < len(old) {
		selected = old[b.sel].id
	}
	b.branches, b.tags, b.remotes, b.recent, b.hostingDefaults = branches, tags, remotes, recent, defaults
	next := b.branchItems()
	b.sel = slices.IndexFunc(next, func(it branchItem) bool { return it.id == selected })
	if first >= 0 && first < len(old) {
		if row := slices.IndexFunc(next, func(it branchItem) bool { return it.id == old[first].id }); row >= 0 && row != first {
			b.list.ScrollTo(row, ui.Start)
		}
	}
}

func readBranchPicker(ctx context.Context, repo *gitx.Repo) ([]gitx.Branch, []gitx.Tag, []gitx.Remote, []string, error) {
	branches, err := repo.Branches(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	tags, err := repo.Tags(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	remotes, err := repo.Remotes(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	recent, err := repo.RecentBranches(ctx, 5)
	return branches, tags, remotes, recent, err
}

// splitRemoteBranch uses the longest configured remote name for refs with slashes.
func splitRemoteBranch(ref string, remotes []gitx.Remote) (remote, branch string) {
	ref = strings.TrimPrefix(ref, "refs/remotes/")
	for _, r := range remotes {
		if len(r.Name) > len(remote) && strings.HasPrefix(ref, r.Name+"/") {
			remote = r.Name
		}
	}
	if remote != "" {
		return remote, strings.TrimPrefix(ref, remote+"/")
	}
	remote, branch, _ = strings.Cut(ref, "/")
	return remote, branch
}

func (b *branchPicker) branchItems() []branchItem {
	var items []branchItem
	query := strings.TrimSpace(b.text)
	add := func(id, label string, children []branchItem) {
		var matches []branchItem
		for _, it := range children {
			hl, _, ok := fuzzy(query, it.name())
			if ok {
				it.group, it.id, it.hl = id, id+":"+it.name(), hl
				matches = append(matches, it)
			}
		}
		if len(matches) > 0 {
			items = append(items, branchItem{id: id, group: id, header: label})
			if !b.collapsed[id] || query != "" {
				items = append(items, matches...)
			}
		}
	}
	local := make(map[string]branchItem)
	var locals, recent, tags []branchItem
	remote := make(map[string][]branchItem)
	for _, br := range b.branches {
		it := branchItem{branch: br}
		if br.Remote {
			it.remote, _ = splitRemoteBranch(br.Name, b.remotes)
			remote[it.remote] = append(remote[it.remote], it)
		} else {
			local[br.Name] = it
			locals = append(locals, it)
		}
	}
	for _, name := range b.recent {
		if it, ok := local[name]; ok && !it.branch.Current && len(recent) < 5 {
			recent = append(recent, it)
		}
	}
	add("recent", locales.GitBranchRecent(), recent)
	add("local", locales.BranchLocal(), locals)
	var remoteNames []string
	for name, group := range remote {
		if slices.ContainsFunc(group, func(it branchItem) bool {
			_, _, ok := fuzzy(query, it.name())
			return ok
		}) {
			remoteNames = append(remoteNames, name)
		}
	}
	sort.Strings(remoteNames)
	if len(remoteNames) != 0 {
		items = append(items, branchItem{id: "remotes", group: "remotes", header: locales.BranchRemote()})
	}
	if !b.collapsed["remotes"] || query != "" {
		for _, name := range remoteNames {
			add("remote:"+name, locales.GitBranchGroup(name), remote[name])
		}
	}
	for _, tag := range b.tags {
		tags = append(tags, branchItem{tag: tag})
	}
	add("tags", locales.GitBranchTags(), tags)
	return items
}

func (b *branchPicker) activeBranchItems() []branchItem {
	if b.view == branchViewAll {
		return b.commonBranchItems()
	}
	return b.branchItems()
}

func (b *branchPicker) commonBranchItems() []branchItem {
	query := strings.TrimSpace(b.text)
	localSet := make(map[string]bool, len(b.common.Local))
	for _, name := range b.common.Local {
		localSet[name] = true
	}
	var locals, remotes []branchItem
	for _, name := range b.common.Checkoutable {
		br := gitx.Branch{
			Name:    name,
			Remote:  !localSet[name],
			Current: !b.common.Diverged && b.common.Current != "" && name == b.common.Current,
		}
		it := branchItem{branch: br, common: true}
		if br.Remote {
			remotes = append(remotes, it)
		} else {
			locals = append(locals, it)
		}
	}
	var items []branchItem
	add := func(id, label string, children []branchItem) {
		var matches []branchItem
		for _, it := range children {
			hl, _, ok := fuzzy(query, it.name())
			if ok {
				it.group, it.id, it.hl = id, id+":"+it.name(), hl
				matches = append(matches, it)
			}
		}
		if len(matches) > 0 {
			items = append(items, branchItem{id: id, group: id, header: label, common: true})
			if !b.collapsed[id] || query != "" {
				items = append(items, matches...)
			}
		}
	}
	add("common-local", locales.BranchLocal(), locals)
	add("common-remote", locales.BranchRemote(), remotes)
	return items
}

func (b *branchPicker) move(items []branchItem, step int) {
	n, at := len(items), b.sel
	if at < 0 && step < 0 {
		at = 0
	}
	for i := 1; i <= n; i++ {
		next := ((at+step*i)%n + n) % n
		if items[next].header == "" {
			b.sel = next
			b.list.ScrollIntoView(next)
			return
		}
	}
}

func (w *Workbench) branchPanel(c *ui.Context, p *theme.Palette, entry ui.Element) {
	b := &w.branches
	if !b.open {
		return
	}
	var items []branchItem
	if b.view != branchViewRepos {
		items = b.activeBranchItems()
		if b.built != b.text {
			b.built, b.sel = b.text, -1
		}
		if b.sel >= len(items) || b.sel < 0 || items[b.sel].header != "" {
			b.sel = slices.IndexFunc(items, func(it branchItem) bool { return it.header == "" })
		}
	}
	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("branch-popup")).AttachTo(entry, ui.AnchorBottomStart, ui.AnchorTopStart).
			Width(theme.BranchPickerWidth).AlignItems(ui.Stretch).Background(p.Elev).Border(theme.Hairline, p.Line).
			Radius(theme.RadiusXL).Clip().Role(ui.RoleDialog).Label(locales.TitleSwitchBranch())
		theme.ShadowPopover.On(panel, p)
		panel.Children(func() {
			switch {
			case b.sub.id != "":
				w.branchSubmenu(c, p, panel)
			case b.view == branchViewRepos:
				w.branchReposOnlyView(c, p)
			case b.view == branchViewAll:
				w.branchInput(c, p, items)
				ui.Box(c).Height(theme.Hairline).Background(p.Line)
				w.branchReposSection(c, p, w.git.orderedOpenRepos(), false)
				ui.Box(c).Height(theme.Hairline).Background(p.Line)
				w.branchAllHeader(c, p, len(w.git.syncBranchRepos()))
				w.branchAllActions(c, p)
				ui.Box(c).Height(theme.Hairline).Background(p.Line)
				w.branchList(c, p, items)
			default:
				if w.hasMultiRepoBranchPicker() {
					w.branchRepoHeader(c, p)
					ui.Box(c).Height(theme.Hairline).Background(p.Line)
				}
				w.branchInput(c, p, items)
				w.branchActions(c, p)
				ui.Box(c).Height(theme.Hairline).Background(p.Line)
				w.branchList(c, p, items)
			}
		})
		if panel.PressedOutside() {
			b.open = false
		} else if panel.OverlayShortcut(0, ui.KeyEscape) {
			if b.sub.id == "" {
				b.open = false
			} else {
				b.sub = branchItem{}
				b.input.Focus(c)
			}
		}
	})
}

func (w *Workbench) branchRepoHeader(c *ui.Context, p *theme.Palette) {
	rs := w.branchRepo()
	if rs == nil {
		return
	}
	name := rs.displayName()
	br := ""
	if rs.loaded || rs.status.Branch != "" || rs.status.Head != "" {
		br = branchDisplayLabel(rs.status)
	}
	if w.isBranchSyncMode() {
		ui.Row(c.Key("branch-repo-header")).Height(theme.OmniRowHeight+theme.Space4).Padding(0, theme.Space8).
			Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			IconButton{
				Icon:  icons.ArrowLeft,
				Label: locales.GitBranchBackToAllRepos(),
				Size:  Compact,
			}.Build(c.Key("branch-back-all")).OnClick(func() {
				w.leaveBranchRepo()
				w.branches.input.Focus(c)
			})
			ui.Icon(c, repoIcon(rs.target)).FontSize(theme.IconSize).TextColor(p.Text3).Shrink(0)
			ui.Text(c, name).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).TextColor(p.Text).
				SingleLine().MinWidth(0).Shrink(1)
			ui.Spacer(c)
			if br != "" {
				ui.Text(c, br).FontSize(theme.FontCaption).TextColor(p.Text3).
					SingleLine().MaxWidth(theme.GitRefMaxWidth).Shrink(0)
			}
		})
		return
	}
	// Non-sync multi-repo mode: clickable repository header switches to the Repositories list.
	ui.Row(c.Key("branch-repo-switch-bar")).Padding(theme.Space4).AlignItems(ui.Stretch).Children(func() {
		btn := ui.ButtonBase(c.Key("branch-repo-switch")).FillWidth().Height(theme.MenuRowHeight).
			Padding(0, theme.Space8).Gap(theme.Space6).Justify(ui.Start).AlignItems(ui.Center).
			Radius(theme.RadiusS).Cursor(ui.CursorPointer).
			Label(locales.GitBranchSwitchRepoView()).Tooltip(locales.GitBranchSwitchRepoView())
		if btn.Hovered() || btn.Pressed() {
			btn.Background(p.Hover)
		}
		btn.Children(func() {
			ui.Icon(c, repoIcon(rs.target)).FontSize(theme.IconSize).TextColor(p.Text3).Shrink(0)
			ui.Text(c, name).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).TextColor(p.Text).
				SingleLine().MinWidth(0).Shrink(1)
			ui.Spacer(c)
			if br != "" {
				ui.Text(c, br).FontSize(theme.FontCaption).TextColor(p.Text3).
					SingleLine().MaxWidth(theme.GitRefMaxWidth).Shrink(0)
			}
			ui.Icon(c, icons.ChevronRight).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
		})
		btn.OnClick(w.openBranchReposView)
	})
}

func (w *Workbench) branchReposOnlyView(c *ui.Context, p *theme.Palette) {
	rs := w.branchRepo()
	backLabel := locales.GitBranchReposHeader()
	if rs != nil {
		backLabel = locales.GitBranchBackToRepo(rs.displayName())
	}
	ui.Row(c.Key("branch-repos-only-header")).Height(theme.OmniRowHeight+theme.Space4).Padding(0, theme.Space8).
		Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
		if rs != nil {
			IconButton{
				Icon:  icons.ArrowLeft,
				Label: backLabel,
				Size:  Compact,
			}.Build(c.Key("branch-back-repo")).OnClick(func() {
				w.branches.view = branchViewRepo
			})
		}
		ui.Text(c, locales.GitBranchReposHeader()).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).
			TextColor(p.Text).SingleLine()
	})
	ui.Box(c).Height(theme.Hairline).Background(p.Line)
	w.branchReposSection(c, p, w.git.orderedOpenRepos(), true)
}

func (w *Workbench) branchReposSection(c *ui.Context, p *theme.Palette, repos []*repoState, highlightCurrent bool) {
	b := &w.branches
	if !highlightCurrent {
		ui.Row(c.Key("branch-repos-title")).Padding(theme.Space6, theme.Space10, theme.Space2, theme.Space10).
			AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.GitBranchReposHeader()).FontSize(theme.FontCaption).
				FontWeight(theme.WeightSemibold).TextColor(p.Text2).SingleLine()
		})
	}
	maxH := theme.DialogListMax
	if highlightCurrent {
		maxH = theme.BranchListMax
	}
	cur := w.branchRepo()
	ui.Scroll(c.Key("branch-repos-scroll")).TrackScroll(&b.repoScroll).MaxHeight(maxH).
		Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
		AlignItems(ui.Stretch).Children(func() {
		for i, rs := range repos {
			if rs == nil || rs.closed {
				continue
			}
			repo := rs
			name := repo.displayName()
			br := ""
			if repo.loaded || repo.status.Branch != "" || repo.status.Head != "" {
				br = branchDisplayLabel(repo.status)
			}
			selected := highlightCurrent && repo == cur
			rowKey := nonempty(repo.key(), strconv.Itoa(i))
			row := ui.ButtonBase(c.Key("branch-repo-"+rowKey)).FillWidth().Height(theme.OmniRowHeight).
				Padding(0, theme.Space8).Gap(theme.Space6).Justify(ui.Start).AlignItems(ui.Center).
				Radius(theme.RadiusM).FontSize(theme.FontUI).TextColor(p.Text).
				Cursor(ui.CursorPointer).Selected(selected).Label(name)
			if selected {
				row.Background(p.Select)
			} else if row.Hovered() || row.Pressed() {
				row.Background(p.Hover)
			}
			textColor, iconColor, branchColor := p.Text, p.Text3, p.Text3
			if selected {
				textColor, iconColor, branchColor = p.AccentText, p.AccentText, p.AccentText
			}
			row.Children(func() {
				ui.Icon(c, repoIcon(repo.target)).FontSize(theme.IconSize).TextColor(iconColor).Shrink(0)
				ui.Text(c, name).TextColor(textColor).SingleLine().MinWidth(0).Shrink(1)
				ui.Spacer(c)
				if br != "" {
					ui.Text(c, br).FontSize(theme.FontCaption).TextColor(branchColor).
						SingleLine().MaxWidth(theme.GitRefMaxWidth).Shrink(0)
				}
				ui.Icon(c, icons.ChevronRight).FontSize(theme.IconSmall).TextColor(iconColor).Shrink(0)
			})
			row.OnClick(func() {
				w.enterBranchRepo(repo)
				w.branches.input.Focus(c)
			})
		}
	})
}

func (w *Workbench) branchAllHeader(c *ui.Context, p *theme.Palette, count int) {
	b, div := &w.branches, w.git.branchSync
	ui.Row(c.Key("branch-all-header")).Padding(theme.Space6, theme.Space10, theme.Space2, theme.Space10).
		Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, locales.GitBranchAllRepos(count)).FontSize(theme.FontCaption).
			FontWeight(theme.WeightSemibold).TextColor(p.Text2).SingleLine().Shrink(0)
		if div.diverged {
			ui.Spacer(c)
			btn := ui.ButtonBase(c.Key("branch-all-diverged")).MinHeight(theme.PillHeight).
				Padding(theme.Space2, theme.Space6).Gap(theme.Space4).Radius(theme.RadiusS).
				Justify(ui.Start).AlignItems(ui.Center).MinWidth(0).Shrink(1).
				Background(p.WarnSoft).Cursor(ui.CursorPointer).
				Label(locales.GitBranchDivergedLabel()).Expanded(b.divergedExpanded)
			if btn.Hovered() || btn.Pressed() {
				btn.Background(p.Hover.Over(p.WarnSoft))
			}
			attachTooltip(c, p, btn, locales.GitBranchDivergedTooltip(div.tooltip), TooltipAuto)
			btn.Children(func() {
				ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
				ui.Text(c, locales.GitBranchDivergedShort()).FontSize(theme.FontCaption).
					FontWeight(theme.WeightMedium).TextColor(p.Warning).SingleLine().MinWidth(0).Shrink(1)
				chev := icons.ChevronRight
				if b.divergedExpanded {
					chev = icons.ChevronDown
				}
				ui.Icon(c, chev).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
			})
			btn.OnClick(func() {
				b.divergedExpanded = !b.divergedExpanded
				if b.divergedExpanded {
					b.divergedScroll.Y = 0
				}
			})
		}
	})
	if div.diverged && b.divergedExpanded {
		w.branchDivergedList(c, p)
	}
}

func (w *Workbench) branchDivergedList(c *ui.Context, p *theme.Palette) {
	b := &w.branches
	rows, groupCount := branchDivergedRows(w.git.syncBranchRepos())
	if len(rows) == 0 {
		return
	}
	ui.Column(c.Key("branch-all-diverged-panel")).Padding(theme.Space4, theme.Space8, theme.Space4, theme.Space8).
		AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Radius(theme.RadiusM).Background(p.Chrome).Border(theme.Hairline, p.Line).
			AlignItems(ui.Stretch).Children(func() {
			ui.Row(c.Key("branch-all-diverged-summary")).Padding(theme.Space6, theme.Space8, theme.Space4, theme.Space8).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.GitBranchDivergedSummary(len(rows), groupCount)).
					FontSize(theme.FontCaption).TextColor(p.Text2).SingleLine().MinWidth(0).Shrink(1)
			})
			ui.Box(c).Height(theme.Hairline).Background(p.Line)
			ui.Scroll(c.Key("branch-all-diverged-scroll")).TrackScroll(&b.divergedScroll).MaxHeight(theme.DialogListMax).
				Padding(theme.Space2, theme.ScrollbarGutter, theme.Space2, theme.Space2).
				AlignItems(ui.Stretch).Children(func() {
				for i, item := range rows {
					repo := item.repo
					rowKey := nonempty(repo.key(), strconv.Itoa(i))
					itemLabel := locales.GitBranchDivergedItem(item.name, item.branch)
					row := ui.ButtonBase(c.Key("branch-diverged-repo-"+rowKey)).FillWidth().Height(theme.MenuRowHeight).
						Padding(0, theme.Space6).Gap(theme.Space6).Justify(ui.Start).AlignItems(ui.Center).
						Radius(theme.RadiusS).FontSize(theme.FontSmall).TextColor(p.Text).
						Cursor(ui.CursorPointer).Label(itemLabel)
					if row.Hovered() || row.Pressed() {
						row.Background(p.Hover)
					}
					attachTooltip(c, p, row, itemLabel, TooltipAuto)
					row.Children(func() {
						ui.Icon(c, repoIcon(repo.target)).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
						ui.Text(c, item.name).TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1)
						ui.Spacer(c)
						if item.branch != "" {
							ui.Text(c, item.branch).FontSize(theme.FontCaption).FontWeight(theme.WeightMedium).
								TextColor(p.Warning).SingleLine().MaxWidth(theme.GitRefMaxWidth).Shrink(0)
						}
						ui.Icon(c, icons.ChevronRight).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
					})
					row.OnClick(func() {
						w.enterBranchRepo(repo)
						w.branches.input.Focus(c)
					})
				}
			})
		})
	})
}

func (w *Workbench) branchInput(c *ui.Context, p *theme.Palette, items []branchItem) {
	b := &w.branches
	ui.Row(c).Height(theme.OmniInputHeight).Padding(0, theme.Space12).Gap(theme.Space8).Children(func() {
		ui.Icon(c, icons.Search).FontSize(theme.IconSize).TextColor(p.Text3)
		ph := locales.BranchPlaceholder()
		in := ui.TextInputBase(c.Key("branch-input"), &b.text).Bind(&b.input).Grow(1).MinWidth(0).
			FontSize(theme.FontBody).TextColor(p.Text).Placeholder(ph).PlaceholderColor(p.Text3).Label(ph).AutoFocus()
		in.OnShortcut(0, ui.KeyDown, func() { b.move(items, 1) }).
			OnShortcut(0, ui.KeyUp, func() { b.move(items, -1) }).
			OnSubmit(func() {
				if b.sel >= 0 && b.sel < len(items) {
					w.chooseBranch(items[b.sel])
				}
			})
		in.OnTextKey(func(key ui.TextKey) bool {
			if key.Key == ui.KeyRight && key.Mods == 0 && b.sel >= 0 && b.sel < len(items) {
				b.sub, b.subSel = items[b.sel], -1
				return true
			}
			return false
		})
	})
}

func (w *Workbench) branchList(c *ui.Context, p *theme.Palette, items []branchItem) {
	b := &w.branches
	rs := w.branchRepo()
	if len(items) == 0 {
		msg := locales.BranchNone()
		switch {
		case b.view == branchViewAll && b.loading:
			msg = locales.BranchLoading()
		case b.view == branchViewAll && b.err != "":
			msg = b.err
		case b.view == branchViewAll && strings.TrimSpace(b.text) == "":
			msg = locales.GitBranchNoCommon()
		case b.view != branchViewAll && b.loading && ((rs != nil && rs.repo != nil) || (rs == w.git.repoState && w.git.opening)):
			msg = locales.BranchLoading()
		case b.err != "":
			msg = b.err
		case b.view != branchViewAll && rs != nil && rs.readErr != "":
			msg = rs.readErr
		case b.view != branchViewAll && rs == w.git.repoState && w.git.failMsg != "":
			msg = w.git.failMsg
		case b.view != branchViewAll && (rs == nil || rs.repo == nil):
			msg = locales.GitNotRepoTitle()
		}
		ui.Text(c, msg).FontSize(theme.FontUI).TextColor(p.Text3).Padding(theme.Space10, theme.Space14)
		return
	}
	ui.List(c.Key("branch-list"), &b.list, len(items)).ItemKey(func(i int) any { return items[i].id }).
		MaxHeight(theme.BranchListMax).Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
		Label(locales.TitleSwitchBranch()).Rows(func(row ui.ListRow) {
		it := items[row.Index]
		if it.header != "" {
			w.branchHeader(row.Context, p, it)
		} else {
			w.branchRow(row, p, it)
		}
	})
}

func (w *Workbench) branchHeader(c *ui.Context, p *theme.Palette, it branchItem) {
	b := &w.branches
	icon := icons.ChevronDown
	if b.collapsed[it.group] && strings.TrimSpace(b.text) == "" {
		icon = icons.ChevronRight
	}
	e := branchMenuButton(c.Key(it.id), p, menuEntry{Label: it.header, Icon: icon})
	e.Expanded(icon == icons.ChevronDown)
	if strings.HasPrefix(it.group, "remote:") {
		e.Padding(0, theme.Space8, 0, theme.Space8+theme.TreeIndent)
	}
	e.OnClick(func() {
		b.collapsed[it.group] = !b.collapsed[it.group]
		b.sel = -1
		b.input.Focus(c)
	})
}

func (w *Workbench) branchRow(row ui.ListRow, p *theme.Palette, it branchItem) {
	c, b := row.Context, &w.branches
	name, icon, subject, when := it.name(), icons.Branch, it.branch.Subject, it.branch.When
	switch {
	case it.tag.Name != "":
		icon, subject, when = icons.Pin, it.tag.Subject, it.tag.When
	case it.branch.Current:
		icon = icons.Check
	case it.branch.Remote:
		icon = icons.Remote
	}
	selected := row.Index == b.sel
	indent := theme.Space8 + theme.TreeIndent
	if it.remote != "" {
		indent += theme.TreeIndent
	}
	e := ui.Row(c.Key("branch-row")).Height(theme.OmniRowHeight).Padding(0, theme.Space4, 0, indent).Gap(theme.Space2).
		Radius(theme.RadiusM).AlignItems(ui.Center).Selected(selected)
	if row.Hovered() {
		e.Background(p.Hover)
	}
	if selected {
		e.Background(p.Select)
	}
	tip := name
	if !when.IsZero() {
		tip += "\n" + locales.GitBranchTip(subject, relTime(when, time.Now()))
	}
	e.Tooltip(tip)
	var blocked bool
	var blockedReason string
	if it.common {
		blocked, blockedReason = branchSyncBlockedReason(w.git.syncBranchRepos())
	} else {
		rs := w.branchRepo()
		integrationBlocked := rs != nil && rs.integrationBlocked()
		writeBlocked := rs != nil && rs.writeBlocked()
		blocked = integrationBlocked || writeBlocked
		if integrationBlocked {
			blockedReason = locales.GitOperationInProgress()
		}
	}
	if blocked && !it.branch.Current && blockedReason != "" {
		e.Tooltip(name + "\n" + blockedReason)
	}
	e.Children(func() {
		disabled := !it.branch.Current && (blocked || it.tag.Name != "" && it.tag.Commit == "")
		r := ui.ButtonBase(c.Key("checkout")).Row().Grow(1).MinWidth(0).Justify(ui.Start).Gap(theme.Space8).
			FontSize(theme.FontUI).TextColor(p.Text).Label(name)
		setButtonDisabled(r, disabled).OnClick(func() { w.chooseBranch(it) })
		r.Children(func() {
			color := p.Text
			if disabled && it.common {
				color = p.Text3
			} else if selected && !it.branch.Current {
				color = p.AccentText
			}
			iconColor := color
			if it.branch.Current {
				iconColor = p.AccentText
			}
			ui.Icon(c, icon).FontSize(theme.IconSize).TextColor(iconColor).Shrink(0)
			ui.RichText(c, highlight(name, it.hl, p)...).TextColor(color).SingleLine().MinWidth(0).Shrink(1)
			ui.Spacer(c)
			if br := it.branch; !br.Remote && br.Upstream != "" {
				ui.Text(c, locales.GitBranchCounts(br.Ahead, br.Behind)).FontSize(theme.FontSmall).TextColor(color).SingleLine()
			}
			if it.branch.Gone {
				ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Deleted).Tooltip(locales.GitBranchGone())
			}
		})
		IconButton{Icon: icons.ChevronRight, Label: locales.GitBranchActions(name), Size: Compact}.
			Build(c.Key("actions")).OnClick(func() { b.sub, b.subSel = it, -1 })
	})
}
