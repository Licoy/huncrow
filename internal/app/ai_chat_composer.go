package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// aiComposer renders the full-access/status banners, permission approval card,
// single unified composer box (references strip, auto-growing multiline input,
// and bottom toolbar with mode/attach/model/thought/send controls), and the
// shared @ / completion overlay.
func (w *Workbench) aiComposer(c *ui.Context, p *theme.Palette, chat *aiChatSession, panelWidth float32) {
	var optModel aiOptionsModel
	if chat != nil && chat.transcript != nil {
		optModel = buildAIOptionsModel(chat.transcript.Options)
	}

	ui.Column(c.Key("ai-composer")).Shrink(0).AlignItems(ui.Stretch).
		Padding(theme.Space4, theme.Space10, theme.Space10, theme.Space10).Gap(theme.Space8).Children(func() {
		// Dismissible Danger banner when an unrestricted permission mode is active.
		if chat != nil && optModel.Mode != nil {
			modeVal := aiOptionCurrentValue(*optModel.Mode)
			modeName := aiOptionCurrentLabel(*optModel.Mode)
			if !isFullAccessAIMode(modeVal, modeName) {
				chat.fullAccessDismissed = false
			} else if !chat.fullAccessDismissed {
				aiBanner(c.Key("ai-full-bar"), p, p.Deleted, icons.Warning, locales.AiFullAccessBanner(modeName), nil, func() {
					chat.fullAccessDismissed = true
				})
			}
		}

		// Connection status / disconnect / open-error banners.
		w.aiStatusBanner(c, p, chat)

		// Active permission approval card right above the composer box.
		w.aiApprovalCard(c, p, chat)

		// Messages waiting for the running turn.
		w.aiQueueStrip(c, p, chat)

		// Unified rounded composer box.
		w.aiComposerBox(c, p, chat, optModel, composerFit(panelWidth))
	})
}

func (w *Workbench) aiComposerBox(c *ui.Context, p *theme.Palette, chat *aiChatSession, optModel aiOptionsModel, fit aiFit) {
	running := chat != nil && chat.status == aiChatRunning
	connecting := chat != nil && chat.status == aiChatConnecting
	ready := chat != nil && chat.status == aiChatReady
	interactive := ready || running
	canSend := interactive && (strings.TrimSpace(w.ai.draft) != "" || len(w.ai.refs) > 0)

	var commands []acp.Command
	if chat != nil && chat.transcript != nil {
		commands = chat.transcript.Commands
	}
	activeCmd, hasActiveCmd := activeAISlashCommand(w.ai.draft, commands)
	placeholder := locales.AiInputPlaceholder(w.aiActiveAgentName())

	box := ui.Column(c.Key("ai-input-box")).Bind(&w.ai.inputBoxHandle).AlignItems(ui.Stretch).
		Padding(theme.Space6).Gap(theme.Space4).Radius(theme.RadiusXL).Background(p.AIFill())
	edge := p.Line
	if box.FocusWithin() || w.ai.inputHandle.FocusWithin(c) {
		edge = p.Focus()
	}
	drag := box.FileDragOver() && w.ws != nil
	if drag {
		edge = p.Accent
	}
	if paths := box.DroppedFiles(); len(paths) > 0 {
		w.aiAttachLocalPaths(paths)
	}

	var selStart, selEnd int
	box.Border(theme.Hairline, edge).Children(func() {
		if drag {
			ui.Text(c.Key("ai-drop-hint"), locales.AiDropFiles()).FontSize(theme.FontSmall).
				TextColor(p.AccentText).Padding(theme.Space2, theme.Space6, 0, theme.Space6)
		}

		ctxStatus, hasCtx := w.aiComposerContext()
		if hasCtx || len(w.ai.refs) > 0 {
			root := w.aiRootPath()
			items := make([]aiAttachItem, 0, len(w.ai.refs)+1)
			if hasCtx {
				items = append(items, w.aiComposerContextItem(ctxStatus, root))
			}
			for i, ref := range w.ai.refs {
				idx := i
				it := aiAttachItemForRef(ref, root)
				it.Key = "ref-" + strconv.Itoa(idx)
				it.Action = &aiAttachAction{
					Icon:  icons.Close,
					Label: locales.AiRemoveRef(it.Name),
					OnClick: func() {
						if idx >= 0 && idx < len(w.ai.refs) {
							w.ai.refs = append(w.ai.refs[:idx], w.ai.refs[idx+1:]...)
						}
					},
				}
				items = append(items, it)
			}
			ui.Column(c.Key("ai-refs-strip")).FillWidth().Padding(theme.Space2, theme.Space2, 0, theme.Space2).Children(func() {
				w.aiAttachStrip(c, p, items, nil)
			})
		}

		if hasActiveCmd && activeCmd.InputHint != "" {
			cmdLabel := "/" + strings.TrimPrefix(strings.TrimSpace(activeCmd.Name), "/")
			ui.Row(c.Key("ai-cmd-hint")).Gap(theme.Space6).AlignItems(ui.Center).
				Padding(0, theme.Space6, theme.Space2, theme.Space6).
				BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
				ui.Text(c, cmdLabel).Font(theme.CodeFont).FontSize(theme.FontCaption).
					TextColor(p.AccentText).SingleLine().Shrink(0)
				ui.Text(c, activeCmd.InputHint).FontSize(theme.FontCaption).
					TextColor(p.Text3).SingleLine().MinWidth(0).Grow(1).Tooltip(activeCmd.InputHint)
			})
		}

		in := ui.TextAreaBase(c.Key("ai-input"), &w.ai.draft).Bind(&w.ai.inputHandle).
			FillWidth().MinWidth(0).Lines(theme.AIInputMinLines, theme.AIInputMaxLines).
			Padding(theme.Space4, theme.ScrollbarGutter, theme.Space2, theme.Space6).
			FontSize(theme.FontBody).TextColor(p.Text).
			Placeholder(placeholder).PlaceholderColor(p.Text3).Label(locales.AiInputLabel())
		in.OnTextKey(w.aiInputTextKey).OnPaste(w.aiPaste)
		if edit := w.ai.comp.pendingEdit; edit != nil {
			w.ai.comp.pendingEdit = nil
			in.ReplaceText(edit.startRune, edit.endRune, edit.replacement)
		}
		if w.ai.insertNewline {
			w.ai.insertNewline = false
			start, end := in.TextSelection()
			in.ReplaceText(start, end, "\n")
		}
		selStart, selEnd = in.TextSelection()
		for _, k := range w.keyIdx.aiInput {
			kp := k
			w.ai.inputHandle.OnShortcut(c, kp.mods, kp.key, func() { w.pressAIInput(kp.km) })
		}
		if w.ai.focusInput {
			w.ai.focusInput = false
			w.ai.inputHandle.Focus(c)
		}

		// Unified bottom toolbar inside the composer box.
		ui.Row(c.Key("ai-tools")).FillWidth().Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
			if optModel.Mode != nil {
				w.aiModeChip(c, p, *optModel.Mode, interactive, fit)
			}
			IconButton{
				Icon:     icons.Attach,
				Label:    locales.AiAttach(),
				Size:     Small,
				Disabled: w.ws == nil,
			}.Build(c.Key("ai-attach-btn")).OnClick(w.aiPickAttachFiles)

			if len(optModel.More) > 0 {
				moreOpts := optModel.More
				moreBtn := IconButton{
					Icon:     icons.Options,
					Label:    locales.AiOptionMore(),
					Size:     Small,
					Disabled: !interactive,
				}.Build(c.Key("ai-opt-more"))
				w.popupMenu(c, p, moreBtn, popupMenuOptions{
					ID:           "ai-opt-more-menu",
					At:           ui.AnchorTopStart,
					Self:         ui.AnchorBottomStart,
					MarginBottom: theme.Space4,
					MaxHeight:    theme.AIOptionMenuMaxHeight,
				}, func() []menuEntry {
					return w.aiMoreOptionEntries(moreOpts)
				})
			}

			ui.Spacer(c).Shrink(1)

			agentID := ""
			if chat != nil {
				agentID = chat.agent.ID
			}
			if chat.isProvider() {
				w.aiModelChip(c, p, agentID, acp.ConfigOption{CurrentValue: chat.agent.Provider.Model}, interactive, fit)
			} else if optModel.Model != nil {
				w.aiModelChip(c, p, agentID, *optModel.Model, interactive, fit)
			}
			if optModel.ThoughtLevel != nil {
				w.aiThoughtChip(c, p, *optModel.ThoughtLevel, interactive, fit)
			}

			if running || connecting {
				IconButton{
					Icon:   icons.Stop,
					Label:  locales.AiStopButton(),
					Keys:   w.shortcut("ai.cancel"),
					Danger: true,
					Round:  true,
				}.Build(c.Key("ai-stop")).OnClick(w.aiCancel)
			}
			if !connecting && (!running || canSend) {
				label := locales.AiSendButton()
				if running {
					label = locales.AiQueueAdd()
				}
				IconButton{
					Icon:     icons.Send,
					Label:    label,
					Keys:     w.shortcut("ai.send"),
					Primary:  true,
					Round:    true,
					Disabled: !canSend,
				}.Build(c.Key("ai-send")).OnClick(func() {
					w.aiSend(w.ai.draft)
				})
			}
		})
	})

	w.syncAICompletion(w.ai.inputHandle.FocusWithin(c), w.ai.draft, selStart, selEnd, chat)
	w.aiCompletionOverlay(c, p, box)
}

func (w *Workbench) aiModeChip(c *ui.Context, p *theme.Palette, opt acp.ConfigOption, enabled bool, fit aiFit) {
	const menuID = "ai-opt-mode"
	curVal := aiOptionCurrentValue(opt)
	curLabel := aiOptionCurrentLabel(opt)
	if curLabel == "" {
		curLabel = locales.AiOptionMode()
	}
	full := isFullAccessAIMode(curVal, curLabel)
	ic := icons.Shield
	tint := p.AccentText
	if full {
		ic = icons.ShieldAlert
		tint = p.Deleted
	}
	ch := aiChip{
		Icon:     ic,
		Label:    curLabel,
		Tip:      locales.AiOptionMode(),
		Tint:     tint,
		Open:     !w.menu.ctx && w.menu.id == menuID,
		Disabled: !enabled,
	}.fit(fit, aiChipMode)
	el := ch.build(c, p, menuID)
	w.popupMenu(c, p, el, popupMenuOptions{
		ID:           menuID,
		At:           ui.AnchorTopStart,
		Self:         ui.AnchorBottomStart,
		MarginBottom: theme.Space4,
		MaxHeight:    theme.AIOptionMenuMaxHeight,
	}, func() []menuEntry {
		return w.aiModeMenuEntries(p, opt)
	})
}

func (w *Workbench) aiModelChip(c *ui.Context, p *theme.Palette, agentID string, opt acp.ConfigOption, enabled bool, fit aiFit) {
	const menuID = "ai-opt-model"
	curVal := aiOptionCurrentValue(opt)
	curLabel := aiOptionCurrentLabel(opt)
	if curLabel == "" {
		curLabel = locales.AiOptionModel()
	}
	ch := aiChip{
		Icon:     icons.Model,
		Brand:    aiModelBrand(agentID, curVal, curLabel),
		Label:    curLabel,
		Tip:      locales.AiOptionModel(),
		Open:     !w.menu.ctx && w.menu.id == menuID,
		Disabled: !enabled,
	}.fit(fit, aiChipModel)
	el := ch.build(c, p, menuID)
	dark := p.Dark
	w.popupMenu(c, p, el, popupMenuOptions{
		ID:           menuID,
		At:           ui.AnchorTopEnd,
		Self:         ui.AnchorBottomEnd,
		MarginBottom: theme.Space4,
		MaxHeight:    theme.AIOptionMenuMaxHeight,
	}, func() []menuEntry {
		return w.aiModelMenuEntries(agentID, dark, opt)
	})
}

func (w *Workbench) aiThoughtChip(c *ui.Context, p *theme.Palette, opt acp.ConfigOption, enabled bool, fit aiFit) {
	const menuID = "ai-opt-thought"
	curVal := aiOptionCurrentValue(opt)
	curLabel := aiOptionCurrentLabel(opt)
	if curLabel == "" {
		curLabel = locales.AiOptionThoughtLevel()
	}
	bars, known := aiThoughtLevelBars(curVal)
	ch := aiChip{
		Icon:     icons.Thinking,
		Label:    curLabel,
		Tip:      locales.AiOptionThoughtLevel(),
		Open:     !w.menu.ctx && w.menu.id == menuID,
		Disabled: !enabled,
	}
	if known {
		ch.Meter = true
		ch.Level = bars
		if bars > 0 {
			ch.Tint = p.AccentText
		}
	}
	ch = ch.fit(fit, aiChipThought)
	el := ch.build(c, p, menuID)
	w.popupMenu(c, p, el, popupMenuOptions{
		ID:           menuID,
		At:           ui.AnchorTopEnd,
		Self:         ui.AnchorBottomEnd,
		MarginBottom: theme.Space4,
		MaxHeight:    theme.AIOptionMenuMaxHeight,
	}, func() []menuEntry {
		return w.aiOptionMenuEntries(opt)
	})
}

func (w *Workbench) aiModeMenuEntries(p *theme.Palette, opt acp.ConfigOption) []menuEntry {
	rows := flattenAIOptionRows(opt)
	entries := make([]menuEntry, 0, len(rows))
	optionID := opt.ID
	for i, row := range rows {
		if row.IsHeader {
			entries = append(entries, menuEntry{
				Key:    "hdr-" + strconv.Itoa(i),
				Header: true,
				Label:  row.Header,
			})
			continue
		}
		ch := row.Choice
		val := ch.Value
		full := isFullAccessAIMode(val, ch.Name)
		ic := icons.Shield
		tint := p.AccentText
		if full {
			ic = icons.ShieldAlert
			tint = p.Deleted
		}
		entries = append(entries, menuEntry{
			Key:      "opt-" + strconv.Itoa(i) + "-" + val,
			Icon:     ic,
			Tint:     tint,
			Label:    ch.Name,
			Subtitle: ch.Description,
			Tooltip:  ch.Description,
			Checked:  ch.Selected,
			Selected: ch.Selected,
			Danger:   full,
			Do:       func() { w.aiSetOption(optionID, val) },
		})
	}
	return entries
}

func (w *Workbench) aiModelMenuEntries(agentID string, dark bool, opt acp.ConfigOption) []menuEntry {
	if chat := w.ai.chat; chat.isProvider() && chat.agent.ID == agentID {
		return w.aiProviderChatModelEntries(chat, dark)
	}
	rows := flattenAIOptionRows(opt)
	entries := make([]menuEntry, 0, len(rows))
	optionID := opt.ID
	for i, row := range rows {
		if row.IsHeader {
			entries = append(entries, menuEntry{
				Key:    "hdr-" + strconv.Itoa(i),
				Header: true,
				Label:  row.Header,
			})
			continue
		}
		ch := row.Choice
		val := ch.Value
		e := menuEntry{
			Key:      "opt-" + strconv.Itoa(i) + "-" + val,
			Label:    ch.Name,
			Subtitle: ch.Description,
			Tooltip:  ch.Description,
			Checked:  ch.Selected,
			Selected: ch.Selected,
			Do:       func() { w.aiSetOption(optionID, val) },
		}
		if brand := aiModelBrand(agentID, val, ch.Name); brand != nil {
			e.Image = brand.For(dark)
		} else {
			e.Icon = icons.Model
		}
		entries = append(entries, e)
	}
	return entries
}

func (w *Workbench) aiOptionMenuEntries(opt acp.ConfigOption) []menuEntry {
	rows := flattenAIOptionRows(opt)
	entries := make([]menuEntry, 0, len(rows))
	optionID := opt.ID
	for i, row := range rows {
		if row.IsHeader {
			entries = append(entries, menuEntry{
				Key:    "hdr-" + strconv.Itoa(i),
				Header: true,
				Label:  row.Header,
			})
			continue
		}
		ch := row.Choice
		val := ch.Value
		entries = append(entries, menuEntry{
			Key:      "opt-" + strconv.Itoa(i) + "-" + val,
			Label:    ch.Name,
			Subtitle: ch.Description,
			Tooltip:  ch.Description,
			Checked:  ch.Selected,
			Selected: ch.Selected,
			Do:       func() { w.aiSetOption(optionID, val) },
		})
	}
	return entries
}

func (w *Workbench) aiMoreOptionEntries(opts []acp.ConfigOption) []menuEntry {
	entries := make([]menuEntry, 0, len(opts))
	for _, opt := range opts {
		label := opt.Name
		if label == "" {
			label = opt.ID
		}
		entries = append(entries, menuEntry{
			Key:     "more-" + opt.ID,
			Label:   label,
			Note:    aiOptionCurrentLabel(opt),
			Tooltip: opt.Description,
			Sub:     w.aiOptionMenuEntries(opt),
		})
	}
	return entries
}
