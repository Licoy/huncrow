package gitx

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

// ErrOutsideRepo indicates that a path is outside the repository or invalid for conversion.
var ErrOutsideRepo = errors.New("gitx: path is outside the repository")

// Rel converts an absolute path to a slash path relative to the working-tree root.
// It resolves symlinks up to the nearest existing ancestor and retains missing
// components. The working-tree root is represented by ".".
func (r *Repo) Rel(path string) (string, error) {
	if r.IsRemote() {
		style := fsutil.POSIXStyle()
		if !style.IsAbs(path) || strings.ContainsAny(path, "\\\x00") {
			return "", outsideRepo(path)
		}
		root := style.Clean(r.root)
		cleaned := style.Clean(path)
		if !style.Within(root, cleaned) {
			return "", outsideRepo(path)
		}
		rel, err := style.Rel(root, cleaned)
		if err != nil {
			return "", outsideRepo(path)
		}
		return rel, nil
	}
	if !filepath.IsAbs(path) {
		return "", outsideRepo(path)
	}
	root, err := filepath.EvalSymlinks(r.root)
	if err != nil {
		return "", err
	}
	resolved, err := resolveRepoPath(path)
	if err != nil {
		return "", err
	}
	for ancestor := resolved; ; ancestor = filepath.Dir(ancestor) {
		match, err := sameRepoPath(root, ancestor)
		if err != nil {
			return "", err
		}
		if match {
			rel, err := filepath.Rel(ancestor, resolved)
			return filepath.ToSlash(rel), err
		}
		if filepath.Dir(ancestor) == ancestor {
			return "", outsideRepo(path)
		}
	}
}

// On case-sensitive volumes, case variants can name different directories.
func sameRepoPath(root, path string) (bool, error) {
	if path == root {
		return true, nil
	}
	if !fsutil.EqualPath(root, path) {
		return false, nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rootInfo, err := os.Stat(root)
	return err == nil && os.SameFile(rootInfo, info), err
}

func resolveRepoPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	entry := strings.TrimRight(path, string(filepath.Separator)+"/")
	parent, name := filepath.Split(entry)
	if parent == "" || name == "" {
		return "", err
	}
	parent, err = resolveRepoPath(parent)
	if err != nil {
		return "", err
	}
	candidate := filepath.Join(parent, name)
	lookup := candidate
	if entry != path && !os.IsPathSeparator(candidate[len(candidate)-1]) {
		lookup += string(filepath.Separator)
	}
	// A missing component followed by .. can lead back to an existing entry.
	resolved, err = filepath.EvalSymlinks(lookup)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	if _, statErr := os.Lstat(candidate); errors.Is(statErr, fs.ErrNotExist) {
		return candidate, nil
	} else if statErr != nil {
		return "", statErr
	}
	// A dangling link exists as a directory entry, so keep its resolution error.
	return "", err
}

// Abs joins a repository-relative slash path to the working-tree root using
// lexical validation. It rejects backslashes and drive prefixes on all systems.
func (r *Repo) Abs(rel string) (string, error) {
	if r.IsRemote() {
		style := fsutil.POSIXStyle()
		if !style.IsLocal(rel) || strings.ContainsAny(rel, "\\\x00") ||
			len(rel) > 1 && rel[1] == ':' && strings.Contains("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", rel[:1]) {
			return "", outsideRepo(rel)
		}
		for component := range strings.SplitSeq(rel, "/") {
			if component == ".." || strings.EqualFold(component, ".git") {
				return "", outsideRepo(rel)
			}
		}
		return style.Join(r.root, rel), nil
	}
	if !filepath.IsLocal(rel) || strings.ContainsAny(rel, "\\\x00") ||
		len(rel) > 1 && rel[1] == ':' && strings.Contains("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", rel[:1]) {
		return "", outsideRepo(rel)
	}
	for component := range strings.SplitSeq(rel, "/") {
		if component == ".." || strings.EqualFold(component, ".git") {
			return "", outsideRepo(rel)
		}
		if runtime.GOOS == "windows" && windowsRepoAlias(component) {
			return "", outsideRepo(rel)
		}
	}
	return filepath.Join(r.root, filepath.FromSlash(rel)), nil
}

func windowsRepoAlias(component string) bool {
	name := strings.TrimRight(component, " .")
	return name == "" && component != "" && component != "." ||
		strings.EqualFold(name, ".git") || strings.EqualFold(name, "git~1")
}

func outsideRepo(path string) error {
	return fmt.Errorf("%w: %q", ErrOutsideRepo, path)
}
