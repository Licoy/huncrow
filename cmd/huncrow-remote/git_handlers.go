package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/workspace"
)

const defaultGitReadMaxSize int64 = 64 << 20

type gitWatchEntry struct {
	id      string
	gitDir  string
	cancel  context.CancelFunc
	watcher workspace.Watcher
	done    chan struct{}
}

func (g *gitWatchEntry) stop() {
	if g == nil {
		return
	}
	g.cancel()
	_ = g.watcher.Close()
	<-g.done
}

func (s *Server) detectGit(ctx context.Context) (gitx.Git, error) {
	env := s.loginEnv(ctx)
	g, err := gitx.DetectContext(ctx, env, "")
	if err != nil {
		if errors.Is(err, gitx.ErrGitMissing) {
			return gitx.Git{}, remoteproto.NewRPCError(remoteproto.CodeNotFound, err.Error())
		}
		if errors.Is(err, gitx.ErrGitTooOld) {
			return gitx.Git{}, remoteproto.NewRPCError(remoteproto.CodeUnavailable, err.Error())
		}
		return gitx.Git{}, mapFSError(err)
	}
	return g, nil
}

func (s *Server) gitTempDir() string {
	if s.homeDir != "" {
		return filepath.Join(s.homeDir, ".huncrow-server", "state", "tmp")
	}
	return filepath.Join(os.TempDir(), "huncrow-server-tmp")
}

func toGitIdentityDTO(id gitx.WorkspaceIdentity, authority string) remoteproto.GitWorkspaceIdentityDTO {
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

func fromGitIdentityDTO(dto remoteproto.GitWorkspaceIdentityDTO) gitx.WorkspaceIdentity {
	// Strip RemoteAuthority because discovery runs locally on the remote host itself.
	return gitx.WorkspaceIdentity{
		Workspace: gitx.DirectoryIdentity{Path: dto.Workspace.Path, File: dto.Workspace.File},
		Worktree:  gitx.DirectoryIdentity{Path: dto.Worktree.Path, File: dto.Worktree.File},
		GitDir:    gitx.DirectoryIdentity{Path: dto.GitDir.Path, File: dto.GitDir.File},
		CommonDir: gitx.DirectoryIdentity{Path: dto.CommonDir.Path, File: dto.CommonDir.File},
	}
}

func (cs *clientSession) handleGitVersion(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.GitVersionParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode git/version: %v", err)
		}
	}
	g, err := cs.server.detectGit(ctx)
	if err != nil {
		return nil, err
	}
	return remoteproto.GitVersionResult{
		Version: g.Version,
		Path:    g.Path,
	}, nil
}

func (cs *clientSession) handleGitInspectWorkspace(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.GitInspectWorkspaceParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode git/inspectWorkspace: %v", err)
	}
	target := expandTilde(p.Path, cs.server.homeDir)
	if target == "" && p.WorkspaceID != "" {
		ws, err := cs.server.getWorkspace(p.WorkspaceID)
		if err != nil {
			return nil, err
		}
		target = ws.ws.Root()
	}
	if target == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "path is required")
	}
	// Pure stat/read via gitx.InspectWorkspace — allowed even in Restricted mode.
	id, err := gitx.InspectWorkspace(target)
	if err != nil {
		return nil, mapFSError(err)
	}
	return remoteproto.GitInspectWorkspaceResult{
		Identity: toGitIdentityDTO(id, ""),
	}, nil
}

func (cs *clientSession) handleGitDiscoverRepositories(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.GitDiscoverRepositoriesParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode git/discoverRepositories: %v", err)
	}
	if err := cs.server.checkWorkspaceRestricted(p.WorkspaceID); err != nil {
		return nil, err
	}
	g, err := cs.server.detectGit(ctx)
	if err != nil {
		return nil, err
	}
	trusted := fromGitIdentityDTO(p.Trusted)
	opts := gitx.DiscoverOptions{
		MaxDepth:   p.Options.MaxDepth,
		Submodules: p.Options.Submodules,
		Ignored:    p.Options.Ignored,
		Limit:      p.Options.Limit,
	}
	disc, err := g.DiscoverRepositories(ctx, trusted, opts)
	if err != nil {
		if errors.Is(err, gitx.ErrWorkspaceChanged) {
			return nil, remoteproto.NewRPCError(remoteproto.CodeConflict, err.Error())
		}
		return nil, mapFSError(err)
	}
	out := make([]remoteproto.GitDiscoveredRepoDTO, len(disc.Repos))
	for i, r := range disc.Repos {
		out[i] = remoteproto.GitDiscoveredRepoDTO{
			Kind:         int(r.Kind),
			Root:         r.Root,
			Rel:          r.Rel,
			Parent:       r.Parent,
			Name:         r.Name,
			Initialized:  r.Initialized,
			NeedsConsent: r.NeedsConsent,
			Identity:     toGitIdentityDTO(r.Identity, p.Trusted.RemoteAuthority),
		}
	}
	return remoteproto.GitDiscoverRepositoriesResult{
		Repos:     out,
		Truncated: disc.Truncated,
	}, nil
}

func (cs *clientSession) handleGitRunCommand(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.GitRunCommandParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode git/runCommand: %v", err)
	}
	return cs.execGitCommand(ctx, p)
}

func (cs *clientSession) handleGitRunLegacy(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.GitRunParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode git/run: %v", err)
	}
	envList := make([]string, 0, len(p.Env))
	for k, v := range p.Env {
		envList = append(envList, k+"="+v)
	}
	res, err := cs.execGitCommand(ctx, remoteproto.GitRunCommandParams{
		WorkspaceID: p.WorkspaceID,
		Dir:         p.Dir,
		Args:        p.Args,
		Env:         envList,
		Stdin:       p.Stdin,
	})
	if err != nil {
		return nil, err
	}
	return remoteproto.GitRunResult{
		Stdout:   res.Stdout,
		Stderr:   res.Stderr,
		ExitCode: res.ExitCode,
	}, nil
}

func (cs *clientSession) execGitCommand(ctx context.Context, p remoteproto.GitRunCommandParams) (remoteproto.GitRunCommandResult, error) {
	if err := cs.server.checkWorkspaceRestricted(p.WorkspaceID); err != nil {
		return remoteproto.GitRunCommandResult{}, err
	}
	if len(p.Args) == 0 {
		return remoteproto.GitRunCommandResult{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "git args are required")
	}
	g, err := cs.server.detectGit(ctx)
	if err != nil {
		return remoteproto.GitRunCommandResult{}, err
	}
	dir := expandTilde(p.Dir, cs.server.homeDir)
	if dir == "" && p.WorkspaceID != "" {
		ws, err := cs.server.getWorkspace(p.WorkspaceID)
		if err != nil {
			return remoteproto.GitRunCommandResult{}, err
		}
		dir = ws.ws.Root()
	}

	cmd := exec.Command(g.Path, p.Args...)
	cmd.Dir = dir
	cmd.Env = mergeEnv(cs.server.loginEnv(ctx), p.Env, nil)
	if len(p.Stdin) > 0 {
		cmd.Stdin = bytes.NewReader(p.Stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	setProcessGroup(cmd)

	if err := cmd.Start(); err != nil {
		return remoteproto.GitRunCommandResult{}, mapFSError(err)
	}
	pid := cmd.Process.Pid
	waitDone := make(chan struct{})
	var cancelWG sync.WaitGroup
	cancelWG.Add(1)
	go func() {
		defer cancelWG.Done()
		select {
		case <-waitDone:
			return
		case <-ctx.Done():
			terminateProcessGroup(pid)
			timer := time.NewTimer(procKillGracePeriod)
			defer timer.Stop()
			select {
			case <-waitDone:
			case <-timer.C:
				forceKillProcessGroup(pid)
			}
		}
	}()

	waitErr := cmd.Wait()
	close(waitDone)
	cancelWG.Wait()

	if ctx.Err() != nil {
		return remoteproto.GitRunCommandResult{}, remoteproto.NewRPCError(remoteproto.CodeCanceled, ctx.Err().Error())
	}
	if waitErr == nil {
		return remoteproto.GitRunCommandResult{
			Stdout:   stdout.Bytes(),
			Stderr:   stderr.Bytes(),
			ExitCode: 0,
		}, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](waitErr); ok {
		return remoteproto.GitRunCommandResult{
			Stdout:   stdout.Bytes(),
			Stderr:   stderr.Bytes(),
			ExitCode: exitErr.ExitCode(),
		}, nil
	}
	return remoteproto.GitRunCommandResult{}, mapFSError(waitErr)
}

func (cs *clientSession) handleGitReadFile(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.GitReadFileParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode git/readFile: %v", err)
	}
	target := expandTilde(p.Path, cs.server.homeDir)
	if target == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "path is required")
	}
	maxSize := p.MaxSize
	if maxSize <= 0 || maxSize > defaultReadMaxSize {
		maxSize = defaultGitReadMaxSize
	}
	data, err := readRegularLimited(target, maxSize)
	if err != nil {
		return nil, err
	}
	return remoteproto.GitReadFileResult{Data: data}, nil
}

func (cs *clientSession) handleGitStat(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.GitStatParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode git/stat: %v", err)
	}
	target := expandTilde(p.Path, cs.server.homeDir)
	if target == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "path is required")
	}
	info, err := os.Stat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return remoteproto.GitStatResult{Exists: false}, nil
	}
	if err != nil {
		return nil, mapFSError(err)
	}
	return remoteproto.GitStatResult{
		Exists:    true,
		IsDir:     info.IsDir(),
		IsRegular: info.Mode().IsRegular(),
		Size:      info.Size(),
	}, nil
}

func (cs *clientSession) handleGitResolvePath(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.GitResolvePathParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode git/resolvePath: %v", err)
	}
	target := expandTilde(p.Path, cs.server.homeDir)
	if target == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "path is required")
	}
	resolved, err := resolvePathWithMissingTail(target)
	if err != nil {
		return nil, mapFSError(err)
	}
	return remoteproto.GitResolvePathResult{Path: resolved}, nil
}

func resolvePathWithMissingTail(target string) (string, error) {
	return resolvePathWithMissingTailDepth(target, 0)
}

func resolvePathWithMissingTailDepth(target string, depth int) (string, error) {
	if depth > 40 {
		return "", errors.New("too many symbolic links")
	}
	clean := filepath.Clean(target)
	resolved, err := filepath.EvalSymlinks(clean)
	if err == nil {
		return resolved, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	// EvalSymlinks returns ErrNotExist for a dangling symlink; follow the link
	// target so symlink escapes into nonexistent external directories are caught.
	if info, lErr := os.Lstat(clean); lErr == nil && info.Mode()&fs.ModeSymlink != 0 {
		linkTarget, rErr := os.Readlink(clean)
		if rErr != nil {
			return "", rErr
		}
		if !filepath.IsAbs(linkTarget) {
			linkTarget = filepath.Join(filepath.Dir(clean), linkTarget)
		}
		return resolvePathWithMissingTailDepth(linkTarget, depth+1)
	}
	parent := filepath.Dir(clean)
	if parent == clean {
		return clean, nil
	}
	resolvedParent, pErr := resolvePathWithMissingTailDepth(parent, depth)
	if pErr != nil {
		return "", pErr
	}
	return filepath.Join(resolvedParent, filepath.Base(clean)), nil
}

func (cs *clientSession) handleGitWriteTemp(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.GitWriteTempParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode git/writeTemp: %v", err)
	}
	if err := cs.server.checkWorkspaceRestricted(p.WorkspaceID); err != nil {
		return nil, err
	}
	dir := expandTilde(p.Dir, cs.server.homeDir)
	if dir == "" {
		dir = cs.server.gitTempDir()
	}
	if !filepath.IsAbs(dir) {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "temp directory must be absolute")
	}
	cleanDir := filepath.Clean(dir)
	var wsRoot string
	if p.WorkspaceID != "" {
		ws, err := cs.server.getWorkspace(p.WorkspaceID)
		if err != nil {
			return nil, err
		}
		wsRoot = ws.ws.Root()
	}
	allowedBase, ok := cs.allowedTempBase(cleanDir, wsRoot)
	if !ok {
		return nil, remoteproto.NewRPCError(remoteproto.CodeOutsideWorkspace, "temp directory is outside allowed workspace or temp root")
	}
	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return nil, mapFSError(err)
	}
	if !dirWithinOrEqual(allowedBase, cleanDir, wsRoot != "" && allowedBase == wsRoot) {
		return nil, remoteproto.NewRPCError(remoteproto.CodeOutsideWorkspace, "temp directory escaped allowed root")
	}
	pattern := p.Pattern
	if pattern == "" {
		pattern = "huncrow-git-*"
	}
	if strings.ContainsAny(pattern, "/\\\x00") || pattern == "." || pattern == ".." {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "invalid temp file pattern")
	}

	f, err := os.CreateTemp(cleanDir, pattern)
	if err != nil {
		return nil, mapFSError(err)
	}
	tempPath := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(tempPath)
		return nil, mapFSError(err)
	}
	if len(p.Data) > 0 {
		if _, err := f.Write(p.Data); err != nil {
			_ = f.Close()
			_ = os.Remove(tempPath)
			return nil, mapFSError(err)
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tempPath)
		return nil, mapFSError(err)
	}

	cs.server.mu.Lock()
	if cs.server.tempFiles != nil {
		cs.server.tempFiles[tempPath] = struct{}{}
	}
	cs.server.mu.Unlock()

	return remoteproto.GitWriteTempResult{Path: tempPath}, nil
}

func (cs *clientSession) handleGitRemove(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.GitRemoveParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode git/remove: %v", err)
	}
	if err := cs.server.checkWorkspaceRestricted(p.WorkspaceID); err != nil {
		return nil, err
	}
	target := expandTilde(p.Path, cs.server.homeDir)
	if target == "" || !filepath.IsAbs(target) {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "absolute path is required")
	}
	cleanTarget := filepath.Clean(target)
	if cleanTarget == "/" || (cs.server.homeDir != "" && cleanTarget == filepath.Clean(cs.server.homeDir)) {
		return nil, remoteproto.NewRPCError(remoteproto.CodeOutsideWorkspace, "refusing to remove root or home directory")
	}

	// Verify target is either a recorded temp file, inside server temp dir, or
	// strictly inside the workspace (excluding .git itself).
	cs.server.mu.Lock()
	_, isRecordedTemp := cs.server.tempFiles[cleanTarget]
	cs.server.mu.Unlock()

	allowed := isRecordedTemp || parentWithin(cs.server.gitTempDir(), cleanTarget)
	if !allowed && p.WorkspaceID != "" {
		ws, err := cs.server.getWorkspace(p.WorkspaceID)
		if err != nil {
			return nil, err
		}
		root := ws.ws.Root()
		if isStrictSubpath(root, cleanTarget) && parentWithin(root, cleanTarget) {
			rel, relErr := filepath.Rel(root, cleanTarget)
			if relErr == nil && rel != ".git" && !strings.HasPrefix(rel, ".git"+string(filepath.Separator)) {
				allowed = true
			}
		}
	}
	if !allowed {
		return nil, remoteproto.NewRPCError(remoteproto.CodeOutsideWorkspace, "path is outside allowed workspace or temp directory")
	}

	if err := os.Remove(cleanTarget); err != nil {
		return nil, mapFSError(err)
	}
	if isRecordedTemp {
		cs.server.mu.Lock()
		delete(cs.server.tempFiles, cleanTarget)
		cs.server.mu.Unlock()
	}
	return struct{}{}, nil
}

func (cs *clientSession) allowedTempBase(cleanDir, wsRoot string) (string, bool) {
	if wsRoot != "" && dirWithinOrEqual(wsRoot, cleanDir, false) {
		if dirWithinOrEqual(wsRoot, cleanDir, true) {
			return wsRoot, true
		}
		return "", false
	}
	if base := cs.server.gitTempDir(); base != "" && dirWithinOrEqual(base, cleanDir, false) {
		return base, true
	}
	if sysTmp := os.TempDir(); sysTmp != "" && dirWithinOrEqual(sysTmp, cleanDir, false) {
		return sysTmp, true
	}
	return "", false
}

func dirWithinOrEqual(base, target string, excludeDotGit bool) bool {
	resolvedBase, err := resolvePathWithMissingTail(base)
	if err != nil {
		return false
	}
	resolvedTarget, err := resolvePathWithMissingTail(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(resolvedBase, resolvedTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	if excludeDotGit && (rel == ".git" || strings.HasPrefix(rel, ".git"+string(filepath.Separator))) {
		return false
	}
	return true
}

func isStrictSubpath(base, target string) bool {
	if base == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func parentWithin(base, target string) bool {
	if !isStrictSubpath(base, target) {
		return false
	}
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return false
	}
	realParent, err := filepath.EvalSymlinks(filepath.Dir(target))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(realBase, realParent)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func (cs *clientSession) handleGitWatchStart(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.GitWatchStartParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode git/watchStart: %v", err)
	}
	gitDir := expandTilde(p.GitDir, cs.server.homeDir)
	if gitDir == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "gitDir is required")
	}
	info, err := os.Stat(gitDir)
	if err != nil {
		return nil, mapFSError(err)
	}
	if !info.IsDir() {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "gitDir %q is not a directory", gitDir)
	}

	watchID := p.WatchID
	if watchID == "" {
		watchID = cs.server.nextID("gw")
	}

	watchCtx, watchCancel := context.WithCancel(cs.ctx)
	w, err := newRemoteWatcher(watchCtx, gitDir, workspace.WatchOptions{
		Recursive: true,
		Ignore:    ignoreGitWatchPath,
	})
	if err != nil {
		watchCancel()
		return nil, mapFSError(err)
	}

	entry := &gitWatchEntry{
		id:      watchID,
		gitDir:  gitDir,
		cancel:  watchCancel,
		watcher: w,
		done:    make(chan struct{}),
	}

	cs.stateMu.Lock()
	if cs.gitWatches == nil {
		cs.stateMu.Unlock()
		watchCancel()
		_ = w.Close()
		return nil, remoteproto.NewRPCError(remoteproto.CodeUnavailable, "session closed")
	}
	prev := cs.gitWatches[watchID]
	cs.gitWatches[watchID] = entry
	cs.stateMu.Unlock()
	if prev != nil {
		prev.stop()
	}

	go func() {
		defer close(entry.done)
		defer func() { _ = w.Close() }()
		for {
			events, wErr := w.Next(watchCtx)
			if wErr != nil {
				return
			}
			paths := filterGitWatchEvents(events)
			if len(paths) == 0 {
				continue
			}
			_ = cs.rpc.Notify(cs.ctx, remoteproto.NotifyGitWatchEvent, remoteproto.GitWatchEventNotification{
				WorkspaceID: p.WorkspaceID,
				WatchID:     watchID,
				GitDir:      gitDir,
				Paths:       paths,
			})
		}
	}()

	return remoteproto.GitWatchStartResult{WatchID: watchID}, nil
}

func (cs *clientSession) handleGitWatchStop(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.GitWatchStopParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode git/watchStop: %v", err)
	}
	if p.WatchID == "" {
		return struct{}{}, nil
	}
	cs.stateMu.Lock()
	entry := cs.gitWatches[p.WatchID]
	delete(cs.gitWatches, p.WatchID)
	cs.stateMu.Unlock()
	if entry != nil {
		entry.stop()
	}
	return struct{}{}, nil
}

func ignoreGitWatchPath(rel string, isDir bool) bool {
	if rel == "" || rel == "." {
		return false
	}
	clean := filepath.ToSlash(rel)
	if strings.HasSuffix(clean, ".lock") {
		return true
	}
	if clean == "objects" || strings.HasPrefix(clean, "objects/") {
		return true
	}
	if isDir && (clean == "fsmonitor--daemon" || strings.HasPrefix(clean, "fsmonitor--daemon/")) {
		return true
	}
	return false
}

func filterGitWatchEvents(events []workspace.WatchEvent) []string {
	var paths []string
	seen := make(map[string]struct{}, len(events))
	for _, ev := range events {
		clean := filepath.ToSlash(ev.Path)
		if ignoreGitWatchPath(clean, ev.IsDir) {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		paths = append(paths, clean)
	}
	return paths
}

func readRegularLimited(target string, maxSize int64) ([]byte, error) {
	f, err := os.Open(target)
	if err != nil {
		return nil, mapFSError(err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, mapFSError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeNotRegular, "%q is not a regular file", target)
	}
	if info.Size() > maxSize {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeTooLarge, "file %q exceeds %d bytes", target, maxSize)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, mapFSError(err)
	}
	if int64(len(data)) > maxSize {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeTooLarge, "file %q exceeds %d bytes", target, maxSize)
	}
	return data, nil
}
