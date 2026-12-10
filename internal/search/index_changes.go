package search

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"path"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

// Apply updates the snapshot from a workspace notification batch. A change
// that requires relisting, or an incremental read error, marks it dirty.
func (ix *Index) Apply(changes []workspace.Change) {
	if len(changes) == 0 {
		return
	}
	ix.write.Lock()
	defer ix.write.Unlock()
	ix.mu.Lock()
	defer ix.mu.Unlock()

	if ix.remote != nil {
		for _, change := range changes {
			ix.applyRemote(change)
		}
		return
	}

	update := indexUpdate{ix: ix}
	defer update.close()
	for _, change := range changes {
		update.apply(change)
	}
}

func (ix *Index) applyRemote(change workspace.Change) {
	if change.Op == workspace.Degraded {
		ix.dirty = true
		return
	}
	rel := ix.relativePath(change.Path)
	if change.Op == workspace.Hint {
		ix.dirty = true
		return
	}
	old := ix.relativePath(change.OldPath)
	if ix.isRuleFile(rel) || ix.isRuleFile(old) {
		ix.dirty = true
	}
	switch change.Op {
	case workspace.Removed:
		ix.remove(rel, change.IsDir)
	case workspace.Created:
		if rel == "." {
			ix.dirty = true
			return
		}
		if !validListedPathForStyle(rel, ix.style) || ix.list.exclude.matchesPath(rel, change.IsDir) {
			return
		}
		if change.IsDir {
			ix.dirty = true
			return
		}
		if err := addIndexedFile(ix.files, rel, ix.max); errors.Is(err, errIndexFull) {
			ix.truncated = true
		}
	case workspace.Renamed:
		if change.IsDir {
			ix.renameRemoteDir(old, rel)
			return
		}
		ix.remove(old, false)
		if rel == "." {
			ix.dirty = true
			return
		}
		if !validListedPathForStyle(rel, ix.style) || ix.list.exclude.matchesPath(rel, false) {
			return
		}
		if err := addIndexedFile(ix.files, rel, ix.max); errors.Is(err, errIndexFull) {
			ix.truncated = true
		}
	}
}

func (ix *Index) renameRemoteDir(old, rel string) {
	if old == "." || rel == "." {
		ix.dirty = true
		return
	}
	oldValid := validListedPathForStyle(old, ix.style)
	relValid := validListedPathForStyle(rel, ix.style)
	var moved []string
	if oldValid {
		prefix := old + "/"
		for file := range ix.files {
			if strings.HasPrefix(file, prefix) {
				moved = append(moved, file)
			}
		}
		for _, file := range moved {
			delete(ix.files, file)
		}
		if len(moved) > 0 && ix.truncated {
			ix.dirty = true
		}
	}
	if !relValid || ix.list.exclude.matchesPath(rel, true) {
		return
	}
	if !oldValid || ix.list.exclude.matchesPath(old, true) {
		// Previously unindexed directory moved into a visible location.
		ix.dirty = true
		return
	}
	oldPrefix := old + "/"
	newPrefix := rel + "/"
	for _, file := range moved {
		next := newPrefix + strings.TrimPrefix(file, oldPrefix)
		if !validListedPathForStyle(next, ix.style) || ix.list.exclude.matchesPath(next, false) {
			continue
		}
		if err := addIndexedFile(ix.files, next, ix.max); errors.Is(err, errIndexFull) {
			ix.truncated = true
		}
	}
}

type indexUpdate struct {
	ix      *Index
	listing *fileListing
}

func (u *indexUpdate) apply(change workspace.Change) {
	ix := u.ix
	if change.Op == workspace.Degraded {
		ix.dirty = true
		return
	}
	rel := ix.relativePath(change.Path)
	if change.Op == workspace.Hint {
		u.hint(rel, change.IsDir)
		return
	}
	old := ix.relativePath(change.OldPath)
	if ix.isRuleFile(rel) || ix.isRuleFile(old) {
		ix.dirty = true
	}
	switch change.Op {
	case workspace.Removed:
		ix.remove(rel, change.IsDir)
	case workspace.Renamed, workspace.Created:
		if change.Op == workspace.Renamed {
			ix.remove(old, change.IsDir)
		}
		if err := u.add(rel, change.IsDir); errors.Is(err, errIndexFull) {
			ix.truncated = true
		} else if err != nil {
			ix.dirty = true
		}
	}
}

func (u *indexUpdate) hint(rel string, isDir bool) {
	ix := u.ix
	if !isDir || !validListedPath(rel) {
		ix.dirty = true
		return
	}
	if err := u.open(); err != nil {
		ix.dirty = true
		return
	}
	if exists, err := u.listing.existingDir(rel); err != nil || !exists {
		ix.dirty = true
		return
	}
	if err := u.refreshDirectory(rel); err != nil {
		ix.dirty = true
	}
}

func (u *indexUpdate) refreshDirectory(rel string) error {
	ix := u.ix
	var stale []string
	prefix := rel + "/"
	for file := range ix.files {
		if file == rel || strings.HasPrefix(file, prefix) {
			stale = append(stale, file)
		}
	}
	files := make(map[string]int)
	limit := ix.max - len(ix.files) + len(stale)
	listing := *u.listing
	listing.visit = func(file string) error { return addIndexedFile(files, file, limit) }
	err := listing.walkDir(rel)
	truncated := errors.Is(err, errIndexFull)
	if err != nil && !truncated {
		return err
	}
	for _, file := range stale {
		delete(ix.files, file)
	}
	maps.Copy(ix.files, files)
	if ix.truncated && len(files) < len(stale) {
		// An entry omitted elsewhere may now fit.
		ix.dirty = true
	}
	ix.truncated = ix.truncated || truncated
	return nil
}

func (ix *Index) relativePath(absolute string) string {
	if !ix.style.IsAbs(absolute) || ix.style.Clean(absolute) != absolute {
		return ""
	}
	for _, root := range [...]string{ix.root, ix.resolved} {
		if root != "" {
			if rel, err := ix.style.Rel(root, absolute); err == nil && ix.style.IsLocal(rel) {
				return ix.style.ToSlash(rel)
			}
		}
	}
	return ""
}

func (ix *Index) isRuleFile(rel string) bool {
	if ix.list.useIgnoreFiles {
		switch path.Base(rel) {
		case ".ignore", ".gitignore":
			return true
		}
	}
	if ix.list.git != "" && path.Base(rel) == ".gitignore" {
		return true
	}
	return (ix.list.useIgnoreFiles || ix.list.git != "") &&
		(rel == ".git" || rel == ".git/info/exclude")
}

func (ix *Index) remove(rel string, isDir bool) {
	if rel == "." {
		clear(ix.files)
		ix.dirty = true
		return
	}
	if !validListedPathForStyle(rel, ix.style) {
		return
	}
	delete(ix.files, rel)
	if isDir {
		prefix := rel + "/"
		for file := range ix.files {
			if strings.HasPrefix(file, prefix) {
				delete(ix.files, file)
			}
		}
	}
	// An omitted entry may now fit. Only a refresh can recover it.
	ix.dirty = ix.dirty || ix.truncated
}

func validListedPathForStyle(rel string, style fsutil.PathStyle) bool {
	if !style.IsPOSIX() {
		return validListedPath(rel)
	}
	if rel == "" || rel == "." || path.Clean(rel) != rel || !style.IsLocal(rel) {
		return false
	}
	for component := range strings.SplitSeq(rel, "/") {
		if strings.EqualFold(component, ".git") {
			return false
		}
	}
	return true
}

func (u *indexUpdate) add(rel string, isDir bool) error {
	ix := u.ix
	if rel == "." {
		ix.dirty = true
		return nil
	}
	if !validListedPath(rel) || ix.list.exclude.matchesPath(rel, isDir) {
		return nil
	}
	if err := u.open(); err != nil {
		return err
	}
	if isDir {
		exists, err := u.listing.existingDir(rel)
		if err != nil || !exists {
			return err
		}
		return u.listing.walkDir(rel)
	}
	exists, err := u.listing.existingDir(path.Dir(rel))
	if err != nil || !exists {
		return err
	}
	info, err := u.listing.lstat(rel)
	if missingEntry(err) || errors.Is(err, fs.ErrPermission) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	return u.listing.visitFile(rel)
}

func (u *indexUpdate) open() error {
	if u.listing != nil {
		return nil
	}
	ix := u.ix
	if ix.initErr != nil {
		return ix.initErr
	}
	if ix.resolved == "" {
		root, err := resolveRoot(ix.root)
		if err != nil {
			return err
		}
		ix.resolved = root
	}
	listing, err := openFileListing(context.Background(), ix.resolved, ix.list, false, func(rel string) error {
		return addIndexedFile(ix.files, rel, ix.max)
	})
	if err != nil {
		return err
	}
	u.listing = &listing
	return nil
}

func (u *indexUpdate) close() {
	if u.listing != nil {
		var err error
		u.listing.close(&err)
		if err != nil {
			u.ix.dirty = true
		}
	}
}
