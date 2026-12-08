package app

import (
	"github.com/egoist/mygo"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

// watchFileDrops opens what is dropped on the window from another app, such
// as Finder or Explorer: a folder becomes the workspace, files open in tabs.
// Elements that take dropped files themselves, like the terminal, keep them.
func (w *Workbench) watchFileDrops(win *mygo.Window) {
	win.OnFileDrop(func(e *mygo.FileDropEvent) {
		paths := append([]string(nil), e.Paths...)
		go func() {
			dirs, files := fsutil.SplitDirs(paths)
			w.update(func() { w.openDropped(dirs, files) })
		}()
	})
}

// openDropped opens the first dropped folder as the workspace, which may ask
// to close the open tabs; with no folder among them, it opens the files locally
// or uploads them into the open remote SSH workspace root.
func (w *Workbench) openDropped(dirs, files []string) {
	if w.shutDown {
		return
	}
	if len(dirs) > 1 {
		w.openMultiRootPaths(dirs)
		return
	}
	if len(dirs) == 1 {
		w.openFolder(dirs[0])
		return
	}
	if len(files) == 1 && workspace.IsWorkspaceFile(files[0]) {
		w.openFolder(files[0])
		return
	}
	if w.isRemote() && w.ws != nil && w.ws.IsRemote() {
		if len(files) > 0 {
			w.uploadLocalFilesToRemoteDir(files, w.ws.Root())
		}
		return
	}
	for _, path := range files {
		w.openExternalFile(path, false)
	}
}
