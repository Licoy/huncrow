package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/locales"
)

type worktreeLogTest struct {
	w            *Workbench
	rs           *repoState
	main, linked gitx.Worktree
	git          func(...string)
	updates      chan func()
}

func newWorktreeLogTest(t *testing.T) worktreeLogTest {
	t.Helper()
	w := newTestWorkbench(t, "")
	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }
	t.Cleanup(w.closeAllRepos)
	base := t.TempDir()
	repo, root, git := initTempGitAt(t, filepath.Join(base, "original"), map[string]string{"a.txt": "contents"})
	linked := filepath.Join(base, "side directory")
	git("worktree", "add", "-qb", "feature/topic", linked)
	git("-C", linked, "commit", "-qm", "linked only", "--allow-empty")
	git("commit", "-qm", "main only", "--allow-empty")
	target := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: root, Rel: "original", Initialized: true}
	rs := w.openRepoState(target, repo, filepath.Dir(root), root, ".", target.Rel)
	w.git.discovery = gitx.Discovery{Repos: []gitx.DiscoveredRepo{target}}
	w.activateRepoState(rs)
	w.loadGitWorktreesFor(rs)
	runNextUpdate(t, updates, "worktree list")
	if len(rs.worktrees) != 2 || !rs.worktrees[0].Main || rs.worktrees[1].Branch != "feature/topic" {
		t.Fatalf("worktrees = %+v", rs.worktrees)
	}
	return worktreeLogTest{w, rs, rs.worktrees[0], rs.worktrees[1], git, updates}
}

func (f worktreeLogTest) refresh(t *testing.T) {
	t.Helper()
	f.w.loadGitLog(true, false)
	waitUpdateUntil(t, f.updates, func() bool { return !f.w.git.log.loading }, "worktree log")
}

func TestGitLogWorktreeScopeAndRestore(t *testing.T) {
	f := newWorktreeLogTest(t)
	w, s := f.w, &f.w.git.log
	base := filepath.Dir(f.main.Path)
	repo, root, _ := initTempGitAt(t, filepath.Join(base, "other"), map[string]string{"b.txt": "other"})
	target := gitx.DiscoveredRepo{Kind: gitx.RepoNested, Root: root, Rel: "other", Initialized: true}
	other := w.openRepoState(target, repo, base, root, ".", target.Rel)
	w.git.discovery.Repos = append(w.git.discovery.Repos, target)
	w.activateRepoState(other)
	tab := &docTab{id: 1, kind: kindText, path: filepath.Join(root, "b.txt")}
	w.tabs = []*docTab{tab}
	w.activate(tab.id, false)
	w.selectAllGitLogRepos()
	before := slices.Clone(s.repoFilter)
	if !s.multi || len(before) != 2 {
		t.Fatal("expected both repositories before filtering")
	}
	s.state.Refs = []string{"refs/heads/" + f.main.Branch}
	w.selectGitLogWorktree(f.rs, f.linked)
	f.refresh(t)
	if s.err != "" || s.multi || w.gitLogSingleRepo() != f.rs || len(s.entries) != 2 || s.entries[0].commit.Hash != f.linked.Head {
		t.Fatalf("worktree log = %+v, multi=%v err=%q", s.entries, s.multi, s.err)
	}
	for _, e := range s.entries {
		if e.repo != f.rs || e.commit.Hash == f.main.Head {
			t.Fatalf("unrelated entry %+v", e)
		}
	}
	status, err := f.rs.repo.Status(t.Context())
	if err != nil || status.Head != f.main.Head || status.Branch != f.main.Branch || w.git.repoState != other || w.activeEditorRepo() != other || tab.path != filepath.Join(root, "b.txt") {
		t.Fatalf("selection changed checkout or active editor: %+v, %v", status, err)
	}
	w.selectGitLogWorktree(f.rs, f.main)
	w.clearGitLogWorktree()
	if !slices.Equal(s.repoFilter, before) || !s.multi || s.worktree != nil || !slices.Equal(s.state.Refs, []string{"refs/heads/" + f.main.Branch}) {
		t.Fatalf("scope not restored: %+v, %+v", s.repoFilter, s.state)
	}
}

func TestGitLogWorktreeRefreshDetachedAndRemoval(t *testing.T) {
	f := newWorktreeLogTest(t)
	w, s := f.w, &f.w.git.log
	w.selectGitLogWorktree(f.rs, f.linked)
	f.refresh(t)
	if len(s.commits) != 2 || s.commits[0].Hash != f.linked.Head {
		t.Fatalf("initial history = %+v, %q", s.commits, s.err)
	}
	f.git("-C", f.linked.Path, "switch", "--detach")
	f.git("-C", f.linked.Path, "commit", "-qm", "detached commit", "--allow-empty")
	page, _, err := s.worktree.read(t.Context(), f.rs.repo, gitx.LogOptions{Skip: 1}, nil)
	if err != nil || len(page.Commits) != 1 || page.Commits[0].Hash != s.commits[1].Hash {
		t.Fatalf("pagination lost initial HEAD: %+v, %v", page, err)
	}
	f.refresh(t)
	if len(s.commits) != 3 || s.commits[0].Subject != "detached commit" || !s.worktree.tree.Detached || describeWorktree(s.worktree.tree) != gitLogShort(s.commits[0].Hash) {
		t.Fatalf("detached history = %+v, %q", s.commits, s.err)
	}
	s.state.Text = f.main.Head
	f.refresh(t)
	if s.err != "" || s.exact != nil || len(s.commits) != 0 {
		t.Fatalf("unreachable hash: %+v / %+v / %q", s.exact, s.commits, s.err)
	}
	s.state.Text = ""
	f.refresh(t)
	f.git("worktree", "remove", f.linked.Path)
	f.refresh(t)
	if s.err != locales.GitLogWorktreeUnavailable() || s.worktree == nil || len(s.entries) != 0 || s.dirty {
		t.Fatalf("removed worktree = %+v / %q", s.entries, s.err)
	}
	w.clearGitLogWorktree()
	f.refresh(t)
	if s.err != "" || len(s.commits) == 0 {
		t.Fatalf("clear unavailable worktree = %+v / %q", s.commits, s.err)
	}
}

func TestGitLogWorktreeMenuAndRepoChange(t *testing.T) {
	f := newWorktreeLogTest(t)
	w, s := f.w, &f.w.git.log
	repos := []*repoState{f.rs}
	_, _, items := extractMenuSearch(w.gitLogWorktreeEntries(repos))
	if len(items) != 2 || items[0].Note != locales.GitLogCurrentWorktree() || items[1].Note != "" {
		t.Fatalf("worktree labels = %+v", items)
	}
	for _, query := range []string{"TOPIC", "side directory", f.linked.Path} {
		matches := filterMenuEntries(items, query)
		if len(matches) != 1 || !strings.Contains(matches[0].Tooltip, f.linked.Path) {
			t.Fatalf("matches for %q = %+v", query, matches)
		}
	}
	items[1].Do()
	if s.worktree == nil || s.worktree.tree != f.linked || !w.bottomOpen || w.section != sectionGitLog {
		t.Fatal("worktree selection did not open the filtered log")
	}
	w.loadGitLog(true, true)
	w.bindGitLogRepo(f.rs)
	runNextUpdate(t, f.updates, "worktree refresh")
	runNextUpdate(t, f.updates, "discarded load after explicit repository binding")
	if len(s.entries) != 0 || s.worktree != nil {
		t.Fatalf("stale worktree result = %+v, %+v", s.worktree, s.entries)
	}
	w.selectGitLogWorktree(f.rs, f.linked)
	w.toggleGitLogRef("refs/heads/" + f.main.Branch)
	if s.worktree != nil || len(s.state.Refs) != 1 || s.state.Refs[0] != "refs/heads/"+f.main.Branch {
		t.Fatalf("branch filter did not replace worktree: %+v, %+v", s.worktree, s.state)
	}
}

func TestGitLogWorktreeExternalCreationAndFollow(t *testing.T) {
	f := newWorktreeLogTest(t)
	w, s, rs := f.w, &f.w.git.log, f.rs
	f.git("worktree", "remove", f.linked.Path)
	w.loadGitWorktreesFor(rs)
	runNextUpdate(t, f.updates, "single worktree")
	if len(rs.worktrees) != 1 {
		t.Fatalf("after removal = %+v", rs.worktrees)
	}
	rs.loaded = true
	f.git("worktree", "add", "--detach", f.linked.Path, "feature/topic")
	f.git("-C", f.linked.Path, "mv", "a.txt", "renamed.txt")
	f.git("-C", f.linked.Path, "commit", "-qm", "linked rename")
	w.gitFocused()
	waitUpdateUntil(t, f.updates, func() bool { return len(rs.worktrees) == 2 }, "new detached worktree after focus")
	s.state.Head = true
	s.state.Paths, s.state.Follow = []string{"renamed.txt"}, true
	w.selectGitLogWorktree(rs, rs.worktrees[1])
	f.refresh(t)
	if s.err != "" || len(s.commits) != 2 || s.commits[0].Subject != "linked rename" || s.commits[1].Path != "a.txt" || s.appliedFollowPath != "renamed.txt" {
		t.Fatalf("followed history = %+v / %q", s.commits, s.err)
	}
	w.clearGitLogWorktree()
	f.refresh(t)
	if !s.state.Head || !s.state.Follow || len(s.commits) != 0 || s.err != "" {
		t.Fatalf("restored history = %+v / %+v / %q", s.state, s.commits, s.err)
	}
}

func TestGitLogWorktreeCoalescedReads(t *testing.T) {
	f := newWorktreeLogTest(t)
	w, rs := f.w, f.rs
	w.loadGitWorktreesFor(rs)
	first := rs.worktreesRead
	if first == nil {
		t.Fatal("expected a background read")
	}
	f.git("worktree", "remove", f.linked.Path)
	w.loadGitWorktreesFor(rs)
	w.loadGitWorktreesFor(rs)
	if rs.worktreesRead != first {
		t.Fatal("parallel worktree reads started")
	}
	runNextUpdate(t, f.updates, "stale worktree list")
	if rs.worktreesRead == nil || rs.worktreesRead == first || len(rs.worktrees) != 2 {
		t.Fatal("the old result must be dropped and a single new read started")
	}
	runNextUpdate(t, f.updates, "current worktree list")
	if rs.worktreesRead != nil || len(rs.worktrees) != 1 {
		t.Fatalf("worktree list after refresh = %+v", rs.worktrees)
	}
}

func TestGitLogWorktreeRefreshWhileReading(t *testing.T) {
	f := newWorktreeLogTest(t)
	w, rs := f.w, f.rs
	w.selectGitLogWorktree(rs, f.linked)
	w.loadGitWorktreesFor(rs)
	<-rs.worktreesRead.done
	f.git("-C", f.linked.Path, "commit", "-qm", "new tip", "--allow-empty")
	w.loadGitWorktreesFor(rs)
	w.loadGitLog(true, false)
	waitUpdateUntil(t, f.updates, func() bool { return !w.git.log.loading && rs.worktreesRead == nil }, "newest worktree log")
	s := &w.git.log
	if s.err != "" || len(s.commits) != 3 || s.commits[0].Subject != "new tip" {
		t.Fatalf("latest worktree log = %+v, %q", s.commits, s.err)
	}
}

func (f worktreeLogTest) openMenu(t *testing.T, id string) {
	t.Helper()
	f.w.openAnchoredMenu(id, nil)
	f.w.gitLogWorktreeEntries([]*repoState{f.rs})
	f.w.menu.justOpened = false // renderMenuOverlay consumes the first pass.
	if f.rs.worktreesRead == nil {
		t.Fatal("opening the menu did not request a worktree list")
	}
	waitUpdateUntil(t, f.updates, func() bool {
		return f.rs.worktreesRead == nil && !f.w.git.log.loading
	}, "worktree menu refresh")
}

func TestGitLogWorktreeMenuRefreshDetached(t *testing.T) {
	f := newWorktreeLogTest(t)
	w, s := f.w, &f.w.git.log
	f.git("-C", f.linked.Path, "switch", "--detach")
	w.selectGitLogWorktree(f.rs, f.linked)
	f.refresh(t)
	f.git("-C", f.linked.Path, "switch", "--detach", f.main.Head)
	s.worktreeQuery = "side directory"
	f.openMenu(t, "title-worktree")
	_, _, entries := extractMenuSearch(w.gitLogWorktreeEntries([]*repoState{f.rs}))
	matches := filterMenuEntries(entries, s.worktreeQuery)
	if len(matches) != 1 || !matches[0].Selected || matches[0].Label != gitLogShort(f.main.Head) {
		t.Fatalf("refreshed menu = %+v", matches)
	}
	if s.err != "" || len(s.commits) == 0 || s.commits[0].Hash != f.main.Head || f.rs.worktreesRead != nil {
		t.Fatalf("unexpected history or repeated read: %+v, %q, %p", s.commits, s.err, f.rs.worktreesRead)
	}
	w.closePopupMenu()
	generation := s.generation
	f.openMenu(t, "log-filter-worktree")
	if s.generation != generation {
		t.Fatal("an unchanged worktree triggered another log load")
	}
}

func TestGitLogWorktreeMenuRestoreAfterRemoval(t *testing.T) {
	f := newWorktreeLogTest(t)
	w, s := f.w, &f.w.git.log
	f.git("worktree", "add", "--detach", filepath.Join(filepath.Dir(f.main.Path), "another"), "HEAD")
	w.selectGitLogWorktree(f.rs, f.linked)
	f.refresh(t)
	f.git("worktree", "remove", f.linked.Path)
	f.openMenu(t, "log-filter-worktree")
	if s.err != locales.GitLogWorktreeUnavailable() || len(s.commits) != 0 {
		t.Fatalf("removed worktree = %+v, %q", s.commits, s.err)
	}
	w.closePopupMenu()
	f.git("worktree", "add", f.linked.Path, f.linked.Branch)
	f.openMenu(t, "title-worktree")
	if s.err != "" || len(s.commits) == 0 || s.commits[0].Hash != f.linked.Head {
		t.Fatalf("restored worktree = %+v, %q", s.commits, s.err)
	}
}
