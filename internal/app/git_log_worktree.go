package app

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// The worktree temporarily narrows the log to its owner. Keep the original
// repository selection here and leave the session's branch filters untouched.
type gitLogWorktree struct {
	tree     gitx.Worktree
	previous []gitLogRepoRef
	list     *gitWorktreeRead
}

// The log and both menus share one in-flight worktree list per repository.
// A metadata change during a read requests one more pass after it completes.
type gitWorktreeRead struct {
	done  chan struct{}
	trees []gitx.Worktree
	err   error
}

func (w *Workbench) loadGitWorktreesFor(rs *repoState) {
	if rs.repo == nil || rs.ctx == nil {
		return
	}
	rs.worktreesGen++
	w.gitWorktreeList(rs)
}

func (w *Workbench) gitWorktreeList(rs *repoState) *gitWorktreeRead {
	if rs.worktreesRead != nil {
		return rs.worktreesRead
	}
	job := &gitWorktreeRead{done: make(chan struct{})}
	rs.worktreesRead = job
	repo, ctx, gen, seq := rs.repo, rs.ctx, rs.gen, rs.worktreesGen
	go func() {
		job.trees, job.err = repo.Worktrees(ctx)
		w.updateRepo(rs, gen, func() {
			s := &w.git.log
			filtered := s.repo == rs && s.worktree != nil
			if rs.worktreesGen != seq {
				rs.worktreesRead = nil
				w.gitWorktreeList(rs)
				if filtered && s.worktree.list == job {
					w.invalidateGitLog()
				}
				return
			}
			defer func() { rs.worktreesRead = nil }()
			if job.err != nil {
				if !errors.Is(job.err, context.Canceled) {
					w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(rs.displayName(), "worktree list", gitMessage(job.err)))
				}
				return
			}
			previous := rs.worktrees
			rs.worktrees = job.trees
			if !filtered || s.worktree.list == job || slices.Equal(previous, job.trees) {
				return
			}
			// A deleted worktree can return with exactly the same path and HEAD.
			if !slices.Contains(job.trees, s.worktree.tree) || !slices.Contains(previous, s.worktree.tree) {
				w.invalidateGitLog()
			}
		})
		close(job.done)
	}()
	return job
}

func worktreeHasCommit(tree gitx.Worktree) bool {
	return !tree.Prunable && strings.Trim(tree.Head, "0") != ""
}

// Resolve the path on refresh, including detached worktrees. Further pages
// must start at the same commit as the first page even if HEAD has moved.
func (f *gitLogWorktree) read(ctx context.Context, repo *gitx.Repo, opts gitx.LogOptions, selected []string) (gitx.LogResult, *gitLogWorktree, error) {
	if f == nil {
		page, err := readGitLogPage(ctx, repo.Log, opts, selected)
		return page, nil, err
	}
	tree := f.tree
	if opts.Skip == 0 {
		select {
		case <-ctx.Done():
			return gitx.LogResult{}, f, ctx.Err()
		case <-f.list.done:
		}
		if f.list.err != nil {
			return gitx.LogResult{}, f, f.list.err
		}
		trees := f.list.trees
		idx := slices.IndexFunc(trees, func(t gitx.Worktree) bool { return repo.Style().Equal(t.Path, tree.Path) })
		if idx < 0 || !worktreeHasCommit(trees[idx]) {
			return gitx.LogResult{}, f, errors.New(locales.GitLogWorktreeUnavailable())
		}
		tree = trees[idx]
	}
	query := opts
	query.Refs = []string{tree.Head}
	page, err := readGitLogPage(ctx, repo.Log, query, selected)
	// Repo.Log returns exact hash matches outside normal ref filters.
	if err == nil && page.Exact != nil {
		var reachable bool
		reachable, err = repo.IsAncestor(ctx, page.Exact.Hash, tree.Head)
		if !reachable {
			page.Exact = nil
		}
	}
	return page, &gitLogWorktree{tree: tree, previous: f.previous, list: f.list}, err
}

func (w *Workbench) selectGitLogWorktree(rs *repoState, tree gitx.Worktree) {
	if rs.closed || rs.repo == nil || !worktreeHasCommit(tree) {
		return
	}
	s := &w.git.log
	w.ensureGitLogRepos()
	previous := s.repoFilter
	if s.worktree != nil {
		previous = s.worktree.previous
	}
	w.resetGitLogViewData()
	s.repoFilter = []gitLogRepoRef{{rs: rs, gen: rs.gen}}
	s.repo, s.repoGen, s.multi = rs, rs.gen, false
	s.worktree = &gitLogWorktree{tree: tree, previous: previous}
	w.showGitLog()
}

func (w *Workbench) clearGitLogWorktree() {
	s := &w.git.log
	if s.worktree == nil {
		return
	}
	s.repoFilter = s.worktree.previous
	s.repo, s.repoGen = nil, 0
	w.resetGitLogViewData()
	w.ensureGitLogRepos()
}

func (w *Workbench) setGitLogRefs(refs []string, head bool) {
	s := &w.git.log
	s.worktree = nil
	s.state.Refs, s.state.Head = refs, head
	w.gitLogFilterChanged()
}

func (w *Workbench) gitLogWorktreeMenu(c *ui.Context, p *theme.Palette, title bool) {
	s := &w.git.log
	id := "log-filter-worktree"
	var repos []*repoState
	if title {
		id = "title-worktree"
		repos = []*repoState{w.statusRepo()}
	} else {
		repos = w.gitLogRepos()
	}
	available := func(rs *repoState) bool { return rs != nil && len(rs.worktrees) > 1 }
	if !slices.ContainsFunc(repos, available) {
		if w.menu.id == id {
			w.closePopupMenu()
		}
		return
	}
	active := s.worktree != nil && slices.Contains(repos, s.repo)
	label := locales.GitWorktreesTitle()
	var btn ui.Element
	if title {
		if active {
			label = s.repo.pathStyle().Base(s.worktree.tree.Path)
		}
		btn = switcher{Icon: icons.ListTree, Name: label, Label: locales.GitLogWorktreeFilter()}.Build(c.Key(id), p)
	} else {
		btn = branchMenuButton(c.Key(id), p, menuEntry{Icon: icons.ListTree, Label: label, Checked: active}).
			Tooltip(locales.GitLogWorktreeFilter())
	}
	w.popupMenu(c, p, btn, popupMenuOptions{
		ID: id, At: ui.AnchorBottomStart, Self: ui.AnchorTopStart, MarginTop: theme.Space4,
		MinWidth: theme.BranchPickerWidth, MaxHeight: theme.MenuMaxHeight,
		OnClose: func() { s.worktreeQuery = "" },
	}, func() []menuEntry { return w.gitLogWorktreeEntries(repos) })
}

func (w *Workbench) gitLogWorktreeEntries(repos []*repoState) []menuEntry {
	s := &w.git.log
	items := []menuEntry{{Search: &s.worktreeQuery, Label: locales.GitLogSearchWorktrees()}}
	if s.worktree != nil && slices.Contains(repos, s.repo) {
		items = append(items, menuEntry{Label: locales.GitLogClearWorktree(), Icon: icons.Clear, Do: w.clearGitLogWorktree}, menuEntry{Sep: true})
	}
	for _, rs := range repos {
		if len(rs.worktrees) < 2 {
			continue
		}
		// Detached HEAD moves need not touch shared refs. Refresh once per
		// opening, before renderMenuOverlay consumes justOpened.
		if w.menu.justOpened {
			w.loadGitWorktreesFor(rs)
		}
		if len(repos) > 1 {
			items = append(items, menuEntry{Header: true, Label: rs.displayName()})
		}
		for _, tree := range rs.worktrees {
			current := ""
			if rs.pathStyle().Equal(tree.Path, rs.repo.Root()) {
				current = locales.GitLogCurrentWorktree()
			}
			note := describeWorktree(tree)
			on := s.worktree != nil && s.repo == rs && rs.pathStyle().Equal(tree.Path, s.worktree.tree.Path)
			items = append(items, menuEntry{
				Key:   gitLogRepoKey(rs) + "\x00" + tree.Path,
				Label: note, Subtitle: rs.pathStyle().Base(tree.Path), InlineNote: tree.Path, Note: current,
				Tooltip: tree.Path + "\n" + note, Selected: on, Checked: on, Disabled: !worktreeHasCommit(tree),
				Do: func() { w.selectGitLogWorktree(rs, tree) },
			})
		}
	}
	return items
}
