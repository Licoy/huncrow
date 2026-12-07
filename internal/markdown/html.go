package markdown

import (
	"math"
	"strconv"
	"strings"
	"unicode"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	maxHTMLNodes = 2048
	maxHTMLDepth = 32
)

// HTMLNodeKind identifies a safe HTML node produced for native Markdown preview.
type HTMLNodeKind uint8

const (
	HTMLText HTMLNodeKind = iota
	HTMLBreak
	HTMLRule
	HTMLImage
	HTMLLink
	HTMLInlineStyle
	HTMLHeading
	HTMLParagraph
	HTMLContainer
	HTMLQuote
	HTMLList
	HTMLListItem
	HTMLDetails
	HTMLFigure
	HTMLFigCaption
	HTMLTable
	HTMLTableRow
	HTMLTableCell
)

// HTMLAlign specifies horizontal alignment extracted from HTML attributes or inline styles.
type HTMLAlign uint8

const (
	HTMLAlignNone HTMLAlign = iota
	HTMLAlignLeft
	HTMLAlignCenter
	HTMLAlignRight
)

// HTMLLengthUnit specifies the unit of an HTML dimension value.
type HTMLLengthUnit uint8

const (
	HTMLUnitNone HTMLLengthUnit = iota
	HTMLUnitPx
	HTMLUnitPercent
)

// HTMLLength is a parsed CSS/HTML length (pixel or percentage).
type HTMLLength struct {
	Value float32
	Unit  HTMLLengthUnit
}

// Valid reports whether l carries a positive length.
func (l HTMLLength) Valid() bool {
	return l.Unit != HTMLUnitNone && l.Value > 0
}

// HTMLThemeMode specifies optional GitHub light/dark theme filtering for images.
type HTMLThemeMode uint8

const (
	HTMLThemeAny HTMLThemeMode = iota
	HTMLThemeLight
	HTMLThemeDark
)

// HTMLPictureSource is one <source> candidate inside a <picture> element.
type HTMLPictureSource struct {
	Src   string
	Theme HTMLThemeMode
}

// HTMLInlineFormat identifies inline formatting tags such as <b>, <i>, <code>.
type HTMLInlineFormat uint8

const (
	HTMLFormatNone HTMLInlineFormat = iota
	HTMLFormatStrong
	HTMLFormatItalic
	HTMLFormatCode
	HTMLFormatKbd
	HTMLFormatStrike
	HTMLFormatUnderline
	HTMLFormatMark
	HTMLFormatSub
	HTMLFormatSup
	HTMLFormatSmall
)

// HTMLNode is an immutable node in a sanitized HTML fragment AST.
// A parsed tree may be read concurrently after ParseHTML returns.
type HTMLNode struct {
	Kind      HTMLNodeKind
	Text      string
	URL       string
	Alt       string
	Title     string
	Width     HTMLLength
	Height    HTMLLength
	MaxWidth  HTMLLength
	MaxHeight HTMLLength
	Align     HTMLAlign
	Theme     HTMLThemeMode
	Sources   []HTMLPictureSource
	Format    HTMLInlineFormat
	Level     int
	Ordered   bool
	Start     int
	Open      bool
	Header    bool
	ColSpan   int
	Summary   []HTMLNode
	Children  []HTMLNode
}

// IsBlock reports whether n is a block-level HTML node.
func (n HTMLNode) IsBlock() bool {
	switch n.Kind {
	case HTMLRule, HTMLHeading, HTMLParagraph, HTMLContainer, HTMLQuote,
		HTMLList, HTMLListItem, HTMLDetails, HTMLFigure, HTMLFigCaption,
		HTMLTable, HTMLTableRow, HTMLTableCell:
		return true
	default:
		return false
	}
}

// ResolveImageForTheme selects the effective image source for the current color
// scheme (dark vs light). It returns ok=false when the image is hidden for that
// theme (for example via #gh-dark-mode-only or #gh-light-mode-only).
func (n HTMLNode) ResolveImageForTheme(dark bool) (src string, ok bool) {
	if n.Kind != HTMLImage {
		return "", false
	}
	want := HTMLThemeLight
	if dark {
		want = HTMLThemeDark
	}
	for _, cand := range n.Sources {
		if cand.Src == "" {
			continue
		}
		if cand.Theme == want {
			return stripThemeFragment(cand.Src), true
		}
	}
	if n.Theme == HTMLThemeDark && !dark {
		return "", false
	}
	if n.Theme == HTMLThemeLight && dark {
		return "", false
	}
	if n.URL == "" {
		return "", false
	}
	return stripThemeFragment(n.URL), true
}

// HTMLFragment is the result of parsing a raw HTML snippet.
type HTMLFragment struct {
	Nodes []HTMLNode
	// Handled is true when the fragment was recognized as safe renderable HTML
	// or pure comments/hidden elements, so callers should not fall back to raw HTML text.
	Handled bool
	// Empty is true when nothing visible should be rendered (for example, pure comments).
	Empty bool
}

// ParseHTML parses an HTML snippet using the HTML5 fragment parser and returns
// a bounded, safe node tree suitable for native UI rendering.
func ParseHTML(raw string) HTMLFragment {
	if strings.TrimSpace(raw) == "" {
		return HTMLFragment{Handled: true, Empty: true}
	}
	ctxNode := &xhtml.Node{
		Type:     xhtml.ElementNode,
		DataAtom: atom.Div,
		Data:     "div",
	}
	parsed, err := xhtml.ParseFragment(strings.NewReader(raw), ctxNode)
	if err != nil {
		return HTMLFragment{}
	}
	b := htmlBuilder{}
	nodes := b.convertList(parsed, 0, false)
	nodes = trimOuterBlankText(nodes)
	if !b.recognized {
		return HTMLFragment{}
	}
	return HTMLFragment{
		Nodes:   nodes,
		Handled: true,
		Empty:   len(nodes) == 0,
	}
}

// IsHTMLComment reports whether raw contains only HTML comments and whitespace.
func IsHTMLComment(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.HasPrefix(s, "<!--") {
		return false
	}
	for len(s) > 0 {
		if !strings.HasPrefix(s, "<!--") {
			return false
		}
		end := strings.Index(s[4:], "-->")
		if end < 0 {
			return false
		}
		s = strings.TrimSpace(s[4+end+3:])
	}
	return true
}

// ParseInlineHTMLImage parses a single raw inline HTML tag if it is an <img>.
func ParseInlineHTMLImage(tag string) (HTMLNode, bool) {
	frag := ParseHTML(tag)
	if !frag.Handled || len(frag.Nodes) != 1 || frag.Nodes[0].Kind != HTMLImage {
		return HTMLNode{}, false
	}
	return frag.Nodes[0], true
}

// ParseInlineHTMLAnchorStart parses an opening <a ...> tag and returns its href and title.
func ParseInlineHTMLAnchorStart(tag string) (href, title string, ok bool) {
	trimmed := strings.TrimSpace(tag)
	if len(trimmed) < 3 || trimmed[0] != '<' || trimmed[1] == '/' {
		return "", "", false
	}
	z := xhtml.NewTokenizer(strings.NewReader(trimmed))
	tt := z.Next()
	if tt != xhtml.StartTagToken && tt != xhtml.SelfClosingTagToken {
		return "", "", false
	}
	nameBytes, hasAttr := z.TagName()
	if !strings.EqualFold(string(nameBytes), "a") {
		return "", "", false
	}
	for hasAttr {
		var k, v []byte
		k, v, hasAttr = z.TagAttr()
		switch strings.ToLower(string(k)) {
		case "href":
			href = strings.TrimSpace(string(v))
		case "title":
			title = string(v)
		}
	}
	return href, title, true
}

// IsInlineHTMLAnchorEnd reports whether tag is a closing </a> tag.
func IsInlineHTMLAnchorEnd(tag string) bool {
	trimmed := strings.TrimSpace(tag)
	if !strings.HasPrefix(trimmed, "</") {
		return false
	}
	z := xhtml.NewTokenizer(strings.NewReader(trimmed))
	if z.Next() != xhtml.EndTagToken {
		return false
	}
	nameBytes, _ := z.TagName()
	return strings.EqualFold(string(nameBytes), "a")
}

type htmlBuilder struct {
	count      int
	recognized bool
}

func (b *htmlBuilder) admit() bool {
	if b.count >= maxHTMLNodes {
		return false
	}
	b.count++
	return true
}

func (b *htmlBuilder) convertList(list []*xhtml.Node, depth int, preserveSpace bool) []HTMLNode {
	if depth > maxHTMLDepth {
		return nil
	}
	var out []HTMLNode
	for _, n := range list {
		out = append(out, b.convertNode(n, depth, preserveSpace)...)
	}
	return out
}

func (b *htmlBuilder) convertChildren(parent *xhtml.Node, depth int, preserveSpace bool) []HTMLNode {
	if depth > maxHTMLDepth {
		return nil
	}
	var out []HTMLNode
	for c := parent.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, b.convertNode(c, depth+1, preserveSpace)...)
	}
	return out
}

func (b *htmlBuilder) convertNode(n *xhtml.Node, depth int, preserveSpace bool) []HTMLNode {
	if n == nil || depth > maxHTMLDepth || !b.admit() {
		return nil
	}
	switch n.Type {
	case xhtml.CommentNode, xhtml.DoctypeNode:
		b.recognized = true
		return nil
	case xhtml.TextNode:
		text := n.Data
		if !preserveSpace {
			text = collapseHTMLSpace(text)
		}
		if text == "" {
			return nil
		}
		return []HTMLNode{{Kind: HTMLText, Text: text}}
	case xhtml.ElementNode:
		return b.convertElement(n, depth, preserveSpace)
	default:
		return nil
	}
}

func (b *htmlBuilder) convertElement(n *xhtml.Node, depth int, preserveSpace bool) []HTMLNode {
	tag := strings.ToLower(n.Data)
	switch tag {
	case "script", "style", "iframe", "object", "embed", "form", "input", "button", "select", "textarea", "noscript", "template", "head", "meta", "link", "title", "source":
		b.recognized = true
		return nil

	case "br":
		b.recognized = true
		return []HTMLNode{{Kind: HTMLBreak}}

	case "hr":
		b.recognized = true
		return []HTMLNode{{Kind: HTMLRule}}

	case "img":
		b.recognized = true
		img, ok := buildHTMLImage(n)
		if !ok {
			return nil
		}
		return []HTMLNode{img}

	case "picture":
		b.recognized = true
		img, ok := buildHTMLPicture(n)
		if !ok {
			return nil
		}
		return []HTMLNode{img}

	case "a":
		b.recognized = true
		href := strings.TrimSpace(attrVal(n, "href"))
		title := attrVal(n, "title")
		children := trimOuterBlankText(b.convertChildren(n, depth, preserveSpace))
		if len(children) == 0 {
			if href == "" {
				return nil
			}
			children = []HTMLNode{{Kind: HTMLText, Text: href}}
		}
		if href == "" {
			return children
		}
		return []HTMLNode{{
			Kind:     HTMLLink,
			URL:      href,
			Title:    title,
			Children: children,
		}}

	case "b", "strong":
		return b.inlineFormatNode(n, depth, preserveSpace, HTMLFormatStrong)
	case "i", "em":
		return b.inlineFormatNode(n, depth, preserveSpace, HTMLFormatItalic)
	case "code", "samp":
		return b.inlineFormatNode(n, depth, true, HTMLFormatCode)
	case "kbd":
		return b.inlineFormatNode(n, depth, true, HTMLFormatKbd)
	case "s", "del", "strike":
		return b.inlineFormatNode(n, depth, preserveSpace, HTMLFormatStrike)
	case "u", "ins":
		return b.inlineFormatNode(n, depth, preserveSpace, HTMLFormatUnderline)
	case "mark":
		return b.inlineFormatNode(n, depth, preserveSpace, HTMLFormatMark)
	case "sub":
		return b.inlineFormatNode(n, depth, preserveSpace, HTMLFormatSub)
	case "sup":
		return b.inlineFormatNode(n, depth, preserveSpace, HTMLFormatSup)
	case "small":
		return b.inlineFormatNode(n, depth, preserveSpace, HTMLFormatSmall)

	case "pre":
		b.recognized = true
		children := b.convertChildren(n, depth, true)
		if len(children) == 0 {
			return nil
		}
		return []HTMLNode{{
			Kind:     HTMLParagraph,
			Children: []HTMLNode{{Kind: HTMLInlineStyle, Format: HTMLFormatCode, Children: children}},
		}}

	case "h1", "h2", "h3", "h4", "h5", "h6":
		b.recognized = true
		level := int(tag[1] - '0')
		children := trimOuterBlankText(b.convertChildren(n, depth, preserveSpace))
		if len(children) == 0 {
			return nil
		}
		return []HTMLNode{{
			Kind:     HTMLHeading,
			Level:    level,
			Align:    extractAlign(n),
			Children: children,
		}}

	case "p":
		b.recognized = true
		children := trimOuterBlankText(b.convertChildren(n, depth, preserveSpace))
		if len(children) == 0 {
			return nil
		}
		return []HTMLNode{{
			Kind:     HTMLParagraph,
			Align:    extractAlign(n),
			Children: children,
		}}

	case "center":
		b.recognized = true
		children := trimOuterBlankText(b.convertChildren(n, depth, preserveSpace))
		if len(children) == 0 {
			return nil
		}
		return []HTMLNode{{
			Kind:     HTMLContainer,
			Align:    HTMLAlignCenter,
			Children: children,
		}}

	case "div", "section", "article", "header", "footer", "main", "aside", "nav":
		b.recognized = true
		children := trimOuterBlankText(b.convertChildren(n, depth, preserveSpace))
		if len(children) == 0 {
			return nil
		}
		return []HTMLNode{{
			Kind:     HTMLContainer,
			Align:    extractAlign(n),
			Children: children,
		}}

	case "blockquote":
		b.recognized = true
		children := trimOuterBlankText(b.convertChildren(n, depth, preserveSpace))
		if len(children) == 0 {
			return nil
		}
		return []HTMLNode{{
			Kind:     HTMLQuote,
			Align:    extractAlign(n),
			Children: children,
		}}

	case "ul", "ol":
		b.recognized = true
		ordered := tag == "ol"
		start := 1
		if ordered {
			if v, err := strconv.Atoi(strings.TrimSpace(attrVal(n, "start"))); err == nil && v >= 0 {
				start = v
			}
		}
		var items []HTMLNode
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == xhtml.ElementNode && strings.EqualFold(c.Data, "li") {
				itemKids := trimOuterBlankText(b.convertChildren(c, depth+1, preserveSpace))
				items = append(items, HTMLNode{
					Kind:     HTMLListItem,
					Children: itemKids,
				})
			} else {
				items = append(items, b.convertNode(c, depth+1, preserveSpace)...)
			}
		}
		if len(items) == 0 {
			return nil
		}
		return []HTMLNode{{
			Kind:     HTMLList,
			Ordered:  ordered,
			Start:    start,
			Children: items,
		}}

	case "li":
		b.recognized = true
		children := trimOuterBlankText(b.convertChildren(n, depth, preserveSpace))
		if len(children) == 0 {
			return nil
		}
		return []HTMLNode{{Kind: HTMLListItem, Children: children}}

	case "details":
		b.recognized = true
		var summary []HTMLNode
		var body []HTMLNode
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == xhtml.ElementNode && strings.EqualFold(c.Data, "summary") && len(summary) == 0 {
				summary = trimOuterBlankText(b.convertChildren(c, depth+1, preserveSpace))
				continue
			}
			body = append(body, b.convertNode(c, depth+1, preserveSpace)...)
		}
		body = trimOuterBlankText(body)
		return []HTMLNode{{
			Kind:     HTMLDetails,
			Open:     hasAttr(n, "open"),
			Summary:  summary,
			Children: body,
		}}

	case "summary":
		b.recognized = true
		children := trimOuterBlankText(b.convertChildren(n, depth, preserveSpace))
		if len(children) == 0 {
			return nil
		}
		return []HTMLNode{{
			Kind:     HTMLParagraph,
			Children: []HTMLNode{{Kind: HTMLInlineStyle, Format: HTMLFormatStrong, Children: children}},
		}}

	case "figure":
		b.recognized = true
		var children []HTMLNode
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == xhtml.ElementNode && strings.EqualFold(c.Data, "figcaption") {
				capKids := trimOuterBlankText(b.convertChildren(c, depth+1, preserveSpace))
				if len(capKids) > 0 {
					children = append(children, HTMLNode{
						Kind:     HTMLFigCaption,
						Align:    extractAlign(c),
						Children: capKids,
					})
				}
				continue
			}
			children = append(children, b.convertNode(c, depth+1, preserveSpace)...)
		}
		children = trimOuterBlankText(children)
		if len(children) == 0 {
			return nil
		}
		return []HTMLNode{{
			Kind:     HTMLFigure,
			Align:    extractAlign(n),
			Children: children,
		}}

	case "figcaption":
		b.recognized = true
		children := trimOuterBlankText(b.convertChildren(n, depth, preserveSpace))
		if len(children) == 0 {
			return nil
		}
		return []HTMLNode{{
			Kind:     HTMLFigCaption,
			Align:    extractAlign(n),
			Children: children,
		}}

	case "table":
		b.recognized = true
		rows := b.collectTableRows(n, depth+1)
		if len(rows) == 0 {
			return nil
		}
		return []HTMLNode{{
			Kind:     HTMLTable,
			Align:    extractAlign(n),
			Children: rows,
		}}

	case "span", "font", "abbr", "cite", "q", "time", "data", "var", "dfn", "bdi", "bdo", "wbr":
		b.recognized = true
		return b.convertChildren(n, depth, preserveSpace)

	case "body", "html":
		return b.convertChildren(n, depth, preserveSpace)

	default:
		// Unknown tags: preserve recognized children (for example if a custom
		// wrapper encloses an <img>), otherwise leave b.recognized unchanged so
		// purely unknown custom XML blocks fall back to raw text.
		return b.convertChildren(n, depth, preserveSpace)
	}
}

func (b *htmlBuilder) inlineFormatNode(n *xhtml.Node, depth int, preserveSpace bool, format HTMLInlineFormat) []HTMLNode {
	b.recognized = true
	children := b.convertChildren(n, depth, preserveSpace)
	if len(children) == 0 {
		return nil
	}
	return []HTMLNode{{
		Kind:     HTMLInlineStyle,
		Format:   format,
		Children: children,
	}}
}

func (b *htmlBuilder) collectTableRows(n *xhtml.Node, depth int) []HTMLNode {
	if depth > maxHTMLDepth {
		return nil
	}
	var rows []HTMLNode
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != xhtml.ElementNode {
			continue
		}
		switch strings.ToLower(c.Data) {
		case "thead", "tbody", "tfoot":
			rows = append(rows, b.collectTableRows(c, depth+1)...)
		case "tr":
			var cells []HTMLNode
			for cell := c.FirstChild; cell != nil; cell = cell.NextSibling {
				if cell.Type != xhtml.ElementNode {
					continue
				}
				tag := strings.ToLower(cell.Data)
				if tag != "td" && tag != "th" {
					continue
				}
				colspan := 1
				if v, err := strconv.Atoi(strings.TrimSpace(attrVal(cell, "colspan"))); err == nil && v > 1 {
					colspan = min(v, 32)
				}
				align := extractAlign(cell)
				if align == HTMLAlignNone && tag == "th" {
					align = HTMLAlignCenter
				}
				cells = append(cells, HTMLNode{
					Kind:     HTMLTableCell,
					Header:   tag == "th",
					Align:    align,
					ColSpan:  colspan,
					Children: trimOuterBlankText(b.convertChildren(cell, depth+2, false)),
				})
			}
			if len(cells) > 0 {
				rows = append(rows, HTMLNode{
					Kind:     HTMLTableRow,
					Children: cells,
				})
			}
		}
	}
	return rows
}

func buildHTMLImage(n *xhtml.Node) (HTMLNode, bool) {
	src := strings.TrimSpace(attrVal(n, "src"))
	alt := attrVal(n, "alt")
	title := attrVal(n, "title")
	if src == "" && alt == "" {
		return HTMLNode{}, false
	}
	node := HTMLNode{
		Kind:   HTMLImage,
		URL:    src,
		Alt:    alt,
		Title:  title,
		Width:  parseHTMLLength(attrVal(n, "width")),
		Height: parseHTMLLength(attrVal(n, "height")),
		Align:  extractAlign(n),
		Theme:  detectThemeFragment(src),
	}
	applyStyleDimensions(&node, attrVal(n, "style"))
	return node, true
}

func buildHTMLPicture(n *xhtml.Node) (HTMLNode, bool) {
	var sources []HTMLPictureSource
	var imgNode *xhtml.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != xhtml.ElementNode {
			continue
		}
		switch strings.ToLower(c.Data) {
		case "source":
			src := parseSrcsetURL(attrVal(c, "srcset"))
			if src == "" {
				continue
			}
			sources = append(sources, HTMLPictureSource{
				Src:   src,
				Theme: parseMediaTheme(attrVal(c, "media")),
			})
		case "img":
			if imgNode == nil {
				imgNode = c
			}
		}
	}
	var node HTMLNode
	if imgNode != nil {
		if parsed, ok := buildHTMLImage(imgNode); ok {
			node = parsed
		}
	}
	if node.Kind != HTMLImage {
		if len(sources) == 0 {
			return HTMLNode{}, false
		}
		node = HTMLNode{Kind: HTMLImage, URL: sources[0].Src}
	}
	node.Sources = sources
	if node.Align == HTMLAlignNone {
		node.Align = extractAlign(n)
	}
	return node, true
}

func detectThemeFragment(rawURL string) HTMLThemeMode {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	switch {
	case strings.HasSuffix(lower, "#gh-dark-mode-only"):
		return HTMLThemeDark
	case strings.HasSuffix(lower, "#gh-light-mode-only"):
		return HTMLThemeLight
	default:
		return HTMLThemeAny
	}
}

func stripThemeFragment(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	lower := strings.ToLower(trimmed)
	for _, suffix := range [...]string{"#gh-dark-mode-only", "#gh-light-mode-only"} {
		if strings.HasSuffix(lower, suffix) {
			return trimmed[:len(trimmed)-len(suffix)]
		}
	}
	return trimmed
}

func parseMediaTheme(media string) HTMLThemeMode {
	s := strings.ToLower(strings.Join(strings.Fields(media), " "))
	if !strings.Contains(s, "prefers-color-scheme") {
		return HTMLThemeAny
	}
	if strings.Contains(s, "prefers-color-scheme: dark") || strings.Contains(s, "prefers-color-scheme:dark") {
		return HTMLThemeDark
	}
	if strings.Contains(s, "prefers-color-scheme: light") || strings.Contains(s, "prefers-color-scheme:light") {
		return HTMLThemeLight
	}
	return HTMLThemeAny
}

// parseSrcsetURL extracts the first image URL from an HTML srcset attribute.
// It handles descriptors like "1x", "2x", "600w" while preserving commas inside
// URLs (for example Cloudinary transformation paths).
func parseSrcsetURL(srcset string) string {
	s := strings.TrimSpace(srcset)
	if s == "" {
		return ""
	}
	// If there is no whitespace anywhere, treat the whole value as a single URL
	// unless it contains ",http" / ",/" / ",." indicating multiple unspaced URLs.
	i := 0
	for i < len(s) && !unicode.IsSpace(rune(s[i])) {
		if s[i] == ',' && i+1 < len(s) {
			rest := strings.TrimLeft(s[i+1:], " \t\r\n")
			if strings.HasPrefix(rest, "http://") || strings.HasPrefix(rest, "https://") ||
				strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "./") || strings.HasPrefix(rest, "../") ||
				strings.HasPrefix(rest, "data:") {
				return s[:i]
			}
		}
		i++
	}
	url := strings.TrimRight(s[:i], ",")
	return strings.TrimSpace(url)
}

func parseHTMLLength(raw string) HTMLLength {
	s := strings.TrimSpace(strings.ToLower(raw))
	s = strings.TrimSuffix(s, "!important")
	s = strings.TrimSpace(s)
	if s == "" || s == "auto" || s == "none" || s == "initial" || s == "inherit" {
		return HTMLLength{}
	}
	unit := HTMLUnitPx
	switch {
	case strings.HasSuffix(s, "%"):
		unit = HTMLUnitPercent
		s = strings.TrimSpace(strings.TrimSuffix(s, "%"))
	case strings.HasSuffix(s, "px"):
		unit = HTMLUnitPx
		s = strings.TrimSpace(strings.TrimSuffix(s, "px"))
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return HTMLLength{}
	}
	if unit == HTMLUnitPercent {
		if v > 100 {
			v = 100
		}
		return HTMLLength{Value: float32(v), Unit: HTMLUnitPercent}
	}
	if v > 100000 {
		return HTMLLength{}
	}
	return HTMLLength{Value: float32(v), Unit: HTMLUnitPx}
}

func applyStyleDimensions(node *HTMLNode, style string) {
	if style == "" {
		return
	}
	for decl := range strings.SplitSeq(style, ";") {
		prop, val, ok := strings.Cut(decl, ":")
		if !ok {
			continue
		}
		prop = strings.ToLower(strings.TrimSpace(prop))
		val = strings.TrimSpace(val)
		switch prop {
		case "width":
			if l := parseHTMLLength(val); l.Valid() {
				node.Width = l
			}
		case "height":
			if l := parseHTMLLength(val); l.Valid() {
				node.Height = l
			}
		case "max-width":
			if l := parseHTMLLength(val); l.Valid() {
				node.MaxWidth = l
			}
		case "max-height":
			if l := parseHTMLLength(val); l.Valid() {
				node.MaxHeight = l
			}
		case "text-align":
			if a := parseAlignValue(val); a != HTMLAlignNone {
				node.Align = a
			}
		}
	}
}

func extractAlign(n *xhtml.Node) HTMLAlign {
	align := parseAlignValue(attrVal(n, "align"))
	style := attrVal(n, "style")
	if style != "" {
		for decl := range strings.SplitSeq(style, ";") {
			prop, val, ok := strings.Cut(decl, ":")
			if !ok {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(prop), "text-align") {
				if a := parseAlignValue(val); a != HTMLAlignNone {
					align = a
				}
			}
		}
	}
	return align
}

func parseAlignValue(raw string) HTMLAlign {
	s := strings.TrimSpace(strings.ToLower(raw))
	s = strings.TrimSpace(strings.TrimSuffix(s, "!important"))
	switch s {
	case "left", "start":
		return HTMLAlignLeft
	case "center", "middle":
		return HTMLAlignCenter
	case "right", "end":
		return HTMLAlignRight
	default:
		return HTMLAlignNone
	}
}

func attrVal(n *xhtml.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *xhtml.Node, key string) bool {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return true
		}
	}
	return false
}

func collapseHTMLSpace(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	inSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		b.WriteRune(r)
	}
	return b.String()
}

func trimOuterBlankText(nodes []HTMLNode) []HTMLNode {
	for len(nodes) > 0 && nodes[0].Kind == HTMLText && strings.TrimSpace(nodes[0].Text) == "" {
		nodes = nodes[1:]
	}
	for len(nodes) > 0 && nodes[len(nodes)-1].Kind == HTMLText && strings.TrimSpace(nodes[len(nodes)-1].Text) == "" {
		nodes = nodes[:len(nodes)-1]
	}
	if len(nodes) == 0 {
		return nil
	}
	out := nodes[:0]
	for i, n := range nodes {
		if n.Kind == HTMLText && strings.TrimSpace(n.Text) == "" {
			prevBlock := len(out) > 0 && out[len(out)-1].IsBlock()
			nextBlock := i+1 < len(nodes) && nodes[i+1].IsBlock()
			if prevBlock || nextBlock {
				continue
			}
		}
		out = append(out, n)
	}
	if len(out) > 0 && out[0].Kind == HTMLText {
		out[0].Text = strings.TrimLeft(out[0].Text, " \t\n\r")
	}
	if len(out) > 0 && out[len(out)-1].Kind == HTMLText {
		out[len(out)-1].Text = strings.TrimRight(out[len(out)-1].Text, " \t\n\r")
	}
	return out
}
