package app

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/minimap"
	"github.com/Licoy/huncrow/internal/theme"
)

const (
	minimapHoverDelay     = 300 * time.Millisecond
	minimapPreviewLines   = 9
	minimapMaxSyntaxLines = 20000
	minimapAsyncThreshold = 400
	// editorDefaultLineHeight is MyGo's line height, as a multiple of the
	// font size, when State.LineHeight is zero.
	editorDefaultLineHeight = 1.5
)

// minimapTrack holds the shared pointer interaction, viewport slider, and hover
// preview state for both the code editor minimap and the diff overview strip.
type minimapTrack struct {
	handle          ui.Handle
	geom            minimap.Geometry
	dragging        bool
	dragStartY      float64
	dragStartScroll float64
	hovering        bool
	hoverX, hoverY  float64
	hoverArmed      bool
	hoverDue        time.Time
	previewOpen     bool
	lastScrollY     float64
	hasScroll       bool
	lastVer         uint64
	hasVer          bool
}

func (tr *minimapTrack) resetHover() {
	tr.hovering = false
	tr.hoverArmed = false
	tr.previewOpen = false
}

func (tr *minimapTrack) handleInput(ev ui.InputEvent, now time.Time, getScroll func() float64, setScroll func(float64)) bool {
	switch ev.Kind {
	case ui.InputPointerDown:
		if ev.Button != 0 {
			return false
		}
		tr.previewOpen = false
		tr.hoverArmed = false
		y := float64(ev.Y)
		cur := getScroll()
		tr.geom.ScrollY = cur
		layout := tr.geom.Layout()
		if layout.SliderHeight > 0 && y >= layout.SliderTop && y <= layout.SliderTop+layout.SliderHeight {
			tr.dragStartScroll = cur
		} else {
			jump := tr.geom.ScrollToCenter(y)
			setScroll(jump)
			tr.dragStartScroll = jump
			tr.geom.ScrollY = jump
		}
		tr.dragging = true
		tr.dragStartY = y
		tr.lastScrollY = tr.dragStartScroll
		tr.hasScroll = true
		return true

	case ui.InputPointerMove:
		tr.hoverX = float64(ev.X)
		tr.hoverY = float64(ev.Y)
		if tr.dragging {
			dy := float64(ev.Y) - tr.dragStartY
			next := tr.geom.DragScroll(tr.dragStartScroll, dy)
			setScroll(next)
			tr.geom.ScrollY = next
			tr.lastScrollY = next
			tr.hasScroll = true
			return true
		}
		if !tr.previewOpen {
			at := ev.Time
			if at.IsZero() {
				at = now
			}
			tr.hoverDue = at.Add(minimapHoverDelay)
			tr.hoverArmed = true
		}
		return false

	case ui.InputPointerUp:
		if tr.dragging {
			tr.dragging = false
			return true
		}
		return false

	case ui.InputScroll:
		if ev.DY != 0 {
			tr.previewOpen = false
			tr.hoverArmed = false
			setScroll(getScroll() + float64(ev.DY))
			tr.lastScrollY = getScroll()
			tr.hasScroll = true
			return true
		}
		return false
	}
	return false
}

// trackPointer records where the pointer is over the track, as the build
// reads it (Element.PointerPosition, which rebuilds as the pointer moves),
// and restarts the hover delay when it moved while no preview shows.
func (tr *minimapTrack) trackPointer(x, y float32, over bool, now time.Time) {
	if !over || tr.dragging {
		return
	}
	nx, ny := float64(x), float64(y)
	if tr.hovering && nx == tr.hoverX && ny == tr.hoverY {
		return
	}
	tr.hoverX, tr.hoverY = nx, ny
	if !tr.previewOpen {
		tr.hoverDue = now.Add(minimapHoverDelay)
		tr.hoverArmed = true
	}
}

func (tr *minimapTrack) syncHover(c *ui.Context, hovered bool, scrollY float64, version uint64) {
	if !tr.dragging && tr.hasScroll && tr.lastScrollY != scrollY {
		tr.resetHover()
	}
	tr.lastScrollY = scrollY
	tr.hasScroll = true

	if tr.hasVer && tr.lastVer != version {
		tr.resetHover()
	}
	tr.lastVer = version
	tr.hasVer = true

	if !hovered || tr.dragging {
		tr.resetHover()
		return
	}
	now := c.Now()
	if !tr.hovering {
		tr.hovering = true
		tr.hoverArmed = true
		tr.hoverDue = now.Add(minimapHoverDelay)
	}
	if tr.hoverArmed && !tr.previewOpen {
		wait := tr.hoverDue.Sub(now)
		if wait <= 0 {
			tr.previewOpen = true
			tr.hoverArmed = false
		} else {
			c.After(wait)
		}
	}
}

func (tr *minimapTrack) sliderColor(p *theme.Palette, hovered bool) ui.Color {
	switch {
	case tr.dragging:
		return p.MinimapSliderDrag()
	case hovered:
		return p.MinimapSliderHover()
	default:
		return p.MinimapSlider()
	}
}

func (tr *minimapTrack) drawSlider(p *ui.Painter, r ui.Rect, pal *theme.Palette, layout minimap.Layout, hovered, showSlider bool) {
	if !showSlider || layout.SliderHeight <= 0 {
		return
	}
	p.Fill(ui.Rect{
		X: r.X,
		Y: r.Y + float32(layout.SliderTop),
		W: r.W,
		H: float32(layout.SliderHeight),
	}, tr.sliderColor(pal, hovered), 0)
}

// minimapPreviewSpec describes the hover code preview to render in the overlay
// for the current frame.
type minimapPreviewSpec struct {
	anchorBounds    ui.Rect
	hoverY          float64
	buf             *editor.Buffer
	targetLine      int
	tabSize         int
	lineBackgrounds []editor.LineBackground
}

// editorLineHeight returns the visual line height of st in DIPs.
func editorLineHeight(st *editor.State) float64 {
	size := float64(st.Font.Size)
	if size <= 0 {
		size = float64(theme.FontBody)
	}
	mult := float64(st.LineHeight)
	if mult <= 0 {
		mult = editorDefaultLineHeight
	}
	return size * mult
}

// previewWindowLines computes the start line and number of lines to display in
// the hover preview centered around targetLine.
func previewWindowLines(targetLine, totalLines, maxLines int) (start, count int) {
	if totalLines <= 0 || maxLines <= 0 {
		return 0, 0
	}
	count = min(maxLines, totalLines)
	targetLine = max(0, min(targetLine, totalLines-1))
	start = targetLine - count/2
	if start < 0 {
		start = 0
	}
	if start+count > totalLines {
		start = totalLines - count
	}
	return start, count
}

func (w *Workbench) minimapPreviewView(c *ui.Context, p *theme.Palette) {
	spec := w.minimapPreview
	if spec == nil || spec.buf == nil || w.menu.ctx || w.menu.id != "" || w.gitGutter != nil {
		return
	}
	startLine, lineCount := previewWindowLines(spec.targetLine, spec.buf.LineCount(), minimapPreviewLines)
	if lineCount <= 0 {
		return
	}
	if w.minimapPreviewSt == nil {
		w.minimapPreviewSt = &editor.State{}
	}
	st := w.minimapPreviewSt
	st.Buffer = spec.buf
	st.Font = w.codeFont()
	st.TabSize = spec.tabSize
	st.ReadOnly = true
	st.NoActiveLine = true
	st.NoFolding = true
	st.NoIndentGuides = true
	st.NoScrollbars = true
	st.NoPointerHover = true
	st.NoDefinitionClick = true
	st.NoDefinitionLink = true
	st.NoScrollPastEnd = true
	st.Whitespace = editor.WhitespaceNone
	st.LineNumbers = editor.LineNumbersOn
	edTheme := *w.editorThemeFor(p, spec.buf)
	edTheme.Background = p.Elev
	edTheme.ActiveLineNumber = edTheme.LineNumber
	st.Theme = &edTheme
	st.LineBackgrounds = spec.lineBackgrounds
	st.ScrollTo(startLine)

	winRect := w.rootHandle.Bounds(c)
	lineH := float32(editorLineHeight(st))
	contentH := float32(lineCount) * lineH
	panelH := contentH + 2*theme.MinimapPreviewPad + 2*theme.Hairline
	maxW := max(0, spec.anchorBounds.X-theme.MinimapPreviewGap-theme.Space8)
	panelW := min(theme.MinimapPreviewWidth, maxW)
	if panelW < theme.MinimapWidth {
		return
	}
	left := spec.anchorBounds.X - theme.MinimapPreviewGap - panelW
	top := spec.anchorBounds.Y + float32(spec.hoverY)
	maxTop := max(theme.Space8, winRect.H-panelH-theme.Space8)
	top = max(theme.Space8, min(top, maxTop))

	ui.Overlay(c, func() {
		panel := ui.Box(c.Key("minimap-hover-preview")).Absolute().
			Left(left).Top(top).Width(panelW).Height(panelH).
			Padding(theme.MinimapPreviewPad).Background(p.Elev).
			Radius(theme.RadiusM).Border(theme.Hairline, p.Line).
			Clip().PassThrough().IgnoreInput(true)
		theme.ShadowPopover.On(panel, p)
		panel.Children(func() {
			editor.View(c.Key("minimap-hover-editor"), st).Fill().PassThrough().IgnoreInput(true)
		})
	})
}
