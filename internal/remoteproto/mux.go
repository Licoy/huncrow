package remoteproto

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// FrameType identifies the kind of multiplexed wire frame.
type FrameType uint8

const (
	FrameOpen         FrameType = 1
	FrameData         FrameType = 2
	FrameClose        FrameType = 3
	FrameReset        FrameType = 4
	FrameWindowUpdate FrameType = 5
	FramePing         FrameType = 6
	FramePong         FrameType = 7
)

const (
	// FrameHeaderSize is the fixed 10-byte big-endian wire header size:
	// StreamID (4) + FrameType (1) + Flags (1) + Length (4).
	FrameHeaderSize = 10

	// ControlStreamID is the reserved bidirectional control stream (Stream 0).
	ControlStreamID uint32 = 0

	// DefaultWindowSize is the initial per-stream receive credit window (256 KiB).
	DefaultWindowSize = 256 * 1024

	// MaxDataChunk bounds each FrameData payload so control frames and pings
	// can preempt bulk transfers between chunks.
	MaxDataChunk = 32 * 1024

	// MaxFramePayload rejects corrupt or oversized wire frames before allocation.
	MaxFramePayload = 16 * 1024 * 1024

	windowUpdateThreshold = DefaultWindowSize / 4
	maxPendingAccepts     = 1024
	maxNormalQueuedFrames = 64
)

// Frame flag bits.
const (
	FlagCompressed uint8 = 1 << 0
)

var (
	ErrMuxClosed    = errors.New("remoteproto: mux closed")
	ErrStreamClosed = errors.New("remoteproto: stream closed")
	ErrStreamReset  = errors.New("remoteproto: stream reset")
	ErrProtocol     = errors.New("remoteproto: protocol error")
)

type wireFrame struct {
	streamID uint32
	typ      FrameType
	flags    uint8
	payload  []byte
}

// Mux multiplexes independent flow-controlled streams over a single
// io.ReadWriteCloser transport. Stream 0 is pre-opened on both peers as the
// high-priority control stream. All methods are safe for concurrent use.
type Mux struct {
	rwc      io.ReadWriteCloser
	isServer bool

	nextStreamID atomic.Uint32
	nextPingID   atomic.Uint64

	streamsMu sync.Mutex
	streams   map[uint32]*Stream
	control   *Stream

	acceptMu sync.Mutex
	acceptQ  []*Stream
	acceptCh chan struct{}

	pingsMu sync.Mutex
	pings   map[uint64]chan struct{}

	writeMu       sync.Mutex
	highQueue     []wireFrame
	normalQueue   []wireFrame
	writeNotify   chan struct{}
	normalSpaceCh chan struct{}

	closeOnce sync.Once
	rwcOnce   sync.Once
	done      chan struct{}
	errMu     sync.Mutex
	closeErr  error

	wg sync.WaitGroup
}

// NewMux wraps rwc in a multiplexed session and starts its background I/O loops.
// Client peers allocate odd stream IDs (1, 3, ...); server peers allocate even
// stream IDs (2, 4, ...). Stream 0 is immediately available via ControlStream.
func NewMux(rwc io.ReadWriteCloser, isServer bool) *Mux {
	m := &Mux{
		rwc:           rwc,
		isServer:      isServer,
		streams:       make(map[uint32]*Stream),
		acceptCh:      make(chan struct{}, 1),
		pings:         make(map[uint64]chan struct{}),
		writeNotify:   make(chan struct{}, 1),
		normalSpaceCh: make(chan struct{}, 1),
		done:          make(chan struct{}),
	}
	if isServer {
		m.nextStreamID.Store(0) // First Add(2) yields 2.
	} else {
		m.nextStreamID.Store(1) // First stream ID is 1 (handled via Add(2)-2).
	}
	ctrl := newStream(m, ControlStreamID)
	m.control = ctrl
	m.streams[ControlStreamID] = ctrl

	m.wg.Add(2)
	go m.readLoop()
	go m.writeLoop()
	return m
}

// ControlStream returns the pre-opened Stream 0 used for high-priority RPC traffic.
func (m *Mux) ControlStream() *Stream {
	return m.control
}

// Done returns a channel that closes when the mux terminates.
func (m *Mux) Done() <-chan struct{} {
	return m.done
}

// Err returns the terminal error after Done is closed, or nil while active.
func (m *Mux) Err() error {
	m.errMu.Lock()
	defer m.errMu.Unlock()
	return m.closeErr
}

func (m *Mux) closedErr() error {
	if err := m.Err(); err != nil {
		return err
	}
	return ErrMuxClosed
}

// Close shuts down the mux, closes the underlying transport, and waits for all
// background goroutines to exit. Close is idempotent.
func (m *Mux) Close() error {
	var rwcErr error
	m.shutdown(ErrMuxClosed, &rwcErr)
	m.wg.Wait()
	return rwcErr
}

func (m *Mux) shutdown(cause error, rwcErrOut *error) {
	m.closeOnce.Do(func() {
		m.errMu.Lock()
		if m.closeErr == nil {
			m.closeErr = cause
		}
		m.errMu.Unlock()

		close(m.done)
		m.wakeAll()
	})
	m.rwcOnce.Do(func() {
		err := m.rwc.Close()
		if rwcErrOut != nil {
			*rwcErrOut = err
		}
	})
}

func (m *Mux) wakeAll() {
	signalChan(m.writeNotify)
	signalChan(m.normalSpaceCh)
	signalChan(m.acceptCh)

	m.streamsMu.Lock()
	streams := make([]*Stream, 0, len(m.streams))
	for _, s := range m.streams {
		streams = append(streams, s)
	}
	m.streamsMu.Unlock()
	for _, s := range streams {
		s.notifyShutdown()
	}

	m.pingsMu.Lock()
	for id, ch := range m.pings {
		close(ch)
		delete(m.pings, id)
	}
	m.pingsMu.Unlock()
}

// OpenStream opens a new bidirectional multiplexed stream.
func (m *Mux) OpenStream(ctx context.Context) (*Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-m.done:
		return nil, m.closedErr()
	default:
	}

	var id uint32
	if m.isServer {
		id = m.nextStreamID.Add(2)
	} else {
		id = m.nextStreamID.Add(2) - 2
	}
	if id == ControlStreamID {
		return nil, fmt.Errorf("%w: stream ID space exhausted", ErrProtocol)
	}

	s := newStream(m, id)
	m.streamsMu.Lock()
	select {
	case <-m.done:
		m.streamsMu.Unlock()
		return nil, m.closedErr()
	default:
		m.streams[id] = s
		m.streamsMu.Unlock()
	}

	m.enqueueHigh(wireFrame{streamID: id, typ: FrameOpen})
	return s, nil
}

// AcceptStream waits for and returns the next peer-initiated non-control stream.
func (m *Mux) AcceptStream(ctx context.Context) (*Stream, error) {
	for {
		m.acceptMu.Lock()
		if len(m.acceptQ) > 0 {
			s := m.acceptQ[0]
			m.acceptQ[0] = nil
			m.acceptQ = m.acceptQ[1:]
			if len(m.acceptQ) == 0 {
				m.acceptQ = nil
			}
			m.acceptMu.Unlock()
			return s, nil
		}
		m.acceptMu.Unlock()

		select {
		case <-m.done:
			return nil, m.closedErr()
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-m.acceptCh:
		}
	}
}

// Ping sends a high-priority keepalive ping and waits for the matching pong.
func (m *Mux) Ping(ctx context.Context) (time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	select {
	case <-m.done:
		return 0, m.closedErr()
	default:
	}

	pingID := m.nextPingID.Add(1)
	ch := make(chan struct{})

	m.pingsMu.Lock()
	select {
	case <-m.done:
		m.pingsMu.Unlock()
		return 0, m.closedErr()
	default:
		m.pings[pingID] = ch
		m.pingsMu.Unlock()
	}

	payload := make([]byte, 8)
	binary.BigEndian.PutUint64(payload, pingID)
	start := time.Now()
	m.enqueueHigh(wireFrame{streamID: ControlStreamID, typ: FramePing, payload: payload})

	select {
	case <-ch:
		select {
		case <-m.done:
			return 0, m.closedErr()
		default:
			return time.Since(start), nil
		}
	case <-m.done:
		return 0, m.closedErr()
	case <-ctx.Done():
		m.pingsMu.Lock()
		delete(m.pings, pingID)
		m.pingsMu.Unlock()
		return 0, ctx.Err()
	}
}

func (m *Mux) enqueueHigh(f wireFrame) {
	m.writeMu.Lock()
	m.highQueue = append(m.highQueue, f)
	m.writeMu.Unlock()
	signalChan(m.writeNotify)
}

func (m *Mux) enqueueNormal(s *Stream, f wireFrame) error {
	for {
		m.writeMu.Lock()
		select {
		case <-m.done:
			m.writeMu.Unlock()
			return m.closedErr()
		default:
		}
		if s.isReset() {
			m.writeMu.Unlock()
			return ErrStreamReset
		}
		if len(m.normalQueue) < maxNormalQueuedFrames {
			m.normalQueue = append(m.normalQueue, f)
			m.writeMu.Unlock()
			signalChan(m.writeNotify)
			return nil
		}
		m.writeMu.Unlock()

		select {
		case <-m.normalSpaceCh:
		case <-s.sendCh:
		case <-m.done:
			return m.closedErr()
		}
	}
}

func (m *Mux) writeLoop() {
	defer m.wg.Done()
	var hdr [FrameHeaderSize]byte

	for {
		f, ok := m.popNextFrame()
		if !ok {
			select {
			case <-m.done:
				return
			case <-m.writeNotify:
				continue
			}
		}

		binary.BigEndian.PutUint32(hdr[0:4], f.streamID)
		hdr[4] = uint8(f.typ)
		hdr[5] = f.flags
		binary.BigEndian.PutUint32(hdr[6:10], uint32(len(f.payload)))

		if err := writeFull(m.rwc, hdr[:]); err != nil {
			m.shutdown(err, nil)
			return
		}
		if len(f.payload) > 0 {
			if err := writeFull(m.rwc, f.payload); err != nil {
				m.shutdown(err, nil)
				return
			}
		}
	}
}

func (m *Mux) popNextFrame() (wireFrame, bool) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	if len(m.highQueue) > 0 {
		f := m.highQueue[0]
		m.highQueue[0] = wireFrame{}
		m.highQueue = m.highQueue[1:]
		if len(m.highQueue) == 0 {
			m.highQueue = nil
		}
		return f, true
	}
	if len(m.normalQueue) > 0 {
		f := m.normalQueue[0]
		m.normalQueue[0] = wireFrame{}
		m.normalQueue = m.normalQueue[1:]
		if len(m.normalQueue) == 0 {
			m.normalQueue = nil
		}
		signalChan(m.normalSpaceCh)
		return f, true
	}
	return wireFrame{}, false
}

func (m *Mux) readLoop() {
	defer m.wg.Done()
	var hdr [FrameHeaderSize]byte

	for {
		if _, err := io.ReadFull(m.rwc, hdr[:]); err != nil {
			m.shutdown(err, nil)
			return
		}

		streamID := binary.BigEndian.Uint32(hdr[0:4])
		typ := FrameType(hdr[4])
		flags := hdr[5]
		length := binary.BigEndian.Uint32(hdr[6:10])
		if length > MaxFramePayload {
			m.shutdown(fmt.Errorf("%w: frame length %d exceeds limit %d", ErrProtocol, length, MaxFramePayload), nil)
			return
		}

		var payload []byte
		if length > 0 {
			payload = make([]byte, length)
			if _, err := io.ReadFull(m.rwc, payload); err != nil {
				m.shutdown(err, nil)
				return
			}
		}

		if err := m.handleFrame(streamID, typ, flags, payload); err != nil {
			m.shutdown(err, nil)
			return
		}
	}
}

func (m *Mux) handleFrame(streamID uint32, typ FrameType, _ uint8, payload []byte) error {
	switch typ {
	case FramePing:
		if len(payload) != 8 {
			return fmt.Errorf("%w: invalid ping payload length %d", ErrProtocol, len(payload))
		}
		m.enqueueHigh(wireFrame{streamID: ControlStreamID, typ: FramePong, payload: payload})
		return nil

	case FramePong:
		if len(payload) != 8 {
			return fmt.Errorf("%w: invalid pong payload length %d", ErrProtocol, len(payload))
		}
		pingID := binary.BigEndian.Uint64(payload)
		m.pingsMu.Lock()
		ch, ok := m.pings[pingID]
		if ok {
			delete(m.pings, pingID)
		}
		m.pingsMu.Unlock()
		if ok {
			close(ch)
		}
		return nil

	case FrameOpen:
		if streamID == ControlStreamID {
			return fmt.Errorf("%w: cannot open reserved control stream 0", ErrProtocol)
		}
		m.streamsMu.Lock()
		if _, exists := m.streams[streamID]; exists {
			m.streamsMu.Unlock()
			return fmt.Errorf("%w: duplicate stream %d", ErrProtocol, streamID)
		}
		s := newStream(m, streamID)
		m.streams[streamID] = s
		m.streamsMu.Unlock()

		m.acceptMu.Lock()
		if len(m.acceptQ) >= maxPendingAccepts {
			m.acceptMu.Unlock()
			m.removeStream(streamID)
			s.handleReset()
			m.enqueueHigh(wireFrame{streamID: streamID, typ: FrameReset})
			return nil
		}
		m.acceptQ = append(m.acceptQ, s)
		m.acceptMu.Unlock()
		signalChan(m.acceptCh)
		return nil

	case FrameData:
		s := m.getStream(streamID)
		if s == nil {
			if streamID != ControlStreamID {
				m.enqueueHigh(wireFrame{streamID: streamID, typ: FrameReset})
			}
			return nil
		}
		if err := s.handleData(payload); err != nil {
			s.handleReset()
			m.removeStream(streamID)
			m.enqueueHigh(wireFrame{streamID: streamID, typ: FrameReset})
		}
		return nil

	case FrameClose:
		s := m.getStream(streamID)
		if s != nil {
			if s.handleRemoteClose() {
				m.removeStream(streamID)
			}
		}
		return nil

	case FrameReset:
		s := m.getStream(streamID)
		if s != nil {
			s.handleReset()
			m.removeStream(streamID)
		}
		return nil

	case FrameWindowUpdate:
		if len(payload) != 4 {
			return fmt.Errorf("%w: invalid window update length %d", ErrProtocol, len(payload))
		}
		delta := binary.BigEndian.Uint32(payload)
		if delta == 0 {
			return fmt.Errorf("%w: zero window update", ErrProtocol)
		}
		s := m.getStream(streamID)
		if s != nil {
			s.handleWindowUpdate(delta)
		}
		return nil

	default:
		return fmt.Errorf("%w: unknown frame type %d", ErrProtocol, typ)
	}
}

func (m *Mux) getStream(id uint32) *Stream {
	m.streamsMu.Lock()
	defer m.streamsMu.Unlock()
	return m.streams[id]
}

func (m *Mux) removeStream(id uint32) {
	if id == ControlStreamID {
		return
	}
	m.streamsMu.Lock()
	delete(m.streams, id)
	m.streamsMu.Unlock()
}

// Stream is a single bidirectional, flow-controlled stream inside a Mux.
// It implements io.ReadWriteCloser plus half-close (CloseWrite) and Reset.
type Stream struct {
	mux *Mux
	id  uint32

	readMu  sync.Mutex
	writeMu sync.Mutex

	mu               sync.Mutex
	recvBuf          bytes.Buffer
	recvWindow       int64
	recvConsumed     int64
	sendWindow       int64
	remoteClosed     bool
	localWriteClosed bool
	localReadClosed  bool
	reset            bool

	recvCh chan struct{}
	sendCh chan struct{}
}

func newStream(m *Mux, id uint32) *Stream {
	return &Stream{
		mux:        m,
		id:         id,
		recvWindow: DefaultWindowSize,
		sendWindow: DefaultWindowSize,
		recvCh:     make(chan struct{}, 1),
		sendCh:     make(chan struct{}, 1),
	}
}

// ID returns the stream's identifier. Stream 0 is the control stream.
func (s *Stream) ID() uint32 {
	return s.id
}

func (s *Stream) isReset() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reset
}

func (s *Stream) notifyShutdown() {
	signalChan(s.recvCh)
	signalChan(s.sendCh)
}

func (s *Stream) handleData(payload []byte) error {
	s.mu.Lock()
	if s.reset || s.localReadClosed || s.remoteClosed {
		s.mu.Unlock()
		return nil
	}
	if int64(len(payload)) > s.recvWindow {
		s.mu.Unlock()
		return fmt.Errorf("%w: stream %d exceeded receive window", ErrProtocol, s.id)
	}
	s.recvWindow -= int64(len(payload))
	s.recvBuf.Write(payload)
	s.mu.Unlock()
	signalChan(s.recvCh)
	return nil
}

func (s *Stream) handleRemoteClose() (canRemove bool) {
	s.mu.Lock()
	s.remoteClosed = true
	canRemove = s.localWriteClosed && s.localReadClosed
	s.mu.Unlock()
	signalChan(s.recvCh)
	return canRemove
}

func (s *Stream) handleReset() {
	s.mu.Lock()
	s.reset = true
	s.recvBuf.Reset()
	s.mu.Unlock()
	signalChan(s.recvCh)
	signalChan(s.sendCh)
}

func (s *Stream) handleWindowUpdate(delta uint32) {
	s.mu.Lock()
	s.sendWindow += int64(delta)
	s.mu.Unlock()
	signalChan(s.sendCh)
}

// Read reads buffered bytes from the stream and replenishes peer credit once
// enough bytes have been consumed.
func (s *Stream) Read(p []byte) (int, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()

	if len(p) == 0 {
		return 0, nil
	}

	for {
		var windowDelta uint32
		s.mu.Lock()
		if s.recvBuf.Len() > 0 {
			n, _ := s.recvBuf.Read(p)
			if s.recvBuf.Len() == 0 {
				s.recvBuf.Reset()
			}
			s.recvConsumed += int64(n)
			if !s.remoteClosed && !s.reset && !s.localReadClosed && s.recvConsumed >= windowUpdateThreshold {
				windowDelta = uint32(s.recvConsumed)
				s.recvWindow += s.recvConsumed
				s.recvConsumed = 0
			}
			s.mu.Unlock()
			if windowDelta > 0 {
				s.sendWindowUpdate(windowDelta)
			}
			return n, nil
		}
		if s.reset {
			s.mu.Unlock()
			return 0, ErrStreamReset
		}
		if s.localReadClosed {
			s.mu.Unlock()
			return 0, ErrStreamClosed
		}
		if s.remoteClosed {
			s.mu.Unlock()
			return 0, io.EOF
		}
		s.mu.Unlock()

		select {
		case <-s.recvCh:
		case <-s.mux.done:
			// Drain any final bytes that arrived before shutdown.
			s.mu.Lock()
			if s.recvBuf.Len() > 0 {
				n, _ := s.recvBuf.Read(p)
				s.mu.Unlock()
				return n, nil
			}
			remoteClosed := s.remoteClosed
			reset := s.reset
			s.mu.Unlock()
			if reset {
				return 0, ErrStreamReset
			}
			if remoteClosed {
				return 0, io.EOF
			}
			return 0, s.mux.closedErr()
		}
	}
}

func (s *Stream) sendWindowUpdate(delta uint32) {
	payload := make([]byte, 4)
	binary.BigEndian.PutUint32(payload, delta)
	s.mux.enqueueHigh(wireFrame{streamID: s.id, typ: FrameWindowUpdate, payload: payload})
}

// Write transmits p in flow-controlled chunks respecting the peer's receive window.
func (s *Stream) Write(p []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if len(p) == 0 {
		return 0, nil
	}

	written := 0
	for len(p) > 0 {
		s.mu.Lock()
		if s.reset {
			s.mu.Unlock()
			return written, ErrStreamReset
		}
		if s.localWriteClosed {
			s.mu.Unlock()
			return written, ErrStreamClosed
		}
		avail := s.sendWindow
		if avail <= 0 {
			s.mu.Unlock()
			select {
			case <-s.sendCh:
				continue
			case <-s.mux.done:
				return written, s.mux.closedErr()
			}
		}

		chunkLen := len(p)
		if int64(chunkLen) > avail {
			chunkLen = int(avail)
		}
		if chunkLen > MaxDataChunk {
			chunkLen = MaxDataChunk
		}
		s.sendWindow -= int64(chunkLen)
		s.mu.Unlock()

		chunk := make([]byte, chunkLen)
		copy(chunk, p[:chunkLen])
		frame := wireFrame{streamID: s.id, typ: FrameData, payload: chunk}

		if s.id == ControlStreamID {
			select {
			case <-s.mux.done:
				return written, s.mux.closedErr()
			default:
			}
			s.mux.enqueueHigh(frame)
		} else {
			if err := s.mux.enqueueNormal(s, frame); err != nil {
				return written, err
			}
		}

		p = p[chunkLen:]
		written += chunkLen
	}
	return written, nil
}

// CloseWrite half-closes the local write direction, signaling EOF to the peer
// while still allowing reads until the peer closes its write side.
func (s *Stream) CloseWrite() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	if s.localWriteClosed || s.reset {
		s.mu.Unlock()
		return nil
	}
	s.localWriteClosed = true
	canRemove := s.remoteClosed && s.localReadClosed
	s.mu.Unlock()

	signalChan(s.sendCh)

	frame := wireFrame{streamID: s.id, typ: FrameClose}
	if s.id == ControlStreamID {
		s.mux.enqueueHigh(frame)
	} else {
		// Enqueue on the normal queue so FrameClose never overtakes prior FrameData.
		_ = s.mux.enqueueNormal(s, frame)
	}
	if canRemove {
		s.mux.removeStream(s.id)
	}
	return nil
}

// Reset immediately aborts the stream in both directions.
func (s *Stream) Reset() error {
	s.mu.Lock()
	alreadyReset := s.reset
	s.reset = true
	s.localReadClosed = true
	s.localWriteClosed = true
	s.recvBuf.Reset()
	s.mu.Unlock()

	signalChan(s.recvCh)
	signalChan(s.sendCh)

	if !alreadyReset {
		s.mux.removeStream(s.id)
		s.mux.enqueueHigh(wireFrame{streamID: s.id, typ: FrameReset})
	}
	return nil
}

// Close closes both directions of the stream. If the peer has not finished
// sending, a FrameReset is sent so the peer does not stall on flow control.
func (s *Stream) Close() error {
	s.mu.Lock()
	alreadyDone := s.reset || (s.localReadClosed && s.localWriteClosed)
	needReset := !s.remoteClosed && !s.reset
	needClose := !needReset && !s.localWriteClosed && !s.reset
	s.localReadClosed = true
	s.localWriteClosed = true
	if needReset {
		s.reset = true
		s.recvBuf.Reset()
	}
	s.mu.Unlock()

	signalChan(s.recvCh)
	signalChan(s.sendCh)

	if alreadyDone {
		return nil
	}
	s.mux.removeStream(s.id)
	if needReset {
		s.mux.enqueueHigh(wireFrame{streamID: s.id, typ: FrameReset})
		return nil
	}
	if needClose {
		frame := wireFrame{streamID: s.id, typ: FrameClose}
		if s.id == ControlStreamID {
			s.mux.enqueueHigh(frame)
		} else {
			_ = s.mux.enqueueNormal(s, frame)
		}
	}
	return nil
}

// WriteBulk writes data to stream, transparently gzip-compressing payloads
// larger than CompressThreshold with a 1-byte header flag, and half-closes the
// stream write side.
func WriteBulk(s *Stream, data []byte) error {
	if len(data) > CompressThreshold {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(data); err != nil {
			return err
		}
		if err := gz.Close(); err != nil {
			return err
		}
		if buf.Len() < len(data) {
			if err := writeFull(s, []byte{FlagCompressed}); err != nil {
				return err
			}
			if err := writeFull(s, buf.Bytes()); err != nil {
				return err
			}
			return s.CloseWrite()
		}
	}
	if err := writeFull(s, []byte{0}); err != nil {
		return err
	}
	if len(data) > 0 {
		if err := writeFull(s, data); err != nil {
			return err
		}
	}
	return s.CloseWrite()
}

// ReadBulk reads a payload written by WriteBulk up to maxBytes (0 uses 256 MiB).
func ReadBulk(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 256 << 20
	}
	var hdr [1]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	var src io.Reader = r
	if hdr[0]&FlagCompressed != 0 {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		src = gz
	}
	data, err := io.ReadAll(io.LimitReader(src, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

func writeFull(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}

func signalChan(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
