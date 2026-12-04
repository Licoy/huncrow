//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/unix"

	"github.com/Licoy/huncrow/internal/workspace"
)

const linuxWatchMask uint32 = unix.IN_CREATE |
	unix.IN_DELETE |
	unix.IN_MODIFY |
	unix.IN_CLOSE_WRITE |
	unix.IN_ATTRIB |
	unix.IN_MOVED_FROM |
	unix.IN_MOVED_TO |
	unix.IN_DELETE_SELF |
	unix.IN_MOVE_SELF |
	unix.IN_ONLYDIR |
	unix.IN_DONT_FOLLOW

type linuxInotifyWatcher struct {
	root  string
	opts  workspace.WatchOptions
	fd    int
	wakeR int
	wakeW int

	mu      sync.Mutex
	wdToRel map[int32]string
	relToWD map[string]int32

	eventsCh chan []workspace.WatchEvent
	errCh    chan error

	closeOnce sync.Once
	stopCh    chan struct{}
	doneCh    chan struct{}
}

func newRemoteWatcher(ctx context.Context, dir string, o workspace.WatchOptions) (workspace.Watcher, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, mapInotifyError(err)
	}

	var pipeFDs [2]int
	if err := unix.Pipe2(pipeFDs[:], unix.O_CLOEXEC|unix.O_NONBLOCK); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}

	w := &linuxInotifyWatcher{
		root:     dir,
		opts:     o,
		fd:       fd,
		wakeR:    pipeFDs[0],
		wakeW:    pipeFDs[1],
		wdToRel:  make(map[int32]string),
		relToWD:  make(map[string]int32),
		eventsCh: make(chan []workspace.WatchEvent, 32),
		errCh:    make(chan error, 1),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}

	if err := w.registerInitial(ctx); err != nil {
		_ = unix.Close(w.fd)
		_ = unix.Close(w.wakeR)
		_ = unix.Close(w.wakeW)
		return nil, err
	}

	go w.loop()
	return w, nil
}

func (w *linuxInotifyWatcher) registerInitial(ctx context.Context) error {
	if err := w.addDir("."); err != nil {
		return err
	}
	if !w.opts.Recursive {
		return nil
	}
	if _, err := w.walkAndWatch(ctx, ".", false); err != nil {
		return err
	}
	return nil
}

func (w *linuxInotifyWatcher) walkAndWatch(ctx context.Context, baseRel string, emitCreated bool) ([]workspace.WatchEvent, error) {
	baseAbs := w.absPath(baseRel)
	var created []workspace.WatchEvent
	err := filepath.WalkDir(baseAbs, func(p string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) || errors.Is(walkErr, fs.ErrPermission) {
				return nil
			}
			return nil
		}
		if p == baseAbs {
			return nil
		}
		rel, err := filepath.Rel(w.root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		// Never follow symlinks when registering recursive watches.
		if d.Type()&fs.ModeSymlink != 0 {
			if emitCreated && (w.opts.Ignore == nil || !w.opts.Ignore(rel, false)) {
				created = append(created, workspace.WatchEvent{Op: workspace.Created, Path: rel, IsDir: false})
			}
			return nil
		}
		if !d.IsDir() {
			if emitCreated && (w.opts.Ignore == nil || !w.opts.Ignore(rel, false)) {
				created = append(created, workspace.WatchEvent{Op: workspace.Created, Path: rel, IsDir: false})
			}
			return nil
		}
		if w.opts.Ignore != nil && w.opts.Ignore(rel, true) {
			return filepath.SkipDir
		}
		if emitCreated {
			created = append(created, workspace.WatchEvent{Op: workspace.Created, Path: rel, IsDir: true})
		}
		if err := w.addDir(rel); err != nil {
			if errors.Is(err, workspace.ErrWatchLimit) {
				return err
			}
			// Directory may have vanished concurrently during walk.
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) {
				return filepath.SkipDir
			}
			return nil
		}
		return nil
	})
	return created, err
}

func (w *linuxInotifyWatcher) absPath(rel string) string {
	if rel == "" || rel == "." {
		return w.root
	}
	return filepath.Join(w.root, filepath.FromSlash(rel))
}

func (w *linuxInotifyWatcher) addDir(rel string) error {
	abs := w.absPath(rel)
	wd, err := unix.InotifyAddWatch(w.fd, abs, linuxWatchMask)
	if err != nil {
		return mapInotifyError(err)
	}
	w.mu.Lock()
	if oldRel, exists := w.wdToRel[int32(wd)]; exists && oldRel != rel {
		delete(w.relToWD, oldRel)
	}
	w.wdToRel[int32(wd)] = rel
	w.relToWD[rel] = int32(wd)
	w.mu.Unlock()
	return nil
}

func (w *linuxInotifyWatcher) removeWD(wd int32) {
	w.mu.Lock()
	if rel, ok := w.wdToRel[wd]; ok {
		delete(w.wdToRel, wd)
		if cur, exists := w.relToWD[rel]; exists && cur == wd {
			delete(w.relToWD, rel)
		}
	}
	w.mu.Unlock()
}

func (w *linuxInotifyWatcher) remapSubtree(oldPrefix, newPrefix string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for wd, rel := range w.wdToRel {
		if rel == oldPrefix || strings.HasPrefix(rel, oldPrefix+"/") {
			updated := newPrefix + strings.TrimPrefix(rel, oldPrefix)
			delete(w.relToWD, rel)
			w.wdToRel[wd] = updated
			w.relToWD[updated] = wd
		}
	}
}

func (w *linuxInotifyWatcher) removeSubtree(prefix string) {
	var wds []int32
	w.mu.Lock()
	for wd, rel := range w.wdToRel {
		if rel == prefix || strings.HasPrefix(rel, prefix+"/") {
			wds = append(wds, wd)
			delete(w.wdToRel, wd)
			delete(w.relToWD, rel)
		}
	}
	w.mu.Unlock()
	for _, wd := range wds {
		_, _ = unix.InotifyRmWatch(w.fd, uint32(wd))
	}
}

func (w *linuxInotifyWatcher) dirForWD(wd int32) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	rel, ok := w.wdToRel[wd]
	return rel, ok
}

func (w *linuxInotifyWatcher) loop() {
	defer close(w.doneCh)
	defer func() {
		_ = unix.Close(w.fd)
		_ = unix.Close(w.wakeR)
		_ = unix.Close(w.wakeW)
	}()

	buf := make([]byte, 64*1024)
	fds := []unix.PollFd{
		{Fd: int32(w.fd), Events: unix.POLLIN},
		{Fd: int32(w.wakeR), Events: unix.POLLIN},
	}

	for {
		n, err := unix.Poll(fds, -1)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			w.sendErr(err)
			return
		}
		if n <= 0 {
			continue
		}
		if fds[1].Revents != 0 {
			return
		}
		if fds[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
			w.sendErr(errors.New("inotify descriptor closed"))
			return
		}
		if fds[0].Revents&unix.POLLIN == 0 {
			continue
		}

		for {
			nr, readErr := unix.Read(w.fd, buf)
			if readErr != nil {
				if errors.Is(readErr, unix.EAGAIN) || errors.Is(readErr, unix.EWOULDBLOCK) {
					break
				}
				if errors.Is(readErr, unix.EINTR) {
					continue
				}
				w.sendErr(readErr)
				return
			}
			if nr <= 0 {
				break
			}

			raw := parseInotifyBuffer(buf[:nr], binary.NativeEndian)
			detailed := translateInotifyDetailed(raw, w.dirForWD, w.opts.Ignore, w.opts.HintsOnly)

			// Maintain dynamic watch set for created, renamed, and removed directories
			// using detailed events BEFORE collapsing to HintsOnly for delivery.
			extraHints, watchErr := w.syncWatches(raw, detailed)

			events := detailed
			if w.opts.HintsOnly {
				events = collapseWatchEventsToHints(append(detailed, extraHints...), w.opts.Ignore)
			} else if len(extraHints) > 0 {
				events = append(events, extraHints...)
			}
			if len(events) > 0 {
				select {
				case w.eventsCh <- events:
				case <-w.stopCh:
					return
				}
			}
			if watchErr != nil {
				w.sendErr(watchErr)
				return
			}
		}
	}
}

func (w *linuxInotifyWatcher) syncWatches(raw []inotifyRawEvent, events []workspace.WatchEvent) ([]workspace.WatchEvent, error) {
	for _, ev := range raw {
		if ev.Mask&inIgnored != 0 {
			w.removeWD(ev.Wd)
		}
	}
	if !w.opts.Recursive {
		return nil, nil
	}

	var hints []workspace.WatchEvent
	for _, ev := range events {
		if !ev.IsDir {
			continue
		}
		switch ev.Op {
		case workspace.Renamed:
			if ev.OldPath != "" && ev.Path != "" {
				if w.opts.Ignore != nil && w.opts.Ignore(ev.Path, true) {
					w.removeSubtree(ev.OldPath)
				} else {
					w.remapSubtree(ev.OldPath, ev.Path)
				}
			}
		case workspace.Removed:
			if ev.Path != "" && ev.Path != "." {
				w.removeSubtree(ev.Path)
			}
		case workspace.Created:
			if ev.Path == "" || ev.Path == "." {
				continue
			}
			if w.opts.Ignore != nil && w.opts.Ignore(ev.Path, true) {
				continue
			}
			if err := w.addDir(ev.Path); err != nil {
				if errors.Is(err, workspace.ErrWatchLimit) {
					return hints, err
				}
				continue
			}
			discovered, err := w.walkAndWatch(context.Background(), ev.Path, true)
			if len(discovered) > 0 {
				hints = append(hints, discovered...)
			}
			if err != nil {
				if errors.Is(err, workspace.ErrWatchLimit) {
					return hints, err
				}
			}
			// Files may have been created inside the new directory before the watch attached.
			hints = append(hints, workspace.WatchEvent{Op: workspace.Hint, Path: path.Clean(ev.Path), IsDir: true})
		}
	}
	return hints, nil
}

func (w *linuxInotifyWatcher) sendErr(err error) {
	select {
	case w.errCh <- err:
	default:
	}
}

func (w *linuxInotifyWatcher) Next(ctx context.Context) ([]workspace.WatchEvent, error) {
	select {
	case evs := <-w.eventsCh:
		return evs, nil
	case err := <-w.errCh:
		return nil, err
	case <-w.stopCh:
		return nil, errors.New("watch closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (w *linuxInotifyWatcher) Close() error {
	w.closeOnce.Do(func() {
		close(w.stopCh)
		_, _ = unix.Write(w.wakeW, []byte{1})
	})
	<-w.doneCh
	return nil
}

func mapInotifyError(err error) error {
	if errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EMFILE) || errors.Is(err, unix.ENFILE) || errors.Is(err, unix.ENOMEM) {
		return fmt.Errorf("%w: %v", workspace.ErrWatchLimit, err)
	}
	return err
}
