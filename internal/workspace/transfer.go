package workspace

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// Rename moves one entry to an unoccupied name.
func (w *localBackend) Rename(ctx context.Context, from, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	source, err := w.entryPlace(from)
	if err != nil {
		return err
	}
	defer source.close()
	target, err := w.entryPlace(to)
	if err != nil {
		return err
	}
	defer target.close()

	info, err := source.root.Lstat(source.name)
	if err != nil {
		return err
	}
	if source.target == target.target {
		return ErrExists
	}
	if source.dir != target.dir {
		if err := checkIntoSelfPath(info, filepath.Dir(target.path())); err != nil {
			return err
		}
		return moveBetween(ctx, source, target.root, target.name, info)
	}
	if err := checkIntoSelf(source.root, info, filepath.Dir(target.name)); err != nil {
		return err
	}
	return w.renameEntry(source.root, source.name, target.name)
}

// moveBetween moves an entry to a vacant name in another directory root by
// copying it and then removing the source.
func moveBetween(ctx context.Context, source place, dst *os.Root, name string, info fs.FileInfo) error {
	if err := requireVacant(dst, name); err != nil {
		return err
	}
	if err := copyEntryBetween(ctx, source.root, dst, source.name, name, info); err != nil {
		return err
	}
	if err := source.root.RemoveAll(source.name); err != nil {
		return errors.Join(err, dst.RemoveAll(name))
	}
	return nil
}

func (w *localBackend) renameEntry(files *os.Root, from, to string) error {
	target, err := files.Lstat(to)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return renameVacant(files, from, to)
	case err != nil:
		return err
	case filepath.Base(from) == filepath.Base(to) || !strings.EqualFold(filepath.Base(from), filepath.Base(to)):
		return ErrExists
	}

	source, err := files.Lstat(from)
	if err != nil {
		return err
	}
	if !os.SameFile(source, target) {
		return ErrExists
	}
	fromParent, toParent := filepath.Dir(from), filepath.Dir(to)
	same, err := sameDirectory(files, fromParent, toParent)
	if err != nil {
		return err
	}
	if !same {
		return ErrExists
	}
	insensitive, err := fsutil.CaseInsensitiveFS(filepath.Join(files.Name(), fromParent))
	if err != nil {
		return err
	}
	if !insensitive {
		return ErrExists
	}
	if distinct, err := hasBothNames(files, from, to); err != nil {
		return err
	} else if distinct {
		return ErrExists
	}
	return stagedRename(files, from, to)
}

func hasBothNames(files *os.Root, from, to string) (bool, error) {
	entries, err := fs.ReadDir(files.FS(), filepath.ToSlash(filepath.Dir(from)))
	if err != nil {
		return false, err
	}
	var found int
	for _, entry := range entries {
		if entry.Name() == filepath.Base(from) || entry.Name() == filepath.Base(to) {
			found++
		}
	}
	return found == 2, nil
}

func sameDirectory(files *os.Root, a, b string) (bool, error) {
	if a == b {
		return true, nil
	}
	left, err := files.Stat(a)
	if err != nil {
		return false, err
	}
	right, err := files.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(left, right), nil
}

func stagedRename(files *os.Root, from, to string) error {
	temp := filepath.Join(filepath.Dir(from), ".workspace-rename-"+rand.Text())
	if err := files.Mkdir(temp, 0o700); err != nil {
		return err
	}

	pending := filepath.Join(temp, "entry")
	if err := renameVacant(files, from, pending); err != nil {
		return errors.Join(err, files.Remove(temp))
	}
	if err := renameVacant(files, pending, to); err != nil {
		if restoreErr := renameVacant(files, pending, from); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("restore %q from %q: %w", from, pending, restoreErr))
		}
		return errors.Join(err, files.Remove(temp))
	}
	return files.Remove(temp)
}

func renameVacant(files *os.Root, from, to string) error {
	source, err := files.OpenFile(filepath.Dir(from), renameDirFlags, 0)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := files.OpenFile(filepath.Dir(to), renameDirFlags, 0)
	if err != nil {
		return err
	}
	defer target.Close()
	// Parent handles come from os.Root; the kernel receives only the leaf names.
	err = renameAtNoReplace(source, filepath.Base(from), target, filepath.Base(to))
	if err == nil {
		return nil
	}
	return existingError(&os.LinkError{Op: "rename", Old: from, New: to, Err: err})
}

func requireVacant(files *os.Root, path string) error {
	_, err := files.Lstat(path)
	switch {
	case err == nil:
		return ErrExists
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return err
	}
}

// Move relocates entries into dstDir. Successful paths retain input order.
func (w *localBackend) Move(ctx context.Context, srcs []string, dstDir string) ([]string, error) {
	return w.transfer(ctx, srcs, dstDir, false)
}

// Copy copies entries into dstDir, adding copy suffixes on name conflicts.
func (w *localBackend) Copy(ctx context.Context, srcs []string, dstDir string) ([]string, error) {
	return w.transfer(ctx, srcs, dstDir, true)
}

// Import copies local entries, by absolute path and possibly outside the
// workspace, into dstDir, adding copy suffixes on name conflicts.
func (w *localBackend) Import(ctx context.Context, srcs []string, dstDir string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	dst, err := w.fileRoot(dstDir)
	if err != nil {
		return nil, fmt.Errorf("import to %q: %w", dstDir, err)
	}
	defer dst.close()
	if err := requireDirectory(dst.root, dst.name); err != nil {
		return nil, fmt.Errorf("import to %q: %w", dstDir, err)
	}

	paths := make([]string, 0, len(srcs))
	var errs []error
	for _, src := range srcs {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		result, err := importOne(ctx, dst, src)
		if err != nil {
			errs = append(errs, fmt.Errorf("import %q: %w", src, err))
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				break
			}
			continue
		}
		paths = append(paths, filepath.Join(w.root, result))
	}
	return paths, errors.Join(errs...)
}

// importOne copies the local entry at src into dst and returns its canonical
// path relative to the workspace root. A link at src is copied as a link.
func importOne(ctx context.Context, dst place, src string) (string, error) {
	files, name, err := openImportSource(src)
	if err != nil {
		return "", err
	}
	defer files.Close()
	info, err := files.Lstat(name)
	if err != nil {
		return "", err
	}
	if err := checkIntoSelfPath(info, dst.path()); err != nil {
		return "", err
	}
	target, err := copyWithNameBetween(ctx, files, dst.root, name, dst.name, info)
	if err != nil {
		return "", err
	}
	return filepath.Join(dst.target, filepath.Base(target)), nil
}

// openImportSource opens the directory holding the local entry at src, an
// absolute path, and returns the entry's name in it.
func openImportSource(src string) (*os.Root, string, error) {
	if !filepath.IsAbs(src) {
		return nil, "", fmt.Errorf("source path must be absolute: %w", fs.ErrInvalid)
	}
	src = filepath.Clean(src)
	parent := filepath.Dir(src)
	if parent == src {
		return nil, "", fmt.Errorf("cannot import a volume root: %w", fs.ErrInvalid)
	}
	files, err := os.OpenRoot(parent)
	return files, filepath.Base(src), err
}

func (w *localBackend) transfer(ctx context.Context, srcs []string, dstDir string, copyFiles bool) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	action := "move"
	if copyFiles {
		action = "copy"
	}
	dst, err := w.fileRoot(dstDir)
	if err != nil {
		return nil, fmt.Errorf("%s to %q: %w", action, dstDir, err)
	}
	defer dst.close()
	if err := requireDirectory(dst.root, dst.name); err != nil {
		return nil, fmt.Errorf("%s to %q: %w", action, dstDir, err)
	}

	paths := make([]string, 0, len(srcs))
	var errs []error
	for _, path := range srcs {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		result, err := w.transferOne(ctx, dst, path, copyFiles)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s %q: %w", action, path, err))
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				break
			}
			continue
		}
		paths = append(paths, filepath.Join(w.root, result))
	}
	return paths, errors.Join(errs...)
}

// transferOne returns the canonical path of the transferred entry.
func (w *localBackend) transferOne(ctx context.Context, dst place, path string, copyFiles bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	source, err := w.entryPlace(path)
	if err != nil {
		return "", err
	}
	defer source.close()
	info, err := source.root.Lstat(source.name)
	if err != nil {
		return "", err
	}
	if source.dir != dst.dir {
		if err := checkIntoSelfPath(info, dst.path()); err != nil {
			return "", err
		}
		if copyFiles {
			name, err := copyWithNameBetween(ctx, source.root, dst.root, source.name, dst.name, info)
			return filepath.Join(dst.target, filepath.Base(name)), err
		}
		name := filepath.Join(dst.name, filepath.Base(source.name))
		return filepath.Join(dst.target, filepath.Base(name)), moveBetween(ctx, source, dst.root, name, info)
	}
	files := source.root
	if err := checkIntoSelf(files, info, dst.name); err != nil {
		return "", err
	}
	if copyFiles {
		name, err := copyWithName(ctx, files, source.name, dst.name, info)
		return filepath.Join(dst.target, filepath.Base(name)), err
	}
	same, err := sameDirectory(files, filepath.Dir(source.name), dst.name)
	if err != nil {
		return "", err
	}
	if same {
		return source.target, nil
	}
	target := filepath.Join(dst.name, filepath.Base(source.name))
	return filepath.Join(dst.target, filepath.Base(target)), renameVacant(files, source.name, target)
}

// checkIntoSelfPath reports ErrIntoSelf when dir, an absolute path, is the
// source directory or lies inside it.
func checkIntoSelfPath(source fs.FileInfo, dir string) error {
	if !source.IsDir() {
		return nil
	}
	for current := dir; ; current = filepath.Dir(current) {
		info, err := os.Stat(current)
		if err != nil {
			return err
		}
		if os.SameFile(source, info) {
			return ErrIntoSelf
		}
		if filepath.Dir(current) == current {
			return nil
		}
	}
}

func checkIntoSelf(files *os.Root, source fs.FileInfo, dst string) error {
	if !source.IsDir() {
		return nil
	}
	for current := dst; ; current = filepath.Dir(current) {
		info, err := files.Stat(current)
		if err != nil {
			return err
		}
		if os.SameFile(source, info) {
			return ErrIntoSelf
		}
		if current == "." {
			return nil
		}
	}
}

func requireDirectory(files *os.Root, path string) error {
	file, err := files.OpenRoot(path)
	if err != nil {
		return err
	}
	return file.Close()
}
