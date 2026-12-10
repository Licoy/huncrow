package main

import (
	"context"
	"encoding/json"
	"path/filepath"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/search"
)

func (cs *clientSession) handleSearchRun(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.SearchRunParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode search/run: %v", err)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return nil, err
	}

	q := search.Query{
		Workspace:      sess.ws,
		Pattern:        p.Pattern,
		Regex:          p.Regex,
		CaseSensitive:  p.CaseSensitive,
		WholeWord:      p.WholeWord,
		Include:        p.Include,
		Exclude:        p.Exclude,
		UseIgnoreFiles: p.UseIgnoreFiles,
		MaxResults:     p.MaxResults,
		MaxFileSize:    p.MaxFileSize,
		// Restricted workspaces never read ignore rules outside the workspace or invoke git.
		WorkspaceOnly: p.WorkspaceOnly || sess.restricted,
		Overlay:       p.Overlay,
	}

	summary, err := search.Run(ctx, sess.ws.Root(), q, func(res search.FileResult) {
		matches := make([]remoteproto.SearchMatchDTO, len(res.Matches))
		for i, m := range res.Matches {
			matches[i] = remoteproto.SearchMatchDTO{
				Line:       m.Line,
				Col:        m.Col,
				Len:        m.Len,
				Preview:    m.Preview,
				PreviewCol: m.PreviewCol,
			}
		}
		_ = cs.rpc.Notify(ctx, remoteproto.NotifySearchResult, remoteproto.SearchResultNotification{
			WorkspaceID: sess.id,
			SearchID:    p.SearchID,
			Path:        res.Path,
			Matches:     matches,
			Stamp:       stampToDTO(res.Stamp),
		})
	})
	if err != nil {
		return nil, mapFSError(err)
	}

	return remoteproto.SearchSummaryResult{
		Files:      summary.Files,
		Matches:    summary.Matches,
		Searched:   summary.Searched,
		Skipped:    summary.Skipped,
		Truncated:  summary.Truncated,
		DurationMs: summary.Duration.Milliseconds(),
	}, nil
}

func (cs *clientSession) handleSearchReplace(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.SearchReplaceParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode search/replace: %v", err)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return nil, err
	}

	q := search.Query{
		Workspace:     sess.ws,
		Pattern:       p.Pattern,
		Regex:         p.Regex,
		CaseSensitive: p.CaseSensitive,
		WholeWord:     p.WholeWord,
		MaxFileSize:   p.MaxFileSize,
		WorkspaceOnly: sess.restricted,
	}

	targets := make([]search.ReplaceTarget, len(p.Targets))
	for i, t := range p.Targets {
		targets[i] = search.ReplaceTarget{
			Path:  t.Path,
			Stamp: dtoToStamp(t.Stamp),
		}
	}

	summary, err := search.Replace(ctx, sess.ws.Root(), q, p.Replacement, targets)
	if err != nil {
		return nil, mapFSError(err)
	}

	skipped := make([]remoteproto.SearchSkippedDTO, len(summary.Skipped))
	for i, sk := range summary.Skipped {
		mapped := mapFSError(sk.Reason)
		skipped[i] = remoteproto.SearchSkippedDTO{
			Path:   sk.Path,
			Code:   remoteproto.ErrorCodeOf(mapped),
			Reason: sk.Reason.Error(),
		}
	}

	return remoteproto.SearchReplaceResult{
		Files:        summary.Files,
		Replacements: summary.Replacements,
		Skipped:      skipped,
	}, nil
}

func (cs *clientSession) handleIndexSnapshot(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.IndexSnapshotParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode index/snapshot: %v", err)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return nil, err
	}

	ix := search.NewIndex(sess.ws.Root(), search.IndexOptions{
		Workspace:      sess.ws,
		Exclude:        p.Exclude,
		UseIgnoreFiles: p.UseIgnoreFiles,
		WorkspaceOnly:  p.WorkspaceOnly || sess.restricted,
		MaxFiles:       p.MaxFiles,
	})
	if err := ix.Refresh(ctx); err != nil {
		return nil, mapFSError(err)
	}

	matches := ix.Find("", 0)
	files := make([]string, len(matches))
	for i, m := range matches {
		files[i] = m.Path
	}
	return remoteproto.IndexSnapshotResult{
		Root:      sess.ws.Root(),
		Files:     files,
		Truncated: ix.Truncated(),
	}, nil
}

func stampToDTO(s document.Stamp) remoteproto.FileStampDTO {
	return remoteproto.FileStampDTO{
		Size:    s.Size,
		ModTime: s.ModTime.UTC(),
		Sum:     remoteproto.SHA256(s.Sum),
		Target:  filepath.ToSlash(s.WorkspaceTarget),
	}
}

func dtoToStamp(d remoteproto.FileStampDTO) document.Stamp {
	return document.Stamp{
		Size:            d.Size,
		ModTime:         d.ModTime,
		Sum:             [32]byte(d.Sum),
		WorkspaceTarget: filepath.FromSlash(d.Target),
	}
}
