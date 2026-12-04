package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const defaultIdleTimeout = 30 * time.Minute
const zeroIdleStartupGrace = 30 * time.Second

var errDaemonAlreadyRunning = errors.New("huncrow-remote: daemon already running on socket")

type daemonConfig struct {
	SocketPath  string
	TokenFile   string
	IdleTimeout time.Duration
	OnReady     func() // Optional test hook invoked once listener is bound.
}

func runDaemon(ctx context.Context, cfg daemonConfig) error {
	if strings.TrimSpace(cfg.SocketPath) == "" {
		return errors.New("huncrow-remote daemon: --socket is required")
	}
	if cfg.IdleTimeout < 0 {
		return errors.New("huncrow-remote daemon: --idle-timeout must be >= 0")
	}
	tokenFile := cfg.TokenFile
	if tokenFile == "" {
		tokenFile = cfg.SocketPath + ".token"
	}

	if err := ensurePrivateDir(filepath.Dir(cfg.SocketPath)); err != nil {
		return fmt.Errorf("prepare socket dir: %w", err)
	}
	if err := ensurePrivateDir(filepath.Dir(tokenFile)); err != nil {
		return fmt.Errorf("prepare token dir: %w", err)
	}

	token, err := loadOrCreateToken(tokenFile)
	if err != nil {
		return fmt.Errorf("load token: %w", err)
	}

	if conn, dialErr := net.DialTimeout("unix", cfg.SocketPath, 300*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		return errDaemonAlreadyRunning
	}
	if _, statErr := os.Lstat(cfg.SocketPath); statErr == nil {
		if rmErr := os.Remove(cfg.SocketPath); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			return fmt.Errorf("remove stale socket: %w", rmErr)
		}
	}

	ln, err := net.Listen("unix", cfg.SocketPath)
	if err != nil {
		return fmt.Errorf("listen unix %s: %w", cfg.SocketPath, err)
	}
	if err := os.Chmod(cfg.SocketPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(cfg.SocketPath)
		return fmt.Errorf("chmod socket: %w", err)
	}
	defer func() {
		_ = os.Remove(cfg.SocketPath)
	}()

	daemonCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	srv := newServer(serverOptions{
		Token:      token,
		Version:    Version,
		SingleUse:  false,
		OnShutdown: cancel,
	})
	defer func() { _ = srv.Close() }()

	if cfg.OnReady != nil {
		cfg.OnReady()
	}

	// Idle timer management.
	var (
		idleMu        sync.Mutex
		activeClients int
		hadClient     bool
		idleTimer     *time.Timer
	)
	stopIdleTimerLocked := func() {
		if idleTimer != nil {
			idleTimer.Stop()
			idleTimer = nil
		}
	}
	armIdleTimerLocked := func(d time.Duration) {
		stopIdleTimerLocked()
		idleTimer = time.AfterFunc(d, func() {
			idleMu.Lock()
			empty := activeClients == 0
			idleMu.Unlock()
			if empty {
				cancel()
			}
		})
	}

	idleMu.Lock()
	if cfg.IdleTimeout > 0 {
		armIdleTimerLocked(cfg.IdleTimeout)
	} else {
		armIdleTimerLocked(zeroIdleStartupGrace)
	}
	idleMu.Unlock()
	defer func() {
		idleMu.Lock()
		stopIdleTimerLocked()
		idleMu.Unlock()
	}()

	// Close listener when daemonCtx is canceled so Accept unblocks immediately.
	go func() {
		<-daemonCtx.Done()
		_ = ln.Close()
	}()

	var wg sync.WaitGroup
	for {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			if daemonCtx.Err() != nil || errors.Is(acceptErr, net.ErrClosed) {
				break
			}
			log.Printf("huncrow-remote daemon: accept error: %v", acceptErr)
			continue
		}

		idleMu.Lock()
		activeClients++
		hadClient = true
		stopIdleTimerLocked()
		idleMu.Unlock()

		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			defer c.Close()
			_ = srv.ServeConn(daemonCtx, c)

			idleMu.Lock()
			activeClients--
			empty := activeClients == 0
			seen := hadClient
			if empty && daemonCtx.Err() == nil {
				if cfg.IdleTimeout == 0 && seen {
					idleMu.Unlock()
					cancel()
					return
				}
				if cfg.IdleTimeout > 0 {
					armIdleTimerLocked(cfg.IdleTimeout)
				}
			}
			idleMu.Unlock()
		}(conn)
	}

	wg.Wait()
	return nil
}

func ensurePrivateDir(dir string) error {
	if dir == "" || dir == "." {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%s is not a real directory", dir)
	}
	return os.Chmod(dir, 0o700)
}

func loadOrCreateToken(tokenFile string) (string, error) {
	if data, err := os.ReadFile(tokenFile); err == nil {
		tok := strings.TrimSpace(string(data))
		if tok != "" {
			return tok, nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}

	tok := randomHex(32) // 256-bit hex token
	f, err := os.OpenFile(tokenFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			data, readErr := os.ReadFile(tokenFile)
			if readErr != nil {
				return "", readErr
			}
			existing := strings.TrimSpace(string(data))
			if existing == "" {
				return "", errors.New("token file exists but is empty")
			}
			return existing, nil
		}
		return "", err
	}
	if _, err := f.WriteString(tok + "\n"); err != nil {
		_ = f.Close()
		_ = os.Remove(tokenFile)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tokenFile)
		return "", err
	}
	return tok, nil
}
