package lsp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

const fakeServerEnv = "HUNCROW_TEST_LSP_SERVER"
const fakeConfigurationResult = "workspace/configuration/result"
const fakeServerResponse = "server/response"

type fakeConfig struct {
	Transcript                    string
	Gate                          string
	Sync                          json.RawMessage
	Encoding                      PosEncoding
	DefinitionURI                 string
	Diagnostic                    *int
	ConfigurationItems            json.RawMessage    `json:",omitempty"`
	ConfigurationDuringInitialize bool               `json:",omitempty"`
	EnvironmentKeys               []string           `json:",omitempty"`
	Capabilities                  json.RawMessage    `json:",omitempty"`
	DocumentSymbols               json.RawMessage    `json:",omitempty"`
	References                    json.RawMessage    `json:",omitempty"`
	Implementation                json.RawMessage    `json:",omitempty"`
	ImplementationError           *rpcError          `json:",omitempty"`
	DocumentSymbolsGate           string             `json:",omitempty"`
	Formatting                    json.RawMessage    `json:",omitempty"`
	SemanticTokens                json.RawMessage    `json:",omitempty"`
	SemanticTokensError           *rpcError          `json:",omitempty"`
	FormattingGate                string             `json:",omitempty"`
	PullDiagnostics               []fakePullResponse `json:",omitempty"`
	CodeActions                   json.RawMessage    `json:",omitempty"`
	CodeActionGate                string             `json:",omitempty"`
	CodeActionResolve             json.RawMessage    `json:",omitempty"`
	ExecuteCommandResult          json.RawMessage    `json:",omitempty"`
	ExecuteCommandApplyEdit       json.RawMessage    `json:",omitempty"`
	InitializeEvents              []rpcMessage       `json:",omitempty"`
	QueryEvents                   [][]rpcMessage     `json:",omitempty"`
	ProbeMode                     string             `json:",omitempty"`
	CrashImmediately              bool
	CrashAfterFirst               bool
	CrashAt                       int
	CrashFirstOnly                bool
	IgnoreShutdown                bool
	ProxyDiagnostics              bool
	LongDiagnostic                bool
	ExpectedArguments             []string `json:",omitempty"`
}

type fakePullResponse struct {
	URI    string          `json:",omitempty"`
	Result json.RawMessage `json:",omitempty"`
	Error  *rpcError       `json:",omitempty"`
	Gate   string          `json:",omitempty"`
	Events []rpcMessage    `json:",omitempty"`
}

type fakeEvent struct {
	Method string          `json:"method"`
	PID    int             `json:"pid"`
	Time   time.Time       `json:"time"`
	Params json.RawMessage `json:"params,omitempty"`
}

func TestMain(m *testing.M) {
	if os.Getenv(fakeWSLProxyEnv) != "" {
		if err := runFakeWSLProxy(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if value := os.Getenv(fakeServerEnv); value != "" {
		var config fakeConfig
		err := json.Unmarshal([]byte(value), &config)
		if err == nil && config.ProbeMode == "hold-pipes" {
			for {
				time.Sleep(time.Hour)
			}
		}
		if err == nil && config.ProbeMode == "wsl-lookup" {
			err = runFakeWSLLookup()
		} else if err == nil {
			err = runFakeServer(config)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func copyTestExecutable(t *testing.T, path string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
}

func runFakeServer(config fakeConfig) error {
	if config.ExpectedArguments != nil && !slices.Equal(os.Args[1:], config.ExpectedArguments) {
		return errors.New("unexpected fake server arguments")
	}
	log, err := os.OpenFile(config.Transcript, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	info, err := log.Stat()
	if err != nil {
		return err
	}
	first := info.Size() == 0
	server := fakeServer{config: config, log: json.NewEncoder(log), wire: bufio.NewWriter(os.Stdout)}
	env, err := fakeEnvironment(config.EnvironmentKeys)
	if err != nil {
		return err
	}
	if err := server.record("start", env); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "fake server stderr")
	if config.LongDiagnostic {
		fmt.Fprintln(os.Stderr, strings.Repeat("x", maxStderrLine)+" last unauthenticated diagnostic")
	}
	if config.ProxyDiagnostics {
		if err := fakeProxyDiagnostics(); err != nil {
			return err
		}
	}
	if config.CrashImmediately || config.CrashAfterFirst && !first {
		return errors.New("intentional startup crash")
	}
	switch config.ProbeMode {
	case "banner":
		if _, err := fmt.Fprint(os.Stdout, "startup banner"); err != nil {
			return err
		}
	case "other-header":
		if _, err := fmt.Fprint(os.Stdout, "Content-Type: application/vscode-jsonrpc\r\n"); err != nil {
			return err
		}
	case "close-stdout":
		if err := os.Stdout.Close(); err != nil {
			return err
		}
	case "exit-with-child":
		if err := server.spawnPipeHolder(); err != nil {
			return err
		}
		return errors.New("intentional startup crash with child")
	}
	if !config.CrashFirstOnly || first {
		server.crashAt = config.CrashAt
	}
	input := bufio.NewReader(os.Stdin)
	for {
		frame, err := readFrame(input, nil)
		if err != nil {
			return err
		}
		var message rpcMessage
		if err := json.Unmarshal(frame, &message); err != nil {
			return err
		}
		if message.Method == "" && len(config.ConfigurationItems) != 0 {
			if message.Result == nil || message.Error != nil {
				return fmt.Errorf("configuration response %s: result=%s error=%v", message.ID, message.Result, message.Error)
			}
			if err := server.record(fakeConfigurationResult, message.Result); err != nil {
				return err
			}
			continue
		}
		if message.Method == "" && (len(config.InitializeEvents) != 0 || len(config.QueryEvents) != 0 || len(config.ExecuteCommandApplyEdit) != 0 || len(config.PullDiagnostics) != 0) {
			if err := server.record(fakeServerResponse, frame); err != nil {
				return err
			}
			if server.pendingExecID != nil && string(message.ID) == `"apply-edit-1"` {
				execID := server.pendingExecID
				server.pendingExecID = nil
				result := any(nil)
				if len(config.ExecuteCommandResult) != 0 {
					result = config.ExecuteCommandResult
				}
				if err := server.respond(execID, result); err != nil {
					return err
				}
			}
			continue
		}
		if err := server.record(message.Method, message.Params); err != nil {
			return err
		}
		if message.Method == "exit" && !config.IgnoreShutdown {
			return nil
		}
		if err := server.handle(message.Method, message.ID, message.Params); err != nil {
			return err
		}
		if config.ProbeMode == "reject" && message.Method == "initialize" {
			return nil
		}
	}
}

func fakeEnvironment(keys []string) (json.RawMessage, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok {
			values[key] = value
		}
	}
	return json.Marshal(values)
}

func fakeProxyDiagnostics() error {
	value := os.Getenv("http_proxy")
	endpoint, err := url.Parse(value)
	if err != nil {
		return errors.New("invalid proxy fixture endpoint")
	}
	if endpoint.User == nil {
		return nil
	}
	password, _ := endpoint.User.Password()
	// Exercise a secret spanning both read and retained-tail boundaries.
	fmt.Fprintln(os.Stderr, strings.Repeat("x", maxStderrLine-3)+password)
	fmt.Fprintln(os.Stderr, "endpoint:", value)
	fmt.Fprintln(os.Stderr, "encoded:", url.QueryEscape(password))
	padding := stderrTailSize - len("last proxy diagnostic\n") - len(password) + 2
	fmt.Fprintln(os.Stderr, "raw:", password+strings.Repeat("x", padding))
	fmt.Fprintln(os.Stderr, "last proxy diagnostic")
	return nil
}

type fakeServer struct {
	config        fakeConfig
	log           *json.Encoder
	wire          *bufio.Writer
	crashAt       int
	queries       int
	pullCount     int
	pullByURI     map[string]int
	pendingExecID json.RawMessage
}

func (s *fakeServer) record(method string, params json.RawMessage) error {
	return s.log.Encode(fakeEvent{Method: method, PID: os.Getpid(), Time: time.Now(), Params: params})
}

func (s *fakeServer) spawnPipeHolder() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(executable)
	cmd.Env = append(os.Environ(), fakeServerEnv+`={"ProbeMode":"hold-pipes"}`)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := json.RawMessage(fmt.Sprint(cmd.Process.Pid))
	if err := cmd.Process.Release(); err != nil {
		return err
	}
	return s.record("pipe-holder", pid)
}

func (s *fakeServer) handle(method string, id, raw json.RawMessage) error {
	var params struct {
		TextDocument struct{ URI string }
	}
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return err
		}
	}
	const completion = "textDocument/completion"
	const hover = "textDocument/hover"
	const definition = "textDocument/definition"
	const references = "textDocument/references"
	const implementation = "textDocument/implementation"
	const documentSymbols = "textDocument/documentSymbol"
	const formatting = "textDocument/formatting"
	const rangeFormatting = "textDocument/rangeFormatting"
	const codeAction = "textDocument/codeAction"
	const codeActionResolve = "codeAction/resolve"
	const executeCommand = "workspace/executeCommand"
	const pullDiagnostic = "textDocument/diagnostic"
	if slices.Contains([]string{completion, hover, definition, references, implementation, documentSymbols, formatting, rangeFormatting, codeAction, codeActionResolve, executeCommand}, method) {
		s.queries++
		if s.queries == s.crashAt {
			if s.config.ProxyDiagnostics {
				if err := fakeProxyDiagnostics(); err != nil {
					return err
				}
			}
			return errors.New("intentional request crash")
		}
		if s.queries <= len(s.config.QueryEvents) {
			if err := s.sendEvents(s.config.QueryEvents[s.queries-1]); err != nil {
				return err
			}
		}
	}
	switch method {
	case "initialize":
		return s.initialize(id)
	case "textDocument/didChange":
		return s.publishDiagnostics(params.TextDocument.URI)
	case completion:
		if err := s.requestConfiguration(fmt.Sprintf("configuration-%d", s.queries)); err != nil {
			return err
		}
		return s.respond(id, []map[string]any{{"label": "fake", "insertText": "fake()"}})
	case hover:
		return s.respond(id, map[string]any{"contents": map[string]string{"kind": "markdown", "value": "**fake**"}})
	case definition:
		uri := s.config.DefinitionURI
		if uri == "" {
			uri = params.TextDocument.URI
		}
		return s.respond(id, []map[string]any{{"uri": uri, "range": protocolRange{End: Position{Character: 1}}}})
	case references:
		return s.respond(id, s.config.References)
	case implementation:
		if s.config.ImplementationError != nil {
			return s.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": s.config.ImplementationError})
		}
		return s.respond(id, s.config.Implementation)
	case semanticTokensFullMethod, semanticTokensRangeMethod:
		if s.config.SemanticTokensError != nil {
			return s.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": s.config.SemanticTokensError})
		}
		return s.respond(id, s.config.SemanticTokens)
	case documentSymbols:
		if err := waitFakeGate(s.config.DocumentSymbolsGate); err != nil {
			return err
		}
		return s.respond(id, s.config.DocumentSymbols)
	case formatting, rangeFormatting:
		if err := waitFakeGate(s.config.FormattingGate); err != nil {
			return err
		}
		return s.respond(id, s.config.Formatting)
	case pullDiagnostic:
		return s.handlePullDiagnostic(id, params.TextDocument.URI)
	case codeAction:
		if err := waitFakeGate(s.config.CodeActionGate); err != nil {
			return err
		}
		if len(s.config.CodeActions) == 0 {
			return s.respond(id, nil)
		}
		return s.respond(id, s.config.CodeActions)
	case codeActionResolve:
		if len(s.config.CodeActionResolve) == 0 {
			return s.respond(id, raw)
		}
		return s.respond(id, s.config.CodeActionResolve)
	case executeCommand:
		if len(s.config.ExecuteCommandApplyEdit) != 0 {
			s.pendingExecID = slices.Clone(id)
			return s.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      "apply-edit-1",
				"method":  "workspace/applyEdit",
				"params":  s.config.ExecuteCommandApplyEdit,
			})
		}
		if len(s.config.ExecuteCommandResult) != 0 {
			return s.respond(id, s.config.ExecuteCommandResult)
		}
		return s.respond(id, nil)
	case "shutdown":
		if !s.config.IgnoreShutdown {
			return s.respond(id, nil)
		}
	}
	return nil
}

func (s *fakeServer) handlePullDiagnostic(id json.RawMessage, uri string) error {
	var chosen *fakePullResponse
	var matching []fakePullResponse
	for _, resp := range s.config.PullDiagnostics {
		if resp.URI != "" && resp.URI == uri {
			matching = append(matching, resp)
		}
	}
	if len(matching) > 0 {
		if s.pullByURI == nil {
			s.pullByURI = make(map[string]int)
		}
		idx := s.pullByURI[uri]
		s.pullByURI[uri] = idx + 1
		if idx >= len(matching) {
			idx = len(matching) - 1
		}
		chosen = &matching[idx]
	} else {
		var generic []fakePullResponse
		for _, resp := range s.config.PullDiagnostics {
			if resp.URI == "" {
				generic = append(generic, resp)
			}
		}
		if len(generic) > 0 {
			idx := s.pullCount
			s.pullCount++
			if idx >= len(generic) {
				idx = len(generic) - 1
			}
			chosen = &generic[idx]
		}
	}
	if chosen == nil {
		return s.respond(id, map[string]any{"kind": "full", "items": []any{}})
	}
	if err := waitFakeGate(chosen.Gate); err != nil {
		return err
	}
	if err := s.sendEvents(chosen.Events); err != nil {
		return err
	}
	if chosen.Error != nil {
		return s.send(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   chosen.Error,
		})
	}
	if len(chosen.Result) == 0 {
		return s.respond(id, map[string]any{"kind": "full", "items": []any{}})
	}
	return s.respond(id, chosen.Result)
}

func (s *fakeServer) initialize(id json.RawMessage) error {
	if s.config.ProbeMode == "reject" {
		message := "initialization rejected"
		if s.config.ProxyDiagnostics {
			message += ": " + os.Getenv("http_proxy")
		}
		return s.send(map[string]any{
			"jsonrpc": "2.0", "id": id, "error": &rpcError{Code: -32603, Message: message},
		})
	}
	if err := s.sendEvents(s.config.InitializeEvents); err != nil {
		return err
	}
	if err := waitFakeGate(s.config.Gate); err != nil {
		return err
	}
	sync := s.config.Sync
	if len(sync) == 0 || string(sync) == "null" {
		sync = json.RawMessage("2")
	}
	if s.config.ConfigurationDuringInitialize {
		if err := s.requestConfiguration("configuration-initialize"); err != nil {
			return err
		}
	}
	capabilities := any(map[string]any{"textDocumentSync": sync, "positionEncoding": s.config.Encoding})
	if len(s.config.Capabilities) != 0 {
		capabilities = s.config.Capabilities
	}
	return s.respond(id, map[string]any{
		"capabilities": capabilities,
		"serverInfo":   map[string]string{"name": "test", "version": "1.2.3"},
	})
}

func waitFakeGate(gate string) error {
	if gate == "" {
		return nil
	}
	for {
		if _, err := os.Stat(gate); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (s *fakeServer) requestConfiguration(id string) error {
	if items := s.config.ConfigurationItems; len(items) != 0 {
		return s.send(map[string]any{
			"jsonrpc": "2.0", "id": id, "method": "workspace/configuration",
			"params": map[string]json.RawMessage{"items": items},
		})
	}
	return nil
}

func (s *fakeServer) publishDiagnostics(uri string) error {
	if s.config.Diagnostic == nil {
		return nil
	}
	return s.send(map[string]any{
		"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics",
		"params": map[string]any{
			"uri": uri, "version": *s.config.Diagnostic,
			"diagnostics": []map[string]any{{
				"range":    protocolRange{Start: Position{Character: 1}, End: Position{Character: 3}},
				"severity": 2, "message": "fake diagnostic", "source": "test", "code": 42,
			}},
		},
	})
}

func (s *fakeServer) respond(id json.RawMessage, result any) error {
	return s.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *fakeServer) sendEvents(events []rpcMessage) error {
	for _, event := range events {
		if err := s.send(event); err != nil {
			return err
		}
	}
	return nil
}

func (s *fakeServer) send(message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	return writeFrame(s.wire, data)
}

func readFakeEvents(path string) ([]fakeEvent, error) {
	log, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer log.Close()
	decoder := json.NewDecoder(log)
	var events []fakeEvent
	for {
		var event fakeEvent
		err := decoder.Decode(&event)
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return events, nil
		}
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
}
