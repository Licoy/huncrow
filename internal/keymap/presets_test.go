package keymap

import (
	"slices"
	"testing"
)

func TestPresetDefaults(t *testing.T) {
	presets := Presets()
	if want := []Preset{Preset("vscode"), Preset("jetbrains")}; !slices.Equal(presets, want) {
		t.Fatalf("Presets() = %v, want %v", presets, want)
	}
	newActions := []string{
		"onboarding.show", "import.vscode",
		"editor.toggleComment", "editor.toggleBlockComment", "editor.deleteLine",
		"editor.duplicateLinesDown", "editor.duplicateSelection", "editor.moveLinesUp",
		"editor.moveLinesDown", "editor.selectNext", "editor.selectAllMatches", "editor.addCursorAbove",
		"editor.addCursorBelow", "editor.selectLarger", "editor.selectSmaller", "editor.selectLine",
		"editor.joinLines", "editor.indent", "editor.outdent", "editor.newlineBelow",
		"editor.newlineAbove", "editor.fold", "editor.unfold", "editor.foldAll",
		"editor.unfoldAll", "editor.findNext", "editor.findPrevious",
		"editor.nextProblem", "editor.previousProblem", "editor.showHover",
		"editor.moveToBracket", "editor.toggleSoftWrap", "editor.toggleColumnSelection",
		"editor.format", "editor.formatSelection", "editor.formatWith",
		"snippets.insert", "snippets.surround", "snippets.manage",
		"editor.toggleVimMode", "editor.peekDefinition", "editor.peekImplementation",
		"editor.rename", "editor.quickFix", "editor.organizeImports",
		"remote.ssh.connect", "remote.ssh.openFolder", "remote.ssh.close",
		"remote.ssh.reconnect", "remote.ssh.newTerminal", "remote.ssh.editConfig",
		"remote.ssh.portForward",
		"python.runFile", "python.selectEnv",
	}
	actions := Actions()
	seen := make(map[string]bool)
	for _, action := range actions {
		if seen[action] {
			t.Errorf("Actions repeats %q", action)
		}
		seen[action] = true
	}
	if len(actions) < len(newActions) || !slices.Equal(actions[len(actions)-len(newActions):], newActions) {
		t.Fatalf("Actions = %v, want suffix %v", actions, newActions)
	}
	newScopes := map[string]string{"onboarding.show": "", "import.vscode": ""}
	for _, action := range []string{
		"git.annotate", "git.fileHistory", "git.selectionHistory", "git.compareWithRevision",
		"git.compareWithBranch", "git.compareWithStaged", "git.compareWithHead",
		"git.openOnHosting", "git.copyHostingLink",
	} {
		if !seen[action] {
			t.Errorf("Actions is missing %q", action)
		}
		newScopes[action] = ""
	}
	for _, action := range newActions[2:] {
		newScopes[action] = "editorFocus"
	}
	newScopes["snippets.manage"] = ""
	newScopes["editor.toggleVimMode"] = ""
	for _, action := range []string{
		"remote.ssh.connect", "remote.ssh.openFolder", "remote.ssh.close",
		"remote.ssh.reconnect", "remote.ssh.newTerminal", "remote.ssh.editConfig",
		"remote.ssh.portForward",
		"python.runFile", "python.selectEnv",
	} {
		newScopes[action] = ""
	}
	for _, goos := range []string{"darwin", "windows", "linux"} {
		vscode := PresetDefaults(PresetVSCode, goos)
		if got := Defaults(goos); !slices.Equal(got, vscode) {
			t.Errorf("Defaults(%q) = %v, want VS Code defaults", goos, got)
		}
		if got := PresetDefaults("unknown", goos); !slices.Equal(got, vscode) {
			t.Errorf("PresetDefaults(unknown, %q) = %v, want VS Code defaults", goos, got)
		}
		for _, preset := range presets {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				bindings := PresetDefaults(preset, goos)
				var boundActions []string
				for i, binding := range bindings {
					if i == 0 || binding.Action != bindings[i-1].Action {
						boundActions = append(boundActions, binding.Action)
					}
					if scope, ok := newScopes[binding.Action]; ok {
						if binding.When != scope || (scope == "" && binding.Keys != "") {
							t.Errorf("binding %+v has incorrect keys or scope, want when %q", binding, scope)
						}
					}
				}
				if !slices.Equal(boundActions, actions) {
					t.Errorf("binding action order = %v, want %v", boundActions, actions)
				}
				checkPresetBindings(t, goos, bindings)
			})
		}
	}
}

func checkPresetBindings(t *testing.T, goos string, defaults []Binding) {
	t.Helper()
	km := New(goos, defaults, nil)
	if warnings, conflicts := km.Warnings(), km.Conflicts(); len(warnings) != 0 || !onlyLogFindConflict(conflicts) {
		t.Fatalf("preset warnings=%v, conflicts=%v", warnings, conflicts)
	}
	passToApp := []string{
		"omnibar.files", "omnibar.commands", "view.files", "view.search", "view.git", "view.structure", "view.ai",
		"view.zoomIn", "view.zoomOut", "view.zoomReset",
		"panel.left", "panel.bottom", "terminal.toggle", "terminal.new", "terminal.next", "terminal.previous", "settings.open", "git.showLog",
	}
	for _, binding := range defaults {
		wantPass := slices.Contains(passToApp, binding.Action)
		if known, got := actionProperties(binding.Action); !known || got != wantPass {
			t.Errorf("actionProperties(%q) = (%v, %v), want (true, %v)", binding.Action, known, got, wantPass)
		}
		if binding.Keys == "" {
			if got := km.KeysFor(binding.Action); len(got) != 0 {
				t.Errorf("KeysFor(%q) = %v, want no shortcuts", binding.Action, got)
			}
			continue
		}
		chord := mustParse(t, binding.Keys, goos)
		context := Context{binding.When: true}
		if action, pending := km.Resolve(chord, context); action != binding.Action || pending {
			t.Errorf("Resolve(%q, %v) = (%q, %v), want (%q, false)", binding.Keys, context, action, pending, binding.Action)
		}
		if binding.When != "" {
			outside := ""
			if binding.Action == "git.log.focusFilter" {
				outside = "editor.find"
			}
			if action, pending := km.Resolve(chord, nil); action != outside || pending {
				t.Errorf("Resolve(%q, nil) = (%q, %v), want (%q, false)", binding.Keys, action, pending, outside)
			}
		}
		if got := km.PassToApp(chord); got != wantPass {
			t.Errorf("PassToApp(%q) = %v, want %v", binding.Keys, got, wantPass)
		}
	}
	checkStandardKeys(t, goos, km.Bindings())
}

func TestPeekBindings(t *testing.T) {
	for _, goos := range []string{"darwin", "linux", "windows"} {
		for _, preset := range Presets() {
			defaults := PresetDefaults(preset, goos)
			km := New(goos, defaults, nil)
			for _, action := range []string{"editor.peekDefinition", "editor.peekImplementation"} {
				key := "alt+f12"
				if action == "editor.peekImplementation" {
					key = "mod+alt+f12"
				}
				if preset == PresetJetBrains {
					if !slices.Contains(defaults, Binding{Action: action, When: editorFocus}) {
						t.Fatalf("%s: expected %s unbound in JetBrains", goos, action)
					}
					key = "ctrl+shift+alt+p"
					km = New(goos, defaults, []Binding{{Action: action, Keys: key, When: editorFocus}})
				}
				chord := mustParse(t, key, goos)
				if got, pending := km.Resolve(chord, Context{editorFocus: true}); got != action || pending {
					t.Fatalf("%s/%s: %s resolves to %q, want %s", preset, goos, key, got, action)
				}
				if got, pending := km.Resolve(chord, nil); got != "" || pending || km.PassToApp(chord) {
					t.Fatalf("%s/%s: %s should only be active in the editor", preset, goos, key)
				}
			}
		}
	}
}

func TestProblemNavigationBindings(t *testing.T) {
	for _, goos := range []string{"darwin", "windows", "linux"} {
		for _, preset := range Presets() {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				km := New(goos, PresetDefaults(preset, goos), nil)
				for key, action := range map[string]string{"f8": "editor.nextProblem", "shift+f8": "editor.previousProblem"} {
					chord := mustParse(t, key, goos)
					if got, pending := km.Resolve(chord, Context{editorFocus: true}); got != action || pending {
						t.Errorf("%s = (%q, %v), want %s", key, got, pending, action)
					}
					if got, pending := km.Resolve(chord, Context{terminalFocus: true}); got != "" || pending || km.PassToApp(chord) {
						t.Errorf("%s was claimed outside the editor", key)
					}
				}
			})
		}
	}
}

func TestPresetPlatformShortcuts(t *testing.T) {
	for _, tc := range []struct {
		preset       Preset
		goos, action string
		keys         []string
	}{
		{PresetVSCode, "darwin", "editor.selectAllMatches", []string{"mod+shift+l", "mod+f2"}},
		{PresetVSCode, "darwin", "editor.selectLarger", []string{"ctrl+shift+mod+right", "ctrl+shift+right"}},
		{PresetVSCode, "darwin", "editor.findNext", []string{"mod+g", "f3"}},
		{PresetVSCode, "darwin", "editor.joinLines", []string{"ctrl+j"}},
		{PresetVSCode, "windows", "editor.joinLines", nil},
		{PresetVSCode, "windows", "editor.toggleBlockComment", []string{"alt+shift+a"}},
		{PresetVSCode, "linux", "editor.toggleBlockComment", []string{"ctrl+shift+a"}},
		{PresetVSCode, "windows", "editor.duplicateLinesDown", []string{"alt+shift+down"}},
		{PresetVSCode, "linux", "editor.duplicateLinesDown", []string{"ctrl+alt+shift+down"}},
		{PresetVSCode, "darwin", "editor.toggleColumnSelection", nil},
		{PresetVSCode, "windows", "editor.toggleColumnSelection", nil},
		{PresetVSCode, "linux", "editor.toggleColumnSelection", nil},
		{PresetVSCode, "darwin", "editor.format", []string{"shift+alt+f"}},
		{PresetVSCode, "windows", "editor.format", []string{"shift+alt+f"}},
		{PresetVSCode, "linux", "editor.format", []string{"ctrl+shift+i"}},
		{PresetVSCode, "darwin", "editor.formatSelection", []string{"mod+k mod+f"}},
		{PresetVSCode, "windows", "editor.formatSelection", []string{"ctrl+k ctrl+f"}},
		{PresetVSCode, "linux", "editor.formatSelection", []string{"ctrl+k ctrl+f"}},
		{PresetVSCode, "darwin", "editor.formatWith", nil},
		{PresetVSCode, "windows", "editor.formatWith", nil},
		{PresetVSCode, "linux", "editor.formatWith", nil},
		{PresetJetBrains, "darwin", "editor.format", []string{"alt+mod+l"}},
		{PresetJetBrains, "windows", "editor.format", []string{"ctrl+alt+l"}},
		{PresetJetBrains, "linux", "editor.format", []string{"ctrl+alt+l"}},
		{PresetJetBrains, "darwin", "editor.formatSelection", nil},
		{PresetJetBrains, "windows", "editor.formatSelection", nil},
		{PresetJetBrains, "linux", "editor.formatSelection", nil},
		{PresetJetBrains, "darwin", "editor.formatWith", nil},
		{PresetJetBrains, "windows", "editor.formatWith", nil},
		{PresetJetBrains, "linux", "editor.formatWith", nil},
		{PresetVSCode, "darwin", "editor.addCursorAbove", []string{"alt+mod+up"}},
		{PresetVSCode, "windows", "editor.addCursorAbove", []string{"ctrl+alt+up"}},
		{PresetVSCode, "linux", "editor.addCursorAbove", []string{"alt+shift+up", "ctrl+shift+up"}},
		{PresetVSCode, "darwin", "editor.addCursorBelow", []string{"alt+mod+down"}},
		{PresetVSCode, "windows", "editor.addCursorBelow", []string{"ctrl+alt+down"}},
		{PresetVSCode, "linux", "editor.addCursorBelow", []string{"alt+shift+down", "ctrl+shift+down"}},
		{PresetJetBrains, "darwin", "editor.toggleColumnSelection", []string{"mod+shift+8"}},
		{PresetJetBrains, "windows", "editor.toggleColumnSelection", []string{"alt+shift+insert"}},
		{PresetJetBrains, "linux", "editor.toggleColumnSelection", []string{"alt+shift+insert"}},
		{PresetJetBrains, "darwin", "editor.addCursorAbove", []string{"alt alt+up"}},
		{PresetJetBrains, "windows", "editor.addCursorAbove", []string{"ctrl ctrl+up"}},
		{PresetJetBrains, "linux", "editor.addCursorAbove", []string{"ctrl ctrl+up"}},
		{PresetJetBrains, "darwin", "editor.addCursorBelow", []string{"alt alt+down"}},
		{PresetJetBrains, "windows", "editor.addCursorBelow", []string{"ctrl ctrl+down"}},
		{PresetJetBrains, "linux", "editor.addCursorBelow", []string{"ctrl ctrl+down"}},
		{PresetJetBrains, "darwin", "tab.reopenClosed", []string{"mod+shift+t"}},
		{PresetJetBrains, "windows", "tab.reopenClosed", nil},
		{PresetJetBrains, "linux", "tab.reopenClosed", nil},
		{PresetJetBrains, "windows", "terminal.new", []string{"ctrl+shift+t"}},
		{PresetJetBrains, "linux", "terminal.new", []string{"ctrl+shift+t"}},
		{PresetJetBrains, "darwin", "window.new", nil},
		{PresetJetBrains, "windows", "window.new", nil},
		{PresetJetBrains, "linux", "window.new", nil},
		{PresetJetBrains, "darwin", "shell.installCommand", nil},
		{PresetJetBrains, "windows", "shell.installCommand", nil},
		{PresetJetBrains, "linux", "shell.installCommand", nil},
		{PresetJetBrains, "darwin", "shell.uninstallCommand", nil},
		{PresetJetBrains, "windows", "shell.uninstallCommand", nil},
		{PresetJetBrains, "linux", "shell.uninstallCommand", nil},
		{PresetJetBrains, "darwin", "file.saveAll", []string{"mod+shift+s"}},
		{PresetJetBrains, "windows", "file.saveAll", []string{"ctrl+shift+s"}},
		{PresetJetBrains, "linux", "settings.open", []string{"ctrl+alt+s"}},
		{PresetJetBrains, "darwin", "editor.deleteLine", []string{"mod+backspace"}},
		{PresetJetBrains, "windows", "editor.deleteLine", nil},
		{PresetJetBrains, "linux", "editor.deleteLine", nil},
		{PresetJetBrains, "darwin", "editor.indent", nil},
		{PresetJetBrains, "linux", "editor.outdent", nil},
		{PresetVSCode, "darwin", "project.openRecent", []string{"ctrl+r"}},
		{PresetVSCode, "windows", "project.openRecent", []string{"ctrl+r"}},
		{PresetVSCode, "linux", "project.openRecent", []string{"ctrl+r"}},
		{PresetJetBrains, "darwin", "project.openRecent", []string{"ctrl+r"}},
		{PresetJetBrains, "windows", "project.openRecent", nil},
		{PresetJetBrains, "linux", "project.openRecent", nil},
		{PresetVSCode, "darwin", "view.structure", nil},
		{PresetVSCode, "windows", "view.structure", nil},
		{PresetVSCode, "linux", "view.structure", nil},
		{PresetJetBrains, "darwin", "view.structure", []string{"mod+7"}},
		{PresetJetBrains, "windows", "view.structure", []string{"alt+7"}},
		{PresetJetBrains, "linux", "view.structure", []string{"alt+7"}},
		{PresetVSCode, "darwin", "view.ai", []string{"ctrl+alt+i"}},
		{PresetVSCode, "windows", "view.ai", []string{"ctrl+alt+i"}},
		{PresetVSCode, "linux", "view.ai", []string{"ctrl+alt+i"}},
		{PresetJetBrains, "darwin", "view.ai", []string{"mod+8"}},
		{PresetJetBrains, "windows", "view.ai", []string{"alt+8"}},
		{PresetJetBrains, "linux", "view.ai", []string{"alt+8"}},
		{PresetVSCode, "darwin", "view.zoomIn", []string{"mod+=", "mod+shift+="}},
		{PresetVSCode, "windows", "view.zoomIn", []string{"ctrl+=", "ctrl+shift+="}},
		{PresetVSCode, "linux", "view.zoomIn", []string{"ctrl+=", "ctrl+shift+="}},
		{PresetVSCode, "darwin", "view.zoomOut", []string{"mod+-"}},
		{PresetVSCode, "windows", "view.zoomOut", []string{"ctrl+-"}},
		{PresetVSCode, "linux", "view.zoomOut", []string{"ctrl+-"}},
		{PresetVSCode, "darwin", "view.zoomReset", []string{"mod+0"}},
		{PresetVSCode, "windows", "view.zoomReset", []string{"ctrl+0"}},
		{PresetVSCode, "linux", "view.zoomReset", []string{"ctrl+0"}},
		{PresetJetBrains, "darwin", "view.zoomIn", nil},
		{PresetJetBrains, "windows", "view.zoomIn", nil},
		{PresetJetBrains, "linux", "view.zoomIn", nil},
		{PresetJetBrains, "darwin", "view.zoomOut", nil},
		{PresetJetBrains, "windows", "view.zoomOut", nil},
		{PresetJetBrains, "linux", "view.zoomOut", nil},
		{PresetJetBrains, "darwin", "view.zoomReset", nil},
		{PresetJetBrains, "windows", "view.zoomReset", nil},
		{PresetJetBrains, "linux", "view.zoomReset", nil},
		{PresetVSCode, "darwin", "ai.togglePanelSide", nil},
		{PresetVSCode, "windows", "ai.togglePanelSide", nil},
		{PresetVSCode, "linux", "ai.togglePanelSide", nil},
		{PresetJetBrains, "darwin", "ai.togglePanelSide", nil},
		{PresetJetBrains, "windows", "ai.togglePanelSide", nil},
		{PresetJetBrains, "linux", "ai.togglePanelSide", nil},
		{PresetVSCode, "darwin", "editor.toggleVimMode", nil},
		{PresetVSCode, "windows", "editor.toggleVimMode", nil},
		{PresetVSCode, "linux", "editor.toggleVimMode", nil},
		{PresetJetBrains, "darwin", "editor.toggleVimMode", nil},
		{PresetJetBrains, "windows", "editor.toggleVimMode", nil},
		{PresetJetBrains, "linux", "editor.toggleVimMode", nil},
		{PresetVSCode, "darwin", "editor.implementation", []string{"mod+f12"}},
		{PresetVSCode, "windows", "editor.implementation", []string{"ctrl+f12"}},
		{PresetVSCode, "linux", "editor.implementation", []string{"ctrl+f12"}},
		{PresetJetBrains, "darwin", "editor.implementation", []string{"alt+mod+b"}},
		{PresetJetBrains, "windows", "editor.implementation", []string{"ctrl+alt+b"}},
		{PresetJetBrains, "linux", "editor.implementation", []string{"ctrl+alt+b"}},
		{PresetVSCode, "darwin", "editor.rename", []string{"f2"}},
		{PresetVSCode, "windows", "editor.rename", []string{"f2"}},
		{PresetVSCode, "linux", "editor.rename", []string{"f2"}},
		{PresetJetBrains, "darwin", "editor.rename", []string{"shift+f6", "f2"}},
		{PresetJetBrains, "windows", "editor.rename", []string{"shift+f6", "f2"}},
		{PresetJetBrains, "linux", "editor.rename", []string{"shift+f6", "f2"}},
		{PresetVSCode, "darwin", "editor.quickFix", []string{"mod+."}},
		{PresetVSCode, "windows", "editor.quickFix", []string{"ctrl+."}},
		{PresetVSCode, "linux", "editor.quickFix", []string{"ctrl+."}},
		{PresetJetBrains, "darwin", "editor.quickFix", []string{"alt+enter"}},
		{PresetJetBrains, "windows", "editor.quickFix", []string{"alt+enter"}},
		{PresetJetBrains, "linux", "editor.quickFix", []string{"alt+enter"}},
		{PresetVSCode, "darwin", "editor.organizeImports", []string{"shift+alt+o"}},
		{PresetVSCode, "windows", "editor.organizeImports", []string{"shift+alt+o"}},
		{PresetVSCode, "linux", "editor.organizeImports", []string{"shift+alt+o"}},
		{PresetJetBrains, "darwin", "editor.organizeImports", []string{"ctrl+alt+o"}},
		{PresetJetBrains, "windows", "editor.organizeImports", []string{"ctrl+alt+o"}},
		{PresetJetBrains, "linux", "editor.organizeImports", []string{"ctrl+alt+o"}},
	} {
		km := New(tc.goos, PresetDefaults(tc.preset, tc.goos), nil)
		var want []Chord
		for _, key := range tc.keys {
			want = append(want, mustParse(t, key, tc.goos))
		}
		if got := km.KeysFor(tc.action); !slices.EqualFunc(got, want, slices.Equal) {
			t.Errorf("%s/%s KeysFor(%q) = %v, want %v", tc.preset, tc.goos, tc.action, got, want)
		}
	}
}

func TestPresetGitShortcuts(t *testing.T) {
	const changes = "gitChangesFocus"
	for _, preset := range Presets() {
		for _, goos := range []string{"darwin", "windows", "linux"} {
			t.Run(string(preset)+"/"+goos, func(t *testing.T) {
				byAction := make(map[string][]Binding)
				for _, binding := range PresetDefaults(preset, goos) {
					byAction[binding.Action] = append(byAction[binding.Action], binding)
				}
				for _, tc := range []struct {
					action, when                         string
					vscode, jetbrainsMac, jetbrainsOther []string
				}{
					{"git.focusCommit", "", nil, []string{"mod+k"}, []string{"ctrl+k"}},
					{"git.push", "", nil, []string{"mod+shift+k"}, []string{"ctrl+shift+k"}},
					{"git.update", "", nil, []string{"mod+t"}, []string{"ctrl+t"}},
					{"git.rollback", "", nil, []string{"mod+alt+z"}, []string{"ctrl+alt+z"}},
					{"git.nextChange", "", []string{"alt+f5"}, []string{"ctrl+alt+shift+down"}, []string{"ctrl+alt+shift+down"}},
					{"git.prevChange", "", []string{"shift+alt+f5"}, []string{"ctrl+alt+shift+up"}, []string{"ctrl+alt+shift+up"}},
					{"git.stageHunk", "", nil, nil, nil},
					{"git.showLineDiff", "", nil, nil, nil},
					{"git.quickMenu", "", nil, []string{"ctrl+v"}, []string{"alt+`"}},
					{"git.branches", "", nil, nil, []string{"ctrl+shift+`"}},
					{"git.updateWithOptions", "", nil, nil, nil},
					{"git.stash", "", nil, nil, nil},
					{"git.merge", "", nil, nil, nil},
					{"git.manageRemotes", "", nil, nil, nil},
					{"git.clone", "", nil, nil, nil},
					{"git.worktrees", "", nil, nil, nil},
					{"git.fetch", "", nil, nil, nil},
					{"git.pull", "", nil, nil, nil},
					{"git.newBranch", "", nil, nil, nil},
					{"git.continue", "", nil, nil, nil},
					{"git.abort", "", nil, nil, nil},
					{"git.skip", "", nil, nil, nil},
					{"git.resolveConflicts", "", nil, nil, nil},
					{"merge.applyNonConflicting", "", nil, nil, nil},
					{"merge.resolveSimple", "", nil, nil, nil},
					{"merge.acceptLeft", "", nil, nil, nil},
					{"merge.acceptRight", "", nil, nil, nil},
					{"merge.nextDifference", "mergeFocus", nil, []string{"f7"}, []string{"f7"}},
					{"merge.prevDifference", "mergeFocus", nil, []string{"shift+f7"}, []string{"shift+f7"}},
					{"diff.editSource", "diffFocus", []string{"f4"}, []string{"f4", "mod+down"}, []string{"f4", "mod+down"}},
					{"git.submitPush", "gitPushDialog", []string{"mod+enter"}, []string{"mod+enter"}, []string{"ctrl+enter"}},
					{"git.toggleStageChanges", changes, []string{"space"}, []string{"space"}, []string{"space"}},
					{"git.showChangesDiff", changes, []string{"enter"}, []string{"enter"}, []string{"enter"}},
					{"git.openChangesFile", changes, []string{"mod+down"}, []string{"f4", "mod+down"}, []string{"f4", "mod+down"}},
					{"git.rollbackChanges", changes, []string{"delete", "backspace"}, []string{"delete", "backspace"}, []string{"delete", "backspace"}},
				} {
					keys := tc.vscode
					if tc.action == "git.submitPush" && goos != "darwin" {
						keys = []string{"ctrl+enter"}
					}
					if preset == PresetJetBrains {
						keys = tc.jetbrainsOther
						if goos == "darwin" {
							keys = tc.jetbrainsMac
						}
					}
					if len(keys) == 0 {
						keys = []string{""}
					}
					want := make([]Binding, 0, len(keys))
					for _, key := range keys {
						want = append(want, Binding{Action: tc.action, Keys: key, When: tc.when})
					}
					if got := byAction[tc.action]; !slices.Equal(got, want) {
						t.Errorf("bindings for %q = %v, want %v", tc.action, got, want)
					}
				}
			})
		}
	}
}

func TestPresetEditorBindingsWithUserOverrides(t *testing.T) {
	const goos = "windows"
	user := []Binding{
		{Action: "-editor.selectAllMatches"},
		{Action: "editor.toggleBlockComment", Keys: "ctrl+/", When: "editorFocus"},
		{Action: "onboarding.show", Keys: "f5"},
	}
	for _, preset := range Presets() {
		t.Run(string(preset), func(t *testing.T) {
			km := New(goos, PresetDefaults(preset, goos), user)
			if warnings, conflicts := km.Warnings(), km.Conflicts(); len(warnings) != 0 || !onlyLogFindConflict(conflicts) {
				t.Fatalf("merged preset warnings=%v, conflicts=%v", warnings, conflicts)
			}
			for _, action := range []string{"editor.selectAllMatches", "editor.toggleComment"} {
				if keys := km.KeysFor(action); len(keys) != 0 {
					t.Errorf("KeysFor(%q) = %v, want no shortcuts", action, keys)
				}
			}
			comment := mustParse(t, "ctrl+/", goos)
			if action, pending := km.Resolve(comment, Context{"editorFocus": true}); action != "editor.toggleBlockComment" || pending {
				t.Errorf("Resolve(ctrl+/, editorFocus) = (%q, %v), want (editor.toggleBlockComment, false)", action, pending)
			}
			if action, pending := km.Resolve(comment, nil); action != "" || pending {
				t.Errorf("Resolve(ctrl+/, nil) = (%q, %v), want no action", action, pending)
			}
			if action, pending := km.Resolve(mustParse(t, "f5", goos), nil); action != "onboarding.show" || pending {
				t.Errorf("Resolve(f5, nil) = (%q, %v), want (onboarding.show, false)", action, pending)
			}
		})
	}
}
