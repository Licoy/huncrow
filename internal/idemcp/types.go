// Package idemcp implements a lightweight, read-only Model Context Protocol
// (MCP) server and stdio bridge exposing Huncrow's live editor context
// (active file, cursor/selections, and open workspace tabs) to ACP agents.
package idemcp

import (
	"context"
	"strings"
)

const (
	// ServerName identifies Huncrow's built-in IDE MCP server.
	// Using only ASCII letters and underscores avoids client-side name rewriting.
	ServerName = "huncrow_ide"

	// ToolGetActiveEditor returns the active editor file, cursor, and selections.
	ToolGetActiveEditor = "get_active_editor"
	// ToolGetOpenEditors lists open workspace editor tabs (paths and lightweight metadata).
	ToolGetOpenEditors = "get_open_editors"

	// MaxSelectionBytes bounds total embedded selection text returned by get_active_editor.
	MaxSelectionBytes = 64 * 1024

	// ServerInstructions is advertised in MCP initialize and ACP append system prompts.
	ServerInstructions = `You have access to the read-only Huncrow IDE MCP server ("huncrow_ide") with tools "get_active_editor" and "get_open_editors". Call these tools on demand whenever the user's request may depend on their active file, cursor location, selected code, or other open editor tabs (such as "this code", "here", "the current file", or "my open test file") instead of asking the user to paste or name them.`
)

const (
	// ReasonDisabledInSettings indicates ai.includeEditorContext is turned off.
	ReasonDisabledInSettings = "disabled_in_settings"
	// ReasonDisabledForSession indicates the user paused editor context for this chat.
	ReasonDisabledForSession = "disabled_for_session"
	// ReasonInactiveChat indicates the querying session is no longer the active chat.
	ReasonInactiveChat = "inactive_chat"
	// ReasonUnavailable indicates the UI thread could not supply a snapshot in time.
	ReasonUnavailable = "unavailable"
)

// Provider returns a point-in-time snapshot of the editor window for a session.
// Implementations must be safe for concurrent use.
type Provider func(ctx context.Context) Snapshot

// Snapshot captures the editor context available to one chat session.
// Treat nested slices and pointers as immutable after creation.
type Snapshot struct {
	Available     bool
	Reason        string
	WorkspaceRoot string
	ActiveGroup   int
	ActiveEditor  *ActiveEditor
	OpenTabs      []OpenTab
}

// CursorPos is a 1-based line and column caret position.
type CursorPos struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

// Selection is a 1-based line/column selection range and optional selected text.
type Selection struct {
	StartLine   int    `json:"startLine"`
	StartColumn int    `json:"startColumn"`
	EndLine     int    `json:"endLine"`
	EndColumn   int    `json:"endColumn"`
	Text        string `json:"text,omitempty"`
	ByteLength  int    `json:"byteLength"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// ActiveEditor describes the currently focused workspace editor tab.
type ActiveEditor struct {
	Path         string      `json:"path"`
	RelativePath string      `json:"relativePath,omitempty"`
	Kind         string      `json:"kind"`
	Group        int         `json:"group"`
	IsDirty      bool        `json:"isDirty"`
	IsReadOnly   bool        `json:"isReadOnly"`
	IsPreview    bool        `json:"isPreview"`
	LineCount    int         `json:"lineCount,omitempty"`
	Cursor       *CursorPos  `json:"cursor,omitempty"`
	Selections   []Selection `json:"selections,omitempty"`
}

// OpenTab describes one open file tab within the current workspace.
type OpenTab struct {
	Path            string `json:"path"`
	RelativePath    string `json:"relativePath,omitempty"`
	Kind            string `json:"kind"`
	Group           int    `json:"group"`
	IsActive        bool   `json:"isActive"`
	IsActiveInGroup bool   `json:"isActiveInGroup"`
	IsDirty         bool   `json:"isDirty"`
	IsPreview       bool   `json:"isPreview"`
	CursorLine      int    `json:"cursorLine,omitempty"`
	HasSelection    bool   `json:"hasSelection,omitempty"`
}

// IsBuiltinTool reports whether name matches one of Huncrow's built-in read-only
// IDE MCP tools, accepting both bare names and common ACP agent MCP prefixes
// (for example "mcp__huncrow_ide__get_open_editors" or "huncrow_ide/get_active_editor").
func IsBuiltinTool(name string) bool {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return false
	}
	if s == ToolGetActiveEditor || s == ToolGetOpenEditors {
		return true
	}
	for _, prefix := range []string{
		"mcp__" + ServerName + "__",
		"mcp_" + ServerName + "_",
		ServerName + "__",
		ServerName + "/",
		ServerName + ":",
		ServerName + ".",
	} {
		if rest, ok := strings.CutPrefix(s, prefix); ok {
			rest = strings.TrimSpace(rest)
			if rest == ToolGetActiveEditor || rest == ToolGetOpenEditors {
				return true
			}
		}
	}
	return false
}
