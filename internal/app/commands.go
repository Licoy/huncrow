package app

import (
	"strings"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/keymap"
)

const (
	actionOnboarding            = "onboarding.show"
	actionImportVSCode          = "import.vscode"
	actionWindowNew             = "window.new"
	actionWorkspaceAddFolder    = "workspace.addFolder"
	actionWorkspaceOpenFile     = "workspace.openFile"
	actionWorkspaceSaveAs       = "workspace.saveAs"
	actionWorkspaceOpenConfig   = "workspace.openConfig"
	actionProjectOpenRecent     = "project.openRecent"
	actionFileOpenRecent        = "file.openRecent"
	actionFileReload            = "file.reload"
	actionToggleColumnSelection = "editor.toggleColumnSelection"
	actionToggleVimMode         = "editor.toggleVimMode"
	actionPeekDefinition        = "editor.peekDefinition"
	actionPeekImplementation    = "editor.peekImplementation"
	actionDiffEditSource        = "diff.editSource"
	actionGitDiscardFile        = "git.discardFile"
	actionTreeRefresh           = "tree.refresh"
	actionTreeRevealActive      = "tree.revealActive"
	actionTreeCopy              = "tree.copy"
	actionTreePaste             = "tree.paste"
	actionViewZoomIn            = "view.zoomIn"
	actionViewZoomOut           = "view.zoomOut"
	actionViewZoomReset         = "view.zoomReset"
)

// commands is the workbench's command table: what each action of the
// keymap does. Actions of features still to come say so.
func (w *Workbench) commands() map[string]func() {
	cmds := map[string]func(){
		actionCheckUpdates:         w.checkForUpdates,
		actionOnboarding:           w.openOnboarding,
		actionImportVSCode:         w.openVSCodeImport,
		"omnibar.files":            func() { w.openOmni("") },
		"omnibar.commands":         func() { w.openOmni(prefixCommands) },
		"omnibar.symbols":          func() { w.openOmni(prefixSymbols) },
		"omnibar.line":             func() { w.openOmni(prefixLine) },
		"file.save":                w.saveActive,
		actionSaveAs:               w.saveAsActive,
		"file.saveAll":             w.saveAll,
		actionFileReload:           w.reloadActiveFile,
		"tab.close":                w.closeActive,
		actionTabReopenClosed:      w.reopenClosedTab,
		actionTabPin:               w.toggleActiveTabSticky,
		"file.new":                 func() { w.newUntitledTab() },
		actionWindowNew:            w.newWindow,
		"folder.open":              w.chooseFolder,
		actionWorkspaceAddFolder:   w.chooseAddFolders,
		actionWorkspaceOpenFile:    w.chooseWorkspaceFile,
		actionWorkspaceSaveAs:      w.saveWorkspaceAs,
		actionWorkspaceOpenConfig:  w.openWorkspaceConfigFile,
		actionRemoteSSHConnect:     w.remoteSSHConnect,
		actionRemoteSSHOpenFolder:  w.remoteSSHOpenFolder,
		actionRemoteSSHClose:       w.remoteSSHClose,
		actionRemoteSSHReconnect:   w.remoteSSHReconnect,
		actionRemoteSSHNewTerminal: w.remoteSSHNewTerminal,
		actionRemoteSSHEditConfig:  w.remoteSSHEditConfig,
		actionRemoteSSHPortForward: w.remoteSSHPortForward,
		actionProjectOpenRecent:    func() { w.openPicker(pickProject) },
		actionFileOpenRecent:       func() { w.openPicker(pickRecentFile) },
		"view.files":               func() { w.showView(viewFiles) },
		"view.search":              w.focusSearch,
		"view.git":                 func() { w.showView(viewGit) },
		"view.structure":           w.toggleStructure,
		"view.ai":                  w.toggleAI,
		actionViewZoomIn:           w.zoomIn,
		actionViewZoomOut:          w.zoomOut,
		actionViewZoomReset:        w.zoomReset,
		"ai.togglePanelSide":       w.toggleAIPanelSide,
		"ai.send":                  w.aiSendFromCommand,
		"ai.newline":               w.aiInsertNewlineCommand,
		"ai.cancel":                w.aiCancel,
		"ai.newChat":               w.aiNewChat,
		"ai.focusInput":            w.aiFocusInput,
		"ai.addToChat":             w.aiAddCurrentFileRef,
		"ai.history":               w.aiOpenHistoryCommand,
		"panel.left":               func() { w.leftOpen = !w.leftOpen },
		"panel.bottom": func() {
			w.bottomOpen = !w.bottomOpen
			if !w.bottomOpen {
				w.bottomMax = false
			}
		},
		"terminal.toggle":         w.toggleTerminal,
		"terminal.new":            func() { w.newTerminal("") },
		"terminal.next":           func() { w.switchTerminal(1) },
		"terminal.previous":       func() { w.switchTerminal(-1) },
		"editor.find":             func() { w.runEditor(editor.Find) },
		"editor.replace":          func() { w.runEditor(editor.FindReplace) },
		"editor.split":            w.splitActiveEditor,
		"editor.moveToOtherGroup": w.moveActiveToOtherGroup,
		"editor.focusOtherGroup":  w.focusOtherGroup,
		"nav.back":                w.goBack,
		"nav.forward":             w.goForward,
		"editor.suggest":          func() { w.runEditor(editor.ShowCompletions) },
		"editor.definition":       func() { w.runEditor(editor.GoToDefinition) },
		"editor.implementation":   w.goToImplementationInActiveTab,
		actionPeekDefinition:      func() { w.peekSymbol(w.activeTab(), lookupPeekDefinition) },
		actionPeekImplementation:  func() { w.peekSymbol(w.activeTab(), lookupPeekImplementation) },
		"editor.references":       w.findUsagesInActiveTab,
		actionNextProblem:         func() { w.navigateProblem(1) },
		actionPreviousProblem:     func() { w.navigateProblem(-1) },
		actionRenameSymbol:        func() { w.startSymbolRename(w.activeTab()) },
		actionQuickFix:            func() { w.requestQuickFix(w.activeTab(), nil) },
		actionOrganizeImports:     func() { w.runOrganizeImports(w.activeTab()) },
		actionFormatDocument:      func() { w.runFormatAction(w.activeTab(), actionFormatDocument) },
		actionFormatSelection:     func() { w.runFormatAction(w.activeTab(), actionFormatSelection) },
		actionFormatWith:          func() { w.runFormatAction(w.activeTab(), actionFormatWith) },
		actionSnippetsInsert:      func() { w.openSnippetPicker(snippetPickInsert) },
		actionSnippetsSurround:    func() { w.openSnippetPicker(snippetPickSurround) },
		actionSnippetsManage:      w.openSnippetsPage,

		actionToggleColumnSelection: w.toggleColumnSelectionMode,
		actionToggleVimMode:         w.toggleVimMode,

		// The commit box lands with M3.
		"git.commit": func() { w.commit(commitPlain) },

		"git.commitMessageHistory":  w.openCommitMessageHistory,
		"git.commitMessagePrev":     func() { w.cycleCommitMessage(-1) },
		"git.commitMessageNext":     func() { w.cycleCommitMessage(1) },
		"git.generateCommitMessage": w.runGenerateCommitMessage,
		"git.setIdentity":           w.setGitIdentity,
		"git.openCommitOnHosting":   w.openGitCommitOnHosting,
		"git.createPullRequest":     w.createGitPullRequest,

		"git.focusCommit":         w.focusGitCommit,
		"git.push":                func() { w.openPushForm("", false) },
		"git.update":              func() { w.updateGit(false) },
		"git.rollback":            w.rollbackGit,
		actionGitDiscardFile:      w.discardActiveFile,
		"git.nextChange":          func() { w.navigateGitChange(editor.NextHunk) },
		"git.prevChange":          func() { w.navigateGitChange(editor.PreviousHunk) },
		"git.stageHunk":           func() { w.gitCaretChange(w.stageGutterChange) },
		"git.showLineDiff":        func() { w.gitCaretChange(w.openGutterChange) },
		"git.quickMenu":           w.openGitQuickMenu,
		"git.branches":            w.toggleBranches,
		actionGitSwitchRepo:       func() { w.openRepoPicker(false) },
		actionGitUpdateSubmodules: func() { w.runSubmoduleUpdate(gitx.SubmoduleUpdateOptions{Init: true, Recursive: true}) },
		actionGitSyncSubmodules:   func() { w.runSubmoduleSync(nil, true) },
		"git.updateWithOptions":   func() { w.updateGit(true) },
		"git.stash":               func() { w.openStashForm(nil) },
		"git.merge":               w.openMergeForm,
		"git.manageRemotes":       w.openRemotesForm,
		"git.clone":               w.openCloneForm,
		"git.worktrees":           w.openWorktreesForm,
		"git.fetch":               w.fetchGit,
		"git.pull":                func() { w.runRemote(remotePull) },
		"git.newBranch":           func() { w.openBranchForm("", "") },
		"git.submitPush": func() {
			if w.form != nil && w.form.modSubmit && w.ask == nil {
				w.form.trySubmit()
			}
		},
		"git.annotate":              func() { w.gitFileAction("git.annotate") },
		"git.fileHistory":           func() { w.gitFileAction("git.fileHistory") },
		"git.selectionHistory":      func() { w.gitFileAction("git.selectionHistory") },
		"git.compareWithRevision":   func() { w.gitFileAction("git.compareWithRevision") },
		"git.compareWithBranch":     func() { w.gitFileAction("git.compareWithBranch") },
		"git.compareWithStaged":     func() { w.gitFileAction("git.compareWithStaged") },
		"git.compareWithHead":       func() { w.gitFileAction("git.compareWithHead") },
		"git.openOnHosting":         func() { w.gitFileAction("git.openOnHosting") },
		"git.copyHostingLink":       func() { w.gitFileAction("git.copyHostingLink") },
		"git.showLog":               w.showGitLog,
		"git.log.focusFilter":       w.focusGitLogFilter,
		"git.log.copyHash":          func() { w.copyGitLogHashes(gitLogEntryCommits(w.git.log.selectedEntries(w.gitLogSingleRepo()))) },
		"git.cherryPick":            func() { w.runGitLogAction("git.cherryPick") },
		"git.revertCommit":          func() { w.runGitLogAction("git.revertCommit") },
		"git.resetToCommit":         func() { w.runGitLogAction("git.resetToCommit") },
		"git.rewordCommit":          func() { w.runGitLogAction("git.rewordCommit") },
		"git.interactiveRebase":     func() { w.runGitLogAction("git.interactiveRebase") },
		"rebase.pick":               func() { w.runGitLogAction("rebase.pick") },
		"rebase.reword":             func() { w.runGitLogAction("rebase.reword") },
		"rebase.edit":               func() { w.runGitLogAction("rebase.edit") },
		"rebase.squash":             func() { w.runGitLogAction("rebase.squash") },
		"rebase.fixup":              func() { w.runGitLogAction("rebase.fixup") },
		"rebase.drop":               func() { w.runGitLogAction("rebase.drop") },
		"rebase.moveUp":             func() { w.runGitLogAction("rebase.moveUp") },
		"rebase.moveDown":           func() { w.runGitLogAction("rebase.moveDown") },
		"git.continue":              w.continueGitOperation,
		"git.abort":                 w.askAbortGitOperation,
		"git.skip":                  w.skipGitOperation,
		"git.resolveConflicts":      func() { w.openGitConflicts(nil) },
		"merge.nextDifference":      func() { w.navigateMerge(1) },
		"merge.prevDifference":      func() { w.navigateMerge(-1) },
		"merge.applyNonConflicting": func() { w.applyNonConflictingMerge(w.activeTab(), mergeResult) },
		"merge.resolveSimple":       func() { w.resolveSimpleMerge(w.activeTab()) },
		"merge.acceptLeft":          func() { w.acceptActiveMerge(resolveConflictOurs) },
		"merge.acceptRight":         func() { w.acceptActiveMerge(resolveConflictTheirs) },
		actionDiffEditSource:        w.editDiffSource,
		"git.toggleStageChanges":    w.toggleSelectedGitChanges,
		"git.showChangesDiff":       w.showGitDiffCommand,
		"git.openChangesFile":       func() { w.openGitChangeItemFiles(w.selectedGitChangeItems()) },
		"git.rollbackChanges":       func() { w.rollbackGitChangeItems(w.selectedGitChangeItems()) },
		"settings.open":             w.openSettingsPage,
		"tree.rename":               func() { w.startRename(w.selectedPath()) },
		"tree.open":                 w.openSelected,
		"tree.delete":               w.trashSelected,
		"tree.newFile":              func() { w.startCreate(false) },
		"tree.newFolder":            func() { w.startCreate(true) },
		"tree.collapseAll":          w.collapseAll,
		actionTreeRefresh:           w.refreshFileTree,
		actionTreeRevealActive:      w.revealActiveFile,
		actionTreeCopy:              w.copySelectedTree,
		actionTreePaste:             w.pasteTree,
		actionPythonRunFile:         w.runActivePythonFile,
		actionPythonSelectEnv:       w.openPythonEnvPicker,
	}
	if w.supportsAction(actionInstallShellCommand) {
		cmds[actionInstallShellCommand] = func() { w.changeShellCommand(true) }
		cmds[actionUninstallShellCommand] = func() { w.changeShellCommand(false) }
	}
	if w.supportsAction(actionWSLOpenFolder) {
		cmds[actionWSLOpenFolder] = func() { w.openWSLPicker(wslPickOpenFolder) }
		cmds[actionWSLNewTerminal] = func() { w.openWSLPicker(wslPickNewTerminal) }
	}
	for _, action := range keymap.Actions() {
		name, isEditor := strings.CutPrefix(action, "editor.")
		if isEditor && cmds[action] == nil {
			if cmd, ok := editor.CommandNamed(name); ok {
				cmds[action] = func() { w.runEditor(cmd) }
			}
		}
	}
	return cmds
}

func (w *Workbench) newWindow() {
	if w.host != nil {
		w.host.newWindow()
	}
}

func (w *Workbench) supportsAction(action string) bool {
	switch action {
	case actionInstallShellCommand, actionUninstallShellCommand:
		return w.goos == "darwin"
	case actionWSLOpenFolder, actionWSLNewTerminal:
		return w.goos == "windows"
	default:
		return true
	}
}

// run runs action, as its keys or a control ask.
func (w *Workbench) run(action string) {
	if fn := w.cmds[action]; fn != nil {
		fn()
	}
}

// runEditor runs cmd in the editor of the active tab, if it shows one.
func (w *Workbench) runEditor(cmd editor.Command) {
	if t := w.activeTab(); t != nil && t.st != nil {
		w.runEditorCommand(t, cmd)
	}
}
