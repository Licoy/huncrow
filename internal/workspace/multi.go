package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// MultiOptions configures opening a multi-root (or .code-workspace) workspace.
type MultiOptions struct {
	// ID overrides the canonical workspace identifier when non-empty.
	ID string
	// WorkspaceFile is the canonical path to the backing .code-workspace file,
	// or empty for an untitled multi-root workspace.
	WorkspaceFile string
	// Folders is the ordered list of workspace folders to open.
	Folders []FolderSpec
	// ForceMulti forces IsMultiRoot() to true even when only one folder is open
	// (for example, a .code-workspace file containing a single folder).
	ForceMulti bool
}

// FolderError records a workspace folder that failed to open.
type FolderError struct {
	Spec FolderSpec
	Err  error
}

type workspaceFolder struct {
	name  string
	root  string
	local *localBackend
}

// OpenMulti initializes a local workspace spanning one or more root folders.
// Valid folders are opened in order and deduplicated by resolved root path.
// Unopenable folders are returned in skipped instead of failing the entire
// workspace unless zero valid folders remain.
func OpenMulti(multi MultiOptions, o Options) (*Workspace, []FolderError, error) {
	if len(multi.Folders) == 0 {
		return nil, nil, errors.New("workspace: multi-root workspace requires at least one folder")
	}

	var opened []workspaceFolder
	var skipped []FolderError
	for _, spec := range multi.Folders {
		local, err := openLocalBackend(spec.Path, o)
		if err != nil {
			skipped = append(skipped, FolderError{Spec: spec, Err: err})
			continue
		}
		if slices.ContainsFunc(opened, func(f workspaceFolder) bool {
			return fsutil.EqualPath(f.root, local.root)
		}) {
			_ = local.Close()
			continue
		}
		name := strings.TrimSpace(spec.Name)
		if name == "" {
			name = filepath.Base(local.root)
		}
		opened = append(opened, workspaceFolder{
			name:  name,
			root:  local.root,
			local: local,
		})
	}
	if len(opened) == 0 {
		errs := make([]error, 0, len(skipped))
		for _, s := range skipped {
			errs = append(errs, fmt.Errorf("%s: %w", s.Spec.Path, s.Err))
		}
		return nil, skipped, errors.Join(errs...)
	}

	wsFile := strings.TrimSpace(multi.WorkspaceFile)
	if wsFile != "" {
		if abs, err := fsutil.Abs(wsFile); err == nil {
			wsFile = abs
		}
		if resolved, err := filepath.EvalSymlinks(wsFile); err == nil {
			wsFile = resolved
		}
	}

	isMulti := multi.ForceMulti || wsFile != "" || len(opened) > 1
	id := strings.TrimSpace(multi.ID)
	if id == "" {
		switch {
		case wsFile != "":
			id = wsFile
		case isMulti:
			roots := make([]string, len(opened))
			for i, f := range opened {
				roots[i] = f.root
			}
			id = UntitledID(roots)
		default:
			id = opened[0].root
		}
	}

	primary := opened[0].local
	return &Workspace{
		id:            id,
		root:          primary.root,
		workspaceFile: wsFile,
		multiRoot:     isMulti,
		remote:        false,
		style:         fsutil.LocalStyle(),
		globs:         primary.globs,
		backend:       primary,
		local:         primary,
		folders:       opened,
	}, skipped, nil
}

// IsMultiRoot reports whether w is in multi-root workspace mode (either
// containing multiple folders or backed by a .code-workspace file).
func (w *Workspace) IsMultiRoot() bool {
	return w != nil && w.multiRoot
}

// WorkspaceFile returns the canonical path to the backing .code-workspace file,
// or empty string for single-folder and untitled workspaces.
func (w *Workspace) WorkspaceFile() string {
	if w == nil {
		return ""
	}
	return w.workspaceFile
}

// Folders returns the ordered list of root folders in w.
func (w *Workspace) Folders() []Folder {
	if w == nil {
		return nil
	}
	if len(w.folders) > 0 {
		out := make([]Folder, len(w.folders))
		for i, f := range w.folders {
			out[i] = Folder{Name: f.name, Root: f.root}
		}
		return out
	}
	if w.root == "" {
		return nil
	}
	return []Folder{{Name: w.style.Base(w.root), Root: w.root}}
}

// Roots returns the ordered absolute root paths of w.
func (w *Workspace) Roots() []string {
	if w == nil {
		return nil
	}
	if len(w.folders) > 0 {
		out := make([]string, len(w.folders))
		for i, f := range w.folders {
			out[i] = f.root
		}
		return out
	}
	if w.root == "" {
		return nil
	}
	return []string{w.root}
}

// FolderSpecs returns the current folders as FolderSpecs (preserving custom
// display names).
func (w *Workspace) FolderSpecs() []FolderSpec {
	folders := w.Folders()
	specs := make([]FolderSpec, len(folders))
	for i, f := range folders {
		name := f.Name
		if name == w.style.Base(f.Root) {
			name = ""
		}
		specs[i] = FolderSpec{Path: f.Root, Name: name}
	}
	return specs
}

// DisambiguatedFolderLabels returns a unique short label per folder root in w.
// Folders with unique names keep their Folder.Name; colliding names include
// the parent directory basename (and an index suffix if still identical).
func (w *Workspace) DisambiguatedFolderLabels() map[string]string {
	folders := w.Folders()
	labels := make(map[string]string, len(folders))
	counts := make(map[string]int, len(folders))
	for _, f := range folders {
		counts[f.Name]++
	}
	used := make(map[string]int, len(folders))
	for _, f := range folders {
		label := f.Name
		if counts[f.Name] > 1 {
			parent := w.style.Base(w.style.Dir(f.Root))
			if parent != "" && parent != "." && parent != string(w.style.Separator()) {
				label = fmt.Sprintf("%s (%s)", f.Name, parent)
			}
		}
		used[label]++
		if used[label] > 1 {
			label = fmt.Sprintf("%s (%d)", label, used[label])
		}
		labels[f.Root] = label
	}
	return labels
}

// IsRoot reports whether path equals any root folder of w.
func (w *Workspace) IsRoot(path string) bool {
	if w == nil || path == "" {
		return false
	}
	if len(w.folders) > 0 {
		for _, f := range w.folders {
			if w.style.Equal(f.root, path) {
				return true
			}
		}
		return false
	}
	return w.style.Equal(w.root, path)
}

// FolderFor returns the most specific root folder containing path.
func (w *Workspace) FolderFor(path string) (Folder, bool) {
	if w == nil || path == "" {
		return Folder{}, false
	}
	if w.remote {
		if w.style.IsAbs(path) && w.style.Within(w.root, path) {
			return Folder{Name: w.style.Base(w.root), Root: w.root}, true
		}
		return Folder{}, false
	}
	if !filepath.IsAbs(path) {
		return Folder{}, false
	}
	if f := w.localFolderFor(path); f != nil {
		return Folder{Name: f.name, Root: f.root}, true
	}
	return Folder{}, false
}

// RootFor returns the root path of the folder containing path, or empty string
// if path lies outside all workspace folders.
func (w *Workspace) RootFor(path string) string {
	if f, ok := w.FolderFor(path); ok {
		return f.Root
	}
	return ""
}

// Contains reports whether path lies inside any folder of w.
func (w *Workspace) Contains(path string) bool {
	_, ok := w.FolderFor(path)
	return ok
}

// RelPath resolves path relative to its owning folder in slash-separated form.
func (w *Workspace) RelPath(path string) (Folder, string, bool) {
	f, ok := w.FolderFor(path)
	if !ok {
		return Folder{}, "", false
	}
	rel, err := w.style.Rel(f.Root, path)
	if err != nil || !w.style.IsLocal(rel) {
		// Handle symlinked prefix differences on local workspaces (e.g. /var vs /private/var).
		if !w.remote {
			if lf := w.localFolderFor(path); lf != nil {
				if r, rerr := lf.local.checkedRelative(path); rerr == nil {
					return f, filepath.ToSlash(r), true
				}
			}
		}
		return Folder{}, "", false
	}
	return f, w.style.ToSlash(rel), true
}

// SubWorkspace returns a borrowed single-root Workspace view for root.
// Calling Close on the returned view is a no-op; lifecycle remains owned by w.
func (w *Workspace) SubWorkspace(root string) (*Workspace, bool) {
	if w == nil || root == "" {
		return nil, false
	}
	if w.remote {
		if w.style.Equal(w.root, root) {
			return &Workspace{
				id:       w.id,
				root:     w.root,
				remote:   true,
				style:    w.style,
				globs:    w.globs,
				backend:  w.backend,
				borrowed: true,
			}, true
		}
		return nil, false
	}
	for _, f := range w.folders {
		if fsutil.EqualPath(f.root, root) {
			return &Workspace{
				id:       f.root,
				root:     f.root,
				remote:   false,
				style:    w.style,
				globs:    f.local.globs,
				backend:  f.local,
				local:    f.local,
				folders:  []workspaceFolder{f},
				borrowed: true,
			}, true
		}
	}
	return nil, false
}

// localFolderFor returns the local workspaceFolder owning path.
// Relative paths and ""/". " default to the primary folder for backward
// compatibility. Absolute paths match the deepest (longest root) folder
// lexically first, falling back to symlink-resolved containment checks.
func (w *Workspace) localFolderFor(path string) *workspaceFolder {
	if len(w.folders) == 0 {
		return nil
	}
	if path == "" || path == "." || !filepath.IsAbs(path) {
		return &w.folders[0]
	}
	clean := filepath.Clean(path)
	var best *workspaceFolder
	bestLen := -1
	for i := range w.folders {
		f := &w.folders[i]
		if lexicalWithinLocal(f.root, clean) && len(f.root) > bestLen {
			best = f
			bestLen = len(f.root)
		}
	}
	if best != nil {
		return best
	}
	// Fallback for symlinked parent paths (e.g. /var/folders vs /private/var/folders on macOS).
	for i := range w.folders {
		f := &w.folders[i]
		if _, err := f.local.checkedPath(path); err == nil && len(f.root) > bestLen {
			best = f
			bestLen = len(f.root)
		}
	}
	return best
}

func (w *Workspace) localBackendFor(path string) (*localBackend, error) {
	if len(w.folders) <= 1 {
		if w.local == nil {
			return nil, outsidePath(path)
		}
		return w.local, nil
	}
	f := w.localFolderFor(path)
	if f == nil || f.local == nil {
		return nil, outsidePath(path)
	}
	return f.local, nil
}

func lexicalWithinLocal(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if filepath.IsLocal(rel) {
		return true
	}
	// On case-insensitive platforms (macOS/Windows), filepath.Rel may not fold
	// case; walk ancestors with fsutil.EqualPath.
	for cur := path; ; {
		if fsutil.EqualPath(cur, root) {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

func (w *Workspace) multiTransfer(ctx context.Context, srcs []string, dstDir string, copyFiles bool) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	action := "move"
	if copyFiles {
		action = "copy"
	}
	dstBackend, err := w.localBackendFor(dstDir)
	if err != nil {
		return nil, fmt.Errorf("%s to %q: %w", action, dstDir, err)
	}

	var results []string
	var errs []error
	for _, src := range srcs {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		srcBackend, serr := w.localBackendFor(src)
		if serr != nil {
			errs = append(errs, fmt.Errorf("%s %q: %w", action, src, serr))
			continue
		}
		if srcBackend == dstBackend {
			var moved []string
			var terr error
			if copyFiles {
				moved, terr = dstBackend.Copy(ctx, []string{src}, dstDir)
			} else {
				moved, terr = dstBackend.Move(ctx, []string{src}, dstDir)
			}
			results = append(results, moved...)
			if terr != nil {
				errs = append(errs, terr)
			}
			continue
		}
		destPath, terr := transferAcrossBackends(ctx, srcBackend, dstBackend, src, dstDir, copyFiles)
		if terr != nil {
			errs = append(errs, fmt.Errorf("%s %q: %w", action, src, terr))
			if errors.Is(terr, context.Canceled) || errors.Is(terr, context.DeadlineExceeded) {
				break
			}
			continue
		}
		results = append(results, destPath)
	}
	return results, errors.Join(errs...)
}

// transferAcrossBackends safely copies or moves one entry from srcBackend into
// dstDir in dstBackend using os.Root handles for both roots.
func transferAcrossBackends(ctx context.Context, srcBackend, dstBackend *localBackend, srcPath, dstDir string, copyFiles bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Lock backends in deterministic root order to avoid deadlock if two
	// cross-root operations run concurrently in opposite directions.
	first, second := srcBackend, dstBackend
	if first.root > second.root {
		first, second = second, first
	}
	first.mu.Lock()
	defer first.mu.Unlock()
	if second != first {
		second.mu.Lock()
		defer second.mu.Unlock()
	}

	srcRel, err := srcBackend.checkedRelative(srcPath)
	if err != nil {
		return "", err
	}
	_, resolvedDst, err := dstBackend.checkedPaths(dstDir)
	if err != nil {
		return "", err
	}
	dstRel, err := filepath.Rel(dstBackend.root, resolvedDst)
	if err != nil {
		return "", err
	}

	srcFiles, err := srcBackend.openRoot()
	if err != nil {
		return "", err
	}
	defer srcFiles.Close()
	dstFiles, err := dstBackend.openRoot()
	if err != nil {
		return "", err
	}
	defer dstFiles.Close()

	if err := requireDirectory(dstFiles, dstRel); err != nil {
		return "", err
	}
	info, err := srcFiles.Lstat(srcRel)
	if err != nil {
		return "", err
	}
	// Guard against moving/copying a directory into a nested workspace folder
	// that resides inside srcPath.
	if info.IsDir() {
		srcAbs := filepath.Join(srcBackend.root, srcRel)
		if lexicalWithinLocal(srcAbs, resolvedDst) {
			return "", ErrIntoSelf
		}
	}

	var targetRel string
	if copyFiles {
		targetRel, err = copyWithNameBetween(ctx, srcFiles, dstFiles, srcRel, dstRel, info)
	} else {
		targetRel = filepath.Join(dstRel, filepath.Base(srcRel))
		if err = requireVacant(dstFiles, targetRel); err == nil {
			err = copyEntryBetween(ctx, srcFiles, dstFiles, srcRel, targetRel, info)
		}
	}
	if err != nil {
		return "", err
	}
	if !copyFiles {
		if err := srcFiles.RemoveAll(srcRel); err != nil {
			// Roll back destination if removing source failed.
			return "", errors.Join(err, dstFiles.RemoveAll(targetRel))
		}
	}
	return filepath.Join(dstBackend.root, targetRel), nil
}

func copyWithNameBetween(ctx context.Context, srcFiles, dstFiles *os.Root, source, dst string, info fs.FileInfo) (string, error) {
	name := filepath.Base(source)
	stem, ext := copyNameParts(name, info.IsDir())
	for number := 0; ; number++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		target := filepath.Join(dst, copyName(name, stem, ext, number))
		_, err := dstFiles.Lstat(target)
		switch {
		case err == nil:
			continue
		case errors.Is(err, fs.ErrNotExist):
			return target, copyEntryBetween(ctx, srcFiles, dstFiles, source, target, info)
		default:
			return "", err
		}
	}
}

func copyEntryBetween(ctx context.Context, srcFiles, dstFiles *os.Root, source, target string, info fs.FileInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case info.IsDir():
		if err := dstFiles.Mkdir(target, 0o777); err != nil {
			return existingError(err)
		}
		if err := copyChildrenBetween(ctx, srcFiles, dstFiles, source, target); err != nil {
			return errors.Join(err, dstFiles.RemoveAll(target))
		}
		return nil
	case info.Mode()&fs.ModeSymlink != 0:
		link, err := srcFiles.Readlink(source)
		if err != nil {
			return err
		}
		return existingError(dstFiles.Symlink(link, target))
	case info.Mode().IsRegular():
		return copyRegularBetween(ctx, srcFiles, dstFiles, source, target, info.Mode().Perm())
	default:
		return fmt.Errorf("copy %q: unsupported mode %s", source, info.Mode())
	}
}

func copyChildrenBetween(ctx context.Context, srcFiles, dstFiles *os.Root, source, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := fs.ReadDir(srcFiles.FS(), filepath.ToSlash(source))
	if err != nil {
		return err
	}
	slices.SortStableFunc(entries, func(a, b fs.DirEntry) int {
		return int(a.Type()&fs.ModeSymlink) - int(b.Type()&fs.ModeSymlink)
	})
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		from, to := filepath.Join(source, entry.Name()), filepath.Join(target, entry.Name())
		info, err := srcFiles.Lstat(from)
		if err != nil {
			return err
		}
		if err := copyEntryBetween(ctx, srcFiles, dstFiles, from, to, info); err != nil {
			return err
		}
	}
	return nil
}

func copyRegularBetween(ctx context.Context, srcFiles, dstFiles *os.Root, source, target string, mode fs.FileMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	input, err := srcFiles.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()

	output, err := dstFiles.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return existingError(err)
	}
	_, err = io.Copy(output, copyContextReader{ctx: ctx, r: input})
	if err := errors.Join(err, output.Close()); err != nil {
		return errors.Join(err, dstFiles.Remove(target))
	}
	return nil
}

func (w *Workspace) multiWatch(ctx context.Context, fn func([]Change)) error {
	if fn == nil {
		return errors.New("workspace: Watch requires a callback")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	watchCtx, cancel := context.WithCancel(ctx)
	w.multiWatchMu.Lock()
	if prev := w.multiWatchCancel; prev != nil {
		prev()
	}
	w.multiWatchCancel = cancel
	w.multiWatchMu.Unlock()
	var cbMu sync.Mutex
	serialized := func(changes []Change) {
		cbMu.Lock()
		defer cbMu.Unlock()
		if watchCtx.Err() == nil {
			fn(changes)
		}
	}
	for _, f := range w.folders {
		if err := f.local.Watch(watchCtx, serialized); err != nil {
			cancel()
			w.multiWatchMu.Lock()
			w.multiWatchCancel = nil
			w.multiWatchMu.Unlock()
			return err
		}
	}
	return nil
}

func (w *Workspace) multiWatchDirs(dirs []string) {
	byBackend := make(map[*localBackend][]string, len(w.folders))
	for _, dir := range dirs {
		if f := w.localFolderFor(dir); f != nil {
			byBackend[f.local] = append(byBackend[f.local], dir)
		}
	}
	for _, f := range w.folders {
		f.local.WatchDirs(byBackend[f.local])
	}
}
