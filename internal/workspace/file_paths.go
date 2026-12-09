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

// place is a workspace path resolved inside the directory root that holds it.
// A link to a directory outside the workspace continues in a root opened at
// that directory, so access through the link stays confined to it.
type place struct {
	root   *os.Root
	dir    string // Absolute resolved directory of root.
	name   string // Path relative to dir; "." is dir itself.
	target string // Canonical path relative to the workspace root.
	mount  string // Canonical path of the link that opened root; "" for the workspace root.
}

func (p place) close() error { return p.root.Close() }

// path returns the entry's resolved absolute path.
func (p place) path() string { return filepath.Join(p.dir, p.name) }

// mount is the directory root a resolution currently walks.
type mount struct {
	root   *os.Root
	dir    string
	info   fs.FileInfo
	prefix string
}

// fileRoot resolves a workspace path, following links, into the directory
// root that holds it. The caller closes the returned place.
func (w *localBackend) fileRoot(path string) (place, error) {
	name, err := w.fileRelative(path)
	if err != nil {
		return place{}, err
	}
	return w.resolvePlace(name, false)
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

// entryRelative returns an entry path relative to the workspace root. Besides
// paths below the root it accepts aliases of the root, such as /var for
// /private/var on macOS.
func (w *localBackend) entryRelative(path string) (string, error) {
	rel, err := w.fileRelative(path)
	if !errors.Is(err, ErrOutsideWorkspace) || invalidWindowsPath(path) || !filepath.IsAbs(path) {
		return rel, err
	}
	entry, err := resolveEntry(path)
	if err != nil {
		return "", err
	}
	if entry, err = w.inside(entry); err != nil {
		return "", err
	}
	return filepath.Rel(w.root, entry)
}

// entryPlace resolves an entry without following its last component, so the
// entry itself can be created, renamed, moved or trashed. Missing parents are
// allowed. The caller closes the returned place.
func (w *localBackend) entryPlace(path string) (place, error) {
	rel, err := w.entryRelative(path)
	if err != nil {
		return place{}, err
	}
	parent, leaf := splitEntry(rel)
	if leaf == "" || leaf == "." || leaf == ".." {
		return w.resolvePlace(rel, true)
	}
	p, err := w.resolvePlace(parent, true)
	if err != nil {
		return place{}, err
	}
	p.name = filepath.Join(p.name, leaf)
	p.target = filepath.Join(p.target, leaf)
	return p, nil
}

// resolvePlace resolves a path relative to the workspace root. missing allows
// absent components anywhere, for paths about to be created; otherwise only
// the last component may be absent.
func (w *localBackend) resolvePlace(name string, missing bool) (place, error) {
	files, err := w.openRoot()
	if err != nil {
		return place{}, err
	}
	m := &mount{root: files, dir: w.root, info: w.info}
	p, err := w.walk(m, name, missing)
	if err != nil {
		return place{}, errors.Join(err, m.root.Close())
	}
	return p, nil
}

func (w *localBackend) walk(m *mount, name string, missing bool) (place, error) {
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
				return place{}, outsidePath(name)
			}
			current = current[:len(current)-1]
			continue
		}
		next := filepath.Join(append(current, part)...)
		info, err := m.root.Lstat(next)
		if err != nil && (!errors.Is(err, fs.ErrNotExist) || rest != "" && !missing) {
			return place{}, err
		}
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			if err == nil && !info.IsDir() && rest != "" {
				return place{}, &fs.PathError{Op: "open", Path: next, Err: syscall.ENOTDIR}
			}
			current = append(current, part)
			continue
		}
		links++
		if links > 40 {
			return place{}, &fs.PathError{Op: "readlink", Path: name, Err: syscall.ELOOP}
		}
		link, err := m.root.Readlink(next)
		if err != nil {
			return place{}, err
		}
		moved, err := w.follow(m, &current, part, link)
		if err != nil {
			return place{}, err
		}
		if moved {
			continue
		}
		if filepath.IsAbs(link) {
			current = current[:0]
			if link, err = w.mountRelative(m, link); err != nil {
				return place{}, err
			}
		}
		rest = filepath.ToSlash(link) + "/" + rest
	}
	return m.place(current), nil
}

func (m *mount) place(current []string) place {
	name := filepath.Join(current...)
	if name == "" {
		name = "."
	}
	return place{root: m.root, dir: m.dir, name: name, target: filepath.Join(m.prefix, name), mount: m.prefix}
}

// follow moves a walk to where a link resolves when that is outside the
// directory being walked: back into the workspace, or into a root opened at
// the directory the link targets. A link to a file outside is refused. A
// relative link within the walked directory is left to the confined walk, as
// is a link that does not resolve.
func (w *localBackend) follow(m *mount, current *[]string, part, link string) (bool, error) {
	entry := filepath.Join(append([]string{m.dir}, append(*current, part)...)...)
	resolved, err := filepath.EvalSymlinks(entry)
	if err != nil {
		return false, nil
	}
	if rel, ok := within(m.dir, m.info, resolved); ok {
		if !filepath.IsAbs(link) {
			return false, nil
		}
		*current = splitRelative(rel)
		return true, nil
	}
	if m.prefix != "" {
		if rel, ok := within(w.root, w.info, resolved); ok {
			files, err := w.openRoot()
			if err != nil {
				return false, err
			}
			m.swap(mount{root: files, dir: w.root, info: w.info})
			*current = splitRelative(rel)
			return true, nil
		}
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, outsidePath(entry)
	}
	files, err := openMount(resolved, info)
	if err != nil {
		return false, err
	}
	prefix := filepath.Join(m.prefix, filepath.Join(append(*current, part)...))
	m.swap(mount{root: files, dir: resolved, info: info, prefix: prefix})
	*current = (*current)[:0]
	return true, nil
}

func (m *mount) swap(next mount) {
	_ = m.root.Close()
	*m = next
}

func openMount(dir string, want fs.FileInfo) (*os.Root, error) {
	files, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	info, err := files.Stat(".")
	if err == nil && !os.SameFile(want, info) {
		err = outsidePath(dir)
	}
	if err != nil {
		return nil, errors.Join(err, files.Close())
	}
	return files, nil
}

// mountRelative converts an absolute target of a dangling link to a path
// relative to the walked directory, which must contain it.
func (w *localBackend) mountRelative(m *mount, link string) (string, error) {
	if m.prefix == "" {
		return w.fileRelative(w.rootPrefixed(link))
	}
	if rel, ok := within(m.dir, m.info, link); ok {
		return rel, nil
	}
	return "", outsidePath(link)
}

// within returns path relative to dir when path lies in dir. An ancestor that
// matches dir only by case must be the same directory.
func within(dir string, info fs.FileInfo, path string) (string, bool) {
	for current := path; ; current = filepath.Dir(current) {
		if current == dir || fsutil.EqualPath(current, dir) && sameDir(current, info) {
			rel, err := filepath.Rel(current, path)
			if err != nil || invalidWindowsPath(rel) || rel != "." && !filepath.IsLocal(rel) {
				return "", false
			}
			return rel, true
		}
		if filepath.Dir(current) == current {
			return "", false
		}
	}
}

func sameDir(path string, want fs.FileInfo) bool {
	info, err := os.Stat(path)
	return err == nil && os.SameFile(want, info)
}

func splitRelative(rel string) []string {
	if rel == "." || rel == "" {
		return nil
	}
	return strings.Split(rel, string(filepath.Separator))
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
