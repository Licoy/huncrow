package app

import (
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

const sessionStateVersion = 1

// projectPicker is the title bar's project switcher popover state.
type projectPicker struct {
	open        bool
	selected    int
	list        ui.ListState
	scroll      ui.ScrollState
	panelHandle ui.Handle
}

// showTop selects the first project and scrolls the list to it, whichever
// project was selected or in view before.
func (pr *projectPicker) showTop() {
	pr.selected = 0
	pr.list.Choose(0)
	pr.list.ScrollTo(0, ui.Start)
}

// atTop reports whether the list still is as showTop left it: the user
// neither scrolled it nor selected another project.
func (pr *projectPicker) atTop() bool { return pr.selected == 0 && pr.scroll.Y <= 0 }

func (w *Workbench) stateDir() string { return stateDirFor(w.opts) }

// stateDirFor returns the directory of the persisted state, empty when the
// app keeps none.
func stateDirFor(opts Options) string {
	if opts.StateDir != "" {
		return opts.StateDir
	}
	if opts.UserData != "" {
		return filepath.Join(opts.UserData, "state")
	}
	return ""
}

func viewName(v leftView) string {
	switch v {
	case viewSearch:
		return "search"
	case viewGit:
		return "git"
	}
	return "files"
}

func parseLeftView(name string) leftView {
	switch name {
	case "search":
		return viewSearch
	case "git":
		return viewGit
	}
	return viewFiles
}

func panelViewName(sec int) string {
	switch sec {
	case sectionProblems:
		return "problems"
	case sectionOutput:
		return "output"
	case sectionGitLog:
		return "gitLog"
	}
	return "terminal"
}

func parsePanelView(name string) int {
	switch name {
	case "problems":
		return sectionProblems
	case "output":
		return sectionOutput
	case "gitLog":
		return sectionGitLog
	}
	return sectionTerminal
}

// sessionState captures the current workspace layout, tabs, tree expansion
// and search query for persistence.
func (w *Workbench) sessionState() session.State {
	root := ""
	wsRoot := ""
	if w.ws != nil {
		root = w.ws.ID()
		wsRoot = w.ws.Root()
	}
	tabs := make([]session.Tab, 0, len(w.tabs))
	active := [2]int{-1, -1}
	activeIDs := [2]int{w.activeTabIDIn(0), w.activeTabIDIn(1)}
	for _, t := range w.tabs {
		if t.kind == kindSettings || t.kind == kindSnippets || t.kind == kindDiff || t.kind == kindMerge || t.kind == kindRevision || t.kind == kindSelectionHistory || t.path == "" || t.access == standaloneDocument {
			continue
		}
		g := t.group
		if g != 0 && g != 1 {
			g = 0
		}
		if !w.splitOpen {
			g = 0
		}
		stTab := session.Tab{
			Path:         t.path,
			External:     t.access == externalDocument || t.access == libraryDocument,
			Library:      t.access == libraryDocument,
			Pinned:       !t.preview,
			Sticky:       t.sticky,
			Group:        g,
			MarkdownMode: markdownModeName(t.path, t.mdMode),
		}
		switch {
		case t.st != nil:
			pos := t.st.CursorPos()
			stTab.Line = pos.Line
			stTab.Col = pos.Col
			stTab.Scroll = float32(t.st.ScrollY())
		case t.goTo != nil:
			stTab.Line = t.goTo.Line
			stTab.Col = t.goTo.Col
			if t.hasScroll {
				stTab.Scroll = t.goScroll
			}
		}
		if t.id == activeIDs[g] {
			active[g] = len(tabs)
		}
		tabs = append(tabs, stTab)
	}
	var expanded []string
	var expandedPaths []string
	if w.ws != nil && w.ws.IsMultiRoot() {
		for dir := range w.tree.state.Open.All() {
			if w.ws.Contains(dir) {
				expandedPaths = append(expandedPaths, dir)
			}
		}
		slices.Sort(expandedPaths)
	} else if wsRoot != "" {
		style := w.pathStyle()
		for dir := range w.tree.state.Open.All() {
			if style.Equal(dir, wsRoot) || !insideWithStyle(style, dir, wsRoot) {
				continue
			}
			rel := w.relPath(dir)
			if rel != "" && rel != "." && !strings.HasPrefix(rel, "..") {
				expanded = append(expanded, rel)
			}
		}
		slices.Sort(expanded)
	}
	splitRatio := float32(0)
	if w.splitOpen {
		splitRatio = clampSplitRatio(w.splitRatio)
	}
	return session.State{
		Version:               sessionStateVersion,
		Root:                  root,
		Tabs:                  tabs,
		Active:                active,
		Split:                 w.splitOpen,
		SplitRatio:            splitRatio,
		SidebarW:              w.leftWidth,
		SidebarOpen:           w.leftOpen,
		StructureW:            w.structureWidth,
		StructureOpen:         w.structureOpen,
		AIW:                   w.aiWidth,
		AIOpen:                w.aiOpen,
		PanelH:                w.bottomHeight,
		PanelOpen:             w.bottomOpen,
		PanelView:             panelViewName(w.section),
		View:                  viewName(w.view),
		Expanded:              expanded,
		ExpandedPaths:         expandedPaths,
		RecentFiles:           slices.Clone(w.recent),
		SearchQuery:           w.search.query,
		GitChangesTree:        w.git.changesTree,
		GitChangesFlat:        w.git.changesFlat,
		GitRepo:               w.git.savedRepo,
		GitRepoPinned:         w.git.repoPinned,
		GitReposHintDismissed: w.git.reposHintDismissed,
		GitLog:                cloneGitLogState(w.git.log.state),
		GitBlame:              w.git.blame,
		GitCommit:             w.git.commitOptions,
		GitUpdateSkipDialog:   w.git.skipUpdateDialog,
		PythonEnv:             w.python.configured,
	}
}

func sessionEqual(a, b session.State) bool {
	return a.Version == b.Version &&
		a.Root == b.Root &&
		a.Active == b.Active &&
		a.Split == b.Split &&
		a.SplitRatio == b.SplitRatio &&
		a.SidebarW == b.SidebarW &&
		a.SidebarOpen == b.SidebarOpen &&
		a.StructureW == b.StructureW &&
		a.StructureOpen == b.StructureOpen &&
		a.AIW == b.AIW &&
		a.AIOpen == b.AIOpen &&
		a.PanelH == b.PanelH &&
		a.PanelOpen == b.PanelOpen &&
		a.PanelView == b.PanelView &&
		a.View == b.View &&
		a.SearchQuery == b.SearchQuery &&
		a.GitChangesTree == b.GitChangesTree &&
		a.GitChangesFlat == b.GitChangesFlat &&
		a.GitRepo == b.GitRepo &&
		a.GitRepoPinned == b.GitRepoPinned &&
		a.GitReposHintDismissed == b.GitReposHintDismissed &&
		gitLogStatesEqual(a.GitLog, b.GitLog) &&
		a.GitBlame == b.GitBlame &&
		a.GitCommit == b.GitCommit &&
		a.GitUpdateSkipDialog == b.GitUpdateSkipDialog &&
		a.PythonEnv == b.PythonEnv &&
		slices.Equal(a.Tabs, b.Tabs) &&
		slices.Equal(a.Expanded, b.Expanded) &&
		slices.Equal(a.ExpandedPaths, b.ExpandedPaths) &&
		slices.Equal(a.RecentFiles, b.RecentFiles)
}

func hasSavedSession(st session.State) bool {
	return st.SidebarW > 0 ||
		st.StructureW > 0 ||
		st.AIW > 0 ||
		st.PanelH > 0 ||
		st.View != "" ||
		st.PanelView != "" ||
		len(st.Tabs) > 0 ||
		len(st.Expanded) > 0 ||
		len(st.ExpandedPaths) > 0 ||
		st.SearchQuery != "" ||
		st.SidebarOpen ||
		st.StructureOpen ||
		st.AIOpen ||
		st.PanelOpen ||
		st.Split
}

// syncSession detects workspace state changes at the end of a frame and
// schedules a debounced write via session.Saver.
func (w *Workbench) syncSession() {
	if w.ws == nil || !w.sessionReady || w.saver == nil {
		return
	}
	st := w.sessionState()
	if !sessionEqual(st, w.lastSession) {
		w.lastSession = st
		w.saver.Update(st)
	}
}

// flushSession immediately persists the latest workspace snapshot.
func (w *Workbench) flushSession() {
	if w.ws == nil || !w.sessionReady || w.saver == nil {
		return
	}
	w.syncSession()
	if err := w.saver.Flush(); err != nil {
		msg := locales.OutputSessionSaveFailed(err.Error())
		w.logf(outputApp, true, msg)
		w.toast(msg)
	}
}

// shutdown flushes session state, releases draft ownership, stops workspace
// services, and waits for recent workspace I/O. It is safe to call more than once.
func (w *Workbench) shutdown() {
	if w.shutDown {
		return
	}
	w.shutDown = true
	w.resetVimViews()
	w.stopWindowCallbacks()
	for _, t := range w.tabs {
		releaseMedia(t)
	}
	w.stopSetup()
	if err := w.flushDrafts(); err != nil {
		slog.Error(locales.DraftWriteFailed(err.Error()))
	}
	w.pendingClose().cancelClose()
	w.saveAsCurrent = nil
	w.saveAsQueue = nil
	w.cancelFolderLoad(true)
	w.cancelFollowRepoTimer()
	w.stopAutoSaveTimers()
	w.syncSession()
	w.sessionReady = false
	if w.saver != nil {
		if err := w.saver.Close(); err != nil {
			slog.Error(locales.OutputSessionSaveFailed(err.Error()))
		}
	}
	w.closeAllSessions()
	w.shutdownAI()
	w.mdImages.closeIdleClient()
	w.closeDrafts()
	if w.draftReleaseDone != nil {
		<-w.draftReleaseDone
		w.draftReleaseDone = nil
	}
	w.closeStandaloneDrafts()
	w.closeWorkspace()
	w.teardownRemoteSession(true)
	w.stopAIAgents()
	w.stopFormatSettings()
	w.stopSnippets()
	w.stopAllFileWatches(true)
	w.stopPythonEnv()
	w.stopLSP()
	w.lsp.wordIdx.stop()
	w.recentGen++
	w.recentFilesGen++
	w.recentJobs.Wait()
	w.flushSettingsWrites()
}

// restoreSession applies a loaded session.State to the freshly opened
// workspace. If the state is empty (first open), sensible defaults apply.
func (w *Workbench) restoreSession(st session.State) {
	if w.ws == nil {
		return
	}
	w.git.changesCollapsed = nil
	w.git.changesTree = st.GitChangesTree
	w.git.changesFlat = st.GitChangesFlat
	w.git.savedRepo = st.GitRepo
	w.git.repoPinned = st.GitRepoPinned
	w.git.reposHintDismissed = st.GitReposHintDismissed
	w.git.log.state = cloneGitLogState(st.GitLog)
	w.git.blame = st.GitBlame
	w.git.commitOptions = st.GitCommit
	w.git.skipUpdateDialog = st.GitUpdateSkipDialog
	w.python.configured = strings.TrimSpace(st.PythonEnv)
	w.python.settingsInput = w.python.configured
	w.python.settingsInputSet = true
	w.python.settingsErr = ""
	if len(st.RecentFiles) > 0 {
		w.recent = slices.Clone(st.RecentFiles)
		if len(w.recent) > recentLimit {
			w.recent = w.recent[:recentLimit]
		}
	}
	if !hasSavedSession(st) {
		w.view = viewFiles
		w.leftOpen = w.initialLeftOpen()
		w.leftWidth = theme.LeftPanelWidth
		w.structureOpen = false
		w.structureWidth = theme.StructurePanelWidth
		w.aiOpen = false
		w.aiWidth = theme.AIPanelWidth
		w.bottomOpen = false
		w.bottomMax = false
		w.bottomHeight = theme.BottomPanelHeight
		w.section = sectionTerminal
		w.splitOpen = false
		w.splitRatio = splitRatioDefault
		w.activeGroup = 0
		w.groupActive = [2]int{}
		w.reconcileGroups()
		return
	}
	w.view = parseLeftView(st.View)
	w.leftOpen = w.restoredLeftOpen(st.SidebarOpen)
	if st.SidebarW > 0 {
		w.leftWidth = max(theme.LeftPanelMin, min(st.SidebarW, theme.LeftPanelMax))
	}
	w.structureOpen = st.StructureOpen
	if st.StructureW > 0 {
		w.structureWidth = max(theme.StructurePanelMin, min(st.StructureW, theme.StructurePanelMax))
	} else {
		w.structureWidth = theme.StructurePanelWidth
	}
	w.aiOpen = st.AIOpen
	if st.AIW > 0 {
		w.aiWidth = max(theme.AIPanelMin, min(st.AIW, theme.AIPanelMax))
	} else {
		w.aiWidth = theme.AIPanelWidth
	}
	w.section = parsePanelView(st.PanelView)
	w.bottomOpen = st.PanelOpen
	w.bottomMax = false
	if st.PanelH > 0 {
		w.bottomHeight = max(theme.BottomPanelMin, st.PanelH)
	}
	w.search.query = st.SearchQuery
	w.search.asked, w.search.pending = "", ""
	w.splitOpen = false
	w.splitRatio = clampSplitRatio(st.SplitRatio)
	w.activeGroup = 0
	w.groupActive = [2]int{}
	w.active = 0

	root := w.ws.Root()
	style := w.pathStyle()
	if w.ws.IsMultiRoot() {
		for _, abs := range st.ExpandedPaths {
			abs = strings.TrimSpace(abs)
			if abs == "" {
				continue
			}
			ownerRoot := w.ws.RootFor(abs)
			if ownerRoot == "" {
				continue
			}
			w.tree.state.Open.Add(ownerRoot)
			for d := abs; !style.Equal(d, ownerRoot) && insideWithStyle(style, d, ownerRoot); d = style.Dir(d) {
				w.tree.state.Open.Add(d)
			}
		}
	} else {
		for _, rel := range st.Expanded {
			rel = strings.TrimSpace(rel)
			if rel == "" || rel == "." {
				continue
			}
			abs := style.Join(root, style.FromSlash(rel))
			if !insideWithStyle(style, abs, root) || style.Equal(abs, root) {
				continue
			}
			for d := abs; !style.Equal(d, root) && insideWithStyle(style, d, root); d = style.Dir(d) {
				w.tree.state.Open.Add(d)
			}
		}
	}

	type groupPath struct {
		group    int
		path     string
		external bool
	}
	seen := make(map[groupPath]bool, len(st.Tabs))
	for i, stTab := range st.Tabs {
		g := stTab.Group
		if g != 0 && g != 1 {
			g = 0
		}
		if !st.Split {
			g = 0
		}
		key := groupPath{group: g, path: stTab.Path, external: stTab.External}
		if stTab.Path == "" || seen[key] {
			continue
		}
		seen[key] = true
		pos := editor.Pos{Line: max(stTab.Line, 0), Col: max(stTab.Col, 0)}
		t := &docTab{
			id:        w.nextID,
			group:     g,
			path:      stTab.Path,
			access:    storedDocumentAccess(stTab.External),
			preview:   !stTab.Pinned && !stTab.Sticky && w.previewEnabled(),
			sticky:    stTab.Sticky,
			mdMode:    parseMarkdownModeForPath(stTab.Path, stTab.MarkdownMode),
			goTo:      &pos,
			goScroll:  stTab.Scroll,
			hasScroll: stTab.Scroll > 0,
		}
		t.mdOutlineOpen = w.initialMarkdownOutline(stTab.Path)
		if stTab.External && stTab.Library {
			t.access = libraryDocument
		}
		if t.access == workspaceDocument {
			t.scope = w.ws
		} else if w.ws != nil && w.ws.IsRemote() {
			t.scope = w.ws
			t.externalRemote = true
		}
		w.nextID++
		w.tabs = append(w.tabs, t)
		if i == st.Active[g] {
			w.groupActive[g] = t.id
		}
		w.load(t, false)
	}
	w.splitOpen = st.Split
	w.normalizeTabOrder()
	w.reconcileGroups()

	w.maybeAutoStartTerminal()
}

func (w *Workbench) noteWorkspaceOpened(root string) {
	dir := w.stateDir()
	if w.shutDown || dir == "" {
		return
	}
	w.recentGen++
	gen := w.recentGen
	w.recentJobs.Go(func() {
		if err := session.AddRecent(dir, root); err != nil {
			slog.Error("save recent workspace", "error", err)
			return
		}
		entries := session.Recent(dir)
		w.update(func() {
			if gen == w.recentGen {
				w.setRecentFolders(entries)
				if !remoteuri.IsSSH(root) {
					w.syncDockRecentDocuments(false)
				}
			}
		})
	})
}

// loadRecent reads the recent folders list in the background. When autoOpen
// is true and no folder has been opened yet, the workspace windows left open
// at the last quit reopen; without that record, the most recent existing
// folder opens, unless the user closed the folder last time.
func (w *Workbench) loadRecent(autoOpen bool) {
	dir := w.stateDir()
	if w.shutDown || dir == "" {
		return
	}
	w.recentGen++
	w.recentFilesGen++
	gen, fileGen := w.recentGen, w.recentFilesGen
	w.recentJobs.Go(func() {
		entries := session.Recent(dir)
		fileEntries := session.RecentFiles(dir)
		closed := autoOpen && session.FolderClosed(dir)
		var reopenEntries []session.OpenWindow
		if autoOpen {
			reopenEntries = session.OpenWindowEntries(dir)
		}
		w.update(func() {
			if gen != w.recentGen {
				return
			}
			if fileGen == w.recentFilesGen {
				w.recentFiles = fileEntries
			}
			w.setRecentFolders(entries)
			hasMissing := slices.ContainsFunc(entries, func(e session.RecentEntry) bool {
				return e.Missing
			}) || slices.ContainsFunc(w.recentFiles, func(e session.RecentFileEntry) bool {
				return e.Missing
			})
			w.syncDockRecentDocuments(hasMissing)
			if !autoOpen || w.ws != nil || w.folderLoad != 0 || w.opening {
				return
			}
			hasMultiWindow := slices.ContainsFunc(reopenEntries, func(e session.OpenWindow) bool {
				return len(e.Folders) > 1
			})
			switch {
			case len(reopenEntries) > 0 && w.host != nil:
				if hasMultiWindow {
					if mh, ok := w.host.(multiRootWindowHost); ok {
						mh.reopenWindowEntries(w, reopenEntries)
						return
					}
				}
				roots := make([]string, 0, len(reopenEntries))
				for _, e := range reopenEntries {
					if len(e.Folders) > 0 {
						roots = append(roots, e.Folders[0])
					} else if e.Path != "" {
						roots = append(roots, e.Path)
					}
				}
				w.host.reopenWindows(w, roots)
			case len(reopenEntries) > 0:
				last := reopenEntries[len(reopenEntries)-1]
				if len(last.Folders) > 1 {
					w.openMultiRootPaths(last.Folders)
				} else if len(last.Folders) == 1 {
					w.openFolder(last.Folders[0])
				} else {
					w.openFolder(last.Path)
				}
			case !closed && len(entries) > 0 && !entries[0].Missing:
				w.openRecentInCurrentWindow(entries[0], false)
			}
		})
	})
}

// removeRecent deletes path from the recent folders list.
func (w *Workbench) removeRecent(path string) {
	dir := w.stateDir()
	if w.shutDown || dir == "" {
		return
	}
	w.recentGen++
	gen := w.recentGen
	w.recentJobs.Go(func() {
		_ = session.RemoveRecent(dir, path)
		entries := session.Recent(dir)
		w.update(func() {
			if gen != w.recentGen {
				return
			}
			w.setRecentFolders(entries)
			w.syncDockRecentDocuments(false)
		})
	})
}

// clearRecent removes all entries from the recent folders list.
func (w *Workbench) clearRecent() {
	dir := w.stateDir()
	if w.shutDown || dir == "" {
		return
	}
	w.recentGen++
	gen := w.recentGen
	w.recentJobs.Go(func() {
		_ = session.ClearRecent(dir)
		w.update(func() {
			if gen != w.recentGen {
				return
			}
			w.setRecentFolders(nil)
			w.syncDockRecentDocuments(false)
		})
	})
}

// closeFolder closes the active workspace and its tabs (asking about unsaved
// changes first, while saving the session beforehand), returning to Welcome.
func (w *Workbench) closeFolder() {
	w.closeFolderThen(nil)
}

func (w *Workbench) closeFolderThen(after func()) {
	if w.ws == nil {
		if after != nil {
			after()
		}
		return
	}
	done := func() {
		w.finishCloseFolder()
		if after != nil {
			after()
		}
	}
	if len(w.tabs) > 0 || w.draftsNeedClose() {
		w.askCloseWithSave(w.tabIDs(), true, done)
		return
	}
	w.flushSession()
	w.sessionReady = false
	done()
}

func (w *Workbench) finishCloseFolder() {
	w.cancelFolderLoad(false)
	w.wsGen++
	w.closeDrafts()
	w.closeWorkspace()
	w.resetPythonEnvState()
	w.resetTerminalsOnWorkspaceChange()
	if w.section == sectionTerminal {
		w.bottomOpen = false
	}
	if w.set.WorkbenchLeftPanelStartup == settings.LeftPanelStartupClosed {
		w.leftOpen = false
	}
	w.tree.forgetAll()
	w.nav = navHistory{}
	w.recent = nil
	w.git.msg = ""
	w.git.commitEditor = commitEditorState{}
	w.git.savedRepo = ""
	w.git.repoPinned = false
	w.git.followObserved = false
	w.cancelFollowRepoTimer()
	w.git.reposHintDismissed = false
	w.search.query = ""
	w.bottomMax = false
	w.splitOpen = false
	w.splitRatio = splitRatioDefault
	w.activeGroup = 0
	w.groupActive = [2]int{}
	w.active = 0
	w.rebuildAppMenu()
	w.noteFolderClosed()
	w.loadRecent(false)
	w.reloadSnippets()
}

// noteFolderClosed remembers that the user closed the folder, so that the
// next launch does not reopen it.
func (w *Workbench) noteFolderClosed() {
	dir := w.stateDir()
	if w.shutDown || dir == "" {
		return
	}
	if w.host != nil && !w.host.isOnlyWindow() && w.host.hasOtherWorkspace(w) {
		return
	}
	w.recentJobs.Go(func() {
		if err := session.MarkFolderClosed(dir); err != nil {
			slog.Error("save closed folder", "error", err)
		}
	})
}

// toggleProjects opens or closes the title bar's project switcher popover.
func (w *Workbench) toggleProjects() {
	w.projects.open = !w.projects.open
	if w.projects.open {
		w.repoPicker.open = false
		w.projects.scroll = ui.ScrollState{}
		w.projects.showTop()
		w.loadRecent(false)
	}
}

// recentProjects renders the recent projects and recent files list on the
// Welcome page with a compact segmented switcher.
func (w *Workbench) recentProjects(c *ui.Context, p *theme.Palette) {
	ui.Column(c).FillWidth().MaxWidth(theme.WelcomeWidth).Gap(theme.Space6).Margin(theme.Space20, 0, 0, 0).AlignItems(ui.Stretch).
		Children(func() {
			ui.Row(c).Gap(theme.Space8).Children(func() {
				ui.Icon(c, icons.Recent).FontSize(theme.IconSmall).TextColor(p.Text3)
				ui.Text(c, locales.WelcomeRecentHeading()).FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).
					TextColor(p.Text2)
				Pills(c.Key("welcome-recent-tabs"), locales.WelcomeRecentHeading(), &w.welcomeRecentTab, []Pill{
					{Text: locales.WelcomeRecentProjects()},
					{Text: locales.WelcomeRecentFiles()},
				})
				ui.Spacer(c)
				if w.welcomeRecentTab == 1 {
					if len(w.recentFiles) > 0 {
						IconButton{Icon: icons.Delete, Label: locales.ActionClearRecent()}.
							Build(c.Key("welcome-clear-recent-files")).OnClick(w.clearRecentFiles)
					}
				} else if len(w.recentFolders) > 0 {
					IconButton{Icon: icons.Delete, Label: locales.ActionClearRecent()}.
						Build(c.Key("welcome-clear-recent")).OnClick(w.clearRecent)
				}
			})
			if w.welcomeRecentTab == 1 {
				if len(w.recentFiles) == 0 {
					ui.Text(c, locales.WelcomeRecentFilesEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3)
					return
				}
				limit := min(len(w.recentFiles), theme.RecentListMax)
				ui.Column(c).Gap(theme.Space2).AlignItems(ui.Stretch).Children(func() {
					for i := range limit {
						w.recentFileRow(c.Key("welcome-recent-file-"+strconv.Itoa(i)), p, w.recentFiles[i])
					}
				})
				return
			}
			if len(w.recentFolders) == 0 {
				ui.Text(c, locales.WelcomeRecentEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3)
				return
			}
			limit := min(len(w.recentFolders), theme.RecentListMax)
			ui.Column(c).Gap(theme.Space2).AlignItems(ui.Stretch).Children(func() {
				for i := range limit {
					w.recentProjectRow(c.Key("welcome-recent-"+strconv.Itoa(i)), p, w.recentFolders[i], false)
				}
			})
		})
}

// recentProjectRow renders one recent folder entry (used on both the Welcome
// page and the title bar project switcher popover).
func (w *Workbench) recentProjectRow(c *ui.Context, p *theme.Palette, e session.RecentEntry, inPopover bool) ui.Element {
	name, parent, tip, isWS := recentEntryDisplay(e, w.opts.HomeDir)
	current := w.ws != nil && sameFolder(w.ws.ID(), e.Path)

	row := ui.Row(c).Height(theme.RecentRowHeight).Gap(theme.Space2).Radius(theme.RadiusS).
		Padding(0, theme.Space4, 0, 0)
	hovered := row.Hovered()
	if hovered {
		row.Background(p.Hover)
	}
	row.Children(func() {
		btn := ui.ButtonBase(c.Key("open")).Grow(1).MinWidth(0).Height(theme.RecentRowHeight).
			Padding(0, theme.Space8).Gap(theme.Space6).Radius(theme.RadiusS).Justify(ui.Start).
			Label(name).Tooltip(tip).Cursor(ui.CursorPointer)
		if e.Missing {
			btn.Description(locales.RecentMissing())
		}
		iconColor := p.Text3
		nameColor := p.Text
		pr := &w.projects
		selected := inPopover && pr.selected >= 0 && pr.selected < len(w.recentFolders) && w.recentFolders[pr.selected].Path == e.Path
		if current || selected {
			iconColor = p.AccentText
		}
		if e.Missing {
			nameColor = p.Text3
			btn.Opacity(theme.ExitedCapsuleAlpha)
		}
		btn.Children(func() {
			icon := icons.Project
			if isWS {
				icon = icons.Files
			}
			if current {
				icon = icons.Check
			}
			ui.Icon(c, icon).FontSize(theme.IconSize).TextColor(iconColor).Shrink(0)
			ui.Text(c, name).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).
				TextColor(nameColor).SingleLine().Shrink(0).MaxWidth(theme.TabTitleMax)
			ui.Text(c, parent).FontSize(theme.FontCaption).TextColor(p.Text3).
				SingleLine().MinWidth(0).Shrink(1)
			ui.Spacer(c)
			if e.Missing {
				ui.Text(c, locales.RecentMissing()).FontSize(theme.FontCaption).TextColor(p.Text3).
					SingleLine().Shrink(0)
			} else if current {
				ui.Text(c, locales.OmniCurrent()).FontSize(theme.FontCaption).TextColor(p.AccentText).
					SingleLine().Shrink(0)
			}
		})
		btn.OnClick(func() { w.openRecentProject(e, inPopover) })
		if hovered && !current && !e.Missing {
			IconButton{Icon: icons.NewWindow, Label: locales.ActionOpenInNewWindow()}.
				Build(c.Key("open-new-window")).OnClick(func() { w.openRecentInNewWindow(e) })
		}
		if hovered || e.Missing {
			IconButton{Icon: icons.Close, Label: locales.ActionRemoveRecent()}.
				Build(c.Key("remove")).Cursor(ui.CursorPointer).OnClick(func() { w.removeRecent(e.Path) })
		}
	})
	w.contextMenu(row, func() []menuEntry { return w.recentMenuEntries(e) })
	return row
}

func (w *Workbench) recentMenuEntries(e session.RecentEntry) []menuEntry {
	unavailable := e.Missing || w.ws != nil && sameFolder(w.ws.ID(), e.Path)
	untitled := workspace.IsUntitledID(e.Path)
	return []menuEntry{
		{
			Icon:     icons.FolderOpen,
			Label:    locales.ActionOpenInCurrentWindow(),
			Disabled: unavailable,
			Do:       func() { w.openRecentInCurrentWindow(e, true) },
		},
		{
			Icon:     icons.NewWindow,
			Label:    locales.ActionOpenInNewWindow(),
			Disabled: unavailable,
			Do:       func() { w.openRecentInNewWindow(e) },
		},
		{Sep: true},
		{
			Icon:     icons.Copy,
			Label:    locales.ActionCopyPath(),
			Disabled: untitled,
			Do:       func() { w.services.WriteClipboard(e.Path) },
		},
		{
			Icon:     icons.FolderOpen,
			Label:    w.revealLabel(),
			Disabled: e.Missing || untitled,
			Do:       func() { mygo.Shell.ShowItemInFolder(e.Path) },
		},
		{Sep: true},
		{
			Icon:  icons.Close,
			Label: locales.ActionRemoveRecent(),
			Do:    func() { w.removeRecent(e.Path) },
		},
		{
			Icon:  icons.Clear,
			Label: locales.ActionClearRecent(),
			Do:    w.clearRecent,
		},
	}
}

// openRecentProject applies the preference only to ordinary user selections.
// Startup restoration and explicit window actions choose their own destination.
func (w *Workbench) openRecentProject(e session.RecentEntry, inPopover bool) {
	mode := w.set.WorkbenchRecentProjectWindow
	if mode == settings.RecentProjectWindowNew || mode == settings.RecentProjectWindowAuto && w.ws != nil {
		w.openRecentInNewWindow(e)
		return
	}
	w.openRecentInCurrentWindow(e, inPopover)
}

func (w *Workbench) openRecentInCurrentWindow(e session.RecentEntry, inPopover bool) {
	if e.Missing {
		w.toast(locales.RecentMissingToast())
		return
	}
	if inPopover {
		w.projects.open = false
	}
	if w.hasFolder(e.Path) {
		return
	}
	if folders := e.Folders(); len(folders) > 0 {
		w.openMultiRootPaths(folders)
		return
	}
	w.openFolder(e.Path)
}

func (w *Workbench) openRecentInNewWindow(e session.RecentEntry) {
	if e.Missing {
		w.toast(locales.RecentMissingToast())
		return
	}
	if w.host != nil {
		w.projects.open = false
		if w.hasFolder(e.Path) {
			return
		}
		if folders := e.Folders(); len(folders) > 1 {
			if mh, ok := w.host.(multiRootWindowHost); ok {
				mh.openMultiRootInNewWindow(folders)
				return
			}
		}
		w.host.openFolderInNewWindow(e.Path)
	}
}

func (w *Workbench) projectRecentList(c *ui.Context, p *theme.Palette, entries []session.RecentEntry) {
	pr := &w.projects
	pr.list.Key = func(i int) any { return entries[i].Path }
	pr.list.Selected = &pr.selected
	pr.list.Label = func(i int) string { return projectBaseName(entries[i].Path) }
	// Not listTheme: its MinHeight(0) collapses this wrapper to nothing in
	// the popover's auto-height column, drawing the actions over the rows.
	ui.Themed(c, theme.Tree(c.Theme(), p)).AlignItems(ui.Stretch).Children(func() {
		list := ui.List(c.Key("project-recent-list"), &pr.list, len(entries)).TrackScroll(&pr.scroll).
			MaxHeight(theme.ProjectListMax).AutoFocus().
			Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).Label(locales.WelcomeRecent())
		// The list itself has focus during arrow-key navigation. Focused
		// buttons in a row get the same keys from the row's context menu.
		menuRequested := list.Shortcut(ui.Shift, ui.KeyF10) || list.Shortcut(0, ui.KeyContextMenu)
		var selectedBounds ui.Rect
		list.Rows(func(row ui.ListRow) {
			e := w.recentProjectRow(row.Context, p, entries[row.Index], true)
			if menuRequested && row.Index == pr.selected {
				selectedBounds = e.Bounds()
			}
		})
		if pr.selected >= 0 && pr.selected < len(entries) {
			switch {
			case menuRequested:
				if selectedBounds.H == 0 {
					selectedBounds = list.Bounds()
					selectedBounds.H = 0
				}
				w.openKeyboardContextMenu(selectedBounds, w.recentMenuEntries(entries[pr.selected]))
			case list.Submitted():
				w.openRecentProject(entries[pr.selected], true)
			}
		}
	})
}

// projectPanel is the project switcher popover attached under the title bar's
// project button: recent folders list, Open Folder…, and Close Folder.
func (w *Workbench) projectPanel(c *ui.Context, p *theme.Palette, entry ui.Element) {
	if !w.projects.open {
		return
	}
	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("project-panel")).Bind(&w.projects.panelHandle).
			AttachTo(entry, ui.AnchorBottomStart, ui.AnchorTopStart).
			Width(theme.ProjectPickerWidth).AlignItems(ui.Stretch).Background(p.Elev).Border(theme.Hairline, p.Line).
			Radius(theme.RadiusXL).Clip().Role(ui.RoleDialog).Label(locales.TitleSwitchProject())
		theme.ShadowPopover.On(panel, p)
		panel.Children(func() {
			ui.Row(c).Padding(theme.Space8, theme.Space12, theme.Space4, theme.Space12).Gap(theme.Space6).Children(func() {
				ui.Icon(c, icons.Recent).FontSize(theme.IconSmall).TextColor(p.Text3)
				ui.Text(c, locales.WelcomeRecent()).FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).
					TextColor(p.Text3)
				ui.Spacer(c)
				if len(w.recentFolders) > 0 {
					IconButton{Icon: icons.Delete, Label: locales.ActionClearRecent()}.
						Build(c.Key("project-clear-recent")).OnClick(w.clearRecent)
				}
			})
			if len(w.recentFolders) == 0 {
				ui.Text(c, locales.WelcomeRecentEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3).
					Padding(theme.Space6, theme.Space12, theme.Space10, theme.Space12)
			} else {
				w.projectRecentList(c, p, w.recentFolders)
			}
			ui.Box(c).Height(theme.Hairline).Background(p.Line)
			ui.Column(c).Padding(theme.Space4).Gap(theme.Space2).AlignItems(ui.Stretch).Children(func() {
				open := w.projectActionRow(c.Key("project-open-folder"), p, icons.FolderOpen,
					locales.ActionOpenFolderEllipsis(), w.shortcut("folder.open").Text, func() {
						w.projects.open = false
						w.chooseFolder()
					})
				w.projectActionRow(c.Key("project-open-workspace"), p, icons.Files,
					locales.ActionWorkspaceOpenFile(), w.shortcut(actionWorkspaceOpenFile).Text, func() {
						w.projects.open = false
						w.chooseWorkspaceFile()
					})
				if !w.isRemote() {
					w.projectActionRow(c.Key("project-add-folder"), p, icons.NewFolder,
						locales.ActionWorkspaceAddFolder(), w.shortcut(actionWorkspaceAddFolder).Text, func() {
							w.projects.open = false
							w.chooseAddFolders()
						})
				}
				if w.ws != nil && !w.ws.IsRemote() {
					w.projectActionRow(c.Key("project-save-workspace"), p, icons.Save,
						locales.ActionWorkspaceSaveAs(), w.shortcut(actionWorkspaceSaveAs).Text, func() {
							w.projects.open = false
							w.saveWorkspaceAs()
						})
				}
				w.projectActionRow(c.Key("project-connect-ssh"), p, icons.RemoteSSH,
					actionName(actionRemoteSSHConnect), w.shortcut(actionRemoteSSHConnect).Text, func() {
						w.projects.open = false
						w.run(actionRemoteSSHConnect)
					})
				if w.isWindows() {
					w.projectActionRow(c.Key("project-open-wsl"), p, icons.Terminal,
						actionName(actionWSLOpenFolder), "", func() {
							w.projects.open = false
							w.openWSLPicker(wslPickOpenFolder)
						})
				}
				if len(w.recentFolders) == 0 {
					open.AutoFocus()
				}
				if w.ws != nil {
					w.projectActionRow(c.Key("project-close-folder"), p, icons.Close,
						w.closeWorkspaceLabel(), "", func() {
							w.projects.open = false
							w.closeFolder()
						})
				}
			})
		})
		// Scoped Escape takes priority over a row's tooltip once the
		// context menu is gone. Overlay Escape also works without focus.
		if panel.OverlayShortcut(0, ui.KeyEscape) || (!w.menu.ctx && panel.Shortcut(0, ui.KeyEscape)) {
			w.projects.open = false
		}
	})
}

// finishProjectPanel runs after the context menu is built so a press inside
// it can keep the project panel open, even if that press also chose an item.
func (w *Workbench) finishProjectPanel(c *ui.Context, hadContextMenu bool) {
	if !w.projects.open {
		return
	}
	menuPressed := hadContextMenu && c.Resolve(w.menu.panelHandle).PressedInside()
	if !menuPressed && c.Resolve(w.projects.panelHandle).PressedOutside() {
		w.projects.open = false
	} else if hadContextMenu && !w.menu.ctx {
		w.projects.list.Focus(c)
	}
}

func (w *Workbench) projectActionRow(c *ui.Context, p *theme.Palette, icon *ui.SVG, label, keys string, do func()) ui.Element {
	b := ui.ButtonBase(c).Height(theme.RecentRowHeight).Padding(0, theme.Space10).Gap(theme.Space8).
		Radius(theme.RadiusM).Justify(ui.Start).Cursor(ui.CursorPointer).Label(label)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
	}
	b.Children(func() {
		ui.Icon(c, icon).FontSize(theme.IconSize).TextColor(p.Text2).Shrink(0)
		ui.Text(c, label).FontSize(theme.FontUI).TextColor(p.Text).SingleLine().Grow(1)
		if keys != "" {
			kbd(c, p, keys)
		}
	})
	return b.OnClick(do)
}
