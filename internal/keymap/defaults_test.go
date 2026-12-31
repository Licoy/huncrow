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
		action     string
		mac, other []string
		when       string
		passes     bool
	}{
		{"omnibar.files", []string{"mod+p", DoubleShiftKeys}, []string{"ctrl+p", DoubleShiftKeys}, "", true},
		{"omnibar.commands", []string{"mod+shift+p"}, []string{"ctrl+shift+p"}, "", true},
		{"omnibar.symbols", []string{"mod+shift+o"}, []string{"ctrl+shift+o"}, "", false},
		{"omnibar.line", []string{"ctrl+g"}, []string{"ctrl+g"}, "", false},
		{"file.save", []string{"mod+s"}, []string{"ctrl+s"}, "", false},
		{"file.saveAs", []string{"shift+mod+s"}, []string{"ctrl+shift+s"}, "", false},
		{"file.saveAll", []string{"alt+mod+s"}, []string{"ctrl+k s"}, "", false},
		{"tab.close", []string{"mod+w"}, []string{"ctrl+w"}, "", false},
		{"tab.reopenClosed", []string{"mod+shift+t"}, []string{"ctrl+shift+t"}, "", false},
		{"file.new", []string{"mod+n"}, []string{"ctrl+n"}, "", false},
		{"window.new", []string{"mod+shift+n"}, []string{"ctrl+shift+n"}, "", false},
		{"folder.open", []string{"mod+o"}, []string{"ctrl+k ctrl+o"}, "", false},
		{"project.openRecent", []string{"ctrl+r"}, []string{"ctrl+r"}, "", false},
		{"view.files", []string{"mod+shift+e"}, []string{"ctrl+shift+e"}, "", true},
		{"view.search", []string{"mod+shift+f"}, []string{"ctrl+shift+f"}, "", true},
		{"view.git", []string{"ctrl+shift+g"}, []string{"ctrl+shift+g"}, "", true},
		{"view.structure", nil, nil, "", true},
		{"panel.left", []string{"mod+b"}, []string{"ctrl+b"}, "", true},
		{"panel.bottom", []string{"mod+j"}, []string{"ctrl+j"}, "", true},
		{"terminal.toggle", []string{"ctrl+`"}, []string{"ctrl+`"}, "", true},
		{"terminal.new", []string{"ctrl+shift+`"}, []string{"ctrl+shift+`"}, "", true},
		{"terminal.next", []string{"mod+shift+]"}, []string{"ctrl+pagedown"}, "terminalFocus", true},
		{"terminal.previous", []string{"mod+shift+["}, []string{"ctrl+pageup"}, "terminalFocus", true},
		{"editor.find", []string{"mod+f"}, []string{"ctrl+f"}, "", false},
		{"editor.replace", []string{"alt+mod+f"}, []string{"ctrl+h"}, "", false},
		{"editor.split", []string{`mod+\`}, []string{`ctrl+\`}, "", false},
		{"editor.moveToOtherGroup", nil, nil, "", false},
		{"editor.focusOtherGroup", nil, nil, "", false},
		{"nav.back", []string{"ctrl+-"}, []string{"alt+left"}, "", false},
		{"nav.forward", []string{"ctrl+shift+-"}, []string{"alt+right"}, "", false},
		{"editor.suggest", []string{"ctrl+space"}, []string{"ctrl+space"}, "", false},
		{"editor.definition", []string{"f12"}, []string{"f12"}, "", false},
		{"editor.implementation", []string{"mod+f12"}, []string{"ctrl+f12"}, "", false},
		{"editor.references", []string{"shift+f12"}, []string{"shift+f12"}, "", false},
		{"git.commit", []string{"mod+enter"}, []string{"ctrl+enter"}, "gitCommitFocus", false},
		{"settings.open", []string{"mod+,"}, []string{"ctrl+,"}, "", true},
		{"tree.rename", []string{"enter"}, []string{"f2"}, "treeFocus", false},
		{"tree.open", []string{"mod+down"}, []string{"enter"}, "treeFocus", false},
		{"tree.delete", []string{"mod+backspace"}, []string{"delete"}, "treeFocus", false},
		{"tree.newFile", nil, nil, "treeFocus", false},
		{"tree.newFolder", nil, nil, "treeFocus", false},
		{"tree.collapseAll", nil, nil, "treeFocus", false},
		{"tree.copy", []string{"mod+c"}, []string{"ctrl+c"}, "treeFocus", false},
		{"tree.paste", []string{"mod+v"}, []string{"ctrl+v"}, "treeFocus", false},
		{"shell.installCommand", nil, nil, "", false},
		{"shell.uninstallCommand", nil, nil, "", false},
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
			bi := 0
			for _, tt := range want {
				keysList := tt.other
				if goos == "darwin" {
					keysList = tt.mac
				}
				if len(keysList) == 0 {
					if expected := (Binding{tt.action, "", tt.when}); bindings[bi] != expected {
						t.Errorf("Defaults[%d] = %v, want %v", bi, bindings[bi], expected)
					}
					bi++
					if got := keymap.KeysFor(tt.action); got != nil {
						t.Errorf("KeysFor(%q) = %v, want nil", tt.action, got)
					}
					continue
				}
				for _, keys := range keysList {
					if expected := (Binding{tt.action, keys, tt.when}); bindings[bi] != expected {
						t.Errorf("Defaults[%d] = %v, want %v", bi, bindings[bi], expected)
					}
					bi++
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
			if slices.Equal(keys[:1], chord) && !isAllowedScopedStandardKey(reserved, binding) {
				t.Errorf("standard key %q begins default binding %+v", reserved, binding)
			}
		}
	}
}

func isAllowedScopedStandardKey(reserved string, binding Binding) bool {
	return (reserved == "mod+c" && binding.Action == "git.log.copyHash" && binding.When == "gitLogTableFocus") ||
		(reserved == "mod+c" && binding.Action == "tree.copy" && binding.When == "treeFocus") ||
		(reserved == "mod+v" && binding.Action == "tree.paste" && binding.When == "treeFocus")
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
				wantOrganizeKey := "shift+alt+o"
				if preset == PresetJetBrains {
					wantOrganizeKey = "ctrl+alt+o"
				}
				orgChord := mustParse(t, wantOrganizeKey, goos)
				if km.PassToApp(orgChord) {
					t.Errorf("PassToApp(%q) = true, want false", wantOrganizeKey)
				}
				if action, pending := km.Resolve(orgChord, Context{"editorFocus": true}); action != "editor.organizeImports" || pending {
					t.Errorf("Resolve(%q, editorFocus) = (%q, %v), want (editor.organizeImports, false)", wantOrganizeKey, action, pending)
				}
				if action, pending := km.Resolve(orgChord, nil); action != "" || pending {
					t.Errorf("Resolve(%q, nil) = (%q, %v), want empty", wantOrganizeKey, action, pending)
				}
				if keys := km.KeysFor("editor.organizeImports"); len(keys) != 1 || !slices.Equal(keys[0], orgChord) {
					t.Errorf("KeysFor(editor.organizeImports) = %v, want [%v]", keys, orgChord)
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

func TestTreeCopyPasteBindings(t *testing.T) {
	for _, preset := range Presets() {
		for _, goos := range []string{"darwin", "linux", "windows"} {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				km := New(goos, PresetDefaults(preset, goos), nil)
				copyKey, pasteKey := "ctrl+c", "ctrl+v"
				if goos == "darwin" {
					copyKey, pasteKey = "mod+c", "mod+v"
				}
				for _, tc := range []struct {
					key, action string
				}{
					{copyKey, "tree.copy"},
					{pasteKey, "tree.paste"},
				} {
					chord := mustParse(t, tc.key, goos)
					if km.PassToApp(chord) {
						t.Errorf("PassToApp(%q) = true, want false", tc.key)
					}
					if action, pending := km.Resolve(chord, Context{"treeFocus": true}); action != tc.action || pending {
						t.Errorf("Resolve(%q, treeFocus) = (%q, %v), want (%q, false)", tc.key, action, pending, tc.action)
					}
					if action, pending := km.Resolve(chord, Context{"editorFocus": true}); action != "" || pending {
						t.Errorf("Resolve(%q, editorFocus) = (%q, %v), want empty", tc.key, action, pending)
					}
					if action, pending := km.Resolve(chord, Context{"terminalFocus": true}); action != "" || pending {
						t.Errorf("Resolve(%q, terminalFocus) = (%q, %v), want empty", tc.key, action, pending)
					}
					if action, pending := km.Resolve(chord, nil); action != "" || pending {
						t.Errorf("Resolve(%q, nil) = (%q, %v), want empty", tc.key, action, pending)
					}
				}
				for _, group := range km.Conflicts() {
					for _, binding := range group {
						if binding.Action == "tree.copy" || binding.Action == "tree.paste" {
							t.Fatalf("tree copy/paste shortcut conflict: %+v", group)
						}
					}
				}
			})
		}
	}
}

func TestViewZoomBindings(t *testing.T) {
	for _, preset := range Presets() {
		for _, goos := range []string{"darwin", "linux", "windows"} {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				km := New(goos, PresetDefaults(preset, goos), nil)
				for _, action := range []string{"view.zoomIn", "view.zoomOut", "view.zoomReset"} {
					if known, pass := actionProperties(action); !known || !pass {
						t.Errorf("actionProperties(%q) = (%v, %v), want (true, true)", action, known, pass)
					}
				}
				if preset == PresetJetBrains {
					for _, action := range []string{"view.zoomIn", "view.zoomOut", "view.zoomReset"} {
						if keys := km.KeysFor(action); len(keys) != 0 {
							t.Errorf("JetBrains %s has unexpected default keys %v", action, keys)
						}
					}
					return
				}
				mod := "ctrl"
				if goos == "darwin" {
					mod = "mod"
				}
				for _, tc := range []struct{ key, action string }{
					{mod + "+=", "view.zoomIn"},
					{mod + "+shift+=", "view.zoomIn"},
					{mod + "+-", "view.zoomOut"},
					{mod + "+0", "view.zoomReset"},
				} {
					chord := mustParse(t, tc.key, goos)
					if !km.PassToApp(chord) {
						t.Errorf("PassToApp(%q) = false, want true", tc.key)
					}
					if action, pending := km.Resolve(chord, nil); action != tc.action || pending {
						t.Errorf("Resolve(%q, nil) = (%q, %v), want (%q, false)", tc.key, action, pending, tc.action)
					}
					if action, pending := km.Resolve(chord, Context{"terminalFocus": true}); action != tc.action || pending {
						t.Errorf("Resolve(%q, terminalFocus) = (%q, %v), want (%q, false)", tc.key, action, pending, tc.action)
					}
				}
			})
		}
	}
}
