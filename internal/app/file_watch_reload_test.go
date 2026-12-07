package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

type fakeSingleFileWatcher struct {
	ch     chan []workspace.WatchEvent
	closed chan struct{}
	once   sync.Once
}

func newFakeSingleFileWatcher() *fakeSingleFileWatcher {
	return &fakeSingleFileWatcher{
		ch:     make(chan []workspace.WatchEvent, 8),
		closed: make(chan struct{}),
	}
}

func (f *fakeSingleFileWatcher) Next(ctx context.Context) ([]workspace.WatchEvent, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-f.closed:
		return nil, context.Canceled
	case ev := <-f.ch:
		return ev, nil
	}
}

func (f *fakeSingleFileWatcher) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func drainUpdates(t *testing.T, updates chan func(), cond func() bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for !cond() {
		select {
		case fn := <-updates:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for async update condition")
		}
	}
}

func TestManualReloadFileStates(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(filePath, []byte("package v1\n// line 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	updates := make(chan func(), 32)
	w := newTestWorkbench(t, "darwin")
	w.updateFn = func(fn func()) { updates <- fn }
	w.openWait = 0

	// Untitled and settings tabs cannot be reloaded from disk.
	untitled := w.newUntitledTab()
	if w.canReloadTab(untitled) {
		t.Fatal("untitled tab must not be reloadable")
	}

	tab := w.openExternalFile(filePath, false)
	drainUpdates(t, updates, func() bool { return tab.kind == kindText && tab.st != nil })
	if !w.canReloadTab(tab) {
		t.Fatal("opened file tab should be reloadable")
	}

	// 1. Clean and unchanged -> explicit "already up to date" toast.
	w.toasts = nil
	w.requestReloadTab(tab)
	drainUpdates(t, updates, func() bool { return len(w.toasts) > 0 })
	if w.toasts[0].Title != locales.ToastFileUpToDate(tab.name()) {
		t.Fatalf("unchanged toast = %q; want %q", w.toasts[0].Title, locales.ToastFileUpToDate(tab.name()))
	}

	// 2. Clean and modified externally -> reloads disk content, keeps caret, shows reloaded toast.
	tab.st.GoTo(editor.Pos{Line: 1, Col: 3})
	if err := os.WriteFile(filePath, []byte("package v2\n// line 2 updated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.toasts = nil
	w.requestReloadTab(tab)
	drainUpdates(t, updates, func() bool {
		return tab.st.Buffer.String() == "package v2\n// line 2 updated\n" && len(w.toasts) > 0
	})
	if pos := tab.st.CursorPos(); pos.Line != 1 || pos.Col != 3 {
		t.Fatalf("caret after reload = %+v; want Line:1 Col:3", pos)
	}
	if w.toasts[len(w.toasts)-1].Title != locales.ToastFileReloaded(tab.name()) {
		t.Fatalf("reloaded toast = %+v; want %q", w.toasts, locales.ToastFileReloaded(tab.name()))
	}

	// 3. Dirty tab -> prompts with Danger dialog; confirming discards local edits and loads disk.
	tab.st.Buffer.Set("unsaved local edit\n")
	if err := os.WriteFile(filePath, []byte("package v3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.toasts = nil
	w.requestReloadTab(tab)
	if w.ask == nil || !w.ask.open || !w.ask.danger {
		t.Fatalf("dirty reload should open danger confirmation dialog, got %+v", w.ask)
	}
	if tab.st.Buffer.String() != "unsaved local edit\n" {
		t.Fatal("dirty buffer must not be overwritten before confirmation")
	}
	confirm := w.ask.do
	w.ask = nil
	confirm()
	drainUpdates(t, updates, func() bool { return tab.st.Buffer.String() == "package v3\n" })
	if tab.dirty() || tab.conflict || tab.force {
		t.Fatalf("after confirmed reload: dirty=%v conflict=%v force=%v; want all false", tab.dirty(), tab.conflict, tab.force)
	}

	// 4. Clean and deleted externally -> marks tab deleted.
	if err := os.Remove(filePath); err != nil {
		t.Fatal(err)
	}
	w.requestReloadTab(tab)
	drainUpdates(t, updates, func() bool { return tab.deleted })

	// 5. Recreated after deletion -> manual reload clears deleted and loads new content.
	if err := os.WriteFile(filePath, []byte("package v4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.requestReloadTab(tab)
	drainUpdates(t, updates, func() bool { return !tab.deleted && tab.st != nil && tab.st.Buffer.String() == "package v4\n" })
}

func TestFocusAndActivateCheckExternalChanges(t *testing.T) {
	dir := t.TempDir()
	fileA := filepath.Join(dir, "a.txt")
	fileB := filepath.Join(dir, "b.txt")
	if err := os.WriteFile(fileA, []byte("a-v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("b-v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	updates := make(chan func(), 32)
	w := newTestWorkbench(t, "darwin")
	w.updateFn = func(fn func()) { updates <- fn }
	w.openWait = 0

	tabA := w.openExternalFile(fileA, false)
	drainUpdates(t, updates, func() bool { return tabA.kind == kindText && tabA.st != nil })
	tabB := w.openExternalFile(fileB, false)
	drainUpdates(t, updates, func() bool { return tabB.kind == kindText && tabB.st != nil })

	// External tool edits fileB while window is unfocused -> OnFocus check reloads it.
	if err := os.WriteFile(fileB, []byte("b-v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.checkOpenTabsOnFocus()
	drainUpdates(t, updates, func() bool { return tabB.st.Buffer.String() == "b-v2\n" })

	// External tool edits fileA -> switching to tabA via activate reloads it.
	if err := os.WriteFile(fileA, []byte("a-v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.activate(tabA.id, true)
	drainUpdates(t, updates, func() bool { return tabA.st.Buffer.String() == "a-v2\n" })

	// Dirty tab edited externally -> OnFocus marks conflict without overwriting local buffer.
	tabA.st.Buffer.Set("local edit\n")
	if err := os.WriteFile(fileA, []byte("a-v3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.lastFocusCheck = time.Time{} // bypass throttle for test
	w.checkOpenTabsOnFocus()
	drainUpdates(t, updates, func() bool { return tabA.conflict })
	if tabA.st.Buffer.String() != "local edit\n" {
		t.Fatalf("dirty tab overwritten on focus check: %q", tabA.st.Buffer.String())
	}

	// Tabs without a loaded disk baseline stamp must not be checked on focus or activation.
	unstamped := &docTab{id: w.nextID, kind: kindText, path: fileB}
	w.nextID++
	w.tabs = append(w.tabs, unstamped)
	if w.tabCheckableOnFocus(unstamped) {
		t.Fatal("tab with zero disk stamp must not be checkable on focus/activate")
	}
	w.activate(unstamped.id, false)
	if unstamped.checkGen != 0 {
		t.Fatalf("activate checked unstamped tab: checkGen=%d", unstamped.checkGen)
	}
}

func TestSingleFileWatcherForStandaloneAndIgnoredFiles(t *testing.T) {
	dir := t.TempDir()
	standalonePath := filepath.Join(dir, "agent-output.md")
	if err := os.WriteFile(standalonePath, []byte("initial\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var watchedDirs []string
	var activeWatcher *fakeSingleFileWatcher
	watchReady := make(chan struct{}, 4)

	updates := make(chan func(), 32)
	w := newTestWorkbench(t, "darwin")
	w.updateFn = func(fn func()) { updates <- fn }
	w.openWait = 0
	w.opts.Watcher = func(ctx context.Context, watchDir string, o workspace.WatchOptions) (workspace.Watcher, error) {
		if o.Recursive {
			return newFakeSingleFileWatcher(), nil
		}
		// Verify Ignore accepts the target file and rejects unrelated files/dirs.
		if o.Ignore != nil {
			if o.Ignore(".", true) {
				t.Errorf("single-file watch Ignore rejected '.'")
			}
			if o.Ignore(filepath.Base(standalonePath), false) && strings.EqualFold(watchDir, dir) {
				t.Errorf("single-file watch Ignore rejected target file %q", filepath.Base(standalonePath))
			}
			if !o.Ignore("unrelated.txt", false) {
				t.Errorf("single-file watch Ignore accepted unrelated file")
			}
			if !o.Ignore("subdir", true) {
				t.Errorf("single-file watch Ignore accepted subdirectory")
			}
		}
		fw := newFakeSingleFileWatcher()
		mu.Lock()
		watchedDirs = append(watchedDirs, watchDir)
		activeWatcher = fw
		mu.Unlock()
		watchReady <- struct{}{}
		return fw, nil
	}

	tab := w.openExternalFile(standalonePath, false)
	drainUpdates(t, updates, func() bool { return tab.kind == kindText && tab.st != nil })

	w.syncFileWatches()
	select {
	case <-watchReady:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for standalone file watcher")
	}

	// Simulate Codex / Claude Code writing new content and firing a file write event.
	if err := os.WriteFile(standalonePath, []byte("updated by agent\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	fw := activeWatcher
	mu.Unlock()
	fw.ch <- []workspace.WatchEvent{{Op: workspace.Modified, Path: filepath.Base(standalonePath)}}

	drainUpdates(t, updates, func() bool { return tab.st.Buffer.String() == "updated by agent\n" })

	// Closing the tab stops and removes the single-file watcher.
	w.closeTabs([]int{tab.id})
	if len(w.fileWatches) != 0 {
		t.Fatalf("expected fileWatches empty after closing tab, got %d", len(w.fileWatches))
	}
	select {
	case <-fw.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("expected single-file watcher closed after tab close")
	}

	// Workspace file in WatchExclude (dist/) also gets a single-file watcher, while
	// a normal workspace file does not duplicate the workspace watcher.
	wsRoot := attachTestWorkspace(t, w, map[string]string{
		"main.go":     "package main\n",
		"dist/out.js": "console.log(1)\n",
	})
	// Recreate workspace with defaultWorkspaceWatchExclude and active wsStop.
	w.closeWorkspace()
	ws, err := workspace.Open(wsRoot, workspace.Options{
		WatchExclude: defaultWorkspaceWatchExclude,
		Watcher:      w.opts.Watcher,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	w.ws = ws
	w.wsStop = func() {}

	normalTab := w.openFile(filepath.Join(wsRoot, "main.go"), false)
	drainUpdates(t, updates, func() bool { return normalTab.kind == kindText && normalTab.st != nil })
	w.syncFileWatches()
	if len(w.fileWatches) != 0 {
		t.Fatalf("normal watched workspace file should not add per-file watch, got %d", len(w.fileWatches))
	}

	distTab := w.openFile(filepath.Join(wsRoot, "dist", "out.js"), false)
	drainUpdates(t, updates, func() bool { return distTab.kind == kindText && distTab.st != nil })
	w.syncFileWatches()
	if len(w.fileWatches) != 1 {
		t.Fatalf("watch-excluded dist/ file should add per-file watch, got %d", len(w.fileWatches))
	}

	mu.Lock()
	gotDirs := len(watchedDirs)
	mu.Unlock()
	if gotDirs == 0 {
		t.Fatal("expected watcher to be invoked")
	}
}

func TestRefreshFileTreeRelistsAndChecksOpenTabs(t *testing.T) {
	updates := make(chan func(), 64)
	w := newTestWorkbench(t, "darwin")
	w.updateFn = func(fn func()) { updates <- fn }
	w.openWait = 0

	root := attachTestWorkspace(t, w, map[string]string{
		"a.go": "package v1\n",
	})
	w.listDir(root)
	drainUpdates(t, updates, func() bool { return w.tree.loaded(root) })

	tab := w.openFile(filepath.Join(root, "a.go"), false)
	drainUpdates(t, updates, func() bool { return tab.kind == kindText && tab.st != nil })

	// Externally add b.go and update a.go.
	if err := os.WriteFile(filepath.Join(root, "b.go"), []byte("package b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w.refreshFileTree()
	drainUpdates(t, updates, func() bool {
		hasB := false
		for _, e := range w.tree.entries[root] {
			if e.Name == "b.go" {
				hasB = true
			}
		}
		return hasB && tab.st.Buffer.String() == "package v2\n"
	})
}
