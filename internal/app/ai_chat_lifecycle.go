package app

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/locales"
)

// aiService lazily initializes the window's agents.Service, wiring the active
// remote SSH ACP runtime (RemoteStarter, POSIX RemoteStyle, RemoteFS) when in a
// remote workspace and recreating the service whenever the remote session or
// workspace handle changes.
func (w *Workbench) aiService() *agents.Service {
	isRemote := w.ws != nil && w.ws.IsRemote() && w.remote.session != nil && w.remote.wsBackend != nil
	if isRemote {
		sess := w.remote.session
		wsBackend := w.remote.wsBackend
		handleID := wsBackend.HandleID()
		if w.ai.service != nil && (w.ai.serviceRemoteSession != sess || w.ai.serviceRemoteHandle != handleID || w.ai.serviceRemoteBackend != wsBackend) {
			old := w.ai.service
			w.ai.service = nil
			w.ai.serviceRemoteSession = nil
			w.ai.serviceRemoteHandle = ""
			w.ai.serviceRemoteBackend = nil
			go old.Shutdown()
		}
		if w.ai.service == nil {
			var privateSessionDir string
			if w.opts.UserData != "" {
				privateSessionDir = filepath.Join(w.opts.UserData, "ai", "private-sessions")
			}
			starter, _, remoteFS := sess.ACPRuntime(handleID, wsBackend)
			w.ai.service = agents.NewService(agents.ServiceOptions{
				Client: acp.ClientInfo{
					Name:    "huncrow",
					Title:   locales.AppName(),
					Version: w.opts.AppVersion,
				},
				Host:              &aiChatHost{w: w},
				Proxy:             w.opts.Proxy,
				PrivateSessionDir: privateSessionDir,
				RemoteStarter:     starter,
				RemoteStyle:       fsutil.POSIXStyle(),
				RemoteFS:          remoteFS,
			})
			w.ai.serviceRemoteSession = sess
			w.ai.serviceRemoteHandle = handleID
			w.ai.serviceRemoteBackend = wsBackend
		}
		return w.ai.service
	}
	if w.ai.service != nil && (w.ai.serviceRemoteSession != nil || w.ai.serviceRemoteHandle != "" || w.ai.serviceRemoteBackend != nil) {
		old := w.ai.service
		w.ai.service = nil
		w.ai.serviceRemoteSession = nil
		w.ai.serviceRemoteHandle = ""
		w.ai.serviceRemoteBackend = nil
		go old.Shutdown()
	}
	if w.ai.service == nil {
		var privateSessionDir string
		if w.opts.UserData != "" {
			privateSessionDir = filepath.Join(w.opts.UserData, "ai", "private-sessions")
		}
		host := &aiChatHost{w: w}
		w.ai.service = agents.NewService(agents.ServiceOptions{
			Client: acp.ClientInfo{
				Name:    "huncrow",
				Title:   locales.AppName(),
				Version: w.opts.AppVersion,
			},
			Host:                 host,
			KeyStore:             w.aiProviderKeyStore,
			Proxy:                w.opts.Proxy,
			PrivateSessionDir:    privateSessionDir,
			EditorContext:        host.EditorContext,
			EditorContextEnabled: host.EditorContextEnabled,
		})
	}
	return w.ai.service
}

// resetRemoteAIRuntime closes any active remote chat, shuts down a remote-bound
// agents.Service, and clears cached remote agent detection state.
func (w *Workbench) resetRemoteAIRuntime() {
	w.resetAIChatOnWorkspaceChange()
	if w.ai.service != nil && (w.ai.serviceRemoteSession != nil || w.ai.serviceRemoteHandle != "" || w.ai.serviceRemoteBackend != nil) {
		old := w.ai.service
		w.ai.service = nil
		w.ai.serviceRemoteSession = nil
		w.ai.serviceRemoteHandle = ""
		w.ai.serviceRemoteBackend = nil
		go old.Shutdown()
	}
	if w.aiAgents.remoteScope != "" || w.isRemote() {
		w.resetAIAgentsCache()
	}
}

// resetAITextAgent stops and reaps any resident background text ACP process
// off the UI thread.
func (w *Workbench) resetAITextAgent() {
	svc := w.ai.service
	if svc == nil {
		return
	}
	go svc.ResetTextAgent()
}

// shutdownAI releases all AI agent processes and unblocks any pending Host
// callbacks. Called from Workbench.shutdown().
func (w *Workbench) shutdownAI() {
	w.closeAIHost()
	w.ai.resetOpContext(nil)
	for _, chat := range w.ai.sessions() {
		if chat.cancel != nil {
			chat.cancel()
		}
	}
	// The service ends their agent sessions and processes below.
	w.ai.chat, w.ai.background = nil, nil
	w.ai.pendingSend = nil
	w.ai.pickingFiles = false
	w.ai.recent = aiRecentState{}
	w.aiCloseCompletion()
	w.aiCloseHistory()
	if svc := w.ai.service; svc != nil {
		w.ai.service = nil
		w.ai.serviceRemoteSession = nil
		w.ai.serviceRemoteHandle = ""
		w.ai.serviceRemoteBackend = nil
		svc.Shutdown()
	}
}

// resetAIChatOnWorkspaceChange closes every conversation when the workspace
// changes, closes, or loses trust.
func (w *Workbench) resetAIChatOnWorkspaceChange() {
	w.closeAllAIChats()
	w.ai.refs = nil
	w.ai.pendingSend = nil
	w.ai.pickingFiles = false
	w.ai.recent = aiRecentState{}
	w.aiCloseCompletion()
	w.aiCloseHistory()
}

// aiWorkspace returns the ACP workspace for the currently open folder.
func (w *Workbench) aiWorkspace() (agents.Workspace, bool) {
	if w.ws == nil || w.ws.Root() == "" {
		return agents.Workspace{}, false
	}
	return agents.Workspace{Root: w.ws.Root()}, true
}

// aiCanConnect reports whether the workbench preconditions for talking to an
// agent are met (AI enabled, folder open, workspace trusted, and connected when remote).
func (w *Workbench) aiCanConnect() bool {
	if !w.set.AIEnabled || w.ws == nil || w.trust.ctx == nil || w.shutDown {
		return false
	}
	if w.ws.IsRemote() {
		return w.remote.session != nil && w.remote.wsBackend != nil && !w.remote.wsBackend.Restricted() && !w.remote.disconnected
	}
	return true
}

// aiOnAgentsResolved starts the initial conversation if the panel is already
// open and waiting for agent detection to finish.
func (w *Workbench) aiOnAgentsResolved() {
	if w.aiOpen && w.ai.chat == nil {
		w.aiMaybeAutoConnect()
		if w.ai.chat == nil && w.ai.pendingSend != nil {
			w.aiRestorePendingSendToDraft()
		}
	}
}

// aiMaybeAutoConnect opens a new chat with the preferred ready agent when the
// AI panel is visible and no chat has been started yet.
func (w *Workbench) aiMaybeAutoConnect() {
	if !w.aiCanConnect() || w.ai.chat != nil {
		return
	}
	if !w.aiAgents.loaded {
		w.ensureAIAgentsDetected()
		return
	}
	list := w.aiChatAgents()
	agent, ok := aiPickAgent(list, w.ai.selectedAgentID, w.set.AIDefaultAgent)
	if !ok {
		return
	}
	w.aiStartChat(agent)
}

// aiNewChat starts a fresh conversation with the currently preferred ready
// agent, leaving a running one in the background.
func (w *Workbench) aiNewChat() {
	w.aiCloseHistory()
	w.aiRestorePendingSendToDraft()
	w.aiOpen = true
	if !w.aiCanConnect() {
		return
	}
	if w.ai.chat.isProvider() {
		w.aiStartChat(w.ai.chat.agent)
		w.ai.focusInput = true
		return
	}
	list := w.aiChatAgents()
	agent, ok := aiPickAgent(list, w.ai.selectedAgentID, w.set.AIDefaultAgent)
	if !ok {
		w.releaseAIChat()
		return
	}
	w.aiStartChat(agent)
	w.ai.focusInput = true
}

// aiSelectAgent switches to the chosen ready agent and starts a fresh chat.
func (w *Workbench) aiSelectAgent(agentID string) {
	if !w.aiCanConnect() {
		return
	}
	agent, ok := aiFindAgent(w.aiChatAgents(), agentID)
	if !ok || agent.Status != agents.Ready {
		return
	}
	if chat := w.ai.chat; chat != nil && chat.agent.ID == agentID {
		return
	}
	w.aiSwitchChat(agent)
}

// aiStartChat releases the showing conversation and calls Service.Open for agent.
func (w *Workbench) aiStartChat(agent agents.Agent) {
	ws, ok := w.aiWorkspace()
	if !ok || !w.aiCanConnect() {
		return
	}
	w.releaseAIChat()
	if agent.ProviderID != "" {
		agent.Provider = agent.Provider.Clone()
	}
	chat := newAIChatSession(agent)
	chat.applyDefaults = !chat.isProvider()
	w.ai.chat = chat
	ctx, svc := w.aiChatContext(chat), w.aiChatService(chat)
	go func() {
		info, err := svc.Open(ctx, agent, ws)
		w.updateLive(func() {
			w.aiFinishOpen(chat, info, err)
		})
	}()
}

// aiResumeSession resumes an existing conversation chosen from history, or
// returns to it when it is still in the background: the agent must not have the
// same session open twice.
func (w *Workbench) aiResumeSession(agent agents.Agent, sessionID, title string) {
	w.aiCloseHistory()
	if !w.aiCanConnect() || sessionID == "" {
		return
	}
	if cur := w.ai.chat; cur != nil && cur.agent.ID == agent.ID && cur.info.SessionID == sessionID &&
		(cur.status == aiChatReady || cur.status == aiChatRunning) {
		w.ai.focusInput = true
		return
	}
	if chat := w.ai.findBackground(agent.ID, sessionID); chat != nil {
		w.aiShowChat(chat)
		return
	}
	w.aiRestorePendingSendToDraft()
	w.aiStartResume(agent, sessionID, title)
	w.ai.focusInput = true
}

// aiStartResume releases the showing conversation and calls Service.Resume once
// the session has left any chat being closed, replaying history through
// Transcript.Apply.
func (w *Workbench) aiStartResume(agent agents.Agent, sessionID, fallbackTitle string) {
	ws, ok := w.aiWorkspace()
	if !ok || !w.aiCanConnect() || sessionID == "" {
		return
	}
	w.releaseAIChat()
	closing := w.ai.closing[aiSessionKey{agent.ID, sessionID}]
	chat := newAIChatSession(agent)
	chat.firstPrompt = fallbackTitle
	w.ai.chat = chat
	ctx, svc := w.aiChatContext(chat), w.aiChatService(chat)
	go func() {
		if closing != nil {
			<-closing
		}
		info, err := svc.Resume(ctx, agent, ws, sessionID)
		w.updateLive(func() {
			w.aiFinishOpen(chat, info, err)
		})
	}()
}

// aiReconnect resumes the disconnected conversation when loadSession is
// supported, or opens a fresh conversation otherwise.
func (w *Workbench) aiReconnect() {
	chat := w.ai.chat
	if chat == nil || !w.aiCanConnect() {
		w.aiNewChat()
		return
	}
	w.aiKeepQueue(func() {
		if !chat.info.Agent.AgentCapabilities.LoadSession || chat.info.SessionID == "" {
			w.aiStartChat(chat.agent)
			return
		}
		w.aiStartResume(chat.agent, chat.info.SessionID, chat.firstPrompt)
	})
}

func (w *Workbench) aiFinishOpen(chat *aiChatSession, info agents.ChatInfo, err error) {
	if stale := w.ai.applyOpenResult(chat, info, err); stale {
		if err == nil && info.ID != "" && chat.svc != nil {
			go chat.svc.CloseChat(info.ID)
		}
		return
	}
	if err == nil {
		if len(chat.transcript.Entries) > 0 && chat.sentCount == 0 {
			chat.sentCount = 1
		}
		if chat.applyDefaults {
			chat.applyDefaults = false
			if updates := aiOptionsToApplyOnOpen(chat.transcript.Options, w.set.AIAgents[chat.agent.ID].Options); len(updates) > 0 {
				w.aiApplyDefaultOptions(chat, updates)
			}
		}
		if len(chat.transcript.Entries) == 0 {
			w.ensureAIRecentLoaded(chat)
		}
		if pending := w.ai.pendingSend; pending != nil {
			w.ai.pendingSend = nil
			if !w.aiSendWithRefs(pending.text, pending.refs, false) {
				w.aiRestorePromptToDraft(pending.text, pending.refs)
			}
		}
		return
	}
	w.aiRestorePendingSendToDraft()
	var authErr *agents.AuthRequiredError
	if errors.As(err, &authErr) && authErr != nil {
		chat.status = aiChatAuthRequired
		chat.authErr = authErr
		chat.errMsg = ""
		return
	}
	chat.status = aiChatError
	if chat.isProvider() {
		chat.errMsg = aiChatProviderError(err)
		return
	}
	if errors.Is(err, acp.ErrNotSupported) {
		chat.errMsg = locales.AiHistoryLoadUnsupported()
		return
	}
	chat.errMsg = err.Error()
}

// aiRetryCurrent retries connecting the current chat's agent (used after auth
// or connection errors).
func (w *Workbench) aiRetryCurrent() {
	if chat := w.ai.chat; chat != nil {
		if chat.status == aiChatAuthRequired && w.ai.service != nil {
			// A sign-in done in the terminal is only seen by a fresh process.
			w.ai.service.ResetAgent(chat.agent.ID)
			w.aiAgentStopped(chat.agent.ID, nil)
		}
		w.aiKeepQueue(func() { w.aiStartChat(chat.agent) })
		return
	}
	w.aiNewChat()
}

// aiAuthenticate invokes an agent-managed sign-in method and retries Open on success.
func (w *Workbench) aiAuthenticate(methodID string) {
	chat := w.ai.chat
	if chat == nil || chat.authBusy || !w.aiCanConnect() {
		return
	}
	ws, ok := w.aiWorkspace()
	if !ok {
		return
	}
	chat.authBusy = true
	chat.authErrMsg = ""
	agent := chat.agent
	ctx, svc := w.aiChatContext(chat), w.aiChatService(chat)
	go func() {
		err := svc.Authenticate(ctx, agent, ws, methodID)
		w.updateLive(func() {
			if w.ai.chat != chat {
				return
			}
			chat.authBusy = false
			if err != nil {
				chat.authErrMsg = locales.AiAuthFailed(err.Error())
				return
			}
			w.aiKeepQueue(func() { w.aiStartChat(agent) })
		})
	}()
}

// aiLaunchTerminalLogin launches a terminal authentication method in a new
// integrated terminal session.
func (w *Workbench) aiLaunchTerminalLogin(method acp.AuthMethod) {
	chat := w.ai.chat
	if chat == nil {
		return
	}
	launch, ok := agents.TerminalLogin(chat.agent, method)
	if !ok {
		return
	}
	dir := w.termDir()
	cmd := append([]string{launch.Command}, launch.Args...)
	title := chat.agent.Name
	if method.Name != "" {
		title = method.Name
	}
	if w.isRemote() {
		if sess := w.openRemoteTerminal(dir); sess != nil {
			sess.name = title
			line := formatPOSIXShellCommand(cmd, method.Env) + "\n"
			if sess.term != nil {
				sess.term.Send([]byte(line))
			} else {
				sess.send = append(sess.send, line...)
			}
		}
		chat.authNotice = locales.AiAuthTerminalStarted()
		return
	}
	w.newTerminalCommand(dir, title, cmd, launch.Env)
	chat.authNotice = locales.AiAuthTerminalStarted()
}

func formatPOSIXShellCommand(cmd []string, extraEnv map[string]string) string {
	quote := func(s string) string {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	parts := make([]string, 0, len(extraEnv)+len(cmd))
	if len(extraEnv) > 0 {
		keys := make([]string, 0, len(extraEnv))
		for k := range extraEnv {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			parts = append(parts, k+"="+quote(extraEnv[k]))
		}
	}
	for _, arg := range cmd {
		parts = append(parts, quote(arg))
	}
	return strings.Join(parts, " ")
}

// aiFocusInput opens the AI panel and focuses the chat message input.
func (w *Workbench) aiFocusInput() {
	w.aiOpen = true
	w.ai.focusInput = true
}

// aiSend sends the current draft text and attached references to the active
// conversation, or queues them behind its running turn. Returns true if it took
// them (so callers clear draft).
func (w *Workbench) aiSend(text string) bool {
	return w.aiSendWithRefs(text, w.ai.refs, true)
}

// aiSendWithRefs sends text along with refs to the active conversation, or
// queues them while it is replying. When clearComposer is true, the composer draft and reference chips are cleared.
func (w *Workbench) aiSendWithRefs(text string, refs []agents.Ref, clearComposer bool) bool {
	chat := w.ai.chat
	if chat == nil || chat.status != aiChatReady && !chat.running() || chat.info.ID == "" ||
		chat.isProvider() && !w.aiProviderChatAvailable() {
		return false
	}
	if strings.TrimSpace(text) == "" && len(refs) == 0 {
		return false
	}
	prompt := aiPendingPrompt{text: text, refs: slices.Clone(refs)}
	if clearComposer {
		if imp, ok := w.aiSendImplicitRef(chat, prompt.refs); ok {
			prompt.implicit = &imp
		}
	}
	// Snapshot open buffers for explicit file references on the main thread
	// before leaving for the background goroutine that invokes agents.Blocks.
	// Implicit RefFile references only carry path and cursor line, so no buffer
	// read is needed.
	prompt.buffers = make(map[string]string, len(prompt.refs))
	for _, ref := range prompt.refs {
		if !chat.isProvider() && ref.Kind == agents.RefFile && !ref.Implicit && ref.Path != "" {
			if t := w.aiFindOpenTextTab(ref.Path); t != nil {
				prompt.buffers[ref.Path] = t.st.Buffer.String()
			}
		}
	}
	if clearComposer {
		w.ai.draft = ""
		w.ai.refs = nil
		w.aiCloseCompletion()
	}
	if chat.running() {
		chat.enqueue(prompt)
		return true
	}
	w.aiStartPrompt(chat, prompt)
	return true
}

// aiStartPrompt begins a turn of chat, which must be ready, with prompt.
func (w *Workbench) aiStartPrompt(chat *aiChatSession, prompt aiPendingPrompt) {
	if chat.isProvider() && !w.aiProviderChatAvailable() {
		w.aiReturnUnsent(chat, prompt)
		chat.pauseQueue()
		return
	}
	text, allRefs := prompt.text, slices.Clone(prompt.refs)
	if prompt.implicit != nil {
		allRefs = append(allRefs, *prompt.implicit)
	}
	if chat.firstPrompt == "" {
		chat.firstPrompt = aiFirstPromptSummary(text, prompt.refs, w.aiRootPath())
	}
	caps := chat.info.Agent.AgentCapabilities.PromptCapabilities
	ctx := chat.beginPrompt(w.aiChatContext(chat))

	if len(allRefs) == 0 {
		blocks := []acp.ContentBlock{acp.TextBlock(text)}
		chat.transcript.AddUser(blocks)
		w.aiRunPrompt(ctx, chat, blocks)
		return
	}

	chat.preparing = &prompt
	var remoteFS agents.RemoteFS
	if w.ws != nil && w.ws.IsRemote() && w.remote.session != nil && w.remote.wsBackend != nil {
		_, _, remoteFS = w.remote.session.ACPRuntime(w.remote.wsBackend.HandleID(), w.remote.wsBackend)
	}
	go func() {
		readFile := agents.ReadPreferring(func(path string) (string, bool) {
			content, ok := prompt.buffers[path]
			return content, ok
		})
		if remoteFS != nil {
			readFile = func(path string) (string, error) {
				if content, ok := prompt.buffers[path]; ok {
					return content, nil
				}
				return remoteFS.ReadTextFile(ctx, path)
			}
		}
		refBlocks, err := agents.Blocks(allRefs, caps, readFile)
		blocks := make([]acp.ContentBlock, 0, len(refBlocks)+1)
		if strings.TrimSpace(text) != "" {
			blocks = append(blocks, acp.TextBlock(text))
		}
		blocks = append(blocks, refBlocks...)

		// Record the user message on the UI thread before Prompt starts so it
		// always precedes streamed agent chunks in Transcript.Entries.
		w.updateLive(func() {
			if !w.ai.live(chat) || ctx.Err() != nil {
				return
			}
			if err != nil {
				chat.endPrompt("", err)
				w.aiReturnUnsent(chat, prompt)
				chat.pauseQueue()
				w.toast(aiAttachError(err))
				return
			}
			chat.preparing = nil
			chat.transcript.AddUser(blocks)
			chat.wantScrollBottom = true
			w.aiRunPrompt(ctx, chat, blocks)
		})
	}()
}

func (w *Workbench) aiPromptCaller(chat *aiChatSession) func(context.Context, agents.ChatID, []acp.ContentBlock) (acp.StopReason, error) {
	if w.ai.promptFn != nil {
		return w.ai.promptFn
	}
	return w.aiChatService(chat).Prompt
}

// aiRunPrompt sends blocks in the background and finishes the turn they start.
func (w *Workbench) aiRunPrompt(ctx context.Context, chat *aiChatSession, blocks []acp.ContentBlock) {
	prompt, chatID := w.aiPromptCaller(chat), chat.info.ID
	go func() {
		stop, err := acp.StopCancelled, ctx.Err()
		if err == nil {
			stop, err = prompt(ctx, chatID, blocks)
		}
		w.updateLive(func() {
			if w.ai.live(chat) {
				completed := err == nil && stop == acp.StopEndTurn && !chat.turnDenied
				w.aiFinishPrompt(chat, blocks, stop, err)
				w.aiAdvanceQueue(chat, completed)
			}
		})
	}()
}

func (w *Workbench) aiFinishPrompt(chat *aiChatSession, blocks []acp.ContentBlock, stop acp.StopReason, err error) {
	// The agent's exit may have been reported before the turn's result.
	disconnected := chat.status == aiChatDisconnected
	chat.endPrompt(stop, err)
	if disconnected {
		chat.status = aiChatDisconnected
	}
	if chat.isProvider() && errors.Is(err, agents.ErrProviderPermissionDenied) {
		w.toast(locales.AiChatProviderDenied())
		return
	}
	if errors.Is(err, agents.ErrChatDisconnected) {
		chat.status = aiChatDisconnected
		chat.errMsg = err.Error()
		return
	}
	if err != nil {
		if !errors.Is(err, context.Canceled) && stop != acp.StopCancelled {
			message := err.Error()
			if chat.isProvider() {
				message = aiChatProviderError(err)
			}
			chat.addTurnError(locales.AiPromptFailed(message), blocks)
			chat.wantScrollBottom = true
		}
		return
	}
	chat.sentCount++
	w.ai.recent.loaded = false
	w.aiRecordChatHistory(chat)
}

// aiRetryTurnError dismisses the failed turn banner and retries its prompt blocks.
func (w *Workbench) aiRetryTurnError(chat *aiChatSession, errID uint64) {
	if chat == nil || w.ai.chat != chat || chat.status != aiChatReady || chat.info.ID == "" || chat.isProvider() && !w.aiProviderChatAvailable() {
		return
	}
	var blocks []acp.ContentBlock
	for _, e := range chat.turnErrors {
		if e.id == errID {
			blocks = slices.Clone(e.blocks)
			break
		}
	}
	if len(blocks) == 0 {
		return
	}
	chat.dismissTurnError(errID)
	w.aiRunPrompt(chat.beginPrompt(w.aiChatContext(chat)), chat, blocks)
}

func (w *Workbench) aiSendFromCommand() {
	w.aiSend(w.ai.draft)
}

func (w *Workbench) aiInsertNewlineCommand() {
	w.ai.insertNewline = true
}

// aiCancel stops the showing conversation's turn, or its connection attempt.
func (w *Workbench) aiCancel() {
	chat := w.ai.chat
	if chat != nil && chat.status == aiChatConnecting {
		w.aiRestorePendingSendToDraft()
		w.closeAIChat(chat)
		return
	}
	w.aiStopChat(chat)
}

// aiStopChat stops chat's turn, wherever chat is, and pauses its queue.
func (w *Workbench) aiStopChat(chat *aiChatSession) {
	if !chat.running() || chat.info.ID == "" {
		return
	}
	if unsent, ok := w.aiInterrupt(chat); ok {
		w.aiReturnUnsent(chat, unsent)
	}
	chat.pauseQueue()
	chat.stopped = true
}

// aiInterrupt cancels chat's running turn, which goes on until the agent
// confirms, unless the prompt was still being prepared: then the turn ends here
// and the prompt is returned.
func (w *Workbench) aiInterrupt(chat *aiChatSession) (unsent aiPendingPrompt, ok bool) {
	if chat.preparing != nil {
		unsent = *chat.preparing
		chat.promptCancel()
		chat.endPrompt(acp.StopCancelled, context.Canceled)
		return unsent, true
	}
	if chat.isProvider() {
		// Direct chat has no cancel notification.
		if chat.promptCancel != nil {
			chat.promptCancel()
		}
		return unsent, false
	}
	svc, id := chat.svc, chat.info.ID
	if svc != nil {
		go func() { _ = svc.Cancel(id) }()
	}
	return unsent, false
}

// aiSetOption optimistically updates the selected option in the UI, sends
// SetOption in the background, saves the confirmed value in settings.json as
// the default for this agent's new chats, and rolls back with a toast on failure.
func (w *Workbench) aiSetOption(optionID, value string) {
	chat := w.ai.chat
	if chat == nil || chat.isProvider() || chat.info.ID == "" || (chat.svc == nil && w.ai.setOptionFn == nil) {
		return
	}
	if chat.status != aiChatReady && chat.status != aiChatRunning {
		return
	}
	seq, prev, ok := chat.beginOptionChange(optionID, value)
	if !ok {
		return
	}
	agentID := chat.agent.ID

	chatID := chat.info.ID
	ctx := w.aiChatContext(chat)
	setFn := w.aiSetOptionCaller(chat)
	go func() {
		opts, err := setFn(ctx, chatID, optionID, value)
		w.updateLive(func() {
			if !w.ai.live(chat) {
				return
			}
			if err != nil {
				if chat.finishOptionError(optionID, seq, value, prev) && !errors.Is(err, context.Canceled) {
					w.toast(locales.AiSetOptionFailed(err.Error()))
				}
				return
			}
			if chat.finishOptionSuccess(optionID, seq, opts) {
				w.saveAIAgentOption(agentID, optionID, value)
			}
		})
	}()
}

func (w *Workbench) aiSetOptionCaller(chat *aiChatSession) func(context.Context, agents.ChatID, string, string) ([]acp.ConfigOption, error) {
	if w.ai.setOptionFn != nil {
		return w.ai.setOptionFn
	}
	return w.aiChatService(chat).SetOption
}

// aiApplyDefaultOptions applies remembered per-agent option defaults after a
// new session opens, updating the UI optimistically and rolling back on error.
func (w *Workbench) aiApplyDefaultOptions(chat *aiChatSession, updates []aiOptionUpdate) {
	if chat == nil || chat.info.ID == "" || len(updates) == 0 {
		return
	}
	type pendingOpt struct {
		optionID string
		value    string
		prev     string
		seq      uint64
	}
	queue := make([]pendingOpt, 0, len(updates))
	for _, u := range updates {
		seq, prev, ok := chat.beginOptionChange(u.OptionID, u.Value)
		if !ok {
			continue
		}
		queue = append(queue, pendingOpt{optionID: u.OptionID, value: u.Value, prev: prev, seq: seq})
	}
	if len(queue) == 0 {
		return
	}
	chatID := chat.info.ID
	ctx := w.aiChatContext(chat)
	setFn := w.aiSetOptionCaller(chat)
	go func() {
		for _, item := range queue {
			if ctx.Err() != nil {
				return
			}
			opts, err := setFn(ctx, chatID, item.optionID, item.value)
			item := item
			w.updateLive(func() {
				if !w.ai.live(chat) {
					return
				}
				if err != nil {
					if chat.finishOptionError(item.optionID, item.seq, item.value, item.prev) && !errors.Is(err, context.Canceled) {
						w.toast(locales.AiSetOptionFailed(err.Error()))
					}
					return
				}
				chat.finishOptionSuccess(item.optionID, item.seq, opts)
			})
		}
	}()
}

// aiPickAttachFiles opens the native file picker (or remote path picker when
// connected over SSH) for attaching workspace files as AI chat references.
func (w *Workbench) aiPickAttachFiles() {
	if w.ai.pickingFiles || w.ws == nil {
		return
	}
	if w.ws.IsRemote() {
		if w.remote.session == nil {
			return
		}
		wsGen := w.wsGen
		w.openRemotePathPicker(remotePickFile, w.defaultRemotePickerDir(), func(posixPath string) {
			if wsGen != w.wsGen {
				return
			}
			w.aiAttachResolvedPaths(nil, []string{posixPath})
		}, nil)
		return
	}
	if w.win == nil {
		return
	}
	w.ai.pickingFiles = true
	opts := mygo.OpenDialogOptions{
		Parent:      w.win,
		Title:       locales.AiAttachTitle(),
		DefaultPath: w.ws.Root(),
		Multiple:    true,
	}
	wsGen := w.wsGen
	go func() {
		paths, err := mygo.Dialog.Open(opts)
		w.updateLive(func() {
			w.ai.pickingFiles = false
			if err != nil {
				w.toast(locales.AiAttachFailed(err.Error()))
			} else if w.wsGen == wsGen {
				w.aiAttachLocalPaths(paths)
			}
		})
	}()
}

// aiAttachLocalPaths attaches files and folders of this computer, as picked,
// dropped or pasted by the user, resolving them off the UI thread.
func (w *Workbench) aiAttachLocalPaths(paths []string) {
	if len(paths) == 0 || w.ws == nil {
		return
	}
	cloned := slices.Clone(paths)
	wsGen, noImages := w.wsGen, w.aiUsesProvider()
	go func() {
		dirs, files := fsutil.SplitDirs(cloned)
		var images []agents.Ref
		files = slices.DeleteFunc(files, func(path string) bool {
			if noImages {
				return false
			}
			// One that cannot be read as an image is attached as any file.
			img, err := agents.ReadImage(path)
			if err == nil {
				images = append(images, agents.Ref{Kind: agents.RefImage, Path: path, Image: img})
			}
			return err == nil
		})
		w.updateLive(func() {
			if w.wsGen != wsGen {
				return
			}
			if w.ws.IsRemote() {
				// The agent runs on the host, where these paths mean nothing.
				for i := range images {
					images[i].Path = ""
				}
			}
			w.aiAddRefs(images...)
			w.aiAttachResolvedPaths(dirs, files)
		})
	}()
}

// aiAttachResolvedPaths attaches folders and files. Paths outside the
// workspace are for agents on this computer only: custom API conversations
// are limited to the workspace, and remote agents do not see local files.
func (w *Workbench) aiAttachResolvedPaths(dirs, files []string) {
	allowOutside := !w.ws.IsRemote() && !w.aiUsesProvider()
	refs, outside := aiPartitionWorkspaceRefsWithStyle(w.pathStyle(), dirs, files, w.aiRootPath(), allowOutside)
	if len(refs) > 0 {
		w.aiAddRefs(refs...)
	}
	if outside > 0 {
		w.toast(locales.AiAttachOutsideWorkspace())
	}
}

// aiUsesProvider reports whether the composer talks to a custom API.
func (w *Workbench) aiUsesProvider() bool {
	if w.ai.chat != nil {
		return w.ai.chat.isProvider()
	}
	return strings.HasPrefix(w.ai.selectedAgentID, "provider:")
}

// aiPaste attaches the files or the image on the clipboard as they are pasted
// into the composer, and leaves any other paste, whose text is given, to it.
func (w *Workbench) aiPaste(text string) bool {
	if w.ws == nil {
		return false
	}
	if paths := w.clipboardFiles(); len(paths) > 0 {
		w.aiAttachLocalPaths(paths)
		return true
	}
	// Office applications copy a picture of the text along with it.
	if text != "" {
		return false
	}
	data, err := w.services.ReadClipboardData(transfer.PNG).Read(transfer.PNG)
	if errors.Is(err, transfer.ErrFormat) {
		return false
	}
	chat := w.ai.chat
	if w.aiUsesProvider() || chat != nil && chat.info.ID != "" && !chat.info.Agent.AgentCapabilities.PromptCapabilities.Image {
		w.toast(locales.AiAttachImageUnsupported())
		return true
	}
	var img *agents.Image
	if err == nil {
		img, err = agents.NewImage("", data)
	}
	if err != nil {
		w.toast(aiAttachError(err))
		return true
	}
	w.aiAddRefs(agents.Ref{Kind: agents.RefImage, Image: img})
	return true
}

func aiAttachError(err error) string {
	switch {
	case errors.Is(err, agents.ErrImageUnsupported):
		return locales.AiAttachImageUnsupported()
	case errors.Is(err, agents.ErrImageTooLarge):
		return locales.AiAttachImageTooLarge(agents.MaxImageBytes >> 20)
	default:
		return locales.AiAttachFailed(err.Error())
	}
}

// rejects reports whether optionID turns the permission request down.
func (c *aiChatSession) rejects(id agents.PermissionID, optionID string) bool {
	for _, tool := range aiPendingPermissions(c.transcript) {
		if tool.Permission == nil || tool.Permission.ID != id {
			continue
		}
		_, reject := aiPartitionPermissionOptions(tool.Permission.Options)
		return slices.ContainsFunc(reject, func(o acp.PermissionOption) bool { return o.OptionID == optionID })
	}
	return false
}

// aiRespondPermission resolves a pending permission request.
func (w *Workbench) aiRespondPermission(id agents.PermissionID, optionID string) {
	chat := w.ai.chat
	if chat == nil || chat.svc == nil || chat.permResponding[id] {
		return
	}
	if chat.permResponding == nil {
		chat.permResponding = make(map[agents.PermissionID]bool)
	}
	chat.permResponding[id] = true
	if chat.rejects(id, optionID) {
		chat.turnDenied = true
	}
	chat.svc.RespondPermission(id, acp.PermissionOutcome{OptionID: optionID})
}

// handleAIEvent runs on the UI thread for every agents.Event delivered by Host.
func (w *Workbench) handleAIEvent(ev agents.Event) {
	switch e := ev.(type) {
	case agents.EventUpdate:
		chat, titleChanged := w.ai.applyEventUpdate(e.Chat, e.Update)
		if chat == nil {
			return
		}
		if chat.autoScroll {
			chat.wantScrollBottom = true
		}
		if titleChanged && chat.sentCount > 0 {
			w.aiRecordChatHistory(chat)
		}
	case agents.EventPermission:
		if chat := w.ai.applyEventPermission(e); chat != nil && chat.autoScroll {
			chat.wantScrollBottom = true
		}
	case agents.EventPermissionDone:
		w.ai.clearEventPermission(e.ID)
	case agents.EventFileWritten:
		// Open buffers are already updated in place via ApplyToOpenDocument;
		// disk writes will be observed by the workspace watcher.
	case agents.EventAgentExited:
		w.aiAgentStopped(e.AgentID, e.Err)
	}
}

// aiAgentStopped disconnects every conversation the agent's process served.
// One that is connecting waits for the next process.
func (w *Workbench) aiAgentStopped(agentID string, err error) {
	for _, chat := range w.ai.sessions() {
		if chat.agent.ID != agentID || chat.status != aiChatReady && chat.status != aiChatRunning {
			continue
		}
		unsent := chat.preparing
		chat.endPrompt("", err)
		chat.status = aiChatDisconnected
		if unsent != nil {
			w.aiReturnUnsent(chat, *unsent)
		}
		chat.pauseQueue()
		if err != nil {
			chat.errMsg = err.Error()
		}
	}
}

// aiRecordChatHistory persists the conversation summary into <UserData>/ai/chats.json.
func (w *Workbench) aiRecordChatHistory(chat *aiChatSession) {
	if w.opts.UserData == "" || chat == nil || chat.info.SessionID == "" || chat.info.AgentID == "" {
		return
	}
	root := w.aiRootPath()
	if root == "" {
		return
	}
	title := strings.TrimSpace(chat.transcript.Title)
	if title == "" {
		title = chat.firstPrompt
	}
	rec := agents.ChatRecord{
		AgentID:   chat.info.AgentID,
		SessionID: chat.info.SessionID,
		Title:     title,
		Root:      root,
		UpdatedAt: time.Now(),
	}
	go func() {
		idx, _ := w.aiChatIndex()
		if idx == nil {
			return
		}
		if err := idx.Upsert(rec); err != nil {
			slog.Warn("upsert AI chat index", "error", err)
			w.updateLive(func() {
				w.logf(outputApp, true, locales.AiChatIndexSaveFailed(err.Error()))
			})
		}
	}()
}

// aiAddCurrentFileRef adds the active editor's selection (if non-empty) or file
// as a reference to the AI composer.
func (w *Workbench) aiAddCurrentFileRef() {
	ref, ok := w.aiCurrentEditorRef()
	if !ok {
		return
	}
	w.aiAddRefs(ref)
}

// aiCurrentEditorRef builds a RefSelection (when the active editor has a
// non-empty selection) or RefFile for the active text editor tab.
func (w *Workbench) aiCurrentEditorRef() (agents.Ref, bool) {
	return aiEditorRef(w.activeTab())
}

func (w *Workbench) aiRootPath() string {
	if w.ws == nil {
		return ""
	}
	return w.ws.Root()
}

// aiOpenLocation opens a file (relative to workspace or absolute) in the editor
// and navigates to 1-based line if line > 0.
func (w *Workbench) aiOpenLocation(path string, line int) {
	if path == "" || w.ws == nil {
		return
	}
	style := w.pathStyle()
	target := path
	if !style.IsAbs(target) {
		target = style.Join(w.ws.Root(), style.FromSlash(target))
	}
	target = style.Clean(target)
	if !w.ws.Contains(target) {
		w.toast(locales.WorkspacePathOutside())
		return
	}
	if w.isDir(target) {
		w.revealPath(target)
		return
	}
	t := w.openFile(target, false)
	if t == nil || line <= 0 {
		return
	}
	ensureMarkdownSourceVisible(t)
	pos := editor.Pos{Line: line - 1, Col: 0}
	if t.st != nil && t.kind == kindText {
		w.goToLine(t, line, 0)
		return
	}
	t.goTo = &pos
}

// aiHandleMarkdownLink handles clicks on links inside AI agent markdown messages:
// file:// URIs and relative paths open in the editor; remote URLs open via services.
func (w *Workbench) aiHandleMarkdownLink(rawURL string) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return
	}
	if strings.HasPrefix(rawURL, "file://") {
		path, line := parseAIFileURI(rawURL)
		if path != "" {
			w.aiOpenLocation(path, line)
		}
		return
	}
	if u, err := url.Parse(rawURL); err == nil && u.Scheme != "" {
		if ui.SafeToOpen(rawURL) {
			w.services.OpenURL(rawURL)
		}
		return
	}
	// Relative or bare local file path, optionally ending in :line or #Lline.
	path, line := splitPathAndLine(rawURL)
	if path != "" {
		w.aiOpenLocation(path, line)
	}
}

func parseAIFileURI(raw string) (path string, line int) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" {
		return "", 0
	}
	path = u.Path
	if len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	if frag := strings.TrimPrefix(u.Fragment, "L"); frag != "" {
		num, _, _ := strings.Cut(frag, ":")
		num, _, _ = strings.Cut(num, "-")
		if n, err := strconv.Atoi(num); err == nil && n > 0 {
			line = n
		}
	}
	if line == 0 {
		path, line = splitPathAndLine(path)
	}
	return filepath.FromSlash(path), line
}

func splitPathAndLine(raw string) (string, int) {
	if idx := strings.IndexByte(raw, '#'); idx >= 0 {
		frag := strings.TrimPrefix(raw[idx+1:], "L")
		num, _, _ := strings.Cut(frag, ":")
		num, _, _ = strings.Cut(num, "-")
		line, _ := strconv.Atoi(num)
		return raw[:idx], max(0, line)
	}
	if idx := strings.LastIndexByte(raw, ':'); idx > 1 {
		if n, err := strconv.Atoi(raw[idx+1:]); err == nil && n > 0 {
			return raw[:idx], n
		}
	}
	return raw, 0
}

func aiFirstPromptSummary(text string, refs []agents.Ref, root string) string {
	s := strings.Join(strings.Fields(text), " ")
	if s == "" && len(refs) > 0 {
		s = refs[0].Label(root)
		if s == "" && refs[0].Kind == agents.RefImage {
			s = locales.AiAttachImage()
		}
	}
	runes := []rune(s)
	const maxRunes = 80
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return s
}
