package workspace

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

type remoteWatchState struct {
	mu     sync.Mutex
	run    *remoteWatchRun
	closed bool
	err    error
}

type remoteWatchRun struct {
	ctx           context.Context
	cancel        context.CancelFunc
	batches       chan []Change
	callbacksDone chan struct{}
	inCallback    atomic.Bool
}

func (w *Workspace) remoteResolvePath(input string) (abs, rel string, err error) {
	if strings.IndexByte(input, 0) >= 0 {
		return "", "", outsidePath(input)
	}
	if input == "" || input == "." {
		return w.root, ".", nil
	}
	if w.style.IsAbs(input) {
		clean := w.style.Clean(input)
		if !w.style.Within(w.root, clean) {
			return "", "", outsidePath(input)
		}
		rel, err = w.style.Rel(w.root, clean)
		if err != nil || !w.style.IsLocal(rel) {
			return "", "", outsidePath(input)
		}
		return clean, rel, nil
	}
	if !w.style.IsLocal(input) {
		return "", "", outsidePath(input)
	}
	clean := w.style.Join(w.root, input)
	if !w.style.Within(w.root, clean) {
		return "", "", outsidePath(input)
	}
	rel, err = w.style.Rel(w.root, clean)
	if err != nil || !w.style.IsLocal(rel) {
		return "", "", outsidePath(input)
	}
	return clean, rel, nil
}

func (w *Workspace) remoteWatchIgnored(abs string, isDir bool) bool {
	if !w.style.Within(w.root, abs) {
		return true
	}
	rel, err := w.style.Rel(w.root, abs)
	if err != nil {
		return true
	}
	slash := w.style.ToSlash(rel)
	return slash == ".." || strings.HasPrefix(slash, "../") ||
		strings.HasPrefix(slash, ".git/objects/") || strings.Contains("/"+slash, "/node_modules/") ||
		(isDir && (slash == ".git/objects" || path.Base(slash) == "node_modules")) ||
		vcsMetadataWatchIgnored(slash, isDir) || excludedByGlobs(w.globs, slash, isDir)
}

func (w *Workspace) remoteNormalizeWatchPath(raw string, isDir bool) (abs string, ignored, ok bool) {
	if raw == "" || strings.IndexByte(raw, 0) >= 0 {
		return "", false, false
	}
	abs, _, err := w.remoteResolvePath(raw)
	if err != nil {
		return "", false, false
	}
	return abs, w.remoteWatchIgnored(abs, isDir), true
}

func (w *Workspace) remoteFilterChanges(events []Change) []Change {
	if len(events) == 0 {
		return nil
	}
	changes := make([]Change, 0, len(events))
	seen := make(map[string]struct{}, len(events))
	for i := len(events) - 1; i >= 0; i-- {
		event := events[i]
		if event.Op == Degraded {
			if _, dup := seen[""]; !dup {
				seen[""] = struct{}{}
				changes = append(changes, Change{Op: Degraded})
			}
			continue
		}
		if event.Op < Created || event.Op > Hint {
			continue
		}
		isDir := event.IsDir || event.Op == Hint
		abs, ignored, ok := w.remoteNormalizeWatchPath(event.Path, isDir)
		if !ok {
			continue
		}
		change := Change{Path: abs, Op: event.Op, IsDir: isDir}
		if event.Op == Renamed {
			oldAbs, oldIgnored, oldOK := w.remoteNormalizeWatchPath(event.OldPath, event.IsDir)
			switch {
			case !oldOK || (ignored && oldIgnored):
				continue
			case ignored:
				change.Path, change.Op = oldAbs, Removed
			case oldIgnored:
				change.Op = Created
			default:
				change.OldPath = oldAbs
			}
		} else if ignored {
			continue
		}
		if _, dup := seen[change.Path]; !dup {
			seen[change.Path] = struct{}{}
			changes = append(changes, change)
		}
	}
	slices.Reverse(changes)
	return changes
}

func (w *Workspace) remoteWatchStart(ctx context.Context, fn func([]Change)) error {
	if fn == nil {
		return errors.New("workspace: Watch requires an adapter and callback")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	w.remoteWatch.mu.Lock()
	if w.remoteWatch.closed {
		w.remoteWatch.mu.Unlock()
		return errors.New("workspace: watch is closed")
	}
	if run := w.remoteWatch.run; run != nil {
		select {
		case <-run.callbacksDone:
		default:
			w.remoteWatch.mu.Unlock()
			return errors.New("workspace: watch is already running")
		}
	}
	watchCtx, cancel := context.WithCancel(ctx)
	run := &remoteWatchRun{
		ctx:           watchCtx,
		cancel:        cancel,
		batches:       make(chan []Change, 16),
		callbacksDone: make(chan struct{}),
	}
	w.remoteWatch.run = run
	w.remoteWatch.mu.Unlock()

	deliver := func(batch []Change) {
		if watchCtx.Err() != nil {
			return
		}
		filtered := w.remoteFilterChanges(batch)
		if len(filtered) == 0 {
			return
		}
		select {
		case run.batches <- filtered:
		case <-watchCtx.Done():
		}
	}

	if err := w.backend.Watch(watchCtx, deliver); err != nil {
		cancel()
		close(run.callbacksDone)
		w.remoteWatch.mu.Lock()
		if w.remoteWatch.run == run {
			w.remoteWatch.run = nil
		}
		w.remoteWatch.mu.Unlock()
		return err
	}

	go run.dispatch(fn)
	return nil
}

func (r *remoteWatchRun) dispatch(fn func([]Change)) {
	defer close(r.callbacksDone)
	defer r.cancel()
	for {
		select {
		case <-r.ctx.Done():
			return
		case batch := <-r.batches:
			if r.ctx.Err() != nil {
				return
			}
			r.inCallback.Store(true)
			fn(batch)
			r.inCallback.Store(false)
		}
	}
}

func (w *Workspace) remoteWatchDirs(dirs []string) {
	w.remoteWatch.mu.Lock()
	closed := w.remoteWatch.closed
	w.remoteWatch.mu.Unlock()
	if closed {
		return
	}
	seen := make(map[string]struct{}, len(dirs))
	filtered := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		abs, ignored, ok := w.remoteNormalizeWatchPath(dir, true)
		if !ok || ignored {
			continue
		}
		if _, dup := seen[abs]; dup {
			continue
		}
		seen[abs] = struct{}{}
		filtered = append(filtered, abs)
	}
	w.backend.WatchDirs(filtered)
}

func (w *Workspace) remoteClose() error {
	w.remoteWatch.mu.Lock()
	alreadyClosed := w.remoteWatch.closed
	w.remoteWatch.closed = true
	run := w.remoteWatch.run
	w.remoteWatch.mu.Unlock()

	if run != nil {
		run.cancel()
	}
	var closeErr error
	if !alreadyClosed {
		closeErr = w.backend.Close()
	}
	if run != nil && !run.inCallback.Load() {
		<-run.callbacksDone
	}

	w.remoteWatch.mu.Lock()
	defer w.remoteWatch.mu.Unlock()
	if !alreadyClosed {
		w.remoteWatch.err = closeErr
	}
	return w.remoteWatch.err
}
