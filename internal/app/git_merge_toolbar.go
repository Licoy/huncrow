package app

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) gitMergeHeadings(c *ui.Context, p *theme.Palette, t *docTab) {
	m := t.merge
	labels := [3]string{conflictSideLabel(true, m.versions.OursLabel), locales.GitMergeResult(), conflictSideLabel(false, m.versions.TheirsLabel)}
	ui.Row(c.Key("merge-headings")).Shrink(0).Height(theme.PathBarHeight).AlignItems(ui.Center).
		BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
		for i, label := range labels {
			if i != 0 {
				ui.Box(c).Width(theme.MergeGutterWidth).Shrink(0)
			}
			ui.Text(c, label).Padding(0, theme.Space8).Grow(1).Basis(0).MinWidth(0).SingleLine().
				Tooltip(label).FontWeight(theme.WeightSemibold).TextColor(p.Text2)
		}
	})
}

func (w *Workbench) gitMergeToolbar(c *ui.Context, p *theme.Palette, t *docTab) {
	m := t.merge
	conflicts, changes := m.model.remaining()
	ui.Row(c.Key("merge-toolbar")).Shrink(0).Height(theme.PathBarHeight).AlignItems(ui.Center).
		Padding(0, theme.Space8).Gap(theme.Space4).Background(p.InsetChrome()).Children(func() {
		IconButton{Icon: icons.ChevronUp, Label: locales.GitMergePrev(), Keys: w.shortcut("merge.prevDifference"), Disabled: !m.hasDifferences()}.
			Build(c.Key("merge-prev")).OnClick(func() { m.navigate(-1) })
		IconButton{Icon: icons.ChevronDown, Label: locales.GitMergeNext(), Keys: w.shortcut("merge.nextDifference"), Disabled: !m.hasDifferences()}.
			Build(c.Key("merge-next")).OnClick(func() { m.navigate(1) })
		apply := IconButton{Icon: icons.Check, Label: locales.GitMergeNonConflicting(), Keys: w.shortcut("merge.applyNonConflicting"),
			Disabled: m.saving || changes == 0}.Build(c.Key("merge-apply-non-conflicting"))
		w.popupMenu(c, p, apply, popupMenuOptions{ID: "merge-non-conflicting-" + strconv.Itoa(t.id), At: ui.AnchorBottomStart, Self: ui.AnchorTopStart},
			func() []menuEntry { return w.mergeNonConflictingMenu(t) })
		IconButton{Icon: icons.MergeMagic, Label: locales.GitMergeMagic(), Keys: w.shortcut("merge.resolveSimple"),
			Disabled: m.saving || !m.model.canResolveSimple()}.Build(c.Key("merge-magic")).OnClick(func() { w.resolveSimpleMerge(t) })
		ui.Spacer(c)
		ui.Text(c, locales.GitMergeRemaining(conflicts, changes)).FontSize(theme.FontCaption).TextColor(p.Text2).SingleLine().MinWidth(0)
	})
}

func (w *Workbench) mergeNonConflictingMenu(t *docTab) []menuEntry {
	labels := [3]string{locales.GitMergeApplyOurs(), locales.GitMergeNonConflictingAll(), locales.GitMergeApplyTheirs()}
	entries := make([]menuEntry, 0, len(labels))
	for side, label := range labels {
		entries = append(entries, menuEntry{Label: label, Do: func() { w.applyNonConflictingMerge(t, side) }})
	}
	return entries
}

func (w *Workbench) gitMergeFooter(c *ui.Context, p *theme.Palette, t *docTab) {
	ui.Row(c.Key("merge-footer")).Shrink(0).AlignItems(ui.Center).Padding(theme.Space8).Gap(theme.Space6).
		BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(p.Line).Children(func() {
		blocked := !w.canResolveMerge(t)
		setButtonDisabled(textButton(c.Key("merge-accept-left"), p, locales.GitMergeAcceptLeft(), buttonNormal), blocked).
			OnClick(func() { w.acceptWholeMerge(t, resolveConflictOurs) })
		setButtonDisabled(textButton(c.Key("merge-accept-right"), p, locales.GitMergeAcceptRight(), buttonNormal), blocked).
			OnClick(func() { w.acceptWholeMerge(t, resolveConflictTheirs) })
		ui.Spacer(c)
		textButton(c.Key("merge-cancel"), p, locales.ActionCancel(), buttonNormal).OnClick(func() { w.askClose([]int{t.id}, nil) })
		setButtonDisabled(textButton(c.Key("merge-apply"), p, locales.GitMergeApply(), buttonPrimary), blocked).
			OnClick(func() { w.writeMergeResult(t, resolveConflictContent, false) })
	})
}

func (m *gitMergeTab) hasDifferences() bool {
	for _, b := range m.model.blocks {
		if b.kind != gitx.ChunkSame {
			return true
		}
	}
	return false
}

func (m *gitMergeTab) navigate(step int) {
	n := len(m.model.blocks)
	if n == 0 {
		return
	}
	index := m.active
	if index < 0 && step < 0 {
		index = 0
	}
	for range n {
		index = (index + step + n) % n
		if m.model.blocks[index].kind != gitx.ChunkSame {
			m.active, m.jump = index, true
			return
		}
	}
}

func (w *Workbench) applyNonConflictingMerge(t *docTab, side int) {
	if t != nil && t.merge != nil && !t.merge.saving {
		t.merge.model.applyNonConflicting(side)
		t.metaVer++
	}
}

func (w *Workbench) resolveSimpleMerge(t *docTab) {
	if t != nil && t.merge != nil && !t.merge.saving {
		t.merge.model.resolveSimple()
		t.metaVer++
	}
}

func (w *Workbench) navigateMerge(step int) {
	if t := w.activeTab(); t != nil && t.merge != nil {
		t.merge.navigate(step)
	}
}

func (w *Workbench) acceptActiveMerge(choice conflictResolution) {
	if t := w.activeTab(); t != nil && t.merge != nil {
		w.acceptWholeMerge(t, choice)
	}
}
