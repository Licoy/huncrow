package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrOutside indicates that a resolved path lies outside the root directory.
var ErrOutside = errors.New("fsutil: path is outside the root")

// Abs returns the cleaned absolute form of path without resolving symlinks.
func Abs(path string) (string, error) {
	return filepath.Abs(path)
}

// Within reports whether path resolves to root or one of its descendants.
// Missing components are resolved from the nearest existing ancestor. A
// dangling symlink returns its resolution error.
func Within(root, path string) (bool, error) {
	resolvedRoot, err := resolvePath(root)
	if err != nil {
		return false, err
	}
	resolvedPath, err := resolvePath(path)
	if err != nil {
		return false, err
	}

	for current := resolvedPath; ; {
		if EqualPath(resolvedRoot, current) {
			return true, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false, nil
		}
		current = parent
	}
}

// CheckWithin checks the same boundary as Within and wraps ErrOutside for a
// path that resolves outside root.
func CheckWithin(root, path string) error {
	within, err := Within(root, path)
	if err != nil {
		return err
	}
	if !within {
		return fmt.Errorf("%w: path %q, root %q", ErrOutside, path, root)
	}
	return nil
}

// EqualPath compares cleaned paths, ignoring case on macOS and Windows.
func EqualPath(a, b string) bool {
	cleanA, cleanB := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.EqualFold(cleanA, cleanB)
	}
	return cleanA == cleanB
}

// CaseInsensitiveFS reports whether dir resolves a probe file by a different
// case of its name.
func CaseInsensitiveFS(dir string) (_ bool, err error) {
	absolute, err := uncleanAbs(dir)
	if err != nil {
		return false, err
	}
	probe, err := os.CreateTemp(absolute, ".fsutil-case-*")
	if err != nil {
		return false, err
	}
	defer func() {
		if cleanupErr := errors.Join(probe.Close(), os.Remove(probe.Name())); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
	}()

	info, err := probe.Stat()
	if err != nil {
		return false, err
	}
	prefix, name := filepath.Split(probe.Name())
	alternate, err := os.Stat(prefix + strings.ToUpper(name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return os.SameFile(info, alternate), nil
}

func resolvePath(path string) (string, error) {
	absolute, err := uncleanAbs(path)
	if err != nil {
		return "", err
	}
	return resolveExistingAncestor(absolute)
}

func resolveExistingAncestor(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}

	entry := strings.TrimRight(path, string(filepath.Separator)+"/")
	parent, name := filepath.Split(entry)
	if parent == "" || name == "" {
		return "", err
	}
	resolvedParent, err := resolveExistingAncestor(parent)
	if err != nil {
		return "", err
	}
	candidate := filepath.Join(resolvedParent, name)
	lookup := candidate
	if entry != path && !os.IsPathSeparator(candidate[len(candidate)-1]) {
		lookup += string(filepath.Separator)
	}
	// A parent traversal can return to the existing part of the tree, where the
	// next component may be a symlink or a file that cannot act as a directory.
	for range 8 {
		resolved, err = filepath.EvalSymlinks(lookup)
		if !errors.Is(err, fs.ErrNotExist) {
			return resolved, err
		}
		info, statErr := os.Lstat(candidate)
		if errors.Is(statErr, fs.ErrNotExist) {
			return candidate, nil
		}
		if statErr != nil {
			return "", statErr
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			// A dangling link is an existing directory entry with an unresolved target.
			// Re-evaluate once in case the link was created concurrently after EvalSymlinks.
			resolved, err = filepath.EvalSymlinks(lookup)
			if !errors.Is(err, fs.ErrNotExist) {
				return resolved, err
			}
			return "", err
		}
	}
	return filepath.EvalSymlinks(lookup)
}

// Keep the original component order so a symlink followed by .. is resolved
// before traversing back up the directory tree.
func uncleanAbs(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	volume := filepath.VolumeName(path)
	rest := path[len(volume):]
	base := volume + "."
	if len(rest) > 0 && os.IsPathSeparator(rest[0]) {
		base = volume + rest[:1]
		rest = rest[1:]
	}
	absolute, err := filepath.Abs(base)
	if err != nil || rest == "" {
		return absolute, err
	}
	if !os.IsPathSeparator(absolute[len(absolute)-1]) {
		absolute += string(filepath.Separator)
	}
	return absolute + rest, nil
}

// SplitDirs sorts paths, keeping their order, into the directories among
// them and the rest. A path whose kind cannot be read counts as a file, so
// that opening it reports why.
func SplitDirs(paths []string) (dirs, files []string) {
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			dirs = append(dirs, path)
		} else {
			files = append(files, path)
		}
	}
	return dirs, files
}
