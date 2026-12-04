package gitx

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrUnresolved indicates the index still has unresolved conflicts.
	ErrUnresolved = errors.New("gitx: conflicts remain unresolved")
	// ErrNoOperation indicates no supported Git operation is in progress.
	ErrNoOperation = errors.New("gitx: no operation is in progress")
)

// Continue resumes the current operation without opening an editor. A non-empty
// message replaces the current merge, cherry-pick, or revert message.
// ErrUnresolved also identifies a conflict at a later stop in the operation.
func (r *Repo) Continue(ctx context.Context, message string) error {
	return r.runOperationAction(ctx, "--continue", message)
}

// Abort cancels the current operation and lets Git restore its starting state.
func (r *Repo) Abort(ctx context.Context) error {
	return r.runOperationAction(ctx, "--abort", "")
}

// Skip discards the current rebase, cherry-pick, or revert step and resumes it.
func (r *Repo) Skip(ctx context.Context) error {
	return r.runOperationAction(ctx, "--skip", "")
}

func (r *Repo) runOperationAction(ctx context.Context, action, message string) error {
	return r.write(ctx, func() (err error) {
		fsys, err := r.openOperationFS(ctx)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, fsys.close()) }()
		state, err := readOperationState(fsys)
		if err != nil {
			return err
		}
		if state.kind == OpNone {
			return ErrNoOperation
		}
		if action == "--continue" {
			if unmerged, err := r.hasUnmerged(ctx); err != nil {
				return err
			} else if unmerged {
				return ErrUnresolved
			}
		}
		return r.executeOperationAction(ctx, fsys, operationAction{state, action, message})
	})
}

type operationAction struct {
	state operationState
	flag  string
	msg   string
}

func (r *Repo) executeOperationAction(ctx context.Context, fsys operationFS, action operationAction) error {
	options := commandOptions{env: []string{"GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true"}}
	if action.state.kind == OpMerge {
		switch action.flag {
		case "--continue":
			return r.commitOperation(ctx, options, action.msg)
		case "--skip":
			return errors.New("gitx: cannot skip a merge")
		}
	}
	if action.flag == "--continue" && action.msg != "" && action.state.pickHead != "" {
		// A manual commit preserves the rest of Git's sequence and replaces the
		// current message without changing the sequence's own state files.
		if err := r.commitOperation(ctx, options, action.msg); err != nil {
			return err
		}
		todo, err := fsys.marker("sequencer/todo")
		if err != nil || !todo {
			return err // Git removes the todo after the final commit.
		}
	}
	_, err := r.runWith(ctx, options, operationCommand(action.state.kind), action.flag)
	if err == nil || action.flag == "--abort" || ctx.Err() != nil {
		return err
	}
	unmerged, checkErr := r.hasUnmerged(ctx)
	if unmerged {
		return fmt.Errorf("%w: %w", ErrUnresolved, err)
	}
	return errors.Join(err, checkErr)
}

func (r *Repo) commitOperation(ctx context.Context, options commandOptions, message string) error {
	args := []string{"commit", "--no-edit"}
	if message != "" {
		options.stdin = strings.NewReader(message)
		args = []string{"commit", "-F", "-"}
	}
	_, err := r.runWith(ctx, options, args...)
	return err
}

func (r *Repo) hasUnmerged(ctx context.Context) (bool, error) {
	out, err := r.run(ctx, "ls-files", "--unmerged", "-z")
	return len(out) != 0, err
}

func operationCommand(kind OperationKind) string {
	switch kind {
	case OpMerge:
		return "merge"
	case OpRebase:
		return "rebase"
	case OpCherryPick:
		return "cherry-pick"
	case OpRevert:
		return "revert"
	default:
		panic("missing Git operation command")
	}
}
