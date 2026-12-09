package app

import (
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo"
)

type quitApproval struct {
	valid  func() bool
	commit func()
}

type quitPlan struct {
	approvals   map[*appWindow]quitApproval
	waiting     *appWindow
	approvedAll bool
	// relaunch is set when the quit was asked by a relaunch, which the
	// quit then requests once every window has approved.
	relaunch bool
}

func (a *App) requestQuit() { a.quit() }

func (a *App) beforeQuit(e *mygo.QuitEvent) {
	if e.SessionEnding {
		a.quitting = nil
		a.rememberWindows(false)
		for _, w := range a.windows {
			w.wb.shutdown()
		}
		return
	}
	relaunch := a.relaunching != nil && a.relaunching()
	if plan := a.quitting; plan != nil {
		plan.relaunch = plan.relaunch || relaunch
		if !plan.approvedAll {
			e.PreventDefault()
			return
		}
		// The user could edit or open a window while the second native quit
		// was queued. Recheck all approvals before dropping any tabs.
		if next := a.nextQuitWindow(plan); next != nil {
			e.PreventDefault()
			plan.approvedAll = false
			a.askQuitWindow(plan, next)
			return
		}
		a.rememberWindows(plan.relaunch)
		for _, w := range a.windows {
			if approval, ok := plan.approvals[w]; ok {
				approval.commit()
			}
		}
		a.quitting = nil
		return
	}
	if !slices.ContainsFunc(a.windows, func(w *appWindow) bool { return !w.wb.canCloseImmediately() }) {
		a.rememberWindows(relaunch)
		return
	}
	e.PreventDefault()
	a.quitting = &quitPlan{approvals: make(map[*appWindow]quitApproval), relaunch: relaunch}
	a.advanceQuit(a.quitting)
}

func (a *App) advanceQuit(plan *quitPlan) {
	if a.quitting != plan || plan.waiting != nil {
		return
	}
	if next := a.nextQuitWindow(plan); next != nil {
		a.askQuitWindow(plan, next)
		return
	}
	plan.approvedAll = true
	if plan.relaunch && a.relaunch != nil {
		// Relaunch, not Quit: a quit the windows held up must not lose the
		// relaunch the updater asked for.
		a.relaunch()
		return
	}
	a.quit()
}

// mygoRelaunch names MyGo's App.Relaunch, whose main-thread task runs the
// quit sequence, OnBeforeQuit included, synchronously. MyGo (v0.10.0) does
// not otherwise tell a relaunch from a quit; recheck this when upgrading it.
const mygoRelaunch = "github.com/egoist/mygo.(*Application).Relaunch"

// quitFromRelaunch reports whether the quit under way was asked by
// App.Relaunch. Call it from a quit listener.
func quitFromRelaunch() bool { return calledFrom(mygoRelaunch) }

// calledFrom reports whether fn, or a closure of it, is on the caller's
// stack.
func calledFrom(fn string) bool {
	pcs := make([]uintptr, 128)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	for {
		f, more := frames.Next()
		if f.Function == fn || strings.HasPrefix(f.Function, fn+".") {
			return true
		}
		if !more {
			return false
		}
	}
}

func (a *App) nextQuitWindow(plan *quitPlan) *appWindow {
	for _, w := range a.windows {
		if w.wb.canCloseImmediately() {
			delete(plan.approvals, w)
			continue
		}
		if approval, ok := plan.approvals[w]; ok && approval.valid() {
			continue
		}
		return w
	}
	return nil
}

func (a *App) askQuitWindow(plan *quitPlan, w *appWindow) {
	plan.waiting = w
	a.focus(w)
	w.wb.askQuitApproval(func(approval quitApproval) {
		if a.quitting == plan && plan.waiting == w {
			plan.approvals[w] = approval
			plan.waiting = nil
			a.advanceQuit(plan)
		}
	}, func() {
		if a.quitting == plan {
			a.quitting = nil
		}
	})
}

func (w *Workbench) askQuitApproval(approved func(quitApproval), canceled func()) {
	w.updateLive(func() {
		w.requestClose(&closeRequest{saveSession: true, approve: approved, cancel: canceled})
	})
}

func (w *Workbench) approveQuit(req *draftClose) {
	req.approve(quitApproval{
		valid: func() bool { return w.pendingClose() == nil && !w.draftCloseChanged(req) },
		commit: func() {
			// Native OnClose flushes the kept drafts and clears discarded
			// file drafts before releasing the owners.
			w.finalizeClose(req)
			w.allowClose = true
		},
	})
}
