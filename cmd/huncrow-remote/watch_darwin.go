//go:build darwin

package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/workspace"
	"golang.org/x/sys/unix"
)

const (
	maxKqueueVnodeFDs        = 1024
	kqueueCappedPollInterval = 250 * time.Millisecond
	kqueueVnodeFlags         = unix.NOTE_WRITE | unix.NOTE_DELETE | unix.NOTE_RENAME | unix.NOTE_EXTEND | unix.NOTE_ATTRIB | unix.NOTE_REVOKE
)

type kqueueWatcher struct {
	root string
	opts workspace.WatchOptions

	mu       sync.Mutex
	kq       int
	wakeR    int
	wakeW    int
	fds      map[string]int // rel path ("." for root) -> O_EVTONLY fd
	snapshot map[string]pollEntry
	capped   bool
	closed   bool
	active   int
	freed    bool
}

func newRemoteWatcher(ctx context.Context, dir string, o workspace.WatchOptions) (workspace.Watcher, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fs.ErrInvalid
	}

	kq, err := unix.Kqueue()
	if err != nil {
		if errors.Is(err, unix.EMFILE) || errors.Is(err, unix.ENFILE) {
			return nil, workspace.ErrWatchLimit
		}
		return nil, err
	}
	var pipeFDs [2]int
	if err := unix.Pipe(pipeFDs[:]); err != nil {
		_ = unix.Close(kq)
		if errors.Is(err, unix.EMFILE) || errors.Is(err, unix.ENFILE) {
			return nil, workspace.ErrWatchLimit
		}
		return nil, err
	}
	_ = unix.SetNonblock(pipeFDs[0], true)
	_ = unix.SetNonblock(pipeFDs[1], true)

	wakeEvent := []unix.Kevent_t{{
		Ident:  uint64(pipeFDs[0]),
		Filter: unix.EVFILT_READ,
		Flags:  unix.EV_ADD | unix.EV_ENABLE | unix.EV_CLEAR,
	}}
	if _, err := unix.Kevent(kq, wakeEvent, nil, nil); err != nil {
		_ = unix.Close(pipeFDs[0])
		_ = unix.Close(pipeFDs[1])
		_ = unix.Close(kq)
		return nil, err
	}

	w := &kqueueWatcher{
		root:  dir,
		opts:  o,
		kq:    kq,
		wakeR: pipeFDs[0],
		wakeW: pipeFDs[1],
		fds:   make(map[string]int),
	}

	// Register the root directory vnode BEFORE the initial snapshot scan so
	// changes occurring during scanWatchTree are queued in kqueue rather than lost.
	if err := w.addWatchLocked(".", true); err != nil {
		_ = w.Close()
		return nil, err
	}
	snap, err := scanWatchTree(ctx, dir, o)
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	w.snapshot = snap
	if err := w.syncFDsLocked(); err != nil {
		_ = w.Close()
		return nil, err
	}
	return w, nil
}

func (w *kqueueWatcher) Next(ctx context.Context) ([]workspace.WatchEvent, error) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil, errors.New("watch closed")
	}
	w.active++
	kq := w.kq
	wakeR := w.wakeR
	w.mu.Unlock()

	defer func() {
		w.mu.Lock()
		w.active--
		if w.closed && w.active == 0 {
			w.freeLocked()
		}
		w.mu.Unlock()
	}()

	stopWake := context.AfterFunc(ctx, w.wake)
	defer stopWake()

	evBuf := make([]unix.Kevent_t, 64)
	var drainBuf [64]byte

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return nil, errors.New("watch closed")
		}
		capped := w.capped
		w.mu.Unlock()

		var ts *unix.Timespec
		if capped {
			t := unix.NsecToTimespec(kqueueCappedPollInterval.Nanoseconds())
			ts = &t
		}

		n, err := unix.Kevent(kq, nil, evBuf, ts)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}

		// Drain wake pipe if triggered, and collect any FDs whose vnode was
		// deleted, renamed, or revoked (e.g. atomic save replacing the inode).
		var staleFDs []int
		for i := 0; i < n; i++ {
			ev := evBuf[i]
			if ev.Filter == unix.EVFILT_READ && int(ev.Ident) == wakeR {
				for {
					rn, rErr := unix.Read(wakeR, drainBuf[:])
					if rn <= 0 || rErr != nil {
						break
					}
				}
				continue
			}
			if ev.Filter == unix.EVFILT_VNODE && ev.Fflags&(unix.NOTE_DELETE|unix.NOTE_RENAME|unix.NOTE_REVOKE) != 0 {
				staleFDs = append(staleFDs, int(ev.Ident))
			}
		}

		if err := ctx.Err(); err != nil {
			return nil, err
		}
		w.mu.Lock()
		closed := w.closed
		w.mu.Unlock()
		if closed {
			return nil, errors.New("watch closed")
		}

		if _, statErr := os.Stat(w.root); errors.Is(statErr, fs.ErrNotExist) {
			return []workspace.WatchEvent{{Op: workspace.Removed, Path: ".", IsDir: true}}, nil
		}

		next, scanErr := scanWatchTree(ctx, w.root, w.opts)
		if scanErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}

		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return nil, errors.New("watch closed")
		}
		for _, fd := range staleFDs {
			for rel, curFD := range w.fds {
				if curFD == fd {
					_ = unix.Close(curFD)
					delete(w.fds, rel)
					break
				}
			}
		}
		prev := w.snapshot
		w.snapshot = next
		_ = w.syncFDsLocked()
		w.mu.Unlock()

		events := diffPollSnapshots(prev, next, w.opts)
		if len(events) > 0 {
			return events, nil
		}
	}
}

func (w *kqueueWatcher) wake() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.freed || w.wakeW < 0 {
		return
	}
	var b [1]byte
	_, _ = unix.Write(w.wakeW, b[:])
}

func (w *kqueueWatcher) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	if w.active == 0 {
		w.freeLocked()
		return nil
	}
	// Wake any blocked Kevent under w.mu (wakeW is O_NONBLOCK) so Next exits
	// immediately and frees FDs safely without risking FD-reuse write-through.
	if !w.freed && w.wakeW >= 0 {
		var b [1]byte
		_, _ = unix.Write(w.wakeW, b[:])
	}
	return nil
}

func (w *kqueueWatcher) freeLocked() {
	if w.freed {
		return
	}
	w.freed = true
	for rel, fd := range w.fds {
		_ = unix.Close(fd)
		delete(w.fds, rel)
	}
	if w.wakeR >= 0 {
		_ = unix.Close(w.wakeR)
		w.wakeR = -1
	}
	if w.wakeW >= 0 {
		_ = unix.Close(w.wakeW)
		w.wakeW = -1
	}
	if w.kq >= 0 {
		_ = unix.Close(w.kq)
		w.kq = -1
	}
}

// syncFDsLocked reconciles watched EVFILT_VNODE descriptors with w.snapshot.
// Directories are registered first (ensuring fast create/remove/rename events),
// followed by regular files up to maxKqueueVnodeFDs.
func (w *kqueueWatcher) syncFDsLocked() error {
	if w.closed || w.freed {
		return nil
	}

	desired := make(map[string]bool, len(w.snapshot)+1)
	desired["."] = true
	dirs := make([]string, 0, 16)
	files := make([]string, 0, len(w.snapshot))
	for rel, ent := range w.snapshot {
		desired[rel] = true
		if ent.isDir {
			dirs = append(dirs, rel)
		} else {
			files = append(files, rel)
		}
	}

	// Close FDs for paths that no longer exist in the snapshot.
	for rel, fd := range w.fds {
		if !desired[rel] {
			_ = unix.Close(fd)
			delete(w.fds, rel)
		}
	}

	slices.Sort(dirs)
	slices.Sort(files)

	w.capped = false
	if err := w.addWatchLocked(".", true); err != nil {
		return err
	}
	for _, d := range dirs {
		if err := w.addWatchLocked(d, false); err != nil {
			return err
		}
	}
	for _, f := range files {
		if err := w.addWatchLocked(f, false); err != nil {
			return err
		}
	}
	return nil
}

func (w *kqueueWatcher) addWatchLocked(rel string, required bool) error {
	if _, exists := w.fds[rel]; exists {
		return nil
	}
	if len(w.fds) >= maxKqueueVnodeFDs {
		w.capped = true
		return nil
	}
	fullPath := w.root
	openFlags := unix.O_EVTONLY | unix.O_CLOEXEC
	if rel != "." {
		fullPath = filepath.Join(w.root, filepath.FromSlash(rel))
		openFlags |= unix.O_SYMLINK
	}
	fd, err := unix.Open(fullPath, openFlags, 0)
	if err != nil {
		if errors.Is(err, unix.EMFILE) || errors.Is(err, unix.ENFILE) {
			w.capped = true
			if required {
				return workspace.ErrWatchLimit
			}
			return nil
		}
		if required {
			return err
		}
		return nil
	}
	change := []unix.Kevent_t{{
		Ident:  uint64(fd),
		Filter: unix.EVFILT_VNODE,
		Flags:  unix.EV_ADD | unix.EV_ENABLE | unix.EV_CLEAR,
		Fflags: kqueueVnodeFlags,
	}}
	if _, err := unix.Kevent(w.kq, change, nil, nil); err != nil {
		_ = unix.Close(fd)
		if required {
			return err
		}
		return nil
	}
	w.fds[rel] = fd
	return nil
}
