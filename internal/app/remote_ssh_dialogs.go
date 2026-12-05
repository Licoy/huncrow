package app

import (
	"context"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// remoteAskPassModal holds an active interactive SSH_ASKPASS prompt awaiting
// user confirmation or secret entry on the UI thread. Secrets are never logged
// and input is cleared immediately upon submission or dismissal.
type remoteAskPassModal struct {
	open            bool
	req             remotessh.PromptRequest
	host            string
	input           string
	rememberSession bool
	updatePersisted bool
	inputHandle     ui.Handle
	focused         bool
	respCh          chan remotessh.PromptResponse
	answered        bool
}

func (m *remoteAskPassModal) finish(resp remotessh.PromptResponse) {
	if m == nil || m.answered {
		return
	}
	m.answered = true
	m.input = ""
	m.open = false
	select {
	case m.respCh <- resp:
	default:
	}
}

// promptRemoteAskPass bridges a background remotessh.Prompter call onto the UI
// thread, blocking until the user responds or ctx is canceled.
func (w *Workbench) promptRemoteAskPass(ctx context.Context, gen uint64, authority string, req remotessh.PromptRequest) (remotessh.PromptResponse, error) {
	respCh := make(chan remotessh.PromptResponse, 1)
	host := req.Host
	if host == "" {
		host = authority
	}
	w.updateLive(func() {
		if gen != 0 && gen != w.remote.connectGen {
			select {
			case respCh <- remotessh.PromptResponse{Approved: false}:
			default:
			}
			return
		}
		if prev := w.remote.askPass; prev != nil {
			prev.finish(remotessh.PromptResponse{Approved: false})
		}
		w.remote.askPass = &remoteAskPassModal{
			open:            true,
			req:             req,
			host:            host,
			rememberSession: req.CanSaveSession,
			updatePersisted: req.HasPersisted && req.AuthRetry && req.Kind == remotessh.PromptPassword,
			respCh:          respCh,
		}
	})

	select {
	case resp := <-respCh:
		return resp, nil
	case <-ctx.Done():
		w.updateLive(func() {
			if w.remote.askPass != nil && w.remote.askPass.respCh == respCh {
				w.remote.askPass.finish(remotessh.PromptResponse{Approved: false})
				w.remote.askPass = nil
			}
		})
		return remotessh.PromptResponse{Approved: false}, ctx.Err()
	}
}

func (w *Workbench) dismissAskPassForCancel() {
	if m := w.remote.askPass; m != nil {
		m.finish(remotessh.PromptResponse{Approved: false})
		w.remote.askPass = nil
	}
}

func remoteAskPassTitle(req remotessh.PromptRequest, host string) string {
	switch req.Kind {
	case remotessh.PromptHostKey:
		return locales.RemoteSSHAskPassHostKeyTitle()
	case remotessh.PromptPassword:
		return locales.RemoteSSHAskPassPasswordTitle(host)
	case remotessh.PromptPassphrase:
		return locales.RemoteSSHAskPassPassphraseTitle(host)
	case remotessh.PromptOTP:
		return locales.RemoteSSHAskPassOTPTitle(host)
	default:
		return locales.RemoteSSHAskPassGenericTitle(host)
	}
}

func remoteAskPassHostKeyBody(req remotessh.PromptRequest, host string) string {
	if req.Fingerprint != "" {
		fp := req.Fingerprint
		if req.KeyType != "" {
			fp = req.KeyType + " " + fp
		}
		return locales.RemoteSSHAskPassHostKeyBody(host, fp)
	}
	return locales.RemoteSSHAskPassHostKeyRawBody(req.RawPrompt)
}

func (w *Workbench) remoteAskPassDialogView(c *ui.Context, p *theme.Palette) {
	m := w.remote.askPass
	if m == nil {
		return
	}
	title := remoteAskPassTitle(m.req, m.host)
	isHostKey := m.req.Kind == remotessh.PromptHostKey
	isSecret := m.req.Secret || m.req.Kind == remotessh.PromptPassword || m.req.Kind == remotessh.PromptPassphrase

	ui.DialogBase(c.Key("remote-askpass"), &m.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		role := ui.RoleDialog
		if isHostKey {
			role = ui.RoleAlertDialog
		}
		theme.ShadowDialog.On(panel, p).Width(theme.DialogWidth).Padding(theme.Space20).Gap(theme.Space10).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(role).Label(title)
		panel.Children(func() {
			ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				icon := icons.Shield
				if isHostKey {
					icon = icons.HostKey
				}
				ui.Icon(c, icon).FontSize(theme.IconSize).TextColor(p.AccentText)
				ui.Text(c, title).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).
					TextColor(p.Text).Grow(1).MinWidth(0)
			})

			if isHostKey {
				ui.Text(c, remoteAskPassHostKeyBody(m.req, m.host)).FontSize(theme.FontUI).TextColor(p.Text2)
				ui.Row(c).Gap(theme.Space8).Margin(theme.Space8, 0, 0, 0).Children(func() {
					ui.Spacer(c)
					textButton(c.Key("askpass-cancel"), p, locales.ActionCancel(), buttonNormal).AutoFocus().
						OnClick(func() {
							m.finish(remotessh.PromptResponse{Approved: false})
							w.remote.askPass = nil
						})
					textButton(c.Key("askpass-trust"), p, locales.RemoteSSHAskPassTrustConnect(), buttonPrimary).
						OnClick(func() {
							m.finish(remotessh.PromptResponse{Approved: true, Value: []byte("yes")})
							w.remote.askPass = nil
						})
				})
				return
			}

			if m.req.AuthRetry {
				retryMsg := locales.RemoteSSHAskPassAuthRetry()
				if m.req.HasPersisted && m.req.Kind == remotessh.PromptPassword {
					retryMsg = locales.RemoteSSHAskPassSavedAuthRetry()
				}
				ui.Text(c, retryMsg).FontSize(theme.FontSmall).TextColor(p.Deleted).Role(ui.RoleAlert)
			}
			if m.req.RawPrompt != "" {
				ui.Text(c, m.req.RawPrompt).FontSize(theme.FontSmall).TextColor(p.Text2)
			}
			submit := func() {
				val := []byte(m.input)
				m.finish(remotessh.PromptResponse{
					Approved:        true,
					Value:           val,
					RememberSession: m.req.CanSaveSession && m.rememberSession,
					UpdatePersisted: m.req.HasPersisted && m.req.Kind == remotessh.PromptPassword && m.updatePersisted,
				})
				w.remote.askPass = nil
			}
			in := ui.TextInput(c.Key("askpass-input"), &m.input).Bind(&m.inputHandle).
				Placeholder(locales.RemoteSSHAskPassInputPlaceholder()).Label(title)
			if isSecret {
				in.Password()
			}
			if !m.focused {
				m.focused = true
				w.focusControl(c, &m.inputHandle)
			}
			if in.Submitted() {
				submit()
			}
			if m.req.CanSaveSession {
				remoteCheckbox(c.Key("askpass-remember"), p, locales.RemoteSSHAskPassRememberSession(), &m.rememberSession, false)
			}
			if m.req.HasPersisted && m.req.Kind == remotessh.PromptPassword {
				remoteCheckbox(c.Key("askpass-update-saved"), p, locales.RemoteSSHAskPassUpdateSaved(), &m.updatePersisted, false)
			}
			ui.Row(c).Gap(theme.Space8).Margin(theme.Space8, 0, 0, 0).Children(func() {
				ui.Spacer(c)
				textButton(c.Key("askpass-cancel"), p, locales.ActionCancel(), buttonNormal).
					OnClick(func() {
						m.finish(remotessh.PromptResponse{Approved: false})
						w.remote.askPass = nil
					})
				textButton(c.Key("askpass-submit"), p, locales.RemoteSSHAskPassSubmit(), buttonPrimary).
					OnClick(submit)
			})
		})
	})
	if !m.open && w.remote.askPass == m {
		m.finish(remotessh.PromptResponse{Approved: false})
		w.remote.askPass = nil
	}
}

// remoteCheckbox renders a standard interactive checkbox matching form dialogs.
func remoteCheckbox(c *ui.Context, p *theme.Palette, label string, value *bool, disabled bool) ui.Element {
	box := ui.CheckboxBase(c, value).Row().Gap(theme.Space8).Height(theme.ButtonHeight).
		AlignItems(ui.Center).AlignSelf(ui.Start).Label(label)
	setButtonDisabled(box, disabled)
	box.Children(func() {
		color := p.Text
		if disabled {
			color = p.Text3
		}
		mark := ui.Box(c).Size(theme.CheckSize, theme.CheckSize).Center().Radius(theme.RadiusS).
			Background(p.Base).Border(theme.Hairline, p.Line)
		if box.Hovered() && !disabled {
			mark.Background(p.Hover)
		}
		if *value {
			mark.Background(p.Select).BorderColor(p.Accent)
			mark.Children(func() {
				ui.Icon(c, icons.Check).FontSize(theme.IconSmall).TextColor(p.AccentText)
			})
		}
		ui.Text(c, label).FontSize(theme.FontUI).TextColor(color)
	})
	return box
}

// remoteSSHDialogsView renders all active SSH-Remote modal dialogs.
func (w *Workbench) remoteSSHDialogsView(c *ui.Context, p *theme.Palette) {
	w.remotePathPickerView(c, p)
	w.remoteAddHostDialogView(c, p)
	w.remoteAskPassDialogView(c, p)
	w.remotePortForwardDialogView(c, p)
}

// confirmRemotePermanentDelete presents a Danger alert dialog warning that
// remote items are deleted permanently without moving to a trash, with default
// focus placed on Cancel per AGENTS.md.
func (w *Workbench) confirmRemotePermanentDelete(paths []string) {
	if w.ws == nil || len(paths) == 0 {
		return
	}
	gen := w.wsGen
	style := w.pathStyle()
	var body string
	if len(paths) == 1 {
		body = locales.RemoteDeleteSingleBody(style.Base(paths[0]))
	} else {
		body = locales.RemoteDeleteMultipleBody(len(paths))
	}
	targets := append([]string(nil), paths...)
	w.ask = &askRequest{
		title:   locales.RemoteDeleteDialogTitle(),
		body:    body,
		confirm: locales.RemoteDeleteConfirm(),
		danger:  true,
		open:    true,
		do: func() {
			if gen == w.wsGen {
				w.movePathsToTrash(targets)
			}
		},
	}
}
