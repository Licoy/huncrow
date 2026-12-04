package remoteproto

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

func newRPCPair(t *testing.T) (clientRPC, serverRPC *RPCConn, clientMux, serverMux *Mux) {
	t.Helper()
	cConn, sConn := net.Pipe()
	clientMux = NewMux(cConn, false)
	serverMux = NewMux(sConn, true)
	clientRPC = NewRPCConnFromMux(clientMux)
	serverRPC = NewRPCConnFromMux(serverMux)
	t.Cleanup(func() {
		_ = clientRPC.Close()
		_ = serverRPC.Close()
		_ = clientMux.Close()
		_ = serverMux.Close()
	})
	return clientRPC, serverRPC, clientMux, serverMux
}

func TestRPCRequestResponseAndTypedErrors(t *testing.T) {
	clientRPC, serverRPC, _, _ := newRPCPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	serverRPC.Handle(MethodHello, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p HelloParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, NewRPCError(CodeInvalidParams, err.Error())
		}
		return HelloResult{
			ProtocolVersion: ProtocolVersion,
			ServerVersion:   "test",
			OS:              "linux",
			Arch:            "amd64",
			HomeDir:         "/home/tester",
			PID:             42,
			DaemonID:        "d-1",
		}, nil
	})

	allCodes := []struct {
		code     ErrorCode
		sentinel error
	}{
		{CodeNotFound, ErrNotFound},
		{CodePermission, ErrPermission},
		{CodeConflict, ErrConflict},
		{CodeExists, ErrExists},
		{CodeOutsideWorkspace, ErrOutsideWorkspace},
		{CodeIntoSelf, ErrIntoSelf},
		{CodeReadOnly, ErrReadOnly},
		{CodeTooLarge, ErrTooLarge},
		{CodeNotRegular, ErrNotRegular},
		{CodeWatchLimit, ErrWatchLimit},
		{CodeRestricted, ErrRestricted},
		{CodeUnavailable, ErrUnavailable},
	}

	serverRPC.Handle("test/error", func(ctx context.Context, raw json.RawMessage) (any, error) {
		var code ErrorCode
		_ = json.Unmarshal(raw, &code)
		return nil, NewRPCError(code, "boom")
	})

	var helloRes HelloResult
	if err := clientRPC.Call(ctx, MethodHello, HelloParams{ProtocolVersion: ProtocolVersion, AppVersion: "0.2.0"}, &helloRes); err != nil {
		t.Fatalf("hello failed: %v", err)
	}
	if helloRes.DaemonID != "d-1" || helloRes.HomeDir != "/home/tester" {
		t.Fatalf("unexpected hello result: %+v", helloRes)
	}

	for _, tc := range allCodes {
		err := clientRPC.Call(ctx, "test/error", tc.code, nil)
		if !errors.Is(err, tc.sentinel) {
			t.Errorf("code %s: expected errors.Is(%v, %v)", tc.code, err, tc.sentinel)
		}
		if gotCode := ErrorCodeOf(err); gotCode != tc.code {
			t.Errorf("ErrorCodeOf(%v) = %s, want %s", err, gotCode, tc.code)
		}
	}

	// Unknown method returns ErrMethodNotFound.
	if err := clientRPC.Call(ctx, "does/not/exist", nil, nil); !errors.Is(err, ErrMethodNotFound) {
		t.Fatalf("expected ErrMethodNotFound, got %v", err)
	}
}

func TestRPCCancelPropagation(t *testing.T) {
	clientRPC, serverRPC, _, _ := newRPCPair(t)

	started := make(chan struct{})
	canceled := make(chan struct{})

	serverRPC.Handle("test/slow", func(ctx context.Context, _ json.RawMessage) (any, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	})

	callCtx, cancelCall := context.WithCancel(t.Context())
	errCh := make(chan error, 1)
	go func() {
		errCh <- clientRPC.Call(callCtx, "test/slow", nil, nil)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}

	cancelCall()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("client Call did not return after cancel")
	}

	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("server handler context was not canceled via $/cancelRequest")
	}
}

func TestRPCOrderedNotifications(t *testing.T) {
	clientRPC, serverRPC, _, _ := newRPCPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	const count = 50
	var mu sync.Mutex
	var got []int
	done := make(chan struct{})

	clientRPC.HandleNotification(NotifyWatchEvents, func(_ context.Context, raw json.RawMessage) {
		var idx int
		if err := json.Unmarshal(raw, &idx); err != nil {
			t.Errorf("unmarshal notification: %v", err)
			return
		}
		mu.Lock()
		got = append(got, idx)
		if len(got) == count {
			close(done)
		}
		mu.Unlock()
	})

	for i := range count {
		if err := serverRPC.Notify(ctx, NotifyWatchEvents, i); err != nil {
			t.Fatalf("Notify %d: %v", i, err)
		}
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for notifications")
	}

	mu.Lock()
	defer mu.Unlock()
	for i := range count {
		if got[i] != i {
			t.Fatalf("notification out of order at %d: got %d", i, got[i])
		}
	}
}

func TestRPCLargePayloadGzipRoundTrip(t *testing.T) {
	clientRPC, serverRPC, _, _ := newRPCPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// Exceed CompressThreshold (64 KiB) to trigger transparent gzip compression.
	bigData := bytes.Repeat([]byte("func main() { println(\"hello remote\") }\n"), 5000) // ~200 KiB
	sum := SHA256(sha256.Sum256(bigData))

	serverRPC.Handle(MethodFSReadFile, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p ReadFileParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, NewRPCError(CodeInvalidParams, err.Error())
		}
		return ReadFileResult{
			Data: bigData,
			Stamp: FileStampDTO{
				Size:    int64(len(bigData)),
				ModTime: time.Unix(1700000000, 123456789).UTC(),
				Sum:     sum,
				Target:  p.Path,
			},
		}, nil
	})

	var res ReadFileResult
	if err := clientRPC.Call(ctx, MethodFSReadFile, ReadFileParams{Path: "big.go"}, &res); err != nil {
		t.Fatalf("Call large payload: %v", err)
	}
	if !bytes.Equal(res.Data, bigData) {
		t.Fatalf("payload mismatch: got %d want %d", len(res.Data), len(bigData))
	}
	if res.Stamp.Sum != sum {
		t.Fatalf("SHA256 mismatch: got %x want %x", res.Stamp.Sum, sum)
	}
}

func TestRPCAbruptClose(t *testing.T) {
	cConn, sConn := net.Pipe()
	clientMux := NewMux(cConn, false)
	serverMux := NewMux(sConn, true)
	clientRPC := NewRPCConnFromMux(clientMux)
	serverRPC := NewRPCConnFromMux(serverMux)
	defer clientRPC.Close()
	defer serverRPC.Close()
	defer clientMux.Close()
	defer serverMux.Close()

	blocked := make(chan struct{})
	serverRPC.Handle("test/hang", func(ctx context.Context, _ json.RawMessage) (any, error) {
		close(blocked)
		<-ctx.Done()
		return nil, ctx.Err()
	})

	errCh := make(chan error, 1)
	go func() {
		errCh <- clientRPC.Call(t.Context(), "test/hang", nil, nil)
	}()
	<-blocked

	// Abruptly sever transport.
	_ = sConn.Close()

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected error on abrupt disconnect")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Call hung on abrupt disconnect")
	}
}

func TestSHA256JSONRoundTrip(t *testing.T) {
	var zero SHA256
	b, err := json.Marshal(zero)
	if err != nil {
		t.Fatalf("marshal zero: %v", err)
	}
	if string(b) != `""` {
		t.Fatalf("zero SHA256 marshaled as %s, want empty string", b)
	}
	var decoded SHA256
	if err := json.Unmarshal(b, &decoded); err != nil || !decoded.IsZero() {
		t.Fatalf("unmarshal zero failed: %v %x", err, decoded)
	}

	orig := SHA256(sha256.Sum256([]byte("huncrow")))
	b, err = json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal non-zero: %v", err)
	}
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("unmarshal non-zero: %v", err)
	}
	if decoded != orig {
		t.Fatalf("mismatch: got %x want %x", decoded, orig)
	}
}

func TestDeferredRPCConnRegistersHandlersBeforeReading(t *testing.T) {
	// Pre-send "hello" before the server registers its handler and calls Start,
	// reproducing the fast Unix-socket reconnect race.
	for i := 0; i < 50; i++ {
		c1, c2 := net.Pipe()
		clientMux := NewMux(c1, false)
		serverMux := NewMux(c2, true)
		clientRPC := NewRPCConnFromMux(clientMux)
		serverRPC := NewDeferredRPCConnFromMux(serverMux)

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		callErrCh := make(chan error, 1)
		var out HelloResult
		go func() {
			callErrCh <- clientRPC.Call(ctx, MethodHello, HelloParams{ProtocolVersion: ProtocolVersion}, &out)
		}()

		// Give client time to flush the hello frame into serverMux Stream 0 buffer.
		time.Sleep(time.Millisecond)
		serverRPC.Handle(MethodHello, func(_ context.Context, _ json.RawMessage) (any, error) {
			return HelloResult{ProtocolVersion: ProtocolVersion, DaemonID: "ok"}, nil
		})
		serverRPC.Start()

		if err := <-callErrCh; err != nil {
			cancel()
			_ = clientRPC.Close()
			_ = serverRPC.Close()
			_ = clientMux.Close()
			_ = serverMux.Close()
			t.Fatalf("iter %d hello failed: %v", i, err)
		}
		if out.DaemonID != "ok" {
			t.Fatalf("iter %d unexpected result: %+v", i, out)
		}
		cancel()
		_ = clientRPC.Close()
		_ = serverRPC.Close()
		_ = clientMux.Close()
		_ = serverMux.Close()
	}

	// Closing a deferred RPCConn before Start must return cleanly and make Start a no-op.
	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close() }()
	deferred := NewDeferredRPCConn(c2)
	if err := deferred.Close(); err != nil {
		t.Fatalf("Close before Start: %v", err)
	}
	deferred.Start()
}
