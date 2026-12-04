package lsp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
)

type exitCoder interface {
	ExitCode() int
}

type localProcessConn struct {
	cmd       *exec.Cmd
	in        *os.File
	out       *os.File
	stderr    *os.File
	kill      func() error
	redact    func(string) string
	waitOnce  sync.Once
	waitError error
}

func startLocalProcessConn(cmd *exec.Cmd, redact func(string) string) (*localProcessConn, error) {
	// Use parent-owned pipes so Wait can detect a crash without closing stdout
	// ahead of the RPC reader. A descendant retaining stdout cannot delay Wait.
	var pipes [3][2]*os.File
	for i := range pipes {
		read, write, err := os.Pipe()
		if err != nil {
			closePipes(pipes[:i])
			return nil, err
		}
		pipes[i] = [2]*os.File{read, write}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pipes[0][0], pipes[1][1], pipes[2][1]
	killGroup, err := startProcessGroup(cmd)
	if err != nil {
		closePipes(pipes[:])
		return nil, err
	}
	_ = pipes[0][0].Close()
	_ = pipes[1][1].Close()
	_ = pipes[2][1].Close()

	conn := &localProcessConn{
		cmd: cmd, in: pipes[0][1], out: pipes[1][0], stderr: pipes[2][0], redact: redact,
	}
	conn.kill = sync.OnceValue(func() error {
		if err := killGroup(); err != nil {
			// Still reap the group leader if the OS denied group cleanup.
			killErr := cmd.Process.Kill()
			if errors.Is(killErr, os.ErrProcessDone) {
				killErr = nil
			}
			return errors.Join(fmt.Errorf("lsp: terminate server process group: %w", err), killErr)
		}
		return nil
	})
	return conn, nil
}

func (c *localProcessConn) Stdin() io.WriteCloser { return c.in }
func (c *localProcessConn) Stdout() io.ReadCloser { return c.out }
func (c *localProcessConn) Stderr() io.ReadCloser { return c.stderr }
func (c *localProcessConn) Kill() error           { return c.kill() }
func (c *localProcessConn) Redact(text string) string {
	if c.redact == nil {
		return text
	}
	return c.redact(text)
}
func (c *localProcessConn) Wait() error {
	c.waitOnce.Do(func() {
		c.waitError = c.cmd.Wait()
		// Release any pipe handles inherited by descendants before signaling exit.
		_ = c.kill()
	})
	return c.waitError
}
func (c *localProcessConn) ExitCode() int {
	if c.cmd != nil && c.cmd.ProcessState != nil {
		return c.cmd.ProcessState.ExitCode()
	}
	return -1
}

type serverProcess struct {
	conn             ProcessConn
	in               io.WriteCloser
	out              io.ReadCloser
	stderr           io.ReadCloser
	stderrDone       chan struct{}
	stderrErr        error
	tail             stderrTail
	exited           context.Context
	waitError        error
	terminate        func() error
	redactDiagnostic func(string) string
}

type logWriter struct{ manager *Manager }

func (w logWriter) Write(data []byte) (int, error) { return w.manager.writeLog(data) }

func startProcess(cmd *exec.Cmd, m *Manager, redact func(string) string) (*serverProcess, error) {
	conn, err := startLocalProcessConn(cmd, redact)
	if err != nil {
		return nil, err
	}
	return startProcessFromConn(conn, m), nil
}

func startProcessFromConn(conn ProcessConn, m *Manager) *serverProcess {
	exited, signalExit := context.WithCancel(context.Background())
	var redact func(string) string
	if local, ok := conn.(*localProcessConn); ok {
		redact = local.redact
	} else {
		redact = conn.Redact
	}
	p := &serverProcess{
		conn: conn, in: conn.Stdin(), out: conn.Stdout(), stderr: conn.Stderr(),
		stderrDone: make(chan struct{}), exited: exited, redactDiagnostic: redact,
		terminate: sync.OnceValue(conn.Kill),
	}
	go func() {
		p.waitError = conn.Wait()
		_ = p.terminate()
		signalExit()
	}()
	if p.stderr != nil {
		go p.readStderr(m)
	} else {
		close(p.stderrDone)
	}
	return p
}

func (p *serverProcess) exitCode() int {
	if ec, ok := p.conn.(exitCoder); ok {
		return ec.ExitCode()
	}
	var exitErr *exec.ExitError
	if errors.As(p.waitError, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

const (
	stderrTailSize   = 4 << 10
	maxStderrLine    = 64 << 10
	hiddenDiagnostic = "[redacted]"
)

type stderrTail struct {
	mu   sync.Mutex
	data []byte
}

func (t *stderrTail) Write(data []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(data) >= stderrTailSize {
		t.data = append(t.data[:0], data[len(data)-stderrTailSize:]...)
	} else {
		if excess := len(t.data) + len(data) - stderrTailSize; excess > 0 {
			t.data = t.data[:copy(t.data, t.data[excess:])]
		}
		t.data = append(t.data, data...)
	}
	return len(data), nil
}

func (t *stderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.data))
}

func (p *serverProcess) readStderr(m *Manager) {
	defer close(p.stderrDone)
	var writer io.Writer = &p.tail
	if m != nil {
		writer = io.MultiWriter(writer, logWriter{m})
	}
	var err error
	if p.redactDiagnostic == nil {
		_, err = io.Copy(writer, p.stderr)
	} else {
		err = p.copyStderr(writer)
	}
	if err != nil && !errors.Is(err, os.ErrClosed) {
		p.stderrErr = fmt.Errorf("lsp: read server stderr: %w", err)
		if m != nil {
			m.report(p.stderrErr)
		}
	}
}

func (p *serverProcess) redact(text string) string {
	if p.redactDiagnostic == nil {
		return text
	}
	return p.redactDiagnostic(text)
}

func processRedactor(env []string) func(string) string {
	var authenticated []string
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch strings.ToLower(key) {
		case "http_proxy", "https_proxy", "all_proxy":
		default:
			continue
		}
		endpoint, ok := authenticatedProxyEndpoint(value)
		if !ok {
			continue
		}
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.User == nil {
			// A malformed authority can contain userinfo we cannot decode.
			return hideDiagnostic
		}
		authenticated = append(authenticated, key+"="+endpoint)
	}
	if len(authenticated) == 0 {
		return nil
	}
	return func(text string) string { return netproxy.Redact(text, authenticated) }
}

func authenticatedProxyEndpoint(value string) (string, bool) {
	endpoint := strings.TrimSpace(value)
	authority := strings.TrimPrefix(endpoint, "//")
	if prefix, rest, found := strings.Cut(endpoint, "://"); found && !strings.ContainsAny(prefix, "/?#@") {
		authority = rest
	} else {
		endpoint = "http://" + authority
	}
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	return endpoint, strings.ContainsRune(authority, '@')
}

func hideDiagnostic(text string) string {
	if text == "" {
		return ""
	}
	return hiddenDiagnostic
}

func (p *serverProcess) copyStderr(writer io.Writer) error {
	reader := bufio.NewReaderSize(p.stderr, maxStderrLine)
	discarding := false
	for {
		line, err := reader.ReadSlice('\n')
		if !discarding && len(line) > 0 {
			// A fragment may contain part of a credential. Redact complete
			// lines before trimming the retained tail or writing the log.
			text := hiddenDiagnostic
			if err == nil || err == io.EOF {
				text = p.redact(strings.TrimSuffix(string(line), "\n"))
			}
			if _, writeErr := io.WriteString(writer, text+"\n"); writeErr != nil {
				return writeErr
			}
		}
		discarding = err == bufio.ErrBufferFull
		if err == io.EOF {
			return nil
		}
		if err != nil && !discarding {
			return err
		}
	}
}

func closePipes(pipes [][2]*os.File) {
	for _, pipe := range pipes {
		_ = pipe[0].Close()
		_ = pipe[1].Close()
	}
}

func (p *serverProcess) close(ctx context.Context) error {
	err := p.terminate()
	<-p.exited.Done()
	if p.in != nil {
		_ = p.in.Close()
	}
	if p.out != nil {
		_ = p.out.Close()
	}
	// Give the logger time to drain buffered stderr without waiting forever
	// on an external log writer.
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-p.stderrDone:
	case <-ctx.Done():
	case <-timer.C:
	}
	if p.stderr != nil {
		_ = p.stderr.Close()
	}
	return err
}

func (p *serverProcess) crashError() error {
	if p.waitError != nil {
		return p.waitError
	}
	return errors.New("lsp: server exited unexpectedly")
}

func (p *serverProcess) shutdown(ctx context.Context, rpc *rpcClient) error {
	shutdownErr := rpc.call(ctx, "shutdown", nil, nil)
	exitErr := rpc.notify("exit", nil)
	select {
	case <-p.exited.Done():
		return errors.Join(shutdownErr, exitErr, p.waitError)
	case <-ctx.Done():
		return ctx.Err()
	}
}
