package app

import (
	"context"
	"errors"
	"slices"
	"sort"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/lsp"
)

const (
	semanticDebounce   = 300 * time.Millisecond
	semanticTimeout    = 15 * time.Second
	maxSemanticRetries = 3
)

// semanticServer identifies the state of the language server that semantic
// tokens came from: they are asked for again once it changed.
type semanticServer struct {
	lspGen, refresh uint64
	restarts        int
}

// semanticBuffer is the semantic highlighting of a buffer, which the tabs
// showing it share. Accessed on the UI thread only.
type semanticBuffer struct {
	layer *semanticLayer // nil until the server gave tokens

	server      semanticServer
	unsupported bool
	settled     bool // version needs no request
	version     uint64
	retries     int

	gen        uint64
	inFlight   bool
	reqVersion uint64
	cancel     context.CancelFunc
}

func (sb *semanticBuffer) stop() {
	sb.gen++
	sb.inFlight = false
	if sb.cancel != nil {
		sb.cancel()
		sb.cancel = nil
	}
}

// semanticLayer is a language that colors base's tokens by what the language
// server says they are.
type semanticLayer struct {
	base, wrapped *editor.Language
	tokens        []lsp.SemanticToken
	version       uint64
	// live is the highlighter last made, of this layer or the one before.
	live *semanticHighlighter
}

func newSemanticLayer(base *editor.Language, tokens []lsp.SemanticToken, version uint64, prev *semanticLayer) *semanticLayer {
	layer := &semanticLayer{base: base, tokens: tokens, version: version}
	if prev != nil && prev.base == base {
		layer.live = prev.live
	}
	lang := editor.Language{}
	if base != nil {
		lang = *base
	}
	lang.Highlighter = func(text editor.Snapshot, invalidate func()) editor.Highlighter {
		h := &semanticHighlighter{layer: layer, text: text}
		if live := layer.live; live != nil && live.text.Version() == text.Version() {
			// The lines known so far stay known: new tokens don't tokenize
			// the text again.
			h.base = live.base
			if live.layer == layer {
				h.tokens = live.tokens
			}
		} else if base != nil && base.Highlighter != nil {
			h.base = base.Highlighter(text, invalidate)
		} else if base != nil && base.Tokenizer != nil {
			h.base = editor.NewTokenHighlighter(base.Tokenizer, text)
		}
		if h.tokens == nil && text.Version() == layer.version {
			h.tokens = slices.Clone(layer.tokens)
		}
		layer.live = h
		return h
	}
	layer.wrapped = &lang
	return layer
}

// semanticHighlighter colors a language's tokens by semantic ones, which
// follow the edits until the server answers for the new text.
type semanticHighlighter struct {
	layer   *semanticLayer
	base    editor.Highlighter // nil for plain text
	text    editor.Snapshot
	tokens  []lsp.SemanticToken
	scratch []editor.Token
}

func (h *semanticHighlighter) Edit(old, next editor.Snapshot, changes []editor.Change) {
	if h.base != nil {
		h.base.Edit(old, next, changes)
	}
	h.text = next
	h.tokens = moveSemanticTokens(h.tokens, changes)
}

func (h *semanticHighlighter) Highlight(last int, budget time.Duration) bool {
	return h.base == nil || h.base.Highlight(last, budget)
}

func (h *semanticHighlighter) Tokens(i int, text string, dst []editor.Token) ([]editor.Token, bool) {
	exact := true
	h.scratch = h.scratch[:0]
	if h.base != nil {
		h.scratch, exact = h.base.Tokens(i, text, h.scratch)
	}
	if i < 0 || i >= h.text.LineCount() {
		return append(dst, h.scratch...), exact
	}
	return applySemanticTokens(dst, h.scratch, len(text), h.text.LineStart(i), h.tokens), exact
}

// moveSemanticTokens moves tokens, in place, through an edit's changes. Those
// the edit removes go.
func moveSemanticTokens(tokens []lsp.SemanticToken, changes []editor.Change) []lsp.SemanticToken {
	if len(changes) == 0 {
		return tokens
	}
	first := sort.Search(len(tokens), func(i int) bool { return tokens[i].End >= changes[0].OldStart })
	kept := tokens[:first]
	for _, tok := range tokens[first:] {
		tok.Start = mapChangeOffset(tok.Start, changes, true)
		tok.End = mapChangeOffset(tok.End, changes, false)
		if tok.End > tok.Start {
			kept = append(kept, tok)
		}
	}
	return kept
}

// applySemanticTokens appends toks, the tokens of a line of lineLen bytes from
// lineStart, to dst with the kinds of the semantic tokens over them.
func applySemanticTokens(dst, toks []editor.Token, lineLen, lineStart int, tokens []lsp.SemanticToken) []editor.Token {
	next := sort.Search(len(tokens), func(i int) bool { return tokens[i].End > lineStart })
	if lineLen == 0 || next == len(tokens) || tokens[next].Start >= lineStart+lineLen {
		return append(dst, toks...)
	}
	from, pos := len(dst), 0
	emit := func(end int, kind editor.TokenKind) {
		switch {
		case end <= pos:
			return
		case len(dst) > from && dst[len(dst)-1].Kind == kind:
			dst[len(dst)-1].End = end
		default:
			dst = append(dst, editor.Token{End: end, Kind: kind})
		}
		pos = end
	}
	cover := func(end int, kind editor.TokenKind) {
		for pos < end {
			for next < len(tokens) && tokens[next].End <= lineStart+pos {
				next++
			}
			if next == len(tokens) || tokens[next].Start >= lineStart+end {
				break
			}
			emit(tokens[next].Start-lineStart, kind)
			emit(min(tokens[next].End-lineStart, end), semanticTokenKind(kind, tokens[next].Kind))
		}
		emit(end, kind)
	}
	for _, tok := range toks {
		cover(min(tok.End, lineLen), tok.Kind)
	}
	cover(lineLen, editor.TokenText)
	return dst
}

// semanticTokenKind is how a token the language colors as base shows when the
// server says it is kind.
func semanticTokenKind(base editor.TokenKind, kind lsp.SemanticKind) editor.TokenKind {
	switch base {
	case editor.TokenString, editor.TokenEscape, editor.TokenRegexp, editor.TokenComment,
		editor.TokenTag, editor.TokenAttribute, editor.TokenMeta:
		// The text itself tells these, also while the server's answer to an
		// edit that starts or ends one is on its way.
		return base
	}
	switch kind {
	case lsp.SemanticType:
		return editor.TokenType
	case lsp.SemanticFunction:
		return editor.TokenFunction
	case lsp.SemanticVariable:
		if base == editor.TokenConstant {
			return base // true, nil and undefined are variables to servers.
		}
		return editor.TokenVariable
	case lsp.SemanticProperty:
		return editor.TokenProperty
	case lsp.SemanticConstant:
		return editor.TokenConstant
	case lsp.SemanticKeyword:
		return editor.TokenKeyword
	case lsp.SemanticComment:
		return editor.TokenComment
	}
	return base
}

// bufferBaseLanguage returns buf's language without the layers that semantic
// tokens and unused code put over it.
func (w *Workbench) bufferBaseLanguage(buf *editor.Buffer) *editor.Language {
	lang := w.bufferSyntaxLanguage(buf)
	if sb := w.semantic[buf]; sb != nil && sb.layer != nil && lang == sb.layer.wrapped {
		return sb.layer.base
	}
	return lang
}

// setBufferBaseLanguage gives buf another language. Its semantic tokens are
// asked for again; unused code stays dimmed.
func (w *Workbench) setBufferBaseLanguage(buf *editor.Buffer, lang *editor.Language) {
	w.forgetSemanticTokens(buf)
	w.setBufferSyntaxLanguage(buf, lang)
}

func (w *Workbench) forgetSemanticTokens(buf *editor.Buffer) {
	if sb := w.semantic[buf]; sb != nil {
		sb.stop()
		delete(w.semantic, buf)
	}
}

// clearSemanticTokens removes buf's semantic highlighting and stops asking for
// it, until a frame shows it again.
func (w *Workbench) clearSemanticTokens(buf *editor.Buffer) {
	base := w.bufferBaseLanguage(buf)
	shown := base != w.bufferSyntaxLanguage(buf)
	w.forgetSemanticTokens(buf)
	if shown {
		w.setBufferSyntaxLanguage(buf, base)
	}
}

// refreshSemanticTokens has the tokens of the documents of languages asked for
// again as they show.
func (w *Workbench) refreshSemanticTokens(languages []string) {
	if w.lsp.semanticRefresh == nil {
		w.lsp.semanticRefresh = make(map[string]uint64)
	}
	for _, lang := range languages {
		w.lsp.semanticRefresh[lang]++
	}
}

// syncSemanticTokens asks t's language server for semantic tokens when those
// shown are not of the text as it is. Frames showing t call it after they
// sent the server the text.
func (w *Workbench) syncSemanticTokens(t *docTab) {
	if t.st == nil || t.st.Buffer == nil {
		return
	}
	buf := t.st.Buffer
	if !w.set.EditorSemanticTokens || !lspEligible(t) || w.lsp.mgr == nil || !t.lspOpen {
		w.clearSemanticTokens(buf)
		return
	}
	status, ok := selectLSPStatusForLang(w.lsp.statuses, t.lspLang)
	if !ok || status.State != lsp.Ready {
		return
	}
	sb := w.semantic[buf]
	if sb == nil {
		if w.semantic == nil {
			w.semantic = make(map[*editor.Buffer]*semanticBuffer)
		}
		sb = &semanticBuffer{}
		w.semantic[buf] = sb
	}
	server := semanticServer{lspGen: w.lsp.gen, refresh: w.lsp.semanticRefresh[t.lspLang], restarts: status.Restarts}
	if sb.server != server {
		sb.stop()
		sb.server, sb.unsupported, sb.settled, sb.retries = server, false, false, 0
	}
	version := buf.Version()
	if sb.unsupported || sb.settled && sb.version == version || sb.inFlight && sb.reqVersion == version {
		return
	}
	if sb.version != version {
		sb.retries = 0
	}
	delay := semanticDebounce
	if sb.layer == nil && !sb.inFlight && !sb.settled && sb.retries == 0 {
		delay = 0
	}
	sb.stop()
	sb.inFlight, sb.settled, sb.reqVersion, sb.version = true, false, version, version
	ctx, cancel := context.WithTimeout(w.ctx, delay+semanticTimeout)
	sb.cancel = cancel
	mgr, path, gen := w.lsp.mgr, t.path, sb.gen
	go func() {
		defer cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		tokens, text, err := mgr.SemanticTokens(ctx, path)
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		w.updateLive(func() { w.applySemanticResult(buf, gen, tokens, text, err) })
	}()
}

func (w *Workbench) applySemanticResult(buf *editor.Buffer, gen uint64, tokens []lsp.SemanticToken, text string, err error) {
	sb := w.semantic[buf]
	if sb == nil || sb.gen != gen {
		return
	}
	sb.inFlight, sb.cancel = false, nil
	if errors.Is(err, lsp.ErrUnsupported) {
		w.clearSemanticTokens(buf)
		w.semantic[buf] = &semanticBuffer{server: sb.server, unsupported: true}
		return
	}
	if buf.Version() != sb.reqVersion {
		return // The next frame asks again.
	}
	if lsp.SemanticTokensRetryable(err) || err == nil && text != buf.String() {
		sb.retries++
		sb.settled = sb.retries > maxSemanticRetries
		return
	}
	sb.settled = true
	if err != nil {
		return // The tokens shown are the best known.
	}
	shown := w.bufferBaseLanguage(buf) != w.bufferSyntaxLanguage(buf)
	if shown {
		live := sb.layer.live
		if live != nil && live.layer == sb.layer && live.text.Version() == sb.reqVersion && slices.Equal(live.tokens, tokens) {
			return
		}
	} else if len(tokens) == 0 {
		return
	}
	base := w.bufferBaseLanguage(buf)
	sb.layer = newSemanticLayer(base, tokens, sb.reqVersion, sb.layer)
	w.setBufferSyntaxLanguage(buf, sb.layer.wrapped)
}
