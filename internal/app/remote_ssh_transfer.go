package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// remoteTransferMaxBytes caps single-file upload and download transfers over RPC.
// Overridable in tests to exercise size-limit error handling without large fixtures.
var remoteTransferMaxBytes int64 = 64 << 20

func formatTransferSizeLimit(limit int64) string {
	switch {
	case limit >= 1<<20:
		return fmt.Sprintf("%d MB", limit>>20)
	case limit >= 1<<10:
		return fmt.Sprintf("%d KB", limit>>10)
	default:
		return fmt.Sprintf("%d B", limit)
	}
}

// pickUploadLocalFiles opens the native file picker and uploads the selected
// local files into remoteDir on the active remote SSH workspace.
func (w *Workbench) pickUploadLocalFiles(remoteDir string) {
	if w.shutDown || w.ws == nil || !w.ws.IsRemote() {
		return
	}
	dialogFn := w.remote.pickUploadFilesFn
	if dialogFn == nil {
		if w.win == nil {
			return
		}
		dialogFn = mygo.Dialog.Open
	}
	posix := fsutil.POSIXStyle()
	if remoteDir == "" {
		remoteDir = w.ws.Root()
	} else {
		remoteDir = posix.Clean(remoteDir)
	}
	opts := mygo.OpenDialogOptions{
		Parent:   w.win,
		Title:    locales.RemoteUploadDialogTitle(remoteDir),
		Multiple: true,
	}
	wsGen := w.wsGen
	go func() {
		paths, err := dialogFn(opts)
		w.updateLive(func() {
			if wsGen != w.wsGen || w.ws == nil || !w.ws.IsRemote() {
				return
			}
			if err != nil {
				msg := locales.RemoteUploadFailed(remoteDir, err.Error())
				w.logf(outputRemote, true, msg)
				w.toast(msg)
				return
			}
			if len(paths) == 0 {
				return
			}
			w.uploadDroppedLocalPaths(paths, remoteDir)
		})
	}()
}

// uploadDroppedLocalPaths separates dropped local paths into files vs folders,
// reports any skipped folders explicitly, and uploads regular files to remoteDir.
func (w *Workbench) uploadDroppedLocalPaths(paths []string, remoteDir string) {
	if w.shutDown || w.ws == nil || !w.ws.IsRemote() || len(paths) == 0 {
		return
	}
	cloned := slices.Clone(paths)
	wsGen := w.wsGen
	go func() {
		dirs, files := fsutil.SplitDirs(cloned)
		w.updateLive(func() {
			if wsGen != w.wsGen || w.ws == nil || !w.ws.IsRemote() {
				return
			}
			if len(dirs) > 0 {
				msg := locales.RemoteUploadSkippedDirs(len(dirs))
				w.logf(outputRemote, true, msg)
				if len(files) == 0 {
					w.toast(msg)
				}
			}
			if len(files) > 0 {
				w.uploadLocalFilesToRemoteDir(files, remoteDir)
			}
		})
	}()
}

// errUploadTooLarge is the failure of a file over remoteTransferMaxBytes.
var errUploadTooLarge = errors.New("file exceeds the upload size limit")

// uploadLocalFilesToRemoteDir uploads local files into remoteDir through the
// workspace, asking first about names taken there, and reports explicit
// size/I/O errors via toast and outputRemote without silent fallback.
func (w *Workbench) uploadLocalFilesToRemoteDir(localPaths []string, remoteDir string) {
	if w.shutDown || w.ws == nil || !w.ws.IsRemote() || len(localPaths) == 0 {
		return
	}
	ws := w.ws
	wsGen := w.wsGen
	posix := fsutil.POSIXStyle()
	if remoteDir == "" {
		remoteDir = ws.Root()
	} else {
		remoteDir = posix.Clean(remoteDir)
	}
	ctx := w.workspaceOpContext()
	paths := slices.Clone(localPaths)
	maxBytes := remoteTransferMaxBytes
	run := func(plan *workspace.CopyPlan, choices []workspace.ConflictChoice) {
		uploaded, failed := plan.Upload(ctx, choices, func(ctx context.Context, path string) ([]byte, error) {
			data, tooLarge, err := readLocalFileForUpload(ctx, path, maxBytes)
			if err == nil && tooLarge {
				err = errUploadTooLarge
			}
			return data, err
		})
		var errMsgs []string
		for _, f := range failed {
			base := filepath.Base(f.Source)
			if errors.Is(f.Err, errUploadTooLarge) {
				errMsgs = append(errMsgs, locales.RemoteUploadTooLarge(base, formatTransferSizeLimit(maxBytes)))
			} else {
				errMsgs = append(errMsgs, locales.RemoteUploadFailed(base, uploadErrorText(f.Err)))
			}
		}
		w.updateLive(func() { w.uploadFinished(ws, wsGen, remoteDir, uploaded, errMsgs) })
	}

	go func() {
		plan, err := ws.PlanUpload(ctx, paths, remoteDir)
		if err == nil && len(plan.Conflicts) == 0 {
			run(plan, nil)
			return
		}
		w.updateLive(func() {
			if wsGen != w.wsGen || w.ws != ws {
				return
			}
			if err != nil {
				msg := locales.RemoteUploadFailed(uploadNames(paths), uploadErrorText(err))
				w.logf(outputRemote, true, msg)
				w.toast(msg)
				return
			}
			w.askCopyConflicts(plan, remoteDir, func(choices []workspace.ConflictChoice) {
				go run(plan, choices)
			})
		})
	}()
}

func uploadNames(paths []string) string {
	names := make([]string, len(paths))
	for i, path := range paths {
		names[i] = filepath.Base(path)
	}
	return strings.Join(names, ", ")
}

func uploadErrorText(err error) string {
	if errors.Is(err, workspace.ErrTargetChanged) || errors.Is(err, workspace.ErrReplaceBlocked) {
		return opError(err)
	}
	return remoteSSHErrorText(err)
}

// uploadFinished shows how an upload into remoteDir of ws went.
func (w *Workbench) uploadFinished(ws *workspace.Workspace, wsGen uint64, remoteDir string, uploadedPaths, errMsgs []string) {
	for _, msg := range errMsgs {
		w.logf(outputRemote, true, msg)
	}
	uploaded := len(uploadedPaths)
	if uploaded > 0 {
		successMsg := locales.RemoteUploadSuccess(uploaded, remoteDir)
		w.logf(outputRemote, false, successMsg)
		if wsGen == w.wsGen && w.ws == ws {
			w.listDir(remoteDir)
			if !fsutil.POSIXStyle().Equal(remoteDir, ws.Root()) {
				w.tree.state.Open.Add(remoteDir)
			}
			w.tree.revealRow(uploadedPaths[uploaded-1], nil)
			for _, target := range uploadedPaths {
				if t := w.tabForPath(target); t != nil {
					w.check(t)
				}
			}
		}
	}
	if len(errMsgs) > 0 {
		w.toast(errMsgs[0])
	} else if uploaded > 0 {
		w.toast(locales.RemoteUploadSuccess(uploaded, remoteDir))
	}
}

func readLocalFileForUpload(ctx context.Context, localPath string, maxBytes int64) ([]byte, bool, error) {
	abs, err := fsutil.Abs(localPath)
	if err != nil {
		return nil, false, err
	}
	localWS, err := workspace.Open(filepath.Dir(abs), workspace.Options{})
	if err != nil {
		return nil, false, err
	}
	defer localWS.Close()
	res, err := localWS.ReadFile(ctx, abs, workspace.ReadFileOptions{MaxSize: maxBytes})
	if err != nil {
		return nil, false, err
	}
	if res.TooLarge {
		return nil, true, nil
	}
	return res.Data, false, nil
}

// downloadRemoteFile reads remotePath via w.ws.ReadFile, prompts for a local
// save path via mygo.Dialog.Save, and writes the file atomically via fsutil.WriteFileAtomic.
func (w *Workbench) downloadRemoteFile(remotePath string) {
	if w.shutDown || w.ws == nil || !w.ws.IsRemote() || remotePath == "" {
		return
	}
	saveFn := w.remote.pickDownloadSaveFn
	if saveFn == nil {
		if w.win == nil {
			return
		}
		saveFn = mygo.Dialog.Save
	}
	posix := fsutil.POSIXStyle()
	cleanRemote := posix.Clean(remotePath)
	base := posix.Base(cleanRemote)
	ws := w.ws
	maxBytes := remoteTransferMaxBytes
	ctx := w.wsCtx
	if ctx == nil {
		ctx = w.ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	defaultPath := base
	if w.opts.HomeDir != "" {
		defaultPath = filepath.Join(w.opts.HomeDir, base)
	}
	opts := mygo.SaveDialogOptions{
		Parent:      w.win,
		Title:       locales.RemoteDownloadDialogTitle(base),
		DefaultPath: defaultPath,
	}

	go func() {
		savePath, err := saveFn(opts)
		if err != nil {
			w.updateLive(func() {
				msg := locales.RemoteDownloadFailed(base, err.Error())
				w.logf(outputRemote, true, msg)
				w.toast(msg)
			})
			return
		}
		if savePath == "" {
			return
		}
		res, err := ws.ReadFile(ctx, cleanRemote, workspace.ReadFileOptions{MaxSize: maxBytes})
		if err != nil {
			w.updateLive(func() {
				msg := locales.RemoteDownloadFailed(base, remoteSSHErrorText(err))
				w.logf(outputRemote, true, msg)
				w.toast(msg)
			})
			return
		}
		if res.TooLarge {
			w.updateLive(func() {
				msg := locales.RemoteDownloadFailed(base, locales.RemoteUploadTooLarge(base, formatTransferSizeLimit(maxBytes)))
				w.logf(outputRemote, true, msg)
				w.toast(msg)
			})
			return
		}
		if err := fsutil.WriteFileAtomic(savePath, res.Data, 0o644); err != nil {
			w.updateLive(func() {
				msg := locales.RemoteDownloadFailed(base, err.Error())
				w.logf(outputRemote, true, msg)
				w.toast(msg)
			})
			return
		}
		w.updateLive(func() {
			msg := locales.RemoteDownloadSuccess(base, savePath)
			w.logf(outputRemote, false, msg)
			w.toast(msg)
		})
	}()
}
