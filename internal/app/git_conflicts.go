package app

import (
	"path"
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type gitConflictDialog struct {
	open, focus bool
	repo        *repoState
	paths       []string
	selection   gitChangeSelection
	list        ui.ListState
	labels      [2]string
	op          gitx.Operation
	loadingPath string
	error       string
	read        uint64
}

func (w *Workbench) conflictDialogRepo(d *gitConflictDialog) *repoState {
	if d != nil && d.repo != nil {
		return d.repo
	}
	return w.git.repoState
}

func conflictKindLabel(kind gitx.ConflictKind) string {
	switch kind {
	case gitx.BothAdded:
		return locales.GitConflictBothAdded()
	case gitx.DeletedByUs:
		return locales.GitConflictDeletedByUs()
	case gitx.DeletedByThem:
		return locales.GitConflictDeletedByThem()
	case gitx.AddedByUs:
		return locales.GitConflictAddedByUs()
	case gitx.AddedByThem:
		return locales.GitConflictAddedByThem()
	case gitx.BothDeleted:
		return locales.GitConflictBothDeleted()
	default:
		return locales.GitConflictBothModified()
	}
}

func conflictMergeUnavailable(f gitx.FileStatus) string {
	if f.ConflictKind != gitx.BothAdded && f.ConflictKind != gitx.BothModified {
		return locales.GitConflictMissingSide()
	}
	if f.Submodule {
		return locales.GitConflictNotText()
	}
	return ""
}

func (w *Workbench) openGitConflicts(paths []string) {
	w.openGitConflictsFor(w.git.repoState, paths)
}

func (w *Workbench) openGitConflictsFor(rs *repoState, paths []string) {
	g := &w.git
	if rs == nil {
		rs = g.repoState
	}
	if rs.repo == nil || rs.conflicts == 0 {
		return
	}
	d := g.conflictDialog
	if d == nil || w.conflictDialogRepo(d) != rs {
		d = &gitConflictDialog{open: true, focus: true, repo: rs}
		g.conflictDialog = d
		w.refreshConflictDialog(d)
	}
	if len(paths) > 0 {
		d.selection.replace(paths)
		d.selection.retain(rs.byRel)
		d.selection.anchor, d.selection.cursor = paths[0], paths[0]
		if i := slices.Index(d.paths, paths[0]); i >= 0 {
			d.list.ScrollIntoView(i)
		}
		w.readConflictDialogLabels(d)
	}
}

func (w *Workbench) refreshConflictDialog(d *gitConflictDialog) {
	rs := w.conflictDialogRepo(d)
	paths := make([]string, 0, len(rs.conflictFiles))
	files := make(map[string]gitx.FileStatus, len(rs.conflictFiles))
	for _, f := range rs.conflictFiles {
		paths = append(paths, f.Path)
		files[f.Path] = f
	}
	slices.Sort(paths)
	if slices.Equal(paths, d.paths) && d.op == rs.status.Operation {
		return
	}
	d.paths, d.op = paths, rs.status.Operation
	d.selection.retain(files)
	if len(d.selection.paths) == 0 && len(paths) > 0 {
		d.selection.choose(paths, 0, false, false)
		d.list.ScrollIntoView(0)
		d.focus = true
	}
	d.loadingPath = ""
	w.readConflictDialogLabels(d)
}

func (w *Workbench) readConflictDialogLabels(d *gitConflictDialog) {
	g := &w.git
	rs := w.conflictDialogRepo(d)
	rel := d.selection.cursor
	if rel == "" || rel == d.loadingPath || !rs.byRel[rel].Conflict {
		return
	}
	d.loadingPath = rel
	d.error = ""
	d.read++
	repo, ctx, gen, read, fallback := rs.repo, rs.ctx, rs.gen, d.read, w.fallbackEncoding()
	go func() {
		v, err := repo.ConflictVersions(ctx, rel)
		reason := ""
		if err == nil && !mergeTextAvailable(rel, v, fallback) {
			reason = locales.GitConflictNotText()
		}
		w.updateRepo(rs, gen, func() {
			if g.conflictDialog != d || d.read != read || d.loadingPath != rel {
				return
			}
			if err != nil {
				d.error = shortMessage(err)
				w.logf(outputGit, true, locales.OutputGitCommandFailed("ls-files", gitMessage(err)))
				return
			}
			if rs.conflictUnavailable == nil {
				rs.conflictUnavailable = make(map[string]string)
			}
			rs.conflictUnavailable[rel] = reason
			d.labels = [2]string{v.OursLabel, v.TheirsLabel}
		})
	}()
}

func (w *Workbench) gitConflictDialogView(c *ui.Context, p *theme.Palette) {
	d := w.git.conflictDialog
	if d == nil {
		return
	}
	ui.DialogBase(c.Key("conflicts-dialog"), &d.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.GitWideDialogWidth).MaxWidthPercent(theme.SetupDialogMaxWidthPercent).
			Padding(theme.Space20).Gap(theme.Space12).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(ui.RoleDialog).Label(locales.GitGroupConflicts())
		panel.Children(func() {
			ui.Text(c, locales.GitGroupConflicts()).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).TextColor(p.Text)
			if len(d.paths) == 0 {
				ui.Text(c, locales.GitConflictsResolved()).TextColor(p.Text2)
			} else {
				w.gitConflictDialogFiles(c, p, d)
			}
			w.gitConflictDialogActions(c, p, d)
		})
	})
	if !d.open {
		w.git.conflictDialog = nil
	}
}

func (w *Workbench) gitConflictDialogFiles(c *ui.Context, p *theme.Palette, d *gitConflictDialog) {
	w.gitConflictHeader(c, p, d.labels)
	listTheme(c, p).Children(func() {
		list := ui.List(c.Key("conflict-files"), &d.list, len(d.paths)).
			Height(min(float32(len(d.paths))*theme.GitRowHeight, theme.DialogListMax)).
			ItemKey(func(i int) any { return d.paths[i] }).Padding(0, theme.ScrollbarGutter, 0, 0).
			Focusable().Label(locales.GitGroupConflicts())
		if d.focus {
			d.list.Handle.Focus(c)
			d.focus = false
		}
		for _, mods := range []ui.Modifiers{0, ui.Shift} {
			list.OnShortcut(mods, ui.KeyUp, func() { w.moveConflictSelection(d, -1, mods == ui.Shift) })
			list.OnShortcut(mods, ui.KeyDown, func() { w.moveConflictSelection(d, 1, mods == ui.Shift) })
		}
		list.OnShortcut(0, ui.KeyEnter, func() { w.openSelectedConflict(d) })
		list.Rows(func(row ui.ListRow) { w.gitConflictDialogRow(row, p, d) })
	})
	if d.error != "" {
		ui.Text(c, d.error).FontSize(theme.FontSmall).TextColor(p.Warning)
	}
}

func (w *Workbench) moveConflictSelection(d *gitConflictDialog, step int, extend bool) {
	i := slices.Index(d.paths, d.selection.cursor)
	i = min(len(d.paths)-1, max(0, i+step))
	d.selection.choose(d.paths, i, false, extend)
	d.list.ScrollIntoView(i)
	w.readConflictDialogLabels(d)
}

func (w *Workbench) gitConflictDialogRow(row ui.ListRow, p *theme.Palette, d *gitConflictDialog) {
	c := row.Context
	rs := w.conflictDialogRepo(d)
	rel := d.paths[row.Index]
	f := rs.byRel[rel]
	selected := d.selection.paths[rel]
	e := ui.ButtonBase(c.Key("conflict-file-"+rel)).Row().Height(theme.GitRowHeight).Justify(ui.Start).
		Padding(0, theme.Space8).Gap(theme.Space8).Radius(theme.RadiusS).Label(rel).Selected(selected).Cursor(ui.CursorPointer)
	color := p.Text
	if row.Hovered() || row.Pressed() {
		e.Background(p.Hover)
	}
	if selected {
		e.Background(p.Select)
		color = p.AccentText
	}
	e.Children(func() {
		ours, theirs := conflictSideStatuses(f.ConflictKind)
		gitConflictColumns(c, color, [3]string{rel, ours, theirs}, w.fileIcons(p).File(path.Base(rel)))
	})
	if e.DoubleClicked() {
		d.selection.choose(d.paths, row.Index, false, false)
		w.openSelectedConflict(d)
	} else if e.Clicked() {
		mods, mod := e.ClickModifiers(), ui.Ctrl
		if w.goos == "darwin" {
			mod = ui.Super
		}
		d.selection.choose(d.paths, row.Index, mods&mod != 0, mods&ui.Shift != 0)
		d.list.Handle.Focus(c)
		w.readConflictDialogLabels(d)
	}
}

func (d *gitConflictDialog) selected() []string {
	var paths []string
	for _, rel := range d.paths {
		if d.selection.paths[rel] {
			paths = append(paths, rel)
		}
	}
	return paths
}

func (w *Workbench) conflictMergeReason(paths []string) string {
	return w.conflictMergeReasonFor(w.git.repoState, paths)
}

func (w *Workbench) conflictMergeReasonFor(rs *repoState, paths []string) string {
	if rs == nil {
		rs = w.git.repoState
	}
	if len(paths) != 1 {
		return locales.GitConflictSelectOne()
	}
	rel := paths[0]
	return nonempty(conflictMergeUnavailable(rs.byRel[rel]), rs.conflictUnavailable[rel])
}

func (w *Workbench) openSelectedConflict(d *gitConflictDialog) {
	rs := w.conflictDialogRepo(d)
	paths := d.selected()
	if w.conflictMergeReasonFor(rs, paths) == "" {
		w.openMergeConflictFor(rs, paths[0])
	}
}

func (w *Workbench) gitConflictDialogActions(c *ui.Context, p *theme.Palette, d *gitConflictDialog) {
	rs := w.conflictDialogRepo(d)
	ui.Row(c).Gap(theme.Space8).Children(func() {
		paths := d.selected()
		if len(d.paths) != 0 {
			blocked := rs.writeBlocked() || len(paths) == 0
			setButtonDisabled(textButton(c.Key("conflict-accept-ours"), p, locales.GitConflictAcceptOurs(), buttonNormal), blocked).
				OnClick(func() { w.resolveGitConflictsFor(rs, paths, resolveConflictOurs, false) })
			setButtonDisabled(textButton(c.Key("conflict-accept-theirs"), p, locales.GitConflictAcceptTheirs(), buttonNormal), blocked).
				OnClick(func() { w.resolveGitConflictsFor(rs, paths, resolveConflictTheirs, false) })
		}
		ui.Spacer(c)
		close := textButton(c.Key("conflict-close"), p, locales.ActionClose(), buttonNormal)
		close.OnClick(func() { w.git.conflictDialog = nil })
		if len(d.paths) == 0 {
			close.AutoFocus()
			if rs.integrationBlocked() && w.git.isActiveRepoState(rs) {
				setButtonDisabled(textButton(c.Key("op-continue"), p, locales.GitOpContinueNamed(operationName(rs.status.Operation.Kind)), buttonPrimary), rs.writeBlocked()).
					OnClick(w.continueGitOperation)
			}
			return
		}
		reason := w.conflictMergeReasonFor(rs, paths)
		gitConflictMergeButton(c, p, "conflict-merge", locales.GitConflictMerge(), reason, buttonPrimary, rs.writeBlocked(),
			func() { w.openSelectedConflict(d) })
	})
}
func gitConflictMergeButton(c *ui.Context, p *theme.Palette, key, label, reason string, style buttonKind, busy bool, run func()) {
	anchor := ui.Row(c.Key(key + "-tooltip")).Shrink(0)
	if reason != "" {
		anchor.Tooltip(reason)
	}
	anchor.Children(func() {
		setButtonDisabled(textButton(c.Key(key), p, label, style), reason != "" || busy).OnClick(run)
	})
}
