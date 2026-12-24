package theme

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// Editor returns the code editor's colors in p: the editor on the base,
// the caret in the accent, and the syntax colors of the design system.
func Editor(p *Palette) *editor.Theme {
	s := p.Syntax
	t := &editor.Theme{
		Background:        p.InsetFill(),
		Text:              p.Text,
		LineNumber:        p.Text3,
		ActiveLineNumber:  p.Text,
		ActiveLine:        p.CurLine,
		Selection:         p.Select,
		InactiveSelection: p.Hover,
		Cursor:            p.Accent,
		IndentGuide:       p.Guide,
		ActiveIndentGuide: p.Line,
		WrapGuide:         p.Guide,
		Whitespace:        p.Text3.Alpha(0.5),
		Error:             p.Deleted,
		Warning:           p.Warning,
		Info:              p.Info,
		Hint:              p.Hint,
		Added:             p.Added,
		Deleted:           p.Deleted,
		Modified:          p.Modified,
	}
	for kind, c := range map[editor.TokenKind]ui.Color{
		editor.TokenKeyword:     s.Keyword,
		editor.TokenFunction:    s.Function,
		editor.TokenType:        s.Type,
		editor.TokenString:      s.String,
		editor.TokenEscape:      s.String,
		editor.TokenRegexp:      s.String,
		editor.TokenNumber:      s.Number,
		editor.TokenConstant:    s.Number,
		editor.TokenComment:     s.Comment,
		editor.TokenOperator:    s.Punct,
		editor.TokenPunctuation: s.Punct,
		editor.TokenProperty:    s.Field,
		editor.TokenVariable:    p.Text,
		editor.TokenTag:         s.Keyword,
		editor.TokenAttribute:   s.Type,
		editor.TokenMeta:        s.Comment,
		editor.TokenHeading:     s.Function,
		editor.TokenLink:        s.Function,
		editor.TokenCode:        s.String,
		editor.TokenInserted:    p.Added,
		editor.TokenDeleted:     p.Deleted,
		editor.TokenInvalid:     p.Deleted,
	} {
		t.Tokens[kind] = editor.TokenStyle{Color: c}
	}
	t.Tokens[editor.TokenComment] = editor.TokenStyle{Color: s.Comment, Italic: true}
	t.Tokens[editor.TokenHeading] = editor.TokenStyle{Color: s.Function, Bold: true}
	t.Tokens[editor.TokenStrong] = editor.TokenStyle{Bold: true}
	t.Tokens[editor.TokenEmphasis] = editor.TokenStyle{Italic: true}
	return t
}

// CSVColumnTokens are the token kinds that color the columns of a CSV or TSV
// source, in turn, as Rainbow CSV does: kinds with distinct syntax colors in
// Editor, so the columns follow the palette, light, dark or custom.
var CSVColumnTokens = [...]editor.TokenKind{
	editor.TokenVariable,
	editor.TokenKeyword,
	editor.TokenFunction,
	editor.TokenString,
	editor.TokenNumber,
	editor.TokenType,
}

// UnnecessaryTokenMode selects how EditorWithUnnecessary allocates dimmed
// editor.TokenKind slots for LSP DiagnosticTag.Unnecessary ranges.
type UnnecessaryTokenMode uint8

const (
	// UnnecessaryTokensNone keeps the standard editor token palette unchanged.
	UnnecessaryTokensNone UnnecessaryTokenMode = iota
	// UnnecessaryTokensMinimal uses only TokenInvalid (never emitted by any
	// built-in lexer), safe for Markdown and Diff buffers.
	UnnecessaryTokensMinimal
	// UnnecessaryTokensFull uses the 7 prose, diff, and invalid slots never
	// emitted by code lexers so dimmed unused code preserves syntax colors.
	UnnecessaryTokensFull
)

// DimTokenKind maps kind to its dimmed counterpart under mode. Comments remain
// TokenComment so editor folding and bracket matching continue treating them as
// comments, and strings map to TokenCode in full mode to preserve bracket
// exclusion.
func DimTokenKind(kind editor.TokenKind, mode UnnecessaryTokenMode) editor.TokenKind {
	if mode == UnnecessaryTokensNone {
		return kind
	}
	if kind == editor.TokenComment {
		return editor.TokenComment
	}
	if mode == UnnecessaryTokensMinimal {
		return editor.TokenInvalid
	}
	switch kind {
	case editor.TokenKeyword, editor.TokenTag:
		return editor.TokenHeading
	case editor.TokenString, editor.TokenEscape, editor.TokenRegexp:
		return editor.TokenCode
	case editor.TokenType, editor.TokenAttribute:
		return editor.TokenEmphasis
	case editor.TokenFunction, editor.TokenLink:
		return editor.TokenStrong
	case editor.TokenProperty:
		return editor.TokenInserted
	case editor.TokenNumber, editor.TokenConstant:
		return editor.TokenDeleted
	case editor.TokenMeta:
		return editor.TokenMeta
	default:
		return editor.TokenInvalid
	}
}

// EditorWithUnnecessary returns Editor(p) with dimmed token slots configured
// for mode so unused code ranges render at reduced opacity while preserving
// normal syntax tokens across light, dark, and custom palettes.
func EditorWithUnnecessary(p *Palette, mode UnnecessaryTokenMode) *editor.Theme {
	t := Editor(p)
	if mode == UnnecessaryTokensNone {
		return t
	}
	dim := func(c ui.Color) ui.Color {
		if c.A == 0 {
			c = p.Text
		}
		return c.Alpha(EditorUnnecessaryAlpha)
	}
	s := p.Syntax
	t.Tokens[editor.TokenInvalid] = editor.TokenStyle{Color: dim(p.Text)}
	if mode == UnnecessaryTokensFull {
		t.Tokens[editor.TokenHeading] = editor.TokenStyle{Color: dim(s.Keyword)}
		t.Tokens[editor.TokenCode] = editor.TokenStyle{Color: dim(s.String)}
		t.Tokens[editor.TokenEmphasis] = editor.TokenStyle{Color: dim(s.Type)}
		t.Tokens[editor.TokenStrong] = editor.TokenStyle{Color: dim(s.Function)}
		t.Tokens[editor.TokenInserted] = editor.TokenStyle{Color: dim(s.Field)}
		t.Tokens[editor.TokenDeleted] = editor.TokenStyle{Color: dim(s.Number)}
	}
	return t
}

// Tree returns the theme of a tree of rows, as the file tree, built on
// the window's theme base: selected rows sit on the translucent accent with
// accent foreground, and the pointer's row uses the hover gray.
func Tree(base *ui.Theme, p *Palette) *ui.Theme {
	t := *base
	t.Accent = p.Select
	t.InactiveAccent = t.Accent
	t.AccentText = p.AccentText
	t.SurfaceHover = p.Hover
	t.Background = p.InsetFill()
	t.Radius = RadiusS
	return &t
}
