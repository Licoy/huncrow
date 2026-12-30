package app

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/vim"
	"github.com/Licoy/huncrow/locales"
)

// vimCommandBarState holds UI-only command bar draft state for one Workbench
// window and is accessed only on that workbench's UI goroutine.
type vimCommandBarState struct {
	promptID PromptID
	draft    string
}

func (s *vimCommandBarState) clearPrompt() {
	s.promptID = PromptID{}
	s.draft = ""
}

func isVimMessageDismissInput(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputText:
		return true
	case ui.InputKeyDown:
		return ev.Key != ui.KeyUnknown || ev.PhysicalKey != ui.KeyUnknown || ev.Code == ui.CodeUnknown
	default:
		return false
	}
}

// observeVimCommandInput consumes transient Vim messages on the next key or
// text input inside the active editor group.
func (w *Workbench) observeVimCommandInput(gi int, ev ui.InputEvent) {
	if !w.set.EditorVimMode || (w.splitOpen && gi != w.activeGroup) {
		return
	}
	if !isVimMessageDismissInput(ev) {
		return
	}
	t := w.activeTabIn(gi)
	if t == nil || t.vim == nil {
		return
	}
	t.vim.clearTransientMessage()
}

// vimCommandBarFor renders the Vim command/search prompt or message strip at
// the bottom of editor group gi. When neither a message nor a prompt draft is
// active, it renders nothing and occupies zero height.
func (w *Workbench) vimCommandBarFor(c *ui.Context, p *theme.Palette, gi int) {
	if !w.set.EditorVimMode || (w.splitOpen && gi != w.activeGroup) {
		return
	}
	w.syncVimActivity()
	t := w.activeTabIn(gi)
	if t == nil {
		w.vim.bar.clearPrompt()
		return
	}
	viewID := w.vimViewID(t)
	status := w.vimStatus(viewID)
	bar := &w.vim.bar
	if !status.Enabled || !status.Active {
		if t.vim != nil {
			t.vim.cancelPrompt()
		}
		bar.clearPrompt()
		return
	}

	// editor.View reveals a new caret after configureVimInput has run.
	// A distant jump can therefore leave the cached highlight window here.
	if v := t.vim; v.highlights != (vimHighlightKey{}) && v.highlightScroll != v.state.ScrollY() {
		v.configureSearchHighlights()
	}

	fontFamily := w.codeFont().Family
	gs := strconv.Itoa(gi)

	// Message takes precedence over a prompt draft. When a message replaces an
	// open or focused prompt input, cancel the draft and restore editor focus.
	if status.Message.Code != "" {
		v := t.vim
		wasPromptOpen := status.PromptKind != vim.PromptNone || bar.promptID != (PromptID{}) || (v != nil && v.prompt.Focused(c))
		if v != nil && v.viewID == viewID {
			v.cancelPrompt()
		}
		bar.clearPrompt()
		if wasPromptOpen && w.hasTab(t) && w.activeTab() == t && !w.hasModalOrOverlay() && !t.editorHandle.Focused(c) {
			w.focusControl(c, &t.editorHandle)
		}
		msgText := vimMessageText(status.Message)
		msgColor := vimMessageColor(status.Message.Severity, p)
		vimCommandMessageBar(c, p, gs, fontFamily, msgText, msgColor)
		return
	}

	if status.PromptKind != vim.PromptNone {
		if h := w.vimPromptHandle(status.PromptID); h != nil {
			needFocus := bar.promptID != status.PromptID
			if !needFocus && !h.Focused(c) && !w.vimPromptMenuOpen(t.vim) {
				w.cancelVimPrompt(status.PromptID)
				bar.clearPrompt()
				return
			}
			if needFocus {
				t.vim.beginSearchPreview()
				bar.promptID = status.PromptID
				bar.draft = status.PromptText
			}
			prefix, label := vimPromptAppearance(status.PromptKind)
			promptID := status.PromptID
			inputKey := "vim-prompt-" + strconv.FormatUint(promptID.View.instance, 10) + "-" + strconv.FormatUint(promptID.Generation, 10)

			ui.Row(c.Key("vim-command-bar-"+gs)).Height(theme.VimCommandBarHeight).Shrink(0).
				Padding(0, theme.Space12).Gap(theme.Space2).AlignItems(ui.Center).
				Background(p.FrameFill()).BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(p.Line).
				Children(func() {
					ui.Text(c, prefix).Font(fontFamily).FontSize(theme.FontCaption).TextColor(p.Text2).
						SingleLine().Shrink(0).KeepFocus()
					in := w.textInputBase(c.Key(inputKey), &bar.draft).Bind(h).
						Grow(1).MinWidth(0).
						Font(fontFamily).FontSize(theme.FontCaption).
						TextColor(p.Text).CaretColor(p.Accent).FocusRing(false).
						Label(label)
					if hint := t.vim.previewHint(); hint != "" {
						ui.Text(c, hint).Font(fontFamily).FontSize(theme.FontCaption).TextColor(p.Text2).
							SingleLine().Shrink(0).KeepFocus()
					}
					if needFocus {
						w.focusControl(c, h)
					}
					in.OnChange(func() {
						w.setVimPromptText(promptID, bar.draft)
					})
					in.OnSubmit(func() {
						if w.vimPromptHandle(promptID) == nil {
							return
						}
						w.setVimPromptText(promptID, bar.draft)
						w.submitVimPrompt(promptID)
						bar.clearPrompt()
						if w.hasTab(t) && w.activeTab() == t && !w.hasModalOrOverlay() {
							w.focusControl(c, &t.editorHandle)
						}
					})
					in.OnShortcut(0, ui.KeyEscape, func() {
						if w.vimPromptHandle(promptID) == nil {
							return
						}
						w.cancelVimPrompt(promptID)
						bar.clearPrompt()
						if w.hasTab(t) && w.activeTab() == t && !w.hasModalOrOverlay() {
							w.focusControl(c, &t.editorHandle)
						}
					})
					in.OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyBackspace && k.Mods == 0 && k.Text() == "" {
							if w.vimPromptHandle(promptID) == nil {
								return false
							}
							w.cancelVimPrompt(promptID)
							bar.clearPrompt()
							if w.hasTab(t) && w.activeTab() == t && !w.hasModalOrOverlay() {
								t.focusEditor = true
							}
							return true
						}
						return false
					})
				})
			return
		}
	}

	if status.PromptKind != vim.PromptNone && t.vim != nil && t.vim.viewID == viewID {
		t.vim.cancelPrompt()
	}
	bar.clearPrompt()
}

func vimCommandMessageBar(c *ui.Context, p *theme.Palette, gs, fontFamily, text string, color ui.Color) {
	ui.Row(c.Key("vim-command-bar-"+gs)).Height(theme.VimCommandBarHeight).Shrink(0).
		Padding(0, theme.Space12).AlignItems(ui.Center).
		Background(p.FrameFill()).BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(p.Line).
		Role(ui.RoleStatus).Clip().Children(func() {
		ui.Text(c, text).Font(fontFamily).FontSize(theme.FontCaption).TextColor(color).
			SingleLine().MinWidth(0).Shrink(1)
	})
}

func vimPromptAppearance(kind vim.PromptKind) (prefix, label string) {
	switch kind {
	case vim.PromptForward:
		return "/", locales.VimPromptSearchForwardLabel()
	case vim.PromptBackward:
		return "?", locales.VimPromptSearchBackwardLabel()
	default:
		return ":", locales.VimPromptExLabel()
	}
}

func vimMessageColor(sev vim.Severity, p *theme.Palette) ui.Color {
	switch sev {
	case vim.SeverityError:
		return p.Deleted
	case vim.SeverityWarning:
		return p.Warning
	default:
		return p.Text2
	}
}

func vimMessageText(msg vim.Message) string {
	arg := ""
	if len(msg.Args) > 0 {
		arg = msg.Args[0]
	}
	switch msg.Code {
	case vim.OptionValues:
		return arg
	case vim.UnknownCommand:
		if arg != "" {
			return locales.VimMsgUnknownCommandArg(arg)
		}
		return locales.VimMsgUnknownCommand()
	case vim.UnsupportedCount:
		if arg != "" {
			return locales.VimMsgUnsupportedCountArg(arg)
		}
		return locales.VimMsgUnsupportedCount()
	case vim.CountTooLarge:
		if arg != "" {
			return locales.VimMsgCountTooLargeArg(arg)
		}
		return locales.VimMsgCountTooLarge()
	case vim.UnsupportedArgument:
		if arg != "" {
			return locales.VimMsgUnsupportedArgumentArg(arg)
		}
		return locales.VimMsgUnsupportedArgument()
	case vim.NoPreviousCharFind:
		return locales.VimMsgNoPreviousCharFind()
	case vim.NoPreviousSearch:
		return locales.VimMsgNoPreviousSearch()
	case vim.ReadOnly:
		return locales.VimMsgReadOnly()
	case vim.Suspended:
		return locales.VimMsgSuspended()
	case vim.NotFound:
		if arg != "" {
			return locales.VimMsgNotFoundArg(arg)
		}
		return locales.VimMsgNotFound()
	case vim.Canceled:
		return locales.VimMsgCanceled()
	case vim.NoRegister:
		return locales.VimMsgNoRegister()
	case vim.InvalidRange:
		return locales.VimMsgInvalidRange()
	case vim.StaleSnapshot:
		return locales.VimMsgStaleSnapshot()
	case vim.EditTooLarge:
		return locales.VimMsgEditTooLarge()
	case vim.NoUndo:
		return locales.VimMsgNoUndo()
	case vim.NoRedo:
		return locales.VimMsgNoRedo()
	case vim.EditFailed:
		if arg != "" {
			return locales.VimMsgEditFailedArg(arg)
		}
		return locales.VimMsgEditFailed()
	case vim.ActionFailed:
		if arg != "" {
			return locales.VimMsgActionFailedArg(arg)
		}
		return locales.VimMsgActionFailed()
	case vim.NoMatch:
		return locales.VimMsgNoMatch()
	case VimMultipleSelections:
		return locales.VimMsgMultipleSelections()
	case vimViewportUnavailable:
		return locales.VimMsgViewportUnavailable()
	case vimMessageSaved:
		return locales.VimMessageSaved()
	case vimMessageSearchWrapBot:
		return locales.VimMessageSearchWrappedBottom()
	case vimMessageSearchWrapTop:
		return locales.VimMessageSearchWrappedTop()
	default:
		if arg != "" {
			return string(msg.Code) + ": " + arg
		}
		return string(msg.Code)
	}
}
