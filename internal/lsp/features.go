package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Completion requests completion items at a byte offset in an open document.
func (m *Manager) Completion(ctx context.Context, path string, offset int) ([]CompletionItem, error) {
	raw, text, enc, err := m.query(ctx, path, offset, "textDocument/completion")
	if err != nil {
		return nil, err
	}
	return decodeCompletion(raw, text, enc)
}

type protocolCompletion struct {
	Label         *string         `json:"label"`
	Detail        string          `json:"detail"`
	Documentation json.RawMessage `json:"documentation"`
	Kind          int             `json:"kind"`
	InsertText    *string         `json:"insertText"`
	InsertFormat  int             `json:"insertTextFormat"`
	SortText      string          `json:"sortText"`
	FilterText    string          `json:"filterText"`
	TextEdit      *struct {
		Range   *wireEditRange `json:"range"`
		Insert  *wireEditRange `json:"insert"`
		NewText *string        `json:"newText"`
	} `json:"textEdit"`
	AdditionalTextEdits []wireTextEdit `json:"additionalTextEdits"`
}

func decodeCompletion(raw json.RawMessage, text string, enc PosEncoding) ([]CompletionItem, error) {
	raw = bytes.TrimSpace(raw)
	var items []protocolCompletion
	if len(raw) > 0 && raw[0] == '{' {
		var list struct {
			Items []protocolCompletion `json:"items"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
		if list.Items == nil {
			return nil, fmt.Errorf("completion list is missing items")
		}
		items = list.Items
	} else if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	if items == nil {
		return nil, nil
	}
	result := make([]CompletionItem, len(items))
	for i, item := range items {
		decoded, err := item.decode(text, enc)
		if err != nil {
			return nil, fmt.Errorf("decode completion item %d: %w", i, err)
		}
		result[i] = decoded
	}
	return result, nil
}

func (item protocolCompletion) decode(text string, enc PosEncoding) (CompletionItem, error) {
	if item.Label == nil {
		return CompletionItem{}, fmt.Errorf("missing label")
	}
	result := CompletionItem{
		Label: *item.Label, Detail: item.Detail, Kind: item.Kind,
		InsertText: *item.Label, Snippet: item.InsertFormat == 2,
		SortText: item.SortText, FilterText: item.FilterText,
	}
	if item.InsertText != nil {
		result.InsertText = *item.InsertText
	}
	if edit := item.TextEdit; edit != nil {
		span := edit.Range
		if edit.Insert != nil {
			span = edit.Insert
		}
		if span == nil || edit.NewText == nil {
			return CompletionItem{}, fmt.Errorf("incomplete text edit")
		}
		replace, ok := span.offsets(text, enc)
		if !ok {
			return CompletionItem{}, fmt.Errorf("invalid completion text edit range")
		}
		result.Replace = &replace
		result.InsertText = *edit.NewText
	}
	edits, err := decodeWireTextEdits(item.AdditionalTextEdits, text, enc, "additional completion")
	if err != nil {
		return CompletionItem{}, err
	}
	for i, e := range edits {
		// Unlike formatting, completion forbids even two inserts at the same offset.
		if (i > 0 && e.Start == edits[i-1].Start) || (result.Replace != nil && result.Replace.OverlapsEdit(e)) {
			return CompletionItem{}, fmt.Errorf("overlapping completion edits at byte %d", e.Start)
		}
	}
	result.AdditionalTextEdits = edits
	if len(item.Documentation) > 0 && !bytes.Equal(item.Documentation, []byte("null")) {
		doc, _, err := decodeContent(item.Documentation, false)
		if err != nil {
			return CompletionItem{}, err
		}
		result.Documentation = doc
	}
	return result, nil
}

// Hover requests hover content at a byte offset in an open document.
func (m *Manager) Hover(ctx context.Context, path string, offset int) (*HoverResult, error) {
	raw, text, enc, err := m.query(ctx, path, offset, "textDocument/hover")
	if err != nil {
		return nil, err
	}
	return decodeHover(raw, text, enc)
}

func decodeHover(raw json.RawMessage, text string, enc PosEncoding) (*HoverResult, error) {
	var hover *struct {
		Contents json.RawMessage `json:"contents"`
		Range    *protocolRange  `json:"range"`
	}
	if err := json.Unmarshal(raw, &hover); err != nil || hover == nil {
		return nil, err
	}
	contents, markdown, err := decodeHoverContent(hover.Contents)
	if err != nil {
		return nil, err
	}
	result := &HoverResult{Contents: contents, Markdown: markdown}
	if hover.Range != nil {
		span := hover.Range.offsets(text, enc)
		result.Range = &span
	}
	return result, nil
}

func decodeHoverContent(raw json.RawMessage) (string, bool, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return decodeContent(raw, true)
	}
	var contents []json.RawMessage
	if err := json.Unmarshal(raw, &contents); err != nil {
		return "", false, err
	}
	sections := make([]string, len(contents))
	for i, content := range contents {
		value, _, err := decodeContent(content, true)
		if err != nil {
			return "", false, err
		}
		sections[i] = value
	}
	return strings.Join(sections, "\n\n"), true, nil
}

func decodeContent(raw json.RawMessage, marked bool) (string, bool, error) {
	if len(raw) > 0 && raw[0] == '"' {
		var value string
		err := json.Unmarshal(raw, &value)
		return value, marked, err
	}
	var content struct {
		Kind     string  `json:"kind"`
		Language *string `json:"language"`
		Value    *string `json:"value"`
	}
	if err := json.Unmarshal(raw, &content); err != nil {
		return "", false, err
	}
	if content.Value == nil {
		return "", false, fmt.Errorf("LSP content is missing a value")
	}
	switch content.Kind {
	case "markdown", "plaintext":
		return *content.Value, content.Kind == "markdown", nil
	case "":
		if marked && content.Language != nil && !strings.ContainsAny(*content.Language, "`\r\n") {
			return fencedCode(*content.Language, *content.Value), true, nil
		}
	}
	return "", false, fmt.Errorf("invalid LSP content format")
}

func fencedCode(language, code string) string {
	length, run := 3, 0
	for _, c := range code {
		if c == '`' {
			run++
			length = max(length, run+1)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", length)
	return fence + language + "\n" + code + "\n" + fence
}

// Definition requests definition locations at a byte offset in an open document.
func (m *Manager) Definition(ctx context.Context, path string, offset int) ([]Location, error) {
	raw, text, enc, err := m.query(ctx, path, offset, "textDocument/definition")
	if err != nil {
		return nil, err
	}
	source := m.documentPath(path)
	return decodeDefinitionWith(ctx, raw, enc, m.uriPath, func(target string) (string, error) {
		if target == source {
			return text, nil
		}
		return m.locationText(ctx, target)
	})
}

const referencesMethod = "textDocument/references"

// References requests the usages of the symbol at a byte offset in an open
// document, excluding its declaration. It returns ErrUnsupported when the
// server does not advertise referencesProvider. Locations in files that
// cannot be read as text are skipped rather than failing the whole result.
func (m *Manager) References(ctx context.Context, path string, offset int) ([]Location, error) {
	source := m.documentPath(path)
	raw, text, enc, err := m.documentRequest(ctx, source, referencesMethod, documentRequestOptions{position: &offset, references: true})
	if err != nil {
		return nil, err
	}
	return decodeReferences(ctx, raw, enc, m.uriPath, cachedTexts(ctx, source, text, m.targetTextContext))
}

const implementationMethod = "textDocument/implementation"

// Implementation requests the implementations of the symbol at a byte offset
// in an open document, without duplicates. It returns ErrUnsupported when the
// server does not advertise implementationProvider. Locations may lie outside
// the workspace, as those of Definition; ones in files that cannot be read as
// text are skipped, as in References.
func (m *Manager) Implementation(ctx context.Context, path string, offset int) ([]Location, error) {
	source := m.documentPath(path)
	raw, text, enc, err := m.documentRequest(ctx, source, implementationMethod, documentRequestOptions{position: &offset})
	if err != nil {
		return nil, err
	}
	return decodeImplementation(ctx, raw, enc, m.uriPath, cachedTexts(ctx, source, text, m.locationText))
}

// cachedTexts wraps read to read each file once, as one response often holds
// many locations per file. The requested document at source has text.
func cachedTexts(ctx context.Context, source, text string, read func(context.Context, string) (string, error)) func(string) (string, error) {
	type loaded struct {
		text string
		err  error
	}
	texts := map[string]loaded{source: {text: text}}
	return func(target string) (string, error) {
		if got, ok := texts[target]; ok {
			return got.text, got.err
		}
		got, err := read(ctx, target)
		if ctx.Err() == nil {
			texts[target] = loaded{got, err}
		}
		return got, err
	}
}

func decodeReferences(ctx context.Context, raw json.RawMessage, enc PosEncoding, parseURI func(string) (string, error), textForPath func(string) (string, error)) ([]Location, error) {
	var items []protocolLocation
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	return readableLocations(ctx, items, enc, parseURI, textForPath)
}

func decodeImplementation(ctx context.Context, raw json.RawMessage, enc PosEncoding, parseURI func(string) (string, error), textForPath func(string) (string, error)) ([]Location, error) {
	items, err := decodeProtocolLocations(raw)
	if err != nil {
		return nil, err
	}
	locations, err := readableLocations(ctx, items, enc, parseURI, textForPath)
	if err != nil {
		return nil, err
	}
	seen := make(map[Location]bool, len(locations))
	return slices.DeleteFunc(locations, func(location Location) bool {
		dup := seen[location]
		seen[location] = true
		return dup
	}), nil
}

// readableLocations resolves items, skipping those in files that cannot be
// read as text.
func readableLocations(ctx context.Context, items []protocolLocation, enc PosEncoding, parseURI func(string) (string, error), textForPath func(string) (string, error)) ([]Location, error) {
	locations := make([]Location, 0, len(items))
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		location, err := item.location(enc, parseURI, textForPath)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			continue
		}
		locations = append(locations, location)
	}
	return locations, nil
}

type protocolLocation struct {
	URI                  string         `json:"uri"`
	Range                *protocolRange `json:"range"`
	TargetURI            string         `json:"targetUri"`
	TargetSelectionRange *protocolRange `json:"targetSelectionRange"`
}

// decodeProtocolLocations accepts a Location, Location[], LocationLink[] or null.
func decodeProtocolLocations(raw json.RawMessage) ([]protocolLocation, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '{' {
		var item protocolLocation
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		return []protocolLocation{item}, nil
	}
	var items []protocolLocation
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func decodeDefinition(ctx context.Context, raw json.RawMessage, enc PosEncoding, textForPath func(string) (string, error)) ([]Location, error) {
	return decodeDefinitionWith(ctx, raw, enc, uriPath, textForPath)
}

func decodeDefinitionWith(ctx context.Context, raw json.RawMessage, enc PosEncoding, parseURI func(string) (string, error), textForPath func(string) (string, error)) ([]Location, error) {
	items, err := decodeProtocolLocations(raw)
	if items == nil || err != nil {
		return nil, err
	}
	locations := make([]Location, 0, len(items))
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		location, err := item.location(enc, parseURI, textForPath)
		if err != nil {
			return nil, err
		}
		locations = append(locations, location)
	}
	return locations, nil
}

func (item protocolLocation) destination(parseURI func(string) (string, error)) (string, *protocolRange, error) {
	uri, span := item.URI, item.Range
	if item.TargetURI != "" {
		uri, span = item.TargetURI, item.TargetSelectionRange
	}
	if span == nil {
		return "", nil, fmt.Errorf("definition location is missing a range")
	}
	path, err := parseURI(uri)
	return path, span, err
}

func (item protocolLocation) location(enc PosEncoding, parseURI func(string) (string, error), textForPath func(string) (string, error)) (Location, error) {
	path, span, err := item.destination(parseURI)
	if err != nil {
		return Location{}, err
	}
	text, err := textForPath(path)
	if err != nil {
		return Location{}, err
	}
	return Location{Path: path, Range: span.offsets(text, enc)}, nil
}
