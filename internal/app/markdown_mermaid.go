package app

import (
	"container/list"
	"context"
	"crypto/sha256"
	"errors"

	"github.com/egoist/mygo/ui"
	mygomd "github.com/egoist/mygo/ui/markdown"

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

type mermaidSVGCacheKey struct {
	hash [sha256.Size]byte
	dark bool
}

type mermaidBlockState struct {
	showSource   bool
	cardHandle   ui.Handle
	layoutAsked  bool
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

// mermaidState caches parsed Mermaid SVGs, last successful diagrams per block,
// and per-block view state on the main UI thread.
type mermaidState struct {
	renderer *mermaid.Renderer
	svgs     mermaidLRU[mermaidSVGCacheKey, *ui.SVG]
	last     mermaidLRU[mermaidBlockKey, *ui.SVG]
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

func (s *mermaidState) lastSVG(key mermaidBlockKey) *ui.SVG {
	svg, _ := s.last.get(key)
	return svg
}

func (s *mermaidState) putLastSVG(key mermaidBlockKey, svg *ui.SVG) {
	if s.last.limit == 0 {
		s.last.limit = mermaidCacheLimit
	}
	s.last.put(key, svg)
}

func (s *mermaidState) parseSVG(data []byte, dark bool) (*ui.SVG, error) {
	if s.svgs.limit == 0 {
		s.svgs.limit = mermaidCacheLimit
	}
	key := mermaidSVGCacheKey{hash: sha256.Sum256(data), dark: dark}
	if cached, ok := s.svgs.get(key); ok {
		return cached, nil
	}
	parsed, err := ui.ParseSVG(data)
	if err != nil {
		return nil, err
	}
	styled := parsed.WithDark(dark)
	s.svgs.put(key, styled)
	return styled, nil
}

func (w *Workbench) mermaidRenderer() *mermaid.Renderer {
	if w.mdMermaid.renderer == nil {
		ctx := w.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		w.mdMermaid.renderer = mermaid.NewRenderer(ctx)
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
	style := theme.MermaidStyle(p)

	services := c.Services()
	useUpdate := w.updateFn != nil || w.win != nil
	notify := func() {
		if useUpdate {
			w.update(func() {})
			return
		}
		services.Invalidate()
	}

	svgData, err, ready := w.mermaidRenderer().Get(src, style, notify)
	var diagram *ui.SVG
	switch {
	case !ready:
		diagram = w.mdMermaid.lastSVG(blockKey)
	case err != nil:
		// Keep err so the card renders source + error line.
	default:
		var parseErr error
		diagram, parseErr = w.mdMermaid.parseSVG(svgData, p.Dark)
		if parseErr != nil {
			err = &mermaid.Error{Kind: mermaid.ErrFailed, Msg: parseErr.Error()}
		} else if nw, nh := diagram.Size(); nw <= 0 || nh <= 0 {
			diagram = nil
			err = &mermaid.Error{Kind: mermaid.ErrFailed, Msg: "empty Mermaid SVG size"}
		} else {
			w.mdMermaid.putLastSVG(blockKey, diagram)
		}
	}

	showDiagram := err == nil && diagram != nil && !block.showSource

	card := ui.Column(c.Key("mermaid-card")).
		Direction(ui.LeftToRight).
		Background(p.Chrome).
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
			w.mermaidDiagramBody(c, p, services, block, diagram)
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

func mermaidDiagramImage(c *ui.Context, p *theme.Palette, diagram *ui.SVG) ui.Element {
	return ui.Image(c, diagram).
		TextColor(p.Text).
		Label(locales.MermaidCardLabel())
}

func (w *Workbench) mermaidDiagramBody(
	c *ui.Context,
	p *theme.Palette,
	services ui.Services,
	block *mermaidBlockState,
	diagram *ui.SVG,
) {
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

	natW, natH := diagram.Size()
	cardW := block.cardHandle.Bounds(c).W
	availW := cardW - 2*theme.Hairline - 2*theme.Space12

	var dispW, dispH float32
	if availW > 0 {
		block.layoutAsked = false
		var needScroll bool
		dispW, dispH, needScroll = mermaidDiagramSize(natW, natH, availW)
		if needScroll {
			ui.ScrollHorizontal(c.Key("mermaid-scroll")).AlignSelf(ui.Stretch).Children(func() {
				ui.Row(c.Key("mermaid-scroll-row")).
					Padding(theme.Space6, theme.Space12, theme.ScrollbarGutter, theme.Space12).
					Shrink(0).Children(func() {
					mermaidDiagramImage(c, p, diagram).Size(dispW, dispH).Shrink(0)
				})
			})
			return
		}
	} else if !block.layoutAsked {
		block.layoutAsked = true
		services.Invalidate()
	}

	ui.Row(c.Key("mermaid-wrap")).
		AlignSelf(ui.Stretch).
		Justify(ui.Center).
		Padding(theme.Space6, theme.Space12, theme.Space12, theme.Space12).Children(func() {
		img := mermaidDiagramImage(c, p, diagram)
		if availW > 0 {
			img.Size(dispW, dispH).Shrink(0)
			return
		}
		img.MaxWidthPercent(100).
			AspectRatio(natW / natH).
			Fit(ui.ScaleDown)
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
