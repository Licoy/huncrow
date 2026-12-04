package remotessh

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

const portForwardDialRPCTimeout = 10 * time.Second

// PortForwardInfo describes an active local-to-remote TCP port forward.
// It is a plain value type; mutate on a single goroutine.
type PortForwardInfo struct {
	ID         string
	LocalAddr  string
	LocalPort  int
	RemoteHost string
	RemotePort int
}

// PortForwardManager manages local TCP listeners that forward each accepted
// connection over a dedicated multiplexed stream to huncrow-remote.
// Active listeners survive Session.Reconnect (newly accepted local connections
// dial through the reattached Mux).
// PortForwardManager is safe for concurrent use.
type PortForwardManager struct {
	session *Session

	mu       sync.Mutex
	forwards map[string]*portForwardListener
	closed   bool
}

func newPortForwardManager(s *Session) *PortForwardManager {
	return &PortForwardManager{
		session:  s,
		forwards: make(map[string]*portForwardListener),
	}
}

// PortForwards returns the Session's PortForwardManager.
func (s *Session) PortForwards() *PortForwardManager {
	return s.portForwards
}

// Forward binds a local TCP listener on localAddr (defaulting to "127.0.0.1:0"
// when empty, or "127.0.0.1:<port>" when given ":<port>" or "<port>") and
// forwards each accepted connection to remoteHost:remotePort via portForward/dial.
func (m *PortForwardManager) Forward(ctx context.Context, localAddr, remoteHost string, remotePort int) (PortForwardInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return PortForwardInfo{}, err
	}
	if remotePort < 1 || remotePort > 65535 {
		return PortForwardInfo{}, fmt.Errorf("%w: remote port %d out of range", ErrInvalidConfig, remotePort)
	}
	remoteHost = strings.TrimSpace(remoteHost)
	if remoteHost == "" {
		remoteHost = "127.0.0.1"
	}
	bindAddr, err := normalizeLocalForwardAddr(localAddr)
	if err != nil {
		return PortForwardInfo{}, err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return PortForwardInfo{}, ErrSessionClosed
	}
	m.mu.Unlock()

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", bindAddr)
	if err != nil {
		return PortForwardInfo{}, fmt.Errorf("remotessh: listen local forward %s: %w", bindAddr, err)
	}

	tcpAddr, _ := ln.Addr().(*net.TCPAddr)
	localPort := 0
	if tcpAddr != nil {
		localPort = tcpAddr.Port
	}
	id := "pf-" + strconv.FormatUint(m.session.seq.Add(1), 10)
	info := PortForwardInfo{
		ID:         id,
		LocalAddr:  ln.Addr().String(),
		LocalPort:  localPort,
		RemoteHost: remoteHost,
		RemotePort: remotePort,
	}

	entry := &portForwardListener{
		manager: m,
		info:    info,
		ln:      ln,
		conns:   make(map[net.Conn]struct{}),
		streams: make(map[*remoteproto.Stream]struct{}),
		stopCh:  make(chan struct{}),
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = ln.Close()
		return PortForwardInfo{}, ErrSessionClosed
	}
	m.forwards[id] = entry
	m.mu.Unlock()

	entry.wg.Add(1)
	go entry.acceptLoop()
	return info, nil
}

// Close stops the port forward identified by id, closing its listener and any
// active forwarded connections.
func (m *PortForwardManager) Close(id string) error {
	m.mu.Lock()
	entry := m.forwards[id]
	delete(m.forwards, id)
	m.mu.Unlock()
	if entry == nil {
		return nil
	}
	return entry.close()
}

// List returns a snapshot of all currently active port forwards sorted by ID.
func (m *PortForwardManager) List() []PortForwardInfo {
	m.mu.Lock()
	out := make([]PortForwardInfo, 0, len(m.forwards))
	for _, entry := range m.forwards {
		out = append(out, entry.info)
	}
	m.mu.Unlock()
	slices.SortFunc(out, func(a, b PortForwardInfo) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// ListRemoteListening queries listening TCP ports on the remote host via
// portForward/listListening.
func (m *PortForwardManager) ListRemoteListening(ctx context.Context) ([]remoteproto.ListeningPortDTO, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res remoteproto.PortForwardListListeningResult
	if err := m.session.Call(ctx, remoteproto.MethodPortForwardListListening, remoteproto.PortForwardListListeningParams{}, &res); err != nil {
		return nil, err
	}
	return res.Ports, nil
}

// CloseAll closes every active port forward listener and waits for active
// tunnel goroutines to exit. CloseAll is idempotent.
func (m *PortForwardManager) CloseAll() error {
	m.mu.Lock()
	m.closed = true
	entries := make([]*portForwardListener, 0, len(m.forwards))
	for id, entry := range m.forwards {
		entries = append(entries, entry)
		delete(m.forwards, id)
	}
	m.mu.Unlock()

	var errs []error
	for _, entry := range entries {
		if err := entry.close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

type portForwardListener struct {
	manager *PortForwardManager
	info    PortForwardInfo
	ln      net.Listener

	mu        sync.Mutex
	closed    bool
	conns     map[net.Conn]struct{}
	streams   map[*remoteproto.Stream]struct{}
	stopCh    chan struct{}
	closeOnce sync.Once
	closeErr  error
	wg        sync.WaitGroup
}

func (l *portForwardListener) acceptLoop() {
	defer l.wg.Done()
	for {
		conn, err := l.ln.Accept()
		if err != nil {
			return
		}
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			_ = conn.Close()
			return
		}
		l.conns[conn] = struct{}{}
		l.wg.Add(1)
		l.mu.Unlock()

		go l.handleConn(conn)
	}
}

func (l *portForwardListener) handleConn(conn net.Conn) {
	defer l.wg.Done()
	defer func() {
		l.mu.Lock()
		delete(l.conns, conn)
		l.mu.Unlock()
		_ = conn.Close()
	}()

	dialCtx, cancel := context.WithTimeout(context.Background(), portForwardDialRPCTimeout)
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-l.stopCh:
			cancel()
		case <-l.manager.session.Done():
			cancel()
		case <-stopWatch:
		}
	}()

	stream, err := l.manager.session.OpenStream(dialCtx)
	if err != nil {
		close(stopWatch)
		cancel()
		return
	}

	var res remoteproto.PortForwardDialResult
	err = l.manager.session.Call(dialCtx, remoteproto.MethodPortForwardDial, remoteproto.PortForwardDialParams{
		Host:     l.info.RemoteHost,
		Port:     uint16(l.info.RemotePort),
		StreamID: stream.ID(),
	}, &res)
	close(stopWatch)
	cancel()
	if err != nil {
		_ = stream.Close()
		return
	}

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = stream.Close()
		return
	}
	l.streams[stream] = struct{}{}
	l.mu.Unlock()

	defer func() {
		l.mu.Lock()
		delete(l.streams, stream)
		l.mu.Unlock()
		_ = stream.Close()
	}()

	// Pipe bidirectionally with proper half-close in both directions.
	var pipeWG sync.WaitGroup
	pipeWG.Add(2)
	go func() {
		defer pipeWG.Done()
		_, _ = io.Copy(stream, conn)
		_ = stream.CloseWrite()
	}()
	go func() {
		defer pipeWG.Done()
		_, _ = io.Copy(conn, stream)
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	pipeWG.Wait()
}

func (l *portForwardListener) close() error {
	l.closeOnce.Do(func() {
		l.mu.Lock()
		l.closed = true
		close(l.stopCh)
		conns := make([]net.Conn, 0, len(l.conns))
		for c := range l.conns {
			conns = append(conns, c)
		}
		streams := make([]*remoteproto.Stream, 0, len(l.streams))
		for st := range l.streams {
			streams = append(streams, st)
		}
		l.mu.Unlock()

		err := l.ln.Close()
		if errors.Is(err, net.ErrClosed) {
			err = nil
		}
		for _, c := range conns {
			_ = c.Close()
		}
		for _, st := range streams {
			_ = st.Close()
		}
		l.wg.Wait()
		l.closeErr = err
	})
	return l.closeErr
}

func normalizeLocalForwardAddr(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "127.0.0.1:0", nil
	}
	if strings.HasPrefix(trimmed, ":") {
		portStr := trimmed[1:]
		if portStr == "0" {
			return "127.0.0.1:0", nil
		}
		if _, err := parsePort(portStr); err != nil {
			return "", fmt.Errorf("%w: invalid local port %q", ErrInvalidConfig, raw)
		}
		return "127.0.0.1:" + portStr, nil
	}
	if !strings.Contains(trimmed, ":") {
		if trimmed == "0" {
			return "127.0.0.1:0", nil
		}
		if _, err := parsePort(trimmed); err != nil {
			return "", fmt.Errorf("%w: invalid local address %q", ErrInvalidConfig, raw)
		}
		return "127.0.0.1:" + trimmed, nil
	}
	host, portStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: invalid local address %q: %v", ErrInvalidConfig, raw, err)
	}
	if portStr != "0" {
		if _, err := parsePort(portStr); err != nil {
			return "", fmt.Errorf("%w: invalid local port %q", ErrInvalidConfig, portStr)
		}
	}
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, portStr), nil
}
