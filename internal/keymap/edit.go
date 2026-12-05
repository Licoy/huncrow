package keymap

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ConflictsFor returns other active action names in k that would conflict with
// binding action to chord under when (same chord, and either matching when or
// at least one side unconditional).
func (k *Keymap) ConflictsFor(action string, chord Chord, when string) []string {
	if k == nil || len(chord) == 0 {
		return nil
	}
	when = strings.TrimSpace(when)
	var others []string
	for _, entry := range k.bindings {
		if entry.binding.Action == action || !slices.Equal(entry.chord, chord) {
			continue
		}
		if when == "" || entry.when == "" || entry.when == when {
			if !slices.Contains(others, entry.binding.Action) {
				others = append(others, entry.binding.Action)
			}
		}
	}
	return others
}

func isActionBindingEntry(b Binding, action string) bool {
	return b.Action == action || b.Action == "-"+action
}

// ApplyActionBinding returns a copy of existing with action bound to chord
// under action's default When scope. When chord matches the action's sole
// preset default binding, user overrides for action are removed cleanly.
func ApplyActionBinding(existing []Binding, goos string, preset Preset, action string, chord Chord) []Binding {
	kept := make([]Binding, 0, len(existing)+2)
	for _, b := range existing {
		if isActionBindingEntry(b, action) {
			continue
		}
		kept = append(kept, b)
	}
	when := DefaultWhen(action)
	baseKM := New(goos, PresetDefaults(preset, goos), kept)
	var baseBindings []Binding
	for _, b := range baseKM.Bindings() {
		if b.Action == action {
			baseBindings = append(baseBindings, b)
		}
	}
	if len(baseBindings) == 1 && strings.TrimSpace(baseBindings[0].When) == when {
		if parsed, err := Parse(baseBindings[0].Keys, goos); err == nil && slices.Equal(parsed, chord) {
			return kept
		}
	}
	if len(baseBindings) > 0 {
		kept = append(kept, Binding{Action: "-" + action})
	}
	return append(kept, Binding{
		Action: action,
		Keys:   FormatConfig(chord, goos),
		When:   when,
	})
}

// RemoveActionBinding returns a copy of existing with all shortcuts removed
// from action.
func RemoveActionBinding(existing []Binding, goos string, preset Preset, action string) []Binding {
	kept := make([]Binding, 0, len(existing)+1)
	for _, b := range existing {
		if isActionBindingEntry(b, action) {
			continue
		}
		kept = append(kept, b)
	}
	baseKM := New(goos, PresetDefaults(preset, goos), kept)
	if len(baseKM.KeysFor(action)) > 0 {
		kept = append(kept, Binding{Action: "-" + action})
	}
	return kept
}

// ResetActionBinding returns a copy of existing with user overrides for action
// removed so the preset defaults apply again. If another user binding shadows a
// preset default key of action, the shadowed default binding is explicitly
// restored so action regains its default shortcuts.
func ResetActionBinding(existing []Binding, goos string, preset Preset, action string) []Binding {
	kept := make([]Binding, 0, len(existing))
	for _, b := range existing {
		if isActionBindingEntry(b, action) {
			continue
		}
		kept = append(kept, b)
	}
	var wantDefaults []Binding
	for _, b := range PresetDefaults(preset, goos) {
		if b.Action == action && strings.TrimSpace(b.Keys) != "" {
			wantDefaults = append(wantDefaults, b)
		}
	}
	if len(wantDefaults) == 0 {
		return kept
	}
	baseKM := New(goos, PresetDefaults(preset, goos), kept)
	active := baseKM.KeysFor(action)
	for _, def := range wantDefaults {
		chord, err := Parse(def.Keys, goos)
		if err != nil {
			continue
		}
		if !slices.ContainsFunc(active, func(c Chord) bool { return slices.Equal(c, chord) }) {
			kept = append(kept, def)
		}
	}
	return kept
}

// SetActionBinding updates the user keybindings file at path so action is
// bound to chord under its default scope.
func SetActionBinding(path, goos string, preset Preset, action string, chord Chord) error {
	if known, _ := actionProperties(action); !known {
		return fmt.Errorf("unknown action %q", action)
	}
	if len(chord) == 0 {
		return errors.New("shortcut chord is empty")
	}
	if _, err := Parse(FormatConfig(chord, goos), goos); err != nil {
		return err
	}
	return updateUserBindingsFile(path, func(existing []Binding) ([]Binding, bool) {
		updated := ApplyActionBinding(existing, goos, preset, action, chord)
		if equalProfileBindings(existing, updated, goos) {
			return existing, false
		}
		return updated, true
	})
}

// ClearActionBinding updates the user keybindings file at path so action has
// no active shortcuts.
func ClearActionBinding(path, goos string, preset Preset, action string) error {
	if known, _ := actionProperties(action); !known {
		return fmt.Errorf("unknown action %q", action)
	}
	return updateUserBindingsFile(path, func(existing []Binding) ([]Binding, bool) {
		updated := RemoveActionBinding(existing, goos, preset, action)
		if equalProfileBindings(existing, updated, goos) {
			return existing, false
		}
		return updated, true
	})
}

// RestoreActionBinding updates the user keybindings file at path so action
// returns to its preset default bindings.
func RestoreActionBinding(path, goos string, preset Preset, action string) error {
	if known, _ := actionProperties(action); !known {
		return fmt.Errorf("unknown action %q", action)
	}
	return updateUserBindingsFile(path, func(existing []Binding) ([]Binding, bool) {
		updated := ResetActionBinding(existing, goos, preset, action)
		if equalProfileBindings(existing, updated, goos) {
			return existing, false
		}
		return updated, true
	})
}

func updateUserBindingsFile(path string, transform func(existing []Binding) (updated []Binding, changed bool)) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("keybindings path is empty")
	}

	keymapFilesMu.Lock()
	defer keymapFilesMu.Unlock()

	original, existing, err := readUserBindings(path)
	if err != nil {
		return err
	}
	updated, changed := transform(existing)
	if !changed {
		return nil
	}
	if original == nil && len(updated) == 0 {
		return nil
	}

	var data []byte
	if len(updated) > len(existing) && slices.Equal(updated[:len(existing)], existing) {
		source := original
		if source == nil {
			source = []byte("[\n]\n")
		}
		data, err = insertUserBindings(source, storedBindings(updated[len(existing):]))
		if err != nil {
			return err
		}
	} else if len(updated) == 0 {
		data = []byte("[]\n")
	} else {
		data, err = json.MarshalIndent(storedBindings(updated), "", "  ")
		if err != nil {
			return err
		}
		data = append(data, '\n')
	}

	if err := writeUserBindings(path, original, data); err != nil {
		return fmt.Errorf("write keybindings %q: %w", path, err)
	}
	return nil
}
