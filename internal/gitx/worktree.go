package gitx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// Worktree describes a main or linked working tree. Branch is a short local
// branch name and is empty when detached. Worktree values are safe to share.
type Worktree struct {
	Path, Branch, Head     string
	Main, Detached, Locked bool
	Prunable               bool
}

// Worktrees lists the main worktree followed by linked worktrees.
func (r *Repo) Worktrees(ctx context.Context) ([]Worktree, error) {
	args := []string{"worktree", "list", "--porcelain"}
	separator := "\n"
	if r.git.versionAtLeast(2, 36) {
		args = append(args, "-z")
		separator = "\x00"
	}
	out, err := r.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	trees, err := r.git.parseWorktreeList(string(out), separator, r.root)
	if err != nil {
		return nil, err
	}
	if len(trees) > 1 && !r.git.versionAtLeast(2, 31) {
		if err := r.legacyWorktreeFlags(ctx, trees); err != nil {
			return nil, err
		}
	}
	return trees, nil
}

func (g Git) parseWorktreeList(out, separator, dir string) ([]Worktree, error) {
	var trees []Worktree
	for record := range strings.SplitSeq(out, separator+separator) {
		if record == "" {
			continue
		}
		pathLine, attrs, _ := strings.Cut(record, separator)
		raw, ok := strings.CutPrefix(pathLine, "worktree ")
		if !ok || raw == "" {
			return nil, fmt.Errorf("gitx: invalid worktree path record %q", pathLine)
		}
		path := raw
		if g.IsRemote() {
			path = fsutil.POSIXStyle().Clean(raw)
		} else if g.WSLDistro != "" {
			var err error
			path, err = g.hostPath(dir, raw)
			if err != nil {
				return nil, err
			}
		} else {
			path = filepath.FromSlash(raw)
		}
		tree := Worktree{Path: path, Main: len(trees) == 0}
		if err := parseWorktreeAttrs(&tree, attrs, separator); err != nil {
			return nil, err
		}
		trees = append(trees, tree)
	}
	return trees, nil
}

func parseWorktreeAttrs(tree *Worktree, attrs, separator string) error {
	bare := false
	for line := range strings.SplitSeq(attrs, separator) {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "HEAD":
			if !validObjectID(value) {
				return fmt.Errorf("gitx: invalid worktree HEAD %q", value)
			}
			tree.Head = value
		case "branch":
			name, ok := strings.CutPrefix(value, localBranchPrefix)
			if !ok || name == "" {
				return fmt.Errorf("gitx: invalid worktree branch %q", value)
			}
			tree.Branch = name
		case "bare":
			bare = true
		case "detached":
			tree.Detached = true
		case "locked":
			tree.Locked = true
		case "prunable":
			tree.Prunable = true
		case "":
		default:
			// Before -z, a literal newline in the path could create a bogus attribute.
			if separator == "\n" {
				return fmt.Errorf("gitx: unexpected worktree attribute %q", line)
			}
		}
	}
	if !bare && tree.Head == "" {
		return fmt.Errorf("gitx: missing HEAD for worktree %q", tree.Path)
	}
	return nil
}

// Before Git 2.31, list omitted lock and prune status. Match each object's
// existing metadata directory and let Git decide which entries would prune.
func (r *Repo) legacyWorktreeFlags(ctx context.Context, trees []Worktree) error {
	prune, err := r.run(ctx, "worktree", "prune", "--dry-run", "--verbose", "--expire=now")
	if err != nil {
		return err
	}
	if r.IsRemote() {
		return r.remoteLegacyWorktreeFlags(ctx, string(prune), trees)
	}
	dir := filepath.Join(r.commonDir, "worktrees")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	byPath := make(map[string]*Worktree, len(trees)-1)
	for i := 1; i < len(trees); i++ {
		byPath[filepath.Clean(trees[i].Path)] = &trees[i]
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if err := r.readLegacyWorktreeFlags(ctx, dir, entry.Name(), string(prune), byPath); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repo) remoteLegacyWorktreeFlags(ctx context.Context, prune string, trees []Worktree) error {
	style := r.Style()
	dir := style.Join(r.commonDir, "worktrees")
	byPath := make(map[string]*Worktree, len(trees)-1)
	ids := make(map[string]struct{})
	for i := 1; i < len(trees); i++ {
		cleanPath := style.Clean(trees[i].Path)
		byPath[cleanPath] = &trees[i]
		// Read each linked worktree's .git pointer to discover its metadata ID.
		data, err := r.git.remote.ReadFile(ctx, style.Join(cleanPath, ".git"))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return err
		}
		target, err := parseRemoteGitPointer(style.Join(cleanPath, ".git"), data, "gitdir: ")
		if err != nil {
			return err
		}
		meta := target
		if !style.IsAbs(meta) {
			meta = style.Join(cleanPath, target)
		} else {
			meta = style.Clean(meta)
		}
		if style.Equal(style.Dir(meta), dir) {
			ids[style.Base(meta)] = struct{}{}
		}
	}
	// Also pick up prunable worktree IDs reported by git worktree prune --dry-run.
	for line := range strings.Lines(prune) {
		rest, ok := strings.CutPrefix(line, "Removing worktrees/")
		if !ok {
			continue
		}
		if id, _, found := strings.Cut(rest, ":"); found && id != "" && !strings.Contains(id, "/") {
			ids[id] = struct{}{}
		}
	}
	for id := range ids {
		if err := r.readLegacyWorktreeFlags(ctx, dir, id, prune, byPath); err != nil {
			return err
		}
	}
	return nil
}

func parseRemoteGitPointer(pointerPath string, data []byte, prefix string) (string, error) {
	const limit = 16 << 10
	target, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), prefix)
	if !ok || len(data) > limit || target == "" || strings.ContainsAny(target, "\r\n\x00") {
		return "", fmt.Errorf("gitx: invalid metadata pointer %q", pointerPath)
	}
	return target, nil
}

func (r *Repo) readLegacyWorktreeFlags(ctx context.Context, dir, id, prune string, trees map[string]*Worktree) error {
	if r.IsRemote() {
		style := r.Style()
		meta := style.Join(dir, id)
		gitdirPath := style.Join(meta, "gitdir")
		data, err := r.git.remote.ReadFile(ctx, gitdirPath)
		if errors.Is(err, fs.ErrNotExist) {
			return nil // Git does not list stale metadata without a gitdir pointer.
		}
		if err != nil {
			return err
		}
		pointer, err := parseRemoteGitPointer(gitdirPath, data, "")
		if err != nil {
			return err
		}
		worktreePath := pointer
		if !style.IsAbs(worktreePath) {
			worktreePath = style.Join(meta, pointer)
		} else {
			worktreePath = style.Clean(worktreePath)
		}
		tree := trees[style.Dir(worktreePath)]
		if tree == nil {
			return nil
		}
		st, err := r.git.remote.Stat(ctx, style.Join(meta, "locked"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		tree.Locked = err == nil && st.Exists
		prefix := "Removing worktrees/" + id + ": "
		for line := range strings.Lines(prune) {
			if strings.HasPrefix(line, prefix) {
				tree.Prunable = !tree.Locked
				break
			}
		}
		return nil
	}
	meta := filepath.Join(dir, id)
	pointer, err := readGitPointer(filepath.Join(meta, "gitdir"), "")
	if errors.Is(err, fs.ErrNotExist) {
		return nil // Git does not list stale metadata without a gitdir pointer.
	}
	if err != nil {
		return err
	}
	var worktreePath string
	if r.git.WSLDistro != "" {
		worktreePath, err = r.git.hostPath(meta, pointer)
		if err != nil {
			return err
		}
	} else {
		worktreePath = filepath.FromSlash(pointer)
	}
	tree := trees[filepath.Dir(worktreePath)]
	if tree == nil {
		return nil
	}
	_, err = os.Stat(filepath.Join(meta, "locked"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tree.Locked = err == nil
	prefix := "Removing worktrees/" + id + ": "
	for line := range strings.Lines(prune) {
		if strings.HasPrefix(line, prefix) {
			tree.Prunable = !tree.Locked
			break
		}
	}
	return nil
}

// AddWorktree checks out branch at path. With newBranch it creates the branch
// starting from base, which defaults to HEAD.
func (r *Repo) AddWorktree(ctx context.Context, path, branch string, newBranch bool, base string) error {
	path, err := r.worktreePath(path)
	if err != nil {
		return err
	}
	if err := validateBranchArgument(branch); err != nil {
		return err
	}
	if !newBranch {
		name := strings.TrimPrefix(branch, localBranchPrefix)
		return r.write(ctx, func() error {
			exists, err := r.branchExists(ctx, localBranchPrefix+name)
			if err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("gitx: local branch %q: %w", branch, fs.ErrNotExist)
			}
			_, err = r.run(ctx, "worktree", "add", "--", path, name)
			return err
		})
	}
	if base == "" {
		base = "HEAD"
	}
	if err := validateRefArgument(base); err != nil {
		return err
	}
	return r.worktreeWrite(ctx, "add", "-b", branch, "--", path, base)
}

// RemoveWorktree removes a linked worktree. Force permits removal of a
// worktree with local changes.
func (r *Repo) RemoveWorktree(ctx context.Context, path string, force bool) error {
	path, err := r.worktreePath(path)
	if err != nil {
		return err
	}
	args := []string{"remove"}
	if force {
		args = append(args, "--force")
	}
	return r.worktreeWrite(ctx, append(args, "--", path)...)
}

// PruneWorktrees removes stale linked-worktree metadata.
func (r *Repo) PruneWorktrees(ctx context.Context) error {
	return r.write(ctx, func() error {
		_, err := r.run(ctx, "worktree", "prune")
		return err
	})
}

// LockWorktree locks the linked worktree against pruning, or unlocks it.
func (r *Repo) LockWorktree(ctx context.Context, path string, lock bool) error {
	path, err := r.worktreePath(path)
	if err != nil {
		return err
	}
	op := "unlock"
	if lock {
		op = "lock"
	}
	return r.worktreeWrite(ctx, op, "--", path)
}

func (r *Repo) worktreeWrite(ctx context.Context, args ...string) error {
	return r.write(ctx, func() error {
		_, err := r.run(ctx, append([]string{"worktree"}, args...)...)
		return err
	})
}

func (r *Repo) worktreePath(path string) (string, error) {
	if path == "" || strings.IndexByte(path, 0) >= 0 {
		return "", fmt.Errorf("gitx: invalid worktree path %q", path)
	}
	return r.git.execHostPath(path)
}
