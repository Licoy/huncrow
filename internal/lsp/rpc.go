package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"sync/atomic"
)

var errWriteLSPFrame = errors.New("write LSP frame")

type rpcClient struct {
	done          chan struct{}
	nextID        atomic.Uint64
	configuration func() map[string]any

	mu       sync.Mutex
	ready    *sync.Cond
	closeErr error
	writeErr error
	pending  map[uint64]chan rpcMessage
	queue    [][]byte
	workers  sync.WaitGroup
}

type rpcOptions struct {
	onNotification      func(string, json.RawMessage)
	configuration       func() map[string]any
	onDiagnosticRefresh func()
	onSemanticRefresh   func()
	onApplyEdit         func(json.RawMessage) (bool, string)
	redact              func(string) string
	probe               bool
}

type rpcRequest struct {
	Version string `json:"jsonrpc"`
	ID      uint64 `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcMessage struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("LSP error %d: %s", e.Code, e.Message)
}

func newRPC(r io.Reader, w io.Writer, options rpcOptions) *rpcClient {
	c := &rpcClient{
		done: make(chan struct{}), pending: make(map[uint64]chan rpcMessage), configuration: options.configuration,
	}
	c.ready = sync.NewCond(&c.mu)
	c.workers.Go(func() { c.readLoop(bufio.NewReader(r), options) })
	c.workers.Go(func() { c.writeLoop(bufio.NewWriter(w), options.probe) })
	return c
}

func (c *rpcClient) err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeErr
}

func (c *rpcClient) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closeErr == nil {
		c.closeErr = err
		c.pending = nil
		c.queue = nil
		close(c.done)
		c.ready.Signal()
	}
}

func (c *rpcClient) call(ctx context.Context, method string, params, result any) error {
	await, err := c.beginCall(ctx, method, params)
	if err != nil {
		return err
	}
	return await(result)
}

// beginCall enqueues a request before returning its one-use response waiter.
func (c *rpcClient) beginCall(ctx context.Context, method string, params any) (func(any) error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := c.nextID.Add(1)
	reply := make(chan rpcMessage, 1)
	if err := c.enqueue(rpcRequest{Version: "2.0", ID: id, Method: method, Params: params}, id, reply); err != nil {
		return nil, err
	}
	return func(result any) error {
		select {
		case msg := <-reply:
			return msg.decodeResult(result)
		case <-ctx.Done():
			c.cancel(id)
			return ctx.Err()
		case <-c.done:
			select {
			case msg := <-reply:
				return msg.decodeResult(result)
			default:
				return c.err()
			}
		}
	}, nil
}

func (c *rpcClient) cancel(id uint64) {
	c.mu.Lock()
	_, pending := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if pending {
		_ = c.notify("$/cancelRequest", map[string]uint64{"id": id})
	}
}

func (msg rpcMessage) decodeResult(result any) error {
	if msg.Error != nil {
		return msg.Error
	}
	if msg.Result == nil {
		return fmt.Errorf("missing LSP response result")
	}
	if result != nil {
		return json.Unmarshal(msg.Result, result)
	}
	return nil
}

func (c *rpcClient) notify(method string, params any) error {
	return c.enqueue(rpcRequest{Version: "2.0", Method: method, Params: params}, 0, nil)
}

func (c *rpcClient) enqueue(message any, id uint64, reply chan rpcMessage) error {
	body, err := json.Marshal(message)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closeErr != nil {
		return c.closeErr
	}
	if c.writeErr != nil {
		return c.writeErr
	}
	if reply != nil {
		c.pending[id] = reply
	}
	// ponytail: keep the FIFO in memory. Sustained backpressure would require
	// coalescing document changes before they enter the ordered queue.
	c.queue = append(c.queue, body)
	c.ready.Signal()
	return nil
}

func (c *rpcClient) nextWrite() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.queue) == 0 && c.closeErr == nil {
		c.ready.Wait()
	}
	if c.closeErr != nil {
		return nil
	}
	body := c.queue[0]
	c.queue[0] = nil
	c.queue = c.queue[1:]
	return body
}

func (c *rpcClient) writeLoop(w *bufio.Writer, probe bool) {
	for body := c.nextWrite(); body != nil; body = c.nextWrite() {
		if err := writeFrame(w, body); err != nil {
			err = fmt.Errorf("%w: %w", errWriteLSPFrame, err)
			if probe {
				// Keep reading stdout. A launcher may close stdin before
				// printing its startup error or exiting.
				c.mu.Lock()
				c.writeErr = err
				c.mu.Unlock()
			} else {
				c.fail(err)
			}
			return
		}
	}
}

func (c *rpcClient) readLoop(r *bufio.Reader, options rpcOptions) {
	if options.probe {
		if err := checkFirstHeader(r); err != nil {
			c.fail(err)
			return
		}
	}
	for {
		body, err := readFrame(r, options.redact)
		if err != nil {
			c.fail(fmt.Errorf("read LSP frame: %w", err))
			return
		}
		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			c.fail(fmt.Errorf("decode LSP message: %w", err))
			return
		}
		if msg.Version != "2.0" || (msg.Method == "" && msg.ID == nil) {
			c.fail(fmt.Errorf("invalid JSON-RPC message"))
			return
		}
		switch {
		case msg.Method == "":
			if msg.Error != nil && options.redact != nil {
				msg.Error.Message = options.redact(msg.Error.Message)
			}
			c.receiveResponse(msg)
		case msg.ID != nil:
			if msg.Method == "workspace/applyEdit" {
				c.replyApplyEdit(msg, options.onApplyEdit)
				continue
			}
			if err := c.replyTo(msg); err != nil {
				c.fail(err)
				return
			}
			switch msg.Method {
			case "window/showMessageRequest":
				if options.onNotification != nil {
					options.onNotification(msg.Method, msg.Params)
				}
			case "workspace/diagnostic/refresh":
				if options.onDiagnosticRefresh != nil {
					options.onDiagnosticRefresh()
				}
			case semanticTokensRefreshMethod:
				if options.onSemanticRefresh != nil {
					options.onSemanticRefresh()
				}
			}
		case options.onNotification != nil:
			options.onNotification(msg.Method, msg.Params)
		}
	}
}

func (c *rpcClient) receiveResponse(msg rpcMessage) {
	var id uint64
	if err := json.Unmarshal(msg.ID, &id); err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if reply := c.pending[id]; reply != nil {
		delete(c.pending, id)
		reply <- msg
	}
}

func (c *rpcClient) replyTo(msg rpcMessage) error {
	reply := rpcMessage{Version: "2.0", ID: msg.ID}
	switch msg.Method {
	case "workspace/configuration":
		var params struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(msg.Params, &params); err != nil || params.Items == nil {
			reply.Error = &rpcError{Code: -32602, Message: "Invalid params"}
		} else {
			result, err := json.Marshal(c.configurationResults(params.Items))
			if err != nil {
				return err
			}
			reply.Result = result
		}
	case "window/workDoneProgress/create", "client/registerCapability", "window/showMessageRequest", "workspace/diagnostic/refresh", semanticTokensRefreshMethod:
		reply.Result = json.RawMessage("null")
	default:
		reply.Error = &rpcError{Code: -32601, Message: "Method not found"}
	}
	return c.enqueue(reply, 0, nil)
}

func (c *rpcClient) replyApplyEdit(msg rpcMessage, handler func(json.RawMessage) (bool, string)) {
	id := slices.Clone(msg.ID)
	params := slices.Clone(msg.Params)
	c.workers.Go(func() {
		reply := rpcMessage{Version: "2.0", ID: id}
		if handler == nil {
			reply.Result = json.RawMessage(`{"applied":false,"failureReason":"workspace/applyEdit is not supported"}`)
		} else {
			applied, reason := handler(params)
			result, err := json.Marshal(struct {
				Applied       bool   `json:"applied"`
				FailureReason string `json:"failureReason,omitempty"`
			}{
				Applied:       applied,
				FailureReason: reason,
			})
			if err != nil {
				reply.Error = &rpcError{Code: -32603, Message: err.Error()}
			} else {
				reply.Result = result
			}
		}
		_ = c.enqueue(reply, 0, nil)
	})
}

func (c *rpcClient) configurationResults(items []json.RawMessage) []any {
	results := make([]any, len(items))
	if c.configuration == nil {
		return results
	}
	settings := c.configuration()
	if settings == nil {
		return results
	}
	for i, raw := range items {
		var item *struct {
			Section string `json:"section"`
		}
		if err := json.Unmarshal(raw, &item); err == nil && item != nil {
			results[i] = configurationSection(settings, item.Section)
		}
	}
	return results
}
