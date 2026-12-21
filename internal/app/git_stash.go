package app

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type gitStashViewState struct {
	items              []gitx.Stash
	tab                int
	expansion          string
	files              []gitx.CommitFile
	loading            bool
	err                string
	readGen, detailGen uint64
	list               ui.ScrollState
}

func (s *gitStashViewState) apply(items []gitx.Stash) {
	s.items = items
	if len(items) == 0 {
		s.tab = gitGraphTab
	}
	for _, item := range items {
		if item.Hash == s.expansion {
			return
		}
	}
	s.expansion, s.files, s.err, s.loading = "", nil, "", false
	s.detailGen++
}

func (w *Workbench) loadGitStash() {
	w.loadGitStashFor(w.git.repoState)
}

func (w *Workbench) loadGitStashFor(rs *repoState) {
	if rs == nil || rs.repo == nil || rs.ctx == nil {
		return
	}
	s := &rs.stash
	s.readGen++
	repo, ctx, gen, seq := rs.repo, rs.ctx, rs.gen, s.readGen
	go func() {
		items, err := repo.Stashes(ctx)
		w.updateRepo(rs, gen, func() {
			if s.readGen != seq {
				return
			}
			if err != nil && !errors.Is(err, context.Canceled) {
				w.logf(outputGit, true, locales.OutputGitCommandFailed("stash list", gitMessage(err)))
				return
			}
			s.apply(items)
		})
	}()
}

func stashIndex(ctx context.Context, repo *gitx.Repo, hash string) (int, error) {
	items, err := repo.Stashes(ctx)
	if err != nil {
		return 0, err
	}
	index := -1
	for _, item := range items {
		if item.Hash != hash {
			continue
		}
		if index >= 0 {
			return 0, errors.New(locales.GitStashChanged())
		}
		index = item.Index
	}
	if index < 0 {
		return 0, errors.New(locales.GitStashChanged())
	}
	return index, nil
}

func (w *Workbench) focusGitStash() {
	w.showView(viewGit)
	w.git.graphCollapsed = false
	w.git.stash.tab = gitStashTab
	w.git.stash.list.Y = 0
	w.git.stash.list.Handle.Focus()
}

func (w *Workbench) toggleStashFiles(item gitx.Stash) {
	rs := w.git.repoState
	s := &rs.stash
	s.detailGen++
	s.files, s.err, s.loading = nil, "", false
	if s.expansion == item.Hash {
		s.expansion = ""
		return
	}
	s.expansion, s.loading = item.Hash, true
	repo, ctx, gen, seq := rs.repo, rs.ctx, rs.gen, s.detailGen
	go func() {
		var files []gitx.CommitFile
		index, err := stashIndex(ctx, repo, item.Hash)
		if err == nil {
			files, err = repo.StashFiles(ctx, index)
		}
		w.updateRepo(rs, gen, func() {
			if seq != s.detailGen {
				return
			}
			s.files, s.loading = files, false
			if err != nil {
				s.err = gitMessage(err)
			}
		})
	}()
}

func (w *Workbench) gitStashPane(c *ui.Context, p *theme.Palette) {
	s := &w.git.stash
	ui.Scroll(c.Key("stash-section")).TrackScroll(&s.list).Focusable().Grow(1).MinHeight(0).
		Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).Gap(theme.Space2).
		AlignItems(ui.Stretch).Label(locales.GitStashSection()).Children(func() {
		for _, item := range s.items {
			ui.Column(c.Key(strconv.Itoa(item.Index) + "-" + item.Hash)).AlignItems(ui.Stretch).Children(func() {
				w.gitStashRow(c, p, item)
				if s.expansion == item.Hash {
					w.gitStashFiles(c, p, item)
				}
			})
		}
	})
}

func stashTitle(item gitx.Stash) string {
	if item.Message == "" {
		return locales.GitStashDefault()
	}
	return item.Message
}

func (w *Workbench) gitStashRow(c *ui.Context, p *theme.Palette, item gitx.Stash) {
	on := w.git.stash.expansion == item.Hash
	row := ui.Row(c.Key("stash-row")).Gap(theme.Space4).AlignItems(ui.Center).Radius(theme.RadiusS).Selected(on)
	if on {
		row.Background(p.Select)
	}
	row.Children(func() {
		title := stashTitle(item)
		meta := locales.GitBranchTip(item.Branch, relTime(item.When, time.Now()))
		button := ui.ButtonBase(c.Key("stash-expand")).Column().Grow(1).MinWidth(0).AlignItems(ui.Stretch).
			Padding(theme.Space4, theme.Space8).Radius(theme.RadiusS).Cursor(ui.CursorPointer).Expanded(on).Label(title).Description(meta)
		if !on && (button.Hovered() || button.Pressed()) {
			row.Background(p.Hover)
		}
		button.Children(func() { gitStashRowLabel(c, p, title, meta, on) })
		button.OnClick(func() { w.toggleStashFiles(item) })
		w.contextMenu(button, func() []menuEntry { return w.stashMenu(item) })
		more := IconButton{Icon: icons.More, Label: locales.GitBranchActions(title), Disabled: w.git.writeBlocked(), Size: Compact, On: on}.
			Build(c.Key("stash-actions"))
		w.popupMenu(c, p, more, popupMenuOptions{ID: "stash:" + item.Hash, At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd},
			func() []menuEntry { return w.stashMenu(item) })
	})
}

func gitStashRowLabel(c *ui.Context, p *theme.Palette, title, meta string, on bool) {
	icon, fg, muted := icons.ChevronRight, p.Text, p.Text3
	if on {
		icon, fg, muted = icons.ChevronDown, p.AccentText, p.AccentText
	}
	ui.Row(c).Gap(theme.Space8).Children(func() {
		ui.Icon(c, icon).FontSize(theme.IconSmall).TextColor(fg).Shrink(0)
		ui.Text(c, title).FontSize(theme.FontUI).TextColor(fg).SingleLine().MinWidth(0).Shrink(1)
	})
	ui.Text(c, meta).FontSize(theme.FontSmall).TextColor(muted).SingleLine().MinWidth(0)
}

func (w *Workbench) gitStashFiles(c *ui.Context, p *theme.Palette, item gitx.Stash) {
	s := &w.git.stash
	if s.loading || s.err != "" {
		msg := s.err
		if msg == "" {
			msg = locales.GitLoading()
		}
		ui.Text(c, msg).FontSize(theme.FontSmall).TextColor(p.Text2)
		return
	}
	ui.Column(c).Padding(0, 0, 0, theme.Space12).AlignItems(ui.Stretch).Children(func() {
		for _, file := range s.files {
			w.gitChangedFileButton(c.Key(file.Path), p, file).
				OnClick(func() { w.openStashDiff(item.Hash, file) })
		}
	})
}

func (w *Workbench) openStashForm(paths []string) {
	if len(paths) == 0 {
		w.openStashFormWith(w.defaultGitRepo(), nil, true)
		return
	}
	w.openStashFormWith(w.git.repoState, paths, false)
}

func (w *Workbench) openStashFormFor(rs *repoState, paths []string) {
	w.openStashFormWith(rs, paths, false)
}

func (w *Workbench) openStashFormWith(rs *repoState, paths []string, allowRepoSwitch bool) {
	if rs == nil {
		rs = w.git.repoState
	}
	multi := allowRepoSwitch && w.git.isMultiRepoOpen()
	if rs == nil || rs.repo == nil {
		return
	}
	if !multi && (rs.writeBlocked() || len(rs.status.Files) == 0) {
		return
	}
	var o gitx.StashOptions
	o.Paths = paths
	for _, p := range paths {
		o.IncludeUntracked = o.IncludeUntracked || rs.byRel[p].Index == '?'
	}
	title := locales.GitStashChangesTitle()
	if len(paths) != 0 {
		title = locales.GitStashSelectedTitle()
	}
	d := &formDialog{
		id:             "stash-dialog",
		title:          title,
		primary:        locales.GitStashSubmit(),
		repoSelectable: allowRepoSwitch,
		repoCheck:      func(cur *repoState) bool { return len(cur.status.Files) > 0 },
	}
	d.onRepoSwitch = func(_ *repoState) {
		d.err = ""
	}
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		w.gitFormRepoField(c, p, d)
		if d.repoSelectable && d.repo != nil && len(d.repo.status.Files) == 0 {
			ui.Text(c, locales.GitNoChanges()).FontSize(theme.FontSmall).TextColor(p.Text2)
		}
		d.field(c, p, "stash-message", locales.GitStashMessage(), &o.Message, true)
		d.check(c.Key("stash-keep-index"), p, locales.GitStashKeepIndex(), &o.KeepIndex, false)
		d.check(c.Key("stash-untracked"), p, locales.GitStashIncludeUntracked(), &o.IncludeUntracked, false)
	}
	d.submit = func() {
		opts := o
		w.submitGitForm(d, "stash push", false, func(ctx context.Context, repo *gitx.Repo) error {
			return repo.StashPush(ctx, opts)
		}, func() { w.toast(locales.GitStashDone()) })
	}
	w.showGitFormFor(rs, d)
}

func (w *Workbench) stashMenu(item gitx.Stash) []menuEntry {
	blocked := w.git.writeBlocked() || w.git.integrationBlocked()
	return []menuEntry{
		{Label: locales.GitStashApply(), Disabled: blocked, Do: func() { w.applyGitStash(item.Hash, false, false) }},
		{Label: locales.GitStashPop(), Disabled: blocked, Do: func() { w.applyGitStash(item.Hash, true, false) }},
		{Label: locales.GitStashRestoreIndex(), Disabled: blocked, Do: func() { w.applyGitStash(item.Hash, false, true) }},
		{Icon: icons.NewBranch, Label: locales.GitBranchFrom(), Disabled: blocked, Do: func() { w.branchFromStash(item.Hash) }},
		{Icon: icons.Delete, Label: locales.GitStashDrop(), Danger: true, Disabled: w.git.writeBlocked(), Do: func() { w.askDropStash(item) }},
	}
}

func (w *Workbench) applyGitStash(hash string, pop, restore bool) {
	rs := w.git.repoState
	w.startGitMutationFor(rs, "stash apply", true, func(ctx context.Context, repo *gitx.Repo) error {
		index, err := stashIndex(ctx, repo, hash)
		if err != nil {
			return err
		}
		return repo.StashApply(ctx, index, pop, restore)
	}, func(err error) {
		if !w.git.isActiveRepoState(rs) {
			return
		}
		if errors.Is(err, gitx.ErrStashConflict) {
			w.gitConflictToast(locales.GitStashConflict())
			return
		}
		message := locales.GitStashApplied()
		if pop {
			message = locales.GitStashPopped()
		}
		w.gitIntegrationDone(err, "stash apply", message)
	})
}

func (w *Workbench) branchFromStash(hash string) {
	var n refFormName
	d := &formDialog{id: "stash-branch-dialog", title: locales.GitBranchFromTitle(), primary: locales.GitCreateRef(),
		disabled: true, rules: []formRule{{&n.value, n.validation}}}
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		d.field(c, p, "stash-branch", locales.GitBranchName(), &n.value, true)
		n.check(w, d, "", false)
	}
	d.submit = func() {
		name := n.checked
		rs := d.repo
		if rs == nil {
			rs = w.git.repoState
		}
		d.running = w.startGitMutationFor(rs, "stash branch", true, func(ctx context.Context, repo *gitx.Repo) error {
			index, err := stashIndex(ctx, repo, hash)
			if err != nil {
				return err
			}
			return repo.StashBranch(ctx, index, name)
		}, func(err error) {
			d.running = false
			if !w.git.isActiveRepoState(rs) {
				return
			}
			if w.form == d {
				w.form = nil
			}
			w.gitIntegrationDone(err, "stash branch", locales.GitBranchCreated(name))
		})
	}
	w.showGitForm(d)
}
