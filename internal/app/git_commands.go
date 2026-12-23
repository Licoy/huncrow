package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func gitActionLabel(label string) string { return locales.GitActionLabel(label) }

func (w *Workbench) focusGitCommit() {
	w.showView(viewGit)
	w.git.focusMsg = true
}

func (w *Workbench) gitCaretChange(do func(*gitGutterPopup)) {
	if t := w.activeTab(); t != nil && t.st != nil {
		w.readGutterChange(t, t.st.CursorPos().Line, func(change *gitGutterPopup) {
			if change != nil && w.activeTab() == t {
				do(change)
			}
		})
	}
}

func (w *Workbench) navigateGitChange(cmd editor.Command) {
	if t := w.activeTab(); t != nil && t.diff != nil && t.diff.st != nil {
		t.diff.st.Run(cmd)
		return
	}
	w.gitGutter = nil
	w.runEditor(cmd)
}

func (w *Workbench) rollbackGit() {
	if w.git.changesFocused {
		w.rollbackGitChangeItems(w.selectedGitChangeItems())
		return
	}
	t := w.activeTab()
	if t != nil && t.diff != nil && t.diff.st != nil && t.diff.mode == diffWorking {
		if i, inside := t.diff.st.CurrentHunk(); inside {
			hunks := t.diff.st.Hunks()
			if i < len(hunks) {
				h := hunks[i]
				w.applyDiffLines(t, revertLines, hunkSelection(h), &h)
			}
		}
		return
	}
	w.gitCaretChange(w.revertGutterChange)
}

// discardFileItem returns the change git.discardFile discards for t, or why
// it has none.
func (w *Workbench) discardFileItem(t *docTab) (item gitChangeItem, reason string) {
	if t == nil {
		return item, locales.GitFileUnavailable()
	}
	rs := w.git.repoFor(t.file())
	switch t.kind {
	case kindRevision, kindSelectionHistory:
		return item, locales.GitDiscardFileReadOnly()
	case kindDiff:
		if t.diff.mode != diffWorking {
			return item, locales.GitDiscardFileReadOnly()
		}
		if t.diff.repo != nil {
			rs, _ = w.diffRepo(t.diff)
		}
	}
	file := t.file()
	if file == "" {
		return item, locales.GitFileUnavailable()
	}
	if rs == nil {
		return item, locales.GitFileOutsideRepo()
	}
	rel, ok := rs.relPath(w.git.discovery.Repos, file)
	if !ok || rel == "." {
		return item, locales.GitFileOutsideRepo()
	}
	f := rs.byRel[rel]
	source := w.tabFor(file)
	switch {
	case !rs.loaded:
		return item, locales.GitLoading()
	case f.Conflict || t.kind == kindMerge:
		return item, locales.GitCommitConflicted()
	case rs.writeBlocked():
		return item, locales.GitOperationInProgress()
	case source != nil && source.dirty() && source.conflict:
		return item, locales.BannerChangedOnDisk()
	case f.Path != "":
		return gitChangeItem{repo: rs, file: f}, ""
	case source == nil || !source.dirty():
		return item, locales.GitNoChanges()
	}
	// Only the editor has changes yet. Discarding an ignored or untracked
	// file would delete it, so the file must be known to be tracked.
	id := w.blameIdentity(source)
	w.checkEditorTracking(source, id)
	if reason := gitFileTrackingReason(true, id, source.gitTracking); reason != "" {
		return item, reason
	}
	return gitChangeItem{repo: rs, file: gitx.FileStatus{Path: rel, Index: '.', Worktree: '.'}}, ""
}

func (w *Workbench) discardActiveFile() {
	item, reason := w.discardFileItem(w.activeTab())
	if reason != "" {
		w.toast(reason)
		return
	}
	w.askDiscardItems([]gitChangeItem{item})
}

func (w *Workbench) showGitDiffCommand() {
	if items := w.selectedGitChangeItems(); w.git.changesFocused && len(items) != 0 {
		w.showGitChangeItemDiffs(items)
		return
	}
	if t := w.activeTab(); t != nil && t.kind == kindText {
		w.openDiffFor(w.git.repoFor(t.path), diffWorking, t.path, t.st.CursorPos().Line)
	} else if len(w.git.changesSelection.paths) != 0 {
		w.showGitChangeItemDiffs(w.selectedGitChangeItems())
	}
}

func (w *Workbench) openGitQuickMenu() {
	if w.gitQuickMenuOpen {
		w.closePopupMenu()
		w.gitQuickMenuOpen = false
		return
	}
	g := &w.git
	ready := g.repo != nil && g.loaded
	rollback, showDiff := w.rollbackGit, w.showGitDiffCommand
	if g.changesFocused {
		items := w.selectedGitChangeItems()
		rollback = func() { w.rollbackGitChangeItems(items) }
		showDiff = func() { w.showGitChangeItemDiffs(items) }
	}
	w.gitGutter = nil
	entries := []menuEntry{
		{Icon: icons.Commit, Label: locales.GitCommitMenu(), Shortcut: w.shortcut("git.focusCommit").Text, Disabled: !ready, Do: w.focusGitCommit},
	}
	entries = append(entries, w.gitOperationMenuEntries()...)
	if e := w.git.log.rebase; e != nil && w.form == e.dialog {
		for _, action := range gitRebaseActions {
			entries = append(entries, w.gitMenuAction(action.id, action.name(), action.icon))
		}
		entries = append(entries, w.gitMenuAction("rebase.moveUp", locales.GitLogMoveUp(), icons.ChevronUp),
			w.gitMenuAction("rebase.moveDown", locales.GitLogMoveDown(), icons.ChevronDown))
	}
	if t := w.activeTab(); t != nil && t.merge != nil {
		entries = append(entries, menuEntry{Sep: true},
			w.gitMenuAction("merge.nextDifference", locales.GitMergeNext(), icons.ChevronDown),
			w.gitMenuAction("merge.prevDifference", locales.GitMergePrev(), icons.ChevronUp),
			w.gitMenuAction("merge.applyNonConflicting", locales.GitMergeNonConflicting(), icons.Check),
			w.gitMenuAction("merge.resolveSimple", locales.GitMergeMagic(), icons.MergeMagic),
			w.gitMenuAction("merge.acceptLeft", locales.GitMergeAcceptLeft(), icons.ArrowLeft),
			w.gitMenuAction("merge.acceptRight", locales.GitMergeAcceptRight(), icons.ArrowRight))
	}
	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{Icon: icons.Discard, Label: locales.GitRollbackMenu(), Shortcut: w.shortcut("git.rollback").Text, Danger: true, Disabled: !ready || g.busy, Do: rollback},
		menuEntry{Icon: icons.Diff, Label: locales.GitShowDiff(), Shortcut: w.shortcut("git.showChangesDiff").Text, Disabled: !ready, Do: showDiff},
		menuEntry{Icon: icons.Git, Label: locales.ViewGit(), Shortcut: w.shortcut("view.git").Text, Do: func() { w.showView(viewGit) }},
	)
	b := w.gitMenuAnchor
	w.openContextMenu(b.X+(b.W-theme.MenuMinWidth)/2, b.Y+theme.TitleBarHeight, entries)
	w.gitQuickMenuOpen = true
	w.menu.onClose = func() { w.gitQuickMenuOpen = false }
}

func (w *Workbench) gitOperationMenuEntries() []menuEntry {
	return []menuEntry{
		w.gitMenuAction("git.showLog", locales.GitLogTitle(), icons.Maximize),
		w.gitMenuAction("git.log.focusFilter", locales.GitLogFocusFilter(), icons.Search),
		w.gitMenuAction("git.log.copyHash", locales.GitCopyHash(), icons.Copy),
		w.gitMenuAction("git.cherryPick", locales.GitLogCherryPick(), icons.Add),
		w.gitMenuAction("git.revertCommit", locales.GitLogRevert(), icons.Discard),
		w.gitMenuAction("git.resetToCommit", locales.GitLogReset(), icons.Discard),
		w.gitMenuAction("git.rewordCommit", locales.GitLogReword(), icons.Edit),
		w.gitMenuAction("git.interactiveRebase", locales.GitLogInteractive(), icons.Branch),
		{Sep: true},
		w.gitMenuAction("git.continue", locales.GitOpContinue(), icons.Play),
		w.gitMenuAction("git.skip", locales.GitOpSkip(), icons.Skip),
		w.gitMenuAction("git.abort", locales.GitOpAbort(), icons.Close),
		w.gitMenuAction("git.resolveConflicts", locales.GitViewConflicts(), icons.Warning),
		{Sep: true},
		w.gitMenuAction("git.commitMessageHistory", locales.GitCommitHistory(), icons.Recent),
		w.gitMenuAction("git.setIdentity", locales.GitIdentityTitle(), icons.Edit),
		{Dynamic: func() []menuEntry {
			if entries := w.gitActionEntries(); len(entries) == 1 {
				rs := entries[0].repo
				if rs == nil {
					rs = w.gitLogRepo()
				}
				return w.hostingCommitEntriesFor(rs, entries[0].commit.Hash)
			}
			return nil
		}},
		{Dynamic: func() []menuEntry {
			disabled, _ := w.gitActionDisabled("git.createPullRequest")
			if disabled {
				return nil
			}
			return []menuEntry{w.gitMenuAction("git.createPullRequest", locales.GitCreatePullRequest(), icons.ExternalLink)}
		}},
		{Sep: true},
		w.gitMenuAction("git.push", locales.GitPushMenu(), icons.Push),
		{Sep: true},
		w.gitMenuAction("git.updateWithOptions", locales.GitUpdateOptions(), icons.Sync),
		w.gitMenuAction("git.pull", locales.GitPull(), icons.Pull),
		w.gitMenuAction("git.fetch", locales.GitFetch(), icons.Remote),
		{Sep: true},
		{Icon: icons.Branch, Label: locales.GitBranchesMenu(), Shortcut: w.shortcut("git.branches").Text, Do: w.toggleBranches},
		w.gitMenuAction("git.newBranch", locales.BranchNew(), icons.NewBranch),
		w.gitMenuAction("git.merge", locales.GitMergeDialog(), icons.Branch),
		w.gitMenuAction("git.stash", locales.GitStashChanges(), icons.Recent),
		w.gitMenuAction("git.manageRemotes", locales.GitManageRemotes(), icons.Remote),
		w.gitMenuAction("git.worktrees", locales.GitWorktrees(), icons.Repo),
		w.gitMenuAction("git.clone", locales.GitClone(), icons.Pull),
		{Dynamic: func() []menuEntry {
			if len(w.git.submodules) == 0 {
				return nil
			}
			return []menuEntry{
				{Sep: true},
				w.gitMenuAction(actionGitUpdateSubmodules, locales.GitUpdateSubmodules(), icons.Pull),
				w.gitMenuAction(actionGitSyncSubmodules, locales.GitSyncSubmodules(), icons.Sync),
			}
		}},
	}
}

func (w *Workbench) gitActionDisabled(action string) (disabled bool, reason string) {
	g := &w.git
	ready := g.repo != nil && g.loaded
	switch action {
	case "git.annotate":
		reason = w.annotateDisabled(w.activeTab())
		return reason != "", reason
	case "git.fileHistory", "git.compareWithRevision", "git.compareWithBranch", "git.compareWithStaged", "git.compareWithHead":
		target := w.activeGitFileTarget()
		reason = target.reason
		if reason == "" && target.directory && action != "git.fileHistory" && action != "git.compareWithBranch" {
			reason = locales.GitCompareFileOnly()
		}
		return reason != "", reason
	case "git.selectionHistory", "git.openOnHosting", "git.copyHostingLink":
		t := w.activeTab()
		target := w.activeGitFileTarget()
		reason = target.reason
		if reason == "" && (t == nil || t.kind != kindText || t.st == nil) {
			reason = locales.GitBlameTextOnly()
		}
		if reason == "" && action != "git.selectionHistory" && len(w.editorHostingLinks(t, target)) == 0 {
			reason = locales.GitHostingUnavailable()
		}
		return reason != "", reason
	case actionGitDiscardFile:
		_, reason = w.discardFileItem(w.activeTab())
		return reason != "", reason
	case "git.showLog":
		return len(g.openRepoStates()) == 0 && g.repo == nil, ""
	case "git.log.focusFilter":
		return len(g.openRepoStates()) == 0 && g.repo == nil, ""
	case "git.log.copyHash":
		return len(w.git.log.selectedEntries(w.gitLogSingleRepo())) == 0, ""
	case "git.cherryPick", "git.revertCommit", "git.resetToCommit", "git.rewordCommit", "git.interactiveRebase":
		entries := w.gitActionEntries()
		if len(entries) == 0 {
			return true, ""
		}
		if len(entries) != 1 && action != "git.cherryPick" && action != "git.revertCommit" {
			return true, ""
		}
		fallback := w.gitLogSingleRepo()
		if fallback == nil {
			fallback = g.repoState
		}
		rs, sameRepo := commonEntryRepo(entries, fallback)
		if !sameRepo {
			return true, locales.GitLogMixedRepos()
		}
		if rs.conflicts > 0 || rs.integrationBlocked() || rs.writeBlocked() {
			return true, locales.GitOperationInProgress()
		}
	case "git.commitMessageHistory":
		return g.repo == nil || g.integrationBlocked(), ""
	case "git.commitMessagePrev", "git.commitMessageNext":
		s := &g.commitEditor
		return g.repo == nil || g.integrationBlocked() || len(s.local)+len(s.recent) == 0, ""
	case "git.setIdentity":
		if g.isMultiRepoOpen() {
			for _, rs := range g.openRepoStates() {
				if rs.repo != nil && !rs.writeBlocked() {
					return false, ""
				}
			}
			return true, ""
		}
		return g.repo == nil || g.writeBlocked(), ""
	case "git.openCommitOnHosting":
		entries := w.gitActionEntries()
		if len(entries) != 1 {
			return true, ""
		}
		rs := entries[0].repo
		if rs == nil {
			rs = w.gitLogRepo()
		}
		return len(w.hostingCommitLinksFor(rs, entries[0].commit.Hash)) == 0, ""
	case "git.createPullRequest":
		links := hostingLinks(g.fileHosting.remotes, g.status.Upstream, w.set.GitHostingKind,
			func(_ string, h gitx.Hosting) string { return h.CompareURL("main", "topic") })
		return !ready || g.status.Detached || g.status.Branch == "" || len(links) == 0, ""
	case "git.commit":
		plan := g.commitPlan()
		if reason := preflightCommitTargets(plan.targets); reason != "" {
			return true, reason
		}
		if len(plan.targets) == 0 && g.conflicts > 0 {
			return true, locales.GitCommitConflicted()
		}
	case "git.continue", "git.abort":
		return !ready || !g.integrationBlocked() || g.writeBlocked(), ""
	case "git.skip":
		return !ready || !operationCanSkip(g.status.Operation.Kind) || g.writeBlocked(), ""
	case "git.resolveConflicts":
		return !ready || g.conflicts == 0, ""
	case "merge.nextDifference", "merge.prevDifference":
		t := w.activeTab()
		return t == nil || t.merge == nil || !t.merge.hasDifferences(), ""
	case "merge.applyNonConflicting", "merge.resolveSimple", "merge.acceptLeft", "merge.acceptRight":
		t := w.activeTab()
		if t == nil || t.merge == nil || t.merge.saving {
			return true, ""
		}
		switch action {
		case "merge.applyNonConflicting":
			_, changes := t.merge.model.remaining()
			return changes == 0, ""
		case "merge.resolveSimple":
			return !t.merge.model.canResolveSimple(), ""
		default:
			return !w.canResolveMerge(t), ""
		}
	case "git.merge":
		if g.isMultiRepoOpen() {
			anyReady := false
			anyBlocked := false
			for _, rs := range g.openRepoStates() {
				if rs.repo == nil || !rs.loaded {
					continue
				}
				anyReady = true
				if rs.integrationBlocked() {
					anyBlocked = true
					continue
				}
				if !rs.writeBlocked() {
					return false, ""
				}
			}
			if anyReady && anyBlocked {
				return true, locales.GitOperationInProgress()
			}
			return true, ""
		}
		if g.integrationBlocked() {
			return true, locales.GitOperationInProgress()
		}
		return !ready || g.writeBlocked(), ""
	case "git.push", "git.update", "git.updateWithOptions":
		if open := g.openRepoStates(); len(open) >= 2 {
			loaded := 0
			avail := 0
			allIntBlocked := true
			for _, rs := range open {
				if rs.repo == nil || !rs.loaded {
					continue
				}
				loaded++
				if !rs.integrationBlocked() {
					allIntBlocked = false
					if !rs.writeBlocked() {
						avail++
					}
				}
			}
			if loaded == 0 {
				return true, ""
			}
			if allIntBlocked {
				return true, locales.GitOperationInProgress()
			}
			return avail == 0, ""
		}
		if g.integrationBlocked() {
			return true, locales.GitOperationInProgress()
		}
		return !ready || g.writeBlocked(), ""
	case "git.pull", "git.checkoutRevision":
		if g.integrationBlocked() {
			return true, locales.GitOperationInProgress()
		}
		return !ready || g.writeBlocked(), ""
	case "git.stash":
		if g.isMultiRepoOpen() {
			for _, rs := range g.openRepoStates() {
				if rs.repo != nil && rs.loaded && !rs.writeBlocked() && len(rs.status.Files) > 0 {
					return false, ""
				}
			}
			return true, ""
		}
		return !ready || g.writeBlocked() || len(g.status.Files) == 0, ""
	case "git.fetch":
		if open := g.openRepoStates(); len(open) >= 2 {
			for _, rs := range open {
				if rs.repo != nil && rs.loaded && !rs.writeBlocked() {
					return false, ""
				}
			}
			return true, ""
		}
		return !ready || g.writeBlocked(), ""
	case "git.newBranch":
		return !ready || g.writeBlocked(), ""
	case "git.manageRemotes", "git.worktrees":
		if g.isMultiRepoOpen() {
			for _, rs := range g.openRepoStates() {
				if rs.repo != nil && rs.loaded {
					return false, ""
				}
			}
			return true, ""
		}
		return !ready, ""
	case actionGitSwitchRepo:
		return w.ws == nil || w.trust.ctx == nil || !w.gitReady || len(g.discovery.Repos) == 0, ""
	case actionGitUpdateSubmodules, actionGitSyncSubmodules:
		if !ready || len(g.submodules) == 0 {
			return true, ""
		}
		return g.submoduleActionDisabled()
	}
	return false, ""
}

func (w *Workbench) gitMenuAction(id, label string, icon *ui.SVG) menuEntry {
	disabled, reason := w.gitActionDisabled(id)
	return menuEntry{Label: label, Icon: icon, Shortcut: w.shortcut(id).Text, Disabled: disabled, InlineNote: reason, Danger: id == "git.abort",
		Do: func() { w.run(id) }}
}
