//go:build linux || darwin

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

const ptyBacklogLimit = 64 * 1024

type ptyStartOptions struct {
	ID         string
	ShellPath  string
	Args       []string
	Dir        string
	Env        []string
	Cols       uint16
	Rows       uint16
	CellWidth  uint16
	CellHeight uint16
}

type ptyExitCallback func(remoteproto.PTYExitNotification)

// remotePTY manages a single pure-Go Unix PTY child process and supports
// detaching and reattaching multiplexed streams across daemon reconnects.
type remotePTY struct {
	id    string
	shell string
	pid   int

	master *os.File
	cmd    *exec.Cmd

	mu            sync.Mutex
	stream        *remoteproto.Stream
	streamWriteMu sync.Mutex
	onExit        ptyExitCallback
	backlog       []byte
	exited        bool
	exitInfo      remoteproto.PTYExitNotification
	closed        bool

	readDone  chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func startRemotePTY(opts ptyStartOptions) (*remotePTY, error) {
	if opts.ShellPath == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "shell path is required")
	}
	if opts.Cols == 0 {
		opts.Cols = 80
	}
	if opts.Rows == 0 {
		opts.Rows = 24
	}

	master, slavePath, err := openPTYMasterAndSlavePath()
	if err != nil {
		return nil, fmt.Errorf("open pty: %w", err)
	}

	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = master.Close()
		return nil, fmt.Errorf("open pty slave %s: %w", slavePath, err)
	}

	if err := setPTYWinsize(master, opts.Cols, opts.Rows, opts.CellWidth, opts.CellHeight); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, fmt.Errorf("set pty winsize: %w", err)
	}

	cmd := exec.Command(opts.ShellPath, opts.Args...)
	cmd.Dir = opts.Dir
	cmd.Env = opts.Env
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, fmt.Errorf("start shell %q: %w", opts.ShellPath, err)
	}
	// Close the slave descriptor in the parent so master reads observe EOF/EIO when the child exits.
	_ = slave.Close()

	p := &remotePTY{
		id:       opts.ID,
		shell:    opts.ShellPath,
		pid:      cmd.Process.Pid,
		master:   master,
		cmd:      cmd,
		readDone: make(chan struct{}),
		done:     make(chan struct{}),
	}

	go p.readMasterLoop()
	go p.waitLoop()
	return p, nil
}

func setPTYWinsize(master *os.File, cols, rows, cellWidth, cellHeight uint16) error {
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	xpix := min(uint32(cols)*uint32(cellWidth), 65535)
	ypix := min(uint32(rows)*uint32(cellHeight), 65535)
	ws := &unix.Winsize{
		Row:    rows,
		Col:    cols,
		Xpixel: uint16(xpix),
		Ypixel: uint16(ypix),
	}
	raw, err := master.SyscallConn()
	if err != nil {
		return err
	}
	var ioctlErr error
	if err := raw.Control(func(fd uintptr) {
		ioctlErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, ws)
	}); err != nil {
		return err
	}
	return ioctlErr
}

func (p *remotePTY) Resize(cols, rows, cellWidth, cellHeight uint16) error {
	p.mu.Lock()
	closed := p.closed || p.exited
	p.mu.Unlock()
	if closed {
		return remoteproto.NewRPCError(remoteproto.CodeNotFound, "pty has exited")
	}
	return setPTYWinsize(p.master, cols, rows, cellWidth, cellHeight)
}

func (p *remotePTY) Attach(stream *remoteproto.Stream, onExit ptyExitCallback) {
	// Acquire streamWriteMu before mu (matching writeToStream's lock order) so
	// readMasterLoop cannot interleave newer PTY output ahead of the reattach backlog.
	p.streamWriteMu.Lock()
	p.mu.Lock()
	oldStream := p.stream
	p.stream = stream
	p.onExit = onExit
	exited := p.exited
	exitInfo := p.exitInfo
	backlog := p.backlog
	p.backlog = nil
	p.mu.Unlock()

	if len(backlog) > 0 && stream != nil {
		p.writeToStreamLocked(stream, backlog)
	}
	if exited && stream != nil {
		_ = stream.CloseWrite()
	}
	p.streamWriteMu.Unlock()

	if oldStream != nil && oldStream != stream {
		_ = oldStream.Close()
	}

	if exited {
		if onExit != nil {
			onExit(exitInfo)
		}
		return
	}

	if stream != nil {
		go p.inputLoop(stream)
	}
}

func (p *remotePTY) Detach(stream *remoteproto.Stream) {
	p.mu.Lock()
	if stream == nil || p.stream == stream {
		p.stream = nil
		p.onExit = nil
	}
	p.mu.Unlock()
}

func (p *remotePTY) writeToStream(stream *remoteproto.Stream, data []byte) {
	p.streamWriteMu.Lock()
	defer p.streamWriteMu.Unlock()
	p.writeToStreamLocked(stream, data)
}

func (p *remotePTY) writeToStreamLocked(stream *remoteproto.Stream, data []byte) {
	if _, err := stream.Write(data); err != nil {
		p.mu.Lock()
		if p.stream == stream {
			p.stream = nil
			p.onExit = nil
		}
		p.appendBacklogLocked(data)
		p.mu.Unlock()
	}
}

func (p *remotePTY) appendBacklogLocked(data []byte) {
	if len(data) >= ptyBacklogLimit {
		p.backlog = append(p.backlog[:0], data[len(data)-ptyBacklogLimit:]...)
		return
	}
	total := len(p.backlog) + len(data)
	if total > ptyBacklogLimit {
		drop := total - ptyBacklogLimit
		copy(p.backlog, p.backlog[drop:])
		p.backlog = p.backlog[:len(p.backlog)-drop]
	}
	p.backlog = append(p.backlog, data...)
}

func (p *remotePTY) readMasterLoop() {
	defer close(p.readDone)
	buf := make([]byte, 16*1024)
	for {
		n, err := p.master.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])

			p.mu.Lock()
			stream := p.stream
			if stream == nil {
				p.appendBacklogLocked(chunk)
			}
			p.mu.Unlock()

			if stream != nil {
				p.writeToStream(stream, chunk)
			}
		}
		if err != nil {
			return
		}
	}
}

func (p *remotePTY) inputLoop(stream *remoteproto.Stream) {
	buf := make([]byte, 8*1024)
	for {
		n, err := stream.Read(buf)
		if n > 0 {
			if _, wErr := p.master.Write(buf[:n]); wErr != nil {
				return
			}
		}
		if err != nil {
			p.Detach(stream)
			return
		}
	}
}

func (p *remotePTY) waitLoop() {
	defer close(p.done)
	err := p.cmd.Wait()

	// Wait briefly for remaining PTY output to flush out of the kernel tty buffer.
	select {
	case <-p.readDone:
	case <-time.After(200 * time.Millisecond):
		_ = p.master.Close()
		<-p.readDone
	}
	_ = p.master.Close()

	info := remoteproto.PTYExitNotification{PTYID: p.id}
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok {
				if ws.Signaled() {
					info.Signal = ws.Signal().String()
					info.ExitCode = 128 + int(ws.Signal())
				} else {
					info.ExitCode = ws.ExitStatus()
				}
			} else {
				info.ExitCode = exitErr.ExitCode()
			}
		} else {
			info.ExitCode = -1
			info.Error = err.Error()
		}
	}

	p.mu.Lock()
	p.exited = true
	p.exitInfo = info
	stream := p.stream
	onExit := p.onExit
	p.stream = nil
	p.onExit = nil
	p.mu.Unlock()

	if stream != nil {
		p.streamWriteMu.Lock()
		_ = stream.CloseWrite()
		p.streamWriteMu.Unlock()
	}
	if onExit != nil {
		onExit(info)
	}
}

func (p *remotePTY) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		stream := p.stream
		p.stream = nil
		p.onExit = nil
		p.mu.Unlock()

		if stream != nil {
			_ = stream.Close()
		}

		// Signal the entire session/process group created by Setsid.
		if p.pid > 0 {
			_ = syscall.Kill(-p.pid, syscall.SIGHUP)
			_ = syscall.Kill(-p.pid, syscall.SIGTERM)
		}
		_ = p.master.Close()

		select {
		case <-p.done:
		case <-time.After(300 * time.Millisecond):
			if p.pid > 0 {
				_ = syscall.Kill(-p.pid, syscall.SIGKILL)
			}
			select {
			case <-p.done:
			case <-time.After(2 * time.Second):
			}
		}
	})
	return nil
}

var _ io.Closer = (*remotePTY)(nil)
