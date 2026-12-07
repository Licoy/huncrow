package app

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitmulti"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	branchSyncReadConcurrency = 4
	maxPrecheckDirtyPaths     = 3
)

type branchBatchKind int

const (
	branchBatchCheckout branchBatchKind = iota
	branchBatchCreate
	branchBatchMerge
)

type branchBatchTarget struct {
	rs   *repoState
	gen  uint64
	name string
}

type repoBranchEntry struct {
	name   string
	branch string
}

type branchSyncSummary struct {
	diverged bool
	current  string
	entries  []repoBranchEntry
	tooltip  string
}

type branchPrecheckItem struct {
	repoName string
	kind     gitmulti.ProblemKind
	paths    []string
	reason   string
}

type branchPrecheckReport struct {
	kind     branchBatchKind
	branch   string
	checkout bool
	title    string
	items    []branchPrecheckItem
}

type branchRollbackRowStatus int

const (
	branchRollbackOK branchRollbackRowStatus = iota
	branchRollbackFailed
	branchRollbackRestored
	branchRollbackRestoreFailed
	branchRollbackSkipped
)

type branchRollbackItem struct {
	repoName string
	status   branchRollbackRowStatus
	detail   string
	final    string
}

type branchRollbackReport struct {
	kind   branchBatchKind
	branch string
	title  string
	items  []branchRollbackItem
}

type branchBatchReport struct {
	kind       branchBatchKind
	branch     string
	checkout   bool
	result     gitmulti.BatchResult
	precheck   *branchPrecheckReport
	rollback   *branchRollbackReport
	conflicts  []string
	mergeFails []string
}

// syncBranchRepos returns open, non-submodule repositories in discovery order
// that participate in synchronized branch operations.
func (g *gitState) syncBranchRepos() []*repoState {
	open := g.orderedOpenRepos()
	if len(open) == 0 {
		return nil
	}
	var out []*repoState
	for _, rs := range open {
		if rs == nil || rs.closed || rs.target.Kind == gitx.RepoSubmodule {
			continue
		}
		out = append(out, rs)
	}
	return out
}

// isBranchSyncMode reports whether branch operations synchronize across
// multiple participating (non-submodule) repositories.
func (w *Workbench) isBranchSyncMode() bool {
	return w.set.GitSyncBranchOperations && len(w.git.syncBranchRepos()) >= 2
}

// hasMultiRepoBranchPicker reports whether two or more repositories (including
// submodules) are currently open so the branch picker exposes repo navigation.
func (w *Workbench) hasMultiRepoBranchPicker() bool {
	return len(w.git.orderedOpenRepos()) >= 2
}

// computeBranchSyncSummary derives branch divergence purely from cached
// repoState statuses without invoking Git.
func computeBranchSyncSummary(syncEnabled bool, syncRepos []*repoState) branchSyncSummary {
	if !syncEnabled || len(syncRepos) < 2 {
		return branchSyncSummary{}
	}
	snapshots := make([]gitmulti.RepoBranches, 0, len(syncRepos))
	entries := make([]repoBranchEntry, 0, len(syncRepos))
	for _, rs := range syncRepos {
		if rs == nil || rs.closed {
			continue
		}
		if !rs.loaded && rs.status.Branch == "" && rs.status.Head == "" {
			continue
		}
		name := rs.displayName()
		rb := gitmulti.RepoBranches{
			Target:   gitmulti.Target{Name: name},
			Head:     rs.status.Head,
			Detached: rs.status.Detached,
		}
		if !rs.status.Detached {
			rb.Current = rs.status.Branch
		}
		snapshots = append(snapshots, rb)
		entries = append(entries, repoBranchEntry{
			name:   name,
			branch: branchDisplayLabel(rs.status),
		})
	}
	if len(snapshots) < 2 {
		return branchSyncSummary{}
	}
	common := gitmulti.Common(snapshots)
	parts := make([]string, len(entries))
	for i, e := range entries {
		parts[i] = locales.GitBranchDivergedItem(e.name, e.branch)
	}
	return branchSyncSummary{
		diverged: common.Diverged,
		current:  common.Current,
		entries:  entries,
		tooltip:  strings.Join(parts, " · "),
	}
}

type branchDivergedRow struct {
	repo   *repoState
	name   string
	branch string
}

// branchDivergedRows returns participating repositories with known branch state
// grouped by branch/detached HEAD, placing smaller (outlier) branch groups
// first while preserving discovery order for ties and within each group.
func branchDivergedRows(syncRepos []*repoState) ([]branchDivergedRow, int) {
	type group struct {
		key   string
		repos []branchDivergedRow
	}
	byKey := make(map[string]int, len(syncRepos))
	var groups []group
	for _, rs := range syncRepos {
		if rs == nil || rs.closed {
			continue
		}
		if !rs.loaded && rs.status.Branch == "" && rs.status.Head == "" {
			continue
		}
		var key string
		if rs.status.Detached {
			key = "d:" + rs.status.Head
		} else {
			key = "b:" + rs.status.Branch
		}
		row := branchDivergedRow{
			repo:   rs,
			name:   rs.displayName(),
			branch: branchDisplayLabel(rs.status),
		}
		if idx, ok := byKey[key]; ok {
			groups[idx].repos = append(groups[idx].repos, row)
		} else {
			byKey[key] = len(groups)
			groups = append(groups, group{key: key, repos: []branchDivergedRow{row}})
		}
	}
	slices.SortStableFunc(groups, func(a, b group) int {
		return len(a.repos) - len(b.repos)
	})
	rows := make([]branchDivergedRow, 0, len(syncRepos))
	for _, g := range groups {
		rows = append(rows, g.repos...)
	}
	return rows, len(groups)
}

// recomputeBranchSync updates w.git.branchSync on the main thread from current
// repository statuses.
func (w *Workbench) recomputeBranchSync() {
	w.git.branchSync = computeBranchSyncSummary(w.set.GitSyncBranchOperations, w.git.syncBranchRepos())
	if !w.git.branchSync.diverged {
		w.branches.divergedExpanded = false
		w.branches.divergedScroll.Y = 0
	}
}

func joinGitNames(names []string) string {
	return strings.Join(names, locales.GitListSeparator())
}

func branchSyncBlockedReason(repos []*repoState) (bool, string) {
	if len(repos) == 0 {
		return true, ""
	}
	var operating, busy []string
	missingRepo := false
	for _, rs := range repos {
		if rs == nil || rs.repo == nil {
			missingRepo = true
			continue
		}
		name := rs.displayName()
		if rs.integrationBlocked() {
			operating = append(operating, name)
		}
		if rs.writeBlocked() {
			busy = append(busy, name)
		}
	}
	if len(operating) > 0 {
		return true, locales.GitBranchSyncRepoOperation(joinGitNames(operating))
	}
	if len(busy) > 0 {
		return true, locales.GitBranchSyncRepoBusy(joinGitNames(busy))
	}
	if missingRepo {
		return true, ""
	}
	return false, ""
}

func (w *Workbench) pickBatchFallbackRepo(syncRepos []*repoState) *repoState {
	if rs := w.branchRepo(); rs != nil && slices.Contains(syncRepos, rs) {
		return rs
	}
	if rs := w.statusRepo(); rs != nil && slices.Contains(syncRepos, rs) {
		return rs
	}
	if rs := w.git.repoState; rs != nil && slices.Contains(syncRepos, rs) {
		return rs
	}
	if len(syncRepos) > 0 {
		return syncRepos[0]
	}
	return w.git.repoState
}

func (w *Workbench) checkoutBranchAll(name string) {
	w.runBranchBatch(branchBatchCheckout, name, true)
}

func (w *Workbench) createBranchAll(name string, checkout bool) {
	w.runBranchBatch(branchBatchCreate, name, checkout)
}

func (w *Workbench) mergeBranchAll(rev string) {
	w.runBranchBatch(branchBatchMerge, rev, true)
}

func branchBatchCommandName(kind branchBatchKind, name string) string {
	switch kind {
	case branchBatchCreate:
		return "branch " + name
	case branchBatchMerge:
		return "merge " + name
	default:
		return "checkout " + name
	}
}

func (w *Workbench) runBranchBatch(kind branchBatchKind, name string, checkout bool) {
	syncRepos := w.git.syncBranchRepos()
	if len(syncRepos) == 0 {
		return
	}
	if len(syncRepos) == 1 {
		w.runSingleBranchFallback(syncRepos[0], kind, name, checkout)
		return
	}
	if blocked, reason := branchSyncBlockedReason(syncRepos); blocked {
		if reason != "" {
			w.toast(reason)
		}
		return
	}
	singleRS := w.pickBatchFallbackRepo(syncRepos)
	var singleGen uint64
	if singleRS != nil {
		singleGen = singleRS.gen
	}

	targets := make([]branchBatchTarget, len(syncRepos))
	gitTargets := make([]gitmulti.Target, len(syncRepos))
	gitRepos := make([]*gitx.Repo, len(syncRepos))
	repoCtxs := make([]context.Context, len(syncRepos))
	resumes := make([]func(), len(syncRepos))
	// Capture everything needed on the main thread; the background goroutine
	// must not read repoState fields.
	for i, rs := range syncRepos {
		repoName := rs.displayName()
		targets[i] = branchBatchTarget{rs: rs, gen: rs.gen, name: repoName}
		gitTargets[i] = gitmulti.Target{Repo: rs.repo, Name: repoName}
		gitRepos[i] = rs.repo
		repoCtxs[i] = rs.ctx
		rs.busy = true
		resumes[i] = rs.autoFetch.pauseWrite()
	}
	w.logf(outputGit, false, locales.OutputGitCommand(branchBatchCommandName(kind, name)))
	parentCtx := w.trust.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}

	go func() {
		defer func() {
			for _, resume := range resumes {
				resume()
			}
		}()
		var result gitmulti.BatchResult
		switch kind {
		case branchBatchCheckout:
			result = gitmulti.CheckoutAll(parentCtx, gitTargets, name)
		case branchBatchCreate:
			result = gitmulti.CreateBranchAll(parentCtx, gitTargets, name, checkout)
		case branchBatchMerge:
			result = gitmulti.MergeAll(parentCtx, gitTargets, name, gitx.MergeOptions{})
		}
		statuses := make([]statusResult, len(targets))
		if result.Precheck == nil {
			for i, t := range targets {
				readCtx := repoCtxs[i]
				if readCtx == nil {
					readCtx = parentCtx
				}
				if gitRepos[i] != nil && readCtx.Err() == nil {
					statuses[i] = t.rs.read(readCtx, gitRepos[i])
				}
			}
		}
		w.update(func() {
			for i, t := range targets {
				if w.git.repoValid(t.rs, t.gen) {
					t.rs.busy = false
					if result.Precheck == nil {
						t.rs.historyDirty.Store(true)
						subGenBefore := t.rs.submodulesGen
						if statuses[i].seq != 0 {
							w.applyStatus(t.rs, statuses[i])
						}
						if t.rs.submodulesGen == subGenBefore {
							w.loadSubmodulesFor(t.rs)
						}
					}
				}
			}
			w.finishBranchBatch(kind, name, checkout, singleRS, singleGen, targets, result)
		})
	}()
}

func formatPrecheckProblem(p gitmulti.Problem) branchPrecheckItem {
	item := branchPrecheckItem{
		repoName: p.Target.Name,
		kind:     p.Kind,
		paths:    slices.Clone(p.Paths),
	}
	switch p.Kind {
	case gitmulti.ProblemDirty:
		switch {
		case len(p.Paths) == 0:
			item.reason = locales.GitBranchPrecheckDirtyGeneric()
		case len(p.Paths) <= maxPrecheckDirtyPaths:
			item.reason = locales.GitBranchPrecheckDirty(joinGitNames(p.Paths))
		default:
			shown := joinGitNames(p.Paths[:maxPrecheckDirtyPaths])
			item.reason = locales.GitBranchPrecheckDirtyMore(shown, len(p.Paths)-maxPrecheckDirtyPaths)
		}
	case gitmulti.ProblemOperation:
		item.reason = locales.GitBranchPrecheckOperation()
	case gitmulti.ProblemMissingBranch:
		item.reason = locales.GitBranchPrecheckMissingBranch()
	case gitmulti.ProblemBranchExists:
		item.reason = locales.GitBranchPrecheckBranchExists()
	default:
		if p.Err != nil {
			item.reason = gitMessage(p.Err)
		} else {
			item.reason = locales.GitBranchPrecheckError()
		}
	}
	return item
}

func buildBranchPrecheckReport(kind branchBatchKind, branch string, checkout bool, precheck *gitmulti.PrecheckError) *branchPrecheckReport {
	if precheck == nil {
		return nil
	}
	title := locales.GitBranchBatchCheckoutBlocked(branch)
	switch kind {
	case branchBatchCreate:
		title = locales.GitBranchBatchCreateBlocked(branch)
	case branchBatchMerge:
		title = locales.GitBranchBatchMergeBlocked(branch)
	}
	items := make([]branchPrecheckItem, len(precheck.Problems))
	for i, p := range precheck.Problems {
		items[i] = formatPrecheckProblem(p)
	}
	return &branchPrecheckReport{
		kind:     kind,
		branch:   branch,
		checkout: checkout,
		title:    title,
		items:    items,
	}
}

func buildBranchRollbackReport(kind branchBatchKind, branch string, result gitmulti.BatchResult) *branchRollbackReport {
	title := locales.GitBranchBatchCheckoutRolledBack(branch)
	if kind == branchBatchCreate {
		title = locales.GitBranchBatchCreateRolledBack(branch)
	}
	items := make([]branchRollbackItem, len(result.Repos))
	for i, o := range result.Repos {
		final := o.Final
		if final == "" {
			final = locales.GitBranchBatchFinalUnknown()
		}
		row := branchRollbackItem{
			repoName: o.Target.Name,
			final:    final,
		}
		switch {
		case o.RollbackErr != nil:
			row.status = branchRollbackRestoreFailed
			row.detail = locales.GitBranchBatchRollbackFailedDetail(gitMessage(o.RollbackErr))
		case o.Err != nil && !o.Skipped:
			row.status = branchRollbackFailed
			row.detail = locales.GitBranchBatchFailedDetail(gitMessage(o.Err))
		case o.RolledBack:
			row.status = branchRollbackRestored
			row.detail = locales.GitBranchBatchRolledBackDetail()
		case o.Skipped:
			row.status = branchRollbackSkipped
			row.detail = locales.GitBranchBatchSkippedDetail()
		default:
			row.status = branchRollbackOK
		}
		items[i] = row
	}
	return &branchRollbackReport{
		kind:   kind,
		branch: branch,
		title:  title,
		items:  items,
	}
}

func (w *Workbench) finishBranchBatch(kind branchBatchKind, name string, checkout bool, singleRS *repoState, singleGen uint64, targets []branchBatchTarget, result gitmulti.BatchResult) {
	report := &branchBatchReport{
		kind:     kind,
		branch:   name,
		checkout: checkout,
		result:   result,
	}
	w.branches.lastBatch = report

	if result.Precheck != nil {
		report.precheck = buildBranchPrecheckReport(kind, name, checkout, result.Precheck)
		w.openBranchPrecheckDialog(report.precheck, singleRS, singleGen)
		return
	}

	if result.Err() == nil {
		count := len(result.Repos)
		switch kind {
		case branchBatchCheckout:
			w.toast(locales.GitBranchBatchCheckoutDone(count, name))
		case branchBatchCreate:
			if checkout {
				w.toast(locales.GitBranchBatchCreateCheckoutDone(count, name))
			} else {
				w.toast(locales.GitBranchBatchCreateDone(count, name))
			}
		case branchBatchMerge:
			w.toast(locales.GitBranchBatchMergeDone(count, name))
		}
		return
	}

	if kind == branchBatchMerge {
		var firstConflictRS *repoState
		var firstConflictGen uint64
		for i, o := range result.Repos {
			if o.Err == nil || errors.Is(o.Err, context.Canceled) {
				continue
			}
			if errors.Is(o.Err, gitx.ErrConflicts) {
				report.conflicts = append(report.conflicts, o.Target.Name)
				if firstConflictRS == nil && i < len(targets) {
					firstConflictRS = targets[i].rs
					firstConflictGen = targets[i].gen
				}
				continue
			}
			report.mergeFails = append(report.mergeFails, o.Target.Name)
			w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(o.Target.Name, "merge", gitMessage(o.Err)))
		}
		if len(report.conflicts) > 0 {
			msg := locales.GitBranchBatchMergeConflicts(joinGitNames(report.conflicts))
			if firstConflictRS != nil {
				rs, gen := firstConflictRS, firstConflictGen
				w.toastAction(msg, locales.GitViewConflicts(), func() {
					if w.git.repoValid(rs, gen) {
						w.openGitConflictsFor(rs, nil)
					}
				})
			} else {
				w.toast(msg)
			}
		} else if len(report.mergeFails) > 0 {
			w.toast(locales.GitBranchBatchMergeFailed(joinGitNames(report.mergeFails)))
		}
		return
	}

	cmd := "checkout"
	if kind == branchBatchCreate {
		cmd = "branch"
	}
	hasNonCancel := false
	for _, o := range result.Repos {
		if o.Err != nil && !errors.Is(o.Err, context.Canceled) {
			hasNonCancel = true
			w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(o.Target.Name, cmd, gitMessage(o.Err)))
		}
		if o.RollbackErr != nil {
			hasNonCancel = true
			w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(o.Target.Name, cmd+" rollback", gitMessage(o.RollbackErr)))
		}
	}
	if !hasNonCancel {
		return
	}
	report.rollback = buildBranchRollbackReport(kind, name, result)
	w.openBranchRollbackDialog(report.rollback)
}

func (w *Workbench) openBranchPrecheckDialog(report *branchPrecheckReport, singleRS *repoState, singleGen uint64) {
	if report == nil {
		return
	}
	d := &formDialog{
		id:          "branch-batch-precheck-dialog",
		title:       report.title,
		cancelLabel: locales.ActionClose(),
	}
	if singleRS != nil {
		d.primary = locales.GitBranchBatchRunCurrentOnly()
		d.focusPrimary = true
		d.available = func() bool {
			return w.git.repoValid(singleRS, singleGen) && singleRS.repo != nil && !singleRS.writeBlocked()
		}
		d.submit = func() {
			w.form = nil
			if w.git.repoValid(singleRS, singleGen) {
				w.runSingleBranchFallback(singleRS, report.kind, report.branch, report.checkout)
			}
		}
	}
	d.body = func(c *ui.Context, p *theme.Palette, _ *formDialog) {
		ui.Text(c, locales.GitBranchBatchPrecheckHint()).FontSize(theme.FontUI).TextColor(p.Text2)
		ui.Scroll(c.Key("branch-precheck-list")).MaxHeight(theme.DialogListMax).
			Padding(theme.Space8).Gap(theme.Space6).AlignItems(ui.Stretch).
			Background(p.Base).Radius(theme.RadiusM).Border(theme.Hairline, p.Line).Children(func() {
			for i, item := range report.items {
				ui.Column(c.Key(i)).AlignItems(ui.Stretch).Gap(theme.Space2).
					Padding(theme.Space6, theme.Space8).Radius(theme.RadiusS).
					Background(p.Elev).Border(theme.Hairline, p.Line).Children(func() {
					ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
						ui.Text(c, item.repoName).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).
							TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1)
					})
					ui.Text(c, item.reason).FontSize(theme.FontSmall).TextColor(p.Text2).MinWidth(0)
				})
			}
		})
	}
	w.showForm(d)
}

func (w *Workbench) openBranchRollbackDialog(report *branchRollbackReport) {
	if report == nil {
		return
	}
	d := &formDialog{
		id:          "branch-batch-rollback-dialog",
		title:       report.title,
		cancelLabel: locales.ActionClose(),
	}
	d.body = func(c *ui.Context, p *theme.Palette, _ *formDialog) {
		ui.Scroll(c.Key("branch-rollback-list")).MaxHeight(theme.DialogListMax).
			Padding(theme.Space8).Gap(theme.Space6).AlignItems(ui.Stretch).
			Background(p.Base).Radius(theme.RadiusM).Border(theme.Hairline, p.Line).Children(func() {
			for i, item := range report.items {
				bg, border, icon, iconColor, detailColor := p.Elev, p.Line, icons.Info, p.Text3, p.Text2
				switch item.status {
				case branchRollbackRestoreFailed:
					bg, border, icon, iconColor, detailColor = p.ErrSoft, p.Deleted, icons.Error, p.Deleted, p.Deleted
				case branchRollbackFailed:
					icon, iconColor, detailColor = icons.Error, p.Deleted, p.Deleted
				case branchRollbackRestored:
					icon, iconColor = icons.Discard, p.Warning
				case branchRollbackOK:
					icon, iconColor = icons.Check, p.Added
				}
				ui.Column(c.Key(i)).AlignItems(ui.Stretch).Gap(theme.Space2).
					Padding(theme.Space6, theme.Space8).Radius(theme.RadiusS).
					Background(bg).Border(theme.Hairline, border).Children(func() {
					ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icon).FontSize(theme.IconSmall).TextColor(iconColor).Shrink(0)
						ui.Text(c, item.repoName).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).
							TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1)
						ui.Spacer(c)
						ui.Text(c, locales.GitBranchBatchFinalState(item.final)).FontSize(theme.FontCaption).
							TextColor(p.Text2).SingleLine().Shrink(0)
					})
					if item.detail != "" {
						ui.Text(c, item.detail).FontSize(theme.FontSmall).TextColor(detailColor).MinWidth(0)
					}
				})
			}
		})
	}
	w.showForm(d)
}

func matchRemoteShortName(refs []string, name string) (string, bool) {
	var exact, suffix string
	exactCount, suffixCount := 0, 0
	for _, ref := range refs {
		if _, short, ok := strings.Cut(ref, "/"); ok && short == name {
			exact = ref
			exactCount++
		}
		if strings.HasSuffix(ref, "/"+name) {
			suffix = ref
			suffixCount++
		}
	}
	if exactCount == 1 {
		return exact, true
	}
	if suffixCount == 1 {
		return suffix, true
	}
	return "", false
}

func (w *Workbench) singleCheckoutTargetFor(rs *repoState, name string) gitx.CheckoutTarget {
	target := gitx.CheckoutTarget{Branch: name}
	if rs == nil || rs.repo == nil {
		return target
	}
	for _, rb := range w.branches.commonRepos {
		if rb.Target.Repo != rs.repo || rb.Err != nil {
			continue
		}
		var remoteRefs []string
		for _, br := range rb.Branches {
			if !br.Remote && br.Name == name {
				return target
			}
			if br.Remote {
				remoteRefs = append(remoteRefs, br.Name)
			}
		}
		if matched, ok := matchRemoteShortName(remoteRefs, name); ok {
			target.RemoteBranch = "refs/remotes/" + matched
		}
		break
	}
	return target
}

func (w *Workbench) runSingleBranchFallback(rs *repoState, kind branchBatchKind, name string, checkout bool) {
	if rs == nil || rs.repo == nil {
		return
	}
	switch kind {
	case branchBatchCheckout:
		w.checkoutBranchFor(rs, w.singleCheckoutTargetFor(rs, name), "", false)
	case branchBatchCreate:
		if checkout && !rs.integrationBlocked() {
			w.checkoutBranchFor(rs, gitx.CheckoutTarget{Branch: name}, "", true)
			return
		}
		gen := rs.gen
		w.startGitMutationFor(rs, "branch", false, func(ctx context.Context, repo *gitx.Repo) error {
			return repo.CreateBranch(ctx, name, "", false)
		}, func(err error) {
			if !w.git.repoValid(rs, gen) {
				return
			}
			if err != nil {
				w.gitFailed(err, "branch")
				return
			}
			w.toast(locales.GitBranchCreated(name))
		})
	case branchBatchMerge:
		w.mergeGitRefFor(rs, name, gitx.MergeOptions{})
	}
}

func (w *Workbench) mergeRefForCommonBranch(it branchItem) string {
	name := it.name()
	if !it.branch.Remote {
		return name
	}
	if matched, ok := matchRemoteShortName(w.branches.common.Remote, name); ok {
		return matched
	}
	return name
}

func (w *Workbench) compareRefForRepo(rs *repoState, name string) string {
	if rs != nil && rs.repo != nil {
		for _, rb := range w.branches.commonRepos {
			if rb.Target.Repo != rs.repo || rb.Err != nil {
				continue
			}
			var remoteRefs []string
			for _, br := range rb.Branches {
				if !br.Remote && br.Name == name {
					return "refs/heads/" + name
				}
				if br.Remote {
					remoteRefs = append(remoteRefs, br.Name)
				}
			}
			if matched, ok := matchRemoteShortName(remoteRefs, name); ok {
				return "refs/remotes/" + matched
			}
		}
	}
	return name
}

func (w *Workbench) openBranchFormAll() {
	syncRepos := w.git.syncBranchRepos()
	if len(syncRepos) < 2 {
		w.openBranchFormFor(w.branchRepo(), "", "")
		return
	}
	if blocked, reason := branchSyncBlockedReason(syncRepos); blocked {
		if reason != "" {
			w.toast(reason)
		}
		return
	}
	checkRepo := syncRepos[0].repo
	checkRS := syncRepos[0]
	checkGen := checkRS.gen
	checkCtx := checkRS.ctx
	if checkCtx == nil {
		checkCtx = w.trust.ctx
	}
	if checkCtx == nil {
		checkCtx = context.Background()
	}

	var n refFormName
	checkout := true
	d := &formDialog{
		id:       "new-branch-all-dialog",
		title:    locales.GitBranchNewTitle(),
		primary:  locales.GitCreateRef(),
		disabled: true,
	}
	d.rules = []formRule{{&n.value, n.validation}}
	d.available = func() bool {
		repos := w.git.syncBranchRepos()
		if len(repos) < 2 {
			return false
		}
		blocked, _ := branchSyncBlockedReason(repos)
		return !blocked
	}
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		d.field(c, p, "branch-name", locales.GitBranchName(), &n.value, true)
		trimmed := strings.TrimSpace(n.value)
		if trimmed != n.checked {
			n.checked, n.err = trimmed, ""
			d.err, d.disabled = "", true
			d.generation++
			seq := d.generation
			if trimmed != "" && checkRepo != nil {
				go func() {
					valid := checkRepo.ValidRefName(checkCtx, trimmed)
					w.update(func() {
						if w.form != d || !d.open || d.generation != seq || !w.git.repoValid(checkRS, checkGen) {
							return
						}
						if !valid {
							n.err = locales.GitRefInvalid()
							d.disabled = true
							return
						}
						n.err = ""
						d.disabled = false
					})
				}()
			}
		}
		d.check(c.Key("branch-checkout"), p, locales.GitBranchCheckoutNew(), &checkout, false)
	}
	d.submit = func() {
		name := strings.TrimSpace(n.value)
		w.form = nil
		w.createBranchAll(name, checkout)
	}
	w.showForm(d)
}
