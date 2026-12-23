// Package workspace provides file operations scoped to a local or remote workspace directory.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/recovery"
)

var (
	ErrOutsideWorkspace       = errors.New("workspace: path is outside the workspace")
	ErrExists           error = existsError{}
	ErrIntoSelf               = errors.New("workspace: cannot move or copy a directory into itself")
	ErrWatchLimit             = errors.New("workspace: too many entries to watch")
	// ErrTargetChanged indicates that an entry to replace is not the one found
	// when the copy was planned.
	ErrTargetChanged = errors.New("workspace: the entry to replace changed")
	// ErrReplaceBlocked indicates that an entry cannot be replaced, as it holds
	// the source or a workspace folder, or is a remote directory.
	ErrReplaceBlocked = errors.New("workspace: the entry cannot be replaced")
	// ErrOldInTrash indicates that a copy failed after the entry it replaces
	// moved to the trash.
	ErrOldInTrash = errors.New("workspace: the replaced entry is in the trash")
)

type existsError struct{}

func (existsError) Error() string { return "workspace: already exists" }
func (existsError) Unwrap() error { return fs.ErrExist }

// Entry describes a directory entry. For a symbolic link, IsDir describes
// its target and Size and ModTime describe the link itself.
type Entry struct {
	Name      string
	Path      string
	IsDir     bool
	IsSymlink bool
	Outside   bool // The symlink resolves outside the workspace.
	Size      int64
	ModTime   time.Time
}

// Trasher moves a path to the platform's trash.
type Trasher interface {
	Trash(path string) error
}

// Options configures a workspace.
type Options struct {
	Exclude []string
	// WatchExclude holds additional glob patterns ignored only by Watch (not List
	// or file operations), alongside Exclude and built-in watch exclusions.
	WatchExclude []string
	Trasher      Trasher
	Quarantine   recovery.QuarantineFunc
	Watcher      WatchFunc
}

// Workspace represents an open local (single- or multi-root) or remote workspace.
// Its methods are safe for concurrent use.
type Workspace struct {
	id               string
	root             string
	workspaceFile    string
	multiRoot        bool
	borrowed         bool
	remote           bool
	style            fsutil.PathStyle
	globs            []excludeGlob
	backend          Backend
	local            *localBackend // Primary local backend; non-nil only for local workspaces.
	folders          []workspaceFolder
	multiWatchMu     sync.Mutex
	multiWatchCancel context.CancelFunc

	remoteWatch remoteWatchState
}

// Open initializes a local workspace rooted at an existing directory.
func Open(root string, o Options) (*Workspace, error) {
	local, err := openLocalBackend(root, o)
	if err != nil {
		return nil, err
	}
	return &Workspace{
		id:      local.root,
		root:    local.root,
		remote:  false,
		style:   fsutil.LocalStyle(),
		globs:   local.globs,
		backend: local,
		local:   local,
		folders: []workspaceFolder{{
			name:  filepath.Base(local.root),
			root:  local.root,
			local: local,
		}},
	}, nil
}

// OpenRemote initializes a remote workspace backed by backend using the given
// canonical workspace identifier, remote root path, and path style.
func OpenRemote(id, remoteRoot string, style fsutil.PathStyle, backend Backend, o Options) (*Workspace, error) {
	if id == "" {
		return nil, errors.New("workspace: remote workspace requires an id")
	}
	if remoteRoot == "" {
		return nil, errors.New("workspace: remote workspace requires a root path")
	}
	if strings.IndexByte(remoteRoot, 0) >= 0 || !style.IsAbs(remoteRoot) {
		return nil, fmt.Errorf("workspace: remote root %q must be an absolute path", remoteRoot)
	}
	if backend == nil {
		return nil, errors.New("workspace: remote workspace requires a backend")
	}
	globs, err := compileExcludes(o.Exclude)
	if err != nil {
		return nil, err
	}
	if _, err := compileExcludes(o.WatchExclude); err != nil {
		return nil, err
	}
	cleanRoot := style.Clean(remoteRoot)
	return &Workspace{
		id:      id,
		root:    cleanRoot,
		remote:  true,
		style:   style,
		globs:   globs,
		backend: backend,
	}, nil
}

// ID returns the workspace identifier: Root() for local workspaces, or the
// canonical remote identifier (e.g. ssh://<authority>/<path>) for remote ones.
func (w *Workspace) ID() string { return w.id }

// Root returns the resolved absolute workspace root path in the workspace's PathStyle.
func (w *Workspace) Root() string { return w.root }

// IsRemote reports whether w is backed by a remote backend.
func (w *Workspace) IsRemote() bool { return w.remote }

// Style returns the lexical path style used by w.
func (w *Workspace) Style() fsutil.PathStyle { return w.style }

// FileRoot resolves a local workspace path and returns the directory root that
// holds it with the canonical target relative to the workspace root. The root
// is the workspace root unless the path passes through a link to a directory
// outside the workspace, in which case it is that linked directory.
// The caller closes the returned root.
// On remote workspaces, FileRoot returns an error wrapping errors.ErrUnsupported.
func (w *Workspace) FileRoot(path string) (*os.Root, string, error) {
	if w.local == nil {
		return nil, "", fmt.Errorf("workspace: FileRoot is unavailable on remote workspace %q: %w", w.id, errors.ErrUnsupported)
	}
	b, err := w.localBackendFor(path)
	if err != nil {
		return nil, "", err
	}
	p, err := b.fileRoot(path)
	if err != nil {
		return nil, "", err
	}
	return p.root, p.target, nil
}

// List returns the visible entries in a directory, sorted with directories first.
func (w *Workspace) List(dir string) ([]Entry, error) {
	if !w.remote {
		b, err := w.localBackendFor(dir)
		if err != nil {
			return nil, err
		}
		return b.List(context.Background(), dir)
	}
	absDir, relDir, err := w.remoteResolvePath(dir)
	if err != nil {
		return nil, err
	}
	entries, err := w.backend.List(context.Background(), absDir)
	if err != nil {
		return nil, err
	}
	relSlash := w.style.ToSlash(relDir)
	if excludedByGlobs(w.globs, relSlash, true) {
		return []Entry{}, nil
	}
	result := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		childRel := entry.Name
		if relSlash != "." && relSlash != "" {
			childRel = relSlash + "/" + entry.Name
		}
		if excludedByGlobs(w.globs, childRel, entry.IsDir) {
			continue
		}
		if entry.Path == "" {
			entry.Path = w.style.Join(absDir, entry.Name)
		}
		result = append(result, entry)
	}
	slices.SortFunc(result, compareEntries)
	return result, nil
}

// CreateFile creates an empty file and any missing parent directories.
func (w *Workspace) CreateFile(path string) error {
	if !w.remote {
		b, err := w.localBackendFor(path)
		if err != nil {
			return err
		}
		return b.CreateFile(context.Background(), path)
	}
	abs, _, err := w.remoteResolvePath(path)
	if err != nil {
		return err
	}
	return w.backend.CreateFile(context.Background(), abs)
}

// CreateDir creates a directory and any missing parents.
func (w *Workspace) CreateDir(path string) error {
	if !w.remote {
		b, err := w.localBackendFor(path)
		if err != nil {
			return err
		}
		return b.CreateDir(context.Background(), path)
	}
	abs, _, err := w.remoteResolvePath(path)
	if err != nil {
		return err
	}
	return w.backend.CreateDir(context.Background(), abs)
}

// Rename moves one entry to an unoccupied name.
func (w *Workspace) Rename(from, to string) error {
	if !w.remote {
		bFrom, err := w.localBackendFor(from)
		if err != nil {
			return err
		}
		bTo, err := w.localBackendFor(to)
		if err != nil {
			return err
		}
		if bFrom != bTo {
			return outsidePath(to)
		}
		return bFrom.Rename(context.Background(), from, to)
	}
	absFrom, _, err := w.remoteResolvePath(from)
	if err != nil {
		return err
	}
	absTo, _, err := w.remoteResolvePath(to)
	if err != nil {
		return err
	}
	return w.backend.Rename(context.Background(), absFrom, absTo)
}

// Move relocates entries into dstDir. Successful paths retain input order.
func (w *Workspace) Move(srcs []string, dstDir string) ([]string, error) {
	if !w.remote {
		if len(w.folders) > 1 {
			return w.multiTransfer(context.Background(), srcs, dstDir, false)
		}
		return w.backend.Move(context.Background(), srcs, dstDir)
	}
	return w.remoteTransfer(context.Background(), srcs, dstDir, false)
}

// Copy copies entries into dstDir, adding copy suffixes on name conflicts.
func (w *Workspace) Copy(srcs []string, dstDir string) ([]string, error) {
	return w.CopyContext(context.Background(), srcs, dstDir)
}

// CopyContext copies entries into dstDir, respecting ctx cancellation and
// adding copy suffixes on name conflicts.
func (w *Workspace) CopyContext(ctx context.Context, srcs []string, dstDir string) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !w.remote {
		if len(w.folders) > 1 {
			return w.multiTransfer(ctx, srcs, dstDir, true)
		}
		return w.backend.Copy(ctx, srcs, dstDir)
	}
	return w.remoteTransfer(ctx, srcs, dstDir, true)
}

// ImportContext copies entries from anywhere on the local file system, such
// as files copied in the system file manager, into dstDir, adding copy
// suffixes on name conflicts. Sources are absolute local paths and may lie
// inside the workspace too. Successful paths retain input order. Remote
// workspaces return errors.ErrUnsupported.
func (w *Workspace) ImportContext(ctx context.Context, srcs []string, dstDir string) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w.remote {
		return nil, fmt.Errorf("import to %q: %w", dstDir, errors.ErrUnsupported)
	}
	backend, err := w.localBackendFor(dstDir)
	if err != nil {
		return nil, fmt.Errorf("import to %q: %w", dstDir, err)
	}
	return backend.Import(ctx, srcs, dstDir)
}

func (w *Workspace) remoteTransfer(ctx context.Context, srcs []string, dstDir string, copyFiles bool) ([]string, error) {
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
	absDst, _, err := w.remoteResolvePath(dstDir)
	if err != nil {
		return nil, fmt.Errorf("%s to %q: %w", action, dstDir, err)
	}
	valid := make([]string, 0, len(srcs))
	var errs []error
	for _, src := range srcs {
		absSrc, _, serr := w.remoteResolvePath(src)
		if serr != nil {
			errs = append(errs, fmt.Errorf("%s %q: %w", action, src, serr))
			continue
		}
		valid = append(valid, absSrc)
	}
	var moved []string
	if len(valid) > 0 {
		var berr error
		if copyFiles {
			moved, berr = w.backend.Copy(ctx, valid, absDst)
		} else {
			moved, berr = w.backend.Move(ctx, valid, absDst)
		}
		if berr != nil {
			errs = append(errs, berr)
		}
	}
	return moved, errors.Join(errs...)
}

// Trash moves each valid path to trash (or permanently deletes on remote backends).
func (w *Workspace) Trash(paths []string) error {
	if !w.remote {
		if len(w.folders) <= 1 {
			return w.backend.Trash(context.Background(), paths)
		}
		var errs []error
		byBackend := make(map[*localBackend][]string, len(w.folders))
		order := make([]*localBackend, 0, len(w.folders))
		for _, p := range paths {
			b, err := w.localBackendFor(p)
			if err != nil {
				errs = append(errs, fmt.Errorf("trash %q: %w", p, err))
				continue
			}
			if _, seen := byBackend[b]; !seen {
				order = append(order, b)
			}
			byBackend[b] = append(byBackend[b], p)
		}
		for _, b := range order {
			if err := b.Trash(context.Background(), byBackend[b]); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
	valid := make([]string, 0, len(paths))
	var errs []error
	for _, p := range paths {
		abs, _, err := w.remoteResolvePath(p)
		if err != nil {
			errs = append(errs, fmt.Errorf("trash %q: %w", p, err))
			continue
		}
		valid = append(valid, abs)
	}
	if len(valid) > 0 {
		if err := w.backend.Trash(context.Background(), valid); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Readme returns the path of the README file at the workspace root, in any
// case of its name, or "" when it has none.
func (w *Workspace) Readme() string {
	if !w.remote && len(w.folders) > 1 {
		for _, f := range w.folders {
			if p := f.local.Readme(context.Background()); p != "" {
				return p
			}
		}
		return ""
	}
	return w.backend.Readme(context.Background())
}

// ReadFile reads a regular file inside the workspace with size, media, and
// read-only probing performed on the backend.
func (w *Workspace) ReadFile(ctx context.Context, path string, opts ReadFileOptions) (FileReadResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return FileReadResult{}, err
	}
	opts, err := normalizeReadFileOptions(opts)
	if err != nil {
		return FileReadResult{}, err
	}
	if !w.remote {
		b, err := w.localBackendFor(path)
		if err != nil {
			return FileReadResult{}, err
		}
		return b.ReadFile(ctx, path, opts)
	}
	abs, _, err := w.remoteResolvePath(path)
	if err != nil {
		return FileReadResult{}, err
	}
	return w.backend.ReadFile(ctx, abs, opts)
}

// StatFile returns metadata for a file or directory inside the workspace.
func (w *Workspace) StatFile(ctx context.Context, path string) (FileStat, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return FileStat{}, err
	}
	if !w.remote {
		b, err := w.localBackendFor(path)
		if err != nil {
			return FileStat{}, err
		}
		return b.StatFile(ctx, path)
	}
	abs, _, err := w.remoteResolvePath(path)
	if err != nil {
		return FileStat{}, err
	}
	return w.backend.StatFile(ctx, abs)
}

// StatBatch returns metadata for multiple paths in one backend operation.
// Keys in the returned map correspond to the requested input paths.
// Missing or out-of-workspace paths are returned with Exists == false.
func (w *Workspace) StatBatch(ctx context.Context, paths []string) (map[string]FileStat, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !w.remote {
		if len(w.folders) <= 1 {
			return w.backend.StatBatch(ctx, paths)
		}
		result := make(map[string]FileStat, len(paths))
		byBackend := make(map[*localBackend][]string, len(w.folders))
		for _, p := range paths {
			b, err := w.localBackendFor(p)
			if err != nil {
				result[p] = FileStat{Path: p}
				continue
			}
			byBackend[b] = append(byBackend[b], p)
		}
		for b, subset := range byBackend {
			stats, err := b.StatBatch(ctx, subset)
			if err != nil {
				return nil, err
			}
			for k, v := range stats {
				result[k] = v
			}
		}
		return result, nil
	}
	result := make(map[string]FileStat, len(paths))
	if len(paths) == 0 {
		return result, nil
	}
	query := make([]string, 0, len(paths))
	// Map each normalized query path back to all original caller inputs.
	byAbs := make(map[string][]string, len(paths))
	for _, p := range paths {
		abs, _, err := w.remoteResolvePath(p)
		if err != nil {
			result[p] = FileStat{Path: p}
			continue
		}
		if _, seen := byAbs[abs]; !seen {
			query = append(query, abs)
		}
		byAbs[abs] = append(byAbs[abs], p)
	}
	if len(query) == 0 {
		return result, nil
	}
	stats, err := w.backend.StatBatch(ctx, query)
	if err != nil {
		return nil, err
	}
	for abs, originals := range byAbs {
		st := stats[abs]
		for _, orig := range originals {
			if !st.Exists {
				result[orig] = FileStat{Path: orig}
			} else {
				result[orig] = st
			}
		}
	}
	return result, nil
}

// CheckFile compares a workspace file against expect on the backend (computing
// SHA-256 remotely when needed without transferring file contents).
func (w *Workspace) CheckFile(ctx context.Context, path string, expect FileStamp) (FileCheckResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return FileCheckResult{State: FileModified}, err
	}
	if !w.remote {
		b, err := w.localBackendFor(path)
		if err != nil {
			return FileCheckResult{State: FileModified}, err
		}
		return b.CheckFile(ctx, path, expect)
	}
	abs, _, err := w.remoteResolvePath(path)
	if err != nil {
		return FileCheckResult{State: FileModified}, err
	}
	return w.backend.CheckFile(ctx, abs, expect)
}

// WriteFile atomically writes data to a workspace file with conflict and
// permission checks performed on the backend.
func (w *Workspace) WriteFile(ctx context.Context, path string, data []byte, expect *FileStamp, opts WriteFileOptions) (FileStamp, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return FileStamp{}, err
	}
	if !w.remote {
		b, err := w.localBackendFor(path)
		if err != nil {
			return FileStamp{}, err
		}
		return b.WriteFile(ctx, path, data, expect, opts)
	}
	abs, _, err := w.remoteResolvePath(path)
	if err != nil {
		return FileStamp{}, err
	}
	return w.backend.WriteFile(ctx, abs, data, expect, opts)
}

// ReadExternal reads a read-only file outside the workspace root when the
// backend implements ExternalBackend (e.g. remote standard library files).
func (w *Workspace) ReadExternal(ctx context.Context, path string, opts ReadFileOptions) (FileReadResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return FileReadResult{}, err
	}
	ext, ok := w.backend.(ExternalBackend)
	if !ok {
		return FileReadResult{}, fmt.Errorf("workspace: external file access unavailable: %w", errors.ErrUnsupported)
	}
	if path == "" || strings.IndexByte(path, 0) >= 0 || !w.style.IsAbs(path) {
		return FileReadResult{}, fmt.Errorf("workspace: external path %q must be absolute: %w", path, fs.ErrInvalid)
	}
	opts, err := normalizeReadFileOptions(opts)
	if err != nil {
		return FileReadResult{}, err
	}
	res, err := ext.ReadExternal(ctx, w.style.Clean(path), opts)
	if err != nil {
		return FileReadResult{}, err
	}
	res.ReadOnly = true
	res.Target = ""
	return res, nil
}

// StatExternal returns read-only metadata for a file outside the workspace root
// when the backend implements ExternalBackend.
func (w *Workspace) StatExternal(ctx context.Context, path string) (FileStat, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return FileStat{}, err
	}
	ext, ok := w.backend.(ExternalBackend)
	if !ok {
		return FileStat{}, fmt.Errorf("workspace: external file access unavailable: %w", errors.ErrUnsupported)
	}
	if path == "" || strings.IndexByte(path, 0) >= 0 || !w.style.IsAbs(path) {
		return FileStat{}, fmt.Errorf("workspace: external path %q must be absolute: %w", path, fs.ErrInvalid)
	}
	st, err := ext.StatExternal(ctx, w.style.Clean(path))
	if err != nil {
		return FileStat{}, err
	}
	st.ReadOnly = true
	st.Target = ""
	return st, nil
}

// Watch starts a background subscription that delivers batches serially.
// Only one call can be active at a time.
func (w *Workspace) Watch(ctx context.Context, fn func([]Change)) error {
	if !w.remote {
		if len(w.folders) > 1 {
			return w.multiWatch(ctx, fn)
		}
		return w.backend.Watch(ctx, fn)
	}
	return w.remoteWatchStart(ctx, fn)
}

// WatchIgnored reports whether path is excluded from workspace file watching
// (for example, outside the workspace, under node_modules, or matching Exclude
// or WatchExclude globs).
func (w *Workspace) WatchIgnored(path string) bool {
	if path == "" {
		return true
	}
	if w.local != nil {
		b, err := w.localBackendFor(path)
		if err != nil {
			return true
		}
		abs, err := b.absolute(path)
		if err != nil {
			return true
		}
		return b.watchIgnored(abs, false)
	}
	abs, _, err := w.remoteResolvePath(path)
	if err != nil {
		return true
	}
	return w.remoteWatchIgnored(abs, false)
}

// WatchDirs replaces the directory set used when recursive watching degrades.
func (w *Workspace) WatchDirs(dirs []string) {
	if !w.remote {
		if len(w.folders) > 1 {
			w.multiWatchDirs(dirs)
			return
		}
		w.backend.WatchDirs(dirs)
		return
	}
	w.remoteWatchDirs(dirs)
}

// Close stops watching and releases backend resources.
// It can be called from a callback. A callback already in progress may finish
// after Close returns.
func (w *Workspace) Close() error {
	if w.borrowed {
		return nil
	}
	if !w.remote {
		if len(w.folders) > 1 {
			w.multiWatchMu.Lock()
			cancel := w.multiWatchCancel
			w.multiWatchCancel = nil
			w.multiWatchMu.Unlock()
			if cancel != nil {
				cancel()
			}
			var errs []error
			for _, f := range w.folders {
				if err := f.local.Close(); err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(errs...)
		}
		return w.backend.Close()
	}
	return w.remoteClose()
}

func existingError(err error) error {
	if errors.Is(err, fs.ErrExist) {
		return ErrExists
	}
	return err
}
