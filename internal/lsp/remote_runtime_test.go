package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/netproxy"
)

type fakeRemoteProcessConn struct {
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stderrR *io.PipeReader
	stderrW *io.PipeWriter
	done    chan struct{}
	once    sync.Once
}

func (c *fakeRemoteProcessConn) Stdin() io.WriteCloser     { return c.stdinW }
func (c *fakeRemoteProcessConn) Stdout() io.ReadCloser     { return c.stdoutR }
func (c *fakeRemoteProcessConn) Stderr() io.ReadCloser     { return c.stderrR }
func (c *fakeRemoteProcessConn) Redact(text string) string { return text }
func (c *fakeRemoteProcessConn) Wait() error {
	<-c.done
	return nil
}
func (c *fakeRemoteProcessConn) Kill() error {
	c.once.Do(func() {
		_ = c.stdinW.Close()
		_ = c.stdoutR.Close()
		_ = c.stderrW.Close()
		close(c.done)
	})
	return nil
}

type fakeRemoteRuntime struct {
	mu           sync.Mutex
	files        map[string][]byte
	initParams   map[string]any
	readTargets  []string
	openedURIs   []string
	changedTexts []string
}

func (r *fakeRemoteRuntime) LookCommand(_ context.Context, _ []string, command string) (string, error) {
	return "/usr/local/bin/" + command, nil
}

func (r *fakeRemoteRuntime) FindServerRoot(_ context.Context, workspaceRoot string, _ []string) (string, error) {
	return workspaceRoot, nil
}

func (r *fakeRemoteRuntime) ReadTargetFile(_ context.Context, path string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.readTargets = append(r.readTargets, path)
	data, ok := r.files[path]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return data, nil
}

func (r *fakeRemoteRuntime) FileURI(p string) string           { return POSIXFileURI(p) }
func (r *fakeRemoteRuntime) URIPath(raw string) (string, bool) { return ParsePOSIXFileURI(raw) }
func (r *fakeRemoteRuntime) PathStyle() fsutil.PathStyle       { return fsutil.POSIXStyle() }
func (r *fakeRemoteRuntime) IsRemote() bool                    { return true }

func (r *fakeRemoteRuntime) StartProcess(_ context.Context, _ ServerSpec, _ string, _ []string, _ *netproxy.Service) (ProcessConn, error) {
	cInR, cInW := io.Pipe()
	cOutR, cOutW := io.Pipe()
	cErrR, cErrW := io.Pipe()
	conn := &fakeRemoteProcessConn{
		stdinW:  cInW,
		stdoutR: cOutR,
		stderrR: cErrR,
		stderrW: cErrW,
		done:    make(chan struct{}),
	}

	go func() {
		defer func() {
			_ = cOutW.Close()
			_ = cErrW.Close()
			_ = conn.Kill()
		}()
		br := bufio.NewReader(cInR)
		bw := bufio.NewWriter(cOutW)
		for {
			raw, err := readFrame(br, nil)
			if err != nil {
				return
			}
			var msg struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(raw, &msg); err != nil {
				continue
			}
			send := func(v any) {
				b, _ := json.Marshal(v)
				_ = writeFrame(bw, b)
				_ = bw.Flush()
			}
			switch msg.Method {
			case "initialize":
				var params map[string]any
				_ = json.Unmarshal(msg.Params, &params)
				r.mu.Lock()
				r.initParams = params
				r.mu.Unlock()
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": map[string]any{
						"serverInfo": map[string]any{"name": "fake-remote-lsp", "version": "1.0.0"},
						"capabilities": map[string]any{
							"positionEncoding":   "utf-8",
							"textDocumentSync":   map[string]any{"openClose": true, "change": 1},
							"hoverProvider":      true,
							"definitionProvider": true,
						},
					},
				})
			case "textDocument/didOpen":
				var p struct {
					TextDocument struct {
						URI     string `json:"uri"`
						Version int    `json:"version"`
					} `json:"textDocument"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				r.mu.Lock()
				r.openedURIs = append(r.openedURIs, p.TextDocument.URI)
				r.mu.Unlock()
				send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "textDocument/publishDiagnostics",
					"params": map[string]any{
						"uri":     p.TextDocument.URI,
						"version": p.TextDocument.Version,
						"diagnostics": []map[string]any{{
							"range": map[string]any{
								"start": map[string]int{"line": 0, "character": 0},
								"end":   map[string]int{"line": 0, "character": 7},
							},
							"severity": 2,
							"message":  "remote warning",
						}},
					},
				})
			case "textDocument/didChange":
				var p struct {
					ContentChanges []struct {
						Text string `json:"text"`
					} `json:"contentChanges"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				if len(p.ContentChanges) > 0 {
					r.mu.Lock()
					r.changedTexts = append(r.changedTexts, p.ContentChanges[0].Text)
					r.mu.Unlock()
				}
			case "textDocument/hover":
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": map[string]any{
						"contents": map[string]any{"kind": "markdown", "value": "remote hover docs"},
					},
				})
			case "textDocument/definition":
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": map[string]any{
						"uri": POSIXFileURI("/usr/local/go/src/fmt/print.go"),
						"range": map[string]any{
							"start": map[string]int{"line": 1, "character": 5},
							"end":   map[string]int{"line": 1, "character": 12},
						},
					},
				})
			case "shutdown":
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
			case "exit":
				return
			}
		}
	}()
	return conn, nil
}

func TestRemoteRuntimeLifecycleDiagnosticsHoverDefinitionAndProbe(t *testing.T) {
	rt := &fakeRemoteRuntime{
		files: map[string][]byte{
			"/usr/local/go/src/fmt/print.go": []byte("package fmt\nfunc Println() {}\n"),
		},
	}
	spec := ServerSpec{
		Name:      "gopls",
		Languages: []string{"go"},
		Command:   []string{"gopls"},
	}

	// ProbeWithOptions uses Runtime without creating a local tempdir.
	probeRes, err := ProbeWithOptions(t.Context(), ProbeOptions{
		Spec:    spec,
		Root:    "/home/alice/repo",
		Runtime: rt,
	})
	if err != nil {
		t.Fatalf("ProbeWithOptions remote: %v", err)
	}
	if probeRes.ServerName != "fake-remote-lsp" || probeRes.Executable != "/usr/local/bin/gopls" {
		t.Fatalf("unexpected probe result: %+v", probeRes)
	}

	// Manager with remote Runtime.
	m := NewManagerWithRuntime("/home/alice/repo", nil, []ServerSpec{spec}, rt)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := m.Shutdown(ctx); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
	}()

	diagCh := make(chan []Diagnostic, 4)
	m.OnDiagnostics(func(path string, _ int, diags []Diagnostic) {
		if path == "/home/alice/repo/main.go" && len(diags) > 0 {
			diagCh <- diags
		}
	})

	m.Open("/home/alice/repo/main.go", "go", 1, "package main\nfunc main() { fmt.Println() }\n")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// Wait for remote diagnostics.
	select {
	case diags := <-diagCh:
		if diags[0].Message != "remote warning" {
			t.Fatalf("unexpected diagnostic: %+v", diags[0])
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for remote diagnostics")
	}

	// Verify initialize sent processId: nil and POSIX file:// URI.
	rt.mu.Lock()
	initPID, hasPID := rt.initParams["processId"]
	rootURI, _ := rt.initParams["rootUri"].(string)
	rt.mu.Unlock()
	if !hasPID || initPID != nil {
		t.Fatalf("remote initialize processId = %#v (present=%v), want nil", initPID, hasPID)
	}
	if rootURI != "file:///home/alice/repo" {
		t.Fatalf("remote rootUri = %q, want file:///home/alice/repo", rootURI)
	}

	// Change document.
	m.Change("/home/alice/repo/main.go", 2, nil, "package main\nfunc main() { fmt.Println(\"hi\") }\n")

	// Hover.
	hover, err := m.Hover(ctx, "/home/alice/repo/main.go", 15)
	if err != nil {
		t.Fatalf("Hover: %v", err)
	}
	if hover == nil || hover.Contents != "remote hover docs" {
		t.Fatalf("unexpected hover: %+v", hover)
	}

	// Definition pointing to remote external stdlib file (must use rt.ReadTargetFile, never os.ReadFile).
	locs, err := m.Definition(ctx, "/home/alice/repo/main.go", 20)
	if err != nil {
		t.Fatalf("Definition: %v", err)
	}
	if len(locs) != 1 || locs[0].Path != "/usr/local/go/src/fmt/print.go" || locs[0].Range != (Range{Start: 17, End: 24}) {
		t.Fatalf("unexpected definition locations: %+v", locs)
	}

	rt.mu.Lock()
	targets := append([]string(nil), rt.readTargets...)
	rt.mu.Unlock()
	if len(targets) != 1 || targets[0] != "/usr/local/go/src/fmt/print.go" {
		t.Fatalf("ReadTargetFile calls = %v", targets)
	}

	// Non-existent remote target must return error from rt.ReadTargetFile without local fallback.
	if _, err := m.targetTextContext(ctx, "/etc/passwd"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected fs.ErrNotExist from fake remote runtime (no local fallback), got %v", err)
	}
}
