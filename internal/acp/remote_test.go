package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
)

type fakeProcessConn struct {
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stderrR *io.PipeReader
	stderrW *io.PipeWriter
	done    chan struct{}
	once    sync.Once
}

func (c *fakeProcessConn) Stdin() io.WriteCloser { return c.stdinW }
func (c *fakeProcessConn) Stdout() io.ReadCloser { return c.stdoutR }
func (c *fakeProcessConn) Stderr() io.ReadCloser { return c.stderrR }
func (c *fakeProcessConn) Wait() error {
	<-c.done
	return nil
}
func (c *fakeProcessConn) Kill() error {
	c.once.Do(func() {
		_ = c.stdinW.Close()
		_ = c.stdoutR.Close()
		_ = c.stderrW.Close()
		close(c.done)
	})
	return nil
}

type remoteCallbackClient struct {
	mu      sync.Mutex
	reads   []string
	writes  map[string]string
	updates []SessionNotification
}

func (c *remoteCallbackClient) ReadTextFile(_ context.Context, req ReadTextFileRequest) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads = append(c.reads, req.Path)
	return "remote content", nil
}

func (c *remoteCallbackClient) WriteTextFile(_ context.Context, req WriteTextFileRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.writes == nil {
		c.writes = make(map[string]string)
	}
	c.writes[req.Path] = req.Content
	return nil
}

func (c *remoteCallbackClient) RequestPermission(context.Context, PermissionRequest) (PermissionOutcome, error) {
	return PermissionOutcome{Cancelled: true}, nil
}

func (c *remoteCallbackClient) SessionUpdate(n SessionNotification) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.updates = append(c.updates, n)
}

func TestStartWithProcessStarterAndRemotePathStyle(t *testing.T) {
	// Uses a purely virtual POSIX root that does not exist on the local machine.
	const remoteRoot = "/nonexistent-remote-host/workspace"

	var readRespErr, outsideRespErr *RPCError
	var readRespContent string

	starter := ProcessStarterFunc(func(_ context.Context, spec LaunchSpec) (ProcessConn, error) {
		if spec.Dir != remoteRoot {
			t.Errorf("spec.Dir = %q, want %q", spec.Dir, remoteRoot)
		}
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		errR, errW := io.Pipe()
		conn := &fakeProcessConn{stdinW: inW, stdoutR: outR, stderrR: errR, stderrW: errW, done: make(chan struct{})}

		go func() {
			defer func() {
				_ = outW.Close()
				_ = errW.Close()
				_ = conn.Kill()
			}()
			sc := bufio.NewScanner(inR)
			send := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = outW.Write(append(b, '\n'))
			}
			for sc.Scan() {
				var msg struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Result json.RawMessage `json:"result"`
					Error  *RPCError       `json:"error"`
				}
				if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
					continue
				}
				switch msg.Method {
				case "initialize":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"protocolVersion": 1,
							"agentInfo":       map[string]any{"name": "fake-remote-acp"},
						},
					})
				case "session/new":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"sessionId": "s1"},
					})
				case "session/prompt":
					// Trigger in-root read, in-root write, and outside-root read before finishing turn.
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      100,
						"method":  "fs/read_text_file",
						"params":  map[string]any{"sessionId": "s1", "path": remoteRoot + "/src/../src/main.go"},
					})
					if sc.Scan() {
						var r struct {
							Result struct{ Content string } `json:"result"`
							Error  *RPCError                `json:"error"`
						}
						_ = json.Unmarshal(sc.Bytes(), &r)
						readRespContent = r.Result.Content
						readRespErr = r.Error
					}
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      101,
						"method":  "fs/write_text_file",
						"params":  map[string]any{"sessionId": "s1", "path": remoteRoot + "/out.txt", "content": "written"},
					})
					if sc.Scan() {
						// consume write ack
					}
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      102,
						"method":  "fs/read_text_file",
						"params":  map[string]any{"sessionId": "s1", "path": "/etc/passwd"},
					})
					if sc.Scan() {
						var r struct {
							Error *RPCError `json:"error"`
						}
						_ = json.Unmarshal(sc.Bytes(), &r)
						outsideRespErr = r.Error
					}
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"stopReason": "end_turn"},
					})
				}
			}
		}()
		return conn, nil
	})

	client := &remoteCallbackClient{}
	conn, err := Start(t.Context(), LaunchSpec{Command: "remote-agent", Dir: remoteRoot}, ClientInfo{Name: "huncrow"}, client,
		WithProcessStarter(starter),
		WithRoots([]string{remoteRoot}),
		WithRemotePathStyle(fsutil.POSIXStyle()),
	)
	if err != nil {
		t.Fatalf("Start remote ACP: %v", err)
	}
	defer conn.Close()

	state, err := conn.NewSession(t.Context(), NewSessionRequest{CWD: remoteRoot})
	if err != nil || state.SessionID != "s1" {
		t.Fatalf("NewSession: state=%+v err=%v", state, err)
	}
	reason, err := conn.Prompt(t.Context(), "s1", []ContentBlock{TextBlock("hi")})
	if err != nil || reason != StopEndTurn {
		t.Fatalf("Prompt: reason=%q err=%v", reason, err)
	}
	if readRespErr != nil || readRespContent != "remote content" {
		t.Fatalf("in-root read failed: content=%q err=%v", readRespContent, readRespErr)
	}
	if outsideRespErr == nil || outsideRespErr.Code != -32602 {
		t.Fatalf("expected outside-root rejection -32602, got %+v", outsideRespErr)
	}
	if client.writes[remoteRoot+"/out.txt"] != "written" {
		t.Fatalf("unexpected writes: %+v", client.writes)
	}
	if len(client.reads) != 1 || client.reads[0] != remoteRoot+"/src/main.go" {
		t.Fatalf("expected cleaned POSIX read path, got %+v", client.reads)
	}
}
