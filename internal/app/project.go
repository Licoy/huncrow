package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/egoist/mygo"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/gitx"
	mdpkg "github.com/Licoy/huncrow/internal/markdown"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// chooseFolder asks the user for a folder with the system's dialog, and
// opens it.
func (w *Workbench) chooseFolder() {
	if w.opening || w.win == nil {
		return
	}
	w.opening = true
	win := w.win
	defaultPath := ""
	if w.ws != nil && !w.ws.IsRemote() {
		defaultPath = w.ws.Root()
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: win, Title: locales.OpenFolderTitle(), ButtonLabel: locales.ActionOpen(),
			DefaultPath: defaultPath, Directory: true, CreateDirectories: true,
		})
		w.update(func() {
			w.opening = false
			if err != nil || len(paths) == 0 {
				return
			}
			w.openFolder(paths[0])
		})
	}()
}

// openFolder prepares the destination before asking to close the old tabs.
func (w *Workbench) openFolder(dir string) {
	if w.openingWorkspace || w.shutDown || w.pendingClose() != nil {
		return
	}
	dir = canonicalFolder(dir)
	if w.host != nil && w.host.folderOpenElsewhere(w, dir) {
		w.toast(locales.WorkspaceDraftsInUse(dir))
		return
	}
	w.loadFolder(dir)
}

// defaultWorkspaceWatchExclude skips heavy generated/dependency directories
// during recursive file watching without hiding them from the file tree.
var defaultWorkspaceWatchExclude = []string{
	"dist/",
	"build/",
	"target/",
	".venv/",
	"venv/",
	"__pycache__/",
	".next/",
	".nuxt/",
	"Pods/",
	".gradle/",
	"vendor/",
	".cache/",
	".turbo/",
}

type folderResult struct {
	folder loadedFolder
	err    error
}

func (w *Workbench) loadFolder(dir string) {
	currentID := w.workspaceID()
	if target, ok := remoteuri.Parse(dir); ok {
		sess := w.remote.session
		if sess == nil || !sameRemoteAuthority(w.remoteAuthority(), target.Authority) || sess.State() == remotessh.StateDisconnected {
			hostTarget, err := remotessh.ParseHostInput(target.Authority)
			if err != nil {
				w.toast(locales.RemoteSSHConnectFailed(target.Authority, err.Error()))
				w.finishFolderRequest(false)
				return
			}
			w.openingRoot = dir
			w.openingWorkspace = true
			w.connectSSHHost(hostTarget, target.Path)
			return
		}
		w.folderLoad++
		load := w.folderLoad
		result := make(chan folderResult, 1)
		w.folderResult = result
		w.openingRoot = dir
		w.openingWorkspace = true
		stateDir := w.stateDir()
		fallback := w.fallbackEncoding()
		exclude := slices.Clone(w.set.FilesExclude)
		revoked := w.revokedTrust[dir] || w.revokedTrust[target.URI()]
		ctx := w.ctx
		go func() {
			folder, err := loadRemoteFolder(ctx, sess, target.Path, currentID, stateDir, fallback, exclude, revoked)
			result <- folderResult{folder: folder, err: err}
			w.update(func() {
				if w.folderResult == result {
					w.folderResult = nil
					got := <-result
					w.finishFolderLoad(load, got.folder, got.err)
				}
			})
		}()
		return
	}
	w.folderLoad++
	load := w.folderLoad
	result := make(chan folderResult, 1)
	w.folderResult = result
	w.openingRoot = dir
	w.openingWorkspace = true
	stateDir := w.stateDir()
	fallback := w.fallbackEncoding()
	o := workspace.Options{
		Exclude: slices.Clone(w.set.FilesExclude), WatchExclude: defaultWorkspaceWatchExclude,
		Trasher: w.opts.Trasher, Quarantine: w.opts.Quarantine, Watcher: w.opts.Watcher,
	}
	waitDrafts := w.draftReleaseDone
	go func() {
		if waitDrafts != nil {
			<-waitDrafts
		}
		folder, err := loadFolder(dir, currentID, stateDir, fallback, o)
		result <- folderResult{folder: folder, err: err}
		w.update(func() {
			if w.folderResult == result {
				w.folderResult = nil
				got := <-result
				w.finishFolderLoad(load, got.folder, got.err)
			}
		})
	}()
}

type loadedFolder struct {
	ws             *workspace.Workspace
	wsFileRaw      map[string]json.RawMessage
	skippedFolders []workspace.FolderError
	remoteBackend  *remotessh.WorkspaceBackend
	same           bool
	drafts         loadedDrafts
	state          session.State
	stateErr       error
	trust          gitx.WorkspaceIdentity
	trustIDs       []gitx.WorkspaceIdentity
	trusted        bool
	trustErr       error
	// readme is the folder's README to open when it restores no tabs.
	readme string
}

func loadRemoteFolder(ctx context.Context, sess *remotessh.Session, remotePath, currentID, stateDir string, fallback document.Encoding, exclude []string, revoked bool) (loadedFolder, error) {
	wb, ws, err := sess.OpenWorkspace(ctx, remotePath, remotessh.RemoteWorkspaceOptions{
		Exclude:    exclude,
		Restricted: true,
	})
	if err != nil {
		return loadedFolder{}, err
	}
	folder := loadedFolder{ws: ws, remoteBackend: wb, same: currentID != "" && sameFolder(ws.ID(), currentID)}
	if !revoked {
		remoteGit := (gitx.Git{}).WithRemote(sess.Authority(), sess.GitBackend(wb.HandleID()))
		id, inspectErr := remoteGit.InspectWorkspace(ctx, ws.Root())
		if inspectErr != nil {
			folder.trustErr = inspectErr
		} else {
			folder.trust = id
			trusted, trustErr := session.LoadRemoteWorkspaceTrust(stateDir, ws.ID(), id)
			if trustErr != nil {
				folder.trustErr = trustErr
			} else if trusted {
				if setErr := sess.SetRestricted(ctx, wb.HandleID(), false); setErr != nil {
					folder.trustErr = setErr
				} else {
					folder.trusted = true
				}
			}
		}
	}
	if !folder.same && stateDir != "" {
		folder.drafts = openWorkspaceDrafts(stateDir, ws, fallback)
		if folder.drafts.err == nil {
			folder.state, folder.stateErr = session.LoadWorkspaceContext(ctx, stateDir, ws)
		}
	}
	if !folder.same {
		folder.readme = ws.Readme()
	}
	return folder, nil
}

func loadFolder(dir, currentID, stateDir string, fallback document.Encoding, o workspace.Options) (loadedFolder, error) {
	if workspace.IsWorkspaceFile(dir) {
		return loadWorkspaceFile(dir, currentID, stateDir, fallback, o)
	}
	ws, err := workspace.Open(dir, o)
	if err != nil {
		return loadedFolder{}, err
	}
	folder := loadedFolder{ws: ws, same: currentID != "" && sameFolder(ws.ID(), currentID)}
	folder.trust, folder.trusted, folder.trustErr = session.LoadWorkspaceTrust(stateDir, ws.Root())
	folder.trustIDs = []gitx.WorkspaceIdentity{folder.trust}
	if !folder.same && stateDir != "" {
		folder.drafts = openWorkspaceDrafts(stateDir, ws, fallback)
		if folder.drafts.err == nil {
			folder.state, folder.stateErr = session.LoadWorkspace(stateDir, ws)
		}
	}
	if !folder.same {
		folder.readme = ws.Readme()
	}
	return folder, nil
}

// openReadme shows the README of a folder just opened without tabs, in a
// preview tab, rendered when it is Markdown.
func (w *Workbench) openReadme(path string) {
	w.suppressRecentFileRecord = true
	t := w.openFile(path, true)
	w.suppressRecentFileRecord = false
	if t != nil && mdpkg.IsMarkdownPath(path) {
		t.mdMode = mdModePreview
	}
}

func (f loadedFolder) close() {
	if f.ws != nil {
		f.ws.Close()
	}
	closeDraftOwner(f.drafts.owner)
}

func (w *Workbench) finishFolderLoad(load uint64, folder loadedFolder, err error) {
	if load != w.folderLoad || w.shutDown {
		folder.close()
		return
	}
	if err != nil {
		if workspace.IsWorkspaceFile(w.openingRoot) {
			w.toast(locales.WorkspaceOpenFileFailed(err.Error()))
		} else {
			w.toast(locales.OpenFolderFailed(err.Error()))
		}
		w.finishFolderRequest(false)
		return
	}
	if msg := w.draftOpenError(folder.ws.ID(), folder.drafts); msg != "" {
		folder.close()
		w.logf(outputApp, true, msg)
		w.toast(msg)
		w.finishFolderRequest(false)
		return
	}
	if w.pendingClose() != nil {
		folder.close()
		w.finishFolderRequest(false)
		return
	}
	if !folder.same && (w.ws != nil || len(w.tabs) > 0 && w.closeStandaloneOnSwitch) {
		w.requestClose(&closeRequest{saveSession: true, then: func() {
			w.activateFolder(folder)
			w.finishFolderRequest(true)
		}, cancel: func() {
			folder.close()
			w.finishFolderRequest(false)
		}})
		return
	}
	w.activateFolder(folder)
	w.finishFolderRequest(true)
}

func (w *Workbench) cancelFolderLoad(wait bool) {
	w.folderLoad++
	if result := w.folderResult; result != nil {
		w.folderResult = nil
		closeResult := func() { (<-result).folder.close() }
		if wait {
			closeResult()
		} else {
			go closeResult()
		}
	}
	w.folderQueue = nil
	w.finishFolderRequest(false)
}

func (w *Workbench) activateFolder(folder loadedFolder) {
	keepTerminalOpen := !folder.same && w.bottomOpen && w.section == sectionTerminal
	prevBottomHeight := w.bottomHeight
	w.wsGen++
	if !folder.ws.IsRemote() {
		if w.remote.session != nil || w.remote.authority != "" {
			w.teardownRemoteSession(false)
		}
	} else {
		if t, ok := remoteuri.Parse(folder.ws.ID()); ok {
			if w.remote.session != nil && !sameRemoteAuthority(w.remoteAuthority(), t.Authority) {
				w.teardownRemoteSession(false)
			}
			w.remote.authority = t.Authority
		}
		w.remote.remoteRoot = folder.ws.Root()
	}
	w.closeWorkspace()
	if folder.ws.IsRemote() {
		w.remote.wsBackend = folder.remoteBackend
		w.remote.searchBackend = newRemoteSearchBackend(w.remote.session, folder.remoteBackend)
		w.resetRemoteAIRuntime()
	} else if w.aiAgents.remoteScope != "" {
		w.resetRemoteAIRuntime()
	}
	if !folder.same {
		w.resetPythonEnvState()
		w.resetTerminalsOnWorkspaceChange()
		w.closeDrafts()
		w.tree.forgetAll()
		w.nav = navHistory{}
		w.recent = nil
		w.git.msg = ""
		w.git.commitEditor = commitEditorState{}
		w.search.query = ""
	}
	if folder.stateErr != nil {
		w.logf(outputApp, true, locales.OutputSessionRestoreFailed(folder.stateErr.Error()))
	}
	revoked := w.revokedTrust[folder.ws.ID()] || (!folder.ws.IsRemote() && w.revokedTrust[folder.trust.Workspace.Path])
	if !revoked && !folder.ws.IsRemote() {
		for _, id := range folder.trustIDs {
			if w.revokedTrust[id.Workspace.Path] {
				revoked = true
				break
			}
		}
	}
	if folder.trusted && !revoked {
		if len(folder.trustIDs) > 0 {
			w.allowWorkspaceMulti(folder.trustIDs)
		} else {
			w.allowWorkspace(folder.trust)
		}
	} else if folder.trusted && revoked && folder.ws.IsRemote() && w.remote.session != nil && folder.remoteBackend != nil {
		sess, handleID := w.remote.session, folder.remoteBackend.HandleID()
		go func() { _ = sess.SetRestricted(context.Background(), handleID, true) }()
	}
	if folder.trustErr != nil {
		w.logf(outputApp, true, locales.WorkspaceTrustFailed(folder.trustErr.Error()))
	}
	w.wsFileRaw = folder.wsFileRaw
	w.reportSkippedWorkspaceFolders(folder.skippedFolders)
	w.setWorkspace(folder.ws, w.wsGen, folder.state, folder.same)
	if keepTerminalOpen && !hasSavedSession(folder.state) {
		w.bottomOpen = true
		if prevBottomHeight >= theme.BottomPanelMin {
			w.bottomHeight = prevBottomHeight
		}
		w.section = sectionTerminal
		w.maybeAutoStartTerminal()
		w.lastSession = w.sessionState()
	}
	if folder.drafts.owner != nil {
		w.installDrafts(folder.drafts, false)
	}
	if !folder.same && folder.readme != "" && len(w.tabs) == 0 {
		w.openReadme(folder.readme)
	}
	w.rebuildAppMenu()
	w.noteWorkspaceOpenedMulti(folder.ws)
	w.reloadSnippets()
}

// setWorkspace makes ws the workspace: restores its session state, lists its
// folder, and watches for changes on disk.
func (w *Workbench) setWorkspace(ws *workspace.Workspace, gen uint64, st session.State, same bool) {
	w.ws = ws
	w.git.remoteWorkspace = ws != nil && ws.IsRemote()
	w.wsCtx, w.wsCancel = context.WithCancel(context.Background())
	w.degraded = false
	w.tree.reset()
	if !same {
		w.restoreSession(st)
		w.logf(outputApp, false, locales.OutputWorkspaceOpened(ws.ID()))
	}
	w.sessionReady = true
	w.lastSession = w.sessionState()
	w.refreshPythonEnv()
	w.detectGit()
	// Trusted local workspaces start indexing once detectGit finishes so they
	// do not run a throwaway non-Git full-tree walk first.
	if w.trust.ctx == nil || ws.IsRemote() {
		w.startIndex()
	}
	if ws.IsMultiRoot() {
		roots := ws.Roots()
		if !same && !hasSavedSession(st) {
			for _, root := range roots {
				w.tree.state.Open.Add(root)
			}
		}
		for _, root := range roots {
			w.listDir(root)
		}
		for dir := range w.tree.state.Open.All() {
			if !ws.IsRoot(dir) {
				w.listDir(dir)
			}
		}
	} else if ws.Root() != "" {
		w.listDir(ws.Root())
		for dir := range w.tree.state.Open.All() {
			w.listDir(dir)
		}
	}
	w.invalidateProjectSnippetsIfMismatch(ws.Root())
	w.startProjectSnippetsWatch()
	w.startWorkspaceWatch(ws, gen)
}

// closeWorkspace stops the workspace open, if any.
func (w *Workbench) closeWorkspace() {
	w.recoveryDialog = nil
	w.stopProjectSnippetWatches()
	w.invalidateProjectSnippets()
	if w.wsCancel != nil {
		w.wsCancel()
		w.wsCtx, w.wsCancel = nil, nil
	}
	w.stopWorkspaceTrust()
	w.cancelPythonWork()
	w.stopLSP()
	w.stopRemoteReconnectTask()
	w.resetAIChatOnWorkspaceChange()
	w.resetStructureOnWorkspaceChange()
	w.mdImages.invalidateWorkspace(w.ws)
	w.stopIndex()
	w.dropResults()
	w.stopRepoDiscovery()
	w.closeAllRepos()
	w.git.remoteWorkspace = false
	w.git.failure, w.git.failMsg = gitOK, ""
	if w.wsStop != nil {
		w.wsStop()
		w.wsStop = nil
	}
	w.remote.wsBackend = nil
	w.remote.searchBackend = nil
	w.wsFileRaw = nil
	if ws := w.ws; ws != nil {
		w.ws = nil
		go ws.Close()
	}
}

// projectName is the name of the folder or workspace open, "" for none.
func (w *Workbench) projectName() string {
	if w.ws == nil {
		return ""
	}
	if wsFile := w.ws.WorkspaceFile(); wsFile != "" {
		return locales.WorkspaceTitleNamed(workspace.WorkspaceFileName(wsFile))
	}
	if w.ws.IsMultiRoot() {
		folders := w.ws.Folders()
		if len(folders) > 1 {
			return locales.WorkspaceTitleUntitled(folders[0].Name, len(folders)-1)
		}
		if len(folders) == 1 {
			return folders[0].Name
		}
	}
	return projectBaseName(w.ws.ID())
}

// relPath returns path relative to the folder open, with slashes, or path
// itself outside it. In multi-root mode, paths include the disambiguated root
// folder name prefix.
func (w *Workbench) relPath(path string) string {
	if w.ws == nil {
		return path
	}
	if w.ws.IsMultiRoot() {
		folder, rel, ok := w.ws.RelPath(path)
		if !ok {
			return path
		}
		label := w.ws.DisambiguatedFolderLabels()[folder.Root]
		if label == "" {
			label = folder.Name
		}
		if rel == "" || rel == "." {
			return label
		}
		return label + "/" + rel
	}
	style := w.pathStyle()
	rel, err := style.Rel(w.ws.Root(), path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(style.Separator())) {
		return path
	}
	return style.ToSlash(rel)
}

// applyChanges follows changes on disk: the folders of the tree they are
// in list again, and the tabs of files changed check them.
func (w *Workbench) applyChanges(changes []workspace.Change) {
	w.indexChanges(changes)
	w.gitWorkspaceChanged(changes)
	if w.shouldReloadProjectSnippetsOnChanges(changes) {
		w.reloadSnippets()
	}
	style := w.pathStyle()
	for _, ch := range changes {
		if ch.Op == workspace.Removed {
			w.clearProblemsUnder(ch.Path)
		}
		if ch.Op == workspace.Renamed && ch.OldPath != "" && ch.Path != "" && !style.Equal(ch.OldPath, ch.Path) {
			w.clearProblemsUnder(ch.OldPath)
			w.followExternalRename(ch.OldPath, ch.Path)
		}
	}
	dirs := map[string]bool{}
	changedTabs := map[*docTab]bool{}
	for _, ch := range changes {
		switch ch.Op {
		case workspace.Degraded:
			if !w.degraded {
				w.degraded = true
				w.toast(locales.WatchDegraded())
			}
			continue
		case workspace.Hint:
			dirs[ch.Path] = true
			if w.ws != nil && w.ws.IsRoot(ch.Path) {
				// A hint at a root may mean the watch lost track of
				// changes anywhere inside it, so every folder listed in that
				// root may be stale.
				for dir := range w.tree.entries {
					if insideWithStyle(style, dir, ch.Path) {
						dirs[dir] = true
					}
				}
			}
			for _, t := range w.tabs {
				if insideWithStyle(style, t.path, ch.Path) {
					changedTabs[t] = true
				}
			}
			continue
		}
		for _, p := range []string{ch.Path, ch.OldPath} {
			if p == "" {
				continue
			}
			dirs[style.Dir(p)] = true
			if ch.Op == workspace.Removed || ch.Op == workspace.Renamed {
				w.tree.forget(p)
			}
			for _, t := range w.tabs {
				if insideWithStyle(style, t.path, p) || style.Equal(t.path, p) {
					changedTabs[t] = true
				}
			}
		}
	}
	for dir := range dirs {
		if w.tree.loaded(dir) {
			w.listDir(dir)
		}
	}
	for _, t := range w.tabs {
		if changedTabs[t] {
			w.checkTabFromExternalChange(t)
		}
	}
}

// followExternalRename updates open workspace tabs when the watcher reports an
// explicit OldPath -> Path rename (for example, `mv a.txt a.sh` in a remote
// terminal or an early inotify event arriving before the tree rename RPC
// completes), unless a distinct tab is already open at the destination path.
func (w *Workbench) followExternalRename(old, new string) {
	style := w.pathStyle()
	moving := make(map[*docTab]string)
	for _, t := range w.tabs {
		if t.access != workspaceDocument || t.path == "" {
			continue
		}
		if nextPath, ok := movedPathWithStyle(style, t.path, old, new); ok {
			moving[t] = nextPath
		}
	}
	if len(moving) == 0 {
		return
	}
	for _, t := range w.tabs {
		if _, isMoving := moving[t]; isMoving || t.path == "" {
			continue
		}
		for _, dest := range moving {
			if style.Equal(t.path, dest) {
				return
			}
		}
	}
	w.moved(old, new)
}

// opError is the message of an error of a file operation.
func opError(err error) string {
	switch {
	// These two can hold ErrExists as their cause.
	case errors.Is(err, workspace.ErrOldInTrash):
		return locales.ErrorOldInTrash()
	case errors.Is(err, workspace.ErrTargetChanged):
		return locales.ErrorTargetChanged()
	case errors.Is(err, workspace.ErrExists):
		return locales.ErrorExists()
	case errors.Is(err, workspace.ErrOutsideWorkspace):
		return locales.ErrorOutsideWorkspace()
	case errors.Is(err, workspace.ErrIntoSelf):
		return locales.ErrorIntoSelf()
	case errors.Is(err, workspace.ErrReplaceBlocked):
		return locales.ErrorReplaceBlocked()
	}
	return err.Error()
}
