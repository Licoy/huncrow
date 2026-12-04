package gitx

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// IsAncestor reports whether ancestor is reachable from rev. It is safe to
// call concurrently and returns ErrUnknownRev when either commit is missing.
func (r *Repo) IsAncestor(ctx context.Context, ancestor, rev string) (bool, error) {
	for _, value := range []string{ancestor, rev} {
		if err := validateRefArgument(value); err != nil {
			return false, fmt.Errorf("%w: %w", ErrUnknownRev, err)
		}
	}
	// An ancestry check should not fetch missing commits in a partial clone.
	o := commandOptions{env: []string{"GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1"}}
	_, err := r.runWith(ctx, o, "merge-base", "--is-ancestor", "--", ancestor, rev)
	if err == nil {
		return true, nil
	}
	if hasExitCode(err, 1) {
		return false, nil
	}
	if _, rawStderr, ok := exitInfo(err); ctx.Err() == nil && ok {
		stderr := string(rawStderr)
		if strings.Contains(stderr, "fatal: Not a valid object name ") ||
			strings.Contains(stderr, "fatal: Not a valid commit name ") {
			return false, fmt.Errorf("%w: %w", ErrUnknownRev, err)
		}
	}
	return false, err
}

// BranchComparison describes commits unique to each ref and changes since
// their merge base. Treat the slices as immutable when sharing the result.
type BranchComparison struct {
	OnlyA []LogCommit  // Commits reachable only from a (b..a).
	OnlyB []LogCommit  // Commits reachable only from b (a..b).
	Files []CommitFile // Files changed between the merge base and b.
}

// CompareRefs compares two commits and diffs b against the merge base.
// Each commit list is in topological order. A nonpositive limit returns
// only the file differences.
func (r *Repo) CompareRefs(ctx context.Context, a, b string, limit int) (BranchComparison, error) {
	left, err := r.resolveRevision(ctx, a, "^{commit}")
	if err != nil {
		return BranchComparison{}, err
	}
	right, err := r.resolveRevision(ctx, b, "^{commit}")
	if err != nil {
		return BranchComparison{}, err
	}
	head, err := r.head(ctx)
	if err != nil && !errors.Is(err, ErrNoCommits) {
		return BranchComparison{}, err
	}
	limit = max(0, limit)
	log := func(revs string) ([]LogCommit, error) {
		out, err := r.run(ctx, "log", "--no-show-signature", "--topo-order", "--decorate=full", "-z",
			"-n", strconv.Itoa(limit), "--format=format:%H%x1f%h%x1f%P%x1f%an%x1f%ae%x1f%aI%x1f%D%x1f%s", revs, "--")
		if err != nil {
			return nil, err
		}
		return parseLogOutput(out, head)
	}
	onlyA, err := log(right + ".." + left)
	if err != nil {
		return BranchComparison{}, err
	}
	onlyB, err := log(left + ".." + right)
	if err != nil {
		return BranchComparison{}, err
	}
	out, err := r.run(ctx, "diff", "--no-ext-diff", "--name-status", "-z", "--find-renames", left+"..."+right, "--")
	if err != nil {
		return BranchComparison{}, err
	}
	files, err := parseDiffTreeNameStatus(out)
	if err != nil {
		return BranchComparison{}, err
	}
	return BranchComparison{OnlyA: onlyA, OnlyB: onlyB, Files: files}, nil
}
