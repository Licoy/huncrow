package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Licoy/huncrow/internal/workspace"
)

var (
	ErrCannotRename = errors.New("lsp: no renameable symbol here")
	ErrStaleRename  = errors.New("lsp: rename target has changed")
)

func decodeRenameProvider(raw json.RawMessage) (enabled, prepare bool, err error) {
	raw = bytes.TrimSpace(raw)
	switch string(raw) {
	case "", "false", "null":
		return false, false, nil
	case "true":
		return true, false, nil
	}
	var opts struct {
		Prepare bool `json:"prepareProvider"`
	}
	if err := json.Unmarshal(raw, &opts); err != nil {
		return false, false, fmt.Errorf("lsp: decode renameProvider: %w", err)
	}
	return true, opts.Prepare, nil
}

// RenameSupport reports the state of the current session without waiting.
func (m *Manager) RenameSupport(path string) (ready, supported bool) {
	path = m.documentPath(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	if doc := m.docs[path]; doc != nil && doc.server != nil {
		s := doc.server
		if s.status.State == Ready && s.session != nil && s.session == s.activeSession {
			return true, s.session.rename
		}
	}
	return false, false
}

// RenameTarget binds a prepared position to a single document and server
// session. Treat the returned value as immutable; it can be shared safely.
// An empty Placeholder requests the editor's word at the cursor.
type RenameTarget struct {
	Placeholder string
	doc         *document
	session     *serverSession
	version     int
	position    Position
}

func (t RenameTarget) params() map[string]any {
	return map[string]any{
		"textDocument": map[string]string{"uri": t.session.fileURI(t.doc.path)},
		"position":     t.position,
	}
}

func (m *Manager) renameCurrentLocked(t RenameTarget) bool {
	return !m.closing && t.doc != nil && m.docs[t.doc.path] == t.doc && t.doc.version == t.version &&
		t.doc.server.session == t.session && t.doc.server.activeSession == t.session
}

// RenameCurrent reports whether a prepared rename still belongs to the
// current document version and server process.
func (m *Manager) RenameCurrent(t RenameTarget) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.renameCurrentLocked(t)
}

// PrepareRename requests the server's range/placeholder when advertised.
// Servers without prepare support still own the actual rename operation.
func (m *Manager) PrepareRename(ctx context.Context, path string, offset int) (RenameTarget, error) {
	if err := ctx.Err(); err != nil {
		return RenameTarget{}, err
	}
	doc, s, err := m.waitDocumentLocked(ctx, m.documentPath(path))
	if err != nil {
		return RenameTarget{}, err
	}
	if !s.rename {
		m.mu.Unlock()
		return RenameTarget{}, ErrUnsupported
	}
	text := doc.text
	pos := OffsetToPosition(text, offset, s.enc)
	if PositionToOffset(text, pos, s.enc) != offset {
		m.mu.Unlock()
		return RenameTarget{}, ErrCannotRename
	}
	target := RenameTarget{doc: doc, session: s, version: doc.version, position: pos}
	if !s.prepareRename {
		m.mu.Unlock()
		return target, nil
	}
	await, err := s.rpc.beginCall(ctx, "textDocument/prepareRename", target.params())
	m.mu.Unlock()
	if err != nil {
		return RenameTarget{}, err
	}
	var raw json.RawMessage
	if err := await(&raw); err != nil {
		return RenameTarget{}, err
	}
	if err := ctx.Err(); err != nil {
		return RenameTarget{}, err
	}
	if !m.RenameCurrent(target) {
		return RenameTarget{}, ErrStaleRename
	}
	target.Placeholder, err = decodePrepareRename(raw, text, s.enc)
	return target, err
}

func decodePrepareRename(raw json.RawMessage, text string, enc PosEncoding) (string, error) {
	if !hasJSONValue(raw) {
		return "", ErrCannotRename
	}
	var result struct {
		wireEditRange
		Range           *wireEditRange `json:"range"`
		Placeholder     string         `json:"placeholder"`
		DefaultBehavior bool           `json:"defaultBehavior"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", err
	}
	if result.DefaultBehavior {
		return "", nil
	}
	r := result.wireEditRange
	if result.Range != nil {
		r = *result.Range
	}
	span, ok := renameRange(r, text, enc)
	if !ok || span.Start == span.End {
		return "", ErrCannotRename
	}
	name := result.Placeholder
	if name == "" {
		name = text[span.Start:span.End]
	}
	if strings.ContainsAny(name, "\r\n\x00") {
		return "", ErrCannotRename
	}
	return name, nil
}

// Do not let a stale rename silently clamp to a different symbol or EOF.
func renameRange(r wireEditRange, text string, enc PosEncoding) (Range, bool) {
	span, ok := r.offsets(text, enc)
	return span, ok &&
		OffsetToPosition(text, span.Start, enc) == (Position{*r.Start.Line, *r.Start.Character}) &&
		OffsetToPosition(text, span.End, enc) == (Position{*r.End.Line, *r.End.Character})
}

// Rename returns only server-provided edits. Pin all open versions before
// dispatch so unversioned changes cannot land on newer buffer contents.
func (m *Manager) Rename(ctx context.Context, target RenameTarget, name string) (*WorkspaceEdit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\r\n\x00") {
		return nil, errors.New("lsp: invalid new name")
	}
	m.mu.Lock()
	if !m.renameCurrentLocked(target) {
		m.mu.Unlock()
		return nil, ErrStaleRename
	}
	versions := make(map[string]int, len(m.docs))
	for path, doc := range m.docs {
		versions[path] = doc.version
	}
	params := target.params()
	params["newName"] = name
	s := target.session
	await, err := s.rpc.beginCall(ctx, "textDocument/rename", params)
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := await(&raw); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !m.RenameCurrent(target) {
		return nil, ErrStaleRename
	}
	source := editSourceSnapshot{renameVersions: versions}
	return m.decodeWorkspaceEditWithRuntime(ctx, raw, s.enc, s.runtime, source)
}

func (m *Manager) renameTargetText(ctx context.Context, item *pendingFileEdit, versions map[string]int) (string, string, error) {
	m.mu.Lock()
	if ws := m.workspaceFiles; ws != nil && !ws.Contains(item.path) {
		m.mu.Unlock()
		return "", "", workspace.ErrOutsideWorkspace
	}
	doc := m.documentLocked(item.path)
	if doc != nil {
		defer m.mu.Unlock()
		version, ok := versions[doc.path]
		if !ok || version != doc.version || (item.version != nil && *item.version != version) {
			return "", "", ErrStaleRename
		}
		return doc.path, doc.text, nil
	}
	m.mu.Unlock()
	// gopls uses version zero for files that have never been opened.
	if item.version != nil && *item.version != 0 {
		return "", "", ErrStaleRename
	}
	for path := range versions {
		if sameDocumentPath(path, item.path) {
			return "", "", ErrStaleRename
		}
	}
	text, err := m.targetTextContext(ctx, item.path)
	return item.path, text, err
}
