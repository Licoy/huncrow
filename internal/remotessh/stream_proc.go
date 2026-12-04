package remotessh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

const maxStderrPipeBytes = 256 << 10 // 256 KiB bounded buffer so RPC notifyLoop never blocks.

// memPipe is a concurrent-safe, non-blocking-write bounded byte pipe.
// Writes never block the RPC notification loop; reads block until data arrives
// or Close is called, draining any buffered bytes before returning io.EOF.
type memPipe struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	closed bool
	notify chan struct{}
}

func newMemPipe() *memPipe {
	return &memPipe{notify: make(chan struct{}, 1)}
}

func (p *memPipe) WriteString(s string) {
	if s == "" {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	if p.buf.Len()+len(s) > maxStderrPipeBytes {
		excess := p.buf.Len() + len(s) - maxStderrPipeBytes
		if excess >= p.buf.Len() {
			p.buf.Reset()
		} else {
			p.buf.Next(excess)
		}
		if len(s) > maxStderrPipeBytes {
			s = s[len(s)-maxStderrPipeBytes:]
		}
	}
	_, _ = p.buf.WriteString(s)
	select {
	case p.notify <- struct{}{}:
	default:
	}
	p.mu.Unlock()
}

func (p *memPipe) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	for {
		p.mu.Lock()
		if p.buf.Len() > 0 {
			n, _ := p.buf.Read(dst)
			if p.buf.Len() == 0 {
				p.buf.Reset()
			}
			p.mu.Unlock()
			return n, nil
		}
		closed := p.closed
		p.mu.Unlock()
		if closed {
			return 0, io.EOF
		}
		<-p.notify
	}
}

func (p *memPipe) Close() error {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.notify)
	}
	p.mu.Unlock()
	return nil
}

// streamWriteHalf wraps *remoteproto.Stream so Close performs half-close
// (CloseWrite), delivering stdin EOF to the remote process while stdout drains.
type streamWriteHalf struct {
	stream *remoteproto.Stream
}

func (w streamWriteHalf) Write(p []byte) (int, error) { return w.stream.Write(p) }
func (w streamWriteHalf) Close() error                { return w.stream.CloseWrite() }

// streamReadHalf wraps *remoteproto.Stream for stdout reads.
type streamReadHalf struct {
	stream *remoteproto.Stream
}

func (r streamReadHalf) Read(p []byte) (int, error) { return r.stream.Read(p) }
func (r streamReadHalf) Close() error               { return r.stream.Close() }

type earlyProcEvents struct {
	stderr   []string
	hasExit  bool
	exitCode int
	signal   string
	errMsg   string
}

// remoteStreamProcess bridges a remote LSP or ACP process running on
// huncrow-remote to both lsp.ProcessConn and acp.ProcessConn.
// Wait, Kill, and Redact are safe for concurrent use.
type remoteStreamProcess struct {
	id         string
	stream     *remoteproto.Stream
	stdin      io.WriteCloser
	stdout     io.ReadCloser
	stderr     *memPipe
	redactFn   func(string) string
	killRemote func(ctx context.Context, id string) error
	unregister func(id string)

	exitOnce sync.Once
	killOnce sync.Once
	killErr  error
	done     chan struct{}
	waitErr  error
}

func newRemoteStreamProcess(
	id string,
	stream *remoteproto.Stream,
	redactFn func(string) string,
	killRemote func(ctx context.Context, id string) error,
	unregister func(id string),
) *remoteStreamProcess {
	return &remoteStreamProcess{
		id:         id,
		stream:     stream,
		stdin:      streamWriteHalf{stream: stream},
		stdout:     streamReadHalf{stream: stream},
		stderr:     newMemPipe(),
		redactFn:   redactFn,
		killRemote: killRemote,
		unregister: unregister,
		done:       make(chan struct{}),
	}
}

func (p *remoteStreamProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *remoteStreamProcess) Stdout() io.ReadCloser { return p.stdout }
func (p *remoteStreamProcess) Stderr() io.ReadCloser { return p.stderr }

func (p *remoteStreamProcess) Redact(text string) string {
	if p.redactFn == nil {
		return text
	}
	return p.redactFn(text)
}

func (p *remoteStreamProcess) appendStderr(chunk string) {
	p.stderr.WriteString(chunk)
}

func (p *remoteStreamProcess) handleExit(exitCode int, signal, errMsg string) {
	p.finish(formatRemoteExitError(exitCode, signal, errMsg))
}

func (p *remoteStreamProcess) handleTransportClosed(cause error) {
	if cause == nil {
		cause = ErrSessionDisconnected
	}
	if p.stream != nil {
		_ = p.stream.Close()
	}
	p.finish(cause)
}

func (p *remoteStreamProcess) finish(err error) {
	p.exitOnce.Do(func() {
		p.waitErr = err
		_ = p.stderr.Close()
		close(p.done)
	})
}

func (p *remoteStreamProcess) Wait() error {
	<-p.done
	return p.waitErr
}

func (p *remoteStreamProcess) Kill() error {
	p.killOnce.Do(func() {
		if p.unregister != nil {
			p.unregister(p.id)
		}
		if p.killRemote != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := p.killRemote(ctx, p.id)
			cancel()
			if err != nil && !errors.Is(err, ErrSessionClosed) && !errors.Is(err, ErrSessionDisconnected) && !errors.Is(err, remoteproto.ErrMuxClosed) {
				p.killErr = err
			}
		}
		if p.stream != nil {
			_ = p.stream.Close()
		}
		p.finish(nil)
	})
	return p.killErr
}

func formatRemoteExitError(exitCode int, signal, errMsg string) error {
	if exitCode == 0 && signal == "" && errMsg == "" {
		return nil
	}
	if errMsg != "" {
		return errors.New(errMsg)
	}
	if signal != "" {
		return fmt.Errorf("remote process terminated by signal %s", signal)
	}
	return fmt.Errorf("remote process exited with code %d", exitCode)
}
