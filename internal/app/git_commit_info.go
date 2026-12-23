package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// gitCommitInfo is the popover with the details of one commit of the sidebar's
// graph. Its content comes from gitState.details; until then it is loading, or
// failed with err.
type gitCommitInfo struct {
	hash string
	open bool
	// row is the row of the graph that last built the popover, -1 for none.
	row int
	// built tells that this build pass shows the popover beside its commit.
	built bool
	err   string
	gen   uint64
}

func (w *Workbench) toggleCommitInfo(hash string) {
	g := &w.git
	info := &g.commitInfo
	if info.open && info.hash == hash {
		info.open = false
		return
	}
	gen := info.gen + 1
	*info = gitCommitInfo{hash: hash, open: true, row: -1, gen: gen}
	if _, ok := g.details[hash]; ok {
		return
	}
	w.readCommitDetail(hash, func(err error) {
		if err != nil && g.commitInfo.gen == gen {
			g.commitInfo.err = shortMessage(err)
		}
	})
}

// hideScrolledCommitInfo closes the popover once its commit was scrolled out
// of the graph, where the list may still build the row.
func (g *gitState) hideScrolledCommitInfo() {
	info := &g.commitInfo
	if first, last := g.historyList.Visible(); info.row >= 0 && first <= last && (info.row < first || info.row > last) {
		info.open = false
	}
}

// endCommitInfoPass closes a popover that the build pass left out: its commit
// is gone from the history, or the graph is no longer shown.
func (g *gitState) endCommitInfoPass() {
	info := &g.commitInfo
	info.open, info.built = info.open && info.built, false
}

// gitCommitInfoButton builds the details button of a commit row. Its room is
// always kept, so the row's text stays in place as the button comes and goes.
func (w *Workbench) gitCommitInfoButton(row ui.ListRow, p *theme.Palette, hash string, show bool) {
	c, info := row.Context, &w.git.commitInfo
	open := info.open && info.hash == hash
	ui.Box(c.Key("commit-info-slot")).Size(theme.TabCloseSize, theme.TabCloseSize).Shrink(0).Children(func() {
		if !show && !open {
			return
		}
		toggle := func() { w.toggleCommitInfo(hash) }
		// The graph takes Enter for its rows, so the button asks for it too.
		anchor := IconButton{Icon: icons.Info, Label: locales.GitCommitDetails(), Size: Compact, On: open}.
			Build(c.Key("commit-info")).Expanded(open).OnClick(toggle).OnShortcut(0, ui.KeyEnter, toggle)
		if !open {
			return
		}
		// Ahead of any tooltip, which would take the first Escape.
		dismiss := func() { info.open = false }
		anchor.OnShortcut(0, ui.KeyEscape, dismiss)
		info.row, info.built = row.Index, true
		ui.PopoverBase(c.Key("commit-info-panel"), anchor, &info.open, func(panel ui.Element) {
			stylePopover(c, p, panel, locales.GitCommitDetails(), theme.GitCommitInfoWidth).
				AttachTo(anchor, ui.AnchorTopEnd, ui.AnchorTopStart).MarginStart(theme.Space8).
				OnShortcut(0, ui.KeyEscape, dismiss)
			panel.Children(func() { w.gitCommitInfoContent(c, p, hash) })
		})
	})
}

func (w *Workbench) gitCommitInfoContent(c *ui.Context, p *theme.Palette, hash string) {
	detail, ok := w.git.details[hash]
	if !ok {
		if err := w.git.commitInfo.err; err != "" {
			ui.Text(c, err).FontSize(theme.FontSmall).TextColor(p.Deleted).MinWidth(0).Role(ui.RoleStatus)
		} else {
			ui.Text(c, locales.GitCommitLoading()).FontSize(theme.FontSmall).TextColor(p.Text2).Role(ui.RoleStatus)
		}
		return
	}
	ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, detail.Short).Font(theme.CodeFont).FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).
			TextColor(p.AccentText).SingleLine().Shrink(0).Tooltip(detail.Hash)
		IconButton{Icon: icons.Copy, Label: locales.GitCopyHash(), Size: Compact}.Build(c.Key("copy-hash")).
			OnClick(func() {
				w.services.WriteClipboard(detail.Hash)
				w.toast(locales.GitHashCopied(detail.Short))
			})
		ui.Spacer(c)
		ui.Text(c, relTime(detail.When, time.Now())).FontSize(theme.FontSmall).TextColor(p.Text2).SingleLine().Shrink(0)
		ui.Text(c, historyDisplayDate(detail.When)).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
	})
	author := detail.Author
	if detail.Email != "" {
		author += " <" + detail.Email + ">"
	}
	ui.Text(c, author).FontSize(theme.FontSmall).TextColor(p.Text2).MinWidth(0).Selectable()
	ui.Scroll(c.Key("commit-info-message")).MaxHeight(theme.GitCommitInfoBodyMax).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Shrink(0).Gap(theme.Space6).Padding(0, theme.ScrollbarGutter, 0, 0).Children(func() {
			ui.Text(c, detail.Subject).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).TextColor(p.Text).MinWidth(0).Selectable()
			if detail.Body != "" {
				ui.Text(c, detail.Body).FontSize(theme.FontUI).TextColor(p.Text).MinWidth(0).Selectable()
			}
		})
	})
	files := locales.GitCommitNoFiles()
	if len(detail.Files) > 0 {
		files = locales.GitCommitFilesCount(len(detail.Files))
	}
	ui.Text(c, files).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine()
}
