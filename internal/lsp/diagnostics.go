package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

const (
	diagnosticHistory        = 16
	diagnosticPullMethod     = "textDocument/diagnostic"
	maxDiagnosticPullRetries = 3
	lspErrRequestCancelled   = -32800
	lspErrContentModified    = -32801
	lspErrServerCancelled    = -32802
)

var (
	diagnosticPullDebounce = 250 * time.Millisecond
	diagnosticRetryBackoff = [...]time.Duration{50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond}
)

type cachedDiagnostic struct {
	wireRange protocolRange
	raw       json.RawMessage
}

type parsedDiagnostic struct {
	wire   wireDiagnostic
	code   string
	cached cachedDiagnostic
}

func (doc *document) remember() {
	// ponytail: retain the last 16 prior versions per open document. A
	// version older than this window is dropped rather than mispositioned.
	if len(doc.history) == diagnosticHistory {
		copy(doc.history, doc.history[1:])
		doc.history = doc.history[:diagnosticHistory-1]
	}
	doc.history = append(doc.history, doc.versionedText)
}

func (doc *document) snapshot(version *int) (versionedText, bool) {
	if version == nil || *version == doc.version {
		return doc.versionedText, true
	}
	for _, entry := range doc.history {
		if entry.version == *version {
			return entry, true
		}
	}
	return versionedText{}, false
}

func (doc *document) stopDiagnosticsLocked() {
	doc.diagGen++
	if doc.diagTimer != nil {
		doc.diagTimer.Stop()
		doc.diagTimer = nil
	}
	if doc.diagCancel != nil {
		doc.diagCancel()
		doc.diagCancel = nil
	}
}

func (doc *document) resetDiagnosticsLocked() {
	doc.stopDiagnosticsLocked()
	doc.diagResultID = ""
	doc.rawDiags = nil
	doc.rawDiagsVersion = 0
	doc.rawDiagsSession = nil
}

func (m *Manager) resetServerDiagnosticsLocked(s *server) {
	for _, doc := range m.docs {
		if doc.server == s {
			doc.resetDiagnosticsLocked()
		}
	}
}

// OnDiagnostics replaces the callback for future diagnostics. The version is
// the server's version when supplied, otherwise the local snapshot version.
// Versioned diagnostics outside the last 16 prior versions in the current
// server session are dropped because their ranges cannot be resolved safely.
// Callbacks execute serially and may call back into the manager.
func (m *Manager) OnDiagnostics(fn func(string, int, []Diagnostic)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.diagFn = fn
}

type publishedDiagnostics struct {
	URI         string            `json:"uri"`
	Version     *int              `json:"version"`
	Diagnostics []json.RawMessage `json:"diagnostics"`
}

type wireDiagnostic struct {
	Range    protocolRange   `json:"range"`
	Severity Severity        `json:"severity"`
	Message  string          `json:"message"`
	Source   string          `json:"source"`
	Code     json.RawMessage `json:"code"`
	Tags     []DiagnosticTag `json:"tags"`
}

type documentDiagnosticParams struct {
	TextDocument     map[string]string `json:"textDocument"`
	Identifier       string            `json:"identifier,omitempty"`
	PreviousResultID string            `json:"previousResultId,omitempty"`
}

type documentDiagnosticReport struct {
	Kind             string                               `json:"kind"`
	ResultID         string                               `json:"resultId"`
	Items            []json.RawMessage                    `json:"items"`
	RelatedDocuments map[string]relatedDocumentDiagReport `json:"relatedDocuments"`
}

type relatedDocumentDiagReport struct {
	Kind     string            `json:"kind"`
	ResultID string            `json:"resultId"`
	Items    []json.RawMessage `json:"items"`
}

type parsedRelatedReport struct {
	path     string
	kind     string
	resultID string
	items    []parsedDiagnostic
}

func parseWireDiagnostics(rawItems []json.RawMessage) ([]parsedDiagnostic, error) {
	if len(rawItems) == 0 {
		return nil, nil
	}
	parsed := make([]parsedDiagnostic, len(rawItems))
	for i, item := range rawItems {
		trimmed := bytes.TrimSpace(item)
		var d wireDiagnostic
		if err := json.Unmarshal(trimmed, &d); err != nil {
			return nil, fmt.Errorf("lsp: decode diagnostic %d: %w", i, err)
		}
		parsed[i] = parsedDiagnostic{
			wire: d,
			code: diagnosticCode(d.Code),
			cached: cachedDiagnostic{
				wireRange: d.Range,
				raw:       slices.Clone(trimmed),
			},
		}
	}
	return parsed, nil
}

func (m *Manager) notification(s *server, session *serverSession, method string, params json.RawMessage) {
	switch method {
	case "textDocument/publishDiagnostics":
		m.publishDiagnostics(s, session, params)
	case "$/progress":
		m.workDoneProgress(s, session, params)
	case "window/showMessage", "window/showMessageRequest", "window/logMessage":
		m.messageNotification(s, session, method, params)
	case "language/status":
		m.languageStatus(s, session, params)
	}
}

func (m *Manager) publishDiagnostics(s *server, session *serverSession, params json.RawMessage) {
	var notice publishedDiagnostics
	if err := json.Unmarshal(params, &notice); err != nil {
		m.report(fmt.Errorf("lsp: decode diagnostics: %w", err))
		return
	}
	path, err := session.uriPath(notice.URI)
	if err != nil {
		m.report(err)
		return
	}
	items, err := parseWireDiagnostics(notice.Diagnostics)
	if err != nil {
		m.report(err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	doc := m.documentLocked(path)
	if m.closing || s.session != session || doc == nil || doc.server != s {
		return
	}
	snapshot, ok := doc.snapshot(notice.Version)
	if !ok {
		return
	}
	m.applyDocumentDiagnosticsLocked(doc, session, snapshot, items)
}

func (m *Manager) applyDocumentDiagnosticsLocked(doc *document, session *serverSession, snapshot versionedText, items []parsedDiagnostic) {
	if doc.rawDiagsSession != session || snapshot.version >= doc.rawDiagsVersion {
		if len(items) == 0 {
			doc.rawDiags = nil
		} else {
			cached := make([]cachedDiagnostic, len(items))
			for i, item := range items {
				cached[i] = item.cached
			}
			doc.rawDiags = cached
		}
		doc.rawDiagsVersion = snapshot.version
		doc.rawDiagsSession = session
	}
	fn := m.diagFn
	if fn == nil {
		return
	}
	docPath, enc := doc.path, session.enc
	m.enqueueEvent(func() {
		result := make([]Diagnostic, len(items))
		for i, item := range items {
			var tags []DiagnosticTag
			if len(item.wire.Tags) > 0 {
				tags = slices.Clone(item.wire.Tags)
			}
			result[i] = Diagnostic{
				Range:    item.wire.Range.offsets(snapshot.text, enc),
				Severity: item.wire.Severity,
				Message:  item.wire.Message,
				Source:   item.wire.Source,
				Code:     item.code,
				Tags:     tags,
			}
		}
		fn(docPath, snapshot.version, result)
	})
}

func (m *Manager) refreshDiagnostics(s *server, session *serverSession) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing || s.session != session || !session.diagnosticProvider {
		return
	}
	m.pullServerDiagnosticsLocked(s, session)
}

func (m *Manager) pullServerDiagnosticsLocked(s *server, session *serverSession) {
	paths := make([]string, 0)
	for path, doc := range m.docs {
		if doc.server == s {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	for _, path := range paths {
		m.pullDocumentLocked(m.docs[path], s, session)
	}
}

func (m *Manager) scheduleSiblingPullsLocked(s *server, session *serverSession, exclude *document) {
	paths := make([]string, 0)
	for path, doc := range m.docs {
		if doc.server == s && doc != exclude {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	for _, path := range paths {
		m.scheduleDocumentPullLocked(m.docs[path], s, session, diagnosticPullDebounce)
	}
}

func (m *Manager) pullDocumentLocked(doc *document, s *server, session *serverSession) {
	if m.closing || s.session != session || !session.diagnosticProvider {
		return
	}
	doc.stopDiagnosticsLocked()
	m.startPullLocked(doc, s, session, doc.diagGen, 0)
}

func (m *Manager) scheduleDocumentPullLocked(doc *document, s *server, session *serverSession, delay time.Duration) {
	if m.closing || s.session != session || !session.diagnosticProvider {
		return
	}
	doc.stopDiagnosticsLocked()
	gen := doc.diagGen
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closing || m.docs[doc.path] != doc || doc.diagGen != gen || doc.diagTimer != timer || doc.server != s || s.session != session || !session.diagnosticProvider {
			return
		}
		doc.diagTimer = nil
		m.startPullLocked(doc, s, session, gen, 0)
	})
	doc.diagTimer = timer
}

func (m *Manager) startPullLocked(doc *document, s *server, session *serverSession, gen uint64, attempt int) {
	if m.closing || m.docs[doc.path] != doc || doc.diagGen != gen || doc.server != s || s.session != session || !session.diagnosticProvider {
		return
	}
	snapshot := doc.versionedText
	params := documentDiagnosticParams{
		TextDocument:     map[string]string{"uri": session.fileURI(doc.path)},
		Identifier:       session.diagnosticIdentifier,
		PreviousResultID: doc.diagResultID,
	}
	parent := context.Background()
	if s.run != nil && s.run.ctx != nil {
		parent = s.run.ctx
	}
	pullCtx, cancel := context.WithCancel(parent)
	// Queue under Manager.mu so the pull matches the document snapshot the
	// server sees after preceding didOpen/didChange/didSave notifications.
	await, err := session.rpc.beginCall(pullCtx, diagnosticPullMethod, params)
	if err != nil {
		cancel()
		return
	}
	doc.diagCancel = cancel
	m.workers.Go(func() {
		defer cancel()
		m.finishPull(pullCtx, s, session, doc, gen, snapshot, attempt, await)
	})
}

func (m *Manager) finishPull(
	ctx context.Context,
	s *server,
	session *serverSession,
	doc *document,
	gen uint64,
	snapshot versionedText,
	attempt int,
	await func(any) error,
) {
	var raw json.RawMessage
	err := await(&raw)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		m.handlePullError(s, session, doc, gen, attempt, err)
		return
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		m.clearDiagCancel(doc, gen)
		return
	}
	var report documentDiagnosticReport
	if err := json.Unmarshal(raw, &report); err != nil {
		if m.clearDiagCancelIfCurrent(s, session, doc, gen) {
			m.report(fmt.Errorf("lsp: decode %s: %w", diagnosticPullMethod, err))
		}
		return
	}
	var mainParsed []parsedDiagnostic
	if report.Kind == "full" {
		mainParsed, err = parseWireDiagnostics(report.Items)
		if err != nil {
			if m.clearDiagCancelIfCurrent(s, session, doc, gen) {
				m.report(err)
			}
			return
		}
	}
	var related []parsedRelatedReport
	if len(report.RelatedDocuments) > 0 {
		uris := make([]string, 0, len(report.RelatedDocuments))
		for uri := range report.RelatedDocuments {
			uris = append(uris, uri)
		}
		slices.Sort(uris)
		for _, uri := range uris {
			relReport := report.RelatedDocuments[uri]
			relPath, pathErr := session.uriPath(uri)
			if pathErr != nil {
				m.report(pathErr)
				continue
			}
			entry := parsedRelatedReport{
				path:     relPath,
				kind:     relReport.Kind,
				resultID: relReport.ResultID,
			}
			if relReport.Kind == "full" {
				parsed, parseErr := parseWireDiagnostics(relReport.Items)
				if parseErr != nil {
					m.report(parseErr)
					continue
				}
				entry.items = parsed
			}
			related = append(related, entry)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing || m.docs[doc.path] != doc || doc.diagGen != gen || doc.server != s || s.session != session {
		return
	}
	doc.diagCancel = nil
	switch report.Kind {
	case "full":
		doc.diagResultID = report.ResultID
		m.applyDocumentDiagnosticsLocked(doc, session, snapshot, mainParsed)
	case "unchanged":
		if report.ResultID != "" {
			doc.diagResultID = report.ResultID
		}
	default:
		m.enqueueEvent(func() {
			m.report(fmt.Errorf("lsp: unsupported diagnostic report kind %q", report.Kind))
		})
	}
	for _, rel := range related {
		relDoc := m.documentLocked(rel.path)
		if relDoc == nil || relDoc.server != s {
			continue
		}
		switch rel.kind {
		case "full":
			relDoc.diagResultID = rel.resultID
			m.applyDocumentDiagnosticsLocked(relDoc, session, relDoc.versionedText, rel.items)
		case "unchanged":
			if rel.resultID != "" {
				relDoc.diagResultID = rel.resultID
			}
		}
	}
}

func (m *Manager) handlePullError(s *server, session *serverSession, doc *document, gen uint64, attempt int, err error) {
	var rpcErr *rpcError
	if errors.As(err, &rpcErr) {
		switch rpcErr.Code {
		case lspErrRequestCancelled, lspErrContentModified:
			m.clearDiagCancel(doc, gen)
			return
		case lspErrServerCancelled:
			var data struct {
				RetriggerRequest bool `json:"retriggerRequest"`
			}
			if len(rpcErr.Data) > 0 && json.Unmarshal(rpcErr.Data, &data) == nil && data.RetriggerRequest {
				if attempt < maxDiagnosticPullRetries {
					delay := diagnosticRetryBackoff[min(attempt, len(diagnosticRetryBackoff)-1)]
					m.mu.Lock()
					if !m.closing && m.docs[doc.path] == doc && doc.diagGen == gen && doc.server == s && s.session == session && session.diagnosticProvider {
						doc.diagCancel = nil
						var timer *time.Timer
						timer = time.AfterFunc(delay, func() {
							m.mu.Lock()
							defer m.mu.Unlock()
							if m.closing || m.docs[doc.path] != doc || doc.diagGen != gen || doc.diagTimer != timer || doc.server != s || s.session != session || !session.diagnosticProvider {
								return
							}
							doc.diagTimer = nil
							m.startPullLocked(doc, s, session, gen, attempt+1)
						})
						doc.diagTimer = timer
					}
					m.mu.Unlock()
					return
				}
			} else {
				m.clearDiagCancel(doc, gen)
				return
			}
		}
	}
	if m.clearDiagCancelIfCurrent(s, session, doc, gen) {
		m.report(fmt.Errorf("lsp: %s: %w", diagnosticPullMethod, err))
	}
}

func (m *Manager) clearDiagCancel(doc *document, gen uint64) {
	m.mu.Lock()
	if doc.diagGen == gen {
		doc.diagCancel = nil
	}
	m.mu.Unlock()
}

func (m *Manager) clearDiagCancelIfCurrent(s *server, session *serverSession, doc *document, gen uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing || m.docs[doc.path] != doc || doc.diagGen != gen || doc.server != s || s.session != session {
		return false
	}
	doc.diagCancel = nil
	return true
}

func diagnosticCode(raw json.RawMessage) string {
	var code string
	if json.Unmarshal(raw, &code) == nil {
		return code
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		return number.String()
	}
	return ""
}
