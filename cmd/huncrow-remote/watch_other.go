//go:build !linux

package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/workspace"
)

const pollWatchInterval = 150 * time.Millisecond

type pollEntry struct {
	isDir   bool
	size    int64
	modNano int64
}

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
	snap, err := w.scan(ctx)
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
			next, err := w.scan(ctx)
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

func (w *pollWatcher) scan(ctx context.Context) (map[string]pollEntry, error) {
	snap := make(map[string]pollEntry)
	if !w.opts.Recursive {
		entries, err := os.ReadDir(w.root)
		if err != nil {
			return nil, err
		}
		for _, d := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			name := d.Name()
			isDir := d.IsDir()
			if w.opts.Ignore != nil && w.opts.Ignore(name, isDir) {
				continue
			}
			info, err := d.Info()
			if err != nil {
				continue
			}
			snap[name] = pollEntry{isDir: info.IsDir(), size: info.Size(), modNano: info.ModTime().UnixNano()}
		}
		return snap, nil
	}

	err := filepath.WalkDir(w.root, func(p string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return nil
		}
		if p == w.root {
			return nil
		}
		rel, err := filepath.Rel(w.root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		isSymlink := d.Type()&fs.ModeSymlink != 0
		isDir := d.IsDir()
		if w.opts.Ignore != nil && w.opts.Ignore(rel, isDir) {
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		snap[rel] = pollEntry{isDir: isDir && !isSymlink, size: info.Size(), modNano: info.ModTime().UnixNano()}
		if isSymlink && isDir {
			return filepath.SkipDir
		}
		return nil
	})
	return snap, err
}

func diffPollSnapshots(prev, next map[string]pollEntry, opts workspace.WatchOptions) []workspace.WatchEvent {
	var raw []workspace.WatchEvent
	for rel, cur := range next {
		old, existed := prev[rel]
		if !existed {
			raw = append(raw, workspace.WatchEvent{Op: workspace.Created, Path: rel, IsDir: cur.isDir})
		} else if cur.isDir != old.isDir || (!cur.isDir && (cur.size != old.size || cur.modNano != old.modNano)) {
			raw = append(raw, workspace.WatchEvent{Op: workspace.Modified, Path: rel, IsDir: cur.isDir})
		}
	}
	for rel, old := range prev {
		if _, exists := next[rel]; !exists {
			raw = append(raw, workspace.WatchEvent{Op: workspace.Removed, Path: rel, IsDir: old.isDir})
		}
	}
	if !opts.HintsOnly || len(raw) == 0 {
		return raw
	}
	seen := make(map[string]struct{})
	var hints []workspace.WatchEvent
	for _, ev := range raw {
		dir := ev.Path
		if !ev.IsDir {
			dir = path.Dir(ev.Path)
		}
		if dir == "" {
			dir = "."
		}
		if _, dup := seen[dir]; dup {
			continue
		}
		seen[dir] = struct{}{}
		hints = append(hints, workspace.WatchEvent{Op: workspace.Hint, Path: dir, IsDir: true})
	}
	return hints
}
