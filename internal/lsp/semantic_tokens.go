package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	semanticTokensFullMethod    = "textDocument/semanticTokens/full"
	semanticTokensRangeMethod   = "textDocument/semanticTokens/range"
	semanticTokensRefreshMethod = "workspace/semanticTokens/refresh"
)

// SemanticKind is what a server says an identifier is, reduced to the kinds
// the editor colors apart.
type SemanticKind uint8

const (
	// SemanticNone leaves the token to the editor's own syntax highlighting.
	SemanticNone SemanticKind = iota
	SemanticType
	SemanticFunction
	SemanticVariable
	SemanticProperty
	SemanticConstant
	SemanticKeyword
	SemanticComment
)

// SemanticToken is a token of a server's semantic highlighting. Offsets are
// bytes into the text SemanticTokens returns.
type SemanticToken struct {
	Range
	Kind SemanticKind
}

// semanticTokenKinds maps the protocol's token types, and those of widely used
// servers beyond them. Types left out, as strings, numbers and operators, are
// what the editor's own highlighting already tells.
var semanticTokenKinds = map[string]SemanticKind{
	"type": SemanticType, "class": SemanticType, "enum": SemanticType, "interface": SemanticType,
	"struct": SemanticType, "typeParameter": SemanticType, "typeAlias": SemanticType, "union": SemanticType,
	"builtinType": SemanticType, "concept": SemanticType, "annotation": SemanticType, "record": SemanticType,
	"function": SemanticFunction, "method": SemanticFunction, "macro": SemanticFunction,
	"namespace": SemanticVariable, "variable": SemanticVariable, "parameter": SemanticVariable,
	"property": SemanticProperty, "event": SemanticProperty, "field": SemanticProperty,
	"enumMember": SemanticConstant, "const": SemanticConstant, "static": SemanticConstant,
	"keyword": SemanticKeyword, "modifier": SemanticKeyword,
	// clangd reports the code an #if leaves out as comments.
	"comment": SemanticComment,
}

// These list the standard types and modifiers, which a server may restrict its
// legend to.
var (
	semanticTokenTypes = []string{
		"namespace", "type", "class", "enum", "interface", "struct", "typeParameter", "parameter", "variable",
		"property", "enumMember", "event", "function", "method", "macro", "keyword", "modifier", "comment",
		"string", "number", "regexp", "operator", "decorator",
	}
	semanticTokenModifiers = []string{
		"declaration", "definition", "readonly", "static", "deprecated", "abstract", "async", "modification",
		"documentation", "defaultLibrary",
	}
)

type semanticProvider struct {
	full, ranged bool
	kinds        []SemanticKind // by the legend's index
}

func decodeSemanticProvider(raw json.RawMessage) (semanticProvider, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return semanticProvider{}, nil
	}
	var options struct {
		Legend struct {
			TokenTypes []string `json:"tokenTypes"`
		} `json:"legend"`
		Full  json.RawMessage `json:"full"`
		Range json.RawMessage `json:"range"`
	}
	if err := json.Unmarshal(raw, &options); err != nil {
		return semanticProvider{}, fmt.Errorf("lsp: decode semanticTokensProvider: %w", err)
	}
	provider := semanticProvider{
		full: providerEnabled(options.Full), ranged: providerEnabled(options.Range),
		kinds: make([]SemanticKind, len(options.Legend.TokenTypes)),
	}
	for i, name := range options.Legend.TokenTypes {
		provider.kinds[i] = semanticTokenKinds[name]
	}
	return provider, nil
}

// OnSemanticTokensRefresh replaces the callback telling that the semantic
// tokens a server gave before for documents of languages may have changed.
// Callbacks execute serially and may call back into the manager.
func (m *Manager) OnSemanticTokensRefresh(fn func(languages []string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.semanticFn = fn
}

func (m *Manager) refreshSemanticTokens(s *server, session *serverSession) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fn := m.semanticFn; fn != nil && !m.closing && s.activeSession == session {
		languages := slices.Clone(s.spec.Languages)
		m.enqueueEvent(func() { fn(languages) })
	}
}

// SemanticTokens requests the semantic tokens of an open document, in order
// and without overlaps. text is the document snapshot the offsets refer to;
// callers compare it with their buffer and drop stale results. It returns
// ErrUnsupported when the document's server does not provide semantic tokens.
func (m *Manager) SemanticTokens(ctx context.Context, path string) (tokens []SemanticToken, text string, err error) {
	path = m.documentPath(path)
	raw, text, enc, err := m.documentRequest(ctx, path, semanticTokensFullMethod, documentRequestOptions{})
	if errors.Is(err, ErrUnsupported) {
		// Some servers, as Roslyn's, only answer for ranges.
		raw, text, enc, err = m.documentRequest(ctx, path, semanticTokensRangeMethod, documentRequestOptions{whole: true})
	}
	if err != nil {
		return nil, "", err
	}
	m.mu.Lock()
	var kinds []SemanticKind
	if doc := m.docs[path]; doc != nil && doc.server != nil && doc.server.session != nil {
		kinds = doc.server.session.semantic.kinds
	}
	m.mu.Unlock()
	tokens, err = decodeSemanticTokens(raw, kinds, text, enc)
	return tokens, text, err
}

// SemanticTokensRetryable reports whether err tells that the server gave up
// on the request as its state changed meanwhile, and would answer it again.
func SemanticTokensRetryable(err error) bool {
	var rpcErr *rpcError
	return errors.As(err, &rpcErr) && (rpcErr.Code == lspErrContentModified || rpcErr.Code == lspErrServerCancelled)
}

// decodeSemanticTokens resolves the protocol's relative positions in one pass
// over text. Tokens past the text's end and tokens inside others are dropped.
func decodeSemanticTokens(raw json.RawMessage, kinds []SemanticKind, text string, enc PosEncoding) ([]SemanticToken, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var result struct {
		Data []uint32 `json:"data"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("lsp: decode semantic tokens: %w", err)
	}
	if len(result.Data)%5 != 0 {
		return nil, fmt.Errorf("lsp: semantic tokens have %d numbers, not five each", len(result.Data))
	}
	tokens := make([]SemanticToken, 0, len(result.Data)/5)
	// at is where the token before starts, or its line when that is another.
	at := 0
	for data := result.Data; len(data) > 0; data = data[5:] {
		if data[0] > math.MaxInt32 || data[1] > math.MaxInt32 || data[2] > math.MaxInt32 {
			return nil, errors.New("lsp: semantic token position is out of range")
		}
		for range data[0] {
			next := strings.IndexAny(text[at:], "\r\n")
			if next < 0 {
				return tokens, nil
			}
			at = lineBreakEnd(text, at+next)
		}
		at = advanceUnits(text, at, int(data[1]), enc)
		end := advanceUnits(text, at, int(data[2]), enc)
		kind := SemanticNone
		if int(data[3]) < len(kinds) {
			kind = kinds[data[3]]
		}
		if kind == SemanticNone || end <= at || len(tokens) > 0 && at < tokens[len(tokens)-1].End {
			continue
		}
		tokens = append(tokens, SemanticToken{Range{at, end}, kind})
	}
	return tokens, nil
}

// advanceUnits moves offset on by units of enc within its line.
func advanceUnits(text string, offset, units int, enc PosEncoding) int {
	for units > 0 && offset < len(text) && text[offset] != '\r' && text[offset] != '\n' {
		r, size := utf8.DecodeRuneInString(text[offset:])
		if units -= positionUnits(r, size, enc); units < 0 {
			break
		}
		offset += size
	}
	return offset
}
