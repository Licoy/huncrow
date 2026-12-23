package app

import (
	"context"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/locales"
)

// sessions returns every conversation of the window: the one showing, then
// those in the background. The slice is the caller's.
func (s *aiChatState) sessions() []*aiChatSession {
	all := make([]*aiChatSession, 0, len(s.background)+1)
	if s.chat != nil {
		all = append(all, s.chat)
	}
	return append(all, s.background...)
}

// live reports whether the window still has chat.
func (s *aiChatState) live(chat *aiChatSession) bool {
	return chat != nil && (s.chat == chat || slices.Contains(s.background, chat))
}

// find returns the connected conversation with this ID, or nil.
func (s *aiChatState) find(id agents.ChatID) *aiChatSession {
	if id == "" {
		return nil
	}
	for _, chat := range s.sessions() {
		if chat.info.ID == id {
			return chat
		}
	}
	return nil
}

// findBackground returns the background conversation attached to an agent's
// session, or nil.
func (s *aiChatState) findBackground(agentID, sessionID string) *aiChatSession {
	for _, chat := range s.background {
		if sessionID != "" && chat.agent.ID == agentID && chat.info.SessionID == sessionID {
			return chat
		}
	}
	return nil
}

// aiSessionKey identifies an agent's own session.
type aiSessionKey struct{ agent, session string }

// title names the conversation, or returns "" before it has anything to go by.
func (c *aiChatSession) title() string {
	if title := strings.TrimSpace(c.transcript.Title); title != "" {
		return title
	}
	return c.firstPrompt
}

// aiChatActivity is how a conversation in the background is doing.
type aiChatActivity int

const (
	aiActivityRunning aiChatActivity = iota
	aiActivityWaiting
	aiActivityDone
	aiActivityFailed
)

func (c *aiChatSession) activity() aiChatActivity {
	switch {
	case len(aiPendingPermissions(c.transcript)) > 0:
		return aiActivityWaiting
	case c.running():
		return aiActivityRunning
	case c.status != aiChatReady, c.isRetryableTurnError(len(c.turnErrors) - 1):
		return aiActivityFailed
	default:
		return aiActivityDone
	}
}

func (a aiChatActivity) label() string {
	switch a {
	case aiActivityWaiting:
		return locales.AiToolWaitingApproval()
	case aiActivityRunning:
		return locales.AiToolRunning()
	case aiActivityFailed:
		return locales.AiToolFailed()
	default:
		return locales.AiToolCompleted()
	}
}

// aiChatContext returns the context of chat's requests, which ends when chat
// closes and with the window.
func (w *Workbench) aiChatContext(chat *aiChatSession) context.Context {
	if chat.ctx == nil {
		parent := w.ctx
		if parent == nil {
			parent = context.Background()
		}
		chat.ctx, chat.cancel = context.WithCancel(parent)
	}
	return chat.ctx
}

// aiChatService returns the service chat was opened on.
func (w *Workbench) aiChatService(chat *aiChatSession) *agents.Service {
	if chat.svc == nil {
		chat.svc = w.aiService()
	}
	return chat.svc
}

// closeAIChat drops chat, wherever it is: its requests end, their late results
// are discarded, and what it had not sent yet returns to the composer when it
// was showing. The agent's side ends off the UI thread.
func (w *Workbench) closeAIChat(chat *aiChatSession) {
	if chat == w.ai.chat {
		w.ai.chat = nil
		w.ai.resetOpContext(w.ctx)
		if p := chat.preparing; p != nil {
			w.aiRestorePromptToDraft(p.text, p.refs)
		}
		for _, p := range chat.queue {
			w.aiRestorePromptToDraft(p.text, p.refs)
		}
	} else {
		w.ai.background = slices.DeleteFunc(w.ai.background, func(c *aiChatSession) bool { return c == chat })
	}
	chat.pending, chat.queue = nil, nil
	if chat.cancel != nil {
		chat.cancel()
	}
	svc, id, running := chat.svc, chat.info.ID, chat.running() || chat.transcript.Running
	if svc == nil {
		svc = w.ai.service
	}
	if svc == nil || id == "" {
		return
	}
	closed := w.ai.beginClosing(chat)
	go func() {
		defer close(closed)
		if running {
			_ = svc.Cancel(id)
		}
		svc.CloseChat(id)
	}()
}

// beginClosing returns the channel to close once chat has left its agent.
func (s *aiChatState) beginClosing(chat *aiChatSession) chan struct{} {
	for key, closed := range s.closing {
		select {
		case <-closed:
			delete(s.closing, key)
		default:
		}
	}
	if s.closing == nil {
		s.closing = make(map[aiSessionKey]chan struct{})
	}
	closed := make(chan struct{})
	s.closing[aiSessionKey{chat.agent.ID, chat.info.SessionID}] = closed
	return closed
}

// closeAllAIChats closes every conversation of the window, as when its
// workspace changes or the assistant is turned off.
func (w *Workbench) closeAllAIChats() {
	for _, chat := range w.ai.sessions() {
		w.closeAIChat(chat)
	}
	w.ai.resetOpContext(w.ctx)
}

// releaseAIChat frees the panel for another conversation. One still running,
// or waiting for approval, carries on in the background with its draft; any
// other closes as closeAIChat does, leaving the draft in the composer.
func (w *Workbench) releaseAIChat() {
	chat := w.ai.chat
	if chat == nil {
		w.ai.resetOpContext(w.ctx)
		return
	}
	if !chat.running() || chat.info.ID == "" {
		w.closeAIChat(chat)
		return
	}
	w.aiCloseCompletion()
	chat.draft, chat.refs = w.ai.draft, w.ai.refs
	w.ai.draft, w.ai.refs = "", nil
	w.ai.chat = nil
	w.ai.background = append(w.ai.background, chat)
	w.ai.resetOpContext(w.ctx)
}

// aiShowChat brings a background conversation back to the panel.
func (w *Workbench) aiShowChat(chat *aiChatSession) {
	w.aiCloseHistory()
	if !w.ai.live(chat) {
		return
	}
	w.aiOpen = true
	w.ai.focusInput = true
	if chat == w.ai.chat {
		return
	}
	w.aiCloseCompletion()
	w.aiRestorePendingSendToDraft()
	w.releaseAIChat()
	w.ai.background = slices.DeleteFunc(w.ai.background, func(c *aiChatSession) bool { return c == chat })
	w.ai.chat = chat
	w.ai.selectedAgentID = chat.agent.ID
	// Text left by a conversation that closed joins this one's own draft.
	leftText, leftRefs := w.ai.draft, w.ai.refs
	w.ai.draft, w.ai.refs = chat.draft, chat.refs
	chat.draft, chat.refs = "", nil
	w.aiRestorePromptToDraft(leftText, leftRefs)
}

// aiCloseBackgroundChat ends a background conversation and forgets it.
func (w *Workbench) aiCloseBackgroundChat(chat *aiChatSession) {
	if chat != w.ai.chat && w.ai.live(chat) {
		w.closeAIChat(chat)
	}
}

// aiRestoreToChat returns a prompt that was not sent to chat's draft: the
// composer when it is showing.
func (w *Workbench) aiRestoreToChat(chat *aiChatSession, p aiPendingPrompt) {
	if chat == w.ai.chat {
		w.aiRestorePromptToDraft(p.text, p.refs)
		return
	}
	chat.refs = dedupAIRefs(chat.refs, p.refs...)
	chat.draft = aiJoinDraft(chat.draft, p.text)
}
