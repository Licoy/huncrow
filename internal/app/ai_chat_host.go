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

var (
	errProviderEditorUnavailable = errors.New("provider editor unavailable")
	errProviderEditorReadOnly    = errors.New("provider editor is read-only")
)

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

// OpenProviderDocument distinguishes a closed file from an unavailable editor.
// Only the former allows the provider to use its workspace file on disk.
func (h *aiChatHost) OpenProviderDocument(ctx context.Context, path string) (string, bool, error) {
	var text string
	var open bool
	err := h.providerDocument(ctx, path, func(t *docTab) error {
		if t != nil {
			text, open = t.st.Buffer.String(), true
		}
		return nil
	})
	if err != nil {
		return "", false, err
	}
	return text, open, nil
}

// ApplyProviderEdit compares the approved text and edits it in the same UI
// callback. A tab closed during approval must never fall through to disk.
func (h *aiChatHost) ApplyProviderEdit(ctx context.Context, path, expected, content string) error {
	next := normalizeBufferText(content)
	return h.providerDocument(ctx, path, func(t *docTab) error {
		if t == nil || t.st.Buffer.String() != expected {
			return agents.ErrProviderFileChanged
		}
		if t.st.ReadOnly {
			return errProviderEditorReadOnly
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if expected != next {
			t.st.Buffer.Edit(textEdit(expected, next))
			t.preview = false
		}
		return nil
	})
}

func (h *aiChatHost) providerDocument(ctx context.Context, path string, use func(*docTab) error) error {
	var err error
	if !h.runOnMainCtx(ctx, func() {
		w := h.w
		switch {
		case ctx.Err() != nil:
			err = ctx.Err()
		case !w.aiProviderChatAvailable() || !w.ws.Contains(path):
			err = agents.ErrProviderWorkspace
		default:
			t := w.aiFindOpenTextTab(path)
			if t != nil && (t.access != workspaceDocument || t.scope != nil && t.scope != w.ws) {
				err = agents.ErrProviderWorkspace
				return
			}
			if t == nil && w.tabForPath(path) != nil {
				err = agents.ErrProviderFileChanged
				return
			}
			err = use(t)
		}
	}) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errProviderEditorUnavailable
	}
	return err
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
	// Exactly one of the UI callback and the timeout can claim this work.
	var claimed atomic.Bool
	var ran bool
	h.w.update(func() {
		defer close(done)
		if !h.w.shutDown && ctx.Err() == nil && claimed.CompareAndSwap(false, true) {
			fn()
			ran = true
		}
	})
	timer := time.NewTimer(h.waitTimeout())
	defer timer.Stop()
	select {
	case <-done:
		return ran
	case <-ctx.Done():
	case <-closedCh:
	case <-timer.C:
	}
	if claimed.CompareAndSwap(false, true) {
		return false
	}
	// The callback already started. Never report an in-progress edit as missed.
	<-done
	return ran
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
