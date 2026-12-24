package lsp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	documentfs "github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/workspace"
)

type document struct {
	path   string
	server *server
	lang   string
	versionedText
	history []versionedText

	diagGen         uint64
	diagTimer       *time.Timer
	diagCancel      context.CancelFunc
	diagResultID    string
	rawDiags        []cachedDiagnostic
	rawDiagsVersion int
	rawDiagsSession *serverSession
}

type versionedText struct {
	version int
	text    string
}

type documentEvent struct {
	method         string
	path           string
	lang           string
	previous, text string
	version        int
	edits          []Edit
}

func openEvent(path string, doc *document) documentEvent {
	return documentEvent{method: "textDocument/didOpen", path: path, lang: doc.lang, version: doc.version, text: doc.text}
}

func (m *Manager) documentPath(path string) string {
	style := m.pathStyle()
	if !style.IsAbs(path) {
		return style.Join(m.root, path)
	}
	return style.Clean(path)
}

// documentLocked returns the open document for path. Servers may report
// Windows drive letters in a different case than the editor, so Windows
// lookups also match case-insensitively.
func (m *Manager) documentLocked(path string) *document {
	if doc := m.docs[path]; doc != nil {
		return doc
	}
	if !m.runtime.IsRemote() && runtime.GOOS == "windows" {
		for key, doc := range m.docs {
			if strings.EqualFold(key, path) {
				return doc
			}
		}
	}
	return nil
}

// Open tracks a document and asynchronously starts its language server.
func (m *Manager) Open(path, lang string, version int, text string) {
	if path == "" {
		return
	}
	path = m.documentPath(path)
	if lang == "" {
		lang = LanguageFor(m.specs, path)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing || m.docs[path] != nil {
		return
	}
	doc := &document{path: path, lang: lang, versionedText: versionedText{version, text}}
	m.docs[path] = doc
	for _, s := range m.servers {
		if !slices.Contains(s.spec.Languages, lang) {
			continue
		}
		doc.server = s
		if s.run == nil && (s.status.State == Stopped || s.status.State == Missing) {
			s.path = path
			m.startLocked(s)
		} else {
			m.sendLocked(s, openEvent(path, doc))
			if s.session != nil && s.session.diagnosticProvider {
				m.pullDocumentLocked(doc, s, s.session)
			}
		}
		return
	}
}

// Change updates an open document if version is newer than its current version.
func (m *Manager) Change(path string, version int, edits []Edit, full string) {
	path = m.documentPath(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	doc := m.docs[path]
	if doc == nil || version <= doc.version {
		return
	}
	if doc.server == nil {
		doc.versionedText = versionedText{version, full}
		return
	}
	event := documentEvent{
		method: "textDocument/didChange", path: path, version: version, edits: slices.Clone(edits),
		previous: doc.text, text: full,
	}
	doc.remember()
	doc.versionedText = versionedText{version, full}
	m.sendLocked(doc.server, event)
	if s := doc.server; s.session != nil && s.session.diagnosticProvider {
		m.scheduleDocumentPullLocked(doc, s, s.session, diagnosticPullDebounce)
	}
}

// Save reports a save for an open document.
func (m *Manager) Save(path string, text string) {
	path = m.documentPath(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	if doc := m.docs[path]; doc != nil && doc.server != nil {
		m.sendLocked(doc.server, documentEvent{method: "textDocument/didSave", path: path, text: text})
		if s := doc.server; s.session != nil && s.session.diagnosticProvider {
			m.pullDocumentLocked(doc, s, s.session)
			if s.session.diagnosticInterFile {
				m.scheduleSiblingPullsLocked(s, s.session, doc)
			}
		}
	}
}

// Close stops tracking a document and sends its close notification.
func (m *Manager) Close(path string) {
	path = m.documentPath(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	if doc := m.docs[path]; doc != nil {
		doc.resetDiagnosticsLocked()
		delete(m.docs, path)
		if doc.server != nil {
			doc.server.signalChanged()
			m.sendLocked(doc.server, documentEvent{method: "textDocument/didClose", path: path})
		}
	}
}

func (m *Manager) sendLocked(s *server, event documentEvent) {
	if s.session != nil {
		if err := s.session.send(event); err != nil {
			m.enqueueEvent(func() { m.report(fmt.Errorf("lsp: %s: %w", event.method, err)) })
		}
	} else if s.pending != nil {
		s.pending = append(s.pending, event)
	}
}

func (s *serverSession) send(event documentEvent) error {
	document := map[string]any{"uri": s.fileURI(event.path)}
	params := map[string]any{"textDocument": document}
	switch event.method {
	case "textDocument/didOpen", "textDocument/didClose":
		if !s.sync.OpenClose {
			return nil
		}
		if event.method == "textDocument/didOpen" {
			document["languageId"], document["version"], document["text"] = event.lang, event.version, event.text
		}
	case "textDocument/didChange":
		if s.sync.Change == 0 {
			return nil
		}
		document["version"] = event.version
		changes := []contentChange{{Text: event.text}}
		if s.sync.Change == 2 {
			changes = incrementalChanges(event.previous, event.text, event.edits, s.enc)
		}
		params["contentChanges"] = changes
	case "textDocument/didSave":
		if !s.sync.didSave {
			return nil
		}
		if s.sync.saveText {
			params["text"] = event.text
		}
	}
	return s.rpc.notify(event.method, params)
}

type contentChange struct {
	Range *protocolRange `json:"range,omitempty"`
	Text  string         `json:"text"`
}

func incrementalChanges(previous, full string, edits []Edit, encoding PosEncoding) []contentChange {
	// Apply original ranges right-to-left so edits at a larger offset do not
	// move the coordinates of earlier edits. Equal-offset inserts retain their
	// input order in the resulting text.
	slices.SortStableFunc(edits, func(a, b Edit) int {
		if a.Range.Start != b.Range.Start {
			return cmp.Compare(a.Range.Start, b.Range.Start)
		}
		return cmp.Compare(a.Range.End, b.Range.End)
	})

	changes := make([]contentChange, len(edits))
	remaining, cursor := full, 0
	for i, edit := range edits {
		r := edit.Range
		if r.Start < cursor || r.End < r.Start || r.End > len(previous) {
			return replaceDocument(previous, full, encoding)
		}
		var ok bool
		remaining, ok = strings.CutPrefix(remaining, previous[cursor:r.Start])
		if !ok {
			return replaceDocument(previous, full, encoding)
		}
		// A right-hand edit can combine a standalone CR with an LF. At a
		// shared boundary that would move the earlier edit's wire endpoint.
		if i > 0 && r.Start == cursor && cursor > 0 && previous[cursor-1] == '\r' && strings.HasPrefix(remaining, "\n") {
			return replaceDocument(previous, full, encoding)
		}
		remaining, ok = strings.CutPrefix(remaining, edit.Text)
		if !ok {
			return replaceDocument(previous, full, encoding)
		}
		wire := protocolRange{Start: OffsetToPosition(previous, r.Start, encoding), End: OffsetToPosition(previous, r.End, encoding)}
		if wire.offsets(previous, encoding) != r {
			return replaceDocument(previous, full, encoding)
		}
		changes[len(edits)-i-1] = contentChange{Range: &wire, Text: edit.Text}
		cursor = r.End
	}
	if len(changes) == 0 || remaining != previous[cursor:] {
		return replaceDocument(previous, full, encoding)
	}
	return changes
}

func replaceDocument(previous, full string, encoding PosEncoding) []contentChange {
	// A ranged replacement preserves incremental sync when the supplied edits
	// target a skipped version or cannot be represented as LSP positions.
	return []contentChange{{Range: &protocolRange{End: OffsetToPosition(previous, len(previous), encoding)}, Text: full}}
}

func (m *Manager) query(ctx context.Context, path string, offset int, method string) (json.RawMessage, string, PosEncoding, error) {
	return m.documentRequest(ctx, m.documentPath(path), method, documentRequestOptions{position: &offset})
}

type documentRequestOptions struct {
	position   *int
	formatting *FormattingOptions
	selection  *Range
	// references adds the reference context that excludes the declaration.
	references bool
	// whole adds the range of the whole document.
	whole bool
}

func (opts documentRequestOptions) params(uri, text string, enc PosEncoding) (map[string]any, error) {
	params := map[string]any{"textDocument": map[string]string{"uri": uri}}
	if opts.position != nil {
		params["position"] = OffsetToPosition(text, *opts.position, enc)
	}
	if opts.formatting != nil {
		params["options"] = *opts.formatting
	}
	if opts.references {
		params["context"] = map[string]bool{"includeDeclaration": false}
	}
	if opts.whole {
		params["range"] = protocolRange{End: OffsetToPosition(text, len(text), enc)}
	}
	if opts.selection != nil {
		wire, err := formattingRange(text, *opts.selection, enc)
		if err != nil {
			return nil, err
		}
		params["range"] = wire
	}
	return params, nil
}

func (s *serverSession) supportsDocumentRequest(method string) bool {
	switch method {
	case documentSymbolMethod:
		return s.documentSymbols
	case documentFormattingMethod:
		return s.documentFormatting
	case rangeFormattingMethod:
		return s.rangeFormatting
	case referencesMethod:
		return s.references
	case implementationMethod:
		return s.implementation
	case semanticTokensFullMethod:
		return s.semantic.full
	case semanticTokensRangeMethod:
		return s.semantic.ranged
	default:
		return true
	}
}

// documentRequest takes a normalized path and builds params against the request's snapshot.
func (m *Manager) documentRequest(ctx context.Context, path, method string, opts documentRequestOptions) (json.RawMessage, string, PosEncoding, error) {
	m.mu.Lock()
	doc := m.docs[path]
	if doc != nil && doc.server == nil {
		m.mu.Unlock()
		return nil, "", "", fmt.Errorf("lsp: no server for document language %q", doc.lang)
	}
	for doc != nil && m.docs[path] == doc && doc.server.status.State == Starting {
		changed := doc.server.changed
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, "", "", ctx.Err()
		case <-changed:
		}
		m.mu.Lock()
	}
	if doc == nil || m.docs[path] != doc {
		m.mu.Unlock()
		return nil, "", "", fmt.Errorf("lsp: document %q is not open", path)
	}
	session := doc.server.session
	if session == nil {
		m.mu.Unlock()
		return nil, "", "", errors.New("lsp: server is not ready")
	}
	if !session.supportsDocumentRequest(method) {
		m.mu.Unlock()
		return nil, "", "", ErrUnsupported
	}
	text, enc := doc.text, session.enc
	params, err := opts.params(session.fileURI(path), text, enc)
	if err != nil {
		m.mu.Unlock()
		return nil, "", "", err
	}
	// Queue under the same lock as didChange so this snapshot matches the
	// document the server sees.
	await, err := session.rpc.beginCall(ctx, method, params)
	m.mu.Unlock()
	if err != nil {
		return nil, text, enc, err
	}
	var result json.RawMessage
	err = await(&result)
	return result, text, enc, err
}

func (m *Manager) targetText(path string) (string, error) {
	return m.targetTextContext(context.Background(), path)
}

// targetTextContext returns the text of path, a file a server edits. Local
// files outside the workspace are refused.
func (m *Manager) targetTextContext(ctx context.Context, path string) (string, error) {
	return m.readTargetText(ctx, path, false)
}

// locationText returns the text of path, a location a server reported. As
// the file is only read, it may lie outside the workspace, such as the
// sources of a dependency or of the standard library.
func (m *Manager) locationText(ctx context.Context, path string) (string, error) {
	return m.readTargetText(ctx, path, true)
}

func (m *Manager) readTargetText(ctx context.Context, path string, outside bool) (string, error) {
	path = m.documentPath(path)
	m.mu.Lock()
	doc := m.docs[path]
	if doc != nil {
		text := doc.text
		m.mu.Unlock()
		return text, nil
	}
	ws := m.workspaceFiles
	rt := m.runtime
	m.mu.Unlock()
	if ws != nil {
		doc, err := (documentfs.File{Path: path, Workspace: ws}).Load(documentfs.LoadOptions{Context: ctx, MaxSize: 20 << 20})
		if err == nil {
			if doc.Kind != documentfs.Text {
				return "", documentfs.ErrNotText
			}
			return doc.Text, nil
		}
		if !(rt.IsRemote() || outside) || !errors.Is(err, workspace.ErrOutsideWorkspace) {
			return "", err
		}
	}
	data, err := rt.ReadTargetFile(ctx, path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
