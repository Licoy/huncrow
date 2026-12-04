package search

import (
	"context"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

// RemoteBackend delegates workspace text search, replace, and file-index
// snapshotting to a remote host (such as huncrow-remote over SSH).
// Implementations must be safe for concurrent use.
type RemoteBackend interface {
	Run(ctx context.Context, root string, q Query, emit func(FileResult)) (Summary, error)
	Replace(ctx context.Context, root string, q Query, repl string, targets []ReplaceTarget) (ReplaceSummary, error)
	IndexSnapshot(ctx context.Context, root string, o IndexOptions) (paths []string, truncated bool, err error)
}

func resolvePathStyle(explicit fsutil.PathStyle, ws *workspace.Workspace) fsutil.PathStyle {
	if explicit.IsPOSIX() {
		return explicit
	}
	if ws != nil {
		return ws.Style()
	}
	return fsutil.LocalStyle()
}
