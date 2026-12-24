package app

import (
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func sortRemoteSettingKeys(keys []settings.KeyInfo) []settings.KeyInfo {
	order := func(key string) int {
		switch key {
		case "remote.ssh.path":
			return 0
		case "remote.ssh.configFile":
			return 1
		case "remote.ssh.connectTimeout":
			return 2
		case "remote.ssh.keepAliveInterval":
			return 3
		case "remote.ssh.serverInstallMode":
			return 4
		case "remote.ssh.serverDownloadURL":
			return 5
		case "remote.ssh.daemonIdleTimeout":
			return 6
		case "remote.ssh.hostAuth":
			return 7
		default:
			return 8
		}
	}
	slices.SortStableFunc(keys, func(a, b settings.KeyInfo) int {
		return order(a.Key) - order(b.Key)
	})
	return keys
}

func (w *Workbench) ensureRemoteSSHHostsLoaded() {
	if !w.remote.settingsHostsLoaded || w.remote.settingsHostsConfig != w.set.RemoteSSHConfigFile {
		w.refreshRemoteSSHHosts()
	}
}

func (w *Workbench) remoteSSHSettingMatches(key string, matches func(...string) bool) bool {
	switch key {
	case "remote.ssh.hostAuth":
		if matches(
			locales.RemoteSSHAuthKey(),
			locales.RemoteSSHAuthPassword(),
			locales.RemoteSSHPickAddHost(),
		) {
			return true
		}
		for _, h := range w.remote.hostPicker.hosts {
			if matches(h.Alias, h.HostName, h.User, h.IdentityFile, h.ProxyJump) {
				return true
			}
		}
		for hostKey := range w.set.RemoteSSHHostAuth {
			if matches(hostKey) {
				return true
			}
		}
		return false
	case "remote.ssh.serverInstallMode":
		return matches(
			settings.RemoteSSHServerInstallLocalUpload,
			settings.RemoteSSHServerInstallRemoteDownload,
			locales.SettingRemoteSSHServerInstallLocalUpload(),
			locales.SettingRemoteSSHServerInstallRemoteDownload(),
		)
	case "remote.ssh.configFile":
		return matches("~/.ssh/config", actionName(actionRemoteSSHEditConfig))
	}
	return false
}

func (w *Workbench) remoteSSHHostsHeaderActions(c *ui.Context) {
	IconButton{
		Icon:     icons.Refresh,
		Label:    locales.RemoteSSHHostRefresh(),
		Disabled: w.remote.hostPicker.loading,
	}.Build(c.Key("refresh")).OnClick(w.refreshRemoteSSHHosts)
	IconButton{
		Icon:  icons.Add,
		Label: locales.RemoteSSHPickAddHost(),
	}.Build(c.Key("add")).OnClick(func() {
		w.openRemoteAddHostDialogWithOptions("", false)
	})
}

// remoteSSHSettingControl renders custom controls for remote.ssh.* settings
// that need segmented Pills, host cards, or companion actions, returning false
// to fall back to the standard text/number controls in settingspage.go.
func (w *Workbench) remoteSSHSettingControl(c *ui.Context, p *theme.Palette, k settings.KeyInfo) bool {
	s := &w.set
	switch k.Key {
	case "remote.ssh.hostAuth":
		w.remoteSSHHostsControl(c.Key("ctl"), p)
		return true
	case "remote.ssh.serverInstallMode":
		modes := []string{
			settings.RemoteSSHServerInstallLocalUpload,
			settings.RemoteSSHServerInstallRemoteDownload,
		}
		sel := max(slices.Index(modes, s.RemoteSSHServerInstallMode), 0)
		Pills(c.Key("ctl"), settingName(k.Key), &sel, []Pill{
			{Text: locales.SettingRemoteSSHServerInstallLocalUpload()},
			{Text: locales.SettingRemoteSSHServerInstallRemoteDownload()},
		})
		if sel >= 0 && sel < len(modes) {
			s.RemoteSSHServerInstallMode = modes[sel]
		}
		return true
	case "remote.ssh.configFile":
		ui.Row(c.Key("ctl")).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
			ui.TextInput(c.Key("input"), &s.RemoteSSHConfigFile).Width(theme.SettingControl).
				Placeholder(defaultText(k)).Label(settingName(k.Key))
			IconButton{
				Icon:     icons.OpenFile,
				Label:    actionName(actionRemoteSSHEditConfig),
				Disabled: w.remoteSSHConfigPath() == "",
			}.Build(c.Key("edit-config")).OnClick(w.remoteSSHEditConfig)
		})
		return true
	}
	return false
}

type remoteSSHSettingsHostItem struct {
	host     remotessh.HostConfig
	inConfig bool
}

func (w *Workbench) remoteSSHSettingsHostList() []remoteSSHSettingsHostItem {
	seen := make(map[string]bool, len(w.remote.hostPicker.hosts))
	items := make([]remoteSSHSettingsHostItem, 0, len(w.remote.hostPicker.hosts)+len(w.set.RemoteSSHHostAuth))
	for _, h := range w.remote.hostPicker.hosts {
		if h.Alias == "" {
			continue
		}
		key := settings.NormalizeRemoteSSHHostKey(h.Alias)
		if seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, remoteSSHSettingsHostItem{host: h, inConfig: true})
	}
	for _, hostKey := range slices.Sorted(maps.Keys(w.set.RemoteSSHHostAuth)) {
		canon := settings.NormalizeRemoteSSHHostKey(hostKey)
		if canon == "" || seen[canon] {
			continue
		}
		seen[canon] = true
		items = append(items, remoteSSHSettingsHostItem{
			host:     remotessh.HostConfig{Alias: canon},
			inConfig: false,
		})
	}
	return items
}

func (w *Workbench) remoteSSHHostsControl(c *ui.Context, p *theme.Palette) {
	hp := &w.remote.hostPicker
	list := w.remoteSSHSettingsHostList()

	ui.Column(c).AlignItems(ui.Stretch).Background(p.InsetFill()).Border(theme.Hairline, p.Line).
		Radius(theme.RadiusM).Clip().Children(func() {
		if hp.loading && len(list) == 0 {
			ui.Row(c.Key("ssh-hosts-loading")).AlignItems(ui.Center).Gap(theme.Space8).
				Padding(theme.Space12).Children(func() {
				ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.Text3).Label(locales.RemoteSSHPickLoading())
				ui.Text(c, locales.RemoteSSHPickLoading()).FontSize(theme.FontSmall).TextColor(p.Text3)
			})
			return
		}
		if hp.err != nil {
			ui.Row(c.Key("ssh-hosts-error")).AlignItems(ui.Center).Gap(theme.Space8).
				Padding(theme.Space12).Children(func() {
				ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Deleted).Shrink(0)
				ui.Text(c, hp.err.Error()).FontSize(theme.FontSmall).TextColor(p.Deleted).Grow(1).MinWidth(0)
			})
			if len(list) == 0 {
				return
			}
		}
		if len(list) == 0 {
			ui.Row(c.Key("ssh-hosts-empty")).AlignItems(ui.Center).Gap(theme.Space12).
				Padding(theme.Space12).Children(func() {
				ui.Text(c, locales.RemoteSSHHostEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3).Grow(1).MinWidth(0)
				textButton(c.Key("ssh-hosts-empty-add"), p, locales.RemoteSSHPickAddHost(), buttonNormal).
					Shrink(0).OnClick(func() { w.openRemoteAddHostDialogWithOptions("", false) })
			})
			return
		}
		for i, item := range list {
			if i > 0 || hp.err != nil {
				ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
			}
			w.remoteSSHHostRow(c, p, item)
		}
	})
}

func (w *Workbench) remoteSSHHostRow(c *ui.Context, p *theme.Palette, item remoteSSHSettingsHostItem) {
	h := item.host
	hostKey := settings.NormalizeRemoteSSHHostKey(h.Alias)
	key := "ssh-host-" + hostKey
	deleting := w.remote.deletingHosts[hostKey]
	badge := w.remoteSSHHostAuthBadge(h.Alias, h.IdentityFile)
	if badge == "" {
		badge = locales.RemoteSSHPickConfigLabel()
	}

	rowBox := ui.Row(c.Key(key + "-row")).AlignItems(ui.Stretch)
	if !deleting {
		rowBox.Cursor(ui.CursorPointer)
	}
	rowBox.Children(func() {
		rowBtn := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).Justify(ui.Start).Gap(theme.Space10).
			AlignItems(ui.Center).Padding(theme.Space8, theme.Space8, theme.Space8, theme.Space12).
			Clip().Role(ui.RoleButton).Label(h.Alias)
		setButtonDisabled(rowBtn, deleting).DimDisabled(false)
		rowBtn.Children(func() {
			ui.Icon(c, icons.Server).FontSize(theme.FileIconSize).TextColor(p.Text2).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Clip().Children(func() {
				ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).MinWidth(0).Children(func() {
					ui.Text(c, h.Alias).FontSize(theme.FontUI).FontWeight(theme.WeightMedium).
						TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1)
					ui.Text(c, badge).FontSize(theme.FontSmall).TextColor(p.AccentText).SingleLine().Shrink(0)
				})
				summary := formatSSHHostSummary(h)
				var metaParts []string
				if item.inConfig && summary != "" {
					metaParts = append(metaParts, summary)
				}
				if idFile := strings.TrimSpace(h.IdentityFile); idFile != "" {
					metaParts = append(metaParts, path.Base(strings.ReplaceAll(idFile, `\`, "/")))
				}
				if jump := strings.TrimSpace(h.ProxyJump); jump != "" {
					metaParts = append(metaParts, "via "+jump)
				}
				if len(metaParts) > 0 {
					ui.Row(c).Gap(theme.Space4).AlignItems(ui.Center).MinWidth(0).Children(func() {
						ui.Text(c, strings.Join(metaParts, " · ")).Font(theme.CodeFont).FontSize(theme.FontSmall).
							TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
					})
				}
			})
		})
		rowBtn.OnClick(func() {
			if item.inConfig {
				w.openRemoteEditHostDialog(h, false)
			} else {
				w.openRemoteAddHostDialogWithOptions(h.Alias, false)
			}
		})

		var moreBtn ui.Element
		controls := ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(theme.Space6).
			Padding(0, theme.Space12, 0, 0)
		controls.Children(func() {
			moreBtn = IconButton{
				Icon:     icons.More,
				Label:    locales.ActionMore(),
				Disabled: deleting,
			}.Build(c.Key(key + "-more"))
			w.popupMenu(c, p, moreBtn, popupMenuOptions{
				ID:        w.settingsMenuID("ssh-host:" + hostKey),
				At:        ui.AnchorBottomEnd,
				Self:      ui.AnchorTopEnd,
				MarginTop: theme.Space4,
			}, func() []menuEntry {
				return w.remoteSSHHostMenuEntries(item, deleting)
			})
		})

		hovered := !deleting && (rowBox.Hovered() || controls.Hovered() || rowBtn.Hovered() || rowBtn.Pressed() ||
			moreBtn.Hovered() || moreBtn.Pressed())
		if hovered {
			rowBox.Background(p.Hover)
		}
	})
}

func (w *Workbench) remoteSSHHostMenuEntries(item remoteSSHSettingsHostItem, deleting bool) []menuEntry {
	h := item.host
	entries := []menuEntry{
		{
			Icon:     icons.RemoteSSH,
			Label:    locales.RemoteSSHHostActionConnect(),
			Disabled: deleting,
			Do: func() {
				if item.inConfig {
					w.connectSSHHost(remotessh.HostTarget{
						Host:       h.Alias,
						ConfigFile: h.SourceFile,
					}, "")
					return
				}
				if target, err := remotessh.ParseHostInput(h.Alias); err == nil {
					w.connectSSHHost(target, "")
				}
			},
		},
		{
			Icon:     icons.Edit,
			Label:    locales.RemoteSSHHostActionEdit(),
			Disabled: deleting,
			Do: func() {
				if item.inConfig {
					w.openRemoteEditHostDialog(h, false)
				} else {
					w.openRemoteAddHostDialogWithOptions(h.Alias, false)
				}
			},
		},
		{Sep: true},
		{
			Icon:     icons.Delete,
			Label:    locales.RemoteSSHHostActionDelete(),
			Disabled: deleting,
			Do: func() {
				w.confirmDeleteRemoteSSHHost(h)
			},
		},
	}
	return entries
}
