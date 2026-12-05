package keymap

import (
	"fmt"
	"slices"
	"testing"
)

func TestParseAndFormat(t *testing.T) {
	tests := []struct {
		input      string
		mac, other string
		chord      Chord
		defaultMod bool
	}{
		{"mOd+SHIFT+p", "⇧⌘P", "Ctrl+Shift+P", Chord{{Shift, "p"}}, true},
		{"CONTROL+oPTiOn+Shift+Command+enTeR", "⌃⌥⇧⌘↵", "Ctrl+Alt+Shift+Win+Enter", Chord{{Ctrl | Alt | Shift | Meta, "enter"}}, false},
		{"Ctrl+F24 f1", "⌃F24 F1", "Ctrl+F24 F1", Chord{{Ctrl, "f24"}, {0, "f1"}}, false},
		{"SUPER+TAB WiN+Escape", "⌘⇥ ⌘⎋", "Win+Tab Win+Esc", Chord{{Meta, "tab"}, {Meta, "escape"}}, false},
		{"cMd+Left META+RIGHT", "⌘← ⌘→", "Win+← Win+→", Chord{{Meta, "left"}, {Meta, "right"}}, false},
		{"control+Up opt+DOWN", "⌃↑ ⌥↓", "Ctrl+↑ Alt+↓", Chord{{Ctrl, "up"}, {Alt, "down"}}, false},
		{"ALT+Backspace Shift+Delete", "⌥⌫ ⇧⌦", "Alt+Backspace Shift+Delete", Chord{{Alt, "backspace"}, {Shift, "delete"}}, false},
		{"down up", "↓ ↑", "↓ ↑", Chord{{0, "down"}, {0, "up"}}, false},
		{"left right", "← →", "← →", Chord{{0, "left"}, {0, "right"}}, false},
		{"backspace delete", "⌫ ⌦", "Backspace Delete", Chord{{0, "backspace"}, {0, "delete"}}, false},
		{"enter", "↵", "Enter", Chord{{0, "enter"}}, false},
		{"home END", "Home End", "Home End", Chord{{0, "home"}, {0, "end"}}, false},
		{"PageUp PAGEdown", "PageUp PageDown", "PageUp PageDown", Chord{{0, "pageup"}, {0, "pagedown"}}, false},
		{"space INSERT", "Space Insert", "Space Insert", Chord{{0, "space"}, {0, "insert"}}, false},
		{"  ctrl+k   s  ", "⌃K S", "Ctrl+K S", Chord{{Ctrl, "k"}, {0, "s"}}, false},
		{"ctrl ctrl+up", "⌃ ⌃↑", "Ctrl Ctrl+↑", Chord{{Ctrl, ""}, {Ctrl, "up"}}, false},
		{"Opt alt+down", "⌥ ⌥↓", "Alt Alt+↓", Chord{{Alt, ""}, {Alt, "down"}}, false},
		{"shift ctrl+shift+home", "⇧ ⌃⇧Home", "Shift Ctrl+Shift+Home", Chord{{Shift, ""}, {Ctrl | Shift, "home"}}, false},
		{"shift shift", "⇧ ⇧", "Shift Shift", Chord{{Shift, ""}, {Shift, ""}}, false},
		{"  SHIFT   Shift  ", "⇧ ⇧", "Shift Shift", Chord{{Shift, ""}, {Shift, ""}}, false},
		{"⇧ shift", "⇧ ⇧", "Shift Shift", Chord{{Shift, ""}, {Shift, ""}}, false},
	}
	for _, goos := range []string{"darwin", "windows", "linux"} {
		t.Run(goos, func(t *testing.T) {
			for _, tt := range tests {
				want := slices.Clone(tt.chord)
				label, mod := tt.other, Ctrl
				if goos == "darwin" {
					label, mod = tt.mac, Meta
				}
				if tt.defaultMod {
					want[0].Mods |= mod
				}
				checkParseAndFormat(t, tt.input, goos, want, label)
			}
		})
	}
}

func TestParseAndFormatModTap(t *testing.T) {
	for _, tt := range []struct {
		goos, label string
		mod         Mods
	}{
		{"darwin", "⌘ ⌘↑", Meta},
		{"windows", "Ctrl Ctrl+↑", Ctrl},
		{"linux", "Ctrl Ctrl+↑", Ctrl},
	} {
		checkParseAndFormat(t, "mod mod+up", tt.goos, Chord{{tt.mod, ""}, {tt.mod, "up"}}, tt.label)
	}
}

func checkParseAndFormat(t *testing.T, keys, goos string, want Chord, label string) {
	t.Helper()
	chord := mustParse(t, keys, goos)
	if !slices.Equal(chord, want) {
		t.Fatalf("Parse(%q, %s) = %v, want %v", keys, goos, chord, want)
	}
	if got := Format(chord, goos); got != label {
		t.Fatalf("Format(%v, %s) = %q, want %q", chord, goos, got, label)
	}
	if got := mustParse(t, label, goos); !slices.Equal(got, want) {
		t.Fatalf("Parse(display %q, %s) = %v, want %v", label, goos, got, want)
	}
}

func TestParseCodeRange(t *testing.T) {
	for _, code := range "0123456789`-=[]\\;',./" {
		checkParseAndFormat(t, string(code), "linux", Chord{{0, string(code)}}, string(code))
	}
	for i := 1; i <= 24; i++ {
		checkParseAndFormat(t, fmt.Sprintf("f%d", i), "darwin", Chord{{0, fmt.Sprintf("f%d", i)}}, fmt.Sprintf("F%d", i))
	}
}

func TestParseRejectsInvalidKeys(t *testing.T) {
	for _, input := range []string{
		"", " \t ", "a b c", "ctrl+ctrl+a", "ctrl+control+a", "meta+super+a", "alt+opt+a", "shift+shift+a",
		"⌘cmd+p", "⌥⌥p", "alt+", "+a", "ctrl++a", "ctrl+plus", "+", "ctrl++", "ctrl +a", "Hyper+p", "ctrl",
		"zz", "ctrl+return", "f0", "f25", "f01", "num1", "!", "ctrl+ä",
		"⌃", "ctrl+alt ctrl+alt+up", "⌃⌥ ⌃⌥↑", "ctrl alt+up", "ctrl up", "mod ctrl+up", "ctrl ctrl", "ctrl+up ctrl",
		"⌃ ⌃", "ctrl+ ctrl+up", "⌃+ ⌃↑", "⌃ctrl ⌃↑",
		"shift", "⇧", "shift+shift", "shift+shift shift", "ctrl+shift shift", "shift ctrl+shift",
		"shift shift shift", "shift+a shift", "alt alt", "meta meta",
	} {
		if got, err := Parse(input, "darwin"); err == nil || got != nil {
			t.Errorf("Parse(%q) = (%v, %v), want nil chord and error", input, got, err)
		}
	}
	for _, tt := range []struct{ keys, goos string }{{"mod+meta+a", "darwin"}, {"mod+ctrl+a", "windows"}, {"control+mod+a", "linux"}} {
		if _, err := Parse(tt.keys, tt.goos); err == nil {
			t.Errorf("Parse(%q, %s) accepted duplicate platform modifier", tt.keys, tt.goos)
		}
	}
}

func mustParse(t *testing.T, keys, goos string) Chord {
	t.Helper()
	chord, err := Parse(keys, goos)
	if err != nil {
		t.Fatalf("Parse(%q, %s): %v", keys, goos, err)
	}
	return chord
}
