package search

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

// linkedDirs holds the directories outside the listed root that a listing
// follows directory links into. Each resolved directory is listed at most
// once: a link is not followed when its target overlaps the root or a
// directory already followed, which also prevents link loops.
type linkedDirs struct {
	base  string              // Resolved listing root; "" when it cannot be resolved.
	roots map[string]*os.Root // Slash-separated link path → root at its target.
	dirs  []string            // Resolved targets of roots.
}

func newLinkedDirs(files *os.Root) *linkedDirs {
	base, err := filepath.EvalSymlinks(files.Name())
	if err != nil {
		base = ""
	}
	return &linkedDirs{base: base, roots: make(map[string]*os.Root)}
}

// root returns the root holding rel and the name of rel in it.
func (d *linkedDirs) root(files *os.Root, rel string) (*os.Root, string) {
	for dir := rel; dir != "." && dir != "/" && dir != ""; dir = path.Dir(dir) {
		if root, ok := d.roots[dir]; ok {
			name, _ := filepath.Rel(filepath.FromSlash(dir), filepath.FromSlash(rel))
			return root, name
		}
	}
	return files, filepath.FromSlash(rel)
}

// follow opens the directory that the link at rel resolves to, unless it
// overlaps a directory already listed. It reports whether rel can be listed.
func (d *linkedDirs) follow(files *os.Root, rel string) (bool, error) {
	if _, ok := d.roots[rel]; ok {
		return true, nil
	}
	if d.base == "" {
		return false, nil
	}
	root, name := d.root(files, rel)
	resolved, err := filepath.EvalSymlinks(filepath.Join(root.Name(), name))
	if err != nil {
		return false, nil
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return false, nil
	}
	for _, dir := range append([]string{d.base}, d.dirs...) {
		if nested(dir, resolved) || nested(resolved, dir) {
			return false, nil
		}
	}
	linked, err := os.OpenRoot(resolved)
	if missingEntry(err) || errors.Is(err, fs.ErrPermission) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	d.roots[rel] = linked
	d.dirs = append(d.dirs, linked.Name())
	return true, nil
}

func (d *linkedDirs) close() error {
	var errs []error
	for _, root := range d.roots {
		errs = append(errs, root.Close())
	}
	return errors.Join(errs...)
}

// nested reports whether path is dir or lies inside it.
func nested(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}
