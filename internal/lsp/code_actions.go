package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
)

const (
	codeActionMethod        = "textDocument/codeAction"
	codeActionResolveMethod = "codeAction/resolve"
	executeCommandMethod    = "workspace/executeCommand"
)

// CodeActionTriggerKind values defined by LSP 3.17.
const (
	CodeActionTriggerInvoked   = 1
	CodeActionTriggerAutomatic = 2
)

// CodeActionSupport reports the status and code-action capabilities of the document's server.
type CodeActionSupport struct {
	Server, Ready, Supported, Resolve bool
}

// Command describes an LSP command executed via workspace/executeCommand.
type Command struct {
	Title, Command string
	Arguments      json.RawMessage
}

// FileEdit holds validated edits targeting a single file snapshot.
// Compare Text with the current buffer or file content before applying Edits.
type FileEdit struct {
	Path  string
	Text  string
	Edits []TextEdit
}

// WorkspaceEdit groups per-file edits decoded from an LSP WorkspaceEdit.
type WorkspaceEdit struct {
	Files []FileEdit
}

// CodeAction represents a decoded LSP CodeAction or legacy Command item.
type CodeAction struct {
	Title, Kind string
	IsPreferred bool
	Edit        *WorkspaceEdit
	Command     *Command
	raw         json.RawMessage
	hasData     bool
}

// NeedsResolve reports whether the action has no Edit yet and carries a wire
// CodeAction payload that can be resolved via ResolveCodeAction.
func (a CodeAction) NeedsResolve() bool {
	return a.Edit == nil && len(a.raw) > 0 && (a.Command == nil || a.hasData)
}

// CodeActionResult holds the document snapshot text and decoded code actions.
type CodeActionResult struct {
	Text    string
	Actions []CodeAction
}

// CodeActionOptions customizes a textDocument/codeAction request.
type CodeActionOptions struct {
	Only        []string
	TriggerKind int
}

// OnApplyEdit replaces the handler for server-initiated workspace/applyEdit
// requests. The handler runs off the RPC read loop so nested requests do not
// deadlock.
func (m *Manager) OnApplyEdit(fn func(label string, edit WorkspaceEdit) (bool, string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.applyEditFn = fn
}

// CodeActionSupport reports the current state without waiting for the server.
func (m *Manager) CodeActionSupport(path string) CodeActionSupport {
	path = m.documentPath(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	doc := m.docs[path]
	if doc == nil || doc.server == nil {
		return CodeActionSupport{}
	}
	s := doc.server
	switch s.status.State {
	case Starting:
		return CodeActionSupport{Server: true}
	case Ready:
		// A departing process may have detached before its status is updated.
		if session := s.session; session != nil && s.activeSession == session {
			return CodeActionSupport{
				Server:    true,
				Ready:     true,
				Supported: session.codeAction,
				Resolve:   session.codeActionResolve,
			}
		}
	}
	return CodeActionSupport{}
}

// SupportsCodeActionKind reports whether path's ready language server supports
// code actions and may provide kind (based on advertised
// codeActionProvider.codeActionKinds, or any kind when none were listed).
func (m *Manager) SupportsCodeActionKind(path, kind string) bool {
	path = m.documentPath(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	doc := m.docs[path]
	if doc == nil || doc.server == nil {
		return false
	}
	s := doc.server
	if s.status.State != Ready {
		return false
	}
	if session := s.session; session != nil && s.activeSession == session {
		return session.supportsCodeActionKind(kind)
	}
	return false
}

func (s *serverSession) supportsCodeActionKind(kind string) bool {
	if !s.codeAction {
		return false
	}
	if kind == "" || len(s.codeActionKinds) == 0 {
		return true
	}
	for _, advertised := range s.codeActionKinds {
		if advertisedKindSupports(advertised, kind) {
			return true
		}
	}
	return false
}

func (s *serverSession) supportsAnyCodeActionKind(only []string) bool {
	if !s.codeAction {
		return false
	}
	if len(only) == 0 || len(s.codeActionKinds) == 0 {
		return true
	}
	for _, requested := range only {
		if s.supportsCodeActionKind(requested) {
			return true
		}
	}
	return false
}

func advertisedKindSupports(advertised, requested string) bool {
	if advertised == "" || requested == "" {
		return true
	}
	return advertised == requested ||
		strings.HasPrefix(requested, advertised+".") ||
		strings.HasPrefix(advertised, requested+".")
}

func codeActionKindMatches(kind string, only []string) bool {
	if len(only) == 0 {
		return true
	}
	for _, wanted := range only {
		if wanted == "" {
			return true
		}
		if kind != "" && (kind == wanted || strings.HasPrefix(kind, wanted+".")) {
			return true
		}
	}
	return false
}

// CodeActions requests code actions for a byte range in an open document.
// Overlapping cached wire diagnostics are passed losslessly in context.diagnostics.
// It returns ErrUnsupported when the server does not provide code actions
// (or explicitly advertises codeActionKinds that exclude opts.Only).
func (m *Manager) CodeActions(ctx context.Context, path string, span Range, opts CodeActionOptions) (CodeActionResult, error) {
	if err := ctx.Err(); err != nil {
		return CodeActionResult{}, err
	}
	path = m.documentPath(path)
	doc, session, err := m.waitDocumentLocked(ctx, path)
	if err != nil {
		return CodeActionResult{}, err
	}
	if !session.codeAction || !session.supportsAnyCodeActionKind(opts.Only) {
		m.mu.Unlock()
		return CodeActionResult{}, ErrUnsupported
	}
	snapshot, enc, rt := doc.versionedText, session.enc, session.runtime
	wireRange, err := codeActionRange(snapshot.text, span, enc)
	if err != nil {
		m.mu.Unlock()
		return CodeActionResult{}, err
	}
	diags := doc.overlappingRawDiagnosticsLocked(session, snapshot.text, enc, span)
	contextParams := map[string]any{
		"diagnostics": diags,
	}
	if len(opts.Only) > 0 {
		contextParams["only"] = slices.Clone(opts.Only)
	}
	if opts.TriggerKind > 0 {
		contextParams["triggerKind"] = opts.TriggerKind
	}
	params := map[string]any{
		"textDocument": map[string]string{"uri": rt.FileURI(path)},
		"range":        wireRange,
		"context":      contextParams,
	}
	await, err := session.rpc.beginCall(ctx, codeActionMethod, params)
	m.mu.Unlock()
	if err != nil {
		return CodeActionResult{}, err
	}
	var raw json.RawMessage
	if err := await(&raw); err != nil {
		return CodeActionResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return CodeActionResult{}, err
	}
	source := editSourceSnapshot{path: path, version: snapshot.version, text: snapshot.text, valid: true}
	actions, err := m.decodeCodeActions(ctx, raw, enc, rt, source, opts.Only)
	if err != nil {
		return CodeActionResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return CodeActionResult{}, err
	}
	return CodeActionResult{Text: snapshot.text, Actions: actions}, nil
}

// ResolveCodeAction resolves a lazy CodeAction via codeAction/resolve.
// It returns ErrUnsupported when the server does not support codeAction/resolve.
func (m *Manager) ResolveCodeAction(ctx context.Context, path string, action CodeAction) (CodeAction, error) {
	if err := ctx.Err(); err != nil {
		return CodeAction{}, err
	}
	if len(action.raw) == 0 {
		if action.Edit != nil || action.Command != nil {
			return action, nil
		}
		return CodeAction{}, errors.New("lsp: code action cannot be resolved")
	}
	path = m.documentPath(path)
	doc, session, err := m.waitDocumentLocked(ctx, path)
	if err != nil {
		return CodeAction{}, err
	}
	if !session.codeAction || !session.codeActionResolve {
		m.mu.Unlock()
		return CodeAction{}, ErrUnsupported
	}
	snapshot, enc, rt := doc.versionedText, session.enc, session.runtime
	await, err := session.rpc.beginCall(ctx, codeActionResolveMethod, action.raw)
	m.mu.Unlock()
	if err != nil {
		return CodeAction{}, err
	}
	var raw json.RawMessage
	if err := await(&raw); err != nil {
		return CodeAction{}, err
	}
	if err := ctx.Err(); err != nil {
		return CodeAction{}, err
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return CodeAction{}, errors.New("lsp: codeAction/resolve returned null")
	}
	source := editSourceSnapshot{path: path, version: snapshot.version, text: snapshot.text, valid: true}
	resolved, include, err := m.decodeCodeActionItem(ctx, raw, enc, rt, source, nil)
	if err != nil {
		return CodeAction{}, err
	}
	if !include {
		return CodeAction{}, errors.New("lsp: resolved code action is disabled")
	}
	if resolved.Kind == "" {
		resolved.Kind = action.Kind
	}
	return resolved, nil
}

// ExecuteCommand executes an LSP command on the server serving the open document at path.
func (m *Manager) ExecuteCommand(ctx context.Context, path string, cmd Command) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if cmd.Command == "" {
		return errors.New("lsp: command name is empty")
	}
	path = m.documentPath(path)
	_, session, err := m.waitDocumentLocked(ctx, path)
	if err != nil {
		return err
	}
	params := map[string]any{
		"command": cmd.Command,
	}
	if args := bytes.TrimSpace(cmd.Arguments); len(args) > 0 && !bytes.Equal(args, []byte("null")) {
		params["arguments"] = json.RawMessage(args)
	}
	await, err := session.rpc.beginCall(ctx, executeCommandMethod, params)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	return await(nil)
}

// waitDocumentLocked waits until path's server leaves Starting, returning with
// Manager.mu held on success and unlocked on error.
func (m *Manager) waitDocumentLocked(ctx context.Context, path string) (*document, *serverSession, error) {
	m.mu.Lock()
	doc := m.docs[path]
	if doc != nil && doc.server == nil {
		m.mu.Unlock()
		return nil, nil, fmt.Errorf("lsp: no server for document language %q", doc.lang)
	}
	for doc != nil && m.docs[path] == doc && doc.server.status.State == Starting {
		changed := doc.server.changed
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-changed:
		}
		m.mu.Lock()
	}
	if doc == nil || m.docs[path] != doc {
		m.mu.Unlock()
		return nil, nil, fmt.Errorf("lsp: document %q is not open", path)
	}
	session := doc.server.session
	if session == nil {
		m.mu.Unlock()
		return nil, nil, errors.New("lsp: server is not ready")
	}
	return doc, session, nil
}

func codeActionRange(text string, span Range, enc PosEncoding) (protocolRange, error) {
	if span.Start < 0 || span.End < span.Start || span.End > len(text) {
		return protocolRange{}, fmt.Errorf("lsp: invalid code action range [%d, %d) for a %d-byte document", span.Start, span.End, len(text))
	}
	return protocolRange{
		Start: OffsetToPosition(text, span.Start, enc),
		End:   OffsetToPosition(text, span.End, enc),
	}, nil
}

func (doc *document) overlappingRawDiagnosticsLocked(session *serverSession, text string, enc PosEncoding, span Range) []json.RawMessage {
	diags := make([]json.RawMessage, 0)
	if doc.rawDiagsSession != session {
		return diags
	}
	for _, cached := range doc.rawDiags {
		if rangesOverlap(cached.wireRange.offsets(text, enc), span) {
			diags = append(diags, cached.raw)
		}
	}
	return diags
}

func rangesOverlap(a, b Range) bool {
	return a.Start <= b.End && b.Start <= a.End
}

type editSourceSnapshot struct {
	path           string
	version        int
	text           string
	valid          bool
	renameVersions map[string]int
}

func (m *Manager) decodeCodeActions(ctx context.Context, raw json.RawMessage, enc PosEncoding, rt Runtime, source editSourceSnapshot, only []string) ([]CodeAction, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("lsp: decode code actions: %w", err)
	}
	if len(items) == 0 {
		return nil, nil
	}
	actions := make([]CodeAction, 0, len(items))
	for i, itemRaw := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		action, include, err := m.decodeCodeActionItem(ctx, itemRaw, enc, rt, source, only)
		if err != nil {
			return nil, fmt.Errorf("lsp: decode code action %d: %w", i, err)
		}
		if include {
			actions = append(actions, action)
		}
	}
	slices.SortStableFunc(actions, func(a, b CodeAction) int {
		switch {
		case a.IsPreferred && !b.IsPreferred:
			return -1
		case !a.IsPreferred && b.IsPreferred:
			return 1
		default:
			return 0
		}
	})
	return actions, nil
}

func (m *Manager) decodeCodeActionItem(ctx context.Context, raw json.RawMessage, enc PosEncoding, rt Runtime, source editSourceSnapshot, only []string) (CodeAction, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	var wire struct {
		Title       *string         `json:"title"`
		Kind        string          `json:"kind"`
		IsPreferred bool            `json:"isPreferred"`
		Disabled    json.RawMessage `json:"disabled"`
		Edit        json.RawMessage `json:"edit"`
		Command     json.RawMessage `json:"command"`
		Arguments   json.RawMessage `json:"arguments"`
		Data        json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &wire); err != nil {
		return CodeAction{}, false, err
	}
	if wire.Title == nil {
		return CodeAction{}, false, errors.New("missing title")
	}

	cmdRaw := bytes.TrimSpace(wire.Command)
	// Legacy Command items have a string "command" field instead of a Command object.
	if len(cmdRaw) > 0 && cmdRaw[0] == '"' {
		var cmdName string
		if err := json.Unmarshal(cmdRaw, &cmdName); err != nil {
			return CodeAction{}, false, err
		}
		if cmdName == "" {
			return CodeAction{}, false, errors.New("empty command name")
		}
		if !codeActionKindMatches("", only) {
			return CodeAction{}, false, nil
		}
		return CodeAction{
			Title: *wire.Title,
			Command: &Command{
				Title:     *wire.Title,
				Command:   cmdName,
				Arguments: cloneJSONValue(wire.Arguments),
			},
		}, true, nil
	}

	if hasJSONValue(wire.Disabled) {
		return CodeAction{}, false, nil
	}
	if !codeActionKindMatches(wire.Kind, only) {
		return CodeAction{}, false, nil
	}

	action := CodeAction{
		Title:       *wire.Title,
		Kind:        wire.Kind,
		IsPreferred: wire.IsPreferred,
		raw:         slices.Clone(trimmed),
		hasData:     hasJSONValue(wire.Data),
	}
	if editRaw := bytes.TrimSpace(wire.Edit); len(editRaw) > 0 && !bytes.Equal(editRaw, []byte("null")) {
		edit, err := m.decodeWorkspaceEditWithRuntime(ctx, editRaw, enc, rt, source)
		if err != nil {
			return CodeAction{}, false, err
		}
		action.Edit = edit
	}
	if len(cmdRaw) > 0 && !bytes.Equal(cmdRaw, []byte("null")) {
		var wireCmd struct {
			Title     string          `json:"title"`
			Command   *string         `json:"command"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(cmdRaw, &wireCmd); err != nil {
			return CodeAction{}, false, fmt.Errorf("decode command: %w", err)
		}
		if wireCmd.Command == nil || *wireCmd.Command == "" {
			return CodeAction{}, false, errors.New("code action command is missing command name")
		}
		action.Command = &Command{
			Title:     wireCmd.Title,
			Command:   *wireCmd.Command,
			Arguments: cloneJSONValue(wireCmd.Arguments),
		}
	}
	return action, true, nil
}

type pendingFileEdit struct {
	path    string
	version *int
	edits   []wireTextEdit
}

func (m *Manager) decodeWorkspaceEdit(ctx context.Context, raw json.RawMessage, enc PosEncoding, wslDistro string, source editSourceSnapshot) (*WorkspaceEdit, error) {
	return m.decodeWorkspaceEditWithRuntime(ctx, raw, enc, serverRuntime{wslDistro: wslDistro}, source)
}

func (m *Manager) decodeWorkspaceEditWithRuntime(ctx context.Context, raw json.RawMessage, enc PosEncoding, rt Runtime, source editSourceSnapshot) (*WorkspaceEdit, error) {
	var wire struct {
		Changes         map[string]json.RawMessage `json:"changes"`
		DocumentChanges []json.RawMessage          `json:"documentChanges"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("lsp: decode workspace edit: %w", err)
	}

	var pending []*pendingFileEdit
	findOrAdd := func(targetPath string, version *int) (*pendingFileEdit, error) {
		for _, item := range pending {
			if sameDocumentPath(item.path, targetPath) {
				if item.version != nil && version != nil && *item.version != *version {
					return nil, fmt.Errorf("lsp: conflicting document versions %d and %d for %q", *item.version, *version, targetPath)
				}
				if item.version == nil {
					item.version = version
				}
				return item, nil
			}
		}
		item := &pendingFileEdit{path: targetPath, version: version}
		pending = append(pending, item)
		return item, nil
	}

	if len(wire.DocumentChanges) > 0 {
		for i, entryRaw := range wire.DocumentChanges {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			var entry struct {
				Kind         string `json:"kind"`
				TextDocument *struct {
					URI     string `json:"uri"`
					Version *int   `json:"version"`
				} `json:"textDocument"`
				Edits []wireTextEdit `json:"edits"`
			}
			if err := json.Unmarshal(entryRaw, &entry); err != nil {
				return nil, fmt.Errorf("lsp: decode workspace documentChange %d: %w", i, err)
			}
			if entry.Kind != "" {
				return nil, fmt.Errorf("lsp: unsupported workspace edit resource operation %q", entry.Kind)
			}
			if entry.TextDocument == nil || entry.TextDocument.URI == "" {
				return nil, fmt.Errorf("lsp: workspace documentChange %d is missing textDocument.uri", i)
			}
			targetPath, err := runtimeURIPath(rt, entry.TextDocument.URI)
			if err != nil {
				return nil, err
			}
			item, err := findOrAdd(targetPath, entry.TextDocument.Version)
			if err != nil {
				return nil, err
			}
			item.edits = append(item.edits, entry.Edits...)
		}
	} else if len(wire.Changes) > 0 {
		uris := make([]string, 0, len(wire.Changes))
		for uri := range wire.Changes {
			uris = append(uris, uri)
		}
		slices.Sort(uris)
		for _, uri := range uris {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			targetPath, err := runtimeURIPath(rt, uri)
			if err != nil {
				return nil, err
			}
			var wireEdits []wireTextEdit
			if err := json.Unmarshal(wire.Changes[uri], &wireEdits); err != nil {
				return nil, fmt.Errorf("lsp: decode workspace edits for %s: %w", uri, err)
			}
			item, err := findOrAdd(targetPath, nil)
			if err != nil {
				return nil, err
			}
			item.edits = append(item.edits, wireEdits...)
		}
	}

	if len(pending) == 0 {
		return &WorkspaceEdit{}, nil
	}
	files := make([]FileEdit, 0, len(pending))
	for _, item := range pending {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(item.edits) == 0 {
			continue
		}
		resolvedPath, text, err := m.editTargetText(ctx, item, source)
		if err != nil {
			return nil, err
		}
		if source.renameVersions != nil {
			for _, edit := range item.edits {
				if _, ok := renameRange(edit.Range, text, enc); !ok {
					return nil, fmt.Errorf("lsp: invalid rename range in %q", resolvedPath)
				}
			}
		}
		edits, err := decodeWireTextEdits(item.edits, text, enc, "workspace")
		if err != nil {
			return nil, err
		}
		files = append(files, FileEdit{Path: resolvedPath, Text: text, Edits: edits})
	}
	return &WorkspaceEdit{Files: files}, nil
}

func (m *Manager) editTargetText(ctx context.Context, item *pendingFileEdit, source editSourceSnapshot) (string, string, error) {
	path, version := item.path, item.version
	if source.renameVersions != nil {
		return m.renameTargetText(ctx, item, source.renameVersions)
	}
	if source.valid && sameDocumentPath(path, source.path) {
		if version == nil || *version == source.version {
			return source.path, source.text, nil
		}
	}
	m.mu.Lock()
	doc := m.documentLocked(path)
	if doc != nil {
		docPath := doc.path
		snap, ok := doc.snapshot(version)
		m.mu.Unlock()
		if !ok {
			return "", "", fmt.Errorf("lsp: workspace edit version %d does not match open document %q", *version, docPath)
		}
		return docPath, snap.text, nil
	}
	m.mu.Unlock()
	text, err := m.targetTextContext(ctx, path)
	if err != nil {
		return "", "", err
	}
	return path, text, nil
}

func (m *Manager) handleApplyEdit(s *server, session *serverSession, raw json.RawMessage) (bool, string) {
	m.mu.Lock()
	if m.closing || s.session != session {
		m.mu.Unlock()
		return false, "server session is not active"
	}
	fn := m.applyEditFn
	enc, rt := session.enc, session.runtime
	m.mu.Unlock()
	if fn == nil {
		return false, "workspace/applyEdit handler is not registered"
	}
	var params struct {
		Label string          `json:"label"`
		Edit  json.RawMessage `json:"edit"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return false, fmt.Sprintf("decode workspace/applyEdit params: %v", err)
	}
	editRaw := bytes.TrimSpace(params.Edit)
	if len(editRaw) == 0 || bytes.Equal(editRaw, []byte("null")) {
		return false, "workspace/applyEdit is missing edit"
	}
	edit, err := m.decodeWorkspaceEditWithRuntime(context.Background(), editRaw, enc, rt, editSourceSnapshot{})
	if err != nil {
		return false, err.Error()
	}
	return fn(params.Label, *edit)
}

func sameDocumentPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func hasJSONValue(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func cloneJSONValue(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return slices.Clone(trimmed)
}
