package remotessh

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/shellenv"
)

const (
	defaultConnectTimeoutSec = 15
	defaultKeepAliveSec      = 15
	defaultKeepAliveCountMax = 3
	defaultMaxStdoutBytes    = 1 << 20 // 1 MiB

	sshStderrTailBytes = 4 << 10
	sshMaxStderrLine   = 64 << 10
	redactedText       = "[redacted]"
)

var (
	// ErrHostKeyChanged indicates the remote host's SSH key changed or failed strict verification.
	ErrHostKeyChanged = errors.New("remotessh: remote host key changed or verification failed")
	// ErrAuthFailed indicates SSH authentication was rejected by the remote host.
	ErrAuthFailed = errors.New("remotessh: ssh authentication failed")
	// ErrConnectionRefused indicates the remote SSH port refused the connection.
	ErrConnectionRefused = errors.New("remotessh: connection refused")
	// ErrTimeout indicates the SSH connection or command timed out.
	ErrTimeout = errors.New("remotessh: connection timed out")
	// ErrDNS indicates the remote hostname could not be resolved.
	ErrDNS = errors.New("remotessh: could not resolve hostname")
	// ErrSSHNotFound indicates no usable system ssh executable was found.
	ErrSSHNotFound = errors.New("remotessh: ssh executable not found")
	// ErrCanceled indicates the SSH operation or interactive prompt was canceled.
	ErrCanceled = errors.New("remotessh: ssh operation canceled")
	// ErrOutputTooLarge indicates a one-shot SSH command exceeded MaxStdoutBytes.
	ErrOutputTooLarge = errors.New("remotessh: ssh command output exceeded limit")
)

// SSHError wraps a classified SSH failure with a safe, redacted diagnostic tail.
// It is immutable after construction and safe for concurrent reads.
type SSHError struct {
	Kind     error
	ExitCode int
	Detail   string
	Cause    error
}

// Error returns a concise, redacted description of the SSH failure.
func (e *SSHError) Error() string {
	var b strings.Builder
	switch {
	case e.Kind != nil:
		b.WriteString(e.Kind.Error())
	case e.ExitCode != 0:
		fmt.Fprintf(&b, "remotessh: ssh exited with status %d", e.ExitCode)
	case e.Cause != nil:
		b.WriteString(e.Cause.Error())
	default:
		b.WriteString("remotessh: ssh command failed")
	}
	if e.Detail != "" {
		b.WriteString(": ")
		b.WriteString(e.Detail)
	}
	return b.String()
}

// Unwrap exposes both the sentinel Kind and underlying Cause for errors.Is / errors.As.
func (e *SSHError) Unwrap() []error {
	var out []error
	if e.Kind != nil {
		out = append(out, e.Kind)
	}
	if e.Cause != nil && e.Cause != e.Kind {
		out = append(out, e.Cause)
	}
	return out
}

// FindSSH locates the system ssh executable using customPath (if provided),
// shellenv.LookPath on env, and standard OpenSSH locations on Windows.
func FindSSH(customPath string, env []string) (string, error) {
	if env == nil {
		env = os.Environ()
	}
	if custom := strings.TrimSpace(customPath); custom != "" {
		homeDir, _ := os.UserHomeDir()
		expanded := expandTilde(custom, homeDir)
		path, err := shellenv.LookPath(env, expanded)
		if err != nil {
			return "", fmt.Errorf("%w: %s", ErrSSHNotFound, customPath)
		}
		return path, nil
	}
	if path, err := shellenv.LookPath(env, "ssh"); err == nil {
		return path, nil
	}
	for _, candidate := range platformSSHPaths(env) {
		if path, err := shellenv.LookPath(env, candidate); err == nil {
			return path, nil
		}
	}
	return "", ErrSSHNotFound
}

// CommandOptions configures a system ssh process invocation.
// It is a plain value type; mutate on a single goroutine.
type CommandOptions struct {
	SSHPath           string
	Target            HostTarget
	ConfigFile        string
	ConnectTimeout    int // seconds; <=0 defaults to 15
	KeepAliveInterval int // seconds; 0 defaults to 15; <0 disables
	DisableKeepAlive  bool
	Env               []string // nil uses os.Environ()
	AskPassExe        string   // empty uses os.Executable() when Prompter != nil
	Prompter          Prompter
	MaxStdoutBytes    int64 // for RunSSH; <=0 defaults to 1 MiB
}

// BuildSSHArgs constructs a hardened argv slice for system ssh.
// It always passes -T, -o BatchMode=no, and -o StrictHostKeyChecking=ask
// (never StrictHostKeyChecking=no) and validates fields against option injection.
func BuildSSHArgs(opts CommandOptions, remoteCmd string) ([]string, error) {
	if err := validateHostTarget(opts.Target); err != nil {
		return nil, err
	}
	configFile := opts.ConfigFile
	if configFile == "" {
		configFile = opts.Target.ConfigFile
	}
	if configFile != "" && hasControlChars(configFile) {
		return nil, fmt.Errorf("%w: invalid ConfigFile", ErrInvalidHostInput)
	}

	connectTimeout := opts.ConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = defaultConnectTimeoutSec
	}
	keepAlive := opts.KeepAliveInterval
	if opts.DisableKeepAlive || keepAlive < 0 {
		keepAlive = 0
	} else if keepAlive == 0 {
		keepAlive = defaultKeepAliveSec
	}

	args := []string{
		"-T",
		"-o", "BatchMode=no",
		"-o", "StrictHostKeyChecking=ask",
		"-o", fmt.Sprintf("ServerAliveInterval=%d", keepAlive),
		"-o", fmt.Sprintf("ServerAliveCountMax=%d", defaultKeepAliveCountMax),
		"-o", fmt.Sprintf("ConnectTimeout=%d", connectTimeout),
	}

	if configFile != "" {
		args = append(args, "-F", configFile)
	}
	switch opts.Target.AuthType {
	case AuthPassword:
		args = append(args,
			"-o", "PubkeyAuthentication=no",
			"-o", "PreferredAuthentications=password,keyboard-interactive",
		)
	case AuthKey:
		if opts.Target.IdentityFile != "" {
			args = append(args, "-i", opts.Target.IdentityFile, "-o", "IdentitiesOnly=yes")
		}
	default:
		if opts.Target.IdentityFile != "" {
			args = append(args, "-i", opts.Target.IdentityFile)
		}
	}
	if opts.Target.ProxyJump != "" {
		args = append(args, "-J", opts.Target.ProxyJump)
	}
	if opts.Target.Port > 0 {
		args = append(args, "-p", strconv.Itoa(opts.Target.Port))
	}
	if opts.Target.User != "" {
		args = append(args, "-l", opts.Target.User)
	}
	args = append(args, "--", opts.Target.Host)
	if remoteCmd != "" {
		args = append(args, remoteCmd)
	}
	return args, nil
}

// ShellQuote escapes a single argument using strict POSIX single-quoting.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ShellJoin quotes every argument with ShellQuote and joins them with spaces.
func ShellJoin(args ...string) string {
	if len(args) == 0 {
		return ""
	}
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = ShellQuote(arg)
	}
	return strings.Join(quoted, " ")
}

// ClassifySSHError classifies an SSH command failure from redacted stderr text,
// exit error, and context error into a sentinel-wrapped *SSHError.
func ClassifySSHError(stderr string, exitErr error, ctxErr error) error {
	return classifySSHError(stderr, exitErr, ctxErr, false)
}

func classifySSHError(stderr string, exitErr error, ctxErr error, userCanceled bool) error {
	if exitErr == nil && ctxErr == nil {
		return nil
	}
	detail := sanitizeStderrDetail(stderr)
	exitCode := extractExitCode(exitErr)

	if ctxErr != nil {
		switch {
		case errors.Is(ctxErr, context.DeadlineExceeded):
			return &SSHError{Kind: ErrTimeout, ExitCode: exitCode, Detail: detail, Cause: ctxErr}
		case errors.Is(ctxErr, context.Canceled):
			return &SSHError{Kind: ErrCanceled, ExitCode: exitCode, Detail: detail, Cause: ctxErr}
		}
	}

	lower := strings.ToLower(detail)
	switch {
	case strings.Contains(lower, "remote host identification has changed") ||
		(strings.Contains(lower, "host key for") && strings.Contains(lower, "has changed")) ||
		(strings.Contains(lower, "offending") && strings.Contains(lower, "key in")):
		return &SSHError{Kind: ErrHostKeyChanged, ExitCode: exitCode, Detail: detail, Cause: exitErr}
	case userCanceled:
		return &SSHError{Kind: ErrCanceled, ExitCode: exitCode, Detail: detail, Cause: exitErr}
	case strings.Contains(lower, "host key verification failed"):
		return &SSHError{Kind: ErrHostKeyChanged, ExitCode: exitCode, Detail: detail, Cause: exitErr}
	case strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "authentication failed") ||
		strings.Contains(lower, "too many authentication failures") ||
		strings.Contains(lower, "no more authentication methods to try"):
		return &SSHError{Kind: ErrAuthFailed, ExitCode: exitCode, Detail: detail, Cause: exitErr}
	case strings.Contains(lower, "connection refused"):
		return &SSHError{Kind: ErrConnectionRefused, ExitCode: exitCode, Detail: detail, Cause: exitErr}
	case strings.Contains(lower, "connection timed out") ||
		strings.Contains(lower, "operation timed out") ||
		strings.Contains(lower, "timed out"):
		return &SSHError{Kind: ErrTimeout, ExitCode: exitCode, Detail: detail, Cause: exitErr}
	case strings.Contains(lower, "could not resolve hostname") ||
		strings.Contains(lower, "name or service not known") ||
		strings.Contains(lower, "temporary failure in name resolution") ||
		strings.Contains(lower, "nodename nor servname provided") ||
		strings.Contains(lower, "no such host is known") ||
		strings.Contains(lower, "getaddrinfo"):
		return &SSHError{Kind: ErrDNS, ExitCode: exitCode, Detail: detail, Cause: exitErr}
	default:
		return &SSHError{ExitCode: exitCode, Detail: detail, Cause: exitErr}
	}
}

func extractExitCode(err error) int {
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode()
	}
	return 0
}

func sanitizeStderrDetail(stderr string) string {
	trimmed := strings.TrimSpace(stderr)
	if trimmed == "" {
		return ""
	}
	// Strip ASCII control characters except tabs/newlines, collapse lines cleanly.
	var b strings.Builder
	b.Grow(min(len(trimmed), 512))
	for _, r := range trimmed {
		switch {
		case r == '\r':
			continue
		case r == '\n':
			b.WriteByte('\n')
		case r == '\t' || r >= 0x20 && r != 0x7f:
			b.WriteRune(r)
		}
		if b.Len() >= 512 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// RunResult holds the output of a completed one-shot SSH command.
// It is a plain value type; mutate on a single goroutine.
type RunResult struct {
	Stdout   []byte
	Stderr   string
	ExitCode int
}

// Process represents a running system ssh process with stdio pipes, process-group
// / Job Object cleanup, stderr redaction, and optional AskPass IPC lifecycle.
// Close, Wait, Done, and StderrTail are safe for concurrent use; Read and Write
// follow standard io.ReadWriteCloser semantics (one reader, one writer).
type Process struct {
	cmd       *exec.Cmd
	stdin     *os.File
	stdout    *os.File
	stderr    *os.File
	askPass   *AskPassServer
	redact    func(string) string
	tail      stderrTail
	terminate func() error

	stdinCloseOnce  sync.Once
	stdoutCloseOnce sync.Once
	stderrCloseOnce sync.Once
	closeOnce       sync.Once
	closeErr        error

	stderrDone chan struct{}
	done       chan struct{}
	finalErr   error
}

// StartSSH starts a long-lived system ssh process connected to remoteCmd over
// stdin/stdout pipes. Canceling ctx terminates the entire ssh process group
// (or Windows Job Object) and closes any associated AskPass IPC server.
func StartSSH(ctx context.Context, opts CommandOptions, remoteCmd string) (*Process, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, classifySSHError("", nil, err, false)
	}
	baseEnv := opts.Env
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	sshBin, err := FindSSH(opts.SSHPath, baseEnv)
	if err != nil {
		return nil, err
	}
	args, err := BuildSSHArgs(opts, remoteCmd)
	if err != nil {
		return nil, err
	}

	var askPass *AskPassServer
	var extraSecrets []string
	var childEnv []string
	if opts.Prompter != nil {
		exePath := opts.AskPassExe
		if exePath == "" {
			exePath, err = os.Executable()
			if err != nil {
				return nil, fmt.Errorf("remotessh: resolve executable for SSH_ASKPASS: %w", err)
			}
		}
		askPass, err = NewAskPassServer(ctx, opts.Prompter)
		if err != nil {
			return nil, err
		}
		extraSecrets = append(extraSecrets, askPass.token)
		childEnv = mergeEnv(baseEnv, askPass.AskPassEnv(exePath), nil)
	} else {
		childEnv = mergeEnv(baseEnv, nil, []string{EnvAskPassAddr, EnvAskPassToken})
	}

	var pipes [3][2]*os.File
	for i := range pipes {
		r, w, pipeErr := os.Pipe()
		if pipeErr != nil {
			closePipePairs(pipes[:i])
			if askPass != nil {
				_ = askPass.Close()
			}
			return nil, fmt.Errorf("remotessh: create ssh stdio pipe: %w", pipeErr)
		}
		pipes[i] = [2]*os.File{r, w}
	}

	cmd := exec.Command(sshBin, args...)
	cmd.Env = childEnv
	cmd.Stdin = pipes[0][0]
	cmd.Stdout = pipes[1][1]
	cmd.Stderr = pipes[2][1]
	hideConsole(cmd)

	killGroup, err := startProcessGroup(cmd)
	if err != nil {
		closePipePairs(pipes[:])
		if askPass != nil {
			_ = askPass.Close()
		}
		return nil, fmt.Errorf("remotessh: start ssh process: %w", err)
	}
	// Close child ends in parent so EOF propagates cleanly on exit.
	_ = pipes[0][0].Close()
	_ = pipes[1][1].Close()
	_ = pipes[2][1].Close()

	p := &Process{
		cmd:        cmd,
		stdin:      pipes[0][1],
		stdout:     pipes[1][0],
		stderr:     pipes[2][0],
		askPass:    askPass,
		redact:     newDiagnosticRedactor(childEnv, extraSecrets),
		stderrDone: make(chan struct{}),
		done:       make(chan struct{}),
	}
	p.terminate = sync.OnceValue(func() error {
		if err := killGroup(); err != nil {
			killErr := cmd.Process.Kill()
			if errors.Is(killErr, os.ErrProcessDone) {
				killErr = nil
			}
			return errors.Join(fmt.Errorf("remotessh: terminate ssh process group: %w", err), killErr)
		}
		return nil
	})

	watchDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = p.terminate()
			if p.askPass != nil {
				_ = p.askPass.Close()
			}
		case <-watchDone:
		}
	}()

	go p.readStderr()
	go func() {
		waitErr := cmd.Wait()
		_ = p.terminate()
		close(watchDone)

		// Drain remaining stderr before classifying the exit error.
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-p.stderrDone:
		case <-timer.C:
		}
		timer.Stop()

		userCanceled := false
		hadPrompt := false
		if p.askPass != nil {
			userCanceled = p.askPass.UserCanceled()
			hadPrompt = p.askPass.HadPrompt()
			_ = p.askPass.Close()
		}
		p.finalErr = classifySSHError(p.tail.String(), waitErr, ctx.Err(), userCanceled)
		if hadPrompt {
			if obs, ok := opts.Prompter.(AuthOutcomeObserver); ok {
				obs.OnSSHAuthOutcome(p.finalErr)
			}
		}
		close(p.done)
	}()

	return p, nil
}

// Read reads from the remote process stdout stream.
func (p *Process) Read(b []byte) (int, error) {
	return p.stdout.Read(b)
}

// Write writes to the remote process stdin stream.
func (p *Process) Write(b []byte) (int, error) {
	return p.stdin.Write(b)
}

// CloseWrite closes the remote process stdin stream (half-close).
func (p *Process) CloseWrite() error {
	var err error
	p.stdinCloseOnce.Do(func() {
		err = p.stdin.Close()
	})
	return err
}

// Done returns a channel that closes once the ssh process has exited and its
// error has been classified.
func (p *Process) Done() <-chan struct{} {
	return p.done
}

// Wait blocks until the ssh process exits and returns its classified error.
func (p *Process) Wait() error {
	<-p.done
	return p.finalErr
}

// StderrTail returns the retained redacted stderr tail of the ssh process.
func (p *Process) StderrTail() string {
	return p.tail.String()
}

// Close terminates the ssh process group, closes any AskPass server, waits for
// exit, and releases all stdio pipe handles.
func (p *Process) Close() error {
	p.closeOnce.Do(func() {
		termErr := p.terminate()
		var askErr error
		if p.askPass != nil {
			askErr = p.askPass.Close()
		}
		_ = p.CloseWrite()
		<-p.done
		p.stdoutCloseOnce.Do(func() { _ = p.stdout.Close() })
		p.stderrCloseOnce.Do(func() { _ = p.stderr.Close() })
		p.closeErr = errors.Join(termErr, askErr)
	})
	return p.closeErr
}

func (p *Process) readStderr() {
	defer close(p.stderrDone)
	reader := bufio.NewReaderSize(p.stderr, sshMaxStderrLine)
	discarding := false
	for {
		line, err := reader.ReadSlice('\n')
		if !discarding && len(line) > 0 {
			text := redactedText
			if err == nil || errors.Is(err, io.EOF) {
				raw := strings.TrimSuffix(string(line), "\n")
				text = p.redact(raw)
			}
			_, _ = io.WriteString(&p.tail, text+"\n")
		}
		discarding = errors.Is(err, bufio.ErrBufferFull)
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil && !discarding {
			return
		}
	}
}

// RunSSH executes a one-shot remote command via system ssh, optionally streaming
// stdin into the remote command, and returns stdout, redacted stderr tail, and
// any classified error.
func RunSSH(ctx context.Context, opts CommandOptions, remoteCmd string, stdin io.Reader) (RunResult, error) {
	proc, err := StartSSH(ctx, opts, remoteCmd)
	if err != nil {
		return RunResult{}, err
	}
	defer proc.Close()

	maxStdout := opts.MaxStdoutBytes
	if maxStdout <= 0 {
		maxStdout = defaultMaxStdoutBytes
	}

	stdinDone := make(chan error, 1)
	if stdin == nil {
		_ = proc.CloseWrite()
		stdinDone <- nil
	} else {
		go func() {
			_, copyErr := io.Copy(proc, stdin)
			_ = proc.CloseWrite()
			stdinDone <- copyErr
		}()
	}

	var stdoutBuf bytes.Buffer
	_, readErr := io.Copy(&stdoutBuf, io.LimitReader(proc, maxStdout+1))
	overflow := int64(stdoutBuf.Len()) > maxStdout
	if overflow {
		_ = proc.Close()
	}

	waitErr := proc.Wait()
	_ = proc.Close()
	stdinErr := <-stdinDone

	res := RunResult{
		Stdout:   stdoutBuf.Bytes(),
		Stderr:   proc.StderrTail(),
		ExitCode: 0,
	}
	if sshErr, ok := errors.AsType[*SSHError](waitErr); ok {
		res.ExitCode = sshErr.ExitCode
	}
	if overflow {
		res.Stdout = res.Stdout[:maxStdout]
		return res, ErrOutputTooLarge
	}
	if waitErr != nil {
		return res, waitErr
	}
	if readErr != nil && !errors.Is(readErr, os.ErrClosed) {
		return res, fmt.Errorf("remotessh: read ssh stdout: %w", readErr)
	}
	if stdinErr != nil && !errors.Is(stdinErr, os.ErrClosed) && ctx.Err() == nil {
		return res, fmt.Errorf("remotessh: write ssh stdin: %w", stdinErr)
	}
	return res, nil
}

type stderrTail struct {
	mu   sync.Mutex
	data []byte
}

func (t *stderrTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(p) >= sshStderrTailBytes {
		t.data = append(t.data[:0], p[len(p)-sshStderrTailBytes:]...)
	} else {
		if excess := len(t.data) + len(p) - sshStderrTailBytes; excess > 0 {
			t.data = t.data[:copy(t.data, t.data[excess:])]
		}
		t.data = append(t.data, p...)
	}
	return len(p), nil
}

func (t *stderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.data))
}

func closePipePairs(pipes [][2]*os.File) {
	for _, pair := range pipes {
		_ = pair[0].Close()
		_ = pair[1].Close()
	}
}

func newDiagnosticRedactor(env []string, secrets []string) func(string) string {
	var nonEmpty []string
	for _, s := range secrets {
		if s != "" {
			nonEmpty = append(nonEmpty, s)
		}
	}
	return func(line string) string {
		if line == "" {
			return ""
		}
		out := netproxy.Redact(line, env)
		for _, secret := range nonEmpty {
			if strings.Contains(out, secret) {
				out = strings.ReplaceAll(out, secret, redactedText)
			}
		}
		return out
	}
}

func mergeEnv(base, overrides, removeKeys []string) []string {
	remove := make(map[string]bool, len(overrides)+len(removeKeys))
	norm := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	for _, k := range removeKeys {
		remove[norm(k)] = true
	}
	for _, entry := range overrides {
		if k, _, ok := strings.Cut(entry, "="); ok {
			remove[norm(k)] = true
		}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		if k, _, ok := strings.Cut(entry, "="); ok && remove[norm(k)] {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, overrides...)
	return out
}
