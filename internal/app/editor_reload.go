package app

import (
	"errors"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func canReloadDiffTab(t *docTab) bool {
	if t == nil || t.kind != kindDiff || t.diff == nil {
		return false
	}
	switch t.diff.mode {
	case diffWorking, diffStaged, diffDisk, diffRevisionWorking:
		return true
	default:
		return false
	}
}

// canReloadTab reports whether t represents a file or live diff that can be
// reloaded from disk.
func (w *Workbench) canReloadTab(t *docTab) bool {
	if t == nil || w.savingTab(t) != nil {
		return false
	}
	if t.kind == kindDiff {
		return canReloadDiffTab(t)
	}
	if t.path == "" || t.isUntitled() {
		return false
	}
	switch t.kind {
	case kindLoading, kindSettings, kindSnippets, kindMerge, kindRevision, kindSelectionHistory:
		return false
	default:
		return true
	}
}

// reloadActiveFile reloads the active tab from disk, confirming first when the
// tab has unsaved edits or an unresolved disk conflict.
func (w *Workbench) reloadActiveFile() {
	w.requestReloadTab(w.activeTab())
}

// requestReloadTab reloads t from disk, prompting with a danger confirmation
// dialog when unsaved edits would be lost.
func (w *Workbench) requestReloadTab(t *docTab) {
	if !w.canReloadTab(t) {
		return
	}
	if t.kind == kindDiff {
		w.loadDiffWith(t, false)
		return
	}
	if t.dirty() || t.conflict || t.force {
		tab, path := t, t.path
		w.ask = &askRequest{
			title:   locales.ConfirmReloadTitle(tab.name()),
			body:    locales.ConfirmReloadBody(),
			confirm: locales.ActionReload(),
			danger:  true,
			open:    true,
			do: func() {
				if w.hasTab(tab) && tab.path == path {
					w.reloadTabFromDisk(tab, true)
				}
			},
		}
		return
	}
	w.reloadTabFromDisk(t, false)
}

func (w *Workbench) clearTabConflictAndForce(t *docTab) {
	t.conflict, t.force = false, false
	for _, peer := range w.peerTabs(t) {
		peer.conflict, peer.force = false, false
	}
}

func (w *Workbench) startManualTabLoad(t *docTab, keep bool) {
	if isMarkdownTab(t) {
		w.mdImageVer++
	}
	w.load(t, keep)
	if w.hasTab(t) && t.loadGen != 0 {
		t.manualReloadGen = t.loadGen
	}
}

// reloadTabFromDisk checks or reloads t from disk. When force is true (after
// user confirmation on a dirty/conflicted tab), it unconditionally reloads the
// disk contents. Otherwise it checks whether disk content differs first and
// gives explicit feedback when the file is already up to date.
func (w *Workbench) reloadTabFromDisk(t *docTab, force bool) {
	if !w.canReloadTab(t) {
		return
	}
	if t.kind == kindFailed || t.deleted {
		w.clearTabConflictAndForce(t)
		w.startManualTabLoad(t, false)
		return
	}
	if force {
		w.clearTabConflictAndForce(t)
		w.startManualTabLoad(t, true)
		return
	}
	if w.win == nil && w.updateFn == nil {
		w.startManualTabLoad(t, true)
		return
	}
	w.gen++
	t.checkGen = w.gen
	checkGen := t.checkGen
	file, path, stamp, gen, pathGen := t.documentFile(), t.path, t.stamp, t.loadGen, t.pathGen
	go func() {
		state, err := file.Check(stamp)
		w.updateLive(func() {
			if !w.hasTab(t) || t.path != path || t.pathGen != pathGen || t.loadGen != gen || t.checkGen != checkGen || t.stamp != stamp {
				return
			}
			if saving := w.savingTab(t); saving != nil {
				saving.recheck = true
				return
			}
			if err != nil {
				if errors.Is(err, workspace.ErrOutsideWorkspace) {
					w.markDiskConflict(t)
					t.err = err
				}
				msg := locales.FileReadError(t.name(), err.Error())
				w.logf(outputApp, true, msg)
				w.toast(msg)
				return
			}
			switch state {
			case document.Deleted:
				w.markDiskDeleted(t, true)
			case document.Modified:
				if t.dirty() || t.conflict {
					w.markDiskConflict(t)
					return
				}
				w.markDiskDeleted(t, false)
				w.startManualTabLoad(t, true)
			default:
				w.markDiskDeleted(t, false)
				if isMarkdownTab(t) {
					w.mdImageVer++
				}
				if t.kind == kindText {
					w.loadBase(t)
				}
				w.toast(locales.ToastFileUpToDate(t.name()))
			}
		})
	}()
}

// refreshFileTree re-lists all loaded directories in the workspace tree,
// refreshes the file index, checks open workspace tabs, and refreshes Git.
func (w *Workbench) refreshFileTree() {
	if w.ws == nil {
		return
	}
	roots := w.ws.Roots()
	seen := make(map[string]bool, len(roots)+len(w.tree.entries))
	dirs := make([]string, 0, len(roots)+len(w.tree.entries))
	for _, root := range roots {
		if root != "" && !seen[root] {
			seen[root] = true
			dirs = append(dirs, root)
		}
	}
	for dir := range w.tree.entries {
		if !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	for _, dir := range dirs {
		w.listDir(dir)
	}
	if len(roots) > 0 {
		hints := make([]workspace.Change, 0, len(roots))
		for _, root := range roots {
			if root != "" {
				hints = append(hints, workspace.Change{Op: workspace.Hint, Path: root, IsDir: true})
			}
		}
		if len(hints) > 0 {
			w.indexChanges(hints)
		}
	}
	for _, t := range w.tabs {
		if t.path == "" || t.isUntitled() {
			continue
		}
		if t.kind == kindDiff {
			if canReloadDiffTab(t) {
				w.loadDiffWith(t, false)
			}
			continue
		}
		if w.win != nil || w.updateFn != nil {
			w.checkTabFromExternalChange(t)
		}
	}
	if w.git.repo != nil {
		w.refreshGit()
	}
}
