package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// checkedPaths validates both the directory entry and its resolved target.
// Keeping the entry lets callers rename, copy, or trash an in-root link itself.
func (w *localBackend) checkedPaths(path string) (entry, target string, err error) {
	absolute, err := w.absolute(path)
	if err != nil {
		return "", "", err
	}
	checkErr := fsutil.CheckWithin(w.root, absolute)
	if errors.Is(checkErr, fsutil.ErrOutside) {
		return "", "", fmt.Errorf("%w: %w", ErrOutsideWorkspace, checkErr)
	}
	if checkErr != nil && !errors.Is(checkErr, fs.ErrNotExist) {
		return "", "", checkErr
	}

	entry, err = resolveEntry(absolute)
	if err != nil {
		return "", "", err
	}
	entry, err = w.inside(entry)
	if err != nil {
		return "", "", err
	}
	target, err = resolveTarget(entry)
	if err != nil {
		return "", "", err
	}
	target, err = w.inside(target)
	if err != nil {
		return "", "", err
	}
	return entry, target, nil
}

func (w *localBackend) checkedPath(path string) (string, error) {
	entry, _, err := w.checkedPaths(path)
	return entry, err
}

func (w *localBackend) checkedRelative(path string) (string, error) {
	entry, err := w.checkedPath(path)
	if err != nil {
		return "", err
	}
	return filepath.Rel(w.root, entry)
}

func (w *localBackend) absolute(path string) (string, error) {
	// Check the original components before any path resolution can remove them.
	if invalidWindowsPath(path) {
		return "", outsidePath(path)
	}
	switch {
	case filepath.IsAbs(path):
		return path, nil
	case path == "":
		return w.root, nil
	case filepath.VolumeName(path) != "" || os.IsPathSeparator(path[0]):
		return "", outsidePath(path)
	default:
		return appendComponent(w.root, path), nil
	}
}

func invalidWindowsPath(path string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	volume := filepath.VolumeName(path)
	// A UNC host and share form the volume. In a device namespace the
	// first component can instead be a DOS device such as \\.\NUL.
	if len(volume) > 4 {
		switch volume[:4] {
		case `\\.\`, `\\?\`, `\??\`:
			name, _, _ := strings.Cut(volume[4:], `\`)
			if isWindowsDeviceName(name) {
				return true
			}
		}
	}
	path = path[len(volume):]
	return strings.ContainsRune(path, ':') || hasWindowsDeviceName(path)
}

func hasWindowsDeviceName(path string) bool {
	for _, component := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if isWindowsDeviceName(component) {
			return true
		}
	}
	return false
}

func isWindowsDeviceName(component string) bool {
	if end := strings.IndexAny(component, ".:"); end >= 0 {
		component = component[:end]
	}
	base := strings.ToUpper(strings.TrimRight(component, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if len(base) < 4 || (base[:3] != "COM" && base[:3] != "LPT") {
		return false
	}
	switch base[3:] {
	case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
		return true
	}
	return false
}

func appendComponent(dir, name string) string {
	if os.IsPathSeparator(dir[len(dir)-1]) {
		return dir + name
	}
	return dir + string(filepath.Separator) + name
}

func outsidePath(path string) error {
	return fmt.Errorf("%w: %w: %q", ErrOutsideWorkspace, fsutil.ErrOutside, path)
}

// inside uses filesystem identity when an ancestor only matches by case.
// EqualPath alone also folds case on case-sensitive macOS and Windows volumes.
func (w *localBackend) inside(path string) (string, error) {
	for current := path; ; current = filepath.Dir(current) {
		if current == w.root {
			return w.rebasePath(current, path)
		}
		if fsutil.EqualPath(current, w.root) {
			info, err := os.Stat(current)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return "", err
			}
			if err == nil && os.SameFile(w.info, info) {
				return w.rebasePath(current, path)
			}
		}
		if filepath.Dir(current) == current {
			return "", outsidePath(path)
		}
	}
}

func (w *localBackend) rebasePath(ancestor, path string) (string, error) {
	rel, err := filepath.Rel(ancestor, path)
	if err != nil {
		return "", err
	}
	if invalidWindowsPath(rel) || !filepath.IsLocal(rel) {
		return "", outsidePath(path)
	}
	return filepath.Join(w.root, rel), nil
}

func resolveEntry(path string) (string, error) {
	parent, name := splitEntry(path)
	if parent == "" || name == "" {
		return resolveExisting(path)
	}
	resolved, err := resolveExisting(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, name), nil
}

func splitEntry(path string) (string, string) {
	end := len(path)
	for end > 0 && os.IsPathSeparator(path[end-1]) {
		end--
	}
	return filepath.Split(path[:end])
}

// resolveExisting retains missing components while still resolving each symlink
// before processing subsequent components such as "..".
func resolveExisting(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	parent, name := splitEntry(path)
	if parent == "" || name == "" {
		return "", err
	}
	resolvedParent, err := resolveExisting(parent)
	if err != nil {
		return "", err
	}
	candidate := filepath.Join(resolvedParent, name)
	for range 8 {
		resolved, err = filepath.EvalSymlinks(candidate)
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
			// Verify the link is genuinely dangling rather than concurrently
			// created between EvalSymlinks and Lstat.
			resolved, err = filepath.EvalSymlinks(candidate)
			if !errors.Is(err, fs.ErrNotExist) {
				return resolved, err
			}
			return "", err
		}
	}
	return filepath.EvalSymlinks(candidate)
}

func resolveTarget(entry string) (string, error) {
	seen := make(map[string]struct{})
	for {
		target, err := resolveExisting(entry)
		if !errors.Is(err, fs.ErrNotExist) {
			return target, err
		}
		if _, repeated := seen[entry]; repeated {
			return "", err
		}
		seen[entry] = struct{}{}
		link, err := os.Readlink(entry)
		if err != nil {
			return "", err
		}
		parent := filepath.Dir(entry)
		switch {
		case filepath.IsAbs(link):
			entry = link
		case link != "" && os.IsPathSeparator(link[0]):
			entry = filepath.VolumeName(parent) + link
		default:
			entry = appendComponent(parent, link)
		}
		entry, err = resolveEntry(entry)
		if err != nil {
			return "", err
		}
	}
}
