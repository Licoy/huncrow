package app

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	keymapProfilesDir       = "keymaps"
	keymapBackupTimeLayout  = "2006-01-02 15:04:05"
	keymapSavedTimeLayout   = "2006-01-02 15:04"
	keymapProfileMaxRunes   = 64
	keymapPresetMenuID      = "settings-keymap-preset"
	keymapSaveFormDialogID  = "keymap-profile-save"
	keymapRenameFormID      = "keymap-profile-rename"
	keymapProfileSepDotText = "·"
)

// keymapProfilesState holds the loaded custom shortcut presets, the current
// user keybindings snapshot, and async job counters for Settings > Keyboard
// Shortcuts. It is mutated only on the UI thread.
type keymapProfilesState struct {
	loadGen       uint64
	opGen         uint64
	loaded        bool
	loading       bool
	busy          bool
	corruptWarned bool
	profiles      []keymap.Profile
	user          []keymap.Binding
	current       keymap.Current
}

type keymapProfileFormState struct {
	name     string
	lastName string
}

func (w *Workbench) keymapProfileStore() *keymap.Profiles {
	if w.opts.UserData == "" {
		return nil
	}
	return &keymap.Profiles{Dir: filepath.Join(w.opts.UserData, keymapProfilesDir)}
}

func normalizedKeymapPreset(raw string) keymap.Preset {
	p := keymap.Preset(raw)
	if slices.Contains(keymap.Presets(), p) {
		return p
	}
	return keymap.PresetVSCode
}

func keymapPresetLabel(p keymap.Preset) string {
	return enumLabel("workbench.keymap", string(normalizedKeymapPreset(string(p))))
}

func keymapProfileByID(profiles []keymap.Profile, id string) (keymap.Profile, bool) {
	if id == "" {
		return keymap.Profile{}, false
	}
	for _, prof := range profiles {
		if prof.ID == id {
			return prof, true
		}
	}
	return keymap.Profile{}, false
}

func keymapProfileTriggerText(cur keymap.Current, profiles []keymap.Profile) string {
	baseLabel := keymapPresetLabel(cur.Base)
	if cur.Count == 0 {
		return baseLabel
	}
	if prof, ok := keymapProfileByID(profiles, cur.ProfileID); ok {
		return prof.Name
	}
	return locales.KeymapProfileModified(baseLabel, cur.Count)
}

func keymapProfileStatusText(cur keymap.Current, profiles []keymap.Profile) string {
	baseLabel := keymapPresetLabel(cur.Base)
	if cur.Count == 0 {
		return locales.KeymapProfileStatusBuiltin(baseLabel)
	}
	if prof, ok := keymapProfileByID(profiles, cur.ProfileID); ok {
		return locales.KeymapProfileStatusCustom(prof.Name, keymapPresetLabel(prof.Base))
	}
	return locales.KeymapProfileStatusModified(baseLabel, cur.Count)
}

// uniqueKeymapProfileName returns base if unused among existing profiles
// (case-insensitively), or appends " 2", " 3", ... until an unused name is found.
func uniqueKeymapProfileName(base string, existing []keymap.Profile) string {
	base = strings.TrimSpace(base)
	inUse := func(candidate string) bool {
		for _, prof := range existing {
			if strings.EqualFold(strings.TrimSpace(prof.Name), candidate) {
				return true
			}
		}
		return false
	}
	if !inUse(base) {
		return base
	}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf(" %d", n)
		prefix := trimRunes(base, max(keymapProfileMaxRunes-utf8.RuneCountInString(suffix), 0))
		candidate := strings.TrimSpace(prefix) + suffix
		if !inUse(candidate) {
			return candidate
		}
	}
}

func trimRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:i]
		}
		n++
	}
	return s
}

func formatKeymapBackupNameAt(now time.Time) string {
	return locales.KeymapProfileAutoBackupName(now.Format(keymapBackupTimeLayout))
}

func formatKeymapSavedTime(saved time.Time) string {
	if saved.IsZero() {
		return ""
	}
	return saved.Local().Format(keymapSavedTimeLayout)
}

func countJoinedProfileErrors(err error) int {
	if err == nil {
		return 0
	}
	type multiUnwrap interface{ Unwrap() []error }
	if _, ok := err.(multiUnwrap); !ok {
		return 0
	}
	return countErrorLeaves(err)
}

func countErrorLeaves(err error) int {
	if err == nil {
		return 0
	}
	type multiUnwrap interface{ Unwrap() []error }
	if multi, ok := err.(multiUnwrap); ok {
		total := 0
		for _, sub := range multi.Unwrap() {
			total += countErrorLeaves(sub)
		}
		return total
	}
	return 1
}

func keymapProfileFormError(err error) string {
	switch {
	case errors.Is(err, keymap.ErrProfileName):
		return locales.KeymapProfileErrName()
	case errors.Is(err, keymap.ErrProfileDuplicate):
		return locales.KeymapProfileErrDuplicate()
	default:
		return ""
	}
}

func keymapProfileApplyToast(name string, backup *keymap.Profile) string {
	if backup != nil && backup.Name != "" {
		return locales.KeymapProfileAppliedWithBackup(name, backup.Name)
	}
	return locales.KeymapProfileApplied(name)
}

func (w *Workbench) currentKeymapProfileState() keymap.Current {
	if !w.keymapProfiles.loaded {
		return keymap.Current{Base: normalizedKeymapPreset(w.set.WorkbenchKeymap)}
	}
	return w.keymapProfiles.current
}

func (w *Workbench) recomputeKeymapProfileState() {
	w.keymapProfiles.current = keymap.CurrentState(
		normalizedKeymapPreset(w.set.WorkbenchKeymap),
		w.keymapProfiles.user,
		w.keymapProfiles.profiles,
		w.goos,
	)
}

func (w *Workbench) canRunKeymapProfileIO() bool {
	return w.opts.UserData != "" && !w.shutDown && (w.win != nil || w.updateFn != nil)
}

func (w *Workbench) ensureKeymapProfilesLoaded() {
	if w.keymapProfiles.loaded || w.keymapProfiles.loading {
		return
	}
	w.loadKeymapProfiles()
}

func (w *Workbench) loadKeymapProfiles() {
	if !w.canRunKeymapProfileIO() {
		return
	}
	w.keymapProfiles.loadGen++
	gen := w.keymapProfiles.loadGen
	w.keymapProfiles.loading = true
	store := w.keymapProfileStore()
	kbPath := w.keybindingsPath()
	go func() {
		profiles, listErr := store.List()
		user, userErr := keymap.LoadUser(kbPath)
		w.update(func() {
			if gen != w.keymapProfiles.loadGen || w.shutDown {
				return
			}
			w.keymapProfiles.loading = false
			w.keymapProfiles.loaded = true
			if listErr != nil {
				if badCount := countJoinedProfileErrors(listErr); badCount > 0 {
					w.keymapProfiles.profiles = profiles
					if !w.keymapProfiles.corruptWarned {
						w.keymapProfiles.corruptWarned = true
						w.toast(locales.KeymapProfileCorruptFiles(badCount))
					}
				} else {
					w.toast(locales.KeymapProfileOpFailed(listErr.Error()))
				}
			} else {
				w.keymapProfiles.profiles = profiles
				w.keymapProfiles.corruptWarned = false
			}
			if userErr == nil {
				w.keymapProfiles.user = user
			} else {
				w.keymapProfiles.user = nil
			}
			w.recomputeKeymapProfileState()
		})
	}()
}

// reloadKeybindings refreshes the active keymap and custom profile state after
// keybindings.json changes externally.
func (w *Workbench) reloadKeybindings() {
	if w.vscode.running || w.keymapProfiles.busy {
		return
	}
	w.rebuildKeymap()
	w.loadKeymapProfiles()
}

func (w *Workbench) applyKeymapBasePreset(base keymap.Preset) {
	changed := w.set.WorkbenchKeymap != string(base)
	w.set.WorkbenchKeymap = string(base)
	w.commitSettings()
	if !changed {
		w.rebuildKeymap()
	}
}

func (w *Workbench) selectBuiltinKeymapPreset(target keymap.Preset) {
	if w.opts.UserData == "" || w.keymapProfiles.busy {
		return
	}
	cur := w.currentKeymapProfileState()
	if cur.Count == 0 && cur.Base == target {
		return
	}
	if cur.Count == 0 {
		w.set.WorkbenchKeymap = string(target)
		w.commitSettings()
		w.loadKeymapProfiles()
		return
	}
	w.ask = &askRequest{
		title:   locales.KeymapProfileSwitchBuiltinTitle(keymapPresetLabel(target)),
		body:    locales.KeymapProfileSwitchBuiltinBody(cur.Count),
		alt:     locales.KeymapProfileKeepCustom(),
		altDo:   func() { w.keepCustomAndSetKeymapBase(target) },
		confirm: locales.KeymapProfileRestoreDefaults(),
		danger:  true,
		open:    true,
		do:      func() { w.resetKeymapToBuiltin(target) },
	}
}

func (w *Workbench) keepCustomAndSetKeymapBase(target keymap.Preset) {
	if w.opts.UserData == "" || w.keymapProfiles.busy {
		return
	}
	w.set.WorkbenchKeymap = string(target)
	w.commitSettings()
	w.loadKeymapProfiles()
}

func (w *Workbench) resetKeymapToBuiltin(target keymap.Preset) {
	if !w.canRunKeymapProfileIO() || w.keymapProfiles.busy {
		return
	}
	w.keymapProfiles.busy = true
	w.keymapProfiles.opGen++
	opGen := w.keymapProfiles.opGen
	store := w.keymapProfileStore()
	kbPath := w.keybindingsPath()
	currentBase := normalizedKeymapPreset(w.set.WorkbenchKeymap)
	backupBase := formatKeymapBackupNameAt(time.Now().Local())
	go func() {
		existing, _ := store.List()
		backupName := uniqueKeymapProfileName(backupBase, existing)
		backup, err := store.ResetToBuiltin(kbPath, currentBase, backupName)
		w.update(func() {
			if opGen != w.keymapProfiles.opGen || w.shutDown {
				return
			}
			w.keymapProfiles.busy = false
			if err != nil {
				w.toast(locales.KeymapProfileOpFailed(err.Error()))
				if backup != nil {
					w.loadKeymapProfiles()
				}
				return
			}
			w.watchSettings()
			w.applyKeymapBasePreset(target)
			w.toast(keymapProfileApplyToast(keymapPresetLabel(target), backup))
			w.loadKeymapProfiles()
		})
	}()
}

func (w *Workbench) applyKeymapProfile(prof keymap.Profile) {
	if !w.canRunKeymapProfileIO() || w.keymapProfiles.busy {
		return
	}
	cur := w.currentKeymapProfileState()
	if cur.ProfileID == prof.ID {
		return
	}
	w.keymapProfiles.busy = true
	w.keymapProfiles.opGen++
	opGen := w.keymapProfiles.opGen
	store := w.keymapProfileStore()
	kbPath := w.keybindingsPath()
	currentBase := normalizedKeymapPreset(w.set.WorkbenchKeymap)
	backupBase := formatKeymapBackupNameAt(time.Now().Local())
	target := prof
	target.Bindings = slices.Clone(prof.Bindings)
	go func() {
		existing, _ := store.List()
		backupName := uniqueKeymapProfileName(backupBase, existing)
		backup, err := store.ApplyProfile(kbPath, target, currentBase, backupName)
		w.update(func() {
			if opGen != w.keymapProfiles.opGen || w.shutDown {
				return
			}
			w.keymapProfiles.busy = false
			if err != nil {
				w.toast(locales.KeymapProfileOpFailed(err.Error()))
				if backup != nil {
					w.loadKeymapProfiles()
				}
				return
			}
			w.watchSettings()
			w.applyKeymapBasePreset(target.Base)
			w.toast(keymapProfileApplyToast(target.Name, backup))
			w.loadKeymapProfiles()
		})
	}()
}

func (w *Workbench) openSaveKeymapProfileForm() {
	w.openKeymapProfileNameForm(nil)
}

func (w *Workbench) openRenameKeymapProfileForm(prof keymap.Profile) {
	cp := prof
	w.openKeymapProfileNameForm(&cp)
}

func (w *Workbench) openKeymapProfileNameForm(existing *keymap.Profile) {
	if w.opts.UserData == "" || w.keymapProfiles.busy {
		return
	}
	id := keymapSaveFormDialogID
	title := locales.KeymapProfileSaveNew()
	primary := locales.ActionSave()
	initial := uniqueKeymapProfileName(locales.KeymapProfileDefaultName(), w.keymapProfiles.profiles)
	if existing != nil {
		id = keymapRenameFormID
		title = locales.KeymapProfileRenameTitle()
		primary = locales.KeymapProfileRename()
		initial = existing.Name
	}
	state := &keymapProfileFormState{name: initial, lastName: initial}
	d := &formDialog{
		id:      id,
		title:   title,
		primary: primary,
	}
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		d.field(c, p, "name", locales.KeymapProfileNameLabel(), &state.name, true, locales.KeymapProfileDefaultName())
		if state.name != state.lastName {
			state.lastName = state.name
			d.err = ""
		}
	}
	d.submit = func() {
		if !w.canRunKeymapProfileIO() || w.keymapProfiles.busy {
			return
		}
		d.err = ""
		d.running = true
		d.generation++
		seq := d.generation
		w.keymapProfiles.busy = true
		w.keymapProfiles.opGen++
		opGen := w.keymapProfiles.opGen
		store := w.keymapProfileStore()
		kbPath := w.keybindingsPath()
		base := normalizedKeymapPreset(w.set.WorkbenchKeymap)
		name := state.name
		go func() {
			var (
				saved keymap.Profile
				err   error
			)
			if existing == nil {
				var user []keymap.Binding
				user, err = keymap.LoadUser(kbPath)
				if err == nil {
					saved, err = store.Save(name, base, user)
				}
			} else {
				saved, err = store.Rename(existing.ID, name)
			}
			w.update(func() {
				if opGen != w.keymapProfiles.opGen || w.shutDown {
					return
				}
				w.keymapProfiles.busy = false
				activeForm := w.form == d && d.generation == seq
				if activeForm {
					d.running = false
				}
				if err != nil {
					if msg := keymapProfileFormError(err); msg != "" {
						if activeForm {
							d.err = msg
						}
						return
					}
					if activeForm {
						w.form = nil
					}
					w.toast(locales.KeymapProfileOpFailed(err.Error()))
					return
				}
				if activeForm {
					w.form = nil
				}
				w.watchSettings()
				if existing == nil {
					w.toast(locales.KeymapProfileSaved(saved.Name))
				} else {
					w.toast(locales.KeymapProfileRenamed(saved.Name))
				}
				w.loadKeymapProfiles()
			})
		}()
	}
	w.showForm(d)
}

func (w *Workbench) confirmDeleteKeymapProfile(prof keymap.Profile) {
	if w.opts.UserData == "" || w.keymapProfiles.busy {
		return
	}
	w.ask = &askRequest{
		title:   locales.KeymapProfileDeleteTitle(prof.Name),
		body:    locales.KeymapProfileDeleteBody(),
		confirm: locales.ActionDelete(),
		danger:  true,
		open:    true,
		do:      func() { w.deleteKeymapProfile(prof) },
	}
}

func (w *Workbench) deleteKeymapProfile(prof keymap.Profile) {
	if !w.canRunKeymapProfileIO() || w.keymapProfiles.busy {
		return
	}
	w.keymapProfiles.busy = true
	w.keymapProfiles.opGen++
	opGen := w.keymapProfiles.opGen
	store := w.keymapProfileStore()
	go func() {
		err := store.Delete(prof.ID)
		w.update(func() {
			if opGen != w.keymapProfiles.opGen || w.shutDown {
				return
			}
			w.keymapProfiles.busy = false
			if err != nil {
				w.toast(locales.KeymapProfileOpFailed(err.Error()))
				return
			}
			w.toast(locales.KeymapProfileDeleted(prof.Name))
			w.loadKeymapProfiles()
		})
	}()
}

func (w *Workbench) keymapProfilesMatch(matches func(...string) bool) bool {
	cur := w.currentKeymapProfileState()
	profiles := w.keymapProfiles.profiles
	if matches(
		categoryName(catKeys),
		locales.KeymapProfileTitle(),
		locales.KeymapProfileSaveNew(),
		locales.KeymapProfileGroupBuiltin(),
		locales.KeymapProfileGroupCustom(),
		keymapPresetLabel(keymap.PresetVSCode),
		keymapPresetLabel(keymap.PresetJetBrains),
		keymapProfileTriggerText(cur, profiles),
		keymapProfileStatusText(cur, profiles),
	) {
		return true
	}
	for _, prof := range profiles {
		if matches(prof.Name) {
			return true
		}
	}
	return false
}

func (w *Workbench) keymapProfilesSection(c *ui.Context, p *theme.Palette) {
	w.ensureKeymapProfilesLoaded()
	disabled := w.opts.UserData == "" || w.keymapProfiles.busy
	cur := w.currentKeymapProfileState()
	profiles := w.keymapProfiles.profiles
	triggerText := keymapProfileTriggerText(cur, profiles)
	statusText := keymapProfileStatusText(cur, profiles)

	ui.Column(c).Padding(theme.Space12, 0).Gap(theme.Space8).AlignItems(ui.Stretch).
		BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
		ui.Row(c).Gap(theme.Space16).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space3).Children(func() {
				ui.Text(c, locales.KeymapProfileTitle()).FontSize(theme.FontBody).
					FontWeight(theme.WeightSemibold).TextColor(p.Text)
				ui.Text(c, statusText).FontSize(theme.FontSmall).TextColor(p.Text2)
			})
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
				trigger := ui.ButtonBase(c.Key("preset-trigger")).
					Width(theme.SettingControl).Height(theme.ButtonHeight).
					Padding(0, theme.Space10).Gap(theme.Space6).
					Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).
					Label(locales.KeymapProfileTitle()).Tooltip(triggerText)
				setButtonDisabled(trigger, disabled)
				if !disabled && (trigger.Hovered() || trigger.Pressed()) {
					trigger.Background(p.Hover.Over(p.Elev))
				}
				triggerColor := p.Text
				if disabled {
					triggerColor = p.Text3
				}
				trigger.Children(func() {
					ui.Text(c, triggerText).FontSize(theme.FontUI).TextColor(triggerColor).
						Grow(1).MinWidth(0).SingleLine()
					ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
				})
				w.popupMenu(c, p, trigger, popupMenuOptions{
					ID:        w.settingsMenuID(keymapPresetMenuID),
					At:        ui.AnchorBottomEnd,
					Self:      ui.AnchorTopEnd,
					MarginTop: theme.Space4,
					MinWidth:  theme.SettingControl,
					MaxWidth:  theme.MenuMaxWidth,
					MaxHeight: theme.MenuMaxHeight,
				}, func() []menuEntry {
					return w.keymapProfileMenuEntries(cur)
				})
				IconButton{
					Icon:     icons.Save,
					Label:    locales.KeymapProfileSaveNew(),
					Disabled: disabled,
				}.Build(c.Key("save-new")).OnClick(w.openSaveKeymapProfileForm)
			})
		})
		if len(profiles) > 0 {
			ui.Column(c.Key("custom-list")).AlignItems(ui.Stretch).Background(p.InsetFill()).
				Border(theme.Hairline, p.Line).Radius(theme.RadiusM).Clip().Children(func() {
				for i, prof := range profiles {
					if i > 0 {
						ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
					}
					w.keymapProfileRow(c, p, prof, cur.ProfileID == prof.ID, disabled)
				}
			})
		}
	})
}

func (w *Workbench) keymapProfileMenuEntries(cur keymap.Current) []menuEntry {
	entries := []menuEntry{
		{Key: "group-builtin", Header: true, Label: locales.KeymapProfileGroupBuiltin()},
	}
	for _, preset := range keymap.Presets() {
		p := preset
		entries = append(entries, menuEntry{
			Key:      "builtin-" + string(p),
			Label:    keymapPresetLabel(p),
			Selected: cur.Count == 0 && cur.Base == p,
			Do:       func() { w.selectBuiltinKeymapPreset(p) },
		})
	}
	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{Key: "group-custom", Header: true, Label: locales.KeymapProfileGroupCustom()},
	)
	if len(w.keymapProfiles.profiles) == 0 {
		entries = append(entries, menuEntry{
			Key:      "custom-empty",
			Label:    locales.KeymapProfileEmpty(),
			Disabled: true,
		})
		return entries
	}
	for _, prof := range w.keymapProfiles.profiles {
		p := prof
		entries = append(entries, menuEntry{
			Key:      "custom-" + p.ID,
			Label:    p.Name,
			Note:     keymapPresetLabel(p.Base),
			Selected: cur.ProfileID == p.ID,
			Do:       func() { w.applyKeymapProfile(p) },
		})
	}
	return entries
}

func (w *Workbench) keymapProfileRow(c *ui.Context, p *theme.Palette, prof keymap.Profile, active, disabled bool) {
	key := "profile-" + prof.ID
	rowBox := ui.Row(c.Key(key + "-row")).AlignItems(ui.Stretch)
	if !disabled {
		rowBox.Cursor(ui.CursorPointer)
	} else {
		rowBox.Cursor(ui.CursorDefault)
	}
	rowBox.Children(func() {
		rowBtn := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).Justify(ui.Start).
			Gap(theme.Space8).AlignItems(ui.Center).
			Padding(theme.Space6, theme.Space8, theme.Space6, theme.Space12).
			Clip().Role(ui.RoleButton).Label(locales.KeymapProfileApplyLabel(prof.Name)).Selected(active).
			Background(ui.Transparent)
		setButtonDisabled(rowBtn, disabled).DimDisabled(false)

		nameColor := p.Text
		nameWeight := theme.WeightMedium
		switch {
		case disabled:
			nameColor = p.Text3
		case active:
			nameColor = p.AccentText
			nameWeight = theme.WeightSemibold
		}
		rowBtn.Children(func() {
			ui.Text(c, prof.Name).FontSize(theme.FontUI).FontWeight(nameWeight).
				TextColor(nameColor).SingleLine().MinWidth(0).Shrink(1)
			ui.Spacer(c)
			ui.Text(c, keymapPresetLabel(prof.Base)).FontSize(theme.FontSmall).
				TextColor(p.Text3).SingleLine().Shrink(0)
			if saved := formatKeymapSavedTime(prof.Saved); saved != "" {
				ui.Text(c, keymapProfileSepDotText).FontSize(theme.FontSmall).
					TextColor(p.Text3).SingleLine().Shrink(0)
				ui.Text(c, saved).FontSize(theme.FontSmall).
					TextColor(p.Text3).SingleLine().Shrink(0)
			}
		})
		rowBtn.OnClick(func() { w.applyKeymapProfile(prof) })

		var renameBtn, deleteBtn ui.Element
		controls := ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(theme.Space4).
			Padding(theme.Space6, theme.Space8, theme.Space6, 0)
		controls.Children(func() {
			renameBtn = IconButton{
				Icon:     icons.Edit,
				Label:    locales.KeymapProfileRename(),
				Disabled: disabled,
			}.Build(c.Key(key + "-rename"))
			renameBtn.OnClick(func() { w.openRenameKeymapProfileForm(prof) })

			deleteBtn = IconButton{
				Icon:     icons.Delete,
				Label:    locales.KeymapProfileDelete(),
				Danger:   true,
				Disabled: disabled,
			}.Build(c.Key(key + "-delete"))
			deleteBtn.OnClick(func() { w.confirmDeleteKeymapProfile(prof) })
		})

		hovered := !disabled && (rowBox.Hovered() || controls.Hovered() || rowBtn.Hovered() || rowBtn.Pressed() ||
			renameBtn.Hovered() || renameBtn.Pressed() || deleteBtn.Hovered() || deleteBtn.Pressed())
		switch {
		case active && !disabled && hovered:
			rowBox.Background(p.Hover.Over(p.Select))
		case active && !disabled:
			rowBox.Background(p.Select)
		case hovered:
			rowBox.Background(p.Hover)
		}
	})
}
