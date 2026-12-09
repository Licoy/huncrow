package search

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/workspace"
)

func TestIndexRefresh(t *testing.T) {
	root := searchTempDir(t)
	for _, file := range []string{"show.txt", "nested/shown.txt", "nested/ignored.txt", "cache/file", ".git/config"} {
		writeSearchFixture(t, root, file, "content")
	}
	writeSearchFixture(t, root, ".ignore", "/nested/ignored.txt\n")
	ix := NewIndex(root, IndexOptions{Exclude: []string{"cache/"}, UseIgnoreFiles: true})
	if !ix.NeedsRefresh() || ix.Len() != 0 {
		t.Fatal("new index should need its first refresh")
	}
	refreshIndex(t, ix)
	checkIndex(t, ix, ".ignore", "nested/shown.txt", "show.txt")
	if ix.NeedsRefresh() || ix.Truncated() {
		t.Fatalf("refreshed index: dirty=%v truncated=%v", ix.NeedsRefresh(), ix.Truncated())
	}
}

func TestIndexRefreshFailureKeepsSnapshot(t *testing.T) {
	parent := searchTempDir(t)
	root := filepath.Join(parent, "root")
	writeSearchFixture(t, root, "before.txt", "content")
	ix := NewIndex(root, IndexOptions{})
	refreshIndex(t, ix)
	ix.Apply([]workspace.Change{{Op: workspace.Hint, Path: root, IsDir: true}})

	writeSearchFixture(t, root, "unpublished.txt", "content")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := ix.Refresh(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Refresh = %v, want context.Canceled", err)
	}
	checkIndex(t, ix, "before.txt")
	if err := os.Rename(root, filepath.Join(parent, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := ix.Refresh(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing root Refresh = %v, want ErrNotExist", err)
	}
	checkIndex(t, ix, "before.txt")
	if !ix.NeedsRefresh() {
		t.Fatal("failed refresh cleared a pending refresh")
	}
}

func TestIndexLimits(t *testing.T) {
	root := searchTempDir(t)
	writeSearchFixture(t, root, "a", "content")
	writeSearchFixture(t, root, "b", "content")
	ix := NewIndex(root, IndexOptions{MaxFiles: 2})
	refreshIndex(t, ix)
	if ix.Len() != 2 || ix.Truncated() {
		t.Fatal("exactly reaching the limit should retain both files without truncation")
	}
	added := writeSearchFixture(t, root, "c", "content")
	ix.Apply([]workspace.Change{{Op: workspace.Created, Path: added}})
	if ix.Len() != 2 || !ix.Truncated() {
		t.Fatal("exceeding the limit incrementally should truncate")
	}
	refreshIndex(t, ix)
	if ix.Len() != 2 || !ix.Truncated() {
		t.Fatal("exceeding the limit during Refresh should truncate")
	}
	if err := os.Remove(added); err != nil {
		t.Fatal(err)
	}
	ix.Apply([]workspace.Change{{Op: workspace.Removed, Path: added}})
	if !ix.NeedsRefresh() {
		t.Fatal("removing a file from a truncated index should request refresh")
	}
	refreshIndex(t, ix)
	checkIndex(t, ix, "a", "b")
	if ix.Truncated() {
		t.Fatal("refresh did not clear truncation")
	}
}

func TestIndexApply(t *testing.T) {
	root := searchTempDir(t)
	writeSearchFixture(t, root, ".ignore", "*.hidden\n")
	old := writeSearchFixture(t, root, "old.txt", "content")
	ix := NewIndex(root, IndexOptions{Exclude: []string{"cache/"}, UseIgnoreFiles: true})
	refreshIndex(t, ix)

	newName := filepath.Join(root, "new.txt")
	if err := os.Rename(old, newName); err != nil {
		t.Fatal(err)
	}
	nested := writeSearchFixture(t, root, "nested/visible.txt", "content")
	ignored := writeSearchFixture(t, root, "nested/private.hidden", "content")
	excluded := writeSearchFixture(t, root, "nested/cache/invisible.txt", "content")
	metadata := writeSearchFixture(t, root, ".git/secret", "metadata")
	outside := writeSearchFixture(t, searchTempDir(t), "out.txt", "content")
	dir := filepath.Dir(nested)
	ix.Apply([]workspace.Change{
		{Op: workspace.Renamed, OldPath: old, Path: newName},
		{Op: workspace.Created, Path: dir, IsDir: true},
		{Op: workspace.Created, Path: ignored},
		{Op: workspace.Created, Path: excluded},
		{Op: workspace.Created, Path: metadata},
		{Op: workspace.Created, Path: outside},
		{Op: workspace.Created, Path: "relative.txt"},
		{Op: workspace.Modified, Path: newName},
	})
	checkIndex(t, ix, ".ignore", "nested/visible.txt", "new.txt")
	if ix.NeedsRefresh() {
		t.Fatal("ordinary changes marked the index dirty")
	}

	moved := filepath.Join(root, "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	ix.Apply([]workspace.Change{{Op: workspace.Renamed, OldPath: dir, Path: moved, IsDir: true}})
	checkIndex(t, ix, ".ignore", "moved/visible.txt", "new.txt")
	ix.Apply([]workspace.Change{{Op: workspace.Removed, Path: moved, IsDir: true}, {Op: workspace.Removed, Path: newName}})
	checkIndex(t, ix, ".ignore")
}

func TestIndexApplyRefreshHints(t *testing.T) {
	root := searchTempDir(t)
	rules := writeSearchFixture(t, root, ".ignore", "")
	ix := NewIndex(root, IndexOptions{UseIgnoreFiles: true})
	for _, change := range []workspace.Change{
		{Op: workspace.Hint, Path: root, IsDir: true},
		{Op: workspace.Degraded},
		{Op: workspace.Modified, Path: rules},
	} {
		refreshIndex(t, ix)
		ix.Apply([]workspace.Change{change})
		if !ix.NeedsRefresh() {
			t.Fatalf("change %+v did not mark the index dirty", change)
		}
	}
}

func TestIndexSkipsSymlinks(t *testing.T) {
	root, outside := searchTempDir(t), searchTempDir(t)
	target := writeSearchFixture(t, outside, "private.txt", "outside")
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(outside, alias); err != nil {
		t.Fatal(err)
	}
	// A link to a file is skipped; a link to a directory is followed.
	ix := NewIndex(root, IndexOptions{})
	refreshIndex(t, ix)
	checkIndex(t, ix, "alias/private.txt")
	ix.Apply([]workspace.Change{
		{Op: workspace.Created, Path: link},
		{Op: workspace.Created, Path: alias, IsDir: true},
		{Op: workspace.Created, Path: filepath.Join(alias, "private.txt")},
	})
	checkIndex(t, ix, "alias/private.txt")
	if ix.NeedsRefresh() {
		t.Fatal("symlinks should not require refresh")
	}
}

func TestIndexFuzzyRanking(t *testing.T) {
	for _, tt := range []struct {
		name, pattern, first, second string
	}{
		{"basename versus directory", "abc", "long/deep/a_b_c.go", "abc/other.go"},
		{"consecutive", "abc", "abc.go", "a-b-c.go"},
		{"separator", "bar", "z/foo-bar.go", "a/foobar.go"},
		{"camel case", "bar", "z/fooBar.go", "a/foobar.go"},
		{"shorter", "abc", "z/abc.go", "aa/abc.go"},
		{"stable ties", "abc", "a/abc.go", "z/abc.go"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := searchTempDir(t)
			writeSearchFixture(t, root, tt.first, "")
			writeSearchFixture(t, root, tt.second, "")
			ix := NewIndex(root, IndexOptions{})
			refreshIndex(t, ix)
			for range 4 {
				matches := ix.Find(tt.pattern, 2)
				if len(matches) != 2 || matches[0].Path != tt.first || matches[1].Path != tt.second {
					t.Fatalf("Find(%q) = %+v, want %q before %q", tt.pattern, matches, tt.first, tt.second)
				}
			}
		})
	}
}

func TestIndexPositions(t *testing.T) {
	root := searchTempDir(t)
	writeSearchFixture(t, root, "资料/ÄΣ界.go", "")
	ix := NewIndex(root, IndexOptions{})
	refreshIndex(t, ix)

	for _, tt := range []struct {
		pattern string
		want    []int
	}{
		{"äς界", []int{7, 9, 11}},
		{"资ä界", []int{0, 7, 11}},
		{"界ä资", nil},
	} {
		got := ix.Find(tt.pattern, 1)
		if tt.want == nil {
			if len(got) > 0 {
				t.Fatalf("Find(%q) = %+v, want no matches", tt.pattern, got)
			}
			continue
		}
		if len(got) != 1 || !slices.Equal(got[0].Positions, tt.want) {
			t.Fatalf("Find(%q) = %+v, want positions %v", tt.pattern, got, tt.want)
		}
	}
}

func TestIndexRecent(t *testing.T) {
	root := searchTempDir(t)
	for _, name := range []string{"a/alpha.go", "b/alpha.go", "c/alpha.go"} {
		writeSearchFixture(t, root, name, "")
	}
	ix := NewIndex(root, IndexOptions{})
	refreshIndex(t, ix)
	paths := []string{"missing", "c/alpha.go", "b/alpha.go", "c/alpha.go"}
	ix.SetRecent(paths)
	paths[1] = "a/alpha.go"
	checkIndex(t, ix, "c/alpha.go", "b/alpha.go", "a/alpha.go")
	for _, query := range []string{"", "alpha"} {
		got := ix.Find(query, 1)
		if len(got) != 1 || got[0].Path != "c/alpha.go" {
			t.Fatalf("Find(%q) = %+v, want just c/alpha.go", query, got)
		}
	}
	ix.SetRecent(nil)
	checkIndex(t, ix, "a/alpha.go", "b/alpha.go", "c/alpha.go")
}

func TestIndexConcurrent(t *testing.T) {
	root := searchTempDir(t)
	name := writeSearchFixture(t, root, "visible.txt", "content")
	ix := NewIndex(root, IndexOptions{})
	refreshIndex(t, ix)
	var work sync.WaitGroup
	work.Go(func() {
		for range 30 {
			if err := ix.Refresh(t.Context()); err != nil {
				t.Error(err)
				return
			}
		}
	})
	work.Go(func() {
		for range 30 {
			ix.Apply([]workspace.Change{{Op: workspace.Removed, Path: name}, {Op: workspace.Created, Path: name}})
		}
	})
	work.Go(func() {
		for range 30 {
			ix.SetRecent([]string{"visible.txt"})
			if found := ix.Find("vi", 1); len(found) != 1 || found[0].Path != "visible.txt" {
				t.Errorf("Find saw incomplete snapshot: %+v", found)
			}
		}
	})
	work.Wait()
	checkIndex(t, ix, "visible.txt")
}

func TestIndexAppliesChangesDuringRefresh(t *testing.T) {
	root := searchTempDir(t)
	name := writeSearchFixture(t, root, "reported-deleted.txt", "content")
	ix := NewIndex(root, IndexOptions{})
	refreshIndex(t, ix)

	// Pause the refresh before it can publish, then queue an event newer than
	// the filesystem snapshot. The event must survive the refresh's commit.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ix.mu.Lock()
	refreshed := make(chan error, 1)
	go func() { refreshed <- ix.Refresh(ctx) }()
	for ix.write.TryLock() {
		ix.write.Unlock()
		if ctx.Err() != nil {
			ix.mu.Unlock()
			t.Fatal("refresh did not start")
		}
		runtime.Gosched()
	}
	applied := make(chan struct{})
	go func() {
		ix.Apply([]workspace.Change{{Op: workspace.Removed, Path: name}, {Op: workspace.Hint}})
		close(applied)
	}()
	ix.mu.Unlock()
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
	<-applied
	checkIndex(t, ix)
	if !ix.NeedsRefresh() {
		t.Fatal("refresh cleared a newer hint")
	}
}

func refreshIndex(t *testing.T, ix *Index) {
	t.Helper()
	if err := ix.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func checkIndex(t *testing.T, ix *Index, want ...string) {
	t.Helper()
	var paths []string
	for _, m := range ix.Find("", 0) {
		paths = append(paths, m.Path)
	}
	if !slices.Equal(paths, want) || ix.Len() != len(want) {
		t.Fatalf("index contains %q (Len=%d), want %q", paths, ix.Len(), want)
	}
}
