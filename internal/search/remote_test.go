package search

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

type fakeRemoteSearch struct {
	mu           sync.Mutex
	lastRunRoot  string
	lastRunQuery Query
	runResults   []FileResult
	runSummary   Summary
	runErr       error

	lastReplRoot    string
	lastReplTargets []ReplaceTarget
	replSummary     ReplaceSummary
	replErr         error

	lastIndexRoot string
	lastIndexOpts IndexOptions
	indexPaths    []string
	indexTrunc    bool
	indexErr      error
}

func (f *fakeRemoteSearch) Run(ctx context.Context, root string, q Query, emit func(FileResult)) (Summary, error) {
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	f.mu.Lock()
	f.lastRunRoot = root
	f.lastRunQuery = q
	results := slices.Clone(f.runResults)
	summary := f.runSummary
	err := f.runErr
	f.mu.Unlock()
	if err != nil {
		return Summary{}, err
	}
	for _, r := range results {
		if emit != nil {
			emit(r)
		}
	}
	return summary, nil
}

func (f *fakeRemoteSearch) Replace(ctx context.Context, root string, q Query, _ string, targets []ReplaceTarget) (ReplaceSummary, error) {
	if err := ctx.Err(); err != nil {
		return ReplaceSummary{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastReplRoot = root
	f.lastReplTargets = slices.Clone(targets)
	return f.replSummary, f.replErr
}

func (f *fakeRemoteSearch) IndexSnapshot(ctx context.Context, root string, o IndexOptions) ([]string, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastIndexRoot = root
	f.lastIndexOpts = o
	return slices.Clone(f.indexPaths), f.indexTrunc, f.indexErr
}

type noopRemoteWSBackend struct{}

func (noopRemoteWSBackend) List(context.Context, string) ([]workspace.Entry, error) { return nil, nil }
func (noopRemoteWSBackend) CreateFile(context.Context, string) error                { return nil }
func (noopRemoteWSBackend) CreateDir(context.Context, string) error                 { return nil }
func (noopRemoteWSBackend) Rename(context.Context, string, string) error            { return nil }
func (noopRemoteWSBackend) Move(context.Context, []string, string) ([]string, error) {
	return nil, nil
}
func (noopRemoteWSBackend) Copy(context.Context, []string, string) ([]string, error) {
	return nil, nil
}
func (noopRemoteWSBackend) Trash(context.Context, []string) error { return nil }
func (noopRemoteWSBackend) Readme(context.Context) string         { return "" }
func (noopRemoteWSBackend) ReadFile(context.Context, string, workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	return workspace.FileReadResult{}, errors.ErrUnsupported
}
func (noopRemoteWSBackend) StatFile(context.Context, string) (workspace.FileStat, error) {
	return workspace.FileStat{}, errors.ErrUnsupported
}
func (noopRemoteWSBackend) StatBatch(context.Context, []string) (map[string]workspace.FileStat, error) {
	return map[string]workspace.FileStat{}, nil
}
func (noopRemoteWSBackend) CheckFile(context.Context, string, workspace.FileStamp) (workspace.FileCheckResult, error) {
	return workspace.FileCheckResult{}, errors.ErrUnsupported
}
func (noopRemoteWSBackend) WriteFile(context.Context, string, []byte, *workspace.FileStamp, workspace.WriteFileOptions) (workspace.FileStamp, error) {
	return workspace.FileStamp{}, errors.ErrUnsupported
}
func (noopRemoteWSBackend) Watch(context.Context, func([]workspace.Change)) error { return nil }
func (noopRemoteWSBackend) WatchDirs([]string)                                    {}
func (noopRemoteWSBackend) Close() error                                          { return nil }

func TestOverlayIndexPOSIXCaseSensitive(t *testing.T) {
	// Even on case-insensitive macOS/Windows hosts, POSIXStyle overlays must be case-sensitive.
	overlay := map[string]string{
		"/remote/src/Main.go":   "upper",
		"/remote/src/main.go":   "lower",
		`/remote/src/a\file.go`: "backslash",
	}
	idx := newOverlayIndex(overlay, fsutil.POSIXStyle())
	if got, ok := idx.text("/remote/src/Main.go"); !ok || got != "upper" {
		t.Fatalf("Main.go = (%q, %v), want upper", got, ok)
	}
	if got, ok := idx.text("/remote/src/main.go"); !ok || got != "lower" {
		t.Fatalf("main.go = (%q, %v), want lower", got, ok)
	}
	if got, ok := idx.text("/remote/src/./Main.go"); !ok || got != "upper" {
		t.Fatalf("./Main.go = (%q, %v), want upper", got, ok)
	}
	if _, ok := idx.text("/remote/src/MAIN.go"); ok {
		t.Fatal("POSIX overlay folded MAIN.go to an existing entry")
	}
	if got, ok := idx.text(`/remote/src/a\file.go`); !ok || got != "backslash" {
		t.Fatalf(`a\file.go = (%q, %v), want backslash`, got, ok)
	}

	// Verify searchConfig derives POSIXStyle from Query.Workspace when Query.PathStyle is zero.
	ws, err := workspace.OpenRemote("ssh://dev/remote", "/remote", fsutil.POSIXStyle(), noopRemoteWSBackend{}, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := searchConfig(Query{Workspace: ws, Pattern: "x", Overlay: map[string]string{"/remote/Foo.go": "foo"}})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.overlay.style.IsPOSIX() {
		t.Fatal("searchConfig did not inherit POSIXStyle from remote Workspace")
	}
	if _, ok := cfg.overlay.text("/remote/foo.go"); ok {
		t.Fatal("searchConfig overlay folded case for remote POSIX workspace")
	}
}

func TestRemoteSearchAndReplace(t *testing.T) {
	const root = "/nonexistent-remote/alice/repo"
	ws, err := workspace.OpenRemote("ssh://dev"+root, root, fsutil.POSIXStyle(), noopRemoteWSBackend{}, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	remote := &fakeRemoteSearch{
		runResults: []FileResult{{
			Path:    root + "/src/main.go",
			Matches: []Match{{Line: 2, Col: 0, Len: 6, Preview: "needle here", PreviewCol: 0}},
			Stamp:   document.Stamp{Size: 12, WorkspaceTarget: "src/main.go"},
		}},
		runSummary:  Summary{Files: 1, Matches: 1, Searched: 5},
		replSummary: ReplaceSummary{Files: 1, Replacements: 1},
	}

	// Invalid regex fails fast locally before reaching remote.
	if _, err := Run(t.Context(), root, Query{Workspace: ws, Remote: remote, Pattern: "[", Regex: true}, nil); err == nil {
		t.Fatal("Run accepted invalid regex with Remote backend")
	}
	if remote.lastRunRoot != "" {
		t.Fatal("Run called Remote despite invalid regex")
	}

	var got []FileResult
	summary, err := Run(t.Context(), root+"/", Query{
		Workspace: ws,
		Remote:    remote,
		Pattern:   "needle",
		Overlay:   map[string]string{root + "/src/main.go": "needle"},
	}, func(r FileResult) { got = append(got, r) })
	if err != nil {
		t.Fatal(err)
	}
	if remote.lastRunRoot != root || summary.Files != 1 || summary.Matches != 1 || len(got) != 1 || got[0].Path != root+"/src/main.go" {
		t.Fatalf("remote Run = (%+v, %+v), lastRunRoot=%q", got, summary, remote.lastRunRoot)
	}

	// Replace delegates to remote backend.
	targets := []ReplaceTarget{{Path: root + "/src/main.go", Stamp: got[0].Stamp}}
	replSum, err := Replace(t.Context(), root+"/", Query{Workspace: ws, Remote: remote, Pattern: "needle"}, "pin", targets)
	if err != nil || replSum.Files != 1 || replSum.Replacements != 1 || remote.lastReplRoot != root {
		t.Fatalf("remote Replace = (%+v, %v), root=%q", replSum, err, remote.lastReplRoot)
	}
}

func TestRemoteIndexRefreshAndLexicalApply(t *testing.T) {
	const root = "/nonexistent-remote/alice/repo"
	ws, err := workspace.OpenRemote("ssh://dev"+root, root, fsutil.POSIXStyle(), noopRemoteWSBackend{}, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	remote := &fakeRemoteSearch{
		indexPaths: []string{"README.md", "src/Main.go", "src/main.go", "build/out.o", ".git/HEAD", "../escape"},
	}
	ix := NewIndex(root+"/", IndexOptions{
		Workspace:      ws,
		Remote:         remote,
		Exclude:        []string{"build/**"},
		UseIgnoreFiles: true,
	})
	if err := ix.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if remote.lastIndexRoot != root || ix.NeedsRefresh() || ix.Truncated() {
		t.Fatalf("after remote Refresh: root=%q, dirty=%v, trunc=%v", remote.lastIndexRoot, ix.NeedsRefresh(), ix.Truncated())
	}
	checkIndex(t, ix, "README.md", "src/Main.go", "src/main.go")

	// Lexical Apply without touching local filesystem: create, remove, rename (file + dir).
	ix.Apply([]workspace.Change{
		{Op: workspace.Created, Path: root + "/src/added.go"},
		{Op: workspace.Created, Path: root + "/build/ignored.o"},
		{Op: workspace.Created, Path: "/etc/passwd"},
		{Op: workspace.Removed, Path: root + "/src/main.go"},
		{Op: workspace.Renamed, Path: root + "/README.txt", OldPath: root + "/README.md"},
	})
	if ix.NeedsRefresh() {
		t.Fatal("lexical file events unexpectedly marked remote index dirty")
	}
	checkIndex(t, ix, "README.txt", "src/Main.go", "src/added.go")

	// Directory rename remaps children lexically.
	ix.Apply([]workspace.Change{
		{Op: workspace.Renamed, Path: root + "/pkg", OldPath: root + "/src", IsDir: true},
	})
	if ix.NeedsRefresh() {
		t.Fatal("visible directory rename unexpectedly marked remote index dirty")
	}
	checkIndex(t, ix, "README.txt", "pkg/Main.go", "pkg/added.go")

	// Fuzzy Find works on remote index.
	matches := ix.Find("Main.go", 10)
	if len(matches) == 0 || matches[0].Path != "pkg/Main.go" {
		t.Fatalf("Find(Main.go) = %+v", matches)
	}

	// Hint, Degraded, .gitignore, and Created directory mark index dirty.
	for _, tc := range []struct {
		name   string
		change workspace.Change
	}{
		{"hint", workspace.Change{Op: workspace.Hint, Path: root + "/pkg", IsDir: true}},
		{"degraded", workspace.Change{Op: workspace.Degraded}},
		{"gitignore", workspace.Change{Op: workspace.Modified, Path: root + "/.gitignore"}},
		{"created dir", workspace.Change{Op: workspace.Created, Path: root + "/newdir", IsDir: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ix.Refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			ix.Apply([]workspace.Change{tc.change})
			if !ix.NeedsRefresh() {
				t.Fatalf("%s did not mark remote index dirty", tc.name)
			}
		})
	}

	// Failed Refresh keeps previous snapshot intact.
	remote.indexErr = errors.New("ssh disconnected")
	if err := ix.Refresh(t.Context()); err == nil {
		t.Fatal("Refresh succeeded despite remote error")
	}
	checkIndex(t, ix, "README.md", "src/Main.go", "src/main.go")
}
