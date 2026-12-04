package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"path"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// RemoteCommand describes a Git CLI invocation executed on a remote host.
// Treat slices as immutable when sharing between goroutines.
type RemoteCommand struct {
	Dir   string
	Args  []string
	Env   []string
	Stdin []byte
}

// RemoteCommandResult holds the exit status and captured streams from a remote Git command.
// Treat byte slices as immutable when sharing between goroutines.
type RemoteCommandResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// RemoteStat describes minimal remote file metadata needed by Git helpers.
// RemoteStat is a value type safe to copy and share across goroutines.
type RemoteStat struct {
	Exists    bool
	IsDir     bool
	IsRegular bool
	Size      int64
}

// RemoteBackend delegates Git discovery, workspace inspection, command
// execution, and remote .git/worktree file access to a remote host (such as
// huncrow-remote over SSH). Implementations must be safe for concurrent use.
type RemoteBackend interface {
	Version(ctx context.Context) (string, error)
	InspectWorkspace(ctx context.Context, workspacePath string) (WorkspaceIdentity, error)
	DiscoverRepositories(ctx context.Context, trusted WorkspaceIdentity, opts DiscoverOptions) (Discovery, error)
	RunCommand(ctx context.Context, cmd RemoteCommand) (RemoteCommandResult, error)
	ReadFile(ctx context.Context, path string) ([]byte, error)
	Stat(ctx context.Context, path string) (RemoteStat, error)
	ResolvePath(ctx context.Context, path string) (string, error)
}

// RemoteWatcher is an optional RemoteBackend extension for subscribing to
// remote .git metadata directory changes.
type RemoteWatcher interface {
	WatchGitDir(ctx context.Context, gitDir string, onChange func()) error
}

// RemoteTempWriter is an optional RemoteBackend extension for creating and
// cleaning up temporary files or discard backups on the remote host.
type RemoteTempWriter interface {
	WriteTemp(ctx context.Context, dir, pattern string, data []byte) (string, error)
	Remove(ctx context.Context, path string) error
}

// RemoteExitError reports a non-zero exit code from a remote Git command.
// Treat Stderr as immutable when sharing the error between goroutines.
type RemoteExitError struct {
	Code   int
	Stderr []byte
}

func (e *RemoteExitError) Error() string {
	return fmt.Sprintf("exit status %d", e.Code)
}

// ExitCode returns the remote process exit code.
func (e *RemoteExitError) ExitCode() int { return e.Code }

func exitInfo(err error) (code int, stderr []byte, ok bool) {
	if exit, matched := errors.AsType[*exec.ExitError](err); matched {
		return exit.ExitCode(), exit.Stderr, true
	}
	if exit, matched := errors.AsType[*RemoteExitError](err); matched {
		return exit.Code, exit.Stderr, true
	}
	return 0, nil, false
}

// DetectRemoteContext checks Git availability and version on a remote host
// backed by remote and returns a configured Git handle.
func DetectRemoteContext(ctx context.Context, authority string, remote RemoteBackend) (Git, error) {
	if err := ctx.Err(); err != nil {
		return Git{}, err
	}
	if remote == nil {
		return Git{}, errors.New("gitx: remote backend is nil")
	}
	if authority == "" {
		return Git{}, errors.New("gitx: remote authority is required")
	}
	rawVersion, err := remote.Version(ctx)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
			return Git{}, fmt.Errorf("%w: %w", ErrGitMissing, err)
		}
		return Git{}, err
	}
	version := strings.TrimSpace(rawVersion)
	if strings.HasPrefix(version, "git version ") {
		version, err = parseVersion(version)
	} else {
		version, err = parseVersion("git version " + version)
	}
	if err != nil {
		return Git{}, err
	}
	return Git{
		Path:            "git",
		Version:         version,
		remoteAuthority: authority,
		remote:          remote,
	}, nil
}

// WithRemote returns a copy of g bound to a remote host authority and backend.
func (g Git) WithRemote(authority string, remote RemoteBackend) Git {
	g.remoteAuthority = authority
	g.remote = remote
	if remote != nil && g.Path == "" {
		g.Path = "git"
	}
	return g
}

// IsRemote reports whether g delegates Git operations to a RemoteBackend.
func (g Git) IsRemote() bool { return g.remote != nil }

// RemoteAuthority returns the SSH authority associated with a remote Git handle.
func (g Git) RemoteAuthority() string { return g.remoteAuthority }

// Remote returns the underlying RemoteBackend, or nil for local/WSL handles.
func (g Git) Remote() RemoteBackend { return g.remote }

// IsRemote reports whether r is backed by a remote Git host.
func (r *Repo) IsRemote() bool { return r.git.IsRemote() }

// Style returns POSIXStyle for remote repositories and LocalStyle otherwise.
func (r *Repo) Style() fsutil.PathStyle {
	if r.IsRemote() {
		return fsutil.POSIXStyle()
	}
	return fsutil.LocalStyle()
}

func (g Git) runRemote(ctx context.Context, dir string, opts commandOptions, args []string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	overrides := slices.Concat([]string{
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GCM_INTERACTIVE=never", "GIT_ASKPASS=",
	}, g.extraEnv, opts.env)
	fullArgs := append([]string{"-c", "core.quotepath=false"}, args...)

	var stdinBytes []byte
	if opts.stdin != nil {
		var err error
		stdinBytes, err = io.ReadAll(opts.stdin)
		if err != nil {
			return nil, err
		}
	}

	res, err := g.remote.RunCommand(ctx, RemoteCommand{
		Dir:   dir,
		Args:  fullArgs,
		Env:   overrides,
		Stdin: stdinBytes,
	})
	stderr := progressWriter{progress: opts.progress}
	if len(res.Stderr) > 0 {
		_, _ = stderr.Write(res.Stderr)
	}
	stderr.finish(ctx.Err() != nil)

	if opts.stdout != nil && len(res.Stdout) > 0 {
		if _, wErr := opts.stdout.Write(res.Stdout); wErr != nil {
			return res.Stdout, wErr
		}
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			return res.Stdout, fmt.Errorf("%w: %w", ctxErr, err)
		}
		return res.Stdout, err
	}
	if res.ExitCode != 0 {
		exitErr := &RemoteExitError{Code: res.ExitCode, Stderr: bytes.Clone(res.Stderr)}
		return res.Stdout, commandFailure(ctx, exitErr, &stderr, opts)
	}
	return res.Stdout, nil
}

type remoteOperationFS struct {
	ctx    context.Context
	remote RemoteBackend
	gitDir string
}

func (r remoteOperationFS) marker(name string) (bool, error) {
	st, err := r.remote.Stat(r.ctx, path.Join(r.gitDir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return st.Exists, nil
}

func (r remoteOperationFS) readFile(name string) (string, error) {
	data, err := r.remote.ReadFile(r.ctx, path.Join(r.gitDir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (r remoteOperationFS) close() error { return nil }
