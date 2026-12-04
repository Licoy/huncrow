package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CommitOptions selects the options for a Git commit.
// CommitOptions values are safe to copy and share.
type CommitOptions struct {
	Amend, All, Signoff, AllowEmpty bool
	Author                          string    // Name <email>
	NoVerify                        bool      // Skip pre-commit and commit-msg hooks.
	Sign                            bool      // Sign with Git's configured key and format.
	Date                            time.Time // Override the author date when nonzero.
}

// Commit records the selected changes using msg as the commit message.
func (r *Repo) Commit(ctx context.Context, msg string, options CommitOptions) error {
	return r.write(ctx, func() error {
		out, err := r.runWith(ctx, commandOptions{stdin: strings.NewReader(msg)}, commitArgs(options)...)
		if err == nil {
			return nil
		}
		if code, rawStderr, ok := exitInfo(err); ok && code == 128 {
			stderr := strings.ReplaceAll(string(rawStderr), "\r\n", "\n")
			if strings.Contains(stderr, "\n*** Please tell me who you are.\n") {
				err = fmt.Errorf("%w: %w", ErrNoIdentity, err)
			}
		}
		if output := strings.TrimSpace(string(out)); output != "" {
			err = fmt.Errorf("%w\n%s", err, output)
		}
		return err
	})
}

func commitArgs(options CommitOptions) []string {
	args := []string{"commit", "-F", "-"}
	if options.Amend {
		args = append(args, "--amend")
	}
	if options.All {
		args = append(args, "--all")
	}
	if options.Signoff {
		args = append(args, "--signoff")
	}
	if options.AllowEmpty {
		args = append(args, "--allow-empty")
	}
	if options.Author != "" {
		args = append(args, "--author="+options.Author)
	}
	if options.NoVerify {
		args = append(args, "--no-verify")
	}
	if options.Sign {
		args = append(args, "-S")
	}
	if !options.Date.IsZero() {
		args = append(args, "--date="+options.Date.Format(time.RFC3339))
	}
	return args
}

// Commit is the identifying information and author date of a commit.
type Commit struct {
	Hash, Short, Subject, Author string
	When                         time.Time
}

// LastCommit reads the commit at HEAD.
func (r *Repo) LastCommit(ctx context.Context) (Commit, error) {
	head, err := r.head(ctx)
	if err != nil {
		return Commit{}, err
	}
	out, err := r.run(ctx, "log", "-1", "--no-show-signature", "--format=format:%H%x00%h%x00%s%x00%an%x00%aI", head, "--")
	if err != nil {
		return Commit{}, err
	}
	fields := strings.Split(string(out), "\x00")
	if len(fields) != 5 {
		return Commit{}, fmt.Errorf("gitx: unexpected git log output %q", out)
	}
	when, err := time.Parse(time.RFC3339, fields[4])
	if err != nil {
		return Commit{}, fmt.Errorf("gitx: parse commit author date: %w", err)
	}
	return Commit{Hash: fields[0], Short: fields[1], Subject: fields[2], Author: fields[3], When: when}, nil
}

// UndoLastCommit moves HEAD back one commit and preserves staged changes.
// A detached HEAD at the root commit cannot be moved back.
func (r *Repo) UndoLastCommit(ctx context.Context) error {
	return r.write(ctx, func() error {
		head, err := r.head(ctx)
		if err != nil {
			return err
		}
		branch, err := r.currentBranchRef(ctx)
		if err != nil {
			return err
		}
		if err := r.checkUnpushed(ctx, branch, head); err != nil {
			return err
		}
		hasParent, err := r.hasCommitParent(ctx, head)
		if err != nil {
			return err
		}
		if hasParent {
			_, err = r.run(ctx, "reset", "--soft", "HEAD~1")
			return err
		}
		if branch == "" {
			return errors.New("gitx: cannot undo the root commit with a detached HEAD")
		}
		_, err = r.run(ctx, "update-ref", "-d", "HEAD", head)
		return err
	})
}

func (r *Repo) head(ctx context.Context) (string, error) {
	out, err := r.run(ctx, "rev-parse", "--verify", "--quiet", "HEAD")
	if err == nil {
		return strings.TrimSuffix(string(out), "\n"), nil
	}
	if !hasExitCode(err, 1) {
		return "", err
	}
	// A broken HEAD can also make rev-parse exit 1. Git can still resolve
	// the symbolic HEAD reference when its target branch is genuinely unborn.
	branch, branchErr := r.currentBranchRef(ctx)
	if branchErr != nil {
		return "", branchErr
	}
	if branch == "" {
		return "", err
	}
	return "", ErrNoCommits
}

func (r *Repo) currentBranchRef(ctx context.Context) (string, error) {
	out, err := r.run(ctx, "symbolic-ref", "-q", "HEAD")
	if hasExitCode(err, 1) {
		return "", nil
	}
	return strings.TrimSuffix(string(out), "\n"), err
}

func (r *Repo) checkUnpushed(ctx context.Context, branch, head string) error {
	if branch == "" {
		return nil
	}
	out, err := r.run(ctx, "for-each-ref", "--format=%(upstream)", "--", branch)
	if err != nil {
		return err
	}
	upstream := strings.TrimSuffix(string(out), "\n")
	if upstream == "" {
		return nil
	}
	out, err = r.run(ctx, "rev-parse", "--verify", "--quiet", upstream)
	if hasExitCode(err, 1) {
		return nil // The configured tracking ref may have been pruned.
	}
	if err != nil {
		return err
	}
	_, err = r.run(ctx, "merge-base", "--is-ancestor", head, strings.TrimSuffix(string(out), "\n"))
	if err == nil {
		return ErrPushed
	}
	if hasExitCode(err, 1) {
		return nil
	}
	return err
}

func (r *Repo) hasCommitParent(ctx context.Context, head string) (bool, error) {
	// The raw object retains the parent at a shallow clone's boundary.
	out, err := r.run(ctx, "cat-file", "commit", head)
	if err != nil {
		return false, err
	}
	firstLine, rest, ok := bytes.Cut(out, []byte{'\n'})
	if !ok || !bytes.HasPrefix(firstLine, []byte("tree ")) || len(firstLine) != len(head)+len("tree ") {
		return false, fmt.Errorf("gitx: invalid commit object %s", head)
	}
	return bytes.HasPrefix(rest, []byte("parent ")), nil
}

func hasExitCode(err error, code int) bool {
	exitCode, _, ok := exitInfo(err)
	return ok && exitCode == code &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}
