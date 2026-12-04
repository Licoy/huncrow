package app

import (
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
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
		default:
			return 7
		}
	}
	slices.SortStableFunc(keys, func(a, b settings.KeyInfo) int {
		return order(a.Key) - order(b.Key)
	})
	return keys
}

func remoteSSHSettingMatches(key string, matches func(...string) bool) bool {
	switch key {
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

// remoteSSHSettingControl renders custom controls for remote.ssh.* settings
// that need segmented Pills or companion actions, returning false to fall back
// to the standard text/number controls in settingspage.go.
func (w *Workbench) remoteSSHSettingControl(c *ui.Context, _ *theme.Palette, k settings.KeyInfo) bool {
	s := &w.set
	switch k.Key {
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
