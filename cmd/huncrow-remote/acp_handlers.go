package main

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"

	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/shellenv"
)

func (cs *clientSession) handleACPLookCommand(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.ACPLookCommandParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode acp/lookCommand: %v", err)
	}
	if strings.TrimSpace(p.Command) == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "command is required")
	}
	env := mergeEnv(cs.server.loginEnv(ctx), p.Env, nil)
	found, err := shellenv.LookPath(env, p.Command)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, remoteproto.NewRPCErrorf(remoteproto.CodeNotFound, "ACP command %q not found", p.Command)
		}
		return nil, mapFSError(err)
	}
	return remoteproto.ACPLookCommandResult{Path: found}, nil
}

func (cs *clientSession) handleACPStart(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.ACPStartParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode acp/start: %v", err)
	}
	if err := cs.server.checkWorkspaceRestricted(p.WorkspaceID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Command) == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "command is required")
	}

	stream, err := cs.takeStream(ctx, p.StreamID)
	if err != nil {
		return nil, err
	}

	env := mergeEnv(cs.server.loginEnv(ctx), p.Env, p.EnvMap)
	executable, err := shellenv.LookPath(env, p.Command)
	if err != nil {
		_ = stream.Close()
		if errors.Is(err, exec.ErrNotFound) {
			return nil, remoteproto.NewRPCErrorf(remoteproto.CodeNotFound, "ACP command %q not found", p.Command)
		}
		return nil, mapFSError(err)
	}

	dir := expandTilde(p.Dir, cs.server.homeDir)
	if dir == "" && p.WorkspaceID != "" {
		if ws, wsErr := cs.server.getWorkspace(p.WorkspaceID); wsErr == nil {
			dir = ws.ws.Root()
		}
	}
	if dir == "" {
		dir = cs.server.homeDir
	}

	procID := cs.server.nextID("acp")
	var exited bool
	proc, err := startStreamProcess(streamProcessOptions{
		ID:     procID,
		Path:   executable,
		Args:   p.Args,
		Dir:    dir,
		Env:    env,
		Stream: stream,
		OnStderr: func(chunk string) {
			_ = cs.rpc.Notify(cs.ctx, remoteproto.NotifyACPStderr, remoteproto.ACPStderrNotification{
				ProcessID: procID,
				Data:      chunk,
			})
		},
		OnExit: func(exitCode int, signal, errMsg string) {
			cs.stateMu.Lock()
			exited = true
			delete(cs.acpProcs, procID)
			cs.stateMu.Unlock()
			_ = cs.rpc.Notify(cs.ctx, remoteproto.NotifyACPExit, remoteproto.ACPExitNotification{
				ProcessID: procID,
				ExitCode:  exitCode,
				Signal:    signal,
				Error:     errMsg,
			})
		},
	})
	if err != nil {
		_ = stream.Close()
		return nil, mapFSError(err)
	}

	cs.stateMu.Lock()
	if cs.acpProcs == nil {
		cs.stateMu.Unlock()
		proc.Kill()
		return nil, remoteproto.NewRPCError(remoteproto.CodeUnavailable, "session closed")
	}
	if !exited {
		cs.acpProcs[procID] = proc
	}
	cs.stateMu.Unlock()

	return remoteproto.ACPStartResult{
		ProcessID: procID,
		PID:       proc.pid,
	}, nil
}

func (cs *clientSession) handleACPKill(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.ACPKillParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode acp/kill: %v", err)
	}
	if p.ProcessID == "" {
		return struct{}{}, nil
	}
	cs.stateMu.Lock()
	proc := cs.acpProcs[p.ProcessID]
	delete(cs.acpProcs, p.ProcessID)
	cs.stateMu.Unlock()
	if proc != nil {
		proc.Kill()
		proc.Wait()
	}
	return struct{}{}, nil
}
