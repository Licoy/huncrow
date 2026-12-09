package app

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// markColor is the color of a change of kind.
func markColor(p *theme.Palette, kind markKind) ui.Color {
	switch kind {
	case markAdded:
		return p.Added
	case markDeleted, markConflict:
		return p.Deleted
	}
	return p.Modified
}

// markName names a file's letter for assistive technology, and in its
// tooltip.
func markName(m gitMark) string {
	switch m.letter {
	case "A":
		return locales.GitStatusAdded()
	case "D":
		return locales.GitStatusDeleted()
	case "R":
		return locales.GitStatusRenamed()
	case "U":
		return locales.GitStatusUntracked()
	case "!":
		return locales.GitStatusConflict()
	}
	return locales.GitStatusModified()
}

// relTime is how long ago t was, as the last commit's row tells it.
func relTime(t, now time.Time, layouts ...string) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return locales.TimeJustNow()
	case d < time.Hour:
		return locales.TimeMinutesAgo(int(d / time.Minute))
	case d < 24*time.Hour:
		return locales.TimeHoursAgo(int(d / time.Hour))
	case d < 30*24*time.Hour:
		return locales.TimeDaysAgo(int(d / (24 * time.Hour)))
	}
	return t.Format(firstOr(layouts, locales.GitBlameShortDateLayout()))
}

// gitChangeCount is the count of changes the rail's badge shows.
func (w *Workbench) gitChangeCount() int {
	total := 0
	for _, rs := range w.git.openRepoStates() {
		if rs.repo != nil && rs.loaded {
			total += len(rs.status.Files)
		}
	}
	return total
}

// gitView is the Git view: the branch, the changes and the commit box, or
// why there are none.
func (w *Workbench) gitView(c *ui.Context, p *theme.Palette) {
	g := &w.git
	switch {
	case w.ws == nil:
		emptyState(c, p, icons.Git, locales.GitEmptyTitle(), locales.GitEmptyHint())
		return
	case w.trust.ctx == nil:
		gitNotice(c, p, icons.Warning, locales.WorkspaceTrustRestricted(), locales.WorkspaceTrustGitHint(), func() {
			textButton(c.Key("trust-workspace"), p, locales.WorkspaceTrustTitle(), buttonPrimary).
				Cursor(ui.CursorPointer).OnClick(w.manageWorkspaceTrust)
		})
		return
	case g.failure == gitMissing:
		gitNotice(c, p, icons.Git, locales.GitMissingTitle(), locales.GitMissingHint(), func() {
			w.gitSetupButtons(c, p)
		})
		return
	case g.failure == gitTooOld:
		gitNotice(c, p, icons.Git, locales.GitTooOldTitle(), locales.GitTooOldHint(g.failMsg), func() {
			w.gitSetupButtons(c, p)
		})
		return
	case g.failure == gitNotRepo:
		gitNotice(c, p, icons.Repo, locales.GitNotRepoTitle(), locales.GitNotRepoHint(), func() {
			b := textButton(c.Key("git-init"), p, locales.GitInit(), buttonPrimary)
			if g.busy {
				b.Disabled(true).Cursor(ui.CursorDefault)
			} else {
				b.Cursor(ui.CursorPointer)
			}
			b.OnClick(w.initRepo)
			// Repositories below the folder stay closed while they need
			// consent (e.g. linked worktrees of a repository outside it);
			// choosing one in the picker asks for it.
			if g.hasInitializedRepo() {
				textButton(c.Key("git-switch-repo"), p, locales.GitSwitchRepo(), buttonNormal).
					Cursor(ui.CursorPointer).OnClick(func() { w.openRepoPicker(false) })
			}
		})
		return
	case g.failure == gitBroken:
		if g.hasMultipleRepos() {
			ui.Column(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				w.gitRepoRow(c, p)
				gitNotice(c, p, icons.Warning, locales.GitReadFailed(), g.failMsg, nil)
			})
			return
		}
		gitNotice(c, p, icons.Warning, locales.GitReadFailed(), g.failMsg, nil)
		return
	case g.repo == nil || !g.loaded:
		notice := func() {
			if g.readErr != "" {
				gitNotice(c, p, icons.Warning, locales.GitReadFailed(), g.readErr, nil)
				return
			}
			gitNotice(c, p, icons.Git, locales.GitLoading(), "", nil)
		}
		if g.hasMultipleRepos() {
			ui.Column(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				w.gitReposHintBar(c, p)
				w.gitRepoRow(c, p)
				notice()
			})
			return
		}
		notice()
		return
	}
	ui.Column(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		w.gitReposHintBar(c, p)
		w.gitRepoRow(c, p)
		w.branchCard(c, p)
		w.gitSubmoduleHintBar(c, p)
		w.gitOperationStrip(c, p, true)
		w.gitSummary(c, p)
		w.gitSections(c, p)
		w.commitBox(c, p)
	})
	// The last commit's time tells how long ago it was.
	c.After(time.Minute)
}

// gitNotice fills the Git view with why it has no changes to show, and
// what to do.
func gitNotice(c *ui.Context, p *theme.Palette, icon *ui.SVG, title, hint string, actions func()) {
	ui.Column(c).Grow(1).MinHeight(0).Center().Gap(theme.Space6).Padding(theme.Space24).Children(func() {
		ui.Icon(c, icon).FontSize(theme.EmptyIconSize).TextColor(p.Text3).Margin(0, 0, theme.Space4, 0)
		ui.Text(c, title).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).TextColor(p.Text2).
			TextAlign(ui.Center)
		if hint != "" {
			ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(p.Text3).TextAlign(ui.Center)
		}
		if actions != nil {
			ui.Column(c).Gap(theme.Space8).Margin(theme.Space10, 0, 0, 0).AlignItems(ui.Stretch).Children(actions)
		}
	})
}

// gitSetupButtons are the buttons of the Git view while Git is missing:
// its download page, and its path in the settings.
func (w *Workbench) gitSetupButtons(c *ui.Context, p *theme.Palette) {
	textButton(c.Key("git-download"), p, locales.GitDownload(), buttonPrimary).Cursor(ui.CursorPointer).OnClick(w.openGitDownload)
	textButton(c.Key("git-set-path"), p, locales.GitSetPath(), buttonNormal).Cursor(ui.CursorPointer).OnClick(w.openGitPathSetting)
}

// branchCard is the branch, how far it is from its upstream, and the
// button exchanging with the remote, or the progress of an exchange.
func (w *Workbench) branchCard(c *ui.Context, p *theme.Palette) {
	g := &w.git
	st := g.status
	integrationBlocked := g.integrationBlocked()
	blockedTip := ""
	if integrationBlocked {
		blockedTip = locales.GitOperationInProgress()
	}
	card := ui.Row(c).Shrink(0).Margin(0, theme.Space10, theme.Space6, theme.Space10).
		Padding(theme.GitCardPad, theme.GitCardPad, theme.GitCardPad, theme.Space10).Gap(theme.Space6).
		Border(theme.Hairline, p.Line).Radius(theme.RadiusL).Background(p.Elev).FontSize(theme.FontUI).
		TextColor(p.Text).Role(ui.RoleGroup).Label(locales.TitleSwitchBranch())
	switch {
	case st.Detached:
	case integrationBlocked && g.remote == nil:
		card.Tooltip(blockedTip)
	case st.Upstream == "":
		card.Tooltip(locales.GitNotPublished())
	default:
		card.Tooltip(locales.GitTracking(st.Upstream))
	}
	card.Children(func() {
		ui.Icon(c, icons.Branch).FontSize(theme.IconSize).TextColor(p.Text3).Shrink(0)
		ui.Text(c, branchDisplayLabel(st)).FontWeight(theme.WeightSemibold).SingleLine().MinWidth(0).Shrink(1)
		if st.Ahead > 0 || st.Behind > 0 {
			var parts []string
			if st.Ahead > 0 {
				parts = append(parts, "↑"+strconv.Itoa(st.Ahead))
			}
			if st.Behind > 0 {
				parts = append(parts, "↓"+strconv.Itoa(st.Behind))
			}
			ui.Text(c, strings.Join(parts, " ")).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().
				Shrink(0).Label(locales.GitAheadBehind(st.Ahead, st.Behind))
		}
		ui.Spacer(c)
		if op := g.activeRemoteOp(); op != nil {
			progress := op.progress
			if progress == "" {
				progress = remoteRunning(op.kind)
			}
			ui.Text(c, progress).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1).
				Role(ui.RoleStatus)
			IconButton{Icon: icons.Close, Label: locales.GitCancelRemote()}.Build(c.Key("git-cancel")).
				Cursor(ui.CursorPointer).OnClick(w.cancelRemote)
			return
		}
		if st.Detached {
			return
		}
		kind, icon, label := remoteSync, icons.Sync, locales.GitSync()
		switch {
		case st.Upstream == "":
			kind, icon, label = remotePush, icons.Push, locales.GitPublishBranch()
		case st.Behind > 0:
			kind, icon, label = remotePull, icons.Pull, locales.GitPullCount(st.Behind)
		case st.Ahead > 0:
			kind, icon, label = remotePush, icons.Push, locales.GitPushCount(st.Ahead)
		}
		IconButton{Icon: icon, Label: label, Tooltip: blockedTip, Disabled: g.writeBlocked() || integrationBlocked}.
			Build(c.Key("git-sync")).OnClick(func() {
			switch kind {
			case remotePush:
				w.run("git.push")
			case remotePull:
				w.run("git.update")
			default:
				w.runRemote(kind)
			}
		})
	})
}

// gitSummary is the count of changes, and the button staging them all,
// or unstaging them.
func (w *Workbench) gitSummary(c *ui.Context, p *theme.Palette) {
	g := &w.git
	n := g.totalChangeCount()
	conflicts := g.totalConflictCount()
	ui.Row(c).Shrink(0).Padding(theme.Space4, theme.Space16, theme.Space2, theme.Space16).Gap(theme.Space8).
		FontSize(theme.FontCaption).TextColor(p.Text3).Children(func() {
		text := locales.GitNoChanges()
		if n > 0 {
			text = locales.GitChanges(n)
		}
		ui.Text(c, text).SingleLine().MinWidth(0).Shrink(1)
		ui.Spacer(c)
		if g.isMultiRepoOpen() {
			grouped := !g.changesFlat
			groupLabel := locales.GitChangesGroupByRepo()
			if grouped {
				groupLabel = locales.GitChangesUngroupByRepo()
			}
			IconButton{Icon: icons.Repo, Label: groupLabel, On: grouped, Size: Compact}.
				Build(c.Key("git-change-repo-group")).OnClick(func() {
				g.changesFlat = !g.changesFlat
				g.rebuildChangeRows()
			})
		}
		boxes := w.set.GitStageCheckboxes
		boxesLabel := locales.GitShowStageCheckboxes()
		if boxes {
			boxesLabel = locales.GitHideStageCheckboxes()
		}
		IconButton{Icon: icons.StageBoxes, Label: boxesLabel, On: boxes, Size: Compact}.
			Build(c.Key("git-change-boxes")).OnClick(func() {
			w.set.GitStageCheckboxes = !w.set.GitStageCheckboxes
			w.commitSettings()
		})
		icon, layoutLabel := icons.ListTree, locales.GitChangesTree()
		if g.changesTree {
			icon, layoutLabel = icons.List, locales.GitChangesFlat()
		}
		IconButton{Icon: icon, Label: layoutLabel, On: g.changesTree, Size: Compact}.
			Build(c.Key("git-change-layout")).OnClick(func() {
			g.changesTree = !g.changesTree
			g.rebuildChangeRows()
		})
		if n == 0 {
			label := locales.ActionGoToFile()
			IconButton{Icon: icons.Search, Label: label, Tooltip: w.withKeys(label, "omnibar.files"), Size: Compact}.
				Build(c.Key("git-edit-files")).OnClick(func() { w.run("omnibar.files") })
			return
		}
		if n == conflicts {
			return
		}
		icon, label := icons.Add, locales.GitStageAll()
		if g.allReposStaged() {
			icon, label = icons.Minus, locales.GitUnstageAll()
		}
		IconButton{Icon: icon, Label: label, Size: Compact, Disabled: g.allStageableReposBusy()}.
			Build(c.Key("git-stage-all")).OnClick(w.stageAll)
	})
}

// gitSplitSpec describes the pixel metrics for the Tracked / Untracked split
// container given its available height and desired ratio.
type gitSplitSpec struct {
	trackedH     float32
	minH         float32
	maxH         float32
	resetH       float32
	showSplitter bool
}

// computeGitSplitLayout computes fixed viewport dimensions for the Tracked and
// Untracked sections. When both sections are expanded, each keeps a stable
// user-chosen share of availH with minSection protection and 50/50 reset.
func computeGitSplitLayout(availH, ratio float32, trackedOpen, untrackedOpen bool, minSection float32) gitSplitSpec {
	if !trackedOpen || !untrackedOpen {
		return gitSplitSpec{}
	}
	if availH <= 0 {
		availH = minSection * 2
	}
	if ratio <= 0 || ratio >= 1 {
		ratio = 0.5
	}
	minH := min(minSection, availH/2)
	maxH := max(minH, availH-minH)
	resetH := availH / 2
	trackedH := max(minH, min(availH*ratio, maxH))
	return gitSplitSpec{
		trackedH:     trackedH,
		minH:         minH,
		maxH:         maxH,
		resetH:       resetH,
		showSplitter: true,
	}
}

// gitSections renders the changes and history area as independent
// fixed-viewport sections: an optional collapsible Merge Conflicts pane above
// resizable splits for Tracked, Untracked, and the commit history Graph.
func (w *Workbench) gitSections(c *ui.Context, p *theme.Palette) {
	g := &w.git
	ui.Column(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).
		BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(p.Line).Children(func() {
		if g.sectionFileCount(0) > 0 {
			w.gitConflictSection(c, p)
			ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
		}
		trackedOpen := !g.trackedCollapsed
		untrackedOpen := !g.untrackedCollapsed
		changesOpen := trackedOpen || untrackedOpen
		graphOpen := !g.graphCollapsed

		availH := g.graphArea.Bounds(c).H
		if g.graphRatio <= 0 || g.graphRatio >= 1 {
			g.graphRatio = 0.45
		}
		minChanges := theme.GitSectionMin + theme.GitGroupHeight
		if trackedOpen && untrackedOpen {
			minChanges = theme.GitSectionMin * 2
		}
		gSpec := computeGitGraphSplitLayout(availH, g.graphRatio, changesOpen, graphOpen, minChanges, theme.GitGraphMin)
		if gSpec.showSplitter {
			g.graphPx = gSpec.graphH
			if availH <= 0 && !g.graphSplitInit {
				g.graphSplitInit = true
				c.Services().Invalidate()
			} else if availH > 0 && absFloat32(availH-g.commitEditor.ai.lastGraphAvailH) > 0.5 {
				g.commitEditor.ai.lastGraphAvailH = availH
				c.Services().Invalidate()
			}
		}

		ui.Column(c.Key("git-sections-area")).Bind(&g.graphArea).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Clip().
			Children(func() {
				switch {
				case changesOpen && graphOpen:
					w.gitChangesArea(c, p, trackedOpen, untrackedOpen)
					split := Splitter{
						Value:   &g.graphPx,
						Min:     gSpec.minGraph,
						Max:     gSpec.maxGraph,
						Reset:   gSpec.resetGraph,
						Across:  true,
						Reverse: true,
						Label:   locales.GitGraphResize(),
					}
					split.Build(c.Key("split-git-graph"))
					if availH > 0 {
						g.graphRatio = max(0.15, min(0.85, g.graphPx/availH))
					}
					w.gitGraphPane(c, p, split.Size(), false)
				case changesOpen:
					w.gitChangesArea(c, p, trackedOpen, untrackedOpen)
					ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
					w.gitGraphHeader(c, p)
				case graphOpen:
					w.gitSectionHeader(c.Key("git-head-tracked"), p, locales.GitGroupTracked(), g.sectionFileCount(1), &g.trackedCollapsed, false)
					ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
					w.gitSectionHeader(c.Key("git-head-untracked"), p, locales.GitGroupUntracked(), g.sectionFileCount(2), &g.untrackedCollapsed, false)
					ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
					w.gitGraphPane(c, p, 0, true)
				default:
					w.gitSectionHeader(c.Key("git-head-tracked"), p, locales.GitGroupTracked(), g.sectionFileCount(1), &g.trackedCollapsed, false)
					ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
					w.gitSectionHeader(c.Key("git-head-untracked"), p, locales.GitGroupUntracked(), g.sectionFileCount(2), &g.untrackedCollapsed, false)
					ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
					w.gitGraphHeader(c, p)
					ui.Spacer(c)
				}
			})
	})
}

func (w *Workbench) gitChangesArea(c *ui.Context, p *theme.Palette, trackedOpen, untrackedOpen bool) {
	g := &w.git
	availH := g.splitArea.Bounds(c).H
	if g.trackedRatio <= 0 || g.trackedRatio >= 1 {
		g.trackedRatio = 0.5
	}
	spec := computeGitSplitLayout(availH, g.trackedRatio, trackedOpen, untrackedOpen, theme.GitSectionMin)
	if spec.showSplitter {
		g.trackedPx = spec.trackedH
		if availH <= 0 && !g.splitInit {
			g.splitInit = true
			c.Services().Invalidate()
		} else if availH > 0 && absFloat32(availH-g.commitEditor.ai.lastSplitAvailH) > 0.5 {
			g.commitEditor.ai.lastSplitAvailH = availH
			c.Services().Invalidate()
		}
	}

	ui.Column(c.Key("git-split-area")).Bind(&g.splitArea).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Clip().
		Children(func() {
			switch {
			case trackedOpen && untrackedOpen:
				split := Splitter{
					Value:  &g.trackedPx,
					Min:    spec.minH,
					Max:    spec.maxH,
					Reset:  spec.resetH,
					Across: true,
					Label:  locales.GitResizeSections(),
				}
				w.gitChangePane(c.Key("git-pane-tracked"), p, locales.GitGroupTracked(), &g.trackedList, &g.trackedCollapsed, split.Size(), false)
				split.Build(c.Key("split-git-sections"))
				if availH > 0 {
					g.trackedRatio = max(0.1, min(0.9, g.trackedPx/availH))
				}
				w.gitChangePane(c.Key("git-pane-untracked"), p, locales.GitGroupUntracked(), &g.untrackedList, &g.untrackedCollapsed, 0, true)
			case trackedOpen:
				w.gitChangePane(c.Key("git-pane-tracked"), p, locales.GitGroupTracked(), &g.trackedList, &g.trackedCollapsed, 0, true)
				ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
				w.gitSectionHeader(c.Key("git-head-untracked"), p, locales.GitGroupUntracked(), g.sectionFileCount(2), &g.untrackedCollapsed, false)
			case untrackedOpen:
				w.gitSectionHeader(c.Key("git-head-tracked"), p, locales.GitGroupTracked(), g.sectionFileCount(1), &g.trackedCollapsed, false)
				ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
				w.gitChangePane(c.Key("git-pane-untracked"), p, locales.GitGroupUntracked(), &g.untrackedList, &g.untrackedCollapsed, 0, true)
			}
		})
}

const gitConflictViewportRows = int(theme.GitConflictMax-theme.Space4) / int(theme.GitRowHeight)

func (w *Workbench) gitConflictSection(c *ui.Context, p *theme.Palette) {
	g := &w.git
	rows := g.changesRows[0]
	height := theme.GitGroupHeight
	if !g.conflictCollapsed {
		height += float32(min(len(rows), gitConflictViewportRows))*theme.GitRowHeight + theme.Space4
	}
	w.gitChangePane(c.Key("git-pane-conflicts"), p, locales.GitGroupConflicts(), &g.conflictList, &g.conflictCollapsed, height, false)
}

func (w *Workbench) gitChangePane(c *ui.Context, p *theme.Palette, title string, list *ui.ListState, collapsed *bool, fixedH float32, grow bool) {
	g := &w.git
	section := 1
	switch list {
	case &g.conflictList:
		section = 0
	case &g.untrackedList:
		section = 2
	}
	count := g.sectionFileCount(section)
	pane := ui.Column(c).AlignItems(ui.Stretch).MinHeight(0).Clip()
	if grow {
		pane.Grow(1)
	} else {
		pane.Height(fixedH).Shrink(0)
	}
	headerKey, listKey := "head", "list"
	if section == 0 {
		headerKey, listKey = "git-head-conflicts", "git-list-conflicts"
	}
	pane.Children(func() {
		w.gitSectionHeader(c.Key(headerKey), p, title, count, collapsed, section == 0)
		if *collapsed {
			return
		}
		if count == 0 {
			ui.Column(c).Grow(1).MinHeight(0).Center().Padding(theme.Space8).Children(func() {
				ui.Text(c, locales.GitSectionEmpty()).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine()
			})
			return
		}
		w.gitFileList(c.Key(listKey), p, g.changesRows[section], list, title)
	})
}

func (w *Workbench) gitSectionHeader(c *ui.Context, p *theme.Palette, title string, count int, collapsed *bool, conflict bool) {
	b := ui.ButtonBase(c).Height(theme.GitGroupHeight).Shrink(0).
		Padding(0, theme.Space10, 0, theme.Space8).Gap(theme.Space6).Justify(ui.Start).
		Cursor(ui.CursorPointer).Role(ui.RoleHeading).Label(title).Description(locales.GitChanges(count)).Expanded(!*collapsed)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
	}
	titleColor, countColor, countBg := p.Text2, p.Text2, p.Hover
	if conflict {
		titleColor, countColor, countBg = p.Deleted, p.Deleted, p.ErrSoft
	}
	b.Children(func() {
		chev := icons.ChevronDown
		if *collapsed {
			chev = icons.ChevronRight
		}
		ui.Icon(c, chev).FontSize(theme.TreeChevron).TextColor(p.Text3).Shrink(0)
		ui.Text(c, title).FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).
			TextColor(titleColor).SingleLine().MinWidth(0).Shrink(1)
		ui.Spacer(c)
		ui.Row(c).MinWidth(theme.CountHeight).Height(theme.CountHeight).Padding(0, theme.Space5).
			Center().Radius(theme.RadiusFull).Background(countBg).Shrink(0).Children(func() {
			ui.Text(c, strconv.Itoa(count)).FontSize(theme.FontCount).FontWeight(theme.WeightSemibold).
				TextColor(countColor).SingleLine()
		})
	})
	b.OnClick(func() { *collapsed = !*collapsed })
}

// commitBox is the commit message and the commit button with its options menu.
func (w *Workbench) commitBox(c *ui.Context, p *theme.Palette) {
	g := &w.git
	ui.Column(c).Shrink(0).Padding(theme.Space10).Gap(theme.Space8).AlignItems(ui.Stretch).
		BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(p.Line).Children(func() {
		w.loadCommitEditor()
		w.gitIdentityNotice(c, p)
		box := ui.Column(c).MinHeight(theme.CommitBoxMin).MaxHeight(theme.CommitBoxMax).AlignItems(ui.Stretch).
			Padding(theme.Space8, theme.Space2, theme.Space4, theme.Space10).Radius(theme.RadiusL).Background(p.Elev).Border(theme.Hairline, p.Line)
		box.Children(func() {
			keys := ""
			if s := w.shortcut("git.commit"); !s.IsZero() {
				keys = s.Text
			}
			msg, label, placeholder := &g.msg, locales.GitCommitMessage(), locales.GitCommitPlaceholder(keys)
			op := g.status.Operation.Kind
			if operationContinuesWithMessage(op) {
				msg, label, placeholder = &g.opMsg, locales.GitOpMessage(operationName(op)), locales.GitOpMessagePlaceholder()
				ui.Text(c, label).FontSize(theme.FontCaption).TextColor(p.Text2).SingleLine()
			}
			beforeSync := g.msg
			in := ui.TextAreaBase(c.Key("commit-msg"), msg).Bind(&g.msgInput).Grow(1).MinHeight(theme.ButtonHeight).
				Padding(0, theme.ScrollbarGutter, 0, 0).
				FontSize(theme.FontUI).TextColor(p.Text).Placeholder(placeholder).
				PlaceholderColor(p.Text3).Label(label)
			if msg == &g.msg {
				if in.Changed() || g.msg != beforeSync {
					g.commitEditor.noteUserDraftEdited()
				}
				if in.Composing() {
					g.commitEditor.ai.noteDraftEdited()
				}
				if w.flushPendingCommitAI() {
					in.ReplaceText(0, math.MaxInt, g.msg)
				}
				in.OnTextKey(w.commitHistoryTextKey)
			} else {
				w.flushPendingCommitAI()
				in.OnTextKey(nil)
			}
			if in.Focused() {
				box.BorderColor(p.Accent)
			}
			for _, k := range w.keyIdx.commit {
				g.msgInput.OnShortcut(c, k.mods, k.key, func() { w.pressCommit(k.km) })
			}
			if g.commitEditor.ai.running && len(w.pending) == 0 && !w.hasCommitAIEscBlocker() {
				g.msgInput.OnShortcut(c, 0, ui.KeyEscape, w.cancelCommitAIGeneration)
			}
			w.commitAIBar(c, p)
		})
		if g.focusMsg {
			g.focusMsg = false
			g.msgInput.Focus()
		}
		w.commitAIBanner(c, p)
		w.commitAuthorBadge(c, p)
		ui.Row(c).Gap(theme.Space6).Children(func() {
			w.commitButton(c, p)
			w.commitOptionsButton(c, p)
			w.commitHistoryButton(c, p)
			moreBtn := IconButton{Icon: icons.ChevronDown, Label: locales.ActionMore(), Framed: true, Disabled: g.busy || g.integrationBlocked() || g.conflicts > 0}.
				Build(c.Key("commit-more"))
			w.popupMenu(c, p, moreBtn, popupMenuOptions{
				ID:           "commit-more",
				At:           ui.AnchorTopEnd,
				Self:         ui.AnchorBottomEnd,
				MarginBottom: theme.Space4,
			}, w.commitMenuEntries)
		})
	})
}

// commitButton commits the staged files across involved repositories, or every
// tracked change when none is staged.
func (w *Workbench) commitButton(c *ui.Context, p *theme.Palette) {
	g := &w.git
	plan := g.commitPlan()
	label := locales.GitCommitFiles(plan.fileCount)
	preflight := ""
	disabled := false
	switch {
	case g.integrationBlocked():
		label = locales.GitOpContinueNamed(operationName(g.status.Operation.Kind))
		disabled = g.writeBlocked() || g.conflicts > 0
		if g.conflicts > 0 {
			preflight = locales.GitCommitConflicted()
		}
	default:
		switch {
		case plan.anyBusy() || (len(plan.targets) == 0 && g.busy):
			label = locales.GitCommitting()
		case plan.amend:
			label = locales.GitAmend()
		case plan.commitAll && plan.fileCount > 0:
			label = locales.GitCommitAll(plan.fileCount)
		}
		preflight = preflightCommitTargets(plan.targets)
		if len(plan.targets) == 0 && g.conflicts > 0 {
			preflight = locales.GitCommitConflicted()
		}
		amendMissingLast := len(plan.targets) == 1 && g.commitOptions.Amend && !plan.targets[0].repo.hasLast
		disabled = preflight != "" || !g.commitEditor.loaded || len(plan.targets) == 0 || amendMissingLast
	}
	anchor := ui.Row(c.Key("commit-tooltip")).Grow(1).MinWidth(0)
	if preflight != "" {
		anchor.Tooltip(preflight)
	}
	anchor.Children(func() {
		b := ui.ButtonBase(c.Key("commit")).Height(theme.CommitButtonH).Grow(1).MinWidth(0).Justify(ui.Center).
			Gap(theme.Space6).Radius(theme.RadiusM).Background(p.Accent).Label(label).Disabled(disabled)
		color := p.OnAccent
		if disabled {
			b.Background(p.Hover)
			color = p.Text3
		} else {
			b.Cursor(ui.CursorPointer)
			if b.Hovered() || b.Pressed() {
				b.Background(p.Hover.Over(p.Accent))
			}
		}
		if s := w.shortcut("git.commit"); !s.IsZero() && !disabled {
			b.Tooltip(locales.TooltipWithShortcut(label, s.Text))
		}
		b.Children(func() {
			ui.Icon(c, icons.Check).FontSize(theme.IconSize).TextColor(color)
			ui.Text(c, label).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).TextColor(color).SingleLine().
				MinWidth(0).Shrink(1)
		})
		b.OnClick(func() { w.commit(commitPlain) })
	})
}

// commitMenuEntries builds the actions next to the commit button.
func (w *Workbench) commitMenuEntries() []menuEntry {
	g := &w.git
	plan := g.commitPlan()
	blocked := g.writeBlocked() || g.integrationBlocked() || g.conflicts > 0
	preflight := preflightCommitTargets(plan.targets)
	amendMissingLast := len(plan.targets) == 1 && g.commitOptions.Amend && !plan.targets[0].repo.hasLast
	pushDisabled := !plan.canPush || preflight != "" || g.integrationBlocked() || amendMissingLast
	pushTooltip := ""
	if preflight != "" {
		pushTooltip = preflight
	}
	aiAvail := w.commitAIAvailability()
	aiTooltip := ""
	if !aiAvail.ok {
		aiTooltip = aiAvail.reason
	}
	return []menuEntry{
		{Icon: icons.Push, Label: locales.GitCommitAndPush(), Disabled: pushDisabled, Tooltip: pushTooltip, Do: func() { w.commit(commitAndPush) }},
		{Icon: icons.AIGenerate, Label: locales.GitCommitAIGenerate(), Shortcut: w.shortcut("git.generateCommitMessage").Text, Action: "git.generateCommitMessage", Disabled: !aiAvail.ok, Tooltip: aiTooltip, Do: func() { w.run("git.generateCommitMessage") }},
		w.gitMenuAction("git.commitMessageHistory", locales.GitCommitHistory(), icons.Recent),
		w.gitMenuAction("git.commitMessagePrev", locales.GitCommitMessagePrev(), icons.ChevronUp),
		w.gitMenuAction("git.commitMessageNext", locales.GitCommitMessageNext(), icons.ChevronDown),
		w.gitMenuAction("git.setIdentity", locales.GitIdentityTitle(), icons.Edit),
		{Sep: true},
		{Icon: icons.Discard, Label: locales.GitUndoCommitLabel(), Disabled: blocked || !g.hasLast, Do: w.undoCommit},
	}
}

// gitMenuEntries builds the Git view's More menu.
func (w *Workbench) gitMenuEntries() []menuEntry {
	g := &w.git
	ok := g.repo != nil && g.loaded
	var files []string
	for _, f := range g.status.Files {
		if !f.Conflict {
			files = append(files, f.Path)
		}
	}
	return append(w.gitOperationMenuEntries(),
		menuEntry{Sep: true},
		menuEntry{
			Icon:     icons.Recent,
			Label:    locales.GitRecoveryTitle(),
			Disabled: !w.canShowGitRecovery(),
			Do:       w.openGitRecovery,
		},
		menuEntry{
			Icon:     icons.Discard,
			Label:    locales.GitDiscardAll(),
			Danger:   true,
			Disabled: !ok || g.busy || len(files) == 0,
			Do:       func() { w.askDiscard(files) },
		},
	)
}
