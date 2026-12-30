package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/theme"
)

// editMenuState tells whether the editing menu of a text field shows. The menu
// takes the focus, so a field that acts on losing it has to know.
type editMenuState struct {
	built bool // in the pass being built
	held  int  // passes left in which the focus may not be back yet
}

// beginPass starts a pass of the view; focused is whether the focus is in it.
// The field gets the focus back as the frame that closes the menu commits, and
// MyGo builds up to three passes a frame, so two may follow the menu's last.
func (s *editMenuState) beginPass(c *ui.Context, focused bool) {
	switch {
	case s.built:
		s.held = 2
	case focused:
		s.held = 0
	case s.held > 0:
		s.held--
		c.Services().Invalidate()
	}
	s.built = false
}

func (s *editMenuState) open() bool { return s.built || s.held > 0 }

// textInput, textInputBase and textAreaBase are the text fields of package ui
// with their editing menu drawn as the workbench's own menus.
func (w *Workbench) textInput(c *ui.Context, value *string) ui.Element {
	return withEditMenu(c, ui.TextInput(c, value), &w.editMenu)
}

func (w *Workbench) textInputBase(c *ui.Context, value *string) ui.Element {
	return withEditMenu(c, ui.TextInputBase(c, value), &w.editMenu)
}

func (w *Workbench) textAreaBase(c *ui.Context, value *string) ui.Element {
	return withEditMenu(c, ui.TextAreaBase(c, value), &w.editMenu)
}

// withEditMenu draws the editing menu of the text field in as popupMenu draws
// menus, and notes in s that it shows. s may be nil in modal dialogs, which
// keep the window behind them from taking the focus back.
func withEditMenu(c *ui.Context, in ui.Element, s *editMenuState) ui.Element {
	p := theme.Of(c)
	return in.PopoverMenu(func(m *ui.Menu) {
		if s != nil {
			s.built = true
		}
		m.EditItems()
	}, ui.PopoverMenuOptions{
		Panel: func(panel ui.Element) {
			panel.MinWidth(theme.MenuMinWidth).Padding(theme.Space4).Gap(theme.Space2).
				Background(p.Elev).Border(theme.Hairline, p.Line).Radius(theme.RadiusL).NoShadow()
			theme.ShadowPopover.On(panel, p)
		},
		Item: func(item ui.Element) {
			item.Height(theme.MenuRowHeight).Padding(0, theme.Space8).Radius(theme.RadiusS).FontSize(theme.FontUI)
			if item.Highlighted() {
				item.Background(p.Hover).TextColor(p.Text).Cursor(ui.CursorPointer)
			}
		},
	})
}
