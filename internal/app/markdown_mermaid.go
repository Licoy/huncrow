package app

import (
	"container/list"
	"context"
	"errors"
	"math"

	"github.com/egoist/mygo/ui"
	mygomd "github.com/egoist/mygo/ui/markdown"
	"github.com/firede/limu/limumygo"
	"github.com/firede/limu/scene"

	"github.com/Licoy/huncrow/internal/fonts"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/mermaid"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	mermaidCacheLimit    = 64
	mermaidBlockCapLimit = 256
)

type mermaidBlockKey struct {
	scope string
	index int
}

type mermaidBlockState struct {
	showSource   bool
	cardHandle   ui.Handle
	layoutAsked  bool
	lastAvailW   float32
	lastWinW     float32
	lastWidthVer uint64
}

type mermaidLRUEntry[K comparable, V any] struct {
	key K
	val V
}

type mermaidLRU[K comparable, V any] struct {
	limit int
	items map[K]*list.Element
	order list.List
}

func (c *mermaidLRU[K, V]) get(key K) (V, bool) {
	if c.items == nil {
		var zero V
		return zero, false
	}
	el := c.items[key]
	if el == nil {
		var zero V
		return zero, false
	}
	c.order.MoveToFront(el)
	return el.Value.(mermaidLRUEntry[K, V]).val, true
}

func (c *mermaidLRU[K, V]) put(key K, val V) {
	if c.limit <= 0 {
		return
	}
	if c.items == nil {
		c.items = make(map[K]*list.Element)
	}
	if el := c.items[key]; el != nil {
		el.Value = mermaidLRUEntry[K, V]{key: key, val: val}
		c.order.MoveToFront(el)
		return
	}
	el := c.order.PushFront(mermaidLRUEntry[K, V]{key: key, val: val})
	c.items[key] = el
	for c.order.Len() > c.limit {
		last := c.order.Back()
		entry := last.Value.(mermaidLRUEntry[K, V])
		c.order.Remove(last)
		delete(c.items, entry.key)
	}
}

// mermaidState caches shared Mermaid fonts, last successful scenes per block,
// and per-block view state on the main UI thread.
type mermaidState struct {
	renderer *mermaid.Renderer
	fonts    *limumygo.Fonts
	last     mermaidLRU[mermaidBlockKey, *scene.Scene]
	blocks   mermaidLRU[mermaidBlockKey, *mermaidBlockState]
}

func (s *mermaidState) blockState(key mermaidBlockKey) *mermaidBlockState {
	if s.blocks.limit == 0 {
		s.blocks.limit = mermaidBlockCapLimit
	}
	if st, ok := s.blocks.get(key); ok {
		return st
	}
	st := &mermaidBlockState{}
	s.blocks.put(key, st)
	return st
}

func (s *mermaidState) lastScene(key mermaidBlockKey) *scene.Scene {
	sc, _ := s.last.get(key)
	return sc
}

func (s *mermaidState) putLastScene(key mermaidBlockKey, sc *scene.Scene) {
	if s.last.limit == 0 {
		s.last.limit = mermaidCacheLimit
	}
	s.last.put(key, sc)
}

func (w *Workbench) mermaidFonts() *limumygo.Fonts {
	if w.mdMermaid.fonts == nil {
		w.mdMermaid.fonts = limumygo.NewFonts("", fonts.Family)
	}
	return w.mdMermaid.fonts
}

func (w *Workbench) mermaidRenderer() *mermaid.Renderer {
	if w.mdMermaid.renderer == nil {
		ctx := w.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		w.mdMermaid.renderer = mermaid.NewRenderer(ctx, w.mermaidFonts())
	}
	return w.mdMermaid.renderer
}

func (w *Workbench) mermaidCodeBlocks(p *theme.Palette, scope string) map[string]func(*ui.Context, *mygomd.CodeBlockView) {
	if p == nil {
		p = theme.For(false)
	}
	return map[string]func(*ui.Context, *mygomd.CodeBlockView){
		"mermaid": func(c *ui.Context, b *mygomd.CodeBlockView) {
			w.mermaidCodeBlock(c, p, scope, b)
		},
	}
}

func (w *Workbench) mermaidCodeBlock(c *ui.Context, p *theme.Palette, scope string, b *mygomd.CodeBlockView) {
	if b.Open {
		mygomd.DefaultCodeBlock(c, b)
		return
	}

	blockKey := mermaidBlockKey{scope: scope, index: b.Index}
	block := w.mdMermaid.blockState(blockKey)
	src := b.Code()
	services := c.Services()

	winW, _ := c.Size()
	if winW > 0 && winW != block.lastWinW {
		if block.lastWinW != 0 {
			services.Invalidate()
		}
		block.lastWinW = winW
	}
	if w.mdWidthVer != block.lastWidthVer {
		block.lastWidthVer = w.mdWidthVer
		services.Invalidate()
	}

	cardW := block.cardHandle.Bounds(c).W
	availW := cardW - 2*theme.Hairline - 2*theme.Space12

	var (
		layoutMaxW  float64
		waitForSize bool
	)
	switch {
	case availW > 0:
		block.layoutAsked = false
		block.lastAvailW = availW
		layoutMaxW = mermaidLayoutMaxWidth(availW)
	case block.lastAvailW > 0:
		layoutMaxW = mermaidLayoutMaxWidth(block.lastAvailW)
	case !block.layoutAsked:
		block.layoutAsked = true
		waitForSize = true
		services.Invalidate()
	}

	var (
		diagram *scene.Scene
		err     error
	)
	if waitForSize {
		diagram = w.mdMermaid.lastScene(blockKey)
	} else {
		useUpdate := w.updateFn != nil || w.win != nil
		notify := func() {
			if useUpdate {
				w.update(func() {})
				return
			}
			services.Invalidate()
		}
		opts := mermaid.LayoutOptions{
			FontSize: float64(theme.MermaidFontSize),
			MaxWidth: layoutMaxW,
		}
		sc, renderErr, ready := w.mermaidRenderer().Get(src, opts, notify)
		switch {
		case !ready:
			diagram = w.mdMermaid.lastScene(blockKey)
		case renderErr != nil:
			err = renderErr
		case sc == nil || sc.Width <= 0 || sc.Height <= 0:
			err = &mermaid.Error{Kind: mermaid.ErrFailed, Msg: "empty Mermaid scene size"}
		default:
			diagram = sc
			w.mdMermaid.putLastScene(blockKey, diagram)
		}
	}

	showDiagram := err == nil && diagram != nil && !block.showSource

	card := ui.Column(c.Key("mermaid-card")).
		Direction(ui.LeftToRight).
		Background(p.InsetChrome()).
		Border(theme.Hairline, p.Line).
		Radius(theme.RadiusM).
		AlignSelf(ui.Stretch).
		MinWidth(0).
		Clip().
		Bind(&block.cardHandle)
	card.Role(ui.RoleGroup).Label(locales.MermaidCardLabel())

	card.Children(func() {
		w.mermaidCardHeader(c, p, b.Language, src, services, block, showDiagram, diagram != nil)
		if showDiagram {
			w.mermaidDiagramBody(c, p, services, diagram, availW)
			return
		}
		b.Body(c)
		if err != nil {
			w.mermaidErrorBar(c, p, b, err)
		}
	})
}

func (w *Workbench) mermaidCardHeader(
	c *ui.Context,
	p *theme.Palette,
	lang, src string,
	services ui.Services,
	block *mermaidBlockState,
	showDiagram, hasDiagram bool,
) {
	ui.Row(c.Key("mermaid-head")).
		AlignItems(ui.Center).
		Padding(theme.Space4, theme.Space8, theme.Space4, theme.Space12).
		Gap(theme.Space4).Children(func() {
		ui.Text(c, lang).
			FontSize(theme.FontSmall).
			TextColor(p.Text2).
			SingleLine().
			Unselectable()
		ui.Spacer(c)

		toggleIcon, toggleLabel := icons.Image, locales.MermaidShowDiagram()
		if showDiagram {
			toggleIcon, toggleLabel = icons.Code, locales.MermaidShowSource()
		}
		toggleDisabled := !showDiagram && !hasDiagram
		toggleBtn := IconButton{
			Icon:     toggleIcon,
			Label:    toggleLabel,
			Size:     Small,
			Disabled: toggleDisabled,
		}.Build(c.Key("mermaid-toggle"))
		if !toggleDisabled {
			nextShowSource := showDiagram
			toggleBtn.OnClick(func() {
				block.showSource = nextShowSource
			})
		}

		clipServices := services
		if clipServices == (ui.Services{}) {
			clipServices = w.services
		}
		IconButton{
			Icon:  icons.Copy,
			Label: locales.MermaidCopySource(),
			Size:  Small,
		}.Build(c.Key("mermaid-copy")).OnClick(func() {
			clipServices.WriteClipboard(src)
			w.toast(locales.MermaidCopied())
		})
	})
}

func (w *Workbench) mermaidDiagramView(
	c *ui.Context,
	p *theme.Palette,
	services ui.Services,
	diagram *scene.Scene,
	scale float64,
) {
	view := limumygo.View(c.Key("mermaid-view"), diagram, &limumygo.Options{
		Look:  theme.MermaidLook(p),
		Fonts: w.mermaidFonts(),
		Scale: scale,
	})
	if diagram.Title == "" {
		view.Label(locales.MermaidCardLabel())
	}
	view.Element().Shrink(0)
	if it := view.Clicked(); it != nil && it.Link != "" && ui.SafeToOpen(it.Link) {
		openServices := services
		if openServices == (ui.Services{}) {
			openServices = w.services
		}
		openServices.OpenURL(it.Link)
	}
}

func (w *Workbench) mermaidDiagramBody(
	c *ui.Context,
	p *theme.Palette,
	services ui.Services,
	diagram *scene.Scene,
	availW float32,
) {
	natW, natH := float32(diagram.Width), float32(diagram.Height)
	scale := 1.0
	needScroll := false
	if availW > 0 {
		var dispW float32
		dispW, _, needScroll = mermaidDiagramSize(natW, natH, availW)
		if natW > 0 && dispW > 0 {
			scale = float64(dispW / natW)
		}
	}

	if needScroll {
		ui.ScrollHorizontal(c.Key("mermaid-scroll")).AlignSelf(ui.Stretch).Children(func() {
			ui.Row(c.Key("mermaid-scroll-row")).
				Padding(theme.Space6, theme.Space12, theme.ScrollbarGutter, theme.Space12).
				Shrink(0).Children(func() {
				w.mermaidDiagramView(c, p, services, diagram, scale)
			})
		})
		return
	}

	ui.Row(c.Key("mermaid-wrap")).
		AlignSelf(ui.Stretch).
		Justify(ui.Center).
		Padding(theme.Space6, theme.Space12, theme.Space12, theme.Space12).Children(func() {
		w.mermaidDiagramView(c, p, services, diagram, scale)
	})
}

func (w *Workbench) mermaidErrorBar(c *ui.Context, p *theme.Palette, b *mygomd.CodeBlockView, err error) {
	msg, muted := mermaidErrorDisplay(b.SourceLine(), err)
	if msg == "" {
		return
	}
	row := ui.Row(c.Key("mermaid-error")).
		AlignSelf(ui.Stretch).
		Padding(theme.Space6, theme.Space12).
		Gap(theme.Space6).
		AlignItems(ui.Center).
		BorderWidth(theme.Hairline, 0, 0, 0).
		BorderColor(p.Line)
	fg := p.Deleted
	icon := icons.Error
	if muted {
		fg = p.Text2
		icon = icons.Info
	} else {
		row.Background(p.ErrSoft)
	}
	row.Children(func() {
		ui.Icon(c, icon).FontSize(theme.IconSmall).TextColor(fg).Shrink(0)
		ui.Text(c, msg).FontSize(theme.FontSmall).TextColor(fg).Grow(1).MinWidth(0)
	})
}

func mermaidLayoutMaxWidth(availW float32) float64 {
	if availW <= 0 {
		return 0
	}
	bucket := float64(theme.MermaidWidthBucket)
	q := math.Floor(float64(availW)/bucket) * bucket
	if q < bucket {
		return bucket
	}
	return q
}

func mermaidDiagramSize(natW, natH, availW float32) (dispW, dispH float32, scroll bool) {
	if natW <= 0 || natH <= 0 {
		return 0, 0, false
	}
	if availW <= 0 || natW <= availW {
		return natW, natH, false
	}
	scale := availW / natW
	if scale < theme.MermaidMinScale {
		dispW = natW * theme.MermaidMinScale
		dispH = natH * theme.MermaidMinScale
		return dispW, dispH, dispW > availW+theme.Hairline
	}
	return availW, natH * scale, false
}

func mermaidErrorDisplay(sourceLine int, err error) (msg string, muted bool) {
	if err == nil {
		return "", false
	}
	var mErr *mermaid.Error
	if errors.As(err, &mErr) {
		switch mErr.Kind {
		case mermaid.ErrSyntax:
			detail := mErr.Msg
			if detail == "" {
				detail = mErr.Error()
			}
			if mErr.Line > 0 {
				return locales.MermaidSyntaxErrorAt(sourceLine+mErr.Line, detail), false
			}
			return locales.MermaidSyntaxError(detail), false
		case mermaid.ErrUnsupported:
			return locales.MermaidUnsupported(), true
		case mermaid.ErrTooLarge:
			return locales.MermaidTooLarge(), false
		case mermaid.ErrFailed:
			detail := mErr.Msg
			if detail == "" {
				detail = mErr.Error()
			}
			return locales.MermaidFailed(detail), false
		}
	}
	return locales.MermaidFailed(err.Error()), false
}
