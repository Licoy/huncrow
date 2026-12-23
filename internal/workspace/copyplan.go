package workspace

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ConflictChoice is what a copy does about a name its folder already has.
type ConflictChoice uint8

const (
	// ConflictKeepBoth copies under a free name, as Copy does.
	ConflictKeepBoth ConflictChoice = iota
	// ConflictReplace puts the copy in the place of the whole entry there,
	// which moves to the trash first; directories are not merged.
	ConflictReplace
	// ConflictSkip copies nothing.
	ConflictSkip
)

// CopyConflict is an entry to copy whose name the folder already has.
type CopyConflict struct {
	Source, Target           string
	SourceIsDir, TargetIsDir bool
	// Blocked tells that the target cannot be replaced (ErrReplaceBlocked).
	Blocked bool

	info  fs.FileInfo // The local target, as found.
	stamp FileStamp   // The remote target, as found.
}

// CopyFailure is a source that could not be copied.
type CopyFailure struct {
	Source string
	Err    error
}

// CopyPlan is a copy of entries into one folder of a workspace, with the
// names found taken there. It does not change once made.
type CopyPlan struct {
	// Conflicts are in the order of the sources. Of several sources with one
	// name only the first is there: a copy never replaces another of the same
	// plan, so the others get free names.
	Conflicts []CopyConflict

	ws       *Workspace
	srcs     []string
	dir      string
	imported bool
	conflict map[int]int // The conflict of a source, by their indices.
}

// PlanCopy plans copying workspace entries into dstDir (CopyContext). Remote
// workspaces have no way to replace an entry safely, and report no conflicts:
// their copies get free names.
func (w *Workspace) PlanCopy(ctx context.Context, srcs []string, dstDir string) (*CopyPlan, error) {
	return w.planCopy(ctx, &CopyPlan{ws: w, srcs: srcs, dir: dstDir})
}

// PlanImport plans copying entries from anywhere on the local file system
// into dstDir (ImportContext).
func (w *Workspace) PlanImport(ctx context.Context, srcs []string, dstDir string) (*CopyPlan, error) {
	return w.planCopy(ctx, &CopyPlan{ws: w, srcs: srcs, dir: dstDir, imported: true})
}

func (w *Workspace) planCopy(ctx context.Context, p *CopyPlan) (*CopyPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w.remote {
		return p, nil
	}
	b, err := w.localBackendFor(p.dir)
	if err != nil {
		return nil, fmt.Errorf("copy to %q: %w", p.dir, err)
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	dst, err := b.fileRoot(p.dir)
	if err != nil {
		return nil, fmt.Errorf("copy to %q: %w", p.dir, err)
	}
	defer dst.close()
	if err := requireDirectory(dst.root, dst.name); err != nil {
		return nil, fmt.Errorf("copy to %q: %w", p.dir, err)
	}
	for i, src := range p.srcs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if c, ok := w.findConflict(p, dst, src); ok {
			c.Target = filepath.Join(b.root, dst.target, filepath.Base(c.Target))
			p.add(i, c)
		}
	}
	if len(p.Conflicts) > 0 {
		sources := p.sourceEntries(dst)
		for i := range p.Conflicts {
			c := &p.Conflicts[i]
			c.Blocked = w.replaceBlocked(c.info, sources) != nil
		}
	}
	return p, nil
}

func (p *CopyPlan) add(source int, c CopyConflict) {
	if p.conflict == nil {
		p.conflict = make(map[int]int)
	}
	p.conflict[source] = len(p.Conflicts)
	p.Conflicts = append(p.Conflicts, c)
}

// findConflict reports the entry of dst that has the name of src. A copy into
// the source's own folder is a duplicate, not a conflict, and a source that
// cannot be copied at all is left to fail as the plan runs.
func (w *Workspace) findConflict(p *CopyPlan, dst place, src string) (CopyConflict, bool) {
	s, err := w.openCopySource(src, p.imported)
	if err != nil {
		return CopyConflict{}, false
	}
	defer s.files.Close()
	info, err := s.files.Lstat(s.name)
	if err != nil || checkIntoSelfPath(info, dst.path()) != nil {
		return CopyConflict{}, false
	}
	from, fromErr := s.files.Stat(filepath.Dir(s.name))
	to, toErr := dst.root.Stat(dst.name)
	if fromErr != nil || toErr != nil || os.SameFile(from, to) {
		return CopyConflict{}, false
	}
	target, err := dst.root.Lstat(filepath.Join(dst.name, filepath.Base(s.name)))
	// Asking for the identity now also loads it, which Windows can defer
	// until the entry is another one.
	if err != nil || !os.SameFile(target, target) {
		return CopyConflict{}, false
	}
	for _, c := range p.Conflicts {
		if os.SameFile(c.info, target) {
			return CopyConflict{}, false
		}
	}
	return CopyConflict{
		Source: src, Target: filepath.Base(s.name),
		SourceIsDir: info.IsDir(), TargetIsDir: target.IsDir(),
		info: target,
	}, true
}

// replaceBlocked reports ErrReplaceBlocked when target is one of sources
// (sourceEntries), or holds a workspace folder, which would go to the trash
// with it.
func (w *Workspace) replaceBlocked(target fs.FileInfo, sources []fs.FileInfo) error {
	for _, info := range sources {
		if os.SameFile(target, info) {
			return ErrReplaceBlocked
		}
	}
	for _, f := range w.folders {
		if err := checkIntoSelfPath(target, f.root); errors.Is(err, ErrIntoSelf) {
			return ErrReplaceBlocked
		} else if err != nil {
			return err
		}
	}
	return nil
}

// sourceEntries returns the entries whose replacement in dst would change
// what a source of the plan names: the directories and links leading to each
// source, and the sources in dst themselves. It passes over what is missing,
// as a source that is gone fails by itself.
func (p *CopyPlan) sourceEntries(dst place) []fs.FileInfo {
	var entries []fs.FileInfo
	seen := make(map[string]bool)
	addUp := func(path string) {
		for ; !seen[path]; path = filepath.Dir(path) {
			seen[path] = true
			if info, err := os.Lstat(path); err == nil {
				entries = append(entries, info)
			}
		}
	}
	to, toErr := dst.root.Stat(dst.name)
	inDst := make(map[string]bool) // By the parent of a source.
	for _, src := range p.srcs {
		if !filepath.IsAbs(src) {
			src = filepath.Join(p.ws.Root(), src)
		}
		parent := filepath.Dir(src)
		in, known := inDst[parent]
		if !known {
			addUp(parent)
			addUp(existingDir(parent))
			if s, err := p.ws.openCopySource(src, p.imported); err == nil {
				addUp(existingDir(filepath.Dir(s.path)))
				_ = s.files.Close()
			}
			from, err := os.Stat(parent)
			in = err == nil && toErr == nil && os.SameFile(from, to)
			inDst[parent] = in
		}
		if in {
			if info, err := os.Lstat(src); err == nil {
				entries = append(entries, info)
			}
		}
	}
	return entries
}

// existingDir resolves the links of path, or of the nearest directory above
// it that exists.
func existingDir(path string) string {
	for {
		dir, err := filepath.EvalSymlinks(path)
		if err == nil {
			return dir
		}
		parent := filepath.Dir(path)
		if parent == path {
			return path
		}
		path = parent
	}
}

// copySource is an entry to copy, name in the directory files.
type copySource struct {
	files      *os.Root
	name, path string
}

func (w *Workspace) openCopySource(src string, imported bool) (copySource, error) {
	if imported {
		files, name, err := openImportSource(src)
		return copySource{files: files, name: name, path: filepath.Clean(src)}, err
	}
	b, err := w.localBackendFor(src)
	if err != nil {
		return copySource{}, err
	}
	p, err := b.entryPlace(src)
	if err != nil {
		return copySource{}, err
	}
	return copySource{files: p.root, name: p.name, path: p.path()}, nil
}

// Run copies the entries, with choices for the Conflicts in their order;
// those without a choice keep both. Successful paths retain input order.
func (p *CopyPlan) Run(ctx context.Context, choices []ConflictChoice) ([]string, error) {
	keepAll := true
	for i := range p.Conflicts {
		keepAll = keepAll && p.choice(choices, i) == ConflictKeepBoth
	}
	if keepAll {
		return p.copy(ctx, p.srcs)
	}
	var paths []string
	var errs []error
	for i, src := range p.srcs {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		at, conflict := p.conflict[i]
		choice := ConflictKeepBoth
		if conflict {
			choice = p.choice(choices, at)
		}
		switch choice {
		case ConflictSkip:
		case ConflictReplace:
			path, err := p.replace(ctx, p.Conflicts[at])
			if err != nil {
				errs = append(errs, fmt.Errorf("copy %q: %w", src, err))
				continue
			}
			paths = append(paths, path)
		default:
			copied, err := p.copy(ctx, []string{src})
			paths = append(paths, copied...)
			if err != nil {
				errs = append(errs, err)
			}
		}
	}
	return paths, errors.Join(errs...)
}

func (p *CopyPlan) choice(choices []ConflictChoice, conflict int) ConflictChoice {
	if conflict < len(choices) {
		return choices[conflict]
	}
	return ConflictKeepBoth
}

func (p *CopyPlan) copy(ctx context.Context, srcs []string) ([]string, error) {
	if p.imported {
		return p.ws.ImportContext(ctx, srcs, p.dir)
	}
	return p.ws.CopyContext(ctx, srcs, p.dir)
}

// replace copies the source of c beside its target, moves the target to the
// trash, and gives the copy its name. Nothing happens to the target until the
// copy is complete.
func (p *CopyPlan) replace(ctx context.Context, c CopyConflict) (string, error) {
	b, err := p.ws.localBackendFor(p.dir)
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	src, err := p.ws.openCopySource(c.Source, p.imported)
	if err != nil {
		return "", err
	}
	defer src.files.Close()
	dst, err := b.fileRoot(p.dir)
	if err != nil {
		return "", err
	}
	defer dst.close()
	info, err := src.files.Lstat(src.name)
	if err != nil {
		return "", err
	}
	if err := checkIntoSelfPath(info, dst.path()); err != nil {
		return "", err
	}
	name := filepath.Base(c.Target)
	target := filepath.Join(dst.name, name)
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := sameTarget(dst.root, target, c.info); err != nil {
			return err
		}
		return p.ws.replaceBlocked(c.info, p.sourceEntries(dst))
	}
	if err := check(); err != nil {
		return "", err
	}

	staged, err := stageCopy(ctx, src, dst, info)
	if err != nil {
		return "", err
	}
	// Copying can take long enough for the target to change.
	if err := check(); err != nil {
		return "", errors.Join(err, dst.root.RemoveAll(staged))
	}
	path := filepath.Join(b.root, dst.target, name)
	if _, err := b.trashOne(path); err != nil {
		return "", errors.Join(err, dst.root.RemoveAll(staged))
	}
	if err := renameVacant(dst.root, staged, target); err != nil {
		return "", errors.Join(ErrOldInTrash, err, dst.root.RemoveAll(staged))
	}
	return path, nil
}

// stageCopy copies src into dst under a temporary name. It gives the copy that
// name with the same rename that will put it in place, so that a file system
// without it fails before the target is touched.
func stageCopy(ctx context.Context, src copySource, dst place, info fs.FileInfo) (string, error) {
	staged := filepath.Join(dst.name, ".workspace-copy-"+rand.Text())
	partial := staged + ".part"
	if err := copyEntryBetween(ctx, src.files, dst.root, src.name, partial, info); err != nil {
		return "", err
	}
	if err := renameVacant(dst.root, partial, staged); err != nil {
		return "", errors.Join(err, dst.root.RemoveAll(partial))
	}
	return staged, nil
}

func sameTarget(files *os.Root, name string, found fs.FileInfo) error {
	info, err := files.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrTargetChanged
	}
	if err != nil {
		return err
	}
	if !os.SameFile(info, found) || info.Mode() != found.Mode() || !info.ModTime().Equal(found.ModTime()) ||
		!info.IsDir() && info.Size() != found.Size() {
		return ErrTargetChanged
	}
	return nil
}

// PlanUpload plans uploading local files into dstDir of a remote workspace.
// Directories there, and files that cannot be read to tell whether they
// change, are Blocked.
func (w *Workspace) PlanUpload(ctx context.Context, files []string, dstDir string) (*CopyPlan, error) {
	if !w.remote {
		return nil, fmt.Errorf("upload to %q: %w", dstDir, errors.ErrUnsupported)
	}
	p := &CopyPlan{ws: w, srcs: files, dir: dstDir, imported: true}
	targets := make([]string, len(files))
	for i, file := range files {
		targets[i] = w.style.Join(dstDir, filepath.Base(file))
	}
	stats, err := w.StatBatch(ctx, targets)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(files))
	for i, target := range targets {
		st := stats[target]
		if seen[target] || !st.Exists {
			seen[target] = true
			continue
		}
		seen[target] = true
		c := CopyConflict{Source: files[i], Target: target, TargetIsDir: st.IsDir, Blocked: true}
		if st.IsRegular {
			found, err := w.ReadFile(ctx, target, ReadFileOptions{HashOnly: true})
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err == nil {
				c.Blocked = false
				c.stamp = FileStamp{Size: found.Size, ModTime: found.ModTime, Sum: found.Sum, Target: found.Target}
			}
		}
		p.add(i, c)
	}
	return p, nil
}

// Upload writes the files of PlanUpload, whose contents read returns, with
// choices for the Conflicts as Run takes them. It returns the remote paths
// written, in input order, and the files that failed. A remote file replaced
// is gone, as remote workspaces have no trash.
func (p *CopyPlan) Upload(ctx context.Context, choices []ConflictChoice, read func(context.Context, string) ([]byte, error)) ([]string, []CopyFailure) {
	var paths []string
	var failed []CopyFailure
	seen := make(map[string]bool, len(p.srcs))
	for i, src := range p.srcs {
		if ctx.Err() != nil {
			break
		}
		target := p.ws.style.Join(p.dir, filepath.Base(src))
		at, conflict := p.conflict[i]
		choice := ConflictKeepBoth
		if conflict {
			choice = p.choice(choices, at)
		}
		repeated := seen[target]
		seen[target] = true
		if choice == ConflictSkip {
			continue
		}
		data, err := read(ctx, src)
		if err == nil {
			switch {
			case choice == ConflictReplace:
				err = p.replaceRemote(ctx, p.Conflicts[at], data)
			case conflict || repeated:
				target, err = p.uploadCopy(ctx, target, data)
			default:
				_, err = p.ws.WriteFile(ctx, target, data, nil, WriteFileOptions{CreateOnly: true})
				err = targetChanged(err)
			}
		}
		if err != nil {
			failed = append(failed, CopyFailure{Source: src, Err: err})
			continue
		}
		paths = append(paths, target)
	}
	return paths, failed
}

func (p *CopyPlan) replaceRemote(ctx context.Context, c CopyConflict, data []byte) error {
	if c.Blocked {
		return ErrReplaceBlocked
	}
	_, err := p.ws.WriteFile(ctx, c.Target, data, &c.stamp, WriteFileOptions{})
	return targetChanged(err)
}

// uploadCopy writes data under the first free copy name of target.
func (p *CopyPlan) uploadCopy(ctx context.Context, target string, data []byte) (string, error) {
	style := p.ws.style
	name := style.Base(target)
	stem, ext := copyNameParts(name, false)
	for number := 1; ; number++ {
		target = style.Join(style.Dir(target), copyName(name, stem, ext, number))
		stats, err := p.ws.StatBatch(ctx, []string{target})
		if err != nil {
			return "", err
		}
		if stats[target].Exists {
			continue
		}
		_, err = p.ws.WriteFile(ctx, target, data, nil, WriteFileOptions{CreateOnly: true})
		return target, targetChanged(err)
	}
}

func targetChanged(err error) error {
	if errors.Is(err, ErrConflict) || errors.Is(err, fs.ErrExist) {
		return errors.Join(ErrTargetChanged, err)
	}
	return err
}
