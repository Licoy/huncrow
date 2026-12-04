package remotessh

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"

	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/settings"
)

var _ format.RemoteRunner = (*FormatRunner)(nil)

// FormatRunner adapts a remote Session to format.RemoteRunner, executing
// external formatters on huncrow-remote while keeping edit diffing client-side.
// FormatRunner is safe for concurrent use.
type FormatRunner struct {
	session    *Session
	wsHandleID string
}

// FormatRunner returns a format.RemoteRunner bound to wsHandleID on this Session.
func (s *Session) FormatRunner(wsHandleID string) *FormatRunner {
	return &FormatRunner{
		session:    s,
		wsHandleID: wsHandleID,
	}
}

// Look implements format.RemoteRunner.
func (r *FormatRunner) Look(ctx context.Context, workspaceRoot string, f settings.Formatter) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.FormatLookResult
	err := r.session.Call(ctx, remoteproto.MethodFormatLook, remoteproto.FormatLookParams{
		WorkspaceID: r.session.resolveWorkspaceID(r.wsHandleID),
		Workspace:   workspaceRoot,
		Formatter:   formatterToDTO(f),
	}, &res)
	if err != nil {
		if errors.Is(err, remoteproto.ErrNotFound) {
			return "", fmt.Errorf("%w: %w", exec.ErrNotFound, err)
		}
		return "", err
	}
	return res.Path, nil
}

// Run implements format.RemoteRunner.
func (r *FormatRunner) Run(ctx context.Context, job format.Job) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dto := formatterToDTO(job.Formatter)
	var res remoteproto.FormatRunResult
	err := r.session.Call(ctx, remoteproto.MethodFormatRun, remoteproto.FormatRunParams{
		WorkspaceID:  r.session.resolveWorkspaceID(r.wsHandleID),
		Name:         job.Name,
		Formatter:    &dto,
		Path:         job.Path,
		Workspace:    job.Workspace,
		Text:         job.Text,
		TabSize:      job.TabSize,
		InsertSpaces: job.InsertSpaces,
		EnvList:      slices.Clone(job.Env),
	}, &res)
	if err != nil {
		if errors.Is(err, remoteproto.ErrNotFound) {
			return "", &format.RunError{
				Name:     job.Name,
				ExitCode: -1,
				Err:      fmt.Errorf("%w: %w", exec.ErrNotFound, err),
			}
		}
		return "", err
	}
	if res.EmptyOutput {
		return "", &format.RunError{
			Name:     job.Name,
			ExitCode: res.ExitCode,
			Stderr:   string(res.Stderr),
			Err:      format.ErrEmptyOutput,
		}
	}
	if res.ExitCode != 0 || res.Error != "" {
		cause := error(nil)
		if res.Error != "" {
			cause = errors.New(res.Error)
		} else {
			cause = fmt.Errorf("exit status %d", res.ExitCode)
		}
		return "", &format.RunError{
			Name:     job.Name,
			ExitCode: res.ExitCode,
			Stderr:   string(res.Stderr),
			Err:      cause,
		}
	}
	return res.Text, nil
}

func formatterToDTO(f settings.Formatter) remoteproto.FormatterDTO {
	var env map[string]string
	if len(f.Env) > 0 {
		env = maps.Clone(f.Env)
	}
	return remoteproto.FormatterDTO{
		Command:   slices.Clone(f.Command),
		Languages: slices.Clone(f.Languages),
		FileTypes: slices.Clone(f.FileTypes),
		Env:       env,
		Input:     f.Input,
		Disabled:  f.Disabled,
	}
}
