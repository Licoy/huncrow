package format

import (
	"context"
	"errors"
	"fmt"

	"github.com/Licoy/huncrow/internal/settings"
)

// RemoteRunner executes external formatters on a remote host while keeping
// edit computation (format.Edits) on the client. Implementations must be safe
// for concurrent use.
type RemoteRunner interface {
	Look(ctx context.Context, workspace string, f settings.Formatter) (string, error)
	Run(ctx context.Context, job Job) (string, error)
}

// LookRemote resolves a formatter executable using remote when non-nil.
func LookRemote(ctx context.Context, remote RemoteRunner, workspace string, f settings.Formatter) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if remote == nil {
		return "", errors.New("format: remote runner is nil")
	}
	if field, err := f.Validate(); err != nil {
		return "", fmt.Errorf("invalid %s: %w", field, err)
	}
	return remote.Look(ctx, workspace, f)
}
