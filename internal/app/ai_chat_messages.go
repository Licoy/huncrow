package app

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	mygomd "github.com/egoist/mygo/ui/markdown"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// aiMarkdownTheme returns a cached AI chat Markdown theme (normal or muted for
// thought blocks) whose syntax highlighting matches the active editor theme.
func (w *Workbench) aiMarkdownTheme(p *theme.Palette, muted bool) *mygomd.Theme {
	cf := w.codeFont()
	if w.ai.mdThemeNormal == nil || w.ai.mdThemeDark != p.Dark || w.ai.mdThemeFont != cf.Family ||
		w.ai.mdThemeVer != w.themes.version || w.ai.mdThemePal != *p {
		w.ai.mdThemeDark = p.Dark
		w.ai.mdThemeFont = cf.Family
		w.ai.mdThemeVer = w.themes.version
		w.ai.mdThemePal = *p
		w.ai.mdThemeNormal = theme.AIMarkdown(p, theme.FontBody, cf.Family, false)
		w.ai.mdThemeMuted = theme.AIMarkdown(p, theme.FontSmall, cf.Family, true)
	}
	if muted {
		return w.ai.mdThemeMuted
	}
	return w.ai.mdThemeNormal
}

var aiStreamReveal = mygomd.Reveal{Unit: mygomd.AtOnce}

// aiEntryMarkdownOpts returns cached markdown.Options for transcript entry idx,
// updating its cached payload only when entry.Rev or streaming state changes.
// Tables are fitted into width.
func (w *Workbench) aiEntryMarkdownOpts(p *theme.Palette, chat *aiChatSession, idx int, rev uint64, text string, width float32, streaming, muted bool) *mygomd.Options {
	if chat.mdCache == nil {
		chat.mdCache = make(map[int]*aiMarkdownEntryCache)
	}
	entry := chat.mdCache[idx]
	if entry == nil {
		entry = &aiMarkdownEntryCache{
			opts: &mygomd.Options{
				Reveal: &aiStreamReveal,
				OnLink: w.aiHandleMarkdownLink,
			},
		}
		chat.mdCache[idx] = entry
	}
	if entry.rev != rev || entry.streaming != streaming {
		entry.rev = rev
		entry.text = text
		entry.streaming = streaming
	}
	entry.opts.Theme = w.aiMarkdownTheme(p, muted)
	entry.opts.OnLink = w.aiHandleMarkdownLink
	entry.opts.Block = w.aiTableBlock(entry.opts.Theme, width)
	entry.opts.Code = w.mermaidCodeBlocks(p, "ai:"+strconv.FormatUint(chat.mermaidScopeID(), 10)+":"+strconv.Itoa(idx))
	return entry.opts
}

func (w *Workbench) aiTranscriptEntry(c *ui.Context, p *theme.Palette, chat *aiChatSession, idx int, entry *agents.Entry, width float32, streaming bool) {
	switch entry.Kind {
	case agents.EntryUser:
		w.aiUserMessage(c, p, idx, entry)
	case agents.EntryAgent:
		w.aiAgentMessage(c, p, chat, idx, entry, width, streaming)
	case agents.EntryThought:
		w.aiThoughtEntry(c, p, chat, idx, entry, streaming)
	case agents.EntryTool:
		if entry.Tool != nil {
			w.aiToolCard(c, p, chat, idx, entry.Tool, width)
		}
	}
}

// aiUserMessage renders a right-aligned, selectable accent-tinted rounded card
// with any attached references displayed as compact cards above the text.
func (w *Workbench) aiUserMessage(c *ui.Context, p *theme.Palette, idx int, entry *agents.Entry) {
	root := w.aiRootPath()
	var items []aiAttachItem
	for _, b := range entry.Blocks {
		if it, ok := aiAttachItemForBlock(b, root); ok {
			items = append(items, it)
		}
	}
	for _, ref := range entry.Context {
		if it, ok := aiAttachItemForContextRef(ref, root); ok {
			items = append(items, it)
		}
	}
	if len(items) == 0 && entry.Text == "" {
		return
	}
	ui.Row(c.Key("ai-user-" + strconv.Itoa(idx))).FillWidth().Justify(ui.End).MinWidth(0).Children(func() {
		ui.Column(c).Shrink(1).MinWidth(0).Margin(0, 0, 0, theme.AIUserBubbleMarginStart).
			Padding(theme.Space7, theme.Space12).Gap(theme.Space6).
			Radius(theme.RadiusXL).Background(p.AIMessageBg()).Selectable().Children(func() {
			if len(items) > 0 {
				w.aiAttachStrip(c, p, items, w.aiHandleMarkdownLink)
			}
			if entry.Text != "" {
				ui.Text(c, entry.Text).FontSize(theme.FontBody).TextColor(p.Text).MinWidth(0)
			}
		})
	})
}

func aiBlockRefLabel(b acp.ContentBlock) (label, uri string, ok bool) {
	switch b.Type {
	case "resource_link":
		name := b.Name
		if name == "" && b.URI != "" {
			if p, _ := parseAIFileURI(b.URI); p != "" {
				name = filepath.Base(p)
			} else {
				name = b.URI
			}
		}
		if name == "" {
			return "", "", false
		}
		return name, b.URI, true
	case "resource":
		if b.Resource == nil || b.Resource.URI == "" {
			return "", "", false
		}
		p, line := parseAIFileURI(b.Resource.URI)
		name := filepath.Base(p)
		if name == "" || name == "." {
			name = b.Resource.URI
		}
		if line > 0 {
			name += ":" + strconv.Itoa(line)
		}
		return name, b.Resource.URI, true
	default:
		return "", "", false
	}
}

// aiAgentMessage renders a streamed or completed agent reply with MyGo markdown.
func (w *Workbench) aiAgentMessage(c *ui.Context, p *theme.Palette, chat *aiChatSession, idx int, entry *agents.Entry, width float32, streaming bool) {
	if strings.TrimSpace(entry.Text) == "" {
		return
	}
	opts := w.aiEntryMarkdownOpts(p, chat, idx, entry.Rev, entry.Text, width-2*theme.Space2, streaming, false)
	ui.Column(c.Key("ai-agent-"+strconv.Itoa(idx))).MinWidth(0).AlignItems(ui.Stretch).
		Padding(0, theme.Space2).Children(func() {
		key := c.Key("ai-agent-md-" + strconv.Itoa(idx))
		if streaming {
			mygomd.Stream(key, entry.Text, opts)
		} else {
			mygomd.View(key, entry.Text, opts)
		}
	})
}

// aiThoughtEntry renders a collapsible thought block with a 2px vertical bar
// and muted small text. Blank thoughts are hidden.
func (w *Workbench) aiThoughtEntry(c *ui.Context, p *theme.Palette, chat *aiChatSession, idx int, entry *agents.Entry, streaming bool) {
	text := strings.TrimSpace(entry.Text)
	if text == "" {
		return
	}
	if chat.expandedThoughts == nil {
		chat.expandedThoughts = make(map[int]*bool)
	}
	open := chat.expandedThoughts[idx]
	if open == nil {
		v := false
		open = &v
		chat.expandedThoughts[idx] = open
	}
	label := locales.AiThoughtDone()
	if streaming {
		label = locales.AiThoughtRunning()
	}

	ui.Column(c.Key("ai-thought-" + strconv.Itoa(idx))).FillWidth().MinWidth(0).AlignItems(ui.Stretch).Gap(theme.Space4).Children(func() {
		col := ui.CollapsibleBase(c.Key("think"), open)
		tr := col.Trigger.AlignSelf(ui.Start).AlignItems(ui.Center).
			Padding(theme.Space3, theme.Space8, theme.Space3, theme.Space4).Gap(theme.Space6).
			Radius(theme.RadiusS).Cursor(ui.CursorPointer).Label(label)
		if tr.Hovered() || tr.Pressed() {
			tr.Background(p.Hover)
		}
		tr.Children(func() {
			chev := icons.ChevronRight
			if *open {
				chev = icons.ChevronDown
			}
			ui.Icon(c, chev).FontSize(theme.PathIconSize).TextColor(p.Text3).Shrink(0)
			if streaming {
				ui.Spinner(c).Size(theme.AISpinnerSize, theme.AISpinnerSize).TextColor(p.Text3).Label(label)
			}
			ui.Text(c, label).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
		})
		if panel := col.Panel(func() {
			ui.Row(c).Gap(theme.Space8).FillWidth().Padding(theme.Space2, 0, theme.Space2, theme.Space6).Children(func() {
				ui.Box(c).Width(theme.Space2).Shrink(0).AlignSelf(ui.Stretch).Radius(theme.Space1).Background(p.Line)
				ui.Text(c, text).FontSize(theme.FontSmall).TextColor(p.Text2).Grow(1).Shrink(1).MinWidth(0).Selectable()
			})
		}); panel.Valid() {
			panel.FillWidth()
		}
	})
}

// aiToolCard renders a compact tool call card matching sshyard's toolCard:
// Fill background, Line border, left collapse toggle, muted kind icon, bold
// single-line title, and right-aligned colored status text.
func (w *Workbench) aiToolCard(c *ui.Context, p *theme.Palette, chat *aiChatSession, idx int, tool *agents.ToolCall, width float32) {
	toolKey := tool.ID
	if toolKey == "" {
		toolKey = "idx-" + strconv.Itoa(idx)
	}
	title, content, locations := w.aiResolvedToolDetails(tool)
	cmd, rawPath, _ := aiApprovalRawInputSummary(tool.RawInput)
	hasRawFallback := len(content) == 0 && len(locations) == 0 && (cmd != "" || rawPath != "")
	hasBody := len(content) > 0 || len(locations) > 0 || hasRawFallback
	expanded := chat.expandedTools[toolKey]

	statusText, tone := aiToolStatusPresentation(tool.Status, tool.Permission != nil)
	statusColor := p.Text3
	switch tone {
	case aiToneRunning:
		statusColor = p.AccentText
	case aiToneSuccess:
		statusColor = p.Added
	case aiToneWarning:
		statusColor = p.Warning
	case aiToneDanger:
		statusColor = p.Deleted
	}

	ui.Column(c.Key("ai-tool-"+toolKey)).FillWidth().MinWidth(0).AlignItems(ui.Stretch).
		Radius(theme.RadiusM).Background(p.AIFill()).Border(theme.Hairline, p.Line).Clip().Children(func() {
		ui.Row(c.Key("head")).FillWidth().Padding(theme.Space4, theme.Space8, theme.Space4, theme.Space4).
			Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			toggleIcon, toggleLabel := icons.ChevronRight, locales.AiToolExpand()
			if expanded {
				toggleIcon, toggleLabel = icons.ChevronDown, locales.AiToolCollapse()
			}
			btn := IconButton{
				Icon:     toggleIcon,
				Label:    toggleLabel,
				Size:     Compact,
				On:       expanded,
				Disabled: !hasBody,
			}.Build(c.Key("toggle"))
			if hasBody {
				btn.Expanded(expanded).OnClick(func() {
					if chat.expandedTools == nil {
						chat.expandedTools = make(map[string]bool)
					}
					chat.expandedTools[toolKey] = !expanded
				})
			}
			ui.Icon(c, aiToolKindIcon(tool.Kind)).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
			ui.Text(c, title).FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).
				TextColor(p.Text).SingleLine().Shrink(1).MinWidth(0).Tooltip(title)
			ui.Spacer(c)
			ui.Text(c, statusText).FontSize(theme.FontCaption).FontWeight(theme.WeightMedium).
				TextColor(statusColor).SingleLine().Shrink(0)
		})

		if expanded && hasBody {
			ui.Column(c.Key("details")).MinWidth(0).AlignItems(ui.Stretch).
				Padding(theme.Space6, theme.Space8, theme.Space8, theme.Space8).Gap(theme.Space8).
				BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(p.Line).Children(func() {
				if len(locations) > 0 {
					w.aiToolLocations(c, p, locations)
				}
				for ci, item := range content {
					scope := "ai-tool:" + strconv.FormatUint(chat.mermaidScopeID(), 10) + ":" + toolKey + ":" + strconv.Itoa(ci)
					w.aiToolContentItemScoped(c.Key("content-"+strconv.Itoa(ci)), p, scope, item, width-2*(theme.Hairline+theme.Space8))
				}
				if hasRawFallback {
					if cmd != "" {
						aiMonospaceDetail(c.Key("raw-cmd"), p, cmd, p.Text, theme.FontSmall)
					}
					if rawPath != "" {
						aiMonospaceDetail(c.Key("raw-path"), p, rawPath, p.Text2, theme.FontCaption)
					}
				}
			})
		}
	})
}

func aiMonospaceDetail(c *ui.Context, p *theme.Palette, text string, color ui.Color, size float32) {
	ui.Box(c).FillWidth().Padding(theme.Space4, theme.Space8).Radius(theme.RadiusS).
		Background(p.InsetFill()).Border(theme.Hairline, p.Line).Selectable().Children(func() {
		ui.Text(c, text).Font(theme.CodeFont).FontSize(size).TextColor(color).MinWidth(0)
	})
}

// aiResolvedToolDetails returns the tool's display title (falling back to its
// kind), content and locations.
func (w *Workbench) aiResolvedToolDetails(tool *agents.ToolCall) (title string, content []acp.ToolCallContent, locations []acp.ToolCallLocation) {
	title = tool.Title
	if w.ai.chat.isProvider() {
		switch title {
		case "list_directory":
			title = locales.AiChatToolList()
		case "read_file":
			title = locales.AiChatToolRead()
		case "write_file":
			title = locales.AiChatToolWrite()
		case "edit_file":
			title = locales.AiChatToolEdit()
		}
	}
	if title == "" {
		title = aiToolKindFallbackTitle(tool.Kind)
	}
	return title, tool.Content, tool.Locations
}

func (w *Workbench) aiToolLocations(c *ui.Context, p *theme.Palette, locations []acp.ToolCallLocation) {
	ui.Row(c).Wrap().Gap(theme.Space4).Children(func() {
		for i, loc := range locations {
			path := loc.Path
			line := 0
			if loc.Line != nil && *loc.Line > 0 {
				line = *loc.Line
			}
			display := w.relPath(path)
			if line > 0 {
				display += ":" + strconv.Itoa(line)
			}
			btn := ui.ButtonBase(c.Key("loc-"+strconv.Itoa(i))).Height(theme.ChipHeight).
				Padding(0, theme.Space6).Gap(theme.Space4).Radius(theme.RadiusS).
				Background(p.InsetFill()).Border(theme.Hairline, p.Line).
				Cursor(ui.CursorPointer).Label(display).Tooltip(display)
			if btn.Hovered() || btn.Pressed() {
				btn.Background(p.InsetHover())
			}
			btn.Children(func() {
				ui.Icon(c, icons.OpenFile).FontSize(theme.PathIconSize).TextColor(p.Text3).Shrink(0)
				ui.Text(c, display).Font(theme.CodeFont).FontSize(theme.FontCaption).
					TextColor(p.AccentText).SingleLine().MinWidth(0).Shrink(1)
			})
			btn.OnClick(func() { w.aiOpenLocation(path, line) })
		}
	})
}

func (w *Workbench) aiToolContentItem(c *ui.Context, p *theme.Palette, item acp.ToolCallContent) {
	w.aiToolContentItemScoped(c, p, "ai-tool", item, theme.AIPanelWidth)
}

func (w *Workbench) aiToolContentItemScoped(c *ui.Context, p *theme.Palette, scope string, item acp.ToolCallContent, width float32) {
	switch item.Type {
	case "content":
		if item.Content == nil {
			return
		}
		if item.Content.Type == "text" && strings.TrimSpace(item.Content.Text) != "" {
			base := w.aiMarkdownTheme(p, false)
			opts := &mygomd.Options{
				Theme:  base,
				Block:  w.aiTableBlock(base, width-theme.ScrollbarGutter),
				OnLink: w.aiHandleMarkdownLink,
				Code:   w.mermaidCodeBlocks(p, scope),
			}
			ui.Scroll(c.Key("text-scroll")).MaxHeight(theme.AIToolOutputMaxHeight).
				Padding(0, theme.ScrollbarGutter, 0, 0).Children(func() {
				ui.Column(c).WidthPercent(100).AlignItems(ui.Stretch).Children(func() {
					mygomd.View(c.Key("md"), item.Content.Text, opts)
				})
			})
		} else if label, uri, ok := aiBlockRefLabel(*item.Content); ok {
			btn := ui.ButtonBase(c.Key("ref")).Height(theme.ChipHeight).Padding(0, theme.Space6).
				Gap(theme.Space4).Radius(theme.RadiusS).Background(p.InsetFill()).Border(theme.Hairline, p.Line).
				Cursor(ui.CursorPointer).Label(label)
			if btn.Hovered() || btn.Pressed() {
				btn.Background(p.InsetHover())
			}
			btn.Children(func() {
				ui.Icon(c, icons.OpenFile).FontSize(theme.PathIconSize).TextColor(p.Text3).Shrink(0)
				ui.Text(c, label).FontSize(theme.FontCaption).TextColor(p.Text2).SingleLine()
			})
			if uri != "" {
				btn.OnClick(func() { w.aiHandleMarkdownLink(uri) })
			}
		}
	case "diff":
		w.aiToolDiffPreview(c, p, item, false, theme.AIDiffMaxHeight)
	case "terminal":
		if item.TerminalID != "" {
			ui.Row(c).Gap(theme.Space6).Padding(theme.Space4, theme.Space6).Radius(theme.RadiusS).
				Background(p.InsetFill()).Border(theme.Hairline, p.Line).Children(func() {
				ui.Icon(c, icons.Session).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
				ui.Text(c, locales.AiToolTerminalRef(item.TerminalID)).Font(theme.CodeFont).
					FontSize(theme.FontCaption).TextColor(p.Text2).SingleLine().MinWidth(0).Shrink(1)
			})
		}
	}
}

const aiDiffContextLines = 2

func (w *Workbench) aiToolDiffPreview(c *ui.Context, p *theme.Palette, item acp.ToolCallContent, onlyChanges bool, maxH float32) {
	oldText := ""
	if item.OldText != nil {
		oldText = *item.OldText
	}
	newText := item.NewText
	diffPath := item.Path
	absPath := diffPath
	if absPath != "" && !filepath.IsAbs(absPath) && w.ws != nil {
		absPath = filepath.Join(w.ws.Root(), filepath.FromSlash(absPath))
	}
	displayPath := w.relPath(absPath)
	if displayPath == "" {
		displayPath = diffPath
	}

	ui.Column(c.Key("diff")).MinWidth(0).AlignItems(ui.Stretch).Radius(theme.RadiusS).
		Background(p.InsetFill()).Border(theme.Hairline, p.Line).Clip().Children(func() {
		ui.Row(c).Height(theme.GitRowHeight).Padding(0, theme.Space4, 0, theme.Space8).Gap(theme.Space6).
			Background(p.InsetChrome()).BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
			ui.Icon(c, icons.Diff).FontSize(theme.PathIconSize).TextColor(p.Text3).Shrink(0)
			ui.Text(c, displayPath).Font(theme.CodeFont).FontSize(theme.FontCaption).
				TextColor(p.Text2).SingleLine().MinWidth(0).Grow(1).Tooltip(displayPath)
			IconButton{
				Icon:     icons.Diff,
				Label:    locales.AiViewDiffInEditor(),
				Size:     Compact,
				Disabled: absPath == "",
			}.Build(c.Key("open-diff")).OnClick(func() {
				w.openInlineDiff(absPath, oldText, newText)
			})
		})

		lines := buildCompactUnifiedDiff(oldText, newText, aiDiffContextLines)
		if onlyChanges {
			lines = filterAIDiffOnlyChanges(lines)
		}
		if len(lines) == 0 {
			return
		}
		ui.Scroll(c.Key("diff-scroll")).MaxHeight(maxH).
			Padding(theme.Space4, 0).Children(func() {
			ui.Column(c).WidthPercent(100).AlignItems(ui.Stretch).Selectable().Children(func() {
				for i, l := range lines {
					row := ui.Row(c.Key("dl-"+strconv.Itoa(i))).Padding(0, theme.ScrollbarGutter, 0, theme.Space8).MinWidth(0)
					prefix := " "
					fg := p.Text2
					switch l.Kind {
					case '-':
						row.Background(p.DiffDeletedTint())
						prefix, fg = "-", p.Deleted
					case '+':
						row.Background(p.DiffAddedTint())
						prefix, fg = "+", p.Added
					case '@':
						row.Background(p.InsetChrome())
						prefix, fg = "", p.Text3
					}
					row.Children(func() {
						ui.Text(c, prefix+l.Text).Font(theme.CodeFont).FontSize(theme.FontCaption).
							LineHeight(theme.AIDiffLineHeight).TextColor(fg).MinWidth(0)
					})
				}
			})
		})
	})
}

// aiApprovalCard renders the active pending permission request right above the
// composer box (matching sshyard's aiApproval): 12% accent fill, 22% accent
// border, shield + title + kind header, scrollable command/path/diff details,
// and capsule buttons (allow on the left, danger-tinted reject on the right).
func (w *Workbench) aiApprovalCard(c *ui.Context, p *theme.Palette, chat *aiChatSession) {
	if chat == nil || chat.transcript == nil {
		return
	}
	pending := aiPendingPermissions(chat.transcript)
	if len(pending) == 0 {
		return
	}
	tool := pending[0]
	perm := tool.Permission
	if perm == nil {
		return
	}
	responding := chat.permResponding[perm.ID]
	title, content, locations := w.aiResolvedToolDetails(tool)
	kindLabel := ""
	if !chat.isProvider() && tool.Kind != "" {
		kindLabel = aiToolKindFallbackTitle(tool.Kind)
	}
	headTitle := title
	if kindLabel != "" && !strings.EqualFold(kindLabel, title) {
		headTitle = title + " · " + kindLabel
	}

	var diffs []acp.ToolCallContent
	var textItems []string
	var terminals []string
	for _, item := range content {
		switch item.Type {
		case "diff":
			diffs = append(diffs, item)
		case "content":
			if item.Content != nil && item.Content.Type == "text" && strings.TrimSpace(item.Content.Text) != "" {
				textItems = append(textItems, item.Content.Text)
			}
		case "terminal":
			if item.TerminalID != "" {
				terminals = append(terminals, item.TerminalID)
			}
		}
	}
	cmd, rawPath, reason := aiApprovalRawInputSummary(tool.RawInput)
	hasDetails := cmd != "" || len(diffs) > 0 || len(textItems) > 0 || len(locations) > 0 || rawPath != "" || len(terminals) > 0 || reason != ""

	allow, reject := aiPartitionPermissionOptions(perm.Options)
	focusOptionID := aiApprovalDefaultFocusOptionID(allow, reject)

	ui.Column(c.Key("ai-approval-"+string(perm.ID))).FillWidth().MinWidth(0).AlignItems(ui.Stretch).
		Padding(theme.Space8, theme.Space12).Gap(theme.Space8).
		Radius(theme.RadiusXL).Background(p.AIPermissionBg()).
		Border(theme.Hairline, p.AIPermissionBorder()).
		Role(ui.RoleAlert).Label(locales.AiPermissionTitle()).Children(func() {
		// Header row: shield icon + tool title/kind + optional "+N more waiting".
		ui.Row(c.Key("head")).FillWidth().Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Shield).FontSize(theme.AIChipIconSize).TextColor(p.AccentText).Shrink(0)
			ui.Text(c, headTitle).FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).
				TextColor(p.Text).SingleLine().MinWidth(0).Grow(1).Tooltip(headTitle)
			if len(pending) > 1 {
				ui.Text(c, locales.AiApprovalMorePending(len(pending)-1)).FontSize(theme.FontCaption).
					TextColor(p.Text2).SingleLine().Shrink(0)
			}
		})

		if cmd != "" {
			ui.Scroll(c.Key("cmd")).MaxHeight(theme.AIApprovalCmdMaxHeight).FillWidth().Children(func() {
				aiMonospaceDetail(c, p, cmd, p.Text, theme.FontSmall)
			})
		}
		if len(textItems) > 0 {
			joined := strings.Join(textItems, "\n")
			ui.Scroll(c.Key("text")).MaxHeight(theme.AIApprovalCmdMaxHeight).FillWidth().Children(func() {
				aiMonospaceDetail(c, p, joined, p.Text, theme.FontCaption)
			})
		}
		if len(diffs) > 0 {
			aiCheckbox(c.Key("only-changes"), p, locales.AiOnlyChanges(), &chat.approvalOnlyChanges)
			for di, item := range diffs {
				w.aiToolDiffPreview(c.Key("diff-"+strconv.Itoa(di)), p, item, chat.approvalOnlyChanges, theme.AIApprovalDiffMaxHeight)
			}
		} else if len(locations) > 0 {
			w.aiToolLocations(c, p, locations)
		} else if rawPath != "" {
			ui.Text(c, w.relPath(rawPath)).Font(theme.CodeFont).FontSize(theme.FontSmall).
				TextColor(p.Text2).FillWidth().Selectable()
		}
		for ti, tid := range terminals {
			ui.Row(c.Key("term-" + strconv.Itoa(ti))).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Session).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
				ui.Text(c, locales.AiToolTerminalRef(tid)).Font(theme.CodeFont).FontSize(theme.FontCaption).
					TextColor(p.Text2).SingleLine().MinWidth(0).Shrink(1)
			})
		}
		if reason != "" {
			ui.Text(c, reason).FontSize(theme.FontSmall).TextColor(p.Text2).FillWidth()
		}
		if !hasDetails {
			ui.Text(c, locales.AiPermissionHint()).FontSize(theme.FontSmall).TextColor(p.Text2).FillWidth()
		}

		// Capsule button row: allow options on the left, reject options on the right (Danger text).
		ui.Row(c.Key("answers")).FillWidth().Wrap().Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			bindFocus := func(opt acp.PermissionOption, btn ui.Element) {
				if opt.OptionID == "" || opt.OptionID != focusOptionID {
					return
				}
				if chat.permHandles == nil {
					chat.permHandles = make(map[agents.PermissionID]*ui.Handle)
				}
				h := chat.permHandles[perm.ID]
				if h == nil {
					h = &ui.Handle{}
					chat.permHandles[perm.ID] = h
				}
				btn.Bind(h)
				if !chat.permFocused[perm.ID] && w.ai.draft == "" {
					if chat.permFocused == nil {
						chat.permFocused = make(map[agents.PermissionID]bool)
					}
					chat.permFocused[perm.ID] = true
					h.Focus(c)
				}
			}
			for i, opt := range allow {
				o := opt
				btn := aiPillButton(c.Key("allow-"+strconv.Itoa(i)), p, aiPermissionOptionLabel(o), false, responding)
				bindFocus(o, btn)
				btn.OnClick(func() { w.aiRespondPermission(perm.ID, o.OptionID) })
			}
			ui.Spacer(c)
			for i, opt := range reject {
				o := opt
				btn := aiPillButton(c.Key("reject-"+strconv.Itoa(i)), p, aiPermissionOptionLabel(o), true, responding)
				bindFocus(o, btn)
				btn.OnClick(func() { w.aiRespondPermission(perm.ID, o.OptionID) })
			}
		})
	})
}
