package app

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// keyRecorderDialog is the modal dialog for recording a shortcut directly in
// Settings > Keyboard Shortcuts. It is mutated only on the UI thread.
type keyRecorderDialog struct {
	open      bool
	action    string
	when      string
	chord     keymap.Chord
	heldMods  keymap.Mods
	modTap    keymap.ModifierTap
	tappedMod keymap.Mods
	tappedAt  time.Time
	err       string
	focusBox  bool
	boxHandle ui.Handle
}

func (w *Workbench) isRecordingShortcut() bool {
	return w.keyRecorder != nil && w.keyRecorder.open
}

func (w *Workbench) openKeyRecorder(action string) {
	if w.opts.UserData == "" || w.keymapProfiles.busy {
		return
	}
	w.closePopupMenu()
	w.keyRecorder = &keyRecorderDialog{
		open:     true,
		action:   action,
		when:     keymap.DefaultWhen(action),
		focusBox: true,
	}
	w.doubleShift.cancel()
	w.pending = nil
	w.syncNativeAppMenu()
}

func (w *Workbench) closeKeyRecorder() {
	if w.keyRecorder == nil {
		return
	}
	w.keyRecorder.open = false
	w.keyRecorder = nil
	w.syncNativeAppMenu()
}

func (d *keyRecorderDialog) clear() {
	d.chord = nil
	d.heldMods = 0
	d.modTap.Cancel()
	d.tappedMod = 0
	d.tappedAt = time.Time{}
	d.err = ""
	d.focusBox = true
}

func recorderModifierCode(code ui.KeyCode) keymap.Mods {
	switch code {
	case ui.CodeControlLeft, ui.CodeControlRight:
		return keymap.Ctrl
	case ui.CodeAltLeft, ui.CodeAltRight:
		return keymap.Alt
	case ui.CodeShiftLeft, ui.CodeShiftRight:
		return keymap.Shift
	case ui.CodeSuperLeft, ui.CodeSuperRight:
		return keymap.Meta
	default:
		return 0
	}
}

func isReservedInputCommand(name string) bool {
	switch name {
	case "copy", "cut", "paste", "pasteAndMatchStyle", "selectAll", "undo", "redo":
		return true
	default:
		return false
	}
}

func isReservedForAction(action string, chord keymap.Chord, goos string) bool {
	if !keymap.IsReservedEditChord(chord, goos) {
		return false
	}
	// Scoped views that bind Mod+C / Mod+V by default allow recording those keys.
	if (action == "git.log.copyHash" || action == actionTreeCopy) && len(chord) == 1 && chord[0].Code == "c" {
		return false
	}
	if action == actionTreePaste && len(chord) == 1 && chord[0].Code == "v" {
		return false
	}
	return true
}

func allowedCommandChord(action, name, goos string) (keymap.Chord, bool) {
	mod := keymap.Ctrl
	if goos == "darwin" {
		mod = keymap.Meta
	}
	switch name {
	case "copy":
		if action == "git.log.copyHash" || action == actionTreeCopy {
			return keymap.Chord{{Mods: mod, Code: "c"}}, true
		}
	case "paste", "pasteAndMatchStyle":
		if action == actionTreePaste {
			return keymap.Chord{{Mods: mod, Code: "v"}}, true
		}
	}
	return nil, false
}

// handleEvent feeds a raw UI event into the recorder. It reports whether the
// event was consumed and whether the dialog should submit the recorded chord.
func (d *keyRecorderDialog) handleEvent(ev ui.InputEvent, goos string) (handled, submit bool) {
	switch ev.Kind {
	case ui.InputText, ui.InputCompose:
		return true, false
	case ui.InputCommand:
		if chord, ok := allowedCommandChord(d.action, ev.Text, goos); ok {
			d.modTap.Cancel()
			d.tappedMod = 0
			d.tappedAt = time.Time{}
			d.chord = chord
			d.err = ""
			return true, false
		}
		if isReservedInputCommand(ev.Text) {
			d.modTap.Cancel()
			d.tappedMod = 0
			d.chord = nil
			d.err = locales.KeyRecorderErrReserved()
			return true, false
		}
		return true, false
	case ui.InputPointerDown:
		d.focusBox = true
		return false, false
	case ui.InputKeyDown, ui.InputKeyUp:
	default:
		return false, false
	}

	now := ev.Time
	if now.IsZero() {
		now = time.Now()
	}
	if d.tappedMod != 0 && now.Sub(d.tappedAt) > keymap.DoubleShiftDefaultWindow {
		d.tappedMod = 0
	}

	mod := recorderModifierCode(ev.Code)
	held := keymapMods(ev.Mods)

	if ev.Kind == ui.InputKeyUp {
		d.heldMods = held
		if mod != 0 {
			if tapped, ok := d.modTap.Up(now, mod); ok && held == 0 {
				if tapped == keymap.Shift && d.tappedMod == keymap.Shift && now.Sub(d.tappedAt) <= keymap.DoubleShiftDefaultWindow {
					d.chord = keymap.DoubleShiftChord()
					d.tappedMod = 0
					d.tappedAt = time.Time{}
					d.err = ""
					return true, false
				}
				d.tappedMod = tapped
				d.tappedAt = now
				d.err = ""
			}
		}
		return true, false
	}

	// ui.InputKeyDown
	d.heldMods = held
	if mod != 0 {
		d.modTap.Down(now, mod, held, ev.Repeat)
		return true, false
	}
	if ev.Repeat {
		return true, false
	}
	d.modTap.Other()

	if ev.Mods == 0 && ev.Key == ui.KeyEscape {
		return false, false
	}
	if ev.Mods == 0 && ev.Key == ui.KeyEnter && len(d.chord) > 0 && d.err == "" {
		return true, true
	}

	key, ok := editorInputKey(ev)
	if !ok {
		d.tappedMod = 0
		d.err = locales.KeyRecorderErrUnsupported()
		return true, false
	}

	var candidate keymap.Chord
	switch {
	case d.tappedMod != 0 && now.Sub(d.tappedAt) <= keymap.DoubleShiftDefaultWindow && key.Mods&d.tappedMod != 0:
		candidate = keymap.Chord{{Mods: d.tappedMod}, key}
	case len(d.chord) == 1 && d.chord[0].Code != "":
		candidate = keymap.Chord{d.chord[0], key}
	default:
		candidate = keymap.Chord{key}
	}
	d.tappedMod = 0
	d.tappedAt = time.Time{}

	if isReservedForAction(d.action, candidate, goos) {
		d.chord = nil
		d.err = locales.KeyRecorderErrReserved()
		return true, false
	}
	if _, err := keymap.Parse(keymap.FormatConfig(candidate, goos), goos); err != nil {
		d.chord = nil
		d.err = locales.KeyRecorderErrUnsupported()
		return true, false
	}
	d.chord = candidate
	d.err = ""
	return true, false
}

func (w *Workbench) runKeybindingMutation(fn func(path, goos string, preset keymap.Preset) error) {
	if !w.canRunKeymapProfileIO() || w.keymapProfiles.busy {
		return
	}
	w.keymapProfiles.busy = true
	w.keymapProfiles.opGen++
	opGen := w.keymapProfiles.opGen
	kbPath := w.keybindingsPath()
	goos := w.goos
	preset := normalizedKeymapPreset(w.set.WorkbenchKeymap)
	go func() {
		err := fn(kbPath, goos, preset)
		w.update(func() {
			if opGen != w.keymapProfiles.opGen || w.shutDown {
				return
			}
			w.keymapProfiles.busy = false
			if err != nil {
				w.toast(locales.KeyRecorderSaveFailed(err.Error()))
				return
			}
			w.watchSettings()
			w.rebuildKeymap()
			w.loadKeymapProfiles()
		})
	}()
}

func (w *Workbench) saveActionShortcut(action string, chord keymap.Chord) {
	cloned := slices.Clone(chord)
	w.runKeybindingMutation(func(path, goos string, preset keymap.Preset) error {
		return keymap.SetActionBinding(path, goos, preset, action, cloned)
	})
}

func (w *Workbench) clearActionShortcut(action string) {
	w.runKeybindingMutation(func(path, goos string, preset keymap.Preset) error {
		return keymap.ClearActionBinding(path, goos, preset, action)
	})
}

func (w *Workbench) restoreActionShortcut(action string) {
	w.runKeybindingMutation(func(path, goos string, preset keymap.Preset) error {
		return keymap.RestoreActionBinding(path, goos, preset, action)
	})
}

func (w *Workbench) actionShortcutDefaults(action string) []string {
	preset := normalizedKeymapPreset(w.set.WorkbenchKeymap)
	var out []string
	for _, b := range keymap.PresetDefaults(preset, w.goos) {
		if b.Action != action {
			continue
		}
		if chord, err := keymap.Parse(b.Keys, w.goos); err == nil && len(chord) > 0 {
			out = append(out, keymap.Format(chord, w.goos))
		}
	}
	return out
}

func (w *Workbench) actionShortcutCurrent(action string) []string {
	var out []string
	for _, chord := range w.keys.KeysFor(action) {
		out = append(out, keymap.Format(chord, w.goos))
	}
	return out
}

func (w *Workbench) keyRecorderPreviewText(d *keyRecorderDialog) string {
	if d.heldMods != 0 {
		return formatMenuShortcut(keymap.Format(keymap.Chord{{Mods: d.heldMods}}, w.goos)) + " …"
	}
	if d.tappedMod != 0 {
		return formatMenuShortcut(keymap.Format(keymap.Chord{{Mods: d.tappedMod}}, w.goos)) + " …"
	}
	return ""
}

func (w *Workbench) keyRecorderHintText(d *keyRecorderDialog) string {
	switch {
	case len(d.chord) == 0 && d.tappedMod != 0:
		return locales.KeyRecorderWaitingSecond()
	case len(d.chord) == 0:
		return locales.KeyRecorderPromptHint()
	case len(d.chord) == 1:
		return locales.KeyRecorderChordHint()
	default:
		return locales.KeyRecorderReadyHint()
	}
}

func (w *Workbench) keyRecorderView(c *ui.Context, p *theme.Palette) {
	d := w.keyRecorder
	if d == nil {
		return
	}
	if d.tappedMod != 0 {
		if rem := keymap.DoubleShiftDefaultWindow - c.Now().Sub(d.tappedAt); rem > 0 {
			c.After(rem)
		} else {
			d.tappedMod = 0
		}
	}

	currentKeys := w.actionShortcutCurrent(d.action)
	defaultKeys := w.actionShortcutDefaults(d.action)
	isCustom := !slices.Equal(currentKeys, defaultKeys)
	busy := w.opts.UserData == "" || w.keymapProfiles.busy

	submit := func() {
		if len(d.chord) == 0 || d.err != "" || busy {
			return
		}
		action, chord := d.action, slices.Clone(d.chord)
		w.closeKeyRecorder()
		w.saveActionShortcut(action, chord)
	}

	ui.DialogBase(c.Key("key-recorder"), &d.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.KeyRecorderDialogWidth).MaxWidthPercent(theme.SetupDialogMaxWidthPercent).
			Padding(theme.Space20).Gap(theme.Space10).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(ui.RoleDialog).Label(locales.KeyRecorderTitle())

		panel.Children(func() {
			ui.Text(c, locales.KeyRecorderTitle()).FontSize(theme.FontTitle).
				FontWeight(theme.WeightSemibold).TextColor(p.Text)

			ui.Column(c).Gap(theme.Space2).Children(func() {
				ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, actionName(d.action)).FontSize(theme.FontUI).
						FontWeight(theme.WeightMedium).TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1)
					ui.Text(c, d.action).Font(theme.CodeFont).FontSize(theme.FontCaption).
						TextColor(p.Text3).SingleLine().Shrink(0)
				})
				curLabel := locales.KeyNone()
				if len(currentKeys) > 0 {
					formatted := make([]string, len(currentKeys))
					for i, k := range currentKeys {
						formatted[i] = formatMenuShortcut(k)
					}
					curLabel = strings.Join(formatted, locales.ListSeparator())
				}
				meta := locales.KeyRecorderCurrent(curLabel)
				if d.when != "" {
					meta += " · " + locales.KeyRecorderScope(d.when)
				}
				ui.Text(c, meta).FontSize(theme.FontSmall).TextColor(p.Text2)
			})

			ui.Row(c).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
				focused := d.boxHandle.Focused(c)
				borderW, borderC := theme.Hairline, p.Line
				if focused {
					borderW, borderC = theme.KbdBottomWidth, p.Accent
				}
				box := ui.Row(c.Key("capture-box")).Bind(&d.boxHandle).Grow(1).MinWidth(0).
					Height(theme.KeyRecorderHeight).Padding(0, theme.Space12).Center().Gap(theme.Space8).
					Radius(theme.RadiusL).Background(p.Base).Border(borderW, borderC).
					Focusable().AutoFocus().FocusRing(false).InputMethod(false).Cursor(ui.CursorPointer).
					Label(locales.KeyRecorderBoxLabel())
				if d.focusBox {
					d.focusBox = false
					d.boxHandle.Focus(c)
				}
				box.HandleInput(func(ev ui.InputEvent) bool {
					handled, wantSubmit := d.handleEvent(ev, w.goos)
					if wantSubmit {
						submit()
					}
					return handled
				})
				box.Children(func() {
					if len(d.chord) > 0 {
						recorderKbd(c, p, keymap.Format(d.chord, w.goos))
					} else if preview := w.keyRecorderPreviewText(d); preview != "" {
						ui.Text(c, preview).FontSize(theme.FontKeyRecorder).
							FontWeight(theme.WeightMedium).TextColor(p.Text2).SingleLine()
					} else {
						ui.Text(c, locales.KeyRecorderPrompt()).FontSize(theme.FontUI).
							TextColor(p.Text3).SingleLine()
					}
				})

				if len(d.chord) > 0 || d.err != "" {
					IconButton{
						Icon:     icons.Clear,
						Label:    locales.KeyRecorderClearInput(),
						Disabled: busy,
					}.Build(c.Key("clear-recorded")).OnClick(d.clear)
				}
			})

			ui.Text(c, w.keyRecorderHintText(d)).FontSize(theme.FontSmall).TextColor(p.Text2)

			if d.err != "" {
				ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.Error).FontSize(theme.IconSmall).TextColor(p.Deleted).Shrink(0)
					ui.Text(c, d.err).FontSize(theme.FontSmall).TextColor(p.Deleted).Grow(1).MinWidth(0)
				})
			} else if len(d.chord) > 0 {
				if others := w.keys.ConflictsFor(d.action, d.chord, d.when); len(others) > 0 {
					names := make([]string, len(others))
					for i, o := range others {
						names[i] = actionName(o)
					}
					msg := locales.KeyRecorderConflict(strings.Join(names, locales.ListSeparator()))
					ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
						ui.Text(c, msg).FontSize(theme.FontSmall).TextColor(p.Warning).Grow(1).MinWidth(0)
					})
				}
			}

			ui.Row(c).Gap(theme.Space8).Margin(theme.Space6, 0, 0, 0).AlignItems(ui.Center).Children(func() {
				if len(currentKeys) > 0 {
					setButtonDisabled(textButton(c.Key("recorder-remove"), p, locales.KeyRecorderRemove(), buttonNormal), busy).
						OnClick(func() {
							action := d.action
							w.closeKeyRecorder()
							w.clearActionShortcut(action)
						})
				}
				if isCustom {
					setButtonDisabled(textButton(c.Key("recorder-reset"), p, locales.KeyRecorderResetDefault(), buttonNormal), busy).
						OnClick(func() {
							action := d.action
							w.closeKeyRecorder()
							w.restoreActionShortcut(action)
						})
				}
				ui.Spacer(c)
				textButton(c.Key("recorder-cancel"), p, locales.ActionCancel(), buttonNormal).
					OnClick(w.closeKeyRecorder)
				canSave := !busy && len(d.chord) > 0 && d.err == ""
				setButtonDisabled(textButton(c.Key("recorder-save"), p, locales.ActionSave(), buttonPrimary), !canSave).
					OnClick(submit)
			})
		})
	})

	if !d.open && w.keyRecorder == d {
		w.closeKeyRecorder()
	}
}

func recorderKbd(c *ui.Context, p *theme.Palette, keys string) {
	ui.Row(c).Padding(theme.Space6, theme.Space12).Radius(theme.RadiusM).Background(p.Chrome).
		Border(theme.Hairline, p.Line).
		BorderWidth(theme.Hairline, theme.Hairline, theme.KbdBottomWidth, theme.Hairline).
		Children(func() {
			ui.Text(c, formatMenuShortcut(keys)).FontSize(theme.FontKeyRecorder).
				FontWeight(theme.WeightMedium).TextColor(p.Text).SingleLine()
		})
}
