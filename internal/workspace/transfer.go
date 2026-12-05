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

	source, err := w.checkedRelative(from)
	if err != nil {
		return err
	}
	target, err := w.checkedRelative(to)
	if err != nil {
		return err
	}
	files, err := w.openRoot()
	if err != nil {
		return err
	}
	defer files.Close()

	info, err := files.Lstat(source)
	if err != nil {
		return err
	}
	if source == target {
		return ErrExists
	}
	if err := checkIntoSelf(files, info, filepath.Dir(target)); err != nil {
		return err
	}
	return w.renameEntry(files, source, target)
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
	_, dir, err := w.checkedPaths(dstDir)
	if err != nil {
		return nil, fmt.Errorf("%s to %q: %w", action, dstDir, err)
	}
	dst, err := filepath.Rel(w.root, dir)
	if err != nil {
		return nil, err
	}
	files, err := w.openRoot()
	if err != nil {
		return nil, err
	}
	defer files.Close()
	if err := requireDirectory(files, dst); err != nil {
		return nil, fmt.Errorf("%s to %q: %w", action, dstDir, err)
	}

	paths := make([]string, 0, len(srcs))
	var errs []error
	for _, path := range srcs {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		result, err := w.transferOne(ctx, files, path, dst, copyFiles)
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

func (w *localBackend) transferOne(ctx context.Context, files *os.Root, path, dst string, copyFiles bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	source, err := w.checkedRelative(path)
	if err != nil {
		return "", err
	}
	info, err := files.Lstat(source)
	if err != nil {
		return "", err
	}
	if err := checkIntoSelf(files, info, dst); err != nil {
		return "", err
	}
	if copyFiles {
		return copyWithName(ctx, files, source, dst, info)
	}
	same, err := sameDirectory(files, filepath.Dir(source), dst)
	if err != nil {
		return "", err
	}
	if same {
		return source, nil
	}
	target := filepath.Join(dst, filepath.Base(source))
	return target, renameVacant(files, source, target)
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
