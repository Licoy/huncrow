package app

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/snippets"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	completionTimeout  = 1500 * time.Millisecond
	completionDebounce = 80 * time.Millisecond
	completionLimit    = 50
)

// completionTabState holds per-tab completion request state and metadata for
// rendering the active completion popup.
type completionTabState struct {
	gen             uint64
	cancel          context.CancelFunc
	source          string
	meta            map[completionMetaKey]completionMeta
	rendered        []editor.Completion
	selected        int
	scrolled        *completionEdit
	buffer          *editor.Buffer
	lspGen          uint64
	menuGen         uint64
	anchor          int
	wordStart       int
	triggered       bool
	explicitEmpty   bool
	followVersion   uint64
	hasFollowVer    bool
	hasSnippetStamp bool
	snippetStateGen uint64
	snippetLib      *snippets.Library
	builtinSnippets bool
	wsGen           uint64
}

func (w *Workbench) cancelTabCompletion(t *docTab) {
	if t == nil {
		return
	}
	t.comp.gen++
	if t.comp.cancel != nil {
		t.comp.cancel()
		t.comp.cancel = nil
	}
}

func (w *Workbench) clearTabCompletionState(t *docTab) {
	if t == nil {
		return
	}
	w.cancelTabCompletion(t)
	t.comp.meta = nil
	t.comp.rendered = nil
	t.comp.scrolled = nil
	t.comp.buffer = nil
	t.comp.source = ""
	t.comp.hasSnippetStamp = false
	t.comp.snippetLib = nil
}

func (w *Workbench) invalidateCompletionsForSnippetChange() {
	for _, t := range w.tabs {
		if t == nil {
			continue
		}
		w.clearTabCompletionState(t)
		if t.st != nil && t.st.Buffer != nil {
			t.st.ShowCompletions(-1, nil)
		}
	}
}

type completionFollow int

const (
	followKeep completionFollow = iota
	followClose
	followRefresh
)

// completionFollowAction decides whether an open completion menu should stay
// as-is, close, or refresh completions after an edit. anchor is where the
// menu's replacement starts (a language server may pull it before the word)
// and wordStart where the typed word started; text[anchor:caret] is compared
// with the menu's prefix and text[wordStart:caret] must stay a word.
func completionFollowAction(text string, caret, anchor, wordStart int, menuPrefix string, triggered bool, isWord func(rune) bool) (completionFollow, string) {
	if anchor < 0 || wordStart < anchor || caret < wordStart || caret > len(text) {
		return followClose, ""
	}
	word := text[wordStart:caret]
	if !utf8.ValidString(word) {
		return followClose, ""
	}
	for _, r := range word {
		if isWord == nil || !isWord(r) {
			return followClose, ""
		}
	}
	if word == "" && !triggered {
		return followClose, ""
	}
	prefix := text[anchor:caret]
	if prefix == menuPrefix {
		return followKeep, prefix
	}
	return followRefresh, word
}

func editorWordRuneFunc(lang *editor.Language) func(rune) bool {
	extra := ""
	if lang != nil {
		extra = lang.WordChars
	}
	return func(r rune) bool {
		return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || (extra != "" && strings.ContainsRune(extra, r))
	}
}

type completionMetaKey struct {
	label   string
	detail  string
	kind    editor.CompletionKind
	snippet *editor.Snippet
}

func completionMetaKeyFor(it editor.Completion) completionMetaKey {
	return completionMetaKey{label: it.Label, detail: it.Detail, kind: it.Kind, snippet: it.Snippet}
}

type completionMeta struct {
	kind   completion.Kind
	source completion.Source
	edit   *completionEdit
}

func resolveCompletionKind(it editor.Completion, meta map[completionMetaKey]completionMeta) completion.Kind {
	if m, ok := meta[completionMetaKeyFor(it)]; ok && m.kind != 0 {
		return m.kind
	}
	return completionKindFromEditor(it.Kind)
}

// shouldTriggerCompletion reports whether an automatic (non-explicit)
// completion request at offset with prefix should be dispatched.
// Typing identifier characters triggers normally; empty prefix only triggers
// immediately after ".", "::", or "->".
func shouldTriggerCompletion(text string, offset int, prefix string, explicit bool) bool {
	if explicit || prefix != "" {
		return true
	}
	if offset <= 0 || offset > len(text) {
		return false
	}
	switch text[offset-1] {
	case '.':
		return true
	case ':':
		return offset >= 2 && text[offset-2] == ':'
	case '>':
		return offset >= 2 && text[offset-2] == '-'
	default:
		return false
	}
}

// requestCompletion handles editor.State.OnCompletion for t.
func (w *Workbench) requestCompletion(t *docTab, req editor.CompletionRequest) {
	if !lspEligible(t) || t.st.ReadOnly {
		return
	}
	if w.vimCommandView(t) != nil {
		return
	}
	w.syncTabDocument(t)

	buffer := t.st.Buffer
	snap := buffer.Snapshot()
	text := snap.String()
	ver := snap.Version()
	if ver != req.Version {
		return
	}
	if !shouldTriggerCompletion(text, req.Offset, req.Prefix, req.Explicit) {
		return
	}

	t.comp.gen++
	if t.comp.cancel != nil {
		t.comp.cancel()
		t.comp.cancel = nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.comp.cancel = cancel

	gen := t.comp.gen
	lspGen := w.lsp.gen
	mgr := w.lsp.mgr
	lspOpen := t.lspOpen
	path := t.path
	lspLang := w.lspLanguageForPath(path)
	lang := completionLanguageForPath(path, lspLang)
	snippetLang := resolveSnippetLanguageWithStyle(path, lang, w.pathStyle())
	snippetLib := w.snippetLibrary()
	snippetStateGen := w.snippets.stateGen
	wsGen := w.wsGen
	builtinSnippets := w.set.EditorBuiltinSnippets
	pos := snap.Pos(req.Offset)
	currentLine := snap.Line(pos.Line)
	currentWord := wordAtOffset(currentLine, pos.Col, editorWordRuneFunc(t.st.Buffer.Language()))
	tabSize, indentStyle := w.indentOf(t)
	includeClipboard := (req.Prefix != "" || req.Explicit) &&
		w.snippetsUseClipboard(snippetLib, snippetLang, builtinSnippets)
	snippetCtx := completionSnippetContext{
		lib:        snippetLib,
		lang:       snippetLang,
		builtin:    builtinSnippets,
		vars:       w.buildSnippetVars(t, pos, currentLine, currentWord, "", includeClipboard),
		lineIndent: leadingIndent(currentLine),
		useTabs:    indentStyle == editor.IndentTabs,
		tabSize:    tabSize,
	}
	words := w.lsp.words
	serverName := ""
	if st, ok := selectLSPStatusForLang(w.lsp.statuses, lspLang); ok && (st.State == lsp.Ready || st.State == lsp.Starting) {
		serverName = st.Name
	}
	wordDetail := locales.CompletionWordInFile()

	go func() {
		defer cancel()
		if !req.Explicit {
			timer := time.NewTimer(completionDebounce)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}

		// Request LSP completions (bounded by 1.5s) in parallel with built-in
		// completions (keywords, snippets, words).
		var (
			wg      sync.WaitGroup
			lspRaw  []lsp.CompletionItem
			lspErr  error
			builtin []completion.Item
			usedLSP bool
		)

		if mgr != nil && lspOpen {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lctx, lcancel := context.WithTimeout(ctx, completionTimeout)
				defer lcancel()
				lspRaw, lspErr = mgr.Completion(lctx, path, req.Offset)
			}()
		}

		if req.Prefix != "" || req.Explicit {
			wg.Add(1)
			go func() {
				defer wg.Done()
				builtin = buildBuiltinCompletionsWithSnippets(lang, req.Prefix, words, wordDetail, snippetCtx)
			}()
		}

		wg.Wait()
		if ctx.Err() != nil {
			return
		}
		if lspErr != nil {
			lspRaw = nil
		}
		if len(lspRaw) > 0 {
			usedLSP = true
		}

		start, edItems, meta := mergeCompletions(lang, text, req, lspRaw, builtin, completionLimit)

		w.update(func() {
			if lspGen != w.lsp.gen || wsGen != w.wsGen || !w.hasTab(t) || t.st == nil || t.comp.gen != gen {
				return
			}
			if snippetStateGen != w.snippets.stateGen ||
				snippetLib != w.snippetLibrary() ||
				builtinSnippets != w.set.EditorBuiltinSnippets {
				return
			}
			if t.st.Buffer != buffer || t.path != path || buffer.Version() != req.Version {
				return
			}
			sel := t.st.Selection()
			if !sel.Empty() || sel.Head != req.Offset {
				return
			}
			t.comp.meta = meta
			t.comp.rendered = nil
			t.comp.scrolled = nil
			t.comp.buffer = buffer
			t.comp.lspGen = lspGen
			t.comp.menuGen = gen
			if usedLSP && serverName != "" {
				t.comp.source = serverName
			} else {
				t.comp.source = ""
			}
			t.comp.anchor = start
			t.comp.wordStart = max(start, req.Offset-len(req.Prefix))
			t.comp.triggered = req.Prefix == "" && !req.Explicit
			t.comp.explicitEmpty = req.Prefix == "" && req.Explicit
			t.comp.followVersion = 0
			t.comp.hasFollowVer = false
			t.comp.hasSnippetStamp = true
			t.comp.snippetStateGen = snippetStateGen
			t.comp.snippetLib = snippetLib
			t.comp.builtinSnippets = builtinSnippets
			t.comp.wsGen = wsGen
			t.st.ShowCompletions(start, edItems)
		})
	}()
}

type completionSnippetContext struct {
	lib        *snippets.Library
	lang       string
	builtin    bool
	vars       snippets.Vars
	lineIndent string
	useTabs    bool
	tabSize    int
}

// buildBuiltinCompletions collects keyword, snippet, and word completions.
func buildBuiltinCompletions(lang, prefix string, words *completion.Words, wordDetail string) []completion.Item {
	return buildBuiltinCompletionsWithSnippets(lang, prefix, words, wordDetail, completionSnippetContext{
		builtin: true,
		tabSize: 4,
	})
}

func buildBuiltinCompletionsWithSnippets(lang, prefix string, words *completion.Words, wordDetail string, sc completionSnippetContext) []completion.Item {
	var out []completion.Item
	if lang != "" {
		out = append(out, completion.KeywordItems(lang, prefix)...)
	}
	var rawSnips []completion.Item
	if sc.lib != nil {
		rawSnips = sc.lib.Items(sc.lang, prefix, sc.builtin)
	} else if sc.builtin && lang != "" {
		rawSnips = completion.SnippetItems(lang, prefix)
	}
	for _, it := range rawSnips {
		expandedVars := snippets.Expand(it.Insert, sc.vars)
		it.Insert = snippets.Reindent(expandedVars, sc.lineIndent, sc.useTabs, sc.tabSize)
		previewRaw := snippets.Reindent(expandedVars, "", sc.useTabs, sc.tabSize)
		it.Documentation = formatSnippetCompletionDoc(it.Documentation, previewRaw)
		out = append(out, it)
	}
	if words != nil {
		for _, word := range words.Suggest(prefix, completionLimit, prefix) {
			out = append(out, completion.Item{
				Label:  word,
				Detail: wordDetail,
				Kind:   completion.KindText,
				Insert: word,
				Source: completion.FromWord,
			})
		}
	}
	return out
}

func formatSnippetCompletionDoc(description, bodyPreview string) string {
	previewText := stripSnippetFallback(bodyPreview)
	if snip, err := editor.ParseSnippet(bodyPreview); err == nil {
		previewText = snip.Text()
	}
	previewText = strings.TrimRight(previewText, "\r\n")
	desc := strings.TrimSpace(description)
	if previewText == "" {
		return desc
	}
	fence := "```"
	for strings.Contains(previewText, fence) {
		fence += "`"
	}
	codeBlock := fence + "\n" + previewText + "\n" + fence
	if desc == "" {
		return codeBlock
	}
	return desc + "\n\n" + codeBlock
}

// mergeCompletions merges LSP items with built-in completions, maps LSP Replace
// ranges onto a single editor replacement start offset, parses snippets, and
// returns metadata for custom kind icons.
func mergeCompletions(lang, text string, req editor.CompletionRequest, lspRaw []lsp.CompletionItem, builtin []completion.Item, limit int) (int, []editor.Completion, map[completionMetaKey]completionMeta) {
	wordStart := max(0, req.Offset-len(req.Prefix))
	if wordStart > len(text) {
		wordStart = len(text)
	}
	caret := max(wordStart, min(req.Offset, len(text)))

	lspItems := make([]completion.Item, 0, len(lspRaw))
	for i, item := range lspRaw {
		insert := item.InsertText
		if insert == "" {
			insert = item.Label
		}
		lspItems = append(lspItems, completion.Item{
			Label:         item.Label,
			FilterText:    item.FilterText,
			Detail:        item.Detail,
			Documentation: item.Documentation,
			Kind:          completion.Kind(item.Kind),
			Insert:        insert,
			Snippet:       item.Snippet,
			Source:        completion.FromLSP,
			SortText:      item.SortText,
			LSPIndex:      i,
			EditKey:       completionEditKey(item.AdditionalTextEdits),
		})
	}

	merged := completion.Merge(req.Prefix, lspItems, builtin, limit)
	if len(merged) == 0 {
		return wordStart, nil, nil
	}

	// Determine whether LSP items share a narrower/wider Replace.Start that
	// cannot be normalized back to wordStart.
	start := wordStart
	if common, ok := commonLSPReplaceStart(merged, lspRaw, text, wordStart, caret); ok {
		start = common
	}

	edItems := make([]editor.Completion, 0, len(merged))
	meta := make(map[completionMetaKey]completionMeta, len(merged))
	for _, it := range merged {
		insert := it.Insert
		if insert == "" && it.Source != completion.FromSnippet && it.Source != completion.FromUserSnippet {
			insert = it.Label
		}
		var edit *completionEdit
		if it.Source == completion.FromLSP {
			raw := lspRaw[it.LSPIndex]
			if len(raw.AdditionalTextEdits) > 0 {
				edit = newCompletionEdit(raw, text, req)
				if edit == nil {
					continue
				}
				if raw.Replace != nil {
					insert = raw.InsertText
				}
			} else if raw.Replace != nil {
				insert = normalizeReplaceInsert(text, start, caret, *raw.Replace, insert, it.Snippet)
			}
			// clangd can send an empty call without a tab stop.
			if call, empty := strings.CutSuffix(insert, "()"); empty && it.Snippet &&
				(lang == "c" || lang == "cpp") && (it.Kind == completion.KindFunction || it.Kind == completion.KindMethod) &&
				!strings.ContainsRune(call, '$') {
				insert = call + "($0)"
			}
		} else if start < wordStart {
			// When the replacement start was pulled earlier than wordStart,
			// prepend the shared prefix so built-in items still replace cleanly.
			prefix := text[start:wordStart]
			if it.Snippet {
				insert = escapeSnippetLiteral(prefix) + insert
			} else {
				insert = prefix + insert
			}
		}

		edItem := editor.Completion{
			Label:         it.Label,
			Detail:        it.Detail,
			Kind:          mapEditorCompletionKind(it.Kind),
			Insert:        insert,
			Documentation: it.Documentation,
			FilterText:    it.FilterText,
		}
		if it.Snippet {
			if snip, err := editor.ParseSnippet(insert); err == nil {
				edItem.Snippet = snip
			} else {
				edItem.Insert = stripSnippetFallback(insert)
			}
		}
		if edit != nil {
			var ok bool
			if edItem, ok = edit.prepare(edItem); !ok {
				continue
			}
		}
		edItems = append(edItems, edItem)
		key := completionMetaKeyFor(edItem)
		if _, exists := meta[key]; !exists {
			meta[key] = completionMeta{kind: it.Kind, source: it.Source, edit: edit}
		}
	}
	return start, edItems, meta
}

// commonLSPReplaceStart checks if LSP items require a replacement start before
// wordStart that cannot be normalized by stripping a shared prefix.
func commonLSPReplaceStart(merged []completion.Item, lspRaw []lsp.CompletionItem, text string, wordStart, caret int) (int, bool) {
	chosen := -1
	for _, it := range merged {
		if it.Source != completion.FromLSP {
			continue
		}
		raw := lspRaw[it.LSPIndex]
		if raw.Replace == nil || len(raw.AdditionalTextEdits) > 0 {
			continue
		}
		r := *raw.Replace
		if r.Start < 0 || r.Start >= wordStart || r.Start > caret {
			continue
		}
		lead := text[r.Start:wordStart]
		insert := raw.InsertText
		if insert == "" {
			insert = raw.Label
		}
		if raw.Snippet {
			if strings.HasPrefix(insert, escapeSnippetLiteral(lead)) {
				continue
			}
		} else if strings.HasPrefix(insert, lead) {
			continue
		}
		if chosen < 0 {
			chosen = r.Start
		} else if chosen != r.Start {
			return 0, false
		}
	}
	return chosen, chosen >= 0
}

// normalizeReplaceInsert adjusts an LSP item's insert text so that replacing
// [start, caret] produces the same text as replacing [r.Start, r.End] when
// r.Start differs from start.
func normalizeReplaceInsert(text string, start, caret int, r lsp.Range, insert string, isSnippet bool) string {
	rStart := max(0, min(r.Start, len(text)))
	if rStart == start {
		return insert
	}
	if rStart > start && rStart <= caret {
		lead := text[start:rStart]
		if isSnippet {
			return escapeSnippetLiteral(lead) + insert
		}
		return lead + insert
	}
	if rStart < start && start <= len(text) {
		lead := text[rStart:start]
		if isSnippet {
			esc := escapeSnippetLiteral(lead)
			if trimmed, ok := strings.CutPrefix(insert, esc); ok {
				return trimmed
			}
		} else if trimmed, ok := strings.CutPrefix(insert, lead); ok {
			return trimmed
		}
	}
	return insert
}

func escapeSnippetLiteral(s string) string {
	if !strings.ContainsAny(s, `\$}`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i := range len(s) {
		switch s[i] {
		case '\\', '$', '}':
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// stripSnippetFallback turns an unsupported TextMate snippet into usable plain
// text by keeping placeholder defaults and dropping tab-stop markers.
func stripSnippetFallback(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	for i := 0; i < len(src); {
		if src[i] == '\\' && i+1 < len(src) {
			b.WriteByte(src[i+1])
			i += 2
			continue
		}
		if src[i] != '$' {
			b.WriteByte(src[i])
			i++
			continue
		}
		if i+1 < len(src) && src[i+1] == '{' {
			end := strings.IndexByte(src[i+2:], '}')
			if end >= 0 {
				inner := src[i+2 : i+2+end]
				if _, def, ok := strings.Cut(inner, ":"); ok {
					b.WriteString(def)
				}
				i += 2 + end + 1
				continue
			}
		}
		j := i + 1
		for j < len(src) && src[j] >= '0' && src[j] <= '9' {
			j++
		}
		if j > i+1 {
			i = j
			continue
		}
		b.WriteByte(src[i])
		i++
	}
	return b.String()
}

func mapEditorCompletionKind(k completion.Kind) editor.CompletionKind {
	switch k {
	case completion.KindKeyword:
		return editor.CompletionKeyword
	case completion.KindFunction, completion.KindConstructor:
		return editor.CompletionFunction
	case completion.KindMethod:
		return editor.CompletionMethod
	case completion.KindVariable:
		return editor.CompletionVariable
	case completion.KindField, completion.KindProperty, completion.KindEnumMember:
		return editor.CompletionField
	case completion.KindClass, completion.KindInterface, completion.KindStruct, completion.KindEnum, completion.KindTypeParameter:
		return editor.CompletionType
	case completion.KindModule, completion.KindFile, completion.KindFolder:
		return editor.CompletionModule
	case completion.KindConstant, completion.KindValue, completion.KindUnit:
		return editor.CompletionConstant
	case completion.KindSnippet:
		return editor.CompletionSnippet
	default:
		return editor.CompletionText
	}
}

func completionKindFromEditor(k editor.CompletionKind) completion.Kind {
	switch k {
	case editor.CompletionKeyword:
		return completion.KindKeyword
	case editor.CompletionFunction:
		return completion.KindFunction
	case editor.CompletionMethod:
		return completion.KindMethod
	case editor.CompletionVariable:
		return completion.KindVariable
	case editor.CompletionField:
		return completion.KindField
	case editor.CompletionType:
		return completion.KindStruct
	case editor.CompletionModule:
		return completion.KindModule
	case editor.CompletionConstant:
		return completion.KindConstant
	case editor.CompletionSnippet:
		return completion.KindSnippet
	default:
		return completion.KindText
	}
}

func completionKindIcon(k completion.Kind) *ui.SVG {
	switch k {
	case completion.KindFunction, completion.KindMethod, completion.KindConstructor:
		return icons.KindFunction
	case completion.KindVariable:
		return icons.KindVariable
	case completion.KindField, completion.KindProperty, completion.KindEnumMember:
		return icons.KindField
	case completion.KindKeyword:
		return icons.KindKeyword
	case completion.KindSnippet:
		return icons.KindSnippet
	case completion.KindModule, completion.KindFile, completion.KindFolder:
		return icons.KindModule
	case completion.KindInterface:
		return icons.KindInterface
	case completion.KindClass, completion.KindStruct, completion.KindEnum, completion.KindTypeParameter:
		return icons.KindType
	case completion.KindConstant, completion.KindValue, completion.KindUnit:
		return icons.KindConstant
	default:
		return icons.KindText
	}
}

func completionKindColor(k completion.Kind, p *theme.Palette) ui.Color {
	switch k {
	case completion.KindFunction, completion.KindMethod, completion.KindConstructor:
		return p.Syntax.Function
	case completion.KindVariable:
		return p.Modified
	case completion.KindField, completion.KindProperty, completion.KindEnumMember:
		return p.Syntax.Type
	case completion.KindKeyword:
		return p.Syntax.Keyword
	case completion.KindSnippet:
		return p.AccentText
	case completion.KindModule, completion.KindFile, completion.KindFolder:
		return p.Syntax.String
	case completion.KindClass, completion.KindInterface, completion.KindStruct, completion.KindEnum, completion.KindTypeParameter:
		return p.Syntax.Type
	case completion.KindConstant, completion.KindValue, completion.KindUnit:
		return p.Syntax.Number
	default:
		return p.Text3
	}
}

// highlightCompletionLabel returns styled RichText spans with matched prefix
// (or fuzzy subsequence) characters highlighted in semibold AccentText.
func highlightCompletionLabel(label, prefix string, p *theme.Palette) []ui.Span {
	if prefix == "" || label == "" {
		return []ui.Span{{Text: label}}
	}
	positions := completionMatchPositions(label, prefix)
	if len(positions) == 0 {
		return []ui.Span{{Text: label}}
	}
	hl := make(map[int]bool, len(positions))
	for _, pos := range positions {
		hl[pos] = true
	}
	var spans []ui.Span
	var buf strings.Builder
	matched := false
	flush := func() {
		if buf.Len() == 0 {
			return
		}
		s := ui.Span{Text: buf.String()}
		if matched {
			s.Weight = theme.WeightSemibold
			s.Color = p.AccentText
		}
		spans = append(spans, s)
		buf.Reset()
	}
	for i, r := range label {
		m := hl[i]
		if buf.Len() > 0 && m != matched {
			flush()
		}
		matched = m
		buf.WriteRune(r)
	}
	flush()
	return spans
}

// completionMatchPositions returns byte offsets in label matched by prefix,
// preferring contiguous prefix matches before subsequence matches.
func completionMatchPositions(label, prefix string) []int {
	if prefix == "" || label == "" {
		return nil
	}
	// Contiguous case-insensitive prefix match first.
	var prefixPos []int
	li := 0
	allPrefix := true
	for _, qr := range prefix {
		if li >= len(label) {
			allPrefix = false
			break
		}
		lr, size := utf8.DecodeRuneInString(label[li:])
		if unicode.ToLower(lr) != unicode.ToLower(qr) {
			allPrefix = false
			break
		}
		prefixPos = append(prefixPos, li)
		li += size
	}
	if allPrefix {
		return prefixPos
	}
	// Fallback to subsequence match.
	var subPos []int
	li = 0
	for _, qr := range prefix {
		ql := unicode.ToLower(qr)
		found := false
		for li < len(label) {
			lr, size := utf8.DecodeRuneInString(label[li:])
			if unicode.ToLower(lr) == ql {
				subPos = append(subPos, li)
				li += size
				found = true
				break
			}
			li += size
		}
		if !found {
			return nil
		}
	}
	return subPos
}

// renderCompletions renders the completion popover matching the design mock:
// left list with kind icons, highlighted labels, right-aligned dimmed details,
// and source + shortcut footer; right inline documentation pane when the
// selected completion has documentation.
func (w *Workbench) renderCompletions(t *docTab, c *ui.Context, panel ui.Element, m *editor.CompletionMenu) {
	if t != nil && t.comp.hasSnippetStamp && (t.comp.wsGen != w.wsGen ||
		t.comp.snippetStateGen != w.snippets.stateGen ||
		t.comp.snippetLib != w.snippetLibrary() ||
		t.comp.builtinSnippets != w.set.EditorBuiltinSnippets) {
		w.clearTabCompletionState(t)
		m.Close()
		return
	}
	if t != nil && t.st != nil && t.st.Buffer != nil {
		// Only the text from the anchor to the caret: a whole-buffer copy
		// each frame would cost on large files.
		snap := t.st.Buffer.Snapshot()
		ver := snap.Version()
		caret := t.st.Cursor()
		lo := t.comp.anchor
		var window string
		if lo >= 0 && caret >= lo && caret <= snap.Len() {
			window = snap.Slice(lo, caret)
		}
		follow, nextPrefix := followClose, ""
		if lo >= 0 && caret >= lo {
			follow, nextPrefix = completionFollowAction(
				window, caret-lo, 0, t.comp.wordStart-lo, m.Prefix(),
				t.comp.triggered || t.comp.explicitEmpty,
				editorWordRuneFunc(t.st.Buffer.Language()),
			)
		}
		switch follow {
		case followClose:
			w.clearTabCompletionState(t)
			m.Close()
			return
		case followRefresh:
			if !t.comp.hasFollowVer || t.comp.followVersion != ver {
				t.comp.followVersion = ver
				t.comp.hasFollowVer = true
				explicit := t.comp.explicitEmpty && nextPrefix == ""
				w.update(func() {
					if w.shutDown || !w.hasTab(t) || t.st == nil || t.st.Buffer.Version() != ver {
						return
					}
					w.requestCompletion(t, editor.CompletionRequest{
						Offset:   caret,
						Prefix:   nextPrefix,
						Version:  ver,
						Explicit: explicit,
					})
				})
			}
		}
	}

	p := theme.Of(c)
	items := m.Items()
	if len(items) == 0 {
		return
	}
	selected := m.Selected()
	prefix := m.Prefix()
	previous := t.comp.scrolled
	t.comp.scrolled = t.comp.meta[completionMetaKeyFor(items[selected])].edit
	t.comp.rendered, t.comp.selected = items, selected

	panel.Row().AlignItems(ui.Start).Gap(theme.Space6).Children(func() {
		// Left pane: completion list + footer.
		listCard := ui.Column(c.Key("comp-list-card")).Width(theme.CompletionListWidth).
			AlignItems(ui.Stretch).Padding(theme.Space4, 0, theme.Space4, theme.Space4).Background(p.Elev).
			Border(theme.Hairline, p.Line).Radius(theme.RadiusL)
		theme.ShadowPopover.On(listCard, p)
		listCard.Children(func() {
			ui.Scroll(c.Key("comp-rows")).MaxHeight(theme.CompletionListMax).
				Padding(0, theme.ScrollbarGutter, 0, 0).Children(func() {
				for i, it := range items {
					if i >= completionLimit {
						break
					}
					kind := resolveCompletionKind(it, t.comp.meta)
					var row ui.Element
					if edit := t.comp.meta[completionMetaKeyFor(it)].edit; edit != nil {
						// m.Item automatically inserts on click, bypassing additional edits.
						row = ui.ButtonBase(c).Key(i).FocusRing(false).Role(ui.RoleListItem).Label(it.Label).
							Selected(i == selected).OnClick(func() { w.acceptCompletionEdit(t, edit) })
						if i == selected && edit != previous {
							row.ScrollIntoView()
						}
					} else {
						row = m.Item(i)
					}
					row.Row().Justify(ui.Start).Height(theme.CompletionRowHeight).Padding(0, theme.Space7).
						Gap(theme.Space8).Radius(theme.RadiusS).AlignItems(ui.Center).Cursor(ui.CursorPointer).
						Background(ui.Transparent)
					if row.Hovered() {
						row.Background(p.Hover)
					}
					iconColor := completionKindColor(kind, p)
					if i == selected {
						iconColor = p.AccentText
						row.Background(p.Select)
					}
					row.Children(func() {
						ui.Icon(c, completionKindIcon(kind)).FontSize(theme.CompletionIconSize).
							TextColor(iconColor).Shrink(0)
						ui.RichText(c, highlightCompletionLabel(strings.TrimLeft(it.Label, " "), prefix, p)...).
							Font(theme.CodeFont).FontSize(theme.FontUI).TextColor(p.Text).
							SingleLine().MinWidth(0).Shrink(1)
						if it.Detail != "" {
							ui.Text(c, it.Detail).FontSize(theme.FontCaption).TextColor(p.Text3).
								SingleLine().Grow(1).MinWidth(0).Shrink(1).TextAlign(ui.End)
						}
					})
				}
			})

			// Footer divider + source / shortcut hint.
			ui.Box(c).Height(theme.Hairline).Background(p.Line).Margin(theme.Space3, theme.Space4, 0, 0)
			source := t.comp.source
			if source == "" {
				source = locales.CompletionSourceBuiltin()
			}
			ui.Row(c).Margin(0, theme.Space4, 0, 0).Padding(theme.Space5, theme.Space7, theme.Space2, theme.Space7).
				FontSize(theme.FontKbd).TextColor(p.Text3).Children(func() {
				ui.Text(c, source).SingleLine()
				ui.Spacer(c)
				ui.Text(c, locales.CompletionFooterHint()).SingleLine()
			})
		})

		// Right pane: inline documentation for the selected item.
		if selected >= 0 && selected < len(items) {
			selItem := items[selected]
			docText := strings.TrimSpace(selItem.Documentation)
			if docText != "" {
				docCard := ui.Column(c.Key("comp-doc-card")).Width(theme.CompletionDocWidth).
					AlignItems(ui.Stretch).Padding(theme.Space8, 0, theme.Space8, theme.Space10).Background(p.Elev).
					Border(theme.Hairline, p.Line).Radius(theme.RadiusL).
					Role(ui.RoleRegion).Label(locales.CompletionDocLabel())
				theme.ShadowPopover.On(docCard, p)
				docCard.Children(func() {
					ui.Scroll(c.Key("comp-doc-scroll")).MaxHeight(theme.CompletionDocMax).
						Padding(0, theme.ScrollbarGutter, 0, 0).Children(func() {
						ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space6).Children(func() {
							if selItem.Detail != "" {
								ui.Box(c).Padding(theme.Space4, theme.Space6).Radius(theme.RadiusS).
									Background(p.Base).Border(theme.Hairline, p.Line).Children(func() {
									ui.Text(c, selItem.Detail).Font(theme.CodeFont).
										FontSize(theme.FontSmall).TextColor(p.Text)
								})
							}
							renderMarkdown(c, p, docText, true)
						})
					})
				})
			}
		}
	})
}
