//go:build windows

package remotessh

import (
	"context"
	"errors"
	"fmt"
	"net"
)

func listenAskPass() (net.Listener, string, func() error, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", nil, fmt.Errorf("remotessh: listen askpass loopback tcp: %w", err)
	}
	return ln, ln.Addr().String(), nil, nil
}

func dialAskPass(ctx context.Context, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("remotessh: invalid askpass address: %w", err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, errors.New("remotessh: askpass address must be loopback")
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", addr)
}
