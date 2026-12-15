package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

func providerChatWorkbench(t *testing.T) (*Workbench, *uiQueue) {
	t.Helper()
	w := newTrustedAIContextWorkbench(t, t.TempDir())
	q := newUIQueue()
	w.updateFn = q.enqueue
	w.set.AIProviders = map[string]settings.AIProvider{
		"agy":   {Name: "Local", BaseURL: "http://localhost/v1", Model: "alpha", Models: []string{"beta", "beta"}},
		"other": {BaseURL: "http://localhost/v2", Models: []string{"second"}},
		"empty": {BaseURL: "http://localhost/v3"},
	}
	w.applied = cloneSettings(w.set)
	return w, q
}

func TestAIChatProviderSelection(t *testing.T) {
	w, q := providerChatWorkbench(t)
	w.set.AIDefaultAgent = "agy"
	if got := w.aiActiveAgentID(); got != "agy" || len(w.aiAgents.agents) != 1 {
		t.Fatalf("provider shadowed ACP selection: %q", got)
	}
	w.trust.ctx = nil
	if _, found := aiFindAgent(w.aiChatAgents(), "provider:agy"); found {
		t.Fatal("untrusted workspace exposed API chat")
	}
	w.trust.ctx = t.Context()
	w.aiAgents.agents = nil
	empty, ok := findMenuEntry(w.aiChatAgentMenuEntries(false), locales.AiChatProviderName("empty"))
	if !ok || empty.Subtitle != locales.AiChatProviderModelRequired() || empty.Do == nil {
		t.Fatal("missing model must lead to provider configuration")
	}
	w.aiMaybeAutoConnect()
	q.runOne(t)
	chat := w.ai.chat
	if !chat.isProvider() || chat.agent.ID != "provider:agy" || chat.status != aiChatReady || chat.info.SessionID != "" {
		t.Fatalf("provider-only chat = %+v", chat)
	}
	if w.aiCanOpenHistory() || w.ai.chatIndexTried || w.ai.recent.loading || chat.applyDefaults {
		t.Fatal("API chat attempted to use ACP session history or defaults")
	}
	chat.transcript.AddUser([]acp.ContentBlock{acp.TextBlock("first")})
	w.aiSelectAgent(chat.agent.ID)
	if w.ai.chat != chat || len(chat.transcript.Entries) != 1 {
		t.Fatal("selecting the same provider cleared history")
	}
	w.aiSelectAgent("provider:other")
	q.runOne(t)
	if w.ai.chat == chat || len(w.ai.chat.transcript.Entries) != 0 || w.ai.chat.agent.Provider.Model != "second" {
		t.Fatal("switching providers should start an independent chat with a cached model")
	}
	if w.set.AIDefaultAgent != "agy" || len(w.set.AIAgents) != 0 {
		t.Fatal("provider selection modified ACP settings")
	}
}

func TestAIChatProviderModelAndSettings(t *testing.T) {
	w, q := providerChatWorkbench(t)
	w.aiSelectAgent("provider:agy")
	q.runOne(t)
	chat := w.ai.chat
	menu := w.aiModelMenuEntries(chat.agent.ID, false, acp.ConfigOption{})
	if len(menu) != 3 || !menu[0].Header || menu[0].Label != locales.AiChatSwitchHint() {
		t.Fatalf("model choices and switch warning = %+v", menu)
	}
	current, ok := findMenuEntry(menu, "alpha")
	other, found := findMenuEntry(menu, "beta")
	if !ok || !current.Checked || !found || other.Checked {
		t.Fatal("expected the configured model and one distinct cached model")
	}
	current.Do()
	chat.status = aiChatRunning
	other.Do()
	w.aiSelectAgent("agy")
	w.aiNewChat()
	if w.ai.chat != chat || w.aiCanStartNewChat() {
		t.Fatal("a running API turn was interrupted")
	}
	chat.status = aiChatReady
	w.ai.draft = "unsent"
	other.Do()
	q.runOne(t)
	if w.ai.chat == chat || w.ai.chat.agent.Provider.Model != "beta" || w.set.AIProviders["agy"].Model != "alpha" {
		t.Fatal("model override should affect only the new chat")
	}
	w.aiNewChat()
	q.runOne(t)
	if w.ai.chat.agent.Provider.Model != "beta" || len(w.set.AIAgents) != 0 || w.ai.draft != "unsent" {
		t.Fatal("new chat lost the selected model or draft, or wrote ACP settings")
	}
}

func TestAIChatProviderConfigInvalidation(t *testing.T) {
	w, q := providerChatWorkbench(t)
	w.aiSelectAgent("provider:agy")
	q.runOne(t)
	original := w.ai.chat
	w.ai.draft = "in progress"
	s := w.set.Clone()
	delete(s.AIProviders, "other")
	w.applySettings(s)
	if w.ai.chat != original {
		t.Fatal("deleting an unrelated provider closed the chat")
	}
	w.ai.pendingSend = &aiPendingPrompt{text: "queued"}
	s = w.set.Clone()
	provider := s.AIProviders["agy"]
	provider.BaseURL = "http://localhost/new"
	s.AIProviders["agy"] = provider
	w.applySettings(s)
	if w.ai.chat != nil || w.ai.pendingSend != nil || w.ai.draft != "in progress\nqueued" || w.aiSend("stale") {
		t.Fatal("provider change must invalidate the client and restore the pending prompt")
	}
	w.aiMaybeAutoConnect()
	q.runOne(t)
	if w.ai.chat.agent.Provider.BaseURL != provider.BaseURL {
		t.Fatal("new chat reused the old endpoint")
	}
	s = w.set.Clone()
	delete(s.AIProviders, "agy")
	w.applySettings(s)
	if w.ai.chat != nil || w.ai.selectedAgentID != "" || w.ai.draft != "in progress\nqueued" {
		t.Fatal("removed provider remained selected or discarded the draft")
	}
}

func TestAIChatProviderContextAndCancellation(t *testing.T) {
	w, q := providerChatWorkbench(t)
	w.aiSelectAgent("provider:agy")
	q.runOne(t)
	chat := w.ai.chat
	tab := makeEditorTab(1, filepath.Join(w.ws.Root(), "a.txt"), "unsaved text")
	w.tabs, w.active, w.groupActive[0] = []*docTab{tab}, tab.id, tab.id
	tab.st.Select(0, 7)
	implicit, ok := w.aiSendImplicitRef(chat, nil)
	if !ok || implicit.Text != "unsaved" || !implicit.Implicit || w.aiEditorContextUsesTools() {
		t.Fatalf("direct selection context = %+v", implicit)
	}
	w.aiToggleSessionEditorContext()
	if _, ok := w.aiSendImplicitRef(chat, nil); ok {
		t.Fatal("session exclusion ignored")
	}
	w.aiToggleSessionEditorContext()
	tab.access = externalDocument
	if _, ok := w.aiSendImplicitRef(chat, nil); ok {
		t.Fatal("external editor included in automatic context")
	}
	tab.access = workspaceDocument
	w.set.AIIncludeEditorContext = false
	if _, ok := w.aiSendImplicitRef(chat, nil); ok {
		t.Fatal("global exclusion ignored")
	}
	w.ai.refs = []agents.Ref{{Kind: agents.RefFile, Path: tab.path}}
	w.ai.promptFn = func(context.Context, agents.ChatID, []acp.ContentBlock) (acp.StopReason, error) {
		t.Error("a cancelled prompt reached the provider")
		return acp.StopCancelled, context.Canceled
	}
	if !w.aiSend("cancel before sending") {
		t.Fatal("send did not start")
	}
	w.aiCancel()
	q.runOne(t)
	if chat.status != aiChatReady || chat.transcript.Running || len(chat.transcript.Entries) != 0 ||
		w.ai.draft != "cancel before sending" || len(w.ai.refs) != 1 {
		t.Fatal("early cancellation lost the draft, sent a request or left the session running")
	}
}

func TestAIChatProviderCredentialsAndRetry(t *testing.T) {
	w, q := providerChatWorkbench(t)
	store := &fakeSecretStore{}
	w.opts.UserData, w.opts.AISecrets = t.TempDir(), store
	p := w.set.AIProviders["agy"]
	p.CredentialRef = "abc"
	w.set.AIProviders["agy"] = p
	w.aiSelectAgent("provider:agy")
	q.runOne(t)
	chat := w.ai.chat
	if store.callCount() != 0 || chat.status != aiChatReady {
		t.Fatal("opening a conversation should not access credentials")
	}
	if !w.aiSend("retry") {
		t.Fatal("send did not start")
	}
	q.runOne(t)
	if store.callCount() != 1 || len(chat.turnErrors) != 1 || !strings.Contains(chat.turnErrors[0].message, locales.AiProviderErrSecretNotFound()) {
		t.Fatalf("expected a localized missing-credential error: %+v", chat.turnErrors)
	}
	started := make(chan struct{})
	w.ai.promptFn = func(ctx context.Context, id agents.ChatID, blocks []acp.ContentBlock) (acp.StopReason, error) {
		if len(blocks) != 1 || blocks[0].Text != "retry" || ctx.Err() != nil {
			t.Errorf("invalid retry context or payload: %+v", blocks)
		}
		close(started)
		<-ctx.Done()
		return acp.StopCancelled, ctx.Err()
	}
	w.aiRetryTurnError(chat, chat.turnErrors[0].id)
	<-started
	w.aiCancel()
	q.runOne(t)
	if chat.status != aiChatReady || chat.transcript.Running || len(chat.turnErrors) != 0 || len(chat.transcript.Entries) != 1 {
		t.Fatal("retry cancellation left a pending turn or duplicate prompt")
	}
	if aiChatProviderError(&llm.APIError{Status: 401}) != locales.AiProviderErrAuth(401) {
		t.Fatal("provider HTTP authentication errors should be localized")
	}
}
