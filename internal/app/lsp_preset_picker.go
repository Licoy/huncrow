package app

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fileicons"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type lspPresetPickerState struct {
	open      bool
	query     string
	lastQuery string
	input     ui.Handle
	list      ui.ListState
	sel       int
	presets   []lsp.Preset
	installed map[string]bool
	gen       uint64
	cancel    context.CancelFunc
}

type lspPresetRow struct {
	key       string
	preset    *lsp.Preset
	added     bool
	installed bool
	custom    bool
}

func (w *Workbench) openLSPPresetPicker() {
	w.closeLSPPresetPicker()
	presets := lsp.Presets(w.goos)
	picker := &lspPresetPickerState{
		open:      true,
		presets:   presets,
		installed: make(map[string]bool),
		gen:       1,
	}
	rows := lspPresetRows(presets, "", w.set.LSPServers, nil)
	picker.sel = lspPresetFirstEnabled(rows)
	w.lsp.presetPicker = picker

	if w.ctx == nil {
		return
	}
	gen := picker.gen
	ctx, cancel := context.WithCancel(w.ctx)
	picker.cancel = cancel
	env := slices.Clone(w.lspEnvironment())
	lookupPresets := slices.Clone(presets)
	go func() {
		defer cancel()
		found := make(map[string]bool)
		for _, preset := range lookupPresets {
			if ctx.Err() != nil {
				return
			}
			if _, err := lsp.LookCommand(env, lsp.ServerSpec{Command: lspPresetLookupCommand(preset)}); err == nil {
				found[preset.ID] = true
			}
		}
		if ctx.Err() != nil {
			return
		}
		w.updateLive(func() {
			if w.lsp.presetPicker == picker && picker.open && picker.gen == gen {
				picker.installed = found
			}
		})
	}()
}

func (w *Workbench) closeLSPPresetPicker() {
	picker := w.lsp.presetPicker
	if picker == nil {
		return
	}
	picker.open = false
	picker.gen++
	if picker.cancel != nil {
		picker.cancel()
		picker.cancel = nil
	}
	w.lsp.presetPicker = nil
}

func (w *Workbench) lspPresetPickerView(c *ui.Context, p *theme.Palette) {
	picker := w.lsp.presetPicker
	if picker == nil {
		return
	}
	rows := lspPresetRows(picker.presets, picker.query, w.set.LSPServers, picker.installed)
	if picker.query != picker.lastQuery {
		picker.lastQuery = picker.query
		picker.sel = lspPresetFirstEnabled(rows)
		picker.list.ScrollIntoView(picker.sel)
	} else if picker.sel < 0 || picker.sel >= len(rows) || rows[picker.sel].added {
		picker.sel = lspPresetFirstEnabled(rows)
	}

	ui.DialogBase(c.Key("lsp-preset-picker"), &picker.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.OmniPanelWidth).MaxWidthPercent(theme.SetupDialogMaxWidthPercent).
			AlignItems(ui.Stretch).Background(p.Elev).Border(theme.Hairline, p.Line).
			Radius(theme.RadiusXL).Clip().Role(ui.RoleDialog).Label(locales.LspServerAdd())
		panel.Children(func() {
			ui.Row(c).Height(theme.OmniInputHeight).Padding(0, theme.Space12).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Search).FontSize(theme.IconSize).TextColor(p.Text3).Shrink(0)
				in := ui.TextInputBase(c.Key("lsp-preset-search"), &picker.query).Bind(&picker.input).Grow(1).MinWidth(0).
					FontSize(theme.FontBody).TextColor(p.Text).
					Placeholder(locales.LspPresetSearchPlaceholder()).PlaceholderColor(p.Text3).
					Label(locales.LspPresetSearchPlaceholder()).AutoFocus()
				switch {
				case in.Shortcut(0, ui.KeyDown):
					picker.sel = lspPresetMove(rows, picker.sel, 1)
					picker.list.ScrollIntoView(picker.sel)
				case in.Shortcut(0, ui.KeyUp):
					picker.sel = lspPresetMove(rows, picker.sel, -1)
					picker.list.ScrollIntoView(picker.sel)
				case in.Submitted():
					if picker.sel >= 0 && picker.sel < len(rows) && !rows[picker.sel].added {
						w.chooseLSPPresetRow(rows[picker.sel])
					}
				case in.Shortcut(0, ui.KeyEscape):
					w.closeLSPPresetPicker()
				}
			})
			ui.Box(c).Height(theme.Hairline).Background(p.Line)
			ui.List(c.Key("lsp-preset-list"), &picker.list, len(rows)).MaxHeight(theme.OmniListMax).
				ItemKey(func(i int) any { return strings.TrimPrefix(rows[i].key, "lsp-preset-") }).
				Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
				KeepFocus().Label(locales.LspServerAdd()).Rows(func(row ui.ListRow) {
				rc := row.Context
				idx := row.Index
				it := rows[idx]
				label := locales.LspPresetCustom()
				if it.preset != nil {
					label = it.preset.Language + " " + it.preset.Name
				}
				b := ui.ButtonBase(rc.Key(it.key)).FillWidth().Height(theme.OmniRowHeight).
					Justify(ui.Start).AlignItems(ui.Center).
					Padding(0, theme.Space10).Gap(theme.Space8).Radius(theme.RadiusM).
					FontSize(theme.FontUI).TextColor(p.Text).FocusRing(false).KeepFocus().
					Disabled(it.added).Label(label)
				if it.added {
					b.Cursor(ui.CursorDefault)
				} else {
					b.Cursor(ui.CursorPointer)
				}
				if b.Hovered() && !it.added {
					b.Background(p.Hover)
				}
				titleColor, iconColor := p.Text, p.Text3
				if it.added {
					titleColor = p.Text3
				} else if idx == picker.sel {
					b.Background(p.Select)
					titleColor, iconColor = p.AccentText, p.AccentText
				}
				b.Children(func() {
					if it.custom {
						ui.Icon(rc, icons.Add).FontSize(theme.IconSize).TextColor(iconColor).Shrink(0)
						ui.Text(rc, locales.LspPresetCustom()).TextColor(titleColor).SingleLine().MinWidth(0)
						return
					}
					preset := *it.preset
					ui.Image(rc, lspFileTypesIcon(preset.FileTypes)).Size(theme.FileIconSize, theme.FileIconSize).Shrink(0)
					ui.Text(rc, preset.Language).TextColor(titleColor).SingleLine().Shrink(0)
					ui.Text(rc, lspPresetSubtitle(preset)).Font(theme.CodeFont).FontSize(theme.FontSmall).
						TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
					ui.Spacer(rc)
					if it.added {
						ui.Text(rc, locales.LspPresetAdded()).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
					} else if it.installed {
						ui.Text(rc, locales.LspPresetInstalled()).FontSize(theme.FontSmall).TextColor(p.Added).SingleLine().Shrink(0)
					}
				})
				if !it.added {
					b.OnClick(func() { w.chooseLSPPresetRow(it) })
				}
			})
		})
	})
	if !picker.open && w.lsp.presetPicker == picker {
		w.closeLSPPresetPicker()
	}
}

func (w *Workbench) chooseLSPPresetRow(row lspPresetRow) {
	w.closeLSPPresetPicker()
	if row.custom || row.preset == nil {
		w.openLSPServerForm("")
		return
	}
	w.openLSPPresetForm(*row.preset)
}

func lspPresetMatches(preset lsp.Preset, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	if strings.Contains(strings.ToLower(preset.Language), q) ||
		strings.Contains(strings.ToLower(preset.Name), q) ||
		strings.Contains(strings.ToLower(preset.ID), q) {
		return true
	}
	for _, lang := range preset.Languages {
		if strings.Contains(strings.ToLower(lang), q) {
			return true
		}
	}
	for ft := range preset.FileTypes {
		if strings.Contains(strings.ToLower(ft), q) {
			return true
		}
	}
	return false
}

func lspPresetAdded(preset lsp.Preset, user map[string]settings.LSPServer) bool {
	_, exists := user[preset.Name]
	return exists
}

func lspPresetRows(presets []lsp.Preset, query string, user map[string]settings.LSPServer, installed map[string]bool) []lspPresetRow {
	rows := make([]lspPresetRow, 0, len(presets)+1)
	for i := range presets {
		if !lspPresetMatches(presets[i], query) {
			continue
		}
		p := presets[i]
		rows = append(rows, lspPresetRow{
			key:       "lsp-preset-" + p.ID,
			preset:    &p,
			added:     lspPresetAdded(p, user),
			installed: installed[p.ID],
		})
	}
	rows = append(rows, lspPresetRow{key: "lsp-preset-custom", custom: true})
	return rows
}

func lspPresetFirstEnabled(rows []lspPresetRow) int {
	for i, r := range rows {
		if !r.added {
			return i
		}
	}
	return 0
}

func lspPresetMove(rows []lspPresetRow, sel, step int) int {
	n := len(rows)
	if n == 0 {
		return 0
	}
	for i := 1; i <= n; i++ {
		next := ((sel+step*i)%n + n) % n
		if !rows[next].added {
			return next
		}
	}
	return sel
}

func lspPresetLookupCommand(preset lsp.Preset) []string {
	if len(preset.ProbeCommand) != 0 {
		return preset.ProbeCommand
	}
	return preset.Command
}

func lspPresetSubtitle(preset lsp.Preset) string {
	cmd := shellenv.JoinCommandLine(preset.Command)
	if cmd == "" || cmd == preset.Name {
		return preset.Name
	}
	return preset.Name + " · " + cmd
}

func lspFileTypesIcon(fileTypes map[string]string) *ui.SVG {
	keys := slices.Sorted(maps.Keys(fileTypes))
	for _, k := range keys {
		if strings.HasPrefix(k, ".") {
			return fileicons.Lookup("x"+k, false, false)
		}
	}
	if len(keys) > 0 {
		return fileicons.Lookup(keys[0], false, false)
	}
	return fileicons.Lookup("", false, false)
}
