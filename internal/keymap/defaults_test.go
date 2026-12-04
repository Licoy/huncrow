package keymap

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDefaults(t *testing.T) {
	want := []struct {
		action, mac, other, when string
		passes                   bool
	}{
		{"omnibar.files", "mod+p", "ctrl+p", "", true},
		{"omnibar.commands", "mod+shift+p", "ctrl+shift+p", "", true},
		{"omnibar.symbols", "mod+shift+o", "ctrl+shift+o", "", false},
		{"omnibar.line", "ctrl+g", "ctrl+g", "", false},
		{"file.save", "mod+s", "ctrl+s", "", false},
		{"file.saveAs", "shift+mod+s", "ctrl+shift+s", "", false},
		{"file.saveAll", "alt+mod+s", "ctrl+k s", "", false},
		{"tab.close", "mod+w", "ctrl+w", "", false},
		{"file.new", "mod+n", "ctrl+n", "", false},
		{"window.new", "mod+shift+n", "ctrl+shift+n", "", false},
		{"folder.open", "mod+o", "ctrl+k ctrl+o", "", false},
		{"project.openRecent", "ctrl+r", "ctrl+r", "", false},
		{"view.files", "mod+shift+e", "ctrl+shift+e", "", true},
		{"view.search", "mod+shift+f", "ctrl+shift+f", "", true},
		{"view.git", "ctrl+shift+g", "ctrl+shift+g", "", true},
		{"view.structure", "", "", "", true},
		{"panel.left", "mod+b", "ctrl+b", "", true},
		{"panel.bottom", "mod+j", "ctrl+j", "", true},
		{"terminal.toggle", "ctrl+`", "ctrl+`", "", true},
		{"terminal.new", "ctrl+shift+`", "ctrl+shift+`", "", true},
		{"terminal.next", "mod+shift+]", "ctrl+pagedown", "terminalFocus", true},
		{"terminal.previous", "mod+shift+[", "ctrl+pageup", "terminalFocus", true},
		{"editor.find", "mod+f", "ctrl+f", "", false},
		{"editor.replace", "alt+mod+f", "ctrl+h", "", false},
		{"editor.split", `mod+\`, `ctrl+\`, "", false},
		{"editor.moveToOtherGroup", "", "", "", false},
		{"editor.focusOtherGroup", "", "", "", false},
		{"nav.back", "ctrl+-", "alt+left", "", false},
		{"nav.forward", "ctrl+shift+-", "alt+right", "", false},
		{"editor.suggest", "ctrl+space", "ctrl+space", "", false},
		{"editor.definition", "f12", "f12", "", false},
		{"git.commit", "mod+enter", "ctrl+enter", "gitCommitFocus", false},
		{"settings.open", "mod+,", "ctrl+,", "", true},
		{"tree.rename", "enter", "f2", "treeFocus", false},
		{"tree.open", "mod+down", "enter", "treeFocus", false},
		{"tree.delete", "mod+backspace", "delete", "treeFocus", false},
		{"tree.newFile", "", "", "treeFocus", false},
		{"tree.newFolder", "", "", "treeFocus", false},
		{"tree.collapseAll", "", "", "treeFocus", false},
		{"shell.installCommand", "", "", "", false},
		{"shell.uninstallCommand", "", "", "", false},
	}
	if actions := Actions(); len(actions) < len(want) {
		t.Fatalf("Actions length = %d, want at least %d", len(actions), len(want))
	} else {
		for i, expected := range want {
			if actions[i] != expected.action {
				t.Errorf("Actions[%d] = %q, want %q", i, actions[i], expected.action)
			}
		}
	}
	for _, goos := range []string{"darwin", "windows", "linux"} {
		t.Run(goos, func(t *testing.T) {
			bindings := Defaults(goos)
			if len(bindings) < len(want) {
				t.Fatalf("Defaults length = %d, want at least %d", len(bindings), len(want))
			}
			if blank := (Binding{Action: "editor.toggleColumnSelection", When: "editorFocus"}); !slices.Contains(bindings, blank) {
				t.Errorf("Defaults(%q) missing unbound action %+v", goos, blank)
			}
			keymap := New(goos, bindings, nil)
			if len(keymap.Warnings()) != 0 || !onlyLogFindConflict(keymap.Conflicts()) {
				t.Errorf("invalid defaults: warnings=%v, conflicts=%v", keymap.Warnings(), keymap.Conflicts())
			}
			active := keymap.Bindings()
			wantActive := slices.DeleteFunc(slices.Clone(bindings), func(binding Binding) bool { return binding.Keys == "" })
			if !slices.Equal(active, wantActive) {
				t.Errorf("Bindings = %v, want %v", active, wantActive)
			}
			focused := Context{"gitCommitFocus": true, "treeFocus": true, "terminalFocus": true}
			if got, pending := keymap.Resolve(nil, focused); got != "" || pending {
				t.Errorf("Resolve(nil) = (%q, %v), want empty action and false", got, pending)
			}
			for i, tt := range want {
				keys := tt.other
				if goos == "darwin" {
					keys = tt.mac
				}
				if expected := (Binding{tt.action, keys, tt.when}); bindings[i] != expected {
					t.Errorf("Defaults[%d] = %v, want %v", i, bindings[i], expected)
				}
				if keys == "" {
					if got := keymap.KeysFor(tt.action); got != nil {
						t.Errorf("KeysFor(%q) = %v, want nil", tt.action, got)
					}
					continue
				}
				chord := mustParse(t, keys, goos)
				if got := keymap.PassToApp(chord); got != tt.passes {
					t.Errorf("PassToApp(%q) = %v, want %v", keys, got, tt.passes)
				}
				if got, pending := keymap.Resolve(chord, focused); got != tt.action || pending {
					t.Errorf("Resolve(%q) = (%q, %v), want (%q, false)", keys, got, pending, tt.action)
				}
				if tt.when == "treeFocus" || tt.when == "terminalFocus" {
					if got, pending := keymap.Resolve(chord, Context{tt.when: false}); got != "" || pending {
						t.Errorf("Resolve(%q) outside %s = (%q, %v), want empty action and false", keys, tt.when, got, pending)
					}
				}
			}
			checkStandardKeys(t, goos, active)
		})
	}
}

func TestLoadUserEditorGroupBindings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	data := `[
		{"key":"mod+alt+1","command":"editor.moveToOtherGroup"},
		{"key":"mod+alt+2","command":"editor.focusOtherGroup"}
	]`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	bindings, err := LoadUser(path)
	if err != nil {
		t.Fatal(err)
	}
	keymap := New("linux", Defaults("linux"), bindings)
	if warnings, conflicts := keymap.Warnings(), keymap.Conflicts(); len(warnings) != 0 || !onlyLogFindConflict(conflicts) {
		t.Fatalf("unexpected warnings=%v, conflicts=%v", warnings, conflicts)
	}
	for _, want := range []Binding{
		{Action: "editor.moveToOtherGroup", Keys: "mod+alt+1"},
		{Action: "editor.focusOtherGroup", Keys: "mod+alt+2"},
	} {
		chord := mustParse(t, want.Keys, "linux")
		if got := keymap.KeysFor(want.Action); len(got) != 1 || !slices.Equal(got[0], chord) {
			t.Errorf("KeysFor(%q) = %v, want [%v]", want.Action, got, chord)
		}
		if action, pending := keymap.Resolve(chord, nil); action != want.Action || pending {
			t.Errorf("Resolve(%q) = (%q, %v), want (%q, false)", want.Keys, action, pending, want.Action)
		}
		if keymap.PassToApp(chord) {
			t.Errorf("PassToApp(%q) = true, want false", want.Keys)
		}
	}
}

func checkStandardKeys(t *testing.T, goos string, bindings []Binding) {
	t.Helper()
	reservedKeys := []string{"mod+a", "mod+c", "mod+v", "mod+x", "mod+z", "mod+shift+z"}
	if goos != "darwin" {
		reservedKeys = append(reservedKeys, "ctrl+y")
	}
	for _, reserved := range reservedKeys {
		chord := mustParse(t, reserved, goos)
		for _, binding := range bindings {
			keys := mustParse(t, binding.Keys, goos)
			if slices.Equal(keys[:1], chord) && !(reserved == "mod+c" && binding.Action == "git.log.copyHash" && binding.When == "gitLogTableFocus") {
				t.Errorf("standard key %q begins default binding %+v", reserved, binding)
			}
		}
	}
}

// Editor Find remains globally available, with the Git log taking precedence in its own view.
func onlyLogFindConflict(conflicts [][]Binding) bool {
	return len(conflicts) == 1 && len(conflicts[0]) == 2 &&
		conflicts[0][0].Action == "editor.find" && conflicts[0][0].When == "" &&
		conflicts[0][1].Action == "git.log.focusFilter" && conflicts[0][1].When == "gitLogFocus"
}

func TestGitCommitMessageBindings(t *testing.T) {
	for _, preset := range Presets() {
		for _, goos := range []string{"darwin", "linux", "windows"} {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				km := New(goos, PresetDefaults(preset, goos), nil)
				history := km.KeysFor("git.commitMessageHistory")
				if preset == PresetJetBrains && goos != "darwin" {
					ctrlM := mustParse(t, "ctrl+m", goos)
					if len(history) != 1 || !slices.Equal(history[0], ctrlM) || km.PassToApp(ctrlM) {
						t.Fatalf("history bindings = %v, want Ctrl+M outside terminal", history)
					}
				} else if len(history) != 0 {
					t.Fatalf("history has an unexpected shortcut: %v", history)
				}
				for _, tc := range []struct{ key, action string }{
					{"alt+up", "git.commitMessagePrev"},
					{"alt+down", "git.commitMessageNext"},
				} {
					chord := mustParse(t, tc.key, goos)
					action, _ := km.Resolve(chord, Context{"gitCommitFocus": true})
					if action != tc.action {
						t.Errorf("Resolve(%q) in commit editor = %q, want %q", tc.key, action, tc.action)
					}
					if action, _ := km.Resolve(chord, nil); action == tc.action || km.PassToApp(chord) {
						t.Errorf("Resolve(%q) unexpectedly selects %q outside the commit editor", tc.key, tc.action)
					}
				}
				for _, conflicts := range km.Conflicts() {
					for _, binding := range conflicts {
						if strings.HasPrefix(binding.Action, "git.commitMessage") {
							t.Fatalf("new Git commit message shortcut conflict: %+v", conflicts)
						}
					}
				}
			})
		}
	}
}

func TestTerminalSwitchBindings(t *testing.T) {
	for _, preset := range Presets() {
		for _, goos := range []string{"darwin", "linux", "windows"} {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				km := New(goos, PresetDefaults(preset, goos), nil)
				nextKey, prevKey := "ctrl+pagedown", "ctrl+pageup"
				if goos == "darwin" {
					nextKey, prevKey = "mod+shift+]", "mod+shift+["
				}
				for _, tc := range []struct{ key, action string }{
					{nextKey, "terminal.next"},
					{prevKey, "terminal.previous"},
				} {
					chord := mustParse(t, tc.key, goos)
					if !km.PassToApp(chord) {
						t.Errorf("PassToApp(%q) = false, want true", tc.key)
					}
					if action, _ := km.Resolve(chord, Context{"terminalFocus": true}); action != tc.action {
						t.Errorf("Resolve(%q, terminalFocus) = %q, want %q", tc.key, action, tc.action)
					}
					if action, _ := km.Resolve(chord, nil); action != "" {
						t.Errorf("Resolve(%q, nil) = %q, want empty", tc.key, action)
					}
				}
				for _, group := range km.Conflicts() {
					for _, binding := range group {
						if binding.Action == "terminal.next" || binding.Action == "terminal.previous" {
							t.Fatalf("terminal switch shortcut conflict: %+v", group)
						}
					}
				}
			})
		}
	}
}

func TestDiffEditSourceBindings(t *testing.T) {
	for _, preset := range Presets() {
		for _, goos := range []string{"darwin", "linux", "windows"} {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				km := New(goos, PresetDefaults(preset, goos), nil)
				f4 := mustParse(t, "f4", goos)
				if km.PassToApp(f4) {
					t.Errorf("PassToApp(f4) = true, want false")
				}
				if action, pending := km.Resolve(f4, Context{"diffFocus": true}); action != "diff.editSource" || pending {
					t.Errorf("Resolve(f4, diffFocus) = (%q, %v), want (diff.editSource, false)", action, pending)
				}
				if action, _ := km.Resolve(f4, nil); action != "" {
					t.Errorf("Resolve(f4, nil) = %q, want empty", action)
				}

				modDown := mustParse(t, "mod+down", goos)
				wantModDown := ""
				if preset == PresetJetBrains {
					wantModDown = "diff.editSource"
				}
				if action, pending := km.Resolve(modDown, Context{"diffFocus": true}); action != wantModDown || pending {
					t.Errorf("Resolve(mod+down, diffFocus) = (%q, %v), want (%q, false)", action, pending, wantModDown)
				}
				if action, _ := km.Resolve(modDown, nil); action != "" {
					t.Errorf("Resolve(mod+down, nil) = %q, want empty", action)
				}

				for _, group := range km.Conflicts() {
					for _, binding := range group {
						if binding.Action == "diff.editSource" {
							t.Fatalf("diff.editSource shortcut conflict: %+v", group)
						}
					}
				}
			})
		}
	}
}

func TestDefaultActions(t *testing.T) {
	actions := Actions()
	if !slices.Contains(actions, "git.generateCommitMessage") {
		t.Fatal("Actions() missing git.generateCommitMessage")
	}
	seen := make(map[string]bool, len(actions))
	for _, action := range actions {
		if action == "" {
			t.Fatal("Actions() contains empty action ID")
		}
		if seen[action] {
			t.Errorf("duplicate default action %q", action)
		}
		seen[action] = true
		if known, _ := actionProperties(action); !known {
			t.Errorf("actionProperties(%q) = false, want true", action)
		}
	}
}

func TestActionCoverage(t *testing.T) {
	actions := Actions()
	for _, preset := range Presets() {
		for _, goos := range []string{"darwin", "linux", "windows"} {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				bindings := PresetDefaults(preset, goos)
				present := make(map[string]bool, len(actions))
				for _, b := range bindings {
					present[b.Action] = true
				}
				for _, action := range actions {
					if !present[action] {
						t.Errorf("PresetDefaults(%q, %q) missing action %q", preset, goos, action)
					}
				}
				km := New(goos, bindings, nil)
				if warnings := km.Warnings(); len(warnings) != 0 {
					t.Errorf("PresetDefaults(%q, %q) warnings = %v", preset, goos, warnings)
				}
				if conflicts := km.Conflicts(); !onlyLogFindConflict(conflicts) {
					t.Errorf("PresetDefaults(%q, %q) unexpected conflicts = %v", preset, goos, conflicts)
				}
			})
		}
	}
}

func TestGitCommitBindings(t *testing.T) {
	const actionID = "git.generateCommitMessage"
	for _, preset := range Presets() {
		for _, goos := range []string{"darwin", "linux", "windows"} {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				defaults := PresetDefaults(preset, goos)
				wantBlank := Binding{Action: actionID, Keys: "", When: ""}
				if !slices.Contains(defaults, wantBlank) {
					t.Fatalf("PresetDefaults(%q, %q) missing global unbound %+v", preset, goos, wantBlank)
				}
				km := New(goos, defaults, nil)
				if keys := km.KeysFor(actionID); len(keys) != 0 {
					t.Fatalf("KeysFor(%q) = %v, want unbound by default", actionID, keys)
				}
				if known, pass := actionProperties(actionID); !known || pass {
					t.Fatalf("actionProperties(%q) = (%v, %v), want (true, false)", actionID, known, pass)
				}
				userBindings := []Binding{{Action: actionID, Keys: "mod+alt+g"}}
				custom := New(goos, defaults, userBindings)
				if warnings := custom.Warnings(); len(warnings) != 0 {
					t.Fatalf("custom binding warnings = %v", warnings)
				}
				chord := mustParse(t, "mod+alt+g", goos)
				if got, pending := custom.Resolve(chord, nil); got != actionID || pending {
					t.Fatalf("Resolve(mod+alt+g, nil) = (%q, %v), want (%q, false)", got, pending, actionID)
				}
				if custom.PassToApp(chord) {
					t.Fatal("custom git.generateCommitMessage binding should not pass through terminal")
				}
			})
		}
	}
}

func TestCodeActionBindings(t *testing.T) {
	for _, preset := range Presets() {
		for _, goos := range []string{"darwin", "linux", "windows"} {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				km := New(goos, PresetDefaults(preset, goos), nil)

				wantKey := "ctrl+."
				if goos == "darwin" {
					wantKey = "mod+."
				}
				if preset == PresetJetBrains {
					wantKey = "alt+enter"
				}
				chord := mustParse(t, wantKey, goos)
				if km.PassToApp(chord) {
					t.Errorf("PassToApp(%q) = true, want false", wantKey)
				}
				if action, pending := km.Resolve(chord, Context{"editorFocus": true}); action != "editor.quickFix" || pending {
					t.Errorf("Resolve(%q, editorFocus) = (%q, %v), want (editor.quickFix, false)", wantKey, action, pending)
				}
				if action, pending := km.Resolve(chord, nil); action != "" || pending {
					t.Errorf("Resolve(%q, nil) = (%q, %v), want empty", wantKey, action, pending)
				}
				if keys := km.KeysFor("editor.organizeImports"); len(keys) != 0 {
					t.Errorf("KeysFor(editor.organizeImports) = %v, want no default shortcut", keys)
				}
				for _, group := range km.Conflicts() {
					for _, binding := range group {
						if binding.Action == "editor.quickFix" || binding.Action == "editor.organizeImports" {
							t.Fatalf("code action shortcut conflict: %+v", group)
						}
					}
				}
			})
		}
	}
}

func TestRemoteSSHActions(t *testing.T) {
	remoteActions := []string{
		"remote.ssh.connect",
		"remote.ssh.openFolder",
		"remote.ssh.close",
		"remote.ssh.reconnect",
		"remote.ssh.newTerminal",
		"remote.ssh.editConfig",
		"remote.ssh.portForward",
	}
	registered := Actions()
	for _, action := range remoteActions {
		if !slices.Contains(registered, action) {
			t.Errorf("Actions() missing %q", action)
		}
	}
	for _, preset := range Presets() {
		for _, goos := range []string{"darwin", "linux", "windows"} {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				defaults := PresetDefaults(preset, goos)
				km := New(goos, defaults, []Binding{
					{Action: "remote.ssh.connect", Keys: "ctrl+alt+shift+r"},
				})
				if warnings := km.Warnings(); len(warnings) != 0 {
					t.Fatalf("unexpected warnings binding remote.ssh.connect: %v", warnings)
				}
				chord := mustParse(t, "ctrl+alt+shift+r", goos)
				if got, pending := km.Resolve(chord, nil); got != "remote.ssh.connect" || pending {
					t.Errorf("Resolve(ctrl+alt+shift+r) = (%q, %v), want (remote.ssh.connect, false)", got, pending)
				}
				for _, action := range remoteActions[1:] {
					if keys := km.KeysFor(action); len(keys) != 0 {
						t.Errorf("KeysFor(%q) = %v, want no default shortcut", action, keys)
					}
				}
			})
		}
	}
}
