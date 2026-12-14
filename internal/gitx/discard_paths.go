package gitx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

type discardTarget struct {
	name      string
	info      fs.FileInfo
	tracked   bool
	fromIndex bool
}

func (r *Repo) discardTargets(ctx context.Context, root *os.Root, paths []string, canTrash bool) ([]discardTarget, error) {
	ignoreCase, err := r.discardIgnoreCase(ctx)
	if err != nil {
		return nil, err
	}
	targets := make([]discardTarget, 0, len(paths))
	modes := discardModes{wanted: make(map[string]*discardPathState), ignoreCase: ignoreCase}
	for _, input := range paths {
		name, err := discardPath(input)
		if err != nil {
			return nil, err
		}
		key := modes.key(name)
		if info := modes.wanted[key]; info != nil && info.requested != "" {
			continue
		}
		info, err := r.discardFile(root, name)
		if err != nil {
			return nil, err
		}
		targets = append(targets, discardTarget{name: name, info: info})
		modes.wanted[key] = &discardPathState{requested: name}
		for parent := path.Dir(key); parent != "."; parent = path.Dir(parent) {
			if modes.wanted[parent] == nil {
				modes.wanted[parent] = &discardPathState{}
			}
		}
	}
	head, err := r.discardPathStates(ctx, modes)
	if err != nil {
		return nil, err
	}
	for i := range targets {
		target := &targets[i]
		if err := modes.verifyTarget(target, head, canTrash); err != nil {
			return nil, err
		}
	}
	return targets, nil
}

func discardPath(input string) (string, error) {
	name := filepath.ToSlash(input)
	if !filepath.IsLocal(input) || strings.ContainsRune(input, 0) ||
		runtime.GOOS == "windows" && strings.ContainsRune(input, ':') {
		return "", fmt.Errorf("gitx: invalid discard path %q", input)
	}
	for component := range strings.SplitSeq(name, "/") {
		if runtime.GOOS == "windows" {
			component = strings.TrimRight(component, " .")
		}
		if component == "" || component == "." || component == ".." || strings.EqualFold(component, ".git") {
			return "", fmt.Errorf("gitx: invalid discard path %q", input)
		}
	}
	return name, nil
}

func (r *Repo) discardIgnoreCase(ctx context.Context) (bool, error) {
	out, err := r.run(ctx, "config", "--bool", "--get", "core.ignorecase")
	if hasExitCode(err, 1) {
		return false, nil
	}
	return string(out) == "true\n", err
}

func (r *Repo) discardFile(root *os.Root, name string) (fs.FileInfo, error) {
	absolute := filepath.Join(r.root, filepath.FromSlash(name))
	if fsutil.EqualPath(absolute, r.gitDir) || fsutil.EqualPath(absolute, r.commonDir) {
		return nil, fmt.Errorf("gitx: discard path %q is a Git directory", name)
	}
	if err := r.checkDiscardParents(root, name); err != nil {
		return nil, err
	}
	info, err := root.Lstat(filepath.FromSlash(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() && info.Mode()&fs.ModeSymlink == 0 {
		return nil, fmt.Errorf("gitx: discard path %q is neither a regular file nor a symbolic link: %w", name, errNonLineFile)
	}
	if runtime.GOOS == "windows" {
		// Windows can load the identity lazily. Capture it while the path still names this file.
		os.SameFile(info, info)
	}
	return info, nil
}

func (r *Repo) checkDiscardParents(root *os.Root, name string) error {
	gitDir, err := os.Stat(r.gitDir)
	if err != nil {
		return err
	}
	commonDir := gitDir
	if !fsutil.EqualPath(r.gitDir, r.commonDir) {
		commonDir, err = os.Stat(r.commonDir)
		if err != nil {
			return err
		}
	}
	for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
		info, err := root.Lstat(filepath.FromSlash(parent))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("gitx: discard parent %q is not a directory", parent)
		}
		if os.SameFile(info, gitDir) || os.SameFile(info, commonDir) {
			return fmt.Errorf("gitx: discard path %q is inside a Git directory", name)
		}
	}
	return nil
}

type discardPathState struct {
	requested                           string
	inIndex, inHead, directory, gitlink bool
	indexBlob                           fileObject
	fromIndex                           bool
}

type discardModes struct {
	wanted     map[string]*discardPathState
	ignoreCase bool
}

func (m discardModes) key(name string) string {
	if m.ignoreCase {
		return strings.ToLower(name)
	}
	return name
}

func (r *Repo) discardPathStates(ctx context.Context, modes discardModes) (bool, error) {
	index, err := r.run(ctx, "ls-files", "--stage", "-z")
	if err != nil {
		return false, err
	}
	if err := modes.read(index, true); err != nil {
		return false, err
	}
	head, err := r.head(ctx)
	if errors.Is(err, ErrNoCommits) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	tree, err := r.run(ctx, "ls-tree", "-rt", "-z", "--full-tree", head)
	if err != nil {
		return false, err
	}
	return true, modes.read(tree, false)
}

func (m discardModes) read(output []byte, index bool) error {
	for entry := range strings.SplitSeq(strings.TrimSuffix(string(output), "\x00"), "\x00") {
		if entry == "" {
			continue
		}
		metadata, name, ok := strings.Cut(entry, "\t")
		mode, _, _ := strings.Cut(metadata, " ")
		if !ok || name == "" || len(mode) != 6 {
			return fmt.Errorf("gitx: invalid discard metadata %q", entry)
		}
		key := m.key(name)
		if state := m.wanted[key]; state != nil {
			state.directory = state.directory || mode == "040000"
			state.gitlink = state.gitlink || mode == "160000"
			if err := state.record(metadata, name, index); err != nil {
				return err
			}
		}
		for parent := path.Dir(key); parent != "."; parent = path.Dir(parent) {
			if state := m.wanted[parent]; state != nil {
				state.directory = true
			}
		}
	}
	return nil
}

// discardPathStates reads the index before the tree. A unique stage-zero
// regular file is an equivalent restore source only when its path, mode and
// object ID match HEAD. An unmerged or case-folded duplicate is ambiguous.
func (s *discardPathState) record(metadata, name string, index bool) error {
	fields := strings.Fields(metadata)
	if len(fields) != 3 {
		return fmt.Errorf("gitx: invalid discard metadata %q", metadata)
	}
	mode := fields[0]
	if index {
		oid, stage := fields[1], fields[2]
		if !validObjectID(oid) || len(stage) != 1 || stage[0] < '0' || stage[0] > '3' {
			return fmt.Errorf("gitx: invalid discard index entry %q", metadata)
		}
		if !s.inIndex && name == s.requested && stage == "0" && (mode == "100644" || mode == "100755") {
			s.indexBlob = fileObject{mode: mode, oid: oid}
		} else {
			s.indexBlob = fileObject{}
		}
		s.inIndex = true
		return nil
	}
	kind, oid := fields[1], fields[2]
	if !validObjectID(oid) {
		return fmt.Errorf("gitx: invalid discard tree entry %q", metadata)
	}
	s.fromIndex = !s.inHead && name == s.requested && kind == "blob" &&
		s.indexBlob.mode == mode && s.indexBlob.oid == oid
	s.inHead = true
	return nil
}

func (m discardModes) verifyTarget(target *discardTarget, head, canTrash bool) error {
	key := m.key(target.name)
	for parent := key; parent != "."; parent = path.Dir(parent) {
		if m.wanted[parent].gitlink {
			return fmt.Errorf("gitx: discard path %q is in a submodule", target.name)
		}
	}
	state := m.wanted[key]
	if state.directory {
		return fmt.Errorf("gitx: discard path %q is a directory in Git", target.name)
	}
	target.tracked = state.inIndex || state.inHead && target.info == nil
	target.fromIndex = state.fromIndex
	if target.tracked {
		if !head {
			return fmt.Errorf("gitx: discard %q from HEAD: %w", target.name, ErrNoCommits)
		}
		return nil
	}
	if target.info == nil {
		return fmt.Errorf("gitx: discard path %q: %w", target.name, fs.ErrNotExist)
	}
	if !canTrash {
		return fmt.Errorf("gitx: no trash implementation configured for %q", target.name)
	}
	return nil
}
