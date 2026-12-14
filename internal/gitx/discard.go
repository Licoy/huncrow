package gitx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Licoy/huncrow/internal/recovery"
)

// SetTrasher sets the platform trash for removing untracked files.
func (r *Repo) SetTrasher(trasher Trasher) {
	r.settingsMu.Lock()
	defer r.settingsMu.Unlock()
	r.trasher = trasher
}

// SetQuarantine optionally overrides the platform trash with a recovery quarantine adapter.
func (r *Repo) SetQuarantine(quarantine recovery.QuarantineFunc) {
	r.settingsMu.Lock()
	defer r.settingsMu.Unlock()
	r.quarantine = quarantine
}

// SetBackupDir sets the private persistent directory for tracked-file backups.
func (r *Repo) SetBackupDir(dir string) {
	r.settingsMu.Lock()
	defer r.settingsMu.Unlock()
	r.backupDir = dir
}

// Discard restores tracked working-tree files from HEAD and trashes untracked
// files. The tracked changes already attempted can be recovered even on error.
func (r *Repo) Discard(ctx context.Context, paths ...string) (Undo, error) {
	if len(paths) == 0 {
		return Undo{}, nil
	}
	if r.IsRemote() {
		err := r.write(ctx, func() error {
			return r.discardRemote(ctx, paths)
		})
		return Undo{}, err
	}
	var undo Undo
	err := r.write(ctx, func() (err error) {
		r.settingsMu.RLock()
		trasher, backupDir, quarantine := r.trasher, r.backupDir, r.quarantine
		r.settingsMu.RUnlock()
		root, err := os.OpenRoot(r.root)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, root.Close()) }()
		targets, err := r.discardTargets(ctx, root, paths, trasher != nil || quarantine != nil)
		if err != nil {
			return err
		}
		state := &discardUndo{repo: r}
		backups, err := state.backupTargets(ctx, root, targets, backupDir)
		if err == nil {
			err = r.applyDiscard(ctx, root, targets, backups, trasher, quarantine, state)
		}
		if len(state.backups) == 0 {
			err = errors.Join(err, state.cleanup())
			if len(state.trashed) == 0 && len(state.quarantined) == 0 {
				return err
			}
		}
		undo = Undo{state: state}
		return state.recoveryError(err)
	})
	return undo, err
}

type remoteDiscardTarget struct {
	name      string
	abs       string
	exists    bool
	tracked   bool
	fromIndex bool
}

func (r *Repo) discardRemote(ctx context.Context, paths []string) error {
	if r.trust != nil {
		if err := r.git.ValidateIdentity(ctx, *r.trust); err != nil {
			return err
		}
	}
	ignoreCase, err := r.discardIgnoreCase(ctx)
	if err != nil {
		return err
	}
	style := r.Style()
	modes := discardModes{wanted: make(map[string]*discardPathState), ignoreCase: ignoreCase}
	targets := make([]remoteDiscardTarget, 0, len(paths))
	for _, input := range paths {
		name, err := discardPath(input)
		if err != nil {
			return err
		}
		abs, err := r.Abs(name)
		if err != nil {
			return err
		}
		if style.Equal(abs, r.gitDir) || style.Equal(abs, r.commonDir) {
			return fmt.Errorf("gitx: discard path %q is a Git directory", name)
		}
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			parentAbs := style.Join(r.root, parent)
			if style.Equal(parentAbs, r.gitDir) || style.Equal(parentAbs, r.commonDir) {
				return fmt.Errorf("gitx: discard path %q is inside a Git directory", name)
			}
		}
		key := modes.key(name)
		if info := modes.wanted[key]; info != nil && info.requested != "" {
			continue
		}
		st, err := r.git.remote.Stat(ctx, abs)
		var exists bool
		switch {
		case errors.Is(err, fs.ErrNotExist) || (err == nil && !st.Exists):
			exists = false
		case err != nil:
			return err
		case st.IsDir:
			return fmt.Errorf("gitx: discard path %q is a directory: %w", name, errNonLineFile)
		default:
			exists = true
		}
		targets = append(targets, remoteDiscardTarget{name: name, abs: abs, exists: exists})
		modes.wanted[key] = &discardPathState{requested: name}
		for parent := path.Dir(key); parent != "."; parent = path.Dir(parent) {
			if modes.wanted[parent] == nil {
				modes.wanted[parent] = &discardPathState{}
			}
		}
	}
	head, err := r.discardPathStates(ctx, modes)
	if err != nil {
		return err
	}
	remover, hasRemover := r.git.remote.(RemoteTempWriter)
	for i := range targets {
		target := &targets[i]
		key := modes.key(target.name)
		for parent := key; parent != "."; parent = path.Dir(parent) {
			if modes.wanted[parent].gitlink {
				return fmt.Errorf("gitx: discard path %q is in a submodule", target.name)
			}
		}
		state := modes.wanted[key]
		if state.directory {
			return fmt.Errorf("gitx: discard path %q is a directory in Git", target.name)
		}
		target.fromIndex = state.fromIndex
		target.tracked = state.inIndex || state.inHead && !target.exists
		if target.tracked {
			if !head {
				return fmt.Errorf("gitx: discard %q from HEAD: %w", target.name, ErrNoCommits)
			}
			continue
		}
		if !target.exists {
			return fmt.Errorf("gitx: discard path %q: %w", target.name, fs.ErrNotExist)
		}
		if !hasRemover {
			return fmt.Errorf("gitx: discard untracked remote path %q: %w", target.name, errors.ErrUnsupported)
		}
	}
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return err
		}
		if target.tracked {
			if err := r.restoreDiscardPath(ctx, target.name, target.fromIndex); err != nil {
				return err
			}
		} else if err := remover.Remove(ctx, target.abs); err != nil {
			return fmt.Errorf("gitx: remove untracked %q: %w", target.name, err)
		}
	}
	return nil
}

// Restoring from the index refreshes its stat cache after checkout filters
// change the worktree byte count (e.g. LF to CRLF). When the index differs,
// --source=HEAD restores the worktree without replacing the staged content.
func (r *Repo) restoreDiscardPath(ctx context.Context, name string, fromIndex bool) error {
	args := []string{"--literal-pathspecs", "restore", "--worktree"}
	if !fromIndex {
		args = append(args, "--source=HEAD")
	}
	_, err := r.run(ctx, append(args, "--", name)...)
	return err
}

func (r *Repo) applyDiscard(ctx context.Context, root *os.Root, targets []discardTarget, backups map[string]discardBackup, trasher Trasher, quarantine recovery.QuarantineFunc, undo *discardUndo) error {
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.verifyDiscardFile(root, target.name, target.info); err != nil {
			return err
		}
		if target.tracked {
			if err := r.discardTracked(ctx, root, target, backups[target.name], undo); err != nil {
				return err
			}
			continue
		}
		if err := undo.trashUntracked(root, target, trasher, quarantine); err != nil {
			return err
		}
	}
	return nil
}

func (u *discardUndo) trashUntracked(root *os.Root, target discardTarget, trasher Trasher, quarantine recovery.QuarantineFunc) error {
	name := filepath.FromSlash(target.name)
	if quarantine != nil {
		item, err := quarantine(root, name, target.info)
		if item.ID != "" {
			u.quarantined = append(u.quarantined, item)
		}
		if err != nil {
			return fmt.Errorf("gitx: trash %q: %w", target.name, err)
		}
		return nil
	}
	if err := trasher.Trash(filepath.Join(root.Name(), name)); err != nil {
		return fmt.Errorf("gitx: trash %q: %w", target.name, err)
	}
	u.trashed = append(u.trashed, target.name)
	return nil
}

func (r *Repo) discardTracked(ctx context.Context, root *os.Root, target discardTarget, backup discardBackup, undo *discardUndo) error {
	next := append(undo.backups, backup)
	if err := undo.saveManifest(next); err != nil {
		return err
	}
	undo.backups = next
	if err := r.verifyDiscardFile(root, target.name, target.info); err != nil {
		return err
	}
	if err := r.restoreDiscardPath(ctx, target.name, target.fromIndex); err != nil {
		return err
	}
	info, err := r.discardFile(root, target.name)
	if err != nil {
		return err
	}
	after, err := fingerprintDiscardFile(root, target.name, info, io.Discard)
	if err != nil {
		return err
	}
	last := &undo.backups[len(undo.backups)-1]
	last.After = &after
	if err := undo.saveManifest(undo.backups); err != nil {
		last.After = nil
		return err
	}
	return nil
}

// Empty reports whether there are any tracked or Windows recovery backups left.
func (u Undo) Empty() bool {
	if u.state == nil {
		return true
	}
	u.state.mu.Lock()
	defer u.state.mu.Unlock()
	return len(u.state.backups) == 0 && len(u.state.quarantined) == 0
}

// Restore writes back tracked backups and Windows recovery items. It reports
// files moved to the platform trash and retries remaining entries on another call.
func (u Undo) Restore() error {
	return u.RestoreContext(context.Background())
}

// RestoreContext waits for the repository writer and then restores the backup.
func (u Undo) RestoreContext(ctx context.Context) error {
	if u.state == nil {
		return nil
	}
	state := u.state
	return state.repo.write(ctx, func() error {
		if state.repo.trust != nil {
			if err := state.repo.trust.Validate(); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return state.restore()
	})
}

func (u *discardUndo) restore() error {
	u.mu.Lock()
	defer u.mu.Unlock()

	err := u.restoreTracked()
	for i := 0; i < len(u.quarantined); {
		restoreErr := recovery.Restore(u.repo.root, u.quarantined[i].ID)
		if restoreErr != nil {
			err = errors.Join(err, restoreErr)
			i++
			continue
		}
		u.quarantined = append(u.quarantined[:i], u.quarantined[i+1:]...)
	}
	if len(u.trashed) > 0 {
		err = errors.Join(err, fmt.Errorf("gitx: recover these files from the platform trash: %s", strings.Join(u.trashed, ", ")))
	}
	return u.recoveryError(err)
}
