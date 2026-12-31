package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) workspaceOptions() workspace.Options {
	return workspace.Options{
		Exclude:      slices.Clone(w.set.FilesExclude),
		WatchExclude: defaultWorkspaceWatchExclude,
		Trasher:      w.opts.Trasher,
		Quarantine:   w.opts.Quarantine,
		Watcher:      w.opts.Watcher,
	}
}

func (w *Workbench) isMultiRoot() bool {
	return w.ws != nil && w.ws.IsMultiRoot()
}

func (w *Workbench) closeWorkspaceLabel() string {
	if w.isMultiRoot() {
		return locales.ActionCloseWorkspace()
	}
	return locales.ActionCloseFolder()
}

// chooseAddFolders opens a system directory picker (supporting multiple
// selection) and adds the chosen folder(s) to the active workspace.
func (w *Workbench) chooseAddFolders() {
	if w.isRemote() {
		w.toast(locales.WorkspaceMultiRootRemoteUnsupported())
		return
	}
	if w.opening || w.win == nil {
		return
	}
	w.opening = true
	win := w.win
	defaultPath := ""
	if w.ws != nil && !w.ws.IsRemote() {
		defaultPath = filepath.Dir(w.ws.Root())
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            win,
			Title:             locales.WorkspaceAddFolderTitle(),
			ButtonLabel:       locales.WorkspaceAddButtonLabel(),
			DefaultPath:       defaultPath,
			Directory:         true,
			Multiple:          true,
			CreateDirectories: true,
		})
		w.update(func() {
			w.opening = false
			if err != nil || len(paths) == 0 {
				return
			}
			w.addFoldersToWorkspace(paths)
		})
	}()
}

// chooseWorkspaceFile opens a system file picker for .code-workspace files and
// opens the selected workspace.
func (w *Workbench) chooseWorkspaceFile() {
	if w.opening || w.win == nil {
		return
	}
	w.opening = true
	win := w.win
	defaultPath := ""
	if w.ws != nil && !w.ws.IsRemote() {
		if wsFile := w.ws.WorkspaceFile(); wsFile != "" {
			defaultPath = filepath.Dir(wsFile)
		} else {
			defaultPath = filepath.Dir(w.ws.Root())
		}
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      win,
			Title:       locales.WorkspaceOpenFileTitle(),
			ButtonLabel: locales.ActionOpen(),
			DefaultPath: defaultPath,
			Filters: []mygo.FileFilter{{
				Name:       locales.WorkspaceFileFilterName(),
				Extensions: []string{"code-workspace"},
			}},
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

// saveWorkspaceAs prompts for a .code-workspace destination and saves the
// current local workspace to that file.
func (w *Workbench) saveWorkspaceAs() {
	if w.ws == nil {
		return
	}
	if w.ws.IsRemote() {
		w.toast(locales.WorkspaceMultiRootRemoteUnsupported())
		return
	}
	if w.opening || (w.win == nil && w.saveDialogFn == nil) {
		return
	}
	w.opening = true
	win := w.win
	defaultPath := w.defaultWorkspaceSavePath()
	saveFn := w.saveDialogFn
	if saveFn == nil {
		saveFn = mygo.Dialog.Save
	}
	go func() {
		path, err := saveFn(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       locales.WorkspaceSaveAsTitle(),
			ButtonLabel: locales.ActionSave(),
			DefaultPath: defaultPath,
			Filters: []mygo.FileFilter{{
				Name:       locales.WorkspaceFileFilterName(),
				Extensions: []string{"code-workspace"},
			}},
			CreateDirectories: true,
		})
		w.update(func() {
			w.opening = false
			if err != nil || strings.TrimSpace(path) == "" {
				return
			}
			w.saveWorkspaceToFile(path)
		})
	}()
}

func (w *Workbench) defaultWorkspaceSavePath() string {
	if w.ws == nil {
		return ""
	}
	if wsFile := w.ws.WorkspaceFile(); wsFile != "" {
		return wsFile
	}
	folders := w.ws.Folders()
	if len(folders) == 0 {
		return ""
	}
	name := folders[0].Name
	if name == "" {
		name = "workspace"
	}
	return filepath.Join(filepath.Dir(folders[0].Root), name+workspace.FileExt)
}

// openWorkspaceConfigFile opens the active .code-workspace file in an editor tab.
func (w *Workbench) openWorkspaceConfigFile() {
	if w.ws == nil {
		return
	}
	wsFile := w.ws.WorkspaceFile()
	if wsFile == "" {
		return
	}
	if w.ws.Contains(wsFile) {
		w.openFile(wsFile, false)
		return
	}
	w.openExternalFile(wsFile, false)
}

// openMultiRootPaths opens a list of local directory paths as an untitled
// multi-root workspace (or a single folder when only one unique path is given).
func (w *Workbench) openMultiRootPaths(dirs []string) {
	specs := make([]workspace.FolderSpec, 0, len(dirs))
	for _, d := range dirs {
		d = canonicalFolder(d)
		if d == "" || remoteuri.IsSSH(d) || workspace.IsUntitledID(d) {
			continue
		}
		if slices.ContainsFunc(specs, func(existing workspace.FolderSpec) bool {
			return fsutil.EqualPath(existing.Path, d)
		}) {
			continue
		}
		specs = append(specs, workspace.FolderSpec{Path: d})
	}
	if len(specs) == 0 {
		return
	}
	if len(specs) == 1 {
		w.openFolder(specs[0].Path)
		return
	}
	w.openMultiRootWorkspace(specs)
}

// openMultiRootWorkspace opens specs as an untitled multi-root workspace,
// asking to close any existing workspace tabs first.
func (w *Workbench) openMultiRootWorkspace(specs []workspace.FolderSpec) {
	if w.openingWorkspace || w.shutDown || w.pendingClose() != nil || len(specs) == 0 {
		return
	}
	roots := make([]string, len(specs))
	for i, s := range specs {
		roots[i] = canonicalFolder(s.Path)
	}
	targetID := workspace.UntitledID(roots)
	if w.host != nil && w.host.folderOpenElsewhere(w, targetID) {
		w.toast(locales.WorkspaceDraftsInUse(targetID))
		return
	}
	currentID := w.workspaceID()
	w.folderLoad++
	load := w.folderLoad
	result := make(chan folderResult, 1)
	w.folderResult = result
	w.openingRoot = targetID
	w.openingWorkspace = true
	stateDir := w.stateDir()
	fallback := w.fallbackEncoding()
	o := w.workspaceOptions()
	clonedSpecs := slices.Clone(specs)
	waitDrafts := w.draftReleaseDone
	go func() {
		if waitDrafts != nil {
			<-waitDrafts
		}
		folder, err := loadMultiRootWorkspace(workspace.MultiOptions{
			Folders:    clonedSpecs,
			ForceMulti: len(clonedSpecs) > 1,
		}, nil, currentID, stateDir, fallback, o)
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

// reloadCurrentWorkspace reloads the active workspace (for example after
// files.exclude changes) while preserving multi-root folders and workspace file.
func (w *Workbench) reloadCurrentWorkspace() {
	if w.ws == nil {
		return
	}
	if wsFile := w.ws.WorkspaceFile(); wsFile != "" {
		w.openFolder(wsFile)
		return
	}
	if w.ws.IsMultiRoot() {
		w.openMultiRootWorkspace(w.ws.FolderSpecs())
		return
	}
	w.openFolder(w.ws.ID())
}

// addFoldersToWorkspace appends one or more local directories to the active
// workspace in-place without closing open tabs. If no workspace is open yet,
// the chosen folders become the window's workspace.
func (w *Workbench) addFoldersToWorkspace(dirs []string) {
	if w.shutDown || w.openingWorkspace || w.pendingClose() != nil || len(dirs) == 0 {
		return
	}
	if w.ws != nil && w.ws.IsRemote() {
		w.toast(locales.WorkspaceMultiRootRemoteUnsupported())
		return
	}
	if w.ws == nil {
		w.openMultiRootPaths(dirs)
		return
	}
	existingSpecs := w.ws.FolderSpecs()
	existingRoots := w.ws.Roots()
	var addedSpecs []workspace.FolderSpec
	for _, raw := range dirs {
		d := canonicalFolder(raw)
		if d == "" || remoteuri.IsSSH(d) || workspace.IsUntitledID(d) || workspace.IsWorkspaceFile(d) {
			continue
		}
		if slices.ContainsFunc(existingRoots, func(r string) bool { return fsutil.EqualPath(r, d) }) {
			continue
		}
		if slices.ContainsFunc(addedSpecs, func(s workspace.FolderSpec) bool { return fsutil.EqualPath(s.Path, d) }) {
			continue
		}
		addedSpecs = append(addedSpecs, workspace.FolderSpec{Path: d})
	}
	if len(addedSpecs) == 0 {
		w.toast(locales.WorkspaceFolderAlreadyAdded())
		return
	}

	nextSpecs := append(existingSpecs, addedSpecs...)
	wsFile := w.ws.WorkspaceFile()
	nextID := wsFile
	if nextID == "" {
		nextRoots := make([]string, len(nextSpecs))
		for i, s := range nextSpecs {
			nextRoots[i] = canonicalFolder(s.Path)
		}
		nextID = workspace.UntitledID(nextRoots)
	}
	if w.host != nil && w.host.folderOpenElsewhere(w, nextID) {
		w.toast(locales.WorkspaceDraftsInUse(nextID))
		return
	}
	addedRoots := make([]string, len(addedSpecs))
	for i, s := range addedSpecs {
		addedRoots[i] = s.Path
	}
	w.mutateWorkspaceFolders(nextSpecs, wsFile, w.wsFileRaw, wsFile != "", addedRoots, "", "")
}

// removeFolderFromWorkspace removes root from a multi-root workspace in-place.
// Open tabs belonging to the removed folder remain open as external documents
// so unsaved changes are never discarded.
func (w *Workbench) removeFolderFromWorkspace(root string) {
	if w.ws == nil || w.ws.IsRemote() || w.shutDown || w.openingWorkspace || w.pendingClose() != nil {
		return
	}
	folders := w.ws.Folders()
	if len(folders) <= 1 {
		return
	}
	var nextSpecs []workspace.FolderSpec
	removedName := ""
	for _, f := range folders {
		if fsutil.EqualPath(f.Root, root) {
			removedName = f.Name
			continue
		}
		name := f.Name
		if name == filepath.Base(f.Root) {
			name = ""
		}
		nextSpecs = append(nextSpecs, workspace.FolderSpec{Path: f.Root, Name: name})
	}
	if removedName == "" || len(nextSpecs) == 0 {
		return
	}
	wsFile := w.ws.WorkspaceFile()
	nextID := wsFile
	if nextID == "" {
		if len(nextSpecs) == 1 {
			nextID = nextSpecs[0].Path
		} else {
			roots := make([]string, len(nextSpecs))
			for i, s := range nextSpecs {
				roots[i] = s.Path
			}
			nextID = workspace.UntitledID(roots)
		}
	}
	if w.host != nil && w.host.folderOpenElsewhere(w, nextID) {
		w.toast(locales.WorkspaceDraftsInUse(nextID))
		return
	}
	w.mutateWorkspaceFolders(nextSpecs, wsFile, w.wsFileRaw, wsFile != "", nil, root, locales.WorkspaceRemovedFolder(removedName))
}

// saveWorkspaceToFile writes the active local workspace to path as a
// .code-workspace file and transitions the workspace to be backed by that file.
func (w *Workbench) saveWorkspaceToFile(path string) {
	if w.ws == nil || w.shutDown || w.openingWorkspace || w.pendingClose() != nil {
		return
	}
	if w.ws.IsRemote() {
		w.toast(locales.WorkspaceMultiRootRemoteUnsupported())
		return
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	if !workspace.IsWorkspaceFile(path) {
		path += workspace.FileExt
	}
	abs, err := fsutil.Abs(path)
	if err != nil {
		w.toast(locales.WorkspaceSaveFailed(err.Error()))
		return
	}
	if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		abs = filepath.Join(resolvedDir, filepath.Base(abs))
	}
	if w.host != nil && w.host.folderOpenElsewhere(w, abs) {
		w.toast(locales.WorkspaceDraftsInUse(abs))
		return
	}
	w.mutateWorkspaceFolders(w.ws.FolderSpecs(), abs, w.wsFileRaw, true, nil, "", locales.WorkspaceSavedToast(filepath.Base(abs)))
}

// reloadWorkspaceFromConfigFile refreshes the active workspace folders in-place
// after the user manually saves edits to the backing .code-workspace file.
func (w *Workbench) reloadWorkspaceFromConfigFile() {
	if w.ws == nil || w.ws.IsRemote() || w.shutDown || w.openingWorkspace || w.pendingClose() != nil {
		return
	}
	wsFile := w.ws.WorkspaceFile()
	if wsFile == "" {
		return
	}
	oldWS := w.ws
	w.folderLoad++
	load := w.folderLoad
	w.openingWorkspace = true
	stateDir := w.stateDir()
	fallback := w.fallbackEncoding()
	o := w.workspaceOptions()
	waitDrafts := w.draftReleaseDone
	go func() {
		if waitDrafts != nil {
			<-waitDrafts
		}
		wf, err := workspace.ReadWorkspaceFile(wsFile)
		var res mutatedWorkspace
		if err == nil {
			var specs []workspace.FolderSpec
			specs, err = workspace.ResolveWorkspaceFolders(wf)
			if err == nil {
				res, err = prepareMutatedWorkspace(specs, wf.Path, wf.Raw, false, oldWS.ID(), stateDir, fallback, o)
			}
		}
		w.update(func() {
			if load != w.folderLoad || w.shutDown || w.ws != oldWS {
				res.close()
				return
			}
			w.openingWorkspace = false
			if err != nil {
				res.close()
				w.toast(locales.WorkspaceOpenFileFailed(err.Error()))
				return
			}
			if res.drafts.err != nil {
				msg := w.draftOpenError(res.ws.ID(), res.drafts)
				res.close()
				if msg != "" {
					w.logf(outputApp, true, msg)
					w.toast(msg)
				}
				return
			}
			var added []string
			for _, r := range res.ws.Roots() {
				if !oldWS.IsRoot(r) {
					added = append(added, r)
				}
			}
			w.applyMutatedWorkspace(oldWS, res, added, "", "")
		})
	}()
}

type mutatedWorkspace struct {
	ws        *workspace.Workspace
	wsFileRaw map[string]json.RawMessage
	skipped   []workspace.FolderError
	trustIDs  []gitx.WorkspaceIdentity
	trusted   bool
	trustErr  error
	drafts    loadedDrafts
}

func (m mutatedWorkspace) close() {
	if m.ws != nil {
		_ = m.ws.Close()
	}
	closeDraftOwner(m.drafts.owner)
}

// mutateWorkspaceFolders opens an updated local workspace in the background
// (writing wsFile when writeFile is true) and swaps it into w in-place without
// closing open tabs.
func (w *Workbench) mutateWorkspaceFolders(
	specs []workspace.FolderSpec,
	wsFile string,
	existingRaw map[string]json.RawMessage,
	writeFile bool,
	addedRoots []string,
	removedRoot string,
	successToast string,
) {
	oldWS := w.ws
	if oldWS == nil || oldWS.IsRemote() {
		return
	}
	oldID := oldWS.ID()
	w.folderLoad++
	load := w.folderLoad
	w.openingWorkspace = true
	stateDir := w.stateDir()
	fallback := w.fallbackEncoding()
	o := w.workspaceOptions()
	clonedSpecs := slices.Clone(specs)
	clonedRaw := cloneRawMap(existingRaw)
	waitDrafts := w.draftReleaseDone

	go func() {
		if waitDrafts != nil {
			<-waitDrafts
		}
		res, err := prepareMutatedWorkspace(clonedSpecs, wsFile, clonedRaw, writeFile, oldID, stateDir, fallback, o)
		w.update(func() {
			if load != w.folderLoad || w.shutDown || w.ws != oldWS {
				res.close()
				return
			}
			w.openingWorkspace = false
			if err != nil {
				res.close()
				if wsFile != "" && len(addedRoots) == 0 && removedRoot == "" {
					w.toast(locales.WorkspaceSaveFailed(err.Error()))
				} else {
					w.toast(locales.OpenFolderFailed(err.Error()))
				}
				return
			}
			if res.drafts.err != nil {
				msg := w.draftOpenError(res.ws.ID(), res.drafts)
				res.close()
				if msg != "" {
					w.logf(outputApp, true, msg)
					w.toast(msg)
				}
				return
			}
			w.applyMutatedWorkspace(oldWS, res, addedRoots, removedRoot, successToast)
		})
	}()
}

func prepareMutatedWorkspace(
	specs []workspace.FolderSpec,
	wsFile string,
	existingRaw map[string]json.RawMessage,
	writeFile bool,
	oldID, stateDir string,
	fallback document.Encoding,
	o workspace.Options,
) (mutatedWorkspace, error) {
	multiOpts := workspace.MultiOptions{
		WorkspaceFile: wsFile,
		Folders:       specs,
		ForceMulti:    wsFile != "" || len(specs) > 1,
	}
	newWS, skipped, err := workspace.OpenMulti(multiOpts, o)
	if err != nil {
		return mutatedWorkspace{}, err
	}
	raw := existingRaw
	if wsFile != "" && writeFile {
		if raw == nil {
			// If saving over an existing .code-workspace file, preserve its settings.
			if existing, rerr := workspace.ReadWorkspaceFile(wsFile); rerr == nil {
				raw = existing.Raw
			}
		}
		if werr := workspace.WriteWorkspaceFile(wsFile, newWS.FolderSpecs(), raw); werr != nil {
			_ = newWS.Close()
			return mutatedWorkspace{}, werr
		}
	}

	trustIDs, allTrusted, trustErr := inspectMultiRootTrust(stateDir, newWS.Roots())
	out := mutatedWorkspace{
		ws:        newWS,
		wsFileRaw: raw,
		skipped:   skipped,
		trustIDs:  trustIDs,
		trusted:   allTrusted,
		trustErr:  trustErr,
	}
	if stateDir != "" && !sameFolder(newWS.ID(), oldID) {
		out.drafts = openWorkspaceDrafts(stateDir, newWS, fallback)
	}
	return out, nil
}

func (w *Workbench) applyMutatedWorkspace(
	oldWS *workspace.Workspace,
	res mutatedWorkspace,
	addedRoots []string,
	removedRoot string,
	successToast string,
) {
	oldID := oldWS.ID()
	wasMulti := oldWS.IsMultiRoot()
	oldRoot := oldWS.Root()
	newWS := res.ws

	w.flushSession()

	// Stop old workspace background services without closing open tabs.
	w.wsGen++
	gen := w.wsGen
	w.recoveryDialog = nil
	w.stopProjectSnippetWatches()
	w.invalidateProjectSnippets()
	if w.wsCancel != nil {
		w.wsCancel()
		w.wsCtx, w.wsCancel = nil, nil
	}
	w.stopWorkspaceTrust()
	w.stopLSP()
	w.cancelPythonWork()
	w.resetAIChatOnWorkspaceChange()
	w.mdImages.invalidateWorkspace(oldWS)
	w.stopIndex()
	w.dropResults()
	w.stopRepoDiscovery()
	w.closeAllRepos()
	w.git.failure, w.git.failMsg = gitOK, ""
	if w.wsStop != nil {
		w.wsStop()
		w.wsStop = nil
	}

	// Swap workspace and close old workspace backend asynchronously.
	w.ws = newWS
	w.nav.closed = nil
	w.wsFileRaw = res.wsFileRaw
	w.wsCtx, w.wsCancel = context.WithCancel(context.Background())
	w.degraded = false
	go oldWS.Close()

	// Re-scope surviving open tabs to newWS, keeping tabs from a removed root
	// safely open as external documents so unsaved edits are never lost.
	for _, t := range w.tabs {
		if t.path == "" || t.isUntitled() {
			continue
		}
		if t.access == workspaceDocument {
			if newWS.Contains(t.path) {
				t.scope = newWS
			} else {
				t.access = externalDocument
				t.scope = nil
				t.stamp.WorkspaceTarget = ""
			}
		} else if t.access == externalDocument && !t.externalRemote && newWS.Contains(t.path) {
			t.access = workspaceDocument
			t.scope = newWS
		}
	}

	// Migrate draft ownership when the workspace ID changed.
	if res.drafts.owner != nil {
		oldDrafts := w.drafts
		w.drafts = &draftState{
			owner:  res.drafts.owner,
			latest: session.DraftSnapshot{Sequence: res.drafts.snapshot.Sequence},
		}
		w.syncDrafts()
		if oldDrafts != nil {
			if oldDrafts.owner != nil {
				// Clear drafts from the previous workspace ID now that live buffers
				// are owned by the new workspace ID.
				emptySeq := oldDrafts.latest.Sequence + 1
				owner := oldDrafts.owner
				prevDone := w.draftReleaseDone
				done := make(chan struct{})
				w.draftReleaseDone = done
				go func() {
					defer close(done)
					if prevDone != nil {
						<-prevDone
					}
					_ = owner.Flush(session.DraftSnapshot{Sequence: emptySeq})
					closeDraftOwner(owner)
				}()
			}
		}
	}

	// Update file tree state cleanly.
	style := w.pathStyle()
	removedRoots := make([]string, 0, 1)
	if removedRoot != "" {
		removedRoots = append(removedRoots, removedRoot)
	}
	for _, r := range oldWS.Roots() {
		if !newWS.IsRoot(r) && !slices.ContainsFunc(removedRoots, func(x string) bool { return style.Equal(x, r) }) {
			removedRoots = append(removedRoots, r)
		}
	}
	for _, rem := range removedRoots {
		w.tree.forgetWithStyle(style, rem)
		var dropOpen []string
		for dir := range w.tree.state.Open.All() {
			if insideWithStyle(style, dir, rem) {
				dropOpen = append(dropOpen, dir)
			}
		}
		for _, dir := range dropOpen {
			w.tree.state.Open.Remove(dir)
		}
	}
	if newWS.IsMultiRoot() {
		if !wasMulti && oldRoot != "" {
			w.tree.state.Open.Add(oldRoot)
		}
		for _, r := range addedRoots {
			if resolved := newWS.RootFor(r); resolved != "" {
				w.tree.state.Open.Add(resolved)
			}
		}
		for _, r := range newWS.Roots() {
			if !w.tree.loaded(r) {
				w.listDir(r)
			}
		}
	} else {
		// Transitioned back to single-root mode.
		w.tree.state.Open.Remove(newWS.Root())
		w.listDir(newWS.Root())
	}
	w.tree.gen++

	// Recompute trust state across all current roots.
	revoked := w.revokedTrust[newWS.ID()]
	if !revoked {
		for _, id := range res.trustIDs {
			if w.revokedTrust[id.Workspace.Path] {
				revoked = true
				break
			}
		}
	}
	if res.trusted && !revoked && len(res.trustIDs) > 0 {
		w.allowWorkspaceMulti(res.trustIDs)
	}
	if res.trustErr != nil {
		w.logf(outputApp, true, locales.WorkspaceTrustFailed(res.trustErr.Error()))
	}
	w.reportSkippedWorkspaceFolders(res.skipped)

	w.sessionReady = true
	w.lastSession = w.sessionState()
	w.syncSession()
	w.detectGit()
	w.refreshPythonEnv()
	if w.trust.ctx == nil {
		w.startIndex()
	}
	w.startProjectSnippetsWatch()
	w.startWorkspaceWatch(newWS, gen)
	w.syncFileWatches()
	w.rebuildAppMenu()
	w.syncWindowTitle()
	w.noteWorkspaceMutated(oldID, newWS)
	w.reloadSnippets()
	if successToast != "" {
		w.toast(successToast)
	}
}

func (w *Workbench) startWorkspaceWatch(ws *workspace.Workspace, gen uint64) {
	if ws == nil || (w.opts.Watcher == nil && !ws.IsRemote()) || w.wsCtx == nil {
		return
	}
	ctx, stop := context.WithCancel(w.wsCtx)
	w.wsStop = stop
	err := ws.Watch(ctx, func(changes []workspace.Change) {
		w.update(func() {
			if gen == w.wsGen {
				w.applyChanges(changes)
			}
		})
	})
	if err != nil {
		stop()
		w.wsStop = nil
	}
}

func loadWorkspaceFile(wsPath, currentID, stateDir string, fallback document.Encoding, o workspace.Options) (loadedFolder, error) {
	wf, err := workspace.ReadWorkspaceFile(wsPath)
	if err != nil {
		return loadedFolder{}, err
	}
	specs, err := workspace.ResolveWorkspaceFolders(wf)
	if err != nil {
		return loadedFolder{}, err
	}
	return loadMultiRootWorkspace(workspace.MultiOptions{
		WorkspaceFile: wf.Path,
		Folders:       specs,
		ForceMulti:    true,
	}, wf.Raw, currentID, stateDir, fallback, o)
}

func loadMultiRootWorkspace(
	multi workspace.MultiOptions,
	wsFileRaw map[string]json.RawMessage,
	currentID, stateDir string,
	fallback document.Encoding,
	o workspace.Options,
) (loadedFolder, error) {
	ws, skipped, err := workspace.OpenMulti(multi, o)
	if err != nil {
		return loadedFolder{}, err
	}
	folder := loadedFolder{
		ws:             ws,
		wsFileRaw:      wsFileRaw,
		skippedFolders: skipped,
		same:           currentID != "" && sameFolder(ws.ID(), currentID),
	}
	folder.trustIDs, folder.trusted, folder.trustErr = inspectMultiRootTrust(stateDir, ws.Roots())
	if len(folder.trustIDs) > 0 {
		folder.trust = folder.trustIDs[0]
	}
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

func inspectMultiRootTrust(stateDir string, roots []string) ([]gitx.WorkspaceIdentity, bool, error) {
	ids := make([]gitx.WorkspaceIdentity, 0, len(roots))
	allTrusted := len(roots) > 0
	for _, root := range roots {
		id, trusted, err := session.LoadWorkspaceTrust(stateDir, root)
		if err != nil {
			return ids, false, err
		}
		ids = append(ids, id)
		if !trusted {
			allTrusted = false
		}
	}
	return ids, allTrusted, nil
}

func (w *Workbench) reportSkippedWorkspaceFolders(skipped []workspace.FolderError) {
	for _, s := range skipped {
		msg := locales.WorkspaceSkippedFolder(s.Spec.Path)
		w.logf(outputApp, true, msg)
		w.toast(msg)
	}
}

func (w *Workbench) noteWorkspaceOpenedMulti(ws *workspace.Workspace) {
	if ws == nil {
		return
	}
	var untitledFolders []string
	if workspace.IsUntitledID(ws.ID()) {
		untitledFolders = ws.Roots()
	}
	w.recordRecentWorkspace("", ws.ID(), untitledFolders)
}

func (w *Workbench) noteWorkspaceMutated(oldID string, ws *workspace.Workspace) {
	if ws == nil {
		return
	}
	var untitledFolders []string
	if workspace.IsUntitledID(ws.ID()) {
		untitledFolders = ws.Roots()
	}
	replaceOld := ""
	if workspace.IsUntitledID(oldID) && oldID != ws.ID() {
		replaceOld = oldID
	}
	w.recordRecentWorkspace(replaceOld, ws.ID(), untitledFolders)
}

func (w *Workbench) recordRecentWorkspace(replaceOld, root string, folders []string) {
	dir := w.stateDir()
	if w.shutDown || dir == "" {
		return
	}
	w.recentGen++
	gen := w.recentGen
	clonedFolders := slices.Clone(folders)
	w.recentJobs.Go(func() {
		if err := session.ReplaceRecentWorkspace(dir, replaceOld, root, clonedFolders); err != nil {
			slog.Error("save recent workspace", "error", err)
			return
		}
		entries := session.Recent(dir)
		w.update(func() {
			if gen == w.recentGen {
				w.setRecentFolders(entries)
				if !remoteuri.IsSSH(root) && !workspace.IsUntitledID(root) {
					w.syncDockRecentDocuments(false)
				}
			}
		})
	})
}

func (w *Workbench) openWindowEntry() session.OpenWindow {
	if w.openingRoot != "" {
		return session.OpenWindow{Path: w.openingRoot}
	}
	if w.ws == nil {
		return session.OpenWindow{}
	}
	if workspace.IsUntitledID(w.ws.ID()) {
		return session.OpenWindow{Path: w.ws.ID(), Folders: w.ws.Roots()}
	}
	return session.OpenWindow{Path: w.ws.ID()}
}

func (w *Workbench) openMultiRootFolders(dirs []string) {
	w.openMultiRootPaths(dirs)
}

func cloneRawMap(src map[string]json.RawMessage) map[string]json.RawMessage {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]json.RawMessage, len(src))
	for k, v := range src {
		dst[k] = slices.Clone(v)
	}
	return dst
}

// recentEntryDisplay formats the title, secondary detail, and tooltip for a
// recent folder, .code-workspace file, or untitled multi-root workspace entry.
func recentEntryDisplay(e session.RecentEntry, homeDir string) (title, detail, tooltip string, isWorkspace bool) {
	if folders := e.Folders(); len(folders) > 0 {
		names := make([]string, len(folders))
		fullPaths := make([]string, len(folders))
		for i, f := range folders {
			names[i] = projectBaseName(f)
			fullPaths[i] = formatDisplayPath(f, homeDir)
		}
		if len(folders) > 1 {
			title = locales.WorkspaceTitleUntitled(names[0], len(folders)-1)
		} else {
			title = names[0]
		}
		detail = strings.Join(names, ", ")
		tooltip = strings.Join(fullPaths, "\n")
		return title, detail, tooltip, true
	}
	if workspace.IsWorkspaceFile(e.Path) {
		title = locales.WorkspaceTitleNamed(workspace.WorkspaceFileName(e.Path))
		detail = formatParentPath(e.Path, homeDir)
		tooltip = formatDisplayPath(e.Path, homeDir)
		return title, detail, tooltip, true
	}
	return projectBaseName(e.Path), formatParentPath(e.Path, homeDir), formatDisplayPath(e.Path, homeDir), false
}
