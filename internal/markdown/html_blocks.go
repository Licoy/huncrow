package markdown

import (
	"strings"

	xhtml "golang.org/x/net/html"
)

const maxHTMLContainerDepth = 8

// MarkdownSegmentKind identifies a top-level segment after splitting multiline
// HTML container blocks (<details>, <div align="...">, <center>, <figure>, etc.)
// that may enclose arbitrary Markdown content.
type MarkdownSegmentKind uint8

const (
	SegmentMarkdown MarkdownSegmentKind = iota
	SegmentHTMLContainer
)

// MarkdownSegment is one piece of a Markdown document at top level or inside a
// multiline HTML container. StartLine and EndLine are 1-based inclusive line
// numbers in the original source.
type MarkdownSegment struct {
	Kind      MarkdownSegmentKind
	StartLine int
	EndLine   int

	// For SegmentMarkdown:
	Source string

	// For SegmentHTMLContainer:
	ContainerKind HTMLNodeKind // HTMLDetails, HTMLContainer, HTMLFigure
	Tag           string
	Align         HTMLAlign
	Open          bool
	Summary       []HTMLNode
	LeadNodes     []HTMLNode
	TrailNodes    []HTMLNode
	Children      []MarkdownSegment
}

// SplitMarkdownResult holds the segmented document and whether any multiline
// HTML containers were extracted.
type SplitMarkdownResult struct {
	Segments      []MarkdownSegment
	HasContainers bool
	// LinkDefs holds top-level Markdown link reference definitions collected
	// from the document so sub-segments can still resolve reference links.
	LinkDefs string
}

type srcLine struct {
	num  int
	text string // without trailing \n or \r\n
}

// SplitMarkdownContainers splits src into Markdown and multiline HTML container
// segments (<details>, <div ...>, <center>, <figure>, <p align="...">) while
// respecting fenced code blocks, indented code blocks, and HTML comments.
// Unclosed container tags are left untouched as normal Markdown.
func SplitMarkdownContainers(src string) SplitMarkdownResult {
	if src == "" {
		return SplitMarkdownResult{}
	}
	norm := strings.ReplaceAll(src, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	rawLines := strings.Split(norm, "\n")
	if len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" && strings.HasSuffix(norm, "\n") {
		rawLines = rawLines[:len(rawLines)-1]
	}
	lines := make([]srcLine, len(rawLines))
	for i, l := range rawLines {
		lines[i] = srcLine{num: i + 1, text: l}
	}

	segs, hasContainers := splitContainerLines(lines, 0)
	if !hasContainers {
		return SplitMarkdownResult{
			Segments: []MarkdownSegment{{
				Kind:      SegmentMarkdown,
				StartLine: 1,
				EndLine:   max(1, len(lines)),
				Source:    src,
			}},
			HasContainers: false,
		}
	}
	return SplitMarkdownResult{
		Segments:      segs,
		HasContainers: true,
		LinkDefs:      collectTopLevelLinkDefs(lines),
	}
}

type containerOpenInfo struct {
	tag      string
	kind     HTMLNodeKind
	align    HTMLAlign
	open     bool
	leadHTML string
	summary  []HTMLNode
	openSum  bool   // true if <summary> opened on the same line without closing
	sumBuf   string // partial <summary> HTML when openSum is true
}

func splitContainerLines(lines []srcLine, depth int) ([]MarkdownSegment, bool) {
	if len(lines) == 0 {
		return nil, false
	}
	if depth >= maxHTMLContainerDepth {
		return []MarkdownSegment{makeMarkdownSegment(lines)}, false
	}

	var (
		segs          []MarkdownSegment
		mdStart       = 0
		hasContainers = false
		fence         fenceMarker
		inComment     bool
		prevBlank     = true
	)

	flushMD := func(end int) {
		if end <= mdStart {
			return
		}
		seg := makeMarkdownSegment(lines[mdStart:end])
		if strings.TrimSpace(seg.Source) != "" {
			segs = append(segs, seg)
		}
	}

	i := 0
	for i < len(lines) {
		ln := lines[i].text
		content, indent := (blockLine{text: ln}).indent(4)
		trimmed := strings.TrimSpace(content.text)

		if fence.marker != 0 {
			if indent < 4 && fence.closes(content.text) {
				fence = fenceMarker{}
			}
			prevBlank = false
			i++
			continue
		}

		if inComment {
			if strings.Contains(ln, "-->") {
				inComment = false
			}
			prevBlank = false
			i++
			continue
		}

		if trimmed == "" {
			prevBlank = true
			i++
			continue
		}

		if indent == 4 && prevBlank {
			// Indented code block line; skip.
			i++
			continue
		}

		if f, _ := openingFence(content.text, indent); f.marker != 0 {
			fence = f
			prevBlank = false
			i++
			continue
		}

		if strings.HasPrefix(trimmed, "<!--") {
			if !commentClosesOnLine(trimmed) {
				inComment = true
			}
			prevBlank = false
			i++
			continue
		}

		// Try to start a multiline HTML container when starting at top of block
		// (or directly on an HTML line).
		if indent < 4 && strings.HasPrefix(trimmed, "<") {
			if openInfo, ok := parseMultilineContainerOpen(trimmed); ok {
				if closeIdx, trailHTML, found := findMatchingContainerClose(lines, i, openInfo.tag); found {
					flushMD(i)
					seg := buildContainerSegment(lines[i:closeIdx+1], openInfo, trailHTML, depth)
					segs = append(segs, seg)
					hasContainers = true
					i = closeIdx + 1
					mdStart = i
					prevBlank = true
					continue
				}
			}
		}

		prevBlank = false
		i++
	}

	if !hasContainers {
		return nil, false
	}
	flushMD(len(lines))
	return segs, true
}

func makeMarkdownSegment(lines []srcLine) MarkdownSegment {
	if len(lines) == 0 {
		return MarkdownSegment{Kind: SegmentMarkdown}
	}
	var b strings.Builder
	for i, l := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(l.text)
	}
	return MarkdownSegment{
		Kind:      SegmentMarkdown,
		StartLine: lines[0].num,
		EndLine:   lines[len(lines)-1].num,
		Source:    b.String(),
	}
}

func buildContainerSegment(blockLines []srcLine, openInfo containerOpenInfo, trailHTML string, depth int) MarkdownSegment {
	seg := MarkdownSegment{
		Kind:          SegmentHTMLContainer,
		StartLine:     blockLines[0].num,
		EndLine:       blockLines[len(blockLines)-1].num,
		ContainerKind: openInfo.kind,
		Tag:           openInfo.tag,
		Align:         openInfo.align,
		Open:          openInfo.open,
		Summary:       openInfo.summary,
	}

	inner := blockLines[1 : len(blockLines)-1]

	// Handle <summary> spanning or following <details>.
	if openInfo.kind == HTMLDetails && len(seg.Summary) == 0 {
		if openInfo.openSum {
			sumHTML, consumed := consumeUntilClosingTag(openInfo.sumBuf, inner, "summary")
			seg.Summary = parseHTMLRichInline(sumHTML)
			inner = inner[consumed:]
		} else {
			summaryNodes, consumed := extractLeadingSummary(inner)
			if consumed > 0 {
				seg.Summary = summaryNodes
				inner = inner[consumed:]
			}
		}
	}

	// Handle trailing <figcaption> before </figure> when on its own line(s).
	var trailExtra string
	if openInfo.kind == HTMLFigure && strings.TrimSpace(trailHTML) == "" {
		capHTML, trimmed := extractTrailingFigCaption(inner)
		if capHTML != "" {
			trailExtra = capHTML
			inner = trimmed
		}
	}

	if strings.TrimSpace(openInfo.leadHTML) != "" {
		seg.LeadNodes = parseHTMLRichInline(openInfo.leadHTML)
	}

	if rawTrail := strings.TrimSpace(trailExtra + "\n" + trailHTML); rawTrail != "" {
		seg.TrailNodes = parseHTMLRichInline(rawTrail)
	}

	// Trim outer blank lines from inner Markdown lines before recursive split.
	for len(inner) > 0 && strings.TrimSpace(inner[0].text) == "" {
		inner = inner[1:]
	}
	for len(inner) > 0 && strings.TrimSpace(inner[len(inner)-1].text) == "" {
		inner = inner[:len(inner)-1]
	}

	if len(inner) > 0 {
		if children, ok := splitContainerLines(inner, depth+1); ok {
			seg.Children = children
		} else {
			seg.Children = []MarkdownSegment{makeMarkdownSegment(inner)}
		}
	}

	return seg
}

func isMultilineContainerTag(tag string, align HTMLAlign) (HTMLNodeKind, bool) {
	switch tag {
	case "details":
		return HTMLDetails, true
	case "center":
		return HTMLContainer, true
	case "figure":
		return HTMLFigure, true
	case "div", "section", "article", "header", "footer", "main":
		return HTMLContainer, true
	case "p":
		// Only promote multiline <p> to a Markdown container when it has explicit
		// alignment or styling; plain <p> blocks stay handled by single-block HTML.
		if align != HTMLAlignNone {
			return HTMLContainer, true
		}
		return 0, false
	default:
		return 0, false
	}
}

// parseMultilineContainerOpen checks whether line begins with an unclosed
// container opening tag such as <details>, <div align="center">, <center>,
// <figure>, or <p align="center">.
func parseMultilineContainerOpen(line string) (containerOpenInfo, bool) {
	z := xhtml.NewTokenizer(strings.NewReader(line))
	tt := z.Next()
	if tt != xhtml.StartTagToken {
		return containerOpenInfo{}, false
	}
	nameBytes, hasAttr := z.TagName()
	tag := strings.ToLower(string(nameBytes))

	var align HTMLAlign
	if tag == "center" {
		align = HTMLAlignCenter
	}
	var openAttr bool
	for hasAttr {
		var k, v []byte
		k, v, hasAttr = z.TagAttr()
		key := strings.ToLower(string(k))
		val := string(v)
		switch key {
		case "align":
			if a := parseAlignValue(val); a != HTMLAlignNone {
				align = a
			}
		case "style":
			for decl := range strings.SplitSeq(val, ";") {
				prop, pval, ok := strings.Cut(decl, ":")
				if ok && strings.EqualFold(strings.TrimSpace(prop), "text-align") {
					if a := parseAlignValue(pval); a != HTMLAlignNone {
						align = a
					}
				}
			}
		case "open":
			openAttr = true
		}
	}

	kind, ok := isMultilineContainerTag(tag, align)
	if !ok {
		return containerOpenInfo{}, false
	}

	// Ensure the rest of this line does not already close the container tag.
	firstRawLen := len(z.Raw())
	rest := line[min(firstRawLen, len(line)):]
	depth := 1
	var (
		inSummary   bool
		sumClosed   bool
		sumBuilder  strings.Builder
		leadBuilder strings.Builder
	)

	if strings.TrimSpace(rest) != "" {
		rz := xhtml.NewTokenizer(strings.NewReader(rest))
		for {
			rt := rz.Next()
			if rt == xhtml.ErrorToken {
				break
			}
			rawTok := string(rz.Raw())
			switch rt {
			case xhtml.StartTagToken:
				tn, _ := rz.TagName()
				tname := strings.ToLower(string(tn))
				if tname == tag {
					depth++
				}
				if kind == HTMLDetails && tname == "summary" && !inSummary && !sumClosed {
					inSummary = true
					continue
				}
				if inSummary {
					sumBuilder.WriteString(rawTok)
				} else {
					leadBuilder.WriteString(rawTok)
				}
			case xhtml.EndTagToken:
				tn, _ := rz.TagName()
				tname := strings.ToLower(string(tn))
				if kind == HTMLDetails && tname == "summary" && inSummary {
					inSummary = false
					sumClosed = true
					continue
				}
				if tname == tag {
					depth--
					if depth == 0 {
						// Closed on the same line; not a multiline container.
						return containerOpenInfo{}, false
					}
				}
				if inSummary {
					sumBuilder.WriteString(rawTok)
				} else {
					leadBuilder.WriteString(rawTok)
				}
			default:
				if inSummary {
					sumBuilder.WriteString(rawTok)
				} else {
					leadBuilder.WriteString(rawTok)
				}
			}
		}
	}

	info := containerOpenInfo{
		tag:      tag,
		kind:     kind,
		align:    align,
		open:     openAttr,
		leadHTML: strings.TrimSpace(leadBuilder.String()),
	}
	if sumClosed {
		info.summary = parseHTMLRichInline(sumBuilder.String())
	} else if inSummary {
		info.openSum = true
		info.sumBuf = sumBuilder.String()
	}
	return info, true
}

// findMatchingContainerClose scans forward from openIdx+1 to find the matching
// closing tag for tag, tracking nested tags of the same name and skipping
// fenced code blocks and HTML comments.
func findMatchingContainerClose(lines []srcLine, openIdx int, tag string) (closeIdx int, trailHTML string, ok bool) {
	depth := 1
	var fence fenceMarker
	inComment := false

	for i := openIdx + 1; i < len(lines); i++ {
		ln := lines[i].text
		content, indent := (blockLine{text: ln}).indent(4)
		trimmed := strings.TrimSpace(content.text)

		if fence.marker != 0 {
			if indent < 4 && fence.closes(content.text) {
				fence = fenceMarker{}
			}
			continue
		}
		if inComment {
			if strings.Contains(ln, "-->") {
				inComment = false
			}
			continue
		}
		if f, _ := openingFence(content.text, indent); f.marker != 0 {
			fence = f
			continue
		}
		if strings.HasPrefix(trimmed, "<!--") {
			if !commentClosesOnLine(trimmed) {
				inComment = true
			}
			continue
		}
		if !strings.ContainsRune(ln, '<') {
			continue
		}

		// Mask inline backtick code spans so `</div>` inside prose never closes
		// an outer container.
		masked := maskInlineCodeSpans(ln)
		z := xhtml.NewTokenizer(strings.NewReader(masked))
		offset := 0
		for {
			tt := z.Next()
			if tt == xhtml.ErrorToken {
				break
			}
			rawTok := string(z.Raw())
			tokStart := offset
			offset += len(rawTok)
			switch tt {
			case xhtml.StartTagToken:
				tn, _ := z.TagName()
				if strings.EqualFold(string(tn), tag) {
					depth++
				}
			case xhtml.EndTagToken:
				tn, _ := z.TagName()
				if strings.EqualFold(string(tn), tag) {
					depth--
					if depth == 0 {
						// Only close when nothing substantive trails the closing tag.
						after := strings.TrimSpace(ln[min(offset, len(ln)):])
						if after == "" || IsHTMLComment(after) {
							before := strings.TrimSpace(ln[:min(tokStart, len(ln))])
							return i, before, true
						}
						// Trailing content on the same line means we shouldn't split mid-line.
						return 0, "", false
					}
				}
			}
		}
	}
	return 0, "", false
}

func extractLeadingSummary(lines []srcLine) ([]HTMLNode, int) {
	idx := 0
	for idx < len(lines) && strings.TrimSpace(lines[idx].text) == "" {
		idx++
	}
	if idx >= len(lines) {
		return nil, 0
	}
	trimmed := strings.TrimSpace(lines[idx].text)
	if !startsWithTag(trimmed, "summary") {
		return nil, 0
	}
	// Strip the opening <summary ...> token.
	z := xhtml.NewTokenizer(strings.NewReader(trimmed))
	if z.Next() != xhtml.StartTagToken {
		return nil, 0
	}
	openLen := len(z.Raw())
	rest := trimmed[min(openLen, len(trimmed)):]
	sumHTML, consumed := consumeUntilClosingTag(rest, lines[idx+1:], "summary")
	if consumed == 0 && !containsClosingTag(rest, "summary") {
		return nil, 0
	}
	return parseHTMLRichInline(sumHTML), idx + 1 + consumed
}

// parseHTMLRichInline parses an HTML snippet that may consist solely of plain
// text (such as the body of a <summary> or text trailing an opening container tag).
func parseHTMLRichInline(raw string) []HTMLNode {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	frag := ParseHTML("<span>" + raw + "</span>")
	if !frag.Handled {
		return nil
	}
	return frag.Nodes
}

// maskInlineCodeSpans replaces the content of backtick code spans with spaces
// of identical byte length so HTML tag scanning ignores tags inside inline code.
func maskInlineCodeSpans(s string) string {
	if !strings.ContainsRune(s, '`') {
		return s
	}
	buf := []byte(s)
	n := len(buf)
	for i := 0; i < n; {
		if buf[i] != '`' {
			i++
			continue
		}
		j := i
		for j < n && buf[j] == '`' {
			j++
		}
		ticks := j - i
		// Search for matching closing run of exact length ticks.
		k := j
		found := -1
		for k < n {
			if buf[k] != '`' {
				k++
				continue
			}
			m := k
			for m < n && buf[m] == '`' {
				m++
			}
			if m-k == ticks {
				found = m
				break
			}
			k = m
		}
		if found < 0 {
			i = j
			continue
		}
		for p := i; p < found; p++ {
			buf[p] = ' '
		}
		i = found
	}
	return string(buf)
}

func consumeUntilClosingTag(initial string, rest []srcLine, tag string) (string, int) {
	var b strings.Builder
	if before, closed := splitBeforeClosingTag(initial, tag); closed {
		b.WriteString(before)
		return b.String(), 0
	}
	b.WriteString(initial)
	for i, l := range rest {
		b.WriteByte('\n')
		if before, closed := splitBeforeClosingTag(l.text, tag); closed {
			b.WriteString(before)
			return b.String(), i + 1
		}
		b.WriteString(l.text)
	}
	return b.String(), 0
}

func splitBeforeClosingTag(s, tag string) (string, bool) {
	z := xhtml.NewTokenizer(strings.NewReader(s))
	offset := 0
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			return s, false
		}
		rawTok := string(z.Raw())
		if tt == xhtml.EndTagToken {
			tn, _ := z.TagName()
			if strings.EqualFold(string(tn), tag) {
				return s[:min(offset, len(s))], true
			}
		}
		offset += len(rawTok)
	}
}

func containsClosingTag(s, tag string) bool {
	_, closed := splitBeforeClosingTag(s, tag)
	return closed
}

func startsWithTag(trimmed, tag string) bool {
	if !strings.HasPrefix(trimmed, "<") {
		return false
	}
	z := xhtml.NewTokenizer(strings.NewReader(trimmed))
	if z.Next() != xhtml.StartTagToken {
		return false
	}
	tn, _ := z.TagName()
	return strings.EqualFold(string(tn), tag)
}

func extractTrailingFigCaption(lines []srcLine) (string, []srcLine) {
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1].text) == "" {
		end--
	}
	if end == 0 {
		return "", lines
	}
	last := strings.TrimSpace(lines[end-1].text)
	if !containsClosingTag(last, "figcaption") {
		return "", lines
	}
	for i := end - 1; i >= 0; i-- {
		if startsWithTag(strings.TrimSpace(lines[i].text), "figcaption") {
			var b strings.Builder
			for j := i; j < end; j++ {
				if j > i {
					b.WriteByte('\n')
				}
				b.WriteString(lines[j].text)
			}
			return b.String(), lines[:i]
		}
	}
	return "", lines
}

func commentClosesOnLine(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "<!--") {
		return true
	}
	return strings.Contains(trimmed[4:], "-->")
}

// collectTopLevelLinkDefs extracts single-line top-level Markdown link reference
// definitions ("[label]: url") outside code fences so segmented views retain
// reference-style link resolution.
func collectTopLevelLinkDefs(lines []srcLine) string {
	var defs []string
	var fence fenceMarker
	for _, l := range lines {
		content, indent := (blockLine{text: l.text}).indent(4)
		if fence.marker != 0 {
			if indent < 4 && fence.closes(content.text) {
				fence = fenceMarker{}
			}
			continue
		}
		if f, _ := openingFence(content.text, indent); f.marker != 0 {
			fence = f
			continue
		}
		if indent >= 4 {
			continue
		}
		s := content.text
		if !strings.HasPrefix(s, "[") || strings.HasPrefix(s, "[^") {
			continue
		}
		closeIdx := strings.Index(s, "]:")
		if closeIdx <= 1 {
			continue
		}
		rest := strings.TrimSpace(s[closeIdx+2:])
		if rest == "" {
			continue
		}
		defs = append(defs, s)
	}
	return strings.Join(defs, "\n")
}
