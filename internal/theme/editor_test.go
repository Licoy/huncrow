package theme

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestDimTokenKind(t *testing.T) {
	if got := DimTokenKind(editor.TokenKeyword, UnnecessaryTokensNone); got != editor.TokenKeyword {
		t.Fatalf("none mode changed kind to %v", got)
	}
	if got := DimTokenKind(editor.TokenComment, UnnecessaryTokensFull); got != editor.TokenComment {
		t.Fatalf("full mode changed comment to %v", got)
	}
	if got := DimTokenKind(editor.TokenComment, UnnecessaryTokensMinimal); got != editor.TokenComment {
		t.Fatalf("minimal mode changed comment to %v", got)
	}
	if got := DimTokenKind(editor.TokenKeyword, UnnecessaryTokensMinimal); got != editor.TokenInvalid {
		t.Fatalf("minimal mode keyword = %v, want TokenInvalid", got)
	}

	fullCases := []struct {
		in   editor.TokenKind
		want editor.TokenKind
	}{
		{editor.TokenText, editor.TokenInvalid},
		{editor.TokenVariable, editor.TokenInvalid},
		{editor.TokenPunctuation, editor.TokenInvalid},
		{editor.TokenOperator, editor.TokenInvalid},
		{editor.TokenKeyword, editor.TokenHeading},
		{editor.TokenTag, editor.TokenHeading},
		{editor.TokenString, editor.TokenCode},
		{editor.TokenEscape, editor.TokenCode},
		{editor.TokenRegexp, editor.TokenCode},
		{editor.TokenType, editor.TokenEmphasis},
		{editor.TokenAttribute, editor.TokenEmphasis},
		{editor.TokenFunction, editor.TokenStrong},
		{editor.TokenLink, editor.TokenStrong},
		{editor.TokenProperty, editor.TokenInserted},
		{editor.TokenNumber, editor.TokenDeleted},
		{editor.TokenConstant, editor.TokenDeleted},
		{editor.TokenMeta, editor.TokenMeta},
	}
	for _, tc := range fullCases {
		if got := DimTokenKind(tc.in, UnnecessaryTokensFull); got != tc.want {
			t.Errorf("DimTokenKind(%v, Full) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestEditorWithUnnecessaryLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    *Palette
	}{
		{"light", &Light},
		{"dark", &Dark},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := Editor(tc.p)
			none := EditorWithUnnecessary(tc.p, UnnecessaryTokensNone)
			if *none != *base {
				t.Fatalf("UnnecessaryTokensNone differed from Editor")
			}

			minimal := EditorWithUnnecessary(tc.p, UnnecessaryTokensMinimal)
			wantDimText := tc.p.Text.Alpha(EditorUnnecessaryAlpha)
			if minimal.Tokens[editor.TokenInvalid] != (editor.TokenStyle{Color: wantDimText}) {
				t.Fatalf("minimal TokenInvalid = %+v, want %+v", minimal.Tokens[editor.TokenInvalid], wantDimText)
			}
			for _, preserve := range []editor.TokenKind{
				editor.TokenHeading, editor.TokenEmphasis, editor.TokenStrong,
				editor.TokenCode, editor.TokenInserted, editor.TokenDeleted,
			} {
				if minimal.Tokens[preserve] != base.Tokens[preserve] {
					t.Errorf("minimal mode modified token %v: got %+v, want %+v", preserve, minimal.Tokens[preserve], base.Tokens[preserve])
				}
			}

			full := EditorWithUnnecessary(tc.p, UnnecessaryTokensFull)
			wantDimmed := map[editor.TokenKind]ui.Color{
				editor.TokenInvalid:  tc.p.Text.Alpha(EditorUnnecessaryAlpha),
				editor.TokenHeading:  tc.p.Syntax.Keyword.Alpha(EditorUnnecessaryAlpha),
				editor.TokenCode:     tc.p.Syntax.String.Alpha(EditorUnnecessaryAlpha),
				editor.TokenEmphasis: tc.p.Syntax.Type.Alpha(EditorUnnecessaryAlpha),
				editor.TokenStrong:   tc.p.Syntax.Function.Alpha(EditorUnnecessaryAlpha),
				editor.TokenInserted: tc.p.Syntax.Field.Alpha(EditorUnnecessaryAlpha),
				editor.TokenDeleted:  tc.p.Syntax.Number.Alpha(EditorUnnecessaryAlpha),
			}
			for kind, wantColor := range wantDimmed {
				got := full.Tokens[kind]
				if got.Color != wantColor || got.Bold || got.Italic {
					t.Errorf("full mode token %v = %+v, want regular %+v", kind, got, wantColor)
				}
				if got.Color.A == 0 || got.Color.A >= 255 {
					t.Errorf("full mode token %v alpha = %d, want translucent (1..254)", kind, got.Color.A)
				}
			}
			for _, normal := range []editor.TokenKind{
				editor.TokenText, editor.TokenKeyword, editor.TokenType, editor.TokenFunction,
				editor.TokenVariable, editor.TokenProperty, editor.TokenConstant, editor.TokenNumber,
				editor.TokenString, editor.TokenEscape, editor.TokenRegexp, editor.TokenComment,
				editor.TokenOperator, editor.TokenPunctuation, editor.TokenTag, editor.TokenAttribute,
				editor.TokenMeta, editor.TokenLink,
			} {
				if full.Tokens[normal] != base.Tokens[normal] {
					t.Errorf("full mode changed normal token %v: got %+v, want %+v", normal, full.Tokens[normal], base.Tokens[normal])
				}
			}
		})
	}
}

func TestEditorWithUnnecessaryZeroSyntaxFallback(t *testing.T) {
	p := Palette{Text: Light.Text}
	full := EditorWithUnnecessary(&p, UnnecessaryTokensFull)
	want := Light.Text.Alpha(EditorUnnecessaryAlpha)
	if got := full.Tokens[editor.TokenHeading].Color; got != want {
		t.Fatalf("zero syntax keyword fallback = %+v, want %+v", got, want)
	}
}
