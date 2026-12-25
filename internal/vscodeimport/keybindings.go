package vscodeimport

import (
	"encoding/json"
	"strings"

	"github.com/Licoy/huncrow/internal/keymap"
)

var vscodeActions = map[string]string{
	"workbench.action.quickOpen":                     "omnibar.files",
	"workbench.action.showCommands":                  "omnibar.commands",
	"workbench.action.gotoSymbol":                    "omnibar.symbols",
	"workbench.action.gotoLine":                      "omnibar.line",
	"workbench.action.files.save":                    "file.save",
	"workbench.action.files.saveAs":                  "file.saveAs",
	"workbench.action.files.saveAll":                 "file.saveAll",
	"workbench.action.closeActiveEditor":             "tab.close",
	"workbench.action.files.newUntitledFile":         "file.new",
	"workbench.action.files.openFolder":              "folder.open",
	"workbench.view.explorer":                        "view.files",
	"workbench.view.search":                          "view.search",
	"workbench.action.findInFiles":                   "view.search",
	"workbench.view.scm":                             "view.git",
	"workbench.action.toggleSidebarVisibility":       "panel.left",
	"workbench.action.togglePanel":                   "panel.bottom",
	"workbench.action.zoomIn":                        "view.zoomIn",
	"workbench.action.zoomOut":                       "view.zoomOut",
	"workbench.action.zoomReset":                     "view.zoomReset",
	"workbench.action.terminal.toggleTerminal":       "terminal.toggle",
	"workbench.action.terminal.new":                  "terminal.new",
	"actions.find":                                   "editor.find",
	"editor.action.startFindReplaceAction":           "editor.replace",
	"workbench.action.splitEditor":                   "editor.split",
	"workbench.action.navigateBack":                  "nav.back",
	"workbench.action.navigateForward":               "nav.forward",
	"editor.action.triggerSuggest":                   "editor.suggest",
	"editor.action.revealDefinition":                 "editor.definition",
	"editor.action.goToImplementation":               "editor.implementation",
	"editor.action.rename":                           "editor.rename",
	"editor.action.goToReferences":                   "editor.references",
	"references-view.findReferences":                 "editor.references",
	"editor.action.marker.nextInFiles":               "editor.nextProblem",
	"editor.action.marker.prevInFiles":               "editor.previousProblem",
	"git.commit":                                     "git.commit",
	"git.clean":                                      "git.discardFile",
	"workbench.action.openSettings":                  "settings.open",
	"renameFile":                                     "tree.rename",
	"deleteFile":                                     "tree.delete",
	"moveFileToTrash":                                "tree.delete",
	"explorer.newFile":                               "tree.newFile",
	"explorer.newFolder":                             "tree.newFolder",
	"workbench.files.action.collapseExplorerFolders": "tree.collapseAll",
	"editor.action.commentLine":                      "editor.toggleComment",
	"editor.action.blockComment":                     "editor.toggleBlockComment",
	"editor.action.deleteLines":                      "editor.deleteLine",
	"editor.action.copyLinesDownAction":              "editor.duplicateLinesDown",
	"editor.action.moveLinesUpAction":                "editor.moveLinesUp",
	"editor.action.moveLinesDownAction":              "editor.moveLinesDown",
	"editor.action.addSelectionToNextFindMatch":      "editor.selectNext",
	"editor.action.selectHighlights":                 "editor.selectAllMatches",
	"editor.action.insertCursorAbove":                "editor.addCursorAbove",
	"editor.action.insertCursorBelow":                "editor.addCursorBelow",
	"editor.action.smartSelect.expand":               "editor.selectLarger",
	"editor.action.smartSelect.shrink":               "editor.selectSmaller",
	"expandLineSelection":                            "editor.selectLine",
	"editor.action.joinLines":                        "editor.joinLines",
	"editor.action.indentLines":                      "editor.indent",
	"editor.action.outdentLines":                     "editor.outdent",
	"editor.action.insertLineAfter":                  "editor.newlineBelow",
	"editor.action.insertLineBefore":                 "editor.newlineAbove",
	"editor.fold":                                    "editor.fold",
	"editor.unfold":                                  "editor.unfold",
	"editor.foldAll":                                 "editor.foldAll",
	"editor.unfoldAll":                               "editor.unfoldAll",
	"editor.action.nextMatchFindAction":              "editor.findNext",
	"editor.action.previousMatchFindAction":          "editor.findPrevious",
	"editor.action.showHover":                        "editor.showHover",
	"editor.action.jumpToBracket":                    "editor.moveToBracket",
	"editor.action.toggleWordWrap":                   "editor.toggleSoftWrap",
	"editor.action.organizeImports":                  "editor.organizeImports",

	"workbench.files.action.showActiveFileInExplorer": "tree.revealActive",
}

func mapKeybindings(raw []json.RawMessage, goos string) ([]keymap.Binding, int) {
	var bindings []keymap.Binding
	for _, entry := range raw {
		if binding, ok := mapKeybinding(entry, goos); ok {
			bindings = append(bindings, binding)
		}
	}
	return bindings, len(raw) - len(bindings)
}

func mapKeybinding(raw json.RawMessage, goos string) (keymap.Binding, bool) {
	var entry struct {
		Key     string `json:"key"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return keymap.Binding{}, false
	}
	command, removal := strings.CutPrefix(entry.Command, "-")
	action, ok := vscodeActions[command]
	if !ok {
		return keymap.Binding{}, false
	}
	keys := strings.TrimSpace(entry.Key)
	chord, err := keymap.Parse(keys, goos)
	if err != nil || standardEditKey(chord[0], goos) {
		return keymap.Binding{}, false
	}
	when := bindingWhen(action)
	if removal {
		action = "-" + action
	}
	return keymap.Binding{Action: action, Keys: keys, When: when}, true
}

func bindingWhen(action string) string {
	switch {
	case action == "git.commit":
		return "gitCommitFocus"
	case strings.HasPrefix(action, "tree."):
		return "treeFocus"
	case strings.HasPrefix(action, "editor.") && action != "editor.split":
		return "editorFocus"
	default:
		return ""
	}
}

func standardEditKey(key keymap.Key, goos string) bool {
	mod := keymap.Ctrl
	if goos == "darwin" {
		mod = keymap.Meta
	}
	switch {
	case key.Mods == mod:
		return strings.Contains("acvxz", key.Code) || goos == "windows" && key.Code == "y"
	case key.Mods == mod|keymap.Shift:
		return key.Code == "z"
	default:
		return false
	}
}
