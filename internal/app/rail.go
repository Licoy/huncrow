package app

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// rail is the narrow bar of icons at the window's start: the left panel's
// views at the top, the terminal and settings at the bottom.
func (w *Workbench) rail(c *ui.Context, p *theme.Palette) {
	rs := w.railSize()
	m := theme.RailMetricsFor(rs)
	ui.Column(c).Width(m.Width).Shrink(0).AlignItems(ui.Center).Gap(m.Gap).Padding(m.PadY, 0).
		Background(p.FrameFill()).BorderWidth(0, theme.Hairline, 0, 0).BorderColor(p.Line).
		Role(ui.RoleToolbar).Children(func() {
		for _, v := range []struct {
			view   leftView
			key    string
			icon   *ui.SVG
			label  string
			action string
		}{
			{viewFiles, "rail-files", icons.Files, locales.ViewFiles(), "view.files"},
			{viewSearch, "rail-search", icons.Search, locales.ViewSearch(), "view.search"},
			{viewGit, "rail-git", icons.Git, locales.ViewGit(), "view.git"},
		} {
			b := IconButton{
				Icon: v.icon, Label: v.label, Keys: w.shortcut(v.action), Size: Regular, RailSize: rs,
				On: w.leftOpen && w.view == v.view, TooltipSide: TooltipEnd,
			}
			if n := w.gitChangeCount(); v.view == viewGit && n > 0 {
				b.Badge = badgeCount(n)
				b.Description = locales.GitChanges(n)
			}
			b.Build(c.Key(v.key)).OnClick(func() { w.pickView(v.view) })
		}
		aiBtn := IconButton{
			Icon: icons.AI, Label: locales.ViewAI(), Keys: w.shortcut("view.ai"),
			Size: Regular, RailSize: rs, On: w.aiOpen, TooltipSide: TooltipEnd,
		}
		if !w.aiOpen {
			if n := w.aiPendingPermissionCount(); n > 0 {
				aiBtn.Badge = badgeCount(n)
				aiBtn.Description = locales.AiPendingPermissions(n)
				aiBtn.Tooltip = locales.AiPendingPermissionsTooltip(n)
			}
		}
		aiBtn.Build(c.Key("rail-ai")).OnClick(w.toggleAI)
		ui.Spacer(c)
		IconButton{
			Icon: icons.Terminal, Label: locales.PanelTerminal(), Keys: w.shortcut("terminal.toggle"),
			Size: Regular, RailSize: rs, On: w.bottomOpen, TooltipSide: TooltipEnd,
		}.Build(c.Key("rail-terminal")).OnClick(w.toggleTerminalButton)
		settingsBtn := w.settingsButton().Build(c.Key("rail-settings"))
		w.popupMenu(c, p, settingsBtn, popupMenuOptions{
			ID:         "rail-settings",
			At:         ui.AnchorBottomEnd,
			Self:       ui.AnchorBottomStart,
			MarginLeft: theme.Space10,
		}, w.settingsMenuEntries)
	})
}

func (w *Workbench) settingsButton() IconButton {
	update := w.availableUpdateLabel()
	return IconButton{
		Icon: icons.Settings, Label: locales.RailSettings(), Keys: w.shortcut("settings.open"),
		Size: Regular, RailSize: w.railSize(), TooltipSide: TooltipEnd,
		Dot: update != "", Description: update,
	}
}

func (w *Workbench) settingsMenuEntries() []menuEntry {
	modes := []struct {
		mode theme.Mode
		icon *ui.SVG
	}{
		{theme.ModeSystem, icons.Computer},
		{theme.ModeLight, icons.Sun},
		{theme.ModeDark, icons.Moon},
	}
	appearanceSub := make([]menuEntry, 0, len(modes))
	for _, m := range modes {
		mode := m.mode
		appearanceSub = append(appearanceSub, menuEntry{
			Icon:    m.icon,
			Label:   modeName(mode),
			Checked: w.mode == mode,
			Do:      func() { w.setMode(mode) },
		})
	}

	return []menuEntry{
		{
			Icon:     icons.Settings,
			Label:    locales.ActionOpenSettings(),
			Shortcut: w.shortcut("settings.open").Text,
			Do:       w.openSettingsPage,
		},
		{
			Icon:     icons.CodeFile,
			Label:    locales.ActionOpenSettingsJSON(),
			Disabled: w.opts.UserData == "",
			Do:       w.openSettings,
		},
		{Sep: true},
		{
			Icon:  appearanceIcon(w.mode),
			Label: locales.MenuAppearance(),
			Sub:   appearanceSub,
		},
		{
			Icon:  icons.Translate,
			Label: locales.MenuLanguage(),
			Sub:   w.localeMenuEntries(),
		},
		{Sep: true},
		w.updateMenuEntry(),
		{Icon: icons.GitHub, Label: menuActionGitHubRepo(), Do: w.openGitHub},
		{
			Icon: icons.Feedback, Label: locales.TitleFeedback(),
			Sub: []menuEntry{
				{Icon: icons.GitHub, Label: locales.TitleFeedbackGitHub(), Do: func() { w.services.OpenURL(huncrowIssuesURL) }},
				{Icon: icons.QQGroup, Label: locales.TitleFeedbackQQGroup(), Do: func() { w.services.OpenURL(huncrowQQGroupURL) }},
			},
		},
	}
}

func appearanceIcon(m theme.Mode) *ui.SVG {
	switch m {
	case theme.ModeLight:
		return icons.Sun
	case theme.ModeDark:
		return icons.Moon
	}
	return icons.Computer
}

// badgeMax is the largest count a badge shows as it is.
const badgeMax = 99

// badgeCount is n as a badge shows it: "99+" past badgeMax.
func badgeCount(n int) string {
	if n > badgeMax {
		return strconv.Itoa(badgeMax) + "+"
	}
	return strconv.Itoa(n)
}
