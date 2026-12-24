package app

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	// svgParseDelay is how long edits settle before the preview parses the
	// source again; svgResizeDelay how long a pane settles before the
	// preview draws the picture at its new size.
	svgParseDelay  = 150 * time.Millisecond
	svgResizeDelay = 100 * time.Millisecond
	// svgMaxSide and svgMaxPixels bound the bitmap a preview draws; past
	// them it draws smaller and the pane scales it up.
	svgMaxSide   = 4096
	svgMaxPixels = 12 << 20
)

// svgPreview is the preview of an SVG text tab: its source parsed, then
// drawn to a bitmap at the size the pane shows it, both off the UI thread.
type svgPreview struct {
	ver     uint64 // buffer version of the latest parse
	parsed  bool   // a parse has finished
	parsing bool
	gen     uint64 // of the parse in flight

	svg         *ui.SVG // the latest SVG that parsed, nil until one has
	seq         uint64  // bumps with svg
	w, h        float32 // its size
	unsupported string  // what it has that the preview leaves out
	err         error   // of the latest parse

	bmp     *ui.Bitmap
	have    svgRaster // what bmp shows
	want    svgRaster // what the pane needs
	drawing bool

	// room and scale are the pane's size and the display's scale where it
	// last painted.
	room  ui.Rect
	scale float32
}

// svgRaster is a bitmap of an SVG: the parse it is of, its pixels, and
// the color scheme and currentColor it is drawn in.
type svgRaster struct {
	seq  uint64
	w, h int
	dark bool
	text color.NRGBA
}

type svgParse struct {
	svg         *ui.SVG
	w, h        float32
	unsupported string
	err         error
}

var errSVGNoSize = errors.New("the SVG has no size")

func isSVGPath(name string) bool {
	return strings.EqualFold(path.Ext(strings.ReplaceAll(name, `\`, "/")), ".svg")
}

// isSVGTab reports whether t is an SVG open as text, which previews.
func isSVGTab(t *docTab) bool {
	return t != nil && t.kind == kindText && t.st != nil && isSVGPath(t.path)
}

// isPreviewTab reports whether t has the source, split and preview modes.
func isPreviewTab(t *docTab) bool {
	return isMarkdownTab(t) || isSVGTab(t) || isCSVTab(t)
}

// parseSVGPreview parses an SVG for the preview within document.CheckSVG's
// limits.
func parseSVGPreview(src string) (r svgParse) {
	defer func() {
		if rec := recover(); rec != nil {
			r = svgParse{err: fmt.Errorf("%v", rec)}
		}
	}()
	data := []byte(src)
	if err := document.CheckSVG(data); err != nil {
		return svgParse{err: err}
	}
	s, err := ui.ParseSVG(data)
	if err != nil {
		return svgParse{err: err}
	}
	w, h := s.Size()
	if !(w > 0 && h > 0) {
		return svgParse{err: errSVGNoSize}
	}
	return svgParse{svg: s, w: w, h: h, unsupported: strings.Join(s.Unsupported(), ", ")}
}

// svgFit returns where an SVG of w×h DIPs shows in room: centered, as
// large as fits, but at most theme.SVGPreviewMaxZoom times its own size.
func svgFit(room ui.Rect, w, h float32) ui.Rect {
	if !(w > 0 && h > 0 && room.W > 0 && room.H > 0) {
		return ui.Rect{}
	}
	z := min(room.W/w, room.H/h, theme.SVGPreviewMaxZoom)
	fw, fh := w*z, h*z
	return ui.Rect{X: room.X + (room.W-fw)/2, Y: room.Y + (room.H-fh)/2, W: fw, H: fh}
}

// svgPixels returns the bitmap size for a picture shown at w×h DIPs on a
// display of scale: its pixels there, within svgMaxSide and svgMaxPixels.
func svgPixels(w, h, scale float32) (int, int) {
	if scale <= 0 {
		scale = 1
	}
	pw, ph := float64(w*scale), float64(h*scale)
	if !(pw > 0 && ph > 0) {
		return 0, 0
	}
	k := min(1, svgMaxSide/pw, svgMaxSide/ph, math.Sqrt(svgMaxPixels/(pw*ph)))
	side := func(v float64) int { return min(max(int(math.Round(v*k)), 1), svgMaxSide) }
	return side(pw), side(ph)
}

// svgErrorText is the message of an error parsing an SVG for the user.
func svgErrorText(err error) string {
	if errors.Is(err, document.ErrSVGTooComplex) {
		return locales.SvgPreviewTooComplex()
	}
	return strings.TrimPrefix(err.Error(), "svg: ")
}

// syncSVGPreview parses t's source again once edits settle, when it
// changed since the latest parse. The first parse starts at once.
func (w *Workbench) syncSVGPreview(t *docTab) {
	s := &t.svg
	if s.parsing || s.parsed && s.ver == t.st.Buffer.Version() {
		return
	}
	s.parsing = true
	s.gen++
	gen := s.gen
	start := func() {
		if t.svg.gen != gen {
			return
		}
		if !w.hasTab(t) || !isSVGTab(t) {
			t.svg.parsing = false
			return
		}
		ver, src := t.st.Buffer.Version(), t.st.Buffer.String()
		go func() {
			r := parseSVGPreview(src)
			w.updateLive(func() {
				if t.svg.gen == gen {
					t.svg.applyParse(ver, r)
				}
			})
		}()
	}
	if !s.parsed {
		start()
		return
	}
	time.AfterFunc(svgParseDelay, func() { w.updateLive(start) })
}

func (s *svgPreview) applyParse(ver uint64, r svgParse) {
	s.parsing, s.parsed, s.ver, s.err = false, true, ver, r.err
	if r.err != nil {
		return
	}
	s.svg, s.w, s.h, s.unsupported = r.svg, r.w, r.h, r.unsupported
	s.seq++
}

// drawSVGPreview draws t's SVG to a bitmap as want says, unless its bitmap
// is that already or a drawing is under way; a new size waits for the pane
// to settle.
func (w *Workbench) drawSVGPreview(t *docTab, want svgRaster) {
	s := &t.svg
	s.want = want
	if s.drawing || s.have == want || s.svg == nil {
		return
	}
	s.drawing = true
	start := func() {
		if !w.hasTab(t) || t.svg.svg == nil {
			t.svg.drawing = false
			return
		}
		want := t.svg.want
		want.seq = t.svg.seq
		src := t.svg.svg.WithDark(want.dark)
		go func() {
			img := rasterizeSVG(src, want)
			w.updateLive(func() {
				t.svg.drawing = false
				t.svg.have = want
				if img != nil {
					t.svg.bmp = ui.NewBitmap(img)
				}
			})
		}()
	}
	if resize := s.bmp != nil && s.have.seq == want.seq && s.have.dark == want.dark && s.have.text == want.text; !resize {
		start()
		return
	}
	time.AfterFunc(svgResizeDelay, func() { w.updateLive(start) })
}

func rasterizeSVG(s *ui.SVG, r svgRaster) (img image.Image) {
	defer func() {
		if recover() != nil {
			img = nil
		}
	}()
	return s.Image(r.w, r.h, r.text)
}

// svgPreviewPane shows t's SVG in place of, or beside, its source.
func (w *Workbench) svgPreviewPane(c *ui.Context, p *theme.Palette, t *docTab, fullscreen bool) {
	s := &t.svg
	w.syncSVGPreview(t)
	id := strconv.Itoa(t.id)
	switch {
	case s.svg == nil && s.parsed && s.err != nil:
		w.svgPreviewNotice(c, p, t, fullscreen)
		return
	case s.svg == nil:
		ui.Box(c).Grow(1).MinHeight(0).MinWidth(0).Background(p.InsetFill())
		return
	}
	ui.Column(c).Grow(1).MinHeight(0).MinWidth(0).Background(p.InsetFill()).Children(func() {
		if s.err != nil {
			banner(c.Key("svg-stale-"+id), p, icons.Warning, p.Warning, locales.SvgPreviewStale(svgErrorText(s.err)), nil)
		}
		ui.Column(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Gap(theme.Space12).Padding(theme.Space24).Clip().
			Children(func() {
				w.svgCanvas(c, p, t)
				ui.Text(c, locales.ImageSize(int(math.Round(float64(s.w))), int(math.Round(float64(s.h))))).
					FontSize(theme.FontSmall).TextColor(p.Text3).TextAlign(ui.Center)
				if s.unsupported != "" {
					ui.Text(c, locales.SvgPreviewUnsupported(s.unsupported)).FontSize(theme.FontSmall).
						TextColor(p.Text3).TextAlign(ui.Center)
				}
			})
	})
}

// svgCanvas paints t's SVG bitmap fitted in the pane, and asks for a new
// bitmap when the pane, the display or the theme no longer match it.
func (w *Workbench) svgCanvas(c *ui.Context, p *theme.Palette, t *docTab) {
	s := &t.svg
	text := p.Text.SRGB()
	if fit := svgFit(ui.Rect{W: s.room.W, H: s.room.H}, s.w, s.h); fit.W > 0 {
		pw, ph := svgPixels(fit.W, fit.H, s.scale)
		w.drawSVGPreview(t, svgRaster{seq: s.seq, w: pw, h: ph, dark: p.Dark,
			text: color.NRGBA{R: text.R, G: text.G, B: text.B, A: text.A}})
	}
	bmp, sw, sh := s.bmp, s.w, s.h
	services := c.Services()
	ui.Box(c.Key("svg-canvas-" + strconv.Itoa(t.id))).Grow(1).MinHeight(0).MinWidth(0).
		Role(ui.RoleImage).Label(t.name()).
		Draw(func(pt *ui.Painter, r ui.Rect) {
			// The pane's size and scale come from painting: ask for another
			// pass to draw the bitmap they need.
			if sc := pt.Scale(); sc != s.scale || absFloat32(r.W-s.room.W) > 0.5 || absFloat32(r.H-s.room.H) > 0.5 {
				s.scale, s.room = sc, r
				services.Invalidate()
			}
			if bmp != nil {
				pt.Image(bmp, svgFit(r, sw, sh), ui.Contain)
			}
		})
}

// svgPreviewNotice is the page in place of an SVG preview when no version
// of the source has drawn.
func (w *Workbench) svgPreviewNotice(c *ui.Context, p *theme.Palette, t *docTab, fullscreen bool) {
	err := t.svg.err
	hint := locales.SvgPreviewTooComplex()
	if !errors.Is(err, document.ErrSVGTooComplex) {
		hint = locales.SvgPreviewInvalid(svgErrorText(err))
	}
	var actions func()
	if fullscreen {
		actions = func() {
			textButton(c.Key("svg-view-source-"+strconv.Itoa(t.id)), p, locales.ActionSvgViewSource(), buttonNormal).
				OnClick(func() { w.setMarkdownMode(t, mdModeEdit) })
		}
	}
	notice(c, p, icons.Image, locales.SvgPreviewFailedTitle(), hint, actions)
}

// svgSplitView shows t's source beside its preview.
func (w *Workbench) svgSplitView(c *ui.Context, p *theme.Palette, t *docTab) {
	if w.mdSplitPct <= 0 || w.mdSplitPct >= 100 {
		w.mdSplitPct = theme.MarkdownSplitDefault
	}
	ui.SplitPercent(
		c.Key("svg-split-"+strconv.Itoa(t.id)),
		&w.mdSplitPct,
		func() { w.codeEditorView(c, p, t, "editor-"+strconv.Itoa(t.id)) },
		func() { w.svgPreviewPane(c, p, t, false) },
	).SplitReset(theme.MarkdownSplitDefault).Grow(1).MinHeight(0)
}
