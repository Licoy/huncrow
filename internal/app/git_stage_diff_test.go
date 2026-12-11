package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/settings"
)

func TestGitDiffSides(t *testing.T) {
	for _, tc := range []struct {
		name           string
		mode           diffMode
		from           gitx.FileVersions
		old, new       string
		linked, editor bool
	}{
		{"unstaged", diffWorking, gitx.FileVersions{Head: []byte("head"), Index: []byte("head"), Worktree: []byte("work"), InHead: true, InIndex: true, InWorktree: true}, "head", "work", false, false},
		{"staged", diffStaged, gitx.FileVersions{Head: []byte("head"), Index: []byte("index"), InHead: true, InIndex: true}, "head", "index", true, false},
		{"partially staged", diffWorking, gitx.FileVersions{Head: []byte("head"), Index: []byte("index"), Worktree: []byte("work"), InHead: true, InIndex: true, InWorktree: true}, "index", "work", false, false},
		{"buffer", diffWorking, gitx.FileVersions{Index: []byte("index"), Worktree: []byte("work"), InIndex: true, InWorktree: true}, "index", "", true, true},
		{"staged new file", diffStaged, gitx.FileVersions{Index: []byte("index"), InIndex: true}, "", "index", false, false},
		{"untracked", diffWorking, gitx.FileVersions{Worktree: []byte("work"), InWorktree: true}, "", "work", false, false},
		{"deleted", diffWorking, gitx.FileVersions{Head: []byte("head"), Index: []byte("index"), InHead: true, InIndex: true}, "index", "", false, false},
		{"deleted in index", diffWorking, gitx.FileVersions{Head: []byte("head"), InHead: true}, "head", "", false, false},
		{"staged deletion", diffStaged, gitx.FileVersions{Head: []byte("head"), InHead: true}, "head", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := decodeGitDiff(tc.mode, "file.txt", tc.from, document.UTF8, tc.linked)
			if got.notText || got.old != tc.old || got.new != tc.new || got.editor != tc.editor {
				t.Fatalf("diff sides %+v, want %q, %q, editor %t", got, tc.old, tc.new, tc.editor)
			}
		})
	}
	if got := changeDiffMode(gitx.FileStatus{Index: 'M', Worktree: 'M'}); got != diffWorking {
		t.Fatalf("partially staged file opened diff mode %v", got)
	}
}

type fakeGitLineRepo struct {
	from   gitx.FileVersions
	got    []gitx.LineSelection
	action gitLineAction
	err    error
}

func (f *fakeGitLineRepo) FileVersions(context.Context, string) (gitx.FileVersions, error) {
	return f.from, nil
}

func (f *fakeGitLineRepo) StageLines(_ context.Context, _ string, _ gitx.FileVersions, sel []gitx.LineSelection) error {
	f.action, f.got = stageLines, sel
	return f.err
}

func (f *fakeGitLineRepo) UnstageLines(_ context.Context, _ string, _ gitx.FileVersions, sel []gitx.LineSelection) error {
	f.action, f.got = unstageLines, sel
	return f.err
}

func (f *fakeGitLineRepo) RevertLines(_ context.Context, _ string, _ gitx.FileVersions, sel []gitx.LineSelection) (gitx.Undo, error) {
	f.action, f.got = revertLines, sel
	return gitx.Undo{}, f.err
}

func TestGitLineRequestChecksSnapshot(t *testing.T) {
	f := &fakeGitLineRepo{from: gitx.FileVersions{Head: []byte("head"), Index: []byte("old\r\n"), Worktree: []byte("new\r\n"), InHead: true, InIndex: true, InWorktree: true}}
	req := gitLineRequest{file: "file.txt", old: "old\n", new: "stale\n", mode: diffWorking, encoding: document.UTF8, selection: gitx.LineSelection{NewEnd: 1}}
	_, err := runGitLineRequest(t.Context(), f, "file.txt", req)
	if !errors.Is(err, gitx.ErrChanged) || f.got != nil {
		t.Fatalf("stale request called backend: %v, selection %v", err, f.got)
	}
	req.new = "new\n"
	if _, err := runGitLineRequest(t.Context(), f, "file.txt", req); err != nil || f.action != stageLines || !slices.Equal(f.got, []gitx.LineSelection{req.selection}) {
		t.Fatalf("matching request = %v, action %v, selection %v", err, f.action, f.got)
	}
	req.mode, req.action, req.old, req.new = diffStaged, unstageLines, "head", "old\n"
	f.err = gitx.ErrChanged
	if _, err := runGitLineRequest(t.Context(), f, "file.txt", req); !errors.Is(err, gitx.ErrChanged) || f.action != unstageLines {
		t.Fatalf("backend conflict = %v, action %v", err, f.action)
	}
	req.mode, req.action, req.old, req.new = diffWorking, revertLines, "head", "new\n"
	f.from.InIndex, f.from.Index, f.got = false, nil, nil
	if _, err := runGitLineRequest(t.Context(), f, "file.txt", req); !errors.Is(err, gitx.ErrNotLineBased) || f.got != nil {
		t.Fatalf("missing index allowed partial rollback: %v, selection %v", err, f.got)
	}
}

func TestGitLineSelectionMapping(t *testing.T) {
	for _, h := range []editor.DiffHunk{
		{OldStart: 0, OldEnd: 0, NewStart: 0, NewEnd: 2},
		{OldStart: 2, OldEnd: 4, NewStart: 2, NewEnd: 2},
		{OldStart: 1, OldEnd: 2, NewStart: 1, NewEnd: 3},
		{OldStart: 9, OldEnd: 10, NewStart: 9, NewEnd: 10},
	} {
		if got := hunkSelection(h); got.OldStart != h.OldStart || got.OldEnd != h.OldEnd || got.NewStart != h.NewStart || got.NewEnd != h.NewEnd {
			t.Errorf("hunk %+v mapped to %+v", h, got)
		}
	}
	if got := lineSelection(editor.DiffLineRange{Side: editor.DiffOld, Start: 2, End: 4}); got != (gitx.LineSelection{OldStart: 2, OldEnd: 5}) {
		t.Errorf("old line range = %+v", got)
	}
	if got := lineSelection(editor.DiffLineRange{Side: editor.DiffNew}); got != (gitx.LineSelection{NewEnd: 1}) {
		t.Errorf("new line range = %+v", got)
	}
}

func TestGitLineHunkUsesEquivalentAlignment(t *testing.T) {
	for _, tc := range []struct{ old, new string }{
		{"a\nx\nx\n  b\n", "a\nx\n  b\n"},
		{"a\n", "a"},
		{"a", "a\n"},
		{"", "a\n"},
		{"a\n", ""},
		{"a\nx\nb\n", "a\ny\nz\nb\n"},
	} {
		t.Run(tc.old+" → "+tc.new, func(t *testing.T) {
			st := editor.DiffState{Old: editor.NewBuffer(tc.old), New: editor.NewBuffer(tc.new), Editable: true}
			hunks := st.Hunks()
			if len(hunks) != 1 {
				t.Fatalf("expected one change, got %v", hunks)
			}
			sel, ok := selectionForHunk(tc.old, tc.new, true, hunkSelection(hunks[0]))
			if !ok || string(gitx.SelectLines([]byte(tc.old), []byte(tc.new), []gitx.LineSelection{sel})) != tc.new {
				t.Fatalf("whole change mapped to %+v, valid %t", sel, ok)
			}
		})
	}
}

func TestGitGutterStageMapsToIndex(t *testing.T) {
	const head = "a\nx\nb\n"
	const index = "a\nx\nq\nb\n"
	const work = "a\nb\n"
	mark := gitx.LineSelection{OldStart: 1, OldEnd: 2, NewStart: 1, NewEnd: 1}
	sel := gutterStageSelection(gitx.LineChanges(index, work), mark, index, "x\n")
	if got := string(gitx.SelectLines([]byte(index), []byte(work), sel)); got != "a\nq\nb\n" {
		t.Fatalf("gutter deletion selected hidden staged content: %q (HEAD %q), sel %v", got, head, sel)
	}
	if got := gutterStageSelection(gitx.LineChanges(work, work), mark, work, "x\n"); len(got) != 0 {
		t.Fatalf("staged-only mark mapped to %v", got)
	}
	if got := gutterHunkAt([]editor.DiffHunk{{OldStart: 1, OldEnd: 2, NewStart: 1, NewEnd: 1}}, 0, 1); got != 0 {
		t.Fatalf("EOF deletion gutter index = %d", got)
	}
}

func TestGitLinkedSelectedRollbackAlignment(t *testing.T) {
	if got := revertSelectedText("a\nOLD\nb\n", "a\nx\ny\nb\n", gitx.LineSelection{OldStart: 1, OldEnd: 2}); got != "a\nOLD\nx\ny\nb\n" {
		t.Fatalf("unequal hunk rolled back to %q", got)
	}
	if got := revertSelectedText("a\nx\nb\n", "a\nb\n", gitx.LineSelection{OldStart: 1, OldEnd: 2}); got != "a\nx\nb\n" {
		t.Fatalf("deletion rolled back to %q", got)
	}
}

func TestGitDiffPreviewReplacesUntilPinned(t *testing.T) {
	w := &Workbench{nextID: 1, git: newTestGitState(), set: settings.Defaults()}
	w.openDiff(diffWorking, "one.txt", -1)
	preview := w.activeTab()
	w.openDiff(diffStaged, "two.txt", -1)
	if len(w.tabs) != 1 || preview != w.activeTab() || !preview.preview || preview.diff.mode != diffStaged {
		t.Fatalf("second preview failed to reuse the tab: tabs %v, active %+v", w.tabs, w.activeTab())
	}
	w.openDiff(diffWorking, "two.txt", -1)
	if len(w.tabs) != 1 || preview != w.activeTab() || preview.diff.mode != diffWorking {
		t.Fatal("toggling modes opened another tab")
	}
	buf := editor.NewBuffer("new")
	w.diffLoaded(preview, diffSides{old: "old", editor: true}, buf)
	buf.Edit(editor.Edit{Start: 0, End: 3, Text: "changed"})
	w.openDiff(diffWorking, "three.txt", -1)
	if len(w.tabs) != 2 || preview.preview || preview.diff.file != "two.txt" {
		t.Fatalf("editing the linked buffer did not keep the diff preview: tabs %v", w.tabs)
	}
}

func TestGitDiffLineDragAndClear(t *testing.T) {
	d := &diffDoc{st: &editor.DiffState{
		Old:           editor.NewBuffer("old 0\nold 1\nold 2\nold 3\n"),
		New:           editor.NewBuffer("new 0\nnew 1\nnew 2\nnew 3\n"),
		LineSelection: true,
	}}
	d.st.OnLineSelection = d.drag.selectLines
	tt := ui.NewTester(func(c *ui.Context) {
		d.resolveDiffSelectionPress()
		d.trackLineSelection(editor.DiffView(c, d.st).Fill(), c.Services().Invalidate)
	}, 600, 300)
	tt.Frame()
	y := func(line int) float32 { return float32(d.st.LineTop(editor.DiffOld, line)-d.st.ScrollY()) + 4 }
	tt.Press(15, y(1))
	tt.Frame()
	tt.Move(15, y(3))
	tt.Frame()
	tt.Release(15, y(3))
	tt.Frame()
	want := editor.DiffLineRange{Side: editor.DiffOld, Start: 1, End: 3}
	if got, ok := d.st.SelectedLines(); !ok || got != want {
		t.Fatalf("drag range = %+v, selected %t; want %+v", got, ok, want)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, ok := d.st.SelectedLines(); ok {
		t.Fatal("Escape did not clear selected lines")
	}
	tt.ClickAt(15, y(2))
	tt.Frame()
	if _, ok := d.st.SelectedLines(); !ok {
		t.Fatal("click did not select a line")
	}
	tt.ClickAt(105, y(2))
	tt.Frame()
	if _, ok := d.st.SelectedLines(); ok {
		t.Fatal("clicking outside the gutter did not clear selected lines")
	}
}

func TestGitWholeViewerHunkRestoresExactText(t *testing.T) {
	st := &editor.DiffState{Old: editor.NewBuffer("original\n"), New: editor.NewBuffer(""), Editable: true}
	revertViewerHunk(st, 0)
	if got := st.New.String(); got != "original\n" {
		t.Errorf("rollback of a fully deleted file restored %q", got)
	}
	if !st.New.Undo() || st.New.String() != "" {
		t.Fatal("editor could not undo the rollback")
	}
}
