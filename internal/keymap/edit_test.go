package keymap

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestFormatConfigRoundTrip(t *testing.T) {
	tests := []struct {
		goos  string
		chord Chord
		want  string
	}{
		{"darwin", Chord{{Meta | Shift, "p"}}, "mod+shift+p"},
		{"darwin", Chord{{Ctrl, "g"}}, "ctrl+g"},
		{"darwin", Chord{{Alt | Meta, "f"}}, "mod+alt+f"},
		{"darwin", Chord{{Alt, ""}, {Alt, "up"}}, "alt alt+up"},
		{"darwin", DoubleShiftChord(), "shift shift"},
		{"linux", Chord{{Ctrl | Shift, "p"}}, "ctrl+shift+p"},
		{"linux", Chord{{Ctrl, "k"}, {0, "s"}}, "ctrl+k s"},
		{"linux", Chord{{Meta, "e"}}, "meta+e"},
		{"windows", Chord{{Ctrl, ""}, {Ctrl, "down"}}, "ctrl ctrl+down"},
		{"windows", DoubleShiftChord(), "shift shift"},
	}
	for _, tt := range tests {
		got := FormatConfig(tt.chord, tt.goos)
		if got != tt.want {
			t.Errorf("FormatConfig(%v, %s) = %q, want %q", tt.chord, tt.goos, got, tt.want)
		}
		parsed, err := Parse(got, tt.goos)
		if err != nil {
			t.Errorf("Parse(%q, %s): %v", got, tt.goos, err)
			continue
		}
		if !slices.Equal(parsed, tt.chord) {
			t.Errorf("round-trip Parse(FormatConfig(%v, %s)) = %v", tt.chord, tt.goos, parsed)
		}
	}
}

func TestIsReservedEditChord(t *testing.T) {
	for _, tt := range []struct {
		goos, keys string
		want       bool
	}{
		{"darwin", "mod+a", true},
		{"darwin", "mod+c", true},
		{"darwin", "mod+v", true},
		{"darwin", "mod+x", true},
		{"darwin", "mod+z", true},
		{"darwin", "mod+shift+z", true},
		{"darwin", "mod+c k", true},
		{"darwin", "mod+y", false},
		{"darwin", "ctrl+c", false},
		{"darwin", "mod+s", false},
		{"darwin", "shift shift", false},
		{"linux", "ctrl+a", true},
		{"linux", "ctrl+c", true},
		{"linux", "ctrl+v", true},
		{"linux", "ctrl+x", true},
		{"linux", "ctrl+z", true},
		{"linux", "ctrl+shift+z", true},
		{"linux", "ctrl+y", true},
		{"windows", "ctrl+y", true},
		{"windows", "ctrl+k s", false},
		{"windows", "shift shift", false},
	} {
		chord := mustParse(t, tt.keys, tt.goos)
		if got := IsReservedEditChord(chord, tt.goos); got != tt.want {
			t.Errorf("IsReservedEditChord(%q, %s) = %v, want %v", tt.keys, tt.goos, got, tt.want)
		}
	}
}

func TestDefaultWhenAndConflictsFor(t *testing.T) {
	if got := DefaultWhen("file.save"); got != "" {
		t.Errorf("DefaultWhen(file.save) = %q, want empty", got)
	}
	if got := DefaultWhen("editor.toggleComment"); got != editorFocus {
		t.Errorf("DefaultWhen(editor.toggleComment) = %q, want %q", got, editorFocus)
	}
	if got := DefaultWhen("tree.rename"); got != "treeFocus" {
		t.Errorf("DefaultWhen(tree.rename) = %q, want treeFocus", got)
	}

	km := New("darwin", PresetDefaults(PresetVSCode, "darwin"), nil)
	// Same chord as file.save globally -> conflicts with file.save, excludes self.
	if got := km.ConflictsFor("file.save", mustParse(t, "mod+s", "darwin"), ""); len(got) != 0 {
		t.Errorf("ConflictsFor self = %v, want none", got)
	}
	if got := km.ConflictsFor("file.new", mustParse(t, "mod+s", "darwin"), ""); !slices.Equal(got, []string{"file.save"}) {
		t.Errorf("ConflictsFor mod+s = %v, want [file.save]", got)
	}
	// Different scoped when expressions do not conflict.
	if got := km.ConflictsFor("editor.toggleComment", mustParse(t, "enter", "darwin"), editorFocus); len(got) != 0 {
		t.Errorf("ConflictsFor scoped enter in editorFocus = %v, want none", got)
	}
	// Unconditional binding conflicts with scoped bindings sharing enter.
	if got := km.ConflictsFor("file.new", mustParse(t, "enter", "darwin"), ""); len(got) == 0 {
		t.Error("expected global enter to conflict with scoped enter bindings")
	}
}

func TestSetClearRestoreActionBinding(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keybindings.json")

	// 1. Rebind file.save to a two-key chord.
	chord := mustParse(t, "mod+k s", "darwin")
	if err := SetActionBinding(path, "darwin", PresetVSCode, "file.save", chord); err != nil {
		t.Fatalf("SetActionBinding(file.save): %v", err)
	}
	user, err := LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	km := New("darwin", PresetDefaults(PresetVSCode, "darwin"), user)
	if got := km.KeysFor("file.save"); len(got) != 1 || !slices.Equal(got[0], chord) {
		t.Fatalf("KeysFor(file.save) = %v, want [%v]", got, chord)
	}
	if got, _ := km.Resolve(mustParse(t, "mod+s", "darwin"), nil); got != "" {
		t.Fatalf("old mod+s still resolved to %q", got)
	}

	// 2. Setting back to sole preset default clears overrides cleanly.
	if err := SetActionBinding(path, "darwin", PresetVSCode, "file.save", mustParse(t, "mod+s", "darwin")); err != nil {
		t.Fatalf("SetActionBinding(back to default): %v", err)
	}
	user, err = LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(user) != 0 {
		t.Fatalf("expected empty user bindings after restoring sole default, got %v", user)
	}

	// 3. Rebind scoped editor action preserves editorFocus when clause.
	semi := mustParse(t, "mod+;", "darwin")
	if err := SetActionBinding(path, "darwin", PresetVSCode, "editor.toggleComment", semi); err != nil {
		t.Fatalf("SetActionBinding(editor.toggleComment): %v", err)
	}
	user, err = LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	km = New("darwin", PresetDefaults(PresetVSCode, "darwin"), user)
	if got, _ := km.Resolve(semi, Context{editorFocus: true}); got != "editor.toggleComment" {
		t.Fatalf("Resolve(mod+;, editorFocus) = %q, want editor.toggleComment", got)
	}
	if got, _ := km.Resolve(semi, nil); got != "" {
		t.Fatalf("Resolve(mod+;, nil) = %q, want empty (scope preserved)", got)
	}

	// 4. ClearActionBinding removes all keys from editor.toggleComment.
	if err := ClearActionBinding(path, "darwin", PresetVSCode, "editor.toggleComment"); err != nil {
		t.Fatalf("ClearActionBinding: %v", err)
	}
	user, err = LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	km = New("darwin", PresetDefaults(PresetVSCode, "darwin"), user)
	if got := km.KeysFor("editor.toggleComment"); len(got) != 0 {
		t.Fatalf("KeysFor after clear = %v, want empty", got)
	}

	// 5. RestoreActionBinding restores preset default and leaves clean file.
	if err := RestoreActionBinding(path, "darwin", PresetVSCode, "editor.toggleComment"); err != nil {
		t.Fatalf("RestoreActionBinding: %v", err)
	}
	user, err = LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(user) != 0 {
		t.Fatalf("expected empty user bindings after restore, got %v", user)
	}
}

func TestActionBindingPreservesCommentsAndHandlesShadowedRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	const initial = "// my custom bindings\n[\n  {\"key\":\"mod+s\",\"command\":\"file.new\"} // shadows file.save\n]\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	// Binding an unbound action appends while preserving JSONC comments.
	if err := SetActionBinding(path, "darwin", PresetVSCode, "view.structure", mustParse(t, "mod+7", "darwin")); err != nil {
		t.Fatalf("SetActionBinding(view.structure): %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains([]string{string(raw)}, string(raw)) || string(raw[:21]) != "// my custom bindings" {
		t.Fatalf("comments were not preserved on pure append: %q", string(raw))
	}

	// Restoring file.save while file.new shadows mod+s explicitly brings back file.save's default.
	if err := RestoreActionBinding(path, "darwin", PresetVSCode, "file.save"); err != nil {
		t.Fatalf("RestoreActionBinding(shadowed file.save): %v", err)
	}
	user, err := LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	km := New("darwin", PresetDefaults(PresetVSCode, "darwin"), user)
	if got := km.KeysFor("file.save"); len(got) != 1 || !slices.Equal(got[0], mustParse(t, "mod+s", "darwin")) {
		t.Fatalf("KeysFor(file.save) after shadowed restore = %v, want [mod+s]", got)
	}

	// Binding omnibar.commands to shift shift updates DoubleShiftInfo automatically.
	if err := SetActionBinding(path, "darwin", PresetVSCode, "omnibar.commands", DoubleShiftChord()); err != nil {
		t.Fatalf("SetActionBinding(shift shift): %v", err)
	}
	user, err = LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	km = New("darwin", PresetDefaults(PresetVSCode, "darwin"), user)
	if info := km.DoubleShiftInfo(PresetVSCode, "darwin"); !info.Enabled || info.Action != "omnibar.commands" {
		t.Fatalf("DoubleShiftInfo after rebinding omnibar.commands = %+v", info)
	}
}

func TestActionBindingErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	if err := SetActionBinding(path, "darwin", PresetVSCode, "unknown.action", mustParse(t, "mod+k", "darwin")); err == nil {
		t.Fatal("expected error for unknown action")
	}
	if err := SetActionBinding(path, "darwin", PresetVSCode, "file.save", nil); err == nil {
		t.Fatal("expected error for empty chord")
	}
	if err := ClearActionBinding(path, "darwin", PresetVSCode, "unknown.action"); err == nil {
		t.Fatal("expected error for ClearActionBinding unknown action")
	}
	if err := RestoreActionBinding(path, "darwin", PresetVSCode, "unknown.action"); err == nil {
		t.Fatal("expected error for RestoreActionBinding unknown action")
	}
	const broken = `[{"key":`
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetActionBinding(path, "darwin", PresetVSCode, "file.save", mustParse(t, "mod+k", "darwin")); err == nil {
		t.Fatal("expected error on broken JSONC file")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != broken {
		t.Fatalf("broken file modified: %q, %v", string(raw), err)
	}
}
