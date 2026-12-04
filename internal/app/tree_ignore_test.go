package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestTreeIgnoredFilesDirsAndLazyChildren(t *testing.T) {
	w := newTestWorkbench(t, "")
	ws := filepath.FromSlash("/ws")

	// Non-git workspace has no ignored paths.
	if w.git.treeIsIgnored(filepath.Join(ws, "dist", "bundle.js")) {
		t.Fatal("non-git workspace should not mark paths ignored")
	}

	tRoot := gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: ws, Rel: ".", Initialized: true}
	rs := w.openRepoState(tRoot, &gitx.Repo{}, ws, ws, ".", ".")
	t.Cleanup(func() { w.closeAllRepos() })
	w.activateRepoState(rs)

	w.applyStatus(rs, statusResult{seq: 1, st: gitx.Status{
		Files: []gitx.FileStatus{
			{Path: "src/main.go", Index: '.', Worktree: 'M'},
		},
		Ignored: []string{"app.log", "dist", "sub/cache/"},
	}})

	for _, p := range []string{
		filepath.Join(ws, "app.log"),
		filepath.Join(ws, "dist"),
		filepath.Join(ws, "dist", "deep", "nested", "bundle.js"),
		filepath.Join(ws, "sub", "cache"),
		filepath.Join(ws, "sub", "cache", "entry.bin"),
	} {
		if !w.git.treeIsIgnored(p) {
			t.Errorf("treeIsIgnored(%q) = false; want true", p)
		}
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		if !w.git.treeIsIgnored(filepath.Join(ws, "DIST", "Deep", "Bundle.JS")) {
			t.Error("expected case-insensitive ignored match on darwin/windows")
		}
	}
	for _, p := range []string{
		"",
		ws,
		filepath.Join(ws, "src"),
		filepath.Join(ws, "src", "main.go"),
		filepath.Join(ws, "sub"),
		filepath.Join(ws, "dist2", "bundle.js"),
	} {
		if w.git.treeIsIgnored(p) {
			t.Errorf("treeIsIgnored(%q) = true; want false", p)
		}
	}

	// Closing the repository clears ignored state completely.
	w.closeRepoState(rs)
	if w.git.treeIsIgnored(filepath.Join(ws, "dist", "bundle.js")) || len(w.git.treeIgnored) != 0 {
		t.Fatalf("closing repo left stale ignored state: %v", w.git.treeIgnored)
	}
}

func TestTreeIgnoredEnclosingRepo(t *testing.T) {
	t.Run("subdir inside enclosing repo", func(t *testing.T) {
		w := newTestWorkbench(t, "")
		repoRoot := filepath.FromSlash("/repo")
		ws := filepath.Join(repoRoot, "apps", "web")
		target := gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: repoRoot, Rel: ".", Initialized: true}
		rs := w.openRepoState(target, &gitx.Repo{}, ws, repoRoot, "apps/web", ".")
		t.Cleanup(func() { w.closeAllRepos() })
		w.activateRepoState(rs)

		w.applyStatus(rs, statusResult{seq: 1, st: gitx.Status{
			Ignored: []string{"apps/web/dist", "apps/web/.env.local", "apps/api/dist"},
		}})

		if !w.git.treeIsIgnored(filepath.Join(ws, "dist")) {
			t.Fatal("apps/web/dist should be ignored")
		}
		if !w.git.treeIsIgnored(filepath.Join(ws, "dist", "chunk.js")) {
			t.Fatal("apps/web/dist/chunk.js should be ignored")
		}
		if !w.git.treeIsIgnored(filepath.Join(ws, ".env.local")) {
			t.Fatal("apps/web/.env.local should be ignored")
		}
		if w.git.treeIsIgnored(filepath.Join(ws, "src", "index.ts")) {
			t.Fatal("apps/web/src/index.ts should not be ignored")
		}
		if w.git.treeIsIgnored(filepath.Join(repoRoot, "apps", "api", "dist", "out.js")) {
			t.Fatal("sibling ignored path outside wsRoot should not be indexed")
		}
	})

	t.Run("workspace root ignored by enclosing repo", func(t *testing.T) {
		for _, ignoredEntry := range []string{"apps/web", "apps"} {
			t.Run(ignoredEntry, func(t *testing.T) {
				w := newTestWorkbench(t, "")
				repoRoot := filepath.FromSlash("/repo")
				ws := filepath.Join(repoRoot, "apps", "web")
				target := gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: repoRoot, Rel: ".", Initialized: true}
				rs := w.openRepoState(target, &gitx.Repo{}, ws, repoRoot, "apps/web", ".")
				t.Cleanup(func() { w.closeAllRepos() })
				w.activateRepoState(rs)

				w.applyStatus(rs, statusResult{seq: 1, st: gitx.Status{
					Ignored: []string{ignoredEntry},
				}})

				if !w.git.treeIsIgnored(filepath.Join(ws, "index.ts")) {
					t.Fatalf("file under ignored wsRoot (%q) should be ignored", ignoredEntry)
				}
				if !w.git.treeIsIgnored(filepath.Join(ws, "src", "deep.ts")) {
					t.Fatalf("nested file under ignored wsRoot (%q) should be ignored", ignoredEntry)
				}
			})
		}
	})
}

func TestTreeIgnoredMultiRepoIsolation(t *testing.T) {
	w := newTestWorkbench(t, "")
	ws := filepath.FromSlash("/ws")
	rootA := filepath.Join(ws, "apps", "a")
	rootB := filepath.Join(ws, "apps", "b")
	subOpenRoot := filepath.Join(ws, "libs", "ui")
	subClosedRoot := filepath.Join(ws, "libs", "closed")

	tParent := gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: ws, Rel: ".", Initialized: true}
	tA := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: rootA, Rel: "apps/a", Parent: ws, Initialized: true}
	tB := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: rootB, Rel: "apps/b", Parent: ws, Initialized: true}
	tSubOpen := gitx.DiscoveredRepo{Kind: gitx.RepoSubmodule, Root: subOpenRoot, Rel: "libs/ui", Parent: ws, Initialized: true}
	tSubClosed := gitx.DiscoveredRepo{Kind: gitx.RepoSubmodule, Root: subClosedRoot, Rel: "libs/closed", Parent: ws, Initialized: false}

	rsParent := w.openRepoState(tParent, &gitx.Repo{}, ws, ws, ".", ".")
	rsA := w.openRepoState(tA, &gitx.Repo{}, ws, rootA, ".", "apps/a")
	rsB := w.openRepoState(tB, &gitx.Repo{}, ws, rootB, ".", "apps/b")
	rsSubOpen := w.openRepoState(tSubOpen, &gitx.Repo{}, ws, subOpenRoot, ".", "libs/ui")
	t.Cleanup(func() { w.closeAllRepos() })

	w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{tParent, tA, tB, tSubOpen, tSubClosed}}
	w.activateRepoState(rsParent)

	// Parent ignores:
	// - apps/a (directly matching open nested repo root)
	// - apps (ancestor containing open nested repos apps/a, apps/b and non-repo apps/junk)
	// - libs/ui (open submodule)
	// - libs/closed (unopened submodule)
	// Child repo apps/a ignores its own dist/.
	w.applyStatus(rsParent, statusResult{seq: 1, st: gitx.Status{
		Ignored: []string{"apps", "apps/a", "libs/ui", "libs/closed"},
	}})
	w.applyStatus(rsA, statusResult{seq: 1, st: gitx.Status{
		Ignored: []string{"dist"},
	}})
	w.applyStatus(rsB, statusResult{seq: 1, st: gitx.Status{}})
	w.applyStatus(rsSubOpen, statusResult{seq: 1, st: gitx.Status{
		Ignored: []string{"coverage"},
	}})

	// Open nested repos and submodules are protected from parent ignore rules.
	for _, p := range []string{
		rootA,
		filepath.Join(rootA, "main.go"),
		rootB,
		filepath.Join(rootB, "service.go"),
		subOpenRoot,
		filepath.Join(subOpenRoot, "button.go"),
	} {
		if w.git.treeIsIgnored(p) {
			t.Errorf("open child repo path %q should not be ignored by parent", p)
		}
	}

	// Child repo's own ignore rules apply inside its subtree.
	for _, p := range []string{
		filepath.Join(rootA, "dist"),
		filepath.Join(rootA, "dist", "bundle.js"),
		filepath.Join(subOpenRoot, "coverage", "index.html"),
	} {
		if !w.git.treeIsIgnored(p) {
			t.Errorf("child repo ignored path %q should be ignored", p)
		}
	}

	// Parent ignore still applies to non-repo paths under apps/ and unopened submodules.
	for _, p := range []string{
		filepath.Join(ws, "apps"),
		filepath.Join(ws, "apps", "junk", "tmp.txt"),
		subClosedRoot,
		filepath.Join(subClosedRoot, "file.txt"),
	} {
		if !w.git.treeIsIgnored(p) {
			t.Errorf("parent ignored path %q should be ignored", p)
		}
	}
}

func TestTreeIgnoredRefreshOnGitignoreChange(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	repo, root, _ := initTempGitAt(t, dir, map[string]string{
		"main.go": "package main\n",
	})

	genLog := filepath.Join(root, "gen.log")
	outDeep := filepath.Join(root, "out", "deep", "a.js")
	if err := os.WriteFile(genLog, []byte("log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(outDeep), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outDeep, []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := newTestWorkbench(t, "")
	target := gitx.DiscoveredRepo{Kind: gitx.RepoEnclosing, Root: root, Rel: ".", Initialized: true}
	rs := w.openRepoState(target, repo, root, root, ".", ".")
	t.Cleanup(func() { w.closeAllRepos() })
	w.activateRepoState(rs)

	// Step 1: Before .gitignore, both paths are untracked and not ignored.
	w.applyStatus(rs, rs.read(t.Context(), repo))
	if w.git.treeIsIgnored(genLog) || w.git.treeIsIgnored(filepath.Join(root, "out")) || w.git.treeIsIgnored(outDeep) {
		t.Fatal("paths should not be ignored before .gitignore exists")
	}
	if got := w.git.treeFileMark(genLog); got.kind != markAdded {
		t.Fatalf("before .gitignore: treeFileMark(gen.log) = %+v; want markAdded", got)
	}

	// Step 2: Add ignore rules via repo.Ignore and refresh status.
	if err := repo.Ignore(t.Context(), "*.log", "out/"); err != nil {
		t.Fatal(err)
	}
	w.applyStatus(rs, rs.read(t.Context(), repo))
	if !w.git.treeIsIgnored(genLog) || !w.git.treeIsIgnored(filepath.Join(root, "out")) || !w.git.treeIsIgnored(outDeep) {
		t.Fatal("paths should be ignored after updating .gitignore")
	}
	if got := w.git.treeFileMark(genLog); got.kind != markNone {
		t.Fatalf("ignored file should have no Git change mark, got %+v", got)
	}
	if got := w.git.treeDirMark(filepath.Join(root, "out")); got != markNone {
		t.Fatalf("ignored dir should have no Git change mark, got %v", got)
	}

	// Step 3: Remove ignore rules from .gitignore and refresh status.
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	w.applyStatus(rs, rs.read(t.Context(), repo))
	if w.git.treeIsIgnored(genLog) || w.git.treeIsIgnored(filepath.Join(root, "out")) || w.git.treeIsIgnored(outDeep) {
		t.Fatal("paths should no longer be ignored after clearing .gitignore")
	}
	if got := w.git.treeFileMark(genLog); got.kind != markAdded {
		t.Fatalf("after clearing .gitignore: treeFileMark(gen.log) = %+v; want markAdded", got)
	}
}

func TestResolveTreeRowStylePrecedence(t *testing.T) {
	for _, pal := range []struct {
		name string
		p    *theme.Palette
	}{
		{"light", &theme.Light},
		{"dark", &theme.Dark},
	} {
		t.Run(pal.name, func(t *testing.T) {
			p := pal.p
			if p.TreeIgnored() == p.Text {
				t.Fatalf("TreeIgnored color %v should differ from primary Text %v", p.TreeIgnored(), p.Text)
			}

			// 1. Default file and directory.
			if got := resolveTreeRowStyle(p, false, markNone, false, false, false); got != (treeRowStyle{textColor: p.Text}) {
				t.Errorf("default file = %+v; want Text", got)
			}
			if got := resolveTreeRowStyle(p, true, markNone, false, false, false); got != (treeRowStyle{textColor: p.Text}) {
				t.Errorf("default dir = %+v; want Text", got)
			}

			// 2. Ignored file and directory (dimmed text + dimmed icon).
			wantIgn := treeRowStyle{textColor: p.TreeIgnored(), dimIcon: true}
			if got := resolveTreeRowStyle(p, false, markNone, true, false, false); got != wantIgn {
				t.Errorf("ignored file = %+v; want %+v", got, wantIgn)
			}
			if got := resolveTreeRowStyle(p, true, markNone, true, false, false); got != wantIgn {
				t.Errorf("ignored dir = %+v; want %+v", got, wantIgn)
			}

			// 3. Git status takes precedence over ignored (no dimming).
			for _, tc := range []struct {
				kind markKind
				want treeRowStyle
			}{
				{markAdded, treeRowStyle{textColor: p.Added}},
				{markModified, treeRowStyle{textColor: p.Modified}},
				{markDeleted, treeRowStyle{textColor: p.Deleted}},
				{markConflict, treeRowStyle{textColor: p.Deleted}},
			} {
				if got := resolveTreeRowStyle(p, false, tc.kind, true, false, false); got != tc.want {
					t.Errorf("file kind=%v with ignored = %+v; want %+v", tc.kind, got, tc.want)
				}
				if got := resolveTreeRowStyle(p, true, tc.kind, true, false, false); got != (treeRowStyle{textColor: p.Text}) {
					t.Errorf("dir kind=%v with ignored = %+v; want Text without dimIcon", tc.kind, got)
				}
			}

			// 4. Selected overrides text color to AccentText + bold; ignored without status keeps dimIcon.
			if got := resolveTreeRowStyle(p, false, markNone, true, true, false); got != (treeRowStyle{textColor: p.AccentText, bold: true, dimIcon: true}) {
				t.Errorf("selected ignored file = %+v", got)
			}
			if got := resolveTreeRowStyle(p, true, markNone, true, true, false); got != (treeRowStyle{textColor: p.AccentText, bold: true, dimIcon: true}) {
				t.Errorf("selected ignored dir = %+v", got)
			}
			if got := resolveTreeRowStyle(p, false, markModified, true, true, false); got != (treeRowStyle{textColor: p.AccentText, bold: true, dimIcon: false}) {
				t.Errorf("selected modified file = %+v", got)
			}

			// 5. Dirty unsaved editor tab takes highest text precedence.
			if got := resolveTreeRowStyle(p, false, markNone, true, false, true); got != (treeRowStyle{textColor: p.AccentText, dimIcon: true}) {
				t.Errorf("dirty ignored file = %+v", got)
			}
			if got := resolveTreeRowStyle(p, false, markModified, false, false, true); got != (treeRowStyle{textColor: p.AccentText}) {
				t.Errorf("dirty modified file = %+v", got)
			}
		})
	}
}

type stubDirWatcher struct {
	events chan []workspace.WatchEvent
	closed chan struct{}
	once   sync.Once
}

func newStubDirWatcher() *stubDirWatcher {
	return &stubDirWatcher{
		events: make(chan []workspace.WatchEvent, 4),
		closed: make(chan struct{}),
	}
}

func (s *stubDirWatcher) Next(ctx context.Context) ([]workspace.WatchEvent, error) {
	select {
	case ev := <-s.events:
		return ev, nil
	case <-s.closed:
		return nil, context.Canceled
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *stubDirWatcher) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}

func TestWatchGitDirIncludesInfoExclude(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	repo, _, _ := initTempGitAt(t, dir, map[string]string{"a.txt": "1\n"})
	infoDir := filepath.Join(repo.CommonDir(), "info")

	t.Run("info/exclude refreshes status without marking history dirty", func(t *testing.T) {
		var mu sync.Mutex
		watchers := map[string]*stubDirWatcher{}
		infoRegistered := make(chan struct{})
		refreshed := make(chan struct{}, 4)

		w := newTestWorkbench(t, "")
		w.opts.Watcher = func(_ context.Context, watchDir string, o workspace.WatchOptions) (workspace.Watcher, error) {
			if filepath.Clean(watchDir) == filepath.Clean(infoDir) && o.Recursive {
				t.Errorf("info dir watch should be non-recursive")
			}
			sw := newStubDirWatcher()
			mu.Lock()
			watchers[filepath.Clean(watchDir)] = sw
			mu.Unlock()
			if filepath.Clean(watchDir) == filepath.Clean(infoDir) {
				close(infoRegistered)
			}
			return sw, nil
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		sched := gitx.NewScheduler(func(context.Context) {
			select {
			case refreshed <- struct{}{}:
			default:
			}
		})
		defer sched.Close()

		rs := &repoState{repo: repo, ctx: ctx, cancel: cancel, sched: sched}
		w.watchGitDir(rs)

		select {
		case <-infoRegistered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for info directory watch registration")
		}

		mu.Lock()
		infoWatcher := watchers[filepath.Clean(infoDir)]
		mu.Unlock()
		infoWatcher.events <- []workspace.WatchEvent{{Op: workspace.Modified, Path: "exclude"}}

		select {
		case <-refreshed:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for refresh after info/exclude change")
		}
		if rs.historyDirty.Load() {
			t.Fatal("info/exclude change should not mark historyDirty")
		}
	})

	t.Run("missing info directory does not disrupt gitDir watch", func(t *testing.T) {
		var mu sync.Mutex
		watchers := map[string]*stubDirWatcher{}
		gitDirRegistered := make(chan struct{})
		refreshed := make(chan struct{}, 4)

		w := newTestWorkbench(t, "")
		w.opts.Watcher = func(_ context.Context, watchDir string, _ workspace.WatchOptions) (workspace.Watcher, error) {
			if strings.EqualFold(filepath.Clean(watchDir), filepath.Clean(infoDir)) {
				return nil, errors.New("missing info dir")
			}
			sw := newStubDirWatcher()
			mu.Lock()
			watchers[filepath.Clean(watchDir)] = sw
			mu.Unlock()
			if filepath.Clean(watchDir) == filepath.Clean(repo.GitDir()) {
				close(gitDirRegistered)
			}
			return sw, nil
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		sched := gitx.NewScheduler(func(context.Context) {
			select {
			case refreshed <- struct{}{}:
			default:
			}
		})
		defer sched.Close()

		rs := &repoState{repo: repo, ctx: ctx, cancel: cancel, sched: sched}
		w.watchGitDir(rs)

		select {
		case <-gitDirRegistered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for gitDir watch registration")
		}

		mu.Lock()
		gitWatcher := watchers[filepath.Clean(repo.GitDir())]
		mu.Unlock()
		gitWatcher.events <- []workspace.WatchEvent{{Op: workspace.Modified, Path: "HEAD"}}

		select {
		case <-refreshed:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for refresh after HEAD change")
		}
		if !rs.historyDirty.Load() {
			t.Fatal("HEAD change should still mark historyDirty")
		}
	})
}
