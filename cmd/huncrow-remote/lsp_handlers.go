package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/shellenv"
)

const (
	defaultLSPReadMaxSize int64 = 16 << 20
	maxLSPFindRootDepth         = 3
)

func (cs *clientSession) handleLSPLookCommand(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.LSPLookCommandParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode lsp/lookCommand: %v", err)
	}
	if strings.TrimSpace(p.Command) == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "command is required")
	}
	env := mergeEnv(cs.server.loginEnv(ctx), p.Env, nil)
	found, err := shellenv.LookPath(env, p.Command)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, remoteproto.NewRPCErrorf(remoteproto.CodeNotFound, "command %q not found", p.Command)
		}
		return nil, mapFSError(err)
	}
	return remoteproto.LSPLookCommandResult{Path: found}, nil
}

func (cs *clientSession) handleLSPFindServerRoot(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.LSPFindServerRootParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode lsp/findServerRoot: %v", err)
	}
	root := expandTilde(p.WorkspaceRoot, cs.server.homeDir)
	if root == "" && p.WorkspaceID != "" {
		ws, err := cs.server.getWorkspace(p.WorkspaceID)
		if err != nil {
			return nil, err
		}
		root = ws.ws.Root()
	}
	if root == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "workspaceRoot is required")
	}
	found := findRemoteServerRoot(ctx, root, expandTilde(p.FilePath, cs.server.homeDir), p.Markers)
	return remoteproto.LSPFindServerRootResult{Root: found}, nil
}

func findRemoteServerRoot(ctx context.Context, workspaceRoot, filePath string, markers []string) string {
	workspaceRoot = filepath.Clean(workspaceRoot)
	if len(markers) == 0 {
		return workspaceRoot
	}
	physicalRoot, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		return workspaceRoot
	}

	// If a specific file path within workspaceRoot is given, mirror internal/lsp.serverRoot:
	// walk top-down from workspaceRoot to Dir(filePath).
	if filePath != "" {
		dir := filepath.Dir(filepath.Clean(filePath))
		rel, relErr := filepath.Rel(workspaceRoot, dir)
		if relErr == nil && filepath.IsLocal(rel) {
			dirs := []string{workspaceRoot}
			if rel != "." {
				for _, part := range strings.Split(rel, string(filepath.Separator)) {
					dirs = append(dirs, filepath.Join(dirs[len(dirs)-1], part))
				}
			}
			for _, candidate := range dirs {
				if hasLocalMarker(physicalRoot, candidate, markers) {
					return candidate
				}
			}
			return workspaceRoot
		}
	}

	// Workspace-level discovery: check root first, then bounded deterministic BFS.
	if hasLocalMarker(physicalRoot, workspaceRoot, markers) {
		return workspaceRoot
	}
	type queueItem struct {
		dir   string
		depth int
	}
	queue := []queueItem{{dir: workspaceRoot, depth: 0}}
	for len(queue) > 0 {
		if ctx.Err() != nil {
			break
		}
		cur := queue[0]
		queue = queue[1:]
		if cur.depth >= maxLSPFindRootDepth {
			continue
		}
		entries, readErr := os.ReadDir(cur.dir)
		if readErr != nil {
			continue
		}
		slices.SortFunc(entries, func(a, b os.DirEntry) int {
			return strings.Compare(a.Name(), b.Name())
		})
		for _, entry := range entries {
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := entry.Name()
			if name == ".git" || name == "node_modules" || name == "vendor" || strings.HasPrefix(name, ".") {
				continue
			}
			sub := filepath.Join(cur.dir, name)
			if hasLocalMarker(physicalRoot, sub, markers) {
				return sub
			}
			queue = append(queue, queueItem{dir: sub, depth: cur.depth + 1})
		}
	}
	return workspaceRoot
}

func hasLocalMarker(physicalRoot, dir string, markers []string) bool {
	if !dirWithinRoot(physicalRoot, dir) {
		return false
	}
	for _, marker := range markers {
		if !filepath.IsLocal(marker) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	return false
}

func dirWithinRoot(physicalRoot, dir string) bool {
	physicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(physicalRoot, physicalDir)
	return err == nil && filepath.IsLocal(rel)
}

func (cs *clientSession) handleLSPStart(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.LSPStartParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode lsp/start: %v", err)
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

	env := mergeEnv(cs.server.loginEnv(ctx), p.EnvList, p.Env)
	executable, err := shellenv.LookPath(env, p.Command)
	if err != nil {
		_ = stream.Close()
		if errors.Is(err, exec.ErrNotFound) {
			return nil, remoteproto.NewRPCErrorf(remoteproto.CodeNotFound, "language server %q not found", p.Command)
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

	serverID := cs.server.nextID("lsp")
	var exited bool
	proc, err := startStreamProcess(streamProcessOptions{
		ID:     serverID,
		Path:   executable,
		Args:   p.Args,
		Dir:    dir,
		Env:    env,
		Stream: stream,
		OnStderr: func(chunk string) {
			_ = cs.rpc.Notify(cs.ctx, remoteproto.NotifyLSPStderr, remoteproto.LSPStderrNotification{
				ServerID: serverID,
				Data:     chunk,
			})
		},
		OnExit: func(exitCode int, signal, errMsg string) {
			cs.stateMu.Lock()
			exited = true
			delete(cs.lspProcs, serverID)
			cs.stateMu.Unlock()
			_ = cs.rpc.Notify(cs.ctx, remoteproto.NotifyLSPExit, remoteproto.LSPExitNotification{
				ServerID: serverID,
				ExitCode: exitCode,
				Signal:   signal,
				Error:    errMsg,
			})
		},
	})
	if err != nil {
		_ = stream.Close()
		return nil, mapFSError(err)
	}

	cs.stateMu.Lock()
	if cs.lspProcs == nil {
		cs.stateMu.Unlock()
		proc.Kill()
		return nil, remoteproto.NewRPCError(remoteproto.CodeUnavailable, "session closed")
	}
	if !exited {
		cs.lspProcs[serverID] = proc
	}
	cs.stateMu.Unlock()

	return remoteproto.LSPStartResult{
		ServerID: serverID,
		PID:      proc.pid,
	}, nil
}

func (cs *clientSession) handleLSPKill(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.LSPKillParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode lsp/kill: %v", err)
	}
	if p.ServerID == "" {
		return struct{}{}, nil
	}
	cs.stateMu.Lock()
	proc := cs.lspProcs[p.ServerID]
	delete(cs.lspProcs, p.ServerID)
	cs.stateMu.Unlock()
	if proc != nil {
		proc.Kill()
		proc.Wait()
	}
	return struct{}{}, nil
}

func (cs *clientSession) handleLSPReadTargetFile(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.LSPReadTargetFileParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode lsp/readTargetFile: %v", err)
	}
	target := expandTilde(p.Path, cs.server.homeDir)
	if target == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "path is required")
	}
	maxSize := p.MaxSize
	if maxSize <= 0 || maxSize > defaultReadMaxSize {
		maxSize = defaultLSPReadMaxSize
	}
	data, err := readRegularLimited(target, maxSize)
	if err != nil {
		return nil, err
	}
	return remoteproto.LSPReadTargetFileResult{Data: data}, nil
}
