package theme

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// Markdown returns the native Markdown preview theme for palette p using only
// design-system tokens and the editor syntax palette.
func Markdown(p *Palette, fontSize float32, codeFont string) *markdown.Theme {
	if fontSize <= 0 {
		fontSize = FontMarkdownBody
	}
	if codeFont == "" {
		codeFont = CodeFont
	}
	return &markdown.Theme{
		FontSize:       fontSize,
		CodeFont:       codeFont,
		LineHeight:     MarkdownLineHeight,
		CodeLineHeight: MarkdownCodeLineHeight,
		Text:           p.Text,
		Muted:          p.Text2,
		Link:           p.AccentText,
		Strong:         p.Text,
		StrongWeight:   WeightSemibold,
		Code:           p.Text,
		CodeBackground: p.InsetChrome(),
		CodeSize:       MarkdownCodeSize,
		BlockSpacing:   MarkdownBlockSpacing,
		ItemSpacing:    MarkdownItemSpacing,
		ListIndent:     MarkdownListIndent,
		QuoteBar:       p.Accent,
		QuoteText:      p.Text2,
		QuoteBarWidth:  MarkdownQuoteBarWidth,
		Alerts: [5]ui.Color{
			p.Info,
			p.Added,
			p.AccentText,
			p.Warning,
			p.Deleted,
		},
		Rule:                p.Line,
		CodeBlockBackground: p.InsetChrome(),
		CodeBlockBorder:     p.Line,
		CodeBlockRadius:     RadiusM,
		CodeBlockPadding:    MarkdownCodeBlockPad,
		CodeColors:          Editor(p),
		TableBorder:         p.Line,
		TableHeader:         p.InsetChrome(),
		TableStripe:         p.CurLine,
		TableCellPadding:    [2]float32{MarkdownTablePadX, MarkdownTablePadY},
		TableMaxColumn:      MarkdownTableMaxCol,
		Mark:                p.WarnSoft,
		Checkbox:            p.Accent,
		Headings: [6]markdown.HeadingStyle{
			{Size: 1.75, Weight: WeightBold, Color: p.Text, Top: 1.4, Bottom: 0.6, Rule: true},
			{Size: 1.4, Weight: WeightBold, Color: p.Text, Top: 1.3, Bottom: 0.5, Rule: true},
			{Size: 1.2, Weight: WeightSemibold, Color: p.Text, Top: 1.15, Bottom: 0.45},
			{Size: 1.05, Weight: WeightSemibold, Color: p.Text, Top: 1.0, Bottom: 0.4},
			{Size: 0.95, Weight: WeightSemibold, Color: p.Text2, Top: 0.9, Bottom: 0.35},
			{Size: 0.9, Weight: WeightSemibold, Color: p.Text3, Top: 0.85, Bottom: 0.35},
		},
	}
}

// AIMarkdown returns a compact Markdown theme for AI chat messages and muted
// thought blocks, keeping code block syntax highlighting aligned with the editor.
func AIMarkdown(p *Palette, fontSize float32, codeFont string, muted bool) *markdown.Theme {
	if fontSize <= 0 {
		fontSize = FontBody
	}
	t := Markdown(p, fontSize, codeFont)
	t.LineHeight = 1.5
	t.BlockSpacing = 0.6
	t.ItemSpacing = 0.25
	t.CodeBlockPadding = 0.65
	t.Headings = [6]markdown.HeadingStyle{
		{Size: 1.3, Weight: WeightBold, Color: p.Text, Top: 0.9, Bottom: 0.4},
		{Size: 1.2, Weight: WeightBold, Color: p.Text, Top: 0.8, Bottom: 0.35},
		{Size: 1.1, Weight: WeightSemibold, Color: p.Text, Top: 0.7, Bottom: 0.3},
		{Size: 1.05, Weight: WeightSemibold, Color: p.Text, Top: 0.65, Bottom: 0.25},
		{Size: 1.0, Weight: WeightSemibold, Color: p.Text2, Top: 0.6, Bottom: 0.25},
		{Size: 0.95, Weight: WeightSemibold, Color: p.Text3, Top: 0.55, Bottom: 0.25},
	}
	if muted {
		t.Text = p.Text2
		t.Strong = p.Text2
		t.Code = p.Text2
		t.QuoteText = p.Text3
		for i := range t.Headings {
			t.Headings[i].Color = p.Text2
		}
	}
	return t
}
