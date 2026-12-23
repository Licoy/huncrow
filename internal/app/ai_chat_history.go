package app

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// aiHistoryItem represents one conversation shown in the AI history popover.
type aiHistoryItem struct {
	AgentID   string
	SessionID string
	Title     string
	UpdatedAt time.Time
	Current   bool
	Removable bool
	FromAgent bool
}

// aiRecentChatLimit is how many recent conversations the empty AI chat lists.
const aiRecentChatLimit = 3

// aiRecentState holds the cached recent conversations for the empty AI state.
type aiRecentState struct {
	loaded    bool
	loading   bool
	agentID   string
	wsGen     uint64
	gen       uint64
	canResume bool
	items     []aiHistoryItem
}

func (r *aiRecentState) nextGen() uint64 {
	r.gen++
	return r.gen
}

// filterAIRecentItems returns up to limit recent conversations excluding the
// currently active empty session.
func filterAIRecentItems(items []aiHistoryItem, currentSessionID string, limit int) []aiHistoryItem {
	if len(items) == 0 || limit <= 0 {
		return nil
	}
	out := make([]aiHistoryItem, 0, min(len(items), limit))
	for _, it := range items {
		if it.SessionID == "" || it.Current || (currentSessionID != "" && it.SessionID == currentSessionID) {
			continue
		}
		out = append(out, it)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// aiHistoryState holds the state of the AI panel's conversation history popover.
type aiHistoryState struct {
	open          bool
	justOpened    bool
	loading       bool
	errMsg        string
	gen           uint64
	agent         agents.Agent
	canResume     bool
	items         []aiHistoryItem
	hi            int // over the background conversations, then items
	kbNav         bool
	list          ui.ListState
	panelHandle   ui.Handle
	triggerHandle ui.Handle
}

func (h *aiHistoryState) nextGen() uint64 {
	h.gen++
	return h.gen
}

// applyResult applies an asynchronous history load result if gen is still
// current and the popover is open. Returns false when discarded as stale.
func (h *aiHistoryState) applyResult(gen uint64, items []aiHistoryItem, canResume bool, err error) bool {
	if gen != h.gen || !h.open {
		return false
	}
	h.loading = false
	h.canResume = canResume
	h.hi = -1
	h.kbNav = false
	if err != nil {
		h.errMsg = err.Error()
		h.items = nil
		return true
	}
	h.errMsg = ""
	h.items = items
	return true
}

// parseAISessionTime parses an ACP SessionSummary UpdatedAt wire timestamp.
func parseAISessionTime(raw *string) time.Time {
	if raw == nil {
		return time.Time{}
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// buildAIHistoryItems builds the ordered history items for agentID from either
// agent-returned sessions (backfilling missing titles/timestamps from local
// ChatIndex records) or the local ChatIndex records filtered to agentID.
func buildAIHistoryItems(agentID, currentSessionID string, agentSessions []acp.SessionSummary, useAgent bool, localRecords []agents.ChatRecord) []aiHistoryItem {
	localBySession := make(map[string]agents.ChatRecord, len(localRecords))
	var localForAgent []agents.ChatRecord
	for _, r := range localRecords {
		if r.AgentID != agentID || r.SessionID == "" {
			continue
		}
		if _, exists := localBySession[r.SessionID]; !exists {
			localBySession[r.SessionID] = r
			localForAgent = append(localForAgent, r)
		}
	}

	var items []aiHistoryItem
	seen := make(map[string]bool)
	if useAgent {
		items = make([]aiHistoryItem, 0, len(agentSessions))
		for _, s := range agentSessions {
			if s.SessionID == "" || seen[s.SessionID] {
				continue
			}
			seen[s.SessionID] = true
			title := ""
			if s.Title != nil {
				title = strings.TrimSpace(*s.Title)
			}
			updated := parseAISessionTime(s.UpdatedAt)
			if local, ok := localBySession[s.SessionID]; ok {
				if title == "" {
					title = strings.TrimSpace(local.Title)
				}
				if updated.IsZero() {
					updated = local.UpdatedAt
				}
			}
			items = append(items, aiHistoryItem{
				AgentID:   agentID,
				SessionID: s.SessionID,
				Title:     title,
				UpdatedAt: updated,
				Current:   currentSessionID != "" && s.SessionID == currentSessionID,
				Removable: false,
				FromAgent: true,
			})
		}
	} else {
		items = make([]aiHistoryItem, 0, len(localForAgent))
		for _, r := range localForAgent {
			if seen[r.SessionID] {
				continue
			}
			seen[r.SessionID] = true
			items = append(items, aiHistoryItem{
				AgentID:   agentID,
				SessionID: r.SessionID,
				Title:     strings.TrimSpace(r.Title),
				UpdatedAt: r.UpdatedAt,
				Current:   currentSessionID != "" && r.SessionID == currentSessionID,
				Removable: true,
				FromAgent: false,
			})
		}
	}

	slices.SortStableFunc(items, func(a, b aiHistoryItem) int {
		switch {
		case a.UpdatedAt.IsZero() && b.UpdatedAt.IsZero():
			return 0
		case a.UpdatedAt.IsZero():
			return 1
		case b.UpdatedAt.IsZero():
			return -1
		default:
			return b.UpdatedAt.Compare(a.UpdatedAt)
		}
	})
	return items
}

// aiChatIndex lazily opens and returns the shared local ChatIndex. Must only be
// called from a background goroutine (never on the UI thread).
func (w *Workbench) aiChatIndex() (*agents.ChatIndex, error) {
	if w.opts.UserData == "" {
		return nil, nil
	}
	indexPath := filepath.Join(w.opts.UserData, "ai", "chats.json")
	w.ai.chatIndexMu.Lock()
	defer w.ai.chatIndexMu.Unlock()
	if w.ai.chatIndex != nil || w.ai.chatIndexTried {
		return w.ai.chatIndex, nil
	}
	w.ai.chatIndexTried = true
	opened, err := agents.OpenChatIndex(indexPath)
	if err != nil {
		slog.Warn("open AI chat index", "path", indexPath, "error", err)
		w.updateLive(func() {
			w.logf(outputApp, true, locales.AiChatIndexOpenFailed(err.Error()))
		})
	}
	w.ai.chatIndex = opened
	return opened, err
}

func (w *Workbench) aiHistoryTargetAgent() (agents.Agent, bool) {
	if w.ai.chat != nil && w.ai.chat.agent.ID != "" {
		return w.ai.chat.agent, !w.ai.chat.isProvider()
	}
	agent, ok := aiPickAgent(w.aiChatAgents(), w.ai.selectedAgentID, w.set.AIDefaultAgent)
	return agent, ok && agent.ProviderID == ""
}

func (w *Workbench) aiCanOpenHistory() bool {
	if !w.aiCanConnect() {
		return false
	}
	_, ok := w.aiHistoryTargetAgent()
	return ok || len(w.ai.background) > 0
}

func (w *Workbench) aiToggleHistory() {
	if w.ai.history.open {
		w.aiCloseHistory()
		return
	}
	w.aiOpenHistory()
}

func (w *Workbench) aiOpenHistoryCommand() {
	w.aiOpen = true
	if !w.aiCanOpenHistory() {
		return
	}
	w.aiOpenHistory()
}

func (w *Workbench) aiCloseHistory() {
	h := &w.ai.history
	h.open = false
	h.justOpened = false
	h.loading = false
	h.errMsg = ""
	h.hi = -1
	h.kbNav = false
	h.nextGen()
}

func (w *Workbench) aiOpenHistory() {
	if !w.aiCanConnect() {
		return
	}
	agent, ok := w.aiHistoryTargetAgent()
	if !ok && len(w.ai.background) == 0 {
		return
	}
	ws, hasWS := w.aiWorkspace()
	if !hasWS {
		return
	}
	if !ok {
		// Direct chat keeps no history: list the background conversations only.
		agent = agents.Agent{}
	}
	w.closePopupMenu()
	h := &w.ai.history
	h.open = true
	h.justOpened = true
	h.loading = ok
	h.errMsg = ""
	h.items = nil
	h.agent = agent
	h.hi = -1
	h.kbNav = false
	h.list.ScrollTo(0, ui.Start)
	gen := h.nextGen()
	if !ok {
		return
	}

	hasInfo := w.ai.chat != nil && w.ai.chat.info.ID != "" && w.ai.chat.agent.ID == agent.ID
	tryAgentList := !hasInfo || w.ai.chat.info.Agent.AgentCapabilities.SessionCapabilities.List != nil
	canResume := !hasInfo || w.ai.chat.info.Agent.AgentCapabilities.LoadSession
	h.canResume = canResume

	currentSessionID := ""
	if w.ai.chat != nil && w.ai.chat.agent.ID == agent.ID {
		currentSessionID = w.ai.chat.info.SessionID
	}

	svc := w.aiService()
	ctx := w.ai.ensureOpContext(w.ctx)
	wsGen := w.wsGen

	go func() {
		idx, idxErr := w.aiChatIndex()
		var localRecords []agents.ChatRecord
		if idx != nil {
			localRecords = idx.List(ws.Root)
		}

		var (
			agentSessions []acp.SessionSummary
			useAgent      bool
			loadErr       error
		)
		if tryAgentList {
			sessions, err := svc.Sessions(ctx, agent, ws)
			switch {
			case err == nil:
				agentSessions = sessions
				useAgent = true
			case errors.Is(err, acp.ErrNotSupported):
				// Agent does not support session/list; fall back to local index.
			default:
				loadErr = err
			}
		} else if idx == nil && idxErr != nil {
			loadErr = idxErr
		}

		w.updateLive(func() {
			if w.wsGen != wsGen {
				return
			}
			// Re-read active session ID and loadSession capability in case the
			// connection finished while history was loading.
			curSess := currentSessionID
			resumeOK := canResume
			if w.ai.chat != nil && w.ai.chat.agent.ID == agent.ID {
				if w.ai.chat.info.SessionID != "" {
					curSess = w.ai.chat.info.SessionID
				}
				if w.ai.chat.info.ID != "" {
					resumeOK = w.ai.chat.info.Agent.AgentCapabilities.LoadSession
				}
			}
			if loadErr != nil {
				if !errors.Is(loadErr, context.Canceled) {
					w.ai.history.applyResult(gen, nil, resumeOK, loadErr)
				}
				return
			}
			items := buildAIHistoryItems(agent.ID, curSess, agentSessions, useAgent, localRecords)
			w.ai.history.applyResult(gen, items, resumeOK, nil)
			w.syncAIRecentFromHistory(agent.ID, curSess, items, resumeOK)
		})
	}()
}

func (w *Workbench) syncAIRecentFromHistory(agentID, curSess string, items []aiHistoryItem, canResume bool) {
	r := &w.ai.recent
	if r.agentID != "" && r.agentID != agentID {
		return
	}
	r.agentID = agentID
	r.wsGen = w.wsGen
	r.loaded = true
	r.loading = false
	r.canResume = canResume
	r.items = filterAIRecentItems(items, curSess, aiRecentChatLimit)
}

// ensureAIRecentLoaded lazily loads up to 3 recent conversations for the empty
// chat state using the same agent-sessions / local-index sources as history.
func (w *Workbench) ensureAIRecentLoaded(chat *aiChatSession) {
	if chat == nil || chat.isProvider() || chat.agent.ID == "" || !w.aiCanConnect() {
		return
	}
	if w.win == nil && w.updateFn == nil {
		return
	}
	ws, ok := w.aiWorkspace()
	if !ok {
		return
	}
	r := &w.ai.recent
	if (r.loaded || r.loading) && r.agentID == chat.agent.ID && r.wsGen == w.wsGen {
		return
	}
	agent := chat.agent
	r.agentID = agent.ID
	r.wsGen = w.wsGen
	r.loaded = false
	r.loading = true
	r.items = nil
	gen := r.nextGen()

	hasInfo := chat.info.ID != ""
	tryAgentList := hasInfo && chat.info.Agent.AgentCapabilities.SessionCapabilities.List != nil
	canResume := !hasInfo || chat.info.Agent.AgentCapabilities.LoadSession
	r.canResume = canResume
	curSess := chat.info.SessionID
	wsGen := w.wsGen
	svc := w.aiService()
	ctx := w.ai.ensureOpContext(w.ctx)

	go func() {
		idx, _ := w.aiChatIndex()
		var localRecords []agents.ChatRecord
		if idx != nil {
			localRecords = idx.List(ws.Root)
		}
		var (
			agentSessions []acp.SessionSummary
			useAgent      bool
		)
		if tryAgentList {
			if sessions, err := svc.Sessions(ctx, agent, ws); err == nil {
				agentSessions = sessions
				useAgent = true
			}
		}
		w.updateLive(func() {
			if w.wsGen != wsGen || w.ai.recent.gen != gen {
				return
			}
			activeSess := curSess
			resumeOK := canResume
			if cur := w.ai.chat; cur != nil && cur.agent.ID == agent.ID {
				if cur.info.SessionID != "" {
					activeSess = cur.info.SessionID
				}
				if cur.info.ID != "" {
					resumeOK = cur.info.Agent.AgentCapabilities.LoadSession
				}
			}
			items := buildAIHistoryItems(agent.ID, activeSess, agentSessions, useAgent, localRecords)
			w.ai.recent.loading = false
			w.ai.recent.loaded = true
			w.ai.recent.canResume = resumeOK
			w.ai.recent.items = filterAIRecentItems(items, activeSess, aiRecentChatLimit)
		})
	}()
}

func (w *Workbench) aiRemoveHistoryItem(item aiHistoryItem) {
	if !item.Removable || item.AgentID == "" || item.SessionID == "" {
		return
	}
	h := &w.ai.history
	h.items = slices.DeleteFunc(h.items, func(it aiHistoryItem) bool {
		return it.AgentID == item.AgentID && it.SessionID == item.SessionID
	})
	w.ai.recent.items = slices.DeleteFunc(w.ai.recent.items, func(it aiHistoryItem) bool {
		return it.AgentID == item.AgentID && it.SessionID == item.SessionID
	})
	go func() {
		idx, err := w.aiChatIndex()
		if err != nil && idx == nil {
			w.updateLive(func() {
				w.toast(locales.AiHistoryRemoveFailed(err.Error()))
			})
			return
		}
		if idx == nil {
			return
		}
		if err := idx.Remove(item.AgentID, item.SessionID); err != nil {
			slog.Warn("remove AI chat history", "agent", item.AgentID, "session", item.SessionID, "error", err)
			w.updateLive(func() {
				w.toast(locales.AiHistoryRemoveFailed(err.Error()))
			})
		}
	}()
}

// aiHistoryPopover renders the conversation history popover anchored to trigger.
func (w *Workbench) aiHistoryPopover(c *ui.Context, p *theme.Palette, trigger ui.Element) {
	h := &w.ai.history
	trigger.Expanded(h.open)
	if !h.open {
		return
	}
	if !w.aiCanOpenHistory() {
		w.aiCloseHistory()
		return
	}
	justOpened := h.justOpened
	now := time.Now()
	background := w.ai.background
	items := w.aiHistoryItems()
	selectable := len(background)
	if h.canResume {
		selectable += len(items)
	}
	h.hi = min(h.hi, selectable-1)

	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("ai-history-panel")).Bind(&h.panelHandle).
			AttachTo(trigger, ui.AnchorBottomEnd, ui.AnchorTopEnd).
			Margin(theme.Space4, 0, 0, 0).
			Width(theme.AIHistoryWidth).AlignItems(ui.Stretch).
			Background(p.Elev).Border(theme.Hairline, p.Line).Radius(theme.RadiusL).Clip().
			Focusable().FocusRing(false).Role(ui.RoleDialog).Label(locales.AiHistory())
		theme.ShadowPopover.On(panel, p)

		panel.Children(func() {
			if len(background) > 0 {
				w.aiBackgroundList(c, p, background)
			}
			if h.agent.ID == "" {
				return
			}
			// Header bar inside popover.
			ui.Row(c).Height(theme.MenuHeaderHeight+theme.Space4).Padding(0, theme.Space10).Gap(theme.Space6).
				AlignItems(ui.Center).BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Shrink(0).Children(func() {
				ui.Icon(c, icons.History).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
				ui.Text(c, locales.AiHistory()).FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).
					TextColor(p.Text2).SingleLine().MinWidth(0).Grow(1)
				if h.agent.Name != "" {
					ui.Text(c, h.agent.Name).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().Shrink(0)
				}
			})

			switch {
			case h.loading:
				ui.Row(c.Key("ai-history-loading")).Height(theme.AIHistoryRowHeight+theme.Space8).
					Padding(0, theme.Space10).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c).Size(theme.AISpinnerSize, theme.AISpinnerSize).TextColor(p.AccentText).
						Label(locales.AiHistoryLoading())
					ui.Text(c, locales.AiHistoryLoading()).FontSize(theme.FontSmall).TextColor(p.Text2).SingleLine()
				})

			case h.errMsg != "":
				errText := locales.AiHistoryLoadFailed(h.errMsg)
				ui.Row(c.Key("ai-history-error")).Padding(theme.Space8, theme.Space10).Gap(theme.Space8).
					AlignItems(ui.Center).Background(p.ErrSoft).Children(func() {
					ui.Icon(c, icons.Error).FontSize(theme.IconSmall).TextColor(p.Deleted).Shrink(0)
					ui.Text(c, errText).FontSize(theme.FontSmall).TextColor(p.Deleted).
						SingleLine().MinWidth(0).Grow(1).Tooltip(errText)
					textButton(c.Key("ai-history-retry"), p, locales.ActionRetry(), buttonSmall).
						OnClick(w.aiOpenHistory)
				})

			case len(items) == 0:
				ui.Row(c.Key("ai-history-empty")).Height(theme.AIHistoryRowHeight+theme.Space8).
					Padding(0, theme.Space10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.AiHistoryEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine()
				})

			default:
				canResume := h.canResume
				listH := min(float32(len(items))*theme.AIHistoryRowHeight+theme.Space8, theme.AIHistoryMaxHeight)
				ui.List(c.Key("ai-history-list"), &h.list, len(items)).
					Height(listH).
					Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
					Label(locales.AiHistory()).Rows(func(row ui.ListRow) {
					w.aiHistoryRow(row.Context, p, items[row.Index], len(background)+row.Index, canResume, now)
				})
			}
		})

		if justOpened {
			h.panelHandle.Focus(c)
		}

		// Keyboard navigation inside the history popover.
		if selectable > 0 && !w.menu.ctx {
			reveal := func() {
				if h.hi >= len(background) {
					h.list.ScrollIntoView(h.hi - len(background))
				}
			}
			switch {
			case panel.Shortcut(0, ui.KeyDown):
				h.kbNav = true
				h.hi = (h.hi + 1) % selectable
				reveal()
				c.Invalidate()
			case panel.Shortcut(0, ui.KeyUp):
				h.kbNav = true
				if h.hi <= 0 {
					h.hi = selectable - 1
				} else {
					h.hi--
				}
				reveal()
				c.Invalidate()
			case panel.Shortcut(0, ui.KeyEnter):
				switch {
				case h.hi >= len(background):
					it := items[h.hi-len(background)]
					w.aiResumeSession(h.agent, it.SessionID, it.Title)
				case h.hi >= 0:
					w.aiShowChat(background[h.hi])
				}
			}
		}

		if panel.OverlayShortcut(0, ui.KeyEscape) || (!w.menu.ctx && panel.Shortcut(0, ui.KeyEscape)) {
			w.aiCloseHistory()
		}
	})
}

// aiHistoryItems returns the listed history without the conversations still in
// the background, which have a list of their own.
func (w *Workbench) aiHistoryItems() []aiHistoryItem {
	h := &w.ai.history
	if len(w.ai.background) == 0 {
		return h.items
	}
	return slices.DeleteFunc(slices.Clone(h.items), func(it aiHistoryItem) bool {
		return w.ai.findBackground(it.AgentID, it.SessionID) != nil
	})
}

// aiBackgroundList renders the background conversations atop the history
// popover, each with its state and ways to return to it, stop it or close it.
func (w *Workbench) aiBackgroundList(c *ui.Context, p *theme.Palette, chats []*aiChatSession) {
	ui.Row(c.Key("ai-background-head")).Height(theme.MenuHeaderHeight+theme.Space4).Padding(0, theme.Space10).Gap(theme.Space6).
		AlignItems(ui.Center).BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Shrink(0).Children(func() {
		ui.Icon(c, icons.AI).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
		ui.Text(c, locales.AiBackgroundChats()).FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).
			TextColor(p.Text2).SingleLine().MinWidth(0).Grow(1)
	})
	ui.Scroll(c.Key("ai-background-list")).MaxHeight(theme.AIBackgroundMaxHeight).
		Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).Children(func() {
		ui.Column(c).WidthPercent(100).Shrink(0).AlignItems(ui.Stretch).Children(func() {
			for i, chat := range chats {
				w.aiBackgroundRow(c.Key("ai-background-"+strconv.FormatUint(chat.mermaidScopeID(), 10)), p, chat, i)
			}
		})
	})
	if w.ai.history.agent.ID != "" {
		ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
	}
}

func (w *Workbench) aiBackgroundRow(c *ui.Context, p *theme.Palette, chat *aiChatSession, idx int) {
	h := &w.ai.history
	title := chat.title()
	if title == "" {
		title = locales.AiHistoryUntitled()
	}
	activity := chat.activity()
	detail := chat.agent.Name + " · " + activity.label()
	if queue := aiQueueLabel(chat); queue != "" {
		detail += " · " + queue
	}

	row := ui.Row(c).FillWidth().Height(theme.AIBackgroundRowHeight).
		Padding(0, theme.Space4, 0, 0).Gap(theme.Space2).Radius(theme.RadiusS).AlignItems(ui.Center)
	if h.kbNav && h.hi == idx || !h.kbNav && row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.ButtonBase(c.Key("open")).Grow(1).MinWidth(0).Height(theme.AIBackgroundRowHeight).
			Padding(0, theme.Space8).Gap(theme.Space8).Radius(theme.RadiusS).Justify(ui.Start).
			Role(ui.RoleMenuItem).Label(title).Description(detail).Tooltip(title).
			Background(ui.Transparent).Cursor(ui.CursorPointer).
			OnClick(func() { w.aiShowChat(chat) }).
			Children(func() {
				detailColor := p.Text3
				switch activity {
				case aiActivityRunning:
					ui.Spinner(c).Size(theme.AISpinnerSize, theme.AISpinnerSize).TextColor(p.AccentText).
						Label(activity.label()).Shrink(0)
				case aiActivityWaiting:
					detailColor = p.Warning
					ui.Icon(c, icons.ShieldAlert).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
				case aiActivityFailed:
					detailColor = p.Deleted
					ui.Icon(c, icons.Error).FontSize(theme.IconSmall).TextColor(p.Deleted).Shrink(0)
				default:
					ui.Icon(c, icons.Check).FontSize(theme.IconSmall).TextColor(p.Added).Shrink(0)
				}
				ui.Column(c).Grow(1).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
					ui.Text(c, title).FontSize(theme.FontUI).TextColor(p.Text).SingleLine()
					ui.Text(c, detail).FontSize(theme.FontCaption).TextColor(detailColor).SingleLine()
				})
			})
		if chat.running() {
			IconButton{
				Icon:  icons.Stop,
				Label: locales.AiBackgroundStop(),
				Size:  Compact,
			}.Build(c.Key("stop")).OnClick(func() { w.aiStopChat(chat) })
		}
		IconButton{
			Icon:  icons.Close,
			Label: locales.AiBackgroundClose(),
			Size:  Compact,
		}.Build(c.Key("close")).OnClick(func() { w.aiCloseBackgroundChat(chat) })
	})
}

// aiBackgroundWaitingBar points at a background conversation that cannot go on
// without the user's approval.
func (w *Workbench) aiBackgroundWaitingBar(c *ui.Context, p *theme.Palette) {
	for _, chat := range w.ai.background {
		if chat.activity() != aiActivityWaiting {
			continue
		}
		title := chat.title()
		if title == "" {
			title = locales.AiHistoryUntitled()
		}
		text := locales.AiBackgroundWaiting(title)
		bar := ui.ButtonBase(c.Key("ai-background-waiting")).Shrink(0).FillWidth().Justify(ui.Start).
			Padding(theme.Space5, theme.Space10).Gap(theme.Space6).Label(text).Tooltip(text).
			Background(p.Warning.Alpha(theme.AIBannerBgAlpha)).
			BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Cursor(ui.CursorPointer).
			OnClick(func() { w.aiShowChat(chat) })
		if bar.Hovered() || bar.Pressed() {
			bar.Background(p.Hover)
		}
		bar.Children(func() {
			ui.Icon(c, icons.ShieldAlert).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
			ui.Text(c, text).FontSize(theme.FontSmall).TextColor(p.Text).SingleLine().MinWidth(0).Grow(1)
			ui.Icon(c, icons.ArrowRight).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
		})
		return
	}
}

func (w *Workbench) aiHistoryRow(c *ui.Context, p *theme.Palette, item aiHistoryItem, idx int, canResume bool, now time.Time) {
	h := &w.ai.history
	title := item.Title
	if title == "" {
		title = locales.AiHistoryUntitled()
	}
	timeText := ""
	if !item.UpdatedAt.IsZero() {
		timeText = relTime(item.UpdatedAt, now)
	}
	disabled := !canResume

	row := ui.Row(c.Key("ai-hist-"+item.SessionID)).FillWidth().Height(theme.AIHistoryRowHeight).
		Padding(0, theme.Space4, 0, 0).Gap(theme.Space2).Radius(theme.RadiusS).AlignItems(ui.Center)
	hovered := row.Hovered()
	active := !disabled && ((h.kbNav && h.hi == idx) || (!h.kbNav && hovered))
	switch {
	case item.Current && !disabled && active:
		row.Background(p.Hover.Over(p.Select))
	case item.Current:
		row.Background(p.Select)
	case active:
		row.Background(p.Hover)
	}
	if disabled {
		row.Tooltip(locales.AiHistoryLoadUnsupported())
	}

	row.Children(func() {
		openBtn := ui.ButtonBase(c.Key("open")).Grow(1).MinWidth(0).Height(theme.AIHistoryRowHeight).
			Padding(0, theme.Space8).Gap(theme.Space6).Radius(theme.RadiusS).Justify(ui.Start).
			Role(ui.RoleMenuItem).Label(title).Selected(item.Current).Background(ui.Transparent).Disabled(disabled)
		if disabled {
			openBtn.Cursor(ui.CursorDefault).Description(locales.AiHistoryLoadUnsupported())
		} else {
			openBtn.Cursor(ui.CursorPointer).Tooltip(title)
		}
		if item.Current {
			openBtn.Role(ui.RoleMenuItemCheckBox).Checked(true)
		}

		iconColor := p.Text3
		titleColor := p.Text
		switch {
		case disabled && !item.Current:
			titleColor = p.Text3
		case item.Current:
			iconColor = p.AccentText
			titleColor = p.AccentText
		}

		openBtn.Children(func() {
			icon := icons.History
			if item.Current {
				icon = icons.Check
			}
			ui.Icon(c, icon).FontSize(theme.IconSmall).TextColor(iconColor).Shrink(0)
			ui.Text(c, title).FontSize(theme.FontUI).TextColor(titleColor).SingleLine().MinWidth(0).Grow(1)
			if timeText != "" {
				ui.Text(c, timeText).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().Shrink(0)
			}
		})
		if !disabled {
			openBtn.OnClick(func() {
				w.aiResumeSession(h.agent, item.SessionID, item.Title)
			})
		}

		if item.Removable && hovered {
			it := item
			IconButton{
				Icon:   icons.Delete,
				Label:  locales.AiHistoryRemove(),
				Size:   Compact,
				Danger: true,
			}.Build(c.Key("remove")).OnClick(func() {
				w.aiRemoveHistoryItem(it)
			})
		}
	})

	if item.Removable {
		it := item
		w.contextMenu(row, func() []menuEntry {
			return []menuEntry{{
				Icon:   icons.Delete,
				Label:  locales.AiHistoryRemove(),
				Danger: true,
				Do:     func() { w.aiRemoveHistoryItem(it) },
			}}
		})
	}
}

// finishAIHistoryPanel runs after contextMenuView so clicking inside a history
// row's context menu or on the history toggle trigger does not prematurely close
// the popover.
func (w *Workbench) finishAIHistoryPanel(c *ui.Context, hadContextMenu bool) {
	h := &w.ai.history
	if !h.open {
		return
	}
	if h.justOpened {
		h.justOpened = false
		return
	}
	menuPressed := hadContextMenu && c.Resolve(w.menu.panelHandle).PressedInside()
	triggerPressed := c.Resolve(h.triggerHandle).PressedInside()
	if !menuPressed && !triggerPressed && c.Resolve(h.panelHandle).PressedOutside() {
		w.aiCloseHistory()
	}
}
