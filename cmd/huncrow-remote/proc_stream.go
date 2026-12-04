package main

import (
	"errors"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

const (
	streamStderrChunkSize = 8 << 10
	procKillGracePeriod   = 500 * time.Millisecond
)

type streamProcessOptions struct {
	ID       string
	Path     string
	Args     []string
	Dir      string
	Env      []string
	Stream   *remoteproto.Stream
	OnStderr func(chunk string)
	OnExit   func(exitCode int, signal string, errMsg string)
}

// streamProcess bridges a remote subprocess's stdio to a multiplexed
// remoteproto.Stream while streaming stderr chunks and ensuring full
// process-group teardown on kill, stream close, or session cleanup.
type streamProcess struct {
	id     string
	pid    int
	cmd    *exec.Cmd
	stream *remoteproto.Stream

	reaped   chan struct{} // Closed immediately after cmd.Wait returns (before OnExit I/O).
	done     chan struct{} // Closed after cmd.Wait and OnExit have both completed.
	killOnce sync.Once
}

func startStreamProcess(opts streamProcessOptions) (*streamProcess, error) {
	if opts.Path == "" {
		return nil, errors.New("process command path is required")
	}
	if opts.Stream == nil {
		return nil, errors.New("stream is required")
	}

	cmd := exec.Command(opts.Path, opts.Args...)
	cmd.Dir = opts.Dir
	cmd.Env = opts.Env
	setProcessGroup(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}

	p := &streamProcess{
		id:     opts.ID,
		pid:    cmd.Process.Pid,
		cmd:    cmd,
		stream: opts.Stream,
		reaped: make(chan struct{}),
		done:   make(chan struct{}),
	}

	// Copy client stream -> child stdin. On EOF, close stdin cleanly; if the
	// stream terminates with an error (e.g. client disconnect / reset), tear down
	// the subprocess group.
	go func() {
		defer func() { _ = stdin.Close() }()
		_, copyErr := io.Copy(stdin, opts.Stream)
		if copyErr != nil && !errors.Is(copyErr, io.EOF) {
			p.Kill()
		}
	}()

	var pipeWG sync.WaitGroup
	pipeWG.Add(2)

	// Copy child stdout -> client stream, half-closing the write side on EOF.
	go func() {
		defer pipeWG.Done()
		_, copyErr := io.Copy(opts.Stream, stdout)
		_ = opts.Stream.CloseWrite()
		if copyErr != nil && !errors.Is(copyErr, io.EOF) {
			p.Kill()
		}
	}()

	// Stream child stderr chunks via callback until EOF.
	go func() {
		defer pipeWG.Done()
		buf := make([]byte, streamStderrChunkSize)
		for {
			n, rErr := stderr.Read(buf)
			if n > 0 && opts.OnStderr != nil {
				opts.OnStderr(string(buf[:n]))
			}
			if rErr != nil {
				return
			}
		}
	}()

	// Wait for stdout/stderr pipes to drain before calling cmd.Wait, then emit exit.
	go func() {
		defer close(p.done)
		pipeWG.Wait()
		waitErr := cmd.Wait()
		close(p.reaped)
		_ = opts.Stream.Close()
		code, sig, msg := extractExitStatus(waitErr)
		if opts.OnExit != nil {
			opts.OnExit(code, sig, msg)
		}
	}()

	return p, nil
}

// Kill terminates the process group (SIGTERM followed by SIGKILL after a brief
// grace period) and closes the bound stream. Safe to call concurrently.
func (p *streamProcess) Kill() {
	if p == nil {
		return
	}
	p.killOnce.Do(func() {
		_ = p.stream.Close()
		select {
		case <-p.reaped:
			return
		default:
		}
		terminateProcessGroup(p.pid)
		go func() {
			timer := time.NewTimer(procKillGracePeriod)
			defer timer.Stop()
			select {
			case <-p.reaped:
			case <-timer.C:
				select {
				case <-p.reaped:
					return
				default:
				}
				forceKillProcessGroup(p.pid)
			}
		}()
	})
}

// Wait blocks until the subprocess has exited and its exit callback has run.
func (p *streamProcess) Wait() {
	if p == nil {
		return
	}
	<-p.done
}

func mergeEnv(base []string, extraList []string, extraMap map[string]string) []string {
	merged := slices.Clone(base)
	index := make(map[string]int, len(merged)+len(extraList)+len(extraMap))
	for i, entry := range merged {
		if k, _, ok := strings.Cut(entry, "="); ok {
			index[k] = i
		}
	}
	apply := func(k, v string) {
		if k == "" || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
			return
		}
		entry := k + "=" + v
		if idx, exists := index[k]; exists {
			merged[idx] = entry
		} else {
			index[k] = len(merged)
			merged = append(merged, entry)
		}
	}
	for _, entry := range extraList {
		if k, v, ok := strings.Cut(entry, "="); ok {
			apply(k, v)
		}
	}
	if len(extraMap) > 0 {
		keys := make([]string, 0, len(extraMap))
		for k := range extraMap {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			apply(k, extraMap[k])
		}
	}
	return merged
}
