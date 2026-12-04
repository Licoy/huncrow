package app

import (
	"path/filepath"

	"github.com/egoist/mygo"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) chooseDocument() {
	if w.isRemote() && w.remote.session != nil {
		w.openRemotePathPicker(remotePickFile, w.defaultRemotePickerDir(), func(path string) {
			w.openRemoteExternalFile(path, false)
		}, nil)
		return
	}
	if w.opening || w.win == nil {
		return
	}
	w.opening = true
	opts := mygo.OpenDialogOptions{Parent: w.win, Title: locales.OpenDocumentTitle(), Multiple: true}
	if w.ws != nil && !w.ws.IsRemote() {
		opts.DefaultPath = w.ws.Root()
	}
	go func() {
		paths, err := mygo.Dialog.Open(opts)
		w.update(func() {
			w.opening = false
			if err != nil {
				w.toast(locales.OpenDocumentFailed(err.Error()))
				return
			}
			for _, path := range paths {
				w.openExternalFile(path, false)
			}
		})
	}()
}

func openDocumentExternally(file document.File, stamp document.Stamp) error {
	if file.ExternalRemote || (file.Workspace != nil && file.Workspace.IsRemote()) {
		return workspace.ErrOutsideWorkspace
	}
	path := file.Path
	if file.Workspace != nil {
		root, target, err := file.Workspace.FileRoot(path)
		if err != nil {
			return err
		}
		defer root.Close()
		if target != stamp.WorkspaceTarget {
			return document.ErrConflict
		}
		path = filepath.Join(file.Workspace.Root(), target)
	}
	return mygo.Shell.OpenPath(path)
}
