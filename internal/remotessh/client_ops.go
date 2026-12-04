package remotessh

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

// ListDirs lists subdirectories inside dir on the remote host for the remote
// folder picker. When dir is empty, the remote user's HomeDir (or "/") is used.
func (s *Session) ListDirs(ctx context.Context, dir string) ([]remoteproto.FSEntry, error) {
	entries, err := s.ListEntries(ctx, dir)
	if err != nil {
		return nil, err
	}
	dirs := make([]remoteproto.FSEntry, 0, len(entries))
	for _, e := range entries {
		if e.IsDir {
			dirs = append(dirs, e)
		}
	}
	return dirs, nil
}

// ListEntries lists all files and subdirectories inside dir on the remote host
// without retaining a persistent workspace session on the daemon.
func (s *Session) ListEntries(ctx context.Context, dir string) ([]remoteproto.FSEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	target := strings.TrimSpace(dir)
	if target == "" {
		target = s.HomeDir()
	}
	if target == "" {
		target = "/"
	}

	var opened remoteproto.WorkspaceOpenResult
	if err := s.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{
		Root:       target,
		Restricted: true,
	}, &opened); err != nil {
		return nil, err
	}
	defer func() {
		_ = s.callBestEffortCloseWorkspace(opened.WorkspaceID)
	}()

	var listed remoteproto.ListResult
	if err := s.Call(ctx, remoteproto.MethodFSList, remoteproto.ListParams{
		WorkspaceID: opened.WorkspaceID,
		Dir:         opened.Root,
	}, &listed); err != nil {
		return nil, err
	}
	return listed.Entries, nil
}

// DetectShells discovers available shells on the remote host.
func (s *Session) DetectShells(ctx context.Context, workspaceID string) ([]remoteproto.ShellInfoDTO, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.DetectShellsResult
	if err := s.Call(ctx, remoteproto.MethodTermDetectShell, remoteproto.DetectShellsParams{
		WorkspaceID: s.resolveWorkspaceID(workspaceID),
	}, &res); err != nil {
		return nil, err
	}
	return res.Shells, nil
}

// ResolveLink resolves a terminal file/line link on the remote host.
func (s *Session) ResolveLink(ctx context.Context, params remoteproto.ResolveLinkParams) (remoteproto.ResolveLinkResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params.WorkspaceID = s.resolveWorkspaceID(params.WorkspaceID)
	var res remoteproto.ResolveLinkResult
	if err := s.Call(ctx, remoteproto.MethodTermResolveLink, params, &res); err != nil {
		return remoteproto.ResolveLinkResult{}, err
	}
	return res, nil
}

// ResolveEnv resolves the remote login shell environment.
// When workspaceID refers to a restricted workspace, huncrow-remote rejects with
// remoteproto.ErrRestricted.
func (s *Session) ResolveEnv(ctx context.Context, workspaceID string, timeout time.Duration) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.EnvResolveResult
	if err := s.Call(ctx, remoteproto.MethodEnvResolve, remoteproto.EnvResolveParams{
		WorkspaceID: s.resolveWorkspaceID(workspaceID),
		TimeoutMs:   int(timeout.Milliseconds()),
	}, &res); err != nil {
		return nil, err
	}
	return res.Env, nil
}

// SearchRun executes a remote workspace text search and delivers per-file
// SearchResultNotification messages to emit before returning the summary.
func (s *Session) SearchRun(
	ctx context.Context,
	params remoteproto.SearchRunParams,
	emit func(remoteproto.SearchResultNotification),
) (remoteproto.SearchSummaryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rpc, err := s.activeRPC()
	if err != nil {
		return remoteproto.SearchSummaryResult{}, err
	}

	params.WorkspaceID = s.resolveWorkspaceID(params.WorkspaceID)
	if params.SearchID == "" {
		params.SearchID = "srch-" + strconv.FormatUint(s.seq.Add(1), 10)
	}

	sub := &searchSubscription{
		emit:   emit,
		notify: make(chan struct{}, 1),
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return remoteproto.SearchSummaryResult{}, ErrSessionClosed
	}
	s.searches[params.SearchID] = sub
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.searches, params.SearchID)
		s.mu.Unlock()
	}()

	var summary remoteproto.SearchSummaryResult
	if err := rpc.Call(ctx, remoteproto.MethodSearchRun, params, &summary); err != nil {
		return remoteproto.SearchSummaryResult{}, translateRPCError(err)
	}
	// Wait for any already-queued search/result notifications on rpc.notifyLoop
	// to finish delivering before removing the subscription.
	sub.waitCount(ctx, summary.Files, rpc.Done())
	return summary, nil
}

// SearchReplace runs an optimistic-concurrency remote search-and-replace across targets.
func (s *Session) SearchReplace(ctx context.Context, params remoteproto.SearchReplaceParams) (remoteproto.SearchReplaceResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params.WorkspaceID = s.resolveWorkspaceID(params.WorkspaceID)
	var res remoteproto.SearchReplaceResult
	if err := s.Call(ctx, remoteproto.MethodSearchReplace, params, &res); err != nil {
		return remoteproto.SearchReplaceResult{}, err
	}
	return res, nil
}

// IndexSnapshot fetches a snapshot of indexed workspace file paths from the remote host.
func (s *Session) IndexSnapshot(ctx context.Context, params remoteproto.IndexSnapshotParams) (remoteproto.IndexSnapshotResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params.WorkspaceID = s.resolveWorkspaceID(params.WorkspaceID)
	var res remoteproto.IndexSnapshotResult
	if err := s.Call(ctx, remoteproto.MethodIndexSnapshot, params, &res); err != nil {
		return remoteproto.IndexSnapshotResult{}, err
	}
	return res, nil
}

// SetRestricted toggles restricted mode for an open workspace (addressed by
// handle ID or current remote workspace ID) while keeping the handle ID and any
// active watch subscription intact.
func (s *Session) SetRestricted(ctx context.Context, wsID string, restricted bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrSessionClosed
	}
	wb := s.workspaces[wsID]
	if wb == nil {
		wb = s.wsByRemoteID[wsID]
	}
	s.mu.Unlock()
	if wb == nil {
		return fmt.Errorf("remotessh: workspace %q not found: %w", wsID, osErrNotExist())
	}
	return wb.setRestricted(ctx, restricted)
}
