package workspace

import (
	"path"
	"path/filepath"
	"strings"
)

func (w *localBackend) watchChanges(dir string, events []WatchEvent, hintsOnly bool) []Change {
	type slot struct {
		change Change
		alive  bool
	}
	slots := make([]slot, 0, len(events))
	index := make(map[string]int, len(events))
	for _, event := range events {
		if hintsOnly && event.Op == Removed && event.Path == "." {
			event.Op = Hint
		}
		change, ok := w.watchChange(dir, event)
		if !ok {
			continue
		}
		if prevIdx, exists := index[change.Path]; exists {
			change = mergeWatchChange(slots[prevIdx].change, change)
			slots[prevIdx].alive = false
		}
		index[change.Path] = len(slots)
		slots = append(slots, slot{change: change, alive: true})
	}
	changes := make([]Change, 0, len(index))
	for _, s := range slots {
		if s.alive {
			changes = append(changes, s.change)
		}
	}
	return changes
}

// mergeWatchChange combines consecutive events for the same path within one
// watcher batch. A trailing Modified after Created or Renamed (common on Linux
// inotify when a new file is created, written, and closed in one read) keeps
// the structural Created or Renamed op so consumers do not miss file creation
// or renames.
func mergeWatchChange(prev, cur Change) Change {
	if cur.Op == Modified && (prev.Op == Created || prev.Op == Renamed) {
		prev.IsDir = prev.IsDir || cur.IsDir
		return prev
	}
	return cur
}

func (w *localBackend) watchChange(dir string, event WatchEvent) (Change, bool) {
	if event.Op < Created || event.Op > Hint {
		return Change{}, false
	}
	isDir := event.IsDir || event.Op == Hint
	abs, ignored, ok := w.watchEventPath(dir, event.Path, isDir)
	if !ok {
		return Change{}, false
	}
	change := Change{Path: abs, Op: event.Op, IsDir: isDir}
	if event.Op != Renamed {
		return change, !ignored
	}

	old, oldIgnored, ok := w.watchEventPath(dir, event.OldPath, event.IsDir)
	switch {
	case !ok || (ignored && oldIgnored):
		return Change{}, false
	case ignored:
		change.Path, change.Op = old, Removed
	case oldIgnored:
		change.Op = Created
	default:
		change.OldPath = old
	}
	return change, true
}

func (w *localBackend) watchEventPath(dir, rel string, isDir bool) (string, bool, bool) {
	if !localWatchPath(rel) {
		return "", false, false
	}
	// Keep the original component order until link targets have been checked.
	abs, ignored, err := w.watchEntry(appendComponent(dir, filepath.FromSlash(rel)), isDir)
	return abs, ignored, err == nil
}

func (w *localBackend) ignoreWatchPath(dir, rel string, isDir bool) bool {
	if !localWatchPath(rel) {
		return true
	}
	local := filepath.FromSlash(rel)
	if w.watchIgnored(filepath.Join(dir, local), isDir) {
		return true
	}
	_, ignored, err := w.watchEntry(appendComponent(dir, local), isDir)
	return err != nil || ignored
}

func localWatchPath(rel string) bool {
	if !filepath.IsLocal(filepath.FromSlash(rel)) || strings.IndexByte(rel, 0) >= 0 {
		return false
	}
	// Reject drive-relative and rooted Windows paths on all platforms.
	for strings.HasPrefix(rel, "./") {
		rel = strings.TrimLeft(rel[2:], "/")
	}
	return !strings.HasPrefix(rel, "\\") && (len(rel) < 2 || rel[1] != ':')
}

func (w *localBackend) watchEntry(input string, isDir bool) (string, bool, error) {
	absolute, err := w.absolute(input)
	if err != nil {
		return "", false, err
	}
	entry, target, err := w.checkedPaths(absolute)
	if err != nil {
		return "", false, err
	}
	ignored := w.watchIgnored(entry, isDir) || (target != entry && w.watchIgnored(target, isDir))
	// A path containing ".." may resolve differently when a preceding
	// component is a link. Keep the checked path in that case.
	slash := filepath.ToSlash(absolute)
	if strings.Contains(slash, "/../") || strings.HasSuffix(slash, "/..") {
		return entry, ignored, nil
	}
	if rel, err := filepath.Rel(w.root, absolute); err == nil && filepath.IsLocal(rel) {
		alias := filepath.Join(w.root, rel)
		return alias, ignored || (alias != entry && w.watchIgnored(alias, isDir)), nil
	}
	return entry, ignored, nil
}

func (w *localBackend) watchIgnored(abs string, isDir bool) bool {
	rel, err := filepath.Rel(w.root, abs)
	rel = filepath.ToSlash(rel)
	return err != nil || rel == ".." || strings.HasPrefix(rel, "../") ||
		strings.HasPrefix(rel, ".git/objects/") || strings.Contains("/"+rel, "/node_modules/") ||
		(isDir && (rel == ".git/objects" || path.Base(rel) == "node_modules")) ||
		w.excluded(rel, isDir)
}
