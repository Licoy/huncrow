package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/settings"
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

func (w *Workbench) persistUpdatedSSHPassword(
	ctx context.Context,
	hostKey, oldRef string,
	newPassword []byte,
	userData string,
	sshSecrets remotessh.SecretStore,
) (string, error) {
	if userData == "" {
		return "", errors.New("user data directory is unavailable")
	}
	cs, err := w.sshCredStore.get(userData, sshSecrets)
	if err != nil {
		return "", err
	}
	settingsPath := SettingsPath(userData)
	var saved settings.RemoteSSHHostAuth
	newRef, err := cs.ReplacePassword(ctx, hostKey, oldRef, newPassword, false, func(ref string) error {
		entry := settings.RemoteSSHHostAuth{
			AuthType:      settings.RemoteSSHAuthPassword,
			CredentialRef: ref,
		}
		if err := settings.SaveRemoteSSHHostAuth(settingsPath, hostKey, entry); err != nil {
			return err
		}
		saved = entry
		return nil
	})
	if err != nil && !errors.Is(err, remotessh.ErrSecretCleanupFailed) {
		return "", err
	}
	w.updateLive(func() {
		if w.set.RemoteSSHHostAuth == nil {
			w.set.RemoteSSHHostAuth = make(map[string]settings.RemoteSSHHostAuth)
		}
		if w.applied.RemoteSSHHostAuth == nil {
			w.applied.RemoteSSHHostAuth = make(map[string]settings.RemoteSSHHostAuth)
		}
		w.set.RemoteSSHHostAuth[hostKey] = saved
		w.applied.RemoteSSHHostAuth[hostKey] = saved
		w.watchSettings()
	})
	return newRef, nil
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
	w.remote.manualClose = false
	w.remote.reconnecting = false
	w.remote.autoReconnecting = false
	w.remote.reconnectAttempt = 0
	w.remote.reconnectMax = 0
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
	hostKey := settings.NormalizeRemoteSSHHostKey(authority)
	hostAuth, hasHostAuth := w.remoteSSHHostAuthFor(authority)
	if target.AuthType == remotessh.AuthAuto && hasHostAuth && hostAuth.AuthType != "" {
		target.AuthType = remotessh.AuthType(hostAuth.AuthType)
	}
	connectTimeout := w.set.RemoteSSHConnectTimeout
	keepAliveSec := w.set.RemoteSSHKeepAliveInterval
	installMode := remotessh.InstallMode(w.set.RemoteSSHServerInstallMode)
	downloadURL := strings.TrimSpace(w.set.RemoteSSHServerDownloadURL)
	idleTimeout := time.Duration(w.set.RemoteSSHDaemonIdleTimeout) * time.Minute
	appVersion := w.opts.AppVersion
	appConfig := slices.Clone(w.opts.AppConfig)
	userData := w.opts.UserData
	sshSecrets := w.opts.SSHSecrets
	credStore := &w.sshCredStore
	proxy := w.opts.Proxy
	exeFn := w.opts.Executable
	devProvider := w.opts.RemoteDevProvider
	env := w.processEnv()
	connectFn := w.remote.connectFn
	if connectFn == nil {
		connectFn = remotessh.Connect
	}

	sessionCache := w.sshSessionSecrets()
	handshakeCache := remotessh.NewSessionSecretCache()
	var persistedRef atomic.Value
	persistedRef.Store(hostAuth.CredentialRef)

	uiPrompter := remotessh.PrompterFunc(func(pctx context.Context, req remotessh.PromptRequest) (remotessh.PromptResponse, error) {
		return w.promptRemoteAskPass(pctx, gen, authority, req)
	})
	prompter := remotessh.NewCachingPrompter(remotessh.CachingPrompterOptions{
		HostKey:        hostKey,
		SessionCache:   sessionCache,
		HandshakeCache: handshakeCache,
		HasPersisted: func() bool {
			ref, _ := persistedRef.Load().(string)
			return ref != ""
		},
		LoadPersisted: func(pctx context.Context) ([]byte, error) {
			ref, _ := persistedRef.Load().(string)
			if ref == "" {
				return nil, remotessh.ErrSecretNotFound
			}
			cs, err := credStore.get(userData, sshSecrets)
			if err != nil {
				return nil, err
			}
			return cs.Load(pctx, hostKey, ref)
		},
		UpdatePersisted: func(pctx context.Context, newPassword []byte) error {
			oldRef, _ := persistedRef.Load().(string)
			newRef, err := w.persistUpdatedSSHPassword(pctx, hostKey, oldRef, newPassword, userData, sshSecrets)
			if err != nil {
				return err
			}
			persistedRef.Store(newRef)
			w.updateLive(func() {
				w.toast(locales.RemoteSSHAskPassUpdatedSaved(authority))
			})
			return nil
		},
		OnPersistError: func(err error) {
			w.updateLive(func() {
				msg := locales.RemoteSSHAskPassUpdateSavedFailed(err.Error())
				w.logf(outputRemote, true, msg)
				w.toast(msg)
			})
		},
		UI: uiPrompter,
	})
	if prev := w.remote.activePrompter; prev != nil {
		prev.ClearHandshake()
	}
	w.remote.activePrompter = prompter

	go func() {
		defer prompter.ClearHandshake()
		var rel remotessh.ReleaseConfig
		if len(appConfig) > 0 {
			if parsed, err := remotessh.ReleaseConfigFromAppConfig(appConfig); err == nil {
				rel = parsed
			}
		}
		if downloadURL != "" {
			rel.BaseURL = downloadURL
			devProvider = nil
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

		lastStage := remotessh.StageConnecting
		opts := remotessh.ConnectOptions{
			Authority:         authority,
			AppVersion:        appVersion,
			DaemonIdleTimeout: idleTimeout,
			KeepAliveInterval: keepAliveDur,
			Bootstrap: remotessh.BootstrapOptions{
				Version:     appVersion,
				InstallMode: installMode,
				Release:     rel,
				DevProvider: devProvider,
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
		w.closeRemoteSessions()
		go func() { _ = old.Close() }()
	}
	w.remote.session = sess
	w.remote.authority = authority
	w.remote.remoteRoot = remotePath
	w.remote.connecting = false
	w.remote.manualClose = false
	w.remote.reconnecting = false
	w.remote.autoReconnecting = false
	w.remote.reconnectAttempt = 0
	w.remote.reconnectMax = 0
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
				if w.remote.disconnected || w.remote.reconnecting {
					w.finishRemoteReconnectSuccess(sess, authority)
				} else {
					w.remote.connecting = false
					w.remote.stage = remotessh.StageReady
					w.remote.progressMsg = locales.RemoteSSHStageReady()
				}
			case remotessh.StateReconnecting:
				w.remote.disconnected = false
				w.remote.reconnecting = true
				if w.remote.progressMsg == "" || w.remote.progressMsg == locales.RemoteSSHStageReady() {
					w.remote.progressMsg = locales.RemoteSSHStatusReconnecting(authority)
				}
			case remotessh.StateDisconnected:
				if !w.remote.reconnecting && !w.remote.manualClose {
					w.remote.disconnected = true
					w.remote.connecting = false
				}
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

var defaultRemoteReconnectBackoffs = []time.Duration{
	1 * time.Second,
	3 * time.Second,
}

func (w *Workbench) handleRemoteDisconnected(sess *remotessh.Session, authority string, err error) {
	if w.remote.session != sess || w.remote.manualClose || w.shutDown {
		return
	}
	msg := locales.RemoteSSHDisconnectedToast(authority)
	if err != nil {
		w.logf(outputRemote, true, msg+": "+remoteSSHErrorText(err))
	} else {
		w.logf(outputRemote, true, msg)
	}
	if w.remote.reconnecting || w.remote.connecting {
		return
	}
	w.startAutoReconnect(sess, authority)
}

// startAutoReconnect runs bounded automatic reconnect backoff (1s then 3s by
// default) after an unexpected transport drop on a reconnectable session.
func (w *Workbench) startAutoReconnect(sess *remotessh.Session, authority string) {
	if w.shutDown || w.remote.manualClose || w.remote.session != sess || w.remote.reconnecting || w.remote.connecting {
		return
	}
	w.stopRemoteReconnectTask()
	backoffs := w.remote.reconnectBackoffs
	if len(backoffs) == 0 {
		backoffs = defaultRemoteReconnectBackoffs
	}
	backoffs = slices.Clone(backoffs)

	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	w.remote.reconnectGen++
	gen := w.remote.reconnectGen
	w.remote.reconnectCancel = cancel
	w.remote.reconnecting = true
	w.remote.autoReconnecting = true
	w.remote.disconnected = false
	w.remote.reconnectAttempt = 1
	w.remote.reconnectMax = len(backoffs)
	w.remote.progressMsg = locales.RemoteSSHAutoReconnectAttempt(authority, 1, len(backoffs))
	w.logf(outputRemote, false, w.remote.progressMsg)

	go func() {
		defer cancel()
		var lastErr error
		for i, delay := range backoffs {
			attempt := i + 1
			if attempt > 1 {
				w.updateLive(func() {
					if gen != w.remote.reconnectGen || w.remote.session != sess {
						return
					}
					w.remote.reconnectAttempt = attempt
					w.remote.progressMsg = locales.RemoteSSHAutoReconnectAttempt(authority, attempt, len(backoffs))
					w.logf(outputRemote, false, w.remote.progressMsg)
				})
			}
			if delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-sess.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			if ctx.Err() != nil {
				return
			}
			err := sess.Reconnect(ctx)
			if err == nil {
				w.updateLive(func() {
					if gen != w.remote.reconnectGen || w.remote.session != sess {
						return
					}
					w.finishRemoteReconnectSuccess(sess, authority)
				})
				return
			}
			lastErr = err
			if errors.Is(err, remotessh.ErrReconnectUnsupported) ||
				errors.Is(err, remotessh.ErrSessionClosed) ||
				errors.Is(err, remotessh.ErrCanceled) ||
				errors.Is(err, remotessh.ErrAuthFailed) ||
				ctx.Err() != nil {
				break
			}
		}
		if ctx.Err() != nil {
			return
		}
		w.updateLive(func() {
			if gen != w.remote.reconnectGen || w.remote.session != sess {
				return
			}
			w.finishRemoteReconnectFailure(sess, authority, lastErr)
		})
	}()
}

func (w *Workbench) stopRemoteReconnectTask() {
	if w.remote.reconnectCancel != nil {
		w.remote.reconnectCancel()
		w.remote.reconnectCancel = nil
	}
	w.remote.reconnectGen++
	w.remote.reconnecting = false
	w.remote.autoReconnecting = false
	w.remote.reconnectAttempt = 0
	w.remote.reconnectMax = 0
}

// cancelRemoteAutoReconnect aborts any in-flight automatic or manual reconnect
// attempt and leaves the window cleanly in the Disconnected state with the
// Reconnect banner action available.
func (w *Workbench) cancelRemoteAutoReconnect() {
	wasReconnecting := w.remote.reconnecting
	w.stopRemoteReconnectTask()
	if w.remote.session != nil && w.remote.session.State() != remotessh.StateConnected {
		w.remote.disconnected = true
		w.remote.progressMsg = ""
	}
	if wasReconnecting {
		w.logf(outputRemote, false, locales.RemoteSSHErrCanceled())
	}
}

func (w *Workbench) finishRemoteReconnectSuccess(sess *remotessh.Session, authority string) {
	if w.remote.session != sess {
		return
	}
	w.stopRemoteReconnectTask()
	w.remote.connecting = false
	w.remote.disconnected = false
	w.remote.stage = remotessh.StageReady
	w.remote.progressMsg = locales.RemoteSSHStageReady()

	w.refreshRemoteAfterReconnect()
	w.logf(outputRemote, false, locales.RemoteSSHReconnectedToast(authority))
	w.toast(locales.RemoteSSHReconnectedToast(authority))
}

func (w *Workbench) finishRemoteReconnectFailure(sess *remotessh.Session, authority string, err error) {
	if w.remote.session != sess {
		return
	}
	w.stopRemoteReconnectTask()
	w.remote.connecting = false
	w.remote.disconnected = true
	w.remote.progressMsg = ""
	msg := locales.RemoteSSHDisconnectedToast(authority)
	if err != nil && !errors.Is(err, remotessh.ErrReconnectUnsupported) {
		reason := remoteSSHErrorText(err)
		w.logf(outputRemote, true, locales.RemoteSSHConnectFailed(authority, reason))
		if !errors.Is(err, context.Canceled) {
			w.toastAction(msg, locales.RemoteSSHReconnectAction(), w.remoteSSHReconnect)
		}
		return
	}
	w.toastAction(msg, locales.RemoteSSHReconnectAction(), w.remoteSSHReconnect)
}

func (w *Workbench) refreshRemoteAfterReconnect() {
	if w.ws != nil && w.ws.IsRemote() {
		if root := w.ws.Root(); root != "" {
			w.listDir(root)
			for dir := range w.tree.state.Open.All() {
				w.listDir(dir)
			}
		}
		for _, t := range w.tabs {
			if t.path != "" {
				w.check(t)
			}
		}
		if w.trust.ctx != nil {
			w.refreshGit()
		}
	}
	if w.remote.ports.open {
		w.refreshRemoteListeningPorts()
	}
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
	w.stopRemoteReconnectTask()
	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	w.remote.reconnectGen++
	gen := w.remote.reconnectGen
	w.remote.reconnectCancel = cancel
	w.remote.reconnecting = true
	w.remote.autoReconnecting = false
	w.remote.disconnected = false
	w.remote.stage = remotessh.StageConnecting
	w.remote.progressMsg = locales.RemoteSSHStatusReconnecting(host)
	w.logf(outputRemote, false, w.remote.progressMsg)

	go func() {
		defer cancel()
		err := sess.Reconnect(ctx)
		w.updateLive(func() {
			if gen != w.remote.reconnectGen || w.remote.session != sess {
				return
			}
			if err != nil {
				w.finishRemoteReconnectFailure(sess, host, err)
				return
			}
			w.finishRemoteReconnectSuccess(sess, host)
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
	w.remote.manualClose = true
	if w.remote.connectCancel != nil {
		w.remote.connectCancel()
		w.remote.connectCancel = nil
	}
	w.remote.connectGen++
	w.stopRemoteReconnectTask()
	w.unsubscribeRemoteSession()
	w.dismissAskPassForCancel()
	w.clearRemoteSessionSecrets()
	w.closeRemotePathPicker(false)
	w.closeRemotePortForwardDialog()
	w.remote.addHost = nil
	w.remote.pendingFiles = nil

	w.resetRemoteAIRuntime()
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
// SSH connection is establishing, reconnecting, or after a remote session disconnects.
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
	if w.remote.reconnecting || (w.remote.session != nil && w.remote.session.State() == remotessh.StateReconnecting) {
		msg := w.remote.progressMsg
		if msg == "" {
			msg = locales.RemoteSSHStatusReconnecting(host)
		}
		ui.Row(c.Key("remote-reconnecting-banner")).Height(theme.BannerHeight).Shrink(0).
			Padding(0, theme.Space12).Gap(theme.Space8).Background(p.WarnSoft).
			BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).
			Role(ui.RoleStatus).Label(msg).Children(func() {
			ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.Warning).Label(msg)
			ui.Text(c, msg).FontSize(theme.FontUI).FontWeight(theme.WeightMedium).
				TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1)
			ui.Spacer(c)
			textButton(c.Key("remote-reconnecting-log"), p, locales.RemoteSSHShowLog(), buttonSmall).
				OnClick(w.openRemoteSSHOutput)
			textButton(c.Key("remote-reconnecting-cancel"), p, locales.RemoteSSHAutoReconnectCancel(), buttonSmall).
				OnClick(w.cancelRemoteAutoReconnect)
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
