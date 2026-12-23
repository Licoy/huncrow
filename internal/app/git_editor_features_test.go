package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/locales"
)

func TestGitBlameCellsAndOptions(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	recent := gitx.BlameCommit{Hash: "a", Short: "aaaaaaa", Author: "Terry Li", When: now.Add(-24 * time.Hour)}
	year := gitx.BlameCommit{Hash: "b", Short: "bbbbbbb", Author: "Sample", When: now.Add(-90 * 24 * time.Hour)}
	old := gitx.BlameCommit{Hash: "c", Short: "ccccccc", Author: "旧 作者", When: now.Add(-400 * 24 * time.Hour)}
	data := gitx.Blame{
		Lines: []gitx.BlameLine{
			{Line: 0, Commit: "a"}, {Line: 1, Commit: "a"}, {Line: 2, Commit: "b"}, {Line: 3, Commit: "c"},
			{Line: 4, Commit: "0", Uncommitted: true}, {Line: 5, Commit: "0", Uncommitted: true}, {Line: 7, Commit: "a"},
		},
		Commits: map[string]gitx.BlameCommit{"a": recent, "b": year, "c": old},
	}
	cells := buildBlameCells(data, session.GitBlame{}, now)
	if !strings.Contains(cells[0].text, "Terry L.") || cells[0].age != blameRecent || cells[1].text != "" ||
		cells[1].age != cells[0].age || cells[2].age != blameThisYear || cells[3].age != blameOld ||
		cells[4] != (blameCell{text: locales.GitBlameUncommitted(), age: blameWorking}) ||
		cells[5] != (blameCell{age: blameWorking}) || cells[7] != cells[0] {
		t.Fatalf("unexpected cells: %+v", cells)
	}
	prefs := session.GitBlame{HideDate: true, HideAuthor: true, ShowHash: true, IgnoreWhitespace: true, DetectMoves: true}
	if cells := buildBlameCells(data, prefs, now); cells[0].text != recent.Short || cells[1].text != "" {
		t.Fatalf("hash-only cells = %+v", cells)
	}
	every := buildBlameCells(data, session.GitBlame{EveryLine: true}, now)
	if every[1] != every[0] || every[5] != every[4] || every[0] != cells[0] || every[4] != cells[4] {
		t.Fatalf("every-line cells = %+v", every)
	}
	tab := &docTab{st: &editor.State{Buffer: editor.NewBuffer("a")}}
	id := blameIdentity{rev: "HEAD"}
	k := newEditorBlameKey(tab, id, prefs)
	if got := editorBlameOptions(k); got.Rev != "HEAD" || !got.IgnoreWhitespace || !got.DetectMoves || got.Contents != nil {
		t.Fatalf("blame options = %+v", got)
	}
	tab.st.Buffer.Edit(editor.Edit{Start: 0, End: 1, Text: "b"})
	next := newEditorBlameKey(tab, id, prefs)
	if next == k || next.buffer != k.buffer || next.version == k.version {
		t.Fatal("edit did not invalidate the blame cache key")
	}
}

func TestGitBlameInlineText(t *testing.T) {
	now := time.Now()
	line := gitx.BlameLine{Commit: "sha"}
	cm := gitx.BlameCommit{Author: "Author", When: now.Add(-400 * 24 * time.Hour)}
	want := locales.GitBlameInlineIdentity(cm.Author, locales.TimeYearsAgo(1))
	if got := blameInlineText(line, cm, now); got != want {
		t.Fatalf("empty title got %q, want %q", got, want)
	}
	cm.Subject = strings.Repeat("Full commit title ", 25)
	want = locales.GitBlameInlineLine(cm.Author, locales.TimeYearsAgo(1), cm.Subject)
	if got := blameInlineText(line, cm, now); got != want {
		t.Fatalf("text was truncated before the editor could elide it: %q", got)
	}
	line.Uncommitted = true
	if got := blameInlineText(line, cm, now); got != locales.GitBlameUncommittedChanges() {
		t.Fatalf("uncommitted: %q", got)
	}
}

func TestGitSelectionHistoryLineMapping(t *testing.T) {
	base := "alpha\nbeta\ngamma\ndelta\nepsilon\n"
	current := "alpha\nnew\nbeta\ngamma revised\ndelta\nfinally\nepsilon\n"
	for _, tc := range []struct {
		name                    string
		start, end, first, last int
		found                   bool
	}{
		{"inserted", 1, 2, 0, 0, false},
		{"modified", 3, 4, 2, 3, true},
		{"across blocks", 1, 7, 1, 5, true},
		{"unchanged after insertion", 6, 7, 4, 5, true},
		{"editor's virtual last line", 7, 8, 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, last, found := mapSelectionToBase(base, current, tc.start, tc.end)
			if found != tc.found || found && (first != tc.first || last != tc.last) {
				t.Fatalf("selection -> [%d,%d) %t, want [%d,%d) %t", first, last, found, tc.first, tc.last, tc.found)
			}
		})
	}
	st := &editor.State{Buffer: editor.NewBuffer(current)}
	st.Select(st.Buffer.Offset(editor.Pos{Line: 3}), st.Buffer.Offset(editor.Pos{Line: 1}))
	if a, b, sel := editorLineRange(st); a != 1 || b != 3 || !sel {
		t.Fatalf("reversed selection to column zero = [%d,%d) %t", a, b, sel)
	}
	st.GoTo(editor.Pos{Line: 4})
	if a, b, sel := editorLineRange(st); a != 4 || b != 5 || sel {
		t.Fatalf("cursor without selection = [%d,%d) %t", a, b, sel)
	}
}

func TestGitFileHistoryFiltersAndHosting(t *testing.T) {
	prev := session.GitLog{Text: "old query", DetailRatio: 70, Columns: map[string]float32{gitLogColAuthor: 180}}
	filters := fileHistoryFilters(prev, "src/old.go", false)
	opts, err := gitLogOptions(filters, time.Now())
	if err != nil || !opts.Follow || !slices.Equal(opts.Paths, []string{"src/old.go"}) || opts.Text != "" || filters.DetailRatio != 70 || filters.Columns[gitLogColAuthor] != 180 {
		t.Fatalf("file history options = %+v, err %v", opts, err)
	}
	filters = fileHistoryFilters(prev, "src", true)
	opts, err = gitLogOptions(filters, time.Now())
	if err != nil || opts.Follow || !slices.Equal(opts.Paths, []string{"src/"}) || historyPathWithin("src2/a.go", "src/") ||
		!historyPathWithin("src/a.go", "src/") {
		t.Fatalf("directory history options = %+v, err %v", opts, err)
	}
	st := &editor.State{Buffer: editor.NewBuffer("zero\none\ntwo\nthree\n")}
	st.Select(st.Buffer.Offset(editor.Pos{Line: 1}), st.Buffer.Offset(editor.Pos{Line: 3}))
	start, end, _ := editorLineRange(st)
	status := gitx.Status{Branch: "topic/feature", Head: strings.Repeat("a", 40)}
	remotes := []gitx.Remote{
		{Name: "other", FetchURL: "https://gitlab.com/acme/project.git"},
		{Name: "origin", FetchURL: "git@github.com:acme/project.git"},
	}
	links := hostingLinks(remotes, "", nil, func(_ string, h gitx.Hosting) string {
		return h.FileURL(hostingCurrentRef(status), "src/main.go", start, end)
	})
	if want := "https://github.com/acme/project/blob/topic/feature/src/main.go#L2-L3"; len(links) != 1 || links[0].url != want {
		t.Fatalf("hosting URLs = %v, want %q", links, want)
	}
	status.Detached = true
	if got := hostingCurrentRef(status); got != status.Head {
		t.Fatalf("detached ref = %q, want full hash %q", got, status.Head)
	}
}

func gitEditorFeatureFixture(t *testing.T) (*gitx.Repo, string, func(string, string), func(...string)) {
	t.Helper()
	bin, err := gitx.Detect(os.Environ(), "")
	if err != nil {
		t.Skip(err)
	}
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		prefix := []string{"-C", root, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false"}
		if out, err := exec.Command(bin.Path, append(prefix, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-qb", "main")
	repo, err := bin.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return repo, root, write, run
}

func TestGitEditorHistoryAndComparisonRepository(t *testing.T) {
	repo, root, write, git := gitEditorFeatureFixture(t)
	write("old.txt", "alpha\nbeta\ngamma\n")
	git("add", "--", "old.txt")
	git("commit", "-qm", "base")
	write("old.txt", "alpha\nbeta revised\ngamma\n")
	git("add", "--", "old.txt")
	git("commit", "-qm", "edit")
	git("branch", "topic")
	git("tag", "release")
	git("mv", "old.txt", "new.txt")
	write("ignored.txt", "untracked\n")
	write(".gitignore", "ignored.txt\n")

	head, err := resolveComparisonRevision(t.Context(), repo, " refs/heads/topic ")
	if err != nil || len(head) < 40 {
		t.Fatalf("resolve revision = %q, %v", head, err)
	}
	if _, err := resolveComparisonRevision(t.Context(), repo, "--bad-revision"); err == nil {
		t.Fatal("option-shaped revision was accepted")
	}
	renamed, err := worktreeComparisonBlob(t.Context(), repo, gitCompareSource{revision: head, path: "new.txt", findRename: true})
	if err != nil || string(renamed) != "alpha\nbeta revised\ngamma\n" {
		t.Fatalf("comparison base for renamed path = %q, %v", renamed, err)
	}
	all, err := readRevisionChoices(t.Context(), repo, false)
	if err != nil || !slices.ContainsFunc(all, func(c revisionChoice) bool { return c.ref == "refs/tags/release" }) ||
		!slices.ContainsFunc(all, func(c revisionChoice) bool { return c.ref == head }) {
		t.Fatalf("revision choices = %+v, %v", all, err)
	}
	branches, err := readRevisionChoices(t.Context(), repo, true)
	if err != nil || len(branches) != 2 || !slices.ContainsFunc(branches, func(c revisionChoice) bool { return c.ref == "refs/heads/topic" }) {
		t.Fatalf("branch choices = %+v, %v", branches, err)
	}

	w := &Workbench{keys: keymap.New("darwin", keymap.Defaults("darwin"), nil), git: newTestGitState()}
	w.git.repo, w.git.wsRoot, w.git.real, w.git.sub, w.git.loaded = repo, root, root, ".", true
	status, err := repo.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	w.git.status = status
	w.indexStatus()
	st := &editor.State{Buffer: editor.NewBuffer("alpha\nbeta revised\ngamma\n")}
	tab := &docTab{path: filepath.Join(root, "new.txt"), st: st, kind: kindText}
	id := w.blameIdentity(tab)
	if id.headPath() != "old.txt" {
		t.Fatalf("HEAD path = %q; status %+v", id.headPath(), id.status)
	}
	blame, err := readEditorBlame(t.Context(), repo, newEditorBlameKey(tab, id, session.GitBlame{}), st.Buffer.Snapshot(), true)
	if err != nil || len(blame.Lines) != 3 || blame.Lines[0].Uncommitted || blame.Lines[1].Commit != head {
		t.Fatalf("renamed path blame = %+v, %v", blame, err)
	}
	tab.st.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: "unsaved\n"})
	blame, err = readEditorBlame(t.Context(), repo, newEditorBlameKey(tab, id, session.GitBlame{}), st.Buffer.Snapshot(), true)
	if err != nil || len(blame.Lines) != 4 || !blame.Lines[0].Uncommitted || blame.Lines[2].Commit != head {
		t.Fatalf("dirty buffer blame = %+v, %v", blame, err)
	}
	_, commits, first, last, err := readSelectionHistory(t.Context(), repo, head, id.headPath(),
		st.Buffer.String(), 2, 3, document.UTF8)
	if err != nil || first != 1 || last != 2 || len(commits) != 2 || commits[0].Hash != head || commits[0].Path != "old.txt" {
		t.Fatalf("line history = %v range [%d,%d), %v", commits, first, last, err)
	}
	old, new, _, binary, err := readHistoryDiff(t.Context(), repo, head, "old.txt", document.UTF8)
	if err != nil || binary || !strings.Contains(old, "beta\n") || !strings.Contains(new, "beta revised\n") {
		t.Fatalf("history diff = %q -> %q, binary: %t, %v", old, new, binary, err)
	}
	git("commit", "-qm", "rename")
	log, err := repo.Log(t.Context(), gitx.LogOptions{Paths: []string{"new.txt"}, Follow: true, Limit: 10})
	if err != nil || len(log.Commits) != 3 || log.Commits[0].Path != "new.txt" || log.Commits[1].Path != "old.txt" {
		t.Fatalf("followed paths = %+v, %v", log.Commits, err)
	}

	untracked := w.gitFileTarget(filepath.Join(root, ".gitignore"), false, nil)
	if untracked.reason != locales.GitFileUntracked() || w.gitFileTarget(root, true, nil).reason != "" {
		t.Fatalf("untracked reason = %q, root unavailable", untracked.reason)
	}
	outside := w.gitFileTarget(filepath.Join(t.TempDir(), "outside.txt"), false, nil)
	if outside.reason != locales.GitFileOutsideRepo() {
		t.Fatalf("outside target = %+v", outside)
	}
	ignoredID := blameIdentity{rel: "ignored.txt", head: head}
	if tracked, committed, err := readGitTracking(t.Context(), repo, ignoredID); err != nil || tracked || committed {
		t.Fatalf("ignored tracking = %t, %t, %v", tracked, committed, err)
	}
	dirMenu := w.gitFileCompareEntries(w.gitFileTarget(root, true, nil))
	for _, entry := range dirMenu {
		if entry.Disabled == (entry.Action == "git.compareWithBranch") {
			t.Errorf("incorrect directory action availability: %s, disabled %t", entry.Action, entry.Disabled)
		}
	}
}

func TestGitComparisonDetachPreservesDeletedBuffer(t *testing.T) {
	w := &Workbench{}
	source := &docTab{path: "/tmp/source.txt", kind: kindText, deleted: true,
		st: &editor.State{Buffer: editor.NewBuffer("base")}}
	source.st.Buffer.Edit(editor.Edit{Start: 0, End: 4, Text: "unsaved exact text"})
	linked := source.st.Buffer
	d := &diffDoc{mode: diffRevisionWorking, file: source.path, linked: linked,
		st: &editor.DiffState{Old: editor.NewBuffer("base"), New: linked, Editable: true}}
	tab := &docTab{kind: kindDiff, diff: d}
	w.tabs = []*docTab{source, tab}
	if w.diffEditorSource(d) != nil {
		t.Fatal("deleted file should detach from this comparison")
	}
	w.diffLoaded(tab, diffSides{old: "base"}, nil)
	if got := linked.String(); got != "unsaved exact text" || !linked.Modified() {
		t.Fatalf("linked editor buffer after detach = %q, modified %t", got, linked.Modified())
	}
	if d.st.New == linked || d.st.New.String() != "" || d.st.Editable || d.linked != nil {
		t.Fatal("diff did not get an independent, read-only working side")
	}
}

func TestGitFileHistoryDisableStaleRows(t *testing.T) {
	previous := gitx.LogCommit{Hash: "same-commit", Path: "a.txt"}
	s := gitLogState{state: fileHistoryFilters(session.GitLog{}, "a.txt", false), appliedFollowPath: "a.txt",
		commits: []gitx.LogCommit{previous}}
	if !s.fileHistoryCommit(previous) {
		t.Fatal("the current file's history should offer its file actions")
	}
	s.state = fileHistoryFilters(s.state, "b.txt", false)
	if s.fileHistoryCommit(previous) {
		t.Fatal("a commit from the previous filter must not write into the new history target")
	}
	s.appliedFollowPath = "b.txt"
	s.commits = []gitx.LogCommit{{Hash: previous.Hash, Path: "b.txt"}}
	if s.fileHistoryCommit(previous) {
		t.Fatal("identical commit IDs do not make the old file path valid for the new filter")
	}
}

func TestGitBlameEveryLineToggleRefreshesColumn(t *testing.T) {
	w := newTestWorkbench(t, "")
	tab := &docTab{st: &editor.State{Buffer: editor.NewBuffer("a\nb\n")}}
	tab.blame.ready = true
	tab.blame.data = gitx.Blame{
		Lines:   []gitx.BlameLine{{Line: 0, Commit: "a"}, {Line: 1, Commit: "a"}},
		Commits: map[string]gitx.BlameCommit{"a": {Hash: "a", Short: "a", Author: "Sample", When: time.Now()}},
	}
	tt := ui.NewTester(func(c *ui.Context) { w.measureBlameColumn(c, &tab.blame) }, 400, 300)
	cells := func() (first, second string) {
		tt.Frame()
		return tab.blame.presentation.cells[0].text, tab.blame.presentation.cells[1].text
	}
	key := newEditorBlameKey(tab, blameIdentity{}, w.git.blame)
	if first, second := cells(); first == "" || second != "" {
		t.Fatalf("default cells = %q, %q; want only the first line named", first, second)
	}
	for _, on := range []bool{true, false} {
		entry, ok := findMenuEntry(w.blameMenu(tab, tab.blame.data.Lines[0]), locales.GitBlameEveryLine())
		if !ok || entry.Checked == on {
			t.Fatalf("menu entry found=%t checked=%t before switching to %t", ok, entry.Checked, on)
		}
		entry.Do()
		if first, second := cells(); first == "" || (second == first) != on {
			t.Fatalf("every line %t: cells = %q, %q", on, first, second)
		}
		if newEditorBlameKey(tab, blameIdentity{}, w.git.blame) != key {
			t.Fatal("a display option must not read the blame again")
		}
	}
}
