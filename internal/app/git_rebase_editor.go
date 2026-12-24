package app

import (
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type gitRebaseEditor struct {
	repo            *repoState
	repoGen         uint64
	base, head      string
	original, steps []gitx.RebaseStep
	details         map[string]gitx.LogCommit
	list            ui.ListState
	table           ui.Handle
	dialog          *formDialog
}

type gitRebaseAction struct {
	id   string
	name func() string
	icon *ui.SVG
}

var gitRebaseActions = [...]gitRebaseAction{
	{"rebase.pick", locales.GitLogRebasePick, icons.Check},
	{"rebase.reword", locales.GitLogRebaseReword, icons.KindText},
	{"rebase.edit", locales.GitLogRebaseEdit, icons.Edit},
	{"rebase.squash", locales.GitLogRebaseSquash, icons.MergeApplyOurs},
	{"rebase.fixup", locales.GitLogRebaseFixup, icons.MergeApplyTheirs},
	{"rebase.drop", locales.GitLogRebaseDrop, icons.Delete},
}

func (e *gitRebaseEditor) selected() int {
	i := *keyboardRows(&e.list)
	if i < 0 || i >= len(e.steps) {
		return -1
	}
	return i
}

func (e *gitRebaseEditor) set(i int, action gitx.RebaseAction) {
	if i < 0 || i >= len(e.steps) || e.steps[i].Action == action {
		return
	}
	step := &e.steps[i]
	step.Action, step.Message = action, ""
	if e.dialog != nil {
		e.dialog.err = ""
	}
}

func (e *gitRebaseEditor) move(from, to int) {
	if from < 0 || from >= len(e.steps) || to < 0 || to >= len(e.steps) || from == to {
		return
	}
	step := e.steps[from]
	if from < to {
		copy(e.steps[from:to], e.steps[from+1:to+1])
	} else {
		copy(e.steps[to+1:from+1], e.steps[to:from])
	}
	e.steps[to] = step
	if e.dialog != nil {
		e.dialog.err = ""
	}
	*keyboardRows(&e.list) = to
	e.list.ScrollIntoView(to)
}

func (e *gitRebaseEditor) canEdit(i int) bool {
	if i < 0 || i >= len(e.steps) {
		return false
	}
	switch e.steps[i].Action {
	case gitx.RebaseReword:
		return true
	case gitx.RebaseSquash:
		for _, step := range e.steps[i+1:] {
			switch step.Action {
			case gitx.RebaseSquash:
				return false
			case gitx.RebaseFixup, gitx.RebaseDrop:
			default:
				return true
			}
		}
		return true
	default:
		return false
	}
}

func (e *gitRebaseEditor) validation() string {
	havePrevious := false
	for i, step := range e.steps {
		switch step.Action {
		case gitx.RebaseDrop:
			continue
		case gitx.RebaseSquash, gitx.RebaseFixup:
			if !havePrevious {
				return locales.GitLogRebaseFirst()
			}
			if step.Message != "" && !e.canEdit(i) {
				return locales.GitLogRebaseSquashLast()
			}
		case gitx.RebaseReword:
			if formRequired(step.Message) != "" {
				return locales.GitCommitNeedsMessage()
			}
		}
		havePrevious = true
	}
	return ""
}

func (e *gitRebaseEditor) allDropped() bool {
	return len(e.steps) > 0 && !slices.ContainsFunc(e.steps, func(step gitx.RebaseStep) bool { return step.Action != gitx.RebaseDrop })
}

func (e *gitRebaseEditor) unchanged() bool { return slices.Equal(e.steps, e.original) }

func (w *Workbench) gitRebaseBody(c *ui.Context, p *theme.Palette, e *gitRebaseEditor) {
	if len(e.steps) == 0 {
		if e.dialog.err == "" {
			ui.Text(c, locales.GitGraphLoading()).FontSize(theme.FontUI).TextColor(p.Text2)
		}
		return
	}
	ui.Text(c, locales.GitLogRebaseOrder()).FontSize(theme.FontCaption).TextColor(p.Text2)
	w.gitRebaseTools(c, p, e)
	ui.Row(c.Key("rebase-columns")).Height(theme.GitRowHeight).Gap(theme.Space6).Background(p.InsetChrome()).Children(func() {
		gitLogCell(c, p.Text2, locales.GitLogRebaseAction(), theme.GitRebaseActionWidth).Shrink(0)
		gitLogCell(c, p.Text2, locales.GitLogHash(), theme.GitLogHashWidth)
		gitLogCell(c, p.Text2, locales.GitLogSubject(), 0).Basis(0)
		gitLogCell(c, p.Text2, locales.GitLogAuthor(), theme.GitLogAuthorWidth)
	})
	e.list.Reorder = func(rows []int, to int) {
		if len(rows) != 1 {
			return
		}
		if to > rows[0] {
			to--
		}
		e.move(rows[0], to)
	}
	listTheme(c, p).Grow(0).Shrink(0).Basis(theme.GitRebaseListHeight).Children(func() {
		list := ui.List(c.Key("rebase-table"), &e.list, len(e.steps)).Bind(&e.table).Grow(1).MinHeight(0).
			AutoFocus().Label(locales.GitLogRebaseTitle()).ItemKey(func(i int) any { return e.steps[i].Hash })
		w.gitScopedKeys(c, &e.table, "rebaseFocus")
		list.OnShortcut(0, ui.KeyEnter, func() { w.editGitRebaseMessage(e, e.selected()) })
		list.Rows(func(row ui.ListRow) { w.gitRebaseRow(row, p, e) })
	})
	switch {
	case e.validation() != "":
		ui.Text(c, e.validation()).FontSize(theme.FontCaption).TextColor(p.Deleted)
	case e.allDropped():
		ui.Text(c, locales.GitLogRebaseAllDropped()).FontSize(theme.FontCaption).TextColor(p.Warning)
	case e.unchanged():
		ui.Text(c, locales.GitLogRebaseNoChanges()).FontSize(theme.FontCaption).TextColor(p.Text2)
	}
}

func (w *Workbench) gitRebaseTools(c *ui.Context, p *theme.Palette, e *gitRebaseEditor) {
	ui.Row(c.Key("rebase-tools")).Gap(theme.Space4).Children(func() {
		i := e.selected()
		for j, item := range gitRebaseActions {
			action := gitx.RebaseAction(j)
			IconButton{Icon: item.icon, Label: item.name(), Keys: w.shortcut(item.id), Danger: action == gitx.RebaseDrop,
				Disabled: i < 0, On: i >= 0 && e.steps[i].Action == action}.Build(c.Key(item.id)).OnClick(func() { w.run(item.id) })
		}
		separator(c, p)
		for _, item := range []struct {
			id       string
			icon     *ui.SVG
			disabled bool
		}{
			{"rebase.moveUp", icons.ChevronUp, i <= 0}, {"rebase.moveDown", icons.ChevronDown, i < 0 || i+1 >= len(e.steps)},
		} {
			IconButton{Icon: item.icon, Label: actionName(item.id), Keys: w.shortcut(item.id), Disabled: item.disabled}.
				Build(c.Key(item.id)).OnClick(func() { w.run(item.id) })
		}
	})
}

func gitRebaseColor(p *theme.Palette, action gitx.RebaseAction) ui.Color {
	switch action {
	case gitx.RebasePick:
		return p.Added
	case gitx.RebaseReword, gitx.RebaseEdit:
		return p.Modified
	case gitx.RebaseSquash, gitx.RebaseFixup:
		return p.Warning
	case gitx.RebaseDrop:
		return p.Deleted
	default:
		return p.Text
	}
}

func (w *Workbench) gitRebaseRow(row ui.ListRow, p *theme.Palette, e *gitRebaseEditor) {
	step := e.steps[row.Index]
	info := e.details[step.Hash]
	c := row.Context
	line := ui.Row(c.Key("rebase-row-" + step.Hash)).Height(theme.GitGraphRowHeight).Gap(theme.Space6).Cursor(ui.CursorPointer)
	color := p.Text
	tint := gitRebaseColor(p, step.Action)
	switch {
	case step.Action == gitx.RebaseDrop:
		color, tint = p.Text3, p.Text3
	case row.Selected():
		color = p.AccentText
		tint = p.AccentText
	}
	line.Children(func() {
		a := gitRebaseActions[step.Action]
		id := "rebase-action-" + step.Hash
		actionPalette := *p
		actionPalette.Text = color
		btn := branchMenuButton(c.Key(id), &actionPalette, menuEntry{Icon: a.icon, Label: a.name(), Tint: tint}).
			Width(theme.GitRebaseActionWidth).Height(theme.GitGraphRowHeight).Shrink(0).Background(ui.Transparent)
		w.popupMenu(c, p, btn, popupMenuOptions{ID: id, At: ui.AnchorBottomStart, Self: ui.AnchorTopStart}, func() []menuEntry {
			entries := make([]menuEntry, 0, len(gitRebaseActions))
			for j, item := range gitRebaseActions {
				action := gitx.RebaseAction(j)
				entries = append(entries, menuEntry{Icon: item.icon, Label: item.name(), Checked: action == step.Action, Tint: gitRebaseColor(p, action),
					Do: func() {
						i := slices.IndexFunc(e.steps, func(v gitx.RebaseStep) bool { return v.Hash == step.Hash })
						e.set(i, action)
						if i >= 0 {
							*keyboardRows(&e.list) = i
						}
					}})
			}
			return entries
		})
		gitLogCell(c, color, gitLogShort(step.Hash), theme.GitLogHashWidth).Font(theme.CodeFont)
		subject := gitLogCell(c, color, info.Subject, 0).Basis(0).Tooltip(info.Subject)
		if step.Action == gitx.RebaseSquash || step.Action == gitx.RebaseFixup {
			subject.Padding(0, 0, 0, theme.GitRebaseSubjectIndent)
		}
		gitLogCell(c, color, info.Author, theme.GitLogAuthorWidth)
	})
	if line.RowDoubleClicked() {
		w.editGitRebaseMessage(e, row.Index)
	}
}

func (e *gitRebaseEditor) saveMessage(hash, message string) {
	for i, step := range e.steps {
		if step.Hash == hash {
			e.steps[i].Message = message
			if e.dialog != nil {
				e.dialog.err = ""
			}
			return
		}
	}
}
