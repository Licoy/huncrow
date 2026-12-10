package app

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/search"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/internal/wsl"
	"github.com/Licoy/huncrow/locales"
)

// shellEnvTimeout is how long the login shell may take to give its
// environment, in which Git is looked for.
const shellEnvTimeout = 5 * time.Second

// gitEnv is Git as search, the index and the Git view run it: its path,
// "" when it is not installed or too old, and the environment it runs in;
// bin is what Detect found, and err why it is not usable.
type gitEnv struct {
	path string
	env  []string
	bin  gitx.Git
	err  error
}

// detectGit finds Git in the background, in the login shell's
// environment, at the path the settings give or else on its PATH. The
// folder's file index and its repository wait for it.
func (w *Workbench) detectGit() {
	if w.trust.ctx == nil {
		return
	}
	isRemote := w.ws != nil && w.ws.IsRemote()
	var remoteSess *remotessh.Session
	var remoteWSHandleID string
	if isRemote {
		remoteSess = w.remote.session
		remoteWSHandleID = w.remoteWorkspaceHandleID()
		if remoteSess == nil || remoteWSHandleID == "" {
			return
		}
	}
	ctx, check := w.trust.ctx, w.trustGuard()
	w.gitGen++
	gen := w.gitGen
	w.gitReady = false
	path := w.set.GitPath
	proxy := w.opts.Proxy
	wslDistro := ""
	if !isRemote && w.isWindows() && w.ws != nil {
		if target, ok := wsl.ParsePath(w.ws.Root()); ok {
			wslDistro = target.Distro
		}
	}
	go func() {
		var env []string
		g := gitEnv{}
		if isRemote {
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				if resolved, err := remoteSess.ResolveEnv(ctx, remoteWSHandleID, shellEnvTimeout); err == nil {
					env = resolved
				}
			}()
			if g.err = check(); g.err == nil {
				g.bin, g.err = remoteSess.Git(ctx, remoteWSHandleID)
			}
			wg.Wait()
			g.env = env
		} else {
			env = w.resolveLoginEnvironment(ctx)
			g.env = env
			if g.err = check(); g.err == nil {
				if wslDistro != "" {
					g.bin, g.err = gitx.DetectWSLContext(ctx, env, wslDistro)
				}
				if wslDistro == "" || g.err != nil {
					g.bin, g.err = gitx.DetectContext(ctx, env, path)
				}
			}
		}
		if g.err == nil {
			if !isRemote {
				g.bin = g.bin.WithProxy(proxy)
			}
			g.path = g.bin.Path
		}
		w.updateLive(func() {
			if gen != w.gitGen || ctx.Err() != nil {
				return
			}
			w.gitEnv, w.gitReady = g, true
			if w.ws != nil {
				if !isRemote || w.index == nil {
					w.startIndex()
				}
				w.discoverRepos()
				if isRemote {
					w.startLSP()
				} else if !w.configureLSPInstaller(env) && w.lspInstallerCommandsReady() {
					w.startLSP()
				}
				if w.search.query != "" {
					w.runSearch()
				}
			}
		})
	}()
}

// fileIndex is the index of the folder's files the omnibar finds files
// in, and the worker keeping it: it refreshes the index as it starts, then
// applies the workspace's changes in their order, refreshing it again when
// they ask for it.
type fileIndex struct {
	ix    *search.Index
	multi *search.MultiIndex
	stop  context.CancelFunc
	mu    sync.Mutex
	queue [][]workspace.Change
	wake  chan struct{}
	gen   uint64
	ready bool
	err   error // Why the last refresh failed; nil once one succeeds.

	// What the output was last told, so that refreshes repeating it log
	// nothing new.
	loggedErr     string
	loggedSkipped int
}

// Full refreshes of the file index are paced, so that changes on disk
// that keep asking for one cannot keep listing the folder again: one
// starts at least indexRefreshGap after the one before, and after a
// failure the wait doubles up to indexRetryMax.
const (
	indexRefreshGap = 2 * time.Second
	indexRetryMax   = time.Minute
)

// refreshPacer says when the next full refresh of a file index may start.
// It is used by the index's worker alone.
type refreshPacer struct {
	retry time.Duration // The wait after the last failure; 0 after a success.
	next  time.Time
}

// done records a refresh that ended at now.
func (p *refreshPacer) done(now time.Time, failed bool) {
	if !failed {
		p.retry = 0
		p.next = now.Add(indexRefreshGap)
		return
	}
	p.retry = min(max(2*p.retry, 2*indexRefreshGap), indexRetryMax)
	p.next = now.Add(p.retry)
}

// wait is how long a refresh asked for at now waits to start.
func (p *refreshPacer) wait(now time.Time) time.Duration {
	return max(p.next.Sub(now), 0)
}

func (fi *fileIndex) refresh(ctx context.Context) error {
	if fi.multi != nil {
		return fi.multi.Refresh(ctx)
	}
	return fi.ix.Refresh(ctx)
}

func (fi *fileIndex) apply(changes []workspace.Change) {
	if fi.multi != nil {
		fi.multi.Apply(changes)
		return
	}
	fi.ix.Apply(changes)
}

// applyQueued applies the changes handed to the worker so far.
func (fi *fileIndex) applyQueued() {
	fi.mu.Lock()
	batches := fi.queue
	fi.queue = nil
	fi.mu.Unlock()
	for _, changes := range batches {
		fi.apply(changes)
	}
}

func (fi *fileIndex) len() int {
	if fi.multi != nil {
		return fi.multi.Len()
	}
	return fi.ix.Len()
}

func (fi *fileIndex) truncated() bool {
	if fi.multi != nil {
		return fi.multi.Truncated()
	}
	return fi.ix.Truncated()
}

// skipped is how many folders the index left out because they cannot be
// read, and the first of them.
func (fi *fileIndex) skipped() (int, string) {
	if fi.multi != nil {
		return fi.multi.Skipped()
	}
	return fi.ix.Skipped()
}

func (fi *fileIndex) needsRefresh() bool {
	if fi.multi != nil {
		return fi.multi.NeedsRefresh()
	}
	return fi.ix.NeedsRefresh()
}

func (fi *fileIndex) setRecent(paths []string) {
	if fi.multi != nil {
		fi.multi.SetRecent(paths)
		return
	}
	if fi.ix != nil {
		fi.ix.SetRecent(paths)
	}
}

func (fi *fileIndex) find(pattern string, limit int) []search.FileMatch {
	if fi.multi != nil {
		return fi.multi.Find(pattern, limit)
	}
	return fi.ix.Find(pattern, limit)
}

// startIndex indexes the folder open in the background, in place of the
// index of the one before, once Git is found.
func (w *Workbench) startIndex() {
	w.stopIndex()
	if w.ws == nil {
		return
	}
	w.indexGen++
	opts := search.IndexOptions{
		Workspace:      w.ws,
		PathStyle:      w.pathStyle(),
		Remote:         w.remoteSearchBackend(),
		Exclude:        slices.Concat(w.set.FilesExclude, w.set.SearchExclude),
		UseIgnoreFiles: w.set.SearchUseIgnore,
		WorkspaceOnly:  true,
	}
	if opts.Remote == nil {
		opts.Git, opts.GitBin, opts.Env, opts.GitTrust = w.searchGit()
		opts.Svn = svnClient(opts.GitTrust)
	}
	ctx, stop := context.WithCancel(context.Background())
	fi := &fileIndex{stop: stop, wake: make(chan struct{}, 1), gen: w.indexGen}
	if opts.Remote == nil && len(w.ws.Roots()) > 1 {
		fi.multi = search.NewMultiIndex(w.searchRoots(), opts)
		fi.multi.SetRecent(w.recent)
	} else {
		fi.ix = search.NewIndex(w.ws.Root(), opts)
		fi.ix.SetRecent(w.recent)
	}
	w.index = fi
	go w.runIndex(ctx, fi)
}

func (w *Workbench) stopIndex() {
	if w.index != nil {
		w.index.stop()
		w.index = nil
	}
}

// runIndex is fi's worker.
func (w *Workbench) runIndex(ctx context.Context, fi *fileIndex) {
	var pace refreshPacer
	indexed := func() {
		w.update(func() {
			if w.index == fi {
				w.omniIndexed()
				w.aiCompIndexed()
			}
		})
	}
	refresh := func() {
		start := time.Now()
		err := fi.refresh(ctx)
		if ctx.Err() != nil {
			return
		}
		took := time.Since(start)
		pace.done(time.Now(), err != nil)
		w.update(func() {
			if w.index != fi {
				return
			}
			fi.ready, fi.err = true, err
			w.logIndexRefresh(fi, took)
			w.omniIndexed()
			w.aiCompIndexed()
		})
	}
	refresh()
	for {
		select {
		case <-ctx.Done():
			return
		case <-fi.wake:
		}
		fi.applyQueued()
		if !fi.needsRefresh() {
			indexed()
			continue
		}
		if d := pace.wait(time.Now()); d > 0 {
			indexed()
			timer := time.NewTimer(d)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			fi.applyQueued()
		}
		refresh()
	}
}

// logIndexRefresh tells the output how the refresh of fi that took took
// went, leaving out what it was told already.
func (w *Workbench) logIndexRefresh(fi *fileIndex, took time.Duration) {
	if fi.err != nil {
		if msg := fi.err.Error(); msg != fi.loggedErr {
			fi.loggedErr = msg
			w.logf(outputApp, true, locales.OutputIndexFailed(msg))
		}
		return
	}
	fi.loggedErr = ""
	w.logf(outputApp, false, locales.OutputIndexBuilt(fi.len(), took.Round(time.Millisecond).String()))
	if count, first := fi.skipped(); count != fi.loggedSkipped {
		fi.loggedSkipped = count
		if count > 0 {
			w.logf(outputApp, false, locales.OutputIndexSkipped(count, first))
		}
	}
}

// indexChanges hands the workspace's changes to the index's worker.
func (w *Workbench) indexChanges(changes []workspace.Change) {
	fi := w.index
	if fi == nil {
		return
	}
	fi.mu.Lock()
	fi.queue = append(fi.queue, changes)
	fi.mu.Unlock()
	select {
	case fi.wake <- struct{}{}:
	default:
	}
}

// recentLimit is how many files opened lately the omnibar remembers.
const recentLimit = 50

// noteRecent puts path, relative to the folder, first among the files
// opened lately, which the omnibar shows first.
func (w *Workbench) noteRecent(path string) {
	if path == "" || w.ws == nil || !w.ws.Contains(path) {
		return
	}
	rel := w.relPath(path)
	w.recent = slices.DeleteFunc(w.recent, func(p string) bool { return p == rel })
	w.recent = slices.Insert(w.recent, 0, rel)
	if len(w.recent) > recentLimit {
		w.recent = w.recent[:recentLimit]
	}
	if w.index != nil {
		w.index.setRecent(w.recent)
	}
}
