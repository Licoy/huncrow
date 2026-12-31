package keymap

import "strings"

// Binding maps a shortcut to an action, optionally limited by a context expression.
type Binding struct {
	Action string
	Keys   string
	When   string
}

// Preset identifies a built-in shortcut layout.
type Preset string

const (
	PresetVSCode    Preset = "vscode"
	PresetJetBrains Preset = "jetbrains"
)

const (
	macKeys = iota
	otherKeys
	linuxKeys
)

// platformKeys stores macOS, Windows and other platforms, and optional Linux
// overrides, in that order.
type platformKeys [3][]string

const (
	editorFocus     = "editorFocus"
	gitChangesFocus = "gitChangesFocus"
	aiInputFocus    = "aiInputFocus"
	terminalFocus   = "terminalFocus"
)

var actionDefaults = [...]struct {
	name              string
	vscode, jetbrains platformKeys
	when              string
	passToApp         bool
}{
	{"omnibar.files", platformKeys{{"mod+p", DoubleShiftKeys}, {"ctrl+p", DoubleShiftKeys}}, platformKeys{{"mod+shift+o", DoubleShiftKeys}, {"ctrl+shift+n", DoubleShiftKeys}}, "", true},
	{"omnibar.commands", platformKeys{{"mod+shift+p"}, {"ctrl+shift+p"}}, platformKeys{{"mod+shift+a"}, {"ctrl+shift+a"}}, "", true},
	{"omnibar.symbols", platformKeys{{"mod+shift+o"}, {"ctrl+shift+o"}}, platformKeys{{"mod+f12"}, {"ctrl+f12"}}, "", false},
	{"omnibar.line", platformKeys{{"ctrl+g"}, {"ctrl+g"}}, platformKeys{{"mod+l"}, {"ctrl+g"}}, "", false},
	{"file.save", platformKeys{{"mod+s"}, {"ctrl+s"}}, platformKeys{{"mod+s"}, {"ctrl+s"}}, "", false},
	{"file.saveAs", platformKeys{{"shift+mod+s"}, {"ctrl+shift+s"}}, platformKeys{}, "", false},
	{"file.saveAll", platformKeys{{"alt+mod+s"}, {"ctrl+k s"}}, platformKeys{{"mod+shift+s"}, {"ctrl+shift+s"}}, "", false},
	{"tab.close", platformKeys{{"mod+w"}, {"ctrl+w"}}, platformKeys{{"mod+w"}, {"ctrl+f4"}}, "", false},
	{"tab.reopenClosed", platformKeys{{"mod+shift+t"}, {"ctrl+shift+t"}}, platformKeys{{"mod+shift+t"}}, "", false},
	{"file.new", platformKeys{{"mod+n"}, {"ctrl+n"}}, platformKeys{{"mod+n"}, {"alt+insert"}}, "", false},
	{"window.new", platformKeys{{"mod+shift+n"}, {"ctrl+shift+n"}}, platformKeys{}, "", false},
	{"folder.open", platformKeys{{"mod+o"}, {"ctrl+k ctrl+o"}}, platformKeys{}, "", false},
	{"project.openRecent", platformKeys{{"ctrl+r"}, {"ctrl+r"}}, platformKeys{{"ctrl+r"}}, "", false},
	{"view.files", platformKeys{{"mod+shift+e"}, {"ctrl+shift+e"}}, platformKeys{{"mod+1"}, {"alt+1"}}, "", true},
	{"view.search", platformKeys{{"mod+shift+f"}, {"ctrl+shift+f"}}, platformKeys{{"mod+shift+f"}, {"ctrl+shift+f"}}, "", true},
	{"view.git", platformKeys{{"ctrl+shift+g"}, {"ctrl+shift+g"}}, platformKeys{{"mod+0"}, {"alt+0"}}, "", true},
	{"view.structure", platformKeys{}, platformKeys{{"mod+7"}, {"alt+7"}}, "", true},
	{"panel.left", platformKeys{{"mod+b"}, {"ctrl+b"}}, platformKeys{}, "", true},
	{"panel.bottom", platformKeys{{"mod+j"}, {"ctrl+j"}}, platformKeys{}, "", true},
	{"terminal.toggle", platformKeys{{"ctrl+`"}, {"ctrl+`"}}, platformKeys{{"alt+f12"}, {"alt+f12"}}, "", true},
	{"terminal.new", platformKeys{{"ctrl+shift+`"}, {"ctrl+shift+`"}}, platformKeys{{"ctrl+shift+t"}, {"ctrl+shift+t"}}, "", true},
	{"terminal.next", platformKeys{{"mod+shift+]"}, {"ctrl+pagedown"}}, platformKeys{{"mod+shift+]"}, {"ctrl+pagedown"}}, terminalFocus, true},
	{"terminal.previous", platformKeys{{"mod+shift+["}, {"ctrl+pageup"}}, platformKeys{{"mod+shift+["}, {"ctrl+pageup"}}, terminalFocus, true},
	{"editor.find", platformKeys{{"mod+f"}, {"ctrl+f"}}, platformKeys{{"mod+f"}, {"ctrl+f"}}, "", false},
	{"editor.replace", platformKeys{{"alt+mod+f"}, {"ctrl+h"}}, platformKeys{{"mod+r"}, {"ctrl+r"}}, "", false},
	{"editor.split", platformKeys{{`mod+\`}, {`ctrl+\`}}, platformKeys{}, "", false},
	{"editor.moveToOtherGroup", platformKeys{}, platformKeys{}, "", false},
	{"editor.focusOtherGroup", platformKeys{}, platformKeys{{"alt+tab"}}, "", false},
	{"nav.back", platformKeys{{"ctrl+-"}, {"alt+left"}}, platformKeys{{"mod+["}, {"ctrl+alt+left"}}, "", false},
	{"nav.forward", platformKeys{{"ctrl+shift+-"}, {"alt+right"}}, platformKeys{{"mod+]"}, {"ctrl+alt+right"}}, "", false},
	{"editor.suggest", platformKeys{{"ctrl+space"}, {"ctrl+space"}}, platformKeys{{"ctrl+space"}, {"ctrl+space"}}, "", false},
	{"editor.definition", platformKeys{{"f12"}, {"f12"}}, platformKeys{{"mod+b"}, {"ctrl+b"}}, "", false},
	{"editor.implementation", platformKeys{{"mod+f12"}, {"ctrl+f12"}}, platformKeys{{"alt+mod+b"}, {"ctrl+alt+b"}}, "", false},
	{"editor.references", platformKeys{{"shift+f12"}, {"shift+f12"}}, platformKeys{{"alt+f7"}, {"alt+f7"}}, "", false},
	{"git.commit", platformKeys{{"mod+enter"}, {"ctrl+enter"}}, platformKeys{{"ctrl+enter"}, {"ctrl+enter"}}, "gitCommitFocus", false},
	{"settings.open", platformKeys{{"mod+,"}, {"ctrl+,"}}, platformKeys{{"mod+,"}, {"ctrl+alt+s"}}, "", true},
	{"tree.rename", platformKeys{{"enter"}, {"f2"}}, platformKeys{{"shift+f6"}, {"shift+f6"}}, "treeFocus", false},
	{"tree.open", platformKeys{{"mod+down"}, {"enter"}}, platformKeys{{"mod+down"}, {"f4"}}, "treeFocus", false},
	{"tree.delete", platformKeys{{"mod+backspace"}, {"delete"}}, platformKeys{{"backspace"}, {"delete"}}, "treeFocus", false},
	{"tree.newFile", platformKeys{}, platformKeys{}, "treeFocus", false},
	{"tree.newFolder", platformKeys{}, platformKeys{}, "treeFocus", false},
	{"tree.collapseAll", platformKeys{}, platformKeys{nil, {"ctrl+-"}}, "treeFocus", false},
	{"tree.copy", platformKeys{{"mod+c"}, {"ctrl+c"}}, platformKeys{{"mod+c"}, {"ctrl+c"}}, "treeFocus", false},
	{"tree.paste", platformKeys{{"mod+v"}, {"ctrl+v"}}, platformKeys{{"mod+v"}, {"ctrl+v"}}, "treeFocus", false},
	{"shell.installCommand", platformKeys{}, platformKeys{}, "", false},
	{"shell.uninstallCommand", platformKeys{}, platformKeys{}, "", false},

	{"git.focusCommit", platformKeys{}, platformKeys{{"mod+k"}, {"ctrl+k"}}, "", false},
	{"git.commitMessageHistory", platformKeys{}, platformKeys{nil, {"ctrl+m"}}, "", false},
	{"git.commitMessagePrev", platformKeys{{"alt+up"}, {"alt+up"}}, platformKeys{{"alt+up"}, {"alt+up"}}, "gitCommitFocus", false},
	{"git.commitMessageNext", platformKeys{{"alt+down"}, {"alt+down"}}, platformKeys{{"alt+down"}, {"alt+down"}}, "gitCommitFocus", false},
	{"git.generateCommitMessage", platformKeys{}, platformKeys{}, "", false},
	{"git.setIdentity", platformKeys{}, platformKeys{}, "", false},
	{"git.switchRepo", platformKeys{}, platformKeys{}, "", false},
	{"git.updateSubmodules", platformKeys{}, platformKeys{}, "", false},
	{"git.syncSubmodules", platformKeys{}, platformKeys{}, "", false},
	{"git.openCommitOnHosting", platformKeys{}, platformKeys{}, "", false},
	{"git.createPullRequest", platformKeys{}, platformKeys{}, "", false},
	{"git.push", platformKeys{}, platformKeys{{"mod+shift+k"}, {"ctrl+shift+k"}}, "", false},
	{"git.update", platformKeys{}, platformKeys{{"mod+t"}, {"ctrl+t"}}, "", false},
	{"git.rollback", platformKeys{}, platformKeys{{"mod+alt+z"}, {"ctrl+alt+z"}}, "", false},
	{"git.discardFile", platformKeys{}, platformKeys{}, "", false},
	{"git.nextChange", platformKeys{{"alt+f5"}, {"alt+f5"}}, platformKeys{{"ctrl+alt+shift+down"}, {"ctrl+alt+shift+down"}}, "", false},
	{"git.prevChange", platformKeys{{"shift+alt+f5"}, {"shift+alt+f5"}}, platformKeys{{"ctrl+alt+shift+up"}, {"ctrl+alt+shift+up"}}, "", false},
	{"git.stageHunk", platformKeys{}, platformKeys{}, "", false},
	{"git.showLineDiff", platformKeys{}, platformKeys{}, "", false},
	{"git.quickMenu", platformKeys{}, platformKeys{{"ctrl+v"}, {"alt+`"}}, "", false},
	{"git.branches", platformKeys{}, platformKeys{nil, {"ctrl+shift+`"}}, "", false},
	{"git.updateWithOptions", platformKeys{}, platformKeys{}, "", false},
	{"git.stash", platformKeys{}, platformKeys{}, "", false},
	{"git.merge", platformKeys{}, platformKeys{}, "", false},
	{"git.manageRemotes", platformKeys{}, platformKeys{}, "", false},
	{"git.clone", platformKeys{}, platformKeys{}, "", false},
	{"git.worktrees", platformKeys{}, platformKeys{}, "", false},
	{"git.fetch", platformKeys{}, platformKeys{}, "", false},
	{"git.pull", platformKeys{}, platformKeys{}, "", false},
	{"git.newBranch", platformKeys{}, platformKeys{}, "", false},
	{"git.annotate", platformKeys{}, platformKeys{}, "", false},
	{"git.fileHistory", platformKeys{}, platformKeys{}, "", false},
	{"git.selectionHistory", platformKeys{}, platformKeys{}, "", false},
	{"git.compareWithRevision", platformKeys{}, platformKeys{}, "", false},
	{"git.compareWithBranch", platformKeys{}, platformKeys{}, "", false},
	{"git.compareWithStaged", platformKeys{}, platformKeys{}, "", false},
	{"git.compareWithHead", platformKeys{}, platformKeys{}, "", false},
	{"git.openOnHosting", platformKeys{}, platformKeys{}, "", false},
	{"git.copyHostingLink", platformKeys{}, platformKeys{}, "", false},
	{"git.showLog", platformKeys{}, platformKeys{{"mod+9"}, {"alt+9"}}, "", true},
	{"git.log.focusFilter", platformKeys{{"mod+f"}, {"mod+f"}}, platformKeys{{"mod+f"}, {"mod+f"}}, "gitLogFocus", false},
	{"git.log.copyHash", platformKeys{{"mod+c"}, {"mod+c"}}, platformKeys{{"mod+c"}, {"mod+c"}}, "gitLogTableFocus", false},
	{"git.cherryPick", platformKeys{}, platformKeys{}, "", false},
	{"git.revertCommit", platformKeys{}, platformKeys{}, "", false},
	{"git.resetToCommit", platformKeys{}, platformKeys{}, "", false},
	{"git.rewordCommit", platformKeys{}, platformKeys{}, "", false},
	{"git.interactiveRebase", platformKeys{}, platformKeys{}, "", false},
	{"rebase.pick", platformKeys{{"p"}, {"p"}}, platformKeys{{"p"}, {"p"}}, "rebaseFocus", false},
	{"rebase.reword", platformKeys{{"r"}, {"r"}}, platformKeys{{"r"}, {"r"}}, "rebaseFocus", false},
	{"rebase.edit", platformKeys{{"e"}, {"e"}}, platformKeys{{"e"}, {"e"}}, "rebaseFocus", false},
	{"rebase.squash", platformKeys{{"s"}, {"s"}}, platformKeys{{"s"}, {"s"}}, "rebaseFocus", false},
	{"rebase.fixup", platformKeys{{"f"}, {"f"}}, platformKeys{{"f"}, {"f"}}, "rebaseFocus", false},
	{"rebase.drop", platformKeys{{"d", "delete"}, {"d", "delete"}}, platformKeys{{"d", "delete"}, {"d", "delete"}}, "rebaseFocus", false},
	{"rebase.moveUp", platformKeys{{"alt+up"}, {"alt+up"}}, platformKeys{{"alt+up"}, {"alt+up"}}, "rebaseFocus", false},
	{"rebase.moveDown", platformKeys{{"alt+down"}, {"alt+down"}}, platformKeys{{"alt+down"}, {"alt+down"}}, "rebaseFocus", false},
	{"git.continue", platformKeys{}, platformKeys{}, "", false},
	{"git.abort", platformKeys{}, platformKeys{}, "", false},
	{"git.skip", platformKeys{}, platformKeys{}, "", false},
	{"git.resolveConflicts", platformKeys{}, platformKeys{}, "", false},
	{"merge.nextDifference", platformKeys{}, platformKeys{{"f7"}, {"f7"}}, "mergeFocus", false},
	{"merge.prevDifference", platformKeys{}, platformKeys{{"shift+f7"}, {"shift+f7"}}, "mergeFocus", false},
	{"merge.applyNonConflicting", platformKeys{}, platformKeys{}, "", false},
	{"merge.resolveSimple", platformKeys{}, platformKeys{}, "", false},
	{"merge.acceptLeft", platformKeys{}, platformKeys{}, "", false},
	{"merge.acceptRight", platformKeys{}, platformKeys{}, "", false},
	{"diff.editSource", platformKeys{{"f4"}, {"f4"}}, platformKeys{{"f4", "mod+down"}, {"f4", "mod+down"}}, "diffFocus", false},
	{"git.submitPush", platformKeys{{"mod+enter"}, {"ctrl+enter"}}, platformKeys{{"mod+enter"}, {"ctrl+enter"}}, "gitPushDialog", false},
	{"git.toggleStageChanges", platformKeys{{"space"}, {"space"}}, platformKeys{{"space"}, {"space"}}, gitChangesFocus, false},
	{"git.showChangesDiff", platformKeys{{"enter"}, {"enter"}}, platformKeys{{"enter"}, {"enter"}}, gitChangesFocus, false},
	{"git.openChangesFile", platformKeys{{"mod+down"}, {"mod+down"}}, platformKeys{{"f4", "mod+down"}, {"f4", "mod+down"}}, gitChangesFocus, false},
	{"git.rollbackChanges", platformKeys{{"delete", "backspace"}, {"delete", "backspace"}}, platformKeys{{"delete", "backspace"}, {"delete", "backspace"}}, gitChangesFocus, false},

	{"view.ai", platformKeys{{"ctrl+alt+i"}, {"ctrl+alt+i"}}, platformKeys{{"mod+8"}, {"alt+8"}}, "", true},
	{"view.zoomIn", platformKeys{{"mod+=", "mod+shift+="}, {"ctrl+=", "ctrl+shift+="}}, platformKeys{}, "", true},
	{"view.zoomOut", platformKeys{{"mod+-"}, {"ctrl+-"}}, platformKeys{}, "", true},
	{"view.zoomReset", platformKeys{{"mod+0"}, {"ctrl+0"}}, platformKeys{}, "", true},
	{"ai.togglePanelSide", platformKeys{}, platformKeys{}, "", false},
	{"ai.send", platformKeys{{"enter"}, {"enter"}}, platformKeys{{"enter"}, {"enter"}}, aiInputFocus, false},
	{"ai.newline", platformKeys{{"shift+enter"}, {"shift+enter"}}, platformKeys{{"shift+enter"}, {"shift+enter"}}, aiInputFocus, false},
	{"ai.cancel", platformKeys{{"escape"}, {"escape"}}, platformKeys{{"escape"}, {"escape"}}, aiInputFocus, false},
	{"ai.newChat", platformKeys{}, platformKeys{}, "", false},
	{"ai.focusInput", platformKeys{}, platformKeys{}, "", false},
	{"ai.addToChat", platformKeys{}, platformKeys{}, "", false},
	{"ai.history", platformKeys{}, platformKeys{}, "", false},

	{"file.openRecent", platformKeys{}, platformKeys{}, "", false},
	{"file.reload", platformKeys{}, platformKeys{}, "", false},
	{"tab.pin", platformKeys{}, platformKeys{}, "", false},
	{"tree.refresh", platformKeys{}, platformKeys{}, "treeFocus", false},
	{"tree.revealActive", platformKeys{}, platformKeys{}, "", false},
	{"workspace.addFolder", platformKeys{}, platformKeys{}, "", false},
	{"workspace.openFile", platformKeys{}, platformKeys{}, "", false},
	{"workspace.saveAs", platformKeys{}, platformKeys{}, "", false},
	{"workspace.openConfig", platformKeys{}, platformKeys{}, "", false},

	{"onboarding.show", platformKeys{}, platformKeys{}, "", false},
	{"import.vscode", platformKeys{}, platformKeys{}, "", false},

	{"editor.toggleComment", platformKeys{{"mod+/"}, {"ctrl+/"}}, platformKeys{{"mod+/"}, {"ctrl+/"}}, editorFocus, false},
	{"editor.toggleBlockComment", platformKeys{{"alt+shift+a"}, {"alt+shift+a"}, {"ctrl+shift+a"}}, platformKeys{{"alt+mod+/"}, {"ctrl+shift+/"}}, editorFocus, false},
	// On non-macOS JetBrains, Ctrl+Shift+K pushes and Ctrl+Y remains redo.
	{"editor.deleteLine", platformKeys{{"mod+shift+k"}, {"ctrl+shift+k"}}, platformKeys{{"mod+backspace"}}, editorFocus, false},
	{"editor.duplicateLinesDown", platformKeys{{"alt+shift+down"}, {"alt+shift+down"}, {"ctrl+alt+shift+down"}}, platformKeys{{"mod+d"}, {"ctrl+d"}}, editorFocus, false},
	{"editor.duplicateSelection", platformKeys{}, platformKeys{}, editorFocus, false},
	{"editor.moveLinesUp", platformKeys{{"alt+up"}, {"alt+up"}}, platformKeys{{"alt+shift+up"}, {"alt+shift+up"}}, editorFocus, false},
	{"editor.moveLinesDown", platformKeys{{"alt+down"}, {"alt+down"}}, platformKeys{{"alt+shift+down"}, {"alt+shift+down"}}, editorFocus, false},
	{"editor.selectNext", platformKeys{{"mod+d"}, {"ctrl+d"}}, platformKeys{{"ctrl+g"}, {"alt+j"}}, editorFocus, false},
	{"editor.selectAllMatches", platformKeys{{"mod+shift+l", "mod+f2"}, {"ctrl+shift+l", "ctrl+f2"}}, platformKeys{{"ctrl+mod+g"}, {"ctrl+alt+shift+j"}}, editorFocus, false},
	{"editor.addCursorAbove", platformKeys{{"alt+mod+up"}, {"ctrl+alt+up"}, {"alt+shift+up", "ctrl+shift+up"}}, platformKeys{{"alt alt+up"}, {"ctrl ctrl+up"}}, editorFocus, false},
	{"editor.addCursorBelow", platformKeys{{"alt+mod+down"}, {"ctrl+alt+down"}, {"alt+shift+down", "ctrl+shift+down"}}, platformKeys{{"alt alt+down"}, {"ctrl ctrl+down"}}, editorFocus, false},
	{"editor.selectLarger", platformKeys{{"ctrl+shift+mod+right", "ctrl+shift+right"}, {"alt+shift+right"}}, platformKeys{{"alt+up"}, {"ctrl+w"}}, editorFocus, false},
	{"editor.selectSmaller", platformKeys{{"ctrl+shift+mod+left", "ctrl+shift+left"}, {"alt+shift+left"}}, platformKeys{{"alt+down"}, {"ctrl+shift+w"}}, editorFocus, false},
	{"editor.selectLine", platformKeys{{"mod+l"}, {"ctrl+l"}}, platformKeys{}, editorFocus, false},
	{"editor.joinLines", platformKeys{{"ctrl+j"}}, platformKeys{{"ctrl+shift+j"}, {"ctrl+shift+j"}}, editorFocus, false},
	// The JetBrains preset leaves Tab and Shift+Tab to the editor for indentation,
	// completions, and snippet navigation.
	{"editor.indent", platformKeys{{"mod+]"}, {"ctrl+]"}}, platformKeys{}, editorFocus, false},
	{"editor.outdent", platformKeys{{"mod+["}, {"ctrl+["}}, platformKeys{}, editorFocus, false},
	{"editor.newlineBelow", platformKeys{{"mod+enter"}, {"ctrl+enter"}}, platformKeys{{"shift+enter"}, {"shift+enter"}}, editorFocus, false},
	{"editor.newlineAbove", platformKeys{{"mod+shift+enter"}, {"ctrl+shift+enter"}}, platformKeys{{"alt+mod+enter"}, {"ctrl+alt+enter"}}, editorFocus, false},
	{"editor.fold", platformKeys{{"alt+mod+["}, {"ctrl+shift+["}}, platformKeys{{"mod+-"}, {"ctrl+-"}}, editorFocus, false},
	{"editor.unfold", platformKeys{{"alt+mod+]"}, {"ctrl+shift+]"}}, platformKeys{{"mod+="}, {"ctrl+="}}, editorFocus, false},
	{"editor.foldAll", platformKeys{{"mod+k mod+0"}, {"ctrl+k ctrl+0"}}, platformKeys{{"mod+shift+-"}, {"ctrl+shift+-"}}, editorFocus, false},
	{"editor.unfoldAll", platformKeys{{"mod+k mod+j"}, {"ctrl+k ctrl+j"}}, platformKeys{{"mod+shift+="}, {"ctrl+shift+="}}, editorFocus, false},
	{"editor.findNext", platformKeys{{"mod+g", "f3"}, {"f3"}}, platformKeys{{"mod+g"}, {"f3"}}, editorFocus, false},
	{"editor.findPrevious", platformKeys{{"mod+shift+g", "shift+f3"}, {"shift+f3"}}, platformKeys{{"mod+shift+g"}, {"shift+f3"}}, editorFocus, false},
	{"editor.nextProblem", platformKeys{{"f8"}, {"f8"}}, platformKeys{{"f8"}, {"f8"}}, editorFocus, false},
	{"editor.previousProblem", platformKeys{{"shift+f8"}, {"shift+f8"}}, platformKeys{{"shift+f8"}, {"shift+f8"}}, editorFocus, false},
	{"editor.showHover", platformKeys{{"mod+k mod+i"}, {"ctrl+k ctrl+i"}}, platformKeys{{"f1"}, {"ctrl+q"}}, editorFocus, false},
	{"editor.moveToBracket", platformKeys{{`mod+shift+\`}, {`ctrl+shift+\`}}, platformKeys{{"ctrl+m"}, {"ctrl+shift+m"}}, editorFocus, false},
	{"editor.toggleSoftWrap", platformKeys{{"alt+z"}, {"alt+z"}}, platformKeys{}, editorFocus, false},
	{"editor.toggleColumnSelection", platformKeys{}, platformKeys{{"mod+shift+8"}, {"alt+shift+insert"}}, editorFocus, false},
	{"editor.format", platformKeys{{"shift+alt+f"}, {"shift+alt+f"}, {"ctrl+shift+i"}}, platformKeys{{"alt+mod+l"}, {"ctrl+alt+l"}}, editorFocus, false},
	{"editor.formatSelection", platformKeys{{"mod+k mod+f"}, {"ctrl+k ctrl+f"}}, platformKeys{}, editorFocus, false},
	{"editor.formatWith", platformKeys{}, platformKeys{}, editorFocus, false},
	{"snippets.insert", platformKeys{}, platformKeys{}, editorFocus, false},
	{"snippets.surround", platformKeys{}, platformKeys{}, editorFocus, false},
	{"snippets.manage", platformKeys{}, platformKeys{}, "", false},
	{"editor.toggleVimMode", platformKeys{}, platformKeys{}, "", false},
	{"editor.peekDefinition", platformKeys{{"alt+f12"}, {"alt+f12"}}, platformKeys{}, editorFocus, false},
	{"editor.peekImplementation", platformKeys{{"alt+mod+f12"}, {"ctrl+alt+f12"}}, platformKeys{}, editorFocus, false},
	{"editor.rename", platformKeys{{"f2"}, {"f2"}}, platformKeys{{"shift+f6", "f2"}, {"shift+f6", "f2"}}, editorFocus, false},
	{"editor.quickFix", platformKeys{{"mod+."}, {"ctrl+."}}, platformKeys{{"alt+enter"}, {"alt+enter"}}, editorFocus, false},
	{"editor.organizeImports", platformKeys{{"shift+alt+o"}, {"shift+alt+o"}}, platformKeys{{"ctrl+alt+o"}, {"ctrl+alt+o"}}, editorFocus, false},

	{"remote.ssh.connect", platformKeys{}, platformKeys{}, "", false},
	{"remote.ssh.openFolder", platformKeys{}, platformKeys{}, "", false},
	{"remote.ssh.close", platformKeys{}, platformKeys{}, "", false},
	{"remote.ssh.reconnect", platformKeys{}, platformKeys{}, "", false},
	{"remote.ssh.newTerminal", platformKeys{}, platformKeys{}, "", false},
	{"remote.ssh.editConfig", platformKeys{}, platformKeys{}, "", false},
	{"remote.ssh.portForward", platformKeys{}, platformKeys{}, "", false},

	{"python.runFile", platformKeys{}, platformKeys{}, "", false},
	{"python.selectEnv", platformKeys{}, platformKeys{}, "", false},
}

// Presets returns the built-in shortcut layouts in display order.
func Presets() []Preset {
	return []Preset{PresetVSCode, PresetJetBrains}
}

// Defaults returns the VS Code bindings for goos.
func Defaults(goos string) []Binding {
	return PresetDefaults(PresetVSCode, goos)
}

// PresetDefaults returns bindings in action table order, including one blank
// binding for each action without a shortcut. Unknown presets use VS Code.
func PresetDefaults(preset Preset, goos string) []Binding {
	platform := otherKeys
	if goos == "darwin" {
		platform = macKeys
	}
	bindings := make([]Binding, 0, len(actionDefaults))
	for _, action := range actionDefaults {
		keys := action.vscode[platform]
		if preset == PresetJetBrains {
			keys = action.jetbrains[platform]
		} else if goos == "linux" && action.vscode[linuxKeys] != nil {
			keys = action.vscode[linuxKeys]
		}
		if len(keys) == 0 {
			bindings = append(bindings, Binding{Action: action.name, When: action.when})
		}
		for _, key := range keys {
			bindings = append(bindings, Binding{Action: action.name, Keys: key, When: action.when})
		}
	}
	return bindings
}

// Actions returns the registered actions in default table order.
func Actions() []string {
	actions := make([]string, 0, len(actionDefaults))
	for _, action := range actionDefaults {
		actions = append(actions, action.name)
	}
	return actions
}

// DefaultDoubleShiftAction returns the preset's default unconditional Double-Shift
// action for goos, or "" if the preset does not bind Double-Shift globally.
func DefaultDoubleShiftAction(preset Preset, goos string) string {
	var action string
	for _, binding := range PresetDefaults(preset, goos) {
		if strings.TrimSpace(binding.When) != "" {
			continue
		}
		if chord, err := Parse(binding.Keys, goos); err == nil && IsDoubleShift(chord) {
			action = binding.Action
		}
	}
	return action
}

// DefaultWhen returns the default When scope registered for action, or "".
func DefaultWhen(action string) string {
	for _, entry := range actionDefaults {
		if entry.name == action {
			return entry.when
		}
	}
	return ""
}

func actionProperties(name string) (known, passToApp bool) {
	for _, action := range actionDefaults {
		if action.name == name {
			return true, action.passToApp
		}
	}
	return false, false
}
