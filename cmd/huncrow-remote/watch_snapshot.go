//go:build !linux

package main

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/Licoy/huncrow/internal/workspace"
)

type pollEntry struct {
	isDir   bool
	size    int64
	modNano int64
}

func scanWatchTree(ctx context.Context, root string, opts workspace.WatchOptions) (map[string]pollEntry, error) {
	snap := make(map[string]pollEntry)
	if !opts.Recursive {
		entries, err := os.ReadDir(root)
		if err != nil {
			return nil, err
		}
		for _, d := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			name := d.Name()
			isDir := d.IsDir()
			if opts.Ignore != nil && opts.Ignore(name, isDir) {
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

	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return nil
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		isSymlink := d.Type()&fs.ModeSymlink != 0
		isDir := d.IsDir()
		if opts.Ignore != nil && opts.Ignore(rel, isDir) {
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
