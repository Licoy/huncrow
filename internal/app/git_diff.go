package app

import (
	"context"
	"errors"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func gitDiffBytes(mode diffMode, versions gitx.FileVersions) (old, new []byte) {
	if mode == diffStaged {
		return versions.Head, versions.Index
	}
	if versions.InIndex {
		return versions.Index, versions.Worktree
	}
	return versions.Head, versions.Worktree
}

func decodeGitDiff(mode diffMode, file string, versions gitx.FileVersions, fallback document.Encoding, linked bool) diffSides {
	old, new := gitDiffBytes(mode, versions)
	left, leftFormat, ok := blobSide(file, old, fallback)
	s := diffSides{old: left, editor: mode == diffWorking && linked, notText: !ok}
	oldExists, newExists := versions.InIndex || versions.InHead, versions.InWorktree
	if mode == diffStaged {
		oldExists, newExists = versions.InHead, versions.InIndex
	}
	if oldExists {
		s.oldFormat = leftFormat
	}
	if !s.editor {
		right, rightFormat, ok := blobSide(file, new, fallback)
		s.new, s.notText = right, s.notText || !ok
		if newExists {
			s.newFormat = rightFormat
		}
	}
	return s
}

func (w *Workbench) switchDiff(t *docTab, mode diffMode) {
	d := t.diff
	d.mode, d.modeChoice, d.switching = mode, int(mode), true
	d.drag = diffLineDrag{}
	if d.st != nil {
		d.st.SetSelectedLines(editor.DiffLineRange{}, false)
	}
	w.loadDiff(t)
}

type gitLineAction uint8

const (
	stageLines gitLineAction = iota
	unstageLines
	revertLines
)

func hunkSelection(h editor.DiffHunk) gitx.LineSelection {
	return gitx.LineSelection{OldStart: h.OldStart, OldEnd: h.OldEnd, NewStart: h.NewStart, NewEnd: h.NewEnd}
}

func lineSelection(r editor.DiffLineRange) gitx.LineSelection {
	if r.Side == editor.DiffOld {
		return gitx.LineSelection{OldStart: r.Start, OldEnd: r.End + 1}
	}
	return gitx.LineSelection{NewStart: r.Start, NewEnd: r.End + 1}
}

func (w *Workbench) diffNavButton(c *ui.Context, key string, icon *ui.SVG, label, action string, cmd editor.Command, disabled bool, t *docTab) {
	IconButton{
		Icon:     icon,
		Label:    label,
		Keys:     w.shortcut(action),
		Disabled: disabled,
	}.Build(c.Key(key)).OnClick(func() {
		if w.activeTab() != t {
			w.setActiveGroup(t.group)
		}
		t.diff.st.Run(cmd)
		t.diff.st.Focus()
	})
}

func (w *Workbench) diffToolbar(c *ui.Context, p *theme.Palette, t *docTab, showViewer bool) {
	d := t.diff
	gitDiff := d.mode == diffWorking || d.mode == diffStaged
	ui.Row(c.Key("diff-toolbar-"+strconv.Itoa(t.id))).Shrink(0).Height(theme.PanelHeadHeight).AlignItems(ui.Center).
		Padding(0, theme.Space8).Gap(theme.Space4).Background(p.InsetChrome()).Children(func() {
		if showViewer {
			snap, ready := d.currentToolbar()
			comparing := !ready || snap.comparing
			total := 0
			if ready && !comparing {
				total = snap.total
			}
			navDisabled := d.blocking || comparing || total == 0
			w.diffNavButton(c, "diff-prev", icons.ChevronUp, locales.GitPrevChange(), "git.prevChange", editor.PreviousHunk, navDisabled, t)
			w.diffNavButton(c, "diff-next", icons.ChevronDown, locales.GitNextChange(), "git.nextChange", editor.NextHunk, navDisabled, t)
			posText := locales.DiffChangePositionNone(total)
			if ready && !comparing && snap.inside && snap.current >= 0 && snap.current < total {
				posText = locales.DiffChangePosition(snap.current+1, total)
			}
			ui.Text(c, posText).FontSize(theme.FontCaption).TextColor(p.Text2).SingleLine().Shrink(0)
			IconButton{
				Icon:     icons.Edit,
				Label:    locales.DiffEditSource(),
				Keys:     w.shortcut(actionDiffEditSource),
				Disabled: !w.canEditDiffSource(t),
			}.Build(c.Key("diff-edit-source")).OnClick(func() {
				if w.activeTab() != t {
					w.setActiveGroup(t.group)
				}
				w.editDiffSourceTab(t)
			})
			if gitDiff {
				separator(c, p)
			}
		}
		if gitDiff {
			Pills(c.Key("git-diff-mode"), locales.GitDiffMode(), &d.modeChoice, []Pill{
				{Text: locales.GitDiffUnstaged()}, {Text: locales.GitDiffStaged()},
			})
			if mode := diffMode(d.modeChoice); mode != d.mode {
				w.switchDiff(t, mode)
			}
			if showViewer && !d.blocking {
				if r, ok := d.st.SelectedLines(); ok {
					ui.Spacer(c)
					w.gitLineButtons(c, p, t, lineSelection(r), nil)
				}
			}
		}
	})
}

func (w *Workbench) gitLineButtons(c *ui.Context, p *theme.Palette, t *docTab, sel gitx.LineSelection, hunk *editor.DiffHunk) {
	d := t.diff
	rs, closed := w.diffRepo(d)
	busy := closed || rs == nil || rs.busy
	button := func(key, label string, action gitLineAction) {
		b := ui.ButtonBase(c.Key(key)).Height(theme.GitDiffActionHeight).Padding(0, theme.Space8).
			Radius(theme.RadiusS).Border(theme.Hairline, p.Line).Background(p.Elev).Label(label)
		setButtonDisabled(b, busy || d.blocking)
		if !b.IsDisabled() && (b.Hovered() || b.Pressed()) {
			b.Background(p.Hover.Over(p.Elev))
		}
		b.Children(func() { ui.Text(c, label).FontSize(theme.FontSmall).TextColor(p.Text).SingleLine() })
		b.OnClick(func() { w.applyDiffLines(t, action, sel, hunk) })
	}
	if d.mode == diffStaged {
		label := locales.GitUnstage()
		if hunk == nil {
			label = locales.GitUnstageSelectedLines()
		}
		button("unstage", label, unstageLines)
		return
	}
	stage, revert := locales.GitStage(), locales.GitRollback()
	if hunk == nil {
		stage, revert = locales.GitStageSelectedLines(), locales.GitRollbackSelectedLines()
	}
	button("stage", stage, stageLines)
	button("revert", revert, revertLines)
}

type gitLineRequest struct {
	file, old, new string
	mode           diffMode
	encoding       document.Encoding
	action         gitLineAction
	selection      gitx.LineSelection
	gutter         bool
	rename         bool
	hunk, editable bool
	gutterOld      string
}

type gitLineRepo interface {
	FileVersions(context.Context, string) (gitx.FileVersions, error)
	StageLines(context.Context, string, gitx.FileVersions, []gitx.LineSelection) error
	UnstageLines(context.Context, string, gitx.FileVersions, []gitx.LineSelection) error
	RevertLines(context.Context, string, gitx.FileVersions, []gitx.LineSelection) (gitx.Undo, error)
}

func runGitLineRequest(ctx context.Context, repo gitLineRepo, rel string, req gitLineRequest) (gitx.Undo, error) {
	versions, err := repo.FileVersions(ctx, rel)
	if err != nil {
		return gitx.Undo{}, err
	}
	side := decodeGitDiff(req.mode, req.file, versions, req.encoding, false)
	if side.notText {
		return gitx.Undo{}, gitx.ErrNotLineBased
	}
	if req.gutter {
		head, ok := blobText(req.file, versions.Head, req.encoding)
		if !ok {
			return gitx.Undo{}, gitx.ErrNotLineBased
		}
		if req.old != head || req.new != side.new {
			return gitx.Undo{}, gitx.ErrChanged
		}
	} else if !req.rename && (req.old != side.old || req.new != side.new) {
		return gitx.Undo{}, gitx.ErrChanged
	}
	if req.rename || (req.mode == diffWorking && !versions.InIndex && versions.InHead) {
		return gitx.Undo{}, gitx.ErrNotLineBased
	}
	selections := []gitx.LineSelection{req.selection}
	switch {
	case req.gutter && req.old != side.old:
		selections = gutterStageSelection(gitx.LineChanges(side.old, side.new), req.selection, side.old, req.gutterOld)
		if len(selections) == 0 {
			return gitx.Undo{}, errNoUnstagedLines
		}
	case req.hunk || req.gutter:
		sel, ok := selectionForHunk(side.old, side.new, req.editable, req.selection)
		if !ok {
			return gitx.Undo{}, gitx.ErrNotLineBased
		}
		selections[0] = sel
	default:
		sel, ok := selectionWithVirtualLine(side.old, side.new, req.selection)
		if !ok {
			return gitx.Undo{}, gitx.ErrNotLineBased
		}
		selections[0] = sel
	}
	switch req.action {
	case unstageLines:
		return gitx.Undo{}, repo.UnstageLines(ctx, rel, versions, selections)
	case revertLines:
		return repo.RevertLines(ctx, rel, versions, selections)
	default:
		return gitx.Undo{}, repo.StageLines(ctx, rel, versions, selections)
	}
}

var errNoUnstagedLines = errors.New("git: no unstaged lines in this change")

func (w *Workbench) applyDiffLines(t *docTab, action gitLineAction, sel gitx.LineSelection, hunk *editor.DiffHunk) {
	d := t.diff
	rs, closed := w.diffRepo(d)
	if d == nil || d.st == nil || d.blocking || closed || rs == nil || rs.busy || d.err != "" || d.notText {
		return
	}
	rel, _ := rs.relPath(w.git.discovery.Repos, d.file)
	if rs.byRel[rel].Conflict {
		return
	}
	if action == revertLines && d.st.Editable {
		if hunk == nil {
			w.revertDiffSelection(t, sel)
		} else {
			for i, current := range d.st.Hunks() {
				if current == *hunk {
					revertViewerHunk(d.st, i)
					break
				}
			}
		}
		d.st.SetSelectedLines(editor.DiffLineRange{}, false)
		return
	}
	req := gitLineRequest{file: d.file, old: d.st.Old.String(), new: d.st.New.String(), mode: d.mode,
		encoding: w.fallbackEncoding(), action: action, selection: sel, hunk: hunk != nil, editable: d.st.Editable,
		rename: d.mode == diffStaged && rs.byRel[rel].OrigPath != ""}
	w.applyGitLinesFor(rs, req, func() bool { return w.hasTab(t) && t.diff == d && d.mode == req.mode }, func() {
		d.st.SetSelectedLines(editor.DiffLineRange{}, false)
		w.loadDiff(t)
	})
}

func (w *Workbench) revertDiffSelection(t *docTab, selection gitx.LineSelection) {
	d := t.diff
	a, b := d.st.Old, d.st.New
	old, new := a.String(), b.String()
	av, bv := a.Version(), b.Version()
	d.lineGen++
	gen := d.lineGen
	go func() {
		sel, ok := selectionWithVirtualLine(old, new, selection)
		var restored string
		if ok {
			restored = revertSelectedText(old, new, sel)
		}
		w.update(func() {
			if !w.hasTab(t) || t.diff != d || d.lineGen != gen || d.mode != diffWorking ||
				d.st.Old != a || d.st.New != b || a.Version() != av || b.Version() != bv {
				return
			}
			if !ok {
				w.toast(locales.GitLinesUnsupported())
			} else if restored != new {
				b.Edit(textEdit(new, restored))
			}
		})
	}()
}

func (w *Workbench) applyGitLines(req gitLineRequest, current func() bool, reload func()) {
	w.applyGitLinesFor(w.git.repoState, req, current, reload)
}

func (w *Workbench) applyGitLinesFor(rs *repoState, req gitLineRequest, current func() bool, reload func()) {
	g := &w.git
	if rs == nil {
		return
	}
	rel, ok := rs.relPath(g.discovery.Repos, req.file)
	if !ok || rs.repo == nil || rs.busy || rs.pending[rel] {
		return
	}
	w.bumpCommitAIScope()
	rs.busy = true
	gen := rs.gen
	start := func(saved bool) {
		if !g.repoValid(rs, gen) {
			return
		}
		if !saved || !current() {
			rs.busy = false
			if !saved {
				w.toast(locales.GitSaveBeforeLinesFailed())
			}
			return
		}
		var undo gitx.Undo
		w.gitWriteFor(rs, func(ctx context.Context, repo *gitx.Repo) error {
			var err error
			undo, err = runGitLineRequest(ctx, repo, rel, req)
			return err
		}, func(err error) {
			rs.busy = false
			if current() {
				reload()
			}
			w.finishGitLinesFor(rs, req, undo, err)
		})
	}
	if t := w.tabFor(req.file); t != nil && (t.dirty() || w.savingTab(t) != nil) {
		if saving := w.savingTab(t); saving != nil {
			saving.addSaveCallback(start)
		} else {
			w.saveTabAfter(t, false, start)
		}
	} else {
		start(true)
	}
}

func (w *Workbench) finishGitLines(req gitLineRequest, undo gitx.Undo, err error) {
	w.finishGitLinesFor(w.git.repoState, req, undo, err)
}

func (w *Workbench) finishGitLinesFor(rs *repoState, req gitLineRequest, undo gitx.Undo, err error) {
	g := &w.git
	if rs == nil {
		return
	}
	gen := rs.gen
	switch {
	case err == nil && !undo.Empty():
		w.toastAction(locales.GitLinesRolledBack(), locales.ActionUndo(), func() {
			if g.repoValid(rs, gen) {
				w.restoreFor(rs, undo)
			}
		})
	case err != nil && !undo.Empty():
		w.logf(outputGit, true, locales.OutputGitCommandFailed("discard", gitMessage(err)))
		w.toastAction(locales.GitDiscardPartial(shortMessage(err)), locales.GitRecoveryTitle(), w.gitRecoveryAction())
	case errors.Is(err, gitx.ErrChanged):
		w.toast(locales.GitDiffChanged())
	case errors.Is(err, gitx.ErrNotLineBased):
		if req.action == unstageLines {
			w.toastAction(locales.GitLinesUnsupported(), locales.GitUnstageWholeFile(), func() {
				if g.repoValid(rs, gen) {
					rel, ok := rs.relPath(g.discovery.Repos, req.file)
					if f, exists := rs.byRel[rel]; ok && exists {
						w.stageChangeItems([]gitChangeItem{{repo: rs, file: f}}, true)
					}
				}
			})
		} else {
			w.toastAction(locales.GitLinesUnsupported(), locales.GitStageWholeFile(), func() {
				if g.repoValid(rs, gen) {
					w.stageDiffFileFor(rs, req.file)
				}
			})
		}
	case errors.Is(err, errNoUnstagedLines):
		w.toast(locales.GitNoUnstagedLines())
	default:
		w.gitFailed(err, "")
	}
}

func (w *Workbench) stageDiffFile(file string) {
	w.stageDiffFileFor(w.git.repoState, file)
}

func (w *Workbench) stageDiffFileFor(rs *repoState, file string) {
	if rs == nil {
		return
	}
	rel, ok := rs.relPath(w.git.discovery.Repos, file)
	if !ok || rs.busy {
		return
	}
	if f, ok := rs.byRel[rel]; ok && !f.Conflict && checkOf(f) != ui.CheckOn {
		w.toggleStageFor(rs, f)
	}
}
