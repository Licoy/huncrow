package app

import "github.com/Licoy/huncrow/locales"

// windowTitle names the window by what it shows, as the Dock, the Window
// menu and the window switcher list it: the active tab and the folder
// open, either alone, or the app's name for neither.
func (w *Workbench) windowTitle() string {
	file := ""
	if t := w.activeTab(); t != nil {
		file = t.name()
	}
	folder := w.projectName()
	var base string
	switch {
	case file != "" && folder != "":
		base = locales.WindowTitle(file, folder)
	case file != "":
		base = file
	case folder != "":
		base = folder
	default:
		base = locales.AppName()
	}
	if auth := w.remoteAuthority(); auth != "" {
		return base + " [" + locales.RemoteSSHStatusConnected(auth) + "]"
	}
	return base
}

// syncWindowTitle sets the native title when it changed; views build
// several times a frame, the title changes rarely.
func (w *Workbench) syncWindowTitle() {
	if w.win == nil || w.shutDown {
		return
	}
	if title := w.windowTitle(); title != w.title {
		w.title = title
		w.win.SetTitle(title)
	}
}
