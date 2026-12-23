package app

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) openCommitOptions() {
	w.showView(viewGit)
	w.git.commitEditor.optionsOpen = true
	w.git.commitEditor.messagePicker = nil
}

func commitPopover(c *ui.Context, p *theme.Palette, anchor ui.Element, open *bool, label string, width float32, content func(ui.Element)) {
	ui.PopoverBase(c, anchor, open, func(panel ui.Element) {
		stylePopover(c, p, panel, label, width).AttachTo(anchor, ui.AnchorTopEnd, ui.AnchorBottomEnd).
			Margin(0, 0, theme.Space4, 0)
		panel.Children(func() { content(panel) })
	})
}

func stylePopover(c *ui.Context, p *theme.Palette, panel ui.Element, label string, width float32) ui.Element {
	winW, _ := c.Size()
	return theme.ShadowPopover.On(panel, p).Width(min(width, winW-2*theme.Space8)).
		Column().Padding(theme.Space10).Gap(theme.Space6).AlignItems(ui.Stretch).
		Radius(theme.RadiusL).Background(p.Elev).Border(theme.Hairline, p.Line).Label(label)
}

func gitOverlayTooltip(c *ui.Context, p *theme.Palette, anchor ui.Element, label string) {
	ui.TooltipBase(c, anchor, func(panel ui.Element) {
		width, _ := c.Size()
		panel.MaxWidth(min(theme.MenuMaxWidth, width-2*theme.Space8)).Padding(theme.Space4, theme.Space8).
			Radius(theme.RadiusS).Background(p.Elev).Border(theme.Hairline, p.Line).
			FontSize(theme.FontSmall).TextColor(p.Text).Children(func() { ui.Text(c, label) })
	})
}

func (w *Workbench) commitOptionsButton(c *ui.Context, p *theme.Palette) {
	g, s := &w.git, &w.git.commitEditor
	anchor := IconButton{Icon: icons.Settings, Label: locales.GitCommitOptions(), Framed: true,
		On: s.optionsOpen, Disabled: g.writeBlocked() || g.integrationBlocked()}.
		Build(c.Key("commit-options")).OnClick(func() {
		if s.optionsOpen {
			s.optionsOpen = false
			return
		}
		w.openCommitOptions()
	})
	commitPopover(c.Key("commit-options-panel"), p, anchor, &s.optionsOpen, locales.GitCommitOptions(), theme.GitCommitOptionsWidth, func(_ ui.Element) {
		w.commitOptionsContent(c, p)
	})
}

func (w *Workbench) commitOptionsContent(c *ui.Context, p *theme.Palette) {
	g, s := &w.git, &w.git.commitEditor
	prefs, form := &g.commitOptions, &s.optionsForm
	plan := g.commitPlan()
	multiTargets := len(plan.targets) > 1
	targetRepo := g.repoState
	if len(plan.targets) == 1 && plan.targets[0].repo != nil {
		targetRepo = plan.targets[0].repo
	}
	amend := !multiTargets && prefs.Amend
	signoff := commitPreference(prefs.Signoff, w.set.GitSignoff)
	canAmend := !multiTargets && (plan.canAmend || prefs.Amend)
	var amendCheck ui.Element
	amendRow := ui.Column(c.Key("commit-amend-row")).AlignItems(ui.Stretch)
	amendRow.Children(func() {
		amendCheck = form.check(c.Key("commit-amend"), p, locales.GitAmend(), &amend, !canAmend).
			OnClick(func() { w.setCommitAmend(amend) })
		if multiTargets && plan.amendReason != "" {
			amendCheck.Description(plan.amendReason)
		}
	})
	if multiTargets && plan.amendReason != "" {
		gitOverlayTooltip(c.Key("commit-amend-tooltip"), p, amendRow, plan.amendReason)
	}
	signoffCheck := form.check(c.Key("commit-signoff"), p, locales.GitCommitSignoff(), &signoff, false).
		OnClick(func() { prefs.Signoff = setCommitPreference(signoff) })
	if canAmend {
		amendCheck.AutoFocus()
	} else {
		signoffCheck.AutoFocus()
	}
	sign := s.signReady && commitPreference(prefs.Sign, s.signDefault || w.set.GitCommitSign)
	signRow := ui.Column(c.Key("commit-sign-row")).AlignItems(ui.Stretch)
	signRow.Children(func() {
		check := form.check(c.Key("commit-sign"), p, locales.GitCommitSign(), &sign, !s.signReady).
			OnClick(func() { prefs.Sign = setCommitPreference(sign) })
		if !s.signReady {
			check.Description(locales.GitCommitSignUnavailable())
		}
	})
	if !s.signReady {
		gitOverlayTooltip(c.Key("commit-sign-tooltip"), p, signRow, locales.GitCommitSignUnavailable())
	}
	form.check(c.Key("commit-no-verify"), p, locales.GitCommitNoVerify(), &prefs.NoVerify, false)
	form.field(c, p, "commit-author", locales.GitCommitAuthor(), &prefs.Author, false, locales.GitCommitAuthorPlaceholder())
	rule := commitAuthorRule(&prefs.Author)
	if message := rule.check(); message != "" && (form.attempted || form.edited[&prefs.Author]) {
		ui.Text(c, message).FontSize(theme.FontSmall).TextColor(p.Deleted)
	}
	if amend {
		now := prefs.AuthorNow
		form.check(c.Key("commit-author-date"), p, locales.GitCommitAuthorNow(), &now, false).
			OnClick(func() { prefs.AuthorNow = now })
		switch {
		case prefs.AuthorNow:
			ui.Text(c, locales.GitCommitUseCurrentDate()).FontSize(theme.FontSmall).TextColor(p.Text2)
		case targetRepo != nil && targetRepo.hasLast:
			date := historyDisplayDate(targetRepo.last.When)
			ui.Text(c, locales.GitCommitKeepAuthorDate(date)).FontSize(theme.FontSmall).TextColor(p.Text2)
		}
	}
}

func (w *Workbench) commitAuthorBadge(c *ui.Context, p *theme.Palette) {
	author := strings.TrimSpace(w.git.commitOptions.Author)
	if author == "" || w.git.integrationBlocked() {
		return
	}
	ui.Row(c.Key("commit-author-badge")).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, locales.GitCommitAuthorBadge(author)).FontSize(theme.FontSmall).TextColor(p.AccentText).SingleLine().MinWidth(0).Shrink(1).
			Background(p.Select).Radius(theme.RadiusS).Padding(theme.Space2, theme.Space6)
		IconButton{Icon: icons.Close, Label: locales.GitCommitClearAuthor(), Size: Compact}.Build(c.Key("commit-clear-author")).
			OnClick(func() { w.git.commitOptions.Author = "" })
	})
}

type commitMessagePicker struct {
	open    bool
	query   string
	built   string
	visible []string
	list    ui.ListState
}

func (w *Workbench) openCommitMessageHistory() {
	g := &w.git
	if g.repo == nil || g.integrationBlocked() {
		return
	}
	w.showView(viewGit)
	g.commitEditor.optionsOpen = false
	if g.commitEditor.messagePicker != nil {
		g.commitEditor.messagePicker = nil
		return
	}
	g.commitEditor.messagePicker = &commitMessagePicker{open: true}
	w.loadCommitEditor()
}

func (d *commitMessagePicker) filter(messages []string) {
	query := strings.ToLower(strings.TrimSpace(d.query))
	var visible []string
	for _, msg := range messages {
		if strings.Contains(strings.ToLower(msg), query) {
			visible = append(visible, msg)
		}
	}
	if d.built == query && slices.Equal(d.visible, visible) {
		return
	}
	keyboardRows(&d.list)
	if len(d.visible) == 0 || query != d.built {
		d.list.Choose(0)
		d.list.ScrollTo(0, ui.Start)
	} else {
		// Git can replace a session row with the same message plus trailers.
		indexOf := func(message string) int {
			key := commitHistoryKey(message)
			return slices.IndexFunc(visible, func(candidate string) bool { return commitHistoryKey(candidate) == key })
		}
		first, _ := d.list.Visible()
		if first >= 0 && first < len(d.visible) {
			if row := indexOf(d.visible[first]); row >= 0 && row != first {
				d.list.ScrollTo(row, ui.Start)
			}
		}
		if old := *d.list.Selected; old >= 0 && old < len(d.visible) {
			*d.list.Selected = max(0, indexOf(d.visible[old]))
		}
	}
	d.visible, d.built = visible, query
}

func (w *Workbench) commitHistoryButton(c *ui.Context, p *theme.Palette) {
	g, s := &w.git, &w.git.commitEditor
	anchor := IconButton{Icon: icons.Recent, Label: locales.GitCommitHistory(), Keys: w.shortcut("git.commitMessageHistory"),
		Framed: true, On: s.messagePicker != nil, Disabled: g.integrationBlocked()}.
		Build(c.Key("commit-history")).OnClick(w.openCommitMessageHistory)
	d := s.messagePicker
	if d == nil {
		return
	}
	d.filter(mergeCommitHistory(s.local, s.recent))
	commitPopover(c.Key("commit-history-panel"), p, anchor, &d.open, locales.GitCommitHistory(), theme.GitCommitHistoryWidth, func(panel ui.Element) {
		w.commitHistoryContent(c, p, d)
		if s.loading && len(d.visible) == 0 {
			ui.Text(c, locales.GitLoading()).FontSize(theme.FontSmall).TextColor(p.Text2)
		} else if len(d.visible) == 0 {
			ui.Text(c, locales.GitCommitHistoryEmpty()).FontSize(theme.FontSmall).TextColor(p.Text2)
		}
	})
	if !d.open {
		s.messagePicker = nil
		g.focusMsg = true
	}
}

func (w *Workbench) commitHistoryContent(c *ui.Context, p *theme.Palette, d *commitMessagePicker) {
	s := &w.git.commitEditor
	submit := func() {
		if d.list.Selected != nil && *d.list.Selected >= 0 && *d.list.Selected < len(d.visible) {
			w.git.chooseCommitMessage(d.visible[*d.list.Selected])
			d.open = false
		}
	}
	move := func(step int) {
		if len(d.visible) != 0 && d.list.Selected != nil {
			i := (*d.list.Selected + step + len(d.visible)) % len(d.visible)
			d.list.Choose(i)
			d.list.ScrollIntoView(i)
		}
	}
	(&formDialog{}).input(c.Key("commit-history-search"), p, locales.GitCommitHistorySearch(), &d.query, true).
		Grow(0).Shrink(0).Basis(theme.ButtonHeight).Placeholder(locales.GitCommitHistoryPlaceholder()).
		OnChange(func() { d.filter(mergeCommitHistory(s.local, s.recent)) }).
		OnShortcut(0, ui.KeyUp, func() { move(-1) }).OnShortcut(0, ui.KeyDown, func() { move(1) }).OnSubmit(submit)
	if len(d.visible) == 0 {
		return
	}
	visible := d.visible
	height := min(theme.GitRevisionListHeight, float32(len(visible))*theme.GitRowHeight)
	listTheme(c, p).Grow(0).Shrink(0).Basis(height).Children(func() {
		ui.List(c.Key("commit-history-list"), &d.list, len(visible)).Grow(1).MinHeight(0).
			ItemKey(func(i int) any { return commitHistoryKey(visible[i]) }).OnSubmit(submit).
			Rows(func(row ui.ListRow) {
				text := visible[row.Index]
				color := p.Text
				if row.Selected() {
					color = p.AccentText
				}
				ui.Text(row.Context, text).SingleLine().Height(theme.GitRowHeight).Padding(0, theme.Space6).
					MinWidth(0).FontSize(theme.FontUI).TextColor(color).Cursor(ui.CursorPointer)
			})
	})
}
