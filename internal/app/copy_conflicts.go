package app

import (
	"context"
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// copyAsk is a copy waiting for the user to say what to do about the names
// its folder already has, one after the other.
type copyAsk struct {
	plan *workspace.CopyPlan
	dir  string
	gen  uint64
	// choices are those made so far: the dialog asks about the next one.
	choices []workspace.ConflictChoice
	// applyRest is the dialog's check box, and rest the choice made with it.
	applyRest bool
	rest      *workspace.ConflictChoice
	run       func([]workspace.ConflictChoice)
	open      bool
}

func (req *copyAsk) current() workspace.CopyConflict { return req.plan.Conflicts[len(req.choices)] }

// answer notes the choice for the conflict asked about, and for those after
// it that need no question, and reports whether all have one.
func (req *copyAsk) answer(choice workspace.ConflictChoice) bool {
	req.choices = append(req.choices, choice)
	if req.applyRest {
		req.rest = &choice
	}
	req.applyRest = false
	for len(req.choices) < len(req.plan.Conflicts) && !req.asks(len(req.choices)) {
		req.choices = append(req.choices, *req.rest)
	}
	return len(req.choices) == len(req.plan.Conflicts)
}

// asks reports whether conflict i needs a question: what cannot be replaced
// is asked about even when the rest is to be replaced.
func (req *copyAsk) asks(i int) bool {
	return req.rest == nil || *req.rest == workspace.ConflictReplace && req.plan.Conflicts[i].Blocked
}

// others counts the conflicts still to ask about after the current one.
func (req *copyAsk) others() int {
	n := 0
	for i := len(req.choices) + 1; i < len(req.plan.Conflicts); i++ {
		if req.asks(i) {
			n++
		}
	}
	return n
}

// copyInto copies srcs into dir in the background, as plan plans it, asking
// first about names taken there. changing are the paths it reserves, and done
// follows the paths copied on the main thread.
func (w *Workbench) copyInto(srcs []string, dir string, changing []string,
	plan func(context.Context, []string, string) (*workspace.CopyPlan, error), done func(copied []string, err error),
) {
	finish := w.beginFileChange(changing)
	if finish == nil {
		return
	}
	gen, ctx := w.wsGen, w.workspaceOpContext()
	go func() {
		p, err := plan(ctx, srcs, dir)
		var copied []string
		if err == nil && len(p.Conflicts) == 0 {
			copied, err = p.Run(ctx, nil)
		}
		w.update(func() {
			defer finish()
			switch {
			case gen != w.wsGen || w.shutDown:
			case err == nil && len(p.Conflicts) > 0:
				w.askCopyConflicts(p, dir, func(choices []workspace.ConflictChoice) {
					w.runCopy(p, choices, dir, changing, done)
				})
			default:
				done(copied, err)
			}
		})
	}()
}

func (w *Workbench) runCopy(p *workspace.CopyPlan, choices []workspace.ConflictChoice, dir string, changing []string, done func([]string, error)) {
	finish := w.beginFileChange(changing)
	if finish == nil {
		return
	}
	gen, ctx := w.wsGen, w.workspaceOpContext()
	go func() {
		copied, err := p.Run(ctx, choices)
		w.update(func() {
			defer finish()
			if gen != w.wsGen || w.shutDown {
				return
			}
			style := w.pathStyle()
			for i, c := range p.Conflicts {
				if choices[i] == workspace.ConflictReplace {
					w.replacedOnDisk(style.Join(dir, style.Base(c.Target)))
				}
			}
			done(copied, err)
		})
	}()
}

// replacedOnDisk forgets what was known of the entry at path, as another one
// took its place. Tabs in it load again, or keep their unsaved changes as a
// conflict with the disk.
func (w *Workbench) replacedOnDisk(path string) {
	style := w.pathStyle()
	w.clearProblemsUnder(path)
	w.tree.forgetWithStyle(style, path)
	for _, t := range w.tabs {
		if insideWithStyle(style, t.path, path) {
			w.check(t)
		}
	}
}

// askCopyConflicts asks about each conflict of plan, then runs run with the
// choices, unless the user cancels.
func (w *Workbench) askCopyConflicts(plan *workspace.CopyPlan, dir string, run func([]workspace.ConflictChoice)) {
	if w.copyAsk != nil {
		w.toast(locales.FileOperationBusy())
		return
	}
	w.copyAsk = &copyAsk{plan: plan, dir: dir, gen: w.wsGen, run: run, open: true}
}

func (w *Workbench) answerCopyConflict(req *copyAsk, choice workspace.ConflictChoice) {
	if w.copyAsk != req || !req.answer(choice) {
		return
	}
	w.copyAsk = nil
	req.run(req.choices)
}

// copyConflictDialog asks what to do about a name the folder copied into
// already has: Replace, Skip, Keep Both, or Cancel, which has the focus.
func (w *Workbench) copyConflictDialog(c *ui.Context, p *theme.Palette) {
	req := w.copyAsk
	if req == nil {
		return
	}
	if req.gen != w.wsGen || w.ws == nil {
		w.copyAsk = nil
		return
	}
	conflict := req.current()
	style := w.pathStyle()
	path := style.Join(req.dir, style.Base(conflict.Target))
	title := locales.CopyConflictTitle(style.Base(path), style.Base(req.dir))
	ui.DialogBase(c.Key("copy-conflict"), &req.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.DialogWidth).MaxWidthPercent(theme.SetupDialogMaxWidthPercent).
			Padding(theme.Space20).Gap(theme.Space8).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(ui.RoleAlertDialog).Label(title)
		panel.Children(func() {
			ui.Text(c, title).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).TextColor(p.Text)
			if n := len(req.plan.Conflicts); n > 1 {
				ui.Text(c, locales.CopyConflictPosition(len(req.choices)+1, n)).FontSize(theme.FontSmall).TextColor(p.Text3)
			}
			ui.Text(c, w.copyConflictHint(conflict)).FontSize(theme.FontUI).TextColor(p.Text2)
			if !conflict.Blocked && w.unsavedUnder(path) {
				ui.Text(c, locales.CopyConflictUnsaved()).FontSize(theme.FontUI).TextColor(p.Warning)
			}
			if n := req.others(); n > 0 {
				dialogCheck(c.Key("copy-conflict-rest"), p, locales.CopyConflictApplyRest(n), &req.applyRest, false)
			}
			ui.Row(c).Gap(theme.Space8).Margin(theme.Space12, 0, 0, 0).Children(func() {
				choose := func(key, label string, kind buttonKind, choice workspace.ConflictChoice) ui.Element {
					return textButton(c.Key(key), p, label, kind).OnClick(func() { w.answerCopyConflict(req, choice) })
				}
				if !conflict.Blocked {
					choose("copy-conflict-replace", locales.CopyConflictReplace(), buttonDanger, workspace.ConflictReplace)
				}
				ui.Spacer(c)
				// A new button for each question takes the focus back from the
				// one that answered the last.
				textButton(c.Key("copy-conflict-cancel-"+strconv.Itoa(len(req.choices))), p, locales.ActionCancel(), buttonNormal).
					AutoFocus().OnClick(func() { w.copyAsk = nil })
				choose("copy-conflict-skip", locales.CopyConflictSkip(), buttonNormal, workspace.ConflictSkip)
				choose("copy-conflict-keep", locales.CopyConflictKeepBoth(), buttonPrimary, workspace.ConflictKeepBoth)
			})
		})
	})
	if !req.open && w.copyAsk == req {
		w.copyAsk = nil
	}
}

func (w *Workbench) copyConflictHint(conflict workspace.CopyConflict) string {
	switch remote := w.isRemote(); {
	case conflict.Blocked && remote:
		return locales.CopyConflictRemoteBlocked()
	case conflict.Blocked:
		return locales.CopyConflictBlocked()
	case remote:
		return locales.CopyConflictRemoteHint()
	case conflict.SourceIsDir || conflict.TargetIsDir:
		return locales.CopyConflictFolderHint()
	}
	return locales.CopyConflictHint()
}

func (w *Workbench) unsavedUnder(path string) bool {
	style := w.pathStyle()
	return slices.ContainsFunc(w.tabs, func(t *docTab) bool { return t.dirty() && insideWithStyle(style, t.path, path) })
}
