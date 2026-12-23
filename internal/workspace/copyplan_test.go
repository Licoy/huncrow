package workspace_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

// dirTrasher stands in for the system trash: it moves entries into dir.
type dirTrasher struct {
	dir   string
	err   error
	after func(path string)
}

func (d *dirTrasher) Trash(path string) error {
	if d.err != nil {
		return d.err
	}
	if err := os.Rename(path, filepath.Join(d.dir, filepath.Base(path))); err != nil {
		return err
	}
	if d.after != nil {
		d.after(path)
	}
	return nil
}

func replaceWorkspace(t *testing.T) (*workspace.Workspace, *dirTrasher, string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	workspaceRequire(t, err)
	trash := &dirTrasher{dir: filepath.Join(base, "trash")}
	outside := filepath.Join(base, "outside")
	workspaceRequire(t, os.Mkdir(trash.dir, 0o755))
	workspaceRequire(t, os.Mkdir(outside, 0o755))
	return fileWorkspace(t, workspace.Options{Trasher: trash}), trash, outside
}

func putWorkspaceFile(t *testing.T, dir, name, contents string) {
	t.Helper()
	workspaceRequire(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
	writeWorkspaceFile(t, dir, name, contents)
}

func workspaceNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	workspaceRequire(t, err)
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names
}

func planImport(t *testing.T, w *workspace.Workspace, dir string, srcs ...string) *workspace.CopyPlan {
	t.Helper()
	p, err := w.PlanImport(t.Context(), srcs, dir)
	workspaceRequire(t, err)
	return p
}

func TestCopyPlanWithoutConflicts(t *testing.T) {
	w, _, outside := replaceWorkspace(t)
	putWorkspaceFile(t, outside, "new.txt", "new")
	putWorkspaceFile(t, w.Root(), "dir/same.txt", "same")
	dir := filepath.Join(w.Root(), "dir")

	// A duplicate made in the source's own folder is not a conflict.
	p := planImport(t, w, dir, filepath.Join(outside, "new.txt"), filepath.Join(dir, "same.txt"))
	if len(p.Conflicts) != 0 {
		t.Fatalf("conflicts = %+v, want none", p.Conflicts)
	}
	got, err := p.Run(t.Context(), nil)
	workspaceRequire(t, err)
	if want := []string{filepath.Join(dir, "new.txt"), filepath.Join(dir, "same copy.txt")}; !slices.Equal(got, want) {
		t.Fatalf("Run = %v, want %v", got, want)
	}

	_, err = w.PlanImport(t.Context(), []string{filepath.Join(outside, "new.txt")}, filepath.Join(w.Root(), "missing"))
	workspaceExpect(t, err, fs.ErrNotExist)
	_, err = w.PlanImport(t.Context(), nil, outside)
	workspaceExpect(t, err, workspace.ErrOutsideWorkspace)
}

func TestCopyPlanChoices(t *testing.T) {
	w, trash, outside := replaceWorkspace(t)
	for _, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		putWorkspaceFile(t, outside, name, "new "+name)
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		putWorkspaceFile(t, w.Root(), name, "old "+name)
	}
	putWorkspaceFile(t, outside, "other/a.txt", "second a")
	srcs := []string{
		filepath.Join(outside, "a.txt"), filepath.Join(outside, "other", "a.txt"), filepath.Join(outside, "b.txt"),
		filepath.Join(outside, "c.txt"), filepath.Join(outside, "d.txt"),
	}
	p := planImport(t, w, w.Root(), srcs...)
	if len(p.Conflicts) != 3 {
		t.Fatalf("conflicts = %+v, want a, b and c", p.Conflicts)
	}
	for i, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if c := p.Conflicts[i]; c.Target != filepath.Join(w.Root(), name) || c.Blocked || c.SourceIsDir || c.TargetIsDir {
			t.Fatalf("conflict %d = %+v", i, c)
		}
	}
	got, err := p.Run(t.Context(), []workspace.ConflictChoice{workspace.ConflictReplace, workspace.ConflictSkip, workspace.ConflictKeepBoth})
	workspaceRequire(t, err)
	want := []string{"a.txt", "a copy.txt", "c copy.txt", "d.txt"}
	for i := range want {
		want[i] = filepath.Join(w.Root(), want[i])
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Run = %v, want %v", got, want)
	}
	for name, body := range map[string]string{
		"a.txt": "new a.txt", "a copy.txt": "second a", "b.txt": "old b.txt",
		"c.txt": "old c.txt", "c copy.txt": "new c.txt", "d.txt": "new d.txt",
	} {
		workspaceFileContents(t, filepath.Join(w.Root(), name), body)
	}
	workspaceFileContents(t, filepath.Join(trash.dir, "a.txt"), "old a.txt")
	if names := workspaceNames(t, w.Root()); len(names) != 6 {
		t.Fatalf("entries left = %v", names)
	}
}

func TestCopyPlanReplacesWholeEntries(t *testing.T) {
	w, trash, outside := replaceWorkspace(t)
	putWorkspaceFile(t, outside, "dir/new.txt", "new")
	putWorkspaceFile(t, outside, "mixed", "file")
	putWorkspaceFile(t, w.Root(), "dest/dir/old.txt", "old")
	putWorkspaceFile(t, w.Root(), "dest/mixed/inside.txt", "inside")
	dest := filepath.Join(w.Root(), "dest")
	p := planImport(t, w, dest, filepath.Join(outside, "dir"), filepath.Join(outside, "mixed"))
	if len(p.Conflicts) != 2 || !p.Conflicts[0].SourceIsDir || !p.Conflicts[0].TargetIsDir || p.Conflicts[1].SourceIsDir || !p.Conflicts[1].TargetIsDir {
		t.Fatalf("conflicts = %+v", p.Conflicts)
	}
	_, err := p.Run(t.Context(), []workspace.ConflictChoice{workspace.ConflictReplace, workspace.ConflictReplace})
	workspaceRequire(t, err)
	if got := workspaceNames(t, filepath.Join(dest, "dir")); !slices.Equal(got, []string{"new.txt"}) {
		t.Fatalf("replaced folder holds %v, want the copy alone", got)
	}
	workspaceFileContents(t, filepath.Join(dest, "mixed"), "file")
	workspaceFileContents(t, filepath.Join(trash.dir, "dir", "old.txt"), "old")
	workspaceFileContents(t, filepath.Join(trash.dir, "mixed", "inside.txt"), "inside")
	if got := workspaceNames(t, dest); !slices.Equal(got, []string{"dir", "mixed"}) {
		t.Fatalf("entries left = %v", got)
	}

	// Copies within the workspace replace the same way.
	putWorkspaceFile(t, w.Root(), "mixed", "from root")
	q, err := w.PlanCopy(t.Context(), []string{filepath.Join(w.Root(), "mixed")}, dest)
	workspaceRequire(t, err)
	workspaceRequire(t, os.RemoveAll(filepath.Join(trash.dir, "mixed")))
	got, err := q.Run(t.Context(), []workspace.ConflictChoice{workspace.ConflictReplace})
	workspaceRequire(t, err)
	if !slices.Equal(got, []string{filepath.Join(dest, "mixed")}) {
		t.Fatalf("Run = %v", got)
	}
	workspaceFileContents(t, filepath.Join(dest, "mixed"), "from root")
	workspaceFileContents(t, filepath.Join(trash.dir, "mixed"), "file")
}

func TestCopyPlanReplacesLinkItself(t *testing.T) {
	w, trash, outside := replaceWorkspace(t)
	putWorkspaceFile(t, outside, "link", "new")
	putWorkspaceFile(t, w.Root(), "kept.txt", "kept")
	workspaceSymlink(t, "kept.txt", filepath.Join(w.Root(), "link"))
	p := planImport(t, w, w.Root(), filepath.Join(outside, "link"))
	_, err := p.Run(t.Context(), []workspace.ConflictChoice{workspace.ConflictReplace})
	workspaceRequire(t, err)
	workspaceFileContents(t, filepath.Join(w.Root(), "kept.txt"), "kept")
	workspaceFileContents(t, filepath.Join(w.Root(), "link"), "new")
	info, err := os.Lstat(filepath.Join(trash.dir, "link"))
	workspaceRequire(t, err)
	if info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("trash got %v, want the link", info.Mode())
	}
}

func TestCopyPlanFailureKeepsOldEntry(t *testing.T) {
	replace := []workspace.ConflictChoice{workspace.ConflictReplace}
	setup := func(t *testing.T) (*workspace.Workspace, *dirTrasher, string, *workspace.CopyPlan) {
		w, trash, outside := replaceWorkspace(t)
		putWorkspaceFile(t, outside, "dir/new.txt", "new")
		putWorkspaceFile(t, w.Root(), "dir/old.txt", "old")
		return w, trash, outside, planImport(t, w, w.Root(), filepath.Join(outside, "dir"))
	}
	kept := func(t *testing.T, w *workspace.Workspace) {
		t.Helper()
		workspaceFileContents(t, filepath.Join(w.Root(), "dir", "old.txt"), "old")
		if got := workspaceNames(t, w.Root()); !slices.Equal(got, []string{"dir"}) {
			t.Fatalf("entries left = %v", got)
		}
	}

	t.Run("trash", func(t *testing.T) {
		w, trash, _, p := setup(t)
		trash.err = errors.New("trash is full")
		_, err := p.Run(t.Context(), replace)
		workspaceExpect(t, err, trash.err)
		kept(t, w)
	})
	t.Run("copy", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("needs a file that cannot be read")
		}
		w, _, outside, p := setup(t)
		secret := filepath.Join(outside, "dir", "secret")
		putWorkspaceFile(t, outside, "dir/secret", "x")
		workspaceRequire(t, os.Chmod(secret, 0))
		_, err := p.Run(t.Context(), replace)
		workspaceExpect(t, err, fs.ErrPermission)
		kept(t, w)
	})
	t.Run("source gone", func(t *testing.T) {
		w, _, outside, p := setup(t)
		workspaceRequire(t, os.RemoveAll(filepath.Join(outside, "dir")))
		_, err := p.Run(t.Context(), replace)
		workspaceExpect(t, err, fs.ErrNotExist)
		kept(t, w)
	})
	t.Run("canceled", func(t *testing.T) {
		w, _, _, p := setup(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := p.Run(ctx, replace)
		workspaceExpect(t, err, context.Canceled)
		kept(t, w)
	})
	t.Run("name taken again", func(t *testing.T) {
		w, trash, _, p := setup(t)
		trash.after = func(path string) { workspaceRequire(t, os.WriteFile(path, []byte("newer"), 0o644)) }
		_, err := p.Run(t.Context(), replace)
		workspaceExpect(t, err, workspace.ErrOldInTrash)
		workspaceFileContents(t, filepath.Join(w.Root(), "dir"), "newer")
		workspaceFileContents(t, filepath.Join(trash.dir, "dir", "old.txt"), "old")
		if got := workspaceNames(t, w.Root()); !slices.Equal(got, []string{"dir"}) {
			t.Fatalf("entries left = %v", got)
		}
	})
}

func TestCopyPlanTargetChanged(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, path string){
		"edited": func(t *testing.T, path string) {
			workspaceRequire(t, os.WriteFile(path, []byte("edited since"), 0o644))
		},
		"removed": func(t *testing.T, path string) { workspaceRequire(t, os.Remove(path)) },
		"other": func(t *testing.T, path string) {
			workspaceRequire(t, os.Rename(path, path+".old"))
			workspaceRequire(t, os.Mkdir(path, 0o755))
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, trash, outside := replaceWorkspace(t)
			putWorkspaceFile(t, outside, "a.txt", "new")
			putWorkspaceFile(t, w.Root(), "a.txt", "old")
			p := planImport(t, w, w.Root(), filepath.Join(outside, "a.txt"))
			change(t, filepath.Join(w.Root(), "a.txt"))
			before := workspaceNames(t, w.Root())
			got, err := p.Run(t.Context(), []workspace.ConflictChoice{workspace.ConflictReplace})
			workspaceExpect(t, err, workspace.ErrTargetChanged)
			if after := workspaceNames(t, w.Root()); len(got) != 0 || !slices.Equal(after, before) || len(workspaceNames(t, trash.dir)) != 0 {
				t.Fatalf("Run = %v, entries %v, want %v untouched", got, after, before)
			}
		})
	}

	// A name taken since then never loses what is there.
	w, _, outside := replaceWorkspace(t)
	putWorkspaceFile(t, outside, "a.txt", "new")
	p := planImport(t, w, w.Root(), filepath.Join(outside, "a.txt"))
	putWorkspaceFile(t, w.Root(), "a.txt", "since")
	_, err := p.Run(t.Context(), nil)
	workspaceRequire(t, err)
	workspaceFileContents(t, filepath.Join(w.Root(), "a.txt"), "since")
	workspaceFileContents(t, filepath.Join(w.Root(), "a copy.txt"), "new")
}

func TestCopyPlanBlocked(t *testing.T) {
	w, trash, _ := replaceWorkspace(t)
	replace := []workspace.ConflictChoice{workspace.ConflictReplace}

	// The target holds the source.
	putWorkspaceFile(t, w.Root(), "box/inner/box/deep.txt", "deep")
	source := filepath.Join(w.Root(), "box", "inner", "box")
	for _, imported := range []bool{true, false} {
		plan := w.PlanCopy
		if imported {
			plan = w.PlanImport
		}
		p, err := plan(t.Context(), []string{source}, w.Root())
		workspaceRequire(t, err)
		if len(p.Conflicts) != 1 || !p.Conflicts[0].Blocked {
			t.Fatalf("conflicts = %+v, want one blocked", p.Conflicts)
		}
		_, err = p.Run(t.Context(), replace)
		workspaceExpect(t, err, workspace.ErrReplaceBlocked)
	}

	// The source holds the target: it cannot be copied there at all.
	p, err := w.PlanCopy(t.Context(), []string{filepath.Join(w.Root(), "box")}, filepath.Join(w.Root(), "box", "inner"))
	workspaceRequire(t, err)
	if len(p.Conflicts) != 0 {
		t.Fatalf("conflicts = %+v, want none", p.Conflicts)
	}
	_, err = p.Run(t.Context(), replace)
	workspaceExpect(t, err, workspace.ErrIntoSelf)
	workspaceFileContents(t, filepath.Join(source, "deep.txt"), "deep")
	if got := workspaceNames(t, trash.dir); len(got) != 0 {
		t.Fatalf("trash = %v", got)
	}
}

// Replacing an entry must not change what another source of the plan names.
func TestCopyPlanBlockedByOtherSource(t *testing.T) {
	for name, test := range map[string]struct {
		srcs   []string // In outside when they start with "out/", else in the workspace.
		target string   // The entry that cannot be replaced.
		link   string   // Where target leads, when it is a link.
		want   map[string]string
		err    error
	}{
		"source inside":       {srcs: []string{"out/foo", "foo/bar"}, target: "foo", want: map[string]string{"foo/bar": "OLD", "bar": "OLD"}},
		"source inside first": {srcs: []string{"foo/bar", "out/foo"}, target: "foo", want: map[string]string{"foo/bar": "OLD", "bar": "OLD"}},
		"source deeper":       {srcs: []string{"out/foo", "foo/sub/deep"}, target: "foo", want: map[string]string{"foo/sub/deep": "OLD", "deep": "OLD"}},
		"folder itself":       {srcs: []string{"out/foo", "foo"}, target: "foo", want: map[string]string{"foo/bar": "OLD", "foo copy/bar": "OLD"}},
		"file itself":         {srcs: []string{"out/file", "file"}, target: "file", want: map[string]string{"file": "OLD", "file copy": "OLD"}},
		"behind a link":       {srcs: []string{"out/foo", "link/bar"}, target: "foo", want: map[string]string{"foo/bar": "OLD", "bar": "OLD"}},
		"through the target":  {srcs: []string{"out/hop", "hop/bar"}, target: "hop", link: "foo", want: map[string]string{"hop/bar": "OLD", "bar": "OLD"}},
		// Neither exists, and would once foo is replaced.
		"source missing": {srcs: []string{"out/foo", "foo/new"}, target: "foo", want: map[string]string{"foo/bar": "OLD"}, err: fs.ErrNotExist},
		"parent missing": {srcs: []string{"out/foo", "foo/more/new"}, target: "foo", want: map[string]string{"foo/bar": "OLD"}, err: fs.ErrNotExist},
	} {
		t.Run(name, func(t *testing.T) {
			w, trash, outside := replaceWorkspace(t)
			for _, f := range []string{"foo/bar", "foo/sub/deep", "file", "hop/bar", "foo/new", "foo/more/new"} {
				putWorkspaceFile(t, outside, f, "NEW")
			}
			for _, f := range []string{"foo/bar", "foo/sub/deep", "file"} {
				putWorkspaceFile(t, w.Root(), f, "OLD")
			}
			if test.link != "" {
				workspaceSymlink(t, test.link, filepath.Join(w.Root(), test.target))
			}
			if name == "behind a link" {
				workspaceSymlink(t, "foo", filepath.Join(w.Root(), "link"))
			}
			srcs := make([]string, len(test.srcs))
			for i, src := range test.srcs {
				if rel, ok := strings.CutPrefix(src, "out/"); ok {
					srcs[i] = filepath.Join(outside, rel)
				} else {
					srcs[i] = filepath.Join(w.Root(), src)
				}
			}
			p := planImport(t, w, w.Root(), srcs...)
			if len(p.Conflicts) != 1 || p.Conflicts[0].Target != filepath.Join(w.Root(), test.target) || !p.Conflicts[0].Blocked {
				t.Errorf("conflicts = %+v, want %s blocked", p.Conflicts, test.target)
			}
			_, err := p.Run(t.Context(), []workspace.ConflictChoice{workspace.ConflictReplace})
			workspaceExpect(t, err, workspace.ErrReplaceBlocked)
			if test.err != nil {
				workspaceExpect(t, err, test.err)
			}
			for name, body := range test.want {
				workspaceFileContents(t, filepath.Join(w.Root(), name), body)
			}
			if got := workspaceNames(t, trash.dir); len(got) != 0 {
				t.Fatalf("trash = %v", got)
			}
		})
	}
}

// The target can come to hold a source after the plan was made.
func TestCopyPlanBlockedByOtherSourceLater(t *testing.T) {
	w, trash, outside := replaceWorkspace(t)
	putWorkspaceFile(t, outside, "foo/bar", "NEW")
	putWorkspaceFile(t, outside, "elsewhere/bar", "OLD")
	putWorkspaceFile(t, w.Root(), "foo/bar", "OLD")
	link := filepath.Join(outside, "link")
	workspaceSymlink(t, "elsewhere", link)
	p := planImport(t, w, w.Root(), filepath.Join(outside, "foo"), filepath.Join(link, "bar"))
	if len(p.Conflicts) != 1 || p.Conflicts[0].Blocked {
		t.Fatalf("conflicts = %+v, want one to replace", p.Conflicts)
	}
	workspaceRequire(t, os.Remove(link))
	workspaceSymlink(t, filepath.Join(w.Root(), "foo"), link)
	_, err := p.Run(t.Context(), []workspace.ConflictChoice{workspace.ConflictReplace})
	workspaceExpect(t, err, workspace.ErrReplaceBlocked)
	workspaceFileContents(t, filepath.Join(w.Root(), "foo", "bar"), "OLD")
	workspaceFileContents(t, filepath.Join(w.Root(), "bar"), "OLD")
	if got := workspaceNames(t, trash.dir); len(got) != 0 {
		t.Fatalf("trash = %v", got)
	}
}

// Sources that cannot be copied, and those beside the target, block nothing.
func TestCopyPlanReplacesDespiteOtherSources(t *testing.T) {
	w, trash, outside := replaceWorkspace(t)
	putWorkspaceFile(t, outside, "foo/bar", "NEW")
	putWorkspaceFile(t, w.Root(), "foo/bar", "OLD")
	putWorkspaceFile(t, w.Root(), "food/x", "x")
	p := planImport(t, w, w.Root(), filepath.Join(outside, "gone", "a"), filepath.Join(outside, "foo"),
		filepath.Join(w.Root(), "gone"), filepath.Join(w.Root(), "food", "x"))
	if len(p.Conflicts) != 1 || p.Conflicts[0].Blocked {
		t.Fatalf("conflicts = %+v, want one to replace", p.Conflicts)
	}
	got, err := p.Run(t.Context(), []workspace.ConflictChoice{workspace.ConflictReplace})
	workspaceExpect(t, err, fs.ErrNotExist)
	if want := []string{filepath.Join(w.Root(), "foo"), filepath.Join(w.Root(), "x")}; !slices.Equal(got, want) {
		t.Fatalf("Run = %v, want %v", got, want)
	}
	workspaceFileContents(t, filepath.Join(w.Root(), "foo", "bar"), "NEW")
	workspaceFileContents(t, filepath.Join(trash.dir, "foo", "bar"), "OLD")
}

func TestCopyPlanMultiRoot(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	workspaceRequire(t, err)
	trash := &dirTrasher{dir: filepath.Join(base, "trash")}
	workspaceRequire(t, os.Mkdir(trash.dir, 0o755))
	putWorkspaceFile(t, base, "one/lib/a.txt", "one")
	putWorkspaceFile(t, base, "two/lib/a.txt", "two")
	putWorkspaceFile(t, base, "two/a.txt", "from two")
	putWorkspaceFile(t, base, "one/a.txt", "from one")
	one, two := filepath.Join(base, "one"), filepath.Join(base, "two")
	w, _, err := workspace.OpenMulti(workspace.MultiOptions{Folders: []workspace.FolderSpec{
		{Path: one}, {Path: two}, {Path: filepath.Join(one, "lib")},
	}}, workspace.Options{Trasher: trash})
	workspaceRequire(t, err)
	t.Cleanup(func() { _ = w.Close() })

	p, err := w.PlanCopy(t.Context(), []string{filepath.Join(two, "a.txt"), filepath.Join(two, "lib")}, one)
	workspaceRequire(t, err)
	if len(p.Conflicts) != 2 || p.Conflicts[0].Blocked || !p.Conflicts[1].Blocked {
		t.Fatalf("conflicts = %+v, want the open folder blocked", p.Conflicts)
	}
	got, err := p.Run(t.Context(), []workspace.ConflictChoice{workspace.ConflictReplace, workspace.ConflictReplace})
	workspaceExpect(t, err, workspace.ErrReplaceBlocked)
	if !slices.Equal(got, []string{filepath.Join(one, "a.txt")}) {
		t.Fatalf("Run = %v", got)
	}
	workspaceFileContents(t, filepath.Join(one, "a.txt"), "from two")
	workspaceFileContents(t, filepath.Join(one, "lib", "a.txt"), "one")
	workspaceFileContents(t, filepath.Join(trash.dir, "a.txt"), "from one")
}

func TestUploadPlan(t *testing.T) {
	const root = "/remote-only/repo"
	open := func(t *testing.T) (*workspace.Workspace, *fakeRemoteBackend) {
		backend := newFakeRemoteBackend(root)
		for _, name := range []string{"a.txt", "b.txt", "b copy.txt", "c.txt"} {
			backend.putFile(root+"/"+name, []byte("old "+name), false)
		}
		backend.putFile(root+"/dir/x", nil, false)
		w, err := workspace.OpenRemote("ssh://box/repo", root, fsutil.POSIXStyle(), backend, workspace.Options{})
		workspaceRequire(t, err)
		t.Cleanup(func() { _ = w.Close() })
		return w, backend
	}
	contents := func(t *testing.T, w *workspace.Workspace, name string) string {
		t.Helper()
		res, err := w.ReadFile(t.Context(), root+"/"+name, workspace.ReadFileOptions{})
		workspaceRequire(t, err)
		return string(res.Data)
	}
	read := func(_ context.Context, path string) ([]byte, error) { return []byte("new " + path), nil }
	file := func(parts ...string) string { return filepath.Join(append([]string{"local"}, parts...)...) }

	w, _ := open(t)
	srcs := []string{file("a.txt"), file("b.txt"), file("c.txt"), file("dir"), file("new.txt"), file("more", "new.txt")}
	p, err := w.PlanUpload(t.Context(), srcs, root)
	workspaceRequire(t, err)
	if len(p.Conflicts) != 4 || p.Conflicts[0].Blocked || !p.Conflicts[3].Blocked || !p.Conflicts[3].TargetIsDir {
		t.Fatalf("conflicts = %+v", p.Conflicts)
	}
	paths, failed := p.Upload(t.Context(), []workspace.ConflictChoice{
		workspace.ConflictReplace, workspace.ConflictKeepBoth, workspace.ConflictSkip, workspace.ConflictReplace,
	}, read)
	if want := []string{root + "/a.txt", root + "/b copy 2.txt", root + "/new.txt", root + "/new copy.txt"}; !slices.Equal(paths, want) {
		t.Fatalf("Upload = %v, want %v", paths, want)
	}
	if len(failed) != 1 || failed[0].Source != file("dir") || !errors.Is(failed[0].Err, workspace.ErrReplaceBlocked) {
		t.Fatalf("failed = %+v, want the folder", failed)
	}
	for name, want := range map[string]string{"a.txt": "new " + file("a.txt"), "b.txt": "old b.txt", "c.txt": "old c.txt", "new.txt": "new " + file("new.txt")} {
		if got := contents(t, w, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	// What changes after the plan is never overwritten.
	w, backend := open(t)
	p, err = w.PlanUpload(t.Context(), []string{file("a.txt"), file("late.txt")}, root)
	workspaceRequire(t, err)
	backend.putFile(root+"/a.txt", []byte("changed"), false)
	backend.putFile(root+"/late.txt", []byte("late"), false)
	paths, failed = p.Upload(t.Context(), []workspace.ConflictChoice{workspace.ConflictReplace}, read)
	if len(paths) != 0 || len(failed) != 2 {
		t.Fatalf("Upload = %v, %+v, want two failures", paths, failed)
	}
	for _, f := range failed {
		workspaceExpect(t, f.Err, workspace.ErrTargetChanged)
	}
	if a, late := contents(t, w, "a.txt"), contents(t, w, "late.txt"); a != "changed" || late != "late" {
		t.Fatalf("remote files = %q, %q", a, late)
	}

	// Copies within the remote workspace keep getting free names.
	q, err := w.PlanCopy(t.Context(), []string{root + "/a.txt"}, root+"/dir")
	workspaceRequire(t, err)
	if len(q.Conflicts) != 0 {
		t.Fatalf("remote copy conflicts = %+v", q.Conflicts)
	}
	local := fileWorkspace(t, workspace.Options{})
	_, err = local.PlanUpload(t.Context(), nil, local.Root())
	workspaceExpect(t, err, errors.ErrUnsupported)
}
