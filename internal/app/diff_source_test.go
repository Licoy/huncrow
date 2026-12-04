package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestDiffNewLine(t *testing.T) {
	delHunk := []editor.DiffHunk{{OldStart: 3, OldEnd: 6, NewStart: 3, NewEnd: 3}}
	addHunk := []editor.DiffHunk{{OldStart: 3, OldEnd: 3, NewStart: 3, NewEnd: 7}}
	modHunk := []editor.DiffHunk{{OldStart: 2, OldEnd: 5, NewStart: 2, NewEnd: 7}}
	multiHunks := []editor.DiffHunk{
		{OldStart: 1, OldEnd: 3, NewStart: 1, NewEnd: 2},    // delta: -1
		{OldStart: 5, OldEnd: 5, NewStart: 4, NewEnd: 8},    // delta: +4
		{OldStart: 8, OldEnd: 11, NewStart: 11, NewEnd: 13}, // delta: -1
	}

	cases := []struct {
		name  string
		hunks []editor.DiffHunk
		line  int
		want  int
	}{
		{name: "empty hunks line 0", hunks: nil, line: 0, want: 0},
		{name: "empty hunks line 5", hunks: []editor.DiffHunk{}, line: 5, want: 5},
		{name: "empty hunks negative clamped", hunks: nil, line: -3, want: 0},

		{name: "before pure deletion", hunks: delHunk, line: 2, want: 2},
		{name: "inside pure deletion start", hunks: delHunk, line: 3, want: 3},
		{name: "inside pure deletion middle", hunks: delHunk, line: 4, want: 3},
		{name: "inside pure deletion last", hunks: delHunk, line: 5, want: 3},
		{name: "after pure deletion", hunks: delHunk, line: 6, want: 3},
		{name: "well after pure deletion", hunks: delHunk, line: 10, want: 7},

		{name: "before pure addition", hunks: addHunk, line: 2, want: 2},
		{name: "at pure addition point", hunks: addHunk, line: 3, want: 7},
		{name: "after pure addition", hunks: addHunk, line: 5, want: 9},

		{name: "before modification", hunks: modHunk, line: 1, want: 1},
		{name: "inside modification start", hunks: modHunk, line: 2, want: 2},
		{name: "inside modification middle", hunks: modHunk, line: 3, want: 2},
		{name: "inside modification last", hunks: modHunk, line: 4, want: 2},
		{name: "after modification", hunks: modHunk, line: 5, want: 7},

		{name: "multi before first", hunks: multiHunks, line: 0, want: 0},
		{name: "multi inside first", hunks: multiHunks, line: 2, want: 1},
		{name: "multi between first and add", hunks: multiHunks, line: 4, want: 3},
		{name: "multi at pure add after first", hunks: multiHunks, line: 5, want: 8},
		{name: "multi between add and third", hunks: multiHunks, line: 7, want: 10},
		{name: "multi inside third", hunks: multiHunks, line: 9, want: 11},
		{name: "multi after all hunks", hunks: multiHunks, line: 12, want: 14},

		{
			name:  "deletion at start clamps to zero",
			hunks: []editor.DiffHunk{{OldStart: 0, OldEnd: 4, NewStart: 0, NewEnd: 0}},
			line:  2,
			want:  0,
		},
		{
			name:  "synthetic negative start clamps to zero",
			hunks: []editor.DiffHunk{{OldStart: 2, OldEnd: 4, NewStart: -1, NewEnd: 0}},
			line:  2,
			want:  0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := diffNewLine(tc.hunks, tc.line); got != tc.want {
				t.Fatalf("diffNewLine(%+v, %d) = %d, want %d", tc.hunks, tc.line, got, tc.want)
			}
		})
	}
}

func TestDiffNewLineWithDiffStateHunks(t *testing.T) {
	st := &editor.DiffState{
		Old: editor.NewBuffer("0\n1\n2\n3\n4\n5\n6\n"),
		New: editor.NewBuffer("0\n1\n3\n4\n4a\n5\n6\n"),
	}
	hunks := st.Hunks()
	if len(hunks) != 2 {
		t.Fatalf("expected 2 hunks, got %+v", hunks)
	}
	if got := diffNewLine(hunks, 2); got != 2 {
		t.Fatalf("deleted line 2 -> %d, want 2", got)
	}
	if got := diffNewLine(hunks, 5); got != 5 {
		t.Fatalf("line 5 after -1 and +1 hunks -> %d, want 5", got)
	}
}

func TestDiffSourceTargetAvailability(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	repo, repoDir := openTempGitRepo(t, map[string]string{
		"a.go":              "package main\n",
		"b.go":              "package main\n",
		"deleted_work.go":   "package main\n",
		"deleted_staged.go": "package main\n",
		"modified.go":       "package main\n",
	})
	ws, err := workspace.Open(repoDir, workspace.Options{})
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	w.ws = ws
	root := w.ws.Root()
	rs := &repoState{
		repo:   repo,
		gen:    1,
		wsRoot: root,
		real:   root,
		sub:    ".",
		byRel: map[string]gitx.FileStatus{
			"deleted_work.go":   {Path: "deleted_work.go", Index: '.', Worktree: 'D'},
			"deleted_staged.go": {Path: "deleted_staged.go", Index: 'D', Worktree: '.'},
			"modified.go":       {Path: "modified.go", Index: '.', Worktree: 'M'},
			"sub":               {Path: "sub", Index: '.', Worktree: 'M', Submodule: true},
		},
	}
	w.git = newTestGitState(rs)

	validSt := &editor.DiffState{Old: editor.NewBuffer("old\n"), New: editor.NewBuffer("new\n")}
	outside := filepath.Join(t.TempDir(), "outside.go")

	cases := []struct {
		name string
		tab  *docTab
		want bool
	}{
		{name: "nil tab", tab: nil, want: false},
		{name: "diffCompare", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffCompare, st: validSt}}, want: false},
		{name: "switching", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffWorking, file: filepath.Join(root, "modified.go"), st: validSt, switching: true}}, want: false},
		{name: "err", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffWorking, file: filepath.Join(root, "modified.go"), st: validSt, err: "boom"}}, want: false},
		{name: "notText", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffWorking, file: filepath.Join(root, "modified.go"), st: validSt, notText: true}}, want: false},
		{name: "outside workspace", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffInline, file: outside, st: validSt}}, want: false},
		{name: "working modified", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffWorking, file: filepath.Join(root, "modified.go"), repo: rs, repoGen: 1, st: validSt}}, want: true},
		{name: "working deleted", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffWorking, file: filepath.Join(root, "deleted_work.go"), repo: rs, repoGen: 1, st: validSt}}, want: false},
		{name: "staged deleted", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffStaged, file: filepath.Join(root, "deleted_staged.go"), repo: rs, repoGen: 1, st: validSt}}, want: false},
		{name: "submodule", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffWorking, file: filepath.Join(root, "sub"), repo: rs, repoGen: 1, st: validSt}}, want: false},
		{name: "commit modified", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffCommit, file: filepath.Join(root, "a.go"), relPath: "a.go", fileStatus: 'M', repo: rs, repoGen: 1, st: validSt}}, want: true},
		{name: "commit deleted", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffCommit, file: filepath.Join(root, "a.go"), relPath: "a.go", fileStatus: 'D', repo: rs, repoGen: 1, st: validSt}}, want: false},
		{name: "commit via relPath", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffCommit, relPath: "a.go", fileStatus: 'A', repo: rs, repoGen: 1, st: validSt}}, want: true},
		{name: "stash deleted in stash", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffStash, file: filepath.Join(root, "a.go"), relPath: "a.go", fileStatus: 'D', st: validSt}}, want: true},
		{name: "inline diff", tab: &docTab{kind: kindDiff, diff: &diffDoc{mode: diffInline, file: filepath.Join(root, "b.go"), st: validSt}}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := w.canEditDiffSource(tc.tab); got != tc.want {
				t.Fatalf("canEditDiffSource() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEditDiffSourceOpensAndActivatesEditor(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	root := attachTestWorkspace(t, w, map[string]string{
		"a.go": "line0\nline1\nline2\nline3\n",
		"b.go": "alpha\ngamma\n",
		"c.go": "zero\none\ntwo\n",
	})
	pathA := filepath.Join(root, "a.go")

	// Linked editor in group 0, diff in group 1 (split mode): activates linked tab as non-preview and jumps.
	buf := editor.NewBuffer("line0\nline1\nline2\nline3\n")
	srcTab := &docTab{
		id:      1,
		group:   0,
		path:    pathA,
		kind:    kindText,
		preview: true,
		st:      &editor.State{Buffer: buf},
	}
	diffSt := &editor.DiffState{
		Old:    editor.NewBuffer("line0\nold1\nold2\nline3\n"),
		New:    buf,
		Layout: editor.DiffSplit,
	}
	diffSt.GoToHunk(0)
	diffTab := &docTab{
		id:    2,
		group: 1,
		kind:  kindDiff,
		diff: &diffDoc{
			mode:   diffWorking,
			file:   pathA,
			linked: buf,
			st:     diffSt,
		},
	}
	w.tabs = []*docTab{srcTab, diffTab}
	w.nextID = 3
	w.splitOpen = true
	w.activeGroup = 1
	w.groupActive = [2]int{1, 2}
	w.active = 2

	// ActiveSide defaults to DiffNew; verify DiffNew jump directly.
	diffSt.Run(editor.NextHunk) // puts DiffNew caret on hunk 0 line 1
	w.editDiffSource()
	if w.activeTab() != srcTab {
		t.Fatalf("activeTab = %+v, want srcTab", w.activeTab())
	}
	if srcTab.preview {
		t.Fatal("linked source tab should no longer be preview")
	}
	if !srcTab.focusEditor {
		t.Fatal("linked source tab should request editor focus")
	}
	if got := srcTab.st.CursorPos(); got.Line != 1 {
		t.Fatalf("cursor line = %d, want 1", got.Line)
	}
	if !w.nav.CanBack() {
		t.Fatal("expected navigation history recorded when jumping within open source tab")
	}

	// Unopened workspace file opens non-preview, jumps to target line, and requests focus.
	pathB := filepath.Join(root, "b.go")
	diffStB := &editor.DiffState{
		Old: editor.NewBuffer("alpha\nbeta\ngamma\n"),
		New: editor.NewBuffer("alpha\ngamma\n"),
	}
	diffTabB := &docTab{
		id:    3,
		group: 0,
		kind:  kindDiff,
		diff: &diffDoc{
			mode: diffInline,
			file: pathB,
			st:   diffStB,
		},
	}
	diffStB.GoToHunk(0)
	w.tabs = append(w.tabs, diffTabB)
	w.nextID = 4
	w.activeGroup = 0
	w.groupActive[0] = 3
	w.active = 3

	w.editDiffSource()
	opened := w.activeTab()
	if opened == nil || opened.path != pathB || opened.preview || !opened.focusEditor {
		t.Fatalf("opened tab = %+v, want non-preview focusEditor tab for %s", opened, pathB)
	}
	if opened.kind != kindText || opened.st == nil || opened.st.CursorPos().Line != 1 {
		t.Fatalf("opened tab kind=%v st=%v cursor=%v, want kindText at line 1", opened.kind, opened.st != nil, func() int {
			if opened.st == nil {
				return -1
			}
			return opened.st.CursorPos().Line
		}())
	}
	// Opening a previously unopened file from a diff tab must not push a synthetic line-0 entry for pathB.
	for _, entry := range w.nav.back {
		if entry.Path == "" || entry.Path == pathB {
			t.Fatalf("unexpected nav entry pushed when opening new file from diff: %+v", entry)
		}
	}

	// Async loading path (openWait=0) sets goTo and focusEditor.
	pathC := filepath.Join(root, "c.go")
	diffStC := &editor.DiffState{
		Old: editor.NewBuffer("zero\none\ntwo\n"),
		New: editor.NewBuffer("zero\nONE\ntwo\n"),
	}
	diffStC.GoToHunk(0)
	diffTabC := &docTab{
		id:    w.nextID,
		group: 0,
		kind:  kindDiff,
		diff: &diffDoc{
			mode: diffInline,
			file: pathC,
			st:   diffStC,
		},
	}
	w.nextID++
	w.tabs = append(w.tabs, diffTabC)
	w.activeGroup = 0
	w.groupActive[0] = diffTabC.id
	w.active = diffTabC.id
	w.openWait = 0

	w.editDiffSource()
	loadingTab := w.activeTab()
	if loadingTab == nil || loadingTab.path != pathC || loadingTab.preview || !loadingTab.focusEditor {
		t.Fatalf("loadingTab = %+v, want non-preview focusEditor tab for %s", loadingTab, pathC)
	}
	if loadingTab.goTo == nil || loadingTab.goTo.Line != 1 {
		t.Fatalf("loadingTab.goTo = %+v, want line 1", loadingTab.goTo)
	}
}

func TestDiffFocusKeymapResolution(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	root := attachTestWorkspace(t, w, map[string]string{
		"a.go": "one\ntwo\nthree\n",
	})
	pathA := filepath.Join(root, "a.go")
	buf := editor.NewBuffer("one\ntwo\nthree\n")
	srcTab := &docTab{id: 1, group: 0, path: pathA, kind: kindText, st: &editor.State{Buffer: buf}}
	diffSt := &editor.DiffState{Old: editor.NewBuffer("one\nold\nthree\n"), New: buf}
	diffTab := &docTab{id: 2, group: 0, kind: kindDiff, diff: &diffDoc{mode: diffWorking, file: pathA, linked: buf, st: diffSt, goLine: -1}}
	w.tabs = []*docTab{srcTab, diffTab}
	w.nextID = 3
	w.active = 2
	w.groupActive[0] = 2

	// Without a live UI focus context in diff content, diffFocus must be false.
	if w.hasDiffFocus(nil) {
		t.Fatal("expected hasDiffFocus(nil) false without diff content keyboard focus")
	}
	if w.press(keymap.Key{Code: "f4"}, false) {
		t.Fatal("expected F4 not to resolve diff.editSource without diff content focus")
	}
	if w.activeTab() != diffTab {
		t.Fatalf("expected active tab to stay diffTab, got %+v", w.activeTab())
	}

	var lastDiffFocus bool
	tt := ui.NewTester(func(c *ui.Context) {
		w.View(c)
		lastDiffFocus = w.hasDiffFocus(c)
	}, 1100, 720)
	tt.Frame()

	// Active diff tab whose root (not diff content) holds focus must keep diffFocus false.
	if lastDiffFocus {
		t.Fatal("expected diffFocus false before focus moves into diff editor or toolbar")
	}

	// Focusing the diff editor enables diffFocus; F4 jumps to source.
	diffSt.Focus()
	tt.Frame()
	if !lastDiffFocus {
		t.Fatal("expected diffFocus true when diff editor holds keyboard focus")
	}
	tt.Key(0, ui.KeyF4)
	tt.Frame()
	if w.activeTab() != srcTab {
		t.Fatalf("expected VS Code F4 to switch to srcTab when diff editor focused, got %+v", w.activeTab())
	}

	// Omnibar open suppresses diffFocus across frames.
	w.active = 2
	w.groupActive[0] = 2
	diffSt.Focus()
	tt.Frame()
	if !lastDiffFocus {
		t.Fatal("expected diffFocus true after refocusing diff tab")
	}
	w.omni.open = true
	tt.Frame()
	if lastDiffFocus {
		t.Fatal("expected diffFocus false while omnibar is open")
	}
	w.omni.open = false

	// Stale render-cached flags (e.g. w.git.log.focused / w.git.changesFocused / w.termHasFocus)
	// must NOT suppress diffFocus when live focus is in diff content.
	diffSt.Focus()
	tt.Frame()
	w.git.log.focused = true
	w.git.changesFocused = true
	w.termHasFocus = true
	tt.Frame()
	if !lastDiffFocus {
		t.Fatal("expected diffFocus true when live focus is in diff content despite stale cached flags")
	}

	// Compare mode never activates diffFocus even when focused inside diff pane.
	diffTab.diff.mode = diffCompare
	diffTab.diff.comparison = &gitComparison{left: "HEAD", right: "Working Tree"}
	diffSt.Focus()
	tt.Frame()
	if lastDiffFocus {
		t.Fatal("expected diffFocus false for diffCompare mode")
	}
	diffTab.diff.mode = diffWorking
	diffTab.diff.comparison = nil

	// JetBrains preset: check Mod+Down when diff editor is focused (claimed by OnWindowShortcut before editor input).
	w.set.WorkbenchKeymap = string(keymap.PresetJetBrains)
	w.rebuildKeymap()
	w.active = 2
	w.groupActive[0] = 2
	diffSt.Focus()
	tt.Frame()
	tt.Frame()
	if !lastDiffFocus {
		t.Fatalf("expected diffFocus true in JetBrains preset")
	}
	tt.Key(modFor(w.goos), ui.KeyDown)
	tt.Frame()
	if w.activeTab() != srcTab {
		t.Fatalf("expected JetBrains Mod+Down in focused diff editor to run diff.editSource and switch to srcTab, got %+v", w.activeTab())
	}
	// Verify that on a regular text editor tab (diffFocus=false), JetBrains Mod+Down is NOT claimed by diff.editSource
	// and goes to the editor itself (MoveDocEnd on darwin).
	// The editor picks its bindings from the host platform, so only macOS maps
	// Super+Down to MoveDocEnd.
	srcTab.st.GoTo(editor.Pos{Line: 0, Col: 0})
	tt.Frame()
	tt.Key(modFor(w.goos), ui.KeyDown)
	tt.Frame()
	if w.activeTab() != srcTab {
		t.Fatalf("expected JetBrains Mod+Down in regular text editor to stay on srcTab, got %+v", w.activeTab())
	}
	if pos := srcTab.st.CursorPos(); runtime.GOOS == "darwin" && pos.Line == 0 && pos.Col == 0 {
		t.Fatalf("expected JetBrains Mod+Down in regular text editor to move cursor toward doc end, stayed at %+v", pos)
	}
}

func TestDiffFocusNonDiffFocusIsolation(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	root := attachTestWorkspace(t, w, map[string]string{
		"a.txt": "line1\nline2\nline3\n",
		"b.txt": "alpha\nbeta\n",
	})
	w.trust.ctx = context.Background()
	pathA := filepath.Join(root, "a.txt")
	w.tree.reset()
	w.tree.setEntries(root, []workspace.Entry{
		{Name: "a.txt", Path: pathA},
		{Name: "b.txt", Path: filepath.Join(root, "b.txt")},
	})

	bin, err := gitx.Detect(os.Environ(), "")
	if err != nil {
		t.Skip(err)
	}
	if out, err := exec.Command(bin.Path, "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	repo, err := bin.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	rs := &repoState{
		repo:   repo,
		gen:    1,
		wsRoot: root,
		real:   repo.Root(),
		sub:    ".",
		ctx:    t.Context(),
		loaded: true,
		status: gitx.Status{Files: []gitx.FileStatus{
			{Path: "a.txt", Index: '.', Worktree: 'M'},
			{Path: "b.txt", Index: '.', Worktree: 'M'},
		}},
		byRel: map[string]gitx.FileStatus{},
	}
	w.git = newTestGitState(rs)
	g := &w.git
	w.indexStatus()

	pathB := filepath.Join(root, "b.txt")
	oldBuf := editor.NewBuffer("alpha\nbeta\n")
	newBuf := editor.NewBuffer("alpha\ngamma\n")
	diffSt := &editor.DiffState{Old: oldBuf, New: newBuf}
	diffTab := &docTab{
		id:    1,
		group: 0,
		kind:  kindDiff,
		diff: &diffDoc{
			mode:   diffWorking,
			file:   pathB,
			linked: newBuf,
			st:     diffSt,
			goLine: -1,
		},
	}
	w.tabs = []*docTab{diffTab}
	w.nextID = 2
	w.active = diffTab.id
	w.groupActive[0] = diffTab.id

	w.set.AIEnabled = true
	w.aiAgents.started = true
	w.aiAgents.loaded = true
	w.aiAgents.agents = []agents.Agent{{ID: "agy", Name: "Antigravity", Status: agents.Ready}}
	chat := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	chat.status = aiChatReady
	w.ai.chat = chat

	w.term.shellsLoaded = true
	w.term.viewFn = func(c *ui.Context, _ *theme.Palette, s *termSession, label string) ui.Element {
		el := ui.Box(c.Key("term-" + strconv.Itoa(s.id))).Grow(1).MinHeight(0).Focusable().
			Label(locales.TerminalLabel(label))
		el.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputKeyDown && ev.Key != ui.KeyUnknown {
				return w.termKey(s, ev.Mods, ev.Key)
			}
			return false
		})
		return el
	}
	w.term.sessions = []*termSession{{id: 1, shell: "zsh", dir: root}}
	w.term.active = 1
	w.term.nextID = 2

	var lastDiffFocus bool
	var tt *ui.Tester
	tt = ui.NewTester(func(c *ui.Context) {
		w.View(c)
		lastDiffFocus = w.hasDiffFocus(c)
	}, 1280, 760)
	tt.Frame()

	// 1. Clicking a file in Git Changes keeps focus on the list while diff preview opens:
	//    diffFocus must be false and F4 / Mod+Down must dispatch git.openChangesFile, not diff.editSource.
	w.showView(viewGit)
	tt.Frame()
	if err := tt.Click("a.txt"); err != nil {
		t.Fatalf("click git change row: %v", err)
	}
	tt.Frame()
	if !g.changesFocused || w.activeTab() == nil || w.activeTab().kind != kindDiff {
		t.Fatalf("expected git changes focused with active diff tab, changesFocused=%v activeTab=%+v", g.changesFocused, w.activeTab())
	}
	if lastDiffFocus {
		t.Fatal("expected diffFocus false while Git Changes list holds focus")
	}

	var gitOpenRuns, diffEditRuns, treeOpenRuns int
	w.cmds["git.openChangesFile"] = func() { gitOpenRuns++ }
	w.cmds[actionDiffEditSource] = func() { diffEditRuns++ }
	w.cmds["tree.open"] = func() { treeOpenRuns++ }

	// VS Code preset binds mod+down (not f4) to git.openChangesFile; f4 must NOT leak to diff.editSource.
	tt.Key(0, ui.KeyF4)
	tt.Frame()
	if gitOpenRuns != 0 || diffEditRuns != 0 {
		t.Fatalf("VS Code F4 on Git Changes: gitOpenRuns=%d diffEditRuns=%d, want 0/0", gitOpenRuns, diffEditRuns)
	}
	tt.Key(modFor(w.goos), ui.KeyDown)
	tt.Frame()
	if gitOpenRuns != 1 || diffEditRuns != 0 {
		t.Fatalf("VS Code Mod+Down on Git Changes: gitOpenRuns=%d diffEditRuns=%d, want 1/0", gitOpenRuns, diffEditRuns)
	}
	// Also verify with a loaded DiffState active (diffTab.diff.st != nil) while Git Changes keeps focus.
	w.active = diffTab.id
	w.groupActive[0] = diffTab.id
	tt.Frame()
	if err := tt.ClickWith(modFor(w.goos), "a.txt"); err != nil {
		t.Fatalf("mod-click git change row: %v", err)
	}
	tt.Frame()
	if !g.changesFocused || w.activeTab() != diffTab || lastDiffFocus {
		t.Fatalf("expected loaded diffTab active with Git Changes focused and diffFocus=false, got changesFocused=%v active=%v diffFocus=%v", g.changesFocused, w.activeTab(), lastDiffFocus)
	}
	// JetBrains preset binds both f4 and mod+down to git.openChangesFile.
	w.set.WorkbenchKeymap = string(keymap.PresetJetBrains)
	w.rebuildKeymap()
	tt.Frame()
	tt.Key(0, ui.KeyF4)
	tt.Frame()
	tt.Key(modFor(w.goos), ui.KeyDown)
	tt.Frame()
	if gitOpenRuns != 3 || diffEditRuns != 0 {
		t.Fatalf("JetBrains F4/Mod+Down on Git Changes: gitOpenRuns=%d diffEditRuns=%d, want 3/0", gitOpenRuns, diffEditRuns)
	}

	// 2. Focusing diff toolbar (Tab/Shift+Tab onto diff toolbar button) keeps diffFocus true.
	diffSt.Focus()
	tt.Frame()
	if !lastDiffFocus {
		t.Fatal("expected diffFocus true when diff editor focused")
	}
	editBtn, ok := tt.Access(locales.DiffEditSource())
	if !ok {
		t.Fatalf("missing diff toolbar button %q", locales.DiffEditSource())
	}
	for range 8 {
		if b, ok := tt.Access(locales.DiffEditSource()); ok && b.Focused {
			editBtn = b
			break
		}
		tt.Key(ui.Shift, ui.KeyTab)
		tt.Frame()
	}
	if !editBtn.Focused {
		t.Fatalf("failed to move keyboard focus to diff toolbar button %q", locales.DiffEditSource())
	}
	if !lastDiffFocus {
		t.Fatal("expected diffFocus true when diff toolbar button holds keyboard focus")
	}
	tt.Key(0, ui.KeyF4)
	tt.Frame()
	if diffEditRuns != 1 {
		t.Fatalf("expected F4 on focused diff toolbar to trigger diff.editSource, got %d", diffEditRuns)
	}

	// 3. Commit message box focused while diff tab active: diffFocus must be false and Mod+Down / F4 must not steal.
	w.showView(viewGit)
	w.git.msg = "first\nsecond"
	tt.Frame()
	if err := tt.Click(locales.GitCommitMessage()); err != nil {
		t.Fatalf("click commit message box: %v", err)
	}
	tt.Frame()
	if lastDiffFocus {
		t.Fatal("expected diffFocus false while commit message box holds focus")
	}
	prevDiffRuns := diffEditRuns
	tt.Key(0, ui.KeyF4)
	tt.Frame()
	tt.Key(modFor(w.goos), ui.KeyDown)
	tt.Frame()
	if diffEditRuns != prevDiffRuns {
		t.Fatalf("diff.editSource stole key from commit message box: runs %d -> %d", prevDiffRuns, diffEditRuns)
	}

	// 4. File tree focused while diff tab active: diffFocus false, Mod+Down runs tree.open and F4 does not steal.
	w.showView(viewFiles)
	tt.Frame()
	if err := tt.Click("b.txt"); err != nil {
		t.Fatalf("click file tree row: %v", err)
	}
	tt.Frame()
	if lastDiffFocus {
		t.Fatal("expected diffFocus false while file tree holds focus")
	}
	tt.Key(modFor(w.goos), ui.KeyDown)
	tt.Frame()
	tt.Key(0, ui.KeyF4)
	tt.Frame()
	if treeOpenRuns != 1 || diffEditRuns != prevDiffRuns {
		t.Fatalf("file tree shortcuts: treeOpenRuns=%d diffEditRuns=%d, want 1/%d", treeOpenRuns, diffEditRuns, prevDiffRuns)
	}
	// Restore diffTab as the active tab after clicking "b.txt" previewed b.txt.
	w.active = diffTab.id
	w.groupActive[0] = diffTab.id

	// 5. AI input box focused while diff tab active: diffFocus false, Mod+Down / F4 must not trigger diff.editSource.
	w.aiOpen = true
	w.ai.draft = "hello"
	tt.Frame()
	if err := tt.Click(locales.AiInputLabel()); err != nil {
		t.Fatalf("click AI input: %v", err)
	}
	tt.Frame()
	if lastDiffFocus {
		t.Fatal("expected diffFocus false while AI input holds focus")
	}
	tt.Key(0, ui.KeyF4)
	tt.Frame()
	tt.Key(modFor(w.goos), ui.KeyDown)
	tt.Frame()
	if diffEditRuns != prevDiffRuns {
		t.Fatalf("diff.editSource stole key from AI input box: runs %d -> %d", prevDiffRuns, diffEditRuns)
	}

	// 6. Terminal focused while diff tab active: diffFocus false, F4 must not trigger diff.editSource.
	w.bottomOpen = true
	w.section = sectionTerminal
	tt.Frame()
	if err := tt.Click(locales.TerminalLabel("zsh")); err != nil {
		t.Fatalf("click terminal: %v", err)
	}
	tt.Frame()
	if !w.termHasFocus || lastDiffFocus {
		t.Fatalf("expected termHasFocus=true and diffFocus=false, got termHasFocus=%v diffFocus=%v", w.termHasFocus, lastDiffFocus)
	}
	tt.Key(0, ui.KeyF4)
	tt.Frame()
	if diffEditRuns != prevDiffRuns {
		t.Fatalf("diff.editSource stole key from terminal: runs %d -> %d", prevDiffRuns, diffEditRuns)
	}

	// 7. Focusing the diff tab header button (outside diff content area) keeps diffFocus false.
	diffTab.tabHandle.Focus()
	tt.Frame()
	if lastDiffFocus {
		t.Fatal("expected diffFocus false when diff tab bar button holds focus")
	}
	tt.Key(0, ui.KeyF4)
	tt.Frame()
	if diffEditRuns != prevDiffRuns {
		t.Fatalf("diff.editSource fired while tab bar button focused: runs %d -> %d", prevDiffRuns, diffEditRuns)
	}

	// 8. Focusing Git Log then collapsing bottom panel leaves stale w.git.log.focused,
	//    but focusing diff afterwards still activates diffFocus cleanly.
	w.bottomOpen = true
	w.section = sectionGitLog
	tt.Frame()
	if err := tt.Click(locales.GitLogSearch()); err != nil {
		t.Fatalf("click git log search: %v", err)
	}
	tt.Frame()
	if !w.git.log.focused || lastDiffFocus {
		t.Fatalf("expected git log focused and diffFocus false, got log.focused=%v diffFocus=%v", w.git.log.focused, lastDiffFocus)
	}
	w.run("panel.bottom")
	tt.Frame()
	if w.bottomOpen || !w.git.log.focused {
		t.Fatalf("expected panel.bottom to close bottom panel leaving stale log.focused=true, got bottomOpen=%v log.focused=%v", w.bottomOpen, w.git.log.focused)
	}
	diffSt.Focus()
	tt.Frame()
	tt.Frame()
	if !lastDiffFocus || w.activeTab() != diffTab {
		t.Fatalf("expected diffFocus true after collapsing focused git log and focusing diff: lastDiffFocus=%v activeTab=%+v", lastDiffFocus, w.activeTab())
	}
	tt.Key(0, ui.KeyF4)
	tt.Frame()
	if diffEditRuns != prevDiffRuns+1 {
		t.Fatalf("expected F4 after collapsing git log to trigger diff.editSource: got %d, want %d", diffEditRuns, prevDiffRuns+1)
	}
}

func TestClampEditorPosBoundaries(t *testing.T) {
	// Caret at end of non-empty ASCII line and multi-byte UTF-8 line must not panic.
	buf := editor.NewBuffer("abc\n你好世界\nshort\n")
	for _, tc := range []struct {
		name string
		pos  editor.Pos
		want editor.Pos
	}{
		{name: "ascii eol", pos: editor.Pos{Line: 0, Col: len("abc")}, want: editor.Pos{Line: 0, Col: len("abc")}},
		{name: "utf8 eol", pos: editor.Pos{Line: 1, Col: len("你好世界")}, want: editor.Pos{Line: 1, Col: len("你好世界")}},
		{name: "shorter target line", pos: editor.Pos{Line: 2, Col: 40}, want: editor.Pos{Line: 2, Col: len("short")}},
		{name: "mid utf8 rune backs up", pos: editor.Pos{Line: 1, Col: 4}, want: editor.Pos{Line: 1, Col: 3}},
		{name: "negative clamped", pos: editor.Pos{Line: -2, Col: -5}, want: editor.Pos{Line: 0, Col: 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := clampEditorPos(buf, tc.pos)
			if got != tc.want {
				t.Fatalf("clampEditorPos(%+v) = %+v, want %+v", tc.pos, got, tc.want)
			}
		})
	}

	// End-to-end jump when already-open source line ends at EOF / is shorter than diff line.
	w := newTestWorkbench(t, "darwin")
	root := attachTestWorkspace(t, w, map[string]string{
		"a.go": "head\nabc\n",
	})
	pathA := filepath.Join(root, "a.go")
	srcBuf := editor.NewBuffer("head\nabc") // target line 1 has len 3 ("abc")
	srcTab := &docTab{id: 1, group: 0, path: pathA, kind: kindText, st: &editor.State{Buffer: srcBuf}}
	diffNew := editor.NewBuffer("head\nabcdefghij") // line 1 longer, EOL col=10
	diffSt := &editor.DiffState{
		Old: editor.NewBuffer("head\nold\n"),
		New: diffNew,
	}
	diffTab := &docTab{
		id:    2,
		group: 0,
		path:  diffPath(diffWorking, pathA),
		kind:  kindDiff,
		diff:  &diffDoc{mode: diffWorking, file: pathA, st: diffSt, goLine: -1},
	}
	w.tabs = []*docTab{srcTab, diffTab}
	w.nextID = 3
	w.active = 2
	w.groupActive[0] = 2
	diffSt.Run(editor.MoveDown)
	diffSt.Run(editor.MoveLineEnd)

	w.editDiffSource()
	if got := srcTab.st.CursorPos(); got != (editor.Pos{Line: 1, Col: len("abc")}) {
		t.Fatalf("after jump to shorter target line at EOL, cursor = %+v, want {1, %d}", got, len("abc"))
	}
}

func TestDiffSourceTargetRepoIsolationAndNoFilesystem(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	root := attachTestWorkspace(t, w, nil)

	subRoot := filepath.Join(root, "subrepo")
	if err := os.MkdirAll(subRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	bin, err := gitx.Detect(os.Environ(), "")
	if err != nil {
		t.Skip(err)
	}
	if out, ierr := exec.Command(bin.Path, "init", "-q", subRoot).CombinedOutput(); ierr != nil {
		t.Fatalf("git init: %v\n%s", ierr, out)
	}
	repo, err := bin.Open(subRoot)
	if err != nil {
		t.Fatal(err)
	}
	w.git.repoState = &repoState{
		wsRoot:  root,
		repoRel: "subrepo",
		sub:     ".",
		real:    subRoot,
		repo:    repo,
		byRel: map[string]gitx.FileStatus{
			"other.go":   {Path: "other.go", Worktree: 'D'},
			"deleted.go": {Path: "deleted.go", Worktree: 'D'},
		},
	}
	w.git.repo = repo
	w.git.discovery.Repos = []gitx.DiscoveredRepo{
		{Rel: "subrepo", Root: subRoot, Initialized: true},
	}

	// File outside subrepo (even though active w.git.repoState has same rel marked 'D' in memory,
	// and parent dir doesn't exist on disk) must skip Git check and remain editable without FS access.
	outsideRepoPath := filepath.Join(root, "nonexistent-dir", "other.go")
	inlineOutside := &docTab{
		id:   1,
		kind: kindDiff,
		diff: &diffDoc{
			mode: diffInline,
			file: outsideRepoPath,
			st:   &editor.DiffState{Old: editor.NewBuffer("a"), New: editor.NewBuffer("b")},
		},
	}
	if _, gotPath, ok := w.diffSourceTarget(inlineOutside); !ok || gotPath != outsideRepoPath {
		t.Fatalf("outside subrepo diffSourceTarget = (%q, %v), want (%q, true)", gotPath, ok, outsideRepoPath)
	}

	// File inside subrepo marked deleted in rs.byRel must be reported non-editable purely from memory.
	insideDeletedPath := filepath.Join(subRoot, "deleted.go")
	inlineDeleted := &docTab{
		id:   2,
		kind: kindDiff,
		diff: &diffDoc{
			mode: diffInline,
			file: insideDeletedPath,
			st:   &editor.DiffState{Old: editor.NewBuffer("a"), New: editor.NewBuffer("b")},
		},
	}
	if w.canEditDiffSource(inlineDeleted) {
		t.Fatal("expected deleted file inside subrepo to be disabled")
	}
}

func TestDiffLargeAsyncToolbarAndOldSideGuard(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	root := attachTestWorkspace(t, w, map[string]string{
		"big.go": "placeholder\n",
	})
	pathBig := filepath.Join(root, "big.go")

	var oldB, newB strings.Builder
	for i := range 10500 {
		line := "line_" + strconv.Itoa(i) + "_padding_text\n"
		if i == 5000 {
			oldB.WriteString("old_line_5000\n")
			newB.WriteString("new_line_5000\n")
			continue
		}
		oldB.WriteString(line)
		newB.WriteString(line)
	}
	diffSt := &editor.DiffState{
		Old:    editor.NewBuffer(oldB.String()),
		New:    editor.NewBuffer(newB.String()),
		Layout: editor.DiffSplit,
	}
	diffTab := &docTab{
		id:    1,
		group: 0,
		path:  diffPath(diffWorking, pathBig),
		kind:  kindDiff,
		diff:  &diffDoc{mode: diffWorking, file: pathBig, st: diffSt, goLine: 5000},
	}
	w.tabs = []*docTab{diffTab}
	w.nextID = 2
	w.active = diffTab.id
	w.groupActive[0] = diffTab.id

	// Before DiffView has built, diffOldSidePending must stay false on DiffNew.
	if !w.canEditDiffSource(diffTab) {
		t.Fatal("expected DiffNew editable even on large unwatched diff")
	}

	tt := ui.NewTester(w.View, 1100, 720)
	tt.Frame()
	deadline := time.Now().Add(5 * time.Second)
	for (diffSt.Comparing() || !diffTab.diff.toolbar.ready) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
		tt.Frame()
	}
	if diffSt.Comparing() {
		t.Fatal("expected large diff comparison to finish")
	}
	if !tt.HasText(locales.DiffChangePosition(1, 1)) {
		t.Fatalf("expected toolbar position %q after large diff + goLine settled, texts=%v", locales.DiffChangePosition(1, 1), tt.Texts())
	}

	// Simulate DiffOld active while async comparison is in flight:
	// Old side edit source must be disabled, while DiffNew stays enabled.
	if err := tt.Click("Old text"); err != nil {
		t.Fatalf("focus old side: %v", err)
	}
	tt.Frame()
	if diffSt.ActiveSide() != editor.DiffOld {
		t.Fatalf("ActiveSide() = %v, want DiffOld", diffSt.ActiveSide())
	}
	diffTab.diff.toolbar.comparing = true
	if w.canEditDiffSource(diffTab) {
		t.Fatal("expected canEditDiffSource false on DiffOld while comparison is pending")
	}
	diffTab.diff.toolbar.comparing = false
	if !w.canEditDiffSource(diffTab) {
		t.Fatal("expected canEditDiffSource true once comparison finishes")
	}
}

func TestDiffFocusCustomChordDoesNotStealEditorSecondKey(t *testing.T) {
	// Linux VS Code preset binds Ctrl+K Ctrl+0 to editor.foldAll (when: editorFocus).
	// Binding custom diff.editSource to Ctrl+K Ctrl+0 (when: diffFocus) must not steal Ctrl+0 inside a regular editor.
	w := newTestWorkbench(t, "linux")
	w.set.WorkbenchKeymap = string(keymap.PresetVSCode)
	base := keymap.PresetDefaults(keymap.PresetVSCode, "linux")
	w.keys = keymap.New("linux", base, []keymap.Binding{
		{Action: actionDiffEditSource, Keys: "ctrl+k ctrl+0", When: diffFocus},
	})
	w.keyIdx = indexKeys(w.keys, "linux")

	root := attachTestWorkspace(t, w, map[string]string{
		"a.go": "package main\n\nfunc main() {\n\tprintln(1)\n}\n",
	})
	pathA := filepath.Join(root, "a.go")
	buf := editor.NewBuffer("package main\n\nfunc main() {\n\tprintln(1)\n}\n")
	srcTab := &docTab{id: 1, group: 0, path: pathA, kind: kindText, st: &editor.State{
		Buffer:  buf,
		OnInput: func(ev ui.InputEvent) bool { return w.editorInputFor(w.tab(1), ev) },
	}}
	diffSt := &editor.DiffState{Old: editor.NewBuffer("old\n"), New: buf}
	diffTab := &docTab{
		id:    2,
		group: 0,
		path:  diffPath(diffWorking, pathA),
		kind:  kindDiff,
		diff:  &diffDoc{mode: diffWorking, file: pathA, st: diffSt, goLine: -1},
	}
	w.tabs = []*docTab{srcTab, diffTab}
	w.nextID = 3
	w.active = srcTab.id
	w.groupActive[0] = srcTab.id

	var foldRuns, editRuns int
	w.cmds["editor.foldAll"] = func() { foldRuns++ }
	w.cmds[actionDiffEditSource] = func() { editRuns++ }

	tt := ui.NewTester(w.View, 1100, 720)
	tt.Frame()
	tt.ClickAt(srcTab.editorBounds.X+20, srcTab.editorBounds.Y+20)
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyK)
	tt.Frame()
	tt.Key(ui.Ctrl, ui.Key0)
	tt.Frame()
	if foldRuns != 1 || editRuns != 0 {
		t.Fatalf("regular editor Ctrl+K Ctrl+0: foldRuns=%d editRuns=%d, want 1/0", foldRuns, editRuns)
	}

	// Same custom chord in focused diff tab triggers diff.editSource.
	w.active = diffTab.id
	w.groupActive[0] = diffTab.id
	tt.Frame()
	diffSt.Focus()
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyK)
	tt.Frame()
	tt.Key(ui.Ctrl, ui.Key0)
	tt.Frame()
	if editRuns != 1 {
		t.Fatalf("diff editor Ctrl+K Ctrl+0: editRuns=%d, want 1", editRuns)
	}

	// Baseline VS Code macOS Cmd+K Cmd+0 resolves editor.foldAll cleanly, while Cmd+J is claimed globally in firsts
	// (same as main).
	wd := newTestWorkbench(t, "darwin")
	wd.set.WorkbenchKeymap = string(keymap.PresetVSCode)
	wd.rebuildKeymap()
	var macFoldRuns, macBottomRuns int
	wd.cmds["editor.foldAll"] = func() { macFoldRuns++ }
	wd.cmds["panel.bottom"] = func() { macBottomRuns++ }
	if !wd.press(keymap.Key{Mods: keymap.Meta, Code: "k"}, true) {
		t.Fatal("expected Cmd+K to enter chord pending")
	}
	if !wd.press(keymap.Key{Mods: keymap.Meta, Code: "0"}, true) || macFoldRuns != 1 {
		t.Fatalf("expected Cmd+K Cmd+0 in editor to trigger foldAll, got runs=%d", macFoldRuns)
	}
	if !wd.press(keymap.Key{Mods: keymap.Meta, Code: "k"}, true) {
		t.Fatal("expected second Cmd+K to enter chord pending")
	}
	// On main and here, panel.bottom binds global mod+j (in firsts), so window shortcut fires with inEditor=false.
	wd.press(keymap.Key{Mods: keymap.Meta, Code: "j"}, false)
	if macBottomRuns != 1 {
		t.Fatalf("expected window-claimed Cmd+J fallback to match main panel.bottom behavior, got %d", macBottomRuns)
	}
}

func TestEditDiffSourceCrossGroupReuseAndNavHistory(t *testing.T) {
	w := newTestWorkbench(t, "darwin")
	root := attachTestWorkspace(t, w, map[string]string{
		"a.go": "zero\none\ntwo\nthree\n",
		"b.go": "alpha\nbeta\n",
	})
	pathA := filepath.Join(root, "a.go")
	bufA := editor.NewBuffer("zero\none\ntwo\nthree\n")
	// Existing preview source tab lives in group 1 (non-active group).
	srcGroup1 := &docTab{
		id:      1,
		group:   1,
		path:    pathA,
		scope:   w.ws,
		access:  workspaceDocument,
		preview: true,
		kind:    kindText,
		st:      &editor.State{Buffer: bufA},
	}
	diffSt := &editor.DiffState{
		Old: editor.NewBuffer("zero\nOLD\ntwo\nthree\n"),
		New: editor.NewBuffer("zero\none\ntwo\nthree\n"),
	}
	diffSt.GoToHunk(0) // moves caret to hunk 0 (line 1)
	diffGroup0 := &docTab{
		id:    2,
		group: 0,
		path:  commitDiffPath("deadbeef", "a.go"),
		kind:  kindDiff,
		diff: &diffDoc{
			mode:        diffCommit,
			file:        pathA,
			commitHash:  "deadbeef",
			commitShort: "deadbee",
			st:          diffSt,
		},
	}
	w.tabs = []*docTab{srcGroup1, diffGroup0}
	w.nextID = 3
	w.splitOpen = true
	w.activeGroup = 0
	w.groupActive = [2]int{2, 1}
	w.active = 2

	w.editDiffSource()
	if len(w.tabs) != 2 {
		t.Fatalf("expected cross-group reuse without duplicating tab, got %d tabs", len(w.tabs))
	}
	if w.activeTab() != srcGroup1 || w.activeGroup != 1 || srcGroup1.preview {
		t.Fatalf("expected group 1 tab activated as non-preview, active=%+v group=%d preview=%v", w.activeTab(), w.activeGroup, srcGroup1.preview)
	}
	if srcGroup1.st.CursorPos().Line != 1 {
		t.Fatalf("cursor line = %d, want 1", srcGroup1.st.CursorPos().Line)
	}
	// Source editor moved from line 0 -> line 1: Back returns to source editor's prior line (not diff tab).
	if !w.nav.CanBack() {
		t.Fatal("expected GoBack recorded for moved caret in open source editor")
	}
	w.goBack()
	if w.activeTab() != srcGroup1 || srcGroup1.st.CursorPos().Line != 0 {
		t.Fatalf("goBack landed on tab=%+v pos=%+v, want srcGroup1 line 0", w.activeTab(), srcGroup1.st.CursorPos())
	}
	if w.nav.CanBack() {
		t.Fatal("expected no diff entry behind source editor's pre-jump position")
	}

	// If source editor is already at the target position, jumping from diff again adds no nav entry.
	srcGroup1.st.GoTo(editor.Pos{Line: 1, Col: 0})
	w.activeGroup = 0
	w.active = diffGroup0.id
	w.nav = navHistory{}
	w.editDiffSource()
	if w.nav.CanBack() {
		t.Fatalf("expected no nav entry when open source caret did not move, back=%+v", w.nav.back)
	}
}
