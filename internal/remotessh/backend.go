package remotessh

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"slices"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/workspace"
)

var (
	_ workspace.Backend         = (*WorkspaceBackend)(nil)
	_ workspace.ExternalBackend = (*WorkspaceBackend)(nil)
)

// WorkspaceBackend implements workspace.Backend and workspace.ExternalBackend
// over a remote Session using huncrow-remote RPCs.
// All methods are safe for concurrent use.
type WorkspaceBackend struct {
	session  *Session
	handleID string
	root     string
	exclude  []string

	opMu sync.Mutex // serializes workspace reopen/SetRestricted/reconnect restore

	mu          sync.Mutex
	remoteID    string
	restricted  bool
	closed      bool
	watchActive bool
	watchID     string
	watchFn     func([]workspace.Change)
	watchDirs   []string
	watchStop   chan struct{}
}

func newWorkspaceBackend(session *Session, handleID, remoteID, root string, exclude []string, restricted bool) *WorkspaceBackend {
	return &WorkspaceBackend{
		session:    session,
		handleID:   handleID,
		root:       root,
		exclude:    exclude,
		remoteID:   remoteID,
		restricted: restricted,
	}
}

// HandleID returns the stable client-side workspace handle ID (preserved across
// SetRestricted and Session.Reconnect).
func (b *WorkspaceBackend) HandleID() string {
	return b.handleID
}

// RemoteWorkspaceID returns the current server-side workspace ID on huncrow-remote.
func (b *WorkspaceBackend) RemoteWorkspaceID() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.remoteID
}

// Root returns the resolved remote POSIX root directory path.
func (b *WorkspaceBackend) Root() string {
	return b.root
}

// Restricted reports whether this workspace is currently running in restricted mode.
func (b *WorkspaceBackend) Restricted() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.restricted
}

// SetRestricted updates restricted mode for this workspace on the remote server.
func (b *WorkspaceBackend) SetRestricted(ctx context.Context, restricted bool) error {
	return b.session.SetRestricted(ctx, b.handleID, restricted)
}

func (b *WorkspaceBackend) currentRemoteID() (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return "", ErrSessionClosed
	}
	return b.remoteID, nil
}

// List implements workspace.Backend.
func (b *WorkspaceBackend) List(ctx context.Context, dir string) ([]workspace.Entry, error) {
	wsID, err := b.currentRemoteID()
	if err != nil {
		return nil, err
	}
	var res remoteproto.ListResult
	if err := b.session.Call(ctx, remoteproto.MethodFSList, remoteproto.ListParams{
		WorkspaceID: wsID,
		Dir:         dir,
	}, &res); err != nil {
		return nil, err
	}
	entries := make([]workspace.Entry, len(res.Entries))
	for i, e := range res.Entries {
		entries[i] = workspace.Entry{
			Name:      e.Name,
			Path:      e.Path,
			IsDir:     e.IsDir,
			IsSymlink: e.IsSymlink,
			Outside:   e.Outside,
			Size:      e.Size,
			ModTime:   e.ModTime,
		}
	}
	return entries, nil
}

// CreateFile implements workspace.Backend.
func (b *WorkspaceBackend) CreateFile(ctx context.Context, filePath string) error {
	wsID, err := b.currentRemoteID()
	if err != nil {
		return err
	}
	return b.session.Call(ctx, remoteproto.MethodFSMutate, remoteproto.MutateParams{
		WorkspaceID: wsID,
		Op:          remoteproto.MutateCreateFile,
		Path:        filePath,
	}, nil)
}

// CreateDir implements workspace.Backend.
func (b *WorkspaceBackend) CreateDir(ctx context.Context, dirPath string) error {
	wsID, err := b.currentRemoteID()
	if err != nil {
		return err
	}
	return b.session.Call(ctx, remoteproto.MethodFSMutate, remoteproto.MutateParams{
		WorkspaceID: wsID,
		Op:          remoteproto.MutateCreateDir,
		Path:        dirPath,
	}, nil)
}

// Rename implements workspace.Backend.
func (b *WorkspaceBackend) Rename(ctx context.Context, from, to string) error {
	wsID, err := b.currentRemoteID()
	if err != nil {
		return err
	}
	return b.session.Call(ctx, remoteproto.MethodFSMutate, remoteproto.MutateParams{
		WorkspaceID: wsID,
		Op:          remoteproto.MutateRename,
		From:        from,
		To:          to,
	}, nil)
}

// Move implements workspace.Backend.
func (b *WorkspaceBackend) Move(ctx context.Context, srcs []string, dstDir string) ([]string, error) {
	wsID, err := b.currentRemoteID()
	if err != nil {
		return nil, err
	}
	var res remoteproto.MutateResult
	if err := b.session.Call(ctx, remoteproto.MethodFSMutate, remoteproto.MutateParams{
		WorkspaceID: wsID,
		Op:          remoteproto.MutateMove,
		Sources:     srcs,
		DstDir:      dstDir,
	}, &res); err != nil {
		return nil, err
	}
	return res.Paths, nil
}

// Copy implements workspace.Backend.
func (b *WorkspaceBackend) Copy(ctx context.Context, srcs []string, dstDir string) ([]string, error) {
	wsID, err := b.currentRemoteID()
	if err != nil {
		return nil, err
	}
	var res remoteproto.MutateResult
	if err := b.session.Call(ctx, remoteproto.MethodFSMutate, remoteproto.MutateParams{
		WorkspaceID: wsID,
		Op:          remoteproto.MutateCopy,
		Sources:     srcs,
		DstDir:      dstDir,
	}, &res); err != nil {
		return nil, err
	}
	return res.Paths, nil
}

// Trash implements workspace.Backend by permanently deleting paths on the remote host.
func (b *WorkspaceBackend) Trash(ctx context.Context, paths []string) error {
	wsID, err := b.currentRemoteID()
	if err != nil {
		return err
	}
	return b.session.Call(ctx, remoteproto.MethodFSMutate, remoteproto.MutateParams{
		WorkspaceID: wsID,
		Op:          remoteproto.MutateRemove,
		Sources:     paths,
		Permanent:   true,
	}, nil)
}

// Readme implements workspace.Backend.
func (b *WorkspaceBackend) Readme(ctx context.Context) string {
	wsID, err := b.currentRemoteID()
	if err != nil {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.ReadmeResult
	if err := b.session.Call(ctx, remoteproto.MethodFSReadme, remoteproto.ReadmeParams{
		WorkspaceID: wsID,
	}, &res); err != nil {
		return ""
	}
	return res.Path
}

// ReadFile implements workspace.Backend.
func (b *WorkspaceBackend) ReadFile(ctx context.Context, filePath string, opts workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	wsID, err := b.currentRemoteID()
	if err != nil {
		return workspace.FileReadResult{}, err
	}
	return b.readFile(ctx, wsID, filePath, opts, false)
}

// ReadExternal implements workspace.ExternalBackend.
func (b *WorkspaceBackend) ReadExternal(ctx context.Context, filePath string, opts workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	if _, err := b.currentRemoteID(); err != nil {
		return workspace.FileReadResult{}, err
	}
	return b.readFile(ctx, "", filePath, opts, true)
}

func (b *WorkspaceBackend) readFile(ctx context.Context, wsID, filePath string, opts workspace.ReadFileOptions, external bool) (workspace.FileReadResult, error) {
	if opts.MaxSize < 0 || opts.ReadOnlyOver < 0 {
		return workspace.FileReadResult{}, fmt.Errorf("remotessh: negative read limit (MaxSize=%d, ReadOnlyOver=%d)", opts.MaxSize, opts.ReadOnlyOver)
	}
	if opts.HashOnly {
		method := remoteproto.MethodFSStatFile
		if external {
			method = remoteproto.MethodFSStatExternal
		}
		var st remoteproto.StatFileResult
		if err := b.session.Call(ctx, method, remoteproto.StatFileParams{
			WorkspaceID:   wsID,
			Path:          filePath,
			IncludeSum:    true,
			AllowExternal: external,
		}, &st); err != nil {
			return workspace.FileReadResult{}, err
		}
		if !st.Exists {
			return workspace.FileReadResult{}, os.ErrNotExist
		}
		if !st.IsRegular {
			return workspace.FileReadResult{}, fmt.Errorf("%w: %s", fsutil.ErrNotRegular, filePath)
		}
		return workspace.FileReadResult{
			Size:     st.Stamp.Size,
			ModTime:  st.Stamp.ModTime,
			Sum:      [32]byte(st.Stamp.Sum),
			Target:   st.Stamp.Target,
			ReadOnly: external || st.ReadOnly,
			Mode:     fs.FileMode(st.Mode),
		}, nil
	}

	readOnlyOver := opts.ReadOnlyOver
	if readOnlyOver == 0 {
		readOnlyOver = math.MaxInt64
	}
	method := remoteproto.MethodFSReadFile
	if external {
		method = remoteproto.MethodFSReadExternal
	}
	var res remoteproto.ReadFileResult
	if err := b.session.Call(ctx, method, remoteproto.ReadFileParams{
		WorkspaceID:   wsID,
		Path:          filePath,
		MaxSize:       opts.MaxSize,
		ReadOnlyOver:  readOnlyOver,
		AllowExternal: external,
	}, &res); err != nil {
		return workspace.FileReadResult{}, err
	}

	media := mapProtoMediaKind(res.MediaKind)
	data := res.Data
	sum := [32]byte(res.Stamp.Sum)
	readOnly := external || res.ReadOnly
	if opts.ProbeMedia && media == workspace.FileMediaNone && !res.TooLarge && len(data) > 0 {
		if probed := workspace.ProbeMediaHeader(path.Ext(filePath), data); probed != workspace.FileMediaNone {
			media = probed
			readOnly = true
			data = nil
			sum = [32]byte{}
		}
	}

	return workspace.FileReadResult{
		Data:     data,
		Size:     res.Stamp.Size,
		ModTime:  res.Stamp.ModTime,
		Sum:      sum,
		Target:   res.Stamp.Target,
		ReadOnly: readOnly,
		TooLarge: res.TooLarge,
		Media:    media,
		Mode:     fs.FileMode(res.Mode),
	}, nil
}

// StatFile implements workspace.Backend.
func (b *WorkspaceBackend) StatFile(ctx context.Context, filePath string) (workspace.FileStat, error) {
	wsID, err := b.currentRemoteID()
	if err != nil {
		return workspace.FileStat{}, err
	}
	var res remoteproto.StatFileResult
	if err := b.session.Call(ctx, remoteproto.MethodFSStatFile, remoteproto.StatFileParams{
		WorkspaceID: wsID,
		Path:        filePath,
	}, &res); err != nil {
		return workspace.FileStat{}, err
	}
	return protoStatToWorkspace(filePath, res, false), nil
}

// StatExternal implements workspace.ExternalBackend.
func (b *WorkspaceBackend) StatExternal(ctx context.Context, filePath string) (workspace.FileStat, error) {
	if _, err := b.currentRemoteID(); err != nil {
		return workspace.FileStat{}, err
	}
	var res remoteproto.StatFileResult
	if err := b.session.Call(ctx, remoteproto.MethodFSStatExternal, remoteproto.StatFileParams{
		Path:          filePath,
		AllowExternal: true,
	}, &res); err != nil {
		return workspace.FileStat{}, err
	}
	return protoStatToWorkspace(filePath, res, true), nil
}

// StatBatch implements workspace.Backend.
func (b *WorkspaceBackend) StatBatch(ctx context.Context, paths []string) (map[string]workspace.FileStat, error) {
	wsID, err := b.currentRemoteID()
	if err != nil {
		return nil, err
	}
	var res remoteproto.StatBatchResult
	if err := b.session.Call(ctx, remoteproto.MethodFSStatBatch, remoteproto.StatBatchParams{
		WorkspaceID: wsID,
		Paths:       paths,
	}, &res); err != nil {
		return nil, err
	}
	out := make(map[string]workspace.FileStat, len(res.Files))
	for p, st := range res.Files {
		out[p] = protoStatToWorkspace(p, st, false)
	}
	return out, nil
}

// CheckFile implements workspace.Backend, computing SHA-256 on the remote host
// without transferring file contents over the network.
func (b *WorkspaceBackend) CheckFile(ctx context.Context, filePath string, expect workspace.FileStamp) (workspace.FileCheckResult, error) {
	wsID, err := b.currentRemoteID()
	if err != nil {
		return workspace.FileCheckResult{}, err
	}
	var res remoteproto.CheckFileResult
	if err := b.session.Call(ctx, remoteproto.MethodFSCheckFile, remoteproto.CheckFileParams{
		WorkspaceID: wsID,
		Path:        filePath,
		Expect:      workspaceStampToProto(expect),
	}, &res); err != nil {
		return workspace.FileCheckResult{}, err
	}
	out := workspace.FileCheckResult{
		State: mapProtoCheckState(res.State),
	}
	if res.Current != nil {
		out.Current = protoStampToWorkspace(*res.Current)
	}
	return out, nil
}

// WriteFile implements workspace.Backend with remote atomic write and conflict checks.
func (b *WorkspaceBackend) WriteFile(ctx context.Context, filePath string, data []byte, expect *workspace.FileStamp, opts workspace.WriteFileOptions) (workspace.FileStamp, error) {
	if opts.MaxEditableSize < 0 {
		return workspace.FileStamp{}, fmt.Errorf("remotessh: negative MaxEditableSize %d", opts.MaxEditableSize)
	}
	wsID, err := b.currentRemoteID()
	if err != nil {
		return workspace.FileStamp{}, err
	}
	var expectDTO *remoteproto.FileStampDTO
	if expect != nil {
		dto := workspaceStampToProto(*expect)
		expectDTO = &dto
	}
	readOnlyOver := opts.MaxEditableSize
	if readOnlyOver == 0 {
		readOnlyOver = math.MaxInt64
	}
	var res remoteproto.WriteFileResult
	if err := b.session.Call(ctx, remoteproto.MethodFSWriteFile, remoteproto.WriteFileParams{
		WorkspaceID:  wsID,
		Path:         filePath,
		Data:         data,
		Expect:       expectDTO,
		Force:        opts.Force,
		Recreate:     opts.CreateOnly,
		Mode:         uint32(opts.Perm),
		ReadOnlyOver: readOnlyOver,
	}, &res); err != nil {
		return workspace.FileStamp{}, err
	}
	return protoStampToWorkspace(res.Stamp), nil
}

// Watch implements workspace.Backend.
func (b *WorkspaceBackend) Watch(ctx context.Context, fn func([]workspace.Change)) error {
	if fn == nil {
		return errors.New("remotessh: Watch requires a callback")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	b.opMu.Lock()
	defer b.opMu.Unlock()

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return ErrSessionClosed
	}
	if b.watchStop != nil {
		close(b.watchStop)
		b.watchStop = nil
	}
	wsID := b.remoteID
	dirs := slices.Clone(b.watchDirs)
	b.watchFn = fn
	b.watchActive = true
	b.watchID = ""
	stopCh := make(chan struct{})
	b.watchStop = stopCh
	b.mu.Unlock()

	var res remoteproto.WatchStartResult
	if err := b.session.Call(ctx, remoteproto.MethodWatchStart, remoteproto.WatchStartParams{
		WorkspaceID: wsID,
		Dirs:        dirs,
	}, &res); err != nil {
		b.mu.Lock()
		if b.watchStop == stopCh {
			close(stopCh)
			b.watchStop = nil
			b.watchActive = false
			b.watchFn = nil
		}
		b.mu.Unlock()
		return err
	}

	b.mu.Lock()
	if b.watchStop == stopCh {
		b.watchID = res.WatchID
	}
	b.mu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
			b.stopWatchOnCancel(stopCh)
		case <-stopCh:
		}
	}()
	return nil
}

func (b *WorkspaceBackend) stopWatchOnCancel(stopCh chan struct{}) {
	b.mu.Lock()
	if b.watchStop != stopCh {
		b.mu.Unlock()
		return
	}
	close(stopCh)
	b.watchStop = nil
	b.watchActive = false
	b.watchFn = nil
	wsID := b.remoteID
	watchID := b.watchID
	b.watchID = ""
	b.mu.Unlock()

	if wsID != "" && watchID != "" {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = b.session.Call(stopCtx, remoteproto.MethodWatchStop, remoteproto.WatchStopParams{
			WorkspaceID: wsID,
			WatchID:     watchID,
		}, nil)
		cancel()
	}
}

// WatchDirs implements workspace.Backend.
func (b *WorkspaceBackend) WatchDirs(dirs []string) {
	cloned := slices.Clone(dirs)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.watchDirs = cloned
	active := b.watchActive
	wsID := b.remoteID
	b.mu.Unlock()

	if !active || wsID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = b.session.Call(ctx, remoteproto.MethodWatchDirs, remoteproto.WatchDirsParams{
			WorkspaceID: wsID,
			Dirs:        cloned,
		}, nil)
	}()
}

func (b *WorkspaceBackend) deliverWatchNotification(notif remoteproto.WatchEventNotification) {
	b.mu.Lock()
	if b.closed || !b.watchActive || b.watchFn == nil {
		b.mu.Unlock()
		return
	}
	if b.watchID != "" && notif.WatchID != "" && notif.WatchID != b.watchID {
		b.mu.Unlock()
		return
	}
	fn := b.watchFn
	b.mu.Unlock()

	changes := make([]workspace.Change, 0, len(notif.Events))
	for _, ev := range notif.Events {
		op, ok := mapProtoWatchOp(ev.Op)
		if !ok {
			continue
		}
		changes = append(changes, workspace.Change{
			Path:    ev.Path,
			Op:      op,
			OldPath: ev.OldPath,
			IsDir:   ev.IsDir,
		})
	}
	if len(changes) > 0 {
		fn(changes)
	}
}

func (b *WorkspaceBackend) restoreAfterReconnect(ctx context.Context, daemonChanged bool) error {
	b.opMu.Lock()
	defer b.opMu.Unlock()

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	curRemoteID := b.remoteID
	restricted := b.restricted
	watchActive := b.watchActive
	watchDirs := slices.Clone(b.watchDirs)
	b.mu.Unlock()

	reopen := func() (string, error) {
		var openRes remoteproto.WorkspaceOpenResult
		if err := b.session.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{
			Root:       b.root,
			Exclude:    b.exclude,
			Restricted: restricted,
		}, &openRes); err != nil {
			return "", err
		}
		b.mu.Lock()
		oldID := b.remoteID
		b.remoteID = openRes.WorkspaceID
		b.mu.Unlock()
		b.session.remapWorkspaceRemoteID(b, oldID, openRes.WorkspaceID)
		return openRes.WorkspaceID, nil
	}

	if daemonChanged || curRemoteID == "" {
		newID, err := reopen()
		if err != nil {
			return err
		}
		curRemoteID = newID
	}

	if !watchActive {
		return nil
	}

	var startRes remoteproto.WatchStartResult
	err := b.session.Call(ctx, remoteproto.MethodWatchStart, remoteproto.WatchStartParams{
		WorkspaceID: curRemoteID,
		Dirs:        watchDirs,
	}, &startRes)
	if err != nil && (errors.Is(err, remoteproto.ErrNotFound) || errors.Is(err, os.ErrNotExist)) {
		// Daemon restarted or dropped the workspace; reopen and re-subscribe.
		newID, openErr := reopen()
		if openErr != nil {
			return openErr
		}
		curRemoteID = newID
		err = b.session.Call(ctx, remoteproto.MethodWatchStart, remoteproto.WatchStartParams{
			WorkspaceID: curRemoteID,
			Dirs:        watchDirs,
		}, &startRes)
	}
	if err != nil {
		return err
	}
	b.mu.Lock()
	if !b.closed && b.watchActive {
		b.watchID = startRes.WatchID
	}
	b.mu.Unlock()
	return nil
}

func (b *WorkspaceBackend) setRestricted(ctx context.Context, restricted bool) error {
	b.opMu.Lock()
	defer b.opMu.Unlock()

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return ErrSessionClosed
	}
	if b.restricted == restricted {
		b.mu.Unlock()
		return nil
	}
	oldID := b.remoteID
	watchActive := b.watchActive
	watchDirs := slices.Clone(b.watchDirs)
	b.mu.Unlock()

	var openRes remoteproto.WorkspaceOpenResult
	if err := b.session.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{
		Root:       b.root,
		Exclude:    b.exclude,
		Restricted: restricted,
	}, &openRes); err != nil {
		return err
	}

	var newWatchID string
	if watchActive {
		var watchRes remoteproto.WatchStartResult
		if err := b.session.Call(ctx, remoteproto.MethodWatchStart, remoteproto.WatchStartParams{
			WorkspaceID: openRes.WorkspaceID,
			Dirs:        watchDirs,
		}, &watchRes); err != nil {
			_ = b.session.callBestEffortCloseWorkspace(openRes.WorkspaceID)
			return err
		}
		newWatchID = watchRes.WatchID
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		_ = b.session.callBestEffortCloseWorkspace(openRes.WorkspaceID)
		return ErrSessionClosed
	}
	b.remoteID = openRes.WorkspaceID
	b.restricted = restricted
	if watchActive {
		b.watchID = newWatchID
	}
	b.mu.Unlock()

	b.session.remapWorkspaceRemoteID(b, oldID, openRes.WorkspaceID)
	_ = b.session.callBestEffortCloseWorkspace(oldID)
	return nil
}

func (b *WorkspaceBackend) markSessionClosed() {
	b.mu.Lock()
	b.closed = true
	b.watchActive = false
	b.watchFn = nil
	if b.watchStop != nil {
		close(b.watchStop)
		b.watchStop = nil
	}
	b.mu.Unlock()
}

// Close implements workspace.Backend. It is idempotent and safe to call from
// inside a Watch callback.
func (b *WorkspaceBackend) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	remoteID := b.remoteID
	watchID := b.watchID
	b.watchActive = false
	b.watchFn = nil
	b.watchID = ""
	if b.watchStop != nil {
		close(b.watchStop)
		b.watchStop = nil
	}
	b.mu.Unlock()

	b.session.unregisterWorkspace(b, remoteID)

	if remoteID != "" {
		// Dispatch close RPC without deadlocking if invoked from a Watch callback.
		done := make(chan struct{})
		go func() {
			defer close(done)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if watchID != "" {
				_ = b.session.Call(ctx, remoteproto.MethodWatchStop, remoteproto.WatchStopParams{
					WorkspaceID: remoteID,
					WatchID:     watchID,
				}, nil)
			}
			_ = b.session.Call(ctx, remoteproto.MethodWorkspaceClose, remoteproto.WorkspaceCloseParams{
				WorkspaceID: remoteID,
			}, nil)
		}()
		select {
		case <-done:
		case <-time.After(250 * time.Millisecond):
		}
	}
	return nil
}

type translatedRPCError struct {
	sentinel error
	cause    error
}

func (e translatedRPCError) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return e.sentinel.Error()
}

func (e translatedRPCError) Unwrap() []error {
	return []error{e.sentinel, e.cause}
}

func translateRPCError(err error) error {
	if err == nil {
		return nil
	}
	rpcErr, ok := errors.AsType[*remoteproto.RPCError](err)
	if !ok {
		return err
	}
	var sentinel error
	switch rpcErr.Code {
	case remoteproto.CodeNotFound:
		sentinel = os.ErrNotExist
	case remoteproto.CodePermission:
		sentinel = os.ErrPermission
	case remoteproto.CodeConflict:
		sentinel = workspace.ErrConflict
	case remoteproto.CodeExists:
		sentinel = workspace.ErrExists
	case remoteproto.CodeOutsideWorkspace:
		sentinel = workspace.ErrOutsideWorkspace
	case remoteproto.CodeIntoSelf:
		sentinel = workspace.ErrIntoSelf
	case remoteproto.CodeReadOnly:
		sentinel = workspace.ErrReadOnly
	case remoteproto.CodeWatchLimit:
		sentinel = workspace.ErrWatchLimit
	case remoteproto.CodeNotRegular:
		sentinel = fsutil.ErrNotRegular
	case remoteproto.CodeCanceled:
		sentinel = context.Canceled
	default:
		return err
	}
	return translatedRPCError{sentinel: sentinel, cause: rpcErr}
}

func osErrNotExist() error {
	return os.ErrNotExist
}

func protoStatToWorkspace(filePath string, st remoteproto.StatFileResult, external bool) workspace.FileStat {
	return workspace.FileStat{
		Path:      filePath,
		Target:    st.Stamp.Target,
		Size:      st.Stamp.Size,
		ModTime:   st.Stamp.ModTime,
		IsDir:     st.IsDir,
		IsRegular: st.IsRegular,
		IsSymlink: st.IsSymlink,
		Mode:      fs.FileMode(st.Mode),
		ReadOnly:  external || st.ReadOnly,
		Exists:    st.Exists,
	}
}

func workspaceStampToProto(s workspace.FileStamp) remoteproto.FileStampDTO {
	return remoteproto.FileStampDTO{
		Size:    s.Size,
		ModTime: s.ModTime.UTC(),
		Sum:     remoteproto.SHA256(s.Sum),
		Target:  s.Target,
	}
}

func protoStampToWorkspace(d remoteproto.FileStampDTO) workspace.FileStamp {
	return workspace.FileStamp{
		Size:    d.Size,
		ModTime: d.ModTime,
		Sum:     [32]byte(d.Sum),
		Target:  d.Target,
	}
}

func mapProtoMediaKind(kind string) workspace.FileMediaKind {
	switch kind {
	case "video":
		return workspace.FileMediaVideo
	case "audio":
		return workspace.FileMediaAudio
	default:
		return workspace.FileMediaNone
	}
}

func mapProtoCheckState(state remoteproto.FileCheckState) workspace.FileCheckState {
	switch state {
	case remoteproto.FileUnchanged:
		return workspace.FileUnchanged
	case remoteproto.FileDeleted:
		return workspace.FileDeleted
	default:
		return workspace.FileModified
	}
}

func mapProtoWatchOp(op remoteproto.WatchOp) (workspace.ChangeOp, bool) {
	switch op {
	case remoteproto.WatchCreated:
		return workspace.Created, true
	case remoteproto.WatchModified:
		return workspace.Modified, true
	case remoteproto.WatchRemoved:
		return workspace.Removed, true
	case remoteproto.WatchRenamed:
		return workspace.Renamed, true
	case remoteproto.WatchHint:
		return workspace.Hint, true
	case remoteproto.WatchDegraded:
		return workspace.Degraded, true
	default:
		return 0, false
	}
}
