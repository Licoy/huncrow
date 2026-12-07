package workspace

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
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

const maxCleanWatchDirs = 65536

var nodeModulesWatchGlob = excludeGlob{anyDepthName: "node_modules", dirOnly: true}

// watchIgnoreFilter evaluates WatchOptions.Ignore for a single watched
// directory, caching verified non-symlink directories so normal entries need
// only one Lstat instead of repeated full-path EvalSymlinks traversals.
type watchIgnoreFilter struct {
	w            *localBackend
	dir          string
	dirRel       string
	canonicalDir bool

	mu        sync.RWMutex
	cleanDirs map[string]struct{}
}

func (w *localBackend) newWatchIgnoreFilter(dir string) *watchIgnoreFilter {
	f := &watchIgnoreFilter{w: w, dir: dir}
	if dir == w.root {
		f.dirRel = "."
		f.canonicalDir = true
		f.cleanDirs = map[string]struct{}{".": {}}
		return f
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved == dir {
		if rel, err := filepath.Rel(w.root, dir); err == nil && filepath.IsLocal(rel) {
			f.dirRel = filepath.ToSlash(rel)
			f.canonicalDir = true
			f.cleanDirs = map[string]struct{}{".": {}}
		}
	}
	return f
}

func (f *watchIgnoreFilter) isCleanDir(rel string) bool {
	f.mu.RLock()
	_, ok := f.cleanDirs[rel]
	f.mu.RUnlock()
	return ok
}

func (f *watchIgnoreFilter) markCleanDir(rel string) {
	f.mu.Lock()
	if len(f.cleanDirs) < maxCleanWatchDirs {
		f.cleanDirs[rel] = struct{}{}
	}
	f.mu.Unlock()
}

func (f *watchIgnoreFilter) resetCleanDirs() {
	f.mu.Lock()
	clear(f.cleanDirs)
	f.cleanDirs["."] = struct{}{}
	f.mu.Unlock()
}

func (f *watchIgnoreFilter) ensureCleanDir(rel string) bool {
	if rel == "." || rel == "" {
		return true
	}
	if f.isCleanDir(rel) {
		return true
	}
	if !f.ensureCleanDir(path.Dir(rel)) {
		return false
	}
	full := appendComponent(f.dir, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return false
	}
	f.markCleanDir(rel)
	return true
}

func (f *watchIgnoreFilter) evictCleanDir(rel string) {
	if rel == "." || rel == "" {
		return
	}
	f.mu.RLock()
	_, existed := f.cleanDirs[rel]
	f.mu.RUnlock()
	if !existed {
		return
	}
	f.mu.Lock()
	if _, existed := f.cleanDirs[rel]; existed {
		delete(f.cleanDirs, rel)
		prefix := rel + "/"
		for k := range f.cleanDirs {
			if strings.HasPrefix(k, prefix) {
				delete(f.cleanDirs, k)
			}
		}
	}
	f.mu.Unlock()
}

func (f *watchIgnoreFilter) invalidateEvents(events []WatchEvent) {
	if !f.canonicalDir || len(events) == 0 {
		return
	}
	for _, ev := range events {
		if ev.Op == Modified {
			continue
		}
		if ev.Op == Hint && (ev.Path == "" || ev.Path == ".") {
			f.resetCleanDirs()
			return
		}
		if ev.Path != "" {
			f.evictCleanDir(path.Clean(ev.Path))
		}
		if ev.OldPath != "" {
			f.evictCleanDir(path.Clean(ev.OldPath))
		}
	}
}

func hasParentWatchComponent(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, "../") || strings.HasSuffix(rel, "/..") || strings.Contains(rel, "/../")
}

func (f *watchIgnoreFilter) ignore(rel string, isDir bool) bool {
	if !localWatchPath(rel) {
		return true
	}
	hasParent := hasParentWatchComponent(rel)
	if f.canonicalDir && !hasParent {
		cleanRel := path.Clean(rel)
		rootRel := cleanRel
		if f.dirRel != "." {
			if cleanRel == "." {
				rootRel = f.dirRel
			} else {
				rootRel = f.dirRel + "/" + cleanRel
			}
		}
		if f.w.watchIgnoredRel(rootRel, isDir) {
			return true
		}
		if cleanRel == "." {
			if info, err := os.Lstat(f.dir); err == nil && info.Mode()&fs.ModeSymlink == 0 {
				return false
			}
			_, ignored, err := f.w.watchEntry(f.dir, isDir)
			return err != nil || ignored
		}
		if f.ensureCleanDir(path.Dir(cleanRel)) {
			full := appendComponent(f.dir, filepath.FromSlash(cleanRel))
			info, err := os.Lstat(full)
			if err == nil && info.Mode()&fs.ModeSymlink == 0 {
				if info.IsDir() {
					f.markCleanDir(cleanRel)
				} else {
					f.evictCleanDir(cleanRel)
				}
				return false
			}
			f.evictCleanDir(cleanRel)
		}
		_, ignored, err := f.w.watchEntry(appendComponent(f.dir, filepath.FromSlash(rel)), isDir)
		return err != nil || ignored
	}
	local := filepath.FromSlash(rel)
	if f.w.watchIgnored(filepath.Join(f.dir, local), isDir) {
		return true
	}
	_, ignored, err := f.w.watchEntry(appendComponent(f.dir, local), isDir)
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
	if err != nil {
		return true
	}
	return w.watchIgnoredRel(filepath.ToSlash(rel), isDir)
}

func (w *localBackend) watchIgnoredRel(rel string, isDir bool) bool {
	return rel == ".." || strings.HasPrefix(rel, "../") ||
		strings.HasPrefix(rel, ".git/objects/") || (isDir && rel == ".git/objects") ||
		nodeModulesWatchGlob.matchesLiteralPrefix(rel, isDir) ||
		w.excluded(rel, isDir) || excludedByGlobs(w.watchGlobs, rel, isDir)
}
