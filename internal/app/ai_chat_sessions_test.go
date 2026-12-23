package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/idemcp"
	"github.com/Licoy/huncrow/locales"
)

// aiTurnFake answers prompts under the test's control: each one waits for
// finish, or for its own cancellation.
type aiTurnFake struct {
	started chan *aiFakeTurn
}

type aiFakeTurn struct {
	chat   agents.ChatID
	blocks []acp.ContentBlock
	ctx    context.Context
	result chan aiFakeResult
}

type aiFakeResult struct {
	stop acp.StopReason
	err  error
}

func newAITurnFake(w *Workbench) *aiTurnFake {
	f := &aiTurnFake{started: make(chan *aiFakeTurn, 8)}
	w.ai.promptFn = func(ctx context.Context, id agents.ChatID, blocks []acp.ContentBlock) (acp.StopReason, error) {
		turn := &aiFakeTurn{chat: id, blocks: blocks, ctx: ctx, result: make(chan aiFakeResult, 1)}
		f.started <- turn
		select {
		case r := <-turn.result:
			return r.stop, r.err
		case <-ctx.Done():
			return acp.StopCancelled, ctx.Err()
		}
	}
	return f
}

func (f *aiTurnFake) next(t *testing.T) *aiFakeTurn {
	t.Helper()
	select {
	case turn := <-f.started:
		return turn
	case <-time.After(5 * time.Second):
		t.Fatal("no prompt was sent")
		return nil
	}
}

func (f *aiTurnFake) none(t *testing.T) {
	t.Helper()
	select {
	case turn := <-f.started:
		t.Fatalf("unexpected prompt %+v", turn.blocks)
	default:
	}
}

func (turn *aiFakeTurn) finish(stop acp.StopReason, err error) {
	turn.result <- aiFakeResult{stop, err}
}

// openFakeChat shows a connected conversation with the ACP agent agentID.
func openFakeChat(w *Workbench, agentID, id string) *aiChatSession {
	w.releaseAIChat()
	chat := newAIChatSession(agents.Agent{ID: agentID, Name: agentID, Status: agents.Ready})
	chat.info = agents.ChatInfo{ID: agents.ChatID(id), AgentID: agentID, SessionID: "session-" + id}
	chat.status = aiChatReady
	w.ai.chat = chat
	return chat
}

// startFakeTurn sends text and returns the turn once the agent has it. q runs
// the UI step that follows preparing a prompt with references, if any.
func startFakeTurn(t *testing.T, w *Workbench, f *aiTurnFake, text string) *aiFakeTurn {
	t.Helper()
	if !w.aiSend(text) {
		t.Fatalf("%q was not sent", text)
	}
	return f.next(t)
}

func fakeAgentText(chat *aiChatSession) string {
	text := ""
	for _, e := range chat.transcript.Entries {
		if e.Kind == agents.EntryAgent {
			text += e.Text
		}
	}
	return text
}

func aiTextUpdate(id, text string) agents.EventUpdate {
	return agents.EventUpdate{Chat: agents.ChatID(id), Update: acp.UpdateMessageChunk{Role: "agent", Content: acp.TextBlock(text)}}
}

func aiPermissionEvent(chat, id string) agents.EventPermission {
	return agents.EventPermission{Chat: agents.ChatID(chat), ID: agents.PermissionID(id), Request: acp.PermissionRequest{
		ToolCall: acp.UpdateToolCallUpdate{ToolCallID: "tool-" + id},
		Options:  []acp.PermissionOption{{OptionID: "no", Name: "Deny", Kind: "reject_once"}},
	}}
}

func TestAIBackgroundSessionsStayIsolated(t *testing.T) {
	w, q := providerChatWorkbench(t)
	f := newAITurnFake(w)
	a := openFakeChat(w, "agy", "a")
	turnA := startFakeTurn(t, w, f, "first")
	w.ai.draft, w.ai.refs = "half typed", []agents.Ref{{Kind: agents.RefProject, Path: w.ws.Root()}}

	b := openFakeChat(w, "agy", "b")
	if !slices.Equal(w.ai.background, []*aiChatSession{a}) || turnA.ctx.Err() != nil || !a.running() {
		t.Fatal("leaving a running conversation should keep it running in the background")
	}
	if w.ai.draft != "" || len(w.ai.refs) != 0 {
		t.Fatal("the draft of the conversation left behind leaked into the next one")
	}
	turnB := startFakeTurn(t, w, f, "second")
	if turnB.chat != "b" {
		t.Fatalf("prompt went to %q", turnB.chat)
	}

	w.handleAIEvent(aiTextUpdate("a", "for a"))
	w.handleAIEvent(aiTextUpdate("b", "for b"))
	w.handleAIEvent(aiTextUpdate("unknown", "lost"))
	w.handleAIEvent(agents.EventUpdate{Chat: "a", Update: acp.UpdateUsage{Used: 7, Size: 100}})
	w.handleAIEvent(aiPermissionEvent("a", "p"))
	if fakeAgentText(a) != "for a" || fakeAgentText(b) != "for b" || a.transcript.Usage == nil || b.transcript.Usage != nil {
		t.Fatalf("updates mixed: a %q, b %q", fakeAgentText(a), fakeAgentText(b))
	}
	if a.activity() != aiActivityWaiting || b.activity() != aiActivityRunning || w.aiPendingPermissionCount() != 1 ||
		len(aiPendingPermissions(b.transcript)) != 0 {
		t.Fatal("an approval in the background must be counted and stay with its conversation")
	}
	w.handleAIEvent(agents.EventPermissionDone{ID: "p"})
	if w.aiPendingPermissionCount() != 0 || a.activity() != aiActivityRunning {
		t.Fatal("a resolved approval stayed in the background conversation")
	}

	turnA.finish(acp.StopEndTurn, nil)
	q.runOne(t)
	if a.running() || a.sentCount != 1 || a.activity() != aiActivityDone || !b.running() || b.sentCount != 0 {
		t.Fatal("a turn ending in the background must only change its own conversation")
	}
	if !w.ai.live(a) {
		t.Fatal("a finished background conversation should stay until seen or closed")
	}

	w.aiShowChat(a)
	if w.ai.chat != a || !slices.Equal(w.ai.background, []*aiChatSession{b}) || w.ai.draft != "half typed" || len(w.ai.refs) != 1 {
		t.Fatalf("switching back: draft %q refs %v", w.ai.draft, w.ai.refs)
	}
	w.aiShowChat(b)
	if w.ai.live(a) || w.ai.chat != b || w.ai.draft != "half typed" || turnB.ctx.Err() != nil {
		t.Fatal("an idle conversation closes when left, handing its draft on")
	}
}

func TestAIBackgroundLateResultsAreDropped(t *testing.T) {
	w, q := providerChatWorkbench(t)
	f := newAITurnFake(w)
	a := openFakeChat(w, "agy", "a")
	turn := startFakeTurn(t, w, f, "first")
	b := openFakeChat(w, "agy", "b")
	w.aiCloseBackgroundChat(a)
	<-turn.ctx.Done()
	q.runOne(t)
	if len(w.ai.background) != 0 || a.sentCount != 0 || len(a.turnErrors) != 0 || b.status != aiChatReady || w.ai.chat != b {
		t.Fatal("the result of a closed conversation changed something")
	}
	// Its open result, arriving after the user moved on, is not adopted either.
	c := newAIChatSession(b.agent)
	w.aiFinishOpen(c, agents.ChatInfo{ID: "c"}, nil)
	if c.info.ID != "" || w.ai.chat != b {
		t.Fatal("a late open result was adopted")
	}
	w.aiFinishOpen(c, agents.ChatInfo{}, errors.New("late"))
	if b.errMsg != "" || b.status != aiChatReady {
		t.Fatal("a late open error reached another conversation")
	}
}

func TestAIBackgroundAgentExitAffectsItsOwnSessions(t *testing.T) {
	w, q := providerChatWorkbench(t)
	f := newAITurnFake(w)
	a := openFakeChat(w, "agy", "a")
	turnA := startFakeTurn(t, w, f, "first")
	other := openFakeChat(w, "claude", "other")
	startFakeTurn(t, w, f, "second")
	b := openFakeChat(w, "agy", "b")
	w.handleAIEvent(agents.EventAgentExited{AgentID: "agy", Err: errors.New("crashed")})
	if a.status != aiChatDisconnected || a.activity() != aiActivityFailed || b.status != aiChatDisconnected || a.transcript.Running {
		t.Fatal("every conversation of the process should be disconnected")
	}
	if !other.running() || w.ai.background[1] != other {
		t.Fatal("the exit reached a conversation of another agent")
	}
	turnA.finish("", agents.ErrChatDisconnected)
	q.runOne(t)
	if a.status != aiChatDisconnected || a.errMsg == "" {
		t.Fatal("the turn's late result reconnected the conversation")
	}
}

func TestAIResumeReturnsToBackgroundSession(t *testing.T) {
	w, _ := providerChatWorkbench(t)
	f := newAITurnFake(w)
	a := openFakeChat(w, "agy", "a")
	startFakeTurn(t, w, f, "first")
	openFakeChat(w, "agy", "b")
	w.ai.history.open = true
	w.ai.history.agent = a.agent
	w.ai.history.items = []aiHistoryItem{{AgentID: "agy", SessionID: "session-a"}, {AgentID: "agy", SessionID: "old"}}
	if items := w.aiHistoryItems(); len(items) != 1 || items[0].SessionID != "old" {
		t.Fatalf("history repeats a background conversation: %+v", items)
	}
	w.aiResumeSession(a.agent, "session-a", "first")
	if w.ai.chat != a || !a.running() || len(w.ai.background) != 0 || w.ai.history.open {
		t.Fatal("choosing a running conversation from history should return to it")
	}
}

func TestAIStopAndCloseBackgroundSession(t *testing.T) {
	w, q := providerChatWorkbench(t)
	f := newAITurnFake(w)
	w.aiSelectAgent("provider:agy")
	q.runOne(t)
	a := w.ai.chat
	turn := startFakeTurn(t, w, f, "first")
	if !w.aiCanStartNewChat() {
		t.Fatal("a running API chat must not block a new one")
	}
	w.aiNewChat()
	q.runOne(t)
	b := w.ai.chat
	if b == a || b.status != aiChatReady || !a.running() || turn.ctx.Err() != nil || !w.aiCanOpenHistory() {
		t.Fatal("a running API chat should go on in the background")
	}
	other, _ := findMenuEntry(w.aiModelMenuEntries(b.agent.ID, false, acp.ConfigOption{}), "beta")
	turnB := startFakeTurn(t, w, f, "second")
	other.Do()
	q.runOne(t)
	if len(w.ai.background) != 2 || turnB.ctx.Err() != nil || w.ai.chat.agent.Provider.Model != "beta" {
		t.Fatal("changing the model should leave the running chat in the background")
	}

	w.aiStopChat(a)
	q.runOne(t)
	if a.running() || !w.ai.live(a) || !b.running() {
		t.Fatal("stopping one background chat must end its turn only, and keep it")
	}
	w.aiCloseBackgroundChat(b)
	<-turnB.ctx.Done()
	if w.ai.live(b) || !w.ai.live(a) {
		t.Fatal("closing a background chat should only drop that one")
	}
}

func TestAICleanupClosesEverySession(t *testing.T) {
	setup := func(t *testing.T) (*Workbench, *uiQueue, []*aiChatSession, []*aiFakeTurn) {
		w, q := providerChatWorkbench(t)
		f := newAITurnFake(w)
		var chats []*aiChatSession
		var turns []*aiFakeTurn
		for _, id := range []string{"provider:agy", "provider:other"} {
			w.aiSelectAgent(id)
			q.runOne(t)
			turns = append(turns, startFakeTurn(t, w, f, "prompt"))
			chats = append(chats, w.ai.chat)
		}
		chats = append(chats, openFakeChat(w, "agy", "acp"))
		turns = append(turns, startFakeTurn(t, w, f, "prompt"))
		return w, q, chats, turns
	}
	for name, clean := range map[string]func(*Workbench){
		"workspace": (*Workbench).resetAIChatOnWorkspaceChange,
		"remote":    (*Workbench).resetRemoteAIRuntime,
		"shutdown":  (*Workbench).shutdownAI,
		"disabled": func(w *Workbench) {
			s := w.set.Clone()
			s.AIEnabled = false
			w.applySettings(s)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, _, chats, turns := setup(t)
			if len(w.ai.background) != 2 {
				t.Fatalf("%d background conversations", len(w.ai.background))
			}
			clean(w)
			for i, turn := range turns {
				<-turn.ctx.Done()
				if w.ai.live(chats[i]) {
					t.Fatalf("conversation %d survived", i)
				}
			}
			if w.ai.chat != nil || len(w.ai.background) != 0 {
				t.Fatal("conversations were left behind")
			}
		})
	}
	t.Run("provider", func(t *testing.T) {
		w, _, chats, turns := setup(t)
		s := w.set.Clone()
		p := s.AIProviders["agy"]
		p.BaseURL = "http://localhost/new"
		s.AIProviders["agy"] = p
		w.applySettings(s)
		<-turns[0].ctx.Done()
		if w.ai.live(chats[0]) || !w.ai.live(chats[1]) || w.ai.chat != chats[2] || turns[1].ctx.Err() != nil || turns[2].ctx.Err() != nil {
			t.Fatal("a provider change must close only the conversations bound to it")
		}
	})
}

func TestAIEditorContextFollowsItsSession(t *testing.T) {
	w, _ := providerChatWorkbench(t)
	f := newAITurnFake(w)
	a := openFakeChat(w, "agy", "a")
	startFakeTurn(t, w, f, "first")
	a.excludeEditorContext = true
	openFakeChat(w, "agy", "b")
	if got := w.aiEditorContextSnapshot("a").Reason; got == "" || got == idemcp.ReasonInactiveChat {
		t.Fatalf("a background conversation that excludes the editor: %q", got)
	}
	a.excludeEditorContext = false
	if got := w.aiEditorContextSnapshot("a").Reason; got != w.aiEditorContextSnapshot("b").Reason {
		t.Fatalf("a background conversation should read the editor as the showing one: %q", got)
	}
	if got := w.aiEditorContextSnapshot("closed").Reason; got != idemcp.ReasonInactiveChat {
		t.Fatalf("unknown conversation: %q", got)
	}
}

func TestAIChatActivityLabels(t *testing.T) {
	chat := newAIChatSession(agents.Agent{ID: "agy"})
	chat.status = aiChatReady
	chat.addTurnError("boom", []acp.ContentBlock{acp.TextBlock("again")})
	if chat.activity() != aiActivityFailed || chat.activity().label() != locales.AiToolFailed() {
		t.Fatal("a turn that ended in an error should show as failed")
	}
	chat.dismissTurnError(chat.turnErrors[0].id)
	if chat.activity() != aiActivityDone {
		t.Fatal("a dismissed error still shows")
	}
}
