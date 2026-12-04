package gitx

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
)

// ErrNoCommitChanges means the selected commit would have no tree changes.
var ErrNoCommitChanges = errors.New("gitx: no changes for commit")

// CommitDraftOptions selects the commit scope and the UTF-8 byte budget.
type CommitDraftOptions struct {
	Commit          CommitOptions
	MaxBytes        int
	IncludeExamples bool
}

// CommitDraftContext is an independent snapshot. Treat RecentMessages as
// read-only after sharing the snapshot.
type CommitDraftContext struct {
	Manifest       string
	Patch          string
	RecentMessages []string
	Files          int
	SummaryOnly    int
	Partial        int
	Unlisted       int
}

// CommitDraftContext reads material for a proposed commit without taking the
// repository write lock or updating HEAD, the index or the working tree.
func (r *Repo) CommitDraftContext(ctx context.Context, o CommitDraftOptions) (CommitDraftContext, error) {
	if o.MaxBytes < 1024 || o.MaxBytes > 48*1024 {
		return CommitDraftContext{}, fmt.Errorf("gitx: commit draft budget must be between 1024 and 49152 bytes")
	}
	if o.Commit.Amend && o.Commit.All {
		return CommitDraftContext{}, fmt.Errorf("gitx: commit draft does not support amend with all")
	}
	if err := r.draftCheckConflicts(ctx); err != nil {
		return CommitDraftContext{}, err
	}
	head, base, err := r.draftBase(ctx, o.Commit.Amend)
	if err != nil {
		return CommitDraftContext{}, err
	}
	// Leave room for blank lines separating the three sections.
	budget := o.MaxBytes - 4
	examplesBudget := 0
	if o.IncludeExamples && head != "" {
		examplesBudget = min(4096, o.MaxBytes/4)
		budget -= examplesBudget
	}
	diff := draftDiff{repo: r, base: base, all: o.Commit.All}
	draft, err := diff.collect(ctx, budget)
	if err != nil {
		return CommitDraftContext{}, err
	}
	if examplesBudget != 0 {
		draft.RecentMessages, err = r.draftExamples(ctx, head, examplesBudget)
		if err != nil {
			return CommitDraftContext{}, err
		}
	}
	return draft, nil
}

func (r *Repo) draftCheckConflicts(ctx context.Context) error {
	return r.readDraft(ctx, func(in *bufio.Reader) error {
		_, err := in.Peek(1)
		if err == nil {
			return ErrConflicts
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}, "-c", noFileMonitor, "ls-files", "--unmerged", "-z", "--")
}

func (r *Repo) draftBase(ctx context.Context, amend bool) (head, base string, err error) {
	head, err = r.draftHead(ctx)
	switch {
	case err != nil:
		return "", "", err
	case head == "" && amend:
		return "", "", ErrNoCommits
	case head != "" && amend:
		base, err = r.draftFirstParent(ctx, head)
		if err != nil {
			return "", "", err
		}
	case head != "":
		base = head
	}
	if base == "" {
		out, err := r.runWith(ctx, draftCommandOptions(), "hash-object", "-t", "tree", "--stdin")
		if err != nil {
			return "", "", err
		}
		return head, strings.TrimSpace(string(out)), nil
	}
	// Resolve the tree explicitly, including when HEAD or its first parent
	// points at a missing object.
	if !validObjectID(base) {
		return "", "", fmt.Errorf("gitx: invalid commit draft base %q", base)
	}
	// Match resolveRevision's argument form for Git 2.25.
	out, err := r.runWith(ctx, draftCommandOptions(), "rev-parse", "--verify", base+"^{tree}", "--")
	if err != nil {
		if amend {
			return "", "", fmt.Errorf("gitx: resolve amend first parent tree %s: %w", base, err)
		}
		return "", "", fmt.Errorf("gitx: resolve commit draft base %s: %w", base, err)
	}
	return head, strings.TrimSpace(string(out)), nil
}

func (r *Repo) draftHead(ctx context.Context) (string, error) {
	out, err := r.runWith(ctx, draftCommandOptions(), "rev-parse", "--verify", "--quiet", "HEAD")
	if !hasExitCode(err, 1) {
		return strings.TrimSpace(string(out)), err
	}
	branch, branchErr := r.currentBranchRef(ctx)
	if branchErr != nil {
		return "", branchErr
	}
	if branch == "" {
		return "", fmt.Errorf("gitx: resolve HEAD: %w", err)
	}
	// On Git versions without show-ref --exists, an invalid loose ref and
	// an unborn branch both make rev-parse exit 1.
	out, err = r.runWith(ctx, draftCommandOptions(), "rev-parse", "--git-path", branch)
	if err != nil {
		return "", err
	}
	ref, err := r.git.hostPath(r.root, strings.TrimSuffix(string(out), "\n"))
	if err != nil {
		return "", err
	}
	var statErr error
	exists := false
	if r.IsRemote() {
		var st RemoteStat
		st, statErr = r.git.remote.Stat(ctx, ref)
		exists = statErr == nil && st.Exists
	} else {
		_, statErr = os.Lstat(ref)
		exists = statErr == nil
	}
	if errors.Is(statErr, fs.ErrNotExist) || (statErr == nil && !exists) {
		return "", nil
	} else if statErr != nil {
		return "", fmt.Errorf("gitx: inspect HEAD reference: %w", statErr)
	}
	return "", fmt.Errorf("gitx: unreadable HEAD reference %q", branch)
}

func (r *Repo) draftFirstParent(ctx context.Context, head string) (string, error) {
	var parent string
	// Read the raw header. Revision walking hides parents at shallow
	// boundaries, where the missing parent must be distinguished from a root.
	err := r.readDraft(ctx, func(in *bufio.Reader) error {
		tree, err := in.ReadSlice('\n')
		if err != nil {
			return err
		}
		if !strings.HasPrefix(string(tree), "tree ") {
			return fmt.Errorf("gitx: invalid HEAD commit header")
		}
		line, err := in.Peek(len("parent "))
		if err != nil {
			return err
		}
		if string(line) == "parent " {
			line, err := in.ReadSlice('\n')
			if err != nil {
				return err
			}
			parent = strings.TrimSuffix(string(line[len("parent "):]), "\n")
			if !validObjectID(parent) {
				return fmt.Errorf("gitx: invalid HEAD first parent")
			}
		}
		_, err = io.Copy(io.Discard, in)
		return err
	}, "cat-file", "commit", head)
	if err != nil {
		return "", fmt.Errorf("gitx: read amend first parent: %w", err)
	}
	return parent, nil
}

func (d draftDiff) collect(ctx context.Context, budget int) (CommitDraftContext, error) {
	var result CommitDraftContext
	changes, reserved, err := d.manifest(ctx, budget, &result)
	if err != nil {
		return CommitDraftContext{}, err
	}
	if result.Files == 0 {
		return CommitDraftContext{}, ErrNoCommitChanges
	}
	slices.SortFunc(changes, func(a, b draftChange) int {
		return cmp.Or(strings.Compare(a.path, b.path), strings.Compare(a.oldPath, b.oldPath))
	})
	sizes, err := d.sizes(ctx, changes)
	if err != nil {
		return CommitDraftContext{}, err
	}
	if sizes.root != nil {
		defer sizes.root.Close()
	}
	var manifest, patch strings.Builder
	for _, change := range changes {
		limit := min(draftFilePatchLimit, budget-reserved-patch.Len())
		suffix, body, partial, err := d.material(ctx, change, sizes, limit)
		if err != nil {
			return CommitDraftContext{}, err
		}
		switch {
		case body == "":
			result.SummaryOnly++
		case partial:
			result.Partial++
		}
		manifest.WriteString(change.label)
		manifest.WriteString(suffix)
		manifest.WriteByte('\n')
		patch.WriteString(body)
	}
	result.Manifest, result.Patch = manifest.String(), patch.String()
	return result, nil
}
