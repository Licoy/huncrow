package app

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// formDialog owns a modal form's input, validation, and submission lifecycle.
// Its body builds controls against persistent state owned by the caller.
type formDialog struct {
	id, title, primary string
	wide, danger       bool
	repoBound          bool
	repo               *repoState
	repoGen            uint64
	repoKey            string
	repoSelectable     bool
	repoCheck          func(*repoState) bool
	onRepoSwitch       func(*repoState)
	focusPrimary       bool
	modSubmit          bool
	noEnterSubmit      bool
	open, running      bool
	disabled           bool
	err, progress      string
	rules              []formRule
	edited             map[*string]bool
	attempted          bool
	body               func(*ui.Context, *theme.Palette, *formDialog)
	footerLeft         func(*ui.Context, *theme.Palette, *formDialog)
	submit, cancel     func()
	cancelRunning      func()
	available          func() bool
	cancelLabel        string
	submitKey          string
	generation         uint64
}

type formRule struct {
	value *string
	check func() string
}

func (w *Workbench) showForm(d *formDialog) {
	if w.form != nil && w.form != d && w.form.running {
		return
	}
	d.open = true
	w.form = d
}

func (d *formDialog) canSubmit() bool {
	return d.submit != nil && !d.running && !d.disabled && (d.available == nil || d.available()) && d.validation(false) == ""
}

func (d *formDialog) trySubmit() {
	if d.running || d.submit == nil {
		return
	}
	d.attempted = true
	if d.canSubmit() {
		d.submit()
	}
}

func (d *formDialog) validation(visibleOnly bool) string {
	for _, rule := range d.rules {
		if !visibleOnly || d.attempted || d.edited[rule.value] {
			if message := rule.check(); message != "" {
				return message
			}
		}
	}
	return ""
}

func (d *formDialog) edit(value *string) {
	if d.edited == nil {
		d.edited = make(map[*string]bool)
	}
	d.edited[value] = true
}

func (w *Workbench) dismissForm(d *formDialog) {
	if w.form != d {
		return
	}
	if d.running {
		d.open = true
		if d.cancelRunning != nil {
			d.cancelRunning()
		}
		return
	}
	w.form = nil
	if d.cancel != nil {
		d.cancel()
	}
}

func (w *Workbench) formView(c *ui.Context, p *theme.Palette) {
	d := w.form
	if d == nil {
		return
	}
	width := theme.DialogWidth
	if d.wide {
		width = theme.GitWideDialogWidth
	}
	ui.DialogBase(c.Key(d.id), &d.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(width).MaxWidthPercent(theme.SetupDialogMaxWidthPercent).
			MaxHeightPercent(theme.DialogMaxHeightPercent).Column().Padding(theme.Space20).Gap(theme.Space10).AlignItems(ui.Stretch).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).Label(d.title)
		if d.modSubmit {
			if key := w.shortcut("git.submitPush"); key.Single {
				panel.OnShortcut(key.Mods, key.Key, func() { w.run("git.submitPush") })
			}
		}
		panel.Children(func() {
			ui.Text(c, d.title).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).TextColor(p.Text)
			d.body(c, p, d)
			message := d.err
			if message == "" {
				message = d.validation(true)
			}
			if message != "" {
				ui.Text(c, message).FontSize(theme.FontUI).TextColor(p.Deleted)
			}
			if d.progress != "" {
				ui.Text(c, d.progress).FontSize(theme.FontSmall).TextColor(p.Text2).SingleLine()
			}
			w.formButtons(c, p, d)
		})
		if d.submit != nil && !d.modSubmit && !d.noEnterSubmit && !d.danger && panel.OverlayShortcut(0, ui.KeyEnter) {
			d.trySubmit()
		}
	})
	if !d.open {
		w.dismissForm(d)
	}
}

func (w *Workbench) formButtons(c *ui.Context, p *theme.Palette, d *formDialog) {
	ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Margin(theme.Space6, 0, 0, 0).Children(func() {
		if d.footerLeft != nil {
			ui.Row(c.Key("form-footer-left")).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
				d.footerLeft(c, p, d)
			})
		} else {
			ui.Spacer(c)
		}
		label := d.cancelLabel
		if label == "" {
			label = locales.ActionCancel()
		}
		cancel := textButton(c.Key("form-cancel"), p, label, buttonNormal).Shrink(0)
		setButtonDisabled(cancel, d.running && d.cancelRunning == nil).OnClick(func() { w.dismissForm(d) })
		if d.danger {
			cancel.AutoFocus()
		}
		if d.submit == nil {
			return
		}
		kind, primary := buttonPrimary, d.primary
		if d.danger {
			kind = buttonDanger
		}
		if d.running {
			primary = locales.GitFormWorking()
		}
		key := d.submitKey
		if key == "" {
			key = "form-submit"
		}
		button := setButtonDisabled(textButton(c.Key(key), p, primary, kind).Shrink(0), !d.canSubmit())
		button.OnClick(d.trySubmit)
		if d.focusPrimary && !d.danger {
			button.AutoFocus()
		}
	})
}

func (d *formDialog) input(c *ui.Context, p *theme.Palette, label string, value *string, focus bool) ui.Element {
	in := withEditMenu(c, ui.TextInputBase(c, value), nil).Height(theme.ButtonHeight).MinWidth(0).Grow(1).
		Padding(0, theme.Space8).Radius(theme.RadiusM).Background(p.Base).Border(theme.Hairline, p.Line).
		FontSize(theme.FontUI).TextColor(p.Text).CaretColor(p.Accent).PlaceholderColor(p.Text3).
		Label(label).Disabled(d.running)
	if focus && !d.danger {
		in.AutoFocus()
	}
	if in.Changed() {
		d.edit(value)
	}
	return in
}

func (d *formDialog) field(c *ui.Context, p *theme.Palette, key, label string, value *string, focus bool, example ...string) {
	ui.Column(c.Key(key)).AlignItems(ui.Stretch).Gap(theme.Space4).Children(func() {
		ui.Text(c, label).FontSize(theme.FontSmall).TextColor(p.Text2)
		d.input(c.Key("input"), p, label, value, focus).Placeholder(firstOr(example, "")).OnSubmit(d.trySubmit)
	})
}

func (d *formDialog) check(c *ui.Context, p *theme.Palette, label string, value *bool, disabled bool) ui.Element {
	box := dialogCheck(c, p, label, value, disabled || d.running)
	if !d.modSubmit && !d.noEnterSubmit && !d.danger && d.submit != nil {
		box.OnShortcut(0, ui.KeyEnter, d.trySubmit)
	}
	return box
}

// dialogCheck is a check box with its label, as dialogs show them.
func dialogCheck(c *ui.Context, p *theme.Palette, label string, value *bool, disabled bool) ui.Element {
	box := ui.CheckboxBase(c, value).Row().Gap(theme.Space8).Height(theme.ButtonHeight).Label(label)
	setButtonDisabled(box, disabled)
	box.Children(func() {
		color := p.Text
		if disabled {
			color = p.Text3
		}
		mark := ui.Box(c).Size(theme.CheckSize, theme.CheckSize).Center().Radius(theme.RadiusS).
			Background(p.Base).Border(theme.Hairline, p.Line)
		if box.Hovered() && !disabled {
			mark.Background(p.Hover)
		}
		if *value {
			mark.Background(p.Select).BorderColor(p.Accent)
			mark.Children(func() {
				ui.Icon(c, icons.Check).FontSize(theme.IconSmall).TextColor(p.AccentText)
			})
		}
		ui.Text(c, label).FontSize(theme.FontUI).TextColor(color)
	})
	return box
}

func formRequired(value string) string {
	if strings.TrimSpace(value) == "" {
		return locales.GitFieldRequired()
	}
	return ""
}

func requiredField(value *string) formRule {
	return formRule{value, func() string { return formRequired(*value) }}
}

// gitFormRead returns results only while their originating form and repository
// are current. A newer read invalidates the old form generation.
func gitFormRead[T any](w *Workbench, d *formDialog, read func(*gitx.Repo, context.Context) (T, error), apply func(T, error)) {
	d.generation++
	rs := d.repo
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil || rs.repo == nil {
		return
	}
	seq, gen := d.generation, rs.gen
	ctx, repo := rs.ctx, rs.repo
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		result, err := read(repo, ctx)
		w.update(func() {
			if w.gitFormCurrentFor(d, rs, seq, gen) {
				apply(result, err)
			}
		})
	}()
}

func (w *Workbench) gitFormCurrent(d *formDialog, seq, gen uint64) bool {
	return w.gitFormCurrentFor(d, w.git.repoState, seq, gen)
}

func (w *Workbench) gitFormCurrentFor(d *formDialog, rs *repoState, seq, gen uint64) bool {
	if d.repo != nil {
		return w.form == d && d.open && d.repo == rs && d.generation == seq && w.git.repoValid(rs, gen)
	}
	return w.form == d && d.open && d.generation == seq && w.git.repoIsCurrent(rs, gen)
}

func (w *Workbench) bindGitFormRepo(d *formDialog, rs *repoState) {
	if rs == nil {
		rs = w.defaultGitRepo()
	}
	d.repoBound = true
	d.repo = rs
	if rs != nil {
		d.repoGen = rs.gen
		d.repoKey = gitLogRepoKey(rs)
	} else {
		d.repoGen = 0
		d.repoKey = ""
	}
	d.generation++
	d.available = func() bool {
		cur := d.repo
		if cur == nil || !w.git.repoValid(cur, d.repoGen) || cur.repo == nil || cur.writeBlocked() {
			return false
		}
		if d.repoCheck != nil && !d.repoCheck(cur) {
			return false
		}
		return true
	}
}

// switchGitFormRepo switches a repo-selectable form dialog to next, updating
// its repoBound target and availability checks, invalidating in-flight reads
// from the previous repository, and invoking onRepoSwitch.
func (w *Workbench) switchGitFormRepo(d *formDialog, next *repoState) bool {
	if d == nil || !d.repoSelectable || d.running || next == nil || next.closed || next.repo == nil || next == d.repo {
		return false
	}
	w.bindGitFormRepo(d, next)
	if d.onRepoSwitch != nil {
		d.onRepoSwitch(next)
	}
	return true
}

// gitFormRepoField renders the repository selector dropdown at the top of a
// repo-selectable form dialog when two or more repositories are open.
func (w *Workbench) gitFormRepoField(c *ui.Context, p *theme.Palette, d *formDialog) {
	if d == nil || !d.repoSelectable {
		return
	}
	open := w.git.orderedOpenRepos()
	if len(open) < 2 {
		return
	}
	cur := d.repo
	if cur == nil {
		cur = w.defaultGitRepo()
	}
	curKey := gitLogRepoKey(cur)
	if d.repoKey == "" {
		d.repoKey = curKey
	}
	byKey := make(map[string]*repoState, len(open))
	for _, rs := range open {
		byKey[gitLogRepoKey(rs)] = rs
	}
	if _, ok := byKey[d.repoKey]; !ok && curKey != "" {
		d.repoKey = curKey
	}
	label := locales.GitLogRepo()
	ui.Column(c.Key("git-form-repo-field")).AlignItems(ui.Stretch).Gap(theme.Space4).Children(func() {
		ui.Text(c, label).FontSize(theme.FontSmall).TextColor(p.Text2)
		sel := ui.SelectBase(c.Key("git-form-repo-select"), &d.repoKey)
		sel.Trigger.FillWidth().Height(theme.ButtonHeight).Padding(0, theme.Space10).Gap(theme.Space6).
			Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).Label(label)
		setButtonDisabled(sel.Trigger, d.running)
		if d.running {
			sel.SetOpen(false)
		} else if sel.Trigger.Hovered() {
			sel.Trigger.Background(p.Hover.Over(p.Elev))
		}
		shown := byKey[d.repoKey]
		if shown == nil {
			shown = cur
		}
		sel.Trigger.Children(func() {
			if shown != nil {
				ui.Icon(c, repoIcon(shown.target)).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
				ui.Text(c, shown.displayName()).FontSize(theme.FontUI).TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1)
				if rel := repoRelLabel(shown.target); rel != "" {
					ui.Text(c, rel).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(2)
				}
			}
			ui.Spacer(c)
			ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
		})
		sel.Popup(func(panel ui.Element) {
			theme.ShadowPopover.On(panel, p).Margin(theme.Space4, 0, 0, 0).
				Padding(theme.Space4).Radius(theme.RadiusL).Background(p.Elev).Border(theme.Hairline, p.Line)
			ui.Scroll(c).MaxHeight(theme.DialogListMax).AlignItems(ui.Stretch).Children(func() {
				for _, rs := range open {
					k := gitLogRepoKey(rs)
					selected := k == d.repoKey
					item := sel.Item(k).Height(theme.OmniRowHeight).Padding(0, theme.Space10).Gap(theme.Space6).
						Radius(theme.RadiusS).Cursor(ui.CursorPointer)
					color, iconColor, relColor := p.Text, p.Text3, p.Text3
					switch {
					case selected && item.Highlighted():
						item.Background(p.Hover.Over(p.Select))
						color, iconColor, relColor = p.AccentText, p.AccentText, p.AccentText
					case selected:
						item.Background(p.Select)
						color, iconColor, relColor = p.AccentText, p.AccentText, p.AccentText
					case item.Highlighted():
						item.Background(p.Hover)
					}
					item.Children(func() {
						ui.Icon(c, repoIcon(rs.target)).FontSize(theme.IconSmall).TextColor(iconColor).Shrink(0)
						ui.Text(c, rs.displayName()).FontSize(theme.FontUI).TextColor(color).SingleLine().MinWidth(0).Shrink(1)
						if rel := repoRelLabel(rs.target); rel != "" {
							ui.Text(c, rel).FontSize(theme.FontCaption).TextColor(relColor).SingleLine().MinWidth(0).Shrink(2)
						}
					})
				}
			})
		})
		sel.Trigger.OnChange(func() {
			if next := byKey[d.repoKey]; next != nil {
				w.switchGitFormRepo(d, next)
			}
		})
	})
}

func (w *Workbench) showGitForm(d *formDialog) {
	if d.repoSelectable {
		w.bindGitFormRepo(d, w.defaultGitRepo())
		w.showForm(d)
		return
	}
	rs := w.git.repoState
	d.repoBound = true
	d.repo = rs
	d.repoGen = rs.gen
	d.repoKey = gitLogRepoKey(rs)
	d.available = func() bool { return w.git.isActiveRepoState(rs) && rs.repo != nil && !rs.writeBlocked() }
	w.showForm(d)
}

func (w *Workbench) showGitFormFor(rs *repoState, d *formDialog) {
	if d.repoSelectable {
		w.bindGitFormRepo(d, rs)
		w.showForm(d)
		return
	}
	if rs == nil || rs == w.git.repoState {
		w.showGitForm(d)
		return
	}
	gen := rs.gen
	d.repoBound = true
	d.repo = rs
	d.repoGen = gen
	d.repoKey = gitLogRepoKey(rs)
	d.available = func() bool { return w.git.repoValid(rs, gen) && rs.repo != nil && !rs.writeBlocked() }
	w.showForm(d)
}

func (w *Workbench) submitGitForm(d *formDialog, command string, integration bool, op gitMutation, done func()) {
	d.err = ""
	rs := d.repo
	if rs == nil {
		rs = w.git.repoState
	}
	gen := rs.gen
	d.running = w.startGitMutationFor(rs, command, integration, op, func(err error) {
		d.running = false
		if !w.git.repoValid(rs, gen) {
			return
		}
		if err != nil {
			d.err = gitMessage(err)
			w.gitFailed(err, command)
			return
		}
		if w.form == d {
			w.form = nil
		}
		done()
	})
}
