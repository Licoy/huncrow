package app

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/locales"
)

func TestMarkOf(t *testing.T) {
	for _, tc := range []struct {
		f      gitx.FileStatus
		kind   markKind
		letter string
	}{
		{gitx.FileStatus{Index: '.', Worktree: 'M'}, markModified, "M"},
		{gitx.FileStatus{Index: 'M', Worktree: '.'}, markModified, "M"},
		{gitx.FileStatus{Index: 'A', Worktree: 'M'}, markAdded, "A"},
		{gitx.FileStatus{Index: '.', Worktree: 'D'}, markDeleted, "D"},
		{gitx.FileStatus{Index: 'D', Worktree: '.'}, markDeleted, "D"},
		{gitx.FileStatus{Index: 'R', Worktree: 'M', OrigPath: "old"}, markModified, "R"},
		{gitx.FileStatus{Index: '?', Worktree: '?'}, markAdded, "U"},
		{gitx.FileStatus{Index: 'U', Worktree: 'U', Conflict: true}, markConflict, "!"},
	} {
		if got := markOf(tc.f); got.kind != tc.kind || got.letter != tc.letter {
			t.Errorf("markOf(%+v) = %+v; want %v %q", tc.f, got, tc.kind, tc.letter)
		}
	}
}

func TestCheckOf(t *testing.T) {
	for _, tc := range []struct {
		f    gitx.FileStatus
		want ui.CheckState
	}{
		{gitx.FileStatus{Index: '.', Worktree: 'M'}, ui.CheckOff},
		{gitx.FileStatus{Index: 'M', Worktree: '.'}, ui.CheckOn},
		{gitx.FileStatus{Index: 'M', Worktree: 'M'}, ui.CheckMixed},
		{gitx.FileStatus{Index: '?', Worktree: '?'}, ui.CheckOff},
		{gitx.FileStatus{Index: 'U', Worktree: 'U', Conflict: true}, ui.CheckOff},
	} {
		if got := checkOf(tc.f); got != tc.want {
			t.Errorf("checkOf(%+v) = %v; want %v", tc.f, got, tc.want)
		}
	}
}

func TestIndexStatusGroupsAndMarks(t *testing.T) {
	root := filepath.FromSlash("/w/repo")
	w := &Workbench{git: newTestGitState()}
	g := &w.git
	g.wsRoot, g.real, g.sub = root, root, "."
	g.status.Files = []gitx.FileStatus{
		{Path: "z.txt", Index: '?', Worktree: '?'},
		{Path: "src/a.go", Index: 'M', Worktree: '.'},
		{Path: "src/b.go", Index: '.', Worktree: 'M'},
		{Path: "src/new.go", Index: 'A', Worktree: '.'},
		{Path: "c.go", Index: 'U', Worktree: 'U', Conflict: true},
	}
	w.indexStatus()
	var order []string
	for _, r := range g.rows {
		if r.group != "" {
			order = append(order, "#"+r.group)
		} else {
			order = append(order, r.file.Path)
		}
	}
	// The groups' titles are localized: compare where they are only.
	want := []string{"#", "c.go", "#", "src/a.go", "src/b.go", "src/new.go", "#", "z.txt"}
	for i := range order {
		if order[i][0] == '#' {
			order[i] = "#"
		}
	}
	if fmt.Sprint(order) != fmt.Sprint(want) {
		t.Fatalf("rows = %v; want %v", order, want)
	}
	if g.staged != 2 || g.tracked != 3 || g.conflicts != 1 {
		t.Errorf("staged, tracked, conflicts = %d, %d, %d; want 2, 3, 1", g.staged, g.tracked, g.conflicts)
	}
	if m := g.marks[filepath.Join(root, "src", "b.go")]; m.letter != "M" {
		t.Errorf("mark of src/b.go = %+v", m)
	}
	if k := g.dirs[filepath.Join(root, "src")]; k != markModified {
		t.Errorf("mark of src = %v; want modified (mixed changes)", k)
	}
	if _, ok := g.dirs[root]; ok {
		t.Error("the root folder has a mark")
	}
	if g.allStaged() {
		t.Error("allStaged with unstaged changes")
	}
}

func TestRepoPaths(t *testing.T) {
	bin, err := gitx.Detect(os.Environ(), "")
	if err != nil {
		t.Skip(err)
	}
	real := t.TempDir()
	if out, err := exec.Command(bin.Path, "init", "-q", real).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	ws := filepath.Join(real, "sub")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	repo, err := bin.Open(ws)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := repo.Rel(ws)
	if err != nil || sub != "sub" {
		t.Fatalf("Rel of the folder = %q, %v; want sub", sub, err)
	}
	g := newTestGitState(&repoState{wsRoot: ws, real: repo.Root(), sub: sub, repo: repo})
	if got, want := g.absPath("sub/a/b.go"), filepath.Join(ws, "a", "b.go"); got != want {
		t.Errorf("absPath in the folder = %q; want %q", got, want)
	}
	if got, want := g.absPath("top.go"), filepath.Join(repo.Root(), "top.go"); got != want {
		t.Errorf("absPath outside the folder = %q; want %q", got, want)
	}
	if rel, ok := g.relPath(filepath.Join(ws, "a", "b.go")); !ok || rel != "sub/a/b.go" {
		t.Errorf("relPath = %q, %v; want sub/a/b.go", rel, ok)
	}
	if rel, ok := g.relPath(filepath.Join(real, "top.go")); !ok || rel != "top.go" {
		t.Errorf("relPath of the repository's root = %q, %v; want top.go", rel, ok)
	}
	if _, ok := g.relPath(filepath.Join(t.TempDir(), "x.go")); ok {
		t.Error("relPath outside the repository")
	}
}

func TestGitMessage(t *testing.T) {
	err := fmt.Errorf("gitx: %s: %w", "fatal: not possible to fast-forward\nhint: try merging", errors.New("exit status 128"))
	if got := gitMessage(err); got != "fatal: not possible to fast-forward\nhint: try merging" {
		t.Errorf("gitMessage = %q", got)
	}
	if got := shortMessage(err); got != "fatal: not possible to fast-forward" {
		t.Errorf("shortMessage = %q", got)
	}
}

func TestGitMessageProxyError(t *testing.T) {
	for _, tc := range []struct{ kind, want string }{
		{netproxy.KindConfig, locales.ProxyErrConfig()},
		{netproxy.KindCredentialMissing, locales.ProxyErrCredentialMissing()},
		{netproxy.KindCredentialUnavailable, locales.ProxyErrCredentialUnavailable()},
		{"unrecognized", locales.ProxyErrPrepare()},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			err := fmt.Errorf("gitx: prepare child environment: %w", &netproxy.Error{Kind: tc.kind})
			if got := gitMessage(err); got != tc.want {
				t.Errorf("gitMessage = %q, want %q", got, tc.want)
			}
			if got := shortMessage(err); got != tc.want {
				t.Errorf("shortMessage = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestShellLine(t *testing.T) {
	argv := []string{"/usr/bin/git", "-C", "/my repo", "push", "--set-upstream", "origin", "it's"}
	if got, want := shellLine(argv, "darwin"), `/usr/bin/git -C '/my repo' push --set-upstream origin 'it'\''s'`; got != want {
		t.Errorf("shellLine = %s; want %s", got, want)
	}
	if got, want := shellLine([]string{"git", "C:\\a b"}, "windows"), `git "C:\a b"`; got != want {
		t.Errorf("shellLine on Windows = %s; want %s", got, want)
	}
}

func TestBadgeCount(t *testing.T) {
	for n, want := range map[int]string{1: "1", 99: "99", 100: "99+", 2500: "99+"} {
		if got := badgeCount(n); got != want {
			t.Errorf("badgeCount(%d) = %q; want %q", n, got, want)
		}
	}
}

func TestBlobText(t *testing.T) {
	if s, ok := blobText("a.txt", []byte("\xef\xbb\xbfa\r\nb\n"), ""); !ok || s != "a\nb\n" {
		t.Errorf("blobText = %q, %v", s, ok)
	}
	if _, ok := blobText("a.bin", []byte("a\x00b\x00\x00\x00"), ""); ok {
		t.Error("blobText of binary bytes")
	}
	if s, ok := blobText("a.txt", []byte{0xff, 0xfe, 'a', 0, '\n', 0}, ""); !ok || s != "a\n" {
		t.Errorf("blobText of UTF-16 = %q, %v; want a and a line feed", s, ok)
	}
}

func TestLineChanged(t *testing.T) {
	hunks := []gitx.Hunk{
		{Kind: gitx.Modified, Start: 2, Count: 2},
		{Kind: gitx.Deleted, Start: 10, Count: 0},
	}
	for line, want := range map[int]bool{1: false, 2: true, 3: true, 4: false, 9: true, 10: true, 11: false} {
		if got := lineChanged(hunks, line); got != want {
			t.Errorf("lineChanged(%d) = %v; want %v", line, got, want)
		}
	}
}

func TestHunkAt(t *testing.T) {
	hunks := []editor.DiffHunk{{NewStart: 2, NewEnd: 4}, {NewStart: 8, NewEnd: 8}, {NewStart: 12, NewEnd: 13}}
	for line, want := range map[int]int{0: 0, 3: 0, 4: 1, 8: 1, 9: 2, 20: 2} {
		if got := hunkAt(hunks, line); got != want {
			t.Errorf("hunkAt(%d) = %d; want %d", line, got, want)
		}
	}
	if got := hunkAt(nil, 3); got != -1 {
		t.Errorf("hunkAt of no hunks = %d; want -1", got)
	}
}

func TestGitCleanTreeHint(t *testing.T) {
	g := newTestGitState()
	if g.showCleanTreeHint() {
		t.Fatal("expanded history should have the whole changes area")
	}
	g.graphCollapsed = true
	if !g.showCleanTreeHint() {
		t.Fatal("collapsed history hid the clean tree hint")
	}

	// A conflict in another open repository has no tracked or untracked group.
	other := &repoState{real: "/other"}
	g.repos["/current"], g.repos["/other"] = g.repoState, other
	other.status.Files = []gitx.FileStatus{{Path: "merge.go", Index: 'U', Worktree: 'U', Conflict: true}}
	other.indexStatusData()
	if len(g.changeSections()) != 0 || g.sectionFileCount(0) != 1 {
		t.Fatal("expected a conflict as the only change")
	}
	for _, collapsed := range []bool{false, true} {
		g.conflictCollapsed = collapsed
		if g.showCleanTreeHint() {
			t.Fatalf("conflict reported as a clean tree with conflictCollapsed=%t", collapsed)
		}
	}
}

func TestComputeGitGraphSplitLayout(t *testing.T) {
	spec := computeGitGraphSplitLayout(500, 0.45, true, true, 152, 96)
	if !spec.showSplitter || spec.graphH != 225 || spec.minGraph != 96 || spec.maxGraph != 348 {
		t.Fatalf("normal spec = %+v", spec)
	}

	low := computeGitGraphSplitLayout(500, 0.05, true, true, 152, 96)
	if low.graphH != 96 {
		t.Errorf("low clamped graphH = %v; want 96", low.graphH)
	}

	high := computeGitGraphSplitLayout(500, 0.95, true, true, 152, 96)
	if high.graphH != 348 {
		t.Errorf("high clamped graphH = %v; want 348", high.graphH)
	}

	tiny := computeGitGraphSplitLayout(100, 0.5, true, true, 150, 100)
	if tiny.minGraph <= 0 || tiny.graphH > 100 {
		t.Errorf("tiny viewport spec = %+v", tiny)
	}

	collapsed := computeGitGraphSplitLayout(500, 0.45, true, false, 152, 96)
	if collapsed.showSplitter {
		t.Errorf("collapsed graph should not show splitter: %+v", collapsed)
	}

	covered := computeGitGraphSplitLayout(500, 1, true, true, 0, 96)
	if !covered.showSplitter || covered.maxGraph != 500 || covered.graphH != 500 {
		t.Fatalf("graph covering an empty changes pane = %+v", covered)
	}
	kept := computeGitGraphSplitLayout(500, 1, true, true, 152, 96)
	if kept.graphH != 348 {
		t.Errorf("full ratio still leaves the file list = %v; want 348", kept.graphH)
	}
}

func TestRebuildGraphRowsAndHelpers(t *testing.T) {
	w := &Workbench{}
	g := &w.git
	g.history = []gitx.LogCommit{
		{Hash: "aaa111", Short: "aaa111", Subject: "second", IsHead: true},
		{Hash: "bbb222", Short: "bbb222", Subject: "first"},
	}
	g.historyMore = true
	w.rebuildGraphRows()
	if len(g.graphRows) != 3 || g.graphRows[2].kind != graphRowLoadMore {
		t.Fatalf("collapsed graphRows = %+v; want 2 commits + loadMore", g.graphRows)
	}

	// Expanding a commit with cached detail inserts only its files beneath it.
	g.expandedHash = "aaa111"
	g.details = map[string]gitx.CommitDetail{
		"aaa111": {
			Hash:  "aaa111",
			Short: "aaa111",
			Files: []gitx.CommitFile{
				{Path: "a.go", Status: 'A'},
				{Path: "b.go", Status: 'M'},
			},
		},
	}
	w.rebuildGraphRows()
	if len(g.graphRows) != 5 ||
		g.graphRows[0].kind != graphRowCommit ||
		g.graphRows[1].kind != graphRowDetailFile ||
		g.graphRows[2].kind != graphRowDetailFile ||
		g.graphRows[3].kind != graphRowCommit ||
		g.graphRows[4].kind != graphRowLoadMore {
		t.Fatalf("expanded graphRows = %+v", g.graphRows)
	}
	g.details["aaa111"] = gitx.CommitDetail{Hash: "aaa111"}
	w.rebuildGraphRows()
	if len(g.graphRows) != 4 || g.graphRows[1].kind != graphRowDetailEmpty {
		t.Fatalf("expanded commit without files = %+v", g.graphRows)
	}

	// primaryCommitRef prioritizes HEAD > local > tag > remote.
	ref, ok := primaryCommitRef([]gitx.CommitRef{
		{Name: "origin/main", Kind: gitx.RefRemote},
		{Name: "v1.0", Kind: gitx.RefTag},
		{Name: "feat", Kind: gitx.RefLocal},
		{Name: "main", Kind: gitx.RefHead},
	})
	if !ok || ref.Kind != gitx.RefHead || ref.Name != "main" {
		t.Errorf("primaryCommitRef = %+v, %v; want HEAD main", ref, ok)
	}

	// commitFileMark maps git diff-tree status codes.
	if m := commitFileMark('A'); m.kind != markAdded || m.letter != "A" {
		t.Errorf("commitFileMark('A') = %+v", m)
	}
	if m := commitFileMark('D'); m.kind != markDeleted || m.letter != "D" {
		t.Errorf("commitFileMark('D') = %+v", m)
	}
	if m := commitFileMark('R'); m.kind != markModified || m.letter != "R" {
		t.Errorf("commitFileMark('R') = %+v", m)
	}

	// diffCommit path and tab title formatting.
	doc := &diffDoc{mode: diffCommit, file: filepath.FromSlash("/repo/main.go"), commitHash: "1234567890", commitShort: "1234567"}
	if got := commitDiffPath("1234567890", "main.go"); got == diffPath(diffWorking, "main.go") {
		t.Errorf("commitDiffPath collided with working diff path: %q", got)
	}
	if got := diffTabName(doc); got == "" || got == "main.go" {
		t.Errorf("diffTabName(diffCommit) = %q; want title containing short hash", got)
	}
}

func TestGraphRefreshAnchor(t *testing.T) {
	w := &Workbench{}
	w.git.history = []gitx.LogCommit{{Hash: "a"}, {Hash: "b"}}
	w.rebuildGraphRows()
	previous := w.git.graphRows

	w.git.history = []gitx.LogCommit{{Hash: "new"}, {Hash: "a"}, {Hash: "b"}}
	w.rebuildGraphRows()
	rows := w.git.graphRows
	if previous[0].key() != "c:a" || previous[1].key() != "c:b" {
		t.Fatalf("refresh modified the last rendered row keys: %v", previous)
	}
	if got := graphAnchorRow(rows, previous[1].key(), 1); got != 2 {
		t.Fatalf("old commit anchor moved to %d, want 2", got)
	}
	if got := graphAnchorRow(rows, "f:a:src/main.go", 0); got != 1 {
		t.Fatalf("removed detail anchor moved to %d, want the commit at 1", got)
	}
	if got := graphAnchorRow(rows, "c:gone", 10); got != 2 {
		t.Fatalf("missing anchor moved to %d, want the closest valid index", got)
	}
}
