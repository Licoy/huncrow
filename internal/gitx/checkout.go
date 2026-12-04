package gitx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"
)

// ErrLocalChanges indicates Git refused to overwrite local changes.
var ErrLocalChanges = errors.New("gitx: local changes would be overwritten")

// LocalChangesError lists the repository-relative paths reported by Git.
// Treat Files as immutable when sharing the error between goroutines.
type LocalChangesError struct{ Files []string }

func (e *LocalChangesError) Error() string {
	return fmt.Sprintf("%s: %q", ErrLocalChanges, e.Files)
}

func (e *LocalChangesError) Unwrap() error { return ErrLocalChanges }

func localChangesError(err error) error {
	_, rawStderr, ok := exitInfo(err)
	if !ok || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(string(rawStderr), "\n"), "\n")
	var files []string
	for i, line := range lines {
		switch line {
		case "error: Your local changes to the following files would be overwritten by checkout:",
			"error: Your local changes to the following files would be overwritten by merge:",
			"error: The following untracked working tree files would be overwritten by checkout:",
			"error: The following untracked working tree files would be overwritten by merge:",
			"error: The following untracked working tree files would be removed by checkout:",
			"error: Updating the following directories would lose untracked files in them:":
			files = append(files, overwriteBlock(lines[i+1:])...)
		default:
			if file := overwriteEntry(line); file != "" {
				files = append(files, file)
			}
		}
	}
	if len(files) == 0 {
		return err
	}
	return &LocalChangesError{Files: files}
}

func overwriteBlock(lines []string) []string {
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "\t") {
		return nil
	}
	for i, line := range lines {
		if strings.HasPrefix(line, "Please commit your changes or stash them before ") ||
			strings.HasPrefix(line, "Please move or remove them before ") {
			lines = lines[:i]
			break
		}
		if line == "Aborting" || strings.HasPrefix(line, "error: ") {
			lines = lines[:i]
			if len(lines) > 0 && lines[len(lines)-1] == "" {
				lines = lines[:len(lines)-1] // Git adds an empty line when advice is disabled.
			}
			break
		}
	}
	// Git emits a tab followed by the raw filename, including spaces and quotes.
	return strings.Split(strings.TrimPrefix(strings.Join(lines, "\n"), "\t"), "\n\t")
}

func overwriteEntry(line string) string {
	entry, ok := strings.CutPrefix(line, "error: Entry '")
	if ok {
		for _, suffix := range []string{"' not uptodate. Cannot merge.", "' would be overwritten by merge. Cannot merge."} {
			if file, ok := strings.CutSuffix(entry, suffix); ok {
				return file
			}
		}
	}
	entry, ok = strings.CutPrefix(line, "error: Untracked working tree file '")
	if ok {
		if file, ok := strings.CutSuffix(entry, "' would be overwritten by merge."); ok {
			return file
		}
	}
	return ""
}

// CheckoutRemote checks out name as a local branch tracking remoteBranch.
// An existing branch with that name must already track the same remote ref.
func (r *Repo) CheckoutRemote(ctx context.Context, remoteBranch, name string) error {
	return r.write(ctx, func() error { return r.checkoutRemote(ctx, remoteBranch, name) })
}

func (r *Repo) checkoutRemote(ctx context.Context, remoteBranch, name string) error {
	if err := validateBranchArgument(name); err != nil {
		return err
	}
	if err := validateRefArgument(remoteBranch); err != nil {
		return err
	}
	remoteRef := remoteBranchPrefix + strings.TrimPrefix(remoteBranch, remoteBranchPrefix)
	exists, err := r.branchExists(ctx, remoteRef)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("gitx: remote branch %q: %w", remoteBranch, fs.ErrNotExist)
	}

	localRef := localBranchPrefix + name
	out, err := r.run(ctx, "for-each-ref", "--format=%(refname)%00%(upstream)", "--", localRef)
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		ref, upstream, _ := strings.Cut(line, "\x00")
		if ref != localRef {
			continue
		}
		if upstream != remoteRef {
			return fmt.Errorf("gitx: branch %q does not track %q", name, remoteBranch)
		}
		return r.switchLocal(ctx, name)
	}
	_, err = r.run(ctx, "switch", "--track", "-c", name, "--", remoteRef)
	return localChangesError(err)
}

func (r *Repo) switchLocal(ctx context.Context, name string) error {
	_, err := r.run(ctx, "switch", "--no-guess", "--", name)
	return localChangesError(err)
}

// CheckoutRevision detaches HEAD at rev, which must resolve to a commit.
func (r *Repo) CheckoutRevision(ctx context.Context, rev string) error {
	return r.write(ctx, func() error {
		hash, err := r.resolveRevision(ctx, rev, "^{commit}")
		if err != nil {
			return err
		}
		return r.switchDetached(ctx, hash)
	})
}

func (r *Repo) switchDetached(ctx context.Context, rev string) error {
	_, err := r.run(ctx, "switch", "--detach", "--", rev)
	return localChangesError(err)
}

// CheckoutTarget identifies the branch for SmartCheckout. It can be shared
// between goroutines by value.
type CheckoutTarget struct {
	Branch       string // Local branch to switch to or create.
	RemoteBranch string // When set, the local branch must track this remote ref.
}

// SmartCheckout saves tracked and untracked changes, switches branches, and
// restores the changes unstaged. A conflicting stash is kept for recovery.
func (r *Repo) SmartCheckout(ctx context.Context, t CheckoutTarget) error {
	if err := validateBranchArgument(t.Branch); err != nil {
		return err
	}
	if t.RemoteBranch != "" {
		if err := validateRefArgument(t.RemoteBranch); err != nil {
			return err
		}
	}
	return r.write(ctx, func() error {
		out, err := r.run(ctx, "status", "--porcelain=v1", "-z", "--untracked-files=all")
		if err != nil {
			return err
		}
		if len(out) == 0 {
			return r.switchTarget(ctx, t)
		}
		before, err := r.checkoutHead(ctx)
		if err != nil {
			return err
		}
		previous, err := r.stashHash(ctx, 0, "")
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		hash, err := r.stashPush(ctx, StashOptions{
			Message: "huncrow: smart checkout to " + t.Branch, IncludeUntracked: true,
		})
		if err != nil {
			return err
		}
		// Git may reuse the top entry when the new commit has the same hash.
		saved := checkoutStash{hash: hash, created: hash != previous}
		err = r.switchTarget(ctx, t)

		// Once the worktree has been stashed, cancellation must still allow
		// bounded restoration, including when Git was interrupted mid-switch.
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err != nil {
			if rollbackErr := r.rollbackCheckout(restoreCtx, before, saved); rollbackErr != nil {
				return errors.Join(err, fmt.Errorf("gitx: restore after failed checkout: %w", rollbackErr))
			}
			return err
		}
		return r.restoreSmartCheckout(restoreCtx, saved)
	})
}

func (r *Repo) switchTarget(ctx context.Context, t CheckoutTarget) error {
	if t.RemoteBranch != "" {
		return r.checkoutRemote(ctx, t.RemoteBranch, t.Branch)
	}
	exists, err := r.branchExists(ctx, localBranchPrefix+t.Branch)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("gitx: branch %q: %w", t.Branch, fs.ErrNotExist)
	}
	return r.switchLocal(ctx, t.Branch)
}

type checkoutStash struct {
	hash    string
	created bool
}

func (r *Repo) restoreSmartCheckout(ctx context.Context, saved checkoutStash) error {
	if err := r.stashRestore(ctx, 0, saved.hash, false, false); err != nil {
		if errors.Is(err, ErrLocalChanges) && !errors.Is(err, ErrStashConflict) {
			return errors.Join(ErrStashConflict, err)
		}
		return err
	}
	// An added file can remain staged after apply even without --index.
	// The pathspec form of reset updates only the index, including when empty.
	if _, err := r.run(ctx, "reset", "--quiet", "HEAD", "--", "."); err != nil {
		return fmt.Errorf("gitx: unstage smart checkout changes (stash %s kept): %w", saved.hash, err)
	}
	if saved.created {
		return r.stashDrop(ctx, 0, saved.hash)
	}
	return nil
}

type checkoutHead struct{ ref, hash string }

func (r *Repo) checkoutHead(ctx context.Context) (checkoutHead, error) {
	ref, err := r.currentBranchRef(ctx)
	if err != nil {
		return checkoutHead{}, err
	}
	hash, err := r.head(ctx)
	return checkoutHead{ref, hash}, err
}

func (r *Repo) rollbackCheckout(ctx context.Context, before checkoutHead, saved checkoutStash) error {
	current, err := r.checkoutHead(ctx)
	if err != nil {
		return fmt.Errorf("gitx: check HEAD (stash %s kept): %w", saved.hash, err)
	}
	var switchErr error
	// A post-checkout hook can fail after Git has already switched HEAD.
	if current.ref != before.ref || current.ref == "" && current.hash != before.hash {
		if name, ok := strings.CutPrefix(before.ref, localBranchPrefix); ok {
			switchErr = r.switchLocal(ctx, name)
		} else if before.ref == "" {
			switchErr = r.switchDetached(ctx, before.hash)
		}
		current, err = r.checkoutHead(ctx)
		if err != nil {
			return errors.Join(switchErr, fmt.Errorf("gitx: check HEAD after switching back (stash %s kept): %w", saved.hash, err))
		}
	}
	if current != before {
		return errors.Join(switchErr, fmt.Errorf("gitx: HEAD differs from the original checkout (stash %s kept)", saved.hash))
	}
	restoreErr := r.stashRestore(ctx, 0, saved.hash, saved.created, true)
	return errors.Join(switchErr, restoreErr)
}
