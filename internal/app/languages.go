package app

import (
	"path"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/csvtable"
)

var (
	arkTSOnce sync.Once
	arkTSLang *editor.Language
)

type arkTSTokenizer struct {
	base editor.Tokenizer
}

func (t arkTSTokenizer) Tokenize(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	n0 := len(tokens)
	tokens, next := t.base.Tokenize(line, state, tokens)
	start := 0
	for i := n0; i < len(tokens); i++ {
		end := tokens[i].End
		if start >= 0 && end <= len(line) && start < end &&
			(tokens[i].Kind == editor.TokenVariable || tokens[i].Kind == editor.TokenText) &&
			line[start:end] == "struct" {
			tokens[i].Kind = editor.TokenKeyword
		}
		start = end
	}
	return tokens, next
}

func arkTSLanguage() *editor.Language {
	arkTSOnce.Do(func() {
		ts := editor.LanguageFor("x.ts")
		if ts == nil {
			return
		}
		lang := *ts
		lang.Name = "ArkTS"
		lang.Extensions = []string{".ets"}
		lang.Filenames = nil
		lang.Interpreters = nil
		if ts.Tokenizer != nil {
			lang.Tokenizer = arkTSTokenizer{base: ts.Tokenizer}
		}
		arkTSLang = &lang
	})
	return arkTSLang
}

func isArkTSPath(filePath string) bool {
	base := path.Base(strings.ReplaceAll(filePath, "\\", "/"))
	return strings.EqualFold(path.Ext(base), ".ets")
}

func isAstroPath(filePath string) bool {
	base := path.Base(strings.ReplaceAll(filePath, "\\", "/"))
	return strings.EqualFold(path.Ext(base), ".astro")
}

// languageFor matches editor.LanguageFor and also recognizes .ets files as
// ArkTS, .astro files as Astro, CMakeLists.txt / .cmake files as CMake, and
// .csv, .tsv and .tab files as CSV or TSV.
func languageFor(filePath string) *editor.Language {
	if csvtable.IsTablePath(filePath) {
		return csvLanguage(csvtable.Delimiter(filePath, ""))
	}
	if astroLanguage != nil && isAstroPath(filePath) {
		return astroLanguage
	}
	if isArkTSPath(filePath) {
		return arkTSLanguage()
	}
	if isCMakePath(filePath) {
		return cmakeLanguage()
	}
	return editor.LanguageFor(filePath)
}

// languageForText matches editor.LanguageForText and also recognizes .ets
// files as ArkTS, .astro files as Astro, CMakeLists.txt / .cmake files as
// CMake, and .csv, .tsv and .tab files as CSV or TSV, finding a CSV's
// delimiter in text.
func languageForText(filePath, text string) *editor.Language {
	if csvtable.IsTablePath(filePath) {
		return csvLanguage(csvtable.Delimiter(filePath, text))
	}
	if astroLanguage != nil && isAstroPath(filePath) {
		return astroLanguage
	}
	if isArkTSPath(filePath) {
		return arkTSLanguage()
	}
	if isCMakePath(filePath) {
		return cmakeLanguage()
	}
	return editor.LanguageForText(filePath, text)
}

// languageForDoc is the language of a document of filePath holding text:
// languageFor's, with a CSV's delimiter found in text.
func languageForDoc(filePath, text string) *editor.Language {
	if csvtable.IsTablePath(filePath) {
		return languageForText(filePath, text)
	}
	return languageFor(filePath)
}

// allLanguages returns editor.Languages() plus ArkTS, Astro, CMake, CSV and
// TSV for the status bar language menu.
func allLanguages() []*editor.Language {
	base := editor.Languages()
	arkTS := arkTSLanguage()
	cmake := cmakeLanguage()
	out := make([]*editor.Language, len(base), len(base)+5)
	copy(out, base)
	if arkTS != nil {
		out = append(out, arkTS)
	}
	if astroLanguage != nil {
		out = append(out, astroLanguage)
	}
	if cmake != nil {
		out = append(out, cmake)
	}
	return append(out, csvLanguage(csvtable.Comma), csvLanguage(csvtable.Tab))
}

// astroLanguage is the syntax language of Astro components. MyGo does not
// list Astro, so its markup is highlighted with MyGo's Svelte tokenizer,
// which already handles HTML, {...} expressions, <script> and <style>.
var astroLanguage = newAstroLanguage()

const (
	// astroFrontmatterState marks a line inside Astro's frontmatter fence.
	// The low bits hold the TypeScript tokenizer's state.
	astroFrontmatterState = uint64(1) << 63
	// astroStartedState marks that the first line was read, so a later line
	// of dashes does not open frontmatter again. MyGo's markup tokenizer
	// state uses bits 0-55, leaving both bits free.
	astroStartedState = uint64(1) << 62
)

func newAstroLanguage() *editor.Language {
	svelte := editor.LanguageFor("component.svelte")
	typescript := editor.LanguageFor("component.ts")
	if svelte == nil {
		svelte = editor.LanguageFor("component.html")
	}
	if svelte == nil || typescript == nil {
		return nil
	}
	return &editor.Language{
		Name:           "Astro",
		Extensions:     []string{".astro"},
		BlockComment:   [2]string{"<!--", "-->"},
		Brackets:       append([]editor.BracketPair(nil), svelte.Brackets...),
		AutoClose:      append([]editor.BracketPair(nil), svelte.AutoClose...),
		IncreaseIndent: svelte.IncreaseIndent,
		DecreaseIndent: svelte.DecreaseIndent,
		WordChars:      svelte.WordChars,
		TabSize:        svelte.TabSize,
		Tokenizer:      astroTokenizer{markup: svelte.Tokenizer, typescript: typescript.Tokenizer},
	}
}

// astroTokenizer reads Astro files: the frontmatter between the opening
// and closing --- lines is TypeScript, and the rest is Svelte-like markup.
type astroTokenizer struct {
	markup     editor.Tokenizer
	typescript editor.Tokenizer
}

func (t astroTokenizer) Tokenize(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	if state&astroFrontmatterState != 0 {
		if astroFence(line) {
			return append(tokens, editor.Token{End: len(line), Kind: editor.TokenMeta}), astroStartedState
		}
		tokens, inner := t.typescript.Tokenize(line, state&^astroFrontmatterState, tokens)
		return tokens, astroFrontmatterState | inner
	}
	if state&astroStartedState == 0 && astroFence(line) {
		return append(tokens, editor.Token{End: len(line), Kind: editor.TokenMeta}), astroFrontmatterState
	}
	tokens, inner := t.markup.Tokenize(line, state&^astroStartedState, tokens)
	return tokens, astroStartedState | inner
}

// astroFence reports whether line is a frontmatter fence.
func astroFence(line string) bool {
	return strings.TrimSpace(line) == "---"
}
