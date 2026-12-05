package app

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const doubleShiftActionMenuID = "settings-double-shift-action"

var doubleShiftSuggestedActions = []string{
	"omnibar.files",
	"omnibar.commands",
	"omnibar.symbols",
	"view.search",
	actionProjectOpenRecent,
	"terminal.toggle",
	"view.ai",
}

func (w *Workbench) currentDoubleShiftInfo() keymap.DoubleShiftInfo {
	preset := normalizedKeymapPreset(w.set.WorkbenchKeymap)
	return w.keys.DoubleShiftInfo(preset, w.goos)
}

func (w *Workbench) supportsDoubleShiftPickerAction(action string) bool {
	if !w.supportsAction(action) {
		return false
	}
	switch action {
	case "git.submitPush", "ai.send", "ai.newline", "ai.cancel":
		return false
	default:
		return true
	}
}

func (w *Workbench) doubleShiftSelectableActions() (suggested, rest []string) {
	all := keymap.Actions()
	seen := make(map[string]bool, len(doubleShiftSuggestedActions))
	for _, a := range doubleShiftSuggestedActions {
		if w.supportsDoubleShiftPickerAction(a) && slices.Contains(all, a) && !seen[a] {
			seen[a] = true
			suggested = append(suggested, a)
		}
	}
	for _, a := range all {
		if !seen[a] && w.supportsDoubleShiftPickerAction(a) {
			rest = append(rest, a)
		}
	}
	return suggested, rest
}

func doubleShiftTriggerText(info keymap.DoubleShiftInfo) string {
	if !info.Enabled {
		return locales.DoubleShiftDisabled()
	}
	if info.Scoped {
		if len(info.Bindings) == 1 {
			if when := strings.TrimSpace(info.Bindings[0].When); when != "" {
				return locales.DoubleShiftScopedAction(actionName(info.Bindings[0].Action), when)
			}
		}
		return locales.DoubleShiftCustomRules(len(info.Bindings))
	}
	return actionName(info.Action)
}

func doubleShiftTriggerTooltip(info keymap.DoubleShiftInfo) string {
	if !info.Enabled {
		return locales.DoubleShiftDisabled()
	}
	if !info.Scoped {
		return actionName(info.Action)
	}
	parts := make([]string, 0, len(info.Bindings))
	for _, b := range info.Bindings {
		if when := strings.TrimSpace(b.When); when != "" {
			parts = append(parts, locales.DoubleShiftScopedAction(actionName(b.Action), when))
		} else {
			parts = append(parts, actionName(b.Action))
		}
	}
	return strings.Join(parts, locales.ListSeparator())
}

func (w *Workbench) doubleShiftMenuEntries(info keymap.DoubleShiftInfo) []menuEntry {
	preset := normalizedKeymapPreset(w.set.WorkbenchKeymap)
	defaultAction := keymap.DefaultDoubleShiftAction(preset, w.goos)
	makeEntry := func(action string) menuEntry {
		a := action
		selected := info.Enabled && !info.Scoped && info.Action == a
		inlineNote := ""
		if a == defaultAction {
			inlineNote = locales.KeySourceDefault()
		}
		return menuEntry{
			Key:        "ds-action-" + a,
			Label:      actionName(a),
			InlineNote: inlineNote,
			Note:       a,
			Selected:   selected,
			Checked:    selected,
			Do:         func() { w.applyDoubleShiftAction(a) },
		}
	}

	suggested, rest := w.doubleShiftSelectableActions()
	entries := []menuEntry{
		{Search: &w.page.doubleShiftSearch, Label: locales.DoubleShiftSearchPlaceholder()},
	}
	if len(suggested) > 0 {
		entries = append(entries, menuEntry{
			Key:    "ds-group-suggested",
			Header: true,
			Label:  locales.DoubleShiftGroupSuggested(),
		})
		for _, a := range suggested {
			entries = append(entries, makeEntry(a))
		}
	}
	if len(rest) > 0 {
		if len(suggested) > 0 {
			entries = append(entries, menuEntry{Sep: true})
		}
		entries = append(entries, menuEntry{
			Key:    "ds-group-all",
			Header: true,
			Label:  locales.DoubleShiftGroupAll(),
		})
		for _, a := range rest {
			entries = append(entries, makeEntry(a))
		}
	}
	return entries
}

func (w *Workbench) toggleDoubleShift(enable bool, info keymap.DoubleShiftInfo) {
	if !enable {
		if !info.Scoped && info.Action != "" {
			w.page.doubleShiftLastAction = info.Action
		}
		w.applyDoubleShiftAction("")
		return
	}
	target := w.page.doubleShiftLastAction
	if target == "" || !w.supportsAction(target) {
		target = keymap.DefaultDoubleShiftAction(normalizedKeymapPreset(w.set.WorkbenchKeymap), w.goos)
	}
	if target == "" {
		target = "omnibar.files"
	}
	w.applyDoubleShiftAction(target)
}

func (w *Workbench) resetDoubleShift() {
	target := keymap.DefaultDoubleShiftAction(normalizedKeymapPreset(w.set.WorkbenchKeymap), w.goos)
	w.applyDoubleShiftAction(target)
}

func (w *Workbench) applyDoubleShiftAction(action string) {
	if !w.canRunKeymapProfileIO() || w.keymapProfiles.busy {
		return
	}
	info := w.currentDoubleShiftInfo()
	if action == "" && !info.Enabled {
		return
	}
	if action != "" && !info.Scoped && info.Enabled && info.Action == action {
		return
	}
	if action != "" {
		w.page.doubleShiftLastAction = action
	}
	w.keymapProfiles.busy = true
	w.keymapProfiles.opGen++
	opGen := w.keymapProfiles.opGen
	kbPath := w.keybindingsPath()
	goos := w.goos
	preset := normalizedKeymapPreset(w.set.WorkbenchKeymap)
	go func() {
		err := keymap.SetDoubleShift(kbPath, goos, preset, action)
		w.update(func() {
			if opGen != w.keymapProfiles.opGen || w.shutDown {
				return
			}
			w.keymapProfiles.busy = false
			if err != nil {
				w.toast(locales.DoubleShiftSaveFailed(err.Error()))
				return
			}
			w.watchSettings()
			w.rebuildKeymap()
			w.loadKeymapProfiles()
		})
	}()
}

func (w *Workbench) doubleShiftSettingMatches(matches func(...string) bool) bool {
	info := w.currentDoubleShiftInfo()
	candidates := []string{
		categoryName(catKeys),
		locales.DoubleShiftTitle(),
		locales.DoubleShiftHint(),
		keymap.DoubleShiftKeys,
		keymap.Format(keymap.DoubleShiftChord(), w.goos),
		"double shift",
		"double-shift",
		doubleShiftTriggerText(info),
	}
	for _, b := range info.Bindings {
		candidates = append(candidates, b.Action, actionName(b.Action))
	}
	return matches(candidates...)
}

func (w *Workbench) doubleShiftSection(c *ui.Context, p *theme.Palette) {
	disabled := w.opts.UserData == "" || w.keymapProfiles.busy
	info := w.currentDoubleShiftInfo()
	actionDisabled := disabled || !info.Enabled
	triggerText := doubleShiftTriggerText(info)
	triggerTooltip := doubleShiftTriggerTooltip(info)
	menuID := w.settingsMenuID(doubleShiftActionMenuID)
	if actionDisabled && !w.menu.ctx && w.menu.id == menuID {
		w.closePopupMenu()
	}

	ui.Column(c).Padding(theme.Space12, 0).Gap(theme.Space8).AlignItems(ui.Stretch).
		BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
		ui.Row(c).Gap(theme.Space16).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space3).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
					ui.Text(c, locales.DoubleShiftTitle()).FontSize(theme.FontBody).
						FontWeight(theme.WeightSemibold).TextColor(p.Text)
					kbd(c, p, keymap.Format(keymap.DoubleShiftChord(), w.goos))
				})
				ui.Text(c, locales.DoubleShiftHint()).FontSize(theme.FontSmall).TextColor(p.Text2)
				if info.Scoped {
					ui.Text(c, locales.DoubleShiftScopedHint(len(info.Bindings))).
						FontSize(theme.FontSmall).TextColor(p.Warning)
				}
			})
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
				enabled := info.Enabled
				sw := setButtonDisabled(ui.Switch(c.Key("enabled"), &enabled).
					Label(locales.DoubleShiftToggleLabel()), disabled)
				sw.OnClick(func() { w.toggleDoubleShift(enabled, info) })

				trigger := ui.ButtonBase(c.Key("action-trigger")).
					Width(theme.SettingControl).Height(theme.ButtonHeight).
					Padding(0, theme.Space10).Gap(theme.Space6).
					Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).
					Label(locales.DoubleShiftActionLabel()).Tooltip(triggerTooltip)
				setButtonDisabled(trigger, actionDisabled)
				if !actionDisabled && (trigger.Hovered() || trigger.Pressed()) {
					trigger.Background(p.Hover.Over(p.Elev))
				}
				triggerColor := p.Text
				if actionDisabled {
					triggerColor = p.Text3
				}
				trigger.Children(func() {
					ui.Text(c, triggerText).FontSize(theme.FontUI).TextColor(triggerColor).
						Grow(1).MinWidth(0).SingleLine()
					ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
				})
				w.popupMenu(c, p, trigger, popupMenuOptions{
					ID:        menuID,
					At:        ui.AnchorBottomEnd,
					Self:      ui.AnchorTopEnd,
					MarginTop: theme.Space4,
					MinWidth:  theme.FontPickerWidth,
					MaxWidth:  theme.MenuMaxWidth,
					MaxHeight: theme.MenuMaxHeight,
					OnClose:   func() { w.page.doubleShiftSearch = "" },
				}, func() []menuEntry {
					return w.doubleShiftMenuEntries(w.currentDoubleShiftInfo())
				})

				IconButton{
					Icon:     icons.Discard,
					Label:    locales.DoubleShiftReset(),
					Disabled: disabled || !info.Custom,
				}.Build(c.Key("reset")).OnClick(w.resetDoubleShift)
			})
		})
	})
}
