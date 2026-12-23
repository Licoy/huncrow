package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func hasToastContaining(w *Workbench, substr string) bool {
	for _, ts := range w.toasts {
		if strings.Contains(ts.Title, substr) {
			return true
		}
	}
	return false
}

func startPhase3TCPEchoServer(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp echo: %v", err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				_, _ = io.Copy(c, c)
				if tc, ok := c.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
			}(conn)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	return ln.Addr().(*net.TCPAddr).Port
}

func TestRemoteSSHPhase3PortForwardDialogAndTunnel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration test requires Unix host")
	}

	echoPort := startPhase3TCPEchoServer(t)
	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r
	}
	projDir := filepath.Join(base, "pfproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	w, drain := openPhase2RemoteWorkbench(t, filepath.Join(base, "userdata"), "pfbox", projDir, nil)

	// Open Port Forwarding modal via the action table entrypoint.
	w.run(actionRemoteSSHPortForward)
	if !w.remote.ports.open {
		t.Fatal("actionRemoteSSHPortForward did not open port forwarding dialog")
	}
	if !w.hasModalDialog() {
		t.Fatal("hasModalDialog() = false while port forwarding dialog is open")
	}

	// Render empty dialog in both Light and Dark themes.
	for _, mode := range []theme.Mode{theme.ModeLight, theme.ModeDark} {
		w.mode = mode
		tt := ui.NewTester(w.View, 1100, 720)
		tt.Frame()
		tt.Frame()
		if _, ok := tt.AccessByRole(ui.RoleDialog, locales.RemotePortForwardTitle()); !ok {
			t.Fatalf("missing port forward dialog role in mode=%v", mode)
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, locales.RemotePortForwardAdd()); !ok {
			t.Fatalf("missing Forward Port button in mode=%v", mode)
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, locales.RemotePortForwardListeningRefresh()); !ok {
			t.Fatalf("missing Refresh Listening Ports button in mode=%v", mode)
		}
	}

	// Invalid port validation shows inline error without creating a forward.
	w.remote.ports.remotePortInput = "99999"
	w.submitRemotePortForwardForm()
	if w.remote.ports.errMsg != locales.RemotePortForwardInvalidPort() {
		t.Fatalf("invalid remote port errMsg = %q, want %q", w.remote.ports.errMsg, locales.RemotePortForwardInvalidPort())
	}

	// Forward the loopback echo server with empty local port (same/auto fallback).
	w.remote.ports.remotePortInput = strconv.Itoa(echoPort)
	w.remote.ports.localPortInput = ""
	w.remote.ports.remoteHostInput = "127.0.0.1"
	w.submitRemotePortForwardForm()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return !w.remote.ports.forwarding && w.remoteSSHPortForwardCount() == 1
	}, "port forward established")

	if w.remote.ports.errMsg != "" {
		t.Fatalf("unexpected port forward error: %q", w.remote.ports.errMsg)
	}
	forwards := w.remote.session.PortForwards().List()
	if len(forwards) != 1 {
		t.Fatalf("PortForwards().List() = %+v, want 1", forwards)
	}
	fwd := forwards[0]
	if fwd.RemotePort != echoPort || fwd.RemoteHost != "127.0.0.1" {
		t.Fatalf("forward info = %+v, want 127.0.0.1:%d", fwd, echoPort)
	}

	// Verify status bar tooltip and badge reflect the active forward count.
	tip := w.remoteSSHTooltip("pfbox")
	if !strings.Contains(tip, locales.RemotePortForwardCountBadge(1)) {
		t.Fatalf("remoteSSHTooltip() = %q, want active count badge %q", tip, locales.RemotePortForwardCountBadge(1))
	}

	// Real TCP echo roundtrip through the forwarded local listener over huncrow-remote stdio.
	conn, err := net.DialTimeout("tcp", fwd.LocalAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial forwarded port %s: %v", fwd.LocalAddr, err)
	}
	payload := "huncrow-phase3-tunnel-ok"
	if _, err := conn.Write([]byte(payload)); err != nil {
		_ = conn.Close()
		t.Fatalf("write tunnel: %v", err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	gotBytes, err := io.ReadAll(conn)
	_ = conn.Close()
	if err != nil {
		t.Fatalf("read tunnel: %v", err)
	}
	if string(gotBytes) != payload {
		t.Fatalf("tunnel echo = %q, want %q", string(gotBytes), payload)
	}

	// Verify active forward row actions (Open in Browser, Copy Local Address, Stop) in Light & Dark.
	for _, mode := range []theme.Mode{theme.ModeLight, theme.ModeDark} {
		w.mode = mode
		tt := ui.NewTester(w.View, 1100, 720)
		tt.Frame()
		tt.Frame()
		openBtn, ok := tt.AccessByRole(ui.RoleButton, locales.RemotePortForwardOpenBrowser())
		if !ok {
			t.Fatalf("missing active forward action button %q in mode=%v", locales.RemotePortForwardOpenBrowser(), mode)
		}
		copyBtn, ok := tt.AccessByRole(ui.RoleButton, locales.RemotePortForwardCopyAddr())
		if !ok {
			t.Fatalf("missing active forward action button %q in mode=%v", locales.RemotePortForwardCopyAddr(), mode)
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, locales.RemotePortForwardStop()); !ok {
			t.Fatalf("missing active forward action button %q in mode=%v", locales.RemotePortForwardStop(), mode)
		}
		if mode == theme.ModeDark {
			tt.ClickAt(openBtn.Bounds.X+openBtn.Bounds.W/2, openBtn.Bounds.Y+openBtn.Bounds.H/2)
			tt.Frame()
			tt.ClickAt(copyBtn.Bounds.X+copyBtn.Bounds.W/2, copyBtn.Bounds.Y+copyBtn.Bounds.H/2)
			tt.Frame()
			if got := tt.OpenedURLs(); len(got) != 1 || got[0] != "http://"+fwd.LocalAddr {
				t.Fatalf("OpenedURLs() = %q, want [%q]", got, "http://"+fwd.LocalAddr)
			}
			if got := tt.Clipboard(); got != fwd.LocalAddr {
				t.Fatalf("Clipboard() = %q, want %q", got, fwd.LocalAddr)
			}
		}
	}

	// Verify findForwardedListeningPort matches listening wildcard 0.0.0.0 and 127.0.0.1.
	if _, ok := findForwardedListeningPort(forwards, remoteproto.ListeningPortDTO{Host: "0.0.0.0", Port: uint16(echoPort), Protocol: "tcp"}); !ok {
		t.Fatal("findForwardedListeningPort did not match forwarded wildcard listening port")
	}

	// Stop the forward and verify listener closes cleanly.
	w.stopRemotePortForward(fwd.ID)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.remoteSSHPortForwardCount() == 0 && !w.remote.ports.stopping[fwd.ID]
	}, "port forward stopped")

	if c2, dialErr := net.DialTimeout("tcp", fwd.LocalAddr, 200*time.Millisecond); dialErr == nil {
		_ = c2.Close()
		t.Fatalf("expected stopped local forward %s to refuse connections", fwd.LocalAddr)
	}
}

const phase3FakeACPSrc = `package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

func send(v any) {
	b, _ := json.Marshal(v)
	fmt.Fprintln(os.Stdout, string(b))
}

func main() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	cwd := ""
	for sc.Scan() {
		var msg struct {
			ID     json.RawMessage ` + "`json:\"id\"`" + `
			Method string          ` + "`json:\"method\"`" + `
			Params json.RawMessage ` + "`json:\"params\"`" + `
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
					"agentInfo":       map[string]any{"name": "fake-remote-acp", "version": "1.0.0"},
				},
			})
		case "session/new":
			var p struct {
				Cwd string ` + "`json:\"cwd\"`" + `
			}
			_ = json.Unmarshal(msg.Params, &p)
			cwd = p.Cwd
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"sessionId": "remote-sess-1"},
			})
		case "session/prompt":
			openPath := filepath.ToSlash(filepath.Join(cwd, "open.go"))
			closedPath := filepath.ToSlash(filepath.Join(cwd, "closed.txt"))
			createdPath := filepath.ToSlash(filepath.Join(cwd, "sub", "created.txt"))

			// 1. Read open editor buffer via Host.OpenDocument.
			send(map[string]any{
				"jsonrpc": "2.0", "id": 100, "method": "fs/read_text_file",
				"params": map[string]any{"sessionId": "remote-sess-1", "path": openPath},
			})
			var openContent string
			if sc.Scan() {
				var r struct {
					Result struct {
						Content string ` + "`json:\"content\"`" + `
					} ` + "`json:\"result\"`" + `
				}
				_ = json.Unmarshal(sc.Bytes(), &r)
				openContent = r.Result.Content
			}

			// 2. Write open editor buffer via Host.ApplyToOpenDocument.
			send(map[string]any{
				"jsonrpc": "2.0", "id": 101, "method": "fs/write_text_file",
				"params": map[string]any{"sessionId": "remote-sess-1", "path": openPath, "content": "updated by remote acp\n"},
			})
			_ = sc.Scan()

			// 3. Read closed remote disk file via RemoteFS.
			send(map[string]any{
				"jsonrpc": "2.0", "id": 102, "method": "fs/read_text_file",
				"params": map[string]any{"sessionId": "remote-sess-1", "path": closedPath},
			})
			var closedContent string
			if sc.Scan() {
				var r struct {
					Result struct {
						Content string ` + "`json:\"content\"`" + `
					} ` + "`json:\"result\"`" + `
				}
				_ = json.Unmarshal(sc.Bytes(), &r)
				closedContent = r.Result.Content
			}

			// 4. Write new unopened remote file via RemoteFS.
			send(map[string]any{
				"jsonrpc": "2.0", "id": 103, "method": "fs/write_text_file",
				"params": map[string]any{"sessionId": "remote-sess-1", "path": createdPath, "content": "written via remote fs\n"},
			})
			_ = sc.Scan()

			reply := fmt.Sprintf("REMOTE_ACP_DONE open=%q closed=%q", openContent, closedContent)
			send(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "remote-sess-1",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": reply},
					},
				},
			})
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"stopReason": "end_turn"},
			})
		}
	}
}
`

func TestRemoteSSHPhase3RemoteACPAndRestrictedMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration test requires Unix host")
	}

	fakeBin := buildPhase2HelperBin(t, "fake-remote-acp", phase3FakeACPSrc)
	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r
	}
	userData := filepath.Join(base, "userdata")
	projDir := filepath.Join(base, "acpproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	openDisk := filepath.Join(projDir, "open.go")
	closedDisk := filepath.Join(projDir, "closed.txt")
	if err := os.WriteFile(openDisk, []byte("original on disk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(closedDisk, []byte("closed remote file\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, drain := openPhase2RemoteWorkbench(t, userData, "acpbox", projDir, func(wb *Workbench) {
		wb.set.AIEnabled = true
		wb.set.AIDefaultAgent = "fake-remote"
		wb.set.AIAgents = map[string]settings.AIAgent{
			"fake-remote": {
				Name:    "Fake Remote ACP",
				Command: []string{"fake-remote-acp"},
			},
		}
		wb.remote.acpEnv = []string{"PATH=" + filepath.Dir(fakeBin) + string(os.PathListSeparator) + os.Getenv("PATH")}
	})

	// 1. Restricted Mode: remote ACP must be blocked before workspace trust.
	if w.aiCanConnect() {
		t.Fatal("aiCanConnect() = true on untrusted remote workspace, want false")
	}
	w.detectAIAgents()
	drain()
	if w.aiAgents.loaded || w.aiAgents.detecting {
		t.Fatalf("detectAIAgents ran on untrusted remote workspace: loaded=%v detecting=%v", w.aiAgents.loaded, w.aiAgents.detecting)
	}
	w.aiOpen = true
	for _, mode := range []theme.Mode{theme.ModeLight, theme.ModeDark} {
		w.mode = mode
		tt := ui.NewTester(w.View, 1200, 760)
		tt.Frame()
		tt.Frame()
		if _, ok := tt.AccessByRole(ui.RoleButton, locales.AiManageTrust()); !ok {
			t.Fatalf("restricted remote AI panel missing Manage Trust button in mode=%v", mode)
		}
	}

	// 2. Trust remote workspace: remote ACP detection resolves fake-remote-acp via ACPDetector (no local lspinstall).
	trustRemoteWorkbenchViaUI(t, w, drain)
	if !w.aiCanConnect() {
		t.Fatal("aiCanConnect() = false after trusting remote workspace")
	}
	w.detectAIAgents()
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return w.aiAgents.loaded && !w.aiAgents.detecting
	}, "remote ACP agent detection")

	agent, ok := aiFindAgent(w.aiAgents.agents, "fake-remote")
	if !ok || agent.Status != agents.Ready {
		t.Fatalf("remote detected fake-remote = (%+v, %v), want Ready", agent, ok)
	}
	if agent.Launch.Command != fakeBin {
		t.Fatalf("remote agent Launch.Command = %q, want %q", agent.Launch.Command, fakeBin)
	}

	// Open open.go in editor tab with UNSAVED edits.
	openPOSIX := fsutil.POSIXStyle().Join(w.ws.Root(), "open.go")
	tab := w.openFile(openPOSIX, false)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return tab.kind == kindText && tab.st != nil }, "open.go loaded")
	tab.st.Buffer.Edit(editor.Edit{Start: 0, End: tab.st.Buffer.Len(), Text: "unsaved editor buffer\n"})

	// Wait for auto-connected chat or explicitly select agent.
	if w.ai.chat == nil {
		w.aiSelectAgent("fake-remote")
	}
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return w.ai.chat != nil && w.ai.chat.status == aiChatReady
	}, "remote ACP chat ready")

	// Render trusted remote AI panel in Light & Dark themes.
	for _, mode := range []theme.Mode{theme.ModeLight, theme.ModeDark} {
		w.mode = mode
		tt := ui.NewTester(w.View, 1200, 760)
		tt.Frame()
		tt.Frame()
	}

	// Send prompt exercising open-buffer read/write + RemoteFS read/write.
	if !w.aiSend("verify remote acp roundtrip") {
		t.Fatal("aiSend returned false")
	}
	waitRemoteUntil(t, drain, 15*time.Second, func() bool {
		return w.ai.chat != nil && w.ai.chat.status == aiChatReady && w.ai.chat.sentCount == 1
	}, "remote ACP prompt finished")

	// Verify open buffer was edited in memory without mutating on-disk open.go.
	if got := tab.st.Buffer.String(); got != "updated by remote acp\n" {
		t.Fatalf("open editor buffer = %q, want %q", got, "updated by remote acp\n")
	}
	if diskBytes, err := os.ReadFile(openDisk); err != nil || string(diskBytes) != "original on disk\n" {
		t.Fatalf("on-disk open.go = (%q, %v), expected untouched original on disk", string(diskBytes), err)
	}

	// Verify unopened remote file was created through RemoteFS.
	createdBytes, err := os.ReadFile(filepath.Join(projDir, "sub", "created.txt"))
	if err != nil {
		t.Fatalf("read remote created.txt: %v", err)
	}
	if string(createdBytes) != "written via remote fs\n" {
		t.Fatalf("created.txt = %q, want %q", string(createdBytes), "written via remote fs\n")
	}

	// Verify transcript recorded both the unsaved open-buffer content and closed remote file content.
	var transcriptText strings.Builder
	for _, e := range w.ai.chat.transcript.Entries {
		transcriptText.WriteString(e.Text)
	}
	if !strings.Contains(transcriptText.String(), "REMOTE_ACP_DONE") ||
		!strings.Contains(transcriptText.String(), "unsaved editor buffer") ||
		!strings.Contains(transcriptText.String(), "closed remote file") {
		t.Fatalf("unexpected remote ACP transcript: %q", transcriptText.String())
	}

	// Verify Test Connection runs via remote ACPStarter.
	w.startAITestConnection(agent)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		ts := w.aiAgents.tests[agent.ID]
		return ts != nil && !ts.running
	}, "remote ACP test connection")
	if ts := w.aiAgents.tests[agent.ID]; ts == nil || ts.info == nil || ts.errText != "" {
		t.Fatalf("remote ACP test connection failed: %+v", ts)
	}

	// 3. Revoke trust: immediately closes chat and blocks remote ACP again.
	w.revokeWorkspaceTrust()
	if w.aiCanConnect() {
		t.Fatal("aiCanConnect() = true after revoking remote trust")
	}
	if w.ai.chat != nil {
		t.Fatal("revokeWorkspaceTrust left remote ACP chat active")
	}
}

func TestRemoteSSHPhase3CustomAPIProviderCommitMsg(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration test requires Unix host")
	}

	var receivedPrompt strings.Builder
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		receivedPrompt.Write(body)
		rw.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rw).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message":       map[string]any{"role": "assistant", "content": "feat(remote): generate commit from ssh diff"},
					"finish_reason": "stop",
				},
			},
		})
	}))
	defer srv.Close()

	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r
	}
	projDir := filepath.Join(base, "gitproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, projDir, "init")
	runTestGit(t, projDir, "config", "user.name", "Huncrow Test")
	runTestGit(t, projDir, "config", "user.email", "test@huncrow.local")
	if err := os.WriteFile(filepath.Join(projDir, "hello.go"), []byte("package hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, projDir, "add", "hello.go")
	runTestGit(t, projDir, "commit", "-m", "initial")
	// Stage a change so remote git diff has content.
	if err := os.WriteFile(filepath.Join(projDir, "hello.go"), []byte("package hello\n\nfunc RemoteMarker() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, projDir, "add", "hello.go")

	w, drain := openPhase2RemoteWorkbench(t, filepath.Join(base, "userdata"), "commitbox", projDir, func(wb *Workbench) {
		wb.set.AIEnabled = true
		wb.set.AIProviders = map[string]settings.AIProvider{
			"mock-openai": {
				Name:    "Mock OpenAI",
				Format:  settings.AIProviderFormatChat,
				BaseURL: srv.URL,
				Model:   "gpt-test",
			},
		}
		wb.set.AICommitMessage = settings.AICommitMessage{
			Backend:  settings.AICommitBackendProvider,
			Provider: "mock-openai",
			Model:    "gpt-test",
		}
	})
	trustRemoteWorkbenchViaUI(t, w, drain)
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return w.gitReady && w.git.repo != nil && w.git.repo.IsRemote() && w.git.staged > 0
	}, "remote git repo with staged diff ready")

	w.startCommitAIGenerate()
	waitRemoteUntil(t, drain, 10*time.Second, func() bool {
		return !w.git.commitEditor.ai.running && w.git.commitEditor.ai.pending != nil
	}, "custom provider commit generation finished")
	w.flushPendingCommitAI()

	if got := strings.TrimSpace(w.git.msg); got != "feat(remote): generate commit from ssh diff" {
		t.Fatalf("generated remote commit message = %q (err=%v %q)", got, w.git.commitEditor.ai.hasErr, w.git.commitEditor.ai.errDetail)
	}
	if !strings.Contains(receivedPrompt.String(), "RemoteMarker") {
		t.Fatalf("custom provider request did not include remote Git diff: %q", receivedPrompt.String())
	}
}

func TestRemoteSSHPhase3FileUploadAndDownload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration test requires Unix host")
	}

	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r
	}
	projDir := filepath.Join(base, "xferproj")
	subDir := filepath.Join(projDir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binaryContent := []byte{0x00, 0x01, 0x02, 0xfe, 0xff, 'o', 'k'}
	remoteBinFile := filepath.Join(projDir, "remote.bin")
	if err := os.WriteFile(remoteBinFile, binaryContent, 0o644); err != nil {
		t.Fatal(err)
	}

	localStaging := filepath.Join(base, "local-src")
	localDroppedDir := filepath.Join(localStaging, "ignored-dir")
	if err := os.MkdirAll(localDroppedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	uploadA := filepath.Join(localStaging, "upload-a.txt")
	uploadB := filepath.Join(localStaging, "drop-b.bin")
	if err := os.WriteFile(uploadA, []byte("uploaded via picker\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(uploadB, []byte{0xde, 0xad, 0xbe, 0xef}, 0o644); err != nil {
		t.Fatal(err)
	}

	w, drain := openPhase2RemoteWorkbench(t, filepath.Join(base, "userdata"), "xferbox", projDir, nil)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return w.tree.loaded(w.ws.Root())
	}, "remote tree loaded")

	posix := fsutil.POSIXStyle()
	remoteSub := posix.Join(w.ws.Root(), "sub")
	remoteBinPOSIX := posix.Join(w.ws.Root(), "remote.bin")

	// 1. Context menu entries expose Upload on root/folders and Download on remote files.
	hasLabel := func(entries []menuEntry, label string) bool {
		for _, e := range entries {
			if e.Label == label {
				return true
			}
		}
		return false
	}
	if !hasLabel(w.treeRootMenuEntries(w.ws.Root()), locales.ActionUploadLocalFile()) {
		t.Fatal("remote tree root context menu missing Upload Local File…")
	}
	if !hasLabel(w.treeRowMenuEntries(remoteSub), locales.ActionUploadLocalFile()) {
		t.Fatal("remote folder context menu missing Upload Local File…")
	}
	if !hasLabel(w.treeRowMenuEntries(remoteBinPOSIX), locales.ActionDownloadRemoteFile()) {
		t.Fatal("remote file context menu missing Download File…")
	}

	// 2. Upload via file picker seam into remote sub/.
	w.remote.pickUploadFilesFn = func(mygo.OpenDialogOptions) ([]string, error) {
		return []string{uploadA}, nil
	}
	w.pickUploadLocalFiles(remoteSub)
	uploadedAPath := filepath.Join(subDir, "upload-a.txt")
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		_, err := os.Stat(uploadedAPath)
		return err == nil
	}, "picked local file uploaded to remote sub/")
	if got, err := os.ReadFile(uploadedAPath); err != nil || string(got) != "uploaded via picker\n" {
		t.Fatalf("uploaded upload-a.txt = (%q, %v)", string(got), err)
	}

	// 3. Drag-and-drop local file + directory onto remote folder: uploads file and explicitly logs skipped dir.
	w.uploadDroppedLocalPaths([]string{localDroppedDir, uploadB}, remoteSub)
	uploadedBPath := filepath.Join(subDir, "drop-b.bin")
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		_, err := os.Stat(uploadedBPath)
		return err == nil
	}, "dropped binary file uploaded to remote sub/")
	if got, err := os.ReadFile(uploadedBPath); err != nil || string(got) != string([]byte{0xde, 0xad, 0xbe, 0xef}) {
		t.Fatalf("uploaded drop-b.bin = (%x, %v)", got, err)
	}
	foundSkipLog := false
	for _, entry := range w.output.entries[outputRemote] {
		if strings.Contains(entry.text, locales.RemoteUploadSkippedDirs(1)) {
			foundSkipLog = true
			break
		}
	}
	if !foundSkipLog {
		t.Fatalf("expected explicit skipped-folder log in outputRemote, got %+v", w.output.entries[outputRemote])
	}

	// A name taken there is asked about: replacing writes the new contents,
	// and keeping both writes beside it.
	for _, tc := range []struct {
		body, button, name, want string
	}{
		{"second", locales.CopyConflictSkip(), "upload-a.txt", "uploaded via picker\n"},
		{"third", locales.CopyConflictReplace(), "upload-a.txt", "third"},
		{"fourth", locales.CopyConflictKeepBoth(), "upload-a copy.txt", "fourth"},
	} {
		if err := os.WriteFile(uploadA, []byte(tc.body), 0o644); err != nil {
			t.Fatal(err)
		}
		w.toasts = nil
		w.uploadDroppedLocalPaths([]string{uploadA}, remoteSub)
		waitRemoteUntil(t, drain, 5*time.Second, func() bool { return w.copyAsk != nil }, "question about upload-a.txt")
		tt := ui.NewTester(func(c *ui.Context) { w.copyConflictDialog(c, theme.Apply(c, theme.ModeLight)) }, 720, 480)
		tt.Frame()
		if err := tt.Click(tc.button); err != nil {
			t.Fatal(err)
		}
		if tc.button != locales.CopyConflictSkip() {
			waitRemoteUntil(t, drain, 5*time.Second, func() bool {
				return hasToastContaining(w, locales.RemoteUploadSuccess(1, remoteSub))
			}, "upload after "+tc.button)
		}
		if got, err := os.ReadFile(filepath.Join(subDir, tc.name)); err != nil || string(got) != tc.want {
			t.Fatalf("after %s, %s = (%q, %v), want %q", tc.button, tc.name, got, err, tc.want)
		}
	}

	// 4. Size limit exceeded produces explicit error toast + log without writing file.
	prevMax := remoteTransferMaxBytes
	remoteTransferMaxBytes = 8
	t.Cleanup(func() { remoteTransferMaxBytes = prevMax })
	oversized := filepath.Join(localStaging, "too-big.txt")
	if err := os.WriteFile(oversized, []byte("0123456789abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.toasts = nil
	w.uploadLocalFilesToRemoteDir([]string{oversized}, remoteSub)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return hasToastContaining(w, "too-big.txt")
	}, "oversized upload error toast")
	if _, err := os.Stat(filepath.Join(subDir, "too-big.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oversized upload unexpectedly created remote file: err=%v", err)
	}
	remoteTransferMaxBytes = prevMax

	// 5. Download remote binary file via Save dialog seam -> atomic local write.
	downloadDest := filepath.Join(base, "downloaded.bin")
	w.remote.pickDownloadSaveFn = func(opts mygo.SaveDialogOptions) (string, error) {
		if !strings.HasSuffix(opts.DefaultPath, "remote.bin") {
			t.Errorf("SaveDialogOptions.DefaultPath = %q, want suffix remote.bin", opts.DefaultPath)
		}
		return downloadDest, nil
	}
	w.toasts = nil
	w.downloadRemoteFile(remoteBinPOSIX)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		_, err := os.Stat(downloadDest)
		return err == nil && hasToastContaining(w, "remote.bin")
	}, "remote file downloaded atomically")
	if got, err := os.ReadFile(downloadDest); err != nil || string(got) != string(binaryContent) {
		t.Fatalf("downloaded bytes = (%x, %v), want %x", got, err, binaryContent)
	}

	// 6. Download missing remote file produces explicit error feedback (never silent).
	w.toasts = nil
	w.remote.pickDownloadSaveFn = func(mygo.SaveDialogOptions) (string, error) {
		return filepath.Join(base, "never-written.txt"), nil
	}
	w.downloadRemoteFile(posix.Join(w.ws.Root(), "does-not-exist.txt"))
	waitRemoteUntil(t, drain, 5*time.Second, func() bool {
		return hasToastContaining(w, "does-not-exist.txt")
	}, "missing remote download error toast")
}

type phase3StdioTransport struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	once   sync.Once
}

func (p *phase3StdioTransport) Read(b []byte) (int, error)  { return p.stdout.Read(b) }
func (p *phase3StdioTransport) Write(b []byte) (int, error) { return p.stdin.Write(b) }
func (p *phase3StdioTransport) Close() error {
	p.once.Do(func() {
		_ = p.stdin.Close()
		_ = p.stdout.Close()
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		_ = p.cmd.Wait()
	})
	return nil
}

func startPhase3StdioTransport(t *testing.T, bin string) *phase3StdioTransport {
	t.Helper()
	cmd := exec.Command(bin, "stdio")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start huncrow-remote stdio: %v", err)
	}
	tr := &phase3StdioTransport{cmd: cmd, stdin: stdin, stdout: stdout}
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}

func TestRemoteSSHPhase3AutoReconnectStateMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration test requires Unix host")
	}

	bin := buildTestRemoteServerBinary(t)

	t.Run("BoundedExhaustionToDisconnectedBanner", func(t *testing.T) {
		var dialCount atomic.Int32
		var firstTr *phase3StdioTransport
		sess, err := remotessh.Connect(t.Context(), remotessh.ConnectOptions{
			Authority:         "reconn-fail",
			AppVersion:        "0.0.0-test",
			KeepAliveInterval: -1,
			DialTransport: func(ctx context.Context) (io.ReadWriteCloser, error) {
				n := dialCount.Add(1)
				if n == 1 {
					firstTr = startPhase3StdioTransport(t, bin)
					return firstTr, nil
				}
				return nil, remotessh.ErrConnectionRefused
			},
		})
		if err != nil {
			t.Fatalf("Connect: %v", err)
		}
		t.Cleanup(func() { _ = sess.Close() })

		w, drain := newSyncWorkbench(t, Options{StateDir: t.TempDir()})
		w.remote.reconnectBackoffs = []time.Duration{20 * time.Millisecond, 30 * time.Millisecond}
		w.attachRemoteSession(sess, "reconn-fail", "")
		w.closeRemotePathPicker(false)
		drain()

		// Unexpected transport drop triggers bounded 2-attempt reconnect backoff.
		_ = firstTr.Close()
		waitRemoteUntil(t, drain, 5*time.Second, func() bool {
			return !w.remote.reconnecting && w.remote.disconnected && dialCount.Load() == 3
		}, "auto-reconnect exhausted after 2 bounded attempts")

		if got := dialCount.Load(); got != 3 {
			t.Fatalf("dialCount = %d, want 3 (1 initial + 2 bounded attempts)", got)
		}
		// Render Disconnected banner in Light & Dark and verify Reconnect button is present.
		for _, mode := range []theme.Mode{theme.ModeLight, theme.ModeDark} {
			w.mode = mode
			tt := ui.NewTester(w.View, 1100, 720)
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleButton, locales.RemoteSSHReconnectAction()); !ok {
				t.Fatalf("missing Reconnect button after auto-reconnect failure in mode=%v", mode)
			}
		}
	})

	t.Run("SucceedOnSecondAttemptAndNotify", func(t *testing.T) {
		var dialCount atomic.Int32
		var firstTr *phase3StdioTransport
		sess, err := remotessh.Connect(t.Context(), remotessh.ConnectOptions{
			Authority:         "reconn-ok",
			AppVersion:        "0.0.0-test",
			KeepAliveInterval: -1,
			DialTransport: func(ctx context.Context) (io.ReadWriteCloser, error) {
				n := dialCount.Add(1)
				switch n {
				case 1:
					firstTr = startPhase3StdioTransport(t, bin)
					return firstTr, nil
				case 2:
					return nil, remotessh.ErrTimeout
				default:
					return startPhase3StdioTransport(t, bin), nil
				}
			},
		})
		if err != nil {
			t.Fatalf("Connect: %v", err)
		}
		t.Cleanup(func() { _ = sess.Close() })

		w, drain := newSyncWorkbench(t, Options{StateDir: t.TempDir()})
		w.remote.reconnectBackoffs = []time.Duration{20 * time.Millisecond, 30 * time.Millisecond}
		w.attachRemoteSession(sess, "reconn-ok", "")
		w.closeRemotePathPicker(false)
		drain()
		w.toasts = nil

		_ = firstTr.Close()
		waitRemoteUntil(t, drain, 5*time.Second, func() bool {
			return dialCount.Load() == 3 && !w.remote.reconnecting && !w.remote.disconnected && sess.State() == remotessh.StateConnected
		}, "auto-reconnect recovered on attempt 2")

		if !hasToastContaining(w, locales.RemoteSSHReconnectedToast("reconn-ok")) {
			t.Fatalf("toasts = %+v, want %q", w.toasts, locales.RemoteSSHReconnectedToast("reconn-ok"))
		}
	})

	t.Run("CancelViaBannerAndNoAutoReconnectOnManualClose", func(t *testing.T) {
		var dialCount atomic.Int32
		var firstTr *phase3StdioTransport
		sess, err := remotessh.Connect(t.Context(), remotessh.ConnectOptions{
			Authority:         "reconn-cancel",
			AppVersion:        "0.0.0-test",
			KeepAliveInterval: -1,
			DialTransport: func(ctx context.Context) (io.ReadWriteCloser, error) {
				n := dialCount.Add(1)
				if n == 1 {
					firstTr = startPhase3StdioTransport(t, bin)
					return firstTr, nil
				}
				return nil, remotessh.ErrConnectionRefused
			},
		})
		if err != nil {
			t.Fatalf("Connect: %v", err)
		}
		t.Cleanup(func() { _ = sess.Close() })

		w, drain := newSyncWorkbench(t, Options{StateDir: t.TempDir()})
		w.remote.reconnectBackoffs = []time.Duration{5 * time.Second, 5 * time.Second}
		w.attachRemoteSession(sess, "reconn-cancel", "")
		w.closeRemotePathPicker(false)
		drain()

		_ = firstTr.Close()
		waitRemoteUntil(t, drain, 5*time.Second, func() bool {
			return w.remote.reconnecting && w.remote.autoReconnecting
		}, "auto-reconnect entered reconnecting state")

		// Render Reconnecting banner in Light & Dark and click Cancel Reconnect.
		for _, mode := range []theme.Mode{theme.ModeLight, theme.ModeDark} {
			w.mode = mode
			tt := ui.NewTester(w.View, 1100, 720)
			tt.Frame()
			cancelBtn, ok := tt.AccessByRole(ui.RoleButton, locales.RemoteSSHAutoReconnectCancel())
			if !ok {
				t.Fatalf("missing Cancel Reconnect button in mode=%v", mode)
			}
			if mode == theme.ModeDark {
				tt.ClickAt(cancelBtn.Bounds.X+cancelBtn.Bounds.W/2, cancelBtn.Bounds.Y+cancelBtn.Bounds.H/2)
				tt.Frame()
			}
		}
		drain()

		if w.remote.reconnecting || !w.remote.disconnected {
			t.Fatalf("after Cancel Reconnect: reconnecting=%v disconnected=%v, want false/true", w.remote.reconnecting, w.remote.disconnected)
		}
		if dialCount.Load() != 1 {
			t.Fatalf("canceled backoff unexpectedly dialed again: dialCount=%d", dialCount.Load())
		}

		// Manual teardown must not trigger reconnect.
		w.teardownRemoteSession(true)
		drain()
		if w.remote.reconnecting || dialCount.Load() != 1 {
			t.Fatalf("manual teardown triggered reconnect: reconnecting=%v dialCount=%d", w.remote.reconnecting, dialCount.Load())
		}
	})
}
