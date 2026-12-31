package app

import (
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/pythonenv"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	pythonStatusMenuID   = "status-python-env"
	pythonSettingsMenuID = "settings-python-env"
)

func (w *Workbench) openPythonEnvSettings() {
	w.page.cat = catLSP
	w.page.filter = ""
	w.page.revealKey = "python.env"
	w.openSettingsPage()
	w.ensurePythonEnvsDiscovered()
}

func (w *Workbench) openPythonEnvPicker() {
	if w.ws == nil {
		return
	}
	w.ensurePythonEnvsDiscovered()
	w.openPicker(pickPythonEnv)
}

func (w *Workbench) showStatusPythonEnv(t *docTab) bool {
	if w.ws == nil {
		return false
	}
	if isPythonLanguageTab(t) {
		return true
	}
	if strings.TrimSpace(w.python.configured) != "" {
		return true
	}
	if w.python.hasResolved && (w.python.resolved.Source == pythonenv.SourceWorkspace || w.python.resolved.Source == pythonenv.SourceVSCode) {
		return true
	}
	return false
}

// statusPythonEnv renders the workspace Python environment indicator and picker
// trigger in the status bar.
func (w *Workbench) statusPythonEnv(c *ui.Context, p *theme.Palette, t *docTab) {
	if !w.showStatusPythonEnv(t) {
		return
	}
	label := locales.PythonEnvAuto()
	tooltip := locales.PythonEnvStatusTooltip()
	hasErr := false
	switch {
	case w.python.resolveErr != nil && (w.python.configured != "" || w.python.vscodePath != ""):
		label = locales.PythonEnvStatusError()
		tooltip = formatPythonResolveError(w.python.resolveErr)
		hasErr = true
	case w.python.hasResolved:
		label = w.python.resolved.ShortLabel()
		tooltip = locales.PythonEnvStatusTooltipPath(formatDisplayPath(w.python.resolved.Path, w.pythonEnvHomeDir()))
	case w.python.configured != "":
		label = formatDisplayPath(w.python.configured, w.pythonEnvHomeDir())
		tooltip = locales.PythonEnvStatusTooltipPath(label)
	}

	open := !w.menu.ctx && w.menu.id == pythonStatusMenuID
	btn := statusButton(c.Key("status-python-env"), p, label, tooltip, func() {
		if hasErr {
			ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Deleted)
			ui.Text(c, label).TextColor(p.Deleted).SingleLine()
		} else {
			ui.Icon(c, icons.Code).FontSize(theme.IconSmall).TextColor(p.Text2)
			ui.Text(c, label).SingleLine()
		}
	})
	if !open && btn.Clicked() {
		w.ensurePythonEnvsDiscovered()
	}
	w.popupMenu(c, p, btn, popupMenuOptions{
		ID:           pythonStatusMenuID,
		At:           ui.AnchorTopEnd,
		Self:         ui.AnchorBottomEnd,
		MarginBottom: theme.Space4,
		MinWidth:     theme.FontPickerWidth,
		MaxWidth:     theme.MenuMaxWidth,
		MaxHeight:    theme.StatusMenuMaxHeight,
		OnClose:      func() { w.python.menuSearch = "" },
	}, func() []menuEntry { return w.pythonEnvMenuEntries(true) })
}

func (w *Workbench) pythonEnvIsSelected(env pythonenv.Env) bool {
	if strings.TrimSpace(w.python.configured) == "" {
		return false
	}
	if w.python.hasResolved && w.pythonPathMatches(w.python.resolved.Path, env.Path) {
		return true
	}
	return w.pythonPathMatches(w.python.configured, env.Path) || (env.Root != "" && w.pythonPathMatches(w.python.configured, env.Root))
}

func (w *Workbench) pythonEnvMenuEntries(includeSettingsLink bool) []menuEntry {
	home := w.pythonEnvHomeDir()
	autoSub := ""
	if w.python.hasAutoResolved {
		autoSub = w.python.autoResolved.DisplayName() + " · " + formatDisplayPath(w.python.autoResolved.Path, home)
	}
	entries := []menuEntry{
		{Search: &w.python.menuSearch, Label: locales.PythonEnvSearchPlaceholder()},
		{
			Key:      "python-env-auto",
			Icon:     icons.Code,
			Label:    locales.PythonEnvAuto(),
			Subtitle: autoSub,
			Tooltip:  autoSub,
			Checked:  strings.TrimSpace(w.python.configured) == "",
			Do:       func() { w.setWorkspacePythonEnv("", true) },
		},
	}

	if w.python.discoverLoading && !w.python.discoveredLoaded {
		entries = append(entries, menuEntry{Sep: true}, menuEntry{
			Key:      "python-env-loading",
			Label:    locales.PythonEnvDetecting(),
			Disabled: true,
		})
	} else if len(w.python.discovered) == 0 {
		entries = append(entries, menuEntry{Sep: true}, menuEntry{
			Key:      "python-env-empty",
			Label:    locales.PythonEnvNoneDetected(),
			Disabled: true,
		})
	} else {
		var wsGroup, virtGroup, sysGroup []pythonenv.Env
		for _, env := range w.python.discovered {
			switch env.Source {
			case pythonenv.SourceWorkspace:
				wsGroup = append(wsGroup, env)
			case pythonenv.SourceSystem:
				sysGroup = append(sysGroup, env)
			default:
				virtGroup = append(virtGroup, env)
			}
		}
		appendGroup := func(header string, group []pythonenv.Env) {
			if len(group) == 0 {
				return
			}
			entries = append(entries, menuEntry{Sep: true}, menuEntry{
				Header: true,
				Label:  header,
			})
			for _, item := range group {
				env := item
				displayPath := formatDisplayPath(env.Path, home)
				note := pythonEnvSourceNote(env.Source)
				entries = append(entries, menuEntry{
					Key:      "python-env-" + env.Path,
					Icon:     icons.Code,
					Label:    env.DisplayName(),
					Subtitle: displayPath,
					Note:     note,
					Tooltip:  displayPath,
					Checked:  w.pythonEnvIsSelected(env),
					Do:       func() { w.setWorkspacePythonEnv(env.Path, true) },
				})
			}
		}
		appendGroup(locales.PythonEnvGroupWorkspace(), wsGroup)
		appendGroup(locales.PythonEnvGroupVirtual(), virtGroup)
		appendGroup(locales.PythonEnvGroupSystem(), sysGroup)
	}

	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{
			Key:   "python-env-custom",
			Icon:  icons.Edit,
			Label: locales.PythonEnvEnterPath(),
			Do:    w.openPythonEnvCustomDialog,
		},
		menuEntry{
			Key:   "python-env-refresh",
			Icon:  icons.Refresh,
			Label: locales.PythonEnvRefresh(),
			Do: func() {
				w.discoverPythonEnvs(true)
				w.refreshPythonEnv()
			},
		},
	)
	if includeSettingsLink {
		entries = append(entries, menuEntry{
			Key:   "python-env-settings",
			Icon:  icons.Settings,
			Label: locales.PythonEnvConfigure(),
			Do:    w.openPythonEnvSettings,
		})
	}
	return entries
}

func pythonEnvSourceNote(source pythonenv.Source) string {
	switch source {
	case pythonenv.SourceConda:
		return "Conda"
	case pythonenv.SourcePyenv:
		return "pyenv"
	case pythonenv.SourcePoetry:
		return "Poetry"
	case pythonenv.SourceUV:
		return "uv"
	case pythonenv.SourceVirtualEnv:
		return "venv"
	default:
		return ""
	}
}

// pythonEnvPickerItems builds Omnibar items for Command Palette "Python: Select Interpreter".
func (w *Workbench) pythonEnvPickerItems(query string) []omniItem {
	home := w.pythonEnvHomeDir()
	var items []omniItem

	addIfMatch := func(it omniItem) {
		if query == "" {
			items = append(items, it)
			return
		}
		if pos, _, ok := fuzzy(query, it.title); ok {
			it.hl = pos
			items = append(items, it)
			return
		}
		if it.detail != "" {
			if dpos, _, ok := fuzzy(query, it.detail); ok {
				it.dhl = dpos
				items = append(items, it)
			}
		}
	}

	autoDetail := ""
	if w.python.hasAutoResolved {
		autoDetail = w.python.autoResolved.DisplayName() + " — " + formatDisplayPath(w.python.autoResolved.Path, home)
	}
	addIfMatch(omniItem{
		title:  locales.PythonEnvAuto(),
		detail: autoDetail,
		icon:   icons.Code,
		on:     strings.TrimSpace(w.python.configured) == "",
		run:    func(bool) { w.setWorkspacePythonEnv("", true) },
	})

	if w.python.discoverLoading && !w.python.discoveredLoaded {
		items = append(items, omniItem{
			title:    locales.PythonEnvDetecting(),
			loading:  true,
			disabled: true,
		})
	} else {
		for _, item := range w.python.discovered {
			env := item
			detail := formatDisplayPath(env.Path, home)
			if tag := pythonEnvSourceNote(env.Source); tag != "" {
				detail = tag + " · " + detail
			}
			addIfMatch(omniItem{
				title:   env.DisplayName(),
				detail:  detail,
				tooltip: env.Path,
				icon:    icons.Code,
				on:      w.pythonEnvIsSelected(env),
				run:     func(bool) { w.setWorkspacePythonEnv(env.Path, true) },
			})
		}
	}

	addIfMatch(omniItem{
		title: locales.PythonEnvEnterPath(),
		icon:  icons.Edit,
		run:   func(bool) { w.openPythonEnvCustomDialog() },
	})
	addIfMatch(omniItem{
		title: locales.PythonEnvRefresh(),
		icon:  icons.Refresh,
		run: func(bool) {
			w.discoverPythonEnvs(true)
			w.refreshPythonEnv()
			w.openPicker(pickPythonEnv)
		},
	})
	return items
}

// openPythonEnvCustomDialog opens a modal form dialog for entering or browsing
// a custom Python interpreter binary or virtual environment directory path.
func (w *Workbench) openPythonEnvCustomDialog() {
	if w.ws == nil {
		return
	}
	value := w.python.configured
	ws := w.ws
	wsGen := w.wsGen

	var d *formDialog
	d = &formDialog{
		id:      "python-env-custom-dialog",
		title:   locales.PythonEnvCustomTitle(),
		primary: locales.PythonEnvApply(),
		rules: []formRule{{
			value: &value,
			check: func() string {
				if err := pythonenv.ValidatePath(strings.TrimSpace(value)); err != nil {
					return formatPythonResolveError(err)
				}
				return ""
			},
		}},
		body: func(c *ui.Context, p *theme.Palette, dlg *formDialog) {
			ui.Column(c.Key("python-env-path")).AlignItems(ui.Stretch).Gap(theme.Space4).Children(func() {
				ui.Text(c, locales.PythonEnvCustomLabel()).FontSize(theme.FontSmall).TextColor(p.Text2)
				ui.Row(c).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
					dlg.input(c.Key("input"), p, locales.PythonEnvCustomLabel(), &value, true).
						Placeholder(locales.PythonEnvCustomPlaceholder()).OnSubmit(dlg.trySubmit)
					if !w.isRemote() && w.win != nil {
						IconButton{
							Icon:     icons.OpenFile,
							Label:    locales.PythonEnvBrowseFile(),
							Disabled: dlg.running || w.python.browsing,
						}.Build(c.Key("browse-file")).OnClick(func() {
							w.browsePythonPath(false, func(picked string) {
								if w.form == dlg {
									value = picked
									dlg.edit(&value)
									dlg.err = ""
								}
							})
						})
						IconButton{
							Icon:     icons.FolderOpen,
							Label:    locales.PythonEnvBrowseFolder(),
							Disabled: dlg.running || w.python.browsing,
						}.Build(c.Key("browse-folder")).OnClick(func() {
							w.browsePythonPath(true, func(picked string) {
								if w.form == dlg {
									value = picked
									dlg.edit(&value)
									dlg.err = ""
								}
							})
						})
					}
				})
				ui.Text(c, locales.PythonEnvCustomHint()).FontSize(theme.FontSmall).TextColor(p.Text3)
			})
		},
		submit: func() {
			trimmed := strings.TrimSpace(value)
			if trimmed == "" {
				if w.form == d {
					w.form = nil
				}
				w.setWorkspacePythonEnv("", true)
				return
			}
			d.err = ""
			homeDir := w.pythonEnvHomeDir()
			targetOS := w.pythonEnvTargetOS()
			gitEnv := slices.Clone(w.gitEnv.env)
			inherited := slices.Clone(w.processEnv())
			resolveLoginEnv := w.loginEnvFunc()
			finish := func(resolveErr error) {
				if w.form != d || wsGen != w.wsGen || w.ws != ws {
					return
				}
				d.running = false
				d.cancelRunning = nil
				if resolveErr != nil {
					d.err = formatPythonResolveError(resolveErr)
					return
				}
				w.form = nil
				w.setWorkspacePythonEnv(trimmed, true)
			}
			if w.win == nil && w.updateFn == nil {
				_, _, resolveErr, _, _, _ := w.resolvePythonEnvInBackground(
					w.pythonParentCtx(), ws, trimmed, homeDir, targetOS, true, gitEnv, inherited, resolveLoginEnv,
				)
				finish(resolveErr)
				return
			}
			d.running = true
			ctx, cancel := context.WithCancel(w.pythonParentCtx())
			d.cancelRunning = cancel
			w.python.jobs.Go(func() {
				defer cancel()
				_, _, resolveErr, _, _, _ := w.resolvePythonEnvInBackground(
					ctx, ws, trimmed, homeDir, targetOS, true, gitEnv, inherited, resolveLoginEnv,
				)
				w.updateLive(func() {
					finish(resolveErr)
				})
			})
		},
	}
	w.showForm(d)
}

func (w *Workbench) browsePythonPath(directory bool, onPicked func(string)) {
	if w.win == nil || w.python.browsing || w.isRemote() {
		return
	}
	w.python.browsing = true
	win := w.win
	wsGen := w.wsGen
	defaultPath := ""
	if w.ws != nil && !w.ws.IsRemote() {
		defaultPath = w.ws.Root()
	}
	title := locales.PythonEnvBrowseFile()
	if directory {
		title = locales.PythonEnvBrowseFolder()
	}
	w.python.jobs.Go(func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:          win,
			Title:           title,
			ButtonLabel:     locales.ActionOpen(),
			DefaultPath:     defaultPath,
			Directory:       directory,
			ShowHiddenFiles: true,
		})
		w.updateLive(func() {
			w.python.browsing = false
			if err != nil || len(paths) == 0 || wsGen != w.wsGen {
				return
			}
			if onPicked != nil {
				onPicked(paths[0])
			}
		})
	})
}

func (w *Workbench) pythonSettingsMatches(cat settingsCategory, matches func(...string) bool) bool {
	if cat != catLSP {
		return false
	}
	texts := []string{
		categoryName(cat),
		"python",
		"python.env",
		"venv",
		"conda",
		"interpreter",
		locales.PythonEnvTitle(),
		locales.ActionPythonSelectEnv(),
		locales.ActionPythonRunFile(),
		locales.PythonEnvAuto(),
		locales.PythonEnvCustomLabel(),
	}
	if w.ws != nil {
		texts = append(texts, locales.PythonEnvWorkspaceHint(w.projectName()), w.python.configured)
		if w.python.hasResolved {
			texts = append(texts, w.python.resolved.Path, w.python.resolved.DisplayName())
		}
	} else {
		texts = append(texts, locales.PythonEnvNoWorkspaceHint())
	}
	return matches(texts...)
}

// Wrap the controls below the label when side panels leave too little space.
func pythonSettingsRow(c *ui.Context, label, controls func()) {
	ui.Row(c).Wrap().GapX(theme.Space16).GapY(theme.Space8).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).Basis(theme.SettingLabelMin).MinWidth(0).Gap(theme.Space3).Children(label)
		controls()
	})
}

// pythonSettingsSection renders the workspace-level Python environment
// configuration section inside Settings > Language Services.
func (w *Workbench) pythonSettingsSection(c *ui.Context, p *theme.Palette) {
	if w.ws != nil {
		w.ensurePythonEnvsDiscovered()
		if !w.python.settingsInputSet {
			w.python.settingsInput = w.python.configured
			w.python.settingsInputSet = true
		}
	}

	section := ui.Column(c).Padding(theme.Space12, 0).Gap(theme.Space8).AlignItems(ui.Stretch).
		BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line)
	if w.page.revealKey == "python.env" {
		w.page.revealKey = ""
		section.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
	}
	section.Children(func() {
		pythonSettingsRow(c, func() {
			ui.Text(c, locales.PythonEnvTitle()).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).TextColor(p.Text)
			hint := locales.PythonEnvNoWorkspaceHint()
			if w.ws != nil {
				hint = locales.PythonEnvWorkspaceHint(w.projectName())
			}
			ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(p.Text2)
		}, func() {
			if w.ws != nil {
				ui.Row(c).Shrink(1).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
					w.pythonSettingsSelectButton(c.Key("select"), p)
					IconButton{
						Icon:     icons.Refresh,
						Label:    locales.PythonEnvRefresh(),
						Disabled: w.python.discoverLoading,
					}.Build(c.Key("refresh")).OnClick(func() {
						w.discoverPythonEnvs(true)
						w.refreshPythonEnv()
					})
					if strings.TrimSpace(w.python.configured) != "" {
						IconButton{
							Icon:  icons.Discard,
							Label: locales.PythonEnvReset(),
						}.Build(c.Key("reset")).OnClick(func() {
							w.setWorkspacePythonEnv("", true)
						})
					}
				})
			}
		})

		if w.ws == nil {
			return
		}

		// Direct custom interpreter or virtual environment directory path input.
		ui.Row(c.Key("custom-row")).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			in := w.textInputBase(c.Key("path-input"), &w.python.settingsInput).
				Grow(1).MinWidth(0).Height(theme.ButtonHeight).Padding(0, theme.Space8).
				Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).
				FontSize(theme.FontUI).TextColor(p.Text).CaretColor(p.Accent).
				Placeholder(locales.PythonEnvCustomPlaceholder()).PlaceholderColor(p.Text3).
				Label(locales.PythonEnvCustomLabel()).Disabled(w.python.settingsApplying)
			if in.Changed() {
				w.python.settingsErr = ""
			}
			applyCustom := func() {
				w.applySettingsPythonEnvInput()
			}
			in.OnSubmit(applyCustom)
			if !w.isRemote() && w.win != nil {
				IconButton{
					Icon:     icons.OpenFile,
					Label:    locales.PythonEnvBrowseFile(),
					Disabled: w.python.settingsApplying || w.python.browsing,
				}.Build(c.Key("browse-file")).OnClick(func() {
					w.browsePythonPath(false, func(picked string) {
						w.python.settingsInput = picked
						w.python.settingsInputSet = true
						w.python.settingsErr = ""
						w.applySettingsPythonEnvInput()
					})
				})
				IconButton{
					Icon:     icons.FolderOpen,
					Label:    locales.PythonEnvBrowseFolder(),
					Disabled: w.python.settingsApplying || w.python.browsing,
				}.Build(c.Key("browse-folder")).OnClick(func() {
					w.browsePythonPath(true, func(picked string) {
						w.python.settingsInput = picked
						w.python.settingsInputSet = true
						w.python.settingsErr = ""
						w.applySettingsPythonEnvInput()
					})
				})
			}
			dirty := strings.TrimSpace(w.python.settingsInput) != strings.TrimSpace(w.python.configured)
			setButtonDisabled(
				textButton(c.Key("apply"), p, locales.PythonEnvApply(), buttonNormal).Shrink(0),
				!dirty || w.python.settingsApplying,
			).OnClick(applyCustom)
		})

		w.pythonSettingsStatusLine(c.Key("status"), p)
	})
}

func (w *Workbench) pythonSettingsSelectButton(c *ui.Context, p *theme.Palette) {
	home := w.pythonEnvHomeDir()
	display := locales.PythonEnvAuto()
	if strings.TrimSpace(w.python.configured) == "" {
		if w.python.hasResolved {
			display = locales.PythonEnvAutoUsing(w.python.resolved.ShortLabel())
		}
	} else if w.python.hasResolved {
		display = w.python.resolved.DisplayName()
	} else {
		display = formatDisplayPath(w.python.configured, home)
	}

	b := ui.ButtonBase(c).Width(theme.SettingControl).MinWidth(0).Shrink(1).Height(theme.ButtonHeight).Padding(0, theme.Space10).
		Gap(theme.Space6).Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).
		Label(locales.PythonEnvTitle()).Cursor(ui.CursorPointer)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover.Over(p.Elev))
	}
	b.Children(func() {
		ui.Icon(c, icons.Code).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
		ui.Text(c, display).FontSize(theme.FontUI).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
	})
	w.popupMenu(c, p, b, popupMenuOptions{
		ID:        w.settingsMenuID(pythonSettingsMenuID),
		At:        ui.AnchorBottomEnd,
		Self:      ui.AnchorTopEnd,
		MarginTop: theme.Space4,
		MinWidth:  theme.FontPickerWidth,
		MaxWidth:  theme.MenuMaxWidth,
		MaxHeight: theme.FontPickerMax,
		OnClose:   func() { w.python.menuSearch = "" },
	}, func() []menuEntry { return w.pythonEnvMenuEntries(false) })
}

func (w *Workbench) pythonSettingsStatusLine(c *ui.Context, p *theme.Palette) {
	home := w.pythonEnvHomeDir()
	switch {
	case w.python.settingsErr != "":
		ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Deleted).Shrink(0)
			ui.Text(c, w.python.settingsErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
		})
	case w.python.resolveErr != nil:
		color := p.Warning
		if strings.TrimSpace(w.python.configured) != "" || strings.TrimSpace(w.python.vscodePath) != "" {
			color = p.Deleted
		}
		ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(color).Shrink(0)
			ui.Text(c, formatPythonResolveError(w.python.resolveErr)).FontSize(theme.FontSmall).TextColor(color)
		})
	case w.python.hasResolved:
		displayPath := formatDisplayPath(w.python.resolved.Path, home)
		text := locales.PythonEnvActive(displayPath)
		if w.python.resolved.Version != "" {
			text = locales.PythonEnvActiveWithVersion(displayPath, w.python.resolved.Version)
		}
		sourceLabel := locales.PythonEnvSourceAuto()
		switch w.python.resolved.Source {
		case pythonenv.SourceConfigured:
			sourceLabel = locales.PythonEnvSourceConfigured()
		case pythonenv.SourceVSCode:
			sourceLabel = locales.PythonEnvSourceVSCode()
		}
		ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.LSPReady).FontSize(theme.IconSmall).TextColor(p.Added).Shrink(0)
			ui.Text(c, text).FontSize(theme.FontSmall).TextColor(p.Text2).MinWidth(0).Shrink(1)
			ui.Text(c, "· "+sourceLabel).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().Shrink(0)
		})
	case w.python.discoverLoading:
		ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.Text3).Label(locales.PythonEnvDetecting())
			ui.Text(c, locales.PythonEnvDetecting()).FontSize(theme.FontSmall).TextColor(p.Text3)
		})
	}
}

func (w *Workbench) applySettingsPythonEnvInput() {
	if w.ws == nil || w.python.settingsApplying {
		return
	}
	trimmed := strings.TrimSpace(w.python.settingsInput)
	if trimmed == "" {
		w.setWorkspacePythonEnv("", true)
		return
	}
	if err := pythonenv.ValidatePath(trimmed); err != nil {
		w.python.settingsErr = formatPythonResolveError(err)
		return
	}
	w.python.settingsErr = ""
	w.python.applyGen++
	if w.python.applyCancel != nil {
		w.python.applyCancel()
		w.python.applyCancel = nil
	}
	gen := w.python.applyGen
	ws := w.ws
	wsGen := w.wsGen
	homeDir := w.pythonEnvHomeDir()
	targetOS := w.pythonEnvTargetOS()
	gitEnv := slices.Clone(w.gitEnv.env)
	inherited := slices.Clone(w.processEnv())
	resolveLoginEnv := w.loginEnvFunc()

	finish := func(resolveErr error) {
		if gen != w.python.applyGen || wsGen != w.wsGen || w.ws != ws {
			return
		}
		w.python.applyCancel = nil
		w.python.settingsApplying = false
		if resolveErr != nil {
			w.python.settingsErr = formatPythonResolveError(resolveErr)
			return
		}
		w.setWorkspacePythonEnv(trimmed, true)
	}

	if w.win == nil && w.updateFn == nil {
		_, _, resolveErr, _, _, _ := w.resolvePythonEnvInBackground(
			w.pythonParentCtx(), ws, trimmed, homeDir, targetOS, true, gitEnv, inherited, resolveLoginEnv,
		)
		finish(resolveErr)
		return
	}

	w.python.settingsApplying = true
	ctx, cancel := context.WithCancel(w.pythonParentCtx())
	w.python.applyCancel = cancel

	w.python.jobs.Go(func() {
		defer cancel()
		_, _, resolveErr, _, _, _ := w.resolvePythonEnvInBackground(
			ctx, ws, trimmed, homeDir, targetOS, true, gitEnv, inherited, resolveLoginEnv,
		)
		w.updateLive(func() {
			finish(resolveErr)
		})
	})
}
