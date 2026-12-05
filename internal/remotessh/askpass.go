package remotessh

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// EnvAskPassToken carries the per-invocation 256-bit hex auth token for AskPass IPC.
	EnvAskPassToken = "HUNCROW_SSH_ASKPASS_TOKEN"
	// EnvAskPassAddr carries the local IPC endpoint (Unix socket path or loopback TCP addr).
	EnvAskPassAddr = "HUNCROW_SSH_ASKPASS_ADDR"

	askPassMaxMessageBytes = 64 << 10
	askPassIOGraceTimeout  = 5 * time.Second
)

// PromptKind categorizes an interactive prompt emitted by OpenSSH via SSH_ASKPASS.
type PromptKind string

const (
	PromptHostKey    PromptKind = "host_key"
	PromptPassword   PromptKind = "password"
	PromptPassphrase PromptKind = "passphrase"
	PromptOTP        PromptKind = "otp"
	PromptGeneric    PromptKind = "generic"
)

// PromptRequest describes a classified SSH_ASKPASS prompt sent to a Prompter.
// It is a plain value type; mutate on a single goroutine.
type PromptRequest struct {
	Kind           PromptKind
	RawPrompt      string
	Host           string
	KeyType        string
	Fingerprint    string
	KeyPath        string
	Secret         bool
	Attempt        int
	AuthRetry      bool
	CanSaveSession bool
	HasPersisted   bool
}

// PromptResponse carries the user's decision for an SSH_ASKPASS prompt.
// When Approved is true, Value contains the response bytes (for PromptHostKey,
// an empty Value defaults to "yes"). AskPassServer zeros Value after sending it.
// It is a plain value type; mutate on a single goroutine.
type PromptResponse struct {
	Approved        bool
	Value           []byte
	RememberSession bool
	UpdatePersisted bool
}

// AuthOutcomeObserver may optionally be implemented by a Prompter to receive
// the authentication result of an SSH process or handshake that used it.
// Implementations must be safe for concurrent use.
type AuthOutcomeObserver interface {
	OnSSHAuthOutcome(err error)
}

// Prompter handles interactive SSH prompts (host key confirmation, passwords,
// key passphrases, OTP codes). Implementations must be safe for concurrent use.
type Prompter interface {
	Prompt(ctx context.Context, req PromptRequest) (PromptResponse, error)
}

// PrompterFunc adapts a function to Prompter.
type PrompterFunc func(ctx context.Context, req PromptRequest) (PromptResponse, error)

// Prompt invokes f(ctx, req).
func (f PrompterFunc) Prompt(ctx context.Context, req PromptRequest) (PromptResponse, error) {
	return f(ctx, req)
}

var (
	reHostAuthenticity = regexp.MustCompile(`(?i)authenticity of host '([^']+)'`)
	reHostKeyDiffers   = regexp.MustCompile(`(?i)host key for '([^']+)'`)
	reKeyFingerprint   = regexp.MustCompile(`(?i)\b([A-Z0-9-]+)\s+key fingerprint is\s+((?:SHA256|MD5):[^\s]+)`)
	rePassphraseKey    = regexp.MustCompile(`(?i)passphrase for (?:key )?'([^']+)'`)
)

// ClassifyPrompt classifies an OpenSSH SSH_ASKPASS prompt string and extracts
// structured metadata such as host, key type, fingerprint, or key path.
func ClassifyPrompt(raw string) PromptRequest {
	req := PromptRequest{
		Kind:      PromptGeneric,
		RawPrompt: raw,
		Secret:    true,
	}
	lower := strings.ToLower(raw)

	if strings.Contains(lower, "authenticity of host") ||
		(strings.Contains(lower, "continue connecting") && strings.Contains(lower, "yes/no")) ||
		strings.Contains(lower, "key fingerprint is") {
		req.Kind = PromptHostKey
		req.Secret = false
		if m := reHostAuthenticity.FindStringSubmatch(raw); len(m) == 2 {
			req.Host = strings.TrimSpace(m[1])
		} else if m := reHostKeyDiffers.FindStringSubmatch(raw); len(m) == 2 {
			req.Host = strings.TrimSpace(m[1])
		}
		if m := reKeyFingerprint.FindStringSubmatch(raw); len(m) == 3 {
			req.KeyType = strings.ToUpper(strings.TrimSpace(m[1]))
			req.Fingerprint = strings.TrimRight(strings.TrimSpace(m[2]), ".,;:")
		}
		return req
	}

	if strings.Contains(lower, "passphrase") || strings.Contains(lower, "enter pin for") {
		req.Kind = PromptPassphrase
		req.Secret = true
		req.CanSaveSession = true
		if m := rePassphraseKey.FindStringSubmatch(raw); len(m) == 2 {
			req.KeyPath = m[1]
		}
		return req
	}

	if strings.Contains(lower, "one-time password") ||
		strings.Contains(lower, "verification code") ||
		strings.Contains(lower, "authenticator code") ||
		strings.Contains(lower, "two-factor") ||
		strings.Contains(lower, "2fa") ||
		strings.Contains(lower, "passcode") ||
		strings.Contains(lower, "token code") ||
		containsWord(lower, "otp") {
		req.Kind = PromptOTP
		req.Secret = true
		return req
	}

	if strings.Contains(lower, "password") {
		req.Kind = PromptPassword
		req.Secret = true
		req.CanSaveSession = true
		return req
	}

	return req
}

func containsWord(s, word string) bool {
	offset := 0
	for {
		idx := strings.Index(s[offset:], word)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(word)
		leftOK := start == 0 || !isASCIIAlphaNum(s[start-1])
		rightOK := end == len(s) || !isASCIIAlphaNum(s[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

type askPassWireRequest struct {
	Token  string `json:"token"`
	Prompt string `json:"prompt"`
}

type askPassWireResponse struct {
	Approved bool   `json:"approved"`
	Value    []byte `json:"value,omitempty"`
}

type promptAttemptKey struct {
	kind    PromptKind
	keyPath string
}

// AskPassServer hosts an authenticated local IPC endpoint for a single SSH
// process invocation and forwards SSH_ASKPASS prompts to a Prompter.
// AskPassServer is safe for concurrent use.
type AskPassServer struct {
	prompter Prompter
	listener net.Listener
	addr     string
	token    string
	cleanup  func() error

	ctx    context.Context
	cancel context.CancelFunc

	mu             sync.Mutex
	activeConns    map[net.Conn]struct{}
	promptAttempts map[promptAttemptKey]int
	closed         bool

	hadPrompt    atomic.Bool
	userCanceled atomic.Bool
	closeOnce    sync.Once
	closeErr     error
	wg           sync.WaitGroup
}

// NewAskPassServer starts a per-invocation AskPass IPC server bound to a
// private Unix domain socket (0600 inside a 0700 temp directory) on Unix or a
// loopback TCP socket (127.0.0.1:0) on Windows.
func NewAskPassServer(ctx context.Context, prompter Prompter) (*AskPassServer, error) {
	if prompter == nil {
		return nil, errors.New("remotessh: askpass prompter is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	token, err := randomHexToken(32)
	if err != nil {
		return nil, fmt.Errorf("remotessh: generate askpass token: %w", err)
	}
	ln, addr, cleanup, err := listenAskPass()
	if err != nil {
		return nil, err
	}
	srvCtx, cancel := context.WithCancel(ctx)
	s := &AskPassServer{
		prompter:       prompter,
		listener:       ln,
		addr:           addr,
		token:          token,
		cleanup:        cleanup,
		ctx:            srvCtx,
		cancel:         cancel,
		activeConns:    make(map[net.Conn]struct{}),
		promptAttempts: make(map[promptAttemptKey]int),
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// Addr returns the IPC endpoint address passed via HUNCROW_SSH_ASKPASS_ADDR.
func (s *AskPassServer) Addr() string {
	return s.addr
}

// UserCanceled reports whether the user explicitly canceled or denied a prompt
// handled by this server.
func (s *AskPassServer) UserCanceled() bool {
	return s.userCanceled.Load()
}

// HadPrompt reports whether this server received at least one authenticated
// SSH_ASKPASS request from OpenSSH.
func (s *AskPassServer) HadPrompt() bool {
	return s.hadPrompt.Load()
}

// AskPassEnv builds the environment variables required to force OpenSSH to
// invoke exePath as SSH_ASKPASS and connect back to this server.
func (s *AskPassServer) AskPassEnv(exePath string) []string {
	return FormatAskPassEnv(exePath, s.addr, s.token)
}

// FormatAskPassEnv constructs the environment variables needed by SSH_ASKPASS.
func FormatAskPassEnv(exePath, addr, token string) []string {
	return []string{
		"SSH_ASKPASS=" + exePath,
		"SSH_ASKPASS_REQUIRE=force",
		"DISPLAY=huncrow:0",
		EnvAskPassAddr + "=" + addr,
		EnvAskPassToken + "=" + token,
	}
}

// Close shuts down the IPC server, cancels in-flight prompts, waits for active
// handlers to exit, and removes any temporary socket files.
func (s *AskPassServer) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		var errs []error
		if err := s.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
		s.mu.Lock()
		s.closed = true
		for c := range s.activeConns {
			_ = c.Close()
		}
		s.mu.Unlock()

		s.wg.Wait()
		if s.cleanup != nil {
			if err := s.cleanup(); err != nil {
				errs = append(errs, err)
			}
		}
		s.closeErr = errors.Join(errs...)
	})
	return s.closeErr
}

func (s *AskPassServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		s.activeConns[conn] = struct{}{}
		s.wg.Add(1)
		s.mu.Unlock()

		go s.handleConn(conn)
	}
}

func (s *AskPassServer) handleConn(conn net.Conn) {
	defer s.wg.Done()
	defer func() {
		s.mu.Lock()
		delete(s.activeConns, conn)
		s.mu.Unlock()
		_ = conn.Close()
	}()

	_ = conn.SetReadDeadline(time.Now().Add(askPassIOGraceTimeout))
	line, err := readBoundedLine(conn, askPassMaxMessageBytes)
	if err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	var req askPassWireRequest
	if err := json.Unmarshal(line, &req); err != nil {
		clear(line)
		return
	}
	clear(line)

	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(s.token)) != 1 {
		return
	}

	promptReq := ClassifyPrompt(req.Prompt)
	s.hadPrompt.Store(true)
	attemptKey := promptAttemptKey{kind: promptReq.Kind, keyPath: promptReq.KeyPath}
	s.mu.Lock()
	s.promptAttempts[attemptKey]++
	promptReq.Attempt = s.promptAttempts[attemptKey]
	s.mu.Unlock()
	resp, err := s.prompter.Prompt(s.ctx, promptReq)
	defer clear(resp.Value)

	wireResp := askPassWireResponse{}
	if err != nil || !resp.Approved {
		s.userCanceled.Store(true)
		wireResp.Approved = false
	} else {
		val := sanitizeAskPassValue(resp.Value)
		if len(val) == 0 && promptReq.Kind == PromptHostKey {
			val = []byte("yes")
		}
		wireResp.Approved = true
		wireResp.Value = val
	}

	payload, err := json.Marshal(wireResp)
	clear(wireResp.Value)
	if err != nil {
		return
	}
	defer clear(payload)
	payload = append(payload, '\n')

	_ = conn.SetWriteDeadline(time.Now().Add(askPassIOGraceTimeout))
	_, _ = conn.Write(payload)
}

// RunAskPass handles SSH_ASKPASS helper invocations when the Huncrow executable
// is spawned by OpenSSH. When HUNCROW_SSH_ASKPASS_TOKEN or
// HUNCROW_SSH_ASKPASS_ADDR is absent it returns (0, false) immediately with
// zero I/O so normal application startup incurs negligible overhead.
// When present, it dials the local IPC server, sends the prompt from args,
// writes the approved response to stdout (defaulting to os.Stdout when nil),
// wipes all secret buffers, and returns (0, true) on approval or (1, true) on
// denial/error.
func RunAskPass(args []string, getenv func(string) string, stdout io.Writer) (int, bool) {
	if getenv == nil {
		getenv = os.Getenv
	}
	token := getenv(EnvAskPassToken)
	addr := getenv(EnvAskPassAddr)
	if token == "" || addr == "" {
		return 0, false
	}
	if stdout == nil {
		stdout = os.Stdout
	}

	ctx, cancel := context.WithTimeout(context.Background(), askPassIOGraceTimeout)
	conn, err := dialAskPass(ctx, addr)
	cancel()
	if err != nil {
		return 1, true
	}
	defer conn.Close()

	wireReq := askPassWireRequest{
		Token:  token,
		Prompt: strings.Join(args, " "),
	}
	reqBytes, err := json.Marshal(wireReq)
	if err != nil {
		return 1, true
	}
	reqBytes = append(reqBytes, '\n')
	defer clear(reqBytes)

	_ = conn.SetWriteDeadline(time.Now().Add(askPassIOGraceTimeout))
	if _, err := conn.Write(reqBytes); err != nil {
		return 1, true
	}
	_ = conn.SetWriteDeadline(time.Time{})

	line, err := readBoundedLine(conn, askPassMaxMessageBytes)
	if err != nil {
		return 1, true
	}
	defer clear(line)

	var resp askPassWireResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return 1, true
	}
	defer clear(resp.Value)

	if !resp.Approved {
		return 1, true
	}
	val := sanitizeAskPassValue(resp.Value)
	defer clear(val)
	outBuf := make([]byte, 0, len(val)+1)
	outBuf = append(outBuf, val...)
	outBuf = append(outBuf, '\n')
	defer clear(outBuf)

	if _, err := stdout.Write(outBuf); err != nil {
		return 1, true
	}
	return 0, true
}

func sanitizeAskPassValue(v []byte) []byte {
	v = bytes.TrimRight(v, "\r\n")
	// Strip embedded CR/LF so a single response cannot inject multiple lines.
	if bytes.IndexAny(v, "\r\n") >= 0 {
		out := make([]byte, 0, len(v))
		for _, b := range v {
			if b != '\r' && b != '\n' {
				out = append(out, b)
			}
		}
		return out
	}
	return v
}

func readBoundedLine(r io.Reader, limit int64) ([]byte, error) {
	br := bufio.NewReaderSize(io.LimitReader(r, limit+1), 4096)
	line, err := br.ReadBytes('\n')
	if int64(len(line)) > limit {
		clear(line)
		return nil, errors.New("remotessh: askpass message exceeds limit")
	}
	if err != nil && !errors.Is(err, io.EOF) {
		clear(line)
		return nil, err
	}
	if len(line) == 0 {
		return nil, io.EOF
	}
	return bytes.TrimRight(line, "\r\n"), nil
}

func randomHexToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	defer clear(buf)
	return hex.EncodeToString(buf), nil
}
