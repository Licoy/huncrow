package app

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// Pill is a text segment with optional leading images and trailing count.
type Pill struct {
	Text   string
	Images []*ui.SVG
	Count  int
}

// Pills creates text segments choosing *selected among items, as the bottom
// panel's Terminal | Problems | Output: a click chooses one, as do the arrow
// keys while it has the focus. label names the group for assistive
// technology. Give it a key with c.Key.
func Pills(c *ui.Context, label string, selected *int, items []Pill) ui.Element {
	return pills(c, label, selected, items, false)
}

// PillsDisabled is Pills with an optional disabled state. When disabled is
// true, the track and all segments are disabled, suppress hover backgrounds,
// and use the default arrow cursor.
func PillsDisabled(c *ui.Context, label string, selected *int, items []Pill, disabled bool) ui.Element {
	return pills(c, label, selected, items, disabled)
}

func pills(c *ui.Context, label string, selected *int, items []Pill, disabled bool) ui.Element {
	p := theme.Of(c)
	parts := ui.SegmentedBase(c, selected, len(items))
	parts.Track.Label(label).Gap(theme.Space2).Padding(theme.Space2).
		Radius(theme.RadiusM).Background(p.Chrome).Border(theme.Hairline, p.Line)
	if disabled {
		parts.Track.Disabled(true).Cursor(ui.CursorDefault)
	}
	parts.Track.Children(func() {
		for i, it := range items {
			cursor := ui.CursorPointer
			if disabled {
				cursor = ui.CursorDefault
			}
			seg := parts.Segment(i).Height(theme.PillHeight).Padding(0, theme.Space10).Gap(theme.Space5).
				Radius(theme.RadiusS).Cursor(cursor).Label(it.Text)
			on := i == *selected
			color := p.Text2
			if !disabled && (seg.Hovered() || seg.Pressed()) {
				seg.Background(p.Hover)
			}
			if on {
				seg.Background(p.Select)
				color = p.AccentText
			}
			if it.Count > 0 {
				seg.Description(locales.ProblemCount(it.Count))
			}
			seg.Children(func() {
				for _, img := range it.Images {
					fileIconImage(c, img, color)
				}
				t := ui.Text(c, it.Text).FontSize(theme.FontSmall).TextColor(color).SingleLine()
				if on {
					t.FontWeight(theme.WeightSemibold)
				}
				if it.Count > 0 {
					ui.Text(c, strconv.Itoa(it.Count)).FontSize(theme.FontCount).
						FontWeight(theme.WeightSemibold).TextColor(p.Deleted).SingleLine()
				}
			})
		}
	})
	return parts.Track
}
