package app

import (
	"math"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// titleBar is the window's title bar, under the window controls: the menu bar
// on Windows/Linux, the project and branch switchers, the omnibar entry in the
// middle, and the update, GitHub and feedback buttons at the trailing end.
//
// The items on either side of the entry share the rest of the bar evenly, so
// that the entry sits in the middle of the window. Where one side needs more
// than its half, the entry moves aside, then narrows, and only then do the
// names of the switchers get cut.
func (w *Workbench) titleBar(c *ui.Context, p *theme.Palette) {
	w.syncNativeAppMenu()
	bar := c.TitleBar()
	start := theme.Space14
	if bar.Left > 0 {
		start = bar.Left + theme.Space6
	}
	ownControls := w.drawsWindowControls()
	endButtons := float32(3)
	if ownControls {
		endButtons += 3
	}
	end := theme.Space10 + bar.Right
	endW := end + theme.IconButtonSmall*endButtons + theme.Space2*(endButtons-1)
	side := max(start, end)
	winW, winH := c.Size()
	titleBarH := max(theme.TitleBarHeight, bar.Height)
	ui.Row(c).Height(titleBarH).Shrink(0).
		Background(p.FrameFill()).BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).
		DragWindow().Children(func() {
		// Both sides grow from the same basis, no less than their paddings,
		// to the same width. Without a minimum of its own, this one is at
		// least as wide as its content, or as its maximum where the content
		// is wider.
		ui.Row(c).Grow(1).Basis(side).MaxWidth(winW-endW-theme.OmniMinWidth-2*theme.Space12).
			Padding(0, 0, 0, start).Gap(theme.Space2).Children(func() {
			if w.goos != "darwin" {
				w.titleBarMenu(c, p, winW, winH, titleBarH)
			}
			w.titleBarSwitchers(c, p)
		})
		entry := omnibar(c.Key("omnibar"), p, w.shortcut("omnibar.files")).Margin(0, theme.Space12)
		entry.OnClick(func() { w.openOmni("") })
		w.omniPanel(c, p, entry)
		ui.Row(c).Grow(1).Basis(side).MinWidth(endW).Padding(0, end, 0, 0).
			Justify(ui.End).Gap(theme.Space2).Children(func() {
			w.updateButton().Build(c.Key("title-update")).OnClick(func() { w.run(actionCheckUpdates) })
			IconButton{
				Icon:  icons.GitHub,
				Label: menuActionGitHub(),
			}.Build(c.Key("title-github")).OnClick(w.openGitHub)
			w.titleBarFeedback(c, p)
			if ownControls {
				w.titleBarWindowControls(c)
			}
		})
	})
}

// titleBarSwitchers are the project switcher, and the branch switcher in a
// Git repository.
func (w *Workbench) titleBarSwitchers(c *ui.Context, p *theme.Palette) {
	name := w.projectName()
	if name == "" {
		name = locales.TitleNoFolder()
	}
	project := switcher{
		Icon: icons.Project, Label: locales.TitleSwitchProject(),
		Name: name, Weight: theme.WeightSemibold,
	}.Build(c.Key("project"), p)
	project.OnClick(w.toggleProjects)
	w.projectPanel(c, p, project)
	rs := w.statusRepo()
	if (rs == nil || rs.repo == nil || !rs.loaded) && !w.branches.open {
		return
	}
	ui.Text(c, locales.TitlePathSeparator()).TextColor(p.Text3).Margin(0, theme.Space1).Shrink(0)
	dirty := rs != nil && len(rs.status.Files) > 0
	div := w.git.branchSync
	name = ""
	if rs != nil {
		name = w.repoBranchEntryLabelFor(rs, branchDisplayLabel(rs.status))
	}
	if name == "" {
		name = locales.TitleSwitchBranch()
	}
	branch := switcher{
		Icon: icons.Branch, Label: locales.TitleSwitchBranch(), Name: name,
		Marks: func() {
			if dirty {
				ui.Text(c, locales.TitleUncommittedMarker()).FontSize(theme.FontCaption).TextColor(p.Text3).Shrink(0)
			}
			if div.diverged {
				ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
			}
		},
	}.Build(c.Key("branch"), p)
	switch {
	case div.diverged && dirty:
		branch.Tooltip(locales.GitBranchDivergedTooltip(div.tooltip))
		branch.Description(locales.TitleUncommitted() + ". " + locales.GitBranchDivergedTooltip(div.tooltip))
	case div.diverged:
		branch.Tooltip(locales.GitBranchDivergedTooltip(div.tooltip))
		branch.Description(locales.GitBranchDivergedTooltip(div.tooltip))
	case dirty:
		branch.Description(locales.TitleUncommitted())
	}
	branch.OnClick(func() { w.toggleBranchesFor(rs) })
	w.branchPanel(c, p, branch)
	w.gitLogWorktreeMenu(c, p, true)
}

// titleBarFeedbackMenuID is the popup menu of the title bar's feedback button.
const titleBarFeedbackMenuID = "title-feedback-menu"

// titleBarFeedback is the feedback button beside GitHub: its menu opens the
// GitHub issues or the users' QQ group.
func (w *Workbench) titleBarFeedback(c *ui.Context, p *theme.Palette) {
	open := !w.menu.ctx && w.menu.id == titleBarFeedbackMenuID
	btn := IconButton{Icon: icons.Feedback, Label: locales.TitleFeedback(), On: open}.Build(c.Key("title-feedback"))
	w.popupMenu(c, p, btn, popupMenuOptions{
		ID:        titleBarFeedbackMenuID,
		At:        ui.AnchorBottomEnd,
		Self:      ui.AnchorTopEnd,
		MarginTop: theme.Space4,
	}, func() []menuEntry {
		return []menuEntry{
			{Icon: icons.GitHub, Label: locales.TitleFeedbackGitHub(), Do: func() { w.services.OpenURL(huncrowIssuesURL) }},
			{Icon: icons.QQGroup, Label: locales.TitleFeedbackQQGroup(), Do: func() { w.services.OpenURL(huncrowQQGroupURL) }},
		}
	})
}

// drawsWindowControls reports whether the title bar draws the window
// controls itself: on Windows, where windowOptions hides the system's so
// that they match the icon buttons beside them.
func (w *Workbench) drawsWindowControls() bool { return w.goos == "windows" }

// titleBarWindowControls draws minimize, maximize or restore, and close as
// icon buttons, spaced and colored as the title bar's other buttons. The
// maximize button keeps Windows 11's snap layouts, and close asks the window
// to close as the system's button does, so unsaved tabs still prompt.
func (w *Workbench) titleBarWindowControls(c *ui.Context) {
	IconButton{
		Icon:  icons.WindowMinimize,
		Label: locales.TitleWindowMinimize(),
	}.Build(c.Key("title-minimize")).OnClick(func() {
		if w.win != nil {
			w.win.Minimize()
		}
	})
	maxIcon, maxLabel := icons.WindowMaximize, locales.TitleWindowMaximize()
	if w.win != nil && w.win.IsMaximized() {
		maxIcon, maxLabel = icons.WindowRestore, locales.TitleWindowRestore()
	}
	IconButton{
		Icon:  maxIcon,
		Label: maxLabel,
	}.Build(c.Key("title-maximize")).MaximizeButton().OnClick(func() {
		if w.win != nil {
			w.win.ToggleMaximize()
		}
	})
	IconButton{
		Icon:  icons.WindowClose,
		Label: locales.TitleWindowClose(),
	}.Build(c.Key("title-close")).OnClick(func() {
		if w.win != nil {
			w.win.Close()
		}
	})
}

// titleBarMenu renders the VS Code-style application menu bar in the title bar
// on Windows and Linux: inline menu buttons on wide windows, collapsing to a
// compact hamburger button on narrower windows.
func (w *Workbench) titleBarMenu(c *ui.Context, p *theme.Palette, winW, winH, titleBarH float32) {
	menuMaxH := max(theme.BottomPanelMin, winH-titleBarH-theme.Space24)
	if winW < theme.TitleBarMenuMinWidth {
		open := !w.menu.ctx && w.menu.id == titleBarHamburgerMenuID
		btn := IconButton{
			Icon:  icons.Menu,
			Label: menuBarLabel(),
			On:    open,
		}.Build(c.Key("menubar-hamburger"))
		w.popupMenu(c, p, btn, popupMenuOptions{
			ID:        titleBarHamburgerMenuID,
			At:        ui.AnchorBottomStart,
			Self:      ui.AnchorTopStart,
			MarginTop: theme.Space4,
			MaxHeight: menuMaxH,
		}, w.titleBarHamburgerEntries)
		return
	}

	sections := w.titleBarMenuSections()
	anyBarOpen := !w.menu.ctx && strings.HasPrefix(w.menu.id, titleBarMenuIDPrefix) && w.menu.id != titleBarHamburgerMenuID
	buttons := make([]ui.Element, len(sections))
	ui.Row(c).Shrink(0).Gap(theme.Space2).AlignItems(ui.Center).
		Role(ui.RoleToolbar).Label(menuBarLabel()).Children(func() {
		for i, sec := range sections {
			menuID := titleBarMenuIDPrefix + sec.id
			open := !w.menu.ctx && w.menu.id == menuID
			b := titleBarMenuButton(c.Key("menubar-"+sec.id), p, sec.label, open)
			buttons[i] = b
			if anyBarOpen && !open {
				switch {
				case b.Clicked():
					// Close the previously open menu before popupMenu runs so
					// only the clicked menu binds panelHandle in this frame.
					w.closePopupMenu()
				case b.Hovered():
					w.openAnchoredMenu(menuID, nil)
					c.Invalidate()
				}
			}
		}
	})
	for i, sec := range sections {
		w.popupMenu(c, p, buttons[i], popupMenuOptions{
			ID:        titleBarMenuIDPrefix + sec.id,
			At:        ui.AnchorBottomStart,
			Self:      ui.AnchorTopStart,
			MarginTop: theme.Space4,
			MaxHeight: menuMaxH,
		}, sec.build)
	}
	separator(c, p)
}

// titleBarMenuButton renders one compact top-level menu trigger in the title
// bar on Windows and Linux.
func titleBarMenuButton(c *ui.Context, p *theme.Palette, label string, open bool) ui.Element {
	b := ui.ButtonBase(c).Height(theme.SwitcherHeight).Shrink(0).Padding(0, theme.Space6).
		Radius(theme.RadiusS).Role(ui.RoleMenuButton).Label(label).Cursor(ui.CursorPointer)
	color := p.Text2
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
		color = p.Text
	}
	if open {
		color = p.AccentText
	}
	b.Children(func() {
		// Never cut, so that the title bar makes room for the whole label.
		ui.Text(c, label).FontSize(theme.FontUI).TextColor(color).NoWrap()
	})
	return b
}

// switcher is a title bar button showing the name of what it switches, which
// opens its picker.
type switcher struct {
	Icon        *ui.SVG
	Label, Name string
	Weight      int
	// Marks, when set, builds what follows the name.
	Marks func()
}

func (s switcher) Build(c *ui.Context, p *theme.Palette) ui.Element {
	b := ui.ButtonBase(c).Height(theme.SwitcherHeight).Padding(0, theme.Space8).Gap(theme.Space5).
		Radius(theme.RadiusS).Label(s.Label).Tooltip(s.Label).Cursor(ui.CursorPointer)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
	}
	// The name asks for its whole width, for the title bar to make room for
	// it, and only a long one gives some up.
	nameW, _ := c.MeasureText(0, ui.Span{Text: s.Name, Size: theme.FontUI, Weight: s.Weight})
	if nameW > theme.SwitcherNameMin {
		b.Shrink(1).MinWidth(theme.SwitcherNameMin + 2*(theme.Space8+theme.SwitcherIcon+theme.Space5))
	} else {
		b.Shrink(0)
	}
	b.FontSize(theme.FontUI).TextColor(p.Text).Children(func() {
		ui.Icon(c, s.Icon).FontSize(theme.SwitcherIcon).TextColor(p.Text3)
		name := ui.Text(c, s.Name).Width(float32(math.Ceil(float64(nameW)))).MinWidth(0).SingleLine()
		if s.Weight != 0 {
			name.FontWeight(s.Weight)
		}
		if s.Marks != nil {
			s.Marks()
		}
		ui.Icon(c, icons.ChevronDown).FontSize(theme.SwitcherIcon).TextColor(p.Text3)
	})
	return b
}

// omnibar is the entry of the omnibar, which opens it.
func omnibar(c *ui.Context, p *theme.Palette, keys Shortcut) ui.Element {
	b := ui.ButtonBase(c).Size(theme.OmniWidth, theme.OmniHeight).MinWidth(theme.OmniMinWidth).Shrink(1).
		Padding(0, theme.Space5, 0, theme.Space10).Gap(theme.Space8).Radius(theme.RadiusM).
		Background(p.Base).Border(theme.Hairline, p.Line).Label(locales.OmnibarPlaceholder()).
		Cursor(ui.CursorPointer)
	if keys.Single {
		b.KeyShortcuts(keys.Mods, keys.Key)
	}
	if b.Hovered() {
		b.Background(p.Hover.Over(p.Base))
	}
	b.FontSize(theme.FontUI).TextColor(p.Text3).Children(func() {
		ui.Icon(c, icons.Search)
		ui.Text(c, locales.OmnibarPlaceholder()).Grow(1).MinWidth(0).SingleLine()
		if !keys.IsZero() {
			kbd(c, p, keys.Text)
		}
	})
	return b
}

// kbd is a key cap showing a shortcut.
func kbd(c *ui.Context, p *theme.Palette, keys string) {
	ui.Row(c).Padding(0, theme.Space5).Radius(theme.RadiusS).Background(p.Chrome).
		Border(theme.Hairline, p.Line).BorderWidth(theme.Hairline, theme.Hairline, theme.KbdBottomWidth, theme.Hairline).
		Children(func() {
			ui.Text(c, formatMenuShortcut(keys)).FontSize(theme.FontKbd).TextColor(p.Text2).SingleLine()
		})
}
