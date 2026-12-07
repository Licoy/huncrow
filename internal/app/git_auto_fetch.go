package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	maxConcurrentAutoFetches = 2
	autoFetchStaggerStep     = 10 * time.Second
)

// gitAutoFetchState carries pauses across interval changes. Git writes may
// finish on workers after the old repository has closed.
type gitAutoFetchState struct {
	mu           sync.Mutex
	fetcher      *gitx.AutoFetcher
	interval     time.Duration
	initialDelay time.Duration
	enabled      bool
	staggerTimer *time.Timer
	writes       int
	// Changed only on the main thread when replacing the scheduler.
	generation uint64
}

func (g *gitState) autoFetchLimiter() chan struct{} {
	if g.autoFetchSem == nil {
		g.autoFetchSem = make(chan struct{}, maxConcurrentAutoFetches)
	}
	return g.autoFetchSem
}

// autoFetchStaggerDelay returns the initial start delay for the repository at
// index in discovery order, monotonically increasing with index.
func autoFetchStaggerDelay(interval time.Duration, index int) time.Duration {
	if index <= 0 || interval <= 0 {
		return 0
	}
	step := min(autoFetchStaggerStep, max(interval/4, time.Millisecond))
	return time.Duration(index) * step
}

// runLimitedAutoFetch executes fn while holding a slot in sem (when non-nil),
// aborting promptly if ctx is canceled while waiting.
func runLimitedAutoFetch(ctx context.Context, sem chan struct{}, fn func(context.Context) error) error {
	if sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return fn(ctx)
}

func (s *gitAutoFetchState) pauseWrite() func() {
	if s == nil {
		return func() {}
	}
	s.mu.Lock()
	s.writes++
	if s.fetcher != nil {
		s.fetcher.Pause()
	}
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.writes--
		if s.fetcher != nil {
			s.fetcher.Resume()
		}
	}
}

func (s *gitAutoFetchState) needsRebuild(interval time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fetcher == nil || s.interval != interval
}

func (s *gitAutoFetchState) delay() time.Duration {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.initialDelay
}

func (s *gitAutoFetchState) reconfigure(interval time.Duration, enabled bool, fetch func(context.Context) error) {
	s.reconfigureDelayed(interval, 0, enabled, fetch)
}

func (s *gitAutoFetchState) reconfigureDelayed(interval, initialDelay time.Duration, enabled bool, fetch func(context.Context) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if initialDelay < 0 {
		initialDelay = 0
	}
	rebuilt := false
	if s.fetcher == nil || s.interval != interval {
		s.stopLocked()
		s.interval = interval
		s.initialDelay = initialDelay
		s.fetcher = gitx.NewAutoFetcher(interval, fetch)
		for range s.writes {
			s.fetcher.Pause()
		}
		rebuilt = true
	}
	if !enabled {
		if s.staggerTimer != nil {
			s.staggerTimer.Stop()
			s.staggerTimer = nil
		}
		s.enabled = false
		s.initialDelay = initialDelay
		s.fetcher.SetEnabled(false)
		return
	}
	if !rebuilt && s.enabled {
		return
	}
	s.enabled = true
	s.initialDelay = initialDelay
	if initialDelay <= 0 {
		s.fetcher.SetEnabled(true)
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(initialDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.staggerTimer != timer || !s.enabled || s.fetcher == nil {
			return
		}
		s.staggerTimer = nil
		s.fetcher.SetEnabled(true)
	})
	s.staggerTimer = timer
}

func (s *gitAutoFetchState) stopLocked() {
	if s.staggerTimer != nil {
		s.staggerTimer.Stop()
		s.staggerTimer = nil
	}
	s.enabled = false
	if s.fetcher != nil {
		s.fetcher.Close()
		s.fetcher = nil
	}
}

func (s *gitAutoFetchState) stop() {
	if s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.stopLocked()
	}
}

func (s *gitAutoFetchState) last() (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fetcher != nil {
		return s.fetcher.Last()
	}
	return time.Time{}, nil
}

func gitAutoFetchInterval(repoOpen, trusted bool, s settings.Settings) time.Duration {
	if !repoOpen || !trusted {
		return 0
	}
	return time.Duration(min(max(s.GitAutoFetchPeriod, settings.MinGitAutoFetchPeriod), settings.MaxGitAutoFetchPeriod)) * time.Second
}

func (w *Workbench) syncGitAutoFetch() {
	repos := w.git.orderedOpenRepos()
	if len(repos) == 0 {
		w.syncGitAutoFetchAt(w.git.repoState, 0)
		return
	}
	for i, rs := range repos {
		w.syncGitAutoFetchAt(rs, i)
	}
}

func (w *Workbench) syncGitAutoFetchFor(rs *repoState) {
	if rs == nil {
		return
	}
	idx := 0
	for i, cand := range w.git.orderedOpenRepos() {
		if cand == rs {
			idx = i
			break
		}
	}
	w.syncGitAutoFetchAt(rs, idx)
}

func (w *Workbench) syncGitAutoFetchAt(rs *repoState, index int) {
	if rs == nil {
		return
	}
	interval := gitAutoFetchInterval(rs.repo != nil, w.trust.ctx != nil && w.trust.ctx.Err() == nil, w.set)
	if interval == 0 {
		rs.autoFetch.stop()
		rs.autoFetch = nil
		return
	}
	if rs.autoFetch == nil {
		rs.autoFetch = &gitAutoFetchState{}
	}
	gen, repo, state, sem := rs.gen, rs.repo, rs.autoFetch, w.git.autoFetchLimiter()
	if state.needsRebuild(interval) {
		state.generation++
	}
	fetchGen := state.generation
	delay := autoFetchStaggerDelay(interval, index)
	state.reconfigureDelayed(interval, delay, w.set.GitAutoFetch, func(ctx context.Context) error {
		err := runLimitedAutoFetch(ctx, sem, func(ctx context.Context) error {
			return repo.FetchUpstream(ctx, nil)
		})
		if errors.Is(err, gitx.ErrNoUpstream) {
			return nil
		}
		if ctx.Err() == nil {
			w.updateRepo(rs, gen, func() {
				w.handleAutoFetchResult(rs, state, fetchGen, err)
			})
		}
		return err
	})
}

func (w *Workbench) handleAutoFetchResult(rs *repoState, state *gitAutoFetchState, fetchGen uint64, err error) {
	if rs == nil || rs.autoFetch != state || state.generation != fetchGen {
		return
	}
	if err == nil {
		if rs.sched != nil {
			rs.historyDirty.Store(true)
			rs.sched.GitDirChanged()
		}
		w.loadSubmodulesFor(rs)
		if w.git.isActiveRepoState(rs) {
			w.scheduleDiscoverRepos()
			if rs.sched == nil {
				w.invalidateGitHistory()
			}
			w.invalidateGitLog()
		}
		if w.branches.open && (w.branchRepo() == rs || w.branches.view == branchViewAll) {
			w.loadBranches()
		}
		return
	}
	if !errors.Is(err, context.Canceled) && !w.git.isActiveRepoState(rs) {
		w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(rs.displayName(), "fetch", gitMessage(err)))
	}
	if rs.sched != nil {
		// The scheduler redraws after AutoFetcher records the failure.
		rs.sched.Focused()
	}
}

func (w *Workbench) statusGit(c *ui.Context, p *theme.Palette) {
	rs := w.statusRepo()
	if rs == nil || rs.repo == nil || !rs.loaded {
		return
	}
	div := w.git.branchSync
	name := nonempty(w.repoBranchEntryLabelFor(rs, branchDisplayLabel(rs.status)), locales.ViewGit())
	button := statusButton(c.Key("status-git"), p, locales.ViewGit(), "", func() {
		ui.Icon(c, icons.Branch).FontSize(theme.IconSmall)
		ui.Text(c, name).SingleLine().MaxWidth(theme.MenuMinWidth)
		if div.diverged {
			ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
		}
	}).OnClick(func() { w.showView(viewGit) })
	if div.diverged {
		button.Description(locales.GitBranchDivergedTooltip(div.tooltip))
	}
	tip := locales.ViewGit()
	if rs.autoFetch != nil {
		when, err := rs.autoFetch.last()
		if !when.IsZero() && !errors.Is(err, context.Canceled) {
			local := historyDisplayDate(when)
			tip = locales.GitAutoFetchLast(local)
			if err != nil {
				tip = locales.GitAutoFetchLastFailed(local, shortMessage(err))
				if errors.Is(err, gitx.ErrAuthRequired) {
					tip += "\n" + locales.GitAutoFetchAuthHint()
				}
			}
		}
	}
	if div.diverged {
		divTip := locales.GitBranchDivergedTooltip(div.tooltip)
		if tip != "" && tip != locales.ViewGit() {
			tip = divTip + "\n" + tip
		} else {
			tip = divTip
		}
	}
	gitOverlayTooltip(c.Key("status-git-tooltip"), p, button, tip)
}
