package app

import (
	"container/list"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	mygomd "github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/Licoy/huncrow/internal/icons"
	mdpkg "github.com/Licoy/huncrow/internal/markdown"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const mdHTMLParseCacheLimit = 256

type mdHTMLParseEntry struct {
	raw  string
	frag mdpkg.HTMLFragment
}

type mdHTMLParseCache struct {
	items map[string]*list.Element
	order list.List
}

func (c *mdHTMLParseCache) parse(raw string) mdpkg.HTMLFragment {
	if c.items != nil {
		if el := c.items[raw]; el != nil {
			c.order.MoveToFront(el)
			return el.Value.(mdHTMLParseEntry).frag
		}
	}
	frag := mdpkg.ParseHTML(raw)
	if c.items == nil {
		c.items = make(map[string]*list.Element)
	}
	el := c.order.PushFront(mdHTMLParseEntry{raw: raw, frag: frag})
	c.items[raw] = el
	for c.order.Len() > mdHTMLParseCacheLimit {
		back := c.order.Back()
		ent := back.Value.(mdHTMLParseEntry)
		c.order.Remove(back)
		delete(c.items, ent.raw)
	}
	return frag
}

// mdImageLayout holds computed layout dimensions in DIPs (or percent) for one image.
type mdImageLayout struct {
	width     float32
	height    float32
	widthPct  float32
	maxWidth  float32
	maxHeight float32
	aspect    float32
}

// computeMarkdownImageLayout computes aspect-preserving DIP dimensions for an
// image from its HTML attributes, natural bitmap size, and optional max width.
func computeMarkdownImageLayout(node mdpkg.HTMLNode, natW, natH int, maxWLimit float32) mdImageLayout {
	var out mdImageLayout
	natAspect := float32(0)
	if natW > 0 && natH > 0 {
		natAspect = float32(natW) / float32(natH)
	}

	switch {
	case node.Width.Unit == mdpkg.HTMLUnitPercent && node.Width.Value > 0:
		out.widthPct = node.Width.Value
		if node.Height.Unit == mdpkg.HTMLUnitPx && node.Height.Value > 0 {
			out.height = node.Height.Value
		} else if natAspect > 0 {
			out.aspect = natAspect
		}
	case node.Width.Unit == mdpkg.HTMLUnitPx && node.Width.Value > 0 &&
		node.Height.Unit == mdpkg.HTMLUnitPx && node.Height.Value > 0:
		out.width = node.Width.Value
		out.aspect = node.Width.Value / node.Height.Value
	case node.Width.Unit == mdpkg.HTMLUnitPx && node.Width.Value > 0:
		out.width = node.Width.Value
		if natAspect > 0 {
			out.aspect = natAspect
		}
	case node.Height.Unit == mdpkg.HTMLUnitPx && node.Height.Value > 0:
		if natAspect > 0 {
			out.width = node.Height.Value * natAspect
			out.aspect = natAspect
		} else {
			out.height = node.Height.Value
		}
	default:
		if natW > 0 && natH > 0 {
			out.width = float32(natW)
			out.aspect = natAspect
		}
	}

	if node.MaxWidth.Unit == mdpkg.HTMLUnitPx && node.MaxWidth.Value > 0 {
		out.maxWidth = node.MaxWidth.Value
	}
	if maxWLimit > 0 && (out.maxWidth <= 0 || maxWLimit < out.maxWidth) {
		out.maxWidth = maxWLimit
	}
	if node.MaxHeight.Unit == mdpkg.HTMLUnitPx && node.MaxHeight.Value > 0 {
		out.maxHeight = node.MaxHeight.Value
	}
	return out
}

func (l mdImageLayout) applyTo(el ui.Element) {
	el.MaxWidthPercent(100)
	if l.widthPct > 0 {
		el.WidthPercent(l.widthPct)
	} else if l.width > 0 {
		el.Width(l.width)
	}
	if l.height > 0 && l.aspect <= 0 {
		el.Height(l.height)
	}
	if l.aspect > 0 {
		el.AspectRatio(l.aspect)
	}
	if l.maxWidth > 0 {
		el.MaxWidth(l.maxWidth)
	}
	if l.maxHeight > 0 {
		el.MaxHeight(l.maxHeight)
	}
}

// markdownPreviewDoc is what the preview shows of a Markdown source: its front
// matter, and the rest, with the front matter lines blanked so every line keeps
// its number, split into segments.
type markdownPreviewDoc struct {
	front    mdpkg.FrontMatter
	hasFront bool
	body     string
	split    mdpkg.SplitMarkdownResult
}

func (w *Workbench) markdownPreviewDoc(t *docTab, src string) markdownPreviewDoc {
	var bufVer uint64
	if t != nil && t.st != nil && t.st.Buffer != nil {
		bufVer = t.st.Buffer.Version()
	}
	if t != nil && t.mdSplitValid && t.mdSplitVer == bufVer && t.mdSplitLen == len(src) {
		return t.mdSplitRes
	}
	doc := markdownPreviewDoc{body: src}
	if doc.front, doc.hasFront = mdpkg.ParseFrontMatter(src); doc.hasFront {
		doc.body = doc.front.Blank(src)
	}
	doc.split = mdpkg.SplitMarkdownContainers(doc.body)
	if t != nil {
		t.mdSplitValid = true
		t.mdSplitVer = bufVer
		t.mdSplitLen = len(src)
		t.mdSplitRes = doc
	}
	return doc
}

// renderMarkdownDocument renders the Markdown preview for t: its front matter
// as a table, then the body, using a single mygomd.View on the fast path and a
// container segment tree when multiline HTML containers (<details>,
// <div align="center">, <figure>, etc.) are present.
func (w *Workbench) renderMarkdownDocument(c *ui.Context, p *theme.Palette, t *docTab, src string, opts *mygomd.Options) {
	doc := w.markdownPreviewDoc(t, src)
	if doc.hasFront {
		w.markdownFrontMatterView(c.Key("md-front-"+strconv.Itoa(t.id)), w.markdownTheme(p), doc.front)
	}
	split := doc.split
	if !split.HasContainers {
		mygomd.View(c.Key("md-view-"+strconv.Itoa(t.id)), doc.body, opts)
		return
	}

	th := w.markdownTheme(p)
	anchorLine := w.markdownAnchorTargetLine(t, doc.body)

	ui.Column(c.Key("md-seg-root-" + strconv.Itoa(t.id))).
		AlignItems(ui.Stretch).
		Selectable().
		Gap(th.FontSize * th.BlockSpacing).
		Children(func() {
			w.renderMarkdownSegments(c, p, t, th, split.Segments, split.LinkDefs, mdpkg.HTMLAlignNone, anchorLine, "r")
		})
}

func (w *Workbench) markdownAnchorTargetLine(t *docTab, src string) int {
	if t == nil || t.mdAnchor == "" {
		return 0
	}
	if line, ok := parseMarkdownLineAnchor(t.mdAnchor); ok {
		return line
	}
	var syms = t.structure.symbols
	if !(t.structure.source == structureSourceMarkdown && t.structure.hasResult &&
		t.st != nil && t.st.Buffer != nil && t.structure.version == t.st.Buffer.Version()) {
		// Fall back to parsing headings from src via existing resolver helper.
		doc := parser.Parse(src)
		if blk := w.resolveMarkdownAnchorBlock(t, doc, t.mdAnchor); blk > 0 && blk < doc.Len() {
			return 1 + strings.Count(src[:doc.Block(blk).Start], "\n")
		}
		return 0
	}
	return findSymbolLineByAnchor(syms, t.mdAnchor)
}

func (w *Workbench) renderMarkdownSegments(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	segs []mdpkg.MarkdownSegment,
	linkDefs string,
	align mdpkg.HTMLAlign,
	anchorLine int,
	prefix string,
) {
	for idx, seg := range segs {
		segKey := prefix + "-" + strconv.Itoa(idx)
		switch seg.Kind {
		case mdpkg.SegmentMarkdown:
			segSrc := seg.Source
			if linkDefs != "" && strings.TrimSpace(segSrc) != "" {
				segSrc = segSrc + "\n\n" + linkDefs
			}
			segOpts := w.markdownSegmentOptions(p, t, segKey, seg.StartLine, seg.EndLine, align, anchorLine)
			viewBox := ui.Column(c.Key("md-seg-wrap-" + segKey)).AlignItems(ui.Stretch)
			if align == mdpkg.HTMLAlignCenter {
				viewBox.AlignItems(ui.Center)
			} else if align == mdpkg.HTMLAlignRight {
				viewBox.AlignItems(ui.End)
			}
			viewBox.Children(func() {
				mygomd.View(c.Key("md-seg-"+strconv.Itoa(t.id)+"-"+segKey), segSrc, segOpts)
			})

		case mdpkg.SegmentHTMLContainer:
			effAlign := seg.Align
			if effAlign == mdpkg.HTMLAlignNone {
				effAlign = align
			}
			switch seg.ContainerKind {
			case mdpkg.HTMLDetails:
				w.renderMarkdownDetailsSegment(c, p, t, th, seg, linkDefs, effAlign, anchorLine, segKey)
			case mdpkg.HTMLFigure:
				figAlign := effAlign
				if figAlign == mdpkg.HTMLAlignNone {
					figAlign = mdpkg.HTMLAlignCenter
				}
				w.renderMarkdownContainerSegment(c, p, t, th, seg, linkDefs, figAlign, anchorLine, segKey)
			default:
				w.renderMarkdownContainerSegment(c, p, t, th, seg, linkDefs, effAlign, anchorLine, segKey)
			}
		}
	}
}

func (w *Workbench) renderMarkdownContainerSegment(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	seg mdpkg.MarkdownSegment,
	linkDefs string,
	align mdpkg.HTMLAlign,
	anchorLine int,
	segKey string,
) {
	col := ui.Column(c.Key("md-cont-" + segKey)).
		AlignItems(htmlAlignToUI(align)).
		Gap(th.FontSize * th.BlockSpacing)
	col.Children(func() {
		if len(seg.LeadNodes) > 0 {
			w.renderHTMLNodes(c.Key("lead"), p, t, th, seg.LeadNodes, align, 0)
		}
		if len(seg.Children) > 0 {
			w.renderMarkdownSegments(c, p, t, th, seg.Children, linkDefs, align, anchorLine, segKey)
		}
		if len(seg.TrailNodes) > 0 {
			w.renderHTMLNodes(c.Key("trail"), p, t, th, seg.TrailNodes, align, 0)
		}
	})
}

func (w *Workbench) markdownDetailsOpenPtr(t *docTab, key string, defaultOpen bool) *bool {
	if t == nil {
		v := defaultOpen
		return &v
	}
	if t.mdDetailsOpen == nil {
		t.mdDetailsOpen = make(map[string]*bool)
	}
	if ptr := t.mdDetailsOpen[key]; ptr != nil {
		return ptr
	}
	v := defaultOpen
	t.mdDetailsOpen[key] = &v
	return &v
}

func (w *Workbench) renderMarkdownDetailsSegment(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	seg mdpkg.MarkdownSegment,
	linkDefs string,
	align mdpkg.HTMLAlign,
	anchorLine int,
	segKey string,
) {
	detKey := "seg:" + segKey + ":" + strconv.Itoa(seg.StartLine)
	open := w.markdownDetailsOpenPtr(t, detKey, seg.Open)
	if anchorLine > 0 && anchorLine >= seg.StartLine && anchorLine <= seg.EndLine {
		*open = true
	}

	summaryText := htmlNodesPlainText(seg.Summary)
	if strings.TrimSpace(summaryText) == "" {
		summaryText = locales.MarkdownDetailsDefaultSummary()
	}

	ui.Column(c.Key("md-det-"+segKey)).
		AlignItems(ui.Stretch).
		Radius(theme.RadiusM).
		Background(p.InsetChrome()).
		Border(theme.Hairline, p.Line).
		Clip().
		Children(func() {
			col := ui.CollapsibleBase(c.Key("col"), open)
			tr := col.Trigger.
				AlignSelf(ui.Stretch).
				AlignItems(ui.Center).
				Padding(theme.Space8, theme.Space12).
				Gap(theme.Space6).
				Cursor(ui.CursorPointer).
				Label(summaryText)
			if tr.Hovered() || tr.Pressed() {
				tr.Background(p.Hover)
			}
			tr.Children(func() {
				chev := icons.ChevronRight
				if *open {
					chev = icons.ChevronDown
				}
				ui.Icon(c, chev).FontSize(theme.IconSmall).TextColor(p.Text2).Shrink(0)
				if len(seg.Summary) > 0 {
					w.renderHTMLInlineGroup(c.Key("sum"), p, t, th, seg.Summary, mdpkg.HTMLAlignLeft, 0, true)
				} else {
					ui.Text(c, summaryText).
						FontSize(th.FontSize).
						FontWeight(theme.WeightSemibold).
						TextColor(p.Text).
						MinWidth(0).Shrink(1)
				}
			})
			if panel := col.Panel(func() {
				ui.Column(c.Key("body")).
					AlignItems(ui.Stretch).
					Padding(theme.Space10, theme.Space12, theme.Space12, theme.MarkdownDetailsIndent).
					Gap(th.FontSize*th.BlockSpacing).
					Background(p.InsetFill()).
					BorderWidth(theme.Hairline, 0, 0, 0).
					BorderColor(p.Line).
					Children(func() {
						if len(seg.LeadNodes) > 0 {
							w.renderHTMLNodes(c.Key("lead"), p, t, th, seg.LeadNodes, align, 0)
						}
						if len(seg.Children) > 0 {
							w.renderMarkdownSegments(c, p, t, th, seg.Children, linkDefs, align, anchorLine, segKey)
						}
						if len(seg.TrailNodes) > 0 {
							w.renderHTMLNodes(c.Key("trail"), p, t, th, seg.TrailNodes, align, 0)
						}
					})
			}); panel.Valid() {
				panel.AlignSelf(ui.Stretch)
			}
		})
}

func (w *Workbench) markdownSegmentOptions(
	p *theme.Palette,
	t *docTab,
	segKey string,
	startLine, endLine int,
	align mdpkg.HTMLAlign,
	anchorLine int,
) *mygomd.Options {
	if t.mdSegOpts == nil || t.mdSegImageVer != w.mdImageVer {
		t.mdSegOpts = make(map[string]*mygomd.Options)
		t.mdSegImageVer = w.mdImageVer
	}
	opts := t.mdSegOpts[segKey]
	if opts == nil {
		opts = &mygomd.Options{ShareSelection: true}
		t.mdSegOpts[segKey] = opts
	}
	w.populateMarkdownOptions(opts, p, t, startLine, endLine, align, anchorLine, segKey)
	return opts
}

// renderMarkdownHTMLBlock is the mygomd.Options.HTML callback for raw HTML blocks.
func (w *Workbench) renderMarkdownHTMLBlock(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	raw string,
	defaultAlign mdpkg.HTMLAlign,
) {
	frag := w.mdHTMLCache.parse(raw)
	if !frag.Handled {
		ui.Text(c, raw).Font(th.CodeFont).FontSize(th.FontSize * th.CodeSize).TextColor(th.Muted)
		return
	}
	if frag.Empty {
		return
	}
	w.renderHTMLNodes(c, p, t, th, frag.Nodes, defaultAlign, 0)
}

// renderMarkdownCustomBlock is the mygomd.Options.Block callback. It handles:
//  1. Paragraphs containing inline HTML images/links/comments or linked/mixed Markdown images.
//  2. Headings/paragraphs inside aligned HTML containers (<div align="center">).
//  3. Markdown tables whose cells contain images or inline HTML images/links.
func (w *Workbench) renderMarkdownCustomBlock(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	d *parser.Document,
	i int,
	defaultAlign mdpkg.HTMLAlign,
) bool {
	b := d.Block(i)
	switch b.Kind {
	case parser.Paragraph:
		in := d.Inlines(i)
		if !paragraphNeedsCustomRender(in, defaultAlign) {
			return false
		}
		nodes := markdownInlinesToHTMLNodes(in)
		if len(nodes) == 0 {
			return true
		}
		w.renderHTMLNodes(c.Key("md-p-"+strconv.Itoa(i)), p, t, th, nodes, defaultAlign, 0)
		return true

	case parser.Heading:
		if defaultAlign == mdpkg.HTMLAlignNone {
			return false
		}
		in := d.Inlines(i)
		nodes := markdownInlinesToHTMLNodes(in)
		if len(nodes) == 0 {
			return false
		}
		w.renderHTMLHeading(c.Key("md-h-"+strconv.Itoa(i)), p, t, th, mdpkg.HTMLNode{
			Kind:     mdpkg.HTMLHeading,
			Level:    b.Level,
			Align:    defaultAlign,
			Children: nodes,
		}, defaultAlign, 0)
		return true

	case parser.Table:
		if !tableNeedsCustomRender(d, i) {
			return false
		}
		w.renderMarkdownCustomTable(c.Key("md-tbl-"+strconv.Itoa(i)), p, t, th, d, i)
		return true
	}
	return false
}

func paragraphNeedsCustomRender(in []parser.Inline, defaultAlign mdpkg.HTMLAlign) bool {
	if len(in) == 0 {
		return false
	}
	if defaultAlign != mdpkg.HTMLAlignNone {
		return true
	}
	for k := 0; k < len(in); k = in[k].Next {
		n := &in[k]
		switch n.Kind {
		case parser.HTML:
			if !isMyGoHandledInlineHTML(n.Text) {
				return true
			}
		case parser.Image:
			return true
		case parser.Link, parser.Emphasis, parser.Strong, parser.Strikethrough:
			if inlinesContainImageOrCustomHTML(in[k+1 : n.Next]) {
				return true
			}
		}
	}
	return false
}

func inlinesContainImageOrCustomHTML(in []parser.Inline) bool {
	for k := range in {
		switch in[k].Kind {
		case parser.Image:
			return true
		case parser.HTML:
			if !isMyGoHandledInlineHTML(in[k].Text) {
				return true
			}
		}
	}
	return false
}

func tableNeedsCustomRender(d *parser.Document, tableIdx int) bool {
	end := d.Block(tableIdx).Next
	for r := tableIdx + 1; r < end; r = d.Block(r).Next {
		rEnd := d.Block(r).Next
		for cell := r + 1; cell < rEnd; cell = d.Block(cell).Next {
			if inlinesContainImageOrCustomHTML(d.Inlines(cell)) {
				return true
			}
		}
	}
	return false
}

func isMyGoHandledInlineHTML(tag string) bool {
	t := strings.ToLower(strings.Trim(tag, "<>/ \t\n\r"))
	if i := strings.IndexAny(t, " \t\n\r"); i >= 0 {
		t = t[:i]
	}
	switch t {
	case "br", "b", "strong", "i", "em", "u", "ins", "s", "del", "strike", "code", "kbd", "samp", "mark", "sub", "sup", "small":
		return true
	default:
		return false
	}
}

// markdownInlinesToHTMLNodes translates a MyGo parser.Inline slice into
// internal/markdown.HTMLNode items so inline HTML (<img>, <a href>, <!-- -->)
// and Markdown syntax (links, images, emphasis, code) render cohesively.
func markdownInlinesToHTMLNodes(in []parser.Inline) []mdpkg.HTMLNode {
	var conv func(from, to int) []mdpkg.HTMLNode
	conv = func(from, to int) []mdpkg.HTMLNode {
		type openAnchor struct {
			href, title string
			children    []mdpkg.HTMLNode
		}
		var (
			root    []mdpkg.HTMLNode
			anchors []openAnchor
			styles  []mdpkg.HTMLInlineFormat
		)
		emit := func(node mdpkg.HTMLNode) {
			wrapped := node
			for s := len(styles) - 1; s >= 0; s-- {
				wrapped = mdpkg.HTMLNode{
					Kind:     mdpkg.HTMLInlineStyle,
					Format:   styles[s],
					Children: []mdpkg.HTMLNode{wrapped},
				}
			}
			if len(anchors) > 0 {
				top := &anchors[len(anchors)-1]
				top.children = append(top.children, wrapped)
				return
			}
			root = append(root, wrapped)
		}

		for k := from; k < to; k = in[k].Next {
			n := &in[k]
			switch n.Kind {
			case parser.Text, parser.Mention, parser.Reference:
				if n.Text != "" {
					emit(mdpkg.HTMLNode{Kind: mdpkg.HTMLText, Text: n.Text})
				}
			case parser.SoftBreak:
				emit(mdpkg.HTMLNode{Kind: mdpkg.HTMLText, Text: " "})
			case parser.LineBreak:
				emit(mdpkg.HTMLNode{Kind: mdpkg.HTMLBreak})
			case parser.Code:
				emit(mdpkg.HTMLNode{
					Kind:     mdpkg.HTMLInlineStyle,
					Format:   mdpkg.HTMLFormatCode,
					Children: []mdpkg.HTMLNode{{Kind: mdpkg.HTMLText, Text: n.Text}},
				})
			case parser.Math:
				emit(mdpkg.HTMLNode{
					Kind:     mdpkg.HTMLInlineStyle,
					Format:   mdpkg.HTMLFormatCode,
					Children: []mdpkg.HTMLNode{{Kind: mdpkg.HTMLText, Text: n.Text}},
				})
			case parser.Emphasis:
				emit(mdpkg.HTMLNode{Kind: mdpkg.HTMLInlineStyle, Format: mdpkg.HTMLFormatItalic, Children: conv(k+1, n.Next)})
			case parser.Strong:
				emit(mdpkg.HTMLNode{Kind: mdpkg.HTMLInlineStyle, Format: mdpkg.HTMLFormatStrong, Children: conv(k+1, n.Next)})
			case parser.Strikethrough:
				emit(mdpkg.HTMLNode{Kind: mdpkg.HTMLInlineStyle, Format: mdpkg.HTMLFormatStrike, Children: conv(k+1, n.Next)})
			case parser.Link:
				children := conv(k+1, n.Next)
				if len(children) == 0 && n.Dest != "" {
					children = []mdpkg.HTMLNode{{Kind: mdpkg.HTMLText, Text: n.Dest}}
				}
				emit(mdpkg.HTMLNode{Kind: mdpkg.HTMLLink, URL: n.Dest, Title: n.Title, Children: children})
			case parser.Image:
				alt := parser.PlainText(in[k+1 : n.Next])
				emit(mdpkg.HTMLNode{
					Kind:  mdpkg.HTMLImage,
					URL:   n.Dest,
					Alt:   alt,
					Title: n.Title,
					Theme: detectMarkdownImageTheme(n.Dest),
				})
			case parser.FootnoteRef:
				emit(mdpkg.HTMLNode{
					Kind:     mdpkg.HTMLInlineStyle,
					Format:   mdpkg.HTMLFormatSup,
					Children: []mdpkg.HTMLNode{{Kind: mdpkg.HTMLText, Text: "[" + n.Text + "]"}},
				})
			case parser.HTML:
				if mdpkg.IsHTMLComment(n.Text) {
					continue
				}
				if img, ok := mdpkg.ParseInlineHTMLImage(n.Text); ok {
					emit(img)
					continue
				}
				if href, title, ok := mdpkg.ParseInlineHTMLAnchorStart(n.Text); ok {
					anchors = append(anchors, openAnchor{href: href, title: title})
					continue
				}
				if mdpkg.IsInlineHTMLAnchorEnd(n.Text) && len(anchors) > 0 {
					top := anchors[len(anchors)-1]
					anchors = anchors[:len(anchors)-1]
					var node mdpkg.HTMLNode
					if top.href != "" {
						node = mdpkg.HTMLNode{Kind: mdpkg.HTMLLink, URL: top.href, Title: top.title, Children: top.children}
						if len(anchors) > 0 {
							anchors[len(anchors)-1].children = append(anchors[len(anchors)-1].children, node)
						} else {
							root = append(root, node)
						}
					} else {
						for _, ch := range top.children {
							if len(anchors) > 0 {
								anchors[len(anchors)-1].children = append(anchors[len(anchors)-1].children, ch)
							} else {
								root = append(root, ch)
							}
						}
					}
					continue
				}
				if fmtKind, closing, isBr, handled := parseInlineStyleTag(n.Text); handled {
					if isBr {
						emit(mdpkg.HTMLNode{Kind: mdpkg.HTMLBreak})
					} else if closing {
						for s := len(styles) - 1; s >= 0; s-- {
							if styles[s] == fmtKind {
								styles = append(styles[:s], styles[s+1:]...)
								break
							}
						}
					} else if !strings.HasSuffix(strings.TrimSpace(n.Text), "/>") {
						styles = append(styles, fmtKind)
					}
					continue
				}
				if isTransparentInlineTag(n.Text) {
					continue
				}
				// Try fragment parse for complete self-contained inline HTML (e.g. <picture>...).
				if frag := mdpkg.ParseHTML(n.Text); frag.Handled {
					for _, fn := range frag.Nodes {
						emit(fn)
					}
					continue
				}
				emit(mdpkg.HTMLNode{Kind: mdpkg.HTMLText, Text: n.Text})
			}
		}

		// Close any unclosed <a> tags cleanly.
		for len(anchors) > 0 {
			top := anchors[len(anchors)-1]
			anchors = anchors[:len(anchors)-1]
			if top.href != "" && len(top.children) > 0 {
				node := mdpkg.HTMLNode{Kind: mdpkg.HTMLLink, URL: top.href, Title: top.title, Children: top.children}
				if len(anchors) > 0 {
					anchors[len(anchors)-1].children = append(anchors[len(anchors)-1].children, node)
				} else {
					root = append(root, node)
				}
			} else {
				for _, ch := range top.children {
					if len(anchors) > 0 {
						anchors[len(anchors)-1].children = append(anchors[len(anchors)-1].children, ch)
					} else {
						root = append(root, ch)
					}
				}
			}
		}
		return root
	}
	return conv(0, len(in))
}

func detectMarkdownImageTheme(dest string) mdpkg.HTMLThemeMode {
	lower := strings.ToLower(strings.TrimSpace(dest))
	switch {
	case strings.HasSuffix(lower, "#gh-dark-mode-only"):
		return mdpkg.HTMLThemeDark
	case strings.HasSuffix(lower, "#gh-light-mode-only"):
		return mdpkg.HTMLThemeLight
	default:
		return mdpkg.HTMLThemeAny
	}
}

func parseInlineStyleTag(tag string) (format mdpkg.HTMLInlineFormat, closing, isBr, handled bool) {
	trimmed := strings.TrimSpace(tag)
	closing = strings.HasPrefix(trimmed, "</")
	t := strings.ToLower(strings.Trim(trimmed, "<>/ \t\n\r"))
	if i := strings.IndexAny(t, " \t\n\r"); i >= 0 {
		t = t[:i]
	}
	switch t {
	case "br":
		return mdpkg.HTMLFormatNone, closing, true, true
	case "b", "strong":
		return mdpkg.HTMLFormatStrong, closing, false, true
	case "i", "em":
		return mdpkg.HTMLFormatItalic, closing, false, true
	case "code", "samp":
		return mdpkg.HTMLFormatCode, closing, false, true
	case "kbd":
		return mdpkg.HTMLFormatKbd, closing, false, true
	case "s", "del", "strike":
		return mdpkg.HTMLFormatStrike, closing, false, true
	case "u", "ins":
		return mdpkg.HTMLFormatUnderline, closing, false, true
	case "mark":
		return mdpkg.HTMLFormatMark, closing, false, true
	case "sub":
		return mdpkg.HTMLFormatSub, closing, false, true
	case "sup":
		return mdpkg.HTMLFormatSup, closing, false, true
	case "small":
		return mdpkg.HTMLFormatSmall, closing, false, true
	default:
		return mdpkg.HTMLFormatNone, false, false, false
	}
}

func isTransparentInlineTag(tag string) bool {
	t := strings.ToLower(strings.Trim(strings.TrimSpace(tag), "<>/ \t\n\r"))
	if i := strings.IndexAny(t, " \t\n\r"); i >= 0 {
		t = t[:i]
	}
	switch t {
	case "span", "font", "picture", "source", "abbr", "cite", "time", "wbr":
		return true
	default:
		return false
	}
}

func (w *Workbench) renderMarkdownCustomTable(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	d *parser.Document,
	tableIdx int,
) {
	b := d.Block(tableIdx)
	cols := len(b.Align)
	if cols == 0 {
		return
	}
	padX, padY := th.FontSize*th.TableCellPadding[0], th.FontSize*th.TableCellPadding[1]

	ui.ScrollHorizontal(c).AlignSelf(ui.Stretch).Children(func() {
		grid := ui.Column(c.Key("grid")).
			Border(theme.Hairline, th.TableBorder).
			Radius(theme.RadiusS).
			Clip().
			Shrink(0).
			Role(ui.RoleTable)
		grid.Children(func() {
			rowNum := 0
			for r := tableIdx + 1; r < b.Next; r = d.Block(r).Next {
				row := d.Block(r)
				rowEl := ui.Row(c.Key("r-" + strconv.Itoa(rowNum))).Role(ui.RoleRow).AlignItems(ui.Stretch)
				if row.Header {
					rowEl.Background(th.TableHeader)
				} else if rowNum%2 == 1 && th.TableStripe.A > 0 {
					rowEl.Background(th.TableStripe)
				}
				if rowNum > 0 {
					rowEl.BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(th.TableBorder)
				}
				isHeader := row.Header
				rowEl.Children(func() {
					colIdx := 0
					for cell := r + 1; cell < row.Next && colIdx < cols; cell = d.Block(cell).Next {
						role := ui.RoleCell
						if isHeader {
							role = ui.RoleColumnHeader
						}
						cellAlign := mdpkg.HTMLAlignLeft
						switch b.Align[colIdx] {
						case parser.AlignCenter:
							cellAlign = mdpkg.HTMLAlignCenter
						case parser.AlignRight:
							cellAlign = mdpkg.HTMLAlignRight
						}
						box := ui.Column(c.Key("c-"+strconv.Itoa(colIdx))).
							Padding(padY, padX).
							MinWidth(theme.MarkdownImagePlaceholderW).
							MaxWidth(theme.MarkdownTableImageMaxW + 2*padX).
							AlignItems(htmlAlignToUI(cellAlign)).
							Role(role)
						if colIdx > 0 {
							box.BorderWidth(0, 0, 0, theme.Hairline).BorderColor(th.TableBorder)
						}
						nodes := markdownInlinesToHTMLNodes(d.Inlines(cell))
						if isHeader && len(nodes) > 0 {
							nodes = []mdpkg.HTMLNode{{
								Kind:     mdpkg.HTMLInlineStyle,
								Format:   mdpkg.HTMLFormatStrong,
								Children: nodes,
							}}
						}
						box.Children(func() {
							w.renderHTMLNodes(c, p, t, th, nodes, cellAlign, theme.MarkdownTableImageMaxW)
						})
						colIdx++
					}
				})
				rowNum++
			}
		})
	})
}

// renderHTMLNodes renders a slice of safe HTMLNode items, batching consecutive
// inline nodes together and spacing block nodes consistently with the Markdown theme.
func (w *Workbench) renderHTMLNodes(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	nodes []mdpkg.HTMLNode,
	align mdpkg.HTMLAlign,
	maxImgW float32,
) {
	if len(nodes) == 0 {
		return
	}
	blockGap := th.FontSize * th.BlockSpacing
	itemIdx := 0
	for i := 0; i < len(nodes); {
		if !nodes[i].IsBlock() {
			j := i + 1
			for j < len(nodes) && !nodes[j].IsBlock() {
				j++
			}
			group := nodes[i:j]
			if !isAllBlankText(group) {
				box := ui.Column(c.Key("ig-" + strconv.Itoa(itemIdx))).AlignItems(ui.Stretch)
				if itemIdx > 0 {
					box.Margin(blockGap, 0, 0, 0)
				}
				box.Children(func() {
					w.renderHTMLInlineGroup(c, p, t, th, group, align, maxImgW, false)
				})
				itemIdx++
			}
			i = j
			continue
		}

		n := nodes[i]
		key := c.Key("blk-" + strconv.Itoa(itemIdx))
		el := w.renderHTMLBlockNode(key, p, t, th, n, align, maxImgW)
		if el.Valid() && itemIdx > 0 {
			el.Margin(blockGap, 0, 0, 0)
		}
		itemIdx++
		i++
	}
}

func (w *Workbench) renderHTMLBlockNode(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	n mdpkg.HTMLNode,
	parentAlign mdpkg.HTMLAlign,
	maxImgW float32,
) ui.Element {
	align := n.Align
	if align == mdpkg.HTMLAlignNone {
		align = parentAlign
	}

	switch n.Kind {
	case mdpkg.HTMLRule:
		return ui.Box(c).Height(theme.MarkdownRuleHeight).Background(th.Rule).AlignSelf(ui.Stretch).Margin(theme.Space4, 0)

	case mdpkg.HTMLHeading:
		return w.renderHTMLHeading(c, p, t, th, n, align, maxImgW)

	case mdpkg.HTMLParagraph, mdpkg.HTMLContainer:
		box := ui.Column(c).AlignItems(ui.Stretch)
		box.Children(func() {
			w.renderHTMLNodes(c, p, t, th, n.Children, align, maxImgW)
		})
		return box

	case mdpkg.HTMLQuote:
		q := ui.Column(c).
			BorderStartWidth(th.QuoteBarWidth).
			BorderColor(th.QuoteBar).
			PaddingStart(th.FontSize * 0.85).
			TextColor(th.QuoteText).
			AlignItems(ui.Stretch)
		q.Children(func() {
			w.renderHTMLNodes(c, p, t, th, n.Children, align, maxImgW)
		})
		return q

	case mdpkg.HTMLList:
		col := ui.Column(c).Role(ui.RoleList).Gap(th.FontSize * th.ItemSpacing)
		col.Children(func() {
			num := n.Start
			if num <= 0 {
				num = 1
			}
			indent := th.FontSize * th.ListIndent
			for idx, item := range n.Children {
				row := ui.Row(c.Key("li-" + strconv.Itoa(idx))).AlignItems(ui.Start).Role(ui.RoleListItem)
				marker := "•"
				if n.Ordered {
					marker = strconv.Itoa(num) + "."
				}
				num++
				row.Children(func() {
					ui.Text(c, marker).TextColor(th.Muted).Width(indent).Shrink(0).TextAlign(ui.Center).Unselectable()
					ui.Column(c).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
						w.renderHTMLNodes(c, p, t, th, item.Children, align, maxImgW)
					})
				})
			}
		})
		return col

	case mdpkg.HTMLListItem:
		box := ui.Column(c).AlignItems(ui.Stretch)
		box.Children(func() {
			w.renderHTMLNodes(c, p, t, th, n.Children, align, maxImgW)
		})
		return box

	case mdpkg.HTMLDetails:
		summaryText := htmlNodesPlainText(n.Summary)
		if strings.TrimSpace(summaryText) == "" {
			summaryText = locales.MarkdownDetailsDefaultSummary()
		}
		open := w.markdownDetailsOpenPtr(t, "inline:"+summaryText, n.Open)
		card := ui.Column(c).
			AlignItems(ui.Stretch).
			Radius(theme.RadiusM).
			Background(p.InsetChrome()).
			Border(theme.Hairline, p.Line).
			Clip()
		card.Children(func() {
			col := ui.CollapsibleBase(c.Key("col"), open)
			tr := col.Trigger.
				AlignSelf(ui.Stretch).
				AlignItems(ui.Center).
				Padding(theme.Space8, theme.Space12).
				Gap(theme.Space6).
				Cursor(ui.CursorPointer).
				Label(summaryText)
			if tr.Hovered() || tr.Pressed() {
				tr.Background(p.Hover)
			}
			tr.Children(func() {
				chev := icons.ChevronRight
				if *open {
					chev = icons.ChevronDown
				}
				ui.Icon(c, chev).FontSize(theme.IconSmall).TextColor(p.Text2).Shrink(0)
				if len(n.Summary) > 0 {
					w.renderHTMLInlineGroup(c.Key("sum"), p, t, th, n.Summary, mdpkg.HTMLAlignLeft, 0, true)
				} else {
					ui.Text(c, summaryText).FontSize(th.FontSize).FontWeight(theme.WeightSemibold).TextColor(p.Text).MinWidth(0).Shrink(1)
				}
			})
			if panel := col.Panel(func() {
				ui.Column(c.Key("body")).
					AlignItems(ui.Stretch).
					Padding(theme.Space10, theme.Space12, theme.Space12, theme.MarkdownDetailsIndent).
					Background(p.InsetFill()).
					BorderWidth(theme.Hairline, 0, 0, 0).
					BorderColor(p.Line).
					Children(func() {
						w.renderHTMLNodes(c, p, t, th, n.Children, align, maxImgW)
					})
			}); panel.Valid() {
				panel.AlignSelf(ui.Stretch)
			}
		})
		return card

	case mdpkg.HTMLFigure:
		figAlign := align
		if figAlign == mdpkg.HTMLAlignNone {
			figAlign = mdpkg.HTMLAlignCenter
		}
		box := ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space6)
		box.Children(func() {
			w.renderHTMLNodes(c, p, t, th, n.Children, figAlign, maxImgW)
		})
		return box

	case mdpkg.HTMLFigCaption:
		capAlign := align
		if capAlign == mdpkg.HTMLAlignNone {
			capAlign = mdpkg.HTMLAlignCenter
		}
		box := ui.Column(c).AlignItems(htmlAlignToUI(capAlign))
		box.Children(func() {
			capTheme := *th
			capTheme.FontSize = th.FontSize * theme.MarkdownSmallTextScale
			capTheme.Text = th.Muted
			w.renderHTMLInlineGroup(c, p, t, &capTheme, n.Children, capAlign, maxImgW, false)
		})
		return box

	case mdpkg.HTMLTable:
		return w.renderHTMLTable(c, p, t, th, n)
	}
	return ui.Element{}
}

func (w *Workbench) renderHTMLHeading(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	n mdpkg.HTMLNode,
	align mdpkg.HTMLAlign,
	maxImgW float32,
) ui.Element {
	level := min(max(n.Level, 1), 6)
	hs := th.Headings[level-1]
	hTheme := *th
	hTheme.FontSize = th.FontSize * hs.Size
	if hs.Color.A > 0 {
		hTheme.Text = hs.Color
	}
	box := ui.Column(c).AlignItems(ui.Stretch).Role(ui.RoleHeading).Level(level)
	if hs.Rule {
		box.BorderWidth(0, 0, theme.Hairline, 0).BorderColor(th.Rule).Padding(0, 0, th.FontSize*0.3, 0)
	}
	box.Children(func() {
		w.renderHTMLInlineGroup(c, p, t, &hTheme, n.Children, align, maxImgW, hs.Weight >= theme.WeightSemibold)
	})
	return box
}

func (w *Workbench) renderHTMLTable(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	n mdpkg.HTMLNode,
) ui.Element {
	padX, padY := th.FontSize*th.TableCellPadding[0], th.FontSize*th.TableCellPadding[1]
	scroll := ui.ScrollHorizontal(c).AlignSelf(ui.Stretch)
	scroll.Children(func() {
		grid := ui.Column(c.Key("grid")).
			Border(theme.Hairline, th.TableBorder).
			Radius(theme.RadiusS).
			Clip().
			Shrink(0).
			Role(ui.RoleTable)
		grid.Children(func() {
			for rIdx, row := range n.Children {
				if row.Kind != mdpkg.HTMLTableRow {
					continue
				}
				allHeader := len(row.Children) > 0
				for _, cell := range row.Children {
					if !cell.Header {
						allHeader = false
						break
					}
				}
				rowEl := ui.Row(c.Key("r-" + strconv.Itoa(rIdx))).Role(ui.RoleRow).AlignItems(ui.Stretch)
				if allHeader {
					rowEl.Background(th.TableHeader)
				} else if rIdx%2 == 1 && th.TableStripe.A > 0 {
					rowEl.Background(th.TableStripe)
				}
				if rIdx > 0 {
					rowEl.BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(th.TableBorder)
				}
				rowEl.Children(func() {
					for cIdx, cell := range row.Children {
						if cell.Kind != mdpkg.HTMLTableCell {
							continue
						}
						role := ui.RoleCell
						if cell.Header {
							role = ui.RoleColumnHeader
						}
						cellAlign := cell.Align
						if cellAlign == mdpkg.HTMLAlignNone {
							cellAlign = mdpkg.HTMLAlignLeft
						}
						box := ui.Column(c.Key("c-"+strconv.Itoa(cIdx))).
							Padding(padY, padX).
							MinWidth(theme.MarkdownImagePlaceholderW).
							MaxWidth(theme.MarkdownTableImageMaxW + 2*padX).
							AlignItems(htmlAlignToUI(cellAlign)).
							Role(role)
						if cIdx > 0 {
							box.BorderWidth(0, 0, 0, theme.Hairline).BorderColor(th.TableBorder)
						}
						children := cell.Children
						if cell.Header && len(children) > 0 {
							children = []mdpkg.HTMLNode{{
								Kind:     mdpkg.HTMLInlineStyle,
								Format:   mdpkg.HTMLFormatStrong,
								Children: children,
							}}
						}
						box.Children(func() {
							w.renderHTMLNodes(c, p, t, th, children, cellAlign, theme.MarkdownTableImageMaxW)
						})
					}
				})
			}
		})
	})
	return scroll
}

// inlineImageItem represents an image (optionally wrapped in a link).
type inlineImageItem struct {
	img       mdpkg.HTMLNode
	linkURL   string
	linkTitle string
}

// renderHTMLInlineGroup renders a run of inline HTML/Markdown nodes.
// Pure image collections (including linked badges) render in a wrapping Row;
// pure text/links render as native RichText; mixed runs render cohesively
// without dropping images or links.
func (w *Workbench) renderHTMLInlineGroup(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	nodes []mdpkg.HTMLNode,
	align mdpkg.HTMLAlign,
	maxImgW float32,
	defaultBold bool,
) {
	if len(nodes) == 0 {
		return
	}

	// Fast path 1: pure images / linked images (for example GitHub screenshots or README badge rows).
	if imgs, ok := extractOnlyImages(nodes); ok {
		w.renderMarkdownImageRow(c, p, t, th, imgs, align, maxImgW)
		return
	}

	// Fast path 2: no images at all -> render as native RichText + Links.
	if !nodesContainImage(nodes) {
		w.renderHTMLRichParagraph(c, p, t, th, nodes, align, defaultBold)
		return
	}

	// Mixed text and images: split into lines on <br> and render inline segments in a wrapping Row.
	lines := splitNodesOnBreak(nodes)
	col := ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space6)
	col.Children(func() {
		for li, line := range lines {
			if len(line) == 0 || isAllBlankText(line) {
				continue
			}
			if imgs, ok := extractOnlyImages(line); ok {
				w.renderMarkdownImageRow(c.Key("imgline-"+strconv.Itoa(li)), p, t, th, imgs, align, maxImgW)
				continue
			}
			row := ui.Row(c.Key("mix-" + strconv.Itoa(li))).
				Wrap().
				AlignItems(ui.Center).
				Justify(htmlAlignToUI(align)).
				Gap(theme.Space6)
			row.Children(func() {
				w.renderMixedInlineNodes(c, p, t, th, line, align, maxImgW, defaultBold, "", "")
			})
		}
	})
}

func (w *Workbench) renderMixedInlineNodes(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	nodes []mdpkg.HTMLNode,
	align mdpkg.HTMLAlign,
	maxImgW float32,
	defaultBold bool,
	linkURL, linkTitle string,
) {
	var textBuf []mdpkg.HTMLNode
	segIdx := 0
	flushText := func() {
		if len(textBuf) == 0 || isAllBlankText(textBuf) {
			textBuf = nil
			return
		}
		run := textBuf
		textBuf = nil
		if linkURL != "" {
			run = []mdpkg.HTMLNode{{Kind: mdpkg.HTMLLink, URL: linkURL, Title: linkTitle, Children: run}}
		}
		w.renderHTMLRichParagraph(c.Key("txt-"+strconv.Itoa(segIdx)), p, t, th, run, align, defaultBold)
		segIdx++
	}

	for _, n := range nodes {
		switch n.Kind {
		case mdpkg.HTMLImage:
			flushText()
			w.renderMarkdownImage(c.Key("img-"+strconv.Itoa(segIdx)), p, t, th, inlineImageItem{
				img:       n,
				linkURL:   linkURL,
				linkTitle: linkTitle,
			}, maxImgW)
			segIdx++
		case mdpkg.HTMLLink:
			if nodesContainImage(n.Children) {
				flushText()
				w.renderMixedInlineNodes(c.Key("lnk-"+strconv.Itoa(segIdx)), p, t, th, n.Children, align, maxImgW, defaultBold, n.URL, n.Title)
				segIdx++
			} else {
				textBuf = append(textBuf, n)
			}
		case mdpkg.HTMLInlineStyle:
			if nodesContainImage(n.Children) {
				flushText()
				w.renderMixedInlineNodes(c.Key("st-"+strconv.Itoa(segIdx)), p, t, th, n.Children, align, maxImgW, defaultBold || n.Format == mdpkg.HTMLFormatStrong, linkURL, linkTitle)
				segIdx++
			} else {
				textBuf = append(textBuf, n)
			}
		default:
			textBuf = append(textBuf, n)
		}
	}
	flushText()
}

func (w *Workbench) renderMarkdownImageRow(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	items []inlineImageItem,
	align mdpkg.HTMLAlign,
	maxImgW float32,
) {
	// Filter hidden theme-specific images (#gh-dark-mode-only / #gh-light-mode-only) first.
	var visible []inlineImageItem
	for _, it := range items {
		if _, ok := it.img.ResolveImageForTheme(p.Dark); ok {
			visible = append(visible, it)
		}
	}
	if len(visible) == 0 {
		return
	}
	row := ui.Row(c).
		Wrap().
		Gap(theme.Space8).
		AlignItems(ui.Center).
		AlignSelf(ui.Stretch).
		Justify(htmlAlignToUI(align))
	row.Children(func() {
		for idx, it := range visible {
			w.renderMarkdownImage(c.Key("img-"+strconv.Itoa(idx)), p, t, th, it, maxImgW)
		}
	})
}

func (w *Workbench) renderMarkdownImage(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	it inlineImageItem,
	maxImgW float32,
) {
	src, visible := it.img.ResolveImageForTheme(p.Dark)
	if !visible || src == "" {
		return
	}
	services := c.Services()
	useUpdate := w.updateFn != nil || w.win != nil
	notify := func() {
		if useUpdate {
			w.updateLive(func() {})
			return
		}
		if services != (ui.Services{}) {
			services.Invalidate()
		}
	}
	var docPath string
	if t != nil {
		docPath = t.path
	}
	snap, imgKey := w.mdImages.request(w, w.ws, docPath, p, src, notify)

	alt := strings.TrimSpace(it.img.Alt)
	accessLabel := alt
	if accessLabel == "" {
		accessLabel = locales.MarkdownImagePreviewLabel()
	}
	tip := strings.TrimSpace(it.linkTitle)
	if tip == "" {
		tip = strings.TrimSpace(it.img.Title)
	}
	if tip == "" && it.linkURL != "" {
		tip = it.linkURL
	}

	switch snap.state {
	case mdImageReady:
		img := ui.Image(c, snap.src).
			Radius(theme.MarkdownImageRadius).
			Role(ui.RoleImage).
			Label(accessLabel).
			Cursor(ui.CursorPointer)
		layout := computeMarkdownImageLayout(it.img, snap.w, snap.h, maxImgW)
		layout.applyTo(img)
		if tip != "" {
			img.Tooltip(tip)
		}
		if it.linkURL != "" {
			target := it.linkURL
			tab := t
			img.OnClick(func() {
				w.handleMarkdownLink(tab, target)
			})
		} else {
			imgSrc, imgAlt, imgTitle, bmp, bw, bh := src, alt, it.img.Title, snap.src, snap.w, snap.h
			img.OnClick(func() {
				w.openMarkdownImageLightbox(imgSrc, imgAlt, imgTitle, bmp, bw, bh)
			})
		}
		w.attachMarkdownImageContextMenu(img, src, alt, it.img.Title, snap.src, snap.w, snap.h, imgKey, services)

	case mdImageLoading:
		ph := ui.Row(c).
			Center().
			Gap(theme.Space6).
			Padding(theme.Space8, theme.Space12).
			Radius(theme.MarkdownImageRadius).
			Background(p.InsetChrome()).
			Border(theme.Hairline, p.Line).
			MaxWidthPercent(100).
			Role(ui.RoleImage).
			Label(alt)
		applyPlaceholderDimensions(ph, it.img, maxImgW)
		ph.Children(func() {
			ui.Spinner(c).Size(theme.AISpinnerSize, theme.AISpinnerSize).TextColor(p.Text3).Label(locales.MarkdownImageLoading())
			label := alt
			if label == "" {
				label = locales.MarkdownImageLoading()
			}
			ui.Text(c, label).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(1).MinWidth(0)
		})

	case mdImageBlocked:
		msg := markdownImageErrorMessage(snap.err)
		card := ui.Row(c).
			AlignItems(ui.Center).
			Gap(theme.Space6).
			Padding(theme.Space6, theme.Space10).
			Radius(theme.MarkdownImageRadius).
			Background(p.InsetChrome()).
			Border(theme.Hairline, p.Line).
			MaxWidth(theme.MarkdownImageErrorMaxW).
			Role(ui.RoleGroup).
			Label(accessLabel).
			Tooltip(src)
		card.Children(func() {
			ui.Icon(c, icons.ShieldAlert).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
			text := msg
			if alt != "" {
				text = alt + " · " + msg
			}
			ui.Text(c, text).FontSize(theme.FontSmall).TextColor(p.Text2).SingleLine().Shrink(1).MinWidth(0)
			kind, resolved := mdpkg.ResolveAsset(docPath, src)
			if kind == mdpkg.AssetRemote && ui.SafeToOpen(resolved) {
				openURL := resolved
				IconButton{
					Icon:  icons.ExternalLink,
					Label: locales.MarkdownImageOpenExternal(),
					Size:  Small,
				}.Build(c.Key("open-ext")).OnClick(func() {
					if services != (ui.Services{}) {
						services.OpenURL(openURL)
					} else {
						w.services.OpenURL(openURL)
					}
				})
			}
		})

	default: // mdImageFailed
		msg := markdownImageErrorMessage(snap.err)
		detail := msg
		if snap.err != nil {
			detail = msg + "\n" + src
		}
		card := ui.Row(c).
			AlignItems(ui.Center).
			Gap(theme.Space6).
			Padding(theme.Space6, theme.Space10).
			Radius(theme.MarkdownImageRadius).
			Background(p.InsetChrome()).
			Border(theme.Hairline, p.Line).
			MaxWidth(theme.MarkdownImageErrorMaxW).
			Role(ui.RoleGroup).
			Label(accessLabel).
			Tooltip(detail)
		card.Children(func() {
			ui.Icon(c, icons.Image).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
			text := msg
			if alt != "" {
				text = alt + " · " + msg
			}
			ui.Text(c, text).FontSize(theme.FontSmall).TextColor(p.Text2).SingleLine().Shrink(1).MinWidth(0)
			retryKey := imgKey
			IconButton{
				Icon:  icons.Refresh,
				Label: locales.MarkdownImageRetry(),
				Size:  Small,
			}.Build(c.Key("retry")).OnClick(func() {
				w.mdImages.retry(retryKey)
				w.mdImageVer++
				if services != (ui.Services{}) {
					services.Invalidate()
				}
			})
		})
	}
}

func (w *Workbench) attachMarkdownImageContextMenu(
	el ui.Element,
	src, alt, title string,
	bmp ui.ImageSource,
	bw, bh int,
	key mdImageKey,
	services ui.Services,
) {
	el.ContextMenu(func(m *ui.Menu) {
		if bmp != nil {
			if m.Item(locales.MarkdownImageZoom()).Chosen() {
				w.openMarkdownImageLightbox(src, alt, title, bmp, bw, bh)
			}
		}
		if src != "" {
			if m.Item(locales.MarkdownImageCopyURL()).Chosen() {
				if services != (ui.Services{}) {
					services.WriteClipboard(src)
				} else {
					w.services.WriteClipboard(src)
				}
				w.toast(locales.MarkdownImageURLCopied())
			}
			kind, resolved := mdpkg.ResolveAsset("", src)
			if kind == mdpkg.AssetRemote && ui.SafeToOpen(resolved) {
				if m.Item(locales.MarkdownImageOpenExternal()).Chosen() {
					if services != (ui.Services{}) {
						services.OpenURL(resolved)
					} else {
						w.services.OpenURL(resolved)
					}
				}
			}
		}
		if m.Item(locales.MarkdownImageRetry()).Chosen() {
			w.mdImages.retry(key)
			w.mdImageVer++
			if services != (ui.Services{}) {
				services.Invalidate()
			}
		}
	})
}

func applyPlaceholderDimensions(ph ui.Element, node mdpkg.HTMLNode, maxImgW float32) {
	ph.MinWidth(theme.MarkdownImagePlaceholderW).MinHeight(theme.MarkdownImagePlaceholderH)
	if node.Width.Unit == mdpkg.HTMLUnitPx && node.Width.Value > 0 {
		w := node.Width.Value
		if maxImgW > 0 && w > maxImgW {
			w = maxImgW
		}
		ph.Width(w)
		if node.Height.Unit == mdpkg.HTMLUnitPx && node.Height.Value > 0 {
			h := min(node.Height.Value, theme.MarkdownImagePlaceholderMH)
			if node.Width.Value > 0 && w < node.Width.Value {
				h = min(float32(math.Round(float64(node.Height.Value)*float64(w/node.Width.Value))), theme.MarkdownImagePlaceholderMH)
			}
			ph.Height(max(h, theme.MarkdownImagePlaceholderH))
		}
	} else if node.Width.Unit == mdpkg.HTMLUnitPercent && node.Width.Value > 0 {
		ph.WidthPercent(node.Width.Value)
	}
}

type richStyleState struct {
	weight    int
	italic    bool
	strike    bool
	underline bool
	code      bool
	mark      bool
	sub       bool
	inLink    bool
}

type richPiece struct {
	linkURL   string
	linkTitle string
	spans     []ui.Span
}

func (w *Workbench) renderHTMLRichParagraph(
	c *ui.Context,
	p *theme.Palette,
	t *docTab,
	th *mygomd.Theme,
	nodes []mdpkg.HTMLNode,
	align mdpkg.HTMLAlign,
	defaultBold bool,
) {
	base := richStyleState{}
	if defaultBold {
		base.weight = th.StrongWeight
	}
	var pieces []richPiece
	addSpan := func(linkURL, linkTitle string, sp ui.Span) {
		if len(pieces) == 0 || pieces[len(pieces)-1].linkURL != linkURL || pieces[len(pieces)-1].linkTitle != linkTitle {
			pieces = append(pieces, richPiece{linkURL: linkURL, linkTitle: linkTitle})
		}
		pieces[len(pieces)-1].spans = append(pieces[len(pieces)-1].spans, sp)
	}
	makeSpan := func(text string, st richStyleState) ui.Span {
		sp := ui.Span{
			Text:          text,
			Font:          th.Font,
			Size:          th.FontSize,
			Weight:        st.weight,
			Italic:        st.italic,
			Strikethrough: st.strike,
			Underline:     st.underline,
			Color:         th.Text,
		}
		if st.code {
			sp.Font = th.CodeFont
			sp.Size = th.FontSize * th.CodeSize
			sp.Background = th.CodeBackground
			sp.Radius = max(theme.Space3, sp.Size/4)
			if !st.inLink {
				sp.Color = th.Code
			}
		}
		if st.sub {
			sp.Size *= theme.MarkdownSubScriptScale
		}
		if st.mark {
			sp.Background = th.Mark
		}
		if st.inLink {
			sp.Color = th.Link
		}
		return sp
	}

	var walk func(list []mdpkg.HTMLNode, st richStyleState, linkURL, linkTitle string)
	walk = func(list []mdpkg.HTMLNode, st richStyleState, linkURL, linkTitle string) {
		for _, n := range list {
			switch n.Kind {
			case mdpkg.HTMLText:
				if n.Text != "" {
					addSpan(linkURL, linkTitle, makeSpan(n.Text, st))
				}
			case mdpkg.HTMLBreak:
				addSpan(linkURL, linkTitle, makeSpan("\n", st))
			case mdpkg.HTMLLink:
				ls := st
				ls.inLink = true
				walk(n.Children, ls, n.URL, n.Title)
			case mdpkg.HTMLInlineStyle:
				ns := st
				switch n.Format {
				case mdpkg.HTMLFormatStrong:
					ns.weight = th.StrongWeight
				case mdpkg.HTMLFormatItalic:
					ns.italic = true
				case mdpkg.HTMLFormatCode, mdpkg.HTMLFormatKbd:
					ns.code = true
				case mdpkg.HTMLFormatStrike:
					ns.strike = true
				case mdpkg.HTMLFormatUnderline:
					ns.underline = true
				case mdpkg.HTMLFormatMark:
					ns.mark = true
				case mdpkg.HTMLFormatSub, mdpkg.HTMLFormatSup, mdpkg.HTMLFormatSmall:
					ns.sub = true
				}
				walk(n.Children, ns, linkURL, linkTitle)
			default:
				if len(n.Children) > 0 {
					walk(n.Children, st, linkURL, linkTitle)
				}
			}
		}
	}
	walk(nodes, base, "", "")
	if len(pieces) == 0 {
		return
	}

	var el ui.Element
	rest := pieces
	if pieces[0].linkURL == "" {
		el = ui.RichText(c, pieces[0].spans...)
		rest = pieces[1:]
	} else {
		el = ui.RichText(c)
	}
	el.FontSize(th.FontSize).LineHeight(th.LineHeight).TextColor(th.Text)
	if align != mdpkg.HTMLAlignNone {
		el.TextAlign(htmlAlignToUI(align))
	}
	if len(rest) > 0 {
		el.Children(func() {
			for idx, pc := range rest {
				if pc.linkURL == "" {
					ui.RichText(c, pc.spans...)
					continue
				}
				dest, title := pc.linkURL, pc.linkTitle
				tab := t
				l := ui.Link(c.Key("lnk-"+strconv.Itoa(idx)), "", "").
					TextColor(th.Link).
					Cursor(ui.CursorPointer)
				l.Children(func() { ui.RichText(c, pc.spans...) })
				tip := title
				if tip == "" && !strings.HasPrefix(dest, "#") {
					tip = dest
				}
				if tip != "" {
					l.Tooltip(tip)
				}
				l.OnClick(func() {
					w.handleMarkdownLink(tab, dest)
				})
			}
		})
	}
}

func htmlAlignToUI(a mdpkg.HTMLAlign) ui.Align {
	switch a {
	case mdpkg.HTMLAlignCenter:
		return ui.Center
	case mdpkg.HTMLAlignRight:
		return ui.End
	default:
		return ui.Start
	}
}

func isAllBlankText(nodes []mdpkg.HTMLNode) bool {
	for _, n := range nodes {
		if n.Kind != mdpkg.HTMLText || strings.TrimSpace(n.Text) != "" {
			return false
		}
	}
	return true
}

func nodesContainImage(nodes []mdpkg.HTMLNode) bool {
	for _, n := range nodes {
		if n.Kind == mdpkg.HTMLImage {
			return true
		}
		if len(n.Children) > 0 && nodesContainImage(n.Children) {
			return true
		}
	}
	return false
}

// extractOnlyImages extracts all images (including <a><img></a> and style wrappers)
// if nodes contains only images and whitespace/line breaks.
func extractOnlyImages(nodes []mdpkg.HTMLNode) ([]inlineImageItem, bool) {
	var out []inlineImageItem
	var walk func(list []mdpkg.HTMLNode, linkURL, linkTitle string) bool
	walk = func(list []mdpkg.HTMLNode, linkURL, linkTitle string) bool {
		for _, n := range list {
			switch n.Kind {
			case mdpkg.HTMLImage:
				out = append(out, inlineImageItem{img: n, linkURL: linkURL, linkTitle: linkTitle})
			case mdpkg.HTMLBreak:
			case mdpkg.HTMLText:
				if strings.TrimSpace(n.Text) != "" {
					return false
				}
			case mdpkg.HTMLLink:
				if !walk(n.Children, n.URL, n.Title) {
					return false
				}
			case mdpkg.HTMLInlineStyle:
				if !walk(n.Children, linkURL, linkTitle) {
					return false
				}
			default:
				return false
			}
		}
		return true
	}
	if !walk(nodes, "", "") || len(out) == 0 {
		return nil, false
	}
	return out, true
}

func splitNodesOnBreak(nodes []mdpkg.HTMLNode) [][]mdpkg.HTMLNode {
	var lines [][]mdpkg.HTMLNode
	var cur []mdpkg.HTMLNode
	for _, n := range nodes {
		if n.Kind == mdpkg.HTMLBreak {
			lines = append(lines, cur)
			cur = nil
			continue
		}
		cur = append(cur, n)
	}
	if len(cur) > 0 {
		lines = append(lines, cur)
	}
	return lines
}

func htmlNodesPlainText(nodes []mdpkg.HTMLNode) string {
	var b strings.Builder
	var walk func([]mdpkg.HTMLNode)
	walk = func(list []mdpkg.HTMLNode) {
		for _, n := range list {
			switch n.Kind {
			case mdpkg.HTMLText:
				b.WriteString(n.Text)
			case mdpkg.HTMLImage:
				b.WriteString(n.Alt)
			case mdpkg.HTMLBreak:
				b.WriteByte(' ')
			default:
				if len(n.Children) > 0 {
					walk(n.Children)
				}
			}
		}
	}
	walk(nodes)
	return strings.TrimSpace(b.String())
}
