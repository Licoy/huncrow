package keymap

import (
	"reflect"
	"slices"
	"testing"
)

func TestResolveWhen(t *testing.T) {
	tests := []struct {
		when string
		ctx  Context
		want bool
	}{
		{"", nil, true},
		{" \t ", nil, true},
		{"missing", Context{"other": true}, false},
		{"!missing", nil, true},
		{"!terminal", Context{"terminal": true}, false},
		{" editor.active_2 ", Context{"editor.active_2": true}, true},
		{"a || b && c", Context{"a": true}, true},
		{"a || b && c", Context{"b": true}, false},
		{"(a || b) && c", Context{"a": true}, false},
		{"(a || b) && c", Context{"b": true, "c": true}, true},
		{"!a && b", nil, false},
		{"!(a && b)", Context{"a": true}, true},
		{"!!(a || b)", Context{"b": true}, true},
		{"a && b && c || x || y", Context{"a": true, "b": true, "y": true}, true},
		{"a && b && c || x || y", Context{"a": true, "b": true}, false},
	}
	for _, tt := range tests {
		keymap := New("linux", []Binding{{"file.save", "ctrl+s", tt.when}}, nil)
		if warnings := keymap.Warnings(); len(warnings) != 0 {
			t.Fatalf("New with When %q: %v", tt.when, warnings)
		}
		if action, pending := keymap.Resolve(mustParse(t, "ctrl+s", "linux"), tt.ctx); (action == "file.save") != tt.want || pending {
			t.Errorf("When %q with %v resolved (%q, %t), want match=%t", tt.when, tt.ctx, action, pending, tt.want)
		}
	}
}

func TestResolveSequencePriority(t *testing.T) {
	keymap := New("linux", []Binding{
		{"file.save", "ctrl+k", "single"},
		{"file.saveAll", "ctrl+k s", "editor"},
		{"folder.open", "ctrl+k ctrl+o", "files && !terminal"},
	}, []Binding{
		{"file.new", "CONTROL+K S", "alternate"},
		{"tab.close", "ctrl+k s", "alternate"},
	})
	for _, tt := range []struct {
		keys    string
		ctx     Context
		action  string
		pending bool
	}{
		{"ctrl+k", nil, "", false},
		{"ctrl+k", Context{"editor": true}, "", true},
		{"ctrl+k", Context{"files": true}, "", true},
		{"ctrl+k", Context{"files": true, "terminal": true}, "", false},
		{"ctrl+k", Context{"single": true, "editor": true, "alternate": true}, "file.save", false},
		{"ctrl+k s", nil, "", false},
		{"ctrl+k s", Context{"editor": true}, "file.saveAll", false},
		{"ctrl+k s", Context{"editor": true, "alternate": true}, "tab.close", false},
		{"ctrl+k ctrl+o", Context{"files": true}, "folder.open", false},
		{"ctrl+k ctrl+o", Context{"files": true, "terminal": true}, "", false},
		{"ctrl+k x", Context{"editor": true}, "", false},
		{"s", Context{"editor": true}, "", false},
	} {
		if got, pending := keymap.Resolve(mustParse(t, tt.keys, "linux"), tt.ctx); got != tt.action || pending != tt.pending {
			t.Errorf("Resolve(%q, %v) = (%q, %t), want (%q, %t)", tt.keys, tt.ctx, got, pending, tt.action, tt.pending)
		}
	}
	if action, pending := keymap.Resolve(nil, Context{"single": true, "editor": true}); action != "" || pending {
		t.Errorf("Resolve(nil) = (%q, %t)", action, pending)
	}
}

func TestResolveModifierTap(t *testing.T) {
	const action = "editor.addCursorAbove"
	defaults := []Binding{{action, "ctrl ctrl+up", editorFocus}}
	user := []Binding{{Action: "-" + action}}
	active := New("linux", defaults, nil)
	removed := New("linux", defaults, user)
	preset := New("linux", PresetDefaults(PresetJetBrains, "linux"), user)
	focused := Context{editorFocus: true}
	prefix := Chord{{Mods: Ctrl}}
	full := mustParse(t, defaults[0].Keys, "linux")
	for _, tt := range []struct {
		name    string
		keymap  *Keymap
		keys    Chord
		ctx     Context
		action  string
		pending bool
	}{
		{"active prefix", active, prefix, focused, "", true},
		{"complete sequence", active, full, focused, action, false},
		{"unbound modifier", active, Chord{{Mods: Alt}}, focused, "", false},
		{"prefix outside scope", active, prefix, nil, "", false},
		{"sequence outside scope", active, full, nil, "", false},
		{"removed prefix", removed, prefix, focused, "", false},
		{"removed sequence", removed, full, focused, "", false},
		{"shared prefix after removal", preset, prefix, focused, "", true},
		{"remaining preset sequence", preset, mustParse(t, "ctrl ctrl+down", "linux"), focused, "editor.addCursorBelow", false},
	} {
		if got, pending := tt.keymap.Resolve(tt.keys, tt.ctx); got != tt.action || pending != tt.pending {
			t.Errorf("%s: Resolve(%v, %v) = (%q, %t), want (%q, %t)", tt.name, tt.keys, tt.ctx, got, pending, tt.action, tt.pending)
		}
	}
}

func TestUserOverridesAndRemovals(t *testing.T) {
	defaults := []Binding{
		{"file.save", "ctrl+s", ""},
		{"file.save", "alt+s", "editor"},
		{"file.save", "alt+s", "terminal"},
		{"file.new", "ctrl+n", "editor"},
		{"file.new", "ctrl+n", "terminal"},
		{"editor.find", "ctrl+n", " editor "},
		{"folder.open", "ctrl+o", ""},
		{"folder.open", "ctrl+k ctrl+o", "files"},
		{"tab.close", "ctrl+w", ""},
	}
	user := []Binding{
		{"editor.find", "CONTROL+S", ""},
		{"editor.definition", "ctrl+s", ""},
		{"file.new", "alt+n", ""},
		{"editor.replace", "ctrl+n", "editor"},
		{"-file.save", "ALT+S", ""},
		{"-folder.open", "", ""},
		{"-file.new", "alt+n", ""},
		{"tab.close", " \t ", ""},
	}
	keymap := New("linux", defaults, user)
	if warnings := keymap.Warnings(); len(warnings) != 0 {
		t.Errorf("Warnings = %v, want none", warnings)
	}
	want := append([]Binding{defaults[4], defaults[5], defaults[8]}, user[:4]...)
	if got := keymap.Bindings(); !slices.Equal(got, want) {
		t.Errorf("Bindings = %v, want %v", got, want)
	}
	keys := keymap.KeysFor("file.new")
	if expected := []Chord{{{Ctrl, "n"}}, {{Alt, "n"}}}; !reflect.DeepEqual(keys, expected) {
		t.Errorf("KeysFor(file.new) = %v, want %v", keys, expected)
	}
	if keys := keymap.KeysFor("folder.open"); keys != nil {
		t.Errorf("KeysFor(folder.open) = %#v, want nil", keys)
	}
}

func TestNewWarnings(t *testing.T) {
	defaults := []Binding{
		{"file.save", "ctrl+s", ""},
		{"file.new", "f25", ""},
		{"unknown", "alt+n", ""},
		{"unknown", "", "treeFocus"},
		{"tree.newFile", "", "(treeFocus"},
	}
	user := []Binding{
		{"-unknown", "", ""},
		{"editor.find", "ctrl+", ""},
		{"-file.save", "", "(missing"},
		{"settings.open", "ctrl+,", ""},
	}
	keymap := New("linux", defaults, user)
	warnings := keymap.Warnings()
	bindings := []Binding{defaults[1], defaults[2], defaults[3], defaults[4], user[0], user[1], user[2]}
	indices := []int{1, 2, 3, 4, 0, 1, 2}
	if len(warnings) != len(bindings) {
		t.Fatalf("Warnings = %v, want %d warnings", warnings, len(bindings))
	}
	for i, warning := range warnings {
		if warning.Index != indices[i] || warning.Binding != bindings[i] || warning.Err == nil {
			t.Errorf("Warnings[%d] = %#v, want index %d, binding %v and error", i, warning, indices[i], bindings[i])
		}
	}
	if got := keymap.Bindings(); !slices.Equal(got, []Binding{defaults[0], user[3]}) {
		t.Errorf("Bindings = %v, want valid default and final user binding", got)
	}
}

func TestWhenRejectsInvalidSyntax(t *testing.T) {
	for _, expression := range []string{
		"!", "a & b", "a | b", "a &&", "a ||", "&& b", "()", "(a", "a)", "a b", "a || || b", "a &&& b", "a-b", "a && (b || )",
	} {
		keymap := New("linux", nil, []Binding{{"file.save", "ctrl+s", expression}})
		if warnings := keymap.Warnings(); len(warnings) != 1 || warnings[0].Err == nil || len(keymap.Bindings()) != 0 {
			t.Errorf("When %q: warnings=%v bindings=%v, want one error and no bindings", expression, warnings, keymap.Bindings())
		}
	}
}

func TestConflicts(t *testing.T) {
	bindings := []Binding{
		{"file.save", "ctrl+k", "editor"},
		{"editor.find", "CONTROL+K", ""},
		{"file.new", "ctrl+k", " editor "},
		{"tab.close", "ctrl+k", "!editor"},
		{"folder.open", "ctrl+k ctrl+o", ""},
		{"view.git", "ctrl+g", "workspace"},
		{"omnibar.line", "ctrl+g", "editor"},
		{"panel.left", "ctrl+b", ""},
		{"panel.bottom", "ctrl+b", ""},
		{"view.files", "ctrl+e", "workspace"},
		{"view.search", "ctrl+e", "workspace"},
	}
	keymap := New("linux", nil, bindings)
	want := [][]Binding{
		{bindings[0], bindings[1]},
		{bindings[1], bindings[2]},
		{bindings[1], bindings[3]},
		{bindings[7], bindings[8]},
		{bindings[9], bindings[10]},
	}
	if got := keymap.Conflicts(); !reflect.DeepEqual(got, want) {
		t.Errorf("Conflicts = %v, want %v", got, want)
	}
}

func TestScopedEnterConflictsWithUnconditionalBinding(t *testing.T) {
	global := Binding{"file.save", "ENTER", ""}
	keymap := New("darwin", Defaults("darwin"), []Binding{global})
	want := [][]Binding{
		{{"editor.find", "mod+f", ""}, {"git.log.focusFilter", "mod+f", "gitLogFocus"}},
		{{"tree.rename", "enter", "treeFocus"}, global},
		{{"git.showChangesDiff", "enter", "gitChangesFocus"}, global},
		{{"ai.send", "enter", "aiInputFocus"}, global},
	}
	if got := keymap.Conflicts(); !reflect.DeepEqual(got, want) {
		t.Errorf("Conflicts = %v, want %v", got, want)
	}
}

func TestModifierTapConflicts(t *testing.T) {
	above := Binding{"editor.addCursorAbove", "ctrl ctrl+up", editorFocus}
	single := Binding{"editor.selectLarger", "ctrl+up", editorFocus}
	duplicate := Binding{"editor.find", "Ctrl Ctrl+↑", editorFocus}
	keymap := New("linux", nil, []Binding{above, single, duplicate})
	if warnings := keymap.Warnings(); len(warnings) != 0 {
		t.Fatalf("Warnings = %v, want none", warnings)
	}
	if got, want := keymap.Conflicts(), [][]Binding{{above, duplicate}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Conflicts = %v, want %v", got, want)
	}
}

func TestPassToAppUsesActiveBindings(t *testing.T) {
	keymap := New("linux", Defaults("linux"), []Binding{
		{"editor.find", "ctrl+p", ""},
		{"-view.files", "", ""},
		{"panel.left", "alt+b", "terminal"},
		{"settings.open", "ctrl+k alt+o", ""},
		{"settings.open", "ctrl ctrl+up", ""},
	})
	for _, tt := range []struct {
		keys string
		want bool
	}{
		{"ctrl+p", false}, {"ctrl+shift+e", false}, {"alt+b", true}, {"ctrl+b", true},
		{"ctrl+k", false}, {"ctrl+k alt+o", false}, {"ctrl+,", true}, {"ctrl ctrl+up", false},
		{"shift shift", true},
	} {
		if got := keymap.PassToApp(mustParse(t, tt.keys, "linux")); got != tt.want {
			t.Errorf("PassToApp(%q) = %t, want %t", tt.keys, got, tt.want)
		}
	}
	if keymap.PassToApp(Chord{{Mods: Ctrl}}) {
		t.Error("PassToApp(Ctrl tap) = true, want false")
	}
	rebound := New("linux", Defaults("linux"), []Binding{{"editor.find", DoubleShiftKeys, ""}})
	if rebound.PassToApp(DoubleShiftChord()) {
		t.Error("PassToApp(shift shift -> editor.find) = true, want false")
	}
	disabled := New("linux", Defaults("linux"), []Binding{{"-omnibar.files", DoubleShiftKeys, ""}})
	if disabled.PassToApp(DoubleShiftChord()) {
		t.Error("PassToApp(disabled shift shift) = true, want false")
	}
}

func TestKeymapCopies(t *testing.T) {
	defaults := []Binding{{"file.save", "ctrl+s", ""}}
	user := []Binding{{"editor.find", "ctrl+s", "editor"}, {"unknown", "alt+x", ""}}
	keymap := New("linux", defaults, user)
	want := []Binding{defaults[0], user[0]}
	warned := user[1]
	defaults[0], user[0], user[1] = Binding{}, Binding{}, Binding{}
	keymap.Bindings()[0] = Binding{}
	keymap.Conflicts()[0][0] = Binding{}
	keymap.Warnings()[0] = Warning{}
	keymap.KeysFor("file.save")[0][0] = Key{Code: "x"}
	if got := keymap.Bindings(); !slices.Equal(got, want) {
		t.Errorf("mutations changed bindings to %v, want %v", got, want)
	}
	if got := keymap.Conflicts(); !reflect.DeepEqual(got, [][]Binding{want}) {
		t.Errorf("mutations changed conflicts to %v, want [%v]", got, want)
	}
	if warnings := keymap.Warnings(); len(warnings) != 1 || warnings[0].Binding != warned || warnings[0].Err == nil {
		t.Errorf("mutations changed warnings to %v", warnings)
	}
	if got := keymap.KeysFor("file.save"); !reflect.DeepEqual(got, []Chord{{{Ctrl, "s"}}}) {
		t.Errorf("mutations changed file.save keys to %v", got)
	}
}
