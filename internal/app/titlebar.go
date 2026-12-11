package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// titleBarInlineMenuMinWidth is the narrowest window width on Windows and Linux
// at which the title bar shows inline text menu buttons beside the project
// switcher without crowding the centered omnibar. Narrower windows collapse
// the menu bar into a compact hamburger menu button.
const titleBarInlineMenuMinWidth = theme.OmniWidth + theme.TitleBarEndWidth + theme.LeftPanelWidth + theme.MenuMinWidth

// titleBar is the window's title bar, under the window controls: the menu bar
// on Windows/Linux, the project and branch switchers, the omnibar entry in the
// middle, and the update, GitHub and feedback buttons at the trailing end.
func (w *Workbench) titleBar(c *ui.Context, p *theme.Palette) {
	w.syncNativeAppMenu()
	bar := c.TitleBar()
	start := theme.Space14
	if bar.Left > 0 {
		start = bar.Left + theme.Space6
	}
	end := theme.Space10 + bar.Right
	winW, winH := c.Size()
	titleBarH := max(theme.TitleBarHeight, bar.Height)
	ui.Row(c).Height(titleBarH).Shrink(0).Padding(0, end, 0, start).Gap(theme.Space2).
		Background(p.Chrome).BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).
		DragWindow().Children(func() {
		if w.goos != "darwin" {
			w.titleBarMenu(c, p, winW, winH, titleBarH)
		}
		project := switcher(c.Key("project"), p, icons.Project, locales.TitleSwitchProject(), func() {
			name := w.projectName()
			if name == "" {
				name = locales.TitleNoFolder()
			}
			ui.Text(c, name).FontWeight(theme.WeightSemibold).SingleLine()
		})
		project.OnClick(w.toggleProjects)
		w.projectPanel(c, p, project)
		if rs := w.statusRepo(); rs != nil && rs.repo != nil && rs.loaded || w.branches.open {
			ui.Text(c, locales.TitlePathSeparator()).TextColor(p.Text3).Margin(0, theme.Space1)
			dirty := rs != nil && len(rs.status.Files) > 0
			div := w.git.branchSync
			branch := switcher(c.Key("branch"), p, icons.Branch, locales.TitleSwitchBranch(), func() {
				name := ""
				if rs != nil {
					name = w.repoBranchEntryLabelFor(rs, branchDisplayLabel(rs.status))
				}
				if name == "" {
					name = locales.TitleSwitchBranch()
				}
				ui.Text(c, name).MinWidth(0).Shrink(1).SingleLine()
				if dirty {
					ui.Text(c, locales.TitleUncommittedMarker()).FontSize(theme.FontCaption).TextColor(p.Text3)
				}
				if div.diverged {
					ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
				}
			})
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
		}
		ui.Row(c).Grow(1).MinWidth(0).Justify(ui.Center).Padding(0, theme.Space12).Children(func() {
			entry := omnibar(c.Key("omnibar"), p, w.shortcut("omnibar.files"))
			entry.OnClick(func() { w.openOmni("") })
			w.omniPanel(c, p, entry)
		})
		ownControls := w.drawsWindowControls()
		endButtons := float32(3)
		if ownControls {
			endButtons += 3
		}
		ui.Row(c).Width(theme.TitleBarEndWidth).MinWidth(theme.IconButtonSmall*endButtons + theme.Space2*(endButtons-1)).
			Shrink(1).Justify(ui.End).AlignItems(ui.Center).Gap(theme.Space2).Children(func() {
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
	if winW < titleBarInlineMenuMinWidth {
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
		ui.Text(c, label).FontSize(theme.FontUI).TextColor(color).SingleLine()
	})
	return b
}

// switcher is a title bar button showing what it switches, which opens its
// picker.
func switcher(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, content func()) ui.Element {
	b := ui.ButtonBase(c).Height(theme.SwitcherHeight).Padding(0, theme.Space8).Gap(theme.Space5).
		Radius(theme.RadiusS).Label(label).Tooltip(label).Cursor(ui.CursorPointer)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
	}
	b.FontSize(theme.FontUI).TextColor(p.Text).Children(func() {
		ui.Icon(c, icon).FontSize(theme.SwitcherIcon).TextColor(p.Text3)
		content()
		ui.Icon(c, icons.ChevronDown).FontSize(theme.SwitcherIcon).TextColor(p.Text3)
	})
	return b
}

// omnibar is the entry of the omnibar, which opens it.
func omnibar(c *ui.Context, p *theme.Palette, keys Shortcut) ui.Element {
	b := ui.ButtonBase(c).Size(theme.OmniWidth, theme.OmniHeight).MinWidth(0).Shrink(1).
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
