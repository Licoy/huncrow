package app

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

const actionSaveAs = "file.saveAs"

var errSaveAsChanged = errors.New("document changed during Save As")

type saveAsJob struct {
	tab          *docTab
	done         func(error)
	forClose     bool
	onlyUntitled bool
	title        string
}

func (t *docTab) canSaveAs() bool {
	return t != nil && t.kind == kindText && t.st != nil
}

func (w *Workbench) hasSaveDialog() bool {
	return w.saveDialogFn != nil || w.win != nil || (w.isRemote() && w.remote.session != nil)
}

func sameSaveAsTab(a, b *docTab) bool {
	if a == nil || b == nil {
		return false
	}
	if a == b {
		return true
	}
	return a.st != nil && b.st != nil && a.st.Buffer != nil && a.st.Buffer == b.st.Buffer
}

func chainSaveAsDone(first, second func(error)) func(error) {
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	return func(err error) {
		first(err)
		second(err)
	}
}

func (w *Workbench) isQueuedForSaveAs(t *docTab) bool {
	if t == nil {
		return false
	}
	for _, job := range w.saveAsQueue {
		if sameSaveAsTab(job.tab, t) {
			return true
		}
	}
	return false
}

func untitledSaveExt(t *docTab) string {
	if t == nil {
		return ".txt"
	}
	lang := t.customLang
	if lang == nil && t.st != nil {
		lang = t.st.Buffer.Language()
	}
	if lang != nil {
		for _, ext := range lang.Extensions {
			ext = strings.TrimSpace(ext)
			if ext == "" {
				continue
			}
			if !strings.HasPrefix(ext, ".") {
				ext = "." + ext
			}
			return ext
		}
	}
	return ".txt"
}

func (w *Workbench) saveAsDefaultPath(t *docTab) string {
	style := w.pathStyle()
	if t.isUntitled() || t.path == "" {
		name := t.name() + untitledSaveExt(t)
		if w.ws != nil {
			dir := w.ws.Root()
			if sel := w.selectedPath(); sel != "" && w.isDir(sel) {
				dir = sel
			}
			return style.Join(dir, name)
		}
		if w.isRemote() && w.remote.session != nil {
			return style.Join(w.defaultRemotePickerDir(), name)
		}
		return name
	}
	ext := style.Ext(t.name())
	copyName := locales.SaveAsCopyName(strings.TrimSuffix(t.name(), ext)) + ext
	return style.Join(style.Dir(t.path), copyName)
}

func (w *Workbench) saveAsActive() {
	w.saveAs(w.activeTab())
}

func (w *Workbench) saveAs(t *docTab) {
	if !t.canSaveAs() || !w.hasSaveDialog() {
		return
	}
	w.startOrQueueSaveAs(saveAsJob{tab: t, title: locales.ActionFileSaveAs()})
}

func (w *Workbench) saveUntitled(t *docTab, forClose bool, done func(bool)) {
	var after func(error)
	if done != nil {
		after = func(err error) { done(err == nil) }
	}
	w.saveUntitledAfter(t, forClose, after)
}

func (w *Workbench) saveUntitledAfter(t *docTab, forClose bool, done func(error)) {
	if !t.canSaveAs() || !w.hasSaveDialog() {
		if forClose {
			w.abortClose(t)
		}
		if done != nil {
			done(context.Canceled)
		}
		return
	}
	w.startOrQueueSaveAs(saveAsJob{
		tab:          t,
		done:         done,
		forClose:     forClose,
		onlyUntitled: true,
		title:        locales.ActionFileSave(),
	})
}

func (w *Workbench) startOrQueueSaveAs(job saveAsJob) {
	if w.savingTab(job.tab) != nil {
		if w.saveAsCurrent != nil && sameSaveAsTab(w.saveAsCurrent.tab, job.tab) {
			w.saveAsCurrent.forClose = w.saveAsCurrent.forClose || job.forClose
			w.saveAsCurrent.done = chainSaveAsDone(w.saveAsCurrent.done, job.done)
		} else if job.done != nil {
			job.done(errSaveAsChanged)
		}
		return
	}
	for i := range w.saveAsQueue {
		if sameSaveAsTab(w.saveAsQueue[i].tab, job.tab) {
			w.saveAsQueue[i].forClose = w.saveAsQueue[i].forClose || job.forClose
			w.saveAsQueue[i].done = chainSaveAsDone(w.saveAsQueue[i].done, job.done)
			return
		}
	}
	if w.saveAsCurrent != nil {
		w.saveAsQueue = append(w.saveAsQueue, job)
		return
	}
	w.runSaveAs(job)
}

func (w *Workbench) runSaveAs(job saveAsJob) {
	t := job.tab
	dialogFn := w.saveDialogFn
	if dialogFn == nil && w.isRemote() && w.remote.session != nil {
		t.saving = true
		w.saveAsCurrent = &job
		source := snapshotReload(t)
		w.openRemotePathPicker(remotePickSave, w.saveAsDefaultPath(t), func(path string) {
			w.saveAsPicked(t, source, path, nil)
		}, func() {
			w.saveAsPicked(t, source, "", nil)
		})
		return
	}
	if dialogFn == nil {
		if w.win == nil {
			if job.forClose {
				w.abortClose(t)
			}
			if job.done != nil {
				job.done(context.Canceled)
			}
			return
		}
		dialogFn = mygo.Dialog.Save
	}
	t.saving = true
	w.saveAsCurrent = &job
	win, source := w.win, snapshotReload(t)
	title := job.title
	if title == "" {
		title = locales.ActionFileSaveAs()
	}
	opts := mygo.SaveDialogOptions{
		Parent: win, Title: title, ButtonLabel: locales.ActionSave(),
		DefaultPath: w.saveAsDefaultPath(t), CreateDirectories: true,
	}
	go func() {
		path, err := dialogFn(opts)
		w.update(func() { w.saveAsPicked(t, source, path, err) })
	}()
}

func (w *Workbench) saveAsPicked(t *docTab, source reloadSnapshot, path string, err error) {
	if w.shutDown {
		t.saving = false
		if w.saveAsCurrent != nil && w.saveAsCurrent.tab == t {
			w.saveAsCurrent = nil
		}
		return
	}
	if err != nil || path == "" || !w.isSameDocument(t, source) {
		w.abortClose(t)
		reason := err
		if reason == nil && path == "" {
			reason = context.Canceled
		} else if reason == nil {
			reason = errSaveAsChanged
		}
		w.endSaveAs(t, false, reason)
		if err != nil {
			w.reportSaveAsFailure(t.name(), err)
		}
		return
	}
	style := w.pathStyle()
	path = style.Clean(path)
	if (source.path != "" && style.Equal(path, source.path)) || w.tabForPath(path) != nil {
		w.abortClose(t)
		w.endSaveAs(t, false, document.ErrConflict)
		w.reportSaveAsFailure(style.Base(path), document.ErrConflict)
		return
	}
	finish := w.beginFileChange([]string{path})
	if finish == nil {
		w.abortClose(t)
		w.endSaveAs(t, false, errSaveAsChanged)
		return
	}
	ws, wsGen, wasUntitled := w.ws, w.wsGen, t.isUntitled()
	isRemote := w.isRemote()
	before := snapshotReload(t)
	result := w.prepareSave(t, before)
	opts := document.SaveOptions{TrimTrailingSpace: w.set.FilesTrimTrailing, FinalNewline: w.set.FilesFinalNewline}
	go func() {
		destPath := path
		var destWS *workspace.Workspace
		if ws != nil && ws.IsRemote() {
			wsStyle := ws.Style()
			if wsStyle.Within(ws.Root(), path) && !wsStyle.Equal(ws.Root(), path) {
				destPath = path
				destWS = ws
			} else {
				result.err = workspace.ErrOutsideWorkspace
				w.update(func() {
					defer finish()
					w.savedAs(t, destPath, result)
				})
				return
			}
		} else if isRemote {
			result.err = workspace.ErrOutsideWorkspace
			w.update(func() {
				defer finish()
				w.savedAs(t, destPath, result)
			})
			return
		} else if wasUntitled && ws != nil {
			if wsPath := cliWorkspacePath(ws.Root(), path); wsPath != "" && wsPath != ws.Root() {
				if root, _, err := ws.FileRoot(wsPath); err == nil {
					_ = root.Close()
					destPath = wsPath
					destWS = ws
				}
			}
		}
		if destWS != nil {
			result = result.writeFile(document.File{Path: destPath, Workspace: destWS}, document.Stamp{}, opts)
			result.destWS = destWS
			result.destWSGen = wsGen
		} else {
			result = result.write(destPath, document.Stamp{}, opts)
		}
		w.update(func() {
			defer finish()
			w.savedAs(t, destPath, result)
		})
	}()
}

func (w *Workbench) endSaveAs(t *docTab, succeeded bool, err error) {
	recheck := t.recheck
	done := t.finishSave()
	var job *saveAsJob
	if w.saveAsCurrent != nil && w.saveAsCurrent.tab == t {
		job = w.saveAsCurrent
		w.saveAsCurrent = nil
	}
	if recheck && w.hasTab(t) && t.path != "" {
		w.check(t)
	}
	if !succeeded && job != nil && job.forClose {
		w.cancelQueuedCloseSaveAs()
	}
	if job != nil && job.done != nil {
		job.done(err)
	}
	w.pumpSaveAsQueue()
	w.continueClose()
	if done != nil {
		done(false)
	}
}

func (w *Workbench) cancelQueuedCloseSaveAs() {
	kept := w.saveAsQueue[:0]
	var canceled []func(error)
	for _, q := range w.saveAsQueue {
		if q.forClose {
			if q.done != nil {
				canceled = append(canceled, q.done)
			}
			continue
		}
		kept = append(kept, q)
	}
	w.saveAsQueue = kept
	for _, fn := range canceled {
		fn(context.Canceled)
	}
}

func (w *Workbench) pumpSaveAsQueue() {
	for w.saveAsCurrent == nil && len(w.saveAsQueue) > 0 {
		next := w.saveAsQueue[0]
		w.saveAsQueue = w.saveAsQueue[1:]
		if w.shutDown {
			if next.done != nil {
				next.done(context.Canceled)
			}
			continue
		}
		if !w.hasTab(next.tab) || !next.tab.canSaveAs() || w.savingTab(next.tab) != nil {
			if next.done != nil {
				next.done(errSaveAsChanged)
			}
			continue
		}
		if next.onlyUntitled && !next.tab.isUntitled() {
			if next.done != nil {
				var err error
				if next.tab.dirty() {
					err = errSaveAsChanged
				}
				next.done(err)
			}
			continue
		}
		w.runSaveAs(next)
		return
	}
}

func (w *Workbench) reportSaveAsFailure(name string, err error) {
	reason := err.Error()
	if errors.Is(err, document.ErrConflict) {
		reason = locales.SaveAsDestinationExists()
	}
	msg := locales.SaveFailed(name, reason)
	w.logf(outputApp, true, msg)
	w.toast(msg)
}

func (w *Workbench) savedAs(t *docTab, path string, result saveResult) {
	style := w.pathStyle()
	succeeded := false
	saveErr := errSaveAsChanged
	defer func() { w.endSaveAs(t, succeeded, saveErr) }()
	if result.err != nil {
		saveErr = result.err
		w.abortClose(t)
		w.reportSaveAsFailure(style.Base(path), result.err)
		return
	}
	if result.verifyErr != nil {
		saveErr = result.verifyErr
		w.abortClose(t)
		w.reportSaveAsFailure(style.Base(path), result.verifyErr)
		return
	}
	if result.diskState != document.Unchanged {
		saveErr = document.ErrConflict
		w.abortClose(t)
		w.reportSaveAsFailure(style.Base(path), document.ErrConflict)
		return
	}
	if !w.isSameDocument(t, result.before) {
		return
	}
	if w.tabForPath(path) != nil {
		saveErr = document.ErrConflict
		w.abortClose(t)
		w.toast(locales.SaveAsCopyStillOpen(style.Base(path)))
		return
	}
	wasUntitled := t.isUntitled()
	w.noteVimSaveCompletion(t, result.before)
	inWorkspace := result.destWS != nil && w.ws == result.destWS && w.wsGen == result.destWSGen && (wasUntitled || result.destWS.IsRemote())
	if !inWorkspace {
		result.stamp.WorkspaceTarget = ""
	}
	views := []*docTab{t}
	for _, peer := range w.peerTabs(t) {
		if peer.st != nil && peer.st.Buffer == result.before.st.Buffer {
			views = append(views, peer)
		}
	}
	if !t.langOverride {
		t.st.Buffer.SetLanguage(languageFor(path))
	}
	for _, tab := range views {
		releaseMedia(tab)
		w.lspCloseTab(tab)
		w.invalidateTabStructure(tab)
		tab.untitled = 0
		tab.path, tab.lossy, tab.preview = path, false, false
		if inWorkspace {
			tab.scope = w.ws
			tab.access = workspaceDocument
			tab.externalRemote = false
		} else {
			tab.scope = nil
			tab.externalRemote = false
			if wasUntitled {
				if w.ws == nil {
					tab.access = standaloneDocument
				} else {
					tab.access = externalDocument
				}
			} else if tab.access == workspaceDocument || tab.access == libraryDocument {
				tab.access = externalDocument
			}
		}
		tab.pathGen++
		tab.st.Label = tab.name()
		tab.st.ReadOnly = tab.info == infoLongLine || tab.info == infoLarge
		if tab.info == infoReadOnly || tab.info == infoLibrary {
			tab.info = infoNone
		}
	}
	result.before.path = path
	w.applySavedDocument(t, result)
	if inWorkspace {
		if lspEligible(t) {
			w.lspOpenTab(t)
			for _, tab := range views[1:] {
				tab.lspOpen = t.lspOpen
				tab.lspLang = t.lspLang
				tab.lspVer = t.lspVer
				tab.lspText = t.lspText
				tab.wordsReady = t.wordsReady
				tab.wordsVer = t.wordsVer
			}
		}
		if w.tree.tokens != nil {
			ownerRoot := w.ws.RootFor(path)
			if ownerRoot == "" {
				ownerRoot = w.ws.Root()
			}
			for d := style.Dir(path); insideWithStyle(style, d, ownerRoot); d = style.Dir(d) {
				if w.tree.loaded(d) || style.Equal(d, ownerRoot) {
					w.listDir(d)
				}
				if style.Equal(d, ownerRoot) {
					break
				}
			}
		}
		ch := []workspace.Change{{Op: workspace.Created, Path: path}}
		w.indexChanges(ch)
		w.gitWorkspaceChanged(ch)
	}
	for _, tab := range views {
		w.loadBase(tab)
	}
	w.noteActiveEditorChanged()
	w.syncOpenDocuments()
	w.noteRecent(path)
	w.noteRecentFile(path, t.isRemoteTab())
	succeeded = true
	if !t.dirty() {
		saveErr = nil
	}
}
