package gitx

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// UpdateMethod selects how Update integrates the upstream. Values are safe to
// share between goroutines.
type UpdateMethod int

const (
	UpdateMerge UpdateMethod = iota
	UpdateRebase
	UpdateFastForward
)

// UpdateOptions configures Update and can be shared by value.
type UpdateOptions struct {
	Method    UpdateMethod
	AutoStash bool
}

// UpdateResult reports the HEAD range observed during Update. After is empty
// when the final HEAD cannot be read. It can be shared by value.
type UpdateResult struct{ Before, After string }

// Update fetches the current branch's upstream remote and integrates the
// upstream. Local changes that would be overwritten return LocalChangesError
// unless AutoStash can save them. Progress runs under the repository write
// lock and must not write to the same repository.
func (r *Repo) Update(ctx context.Context, o UpdateOptions, progress func(string)) (UpdateResult, error) {
	if o.Method < UpdateMerge || o.Method > UpdateFastForward {
		return UpdateResult{}, fmt.Errorf("gitx: invalid update method %d", o.Method)
	}
	var result UpdateResult
	err := r.write(ctx, func() error {
		var err error
		result.Before, err = r.head(ctx)
		if err != nil {
			return err
		}
		result.After = result.Before
		remote, upstream, err := r.updateUpstream(ctx)
		if err != nil {
			return err
		}
		if err := r.runRemoteCommand(ctx, commandOptions{progress: progress}, "fetch", "--", remote); err != nil {
			return err
		}
		// Ensure a missing tracking ref does not fall back to revision DWIM.
		if _, err := r.run(ctx, "show-ref", "--verify", "--quiet", "--", upstream); err != nil {
			return fmt.Errorf("gitx: upstream %q is unavailable after fetch: %w", upstream, err)
		}
		integrationErr := r.integrateUpstream(ctx, upstream, o)
		if err := ctx.Err(); err != nil {
			result.After = ""
			return errors.Join(integrationErr, err)
		}
		result.After, err = r.head(ctx)
		if err != nil {
			return errors.Join(integrationErr, err)
		}
		return integrationErr
	})
	return result, err
}

func (r *Repo) updateUpstream(ctx context.Context) (remote, upstream string, err error) {
	branch, err := r.currentBranchRef(ctx)
	if err != nil {
		return "", "", err
	}
	if branch == "" {
		return "", "", errors.New("gitx: cannot update without an upstream while HEAD is detached")
	}
	const format = "--format=%(refname)%00%(upstream)%00%(upstream:remotename)"
	out, err := r.run(ctx, "for-each-ref", format, "--", branch)
	if err != nil {
		return "", "", err
	}
	for row := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Split(row, "\x00")
		if fields[0] != branch {
			continue
		}
		if len(fields) != 3 {
			return "", "", fmt.Errorf("gitx: invalid upstream record %q", row)
		}
		if fields[1] != "" && fields[2] != "" {
			return fields[2], fields[1], nil
		}
		break
	}
	return "", "", fmt.Errorf("gitx: branch %q has no upstream", strings.TrimPrefix(branch, localBranchPrefix))
}

func (r *Repo) integrateUpstream(ctx context.Context, upstream string, o UpdateOptions) error {
	if o.Method == UpdateRebase {
		return r.rebase(ctx, o.AutoStash, upstream)
	}
	args := (MergeOptions{FFOnly: o.Method == UpdateFastForward}).args()
	if r.git.versionAtLeast(2, 27) {
		args = append(args, autostashArg(o.AutoStash))
		return r.runIntegration(ctx, append(args, "--", upstream)...)
	}
	args = append(args, "--", upstream)
	if o.AutoStash {
		return r.mergeWithManualStash(ctx, args)
	}
	return r.runIntegration(ctx, args...)
}

// mergeWithManualStash implements merge autostash for Git 2.25 and 2.26.
func (r *Repo) mergeWithManualStash(ctx context.Context, args []string) error {
	if marker, err := r.pendingIntegration(ctx); err != nil {
		return err
	} else if marker != "" {
		return fmt.Errorf("gitx: cannot autostash during an operation in progress (%s)", marker)
	}
	message := "huncrow: update autostash " + rand.Text()
	_, err := r.stashPush(ctx, StashOptions{Message: message})
	if errors.Is(err, ErrNothingToStash) {
		return r.runIntegration(ctx, args...)
	}
	if err != nil {
		return fmt.Errorf("gitx: save %q: %w", message, err)
	}
	integrationErr := r.runIntegration(ctx, args...)
	if ctx.Err() != nil || errors.Is(integrationErr, ErrConflicts) {
		return fmt.Errorf("gitx: stash %q kept: %w", message, errors.Join(integrationErr, ctx.Err()))
	}
	if integrationErr != nil {
		if marker, err := r.pendingIntegration(ctx); marker != "" || err != nil {
			return fmt.Errorf("gitx: stash %q kept: %w", message, errors.Join(integrationErr, err))
		}
	}
	// Finish the restore even if the caller cancels after integration finishes.
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	return errors.Join(integrationErr, r.restoreUpdateStash(restoreCtx, message))
}

func (r *Repo) pendingIntegration(ctx context.Context) (string, error) {
	for _, marker := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer"} {
		if exists, err := r.hasMarker(ctx, marker); exists || err != nil {
			return marker, err
		}
	}
	return "", nil
}

func (r *Repo) restoreUpdateStash(ctx context.Context, message string) error {
	stashes, err := r.Stashes(ctx)
	if err != nil {
		return fmt.Errorf("gitx: locate stash %q: %w", message, err)
	}
	for _, stash := range stashes {
		if stash.Message == message {
			err := r.stashRestore(ctx, stash.Index, stash.Hash, true, true)
			if errors.Is(err, ErrStashConflict) || errors.Is(err, ErrLocalChanges) {
				return fmt.Errorf("gitx: stash %s kept: %w", stash.Hash, errors.Join(ErrConflicts, ErrStashConflict, err))
			}
			if err != nil {
				return fmt.Errorf("gitx: restore stash %s: %w", stash.Hash, err)
			}
			return nil
		}
	}
	return fmt.Errorf("gitx: could not locate saved stash %q", message)
}

func (r *Repo) hasMarker(ctx context.Context, name string) (bool, error) {
	if r.IsRemote() {
		st, err := r.git.remote.Stat(ctx, r.Style().Join(r.gitDir, name))
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return st.Exists, nil
	}
	_, err := os.Stat(filepath.Join(r.gitDir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
