package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitmulti"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func attachTestRepoState(w *Workbench, target gitx.DiscoveredRepo, repo *gitx.Repo) *repoState {
	w.git.init()
	rs := &repoState{
		target:  target,
		repo:    repo,
		gen:     w.git.allocGen(),
		ctx:     context.Background(),
		real:    target.Root,
		wsRoot:  filepath.Dir(target.Root),
		sub:     ".",
		repoRel: target.Rel,
		pending: map[string]bool{},
	}
	w.git.repos[rs.key()] = rs
	w.git.invalidateRepoForCache()
	return rs
}

func TestGitBranchSyncScope(t *testing.T) {
	ws := filepath.FromSlash("/ws")
	parent := gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: ws, Rel: ".", Initialized: true}
	nested := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: filepath.Join(ws, "lib"), Rel: "lib", Parent: ws, Initialized: true}
	sub := gitx.DiscoveredRepo{Kind: gitx.RepoSubmodule, Root: filepath.Join(ws, "deps", "ui"), Rel: "deps/ui", Parent: ws, Name: "ui", Initialized: true}

	t.Run("submodules excluded and single participating repo is not sync mode", func(t *testing.T) {
		w := newTestWorkbench(t, "")
		w.set.GitSyncBranchOperations = true
		rsParent := attachTestRepoState(w, parent, &gitx.Repo{})
		rsSub := attachTestRepoState(w, sub, &gitx.Repo{})
		w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{parent, sub}}
		w.activateRepoState(rsParent)

		syncRepos := w.git.syncBranchRepos()
		if len(syncRepos) != 1 || syncRepos[0] != rsParent {
			t.Fatalf("syncBranchRepos = %v; want only parent %v (submodule %v excluded)", syncRepos, rsParent, rsSub)
		}
		if w.isBranchSyncMode() {
			t.Fatal("isBranchSyncMode() = true with only 1 non-submodule repo; want false")
		}
		if !w.hasMultiRepoBranchPicker() {
			t.Fatal("hasMultiRepoBranchPicker() = false with parent + submodule; want true")
		}
	})

	t.Run("two non-submodule repos enable sync mode and exclude submodule", func(t *testing.T) {
		w := newTestWorkbench(t, "")
		w.set.GitSyncBranchOperations = true
		rsParent := attachTestRepoState(w, parent, &gitx.Repo{})
		rsNested := attachTestRepoState(w, nested, &gitx.Repo{})
		rsSub := attachTestRepoState(w, sub, &gitx.Repo{})
		w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{parent, nested, sub}}
		w.activateRepoState(rsParent)

		syncRepos := w.git.syncBranchRepos()
		if !slices.Equal(syncRepos, []*repoState{rsParent, rsNested}) {
			t.Fatalf("syncBranchRepos = %v; want [%v %v] (excluding %v)", syncRepos, rsParent, rsNested, rsSub)
		}
		if !w.isBranchSyncMode() {
			t.Fatal("isBranchSyncMode() = false; want true")
		}

		// Setting disabled turns off sync mode even with 2 participating repos.
		w.set.GitSyncBranchOperations = false
		if w.isBranchSyncMode() {
			t.Fatal("isBranchSyncMode() = true when GitSyncBranchOperations is false; want false")
		}

		// Closing one participating repo drops sync mode back to false.
		w.set.GitSyncBranchOperations = true
		rsNested.closed = true
		if w.isBranchSyncMode() {
			t.Fatal("isBranchSyncMode() = true when only 1 participating repo remains open; want false")
		}
	})
}

func TestGitBranchSyncPickerData(t *testing.T) {
	ws := filepath.FromSlash("/ws")
	tA := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: filepath.Join(ws, "app"), Rel: "app", Initialized: true}
	tB := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: filepath.Join(ws, "lib"), Rel: "lib", Initialized: true}
	tSub := gitx.DiscoveredRepo{Kind: gitx.RepoSubmodule, Root: filepath.Join(ws, "app", "ui"), Rel: "app/ui", Parent: tA.Root, Name: "ui", Initialized: true}

	w := newTestWorkbench(t, "")
	w.set.GitSyncBranchOperations = true
	rsA := attachTestRepoState(w, tA, nil)
	rsB := attachTestRepoState(w, tB, nil)
	rsSub := attachTestRepoState(w, tSub, nil)
	w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{tA, tB, tSub}}
	w.activateRepoState(rsA)

	// Open picker in sync mode -> defaults to All Repositories view, origin bound to rsA.
	w.toggleBranchesFor(rsA)
	if !w.branches.open || w.branches.view != branchViewAll {
		t.Fatalf("sync mode open: open=%v view=%v; want true, branchViewAll", w.branches.open, w.branches.view)
	}
	if w.branchRepo() != rsA {
		t.Fatalf("initial branchRepo = %v; want rsA", w.branchRepo())
	}

	// Populate CommonBranches where Checkoutable contains both local-common and remote-checkoutable branches.
	common := gitmulti.CommonBranches{
		Local:        []string{"main", "develop"},
		Remote:       []string{"origin/release"},
		Checkoutable: []string{"main", "develop", "release", "topic"},
		Current:      "main",
		Diverged:     false,
	}
	w.branches.applyCommonBranches(nil, common)

	items := w.branches.activeBranchItems()
	var names []string
	var localNames, remoteNames []string
	for _, it := range items {
		if it.header != "" {
			continue
		}
		names = append(names, it.name())
		if it.branch.Remote {
			remoteNames = append(remoteNames, it.name())
		} else {
			localNames = append(localNames, it.name())
		}
	}
	if !slices.Equal(names, common.Checkoutable) {
		t.Fatalf("all-repos branch names = %v; want Checkoutable %v", names, common.Checkoutable)
	}
	if !slices.Equal(localNames, []string{"main", "develop"}) || !slices.Equal(remoteNames, []string{"release", "topic"}) {
		t.Fatalf("grouped branches local=%v remote=%v", localNames, remoteNames)
	}

	// Search filtering filters common branches.
	w.branches.text = "rel"
	filtered := w.branches.activeBranchItems()
	var filteredNames []string
	for _, it := range filtered {
		if it.header == "" {
			filteredNames = append(filteredNames, it.name())
		}
	}
	if !slices.Equal(filteredNames, []string{"release"}) {
		t.Fatalf("filtered common branches for 'rel' = %v; want [release]", filteredNames)
	}
	w.branches.text = ""

	// The shared branch menu shows the concrete merge and comparison operands.
	rsA.status, rsB.status = gitx.Status{Branch: "main"}, gitx.Status{Branch: "main"}
	subEntries := w.branchSubmenuEntries(branchItem{branch: gitx.Branch{Name: "develop"}, common: true})
	var subLabels []string
	for _, e := range subEntries {
		subLabels = append(subLabels, e.Label)
	}
	wantSub := []string{locales.GitCheckout(), locales.GitBranchMergeCurrent("develop", "main"), locales.GitBranchCompareRefs("main", "develop")}
	if !slices.Equal(subLabels, wantSub) {
		t.Fatalf("common branch submenu = %v; want %v", subLabels, wantSub)
	}

	// Blocked reason reports which participating repo is busy or has an active operation.
	rsA.repo, rsB.repo = &gitx.Repo{}, &gitx.Repo{}
	rsB.busy = true
	if blocked, reason := branchSyncBlockedReason(w.git.syncBranchRepos()); !blocked || !strings.Contains(reason, "lib") {
		t.Fatalf("busy blocked = (%v, %q); want blocked mentioning lib", blocked, reason)
	}
	rsB.busy = false
	rsA.status.Operation = gitx.Operation{Kind: gitx.OpMerge}
	if blocked, reason := branchSyncBlockedReason(w.git.syncBranchRepos()); !blocked || !strings.Contains(reason, "app") {
		t.Fatalf("operation blocked = (%v, %q); want blocked mentioning app", blocked, reason)
	}
	rsA.status.Operation = gitx.Operation{}
	rsA.repo, rsB.repo = nil, nil

	// Enter single-repo view for rsB -> branchRepo becomes rsB.
	w.enterBranchRepo(rsB)
	if w.branches.view != branchViewRepo || w.branchRepo() != rsB {
		t.Fatalf("after enterBranchRepo(rsB): view=%v repo=%v; want branchViewRepo, rsB", w.branches.view, w.branchRepo())
	}

	// Return to All Repositories view -> view returns to branchViewAll and branchRepo restores origin rsA.
	w.leaveBranchRepo()
	if w.branches.view != branchViewAll || w.branchRepo() != rsA {
		t.Fatalf("after leaveBranchRepo(): view=%v repo=%v; want branchViewAll, rsA", w.branches.view, w.branchRepo())
	}

	// Submodule can also be entered directly from the top Repositories section and exited cleanly.
	w.enterBranchRepo(rsSub)
	if w.branches.view != branchViewRepo || w.branchRepo() != rsSub {
		t.Fatalf("after enterBranchRepo(rsSub): view=%v repo=%v; want branchViewRepo, rsSub", w.branches.view, w.branchRepo())
	}
	w.leaveBranchRepo()
	if w.branches.view != branchViewAll || w.branchRepo() != rsA {
		t.Fatalf("after leaveBranchRepo() from submodule: view=%v repo=%v; want branchViewAll, rsA", w.branches.view, w.branchRepo())
	}

	// Non-sync multi-repo mode opens directly into single-repo view for rsB and switches to repo list on demand.
	w.branches.open = false
	w.set.GitSyncBranchOperations = false
	w.toggleBranchesFor(rsB)
	if w.branches.view != branchViewRepo || w.branchRepo() != rsB {
		t.Fatalf("non-sync open: view=%v repo=%v; want branchViewRepo, rsB", w.branches.view, w.branchRepo())
	}
	w.openBranchReposView()
	if w.branches.view != branchViewRepos {
		t.Fatalf("after openBranchReposView: view=%v; want branchViewRepos", w.branches.view)
	}
	w.enterBranchRepo(rsA)
	if w.branches.view != branchViewRepo || w.branchRepo() != rsA {
		t.Fatalf("after choosing rsA in non-sync mode: view=%v repo=%v; want branchViewRepo, rsA", w.branches.view, w.branchRepo())
	}
}

func TestGitBranchSyncDivergence(t *testing.T) {
	ws := filepath.FromSlash("/ws")
	tA := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: filepath.Join(ws, "app"), Rel: "app", Initialized: true}
	tB := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: filepath.Join(ws, "lib"), Rel: "lib", Initialized: true}
	tSub := gitx.DiscoveredRepo{Kind: gitx.RepoSubmodule, Root: filepath.Join(ws, "app", "ui"), Rel: "app/ui", Parent: tA.Root, Name: "ui", Initialized: true}

	w := newTestWorkbench(t, "")
	w.set.GitSyncBranchOperations = true
	rsA := attachTestRepoState(w, tA, &gitx.Repo{})
	rsB := attachTestRepoState(w, tB, &gitx.Repo{})
	rsSub := attachTestRepoState(w, tSub, &gitx.Repo{})
	w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{tA, tB, tSub}}
	w.activateRepoState(rsA)

	// Both participating repos on main; submodule on a different branch must NOT mark diverged.
	rsA.loaded, rsA.status = true, gitx.Status{Branch: "main", Head: "1111111"}
	rsB.loaded, rsB.status = true, gitx.Status{Branch: "main", Head: "2222222"}
	rsSub.loaded, rsSub.status = true, gitx.Status{Branch: "sub-branch", Head: "3333333"}
	w.recomputeBranchSync()

	if w.git.branchSync.diverged {
		t.Fatalf("same branches reported diverged: %+v", w.git.branchSync)
	}
	if w.git.branchSync.current != "main" {
		t.Fatalf("current = %q; want main", w.git.branchSync.current)
	}

	// Participating repos on different branches -> diverged with per-repo tooltip data.
	rsB.status = gitx.Status{Branch: "feature-x", Head: "4444444"}
	w.recomputeBranchSync()
	if !w.git.branchSync.diverged {
		t.Fatalf("different branches not marked diverged: %+v", w.git.branchSync)
	}
	wantTip := locales.GitBranchDivergedItem("app", "main") + " · " + locales.GitBranchDivergedItem("lib", "feature-x")
	if w.git.branchSync.tooltip != wantTip {
		t.Fatalf("tooltip = %q; want %q", w.git.branchSync.tooltip, wantTip)
	}
	if len(w.git.branchSync.entries) != 2 || w.git.branchSync.entries[0] != (repoBranchEntry{"app", "main"}) || w.git.branchSync.entries[1] != (repoBranchEntry{"lib", "feature-x"}) {
		t.Fatalf("entries = %+v; want app:main, lib:feature-x", w.git.branchSync.entries)
	}

	w.branches.common.Remote = []string{"origin/topic"}
	w.branches.commonRepos = []gitmulti.RepoBranches{{
		Target: gitmulti.Target{Repo: rsA.repo}, Branches: []gitx.Branch{{Name: "fork/topic", Remote: true}},
	}}
	entries := w.branchSubmenuEntries(branchItem{common: true, branch: gitx.Branch{Name: "topic", Remote: true}})
	wantMerge := locales.GitBranchMergeCurrent("origin/topic", joinGitNames([]string{"main", "feature-x"}))
	if entries[1].Label != wantMerge || !strings.Contains(entries[1].Tooltip, locales.GitBranchDivergedItem("lib", "feature-x")) ||
		strings.Contains(entries[1].Tooltip, "sub-branch") {
		t.Fatalf("shared merge does not match participating repositories: %+v", entries[1])
	}
	if entries[2].Label != locales.GitBranchCompareRefs("main", "fork/topic") || !strings.Contains(entries[2].Tooltip, "app") {
		t.Fatalf("comparison must use only the panel repository and its resolved remote: %+v", entries[2])
	}

	// Sync disabled clears divergence indicator.
	w.set.GitSyncBranchOperations = false
	w.recomputeBranchSync()
	if w.git.branchSync.diverged || w.git.branchSync.tooltip != "" {
		t.Fatalf("sync disabled retained divergence: %+v", w.git.branchSync)
	}
}

func TestGitBranchSyncBatchCheckout(t *testing.T) {
	w := newTestWorkbench(t, "")
	updates := make(chan func(), 128)
	w.updateFn = func(fn func()) { updates <- fn }
	w.trust.ctx = context.Background()
	w.set.GitSyncBranchOperations = true

	wsDir := t.TempDir()
	if realWS, err := filepath.EvalSymlinks(wsDir); err == nil {
		wsDir = realWS
	}
	dirA := filepath.Join(wsDir, "app")
	dirB := filepath.Join(wsDir, "lib")
	repoA, rootA, gitA := initTempGitAt(t, dirA, map[string]string{"a.txt": "base-a\n"})
	repoB, rootB, gitB := initTempGitAt(t, dirB, map[string]string{"b.txt": "base-b\n"})
	gitA("branch", "-M", "main")
	gitB("branch", "-M", "main")
	gitA("branch", "feature-x")
	gitB("branch", "feature-x")

	tA := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: rootA, Rel: "app", Initialized: true}
	tB := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: rootB, Rel: "lib", Initialized: true}
	rsA := w.openRepoState(tA, repoA, wsDir, rootA, ".", "app")
	rsB := w.openRepoState(tB, repoB, wsDir, rootB, ".", "lib")
	t.Cleanup(func() { w.closeAllRepos() })

	w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{tA, tB}}
	w.activateRepoState(rsA)
	w.applyStatus(rsA, statusResult{seq: 1, st: gitx.Status{Branch: "main", Head: "1111"}})
	w.applyStatus(rsB, statusResult{seq: 1, st: gitx.Status{Branch: "main", Head: "2222"}})

	// 1. Successful batch checkout switches both repos and sets/restores busy.
	w.toasts = nil
	w.branches.lastBatch = nil
	w.checkoutBranchAll("feature-x")
	if !rsA.busy || !rsB.busy {
		t.Fatalf("during batch checkout busy = (rsA=%v, rsB=%v); want both true", rsA.busy, rsB.busy)
	}
	waitUpdateUntil(t, updates, func() bool {
		return !rsA.busy && !rsB.busy && w.branches.lastBatch != nil
	}, "batch checkout completion")

	if rsA.status.Branch != "feature-x" || rsB.status.Branch != "feature-x" {
		t.Fatalf("after checkout branches = (app=%q, lib=%q); want both feature-x", rsA.status.Branch, rsB.status.Branch)
	}
	stA, err := repoA.Status(context.Background())
	if err != nil || stA.Branch != "feature-x" {
		t.Fatalf("git repoA status = (%+v, %v); want feature-x", stA, err)
	}
	stB, err := repoB.Status(context.Background())
	if err != nil || stB.Branch != "feature-x" {
		t.Fatalf("git repoB status = (%+v, %v); want feature-x", stB, err)
	}
	if len(w.toasts) == 0 || w.toasts[len(w.toasts)-1].Title != locales.GitBranchBatchCheckoutDone(2, "feature-x") {
		t.Fatalf("success toasts = %+v; want %q", w.toasts, locales.GitBranchBatchCheckoutDone(2, "feature-x"))
	}

	// 2. Precheck failure (dirty tracked file in lib) leaves both repos unchanged and populates precheck report.
	if err := os.WriteFile(filepath.Join(rootB, "b.txt"), []byte("modified-b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.form = nil
	w.branches.lastBatch = nil
	w.checkoutBranchAll("main")
	if !rsA.busy || !rsB.busy {
		t.Fatalf("during precheck-failing checkout busy = (rsA=%v, rsB=%v); want both true", rsA.busy, rsB.busy)
	}
	waitUpdateUntil(t, updates, func() bool {
		return !rsA.busy && !rsB.busy && w.branches.lastBatch != nil
	}, "batch checkout precheck failure")

	// Neither repository switched branch.
	stA, err = repoA.Status(context.Background())
	if err != nil || stA.Branch != "feature-x" {
		t.Fatalf("after precheck failure repoA = (%q, %v); want feature-x", stA.Branch, err)
	}
	stB, err = repoB.Status(context.Background())
	if err != nil || stB.Branch != "feature-x" {
		t.Fatalf("after precheck failure repoB = (%q, %v); want feature-x", stB.Branch, err)
	}
	pre := w.branches.lastBatch.precheck
	if pre == nil || len(pre.items) != 1 {
		t.Fatalf("precheck report = %+v; want 1 dirty problem", pre)
	}
	if pre.items[0].repoName != "lib" || pre.items[0].kind != gitmulti.ProblemDirty || !slices.Equal(pre.items[0].paths, []string{"b.txt"}) {
		t.Fatalf("precheck item = %+v; want lib dirty [b.txt]", pre.items[0])
	}
	if !strings.Contains(pre.items[0].reason, "b.txt") {
		t.Fatalf("precheck reason = %q; want to include b.txt", pre.items[0].reason)
	}
	if w.form == nil || w.form.id != "branch-batch-precheck-dialog" || w.form.primary != locales.GitBranchBatchRunCurrentOnly() {
		t.Fatalf("precheck dialog = %+v; want branch-batch-precheck-dialog with run-current-only action", w.form)
	}
}

func TestGitBranchSyncBatchReportsAndMerge(t *testing.T) {
	t.Run("precheck problem formatting covers all problem kinds", func(t *testing.T) {
		pre := &gitmulti.PrecheckError{Problems: []gitmulti.Problem{
			{Target: gitmulti.Target{Name: "r1"}, Kind: gitmulti.ProblemDirty, Paths: []string{"a.go", "b.go", "c.go", "d.go", "e.go"}},
			{Target: gitmulti.Target{Name: "r2"}, Kind: gitmulti.ProblemOperation},
			{Target: gitmulti.Target{Name: "r3"}, Kind: gitmulti.ProblemMissingBranch},
			{Target: gitmulti.Target{Name: "r4"}, Kind: gitmulti.ProblemBranchExists},
			{Target: gitmulti.Target{Name: "r5"}, Kind: gitmulti.ProblemError, Err: errors.New("boom")},
		}}
		rep := buildBranchPrecheckReport(branchBatchCheckout, "main", true, pre)
		if len(rep.items) != 5 {
			t.Fatalf("len(items) = %d; want 5", len(rep.items))
		}
		if !strings.Contains(rep.items[0].reason, "a.go") || !strings.Contains(rep.items[0].reason, "c.go") || strings.Contains(rep.items[0].reason, "d.go") {
			t.Fatalf("dirty reason = %q; want first 3 paths plus remainder count", rep.items[0].reason)
		}
		if rep.items[1].reason != locales.GitBranchPrecheckOperation() {
			t.Fatalf("operation reason = %q", rep.items[1].reason)
		}
		if rep.items[2].reason != locales.GitBranchPrecheckMissingBranch() {
			t.Fatalf("missing reason = %q", rep.items[2].reason)
		}
		if rep.items[3].reason != locales.GitBranchPrecheckBranchExists() {
			t.Fatalf("exists reason = %q", rep.items[3].reason)
		}
		if !strings.Contains(rep.items[4].reason, "boom") {
			t.Fatalf("error reason = %q", rep.items[4].reason)
		}
	})

	t.Run("rollback report includes failed, rolled back, rollback failed, skipped, and Final", func(t *testing.T) {
		res := gitmulti.BatchResult{Repos: []gitmulti.RepoOutcome{
			{Result: gitmulti.Result{Target: gitmulti.Target{Name: "app"}}, RolledBack: true, Final: "main"},
			{Result: gitmulti.Result{Target: gitmulti.Target{Name: "core"}}, RollbackErr: errors.New("lock held"), Final: "feature-x"},
			{Result: gitmulti.Result{Target: gitmulti.Target{Name: "lib"}, Err: errors.New("checkout error")}, Final: "main"},
			{Result: gitmulti.Result{Target: gitmulti.Target{Name: "docs"}, Skipped: true}, Final: "main"},
		}}
		rep := buildBranchRollbackReport(branchBatchCheckout, "feature-x", res)
		if len(rep.items) != 4 {
			t.Fatalf("len(items) = %d; want 4", len(rep.items))
		}
		if rep.items[0].status != branchRollbackRestored || rep.items[0].final != "main" {
			t.Fatalf("item[0] = %+v; want restored on main", rep.items[0])
		}
		if rep.items[1].status != branchRollbackRestoreFailed || rep.items[1].final != "feature-x" || !strings.Contains(rep.items[1].detail, "lock held") {
			t.Fatalf("item[1] = %+v; want restoreFailed on feature-x", rep.items[1])
		}
		if rep.items[2].status != branchRollbackFailed || !strings.Contains(rep.items[2].detail, "checkout error") {
			t.Fatalf("item[2] = %+v; want failed", rep.items[2])
		}
		if rep.items[3].status != branchRollbackSkipped || rep.items[3].final != "main" {
			t.Fatalf("item[3] = %+v; want skipped on main", rep.items[3])
		}
	})

	t.Run("merge conflicts toast conflicting repos and log other errors to git output", func(t *testing.T) {
		w := newTestWorkbench(t, "")
		res := gitmulti.BatchResult{Repos: []gitmulti.RepoOutcome{
			{Result: gitmulti.Result{Target: gitmulti.Target{Name: "app"}, Err: gitx.ErrConflicts}},
			{Result: gitmulti.Result{Target: gitmulti.Target{Name: "lib"}, Err: gitx.ErrConflicts}},
			{Result: gitmulti.Result{Target: gitmulti.Target{Name: "ops"}, Err: errors.New("fatal: merge error")}},
		}}
		w.finishBranchBatch(branchBatchMerge, "main", true, nil, 0, nil, res)
		wantToast := locales.GitBranchBatchMergeConflicts(joinGitNames([]string{"app", "lib"}))
		if len(w.toasts) != 1 || w.toasts[0].Title != wantToast {
			t.Fatalf("merge conflict toasts = %+v; want %q", w.toasts, wantToast)
		}
		logs := w.output.lines(outputGit)
		if len(logs) != 1 || !logs[0].err || !strings.Contains(logs[0].text, "ops") {
			t.Fatalf("merge error logs = %+v; want error log for ops", logs)
		}
	})
}

func TestGitBranchSyncSubmodulePointerAlignment(t *testing.T) {
	before := []gitx.Submodule{
		{Path: "deps/a", Recorded: "1111111", Checked: "1111111", Status: gitx.SubmoduleCurrent},
		{Path: "deps/b", Recorded: "2222222", Checked: "2222222", Status: gitx.SubmoduleCurrent},
	}
	moved := []gitx.Submodule{
		{Path: "deps/a", Recorded: "3333333", Checked: "1111111", Status: gitx.SubmoduleOutOfDate},
		{Path: "deps/b", Recorded: "2222222", Checked: "2222222", Status: gitx.SubmoduleCurrent},
	}

	setup := func(t *testing.T, mode string) (*Workbench, *repoState, *[]gitx.SubmoduleUpdateOptions) {
		t.Helper()
		w := newTestWorkbench(t, "")
		w.set.GitSubmoduleUpdate = mode
		var scheduled []gitx.SubmoduleUpdateOptions
		w.git.submoduleUpdateHook = func(_ *repoState, opts gitx.SubmoduleUpdateOptions) {
			scheduled = append(scheduled, opts)
		}
		rs := attachTestRepoState(w, gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: filepath.FromSlash("/ws"), Rel: ".", Initialized: true}, nil)
		w.activateRepoState(rs)
		rs.status.Head = "head-1"
		rs.loaded = true
		return w, rs, &scheduled
	}

	t.Run("first read never triggers alignment", func(t *testing.T) {
		w, rs, scheduled := setup(t, "always")
		w.applySubmodulesFor(rs, rs.gen, rs.submodulesGen, moved, nil)
		if len(*scheduled) != 0 || len(w.toasts) != 0 {
			t.Fatalf("first read triggered alignment: scheduled=%+v toasts=%+v", *scheduled, w.toasts)
		}
	})

	t.Run("unchanged HEAD never triggers alignment", func(t *testing.T) {
		w, rs, scheduled := setup(t, "always")
		w.applySubmodulesFor(rs, rs.gen, rs.submodulesGen, before, nil)
		// HEAD stays head-1 even though submodule list changes.
		w.applySubmodulesFor(rs, rs.gen, rs.submodulesGen, moved, nil)
		if len(*scheduled) != 0 || len(w.toasts) != 0 {
			t.Fatalf("unchanged HEAD triggered alignment: scheduled=%+v toasts=%+v", *scheduled, w.toasts)
		}
	})

	t.Run("HEAD change with always schedules submodule update", func(t *testing.T) {
		w, rs, scheduled := setup(t, "always")
		w.applySubmodulesFor(rs, rs.gen, rs.submodulesGen, before, nil)
		rs.status.Head = "head-2"
		w.applySubmodulesFor(rs, rs.gen, rs.submodulesGen, moved, nil)
		if len(*scheduled) != 1 {
			t.Fatalf("always scheduled %d updates; want 1", len(*scheduled))
		}
		got := (*scheduled)[0]
		if !slices.Equal(got.Paths, []string{"deps/a"}) || !got.Init || !got.Recursive {
			t.Fatalf("scheduled opts = %+v; want Paths=[deps/a] Init=true Recursive=true", got)
		}
	})

	t.Run("HEAD change with prompt emits toastAction without auto-updating", func(t *testing.T) {
		w, rs, scheduled := setup(t, "prompt")
		w.applySubmodulesFor(rs, rs.gen, rs.submodulesGen, before, nil)
		rs.status.Head = "head-2"
		w.applySubmodulesFor(rs, rs.gen, rs.submodulesGen, moved, nil)
		if len(*scheduled) != 0 {
			t.Fatalf("prompt mode auto-scheduled update: %+v", *scheduled)
		}
		if len(w.toasts) != 1 || w.toasts[0].Title != locales.GitSubmodulePointerMoved(1) || w.toasts[0].Action != locales.GitSubmoduleUpdateAction() {
			t.Fatalf("prompt toasts = %+v; want pointer-moved toastAction", w.toasts)
		}
		// Clicking the toast action schedules the update for the moved paths.
		w.toasts[0].OnAction()
		if len(*scheduled) != 1 || !slices.Equal((*scheduled)[0].Paths, []string{"deps/a"}) {
			t.Fatalf("toast action scheduled = %+v; want [deps/a]", *scheduled)
		}
	})

	t.Run("HEAD change with never neither schedules nor prompts", func(t *testing.T) {
		w, rs, scheduled := setup(t, "never")
		w.applySubmodulesFor(rs, rs.gen, rs.submodulesGen, before, nil)
		rs.status.Head = "head-2"
		w.applySubmodulesFor(rs, rs.gen, rs.submodulesGen, moved, nil)
		if len(*scheduled) != 0 || len(w.toasts) != 0 {
			t.Fatalf("never mode triggered alignment: scheduled=%+v toasts=%+v", *scheduled, w.toasts)
		}
	})

	t.Run("excluded submodule paths are skipped", func(t *testing.T) {
		w, rs, scheduled := setup(t, "always")
		w.git.batchSubmoduleExcludes = map[*repoState][]string{rs: {"deps/a"}}
		w.applySubmodulesFor(rs, rs.gen, rs.submodulesGen, before, nil)
		rs.status.Head = "head-2"
		w.applySubmodulesFor(rs, rs.gen, rs.submodulesGen, moved, nil)
		if len(*scheduled) != 0 {
			t.Fatalf("excluded submodule triggered update: %+v", *scheduled)
		}
	})
}

func TestGitBranchSyncSubmoduleBannerAndDrift(t *testing.T) {
	t.Run("ahead offers stage pointer and never update submodules", func(t *testing.T) {
		mods := []gitx.Submodule{
			{Path: "libs/a", Status: gitx.SubmoduleOutOfDate, Recorded: "111", Checked: "222"},
		}
		specs := submoduleBannerSpecs(mods, map[string]gitmulti.Drift{"libs/a": gitmulti.DriftAhead})
		if len(specs) != 1 {
			t.Fatalf("len(specs) = %d; want 1", len(specs))
		}
		sp := specs[0]
		if sp.kind != submoduleBannerStage || sp.action != locales.GitSubmoduleStagePointer() || sp.allowAlways || sp.confirmDanger {
			t.Fatalf("ahead banner = %+v; want stage pointer without update/always/danger", sp)
		}
		if sp.message != locales.GitSubmoduleAheadHint(1) || !slices.Equal(sp.paths, []string{"libs/a"}) {
			t.Fatalf("ahead banner message/paths = (%q, %v)", sp.message, sp.paths)
		}
	})

	t.Run("behind and unknown match existing out-of-date update banner", func(t *testing.T) {
		mods := []gitx.Submodule{
			{Path: "libs/b", Status: gitx.SubmoduleOutOfDate, Recorded: "222", Checked: "111"},
			{Path: "libs/u", Status: gitx.SubmoduleOutOfDate, Recorded: "333", Checked: "111"},
		}
		specs := submoduleBannerSpecs(mods, map[string]gitmulti.Drift{
			"libs/b": gitmulti.DriftBehind,
			"libs/u": gitmulti.DriftUnknown,
		})
		if len(specs) != 1 {
			t.Fatalf("len(specs) = %d; want 1", len(specs))
		}
		sp := specs[0]
		if !sp.warning || sp.confirmDanger || sp.kind != submoduleBannerUpdate || sp.action != locales.GitSubmoduleUpdateAction() {
			t.Fatalf("behind/unknown banner = %+v", sp)
		}
		if sp.message != locales.GitSubmoduleOutOfDateHint(2) || !slices.Equal(sp.options.Paths, []string{"libs/b", "libs/u"}) || !sp.options.Recursive || sp.options.Init {
			t.Fatalf("behind/unknown options/message = (%q, %+v)", sp.message, sp.options)
		}
	})

	t.Run("diverged requires danger confirmation with explanation", func(t *testing.T) {
		mods := []gitx.Submodule{
			{Path: "libs/div", Status: gitx.SubmoduleOutOfDate, Recorded: "aaa", Checked: "bbb"},
		}
		specs := submoduleBannerSpecs(mods, map[string]gitmulti.Drift{"libs/div": gitmulti.DriftDiverged})
		if len(specs) != 1 {
			t.Fatalf("len(specs) = %d; want 1", len(specs))
		}
		sp := specs[0]
		if !sp.warning || !sp.confirmDanger || sp.allowAlways || sp.message != locales.GitSubmoduleDivergedHint(1) {
			t.Fatalf("diverged banner = %+v; want warning + confirmDanger", sp)
		}
		if !slices.Equal(sp.options.Paths, []string{"libs/div"}) {
			t.Fatalf("diverged paths = %v; want [libs/div]", sp.options.Paths)
		}

		w := newTestWorkbench(t, "")
		rs := attachTestRepoState(w, gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: filepath.FromSlash("/ws"), Rel: ".", Initialized: true}, &gitx.Repo{})
		w.activateRepoState(rs)
		w.confirmDivergedSubmoduleUpdateFor(rs, sp.options)
		if w.ask == nil || !w.ask.danger || w.ask.body != locales.GitSubmoduleDivergedConfirmBody() || w.ask.confirm != locales.GitSubmoduleUpdateAction() {
			t.Fatalf("diverged confirmation dialog = %+v; want danger askRequest with explanation", w.ask)
		}
	})

	t.Run("mixed states prioritize uninit > diverged > behind > ahead with isolated paths", func(t *testing.T) {
		mods := []gitx.Submodule{
			{Path: "libs/ahead", Status: gitx.SubmoduleOutOfDate, Recorded: "1", Checked: "2"},
			{Path: "libs/behind", Status: gitx.SubmoduleOutOfDate, Recorded: "3", Checked: "4"},
			{Path: "libs/unknown", Status: gitx.SubmoduleOutOfDate, Recorded: "5", Checked: "6"},
			{Path: "libs/div", Status: gitx.SubmoduleOutOfDate, Recorded: "7", Checked: "8"},
			{Path: "libs/uninit", Status: gitx.SubmoduleUninitialized, Recorded: "9"},
			{Path: "libs/cur", Status: gitx.SubmoduleCurrent, Recorded: "a", Checked: "a"},
		}
		drifts := map[string]gitmulti.Drift{
			"libs/ahead":  gitmulti.DriftAhead,
			"libs/behind": gitmulti.DriftBehind,
			"libs/div":    gitmulti.DriftDiverged,
			// libs/unknown omitted -> treated as DriftUnknown
		}
		specs := submoduleBannerSpecs(mods, drifts)
		if len(specs) != 4 {
			t.Fatalf("len(specs) = %d; want 4 (%+v)", len(specs), specs)
		}
		wantOrder := []struct {
			id      string
			kind    submoduleBannerAction
			danger  bool
			paths   []string
			optInit bool
		}{
			{"uninit", submoduleBannerUpdate, false, []string{"libs/uninit"}, true},
			{"diverged", submoduleBannerUpdate, true, []string{"libs/div"}, false},
			{"behind", submoduleBannerUpdate, false, []string{"libs/behind", "libs/unknown"}, false},
			{"ahead", submoduleBannerStage, false, []string{"libs/ahead"}, false},
		}
		for i, want := range wantOrder {
			got := specs[i]
			if got.id != want.id || got.kind != want.kind || got.confirmDanger != want.danger || !slices.Equal(got.paths, want.paths) {
				t.Fatalf("spec[%d] = %+v; want %+v", i, got, want)
			}
			if want.kind == submoduleBannerUpdate {
				if !slices.Equal(got.options.Paths, want.paths) || got.options.Init != want.optInit || !got.options.Recursive {
					t.Fatalf("spec[%d].options = %+v; want Paths=%v Init=%v Recursive=true", i, got.options, want.paths, want.optInit)
				}
			}
		}
	})

	t.Run("stale drift results are discarded by repo gen and drift gen", func(t *testing.T) {
		w := newTestWorkbench(t, "")
		rs := attachTestRepoState(w, gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: filepath.FromSlash("/ws"), Rel: ".", Initialized: true}, nil)
		rs.submoduleDriftGen = 5
		keep := map[string]gitmulti.Drift{"libs/a": gitmulti.DriftAhead}
		rs.submoduleDrifts = keep

		// Stale repo gen ignored.
		w.applySubmoduleDriftsFor(rs, rs.gen-1, 5, map[string]gitmulti.Drift{"libs/a": gitmulti.DriftBehind})
		if rs.submoduleDrifts["libs/a"] != gitmulti.DriftAhead {
			t.Fatalf("stale repo gen overwrote drift: %+v", rs.submoduleDrifts)
		}
		// Stale drift gen ignored.
		w.applySubmoduleDriftsFor(rs, rs.gen, 4, map[string]gitmulti.Drift{"libs/a": gitmulti.DriftBehind})
		if rs.submoduleDrifts["libs/a"] != gitmulti.DriftAhead {
			t.Fatalf("stale drift gen overwrote drift: %+v", rs.submoduleDrifts)
		}
		// Matching gen applied.
		w.applySubmoduleDriftsFor(rs, rs.gen, 5, map[string]gitmulti.Drift{"libs/a": gitmulti.DriftDiverged})
		if rs.submoduleDrifts["libs/a"] != gitmulti.DriftDiverged {
			t.Fatalf("matching gen did not update drift: %+v", rs.submoduleDrifts)
		}
	})

	t.Run("always update button updates setting to always and triggers update", func(t *testing.T) {
		w := newTestWorkbench(t, "")
		w.set.GitSubmoduleUpdate = "prompt"
		var scheduled []gitx.SubmoduleUpdateOptions
		w.git.submoduleUpdateHook = func(_ *repoState, opts gitx.SubmoduleUpdateOptions) {
			scheduled = append(scheduled, opts)
		}
		rs := attachTestRepoState(w, gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: filepath.FromSlash("/ws"), Rel: ".", Initialized: true}, nil)
		opts := gitx.SubmoduleUpdateOptions{Paths: []string{"libs/b"}, Recursive: true}
		w.enableAlwaysUpdateSubmodules(rs, opts)
		if w.set.GitSubmoduleUpdate != "always" {
			t.Fatalf("GitSubmoduleUpdate = %q; want always", w.set.GitSubmoduleUpdate)
		}
		if len(scheduled) != 1 || !slices.Equal(scheduled[0].Paths, []string{"libs/b"}) {
			t.Fatalf("scheduled = %+v; want [libs/b]", scheduled)
		}
	})
}

func TestBranchDivergedRows(t *testing.T) {
	ws := filepath.FromSlash("/ws")
	makeRepo := func(name string, loaded bool, closed bool, st gitx.Status) *repoState {
		return &repoState{
			target: gitx.DiscoveredRepo{
				Kind:        gitx.RepoNested,
				Root:        filepath.Join(ws, name),
				Rel:         name,
				Initialized: true,
			},
			real:   filepath.Join(ws, name),
			loaded: loaded,
			closed: closed,
			status: st,
		}
	}

	r1 := makeRepo("svc-a", true, false, gitx.Status{Branch: "main", Head: "1111111"})
	r2 := makeRepo("svc-b", true, false, gitx.Status{Branch: "main", Head: "2222222"})
	r3 := makeRepo("svc-c", true, false, gitx.Status{Branch: "hotfix", Head: "3333333"})
	r4 := makeRepo("svc-d", true, false, gitx.Status{Detached: true, Head: "abcdef123456"})
	r5 := makeRepo("svc-e", true, false, gitx.Status{Detached: true, Head: "abcdef999999"})
	rClosed := makeRepo("svc-closed", true, true, gitx.Status{Branch: "other", Head: "4444444"})
	rUnloaded := makeRepo("svc-unloaded", false, false, gitx.Status{})

	rows, groups := branchDivergedRows([]*repoState{nil, r1, rClosed, r2, r3, rUnloaded, r4, r5})
	if groups != 4 {
		t.Fatalf("groups = %d; want 4 (main, hotfix, two detached heads)", groups)
	}
	wantNames := []string{"svc-c", "svc-d", "svc-e", "svc-a", "svc-b"}
	wantBranches := []string{"hotfix", "abcdef1", "abcdef9", "main", "main"}
	var gotNames, gotBranches []string
	for _, row := range rows {
		gotNames = append(gotNames, row.name)
		gotBranches = append(gotBranches, row.branch)
	}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("row names = %v; want %v (outliers first, preserving discovery order)", gotNames, wantNames)
	}
	if !slices.Equal(gotBranches, wantBranches) {
		t.Fatalf("row branches = %v; want %v", gotBranches, wantBranches)
	}
}

func TestGitBranchDivergedToggleAndNavigation(t *testing.T) {
	ws := filepath.FromSlash("/ws")
	tA := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: filepath.Join(ws, "app"), Rel: "app", Initialized: true}
	tB := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: filepath.Join(ws, "api"), Rel: "api", Initialized: true}
	tC := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: filepath.Join(ws, "web"), Rel: "web", Initialized: true}

	w := newTestWorkbench(t, "")
	w.set.GitSyncBranchOperations = true
	rsA := attachTestRepoState(w, tA, nil)
	rsB := attachTestRepoState(w, tB, nil)
	rsC := attachTestRepoState(w, tC, nil)
	rsA.loaded, rsA.status = true, gitx.Status{Branch: "main", Head: "1111111"}
	rsB.loaded, rsB.status = true, gitx.Status{Branch: "main", Head: "2222222"}
	rsC.loaded, rsC.status = true, gitx.Status{Branch: "feature-z", Head: "3333333"}
	w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{tA, tB, tC}}
	w.activateRepoState(rsA)
	w.recomputeBranchSync()
	w.toggleBranchesFor(rsA)

	tt := ui.NewTester(func(c *ui.Context) {
		anchor := ui.ButtonBase(c.Key("anchor")).Size(120, 28)
		w.branchPanel(c, theme.Of(c), anchor)
	}, 900, 700)

	// Empty common branch list with no search text explains that no common branches exist.
	if !tt.HasText(locales.GitBranchNoCommon()) {
		t.Fatalf("empty common branch state missing %q; texts=%q", locales.GitBranchNoCommon(), tt.Texts())
	}

	// Visible inline warning label appears without needing hover.
	if !tt.HasText(locales.GitBranchDivergedShort()) {
		t.Fatalf("diverged badge missing short label %q; texts=%q", locales.GitBranchDivergedShort(), tt.Texts())
	}

	// Hovering the diverged badge shows pointer cursor and full divergence tooltip.
	badgeRect, ok := tt.Find(locales.GitBranchDivergedLabel())
	if !ok {
		t.Fatalf("diverged badge %q not found", locales.GitBranchDivergedLabel())
	}
	tt.Move(badgeRect.X+badgeRect.W/2, badgeRect.Y+badgeRect.H/2)
	if tt.Cursor() != ui.CursorPointer {
		t.Fatalf("cursor on diverged badge = %v; want CursorPointer", tt.Cursor())
	}
	tt.Advance(time.Second)
	wantTip := locales.GitBranchDivergedTooltip(w.git.branchSync.tooltip)
	if !tt.HasText(wantTip) {
		t.Fatalf("hovering diverged badge did not show tooltip %q; texts=%q", wantTip, tt.Texts())
	}

	// Clicking the badge expands the diverged repository breakdown with summary.
	if err := tt.Click(locales.GitBranchDivergedLabel()); err != nil {
		t.Fatalf("click diverged badge: %v", err)
	}
	if !w.branches.divergedExpanded {
		t.Fatal("clicking diverged badge did not expand diverged list")
	}
	wantSummary := locales.GitBranchDivergedSummary(3, 2)
	if !tt.HasText(wantSummary) {
		t.Fatalf("expanded diverged list missing summary %q; texts=%q", wantSummary, tt.Texts())
	}

	// Clicking a repository row in the expanded breakdown opens that repo's branch view and collapses the breakdown.
	if err := tt.Click(locales.GitBranchDivergedItem("web", "feature-z")); err != nil {
		t.Fatalf("click diverged repo row: %v", err)
	}
	if w.branches.view != branchViewRepo || w.branchRepo() != rsC {
		t.Fatalf("after clicking diverged repo: view=%v repo=%v; want branchViewRepo, rsC", w.branches.view, w.branchRepo())
	}
	if w.branches.divergedExpanded {
		t.Fatal("entering repo view did not collapse diverged list")
	}

	// Returning to All Repositories and searching shows BranchNone when query matches nothing.
	w.leaveBranchRepo()
	w.branches.text = "nonexistent"
	tt.Frame()
	if !tt.HasText(locales.BranchNone()) {
		t.Fatalf("filtered empty state missing %q; texts=%q", locales.BranchNone(), tt.Texts())
	}

	// Expanding again and resolving divergence collapses automatically via recomputeBranchSync.
	w.branches.text = ""
	w.branches.divergedExpanded = true
	tt.Frame()
	rsC.status.Branch = "main"
	w.recomputeBranchSync()
	if w.git.branchSync.diverged || w.branches.divergedExpanded {
		t.Fatalf("resolving divergence left diverged=%v expanded=%v", w.git.branchSync.diverged, w.branches.divergedExpanded)
	}
}
