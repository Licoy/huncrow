package remotessh

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/search"
)

var _ search.RemoteBackend = (*SearchBackend)(nil)

// SearchBackend adapts a remote Session to search.RemoteBackend so search.Run,
// search.Replace, and search.Index execute natively on huncrow-remote.
// SearchBackend is safe for concurrent use.
type SearchBackend struct {
	session    *Session
	wsHandleID string
}

// SearchBackend returns a search.RemoteBackend bound to wsHandleID on this Session.
func (s *Session) SearchBackend(wsHandleID string) *SearchBackend {
	return &SearchBackend{
		session:    s,
		wsHandleID: wsHandleID,
	}
}

// Run implements search.RemoteBackend.
func (b *SearchBackend) Run(ctx context.Context, _ string, q search.Query, emit func(search.FileResult)) (search.Summary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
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
	var deliver func(remoteproto.SearchResultNotification)
	if emit != nil {
		deliver = func(n remoteproto.SearchResultNotification) {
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
				Stamp:   protoStampToDocument(n.Stamp),
			})
		}
	}
	res, err := b.session.SearchRun(ctx, params, deliver)
	if err != nil {
		return search.Summary{}, err
	}
	return search.Summary{
		Files:     res.Files,
		Matches:   res.Matches,
		Searched:  res.Searched,
		Skipped:   res.Skipped,
		Truncated: res.Truncated,
		Duration:  time.Duration(res.DurationMs) * time.Millisecond,
	}, nil
}

// Replace implements search.RemoteBackend.
func (b *SearchBackend) Replace(ctx context.Context, _ string, q search.Query, repl string, targets []search.ReplaceTarget) (search.ReplaceSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dtoTargets := make([]remoteproto.SearchReplaceTargetDTO, len(targets))
	for i, t := range targets {
		dtoTargets[i] = remoteproto.SearchReplaceTargetDTO{
			Path:  t.Path,
			Stamp: documentStampToProto(t.Stamp),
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
	if err != nil {
		return search.ReplaceSummary{}, err
	}
	skipped := make([]search.Skipped, len(res.Skipped))
	for i, sk := range res.Skipped {
		skipped[i] = search.Skipped{
			Path:   sk.Path,
			Reason: mapSearchSkippedError(sk.Code, sk.Reason),
		}
	}
	return search.ReplaceSummary{
		Files:        res.Files,
		Replacements: res.Replacements,
		Skipped:      skipped,
	}, nil
}

// IndexSnapshot implements search.RemoteBackend.
func (b *SearchBackend) IndexSnapshot(ctx context.Context, _ string, o search.IndexOptions) ([]string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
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

func documentStampToProto(s document.Stamp) remoteproto.FileStampDTO {
	return remoteproto.FileStampDTO{
		Size:    s.Size,
		ModTime: s.ModTime.UTC(),
		Sum:     remoteproto.SHA256(s.Sum),
		Target:  s.WorkspaceTarget,
	}
}

func protoStampToDocument(d remoteproto.FileStampDTO) document.Stamp {
	return document.Stamp{
		Size:            d.Size,
		ModTime:         d.ModTime,
		Sum:             [32]byte(d.Sum),
		WorkspaceTarget: d.Target,
	}
}

func mapSearchSkippedError(code remoteproto.ErrorCode, reason string) error {
	base := remoteproto.NewRPCError(code, reason)
	switch code {
	case remoteproto.CodeConflict:
		return errors.Join(document.ErrConflict, translateRPCError(base))
	case remoteproto.CodeReadOnly:
		return errors.Join(document.ErrReadOnly, translateRPCError(base))
	case remoteproto.CodeNotFound:
		return errors.Join(os.ErrNotExist, translateRPCError(base))
	case remoteproto.CodePermission:
		return errors.Join(os.ErrPermission, translateRPCError(base))
	case remoteproto.CodeNotRegular:
		return errors.Join(document.ErrNotText, translateRPCError(base))
	default:
		return translateRPCError(base)
	}
}
