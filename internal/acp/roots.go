package acp

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

type fileRoot struct {
	path     string
	resolved string
}

type fileRoots struct {
	entries []fileRoot
	remote  bool
	style   fsutil.PathStyle
}

func newFileRoots(paths []string) (fileRoots, error) {
	return newFileRootsWithStyle(paths, false, fsutil.LocalStyle())
}

func newFileRootsWithStyle(paths []string, remote bool, style fsutil.PathStyle) (fileRoots, error) {
	if remote {
		entries := make([]fileRoot, 0, len(paths))
		for _, p := range paths {
			if !style.IsAbs(p) || strings.IndexByte(p, 0) >= 0 {
				return fileRoots{}, fmt.Errorf("invalid ACP filesystem root %q", p)
			}
			cleaned := style.Clean(p)
			entries = append(entries, fileRoot{path: cleaned, resolved: cleaned})
		}
		return fileRoots{entries: entries, remote: true, style: style}, nil
	}
	entries := make([]fileRoot, 0, len(paths))
	for _, path := range paths {
		if !absoluteFilePath(path) {
			return fileRoots{}, fmt.Errorf("invalid ACP filesystem root %q", path)
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fileRoots{}, fmt.Errorf("resolve ACP filesystem root %q: %w", path, err)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return fileRoots{}, fmt.Errorf("stat ACP filesystem root %q: %w", path, err)
		}
		if !info.IsDir() {
			return fileRoots{}, fmt.Errorf("ACP filesystem root %q is not a directory", path)
		}
		entries = append(entries, fileRoot{path: filepath.Clean(path), resolved: resolved})
	}
	return fileRoots{entries: entries, style: fsutil.LocalStyle()}, nil
}

func (roots fileRoots) resolve(path string) (string, error) {
	if roots.remote {
		if !roots.style.IsAbs(path) || strings.IndexByte(path, 0) >= 0 {
			return "", errors.New("expected an absolute file path")
		}
		cleaned := roots.style.Clean(path)
		for _, root := range roots.entries {
			if roots.style.Within(root.resolved, cleaned) {
				return cleaned, nil
			}
		}
		return "", errors.New("file path is outside the allowed roots")
	}
	if !absoluteFilePath(path) {
		return "", errors.New("expected an absolute file path")
	}

	cleaned := filepath.Clean(path)
	var resolved string
	for _, root := range roots.entries {
		if !relativeWithin(root.path, cleaned) && !relativeWithin(root.resolved, cleaned) {
			continue
		}
		if resolved == "" {
			var err error
			resolved, err = resolveMissingPath(path)
			if err != nil {
				return "", fmt.Errorf("resolve file path: %w", err)
			}
		}
		// EvalSymlinks normalizes case on Windows. Compare the resolved
		// names exactly so case-sensitive directories can stay distinct.
		prefix := strings.TrimSuffix(root.resolved, string(filepath.Separator)) + string(filepath.Separator)
		if resolved == root.resolved || strings.HasPrefix(resolved, prefix) {
			return resolved, nil
		}
	}
	return "", errors.New("file path is outside the allowed roots")
}

func relativeWithin(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(relative)
}

func absoluteFilePath(path string) bool {
	if !filepath.IsAbs(path) || strings.IndexByte(path, 0) >= 0 {
		return false
	}
	if filepath.Separator == '\\' {
		rest := filepath.ToSlash(path[len(filepath.VolumeName(path)):])
		for _, name := range strings.Split(rest, "/") {
			if name == "" || name == "." || name == ".." {
				continue
			}
			if !filepath.IsLocal(name) || strings.TrimRight(name, " .") != name {
				return false
			}
		}
	}
	return true
}

// resolveMissingPath resolves links before any .. components and retains only
// a genuinely missing suffix. Lstat distinguishes a missing entry from a
// dangling symlink, whose target must not be inferred from its parent.
func resolveMissingPath(path string) (string, error) {
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			for index := len(missing) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, missing[index])
			}
			return resolved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		entry := strings.TrimRight(path, string(filepath.Separator)+"/")
		parent, name := filepath.Split(entry)
		if parent == "" || name == "" || name == "." || name == ".." {
			return "", err
		}
		if _, statErr := os.Lstat(entry); !errors.Is(statErr, fs.ErrNotExist) {
			return "", errors.Join(err, statErr)
		}
		missing = append(missing, name)
		path = parent
	}
}
