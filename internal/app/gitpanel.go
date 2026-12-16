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

// The changes list and history share the space left by the optional conflict
// pane and commit editor. Only the history boundary needs a splitter.
func (w *Workbench) gitSections(c *ui.Context, p *theme.Palette) {
	g := &w.git
	conflicts := g.sectionFileCount(0) > 0
	minH := theme.GitSectionMin + theme.GitGroupHeight + theme.Hairline
	if conflicts {
		minH += theme.GitGroupHeight + theme.Hairline
		if !g.conflictCollapsed {
			minH += theme.GitRowHeight
		}
	}
	ui.Column(c).Grow(1).MinHeight(minH).AlignItems(ui.Stretch).
		BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(p.Line).Children(func() {
		if conflicts {
			w.gitConflictSection(c, p)
			ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
		}
		ui.Column(c.Key("git-sections-area")).Bind(&g.graphArea).Grow(1).MinHeight(theme.GitSectionMin + theme.GitGroupHeight).
			AlignItems(ui.Stretch).Clip().Children(func() { w.gitChangesAndHistory(c, p) })
	})
}

func (w *Workbench) gitChangesAndHistory(c *ui.Context, p *theme.Palette) {
	g := &w.git
	sections := g.changeSections()
	clean := len(sections) == 0
	changesOpen := clean && !g.graphCollapsed
	if !clean {
		for _, section := range sections {
			changesOpen = changesOpen || !*g.sectionCollapsed(section)
		}
	}
	avail := g.graphArea.Bounds(c).H
	if g.graphRatio <= 0 || g.graphRatio > 1 {
		g.graphRatio = 0.45
	}
	if clean && g.graphCollapsed {
		// The hint fills the gap and keeps the header on the bottom edge,
		// with the same top border the header has when changes are listed.
		w.gitCleanTreeHint(c, p)
		ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
		w.gitGraphHeader(c, p)
		return
	}
	// A clean tree's hint may be covered completely. A file list keeps a minimum
	// so dragging the graph up cannot hide the changes.
	minChanges := theme.GitSectionMin
	if clean {
		minChanges = 0
	}
	spec := computeGitGraphSplitLayout(avail, g.graphRatio, changesOpen, !g.graphCollapsed, minChanges, theme.GitGraphMin)
	list := ui.Column(c.Key("git-changes")).AlignItems(ui.Stretch).MinHeight(0)
	if changesOpen {
		list.Grow(1).Shrink(1)
		if clean {
			list.Clip()
		}
	} else {
		list.Height(float32(len(sections))*theme.GitGroupHeight + theme.Space4).Shrink(0)
	}
	list.Children(func() {
		if clean {
			w.gitCleanTreeHint(c, p)
			return
		}
		count := g.sectionFileCount(1) + g.sectionFileCount(2)
		w.gitFileList(c.Key("git-list-changes"), p, g.changesRows, &g.changesList, locales.GitChanges(count))
	})
	if !spec.showSplitter {
		if !g.graphCollapsed {
			ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
			w.gitGraphPane(c, p, 0, true)
		} else if changesOpen {
			ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
			w.gitGraphHeader(c, p)
		} else {
			// Change groups are only their headers. Keep the graph header on
			// the bottom edge; collapsing or refreshing the list above must
			// not pull it up.
			w.gitCollapsedGraphHeader(c, p, true)
		}
		return
	}
	g.graphPx = spec.graphH
	if avail <= 0 && !g.graphSplitInit || absFloat32(avail-g.commitEditor.ai.lastGraphAvailH) > 0.5 {
		g.graphSplitInit = true
		g.commitEditor.ai.lastGraphAvailH = avail
		c.Services().Invalidate()
	}
	split := Splitter{
		Value: &g.graphPx, Min: spec.minGraph, Max: spec.maxGraph, Reset: spec.resetGraph,
		Across: true, Reverse: true, Label: locales.GitGraphResize(),
	}
	split.Build(c.Key("split-git-graph"))
	if avail > 0 && g.graphPx != spec.graphH {
		// File lists stay partly visible. The empty hint may be covered, so
		// its ratio can reach 1.
		hi := float32(0.85)
		if clean {
			hi = 1
		}
		g.graphRatio = max(0.15, min(hi, g.graphPx/avail))
	}
	w.gitGraphPane(c, p, split.Size(), false)
}

// gitCleanTreeHint fills the changes area while there is nothing to commit
// and the graph is collapsed. The inbox is the empty tray, kept small so
// the summary line above stays the louder status.
func (w *Workbench) gitCleanTreeHint(c *ui.Context, p *theme.Palette) {
	ui.Column(c).Grow(1).Shrink(1).MinHeight(0).Clip().Center().Gap(theme.Space4).Padding(theme.Space16).
		Role(ui.RoleStatus).Label(locales.GitNoChanges()).Children(func() {
		ui.Icon(c, icons.Inbox).FontSize(theme.IconSize).TextColor(p.Text3).Margin(0, 0, theme.Space2, 0)
		ui.Text(c, locales.GitNoChanges()).FontSize(theme.FontSmall).TextColor(p.Text2).TextAlign(ui.Center)
		ui.Text(c, locales.GitNoChangesHint()).FontSize(theme.FontCaption).TextColor(p.Text3).TextAlign(ui.Center)
	})
}

// gitCollapsedGraphHeader keeps the collapsed graph header on the bottom edge
// of the changes area. The gap above it absorbs the file list growing,
// shrinking, or collapsing, so the header stays put. separate draws the
// section's top border.
func (w *Workbench) gitCollapsedGraphHeader(c *ui.Context, p *theme.Palette, separate bool) {
	ui.Spacer(c).MinHeight(0)
	if separate {
		ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
	}
	w.gitGraphHeader(c, p)
}

const gitConflictViewportRows = int(theme.GitConflictMax-theme.Space4) / int(theme.GitRowHeight)

func (w *Workbench) gitConflictSection(c *ui.Context, p *theme.Palette) {
	g := &w.git
	height, minimum := theme.GitGroupHeight, theme.GitGroupHeight
	if !g.conflictCollapsed {
		height += float32(min(len(g.conflictRows), gitConflictViewportRows))*theme.GitRowHeight + theme.Space4
		minimum += theme.GitRowHeight
	}
	ui.Column(c.Key("git-pane-conflicts")).Height(height).MinHeight(minimum).AlignItems(ui.Stretch).Clip().Children(func() {
		w.gitSectionHeader(c.Key("git-head-conflicts"), p, 0, false)
		if !g.conflictCollapsed {
			w.gitFileList(c.Key("git-list-conflicts"), p, g.conflictRows, &g.conflictList, locales.GitGroupConflicts())
		}
	})
}

func (w *Workbench) gitSectionHeader(c *ui.Context, p *theme.Palette, section int, inList bool) {
	g := &w.git
	title, collapsed := locales.GitGroupTracked(), g.sectionCollapsed(section)
	switch section {
	case 0:
		title = locales.GitGroupConflicts()
	case 2:
		title = locales.GitGroupUntracked()
	}
	count := g.sectionFileCount(section)
	// The count badge centers on the status letter. File rows inset that
	// letter by Space6; a header outside the list also misses the list's
	// scrollbar gutter.
	right := theme.Space6
	if !inList {
		right += theme.ScrollbarGutter
	}
	b := ui.ButtonBase(c).Height(theme.GitGroupHeight).Shrink(0).
		Padding(0, right, 0, theme.Space8).Gap(theme.Space6).Justify(ui.Start).
		Cursor(ui.CursorPointer).Role(ui.RoleHeading).Label(title).Description(locales.GitChanges(count)).Expanded(!*collapsed)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
	}
	titleColor, countColor, countBg := p.Text2, p.Text2, p.Hover
	if section == 0 {
		titleColor, countColor, countBg = p.Deleted, p.Deleted, p.ErrSoft
	}
	b.Children(func() {
		chev := icons.ChevronDown
		if *collapsed {
			chev = icons.ChevronRight
		}
		ui.Icon(c, chev).FontSize(theme.TreeChevron).TextColor(p.Text3).Shrink(0)
		if section != 0 && w.set.GitStageCheckboxes {
			w.gitSectionStageBox(c, p, section, title)
		}
		ui.Text(c, title).FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).
			TextColor(titleColor).SingleLine().MinWidth(0).Shrink(1)
		ui.Spacer(c)
		// The pill is wider than the letter column and grows with the
		// count. Anchoring its center on the column keeps the digit on
		// the letter whatever the pill's width.
		ui.Box(c).Width(theme.GitLetterWidth).Height(theme.CountHeight).Shrink(0).AlignSelf(ui.Center).Children(func() {
			ui.Row(c).Absolute().LeftPercent(50).TranslatePercent(-50, 0).
				MinWidth(theme.CountHeight).Height(theme.CountHeight).Padding(0, theme.Space5).
				Center().Radius(theme.RadiusFull).Background(countBg).Children(func() {
				ui.Text(c, strconv.Itoa(count)).FontSize(theme.FontCount).FontWeight(theme.WeightSemibold).
					TextColor(countColor).SingleLine()
			})
		})
	})
	b.OnClick(func() {
		*collapsed = !*collapsed
		g.changeGroupToggled(*collapsed)
	})
}

// gitSectionStageBox stages or unstages a whole change group, as a folder's
// check box does for the folder.
func (w *Workbench) gitSectionStageBox(c *ui.Context, p *theme.Palette, section int, title string) {
	items := w.git.sectionItems(section)
	files := changeItemFiles(items)
	state := gitDirectoryCheck(files)
	cap := gitCapabilities(files)
	pending := (!cap.stage && !cap.unstage) || allItemReposBusy(items)
	w.gitStageBox(c, p, title, state, pending, func() {
		w.stageChangeItems(items, state == ui.CheckOn)
	})
}

func (g *gitState) commitMessageSplitter(c *ui.Context) Splitter {
	// Use the measured areas so progress banners, author information and
	// conflicts reduce the available space without covering the controls.
	reserve := theme.GitSectionMin + theme.GitGroupHeight
	if !g.graphCollapsed {
		reserve = theme.GitSectionMin + theme.GitGraphMin
	}
	measured := g.commitField.Bounds(c).H
	if measured == 0 {
		// The first build has no committed bounds, including after switching panels.
		c.Services().Invalidate()
	}
	available := g.graphArea.Bounds(c).H + measured - g.commitScroll.MaxY
	minimum := theme.CommitBoxMin
	if operationContinuesWithMessage(g.status.Operation.Kind) {
		minimum += theme.Space16
	}
	return Splitter{
		Value: &g.commitHeight, AutoSize: measured, Min: minimum, Max: max(minimum, available-reserve), Reset: 0,
		Across: true, Reverse: true, Label: locales.GitResizeCommitMessage(),
	}
}

// commitBox is the commit message and the commit button with its options menu.
func (w *Workbench) commitBox(c *ui.Context, p *theme.Palette) {
	g := &w.git
	split := g.commitMessageSplitter(c)
	split.Build(c.Key("split-git-commit"))
	ui.Scroll(c.Key("commit-area")).TrackScroll(&g.commitScroll).MinHeight(theme.CommitBoxMin).
		Padding(theme.Space10).Gap(theme.Space8).AlignItems(ui.Stretch).Children(func() {
		w.loadCommitEditor()
		w.gitIdentityNotice(c, p)
		box := ui.Column(c.Key("commit-field")).Bind(&g.commitField).MinHeight(split.Min).AlignItems(ui.Stretch).
			Padding(theme.Space8, theme.Space2, theme.Space4, theme.Space10).Radius(theme.RadiusL).Background(p.Elev).Border(theme.Hairline, p.Line)
		if g.commitHeight == 0 {
			box.MaxHeight(min(theme.CommitBoxMax, split.Max))
		} else {
			box.Height(split.Size())
		}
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
