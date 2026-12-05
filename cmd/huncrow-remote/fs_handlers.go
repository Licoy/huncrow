package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/workspace"
)

const (
	defaultReadMaxSize  int64 = 256 << 20
	defaultReadOnlyOver int64 = 20 << 20
	defaultNewFileMode        = 0o644
)

func (cs *clientSession) handleWorkspaceOpen(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.WorkspaceOpenParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode workspace/open: %v", err)
	}
	if strings.TrimSpace(p.Root) == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "root path is required")
	}
	rootPath := expandTilde(p.Root, cs.server.homeDir)
	watchReady := make(chan struct{})
	var watchReadyOnce sync.Once
	ws, err := workspace.Open(rootPath, workspace.Options{
		Exclude: p.Exclude,
		Watcher: func(ctx context.Context, dir string, o workspace.WatchOptions) (workspace.Watcher, error) {
			w, wErr := newRemoteWatcher(ctx, dir, o)
			watchReadyOnce.Do(func() { close(watchReady) })
			return w, wErr
		},
	})
	if err != nil {
		return nil, mapFSError(err)
	}

	id := cs.server.nextID("ws")
	sess := newWorkspaceSession(id, ws, p.Restricted, watchReady)
	cs.server.mu.Lock()
	if cs.server.closed {
		cs.server.mu.Unlock()
		_ = sess.close()
		return nil, remoteproto.NewRPCError(remoteproto.CodeUnavailable, "server is shutting down")
	}
	cs.server.workspaces[id] = sess
	cs.server.mu.Unlock()

	return remoteproto.WorkspaceOpenResult{
		WorkspaceID: id,
		Root:        ws.Root(),
		Restricted:  p.Restricted,
	}, nil
}

func (cs *clientSession) handleWorkspaceClose(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.WorkspaceCloseParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode workspace/close: %v", err)
	}
	cs.server.mu.Lock()
	sess := cs.server.workspaces[p.WorkspaceID]
	delete(cs.server.workspaces, p.WorkspaceID)
	cs.server.mu.Unlock()
	if sess == nil {
		return struct{}{}, nil
	}
	if err := sess.close(); err != nil {
		return nil, mapFSError(err)
	}
	return struct{}{}, nil
}

func (cs *clientSession) handleFSList(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.ListParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode fs/list: %v", err)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	dir := p.Dir
	if dir == "" {
		dir = sess.ws.Root()
	}
	entries, err := sess.ws.List(dir)
	if err != nil {
		return nil, mapFSError(err)
	}
	out := make([]remoteproto.FSEntry, len(entries))
	for i, e := range entries {
		out[i] = remoteproto.FSEntry{
			Name:      e.Name,
			Path:      e.Path,
			IsDir:     e.IsDir,
			IsSymlink: e.IsSymlink,
			Outside:   e.Outside,
			Size:      e.Size,
			ModTime:   e.ModTime.UTC(),
		}
	}
	return remoteproto.ListResult{Entries: out}, nil
}

func (cs *clientSession) handleFSReadFile(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.ReadFileParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode fs/readFile: %v", err)
	}
	return cs.readFile(p)
}

func (cs *clientSession) handleFSReadExternal(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.ReadFileParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode fs/readExternal: %v", err)
	}
	p.AllowExternal = true
	return cs.readFile(p)
}

func (cs *clientSession) readFile(p remoteproto.ReadFileParams) (remoteproto.ReadFileResult, error) {
	if p.Path == "" {
		return remoteproto.ReadFileResult{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "path is required")
	}
	maxSize := p.MaxSize
	if maxSize < 0 {
		return remoteproto.ReadFileResult{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "negative maxSize")
	}
	if maxSize == 0 {
		maxSize = defaultReadMaxSize
	}
	readOnlyOver := p.ReadOnlyOver
	if readOnlyOver < 0 {
		return remoteproto.ReadFileResult{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "negative readOnlyOver")
	}
	if readOnlyOver == 0 {
		readOnlyOver = defaultReadOnlyOver
	}

	if p.AllowExternal {
		return readExternalFile(p.Path, maxSize)
	}

	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return remoteproto.ReadFileResult{}, err
	}
	root, target, err := sess.ws.FileRoot(p.Path)
	if err != nil {
		return remoteproto.ReadFileResult{}, mapFSError(err)
	}
	defer root.Close()

	file, info, err := fsutil.OpenRegular(root, target)
	if err != nil {
		return remoteproto.ReadFileResult{}, mapFSError(err)
	}
	defer file.Close()

	stamp := remoteproto.FileStampDTO{
		Size:    info.Size(),
		ModTime: info.ModTime().UTC(),
		Target:  filepath.ToSlash(target),
	}
	if info.Size() > maxSize {
		return remoteproto.ReadFileResult{
			Stamp:    stamp,
			ReadOnly: true,
			TooLarge: true,
			Mode:     uint32(info.Mode()),
		}, nil
	}

	readLimit := maxSize
	if maxSize < math.MaxInt64 {
		readLimit++
	}
	data, err := io.ReadAll(io.LimitReader(file, readLimit))
	if err != nil {
		return remoteproto.ReadFileResult{}, mapFSError(err)
	}
	if int64(len(data)) > maxSize {
		if refreshed, statErr := file.Stat(); statErr == nil {
			stamp.Size = refreshed.Size()
			stamp.ModTime = refreshed.ModTime().UTC()
		}
		return remoteproto.ReadFileResult{
			Stamp:    stamp,
			ReadOnly: true,
			TooLarge: true,
			Mode:     uint32(info.Mode()),
		}, nil
	}

	stamp.Size = int64(len(data))
	stamp.Sum = remoteproto.SHA256(sha256.Sum256(data))
	readOnly := stamp.Size > readOnlyOver
	if !readOnly {
		readOnly, err = rootFileReadOnly(root, target, info.Mode())
		if err != nil {
			return remoteproto.ReadFileResult{}, mapFSError(err)
		}
	}
	return remoteproto.ReadFileResult{
		Data:     data,
		Stamp:    stamp,
		ReadOnly: readOnly,
		Mode:     uint32(info.Mode()),
	}, nil
}

func readExternalFile(path string, maxSize int64) (remoteproto.ReadFileResult, error) {
	if !filepath.IsAbs(path) {
		return remoteproto.ReadFileResult{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "external path must be absolute")
	}
	info, err := os.Stat(path)
	if err != nil {
		return remoteproto.ReadFileResult{}, mapFSError(err)
	}
	if !info.Mode().IsRegular() {
		return remoteproto.ReadFileResult{}, remoteproto.NewRPCErrorf(remoteproto.CodeNotRegular, "%s is not a regular file", path)
	}
	stamp := remoteproto.FileStampDTO{
		Size:    info.Size(),
		ModTime: info.ModTime().UTC(),
	}
	if info.Size() > maxSize {
		return remoteproto.ReadFileResult{
			Stamp:    stamp,
			ReadOnly: true,
			TooLarge: true,
			Mode:     uint32(info.Mode()),
		}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return remoteproto.ReadFileResult{}, mapFSError(err)
	}
	defer f.Close()

	info, err = f.Stat()
	if err != nil {
		return remoteproto.ReadFileResult{}, mapFSError(err)
	}
	if !info.Mode().IsRegular() {
		return remoteproto.ReadFileResult{}, remoteproto.NewRPCErrorf(remoteproto.CodeNotRegular, "%s is not a regular file", path)
	}
	readLimit := maxSize
	if maxSize < math.MaxInt64 {
		readLimit++
	}
	data, err := io.ReadAll(io.LimitReader(f, readLimit))
	if err != nil {
		return remoteproto.ReadFileResult{}, mapFSError(err)
	}
	if int64(len(data)) > maxSize {
		return remoteproto.ReadFileResult{
			Stamp:    stamp,
			ReadOnly: true,
			TooLarge: true,
			Mode:     uint32(info.Mode()),
		}, nil
	}
	stamp.Size = int64(len(data))
	stamp.ModTime = info.ModTime().UTC()
	stamp.Sum = remoteproto.SHA256(sha256.Sum256(data))
	return remoteproto.ReadFileResult{
		Data:     data,
		Stamp:    stamp,
		ReadOnly: true, // External files outside workspace are always read-only.
		Mode:     uint32(info.Mode()),
	}, nil
}

func (cs *clientSession) handleFSStatFile(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.StatFileParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode fs/statFile: %v", err)
	}
	return cs.statFile(p)
}

func (cs *clientSession) handleFSStatExternal(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.StatFileParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode fs/statExternal: %v", err)
	}
	p.AllowExternal = true
	return cs.statFile(p)
}

func (cs *clientSession) statFile(p remoteproto.StatFileParams) (remoteproto.StatFileResult, error) {
	if p.Path == "" {
		return remoteproto.StatFileResult{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "path is required")
	}
	if p.AllowExternal {
		return statExternalFile(p.Path, p.IncludeSum)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return remoteproto.StatFileResult{}, err
	}
	return statWorkspaceFile(sess.ws, p.Path, p.IncludeSum)
}

func statWorkspaceFile(ws *workspace.Workspace, path string, includeSum bool) (remoteproto.StatFileResult, error) {
	root, target, err := ws.FileRoot(path)
	if err != nil {
		return remoteproto.StatFileResult{}, mapFSError(err)
	}
	defer root.Close()

	info, err := root.Lstat(target)
	if err != nil {
		return remoteproto.StatFileResult{}, mapFSError(err)
	}
	res := remoteproto.StatFileResult{
		Exists:    true,
		IsDir:     info.IsDir(),
		IsRegular: info.Mode().IsRegular(),
		IsSymlink: info.Mode()&fs.ModeSymlink != 0,
		Mode:      uint32(info.Mode()),
		Stamp: remoteproto.FileStampDTO{
			Size:    info.Size(),
			ModTime: info.ModTime().UTC(),
			Target:  filepath.ToSlash(target),
		},
	}
	if info.Mode().IsRegular() {
		ro, roErr := rootFileReadOnly(root, target, info.Mode())
		if roErr == nil {
			res.ReadOnly = ro
		}
		if includeSum {
			f, openedInfo, openErr := fsutil.OpenRegular(root, target)
			if openErr != nil {
				return remoteproto.StatFileResult{}, mapFSError(openErr)
			}
			defer f.Close()
			size, sum, hashErr := hashStream(f)
			if hashErr != nil {
				return remoteproto.StatFileResult{}, mapFSError(hashErr)
			}
			res.Stamp.Size = size
			res.Stamp.ModTime = openedInfo.ModTime().UTC()
			res.Stamp.Sum = sum
		}
	}
	return res, nil
}

func statExternalFile(path string, includeSum bool) (remoteproto.StatFileResult, error) {
	if !filepath.IsAbs(path) {
		return remoteproto.StatFileResult{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "external path must be absolute")
	}
	info, err := os.Stat(path)
	if err != nil {
		return remoteproto.StatFileResult{}, mapFSError(err)
	}
	res := remoteproto.StatFileResult{
		Exists:    true,
		IsDir:     info.IsDir(),
		IsRegular: info.Mode().IsRegular(),
		Mode:      uint32(info.Mode()),
		ReadOnly:  true,
		Stamp: remoteproto.FileStampDTO{
			Size:    info.Size(),
			ModTime: info.ModTime().UTC(),
		},
	}
	if info.Mode().IsRegular() && includeSum {
		f, openErr := os.Open(path)
		if openErr != nil {
			return remoteproto.StatFileResult{}, mapFSError(openErr)
		}
		defer f.Close()
		size, sum, hashErr := hashStream(f)
		if hashErr != nil {
			return remoteproto.StatFileResult{}, mapFSError(hashErr)
		}
		res.Stamp.Size = size
		res.Stamp.Sum = sum
	}
	return res, nil
}

func (cs *clientSession) handleFSStatBatch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.StatBatchParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode fs/statBatch: %v", err)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	files := make(map[string]remoteproto.StatFileResult, len(p.Paths))
	for _, path := range p.Paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		res, statErr := statWorkspaceFile(sess.ws, path, p.IncludeSum)
		if statErr != nil {
			if errors.Is(statErr, remoteproto.ErrNotFound) {
				files[path] = remoteproto.StatFileResult{Exists: false}
				continue
			}
			// Keep batch resilient for individual outside/permission paths by omitting or marking missing only for not-found.
			if errors.Is(statErr, remoteproto.ErrOutsideWorkspace) {
				return nil, statErr
			}
			files[path] = remoteproto.StatFileResult{Exists: false}
			continue
		}
		files[path] = res
	}
	return remoteproto.StatBatchResult{Files: files}, nil
}

func (cs *clientSession) handleFSCheckFile(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.CheckFileParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode fs/checkFile: %v", err)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	readOnlyOver := p.ReadOnlyOver
	if readOnlyOver <= 0 {
		readOnlyOver = defaultReadOnlyOver
	}

	root, target, err := sess.ws.FileRoot(p.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return remoteproto.CheckFileResult{State: remoteproto.FileDeleted}, nil
	}
	if err != nil {
		return nil, mapFSError(err)
	}
	defer root.Close()

	slashTarget := filepath.ToSlash(target)
	if p.Expect.Sum.IsZero() {
		info, lstatErr := root.Lstat(target)
		if errors.Is(lstatErr, fs.ErrNotExist) {
			return remoteproto.CheckFileResult{State: remoteproto.FileDeleted}, nil
		}
		if lstatErr != nil {
			return nil, mapFSError(lstatErr)
		}
		cur := remoteproto.FileStampDTO{Size: info.Size(), ModTime: info.ModTime().UTC(), Target: slashTarget}
		if (p.Expect.Target == "" || slashTarget == p.Expect.Target) &&
			info.Mode().IsRegular() &&
			info.Size() == p.Expect.Size &&
			info.ModTime().Equal(p.Expect.ModTime) {
			return remoteproto.CheckFileResult{State: remoteproto.FileUnchanged, Current: &cur}, nil
		}
		return remoteproto.CheckFileResult{State: remoteproto.FileModified, Current: &cur}, nil
	}

	file, info, err := fsutil.OpenRegular(root, target)
	if errors.Is(err, fs.ErrNotExist) {
		return remoteproto.CheckFileResult{State: remoteproto.FileDeleted}, nil
	}
	if err != nil {
		return nil, mapFSError(err)
	}
	defer file.Close()

	if p.Expect.Target != "" && slashTarget != p.Expect.Target {
		size, sum, hashErr := hashStream(file)
		if hashErr != nil {
			return nil, mapFSError(hashErr)
		}
		cur := remoteproto.FileStampDTO{Size: size, ModTime: info.ModTime().UTC(), Sum: sum, Target: slashTarget}
		return remoteproto.CheckFileResult{State: remoteproto.FileModified, Current: &cur}, nil
	}

	if info.Size() == p.Expect.Size && p.Expect.Size > readOnlyOver && info.ModTime().Equal(p.Expect.ModTime) {
		cur := remoteproto.FileStampDTO{Size: info.Size(), ModTime: info.ModTime().UTC(), Sum: p.Expect.Sum, Target: slashTarget}
		return remoteproto.CheckFileResult{State: remoteproto.FileUnchanged, Current: &cur}, nil
	}

	size, sum, err := hashStream(file)
	if err != nil {
		return nil, mapFSError(err)
	}
	cur := remoteproto.FileStampDTO{Size: size, ModTime: info.ModTime().UTC(), Sum: sum, Target: slashTarget}
	if size != p.Expect.Size || sum != p.Expect.Sum {
		return remoteproto.CheckFileResult{State: remoteproto.FileModified, Current: &cur}, nil
	}
	return remoteproto.CheckFileResult{State: remoteproto.FileUnchanged, Current: &cur}, nil
}

func (cs *clientSession) handleFSWriteFile(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.WriteFileParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode fs/writeFile: %v", err)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	readOnlyOver := p.ReadOnlyOver
	if readOnlyOver <= 0 {
		readOnlyOver = defaultReadOnlyOver
	}
	perm := fs.FileMode(p.Mode).Perm()
	if perm == 0 {
		perm = defaultNewFileMode
	}

	root, target, err := sess.ws.FileRoot(p.Path)
	if err != nil {
		return nil, mapFSError(err)
	}
	defer root.Close()

	slashTarget := filepath.ToSlash(target)
	create := p.Recreate || p.Expect == nil || *p.Expect == (remoteproto.FileStampDTO{})
	if !create && p.Expect.Target != "" && p.Expect.Target != slashTarget {
		return nil, remoteproto.NewRPCError(remoteproto.CodeConflict, "workspace target changed")
	}

	parentRel, leafName := filepath.Dir(target), filepath.Base(target)
	dir, err := root.OpenRoot(parentRel)
	if err != nil {
		return nil, mapFSError(err)
	}
	defer dir.Close()

	locked, err := dir.Open(".")
	if err != nil {
		return nil, mapFSError(err)
	}
	defer locked.Close()

	unlock, err := flockExclusive(locked)
	if err != nil {
		return nil, mapFSError(err)
	}
	defer func() { _ = unlock() }()

	parentInfo, err := locked.Stat()
	if err != nil {
		return nil, mapFSError(err)
	}

	written, err := fsutil.WriteRootAtomic(dir, leafName, p.Data, fsutil.AtomicWriteOptions{
		Perm:      perm,
		NoReplace: create,
		BeforeCommit: func() error {
			if err := checkScopedWrite(sess.ws, p.Path, dir, leafName, target, parentInfo, p.Expect, create, p.Force, readOnlyOver); err != nil {
				return err
			}
			return ctx.Err()
		},
	})
	if err != nil {
		if errors.Is(err, fsutil.ErrDestinationChanged) || errors.Is(err, fs.ErrExist) {
			return nil, remoteproto.NewRPCErrorf(remoteproto.CodeConflict, "save conflict: %v", err)
		}
		return nil, mapFSError(err)
	}

	return remoteproto.WriteFileResult{
		Stamp: remoteproto.FileStampDTO{
			Size:    int64(len(p.Data)),
			ModTime: written.ModTime().UTC(),
			Sum:     remoteproto.SHA256(sha256.Sum256(p.Data)),
			Target:  slashTarget,
		},
	}, nil
}

func checkScopedWrite(
	ws *workspace.Workspace,
	origPath string,
	dir *os.Root,
	leafName, target string,
	expectedParent fs.FileInfo,
	expect *remoteproto.FileStampDTO,
	create, force bool,
	readOnlyOver int64,
) error {
	current, resolved, err := ws.FileRoot(origPath)
	if err != nil {
		return err
	}
	defer current.Close()
	if resolved != target {
		return document.ErrConflict
	}
	curParent, err := current.Stat(filepath.Dir(target))
	if err != nil {
		return err
	}
	if !os.SameFile(curParent, expectedParent) {
		return document.ErrConflict
	}

	if create {
		_, err := dir.Lstat(leafName)
		if err == nil {
			return fs.ErrExist
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}

	info, err := dir.Lstat(leafName)
	if errors.Is(err, fs.ErrNotExist) {
		if force {
			return nil
		}
		return document.ErrConflict
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return document.ErrConflict
	}

	file, opened, err := fsutil.OpenRegular(dir, leafName)
	if err != nil {
		return err
	}
	defer file.Close()
	if !os.SameFile(info, opened) {
		return document.ErrConflict
	}

	if !force && expect != nil && opened.Size() != expect.Size {
		return document.ErrConflict
	}
	if opened.Size() > readOnlyOver {
		if !force && expect != nil && !expect.Sum.IsZero() {
			size, sum, hashErr := hashStream(file)
			if hashErr != nil {
				return hashErr
			}
			if size != expect.Size || sum != expect.Sum {
				return document.ErrConflict
			}
		}
		return document.ErrReadOnly
	}
	if !force && expect != nil && !expect.Sum.IsZero() {
		size, sum, hashErr := hashStream(file)
		if hashErr != nil {
			return hashErr
		}
		if size != expect.Size || sum != expect.Sum {
			return document.ErrConflict
		}
	}

	ro, err := rootFileReadOnly(dir, leafName, info.Mode())
	if err != nil {
		return err
	}
	if ro {
		return document.ErrReadOnly
	}
	return nil
}

func (cs *clientSession) handleFSMutate(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.MutateParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode fs/mutate: %v", err)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return nil, err
	}

	switch p.Op {
	case remoteproto.MutateCreateFile:
		if err := sess.ws.CreateFile(p.Path); err != nil {
			return nil, mapFSError(err)
		}
		return remoteproto.MutateResult{}, nil

	case remoteproto.MutateCreateDir:
		if err := sess.ws.CreateDir(p.Path); err != nil {
			return nil, mapFSError(err)
		}
		return remoteproto.MutateResult{}, nil

	case remoteproto.MutateRename:
		if err := sess.ws.Rename(p.From, p.To); err != nil {
			return nil, mapFSError(err)
		}
		return remoteproto.MutateResult{}, nil

	case remoteproto.MutateMove:
		paths, err := sess.ws.Move(p.Sources, p.DstDir)
		if err != nil {
			return nil, mapFSError(err)
		}
		return remoteproto.MutateResult{Paths: paths}, nil

	case remoteproto.MutateCopy:
		paths, err := sess.ws.CopyContext(ctx, p.Sources, p.DstDir)
		if err != nil {
			return nil, mapFSError(err)
		}
		return remoteproto.MutateResult{Paths: paths}, nil

	case remoteproto.MutateRemove:
		if err := removeWorkspacePaths(sess.ws, p.Sources); err != nil {
			return nil, mapFSError(err)
		}
		return remoteproto.MutateResult{}, nil

	default:
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "unknown mutate op %q", p.Op)
	}
}

func removeWorkspacePaths(ws *workspace.Workspace, sources []string) error {
	if len(sources) == 0 {
		return remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "sources are required")
	}
	rootDir := ws.Root()
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return err
	}
	defer root.Close()

	var errs []error
	for _, src := range sources {
		rel, err := scopedRemoveRel(ws, rootDir, src)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		info, err := root.Lstat(rel)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			if err := root.Remove(rel); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err := root.RemoveAll(rel); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func scopedRemoveRel(ws *workspace.Workspace, rootDir, input string) (string, error) {
	if input == "" {
		return "", workspace.ErrOutsideWorkspace
	}
	abs := input
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(rootDir, abs)
	}
	abs = filepath.Clean(abs)
	if abs == rootDir {
		return "", workspace.ErrOutsideWorkspace
	}
	// Resolve the parent directory through workspace.FileRoot to ensure no
	// parent symlink escapes the workspace, while keeping the final leaf unresolved
	// so removing a symlink removes the link itself.
	parentDir := filepath.Dir(abs)
	leaf := filepath.Base(abs)
	if leaf == "." || leaf == ".." || leaf == "" {
		return "", workspace.ErrOutsideWorkspace
	}
	parentRoot, resolvedParent, err := ws.FileRoot(parentDir)
	if err != nil {
		return "", err
	}
	_ = parentRoot.Close()
	if resolvedParent == "." {
		return leaf, nil
	}
	return filepath.Join(resolvedParent, leaf), nil
}

func (cs *clientSession) handleFSReadme(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.ReadmeParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode fs/readme: %v", err)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return remoteproto.ReadmeResult{Path: sess.ws.Readme()}, nil
}

func (cs *clientSession) handleWatchStart(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.WatchStartParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode watch/start: %v", err)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	watchID := p.WatchID
	if watchID == "" {
		watchID = cs.server.nextID("watch")
	}

	if len(p.Dirs) > 0 {
		sess.ws.WatchDirs(p.Dirs)
	}

	sess.watchMu.Lock()
	sess.subscribers[watchID] = &watchSubscriber{watchID: watchID, client: cs}
	needStart := !sess.watchStarted
	if needStart {
		sess.watchStarted = true
	}
	sess.watchMu.Unlock()

	if needStart {
		if err := sess.ws.Watch(sess.watchCtx, sess.broadcastChanges); err != nil {
			sess.watchMu.Lock()
			sess.watchStarted = false
			delete(sess.subscribers, watchID)
			sess.watchMu.Unlock()
			return nil, mapFSError(err)
		}
	}

	// Wait until the underlying OS watcher (inotify/kqueue) is armed so file
	// writes made immediately after watch/start returns are never missed.
	select {
	case <-sess.watchReady:
	case <-sess.watchCtx.Done():
	case <-ctx.Done():
	}

	cs.stateMu.Lock()
	if cs.watches != nil {
		cs.watches[watchID] = sess
	}
	cs.stateMu.Unlock()

	return remoteproto.WatchStartResult{WatchID: watchID}, nil
}

func (cs *clientSession) handleWatchStop(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.WatchStopParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode watch/stop: %v", err)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return nil, err
	}

	sess.watchMu.Lock()
	if p.WatchID != "" {
		delete(sess.subscribers, p.WatchID)
	} else {
		for id, sub := range sess.subscribers {
			if sub.client == cs {
				delete(sess.subscribers, id)
			}
		}
	}
	sess.watchMu.Unlock()

	cs.stateMu.Lock()
	if p.WatchID != "" {
		delete(cs.watches, p.WatchID)
	} else {
		for id, ws := range cs.watches {
			if ws == sess {
				delete(cs.watches, id)
			}
		}
	}
	cs.stateMu.Unlock()

	return struct{}{}, nil
}

func (cs *clientSession) handleWatchDirs(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.WatchDirsParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode watch/dirs: %v", err)
	}
	sess, err := cs.server.getWorkspace(p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	sess.ws.WatchDirs(p.Dirs)
	return struct{}{}, nil
}

func (ws *workspaceSession) broadcastChanges(changes []workspace.Change) {
	if len(changes) == 0 {
		return
	}
	dtos := make([]remoteproto.WatchEventDTO, 0, len(changes))
	for _, c := range changes {
		op, ok := mapWatchOp(c.Op)
		if !ok {
			continue
		}
		dtos = append(dtos, remoteproto.WatchEventDTO{
			Path:    c.Path,
			Op:      op,
			OldPath: c.OldPath,
			IsDir:   c.IsDir,
		})
	}
	if len(dtos) == 0 {
		return
	}

	ws.watchMu.Lock()
	subs := make([]*watchSubscriber, 0, len(ws.subscribers))
	for _, sub := range ws.subscribers {
		subs = append(subs, sub)
	}
	ws.watchMu.Unlock()

	for _, sub := range subs {
		_ = sub.client.rpc.Notify(sub.client.ctx, remoteproto.NotifyWatchEvents, remoteproto.WatchEventNotification{
			WorkspaceID: ws.id,
			WatchID:     sub.watchID,
			Events:      dtos,
		})
	}
}

func mapWatchOp(op workspace.ChangeOp) (remoteproto.WatchOp, bool) {
	switch op {
	case workspace.Created:
		return remoteproto.WatchCreated, true
	case workspace.Modified:
		return remoteproto.WatchModified, true
	case workspace.Removed:
		return remoteproto.WatchRemoved, true
	case workspace.Renamed:
		return remoteproto.WatchRenamed, true
	case workspace.Hint:
		return remoteproto.WatchHint, true
	case workspace.Degraded:
		return remoteproto.WatchDegraded, true
	default:
		return "", false
	}
}

func rootFileReadOnly(root *os.Root, name string, mode fs.FileMode) (bool, error) {
	if mode.Perm()&0o222 == 0 {
		return true, nil
	}
	f, _, err := fsutil.OpenRegularForWrite(root, name)
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, f.Close()
}

func hashStream(r io.Reader) (int64, remoteproto.SHA256, error) {
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err != nil {
		return 0, remoteproto.SHA256{}, err
	}
	return n, remoteproto.SHA256(h.Sum(nil)), nil
}

func expandTilde(p, home string) string {
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

func mapFSError(err error) error {
	if err == nil {
		return nil
	}
	if rpcErr, ok := errors.AsType[*remoteproto.RPCError](err); ok {
		return rpcErr
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return remoteproto.NewRPCError(remoteproto.CodeCanceled, err.Error())
	case errors.Is(err, workspace.ErrOutsideWorkspace):
		return remoteproto.NewRPCError(remoteproto.CodeOutsideWorkspace, err.Error())
	case errors.Is(err, workspace.ErrIntoSelf):
		return remoteproto.NewRPCError(remoteproto.CodeIntoSelf, err.Error())
	case errors.Is(err, workspace.ErrExists), errors.Is(err, fs.ErrExist):
		return remoteproto.NewRPCError(remoteproto.CodeExists, err.Error())
	case errors.Is(err, workspace.ErrWatchLimit):
		return remoteproto.NewRPCError(remoteproto.CodeWatchLimit, err.Error())
	case errors.Is(err, document.ErrConflict):
		return remoteproto.NewRPCError(remoteproto.CodeConflict, err.Error())
	case errors.Is(err, document.ErrReadOnly):
		return remoteproto.NewRPCError(remoteproto.CodeReadOnly, err.Error())
	case errors.Is(err, fsutil.ErrNotRegular), errors.Is(err, document.ErrNotText):
		return remoteproto.NewRPCError(remoteproto.CodeNotRegular, err.Error())
	case errors.Is(err, fs.ErrNotExist):
		return remoteproto.NewRPCError(remoteproto.CodeNotFound, err.Error())
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS):
		return remoteproto.NewRPCError(remoteproto.CodePermission, err.Error())
	case errors.Is(err, remoteproto.ErrTooLarge):
		return remoteproto.NewRPCError(remoteproto.CodeTooLarge, err.Error())
	default:
		return remoteproto.NewRPCError(remoteproto.CodeInternal, fmt.Sprintf("%v", err))
	}
}
