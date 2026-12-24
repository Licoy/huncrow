package app

import (
	"math"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/aibrands"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// aiCanStartNewChat reports whether the "New Chat" action is currently enabled.
func (w *Workbench) aiCanStartNewChat() bool {
	if !w.aiCanConnect() {
		return false
	}
	return len(aiReadyAgents(w.aiChatAgents())) > 0
}

// aiActiveAgentID returns the ID of the active or preferred agent, or "" if none.
func (w *Workbench) aiActiveAgentID() string {
	if w.ai.chat != nil && w.ai.chat.agent.ID != "" {
		return w.ai.chat.agent.ID
	}
	if a, ok := aiPickAgent(w.aiChatAgents(), w.ai.selectedAgentID, w.set.AIDefaultAgent); ok && a.ID != "" {
		return a.ID
	}
	return ""
}

// aiActiveAgentName returns the display name of the active or preferred agent.
func (w *Workbench) aiActiveAgentName() string {
	if w.ai.chat != nil && w.ai.chat.agent.Name != "" {
		return w.ai.chat.agent.Name
	}
	if a, ok := aiPickAgent(w.aiChatAgents(), w.ai.selectedAgentID, w.set.AIDefaultAgent); ok && a.Name != "" {
		return a.Name
	}
	return locales.ViewAI()
}

// aiAgentDropdown renders the header agent selector trigger and popup menu.
func (w *Workbench) aiAgentDropdown(c *ui.Context, p *theme.Palette) {
	label := w.aiActiveAgentName()
	agentID := w.aiActiveAgentID()
	trigger := ui.ButtonBase(c.Key("ai-agent-trigger")).Height(theme.SwitcherHeight).
		Padding(0, theme.Space6, 0, theme.Space8).Gap(theme.Space6).Radius(theme.RadiusS).
		MaxWidth(theme.AIAgentTriggerMaxWidth).MinWidth(0).Shrink(1).Justify(ui.Start).
		Cursor(ui.CursorPointer).Role(ui.RolePopUpButton).Label(locales.AiSelectAgent()).Tooltip(label)
	if trigger.Hovered() || trigger.Pressed() || (!w.menu.ctx && w.menu.id == "ai-agent-menu") {
		trigger.Background(p.Hover)
	}
	trigger.Children(func() {
		if brand := aibrands.Agent(agentID); brand != nil {
			aiBrandImage(c, p, brand, theme.SwitcherIcon)
		} else {
			ui.Icon(c, icons.AI).FontSize(theme.IconSize).TextColor(p.Text2).Shrink(0)
		}
		ui.Text(c, label).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).
			TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1)
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
	})
	dark := p.Dark
	w.popupMenu(c, p, trigger, popupMenuOptions{
		ID:        "ai-agent-menu",
		At:        ui.AnchorBottomStart,
		Self:      ui.AnchorTopStart,
		MarginTop: theme.Space4,
		MaxHeight: theme.AIOptionMenuMaxHeight,
	}, func() []menuEntry {
		return w.aiChatAgentMenuEntries(dark)
	})
}

func (w *Workbench) aiChatAgentMenuEntries(dark bool) []menuEntry {
	currentID := w.aiActiveAgentID()
	var entries []menuEntry
	for _, a := range w.aiChatAgents() {
		if a.Status != agents.Ready && a.ProviderID == "" {
			continue
		}
		entries = append(entries, w.aiChatAgentEntry(a, currentID == a.ID, dark))
	}
	if len(entries) == 0 {
		entries = append(entries, menuEntry{Label: locales.AiNoReadyAgents(), Disabled: true})
	} else if w.ai.chat != nil && len(entries) > 1 && w.aiProviderChatAvailable() && len(w.set.AIProviders) > 0 {
		entries = append([]menuEntry{{Label: locales.AiChatSwitchHint(), Header: true}}, entries...)
	}
	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{
			Icon:  icons.Settings,
			Label: locales.AiManageAgents(),
			Do:    w.openAISettings,
		},
	)
	return entries
}

// aiChatBody renders the main body of the AI panel beneath its header.
func (w *Workbench) aiChatBody(c *ui.Context, p *theme.Palette, width float32) {
	if !w.set.AIEnabled {
		w.aiDisabledState(c, p)
		return
	}
	if w.ws == nil {
		w.aiNoticeState(c, p, icons.FolderOpen, locales.AiNoFolderTitle(), locales.AiNoFolderHint(), func() {
			textButton(c.Key("ai-open-folder"), p, locales.ActionOpenFolder(), buttonPrimary).
				OnClick(w.chooseFolder)
		})
		return
	}
	if w.trust.ctx == nil {
		w.aiNoticeState(c, p, icons.ShieldAlert, locales.AiUntrustedTitle(), locales.AiUntrustedHint(), func() {
			textButton(c.Key("ai-manage-trust"), p, locales.AiManageTrust(), buttonPrimary).
				OnClick(w.manageWorkspaceTrust)
		})
		return
	}
	if w.ws.IsRemote() && w.remoteAuthority() != "" {
		w.aiRemoteNoticeBar(c, p, w.remoteAuthority())
	}
	w.aiBackgroundWaitingBar(c, p)

	allAgents := w.aiChatAgents()
	if w.aiChatAgentsLoading() {
		ui.Column(c).Grow(1).MinHeight(0).Center().Gap(theme.Space8).Padding(theme.Space24).Children(func() {
			ui.Spinner(c).Size(theme.EmptyIconSize, theme.EmptyIconSize).TextColor(p.AccentText).
				Label(locales.AiDetectingAgents())
			ui.Text(c, locales.AiDetectingAgents()).FontSize(theme.FontSmall).TextColor(p.Text2)
		})
		return
	}

	ready := aiReadyAgents(allAgents)
	if len(ready) == 0 && w.ai.chat == nil {
		hint := locales.AiNoAgentHint()
		if w.ws.IsRemote() || w.ws.IsMultiRoot() {
			hint = locales.AiChatACPOnlyHint()
		} else if len(w.set.AIProviders) > 0 {
			hint = locales.AiChatProviderModelRequired()
		}
		w.aiNoticeState(c, p, icons.AI, locales.AiNoAgentTitle(), hint, func() {
			textButton(c.Key("ai-no-agent-settings"), p, locales.ActionOpenAISettings(), buttonPrimary).
				OnClick(w.openAISettings)
		})
		return
	}

	// Auto-connect on first display of the chat body when no conversation exists.
	if w.ai.chat == nil {
		w.aiMaybeAutoConnect()
	}
	chat := w.ai.chat
	if chat == nil {
		w.aiNoticeState(c, p, icons.AI, locales.AiNoAgentTitle(), locales.AiNoAgentHint(), func() {
			textButton(c.Key("ai-fallback-settings"), p, locales.ActionOpenAISettings(), buttonNormal).
				OnClick(w.openAISettings)
		})
		return
	}

	// Auth required view replaces the chat transcript until login succeeds.
	if chat.status == aiChatAuthRequired && chat.authErr != nil {
		w.aiAuthCard(c, p, chat)
		return
	}

	// Plan section above the conversation stream when the agent reports a plan.
	if chat.transcript != nil && len(chat.transcript.Plan) > 0 {
		w.aiPlanSection(c, p, chat)
	}

	// Scrollable conversation timeline occupying remaining height.
	w.aiMessagesArea(c, p, chat, width)

	// Bottom stack: full-access/status banners, permission approval card, and composer.
	w.aiComposer(c, p, chat, width)
}

func (w *Workbench) aiRemoteNoticeBar(c *ui.Context, p *theme.Palette, host string) {
	notice := locales.AiRemoteACPNotice(host)
	ui.Row(c.Key("ai-remote-notice")).Shrink(0).AlignItems(ui.Center).
		Padding(theme.Space5, theme.Space10).Gap(theme.Space6).
		Background(p.InsetChrome()).BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).
		Tooltip(notice).Children(func() {
		ui.Icon(c, icons.RemoteSSH).FontSize(theme.IconSmall).TextColor(p.AccentText).Shrink(0)
		ui.Text(c, notice).FontSize(theme.FontCaption).TextColor(p.Text2).SingleLine().MinWidth(0).Shrink(1)
	})
}

func (w *Workbench) aiNoticeState(c *ui.Context, p *theme.Palette, icon *ui.SVG, title, hint string, actions func()) {
	ui.Column(c).Grow(1).MinHeight(0).Center().Gap(theme.Space6).Padding(theme.Space24).Children(func() {
		ui.Icon(c, icon).FontSize(theme.EmptyIconSize).TextColor(p.Text3).Margin(0, 0, theme.Space4, 0)
		ui.Text(c, title).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).TextColor(p.Text2).TextAlign(ui.Center)
		ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(p.Text3).TextAlign(ui.Center).MaxWidth(theme.AICardMaxWidth)
		if actions != nil {
			ui.Row(c).Gap(theme.Space8).Margin(theme.Space8, 0, 0, 0).Children(actions)
		}
	})
}

// aiAuthCard displays agent-offered sign-in methods when Open returns AuthRequiredError.
func (w *Workbench) aiAuthCard(c *ui.Context, p *theme.Palette, chat *aiChatSession) {
	authErr := chat.authErr
	ui.Scroll(c.Key("ai-auth-scroll")).Grow(1).MinHeight(0).Padding(0, theme.ScrollbarGutter, 0, 0).Children(func() {
		ui.Column(c).WidthPercent(100).AlignItems(ui.Center).Padding(theme.Space20, theme.Space14).Children(func() {
			ui.Column(c).WidthPercent(100).MaxWidth(theme.AICardMaxWidth).Padding(theme.Space14).Gap(theme.Space10).
				Radius(theme.RadiusL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).Children(func() {
				ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.KindKeyword).FontSize(theme.IconSize).TextColor(p.AccentText).Shrink(0)
					ui.Text(c, locales.AiAuthRequiredTitle(chat.agent.Name)).
						FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).TextColor(p.Text).MinWidth(0).Shrink(1)
				})
				ui.Text(c, locales.AiAuthRequiredHint()).FontSize(theme.FontSmall).TextColor(p.Text2)

				for i, method := range authErr.Methods {
					m := method
					ui.Column(c.Key("ai-auth-method-"+strconv.Itoa(i))).Gap(theme.Space4).
						Padding(theme.Space8).Radius(theme.RadiusM).Background(p.Base).
						Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).Children(func() {
						if m.Name != "" {
							ui.Text(c, m.Name).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).TextColor(p.Text)
						}
						if m.Description != "" {
							ui.Text(c, m.Description).FontSize(theme.FontCaption).TextColor(p.Text2)
						}
						ui.Row(c).Gap(theme.Space6).Margin(theme.Space4, 0, 0, 0).Children(func() {
							if m.Type == "terminal" {
								_, canRun := agents.TerminalLogin(chat.agent, m)
								btn := textButton(c.Key("ai-auth-term-"+strconv.Itoa(i)), p, locales.AiAuthInTerminal(), buttonPrimary)
								setButtonDisabled(btn, !canRun || chat.authBusy).OnClick(func() {
									w.aiLaunchTerminalLogin(m)
								})
							} else {
								label := locales.AiAuthSignIn()
								if m.Name != "" {
									label = m.Name
								}
								if chat.authBusy {
									label = locales.AiAuthAuthenticating()
								}
								btn := textButton(c.Key("ai-auth-agent-"+strconv.Itoa(i)), p, label, buttonPrimary)
								setButtonDisabled(btn, chat.authBusy).OnClick(func() {
									w.aiAuthenticate(m.ID)
								})
							}
						})
					})
				}

				if chat.authNotice != "" {
					ui.Text(c, chat.authNotice).FontSize(theme.FontCaption).TextColor(p.Text2)
				}
				if chat.authErrMsg != "" {
					ui.Box(c).Padding(theme.Space6, theme.Space8).Radius(theme.RadiusS).Background(p.ErrSoft).Children(func() {
						ui.Text(c, chat.authErrMsg).FontSize(theme.FontCaption).TextColor(p.Deleted)
					})
				}

				ui.Row(c).Gap(theme.Space8).Justify(ui.End).Children(func() {
					if chat.authBusy {
						ui.Spinner(c).Size(theme.AISpinnerSize, theme.AISpinnerSize).TextColor(p.AccentText).
							Label(locales.AiAuthAuthenticating())
					}
					retryBtn := textButton(c.Key("ai-auth-retry"), p, locales.ActionRetry(), buttonNormal)
					setButtonDisabled(retryBtn, chat.authBusy).OnClick(w.aiRetryCurrent)
				})
			})
		})
	})
}

// aiPlanSection renders the collapsible plan summary above the message stream.
func (w *Workbench) aiPlanSection(c *ui.Context, p *theme.Palette, chat *aiChatSession) {
	plan := chat.transcript.Plan
	done := 0
	for _, item := range plan {
		if item.Status == "completed" {
			done++
		}
	}
	title := locales.AiPlanProgress(done, len(plan))

	ui.Column(c.Key("ai-plan")).Shrink(0).AlignItems(ui.Stretch).
		Background(p.InsetChrome()).BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
		head := ui.ButtonBase(c.Key("ai-plan-toggle")).Height(theme.GitGroupHeight).
			Padding(0, theme.Space10).Gap(theme.Space6).Justify(ui.Start).
			Cursor(ui.CursorPointer).Role(ui.RoleHeading).Label(title).Expanded(chat.planExpanded)
		if head.Hovered() || head.Pressed() {
			head.Background(p.Hover)
		}
		head.Children(func() {
			chev := icons.ChevronRight
			if chat.planExpanded {
				chev = icons.ChevronDown
			}
			ui.Icon(c, chev).FontSize(theme.TreeChevron).TextColor(p.Text3).Shrink(0)
			ui.Icon(c, icons.List).FontSize(theme.IconSmall).TextColor(p.Text2).Shrink(0)
			ui.Text(c, title).FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).
				TextColor(p.Text2).SingleLine().MinWidth(0).Shrink(1)
		})
		head.OnClick(func() { chat.planExpanded = !chat.planExpanded })

		if !chat.planExpanded {
			return
		}
		ui.Scroll(c.Key("ai-plan-scroll")).MaxHeight(theme.AIPlanListMaxHeight).
			Padding(0, theme.ScrollbarGutter, theme.Space6, theme.Space10).Children(func() {
			ui.Column(c).WidthPercent(100).Gap(theme.Space3).AlignItems(ui.Stretch).Children(func() {
				for i, item := range plan {
					ui.Row(c.Key("ai-plan-item-" + strconv.Itoa(i))).Gap(theme.Space6).AlignItems(ui.Start).Children(func() {
						ui.Row(c).Padding(theme.Space2, 0, 0, 0).Shrink(0).Children(func() {
							switch item.Status {
							case "completed":
								ui.Icon(c, icons.Check).FontSize(theme.IconSmall).TextColor(p.Added)
							case "in_progress":
								ui.Spinner(c).Size(theme.AISpinnerSize, theme.AISpinnerSize).TextColor(p.AccentText).
									Label(locales.AiToolRunning())
							default:
								ui.Icon(c, icons.Circle).FontSize(theme.IconSmall).TextColor(p.Text3)
							}
						})
						textColor := p.Text
						if item.Status == "completed" {
							textColor = p.Text3
						}
						ui.Text(c, item.Content).FontSize(theme.FontSmall).TextColor(textColor).MinWidth(0).Shrink(1)
					})
				}
			})
		})
	})
}

// aiMessagesArea renders the scrollable transcript list, empty chat placeholder,
// inline turn error banners, working spinner, auto-scroll tracking, and floating
// "Scroll to Bottom" button.
func (w *Workbench) aiMessagesArea(c *ui.Context, p *theme.Palette, chat *aiChatSession, width float32) {
	tr := chat.transcript
	hasEntries := tr != nil && len(tr.Entries) > 0
	running := tr != nil && tr.Running
	hasContent := hasEntries || running || len(chat.turnErrors) > 0

	// Track user upward scrolling vs. automatic follow-to-bottom.
	if hasContent && tr != nil && chat.updateAutoScroll(tr.Rev, tr.Running) {
		chat.scroll.Y = math.MaxFloat32
	}

	ui.Box(c.Key("ai-messages-wrap")).Grow(1).MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
		if !hasContent {
			w.aiEmptyChat(c, p, chat)
			return
		}
		ui.Scroll(c.Key("ai-messages-scroll-"+strconv.FormatUint(chat.mermaidScopeID(), 10))).TrackScroll(&chat.scroll).
			Fill().Padding(0, theme.Space2, 0, 0).Children(func() {
			ui.Column(c).WidthPercent(100).Padding(theme.Space12, theme.Space12, theme.Space14, theme.Space12).Gap(theme.Space12).
				AlignItems(ui.Stretch).Children(func() {
				renderErrorsAt := func(after int) {
					for ei, errItem := range chat.turnErrors {
						if errItem.afterIdx != after {
							continue
						}
						w.aiTurnErrorBanner(c, p, chat, ei, errItem)
					}
				}
				renderErrorsAt(0)
				if tr != nil {
					lastIdx := len(tr.Entries) - 1
					for i := range tr.Entries {
						w.aiTranscriptEntry(c, p, chat, i, &tr.Entries[i], width-theme.Space2-2*theme.Space12, i == lastIdx && tr.Running)
						renderErrorsAt(i + 1)
					}
					for ei, errItem := range chat.turnErrors {
						if errItem.afterIdx > len(tr.Entries) {
							w.aiTurnErrorBanner(c, p, chat, ei, errItem)
						}
					}
				}

				working, wait := chat.workingIndicator(c.Now())
				if wait > 0 {
					c.After(wait)
				}
				if working {
					ui.Row(c.Key("ai-working")).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c).Size(theme.AISpinnerSize, theme.AISpinnerSize).TextColor(p.Text3).
							Label(locales.AiWorking())
						ui.Text(c, locales.AiWorking()).FontSize(theme.FontSmall).TextColor(p.Text3)
					})
				}
			})
		})

		showJumpBottom := !chat.autoScroll && chat.scroll.MaxY > 0 && chat.scroll.Y < chat.scroll.MaxY-theme.AIScrollBottomMargin
		if showJumpBottom {
			btn := IconButton{
				Icon:   icons.ArrowDown,
				Label:  locales.AiScrollToBottom(),
				Framed: true,
			}.Build(c.Key("ai-scroll-bottom")).Absolute().
				Right(theme.AIScrollBottomOffset + theme.ScrollbarGutter).
				Bottom(theme.AIScrollBottomOffset)
			theme.ShadowPill.On(btn, p)
			btn.OnClick(func() {
				chat.autoScroll = true
				chat.wantScrollBottom = true
				chat.scroll.Y = math.MaxFloat32
			})
		}
	})
}

func (w *Workbench) aiTurnErrorBanner(c *ui.Context, p *theme.Palette, chat *aiChatSession, idx int, item aiTurnError) {
	errID := item.id
	var retry func()
	if chat.isRetryableTurnError(idx) {
		retry = func() {
			IconButton{
				Icon:     icons.Refresh,
				Label:    locales.ActionRetry(),
				Size:     Compact,
				Disabled: chat.status != aiChatReady,
			}.Build(c.Key("retry")).OnClick(func() {
				w.aiRetryTurnError(chat, errID)
			})
		}
	}
	aiBanner(c.Key("ai-turn-err-"+strconv.FormatUint(errID, 10)), p, p.Deleted, icons.Warning, item.message, retry, func() {
		chat.dismissTurnError(errID)
	})
}

func (w *Workbench) aiEmptyChat(c *ui.Context, p *theme.Palette, chat *aiChatSession) {
	w.ensureAIRecentLoaded(chat)
	name := chat.agent.Name
	if name == "" {
		name = locales.ViewAI()
	}
	hint := locales.AiEmptyChatHintPlain(name)
	if nl := w.shortcut("ai.newline"); !nl.IsZero() {
		hint = locales.AiEmptyChatHint(name, nl.Text)
	}
	if chat.isProvider() {
		hint = locales.AiChatProviderHint()
	}
	ui.Scroll(c.Key("ai-empty-scroll")).Fill().Padding(theme.Space24).Gap(theme.Space8).
		AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		brand := aibrands.Agent(chat.agent.ID)
		tile := ui.Box(c.Key("ai-empty-tile")).Size(theme.AIEmptyTileSize, theme.AIEmptyTileSize).
			Shrink(0).Radius(theme.RadiusXL).Center().Margin(0, 0, theme.Space4, 0)
		if brand != nil {
			tile.Background(p.AIFill()).Border(theme.Hairline, p.Line).Children(func() {
				aiBrandImage(c, p, brand, theme.AIEmptyIconSize)
			})
		} else {
			tile.Background(p.Accent.Alpha(theme.AIEmptyTileBgAlpha)).Children(func() {
				ui.Icon(c, icons.AI).FontSize(theme.AIEmptyIconSize).TextColor(p.AccentText)
			})
		}
		ui.Text(c, locales.AiEmptyChatTitle(name)).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).
			TextColor(p.Text).TextAlign(ui.Center).MaxWidth(theme.AICardMaxWidth)
		ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(p.Text2).TextAlign(ui.Center).MaxWidth(theme.AICardMaxWidth)
		if !chat.isProvider() {
			w.aiEmptyRecentChats(c, p, chat)
		}
	})
}

func (w *Workbench) aiEmptyRecentChats(c *ui.Context, p *theme.Palette, chat *aiChatSession) {
	r := &w.ai.recent
	if r.agentID != chat.agent.ID || len(r.items) == 0 {
		return
	}
	now := time.Now()
	canResume := r.canResume
	if chat.info.ID != "" {
		canResume = chat.info.Agent.AgentCapabilities.LoadSession
	}
	ui.Column(c.Key("ai-empty-recent")).WidthPercent(100).MaxWidth(theme.AIRecentChatsMaxWidth).
		Margin(theme.Space16, 0, 0, 0).Gap(theme.Space2).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c, locales.AiRecentChats()).FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).
			TextColor(p.Text3).Padding(0, theme.Space8, theme.Space4, theme.Space8)
		for _, item := range r.items {
			it := item
			title := it.Title
			if title == "" {
				title = locales.AiHistoryUntitled()
			}
			timeText := ""
			if !it.UpdatedAt.IsZero() {
				timeText = relTime(it.UpdatedAt, now)
			}
			row := ui.ButtonBase(c.Key("recent-"+it.SessionID)).FillWidth().Height(theme.AIRecentRowHeight).
				Padding(0, theme.Space8).Gap(theme.Space8).Radius(theme.RadiusS).Justify(ui.Start).
				AlignItems(ui.Center).Label(title).Disabled(!canResume)
			if canResume {
				row.Cursor(ui.CursorPointer).Tooltip(title)
				if row.Hovered() || row.Pressed() {
					row.Background(p.Hover)
				}
				row.OnClick(func() {
					w.aiResumeSession(chat.agent, it.SessionID, it.Title)
				})
			} else {
				row.Cursor(ui.CursorDefault).Tooltip(locales.AiHistoryLoadUnsupported())
			}
			titleColor := p.Text
			if !canResume {
				titleColor = p.Text3
			}
			row.Children(func() {
				ui.Icon(c, icons.History).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
				ui.Text(c, title).FontSize(theme.FontUI).TextColor(titleColor).SingleLine().MinWidth(0).Grow(1)
				if timeText != "" {
					ui.Text(c, timeText).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().Shrink(0)
				}
			})
		}
	})
}

// aiStatusBanner renders connecting / connection-error / disconnected banners
// above the composer.
func (w *Workbench) aiStatusBanner(c *ui.Context, p *theme.Palette, chat *aiChatSession) {
	switch chat.status {
	case aiChatConnecting:
		msg := locales.AiConnecting(chat.agent.Name)
		ui.Row(c.Key("ai-status-connecting")).FillWidth().Padding(theme.Space6, theme.Space10).Gap(theme.Space8).
			AlignItems(ui.Center).Radius(theme.RadiusM).Background(p.AIFill()).Border(theme.Hairline, p.Line).
			Role(ui.RoleStatus).Children(func() {
			ui.Spinner(c).Size(theme.AISpinnerSize, theme.AISpinnerSize).TextColor(p.AccentText).Label(msg)
			ui.Text(c, msg).FontSize(theme.FontSmall).TextColor(p.Text2).SingleLine().MinWidth(0).Shrink(1)
		})
	case aiChatError:
		aiBanner(c.Key("ai-status-error"), p, p.Deleted, icons.Error, chat.errMsg, func() {
			textButton(c.Key("ai-error-retry"), p, locales.ActionRetry(), buttonSmall).
				OnClick(w.aiRetryCurrent)
		}, nil)
	case aiChatDisconnected:
		btnLabel := locales.AiNewChat()
		if chat.info.Agent.AgentCapabilities.LoadSession && chat.info.SessionID != "" {
			btnLabel = locales.AiReconnect()
		}
		aiBanner(c.Key("ai-status-disconnected"), p, p.Warning, icons.Warning, locales.AiDisconnected(), func() {
			textButton(c.Key("ai-reconnect"), p, btnLabel, buttonSmall).
				OnClick(w.aiReconnect)
		}, nil)
	}
}
