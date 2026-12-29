package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// Anchor to the active editor, choosing the side with more room and
// keeping the whole panel inside the pane even in a split.
func peekBounds(t *docTab) ui.Rect {
	b := t.editorBounds
	width := min(theme.PeekWidth, max(0, b.W-2*theme.Space8))
	height := min(theme.PeekHeight, max(0, b.H-2*theme.Space8))
	line := t.st.CursorPos().Line
	top := b.Y + float32(t.st.LineTop(line)-t.st.ScrollY())
	bottom := b.Y + float32(t.st.LineTop(line+1)-t.st.ScrollY())
	y := bottom + theme.Space4
	if y+height > b.Y+b.H-theme.Space8 && top-b.Y > b.Y+b.H-bottom {
		y = top - theme.Space4 - height
	}
	y = max(b.Y+theme.Space8, min(y, b.Y+b.H-theme.Space8-height))
	return ui.Rect{X: b.X + (b.W-width)/2, Y: y, W: width, H: height}
}

func (w *Workbench) peekView(c *ui.Context, p *theme.Palette) {
	d := &w.lsp.def
	if d.phase != defPeeking {
		return
	}
	if !w.lookupCurrent() {
		w.cancelDefinition()
		return
	}
	s := d.peek
	b := peekBounds(d.tab)
	title := locales.ActionEditorPeekDefinition()
	if d.kind == lookupPeekImplementation {
		title = locales.ActionEditorPeekImplementation()
	}
	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("lsp-peek")).Absolute().Left(b.X).Top(b.Y).Size(b.W, b.H).
			AlignItems(ui.Stretch).Background(p.Elev).Border(theme.Hairline, p.Line).
			Radius(theme.RadiusL).Clip().Role(ui.RoleDialog).Label(title)
		theme.ShadowPopover.On(panel, p)
		if panel.PressedOutside() {
			w.cancelDefinition()
			return
		}
		panel.Children(func() {
			w.peekHeader(c, p, title)
			ui.Box(c).Height(theme.Hairline).Shrink(0).Background(p.Line)
			w.peekContent(c, p)
		})
		switch {
		case panel.Shortcut(0, ui.KeyEscape):
			w.closePeek()
		case panel.Shortcut(0, ui.KeyEnter):
			w.jumpToPeek()
		case len(s.locs) > 1 && panel.Shortcut(0, ui.KeyUp):
			w.movePeek(-1)
		case len(s.locs) > 1 && panel.Shortcut(0, ui.KeyDown):
			w.movePeek(1)
		}
	})
}

func (w *Workbench) peekHeader(c *ui.Context, p *theme.Palette, title string) {
	s := w.lsp.def.peek
	path := s.locs[s.sel].Path
	ui.Row(c).AlignItems(ui.Center).Gap(theme.Space4).Padding(theme.Space4, theme.Space8).Shrink(0).Children(func() {
		ui.Text(c, title).SingleLine().FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).TextColor(p.Text)
		ui.Row(c).MinWidth(0).Grow(1).AlignItems(ui.Center).Children(func() {
			ui.Text(c, w.relPath(path)).SingleLine().FontSize(theme.FontSmall).TextColor(p.Text2).
				MinWidth(0).Tooltip(path)
			ui.Text(c, fmt.Sprintf(":%d", s.line)).SingleLine().FontSize(theme.FontSmall).TextColor(p.AccentText).Shrink(0)
		})
		if len(s.locs) > 1 {
			ui.Text(c, fmt.Sprintf("%d/%d", s.sel+1, len(s.locs))).FontSize(theme.FontCaption).TextColor(p.Text2).Shrink(0)
			IconButton{Icon: icons.ChevronUp, Label: locales.LspPeekPrevious()}.Build(c.Key("prev")).
				OnClick(func() { w.movePeek(-1) })
			IconButton{Icon: icons.ChevronDown, Label: locales.LspPeekNext()}.Build(c.Key("next")).
				OnClick(func() { w.movePeek(1) })
		}
		IconButton{Icon: icons.ExternalLink, Label: locales.LspPeekOpen(), Disabled: s.message != ""}.
			Build(c.Key("open")).OnClick(w.jumpToPeek)
		IconButton{Icon: icons.Close, Label: locales.ActionClose()}.Build(c.Key("close")).OnClick(w.closePeek)
	})
}

func (w *Workbench) peekContent(c *ui.Context, p *theme.Palette) {
	s := w.lsp.def.peek
	st := s.st
	if st == nil {
		ui.Row(c.Key("peek-status")).Grow(1).Center().Gap(theme.Space6).Padding(theme.Space8).
			Focusable().FocusRing(false).AutoFocus().Role(ui.RoleStatus).Children(func() {
			if s.message != "" {
				ui.Text(c, s.message).FontSize(theme.FontSmall).TextColor(p.Deleted).Tooltip(s.message)
				return
			}
			ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.Text2).Label(locales.LspPeekLoading())
			ui.Text(c, locales.LspPeekLoading()).FontSize(theme.FontSmall).TextColor(p.Text2)
		})
		return
	}
	st.Font = w.codeFont()
	st.Theme = w.editorThemeFor(p, st.Buffer)
	st.LineBackgrounds = []editor.LineBackground{{First: s.line - 1, Last: s.line - 1, Color: p.Select}}
	editor.View(c.Key("peek-editor"), st).Grow(1).MinHeight(0).MinWidth(0).AutoFocus()
}
