package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/locales"
)

func queuedTexts(chat *aiChatSession) []string {
	texts := []string{}
	for _, p := range chat.queue {
		texts = append(texts, p.text)
	}
	return texts
}

func checkQueue(t *testing.T, chat *aiChatSession, paused bool, want ...string) {
	t.Helper()
	if got := queuedTexts(chat); !slices.Equal(got, want) || chat.queuePaused != paused {
		t.Fatalf("queue = %q paused %v, want %q paused %v", got, chat.queuePaused, want, paused)
	}
}

func (turn *aiFakeTurn) check(t *testing.T, chat, text string) {
	t.Helper()
	if string(turn.chat) != chat || len(turn.blocks) == 0 || turn.blocks[0].Text != text {
		t.Fatalf("prompt for %q: %+v, want %q for %q", turn.chat, turn.blocks, text, chat)
	}
}

// queueWorkbench shows conversation "a" replying to "first" with texts queued.
func queueWorkbench(t *testing.T, texts ...string) (*Workbench, *uiQueue, *aiTurnFake, *aiChatSession, *aiFakeTurn) {
	t.Helper()
	w, q := providerChatWorkbench(t)
	f := newAITurnFake(w)
	chat := openFakeChat(w, "agy", "a")
	turn := startFakeTurn(t, w, f, "first")
	for _, text := range texts {
		w.ai.draft = text
		if !w.aiSend(text) || w.ai.draft != "" {
			t.Fatalf("%q was not taken while replying", text)
		}
	}
	return w, q, f, chat, turn
}

func TestAIQueueSendsInOrder(t *testing.T) {
	w, q, f, chat, turn := queueWorkbench(t, "second", "third", "dropped", "edited")
	if w.aiSend("  ") {
		t.Fatal("an empty message was queued")
	}
	checkQueue(t, chat, false, "second", "third", "dropped", "edited")
	f.none(t)
	chat.takeQueued(chat.queue[2].id)
	w.ai.draft = "typing"
	w.aiEditQueued(chat, chat.queue[2].id)
	if w.ai.draft != "typing\nedited" {
		t.Fatalf("draft = %q", w.ai.draft)
	}

	turn.check(t, "a", "first")
	turn.finish(acp.StopEndTurn, nil)
	q.runOne(t)
	turn = f.next(t)
	turn.check(t, "a", "second")
	if !chat.running() || chat.sentCount != 1 || chat.firstPrompt != "first" {
		t.Fatalf("sent %d, first prompt %q", chat.sentCount, chat.firstPrompt)
	}
	checkQueue(t, chat, false, "third")
	turn.finish(acp.StopEndTurn, nil)
	q.runOne(t)
	turn = f.next(t)
	turn.check(t, "a", "third")
	turn.finish(acp.StopEndTurn, nil)
	q.runOne(t)
	if chat.running() || chat.sentCount != 3 || w.ai.draft != "typing\nedited" {
		t.Fatal("the queue should end with the last message, leaving the draft alone")
	}
	var users []string
	for _, e := range chat.transcript.Entries {
		if e.Kind == agents.EntryUser {
			users = append(users, e.Text)
		}
	}
	if !slices.Equal(users, []string{"first", "second", "third"}) {
		t.Fatalf("transcript = %q", users)
	}
}

func TestAIQueuePausesWhenTurnDoesNotComplete(t *testing.T) {
	for name, end := range map[string]func(*Workbench, *aiChatSession, *aiFakeTurn){
		"stopped": func(w *Workbench, chat *aiChatSession, turn *aiFakeTurn) {
			w.aiCancel()
			checkQueue(t, chat, true, "second", "third")
			turn.finish(acp.StopCancelled, nil)
		},
		"failed":    func(_ *Workbench, _ *aiChatSession, turn *aiFakeTurn) { turn.finish("", errors.New("boom")) },
		"cut short": func(_ *Workbench, _ *aiChatSession, turn *aiFakeTurn) { turn.finish(acp.StopMaxTokens, nil) },
		"write deny": func(_ *Workbench, _ *aiChatSession, turn *aiFakeTurn) {
			turn.finish("", agents.ErrProviderPermissionDenied)
		},
		"denied": func(w *Workbench, _ *aiChatSession, turn *aiFakeTurn) {
			w.handleAIEvent(aiPermissionEvent("a", "p"))
			w.aiRespondPermission("p", "no")
			turn.finish(acp.StopEndTurn, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, q, f, chat, turn := queueWorkbench(t, "second", "third")
			end(w, chat, turn)
			q.runOne(t)
			f.none(t)
			checkQueue(t, chat, true, "second", "third")
			if chat.status != aiChatReady {
				t.Fatalf("status = %v", chat.status)
			}

			// A message sent meanwhile is on its own; the queue waits for the user.
			turn = startFakeTurn(t, w, f, "aside")
			turn.finish(acp.StopEndTurn, nil)
			q.runOne(t)
			f.none(t)
			checkQueue(t, chat, true, "second", "third")

			w.aiResumeQueue(chat)
			turn = f.next(t)
			turn.check(t, "a", "second")
			checkQueue(t, chat, false, "third")
			w.aiClearQueue(chat)
			turn.finish(acp.StopEndTurn, nil)
			q.runOne(t)
			f.none(t)
		})
	}
}

func TestAIQueueMessageSentAfterStopGoesOn(t *testing.T) {
	w, q, f, chat, turn := queueWorkbench(t)
	w.aiCancel()
	if !w.aiSend("instead") {
		t.Fatal("not queued while stopping")
	}
	f.none(t)
	turn.finish(acp.StopCancelled, nil)
	q.runOne(t)
	f.next(t).check(t, "a", "instead")
	checkQueue(t, chat, false)
}

func TestAIQueueSendNow(t *testing.T) {
	w, q, f, chat, turn := queueWorkbench(t, "second", "urgent", "third")
	w.aiSendQueuedNow(chat, chat.queue[1].id)
	f.none(t) // the running turn has not ended yet
	checkQueue(t, chat, false, "second", "urgent", "third")
	turn.finish(acp.StopCancelled, nil)
	q.runOne(t)
	turn = f.next(t)
	turn.check(t, "a", "urgent")
	checkQueue(t, chat, false, "second", "third")
	turn.finish(acp.StopEndTurn, nil)
	q.runOne(t)
	turn = f.next(t)
	turn.check(t, "a", "second")

	// Stopping cancels a pending "send now" too.
	w.aiSendQueuedNow(chat, chat.queue[0].id)
	w.aiCancel()
	turn.finish(acp.StopCancelled, nil)
	q.runOne(t)
	f.none(t)
	checkQueue(t, chat, true, "third")
	w.aiSendQueuedNow(chat, chat.queue[0].id)
	f.next(t).check(t, "a", "third")
	checkQueue(t, chat, false)
}

func TestAIQueueSendNowWhilePreparing(t *testing.T) {
	w, q := providerChatWorkbench(t)
	f := newAITurnFake(w)
	chat := openFakeChat(w, "agy", "a")
	w.ai.refs = []agents.Ref{{Kind: agents.RefProject, Path: w.ws.Root()}}
	if !w.aiSend("with refs") || chat.preparing == nil || !w.aiSend("now") {
		t.Fatal("setup")
	}
	w.aiSendQueuedNow(chat, chat.queue[0].id)
	turn := f.next(t)
	turn.check(t, "a", "now")
	checkQueue(t, chat, false, "with refs")
	q.runOne(t) // the abandoned preparation
	f.none(t)
	turn.finish(acp.StopEndTurn, nil)
	q.runOne(t)
	if chat.preparing == nil || len(chat.preparing.refs) != 1 {
		t.Fatal("the message put back lost its references")
	}
	// Stopping before a queued message is sent returns it to the queue.
	w.aiCancel()
	q.runOne(t)
	f.none(t)
	checkQueue(t, chat, true, "with refs")
	if w.ai.draft != "" || chat.running() {
		t.Fatalf("draft = %q", w.ai.draft)
	}
}

func TestAIQueueKeepsMessageThatCannotBeSent(t *testing.T) {
	w, q := providerChatWorkbench(t)
	f := newAITurnFake(w)
	w.aiSelectAgent("provider:agy")
	q.runOne(t)
	chat := w.ai.chat
	turn := startFakeTurn(t, w, f, "first")
	w.aiSend("second")
	w.aiSend("third")
	revoked, cancel := context.WithCancel(t.Context())
	cancel()
	w.trust.ctx = revoked
	turn.finish(acp.StopEndTurn, nil)
	q.runOne(t)
	f.none(t)
	checkQueue(t, chat, true, "second", "third")
}

func TestAIQueueFixesContextWhenQueued(t *testing.T) {
	w, q := providerChatWorkbench(t)
	f := newAITurnFake(w)
	w.aiSelectAgent("provider:agy")
	q.runOne(t)
	turn := startFakeTurn(t, w, f, "first")
	tab := makeEditorTab(1, filepath.Join(w.ws.Root(), "a.txt"), "selected then")
	w.tabs, w.active, w.groupActive[0] = []*docTab{tab}, tab.id, tab.id
	tab.st.Select(0, 8)
	if !w.aiSend("about this") {
		t.Fatal("not queued")
	}
	tab.st.Select(9, 13)
	turn.finish(acp.StopEndTurn, nil)
	q.runOne(t)
	q.runOne(t)
	turn = f.next(t)
	if len(turn.blocks) != 2 || !aiBlockContains(turn.blocks[1], "selected") || aiBlockContains(turn.blocks[1], "then") {
		t.Fatalf("editor context should be the one at the time of sending: %+v", turn.blocks)
	}
}

func aiBlockContains(b acp.ContentBlock, text string) bool {
	return strings.Contains(b.Text, text) || b.Resource != nil && strings.Contains(b.Resource.Text, text)
}

func TestAIQueueGoesOnInBackground(t *testing.T) {
	w, q, f, a, turn := queueWorkbench(t, "second")
	b := openFakeChat(w, "agy", "b")
	turnB := startFakeTurn(t, w, f, "other")
	if !w.aiSend("for b") {
		t.Fatal("not queued")
	}
	turn.finish(acp.StopEndTurn, nil)
	q.runOne(t)
	turn = f.next(t)
	turn.check(t, "a", "second")
	checkQueue(t, a, false)
	checkQueue(t, b, false, "for b")
	if a.sentCount != 1 || b.sentCount != 0 {
		t.Fatal("a queue changed another conversation")
	}
	turnB.finish(acp.StopEndTurn, nil)
	q.runOne(t)
	f.next(t).check(t, "b", "for b")
}

func TestAIQueueSurvivesDisconnect(t *testing.T) {
	w, q, f, chat, turn := queueWorkbench(t, "second", "third")
	w.aiSendQueuedNow(chat, chat.queue[1].id)
	w.handleAIEvent(agents.EventAgentExited{AgentID: "agy", Err: errors.New("crashed")})
	turn.finish("", agents.ErrChatDisconnected)
	q.runOne(t)
	f.none(t)
	checkQueue(t, chat, true, "second", "third")
	w.aiResumeQueue(chat)
	w.aiSendQueuedNow(chat, chat.queue[0].id)
	f.none(t)
	if !slices.Equal(queuedTexts(chat), []string{"second", "third"}) {
		t.Fatal("a disconnected conversation lost its queue")
	}

	// Reconnecting hands the queue to the conversation that takes over, paused.
	w.aiKeepQueue(func() { openFakeChat(w, "agy", "again") })
	next := w.ai.chat
	if next == chat || w.ai.draft != "" {
		t.Fatalf("draft = %q", w.ai.draft)
	}
	checkQueue(t, next, true, "second", "third")
	w.aiSend("newer")
	newer := f.next(t)
	newer.check(t, "again", "newer")
	w.aiSend("last")
	checkQueue(t, next, true, "second", "third", "last")
	if next.queue[2].id == next.queue[0].id || next.queue[2].id == next.queue[1].id {
		t.Fatal("queued messages share an ID")
	}
	w.aiResumeQueue(next)
	checkQueue(t, next, false, "second", "third", "last")
	newer.finish(acp.StopEndTurn, nil)
	q.runOne(t)
	f.next(t).check(t, "again", "second")
}

func TestAIQueueClearedWithItsSession(t *testing.T) {
	w, _, f, a, turn := queueWorkbench(t, "background")
	b := openFakeChat(w, "agy", "b")
	startFakeTurn(t, w, f, "other")
	w.ai.draft = "draft"
	if !w.aiSend("queued") {
		t.Fatal("not queued")
	}
	w.ai.draft = "draft"
	w.resetAIChatOnWorkspaceChange()
	<-turn.ctx.Done()
	if len(a.queue)+len(b.queue) != 0 || w.ai.draft != "draft\nqueued" {
		t.Fatalf("draft = %q, queues %q %q", w.ai.draft, queuedTexts(a), queuedTexts(b))
	}
	f.none(t)
}

func TestAIProviderStopKeepsQueue(t *testing.T) {
	w, q := providerChatWorkbench(t)
	f := newAITurnFake(w)
	w.aiSelectAgent("provider:agy")
	q.runOne(t)
	chat := w.ai.chat
	turn := startFakeTurn(t, w, f, "first")
	w.aiSend("second")
	w.aiSendQueuedNow(chat, chat.queue[0].id)
	if !errors.Is(turn.ctx.Err(), context.Canceled) {
		t.Fatal("sending now should stop the running request")
	}
	q.runOne(t)
	turn = f.next(t)
	turn.check(t, string(chat.info.ID), "second")
	w.aiSend("third")
	w.aiCancel()
	q.runOne(t)
	f.none(t)
	checkQueue(t, chat, true, "third")
	if len(chat.turnErrors) != 0 {
		t.Fatal("stopping is not an error")
	}
}

func TestAIQueueEnterWhileReplying(t *testing.T) {
	w, _, f, chat, _ := queueWorkbench(t)
	w.aiOpen = true
	tt := ui.NewTester(w.View, 1280, 800)
	tt.Frame()
	in, ok := tt.Access(locales.AiInputLabel())
	if !ok {
		t.Fatal("no message input")
	}
	tt.ClickAt(in.Bounds.X+in.Bounds.W/2, in.Bounds.Y+in.Bounds.H/2)
	tt.Compose("ni hao", 6)
	tt.Key(0, ui.KeyEnter) // confirms the composition in the input method
	if len(chat.queue) != 0 {
		t.Fatal("confirming a composition sent the message")
	}
	tt.Type("你好")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	checkQueue(t, chat, false, "你好")
	if w.ai.draft != "" || !chat.running() {
		t.Fatalf("draft = %q", w.ai.draft)
	}
	f.none(t)
	tt.Key(0, ui.KeyEscape)
	checkQueue(t, chat, true, "你好")
}
