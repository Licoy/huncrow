package agents

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/idemcp"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/netproxy"
)

// ChatID identifies a local conversation independently of ACP session IDs.
type ChatID string

// PermissionID identifies a live permission request.
type PermissionID string

// Workspace contains the session working directory and additional roots.
// Its mutable fields should be used by one goroutine at a time unless synchronized.
type Workspace struct {
	Root  string
	Extra []string
}

// ChatInfo describes a connected conversation. Each call returns an independent
// snapshot whose mutable fields should be used by one goroutine at a time.
type ChatInfo struct {
	ID                 ChatID
	AgentID, SessionID string
	Agent              acp.AgentInfo
	Options            []acp.ConfigOption
}

// Host bridges ACP callbacks to the application. Methods may run concurrently.
type Host interface {
	// OpenDocument returns the current buffer, including unsaved changes.
	OpenDocument(path string) (text string, ok bool)
	// ApplyToOpenDocument applies an undoable edit to an open buffer.
	ApplyToOpenDocument(path, content string) (handled bool, err error)
	// Event delivers an event. It must return promptly and leave blocking
	// operations to the event consumer.
	Event(ev Event)
}

// RemoteFS reads and writes remote workspace files when ACP file callbacks
// fall through past open editor buffers. Implementations must be safe for
// concurrent use.
type RemoteFS interface {
	ReadTextFile(ctx context.Context, path string) (string, error)
	WriteTextFile(ctx context.Context, path, content string) error
}

// ServiceOptions configures the service's ACP identity, application host and proxy.
type ServiceOptions struct {
	Client acp.ClientInfo
	Host   Host
	Proxy  *netproxy.Service
	// KeyStore is resolved only when sending a prompt with a credential reference.
	KeyStore func() (*llm.KeyStore, error)

	// PrivateSessionDir stores persistent ownership markers for background sessions.
	PrivateSessionDir string
	// TextIdleTimeout defaults to ten minutes when it is nonpositive.
	TextIdleTimeout time.Duration

	// RemoteStarter launches ACP agent processes on a remote host (for example
	// via huncrow-remote). When non-nil (or when RemoteStyle is POSIX), workspace
	// paths skip local os.OpenRoot/EvalSymlinks and delegate fallback file I/O to RemoteFS.
	RemoteStarter acp.ProcessStarter
	// RemoteStyle configures lexical path rules for remote workspaces (typically
	// fsutil.POSIXStyle()). Zero defaults to POSIXStyle when remote, else LocalStyle.
	RemoteStyle fsutil.PathStyle
	// RemoteFS performs remote disk reads/writes when a file is not open in Host.
	RemoteFS RemoteFS

	// EditorContext supplies point-in-time editor snapshots to Huncrow's built-in
	// read-only IDE MCP server. Nil disables IDE MCP injection.
	EditorContext func(ctx context.Context, chatID ChatID) idemcp.Snapshot
	// EditorContextEnabled reports whether global editor context sharing is active.
	// When nil, EditorContext != nil enables it.
	EditorContextEnabled func() bool
	// MCPBridgeCommand optionally overrides os.Executable() for the stdio MCP bridge.
	MCPBridgeCommand string
}

// Event is a notification delivered to Host.Event. Mutable portions of an
// event belong to the recipient and should be used by one goroutine at a time.
type Event interface{ agentEvent() }

// EventUpdate delivers a session update or the end of replay in update order.
// Its mutable update data should be used by one goroutine at a time.
type EventUpdate struct {
	Chat   ChatID
	Update acp.Update
}

// replayFinished is a local update carried through the same path as replay.
type replayFinished struct{ acp.UpdateUnknown }

// EventPermission asks the host to display a permission request. Its mutable
// request data should be used by one goroutine at a time.
type EventPermission struct {
	Chat    ChatID
	ID      PermissionID
	Request acp.PermissionRequest
}

// EventPermissionDone tells the host to dismiss a resolved request.
type EventPermissionDone struct{ ID PermissionID }

// EventFileWritten reports a successful write to a buffer or file.
type EventFileWritten struct {
	Chat ChatID
	Path string
}

// EventAgentExited reports an unexpected process exit.
type EventAgentExited struct {
	AgentID string
	Err     error
}

func (EventUpdate) agentEvent()         {}
func (EventPermission) agentEvent()     {}
func (EventPermissionDone) agentEvent() {}
func (EventFileWritten) agentEvent()    {}
func (EventAgentExited) agentEvent()    {}

var (
	// ErrChatNotFound indicates the local chat ID is unknown or closed.
	ErrChatNotFound = errors.New("agents: chat not found")
	// ErrChatDisconnected indicates the chat's original connection has ended.
	ErrChatDisconnected = errors.New("agents: chat disconnected")
)

// Service manages ACP processes and direct provider chats. It is safe for concurrent use.
type Service struct {
	opts ServiceOptions

	mu          sync.Mutex
	closed      bool
	connections map[string]*serviceConn
	chats       map[ChatID]*serviceChat
	permissions map[PermissionID]*servicePermission
	ideMCP      *idemcp.Server
	workers     sync.WaitGroup
	callbacks   sync.WaitGroup
	text        textSlot
}

type serviceChat struct {
	id            ChatID
	sessionID     string
	conn          *serviceConn
	provider      *providerChat // Mutually exclusive with conn.
	ctx           context.Context
	cancel        context.CancelFunc
	setOption     chan struct{}
	ideMCPSession idemcp.SessionHandle
	ideMCPEnabled bool

	// Options, toolMeta, and readiness are guarded by Service.mu.
	ready    bool
	toolMeta map[string]toolCallMeta
	sessionOptions
}

// NewService prepares a service. Agents are started on first use.
func NewService(opts ServiceOptions) *Service {
	s := &Service{
		opts: opts, connections: make(map[string]*serviceConn), chats: make(map[ChatID]*serviceChat),
		permissions: make(map[PermissionID]*servicePermission),
	}
	s.initTextSlot()
	return s
}

// Open creates a conversation in ws. Initial updates may arrive before this
// returns; the host can buffer them by ChatID until it receives ChatInfo.
func (s *Service) Open(ctx context.Context, agent Agent, ws Workspace) (ChatInfo, error) {
	if agent.ProviderID != "" {
		return s.openProvider(ctx, agent, ws)
	}
	c, err := s.connection(ctx, agent, ws)
	if err != nil {
		return ChatInfo{}, err
	}
	return c.open(ctx, ws)
}

// Resume restores a conversation. Replayed updates may arrive before this
// returns; the host can buffer them by ChatID until it receives ChatInfo.
func (s *Service) Resume(ctx context.Context, agent Agent, ws Workspace, sessionID string) (ChatInfo, error) {
	c, err := s.connection(ctx, agent, ws)
	if err != nil {
		return ChatInfo{}, err
	}
	if !c.conn.Agent().AgentCapabilities.LoadSession {
		return ChatInfo{}, acp.ErrNotSupported
	}
	if sessionID == "" {
		return ChatInfo{}, errors.New("agents: cannot resume without a session ID")
	}
	chatID := ChatID(rand.Text())
	mcpServers, sysPrompt, mcpHandle := s.prepareIDEMCP(c.conn, chatID)
	chat, err := c.registerChatWithID(chatID, sessionID, mcpHandle)
	if err != nil {
		mcpHandle.Close()
		return ChatInfo{}, err
	}
	state, err := c.conn.LoadSession(ctx, acp.LoadSessionRequest{
		SessionID:             sessionID,
		CWD:                   c.root,
		AdditionalDirectories: slices.Clone(ws.Extra),
		MCPServers:            mcpServers,
		SystemPrompt:          sysPrompt,
	})
	if err != nil {
		s.CloseChat(chat.id)
		return ChatInfo{}, c.sessionError(err)
	}
	info, err := s.finishChat(chat, state)
	if err == nil {
		c.SessionUpdate(acp.SessionNotification{SessionID: sessionID, Update: replayFinished{}})
	}
	return info, err
}

// Sessions lists all pages of conversations the agent knows for ws.
func (s *Service) Sessions(ctx context.Context, agent Agent, ws Workspace) ([]acp.SessionSummary, error) {
	c, err := s.connection(ctx, agent, ws)
	if err != nil {
		return nil, err
	}
	req := acp.ListSessionsRequest{CWD: c.root}
	var sessions []acp.SessionSummary
	seen := make(map[string]bool)
	for {
		page, err := c.conn.ListSessions(ctx, req)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, page.Sessions...)
		if page.NextCursor == "" {
			return s.visibleSessions(ctx, agent.ID, c.root, sessions)
		}
		if seen[page.NextCursor] {
			return nil, fmt.Errorf("agents: session list repeated cursor %q", page.NextCursor)
		}
		seen[page.NextCursor] = true
		req.Cursor = page.NextCursor
	}
}

// Prompt sends blocks to a conversation and waits for the turn to finish.
func (s *Service) Prompt(ctx context.Context, id ChatID, blocks []acp.ContentBlock) (acp.StopReason, error) {
	chat, err := s.liveChat(id)
	if err != nil {
		return "", err
	}
	if chat.provider != nil {
		return chat.provider.prompt(ctx, blocks)
	}
	ctx, end := chat.requestContext(ctx)
	defer end()
	return chat.conn.conn.Prompt(ctx, chat.sessionID, blocks)
}

// Cancel asks the agent to stop the current turn and cancels pending permissions.
func (s *Service) Cancel(id ChatID) error {
	chat, err := s.liveChat(id)
	if err != nil {
		return err
	}
	if chat.provider != nil {
		s.mu.Lock()
		chat.provider.cancelLocked()
		s.mu.Unlock()
		return nil
	}
	return chat.conn.conn.Cancel(chat.sessionID)
}

// CloseChat discards a local conversation and cancels its pending callbacks.
func (s *Service) CloseChat(id ChatID) {
	s.mu.Lock()
	var mcpHandle idemcp.SessionHandle
	if chat := s.chats[id]; chat != nil {
		delete(s.chats, id)
		if chat.provider != nil {
			chat.provider.closeLocked()
		} else {
			delete(chat.conn.routes, chat.sessionID)
		}
		mcpHandle = chat.ideMCPSession
		chat.ideMCPSession = idemcp.SessionHandle{}
		chat.cancel()
	}
	s.mu.Unlock()
	mcpHandle.Close()
}

// ResetAgent stops the agent's process so the next Open or Resume starts a
// fresh one, e.g. after the user signed in from a terminal. Chats on the old
// process become disconnected. The matching background process is reaped before return.
func (s *Service) ResetAgent(agentID string) {
	s.mu.Lock()
	if c := s.connections[agentID]; c != nil {
		c.cancel()
	}
	p := s.text.process
	if p != nil && p.agentID == agentID {
		p.cancel()
		s.mu.Unlock()
		<-p.done
		return
	}
	s.mu.Unlock()
}

// Shutdown cancels startup and shuts down and reaps every agent process.
func (s *Service) Shutdown() {
	s.mu.Lock()
	s.closed = true
	for _, c := range s.connections {
		c.cancel()
	}
	clear(s.connections)
	for _, chat := range s.chats {
		if chat.provider != nil {
			chat.cancel()
			chat.provider.closeLocked()
		}
	}
	clear(s.chats)
	ideMCP := s.ideMCP
	s.ideMCP = nil
	p := s.text.process
	if p != nil {
		p.cancel()
	}
	s.mu.Unlock()
	if ideMCP != nil {
		_ = ideMCP.Close()
	}
	if s.text.stopProxy != nil {
		s.text.stopProxy()
	}
	if p != nil {
		<-p.done
	}
	s.workers.Wait()
	s.callbacks.Wait()
}

func (s *Service) isRemote() bool {
	return s.opts.RemoteStarter != nil || s.opts.RemoteFS != nil || s.opts.RemoteStyle.IsPOSIX()
}

func (s *Service) pathStyle() fsutil.PathStyle {
	if s.opts.RemoteStyle.IsPOSIX() {
		return s.opts.RemoteStyle
	}
	if s.isRemote() {
		return fsutil.POSIXStyle()
	}
	return fsutil.LocalStyle()
}

// sessionsIn keeps the sessions of root. Some agents ignore the cwd filter of
// session/list and return every project's sessions; a session without a
// cwd is kept.
func sessionsIn(root string, sessions []acp.SessionSummary) []acp.SessionSummary {
	return sessionsInWithStyle(fsutil.LocalStyle(), root, sessions)
}

func sessionsInWithStyle(style fsutil.PathStyle, root string, sessions []acp.SessionSummary) []acp.SessionSummary {
	if !style.IsPOSIX() {
		return slices.DeleteFunc(slices.Clone(sessions), func(s acp.SessionSummary) bool {
			return s.CWD != "" && !fsutil.EqualPath(filepath.Clean(s.CWD), filepath.Clean(root))
		})
	}
	cleanRoot := style.Clean(root)
	return slices.DeleteFunc(slices.Clone(sessions), func(s acp.SessionSummary) bool {
		return s.CWD != "" && !style.Equal(style.Clean(s.CWD), cleanRoot)
	})
}

func (s *Service) liveChat(id ChatID) (*serviceChat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	chat, err := s.chatLocked(id)
	if err == nil && !chat.ready {
		return nil, fmt.Errorf("agents: chat %q is still loading", id)
	}
	return chat, err
}

func (s *Service) chatLocked(id ChatID) (*serviceChat, error) {
	if s.closed {
		return nil, acp.ErrClosed
	}
	chat := s.chats[id]
	if chat == nil {
		return nil, fmt.Errorf("%w: %q", ErrChatNotFound, id)
	}
	if chat.provider == nil && !chat.conn.available() {
		return nil, fmt.Errorf("%w: %q", ErrChatDisconnected, id)
	}
	return chat, nil
}

func (chat *serviceChat) requestContext(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(chat.ctx, cancel)
	if chat.ctx.Err() != nil {
		cancel()
	}
	return ctx, func() {
		stop()
		cancel()
	}
}

func (s *Service) emit(ev Event) {
	if s.opts.Host != nil {
		s.opts.Host.Event(ev)
	}
}
