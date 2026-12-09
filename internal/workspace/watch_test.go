package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"testing/synctest"
)

type watchReply struct {
	events []WatchEvent
	err    error
}

type fakeWatcher struct {
	replies  chan watchReply
	closed   chan struct{}
	closeErr error
}

func newFakeWatcher() *fakeWatcher {
	return &fakeWatcher{replies: make(chan watchReply), closed: make(chan struct{})}
}

func (f *fakeWatcher) Next(ctx context.Context) ([]WatchEvent, error) {
	select {
	case batch := <-f.replies:
		return batch.events, batch.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f *fakeWatcher) Close() error {
	close(f.closed)
	return f.closeErr
}

type fakeWatchOpen struct {
	dir     string
	options WatchOptions
	watcher *fakeWatcher
}

func openRecordingWorkspace(t *testing.T, exclude []string) (*Workspace, <-chan fakeWatchOpen) {
	t.Helper()
	opens := make(chan fakeWatchOpen, 8)
	w, err := Open(t.TempDir(), Options{
		Exclude: exclude,
		Watcher: func(_ context.Context, dir string, options WatchOptions) (Watcher, error) {
			fake := newFakeWatcher()
			opens <- fakeWatchOpen{dir: dir, options: options, watcher: fake}
			return fake, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return w, opens
}

func assertWatchBatch(t *testing.T, got, want []Change) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("batch = %+v, want %+v", got, want)
	}
}

func TestWatchBatches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, opens := openRecordingWorkspace(t, []string{"build/**", "**/*.tmp"})
		defer w.Close()
		root := w.Root()
		batches := make(chan []Change, 4)
		if err := w.Watch(t.Context(), func(batch []Change) { batches <- batch }); err != nil {
			t.Fatal(err)
		}
		opened := <-opens
		if opened.dir != root || !opened.options.Recursive || opened.options.HintsOnly {
			t.Fatalf("unexpected first watch: %+v", opened)
		}
		for _, dir := range []string{".git/objects", "node_modules", "a/node_modules", "build"} {
			if !opened.options.Ignore(dir, true) || !opened.options.Ignore(dir+"/child", false) {
				t.Errorf("Ignore did not prune %q and its descendants", dir)
			}
		}
		for _, rel := range []string{".git/refs", "src/a.js", "node_modules.backup/file"} {
			if opened.options.Ignore(rel, false) {
				t.Errorf("Ignore pruned %q", rel)
			}
		}

		opened.watcher.replies <- watchReply{events: []WatchEvent{
			{Op: Modified, Path: "same"},
			{Op: Created, Path: "other"},
			{Op: Removed, Path: "./same"},
			{Op: Renamed, Path: "deep/new", OldPath: "deep/old"},
			{Op: Hint, Path: ".", IsDir: true},
			{Op: Created, Path: "pkg/node_modules/ignored"},
			{Op: Created, Path: ".git/objects/pack/ignored"},
			{Op: Created, Path: "build/ignored"},
			{Op: Renamed, Path: "bad-old", OldPath: "../outside"},
			{Op: Renamed, Path: "no-old"},
			{Op: Modified, Path: "../outside"},
			{Op: Modified, Path: "//server/folder"},
			{Op: Modified, Path: "C:/outside"},
			{Op: Modified, Path: "C:outside"},
			{Op: Modified, Path: "/outside"},
			{Op: Modified, Path: "\\outside"},
			{Op: Modified, Path: ""},
			{Op: Degraded, Path: "."},
		}}
		assertWatchBatch(t, <-batches, []Change{
			{Op: Created, Path: filepath.Join(root, "other")},
			{Op: Removed, Path: filepath.Join(root, "same")},
			{Op: Renamed, Path: filepath.Join(root, "deep", "new"), OldPath: filepath.Join(root, "deep", "old")},
			{Op: Hint, Path: root, IsDir: true},
		})
		opened.watcher.replies <- watchReply{events: []WatchEvent{
			{Op: Modified, Path: "same"},
			{Op: Renamed, Path: "visible", OldPath: "was-hidden.tmp"},
			{Op: Renamed, Path: "now-hidden.tmp", OldPath: "was-visible"},
		}}
		assertWatchBatch(t, <-batches, []Change{
			{Op: Modified, Path: filepath.Join(root, "same")},
			{Op: Created, Path: filepath.Join(root, "visible")},
			{Op: Removed, Path: filepath.Join(root, "was-visible")},
		})

		opened.watcher.replies <- watchReply{events: []WatchEvent{
			{Op: Created, Path: "written.txt"},
			{Op: Modified, Path: "written.txt"},
			{Op: Modified, Path: "written.txt"},
			{Op: Renamed, Path: "moved.txt", OldPath: "orig.txt"},
			{Op: Modified, Path: "moved.txt"},
			{Op: Created, Path: "ephemeral.txt"},
			{Op: Modified, Path: "ephemeral.txt"},
			{Op: Removed, Path: "ephemeral.txt"},
			{Op: Removed, Path: "recreated.txt"},
			{Op: Created, Path: "recreated.txt"},
			{Op: Modified, Path: "recreated.txt"},
		}}
		assertWatchBatch(t, <-batches, []Change{
			{Op: Created, Path: filepath.Join(root, "written.txt")},
			{Op: Renamed, Path: filepath.Join(root, "moved.txt"), OldPath: filepath.Join(root, "orig.txt")},
			{Op: Removed, Path: filepath.Join(root, "ephemeral.txt")},
			{Op: Created, Path: filepath.Join(root, "recreated.txt")},
		})

		opened.watcher.replies <- watchReply{events: []WatchEvent{{Op: Created, Path: "hidden.tmp"}}}
		synctest.Wait()
		if len(batches) != 0 {
			t.Fatal("received an empty or excluded batch")
		}
		if runtime.GOOS == "windows" {
			opened.watcher.replies <- watchReply{events: []WatchEvent{{Op: Created, Path: "dir/sub/file"}}}
			assertWatchBatch(t, <-batches, []Change{{Op: Created, Path: filepath.Join(root, "dir", "sub", "file")}})
		}
	})
}

func TestWatchLinkPaths(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, opens := openRecordingWorkspace(t, []string{"excluded/**"})
		defer w.Close()
		root := w.Root()
		inside, excluded := filepath.Join(root, "inside"), filepath.Join(root, "excluded")
		for _, dir := range []string{filepath.Join(inside, "sub"), excluded} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		outside, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		for link, target := range map[string]string{"outside-link": outside, "alias": inside, "excluded-link": excluded} {
			if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
				if runtime.GOOS == "windows" {
					t.Skipf("cannot create link: %v", err)
				}
				t.Fatal(err)
			}
		}
		batches := make(chan []Change, 1)
		if err := w.Watch(t.Context(), func(batch []Change) { batches <- batch }); err != nil {
			t.Fatal(err)
		}
		opened := <-opens
		for _, link := range []string{"outside-link", "excluded-link"} {
			if !opened.options.Ignore(link, true) {
				t.Errorf("Ignore followed %q", link)
			}
		}
		opened.watcher.replies <- watchReply{events: []WatchEvent{
			{Op: Created, Path: "outside-link"},
			{Op: Created, Path: "outside-link/child"},
			{Op: Created, Path: "outside-link/../child"},
			{Op: Renamed, Path: "new-child", OldPath: "outside-link/child"},
			{Op: Created, Path: "excluded-link/child"},
			{Op: Renamed, Path: "alias/sub/new", OldPath: "alias/sub/old"},
		}}
		aliasDir := filepath.Join(root, "alias", "sub")
		// The link is an entry of the workspace; what is beyond it is not.
		assertWatchBatch(t, <-batches, []Change{
			{Op: Created, Path: filepath.Join(root, "outside-link")},
			{Op: Renamed, Path: filepath.Join(aliasDir, "new"), OldPath: filepath.Join(aliasDir, "old")},
		})

		w.WatchDirs([]string{"alias/sub", "outside-link/sub", "excluded-link"})
		// An expanded directory outside the workspace has its own watcher.
		linked := <-opens
		if linked.dir != outside || !linked.options.Recursive || linked.options.HintsOnly {
			t.Fatalf("unexpected linked watch: %+v", linked)
		}
		if !linked.options.Ignore("..", true) || !linked.options.Ignore("../x", false) {
			t.Error("linked watch filter")
		}
		linked.watcher.replies <- watchReply{events: []WatchEvent{
			{Op: Created, Path: "sub/child"},
			{Op: Created, Path: "../escape"},
		}}
		assertWatchBatch(t, <-batches, []Change{{Op: Created, Path: filepath.Join(root, "outside-link", "sub", "child")}})
		opened.watcher.replies <- watchReply{err: ErrWatchLimit}
		hints := <-opens
		hints.watcher.replies <- watchReply{err: ErrWatchLimit}
		assertWatchBatch(t, <-batches, []Change{{Op: Degraded}})
		alias := <-opens
		if alias.dir != aliasDir || alias.options.Recursive || alias.options.HintsOnly {
			t.Fatalf("unexpected alias watch: %+v", alias)
		}
		alias.watcher.replies <- watchReply{events: []WatchEvent{{Op: Modified, Path: "child"}}}
		assertWatchBatch(t, <-batches, []Change{{Op: Modified, Path: filepath.Join(aliasDir, "child")}})
		synctest.Wait()
		if len(opens) != 0 {
			t.Fatal("opened an excluded or outside link")
		}
	})
}

func TestWatchDegradesAndUpdatesDirs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, opens := openRecordingWorkspace(t, []string{"two/local-cache/**"})
		defer w.Close()
		root := w.Root()
		batches := make(chan []Change, 8)
		blocked, release := make(chan struct{}), make(chan struct{})
		var released bool
		defer func() {
			if !released {
				close(release)
			}
		}()
		w.WatchDirs([]string{"one", "two", "./two", "../outside", "node_modules"})
		if err := w.Watch(t.Context(), func(batch []Change) {
			if batch[0].Path == filepath.Join(root, "two", "blocked") {
				close(blocked)
				<-release
			}
			batches <- batch
		}); err != nil {
			t.Fatal(err)
		}
		recursive := <-opens
		synctest.Wait()
		if !recursive.options.Recursive || recursive.options.HintsOnly || len(opens) > 0 {
			t.Fatal("WatchDirs changed the recursive subscription")
		}
		recursive.watcher.replies <- watchReply{
			events: []WatchEvent{{Op: Created, Path: "last"}},
			err:    fmt.Errorf("limit: %w", ErrWatchLimit),
		}
		assertWatchBatch(t, <-batches, []Change{{Op: Created, Path: filepath.Join(root, "last")}})
		<-recursive.watcher.closed
		hints := <-opens
		if hints.dir != root || !hints.options.Recursive || !hints.options.HintsOnly {
			t.Fatalf("unexpected hints watch: %+v", hints)
		}
		hints.watcher.replies <- watchReply{err: ErrWatchLimit}
		assertWatchBatch(t, <-batches, []Change{{Op: Degraded}})
		<-hints.watcher.closed

		byDir := make(map[string]fakeWatchOpen)
		for range 2 {
			opened := <-opens
			if opened.options.Recursive || opened.options.HintsOnly {
				t.Fatalf("unexpected degraded options: %+v", opened.options)
			}
			byDir[opened.dir] = opened
		}
		one, hasOne := byDir[filepath.Join(root, "one")]
		two, hasTwo := byDir[filepath.Join(root, "two")]
		if !hasOne || !hasTwo || !two.options.Ignore("local-cache", true) {
			t.Fatalf("unexpected degraded directories or exclusions: %+v", byDir)
		}
		synctest.Wait()
		if len(opens) > 0 {
			t.Fatal("opened an invalid or duplicate degraded directory")
		}

		w.WatchDirs([]string{"two", "three"})
		three := <-opens
		if three.dir != filepath.Join(root, "three") || three.options.Recursive || three.options.HintsOnly {
			t.Fatalf("unexpected added directory: %+v", three)
		}
		<-one.watcher.closed
		select {
		case <-two.watcher.closed:
			t.Fatal("WatchDirs closed a retained directory")
		default:
		}
		two.watcher.replies <- watchReply{events: []WatchEvent{{Op: Created, Path: "blocked"}}}
		<-blocked
		three.watcher.replies <- watchReply{events: []WatchEvent{{Op: Hint, Path: ".", IsDir: true}}}
		synctest.Wait()
		if len(batches) != 0 {
			t.Fatal("another callback ran while the first was in progress")
		}
		close(release)
		released = true
		assertWatchBatch(t, <-batches, []Change{{Op: Created, Path: filepath.Join(root, "two", "blocked")}})
		assertWatchBatch(t, <-batches, []Change{{Op: Hint, Path: three.dir, IsDir: true}})
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		<-two.watcher.closed
		<-three.watcher.closed
	})
}

func TestWatchExcludeOnlyAffectsWatching(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := t.TempDir()
		for _, path := range []string{
			filepath.Join(root, "dist", "bundle.js"),
			filepath.Join(root, "pkg", "vendor", "lib.go"),
			filepath.Join(root, "src", "app.go"),
		} {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		if _, err := Open(root, Options{WatchExclude: []string{"[invalid"}}); err == nil {
			t.Fatal("invalid WatchExclude pattern did not fail Open")
		}

		opens := make(chan fakeWatchOpen, 4)
		w, err := Open(root, Options{
			WatchExclude: []string{"dist/", "vendor/"},
			Watcher: func(_ context.Context, dir string, opts WatchOptions) (Watcher, error) {
				watcher := newFakeWatcher()
				opens <- fakeWatchOpen{dir: dir, options: opts, watcher: watcher}
				return watcher, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()

		entries, err := w.List("")
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name)
		}
		if !slices.Contains(names, "dist") || !slices.Contains(names, "src") {
			t.Fatalf("List = %q, want dist and src to remain visible", names)
		}

		batches := make(chan []Change, 4)
		if err := w.Watch(t.Context(), func(batch []Change) { batches <- batch }); err != nil {
			t.Fatal(err)
		}
		opened := <-opens
		for _, tc := range []struct {
			rel   string
			isDir bool
			want  bool
		}{
			{"dist", true, true},
			{"dist/bundle.js", false, true},
			{"pkg/vendor", true, true},
			{"pkg/vendor/lib.go", false, true},
			{"src", true, false},
			{"src/app.go", false, false},
		} {
			if got := opened.options.Ignore(tc.rel, tc.isDir); got != tc.want {
				t.Errorf("Ignore(%q, %v) = %v, want %v", tc.rel, tc.isDir, got, tc.want)
			}
		}

		opened.watcher.replies <- watchReply{events: []WatchEvent{
			{Op: Created, Path: "dist/new.js"},
			{Op: Modified, Path: "pkg/vendor/lib.go"},
			{Op: Modified, Path: "src/app.go"},
		}}
		assertWatchBatch(t, <-batches, []Change{
			{Op: Modified, Path: filepath.Join(w.Root(), "src", "app.go")},
		})
	})
}

func TestWatchIgnoreFilterDetectsReplacedDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	sub := filepath.Join(root, "pkg", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "file.go")
	if err := os.WriteFile(file, []byte("package sub\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w, err := Open(root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	filter := w.local.newWatchIgnoreFilter(w.local.root)
	if filter.ignore("pkg/sub/file.go", false) {
		t.Fatal("normal file under real directory was ignored")
	}

	// Replace pkg/sub with a symlink escaping the workspace (even if outside has a matching file).
	if err := os.WriteFile(filepath.Join(outside, "file.go"), []byte("package outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}
	watchDirLink(t, outside, sub) // A junction on Windows.
	if !filter.ignore("pkg/sub", true) {
		t.Fatal("cached watch filter failed to ignore outside symlink directory itself")
	}
	if !filter.ignore("pkg/sub/file.go", false) {
		t.Fatal("cached watch filter failed to ignore path after directory was replaced by outside symlink")
	}
}

func BenchmarkWatchIgnoreFilter(b *testing.B) {
	root := b.TempDir()
	rels := make([]string, 0, 2000)
	for i := range 20 {
		dir := filepath.Join(root, "pkg", fmt.Sprintf("mod%02d", i), "internal", "sub")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			b.Fatal(err)
		}
		for j := range 100 {
			name := fmt.Sprintf("file_%03d.go", j)
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
				b.Fatal(err)
			}
			rels = append(rels, fmt.Sprintf("pkg/mod%02d/internal/sub/%s", i, name))
		}
	}
	w, err := Open(root, Options{
		WatchExclude: []string{"dist/", "build/", "target/", ".venv/", "vendor/"},
	})
	if err != nil {
		b.Fatal(err)
	}
	defer w.Close()

	b.Run("CachedFilter", func(b *testing.B) {
		filter := w.local.newWatchIgnoreFilter(w.local.root)
		// Warm directory cache like an ongoing scan.
		for _, rel := range rels {
			if filter.ignore(rel, false) {
				b.Fatalf("unexpectedly ignored %q", rel)
			}
		}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			for _, rel := range rels {
				if filter.ignore(rel, false) {
					b.Fatalf("unexpectedly ignored %q", rel)
				}
			}
		}
	})

	b.Run("UncachedWatchEntry", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			for _, rel := range rels {
				if _, ignored, err := w.local.watchEntry(filepath.Join(w.local.root, filepath.FromSlash(rel)), false); err != nil || ignored {
					b.Fatalf("unexpectedly rejected %q: ignored=%v err=%v", rel, ignored, err)
				}
			}
		}
	})
}
