package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// leftPanel is the left panel, width wide: a head with the view's title
// and actions, and the view.
func (w *Workbench) leftPanel(c *ui.Context, p *theme.Palette, width float32) {
	ui.Column(c).Width(width).Shrink(0).MinHeight(0).AlignItems(ui.Stretch).Background(p.Base).
		Role(ui.RoleComplementary).Children(func() {
		ui.Row(c).Height(theme.DockHeadHeight).Shrink(0).Padding(0, theme.Space8, 0, theme.Space10).Gap(theme.Space4).
			Children(func() {
				ui.Text(c, w.viewTitle()).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).
					TextColor(p.Text).Padding(0, 0, 0, theme.Space4).SingleLine()
				ui.Spacer(c)
				ui.Row(c).Children(func() { w.viewActions(c, p) })
			})
		switch w.view {
		case viewFiles:
			w.filesView(c, p)
		case viewSearch:
			w.searchView(c, p)
		case viewGit:
			w.gitView(c, p)
		}
	})
}

func (w *Workbench) viewTitle() string {
	switch w.view {
	case viewSearch:
		return locales.ViewSearch()
	case viewGit:
		return locales.ViewGit()
	}
	return locales.ViewFiles()
}

// viewActions are the buttons of the left panel's head, for its view.
func (w *Workbench) viewActions(c *ui.Context, p *theme.Palette) {
	type action struct {
		key   string
		icon  *ui.SVG
		label string
		keys  Shortcut
		do    func()
	}
	var actions []action
	switch w.view {
	case viewFiles:
		if w.ws == nil {
			return
		}
		actions = []action{
			{"files-new-file", icons.NewFile, locales.ActionNewFile(), w.shortcut("tree.newFile"), func() { w.startCreate(false) }},
			{"files-new-folder", icons.NewFolder, locales.ActionNewFolder(), Shortcut{}, func() { w.startCreate(true) }},
			{"files-refresh", icons.Refresh, locales.ActionTreeRefresh(), w.shortcut(actionTreeRefresh), w.refreshFileTree},
			{"files-collapse", icons.CollapseAll, locales.ActionCollapseAll(), Shortcut{}, w.collapseAll},
		}
	case viewSearch:
		actions = []action{
			{"search-refresh", icons.Refresh, locales.ActionRefresh(), Shortcut{}, w.runSearch},
			{"search-clear", icons.Clear, locales.ActionClearResults(), Shortcut{}, w.clearSearch},
		}
	case viewGit:
		IconButton{Icon: icons.Refresh, Label: locales.ActionRefresh(), Disabled: w.git.repo == nil}.
			Build(c.Key("git-refresh")).OnClick(w.refreshGit)
		moreBtn := IconButton{Icon: icons.More, Label: locales.ActionMore()}.Build(c.Key("git-more"))
		w.popupMenu(c, p, moreBtn, popupMenuOptions{
			ID:        "git-more",
			At:        ui.AnchorBottomEnd,
			Self:      ui.AnchorTopEnd,
			MarginTop: theme.Space4,
			MaxHeight: theme.MenuMaxHeight,
		}, w.gitMenuEntries)
		return
	}
	for _, a := range actions {
		b := IconButton{Icon: a.icon, Label: a.label, Keys: a.keys}.Build(c.Key(a.key))
		if a.do != nil {
			b.OnClick(a.do)
		}
	}
}

// emptyState fills the rest of a panel with what it shows once it has
// content.
func emptyState(c *ui.Context, p *theme.Palette, icon *ui.SVG, title, hint string) {
	ui.Column(c).Grow(1).MinHeight(0).Center().Gap(theme.Space6).Padding(theme.Space24).Children(func() {
		ui.Icon(c, icon).FontSize(theme.EmptyIconSize).TextColor(p.Text3).Margin(0, 0, theme.Space4, 0)
		ui.Text(c, title).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).TextColor(p.Text2).TextAlign(ui.Center)
		ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(p.Text3).TextAlign(ui.Center)
	})
}

func keyboardRows(list *ui.ListState) *int {
	if list.Selected == nil {
		selected := -1
		list.Selected = &selected
	}
	return list.Selected
}

func listTheme(c *ui.Context, p *theme.Palette) ui.Element {
	return ui.Themed(c, theme.Tree(c.Theme(), p)).Grow(1).MinHeight(0).AlignItems(ui.Stretch)
}

// center is the editor area: the editor group(s) (tab bar, path bar, editor)
// alongside the optional right-side structure panel, and the bottom panel under them.
func (w *Workbench) center(c *ui.Context, p *theme.Palette) {
	maxed := w.bottomOpen && w.bottomMax
	ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Background(p.Base).Role(ui.RoleMain).
		Children(func() {
			top := ui.Row(c).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch)
			if maxed {
				top.Shrink(0)
			} else {
				top.Grow(1)
			}
			top.Children(func() {
				w.editorSplitArea(c, p)
				if w.structureOpen && !maxed {
					winW, _ := c.Size()
					maxW := theme.StructurePanelMax
					if winW > 0 {
						used := w.railMetrics().Width
						if w.leftOpen {
							used += w.leftSplitSizeFor(winW)
						}
						if w.aiOpen {
							used += w.aiSplitter(winW, false).Size()
						}
						maxW = max(theme.StructurePanelMin, min(theme.StructurePanelMax, winW-used-theme.StructurePanelEditorMin))
					}
					split := Splitter{
						Value: &w.structureWidth, Min: theme.StructurePanelMin, Max: maxW,
						Reset: theme.StructurePanelWidth, Reverse: true, Label: locales.ResizeStructurePanel(),
					}
					split.Build(c.Key("split-structure"))
					w.structurePanel(c, p, split.Size())
				}
			})
			if w.bottomOpen {
				if maxed {
					w.bottomPanel(c, p, 0, true)
					return
				}
				_, height := c.Size()
				split := Splitter{
					Value: &w.bottomHeight, Min: theme.BottomPanelMin,
					Max: max(theme.BottomPanelMin, height-theme.TitleBarHeight-w.trustBannerHeight()-theme.StatusBarHeight-
						theme.TabBarHeight-theme.PathBarHeight-theme.BottomPanelEditorMin),
					Reset: theme.BottomPanelHeight, Across: true, Reverse: true, Label: locales.ResizeBottomPanel(),
				}
				split.Build(c.Key("split-bottom"))
				w.bottomPanel(c, p, split.Size(), false)
			}
		})
}

// separator is a short upright hairline between groups of a bar.
func separator(c *ui.Context, p *theme.Palette) {
	ui.Box(c).Size(theme.Hairline, theme.SeparatorH).Margin(0, theme.Space4).Background(p.Line)
}

// welcome fills the editor while no file is open: the app and, until a
// folder is open, a way to open one and the projects opened lately; then
// the shortcuts worth knowing first.
func (w *Workbench) welcome(c *ui.Context, p *theme.Palette) {
	ui.Column(c).Grow(1).MinHeight(0).Center().Gap(theme.Space8).Padding(theme.Space24).Clip().Children(func() {
		ui.Image(c, icons.Logo).Size(theme.WelcomeLogoSize, theme.WelcomeLogoSize).Shrink(0)
		ui.Text(c, locales.AppName()).FontSize(theme.FontHero).FontWeight(theme.WeightSemibold).TextColor(p.Text)
		ui.Text(c, locales.WelcomeTagline()).FontSize(theme.FontBody).TextColor(p.Text2).TextAlign(ui.Center)
		if w.ws == nil {
			b := textButton(c.Key("welcome-open-folder"), p, locales.ActionOpenFolder(), buttonPrimary).
				Margin(theme.Space12, 0, 0, 0).OnClick(w.chooseFolder)
			if s := w.shortcut("folder.open"); !s.IsZero() {
				b.Tooltip(locales.TooltipWithShortcut(locales.ActionOpenFolder(), s.Text))
				if s.Single {
					b.KeyShortcuts(s.Mods, s.Key)
				}
			}
			branchMenuButton(c.Key("welcome-open-workspace"), p, menuEntry{Label: locales.ActionWorkspaceOpenFile(), Icon: icons.Files}).
				OnClick(w.chooseWorkspaceFile)
			branchMenuButton(c.Key("welcome-open-file"), p, menuEntry{Label: locales.OpenDocumentTitle(), Icon: icons.OpenFile}).
				OnClick(w.chooseDocument)
			newBtn := branchMenuButton(c.Key("welcome-new-file"), p, menuEntry{Label: locales.ActionFileNew(), Icon: icons.NewFile}).
				OnClick(func() { w.run("file.new") })
			if s := w.shortcut("file.new"); !s.IsZero() {
				newBtn.Tooltip(locales.TooltipWithShortcut(locales.ActionFileNew(), s.Text))
				if s.Single {
					newBtn.KeyShortcuts(s.Mods, s.Key)
				}
			}
			branchMenuButton(c.Key("welcome-clone"), p, menuEntry{Label: locales.GitClone(), Icon: icons.Pull}).
				OnClick(func() { w.run("git.clone") })
			branchMenuButton(c.Key("welcome-connect-ssh"), p, menuEntry{Label: locales.WelcomeConnectSSH(), Icon: icons.RemoteSSH}).
				OnClick(func() { w.run(actionRemoteSSHConnect) })
			if w.isWindows() {
				branchMenuButton(c.Key("welcome-open-wsl"), p, menuEntry{Label: actionName(actionWSLOpenFolder), Icon: icons.Terminal}).
					OnClick(func() { w.run(actionWSLOpenFolder) })
			}
		}
		ui.Column(c).Width(theme.WelcomeWidth).Gap(theme.Space8).Margin(theme.Space16, 0, 0, 0).AlignItems(ui.Stretch).
			Children(func() {
				for _, s := range []struct {
					label, action string
				}{
					{locales.ActionFileNew(), "file.new"},
					{locales.ActionGoToFile(), "omnibar.files"},
					{locales.ActionToggleLeftPanel(), "panel.left"},
					{locales.ActionToggleBottomPanel(), "panel.bottom"},
					{locales.ActionToggleTerminal(), "terminal.toggle"},
				} {
					ui.Row(c).Gap(theme.Space24).Children(func() {
						ui.Text(c, s.label).FontSize(theme.FontUI).TextColor(p.Text2).Grow(1).SingleLine()
						if k := w.shortcut(s.action); !k.IsZero() {
							kbd(c, p, k.Text)
						}
					})
				}
			})
		if w.ws == nil {
			w.recentProjects(c, p)
		}
	})
}

// bottomPanel is the bottom panel, height high (or filling the editor area
// when maximized): Terminal, Problems and Output.
func (w *Workbench) bottomPanel(c *ui.Context, p *theme.Palette, height float32, maximized bool) {
	panel := ui.Column(c).AlignItems(ui.Stretch).Background(p.Base).Role(ui.RoleRegion).
		Label(locales.PanelSections())
	if maximized {
		panel.Grow(1).MinHeight(0)
	} else {
		panel.Height(height).Shrink(0)
	}
	panel.Children(func() {
		ui.Row(c).Height(theme.PanelHeadHeight).Shrink(0).Padding(0, theme.Space8, 0, theme.Space10).Gap(theme.Space8).
			BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
			prev := w.section
			Pills(c.Key("panel-sections"), locales.PanelSections(), &w.section, []Pill{
				{Text: locales.PanelTerminal()},
				{Text: locales.PanelProblems(), Count: w.problemCount()},
				{Text: locales.PanelOutput()},
				{Text: locales.GitLogTitle()},
			})
			if w.section != prev && w.section == sectionTerminal && len(w.term.sessions) > 0 {
				w.term.focus = true
			}
			switch w.section {
			case sectionTerminal:
				separator(c, p)
				w.termCapsules(c, p)
			case sectionOutput:
				separator(c, p)
				w.outputControls(c, p)
			}
			ui.Spacer(c)
			ui.Row(c).Shrink(0).Children(func() {
				maxIcon, maxLabel := icons.Maximize, locales.ActionMaximizePanel()
				if maximized {
					maxIcon, maxLabel = icons.Restore, locales.ActionRestorePanel()
				}
				IconButton{Icon: maxIcon, Label: maxLabel}.Build(c.Key("panel-maximize")).
					OnClick(func() { w.bottomMax = !w.bottomMax })
				IconButton{Icon: icons.Close, Label: locales.ActionClosePanel(), Keys: w.shortcut("panel.bottom")}.
					Build(c.Key("panel-close")).OnClick(func() { w.bottomOpen, w.bottomMax = false, false })
			})
		})
		switch w.section {
		case sectionTerminal:
			w.terminalView(c, p)
		case sectionProblems:
			w.problemsView(c, p)
		case sectionOutput:
			w.outputView(c, p)
		case sectionGitLog:
			w.gitLogView(c, p)
		}
	})
}
