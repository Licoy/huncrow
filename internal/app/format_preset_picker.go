package app

import (
	"context"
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

type formatPresetPickerState struct {
	open      bool
	query     string
	lastQuery string
	input     ui.Handle
	list      ui.ListState
	sel       int
	presets   []format.Preset
	installed map[string]bool
	gen       uint64
	cancel    context.CancelFunc
}

type formatPresetRow struct {
	key       string
	preset    format.Preset
	added     bool
	installed bool
}

func (w *Workbench) openFormatPresetPicker() {
	w.closeFormatPresetPicker()
	presets := format.Presets()
	picker := &formatPresetPickerState{
		open:      true,
		presets:   presets,
		installed: make(map[string]bool),
		gen:       1,
	}
	w.formatSettings.presetPicker = picker

	if w.ctx == nil || (w.win == nil && w.updateFn == nil) {
		return
	}
	gen := picker.gen
	ctx, cancel := context.WithCancel(w.ctx)
	picker.cancel = cancel
	env := slices.Clone(w.lspEnvironment())
	isRemote := w.isRemote()
	var remoteRunner format.RemoteRunner
	if isRemote && w.remote.session != nil && w.remoteWorkspaceHandleID() != "" && w.trust.ctx != nil {
		remoteRunner = w.remote.session.FormatRunner(w.remoteWorkspaceHandleID())
	}
	workspace := ""
	if w.ws != nil {
		workspace = w.ws.Root()
	}
	lookupPresets := slices.Clone(presets)
	go func() {
		defer cancel()
		found := make(map[string]bool, len(lookupPresets))
		for _, preset := range lookupPresets {
			if ctx.Err() != nil {
				return
			}
			var err error
			if isRemote {
				if remoteRunner == nil {
					continue
				}
				_, err = format.LookRemote(ctx, remoteRunner, workspace, preset.Formatter)
			} else {
				_, err = format.Look(env, workspace, preset.Formatter)
			}
			if err == nil {
				found[preset.ID] = true
			}
		}
		if ctx.Err() != nil {
			return
		}
		w.updateLive(func() {
			if w.formatSettings.presetPicker == picker && picker.open && picker.gen == gen {
				picker.installed = found
			}
		})
	}()
}

func (w *Workbench) closeFormatPresetPicker() {
	picker := w.formatSettings.presetPicker
	if picker == nil {
		return
	}
	picker.open = false
	picker.gen++
	if picker.cancel != nil {
		picker.cancel()
		picker.cancel = nil
	}
	w.formatSettings.presetPicker = nil
}

func (w *Workbench) formatPresetPickerView(c *ui.Context, p *theme.Palette) {
	picker := w.formatSettings.presetPicker
	if picker == nil {
		return
	}
	rows := formatPresetRows(picker.presets, picker.query, w.set.FormatFormatters, picker.installed)
	if picker.query != picker.lastQuery {
		picker.lastQuery = picker.query
		picker.sel = 0
		picker.list.ScrollIntoView(0)
	} else if picker.sel < 0 || picker.sel >= len(rows) {
		picker.sel = 0
	}

	ui.DialogBase(c.Key("format-preset-picker"), &picker.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.SetupDialogWidth).MaxWidthPercent(theme.SetupDialogMaxWidthPercent).
			AlignItems(ui.Stretch).Background(p.Elev).Border(theme.Hairline, p.Line).
			Radius(theme.RadiusXL).Clip().Role(ui.RoleDialog).Label(locales.FormatPresetPickerTitle())
		panel.Children(func() {
			ui.Row(c).Height(theme.OmniInputHeight).Padding(0, theme.Space12).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Search).FontSize(theme.IconSize).TextColor(p.Text3).Shrink(0)
				in := ui.TextInputBase(c.Key("format-preset-search"), &picker.query).Bind(&picker.input).Grow(1).MinWidth(0).
					FontSize(theme.FontBody).TextColor(p.Text).
					Placeholder(locales.FormatPresetSearchPlaceholder()).PlaceholderColor(p.Text3).
					Label(locales.FormatPresetSearchPlaceholder()).AutoFocus()
				switch {
				case in.Shortcut(0, ui.KeyDown):
					if len(rows) > 0 {
						picker.sel = (picker.sel + 1) % len(rows)
						picker.list.ScrollIntoView(picker.sel)
					}
				case in.Shortcut(0, ui.KeyUp):
					if len(rows) > 0 {
						picker.sel = (picker.sel - 1 + len(rows)) % len(rows)
						picker.list.ScrollIntoView(picker.sel)
					}
				case in.Submitted():
					if picker.sel >= 0 && picker.sel < len(rows) {
						w.chooseFormatPreset(rows[picker.sel].preset)
					}
				case in.Shortcut(0, ui.KeyEscape):
					w.closeFormatPresetPicker()
				}
			})
			ui.Box(c).Height(theme.Hairline).Background(p.Line)
			if len(rows) == 0 {
				ui.Text(c, locales.FormatPresetNoMatch()).FontSize(theme.FontUI).TextColor(p.Text3).
					Padding(theme.Space16, theme.Space12)
				return
			}
			ui.List(c.Key("format-preset-list"), &picker.list, len(rows)).MaxHeight(theme.OmniListMax).
				ItemKey(func(i int) any { return rows[i].preset.ID }).
				Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
				KeepFocus().Label(locales.FormatPresetPickerTitle()).Rows(func(row ui.ListRow) {
				rc := row.Context
				idx := row.Index
				it := rows[idx]
				preset := it.preset
				selected := idx == picker.sel

				rowBox := ui.Row(rc.Key(it.key + "-row")).FillWidth().Height(theme.OmniRowHeight).
					AlignItems(ui.Center).Radius(theme.RadiusM)
				var mainBtn, linkBtn ui.Element
				rowBox.Children(func() {
					titleColor, iconColor := p.Text, p.Text3
					if selected {
						titleColor, iconColor = p.AccentText, p.AccentText
					}
					cmd := shellenv.JoinCommandLine(preset.Formatter.Command)
					mainBtn = ui.ButtonBase(rc.Key(it.key)).Grow(1).MinWidth(0).Height(theme.OmniRowHeight).
						Justify(ui.Start).AlignItems(ui.Center).
						Padding(0, theme.Space8, 0, theme.Space10).Gap(theme.Space8).Radius(theme.RadiusM).
						FontSize(theme.FontUI).TextColor(p.Text).FocusRing(false).KeepFocus().
						Cursor(ui.CursorPointer).Label(preset.Name)
					mainBtn.Children(func() {
						ui.Icon(rc, icons.Wrench).FontSize(theme.IconSmall).TextColor(iconColor).Shrink(0)
						ui.Text(rc, preset.Name).FontWeight(theme.WeightMedium).TextColor(titleColor).SingleLine().Shrink(0)
						if cmd != "" {
							ui.Text(rc, cmd).Font(theme.CodeFont).FontSize(theme.FontSmall).
								TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1).Tooltip(cmd)
						}
						ui.Spacer(rc)
						if it.installed {
							ui.Text(rc, locales.LspPresetInstalled()).FontSize(theme.FontSmall).TextColor(p.Added).SingleLine().Shrink(0)
						}
						if it.added {
							ui.Text(rc, locales.LspPresetAdded()).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
						}
					})
					mainBtn.OnClick(func() { w.chooseFormatPreset(preset) })

					if preset.Homepage != "" {
						url := preset.Homepage
						linkBtn = lspLinkButton(rc.Key(it.key+"-home"), p, locales.FormatPresetHomepage(), icons.ExternalLink).
							Label(locales.FormatPresetHomepageLabel(preset.Name)).Tooltip(url).KeepFocus().
							Margin(0, theme.Space6, 0, 0)
						linkBtn.OnClick(func() { w.services.OpenURL(url) })
					}
				})
				hovered := rowBox.Hovered() || mainBtn.Hovered() || mainBtn.Pressed() ||
					(linkBtn.Valid() && (linkBtn.Hovered() || linkBtn.Pressed()))
				switch {
				case selected && hovered:
					rowBox.Background(p.Hover.Over(p.Select))
				case selected:
					rowBox.Background(p.Select)
				case hovered:
					rowBox.Background(p.Hover)
				}
			})
		})
	})
	if !picker.open && w.formatSettings.presetPicker == picker {
		w.closeFormatPresetPicker()
	}
}

func (w *Workbench) chooseFormatPreset(preset format.Preset) {
	w.closeFormatPresetPicker()
	w.openFormatPresetForm(preset)
}

func formatPresetMatches(preset format.Preset, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	if strings.Contains(strings.ToLower(preset.ID), q) ||
		strings.Contains(strings.ToLower(preset.Name), q) ||
		strings.Contains(strings.ToLower(shellenv.JoinCommandLine(preset.Formatter.Command)), q) {
		return true
	}
	for _, lang := range preset.Formatter.Languages {
		if strings.Contains(strings.ToLower(lang), q) {
			return true
		}
	}
	for _, ft := range preset.Formatter.FileTypes {
		if strings.Contains(strings.ToLower(ft), q) {
			return true
		}
	}
	return false
}

func formatPresetAdded(preset format.Preset, user map[string]settings.Formatter) bool {
	_, exists := user[preset.ID]
	return exists
}

func formatPresetRows(presets []format.Preset, query string, user map[string]settings.Formatter, installed map[string]bool) []formatPresetRow {
	rows := make([]formatPresetRow, 0, len(presets))
	for _, preset := range presets {
		if !formatPresetMatches(preset, query) {
			continue
		}
		rows = append(rows, formatPresetRow{
			key:       "format-preset-" + preset.ID,
			preset:    preset,
			added:     formatPresetAdded(preset, user),
			installed: installed[preset.ID],
		})
	}
	return rows
}
