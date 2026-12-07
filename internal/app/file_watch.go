package app

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

const (
	focusCheckInterval       = 500 * time.Millisecond
	tabActivateCheckInterval = 500 * time.Millisecond
)

type fileWatchSlot struct {
	path   string
	gen    uint64
	cancel context.CancelFunc
}

func watchFileKey(path string) string {
	clean := filepath.Clean(path)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func watchFileNameEqual(a, b string) bool {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func (w *Workbench) tabNeedsFileWatch(t *docTab) (string, string, bool) {
	if t == nil || t.path == "" || t.isUntitled() || t.isRemoteTab() {
		return "", "", false
	}
	switch t.kind {
	case kindSettings, kindSnippets, kindDiff, kindMerge, kindRevision, kindSelectionHistory:
		return "", "", false
	}
	if !filepath.IsAbs(t.path) {
		return "", "", false
	}
	needs := t.access != workspaceDocument || w.ws == nil || w.wsStop == nil || w.degraded || w.ws.WatchIgnored(t.path)
	if !needs {
		return "", "", false
	}
	clean := filepath.Clean(t.path)
	return watchFileKey(clean), clean, true
}

// syncFileWatches reconciles per-file watchers for open local tabs that are not
// covered by the workspace recursive watcher (standalone files, external files,
// workspace-watch-ignored files, or tabs opened while the workspace watch is
// degraded or absent).
func (w *Workbench) syncFileWatches() {
	if w.shutDown || w.opts.Watcher == nil {
		if len(w.fileWatches) > 0 {
			w.stopAllFileWatches(false)
		}
		return
	}
	var desired map[string]string
	for _, t := range w.tabs {
		key, clean, ok := w.tabNeedsFileWatch(t)
		if !ok {
			continue
		}
		if desired == nil {
			desired = make(map[string]string)
		}
		if _, exists := desired[key]; !exists {
			desired[key] = clean
		}
	}
	if len(desired) == 0 && len(w.fileWatches) == 0 {
		return
	}
	for key, slot := range w.fileWatches {
		if _, keep := desired[key]; !keep {
			slot.gen++
			if slot.cancel != nil {
				slot.cancel()
				slot.cancel = nil
			}
			delete(w.fileWatches, key)
		}
	}
	if len(desired) == 0 {
		return
	}
	if w.fileWatches == nil {
		w.fileWatches = make(map[string]*fileWatchSlot, len(desired))
	}
	for key, path := range desired {
		if _, exists := w.fileWatches[key]; !exists {
			w.startFileWatch(key, path)
		}
	}
}

func (w *Workbench) startFileWatch(key, path string) {
	if w.shutDown || w.opts.Watcher == nil {
		return
	}
	parentCtx := w.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	slot := &fileWatchSlot{path: path, gen: 1, cancel: cancel}
	w.fileWatches[key] = slot

	dir := filepath.Dir(path)
	base := filepath.Base(path)
	watch := w.opts.Watcher
	gen := slot.gen

	w.fileWatchJobs.Add(1)
	go func() {
		defer w.fileWatchJobs.Done()
		defer cancel()

		hintsOnly := false
		for ctx.Err() == nil {
			wt, err := watch(ctx, dir, workspace.WatchOptions{
				Recursive: false,
				HintsOnly: hintsOnly,
				Ignore: func(rel string, isDir bool) bool {
					p := cleanWatchPath(rel)
					if p == "." {
						return false
					}
					return isDir || !watchFileNameEqual(p, base)
				},
			})
			if err != nil {
				closeWatcher(wt)
				if ctx.Err() != nil {
					return
				}
				if !hintsOnly && errors.Is(err, workspace.ErrWatchLimit) {
					hintsOnly = true
					continue
				}
				w.clearFileWatchSlot(key, slot, gen)
				return
			}

			var nextErr error
			for {
				events, err := wt.Next(ctx)
				if err != nil {
					nextErr = err
					break
				}
				if fileWatchEventsMatch(events, base) && ctx.Err() == nil {
					w.updateLive(func() {
						if w.fileWatches[key] != slot || slot.gen != gen {
							return
						}
						w.checkTabsForLocalPath(path)
					})
				}
			}
			closeWatcher(wt)

			if ctx.Err() != nil {
				return
			}
			if !hintsOnly && errors.Is(nextErr, workspace.ErrWatchLimit) {
				hintsOnly = true
				continue
			}
			if errors.Is(nextErr, io.EOF) || errors.Is(nextErr, fs.ErrNotExist) {
				w.updateLive(func() {
					if w.fileWatches[key] == slot && slot.gen == gen {
						w.checkTabsForLocalPath(path)
					}
				})
			}
			w.clearFileWatchSlot(key, slot, gen)
			return
		}
	}()
}

func (w *Workbench) clearFileWatchSlot(key string, slot *fileWatchSlot, gen uint64) {
	w.updateLive(func() {
		if w.fileWatches[key] == slot && slot.gen == gen {
			delete(w.fileWatches, key)
		}
	})
}

func (w *Workbench) stopAllFileWatches(wait bool) {
	for key, slot := range w.fileWatches {
		slot.gen++
		if slot.cancel != nil {
			slot.cancel()
			slot.cancel = nil
		}
		delete(w.fileWatches, key)
	}
	if wait {
		w.fileWatchJobs.Wait()
	}
}

func fileWatchEventsMatch(events []workspace.WatchEvent, base string) bool {
	for _, ev := range events {
		if ev.Op == workspace.Hint && cleanWatchPath(ev.Path) == "." {
			return true
		}
		if watchFileNameEqual(cleanWatchPath(ev.Path), base) {
			return true
		}
		if ev.OldPath != "" && watchFileNameEqual(cleanWatchPath(ev.OldPath), base) {
			return true
		}
	}
	return false
}

func (w *Workbench) checkTabsForLocalPath(path string) {
	for _, t := range w.tabs {
		if t.isRemoteTab() || t.path == "" || !fsutil.EqualPath(t.path, path) {
			continue
		}
		w.checkTabFromExternalChange(t)
	}
}

func (w *Workbench) checkTabFromExternalChange(t *docTab) {
	if t == nil || t.path == "" {
		return
	}
	if t.kind == kindFailed && errors.Is(t.err, fs.ErrNotExist) {
		w.load(t, false)
		return
	}
	w.check(t)
}

func (w *Workbench) tabCheckableOnFocus(t *docTab) bool {
	if t == nil || t.path == "" || t.isUntitled() || t.stamp == (document.Stamp{}) {
		return false
	}
	switch t.kind {
	case kindLoading, kindFailed, kindSettings, kindSnippets, kindDiff, kindMerge, kindRevision, kindSelectionHistory:
		return false
	}
	return true
}

// checkOpenTabsOnFocus verifies open document tabs against disk when the window
// regains focus, catching external edits from CLI tools or agents even when a
// filesystem watcher missed or excluded the file.
func (w *Workbench) checkOpenTabsOnFocus() {
	if w.shutDown || (w.win == nil && w.updateFn == nil) {
		return
	}
	now := time.Now()
	if !w.lastFocusCheck.IsZero() && now.Sub(w.lastFocusCheck) < focusCheckInterval {
		return
	}
	w.lastFocusCheck = now

	type tabKey struct {
		access         documentAccess
		externalRemote bool
		path           string
	}
	seen := make(map[tabKey]bool)
	checkOnce := func(t *docTab) {
		if !w.tabCheckableOnFocus(t) {
			return
		}
		k := tabKey{access: t.access, externalRemote: t.externalRemote, path: t.path}
		if seen[k] {
			return
		}
		seen[k] = true
		w.check(t)
	}

	// Always check visible active tabs first; for remote SSH workspaces, limit
	// focus checks to visible tabs so regaining focus does not fan out RPCs.
	checkOnce(w.activeTabIn(0))
	if w.splitOpen {
		checkOnce(w.activeTabIn(1))
	}
	if w.isRemote() {
		return
	}
	hasDiff := false
	for _, t := range w.tabs {
		if t.kind == kindDiff {
			hasDiff = true
			continue
		}
		checkOnce(t)
	}
	if hasDiff && (w.ws == nil || w.wsStop == nil || w.degraded) {
		w.refreshDiffs()
	}
	if w.degraded && w.ws != nil {
		for dir := range w.tree.entries {
			w.listDir(dir)
		}
	}
}

func (w *Workbench) checkTabOnActivate(t *docTab) {
	if w.shutDown || (w.win == nil && w.updateFn == nil) || !w.tabCheckableOnFocus(t) {
		return
	}
	now := time.Now()
	if w.tabLastCheck != nil {
		if last, ok := w.tabLastCheck[t.id]; ok && now.Sub(last) < tabActivateCheckInterval {
			return
		}
	} else {
		w.tabLastCheck = make(map[int]time.Time)
	}
	w.tabLastCheck[t.id] = now
	w.check(t)
}
