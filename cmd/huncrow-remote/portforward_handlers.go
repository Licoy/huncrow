package main

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

const portForwardDialTimeout = 10 * time.Second

type portForwardTunnel struct {
	id        string
	conn      net.Conn
	stream    *remoteproto.Stream
	closeOnce sync.Once
	done      chan struct{}
}

func (t *portForwardTunnel) close() {
	if t == nil {
		return
	}
	t.closeOnce.Do(func() {
		_ = t.conn.Close()
		_ = t.stream.Close()
	})
}

func (cs *clientSession) handlePortForwardDial(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.PortForwardDialParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode portForward/dial: %v", err)
	}
	return cs.dialPortForward(ctx, p.Host, p.Port, p.StreamID)
}

func (cs *clientSession) handlePortForwardOpenLegacy(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.PortForwardOpenParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode port/forwardOpen: %v", err)
	}
	res, err := cs.dialPortForward(ctx, p.RemoteHost, p.RemotePort, p.StreamID)
	if err != nil {
		return nil, err
	}
	return remoteproto.PortForwardOpenResult{ForwardID: res.ForwardID}, nil
}

func (cs *clientSession) dialPortForward(ctx context.Context, host string, port uint16, streamID uint32) (remoteproto.PortForwardDialResult, error) {
	if port == 0 {
		return remoteproto.PortForwardDialResult{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "port must be greater than zero")
	}
	host = strings.TrimSpace(host)
	if host == "" {
		host = "127.0.0.1"
	}

	stream, err := cs.takeStream(ctx, streamID)
	if err != nil {
		return remoteproto.PortForwardDialResult{}, err
	}

	addr := net.JoinHostPort(host, strconv.Itoa(int(port)))
	dialer := net.Dialer{Timeout: portForwardDialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		_ = stream.Close()
		return remoteproto.PortForwardDialResult{}, remoteproto.NewRPCErrorf(remoteproto.CodeUnavailable, "dial %s: %v", addr, err)
	}

	forwardID := cs.server.nextID("pf")
	tunnel := &portForwardTunnel{
		id:     forwardID,
		conn:   conn,
		stream: stream,
		done:   make(chan struct{}),
	}

	cs.stateMu.Lock()
	if cs.forwards == nil {
		cs.stateMu.Unlock()
		tunnel.close()
		return remoteproto.PortForwardDialResult{}, remoteproto.NewRPCError(remoteproto.CodeUnavailable, "session closed")
	}
	cs.forwards[forwardID] = tunnel
	cs.stateMu.Unlock()

	go func() {
		defer close(tunnel.done)
		defer func() {
			tunnel.close()
			cs.stateMu.Lock()
			delete(cs.forwards, forwardID)
			cs.stateMu.Unlock()
		}()

		var wg sync.WaitGroup
		wg.Add(2)

		// Client stream -> remote TCP target.
		go func() {
			defer wg.Done()
			_, _ = io.Copy(conn, stream)
			if tc, ok := conn.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
		}()

		// Remote TCP target -> client stream.
		go func() {
			defer wg.Done()
			_, _ = io.Copy(stream, conn)
			_ = stream.CloseWrite()
		}()

		wg.Wait()
	}()

	return remoteproto.PortForwardDialResult{
		ForwardID:  forwardID,
		RemoteAddr: conn.RemoteAddr().String(),
	}, nil
}

func (cs *clientSession) handlePortForwardClose(_ context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.PortForwardCloseParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode port/forwardClose: %v", err)
	}
	if p.ForwardID == "" {
		return struct{}{}, nil
	}
	cs.stateMu.Lock()
	t := cs.forwards[p.ForwardID]
	delete(cs.forwards, p.ForwardID)
	cs.stateMu.Unlock()
	if t != nil {
		t.close()
	}
	return struct{}{}, nil
}

func (cs *clientSession) handlePortForwardListListening(_ context.Context, _ json.RawMessage) (any, error) {
	ports, err := listListeningPorts()
	if err != nil {
		return nil, mapFSError(err)
	}
	if ports == nil {
		ports = []remoteproto.ListeningPortDTO{}
	}
	return remoteproto.PortForwardListListeningResult{Ports: ports}, nil
}

// parseProcNetTCP parses Linux /proc/net/tcp (ipv6=false) or /proc/net/tcp6
// (ipv6=true) contents and extracts all sockets in TCP_LISTEN (0A) state.
func parseProcNetTCP(data []byte, ipv6 bool) []remoteproto.ListeningPortDTO {
	protocol := "tcp"
	if ipv6 {
		protocol = "tcp6"
	}
	var out []remoteproto.ListeningPortDTO
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if i == 0 {
			// Skip column header line.
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		// Column 3 is socket state; 0A == TCP_LISTEN.
		if !strings.EqualFold(fields[3], "0A") {
			continue
		}
		hexIP, hexPort, ok := strings.Cut(fields[1], ":")
		if !ok {
			continue
		}
		portVal, err := strconv.ParseUint(hexPort, 16, 16)
		if err != nil || portVal == 0 {
			continue
		}
		host, ok := decodeProcNetHexIP(hexIP, ipv6)
		if !ok {
			continue
		}
		out = append(out, remoteproto.ListeningPortDTO{
			Host:     host,
			Port:     uint16(portVal),
			Protocol: protocol,
		})
	}
	return deduplicateListeningPorts(out)
}

func decodeProcNetHexIP(hexIP string, ipv6 bool) (string, bool) {
	if !ipv6 {
		if len(hexIP) != 8 {
			return "", false
		}
		v, err := strconv.ParseUint(hexIP, 16, 32)
		if err != nil {
			return "", false
		}
		addr := netip.AddrFrom4([4]byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)})
		return addr.String(), true
	}
	if len(hexIP) != 32 {
		return "", false
	}
	var b [16]byte
	for w := 0; w < 4; w++ {
		v, err := strconv.ParseUint(hexIP[w*8:(w+1)*8], 16, 32)
		if err != nil {
			return "", false
		}
		b[w*4] = byte(v)
		b[w*4+1] = byte(v >> 8)
		b[w*4+2] = byte(v >> 16)
		b[w*4+3] = byte(v >> 24)
	}
	addr := netip.AddrFrom16(b).Unmap()
	return addr.String(), true
}

func deduplicateListeningPorts(in []remoteproto.ListeningPortDTO) []remoteproto.ListeningPortDTO {
	if len(in) == 0 {
		return nil
	}
	slices.SortFunc(in, func(a, b remoteproto.ListeningPortDTO) int {
		if c := cmp.Compare(a.Port, b.Port); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Host, b.Host); c != 0 {
			return c
		}
		return cmp.Compare(a.Protocol, b.Protocol)
	})
	return slices.Compact(in)
}
