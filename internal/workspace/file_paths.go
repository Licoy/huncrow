package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// fileRoot resolves a workspace path without following links outside the root.
// The caller closes the returned root. name is the relative resolved target.
func (w *localBackend) fileRoot(path string) (*os.Root, string, error) {
	name, err := w.fileRelative(path)
	if err != nil {
		return nil, "", err
	}
	root, err := w.openRoot()
	if err != nil {
		return nil, "", err
	}
	target, err := w.resolveFile(root, name)
	if err != nil {
		return nil, "", errors.Join(err, root.Close())
	}
	return root, target, nil
}

func (w *localBackend) fileRelative(path string) (string, error) {
	if invalidWindowsPath(path) {
		return "", outsidePath(path)
	}
	if !filepath.IsAbs(path) {
		if filepath.VolumeName(path) != "" || path != "" && os.IsPathSeparator(path[0]) {
			return "", outsidePath(path)
		}
		return path, nil
	}
	path, base := filepath.ToSlash(path), filepath.ToSlash(w.root)
	if path == base {
		return ".", nil
	}
	rel, ok := strings.CutPrefix(path, strings.TrimSuffix(base, "/")+"/")
	if !ok {
		return "", outsidePath(path)
	}
	return filepath.FromSlash(rel), nil
}

func (w *localBackend) resolveFile(root *os.Root, name string) (string, error) {
	var current []string
	rest := filepath.ToSlash(name)
	for links := 0; rest != ""; {
		var part string
		part, rest, _ = strings.Cut(rest, "/")
		switch part {
		case "", ".":
			continue
		case "..":
			if len(current) == 0 {
				return "", outsidePath(name)
			}
			current = current[:len(current)-1]
			continue
		}
		next := filepath.Join(append(current, part)...)
		info, err := root.Lstat(next)
		if err != nil && (!errors.Is(err, fs.ErrNotExist) || rest != "") {
			return "", err
		}
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			if err == nil && !info.IsDir() && rest != "" {
				return "", &fs.PathError{Op: "open", Path: next, Err: syscall.ENOTDIR}
			}
			current = append(current, part)
			continue
		}
		links++
		if links > 40 {
			return "", &fs.PathError{Op: "readlink", Path: name, Err: syscall.ELOOP}
		}
		link, err := root.Readlink(next)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(link) {
			current = current[:0]
			link = w.rootPrefixed(link)
		}
		link, err = w.fileRelative(link)
		if err != nil {
			return "", err
		}
		rest = filepath.ToSlash(link) + "/" + rest
	}
	if len(current) == 0 {
		return ".", nil
	}
	return filepath.Join(current...), nil
}

// rootPrefixed rewrites an absolute link target whose leading components name
// the workspace root by another spelling, such as a Windows junction target
// with a lowercase drive letter, so the rest resolves inside the root.
func (w *localBackend) rootPrefixed(link string) string {
	n := len(w.root)
	if len(link) < n || link[:n] == w.root || !fsutil.EqualPath(link[:n], w.root) ||
		len(link) > n && !os.IsPathSeparator(link[n]) && !os.IsPathSeparator(w.root[n-1]) {
		return link
	}
	info, err := os.Stat(link[:n])
	if err != nil || !os.SameFile(w.info, info) {
		return link
	}
	return w.root + link[n:]
}
