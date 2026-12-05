package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fileicons"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const remotePickerListTimeout = 10 * time.Second

// remoteHostPickerState tracks asynchronous ~/.ssh/config loading for pickSSH.
type remoteHostPickerState struct {
	loading bool
	hosts   []remotessh.HostConfig
	err     error
	gen     uint64
}

// remoteAddHostDialog holds the state of the "Add / Edit SSH Host" modal form.
type remoteAddHostDialog struct {
	open             bool
	editing          bool
	reopenPicker     bool
	oldAlias         string
	oldConfigFile    string
	oldCredentialRef string
	hasSavedPassword bool
	clearPassword    bool
	alias            string
	address          string
	user             string
	port             string
	authMode         int // 0 = key, 1 = password
	identity         string
	password         string
	proxyJump        string
	pickingKey       bool
	errMsg           string
	saving           bool
	aliasHandle      ui.Handle
	focused          bool
}

type remotePathPickerMode int

const (
	remotePickNone remotePathPickerMode = iota
	remotePickFolder
	remotePickFile
	remotePickSave
)

// remotePathPickerState holds the built-in native remote filesystem browser
// used for Open Remote Folder, Open Remote File, and Remote Save As.
type remotePathPickerState struct {
	open         bool
	mode         remotePathPickerMode
	dir          string
	pathInput    string
	saveName     string
	entries      []remoteproto.FSEntry
	loading      bool
	errMsg       string
	gen          uint64
	list         ui.ListState
	sel          int
	pathHandle   ui.Handle
	nameHandle   ui.Handle
	wantFocus    bool
	newDirOpen   bool
	newDirName   string
	newDirHandle ui.Handle
	wantNewFocus bool
	creatingDir  bool
	onPick       func(posixPath string)
	onCancel     func()
}

// refreshRemoteSSHHosts parses OpenSSH configuration files asynchronously and
// updates w.remote.hostPicker for both pickSSH and the Remote settings page.
func (w *Workbench) refreshRemoteSSHHosts() {
	hp := &w.remote.hostPicker
	hp.loading = true
	hp.err = nil
	hp.gen++
	gen := hp.gen
	cfgFile := w.set.RemoteSSHConfigFile
	home := w.opts.HomeDir
	w.remote.settingsHostsLoaded = true
	w.remote.settingsHostsConfig = cfgFile

	go func() {
		hosts, err := remotessh.ParseSSHConfigWithOptions(remotessh.ConfigOptions{
			ConfigFile: cfgFile,
			HomeDir:    home,
		})
		w.updateLive(func() {
			if gen != w.remote.hostPicker.gen {
				return
			}
			w.remote.hostPicker.loading = false
			w.remote.hostPicker.hosts = hosts
			w.remote.hostPicker.err = err
			if w.omni.open && w.omni.picker == pickSSH {
				w.omni.stale = true
			}
		})
	}()
}

// openRemoteHostPicker opens the omnibar in pickSSH mode and parses OpenSSH
// configuration files asynchronously.
func (w *Workbench) openRemoteHostPicker() {
	w.openPicker(pickSSH)
	w.refreshRemoteSSHHosts()
}

// sshHostPickerItems builds omnibar rows for pickSSH: recent SSH workspaces,
// OpenSSH config hosts, ad-hoc user@host[:port] / ssh ... direct connect,
// Add New SSH Host, and Open SSH Config.
func (w *Workbench) sshHostPickerItems(query string) []omniItem {
	hp := &w.remote.hostPicker
	trimmed := strings.TrimSpace(query)

	if hp.loading && len(hp.hosts) == 0 && len(w.recentFolders) == 0 && trimmed == "" {
		return []omniItem{{title: locales.RemoteSSHPickLoading(), icon: icons.RemoteSSH, loading: true, disabled: true}}
	}

	type candidate struct {
		title      string
		targetText string
		source     string
		authority  string
		remotePath string
		configFile string
		isRecent   bool
		order      int
	}
	seenAuth := make(map[string]bool)
	var all []candidate
	order := 0

	// 1. Recent SSH workspaces from recentFolders.
	for _, entry := range w.recentFolders {
		parsed, ok := remoteuri.Parse(entry.Path)
		if !ok {
			continue
		}
		key := strings.ToLower(parsed.Authority)
		if seenAuth[key] {
			continue
		}
		seenAuth[key] = true
		all = append(all, candidate{
			title:      parsed.Authority,
			targetText: parsed.Path,
			source:     locales.RemoteSSHPickRecentLabel(),
			authority:  parsed.Authority,
			remotePath: parsed.Path,
			isRecent:   true,
			order:      order,
		})
		order++
	}

	// 2. Concrete Host entries from ~/.ssh/config (and Include files).
	for _, h := range hp.hosts {
		if h.Alias == "" {
			continue
		}
		key := strings.ToLower(h.Alias)
		if seenAuth[key] {
			continue
		}
		seenAuth[key] = true
		addr := formatSSHHostSummary(h)
		source := w.remoteSSHHostAuthSourceLabel(h.Alias, h.IdentityFile, locales.RemoteSSHPickConfigLabel())
		all = append(all, candidate{
			title:      h.Alias,
			targetText: addr,
			source:     source,
			authority:  h.Alias,
			configFile: h.SourceFile,
			order:      order,
		})
		order++
	}

	type scored struct {
		it    omniItem
		score int
	}
	curAuth := w.remoteAuthority()
	var matched []scored
	for _, c := range all {
		hl, score, ok := fuzzy(trimmed, c.title)
		var dhl []int
		detail := locales.RemoteSSHPickHostDetail(c.targetText, c.source)
		if !ok {
			if dp, ds, dok := fuzzy(trimmed, detail); dok {
				dhl, score, ok = dp, ds, true
			}
		}
		if !ok {
			continue
		}
		if trimmed == "" {
			score = -c.order
		}
		cand := c
		matched = append(matched, scored{
			it: omniItem{
				title:  cand.title,
				hl:     hl,
				detail: detail,
				dhl:    dhl,
				icon:   icons.Server,
				on:     curAuth != "" && sameRemoteAuthority(curAuth, cand.authority),
				run: func(bool) {
					if cand.isRecent {
						if target, err := remotessh.ParseHostInput(cand.authority); err == nil {
							w.connectSSHHost(target, cand.remotePath)
						}
						return
					}
					w.connectSSHHost(remotessh.HostTarget{
						Host:       cand.authority,
						ConfigFile: cand.configFile,
					}, "")
				},
			},
			score: score,
		})
	}
	slices.SortStableFunc(matched, func(a, b scored) int { return b.score - a.score })

	var items []omniItem
	if hp.loading {
		items = append(items, omniItem{title: locales.RemoteSSHPickLoading(), icon: icons.RemoteSSH, loading: true, disabled: true})
	}
	for _, m := range matched {
		items = append(items, m.it)
	}

	// Ad-hoc direct connect when query parses as user@host[:port] or ssh ...
	directAdded := false
	if trimmed != "" {
		if parsed, err := remotessh.ParseHostInput(trimmed); err == nil {
			auth := parsed.Authority()
			if auth != "" {
				directAdded = true
				target := parsed
				items = append(items, omniItem{
					title:  locales.RemoteSSHPickConnectDirect(auth),
					detail: trimmed,
					icon:   icons.RemoteSSH,
					run:    func(bool) { w.connectSSHHost(target, "") },
				})
			}
		}
	}

	if len(matched) == 0 && !directAdded && !hp.loading {
		if trimmed == "" {
			items = append(items, omniItem{title: locales.RemoteSSHPickEmpty(), icon: icons.Info, disabled: true})
		} else {
			items = append(items, omniItem{title: locales.RemoteSSHPickNoMatch(), icon: icons.Info, disabled: true})
		}
	}

	// Persistent management actions at the bottom of the picker.
	q := trimmed
	items = append(items,
		omniItem{
			title: locales.RemoteSSHPickAddHost(),
			icon:  icons.Add,
			run:   func(bool) { w.openRemoteAddHostDialog(q) },
		},
		omniItem{
			title: locales.RemoteSSHPickEditConfig(),
			icon:  icons.OpenFile,
			run:   func(bool) { w.remoteSSHEditConfig() },
		},
	)
	return items
}

func formatSSHHostSummary(h remotessh.HostConfig) string {
	host := h.EffectiveHostName()
	var b strings.Builder
	if h.User != "" {
		b.WriteString(h.User)
		b.WriteByte('@')
	}
	b.WriteString(host)
	if h.Port > 0 && h.Port != 22 {
		fmt.Fprintf(&b, ":%d", h.Port)
	}
	return b.String()
}

func (w *Workbench) remoteSSHHostAuthBadge(hostKey, identityFile string) string {
	auth, ok := w.remoteSSHHostAuthFor(hostKey)
	if ok {
		switch auth.AuthType {
		case settings.RemoteSSHAuthPassword:
			if auth.CredentialRef != "" {
				return locales.RemoteSSHAuthBadgePasswordSaved()
			}
			return locales.RemoteSSHAuthBadgePassword()
		case settings.RemoteSSHAuthKey:
			return locales.RemoteSSHAuthBadgeKey()
		}
		if auth.CredentialRef != "" {
			return locales.RemoteSSHAuthBadgePasswordSaved()
		}
	}
	if strings.TrimSpace(identityFile) != "" {
		return locales.RemoteSSHAuthBadgeKey()
	}
	return ""
}

func (w *Workbench) remoteSSHHostAuthSourceLabel(hostKey, identityFile, fallback string) string {
	if badge := w.remoteSSHHostAuthBadge(hostKey, identityFile); badge != "" {
		return badge
	}
	return fallback
}

// openRemoteAddHostDialog opens the form dialog to append a new Host block to
// the user's SSH config file, pre-populating fields if seed parses as a target.
func (w *Workbench) openRemoteAddHostDialog(seed string) {
	w.openRemoteAddHostDialogWithOptions(seed, true)
}

func (w *Workbench) openRemoteAddHostDialogWithOptions(seed string, reopenPicker bool) {
	dlg := &remoteAddHostDialog{
		open:         true,
		reopenPicker: reopenPicker,
		authMode:     0,
	}
	if parsed, err := remotessh.ParseHostInput(seed); err == nil {
		dlg.alias = parsed.Host
		dlg.address = parsed.Host
		dlg.user = parsed.User
		if parsed.Port > 0 {
			dlg.port = strconv.Itoa(parsed.Port)
		}
		dlg.identity = parsed.IdentityFile
		dlg.proxyJump = parsed.ProxyJump
	}
	w.remote.addHost = dlg
}

// openRemoteEditHostDialog opens the SSH host dialog pre-populated for editing
// an existing OpenSSH config host and its authentication settings.
func (w *Workbench) openRemoteEditHostDialog(host remotessh.HostConfig, reopenPicker bool) {
	dlg := &remoteAddHostDialog{
		open:          true,
		editing:       true,
		reopenPicker:  reopenPicker,
		oldAlias:      host.Alias,
		oldConfigFile: host.SourceFile,
		alias:         host.Alias,
		address:       host.HostName,
		user:          host.User,
		identity:      host.IdentityFile,
		proxyJump:     host.ProxyJump,
	}
	if host.Port > 0 {
		dlg.port = strconv.Itoa(host.Port)
	}
	if auth, ok := w.remoteSSHHostAuthFor(host.Alias); ok {
		dlg.oldCredentialRef = auth.CredentialRef
		dlg.hasSavedPassword = auth.CredentialRef != ""
		if auth.AuthType == settings.RemoteSSHAuthPassword || (auth.AuthType == settings.RemoteSSHAuthAuto && auth.CredentialRef != "") {
			dlg.authMode = 1
		}
	}
	w.remote.addHost = dlg
}

func (w *Workbench) browseRemoteIdentityFile(dlg *remoteAddHostDialog) {
	if w.shutDown || dlg == nil || dlg.pickingKey || dlg.saving {
		return
	}
	dialogFn := w.remote.pickIdentityFileFn
	if dialogFn == nil {
		if w.win == nil {
			return
		}
		dialogFn = mygo.Dialog.Open
	}
	home := w.opts.HomeDir
	defaultDir := ""
	if home != "" {
		sshDir := filepath.Join(home, ".ssh")
		if info, err := os.Stat(sshDir); err == nil && info.IsDir() {
			defaultDir = sshDir
		} else {
			defaultDir = home
		}
	}
	dlg.pickingKey = true
	opts := mygo.OpenDialogOptions{
		Parent:      w.win,
		Title:       locales.RemoteSSHAddHostBrowseIdentity(),
		DefaultPath: defaultDir,
	}
	go func() {
		paths, err := dialogFn(opts)
		w.updateLive(func() {
			dlg.pickingKey = false
			if w.remote.addHost != dlg || err != nil || len(paths) == 0 {
				return
			}
			chosen := strings.TrimSpace(paths[0])
			if chosen == "" {
				return
			}
			if home != "" {
				if rel, relErr := filepath.Rel(home, chosen); relErr == nil && rel != "." && !strings.HasPrefix(rel, "..") {
					chosen = "~/" + filepath.ToSlash(rel)
				}
			}
			dlg.identity = chosen
		})
	}()
}

func (w *Workbench) remoteAddHostDialogView(c *ui.Context, p *theme.Palette) {
	dlg := w.remote.addHost
	if dlg == nil {
		return
	}
	title := locales.RemoteSSHAddHostTitle()
	confirmLabel := locales.RemoteSSHAddHostConfirm()
	if dlg.editing {
		title = locales.RemoteSSHAddHostEditTitle()
		confirmLabel = locales.RemoteSSHAddHostEditConfirm()
	}
	closeDialog := func() {
		dlg.password = ""
		w.remote.addHost = nil
	}
	ui.DialogBase(c.Key("remote-add-host"), &dlg.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.DialogWidth).Padding(theme.Space20).Gap(theme.Space10).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(ui.RoleDialog).Label(title)
		panel.Children(func() {
			ui.Text(c, title).FontSize(theme.FontTitle).
				FontWeight(theme.WeightSemibold).TextColor(p.Text)

			submit := func() { w.submitRemoteAddHost(dlg) }

			remoteLabeledInput(c, p, "add-host-alias", locales.RemoteSSHAddHostAlias(), &dlg.alias, &dlg.aliasHandle, submit)
			if !dlg.focused {
				dlg.focused = true
				w.focusControl(c, &dlg.aliasHandle)
			}
			remoteLabeledInput(c, p, "add-host-address", locales.RemoteSSHAddHostAddress(), &dlg.address, nil, submit)
			ui.Row(c).Gap(theme.Space8).AlignItems(ui.Stretch).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
					ui.Text(c, locales.RemoteSSHAddHostUser()).FontSize(theme.FontSmall).TextColor(p.Text2)
					in := ui.TextInput(c.Key("add-host-user"), &dlg.user).Label(locales.RemoteSSHAddHostUser())
					if in.Submitted() {
						submit()
					}
				})
				ui.Column(c).Width(theme.GitMultiPushTargetMin).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
					ui.Text(c, locales.RemoteSSHAddHostPort()).FontSize(theme.FontSmall).TextColor(p.Text2)
					in := ui.TextInput(c.Key("add-host-port"), &dlg.port).Placeholder("22").Label(locales.RemoteSSHAddHostPort())
					if in.Submitted() {
						submit()
					}
				})
			})

			// Authentication method segmented selector: SSH Key / Password.
			ui.Column(c).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
				ui.Text(c, locales.RemoteSSHAuthMethod()).FontSize(theme.FontSmall).TextColor(p.Text2)
				Pills(c.Key("add-host-auth-mode"), locales.RemoteSSHAuthMethod(), &dlg.authMode, []Pill{
					{Text: locales.RemoteSSHAuthKey()},
					{Text: locales.RemoteSSHAuthPassword()},
				}).AlignSelf(ui.Start)
			})

			if dlg.authMode == 0 {
				ui.Column(c).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
					ui.Text(c, locales.RemoteSSHAddHostIdentity()).FontSize(theme.FontSmall).TextColor(p.Text2)
					ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
						in := ui.TextInput(c.Key("add-host-identity"), &dlg.identity).Grow(1).MinWidth(0).
							Label(locales.RemoteSSHAddHostIdentity())
						if in.Submitted() {
							submit()
						}
						IconButton{
							Icon:     icons.FolderOpen,
							Label:    locales.RemoteSSHAddHostBrowseIdentity(),
							Disabled: dlg.saving || dlg.pickingKey || (w.win == nil && w.remote.pickIdentityFileFn == nil),
						}.Build(c.Key("add-host-browse-identity")).OnClick(func() {
							w.browseRemoteIdentityFile(dlg)
						})
					})
				})
			} else {
				ui.Column(c).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
					ui.Text(c, locales.RemoteSSHAddHostPassword()).FontSize(theme.FontSmall).TextColor(p.Text2)
					placeholder := locales.RemoteSSHAddHostPasswordPlaceholder()
					if dlg.hasSavedPassword && !dlg.clearPassword {
						placeholder = locales.RemoteSSHAddHostPasswordSavedPlaceholder()
					}
					ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
						in := ui.TextInput(c.Key("add-host-password"), &dlg.password).Grow(1).MinWidth(0).
							Password().Placeholder(placeholder).Label(locales.RemoteSSHAddHostPassword())
						if in.Changed() && dlg.password != "" {
							dlg.clearPassword = false
						}
						if in.Submitted() {
							submit()
						}
						if dlg.hasSavedPassword && !dlg.clearPassword {
							IconButton{
								Icon:     icons.Clear,
								Label:    locales.RemoteSSHAddHostClearPassword(),
								Disabled: dlg.saving,
							}.Build(c.Key("add-host-clear-password")).OnClick(func() {
								dlg.clearPassword = true
								dlg.password = ""
							})
						}
					})
					if dlg.clearPassword {
						ui.Text(c, locales.RemoteSSHAddHostPasswordCleared()).FontSize(theme.FontSmall).TextColor(p.Warning)
					}
				})
			}

			ui.Column(c).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
				ui.Text(c, locales.RemoteSSHAddHostProxyJump()).FontSize(theme.FontSmall).TextColor(p.Text2)
				in := ui.TextInput(c.Key("add-host-proxyjump"), &dlg.proxyJump).
					Placeholder(locales.RemoteSSHAddHostProxyJumpPlaceholder()).
					Label(locales.RemoteSSHAddHostProxyJump())
				if in.Submitted() {
					submit()
				}
			})

			if dlg.errMsg != "" {
				ui.Text(c, dlg.errMsg).FontSize(theme.FontSmall).TextColor(p.Deleted).Role(ui.RoleAlert)
			}

			ui.Row(c).Gap(theme.Space8).Margin(theme.Space6, 0, 0, 0).Children(func() {
				ui.Spacer(c)
				textButton(c.Key("add-host-cancel"), p, locales.ActionCancel(), buttonNormal).
					OnClick(closeDialog)
				saveBtn := textButton(c.Key("add-host-save"), p, confirmLabel, buttonPrimary)
				setButtonDisabled(saveBtn, dlg.saving || strings.TrimSpace(dlg.alias) == "")
				saveBtn.OnClick(submit)
			})
		})
	})
	if !dlg.open && w.remote.addHost == dlg {
		closeDialog()
	}
}

func remoteLabeledInput(c *ui.Context, p *theme.Palette, key, label string, val *string, handle *ui.Handle, onSubmit func()) {
	ui.Column(c).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c, label).FontSize(theme.FontSmall).TextColor(p.Text2)
		in := ui.TextInput(c.Key(key), val).Label(label)
		if handle != nil {
			in.Bind(handle)
		}
		if in.Submitted() && onSubmit != nil {
			onSubmit()
		}
	})
}

func remoteSSHHostMutationErrorText(err error) string {
	switch {
	case errors.Is(err, remotessh.ErrMultiPatternHost):
		return locales.RemoteSSHHostMultiPatternUnsupported()
	case errors.Is(err, remotessh.ErrSecretStoreUnavailable):
		return locales.RemoteSSHHostSecretStoreUnavailable()
	default:
		return err.Error()
	}
}

func (w *Workbench) submitRemoteAddHost(dlg *remoteAddHostDialog) {
	if dlg == nil || dlg.saving {
		return
	}
	alias := strings.TrimSpace(dlg.alias)
	if alias == "" {
		return
	}
	port := 0
	if rawPort := strings.TrimSpace(dlg.port); rawPort != "" {
		n, err := strconv.Atoi(rawPort)
		if err != nil || n < 1 || n > 65535 {
			dlg.errMsg = locales.RemotePortForwardInvalidPort()
			return
		}
		port = n
	}

	isPassword := dlg.authMode == 1
	identity := ""
	authType := settings.RemoteSSHAuthPassword
	if !isPassword {
		identity = strings.TrimSpace(dlg.identity)
		authType = settings.RemoteSSHAuthKey
	}
	entry := remotessh.HostConfig{
		Alias:        alias,
		HostName:     strings.TrimSpace(dlg.address),
		User:         strings.TrimSpace(dlg.user),
		Port:         port,
		IdentityFile: identity,
		ProxyJump:    strings.TrimSpace(dlg.proxyJump),
	}

	editing := dlg.editing
	oldAlias := dlg.oldAlias
	oldHostKey := settings.NormalizeRemoteSSHHostKey(oldAlias)
	newHostKey := settings.NormalizeRemoteSSHHostKey(alias)
	renamed := editing && oldHostKey != "" && oldHostKey != newHostKey
	oldRef := dlg.oldCredentialRef
	clearOld := !isPassword || dlg.clearPassword
	var submittedPass []byte
	if isPassword && dlg.password != "" {
		submittedPass = []byte(dlg.password)
	}

	cfgPath := w.remoteSSHConfigPath()
	if editing && dlg.oldConfigFile != "" {
		cfgPath = dlg.oldConfigFile
	}

	userData := w.opts.UserData
	sshSecrets := w.opts.SSHSecrets
	credStore := &w.sshCredStore
	needsKeychain := len(submittedPass) > 0 || (renamed && isPassword && !clearOld && oldRef != "")
	if needsKeychain && (userData == "" || sshSecrets == nil) {
		clear(submittedPass)
		dlg.errMsg = locales.RemoteSSHHostSecretStoreUnavailable()
		return
	}

	dlg.saving = true
	dlg.errMsg = ""
	reopenPicker := dlg.reopenPicker
	ctx := w.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	var savedAuth settings.RemoteSSHHostAuth
	runSave := func(settingsPath string) error {
		defer clear(submittedPass)
		writeConfig := func() error {
			if editing {
				return remotessh.UpdateHostConfig(cfgPath, oldAlias, entry)
			}
			return remotessh.AddHostConfig(cfgPath, entry)
		}

		// When no user data directory is configured, fall back to SSH config only.
		if settingsPath == "" {
			if err := writeConfig(); err != nil {
				return err
			}
			savedAuth = settings.RemoteSSHHostAuth{AuthType: authType}
			return nil
		}

		cs, err := credStore.get(userData, sshSecrets)
		if err != nil {
			return err
		}

		// If renaming a password-auth host while keeping the previously saved
		// password, load the existing secret under oldHostKey so it migrates
		// cleanly to newHostKey.
		effectivePass := submittedPass
		var migrated []byte
		if renamed && isPassword && !clearOld && len(effectivePass) == 0 && oldRef != "" {
			loaded, loadErr := cs.Load(ctx, oldHostKey, oldRef)
			if loadErr != nil && !errors.Is(loadErr, remotessh.ErrSecretNotFound) {
				return loadErr
			}
			migrated = loaded
			effectivePass = migrated
		}
		defer clear(migrated)

		replaceOldRef := oldRef
		if renamed {
			replaceOldRef = ""
		}

		_, err = cs.ReplacePassword(ctx, newHostKey, replaceOldRef, effectivePass, clearOld && !renamed, func(newRef string) error {
			if err := writeConfig(); err != nil {
				return err
			}
			candidate := settings.RemoteSSHHostAuth{
				AuthType:      authType,
				CredentialRef: newRef,
			}
			if !isPassword {
				candidate.CredentialRef = ""
			}
			if err := settings.SaveRemoteSSHHostAuth(settingsPath, newHostKey, candidate); err != nil {
				return err
			}
			savedAuth = candidate
			return nil
		})
		if err != nil && !errors.Is(err, remotessh.ErrSecretCleanupFailed) {
			return err
		}

		// Retire the old host auth metadata and secret after a rename.
		if renamed {
			cleanupErr := cs.DeleteWithCommit(ctx, oldHostKey, oldRef, func() error {
				return settings.RemoveRemoteSSHHostAuth(settingsPath, oldHostKey)
			})
			if cleanupErr != nil {
				if err == nil {
					err = cleanupErr
				} else {
					err = errors.Join(err, cleanupErr)
				}
			}
		}
		return err
	}

	finishSave := func(err error) {
		cleanupWarn := errors.Is(err, remotessh.ErrSecretCleanupFailed)
		committed := err == nil || cleanupWarn
		if committed {
			if w.set.RemoteSSHHostAuth == nil {
				w.set.RemoteSSHHostAuth = make(map[string]settings.RemoteSSHHostAuth)
			}
			if w.applied.RemoteSSHHostAuth == nil {
				w.applied.RemoteSSHHostAuth = make(map[string]settings.RemoteSSHHostAuth)
			}
			if renamed && oldHostKey != "" {
				delete(w.set.RemoteSSHHostAuth, oldHostKey)
				delete(w.applied.RemoteSSHHostAuth, oldHostKey)
			}
			if newHostKey != "" {
				w.set.RemoteSSHHostAuth[newHostKey] = savedAuth
				w.applied.RemoteSSHHostAuth[newHostKey] = savedAuth
			}
			if w.remote.sessionSecrets != nil {
				if oldAlias != "" {
					w.remote.sessionSecrets.ClearHost(oldAlias)
				}
				w.remote.sessionSecrets.ClearHost(alias)
			}
			w.refreshRemoteSSHHosts()
			if cleanupWarn {
				w.toast(locales.RemoteSSHHostSecretCleanupFailed())
			} else if editing {
				w.toast(locales.RemoteSSHAddHostUpdated(alias))
			} else {
				w.toast(locales.RemoteSSHAddHostSaved(alias))
			}
		}
		if w.remote.addHost != dlg {
			return
		}
		dlg.saving = false
		if !committed {
			dlg.errMsg = locales.RemoteSSHAddHostFailed(remoteSSHHostMutationErrorText(err))
			return
		}
		dlg.password = ""
		w.remote.addHost = nil
		if reopenPicker {
			w.openRemoteHostPicker()
		}
	}

	if userData == "" {
		go func() {
			err := runSave("")
			w.updateLive(func() { finishSave(err) })
		}()
		return
	}
	w.enqueueSettingsWriteOp(settingsWriteOp{
		run:  runSave,
		done: finishSave,
	})
}

func (w *Workbench) confirmDeleteRemoteSSHHost(host remotessh.HostConfig) {
	if host.Alias == "" {
		return
	}
	w.ask = &askRequest{
		title:   locales.RemoteSSHHostDeleteTitle(),
		body:    locales.RemoteSSHHostDeleteBody(host.Alias),
		confirm: locales.RemoteSSHHostActionDelete(),
		danger:  true,
		open:    true,
		do: func() {
			w.deleteRemoteSSHHost(host)
		},
	}
}

func (w *Workbench) deleteRemoteSSHHost(host remotessh.HostConfig) {
	alias := strings.TrimSpace(host.Alias)
	if alias == "" {
		return
	}
	hostKey := settings.NormalizeRemoteSSHHostKey(alias)
	if w.remote.deletingHosts == nil {
		w.remote.deletingHosts = make(map[string]bool)
	}
	if w.remote.deletingHosts[hostKey] {
		return
	}
	w.remote.deletingHosts[hostKey] = true

	auth, _ := w.remoteSSHHostAuthFor(alias)
	oldRef := auth.CredentialRef
	cfgPath := host.SourceFile
	if cfgPath == "" {
		cfgPath = w.remoteSSHConfigPath()
	}
	userData := w.opts.UserData
	sshSecrets := w.opts.SSHSecrets
	credStore := &w.sshCredStore
	ctx := w.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	runDelete := func(settingsPath string) error {
		if host.SourceFile != "" || host.HostName != "" || host.User != "" || host.Port > 0 || host.IdentityFile != "" {
			if err := remotessh.RemoveHostConfig(cfgPath, alias); err != nil && !errors.Is(err, remotessh.ErrHostNotFound) {
				return err
			}
		}
		if settingsPath == "" {
			return nil
		}
		cs, err := credStore.get(userData, sshSecrets)
		if err != nil {
			return err
		}
		return cs.DeleteWithCommit(ctx, hostKey, oldRef, func() error {
			return settings.RemoveRemoteSSHHostAuth(settingsPath, hostKey)
		})
	}

	finishDelete := func(err error) {
		delete(w.remote.deletingHosts, hostKey)
		cleanupWarn := errors.Is(err, remotessh.ErrSecretCleanupFailed)
		if err != nil && !cleanupWarn {
			w.toast(locales.RemoteSSHHostRemoveFailed(remoteSSHHostMutationErrorText(err)))
			return
		}
		delete(w.set.RemoteSSHHostAuth, hostKey)
		delete(w.applied.RemoteSSHHostAuth, hostKey)
		if w.remote.sessionSecrets != nil {
			w.remote.sessionSecrets.ClearHost(alias)
		}
		w.refreshRemoteSSHHosts()
		if cleanupWarn {
			w.toast(locales.RemoteSSHHostSecretCleanupFailed())
		} else {
			w.toast(locales.RemoteSSHHostRemoved(alias))
		}
	}

	if userData == "" {
		go func() {
			err := runDelete("")
			w.updateLive(func() { finishDelete(err) })
		}()
		return
	}
	w.enqueueSettingsWriteOp(settingsWriteOp{
		run:  runDelete,
		done: finishDelete,
	})
}

// openRemotePathPicker opens the native remote filesystem browser for choosing
// a remote folder, opening a remote file, or picking a Remote Save As path.
func (w *Workbench) openRemotePathPicker(mode remotePathPickerMode, initialPath string, onPick func(string), onCancel func()) {
	if w.remote.session == nil {
		if onCancel != nil {
			onCancel()
		}
		return
	}
	posix := fsutil.POSIXStyle()
	dir := strings.TrimSpace(initialPath)
	saveName := ""
	if mode == remotePickSave && dir != "" {
		if strings.HasSuffix(dir, "/") {
			dir = posix.Clean(dir)
		} else if posix.IsAbs(dir) {
			saveName = posix.Base(dir)
			dir = posix.Dir(dir)
		} else {
			saveName = dir
			dir = w.defaultRemotePickerDir()
		}
	}
	if dir == "" || !posix.IsAbs(dir) {
		dir = w.defaultRemotePickerDir()
	}
	dir = posix.Clean(dir)

	pk := &w.remote.picker
	pk.open = true
	pk.mode = mode
	pk.dir = dir
	pk.pathInput = dir
	pk.saveName = saveName
	pk.entries = nil
	pk.errMsg = ""
	pk.sel = 0
	pk.wantFocus = true
	pk.newDirOpen = false
	pk.newDirName = ""
	pk.creatingDir = false
	pk.onPick = onPick
	pk.onCancel = onCancel
	w.loadRemotePickerDir(dir)
}

func (w *Workbench) closeRemotePathPicker(notifyCancel bool) {
	pk := &w.remote.picker
	if !pk.open {
		return
	}
	cancel := pk.onCancel
	pk.open = false
	pk.mode = remotePickNone
	pk.gen++
	pk.entries = nil
	pk.errMsg = ""
	pk.newDirOpen = false
	pk.onPick = nil
	pk.onCancel = nil
	if notifyCancel && cancel != nil {
		cancel()
	}
}

func (w *Workbench) loadRemotePickerDir(dir string) {
	sess := w.remote.session
	if sess == nil {
		return
	}
	posix := fsutil.POSIXStyle()
	dir = posix.Clean(dir)
	if !posix.IsAbs(dir) {
		dir = "/"
	}
	pk := &w.remote.picker
	pk.gen++
	gen := pk.gen
	pk.dir = dir
	pk.pathInput = dir
	pk.loading = true
	pk.errMsg = ""
	pk.sel = 0
	dirsOnly := pk.mode == remotePickFolder

	go func() {
		ctx, cancel := context.WithTimeout(w.ctx, remotePickerListTimeout)
		defer cancel()
		var entries []remoteproto.FSEntry
		var err error
		if dirsOnly {
			entries, err = sess.ListDirs(ctx, dir)
		} else {
			entries, err = sess.ListEntries(ctx, dir)
		}
		w.updateLive(func() {
			if gen != w.remote.picker.gen || !w.remote.picker.open {
				return
			}
			w.remote.picker.loading = false
			if err != nil {
				w.remote.picker.entries = nil
				w.remote.picker.errMsg = locales.RemotePathPickError(err.Error())
				return
			}
			w.remote.picker.entries = entries
			w.remote.picker.errMsg = ""
			w.remote.picker.sel = 0
		})
	}()
}

// filteredRemotePickerEntries filters pk.entries when the user types a partial
// entry name after pk.dir in the POSIX path bar.
func (pk *remotePathPickerState) filteredEntries() []remoteproto.FSEntry {
	typed := strings.TrimSpace(pk.pathInput)
	if typed == "" || typed == pk.dir || typed == pk.dir+"/" {
		return pk.entries
	}
	prefix := pk.dir
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	rest, ok := strings.CutPrefix(typed, prefix)
	if !ok || rest == "" || strings.Contains(rest, "/") {
		return pk.entries
	}
	q := strings.ToLower(rest)
	out := make([]remoteproto.FSEntry, 0, len(pk.entries))
	for _, e := range pk.entries {
		if strings.Contains(strings.ToLower(e.Name), q) {
			out = append(out, e)
		}
	}
	return out
}

func (w *Workbench) remotePickerTitle() string {
	host := w.remoteAuthority()
	switch w.remote.picker.mode {
	case remotePickFile:
		return locales.RemotePathPickFileTitle(host)
	case remotePickSave:
		return locales.RemotePathPickSaveTitle(host)
	default:
		return locales.RemotePathPickFolderTitle(host)
	}
}

func (w *Workbench) remotePickerConfirmLabel() string {
	if w.remote.picker.mode == remotePickSave {
		return locales.RemotePathPickSave()
	}
	return locales.RemotePathPickOpen()
}

func (w *Workbench) remotePickerConfirmPath() string {
	pk := &w.remote.picker
	posix := fsutil.POSIXStyle()
	typed := strings.TrimSpace(pk.pathInput)
	switch pk.mode {
	case remotePickSave:
		name := strings.TrimSpace(pk.saveName)
		if name == "" {
			return ""
		}
		if posix.IsAbs(name) {
			return posix.Clean(name)
		}
		base := pk.dir
		if posix.IsAbs(typed) {
			base = posix.Clean(typed)
		}
		return posix.Join(base, name)
	case remotePickFile:
		if typed != "" && typed != pk.dir && posix.IsAbs(typed) {
			return posix.Clean(typed)
		}
		entries := pk.filteredEntries()
		if pk.sel >= 0 && pk.sel < len(entries) && !entries[pk.sel].IsDir {
			return entries[pk.sel].Path
		}
		return ""
	default:
		if typed != "" && posix.IsAbs(typed) {
			return posix.Clean(typed)
		}
		return pk.dir
	}
}

func (w *Workbench) confirmRemotePathPicker(chosen string) {
	if chosen == "" {
		return
	}
	pk := &w.remote.picker
	onPick := pk.onPick
	pk.open = false
	pk.mode = remotePickNone
	pk.gen++
	pk.onPick = nil
	pk.onCancel = nil
	if onPick != nil {
		onPick(fsutil.POSIXStyle().Clean(chosen))
	}
}

func (w *Workbench) createRemotePickerDir(name string) {
	sess := w.remote.session
	pk := &w.remote.picker
	name = strings.TrimSpace(name)
	if sess == nil || name == "" || pk.creatingDir {
		return
	}
	posix := fsutil.POSIXStyle()
	parentDir := pk.dir
	target := posix.Join(parentDir, name)
	pk.creatingDir = true
	gen := pk.gen
	ws := w.ws

	go func() {
		var err error
		if ws != nil && ws.IsRemote() && posix.Within(ws.Root(), target) {
			err = ws.CreateDir(target)
		} else {
			ctx, cancel := context.WithTimeout(w.ctx, remotePickerListTimeout)
			defer cancel()
			wb, openErr := sess.OpenWorkspaceBackend(ctx, parentDir, remotessh.RemoteWorkspaceOptions{Restricted: true})
			if openErr != nil {
				err = openErr
			} else {
				err = wb.CreateDir(ctx, target)
				_ = wb.Close()
			}
		}
		w.updateLive(func() {
			if !w.remote.picker.open || gen != w.remote.picker.gen {
				return
			}
			w.remote.picker.creatingDir = false
			if err != nil {
				w.remote.picker.errMsg = locales.CreateFailed(opError(err))
				return
			}
			w.remote.picker.newDirOpen = false
			w.remote.picker.newDirName = ""
			w.loadRemotePickerDir(target)
		})
	}()
}

func (w *Workbench) remotePathPickerView(c *ui.Context, p *theme.Palette) {
	pk := &w.remote.picker
	if !pk.open {
		return
	}
	title := w.remotePickerTitle()
	entries := pk.filteredEntries()
	if pk.sel >= len(entries) {
		pk.sel = max(len(entries)-1, 0)
	}
	posix := fsutil.POSIXStyle()
	canGoUp := pk.dir != "/" && posix.Dir(pk.dir) != pk.dir
	homeDir := ""
	if w.remote.session != nil {
		homeDir = w.remote.session.HomeDir()
	}

	ui.DialogBase(c.Key("remote-path-picker"), &pk.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.SetupDialogWidth).Padding(theme.Space20).Gap(theme.Space10).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(ui.RoleDialog).Label(title)
		panel.Children(func() {
			ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.RemoteSSH).FontSize(theme.IconSize).TextColor(p.AccentText)
				ui.Text(c, title).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).
					TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
			})

			// POSIX address bar + Home / Up / New Folder buttons.
			ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				pathIn := ui.TextInput(c.Key("remote-picker-path"), &pk.pathInput).
					Bind(&pk.pathHandle).Grow(1).MinWidth(0).
					Placeholder(locales.RemotePathPickPlaceholder()).
					Label(locales.RemotePathPickPlaceholder())
				if pathIn.Submitted() {
					w.submitRemotePickerPathInput(entries)
				}
				IconButton{
					Icon:     icons.Project,
					Label:    locales.RemotePathPickHome(),
					Disabled: homeDir == "",
				}.Build(c.Key("remote-picker-home")).OnClick(func() {
					if homeDir != "" {
						w.loadRemotePickerDir(homeDir)
					}
				})
				IconButton{
					Icon:     icons.ChevronUp,
					Label:    locales.RemotePathPickUp(),
					Disabled: !canGoUp,
				}.Build(c.Key("remote-picker-up")).OnClick(func() {
					if canGoUp {
						w.loadRemotePickerDir(posix.Dir(pk.dir))
					}
				})
				IconButton{
					Icon:  icons.NewFolder,
					Label: locales.RemotePathPickNewFolder(),
				}.Build(c.Key("remote-picker-newdir")).OnClick(func() {
					pk.newDirOpen = !pk.newDirOpen
					pk.newDirName = ""
					pk.wantNewFocus = pk.newDirOpen
				})
			})

			if pk.newDirOpen {
				ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
					in := ui.TextInput(c.Key("remote-picker-newdir-input"), &pk.newDirName).
						Bind(&pk.newDirHandle).Grow(1).MinWidth(0).
						Placeholder(locales.RemotePathPickNewFolder()).
						Label(locales.RemotePathPickNewFolder())
					if pk.wantNewFocus {
						pk.wantNewFocus = false
						w.focusControl(c, &pk.newDirHandle)
					}
					if in.Submitted() {
						w.createRemotePickerDir(pk.newDirName)
					}
					okBtn := textButton(c.Key("remote-picker-newdir-ok"), p, locales.ActionOK(), buttonSmallPrimary)
					setButtonDisabled(okBtn, pk.creatingDir || strings.TrimSpace(pk.newDirName) == "")
					okBtn.OnClick(func() { w.createRemotePickerDir(pk.newDirName) })
				})
			}

			if pk.errMsg != "" {
				ui.Text(c, pk.errMsg).FontSize(theme.FontSmall).TextColor(p.Deleted).Role(ui.RoleAlert)
			}

			// Directory entry list.
			listBox := ui.Column(c).Height(theme.OmniListMax).AlignItems(ui.Stretch).
				Background(p.Base).Border(theme.Hairline, p.Line).Radius(theme.RadiusM).Clip()
			listBox.Children(func() {
				switch {
				case pk.loading:
					ui.Row(c).Fill().Center().Gap(theme.Space8).Children(func() {
						ui.Spinner(c).FontSize(theme.IconSize).TextColor(p.Text3).Label(locales.RemotePathPickLoading())
						ui.Text(c, locales.RemotePathPickLoading()).FontSize(theme.FontSmall).TextColor(p.Text3)
					})
				case len(entries) == 0:
					ui.Row(c).Fill().Center().Children(func() {
						ui.Text(c, locales.RemotePathPickEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3)
					})
				default:
					pk.list.Label = func(i int) string {
						if i >= 0 && i < len(entries) {
							return entries[i].Name
						}
						return ""
					}
					ui.List(c.Key("remote-picker-list"), &pk.list, len(entries)).Grow(1).MinHeight(0).
						Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
						Label(title).ItemKey(func(i int) any { return entries[i].Path }).Rows(func(row ui.ListRow) {
						e := entries[row.Index]
						rc := row.Context
						selected := row.Index == pk.sel
						r := ui.ButtonBase(rc).Height(theme.OmniRowHeight).Padding(0, theme.Space8).
							Gap(theme.Space8).Radius(theme.RadiusS).Justify(ui.Start).
							Label(e.Name).Selected(selected).Cursor(ui.CursorPointer)
						fg := p.Text
						if selected {
							r.Background(p.Select)
							fg = p.AccentText
						} else if row.Hovered() {
							r.Background(p.Hover)
						}
						r.Children(func() {
							ui.Image(rc, fileicons.Lookup(e.Name, e.IsDir, false)).
								Size(theme.FileIconSize, theme.FileIconSize).Shrink(0)
							ui.Text(rc, e.Name).FontSize(theme.FontUI).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
						})
						entry := e
						idx := row.Index
						r.OnClick(func() {
							pk.sel = idx
							if entry.IsDir {
								w.loadRemotePickerDir(entry.Path)
								return
							}
							if pk.mode == remotePickSave {
								pk.saveName = entry.Name
							} else {
								pk.pathInput = entry.Path
							}
						})
						if r.DoubleClicked() && !entry.IsDir && pk.mode == remotePickFile {
							w.confirmRemotePathPicker(entry.Path)
						}
					})
				}
			})

			if pk.mode == remotePickSave {
				ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.RemotePathPickSaveNamePlaceholder()).FontSize(theme.FontSmall).TextColor(p.Text2)
					nameIn := ui.TextInput(c.Key("remote-picker-save-name"), &pk.saveName).
						Bind(&pk.nameHandle).Grow(1).MinWidth(0).
						Placeholder(locales.RemotePathPickSaveNamePlaceholder()).
						Label(locales.RemotePathPickSaveNamePlaceholder())
					if nameIn.Submitted() {
						w.confirmRemotePathPicker(w.remotePickerConfirmPath())
					}
				})
			}

			if pk.wantFocus {
				pk.wantFocus = false
				if pk.mode == remotePickSave {
					w.focusControl(c, &pk.nameHandle)
				} else {
					w.focusControl(c, &pk.pathHandle)
				}
			}

			chosen := w.remotePickerConfirmPath()
			ui.Row(c).Gap(theme.Space8).Margin(theme.Space4, 0, 0, 0).Children(func() {
				ui.Spacer(c)
				textButton(c.Key("remote-picker-cancel"), p, locales.ActionCancel(), buttonNormal).
					OnClick(func() { w.closeRemotePathPicker(true) })
				confirmBtn := textButton(c.Key("remote-picker-confirm"), p, w.remotePickerConfirmLabel(), buttonPrimary)
				setButtonDisabled(confirmBtn, chosen == "")
				confirmBtn.OnClick(func() { w.confirmRemotePathPicker(chosen) })
			})
		})
	})
	if !pk.open {
		cancel := pk.onCancel
		pk.mode = remotePickNone
		pk.gen++
		pk.onPick = nil
		pk.onCancel = nil
		if cancel != nil {
			cancel()
		}
	}
}

func (w *Workbench) submitRemotePickerPathInput(entries []remoteproto.FSEntry) {
	pk := &w.remote.picker
	posix := fsutil.POSIXStyle()
	typed := strings.TrimSpace(pk.pathInput)
	if typed == "" || !posix.IsAbs(typed) {
		return
	}
	clean := posix.Clean(typed)
	// If typed matches an existing file in the current listing in file mode, open it.
	if pk.mode == remotePickFile {
		for _, e := range entries {
			if e.Path == clean {
				if e.IsDir {
					w.loadRemotePickerDir(clean)
				} else {
					w.confirmRemotePathPicker(clean)
				}
				return
			}
		}
	}
	// If user already stands in this directory in folder mode, confirm opening it.
	if pk.mode == remotePickFolder && clean == pk.dir {
		w.confirmRemotePathPicker(clean)
		return
	}
	// Otherwise browse to the typed directory.
	w.loadRemotePickerDir(clean)
}
