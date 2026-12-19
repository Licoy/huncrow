package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func TestGitLogBranchLevel(t *testing.T) {
	cases := []struct {
		name string
		it   branchItem
		want int
	}{
		{"all", branchItem{id: "all"}, 0},
		{"head", branchItem{id: "head"}, 0},
		{"section", branchItem{id: "remotes", header: "远程分支"}, 0},
		{"local", branchItem{branch: gitx.Branch{Name: "main"}}, 1},
		{"remote group", branchItem{id: "remote:origin", header: "origin 分支"}, 1},
		{"remote branch", branchItem{remote: "origin", branch: gitx.Branch{Name: "origin/main", Remote: true}}, 2},
		{"tag", branchItem{tag: gitx.Tag{Name: "v1"}}, 1},
	}
	for _, tc := range cases {
		if got := gitLogBranchLevel(tc.it); got != tc.want {
			t.Errorf("%s level = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestGitLogOptionsAndChips(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.FixedZone("test", 8*60*60))
	f := session.GitLog{Text: " a.* ", Head: true, Regex: true, MatchCase: true, Refs: []string{"refs/heads/main"},
		Authors: []string{"<author@example.com>"}, Paths: []string{"old.txt"}, Follow: true}
	for _, tc := range []struct {
		mode  string
		since time.Time
	}{
		{"24h", now.Add(-24 * time.Hour)}, {"7d", now.AddDate(0, 0, -7)}, {"30d", now.AddDate(0, 0, -30)},
	} {
		f.Date = tc.mode
		o, err := gitLogOptions(f, now)
		if err != nil || !o.Since.Equal(tc.since) || o.Text != "a.*" || o.Scope != gitx.LogHead ||
			!o.Regex || !o.MatchCase || !o.Follow || !slices.Equal(o.Refs, f.Refs) || !slices.Equal(o.Authors, f.Authors) || !slices.Equal(o.Paths, f.Paths) {
			t.Fatalf("options for %s = %+v, %v", tc.mode, o, err)
		}
	}
	f.Date, f.Since, f.Until = "custom", "2026-12-01", "2026-12-02"
	o, err := gitLogOptions(f, now)
	if err != nil || o.Since.Format(time.RFC3339) != "2026-12-01T00:00:00+08:00" || o.Until.Format(time.RFC3339) != "2026-12-02T23:59:59+08:00" {
		t.Fatalf("custom date options = %+v, %v", o, err)
	}
	f.Since = "2026-12-05"
	if _, err := gitLogOptions(f, now); err == nil {
		t.Fatal("accepted a reversed date range")
	}
	f.Since = "2026-15-01"
	if _, err := gitLogOptions(f, now); err == nil {
		t.Fatal("accepted an invalid date")
	}
	for _, paths := range [][]string{{}, {"."}, {"directory/"}, {"old.txt", "new.txt"}} {
		o, _ := gitLogOptions(session.GitLog{Paths: paths, Follow: true}, now)
		if o.Follow {
			t.Fatalf("follow enabled for %v", paths)
		}
	}
	f.Paths = toggleGitLogValue(f.Paths, "new.txt")
	if !slices.Equal(f.Paths, []string{"old.txt", "new.txt"}) {
		t.Fatalf("added paths = %v", f.Paths)
	}
	original := cloneGitLogState(f)
	for _, chip := range gitLogChips(f) {
		chip.remove(&f)
	}
	if got := gitLogChips(f); len(got) > 0 {
		t.Errorf("chips remaining after removal: %v", got)
	}
	if !slices.Equal(original.Paths, []string{"old.txt", "new.txt"}) {
		t.Errorf("removed a path from snapshot: %+v", original)
	}
}

func TestGitLogSessionRoundTrip(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	f := session.GitLog{Text: "subject", Refs: []string{"refs/heads/main"}, Authors: []string{"<me@example.com>"}, Paths: []string{"src/app.go"},
		Date: "7d", Regex: true, MatchCase: true, Follow: true, FileTree: true, BranchRatio: 21, DetailRatio: 62,
		MessageRatio: 37, Columns: map[string]float32{gitLogColAuthor: 180}}
	w := Workbench{section: sectionGitLog, bottomOpen: true}
	w.git.log.state = f
	snapshot := w.sessionState()
	snapshot.Root = root
	if err := session.Save(dir, snapshot); err != nil {
		t.Fatal(err)
	}
	restored, err := session.Load(dir, root)
	if err != nil || parsePanelView(restored.PanelView) != sectionGitLog || !restored.PanelOpen || !gitLogStatesEqual(restored.GitLog, f) {
		t.Fatalf("restored session = %+v, %v", restored, err)
	}
	w.git.log.state.MessageRatio = 52
	if restored.GitLog.MessageRatio != 37 || gitLogStatesEqual(restored.GitLog, w.git.log.state) {
		t.Fatal("resizing just the commit message did not change the saved layout")
	}
	w.git.log.state.Refs[0] = "refs/heads/changed"
	w.git.log.state.Columns[gitLogColAuthor] = 90
	if snapshot.GitLog.Refs[0] != "refs/heads/main" || snapshot.GitLog.Columns[gitLogColAuthor] != 180 {
		t.Fatal("session snapshot shares the live git log state")
	}
}

func TestGitLogLayoutSurvivesFilterChanges(t *testing.T) {
	layout := session.GitLog{BranchRatio: 22, DetailRatio: 67, MessageRatio: 36, FileTree: true,
		Columns: map[string]float32{gitLogColDate: 140}}
	query := cloneGitLogState(layout)
	query.Text, query.Head, query.Regex = "old", true, true
	query.Refs = []string{"refs/heads/main"}
	history := fileHistoryFilters(query, "src/old.go", false)
	if history.MessageRatio != layout.MessageRatio || history.Columns[gitLogColDate] != 140 || history.Text != "" {
		t.Fatalf("file history lost the layout or kept the query: %+v", history)
	}
	if cleared := gitLogWithoutFilters(history); !gitLogStatesEqual(cleared, layout) {
		t.Fatalf("clearing file history filters left %+v, want %+v", cleared, layout)
	}
}

func TestGitLogColumnWidths(t *testing.T) {
	author := gitLogColumnSpec(gitLogColAuthor)
	if w, ok := gitLogUserWidth(author, nil); ok || w != 0 {
		t.Fatalf("unset width = %v, %v", w, ok)
	}
	var st session.GitLog
	gitLogSetColumnWidth(&st, author, 10)
	if st.Columns[gitLogColAuthor] != author.min {
		t.Fatalf("stored width = %v, want the minimum", st.Columns[gitLogColAuthor])
	}
	if gitLogColumnFloor(author, st.Columns) != author.min {
		t.Fatal("floor ignored the stored width")
	}
	gitLogSetColumnWidth(&st, author, 180)
	if gitLogColumnFloor(gitLogColumnSpec(gitLogColSubject), st.Columns) != gitLogSubjectMin() {
		t.Fatal("subject floor changed without a stored width")
	}
	pinned := map[string]float32{gitLogColSubject: 220}
	if _, ok := gitLogUserWidth(gitLogColumnSpec(gitLogColSubject), pinned); ok {
		t.Fatal("a stored subject width pinned the title column")
	}
	if gitLogColumnFloor(gitLogColumnSpec(gitLogColSubject), pinned) != gitLogSubjectMin() {
		t.Fatal("subject floor followed a stored width")
	}
	plain := gitLogRowMinWidth(20, false, false, nil)
	wide := gitLogRowMinWidth(20, false, false, st.Columns)
	if wide != plain-author.min+180 {
		t.Fatalf("row minimum = %v, want %v", wide, plain-author.min+180)
	}
	gitLogClearColumnWidth(&st, gitLogColAuthor)
	if _, ok := st.Columns[gitLogColAuthor]; ok {
		t.Fatal("cleared width still stored")
	}

	st.Columns = map[string]float32{gitLogColDate: 140}
	cp := cloneGitLogState(st)
	cp.Columns[gitLogColDate] = 200
	if st.Columns[gitLogColDate] != 140 {
		t.Fatal("clone shares the column map")
	}
	if !gitLogStatesEqual(st, cloneGitLogState(st)) || gitLogStatesEqual(st, cp) {
		t.Fatal("column widths did not compare")
	}
}

func TestGitLogTransfer(t *testing.T) {
	author, date := gitLogColumnSpec(gitLogColAuthor), gitLogColumnSpec(gitLogColDate)
	// Dragging the date column's left edge outward (to the left) widens
	// the date and narrows the author.
	newAuthor, newDate, over, setAuthor, setDate := gitLogTransfer(104, 104, -20, 0, author, date)
	if !setAuthor || !setDate || newAuthor != 84 || newDate != 124 || over != 0 {
		t.Fatalf("drag date outward = author %v date %v over %v", newAuthor, newDate, over)
	}
	newAuthor, newDate, over, _, _ = gitLogTransfer(104, 104, 20, 0, author, date)
	if newAuthor != 124 || newDate != 84 || over != 0 {
		t.Fatalf("drag author outward = author %v date %v over %v", newAuthor, newDate, over)
	}
	newAuthor, newDate, over, _, _ = gitLogTransfer(104, date.min+5, 20, 0, author, date)
	if newAuthor != 109 || newDate != date.min || over != 15 {
		t.Fatalf("drag stopped at date minimum = author %v date %v over %v", newAuthor, newDate, over)
	}
	subject := gitLogColumnSpec(gitLogColSubject)
	_, newAuthor, over, setSubject, setAuthor := gitLogTransfer(300, 104, 10, 0, subject, author)
	if setSubject || !setAuthor || newAuthor != 94 || over != 0 {
		t.Fatalf("subject edge = set %v author %v over %v", setSubject, newAuthor, over)
	}
}

func TestGitLogTransferOvershoot(t *testing.T) {
	author, date := gitLogColumnSpec(gitLogColAuthor), gitLogColumnSpec(gitLogColDate)
	const limit = theme.GitLogColumnMaxWidth
	for _, tc := range []struct {
		start, dx, bound, over float32
	}{
		{limit - 10, 20, limit, 10},
		{author.min + 10, -20, author.min, -10},
	} {
		left, right, over, setLeft, setRight := gitLogTransfer(tc.start, 104, tc.dx, 0, author, date)
		if !setLeft || !setRight || left != tc.bound || right != 104-tc.over || over != tc.over {
			t.Fatalf("drag %v past limit: left %v right %v over %v", tc.dx, left, right, over)
		}
		// Moving back only partway through the overshoot must leave both columns still.
		left, right, over, _, _ = gitLogTransfer(left, right, -tc.over/2, over, author, date)
		if left != tc.bound || right != 104-tc.over || over != tc.over/2 {
			t.Fatalf("premature movement: left %v right %v over %v", left, right, over)
		}
		left, right, over, _, _ = gitLogTransfer(left, right, -tc.over*1.5, over, author, date)
		if left != tc.start || right != 104 || over != 0 {
			t.Fatalf("return from limit: left %v right %v over %v", left, right, over)
		}
	}
}

func TestGitLogPaginationAndSelection(t *testing.T) {
	s := gitLogState{generation: 4}
	a, b, c := gitx.LogCommit{Hash: "a"}, gitx.LogCommit{Hash: "b"}, gitx.LogCommit{Hash: "c"}
	s.applyPage(gitx.LogResult{Commits: []gitx.LogCommit{a, b}, Exact: &c, HasMore: true}, true, true)
	if s.offset != 2 || !s.more || s.exact != &c {
		t.Fatalf("page flags = offset %d more %v exact %v", s.offset, s.more, s.exact)
	}
	s.selected.Add(b.Hash)
	s.applyPage(gitx.LogResult{Commits: []gitx.LogCommit{b, c}, Exact: &c}, false, false)
	if got := gitCommitHashes(s.commits, false); !slices.Equal(got, []string{"a", "b", "c"}) || s.offset != 4 || s.more {
		t.Fatalf("appended page = %v at %d", got, s.offset)
	}
	s.applyPage(gitx.LogResult{Commits: []gitx.LogCommit{c, b}}, true, false)
	if !s.selected.Has(b.Hash) {
		t.Fatal("refresh lost the selected commit")
	}
	s.applyPage(gitx.LogResult{Commits: []gitx.LogCommit{c}}, true, true)
	if s.selected.Len() != 0 || s.exact != nil {
		t.Fatal("a filter refresh retained obsolete selection or exact hit")
	}
	if !s.accepts(7, 7, 4) || s.accepts(6, 7, 4) || s.accepts(7, 7, 3) {
		t.Fatal("incorrect query generation acceptance")
	}
}

func TestGitLogRefreshScrollAnchor(t *testing.T) {
	a, b, c := gitx.LogCommit{Hash: "a"}, gitx.LogCommit{Hash: "b"}, gitx.LogCommit{Hash: "c"}
	newer, newest := gitx.LogCommit{Hash: "newer"}, gitx.LogCommit{Hash: "newest"}
	s := gitLogState{commits: []gitx.LogCommit{a, b, c}}
	oldRows := s.tableCommits()
	s.list.Key = func(i int) any { return oldRows[i].Hash }
	s.applyPage(gitx.LogResult{Commits: []gitx.LogCommit{newer, a, b, c}}, true, false)
	s.applyPage(gitx.LogResult{Commits: []gitx.LogCommit{newest, newer, a, b, c}}, true, false)
	if got := s.scrollTarget(s.tableCommits(), 0, 2); got != 0 {
		t.Fatalf("refresh at the top targets row %d, want 0", got)
	}
	s.scroll.Y = 12
	if got := s.scrollTarget(s.tableCommits(), 0, 2); got != 2 {
		t.Fatalf("refresh with a partly visible first row targets row %d, want 2", got)
	}
	if got := s.scrollTarget(s.tableCommits(), 1, 2); got != 3 {
		t.Fatalf("consecutive refreshes target row %d, want the last visible key at 3", got)
	}
	s.applyPage(gitx.LogResult{Commits: []gitx.LogCommit{newest, newer}}, true, false)
	if got := s.scrollTarget(s.tableCommits(), 2, 2); got != 1 {
		t.Fatalf("refresh with a missing anchor targets row %d, want the closest row at 1", got)
	}
}

func TestGitLogScrollRequests(t *testing.T) {
	a, b, c := gitx.LogCommit{Hash: "a"}, gitx.LogCommit{Hash: "b"}, gitx.LogCommit{Hash: "c"}
	w := &Workbench{git: newTestGitState()}
	s := &w.git.log
	s.applyPage(gitx.LogResult{Commits: []gitx.LogCommit{a, b}}, false, false)
	if s.scrollMode != gitLogScrollNone {
		t.Fatal("pagination moved the scroll position")
	}
	oldRows := s.tableCommits()
	s.list.Key = func(i int) any { return oldRows[i].Hash }
	s.scroll.Y = 26
	s.applyPage(gitx.LogResult{Commits: []gitx.LogCommit{c, a, b}}, true, true)
	s.applyPage(gitx.LogResult{Commits: []gitx.LogCommit{a, c, b}}, true, false)
	if s.scrollMode != gitLogScrollTop || s.scrollTarget(s.tableCommits(), 1, 1) != 0 {
		t.Fatal("a refresh overrode the new filter's scroll to top")
	}
	jump := gitx.LogCommit{Hash: "exact"}
	w.selectGitLogCommit(jump)
	if got := s.scrollTarget(s.tableCommits(), 1, 1); got != 0 || s.tableCommits()[got].Hash != jump.Hash {
		t.Fatalf("exact result pinned outside the page targets row %d", got)
	}
	s.applyPage(gitx.LogResult{Commits: []gitx.LogCommit{a, b, jump}}, true, false)
	if s.scrollMode != gitLogScrollCommit || s.scrollTarget(s.tableCommits(), 1, 1) != 2 {
		t.Fatal("a refresh overrode the exact jump when its commit entered the page")
	}
}

func TestGitLogCommitActionAvailabilityAndOrder(t *testing.T) {
	head, older, other := gitx.LogCommit{Hash: "head", IsHead: true}, gitx.LogCommit{Hash: "older"}, gitx.LogCommit{Hash: "other"}
	check := gitCommitCheck{details: map[string]gitx.CommitDetail{
		head.Hash:  {Parents: []string{older.Hash}},
		older.Hash: {Parents: []string{"root"}},
		other.Hash: {Parents: []string{"root"}},
	}, onHead: map[string]int{head.Hash: 0, older.Hash: 1}, head: []gitx.LogCommit{head, older}}
	w := Workbench{keys: keymap.New("darwin", keymap.Defaults("darwin"), nil), git: newTestGitState()}
	w.git.status.Head = head.Hash
	w.git.hasLast = true
	for _, tc := range []struct {
		name, action                  string
		selected                      []gitx.LogCommit
		operation                     gitx.OperationKind
		conflicts                     int
		merges, resetMerges, disabled bool
	}{
		{"head reword", "git.rewordCommit", []gitx.LogCommit{head}, 0, 0, false, false, false},
		{"other branch", "git.rewordCommit", []gitx.LogCommit{other}, 0, 0, false, false, true},
		{"multiple reword", "git.rewordCommit", []gitx.LogCommit{head, older}, 0, 0, false, false, true},
		{"multiple cherry-pick", "git.cherryPick", []gitx.LogCommit{head, other}, 0, 0, false, false, false},
		{"revert during rebase", "git.revertCommit", []gitx.LogCommit{head}, gitx.OpRebase, 0, false, false, true},
		{"reset with conflicts", "git.resetToCommit", []gitx.LogCommit{head}, 0, 1, false, false, true},
		{"range with merge", "git.interactiveRebase", []gitx.LogCommit{older}, 0, 0, true, false, true},
		{"reset removes merge", "git.resetToCommit", []gitx.LogCommit{older}, 0, 0, true, true, true},
		{"reset retains merge target", "git.resetToCommit", []gitx.LogCommit{older}, 0, 0, true, false, false},
		{"rebase has separate range", "git.interactiveRebase", []gitx.LogCommit{older}, 0, 0, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w.git.status.Operation.Kind, w.git.conflicts, check.mergeRange = tc.operation, tc.conflicts, tc.merges
			check.resetErr = nil
			if tc.resetMerges {
				check.resetErr = gitx.ErrMergesInRange
			}
			items := w.gitCommitEntries(tc.selected, &check)
			at := slices.IndexFunc(items, func(item menuEntry) bool { return item.Action == tc.action })
			if at < 0 || items[at].Disabled != tc.disabled {
				t.Fatalf("%s unavailable=%v, want %v", tc.action, at < 0 || items[at].Disabled, tc.disabled)
			}
			if tc.action == "git.resetToCommit" && tc.resetMerges && items[at].Note != locales.GitLogMergeRange() {
				t.Fatalf("merge in reset range should explain disabled action, got %q", items[at].Note)
			}
		})
	}
	order := []gitx.LogCommit{head, other, older}
	if got := gitCommitHashes(order, true); !slices.Equal(got, []string{"older", "other", "head"}) {
		t.Errorf("cherry-pick order = %v", got)
	}
	if got := gitCommitHashes(order, false); !slices.Equal(got, []string{"head", "other", "older"}) {
		t.Errorf("revert order = %v", got)
	}
}

func TestGitLogResetModesKeepPathsAndUndo(t *testing.T) {
	if len(gitLogResetModes) != 4 || gitLogResetModes[0].mode != gitx.ResetSoft || gitLogResetModes[1].mode != gitx.ResetMixed ||
		gitLogResetModes[2].mode != gitx.ResetHard || gitLogResetModes[3].mode != gitx.ResetKeep {
		t.Fatal("reset dialog modes do not match the Reset contract")
	}
	w := Workbench{git: newTestGitState()}
	w.gitLogResetDone(gitx.ResetKeep, gitx.Undo{}, &gitx.LocalChangesError{Files: []string{"one.txt", "two.txt"}})
	if w.ask == nil || !strings.Contains(w.ask.body, "one.txt\ntwo.txt") {
		t.Fatalf("Keep did not display every path: %+v", w.ask)
	}
	bin, err := gitx.Detect(os.Environ(), "")
	if err != nil {
		t.Skip(err)
	}
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(bin.Path, append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.name", "Fixture")
	run("config", "user.email", "fixture@example.invalid")
	run("config", "commit.gpgsign", "false")
	file := filepath.Join(root, "file.txt")
	if err := os.WriteFile(file, []byte("base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", "--", "file.txt")
	run("commit", "-qm", "base")
	repo, err := bin.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	repo.SetBackupDir(t.TempDir())
	if err := os.WriteFile(file, []byte("work\n"), 0600); err != nil {
		t.Fatal(err)
	}
	undo, err := repo.Reset(t.Context(), "HEAD", gitx.ResetHard)
	if err != nil || undo.Empty() {
		t.Fatalf("hard reset = %v, empty Undo %v", err, undo.Empty())
	}
	w.gitLogResetDone(gitx.ResetHard, undo, nil)
	if len(w.toasts) != 1 || w.toasts[0].Action != locales.ActionUndo() || w.toasts[0].OnAction == nil {
		t.Fatalf("undo toast = %+v", w.toasts)
	}
	if err := undo.RestoreContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if restored, err := os.ReadFile(file); err != nil || string(restored) != "work\n" {
		t.Fatalf("restored = %q, %v", restored, err)
	}
}

func TestGitLogResetRangeUsesRemovedCommits(t *testing.T) {
	bin, err := gitx.Detect(os.Environ(), "")
	if err != nil {
		t.Skip(err)
	}
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(bin.Path, append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-qb", "main")
	run("config", "user.name", "Fixture")
	run("config", "user.email", "fixture@example.invalid")
	run("config", "commit.gpgsign", "false")
	run("commit", "--allow-empty", "-qm", "base")
	run("tag", "base")
	run("switch", "-qc", "side")
	run("commit", "--allow-empty", "-qm", "side")
	run("switch", "-q", "main")
	run("merge", "--no-ff", "-qm", "merge", "side")
	run("tag", "preserved")
	run("commit", "--allow-empty", "-qm", "after merge")

	repo, err := bin.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	readCheck := func(rev string) gitCommitCheck {
		t.Helper()
		hash, err := repo.ResolveRev(ctx, rev)
		if err != nil {
			t.Fatal(err)
		}
		check := readGitCommitCheck(ctx, repo, []string{hash})
		if check.err != nil {
			t.Fatal(check.err)
		}
		return check
	}
	if check := readCheck("base"); !errors.Is(check.resetErr, gitx.ErrMergesInRange) {
		t.Fatalf("reset removes merge, got %v", check.resetErr)
	}
	for _, rev := range []string{"preserved", "HEAD"} {
		check := readCheck(rev)
		if !check.mergeRange && rev == "preserved" {
			t.Fatal("rebase range did not include its merge target")
		}
		if check.resetErr != nil {
			t.Fatalf("reset to %s preserves the merge: %v", rev, check.resetErr)
		}
	}
	head, err := repo.ResolveRev(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if hashes, err := gitLogResetAffected(ctx, repo, "preserved"); err != nil || !slices.Equal(hashes, []string{head}) {
		t.Fatalf("reset would remove %v, %v; want %s", hashes, err, head)
	}
	if hashes, err := gitLogResetAffected(ctx, repo, "base"); err == nil || len(hashes) != 0 {
		t.Fatalf("reset across a merge passed confirmation preflight: %v, %v", hashes, err)
	}
}

func TestGitLogRebaseEditorPlanAndMessages(t *testing.T) {
	plan := []gitx.RebaseStep{{Hash: "first"}, {Hash: "second"}, {Hash: "third"}, {Hash: "fourth"}}
	e := gitRebaseEditor{steps: slices.Clone(plan), original: plan}
	if !e.unchanged() {
		t.Fatal("a new editor has changes")
	}
	e.set(0, gitx.RebaseSquash)
	if e.validation() != locales.GitLogRebaseFirst() {
		t.Fatalf("first-row validation = %q", e.validation())
	}
	e.set(0, gitx.RebasePick)
	e.set(1, gitx.RebaseReword)
	if e.validation() == "" {
		t.Fatal("reword allows a missing message")
	}
	e.saveMessage("second", "new title\n\nnew body")
	e.move(1, 0)
	e.set(2, gitx.RebaseSquash)
	e.set(3, gitx.RebaseSquash)
	if e.canEdit(2) || !e.canEdit(3) {
		t.Fatal("only the final squash should take a message")
	}
	e.saveMessage("fourth", "combined")
	want := []gitx.RebaseStep{{Action: gitx.RebaseReword, Hash: "second", Message: "new title\n\nnew body"}, {Hash: "first"},
		{Action: gitx.RebaseSquash, Hash: "third"}, {Action: gitx.RebaseSquash, Hash: "fourth", Message: "combined"}}
	if e.validation() != "" || e.unchanged() || !slices.Equal(e.steps, want) {
		t.Fatalf("execution plan = %+v, error %q", e.steps, e.validation())
	}
	for i := range e.steps {
		e.set(i, gitx.RebaseDrop)
	}
	if !e.allDropped() {
		t.Fatal("missing warning for all dropped")
	}
	combined, err := gitLogSquashSteps(plan, "first", []string{"second", "fourth"}, "combined")
	want = []gitx.RebaseStep{{Hash: "first"}, {Action: gitx.RebaseSquash, Hash: "second"},
		{Action: gitx.RebaseSquash, Hash: "fourth", Message: "combined"}, {Hash: "third"}}
	if err != nil || !slices.Equal(combined, want) {
		t.Fatalf("squash order = %+v, %v", combined, err)
	}
}

func TestGitLogPushedRewriteConfirmation(t *testing.T) {
	var w Workbench
	ran := false
	apply := func() { ran = true }
	w.confirmPushedGitLogRewrite([]string{"local", "remote"}, map[string]bool{"local": false, "remote": true}, apply)
	req := w.ask
	if ran || req == nil || !req.open || !req.danger || req.body != locales.GitLogRewritePushed() || req.confirm != locales.GitLogContinue() {
		t.Fatalf("published history must be confirmed with the cancel-first alert: ran %v, dialog %+v", ran, req)
	}
	req.do()
	if !ran {
		t.Fatal("confirming did not run the rewrite")
	}
	w.ask, ran = nil, false
	w.confirmPushedGitLogRewrite([]string{"local"}, map[string]bool{"local": false, "unrelated": true}, apply)
	if !ran || w.ask != nil {
		t.Fatalf("unpublished range was interrupted: ran %v, dialog %+v", ran, w.ask)
	}
}

func TestGitLogRefreshKeepsShiftedSelection(t *testing.T) {
	var skips []int
	log := func(_ context.Context, opts gitx.LogOptions) (gitx.LogResult, error) {
		skips = append(skips, opts.Skip)
		hash := map[int]string{0: "new", 1: "newer", 2: "selected"}[opts.Skip]
		return gitx.LogResult{Commits: []gitx.LogCommit{{Hash: hash}}, HasMore: opts.Skip < 4}, nil
	}
	page, err := readGitLogPage(t.Context(), log, gitx.LogOptions{Limit: 1}, []string{"selected"})
	if err != nil || !page.HasMore || !slices.Equal(skips, []int{0, 1, 2}) ||
		!slices.Equal(gitCommitHashes(page.Commits, false), []string{"new", "newer", "selected"}) {
		t.Fatalf("refresh read %v, page %+v, error %v", skips, page, err)
	}
}

func TestGitLogRefNames(t *testing.T) {
	refs := []gitx.CommitRef{
		{Kind: gitx.RefHead, Name: "HEAD"},
		{Kind: gitx.RefLocal, Name: "lin2"},
		{Kind: gitx.RefLocal, Name: "extra"},
		{Kind: gitx.RefTag, Name: "t1"},
		{Kind: gitx.RefTag, Name: "t2"},
	}
	shown, hidden, all := gitLogRefNames(refs)
	if strings.Join(shown, ",") != "lin2,extra" || hidden != 2 || len(all) != 4 {
		t.Fatalf("gitLogRefNames = %v, %d, %v", shown, hidden, all)
	}
	if shown, hidden, _ := gitLogRefNames(refs[:2]); len(shown) != 1 || hidden != 0 {
		t.Fatalf("single ref = %v, %d", shown, hidden)
	}
	if shown, hidden, _ := gitLogRefNames(nil); len(shown) != 0 || hidden != 0 {
		t.Fatalf("no refs = %v, %d", shown, hidden)
	}
}
