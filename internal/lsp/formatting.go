package lsp

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

const (
	documentFormattingMethod = "textDocument/formatting"
	rangeFormattingMethod    = "textDocument/rangeFormatting"
)

// TextEdit replaces Text[Start:End] with NewText. Offsets are bytes into FormatResult.Text.
type TextEdit struct {
	Start, End int
	NewText    string
}

// FormattingOptions mirrors LSP FormattingOptions.
type FormattingOptions struct {
	TabSize                int  `json:"tabSize"`
	InsertSpaces           bool `json:"insertSpaces"`
	TrimTrailingWhitespace bool `json:"trimTrailingWhitespace"`
	InsertFinalNewline     bool `json:"insertFinalNewline"`
}

// FormatResult holds edits against the document snapshot the server formatted.
// Compare Text with the current buffer before applying Edits.
type FormatResult struct {
	Text  string
	Edits []TextEdit // Nonoverlapping, sorted by Start. Equal-offset inserts retain server order.
}

// FormatSupport reports the status and formatting capabilities of the document's server.
type FormatSupport struct {
	Server   bool // The document is open with a starting or running server.
	Ready    bool // The server is initialized and Document and Range are available.
	Document bool // The server supports document formatting.
	Range    bool // The server supports range formatting.
}

// FormatSupport reports the current state without waiting for the server.
func (m *Manager) FormatSupport(path string) FormatSupport {
	path = m.documentPath(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	doc := m.docs[path]
	if doc == nil || doc.server == nil {
		return FormatSupport{}
	}
	s := doc.server
	switch s.status.State {
	case Starting:
		return FormatSupport{Server: true}
	case Ready:
		// A departing process may have detached before its status is updated.
		if session := s.session; session != nil && s.activeSession == session {
			return FormatSupport{Server: true, Ready: true, Document: session.documentFormatting, Range: session.rangeFormatting}
		}
	}
	return FormatSupport{}
}

// Format requests formatting for an open document. It returns ErrUnsupported
// when its server does not provide document formatting.
func (m *Manager) Format(ctx context.Context, path string, opts FormattingOptions) (FormatResult, error) {
	return m.format(ctx, path, documentFormattingMethod, documentRequestOptions{formatting: &opts})
}

// FormatRange requests formatting for a range of byte offsets in an open
// document. It returns ErrUnsupported when its server does not provide range formatting.
func (m *Manager) FormatRange(ctx context.Context, path string, start, end int, opts FormattingOptions) (FormatResult, error) {
	return m.format(ctx, path, rangeFormattingMethod, documentRequestOptions{formatting: &opts, selection: &Range{Start: start, End: end}})
}

func (m *Manager) format(ctx context.Context, path, method string, opts documentRequestOptions) (FormatResult, error) {
	if err := ctx.Err(); err != nil {
		return FormatResult{}, err
	}
	raw, text, enc, err := m.documentRequest(ctx, m.documentPath(path), method, opts)
	if err := ctx.Err(); err != nil {
		return FormatResult{}, err
	}
	if err != nil {
		return FormatResult{}, err
	}
	edits, err := decodeFormattingEdits(raw, text, enc)
	if err := ctx.Err(); err != nil {
		return FormatResult{}, err
	}
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{Text: text, Edits: edits}, nil
}

func formattingRange(text string, selection Range, enc PosEncoding) (protocolRange, error) {
	start, end := selection.Start, selection.End
	if start < 0 || end < start || end > len(text) {
		return protocolRange{}, fmt.Errorf("lsp: invalid formatting range [%d, %d) for a %d-byte document", start, end, len(text))
	}
	wire := protocolRange{Start: OffsetToPosition(text, start, enc), End: OffsetToPosition(text, end, enc)}
	if wire.offsets(text, enc) != selection {
		return protocolRange{}, fmt.Errorf("lsp: formatting range [%d, %d) splits a character or line ending", start, end)
	}
	return wire, nil
}

type wirePosition struct {
	Line      *int `json:"line"`
	Character *int `json:"character"`
}

type wireEditRange struct {
	Start wirePosition `json:"start"`
	End   wirePosition `json:"end"`
}

func (r wireEditRange) offsets(text string, enc PosEncoding) (Range, bool) {
	from, to := r.Start, r.End
	if from.Line == nil || from.Character == nil || to.Line == nil || to.Character == nil {
		return Range{}, false
	}
	start, startOK := positionToOffset(text, Position{Line: *from.Line, Character: *from.Character}, enc)
	end, endOK := positionToOffset(text, Position{Line: *to.Line, Character: *to.Character}, enc)
	return Range{Start: start, End: end}, startOK && endOK && end >= start
}

type wireTextEdit struct {
	Range   wireEditRange `json:"range"`
	NewText *string       `json:"newText"`
}

func decodeFormattingEdits(raw json.RawMessage, text string, enc PosEncoding) ([]TextEdit, error) {
	return decodeTextEdits(raw, text, enc, "formatting")
}

func decodeTextEdits(raw json.RawMessage, text string, enc PosEncoding, kind string) ([]TextEdit, error) {
	var wireEdits []wireTextEdit
	if err := json.Unmarshal(raw, &wireEdits); err != nil {
		return nil, fmt.Errorf("lsp: decode %s edits: %w", kind, err)
	}
	return decodeWireTextEdits(wireEdits, text, enc, kind)
}

func decodeWireTextEdits(wireEdits []wireTextEdit, text string, enc PosEncoding, kind string) ([]TextEdit, error) {
	if len(wireEdits) == 0 {
		return nil, nil
	}

	edits := make([]TextEdit, len(wireEdits))
	for i, edit := range wireEdits {
		if edit.NewText == nil {
			return nil, fmt.Errorf("lsp: incomplete %s edit %d", kind, i)
		}
		r, ok := edit.Range.offsets(text, enc)
		if !ok {
			return nil, fmt.Errorf("lsp: invalid range in %s edit %d", kind, i)
		}
		edits[i] = TextEdit{Start: r.Start, End: r.End, NewText: *edit.NewText}
	}
	slices.SortStableFunc(edits, func(a, b TextEdit) int { return cmp.Compare(a.Start, b.Start) })
	// LSP allows same-start inserts before a single replacement at that position.
	end := 0
	for _, edit := range edits {
		if edit.Start < end {
			return nil, fmt.Errorf("lsp: overlapping %s edits at byte %d", kind, edit.Start)
		}
		end = edit.End
	}
	return edits, nil
}
