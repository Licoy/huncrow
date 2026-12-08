package app

import (
	"path/filepath"
	"slices"

	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

type cliFolder struct {
	path  string
	files []cli.Target
}

func canonicalFolder(path string) string {
	if workspace.IsUntitledID(path) {
		return path
	}
	if target, ok := remoteuri.Parse(path); ok {
		return target.URI()
	}
	path = filepath.Clean(path)
	if absolute, err := fsutil.Abs(path); err == nil {
		path = absolute
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

func (w *Workbench) hasFolder(path string) bool {
	return sameFolder(w.openingRoot, path) || w.ws != nil && sameFolder(w.ws.ID(), path)
}

func (w *Workbench) hasWorkspace() bool { return w.openingRoot != "" || w.ws != nil }

// workspaceRoot returns the root of the folder the window is opening, or else
// of its open folder, empty without one.
func (w *Workbench) workspaceRoot() string {
	if w.openingRoot != "" {
		return w.openingRoot
	}
	if w.ws != nil {
		return w.ws.ID()
	}
	return ""
}

func sameFolder(root, path string) bool {
	if root == "" || path == "" {
		return false
	}
	if workspace.IsUntitledID(root) || workspace.IsUntitledID(path) {
		return root == path
	}
	if remoteuri.IsSSH(root) || remoteuri.IsSSH(path) {
		return remoteuri.Equal(root, path)
	}
	return fsutil.EqualPath(root, path)
}

func (w *Workbench) openFolderWithFiles(dir string, files []cli.Target, switchWorkspace bool) {
	switch {
	case sameFolder(w.openingRoot, dir):
		w.folderFiles = append(w.folderFiles, files...)
	case len(files) == 0 && w.ws != nil && sameFolder(w.ws.ID(), dir):
		return
	case w.openingWorkspace:
		w.folderQueue = append(w.folderQueue, cliFolder{path: dir, files: slices.Clone(files)})
	case w.ws != nil && sameFolder(w.ws.ID(), dir):
		if len(files) > 0 {
			w.openingRoot, w.openingWorkspace = dir, true
			w.folderFiles = slices.Clone(files)
			w.finishFolderRequest(true)
		}
	case w.pendingClose() != nil || w.shutDown:
		w.toast(locales.CliFolderBusy(dir))
	default:
		w.folderFiles = slices.Clone(files)
		w.closeStandaloneOnSwitch = switchWorkspace
		w.loadFolder(dir)
	}
}

func (w *Workbench) finishFolderRequest(opened bool) {
	if opened && len(w.folderFiles) > 0 {
		files, load := w.folderFiles, w.folderLoad
		w.folderFiles = nil
		w.openCLIFilesAfter(files, func() {
			if load == w.folderLoad {
				w.finishFolderRequest(true)
			}
		})
		return
	}
	w.openingWorkspace = false
	w.openingRoot, w.folderFiles, w.closeStandaloneOnSwitch = "", nil, false
	if !w.shutDown {
		w.openNextCLIFolder()
	}
}

func (w *Workbench) openNextCLIFolder() {
	if w.openingWorkspace || len(w.folderQueue) == 0 {
		return
	}
	req := w.folderQueue[0]
	w.folderQueue = slices.Delete(w.folderQueue, 0, 1)
	if w.host != nil && w.host.folderOpenElsewhere(w, req.path) {
		w.toast(locales.WorkspaceDraftsInUse(req.path))
		w.openNextCLIFolder()
		return
	}
	w.openFolderWithFiles(req.path, req.files, true)
}

func (w *Workbench) openCLIFiles(files []cli.Target) { w.openCLIFilesAfter(files, nil) }

func (w *Workbench) openCLIFilesAfter(files []cli.Target, done func()) {
	if len(files) == 0 || w.ws == nil {
		w.showCLIFiles(files, nil, w.wsGen, done)
		return
	}
	wsID, roots, gen := w.ws.ID(), w.ws.Roots(), w.wsGen
	go func() {
		inside := make(map[string]string)
		for _, file := range files {
			if path := cliWorkspacePathInRoots(wsID, roots, file.Path); path != "" {
				inside[file.Path] = path
			}
		}
		w.updateLive(func() {
			if gen != w.wsGen {
				if done != nil {
					done()
				}
				return
			}
			w.showCLIFiles(files, inside, gen, done)
		})
	}()
}

func cliWorkspacePathInRoots(wsID string, roots []string, path string) string {
	if remoteuri.IsSSH(wsID) {
		return cliWorkspacePath(wsID, path)
	}
	bestRoot := ""
	bestPath := ""
	for _, root := range roots {
		if matched := cliWorkspacePath(root, path); matched != "" && len(root) > len(bestRoot) {
			bestRoot = root
			bestPath = matched
		}
	}
	return bestPath
}

func cliWorkspacePath(root, path string) string {
	if rootTarget, ok := remoteuri.Parse(root); ok {
		fileTarget, ok := remoteuri.Parse(path)
		if !ok || !sameRemoteAuthority(rootTarget.Authority, fileTarget.Authority) {
			return ""
		}
		if fsutil.POSIXStyle().Within(rootTarget.Path, fileTarget.Path) {
			return fileTarget.Path
		}
		return ""
	}
	if remoteuri.IsSSH(path) {
		return ""
	}
	path = filepath.Join(canonicalFolder(filepath.Dir(path)), filepath.Base(path))
	if within, err := fsutil.Within(root, path); err != nil || !within {
		return ""
	}
	if pathInRoot := rebaseCLIPath(root, path); pathInRoot != "" {
		return pathInRoot
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	return rebaseCLIPath(root, path)
}

func rebaseCLIPath(root, path string) string {
	for parent := filepath.Dir(path); ; {
		if fsutil.EqualPath(root, parent) {
			rel, _ := filepath.Rel(parent, path)
			return filepath.Join(root, rel)
		}
		next := filepath.Dir(parent)
		if next == parent {
			return ""
		}
		parent = next
	}
}

func (w *Workbench) showCLIFiles(files []cli.Target, inside map[string]string, gen uint64, done func()) {
	needsStandalone := false
	for _, file := range files {
		if inside[file.Path] == "" && !remoteuri.IsSSH(file.Path) {
			needsStandalone = true
			break
		}
	}
	if needsStandalone && !w.ensureStandaloneDrafts(func() {
		if gen == w.wsGen {
			w.insertCLIFiles(files, inside, true, done)
		} else if done != nil {
			done()
		}
	}, func() {
		if gen != w.wsGen {
			inside = nil
		}
		w.insertCLIFiles(files, inside, false, done)
	}) {
		return
	}
	w.insertCLIFiles(files, inside, true, done)
}

func (w *Workbench) insertCLIFiles(files []cli.Target, inside map[string]string, standalone bool, done func()) {
	for _, file := range files {
		if path := inside[file.Path]; path != "" {
			positionCLI(w.openFile(path, false), file)
			continue
		}
		if target, ok := remoteuri.Parse(file.Path); ok {
			if w.ws != nil && w.ws.IsRemote() && w.hasRemoteAuthority(target.Authority) {
				positionCLI(w.openRemoteExternalFile(target.Path, false), file)
			}
			continue
		}
		if standalone {
			positionCLI(w.openStandaloneFile(file.Path, false), file)
		}
	}
	if done != nil {
		done()
	}
}

func positionCLI(t *docTab, file cli.Target) {
	if t == nil || file.Line == 0 {
		return
	}
	if t.mdMode == mdModePreview {
		t.mdMode = mdModeEdit
	}
	if t.st != nil {
		t.st.GoTo(caretAtLine(t.st, file.Line, file.Column))
	} else {
		t.goRange, t.goTo = nil, nil
		t.cliLocation = [2]int{file.Line, file.Column}
	}
}

func (w *Workbench) showMissingPaths(paths []string) {
	for _, path := range paths {
		w.toast(locales.CliPathMissing(path))
	}
}

func (w *Workbench) showSkippedFolders(paths []string) {
	for _, path := range paths {
		w.toast(locales.CliFolderSkipped(path))
	}
}
