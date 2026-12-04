package remotessh

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/remoteproto"
)

var (
	_ lsp.Runtime     = (*LSPRuntime)(nil)
	_ lsp.ProcessConn = (*remoteStreamProcess)(nil)
)

// LSPRuntime implements lsp.Runtime over a remote Session so language servers
// run natively on huncrow-remote while editing stays responsive on the client.
// LSPRuntime is safe for concurrent use.
type LSPRuntime struct {
	session    *Session
	wsHandleID string
}

// LSPRuntime returns an lsp.Runtime bound to wsHandleID on this Session.
func (s *Session) LSPRuntime(wsHandleID string) *LSPRuntime {
	return &LSPRuntime{
		session:    s,
		wsHandleID: wsHandleID,
	}
}

func (r *LSPRuntime) remoteWorkspaceID() string {
	return r.session.resolveWorkspaceID(r.wsHandleID)
}

// LookCommand implements lsp.Runtime.
func (r *LSPRuntime) LookCommand(ctx context.Context, env []string, command string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.LSPLookCommandResult
	err := r.session.Call(ctx, remoteproto.MethodLSPLookCommand, remoteproto.LSPLookCommandParams{
		WorkspaceID: r.remoteWorkspaceID(),
		Command:     command,
		Env:         slices.Clone(env),
	}, &res)
	if err != nil {
		if errors.Is(err, remoteproto.ErrNotFound) {
			return "", fmt.Errorf("%w: %w", &exec.Error{Name: command, Err: exec.ErrNotFound}, err)
		}
		return "", err
	}
	return res.Path, nil
}

// FindServerRoot implements lsp.Runtime.
func (r *LSPRuntime) FindServerRoot(ctx context.Context, workspaceRoot string, markers []string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.LSPFindServerRootResult
	err := r.session.Call(ctx, remoteproto.MethodLSPFindServerRoot, remoteproto.LSPFindServerRootParams{
		WorkspaceID:   r.remoteWorkspaceID(),
		WorkspaceRoot: workspaceRoot,
		Markers:       slices.Clone(markers),
	}, &res)
	if err != nil {
		return "", err
	}
	return res.Root, nil
}

// StartProcess implements lsp.Runtime by opening a multiplexed data stream and
// launching the language server on huncrow-remote via lsp/start.
func (r *LSPRuntime) StartProcess(
	ctx context.Context,
	spec lsp.ServerSpec,
	serverRoot string,
	env []string,
	_ *netproxy.Service,
) (lsp.ProcessConn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(spec.Command) == 0 || spec.Command[0] == "" {
		return nil, errors.New("remotessh: empty LSP server command")
	}

	stream, gen, err := r.session.openStreamWithGen(ctx)
	if err != nil {
		return nil, err
	}

	combinedEnv := mergeEnv(env, spec.Env, nil)
	lang := ""
	if len(spec.Languages) > 0 {
		lang = spec.Languages[0]
	}

	var res remoteproto.LSPStartResult
	err = r.session.Call(ctx, remoteproto.MethodLSPStart, remoteproto.LSPStartParams{
		WorkspaceID: r.remoteWorkspaceID(),
		Language:    lang,
		Command:     spec.Command[0],
		Args:        slices.Clone(spec.Command[1:]),
		Dir:         serverRoot,
		EnvList:     combinedEnv,
		StreamID:    stream.ID(),
	}, &res)
	if err != nil {
		_ = stream.Close()
		if errors.Is(err, remoteproto.ErrNotFound) {
			return nil, fmt.Errorf("%w: %w", &exec.Error{Name: spec.Command[0], Err: exec.ErrNotFound}, err)
		}
		return nil, err
	}

	proc := newRemoteStreamProcess(
		res.ServerID,
		stream,
		newDiagnosticRedactor(combinedEnv, nil),
		func(killCtx context.Context, serverID string) error {
			return r.session.Call(killCtx, remoteproto.MethodLSPKill, remoteproto.LSPKillParams{
				ServerID: serverID,
			}, nil)
		},
		r.session.unregisterLSPProc,
	)
	r.session.registerLSPProc(res.ServerID, proc, gen)
	return proc, nil
}

// ReadTargetFile implements lsp.Runtime.
func (r *LSPRuntime) ReadTargetFile(ctx context.Context, filePath string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.LSPReadTargetFileResult
	err := r.session.Call(ctx, remoteproto.MethodLSPReadTargetFile, remoteproto.LSPReadTargetFileParams{
		WorkspaceID: r.remoteWorkspaceID(),
		Path:        filePath,
	}, &res)
	if err != nil {
		return nil, err
	}
	return res.Data, nil
}

// FileURI implements lsp.Runtime using POSIX file:// URI formatting.
func (r *LSPRuntime) FileURI(p string) string {
	return lsp.POSIXFileURI(p)
}

// URIPath implements lsp.Runtime using POSIX file:// URI parsing.
func (r *LSPRuntime) URIPath(raw string) (string, bool) {
	return lsp.ParsePOSIXFileURI(raw)
}

// PathStyle implements lsp.Runtime, returning fsutil.POSIXStyle().
func (r *LSPRuntime) PathStyle() fsutil.PathStyle {
	return fsutil.POSIXStyle()
}

// IsRemote implements lsp.Runtime, always returning true.
func (r *LSPRuntime) IsRemote() bool {
	return true
}
