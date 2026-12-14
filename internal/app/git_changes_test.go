package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func TestGitChangeTree(t *testing.T) {
	files := []gitx.FileStatus{
		{Path: "z.txt", Index: '.', Worktree: 'M'},
		{Path: "a/b/c/two.txt", Index: 'M', Worktree: 'M'},
		{Path: "a/b/c/one.txt", Index: 'M', Worktree: '.'},
	}
	rows := gitChangeRows(files, true, nil)
	if len(rows) != 4 || rows[0].name != "a/b/c" || len(rows[0].files) != 2 ||
		rows[1].name != "one.txt" || rows[1].depth != 1 || rows[3].name != "z.txt" {
		t.Fatalf("tree rows = %+v", rows)
	}
	for _, tc := range []struct {
		fs    []gitx.FileStatus
		state ui.CheckState
	}{
		{rows[0].files, ui.CheckMixed}, {files[:1], ui.CheckOff}, {files[2:], ui.CheckOn},
	} {
		if got := gitDirectoryCheck(tc.fs); got != tc.state {
			t.Errorf("directory checkbox = %v, want %v", got, tc.state)
		}
	}
	collapsed := map[string]bool{rows[0].rowKey(): true}
	rows = gitChangeRows(files, true, collapsed)
	if len(rows) != 2 || !rows[0].directory() || len(rows[0].files) != 2 {
		t.Fatalf("collapsed rows = %+v", rows)
	}
	flat := gitChangeRows(files, false, collapsed)
	if len(flat) != 3 || flat[0].path != "a/b/c/one.txt" || flat[0].directory() {
		t.Fatalf("flat rows = %+v", flat)
	}
	files = append(files, gitx.FileStatus{Path: "a/b/c/three.txt"})
	rows = gitChangeRows(files, true, collapsed)
	if len(rows) != 2 || len(rows[0].files) != 3 {
		t.Fatalf("collapsed rows after refresh = %+v", rows)
	}
}

func TestGitChangeSelection(t *testing.T) {
	var s gitChangeSelection
	paths := []string{"a", "b", "c", "d"}
	s.choose(paths, 0, false, false)
	s.choose(paths, 2, true, false)
	if len(s.paths) != 2 || !s.paths["a"] || !s.paths["c"] {
		t.Fatalf("command selection = %v", s.paths)
	}
	s.choose(paths, 2, true, false)
	if len(s.paths) != 1 || !s.paths["a"] {
		t.Fatalf("command toggle = %v", s.paths)
	}
	s.choose(paths, 0, false, false)
	s.choose(paths, 2, false, true)
	if len(s.paths) != 3 || s.paths["d"] {
		t.Fatalf("shift click = %v", s.paths)
	}
	s.choose(paths, 3, false, true)
	if len(s.paths) != 4 || s.cursor != "d" || s.anchor != "a" {
		t.Fatalf("shift arrow = %+v", s)
	}
	s.retain(map[string]gitx.FileStatus{"a": {}, "d": {}, "e": {}})
	if len(s.paths) != 2 || !s.paths["a"] || !s.paths["d"] || s.cursor != "d" {
		t.Fatalf("selection after refresh = %+v", s)
	}
}

func TestGitChangeMenuCapabilities(t *testing.T) {
	staged := gitx.FileStatus{Path: "s", Index: 'M', Worktree: '.'}
	unstaged := gitx.FileStatus{Path: "u", Index: '.', Worktree: 'D'}
	conflict := gitx.FileStatus{Path: "c", Index: 'U', Worktree: 'U', Conflict: true}
	untracked := gitx.FileStatus{Path: "n.txt", Index: '?', Worktree: '?'}
	for _, tc := range []struct {
		name  string
		files []gitx.FileStatus
		want  gitChangeCapabilities
	}{
		{"staged", []gitx.FileStatus{staged}, gitChangeCapabilities{unstage: true, diff: true, open: true, rollback: true, reveal: true}},
		{"unstaged deletion", []gitx.FileStatus{unstaged}, gitChangeCapabilities{stage: true, diff: true, rollback: true}},
		{"conflict", []gitx.FileStatus{conflict}, gitChangeCapabilities{diff: true, open: true, reveal: true}},
		{"untracked", []gitx.FileStatus{untracked}, gitChangeCapabilities{stage: true, diff: true, open: true, rollback: true, reveal: true, ignore: true, extension: true, delete: true}},
		{"mixed", []gitx.FileStatus{staged, unstaged, conflict, untracked}, gitChangeCapabilities{stage: true, unstage: true, diff: true, open: true, rollback: true, reveal: true, ignore: true, extension: true, delete: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := gitCapabilities(tc.files); got != tc.want {
				t.Fatalf("menu capability = %+v, want %+v", got, tc.want)
			}
		})
	}
	if got := gitIgnorePatterns([]gitx.FileStatus{{Path: "dir/a[b].txt", Index: '?'}, untracked, staged}, false); !slices.Equal(got, []string{"/dir/a\\[b].txt", "/n.txt"}) {
		t.Fatalf("file patterns = %v", got)
	}
	if got := gitIgnorePatterns([]gitx.FileStatus{{Path: "dir/a[b].txt", Index: '?'}, untracked, staged}, true); !slices.Equal(got, []string{"*.txt"}) {
		t.Fatalf("extension patterns = %v", got)
	}
}

func TestGitChangeListPreviewAndInput(t *testing.T) {
	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"a.txt": "a", "b.txt": "b", "c.txt": "c", "new.txt": "new"})
	bin, err := gitx.Detect(os.Environ(), "")
	if err != nil {
		t.Skip(err)
	}
	if out, err := exec.Command(bin.Path, "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	g := &w.git
	g.repo, err = bin.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	g.wsRoot, g.real, g.sub, g.ctx = root, g.repo.Root(), ".", t.Context()
	g.status.Files = []gitx.FileStatus{
		{Path: "a.txt", Index: '.', Worktree: 'M'},
		{Path: "b.txt", Index: '.', Worktree: 'M'},
		{Path: "c.txt", Index: '.', Worktree: 'M'},
		{Path: "new.txt", Index: '?', Worktree: '?'},
	}
	w.indexStatus()
	w.showView(viewGit)
	p := &theme.Light
	tt := ui.NewTester(func(c *ui.Context) {
		g.changesFocused = w.gitChangesFocused(c)
		w.gitFileList(c, p, g.changesRows, &g.changesList, "Test changes")
	}, 400, 300)
	tt.Frame()

	click := func(name string, mods ui.Modifiers) {
		t.Helper()
		if err := tt.ClickWith(mods, name); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click("a.txt", 0)
	preview := w.activeTab()
	if preview == nil || preview.diff.file != filepath.Join(root, "a.txt") || !preview.preview || !g.changesFocused {
		t.Fatalf("plain click did not open a preview and keep list focus: tab %+v focus %t", preview, g.changesFocused)
	}
	click("c.txt", modFor(w.goos))
	if !g.changesSelection.paths["a.txt"] || !g.changesSelection.paths["c.txt"] || w.activeTab() != preview {
		t.Fatalf("modifier click selected %v; active tab %+v", g.changesSelection.paths, w.activeTab())
	}
	tt.Key(ui.Shift, ui.KeyUp)
	tt.Frame()
	if !g.changesSelection.paths["b.txt"] || !g.changesSelection.paths["c.txt"] || g.changesSelection.paths["a.txt"] {
		t.Fatalf("shift up selected %v", g.changesSelection.paths)
	}
	tt.Key(ui.Shift, ui.KeyDown)
	tt.Key(ui.Shift, ui.KeyDown)
	tt.Frame()
	if len(g.changesSelection.paths) != 2 || !g.changesSelection.paths["c.txt"] || !g.changesSelection.paths["new.txt"] ||
		g.changesSelection.cursor != "new.txt" || !g.changesFocused {
		t.Fatalf("shift down across the group header = %+v", g.changesSelection)
	}
	entered := false
	w.cmds["git.showChangesDiff"] = func() { entered = true }
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !entered {
		t.Fatal("Enter did not run the changes-list diff action")
	}
	tt.Advance(time.Second)
	click("b.txt", 0)
	if w.activeTab() != preview || preview.diff.file != filepath.Join(root, "b.txt") {
		t.Fatal("clicking a new file did not reuse the preview")
	}
	click("b.txt", 0)
	if preview.preview || w.activeTab() == preview || w.activeTab().path != filepath.Join(root, "b.txt") {
		t.Fatalf("double click did not retain the diff and open the file: %+v, active %+v", preview, w.activeTab())
	}
}

func TestGitChangeFolderIdentityAcrossSections(t *testing.T) {
	w := &Workbench{git: newTestGitState()}
	g := &w.git
	g.changesTree = true
	g.status.Files = []gitx.FileStatus{
		{Path: "src/old.go", Index: '.', Worktree: 'M'},
		{Path: "src/new.go", Index: '?', Worktree: '?'},
	}
	w.indexStatus()
	if len(g.changesRows) != 6 {
		t.Fatalf("expected a group, directory, and file per section: %+v", g.changesRows)
	}
	tracked, untracked := g.changesRows[1], g.changesRows[4]
	if !tracked.directory() || !untracked.directory() || tracked.rowKey() == untracked.rowKey() ||
		len(tracked.items) != 1 || tracked.items[0].file.Path != "src/old.go" ||
		len(untracked.items) != 1 || untracked.items[0].file.Path != "src/new.go" {
		t.Fatalf("same directory crossed group boundaries: %+v, %+v", tracked, untracked)
	}
	g.changesSelection.replace(g.visibleChangePaths())
	w.clickGitChange(tracked, 0)
	if !slices.Equal(g.visibleChangePaths(), []string{"src/new.go"}) ||
		len(g.changesSelection.paths) != 1 || !g.changesSelection.paths["src/new.go"] {
		t.Fatalf("collapsing tracked folder selected hidden files or hid the untracked folder: %+v", g.changesSelection)
	}
}

func mixedChangeWorkbench(t *testing.T) (*Workbench, <-chan func()) {
	t.Helper()
	w := newTestWorkbench(t, "")
	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }
	root := attachTestWorkspace(t, w, nil)
	repo, real, _ := initTempGitAt(t, root, map[string]string{"old.txt": "before"})
	for _, name := range []string{"old.txt", "new.txt", "other.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("after"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g := &w.git
	g.repo, g.real, g.wsRoot, g.sub, g.ctx = repo, real, root, ".", t.Context()
	st, err := repo.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	g.status = st
	w.indexStatus()
	return w, updates
}

func TestGitChangeMixedSelectionActions(t *testing.T) {
	w, updates := mixedChangeWorkbench(t)
	g := &w.git
	paths := g.visibleChangePaths()
	if !slices.Equal(paths, []string{"old.txt", "new.txt", "other.txt"}) {
		t.Fatalf("visible selection order = %q", paths)
	}
	g.changesSelection.choose(paths, 0, false, false)
	g.changesSelection.choose(paths, 1, false, true)
	menu := w.changeRowMenu(g.changesRows[3])
	action := func(label string, danger bool) {
		t.Helper()
		at := slices.IndexFunc(menu, func(item menuEntry) bool { return item.Label == label })
		if at < 0 || menu[at].Disabled || menu[at].Danger != danger {
			t.Fatalf("missing or inappropriate action %q for the selection", label)
		}
		menu[at].Do()
	}
	action(locales.ActionDelete(), true)
	if w.ask == nil || !w.ask.danger || w.ask.title != locales.ConfirmTrashTitle("new.txt") {
		t.Fatalf("only the selected untracked file can be deleted: %+v", w.ask)
	}
	w.ask = nil
	action(locales.GitRollbackMenu(), true)
	if w.ask == nil || !w.ask.danger || w.ask.title != locales.GitDiscardMany(2) {
		t.Fatalf("rollback must confirm the two selected files: %+v", w.ask)
	}
	w.ask = nil
	action(locales.GitStage(), false)
	waitUpdateUntil(t, updates, func() bool { return !g.busy }, "stage mixed selection")
	after, err := g.repo.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Files) != 3 {
		t.Fatalf("unexpected status after staging: %+v", after.Files)
	}
	for _, f := range after.Files {
		if (f.Path == "other.txt") != (f.Index == '?') || (f.Path != "other.txt" && checkOf(f) != ui.CheckOn) {
			t.Fatalf("staging crossed the selection boundary: %+v", after.Files)
		}
	}
	if len(g.changesSelection.paths) != 2 || !g.changesSelection.paths["new.txt"] || !g.changesSelection.paths["old.txt"] {
		t.Fatalf("selection lost when untracked file moved into tracked: %+v", g.changesSelection)
	}
}
