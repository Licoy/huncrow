package search

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestListingGit(t *testing.T) {
	repo, git, env := listingGitRepo(t)
	root := filepath.Join(repo, "sub")
	writeListingFile(t, repo, ".gitignore", "/sub/standard.txt\n/sub/tracked.txt\n")
	writeListingFile(t, repo, ".git/info/exclude", "/sub/info.txt\n")
	writeListingFile(t, repo, ".ignore", "/sub/workspace.txt\n")
	writeListingFile(t, root, ".ignore", "/nested/extra.txt\n")
	for _, name := range []string{"standard.txt", "tracked.txt", "info.txt", "workspace.txt",
		"unused.o", "deleted.txt", "visible with spaces.txt", "nested/extra.txt"} {
		writeListingFile(t, root, name, "content")
	}
	writeListingFile(t, repo, "outside.txt", "outside")
	runListingGit(t, git, env, repo, "add", "-f", "--", "sub/tracked.txt", "sub/deleted.txt")
	if err := os.Remove(filepath.Join(root, "deleted.txt")); err != nil {
		t.Fatal(err)
	}

	// The caller's config may add standard exclusions. The process's Git index
	// setting must not replace the index in the repository being searched.
	globalIgnore := filepath.Join(t.TempDir(), "excludes")
	writeListingFile(t, filepath.Dir(globalIgnore), "excludes", "*.o\n")
	env = append(env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.excludesFile",
		"GIT_CONFIG_VALUE_0="+globalIgnore)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(repo, "ambient-index"))

	want := []string{".ignore", "tracked.txt", "visible with spaces.txt"}
	if runtime.GOOS != "windows" {
		writeListingFile(t, root, "line\nbreak.txt", "newline")
		want = append(want, "line\nbreak.txt")
	}
	o := listOptions{git: git, env: env, useIgnoreFiles: true}
	checkListing(t, root, o, want...)
	o.useIgnoreFiles = false
	// A bare name is looked up on the caller's PATH, never in the workspace.
	o.git = filepath.Base(git)
	o.env = append(append([]string(nil), env...), "PATH="+filepath.Dir(git))
	writeListingFile(t, root, o.git, "#!/bin/sh\nexit 1\n")
	want = append(want, o.git)
	checkListing(t, root, o, append(want, "workspace.txt", "nested/extra.txt")...)
}

func TestListingFallback(t *testing.T) {
	repo, _, _ := listingGitRepo(t)
	root := filepath.Join(repo, "project")
	writeListingFile(t, repo, ".gitignore", "/project/ignored.txt\n")
	writeListingFile(t, repo, ".git/info/exclude", "/project/info.txt\n")
	writeListingFile(t, repo, ".ignore", "/project/extra.txt\n")
	writeListingFile(t, root, "nested/.git/config", "metadata")
	for _, name := range []string{"shown.txt", "ignored.txt", "info.txt", "extra.txt", "cache/blob"} {
		writeListingFile(t, root, name, "content")
	}
	exclude, err := compileGlobs([]string{"cache/"})
	if err != nil {
		t.Fatal(err)
	}
	o := listOptions{
		git:            filepath.Join(root, "missing-git"),
		useIgnoreFiles: true,
		exclude:        exclude,
	}
	checkListing(t, root, o, "shown.txt")
	o.git = ""
	checkListing(t, root, o, "shown.txt")
	o.useIgnoreFiles = false
	checkListing(t, root, o, "extra.txt", "ignored.txt", "info.txt", "shown.txt")
}

func TestListingWorktreeExclude(t *testing.T) {
	repo, git, env := listingGitRepo(t)
	runListingGit(t, git, env, repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test",
		"commit", "--allow-empty", "-m", "fixture")
	root := filepath.Join(t.TempDir(), "linked")
	runListingGit(t, git, env, repo, "worktree", "add", "--detach", root)
	writeListingFile(t, repo, ".git/info/exclude", "/excluded.txt\n")
	writeListingFile(t, root, "excluded.txt", "excluded")
	writeListingFile(t, root, "visible.txt", "visible")
	checkListing(t, root, listOptions{useIgnoreFiles: true}, "visible.txt")
}

func TestListingSubtree(t *testing.T) {
	root := t.TempDir()
	writeListingFile(t, root, ".ignore", "/area/hidden.txt\n/elsewhere/\n")
	writeListingFile(t, root, "top.txt", "top")
	writeListingFile(t, root, "area/hidden.txt", "ignored")
	writeListingFile(t, root, "area/visible.txt", "visible")
	writeListingFile(t, root, "area/cache/intermediate.txt", "excluded")
	writeListingFile(t, root, "elsewhere/unseen.txt", "ignored")
	exclude, err := compileGlobs([]string{"area/cache"})
	if err != nil {
		t.Fatal(err)
	}
	o := listOptions{useIgnoreFiles: true, exclude: exclude}
	var got []string
	visit := func(rel string) error {
		got = append(got, rel)
		return nil
	}
	for _, start := range []string{"area", "area/cache", "elsewhere", "../outside", "missing"} {
		if err := walkFiles(t.Context(), root, start, o, visit); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"area/visible.txt"}; !slices.Equal(got, want) {
		t.Fatalf("visited %q, want %q", got, want)
	}
}

func TestListingSymlinks(t *testing.T) {
	root, git, env := listingGitRepo(t)
	writeListingFile(t, root, "keep.txt", "content")
	writeListingFile(t, root, "alias/content.txt", "tracked")
	runListingGit(t, git, env, root, "add", "--", "alias/content.txt")
	if err := os.RemoveAll(filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	writeListingFile(t, outside, "content.txt", "outside")
	if err := os.Symlink(outside, filepath.Join(root, "alias")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, "keep.txt"), filepath.Join(root, "file-link")); err != nil {
		t.Fatal(err)
	}
	// The tracked path behind the link is listed from the link's directory.
	checkListing(t, root, listOptions{git: git, env: env}, "alias/content.txt", "keep.txt")
	checkListing(t, root, listOptions{}, "alias/content.txt", "keep.txt")
}

func TestListingGitRejectsInvalidPaths(t *testing.T) {
	root := t.TempDir()
	writeListingFile(t, root, "regular.txt", "regular")
	writeListingFile(t, root, ".git/config", "metadata")
	output := "regular.txt\x00regular.txt\x00.git/config\x00./regular.txt\x00" +
		"../outside.txt\x00/absolute.txt\x00missing.txt\x00"
	var got []string
	err := visitGitPaths(t.Context(), root, output, listOptions{}, func(rel string) error {
		got = append(got, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"regular.txt"}; !slices.Equal(got, want) {
		t.Fatalf("visited %q, want %q", got, want)
	}
}

func TestListingStops(t *testing.T) {
	root := t.TempDir()
	writeListingFile(t, root, "a.txt", "a")
	writeListingFile(t, root, "b.txt", "b")
	walks := map[string]func(context.Context, func(string) error) error{
		"walk": func(ctx context.Context, visit func(string) error) error {
			return walkFiles(ctx, root, ".", listOptions{}, visit)
		},
		"git": func(ctx context.Context, visit func(string) error) error {
			return visitGitPaths(ctx, root, "a.txt\x00b.txt\x00", listOptions{}, visit)
		},
	}
	for name, walk := range walks {
		t.Run(name, func(t *testing.T) {
			want := errors.New("visitor stopped")
			n := 0
			err := walk(t.Context(), func(string) error {
				n++
				return want
			})
			if err != want || n != 1 {
				t.Fatalf("visitor error = %v after %d visits, want original error after one visit", err, n)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			n = 0
			err = walk(ctx, func(string) error {
				n++
				cancel()
				return nil
			})
			if !errors.Is(err, context.Canceled) || n != 1 {
				t.Fatalf("cancellation = %v after %d visits, want context.Canceled after one visit", err, n)
			}
		})
	}
}

func listingGitRepo(t testing.TB) (root, git string, env []string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is unavailable")
	}
	root = t.TempDir()
	home := t.TempDir()
	env = []string{"HOME=" + home, "USERPROFILE=" + home, "XDG_CONFIG_HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1", "LC_ALL=C"}
	if value, ok := os.LookupEnv("SYSTEMROOT"); ok {
		env = append(env, "SYSTEMROOT="+value)
	}
	runListingGit(t, git, env, root, "init")
	return root, git, env
}

func runListingGit(t testing.TB, git string, env []string, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), git, args...)
	cmd.Dir, cmd.Env = dir, env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeListingFile(t *testing.T, root, rel, body string) {
	t.Helper()
	name := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func checkListing(t *testing.T, root string, o listOptions, want ...string) {
	t.Helper()
	var got []string
	err := listFiles(t.Context(), root, o, func(rel string) error {
		got = append(got, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("listed %q, want %q", got, want)
	}
}

func TestListingGitNestedRepositories(t *testing.T) {
	root, git, env := listingGitRepo(t)
	env = append(env, "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	writeListingFile(t, root, "top.txt", "top")

	// A repository nested in the workspace and not tracked by it.
	nested := filepath.Join(root, "services", "api")
	writeListingFile(t, nested, ".gitignore", "/build/\n")
	writeListingFile(t, nested, "src/Handler.java", "class Handler {}")
	writeListingFile(t, nested, "build/Handler.class", "binary")
	runListingGit(t, git, env, nested, "init")

	// A submodule.
	module := t.TempDir()
	runListingGit(t, git, env, module, "init")
	writeListingFile(t, module, "lib.txt", "lib")
	runListingGit(t, git, env, module, "add", "lib.txt")
	runListingGit(t, git, env, module, "commit", "-m", "lib")
	runListingGit(t, git, env, root, "-c", "protocol.file.allow=always", "submodule", "add", module, "libs/module")

	checkListing(t, root, listOptions{git: git, env: env, useIgnoreFiles: true},
		".gitmodules", "top.txt", "services/api/.gitignore", "services/api/src/Handler.java", "libs/module/lib.txt")
}

func TestListingSkipsUnreadableDirectories(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission bits do not keep this user from reading")
	}
	root, git, env := listingGitRepo(t)
	writeListingFile(t, root, "top.txt", "top")
	writeListingFile(t, root, "locked/tracked.txt", "tracked")
	writeListingFile(t, root, "locked/inner/file.txt", "file")
	runListingGit(t, git, env, root, "add", "locked/tracked.txt")
	locked := filepath.Join(root, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })

	for _, o := range []listOptions{{useIgnoreFiles: true}, {git: git, env: env, useIgnoreFiles: true}} {
		var skipped []string
		o.skip = func(rel string) { skipped = append(skipped, rel) }
		checkListing(t, root, o, "top.txt")
		if !slices.Equal(skipped, []string{"locked"}) {
			t.Fatalf("git %q: skipped %q, want [locked]", o.git, skipped)
		}
	}

	ix := NewIndex(root, IndexOptions{UseIgnoreFiles: true})
	refreshIndex(t, ix)
	checkIndex(t, ix, "top.txt")
	if count, first := ix.Skipped(); count != 1 || first != "locked" {
		t.Fatalf("index skipped %d, first %q", count, first)
	}
}

func TestRunSkipsUnreadableEntries(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission bits do not keep this user from reading")
	}
	root := searchTempDir(t)
	writeSearchFixture(t, root, "a.txt", "needle")
	writeSearchFixture(t, root, "locked/b.txt", "needle")
	writeSearchFixture(t, root, "z.txt", "needle")
	private := writeSearchFixture(t, root, "private.txt", "needle")
	for _, name := range []string{filepath.Join(root, "locked"), private} {
		if err := os.Chmod(name, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(name, 0o755) })
	}
	results, summary := collectSearch(t, root, Query{Pattern: "needle"})
	if len(results) != 2 || summary.Files != 2 || summary.Skipped != 2 {
		t.Fatalf("found %d files, summary %+v", len(results), summary)
	}
}
