package app

import (
	"time"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/locales"
)

// Updates connects the workbench to the background update service and native
// update window. OnChange notifies on the main thread and returns the
// unsubscribe function.
type Updates interface {
	Enabled() bool
	Start()
	Close()
	Check()
	Available() string
	SetAutomaticChecks(on bool)
	LastCheck() time.Time
	OnChange(func()) func()
}

const actionCheckUpdates = "app.checkUpdates"

func (w *Workbench) watchUpdates(invalidate func()) {
	if w.opts.Updates != nil {
		w.stopUpdates = w.opts.Updates.OnChange(func() {
			if !w.shutDown {
				invalidate()
			}
		})
	}
}

func (w *Workbench) checkForUpdates() {
	if w.opts.Updates != nil {
		w.opts.Updates.Check()
	}
}

func (w *Workbench) availableUpdateLabel() string {
	if w.opts.Updates != nil {
		if version := w.opts.Updates.Available(); version != "" {
			return locales.UpdateVersionAvailable(version)
		}
	}
	return ""
}

func (w *Workbench) updateMenuEntry() menuEntry {
	label := w.availableUpdateLabel()
	if label == "" {
		label = menuActionCheckUpdates()
	}
	return menuEntry{
		Icon:     icons.Update,
		Label:    label,
		Disabled: w.opts.Updates == nil,
		Do:       func() { w.run(actionCheckUpdates) },
	}
}
