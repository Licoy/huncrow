package agents

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/idemcp"
)

type serviceConn struct {
	service     *Service
	agentID     string
	root        string
	extra       []string
	ctx         context.Context
	cancel      context.CancelFunc
	ready       chan struct{}
	done        chan struct{}
	conn        *acp.Conn // conn and err are published by closing ready
	err         error
	roots       []*os.Root
	remoteRoots []string
	routes      map[string]*serviceChat // guarded by service.mu
	waiters     int                     // guarded by service.mu

	// The reader and the caller receiving session/new both publish updates.
	// Hold this lock across delivery to preserve wire order in that handoff.
	updateMu   sync.Mutex
	pendingNew int
	updates    []acp.SessionNotification
}

func (s *Service) connection(ctx context.Context, agent Agent, ws Workspace) (*serviceConn, error) {
	if agent.ProviderID != "" {
		return nil, acp.ErrNotSupported
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, acp.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if agent.Status != Ready || agent.ID == "" {
		s.mu.Unlock()
		return nil, fmt.Errorf("agents: agent %q is not ready (status %d)", agent.ID, agent.Status)
	}
	style := s.pathStyle()
	if !style.IsAbs(ws.Root) || slices.ContainsFunc(ws.Extra, func(path string) bool { return !style.IsAbs(path) }) {
		s.mu.Unlock()
		return nil, errors.New("agents: workspace roots must be absolute")
	}
	extra := slices.Clone(ws.Extra)
	slices.Sort(extra)
	extra = slices.DeleteFunc(slices.Compact(extra), func(path string) bool { return path == ws.Root })
	prior := s.connections[agent.ID]
	c := prior
	if prior == nil || prior.root != ws.Root || !slices.Equal(prior.extra, extra) || !prior.available() {
		c = s.startConnection(agent, Workspace{Root: ws.Root, Extra: extra}, prior)
	}
	c.waiters++
	s.mu.Unlock()
	defer c.releaseWaiter()
	return c.waitReady(ctx)
}

// startConnection replaces the slot while service.mu is held. Its worker waits
// for the previous process to exit before starting another process for this ID.
func (s *Service) startConnection(agent Agent, ws Workspace, prior *serviceConn) *serviceConn {
	if prior != nil {
		prior.cancel()
	}
	lifetime, cancel := context.WithCancel(context.Background())
	c := &serviceConn{
		service: s, agentID: agent.ID, root: ws.Root, extra: ws.Extra, ctx: lifetime, cancel: cancel,
		ready: make(chan struct{}), done: make(chan struct{}), routes: make(map[string]*serviceChat),
	}
	spec := acp.LaunchSpec{
		Command: agent.Launch.Command, Dir: ws.Root,
		Args: slices.Clone(agent.Launch.Args), Env: slices.Clone(agent.Launch.Env),
	}
	s.connections[agent.ID] = c
	s.workers.Go(func() { c.run(prior, spec) })
	return c
}

func (c *serviceConn) waitReady(ctx context.Context) (*serviceConn, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ctx.Done():
		// An intentionally replaced generation or a shutdown invalidates this slot.
		select {
		case <-c.ready:
		default:
			return nil, acp.ErrClosed
		}
	case <-c.ready:
	}
	if c.err != nil {
		return nil, c.err
	}
	if !c.available() {
		if err := c.conn.Err(); err != nil {
			return nil, err
		}
		return nil, acp.ErrClosed
	}
	return c, ctx.Err()
}

// releaseWaiter stops a pending initialization once no caller is waiting for it.
func (c *serviceConn) releaseWaiter() {
	s := c.service
	s.mu.Lock()
	defer s.mu.Unlock()
	c.waiters--
	if c.waiters == 0 {
		select {
		case <-c.ready:
		default:
			c.cancel()
		}
	}
}

func (c *serviceConn) run(prior *serviceConn, spec acp.LaunchSpec) {
	defer close(c.done)
	defer c.cancel()
	if prior != nil {
		<-prior.done
	}
	c.conn, c.err = c.launch(spec)
	close(c.ready)
	if c.err != nil {
		return
	}
	select {
	case <-c.conn.Done():
	case <-c.ctx.Done():
		if err := c.conn.Close(); err != nil {
			slog.Warn("ACP agent cleanup failed", "agent", c.agentID, "error", err)
		}
	}
	c.cancel()
	c.updateMu.Lock()
	c.updates = nil
	c.updateMu.Unlock()
	if err := c.closeRoots(); err != nil {
		slog.Warn("ACP workspace cleanup failed", "agent", c.agentID, "error", err)
	}
	if err := c.conn.Err(); !errors.Is(err, acp.ErrClosed) {
		c.service.emit(EventAgentExited{AgentID: c.agentID, Err: err})
	}
}

func (c *serviceConn) launch(spec acp.LaunchSpec) (*acp.Conn, error) {
	if c.ctx.Err() != nil {
		return nil, acp.ErrClosed
	}
	roots := append([]string{c.root}, c.extra...)
	if c.service.isRemote() {
		style := c.service.pathStyle()
		c.remoteRoots = make([]string, len(roots))
		for i, r := range roots {
			c.remoteRoots[i] = style.Clean(r)
		}
		opts := []acp.Option{
			acp.WithRoots(c.remoteRoots),
			acp.WithRemotePathStyle(style),
			acp.WithProxy(c.service.opts.Proxy),
		}
		if c.service.opts.RemoteStarter != nil {
			opts = append(opts, acp.WithProcessStarter(c.service.opts.RemoteStarter))
		}
		return acp.Start(c.ctx, spec, c.service.opts.Client, c, opts...)
	}
	if err := c.openRoots(roots); err != nil {
		return nil, errors.Join(err, c.closeRoots())
	}
	conn, err := acp.Start(c.ctx, spec, c.service.opts.Client, c, acp.WithRoots(roots), acp.WithProxy(c.service.opts.Proxy))
	if err != nil {
		return nil, errors.Join(err, c.closeRoots())
	}
	return conn, nil
}

// available reports whether this slot is starting or has a live process.
func (c *serviceConn) available() bool {
	if c.ctx.Err() != nil {
		return false
	}
	select {
	case <-c.ready:
		return c.err == nil && c.conn.Err() == nil
	default:
		return true
	}
}

func (c *serviceConn) open(ctx context.Context, ws Workspace) (ChatInfo, error) {
	s := c.service
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ChatInfo{}, acp.ErrClosed
	}
	s.callbacks.Add(1)
	s.mu.Unlock()
	defer s.callbacks.Done()

	chatID := ChatID(rand.Text())
	mcpServers, sysPrompt, mcpHandle := s.prepareIDEMCP(c.conn, chatID)

	c.updateMu.Lock()
	c.pendingNew++
	c.updateMu.Unlock()
	state, err := c.conn.NewSession(ctx, acp.NewSessionRequest{
		CWD:                   c.root,
		AdditionalDirectories: slices.Clone(ws.Extra),
		MCPServers:            mcpServers,
		SystemPrompt:          sysPrompt,
	})
	chat, err := c.finishOpening(chatID, state.SessionID, mcpHandle, err)
	if err != nil {
		return ChatInfo{}, c.sessionError(err)
	}
	return s.finishChat(chat, state)
}

func (c *serviceConn) finishOpening(chatID ChatID, sessionID string, mcpHandle idemcp.SessionHandle, err error) (*serviceChat, error) {
	c.updateMu.Lock()
	defer c.updateMu.Unlock()
	var chat *serviceChat
	if err == nil {
		chat, err = c.registerChatWithID(chatID, sessionID, mcpHandle)
	}
	if err != nil {
		mcpHandle.Close()
	}
	c.pendingNew--
	c.deliverUpdates()
	return chat, err
}

func (c *serviceConn) registerChatWithID(chatID ChatID, sessionID string, mcpHandle idemcp.SessionHandle) (*serviceChat, error) {
	s := c.service
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, acp.ErrClosed
	}
	if !c.available() {
		return nil, ErrChatDisconnected
	}
	if c.routes[sessionID] != nil {
		return nil, fmt.Errorf("agents: session %q is already attached to a chat", sessionID)
	}
	if chatID == "" {
		chatID = ChatID(rand.Text())
	}
	ctx, cancel := context.WithCancel(c.ctx)
	chat := &serviceChat{
		id:            chatID,
		conn:          c,
		sessionID:     sessionID,
		ctx:           ctx,
		cancel:        cancel,
		setOption:     make(chan struct{}, 1),
		ideMCPSession: mcpHandle,
		ideMCPEnabled: mcpHandle.ID != "",
	}
	c.routes[sessionID] = chat
	s.chats[chat.id] = chat
	return chat, nil
}

func (s *Service) finishChat(chat *serviceChat, state acp.SessionState) (ChatInfo, error) {
	s.mu.Lock()
	if _, err := s.chatLocked(chat.id); err != nil {
		s.mu.Unlock()
		s.CloseChat(chat.id)
		return ChatInfo{}, err
	}
	defer s.mu.Unlock()
	chat.initOptions(state)
	chat.ready = true
	return ChatInfo{
		ID: chat.id, AgentID: chat.conn.agentID, SessionID: chat.sessionID,
		Agent: chat.conn.conn.Agent(), Options: cloneOptions(chat.options),
	}, nil
}

func (c *serviceConn) SessionUpdate(n acp.SessionNotification) {
	c.updateMu.Lock()
	defer c.updateMu.Unlock()
	c.updates = append(c.updates, n)
	c.deliverUpdates()
}

// deliverUpdates may pause on an unknown ID while session/new is in flight.
// Once the response identifies the session, it can route its early updates and
// drain the remainder in order. Unknown IDs without an opening chat are ignored.
func (c *serviceConn) deliverUpdates() {
	s := c.service
	for len(c.updates) != 0 {
		n := c.updates[0]
		s.mu.Lock()
		chat := c.routes[n.SessionID]
		if s.closed || c.ctx.Err() != nil {
			s.mu.Unlock()
			c.updates = nil
			return
		}
		if chat == nil && c.pendingNew != 0 {
			s.mu.Unlock()
			return
		}
		if chat != nil {
			chat.updateOptions(n.Update)
			chat.recordToolUpdate(n.Update)
		}
		s.mu.Unlock()
		c.updates[0] = acp.SessionNotification{}
		c.updates = c.updates[1:]
		if chat != nil {
			s.emit(EventUpdate{Chat: chat.id, Update: n.Update})
		}
	}
	c.updates = nil
}
