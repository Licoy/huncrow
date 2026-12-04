package remotessh

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

// PTYOptions configures opening a remote interactive shell PTY over a Session.
// It is a plain value type; mutate on a single goroutine.
type PTYOptions struct {
	WorkspaceID string // optional handle ID or remote workspace ID
	Dir         string
	Shell       string
	Args        []string
	Env         map[string]string
	Cols        int
	Rows        int
	CellWidth   int
	CellHeight  int
	Version     string // defaults to Session's AppVersion
}

// OpenPTY opens a multiplexed data stream and starts a remote PTY on
// huncrow-remote. The returned *RemotePTYConn implements io.ReadWriteCloser,
// Resize, and ResizePixels (compatible with MyGo plugins/terminal Options.Conn),
// and survives Session.Reconnect transparently when backed by the daemon.
func (s *Session) OpenPTY(ctx context.Context, opts PTYOptions) (*RemotePTYConn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	mux, err := s.activeMux()
	if err != nil {
		return nil, err
	}
	stream, err := mux.OpenStream(ctx)
	if err != nil {
		return nil, err
	}

	ver := opts.Version
	if ver == "" {
		ver = s.appVersion
	}
	cols := clampUint16(opts.Cols)
	rows := clampUint16(opts.Rows)
	cellW := clampUint16(opts.CellWidth)
	cellH := clampUint16(opts.CellHeight)

	var res remoteproto.PTYOpenResult
	err = s.Call(ctx, remoteproto.MethodPTYOpen, remoteproto.PTYOpenParams{
		WorkspaceID: s.resolveWorkspaceID(opts.WorkspaceID),
		StreamID:    stream.ID(),
		Dir:         opts.Dir,
		Shell:       opts.Shell,
		Args:        opts.Args,
		Env:         opts.Env,
		Cols:        cols,
		Rows:        rows,
		CellWidth:   cellW,
		CellHeight:  cellH,
		Version:     ver,
	}, &res)
	if err != nil {
		_ = stream.Close()
		return nil, err
	}

	conn := &RemotePTYConn{
		session:       s,
		ptyID:         res.PTYID,
		pid:           res.PID,
		shell:         res.Shell,
		stream:        stream,
		muxDone:       mux.Done(),
		cols:          cols,
		rows:          rows,
		cellWidth:     cellW,
		cellHeight:    cellH,
		streamChanged: make(chan struct{}, 1),
		closedCh:      make(chan struct{}),
		exitedCh:      make(chan struct{}),
		done:          make(chan struct{}),
	}
	s.registerPTY(conn)
	return conn, nil
}

// RemotePTYConn bridges a local terminal view (MyGo plugins/terminal) to a
// remote PTY running inside huncrow-remote.
// Close, Resize, ResizePixels, OnExit, Done, ExitCode, ID, PID, and Shell are
// safe for concurrent use; Read and Write follow io.ReadWriteCloser semantics
// and transparently survive Session.Reconnect stream swaps.
type RemotePTYConn struct {
	session *Session
	ptyID   string
	pid     int
	shell   string

	mu            sync.Mutex
	stream        *remoteproto.Stream
	muxDone       <-chan struct{}
	cols          uint16
	rows          uint16
	cellWidth     uint16
	cellHeight    uint16
	closed        bool
	exited        bool
	exitCode      int
	onExit        func(int)
	onExitFired   bool
	streamChanged chan struct{}
	closedCh      chan struct{}
	exitedCh      chan struct{}
	doneOnce      sync.Once
	done          chan struct{}
}

// ID returns the remote PTY identifier assigned by huncrow-remote.
func (p *RemotePTYConn) ID() string { return p.ptyID }

// PID returns the remote shell's process ID.
func (p *RemotePTYConn) PID() int { return p.pid }

// Shell returns the remote shell path launched by huncrow-remote.
func (p *RemotePTYConn) Shell() string { return p.shell }

// Done returns a channel closed once the remote PTY exits or Close is called.
func (p *RemotePTYConn) Done() <-chan struct{} { return p.done }

// ExitCode returns the remote shell's exit code and true once pty/exit has been received.
func (p *RemotePTYConn) ExitCode() (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exitCode, p.exited
}

// OnExit registers a callback invoked once when the remote PTY exits.
// If the remote PTY already exited, fn is invoked asynchronously.
func (p *RemotePTYConn) OnExit(fn func(code int)) {
	if fn == nil {
		return
	}
	p.mu.Lock()
	p.onExit = fn
	shouldFire := p.exited && !p.onExitFired
	code := p.exitCode
	if shouldFire {
		p.onExitFired = true
	}
	p.mu.Unlock()

	if shouldFire {
		go fn(code)
	}
}

// Read reads remote PTY output bytes. When the underlying SSH transport drops
// on a reconnectable Session, Read waits for Session.Reconnect to swap in the
// reattached stream rather than prematurely terminating the local terminal.
func (p *RemotePTYConn) Read(buf []byte) (int, error) {
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return 0, io.EOF
		}
		stream := p.stream
		muxDone := p.muxDone
		p.mu.Unlock()

		if stream != nil {
			n, err := stream.Read(buf)
			if n > 0 {
				return n, nil
			}
			if err != nil {
				p.mu.Lock()
				closed := p.closed
				exited := p.exited
				swapped := p.stream != stream
				p.mu.Unlock()

				if closed || exited {
					return 0, io.EOF
				}
				if swapped {
					continue
				}
				// Check whether the mux itself died vs the remote PTY closed cleanly.
				muxBroken := false
				if muxDone != nil {
					select {
					case <-muxDone:
						muxBroken = true
					default:
					}
				}
				if !muxBroken && errors.Is(err, io.EOF) {
					return 0, io.EOF
				}
				if !p.session.canReconnect() {
					return 0, io.EOF
				}
			}
		}

		select {
		case <-p.streamChanged:
		case <-p.closedCh:
			return 0, io.EOF
		case <-p.exitedCh:
			// Drain any final buffered bytes from the active stream before returning EOF.
			p.mu.Lock()
			st := p.stream
			p.mu.Unlock()
			if st != nil {
				if n, _ := st.Read(buf); n > 0 {
					return n, nil
				}
			}
			return 0, io.EOF
		}
	}
}

// Write writes terminal input bytes to the remote PTY stream.
func (p *RemotePTYConn) Write(data []byte) (int, error) {
	for {
		p.mu.Lock()
		if p.closed || p.exited {
			p.mu.Unlock()
			return 0, remoteproto.ErrStreamClosed
		}
		stream := p.stream
		p.mu.Unlock()

		if stream == nil {
			return 0, ErrSessionDisconnected
		}
		n, err := stream.Write(data)
		if err == nil || n > 0 {
			return n, err
		}
		// If Reconnect swapped the stream concurrently, retry transparently on the new stream.
		p.mu.Lock()
		swapped := !p.closed && !p.exited && p.stream != nil && p.stream != stream
		p.mu.Unlock()
		if swapped {
			continue
		}
		return 0, err
	}
}

// Resize updates the remote PTY window size in character cells.
func (p *RemotePTYConn) Resize(cols, rows int) error {
	return p.ResizePixels(cols, rows, 0, 0)
}

// ResizePixels updates the remote PTY window size including cell pixel dimensions
// (matching MyGo plugins/terminal Options.Conn ResizePixels hook).
func (p *RemotePTYConn) ResizePixels(cols, rows, cellWidth, cellHeight int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	c := clampUint16(cols)
	r := clampUint16(rows)
	cw := clampUint16(cellWidth)
	ch := clampUint16(cellHeight)

	p.mu.Lock()
	if p.closed || p.exited {
		p.mu.Unlock()
		return remoteproto.ErrStreamClosed
	}
	p.cols = c
	p.rows = r
	p.cellWidth = cw
	p.cellHeight = ch
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return p.session.Call(ctx, remoteproto.MethodPTYResize, remoteproto.PTYResizeParams{
		PTYID:      p.ptyID,
		Cols:       c,
		Rows:       r,
		CellWidth:  cw,
		CellHeight: ch,
	}, nil)
}

// Close closes the local PTY stream and terminates the remote PTY via pty/close.
// Close is idempotent.
func (p *RemotePTYConn) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	stream := p.stream
	p.stream = nil
	exited := p.exited
	close(p.closedCh)
	p.doneOnce.Do(func() { close(p.done) })
	p.mu.Unlock()

	p.session.unregisterPTY(p.ptyID)
	if stream != nil {
		_ = stream.Close()
	}
	if !exited {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = p.session.Call(ctx, remoteproto.MethodPTYClose, remoteproto.PTYCloseParams{
			PTYID: p.ptyID,
		}, nil)
		cancel()
	}
	return nil
}

// markLocalClosed closes the local connection handle when the parent Session closes
// without sending pty/close (leaving daemon PTYs alive until daemon idle-timeout).
func (p *RemotePTYConn) markLocalClosed() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	stream := p.stream
	p.stream = nil
	close(p.closedCh)
	p.doneOnce.Do(func() { close(p.done) })
	p.mu.Unlock()

	if stream != nil {
		_ = stream.Close()
	}
}

func (p *RemotePTYConn) markRemoteExited(exitCode int) {
	p.mu.Lock()
	if p.exited {
		p.mu.Unlock()
		return
	}
	p.exited = true
	p.exitCode = exitCode
	fn := p.onExit
	shouldFire := fn != nil && !p.onExitFired
	if shouldFire {
		p.onExitFired = true
	}
	close(p.exitedCh)
	p.doneOnce.Do(func() { close(p.done) })
	p.mu.Unlock()

	if shouldFire {
		go fn(exitCode)
	}
}

func (p *RemotePTYConn) reattach(ctx context.Context) error {
	p.mu.Lock()
	if p.closed || p.exited {
		p.mu.Unlock()
		return nil
	}
	cols := p.cols
	rows := p.rows
	cellW := p.cellWidth
	cellH := p.cellHeight
	p.mu.Unlock()

	mux, err := p.session.activeMux()
	if err != nil {
		return err
	}
	newStream, err := mux.OpenStream(ctx)
	if err != nil {
		return err
	}

	var res remoteproto.PTYOpenResult
	err = p.session.Call(ctx, remoteproto.MethodPTYOpen, remoteproto.PTYOpenParams{
		PTYID:      p.ptyID,
		StreamID:   newStream.ID(),
		Cols:       cols,
		Rows:       rows,
		CellWidth:  cellW,
		CellHeight: cellH,
	}, &res)
	if err != nil {
		_ = newStream.Close()
		return err
	}

	p.mu.Lock()
	if p.closed || p.exited {
		p.mu.Unlock()
		_ = newStream.Close()
		return nil
	}
	oldStream := p.stream
	p.stream = newStream
	p.muxDone = mux.Done()
	p.mu.Unlock()

	select {
	case p.streamChanged <- struct{}{}:
	default:
	}
	if oldStream != nil {
		_ = oldStream.Close()
	}
	return nil
}

func clampUint16(v int) uint16 {
	if v <= 0 {
		return 0
	}
	if v > 65535 {
		return 65535
	}
	return uint16(v)
}
