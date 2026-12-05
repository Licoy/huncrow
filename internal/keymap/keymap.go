package keymap

import (
	"fmt"
	"slices"
	"strings"
)

// Warning describes a rejected binding. Index is zero-based in the defaults
// or user slice containing Binding.
type Warning struct {
	Index   int
	Binding Binding
	Err     error
}

type compiledBinding struct {
	binding   Binding
	chord     Chord
	when      string
	matches   condition
	passToApp bool
}

// Keymap is an immutable collection of active bindings, safe for concurrent use.
type Keymap struct {
	bindings []compiledBinding
	warnings []Warning
}

// New compiles bindings and applies user overrides and removals to the defaults.
// Entries with no keys are inactive unless they specify a removal. Invalid
// entries are skipped and reported by Warnings.
func New(goos string, defaults, user []Binding) *Keymap {
	keymap := &Keymap{}
	compile := func(index int, binding Binding, removal bool) (compiledBinding, bool) {
		entry, err := compileBinding(goos, binding, removal)
		if err != nil {
			keymap.warnings = append(keymap.warnings, Warning{Index: index, Binding: binding, Err: err})
		}
		return entry, err == nil
	}
	activeDefaults := make([]compiledBinding, 0, len(defaults))
	for i, binding := range defaults {
		if entry, ok := compile(i, binding, false); ok && len(entry.chord) != 0 {
			activeDefaults = append(activeDefaults, entry)
		}
	}
	activeUser := make([]compiledBinding, 0, len(user))
	for i, binding := range user {
		action, removal := strings.CutPrefix(binding.Action, "-")
		entry, ok := compile(i, binding, removal)
		if !ok {
			continue
		}
		if removal {
			activeDefaults = slices.DeleteFunc(activeDefaults, func(other compiledBinding) bool {
				return other.binding.Action == action && (len(entry.chord) == 0 || slices.Equal(entry.chord, other.chord))
			})
			continue
		}
		if len(entry.chord) == 0 {
			continue
		}
		activeDefaults = slices.DeleteFunc(activeDefaults, func(other compiledBinding) bool {
			return entry.when == other.when && slices.Equal(entry.chord, other.chord)
		})
		activeUser = append(activeUser, entry)
	}
	keymap.bindings = append(activeDefaults, activeUser...)
	return keymap
}

func compileBinding(goos string, binding Binding, removal bool) (compiledBinding, error) {
	action := binding.Action
	if removal {
		action = strings.TrimPrefix(action, "-")
	}
	known, passToApp := actionProperties(action)
	if !known {
		return compiledBinding{}, fmt.Errorf("unknown action %q", action)
	}
	var chord Chord
	if strings.TrimSpace(binding.Keys) != "" {
		var err error
		chord, err = Parse(binding.Keys, goos)
		if err != nil {
			return compiledBinding{}, err
		}
	}
	when := binding.When
	if strings.TrimSpace(when) == "" {
		when = ""
	}
	matches, err := parseWhen(when)
	if err != nil {
		return compiledBinding{}, err
	}
	return compiledBinding{binding, chord, when, matches, passToApp}, nil
}

// Resolve returns the last active matching action or reports that c is a prefix
// of an active two-key binding. A full match takes precedence over a prefix.
func (k *Keymap) Resolve(c Chord, ctx Context) (action string, pending bool) {
	if len(c) == 0 || len(c) > 2 {
		return "", false
	}
	for i := len(k.bindings) - 1; i >= 0; i-- {
		entry := k.bindings[i]
		if len(c) > len(entry.chord) || !slices.Equal(c, entry.chord[:len(c)]) || !entry.matches(ctx) {
			continue
		}
		if len(c) == len(entry.chord) {
			return entry.binding.Action, false
		}
		pending = true
	}
	return "", pending
}

// PassToApp reports whether a single key or Double-Shift chord is bound to any
// action allowed while the terminal is focused. When conditions are evaluated
// separately by Resolve.
func (k *Keymap) PassToApp(c Chord) bool {
	if len(c) != 1 && !IsDoubleShift(c) {
		return false
	}
	for _, entry := range k.bindings {
		if entry.passToApp && slices.Equal(c, entry.chord) {
			return true
		}
	}
	return false
}

// KeysFor returns the active chords for an action in merge order, or nil if
// the action has no bindings.
func (k *Keymap) KeysFor(action string) []Chord {
	var keys []Chord
	for _, entry := range k.bindings {
		if entry.binding.Action == action {
			keys = append(keys, slices.Clone(entry.chord))
		}
	}
	return keys
}

// DoubleShiftBindings returns a copy of active bindings triggered by
// Double-Shift, in merge order.
func (k *Keymap) DoubleShiftBindings() []Binding {
	var bindings []Binding
	for _, entry := range k.bindings {
		if IsDoubleShift(entry.chord) {
			bindings = append(bindings, entry.binding)
		}
	}
	return bindings
}

// Bindings returns a copy of active bindings in merge order.
func (k *Keymap) Bindings() []Binding {
	bindings := make([]Binding, 0, len(k.bindings))
	for _, entry := range k.bindings {
		bindings = append(bindings, entry.binding)
	}
	return bindings
}

// Warnings returns a copy of the errors found during compilation.
func (k *Keymap) Warnings() []Warning {
	return slices.Clone(k.warnings)
}
