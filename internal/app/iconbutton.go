package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// ButtonSize is the size of an IconButton.
type ButtonSize int

// Button sizes.
const (
	// Small is the toolbars' 24 DIPs.
	Small ButtonSize = iota
	// Regular is the rail's button size, scaled by RailSize.
	Regular
	// Compact fits within tabs and menu search fields.
	Compact
)

// TooltipSide chooses which side of an anchor its tooltip opens on.
type TooltipSide uint8

// Tooltip placements.
const (
	// TooltipAuto opens above the anchor and flips below when opening above
	// would overlap the native title bar window controls.
	TooltipAuto TooltipSide = iota
	// TooltipEnd opens on the anchor's inline-end side (right in LTR, left
	// in RTL), used by the vertical activity rail.
	TooltipEnd
	// TooltipBottom opens below the anchor.
	TooltipBottom
)

// IconButton is a button showing only an icon. Every button of only an icon
// is one.
type IconButton struct {
	Icon *ui.SVG
	// Label names the button: its tooltip, with Keys, and its name for
	// assistive technology. It is required.
	Label string
	// Tooltip overrides the tooltip when it needs different text than Label.
	Tooltip string
	// TooltipSide selects where the tooltip attaches relative to the button.
	TooltipSide TooltipSide
	// Keys is the shortcut of the button's action, shown in its tooltip.
	Keys Shortcut
	// Description tells assistive technology more, as what Badge counts.
	Description string
	// On lights the icon in the accent; on the rail (Size Regular) it also
	// sits on the selection tint.
	On bool
	// Disabled dims the button, which takes no clicks.
	Disabled bool
	// Danger colors a destructive action.
	Danger bool
	// Quiet starts the icon fainter, as the rail's idle icons.
	Quiet    bool
	Size     ButtonSize
	RailSize theme.RailSize
	// Badge is a count shown over the button's top corner, "" for none.
	Badge string
	// Dot marks a status included in Label.
	Dot bool
	// Tint, when set, draws the icon in it, for buttons on a colored bar.
	Tint ui.Color
	// Framed gives the button a border, as high as a form's text
	// buttons, as the menu beside the commit button.
	Framed bool
	// Primary paints the button as a solid accent action button (e.g. AI Send).
	Primary bool
	// Round makes the button circular (RadiusFull).
	Round bool
}

// Build creates the button; give it a key with c.Key and an action with
// OnClick.
func (b IconButton) Build(c *ui.Context) ui.Element {
	if b.Label == "" {
		panic("app: IconButton needs a Label")
	}
	p := theme.Of(c)
	side, iconSize, radius := theme.IconButtonSmall, theme.IconSize, theme.RadiusS
	badgeTop, badgeRight := -theme.Space1, -theme.Space3
	switch b.Size {
	case Regular:
		m := theme.RailMetricsFor(b.RailSize)
		side, iconSize, radius = m.Button, m.Icon, m.Radius
		badgeTop, badgeRight = m.BadgeTop, m.BadgeRight
	case Compact:
		side, iconSize = theme.TabCloseSize, theme.IconSmall
	}
	if b.Primary {
		side, iconSize = theme.AISendButtonSize, theme.AISendIconSize
	}
	e := ui.ButtonBase(c).Size(side, side).Radius(radius).Shrink(0).Label(b.Label)
	if b.Round {
		e.Radius(theme.RadiusFull)
	}
	if b.Framed {
		e.Size(theme.CommitButtonH, theme.CommitButtonH).Radius(theme.RadiusM).Border(theme.Hairline, p.Line).
			Background(p.Base)
	}
	tip := b.Label
	if !b.Keys.IsZero() {
		tip = locales.TooltipWithShortcut(b.Label, b.Keys.Text)
		if b.Keys.Single {
			e.KeyShortcuts(b.Keys.Mods, b.Keys.Key)
		}
	}
	if b.Tooltip != "" {
		tip = b.Tooltip
	}
	attachTooltip(c, p, e, tip, b.TooltipSide)
	if b.Description != "" {
		e.Description(b.Description)
	}
	e.Disabled(b.Disabled)
	if !b.Disabled {
		e.Cursor(ui.CursorPointer)
	} else {
		e.Cursor(ui.CursorDefault)
	}

	idle, hot := p.Text2, p.Text
	if b.Quiet {
		idle, hot = p.Text3, p.Text2
	}
	if b.Danger {
		idle, hot = p.Deleted, p.Deleted
	}
	color := idle
	switch {
	case b.Primary:
		if b.Disabled {
			e.Background(p.Text.Alpha(theme.AIChipMutedAlpha))
			color = p.Text3
		} else {
			bg := p.Accent
			if e.Hovered() || e.Pressed() {
				bg = p.Hover.Over(p.Accent)
			}
			e.Background(bg)
			color = p.OnAccent
		}
	case b.Danger && b.Round:
		if b.Disabled {
			e.Opacity(theme.AIDisabledAlpha)
		} else {
			bg := p.Deleted.Alpha(theme.AIBannerBgAlpha)
			if e.Hovered() || e.Pressed() {
				bg = p.Deleted.Alpha(theme.AIBannerBorderAlpha)
			}
			e.Background(bg)
		}
	default:
		// The rail's current view sits on the selection tint, as list rows do.
		railOn := b.Size == Regular && b.On
		if railOn {
			e.Background(p.Select)
		}
		if !b.Disabled && (e.Hovered() || e.Pressed()) {
			hover := p.Hover
			if b.Framed {
				hover = hover.Over(p.Base)
			}
			if railOn {
				hover = hover.Over(p.Select)
			}
			e.Background(hover)
			color = hot
		}
		if b.On {
			color = p.AccentText
		}
		if b.Tint.A != 0 {
			color = b.Tint
		}
	}
	e.Children(func() {
		ui.Icon(c, b.Icon).FontSize(iconSize).TextColor(color)
		if b.Badge != "" {
			badge(c, p, b.Badge, b.Description, badgeTop, badgeRight)
		}
		if b.Dot {
			ui.Box(c).Absolute().Top(theme.Space2).Right(theme.Space2).
				Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).
				Background(p.Accent).Label(b.Label).PassThrough()
		}
	})
	return e
}

// badge draws a count over the top corner of the element being built, in
// the accent, ringed in the chrome it sits on.
func badge(c *ui.Context, p *theme.Palette, text, description string, top, right float32) {
	ui.Row(c).Absolute().Top(top).Right(right).
		MinWidth(theme.BadgeHeight).Height(theme.BadgeHeight).Padding(0, theme.Space3).Justify(ui.Center).
		Radius(theme.RadiusFull).Background(p.Accent).Shadow(0, 0, 0, theme.BadgeRing, p.Chrome).
		Label(description).PassThrough().Children(func() {
		ui.Text(c, text).FontSize(theme.FontBadge).FontWeight(theme.WeightBold).TextColor(p.OnAccent).SingleLine()
	})
}

// attachTooltip attaches a themed tooltip to anchor on side and sets anchor's
// accessible description to text. Callers that need a richer accessible
// description should call anchor.Description after attachTooltip.
func attachTooltip(c *ui.Context, p *theme.Palette, anchor ui.Element, text string, side TooltipSide) {
	if text == "" {
		return
	}
	anchor.Description(text)
	ui.TooltipBase(c, anchor, func(tip ui.Element) {
		winW, _ := c.Size()
		placement := resolveTooltipSide(side, c.TitleBar(), winW, anchor.Bounds())
		tip.MaxWidth(theme.TooltipMaxWidth).Padding(theme.Space5, theme.Space8).Radius(theme.RadiusS).
			Background(p.Text).TextColor(p.Base).FontSize(theme.FontSmall)
		theme.ShadowTooltip.On(tip, p)
		tip.Children(func() { ui.Text(c, text) })
		switch placement {
		case TooltipEnd:
			tip.AttachTo(anchor, ui.AnchorEnd, ui.AnchorStart).MarginStart(theme.Space10)
		case TooltipBottom:
			tip.AttachTo(anchor, ui.AnchorBottom, ui.AnchorTop).Margin(theme.Space6, 0, 0, 0)
		default:
			tip.AttachTo(anchor, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, theme.Space6, 0)
		}
	})
}

// resolveTooltipSide chooses the effective tooltip placement for an anchor,
// avoiding native window controls reported by bar when side is TooltipAuto.
func resolveTooltipSide(side TooltipSide, bar ui.TitleBar, winW float32, anchor ui.Rect) TooltipSide {
	if side != TooltipAuto {
		return side
	}
	if tooltipAboveOverlapsTitleBar(bar, winW, anchor) {
		return TooltipBottom
	}
	return TooltipAuto
}

// tooltipAboveOverlapsTitleBar reports whether a tooltip placed above anchor
// could intersect the native window control region (macOS traffic lights or
// Windows/Linux caption buttons) reported by bar.
func tooltipAboveOverlapsTitleBar(bar ui.TitleBar, winW float32, anchor ui.Rect) bool {
	if bar.Bottom <= 0 || (bar.Left <= 0 && bar.Right <= 0) {
		return false
	}
	if anchor.W <= 0 || anchor.H <= 0 {
		return false
	}
	if anchor.Y-theme.TooltipTopClearance >= bar.Bottom {
		return false
	}
	cx := anchor.X + anchor.W/2
	halfMax := theme.TooltipMaxWidth / 2
	if bar.Left > 0 && cx-halfMax < bar.Left {
		return true
	}
	if bar.Right > 0 && winW > 0 && cx+halfMax > winW-bar.Right {
		return true
	}
	return false
}
