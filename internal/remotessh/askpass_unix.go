//go:build unix

package remotessh

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
)

const maxUnixSocketPathLen = 95

func listenAskPass() (net.Listener, string, func() error, error) {
	dir, err := os.MkdirTemp("", "hc-ap-*")
	if err != nil {
		return nil, "", nil, fmt.Errorf("remotessh: create askpass socket dir: %w", err)
	}
	sockPath := filepath.Join(dir, "s.sock")
	if len(sockPath) > maxUnixSocketPathLen {
		_ = os.RemoveAll(dir)
		dir, err = os.MkdirTemp("/tmp", "hc-ap-*")
		if err != nil {
			return nil, "", nil, fmt.Errorf("remotessh: create short askpass socket dir: %w", err)
		}
		sockPath = filepath.Join(dir, "s.sock")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, "", nil, fmt.Errorf("remotessh: chmod askpass socket dir: %w", err)
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, "", nil, fmt.Errorf("remotessh: listen askpass unix socket: %w", err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.RemoveAll(dir)
		return nil, "", nil, fmt.Errorf("remotessh: chmod askpass unix socket: %w", err)
	}
	cleanup := func() error {
		return os.RemoveAll(dir)
	}
	return ln, sockPath, cleanup, nil
}

func dialAskPass(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", addr)
}
