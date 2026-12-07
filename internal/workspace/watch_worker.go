package workspace

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type watchWorker struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (r *watchRun) watchDirectories() {
	active := make(map[string]watchWorker)
	for r.ctx.Err() == nil {
		r.reconcileDirs(active)
		select {
		case <-r.dirsChanged:
		case <-r.ctx.Done():
		}
	}
	for _, worker := range active {
		<-worker.done
	}
}

func (r *watchRun) reconcileDirs(active map[string]watchWorker) {
	r.w.watch.mu.Lock()
	dirs := r.w.watch.dirs
	r.w.watch.mu.Unlock()
	for dir, worker := range active {
		if _, keep := dirs[dir]; !keep {
			worker.cancel()
			<-worker.done
			delete(active, dir)
		}
	}
	for dir := range dirs {
		if _, keep := active[dir]; !keep && r.ctx.Err() == nil {
			ctx, cancel := context.WithCancel(r.ctx)
			done := make(chan struct{})
			active[dir] = watchWorker{cancel: cancel, done: done}
			go func() {
				defer close(done)
				r.listen(ctx, dir, false)
			}()
		}
	}
}

// listen reports whether both recursive modes hit the adapter limit.
func (r *watchRun) listen(ctx context.Context, dir string, recursive bool) bool {
	filter := r.w.newWatchIgnoreFilter(dir)
	options := WatchOptions{
		Recursive: recursive,
		Ignore:    filter.ignore,
	}
	delays := [...]time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	attempt := 0
	for ctx.Err() == nil {
		read, err := r.readWatcher(ctx, dir, options, filter)
		if ctx.Err() != nil {
			return false
		}
		if recursive && errors.Is(err, ErrWatchLimit) {
			if options.HintsOnly {
				return true
			}
			options.HintsOnly = true
			attempt = 0
			continue
		}
		if read {
			attempt = 0
		}
		if attempt == len(delays) {
			r.publish(ctx, []Change{{Path: dir, Op: Hint, IsDir: true}})
			return false
		}
		timer := time.NewTimer(delays[attempt])
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
		attempt++
	}
	return false
}

func (r *watchRun) readWatcher(ctx context.Context, dir string, options WatchOptions, filter *watchIgnoreFilter) (read bool, err error) {
	if _, ignored, err := r.w.watchEntry(dir, true); err != nil || ignored {
		if err == nil {
			err = fmt.Errorf("workspace: watch directory %q is excluded", dir)
		}
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	watcher, err := r.w.watcher(ctx, dir, options)
	if watcher == nil {
		if err == nil {
			err = errors.New("workspace: watch adapter returned no watcher")
		}
		return false, err
	}
	defer func() {
		if err := watcher.Close(); err != nil {
			r.w.watch.mu.Lock()
			defer r.w.watch.mu.Unlock()
			r.w.watch.err = errors.Join(r.w.watch.err, fmt.Errorf("close watch %q: %w", dir, err))
		}
	}()
	if err != nil {
		return false, err
	}
	for ctx.Err() == nil {
		events, err := watcher.Next(ctx)
		if ctx.Err() == nil {
			filter.invalidateEvents(events)
			r.publish(ctx, r.w.watchChanges(dir, events, options.HintsOnly))
		}
		if err != nil {
			return read, err
		}
		read = true
	}
	return read, ctx.Err()
}
