package gitx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// RemoteOptions selects the refs and options for a remote operation. Force
// uses a push lease, and Tags is equivalent to TagsAll on pushes. With no
// Source, push uses the current branch and accepts legacy Branch refspecs.
// RemoteOptions values are safe to copy and share.
type RemoteOptions struct {
	Remote, Branch  string
	Source          string // Local branch or revision to push.
	Force, Tags     bool
	Prune           bool // Prune deleted refs on fetch.
	AllRemotes      bool // Fetch every configured remote.
	TagsMode        TagsMode
	SetUpstream     bool // Set the pushed branch's upstream even if one exists.
	CheckSubmodules bool // Require referenced submodule commits to be available on a remote.
}

// Fetch retrieves objects and updates remote-tracking refs. Progress runs
// synchronously under the repository write lock and must not call a write
// method on the same repository.
func (r *Repo) Fetch(ctx context.Context, o RemoteOptions, progress func(string)) error {
	return r.runRemote(ctx, "fetch", o, progress)
}

// Pull updates the working tree by fast-forwarding. Progress runs under the
// repository write lock and must not write to the same repository.
func (r *Repo) Pull(ctx context.Context, o RemoteOptions, progress func(string)) error {
	return r.runRemote(ctx, "pull", o, progress)
}

// Push updates remote refs and configures missing upstreams for local
// branches. Progress runs under the repository write lock and must not write
// to the same repository.
func (r *Repo) Push(ctx context.Context, o RemoteOptions, progress func(string)) error {
	return r.runRemote(ctx, "push", o, progress)
}

// CommandLine returns a Git command's argv for a terminal, without the
// forced progress flag. It returns nil when command construction fails.
func (r *Repo) CommandLine(op string, o RemoteOptions) []string {
	args, err := r.remoteArgs(context.Background(), op, o)
	if err != nil {
		return nil
	}
	return append([]string{"git"}, args...)
}

func (r *Repo) runRemote(ctx context.Context, op string, o RemoteOptions, progress func(string)) error {
	return r.write(ctx, func() error {
		args, err := r.remoteArgs(ctx, op, o)
		if err != nil {
			return err
		}
		return r.runRemoteCommand(ctx, commandOptions{progress: progress}, args...)
	})
}

// The caller holds the repository write lock.
func (r *Repo) runRemoteCommand(ctx context.Context, opts commandOptions, args ...string) error {
	opts.network, opts.isPush = true, args[0] == "push"
	_, err := r.runWith(ctx, opts, slices.Concat(args[:1], []string{"--progress"}, args[1:])...)
	return err
}

func (r *Repo) remoteArgs(ctx context.Context, op string, o RemoteOptions) ([]string, error) {
	if err := validateRemoteOptions(o); err != nil {
		return nil, err
	}
	remote, err := r.git.execRemotePath(o.Remote)
	if err != nil {
		return nil, err
	}
	o.Remote = remote
	args := []string{op}
	switch op {
	case "fetch":
		if o.Prune {
			args = append(args, "--prune")
		}
		if o.AllRemotes {
			if o.Remote != "" || o.Branch != "" {
				return nil, errors.New("gitx: fetching all remotes cannot specify a remote or branch")
			}
			args = append(args, "--all")
		}
	case "pull":
		args = append(args, "--ff-only", "--no-rebase")
	case "push":
		return r.pushArgs(ctx, o)
	default:
		return nil, fmt.Errorf("gitx: unknown remote operation %q", op)
	}
	if o.Tags {
		args = append(args, "--tags")
	}
	if o.Remote == "" && o.Branch != "" {
		o.Remote = "origin"
	}
	if o.Remote != "" {
		args = append(args, o.Remote)
	}
	if o.Branch != "" {
		args = append(args, o.Branch)
	}
	return args, nil
}

func validateRemoteOptions(o RemoteOptions) error {
	if strings.HasPrefix(o.Remote, "-") || strings.HasPrefix(o.Branch, "-") {
		return errors.New("gitx: remote and branch cannot begin with a dash")
	}
	if strings.IndexByte(o.Remote, 0) >= 0 || strings.IndexByte(o.Branch, 0) >= 0 {
		return errors.New("gitx: remote and branch cannot contain NUL")
	}
	return nil
}

func legacyPushRefspec(branch string) bool {
	return strings.Contains(branch, ":") || strings.HasPrefix(branch, "refs/")
}

func (r *Repo) legacyPushArgs(ctx context.Context, args []string, o RemoteOptions) ([]string, error) {
	if o.Remote == "" {
		o.Remote = "origin"
	}
	config, err := r.readPushConfig(ctx, o.Remote)
	if err != nil {
		return nil, err
	}
	if o.TagsMode == TagsNone && config.followTags {
		args = append(args, "--no-follow-tags")
	}
	source, err := r.untrackedPushSource(ctx, o.Branch)
	if err != nil {
		return nil, err
	}
	if o.SetUpstream || source != "" {
		args = append(args, "--set-upstream")
	}
	if !strings.Contains(o.Branch, ":") && config.explicitRefspec {
		o.Branch += ":" + o.Branch
	}
	return append(args, o.Remote, o.Branch), nil
}

func (r *Repo) untrackedPushSource(ctx context.Context, refspec string) (string, error) {
	source, dest, explicitDestination := strings.Cut(refspec, ":")
	if explicitDestination && (source == "" || strings.HasPrefix(dest, "refs/") && !strings.HasPrefix(dest, localBranchPrefix)) {
		return "", nil
	}
	var ref string
	switch {
	case source == "", source == "HEAD":
		current, err := r.currentBranchRef(ctx)
		if err != nil {
			return "", err
		}
		ref = current
	case strings.HasPrefix(source, localBranchPrefix):
		ref = source
	case !strings.HasPrefix(source, "refs/"):
		ref = localBranchPrefix + source
	}
	if ref == "" {
		return "", nil
	}
	out, err := r.run(ctx, "for-each-ref", "--format=%(refname)%00%(upstream)", "--", ref)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(out)) {
		branch, upstream, found := strings.Cut(strings.TrimSuffix(line, "\n"), "\x00")
		if !found {
			return "", fmt.Errorf("gitx: invalid upstream record %q", line)
		}
		if branch == ref && upstream == "" {
			return strings.TrimPrefix(ref, localBranchPrefix), nil
		}
	}
	return "", nil
}

type pushConfig struct {
	explicitRefspec, followTags bool
}

func (r *Repo) readPushConfig(ctx context.Context, remote string) (pushConfig, error) {
	pattern := `^push\.(default|followtags)$|^remote\.` + regexp.QuoteMeta(remote) + `\.(push|mirror)$`
	out, err := r.run(ctx, "config", "--null", "--get-regexp", pattern)
	if err != nil && !hasExitCode(err, 1) {
		return pushConfig{}, err
	}
	var config pushConfig
	for entry := range strings.SplitSeq(string(out), "\x00") {
		if entry == "" {
			continue
		}
		key, value, _ := strings.Cut(entry, "\n")
		switch key {
		case "push.default":
			config.explicitRefspec = config.explicitRefspec || value != "simple"
		case "push.followtags":
			config.followTags = true
		default:
			// Git can turn an unqualified push into a forced refspec via remote config.
			config.explicitRefspec = true
		}
	}
	// Git also accepts Push: +<refspec> in the old remotes directory.
	if !config.explicitRefspec && remote != "." && filepath.IsLocal(remote) && filepath.Base(remote) == remote {
		if r.IsRemote() {
			st, err := r.git.remote.Stat(ctx, r.Style().Join(r.commonDir, "remotes", remote))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return pushConfig{}, fmt.Errorf("gitx: inspect legacy remote %q: %w", remote, err)
			}
			config.explicitRefspec = err == nil && st.Exists
		} else {
			_, err := os.Lstat(filepath.Join(r.commonDir, "remotes", remote))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return pushConfig{}, fmt.Errorf("gitx: inspect legacy remote %q: %w", remote, err)
			}
			config.explicitRefspec = err == nil
		}
	}
	return config, nil
}
