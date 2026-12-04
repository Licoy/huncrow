package remotessh

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/workspace"
)

var (
	_ acp.ProcessConn    = (*remoteStreamProcess)(nil)
	_ acp.ProcessStarter = (*ACPStarter)(nil)
	_ agents.Detector    = (*ACPDetector)(nil)
	_ agents.RemoteFS    = (*ACPFS)(nil)
)

const acpDetectTimeout = 10 * time.Second

// ACPRuntime returns the three remote ACP adapters bound to wsHandleID and ws:
//   - *ACPStarter implementing acp.ProcessStarter
//   - *ACPDetector implementing agents.Detector
//   - *ACPFS implementing agents.RemoteFS (nil if ws is nil)
func (s *Session) ACPRuntime(wsHandleID string, ws *WorkspaceBackend) (*ACPStarter, *ACPDetector, *ACPFS) {
	starter := &ACPStarter{session: s, wsHandleID: wsHandleID}
	detector := &ACPDetector{session: s, wsHandleID: wsHandleID}
	var fsAdapter *ACPFS
	if ws != nil {
		fsAdapter = &ACPFS{ws: ws}
	}
	return starter, detector, fsAdapter
}

// ACPStarter implements acp.ProcessStarter by launching ACP agent subprocesses
// on huncrow-remote over multiplexed streams.
// ACPStarter is safe for concurrent use.
type ACPStarter struct {
	session    *Session
	wsHandleID string
}

// Start implements acp.ProcessStarter.
func (a *ACPStarter) Start(ctx context.Context, spec acp.LaunchSpec) (acp.ProcessConn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if spec.Command == "" {
		return nil, errors.New("remotessh: empty ACP command")
	}

	stream, gen, err := a.session.openStreamWithGen(ctx)
	if err != nil {
		return nil, err
	}

	env := slices.Clone(spec.Env)
	var res remoteproto.ACPStartResult
	err = a.session.Call(ctx, remoteproto.MethodACPStart, remoteproto.ACPStartParams{
		WorkspaceID: a.session.resolveWorkspaceID(a.wsHandleID),
		Command:     spec.Command,
		Args:        slices.Clone(spec.Args),
		Dir:         spec.Dir,
		Env:         env,
		StreamID:    stream.ID(),
	}, &res)
	if err != nil {
		_ = stream.Close()
		if errors.Is(err, remoteproto.ErrNotFound) {
			return nil, fmt.Errorf("%w: %w", &exec.Error{Name: spec.Command, Err: exec.ErrNotFound}, err)
		}
		return nil, err
	}

	proc := newRemoteStreamProcess(
		res.ProcessID,
		stream,
		newDiagnosticRedactor(env, nil),
		func(killCtx context.Context, procID string) error {
			return a.session.Call(killCtx, remoteproto.MethodACPKill, remoteproto.ACPKillParams{
				ProcessID: procID,
			}, nil)
		},
		a.session.unregisterACPProc,
	)
	a.session.registerACPProc(res.ProcessID, proc, gen)
	return proc, nil
}

// ACPDetector implements agents.Detector by querying acp/lookCommand on huncrow-remote.
// ACPDetector is safe for concurrent use.
type ACPDetector struct {
	session    *Session
	wsHandleID string
}

// LookPath implements agents.Detector.
func (d *ACPDetector) LookPath(env []string, name string) (string, error) {
	if name == "" {
		return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
	}
	ctx, cancel := context.WithTimeout(context.Background(), acpDetectTimeout)
	defer cancel()
	go func() {
		select {
		case <-d.session.Done():
			cancel()
		case <-ctx.Done():
		}
	}()

	var res remoteproto.ACPLookCommandResult
	err := d.session.Call(ctx, remoteproto.MethodACPLookCommand, remoteproto.ACPLookCommandParams{
		WorkspaceID: d.session.resolveWorkspaceID(d.wsHandleID),
		Command:     name,
		Env:         slices.Clone(env),
	}, &res)
	if err != nil {
		if errors.Is(err, remoteproto.ErrNotFound) {
			return "", fmt.Errorf("%w: %w", &exec.Error{Name: name, Err: exec.ErrNotFound}, err)
		}
		return "", err
	}
	return res.Path, nil
}

// ACPFS implements agents.RemoteFS over a *WorkspaceBackend so ACP file
// callbacks fall through to the remote workspace cleanly.
// ACPFS is safe for concurrent use.
type ACPFS struct {
	ws *WorkspaceBackend
}

// ReadTextFile implements agents.RemoteFS.
func (f *ACPFS) ReadTextFile(ctx context.Context, filePath string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := f.ws.ReadFile(ctx, filePath, workspace.ReadFileOptions{
		MaxSize: workspace.DefaultMaxReadSize,
	})
	if err != nil {
		return "", err
	}
	if res.TooLarge {
		return "", remoteproto.ErrTooLarge
	}
	return string(res.Data), nil
}

// WriteTextFile implements agents.RemoteFS, creating any missing parent
// directories inside the workspace and atomically creating or replacing the
// target file on the remote host.
func (f *ACPFS) WriteTextFile(ctx context.Context, filePath, content string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := f.ensureParentDirs(ctx, filePath); err != nil {
		return err
	}
	// Pass a non-zero FileStamp with Force: true so fs/writeFile atomically
	// creates missing files and overwrites existing writable files in one RPC.
	expect := workspace.FileStamp{ModTime: time.Now().UTC()}
	_, err := f.ws.WriteFile(ctx, filePath, []byte(content), &expect, workspace.WriteFileOptions{
		Force: true,
	})
	return err
}

func (f *ACPFS) ensureParentDirs(ctx context.Context, filePath string) error {
	root := path.Clean(f.ws.Root())
	parent := path.Dir(path.Clean(filePath))
	if parent == "" || parent == "." || parent == "/" || parent == root {
		return nil
	}
	if st, err := f.ws.StatFile(ctx, parent); err == nil && st.Exists {
		return nil
	}
	prefix := root
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if !strings.HasPrefix(parent, prefix) {
		return nil
	}
	rel := strings.TrimPrefix(parent, prefix)
	cur := root
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if cur == "/" {
			cur = "/" + seg
		} else {
			cur = cur + "/" + seg
		}
		if err := f.ws.CreateDir(ctx, cur); err != nil && !errors.Is(err, workspace.ErrExists) && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}
