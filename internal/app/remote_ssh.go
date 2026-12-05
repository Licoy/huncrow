package app

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/search"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	actionRemoteSSHConnect     = "remote.ssh.connect"
	actionRemoteSSHOpenFolder  = "remote.ssh.openFolder"
	actionRemoteSSHClose       = "remote.ssh.close"
	actionRemoteSSHReconnect   = "remote.ssh.reconnect"
	actionRemoteSSHNewTerminal = "remote.ssh.newTerminal"
	actionRemoteSSHEditConfig  = "remote.ssh.editConfig"
	actionRemoteSSHPortForward = "remote.ssh.portForward"
)

// remoteSSHState tracks the active SSH-Remote session, connection lifecycle,
// and interactive dialogs for one Workbench window.
type remoteSSHState struct {
	session             *remotessh.Session
	wsBackend           *remotessh.WorkspaceBackend
	searchBackend       search.RemoteBackend
	authority           string
	remoteRoot          string
	connecting          bool
	stage               remotessh.BootstrapStage
	progressMsg         string
	connectCancel       context.CancelFunc
	connectGen          uint64
	disconnected        bool
	manualClose         bool
	reconnecting        bool
	autoReconnecting    bool
	reconnectAttempt    int
	reconnectMax        int
	reconnectBackoffs   []time.Duration
	reconnectCancel     context.CancelFunc
	reconnectGen        uint64
	unsubState          func()
	unsubDisc           func()
	pendingFiles        []cli.Target
	connectFn           func(context.Context, remotessh.ConnectOptions) (*remotessh.Session, error)
	pickUploadFilesFn   func(mygo.OpenDialogOptions) ([]string, error)
	pickDownloadSaveFn  func(mygo.SaveDialogOptions) (string, error)
	pickIdentityFileFn  func(mygo.OpenDialogOptions) ([]string, error)
	sessionSecrets      *remotessh.SessionSecretCache
	activePrompter      *remotessh.CachingPrompter
	settingsHostsLoaded bool
	settingsHostsConfig string
	deletingHosts       map[string]bool
	acpEnv              []string
	askPass             *remoteAskPassModal
	picker              remotePathPickerState
	hostPicker          remoteHostPickerState
	addHost             *remoteAddHostDialog
	ports               remotePortForwardState
}

func (w *Workbench) sshSessionSecrets() *remotessh.SessionSecretCache {
	if w.remote.sessionSecrets == nil {
		w.remote.sessionSecrets = remotessh.NewSessionSecretCache()
	}
	return w.remote.sessionSecrets
}

func (w *Workbench) clearRemoteSessionSecrets() {
	if w.remote.sessionSecrets != nil {
		w.remote.sessionSecrets.ClearAll()
	}
	if w.remote.activePrompter != nil {
		w.remote.activePrompter.ClearHandshake()
		w.remote.activePrompter = nil
	}
}

func (w *Workbench) remoteSSHHostAuthFor(authority string) (settings.RemoteSSHHostAuth, bool) {
	canon := settings.NormalizeRemoteSSHHostKey(authority)
	if canon == "" || len(w.set.RemoteSSHHostAuth) == 0 {
		return settings.RemoteSSHHostAuth{}, false
	}
	if auth, ok := w.set.RemoteSSHHostAuth[canon]; ok {
		return auth, true
	}
	for k, auth := range w.set.RemoteSSHHostAuth {
		if settings.NormalizeRemoteSSHHostKey(k) == canon {
			return auth, true
		}
	}
	return settings.RemoteSSHHostAuth{}, false
}

// isRemote reports whether this window is connected to or targeting a remote
// SSH host.
func (w *Workbench) isRemote() bool {
	return w.remote.session != nil || w.remoteAuthority() != ""
}

// remoteAuthority returns the active remote SSH authority for this window, or
// "" for a local window.
func (w *Workbench) remoteAuthority() string {
	if w.remote.authority != "" {
		return w.remote.authority
	}
	if w.remote.session != nil {
		if auth := w.remote.session.Authority(); auth != "" {
			return auth
		}
	}
	if w.ws != nil {
		if target, ok := remoteuri.Parse(w.ws.ID()); ok {
			return target.Authority
		}
	}
	return ""
}

// sameRemoteAuthority reports whether two SSH authorities denote the same host
// (comparing host portions case-insensitively while preserving user and port).
func sameRemoteAuthority(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ua, errA := remoteuri.Format(a, "/")
	ub, errB := remoteuri.Format(b, "/")
	if errA == nil && errB == nil {
		return remoteuri.Equal(ua, ub)
	}
	return strings.EqualFold(a, b)
}

// hasRemoteAuthority reports whether this window targets the given SSH
// authority (comparing host portions case-insensitively via remoteuri).
func (w *Workbench) hasRemoteAuthority(authority string) bool {
	return sameRemoteAuthority(w.remoteAuthority(), authority)
}

// pathStyle returns the lexical path rules of the active workspace (POSIX for
// remote SSH windows, local host semantics otherwise).
func (w *Workbench) pathStyle() fsutil.PathStyle {
	if w.ws != nil {
		return w.ws.Style()
	}
	if w.isRemote() {
		return fsutil.POSIXStyle()
	}
	return fsutil.LocalStyle()
}

// remoteOS returns the target operating system name ("linux", "darwin", etc.)
// for remote SSH sessions, falling back to w.goos for local windows.
func (w *Workbench) remoteOS() string {
	if w.remote.session != nil {
		if osName := strings.TrimSpace(w.remote.session.Info().OS); osName != "" {
			return osName
		}
	}
	if w.isRemote() {
		return "linux"
	}
	return w.goos
}

// workspaceID returns the stable identifier of the open workspace, or "" when
// no workspace is open.
func (w *Workbench) workspaceID() string {
	if w.ws != nil {
		return w.ws.ID()
	}
	return ""
}

// remoteWorkspaceHandleID returns the huncrow-remote workspace handle ID for
// the active remote workspace, or "" if none is open.
func (w *Workbench) remoteWorkspaceHandleID() string {
	if w.remote.wsBackend != nil {
		return w.remote.wsBackend.HandleID()
	}
	return ""
}

// openRemoteAuthority attaches this window to a CLI --remote authority when no
// remote folder path was passed.
func (w *Workbench) openRemoteAuthority(authority string, files []cli.Target) {
	if authority == "" {
		w.openCLIFiles(files)
		return
	}
	if w.remote.session != nil && w.hasRemoteAuthority(authority) {
		if len(files) > 0 {
			w.openCLIFiles(files)
		} else {
			w.remoteSSHOpenFolder()
		}
		return
	}
	target, err := remotessh.ParseHostInput(authority)
	if err != nil {
		w.toast(locales.RemoteSSHConnectFailed(authority, err.Error()))
		return
	}
	w.remote.pendingFiles = append(w.remote.pendingFiles[:0], files...)
	w.connectSSHHost(target, "")
}

func (w *Workbench) remoteSSHConnect() {
	w.openRemoteHostPicker()
}

func (w *Workbench) remoteSSHOpenFolder() {
	if !w.isRemote() || w.remote.session == nil {
		w.openRemoteHostPicker()
		return
	}
	w.openRemotePathPicker(remotePickFolder, w.defaultRemotePickerDir(), func(posixPath string) {
		w.openRemoteFolderPath(posixPath)
	}, nil)
}

func (w *Workbench) defaultRemotePickerDir() string {
	if w.ws != nil && w.ws.IsRemote() && w.ws.Root() != "" {
		return w.ws.Root()
	}
	if w.remote.remoteRoot != "" {
		return w.remote.remoteRoot
	}
	if w.remote.session != nil && w.remote.session.HomeDir() != "" {
		return w.remote.session.HomeDir()
	}
	return "/"
}

func (w *Workbench) openRemoteFolderPath(posixPath string) {
	auth := w.remoteAuthority()
	if auth == "" || posixPath == "" {
		return
	}
	uri, err := remoteuri.Format(auth, posixPath)
	if err != nil {
		w.toast(locales.OpenFolderFailed(err.Error()))
		return
	}
	w.openFolder(uri)
}

func (w *Workbench) remoteSSHClose() {
	if w.ws != nil && w.ws.IsRemote() {
		w.closeFolderThen(func() {
			w.teardownRemoteSession(false)
		})
		return
	}
	w.teardownRemoteSession(false)
}

func (w *Workbench) remoteSSHNewTerminal() {
	if !w.isRemote() {
		return
	}
	w.openRemoteTerminal("")
}

func (w *Workbench) remoteSSHPortForward() {
	if !w.isRemote() || w.remote.session == nil {
		return
	}
	w.openRemotePortForwardDialog()
}

// openRemoteSSHOutput switches the bottom panel to the Remote SSH output log.
func (w *Workbench) openRemoteSSHOutput() {
	w.bottomOpen = true
	w.section = sectionOutput
	w.output.channel = outputRemote
	w.output.tail = true
}

// remoteSSHConfigPath returns the local OpenSSH config file configured by
// remote.ssh.configFile, or ~/.ssh/config by default.
func (w *Workbench) remoteSSHConfigPath() string {
	raw := strings.TrimSpace(w.set.RemoteSSHConfigFile)
	home := w.opts.HomeDir
	if raw == "" {
		if home == "" {
			return ""
		}
		return filepath.Join(home, ".ssh", "config")
	}
	if home != "" {
		if raw == "~" {
			return home
		}
		if strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
			return filepath.Join(home, raw[2:])
		}
	}
	return filepath.Clean(raw)
}

// remoteSSHEditConfig opens the user's local OpenSSH config file in an editor
// tab, creating it if it does not yet exist in an existing parent directory.
func (w *Workbench) remoteSSHEditConfig() {
	path := w.remoteSSHConfigPath()
	if path == "" {
		return
	}
	if t := w.tabFor(path); t != nil {
		w.activate(t.id, true)
		return
	}
	if w.ws == nil && !w.ensureStandaloneDrafts(w.remoteSSHEditConfig, nil) {
		return
	}
	go func() {
		var err error
		if _, statErr := document.Stat(path); errors.Is(statErr, fs.ErrNotExist) {
			_, err = document.Save(path, "", document.UTF8, document.LF, document.Stamp{}, document.SaveOptions{})
		}
		w.updateLive(func() {
			if err != nil {
				w.toast(locales.SaveFailed(filepath.Base(path), err.Error()))
				return
			}
			w.openExternalFile(path, false)
		})
	}()
}

// statusRemote renders the bottom-left remote indicator in the status bar:
// active SSH badge (connected/connecting/reconnecting/disconnected), WSL badge
// when inside a WSL workspace, or a compact remote trigger icon when local.
func (w *Workbench) statusRemote(c *ui.Context, p *theme.Palette) {
	if w.isRemote() {
		w.statusRemoteSSH(c, p)
		w.statusRemotePorts(c, p)
		return
	}
	if _, ok := w.currentWSLTarget(); ok {
		w.statusWSL(c, p)
		return
	}
	btn := IconButton{
		Icon:    icons.RemoteSSH,
		Label:   locales.RemoteStatusLocalLabel(),
		Tooltip: locales.RemoteStatusLocalTooltip(),
		Size:    Compact,
	}.Build(c.Key("status-remote"))
	w.popupMenu(c, p, btn, popupMenuOptions{
		ID:           "status-remote",
		At:           ui.AnchorTopStart,
		Self:         ui.AnchorBottomStart,
		MarginBottom: theme.Space4,
	}, w.statusLocalRemoteMenuEntries)
}

func (w *Workbench) statusLocalRemoteMenuEntries() []menuEntry {
	entries := []menuEntry{
		{
			Icon:  icons.RemoteSSH,
			Label: actionName(actionRemoteSSHConnect),
			Do:    func() { w.run(actionRemoteSSHConnect) },
		},
		{
			Icon:  icons.FolderOpen,
			Label: locales.ActionOpenFolderEllipsis(),
			Do:    w.chooseFolder,
		},
	}
	if w.isWindows() {
		entries = append(entries, menuEntry{
			Icon:  icons.Terminal,
			Label: actionName(actionWSLOpenFolder),
			Do:    func() { w.run(actionWSLOpenFolder) },
		})
	}
	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{
			Icon:  icons.OpenFile,
			Label: actionName(actionRemoteSSHEditConfig),
			Do:    func() { w.run(actionRemoteSSHEditConfig) },
		},
	)
	return entries
}

type remoteStatusKind int

const (
	remoteStatusConnected remoteStatusKind = iota
	remoteStatusConnecting
	remoteStatusReconnecting
	remoteStatusDisconnected
)

func (w *Workbench) remoteStatusVisual(p *theme.Palette) (kind remoteStatusKind, label, tip string, bg, fg ui.Color) {
	host := w.remoteAuthority()
	sess := w.remote.session
	var state remotessh.SessionState
	if sess != nil {
		state = sess.State()
	}
	switch {
	case w.remote.connecting || state == remotessh.StateConnecting:
		kind = remoteStatusConnecting
		label = locales.RemoteSSHStatusConnecting(host)
		tip = w.remote.progressMsg
		if tip == "" {
			tip = locales.RemoteSSHProgressTitle(host)
		}
		bg, fg = p.Select, p.AccentText
	case w.remote.reconnecting || state == remotessh.StateReconnecting:
		kind = remoteStatusReconnecting
		label = locales.RemoteSSHStatusReconnecting(host)
		tip = w.remote.progressMsg
		if tip == "" {
			tip = locales.RemoteSSHStatusReconnecting(host)
		}
		bg, fg = p.WarnSoft, p.Warning
	case w.remote.disconnected || state == remotessh.StateDisconnected:
		kind = remoteStatusDisconnected
		label = locales.RemoteSSHStatusDisconnected(host)
		tip = locales.RemoteSSHStatusDisconnectedTooltip(host)
		bg, fg = p.DiffDeletedTint(), p.Deleted
	default:
		kind = remoteStatusConnected
		label = locales.RemoteSSHStatusConnected(host)
		tip = w.remoteSSHTooltip(host)
		bg, fg = p.Select, p.AccentText
	}
	return kind, label, tip, bg, fg
}

func (w *Workbench) remoteSSHTooltip(host string) string {
	platform := "ssh"
	var latencyMs int
	if sess := w.remote.session; sess != nil {
		info := sess.Info()
		switch {
		case info.OS != "" && info.Arch != "":
			platform = info.OS + "/" + info.Arch
		case info.OS != "":
			platform = info.OS
		}
		if d := sess.Latency(); d > 0 {
			latencyMs = max(int(d.Milliseconds()), 1)
		}
	}
	var base string
	if latencyMs > 0 {
		base = locales.RemoteSSHStatusTooltipLatency(host, platform, latencyMs)
	} else {
		base = locales.RemoteSSHStatusTooltip(host, platform)
	}
	if count := w.remoteSSHPortForwardCount(); count > 0 {
		return base + " · " + locales.RemotePortForwardCountBadge(count)
	}
	return base
}

func (w *Workbench) statusRemotePorts(c *ui.Context, p *theme.Palette) {
	count := w.remoteSSHPortForwardCount()
	if count <= 0 {
		return
	}
	badge := locales.RemotePortForwardCountBadge(count)
	tip := locales.RemotePortForwardTitle() + " · " + badge
	btn := statusButton(c.Key("status-remote-ports"), p, tip, tip, func() {
		ui.Icon(c, icons.PortForward).FontSize(theme.IconSmall).TextColor(p.AccentText)
		ui.Text(c, strconv.Itoa(count)).TextColor(p.AccentText)
	})
	if btn.Hovered() || btn.Pressed() {
		btn.Background(p.Hover.Over(p.Select)).TextColor(p.AccentText)
	} else {
		btn.Background(p.Select).TextColor(p.AccentText)
	}
	btn.OnClick(w.remoteSSHPortForward)
}

func (w *Workbench) statusRemoteSSH(c *ui.Context, p *theme.Palette) {
	kind, label, tip, bg, fg := w.remoteStatusVisual(p)
	btn := statusButton(c.Key("status-remote"), p, label, tip, func() {
		switch kind {
		case remoteStatusConnecting, remoteStatusReconnecting:
			ui.Spinner(c).FontSize(theme.IconSmall).TextColor(fg).Label(label)
		case remoteStatusDisconnected:
			ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(fg)
		default:
			ui.Icon(c, icons.RemoteSSH).FontSize(theme.IconSmall).TextColor(fg)
		}
		ui.Text(c, label).TextColor(fg)
	})
	if btn.Hovered() || btn.Pressed() {
		btn.Background(p.Hover.Over(bg)).TextColor(fg)
	} else {
		btn.Background(bg).TextColor(fg)
	}
	w.popupMenu(c, p, btn, popupMenuOptions{
		ID:           "status-remote",
		At:           ui.AnchorTopStart,
		Self:         ui.AnchorBottomStart,
		MarginBottom: theme.Space4,
	}, w.statusRemoteSSHMenuEntries)
}

func (w *Workbench) statusRemoteSSHMenuEntries() []menuEntry {
	host := w.remoteAuthority()
	return []menuEntry{
		{
			Icon:  icons.FolderOpen,
			Label: actionName(actionRemoteSSHOpenFolder),
			Do:    func() { w.run(actionRemoteSSHOpenFolder) },
		},
		{
			Icon:  icons.Terminal,
			Label: locales.RemoteSSHNewTerminalInHost(host),
			Do:    func() { w.run(actionRemoteSSHNewTerminal) },
		},
		{
			Icon:  icons.PortForward,
			Label: actionName(actionRemoteSSHPortForward),
			Do:    func() { w.run(actionRemoteSSHPortForward) },
		},
		{Sep: true},
		{
			Icon:  icons.Reconnect,
			Label: actionName(actionRemoteSSHReconnect),
			Do:    func() { w.run(actionRemoteSSHReconnect) },
		},
		{
			Icon:  icons.Disconnect,
			Label: actionName(actionRemoteSSHClose),
			Do:    func() { w.run(actionRemoteSSHClose) },
		},
		{Sep: true},
		{
			Icon:  icons.OpenFile,
			Label: actionName(actionRemoteSSHEditConfig),
			Do:    func() { w.run(actionRemoteSSHEditConfig) },
		},
	}
}
