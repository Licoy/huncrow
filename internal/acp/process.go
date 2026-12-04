package acp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
)

const (
	shutdownGrace    = 250 * time.Millisecond
	streamDrainGrace = 250 * time.Millisecond
	stderrTailSize   = 4 << 10
)

type agentProcess struct {
	stdin                 io.WriteCloser
	stdout, stderr        io.ReadCloser
	exited                chan struct{}
	waitErr, terminateErr error // published by closing exited
	terminate             func() error
}

func agentCommand(ctx context.Context, spec LaunchSpec, proxy *netproxy.Service) (*exec.Cmd, error) {
	cmd := exec.Command(spec.Command, spec.Args...)
	cmd.Dir, cmd.Env = spec.Dir, slices.Clone(spec.Env)
	if proxy != nil {
		base := cmd.Env
		if base == nil {
			base = cmd.Environ() // Preserve os/exec inheritance, including its directory-specific PWD.
		}
		env, err := proxy.Current().ChildEnv(ctx, base, netproxy.Tool)
		if err != nil {
			return nil, err
		}
		cmd.Env = env
	}
	return cmd, nil
}

func startProcess(cmd *exec.Cmd) (*agentProcess, error) {
	// Own the parent ends so Wait cannot close stdout before the reader drains it.
	var pipes [3][2]*os.File
	for i := range pipes {
		read, write, err := os.Pipe()
		if err != nil {
			closeAgentPipes(pipes[:i])
			return nil, fmt.Errorf("acp: open agent pipes: %w", err)
		}
		pipes[i] = [2]*os.File{read, write}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pipes[0][0], pipes[1][1], pipes[2][1]
	killGroup, err := startProcessGroup(cmd)
	if err != nil {
		closeAgentPipes(pipes[:])
		return nil, fmt.Errorf("acp: start agent: %w", err)
	}
	_ = pipes[0][0].Close()
	_ = pipes[1][1].Close()
	_ = pipes[2][1].Close()

	p := &agentProcess{
		stdin: pipes[0][1], stdout: pipes[1][0], stderr: pipes[2][0],
		exited: make(chan struct{}),
	}
	p.terminate = sync.OnceValue(func() error {
		if err := killGroup(); err != nil {
			killErr := cmd.Process.Kill()
			if errors.Is(killErr, os.ErrProcessDone) {
				killErr = nil
			}
			return errors.Join(fmt.Errorf("acp: terminate agent process group: %w", err), killErr)
		}
		return nil
	})
	go func() {
		p.waitErr = cmd.Wait()
		// Descendants may still hold pipe handles after the agent exits.
		p.terminateErr = p.terminate()
		close(p.exited)
	}()
	return p, nil
}

func startProcessFromConn(conn ProcessConn) *agentProcess {
	stderr := conn.Stderr()
	if stderr == nil {
		stderr = io.NopCloser(strings.NewReader(""))
	}
	p := &agentProcess{
		stdin:     conn.Stdin(),
		stdout:    conn.Stdout(),
		stderr:    stderr,
		exited:    make(chan struct{}),
		terminate: sync.OnceValue(conn.Kill),
	}
	go func() {
		p.waitErr = conn.Wait()
		p.terminateErr = p.terminate()
		close(p.exited)
	}()
	return p
}

func (p *agentProcess) shutdown() (forced bool) {
	// A pending synchronous pipe write can delay Close on Windows. Start the
	// grace timer independently so the job can still be killed to unblock it.
	stdinClosed := make(chan struct{})
	go func() {
		_ = p.stdin.Close()
		close(stdinClosed)
	}()
	timer := time.NewTimer(shutdownGrace)
	defer timer.Stop()
	select {
	case <-p.exited:
	case <-timer.C:
		forced = true
		p.terminate()
		<-p.exited
	}
	<-stdinClosed
	return forced
}

func (p *agentProcess) exitedNormally() bool {
	if p.waitErr == nil {
		return true
	}
	var exit *exec.ExitError
	return errors.As(p.waitErr, &exit) && exit.Exited()
}

func (p *agentProcess) closeOutput() {
	_ = p.stdout.Close()
	_ = p.stderr.Close()
}

func closeAgentPipes(pipes [][2]*os.File) {
	for _, pipe := range pipes {
		_ = pipe[0].Close()
		_ = pipe[1].Close()
	}
}

type stderrTail []byte

func (t *stderrTail) Write(data []byte) (int, error) {
	if len(data) >= stderrTailSize {
		*t = append((*t)[:0], data[len(data)-stderrTailSize:]...)
		return len(data), nil
	}
	if excess := len(*t) + len(data) - stderrTailSize; excess > 0 {
		*t = (*t)[:copy(*t, (*t)[excess:])]
	}
	*t = append(*t, data...)
	return len(data), nil
}

func (t stderrTail) String() string { return strings.TrimSpace(string(t)) }
