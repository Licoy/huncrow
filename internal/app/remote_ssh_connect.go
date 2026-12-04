package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func remoteStageLabel(stage remotessh.BootstrapStage) string {
	switch stage {
	case remotessh.StageConnecting:
		return locales.RemoteSSHStageConnecting()
	case remotessh.StageProbing:
		return locales.RemoteSSHStageProbing()
	case remotessh.StageDownloading:
		return locales.RemoteSSHStageDownloading()
	case remotessh.StageUploading:
		return locales.RemoteSSHStageUploading()
	case remotessh.StageStartingDaemon:
		return locales.RemoteSSHStageStartingDaemon()
	case remotessh.StageReady:
		return locales.RemoteSSHStageReady()
	default:
		return locales.RemoteSSHStageConnecting()
	}
}

func formatRemoteStageProgress(p remotessh.BootstrapProgress) string {
	msg := remoteStageLabel(p.Stage)
	if (p.Stage == remotessh.StageDownloading || p.Stage == remotessh.StageUploading) && p.Total > 0 && p.Done >= 0 {
		pct := min(int(p.Done*100/p.Total), 100)
		return fmt.Sprintf("%s (%d%%)", msg, pct)
	}
	return msg
}

func remoteSSHErrorText(err error) string {
	if err == nil {
		return ""
	}
	var rpcErr *remoteproto.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == remoteproto.CodeRestricted {
		return locales.RemoteSSHErrRestricted()
	}
	switch {
	case errors.Is(err, remotessh.ErrHostKeyChanged):
		return locales.RemoteSSHErrHostKeyChanged()
	case errors.Is(err, remotessh.ErrAuthFailed):
		return locales.RemoteSSHErrAuthFailed()
	case errors.Is(err, remotessh.ErrConnectionRefused):
		return locales.RemoteSSHErrConnectionRefused()
	case errors.Is(err, remotessh.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return locales.RemoteSSHErrTimeout()
	case errors.Is(err, remotessh.ErrDNS):
		return locales.RemoteSSHErrDNS()
	case errors.Is(err, remotessh.ErrSSHNotFound):
		return locales.RemoteSSHErrSSHNotFound()
	case errors.Is(err, remotessh.ErrCanceled), errors.Is(err, context.Canceled):
		return locales.RemoteSSHErrCanceled()
	default:
		return err.Error()
	}
}

// connectSSHHost establishes a remote SSH session to target in the background,
// streaming bootstrap stages to the Remote SSH output channel and handling
// interactive SSH_ASKPASS prompts via the UI thread. When remotePath is
// non-empty, the workspace opens automatically after connection; otherwise the
// built-in Remote Path Picker opens at the remote home directory.
func (w *Workbench) connectSSHHost(target remotessh.HostTarget, remotePath string) {
	if w.shutDown {
		return
	}
	authority := target.Authority()
	if authority == "" {
		authority = strings.TrimSpace(target.Host)
	}
	if authority == "" {
		return
	}
	if w.remote.connectCancel != nil {
		w.remote.connectCancel()
		w.remote.connectCancel = nil
	}
	w.remote.connectGen++
	gen := w.remote.connectGen
	ctx, cancel := context.WithCancel(w.ctx)
	w.remote.connectCancel = cancel

	w.remote.authority = authority
	w.remote.remoteRoot = remotePath
	w.remote.connecting = true
	w.remote.disconnected = false
	w.remote.stage = remotessh.StageConnecting
	w.remote.progressMsg = remoteStageLabel(remotessh.StageConnecting)

	w.logf(outputRemote, false, locales.RemoteSSHProgressTitle(authority))
	w.logf(outputRemote, false, w.remote.progressMsg)

	// Snapshot settings and platform hooks on the UI thread.
	sshPath := w.set.RemoteSSHPath
	cfgFile := strings.TrimSpace(target.ConfigFile)
	if cfgFile == "" {
		cfgFile = w.set.RemoteSSHConfigFile
	}
	target.ConfigFile = cfgFile
	connectTimeout := w.set.RemoteSSHConnectTimeout
	keepAliveSec := w.set.RemoteSSHKeepAliveInterval
	installMode := remotessh.InstallMode(w.set.RemoteSSHServerInstallMode)
	downloadURL := strings.TrimSpace(w.set.RemoteSSHServerDownloadURL)
	idleTimeout := time.Duration(w.set.RemoteSSHDaemonIdleTimeout) * time.Minute
	appVersion := w.opts.AppVersion
	appConfig := slices.Clone(w.opts.AppConfig)
	userData := w.opts.UserData
	proxy := w.opts.Proxy
	exeFn := w.opts.Executable
	env := w.processEnv()
	connectFn := w.remote.connectFn
	if connectFn == nil {
		connectFn = remotessh.Connect
	}

	prompter := remotessh.PrompterFunc(func(pctx context.Context, req remotessh.PromptRequest) (remotessh.PromptResponse, error) {
		return w.promptRemoteAskPass(pctx, gen, authority, req)
	})

	go func() {
		var rel remotessh.ReleaseConfig
		if len(appConfig) > 0 {
			if parsed, err := remotessh.ReleaseConfigFromAppConfig(appConfig); err == nil {
				rel = parsed
			}
		}
		if downloadURL != "" {
			rel.BaseURL = downloadURL
		}
		if rel.Version == "" {
			rel.Version = appVersion
		}
		var askPassExe string
		if exeFn != nil {
			if exe, err := exeFn(); err == nil {
				askPassExe = exe
			}
		}
		keepAliveDur := time.Duration(keepAliveSec) * time.Second
		if keepAliveSec == 0 {
			keepAliveDur = -1
		}

		var lastStage remotessh.BootstrapStage
		opts := remotessh.ConnectOptions{
			Authority:         authority,
			AppVersion:        appVersion,
			DaemonIdleTimeout: idleTimeout,
			KeepAliveInterval: keepAliveDur,
			Bootstrap: remotessh.BootstrapOptions{
				Version:     appVersion,
				InstallMode: installMode,
				Release:     rel,
				UserDataDir: userData,
				Proxy:       proxy,
				SSH: remotessh.CommandOptions{
					SSHPath:           sshPath,
					Target:            target,
					ConfigFile:        cfgFile,
					ConnectTimeout:    connectTimeout,
					KeepAliveInterval: keepAliveSec,
					DisableKeepAlive:  keepAliveSec == 0,
					Env:               env,
					AskPassExe:        askPassExe,
					Prompter:          prompter,
				},
				OnProgress: func(prog remotessh.BootstrapProgress) {
					msg := formatRemoteStageProgress(prog)
					stageChanged := prog.Stage != lastStage
					lastStage = prog.Stage
					w.updateLive(func() {
						if gen != w.remote.connectGen {
							return
						}
						w.remote.stage = prog.Stage
						w.remote.progressMsg = msg
						if stageChanged {
							w.logf(outputRemote, false, msg)
						}
					})
				},
			},
		}

		sess, err := connectFn(ctx, opts)
		w.updateLive(func() {
			if gen != w.remote.connectGen {
				if sess != nil {
					go func() { _ = sess.Close() }()
				}
				return
			}
			w.remote.connecting = false
			w.remote.connectCancel = nil
			w.dismissAskPassForCancel()
			if err != nil {
				reason := remoteSSHErrorText(err)
				w.logf(outputRemote, true, locales.RemoteSSHConnectFailed(authority, reason))
				if !errors.Is(err, context.Canceled) && !errors.Is(err, remotessh.ErrCanceled) {
					w.toastAction(locales.RemoteSSHConnectFailed(authority, reason), locales.RemoteSSHShowLog(), w.openRemoteSSHOutput)
				}
				if w.remote.session == nil {
					w.remote.authority = ""
					w.remote.remoteRoot = ""
					w.remote.stage = ""
					w.remote.progressMsg = ""
				}
				w.remote.pendingFiles = nil
				if w.openingWorkspace && remoteuri.IsSSH(w.openingRoot) {
					w.finishFolderRequest(false)
				}
				return
			}
			w.attachRemoteSession(sess, authority, remotePath)
		})
	}()
}

func (w *Workbench) cancelRemoteSSHConnect() {
	if w.remote.connectCancel != nil {
		w.remote.connectCancel()
		w.remote.connectCancel = nil
	}
	w.remote.connectGen++
	w.remote.connecting = false
	w.dismissAskPassForCancel()
	if w.remote.session == nil {
		w.remote.authority = ""
		w.remote.remoteRoot = ""
		w.remote.stage = ""
		w.remote.progressMsg = ""
	}
	w.remote.pendingFiles = nil
	if w.openingWorkspace && remoteuri.IsSSH(w.openingRoot) {
		w.finishFolderRequest(false)
	}
}

// attachRemoteSession installs sess as the window's active remote SSH session,
// wires disconnect/state listeners, and opens remotePath (or the Remote Path
// Picker when remotePath is empty).
func (w *Workbench) attachRemoteSession(sess *remotessh.Session, authority, remotePath string) {
	if sess == nil {
		return
	}
	if authority == "" {
		authority = sess.Authority()
	}
	w.unsubscribeRemoteSession()
	if old := w.remote.session; old != nil && old != sess {
		go func() { _ = old.Close() }()
	}
	w.remote.session = sess
	w.remote.authority = authority
	w.remote.remoteRoot = remotePath
	w.remote.connecting = false
	w.remote.disconnected = sess.State() == remotessh.StateDisconnected
	w.remote.stage = remotessh.StageReady
	w.remote.progressMsg = locales.RemoteSSHStageReady()

	w.remote.unsubState = sess.OnStateChange(func(state remotessh.SessionState, err error) {
		w.updateLive(func() {
			if w.remote.session != sess {
				return
			}
			switch state {
			case remotessh.StateConnected:
				wasDisconnected := w.remote.disconnected
				w.remote.disconnected = false
				w.remote.connecting = false
				w.remote.stage = remotessh.StageReady
				w.remote.progressMsg = locales.RemoteSSHStageReady()
				if wasDisconnected {
					w.logf(outputRemote, false, locales.RemoteSSHReconnectedToast(authority))
					w.toast(locales.RemoteSSHReconnectedToast(authority))
				}
			case remotessh.StateReconnecting:
				w.remote.disconnected = false
				w.remote.progressMsg = locales.RemoteSSHStatusReconnecting(authority)
				w.logf(outputRemote, false, locales.RemoteSSHStatusReconnecting(authority))
			case remotessh.StateDisconnected:
				w.handleRemoteDisconnected(sess, authority, err)
			}
		})
	})
	w.remote.unsubDisc = sess.OnDisconnect(func(err error) {
		w.updateLive(func() {
			w.handleRemoteDisconnected(sess, authority, err)
		})
	})

	w.logf(outputRemote, false, locales.RemoteSSHConnectedToast(authority))
	w.toast(locales.RemoteSSHConnectedToast(authority))

	pending := slices.Clone(w.remote.pendingFiles)
	w.remote.pendingFiles = nil

	if remotePath != "" {
		uri, err := remoteuri.Format(authority, remotePath)
		if err != nil {
			w.toast(locales.OpenFolderFailed(err.Error()))
			if w.openingWorkspace && remoteuri.IsSSH(w.openingRoot) {
				w.finishFolderRequest(false)
			}
			return
		}
		if len(pending) > 0 {
			w.folderFiles = append(w.folderFiles, pending...)
		}
		w.loadFolder(uri)
		return
	}
	if len(pending) > 0 {
		w.openCLIFiles(pending)
		return
	}
	w.openRemotePathPicker(remotePickFolder, w.defaultRemotePickerDir(), func(p string) {
		w.openRemoteFolderPath(p)
	}, nil)
}

func (w *Workbench) handleRemoteDisconnected(sess *remotessh.Session, authority string, err error) {
	if w.remote.session != sess || w.remote.disconnected {
		return
	}
	w.remote.disconnected = true
	w.remote.connecting = false
	msg := locales.RemoteSSHDisconnectedToast(authority)
	if err != nil {
		w.logf(outputRemote, true, msg+": "+remoteSSHErrorText(err))
	} else {
		w.logf(outputRemote, true, msg)
	}
	w.toastAction(msg, locales.RemoteSSHReconnectAction(), w.remoteSSHReconnect)
}

// remoteSSHReconnect attempts to re-establish the active SSH session (or
// reconnect from scratch if no session object exists).
func (w *Workbench) remoteSSHReconnect() {
	if w.shutDown || w.remote.connecting {
		return
	}
	sess := w.remote.session
	host := w.remoteAuthority()
	if sess == nil {
		if host == "" {
			return
		}
		if target, err := remotessh.ParseHostInput(host); err == nil {
			w.connectSSHHost(target, w.remote.remoteRoot)
		}
		return
	}
	if w.remote.connectCancel != nil {
		w.remote.connectCancel()
		w.remote.connectCancel = nil
	}
	w.remote.connectGen++
	gen := w.remote.connectGen
	ctx, cancel := context.WithCancel(w.ctx)
	w.remote.connectCancel = cancel
	w.remote.connecting = true
	w.remote.stage = remotessh.StageConnecting
	w.remote.progressMsg = locales.RemoteSSHStatusReconnecting(host)
	w.logf(outputRemote, false, w.remote.progressMsg)

	go func() {
		err := sess.Reconnect(ctx)
		w.updateLive(func() {
			if gen != w.remote.connectGen || w.remote.session != sess {
				return
			}
			w.remote.connecting = false
			w.remote.connectCancel = nil
			if err != nil {
				w.remote.disconnected = true
				reason := remoteSSHErrorText(err)
				w.logf(outputRemote, true, locales.RemoteSSHConnectFailed(host, reason))
				if !errors.Is(err, context.Canceled) {
					w.toastAction(locales.RemoteSSHConnectFailed(host, reason), locales.RemoteSSHShowLog(), w.openRemoteSSHOutput)
				}
				return
			}
			w.remote.disconnected = false
			w.remote.stage = remotessh.StageReady
			w.remote.progressMsg = locales.RemoteSSHStageReady()
			w.logf(outputRemote, false, locales.RemoteSSHReconnectedToast(host))
			w.toast(locales.RemoteSSHReconnectedToast(host))
		})
	}()
}

func (w *Workbench) unsubscribeRemoteSession() {
	if w.remote.unsubState != nil {
		w.remote.unsubState()
		w.remote.unsubState = nil
	}
	if w.remote.unsubDisc != nil {
		w.remote.unsubDisc()
		w.remote.unsubDisc = nil
	}
}

// teardownRemoteSession cancels any pending connection, dismisses AskPass and
// remote pickers, unsubscribes listeners, and closes the active SSH session.
// When syncClose is true (during window shutdown), sess.Close runs
// synchronously so resources and goroutines exit cleanly before return.
func (w *Workbench) teardownRemoteSession(syncClose bool) {
	if w.remote.connectCancel != nil {
		w.remote.connectCancel()
		w.remote.connectCancel = nil
	}
	w.remote.connectGen++
	w.unsubscribeRemoteSession()
	w.dismissAskPassForCancel()
	w.closeRemotePathPicker(false)
	w.remote.addHost = nil
	w.remote.pendingFiles = nil

	w.closeRemoteSessions()
	sess := w.remote.session
	w.remote.session = nil
	w.remote.wsBackend = nil
	w.remote.searchBackend = nil
	w.remote.authority = ""
	w.remote.remoteRoot = ""
	w.remote.connecting = false
	w.remote.disconnected = false
	w.remote.stage = ""
	w.remote.progressMsg = ""

	if sess != nil {
		if syncClose {
			_ = sess.Close()
		} else {
			go func() { _ = sess.Close() }()
		}
	}
}

// remoteBanner renders a non-blocking banner beneath the title bar while an
// SSH connection is establishing or after a remote session disconnects.
func (w *Workbench) remoteBanner(c *ui.Context, p *theme.Palette) {
	host := w.remoteAuthority()
	if host == "" {
		return
	}
	if w.remote.connecting {
		msg := w.remote.progressMsg
		if msg == "" {
			msg = locales.RemoteSSHProgressTitle(host)
		}
		ui.Row(c.Key("remote-progress-banner")).Height(theme.BannerHeight).Shrink(0).
			Padding(0, theme.Space12).Gap(theme.Space8).Background(p.Select).
			BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).
			Role(ui.RoleStatus).Label(locales.RemoteSSHProgressTitle(host)).Children(func() {
			ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.AccentText).Label(msg)
			ui.Text(c, locales.RemoteSSHProgressTitle(host)).FontSize(theme.FontUI).
				FontWeight(theme.WeightSemibold).TextColor(p.AccentText).SingleLine()
			ui.Text(c, msg).FontSize(theme.FontSmall).TextColor(p.Text2).SingleLine().MinWidth(0).Shrink(1)
			ui.Spacer(c)
			textButton(c.Key("remote-progress-log"), p, locales.RemoteSSHShowLog(), buttonSmall).
				OnClick(w.openRemoteSSHOutput)
			textButton(c.Key("remote-progress-cancel"), p, locales.RemoteSSHProgressCancel(), buttonSmall).
				OnClick(w.cancelRemoteSSHConnect)
		})
		return
	}
	if w.remote.disconnected || (w.remote.session != nil && w.remote.session.State() == remotessh.StateDisconnected) {
		ui.Row(c.Key("remote-disconnect-banner")).Height(theme.BannerHeight).Shrink(0).
			Padding(0, theme.Space12).Gap(theme.Space8).Background(p.WarnSoft).
			BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).
			Role(ui.RoleAlert).Label(locales.RemoteSSHReconnectBanner(host)).Children(func() {
			ui.Icon(c, icons.Warning).FontSize(theme.IconSize).TextColor(p.Warning)
			ui.Text(c, locales.RemoteSSHReconnectBanner(host)).FontSize(theme.FontUI).
				TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1)
			ui.Spacer(c)
			textButton(c.Key("remote-banner-reconnect"), p, locales.RemoteSSHReconnectAction(), buttonSmallPrimary).
				OnClick(w.remoteSSHReconnect)
			textButton(c.Key("remote-banner-log"), p, locales.RemoteSSHShowLog(), buttonSmall).
				OnClick(w.openRemoteSSHOutput)
			IconButton{Icon: icons.Close, Label: actionName(actionRemoteSSHClose), Size: Compact}.
				Build(c.Key("remote-banner-close")).OnClick(w.remoteSSHClose)
		})
	}
}
