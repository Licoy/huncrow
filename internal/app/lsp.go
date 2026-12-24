package app

import (
	"bytes"
	"context"
	"encoding/json"
	stdpath "path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/vscodeimport"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

const lspShutdownTimeout = 3 * time.Second

// lspState owns the workspace's language server manager, document word index,
// multi-definition picker, and missing-server install dialog.
type lspState struct {
	mgr           *lsp.Manager
	specs         []lsp.ServerSpec
	gen           uint64
	statuses      []lsp.ServerStatus
	warnings      map[string]string
	words         *completion.Words
	wordIdx       *wordIndexer
	install       *lspInstallState
	installDialog *lspInstallDialog
	presetPicker  *lspPresetPickerState
	defPicker     defPicker
	def           defState
	defCancel     context.CancelFunc
	codeActions   codeActionState
	rename        *symbolRename

	settingsGen      uint64
	settingsLoaded   bool
	hasConfiguration bool
	restartServers   []string
	probed           map[string]lspProbedInfo
	observedFormat   map[string]lsp.FormatSupport
	// semanticRefresh counts, by language, the servers' requests to ask for
	// semantic tokens again.
	semanticRefresh map[string]uint64
}

type lspProbedInfo struct {
	command    []string
	formatting bool
}

// lspInstallDialog shows installation instructions for a missing language server.
type lspInstallDialog struct {
	status lsp.ServerStatus
	open   bool
}

// wordJob describes a pending background update or removal for a document's words.
type wordJob struct {
	remove bool
	text   string
}

// wordIndexer coalesces rapid document edits and updates completion.Words on a
// single background worker so older snapshots never overwrite newer ones.
type wordIndexer struct {
	words   *completion.Words
	mu      sync.Mutex
	pending map[string]wordJob
	closed  bool
	wake    chan struct{}
}

func newWordIndexer(words *completion.Words) *wordIndexer {
	wi := &wordIndexer{
		words:   words,
		pending: make(map[string]wordJob),
		wake:    make(chan struct{}, 1),
	}
	go wi.run()
	return wi
}

func (wi *wordIndexer) update(path, text string) {
	if wi == nil || path == "" {
		return
	}
	wi.mu.Lock()
	if !wi.closed {
		wi.pending[path] = wordJob{text: text}
	}
	wi.mu.Unlock()
	wi.signal()
}

func (wi *wordIndexer) remove(path string) {
	if wi == nil || path == "" {
		return
	}
	wi.mu.Lock()
	if !wi.closed {
		wi.pending[path] = wordJob{remove: true}
	}
	wi.mu.Unlock()
	wi.signal()
}

func (wi *wordIndexer) stop() {
	if wi == nil {
		return
	}
	wi.mu.Lock()
	if wi.closed {
		wi.mu.Unlock()
		return
	}
	wi.closed = true
	clear(wi.pending)
	wi.mu.Unlock()
	wi.signal()
}

func (wi *wordIndexer) signal() {
	select {
	case wi.wake <- struct{}{}:
	default:
	}
}

func (wi *wordIndexer) run() {
	for range wi.wake {
		wi.mu.Lock()
		closed := wi.closed
		jobs := wi.pending
		wi.pending = make(map[string]wordJob)
		wi.mu.Unlock()
		if closed {
			return
		}
		for path, job := range jobs {
			if job.remove {
				wi.words.Remove(path)
			} else {
				wi.words.Update(path, job.text)
			}
		}
	}
}

// lspLogWriter forwards line-delimited server stderr and protocol errors to
// the Output panel's LSP channel on the UI thread.
type lspLogWriter struct {
	w   *Workbench
	gen uint64
	mu  sync.Mutex
	buf bytes.Buffer
}

func newLSPLogWriter(w *Workbench, gen uint64) *lspLogWriter {
	return &lspLogWriter{w: w, gen: gen}
}

func (l *lspLogWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	_, _ = l.buf.Write(p)
	var lines []string
	for {
		data := l.buf.Bytes()
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimSpace(strings.TrimSuffix(string(data[:i]), "\r"))
		l.buf.Next(i + 1)
		if line != "" {
			lines = append(lines, line)
		}
	}
	l.mu.Unlock()

	if len(lines) > 0 {
		l.w.update(func() {
			if l.gen != l.w.lsp.gen {
				return
			}
			for _, line := range lines {
				l.w.logf(outputLSP, true, line)
			}
		})
	}
	return len(p), nil
}

func (w *Workbench) lspLanguageForPath(path string) string {
	specs := w.lsp.specs
	if w.lsp.mgr == nil {
		specs = w.lspSpecs()
	}
	return lsp.LanguageFor(specs, path)
}

// lspVersion converts a 0-based editor buffer version into a positive LSP
// document version.
func lspVersion(bufVer uint64) int {
	return int(bufVer) + 1
}

// computeLSPEdit returns the minimal UTF-8 rune-safe replacement turning old
// into new, or ok=false when they are identical.
func computeLSPEdit(old, new string) ([]lsp.Edit, bool) {
	if old == new {
		return nil, false
	}
	start := 0
	for start < len(old) && start < len(new) && old[start] == new[start] {
		start++
	}
	for start > 0 && ((start < len(old) && !utf8.RuneStart(old[start])) || (start < len(new) && !utf8.RuneStart(new[start]))) {
		start--
	}
	maxEnd := min(len(old)-start, len(new)-start)
	end := 0
	for end < maxEnd && old[len(old)-1-end] == new[len(new)-1-end] {
		end++
	}
	for end > 0 && (!utf8.RuneStart(old[len(old)-end]) || !utf8.RuneStart(new[len(new)-end])) {
		end--
	}
	return []lsp.Edit{{
		Range: lsp.Range{Start: start, End: len(old) - end},
		Text:  new[start : len(new)-end],
	}}, true
}

// shortLSPVersion extracts a concise display version from a server's
// ServerInfo.Version string, including gopls's JSON build metadata.
func shortLSPVersion(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "{") {
		var meta struct {
			Main struct {
				Version string `json:"Version"`
			} `json:"Main"`
			Version string `json:"version"`
		}
		if json.Unmarshal([]byte(s), &meta) == nil {
			if v := strings.TrimSpace(meta.Main.Version); v != "" {
				return v
			}
			if v := strings.TrimSpace(meta.Version); v != "" {
				return v
			}
		}
	}
	if line, _, ok := strings.Cut(s, "\n"); ok {
		s = strings.TrimSpace(line)
	}
	if utf8.RuneCountInString(s) > 24 {
		runes := []rune(s)
		return string(runes[:23]) + "…"
	}
	return s
}

// completionLanguageForPath uses the LSP language when available and otherwise
// recognizes additional built-in keyword and snippet languages.
func completionLanguageForPath(path, lang string) string {
	if lang != "" {
		return lang
	}
	base := stdpath.Base(strings.ReplaceAll(path, `\`, "/"))
	switch strings.ToLower(stdpath.Ext(base)) {
	case ".json", ".jsonc":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	case ".md", ".markdown":
		return "markdown"
	case ".html", ".htm":
		return "html"
	case ".css":
		return "css"
	case ".sh", ".bash", ".zsh":
		return "shell"
	default:
		return ""
	}
}

// lspEligible reports whether t is a loaded text tab suitable for LSP and
// document word indexing (skipping binary, image, and huge/long-line files).
func lspEligible(t *docTab) bool {
	return t != nil &&
		t.kind == kindText &&
		t.st != nil &&
		t.path != "" &&
		t.info != infoLarge &&
		t.info != infoLongLine &&
		t.info != infoNoHighlight
}

// lspAccess reports whether a document of access opens to its language
// server: a workspace file, or a library file that navigation reached.
func lspAccess(access documentAccess) bool {
	return access == workspaceDocument || access == libraryDocument
}

// startLSP creates a fresh lsp.Manager for the open workspace once the login
// shell environment is ready and lsp.enabled is true, then opens any already
// loaded text tabs.
func (w *Workbench) startLSP() {
	w.stopLSP()
	if w.ws == nil || w.trust.ctx == nil || !w.gitReady || !w.set.LSPEnabled {
		return
	}
	specs := w.lspSpecs()
	var mgr *lsp.Manager
	if w.ws.IsRemote() {
		sess := w.remote.session
		wsHandleID := w.remoteWorkspaceHandleID()
		if sess == nil || wsHandleID == "" {
			return
		}
		mgr = lsp.NewManagerWithRuntime(w.ws.Root(), w.lspEnvironment(), specs, sess.LSPRuntime(wsHandleID))
	} else {
		mgr = lsp.NewManager(w.ws.Root(), w.lspEnvironment(), specs)
		mgr.SetProxy(w.opts.Proxy)
	}
	mgr.SetStartGuard(w.trustGuard())
	mgr.SetWorkspaceFiles(w.ws)
	if !w.ws.IsRemote() && len(w.ws.Folders()) > 1 {
		wsFolders := w.ws.Folders()
		lspFolders := make([]lsp.WorkspaceFolder, len(wsFolders))
		for i, f := range wsFolders {
			lspFolders[i] = lsp.WorkspaceFolder{Path: f.Root, Name: f.Name}
		}
		mgr.SetWorkspaceFolders(lspFolders)
	}
	w.lsp.gen++
	gen := w.lsp.gen
	w.lsp.mgr = mgr
	w.lsp.specs = specs
	w.lsp.statuses = mgr.Status()

	mgr.SetLog(newLSPLogWriter(w, gen))
	mgr.OnStatus(func(statuses []lsp.ServerStatus) {
		w.update(func() {
			if gen != w.lsp.gen {
				return
			}
			w.onLSPStatus(statuses)
		})
	})
	mgr.OnDiagnostics(func(path string, version int, diags []lsp.Diagnostic) {
		w.update(func() {
			if gen != w.lsp.gen {
				return
			}
			w.onDiagnostics(path, version, diags)
		})
	})
	mgr.OnSemanticTokensRefresh(func(languages []string) {
		w.update(func() {
			if gen == w.lsp.gen {
				w.refreshSemanticTokens(languages)
			}
		})
	})
	mgr.OnMessage(func(msg lsp.ServerMessage) {
		w.update(func() {
			if gen != w.lsp.gen {
				return
			}
			w.onLSPMessage(msg)
		})
	})
	mgr.OnApplyEdit(func(label string, edit lsp.WorkspaceEdit) (bool, string) {
		return w.handleLSPApplyEdit(gen, label, edit)
	})

	w.loadLSPWorkspaceSettings()
}

func (w *Workbench) lspEnvironment() []string {
	if w.isRemote() {
		return slices.Clone(w.gitEnv.env)
	}
	if s := w.lsp.install; s != nil && s.epoch != nil {
		return s.epoch.env
	}
	if len(w.gitEnv.env) != 0 {
		return w.gitEnv.env
	}
	return w.processEnv()
}

// stopLSP tears down the active lsp.Manager in the background, cancels pending
// LSP requests, and clears diagnostics across open tabs.
func (w *Workbench) stopLSP() {
	w.lsp.gen++
	w.cancelDefinition()
	w.lsp.defPicker.open = false
	w.cancelAllCodeActions()
	w.cancelSymbolRename()
	w.lsp.installDialog = nil
	w.lsp.specs = nil
	w.lsp.statuses = nil
	w.lsp.warnings = nil
	w.lsp.settingsLoaded, w.lsp.hasConfiguration = false, false
	w.lsp.restartServers = nil
	w.lsp.observedFormat = nil

	for _, t := range w.tabs {
		w.cancelTabRequests(t)
		t.lspOpen = false
		t.lspLang = ""
		t.lspText = ""
		t.diagVer = 0
		if t.st != nil {
			t.st.SetDiagnostics(t.st.Buffer.Version(), nil)
			w.clearBufferUnnecessary(t.st.Buffer)
			t.syncGitEditorInlays()
			t.st.LineBackgrounds = nil
		}
	}
	for buf := range w.unnecessary {
		w.clearBufferUnnecessary(buf)
	}
	for buf := range w.semantic {
		w.clearSemanticTokens(buf)
	}
	w.clearAllProblems()
	w.invalidateLSPStructure()

	if mgr := w.lsp.mgr; mgr != nil {
		w.lsp.mgr = nil
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), lspShutdownTimeout)
			defer cancel()
			_ = mgr.Shutdown(ctx)
		}()
	}
}

// restartLSPServer reloads workspace settings before restarting the named server.
func (w *Workbench) restartLSPServer(name string) {
	if w.lsp.mgr == nil || !w.lsp.settingsLoaded || name == "" {
		return
	}
	w.clearLSPWarning(name)
	w.logf(outputLSP, false, locales.OutputLSPRestarting(name))
	if !slices.Contains(w.lsp.restartServers, name) {
		w.lsp.restartServers = append(w.lsp.restartServers, name)
	}
	w.loadLSPWorkspaceSettings()
}

type lspWorkspaceSettings struct {
	lspGen, readGen uint64
	root            string
	configuration   json.RawMessage
	err             error
}

func (w *Workbench) loadLSPWorkspaceSettings() {
	w.lsp.settingsGen++
	result := lspWorkspaceSettings{lspGen: w.lsp.gen, readGen: w.lsp.settingsGen, root: w.ws.Root()}
	ws, ctx, check, targetOS := w.ws, w.trust.ctx, w.trustGuard(), w.remoteOS()
	configuredPython := strings.TrimSpace(w.python.configured)
	homeDir := w.pythonEnvHomeDir()
	baseEnv := slices.Clone(w.lspEnvironment())
	go func() {
		if ctx.Err() != nil {
			return
		}
		result.configuration, result.err = readLSPWorkspaceConfigurationWithPython(ctx, ws, result.root, targetOS, configuredPython, homeDir, baseEnv)
		if result.err == nil {
			result.err = check()
		}
		w.updateLive(func() {
			if ctx.Err() == nil {
				w.applyLSPWorkspaceSettings(result)
			}
		})
	}()
}

func readLSPWorkspaceConfiguration(root, goos string) (json.RawMessage, error) {
	return readLSPWorkspaceConfigurationFrom(context.Background(), nil, root, goos)
}

func readLSPWorkspaceConfigurationFrom(ctx context.Context, ws *workspace.Workspace, root, targetOS string) (json.RawMessage, error) {
	var imported vscodeimport.Workspace
	var err error
	if ws != nil && ws.IsRemote() {
		imported, err = vscodeimport.ReadWorkspaceFrom(ctx, ws, targetOS)
	} else {
		imported, err = vscodeimport.ReadWorkspace(root, targetOS)
	}
	if err != nil || imported.PythonInterpreter == "" {
		return nil, err
	}
	return json.Marshal(map[string]map[string]string{"python": {
		"pythonPath":             imported.PythonInterpreter,
		"defaultInterpreterPath": imported.PythonInterpreter,
	}})
}

func (w *Workbench) applyLSPWorkspaceSettings(result lspWorkspaceSettings) {
	if result.lspGen != w.lsp.gen || result.readGen != w.lsp.settingsGen {
		return
	}
	mgr := w.lsp.mgr
	if result.err != nil {
		w.logWorkspaceSettingsReadError(result.root, result.err)
	} else if result.configuration != nil || w.lsp.hasConfiguration {
		if err := mgr.SetConfiguration(result.configuration); err != nil {
			w.logf(outputLSP, true, err.Error())
		} else {
			w.lsp.hasConfiguration = result.configuration != nil
		}
	}
	if !w.lsp.settingsLoaded {
		w.lsp.settingsLoaded = true
		for _, t := range w.tabs {
			w.lspOpenTab(t)
		}
	}
	for _, name := range w.lsp.restartServers {
		if err := mgr.Restart(name); err != nil {
			w.logf(outputLSP, true, err.Error())
		}
	}
	w.lsp.restartServers = nil
}

// onLSPStatus updates cached server statuses and logs lifecycle transitions to
// the LSP output channel.
func (w *Workbench) onLSPStatus(next []lsp.ServerStatus) {
	prevByName := make(map[string]lsp.ServerStatus, len(w.lsp.statuses))
	for _, st := range w.lsp.statuses {
		prevByName[st.Name] = st
	}
	w.lsp.statuses = next

	for _, st := range next {
		prev, existed := prevByName[st.Name]
		if st.State != lsp.Ready || (existed && prev.Restarts != st.Restarts) {
			delete(w.lsp.observedFormat, st.Name)
		}
		if existed && prev.State == st.State && prev.Restarts == st.Restarts && prev.Version == st.Version && prev.Err == st.Err {
			continue
		}
		if existed && prev.State == lsp.Ready && (st.State != lsp.Ready || prev.Restarts != st.Restarts) {
			w.clearServerDiagnostics(st.Name)
		}
		switch st.State {
		case lsp.Starting:
			w.clearLSPWarning(st.Name)
			if st.Restarts > 0 {
				w.logf(outputLSP, false, locales.OutputLSPRestarting(st.Name))
			} else {
				w.logf(outputLSP, false, locales.OutputLSPStarting(st.Name))
			}
		case lsp.Stopped:
			w.clearLSPWarning(st.Name)
		case lsp.Ready:
			if !existed || prev.State != lsp.Ready || prev.Restarts != st.Restarts {
				w.invalidateLSPStructureForLanguages(st.Languages)
			}
			if v := shortLSPVersion(st.Version); v != "" {
				w.logf(outputLSP, false, locales.OutputLSPReadyVersion(st.Name, v))
			} else {
				w.logf(outputLSP, false, locales.OutputLSPReady(st.Name))
			}
		case lsp.Crashed:
			if st.Restarts == 0 {
				w.logf(outputLSP, true, locales.OutputLSPStartFailed(st.Name, st.Err))
			} else {
				w.logf(outputLSP, true, locales.OutputLSPCrashed(st.Name, st.Err))
			}
		case lsp.Missing:
			w.logf(outputLSP, false, locales.OutputLSPMissing(st.Name, st.Err))
		}
	}
}

// lspOpenTab registers t with the word index and, when applicable, the active
// language server manager.
func (w *Workbench) lspOpenTab(t *docTab) {
	if !lspEligible(t) {
		return
	}
	snap := t.st.Buffer.Snapshot()
	text := snap.String()
	ver := snap.Version()
	if !t.wordsReady || t.wordsVer != ver {
		t.wordsReady, t.wordsVer = true, ver
		w.lsp.wordIdx.update(t.path, text)
	}
	if w.lsp.mgr == nil || !w.lsp.settingsLoaded || t.lspOpen || !lspAccess(t.access) {
		return
	}
	lang := w.lspLanguageForPath(t.path)
	if lang == "" {
		return
	}
	t.lspOpen = true
	t.lspLang = lang
	t.lspVer = ver
	t.lspText = text
	t.diagVer = 0
	w.lsp.mgr.Open(t.path, lang, lspVersion(ver), text)
}

// lspCloseTab closes t in the language server manager, clears its diagnostics,
// cancels in-flight requests, and removes its words from the word index.
func (w *Workbench) lspCloseTab(t *docTab) {
	if t == nil {
		return
	}
	w.cancelTabRequests(t)
	if t.st != nil {
		w.clearBufferUnnecessary(t.st.Buffer)
		w.clearSemanticTokens(t.st.Buffer)
	}
	if t.path != "" {
		w.lsp.wordIdx.remove(t.path)
		w.clearFileProblems(t.path)
		if t.lspOpen && w.lsp.mgr != nil {
			w.lsp.mgr.Close(t.path)
		}
	}
	t.lspOpen = false
	t.lspLang = ""
	t.lspText = ""
	t.diagVer = 0
	t.wordsReady = false
}

// lspSaveTab notifies the language server manager that t was saved.
func (w *Workbench) lspSaveTab(t *docTab, text string) {
	if t == nil || !t.lspOpen || w.lsp.mgr == nil {
		return
	}
	w.syncTabDocument(t)
	w.lsp.mgr.Save(t.path, text)
}

// syncTabDocument pushes any buffer edits since the last sync to both the word
// indexer and lsp.Manager.
func (w *Workbench) syncTabDocument(t *docTab) {
	if !lspEligible(t) {
		return
	}
	ver := t.st.Buffer.Version()
	if t.wordsReady && t.wordsVer == ver && (!t.lspOpen || t.lspVer == ver) {
		return
	}
	snap := t.st.Buffer.Snapshot()
	text := snap.String()
	ver = snap.Version()
	if !t.wordsReady || t.wordsVer != ver {
		t.wordsReady, t.wordsVer = true, ver
		w.lsp.wordIdx.update(t.path, text)
	}
	if w.lsp.mgr != nil && t.lspOpen && t.lspVer != ver {
		edits, changed := computeLSPEdit(t.lspText, text)
		t.lspVer = ver
		t.lspText = text
		if changed {
			w.lsp.mgr.Change(t.path, lspVersion(ver), edits, text)
		}
	}
}

// syncOpenDocuments keeps open text tabs synchronized with lsp.Manager and
// completion.Words.
func (w *Workbench) syncOpenDocuments() {
	for _, t := range w.tabs {
		if lspEligible(t) {
			w.syncTabDocument(t)
		}
	}
}

// cancelTabRequests cancels any pending completion or hover requests for t.
func (w *Workbench) cancelTabRequests(t *docTab) {
	if t == nil {
		return
	}
	t.comp.gen++
	if t.comp.cancel != nil {
		t.comp.cancel()
		t.comp.cancel = nil
	}
	t.hover.gen++
	if t.hover.cancel != nil {
		t.hover.cancel()
		t.hover.cancel = nil
	}
}

// selectLSPStatusForLang returns the server status serving lang, if any.
func selectLSPStatusForLang(statuses []lsp.ServerStatus, lang string) (lsp.ServerStatus, bool) {
	if lang == "" {
		return lsp.ServerStatus{}, false
	}
	for _, st := range statuses {
		if slices.Contains(st.Languages, lang) {
			return st, true
		}
	}
	return lsp.ServerStatus{}, false
}

// activeLSPStatus returns the status of the language server serving the active
// text tab, if LSP is enabled and the server has been started or checked.
func (w *Workbench) activeLSPStatus() (lsp.ServerStatus, bool) {
	if w.ws == nil || !w.set.LSPEnabled || w.lsp.mgr == nil {
		return lsp.ServerStatus{}, false
	}
	t := w.activeTab()
	if !lspEligible(t) {
		return lsp.ServerStatus{}, false
	}
	st, ok := selectLSPStatusForLang(w.lsp.statuses, w.lspLanguageForPath(t.path))
	if !ok || st.State == lsp.Stopped {
		return lsp.ServerStatus{}, false
	}
	return st, true
}

// openLSPOutput opens the bottom panel's Output section on the LSP channel.
func (w *Workbench) openLSPOutput() {
	w.bottomOpen = true
	w.section = sectionOutput
	w.output.channel = outputLSP
	w.output.tail = true
	w.clearAllLSPWarnings()
}

// attachEditorLSP wires completion, hover, definition, and custom overlay
// renderers onto t's editor state.
func (w *Workbench) attachEditorLSP(t *docTab) {
	if t == nil || t.st == nil {
		return
	}
	st := t.st
	st.OnCompletion = func(req editor.CompletionRequest) { w.requestCompletion(t, req) }
	st.OnHover = func(req editor.HoverRequest) { w.requestHover(t, req) }
	st.OnDefinition = func(off int) { w.goToDefinition(t, off) }
	st.RenderCompletions = func(c *ui.Context, panel ui.Element, m *editor.CompletionMenu) {
		w.renderCompletions(t, c, panel, m)
	}
	st.RenderHover = func(c *ui.Context, panel ui.Element, h *editor.HoverCard) {
		w.renderHover(t, c, panel, h)
	}
}

// openLSPInstallDialog opens the install instructions dialog for a missing
// language server. Remote SSH workspaces suppress the local lspinstall modal
// in favor of the remote install menu.
func (w *Workbench) openLSPInstallDialog(st lsp.ServerStatus) {
	if w.isRemote() {
		return
	}
	w.ensureLSPInstallDetails()
	w.lsp.installDialog = &lspInstallDialog{status: st, open: true}
}

// remoteMissingLSPMenuEntries builds the status-bar menu for a language server
// missing on a remote SSH host, suppressing local lspinstall downloads and
// offering a one-click command to run the install hint in a remote terminal.
func (w *Workbench) remoteMissingLSPMenuEntries(st lsp.ServerStatus, services ui.Services) []menuEntry {
	entries := []menuEntry{
		{
			Icon:     icons.Info,
			Label:    locales.LspMissingInRemoteSSH(st.Name, w.remoteAuthority()),
			Disabled: true,
		},
	}
	if st.InstallHint != "" {
		hint := st.InstallHint
		entries = append(entries,
			menuEntry{Sep: true},
			menuEntry{
				Icon:  icons.Terminal,
				Label: locales.LspRemoteInstallInTerminal(st.Name),
				Do: func() {
					w.runInTerminal(w.termDir(), hint)
				},
			},
			menuEntry{
				Icon:  icons.Copy,
				Label: locales.ActionCopyCommand(),
				Do: func() {
					services.WriteClipboard(hint)
					w.toast(locales.LspCommandCopied())
				},
			},
		)
	}
	name := st.Name
	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{
			Icon:  icons.Refresh,
			Label: locales.ActionRestartLSP(),
			Do:    func() { w.restartLSPServer(name) },
		},
		menuEntry{
			Icon:  icons.Settings,
			Label: locales.LspConfigureCommand(),
			Do: func() {
				w.openLSPSettings()
				w.openLSPServerForm(name)
			},
		},
	)
	return entries
}

// lspInstallDialogView renders the missing language server installation dialog.
func (w *Workbench) lspInstallDialogView(c *ui.Context, p *theme.Palette) {
	dlg := w.lsp.installDialog
	if dlg == nil {
		return
	}
	st := dlg.status
	title := locales.LspMissingTitle(st.Name)
	ui.DialogBase(c.Key("lsp-missing-dialog"), &dlg.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		width := theme.DialogWidth
		if st.InstallHint != "" {
			width = theme.SetupDialogWidth
		}
		theme.ShadowDialog.On(panel, p).Width(width).MaxWidthPercent(theme.SetupDialogMaxWidthPercent).
			Padding(theme.Space20).Gap(theme.Space10).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(ui.RoleDialog).Label(title)
		panel.Children(func() {
			ui.Text(c, title).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).TextColor(p.Text)
			if st.InstallHint != "" {
				ui.Text(c, locales.LspMissingHint(st.Name)).FontSize(theme.FontUI).TextColor(p.Text2)
				ui.Box(c).Padding(theme.Space8, theme.Space10).Radius(theme.RadiusM).
					Background(p.Base).Border(theme.Hairline, p.Line).Selectable().Children(func() {
					ui.Text(c, st.InstallHint).Font(theme.CodeFont).FontSize(theme.FontSmall).TextColor(p.Text)
				})
			} else {
				ui.Text(c, locales.LspMissingNoHint(st.Name)).FontSize(theme.FontUI).TextColor(p.Text2)
			}
			w.lspInstallActions(c, p, st)
		})
	})
	if !dlg.open && w.lsp.installDialog == dlg {
		w.lsp.installDialog = nil
	}
}

func (w *Workbench) lspInstallActions(c *ui.Context, p *theme.Palette, st lsp.ServerStatus) {
	canInstall := w.lspInstallActionsForName(st.Name)&lspInstallRun != 0
	ui.Row(c).Wrap().Gap(theme.Space8).Margin(theme.Space8, 0, 0, 0).Children(func() {
		configKind := buttonPrimary
		if canInstall || st.InstallHint != "" {
			configKind = buttonNormal
		}
		if st.InstallHint != "" {
			copyKind := buttonNormal
			if !canInstall {
				copyKind = buttonPrimary
			}
			services := c.Services()
			copyButton := textButton(c.Key("lsp-install-copy"), p, locales.ActionCopyCommand(), copyKind).
				OnClick(func() {
					services.WriteClipboard(st.InstallHint)
					w.toast(locales.LspCommandCopied())
				})
			if !canInstall {
				copyButton.AutoFocus()
			}
			textButton(c.Key("lsp-install-term"), p, locales.GitRunInTerminal(), buttonNormal).
				OnClick(func() {
					w.lsp.installDialog = nil
					w.runInTerminal(w.termDir(), st.InstallHint)
				})
		}
		ui.Spacer(c)
		config := textButton(c.Key("lsp-install-configure"), p, locales.LspConfigureCommand(), configKind).
			OnClick(func() {
				w.lsp.installDialog = nil
				w.openLSPSettings()
				w.openLSPServerForm(st.Name)
			})
		if st.InstallHint == "" && !canInstall {
			config.AutoFocus()
		}
		textButton(c.Key("lsp-install-close"), p, locales.ActionClose(), buttonNormal).
			OnClick(func() { w.lsp.installDialog = nil })
		if canInstall {
			textButton(c.Key("lsp-install-run"), p, locales.LspInstallButton(), buttonPrimary).AutoFocus().
				OnClick(func() {
					w.lsp.installDialog = nil
					w.startLSPInstallAction(st.Name, lspInstallRun)
				})
		}
	})
}

// restartStuckLSPServer restarts the named server when it could not be found
// or failed to start: neither retries by itself, so a server installed or
// fixed since then would otherwise stay reported as missing.
func (w *Workbench) restartStuckLSPServer(name string) {
	i := slices.IndexFunc(w.lsp.statuses, func(st lsp.ServerStatus) bool { return st.Name == name })
	if i >= 0 && (w.lsp.statuses[i].State == lsp.Missing || w.lsp.statuses[i].State == lsp.Crashed) {
		w.restartLSPServer(name)
	}
}

// lspSpecMatches reports whether the running manager starts the named server
// with the command and environment of spec.
func (w *Workbench) lspSpecMatches(name string, spec lsp.ServerSpec) bool {
	i := slices.IndexFunc(w.lsp.specs, func(s lsp.ServerSpec) bool { return s.Name == name })
	return i >= 0 && slices.Equal(w.lsp.specs[i].Command, spec.Command) && slices.Equal(w.lsp.specs[i].Env, spec.Env)
}

func (w *Workbench) lspEffectiveSpecMatches(name string, spec lsp.ServerSpec) bool {
	specs := w.lspSpecs()
	i := slices.IndexFunc(specs, func(s lsp.ServerSpec) bool { return s.Name == name })
	return i >= 0 && slices.Equal(specs[i].Command, spec.Command) && slices.Equal(specs[i].Env, spec.Env)
}

func (w *Workbench) recordLSPProbe(name string, command []string, formatting bool) {
	if name == "" || len(command) == 0 {
		return
	}
	if w.lsp.probed == nil {
		w.lsp.probed = make(map[string]lspProbedInfo)
	}
	w.lsp.probed[name] = lspProbedInfo{
		command:    slices.Clone(command),
		formatting: formatting,
	}
}

func (w *Workbench) lspFormattingSupportFor(specs []lsp.ServerSpec) map[string]formatLSPSupport {
	langToServer := make(map[string]string)
	for _, spec := range specs {
		if spec.Disabled {
			continue
		}
		for _, lang := range spec.Languages {
			if lang != "" {
				if _, exists := langToServer[lang]; !exists {
					langToServer[lang] = spec.Name
				}
			}
		}
	}

	result := make(map[string]formatLSPSupport)
	if w.lsp.mgr != nil {
		for _, t := range w.tabs {
			if !t.lspOpen || t.path == "" {
				continue
			}
			serverName := langToServer[t.lspLang]
			if serverName == "" {
				continue
			}
			sup := w.lsp.mgr.FormatSupport(t.path)
			if sup.Server && sup.Ready {
				if w.lsp.observedFormat == nil {
					w.lsp.observedFormat = make(map[string]lsp.FormatSupport)
				}
				w.lsp.observedFormat[serverName] = sup
				if sup.Document {
					result[serverName] = formatLSPSupported
				} else {
					result[serverName] = formatLSPUnsupported
				}
			}
		}
		for _, st := range w.lsp.statuses {
			if st.State != lsp.Ready || result[st.Name] != formatLSPNone {
				continue
			}
			if sup, ok := w.lsp.observedFormat[st.Name]; ok && sup.Server && sup.Ready {
				if sup.Document {
					result[st.Name] = formatLSPSupported
				} else {
					result[st.Name] = formatLSPUnsupported
				}
			}
		}
	}

	for _, spec := range specs {
		if spec.Disabled || result[spec.Name] != formatLSPNone {
			continue
		}
		if probed, ok := w.lsp.probed[spec.Name]; ok && slices.Equal(probed.command, spec.Command) {
			if probed.formatting {
				result[spec.Name] = formatLSPSupported
			} else {
				result[spec.Name] = formatLSPUnsupported
			}
		}
	}
	return result
}
