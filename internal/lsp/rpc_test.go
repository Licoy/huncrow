package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestRPCFrameFragmentedAndCoalesced(t *testing.T) {
	large := `{"value":"` + strings.Repeat("中😀", 10000) + `"}`
	first := fmt.Sprintf("content-length: %d\r\nContent-Type: application/vscode-jsonrpc; charset=utf-8\r\nTest: optional\r\n\r\n%s", len(large), large)
	second := "Content-Length: 4\r\n\r\nnull"
	const split = 500
	reader := bufio.NewReader(io.MultiReader(iotest.OneByteReader(strings.NewReader(first[:split])), strings.NewReader(first[split:]+second)))
	for i, want := range []string{large, "null"} {
		got, err := readFrame(reader, nil)
		if err != nil || string(got) != want {
			t.Fatalf("frame %d: got %d bytes with %v, want %d bytes", i, len(got), err, len(want))
		}
	}
	if _, err := readFrame(reader, nil); !errors.Is(err, io.EOF) {
		t.Fatalf("end of stream: %v", err)
	}
}

func TestRPCFrameRejectsInvalidLengths(t *testing.T) {
	for _, header := range []string{
		"Content-Type: application/json\r\n\r\n",
		"Content-Length: -1\r\n\r\n",
		"Content-Length: 0\r\n\r\n",
		"Content-Length: 9000000000\r\n\r\n",
		"Content-Length: 100000000\r\n\r\n",
		"Content-Length: 4\r\nContent-Length: 4\r\n\r\nnull",
		"Content-Length: 4\n\nnull",
	} {
		if _, err := readFrame(bufio.NewReader(strings.NewReader(header)), nil); err == nil {
			t.Errorf("accepted invalid frame %q", header)
		}
	}
	for _, input := range []string{"Content-Length: 4", "Content-Length: 4\r\n\r\n", "Content-Length: 4\r\n\r\nnu"} {
		if _, err := readFrame(bufio.NewReader(strings.NewReader(input)), nil); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("truncated frame %q: %v", input, err)
		}
	}
}

type rpcTestPeer struct {
	conn net.Conn
	r    *bufio.Reader
	w    *bufio.Writer
}

func newRPCPipe(t *testing.T, onNotification func(string, json.RawMessage), configuration func() map[string]any) (*rpcClient, rpcTestPeer) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() {
		client.Close()
		server.Close()
	})
	if err := server.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	rpc := newRPC(client, client, rpcOptions{onNotification: onNotification, configuration: configuration})
	return rpc, rpcTestPeer{server, bufio.NewReader(server), bufio.NewWriter(server)}
}

func (p rpcTestPeer) send(t *testing.T, msg rpcMessage) {
	t.Helper()
	msg.Version = "2.0"
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(p.w, data); err != nil {
		t.Fatal(err)
	}
}

func (p rpcTestPeer) receive(t *testing.T) rpcMessage {
	t.Helper()
	data, err := readFrame(p.r, nil)
	if err != nil {
		t.Fatal(err)
	}
	var msg rpcMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		t.Fatal(err)
	}
	return msg
}

func TestRPCMatchesOutOfOrderResponsesAndDispatchesNotifications(t *testing.T) {
	notifications := make(chan string, 2)
	client, server := newRPCPipe(t, func(method string, params json.RawMessage) {
		notifications <- method + ":" + string(params)
	}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first, err := client.beginCall(ctx, "first", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := client.beginCall(ctx, "second", nil)
	if err != nil {
		t.Fatal(err)
	}
	firstReq, secondReq := server.receive(t), server.receive(t)
	if firstReq.Method != "first" || secondReq.Method != "second" || string(firstReq.ID) == string(secondReq.ID) {
		t.Fatalf("unexpected requests: %+v, %+v", firstReq, secondReq)
	}
	server.send(t, rpcMessage{ID: secondReq.ID, Result: json.RawMessage(`"two"`)})
	server.send(t, rpcMessage{Method: "one", Params: json.RawMessage(`{"value":1}`)})
	server.send(t, rpcMessage{Method: "two", Params: json.RawMessage(`{"value":2}`)})
	server.send(t, rpcMessage{ID: firstReq.ID, Result: json.RawMessage(`"one"`)})
	for _, check := range []struct {
		await func(any) error
		want  string
	}{{first, "one"}, {second, "two"}} {
		var got string
		if err := check.await(&got); err != nil || got != check.want {
			t.Fatalf("response got %q with %v, want %q", got, err, check.want)
		}
	}
	for _, want := range []string{`one:{"value":1}`, `two:{"value":2}`} {
		select {
		case got := <-notifications:
			if got != want {
				t.Fatalf("notification got %q, want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestRPCServerRequestDefaults(t *testing.T) {
	_, server := newRPCPipe(t, nil, nil)
	cases := []struct {
		method, params, result string
		code                   int
	}{
		{"workspace/configuration", `{"items":[{}, {"section":"gopls"}]}`, `[null,null]`, 0},
		{"workspace/configuration", `{"items":[]}`, `[]`, 0},
		{"workspace/configuration", `{"items":1}`, "", -32602},
		{"workspace/configuration", `{}`, "", -32602},
		{"workspace/configuration", `{"items":null}`, "", -32602},
		{"window/workDoneProgress/create", `{"token":"test"}`, `null`, 0},
		{"client/registerCapability", `{"registrations":[]}`, `null`, 0},
		{"workspace/diagnostic/refresh", `null`, `null`, 0},
		{"workspace/semanticTokens/refresh", `null`, `null`, 0},
		{"workspace/unknown", `{}`, "", -32601},
	}
	for _, c := range cases {
		id := json.RawMessage(`"server#1"`)
		server.send(t, rpcMessage{ID: id, Method: c.method, Params: json.RawMessage(c.params)})
		reply := server.receive(t)
		code := 0
		if reply.Error != nil {
			code = reply.Error.Code
		}
		if reply.Version != "2.0" || string(reply.ID) != string(id) || string(reply.Result) != c.result || code != c.code {
			t.Errorf("%s: reply id=%s result=%s error=%v", c.method, reply.ID, reply.Result, reply.Error)
		}
	}
}

func TestRPCWorkspaceConfiguration(t *testing.T) {
	const settings = `{"python":{"defaultInterpreterPath":"/venv/bin/python"}}`
	configuration, err := decodeConfiguration(json.RawMessage(settings))
	if err != nil {
		t.Fatal(err)
	}
	_, server := newRPCPipe(t, nil, func() map[string]any { return configuration })
	id := json.RawMessage(`"configuration"`)
	server.send(t, rpcMessage{
		ID:     id,
		Method: "workspace/configuration",
		Params: json.RawMessage(`{"items":[{"section":"python.defaultInterpreterPath","scopeUri":"file:///elsewhere"},{"section":"missing"},{"section":"python"},{},{"section":""}]}`),
	})
	reply := server.receive(t)
	if reply.Version != "2.0" || string(reply.ID) != string(id) || reply.Error != nil {
		t.Fatalf("configuration reply: id=%s error=%v", reply.ID, reply.Error)
	}
	assertConfigurationJSON(t, reply.Result, `["/venv/bin/python",null,{"defaultInterpreterPath":"/venv/bin/python"},`+settings+","+settings+"]")
}

func TestRPCCancelWhileWriterIsBlocked(t *testing.T) {
	client, server := newRPCPipe(t, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	enqueued := make(chan struct{})
	returned := make(chan error, 1)
	go func() {
		if err := client.notify("textDocument/didChange", nil); err != nil {
			returned <- err
			return
		}
		await, err := client.beginCall(ctx, "slow", nil)
		if err != nil {
			returned <- err
			return
		}
		close(enqueued)
		returned <- await(nil)
	}()
	select {
	case <-enqueued:
	case err := <-returned:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("enqueue waited for the blocked writer")
	}
	cancel()
	select {
	case err := <-returned:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled request returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation waited for the blocked writer")
	}
	change, request, canceled := server.receive(t), server.receive(t), server.receive(t)
	if change.Method != "textDocument/didChange" || request.Method != "slow" || canceled.Method != "$/cancelRequest" {
		t.Fatalf("wrong enqueue order: %s, %s, %s", change.Method, request.Method, canceled.Method)
	}
	var params struct{ ID json.RawMessage }
	if err := json.Unmarshal(canceled.Params, &params); err != nil || string(params.ID) != string(request.ID) {
		t.Fatalf("cancel params %s, want request ID %s", canceled.Params, request.ID)
	}
	server.send(t, rpcMessage{ID: request.ID, Result: json.RawMessage(`"late"`)})

	next, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	await, err := client.beginCall(next, "next", nil)
	if err != nil {
		t.Fatal(err)
	}
	request = server.receive(t)
	server.send(t, rpcMessage{ID: request.ID, Error: &rpcError{Code: -32603, Message: "server failed"}})
	var failure *rpcError
	if err := await(nil); !errors.As(err, &failure) || failure.Code != -32603 {
		t.Fatalf("next request returned %v", err)
	}
}

func TestRPCTransportEndPreservesCompletedResponse(t *testing.T) {
	client, server := newRPCPipe(t, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	completed, err := client.beginCall(ctx, "completed", nil)
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := client.beginCall(ctx, "waiting", nil)
	if err != nil {
		t.Fatal(err)
	}
	first := server.receive(t)
	server.receive(t)
	server.send(t, rpcMessage{ID: first.ID, Result: json.RawMessage(`null`)})
	if err := server.conn.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-client.done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := completed(nil); err != nil {
		t.Fatalf("completed request returned %v", err)
	}
	if err := waiting(nil); !errors.Is(err, io.EOF) {
		t.Fatalf("pending request on closed pipe returned %v", err)
	}
}

func TestRPCWorkspaceDiagnosticRefresh(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		clientConn.Close()
		serverConn.Close()
	})
	if err := serverConn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	refreshed := make(chan struct{}, 1)
	var client *rpcClient
	client = newRPC(clientConn, clientConn, rpcOptions{
		onDiagnosticRefresh: func() {
			refreshed <- struct{}{}
			_ = client.notify("after/refresh", nil)
		},
	})
	server := rpcTestPeer{serverConn, bufio.NewReader(serverConn), bufio.NewWriter(serverConn)}
	id := json.RawMessage(`"refresh-1"`)
	server.send(t, rpcMessage{ID: id, Method: "workspace/diagnostic/refresh"})

	// Reply to workspace/diagnostic/refresh must precede requests triggered by the callback.
	reply := server.receive(t)
	if reply.Version != "2.0" || string(reply.ID) != string(id) || reply.Error != nil || string(reply.Result) != "null" {
		t.Fatalf("refresh reply = %+v, want null result for %s", reply, id)
	}
	followUp := server.receive(t)
	if followUp.Method != "after/refresh" {
		t.Fatalf("follow-up message = %+v, want after/refresh", followUp)
	}
	select {
	case <-refreshed:
	case <-time.After(5 * time.Second):
		t.Fatal("onDiagnosticRefresh was not invoked")
	}
}

func TestRPCWorkspaceApplyEditOffReadLoop(t *testing.T) {
	// Default rpcClient with no onApplyEdit handler replies applied:false.
	t.Run("unconfigured", func(t *testing.T) {
		_, server := newRPCPipe(t, nil, nil)
		id := json.RawMessage(`"apply-unconfigured"`)
		server.send(t, rpcMessage{ID: id, Method: "workspace/applyEdit", Params: json.RawMessage(`{"edit":{}}`)})
		reply := server.receive(t)
		if reply.Error != nil || string(reply.ID) != string(id) {
			t.Fatalf("applyEdit reply = %+v", reply)
		}
		var result struct {
			Applied       bool   `json:"applied"`
			FailureReason string `json:"failureReason"`
		}
		if err := json.Unmarshal(reply.Result, &result); err != nil {
			t.Fatal(err)
		}
		if result.Applied || result.FailureReason == "" {
			t.Errorf("unconfigured applyEdit result = %+v, want applied=false with reason", result)
		}
	})

	// Handler runs off readLoop so a nested RPC call inside onApplyEdit completes without deadlocking.
	t.Run("nested RPC does not deadlock", func(t *testing.T) {
		clientConn, serverConn := net.Pipe()
		t.Cleanup(func() {
			clientConn.Close()
			serverConn.Close()
		})
		if err := serverConn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var client *rpcClient
		client = newRPC(clientConn, clientConn, rpcOptions{
			onApplyEdit: func(params json.RawMessage) (bool, string) {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				var nested string
				if err := client.call(ctx, "nested/ping", nil, &nested); err != nil {
					return false, err.Error()
				}
				if nested != "pong" {
					return false, "unexpected nested reply"
				}
				return true, ""
			},
		})
		server := rpcTestPeer{serverConn, bufio.NewReader(serverConn), bufio.NewWriter(serverConn)}
		id := json.RawMessage(`"apply-nested"`)
		server.send(t, rpcMessage{ID: id, Method: "workspace/applyEdit", Params: json.RawMessage(`{"label":"fix","edit":{}}`)})

		nestedReq := server.receive(t)
		if nestedReq.Method != "nested/ping" {
			t.Fatalf("nested request = %+v, want nested/ping", nestedReq)
		}
		server.send(t, rpcMessage{ID: nestedReq.ID, Result: json.RawMessage(`"pong"`)})

		reply := server.receive(t)
		if reply.Error != nil || string(reply.ID) != string(id) {
			t.Fatalf("applyEdit reply = %+v", reply)
		}
		assertConfigurationJSON(t, reply.Result, `{"applied":true}`)
	})
}
