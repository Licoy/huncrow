package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type proxyConfig struct {
	SocketPath   string
	TokenFile    string
	IdleTimeout  time.Duration
	DaemonBinary string   // Optional override (defaults to os.Executable()).
	DaemonArgs   []string // Optional prefix args (used in tests).
}

func runProxy(ctx context.Context, cfg proxyConfig, stdin io.Reader, stdout io.Writer) error {
	if strings.TrimSpace(cfg.SocketPath) == "" {
		return errors.New("huncrow-remote proxy: --socket is required")
	}
	tokenFile := cfg.TokenFile
	if tokenFile == "" {
		tokenFile = cfg.SocketPath + ".token"
	}

	conn, err := connectOrStartDaemon(ctx, cfg, tokenFile)
	if err != nil {
		return err
	}
	defer conn.Close()

	return bridgeProxyConn(ctx, conn, stdin, stdout)
}

func connectOrStartDaemon(ctx context.Context, cfg proxyConfig, tokenFile string) (net.Conn, error) {
	if conn, err := dialUnixSocket(ctx, cfg.SocketPath, 300*time.Millisecond); err == nil {
		return conn, nil
	}

	if err := ensurePrivateDir(filepath.Dir(cfg.SocketPath)); err != nil {
		return nil, fmt.Errorf("prepare socket dir: %w", err)
	}
	if err := ensurePrivateDir(filepath.Dir(tokenFile)); err != nil {
		return nil, fmt.Errorf("prepare token dir: %w", err)
	}

	lockPath := cfg.SocketPath + ".lock"
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open daemon lock: %w", err)
	}
	defer lockFile.Close()

	unlock, err := flockExclusive(lockFile)
	if err != nil {
		return nil, fmt.Errorf("lock daemon startup: %w", err)
	}
	defer func() { _ = unlock() }()

	// Re-check after acquiring startup lock in case a sibling proxy just started it.
	if conn, err := dialUnixSocket(ctx, cfg.SocketPath, 300*time.Millisecond); err == nil {
		return conn, nil
	}

	if _, err := loadOrCreateToken(tokenFile); err != nil {
		return nil, fmt.Errorf("ensure token file: %w", err)
	}

	if err := spawnDaemonProcess(cfg, tokenFile); err != nil {
		return nil, fmt.Errorf("start daemon: %w", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	backoff := 20 * time.Millisecond
	for {
		if conn, err := dialUnixSocket(ctx, cfg.SocketPath, 250*time.Millisecond); err == nil {
			return conn, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timed out waiting for daemon socket %s", cfg.SocketPath)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		if backoff < 100*time.Millisecond {
			backoff += 20 * time.Millisecond
		}
	}
}

func spawnDaemonProcess(cfg proxyConfig, tokenFile string) error {
	bin := cfg.DaemonBinary
	if bin == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		bin = exe
	}

	args := append([]string{}, cfg.DaemonArgs...)
	args = append(args,
		"daemon",
		"--socket", cfg.SocketPath,
		"--token-file", tokenFile,
		"--idle-timeout", cfg.IdleTimeout.String(),
	)

	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer devNull.Close()

	logFile, err := os.OpenFile(cfg.SocketPath+".log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		logFile = devNull
	} else {
		defer logFile.Close()
	}

	cmd := exec.Command(bin, args...)
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = logFile
	cmd.SysProcAttr = detachSysProcAttr()
	if err := cmd.Start(); err != nil {
		return err
	}
	// Release the detached daemon process handle; daemon runs independently.
	return cmd.Process.Release()
}

func dialUnixSocket(ctx context.Context, socketPath string, timeout time.Duration) (net.Conn, error) {
	dialer := net.Dialer{Timeout: timeout}
	return dialer.DialContext(ctx, "unix", socketPath)
}

func bridgeProxyConn(ctx context.Context, conn net.Conn, stdin io.Reader, stdout io.Writer) error {
	done := make(chan struct{})
	defer close(done)

	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	inDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(conn, stdin)
		if uc, ok := conn.(*net.UnixConn); ok {
			_ = uc.CloseWrite()
		}
		inDone <- err
	}()

	outDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(stdout, conn)
		outDone <- err
	}()

	select {
	case err := <-outDone:
		_ = conn.Close()
		return err
	case <-inDone:
		// Wait briefly for daemon to flush remaining frames and close cleanly.
		select {
		case err := <-outDone:
			return err
		case <-time.After(2 * time.Second):
			_ = conn.Close()
			return <-outDone
		}
	case <-ctx.Done():
		_ = conn.Close()
		return ctx.Err()
	}
}
