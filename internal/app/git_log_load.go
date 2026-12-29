package app

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const gitLogMultiConcurrency = 4

// defaultGitRepo returns the repository owning the active editor file, falling
// back to the Git panel's active repository (or the first open repository).
func (w *Workbench) defaultGitRepo() *repoState {
	if rs := w.activeEditorRepo(); rs != nil && !rs.closed && rs.repo != nil {
		return rs
	}
	if rs := w.git.repoState; rs != nil && !rs.closed && rs.repo != nil {
		return rs
	}
	for _, rs := range w.git.orderedOpenRepos() {
		if rs != nil && !rs.closed && rs.repo != nil {
			return rs
		}
	}
	return w.git.repoState
}

func (w *Workbench) gitLogRepoColorIndex(rs *repoState) int {
	if rs == nil {
		return 0
	}
	for i, open := range w.git.orderedOpenRepos() {
		if open == rs {
			return i
		}
	}
	return 0
}

// ensureGitLogRepos reconciles the UI repository filter against open
// repositories, ordering selections in discovery order and initializing to
// defaultGitRepo when empty.
func (w *Workbench) ensureGitLogRepos() []*repoState {
	s := &w.git.log
	open := w.git.orderedOpenRepos()
	if len(open) == 0 {
		if s.repo != nil && w.git.repoValid(s.repo, s.repoGen) && s.repo.repo != nil {
			s.multi = false
			return []*repoState{s.repo}
		}
		if rs := w.git.repoState; rs != nil && rs.repo != nil && !rs.closed {
			s.multi = false
			return []*repoState{rs}
		}
		s.repoFilter = nil
		s.multi = false
		return nil
	}

	selected := make(map[*repoState]uint64, len(s.repoFilter))
	for _, ref := range s.repoFilter {
		if ref.rs != nil && w.git.repoValid(ref.rs, ref.gen) && !ref.rs.closed && ref.rs.repo != nil {
			selected[ref.rs] = ref.gen
		}
	}
	if len(selected) == 0 && s.repo != nil && w.git.repoValid(s.repo, s.repoGen) && !s.repo.closed && s.repo.repo != nil {
		selected[s.repo] = s.repoGen
	}

	var ordered []*repoState
	var refs []gitLogRepoRef
	for _, rs := range open {
		if rs == nil || rs.closed || rs.repo == nil {
			continue
		}
		if gen, ok := selected[rs]; ok && gen == rs.gen {
			ordered = append(ordered, rs)
			refs = append(refs, gitLogRepoRef{rs: rs, gen: rs.gen})
		}
	}
	if len(ordered) == 0 {
		if def := w.defaultGitRepo(); def != nil && !def.closed && def.repo != nil {
			ordered = []*repoState{def}
			refs = []gitLogRepoRef{{rs: def, gen: def.gen}}
		}
	}
	s.repoFilter = refs
	s.multi = len(ordered) >= 2
	if len(ordered) == 1 {
		s.repo, s.repoGen = ordered[0], ordered[0].gen
	} else {
		s.repo, s.repoGen = nil, 0
	}
	return ordered
}

// gitLogRepos returns the currently active repositories for the Git Log without
// mutating filter selection when already valid.
func (w *Workbench) gitLogRepos() []*repoState {
	s := &w.git.log
	if len(s.repoFilter) > 0 {
		var out []*repoState
		for _, ref := range s.repoFilter {
			if ref.rs != nil && w.git.repoValid(ref.rs, ref.gen) && !ref.rs.closed && ref.rs.repo != nil {
				out = append(out, ref.rs)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if rs := w.gitLogRepo(); rs != nil && rs.repo != nil && !rs.closed {
		return []*repoState{rs}
	}
	return nil
}

func (w *Workbench) gitLogRepo() *repoState {
	s := &w.git.log
	if s.multi || len(s.repoFilter) >= 2 {
		return nil
	}
	if len(s.repoFilter) == 1 {
		ref := s.repoFilter[0]
		if ref.rs != nil && w.git.repoValid(ref.rs, ref.gen) && !ref.rs.closed && ref.rs.repo != nil {
			return ref.rs
		}
		return nil
	}
	if s.repo != nil {
		if w.git.repoValid(s.repo, s.repoGen) && s.repo.repo != nil {
			return s.repo
		}
		return nil
	}
	return w.git.repoState
}

func (w *Workbench) gitLogSingleRepo() *repoState {
	if w.git.log.multi {
		return nil
	}
	return w.gitLogRepo()
}

func (w *Workbench) gitLogIncludesRepo(rs *repoState) bool {
	if rs == nil {
		return false
	}
	s := &w.git.log
	if len(s.repoFilter) > 0 {
		for _, ref := range s.repoFilter {
			if ref.rs == rs && ref.gen == rs.gen {
				return true
			}
		}
		return false
	}
	return w.gitLogRepo() == rs
}

func (w *Workbench) gitLogRepoSelected(rs *repoState) bool {
	if rs == nil {
		return false
	}
	for _, ref := range w.git.log.repoFilter {
		if ref.rs == rs && ref.gen == rs.gen {
			return true
		}
	}
	return false
}

func (w *Workbench) resetGitLogViewData() {
	s := &w.git.log
	s.generation++
	s.metadataGeneration++
	s.detailGeneration++
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.commits, s.entries, s.streams, s.graph = nil, nil, nil, nil
	s.graphWidth = 0
	s.offset = 0
	s.pinned, s.exact = nil, nil
	s.pinnedEntry, s.exactEntry, s.pendingJumpEntry = nil, nil, nil
	s.jumpExact = false
	s.selected.Clear()
	s.metadata = gitLogMetadata{}
	s.worktree = nil
	s.detailRepo, s.detailRepoGen = nil, 0
	s.detailKey, s.detailHash, s.detailError, s.detail = "", "", "", gitx.CommitDetail{}
	s.historyDiff = nil
	s.pushed = nil
	s.menuKey, s.menuCheck, s.menuAction, s.menuRepo = "", nil, "", nil
	s.loaded, s.loading, s.more = false, false, false
	s.err = ""
	s.debounce = time.Time{}
	s.dirty = true
}

func (w *Workbench) reloadGitLogAfterRepoChange() {
	if w.bottomOpen && w.section == sectionGitLog {
		w.loadGitLog(true, true)
		w.loadGitLogMetadata()
	}
}

func (w *Workbench) bindGitLogRepo(rs *repoState) {
	s := &w.git.log
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil {
		return
	}
	if s.worktree == nil && len(s.repoFilter) == 1 && s.repoFilter[0].rs == rs && s.repoFilter[0].gen == rs.gen && !s.multi {
		return
	}
	s.repoFilter = []gitLogRepoRef{{rs: rs, gen: rs.gen}}
	s.repo, s.repoGen = rs, rs.gen
	s.multi = false
	w.resetGitLogViewData()
}

// toggleGitLogRepo toggles rs in the Git Log repository filter, always keeping
// at least one repository selected.
func (w *Workbench) toggleGitLogRepo(rs *repoState) bool {
	if rs == nil || rs.closed || rs.repo == nil {
		return false
	}
	w.ensureGitLogRepos()
	s := &w.git.log
	idx := slices.IndexFunc(s.repoFilter, func(ref gitLogRepoRef) bool { return ref.rs == rs })
	if idx >= 0 {
		if len(s.repoFilter) <= 1 {
			return false
		}
		s.repoFilter = slices.Delete(s.repoFilter, idx, idx+1)
	} else {
		s.repoFilter = append(s.repoFilter, gitLogRepoRef{rs: rs, gen: rs.gen})
	}
	w.ensureGitLogRepos()
	w.resetGitLogViewData()
	w.reloadGitLogAfterRepoChange()
	return true
}

// selectAllGitLogRepos selects every open repository in the Git Log filter.
func (w *Workbench) selectAllGitLogRepos() bool {
	open := w.git.orderedOpenRepos()
	var refs []gitLogRepoRef
	for _, rs := range open {
		if rs != nil && !rs.closed && rs.repo != nil {
			refs = append(refs, gitLogRepoRef{rs: rs, gen: rs.gen})
		}
	}
	if len(refs) == 0 {
		return false
	}
	s := &w.git.log
	if slices.Equal(s.repoFilter, refs) {
		return false
	}
	s.repoFilter = refs
	w.ensureGitLogRepos()
	w.resetGitLogViewData()
	w.reloadGitLogAfterRepoChange()
	return true
}

// removeClosedGitLogRepo removes a closing repository from the Git Log filter
// and triggers a reload when affected.
func (w *Workbench) removeClosedGitLogRepo(rs *repoState) {
	if rs == nil {
		return
	}
	s := &w.git.log
	inFilter := slices.ContainsFunc(s.repoFilter, func(ref gitLogRepoRef) bool { return ref.rs == rs })
	wasRepo := s.repo == rs
	if inFilter {
		s.repoFilter = slices.DeleteFunc(s.repoFilter, func(ref gitLogRepoRef) bool { return ref.rs == rs })
	}
	if wasRepo {
		s.repo, s.repoGen = nil, 0
	}
	if s.detailRepo == rs {
		s.detailGeneration++
		s.detailRepo, s.detailRepoGen = nil, 0
		s.detailKey, s.detailHash, s.detailError, s.detail = "", "", "", gitx.CommitDetail{}
		s.historyDiff = nil
	}
	if s.menuRepo == rs {
		s.menuKey, s.menuCheck, s.menuAction, s.menuRepo = "", nil, "", nil
	}
	if !inFilter && !wasRepo {
		return
	}
	remaining := w.ensureGitLogRepos()
	w.resetGitLogViewData()
	if len(remaining) > 0 {
		w.invalidateGitLog()
	}
}

func (w *Workbench) updateGitLogRepo(rs *repoState, gen uint64, fn func()) {
	w.updateRepo(rs, gen, func() {
		if w.gitLogRepo() == rs {
			fn()
		}
	})
}

func (w *Workbench) showGitLog() {
	repos := w.ensureGitLogRepos()
	if len(repos) == 0 {
		return
	}
	w.bottomOpen, w.section = true, sectionGitLog
	w.bottomHeight = max(w.bottomHeight, theme.GitLogPanelHeight)
	w.git.log.focusTable = true
}

func (w *Workbench) invalidateGitLog() {
	s := &w.git.log
	s.dirty = true
	s.menuKey, s.menuCheck, s.menuAction, s.menuRepo = "", nil, "", nil
	s.pushed = nil
	if w.bottomOpen && w.section == sectionGitLog && s.debounce.IsZero() {
		w.loadGitLog(true, false)
		w.loadGitLogMetadata()
	}
}

func (w *Workbench) gitLogFilterChanged() {
	s := &w.git.log
	s.debounce = time.Now().Add(gitLogDebounce)
	s.generation++
	if s.cancel != nil {
		s.cancel()
	}
	s.pinned, s.exact, s.pinnedEntry, s.exactEntry, s.pendingJumpEntry, s.jumpExact = nil, nil, nil, nil, nil, false
}

func (w *Workbench) loadGitLog(reset, newFilter bool) {
	s := &w.git.log
	repos := w.ensureGitLogRepos()
	if len(repos) == 0 {
		return
	}
	blockedByErr := !s.multi && s.err != "" || (s.multi && len(s.entries) == 0 && s.err != "")
	if !reset && (s.loading || !s.more || blockedByErr || !s.debounce.IsZero()) {
		return
	}
	if reset {
		s.dirty = false
	}
	s.debounce = time.Time{}
	opts, err := gitLogOptions(s.state, time.Now())
	if err != nil {
		s.err, s.loading, s.loaded = err.Error(), false, true
		return
	}
	if len(repos) >= 2 {
		w.loadGitLogMulti(repos, opts, reset, newFilter)
		return
	}
	rs := repos[0]
	if rs == nil || rs.repo == nil {
		return
	}
	s.generation++
	if s.cancel != nil {
		s.cancel()
	}
	parentCtx := rs.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	s.cancel = cancel
	repo, gen, seq := rs.repo, rs.gen, s.generation
	opts.Limit = gitHistoryPageSize
	var selected []string
	if !reset {
		opts.Skip = s.offset
	} else if !newFilter {
		opts.Limit = max(opts.Limit, s.offset)
		for hash := range s.selected.All() {
			if s.pinned == nil || s.pinned.Hash != hash {
				selected = append(selected, hash)
			}
		}
	}
	s.loading = true
	s.err = ""
	if reset && s.worktree != nil {
		s.worktree = &gitLogWorktree{tree: s.worktree.tree, previous: s.worktree.previous, list: w.gitWorktreeList(rs)}
	}
	worktree := s.worktree
	go func() {
		res, filter, err := worktree.read(ctx, repo, opts, selected)
		w.updateGitLogRepo(rs, gen, func() {
			if !s.accepts(gen, rs.gen, seq) {
				return
			}
			if err != nil && filter != nil {
				w.resetGitLogViewData()
				s.dirty = false
			} else if filter != nil && worktree.tree.Head != filter.tree.Head {
				s.pinned, s.pinnedEntry = nil, nil
			}
			s.worktree = filter
			s.loading, s.loaded = false, true
			if err != nil {
				s.err = gitMessage(err)
				w.logf(outputGit, true, locales.OutputGitCommandFailed("log", s.err))
				return
			}
			s.appliedFollowPath = ""
			if opts.Follow {
				s.appliedFollowPath = opts.Paths[0]
			}
			s.applyPage(res, reset, newFilter)
			s.syncSingleEntries(rs)
			if s.pendingJumpEntry != nil {
				target := *s.pendingJumpEntry
				s.pendingJumpEntry = nil
				w.selectGitLogEntry(target)
			} else if s.jumpExact {
				s.jumpExact = false
				if s.exactEntry != nil {
					w.selectGitLogEntry(*s.exactEntry)
				} else if s.exact != nil {
					w.selectGitLogCommit(*s.exact)
				}
			}
			w.loadGitLogPushed(rs, ctx, seq, gen)
		})
	}()
}

type gitLogMultiTask struct {
	rs       *repoState
	repo     *gitx.Repo
	gen      uint64
	repoKey  string
	name     string
	tip      string
	order    int
	colorIdx int
	skip     int
	limit    int
	selected []string
	fetch    bool
}

func (w *Workbench) loadGitLogMulti(repos []*repoState, baseOpts gitx.LogOptions, reset, newFilter bool) {
	s := &w.git.log
	s.generation++
	if s.cancel != nil {
		s.cancel()
	}
	parentCtx := w.trust.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	s.cancel = cancel
	seq := s.generation

	prevByKey := make(map[string]gitLogRepoStream, len(s.streams))
	for _, st := range s.streams {
		prevByKey[st.repoKey] = st
	}
	selectedByRepo := make(map[string][]string)
	if reset && !newFilter {
		pinnedKey := ""
		if s.pinnedEntry != nil {
			pinnedKey = s.pinnedEntry.key()
		}
		for key := range s.selected.All() {
			if key == pinnedKey {
				continue
			}
			if rk, hash, ok := strings.Cut(key, "\x00"); ok && rk != "" && hash != "" {
				selectedByRepo[rk] = append(selectedByRepo[rk], hash)
			}
		}
	}

	tasks := make([]gitLogMultiTask, 0, len(repos))
	anyFetch := false
	for order, rs := range repos {
		if rs == nil || rs.closed || rs.repo == nil {
			continue
		}
		rk := gitLogRepoKey(rs)
		prev, hasPrev := prevByKey[rk]
		task := gitLogMultiTask{
			rs:       rs,
			repo:     rs.repo,
			gen:      rs.gen,
			repoKey:  rk,
			name:     rs.displayName(),
			tip:      gitLogRepoTooltip(rs),
			order:    order,
			colorIdx: w.gitLogRepoColorIndex(rs),
			limit:    gitHistoryPageSize,
		}
		switch {
		case reset:
			task.fetch = true
			if !newFilter && hasPrev {
				task.limit = max(task.limit, prev.offset)
				task.selected = selectedByRepo[rk]
			}
		case hasPrev:
			if prev.hasMore && !prev.failed && len(prev.buffer) < gitHistoryPageSize {
				task.fetch = true
				task.skip = prev.offset
			}
		default:
			task.fetch = true
		}
		if task.fetch {
			anyFetch = true
		}
		tasks = append(tasks, task)
	}
	if len(tasks) == 0 {
		s.loading = false
		return
	}
	if !reset && !anyFetch {
		// All remaining commits are already buffered locally; drain them directly.
		pages := make([]gitLogMultiPageResult, len(tasks))
		for i, t := range tasks {
			pages[i] = gitLogMultiPageResult{
				rs: t.rs, gen: t.gen, repoKey: t.repoKey, name: t.name, tip: t.tip,
				order: t.order, colorIdx: t.colorIdx, fetched: false,
			}
		}
		s.applyMultiPage(pages, false, false)
		return
	}

	s.loading = true
	if reset {
		s.err = ""
	}
	go func() {
		results := make([]gitLogMultiPageResult, len(tasks))
		sem := make(chan struct{}, min(len(tasks), gitLogMultiConcurrency))
		var wg sync.WaitGroup
		for i, t := range tasks {
			results[i] = gitLogMultiPageResult{
				rs: t.rs, gen: t.gen, repoKey: t.repoKey, name: t.name, tip: t.tip,
				order: t.order, colorIdx: t.colorIdx, fetched: t.fetch,
			}
			if !t.fetch {
				continue
			}
			wg.Add(1)
			go func(idx int, task gitLogMultiTask) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				opts := baseOpts
				opts.Refs = slices.Clone(baseOpts.Refs)
				opts.Authors = slices.Clone(baseOpts.Authors)
				opts.Paths = slices.Clone(baseOpts.Paths)
				opts.Skip = task.skip
				opts.Limit = task.limit
				res, err := readGitLogMultiRepoPage(ctx, task.repo, opts, task.selected)
				results[idx].res = res
				results[idx].err = err
			}(i, t)
		}
		wg.Wait()
		w.update(func() {
			if s.generation != seq || !s.multi {
				return
			}
			s.loading, s.loaded = false, true
			valid := make([]gitLogMultiPageResult, 0, len(results))
			var failed []string
			for _, r := range results {
				if !w.git.repoValid(r.rs, r.gen) || r.rs.closed {
					continue
				}
				if r.err != nil {
					if errors.Is(r.err, context.Canceled) {
						return
					}
					msg := gitMessage(r.err)
					w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(r.name, "log", msg))
					failed = append(failed, locales.GitLogRepoReadFailed(r.name, msg))
				}
				valid = append(valid, r)
			}
			s.appliedFollowPath = ""
			if baseOpts.Follow && len(baseOpts.Paths) > 0 {
				s.appliedFollowPath = baseOpts.Paths[0]
			}
			s.applyMultiPage(valid, reset, newFilter)
			if len(failed) > 0 {
				s.err = strings.Join(failed, "\n")
			} else if reset {
				s.err = ""
			}
			if s.jumpExact {
				s.jumpExact = false
				if s.exactEntry != nil {
					w.selectGitLogEntry(*s.exactEntry)
				}
			}
			w.loadGitLogPushedMulti(ctx, seq)
		})
	}()
}

// readGitLogMultiRepoPage resolves branch/tag ref filters against repo: refs
// present in repo apply, while repositories lacking all filtered refs ignore
// the ref filter rather than failing with ErrUnknownRev.
func readGitLogMultiRepoPage(ctx context.Context, repo *gitx.Repo, opts gitx.LogOptions, selected []string) (gitx.LogResult, error) {
	if len(opts.Refs) > 0 {
		matched := make([]string, 0, len(opts.Refs))
		for _, ref := range opts.Refs {
			if _, err := repo.ResolveRev(ctx, ref); err == nil {
				matched = append(matched, ref)
			} else if !errors.Is(err, gitx.ErrUnknownRev) {
				return gitx.LogResult{}, err
			}
		}
		opts.Refs = matched
	}
	return readGitLogPage(ctx, repo.Log, opts, selected)
}

// During a history refresh, a selected commit may move beyond the old page
// boundary. Continue until it is found or no longer belongs to these filters.
func readGitLogPage(ctx context.Context, read func(context.Context, gitx.LogOptions) (gitx.LogResult, error), opts gitx.LogOptions, selected []string) (gitx.LogResult, error) {
	result, err := read(ctx, opts)
	if err != nil || !result.HasMore || len(selected) == 0 {
		return result, err
	}
	pending := make(map[string]bool, len(selected))
	for _, hash := range selected {
		pending[hash] = true
	}
	for _, cm := range result.Commits {
		delete(pending, cm.Hash)
	}
	start := opts.Skip
	for result.HasMore && len(pending) > 0 {
		opts.Skip = start + len(result.Commits)
		page, err := read(ctx, opts)
		if err != nil {
			return gitx.LogResult{}, err
		}
		for _, cm := range page.Commits {
			delete(pending, cm.Hash)
		}
		result.Commits = append(result.Commits, page.Commits...)
		result.HasMore = page.HasMore
	}
	return result, nil
}

func (s *gitLogState) accepts(repoGen, currentRepo, generation uint64) bool {
	return repoGen == currentRepo && s.generation == generation
}

func (s *gitLogState) syncSingleEntries(rs *repoState) {
	entries := make([]gitLogEntry, len(s.commits))
	for i, cm := range s.commits {
		entries[i] = gitLogEntry{repo: rs, commit: cm}
	}
	s.entries = entries
	if s.exact != nil {
		e := gitLogEntry{repo: rs, commit: *s.exact}
		s.exactEntry = &e
	} else {
		s.exactEntry = nil
	}
	if s.pinned != nil {
		e := gitLogEntry{repo: rs, commit: *s.pinned}
		s.pinnedEntry = &e
	}
}

func (s *gitLogState) applyPage(res gitx.LogResult, reset, newFilter bool) {
	s.multi = false
	s.streams = nil
	if reset {
		s.offset = 0
		s.commits = nil
		s.entries = nil
	}
	s.offset += len(res.Commits)
	seen := make(map[string]bool, len(s.commits))
	for _, cm := range s.commits {
		seen[cm.Hash] = true
	}
	s.commits = slices.Clone(s.commits)
	for _, cm := range res.Commits {
		if !seen[cm.Hash] {
			s.commits = append(s.commits, cm)
			seen[cm.Hash] = true
		}
	}
	s.exact, s.more = res.Exact, res.HasMore
	if reset {
		for hash := range s.selected.All() {
			if !seen[hash] && (s.pinned == nil || s.pinned.Hash != hash) {
				s.selected.Remove(hash)
			}
		}
		if newFilter {
			s.scrollMode, s.scrollHash = gitLogScrollTop, ""
		} else if s.scrollMode == gitLogScrollNone {
			s.scrollMode = gitLogScrollRefresh
		}
	}
	s.graph = gitx.BuildGraph(s.commits)
	s.graphWidth = theme.GitGraphPadLeft + theme.GitGraphLaneWidth
	for _, row := range s.graph {
		s.graphWidth = min(theme.GitLogMaxGraphWidth, max(s.graphWidth, theme.GitGraphPadLeft+float32(row.MaxLane+1)*theme.GitGraphLaneWidth))
	}
	s.syncSingleEntries(s.repo)
}

func compareGitLogEntryTime(a, b gitLogEntry) int {
	if a.commit.When.After(b.commit.When) {
		return -1
	}
	if b.commit.When.After(a.commit.When) {
		return 1
	}
	return 0
}

func compareGitLogStreamHeads(a, b gitLogEntry, orderA, orderB int) int {
	if c := compareGitLogEntryTime(a, b); c != 0 {
		return c
	}
	return cmp.Compare(orderA, orderB)
}

// applyMultiPage merges per-repository commit pages using a K-way watermark
// buffer: commits are emitted newest-first (ties broken by repository order)
// until any non-exhausted repository's buffer empties. Subsequent pages only
// append newly emitted commits, so already-displayed rows never shift or jump.
func (s *gitLogState) applyMultiPage(pages []gitLogMultiPageResult, reset, newFilter bool) {
	s.multi = true
	s.graph = nil
	s.graphWidth = 0
	if reset {
		s.offset = 0
		s.commits = nil
		s.entries = nil
		s.streams = make([]gitLogRepoStream, 0, len(pages))
		s.exact, s.exactEntry = nil, nil
	}

	streamIndex := make(map[string]int, len(s.streams))
	for i, st := range s.streams {
		streamIndex[st.repoKey] = i
	}
	for _, p := range pages {
		rk := p.repoKey
		if rk == "" {
			rk = gitLogRepoKey(p.rs)
		}
		idx, exists := streamIndex[rk]
		if !exists {
			s.streams = append(s.streams, gitLogRepoStream{
				rs:       p.rs,
				gen:      p.gen,
				repoKey:  rk,
				name:     p.name,
				tip:      p.tip,
				order:    p.order,
				colorIdx: p.colorIdx,
			})
			idx = len(s.streams) - 1
			streamIndex[rk] = idx
		}
		st := &s.streams[idx]
		st.rs, st.gen = p.rs, p.gen
		st.name, st.tip = p.name, p.tip
		st.order, st.colorIdx = p.order, p.colorIdx
		if !p.fetched {
			continue
		}
		if p.err != nil {
			st.failed = true
			st.hasMore = false
			continue
		}
		st.failed = false
		st.offset += len(p.res.Commits)
		st.hasMore = p.res.HasMore && len(p.res.Commits) > 0
		for _, cm := range p.res.Commits {
			st.buffer = append(st.buffer, gitLogEntry{
				repo:      p.rs,
				repoKey:   rk,
				repoName:  p.name,
				repoTip:   p.tip,
				repoIndex: p.colorIdx,
				commit:    cm,
			})
		}
		slices.SortStableFunc(st.buffer, compareGitLogEntryTime)
		if s.exactEntry == nil && p.res.Exact != nil {
			e := gitLogEntry{
				repo:      p.rs,
				repoKey:   rk,
				repoName:  p.name,
				repoTip:   p.tip,
				repoIndex: p.colorIdx,
				commit:    *p.res.Exact,
			}
			s.exactEntry = &e
			cm := *p.res.Exact
			s.exact = &cm
		}
	}

	seen := make(map[string]bool, len(s.entries))
	for _, e := range s.entries {
		seen[e.key()] = true
	}
	s.entries = slices.Clone(s.entries)
	s.commits = slices.Clone(s.commits)

	for {
		blocked := false
		for i := range s.streams {
			if s.streams[i].hasMore && !s.streams[i].failed && len(s.streams[i].buffer) == 0 {
				blocked = true
				break
			}
		}
		if blocked {
			break
		}
		best := -1
		for i := range s.streams {
			if len(s.streams[i].buffer) == 0 {
				continue
			}
			if best < 0 || compareGitLogStreamHeads(s.streams[i].buffer[0], s.streams[best].buffer[0], s.streams[i].order, s.streams[best].order) < 0 {
				best = i
			}
		}
		if best < 0 {
			break
		}
		entry := s.streams[best].buffer[0]
		s.streams[best].buffer = s.streams[best].buffer[1:]
		k := entry.key()
		if !seen[k] {
			seen[k] = true
			s.entries = append(s.entries, entry)
			s.commits = append(s.commits, entry.commit)
		}
	}

	s.offset = len(s.entries)
	s.more = false
	for i := range s.streams {
		if (s.streams[i].hasMore && !s.streams[i].failed) || len(s.streams[i].buffer) > 0 {
			s.more = true
			break
		}
	}
	if reset {
		pinnedKey := ""
		if s.pinnedEntry != nil {
			pinnedKey = s.pinnedEntry.key()
		}
		for key := range s.selected.All() {
			if !seen[key] && (pinnedKey == "" || pinnedKey != key) {
				s.selected.Remove(key)
			}
		}
		if newFilter {
			s.scrollMode, s.scrollHash = gitLogScrollTop, ""
		} else if s.scrollMode == gitLogScrollNone {
			s.scrollMode = gitLogScrollRefresh
		}
	}
}

// A refresh uses the keys and offset from the last layout, which remain
// available while the table is hidden or several refreshes finish together.
func (s *gitLogState) scrollTarget(rows []gitx.LogCommit, first, last int) int {
	hash := s.scrollHash
	target := 0
	if s.scrollMode == gitLogScrollRefresh && s.scroll.Y > 0 && last >= first && s.list.Key != nil {
		hash = s.list.Key(first).(string)
		target = min(first, len(rows)-1)
	}
	if hash != "" {
		if i := slices.IndexFunc(rows, func(cm gitx.LogCommit) bool { return cm.Hash == hash }); i >= 0 {
			return i
		}
	}
	return target
}

func (s *gitLogState) scrollTargetEntry(rows []gitLogEntry, first, last int) int {
	if len(rows) == 0 {
		return 0
	}
	key := s.scrollHash
	target := 0
	if s.scrollMode == gitLogScrollRefresh && s.scroll.Y > 0 && last >= first && s.list.Key != nil {
		if k, ok := s.list.Key(first).(string); ok {
			key = k
		}
		target = min(first, len(rows)-1)
	}
	if key != "" {
		if i := slices.IndexFunc(rows, func(e gitLogEntry) bool { return e.key() == key }); i >= 0 {
			return i
		}
	}
	return target
}

func (w *Workbench) loadGitLogPushed(rs *repoState, ctx context.Context, seq, gen uint64) {
	if rs == nil || rs.repo == nil {
		return
	}
	s, repo := &w.git.log, rs.repo
	var hashes []string
	for _, cm := range s.commits {
		if _, known := s.pushed[cm.Hash]; !known {
			hashes = append(hashes, cm.Hash)
		}
	}
	if len(hashes) == 0 {
		return
	}
	go func() {
		pushed, err := repo.Pushed(ctx, hashes...)
		w.updateGitLogRepo(rs, gen, func() {
			if !s.accepts(gen, rs.gen, seq) {
				return
			}
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					w.logf(outputGit, true, locales.OutputGitCommandFailed("pushed", gitMessage(err)))
				}
				return
			}
			if s.pushed == nil {
				s.pushed = map[string]bool{}
			}
			for hash, value := range pushed {
				s.pushed[hash] = value
			}
		})
	}()
}

func (w *Workbench) loadGitLogPushedMulti(ctx context.Context, seq uint64) {
	s := &w.git.log
	type pushedTask struct {
		rs      *repoState
		repo    *gitx.Repo
		gen     uint64
		repoKey string
		name    string
		hashes  []string
	}
	byKey := make(map[string]*pushedTask)
	var tasks []*pushedTask
	for _, e := range s.entries {
		if e.repo == nil || e.repo.closed || e.repo.repo == nil {
			continue
		}
		if _, known := s.pushed[e.key()]; known {
			continue
		}
		t := byKey[e.repoKey]
		if t == nil {
			t = &pushedTask{
				rs:      e.repo,
				repo:    e.repo.repo,
				gen:     e.repo.gen,
				repoKey: e.repoKey,
				name:    e.repoName,
			}
			byKey[e.repoKey] = t
			tasks = append(tasks, t)
		}
		t.hashes = append(t.hashes, e.commit.Hash)
	}
	for _, t := range tasks {
		task := *t
		go func() {
			pushed, err := task.repo.Pushed(ctx, task.hashes...)
			w.updateRepo(task.rs, task.gen, func() {
				if s.generation != seq || !s.multi {
					return
				}
				if err != nil {
					if !errors.Is(err, context.Canceled) {
						w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(task.name, "pushed", gitMessage(err)))
					}
					return
				}
				if s.pushed == nil {
					s.pushed = map[string]bool{}
				}
				for hash, value := range pushed {
					s.pushed[gitLogEntryKey(task.repoKey, hash)] = value
				}
			})
		}()
	}
}

func (w *Workbench) loadGitLogMetadata() {
	s := &w.git.log
	repos := w.ensureGitLogRepos()
	if len(repos) == 0 {
		return
	}
	if len(repos) == 1 {
		rs := repos[0]
		if rs == nil || rs.repo == nil {
			return
		}
		repo, ctx, gen := rs.repo, rs.ctx, rs.gen
		if ctx == nil {
			ctx = context.Background()
		}
		s.metadataGeneration++
		seq := s.metadataGeneration
		go func() {
			m, errs := readGitLogMetadata(ctx, repo)
			w.updateGitLogRepo(rs, gen, func() {
				if seq != s.metadataGeneration {
					return
				}
				s.metadata = m
				for _, err := range errs {
					if err != nil && !errors.Is(err, context.Canceled) {
						w.logf(outputGit, true, locales.OutputGitCommandFailed("refs", gitMessage(err)))
					}
				}
			})
		}()
		return
	}
	type metaTask struct {
		rs   *repoState
		repo *gitx.Repo
		gen  uint64
		name string
	}
	tasks := make([]metaTask, 0, len(repos))
	for _, rs := range repos {
		if rs != nil && !rs.closed && rs.repo != nil {
			tasks = append(tasks, metaTask{rs: rs, repo: rs.repo, gen: rs.gen, name: rs.displayName()})
		}
	}
	if len(tasks) == 0 {
		return
	}
	ctx := w.trust.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	s.metadataGeneration++
	seq := s.metadataGeneration
	go func() {
		type metaResult struct {
			meta gitLogMetadata
			errs []error
		}
		results := make([]metaResult, len(tasks))
		sem := make(chan struct{}, min(len(tasks), gitLogMultiConcurrency))
		var wg sync.WaitGroup
		for i, t := range tasks {
			wg.Add(1)
			go func(idx int, task metaTask) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				m, errs := readGitLogMetadata(ctx, task.repo)
				results[idx] = metaResult{meta: m, errs: errs}
			}(i, t)
		}
		wg.Wait()
		w.update(func() {
			if seq != s.metadataGeneration || !s.multi {
				return
			}
			merged := make([]gitLogMetadata, 0, len(results))
			for i, r := range results {
				if !w.git.repoValid(tasks[i].rs, tasks[i].gen) || tasks[i].rs.closed {
					continue
				}
				merged = append(merged, r.meta)
				for _, err := range r.errs {
					if err != nil && !errors.Is(err, context.Canceled) {
						w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(tasks[i].name, "refs", gitMessage(err)))
					}
				}
			}
			s.metadata = mergeGitLogMetadata(merged)
		})
	}()
}

func readGitLogMetadata(ctx context.Context, repo *gitx.Repo) (gitLogMetadata, []error) {
	var m gitLogMetadata
	var errs [5]error
	m.branches, errs[0] = repo.Branches(ctx)
	m.tags, errs[1] = repo.Tags(ctx)
	m.authors, errs[2] = repo.Authors(ctx, 0)
	id, err := repo.Identity(ctx)
	m.email, errs[3] = id.Email, err
	m.remotes, err = repo.Remotes(ctx)
	errs[4] = err
	return m, errs[:]
}
