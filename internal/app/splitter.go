package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/theme"
)

// Splitter is the hairline between two regions, which the pointer drags to
// resize one of them, *Value DIPs long, between Min and Max (Size). A double click
// puts it back at Reset; the arrow keys move it while it has the focus.
type Splitter struct {
	Value           *float32
	Min, Max, Reset float32
	// AutoSize is the last measured size of a content-sized region when
	// *Value is zero. Reset to zero to resume automatic sizing.
	AutoSize float32
	// Across lays the line across a column, between a region and the one
	// below it, for a height; otherwise it runs down a row, for a width.
	Across bool
	// Reverse grows the value as the pointer moves up or left, for a region
	// after the line, as the bottom panel.
	Reverse bool
	// Label names the splitter for assistive technology.
	Label string
}

// splitterOvershoot keys how far the pointer went past where the line
// stopped at Min or Max, so that coming back moves it only once the pointer
// is over it again.
type splitterOvershoot struct{}

// Build creates the splitter; give it a key with c.Key. It takes one DIP in
// the layout and a grip a few DIPs wide over the regions on either side.
func (s Splitter) Build(c *ui.Context) ui.Element {
	p := theme.Of(c)
	overlap := -(theme.SplitterGrip - theme.Hairline) / 2
	var e ui.Element
	if s.Across {
		e = ui.Column(c).Height(theme.SplitterGrip).Margin(overlap, 0).Cursor(ui.CursorResizeNS)
	} else {
		e = ui.Row(c).Width(theme.SplitterGrip).Margin(0, overlap).AlignItems(ui.Stretch).Cursor(ui.CursorResizeEW)
	}
	e.Justify(ui.Center).ZIndex(1).Shrink(0).Focusable().FocusRing(false).Role(ui.RoleSplitter).Label(s.Label)

	over := ui.Local(e, splitterOvershoot{}, func() float32 { return 0 })
	dx, dy, held := e.Dragged()
	switch {
	case e.DoubleClicked():
		// MyGo reports the second press while Dragged is already held.
		*s.Value, *over = s.Reset, 0
	case held:
		d := dx
		if s.Across {
			d = dy
		}
		if d == 0 {
			break // A press alone must not replace an automatic or clamped size.
		}
		if s.Reverse {
			d = -d
		}
		want := s.Size() + d + *over
		*s.Value = s.clamp(want)
		*over = want - *s.Value
	default:
		*over = 0
	}
	s.bindKeys(e, func(delta float32) { *s.Value = s.clamp(s.Size() + delta) })

	line := p.Line
	if held || e.Hovered() || e.FocusVisible() {
		line = p.Accent
	}
	e.Children(func() {
		l := ui.Box(c).Background(line)
		if s.Across {
			l.Height(theme.Hairline)
		} else {
			l.Width(theme.Hairline)
		}
	})
	return e
}

// bindKeys moves a focused divider along its resize axis.
func (s Splitter) bindKeys(e ui.Element, move func(float32)) {
	back, forth := ui.KeyLeft, ui.KeyRight
	if s.Across {
		back, forth = ui.KeyUp, ui.KeyDown
	}
	if s.Reverse {
		back, forth = forth, back
	}
	e.OnShortcut(0, back, func() { move(-theme.Space10) })
	e.OnShortcut(0, forth, func() { move(theme.Space10) })
}

// Size is the size the region shows at: *Value within Min and Max. Max
// may follow the window, so *Value keeps what the user chose for when there
// is room again.
func (s Splitter) Size() float32 {
	if *s.Value == 0 {
		return s.clamp(s.AutoSize)
	}
	return s.clamp(*s.Value)
}

func (s Splitter) clamp(v float32) float32 { return max(s.Min, min(v, s.Max)) }
