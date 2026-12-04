package remotessh

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/remoteproto"
)

var (
	_ gitx.RemoteBackend    = (*GitBackend)(nil)
	_ gitx.RemoteWatcher    = (*GitBackend)(nil)
	_ gitx.RemoteTempWriter = (*GitBackend)(nil)
)

// GitBackend adapts a remote Session to gitx.RemoteBackend, gitx.RemoteWatcher,
// and gitx.RemoteTempWriter so gitx.Git and gitx.Repo operate natively over SSH.
// GitBackend is safe for concurrent use.
type GitBackend struct {
	session    *Session
	wsHandleID string
}

// GitBackend returns a *GitBackend bound to wsHandleID on this Session.
func (s *Session) GitBackend(wsHandleID string) *GitBackend {
	return &GitBackend{
		session:    s,
		wsHandleID: wsHandleID,
	}
}

// Git detects Git on the remote host via gitx.DetectRemoteContext and returns a
// remote-backed gitx.Git handle for wsHandleID.
func (s *Session) Git(ctx context.Context, wsHandleID string) (gitx.Git, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	authority := s.Authority()
	if authority == "" {
		authority = "remote"
	}
	return gitx.DetectRemoteContext(ctx, authority, s.GitBackend(wsHandleID))
}

func (b *GitBackend) authority() string {
	if auth := b.session.Authority(); auth != "" {
		return auth
	}
	return "remote"
}

func (b *GitBackend) remoteWorkspaceID() string {
	return b.session.resolveWorkspaceID(b.wsHandleID)
}

// Version implements gitx.RemoteBackend.
func (b *GitBackend) Version(ctx context.Context) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.GitVersionResult
	err := b.session.Call(ctx, remoteproto.MethodGitVersion, remoteproto.GitVersionParams{
		WorkspaceID: b.remoteWorkspaceID(),
	}, &res)
	if err != nil {
		if errors.Is(err, remoteproto.ErrNotFound) {
			return "", fmt.Errorf("%w: %w", gitx.ErrGitMissing, fmt.Errorf("%w: %w", exec.ErrNotFound, err))
		}
		if errors.Is(err, remoteproto.ErrUnavailable) {
			return "", fmt.Errorf("%w: %w", gitx.ErrGitTooOld, err)
		}
		return "", err
	}
	return res.Version, nil
}

// InspectWorkspace implements gitx.RemoteBackend.
func (b *GitBackend) InspectWorkspace(ctx context.Context, workspacePath string) (gitx.WorkspaceIdentity, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.GitInspectWorkspaceResult
	err := b.session.Call(ctx, remoteproto.MethodGitInspectWorkspace, remoteproto.GitInspectWorkspaceParams{
		WorkspaceID: b.remoteWorkspaceID(),
		Path:        workspacePath,
	}, &res)
	if err != nil {
		return gitx.WorkspaceIdentity{}, err
	}
	return protoGitIdentityToGitx(res.Identity, b.authority()), nil
}

// DiscoverRepositories implements gitx.RemoteBackend.
func (b *GitBackend) DiscoverRepositories(ctx context.Context, trusted gitx.WorkspaceIdentity, opts gitx.DiscoverOptions) (gitx.Discovery, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	authority := trusted.RemoteAuthority
	if authority == "" {
		authority = b.authority()
	}
	var res remoteproto.GitDiscoverRepositoriesResult
	err := b.session.Call(ctx, remoteproto.MethodGitDiscoverRepositories, remoteproto.GitDiscoverRepositoriesParams{
		WorkspaceID: b.remoteWorkspaceID(),
		Trusted:     gitxIdentityToProto(trusted, authority),
		Options: remoteproto.GitDiscoverOptionsDTO{
			MaxDepth:   opts.MaxDepth,
			Submodules: opts.Submodules,
			Ignored:    slices.Clone(opts.Ignored),
			Limit:      opts.Limit,
		},
	}, &res)
	if err != nil {
		if errors.Is(err, remoteproto.ErrConflict) {
			return gitx.Discovery{}, fmt.Errorf("%w: %w", gitx.ErrWorkspaceChanged, err)
		}
		return gitx.Discovery{}, err
	}
	repos := make([]gitx.DiscoveredRepo, len(res.Repos))
	for i, dto := range res.Repos {
		repos[i] = gitx.DiscoveredRepo{
			Kind:         gitx.RepoKind(dto.Kind),
			Root:         dto.Root,
			Rel:          dto.Rel,
			Parent:       dto.Parent,
			Name:         dto.Name,
			Initialized:  dto.Initialized,
			NeedsConsent: dto.NeedsConsent,
			Identity:     protoGitIdentityToGitx(dto.Identity, authority),
		}
	}
	return gitx.Discovery{
		Repos:     repos,
		Truncated: res.Truncated,
	}, nil
}

// RunCommand implements gitx.RemoteBackend. Context cancellation is propagated
// to huncrow-remote via $/cancelRequest so the remote git process group is stopped.
func (b *GitBackend) RunCommand(ctx context.Context, cmd gitx.RemoteCommand) (gitx.RemoteCommandResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.GitRunCommandResult
	err := b.session.Call(ctx, remoteproto.MethodGitRunCommand, remoteproto.GitRunCommandParams{
		WorkspaceID: b.remoteWorkspaceID(),
		Dir:         cmd.Dir,
		Args:        slices.Clone(cmd.Args),
		Env:         slices.Clone(cmd.Env),
		Stdin:       cmd.Stdin,
	}, &res)
	if err != nil {
		return gitx.RemoteCommandResult{}, err
	}
	return gitx.RemoteCommandResult{
		Stdout:   res.Stdout,
		Stderr:   res.Stderr,
		ExitCode: res.ExitCode,
	}, nil
}

// ReadFile implements gitx.RemoteBackend.
func (b *GitBackend) ReadFile(ctx context.Context, filePath string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.GitReadFileResult
	err := b.session.Call(ctx, remoteproto.MethodGitReadFile, remoteproto.GitReadFileParams{
		WorkspaceID: b.remoteWorkspaceID(),
		Path:        filePath,
	}, &res)
	if err != nil {
		return nil, err
	}
	return res.Data, nil
}

// Stat implements gitx.RemoteBackend.
func (b *GitBackend) Stat(ctx context.Context, filePath string) (gitx.RemoteStat, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.GitStatResult
	err := b.session.Call(ctx, remoteproto.MethodGitStat, remoteproto.GitStatParams{
		WorkspaceID: b.remoteWorkspaceID(),
		Path:        filePath,
	}, &res)
	if err != nil {
		return gitx.RemoteStat{}, err
	}
	return gitx.RemoteStat{
		Exists:    res.Exists,
		IsDir:     res.IsDir,
		IsRegular: res.IsRegular,
		Size:      res.Size,
	}, nil
}

// ResolvePath implements gitx.RemoteBackend.
func (b *GitBackend) ResolvePath(ctx context.Context, filePath string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.GitResolvePathResult
	err := b.session.Call(ctx, remoteproto.MethodGitResolvePath, remoteproto.GitResolvePathParams{
		WorkspaceID: b.remoteWorkspaceID(),
		Path:        filePath,
	}, &res)
	if err != nil {
		return "", err
	}
	return res.Path, nil
}

// WriteTemp implements gitx.RemoteTempWriter.
func (b *GitBackend) WriteTemp(ctx context.Context, dir, pattern string, data []byte) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.GitWriteTempResult
	err := b.session.Call(ctx, remoteproto.MethodGitWriteTemp, remoteproto.GitWriteTempParams{
		WorkspaceID: b.remoteWorkspaceID(),
		Dir:         dir,
		Pattern:     pattern,
		Data:        data,
	}, &res)
	if err != nil {
		return "", err
	}
	return res.Path, nil
}

// Remove implements gitx.RemoteTempWriter.
func (b *GitBackend) Remove(ctx context.Context, filePath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return b.session.Call(ctx, remoteproto.MethodGitRemove, remoteproto.GitRemoveParams{
		WorkspaceID: b.remoteWorkspaceID(),
		Path:        filePath,
	}, nil)
}

// WatchGitDir implements gitx.RemoteWatcher, subscribing to remote .git
// directory changes until ctx is canceled or the Session closes.
func (b *GitBackend) WatchGitDir(ctx context.Context, gitDir string, onChange func()) error {
	if onChange == nil {
		return errors.New("remotessh: WatchGitDir requires a callback")
	}
	return b.WatchDir(ctx, gitDir, func([]string) { onChange() })
}

// WatchDir subscribes to remote .git directory change notifications and passes
// the changed relative paths to onChange until ctx is canceled or the Session closes.
func (b *GitBackend) WatchDir(ctx context.Context, gitDir string, onChange func(paths []string)) error {
	if onChange == nil {
		return errors.New("remotessh: WatchDir requires a callback")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	watchID := "gw-" + strconv.FormatUint(b.session.seq.Add(1), 10)
	sub := &gitWatchSub{
		watchID:    watchID,
		wsHandleID: b.wsHandleID,
		gitDir:     gitDir,
		onChange:   onChange,
		closedCh:   make(chan struct{}),
	}

	b.session.mu.Lock()
	if b.session.closed {
		b.session.mu.Unlock()
		return ErrSessionClosed
	}
	b.session.gitWatches[watchID] = sub
	b.session.mu.Unlock()

	var res remoteproto.GitWatchStartResult
	err := b.session.Call(ctx, remoteproto.MethodGitWatchStart, remoteproto.GitWatchStartParams{
		WorkspaceID: b.remoteWorkspaceID(),
		GitDir:      gitDir,
		WatchID:     watchID,
	}, &res)
	if err != nil {
		b.session.mu.Lock()
		delete(b.session.gitWatches, watchID)
		b.session.mu.Unlock()
		sub.markClosed()
		return err
	}

	go func() {
		select {
		case <-ctx.Done():
			sub.markClosed()
			b.session.mu.Lock()
			delete(b.session.gitWatches, watchID)
			b.session.mu.Unlock()

			stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = b.session.Call(stopCtx, remoteproto.MethodGitWatchStop, remoteproto.GitWatchStopParams{
				WatchID: watchID,
			}, nil)
			cancel()
		case <-sub.closedCh:
		}
	}()
	return nil
}

type gitWatchSub struct {
	watchID    string
	wsHandleID string
	gitDir     string
	onChange   func(paths []string)

	mu       sync.Mutex
	closed   bool
	closedCh chan struct{}
}

func (g *gitWatchSub) deliver(paths []string) {
	g.mu.Lock()
	if g.closed || g.onChange == nil {
		g.mu.Unlock()
		return
	}
	fn := g.onChange
	g.mu.Unlock()
	fn(paths)
}

func (g *gitWatchSub) markClosed() {
	g.mu.Lock()
	if !g.closed {
		g.closed = true
		close(g.closedCh)
	}
	g.mu.Unlock()
}

func (g *gitWatchSub) isClosed() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.closed
}

func (s *Session) restoreGitWatch(ctx context.Context, gw *gitWatchSub) error {
	if gw == nil || gw.isClosed() {
		return nil
	}
	var res remoteproto.GitWatchStartResult
	return s.Call(ctx, remoteproto.MethodGitWatchStart, remoteproto.GitWatchStartParams{
		WorkspaceID: s.resolveWorkspaceID(gw.wsHandleID),
		GitDir:      gw.gitDir,
		WatchID:     gw.watchID,
	}, &res)
}

func gitxIdentityToProto(id gitx.WorkspaceIdentity, authority string) remoteproto.GitWorkspaceIdentityDTO {
	if authority == "" {
		authority = id.RemoteAuthority
	}
	return remoteproto.GitWorkspaceIdentityDTO{
		Workspace:       remoteproto.GitDirectoryIdentityDTO{Path: id.Workspace.Path, File: id.Workspace.File},
		Worktree:        remoteproto.GitDirectoryIdentityDTO{Path: id.Worktree.Path, File: id.Worktree.File},
		GitDir:          remoteproto.GitDirectoryIdentityDTO{Path: id.GitDir.Path, File: id.GitDir.File},
		CommonDir:       remoteproto.GitDirectoryIdentityDTO{Path: id.CommonDir.Path, File: id.CommonDir.File},
		RemoteAuthority: authority,
	}
}

func protoGitIdentityToGitx(dto remoteproto.GitWorkspaceIdentityDTO, fallbackAuthority string) gitx.WorkspaceIdentity {
	authority := dto.RemoteAuthority
	if authority == "" {
		authority = fallbackAuthority
	}
	return gitx.WorkspaceIdentity{
		Workspace:       gitx.DirectoryIdentity{Path: dto.Workspace.Path, File: dto.Workspace.File},
		Worktree:        gitx.DirectoryIdentity{Path: dto.Worktree.Path, File: dto.Worktree.File},
		GitDir:          gitx.DirectoryIdentity{Path: dto.GitDir.Path, File: dto.GitDir.File},
		CommonDir:       gitx.DirectoryIdentity{Path: dto.CommonDir.Path, File: dto.CommonDir.File},
		RemoteAuthority: authority,
	}
}
