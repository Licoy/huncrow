package app

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type formatLookResult struct {
	checked bool
	found   bool
	path    string
	err     string
}

type formatSettingsState struct {
	started       bool
	looking       bool
	gen           uint64
	cancel        context.CancelFunc
	lastWorkspace string
	results       map[string]formatLookResult
	presetPicker  *formatPresetPickerState

	addingFileType  bool
	addFileTypeText string
	addFileTypeErr  string
	addedKeys       []string
}

func (s *formatSettingsState) applyLookResults(gen uint64, results map[string]formatLookResult) bool {
	if gen != s.gen {
		return false
	}
	s.looking = false
	s.cancel = nil
	s.results = results
	return true
}

func (w *Workbench) stopFormatSettings() {
	st := &w.formatSettings
	st.gen++
	st.looking = false
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	w.closeFormatPresetPicker()
}

func (w *Workbench) formatWorkspaceRoot() string {
	if w.ws == nil {
		return ""
	}
	return w.ws.Root()
}

func (w *Workbench) ensureFormattersLookedUp() {
	wsRoot := w.formatWorkspaceRoot()
	if w.formatSettings.started && w.formatSettings.lastWorkspace == wsRoot {
		return
	}
	w.lookUpFormatters()
}

func (w *Workbench) formattersSettingsChanged(oldFormatters, newFormatters map[string]settings.Formatter) {
	if w.formatSettings.results != nil {
		for name := range w.formatSettings.results {
			next, ok := newFormatters[name]
			prev, hadPrev := oldFormatters[name]
			if !ok || !hadPrev || !slices.Equal(prev.Command, next.Command) || !maps.Equal(prev.Env, next.Env) {
				delete(w.formatSettings.results, name)
			}
		}
	}
	if !w.formatSettings.started {
		return
	}
	w.lookUpFormatters()
}

func (w *Workbench) lookUpFormatters() {
	if w.shutDown {
		return
	}
	st := &w.formatSettings
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	st.gen++
	gen := st.gen
	st.started = true
	wsRoot := w.formatWorkspaceRoot()
	st.lastWorkspace = wsRoot

	if len(w.set.FormatFormatters) == 0 {
		st.looking = false
		st.results = nil
		return
	}

	if w.win == nil && w.updateFn == nil {
		// Headless UI tests without an update callback cannot deliver async results.
		st.looking = false
		return
	}

	snap := make(map[string]settings.Formatter, len(w.set.FormatFormatters))
	for name, f := range w.set.FormatFormatters {
		snap[name] = f.Clone()
	}
	env := slices.Clone(w.lspEnvironment())
	isRemote := w.isRemote()
	var remoteRunner format.RemoteRunner
	if isRemote && w.remote.session != nil && w.remoteWorkspaceHandleID() != "" && w.trust.ctx != nil {
		remoteRunner = w.remote.session.FormatRunner(w.remoteWorkspaceHandleID())
	}

	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	st.cancel = cancel
	st.looking = true

	go func() {
		defer cancel()
		out := make(map[string]formatLookResult, len(snap))
		for _, name := range slices.Sorted(maps.Keys(snap)) {
			if ctx.Err() != nil {
				return
			}
			var resolved string
			var err error
			if isRemote {
				if remoteRunner == nil {
					err = errFormatRestricted
				} else {
					resolved, err = format.LookRemote(ctx, remoteRunner, wsRoot, snap[name])
				}
			} else {
				resolved, err = format.Look(env, wsRoot, snap[name])
			}
			if err != nil {
				out[name] = formatLookResult{checked: true, found: false, err: err.Error()}
			} else {
				out[name] = formatLookResult{checked: true, found: true, path: resolved}
			}
		}
		if ctx.Err() != nil {
			return
		}
		w.updateLive(func() {
			w.formatSettings.applyLookResults(gen, out)
		})
	}()
}

func (w *Workbench) saveFormatter(oldName, name string, entry settings.Formatter) {
	w.set.FormatFormatters, w.set.FormatDefault = applyFormatterSave(
		w.set.FormatFormatters, w.set.FormatDefault, oldName, name, entry,
	)
	w.commitSettings()
}

func (w *Workbench) deleteFormatter(name string) {
	next := maps.Clone(w.set.FormatFormatters)
	delete(next, name)
	w.set.FormatFormatters = next
	w.commitSettings()
}

func (w *Workbench) setFormatDefault(key, value string) {
	next := maps.Clone(w.set.FormatDefault)
	if value == "" {
		delete(next, key)
	} else {
		if next == nil {
			next = make(map[string]string)
		}
		next[key] = value
	}
	w.set.FormatDefault = next
	w.commitSettings()
}

func (w *Workbench) confirmDeleteFormatter(name string) {
	w.ask = &askRequest{
		title:   locales.FormatFormatterDeleteConfirm(name),
		confirm: locales.ActionDelete(),
		danger:  true,
		open:    true,
		do:      func() { w.deleteFormatter(name) },
	}
}

func (w *Workbench) formattersHeaderActions(c *ui.Context, p *theme.Palette) {
	textButton(c.Key("formatters-add-preset"), p, locales.FormatFormatterAddFromPreset(), buttonNormal).
		OnClick(w.openFormatPresetPicker)
	textButton(c.Key("formatters-add"), p, locales.FormatFormatterAdd(), buttonNormal).
		OnClick(func() { w.openFormatForm("") })
}

func (w *Workbench) formattersControl(c *ui.Context, p *theme.Palette) {
	names := slices.Sorted(maps.Keys(w.set.FormatFormatters))
	ui.Column(c).AlignItems(ui.Stretch).Background(p.InsetFill()).Border(theme.Hairline, p.Line).
		Radius(theme.RadiusM).Clip().Children(func() {
		if len(names) == 0 {
			ui.Row(c.Key("formatters-empty")).Padding(theme.Space16, theme.Space12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.FormatFormatterEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3)
			})
			return
		}
		for i, name := range names {
			if i > 0 {
				ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
			}
			w.formatterRow(c, p, name, w.set.FormatFormatters[name])
		}
	})
}

func (w *Workbench) formatterRow(c *ui.Context, p *theme.Palette, name string, f settings.Formatter) {
	key := "format-tool-" + name
	look := w.formatSettings.results[name]

	rowBox := ui.Row(c.Key(key + "-row")).AlignItems(ui.Stretch).Cursor(ui.CursorPointer)
	rowBox.Children(func() {
		rowBtn := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).Justify(ui.Start).Gap(theme.Space10).
			AlignItems(ui.Center).Padding(theme.Space8, theme.Space8, theme.Space8, theme.Space12).
			Clip().Role(ui.RoleButton).Label(locales.FormatFormatterEditRow(name)).Cursor(ui.CursorPointer)
		rowBtn.Children(func() {
			iconColor := p.Text2
			if f.Disabled {
				iconColor = p.Text3
			}
			ui.Icon(c, icons.Wrench).FontSize(theme.IconSize).TextColor(iconColor).Shrink(0)
			formatterRowSummary(c.Key("summary"), p, name, f)
			if look.checked {
				formatterLookStatusView(c, p, key, look)
			}
		})
		rowBtn.OnClick(func() { w.openFormatForm(name) })

		var moreBtn, sw ui.Element
		controls := ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(theme.Space6).
			Padding(0, theme.Space12, 0, 0)
		controls.Children(func() {
			moreBtn = IconButton{Icon: icons.More, Label: locales.ActionMore()}.Build(c.Key(key + "-more"))
			w.popupMenu(c, p, moreBtn, popupMenuOptions{
				ID:        w.settingsMenuID("format-tool:" + name),
				At:        ui.AnchorBottomEnd,
				Self:      ui.AnchorTopEnd,
				MarginTop: theme.Space4,
			}, func() []menuEntry {
				return []menuEntry{
					{
						Key:   key + "-edit",
						Icon:  icons.Edit,
						Label: locales.LspServerMenuEdit(),
						Do:    func() { w.openFormatForm(name) },
					},
					{Sep: true},
					{
						Key:    key + "-delete",
						Icon:   icons.Delete,
						Label:  locales.ActionDelete(),
						Danger: true,
						Do:     func() { w.confirmDeleteFormatter(name) },
					},
				}
			})
			enabled := !f.Disabled
			sw = ui.Switch(c.Key(key+"-enabled"), &enabled).
				Size(theme.SwitchSmallW, theme.SwitchSmallH).Radius(theme.RadiusFull).
				Label(locales.FormatFormatterEnable(name)).Cursor(ui.CursorPointer)
			sw.OnClick(func() {
				updated := f.Clone()
				updated.Disabled = !enabled
				w.saveFormatter(name, name, updated)
			})
		})

		if rowBox.Hovered() || controls.Hovered() || rowBtn.Hovered() || rowBtn.Pressed() ||
			moreBtn.Hovered() || moreBtn.Pressed() || sw.Hovered() || sw.Pressed() {
			rowBox.Background(p.Hover)
		}
	})
}

func formatterRowSummary(c *ui.Context, p *theme.Palette, name string, f settings.Formatter) {
	nameColor := p.Text
	if f.Disabled {
		nameColor = p.Text3
	}
	cmd := shellenv.JoinCommandLine(f.Command)
	scope, scopeTip := formatterScopeDisplay(f)
	ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Clip().Children(func() {
		ui.Text(c, name).FontSize(theme.FontUI).FontWeight(theme.WeightMedium).
			TextColor(nameColor).SingleLine().MinWidth(0)
		if cmd != "" {
			ui.Text(c, cmd).Font(theme.CodeFont).FontSize(theme.FontSmall).
				TextColor(p.Text3).SingleLine().MinWidth(0).Tooltip(cmd)
		}
		if scope != "" {
			t := ui.Text(c, scope).FontSize(theme.FontCaption).
				TextColor(p.Text3).SingleLine().MinWidth(0)
			if scopeTip != "" {
				t.Tooltip(scopeTip)
			}
		}
	})
}

func formatterScopeDisplay(f settings.Formatter) (summary, tooltip string) {
	var parts []string
	if len(f.Languages) > 0 {
		parts = append(parts, strings.Join(f.Languages, ", "))
	}
	if len(f.FileTypes) > 0 {
		parts = append(parts, strings.Join(f.FileTypes, " "))
	}
	if len(parts) == 0 {
		return locales.FormatFormatterScopeExplicitOnly(), ""
	}
	return strings.Join(parts, " · "), strings.Join(parts, "\n")
}

func formatterLookStatusView(c *ui.Context, p *theme.Palette, key string, look formatLookResult) {
	color := p.Added
	text := locales.FormatFormatterFound()
	tip := look.path
	if !look.found {
		color = p.Warning
		text = locales.FormatFormatterNotFound()
		tip = look.err
	}
	row := ui.Row(c.Key(key + "-status")).Shrink(0).AlignItems(ui.Center).Gap(theme.Space5)
	if tip != "" {
		row.Tooltip(tip)
	}
	row.Children(func() {
		ui.Box(c).Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).
			Background(color).Shrink(0)
		ui.Text(c, text).FontSize(theme.FontSmall).TextColor(color).SingleLine().Shrink(0)
	})
}

func (w *Workbench) formatDefaultControl(c *ui.Context, p *theme.Palette) {
	specs := w.lspSpecs()
	lspSupport := w.lspFormattingSupportFor(specs)
	rows := formatDefaultRows(specs, lspSupport, w.set.FormatFormatters, w.formatSettings.results, w.set.FormatDefault, w.formatSettings.addedKeys)

	ui.Column(c).AlignItems(ui.Stretch).Background(p.InsetFill()).Border(theme.Hairline, p.Line).
		Radius(theme.RadiusM).Clip().Children(func() {
		ui.Row(c.Key("format-default-header")).Background(p.InsetChrome()).
			BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).
			Padding(theme.Space6, theme.Space12).Gap(theme.Space12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.FormatDefaultColKey()).Width(theme.FormatDefaultKeyWidth).Shrink(0).
				FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).TextColor(p.Text3).SingleLine()
			ui.Text(c, locales.FormatDefaultColSources()).Grow(1).MinWidth(0).
				FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).TextColor(p.Text3).SingleLine()
			ui.Text(c, locales.FormatDefaultColDefault()).Width(theme.FormatDefaultSelectWidth).Shrink(0).
				FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).TextColor(p.Text3).SingleLine()
		})

		for i, row := range rows {
			if i > 0 {
				ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
			}
			w.formatDefaultRowView(c, p, row)
		}

		ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
		w.formatDefaultAddFileTypeFooter(c, p)
	})
}

func (w *Workbench) formatDefaultRowView(c *ui.Context, p *theme.Palette, row formatDefaultRow) {
	key := "format-default-row-" + row.Key
	ui.Column(c.Key(key)).AlignItems(ui.Stretch).Padding(theme.Space8, theme.Space12).Gap(theme.Space4).Children(func() {
		ui.Row(c).Gap(theme.Space12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(theme.FormatDefaultKeyWidth).Shrink(0).Gap(theme.Space1).Children(func() {
				if row.IsFileType {
					ui.Text(c, row.DisplayName).Font(theme.CodeFont).FontSize(theme.FontUI).
						FontWeight(theme.WeightMedium).TextColor(p.Text).SingleLine().Tooltip(row.Key)
				} else {
					ui.Text(c, row.DisplayName).FontSize(theme.FontUI).
						FontWeight(theme.WeightMedium).TextColor(p.Text).SingleLine()
					if row.DisplayName != row.Key {
						ui.Text(c, row.Key).Font(theme.CodeFont).FontSize(theme.FontCaption).
							TextColor(p.Text3).SingleLine()
					}
				}
			})

			w.formatDefaultSourcesColumn(c.Key("sources"), p, row)
			w.formatDefaultSelectControl(c.Key("select"), p, row)
		})

		if row.WarningKind != formatDefaultWarnNone {
			msg, color := formatDefaultWarningTextAndColor(p, row)
			ui.Text(c, msg).FontSize(theme.FontSmall).TextColor(color)
		}
		if row.ShowBothAutoHint {
			ui.Text(c, locales.FormatDefaultBothAutoHint()).FontSize(theme.FontCaption).TextColor(p.Text3)
		}
	})
}

func (w *Workbench) formatDefaultSourcesColumn(c *ui.Context, p *theme.Palette, row formatDefaultRow) {
	ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
		if !row.HasLSP && len(row.ExternalSources) == 0 {
			ui.Row(c).Wrap().Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.FormatDefaultNoSources()).FontSize(theme.FontSmall).TextColor(p.Text3)
				lspLinkButton(c.Key("add-tool"), p, locales.FormatDefaultAddToolLink(), nil).
					OnClick(func() { w.openFormatFormForKey(row.Key, row.IsFileType) })
			})
			return
		}
		if row.HasLSP {
			text, color := formatDefaultLSPSourceTextAndColor(p, row.LSPServer, row.LSPSupport)
			ui.Text(c, text).FontSize(theme.FontSmall).TextColor(color).SingleLine().MinWidth(0).Tooltip(text)
		}
		if len(row.ExternalSources) > 0 {
			ui.Row(c).Wrap().Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
				if row.HasLSP {
					ui.Text(c, locales.FormatDefaultToolsPrefix()).FontSize(theme.FontSmall).TextColor(p.Text3).Shrink(0)
				}
				for i, src := range row.ExternalSources {
					label := src.Name
					color := p.Text2
					if src.Missing {
						label = locales.FormatDefaultToolMissing(src.Name)
						color = p.Warning
					}
					if i < len(row.ExternalSources)-1 {
						label += locales.ListSeparator()
					}
					t := ui.Text(c, label).FontSize(theme.FontSmall).TextColor(color).SingleLine()
					if src.Missing && src.Err != "" {
						t.Tooltip(src.Err)
					}
				}
			})
		}
	})
}

func formatDefaultLSPSourceTextAndColor(p *theme.Palette, server string, support formatLSPSupport) (string, ui.Color) {
	switch support {
	case formatLSPSupported:
		return locales.FormatDefaultLSPSupported(server), p.Added
	case formatLSPUnsupported:
		return locales.FormatDefaultLSPUnsupported(server), p.Text3
	default:
		return locales.FormatDefaultLSPUnknown(server), p.Text2
	}
}

func formatDefaultWarningTextAndColor(p *theme.Palette, row formatDefaultRow) (string, ui.Color) {
	switch row.WarningKind {
	case formatDefaultWarnMissing:
		return locales.FormatDefaultWarnMissing(row.Configured), p.Deleted
	case formatDefaultWarnDisabled:
		return locales.FormatDefaultWarnDisabled(row.Configured), p.Warning
	case formatDefaultWarnNoLSP:
		return locales.FormatDefaultWarnNoLSP(), p.Warning
	case formatDefaultWarnLSPUnsupported:
		return locales.FormatDefaultWarnLSPUnsupported(row.LSPServer), p.Warning
	default:
		return "", p.Text3
	}
}

func (w *Workbench) formatDefaultSelectControl(c *ui.Context, p *theme.Palette, row formatDefaultRow) {
	display := formatDefaultTriggerText(row)
	textColor := p.Text
	if row.WarningKind == formatDefaultWarnMissing {
		textColor = p.Deleted
	} else if row.WarningKind != formatDefaultWarnNone {
		textColor = p.Warning
	}
	b := ui.ButtonBase(c).Width(theme.FormatDefaultSelectWidth).Shrink(0).Height(theme.ButtonHeight).
		Padding(0, theme.Space10).Gap(theme.Space6).Radius(theme.RadiusM).
		Background(p.Elev).Border(theme.Hairline, p.Line).
		Role(ui.RolePopUpButton).Label(locales.FormatDefaultSelectLabel(row.DisplayName)).
		Cursor(ui.CursorPointer)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover.Over(p.Elev))
	}
	b.Children(func() {
		ui.Text(c, display).FontSize(theme.FontUI).TextColor(textColor).Grow(1).MinWidth(0).SingleLine()
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
	})
	rowKey := row.Key
	w.popupMenu(c, p, b, popupMenuOptions{
		ID:        w.settingsMenuID("format-default:" + rowKey),
		At:        ui.AnchorBottomEnd,
		Self:      ui.AnchorTopEnd,
		MarginTop: theme.Space4,
		MinWidth:  theme.FormatDefaultSelectWidth,
		MaxWidth:  theme.MenuMaxWidth,
		MaxHeight: theme.MenuMaxHeight,
	}, func() []menuEntry {
		opts := formatDefaultOptions(row, w.set.FormatFormatters, w.formatSettings.results)
		entries := make([]menuEntry, 0, len(opts))
		for _, opt := range opts {
			if opt.Sep {
				entries = append(entries, menuEntry{Sep: true})
				continue
			}
			val := opt.Value
			entries = append(entries, menuEntry{
				Label:    opt.Label,
				Note:     opt.Note,
				Selected: opt.Selected,
				Checked:  opt.Selected,
				Do:       func() { w.setFormatDefault(rowKey, val) },
			})
		}
		return entries
	})
}

func (w *Workbench) formatDefaultAddFileTypeFooter(c *ui.Context, p *theme.Palette) {
	st := &w.formatSettings
	if !st.addingFileType {
		b := ui.ButtonBase(c.Key("format-default-add-row")).Height(theme.OmniRowHeight).
			Padding(0, theme.Space12).Gap(theme.Space6).Justify(ui.Start).AlignItems(ui.Center).
			Role(ui.RoleButton).Label(locales.FormatDefaultAddFileType()).Cursor(ui.CursorPointer)
		color := p.Text2
		if b.Hovered() || b.Pressed() {
			b.Background(p.Hover)
			color = p.Text
		}
		b.Children(func() {
			ui.Icon(c, icons.Add).FontSize(theme.IconSmall).TextColor(color).Shrink(0)
			ui.Text(c, locales.FormatDefaultAddFileType()).FontSize(theme.FontUI).TextColor(color).SingleLine()
		})
		b.OnClick(func() {
			st.addingFileType = true
			st.addFileTypeText = ""
			st.addFileTypeErr = ""
		})
		return
	}

	ui.Column(c.Key("format-default-add-editor")).Padding(theme.Space8, theme.Space12).Gap(theme.Space6).
		AlignItems(ui.Stretch).Children(func() {
		ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
			in := ui.TextInputBase(c.Key("format-default-add-input"), &st.addFileTypeText).
				Grow(1).MinWidth(0).Height(theme.ButtonHeight).Padding(0, theme.Space8).
				Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).
				Font(theme.CodeFont).FontSize(theme.FontUI).TextColor(p.Text).CaretColor(p.Accent).
				Placeholder(locales.FormatDefaultAddFileTypePlaceholder()).PlaceholderColor(p.Text3).
				Label(locales.FormatDefaultAddFileTypeInputLabel()).AutoFocus()
			if st.addFileTypeErr != "" {
				in.BorderColor(p.Deleted)
			}
			in.OnChange(func() { st.addFileTypeErr = "" })
			in.OnSubmit(w.submitAddFormatDefaultFileType)
			in.OnShortcut(0, ui.KeyEscape, w.cancelAddFormatDefaultFileType)

			textButton(c.Key("format-default-add-confirm"), p, locales.FormatFormatterAdd(), buttonPrimary).
				OnClick(w.submitAddFormatDefaultFileType)
			textButton(c.Key("format-default-add-cancel"), p, locales.ActionCancel(), buttonNormal).
				OnClick(w.cancelAddFormatDefaultFileType)
		})
		if st.addFileTypeErr != "" {
			ui.Text(c, st.addFileTypeErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
		}
	})
}

func (w *Workbench) submitAddFormatDefaultFileType() {
	st := &w.formatSettings
	key, ok := normalizeDefaultFileTypeKey(st.addFileTypeText)
	if !ok {
		st.addFileTypeErr = locales.FormatDefaultAddFileTypeInvalid()
		return
	}
	if !slices.Contains(st.addedKeys, key) {
		st.addedKeys = append(st.addedKeys, key)
	}
	st.addingFileType = false
	st.addFileTypeText = ""
	st.addFileTypeErr = ""
}

func (w *Workbench) cancelAddFormatDefaultFileType() {
	st := &w.formatSettings
	st.addingFileType = false
	st.addFileTypeText = ""
	st.addFileTypeErr = ""
}
