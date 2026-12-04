package gitx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"
)

var (
	// ErrNothingToStash reports that there are no changes matching the stash options.
	ErrNothingToStash = errors.New("gitx: no local changes to stash")
	// ErrStashConflict reports that Git could not apply a stash cleanly.
	ErrStashConflict = errors.New("gitx: restoring the stash conflicted; the stash was kept")
)

// Stash describes an entry in the stash reflog. Its fields can be shared as
// immutable values. Index is the entry's position at the time of listing.
type Stash struct {
	Index   int
	Hash    string
	Branch  string
	Message string
	When    time.Time
}

// StashOptions controls StashPush. Paths restrict the operation to the given
// literal pathspecs. Do not modify Paths while a call is using it.
type StashOptions struct {
	Message          string
	KeepIndex        bool
	IncludeUntracked bool
	Paths            []string
}

// Stashes lists stash entries newest first.
func (r *Repo) Stashes(ctx context.Context) ([]Stash, error) {
	out, err := r.run(ctx, "stash", "list", "-z", "--no-show-signature", "--format=%H%x00%cI%x00%gs%x00%B")
	if err != nil || len(out) == 0 {
		return nil, err
	}
	fields := strings.Split(string(out), "\x00")
	if len(fields)%4 != 1 || fields[len(fields)-1] != "" {
		return nil, errors.New("gitx: invalid stash list output")
	}
	var stashes []Stash
	for i := 0; i < len(fields)-1; i += 4 {
		if !validObjectID(fields[i]) {
			return nil, fmt.Errorf("gitx: invalid stash object ID %q", fields[i])
		}
		when, err := time.Parse(time.RFC3339, fields[i+1])
		if err != nil {
			return nil, fmt.Errorf("gitx: parse stash date: %w", err)
		}
		branch, message := stashMessage(fields[i+2], fields[i+3])
		stashes = append(stashes, Stash{Index: len(stashes), Hash: fields[i], Branch: branch, Message: message, When: when})
	}
	return stashes, nil
}

func stashMessage(reflog, raw string) (branch, message string) {
	// Reflogs collapse whitespace. Prefer the commit message when it is the
	// same description, but honor a different label from git stash store.
	normalized := strings.Join(strings.FieldsFunc(raw, func(r rune) bool {
		return strings.ContainsRune(" \t\n\r\v\f", r)
	}), " ")
	if normalized != reflog {
		raw = reflog
	}
	message = raw
	prefix := "On "
	if strings.HasPrefix(raw, "WIP on ") {
		prefix = "WIP on "
	}
	rest, ok := strings.CutPrefix(raw, prefix)
	if !ok {
		return "", message
	}
	branch, subject, ok := strings.Cut(rest, ": ")
	if !ok {
		return "", message
	}
	if prefix == "On " {
		message = subject
	}
	if branch == "(no branch)" {
		branch = ""
	}
	return branch, message
}

// StashPush saves the selected local changes. ErrNothingToStash indicates that
// Git had no changes to save.
func (r *Repo) StashPush(ctx context.Context, o StashOptions) error {
	return r.write(ctx, func() error {
		_, err := r.stashPush(ctx, o)
		return err
	})
}

// stashPush requires the write lock and returns the hash of the new entry.
func (r *Repo) stashPush(ctx context.Context, o StashOptions) (string, error) {
	args := []string{"stash", "push"}
	if len(o.Paths) != 0 {
		// With no explicit paths Git uses its own root pathspec for cleanup.
		args = []string{"--literal-pathspecs", "stash", "push"}
	}
	if o.Message != "" {
		args = append(args, "--message", o.Message)
	}
	var staged []byte
	// Git's final --keep-index checkout fails if its pathspec only matches
	// untracked paths. Restore the selected staged entries from the stash.
	if o.KeepIndex {
		var err error
		staged, err = r.selectedStagedPaths(ctx, o.Paths)
		if err != nil {
			return "", err
		}
	}
	if o.IncludeUntracked {
		args = append(args, "--include-untracked")
	}
	args = append(args, "--")
	out, err := r.run(ctx, append(args, o.Paths...)...)
	if err != nil {
		if strings.HasPrefix(string(out), "Saved working directory and index state ") {
			return "", fmt.Errorf("gitx: Git saved a stash before the push failed: %w", err)
		}
		return "", r.stashPushError(ctx, o, err)
	}
	if string(out) == "No local changes to save\n" {
		return "", ErrNothingToStash
	}
	if len(staged) != 0 {
		return r.restoreKeptStashIndex(ctx, staged)
	}
	return r.stashHash(ctx, 0, "")
}

func (r *Repo) stashPushError(ctx context.Context, o StashOptions, err error) error {
	// Git 2.56 exits with 128 instead of 1 here.
	if !hasExitCode(err, 1) && !hasExitCode(err, 128) || !strings.Contains(stashStderr(err), "You do not have the initial commit yet") {
		return err
	}
	untracked := "--untracked-files=no"
	if o.IncludeUntracked {
		untracked = "--untracked-files=all"
	}
	args := []string{"--literal-pathspecs", "status", "--porcelain=v2", "-z", untracked, "--"}
	out, statusErr := r.runWith(ctx, commandOptions{env: []string{"GIT_OPTIONAL_LOCKS=0"}}, append(args, o.Paths...)...)
	if statusErr != nil {
		return errors.Join(err, statusErr)
	}
	if len(out) == 0 {
		return ErrNothingToStash
	}
	return err
}

// StashApply applies the specified entry, optionally restoring its index and
// dropping the entry after a successful application.
func (r *Repo) StashApply(ctx context.Context, index int, pop, restoreIndex bool) error {
	return r.write(ctx, func() error {
		return r.stashRestore(ctx, index, "", pop, restoreIndex)
	})
}

// stashRestore requires the write lock. expectedHash pins a previously
// selected entry even when another Git process has changed the list.
func (r *Repo) stashRestore(ctx context.Context, index int, expectedHash string, pop, restoreIndex bool) error {
	hash, err := r.stashHash(ctx, index, expectedHash)
	if err != nil {
		return err
	}
	indexOption := "--no-index"
	if restoreIndex {
		indexOption = "--index"
	}
	// The merge diagnostics are needed to recognize conflicts even if the
	// repository or shell normally suppresses them.
	options := commandOptions{env: []string{"GIT_MERGE_VERBOSITY=1"}}
	out, err := r.runWith(ctx, options, "stash", "apply", indexOption, "--", hash+"^{commit}")
	if err != nil {
		return stashApplyError(out, err)
	}
	if pop {
		return r.stashDrop(ctx, index, hash)
	}
	return nil
}

func stashApplyError(out []byte, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	stderr := stashStderr(err)
	if strings.Contains(stderr, "error: conflicts in index.") ||
		strings.Contains("\n"+string(out), "\nCONFLICT (") {
		return fmt.Errorf("%w: %w", ErrStashConflict, err)
	}
	localErr := localChangesError(err)
	if errors.Is(localErr, ErrLocalChanges) {
		return localErr
	}
	const alreadyExists = " already exists, no checkout\n"
	const untrackedFailed = "error: could not restore untracked files from stash\n"
	if paths, ok := strings.CutSuffix(stderr, alreadyExists+untrackedFailed); ok && paths != "" {
		return errors.Join(&LocalChangesError{Files: strings.Split(paths, alreadyExists)}, err)
	}
	return err
}

func stashStderr(err error) string {
	if _, stderr, ok := exitInfo(err); ok {
		return string(stderr)
	}
	return ""
}

// StashDrop removes the specified entry from the stash.
func (r *Repo) StashDrop(ctx context.Context, index int) error {
	return r.write(ctx, func() error {
		return r.stashDrop(ctx, index, "")
	})
}

// stashDrop requires the write lock. A pinned entry is verified before removal.
func (r *Repo) stashDrop(ctx context.Context, index int, expectedHash string) error {
	ref, err := stashRef(index)
	if err != nil {
		return err
	}
	if expectedHash != "" {
		if _, err := r.stashHash(ctx, index, expectedHash); err != nil {
			return err
		}
	}
	_, err = r.run(ctx, "stash", "drop", "--", ref)
	return err
}

// StashClear removes all stash entries.
func (r *Repo) StashClear(ctx context.Context) error {
	return r.write(ctx, func() error {
		_, err := r.run(ctx, "stash", "clear")
		return err
	})
}

// StashBranch creates a branch from the entry's base, switches to it, and
// restores the entry with its index. A successful restore drops the entry.
func (r *Repo) StashBranch(ctx context.Context, index int, branch string) error {
	if err := validateBranchArgument(branch); err != nil {
		return err
	}
	return r.write(ctx, func() error {
		snapshot, err := r.stashSnapshot(ctx, index)
		if err != nil {
			return err
		}
		if _, err := r.run(ctx, "switch", "-c", branch, "--", snapshot.base); err != nil {
			return localChangesError(err)
		}
		return r.stashRestore(ctx, index, snapshot.hash, true, true)
	})
}

func stashRef(index int) (string, error) {
	if index < 0 {
		return "", fmt.Errorf("gitx: invalid stash index %d", index)
	}
	return fmt.Sprintf("refs/stash@{%d}", index), nil
}

func (r *Repo) stashHash(ctx context.Context, index int, expectedHash string) (string, error) {
	ref, err := stashRef(index)
	if err != nil {
		return "", err
	}
	// Revision DWIM could resolve a branch named refs/stash after the real
	// stash ref was deleted. The stash list reads the actual stash reflog.
	out, err := r.run(ctx, "stash", "list", "--no-show-signature", "--format=%H", "-n1", fmt.Sprintf("--skip=%d", index))
	if err != nil {
		return "", err
	}
	if len(out) == 0 {
		return "", fmt.Errorf("gitx: %s: %w", ref, fs.ErrNotExist)
	}
	hash := strings.TrimSuffix(string(out), "\n")
	if !validObjectID(hash) {
		return "", fmt.Errorf("gitx: invalid stash object ID %q", hash)
	}
	if expectedHash != "" && hash != expectedHash {
		return "", fmt.Errorf("gitx: %s changed from %s to %s", ref, expectedHash, hash)
	}
	return hash, nil
}
