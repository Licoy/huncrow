package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/workspace"
)

const (
	defaultSessionPingInterval = 15 * time.Second
	defaultSessionPingTimeout  = 10 * time.Second
	maxConsecutivePingFailures = 3
)

var (
	// ErrSessionClosed indicates the Session has been closed.
	ErrSessionClosed = errors.New("remotessh: session closed")
	// ErrSessionDisconnected indicates the Session is currently disconnected.
	ErrSessionDisconnected = errors.New("remotessh: session disconnected")
	// ErrReconnectUnsupported indicates Reconnect was called on a non-reconnectable transport session.
	ErrReconnectUnsupported = errors.New("remotessh: session transport does not support reconnect")
)

// SessionState reports the lifecycle state of a remote SSH session.
type SessionState string

const (
	StateConnecting   SessionState = "connecting"
	StateConnected    SessionState = "connected"
	StateReconnecting SessionState = "reconnecting"
	StateDisconnected SessionState = "disconnected"
)

// SessionInfo describes the connected remote host and huncrow-remote server.
// It is a plain value type; mutate on a single goroutine.
type SessionInfo struct {
	Authority       string
	OS              string
	Arch            string
	HomeDir         string
	ServerVersion   string
	ProtocolVersion int
	PID             int
	DaemonID        string
	BinaryPath      string
}

// ConnectOptions configures establishing and maintaining a remote Session.
// It is a plain value type; mutate on a single goroutine.
type ConnectOptions struct {
	Bootstrap BootstrapOptions

	// Authority overrides the canonical SSH authority (e.g. "dev-box" or "alice@10.0.0.5:2222").
	// Defaults to Bootstrap.SSH.Target.Authority() when empty.
	Authority string
	// AppVersion is sent in the hello handshake; defaults to Bootstrap.Version.
	AppVersion string
	// ClientID optionally identifies this client in hello.
	ClientID string

	// SocketPath and TokenFile override ~/.huncrow-server/daemon.{sock,token}.
	SocketPath        string
	TokenFile         string
	DaemonIdleTimeout time.Duration
	DirectStdio       bool

	// Token explicitly sets the session handshake token (primarily for
	// ConnectTransport or custom DialTransport tests).
	Token string

	// KeepAliveInterval controls background Mux Ping keepalives.
	// Zero defaults to 15s; negative disables background pings.
	KeepAliveInterval time.Duration
	// PingTimeout bounds each keepalive Ping; zero defaults to 10s.
	PingTimeout time.Duration

	// DialTransport optionally overrides SSH bootstrap + StartProxy with a custom
	// transport factory (used by integration tests and non-SSH transports).
	DialTransport func(ctx context.Context) (io.ReadWriteCloser, error)

	// OnStateChange is an optional initial listener for state transitions.
	OnStateChange func(state SessionState, err error)
}

type stateListener struct {
	id uint64
	fn func(SessionState, error)
}

type disconnectListener struct {
	id uint64
	fn func(error)
}

type searchSubscription struct {
	emit     func(remoteproto.SearchResultNotification)
	mu       sync.Mutex
	received int
	notify   chan struct{}
}

func (sub *searchSubscription) deliver(n remoteproto.SearchResultNotification) {
	if sub.emit != nil {
		sub.emit(n)
	}
	sub.mu.Lock()
	sub.received++
	sub.mu.Unlock()
	select {
	case sub.notify <- struct{}{}:
	default:
	}
}

func (sub *searchSubscription) waitCount(ctx context.Context, want int, done <-chan struct{}) {
	if want <= 0 {
		return
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		sub.mu.Lock()
		got := sub.received
		sub.mu.Unlock()
		if got >= want {
			return
		}
		select {
		case <-sub.notify:
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-timer.C:
			return
		}
	}
}

// Session manages a multiplexed RPC + streaming connection to huncrow-remote,
// including keepalive pings, state/disconnect notifications, reconnect with
// workspace watch re-subscription and PTY stream reattach.
// Session is safe for concurrent use.
type Session struct {
	opts              ConnectOptions
	authority         string
	appVersion        string
	keepAliveInterval time.Duration
	pingTimeout       time.Duration
	sshMode           bool // true when Connect bootstrapped over SSH

	reconnectMu sync.Mutex

	mu           sync.Mutex
	state        SessionState
	info         SessionInfo
	socketPath   string
	tokenFile    string
	token        string
	mux          *remoteproto.Mux
	rpc          *remoteproto.RPCConn
	rwc          io.ReadWriteCloser
	monCancel    context.CancelFunc
	gen          uint64
	reconnecting bool
	closed       bool

	stateListeners      []stateListener
	disconnectListeners []disconnectListener
	workspaces          map[string]*WorkspaceBackend // handleID -> backend
	wsByRemoteID        map[string]*WorkspaceBackend // remoteWorkspaceID -> backend
	ptys                map[string]*RemotePTYConn    // ptyID -> conn
	searches            map[string]*searchSubscription
	gitWatches          map[string]*gitWatchSub // watchID -> git watch subscription
	lspProcs            map[string]*remoteStreamProcess
	earlyLSP            map[string]*earlyProcEvents
	acpProcs            map[string]*remoteStreamProcess
	earlyACP            map[string]*earlyProcEvents
	portForwards        *PortForwardManager

	latency   atomic.Int64 // nanoseconds
	seq       atomic.Uint64
	closeOnce sync.Once
	closeErr  error
	done      chan struct{}
	wg        sync.WaitGroup
}

// Connect bootstraps huncrow-remote (unless opts.DialTransport is set), starts
// the remote proxy, establishes the multiplexed RPC connection, completes the
// hello handshake, and starts the background keepalive monitor.
func Connect(ctx context.Context, opts ConnectOptions) (*Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s := newSession(opts, opts.DialTransport == nil)
	s.emitState(StateConnecting, nil)

	var rwc io.ReadWriteCloser
	var err error
	if opts.DialTransport != nil {
		rwc, err = opts.DialTransport(ctx)
		if err != nil {
			s.setState(StateDisconnected, err)
			return nil, err
		}
	} else {
		boot, bootErr := EnsureServer(ctx, opts.Bootstrap)
		if bootErr != nil {
			s.setState(StateDisconnected, bootErr)
			return nil, bootErr
		}
		socketPath := opts.SocketPath
		tokenFile := opts.TokenFile
		if !opts.DirectStdio {
			base := path.Join(boot.HomeDir, ".huncrow-server")
			if socketPath == "" {
				socketPath = path.Join(base, "daemon.sock")
			}
			if tokenFile == "" {
				tokenFile = path.Join(base, "daemon.token")
			}
		}
		token := strings.TrimSpace(opts.Token)
		if !opts.DirectStdio && token == "" {
			token, err = ensureOrReadRemoteToken(ctx, opts.Bootstrap.SSH, tokenFile)
			if err != nil {
				s.setState(StateDisconnected, err)
				return nil, err
			}
		}

		s.mu.Lock()
		s.info.BinaryPath = boot.BinaryPath
		s.info.HomeDir = boot.HomeDir
		s.info.OS = boot.Platform.OS
		s.info.Arch = boot.Platform.Arch
		s.socketPath = socketPath
		s.tokenFile = tokenFile
		s.token = token
		s.mu.Unlock()

		rwc, err = s.dialSSHProxy(ctx)
		if err != nil {
			s.setState(StateDisconnected, err)
			return nil, err
		}
	}

	if err := s.attachAndHandshake(ctx, rwc); err != nil {
		_ = rwc.Close()
		s.setState(StateDisconnected, err)
		return nil, err
	}
	return s, nil
}

// ConnectTransport attaches a Session to an already-open bidirectional stream
// (such as a huncrow-remote stdio or proxy pipe), performs the hello handshake,
// and starts keepalive monitoring.
func ConnectTransport(ctx context.Context, rwc io.ReadWriteCloser, opts ConnectOptions) (*Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if rwc == nil {
		return nil, fmt.Errorf("%w: transport is required", ErrInvalidConfig)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s := newSession(opts, false)
	s.emitState(StateConnecting, nil)
	if err := s.attachAndHandshake(ctx, rwc); err != nil {
		_ = rwc.Close()
		s.setState(StateDisconnected, err)
		return nil, err
	}
	return s, nil
}

func newSession(opts ConnectOptions, sshMode bool) *Session {
	authority := strings.TrimSpace(opts.Authority)
	if authority == "" && opts.Bootstrap.SSH.Target.Host != "" {
		authority = opts.Bootstrap.SSH.Target.Authority()
	}
	appVer := strings.TrimSpace(opts.AppVersion)
	if appVer == "" {
		appVer = strings.TrimSpace(opts.Bootstrap.Version)
	}
	pingInterval := opts.KeepAliveInterval
	if pingInterval == 0 {
		pingInterval = defaultSessionPingInterval
	}
	pingTimeout := opts.PingTimeout
	if pingTimeout <= 0 {
		pingTimeout = defaultSessionPingTimeout
	}

	s := &Session{
		opts:              opts,
		authority:         authority,
		appVersion:        appVer,
		keepAliveInterval: pingInterval,
		pingTimeout:       pingTimeout,
		sshMode:           sshMode,
		state:             StateConnecting,
		info:              SessionInfo{Authority: authority},
		socketPath:        opts.SocketPath,
		tokenFile:         opts.TokenFile,
		token:             strings.TrimSpace(opts.Token),
		workspaces:        make(map[string]*WorkspaceBackend),
		wsByRemoteID:      make(map[string]*WorkspaceBackend),
		ptys:              make(map[string]*RemotePTYConn),
		searches:          make(map[string]*searchSubscription),
		gitWatches:        make(map[string]*gitWatchSub),
		lspProcs:          make(map[string]*remoteStreamProcess),
		earlyLSP:          make(map[string]*earlyProcEvents),
		acpProcs:          make(map[string]*remoteStreamProcess),
		earlyACP:          make(map[string]*earlyProcEvents),
		done:              make(chan struct{}),
	}
	s.portForwards = newPortForwardManager(s)
	if opts.OnStateChange != nil {
		id := s.seq.Add(1)
		s.stateListeners = append(s.stateListeners, stateListener{id: id, fn: opts.OnStateChange})
	}
	return s
}

func (s *Session) canReconnect() bool {
	return s.sshMode || s.opts.DialTransport != nil
}

func (s *Session) dialSSHProxy(ctx context.Context) (*Process, error) {
	s.mu.Lock()
	binaryPath := s.info.BinaryPath
	homeDir := s.info.HomeDir
	socketPath := s.socketPath
	tokenFile := s.tokenFile
	s.mu.Unlock()

	return StartProxy(ctx, ProxyOptions{
		SSH:         s.opts.Bootstrap.SSH,
		BinaryPath:  binaryPath,
		HomeDir:     homeDir,
		SocketPath:  socketPath,
		TokenFile:   tokenFile,
		IdleTimeout: s.opts.DaemonIdleTimeout,
		DirectStdio: s.opts.DirectStdio,
		OnProgress:  s.opts.Bootstrap.OnProgress,
	})
}

func (s *Session) attachAndHandshake(ctx context.Context, rwc io.ReadWriteCloser) error {
	mux := remoteproto.NewMux(rwc, false)
	rpc := remoteproto.NewRPCConnFromMux(mux)
	s.registerNotifications(rpc)

	s.mu.Lock()
	token := s.token
	s.mu.Unlock()

	var helloRes remoteproto.HelloResult
	err := rpc.Call(ctx, remoteproto.MethodHello, remoteproto.HelloParams{
		ProtocolVersion: remoteproto.ProtocolVersion,
		AppVersion:      s.appVersion,
		Token:           token,
		ClientID:        s.opts.ClientID,
	}, &helloRes)
	if err != nil && errors.Is(err, remoteproto.ErrUnauthorized) && s.sshMode && !s.opts.DirectStdio {
		// Daemon may have recreated its token file; re-read once and retry handshake.
		s.mu.Lock()
		tokFile := s.tokenFile
		s.mu.Unlock()
		if tokFile != "" {
			if freshTok, readErr := readRemoteToken(ctx, s.opts.Bootstrap.SSH, tokFile); readErr == nil && freshTok != "" && freshTok != token {
				err = rpc.Call(ctx, remoteproto.MethodHello, remoteproto.HelloParams{
					ProtocolVersion: remoteproto.ProtocolVersion,
					AppVersion:      s.appVersion,
					Token:           freshTok,
					ClientID:        s.opts.ClientID,
				}, &helloRes)
				if err == nil {
					token = freshTok
				}
			}
		}
	}
	if err != nil {
		_ = rpc.Close()
		_ = mux.Close()
		return translateRPCError(err)
	}

	monCtx, monCancel := context.WithCancel(context.Background())

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		monCancel()
		_ = rpc.Close()
		_ = mux.Close()
		return ErrSessionClosed
	}
	s.gen++
	gen := s.gen
	s.reconnecting = false
	s.mux = mux
	s.rpc = rpc
	s.rwc = rwc
	s.monCancel = monCancel
	s.token = token
	s.info.ProtocolVersion = helloRes.ProtocolVersion
	s.info.ServerVersion = helloRes.ServerVersion
	if helloRes.OS != "" {
		s.info.OS = helloRes.OS
	}
	if helloRes.Arch != "" {
		s.info.Arch = helloRes.Arch
	}
	if helloRes.HomeDir != "" {
		s.info.HomeDir = helloRes.HomeDir
	}
	s.info.PID = helloRes.PID
	s.info.DaemonID = helloRes.DaemonID
	s.state = StateConnected
	listeners := slices.Clone(s.stateListeners)
	s.wg.Add(1)
	s.mu.Unlock()

	go s.monitorTransport(monCtx, gen, mux, rpc)

	if obs, ok := s.opts.Bootstrap.SSH.Prompter.(AuthOutcomeObserver); ok {
		obs.OnSSHAuthOutcome(nil)
	}

	for _, l := range listeners {
		l.fn(StateConnected, nil)
	}
	return nil
}

func (s *Session) registerNotifications(rpc *remoteproto.RPCConn) {
	rpc.HandleNotification(remoteproto.NotifyWatchEvents, func(_ context.Context, raw json.RawMessage) {
		var notif remoteproto.WatchEventNotification
		if err := json.Unmarshal(raw, &notif); err != nil {
			return
		}
		s.dispatchWatchEvents(notif)
	})
	rpc.HandleNotification(remoteproto.NotifySearchResult, func(_ context.Context, raw json.RawMessage) {
		var notif remoteproto.SearchResultNotification
		if err := json.Unmarshal(raw, &notif); err != nil {
			return
		}
		s.dispatchSearchResult(notif)
	})
	rpc.HandleNotification(remoteproto.NotifyPTYExit, func(_ context.Context, raw json.RawMessage) {
		var notif remoteproto.PTYExitNotification
		if err := json.Unmarshal(raw, &notif); err != nil {
			return
		}
		s.dispatchPTYExit(notif)
	})
	rpc.HandleNotification(remoteproto.NotifyGitWatchEvent, func(_ context.Context, raw json.RawMessage) {
		var notif remoteproto.GitWatchEventNotification
		if err := json.Unmarshal(raw, &notif); err != nil {
			return
		}
		s.dispatchGitWatchEvent(notif)
	})
	rpc.HandleNotification(remoteproto.NotifyLSPStderr, func(_ context.Context, raw json.RawMessage) {
		var notif remoteproto.LSPStderrNotification
		if err := json.Unmarshal(raw, &notif); err != nil {
			return
		}
		s.dispatchLSPStderr(notif)
	})
	rpc.HandleNotification(remoteproto.NotifyLSPExit, func(_ context.Context, raw json.RawMessage) {
		var notif remoteproto.LSPExitNotification
		if err := json.Unmarshal(raw, &notif); err != nil {
			return
		}
		s.dispatchLSPExit(notif)
	})
	rpc.HandleNotification(remoteproto.NotifyACPStderr, func(_ context.Context, raw json.RawMessage) {
		var notif remoteproto.ACPStderrNotification
		if err := json.Unmarshal(raw, &notif); err != nil {
			return
		}
		s.dispatchACPStderr(notif)
	})
	rpc.HandleNotification(remoteproto.NotifyACPExit, func(_ context.Context, raw json.RawMessage) {
		var notif remoteproto.ACPExitNotification
		if err := json.Unmarshal(raw, &notif); err != nil {
			return
		}
		s.dispatchACPExit(notif)
	})
}

func (s *Session) monitorTransport(monCtx context.Context, gen uint64, mux *remoteproto.Mux, rpc *remoteproto.RPCConn) {
	defer s.wg.Done()

	var ticker *time.Ticker
	var tickCh <-chan time.Time
	if s.keepAliveInterval > 0 {
		ticker = time.NewTicker(s.keepAliveInterval)
		tickCh = ticker.C
		defer ticker.Stop()
	}

	failures := 0
	var cause error
	for {
		select {
		case <-monCtx.Done():
			return
		case <-s.done:
			return
		case <-mux.Done():
			cause = mux.Err()
			goto disconnected
		case <-rpc.Done():
			cause = rpc.Err()
			goto disconnected
		case <-tickCh:
			pingCtx, cancel := context.WithTimeout(monCtx, s.pingTimeout)
			rtt, err := mux.Ping(pingCtx)
			cancel()
			if err == nil {
				failures = 0
				s.latency.Store(int64(rtt))
				continue
			}
			if monCtx.Err() != nil {
				return
			}
			failures++
			if failures >= maxConsecutivePingFailures {
				cause = fmt.Errorf("%w: keepalive ping failed (%v)", ErrTimeout, err)
				_ = rpc.Close()
				_ = mux.Close()
				goto disconnected
			}
		}
	}

disconnected:
	if cause == nil {
		cause = ErrSessionDisconnected
	}
	s.handleTransportDrop(gen, cause)
}

func (s *Session) handleTransportDrop(gen uint64, cause error) {
	s.mu.Lock()
	if s.closed || s.gen != gen || s.reconnecting {
		s.mu.Unlock()
		return
	}
	s.state = StateDisconnected
	stateLs := slices.Clone(s.stateListeners)
	discLs := slices.Clone(s.disconnectListeners)
	var nonReconnectablePTYs []*RemotePTYConn
	if !s.canReconnect() {
		for _, p := range s.ptys {
			nonReconnectablePTYs = append(nonReconnectablePTYs, p)
		}
	}
	droppedProcs := s.drainStreamProcsLocked()
	s.mu.Unlock()

	for _, p := range nonReconnectablePTYs {
		p.markLocalClosed()
	}
	for _, proc := range droppedProcs {
		proc.handleTransportClosed(cause)
	}
	for _, l := range stateLs {
		l.fn(StateDisconnected, cause)
	}
	for _, l := range discLs {
		l.fn(cause)
	}
}

// Reconnect re-establishes the remote transport to the same daemon socket/token,
// completes a fresh hello handshake, re-opens workspaces if the daemon restarted,
// re-subscribes all active workspace watches, and transparently reattaches all
// open RemotePTYConn streams.
func (s *Session) Reconnect(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !s.canReconnect() {
		return ErrReconnectUnsupported
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	s.reconnectMu.Lock()
	defer s.reconnectMu.Unlock()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrSessionClosed
	}
	s.reconnecting = true
	prevDaemonID := s.info.DaemonID
	oldMux := s.mux
	oldRPC := s.rpc
	oldRWC := s.rwc
	oldMonCancel := s.monCancel
	oldProcs := s.drainStreamProcsLocked()
	s.mux = nil
	s.rpc = nil
	s.rwc = nil
	s.monCancel = nil
	s.state = StateReconnecting
	stateLs := slices.Clone(s.stateListeners)
	s.mu.Unlock()

	for _, proc := range oldProcs {
		proc.handleTransportClosed(ErrSessionDisconnected)
	}
	for _, l := range stateLs {
		l.fn(StateReconnecting, nil)
	}

	// Tear down old transport outside s.mu.
	if oldMonCancel != nil {
		oldMonCancel()
	}
	if oldRPC != nil {
		_ = oldRPC.Close()
	}
	if oldMux != nil {
		_ = oldMux.Close()
	}
	if oldRWC != nil {
		_ = oldRWC.Close()
	}

	var rwc io.ReadWriteCloser
	var dialErr error
	if s.opts.DialTransport != nil {
		rwc, dialErr = s.opts.DialTransport(ctx)
	} else {
		rwc, dialErr = s.dialSSHProxy(ctx)
	}
	if dialErr != nil {
		s.finishReconnectFailure(dialErr)
		return dialErr
	}

	if err := s.attachAndHandshake(ctx, rwc); err != nil {
		_ = rwc.Close()
		s.finishReconnectFailure(err)
		return err
	}

	s.mu.Lock()
	newDaemonID := s.info.DaemonID
	workspaces := make([]*WorkspaceBackend, 0, len(s.workspaces))
	for _, wb := range s.workspaces {
		workspaces = append(workspaces, wb)
	}
	ptys := make([]*RemotePTYConn, 0, len(s.ptys))
	for _, p := range s.ptys {
		ptys = append(ptys, p)
	}
	gitWatches := make([]*gitWatchSub, 0, len(s.gitWatches))
	for _, gw := range s.gitWatches {
		gitWatches = append(gitWatches, gw)
	}
	s.mu.Unlock()

	daemonChanged := prevDaemonID != "" && newDaemonID != "" && prevDaemonID != newDaemonID
	var restoreErrs []error

	for _, wb := range workspaces {
		if err := wb.restoreAfterReconnect(ctx, daemonChanged); err != nil {
			restoreErrs = append(restoreErrs, err)
		}
	}
	for _, gw := range gitWatches {
		if err := s.restoreGitWatch(ctx, gw); err != nil {
			restoreErrs = append(restoreErrs, err)
		}
	}
	for _, p := range ptys {
		if err := p.reattach(ctx); err != nil {
			if errors.Is(err, remoteproto.ErrNotFound) || errors.Is(err, osErrNotExist()) {
				// PTY exited while disconnected or daemon restarted; let terminal close cleanly.
				p.markRemoteExited(-1)
				s.unregisterPTY(p.ID())
				continue
			}
			restoreErrs = append(restoreErrs, err)
		}
	}
	return errors.Join(restoreErrs...)
}

func (s *Session) finishReconnectFailure(err error) {
	s.mu.Lock()
	s.reconnecting = false
	if !s.closed {
		s.state = StateDisconnected
	}
	listeners := slices.Clone(s.stateListeners)
	s.mu.Unlock()
	for _, l := range listeners {
		l.fn(StateDisconnected, err)
	}
}

// State returns the session's current lifecycle state.
func (s *Session) State() SessionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Latency returns the most recent Mux Ping round-trip latency, or 0 if not yet measured.
func (s *Session) Latency() time.Duration {
	return time.Duration(s.latency.Load())
}

// Info returns a snapshot of the connected remote server metadata.
func (s *Session) Info() SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info
}

// Authority returns the canonical SSH authority for this session.
func (s *Session) Authority() string {
	return s.authority
}

// HomeDir returns the remote user's HOME directory reported by probe/hello.
func (s *Session) HomeDir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info.HomeDir
}

// Done returns a channel closed once Close has completed.
func (s *Session) Done() <-chan struct{} {
	return s.done
}

// OnStateChange registers a callback invoked on session state transitions.
// Call the returned function to unsubscribe.
func (s *Session) OnStateChange(fn func(state SessionState, err error)) func() {
	if fn == nil {
		return func() {}
	}
	id := s.seq.Add(1)
	s.mu.Lock()
	s.stateListeners = append(s.stateListeners, stateListener{id: id, fn: fn})
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		for i, l := range s.stateListeners {
			if l.id == id {
				s.stateListeners = append(s.stateListeners[:i], s.stateListeners[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
	}
}

// OnDisconnect registers a callback invoked when the underlying transport drops
// unexpectedly (not triggered by Session.Close). Call the returned function to unsubscribe.
func (s *Session) OnDisconnect(fn func(err error)) func() {
	if fn == nil {
		return func() {}
	}
	id := s.seq.Add(1)
	s.mu.Lock()
	s.disconnectListeners = append(s.disconnectListeners, disconnectListener{id: id, fn: fn})
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		for i, l := range s.disconnectListeners {
			if l.id == id {
				s.disconnectListeners = append(s.disconnectListeners[:i], s.disconnectListeners[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
	}
}

func (s *Session) activeRPC() (*remoteproto.RPCConn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrSessionClosed
	}
	if s.rpc == nil {
		return nil, ErrSessionDisconnected
	}
	return s.rpc, nil
}

func (s *Session) activeMux() (*remoteproto.Mux, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrSessionClosed
	}
	if s.mux == nil {
		return nil, ErrSessionDisconnected
	}
	return s.mux, nil
}

// Call invokes a JSON-RPC method over Stream 0 and decodes the response into out.
func (s *Session) Call(ctx context.Context, method string, params any, out any) error {
	rpc, err := s.activeRPC()
	if err != nil {
		return err
	}
	if err := rpc.Call(ctx, method, params, out); err != nil {
		return translateRPCError(err)
	}
	return nil
}

// Notify sends a one-way JSON-RPC notification over Stream 0.
func (s *Session) Notify(ctx context.Context, method string, params any) error {
	rpc, err := s.activeRPC()
	if err != nil {
		return err
	}
	if err := rpc.Notify(ctx, method, params); err != nil {
		return translateRPCError(err)
	}
	return nil
}

// OpenStream opens a new multiplexed data stream on the active Mux.
func (s *Session) OpenStream(ctx context.Context) (*remoteproto.Stream, error) {
	stream, _, err := s.openStreamWithGen(ctx)
	return stream, err
}

func (s *Session) openStreamWithGen(ctx context.Context) (*remoteproto.Stream, uint64, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, 0, ErrSessionClosed
	}
	if s.mux == nil {
		s.mu.Unlock()
		return nil, 0, ErrSessionDisconnected
	}
	mux := s.mux
	gen := s.gen
	s.mu.Unlock()

	stream, err := mux.OpenStream(ctx)
	if err != nil {
		return nil, 0, err
	}
	return stream, gen, nil
}

// Ping sends an immediate Mux keepalive Ping and updates Latency.
func (s *Session) Ping(ctx context.Context) (time.Duration, error) {
	mux, err := s.activeMux()
	if err != nil {
		return 0, err
	}
	rtt, err := mux.Ping(ctx)
	if err == nil {
		s.latency.Store(int64(rtt))
	}
	return rtt, err
}

// ShutdownRemoteDaemon requests the remote huncrow-remote daemon to shut down cleanly.
func (s *Session) ShutdownRemoteDaemon(ctx context.Context) error {
	return s.Call(ctx, remoteproto.MethodShutdown, nil, nil)
}

// RemoteWorkspaceOptions configures opening a remote workspace through a Session.
// It is a plain value type; mutate on a single goroutine.
type RemoteWorkspaceOptions struct {
	Exclude    []string
	Restricted bool
}

// OpenWorkspace opens root on the remote host via workspace/open, constructs a
// *WorkspaceBackend, and wraps it in *workspace.Workspace via workspace.OpenRemote
// using a canonical ssh:// identifier and fsutil.POSIXStyle().
func (s *Session) OpenWorkspace(ctx context.Context, root string, opts RemoteWorkspaceOptions) (*WorkspaceBackend, *workspace.Workspace, error) {
	wb, err := s.OpenWorkspaceBackend(ctx, root, opts)
	if err != nil {
		return nil, nil, err
	}
	wsID := wb.Root()
	if s.authority != "" {
		if formatted, fmtErr := remoteuri.Format(s.authority, wb.Root()); fmtErr == nil {
			wsID = formatted
		}
	}
	ws, err := workspace.OpenRemote(wsID, wb.Root(), fsutil.POSIXStyle(), wb, workspace.Options{
		Exclude: opts.Exclude,
	})
	if err != nil {
		_ = wb.Close()
		return nil, nil, err
	}
	return wb, ws, nil
}

// OpenWorkspaceBackend opens root on the remote host and returns a *WorkspaceBackend
// implementing workspace.Backend and workspace.ExternalBackend.
func (s *Session) OpenWorkspaceBackend(ctx context.Context, root string, opts RemoteWorkspaceOptions) (*WorkspaceBackend, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.WorkspaceOpenResult
	if err := s.Call(ctx, remoteproto.MethodWorkspaceOpen, remoteproto.WorkspaceOpenParams{
		Root:       root,
		Exclude:    opts.Exclude,
		Restricted: opts.Restricted,
	}, &res); err != nil {
		return nil, err
	}

	handleID := "ws-" + strconv.FormatUint(s.seq.Add(1), 10)
	wb := newWorkspaceBackend(s, handleID, res.WorkspaceID, res.Root, slices.Clone(opts.Exclude), res.Restricted)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = s.callBestEffortCloseWorkspace(res.WorkspaceID)
		return nil, ErrSessionClosed
	}
	s.workspaces[handleID] = wb
	s.wsByRemoteID[res.WorkspaceID] = wb
	s.mu.Unlock()

	return wb, nil
}

func (s *Session) resolveWorkspaceID(wsID string) string {
	if wsID == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if wb, ok := s.workspaces[wsID]; ok {
		return wb.RemoteWorkspaceID()
	}
	return wsID
}

func (s *Session) remapWorkspaceRemoteID(wb *WorkspaceBackend, oldRemoteID, newRemoteID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if oldRemoteID != "" && s.wsByRemoteID[oldRemoteID] == wb {
		delete(s.wsByRemoteID, oldRemoteID)
	}
	if !s.closed && newRemoteID != "" {
		s.wsByRemoteID[newRemoteID] = wb
	}
}

func (s *Session) unregisterWorkspace(wb *WorkspaceBackend, remoteID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workspaces[wb.handleID] == wb {
		delete(s.workspaces, wb.handleID)
	}
	if remoteID != "" && s.wsByRemoteID[remoteID] == wb {
		delete(s.wsByRemoteID, remoteID)
	}
}

func (s *Session) registerPTY(p *RemotePTYConn) {
	s.mu.Lock()
	if !s.closed {
		s.ptys[p.ptyID] = p
	}
	s.mu.Unlock()
}

func (s *Session) unregisterPTY(ptyID string) {
	s.mu.Lock()
	delete(s.ptys, ptyID)
	s.mu.Unlock()
}

func (s *Session) dispatchWatchEvents(notif remoteproto.WatchEventNotification) {
	s.mu.Lock()
	wb := s.wsByRemoteID[notif.WorkspaceID]
	s.mu.Unlock()
	if wb != nil {
		wb.deliverWatchNotification(notif)
	}
}

func (s *Session) dispatchSearchResult(notif remoteproto.SearchResultNotification) {
	s.mu.Lock()
	sub := s.searches[notif.SearchID]
	s.mu.Unlock()
	if sub != nil {
		sub.deliver(notif)
	}
}

func (s *Session) dispatchPTYExit(notif remoteproto.PTYExitNotification) {
	s.mu.Lock()
	p := s.ptys[notif.PTYID]
	delete(s.ptys, notif.PTYID)
	s.mu.Unlock()
	if p != nil {
		p.markRemoteExited(notif.ExitCode)
	}
}

func (s *Session) dispatchGitWatchEvent(notif remoteproto.GitWatchEventNotification) {
	s.mu.Lock()
	gw := s.gitWatches[notif.WatchID]
	s.mu.Unlock()
	if gw != nil {
		gw.deliver(notif.Paths)
	}
}

func (s *Session) registerLSPProc(serverID string, proc *remoteStreamProcess, gen uint64) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		proc.handleTransportClosed(ErrSessionClosed)
		return
	}
	early := s.earlyLSP[serverID]
	delete(s.earlyLSP, serverID)
	if early != nil {
		// memPipe.WriteString uses a non-blocking leaf lock that never acquires s.mu;
		// replay early stderr before publishing proc so subsequent stderr/exit
		// notifications cannot overtake or drop early diagnostics.
		for _, chunk := range early.stderr {
			proc.appendStderr(chunk)
		}
	}
	if early != nil && early.hasExit {
		s.mu.Unlock()
		proc.handleExit(early.exitCode, early.signal, early.errMsg)
		return
	}
	if s.state != StateConnected || s.rpc == nil || (gen != 0 && s.gen != gen) {
		s.mu.Unlock()
		proc.handleTransportClosed(ErrSessionDisconnected)
		return
	}
	s.lspProcs[serverID] = proc
	s.mu.Unlock()
}

func (s *Session) unregisterLSPProc(serverID string) {
	s.mu.Lock()
	delete(s.lspProcs, serverID)
	delete(s.earlyLSP, serverID)
	s.mu.Unlock()
}

func (s *Session) dispatchLSPStderr(notif remoteproto.LSPStderrNotification) {
	s.mu.Lock()
	proc := s.lspProcs[notif.ServerID]
	if proc == nil && !s.closed && len(s.earlyLSP) < 128 {
		ev := s.earlyLSP[notif.ServerID]
		if ev == nil {
			ev = &earlyProcEvents{}
			s.earlyLSP[notif.ServerID] = ev
		}
		if len(ev.stderr) < 256 {
			ev.stderr = append(ev.stderr, notif.Data)
		}
	}
	s.mu.Unlock()
	if proc != nil {
		proc.appendStderr(notif.Data)
	}
}

func (s *Session) dispatchLSPExit(notif remoteproto.LSPExitNotification) {
	s.mu.Lock()
	proc := s.lspProcs[notif.ServerID]
	delete(s.lspProcs, notif.ServerID)
	if proc == nil && !s.closed && len(s.earlyLSP) < 128 {
		ev := s.earlyLSP[notif.ServerID]
		if ev == nil {
			ev = &earlyProcEvents{}
			s.earlyLSP[notif.ServerID] = ev
		}
		ev.hasExit = true
		ev.exitCode = notif.ExitCode
		ev.signal = notif.Signal
		ev.errMsg = notif.Error
	}
	s.mu.Unlock()
	if proc != nil {
		proc.handleExit(notif.ExitCode, notif.Signal, notif.Error)
	}
}

func (s *Session) registerACPProc(procID string, proc *remoteStreamProcess, gen uint64) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		proc.handleTransportClosed(ErrSessionClosed)
		return
	}
	early := s.earlyACP[procID]
	delete(s.earlyACP, procID)
	if early != nil {
		// memPipe.WriteString uses a non-blocking leaf lock that never acquires s.mu;
		// replay early stderr before publishing proc so subsequent stderr/exit
		// notifications cannot overtake or drop early diagnostics.
		for _, chunk := range early.stderr {
			proc.appendStderr(chunk)
		}
	}
	if early != nil && early.hasExit {
		s.mu.Unlock()
		proc.handleExit(early.exitCode, early.signal, early.errMsg)
		return
	}
	if s.state != StateConnected || s.rpc == nil || (gen != 0 && s.gen != gen) {
		s.mu.Unlock()
		proc.handleTransportClosed(ErrSessionDisconnected)
		return
	}
	s.acpProcs[procID] = proc
	s.mu.Unlock()
}

func (s *Session) unregisterACPProc(procID string) {
	s.mu.Lock()
	delete(s.acpProcs, procID)
	delete(s.earlyACP, procID)
	s.mu.Unlock()
}

func (s *Session) dispatchACPStderr(notif remoteproto.ACPStderrNotification) {
	s.mu.Lock()
	proc := s.acpProcs[notif.ProcessID]
	if proc == nil && !s.closed && len(s.earlyACP) < 128 {
		ev := s.earlyACP[notif.ProcessID]
		if ev == nil {
			ev = &earlyProcEvents{}
			s.earlyACP[notif.ProcessID] = ev
		}
		if len(ev.stderr) < 256 {
			ev.stderr = append(ev.stderr, notif.Data)
		}
	}
	s.mu.Unlock()
	if proc != nil {
		proc.appendStderr(notif.Data)
	}
}

func (s *Session) dispatchACPExit(notif remoteproto.ACPExitNotification) {
	s.mu.Lock()
	proc := s.acpProcs[notif.ProcessID]
	delete(s.acpProcs, notif.ProcessID)
	if proc == nil && !s.closed && len(s.earlyACP) < 128 {
		ev := s.earlyACP[notif.ProcessID]
		if ev == nil {
			ev = &earlyProcEvents{}
			s.earlyACP[notif.ProcessID] = ev
		}
		ev.hasExit = true
		ev.exitCode = notif.ExitCode
		ev.signal = notif.Signal
		ev.errMsg = notif.Error
	}
	s.mu.Unlock()
	if proc != nil {
		proc.handleExit(notif.ExitCode, notif.Signal, notif.Error)
	}
}

func (s *Session) drainStreamProcsLocked() []*remoteStreamProcess {
	procs := make([]*remoteStreamProcess, 0, len(s.lspProcs)+len(s.acpProcs))
	for id, p := range s.lspProcs {
		procs = append(procs, p)
		delete(s.lspProcs, id)
	}
	for id, p := range s.acpProcs {
		procs = append(procs, p)
		delete(s.acpProcs, id)
	}
	s.earlyLSP = make(map[string]*earlyProcEvents)
	s.earlyACP = make(map[string]*earlyProcEvents)
	return procs
}

func (s *Session) setState(state SessionState, err error) {
	s.mu.Lock()
	s.state = state
	listeners := slices.Clone(s.stateListeners)
	s.mu.Unlock()
	for _, l := range listeners {
		l.fn(state, err)
	}
}

func (s *Session) emitState(state SessionState, err error) {
	s.mu.Lock()
	listeners := slices.Clone(s.stateListeners)
	s.mu.Unlock()
	for _, l := range listeners {
		l.fn(state, err)
	}
}

// Close disconnects the session, terminates the local SSH proxy transport,
// stops background monitor goroutines, and closes all local RemotePTYConn and
// watch subscriptions cleanly. Close is idempotent.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.state = StateDisconnected
		monCancel := s.monCancel
		rpc := s.rpc
		mux := s.mux
		rwc := s.rwc
		s.monCancel = nil
		s.rpc = nil
		s.mux = nil
		s.rwc = nil
		ptys := make([]*RemotePTYConn, 0, len(s.ptys))
		for _, p := range s.ptys {
			ptys = append(ptys, p)
		}
		s.ptys = make(map[string]*RemotePTYConn)
		workspaces := make([]*WorkspaceBackend, 0, len(s.workspaces))
		for _, wb := range s.workspaces {
			workspaces = append(workspaces, wb)
		}
		s.workspaces = make(map[string]*WorkspaceBackend)
		s.wsByRemoteID = make(map[string]*WorkspaceBackend)
		gitWatches := make([]*gitWatchSub, 0, len(s.gitWatches))
		for _, gw := range s.gitWatches {
			gitWatches = append(gitWatches, gw)
		}
		s.gitWatches = make(map[string]*gitWatchSub)
		streamProcs := s.drainStreamProcsLocked()
		pfm := s.portForwards
		listeners := slices.Clone(s.stateListeners)
		s.mu.Unlock()

		close(s.done)
		if monCancel != nil {
			monCancel()
		}
		for _, p := range ptys {
			p.markLocalClosed()
		}
		for _, wb := range workspaces {
			wb.markSessionClosed()
		}
		for _, gw := range gitWatches {
			gw.markClosed()
		}
		for _, proc := range streamProcs {
			proc.handleTransportClosed(ErrSessionClosed)
		}
		if pfm != nil {
			_ = pfm.CloseAll()
		}

		var errs []error
		if rpc != nil {
			if err := rpc.Close(); err != nil && !errors.Is(err, remoteproto.ErrMuxClosed) {
				errs = append(errs, err)
			}
		}
		if mux != nil {
			if err := mux.Close(); err != nil && !errors.Is(err, remoteproto.ErrMuxClosed) {
				errs = append(errs, err)
			}
		}
		if rwc != nil {
			_ = rwc.Close()
		}
		s.wg.Wait()

		for _, l := range listeners {
			l.fn(StateDisconnected, nil)
		}
		s.closeErr = errors.Join(errs...)
	})
	return s.closeErr
}

func (s *Session) callBestEffortCloseWorkspace(remoteWorkspaceID string) error {
	if remoteWorkspaceID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return s.Call(ctx, remoteproto.MethodWorkspaceClose, remoteproto.WorkspaceCloseParams{
		WorkspaceID: remoteWorkspaceID,
	}, nil)
}

// ensureOrReadRemoteToken atomically creates tokenFile with 0600 permissions
// (feeding a locally generated 256-bit hex token via stdin so it never appears
// in process argv) if it does not already exist, and returns the effective token.
func ensureOrReadRemoteToken(ctx context.Context, sshOpts CommandOptions, tokenFile string) (string, error) {
	if tokenFile == "" || hasControlChars(tokenFile) {
		return "", fmt.Errorf("%w: invalid remote token file path", ErrInvalidConfig)
	}
	candidate, err := randomHexToken(32)
	if err != nil {
		return "", fmt.Errorf("remotessh: generate daemon token: %w", err)
	}
	script := `set -eu; umask 077; tok="$1"; dir=$(dirname "$tok"); ` +
		`mkdir -p "$dir"; chmod 0700 "$dir"; ` +
		`if [ ! -s "$tok" ]; then tmp="$dir/.tok-$$"; cat > "$tmp"; chmod 0600 "$tmp"; ln "$tmp" "$tok" 2>/dev/null || true; rm -f "$tmp"; fi; ` +
		`cat "$tok"`
	cmd := "sh -c " + ShellQuote(script) + " _ " + ShellQuote(tokenFile)
	res, err := RunSSH(ctx, sshOpts, cmd, strings.NewReader(candidate+"\n"))
	if err != nil {
		return "", fmt.Errorf("remotessh: ensure remote daemon token: %w", err)
	}
	tok := strings.TrimSpace(string(res.Stdout))
	if tok == "" {
		return "", errors.New("remotessh: remote daemon token file is empty")
	}
	return tok, nil
}

func readRemoteToken(ctx context.Context, sshOpts CommandOptions, tokenFile string) (string, error) {
	if tokenFile == "" || hasControlChars(tokenFile) {
		return "", fmt.Errorf("%w: invalid remote token file path", ErrInvalidConfig)
	}
	cmd := "sh -c 'cat -- \"$1\"' _ " + ShellQuote(tokenFile)
	res, err := RunSSH(ctx, sshOpts, cmd, nil)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}
