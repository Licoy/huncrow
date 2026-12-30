package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/snippets"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	actionSnippetsInsert   = "snippets.insert"
	actionSnippetsSurround = "snippets.surround"
)

type snippetPickMode int

const (
	snippetPickInsert snippetPickMode = iota
	snippetPickSurround
)

type snippetPickerState struct {
	open      bool
	mode      snippetPickMode
	tab       *docTab
	lang      string
	query     string
	lastQuery string
	sel       int
	input     ui.Handle
	list      ui.ListState
}

type snippetPickerRow struct {
	key     string
	trigger string
	name    string
	level   string
	snippet snippets.Snippet
}

func canInsertSnippetTab(t *docTab) bool {
	return t != nil && t.kind == kindText && t.st != nil && !t.st.ReadOnly && t.mdMode != mdModePreview
}

func tabHasNonEmptySelection(t *docTab) bool {
	if !canInsertSnippetTab(t) {
		return false
	}
	sel := t.st.Selection()
	return sel.Anchor != sel.Head
}

func (w *Workbench) snippetMenuEntries(t *docTab) []menuEntry {
	if !canInsertSnippetTab(t) {
		return nil
	}
	return []menuEntry{
		{
			Action:   actionSnippetsInsert,
			Icon:     icons.KindSnippet,
			Label:    actionName(actionSnippetsInsert),
			Shortcut: w.shortcut(actionSnippetsInsert).Text,
			Do:       func() { w.openSnippetPickerForTab(t, snippetPickInsert) },
		},
		{
			Action:   actionSnippetsSurround,
			Icon:     icons.KindSnippet,
			Label:    actionName(actionSnippetsSurround),
			Shortcut: w.shortcut(actionSnippetsSurround).Text,
			Disabled: !tabHasNonEmptySelection(t),
			Do:       func() { w.openSnippetPickerForTab(t, snippetPickSurround) },
		},
	}
}

func (w *Workbench) openSnippetPicker(mode snippetPickMode) {
	w.openSnippetPickerForTab(w.activeTab(), mode)
}

func (w *Workbench) openSnippetPickerForTab(t *docTab, mode snippetPickMode) {
	if !w.hasTab(t) || !canInsertSnippetTab(t) {
		w.toast(locales.SnippetsUnavailable())
		return
	}
	if mode == snippetPickSurround && !tabHasNonEmptySelection(t) {
		w.toast(locales.SnippetsNeedSelection())
		return
	}
	w.closeSnippetPicker()
	w.snippets.picker = &snippetPickerState{
		open: true,
		mode: mode,
		tab:  t,
		lang: w.snippetLanguageForTab(t),
	}
}

func (w *Workbench) closeSnippetPicker() {
	picker := w.snippets.picker
	if picker == nil {
		return
	}
	picker.open = false
	w.snippets.picker = nil
}

func snippetLevelLabel(level snippets.Level) string {
	switch level {
	case snippets.LevelProject:
		return locales.SnippetsLevelProject()
	case snippets.LevelUser:
		return locales.SnippetsLevelUser()
	default:
		return locales.SnippetsLevelBuiltin()
	}
}

func snippetMatchesQuery(s snippets.Snippet, query string) bool {
	if query == "" {
		return true
	}
	for _, p := range s.Prefixes {
		if strings.Contains(strings.ToLower(p), query) {
			return true
		}
	}
	return strings.Contains(strings.ToLower(s.Name), query) ||
		strings.Contains(strings.ToLower(s.Description), query)
}

func filterSnippetPickerRows(lib *snippets.Library, lang string, builtin bool, mode snippetPickMode, query string) ([]snippetPickerRow, int) {
	if lib == nil {
		return nil, 0
	}
	all := lib.For(lang, builtin)
	q := strings.TrimSpace(strings.ToLower(query))
	rows := make([]snippetPickerRow, 0, len(all))
	total := 0
	for i, s := range all {
		if mode == snippetPickSurround && !snippets.UsesSelection(s.Body) {
			continue
		}
		total++
		if !snippetMatchesQuery(s, q) {
			continue
		}
		trigger := strings.Join(s.Prefixes, ", ")
		if trigger == "" {
			trigger = s.Name
		}
		rows = append(rows, snippetPickerRow{
			key:     fmt.Sprintf("%d:%d:%s:%s", i, s.Level, s.File, s.Name),
			trigger: trigger,
			name:    s.Name,
			level:   snippetLevelLabel(s.Level),
			snippet: s,
		})
	}
	return rows, total
}

func (w *Workbench) snippetPickerView(c *ui.Context, p *theme.Palette) {
	picker := w.snippets.picker
	if picker == nil || !picker.open {
		return
	}
	lang := picker.lang
	if w.hasTab(picker.tab) {
		lang = w.snippetLanguageForTab(picker.tab)
		picker.lang = lang
	}
	rows, total := filterSnippetPickerRows(w.snippetLibrary(), lang, w.set.EditorBuiltinSnippets, picker.mode, picker.query)
	if picker.query != picker.lastQuery {
		picker.lastQuery = picker.query
		picker.sel = 0
		picker.list.ScrollIntoView(0)
	} else if picker.sel < 0 || picker.sel >= len(rows) {
		picker.sel = 0
	}

	title := locales.SnippetsPickerInsertTitle()
	if picker.mode == snippetPickSurround {
		title = locales.SnippetsPickerSurroundTitle()
	}

	ui.DialogBase(c.Key("snippet-picker"), &picker.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.SetupDialogWidth).MaxWidthPercent(theme.SetupDialogMaxWidthPercent).
			AlignItems(ui.Stretch).Background(p.Elev).Border(theme.Hairline, p.Line).
			Radius(theme.RadiusXL).Clip().Role(ui.RoleDialog).Label(title)
		panel.Children(func() {
			ui.Row(c).Height(theme.OmniInputHeight).Padding(0, theme.Space12).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Search).FontSize(theme.IconSize).TextColor(p.Text3).Shrink(0)
				in := w.textInputBase(c.Key("snippet-picker-search"), &picker.query).Bind(&picker.input).Grow(1).MinWidth(0).
					FontSize(theme.FontBody).TextColor(p.Text).
					Placeholder(locales.SnippetsPickerSearchPlaceholder()).PlaceholderColor(p.Text3).
					Label(locales.SnippetsPickerSearchPlaceholder()).AutoFocus()
				switch {
				case len(rows) > 0 && in.Shortcut(0, ui.KeyDown):
					picker.sel = (picker.sel + 1) % len(rows)
					picker.list.ScrollIntoView(picker.sel)
				case len(rows) > 0 && in.Shortcut(0, ui.KeyUp):
					picker.sel = (picker.sel - 1 + len(rows)) % len(rows)
					picker.list.ScrollIntoView(picker.sel)
				case in.Submitted():
					if picker.sel >= 0 && picker.sel < len(rows) {
						w.confirmPickedSnippet(rows[picker.sel].snippet)
					}
				case in.Shortcut(0, ui.KeyEscape):
					w.closeSnippetPicker()
				}
			})
			ui.Box(c).Height(theme.Hairline).Background(p.Line)
			if len(rows) == 0 {
				emptyMsg := locales.SnippetsEmptyAvailable()
				if picker.mode == snippetPickSurround && total == 0 {
					emptyMsg = locales.SnippetsEmptySurround()
				} else if total > 0 {
					emptyMsg = locales.SnippetsEmptyFilter()
				}
				ui.Text(c, emptyMsg).FontSize(theme.FontUI).TextColor(p.Text3).
					Padding(theme.Space16, theme.Space12)
			} else {
				picker.list.Key = func(i int) any { return rows[i].key }
				ui.List(c.Key("snippet-picker-list"), &picker.list, len(rows)).MaxHeight(theme.OmniListMax).
					Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
					KeepFocus().Label(title).Rows(func(row ui.ListRow) {
					rc := row.Context
					idx := row.Index
					it := rows[idx]
					selected := idx == picker.sel
					hovered := row.Hovered()

					rowBox := ui.Row(rc.Key(it.key + "-row")).FillWidth().Height(theme.OmniRowHeight).
						AlignItems(ui.Center).Radius(theme.RadiusM)
					if selected && hovered {
						rowBox.Background(p.Hover.Over(p.Select))
					} else if selected {
						rowBox.Background(p.Select)
					} else if hovered {
						rowBox.Background(p.Hover)
					}

					titleColor, iconColor, nameColor, badgeColor := p.Text, p.Text3, p.Text2, p.Text3
					if selected {
						titleColor, iconColor, nameColor, badgeColor = p.AccentText, p.AccentText, p.AccentText, p.AccentText
					}

					label := it.trigger
					if it.name != "" && it.name != it.trigger {
						label = it.trigger + " " + it.name
					}
					rowBox.Children(func() {
						btn := ui.ButtonBase(rc.Key(it.key)).FillWidth().Height(theme.OmniRowHeight).
							Justify(ui.Start).AlignItems(ui.Center).
							Padding(0, theme.Space10).Gap(theme.Space8).Radius(theme.RadiusM).
							FontSize(theme.FontUI).TextColor(p.Text).FocusRing(false).KeepFocus().
							Cursor(ui.CursorPointer).Label(label)
						if it.snippet.Description != "" {
							btn.Tooltip(it.snippet.Description)
						}
						btn.Children(func() {
							ui.Icon(rc, icons.KindSnippet).FontSize(theme.IconSmall).TextColor(iconColor).Shrink(0)
							ui.Text(rc, it.trigger).Font(theme.CodeFont).FontWeight(theme.WeightMedium).
								TextColor(titleColor).SingleLine().Shrink(0)
							if it.name != "" {
								ui.Text(rc, it.name).FontSize(theme.FontSmall).TextColor(nameColor).
									SingleLine().MinWidth(0).Shrink(1)
							}
							ui.Spacer(rc)
							ui.Text(rc, it.level).FontSize(theme.FontSmall).TextColor(badgeColor).
								SingleLine().Shrink(0)
						})
						if btn.Clicked() {
							w.confirmPickedSnippet(it.snippet)
						}
					})
				})
			}
			ui.Box(c).Height(theme.Hairline).Background(p.Line)
			ui.Row(c).Padding(theme.Space4).AlignItems(ui.Stretch).Children(func() {
				manageBtn := ui.ButtonBase(c.Key("snippet-picker-manage")).Grow(1).Height(theme.OmniRowHeight).
					Justify(ui.Start).AlignItems(ui.Center).
					Padding(0, theme.Space10).Gap(theme.Space8).Radius(theme.RadiusM).
					FontSize(theme.FontUI).TextColor(p.Text2).FocusRing(false).KeepFocus().
					Cursor(ui.CursorPointer).Label(locales.SnippetsPickerManage())
				if manageBtn.Hovered() || manageBtn.Pressed() {
					manageBtn.Background(p.Hover)
				}
				manageBtn.Children(func() {
					ui.Icon(c, icons.Settings).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
					ui.Text(c, locales.SnippetsPickerManage()).FontSize(theme.FontUI).TextColor(p.Text2).SingleLine()
				})
				if manageBtn.Clicked() {
					w.closeSnippetPicker()
					w.openSnippetsPage()
				}
			})
		})
	})
	if !picker.open && w.snippets.picker == picker {
		w.closeSnippetPicker()
	}
}

func (w *Workbench) confirmPickedSnippet(s snippets.Snippet) {
	picker := w.snippets.picker
	if picker == nil {
		return
	}
	t := picker.tab
	mode := picker.mode
	w.closeSnippetPicker()
	w.applyPickedSnippet(t, s, mode)
}

func (w *Workbench) applyPickedSnippet(t *docTab, s snippets.Snippet, mode snippetPickMode) {
	if !w.hasTab(t) || !canInsertSnippetTab(t) {
		w.toast(locales.SnippetsUnavailable())
		return
	}
	if mode == snippetPickSurround && !tabHasNonEmptySelection(t) {
		w.toast(locales.SnippetsNeedSelection())
		return
	}

	st := t.st
	snap := st.Buffer.Snapshot()
	sel := st.Selection()
	low, high := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
	selected := snap.Slice(low, high)
	lowPos := snap.Pos(low)
	lineIndent := leadingIndent(snap.Line(lowPos.Line))
	headPos := snap.Pos(sel.Head)
	currentLine := snap.Line(headPos.Line)
	currentWord := wordAtOffset(currentLine, headPos.Col, editorWordRuneFunc(st.Buffer.Language()))

	includeClipboard := snippets.BodyUsesVariable(s.Body, "CLIPBOARD")
	vars := w.buildSnippetVars(t, headPos, currentLine, currentWord, selected, includeClipboard)
	tabSize, indentStyle := w.indentOf(t)
	expanded, parsed, ok := expandAndReindentSnippet(s.Body, vars, lineIndent, indentStyle == editor.IndentTabs, tabSize)

	if snippets.UsesSelection(s.Body) && len(st.Selections()) > 1 {
		st.SetSelections(sel)
	}
	if ok {
		if !st.InsertSnippet(parsed) {
			st.Insert(parsed.Text())
		}
		return
	}
	st.Insert(stripSnippetFallback(expanded))
}
