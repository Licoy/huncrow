package remoteproto

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

const (
	// CompressThreshold is the payload size above which RPC messages are
	// transparently gzip-compressed on the wire (64 KiB).
	CompressThreshold = 64 * 1024

	// MaxRPCMessageSize bounds the maximum uncompressed JSON-RPC payload (384 MiB,
	// enough to accommodate a 256 MiB file base64-encoded in JSON).
	MaxRPCMessageSize = 384 << 20

	// RPCFlagGzip marks a gzip-compressed JSON-RPC frame payload.
	RPCFlagGzip uint8 = 1 << 0

	rpcFrameHeaderSize = 5 // uint32 length + uint8 flags
)

// RPCHandler handles an incoming JSON-RPC request and returns a result value
// (marshaled to JSON) or an error (converted to *RPCError on the wire).
type RPCHandler func(ctx context.Context, params json.RawMessage) (any, error)

// NotificationHandler handles an incoming one-way JSON-RPC notification.
type NotificationHandler func(ctx context.Context, params json.RawMessage)

type rpcEnvelope struct {
	ID     *uint64         `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
}

type cancelParams struct {
	ID uint64 `json:"id"`
}

type pendingCall struct {
	ch chan rpcEnvelope
}

type queuedNotification struct {
	method string
	params json.RawMessage
}

// RPCConn provides bidirectional JSON-RPC over a stream (typically Mux Stream 0).
// It supports concurrent requests, ordered notifications, request cancellation
// ($/cancelRequest), typed errors, and automatic gzip compression for large
// payloads. All methods are safe for concurrent use.
type RPCConn struct {
	rwc     io.ReadWriteCloser
	writeMu sync.Mutex

	nextID atomic.Uint64

	ctx    context.Context
	cancel context.CancelFunc

	handlersMu   sync.RWMutex
	handlers     map[string]RPCHandler
	notifyHandle map[string]NotificationHandler

	pendingMu sync.Mutex
	pending   map[uint64]*pendingCall

	inFlightMu sync.Mutex
	inFlight   map[uint64]context.CancelFunc

	notifMu sync.Mutex
	notifQ  []queuedNotification
	notifCh chan struct{}

	startMu sync.Mutex
	started bool
	closed  bool

	closeOnce sync.Once
	done      chan struct{}
	errMu     sync.Mutex
	closeErr  error

	wg sync.WaitGroup
}

// NewDeferredRPCConn wraps rwc in a bidirectional JSON-RPC connection without
// starting its reader or notification goroutines. Callers should register all
// request and notification handlers via Handle / HandleNotification and then
// invoke Start so inbound requests arriving immediately on the transport cannot
// race handler registration.
func NewDeferredRPCConn(rwc io.ReadWriteCloser) *RPCConn {
	ctx, cancel := context.WithCancel(context.Background())
	return &RPCConn{
		rwc:          rwc,
		ctx:          ctx,
		cancel:       cancel,
		handlers:     make(map[string]RPCHandler),
		notifyHandle: make(map[string]NotificationHandler),
		pending:      make(map[uint64]*pendingCall),
		inFlight:     make(map[uint64]context.CancelFunc),
		notifCh:      make(chan struct{}, 1),
		done:         make(chan struct{}),
	}
}

// NewDeferredRPCConnFromMux creates a deferred RPCConn over m.ControlStream().
// Callers must invoke Start after registering handlers.
func NewDeferredRPCConnFromMux(m *Mux) *RPCConn {
	return NewDeferredRPCConn(m.ControlStream())
}

// Start launches the connection's reader and notification dispatch goroutines.
// It is idempotent and safe to call concurrently with Close.
func (c *RPCConn) Start() {
	c.startMu.Lock()
	if c.started || c.closed {
		c.startMu.Unlock()
		return
	}
	c.started = true
	c.wg.Add(2)
	c.startMu.Unlock()
	go c.readLoop()
	go c.notifyLoop()
}

// NewRPCConn wraps rwc in a bidirectional JSON-RPC connection and starts its
// reader and notification dispatch goroutines.
func NewRPCConn(rwc io.ReadWriteCloser) *RPCConn {
	c := NewDeferredRPCConn(rwc)
	c.Start()
	return c
}

// NewRPCConnFromMux creates an RPCConn over m.ControlStream().
func NewRPCConnFromMux(m *Mux) *RPCConn {
	return NewRPCConn(m.ControlStream())
}

// Handle registers a request handler for method.
func (c *RPCConn) Handle(method string, h RPCHandler) {
	c.handlersMu.Lock()
	c.handlers[method] = h
	c.handlersMu.Unlock()
}

// HandleNotification registers a handler for one-way notifications of method.
func (c *RPCConn) HandleNotification(method string, h NotificationHandler) {
	c.handlersMu.Lock()
	c.notifyHandle[method] = h
	c.handlersMu.Unlock()
}

// Done returns a channel closed when the RPC connection terminates.
func (c *RPCConn) Done() <-chan struct{} {
	return c.done
}

// Err returns the terminal error after Done is closed.
func (c *RPCConn) Err() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.closeErr
}

// Close closes the RPC connection, cancels all in-flight handlers, and waits
// for internal goroutines to exit.
func (c *RPCConn) Close() error {
	var err error
	c.shutdown(ErrMuxClosed, &err)
	c.wg.Wait()
	return err
}

func (c *RPCConn) shutdown(cause error, closeErrOut *error) {
	c.closeOnce.Do(func() {
		c.startMu.Lock()
		c.closed = true
		c.startMu.Unlock()

		c.errMu.Lock()
		if c.closeErr == nil {
			c.closeErr = cause
		}
		c.errMu.Unlock()

		c.cancel()
		close(c.done)
		signalChan(c.notifCh)

		err := c.rwc.Close()
		if closeErrOut != nil {
			*closeErrOut = err
		}

		c.pendingMu.Lock()
		for id, call := range c.pending {
			close(call.ch)
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()

		c.inFlightMu.Lock()
		for id, cancel := range c.inFlight {
			cancel()
			delete(c.inFlight, id)
		}
		c.inFlightMu.Unlock()
	})
}

// Call invokes a remote RPC method and decodes the JSON result into out (if non-nil).
// Canceling ctx sends a $/cancelRequest notification to the peer.
func (c *RPCConn) Call(ctx context.Context, method string, params any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-c.done:
		return c.closedErr()
	default:
	}

	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("remoteproto: marshal params for %s: %w", method, err)
		}
		rawParams = b
	}

	id := c.nextID.Add(1)
	call := &pendingCall{ch: make(chan rpcEnvelope, 1)}

	c.pendingMu.Lock()
	select {
	case <-c.done:
		c.pendingMu.Unlock()
		return c.closedErr()
	default:
		c.pending[id] = call
		c.pendingMu.Unlock()
	}

	if err := c.writeEnvelope(rpcEnvelope{ID: &id, Method: method, Params: rawParams}); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return err
	}

	select {
	case resp, ok := <-call.ch:
		if !ok {
			return c.closedErr()
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 && !bytes.Equal(bytes.TrimSpace(resp.Result), []byte("null")) {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("remoteproto: unmarshal result for %s: %w", method, err)
			}
		}
		return nil

	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		// Best-effort cancellation propagation to peer.
		raw, _ := json.Marshal(cancelParams{ID: id})
		_ = c.writeEnvelope(rpcEnvelope{Method: MethodCancelRequest, Params: raw})
		return ctx.Err()

	case <-c.done:
		return c.closedErr()
	}
}

// Notify sends a one-way notification to the peer.
func (c *RPCConn) Notify(ctx context.Context, method string, params any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-c.done:
		return c.closedErr()
	default:
	}
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("remoteproto: marshal notification %s: %w", method, err)
		}
		rawParams = b
	}
	return c.writeEnvelope(rpcEnvelope{Method: method, Params: rawParams})
}

func (c *RPCConn) closedErr() error {
	if err := c.Err(); err != nil {
		return err
	}
	return ErrMuxClosed
}

func (c *RPCConn) writeEnvelope(env rpcEnvelope) error {
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	if len(raw) > MaxRPCMessageSize {
		return ErrTooLarge
	}

	var flags uint8
	payload := raw
	if len(raw) > CompressThreshold {
		var compressed bytes.Buffer
		gz := gzip.NewWriter(&compressed)
		if _, err := gz.Write(raw); err == nil && gz.Close() == nil && compressed.Len() < len(raw) {
			flags |= RPCFlagGzip
			payload = compressed.Bytes()
		}
	}

	var hdr [rpcFrameHeaderSize]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(len(payload)))
	hdr[4] = flags

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := writeFull(c.rwc, hdr[:]); err != nil {
		return err
	}
	return writeFull(c.rwc, payload)
}

func (c *RPCConn) readEnvelope() (rpcEnvelope, error) {
	var hdr [rpcFrameHeaderSize]byte
	if _, err := io.ReadFull(c.rwc, hdr[:]); err != nil {
		return rpcEnvelope{}, err
	}
	length := binary.BigEndian.Uint32(hdr[0:4])
	flags := hdr[4]
	if uint64(length) > MaxRPCMessageSize {
		return rpcEnvelope{}, fmt.Errorf("%w: RPC frame length %d exceeds limit", ErrProtocol, length)
	}

	payload := make([]byte, length)
	if _, err := io.ReadFull(c.rwc, payload); err != nil {
		return rpcEnvelope{}, err
	}

	raw := payload
	if flags&RPCFlagGzip != 0 {
		gz, err := gzip.NewReader(bytes.NewReader(payload))
		if err != nil {
			return rpcEnvelope{}, fmt.Errorf("%w: invalid gzip payload: %v", ErrProtocol, err)
		}
		decoded, err := io.ReadAll(io.LimitReader(gz, MaxRPCMessageSize+1))
		closeErr := gz.Close()
		if err != nil {
			return rpcEnvelope{}, fmt.Errorf("%w: gunzip payload: %v", ErrProtocol, err)
		}
		if closeErr != nil {
			return rpcEnvelope{}, fmt.Errorf("%w: gunzip close: %v", ErrProtocol, closeErr)
		}
		if len(decoded) > MaxRPCMessageSize {
			return rpcEnvelope{}, ErrTooLarge
		}
		raw = decoded
	}

	var env rpcEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return rpcEnvelope{}, fmt.Errorf("%w: invalid JSON-RPC payload: %v", ErrProtocol, err)
	}
	return env, nil
}

func (c *RPCConn) readLoop() {
	defer c.wg.Done()
	for {
		env, err := c.readEnvelope()
		if err != nil {
			c.shutdown(err, nil)
			return
		}

		switch {
		case env.ID != nil && env.Method != "":
			c.dispatchRequest(*env.ID, env.Method, env.Params)
		case env.ID == nil && env.Method != "":
			if env.Method == MethodCancelRequest {
				c.handleCancel(env.Params)
			} else {
				c.enqueueNotification(env.Method, env.Params)
			}
		case env.ID != nil && env.Method == "":
			c.dispatchResponse(*env.ID, env)
		}
	}
}

func (c *RPCConn) dispatchResponse(id uint64, env rpcEnvelope) {
	c.pendingMu.Lock()
	call, ok := c.pending[id]
	if ok {
		delete(c.pending, id)
	}
	c.pendingMu.Unlock()
	if ok {
		call.ch <- env
	}
}

func (c *RPCConn) handleCancel(params json.RawMessage) {
	var cp cancelParams
	if err := json.Unmarshal(params, &cp); err != nil {
		return
	}
	c.inFlightMu.Lock()
	cancel, ok := c.inFlight[cp.ID]
	c.inFlightMu.Unlock()
	if ok {
		cancel()
	}
}

func (c *RPCConn) dispatchRequest(id uint64, method string, params json.RawMessage) {
	c.handlersMu.RLock()
	handler := c.handlers[method]
	c.handlersMu.RUnlock()

	if handler == nil {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			_ = c.writeEnvelope(rpcEnvelope{
				ID:    &id,
				Error: NewRPCErrorf(CodeMethodNotFound, "unknown method %q", method),
			})
		}()
		return
	}

	reqCtx, cancel := context.WithCancel(c.ctx)
	c.inFlightMu.Lock()
	c.inFlight[id] = cancel
	c.inFlightMu.Unlock()

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() {
			c.inFlightMu.Lock()
			delete(c.inFlight, id)
			c.inFlightMu.Unlock()
			cancel()
		}()

		result, err := handler(reqCtx, params)
		if err != nil {
			_ = c.writeEnvelope(rpcEnvelope{ID: &id, Error: toRPCError(err)})
			return
		}
		var raw json.RawMessage
		if result != nil {
			b, marshalErr := json.Marshal(result)
			if marshalErr != nil {
				_ = c.writeEnvelope(rpcEnvelope{ID: &id, Error: NewRPCError(CodeInternal, marshalErr.Error())})
				return
			}
			raw = b
		}
		_ = c.writeEnvelope(rpcEnvelope{ID: &id, Result: raw})
	}()
}

func (c *RPCConn) enqueueNotification(method string, params json.RawMessage) {
	c.notifMu.Lock()
	c.notifQ = append(c.notifQ, queuedNotification{method: method, params: params})
	c.notifMu.Unlock()
	signalChan(c.notifCh)
}

func (c *RPCConn) notifyLoop() {
	defer c.wg.Done()
	for {
		c.notifMu.Lock()
		if len(c.notifQ) > 0 {
			item := c.notifQ[0]
			c.notifQ[0] = queuedNotification{}
			c.notifQ = c.notifQ[1:]
			if len(c.notifQ) == 0 {
				c.notifQ = nil
			}
			c.notifMu.Unlock()

			c.handlersMu.RLock()
			handler := c.notifyHandle[item.method]
			c.handlersMu.RUnlock()
			if handler != nil {
				handler(c.ctx, item.params)
			}
			continue
		}
		c.notifMu.Unlock()

		select {
		case <-c.done:
			return
		case <-c.notifCh:
		}
	}
}

func toRPCError(err error) *RPCError {
	if rpcErr, ok := errors.AsType[*RPCError](err); ok {
		return rpcErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return NewRPCError(CodeCanceled, err.Error())
	}
	return NewRPCError(ErrorCodeOf(err), err.Error())
}
