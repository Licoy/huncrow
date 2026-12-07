package app

import (
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type lspStatusKind int

const (
	lspStatusNone lspStatusKind = iota
	lspStatusProgress
	lspStatusInstallError
	lspStatusNoCommand
	lspStatusRunning
	lspStatusStarting
	lspStatusMissing
	lspStatusCrashed
)

type lspServerStatusInfo struct {
	kind    lspStatusKind
	text    string
	tooltip string
	spinner bool
}

type lspMenuAction int

const (
	lspMenuEdit lspMenuAction = iota
	lspMenuUpdate
	lspMenuReset
	lspMenuOutput
	lspMenuSep
	lspMenuUninstall
	lspMenuDelete
)

type lspServerMenuItem struct {
	action   lspMenuAction
	disabled bool
	danger   bool
}

func lspServersMatch(user map[string]settings.LSPServer, goos string, matches func(...string) bool) bool {
	for _, spec := range lsp.Specs(user, goos) {
		if matches(spec.Name) || matches(spec.Languages...) || matches(slices.Collect(maps.Keys(spec.FileTypes))...) {
			return true
		}
	}
	return false
}

func (w *Workbench) lspServersHeaderActions(c *ui.Context) {
	IconButton{Icon: icons.Add, Label: locales.LspServerAdd()}.
		Build(c.Key("lsp-add")).OnClick(w.openLSPPresetPicker)
	IconButton{Icon: icons.CodeFile, Label: locales.ActionEditInSettingsJSON(), Disabled: w.opts.UserData == ""}.
		Build(c.Key("lsp-open-json")).OnClick(w.openSettings)
}

func (w *Workbench) lspServersControl(c *ui.Context, p *theme.Palette) {
	w.ensureLSPInstallDetails()
	specs := w.lspSpecs()
	ui.Column(c).AlignItems(ui.Stretch).Background(p.Base).Border(theme.Hairline, p.Line).
		Radius(theme.RadiusM).Clip().Children(func() {
		for i, spec := range specs {
			if i > 0 {
				ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
			}
			w.lspServerRow(c, p, spec)
		}
	})
}

func (w *Workbench) lspServerRow(c *ui.Context, p *theme.Palette, spec lsp.ServerSpec) {
	key := "lsp-server-" + spec.Name
	var (
		server  lspInstallServer
		job     lspInstallJob
		failure lspInstallFailure
	)
	if s := w.lsp.install; s != nil && !w.isRemote() {
		server = s.snapshot.servers[spec.Name]
		job = s.jobs[spec.Name]
		failure = s.failures[spec.Name]
	}
	busy := job.action != 0
	actions := lspInstallActionsFor(spec, server, job)
	active := w.ws != nil && w.set.LSPEnabled
	statusInfo := lspServerStatusFor(spec, server, job, failure, w.lsp.statuses, active)

	// Siblings, not children, of the row button: a button's subtree is one
	// accessible element, so nested controls would be unreachable.
	rowBox := ui.Row(c.Key(key + "-row")).AlignItems(ui.Stretch)
	if !busy {
		rowBox.Cursor(ui.CursorPointer)
	}
	rowBox.Children(func() {
		rowBtn := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).Justify(ui.Start).Gap(theme.Space10).
			AlignItems(ui.Center).Padding(theme.Space8, theme.Space8, theme.Space8, theme.Space12).
			Role(ui.RoleButton).Label(locales.LspServerEdit(spec.Name))
		setButtonDisabled(rowBtn, busy).DimDisabled(false)
		rowBtn.Children(func() {
			ui.Image(c, lspServerIcon(spec)).Size(theme.FileIconSize, theme.FileIconSize).Shrink(0)
			lspServerSummary(c.Key("summary"), p, spec, server)
			if statusInfo.kind != lspStatusNone {
				lspServerStatusView(c, p, key, statusInfo)
			}
		})
		rowBtn.OnClick(func() { w.openLSPServerForm(spec.Name) })

		var actionBtn, moreBtn, sw ui.Element
		controls := ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(theme.Space6).
			Padding(0, theme.Space12, 0, 0)
		controls.Children(func() {
			actionBtn = w.lspServerPrimaryAction(c, spec, server, job, actions, key)
			moreBtn = IconButton{Icon: icons.More, Label: locales.ActionMore()}.Build(c.Key(key + "-more"))
			w.popupMenu(c, p, moreBtn, popupMenuOptions{
				ID:        w.settingsMenuID("lsp-server:" + spec.Name),
				At:        ui.AnchorBottomEnd,
				Self:      ui.AnchorTopEnd,
				MarginTop: theme.Space4,
			}, func() []menuEntry {
				return w.lspServerMenuEntries(spec, server, job)
			})
			enabled := !spec.Disabled
			sw = setButtonDisabled(ui.Switch(c.Key(key+"-enabled"), &enabled).
				Size(theme.SwitchSmallW, theme.SwitchSmallH).Radius(theme.RadiusFull).
				Label(locales.LspServerEnable(spec.Name)), busy)
			sw.OnClick(func() {
				defaults := lspServerDefaults(spec.Name)
				entry := lspUserServer(w.set.LSPServers, defaults, spec.Name)
				entry.Disabled = !enabled
				w.saveLSPServer(defaults, spec.Name, spec.Name, &entry)
			})
		})

		hovered := (!busy && (rowBox.Hovered() || controls.Hovered() || rowBtn.Hovered() || rowBtn.Pressed() || sw.Hovered() || sw.Pressed())) ||
			moreBtn.Hovered() || moreBtn.Pressed() ||
			(actionBtn.Valid() && (actionBtn.Hovered() || actionBtn.Pressed()))
		if hovered {
			rowBox.Background(p.Hover)
		}
	})
}

func (w *Workbench) lspServerPrimaryAction(c *ui.Context, spec lsp.ServerSpec, server lspInstallServer, job lspInstallJob, actions lspInstallAction, key string) ui.Element {
	name := spec.Name
	switch {
	case actions&lspInstallCancel != 0:
		return IconButton{Icon: icons.Close, Label: locales.LspInstallCancel(), Disabled: job.cancel == nil}.
			Build(c.Key(key + "-cancel-install")).OnClick(func() { w.cancelLSPInstall(name) })
	case actions&lspInstallRun != 0:
		return IconButton{Icon: icons.Pull, Label: lspInstallButtonLabel(name, server.available)}.
			Build(c.Key(key + "-install")).OnClick(func() { w.startLSPInstallAction(name, lspInstallRun) })
	default:
		ui.Box(c).Width(theme.IconButtonSmall).Shrink(0)
		return ui.Element{}
	}
}

func lspServerSummary(c *ui.Context, p *theme.Palette, spec lsp.ServerSpec, server lspInstallServer) {
	nameColor := p.Text
	if spec.Disabled {
		nameColor = p.Text3
	}
	ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
		ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, spec.Name).FontSize(theme.FontUI).FontWeight(theme.WeightMedium).
				TextColor(nameColor).SingleLine().MinWidth(0)
			if tag := lspServerTag(spec, server); tag != "" {
				ui.Text(c, tag).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
			}
		})
		cmd := shellenv.JoinCommandLine(spec.Command)
		fileTypes := strings.Join(slices.Sorted(maps.Keys(spec.FileTypes)), " ")
		if cmd != "" || fileTypes != "" {
			meta := ui.Row(c).Gap(theme.Space4).AlignItems(ui.Center).MinWidth(0)
			if tip := lspServerMetaTooltip(spec); tip != "" {
				meta.Tooltip(tip)
			}
			meta.Children(func() {
				if cmd != "" {
					ui.Text(c, cmd).Font(theme.CodeFont).FontSize(theme.FontSmall).
						TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
				}
				if cmd != "" && fileTypes != "" {
					ui.Text(c, "·").FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
				}
				if fileTypes != "" {
					ui.Text(c, fileTypes).FontSize(theme.FontSmall).
						TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
				}
			})
		}
	})
}

func lspServerStatusView(c *ui.Context, p *theme.Palette, key string, info lspServerStatusInfo) {
	color := lspStatusColor(p, info.kind)
	row := ui.Row(c.Key(key + "-status")).Shrink(0).AlignItems(ui.Center).Gap(theme.Space5)
	if info.tooltip != "" {
		row.Tooltip(info.tooltip)
	}
	row.Children(func() {
		if info.spinner {
			ui.Spinner(c).FontSize(theme.IconSmall).TextColor(color).Shrink(0)
		} else {
			ui.Box(c).Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).
				Background(color).Shrink(0)
		}
		tc := c
		if info.kind == lspStatusProgress {
			tc = c.Key(key + "-progress")
		}
		ui.Text(tc, info.text).FontSize(theme.FontSmall).TextColor(color).SingleLine().Shrink(0)
	})
}

func lspServerIcon(spec lsp.ServerSpec) *ui.SVG {
	return lspFileTypesIcon(spec.FileTypes)
}

func lspServerTag(spec lsp.ServerSpec, server lspInstallServer) string {
	var parts []string
	if spec.Source == lsp.SourceInstalled && server.installed.Version != "" {
		parts = append(parts, locales.LspInstallManaged(server.installed.Version))
	} else if !spec.Builtin {
		return locales.LspServerCustom()
	}
	if spec.Overridden {
		parts = append(parts, locales.LspServerModified())
	}
	return strings.Join(parts, " · ")
}

func lspServerMetaTooltip(spec lsp.ServerSpec) string {
	var parts []string
	if cmd := shellenv.JoinCommandLine(spec.Command); cmd != "" {
		parts = append(parts, cmd)
	}
	if len(spec.FileTypes) > 0 {
		parts = append(parts, strings.Join(slices.Sorted(maps.Keys(spec.FileTypes)), " "))
	}
	if len(spec.Languages) > 0 {
		parts = append(parts, strings.Join(spec.Languages, ", "))
	}
	return strings.Join(parts, "\n")
}

func lspServerStatusFor(spec lsp.ServerSpec, server lspInstallServer, job lspInstallJob, failure lspInstallFailure, statuses []lsp.ServerStatus, active bool) lspServerStatusInfo {
	if job.action != 0 {
		text := job.text()
		return lspServerStatusInfo{kind: lspStatusProgress, text: text, tooltip: text, spinner: true}
	}
	if failure.err != nil {
		if text := lspInstallFailureText(failure); text != "" {
			return lspServerStatusInfo{kind: lspStatusInstallError, text: text, tooltip: failure.err.Error()}
		}
	}
	if spec.Disabled {
		return lspServerStatusInfo{}
	}
	if !spec.Builtin && len(spec.Command) == 0 {
		return lspServerStatusInfo{kind: lspStatusNoCommand, text: locales.LspServerNoCommand()}
	}
	if !active {
		return lspServerStatusInfo{}
	}
	// No status entry means no manager is running (restricted mode, startup);
	// the zero State is Missing, so it must not fall through.
	i := slices.IndexFunc(statuses, func(s lsp.ServerStatus) bool { return s.Name == spec.Name })
	if i < 0 {
		return lspServerStatusInfo{}
	}
	st := statuses[i]
	switch st.State {
	case lsp.Ready:
		return lspServerStatusInfo{kind: lspStatusRunning, text: locales.LspServerRunning()}
	case lsp.Starting:
		return lspServerStatusInfo{kind: lspStatusStarting, text: locales.LspServerStarting(), spinner: true}
	case lsp.Missing:
		tip := st.Err
		if spec.Builtin && spec.Source != lsp.SourceUser || spec.PresetDefault {
			if reason := lspInstallReasonText(server.available.Reason); reason != "" {
				tip = reason
			}
		}
		return lspServerStatusInfo{kind: lspStatusMissing, text: locales.LspServerMissing(), tooltip: tip}
	case lsp.Crashed:
		return lspServerStatusInfo{
			kind:    lspStatusCrashed,
			text:    lspCrashedStatusText(st.Restarts),
			tooltip: lspCrashedTooltip(st.Err, st.Stderr),
		}
	default:
		return lspServerStatusInfo{}
	}
}

func lspCrashedStatusText(restarts int) string {
	if restarts == 0 {
		return locales.LspServerStartFailed()
	}
	return locales.LspServerCrashed()
}

func lspCrashedTooltip(errStr, stderr string) string {
	return formatStderrTooltip(errStr, stderr, 1)
}

func lspLastStderrLine(stderr string) string {
	return lastStderrLines(stderr, 1)
}

func formatStderrTooltip(errStr, stderr string, maxLines int) string {
	errStr = strings.TrimSpace(errStr)
	tail := lastStderrLines(stderr, maxLines)
	switch {
	case errStr != "" && tail != "" && tail != errStr:
		return errStr + "\n" + tail
	case errStr != "":
		return errStr
	default:
		return tail
	}
}

func lastStderrLines(stderr string, maxLines int) string {
	if maxLines <= 0 {
		return ""
	}
	var lines []string
	for line := range strings.SplitSeq(stderr, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

func lspStatusColor(p *theme.Palette, kind lspStatusKind) ui.Color {
	switch kind {
	case lspStatusRunning:
		return p.Added
	case lspStatusStarting, lspStatusProgress:
		return p.AccentText
	case lspStatusMissing, lspStatusNoCommand:
		return p.Warning
	case lspStatusCrashed, lspStatusInstallError:
		return p.Deleted
	default:
		return p.Text3
	}
}

func lspServerMenuItems(spec lsp.ServerSpec, server lspInstallServer, job lspInstallJob) []lspServerMenuItem {
	busy := job.action != 0
	managed := spec.Builtin || spec.PresetDefault
	items := []lspServerMenuItem{
		{action: lspMenuEdit, disabled: busy},
	}
	if managed && spec.Source == lsp.SourceInstalled && server.available.Supported && server.update {
		items = append(items, lspServerMenuItem{action: lspMenuUpdate, disabled: busy})
	}
	if spec.Builtin && spec.Overridden {
		items = append(items, lspServerMenuItem{action: lspMenuReset, disabled: busy})
	}
	items = append(items, lspServerMenuItem{action: lspMenuOutput})

	var danger []lspServerMenuItem
	if managed && spec.Source == lsp.SourceInstalled {
		danger = append(danger, lspServerMenuItem{action: lspMenuUninstall, disabled: busy, danger: true})
	}
	if !spec.Builtin {
		danger = append(danger, lspServerMenuItem{action: lspMenuDelete, disabled: busy, danger: true})
	}
	if len(danger) > 0 {
		items = append(items, lspServerMenuItem{action: lspMenuSep})
		items = append(items, danger...)
	}
	return items
}

func (w *Workbench) lspServerMenuEntries(spec lsp.ServerSpec, server lspInstallServer, job lspInstallJob) []menuEntry {
	name := spec.Name
	key := "lsp-server-" + name
	items := lspServerMenuItems(spec, server, job)
	entries := make([]menuEntry, 0, len(items))
	for _, item := range items {
		switch item.action {
		case lspMenuEdit:
			entries = append(entries, menuEntry{
				Key:      key + "-edit",
				Icon:     icons.Edit,
				Label:    locales.LspServerMenuEdit(),
				Disabled: item.disabled,
				Do:       func() { w.openLSPServerForm(name) },
			})
		case lspMenuUpdate:
			entries = append(entries, menuEntry{
				Key:      key + "-update",
				Icon:     icons.Refresh,
				Label:    locales.LspInstallUpdateTo(server.available.Version),
				Disabled: item.disabled,
				Do:       func() { w.startLSPInstallAction(name, lspInstallUpdate) },
			})
		case lspMenuReset:
			entries = append(entries, menuEntry{
				Key:      key + "-reset",
				Icon:     icons.Discard,
				Label:    locales.LspServerReset(),
				Disabled: item.disabled,
				Do:       func() { w.saveLSPServer(lspServerDefaults(name), name, name, nil) },
			})
		case lspMenuOutput:
			entries = append(entries, menuEntry{
				Key:   key + "-output",
				Icon:  icons.OpenFile,
				Label: locales.LspServerViewOutput(),
				Do:    w.openLSPOutput,
			})
		case lspMenuSep:
			entries = append(entries, menuEntry{Sep: true})
		case lspMenuUninstall:
			entries = append(entries, menuEntry{
				Key:      key + "-uninstall",
				Icon:     icons.Delete,
				Label:    locales.LspInstallUninstall(),
				Danger:   item.danger,
				Disabled: item.disabled,
				Do:       func() { w.confirmLSPUninstall(name) },
			})
		case lspMenuDelete:
			entries = append(entries, menuEntry{
				Key:      key + "-delete",
				Icon:     icons.Delete,
				Label:    locales.ActionDelete(),
				Danger:   item.danger,
				Disabled: item.disabled,
				Do:       func() { w.confirmDeleteLSPServer(name) },
			})
		}
	}
	return entries
}

func (w *Workbench) confirmDeleteLSPServer(name string) {
	var body string
	if w.lspInstallActionsForName(name)&lspInstallRemove != 0 {
		body = locales.LspServerDeleteManagedBody()
	}
	w.ask = &askRequest{
		title: locales.LspServerDeleteConfirm(name), body: body, confirm: locales.ActionDelete(), danger: true, open: true,
		do: func() { w.deleteLSPServer(name) },
	}
}

func (w *Workbench) deleteLSPServer(name string) {
	shouldUninstall := w.lspInstallActionsForName(name)&lspInstallRemove != 0
	w.saveLSPServer(lsp.ServerSpec{}, name, name, nil)
	if shouldUninstall {
		w.runLSPInstallAction(name, lspInstallRemove)
	}
}

func (w *Workbench) saveLSPServer(defaults lsp.ServerSpec, old, name string, entry *settings.LSPServer) {
	defaults.Command = w.lspDefaultCommand(defaults)
	w.set.LSPServers = lspServerSettings(w.set.LSPServers, defaults, old, name, entry)
	w.commitSettings()
}
