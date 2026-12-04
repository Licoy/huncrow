package agents

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/fsutil"
)

type fakeRemoteACPConn struct {
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stderrR *io.PipeReader
	stderrW *io.PipeWriter
	done    chan struct{}
	once    sync.Once
}

func (c *fakeRemoteACPConn) Stdin() io.WriteCloser { return c.stdinW }
func (c *fakeRemoteACPConn) Stdout() io.ReadCloser { return c.stdoutR }
func (c *fakeRemoteACPConn) Stderr() io.ReadCloser { return c.stderrR }
func (c *fakeRemoteACPConn) Wait() error           { <-c.done; return nil }
func (c *fakeRemoteACPConn) Kill() error {
	c.once.Do(func() {
		_ = c.stdinW.Close()
		_ = c.stdoutR.Close()
		_ = c.stderrW.Close()
		close(c.done)
	})
	return nil
}

type fakeRemoteHost struct {
	mu      sync.Mutex
	open    map[string]string
	applied map[string]string
	events  []Event
}

func (h *fakeRemoteHost) OpenDocument(path string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	text, ok := h.open[path]
	return text, ok
}

func (h *fakeRemoteHost) ApplyToOpenDocument(path, content string) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.open[path]; !ok {
		return false, nil
	}
	h.open[path] = content
	if h.applied == nil {
		h.applied = make(map[string]string)
	}
	h.applied[path] = content
	return true, nil
}

func (h *fakeRemoteHost) Event(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, ev)
}

type fakeRemoteAgentFS struct {
	mu    sync.Mutex
	files map[string]string
}

func (f *fakeRemoteAgentFS) ReadTextFile(_ context.Context, path string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[path], nil
}

func (f *fakeRemoteAgentFS) WriteTextFile(_ context.Context, path, content string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files == nil {
		f.files = make(map[string]string)
	}
	f.files[path] = content
	return nil
}

func TestRemoteServiceForwardsOpenBuffersAndRemoteFS(t *testing.T) {
	const remoteRoot = "/remote-only/repo"
	const openFile = remoteRoot + "/open.go"
	const diskFile = remoteRoot + "/disk.go"

	var readOpenResult, readDiskResult string

	starter := acp.ProcessStarterFunc(func(_ context.Context, _ acp.LaunchSpec) (acp.ProcessConn, error) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		errR, errW := io.Pipe()
		conn := &fakeRemoteACPConn{stdinW: inW, stdoutR: outR, stderrR: errR, stderrW: errW, done: make(chan struct{})}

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
							"agentInfo":       map[string]any{"name": "remote-codex"},
						},
					})
				case "session/new":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"sessionId": "rs1"},
					})
				case "session/prompt":
					// 1. Read open editor buffer (must hit Host.OpenDocument, not RemoteFS)
					send(map[string]any{
						"jsonrpc": "2.0", "id": 10, "method": "fs/read_text_file",
						"params": map[string]any{"sessionId": "rs1", "path": openFile},
					})
					if sc.Scan() {
						var r struct{ Result struct{ Content string } }
						_ = json.Unmarshal(sc.Bytes(), &r)
						readOpenResult = r.Result.Content
					}
					// 2. Write open editor buffer (must route through Host.ApplyToOpenDocument)
					send(map[string]any{
						"jsonrpc": "2.0", "id": 11, "method": "fs/write_text_file",
						"params": map[string]any{"sessionId": "rs1", "path": openFile, "content": "edited in buffer"},
					})
					_ = sc.Scan()

					// 3. Read closed remote disk file (falls through to RemoteFS)
					send(map[string]any{
						"jsonrpc": "2.0", "id": 12, "method": "fs/read_text_file",
						"params": map[string]any{"sessionId": "rs1", "path": diskFile},
					})
					if sc.Scan() {
						var r struct{ Result struct{ Content string } }
						_ = json.Unmarshal(sc.Bytes(), &r)
						readDiskResult = r.Result.Content
					}
					// 4. Write closed remote disk file (falls through to RemoteFS)
					send(map[string]any{
						"jsonrpc": "2.0", "id": 13, "method": "fs/write_text_file",
						"params": map[string]any{"sessionId": "rs1", "path": diskFile, "content": "edited on remote disk"},
					})
					_ = sc.Scan()

					send(map[string]any{
						"jsonrpc": "2.0", "id": msg.ID,
						"result": map[string]any{"stopReason": "end_turn"},
					})
				}
			}
		}()
		return conn, nil
	})

	host := &fakeRemoteHost{open: map[string]string{openFile: "unsaved editor buffer"}}
	rfs := &fakeRemoteAgentFS{files: map[string]string{diskFile: "remote disk contents"}}

	svc := NewService(ServiceOptions{
		Client:        acp.ClientInfo{Name: "huncrow"},
		Host:          host,
		RemoteStarter: starter,
		RemoteStyle:   fsutil.POSIXStyle(),
		RemoteFS:      rfs,
	})
	defer svc.Shutdown()

	agent := Agent{
		ID:     "remote-agent",
		Status: Ready,
		Launch: LaunchCommand{Command: "remote-agent"},
	}
	chat, err := svc.Open(t.Context(), agent, Workspace{Root: remoteRoot})
	if err != nil {
		t.Fatalf("Open remote chat: %v", err)
	}
	reason, err := svc.Prompt(t.Context(), chat.ID, []acp.ContentBlock{acp.TextBlock("edit files")})
	if err != nil || reason != acp.StopEndTurn {
		t.Fatalf("Prompt: reason=%q err=%v", reason, err)
	}

	if readOpenResult != "unsaved editor buffer" {
		t.Fatalf("open file read = %q, want unsaved editor buffer", readOpenResult)
	}
	if readDiskResult != "remote disk contents" {
		t.Fatalf("disk file read = %q, want remote disk contents", readDiskResult)
	}
	if host.applied[openFile] != "edited in buffer" {
		t.Fatalf("Host.ApplyToOpenDocument did not receive open file edit: %+v", host.applied)
	}
	if _, wroteOpenToDisk := rfs.files[openFile]; wroteOpenToDisk {
		t.Fatal("open file edit should have stayed in Host buffer, not RemoteFS")
	}
	if rfs.files[diskFile] != "edited on remote disk" {
		t.Fatalf("RemoteFS did not receive closed file write: %+v", rfs.files)
	}
}
