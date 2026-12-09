package workspace

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
)

// ChangeOp describes what changed in a workspace.
type ChangeOp uint8

const (
	Created ChangeOp = iota + 1
	Modified
	Removed
	Renamed
	Hint     // Path identifies a directory that should be listed again.
	Degraded // Only directories supplied by WatchDirs are watched. Path is empty.
)

// Change is a workspace notification with absolute paths.
type Change struct {
	Path    string
	Op      ChangeOp
	OldPath string // The original path of a Renamed change.
	IsDir   bool
}

// WatchEvent is an adapter notification with an operation from Created through
// Hint. Paths are slash-separated and relative to the watched directory. "."
// denotes that directory.
type WatchEvent struct {
	Op      ChangeOp
	Path    string
	OldPath string
	IsDir   bool
}

// Watcher reads events for a single subscription. Next must unblock when its
// context is canceled and report ErrWatchLimit when watching exceeds capacity.
// Workspace calls Next and Close serially.
type Watcher interface {
	Next(ctx context.Context) ([]WatchEvent, error)
	Close() error
}

// WatchOptions configure an adapter subscription. Ignore accepts slash-separated
// paths relative to the watched directory.
type WatchOptions struct {
	Recursive bool
	// HintsOnly requests directory hints and calls Ignore only for directories.
	// The adapter may report Removed for "." when the watched directory goes away.
	HintsOnly bool
	Ignore    func(rel string, isDir bool) bool
}

// WatchFunc opens a subscription. It must return promptly when ctx is canceled.
type WatchFunc func(ctx context.Context, dir string, o WatchOptions) (Watcher, error)

type watchState struct {
	mu     sync.Mutex
	dirs   map[string]struct{}
	mounts map[string]watchMount
	run    *watchRun
	closed bool
	err    error
}

// watchMount is a directory outside the workspace that a workspace link opens.
type watchMount struct {
	dir   string // Resolved directory.
	alias string // Absolute workspace path of the link.
}

type watchRun struct {
	w             *localBackend
	ctx           context.Context
	cancel        context.CancelFunc
	dirsChanged   chan struct{}
	mountsChanged chan struct{}
	batches       chan watchBatch
	workersDone   chan struct{}
	callbacksDone chan struct{}
	inCallback    atomic.Bool
}

type watchBatch struct {
	ctx     context.Context
	changes []Change
}

// Watch starts a background subscription that delivers batches serially.
// Only one call can be active at a time.
func (w *localBackend) Watch(ctx context.Context, fn func([]Change)) error {
	if w.watcher == nil || fn == nil {
		return errors.New("workspace: Watch requires an adapter and callback")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	w.watch.mu.Lock()
	if w.watch.closed {
		w.watch.mu.Unlock()
		return errors.New("workspace: watch is closed")
	}
	if run := w.watch.run; run != nil {
		select {
		case <-run.callbacksDone:
		default:
			w.watch.mu.Unlock()
			return errors.New("workspace: watch is already running")
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	run := &watchRun{
		w: w, ctx: ctx, cancel: cancel,
		dirsChanged:   make(chan struct{}, 1),
		mountsChanged: make(chan struct{}, 1),
		batches:       make(chan watchBatch),
		workersDone:   make(chan struct{}),
		callbacksDone: make(chan struct{}),
	}
	w.watch.run = run
	w.watch.mu.Unlock()

	go run.supervise()
	go run.dispatch(fn)
	return nil
}

// WatchDirs replaces the directory set used when recursive watching degrades.
// Directories outside the workspace that links open are watched recursively
// whenever they contain one of dirs.
func (w *localBackend) WatchDirs(dirs []string) {
	next := make(map[string]struct{}, len(dirs))
	mounts := make(map[string]watchMount)
	for _, dir := range dirs {
		if m, ok := w.linkedMount(dir); ok {
			mounts[m.alias+"\x00"+m.dir] = m
			continue
		}
		abs, ignored, err := w.watchEntry(dir, true)
		if err == nil && !ignored {
			next[abs] = struct{}{}
		}
	}
	w.watch.mu.Lock()
	defer w.watch.mu.Unlock()
	if w.watch.closed {
		return
	}
	w.watch.dirs = next
	w.watch.mounts = mounts
	if run := w.watch.run; run != nil {
		for _, changed := range []chan struct{}{run.dirsChanged, run.mountsChanged} {
			select {
			case changed <- struct{}{}:
			default:
			}
		}
	}
}

// linkedMount returns the directory outside the workspace that holds dir.
func (w *localBackend) linkedMount(dir string) (watchMount, bool) {
	p, err := w.fileRoot(dir)
	if err != nil {
		return watchMount{}, false
	}
	m := watchMount{dir: p.dir, alias: filepath.Join(w.root, p.mount)}
	if p.close() != nil || p.mount == "" || w.watchIgnoredRel(filepath.ToSlash(p.mount), true) {
		return watchMount{}, false
	}
	return m, true
}

// Close stops watching and waits for the adapter subscriptions to close.
// It can be called from a callback. A callback already in progress may finish
// after Close returns.
func (w *localBackend) Close() error {
	w.watch.mu.Lock()
	w.watch.closed = true
	run := w.watch.run
	w.watch.mu.Unlock()
	if run != nil {
		run.cancel()
		<-run.workersDone
		if !run.inCallback.Load() {
			<-run.callbacksDone
		}
	}

	w.watch.mu.Lock()
	defer w.watch.mu.Unlock()
	return w.watch.err
}

func (r *watchRun) dispatch(fn func([]Change)) {
	defer close(r.callbacksDone)
	defer r.cancel()
	for batch := range r.batches {
		r.inCallback.Store(true)
		if batch.ctx.Err() == nil {
			fn(batch.changes)
		}
		r.inCallback.Store(false)
	}
}

func (r *watchRun) publish(ctx context.Context, changes []Change) {
	if len(changes) > 0 {
		select {
		case r.batches <- watchBatch{ctx: ctx, changes: changes}:
		case <-ctx.Done():
		}
	}
}

func (r *watchRun) supervise() {
	defer close(r.batches)
	defer close(r.workersDone)
	var mounts sync.WaitGroup
	mounts.Go(r.watchMounts)
	defer mounts.Wait()
	if r.listen(r.ctx, r.w.root, r.w.root, true) {
		r.publish(r.ctx, []Change{{Op: Degraded}})
		r.watchDirectories()
	}
}
