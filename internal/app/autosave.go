package app

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
)

const (
	autoSaveAfterDelay = "afterDelay"
	autoSaveOnFocus    = "onFocusChange"
)

type autoSaveJob struct {
	tab    *docTab
	before reloadSnapshot
	delay  time.Duration
	timer  *time.Timer
}

func (w *Workbench) canAutoSave(t *docTab) bool {
	if w.shutDown || w.confirm != nil || w.closing != nil || w.draftClosing != nil || w.copyAsk != nil ||
		!t.canSaveOriginal() || t.path == "" || t.stamp == (document.Stamp{}) ||
		!t.dirty() || w.tree.changingPath(t.path) {
		return false
	}
	for _, tab := range append(w.peerTabs(t), t) {
		if tab.recovered || tab.deleted || tab.conflict || tab.force || tab.err != nil || tab.saveErr != nil || tab.saving {
			return false
		}
	}
	return true
}

func (w *Workbench) syncAutoSave(c *ui.Context) {
	if w.set.FilesAutoSave == autoSaveAfterDelay {
		w.scheduleAutoSaves()
	} else {
		w.stopAutoSaveTimers()
	}
	var focused *editor.Buffer
	if w.set.FilesAutoSave == autoSaveOnFocus && !w.autoSaveBlurred {
		for group := range w.groupActive {
			if t := w.activeTabIn(group); t != nil && t.st != nil && t.editorHandle.FocusWithin(c) {
				focused = t.st.Buffer
				break
			}
		}
	}
	w.autoSaveFocusChanged(focused)
}

func (w *Workbench) autoSaveFocusChanged(focused *editor.Buffer) {
	previous := w.autoSaveFocused
	w.autoSaveFocused = focused
	if previous == nil || previous == focused || w.set.FilesAutoSave != autoSaveOnFocus {
		return
	}
	for _, t := range w.tabs {
		if t.st != nil && t.st.Buffer == previous && w.canAutoSave(t) {
			w.save(t)
			return
		}
	}
}

func (w *Workbench) scheduleAutoSaves() {
	delay := time.Duration(w.set.FilesAutoSaveDelay) * time.Millisecond
	seen := make(map[*editor.Buffer]bool)
	for _, t := range w.tabs {
		if !w.canAutoSave(t) || seen[t.st.Buffer] {
			continue
		}
		buf := t.st.Buffer
		seen[buf] = true
		before := snapshotReload(t)
		if job := w.autoSaveJobs[buf]; job != nil {
			if job.tab == t && job.delay == delay && sameAutoSaveRevision(job.before, before) {
				continue
			}
			job.timer.Stop()
		}
		job := &autoSaveJob{tab: t, before: before, delay: delay}
		job.timer = time.AfterFunc(delay, func() { w.update(func() { w.runAutoSave(buf, job) }) })
		if w.autoSaveJobs == nil {
			w.autoSaveJobs = make(map[*editor.Buffer]*autoSaveJob)
		}
		w.autoSaveJobs[buf] = job
	}
	for buf, job := range w.autoSaveJobs {
		if !seen[buf] {
			job.timer.Stop()
			delete(w.autoSaveJobs, buf)
		}
	}
}

func sameAutoSaveRevision(a, b reloadSnapshot) bool {
	return a.st == b.st && a.path == b.path && a.pathGen == b.pathGen && a.loadGen == b.loadGen &&
		a.stamp == b.stamp && a.version == b.version && a.metaVer == b.metaVer &&
		a.snippetSession == b.snippetSession && a.snippetDraftRev == b.snippetDraftRev
}

func (w *Workbench) runAutoSave(buf *editor.Buffer, job *autoSaveJob) {
	if w.autoSaveJobs[buf] != job {
		return
	}
	delete(w.autoSaveJobs, buf)
	t := job.tab
	if w.set.FilesAutoSave == autoSaveAfterDelay && job.delay == time.Duration(w.set.FilesAutoSaveDelay)*time.Millisecond &&
		w.hasTab(t) && w.canAutoSave(t) && sameAutoSaveRevision(job.before, snapshotReload(t)) {
		w.saveTabFrom(t, saveAfterDelay, nil)
	}
}

func (w *Workbench) stopAutoSaveTimers() {
	for _, job := range w.autoSaveJobs {
		job.timer.Stop()
	}
	clear(w.autoSaveJobs)
}
