//go:build !linux && !darwin

package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/workspace"
)

const pollWatchInterval = 150 * time.Millisecond

type pollWatcher struct {
	root     string
	opts     workspace.WatchOptions
	interval time.Duration

	mu        sync.Mutex
	snapshot  map[string]pollEntry
	closeOnce sync.Once
	stopCh    chan struct{}
}

func newRemoteWatcher(ctx context.Context, dir string, o workspace.WatchOptions) (workspace.Watcher, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fs.ErrInvalid
	}
	w := &pollWatcher{
		root:     dir,
		opts:     o,
		interval: pollWatchInterval,
		stopCh:   make(chan struct{}),
	}
	snap, err := scanWatchTree(ctx, dir, o)
	if err != nil {
		return nil, err
	}
	w.snapshot = snap
	return w, nil
}

func (w *pollWatcher) Next(ctx context.Context) ([]workspace.WatchEvent, error) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-w.stopCh:
			return nil, errors.New("watch closed")
		case <-ticker.C:
			if _, err := os.Stat(w.root); errors.Is(err, fs.ErrNotExist) {
				return []workspace.WatchEvent{{Op: workspace.Removed, Path: ".", IsDir: true}}, nil
			}
			next, err := scanWatchTree(ctx, w.root, w.opts)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
			w.mu.Lock()
			prev := w.snapshot
			w.snapshot = next
			w.mu.Unlock()

			events := diffPollSnapshots(prev, next, w.opts)
			if len(events) > 0 {
				return events, nil
			}
		}
	}
}

func (w *pollWatcher) Close() error {
	w.closeOnce.Do(func() { close(w.stopCh) })
	return nil
}
