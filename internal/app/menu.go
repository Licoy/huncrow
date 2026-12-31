package app

import (
	"log"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

const (
	huncrowRepoURL          = "https://github.com/Licoy/huncrow"
	huncrowIssuesURL        = huncrowRepoURL + "/issues"
	huncrowLicenseURL       = huncrowRepoURL + "/blob/main/LICENSE"
	huncrowQQGroupURL       = "https://qm.qq.com/q/LtoEiTocg0"
	titleBarMenuIDPrefix    = "titlebar-menu-"
	titleBarHamburgerMenuID = "titlebar-menu-all"
	// dockRecentDocsMax matches MyGo's maxRecentDocuments (recent_docs.go) and
	// AppKit's NSDocumentController.maximumRecentDocumentCount.
	dockRecentDocsMax = 10
)

// titleBarMenuSection describes one top-level menu in the Windows/Linux
// custom title bar menu bar.
type titleBarMenuSection struct {
	id    string
	label string
	build func() []menuEntry
}

// nativeMenuSnapshot tracks dynamic workbench state reflected in the macOS
// native menu bar (checkmarks and enabled states) so syncNativeAppMenu only
// rebuilds the native menu when something actually changed.
type nativeMenuSnapshot struct {
	hasWS         bool
	isMultiRoot   bool
	isRemote      bool
	hasWSFile     bool
	hasTabs       bool
	canCloseTab   bool
	canReopenTab  bool
	canCloseAll   bool
	leftOpen      bool
	structureOpen bool
	aiOpen        bool
	bottomOpen    bool
	bottomMax     bool
	wrap          bool
	minimap       bool
	tabsWrap      bool
	columnSel     bool
	vimMode       bool
	splitOpen     bool
	canMoveGroup  bool
	canBack       bool
	canForward    bool
	canClearTerm  bool
	hasEditor     bool
	hasWritable   bool
	canReload     bool
	vimCommand    bool
	recordingKey  bool
	zoom          int
}

func (w *Workbench) nativeMenuState() nativeMenuSnapshot {
	return nativeMenuSnapshot{
		hasWS:         w.ws != nil,
		isMultiRoot:   w.isMultiRoot(),
		isRemote:      w.isRemote(),
		hasWSFile:     w.ws != nil && w.ws.WorkspaceFile() != "",
		hasTabs:       len(w.tabs) > 0,
		canCloseTab:   w.canCloseActiveTab(),
		canReopenTab:  w.canReopenClosedTab(),
		canCloseAll:   w.hasUnpinnedTabs(),
		leftOpen:      w.leftOpen,
		structureOpen: w.structureVisible(),
		aiOpen:        w.aiOpen,
		bottomOpen:    w.bottomOpen,
		bottomMax:     w.bottomMax,
		wrap:          w.wrap,
		minimap:       w.set.EditorMinimap,
		tabsWrap:      w.set.WorkbenchTabsWrap,
		columnSel:     editorSelectionModeIsColumn(w.set.EditorSelectionMode),
		vimMode:       w.set.EditorVimMode,
		splitOpen:     w.splitOpen,
		canMoveGroup:  w.canMoveActiveToOtherGroup(),
		canBack:       w.nav.CanBack(),
		canForward:    w.nav.CanForward(),
		canClearTerm:  w.canClearActiveTerminal(),
		hasEditor:     w.hasEditor(),
		hasWritable:   w.hasWritableEditor(),
		canReload:     w.canReloadTab(w.activeTab()),
		vimCommand:    w.nativeMenuVimCommand(),
		recordingKey:  w.isRecordingShortcut(),
		zoom:          w.zoomPercent(),
	}
}

// syncNativeAppMenu keeps the macOS native menu bar's checkmarks and enabled
// states synchronized with workbench state with zero allocations on idle frames.
func (w *Workbench) syncNativeAppMenu() {
	if w.goos != "darwin" || !mygo.App.IsReady() || !w.isActiveWindow() {
		return
	}
	snap := w.nativeMenuState()
	if w.menuSynced && w.menuSnapshot == snap {
		return
	}
	w.rebuildAppMenu()
}

// rebuildAppMenu installs the macOS native application menu bar.
// On Windows and Linux, Huncrow uses TitleBarHidden with a custom title bar
// menu bar so SetMenu is kept macOS-only to avoid spawning a duplicate native
// Win32/GTK menu bar.
func (w *Workbench) rebuildAppMenu() {
	if w.goos != "darwin" || !mygo.App.IsReady() || !w.isActiveWindow() {
		return
	}
	w.menuSnapshot, w.menuSynced = w.nativeMenuState(), true
	mygo.App.SetMenu(w.buildAppMenu())
}

// buildAppMenu constructs the full VS Code-style macOS native application menu.
func (w *Workbench) buildAppMenu() *mygo.Menu {
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu, Submenu: w.nativeAppMenuItems()},
		{Label: locales.MenuFile(), Submenu: w.nativeFileMenuItems()},
		{Label: menuLabelEdit(), Submenu: w.nativeEditMenuItems()},
		{Label: locales.EditorMenuSelection(), Submenu: w.nativeSelectionMenuItems()},
		{Label: locales.MenuView(), Submenu: w.nativeViewMenuItems()},
		{Label: menuLabelGo(), Submenu: w.nativeGoMenuItems()},
		{Label: locales.PanelTerminal(), Submenu: w.nativeTerminalMenuItems()},
		{Role: mygo.RoleWindowMenu},
		{Role: mygo.RoleHelp, Submenu: w.nativeHelpMenuItems()},
	})
}

func (w *Workbench) menuClick(fn func()) func(*mygo.MenuItem, *mygo.Window) {
	run := func() {
		if w.isActiveWindow() && !w.hasSetupDialog() && !w.isRecordingShortcut() {
			w.vim.active.flushVimInsert()
			fn()
			w.rebuildAppMenu()
		}
	}
	return func(*mygo.MenuItem, *mygo.Window) {
		if w.win != nil {
			w.update(run)
			return
		}
		run()
	}
}

func (w *Workbench) nativeAppMenuItems() []*mygo.MenuItem {
	return []*mygo.MenuItem{
		{Role: mygo.RoleAbout},
		mygo.Separator(),
		{
			Label:       menuActionSettingsEllipsis(),
			Accelerator: w.nativeMenuAccel("settings.open"),
			Click:       w.menuClick(w.openSettingsPage),
		},
		{
			Label:    locales.SettingsCatKeys(),
			Disabled: w.opts.UserData == "",
			Click:    w.menuClick(w.openKeybindings),
		},
		{
			Label:    menuActionCheckUpdates(),
			Disabled: w.opts.Updates == nil,
			Click:    w.menuClick(func() { w.run(actionCheckUpdates) }),
		},
		mygo.Separator(),
		{Role: mygo.RoleServices, Submenu: []*mygo.MenuItem{}},
		mygo.Separator(),
		{Role: mygo.RoleHide},
		{Role: mygo.RoleHideOthers},
		{Role: mygo.RoleUnhide},
		mygo.Separator(),
		{Role: mygo.RoleQuit},
	}
}

func (w *Workbench) nativeRecentMenuItems() []*mygo.MenuItem {
	var recentItems []*mygo.MenuItem
	hasFolders := len(w.recentFolders) > 0
	hasFiles := len(w.recentFiles) > 0
	if !hasFolders && !hasFiles {
		recentItems = []*mygo.MenuItem{
			{Label: locales.MenuNoRecent(), Disabled: true},
		}
	} else {
		if hasFolders {
			if hasFiles {
				recentItems = append(recentItems, &mygo.MenuItem{Label: locales.MenuRecentFolders(), Disabled: true})
			}
			limit := min(len(w.recentFolders), recentMenuMax)
			for _, entry := range w.recentFolders[:limit] {
				e := entry
				title, _, tip, _ := recentEntryDisplay(e, w.opts.HomeDir)
				subtitle := strings.ReplaceAll(tip, "\n", ", ")
				recentItems = append(recentItems, &mygo.MenuItem{
					Label:    title,
					Subtitle: subtitle,
					Disabled: e.Missing,
					Click:    w.menuClick(func() { w.openRecentProject(e, false) }),
				})
			}
		}
		if hasFolders && hasFiles {
			recentItems = append(recentItems, mygo.Separator())
		}
		if hasFiles {
			if hasFolders {
				recentItems = append(recentItems, &mygo.MenuItem{Label: locales.MenuRecentFiles(), Disabled: true})
			}
			limit := min(len(w.recentFiles), recentMenuMax)
			for _, entry := range w.recentFiles[:limit] {
				e := entry
				recentItems = append(recentItems, &mygo.MenuItem{
					Label:    projectBaseName(e.Path),
					Subtitle: formatDisplayPath(e.Path, w.opts.HomeDir),
					Disabled: e.Missing,
					Click:    w.menuClick(func() { w.openRecentFile(e, false) }),
				})
			}
		}
	}
	return append(recentItems,
		mygo.Separator(),
		&mygo.MenuItem{
			Label:    locales.ActionClearRecent(),
			Disabled: !hasFolders && !hasFiles,
			Click:    w.menuClick(w.clearAllRecent),
		},
	)
}

// setRecentFolders stores the recent folders list and refreshes the native
// menus that show it.
func (w *Workbench) setRecentFolders(entries []session.RecentEntry) {
	if w.projects.open && w.projects.atTop() {
		// The list follows its rows by path, so one sorted above the row
		// in view would come in out of sight.
		w.projects.showTop()
	}
	w.recentFolders = entries
	w.rebuildAppMenu()
	w.syncDockMenu()
}

// syncDockMenu sets the New Window item on the macOS Dock icon's menu; macOS
// lists system recent documents above it automatically. The menu is app-wide,
// so its clicks go to the window host, which outlives this workbench.
func (w *Workbench) syncDockMenu() {
	if w.goos != "darwin" || w.host == nil || !mygo.App.IsReady() {
		return
	}
	host := w.host
	mygo.App.Dock.SetMenu(mygo.NewMenu([]*mygo.MenuItem{{
		Label: actionName(actionWindowNew),
		Click: func(*mygo.MenuItem, *mygo.Window) { host.newWindow() },
	}}))
}

// dockRecentPaths returns up to dockRecentDocsMax non-missing folder paths
// from entries in their original (newest-first) order.
func dockRecentPaths(entries []session.RecentEntry) []string {
	var paths []string
	for _, entry := range entries {
		if entry.Missing || entry.Path == "" || remoteuri.IsSSH(entry.Path) || workspace.IsUntitledID(entry.Path) {
			continue
		}
		paths = append(paths, entry.Path)
		if len(paths) == dockRecentDocsMax {
			break
		}
	}
	return paths
}

// recentDocsPlan determines how to update macOS's system recent documents from
// current (newest-first) to desired (newest-first). Returning ("", false) means
// current already matches desired.
func recentDocsPlan(current, desired []string, force bool) (add string, rebuild bool) {
	if !force && slices.Equal(current, desired) {
		return "", false
	}
	if !force && len(desired) > 0 {
		rest := slices.DeleteFunc(slices.Clone(current), func(p string) bool {
			return p == desired[0]
		})
		tail := len(desired) - 1
		if (len(rest) == tail || (len(desired) == dockRecentDocsMax && len(rest) >= tail)) &&
			slices.Equal(rest[:tail], desired[1:]) {
			return desired[0], false
		}
	}
	return "", true
}

// syncRecentDocuments incrementally updates macOS's system recent documents list
// to match entries, falling back to a full rebuild only when needed.
func (w *Workbench) syncRecentDocuments(entries []session.RecentEntry, force bool) {
	if w.goos != "darwin" || w.host == nil || !mygo.App.IsReady() {
		return
	}
	w.syncRecentDocumentPaths(dockRecentPaths(entries), force)
}

func (w *Workbench) syncRecentDocumentPaths(desired []string, force bool) {
	if w.goos != "darwin" || w.host == nil || !mygo.App.IsReady() {
		return
	}
	add, rebuild := recentDocsPlan(mygo.App.RecentDocuments(), desired, force)
	if add != "" {
		if err := mygo.App.AddRecentDocument(add); err != nil {
			log.Printf("huncrow: add recent document %q: %v", add, err)
		}
		return
	}
	if !rebuild {
		return
	}
	if err := mygo.App.ClearRecentDocuments(); err != nil {
		log.Printf("huncrow: clear recent documents: %v", err)
	}
	for i := len(desired) - 1; i >= 0; i-- {
		if err := mygo.App.AddRecentDocument(desired[i]); err != nil {
			log.Printf("huncrow: add recent document %q: %v", desired[i], err)
		}
	}
}

func (w *Workbench) nativeFileMenuItems() []*mygo.MenuItem {
	noUserData := w.opts.UserData == ""
	return []*mygo.MenuItem{
		{
			Label:       locales.ActionFileNew(),
			Accelerator: w.nativeMenuAccel("file.new"),
			Click:       w.menuClick(func() { w.run("file.new") }),
		},
		{
			Label:       actionName(actionWindowNew),
			Accelerator: w.nativeMenuAccel(actionWindowNew),
			Click:       w.menuClick(func() { w.run(actionWindowNew) }),
		},
		{
			Label: locales.OpenDocumentTitle(),
			Click: w.menuClick(w.chooseDocument),
		},
		{
			Label:       locales.ActionOpenFolderEllipsis(),
			Accelerator: w.nativeMenuAccel("folder.open"),
			Click:       w.menuClick(w.chooseFolder),
		},
		{
			Label:       locales.ActionWorkspaceOpenFile(),
			Accelerator: w.nativeMenuAccel(actionWorkspaceOpenFile),
			Click:       w.menuClick(w.chooseWorkspaceFile),
		},
		{
			Label:       locales.ActionWorkspaceAddFolder(),
			Accelerator: w.nativeMenuAccel(actionWorkspaceAddFolder),
			Disabled:    w.isRemote(),
			Click:       w.menuClick(w.chooseAddFolders),
		},
		{
			Label:       locales.ActionWorkspaceSaveAs(),
			Accelerator: w.nativeMenuAccel(actionWorkspaceSaveAs),
			Disabled:    w.ws == nil || w.isRemote(),
			Click:       w.menuClick(w.saveWorkspaceAs),
		},
		{
			Label:       actionName(actionRemoteSSHConnect),
			Accelerator: w.nativeMenuAccel(actionRemoteSSHConnect),
			Click:       w.menuClick(func() { w.run(actionRemoteSSHConnect) }),
		},
		{
			Label:       locales.GitClone(),
			Accelerator: w.nativeMenuAccel("git.clone"),
			Click:       w.menuClick(func() { w.run("git.clone") }),
		},
		{
			Label:   locales.MenuOpenRecent(),
			Submenu: w.nativeRecentMenuItems(),
		},
		{
			Label:       actionName(actionProjectOpenRecent),
			Accelerator: w.nativeMenuAccel(actionProjectOpenRecent),
			Click:       w.menuClick(func() { w.run(actionProjectOpenRecent) }),
		},
		{
			Label:       actionName(actionFileOpenRecent),
			Accelerator: w.nativeMenuAccel(actionFileOpenRecent),
			Click:       w.menuClick(func() { w.run(actionFileOpenRecent) }),
		},
		mygo.Separator(),
		{
			Label:       locales.ActionFileSave(),
			Accelerator: w.nativeMenuAccel("file.save"),
			Click:       w.menuClick(w.saveActive),
		},
		{
			Label:       locales.ActionFileSaveAs(),
			Accelerator: w.nativeMenuAccel(actionSaveAs),
			Click:       w.menuClick(w.saveAsActive),
		},
		{
			Label:       locales.ActionFileSaveAll(),
			Accelerator: w.nativeMenuAccel("file.saveAll"),
			Click:       w.menuClick(w.saveAll),
		},
		{
			Label:       actionName(actionFileReload),
			Accelerator: w.nativeMenuAccel(actionFileReload),
			Disabled:    !w.canReloadTab(w.activeTab()),
			Click:       w.menuClick(w.reloadActiveFile),
		},
		mygo.Separator(),
		{
			Label:       locales.SettingsTitle(),
			Accelerator: w.nativeMenuAccel("settings.open"),
			Click:       w.menuClick(w.openSettingsPage),
		},
		{
			Label:    locales.ActionOpenSettingsJSON(),
			Disabled: noUserData,
			Click:    w.menuClick(w.openSettings),
		},
		{
			Label:    locales.ActionOpenKeybindingsJSON(),
			Disabled: noUserData,
			Click:    w.menuClick(w.openKeybindings),
		},
		mygo.Separator(),
		{
			Label:       locales.ActionTabClose(),
			Accelerator: w.nativeMenuAccel("tab.close"),
			Disabled:    !w.canCloseActiveTab(),
			Click:       w.menuClick(w.closeActive),
		},
		{
			Label:       actionName(actionTabReopenClosed),
			Accelerator: w.nativeMenuAccel(actionTabReopenClosed),
			Disabled:    !w.canReopenClosedTab(),
			Click:       w.menuClick(w.reopenClosedTab),
		},
		{
			Label:    locales.ActionCloseAllTabs(),
			Disabled: !w.hasUnpinnedTabs(),
			Click:    w.menuClick(func() { w.closeTabs(tabCloseAllIDs(w.tabs)) }),
		},
		{
			Label:    w.closeWorkspaceLabel(),
			Disabled: w.ws == nil,
			Click:    w.menuClick(w.closeFolder),
		},
	}
}

func (w *Workbench) nativeEditMenuItems() []*mygo.MenuItem {
	return []*mygo.MenuItem{
		{Role: mygo.RoleUndo},
		{Role: mygo.RoleRedo},
		mygo.Separator(),
		{Role: mygo.RoleCut},
		{Role: mygo.RoleCopy},
		{Role: mygo.RolePaste},
		mygo.Separator(),
		{
			Label:       locales.ActionEditorFind(),
			Accelerator: w.nativeMenuAccel("editor.find"),
			Click: w.menuClick(func() {
				log, editor := w.shortcut("git.log.focusFilter"), w.shortcut("editor.find")
				if w.bottomOpen && w.section == sectionGitLog && w.git.log.focused && log.Single && log.Key == editor.Key && log.Mods == editor.Mods {
					w.focusGitLogFilter()
					return
				}
				w.run("editor.find")
			}),
		},
		{
			Label:       locales.ActionEditorReplace(),
			Accelerator: w.nativeMenuAccel("editor.replace"),
			Click:       w.menuClick(func() { w.run("editor.replace") }),
		},
		mygo.Separator(),
		{
			Label:    locales.EditorMenuToggleComment(),
			Disabled: !w.hasWritableEditor(),
			Click:    w.menuClick(func() { w.runEditor(editor.ToggleComment) }),
		},
	}
}

func (w *Workbench) nativeSelectionMenuItems() []*mygo.MenuItem {
	noEd := !w.hasEditor()
	noWrite := !w.hasWritableEditor()
	items := []*mygo.MenuItem{
		{Role: mygo.RoleSelectAll},
		{
			Label:    locales.EditorMenuExpandSelection(),
			Disabled: noEd,
			Click:    w.menuClick(func() { w.runEditor(editor.SelectLarger) }),
		},
		mygo.Separator(),
		{
			Label:    locales.EditorMenuSelectNextOccurrence(),
			Disabled: noEd,
			Click:    w.menuClick(func() { w.runEditor(editor.SelectNext) }),
		},
		{
			Label:    locales.EditorMenuSelectAllOccurrences(),
			Disabled: noEd,
			Click:    w.menuClick(func() { w.runEditor(editor.SelectAllMatches) }),
		},
		{
			Label:    locales.EditorMenuSplitIntoLines(),
			Disabled: noEd,
			Click:    w.menuClick(func() { w.runEditor(editor.SplitSelectionIntoLines) }),
		},
		mygo.Separator(),
		{
			Label:    menuActionMoveLineUp(),
			Disabled: noWrite,
			Click:    w.menuClick(func() { w.runEditor(editor.MoveLinesUp) }),
		},
		{
			Label:    menuActionMoveLineDown(),
			Disabled: noWrite,
			Click:    w.menuClick(func() { w.runEditor(editor.MoveLinesDown) }),
		},
		{
			Label:    menuActionDuplicateLineUp(),
			Disabled: noWrite,
			Click:    w.menuClick(func() { w.runEditor(editor.DuplicateLinesUp) }),
		},
		{
			Label:    menuActionDuplicateLineDown(),
			Disabled: noWrite,
			Click:    w.menuClick(func() { w.runEditor(editor.DuplicateLinesDown) }),
		},
	}
	var modeItems []*mygo.MenuItem
	if colItem := w.toggleColumnSelectionNativeItem(); colItem != nil {
		modeItems = append(modeItems, colItem)
	}
	if vimItem := w.toggleVimModeNativeItem(); vimItem != nil {
		modeItems = append(modeItems, vimItem)
	}
	if len(modeItems) > 0 {
		items = append(items, mygo.Separator())
		items = append(items, modeItems...)
	}
	return items
}

func (w *Workbench) nativeViewMenuItems() []*mygo.MenuItem {
	return []*mygo.MenuItem{
		{
			Label:       menuActionCommandPalette(),
			Accelerator: w.nativeMenuAccel("omnibar.commands"),
			Click:       w.menuClick(func() { w.run("omnibar.commands") }),
		},
		mygo.Separator(),
		{
			Label:       locales.ViewFiles(),
			Accelerator: w.nativeMenuAccel("view.files"),
			Click:       w.menuClick(func() { w.run("view.files") }),
		},
		{
			Label:       locales.ViewSearch(),
			Accelerator: w.nativeMenuAccel("view.search"),
			Click:       w.menuClick(func() { w.run("view.search") }),
		},
		{
			Label:       menuActionSourceControl(),
			Accelerator: w.nativeMenuAccel("view.git"),
			Click:       w.menuClick(func() { w.run("view.git") }),
		},
		{
			Label: locales.PanelProblems(),
			Click: w.menuClick(w.showProblemsPanel),
		},
		{
			Label: locales.PanelOutput(),
			Click: w.menuClick(w.showOutputPanel),
		},
		{
			Label:       locales.PanelTerminal(),
			Accelerator: w.nativeMenuAccel("terminal.toggle"),
			Click:       w.menuClick(func() { w.run("terminal.toggle") }),
		},
		mygo.Separator(),
		{
			Label:       locales.ActionPanelLeft(),
			Type:        mygo.MenuItemCheckbox,
			Checked:     w.leftOpen,
			Accelerator: w.nativeMenuAccel("panel.left"),
			Click:       w.menuClick(func() { w.run("panel.left") }),
		},
		{
			Label:       locales.ActionViewStructure(),
			Type:        mygo.MenuItemCheckbox,
			Checked:     w.structureVisible(),
			Accelerator: w.nativeMenuAccel("view.structure"),
			Click:       w.menuClick(func() { w.run("view.structure") }),
		},
		{
			Label:       locales.ActionViewAI(),
			Type:        mygo.MenuItemCheckbox,
			Checked:     w.aiOpen,
			Accelerator: w.nativeMenuAccel("view.ai"),
			Click:       w.menuClick(func() { w.run("view.ai") }),
		},
		{
			Label:       locales.ActionPanelBottom(),
			Type:        mygo.MenuItemCheckbox,
			Checked:     w.bottomOpen,
			Accelerator: w.nativeMenuAccel("panel.bottom"),
			Click:       w.menuClick(func() { w.run("panel.bottom") }),
		},
		{
			Label: w.bottomPanelMaximizeLabel(),
			Click: w.menuClick(w.toggleMaximizeBottomPanel),
		},
		{Role: mygo.RoleToggleFullScreen},
		mygo.Separator(),
		{
			Label:       locales.ActionSplitRight(),
			Accelerator: w.nativeMenuAccel("editor.split"),
			Click:       w.menuClick(func() { w.run("editor.split") }),
		},
		{
			Label:       locales.ActionMoveToOtherGroup(),
			Accelerator: w.nativeMenuAccel("editor.moveToOtherGroup"),
			Disabled:    !w.canMoveActiveToOtherGroup(),
			Click:       w.menuClick(func() { w.run("editor.moveToOtherGroup") }),
		},
		{
			Label:       locales.ActionFocusOtherGroup(),
			Accelerator: w.nativeMenuAccel("editor.focusOtherGroup"),
			Disabled:    !w.splitOpen,
			Click:       w.menuClick(func() { w.run("editor.focusOtherGroup") }),
		},
		mygo.Separator(),
		{
			Label:   locales.SettingEditorWordWrap(),
			Type:    mygo.MenuItemCheckbox,
			Checked: w.wrap,
			Click:   w.menuClick(w.toggleWordWrap),
		},
		{
			Label:   locales.SettingEditorMinimap(),
			Type:    mygo.MenuItemCheckbox,
			Checked: w.set.EditorMinimap,
			Click:   w.menuClick(w.toggleMinimap),
		},
		{
			Label:   locales.SettingWorkbenchTabsWrap(),
			Type:    mygo.MenuItemCheckbox,
			Checked: w.set.WorkbenchTabsWrap,
			Click:   w.menuClick(w.toggleTabsWrap),
		},
		mygo.Separator(),
		{
			Label:       locales.ActionViewZoomIn(),
			Accelerator: w.nativeMenuAccel(actionViewZoomIn),
			Disabled:    w.zoomPercent() >= settings.MaxWorkbenchZoom,
			Click:       w.menuClick(func() { w.run(actionViewZoomIn) }),
		},
		{
			Label:       locales.ActionViewZoomOut(),
			Accelerator: w.nativeMenuAccel(actionViewZoomOut),
			Disabled:    w.zoomPercent() <= settings.MinWorkbenchZoom,
			Click:       w.menuClick(func() { w.run(actionViewZoomOut) }),
		},
		{
			Label:       locales.ActionViewZoomReset(),
			Accelerator: w.nativeMenuAccel(actionViewZoomReset),
			Disabled:    w.zoomPercent() == settings.DefaultWorkbenchZoom,
			Click:       w.menuClick(func() { w.run(actionViewZoomReset) }),
		},
		mygo.Separator(),
		{
			Label: locales.CommandPickTheme(),
			Click: w.menuClick(func() { w.openPicker(pickTheme) }),
		},
		{
			Label: locales.CommandPickLocale(),
			Click: w.menuClick(func() { w.openPicker(pickLocale) }),
		},
	}
}

func (w *Workbench) nativeGoMenuItems() []*mygo.MenuItem {
	return []*mygo.MenuItem{
		{
			Label:       locales.ActionNavBack(),
			Accelerator: w.nativeMenuAccel("nav.back"),
			Disabled:    !w.nav.CanBack(),
			Click:       w.menuClick(func() { w.run("nav.back") }),
		},
		{
			Label:       locales.ActionNavForward(),
			Accelerator: w.nativeMenuAccel("nav.forward"),
			Disabled:    !w.nav.CanForward(),
			Click:       w.menuClick(func() { w.run("nav.forward") }),
		},
		mygo.Separator(),
		{
			Label:       locales.ActionOmnibarFiles(),
			Accelerator: w.nativeMenuAccel("omnibar.files"),
			Click:       w.menuClick(func() { w.run("omnibar.files") }),
		},
		{
			Label:       locales.ActionOmnibarSymbols(),
			Accelerator: w.nativeMenuAccel("omnibar.symbols"),
			Click:       w.menuClick(func() { w.run("omnibar.symbols") }),
		},
		{
			Label:       locales.StatusTooltipCursor(),
			Accelerator: w.nativeMenuAccel("omnibar.line"),
			Click:       w.menuClick(func() { w.run("omnibar.line") }),
		},
		{
			Label:       locales.ActionEditorDefinition(),
			Accelerator: w.nativeMenuAccel("editor.definition"),
			Click:       w.menuClick(func() { w.run("editor.definition") }),
		},
		{
			Label:       locales.ActionEditorImplementation(),
			Accelerator: w.nativeMenuAccel("editor.implementation"),
			Click:       w.menuClick(func() { w.run("editor.implementation") }),
		},
		{
			Label:       locales.ActionEditorReferences(),
			Accelerator: w.nativeMenuAccel("editor.references"),
			Click:       w.menuClick(func() { w.run("editor.references") }),
		},
		{
			Label:       locales.ActionEditorPeekDefinition(),
			Accelerator: w.nativeMenuAccel(actionPeekDefinition),
			Click:       w.menuClick(func() { w.run(actionPeekDefinition) }),
		},
		{
			Label:       locales.ActionEditorPeekImplementation(),
			Accelerator: w.nativeMenuAccel(actionPeekImplementation),
			Click:       w.menuClick(func() { w.run(actionPeekImplementation) }),
		},
	}
}

func (w *Workbench) nativeTerminalMenuItems() []*mygo.MenuItem {
	return []*mygo.MenuItem{
		{
			Label:       locales.ActionTerminalNew(),
			Accelerator: w.nativeMenuAccel("terminal.new"),
			Click:       w.menuClick(func() { w.run("terminal.new") }),
		},
		{
			Label:       locales.ActionTerminalToggle(),
			Accelerator: w.nativeMenuAccel("terminal.toggle"),
			Click:       w.menuClick(func() { w.run("terminal.toggle") }),
		},
		{
			Label:    menuActionClearTerminal(),
			Disabled: !w.canClearActiveTerminal(),
			Click:    w.menuClick(w.clearActiveTerminal),
		},
	}
}

func (w *Workbench) nativeHelpMenuItems() []*mygo.MenuItem {
	noUserData := w.opts.UserData == ""
	return []*mygo.MenuItem{
		{
			Label:       actionName(actionOnboarding),
			Accelerator: w.nativeMenuAccel(actionOnboarding),
			Click:       w.menuClick(w.openOnboarding),
		},
		{
			Label:       actionName(actionImportVSCode),
			Accelerator: w.nativeMenuAccel(actionImportVSCode),
			Click:       w.menuClick(w.openVSCodeImport),
		},
		mygo.Separator(),
		{
			Label: locales.SettingsCatKeys(),
			Click: w.menuClick(w.openKeyboardShortcuts),
		},
		{
			Label:    locales.ActionOpenSettingsJSON(),
			Disabled: noUserData,
			Click:    w.menuClick(w.openSettings),
		},
		{
			Label:    locales.ThemeOpenFolderButton(),
			Disabled: noUserData,
			Click:    w.menuClick(w.openThemesFolder),
		},
		mygo.Separator(),
		{
			Label: menuActionGitHubRepo(),
			Click: w.menuClick(w.openGitHub),
		},
		{
			Label:    menuActionCheckUpdates(),
			Disabled: w.opts.Updates == nil,
			Click:    w.menuClick(func() { w.run(actionCheckUpdates) }),
		},
	}
}

// titleBarMenuSections returns the top-level menus rendered in the custom
// title bar on Windows and Linux.
func (w *Workbench) titleBarMenuSections() []titleBarMenuSection {
	return []titleBarMenuSection{
		{id: "file", label: locales.MenuFile(), build: func() []menuEntry { return w.appFileMenuEntries(true) }},
		{id: "edit", label: menuLabelEdit(), build: w.appEditMenuEntries},
		{id: "selection", label: locales.EditorMenuSelection(), build: w.appSelectionMenuEntries},
		{id: "view", label: locales.MenuView(), build: w.appViewMenuEntries},
		{id: "go", label: menuLabelGo(), build: w.appGoMenuEntries},
		{id: "terminal", label: locales.PanelTerminal(), build: w.appTerminalMenuEntries},
		{id: "help", label: menuLabelHelp(), build: w.appHelpMenuEntries},
	}
}

// titleBarHamburgerEntries builds the collapsed hamburger menu for narrower
// Windows/Linux windows, with each top-level section as a cascading submenu.
func (w *Workbench) titleBarHamburgerEntries() []menuEntry {
	return []menuEntry{
		{Label: locales.MenuFile(), Sub: w.appFileMenuEntries(false)},
		{Label: menuLabelEdit(), Sub: w.appEditMenuEntries()},
		{Label: locales.EditorMenuSelection(), Sub: w.appSelectionMenuEntries()},
		{Label: locales.MenuView(), Sub: w.appViewMenuEntries()},
		{Label: menuLabelGo(), Sub: w.appGoMenuEntries()},
		{Label: locales.PanelTerminal(), Sub: w.appTerminalMenuEntries()},
		{Label: menuLabelHelp(), Sub: w.appHelpMenuEntries()},
	}
}

func (w *Workbench) appRecentMenuEntries() []menuEntry {
	var recent []menuEntry
	hasFolders := len(w.recentFolders) > 0
	hasFiles := len(w.recentFiles) > 0
	if !hasFolders && !hasFiles {
		recent = []menuEntry{{Label: locales.MenuNoRecent(), Disabled: true}}
	} else {
		if hasFolders {
			if hasFiles {
				recent = append(recent, menuEntry{Header: true, Label: locales.MenuRecentFolders()})
			}
			limit := min(len(w.recentFolders), recentMenuMax)
			for _, entry := range w.recentFolders[:limit] {
				e := entry
				title, _, tip, isWS := recentEntryDisplay(e, w.opts.HomeDir)
				icon := icons.Project
				if isWS {
					icon = icons.Files
				}
				recent = append(recent, menuEntry{
					Icon:     icon,
					Label:    title,
					Note:     strings.ReplaceAll(tip, "\n", ", "),
					Disabled: e.Missing,
					Do:       func() { w.openRecentProject(e, false) },
				})
			}
		}
		if hasFolders && hasFiles {
			recent = append(recent, menuEntry{Sep: true})
		}
		if hasFiles {
			if hasFolders {
				recent = append(recent, menuEntry{Header: true, Label: locales.MenuRecentFiles()})
			}
			limit := min(len(w.recentFiles), recentMenuMax)
			for _, entry := range w.recentFiles[:limit] {
				e := entry
				name := projectBaseName(e.Path)
				recent = append(recent, menuEntry{
					Image:    w.fileIcons(w.currentPalette()).File(name),
					Label:    name,
					Note:     formatDisplayPath(e.Path, w.opts.HomeDir),
					Disabled: e.Missing,
					Do:       func() { w.openRecentFile(e, false) },
				})
			}
		}
	}
	return append(recent,
		menuEntry{Sep: true},
		menuEntry{
			Label:    locales.ActionClearRecent(),
			Disabled: !hasFolders && !hasFiles,
			Do:       w.clearAllRecent,
		},
	)
}

func (w *Workbench) appFileMenuEntries(allowRecentSubmenu bool) []menuEntry {
	noUserData := w.opts.UserData == ""
	recentEntry := menuEntry{
		Label: locales.MenuOpenRecent(),
		Do:    w.toggleProjects,
	}
	if allowRecentSubmenu {
		recentEntry.Sub = w.appRecentMenuEntries()
		recentEntry.Do = nil
	}
	entries := []menuEntry{
		{
			Label:    locales.ActionFileNew(),
			Shortcut: w.shortcut("file.new").Text,
			Do:       func() { w.run("file.new") },
		},
		{
			Label:    actionName(actionWindowNew),
			Shortcut: w.shortcut(actionWindowNew).Text,
			Do:       func() { w.run(actionWindowNew) },
		},
		{
			Label: locales.OpenDocumentTitle(),
			Do:    w.chooseDocument,
		},
		{
			Label:    locales.ActionOpenFolderEllipsis(),
			Shortcut: w.shortcut("folder.open").Text,
			Do:       w.chooseFolder,
		},
		{
			Label:    locales.ActionWorkspaceOpenFile(),
			Shortcut: w.shortcut(actionWorkspaceOpenFile).Text,
			Do:       w.chooseWorkspaceFile,
		},
		{
			Label:    locales.ActionWorkspaceAddFolder(),
			Shortcut: w.shortcut(actionWorkspaceAddFolder).Text,
			Disabled: w.isRemote(),
			Do:       w.chooseAddFolders,
		},
		{
			Label:    locales.ActionWorkspaceSaveAs(),
			Shortcut: w.shortcut(actionWorkspaceSaveAs).Text,
			Disabled: w.ws == nil || w.isRemote(),
			Do:       w.saveWorkspaceAs,
		},
		{
			Label:    actionName(actionRemoteSSHConnect),
			Shortcut: w.shortcut(actionRemoteSSHConnect).Text,
			Do:       func() { w.run(actionRemoteSSHConnect) },
		},
		{Label: locales.GitClone(), Shortcut: w.shortcut("git.clone").Text, Do: func() { w.run("git.clone") }},
		recentEntry,
		{
			Label:    actionName(actionProjectOpenRecent),
			Shortcut: w.shortcut(actionProjectOpenRecent).Text,
			Do:       func() { w.run(actionProjectOpenRecent) },
		},
		{
			Label:    actionName(actionFileOpenRecent),
			Shortcut: w.shortcut(actionFileOpenRecent).Text,
			Do:       func() { w.run(actionFileOpenRecent) },
		},
		{Sep: true},
		{
			Label:    locales.ActionFileSave(),
			Shortcut: w.shortcut("file.save").Text,
			Do:       w.saveActive,
		},
		{
			Label:    locales.ActionFileSaveAs(),
			Shortcut: w.shortcut(actionSaveAs).Text,
			Disabled: !w.activeTab().canSaveAs(),
			Do:       w.saveAsActive,
		},
		{
			Label:    locales.ActionFileSaveAll(),
			Shortcut: w.shortcut("file.saveAll").Text,
			Do:       w.saveAll,
		},
		{
			Label:    actionName(actionFileReload),
			Shortcut: w.shortcut(actionFileReload).Text,
			Disabled: !w.canReloadTab(w.activeTab()),
			Do:       w.reloadActiveFile,
		},
		{Sep: true},
		{
			Label:    locales.SettingsTitle(),
			Shortcut: w.shortcut("settings.open").Text,
			Do:       w.openSettingsPage,
		},
		{
			Label:    locales.ActionOpenSettingsJSON(),
			Disabled: noUserData,
			Do:       w.openSettings,
		},
		{
			Label:    locales.ActionOpenKeybindingsJSON(),
			Disabled: noUserData,
			Do:       w.openKeybindings,
		},
		{Sep: true},
		{
			Label:    locales.ActionTabClose(),
			Shortcut: w.shortcut("tab.close").Text,
			Disabled: !w.canCloseActiveTab(),
			Do:       w.closeActive,
		},
		{
			Label:    actionName(actionTabReopenClosed),
			Shortcut: w.shortcut(actionTabReopenClosed).Text,
			Disabled: !w.canReopenClosedTab(),
			Do:       w.reopenClosedTab,
		},
		{
			Label:    locales.ActionCloseAllTabs(),
			Disabled: !w.hasUnpinnedTabs(),
			Do:       func() { w.closeTabs(tabCloseAllIDs(w.tabs)) },
		},
		{
			Label:    w.closeWorkspaceLabel(),
			Disabled: w.ws == nil,
			Do:       w.closeFolder,
		},
	}
	if w.isWindows() {
		entries = slices.Insert(entries, 4, menuEntry{
			Label: actionName(actionWSLOpenFolder),
			Do:    func() { w.run(actionWSLOpenFolder) },
		})
	}
	return entries
}

func (w *Workbench) appEditMenuEntries() []menuEntry {
	mod := w.editorModFlag()
	noEd := !w.hasEditor()
	noWrite := !w.hasWritableEditor()
	return []menuEntry{
		{
			Label:    locales.ActionUndo(),
			Shortcut: w.editorShortcut(mod, "z"),
			Disabled: noWrite,
			Do:       func() { w.runEditor(editor.Undo) },
		},
		{
			Label:    menuActionRedo(),
			Shortcut: w.redoShortcut(),
			Disabled: noWrite,
			Do:       func() { w.runEditor(editor.Redo) },
		},
		{Sep: true},
		{
			Label:    locales.EditorMenuCut(),
			Shortcut: w.editorShortcut(mod, "x"),
			Disabled: noWrite,
			Do:       func() { w.runEditor(editor.Cut) },
		},
		{
			Label:    locales.EditorMenuCopy(),
			Shortcut: w.editorShortcut(mod, "c"),
			Disabled: noEd,
			Do:       func() { w.runEditor(editor.Copy) },
		},
		{
			Label:    locales.EditorMenuPaste(),
			Shortcut: w.editorShortcut(mod, "v"),
			Disabled: noWrite,
			Do:       func() { w.runEditor(editor.Paste) },
		},
		{Sep: true},
		{
			Label:    locales.ActionEditorFind(),
			Shortcut: w.shortcut("editor.find").Text,
			Do:       func() { w.run("editor.find") },
		},
		{
			Label:    locales.ActionEditorReplace(),
			Shortcut: w.shortcut("editor.replace").Text,
			Do:       func() { w.run("editor.replace") },
		},
		{Sep: true},
		{
			Label:    locales.EditorMenuToggleComment(),
			Shortcut: w.shortcut("editor.toggleComment").Text,
			Disabled: noWrite,
			Do:       func() { w.runEditor(editor.ToggleComment) },
		},
	}
}

func (w *Workbench) appSelectionMenuEntries() []menuEntry {
	mod := w.editorModFlag()
	noEd := !w.hasEditor()
	noWrite := !w.hasWritableEditor()
	entries := []menuEntry{
		{
			Label:    locales.EditorMenuSelectAll(),
			Shortcut: w.editorShortcut(mod, "a"),
			Disabled: noEd,
			Do:       func() { w.runEditor(editor.SelectAll) },
		},
		{
			Label:    locales.EditorMenuExpandSelection(),
			Shortcut: w.shortcut("editor.selectLarger").Text,
			Disabled: noEd,
			Do:       func() { w.runEditor(editor.SelectLarger) },
		},
		{Sep: true},
		{
			Label:    locales.EditorMenuSelectNextOccurrence(),
			Shortcut: w.shortcut("editor.selectNext").Text,
			Disabled: noEd,
			Do:       func() { w.runEditor(editor.SelectNext) },
		},
		{
			Label:    locales.EditorMenuSelectAllOccurrences(),
			Shortcut: w.shortcut("editor.selectAllMatches").Text,
			Disabled: noEd,
			Do:       func() { w.runEditor(editor.SelectAllMatches) },
		},
		{
			Label:    locales.EditorMenuSplitIntoLines(),
			Disabled: noEd,
			Do:       func() { w.runEditor(editor.SplitSelectionIntoLines) },
		},
		{Sep: true},
		{
			Label:    menuActionMoveLineUp(),
			Shortcut: w.shortcut("editor.moveLinesUp").Text,
			Disabled: noWrite,
			Do:       func() { w.runEditor(editor.MoveLinesUp) },
		},
		{
			Label:    menuActionMoveLineDown(),
			Shortcut: w.shortcut("editor.moveLinesDown").Text,
			Disabled: noWrite,
			Do:       func() { w.runEditor(editor.MoveLinesDown) },
		},
		{
			Label:    menuActionDuplicateLineUp(),
			Shortcut: w.editorShortcut(keymap.Shift|keymap.Alt, "up"),
			Disabled: noWrite,
			Do:       func() { w.runEditor(editor.DuplicateLinesUp) },
		},
		{
			Label:    menuActionDuplicateLineDown(),
			Shortcut: w.shortcut("editor.duplicateLinesDown").Text,
			Disabled: noWrite,
			Do:       func() { w.runEditor(editor.DuplicateLinesDown) },
		},
	}
	var modeEntries []menuEntry
	if colEntry, ok := w.toggleColumnSelectionMenuEntry(); ok {
		modeEntries = append(modeEntries, colEntry)
	}
	if vimEntry, ok := w.toggleVimModeMenuEntry(); ok {
		modeEntries = append(modeEntries, vimEntry)
	}
	if len(modeEntries) > 0 {
		entries = append(entries, menuEntry{Sep: true})
		entries = append(entries, modeEntries...)
	}
	return entries
}

func (w *Workbench) appViewMenuEntries() []menuEntry {
	return []menuEntry{
		{
			Label:    menuActionCommandPalette(),
			Shortcut: w.shortcut("omnibar.commands").Text,
			Do:       func() { w.run("omnibar.commands") },
		},
		{Sep: true},
		{
			Label:    locales.ViewFiles(),
			Shortcut: w.shortcut("view.files").Text,
			Do:       func() { w.run("view.files") },
		},
		{
			Label:    locales.ViewSearch(),
			Shortcut: w.shortcut("view.search").Text,
			Do:       func() { w.run("view.search") },
		},
		{
			Label:    menuActionSourceControl(),
			Shortcut: w.shortcut("view.git").Text,
			Do:       func() { w.run("view.git") },
		},
		{
			Label: locales.PanelProblems(),
			Do:    w.showProblemsPanel,
		},
		{
			Label: locales.PanelOutput(),
			Do:    w.showOutputPanel,
		},
		{
			Label:    locales.PanelTerminal(),
			Shortcut: w.shortcut("terminal.toggle").Text,
			Do:       func() { w.run("terminal.toggle") },
		},
		{Sep: true},
		{
			Label:    locales.ActionPanelLeft(),
			Shortcut: w.shortcut("panel.left").Text,
			Checked:  w.leftOpen,
			Do:       func() { w.run("panel.left") },
		},
		{
			Label:    locales.ActionViewStructure(),
			Shortcut: w.shortcut("view.structure").Text,
			Checked:  w.structureVisible(),
			Do:       func() { w.run("view.structure") },
		},
		{
			Label:    locales.ActionViewAI(),
			Shortcut: w.shortcut("view.ai").Text,
			Checked:  w.aiOpen,
			Do:       func() { w.run("view.ai") },
		},
		{
			Label:    locales.ActionPanelBottom(),
			Shortcut: w.shortcut("panel.bottom").Text,
			Checked:  w.bottomOpen,
			Do:       func() { w.run("panel.bottom") },
		},
		{
			Label: w.bottomPanelMaximizeLabel(),
			Do:    w.toggleMaximizeBottomPanel,
		},
		{
			Label:    menuActionToggleFullScreen(),
			Shortcut: w.editorShortcut(0, "f11"),
			Do:       w.toggleFullScreen,
		},
		{Sep: true},
		{
			Label:    locales.ActionSplitRight(),
			Shortcut: w.shortcut("editor.split").Text,
			Do:       func() { w.run("editor.split") },
		},
		{
			Label:    locales.ActionMoveToOtherGroup(),
			Shortcut: w.shortcut("editor.moveToOtherGroup").Text,
			Disabled: !w.canMoveActiveToOtherGroup(),
			Do:       func() { w.run("editor.moveToOtherGroup") },
		},
		{
			Label:    locales.ActionFocusOtherGroup(),
			Shortcut: w.shortcut("editor.focusOtherGroup").Text,
			Disabled: !w.splitOpen,
			Do:       func() { w.run("editor.focusOtherGroup") },
		},
		{Sep: true},
		{
			Label:   locales.SettingEditorWordWrap(),
			Checked: w.wrap,
			Do:      w.toggleWordWrap,
		},
		{
			Label:   locales.SettingEditorMinimap(),
			Checked: w.set.EditorMinimap,
			Do:      w.toggleMinimap,
		},
		{
			Label:   locales.SettingWorkbenchTabsWrap(),
			Checked: w.set.WorkbenchTabsWrap,
			Do:      w.toggleTabsWrap,
		},
		{Sep: true},
		{
			Label:    locales.ActionViewZoomIn(),
			Shortcut: w.shortcut(actionViewZoomIn).Text,
			Disabled: w.zoomPercent() >= settings.MaxWorkbenchZoom,
			Do:       func() { w.run(actionViewZoomIn) },
		},
		{
			Label:    locales.ActionViewZoomOut(),
			Shortcut: w.shortcut(actionViewZoomOut).Text,
			Disabled: w.zoomPercent() <= settings.MinWorkbenchZoom,
			Do:       func() { w.run(actionViewZoomOut) },
		},
		{
			Label:    locales.ActionViewZoomReset(),
			Shortcut: w.shortcut(actionViewZoomReset).Text,
			Disabled: w.zoomPercent() == settings.DefaultWorkbenchZoom,
			Do:       func() { w.run(actionViewZoomReset) },
		},
		{Sep: true},
		{
			Label: locales.CommandPickTheme(),
			Do:    func() { w.openPicker(pickTheme) },
		},
		{
			Label: locales.CommandPickLocale(),
			Do:    func() { w.openPicker(pickLocale) },
		},
	}
}

func (w *Workbench) appGoMenuEntries() []menuEntry {
	return []menuEntry{
		{
			Label:    locales.ActionNavBack(),
			Shortcut: w.shortcut("nav.back").Text,
			Disabled: !w.nav.CanBack(),
			Do:       func() { w.run("nav.back") },
		},
		{
			Label:    locales.ActionNavForward(),
			Shortcut: w.shortcut("nav.forward").Text,
			Disabled: !w.nav.CanForward(),
			Do:       func() { w.run("nav.forward") },
		},
		{Sep: true},
		{
			Label:    locales.ActionOmnibarFiles(),
			Shortcut: w.shortcut("omnibar.files").Text,
			Do:       func() { w.run("omnibar.files") },
		},
		{
			Label:    locales.ActionOmnibarSymbols(),
			Shortcut: w.shortcut("omnibar.symbols").Text,
			Do:       func() { w.run("omnibar.symbols") },
		},
		{
			Label:    locales.StatusTooltipCursor(),
			Shortcut: w.shortcut("omnibar.line").Text,
			Do:       func() { w.run("omnibar.line") },
		},
		{
			Label:    locales.ActionEditorDefinition(),
			Shortcut: w.shortcut("editor.definition").Text,
			Do:       func() { w.run("editor.definition") },
		},
		{
			Label:    locales.ActionEditorImplementation(),
			Shortcut: w.shortcut("editor.implementation").Text,
			Do:       func() { w.run("editor.implementation") },
		},
		{
			Label:    locales.ActionEditorReferences(),
			Shortcut: w.shortcut("editor.references").Text,
			Do:       func() { w.run("editor.references") },
		},
		{
			Label:    locales.ActionEditorPeekDefinition(),
			Shortcut: w.shortcut(actionPeekDefinition).Text,
			Do:       func() { w.run(actionPeekDefinition) },
		},
		{
			Label:    locales.ActionEditorPeekImplementation(),
			Shortcut: w.shortcut(actionPeekImplementation).Text,
			Do:       func() { w.run(actionPeekImplementation) },
		},
	}
}

func (w *Workbench) appTerminalMenuEntries() []menuEntry {
	entries := []menuEntry{
		{
			Label:    locales.ActionTerminalNew(),
			Shortcut: w.shortcut("terminal.new").Text,
			Do:       func() { w.run("terminal.new") },
		},
		{
			Label:    locales.ActionTerminalToggle(),
			Shortcut: w.shortcut("terminal.toggle").Text,
			Do:       func() { w.run("terminal.toggle") },
		},
		{
			Label:    menuActionClearTerminal(),
			Disabled: !w.canClearActiveTerminal(),
			Do:       w.clearActiveTerminal,
		},
	}
	if w.isWindows() {
		entries = slices.Insert(entries, 1, menuEntry{
			Label: actionName(actionWSLNewTerminal),
			Do:    func() { w.run(actionWSLNewTerminal) },
		})
	}
	return entries
}

func (w *Workbench) appHelpMenuEntries() []menuEntry {
	noUserData := w.opts.UserData == ""
	return []menuEntry{
		{
			Label:    actionName(actionOnboarding),
			Shortcut: w.shortcut(actionOnboarding).Text,
			Do:       w.openOnboarding,
		},
		{
			Label:    actionName(actionImportVSCode),
			Shortcut: w.shortcut(actionImportVSCode).Text,
			Do:       w.openVSCodeImport,
		},
		{Sep: true},
		{
			Label: locales.SettingsCatKeys(),
			Do:    w.openKeyboardShortcuts,
		},
		{
			Label:    locales.ActionOpenSettingsJSON(),
			Disabled: noUserData,
			Do:       w.openSettings,
		},
		{
			Label:    locales.ThemeOpenFolderButton(),
			Disabled: noUserData,
			Do:       w.openThemesFolder,
		},
		{Sep: true},
		{
			Icon:  icons.GitHub,
			Label: menuActionGitHubRepo(),
			Do:    w.openGitHub,
		},
		{
			Icon:     icons.Update,
			Label:    menuActionCheckUpdates(),
			Disabled: w.opts.Updates == nil,
			Do:       func() { w.run(actionCheckUpdates) },
		},
	}
}

func (w *Workbench) toggleColumnSelectionMode() {
	if editorSelectionModeIsColumn(w.set.EditorSelectionMode) {
		w.set.EditorSelectionMode = "line"
	} else {
		w.set.EditorSelectionMode = "column"
	}
	w.commitSettings()
}

func (w *Workbench) toggleVimMode() {
	w.set.EditorVimMode = !w.set.EditorVimMode
	w.commitSettings()
}

func (w *Workbench) actionCheckboxMenuEntry(label, action string, checked bool, do func()) menuEntry {
	return menuEntry{
		Label:    label,
		Shortcut: w.shortcut(action).Text,
		Checked:  checked,
		Do:       do,
	}
}

func (w *Workbench) actionCheckboxNativeItem(label, action string, checked bool, do func()) *mygo.MenuItem {
	item := &mygo.MenuItem{
		Label:       label,
		Type:        mygo.MenuItemCheckbox,
		Checked:     checked,
		Accelerator: w.nativeMenuAccel(action),
		Click:       w.menuClick(do),
	}
	if item.Accelerator == "" {
		item.Subtitle = w.shortcut(action).Text
	}
	return item
}

// toggleColumnSelectionMenuEntry returns the Selection menu checkbox entry for
// toggling between line and rectangular column selection mode.
func (w *Workbench) toggleColumnSelectionMenuEntry() (menuEntry, bool) {
	return w.actionCheckboxMenuEntry(
		locales.MenuActionColumnSelectionMode(),
		actionToggleColumnSelection,
		editorSelectionModeIsColumn(w.set.EditorSelectionMode),
		w.toggleColumnSelectionMode,
	), true
}

// toggleColumnSelectionNativeItem is the macOS native menu counterpart of
// toggleColumnSelectionMenuEntry.
func (w *Workbench) toggleColumnSelectionNativeItem() *mygo.MenuItem {
	return w.actionCheckboxNativeItem(
		locales.MenuActionColumnSelectionMode(),
		actionToggleColumnSelection,
		editorSelectionModeIsColumn(w.set.EditorSelectionMode),
		w.toggleColumnSelectionMode,
	)
}

// toggleVimModeMenuEntry returns the Selection menu checkbox entry for toggling
// Vim editing mode.
func (w *Workbench) toggleVimModeMenuEntry() (menuEntry, bool) {
	return w.actionCheckboxMenuEntry(
		locales.MenuActionVimMode(),
		actionToggleVimMode,
		w.set.EditorVimMode,
		w.toggleVimMode,
	), true
}

// toggleVimModeNativeItem is the macOS native menu counterpart of
// toggleVimModeMenuEntry.
func (w *Workbench) toggleVimModeNativeItem() *mygo.MenuItem {
	return w.actionCheckboxNativeItem(
		locales.MenuActionVimMode(),
		actionToggleVimMode,
		w.set.EditorVimMode,
		w.toggleVimMode,
	)
}

// Menu and title bar action helpers.

func (w *Workbench) openGitHub() {
	w.services.OpenURL(huncrowRepoURL)
}

func (w *Workbench) openKeyboardShortcuts() {
	w.page.cat = catKeys
	w.page.filter = ""
	w.openSettingsPage()
}

func (w *Workbench) showProblemsPanel() {
	w.bottomOpen = true
	w.section = sectionProblems
}

func (w *Workbench) showOutputPanel() {
	w.bottomOpen = true
	w.section = sectionOutput
}

func (w *Workbench) toggleMaximizeBottomPanel() {
	if !w.bottomMax {
		w.bottomOpen = true
		w.bottomMax = true
		return
	}
	w.bottomMax = false
}

func (w *Workbench) bottomPanelMaximizeLabel() string {
	if w.bottomMax {
		return locales.ActionRestorePanel()
	}
	return locales.ActionMaximizePanel()
}

func (w *Workbench) toggleFullScreen() {
	if w.win != nil {
		w.win.ToggleFullScreen()
	}
}

func (w *Workbench) toggleWordWrap() {
	w.wrap = !w.wrap
	w.set.EditorWordWrap = w.wrap
	w.commitSettings()
}

func (w *Workbench) toggleMinimap() {
	w.set.EditorMinimap = !w.set.EditorMinimap
	w.commitSettings()
}

func (w *Workbench) toggleTabsWrap() {
	w.set.WorkbenchTabsWrap = !w.set.WorkbenchTabsWrap
	w.commitSettings()
}

func (w *Workbench) hasEditor() bool {
	t := w.activeTab()
	return t != nil && t.st != nil
}

func (w *Workbench) hasWritableEditor() bool {
	t := w.activeTab()
	return t != nil && t.st != nil && !t.st.ReadOnly
}

func (w *Workbench) canMoveActiveToOtherGroup() bool {
	t := w.activeTab()
	if t == nil {
		return false
	}
	return w.splitOpen || len(w.groupTabs(t.group)) > 1
}

func (w *Workbench) canClearActiveTerminal() bool {
	s := w.term.current()
	return s != nil && s.term != nil && !s.exited
}

func (w *Workbench) clearActiveTerminal() {
	if s := w.term.current(); s != nil {
		w.clearSession(s.id)
	}
}

func (w *Workbench) redoShortcut() string {
	if w.goos == "windows" {
		return w.editorShortcut(keymap.Ctrl, "y")
	}
	return w.editorShortcut(keymap.Shift|w.editorModFlag(), "z")
}

// nativeMenuAccel returns the MyGo native menu accelerator for action when it
// is safe to register globally in macOS's NSMenu without intercepting
// terminal-owned Ctrl chords (only Cmd-based bindings or PassToApp bindings).
func (w *Workbench) nativeMenuAccel(action string) string {
	if w.isRecordingShortcut() {
		return ""
	}
	s := w.shortcut(action)
	if !s.Single {
		return ""
	}
	if s.Mods&ui.Super == 0 {
		k, ok := chordKey(s.Mods, s.Key)
		if !ok || w.keys == nil || !w.keys.PassToApp(keymap.Chord{k}) {
			return ""
		}
		if _, vimKey := keymap.VimControl(k); vimKey && w.nativeMenuVimCommand() {
			return ""
		}
	}
	return menuAccel(s)
}

func (w *Workbench) nativeMenuVimCommand() bool {
	t := w.activeTab()
	if t.vimState() == nil || w.hasModalOrOverlay() {
		return false
	}
	return (t.st.Focused() || t.vim != nil && t.vim.promptFocused) && w.vimCommandView(t) != nil
}

// menuAccel formats a single-key Shortcut in MyGo's native menu accelerator
// syntax (e.g. "Cmd+O", "Alt+Cmd+S"). Multi-key chords return "".
func menuAccel(s Shortcut) string {
	if !s.Single {
		return ""
	}
	keyName := menuKeyName(s.Key)
	if keyName == "" {
		return ""
	}
	var parts []string
	if s.Mods&ui.Ctrl != 0 {
		parts = append(parts, "Ctrl")
	}
	if s.Mods&ui.Alt != 0 {
		parts = append(parts, "Alt")
	}
	if s.Mods&ui.Shift != 0 {
		parts = append(parts, "Shift")
	}
	if s.Mods&ui.Super != 0 {
		parts = append(parts, "Cmd")
	}
	parts = append(parts, keyName)
	return strings.Join(parts, "+")
}

func menuKeyName(k ui.Key) string {
	code, ok := keyCodes[k]
	if !ok {
		return ""
	}
	switch code {
	case "enter":
		return "Return"
	case "escape":
		return "Escape"
	case "tab":
		return "Tab"
	case "space":
		return "Space"
	case "backspace":
		return "Backspace"
	case "delete":
		return "Delete"
	case "up":
		return "Up"
	case "down":
		return "Down"
	case "left":
		return "Left"
	case "right":
		return "Right"
	case "home":
		return "Home"
	case "end":
		return "End"
	case "pageup":
		return "PageUp"
	case "pagedown":
		return "PageDown"
	}
	return strings.ToUpper(code)
}

// Localized menu bar and title bar label accessors.
func menuBarLabel() string                { return locales.MenuBarLabel() }
func menuLabelEdit() string               { return locales.MenuLabelEdit() }
func menuLabelGo() string                 { return locales.MenuLabelGo() }
func menuLabelHelp() string               { return locales.MenuLabelHelp() }
func menuActionSettingsEllipsis() string  { return locales.MenuActionSettingsEllipsis() }
func menuActionCheckUpdates() string      { return actionName(actionCheckUpdates) }
func menuActionGitHub() string            { return locales.MenuActionGitHub() }
func menuActionGitHubRepo() string        { return locales.MenuActionGitHubRepo() }
func menuActionRedo() string              { return locales.MenuActionRedo() }
func menuActionMoveLineUp() string        { return locales.MenuActionMoveLineUp() }
func menuActionMoveLineDown() string      { return locales.MenuActionMoveLineDown() }
func menuActionDuplicateLineUp() string   { return locales.MenuActionDuplicateLineUp() }
func menuActionDuplicateLineDown() string { return locales.MenuActionDuplicateLineDown() }
func menuActionCommandPalette() string    { return locales.MenuActionCommandPalette() }
func menuActionSourceControl() string     { return locales.MenuActionSourceControl() }
func menuActionToggleFullScreen() string  { return locales.MenuActionToggleFullScreen() }
func menuActionClearTerminal() string     { return locales.MenuActionClearTerminal() }
