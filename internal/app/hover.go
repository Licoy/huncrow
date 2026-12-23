package app

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const hoverTimeout = time.Second

// hoverTabState tracks in-flight hover requests and content format for a tab.
type hoverTabState struct {
	gen      uint64
	cancel   context.CancelFunc
	markdown bool
	// def is set while the editor's hover card shows go-to-definition
	// feedback rather than a hover.
	def bool
	// panel is bound to the hover card so the window's focus guard can tell
	// that selectable text inside the card (an overlay outside rootHandle)
	// holds the keyboard.
	panel ui.Handle
}

// hoverFocusWithin reports whether the keyboard is inside an editor's hover
// card. The card is built in an overlay, outside rootHandle, so the root focus
// guard must not take the focus back while its text is being selected.
func (w *Workbench) hoverFocusWithin(c *ui.Context) bool {
	for gi := range w.editorHandles {
		if t := w.activeTabIn(gi); t != nil && t.hover.panel.FocusWithin(c) {
			return true
		}
	}
	return false
}

// requestHover handles editor.State.OnHover for t.
func (w *Workbench) requestHover(t *docTab, req editor.HoverRequest) {
	if t != nil && !w.lsp.def.showPopover() {
		t.hover.def = false
	}
	if !lspEligible(t) {
		return
	}
	w.syncTabDocument(t)

	t.hover.gen++
	if t.hover.cancel != nil {
		t.hover.cancel()
		t.hover.cancel = nil
	}
	if w.lsp.mgr == nil || !t.lspOpen {
		return
	}
	if t.st.Buffer.Version() != req.Version {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), hoverTimeout)
	t.hover.cancel = cancel
	gen := t.hover.gen
	lspGen := w.lsp.gen
	mgr := w.lsp.mgr
	path := t.path

	go func() {
		defer cancel()
		res, err := mgr.Hover(ctx, path, req.Offset)
		if err != nil || ctx.Err() != nil || res == nil || strings.TrimSpace(res.Contents) == "" {
			return
		}
		w.update(func() {
			if lspGen != w.lsp.gen || !w.hasTab(t) || t.st == nil || t.hover.gen != gen {
				return
			}
			if t.st.Buffer.Version() != req.Version {
				return
			}
			n := t.st.Buffer.Len()
			start := max(0, min(req.Offset, n))
			end := start
			if res.Range != nil {
				start = max(0, min(res.Range.Start, n))
				end = max(start, min(res.Range.End, n))
			}
			t.hover.markdown = res.Markdown
			t.hover.def = false
			t.st.ShowHover(start, end, res.Contents, nil)
		})
	}()
}

// renderHover builds the hover popover card: diagnostics at the hovered offset
// pinned to the top, followed by simplified Markdown rendering of LSP hover text.
func (w *Workbench) renderHover(t *docTab, c *ui.Context, panel ui.Element, h *editor.HoverCard) {
	if w.lsp.codeActions.open {
		return
	}
	p := theme.Of(c)
	if t.hover.def {
		// The card ends with the feedback, rather than turning into a hover
		// nobody asked for.
		if d := &w.lsp.def; d.tab == t && d.showPopover() {
			w.renderDefFeedback(c, p, panel)
		}
		return
	}
	diags := h.Diagnostics()
	text := strings.TrimSpace(h.Text())
	if len(diags) == 0 && text == "" {
		return
	}
	showQuickFix := len(diags) > 0 && w.canQuickFixTab(t)
	padBottom := theme.Space8
	if showQuickFix {
		padBottom = theme.Space6
	}

	panel.Bind(&t.hover.panel)
	theme.ShadowPopover.On(panel, p).Background(p.Elev).Border(theme.Hairline, p.Line).
		Radius(theme.RadiusL).Padding(theme.Space8, 0, padBottom, theme.Space10).MaxWidth(theme.HoverMaxWidth).
		Margin(0, 0, theme.Space4, 0)

	panel.Children(func() {
		ui.Scroll(c.Key("hover-scroll")).MaxHeight(theme.HoverMaxHeight).
			Padding(0, theme.ScrollbarGutter, 0, 0).Selectable().Children(func() {
			ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space8).Children(func() {
				if len(diags) > 0 {
					ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space6).Children(func() {
						for i, d := range diags {
							ui.Row(c).Gap(theme.Space6).AlignItems(ui.Stretch).Children(func() {
								ui.Box(c).Width(theme.HoverDiagBarWidth).Radius(theme.RadiusXS).
									Background(diagSeverityColor(d.Severity, p)).Shrink(0)
								ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
									ui.Text(c, d.Message).FontSize(theme.FontSmall).TextColor(p.Text)
									if d.Source != "" {
										ui.Text(c, d.Source).FontSize(theme.FontCaption).TextColor(p.Text3)
									}
								})
								msg := d.Message
								IconButton{Icon: icons.Copy, Label: locales.ProblemsCopyMessage(), Size: Compact}.
									Build(c.Key("hover-copy-" + strconv.Itoa(i))).AlignSelf(ui.Start).
									OnClick(func() { w.copyProblemText(msg) })
							})
						}
					})
					if text != "" {
						ui.Box(c).Height(theme.Hairline).Background(p.Line)
					}
				}
				if text != "" {
					renderMarkdown(c, p, text, t.hover.markdown)
				}
			})
		})
		if showQuickFix {
			ui.Box(c).Height(theme.Hairline).Background(p.Line).Margin(theme.Space6, theme.Space10, theme.Space4, 0)
			shortcut := w.shortcut(actionQuickFix).Text
			label := locales.ActionEditorQuickFix()
			ui.Row(c).AlignItems(ui.Center).Padding(0, theme.Space10, 0, 0).Children(func() {
				btn := ui.ButtonBase(c.Key("hover-quick-fix")).
					Row().AlignItems(ui.Center).Gap(theme.Space6).
					Padding(theme.Space3, theme.Space6).Radius(theme.RadiusS).
					Cursor(ui.CursorPointer).Label(label).Background(ui.Transparent)
				if btn.Hovered() {
					btn.Background(p.Hover)
				}
				btn.Children(func() {
					ui.Icon(c, icons.Thinking).FontSize(theme.IconSmall).TextColor(p.AccentText).Shrink(0)
					ui.Text(c, label).FontSize(theme.FontSmall).FontWeight(theme.WeightMedium).TextColor(p.AccentText).SingleLine()
					if shortcut != "" {
						ui.Text(c, shortcut).Font(theme.CodeFont).FontSize(theme.FontKbd).TextColor(p.Text3).SingleLine()
					}
				})
				if btn.Clicked() {
					start, end := h.Range()
					if end < start && len(diags) > 0 {
						start, end = diags[0].Start, diags[0].End
					}
					span := lsp.Range{Start: start, End: end}
					w.requestQuickFix(t, &span)
				}
			})
		}
	})
}

// mdBlockKind identifies a parsed simplified Markdown block.
type mdBlockKind int

const (
	mdParagraph mdBlockKind = iota
	mdCode
	mdHeading
	mdRule
)

// mdBlock is one block in a parsed simplified Markdown document.
type mdBlock struct {
	kind mdBlockKind
	lang string
	text string
}

// mdInlineKind identifies a styled run within a Markdown paragraph or heading.
type mdInlineKind int

const (
	mdSpanText mdInlineKind = iota
	mdSpanCode
	mdSpanBold
	mdSpanItalic
	mdSpanLink
)

// mdSpan is one inline styled run inside a Markdown paragraph.
type mdSpan struct {
	kind mdInlineKind
	text string
}

// parseMarkdown splits a Markdown document into code blocks, headings, rules,
// and paragraphs suitable for compact native UI cards.
func parseMarkdown(src string) []mdBlock {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	lines := strings.Split(src, "\n")

	var blocks []mdBlock
	var para []string
	flushPara := func() {
		if len(para) == 0 {
			return
		}
		text := strings.TrimSpace(strings.Join(para, "\n"))
		para = para[:0]
		if text != "" {
			blocks = append(blocks, mdBlock{kind: mdParagraph, text: text})
		}
	}

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		if fence, lang, ok := parseFenceOpen(trimmed); ok {
			flushPara()
			var codeLines []string
			for i++; i < len(lines); i++ {
				if isFenceClose(strings.TrimSpace(lines[i]), fence) {
					break
				}
				codeLines = append(codeLines, lines[i])
			}
			code := strings.TrimRight(strings.Join(codeLines, "\n"), "\n")
			if code != "" {
				blocks = append(blocks, mdBlock{kind: mdCode, lang: lang, text: code})
			}
			continue
		}

		if trimmed == "" {
			flushPara()
			continue
		}

		if isHorizontalRule(trimmed) {
			flushPara()
			blocks = append(blocks, mdBlock{kind: mdRule})
			continue
		}

		if heading, ok := parseHeading(trimmed); ok {
			flushPara()
			blocks = append(blocks, mdBlock{kind: mdHeading, text: heading})
			continue
		}

		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			para = append(para, "• "+strings.TrimSpace(trimmed[2:]))
			continue
		}

		para = append(para, line)
	}
	flushPara()
	return blocks
}

func parseFenceOpen(trimmed string) (fence, lang string, ok bool) {
	if len(trimmed) < 3 {
		return "", "", false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return "", "", false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return "", "", false
	}
	rest := strings.TrimSpace(trimmed[n:])
	if ch == '`' && strings.ContainsRune(rest, '`') {
		return "", "", false
	}
	return trimmed[:n], rest, true
}

func isFenceClose(trimmed, fence string) bool {
	if len(trimmed) < len(fence) {
		return false
	}
	ch := fence[0]
	for i := range len(trimmed) {
		if trimmed[i] != ch {
			return false
		}
	}
	return true
}

func isHorizontalRule(trimmed string) bool {
	if len(trimmed) < 3 {
		return false
	}
	ch := trimmed[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	count := 0
	for i := range len(trimmed) {
		switch trimmed[i] {
		case ch:
			count++
		case ' ', '\t':
		default:
			return false
		}
	}
	return count >= 3
}

func parseHeading(trimmed string) (string, bool) {
	n := 0
	for n < len(trimmed) && n < 6 && trimmed[n] == '#' {
		n++
	}
	if n == 0 || n >= len(trimmed) || trimmed[n] != ' ' {
		return "", false
	}
	text := strings.TrimSpace(strings.TrimRight(trimmed[n+1:], "#"))
	if text == "" {
		return "", false
	}
	return text, true
}

// parseMarkdownInline parses inline code (`code`), bold (**text**), italic
// (*text*), and links ([label](url)) into styled runs.
func parseMarkdownInline(src string) []mdSpan {
	var spans []mdSpan
	var plain strings.Builder
	flush := func() {
		if plain.Len() == 0 {
			return
		}
		spans = append(spans, mdSpan{kind: mdSpanText, text: plain.String()})
		plain.Reset()
	}

	for i := 0; i < len(src); {
		switch src[i] {
		case '\\':
			if i+1 < len(src) && strings.ContainsRune("\\`*_{}[]()#+-.!", rune(src[i+1])) {
				plain.WriteByte(src[i+1])
				i += 2
				continue
			}
		case '`':
			if end := strings.IndexByte(src[i+1:], '`'); end > 0 {
				flush()
				spans = append(spans, mdSpan{kind: mdSpanCode, text: src[i+1 : i+1+end]})
				i += end + 2
				continue
			}
		case '[':
			if closeBracket := strings.IndexByte(src[i+1:], ']'); closeBracket >= 0 {
				after := i + 1 + closeBracket + 1
				if after < len(src) && src[after] == '(' {
					if closeParen := strings.IndexByte(src[after+1:], ')'); closeParen >= 0 {
						label := src[i+1 : i+1+closeBracket]
						// Strip backticks inside link labels like [`fmt.Println` on pkg.go.dev](url).
						label = strings.ReplaceAll(label, "`", "")
						flush()
						if label != "" {
							spans = append(spans, mdSpan{kind: mdSpanLink, text: label})
						}
						i = after + 1 + closeParen + 1
						continue
					}
				}
			}
		case '*':
			if i+1 < len(src) && src[i+1] == '*' {
				if end := strings.Index(src[i+2:], "**"); end > 0 {
					flush()
					spans = append(spans, mdSpan{kind: mdSpanBold, text: src[i+2 : i+2+end]})
					i += end + 4
					continue
				}
			} else if end := strings.IndexByte(src[i+1:], '*'); end > 0 {
				flush()
				spans = append(spans, mdSpan{kind: mdSpanItalic, text: src[i+1 : i+1+end]})
				i += end + 2
				continue
			}
		}
		plain.WriteByte(src[i])
		i++
	}
	flush()
	if len(spans) == 0 {
		return []mdSpan{{kind: mdSpanText, text: src}}
	}
	return spans
}

func markdownUISpans(src string, p *theme.Palette) []ui.Span {
	parsed := parseMarkdownInline(src)
	out := make([]ui.Span, 0, len(parsed))
	for _, sp := range parsed {
		switch sp.kind {
		case mdSpanCode:
			out = append(out, ui.Span{
				Text:       sp.text,
				Font:       theme.CodeFont,
				Size:       theme.FontCaption,
				Color:      p.Text,
				Background: p.Hover,
				Radius:     theme.RadiusXS,
				PaddingX:   theme.Space3,
			})
		case mdSpanBold:
			out = append(out, ui.Span{Text: sp.text, Weight: theme.WeightSemibold, Color: p.Text})
		case mdSpanItalic:
			out = append(out, ui.Span{Text: sp.text, Italic: true})
		case mdSpanLink:
			out = append(out, ui.Span{Text: sp.text, Color: p.AccentText})
		default:
			out = append(out, ui.Span{Text: sp.text})
		}
	}
	return out
}

// renderMarkdown renders simplified Markdown (or plaintext when markdown is
// false) inside a column.
func renderMarkdown(c *ui.Context, p *theme.Palette, src string, markdown bool) {
	if !markdown {
		ui.Text(c, src).FontSize(theme.FontSmall).TextColor(p.Text2)
		return
	}
	blocks := parseMarkdown(src)
	ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space6).Children(func() {
		for _, b := range blocks {
			switch b.kind {
			case mdCode:
				ui.Box(c).Padding(theme.Space6, theme.Space8).Radius(theme.RadiusS).
					Background(p.Base).Border(theme.Hairline, p.Line).Children(func() {
					ui.Text(c, b.text).Font(theme.CodeFont).FontSize(theme.FontSmall).TextColor(p.Text)
				})
			case mdHeading:
				ui.RichText(c, markdownUISpans(b.text, p)...).FontSize(theme.FontUI).
					FontWeight(theme.WeightSemibold).TextColor(p.Text)
			case mdRule:
				ui.Box(c).Height(theme.Hairline).Background(p.Line)
			default:
				ui.RichText(c, markdownUISpans(b.text, p)...).FontSize(theme.FontSmall).TextColor(p.Text2)
			}
		}
	})
}
