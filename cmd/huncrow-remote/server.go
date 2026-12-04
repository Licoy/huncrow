package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/workspace"
)

// Server hosts persistent remote workspaces and PTY sessions across one or
// more client connections (stdio single-session or Unix-socket daemon mode).
// All methods are safe for concurrent use.
type Server struct {
	token      string
	daemonID   string
	version    string
	homeDir    string
	singleUse  bool // When true (stdio mode), closing the client also closes workspaces/PTYs.
	onShutdown func()

	mu         sync.Mutex
	workspaces map[string]*workspaceSession
	ptys       map[string]*remotePTY
	tempFiles  map[string]struct{}
	closed     bool

	envOnce   sync.Once
	cachedEnv []string

	seq atomic.Uint64
}

type serverOptions struct {
	Token      string
	DaemonID   string
	Version    string
	SingleUse  bool
	OnShutdown func()
}

func newServer(opts serverOptions) *Server {
	daemonID := opts.DaemonID
	if daemonID == "" {
		daemonID = randomHex(16)
	}
	ver := opts.Version
	if ver == "" {
		ver = Version
	}
	home, _ := os.UserHomeDir()
	return &Server{
		token:      opts.Token,
		daemonID:   daemonID,
		version:    ver,
		homeDir:    home,
		singleUse:  opts.SingleUse,
		onShutdown: opts.OnShutdown,
		workspaces: make(map[string]*workspaceSession),
		ptys:       make(map[string]*remotePTY),
		tempFiles:  make(map[string]struct{}),
	}
}

func (s *Server) loginEnv(ctx context.Context) []string {
	s.envOnce.Do(func() {
		resolveCtx := ctx
		if resolveCtx == nil || resolveCtx.Err() != nil {
			resolveCtx = context.Background()
		}
		env, err := shellenv.Resolve(resolveCtx, 5*time.Second)
		if err == nil && len(env) > 0 {
			s.cachedEnv = env
		} else {
			s.cachedEnv = os.Environ()
		}
	})
	return slices.Clone(s.cachedEnv)
}

func (s *Server) nextID(prefix string) string {
	n := s.seq.Add(1)
	return prefix + "-" + randomHex(4) + "-" + itoaUint64(n)
}

// ServeConn runs a single multiplexed client session over rwc until the client
// disconnects or ctx is canceled.
func (s *Server) ServeConn(ctx context.Context, rwc io.ReadWriteCloser) error {
	mux := remoteproto.NewMux(rwc, true)
	rpc := remoteproto.NewDeferredRPCConnFromMux(mux)

	sessCtx, cancel := context.WithCancel(ctx)
	cs := &clientSession{
		server:         s,
		mux:            mux,
		rpc:            rpc,
		ctx:            sessCtx,
		cancel:         cancel,
		pendingStreams: make(map[uint32]*remoteproto.Stream),
		streamWaiters:  make(map[uint32]chan *remoteproto.Stream),
		watches:        make(map[string]*workspaceSession),
		attachedPTYs:   make(map[string]*remoteproto.Stream),
		gitWatches:     make(map[string]*gitWatchEntry),
		lspProcs:       make(map[string]*streamProcess),
		acpProcs:       make(map[string]*streamProcess),
		forwards:       make(map[string]*portForwardTunnel),
	}
	if s.token == "" {
		cs.authenticated.Store(true)
	}

	cs.registerHandlers()
	rpc.Start()

	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		cs.acceptStreamsLoop()
	}()

	select {
	case <-sessCtx.Done():
	case <-mux.Done():
	case <-rpc.Done():
	}

	cancel()
	_ = rpc.Close()
	_ = mux.Close()
	<-acceptDone
	cs.cleanup()

	if s.singleUse {
		_ = s.Close()
	}
	return nil
}

// Close shuts down all open workspaces and kills all running PTYs.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	workspaces := make([]*workspaceSession, 0, len(s.workspaces))
	for _, ws := range s.workspaces {
		workspaces = append(workspaces, ws)
	}
	s.workspaces = make(map[string]*workspaceSession)

	ptys := make([]*remotePTY, 0, len(s.ptys))
	for _, p := range s.ptys {
		ptys = append(ptys, p)
	}
	s.ptys = make(map[string]*remotePTY)

	tempFiles := make([]string, 0, len(s.tempFiles))
	for p := range s.tempFiles {
		tempFiles = append(tempFiles, p)
	}
	s.tempFiles = make(map[string]struct{})
	s.mu.Unlock()

	var errs []error
	for _, ws := range workspaces {
		if err := ws.close(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, p := range ptys {
		if err := p.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, p := range tempFiles {
		_ = os.Remove(p)
	}
	return errors.Join(errs...)
}

func (s *Server) getWorkspace(id string) (*workspaceSession, error) {
	if id == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "workspaceId is required")
	}
	s.mu.Lock()
	ws := s.workspaces[id]
	s.mu.Unlock()
	if ws == nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeNotFound, "workspace %q not found", id)
	}
	return ws, nil
}

func (s *Server) checkWorkspaceRestricted(workspaceID string) error {
	if workspaceID == "" {
		return nil
	}
	ws, err := s.getWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if ws.restricted {
		return remoteproto.NewRPCError(remoteproto.CodeRestricted, "operation is disabled in restricted workspace mode")
	}
	return nil
}

type workspaceSession struct {
	id         string
	ws         *workspace.Workspace
	restricted bool

	watchMu      sync.Mutex
	watchCtx     context.Context
	watchCancel  context.CancelFunc
	watchStarted bool
	watchReady   chan struct{}
	subscribers  map[string]*watchSubscriber
}

type watchSubscriber struct {
	watchID string
	client  *clientSession
}

func newWorkspaceSession(id string, ws *workspace.Workspace, restricted bool, watchReady chan struct{}) *workspaceSession {
	ctx, cancel := context.WithCancel(context.Background())
	if watchReady == nil {
		watchReady = make(chan struct{})
	}
	return &workspaceSession{
		id:          id,
		ws:          ws,
		restricted:  restricted,
		watchCtx:    ctx,
		watchCancel: cancel,
		watchReady:  watchReady,
		subscribers: make(map[string]*watchSubscriber),
	}
}

func (ws *workspaceSession) close() error {
	ws.watchMu.Lock()
	ws.subscribers = make(map[string]*watchSubscriber)
	ws.watchMu.Unlock()
	ws.watchCancel()
	return ws.ws.Close()
}

type clientSession struct {
	server        *Server
	mux           *remoteproto.Mux
	rpc           *remoteproto.RPCConn
	ctx           context.Context
	cancel        context.CancelFunc
	authenticated atomic.Bool

	streamsMu      sync.Mutex
	pendingStreams map[uint32]*remoteproto.Stream
	streamWaiters  map[uint32]chan *remoteproto.Stream
	streamsClosed  bool

	stateMu      sync.Mutex
	watches      map[string]*workspaceSession
	attachedPTYs map[string]*remoteproto.Stream
	gitWatches   map[string]*gitWatchEntry
	lspProcs     map[string]*streamProcess
	acpProcs     map[string]*streamProcess
	forwards     map[string]*portForwardTunnel
}

func (cs *clientSession) registerHandlers() {
	cs.rpc.Handle(remoteproto.MethodHello, cs.handleHello)
	cs.rpc.Handle(remoteproto.MethodShutdown, cs.requireAuth(cs.handleShutdown))

	// Workspace & filesystem handlers.
	cs.rpc.Handle(remoteproto.MethodWorkspaceOpen, cs.requireAuth(cs.handleWorkspaceOpen))
	cs.rpc.Handle(remoteproto.MethodWorkspaceClose, cs.requireAuth(cs.handleWorkspaceClose))
	cs.rpc.Handle(remoteproto.MethodFSList, cs.requireAuth(cs.handleFSList))
	cs.rpc.Handle(remoteproto.MethodFSReadFile, cs.requireAuth(cs.handleFSReadFile))
	cs.rpc.Handle(remoteproto.MethodFSReadExternal, cs.requireAuth(cs.handleFSReadExternal))
	cs.rpc.Handle(remoteproto.MethodFSStatFile, cs.requireAuth(cs.handleFSStatFile))
	cs.rpc.Handle(remoteproto.MethodFSStatExternal, cs.requireAuth(cs.handleFSStatExternal))
	cs.rpc.Handle(remoteproto.MethodFSStatBatch, cs.requireAuth(cs.handleFSStatBatch))
	cs.rpc.Handle(remoteproto.MethodFSCheckFile, cs.requireAuth(cs.handleFSCheckFile))
	cs.rpc.Handle(remoteproto.MethodFSWriteFile, cs.requireAuth(cs.handleFSWriteFile))
	cs.rpc.Handle(remoteproto.MethodFSMutate, cs.requireAuth(cs.handleFSMutate))
	cs.rpc.Handle(remoteproto.MethodFSReadme, cs.requireAuth(cs.handleFSReadme))

	// Watch handlers.
	cs.rpc.Handle(remoteproto.MethodWatchStart, cs.requireAuth(cs.handleWatchStart))
	cs.rpc.Handle(remoteproto.MethodWatchStop, cs.requireAuth(cs.handleWatchStop))
	cs.rpc.Handle(remoteproto.MethodWatchDirs, cs.requireAuth(cs.handleWatchDirs))

	// Search & index handlers.
	cs.rpc.Handle(remoteproto.MethodSearchRun, cs.requireAuth(cs.handleSearchRun))
	cs.rpc.Handle(remoteproto.MethodSearchReplace, cs.requireAuth(cs.handleSearchReplace))
	cs.rpc.Handle(remoteproto.MethodIndexSnapshot, cs.requireAuth(cs.handleIndexSnapshot))

	// PTY & terminal handlers.
	cs.rpc.Handle(remoteproto.MethodPTYOpen, cs.requireAuth(cs.handlePTYOpen))
	cs.rpc.Handle(remoteproto.MethodPTYResize, cs.requireAuth(cs.handlePTYResize))
	cs.rpc.Handle(remoteproto.MethodPTYClose, cs.requireAuth(cs.handlePTYClose))
	cs.rpc.Handle(remoteproto.MethodTermDetectShell, cs.requireAuth(cs.handleDetectShells))
	cs.rpc.Handle(remoteproto.MethodTermResolveLink, cs.requireAuth(cs.handleResolveLink))
	cs.rpc.Handle(remoteproto.MethodEnvResolve, cs.requireAuth(cs.handleEnvResolve))

	// Phase 2 & 3 Git handlers.
	cs.rpc.Handle(remoteproto.MethodGitVersion, cs.requireAuth(cs.handleGitVersion))
	cs.rpc.Handle(remoteproto.MethodGitInspectWorkspace, cs.requireAuth(cs.handleGitInspectWorkspace))
	cs.rpc.Handle(remoteproto.MethodGitDiscoverRepositories, cs.requireAuth(cs.handleGitDiscoverRepositories))
	cs.rpc.Handle(remoteproto.MethodGitRunCommand, cs.requireAuth(cs.handleGitRunCommand))
	cs.rpc.Handle(remoteproto.MethodGitRun, cs.requireAuth(cs.handleGitRunLegacy))
	cs.rpc.Handle(remoteproto.MethodGitReadFile, cs.requireAuth(cs.handleGitReadFile))
	cs.rpc.Handle(remoteproto.MethodGitStat, cs.requireAuth(cs.handleGitStat))
	cs.rpc.Handle(remoteproto.MethodGitResolvePath, cs.requireAuth(cs.handleGitResolvePath))
	cs.rpc.Handle(remoteproto.MethodGitWriteTemp, cs.requireAuth(cs.handleGitWriteTemp))
	cs.rpc.Handle(remoteproto.MethodGitRemove, cs.requireAuth(cs.handleGitRemove))
	cs.rpc.Handle(remoteproto.MethodGitWatchStart, cs.requireAuth(cs.handleGitWatchStart))
	cs.rpc.Handle(remoteproto.MethodGitWatchStop, cs.requireAuth(cs.handleGitWatchStop))
	cs.rpc.Handle(remoteproto.MethodGitStatus, cs.requireAuth(cs.handlePhase2Exec))

	// Phase 2 & 3 LSP handlers.
	cs.rpc.Handle(remoteproto.MethodLSPLookCommand, cs.requireAuth(cs.handleLSPLookCommand))
	cs.rpc.Handle(remoteproto.MethodLSPFindServerRoot, cs.requireAuth(cs.handleLSPFindServerRoot))
	cs.rpc.Handle(remoteproto.MethodLSPStart, cs.requireAuth(cs.handleLSPStart))
	cs.rpc.Handle(remoteproto.MethodLSPKill, cs.requireAuth(cs.handleLSPKill))
	cs.rpc.Handle(remoteproto.MethodLSPStop, cs.requireAuth(cs.handleLSPKill))
	cs.rpc.Handle(remoteproto.MethodLSPReadTargetFile, cs.requireAuth(cs.handleLSPReadTargetFile))

	// Phase 2 Format handlers.
	cs.rpc.Handle(remoteproto.MethodFormatLook, cs.requireAuth(cs.handleFormatLook))
	cs.rpc.Handle(remoteproto.MethodFormatRun, cs.requireAuth(cs.handleFormatRun))

	// Phase 3 ACP handlers.
	cs.rpc.Handle(remoteproto.MethodACPLookCommand, cs.requireAuth(cs.handleACPLookCommand))
	cs.rpc.Handle(remoteproto.MethodACPStart, cs.requireAuth(cs.handleACPStart))
	cs.rpc.Handle(remoteproto.MethodACPKill, cs.requireAuth(cs.handleACPKill))

	// Phase 3 Port Forwarding handlers.
	cs.rpc.Handle(remoteproto.MethodPortForwardDial, cs.requireAuth(cs.handlePortForwardDial))
	cs.rpc.Handle(remoteproto.MethodPortForwardOpen, cs.requireAuth(cs.handlePortForwardOpenLegacy))
	cs.rpc.Handle(remoteproto.MethodPortForwardClose, cs.requireAuth(cs.handlePortForwardClose))
	cs.rpc.Handle(remoteproto.MethodPortForwardListListening, cs.requireAuth(cs.handlePortForwardListListening))
}

func (cs *clientSession) requireAuth(h remoteproto.RPCHandler) remoteproto.RPCHandler {
	return func(ctx context.Context, params json.RawMessage) (any, error) {
		if !cs.authenticated.Load() {
			return nil, remoteproto.NewRPCError(remoteproto.CodeUnauthorized, "handshake authentication required")
		}
		return h(ctx, params)
	}
}

func (cs *clientSession) handleHello(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.HelloParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode hello: %v", err)
		}
	}
	if p.ProtocolVersion != 0 && p.ProtocolVersion != remoteproto.ProtocolVersion {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "unsupported protocol version %d (server supports %d)", p.ProtocolVersion, remoteproto.ProtocolVersion)
	}
	if cs.server.token != "" {
		if subtle.ConstantTimeCompare([]byte(p.Token), []byte(cs.server.token)) != 1 {
			return nil, remoteproto.NewRPCError(remoteproto.CodeUnauthorized, "invalid session token")
		}
	}
	cs.authenticated.Store(true)
	return remoteproto.HelloResult{
		ProtocolVersion: remoteproto.ProtocolVersion,
		ServerVersion:   cs.server.version,
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		HomeDir:         cs.server.homeDir,
		PID:             os.Getpid(),
		DaemonID:        cs.server.daemonID,
	}, nil
}

func (cs *clientSession) handleShutdown(_ context.Context, _ json.RawMessage) (any, error) {
	if fn := cs.server.onShutdown; fn != nil {
		// Defer cancellation briefly so the RPC reply flushes to the client before teardown.
		time.AfterFunc(25*time.Millisecond, fn)
	}
	return struct{}{}, nil
}

func (cs *clientSession) handlePhase2Exec(_ context.Context, raw json.RawMessage) (any, error) {
	var target struct {
		WorkspaceID string `json:"workspaceId"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &target)
	}
	if err := cs.server.checkWorkspaceRestricted(target.WorkspaceID); err != nil {
		return nil, err
	}
	return nil, remoteproto.NewRPCError(remoteproto.CodeUnavailable, "feature is not yet implemented in this server version")
}

func (cs *clientSession) acceptStreamsLoop() {
	for {
		st, err := cs.mux.AcceptStream(cs.ctx)
		if err != nil {
			return
		}
		cs.streamsMu.Lock()
		if cs.streamsClosed {
			cs.streamsMu.Unlock()
			_ = st.Close()
			return
		}
		if ch, ok := cs.streamWaiters[st.ID()]; ok {
			delete(cs.streamWaiters, st.ID())
			cs.streamsMu.Unlock()
			ch <- st
			continue
		}
		cs.pendingStreams[st.ID()] = st
		cs.streamsMu.Unlock()
	}
}

func (cs *clientSession) takeStream(ctx context.Context, streamID uint32) (*remoteproto.Stream, error) {
	if streamID == remoteproto.ControlStreamID {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "streamId must be a non-zero data stream")
	}
	cs.streamsMu.Lock()
	if cs.streamsClosed {
		cs.streamsMu.Unlock()
		return nil, remoteproto.ErrMuxClosed
	}
	if st, ok := cs.pendingStreams[streamID]; ok {
		delete(cs.pendingStreams, streamID)
		cs.streamsMu.Unlock()
		return st, nil
	}
	ch := make(chan *remoteproto.Stream, 1)
	cs.streamWaiters[streamID] = ch
	cs.streamsMu.Unlock()

	select {
	case st, ok := <-ch:
		if !ok || st == nil {
			return nil, remoteproto.ErrMuxClosed
		}
		return st, nil
	case <-ctx.Done():
		cs.streamsMu.Lock()
		if cur, ok := cs.streamWaiters[streamID]; ok && cur == ch {
			delete(cs.streamWaiters, streamID)
		}
		cs.streamsMu.Unlock()
		return nil, ctx.Err()
	case <-cs.mux.Done():
		return nil, remoteproto.ErrMuxClosed
	}
}

func (cs *clientSession) cleanup() {
	cs.streamsMu.Lock()
	cs.streamsClosed = true
	for id, st := range cs.pendingStreams {
		_ = st.Close()
		delete(cs.pendingStreams, id)
	}
	for id, ch := range cs.streamWaiters {
		close(ch)
		delete(cs.streamWaiters, id)
	}
	cs.streamsMu.Unlock()

	cs.stateMu.Lock()
	watches := cs.watches
	cs.watches = nil
	attached := cs.attachedPTYs
	cs.attachedPTYs = nil
	gitWatches := cs.gitWatches
	cs.gitWatches = nil
	lspProcs := cs.lspProcs
	cs.lspProcs = nil
	acpProcs := cs.acpProcs
	cs.acpProcs = nil
	forwards := cs.forwards
	cs.forwards = nil
	cs.stateMu.Unlock()

	for watchID, ws := range watches {
		ws.watchMu.Lock()
		delete(ws.subscribers, watchID)
		ws.watchMu.Unlock()
	}

	for _, gw := range gitWatches {
		gw.stop()
	}

	for _, proc := range lspProcs {
		proc.Kill()
	}
	for _, proc := range acpProcs {
		proc.Kill()
	}
	for _, proc := range lspProcs {
		proc.Wait()
	}
	for _, proc := range acpProcs {
		proc.Wait()
	}
	for _, fw := range forwards {
		fw.close()
	}

	for ptyID, stream := range attached {
		cs.server.mu.Lock()
		p := cs.server.ptys[ptyID]
		cs.server.mu.Unlock()
		if p != nil {
			p.Detach(stream)
		}
	}
}

func randomHex(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func itoaUint64(v uint64) string {
	var buf [20]byte
	i := len(buf)
	if v == 0 {
		return "0"
	}
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
