package remoteproto

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"runtime"
	"sync"
	"testing"
	"time"
)

func newMuxPair(t *testing.T) (client, server *Mux) {
	t.Helper()
	cConn, sConn := net.Pipe()
	client = NewMux(cConn, false)
	server = NewMux(sConn, true)
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})
	return client, server
}

func TestMuxPingPong(t *testing.T) {
	client, server := newMuxPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	for range 5 {
		rtt, err := client.Ping(ctx)
		if err != nil {
			t.Fatalf("client Ping failed: %v", err)
		}
		if rtt < 0 {
			t.Fatalf("negative RTT: %v", rtt)
		}
		if _, err := server.Ping(ctx); err != nil {
			t.Fatalf("server Ping failed: %v", err)
		}
	}
}

func TestMuxConcurrentStreamsAndHalfClose(t *testing.T) {
	client, server := newMuxPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	const numStreams = 16
	const payloadSize = 96 * 1024 // larger than single chunk

	// Server echoes every accepted stream and closes write on EOF.
	var serverWG sync.WaitGroup
	serverWG.Add(1)
	go func() {
		defer serverWG.Done()
		for range numStreams {
			s, err := server.AcceptStream(ctx)
			if err != nil {
				return
			}
			serverWG.Add(1)
			go func(stream *Stream) {
				defer serverWG.Done()
				defer stream.Close()
				data, err := io.ReadAll(stream)
				if err != nil {
					t.Errorf("server stream %d read: %v", stream.ID(), err)
					return
				}
				if _, err := stream.Write(data); err != nil {
					t.Errorf("server stream %d write: %v", stream.ID(), err)
					return
				}
				if err := stream.CloseWrite(); err != nil {
					t.Errorf("server stream %d CloseWrite: %v", stream.ID(), err)
				}
			}(s)
		}
	}()

	var clientWG sync.WaitGroup
	for i := range numStreams {
		clientWG.Add(1)
		go func(idx int) {
			defer clientWG.Done()
			payload := make([]byte, payloadSize+idx*137)
			if _, err := rand.Read(payload); err != nil {
				t.Errorf("rand: %v", err)
				return
			}
			s, err := client.OpenStream(ctx)
			if err != nil {
				t.Errorf("OpenStream %d: %v", idx, err)
				return
			}
			defer s.Close()
			if s.ID()%2 != 1 {
				t.Errorf("expected odd client stream ID, got %d", s.ID())
			}

			// Write concurrently with reading to verify full-duplex flow control.
			writeErrCh := make(chan error, 1)
			go func() {
				_, wErr := s.Write(payload)
				if wErr == nil {
					wErr = s.CloseWrite()
				}
				writeErrCh <- wErr
			}()

			got, err := io.ReadAll(s)
			if err != nil {
				t.Errorf("client stream %d read: %v", s.ID(), err)
				return
			}
			if wErr := <-writeErrCh; wErr != nil {
				t.Errorf("client stream %d write: %v", s.ID(), wErr)
				return
			}
			if !bytes.Equal(got, payload) {
				t.Errorf("stream %d payload mismatch: got %d bytes want %d", s.ID(), len(got), len(payload))
			}
		}(i)
	}

	clientWG.Wait()
	serverWG.Wait()
}

func TestMuxFlowControlDoesNotStarveControlOrPing(t *testing.T) {
	client, server := newMuxPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// Open a bulk stream on client and intentionally DO NOT read it on server yet.
	bulkClient, err := client.OpenStream(ctx)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	bulkServer, err := server.AcceptStream(ctx)
	if err != nil {
		t.Fatalf("AcceptStream: %v", err)
	}

	// Write 2x DefaultWindowSize: writer must block once 256 KiB window fills.
	bulkPayload := bytes.Repeat([]byte("A"), DefaultWindowSize*2)
	writeDone := make(chan error, 1)
	go func() {
		_, err := bulkClient.Write(bulkPayload)
		writeDone <- err
	}()

	// Give the writer time to fill the initial 256 KiB window and block.
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-writeDone:
		t.Fatalf("expected bulk writer to block on flow control window, finished early with err=%v", err)
	default:
	}

	// While bulk stream is completely stalled on flow control, Ping AND Stream 0
	// control traffic must succeed promptly without starvation.
	pingCtx, pingCancel := context.WithTimeout(ctx, 2*time.Second)
	defer pingCancel()
	if _, err := client.Ping(pingCtx); err != nil {
		t.Fatalf("Ping starved while bulk stream blocked: %v", err)
	}

	msg := []byte("control-frame-priority-check")
	ctrlReadDone := make(chan []byte, 1)
	go func() {
		buf := make([]byte, len(msg))
		_, _ = io.ReadFull(server.ControlStream(), buf)
		ctrlReadDone <- buf
	}()
	if _, err := client.ControlStream().Write(msg); err != nil {
		t.Fatalf("control stream write: %v", err)
	}
	select {
	case got := <-ctrlReadDone:
		if !bytes.Equal(got, msg) {
			t.Fatalf("control stream got %q want %q", got, msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("control stream starved while bulk stream blocked")
	}

	// Now drain bulk stream on server; credit updates must unblock the writer.
	gotBulk := make([]byte, len(bulkPayload))
	if _, err := io.ReadFull(bulkServer, gotBulk); err != nil {
		t.Fatalf("ReadFull bulkServer: %v", err)
	}
	select {
	case err := <-writeDone:
		if err != nil {
			t.Fatalf("bulk writer returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bulk writer did not unblock after receiver drained stream")
	}
	if !bytes.Equal(gotBulk, bulkPayload) {
		t.Fatal("bulk payload corrupted")
	}
}

func TestMuxStreamResetUnblocksPeer(t *testing.T) {
	client, server := newMuxPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	cs, err := client.OpenStream(ctx)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	ss, err := server.AcceptStream(ctx)
	if err != nil {
		t.Fatalf("AcceptStream: %v", err)
	}

	// Fill window so client Write blocks, then server resets stream.
	writeErrCh := make(chan error, 1)
	go func() {
		_, err := cs.Write(make([]byte, DefaultWindowSize*3))
		writeErrCh <- err
	}()

	time.Sleep(30 * time.Millisecond)
	if err := ss.Reset(); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	select {
	case err := <-writeErrCh:
		if !errors.Is(err, ErrStreamReset) {
			t.Fatalf("expected ErrStreamReset, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked writer did not unblock on Reset")
	}
}

func TestMuxAbruptEOFAndNoGoroutineLeaks(t *testing.T) {
	before := runtime.NumGoroutine()

	cConn, sConn := net.Pipe()
	client := NewMux(cConn, false)
	server := NewMux(sConn, true)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	cs, err := client.OpenStream(ctx)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	_, err = server.AcceptStream(ctx)
	if err != nil {
		t.Fatalf("AcceptStream: %v", err)
	}

	readErrCh := make(chan error, 1)
	go func() {
		var buf [16]byte
		_, err := cs.Read(buf[:])
		readErrCh <- err
	}()

	// Abruptly close server transport without clean close frames.
	_ = sConn.Close()

	select {
	case err := <-readErrCh:
		if err == nil {
			t.Fatal("expected error after abrupt peer close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream Read hung after abrupt EOF")
	}

	select {
	case <-client.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("client.Done() did not close after abrupt EOF")
	}

	_ = client.Close()
	_ = server.Close()

	// Allow runtime scheduler a brief moment to reap exited goroutines.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before+2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before+2 {
		t.Fatalf("goroutine leak suspected: before=%d after=%d", before, after)
	}
}

func TestBulkStreamCompressionRoundTrip(t *testing.T) {
	client, server := newMuxPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	cases := []struct {
		name string
		data []byte
	}{
		{name: "small", data: []byte("hello world")},
		{name: "large-compressible", data: bytes.Repeat([]byte("huncrow-remote-bulk-data\n"), 8000)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cs, err := client.OpenStream(ctx)
			if err != nil {
				t.Fatalf("OpenStream: %v", err)
			}
			ss, err := server.AcceptStream(ctx)
			if err != nil {
				t.Fatalf("AcceptStream: %v", err)
			}
			defer cs.Close()
			defer ss.Close()

			errCh := make(chan error, 1)
			go func() {
				errCh <- WriteBulk(cs, tc.data)
			}()

			got, err := ReadBulk(ss, 0)
			if err != nil {
				t.Fatalf("ReadBulk: %v", err)
			}
			if wErr := <-errCh; wErr != nil {
				t.Fatalf("WriteBulk: %v", wErr)
			}
			if !bytes.Equal(got, tc.data) {
				t.Fatalf("bulk mismatch: got %d bytes want %d", len(got), len(tc.data))
			}
		})
	}
}
