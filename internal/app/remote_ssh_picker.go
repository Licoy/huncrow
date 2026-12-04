package app

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fileicons"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/remoteuri"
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

// remoteAddHostDialog holds the state of the "Add New SSH Host" modal form.
type remoteAddHostDialog struct {
	open        bool
	alias       string
	address     string
	user        string
	port        string
	identity    string
	errMsg      string
	saving      bool
	aliasHandle ui.Handle
	focused     bool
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

// openRemoteHostPicker opens the omnibar in pickSSH mode and parses OpenSSH
// configuration files asynchronously.
func (w *Workbench) openRemoteHostPicker() {
	hp := &w.remote.hostPicker
	hp.loading = true
	hp.err = nil
	hp.gen++
	gen := hp.gen
	cfgFile := w.set.RemoteSSHConfigFile
	home := w.opts.HomeDir
	w.openPicker(pickSSH)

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
		all = append(all, candidate{
			title:      h.Alias,
			targetText: addr,
			source:     locales.RemoteSSHPickConfigLabel(),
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

// openRemoteAddHostDialog opens the form dialog to append a new Host block to
// the user's SSH config file, pre-populating fields if seed parses as a target.
func (w *Workbench) openRemoteAddHostDialog(seed string) {
	dlg := &remoteAddHostDialog{open: true}
	if parsed, err := remotessh.ParseHostInput(seed); err == nil {
		dlg.alias = parsed.Host
		dlg.address = parsed.Host
		dlg.user = parsed.User
		if parsed.Port > 0 {
			dlg.port = strconv.Itoa(parsed.Port)
		}
		dlg.identity = parsed.IdentityFile
	}
	w.remote.addHost = dlg
}

func (w *Workbench) remoteAddHostDialogView(c *ui.Context, p *theme.Palette) {
	dlg := w.remote.addHost
	if dlg == nil {
		return
	}
	ui.DialogBase(c.Key("remote-add-host"), &dlg.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.DialogWidth).Padding(theme.Space20).Gap(theme.Space10).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(ui.RoleDialog).Label(locales.RemoteSSHAddHostTitle())
		panel.Children(func() {
			ui.Text(c, locales.RemoteSSHAddHostTitle()).FontSize(theme.FontTitle).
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
			remoteLabeledInput(c, p, "add-host-identity", locales.RemoteSSHAddHostIdentity(), &dlg.identity, nil, submit)

			if dlg.errMsg != "" {
				ui.Text(c, dlg.errMsg).FontSize(theme.FontSmall).TextColor(p.Deleted).Role(ui.RoleAlert)
			}

			ui.Row(c).Gap(theme.Space8).Margin(theme.Space6, 0, 0, 0).Children(func() {
				ui.Spacer(c)
				textButton(c.Key("add-host-cancel"), p, locales.ActionCancel(), buttonNormal).
					OnClick(func() { w.remote.addHost = nil })
				saveBtn := textButton(c.Key("add-host-save"), p, locales.RemoteSSHAddHostConfirm(), buttonPrimary)
				setButtonDisabled(saveBtn, dlg.saving || strings.TrimSpace(dlg.alias) == "")
				saveBtn.OnClick(submit)
			})
		})
	})
	if !dlg.open && w.remote.addHost == dlg {
		w.remote.addHost = nil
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
	entry := remotessh.HostConfig{
		Alias:        alias,
		HostName:     strings.TrimSpace(dlg.address),
		User:         strings.TrimSpace(dlg.user),
		Port:         port,
		IdentityFile: strings.TrimSpace(dlg.identity),
	}
	cfgPath := w.remoteSSHConfigPath()
	dlg.saving = true
	dlg.errMsg = ""
	go func() {
		err := remotessh.AddHostConfig(cfgPath, entry)
		w.updateLive(func() {
			if w.remote.addHost != dlg {
				return
			}
			dlg.saving = false
			if err != nil {
				dlg.errMsg = locales.RemoteSSHAddHostFailed(err.Error())
				return
			}
			w.remote.addHost = nil
			w.toast(locales.RemoteSSHAddHostSaved(alias))
			w.openRemoteHostPicker()
		})
	}()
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
