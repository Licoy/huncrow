package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestGitFolderRelOfAndFolderFor(t *testing.T) {
	folders := []gitRepoFolder{{root: "/a", label: "app"}, {root: "/b", label: "app (x)"}, {root: "/c", label: "lib"}}
	cases := []struct {
		rel, root, local string
		ok               bool
	}{
		{"app", "/a", ".", true},
		{"app/sub/mod", "/a", "sub/mod", true},
		{"app (x)", "/b", ".", true},
		{"app (x)/vendor", "/b", "vendor", true},
		{"lib/x", "/c", "x", true},
		{"application", "", "", false},
		{"other", "", "", false},
	}
	for _, c := range cases {
		f, local, ok := gitRepoFolderFor(folders, c.rel)
		if ok != c.ok || ok && (f.root != c.root || local != c.local) {
			t.Errorf("gitRepoFolderFor(%q) = (%+v, %q, %v), want (%q, %q, %v)", c.rel, f, local, ok, c.root, c.local, c.ok)
		}
	}
	if _, _, ok := gitRepoFolderFor(nil, "app"); ok {
		t.Error("single-root workspaces have no folders")
	}
	if rel, ok := folderRelOf("", "a/b"); !ok || rel != "a/b" {
		t.Errorf("folderRelOf without label = (%q, %v)", rel, ok)
	}
	rs := &repoState{folder: "app", repoRel: "sub"}
	if got := rs.discoveryRel(); got != "app/sub" {
		t.Errorf("discoveryRel = %q, want app/sub", got)
	}
	rs.repoRel = "."
	if got := rs.discoveryRel(); got != "app" {
		t.Errorf("discoveryRel = %q, want app", got)
	}

	g := &gitState{}
	if g.hasInitializedRepo() {
		t.Error("no discovered repository")
	}
	g.discovery.Repos = []gitx.DiscoveredRepo{{Rel: "sub", Initialized: false}}
	if g.hasInitializedRepo() {
		t.Error("an uninitialized submodule cannot be opened")
	}
	g.discovery.Repos = append(g.discovery.Repos, gitx.DiscoveredRepo{Rel: "wt", Initialized: true, NeedsConsent: true})
	if !g.hasInitializedRepo() {
		t.Error("a repository needing consent can be chosen in the picker")
	}
}

// Issue #74: in a multi-root workspace (e.g. a repository and its linked
// worktree side by side), each repository's changes map to its own folder,
// and the working-tree diff of a changed file opens.
func TestGitMultiRootLinkedWorktreeDiff(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	base := evalTempDir(t)
	mainDir := filepath.Join(base, "main")
	linkedDir := filepath.Join(base, "linked")
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(gitPath, append([]string{"-c", "core.longpaths=true"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(base, "absent-global-config"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(mainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(mainDir, "init", "-q")
	write(filepath.Join(mainDir, "src", "f.txt"), "base\n")
	runGit(mainDir, "add", ".")
	runGit(mainDir, "commit", "-q", "-m", "initial")
	runGit(mainDir, "worktree", "add", "-q", "-b", "feature", linkedDir)
	write(filepath.Join(mainDir, "src", "f.txt"), "base\nmain\n")
	write(filepath.Join(linkedDir, "src", "f.txt"), "base\nlinked\n")

	data := t.TempDir()
	w, updates := openTestMultiRootWithUpdates(t, data, []workspace.FolderSpec{{Path: mainDir}, {Path: linkedDir}})
	ids, _, err := inspectMultiRootTrust(w.stateDir(), w.ws.Roots())
	if err != nil {
		t.Fatal(err)
	}
	w.saveWorkspaceTrustMulti(ids)
	t.Cleanup(w.closeAllRepos)
	loaded := func(root string) *repoState {
		rs := w.git.repoFor(filepath.Join(root, "src", "f.txt"))
		if rs == nil || !rs.loaded || rs.repo == nil {
			return nil
		}
		return rs
	}
	runUpdateLoop(t, updates, func() bool { return loaded(mainDir) != nil && loaded(linkedDir) != nil })

	for _, c := range []struct{ root, want string }{
		{mainDir, "base\nmain\n"},
		{linkedDir, "base\nlinked\n"},
	} {
		file := filepath.Join(c.root, "src", "f.txt")
		rs := loaded(c.root)
		if real, err := filepath.EvalSymlinks(rs.repo.Root()); err != nil || !w.pathStyle().Equal(real, c.root) {
			t.Fatalf("repoFor(%q) is the repository at %q (%v)", file, rs.repo.Root(), err)
		}
		if got := rs.absPath("src/f.txt"); !w.pathStyle().Equal(got, file) {
			t.Fatalf("absPath(src/f.txt) = %q, want %q", got, file)
		}
		if rel, ok := rs.relPath(w.git.discovery.Repos, file); !ok || rel != "src/f.txt" {
			t.Fatalf("relPath(%q) = (%q, %v), want src/f.txt", file, rel, ok)
		}
		if _, ok := w.git.treeMarks[repoStateKeyWithStyle(w.pathStyle(), file)]; !ok {
			t.Fatalf("file tree has no change mark for %q: %v", file, w.git.treeMarks)
		}

		// Discard recovery and the log's path picker use the repository's folder.
		if roots := gitRecoveryRoots(w.ws, rs, rs.repo); len(roots) != 1 || !w.pathStyle().Equal(roots[0], c.root) {
			t.Fatalf("recovery roots of %q = %v, want its folder", c.root, roots)
		}
		if got := gitLogPathRoot(w.ws.Root(), []*repoState{rs}); !w.pathStyle().Equal(got, c.root) {
			t.Fatalf("log path picker root of %q = %q", c.root, got)
		}

		w.openDiffFor(rs, diffWorking, rs.absPath("src/f.txt"), -1)
		tab := w.activeTab()
		if tab == nil || tab.diff == nil {
			t.Fatal("diff tab did not open")
		}
		runUpdateLoop(t, updates, func() bool { return !tab.diff.loading })
		d := tab.diff
		if d.err != "" || d.st == nil {
			t.Fatalf("diff of %q failed: %q", file, d.err)
		}
		if old, now := d.st.Old.String(), d.st.New.String(); old != "base\n" || now != c.want {
			t.Fatalf("diff of %q = %q -> %q, want %q -> %q", file, old, now, "base\n", c.want)
		}
	}
	if roots := gitRecoveryRoots(w.ws, nil, nil); len(roots) != 2 {
		t.Fatalf("recovery roots without a repository = %v, want every folder", roots)
	}
	if got := gitLogPathRoot(mainDir, nil); got != mainDir {
		t.Fatalf("log path picker root without a repository = %q", got)
	}
	if !w.git.hasInitializedRepo() {
		t.Fatal("discovered repositories should offer the repository picker")
	}
	if len(w.git.discovery.Repos) != 2 {
		t.Fatalf("discovered %+v, want the repository and its linked worktree", w.git.discovery.Repos)
	}
	for _, r := range w.git.discovery.Repos {
		if r.Kind != gitx.RepoEnclosing {
			t.Fatalf("discovered %+v, want an enclosing repository per folder", r)
		}
	}
}
