package remotessh

import (
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

func newTestConnectedSession(gen uint64) *Session {
	s := newSession(ConnectOptions{Authority: "test-host"}, false)
	s.state = StateConnected
	s.gen = gen
	// Non-nil sentinel RPC pointer for state checks without spawning goroutines.
	s.rpc = &remoteproto.RPCConn{}
	return s
}

func TestRegisterStreamProcEarlyStderrAndImmediateExitOrdering(t *testing.T) {
	t.Run("LSP_EarlyStderrAndImmediateExit", func(t *testing.T) {
		s := newTestConnectedSession(1)
		s.dispatchLSPStderr(remoteproto.LSPStderrNotification{ServerID: "lsp-1", Data: "line1\n"})
		s.dispatchLSPStderr(remoteproto.LSPStderrNotification{ServerID: "lsp-1", Data: "line2\n"})
		s.dispatchLSPExit(remoteproto.LSPExitNotification{ServerID: "lsp-1", ExitCode: 7})

		proc := newRemoteStreamProcess("lsp-1", nil, nil, nil, s.unregisterLSPProc)
		s.registerLSPProc("lsp-1", proc, 1)

		waitErr := proc.Wait()
		if waitErr == nil || !strings.Contains(waitErr.Error(), "code 7") {
			t.Fatalf("Wait() = %v, want exit code 7", waitErr)
		}
		got, err := io.ReadAll(proc.Stderr())
		if err != nil {
			t.Fatalf("ReadAll(Stderr): %v", err)
		}
		if string(got) != "line1\nline2\n" {
			t.Fatalf("Stderr = %q, want %q", string(got), "line1\nline2\n")
		}
		s.mu.Lock()
		_, inMap := s.lspProcs["lsp-1"]
		_, inEarly := s.earlyLSP["lsp-1"]
		s.mu.Unlock()
		if inMap || inEarly {
			t.Fatalf("stale map entry after early exit: inMap=%v inEarly=%v", inMap, inEarly)
		}
	})

	t.Run("ACP_EarlyStderrAndImmediateExit", func(t *testing.T) {
		s := newTestConnectedSession(1)
		s.dispatchACPStderr(remoteproto.ACPStderrNotification{ProcessID: "acp-1", Data: "boot1\n"})
		s.dispatchACPStderr(remoteproto.ACPStderrNotification{ProcessID: "acp-1", Data: "boot2\n"})
		s.dispatchACPExit(remoteproto.ACPExitNotification{ProcessID: "acp-1", ExitCode: 3})

		proc := newRemoteStreamProcess("acp-1", nil, nil, nil, s.unregisterACPProc)
		s.registerACPProc("acp-1", proc, 1)

		waitErr := proc.Wait()
		if waitErr == nil || !strings.Contains(waitErr.Error(), "code 3") {
			t.Fatalf("Wait() = %v, want exit code 3", waitErr)
		}
		got, err := io.ReadAll(proc.Stderr())
		if err != nil {
			t.Fatalf("ReadAll(Stderr): %v", err)
		}
		if string(got) != "boot1\nboot2\n" {
			t.Fatalf("Stderr = %q, want %q", string(got), "boot1\nboot2\n")
		}
		s.mu.Lock()
		_, inMap := s.acpProcs["acp-1"]
		_, inEarly := s.earlyACP["acp-1"]
		s.mu.Unlock()
		if inMap || inEarly {
			t.Fatalf("stale map entry after early exit: inMap=%v inEarly=%v", inMap, inEarly)
		}
	})

	t.Run("ConcurrentEarlyAndLateStderrThenExitPreservesOrder", func(t *testing.T) {
		for iter := 0; iter < 100; iter++ {
			s := newTestConnectedSession(1)
			// Pre-buffer early diagnostics before registration.
			s.dispatchLSPStderr(remoteproto.LSPStderrNotification{ServerID: "lsp-c", Data: "A1|"})
			s.dispatchLSPStderr(remoteproto.LSPStderrNotification{ServerID: "lsp-c", Data: "A2|"})

			proc := newRemoteStreamProcess("lsp-c", nil, nil, nil, s.unregisterLSPProc)
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				s.registerLSPProc("lsp-c", proc, 1)
			}()
			go func() {
				defer wg.Done()
				// Serial notification loop order: B1 then immediate exit.
				s.dispatchLSPStderr(remoteproto.LSPStderrNotification{ServerID: "lsp-c", Data: "B1|"})
				s.dispatchLSPExit(remoteproto.LSPExitNotification{ServerID: "lsp-c", ExitCode: 0})
			}()
			wg.Wait()

			if err := proc.Wait(); err != nil {
				t.Fatalf("iter %d: Wait() = %v, want nil", iter, err)
			}
			got, err := io.ReadAll(proc.Stderr())
			if err != nil {
				t.Fatalf("iter %d: ReadAll(Stderr): %v", iter, err)
			}
			if string(got) != "A1|A2|B1|" {
				t.Fatalf("iter %d: Stderr = %q, want strict FIFO %q", iter, string(got), "A1|A2|B1|")
			}
		}
	})
}

func TestRegisterStreamProcDisconnectAndStaleGenWindow(t *testing.T) {
	t.Run("DisconnectedStateDoesNotHangWait", func(t *testing.T) {
		s := newSession(ConnectOptions{Authority: "test-host"}, false)
		s.state = StateDisconnected
		s.rpc = nil

		lspProc := newRemoteStreamProcess("lsp-d", nil, nil, nil, s.unregisterLSPProc)
		s.registerLSPProc("lsp-d", lspProc, 1)
		if err := lspProc.Wait(); !errors.Is(err, ErrSessionDisconnected) {
			t.Fatalf("LSP Wait() = %v, want ErrSessionDisconnected", err)
		}

		acpProc := newRemoteStreamProcess("acp-d", nil, nil, nil, s.unregisterACPProc)
		s.registerACPProc("acp-d", acpProc, 1)
		if err := acpProc.Wait(); !errors.Is(err, ErrSessionDisconnected) {
			t.Fatalf("ACP Wait() = %v, want ErrSessionDisconnected", err)
		}

		s.mu.Lock()
		nLSP, nACP := len(s.lspProcs), len(s.acpProcs)
		s.mu.Unlock()
		if nLSP != 0 || nACP != 0 {
			t.Fatalf("dead procs inserted while disconnected: lsp=%d acp=%d", nLSP, nACP)
		}
	})

	t.Run("StaleGenerationAfterReconnectDoesNotLeak", func(t *testing.T) {
		s := newTestConnectedSession(2)

		lspProc := newRemoteStreamProcess("lsp-old", nil, nil, nil, s.unregisterLSPProc)
		s.registerLSPProc("lsp-old", lspProc, 1)
		if err := lspProc.Wait(); !errors.Is(err, ErrSessionDisconnected) {
			t.Fatalf("stale-gen LSP Wait() = %v, want ErrSessionDisconnected", err)
		}

		acpProc := newRemoteStreamProcess("acp-old", nil, nil, nil, s.unregisterACPProc)
		s.registerACPProc("acp-old", acpProc, 1)
		if err := acpProc.Wait(); !errors.Is(err, ErrSessionDisconnected) {
			t.Fatalf("stale-gen ACP Wait() = %v, want ErrSessionDisconnected", err)
		}

		s.mu.Lock()
		nLSP, nACP := len(s.lspProcs), len(s.acpProcs)
		s.mu.Unlock()
		if nLSP != 0 || nACP != 0 {
			t.Fatalf("stale-gen procs leaked into maps: lsp=%d acp=%d", nLSP, nACP)
		}
	})
}
