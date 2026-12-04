package main

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/termsvc"
)

func (cs *clientSession) handlePTYOpen(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.PTYOpenParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode pty/open: %v", err)
	}
	if err := cs.server.checkWorkspaceRestricted(p.WorkspaceID); err != nil {
		return nil, err
	}

	stream, err := cs.takeStream(ctx, p.StreamID)
	if err != nil {
		return nil, err
	}

	// Reattach to an existing live daemon PTY if PTYID was provided.
	if p.PTYID != "" {
		cs.server.mu.Lock()
		existing := cs.server.ptys[p.PTYID]
		cs.server.mu.Unlock()
		if existing == nil {
			_ = stream.Close()
			return nil, remoteproto.NewRPCErrorf(remoteproto.CodeNotFound, "pty %q not found", p.PTYID)
		}
		if p.Cols > 0 && p.Rows > 0 {
			_ = existing.Resize(p.Cols, p.Rows, p.CellWidth, p.CellHeight)
		}
		cs.attachPTY(existing, stream)
		return remoteproto.PTYOpenResult{
			PTYID:      existing.id,
			PID:        existing.pid,
			Shell:      existing.shell,
			Reattached: true,
		}, nil
	}

	dir := expandTilde(p.Dir, cs.server.homeDir)
	if dir == "" {
		if p.WorkspaceID != "" {
			if ws, err := cs.server.getWorkspace(p.WorkspaceID); err == nil {
				dir = ws.ws.Root()
			}
		}
	}
	if dir == "" {
		dir = cs.server.homeDir
	}
	if dir == "" {
		dir = "/"
	}

	baseEnv := os.Environ()
	shellSpec := termsvc.Default(p.Shell, baseEnv)
	args := shellSpec.Args
	if len(p.Args) > 0 {
		args = p.Args
	}
	ver := p.Version
	if ver == "" {
		ver = cs.server.version
	}
	var envLayers []map[string]string
	if len(p.Env) > 0 {
		envLayers = append(envLayers, p.Env)
	}
	sessionEnv := termsvc.SessionEnv(baseEnv, dir, ver, envLayers...)

	ptyID := cs.server.nextID("pty")
	proc, err := startRemotePTY(ptyStartOptions{
		ID:         ptyID,
		ShellPath:  shellSpec.Path,
		Args:       args,
		Dir:        dir,
		Env:        sessionEnv,
		Cols:       p.Cols,
		Rows:       p.Rows,
		CellWidth:  p.CellWidth,
		CellHeight: p.CellHeight,
	})
	if err != nil {
		_ = stream.Close()
		return nil, mapFSError(err)
	}

	cs.server.mu.Lock()
	if cs.server.closed {
		cs.server.mu.Unlock()
		_ = stream.Close()
		_ = proc.Close()
		return nil, remoteproto.NewRPCError(remoteproto.CodeUnavailable, "server is shutting down")
	}
	cs.server.ptys[ptyID] = proc
	cs.server.mu.Unlock()

	cs.attachPTY(proc, stream)
	return remoteproto.PTYOpenResult{
		PTYID: proc.id,
		PID:   proc.pid,
		Shell: proc.shell,
	}, nil
}

func (cs *clientSession) attachPTY(proc *remotePTY, stream *remoteproto.Stream) {
	cs.stateMu.Lock()
	if cs.attachedPTYs != nil {
		cs.attachedPTYs[proc.id] = stream
	}
	cs.stateMu.Unlock()

	proc.Attach(stream, func(info remoteproto.PTYExitNotification) {
		cs.server.mu.Lock()
		if cs.server.ptys[proc.id] == proc {
			delete(cs.server.ptys, proc.id)
		}
		cs.server.mu.Unlock()

		cs.stateMu.Lock()
		delete(cs.attachedPTYs, proc.id)
		cs.stateMu.Unlock()

		_ = cs.rpc.Notify(cs.ctx, remoteproto.NotifyPTYExit, info)
	})
}

func (cs *clientSession) handlePTYResize(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.PTYResizeParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode pty/resize: %v", err)
	}
	cs.server.mu.Lock()
	proc := cs.server.ptys[p.PTYID]
	cs.server.mu.Unlock()
	if proc == nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeNotFound, "pty %q not found", p.PTYID)
	}
	if err := proc.Resize(p.Cols, p.Rows, p.CellWidth, p.CellHeight); err != nil {
		return nil, mapFSError(err)
	}
	return struct{}{}, nil
}

func (cs *clientSession) handlePTYClose(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.PTYCloseParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode pty/close: %v", err)
	}
	cs.server.mu.Lock()
	proc := cs.server.ptys[p.PTYID]
	delete(cs.server.ptys, p.PTYID)
	cs.server.mu.Unlock()

	cs.stateMu.Lock()
	delete(cs.attachedPTYs, p.PTYID)
	cs.stateMu.Unlock()

	if proc == nil {
		return struct{}{}, nil
	}
	_ = proc.Close()
	return struct{}{}, nil
}

func (cs *clientSession) handleDetectShells(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.DetectShellsParams
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &p)
	}
	shells := termsvc.Detect(os.Environ())
	out := make([]remoteproto.ShellInfoDTO, len(shells))
	for i, sh := range shells {
		out[i] = remoteproto.ShellInfoDTO{
			ID:   sh.ID,
			Name: sh.Name,
			Path: sh.Path,
			Args: sh.Args,
		}
	}
	return remoteproto.DetectShellsResult{Shells: out}, nil
}

func (cs *clientSession) handleResolveLink(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.ResolveLinkParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode term/resolveLink: %v", err)
	}
	roots := p.Roots
	if len(roots) == 0 && p.WorkspaceID != "" {
		if ws, err := cs.server.getWorkspace(p.WorkspaceID); err == nil {
			roots = []string{ws.ws.Root()}
		}
	}
	target, found := termsvc.ResolveLink(p.Link, p.Cwd, cs.server.homeDir, roots)
	if !found {
		return remoteproto.ResolveLinkResult{Found: false}, nil
	}
	return remoteproto.ResolveLinkResult{
		Found:  true,
		Path:   target.Path,
		Line:   target.Line,
		Column: target.Column,
		IsDir:  target.IsDir,
	}, nil
}

func (cs *clientSession) handleEnvResolve(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.EnvResolveParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode env/resolve: %v", err)
		}
	}
	if err := cs.server.checkWorkspaceRestricted(p.WorkspaceID); err != nil {
		return nil, err
	}
	timeout := 5 * time.Second
	if p.TimeoutMs > 0 {
		timeout = time.Duration(p.TimeoutMs) * time.Millisecond
	}
	env, err := shellenv.Resolve(ctx, timeout)
	if err != nil {
		return nil, mapFSError(err)
	}
	return remoteproto.EnvResolveResult{Env: env}, nil
}
