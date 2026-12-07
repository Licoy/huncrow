package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"syscall"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/recovery"
)

// localBackend implements Backend for a directory on the local host filesystem.
// Its methods are safe for concurrent use.
type localBackend struct {
	root       string
	info       fs.FileInfo
	globs      []excludeGlob
	watchGlobs []excludeGlob
	trasher    Trasher
	quarantine recovery.QuarantineFunc
	watcher    WatchFunc

	mu    sync.RWMutex
	watch watchState
}

var _ Backend = (*localBackend)(nil)

func openLocalBackend(root string, o Options) (*localBackend, error) {
	if invalidWindowsPath(root) {
		return nil, outsidePath(root)
	}
	absolute, err := fsutil.Abs(root)
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, err
	}
	if invalidWindowsPath(resolved) {
		return nil, outsidePath(resolved)
	}
	info, err := statWorkspaceRoot(resolved)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &fs.PathError{Op: "open workspace", Path: resolved, Err: syscall.ENOTDIR}
	}
	globs, err := compileExcludes(o.Exclude)
	if err != nil {
		return nil, err
	}
	watchGlobs, err := compileExcludes(o.WatchExclude)
	if err != nil {
		return nil, err
	}
	return &localBackend{
		root:       resolved,
		info:       info,
		globs:      globs,
		watchGlobs: watchGlobs,
		trasher:    o.Trasher,
		quarantine: o.Quarantine,
		watcher:    o.Watcher,
	}, nil
}

func statWorkspaceRoot(path string) (fs.FileInfo, error) {
	if runtime.GOOS != "windows" {
		return os.Stat(path)
	}
	// Windows os.Stat can defer reading the file ID until os.SameFile.
	// Read it from the open handle now so replacing the path cannot change it.
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	return info, errors.Join(err, file.Close())
}

func (b *localBackend) openRoot() (*os.Root, error) {
	files, err := os.OpenRoot(b.root)
	if err != nil {
		return nil, err
	}
	info, err := files.Stat(".")
	if err == nil && !os.SameFile(b.info, info) {
		err = outsidePath(b.root)
	}
	if err != nil {
		return nil, errors.Join(err, files.Close())
	}
	return files, nil
}

func (b *localBackend) List(ctx context.Context, dir string) ([]Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.RLock()
	defer b.mu.RUnlock()

	entryRel, err := b.fileRelative(dir)
	if err != nil {
		return nil, err
	}
	entryRel = filepath.Clean(entryRel)
	files, targetRel, err := b.fileRoot(dir)
	if err != nil {
		return nil, err
	}
	defer files.Close()
	if b.excludedInput(dir, true) || excludedByGlobs(b.globs, filepath.ToSlash(entryRel), true) || excludedByGlobs(b.globs, filepath.ToSlash(targetRel), true) {
		if err := requireDirectory(files, targetRel); err != nil {
			return nil, err
		}
		return []Entry{}, nil
	}
	return b.listEntries(files, entryRel, targetRel)
}

func (b *localBackend) listEntries(files *os.Root, entryRel, targetRel string) ([]Entry, error) {
	entries, err := fs.ReadDir(files.FS(), filepath.ToSlash(targetRel))
	if err != nil {
		return nil, err
	}
	result := make([]Entry, 0, len(entries))
	for _, child := range entries {
		name := child.Name()
		if b.excludedChild(entryRel, targetRel, name, child.IsDir()) {
			continue
		}
		entry, err := b.listEntry(files, entryRel, targetRel, name)
		if err != nil {
			return nil, err
		}
		if !entry.IsSymlink || !entry.IsDir || !b.excludedChild(entryRel, targetRel, name, true) {
			result = append(result, entry)
		}
	}
	slices.SortFunc(result, compareEntries)
	return result, nil
}

func (b *localBackend) listEntry(files *os.Root, entryRel, targetRel, name string) (Entry, error) {
	rel := filepath.Join(targetRel, name)
	info, err := files.Lstat(rel)
	if err != nil {
		return Entry{}, err
	}
	entry := Entry{
		Name: name, Path: filepath.Join(b.root, entryRel, name),
		IsDir: info.IsDir(), IsSymlink: info.Mode()&fs.ModeSymlink != 0,
		Size: info.Size(), ModTime: info.ModTime(),
	}
	if entry.IsSymlink {
		target, err := b.resolveFile(files, rel)
		if err == nil {
			var targetInfo fs.FileInfo
			targetInfo, err = files.Stat(target)
			if err == nil {
				entry.IsDir = targetInfo.IsDir()
			}
		}
		switch {
		case err == nil:
		case errors.Is(err, ErrOutsideWorkspace):
			entry.Outside = true
		case !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR):
			return Entry{}, err
		}
	}
	return entry, nil
}

func (b *localBackend) CreateFile(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	rel, err := b.checkedRelative(path)
	if err != nil {
		return err
	}
	files, err := b.openRoot()
	if err != nil {
		return err
	}
	defer files.Close()
	if err := files.MkdirAll(filepath.Dir(rel), 0o777); err != nil {
		return err
	}
	if err := requireVacant(files, rel); err != nil {
		return err
	}

	file, err := files.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return existingError(err)
	}
	return file.Close()
}

func (b *localBackend) CreateDir(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	rel, err := b.checkedRelative(path)
	if err != nil {
		return err
	}
	files, err := b.openRoot()
	if err != nil {
		return err
	}
	defer files.Close()
	if err := files.MkdirAll(filepath.Dir(rel), 0o777); err != nil {
		return err
	}
	if err := requireVacant(files, rel); err != nil {
		return err
	}
	return existingError(files.Mkdir(rel, 0o777))
}

func (b *localBackend) Trash(ctx context.Context, paths []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	var errs []error
	var recoveryDir string
	for _, path := range paths {
		item, err := b.trashOne(path)
		if item.ID != "" {
			recoveryDir = filepath.Dir(filepath.Dir(item.Payload))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("trash %q: %w", path, err))
		}
	}
	if len(errs) > 0 && recoveryDir != "" {
		errs = append(errs, fmt.Errorf("workspace: moved entries are recoverable in %s", recoveryDir))
	}
	return errors.Join(errs...)
}

func (b *localBackend) trashOne(path string) (_ recovery.Item, err error) {
	rel, err := b.checkedRelative(path)
	if err != nil {
		return recovery.Item{}, err
	}
	if b.quarantine == nil && b.trasher == nil {
		return recovery.Item{}, errors.New("workspace: trash is unavailable")
	}
	files, err := b.openRoot()
	if err != nil {
		return recovery.Item{}, err
	}
	info, statErr := files.Lstat(rel)
	if b.quarantine != nil {
		defer func() { err = errors.Join(err, files.Close()) }()
		if statErr != nil {
			return recovery.Item{}, statErr
		}
		return b.quarantine(files, rel, info)
	}
	if err := errors.Join(statErr, files.Close()); err != nil {
		return recovery.Item{}, err
	}
	return recovery.Item{}, b.trasher.Trash(filepath.Join(b.root, rel))
}

func (b *localBackend) Readme(ctx context.Context) string {
	entries, err := b.List(ctx, b.root)
	if err != nil {
		return ""
	}
	return selectReadme(entries, fsutil.LocalStyle())
}
