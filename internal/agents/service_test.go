package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
)

func TestServiceReusesConnectionForConcurrentOpen(t *testing.T) {
	ctx := newServiceTestContext(t)
	s := newTestService(t, nil)
	agent := serviceFakeAgent(t, "lifecycle")
	ws := Workspace{Root: t.TempDir(), Extra: []string{t.TempDir(), t.TempDir()}}
	const count = 4
	type result struct {
		chat ChatInfo
		err  error
	}
	opened := make(chan result, count)
	begin := make(chan struct{})
	for range count {
		go func() {
			<-begin
			chat, err := s.Open(ctx, agent, ws)
			opened <- result{chat: chat, err: err}
		}()
	}
	close(begin)
	var first ChatInfo
	chatIDs := make(map[ChatID]bool)
	sessionIDs := make(map[string]bool)
	for range count {
		select {
		case got := <-opened:
			if got.err != nil {
				t.Fatal(got.err)
			}
			chat := got.chat
			if first.ID == "" {
				first = chat
			}
			if serviceTestProcess(t, chat) != serviceTestProcess(t, first) {
				t.Fatalf("concurrent Open started multiple agents: %+v and %+v", chat.Agent, first.Agent)
			}
			if chatIDs[chat.ID] || sessionIDs[chat.SessionID] || chat.AgentID != agent.ID || chat.ID == ChatID(chat.SessionID) {
				t.Fatalf("invalid or duplicate chat identity: %+v", chat)
			}
			chatIDs[chat.ID], sessionIDs[chat.SessionID] = true, true
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	reordered := openServiceChat(t, ctx, s, agent, Workspace{Root: ws.Root, Extra: []string{ws.Extra[1], ws.Extra[0]}})
	if serviceTestProcess(t, reordered) != serviceTestProcess(t, first) {
		t.Fatal("reordering the same roots started a second agent")
	}
	changed := openServiceChat(t, ctx, s, agent, Workspace{Root: ws.Root, Extra: []string{ws.Extra[0], t.TempDir()}})
	if serviceTestProcess(t, changed) == serviceTestProcess(t, first) {
		t.Fatal("changing additional roots reused the previous process")
	}
	if _, err := s.Prompt(ctx, first.ID, []acp.ContentBlock{acp.TextBlock("alive")}); !errors.Is(err, ErrChatDisconnected) {
		t.Fatalf("previous chat after changing roots: %v", err)
	}
}

func TestServiceDeliversEarlyUpdatesAndResumeReplay(t *testing.T) {
	ctx := newServiceTestContext(t)
	host := newServiceTestHost(t)
	s := newTestService(t, host)
	agent := serviceFakeAgent(t, "replay")
	ws := Workspace{Root: t.TempDir()}
	chat := openServiceChat(t, ctx, s, agent, ws)
	if chat.SessionID != "live" {
		t.Fatalf("Open returned session %q", chat.SessionID)
	}
	checkServiceChunks(t, host, chat.ID, [][2]string{{"agent", "early 1"}, {"agent", "early 2"}, {"agent", "live 3"}})
	resumed, err := s.Resume(ctx, agent, ws, "history")
	if err != nil || resumed.ID == "" || resumed.ID == chat.ID || resumed.SessionID != "history" {
		t.Fatalf("Resume = %+v, %v", resumed, err)
	}
	checkServiceChunks(t, host, resumed.ID, [][2]string{{"user", "previous question"}, {"agent", "previous answer"}})
	var tr Transcript
	tail, ok := host.next(t).(EventUpdate)
	if !ok || tail.Chat != resumed.ID {
		t.Fatalf("tail event = %#v, want an update for the resumed chat", tail)
	}
	tr.Apply(tail.Update)
	assertTranscriptUserContext(t, tr, "one more question", nil)
	finished, ok := host.next(t).(EventUpdate)
	if !ok || finished.Chat != resumed.ID {
		t.Fatalf("replay finish event = %#v, want an update for the resumed chat", finished)
	}
	tr.Apply(finished.Update)
	assertTranscriptUserContext(t, tr, serviceReplayTail, nil)
	if tr.Rev != 2 || tr.Entries[0].Rev != 2 {
		t.Fatalf("revisions after restoring the truncated tag: transcript %d, entry %d", tr.Rev, tr.Entries[0].Rev)
	}
	s.CloseChat(chat.ID)
	if err := s.Cancel(chat.ID); !errors.Is(err, ErrChatNotFound) {
		t.Fatalf("Cancel after CloseChat = %v", err)
	}
}

func TestServiceUpdatesOtherChatsWhileOpening(t *testing.T) {
	ctx := newServiceTestContext(t)
	host := newServiceTestHost(t)
	s := newTestService(t, host)
	agent := serviceFakeAgent(t, "background-updates")
	ws := Workspace{Root: t.TempDir()}
	first := openServiceChat(t, ctx, s, agent, ws)
	opened := make(chan ChatInfo, 1)
	go func() {
		info, err := s.Open(ctx, agent, ws)
		if err != nil {
			t.Errorf("open the second chat: %v", err)
		}
		opened <- info
	}()
	checkServiceChunks(t, host, first.ID, [][2]string{{"agent", "busy 1"}, {"agent", "busy 2"}})
	if err := s.Cancel(first.ID); err != nil {
		t.Fatal(err)
	}
	second := <-opened
	checkServiceChunks(t, host, second.ID, [][2]string{{"agent", "early 1"}, {"agent", "early 2"}})
}

func checkServiceChunks(t *testing.T, host *serviceTestHost, chat ChatID, chunks [][2]string) {
	t.Helper()
	for _, want := range chunks {
		event := host.next(t)
		update, ok := event.(EventUpdate)
		chunk, isChunk := update.Update.(acp.UpdateMessageChunk)
		if !ok || update.Chat != chat || !isChunk || chunk.Role != want[0] || chunk.Content.Text != want[1] {
			t.Fatalf("event for chat %q = %#v, want %v", chat, event, want)
		}
	}
}

func TestServiceRestartsAfterAgentExit(t *testing.T) {
	ctx := newServiceTestContext(t)
	host := newServiceTestHost(t)
	s := newTestService(t, host)
	agent := serviceFakeAgent(t, "lifecycle")
	ws := Workspace{Root: t.TempDir()}
	old := openServiceChat(t, ctx, s, agent, ws)
	other := openServiceChat(t, ctx, s, agent, ws)
	if _, err := s.Prompt(ctx, old.ID, []acp.ContentBlock{acp.TextBlock("crash")}); err == nil {
		t.Fatal("Prompt completed after the process crashed")
	}
	event := host.next(t)
	exit, ok := event.(EventAgentExited)
	if !ok || exit.AgentID != agent.ID || exit.Err == nil || !strings.Contains(exit.Err.Error(), serviceCrashMessage) {
		t.Fatalf("unexpected exit event: %#v", event)
	}
	if _, err := s.Prompt(ctx, other.ID, []acp.ContentBlock{acp.TextBlock("alive")}); !errors.Is(err, ErrChatDisconnected) {
		t.Fatalf("second chat after process exit: %v", err)
	}
	fresh := openServiceChat(t, ctx, s, agent, ws)
	if fresh.SessionID != old.SessionID || fresh.ID == old.ID || serviceTestProcess(t, fresh) == serviceTestProcess(t, old) {
		t.Fatalf("reopen must start a new process, even when it returns the same session ID: old %+v, new %+v", old, fresh)
	}
	if _, err := s.Prompt(ctx, old.ID, []acp.ContentBlock{acp.TextBlock("alive")}); !errors.Is(err, ErrChatDisconnected) {
		t.Fatalf("old chat borrowed the replacement process: %v", err)
	}
	if stop, err := s.Prompt(ctx, fresh.ID, []acp.ContentBlock{acp.TextBlock("alive")}); err != nil || stop != acp.StopEndTurn {
		t.Fatalf("Prompt after restart = %q, %v", stop, err)
	}
}

func TestServiceResetAgentRestartsProcess(t *testing.T) {
	ctx := newServiceTestContext(t)
	s := newTestService(t, nil)
	agent := serviceFakeAgent(t, "lifecycle")
	ws := Workspace{Root: t.TempDir()}
	s.ResetAgent(agent.ID) // nothing running yet
	old := openServiceChat(t, ctx, s, agent, ws)
	s.ResetAgent(agent.ID)
	fresh := openServiceChat(t, ctx, s, agent, ws)
	if serviceTestProcess(t, fresh) == serviceTestProcess(t, old) {
		t.Fatal("Open after ResetAgent reused the previous process")
	}
	if _, err := s.Prompt(ctx, old.ID, []acp.ContentBlock{acp.TextBlock("alive")}); !errors.Is(err, ErrChatDisconnected) {
		t.Fatalf("chat on the reset process: %v", err)
	}
	if stop, err := s.Prompt(ctx, fresh.ID, []acp.ContentBlock{acp.TextBlock("alive")}); err != nil || stop != acp.StopEndTurn {
		t.Fatalf("Prompt after reset = %q, %v", stop, err)
	}
}

func TestSessionsInFiltersOtherProjects(t *testing.T) {
	root := filepath.Join(t.TempDir(), "proj")
	got := sessionsIn(root, []acp.SessionSummary{
		{SessionID: "here", CWD: root},
		{SessionID: "slash", CWD: root + string(filepath.Separator)},
		{SessionID: "other", CWD: filepath.Join(root, "..", "other")},
		{SessionID: "unknown"},
	})
	var ids []string
	for _, s := range got {
		ids = append(ids, s.SessionID)
	}
	if strings.Join(ids, ",") != "here,slash,unknown" {
		t.Fatalf("sessionsIn = %v", ids)
	}
}

func TestServiceShutdown(t *testing.T) {
	ctx := newServiceTestContext(t)
	host := newServiceTestHost(t)
	s := newTestService(t, host)
	agent := serviceFakeAgent(t, "lifecycle")
	marker := filepath.Join(t.TempDir(), "closed")
	agent.Launch.Env = append(agent.Launch.Env, serviceCloseMarkerEnv+"="+marker)
	ws := Workspace{Root: t.TempDir()}
	chat := openServiceChat(t, ctx, s, agent, ws)
	s.Shutdown()
	s.Shutdown()
	if mark, err := os.ReadFile(marker); err != nil || string(mark) != "closed" {
		t.Fatalf("agent did not finish shutting down: %q, %v", mark, err)
	}
	if _, err := s.Open(ctx, agent, ws); !errors.Is(err, acp.ErrClosed) {
		t.Fatalf("Open after Shutdown = %v", err)
	}
	if _, err := s.Resume(ctx, agent, ws, chat.SessionID); !errors.Is(err, acp.ErrClosed) {
		t.Fatalf("Resume after Shutdown = %v", err)
	}
	if _, err := s.Sessions(ctx, agent, ws); !errors.Is(err, acp.ErrClosed) {
		t.Fatalf("Sessions after Shutdown = %v", err)
	}
	if _, err := s.Prompt(ctx, chat.ID, nil); !errors.Is(err, acp.ErrClosed) {
		t.Fatalf("Prompt after Shutdown = %v", err)
	}
	if _, err := s.SetOption(ctx, chat.ID, "option", "value"); !errors.Is(err, acp.ErrClosed) {
		t.Fatalf("SetOption after Shutdown = %v", err)
	}
	if err := s.Authenticate(ctx, agent, ws, "agent"); !errors.Is(err, acp.ErrClosed) {
		t.Fatalf("Authenticate after Shutdown = %v", err)
	}
	if err := s.Cancel(chat.ID); !errors.Is(err, acp.ErrClosed) {
		t.Fatalf("Cancel after Shutdown = %v", err)
	}
	select {
	case event := <-host.events:
		t.Fatalf("intentional shutdown emitted unexpected event: %#v", event)
	default:
	}
}

func TestServiceSessions(t *testing.T) {
	ctx := newServiceTestContext(t)
	s := newTestService(t, nil)
	agent := serviceFakeAgent(t, "sessions")
	ws := Workspace{Root: t.TempDir()}
	sessions, err := s.Sessions(ctx, agent, ws)
	if err != nil || len(sessions) != 2 || sessions[0].SessionID != "first" || sessions[1].SessionID != "second" {
		t.Fatalf("Sessions = %+v, %v", sessions, err)
	}
	for _, session := range sessions {
		if session.CWD != filepath.Clean(ws.Root) {
			t.Fatalf("session directory = %q, want %q", session.CWD, ws.Root)
		}
	}
}

func TestServiceSessionCapabilitiesAndAgentReadiness(t *testing.T) {
	ctx := newServiceTestContext(t)
	s := newTestService(t, nil)
	agent := serviceFakeAgent(t, "lifecycle")
	ws := Workspace{Root: t.TempDir()}
	agent.Status = MissingCLI
	if _, err := s.Open(ctx, agent, ws); err == nil {
		t.Fatal("Open started an agent whose status is MissingCLI")
	}
	agent.Status = Ready
	if _, err := s.Sessions(ctx, agent, ws); !errors.Is(err, acp.ErrNotSupported) {
		t.Fatalf("Sessions without capability = %v", err)
	}
	if _, err := s.Resume(ctx, agent, ws, "previous"); !errors.Is(err, acp.ErrNotSupported) {
		t.Fatalf("Resume without capability = %v", err)
	}
	openServiceChat(t, ctx, s, agent, ws)
}

func openServiceChat(t *testing.T, ctx context.Context, s *Service, agent Agent, ws Workspace) ChatInfo {
	t.Helper()
	chat, err := s.Open(ctx, agent, ws)
	if err != nil || chat.ID == "" || chat.SessionID == "" || chat.AgentID != agent.ID {
		t.Fatalf("Open = %+v, %v", chat, err)
	}
	return chat
}

func serviceTestProcess(t *testing.T, chat ChatInfo) string {
	t.Helper()
	if chat.Agent.AgentInfo == nil || chat.Agent.AgentInfo.Version == "" {
		t.Fatalf("chat initialized without fake process information: %+v", chat)
	}
	return chat.Agent.AgentInfo.Version
}
