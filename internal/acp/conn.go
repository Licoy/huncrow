package acp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/netproxy"
)

// ProcessConn abstracts the stdio pipes and lifecycle of a running ACP agent
// process (local or remote). Implementations must be safe for concurrent calls
// to Wait and Kill.
type ProcessConn interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
	Wait() error
	Kill() error
}

// ProcessStarter starts an ACP agent process for spec (for example via SSH on
// huncrow-remote). Implementations must be safe for concurrent use.
type ProcessStarter interface {
	Start(ctx context.Context, spec LaunchSpec) (ProcessConn, error)
}

// ProcessStarterFunc adapts a function to ProcessStarter.
type ProcessStarterFunc func(ctx context.Context, spec LaunchSpec) (ProcessConn, error)

func (f ProcessStarterFunc) Start(ctx context.Context, spec LaunchSpec) (ProcessConn, error) {
	return f(ctx, spec)
}

// LaunchSpec describes the agent executable, arguments, environment and working directory.
type LaunchSpec struct {
	// Command is an executable path or a name resolved using the current process PATH.
	// Callers using a separate login shell PATH should resolve the executable before Start.
	Command string
	Args    []string
	// Env is the complete environment. Nil inherits the current process environment.
	Env []string
	Dir string
}

// Client receives agent callbacks. Its methods may run concurrently on background goroutines.
type Client interface {
	// File requests have canonicalized, workspace-scoped paths.
	ReadTextFile(ctx context.Context, req ReadTextFileRequest) (string, error)
	WriteTextFile(ctx context.Context, req WriteTextFileRequest) error
	// RequestPermission waits for user input or context cancellation.
	RequestPermission(ctx context.Context, req PermissionRequest) (PermissionOutcome, error)
	// SessionUpdate runs in wire order on the reader and must return promptly.
	// Do not wait for Conn methods from this callback.
	SessionUpdate(n SessionNotification)
}

type launchOptions struct {
	roots       []string
	proxy       *netproxy.Service
	textOnly    bool
	starter     ProcessStarter
	remoteRoots bool
	pathStyle   fsutil.PathStyle
}

// Option configures a connection before its process starts.
type Option func(*launchOptions)

// WithRoots allows agent file requests within the given absolute workspace roots.
// With no roots, all agent file requests are denied.
func WithRoots(roots []string) Option {
	roots = slices.Clone(roots)
	return func(o *launchOptions) { o.roots = roots }
}

// WithProxy applies the current tool proxy settings when starting the process.
func WithProxy(service *netproxy.Service) Option {
	return func(o *launchOptions) { o.proxy = service }
}

// WithTextOnly disables file and terminal capabilities and denies agent permissions.
func WithTextOnly() Option {
	return func(o *launchOptions) { o.textOnly = true }
}

// WithProcessStarter overrides local os/exec process launch with starter.
func WithProcessStarter(starter ProcessStarter) Option {
	return func(o *launchOptions) { o.starter = starter }
}

// WithRemotePathStyle validates filesystem roots and file callback paths
// lexically using style without calling local os.Stat or filepath.EvalSymlinks.
func WithRemotePathStyle(style fsutil.PathStyle) Option {
	return func(o *launchOptions) {
		o.remoteRoots = true
		o.pathStyle = style
	}
}

// Conn is a concurrent-safe ACP connection to an agent subprocess.
type Conn struct {
	agent       AgentInfo
	inbound     *inbound
	diagnostics agentDiagnostics
	textOnly    bool
	pathStyle   fsutil.PathStyle
	ctx         context.Context
	stop        context.CancelCauseFunc
	done        chan struct{}
	err         error // published by closing done
	closeErr    error

	mu      sync.Mutex
	nextID  uint64
	pending map[uint64]*rpcResponse
	writes  chan *rpcWrite
}

// Start launches the agent and completes the ACP v1 initialize handshake.
// The context controls startup and initialization. Use Close to stop a started connection.
func Start(ctx context.Context, spec LaunchSpec, info ClientInfo, client Client, opts ...Option) (*Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var options launchOptions
	for _, opt := range opts {
		opt(&options)
	}
	if options.textOnly {
		options.roots = nil
	}
	inbound, err := newInboundWithStyle(client, options.roots, options.remoteRoots, options.pathStyle)
	if err != nil {
		return nil, err
	}
	var diagnostics agentDiagnostics
	var p *agentProcess
	if options.starter != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn, startErr := options.starter.Start(ctx, spec)
		if startErr != nil {
			return nil, startErr
		}
		p = startProcessFromConn(conn)
	} else {
		cmd, err := agentCommand(ctx, spec, options.proxy)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if options.proxy != nil {
			diagnostics = newAgentDiagnostics(cmd.Env)
		}
		p, err = startProcess(cmd)
		if err != nil {
			return nil, diagnostics.wrap(err)
		}
	}
	connCtx, stop := context.WithCancelCause(context.Background())
	c := &Conn{
		inbound: inbound, diagnostics: diagnostics, ctx: connCtx, stop: stop, done: make(chan struct{}),
		textOnly: options.textOnly, pathStyle: options.pathStyle, pending: make(map[uint64]*rpcResponse), writes: make(chan *rpcWrite),
	}
	go c.run(p)
	if err := c.initialize(ctx, info); err != nil {
		if closeErr := c.Close(); closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		return nil, err
	}
	return c, nil
}

// RedactDiagnostic removes proxy credentials from text displayed as a diagnostic.
func (c *Conn) RedactDiagnostic(text string) string { return c.diagnostics.text(text) }

// Done closes after the connection and its subprocess have been shut down.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err reports the reason the connection stopped, with any captured stderr tail.
// It returns nil before Done closes and matches ErrClosed after requested shutdown.
func (c *Conn) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

// Close asks the agent to exit by closing stdin, then reaps the agent and cleans up
// its process group or job. It can be called repeatedly and returns any cleanup error.
func (c *Conn) Close() error {
	c.stop(ErrClosed)
	<-c.done
	return c.closeErr
}

var errAgentExited = errors.New("acp: agent exited unexpectedly")

func (c *Conn) run(p *agentProcess) {
	var (
		workers   sync.WaitGroup
		tail      stderrTail
		stdoutErr error
		stderrErr error
		stderrEOF string
	)
	workers.Go(func() {
		stdoutErr = c.readLoop(p.stdout)
		c.stop(stdoutErr)
	})
	workers.Go(func() { c.writeLoop(p.stdin) })
	workers.Go(func() {
		if c.textOnly {
			// A background agent can echo the prompt or credentials on stderr.
			_, stderrErr = io.Copy(io.Discard, p.stderr)
			return
		}
		stderrEOF, stderrErr = c.diagnostics.copyStderr(&tail, p.stderr)
	})

	select {
	case <-p.exited:
		c.stop(errAgentExited)
	case <-c.ctx.Done():
	}
	forced := p.shutdown()

	// Drain replies and diagnostics from a process that just exited, even if
	// Wait returned before the reader got scheduled.
	drained := make(chan struct{})
	drain := time.AfterFunc(streamDrainGrace, func() {
		p.closeOutput()
		close(drained)
	})
	workers.Wait()
	if drain.Stop() {
		p.closeOutput()
	} else {
		<-drained
	}
	// Signals can close the pipe with EOF in the middle of a credential.
	if stderrEOF != "" && !forced && p.exitedNormally() {
		tail.Write([]byte(stderrEOF))
	}
	c.closeErr = c.diagnostics.wrap(p.terminateErr)
	c.err = c.diagnostics.wrap(c.exitError(p.waitErr, stdoutErr, stderrErr))
	if stderr := tail.String(); stderr != "" {
		c.err = fmt.Errorf("%w\nstderr: %s", c.err, stderr)
	}
	close(c.done)
}

func (c *Conn) exitError(waitErr, stdoutErr, stderrErr error) error {
	cause := context.Cause(c.ctx)
	if errors.Is(cause, ErrClosed) {
		if c.closeErr != nil {
			return errors.Join(ErrClosed, c.closeErr)
		}
		return ErrClosed
	}
	if errors.Is(cause, io.EOF) {
		cause = errAgentExited
	}
	if stdoutErr != nil && !errors.Is(stdoutErr, io.EOF) && !errors.Is(stdoutErr, os.ErrClosed) && !errors.Is(cause, stdoutErr) {
		cause = errors.Join(cause, stdoutErr)
	}
	if stderrErr != nil && !errors.Is(stderrErr, os.ErrClosed) {
		cause = errors.Join(cause, fmt.Errorf("acp: read agent stderr: %w", stderrErr))
	}
	return errors.Join(cause, waitErr, c.closeErr)
}
