package app

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/fileicons"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/search"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const aiCompFileLimit = 50

// aiCompletionKind identifies which completion mode is active in the AI composer.
type aiCompletionKind int

const (
	aiCompNone aiCompletionKind = iota
	aiCompFile
	aiCompCommand
)

// aiCompletionTrigger describes an active @ file or / command token at the caret.
// StartRune and EndRune are rune offsets matching ui.Element.TextSelection and ReplaceText.
type aiCompletionTrigger struct {
	Kind      aiCompletionKind
	Query     string
	StartRune int
	EndRune   int
	StartByte int
	EndByte   int
}

type aiCompItem struct {
	key      string
	title    string
	hl       []int
	detail   string
	dhl      []int
	hint     string
	tooltip  string
	file     string
	icon     *ui.SVG
	loading  bool
	disabled bool
	absPath  string
	cmdName  string
}

type aiCompPendingEdit struct {
	startRune   int
	endRune     int
	replacement string
}

type aiCompletionState struct {
	open               bool
	trigger            aiCompletionTrigger
	items              []aiCompItem
	sel                int
	list               ui.ListState
	panelHandle        ui.Handle
	builtKey           string
	stale              bool
	gen                uint64
	dismissed          bool
	dismissedKind      aiCompletionKind
	dismissedStartRune int
	pendingEdit        *aiCompPendingEdit
}

// runeOffsetToByte converts a clamped rune index in s to its byte offset and
// clamped rune count.
func runeOffsetToByte(s string, targetRune int) (byteOff, clampedRune int) {
	if targetRune <= 0 {
		return 0, 0
	}
	r := 0
	for i := range s {
		if r == targetRune {
			return i, r
		}
		r++
	}
	return len(s), r
}

// scanTokenEnd advances from (byteOff, runeOff) to the next whitespace or end of s.
func scanTokenEnd(s string, byteOff, runeOff int) (endByte, endRune int) {
	endByte, endRune = byteOff, runeOff
	for endByte < len(s) {
		r, size := utf8.DecodeRuneInString(s[endByte:])
		if unicode.IsSpace(r) {
			break
		}
		endByte += size
		endRune++
	}
	return endByte, endRune
}

// detectAICompletionTrigger inspects text and the current rune selection range
// to determine whether @ file completion or / command completion should activate.
//   - / triggers only when text begins with '/' and the caret is within the first word.
//   - @ triggers when '@' is at index 0 or immediately preceded by whitespace, and
//     there is no whitespace between '@' and the caret.
func detectAICompletionTrigger(text string, selStartRune, selEndRune int) (aiCompletionTrigger, bool) {
	if selStartRune != selEndRune || text == "" {
		return aiCompletionTrigger{}, false
	}
	caretByte, caretRune := runeOffsetToByte(text, selEndRune)
	if caretRune == 0 {
		return aiCompletionTrigger{}, false
	}

	// Check leading '/' command completion first: input starts with '/' and caret
	// is still inside the first word (no whitespace between '/' and caret).
	if text[0] == '/' {
		inFirstWord := true
		for _, r := range text[1:caretByte] {
			if unicode.IsSpace(r) {
				inFirstWord = false
				break
			}
		}
		if inFirstWord {
			endByte, endRune := scanTokenEnd(text, caretByte, caretRune)
			return aiCompletionTrigger{
				Kind:      aiCompCommand,
				Query:     text[1:caretByte],
				StartRune: 0,
				EndRune:   endRune,
				StartByte: 0,
				EndByte:   endByte,
			}, true
		}
	}

	// Scan backwards from the caret for an '@' preceded by start-of-text or whitespace.
	curByte, curRune := caretByte, caretRune
	for curByte > 0 {
		r, size := utf8.DecodeLastRuneInString(text[:curByte])
		curByte -= size
		curRune--
		if unicode.IsSpace(r) {
			return aiCompletionTrigger{}, false
		}
		if r == '@' {
			if curByte == 0 {
				endByte, endRune := scanTokenEnd(text, caretByte, caretRune)
				return aiCompletionTrigger{
					Kind:      aiCompFile,
					Query:     text[curByte+size : caretByte],
					StartRune: curRune,
					EndRune:   endRune,
					StartByte: curByte,
					EndByte:   endByte,
				}, true
			}
			prev, _ := utf8.DecodeLastRuneInString(text[:curByte])
			if unicode.IsSpace(prev) {
				endByte, endRune := scanTokenEnd(text, caretByte, caretRune)
				return aiCompletionTrigger{
					Kind:      aiCompFile,
					Query:     text[curByte+size : caretByte],
					StartRune: curRune,
					EndRune:   endRune,
					StartByte: curByte,
					EndByte:   endByte,
				}, true
			}
			return aiCompletionTrigger{}, false
		}
	}
	return aiCompletionTrigger{}, false
}

// recomputeAITriggerEnd recalculates trig's end offsets against liveText in case
// characters were typed between the last build pass and OnTextKey.
func recomputeAITriggerEnd(liveText string, trig aiCompletionTrigger) aiCompletionTrigger {
	startByte, startRune := runeOffsetToByte(liveText, trig.StartRune)
	if startByte >= len(liveText) {
		return trig
	}
	expected := byte('@')
	if trig.Kind == aiCompCommand {
		expected = '/'
	}
	if liveText[startByte] != expected {
		return trig
	}
	endByte, endRune := scanTokenEnd(liveText, startByte+1, startRune+1)
	trig.StartRune = startRune
	trig.StartByte = startByte
	trig.EndRune = endRune
	trig.EndByte = endByte
	return trig
}

// applyAICompletionEdit computes the text replacement and resulting text/caret
// rune position when confirming item for trig.
func applyAICompletionEdit(text string, trig aiCompletionTrigger, item aiCompItem) (newText string, caretRune, startRune, endRune int, replacement string) {
	startByte, clampedStart := runeOffsetToByte(text, trig.StartRune)
	endByte, clampedEnd := runeOffsetToByte(text, trig.EndRune)
	if endByte < startByte {
		endByte, clampedEnd = startByte, clampedStart
	}

	switch trig.Kind {
	case aiCompFile:
		// Absorb a single following space if the token is at line start or already
		// preceded by horizontal whitespace, avoiding stray leading or double spaces.
		if endByte < len(text) && text[endByte] == ' ' {
			absorb := startByte == 0
			if !absorb {
				prev, _ := utf8.DecodeLastRuneInString(text[:startByte])
				absorb = prev == '\n' || prev == ' ' || prev == '\t'
			}
			if absorb {
				endByte++
				clampedEnd++
			}
		}
		replacement = ""
		newText = text[:startByte] + text[endByte:]
		return newText, clampedStart, clampedStart, clampedEnd, replacement

	case aiCompCommand:
		name := strings.TrimPrefix(strings.TrimSpace(item.cmdName), "/")
		replacement = "/" + name + " "
		// Avoid duplicating a space that already follows the command token.
		if endByte < len(text) && text[endByte] == ' ' {
			endByte++
			clampedEnd++
		}
		newText = text[:startByte] + replacement + text[endByte:]
		caret := clampedStart + utf8.RuneCountInString(replacement)
		return newText, caret, clampedStart, clampedEnd, replacement
	}
	return text, clampedEnd, clampedStart, clampedEnd, ""
}

// matchAICommands filters and ranks slash commands by prefix/fuzzy match on Name
// (with Description fallback).
func matchAICommands(commands []acp.Command, query string) []aiCompItem {
	if len(commands) == 0 {
		return nil
	}
	type scored struct {
		item  aiCompItem
		score int
	}
	lowerQ := strings.ToLower(query)
	found := make([]scored, 0, len(commands))
	for i, cmd := range commands {
		name := strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/")
		if name == "" {
			continue
		}
		title := "/" + name
		tip := cmd.Description
		if cmd.InputHint != "" {
			if tip != "" {
				tip += "\n" + cmd.InputHint
			} else {
				tip = cmd.InputHint
			}
		}
		if query == "" {
			found = append(found, scored{
				item: aiCompItem{
					key:     "cmd-" + name,
					title:   title,
					detail:  cmd.Description,
					hint:    cmd.InputHint,
					tooltip: tip,
					icon:    icons.Terminal,
					cmdName: name,
				},
				score: -i,
			})
			continue
		}
		if pos, sc, ok := fuzzy(query, name); ok {
			hl := make([]int, len(pos))
			for j, p := range pos {
				hl[j] = p + 1 // shift past leading '/'
			}
			if strings.HasPrefix(strings.ToLower(name), lowerQ) {
				sc += 10000
			}
			found = append(found, scored{
				item: aiCompItem{
					key:     "cmd-" + name,
					title:   title,
					hl:      hl,
					detail:  cmd.Description,
					hint:    cmd.InputHint,
					tooltip: tip,
					icon:    icons.Terminal,
					cmdName: name,
				},
				score: sc,
			})
			continue
		}
		if cmd.Description != "" {
			if pos, sc, ok := fuzzy(query, cmd.Description); ok {
				found = append(found, scored{
					item: aiCompItem{
						key:     "cmd-" + name,
						title:   title,
						detail:  cmd.Description,
						dhl:     pos,
						hint:    cmd.InputHint,
						tooltip: tip,
						icon:    icons.Terminal,
						cmdName: name,
					},
					score: sc - 10000,
				})
			}
		}
	}
	slices.SortStableFunc(found, func(a, b scored) int {
		return cmp.Compare(b.score, a.score)
	})
	items := make([]aiCompItem, len(found))
	for i, f := range found {
		items[i] = f.item
	}
	return items
}

// activeAISlashCommand returns the matching ACP command when draft begins with
// "/<name> " (or "/<name>\t"), so the composer can display its InputHint.
func activeAISlashCommand(draft string, commands []acp.Command) (acp.Command, bool) {
	if len(commands) == 0 || !strings.HasPrefix(draft, "/") {
		return acp.Command{}, false
	}
	rest := draft[1:]
	sp := strings.IndexAny(rest, " \t")
	if sp <= 0 {
		return acp.Command{}, false
	}
	name := rest[:sp]
	for _, cmd := range commands {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/"), name) {
			return cmd, true
		}
	}
	return acp.Command{}, false
}

// aiCompIndexed marks any open @ file completion as stale when the workspace
// file index finishes building or updates.
func (w *Workbench) aiCompIndexed() {
	if w.ai.comp.open && w.ai.comp.trigger.Kind == aiCompFile {
		w.ai.comp.stale = true
	}
}

func (w *Workbench) aiCloseCompletion() {
	comp := &w.ai.comp
	comp.open = false
	comp.trigger = aiCompletionTrigger{}
	comp.items = nil
	comp.sel = 0
	comp.builtKey = ""
	comp.stale = false
	comp.gen++
}

func (w *Workbench) aiDismissCompletion() {
	comp := &w.ai.comp
	if comp.open {
		comp.dismissed = true
		comp.dismissedKind = comp.trigger.Kind
		comp.dismissedStartRune = comp.trigger.StartRune
	}
	w.aiCloseCompletion()
}

func (w *Workbench) aiSetCompItems(items []aiCompItem) {
	comp := &w.ai.comp
	comp.items = items
	comp.sel = 0
	for comp.sel < len(items) && items[comp.sel].disabled {
		comp.sel++
	}
	if comp.sel >= len(items) {
		comp.sel = 0
	}
	comp.list.ScrollTo(0, ui.Start)
}

func (w *Workbench) aiMoveCompletion(step int) {
	comp := &w.ai.comp
	n := len(comp.items)
	if !comp.open || n == 0 {
		return
	}
	for i := 1; i <= n; i++ {
		next := ((comp.sel+step*i)%n + n) % n
		if !comp.items[next].disabled {
			comp.sel = next
			comp.list.ScrollIntoView(next)
			return
		}
	}
}

// aiAcceptCompletion confirms completion item idx. liveText is non-empty when
// triggered from OnTextKey so rapid keystrokes before the next build pass are
// accounted for.
func (w *Workbench) aiAcceptCompletion(idx int, liveText string) bool {
	comp := &w.ai.comp
	if !comp.open || idx < 0 || idx >= len(comp.items) {
		return false
	}
	it := comp.items[idx]
	if it.disabled {
		return false
	}
	trig := comp.trigger
	text := w.ai.draft
	if liveText != "" {
		text = liveText
		trig = recomputeAITriggerEnd(liveText, trig)
	}
	_, _, startRune, endRune, replacement := applyAICompletionEdit(text, trig, it)
	comp.pendingEdit = &aiCompPendingEdit{
		startRune:   startRune,
		endRune:     endRune,
		replacement: replacement,
	}
	if trig.Kind == aiCompFile && it.absPath != "" {
		w.aiAddRefs(agents.Ref{Kind: agents.RefFile, Path: it.absPath})
	}
	comp.dismissed = false
	w.aiCloseCompletion()
	w.ai.focusInput = true
	return true
}

// syncAICompletion updates completion trigger state and refreshes candidates for
// the current composer draft and caret position.
func (w *Workbench) syncAICompletion(focused bool, text string, selStart, selEnd int, chat *aiChatSession) {
	comp := &w.ai.comp
	if !focused {
		if comp.open {
			w.aiCloseCompletion()
		}
		return
	}
	trig, ok := detectAICompletionTrigger(text, selStart, selEnd)
	if !ok {
		comp.dismissed = false
		if comp.open {
			w.aiCloseCompletion()
		}
		return
	}
	if comp.dismissed {
		if trig.Kind == comp.dismissedKind && trig.StartRune == comp.dismissedStartRune {
			return
		}
		comp.dismissed = false
	}

	switch trig.Kind {
	case aiCompFile:
		if w.ws == nil {
			if comp.open {
				w.aiCloseCompletion()
			}
			return
		}
		comp.trigger = trig
		comp.open = true
		indexReady := w.index != nil && w.index.ready
		key := "file\x00" + strconv.FormatBool(indexReady) + "\x00" + trig.Query
		if !comp.stale && comp.builtKey == key {
			return
		}
		comp.stale = false
		comp.builtKey = key
		comp.gen++
		w.aiFindCompletionFiles(trig.Query, comp.gen)

	case aiCompCommand:
		var commands []acp.Command
		var cmdRev uint64
		if chat != nil && chat.transcript != nil {
			commands = chat.transcript.Commands
			cmdRev = chat.transcript.Rev
		}
		if len(commands) == 0 {
			if comp.open {
				w.aiCloseCompletion()
			}
			return
		}
		key := "cmd\x00" + strconv.FormatUint(cmdRev, 10) + "\x00" + trig.Query
		if !comp.stale && comp.builtKey == key && comp.open {
			comp.trigger = trig
			return
		}
		items := matchAICommands(commands, trig.Query)
		if len(items) == 0 {
			if comp.open {
				w.aiCloseCompletion()
			}
			return
		}
		comp.trigger = trig
		comp.open = true
		comp.stale = false
		comp.builtKey = key
		w.aiSetCompItems(items)
	}
}

func (w *Workbench) aiFindCompletionFiles(pattern string, gen uint64) {
	if w.ws == nil {
		w.aiCloseCompletion()
		return
	}
	if w.index == nil || !w.index.ready {
		if w.index == nil {
			w.startIndex()
		}
		w.aiSetCompItems([]aiCompItem{{
			key:      "indexing",
			title:    locales.AiCompIndexing(),
			loading:  true,
			disabled: true,
		}})
		return
	}
	fi := w.index
	root := w.ws.Root()
	style := w.pathStyle()
	apply := func(matches []search.FileMatch) {
		if gen != w.ai.comp.gen || !w.ai.comp.open || w.ai.comp.trigger.Kind != aiCompFile {
			return
		}
		items := make([]aiCompItem, 0, len(matches))
		for _, m := range matches {
			itemRoot, itemRel := root, m.Path
			if m.Root != "" && m.Rel != "" {
				itemRoot, itemRel = m.Root, m.Rel
			}
			it := aiFileCompItemWithStyle(style, itemRoot, itemRel, m.Positions)
			if m.Root != "" && m.Path != itemRel {
				cut := strings.LastIndexByte(m.Path, '/') + 1
				it.title = m.Path[cut:]
				if cut > 0 {
					it.detail = m.Path[:cut-1]
				}
				it.hl, it.dhl = nil, nil
				for _, pos := range m.Positions {
					if pos >= cut {
						it.hl = append(it.hl, pos-cut)
					} else if pos < cut-1 {
						it.dhl = append(it.dhl, pos)
					}
				}
			}
			items = append(items, it)
		}
		if len(items) == 0 {
			items = append(items, aiCompItem{
				key:      "no-files",
				title:    locales.AiCompNoFiles(),
				icon:     icons.Info,
				disabled: true,
			})
		}
		w.aiSetCompItems(items)
	}
	if w.win == nil {
		apply(fi.find(pattern, aiCompFileLimit))
		return
	}
	go func() {
		matches := fi.find(pattern, aiCompFileLimit)
		w.updateLive(func() { apply(matches) })
	}()
}

func aiFileCompItem(root, rel string, positions []int) aiCompItem {
	return aiFileCompItemWithStyle(fsutil.LocalStyle(), root, rel, positions)
}

func aiFileCompItemWithStyle(style fsutil.PathStyle, root, rel string, positions []int) aiCompItem {
	cut := strings.LastIndexByte(rel, '/') + 1
	name := rel[cut:]
	it := aiCompItem{
		key:     "file-" + rel,
		title:   name,
		file:    name,
		tooltip: rel,
		absPath: style.Join(root, style.FromSlash(rel)),
	}
	if cut > 0 {
		it.detail = rel[:cut-1]
	}
	for _, p := range positions {
		if p >= cut {
			it.hl = append(it.hl, p-cut)
		} else {
			it.dhl = append(it.dhl, p)
		}
	}
	return it
}

// aiCompletionOverlay renders the shared @ file and / command completion popover
// anchored above the composer input box.
func (w *Workbench) aiCompletionOverlay(c *ui.Context, p *theme.Palette, anchor ui.Element) {
	comp := &w.ai.comp
	if !comp.open || len(comp.items) == 0 {
		return
	}
	anchorW := w.ai.inputBoxHandle.Bounds(c).W
	if anchorW < theme.AICompletionMinWidth {
		anchorW = theme.AICompletionWidth
	}
	label := locales.AiCompFilesLabel()
	if comp.trigger.Kind == aiCompCommand {
		label = locales.AiCompCommandsLabel()
	}
	items := comp.items
	isCmd := comp.trigger.Kind == aiCompCommand

	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("ai-comp-panel")).Bind(&comp.panelHandle).
			AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).
			Margin(0, 0, theme.Space4, 0).
			Width(anchorW).AlignItems(ui.Stretch).
			Background(p.Elev).Border(theme.Hairline, p.Line).Radius(theme.RadiusL).Clip().
			KeepFocus().Role(ui.RoleListBox).Label(label)
		theme.ShadowPopover.On(panel, p)
		panel.Children(func() {
			listH := min(float32(len(items))*theme.AICompletionRowHeight+theme.Space8, theme.AICompletionMaxHeight)
			ui.List(c.Key("ai-comp-list"), &comp.list, len(items)).
				Height(listH).
				Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
				KeepFocus().Label(label).Rows(func(row ui.ListRow) {
				rc := row.Context
				idx := row.Index
				it := items[idx]
				selected := idx == comp.sel && !it.disabled
				b := ui.ButtonBase(rc.Key(it.key)).FillWidth().Height(theme.AICompletionRowHeight).
					Justify(ui.Start).AlignItems(ui.Center).
					Padding(0, theme.Space8).Gap(theme.Space8).Radius(theme.RadiusS).
					FocusRing(false).KeepFocus().Disabled(it.disabled).
					Label(it.title).Selected(selected).Background(ui.Transparent)
				if it.tooltip != "" {
					b.Tooltip(it.tooltip)
				}
				if it.disabled {
					b.Cursor(ui.CursorDefault)
				} else {
					b.Cursor(ui.CursorPointer)
				}
				hovered := !it.disabled && (b.Hovered() || row.Hovered())
				titleColor, iconColor := p.Text, p.Text2
				switch {
				case it.disabled:
					titleColor, iconColor = p.Text3, p.Text3
				case selected && hovered:
					b.Background(p.Hover.Over(p.Select))
					titleColor, iconColor = p.AccentText, p.AccentText
				case selected:
					b.Background(p.Select)
					titleColor, iconColor = p.AccentText, p.AccentText
				case hovered:
					b.Background(p.Hover)
				}
				b.Children(func() {
					switch {
					case it.loading:
						ui.Spinner(rc).Size(theme.AISpinnerSize, theme.AISpinnerSize).TextColor(p.AccentText).Label(it.title)
					case it.file != "":
						ui.Image(rc, fileicons.Lookup(it.file, false, false)).Size(theme.FileIconSize, theme.FileIconSize).Shrink(0)
					case it.icon != nil:
						ui.Icon(rc, it.icon).FontSize(theme.IconSmall).TextColor(iconColor).Shrink(0)
					}
					titleShrink := float32(0)
					if it.detail == "" {
						titleShrink = 1
					}
					titleEl := ui.RichText(rc, highlight(it.title, it.hl, p)...).
						FontSize(theme.FontUI).TextColor(titleColor).SingleLine().MinWidth(0).Shrink(titleShrink)
					if isCmd {
						titleEl.Font(theme.CodeFont)
					}
					if it.detail != "" {
						ui.RichText(rc, highlight(it.detail, it.dhl, p)...).
							FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
					}
				})
				if !it.disabled {
					b.OnClick(func() {
						w.aiAcceptCompletion(idx, "")
					})
				}
			})
		})
		if panel.OverlayShortcut(0, ui.KeyEscape) {
			w.aiDismissCompletion()
			return
		}
		if panel.PressedOutside() && !c.Resolve(w.ai.inputBoxHandle).PressedInside() {
			w.aiDismissCompletion()
		}
	})
}
