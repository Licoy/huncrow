package app

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type proxyRowSpec struct {
	key       string
	label     string
	jsonKey   string
	hint      string
	hintColor ui.Color
	errText   string
}

func (w *Workbench) proxySettingsSection(c *ui.Context, p *theme.Palette) {
	w.ensureProxySettingsDraft()
	s := &w.proxySettings
	manual := isManualProxyMode(s.form.mode)
	saving := s.saving

	ui.Column(c).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c.Key("network-heading"), locales.SettingsProxyNetwork()).
			FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).TextColor(p.Text2).
			Padding(theme.Space4, 0).Role(ui.RoleHeading)

		modeHint := ""
		if s.form.mode == settings.ProxyModeSystem {
			modeHint = locales.SettingsProxySystemHint()
		}
		proxySettingRow(c, p, proxyRowSpec{
			key:       "row-mode",
			label:     locales.SettingsProxyMode(),
			jsonKey:   "network.proxy",
			hint:      modeHint,
			hintColor: p.Text2,
			errText:   s.fieldErrorString("mode"),
		}, func() {
			items := []Pill{
				{Text: locales.SettingsProxyModeSystem()},
				{Text: locales.SettingsProxyModeDirect()},
				{Text: locales.SettingsProxyModeHTTP()},
				{Text: locales.SettingsProxyModeSOCKS5()},
			}
			PillsDisabled(c.Key("proxy-mode"), locales.SettingsProxyMode(), &s.form.modeIndex, items, saving).
				Wrap().Shrink(1).MinWidth(0).
				OnChange(w.onProxyModeChanged)
		})

		if manual {
			proxySettingRow(c, p, proxyRowSpec{
				key:     "row-host",
				label:   locales.SettingsProxyHost(),
				errText: s.fieldErrorString("host"),
			}, func() {
				w.proxyTextInput(c.Key("proxy-host"), &s.form.host, locales.SettingsProxyHost(), "127.0.0.1", false, saving).
					OnChange(func() { w.onProxyFieldEdited("host") })
			})

			proxySettingRow(c, p, proxyRowSpec{
				key:     "row-port",
				label:   locales.SettingsProxyPort(),
				errText: s.fieldErrorString("port"),
			}, func() {
				w.proxyTextInput(c.Key("proxy-port"), &s.form.port, locales.SettingsProxyPort(), "7894", false, saving).
					OnChange(func() { w.onProxyFieldEdited("port") })
			})

			proxySettingRow(c, p, proxyRowSpec{
				key:   "row-auth",
				label: locales.SettingsProxyAuth(),
			}, func() {
				setButtonDisabled(
					ui.Switch(c.Key("proxy-auth"), &s.form.auth).Shrink(0).Label(locales.SettingsProxyAuth()),
					saving,
				).OnChange(w.onProxyAuthChanged)
			})

			if s.form.auth {
				proxySettingRow(c, p, proxyRowSpec{
					key:     "row-username",
					label:   locales.SettingsProxyUsername(),
					errText: s.fieldErrorString("username"),
				}, func() {
					w.proxyTextInput(c.Key("proxy-username"), &s.form.username, locales.SettingsProxyUsername(), "", false, saving).
						OnChange(func() { w.onProxyFieldEdited("username") })
				})

				passwordPlaceholder := ""
				if s.hasStoredPassword() {
					passwordPlaceholder = locales.SettingsProxyPasswordStored()
				}
				passwordKey := "proxy-password-" + strconv.FormatUint(s.passwordKeyGen, 10)
				proxySettingRow(c, p, proxyRowSpec{
					key:     "row-password",
					label:   locales.SettingsProxyPassword(),
					errText: s.fieldErrorString("password"),
				}, func() {
					w.proxyTextInput(c.Key(passwordKey), &s.form.password, locales.SettingsProxyPassword(), passwordPlaceholder, true, saving).
						OnChange(func() { w.onProxyFieldEdited("password") })
				})
			}
		}

		if s.form.mode != settings.ProxyModeDirect {
			proxySettingRow(c, p, proxyRowSpec{
				key:       "row-noproxy",
				label:     locales.SettingsProxyNoProxy(),
				hint:      locales.SettingsProxyNoProxyHint(),
				hintColor: p.Text2,
				errText:   s.fieldErrorString("noProxy"),
			}, func() {
				w.proxyTextInput(c.Key("proxy-noproxy"), &s.form.noProxy, locales.SettingsProxyNoProxy(), "", false, saving).
					OnChange(func() { w.onProxyFieldEdited("noProxy") })
			})
		}

		terminalHint := ""
		if s.form.terminal && manual && s.form.auth {
			terminalHint = locales.SettingsProxyTerminalCredentials()
		}
		proxySettingRow(c, p, proxyRowSpec{
			key:       "row-terminal",
			label:     locales.SettingsProxyApplyToTerminal(),
			hint:      terminalHint,
			hintColor: p.Warning,
		}, func() {
			setButtonDisabled(
				ui.Switch(c.Key("proxy-terminal"), &s.form.terminal).Shrink(0).Label(locales.SettingsProxyApplyToTerminal()),
				saving,
			).OnChange(func() { w.onProxyFieldEdited("terminal") })
		})

		proxySettingRow(c, p, proxyRowSpec{
			key:     "row-test-url",
			label:   locales.SettingsProxyTestURL(),
			errText: s.fieldErrorString("testURL"),
		}, func() {
			w.proxyTextInput(c.Key("proxy-test-url"), &s.form.testURL, locales.SettingsProxyTestURL(), "https://github.com", false, saving).
				OnChange(func() { w.onProxyFieldEdited("testURL") })
		})

		w.proxyActionsRow(c.Key("row-actions"), p)
	})
}

func (s *proxySettingsState) fieldErrorString(field string) string {
	if !s.hasFieldError(field) {
		return ""
	}
	if fn := proxyFieldErrorText(field); fn != nil {
		return fn()
	}
	return ""
}

func proxySettingRow(c *ui.Context, p *theme.Palette, spec proxyRowSpec, control func()) {
	ui.Column(c.Key(spec.key)).Padding(theme.Space12, 0).Gap(theme.Space8).AlignItems(ui.Stretch).
		BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
		ui.Row(c).Wrap().GapX(theme.Space16).GapY(theme.Space8).Children(func() {
			ui.Column(c).Grow(1).Basis(theme.SettingLabelMin).MinWidth(0).Gap(theme.Space3).Children(func() {
				ui.Text(c, spec.label).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).TextColor(p.Text)
				if spec.jsonKey != "" {
					ui.Text(c, spec.jsonKey).Font(theme.CodeFont).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine()
				}
				if spec.errText != "" {
					ui.Text(c, spec.errText).FontSize(theme.FontSmall).TextColor(p.Deleted).Role(ui.RoleAlert)
				} else if spec.hint != "" {
					ui.Text(c, spec.hint).FontSize(theme.FontSmall).TextColor(spec.hintColor)
				}
			})
			control()
		})
	})
}

func (w *Workbench) proxyTextInput(c *ui.Context, value *string, label, placeholder string, password, disabled bool) ui.Element {
	in := w.textInput(c, value).Grow(1).Basis(theme.SettingControlMin).MinWidth(0).MaxWidth(theme.SettingControl).
		Label(label).Placeholder(placeholder)
	if password {
		in.Password()
	}
	if disabled {
		in.Disabled(true).Cursor(ui.CursorDefault)
	}
	return in
}

func (w *Workbench) proxyActionsRow(c *ui.Context, p *theme.Palette) {
	s := &w.proxySettings
	hasSvc := w.proxySvc() != nil
	testDisabled := !hasSvc || s.probing || s.saving
	saveDisabled := !hasSvc || !s.dirty() || s.saving

	ui.Row(c).Wrap().Padding(theme.Space12, 0).GapX(theme.Space16).GapY(theme.Space8).
		Justify(ui.End).AlignItems(ui.Center).Children(func() {
		if text, color, ok := s.statusDisplay(p); ok {
			ui.Column(c).Grow(1).Basis(theme.SettingLabelMin).MinWidth(0).Children(func() {
				ui.Text(c.Key("proxy-status"), text).FontSize(theme.FontSmall).TextColor(color).Role(ui.RoleStatus)
			})
		}
		ui.Row(c).Wrap().Shrink(1).MinWidth(0).Gap(theme.Space8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
			setButtonDisabled(
				textButton(c.Key("proxy-test"), p, locales.SettingsProxyTestConnection(), buttonNormal).Shrink(0),
				testDisabled,
			).OnClick(w.testProxySettings)
			setButtonDisabled(
				textButton(c.Key("proxy-save"), p, locales.SettingsProxySave(), buttonPrimary).Shrink(0),
				saveDisabled,
			).OnClick(w.saveProxySettings)
		})
	})
}

func (s *proxySettingsState) statusDisplay(p *theme.Palette) (string, ui.Color, bool) {
	if s.status.kind == proxyStatusNone || s.status.text == nil {
		return "", ui.Color{}, false
	}
	var color ui.Color
	switch s.status.kind {
	case proxyStatusTestError, proxyStatusSaveError:
		color = p.Deleted
	case proxyStatusWarning, proxyStatusConflict:
		color = p.Warning
	default:
		color = p.Text2
	}
	return s.status.text(), color, true
}
