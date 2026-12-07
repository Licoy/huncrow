package app

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const remotePortForwardTimeout = 10 * time.Second

// remotePortForwardState tracks the native Port Forwarding modal dialog,
// active add-form inputs, and remote listening port discovery.
type remotePortForwardState struct {
	open             bool
	remotePortInput  string
	localPortInput   string
	remoteHostInput  string
	remotePortHandle ui.Handle
	wantFocus        bool
	forwarding       bool
	stopping         map[string]bool
	errMsg           string

	listening        []remoteproto.ListeningPortDTO
	listeningLoading bool
	listeningErr     string
	listeningGen     uint64
}

func (w *Workbench) remoteSSHPortForwardCount() int {
	sess := w.remote.session
	if sess == nil {
		return 0
	}
	pf := sess.PortForwards()
	if pf == nil {
		return 0
	}
	return len(pf.List())
}

func (w *Workbench) openRemotePortForwardDialog() {
	if !w.isRemote() || w.remote.session == nil {
		return
	}
	pf := &w.remote.ports
	pf.open = true
	pf.errMsg = ""
	pf.wantFocus = true
	w.refreshRemoteListeningPorts()
}

func (w *Workbench) closeRemotePortForwardDialog() {
	pf := &w.remote.ports
	pf.open = false
	pf.errMsg = ""
	pf.forwarding = false
	pf.listeningLoading = false
	pf.listeningErr = ""
	pf.listening = nil
	pf.listeningGen++
	clear(pf.stopping)
}

func parsePortForwardNumber(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, errors.New("empty port")
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > 65535 {
		return 0, errors.New("port out of range")
	}
	return n, nil
}

func normalizeRemoteListenDialHost(host string) string {
	h := strings.TrimSpace(host)
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	switch h {
	case "", "0.0.0.0", "::", "*":
		return "127.0.0.1"
	default:
		return h
	}
}

func formatForwardedPortMapping(f remotessh.PortForwardInfo) string {
	remote := net.JoinHostPort(f.RemoteHost, strconv.Itoa(f.RemotePort))
	host, _, err := net.SplitHostPort(f.LocalAddr)
	if err == nil && host == "127.0.0.1" && f.LocalPort > 0 {
		return locales.RemotePortForwardMapping(f.LocalPort, remote)
	}
	return f.LocalAddr + " → " + remote
}

func findForwardedListeningPort(forwards []remotessh.PortForwardInfo, lp remoteproto.ListeningPortDTO) (remotessh.PortForwardInfo, bool) {
	wantHost := normalizeRemoteListenDialHost(lp.Host)
	wantPort := int(lp.Port)
	for _, f := range forwards {
		if f.RemotePort == wantPort && strings.EqualFold(normalizeRemoteListenDialHost(f.RemoteHost), wantHost) {
			return f, true
		}
	}
	return remotessh.PortForwardInfo{}, false
}

func (w *Workbench) refreshRemoteListeningPorts() {
	sess := w.remote.session
	if sess == nil || sess.PortForwards() == nil {
		return
	}
	pf := &w.remote.ports
	pf.listeningGen++
	gen := pf.listeningGen
	pf.listeningLoading = true
	pf.listeningErr = ""
	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	mgr := sess.PortForwards()
	go func() {
		ctx, cancel := context.WithTimeout(parent, remotePortForwardTimeout)
		defer cancel()
		ports, err := mgr.ListRemoteListening(ctx)
		w.updateLive(func() {
			if gen != w.remote.ports.listeningGen || w.remote.session != sess {
				return
			}
			w.remote.ports.listeningLoading = false
			if err != nil {
				w.remote.ports.listeningErr = locales.RemotePortForwardListeningFailed(remoteSSHErrorText(err))
				return
			}
			w.remote.ports.listeningErr = ""
			w.remote.ports.listening = ports
		})
	}()
}

func (w *Workbench) submitRemotePortForwardForm() {
	pf := &w.remote.ports
	if pf.forwarding {
		return
	}
	remotePort, err := parsePortForwardNumber(pf.remotePortInput)
	if err != nil {
		pf.errMsg = locales.RemotePortForwardInvalidPort()
		return
	}
	localRaw := strings.TrimSpace(pf.localPortInput)
	localPort := 0
	if localRaw != "" {
		localPort, err = parsePortForwardNumber(localRaw)
		if err != nil {
			pf.errMsg = locales.RemotePortForwardInvalidPort()
			return
		}
	}
	remoteHost := strings.TrimSpace(pf.remoteHostInput)
	if remoteHost == "" {
		remoteHost = "127.0.0.1"
	}
	if strings.ContainsAny(remoteHost, " \t\r\n") {
		pf.errMsg = locales.RemotePortForwardInvalidTarget()
		return
	}
	pf.errMsg = ""
	w.startRemotePortForward(localPort, remoteHost, remotePort, true)
}

func (w *Workbench) quickForwardListeningPort(lp remoteproto.ListeningPortDTO) {
	if w.remote.ports.forwarding || lp.Port == 0 {
		return
	}
	w.remote.ports.errMsg = ""
	w.startRemotePortForward(0, normalizeRemoteListenDialHost(lp.Host), int(lp.Port), false)
}

func (w *Workbench) startRemotePortForward(localPort int, remoteHost string, remotePort int, clearForm bool) {
	sess := w.remote.session
	if sess == nil || sess.PortForwards() == nil {
		w.remote.ports.errMsg = locales.RemotePortForwardFailed(remotessh.ErrSessionDisconnected.Error())
		return
	}
	pf := &w.remote.ports
	pf.forwarding = true
	pf.errMsg = ""
	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	mgr := sess.PortForwards()
	go func() {
		ctx, cancel := context.WithTimeout(parent, remotePortForwardTimeout)
		defer cancel()

		var info remotessh.PortForwardInfo
		var err error
		if localPort > 0 {
			info, err = mgr.Forward(ctx, strconv.Itoa(localPort), remoteHost, remotePort)
		} else {
			// Empty local port tries the same port first, falling back to OS-assigned auto port if busy/privileged.
			info, err = mgr.Forward(ctx, strconv.Itoa(remotePort), remoteHost, remotePort)
			if err != nil && ctx.Err() == nil && !errors.Is(err, remotessh.ErrSessionClosed) && !errors.Is(err, remotessh.ErrInvalidConfig) {
				info, err = mgr.Forward(ctx, "", remoteHost, remotePort)
			}
		}

		w.updateLive(func() {
			if w.remote.session != sess {
				if err == nil {
					go func() { _ = mgr.Close(info.ID) }()
				}
				return
			}
			w.remote.ports.forwarding = false
			if err != nil {
				msg := locales.RemotePortForwardFailed(remoteSSHErrorText(err))
				w.remote.ports.errMsg = msg
				w.logf(outputRemote, true, msg)
				return
			}
			w.remote.ports.errMsg = ""
			if clearForm {
				w.remote.ports.remotePortInput = ""
				w.remote.ports.localPortInput = ""
				w.remote.ports.remoteHostInput = ""
			}
			w.logf(outputRemote, false, formatForwardedPortMapping(info))
		})
	}()
}

func (w *Workbench) stopRemotePortForward(id string) {
	sess := w.remote.session
	if sess == nil || sess.PortForwards() == nil || id == "" {
		return
	}
	pf := &w.remote.ports
	if pf.stopping == nil {
		pf.stopping = make(map[string]bool)
	}
	if pf.stopping[id] {
		return
	}
	pf.stopping[id] = true
	mgr := sess.PortForwards()
	go func() {
		err := mgr.Close(id)
		w.updateLive(func() {
			delete(w.remote.ports.stopping, id)
			if err != nil {
				msg := locales.RemotePortForwardFailed(remoteSSHErrorText(err))
				w.remote.ports.errMsg = msg
				w.logf(outputRemote, true, msg)
			}
		})
	}()
}

func (w *Workbench) openForwardedPortInBrowser(info remotessh.PortForwardInfo) {
	w.services.OpenURL("http://" + info.LocalAddr)
}

func (w *Workbench) copyForwardedPortAddr(info remotessh.PortForwardInfo) {
	w.services.WriteClipboard(info.LocalAddr)
	w.toast(locales.RemotePortForwardCopied(info.LocalAddr))
}

func (w *Workbench) remotePortForwardDialogView(c *ui.Context, p *theme.Palette) {
	pf := &w.remote.ports
	if !pf.open {
		return
	}
	sess := w.remote.session
	if sess == nil || sess.PortForwards() == nil {
		pf.open = false
		return
	}
	forwards := sess.PortForwards().List()
	title := locales.RemotePortForwardTitle()

	ui.DialogBase(c.Key("remote-port-forward"), &pf.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.SetupDialogWidth).
			MaxWidthPercent(theme.SetupDialogMaxWidthPercent).
			MaxHeightPercent(theme.DialogMaxHeightPercent).
			Padding(theme.Space20).Gap(theme.Space12).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).
			AlignItems(ui.Stretch).Role(ui.RoleDialog).Label(title)
		panel.Children(func() {
			// Header.
			ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.PortForward).FontSize(theme.IconSize).TextColor(p.AccentText).Shrink(0)
				ui.Text(c, title).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).
					TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
				if host := w.remoteAuthority(); host != "" {
					ui.Text(c, host).Font(theme.CodeFont).FontSize(theme.FontCaption).
						TextColor(p.Text3).SingleLine().Shrink(0)
				}
			})

			// Add Forward Form.
			ui.Column(c.Key("pf-form")).Gap(theme.Space8).Padding(theme.Space10).
				Radius(theme.RadiusM).Background(p.Base).Border(theme.Hairline, p.Line).
				AlignItems(ui.Stretch).Children(func() {
				ui.Row(c).Gap(theme.Space8).AlignItems(ui.End).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
						ui.Text(c, locales.RemotePortForwardRemotePort()).FontSize(theme.FontCaption).TextColor(p.Text2)
						in := ui.TextInput(c.Key("pf-remote-port"), &pf.remotePortInput).
							Bind(&pf.remotePortHandle).
							Placeholder(locales.RemotePortForwardRemotePortPlaceholder()).
							Label(locales.RemotePortForwardRemotePort())
						if in.Submitted() {
							w.submitRemotePortForwardForm()
						}
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
						ui.Text(c, locales.RemotePortForwardLocalPort()).FontSize(theme.FontCaption).TextColor(p.Text2)
						in := ui.TextInput(c.Key("pf-local-port"), &pf.localPortInput).
							Placeholder(locales.RemotePortForwardLocalPlaceholder()).
							Label(locales.RemotePortForwardLocalPort())
						if in.Submitted() {
							w.submitRemotePortForwardForm()
						}
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
						ui.Text(c, locales.RemotePortForwardRemoteHost()).FontSize(theme.FontCaption).TextColor(p.Text2)
						in := ui.TextInput(c.Key("pf-remote-host"), &pf.remoteHostInput).
							Placeholder("127.0.0.1").
							Label(locales.RemotePortForwardRemoteHost())
						if in.Submitted() {
							w.submitRemotePortForwardForm()
						}
					})
					addBtn := textButton(c.Key("pf-add-btn"), p, locales.RemotePortForwardAdd(), buttonPrimary)
					setButtonDisabled(addBtn, pf.forwarding || strings.TrimSpace(pf.remotePortInput) == "")
					addBtn.OnClick(w.submitRemotePortForwardForm)
				})
				if pf.errMsg != "" {
					ui.Box(c.Key("pf-error")).Padding(theme.Space6, theme.Space8).Radius(theme.RadiusS).
						Background(p.ErrSoft).Children(func() {
						ui.Text(c, pf.errMsg).FontSize(theme.FontSmall).TextColor(p.Deleted).Role(ui.RoleAlert)
					})
				}
			})

			if pf.wantFocus {
				pf.wantFocus = false
				w.focusControl(c, &pf.remotePortHandle)
			}

			// Active Forwards list.
			ui.Column(c.Key("pf-active-section")).Gap(theme.Space6).AlignItems(ui.Stretch).Children(func() {
				ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.RemotePortForwardTitle()).FontSize(theme.FontSmall).
						FontWeight(theme.WeightSemibold).TextColor(p.Text2)
					if len(forwards) > 0 {
						ui.Box(c).Padding(theme.Space1, theme.Space6).Radius(theme.RadiusFull).
							Background(p.Select).Children(func() {
							ui.Text(c, strconv.Itoa(len(forwards))).FontSize(theme.FontCount).
								FontWeight(theme.WeightMedium).TextColor(p.AccentText)
						})
					}
				})
				ui.Column(c).Background(p.Base).Border(theme.Hairline, p.Line).Radius(theme.RadiusM).Clip().Children(func() {
					if len(forwards) == 0 {
						ui.Row(c).Padding(theme.Space12).Center().Children(func() {
							ui.Text(c, locales.RemotePortForwardEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3)
						})
						return
					}
					ui.Scroll(c.Key("pf-active-scroll")).MaxHeight(theme.DialogListMax).
						Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).Children(func() {
						ui.Column(c).WidthPercent(100).Gap(theme.Space2).AlignItems(ui.Stretch).Children(func() {
							for _, item := range forwards {
								f := item
								stopping := pf.stopping[f.ID]
								row := ui.Row(c.Key("pf-row-"+f.ID)).Height(theme.OmniRowHeight).
									Padding(0, theme.Space6, 0, theme.Space8).Gap(theme.Space6).
									Radius(theme.RadiusS).AlignItems(ui.Center)
								if row.Hovered() {
									row.Background(p.Hover)
								}
								row.Children(func() {
									ui.Box(c).Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).
										Background(p.Added).Shrink(0)
									ui.Text(c, formatForwardedPortMapping(f)).Font(theme.CodeFont).
										FontSize(theme.FontSmall).TextColor(p.Text).
										Grow(1).MinWidth(0).SingleLine()
									IconButton{
										Icon:     icons.ExternalLink,
										Label:    locales.RemotePortForwardOpenBrowser(),
										Size:     Compact,
										Disabled: stopping,
									}.Build(c.Key("pf-open-" + f.ID)).OnClick(func() {
										w.openForwardedPortInBrowser(f)
									})
									IconButton{
										Icon:     icons.Copy,
										Label:    locales.RemotePortForwardCopyAddr(),
										Size:     Compact,
										Disabled: stopping,
									}.Build(c.Key("pf-copy-" + f.ID)).OnClick(func() {
										w.copyForwardedPortAddr(f)
									})
									IconButton{
										Icon:     icons.Close,
										Label:    locales.RemotePortForwardStop(),
										Size:     Compact,
										Danger:   true,
										Disabled: stopping,
									}.Build(c.Key("pf-stop-" + f.ID)).OnClick(func() {
										w.stopRemotePortForward(f.ID)
									})
								})
							}
						})
					})
				})
			})

			// Remote Listening Ports section.
			ui.Column(c.Key("pf-listening-section")).Gap(theme.Space6).AlignItems(ui.Stretch).Children(func() {
				ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.RemotePortForwardListeningTitle()).FontSize(theme.FontSmall).
						FontWeight(theme.WeightSemibold).TextColor(p.Text2).Grow(1).MinWidth(0)
					IconButton{
						Icon:     icons.Refresh,
						Label:    locales.RemotePortForwardListeningRefresh(),
						Size:     Compact,
						Disabled: pf.listeningLoading,
					}.Build(c.Key("pf-listening-refresh")).OnClick(w.refreshRemoteListeningPorts)
				})
				ui.Column(c).Background(p.Base).Border(theme.Hairline, p.Line).Radius(theme.RadiusM).Clip().Children(func() {
					switch {
					case pf.listeningLoading && len(pf.listening) == 0:
						ui.Row(c).Padding(theme.Space12).Center().Gap(theme.Space8).Children(func() {
							ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.Text3).
								Label(locales.RemotePortForwardListeningLoading())
							ui.Text(c, locales.RemotePortForwardListeningLoading()).
								FontSize(theme.FontSmall).TextColor(p.Text3)
						})
					case pf.listeningErr != "":
						ui.Row(c).Padding(theme.Space10).Children(func() {
							ui.Text(c, pf.listeningErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
						})
					case len(pf.listening) == 0:
						ui.Row(c).Padding(theme.Space12).Center().Children(func() {
							ui.Text(c, locales.RemotePortForwardListeningEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3)
						})
					default:
						ui.Scroll(c.Key("pf-listening-scroll")).MaxHeight(theme.DialogListMax).
							Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).Children(func() {
							ui.Column(c).WidthPercent(100).Gap(theme.Space2).AlignItems(ui.Stretch).Children(func() {
								for i, item := range pf.listening {
									lp := item
									key := "pf-listen-" + strconv.Itoa(i) + "-" + strconv.Itoa(int(lp.Port))
									addr := net.JoinHostPort(lp.Host, strconv.Itoa(int(lp.Port)))
									existing, forwarded := findForwardedListeningPort(forwards, lp)
									row := ui.Row(c.Key(key)).Height(theme.OmniRowHeight).
										Padding(0, theme.Space6, 0, theme.Space8).Gap(theme.Space8).
										Radius(theme.RadiusS).AlignItems(ui.Center)
									if row.Hovered() {
										row.Background(p.Hover)
									}
									row.Children(func() {
										ui.Text(c, addr).Font(theme.CodeFont).FontSize(theme.FontSmall).
											TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
										if lp.Protocol != "" {
											ui.Text(c, lp.Protocol).Font(theme.CodeFont).FontSize(theme.FontCaption).
												TextColor(p.Text3).Shrink(0)
										}
										if forwarded {
											ui.Box(c).Padding(theme.Space2, theme.Space8).Radius(theme.RadiusS).
												Background(p.Select).Children(func() {
												ui.Text(c, locales.RemotePortForwardForwarded()+" · "+existing.LocalAddr).
													FontSize(theme.FontCaption).TextColor(p.AccentText).SingleLine()
											})
										} else {
											btn := textButton(c.Key(key+"-fwd"), p, locales.RemotePortForwardAdd(), buttonSmallPrimary)
											setButtonDisabled(btn, pf.forwarding)
											btn.OnClick(func() { w.quickForwardListeningPort(lp) })
										}
									})
								}
							})
						})
					}
				})
			})

			// Footer.
			ui.Row(c).Gap(theme.Space8).Children(func() {
				ui.Spacer(c)
				textButton(c.Key("pf-close-btn"), p, locales.ActionClose(), buttonNormal).
					OnClick(func() { pf.open = false })
			})
		})
	})
}
