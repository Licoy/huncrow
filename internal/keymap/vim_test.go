package keymap

import "testing"

func TestVimControlWhitelist(t *testing.T) {
	for _, tc := range []struct {
		code string
		want VimControlCommand
	}{{"r", VimRedo}, {"d", VimHalfDown}, {"u", VimHalfUp}, {"x", 0}, {"", 0}} {
		for mods := Mods(0); mods <= Ctrl|Alt|Shift|Meta; mods++ {
			want := tc.want
			if mods != Ctrl {
				want = 0
			}
			key := Key{Mods: mods, Code: tc.code}
			if got, ok := VimControl(key); got != want || ok != (want != 0) {
				t.Errorf("VimControl(%+v) = %v, %v, want %v", key, got, ok, want)
			}
		}
	}
}

func TestVimEditorAction(t *testing.T) {
	for _, name := range []string{"editor.definition", "editor.implementation", "editor.references", "editor.peekDefinition", "editor.peekImplementation", "editor.toggleComment"} {
		if !VimEditorAction(name) {
			t.Errorf("registered editor action %q rejected", name)
		}
	}
	for _, name := range []string{"", "terminal.new", "file.save", "editor.", "editor.unknown", "Editor.definition"} {
		if VimEditorAction(name) {
			t.Errorf("invalid mapping target %q accepted", name)
		}
	}
}
