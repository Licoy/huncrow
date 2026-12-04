package app

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/search"
	"github.com/Licoy/huncrow/internal/workspace"
)

// remoteSearchBackend adapts remotessh.Session's search and index RPCs to
// search.RemoteBackend. It is safe for concurrent use.
type remoteSearchBackend struct {
	session    *remotessh.Session
	wsHandleID string
}

var _ search.RemoteBackend = (*remoteSearchBackend)(nil)

func newRemoteSearchBackend(sess *remotessh.Session, wb *remotessh.WorkspaceBackend) search.RemoteBackend {
	if sess == nil || wb == nil {
		return nil
	}
	return &remoteSearchBackend{
		session:    sess,
		wsHandleID: wb.HandleID(),
	}
}

func (w *Workbench) remoteSearchBackend() search.RemoteBackend {
	if w.ws == nil || !w.ws.IsRemote() {
		return nil
	}
	return w.remote.searchBackend
}

func (b *remoteSearchBackend) Run(ctx context.Context, _ string, q search.Query, emit func(search.FileResult)) (search.Summary, error) {
	params := remoteproto.SearchRunParams{
		WorkspaceID:    b.wsHandleID,
		Pattern:        q.Pattern,
		Regex:          q.Regex,
		CaseSensitive:  q.CaseSensitive,
		WholeWord:      q.WholeWord,
		Include:        q.Include,
		Exclude:        q.Exclude,
		UseIgnoreFiles: q.UseIgnoreFiles,
		MaxResults:     q.MaxResults,
		MaxFileSize:    q.MaxFileSize,
		WorkspaceOnly:  q.WorkspaceOnly,
		Overlay:        q.Overlay,
	}
	sum, err := b.session.SearchRun(ctx, params, func(n remoteproto.SearchResultNotification) {
		if emit == nil {
			return
		}
		matches := make([]search.Match, len(n.Matches))
		for i, m := range n.Matches {
			matches[i] = search.Match{
				Line:       m.Line,
				Col:        m.Col,
				Len:        m.Len,
				Preview:    m.Preview,
				PreviewCol: m.PreviewCol,
			}
		}
		emit(search.FileResult{
			Path:    n.Path,
			Matches: matches,
			Stamp: document.Stamp{
				Size:            n.Stamp.Size,
				ModTime:         n.Stamp.ModTime,
				Sum:             [32]byte(n.Stamp.Sum),
				WorkspaceTarget: n.Stamp.Target,
			},
		})
	})
	return search.Summary{
		Files:     sum.Files,
		Matches:   sum.Matches,
		Searched:  sum.Searched,
		Truncated: sum.Truncated,
		Duration:  time.Duration(sum.DurationMs) * time.Millisecond,
	}, err
}

func (b *remoteSearchBackend) Replace(ctx context.Context, _ string, q search.Query, repl string, targets []search.ReplaceTarget) (search.ReplaceSummary, error) {
	dtoTargets := make([]remoteproto.SearchReplaceTargetDTO, len(targets))
	for i, t := range targets {
		dtoTargets[i] = remoteproto.SearchReplaceTargetDTO{
			Path: t.Path,
			Stamp: remoteproto.FileStampDTO{
				Size:    t.Stamp.Size,
				ModTime: t.Stamp.ModTime,
				Sum:     remoteproto.SHA256(t.Stamp.Sum),
				Target:  t.Stamp.WorkspaceTarget,
			},
		}
	}
	res, err := b.session.SearchReplace(ctx, remoteproto.SearchReplaceParams{
		WorkspaceID:   b.wsHandleID,
		Pattern:       q.Pattern,
		Regex:         q.Regex,
		CaseSensitive: q.CaseSensitive,
		WholeWord:     q.WholeWord,
		MaxFileSize:   q.MaxFileSize,
		Replacement:   repl,
		Targets:       dtoTargets,
	})
	skipped := make([]search.Skipped, len(res.Skipped))
	for i, sk := range res.Skipped {
		skipped[i] = search.Skipped{
			Path:   sk.Path,
			Reason: mapRemoteSearchSkipError(sk),
		}
	}
	return search.ReplaceSummary{
		Files:        res.Files,
		Replacements: res.Replacements,
		Skipped:      skipped,
	}, err
}

func (b *remoteSearchBackend) IndexSnapshot(ctx context.Context, _ string, o search.IndexOptions) ([]string, bool, error) {
	res, err := b.session.IndexSnapshot(ctx, remoteproto.IndexSnapshotParams{
		WorkspaceID:    b.wsHandleID,
		Exclude:        o.Exclude,
		UseIgnoreFiles: o.UseIgnoreFiles,
		WorkspaceOnly:  o.WorkspaceOnly,
		MaxFiles:       o.MaxFiles,
	})
	if err != nil {
		return nil, false, err
	}
	return res.Files, res.Truncated, nil
}

func mapRemoteSearchSkipError(sk remoteproto.SearchSkippedDTO) error {
	switch sk.Code {
	case remoteproto.CodeConflict:
		return document.ErrConflict
	case remoteproto.CodeReadOnly:
		return document.ErrReadOnly
	case remoteproto.CodeNotFound:
		return fs.ErrNotExist
	case remoteproto.CodePermission:
		return fs.ErrPermission
	case remoteproto.CodeOutsideWorkspace:
		return workspace.ErrOutsideWorkspace
	default:
		if sk.Reason != "" {
			return errors.New(sk.Reason)
		}
		return errors.New(string(sk.Code))
	}
}
