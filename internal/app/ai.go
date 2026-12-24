package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	aiPanelSideRight = "right"
	aiPanelSideLeft  = "left"
)

func (w *Workbench) toggleAI() {
	w.aiOpen = !w.aiOpen
	if w.aiOpen {
		w.ensureAIAgentsDetected()
	} else {
		w.aiCloseHistory()
		w.aiCloseCompletion()
	}
}

func (w *Workbench) aiPanelSide() string {
	if w.set.AIPanelSide == aiPanelSideLeft {
		return aiPanelSideLeft
	}
	return aiPanelSideRight
}

func (w *Workbench) toggleAIPanelSide() {
	if w.aiPanelSide() == aiPanelSideLeft {
		w.set.AIPanelSide = aiPanelSideRight
	} else {
		w.set.AIPanelSide = aiPanelSideLeft
	}
	w.commitSettings()
}

func (w *Workbench) openAISettings() {
	w.openSettingsPage()
	w.page.cat, w.page.filter = catAI, ""
}

func (w *Workbench) leftPanelMaxWidth(winW float32) float32 {
	maxW := theme.LeftPanelMax
	if winW > 0 {
		avail := winW - w.railMetrics().Width - theme.AIPanelEditorMin
		maxW = max(theme.LeftPanelMin, min(theme.LeftPanelMax, avail))
	}
	return maxW
}

func (w *Workbench) leftSplitter(winW float32) Splitter {
	return Splitter{
		Value: &w.leftWidth,
		Min:   theme.LeftPanelMin,
		Max:   w.leftPanelMaxWidth(winW),
		Reset: theme.LeftPanelWidth,
		Label: locales.ResizeLeftPanel(),
	}
}

func (w *Workbench) leftSplitSizeFor(winW float32) float32 {
	return max(theme.LeftPanelMin, min(w.leftWidth, w.leftPanelMaxWidth(winW)))
}

func (w *Workbench) aiPanelMaxWidth(winW float32) float32 {
	maxW := theme.AIPanelMax
	if winW > 0 {
		used := w.railMetrics().Width
		if w.leftOpen {
			used += w.leftSplitSizeFor(winW)
		}
		if w.structureVisible() && !(w.bottomOpen && w.bottomMax) {
			used += max(theme.StructurePanelMin, min(w.structureWidth, theme.StructurePanelMax))
		}
		maxW = max(theme.AIPanelMin, min(theme.AIPanelMax, winW-used-theme.AIPanelEditorMin))
	}
	return maxW
}

func (w *Workbench) aiSplitter(winW float32, reverse bool) Splitter {
	return Splitter{
		Value:   &w.aiWidth,
		Min:     theme.AIPanelMin,
		Max:     w.aiPanelMaxWidth(winW),
		Reset:   theme.AIPanelWidth,
		Reverse: reverse,
		Label:   locales.ResizeAIPanel(),
	}
}

func (w *Workbench) aiPanel(c *ui.Context, p *theme.Palette, width float32) {
	w.ensureAIAgentsDetected()
	ui.Column(c.Key("ai-panel")).Width(width).Shrink(0).MinHeight(0).AlignItems(ui.Stretch).
		Background(p.CanvasFill()).Role(ui.RoleComplementary).Label(locales.ViewAI()).Children(func() {
		ui.Row(c).Height(theme.DockHeadHeight).Shrink(0).Padding(0, theme.Space8, 0, theme.Space8).Gap(theme.Space4).
			BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
			w.aiAgentDropdown(c, p)
			ui.Spacer(c)
			if w.ai.chat != nil && w.ai.chat.transcript != nil && w.ai.chat.transcript.Usage != nil {
				if usageText := formatAIUsageShort(w.ai.chat.transcript.Usage); usageText != "" {
					tip := formatAIUsageTooltip(w.ai.chat.transcript.Usage)
					usage := ui.Text(c.Key("ai-usage"), usageText).Font(theme.CodeFont).FontSize(theme.FontCaption).
						TextColor(p.Text3).SingleLine().Shrink(0).Padding(0, theme.Space4, 0, 0)
					attachTooltip(c, p, usage, tip, TooltipAuto)
				}
			}
			ui.Row(c).Shrink(0).Children(func() {
				IconButton{
					Icon:     icons.NewChat,
					Label:    locales.AiNewChat(),
					Keys:     w.shortcut("ai.newChat"),
					Disabled: !w.aiCanStartNewChat(),
				}.Build(c.Key("ai-new-chat")).OnClick(w.aiNewChat)
				if n := len(w.ai.background); n > 0 || !w.ai.chat.isProvider() {
					history := IconButton{
						Icon:     icons.History,
						Label:    locales.AiHistory(),
						Keys:     w.shortcut("ai.history"),
						On:       w.ai.history.open,
						Disabled: !w.aiCanOpenHistory(),
					}
					if n > 0 {
						history.Badge = badgeCount(n)
						history.Description = locales.AiBackgroundCount(n)
					}
					histBtn := history.Build(c.Key("ai-history")).Bind(&w.ai.history.triggerHandle)
					histBtn.OnClick(w.aiToggleHistory)
					w.aiHistoryPopover(c, p, histBtn)
				}
				moreBtn := IconButton{Icon: icons.More, Label: locales.ActionMore()}.Build(c.Key("ai-more"))
				w.popupMenu(c, p, moreBtn, popupMenuOptions{
					ID:        "ai-more",
					At:        ui.AnchorBottomEnd,
					Self:      ui.AnchorTopEnd,
					MarginTop: theme.Space4,
				}, w.aiMenuEntries)
				IconButton{
					Icon:  icons.Close,
					Label: locales.ActionCloseAI(),
					Keys:  w.shortcut("view.ai"),
				}.Build(c.Key("ai-close")).OnClick(func() {
					w.aiOpen = false
					w.aiCloseHistory()
					w.aiCloseCompletion()
				})
			})
		})
		w.aiChatBody(c, p, width)
	})
}

func (w *Workbench) aiDisabledState(c *ui.Context, p *theme.Palette) {
	ui.Column(c.Key("ai-disabled-state")).Grow(1).MinHeight(0).Center().Gap(theme.Space6).Padding(theme.Space24).Children(func() {
		ui.Icon(c, icons.AI).FontSize(theme.EmptyIconSize).TextColor(p.Text3).Margin(0, 0, theme.Space4, 0)
		ui.Text(c, locales.AiDisabledTitle()).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).
			TextColor(p.Text2).TextAlign(ui.Center)
		ui.Text(c, locales.AiDisabledHint()).FontSize(theme.FontSmall).TextColor(p.Text3).TextAlign(ui.Center)
		textButton(c.Key("ai-open-settings"), p, locales.AiGoToSettings(), buttonPrimary).
			Margin(theme.Space8, 0, 0, 0).OnClick(w.openAISettings)
	})
}

func (w *Workbench) aiMenuEntries() []menuEntry {
	moveLabel := locales.ActionAIMoveToLeft()
	moveIcon := icons.ArrowLeft
	if w.aiPanelSide() == aiPanelSideLeft {
		moveLabel = locales.ActionAIMoveToRight()
		moveIcon = icons.ArrowRight
	}
	return []menuEntry{
		{
			Icon:     icons.NewChat,
			Label:    locales.AiNewChat(),
			Shortcut: w.shortcut("ai.newChat").Text,
			Disabled: !w.aiCanStartNewChat(),
			Do:       w.aiNewChat,
		},
		{Sep: true},
		{
			Icon:  moveIcon,
			Label: moveLabel,
			Do:    w.toggleAIPanelSide,
		},
		{Sep: true},
		{
			Icon:  icons.Settings,
			Label: locales.ActionOpenAISettings(),
			Do:    w.openAISettings,
		},
	}
}
