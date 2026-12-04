package app

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	stdpath "path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/snippets"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

type dirWatchState uint8

const (
	watchIdle     dirWatchState = iota // not started, or missing/rejected directory
	watchStarting                      // goroutine running, waiting for watch readiness
	watchReady                         // subscription active and healthy
	watchFailed                        // real watch error occurred; stopped
)

type dirWatchSlot struct {
	gen    uint64
	state  dirWatchState
	cancel context.CancelFunc
}

func (s *dirWatchSlot) active() bool {
	return s.state == watchStarting || s.state == watchReady
}

type dirWatchSpec struct {
	slot          *dirWatchSlot
	parentCtx     context.Context
	dir           string
	resolve       func() (string, bool, error)
	ignore        func(string, bool) bool
	fallbackHints bool
	guard         func() bool
	onReady       func()
	onBatch       func([]workspace.WatchEvent) func()
	onGone        func(sawRemove bool)
	onStop        func()
}

type clipboardUseKey struct {
	lang    string
	builtin bool
}

type snippetState struct {
	dirs            snippets.Dirs
	lib             *snippets.Library
	libDirs         snippets.Dirs
	libHash         [32]byte
	hasLibHash      bool
	problems        []snippets.Problem
	loggedProb      map[string]struct{}
	loadGen         uint64
	stateGen        uint64
	cancel          context.CancelFunc
	jobs            sync.WaitGroup
	watchJobs       sync.WaitGroup
	userRootWatch   dirWatchSlot
	userWatch       dirWatchSlot
	projRootWatch   dirWatchSlot
	projHuncrow     dirWatchSlot
	projSnipWatch   dirWatchSlot
	clipboardUseLib *snippets.Library
	clipboardUse    map[clipboardUseKey]bool
	picker          *snippetPickerState
	page            snippetsPageState
}

// snippetsDir returns the user snippet directory inside UserData, or "".
func (w *Workbench) snippetsDir() string {
	if w.opts.UserData == "" {
		return ""
	}
	return filepath.Join(w.opts.UserData, "snippets")
}

// snippetDirs returns the user and project directories passed to snippets.Load.
// Exposed on Workbench as a stable seam for snippet management features.
func (w *Workbench) snippetDirs() snippets.Dirs {
	var root string
	if w.ws != nil {
		root = w.ws.Root()
	}
	return snippets.Dirs{
		User:        w.snippetsDir(),
		ProjectRoot: root,
		Workspace:   w.ws,
	}
}

func sameProjectRoot(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	return fsutil.EqualPath(a, b)
}

func sameSnippetProject(a, b snippets.Dirs) bool {
	aRemote := a.Workspace != nil && a.Workspace.IsRemote()
	bRemote := b.Workspace != nil && b.Workspace.IsRemote()
	if aRemote != bRemote {
		return false
	}
	if aRemote {
		return a.Workspace.ID() == b.Workspace.ID()
	}
	return sameProjectRoot(a.ProjectRoot, b.ProjectRoot)
}

// snippetLibrary returns the currently loaded snippet library, or nil if no load has finished
// or the cached snapshot belongs to a different workspace root.
func (w *Workbench) snippetLibrary() *snippets.Library {
	lib := w.snippets.lib
	if lib == nil {
		return nil
	}
	if w.snippets.libDirs.ProjectRoot != "" && !sameSnippetProject(w.snippets.libDirs, w.snippetDirs()) {
		return nil
	}
	return lib
}

// snippetProblems returns a copy of the parse/read problems reported by the latest snippet load.
func (w *Workbench) snippetProblems() []snippets.Problem {
	return slices.Clone(w.snippets.problems)
}

func (w *Workbench) invalidateProjectSnippetsIfMismatch(nextRoot string) {
	if w.snippets.libDirs.ProjectRoot == "" || sameSnippetProject(w.snippets.libDirs, w.snippetDirs()) && sameProjectRoot(w.snippets.libDirs.ProjectRoot, nextRoot) {
		return
	}
	w.invalidateProjectSnippets()
}

// invalidateProjectSnippets drops a snapshot containing project-level snippets so
// closed or switched workspaces cannot expose stale candidates while reloading.
// loggedProb is intentionally retained so unresolved user-directory errors do not
// log again on every workspace switch.
func (w *Workbench) invalidateProjectSnippets() {
	if w.snippets.libDirs.ProjectRoot == "" {
		return
	}
	w.snippets.dirs.ProjectRoot = ""
	w.snippets.dirs.Workspace = nil
	w.snippets.lib = nil
	w.snippets.libDirs = snippets.Dirs{}
	w.snippets.hasLibHash = false
	w.snippets.problems = nil
	w.snippets.clipboardUseLib = nil
	w.snippets.clipboardUse = nil
	w.snippets.stateGen++
	w.invalidateCompletionsForSnippetChange()
}

// reloadSnippets asynchronously reloads built-in, user, and project snippets and
// commits only the latest generation back to the workbench thread.
func (w *Workbench) reloadSnippets() {
	if w.shutDown {
		return
	}
	if w.opts.Watcher != nil {
		w.watchSettings()
	}
	if w.snippets.cancel != nil {
		w.snippets.cancel()
		w.snippets.cancel = nil
	}
	w.snippets.loadGen++
	gen := w.snippets.loadGen
	dirs := w.snippetDirs()
	w.invalidateProjectSnippetsIfMismatch(dirs.ProjectRoot)
	w.snippets.dirs = dirs

	// Headless tests without Window/updateFn have no UI loop to deliver async updates,
	// so load synchronously without spawning background goroutines.
	if w.win == nil && w.updateFn == nil {
		lib, problems := snippets.Load(context.Background(), dirs)
		w.applyLoadedSnippets(dirs, lib, snippetLibraryHash(lib), problems)
		return
	}

	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	w.snippets.cancel = cancel
	w.snippets.jobs.Add(1)
	go func() {
		defer w.snippets.jobs.Done()
		defer cancel()
		lib, problems := snippets.Load(ctx, dirs)
		if ctx.Err() != nil {
			return
		}
		hash := snippetLibraryHash(lib)
		w.updateLive(func() {
			if gen != w.snippets.loadGen {
				return
			}
			w.snippets.cancel = nil
			w.applyLoadedSnippets(dirs, lib, hash, problems)
		})
	}()
}

// stopSnippets cancels in-flight snippet loads and watchers and waits for them
// (including adapter Done() release when supported) before shutdown finishes.
func (w *Workbench) stopSnippets() {
	w.snippets.loadGen++
	if w.snippets.cancel != nil {
		w.snippets.cancel()
		w.snippets.cancel = nil
	}
	w.stopDirWatch(&w.snippets.userRootWatch)
	w.watchingSettings = false
	w.stopDirWatch(&w.snippets.userWatch)
	w.stopProjectSnippetWatches()
	w.closeSnippetPicker()
	w.stopSnippetsPage()
	w.snippets.jobs.Wait()
	w.snippets.watchJobs.Wait()
}

func (w *Workbench) applyLoadedSnippets(dirs snippets.Dirs, lib *snippets.Library, hash [32]byte, problems []snippets.Problem) {
	if !sameSnippetProject(dirs, w.snippetDirs()) {
		return
	}
	unchanged := w.snippets.lib != nil && w.snippets.hasLibHash && hash == w.snippets.libHash
	w.snippets.libDirs = dirs
	w.snippets.problems = slices.Clone(problems)
	if !unchanged {
		w.snippets.lib = lib
		w.snippets.libHash = hash
		w.snippets.hasLibHash = true
		w.snippets.clipboardUseLib = nil
		w.snippets.clipboardUse = nil
		w.snippets.stateGen++
		w.invalidateCompletionsForSnippetChange()
	}

	nextLogged := make(map[string]struct{}, len(problems))
	for _, prob := range problems {
		key := snippetProblemKey(prob)
		if _, dup := nextLogged[key]; dup {
			continue
		}
		nextLogged[key] = struct{}{}
		if _, seen := w.snippets.loggedProb[key]; !seen {
			w.logf(outputApp, true, snippetProblemMessage(prob))
		}
	}
	w.snippets.loggedProb = nextLogged
	w.onSnippetsLibraryReloaded()
}

func snippetLibraryHash(lib *snippets.Library) [32]byte {
	if lib == nil {
		return [32]byte{}
	}
	h := sha256.New()
	var buf [8]byte
	writeInt := func(n int) {
		binary.LittleEndian.PutUint64(buf[:], uint64(n))
		h.Write(buf[:])
	}
	writeStrs := func(ss ...string) {
		writeInt(len(ss))
		for _, s := range ss {
			writeInt(len(s))
			h.Write([]byte(s))
		}
	}
	all := lib.All()
	writeInt(len(all))
	for _, s := range all {
		writeInt(int(s.Level))
		writeStrs(s.File, s.Name, s.Body, s.Description)
		writeStrs(s.Prefixes...)
		writeStrs(s.Languages...)
	}
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

func snippetProblemKey(p snippets.Problem) string {
	errStr := ""
	if p.Err != nil {
		errStr = p.Err.Error()
	}
	return fmt.Sprintf("%s\x00%s\x00%s", p.File, p.Name, errStr)
}

func snippetProblemMessage(p snippets.Problem) string {
	errStr := ""
	if p.Err != nil {
		errStr = p.Err.Error()
	}
	if p.Name != "" {
		return locales.SnippetsLoadEntryError(p.Name, p.File, errStr)
	}
	return locales.SnippetsLoadFileError(p.File, errStr)
}

func resolveSnippetLanguage(path, compLang string) string {
	return resolveSnippetLanguageWithStyle(path, compLang, fsutil.LocalStyle())
}

func resolveSnippetLanguageWithStyle(path, compLang string, style fsutil.PathStyle) string {
	if compLang != "" {
		return compLang
	}
	return snippets.LanguageForPathWithStyle(path, style)
}

func (w *Workbench) snippetLanguageForTab(t *docTab) string {
	if t == nil {
		return ""
	}
	lspLang := w.lspLanguageForPath(t.path)
	return resolveSnippetLanguageWithStyle(t.path, completionLanguageForPath(t.path, lspLang), w.pathStyle())
}

func isSnippetFileName(name string) bool {
	return isSnippetFileNameForOS(name, runtime.GOOS)
}

func isSnippetFileNameForOS(name, goos string) bool {
	if name == "" || strings.Contains(name, "/") {
		return false
	}
	if goos == "windows" && strings.Contains(name, `\`) {
		return false
	}
	ext := stdpath.Ext(name)
	return (ext == ".json" || ext == ".code-snippets") && len(name) > len(ext)
}

func cleanWatchPath(raw string) string {
	return cleanWatchPathForOS(raw, runtime.GOOS)
}

func cleanWatchPathForOS(raw, goos string) string {
	if goos == "windows" {
		raw = strings.ReplaceAll(raw, `\`, "/")
	}
	return stdpath.Clean(raw)
}

func closeWatcher(wt workspace.Watcher) {
	if wt == nil {
		return
	}
	_ = wt.Close()
	if done, ok := wt.(interface{ Done() <-chan struct{} }); ok {
		<-done.Done()
	}
}

func (w *Workbench) stopDirWatch(slot *dirWatchSlot) {
	slot.gen++
	slot.state = watchIdle
	if slot.cancel != nil {
		slot.cancel()
		slot.cancel = nil
	}
}

func (w *Workbench) finishDirWatch(gen uint64, slot *dirWatchSlot, state dirWatchState, guard func() bool, onStop func(), after func()) {
	w.updateLive(func() {
		if gen != slot.gen || (guard != nil && !guard()) {
			return
		}
		slot.state = state
		slot.cancel = nil
		if onStop != nil {
			onStop()
		}
		if after != nil {
			after()
		}
	})
}

func (w *Workbench) startDirWatch(spec dirWatchSpec) {
	if w.shutDown || w.opts.Watcher == nil || (spec.dir == "" && spec.resolve == nil) {
		return
	}
	w.stopDirWatch(spec.slot)
	parentCtx := spec.parentCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	gen := spec.slot.gen
	spec.slot.state = watchStarting
	spec.slot.cancel = cancel
	watch := w.opts.Watcher
	w.snippets.watchJobs.Add(1)
	go func() {
		defer w.snippets.watchJobs.Done()
		defer cancel()

		idle := func(after func()) {
			w.finishDirWatch(gen, spec.slot, watchIdle, spec.guard, spec.onStop, after)
		}
		fail := func(path string, err error) {
			msg := err.Error()
			w.finishDirWatch(gen, spec.slot, watchFailed, spec.guard, spec.onStop, func() {
				w.logf(outputApp, true, locales.FileWatchFailed(path, msg))
			})
		}

		dir := spec.dir
		hintsOnly := false
		for ctx.Err() == nil {
			if spec.resolve != nil {
				resolved, ok, err := spec.resolve()
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					if errors.Is(err, fs.ErrInvalid) {
						idle(nil)
					} else {
						fail(dir, err)
					}
					return
				}
				if !ok {
					idle(nil)
					return
				}
				dir = resolved
			}

			wt, err := watch(ctx, dir, workspace.WatchOptions{
				Recursive: false,
				HintsOnly: hintsOnly,
				Ignore:    spec.ignore,
			})
			if err != nil {
				closeWatcher(wt)
				if ctx.Err() != nil {
					return
				}
				if spec.fallbackHints && !hintsOnly && errors.Is(err, workspace.ErrWatchLimit) {
					hintsOnly = true
					continue
				}
				if errors.Is(err, context.Canceled) || errors.Is(err, fs.ErrNotExist) {
					idle(nil)
				} else {
					fail(dir, err)
				}
				return
			}

			if ctx.Err() == nil {
				degraded, logDir := hintsOnly, dir
				w.updateLive(func() {
					if gen != spec.slot.gen || (spec.guard != nil && !spec.guard()) {
						return
					}
					spec.slot.state = watchReady
					if degraded {
						w.logf(outputApp, false, locales.SnippetsWatchDegraded(logDir))
					}
					if spec.onReady != nil {
						spec.onReady()
					}
				})
			}

			sawGone := false
			var nextErr error
			for {
				events, err := wt.Next(ctx)
				if err != nil {
					nextErr = err
					break
				}
				for _, ev := range events {
					if ev.Op == workspace.Removed && cleanWatchPath(ev.Path) == "." {
						sawGone = true
					}
				}
				if fn := spec.onBatch(events); fn != nil && ctx.Err() == nil {
					w.updateLive(func() {
						if gen == spec.slot.gen && (spec.guard == nil || spec.guard()) {
							fn()
						}
					})
				}
			}
			closeWatcher(wt)

			if ctx.Err() != nil {
				return
			}
			if spec.fallbackHints && !hintsOnly && errors.Is(nextErr, workspace.ErrWatchLimit) {
				hintsOnly = true
				continue
			}
			switch {
			case errors.Is(nextErr, context.Canceled):
				idle(nil)
			case sawGone || errors.Is(nextErr, io.EOF) || errors.Is(nextErr, fs.ErrNotExist):
				gone := sawGone
				idle(func() {
					if spec.onGone != nil {
						spec.onGone(gone)
					}
				})
			default:
				fail(dir, nextErr)
			}
			return
		}
	}()
}

// watchUserDataRootIgnored restricts the non-recursive UserData root watch to
// settings.json, keybindings.json, and top-level lifecycle of snippets/.
func watchUserDataRootIgnored(relPath string, isDir bool) bool {
	p := cleanWatchPath(relPath)
	switch p {
	case ".", "snippets":
		return false
	case settingsFile, keybindingsFile:
		return isDir
	}
	return true
}

// watchSnippetsDirIgnored restricts a non-recursive snippets/ watch to direct
// *.json and *.code-snippets files matching internal/snippets' loader rules.
func watchSnippetsDirIgnored(relPath string, isDir bool) bool {
	p := cleanWatchPath(relPath)
	if p == "." {
		return false
	}
	if isDir {
		return true
	}
	return !isSnippetFileName(p)
}

func watchProjectRootForHuncrowIgnored(relPath string, isDir bool) bool {
	p := cleanWatchPath(relPath)
	return p != "." && p != ".huncrow"
}

func watchHuncrowDirForSnippetsIgnored(relPath string, isDir bool) bool {
	p := cleanWatchPath(relPath)
	return p != "." && p != "snippets"
}

func watchEventMatchesFile(ev workspace.WatchEvent, target string) bool {
	if ev.Op == workspace.Hint {
		return cleanWatchPath(ev.Path) == "."
	}
	return cleanWatchPath(ev.Path) == target || (ev.OldPath != "" && cleanWatchPath(ev.OldPath) == target)
}

type dirChildAction uint8

const (
	dirChildNone dirChildAction = iota
	dirChildStop
	dirChildRestart
)

func classifyChildWatchBatch(childName string, events []workspace.WatchEvent) (dirChildAction, bool) {
	action := dirChildNone
	reload := false
	for _, ev := range events {
		if ev.Op == workspace.Hint {
			p := cleanWatchPath(ev.Path)
			if p == "." || p == childName {
				action = dirChildRestart
				reload = true
			}
			continue
		}
		p := cleanWatchPath(ev.Path)
		oldP := ""
		if ev.OldPath != "" {
			oldP = cleanWatchPath(ev.OldPath)
		}
		if oldP == childName && p != childName {
			action = dirChildStop
			reload = true
		}
		if p != childName {
			continue
		}
		reload = true
		switch ev.Op {
		case workspace.Removed:
			action = dirChildStop
		case workspace.Created, workspace.Renamed:
			if ev.IsDir {
				action = dirChildRestart
			} else {
				action = dirChildStop
			}
		case workspace.Modified:
			action = dirChildRestart
		}
	}
	return action, reload
}

func watchSnippetsDirEventAffectsSnippets(ev workspace.WatchEvent) bool {
	if ev.Op == workspace.Hint {
		return cleanWatchPath(ev.Path) == "."
	}
	for _, raw := range []string{ev.Path, ev.OldPath} {
		if raw == "" {
			continue
		}
		p := cleanWatchPath(raw)
		if p == "." || isSnippetFileName(p) {
			return true
		}
	}
	return false
}

func (w *Workbench) startSnippetsLeafWatch(slot *dirWatchSlot, ctx context.Context, dirs snippets.Dirs, level snippets.Level, guard func() bool, restart bool) {
	if w.shutDown || w.opts.Watcher == nil || dirs.LevelDir(level) == "" || (guard != nil && !guard()) {
		return
	}
	if !restart && slot.active() {
		return
	}
	w.startDirWatch(dirWatchSpec{
		slot:          slot,
		parentCtx:     ctx,
		dir:           dirs.LevelDir(level),
		resolve:       func() (string, bool, error) { return snippets.WatchDir(dirs, level) },
		ignore:        watchSnippetsDirIgnored,
		fallbackHints: true,
		guard:         guard,
		onReady:       w.reloadSnippets,
		onBatch: func(events []workspace.WatchEvent) func() {
			if slices.ContainsFunc(events, watchSnippetsDirEventAffectsSnippets) {
				return w.reloadSnippets
			}
			return nil
		},
		onGone: func(sawRemove bool) {
			w.reloadSnippets()
			if sawRemove {
				w.startSnippetsLeafWatch(slot, ctx, dirs, level, guard, false)
			}
		},
	})
}

func (w *Workbench) onUserDataRootWatchReady() {
	w.startUserSnippetsWatch(false)
	w.reloadSnippets()
}

func (w *Workbench) handleUserSnippetsRootEvent(action dirChildAction, reload bool) {
	switch action {
	case dirChildStop:
		w.stopDirWatch(&w.snippets.userWatch)
	case dirChildRestart:
		w.startUserSnippetsWatch(true)
	}
	if reload {
		w.reloadSnippets()
	}
}

func (w *Workbench) startUserSnippetsWatch(restart bool) {
	w.startSnippetsLeafWatch(&w.snippets.userWatch, w.ctx, snippets.Dirs{User: w.snippetsDir()}, snippets.LevelUser, nil, restart)
}

func (w *Workbench) stopProjectSnippetWatches() {
	w.stopDirWatch(&w.snippets.projRootWatch)
	w.stopDirWatch(&w.snippets.projHuncrow)
	w.stopDirWatch(&w.snippets.projSnipWatch)
}

func (w *Workbench) childWatchBatch(child string, stop, restart func()) func([]workspace.WatchEvent) func() {
	return func(events []workspace.WatchEvent) func() {
		action, reload := classifyChildWatchBatch(child, events)
		if action == dirChildNone && !reload {
			return nil
		}
		return func() {
			switch action {
			case dirChildStop:
				stop()
			case dirChildRestart:
				restart()
			}
			if reload {
				w.reloadSnippets()
			}
		}
	}
}

func (w *Workbench) startProjectSnippetsWatch() {
	if w.ws == nil || w.ws.IsRemote() || w.ws.Root() == "" || w.shutDown || w.opts.Watcher == nil {
		return
	}
	wsRoot, wsGen, wsCtx := w.ws.Root(), w.wsGen, w.wsCtx
	guard := func() bool { return wsGen == w.wsGen }
	stopChildren := func() {
		w.stopDirWatch(&w.snippets.projHuncrow)
		w.stopDirWatch(&w.snippets.projSnipWatch)
	}
	w.startDirWatch(dirWatchSpec{
		slot:      &w.snippets.projRootWatch,
		parentCtx: wsCtx,
		dir:       wsRoot,
		ignore:    watchProjectRootForHuncrowIgnored,
		guard:     guard,
		onReady: func() {
			w.startHuncrowWatch(wsRoot, wsGen, wsCtx, false)
			w.reloadSnippets()
		},
		onBatch: w.childWatchBatch(".huncrow", stopChildren, func() {
			w.stopDirWatch(&w.snippets.projSnipWatch)
			w.startHuncrowWatch(wsRoot, wsGen, wsCtx, true)
		}),
		onStop: stopChildren,
		onGone: func(bool) { w.reloadSnippets() },
	})
}

func (w *Workbench) startHuncrowWatch(wsRoot string, wsGen uint64, wsCtx context.Context, restart bool) {
	if wsGen != w.wsGen || w.shutDown || w.opts.Watcher == nil || (!restart && w.snippets.projHuncrow.active()) {
		return
	}
	dirs := snippets.Dirs{ProjectRoot: wsRoot}
	guard := func() bool { return wsGen == w.wsGen }
	stopSnip := func() { w.stopDirWatch(&w.snippets.projSnipWatch) }
	w.startDirWatch(dirWatchSpec{
		slot:      &w.snippets.projHuncrow,
		parentCtx: wsCtx,
		dir:       filepath.Join(wsRoot, ".huncrow"),
		resolve:   func() (string, bool, error) { return snippets.ProjectParent(dirs) },
		ignore:    watchHuncrowDirForSnippetsIgnored,
		guard:     guard,
		onReady: func() {
			w.startSnippetsLeafWatch(&w.snippets.projSnipWatch, wsCtx, dirs, snippets.LevelProject, guard, false)
			w.reloadSnippets()
		},
		onBatch: w.childWatchBatch("snippets", stopSnip, func() {
			w.startSnippetsLeafWatch(&w.snippets.projSnipWatch, wsCtx, dirs, snippets.LevelProject, guard, true)
		}),
		onStop: stopSnip,
		onGone: func(sawRemove bool) {
			w.reloadSnippets()
			if sawRemove {
				w.startHuncrowWatch(wsRoot, wsGen, wsCtx, false)
			}
		},
	})
}

func (w *Workbench) projectSnippetsWatchHealthy() bool {
	return w.snippets.projRootWatch.state == watchReady &&
		w.snippets.projHuncrow.state != watchFailed &&
		w.snippets.projHuncrow.state != watchStarting &&
		w.snippets.projSnipWatch.state != watchFailed &&
		w.snippets.projSnipWatch.state != watchStarting
}

func (w *Workbench) shouldReloadProjectSnippetsOnChanges(changes []workspace.Change) bool {
	if w.ws == nil {
		return false
	}
	if !w.projectSnippetsWatchHealthy() {
		return changesAffectProjectSnippetsWithStyle(w.pathStyle(), w.remoteOS(), w.ws.Root(), changes)
	}
	return slices.ContainsFunc(changes, func(ch workspace.Change) bool {
		return ch.Op == workspace.Degraded
	})
}

func changesAffectProjectSnippets(wsRoot string, changes []workspace.Change) bool {
	return changesAffectProjectSnippetsWithStyle(fsutil.LocalStyle(), runtime.GOOS, wsRoot, changes)
}

func changesAffectProjectSnippetsWithStyle(style fsutil.PathStyle, targetOS, wsRoot string, changes []workspace.Change) bool {
	if wsRoot == "" {
		return false
	}
	huncrowDir := style.Clean(style.Join(wsRoot, ".huncrow"))
	snippetsDir := style.Clean(style.Join(huncrowDir, "snippets"))
	cleanRoot := style.Clean(wsRoot)
	for _, ch := range changes {
		switch ch.Op {
		case workspace.Degraded:
			return true
		case workspace.Hint:
			p := style.Clean(ch.Path)
			if style.Equal(p, cleanRoot) || style.Equal(p, huncrowDir) || style.Equal(p, snippetsDir) {
				return true
			}
			continue
		}
		for _, raw := range []string{ch.Path, ch.OldPath} {
			if raw == "" {
				continue
			}
			p := style.Clean(raw)
			if style.Equal(p, huncrowDir) || style.Equal(p, snippetsDir) ||
				(style.Equal(style.Dir(p), snippetsDir) && isSnippetFileNameForOS(style.Base(p), targetOS)) {
				return true
			}
		}
	}
	return false
}

func (w *Workbench) snippetsUseClipboard(lib *snippets.Library, lang string, builtin bool) bool {
	if lib == nil {
		return false
	}
	if w.snippets.clipboardUseLib != lib || w.snippets.clipboardUse == nil {
		w.snippets.clipboardUseLib = lib
		w.snippets.clipboardUse = make(map[clipboardUseKey]bool)
	}
	key := clipboardUseKey{lang: lang, builtin: builtin}
	if used, ok := w.snippets.clipboardUse[key]; ok {
		return used
	}
	used := lib.UsesVariable(lang, "CLIPBOARD", builtin)
	w.snippets.clipboardUse[key] = used
	return used
}

func leadingIndent(line string) string {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return line[:i]
}

func wordAtOffset(line string, col int, isWord func(rune) bool) string {
	if col < 0 {
		col = 0
	}
	if col > len(line) {
		col = len(line)
	}
	if isWord == nil {
		isWord = func(r rune) bool {
			return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
		}
	}
	start := col
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(line[:start])
		if size == 0 || !isWord(r) {
			break
		}
		start -= size
	}
	end := col
	for end < len(line) {
		r, size := utf8.DecodeRuneInString(line[end:])
		if size == 0 || !isWord(r) {
			break
		}
		end += size
	}
	return line[start:end]
}

func (w *Workbench) readClipboard() string {
	if w.readClipboardFn != nil {
		return w.readClipboardFn()
	}
	return w.services.ReadClipboard()
}

func (w *Workbench) buildSnippetVars(t *docTab, pos editor.Pos, currentLine, currentWord, selected string, includeClipboard bool) snippets.Vars {
	var filePath, wsRoot, lineComment string
	var blockComment [2]string
	if t != nil {
		filePath = t.path
		if t.st != nil && t.st.Buffer != nil {
			if edLang := t.st.Buffer.Language(); edLang != nil {
				lineComment = edLang.LineComment
				blockComment = edLang.BlockComment
			}
		}
	}
	if w.ws != nil {
		wsRoot = w.ws.Root()
	}
	clipboard := ""
	if includeClipboard {
		clipboard = w.readClipboard()
	}
	return snippets.Vars{
		FilePath:      filePath,
		WorkspaceRoot: wsRoot,
		PathStyle:     w.pathStyle(),
		CurrentLine:   currentLine,
		CurrentWord:   currentWord,
		LineIndex:     pos.Line,
		SelectedText:  selected,
		Clipboard:     clipboard,
		LineComment:   lineComment,
		BlockComment:  blockComment,
		Now:           time.Now(),
	}
}

func expandAndReindentSnippet(body string, vars snippets.Vars, lineIndent string, useTabs bool, tabSize int) (string, *editor.Snippet, bool) {
	expanded := snippets.Reindent(snippets.Expand(body, vars), lineIndent, useTabs, tabSize)
	parsed, err := editor.ParseSnippet(expanded)
	return expanded, parsed, err == nil
}
