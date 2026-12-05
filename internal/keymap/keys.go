package keymap

import (
	"fmt"
	"strconv"
	"strings"
)

// Mods represents the modifiers held for a key.
type Mods uint8

const (
	Ctrl Mods = 1 << iota
	Alt
	Shift
	Meta
)

// Key is a key press with a canonical lowercase code. An empty Code represents
// a tap of the single modifier in Mods.
type Key struct {
	Mods Mods
	Code string
}

// Chord is a sequence of one or two key presses. Callers must synchronize
// concurrent mutations of the slice.
type Chord []Key

var modifiers = [...]struct {
	flag   Mods
	symbol rune
	label  string
}{
	{Ctrl, '⌃', "Ctrl"},
	{Alt, '⌥', "Alt"},
	{Shift, '⇧', "Shift"},
	{Meta, '⌘', "Win"},
}

var namedKeys = [...]struct {
	code, label, macLabel string
}{
	{"enter", "Enter", "↵"},
	{"escape", "Esc", "⎋"},
	{"tab", "Tab", "⇥"},
	{"space", "Space", "Space"},
	{"backspace", "Backspace", "⌫"},
	{"delete", "Delete", "⌦"},
	{"up", "↑", "↑"},
	{"down", "↓", "↓"},
	{"left", "←", "←"},
	{"right", "→", "→"},
	{"home", "Home", "Home"},
	{"end", "End", "End"},
	{"pageup", "PageUp", "PageUp"},
	{"pagedown", "PageDown", "PageDown"},
	{"insert", "Insert", "Insert"},
}

// DoubleShiftKeys is the canonical configuration syntax for tapping Shift twice.
const DoubleShiftKeys = "shift shift"

// DoubleShiftChord returns a fresh chord representing two consecutive Shift taps.
func DoubleShiftChord() Chord {
	return Chord{{Mods: Shift}, {Mods: Shift}}
}

// IsDoubleShift reports whether c represents two consecutive Shift taps.
func IsDoubleShift(c Chord) bool {
	return len(c) == 2 && c[0] == (Key{Mods: Shift}) && c[1] == (Key{Mods: Shift})
}

// Parse reads a single key or a two-key sequence in configuration or display syntax.
// A modifier tap may start a two-key sequence whose second key holds that modifier,
// or two consecutive Shift taps ("shift shift").
func Parse(s, goos string) (Chord, error) {
	parts := strings.Fields(s)
	if len(parts) < 1 || len(parts) > 2 {
		return nil, fmt.Errorf("shortcut %q must contain one or two keys", s)
	}
	chord := make(Chord, 0, len(parts))
	for _, part := range parts {
		key, err := parseKey(part, goos)
		if err != nil {
			return nil, fmt.Errorf("shortcut key %q: %w", part, err)
		}
		chord = append(chord, key)
	}
	if IsDoubleShift(chord) {
		return chord, nil
	}
	if chord[len(chord)-1].Code == "" {
		return nil, fmt.Errorf("shortcut %q must end with a key code", s)
	}
	if first := chord[0]; first.Code == "" {
		if !isSingleModifier(first.Mods) {
			return nil, fmt.Errorf("shortcut %q must start with only one tapped modifier", s)
		}
		if chord[1].Mods&first.Mods == 0 {
			return nil, fmt.Errorf("shortcut %q must hold the tapped modifier on the second key", s)
		}
	}
	return chord, nil
}

func parseKey(part, goos string) (Key, error) {
	var mods Mods
	var keyStart int
	for offset, symbol := range part {
		var flag Mods
		for _, modifier := range modifiers {
			if modifier.symbol == symbol {
				flag = modifier.flag
				break
			}
		}
		if flag == 0 {
			break
		}
		if mods&flag != 0 {
			return Key{}, fmt.Errorf("duplicate modifier %q", symbol)
		}
		mods |= flag
		keyStart = offset + len(string(symbol))
	}
	rest := strings.ToLower(part[keyStart:])
	if rest == "" && mods != 0 {
		return Key{Mods: mods}, nil
	}
	if mod := parseModifier(rest, goos); mods == 0 && mod != 0 {
		return Key{Mods: mod}, nil
	}
	parts := strings.Split(rest, "+")
	for _, part := range parts[:len(parts)-1] {
		flag := parseModifier(part, goos)
		if flag == 0 {
			return Key{}, fmt.Errorf("unknown modifier %q", part)
		}
		if mods&flag != 0 {
			return Key{}, fmt.Errorf("duplicate modifier %q", part)
		}
		mods |= flag
	}
	code := parseCode(parts[len(parts)-1])
	if code == "" {
		return Key{}, fmt.Errorf("unknown key code %q", parts[len(parts)-1])
	}
	return Key{Mods: mods, Code: code}, nil
}

func isSingleModifier(mod Mods) bool {
	switch mod {
	case Ctrl, Alt, Shift, Meta:
		return true
	default:
		return false
	}
}

func parseModifier(name, goos string) Mods {
	switch name {
	case "mod":
		if goos == "darwin" {
			return Meta
		}
		return Ctrl
	case "ctrl", "control":
		return Ctrl
	case "alt", "opt", "option":
		return Alt
	case "shift":
		return Shift
	case "meta", "cmd", "command", "super", "win":
		return Meta
	}
	return 0
}

func parseCode(code string) string {
	if len(code) == 1 && strings.Contains("abcdefghijklmnopqrstuvwxyz0123456789`-=[]\\;',./", code) {
		return code
	}
	if suffix, ok := strings.CutPrefix(code, "f"); ok {
		number, err := strconv.Atoi(suffix)
		if err == nil && number >= 1 && number <= 24 && suffix == strconv.Itoa(number) {
			return code
		}
	}
	for _, named := range namedKeys {
		if code == named.code || code == strings.ToLower(named.label) || code == named.macLabel {
			return named.code
		}
	}
	return ""
}

// Format renders the chord with the platform's modifier labels.
func Format(c Chord, goos string) string {
	var formatted strings.Builder
	for i, key := range c {
		if i > 0 {
			formatted.WriteByte(' ')
		}
		for _, modifier := range modifiers {
			if key.Mods&modifier.flag == 0 {
				continue
			}
			if goos == "darwin" {
				formatted.WriteRune(modifier.symbol)
				continue
			}
			formatted.WriteString(modifier.label)
			if key.Code != "" {
				formatted.WriteByte('+')
			}
		}
		formatted.WriteString(formatCode(key.Code, goos))
	}
	return formatted.String()
}

func formatCode(code, goos string) string {
	for _, named := range namedKeys {
		if code == named.code {
			if goos == "darwin" {
				return named.macLabel
			}
			return named.label
		}
	}
	return strings.ToUpper(code)
}
