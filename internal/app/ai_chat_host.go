package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/idemcp"
	"github.com/Licoy/huncrow/locales"
)

const aiHostTimeout = 5 * time.Second

// aiChatHost bridges agents.Service callbacks from background goroutines onto
// the workbench's main UI thread without deadlocking on window shutdown.
type aiChatHost struct {
	w       *Workbench
	timeout time.Duration
}

func (h *aiChatHost) waitTimeout() time.Duration {
	if h.timeout > 0 {
		return h.timeout
	}
	return aiHostTimeout
}

// Event delivers an agent service event asynchronously onto the UI thread.
func (h *aiChatHost) Event(ev agents.Event) {
	h.w.updateLive(func() {
		h.w.handleAIEvent(ev)
	})
}

// OpenDocument reads an open text editor buffer on the main thread, including
// unsaved changes.
func (h *aiChatHost) OpenDocument(path string) (string, bool) {
	var text string
	var ok bool
	if !h.runOnMain(func() {
		if t := h.w.aiFindOpenTextTab(path); t != nil {
			text = t.st.Buffer.String()
			ok = true
		}
	}) {
		return "", false
	}
	return text, ok
}

// ApplyToOpenDocument replaces the contents of an open text editor buffer on
// the main thread as one undoable edit without saving it to disk.
func (h *aiChatHost) ApplyToOpenDocument(path, content string) (bool, error) {
	var handled bool
	var err error
	if !h.runOnMain(func() {
		t := h.w.aiFindOpenTextTab(path)
		if t == nil {
			return
		}
		if t.st.ReadOnly {
			handled = true
			err = errors.New(locales.AiFileReadOnly())
			return
		}
		normalized := normalizeBufferText(content)
		old := t.st.Buffer.String()
		if old != normalized {
			t.st.Buffer.Edit(textEdit(old, normalized))
		}
		t.preview = false
		handled = true
	}) {
		return false, nil
	}
	return handled, err
}

// EditorContextEnabled reports on the main thread whether global editor context
// sharing is currently enabled for this window.
func (h *aiChatHost) EditorContextEnabled() bool {
	var enabled bool
	if !h.runOnMain(func() {
		enabled = h.w.set.AIIncludeEditorContext && h.w.aiCanConnect()
	}) {
		return false
	}
	return enabled
}

// EditorContext captures a point-in-time snapshot of the workbench's active
// editor and open workspace tabs on the main UI thread.
func (h *aiChatHost) EditorContext(ctx context.Context, chatID agents.ChatID) idemcp.Snapshot {
	snap := idemcp.Snapshot{Available: false, Reason: idemcp.ReasonUnavailable}
	if !h.runOnMainCtx(ctx, func() {
		snap = h.w.aiEditorContextSnapshot(chatID)
	}) {
		return idemcp.Snapshot{Available: false, Reason: idemcp.ReasonUnavailable}
	}
	return snap
}

// runOnMain schedules fn on the UI thread and waits until it completes, the
// window shuts down, or the host timeout elapses.
func (h *aiChatHost) runOnMain(fn func()) bool {
	return h.runOnMainCtx(context.Background(), fn)
}

func (h *aiChatHost) runOnMainCtx(ctx context.Context, fn func()) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	closedCh, closed := h.w.aiHostChannel()
	if closed {
		return false
	}
	if h.w.win == nil && h.w.updateFn == nil {
		return false
	}
	done := make(chan struct{})
	// abandoned keeps fn from running once the caller has given up waiting:
	// the agents service then falls back to the disk, and a late buffer edit
	// would apply the same change twice.
	var abandoned atomic.Bool
	h.w.update(func() {
		defer close(done)
		if !h.w.shutDown && !abandoned.Load() {
			fn()
		}
	})
	timer := time.NewTimer(h.waitTimeout())
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-ctx.Done():
	case <-closedCh:
	case <-timer.C:
	}
	abandoned.Store(true)
	// fn may have started before the flag was set; wait for it to finish so
	// its result is reported rather than lost.
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// aiHostChannel returns a channel closed when the workbench shuts down, and
// reports whether shutdown has already happened. Safe for concurrent calls.
func (w *Workbench) aiHostChannel() (chan struct{}, bool) {
	w.ai.hostMu.Lock()
	defer w.ai.hostMu.Unlock()
	if w.ai.hostClosed {
		return w.ai.hostDone, true
	}
	if w.ai.hostDone == nil {
		w.ai.hostDone = make(chan struct{})
	}
	return w.ai.hostDone, false
}

// closeAIHost signals any blocked Host callbacks to return immediately.
func (w *Workbench) closeAIHost() {
	w.ai.hostMu.Lock()
	defer w.ai.hostMu.Unlock()
	if w.ai.hostClosed {
		return
	}
	w.ai.hostClosed = true
	if w.ai.hostDone == nil {
		w.ai.hostDone = make(chan struct{})
	}
	close(w.ai.hostDone)
}

// aiFindOpenTextTab returns an open text tab matching path, or nil if none.
func (w *Workbench) aiFindOpenTextTab(path string) *docTab {
	if path == "" {
		return nil
	}
	style := w.pathStyle()
	clean := style.Clean(path)
	if t := w.tabForPath(clean); t != nil && t.kind == kindText && t.st != nil && t.st.Buffer != nil {
		return t
	}
	for _, t := range w.tabs {
		if t.kind == kindText && t.st != nil && t.st.Buffer != nil && t.path != "" &&
			style.Equal(style.Clean(t.path), clean) {
			return t
		}
	}
	return nil
}

// normalizeBufferText converts CRLF/CR line endings to LF to match editor.Buffer.
func normalizeBufferText(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}
