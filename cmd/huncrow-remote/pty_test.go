//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

func TestRemotePTYSpawnEchoResizeExit(t *testing.T) {
	cConn, sConn := net.Pipe()
	cMux := remoteproto.NewMux(cConn, false)
	sMux := remoteproto.NewMux(sConn, true)
	defer cMux.Close()
	defer sMux.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	clientStream, err := cMux.OpenStream(ctx)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	serverStream, err := sMux.AcceptStream(ctx)
	if err != nil {
		t.Fatalf("AcceptStream: %v", err)
	}

	dir := t.TempDir()
	proc, err := startRemotePTY(ptyStartOptions{
		ID:         "pty-test-1",
		ShellPath:  "/bin/sh",
		Dir:        dir,
		Env:        append(os.Environ(), "TERM=xterm-256color", "PS1="),
		Cols:       80,
		Rows:       24,
		CellWidth:  8,
		CellHeight: 16,
	})
	if err != nil {
		t.Fatalf("startRemotePTY: %v", err)
	}
	defer proc.Close()

	exitCh := make(chan remoteproto.PTYExitNotification, 1)
	proc.Attach(serverStream, func(info remoteproto.PTYExitNotification) {
		exitCh <- info
	})

	var output bytes.Buffer
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 4096)
		for {
			n, err := clientStream.Read(buf)
			if n > 0 {
				output.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	// Resize PTY live before checking stty size inside shell.
	if err := proc.Resize(103, 37, 9, 18); err != nil {
		t.Fatalf("Resize: %v", err)
	}

	cmds := "echo HUNCROW_PTY_OK\nstty size\nexit 7\n"
	if _, err := clientStream.Write([]byte(cmds)); err != nil {
		t.Fatalf("write to PTY stream: %v", err)
	}

	select {
	case info := <-exitCh:
		if info.ExitCode != 7 {
			t.Fatalf("ExitCode = %d, want 7 (info=%+v)", info.ExitCode, info)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for PTY exit; output so far:\n%s", output.String())
	}

	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("PTY client stream reader did not finish after exit")
	}

	outStr := output.String()
	if !strings.Contains(outStr, "HUNCROW_PTY_OK") {
		t.Fatalf("PTY output missing echo marker:\n%s", outStr)
	}
	if !strings.Contains(outStr, "37 103") {
		t.Fatalf("PTY output missing resized stty dimensions '37 103':\n%s", outStr)
	}
}

func TestRemotePTYCloseKillsRunningChild(t *testing.T) {
	proc, err := startRemotePTY(ptyStartOptions{
		ID:        "pty-kill-1",
		ShellPath: "/bin/sh",
		Args:      []string{"-c", "sleep 60"},
		Dir:       t.TempDir(),
		Env:       os.Environ(),
		Cols:      80,
		Rows:      24,
	})
	if err != nil {
		t.Fatalf("startRemotePTY: %v", err)
	}

	start := time.Now()
	if err := proc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("Close took too long (%v) to terminate sleeping child", elapsed)
	}
}

func TestRemotePTYReattachBacklogOrdering(t *testing.T) {
	cConn, sConn := net.Pipe()
	cMux := remoteproto.NewMux(cConn, false)
	sMux := remoteproto.NewMux(sConn, true)
	defer cMux.Close()
	defer sMux.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// Start a shell detached so initial output accumulates in backlog.
	proc, err := startRemotePTY(ptyStartOptions{
		ID:        "pty-backlog-1",
		ShellPath: "/bin/sh",
		Args:      []string{"-c", "printf 'BACKLOG_FIRST\\n'; sleep 0.15; printf 'LIVE_SECOND\\n'"},
		Dir:       t.TempDir(),
		Env:       os.Environ(),
		Cols:      80,
		Rows:      24,
	})
	if err != nil {
		t.Fatalf("startRemotePTY: %v", err)
	}
	defer proc.Close()

	// Let BACKLOG_FIRST land in the detached ring buffer before attaching.
	time.Sleep(80 * time.Millisecond)

	cs, err := cMux.OpenStream(ctx)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	ss, err := sMux.AcceptStream(ctx)
	if err != nil {
		t.Fatalf("AcceptStream: %v", err)
	}

	exitCh := make(chan remoteproto.PTYExitNotification, 1)
	proc.Attach(ss, func(info remoteproto.PTYExitNotification) {
		exitCh <- info
	})

	var out bytes.Buffer
	buf := make([]byte, 4096)
	for {
		n, rErr := cs.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
		}
		if rErr != nil {
			break
		}
	}
	<-exitCh

	s := out.String()
	first := strings.Index(s, "BACKLOG_FIRST")
	second := strings.Index(s, "LIVE_SECOND")
	if first < 0 || second < 0 || first >= second {
		t.Fatalf("backlog ordering violated (first=%d second=%d):\n%s", first, second, s)
	}
}
