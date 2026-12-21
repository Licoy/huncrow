package lsp

import "slices"

// Severity is the protocol diagnostic severity (1 error, 2 warning,
// 3 information, 4 hint).
type Severity int

// DiagnosticTag is a protocol diagnostic tag (1 unnecessary, 2 deprecated).
type DiagnosticTag int

const (
	DiagnosticTagUnnecessary DiagnosticTag = 1
	DiagnosticTagDeprecated  DiagnosticTag = 2
)

// Range is a half-open range of UTF-8 byte offsets in a document.
type Range struct{ Start, End int }

// OverlapsEdit checks completion conflicts, including coincident insertions.
func (r Range) OverlapsEdit(e TextEdit) bool {
	return r.Start == e.Start || r.Start < e.End && e.Start < r.End
}

type Diagnostic struct {
	Range                 Range
	Severity              Severity
	Message, Source, Code string
	Tags                  []DiagnosticTag
}

// HasTag reports whether d carries tag.
func (d Diagnostic) HasTag(tag DiagnosticTag) bool {
	return slices.Contains(d.Tags, tag)
}

// Edit describes a replacement whose range refers to the pre-change text.
type Edit struct {
	Range Range
	Text  string
}

type CompletionItem struct {
	Label, Detail, Documentation string
	Kind                         int
	InsertText                   string
	Snippet                      bool
	Replace                      *Range
	SortText, FilterText         string
	AdditionalTextEdits          []TextEdit // Sorted, in the same snapshot as Replace.
}

type HoverResult struct {
	Contents string
	Markdown bool
	Range    *Range
}

type Location struct {
	Path  string
	Range Range
}

// SymbolKind is an LSP SymbolKind (1 File .. 26 TypeParameter).
type SymbolKind int

const maxSymbolKind = 26

// DocumentSymbol is one node of a document's symbol tree. Ranges are byte
// offsets in the text returned by DocumentSymbols.
type DocumentSymbol struct {
	Name, Detail string
	Kind         SymbolKind
	Range        Range // whole extent
	Selection    Range // the name
	Children     []DocumentSymbol
}

// State is a language server's current lifecycle state.
type State int

const (
	Missing State = iota
	Starting
	Ready
	Crashed
	Stopped
)

type ServerStatus struct {
	Name        string
	Languages   []string
	State       State
	Version     string
	Err         string
	Stderr      string // Captured stderr tail for a crashed process.
	InstallHint string
	Restarts    int
	// Progress lists the server's in-flight work-done progress, oldest first.
	Progress []Progress
}

// Progress describes an active unit of a server's work.
type Progress struct {
	Title      string // Title from the begin notification.
	Message    string // Latest message, which may be empty.
	Percentage int    // 0-100, or -1 if the server did not report one.
}

// ServerMessage is a server message for the user.
type ServerMessage struct {
	Server  string
	Type    MessageType
	Message string
}

// MessageType is the protocol message severity.
type MessageType int

const (
	MessageError MessageType = iota + 1
	MessageWarning
	MessageInfo
	MessageLog
)
