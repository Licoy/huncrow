package gitx

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ConflictKind identifies the changes to both sides of an unmerged file.
// It can be shared by value between goroutines.
type ConflictKind int

const (
	BothModified  ConflictKind = iota // UU
	BothAdded                         // AA
	DeletedByUs                       // DU
	DeletedByThem                     // UD
	AddedByUs                         // AU
	AddedByThem                       // UA
	BothDeleted                       // DD
)

// FileStatus is a working-tree entry reported by Git porcelain v2. Index and
// Worktree retain Git's status codes, including '.' for an unchanged side.
// It can be shared by value between goroutines.
type FileStatus struct {
	Path, OrigPath      string
	Index, Worktree     byte
	Conflict, Submodule bool
	ConflictKind        ConflictKind   // Valid when Conflict is true.
	SubmoduleState      SubmoduleState // Valid when Submodule is true.
}

// Status is a working-tree snapshot. Treat Files and Ignored as immutable while
// sharing it.
type Status struct {
	Branch, Upstream string
	Head             string
	Ahead, Behind    int
	Detached         bool
	Files            []FileStatus
	// Ignored holds repository-relative slash paths matched by Git ignore rules
	// (with any trailing directory slash trimmed). It is populated only when
	// requested via StatusWithOptions.
	Ignored           []string
	Merging, Rebasing bool
	Operation         Operation
}

// StatusOptions configures how Repo.StatusWithOptions queries Git.
// It can be shared by value between goroutines.
type StatusOptions struct {
	// IncludeIgnored asks Git to report ignored files and collapsed ignored
	// directories in Status.Ignored using --ignored=matching.
	IncludeIgnored bool
}

// Status reports branch state and working-tree changes without updating the index.
func (r *Repo) Status(ctx context.Context) (Status, error) {
	return r.StatusWithOptions(ctx, StatusOptions{})
}

// StatusWithOptions reports branch state and working-tree changes without
// updating the index, optionally including ignored paths in Status.Ignored.
func (r *Repo) StatusWithOptions(ctx context.Context, opts StatusOptions) (Status, error) {
	options := commandOptions{env: []string{"GIT_OPTIONAL_LOCKS=0"}}
	args := []string{"status", "--porcelain=v2", "-z", "--branch", "--ahead-behind", "--untracked-files=all"}
	if opts.IncludeIgnored {
		args = append(args, "--ignored=matching")
	}
	out, err := r.runWith(ctx, options, args...)
	if err != nil {
		return Status{}, err
	}
	status, err := parseStatusRecords(out, opts.IncludeIgnored)
	if err != nil {
		return Status{}, err
	}
	if status.Detached {
		short, err := r.run(ctx, "rev-parse", "--short", status.Head)
		if err != nil {
			return Status{}, err
		}
		status.Branch = strings.TrimSuffix(string(short), "\n")
	}
	// Operation details are best-effort. readOperation retains any known kind
	// and compatibility markers when Git's state files cannot be read.
	op, _ := r.readOperation(ctx)
	status.Operation, status.Merging, status.Rebasing = op.Operation, op.merging, op.rebasing
	return status, nil
}

func parseStatus(out []byte) (Status, error) {
	return parseStatusRecords(out, false)
}

func parseStatusRecords(out []byte, separateIgnored bool) (Status, error) {
	var status Status
	rest := string(out)
	for rest != "" {
		entry, next, ok := strings.Cut(rest, "\x00")
		if !ok || entry == "" {
			return Status{}, fmt.Errorf("gitx: invalid porcelain v2 record %q", rest)
		}
		rest = next
		if entry[0] == '#' {
			if err := parseBranch(&status, entry); err != nil {
				return Status{}, err
			}
			continue
		}
		file, err := parseFileStatus(entry)
		if err != nil {
			return Status{}, err
		}
		if entry[0] == '!' && separateIgnored {
			if ignored := strings.TrimSuffix(file.Path, "/"); ignored != "" {
				status.Ignored = append(status.Ignored, ignored)
			}
			continue
		}
		if entry[0] == '2' {
			file.OrigPath, rest, ok = strings.Cut(rest, "\x00")
			if !ok || file.OrigPath == "" {
				return Status{}, fmt.Errorf("gitx: missing original path for %q", file.Path)
			}
		}
		status.Files = append(status.Files, file)
	}
	if status.Detached {
		status.Branch = status.Head[:min(len(status.Head), 7)]
	}
	return status, nil
}

func parseBranch(status *Status, entry string) error {
	key, value, _ := strings.Cut(entry, " ")
	label, value, _ := strings.Cut(value, " ")
	if key != "#" {
		return fmt.Errorf("gitx: invalid porcelain v2 header %q", entry)
	}
	switch label {
	case "branch.oid":
		if value != "(initial)" {
			status.Head = value
		}
	case "branch.head":
		status.Branch = value
		status.Detached = value == "(detached)"
	case "branch.upstream":
		status.Upstream = value
	case "branch.ab":
		ahead, behind, err := parseBranchCounts(value)
		if err != nil {
			return err
		}
		status.Ahead, status.Behind = ahead, behind
	}
	return nil
}

func parseBranchCounts(value string) (int, int, error) {
	aheadText, behindText, ok := strings.Cut(value, " ")
	if !ok || !strings.HasPrefix(aheadText, "+") || !strings.HasPrefix(behindText, "-") {
		return 0, 0, fmt.Errorf("gitx: invalid branch counts %q", value)
	}
	ahead, aheadErr := strconv.Atoi(aheadText[1:])
	behind, behindErr := strconv.Atoi(behindText[1:])
	if aheadErr != nil || behindErr != nil || ahead < 0 || behind < 0 {
		return 0, 0, fmt.Errorf("gitx: invalid branch counts %q", value)
	}
	return ahead, behind, nil
}

func parseFileStatus(entry string) (FileStatus, error) {
	if len(entry) < 3 || entry[1] != ' ' {
		return FileStatus{}, fmt.Errorf("gitx: invalid porcelain v2 entry %q", entry)
	}
	var fieldCount int
	switch entry[0] {
	case '?', '!':
		return FileStatus{Path: entry[2:], Index: entry[0], Worktree: entry[0]}, nil
	case '1':
		fieldCount = 9
	case '2':
		fieldCount = 10
	case 'u':
		fieldCount = 11
	default:
		return FileStatus{}, fmt.Errorf("gitx: unknown porcelain v2 entry %q", entry)
	}
	fields := strings.SplitN(entry, " ", fieldCount)
	if len(fields) != fieldCount || len(fields[1]) != 2 || len(fields[2]) != 4 || fields[fieldCount-1] == "" {
		return FileStatus{}, fmt.Errorf("gitx: invalid porcelain v2 entry %q", entry)
	}
	file := FileStatus{
		Path: fields[fieldCount-1], Index: fields[1][0], Worktree: fields[1][1],
		Conflict: entry[0] == 'u', Submodule: fields[2][0] == 'S',
	}
	if file.Submodule {
		sub := fields[2]
		file.SubmoduleState = SubmoduleState{
			CommitChanged: sub[1] == 'C',
			Modified:      sub[2] == 'M',
			Untracked:     sub[3] == 'U',
		}
	}
	if file.Conflict {
		kind, ok := parseConflictKind(fields[1])
		if !ok {
			return FileStatus{}, fmt.Errorf("gitx: invalid unmerged status %q", fields[1])
		}
		file.ConflictKind = kind
	}
	return file, nil
}

func parseConflictKind(xy string) (ConflictKind, bool) {
	switch xy {
	case "UU":
		return BothModified, true
	case "AA":
		return BothAdded, true
	case "DU":
		return DeletedByUs, true
	case "UD":
		return DeletedByThem, true
	case "AU":
		return AddedByUs, true
	case "UA":
		return AddedByThem, true
	case "DD":
		return BothDeleted, true
	default:
		return 0, false
	}
}

// Stage adds all working-tree changes to the given paths to the index.
func (r *Repo) Stage(ctx context.Context, paths ...string) error {
	if len(paths) == 0 {
		return nil
	}
	return r.write(ctx, func() error {
		_, err := r.run(ctx, append([]string{"--literal-pathspecs", "add", "-A", "--"}, paths...)...)
		return err
	})
}

// Unstage removes the given paths' staged changes, preserving the working tree.
func (r *Repo) Unstage(ctx context.Context, paths ...string) error {
	if len(paths) == 0 {
		return nil
	}
	return r.write(ctx, func() error {
		_, err := r.head(ctx)
		args := []string{"--literal-pathspecs", "restore", "--staged", "--"}
		if errors.Is(err, ErrNoCommits) {
			args = []string{"--literal-pathspecs", "rm", "--cached", "-rf", "--"}
		} else if err != nil {
			return err
		}
		_, err = r.run(ctx, append(args, paths...)...)
		return err
	})
}
