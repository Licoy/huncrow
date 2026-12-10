package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const tsgoPullCapabilities = `{"diagnosticProvider":{"identifier":"typescript","interFileDependencies":true,"workspaceDiagnostics":false},"textDocumentSync":2}`

type diagEvent struct {
	path    string
	version int
	items   []Diagnostic
}

func captureDiagnostics(m *Manager) <-chan diagEvent {
	ch := make(chan diagEvent, 32)
	m.OnDiagnostics(func(path string, version int, items []Diagnostic) {
		ch <- diagEvent{path: path, version: version, items: slices.Clone(items)}
	})
	return ch
}

func receiveDiag(t *testing.T, ch <-chan diagEvent) diagEvent {
	t.Helper()
	select {
	case ev := <-ch:
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for diagnostics")
		return diagEvent{}
	}
}

func setFastPullTimings(t *testing.T, debounce time.Duration, backoff [3]time.Duration) {
	t.Helper()
	prevDebounce := diagnosticPullDebounce
	prevBackoff := diagnosticRetryBackoff
	diagnosticPullDebounce = debounce
	diagnosticRetryBackoff = backoff
	t.Cleanup(func() {
		diagnosticPullDebounce = prevDebounce
		diagnosticRetryBackoff = prevBackoff
	})
}

func TestPullDiagnosticsOnActivateOpenAndUnchanged(t *testing.T) {
	setFastPullTimings(t, 40*time.Millisecond, [3]time.Duration{15 * time.Millisecond, 20 * time.Millisecond, 25 * time.Millisecond})

	root := t.TempDir()
	pathA := filepath.Join(root, "a.go")
	pathB := filepath.Join(root, "b.go")
	uriA := fileURI(pathA)
	uriB := fileURI(pathB)

	m, transcript := fakeManager(t, root, fakeConfig{
		Capabilities: json.RawMessage(tsgoPullCapabilities),
		PullDiagnostics: []fakePullResponse{
			{
				URI: uriA,
				Result: json.RawMessage(`{
					"kind": "full",
					"resultId": "r1",
					"items": [{
						"range": {"start":{"line":0,"character":0},"end":{"line":0,"character":3}},
						"severity": 1,
						"code": 2304,
						"source": "ts",
						"message": "Cannot find name 'foo'."
					}]
				}`),
			},
			{
				URI:    uriA,
				Result: json.RawMessage(`{"kind":"unchanged","resultId":"r2"}`),
			},
			{
				URI:    uriA,
				Result: json.RawMessage(`{"kind":"full","resultId":"r3","items":[]}`),
			},
			{
				URI: uriB,
				Result: json.RawMessage(`{
					"kind": "full",
					"resultId": "b1",
					"items": [{
						"range": {"start":{"line":0,"character":0},"end":{"line":0,"character":3}},
						"severity": 2,
						"code": 6133,
						"source": "ts",
						"message": "Unused var.",
						"tags": [1]
					}]
				}`),
			},
		},
	})
	diags := captureDiagnostics(m)

	// Open doc A before server is ready -> pulled immediately on activate.
	m.Open(pathA, "go", 1, "foo")
	ev := receiveDiag(t, diags)
	wantA := []Diagnostic{{Range: Range{0, 3}, Severity: 1, Message: "Cannot find name 'foo'.", Source: "ts", Code: "2304"}}
	if ev.path != pathA || ev.version != 1 || !reflect.DeepEqual(ev.items, wantA) {
		t.Fatalf("activate pull diag = %+v, want path=%q ver=1 items=%+v", ev, pathA, wantA)
	}

	// Open doc B after server is ready -> pulled immediately after didOpen.
	m.Open(pathB, "go", 1, "bar")
	ev = receiveDiag(t, diags)
	wantB := []Diagnostic{{Range: Range{0, 3}, Severity: 2, Message: "Unused var.", Source: "ts", Code: "6133", Tags: []DiagnosticTag{DiagnosticTagUnnecessary}}}
	if ev.path != pathB || ev.version != 1 || !reflect.DeepEqual(ev.items, wantB) {
		t.Fatalf("open pull diag = %+v, want path=%q ver=1 items=%+v", ev, pathB, wantB)
	}

	// Trigger second pull for doc A -> server returns "unchanged" with resultId "r2".
	m.Save(pathA, "foo")
	waitFor(t, 5*time.Second, "unchanged pull for doc A", func() bool {
		count := 0
		for _, e := range matchingEvents(t, transcript, diagnosticPullMethod) {
			p := decodeParams[documentDiagnosticParams](t, e)
			if p.TextDocument["uri"] == uriA {
				count++
			}
		}
		return count >= 2
	})
	// Wait until r2 is applied before triggering pull #3.
	waitFor(t, 5*time.Second, "doc A resultId r2", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.docs[pathA].diagResultID == "r2"
	})
	syncServerCallbacks(t, m)
	// "unchanged" must NOT emit empty diagnostics for doc A.
	for len(diags) > 0 {
		extra := <-diags
		if extra.path == pathA {
			t.Fatalf("unchanged report unexpectedly emitted diagnostics for %q: %+v", pathA, extra)
		}
	}

	// Third pull for doc A must send previousResultId "r2" and clear diagnostics on full empty items.
	m.Save(pathA, "foo")
	for {
		ev = receiveDiag(t, diags)
		if ev.path == pathA {
			break
		}
	}
	if len(ev.items) != 0 {
		t.Fatalf("third pull diag items = %+v, want empty", ev.items)
	}

	var pullsA []documentDiagnosticParams
	for _, e := range matchingEvents(t, transcript, diagnosticPullMethod) {
		p := decodeParams[documentDiagnosticParams](t, e)
		if p.TextDocument["uri"] == uriA {
			pullsA = append(pullsA, p)
		}
	}
	if len(pullsA) < 3 {
		t.Fatalf("doc A pull count = %d, want >= 3", len(pullsA))
	}
	if pullsA[0].Identifier != "typescript" || pullsA[0].PreviousResultID != "" {
		t.Errorf("pull 1 params = %+v, want identifier=typescript previousResultId=''", pullsA[0])
	}
	if pullsA[1].PreviousResultID != "r1" {
		t.Errorf("pull 2 previousResultId = %q, want r1", pullsA[1].PreviousResultID)
	}
	if pullsA[2].PreviousResultID != "r2" {
		t.Errorf("pull 3 previousResultId = %q, want r2", pullsA[2].PreviousResultID)
	}
}

func TestPullDiagnosticsChangeDebounceAndCancelInFlight(t *testing.T) {
	setFastPullTimings(t, 60*time.Millisecond, [3]time.Duration{15 * time.Millisecond, 20 * time.Millisecond, 25 * time.Millisecond})

	root := t.TempDir()
	path := filepath.Join(root, "edit.go")
	gate := filepath.Join(root, "pull-1-gate")

	m, transcript := fakeManager(t, root, fakeConfig{
		Capabilities: json.RawMessage(tsgoPullCapabilities),
		PullDiagnostics: []fakePullResponse{
			{
				Gate: gate,
				Result: json.RawMessage(`{
					"kind": "full",
					"resultId": "stale",
					"items": [{
						"range": {"start":{"line":0,"character":0},"end":{"line":0,"character":2}},
						"severity": 1,
						"code": 1001,
						"message": "stale error"
					}]
				}`),
			},
			{
				Result: json.RawMessage(`{
					"kind": "full",
					"resultId": "fresh",
					"items": [{
						"range": {"start":{"line":0,"character":0},"end":{"line":0,"character":2}},
						"severity": 1,
						"code": 2002,
						"message": "fresh error"
					}]
				}`),
			},
		},
	})
	defer testFile(t, gate)
	diags := captureDiagnostics(m)

	m.Open(path, "go", 1, "v1")
	waitFor(t, 5*time.Second, "first pull request", func() bool {
		return len(matchingEvents(t, transcript, diagnosticPullMethod)) == 1
	})

	// Rapid burst of edits cancels the in-flight pull and coalesces into one debounced pull.
	m.Change(path, 2, nil, "v2")
	m.Change(path, 3, nil, "v3")
	m.Change(path, 4, nil, "v4")
	testFile(t, gate)

	ev := receiveDiag(t, diags)
	if ev.version != 4 || len(ev.items) != 1 || ev.items[0].Message != "fresh error" || ev.items[0].Code != "2002" {
		t.Fatalf("debounced diagnostic = %+v, want version 4 fresh error", ev)
	}
	// Confirm stale response was not delivered and $/cancelRequest was sent.
	syncServerCallbacks(t, m)
	if len(diags) != 0 {
		t.Fatalf("unexpected extra diagnostic after stale pull: %+v", <-diags)
	}
	if cancels := matchingEvents(t, transcript, "$/cancelRequest"); len(cancels) == 0 {
		t.Error("expected $/cancelRequest for superseded in-flight pull")
	}
	if pulls := matchingEvents(t, transcript, diagnosticPullMethod); len(pulls) != 2 {
		t.Errorf("pull requests = %d, want 2 (1 initial + 1 debounced)", len(pulls))
	}
}

func TestPullDiagnosticsSaveAndInterFileDependencies(t *testing.T) {
	setFastPullTimings(t, 40*time.Millisecond, [3]time.Duration{15 * time.Millisecond, 20 * time.Millisecond, 25 * time.Millisecond})

	for _, interFile := range []bool{true, false} {
		t.Run(fmt.Sprintf("interFile=%t", interFile), func(t *testing.T) {
			root := t.TempDir()
			pathA := filepath.Join(root, "a.go")
			pathB := filepath.Join(root, "b.go")
			uriA := fileURI(pathA)
			uriB := fileURI(pathB)

			caps := fmt.Sprintf(`{"diagnosticProvider":{"identifier":"typescript","interFileDependencies":%t},"textDocumentSync":{"openClose":true,"change":2,"save":true}}`, interFile)
			m, transcript := fakeManager(t, root, fakeConfig{
				Capabilities: json.RawMessage(caps),
				PullDiagnostics: []fakePullResponse{
					{Result: json.RawMessage(`{"kind":"full","resultId":"1","items":[]}`)},
				},
			})
			m.Open(pathA, "go", 1, "package a")
			managerReady(t, m)
			m.Open(pathB, "go", 1, "package b")
			waitFor(t, 5*time.Second, "initial pulls for A and B", func() bool {
				return len(matchingEvents(t, transcript, diagnosticPullMethod)) >= 2
			})

			m.Save(pathA, "package a")
			if interFile {
				waitFor(t, 5*time.Second, "save pull for A and sibling pull for B", func() bool {
					var countA, countB int
					for _, e := range matchingEvents(t, transcript, diagnosticPullMethod) {
						switch decodeParams[documentDiagnosticParams](t, e).TextDocument["uri"] {
						case uriA:
							countA++
						case uriB:
							countB++
						}
					}
					return countA >= 2 && countB >= 2
				})
			} else {
				waitFor(t, 5*time.Second, "save pull for A", func() bool {
					countA := 0
					for _, e := range matchingEvents(t, transcript, diagnosticPullMethod) {
						if decodeParams[documentDiagnosticParams](t, e).TextDocument["uri"] == uriA {
							countA++
						}
					}
					return countA >= 2
				})
				time.Sleep(120 * time.Millisecond)
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				if _, err := m.Hover(ctx, pathA, 0); err != nil {
					t.Fatal(err)
				}
				countB := 0
				for _, e := range matchingEvents(t, transcript, diagnosticPullMethod) {
					if decodeParams[documentDiagnosticParams](t, e).TextDocument["uri"] == uriB {
						countB++
					}
				}
				if countB != 1 {
					t.Errorf("sibling doc B pulls without interFileDependencies = %d, want 1", countB)
				}
			}
		})
	}
}

func TestPullDiagnosticsRelatedDocuments(t *testing.T) {
	root := t.TempDir()
	pathA := filepath.Join(root, "a.go")
	pathB := filepath.Join(root, "b.go")
	pathClosed := filepath.Join(root, "closed.go")
	uriA := fileURI(pathA)
	uriB := fileURI(pathB)
	uriClosed := fileURI(pathClosed)

	m, _ := fakeManager(t, root, fakeConfig{
		Capabilities: json.RawMessage(tsgoPullCapabilities),
		PullDiagnostics: []fakePullResponse{
			{
				URI: uriA,
				Result: json.RawMessage(fmt.Sprintf(`{
					"kind": "full",
					"resultId": "a1",
					"items": [],
					"relatedDocuments": {
						%q: {
							"kind": "full",
							"resultId": "b-rel",
							"items": [{
								"range": {"start":{"line":0,"character":0},"end":{"line":0,"character":3}},
								"severity": 1,
								"code": 2322,
								"source": "ts",
								"message": "Type mismatch from related doc."
							}]
						},
						%q: {
							"kind": "full",
							"resultId": "closed-rel",
							"items": [{
								"range": {"start":{"line":0,"character":0},"end":{"line":0,"character":1}},
								"severity": 1,
								"message": "Should be ignored"
							}]
						}
					}
				}`, uriB, uriClosed)),
			},
			{
				URI:    uriB,
				Result: json.RawMessage(`{"kind":"unchanged","resultId":"b-rel"}`),
			},
		},
	})
	diags := captureDiagnostics(m)

	// Open both A and B before server finishes activating so relatedDocuments finds B open.
	m.Open(pathA, "go", 1, "aaa")
	m.Open(pathB, "go", 1, "bbb")

	var gotB diagEvent
	deadline := time.After(5 * time.Second)
	for gotB.path == "" {
		select {
		case ev := <-diags:
			if ev.path == pathClosed {
				t.Fatalf("received diagnostics for closed related document: %+v", ev)
			}
			if ev.path == pathB && len(ev.items) == 1 {
				gotB = ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for related document diagnostics on B")
		}
	}
	want := []Diagnostic{{Range: Range{0, 3}, Severity: 1, Message: "Type mismatch from related doc.", Source: "ts", Code: "2322"}}
	if !reflect.DeepEqual(gotB.items, want) {
		t.Fatalf("related doc B diagnostics = %+v, want %+v", gotB.items, want)
	}
	m.mu.Lock()
	gotResultID := m.docs[pathB].diagResultID
	m.mu.Unlock()
	if gotResultID != "b-rel" {
		t.Errorf("related doc B resultId = %q, want b-rel", gotResultID)
	}
}

func TestPullDiagnosticsWorkspaceRefresh(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	refreshReq := rpcMessage{
		Version: "2.0",
		ID:      json.RawMessage(`"refresh-42"`),
		Method:  "workspace/diagnostic/refresh",
	}

	m, transcript := fakeManager(t, root, fakeConfig{
		Capabilities: json.RawMessage(tsgoPullCapabilities),
		QueryEvents:  [][]rpcMessage{{refreshReq}},
		PullDiagnostics: []fakePullResponse{
			{
				Result: json.RawMessage(`{"kind":"full","resultId":"v1","items":[]}`),
			},
			{
				Result: json.RawMessage(`{
					"kind": "full",
					"resultId": "v2",
					"items": [{
						"range": {"start":{"line":0,"character":0},"end":{"line":0,"character":4}},
						"severity": 1,
						"code": 2304,
						"message": "After refresh"
					}]
				}`),
			},
		},
	})
	diags := captureDiagnostics(m)
	m.Open(path, "go", 1, "main")

	first := receiveDiag(t, diags)
	if len(first.items) != 0 {
		t.Fatalf("initial pull items = %+v, want empty", first.items)
	}

	// Trigger Hover so fake server sends workspace/diagnostic/refresh.
	queryEventServer(t, m, path)

	refreshed := receiveDiag(t, diags)
	if len(refreshed.items) != 1 || refreshed.items[0].Message != "After refresh" {
		t.Fatalf("refreshed pull = %+v, want 'After refresh'", refreshed)
	}

	// Confirm the client replied null to workspace/diagnostic/refresh.
	var responses []fakeEvent
	waitFor(t, 5*time.Second, "workspace/diagnostic/refresh reply", func() bool {
		responses = matchingEvents(t, transcript, fakeServerResponse)
		return len(responses) > 0
	})
	reply := decodeParams[rpcMessage](t, responses[0])
	if string(reply.ID) != `"refresh-42"` || reply.Error != nil || string(reply.Result) != "null" {
		t.Fatalf("refresh reply = %s, want null result for refresh-42", responses[0].Params)
	}
}

func TestPullDiagnosticsServerCancelledRetry(t *testing.T) {
	setFastPullTimings(t, 20*time.Millisecond, [3]time.Duration{10 * time.Millisecond, 15 * time.Millisecond, 20 * time.Millisecond})

	t.Run("retries and succeeds", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "retry.go")
		m, transcript := fakeManager(t, root, fakeConfig{
			Capabilities: json.RawMessage(tsgoPullCapabilities),
			PullDiagnostics: []fakePullResponse{
				{Error: &rpcError{Code: lspErrServerCancelled, Message: "busy", Data: json.RawMessage(`{"retriggerRequest":true}`)}},
				{Error: &rpcError{Code: lspErrServerCancelled, Message: "still busy", Data: json.RawMessage(`{"retriggerRequest":true}`)}},
				{Result: json.RawMessage(`{"kind":"full","resultId":"ok","items":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":2}},"severity":1,"code":2304,"message":"recovered"}]}`)},
			},
		})
		diags := captureDiagnostics(m)
		m.Open(path, "go", 1, "ok")
		ev := receiveDiag(t, diags)
		if len(ev.items) != 1 || ev.items[0].Message != "recovered" {
			t.Fatalf("recovered diagnostic = %+v", ev)
		}
		if pulls := len(matchingEvents(t, transcript, diagnosticPullMethod)); pulls != 3 {
			t.Errorf("pull attempts = %d, want 3", pulls)
		}
	})

	t.Run("bounded retries stop after max", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "exhausted.go")
		m, transcript := fakeManager(t, root, fakeConfig{
			Capabilities: json.RawMessage(tsgoPullCapabilities),
			PullDiagnostics: []fakePullResponse{
				{Error: &rpcError{Code: lspErrServerCancelled, Message: "always busy", Data: json.RawMessage(`{"retriggerRequest":true}`)}},
			},
		})
		var log lockedLog
		m.SetLog(&log)
		m.Open(path, "go", 1, "x")
		waitFor(t, 5*time.Second, "retry error logged", func() bool {
			return strings.Contains(log.String(), "always busy")
		})
		time.Sleep(80 * time.Millisecond)
		if pulls := len(matchingEvents(t, transcript, diagnosticPullMethod)); pulls != maxDiagnosticPullRetries+1 {
			t.Errorf("pull attempts = %d, want %d (1 initial + %d retries)", pulls, maxDiagnosticPullRetries+1, maxDiagnosticPullRetries)
		}
	})

	t.Run("retriggerRequest false does not retry", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "noretry.go")
		m, transcript := fakeManager(t, root, fakeConfig{
			Capabilities: json.RawMessage(tsgoPullCapabilities),
			PullDiagnostics: []fakePullResponse{
				{Error: &rpcError{Code: lspErrServerCancelled, Message: "cancelled", Data: json.RawMessage(`{"retriggerRequest":false}`)}},
			},
		})
		m.Open(path, "go", 1, "x")
		managerReady(t, m)
		waitFor(t, 5*time.Second, "first pull", func() bool {
			return len(matchingEvents(t, transcript, diagnosticPullMethod)) == 1
		})
		time.Sleep(80 * time.Millisecond)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		if _, err := m.Hover(ctx, path, 0); err != nil {
			t.Fatal(err)
		}
		if pulls := len(matchingEvents(t, transcript, diagnosticPullMethod)); pulls != 1 {
			t.Errorf("pull attempts with retriggerRequest=false = %d, want 1", pulls)
		}
	})
}

func TestPullDiagnosticsCleanupOnCloseRestartShutdown(t *testing.T) {
	setFastPullTimings(t, 60*time.Millisecond, [3]time.Duration{15 * time.Millisecond, 20 * time.Millisecond, 25 * time.Millisecond})

	t.Run("close cancels pending pull", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "close.go")
		gate := filepath.Join(root, "close-gate")
		m, transcript := fakeManager(t, root, fakeConfig{
			Capabilities: json.RawMessage(tsgoPullCapabilities),
			PullDiagnostics: []fakePullResponse{
				{Gate: gate, Result: json.RawMessage(`{"kind":"full","resultId":"c1","items":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"severity":1,"message":"late"}]}`)},
			},
		})
		defer testFile(t, gate)
		diags := captureDiagnostics(m)

		m.Open(path, "go", 1, "x")
		waitFor(t, 5*time.Second, "gated pull started", func() bool {
			return len(matchingEvents(t, transcript, diagnosticPullMethod)) == 1
		})
		m.Close(path)
		testFile(t, gate)
		waitFor(t, 5*time.Second, "didClose sent", func() bool {
			return len(matchingEvents(t, transcript, "textDocument/didClose")) == 1
		})
		syncServerCallbacks(t, m)
		if len(diags) != 0 {
			t.Fatalf("closed doc received late diagnostics: %+v", <-diags)
		}
	})

	t.Run("restart clears previousResultId", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "restart.go")
		m, transcript := fakeManager(t, root, fakeConfig{
			Capabilities: json.RawMessage(tsgoPullCapabilities),
			PullDiagnostics: []fakePullResponse{
				{Result: json.RawMessage(`{"kind":"full","resultId":"session-1-id","items":[]}`)},
			},
		})
		diags := captureDiagnostics(m)
		m.Open(path, "go", 1, "x")
		receiveDiag(t, diags)

		if err := m.Restart("fake"); err != nil {
			t.Fatal(err)
		}
		receiveDiag(t, diags)

		pulls := matchingEvents(t, transcript, diagnosticPullMethod)
		if len(pulls) < 2 {
			t.Fatalf("pull count after restart = %d, want >= 2", len(pulls))
		}
		afterRestart := decodeParams[documentDiagnosticParams](t, pulls[len(pulls)-1])
		if afterRestart.PreviousResultID != "" {
			t.Errorf("pull after restart carried stale previousResultId = %q, want empty", afterRestart.PreviousResultID)
		}
	})

	t.Run("shutdown with pending debounce and in-flight pull", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "shutdown.go")
		gate := filepath.Join(root, "shutdown-gate")
		m, transcript := fakeManager(t, root, fakeConfig{
			Capabilities: json.RawMessage(tsgoPullCapabilities),
			PullDiagnostics: []fakePullResponse{
				{Gate: gate, Result: json.RawMessage(`{"kind":"full","items":[]}`)},
			},
		})
		defer testFile(t, gate)
		m.Open(path, "go", 1, "a")
		waitFor(t, 5*time.Second, "pull started", func() bool {
			return len(matchingEvents(t, transcript, diagnosticPullMethod)) == 1
		})
		m.Change(path, 2, nil, "ab")
		// Concurrent shutdown while debounce timer is armed and server is gated.
		var wg sync.WaitGroup
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		wg.Go(func() {
			testFile(t, gate)
		})
		if err := m.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown error: %v", err)
		}
		wg.Wait()
	})
}

func TestPushDiagnosticsServerDoesNotPull(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "push.go")
	m, transcript := fakeManager(t, root, fakeConfig{
		Diagnostic: new(2),
	})
	diags := captureDiagnostics(m)
	m.Open(path, "go", 1, "abcd")
	managerReady(t, m)
	m.Change(path, 2, nil, "abcd")
	m.Save(path, "abcd")
	ev := receiveDiag(t, diags)
	if ev.version != 2 || len(ev.items) != 1 || ev.items[0].Code != "42" {
		t.Fatalf("push diagnostic = %+v", ev)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err := m.Hover(ctx, path, 0); err != nil {
		t.Fatal(err)
	}
	if pulls := matchingEvents(t, transcript, diagnosticPullMethod); len(pulls) != 0 {
		t.Errorf("push server received %d pull diagnostic requests, want 0", len(pulls))
	}
}
