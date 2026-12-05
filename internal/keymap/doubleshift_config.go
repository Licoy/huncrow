package keymap

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// DoubleShiftInfo summarizes how Double-Shift is configured in an active keymap.
// Callers must synchronize concurrent mutations of Bindings.
type DoubleShiftInfo struct {
	Enabled  bool      // True when at least one active binding uses Double-Shift.
	Action   string    // Active global (When == "") action, or the sole active action when scoped.
	Scoped   bool      // True when active Double-Shift bindings include a When condition or multiple entries.
	Custom   bool      // True when active Double-Shift bindings differ from preset defaults.
	Bindings []Binding // Active Double-Shift bindings in merge order.
}

// DoubleShiftInfo inspects the active Double-Shift bindings against the given preset.
func (k *Keymap) DoubleShiftInfo(preset Preset, goos string) DoubleShiftInfo {
	defaultAction := DefaultDoubleShiftAction(preset, goos)
	if k == nil {
		return DoubleShiftInfo{Custom: defaultAction != ""}
	}
	bindings := k.DoubleShiftBindings()
	if len(bindings) == 0 {
		return DoubleShiftInfo{Custom: defaultAction != ""}
	}
	var globalAction string
	for _, b := range bindings {
		if strings.TrimSpace(b.When) == "" {
			globalAction = b.Action
		}
	}
	scoped := len(bindings) > 1 || strings.TrimSpace(bindings[0].When) != ""
	action := globalAction
	if action == "" && len(bindings) == 1 {
		action = bindings[0].Action
	}
	return DoubleShiftInfo{
		Enabled:  true,
		Action:   action,
		Scoped:   scoped,
		Custom:   scoped || action != defaultAction,
		Bindings: bindings,
	}
}

func isDoubleShiftBinding(b Binding, goos string) bool {
	if strings.TrimSpace(b.Keys) == "" {
		return false
	}
	chord, err := Parse(b.Keys, goos)
	return err == nil && IsDoubleShift(chord)
}

// ApplyDoubleShiftBindings returns a copy of existing with Double-Shift entries
// updated so that compiling PresetDefaults(preset, goos) with the result
// disables Double-Shift (when action == "") or binds global Double-Shift to
// action. Unrelated user bindings (including key-less removals) are preserved.
func ApplyDoubleShiftBindings(existing []Binding, goos string, preset Preset, action string) []Binding {
	kept := make([]Binding, 0, len(existing)+1)
	for _, b := range existing {
		if isDoubleShiftBinding(b, goos) {
			continue
		}
		kept = append(kept, b)
	}
	baseKM := New(goos, PresetDefaults(preset, goos), kept)
	baseDS := baseKM.DoubleShiftBindings()

	if action == "" {
		var removed []string
		for _, b := range baseDS {
			if slices.Contains(removed, b.Action) {
				continue
			}
			removed = append(removed, b.Action)
			kept = append(kept, Binding{Action: "-" + b.Action, Keys: DoubleShiftKeys})
		}
		return kept
	}

	if len(baseDS) == 1 && baseDS[0].Action == action && strings.TrimSpace(baseDS[0].When) == "" {
		return kept
	}

	var removed []string
	for _, b := range baseDS {
		if strings.TrimSpace(b.When) == "" || slices.Contains(removed, b.Action) {
			continue
		}
		removed = append(removed, b.Action)
		kept = append(kept, Binding{Action: "-" + b.Action, Keys: DoubleShiftKeys})
	}
	return append(kept, Binding{Action: action, Keys: DoubleShiftKeys})
}

// SetDoubleShift updates the user keybindings file at path so Double-Shift is
// disabled (action == "") or bound globally to action. It preserves unrelated
// bindings, preserves JSONC formatting on pure appends, and uses atomic checked
// writes under keymapFilesMu.
func SetDoubleShift(path, goos string, preset Preset, action string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("keybindings path is empty")
	}
	if action != "" {
		if known, _ := actionProperties(action); !known {
			return fmt.Errorf("unknown action %q", action)
		}
	}

	keymapFilesMu.Lock()
	defer keymapFilesMu.Unlock()

	original, existing, err := readUserBindings(path)
	if err != nil {
		return err
	}

	curInfo := New(goos, PresetDefaults(preset, goos), existing).DoubleShiftInfo(preset, goos)
	if action == "" && !curInfo.Enabled {
		return nil
	}
	if action != "" && !curInfo.Scoped && curInfo.Enabled && curInfo.Action == action {
		return nil
	}

	updated := ApplyDoubleShiftBindings(existing, goos, preset, action)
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
