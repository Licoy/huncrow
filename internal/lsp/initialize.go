package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// workspaceFolderPlaceholder is replaced with the workspace root in
// initialization options, so presets can name paths inside the project.
const workspaceFolderPlaceholder = "${workspaceFolder}"

type initializeResult struct {
	Capabilities struct {
		PositionEncoding                PosEncoding     `json:"positionEncoding"`
		TextDocumentSync                json.RawMessage `json:"textDocumentSync"`
		DocumentSymbolProvider          json.RawMessage `json:"documentSymbolProvider"`
		DocumentFormattingProvider      json.RawMessage `json:"documentFormattingProvider"`
		DocumentRangeFormattingProvider json.RawMessage `json:"documentRangeFormattingProvider"`
		DiagnosticProvider              json.RawMessage `json:"diagnosticProvider"`
		CodeActionProvider              json.RawMessage `json:"codeActionProvider"`
		RenameProvider                  json.RawMessage `json:"renameProvider"`
		ReferencesProvider              json.RawMessage `json:"referencesProvider"`
		ImplementationProvider          json.RawMessage `json:"implementationProvider"`
		SemanticTokensProvider          json.RawMessage `json:"semanticTokensProvider"`
	} `json:"capabilities"`
	ServerInfo serverInfo `json:"serverInfo"`
}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// displayVersion shortens a reported version for display. gopls, for one,
// reports its whole build info as JSON; its "Version" field is the version.
func (info serverInfo) displayVersion() string {
	version := strings.TrimSpace(info.Version)
	if strings.HasPrefix(version, "{") {
		var build struct{ Version string }
		if json.Unmarshal([]byte(version), &build) == nil {
			return build.Version
		}
	}
	return version
}

// initializeParamsFor builds the initialize request for a server running in
// wslDistro, or on the host when wslDistro is empty. ${workspaceFolder} in
// options expands to root as the server sees it: its Linux path in WSL.
func initializeParamsFor(wslDistro, root string, options json.RawMessage) (map[string]any, error) {
	return initializeParamsForRuntime(serverRuntime{wslDistro: wslDistro}, root, options)
}

func initializeParamsForRuntime(rt Runtime, root string, options json.RawMessage) (map[string]any, error) {
	return initializeParamsForRuntimeWithFolders(rt, root, nil, options)
}

func initializeParamsForRuntimeWithFolders(rt Runtime, root string, folders []WorkspaceFolder, options json.RawMessage) (map[string]any, error) {
	var serverPath string
	var remoteOrWSL bool
	if local, ok := rt.(serverRuntime); ok {
		serverPath = serverPathForWSL(local.wslDistro, root)
		remoteOrWSL = local.wslDistro != ""
	} else {
		serverPath = root
		remoteOrWSL = rt.IsRemote()
	}
	expanded, err := expandWorkspaceFolder(options, serverPath)
	if err != nil {
		return nil, err
	}
	rootURI := rt.FileURI(root)
	symbolKinds := make([]SymbolKind, maxSymbolKind)
	for i := range symbolKinds {
		symbolKinds[i] = SymbolKind(i + 1)
	}
	var processID any = os.Getpid()
	if remoteOrWSL {
		// Local PIDs do not exist inside WSL or remote SSH PID namespaces.
		processID = nil
	}
	folderName := rt.PathStyle().Base(root)
	if !rt.IsRemote() {
		folderName = filepath.Base(root)
	}
	wsFolders := make([]map[string]string, 0, max(1, len(folders)))
	if len(folders) > 1 {
		for _, f := range folders {
			name := f.Name
			if name == "" {
				if rt.IsRemote() {
					name = rt.PathStyle().Base(f.Path)
				} else {
					name = filepath.Base(f.Path)
				}
			}
			wsFolders = append(wsFolders, map[string]string{
				"uri":  rt.FileURI(f.Path),
				"name": name,
			})
		}
	} else {
		wsFolders = append(wsFolders, map[string]string{"uri": rootURI, "name": folderName})
	}
	params := map[string]any{
		"processId":        processID,
		"rootUri":          rootURI,
		"workspaceFolders": wsFolders,
		"capabilities": map[string]any{
			"general": map[string]any{"positionEncodings": []PosEncoding{PositionUTF8, PositionUTF16}},
			"workspace": map[string]any{
				"configuration":    true,
				"workspaceFolders": true,
				"diagnostics":      map[string]any{"refreshSupport": true},
				"semanticTokens":   map[string]any{"refreshSupport": true},
				"workspaceEdit":    map[string]any{"documentChanges": true},
			},
			"window": map[string]any{"workDoneProgress": true},
			"textDocument": map[string]any{
				"synchronization": map[string]any{"didSave": true},
				"publishDiagnostics": map[string]any{
					"versionSupport": true,
					"tagSupport": map[string]any{
						"valueSet": []DiagnosticTag{DiagnosticTagUnnecessary},
					},
				},
				"diagnostic": map[string]any{
					"dynamicRegistration":    false,
					"relatedDocumentSupport": true,
					// Pull-model servers such as tsgo read tags from this capability,
					// not from publishDiagnostics.
					"tagSupport": map[string]any{
						"valueSet": []DiagnosticTag{DiagnosticTagUnnecessary},
					},
				},
				"completion": map[string]any{"completionItem": map[string]any{
					"snippetSupport": true, "insertReplaceSupport": true,
					"documentationFormat": []string{"markdown", "plaintext"},
				}},
				"hover":           map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"definition":      map[string]any{"linkSupport": true},
				"implementation":  map[string]any{"dynamicRegistration": false, "linkSupport": true},
				"rename":          map[string]any{"prepareSupport": true, "prepareSupportDefaultBehavior": 1},
				"references":      map[string]any{"dynamicRegistration": false},
				"formatting":      map[string]any{"dynamicRegistration": false},
				"rangeFormatting": map[string]any{"dynamicRegistration": false},
				"documentSymbol": map[string]any{
					"hierarchicalDocumentSymbolSupport": true,
					"symbolKind":                        map[string]any{"valueSet": symbolKinds},
				},
				"semanticTokens": map[string]any{
					"dynamicRegistration":     false,
					"requests":                map[string]any{"full": true, "range": true},
					"tokenTypes":              semanticTokenTypes,
					"tokenModifiers":          semanticTokenModifiers,
					"formats":                 []string{"relative"},
					"overlappingTokenSupport": false,
					"multilineTokenSupport":   false,
					// The editor highlights strings, numbers and comments itself.
					"augmentsSyntaxTokens": true,
				},
				"codeAction": map[string]any{
					"dynamicRegistration": false,
					"codeActionLiteralSupport": map[string]any{
						"codeActionKind": map[string]any{
							"valueSet": []string{
								"",
								"quickfix",
								"refactor",
								"refactor.extract",
								"refactor.inline",
								"refactor.rewrite",
								"source",
								"source.organizeImports",
								"source.fixAll",
							},
						},
					},
					"isPreferredSupport": true,
					"disabledSupport":    true,
					"dataSupport":        true,
					"resolveSupport":     map[string]any{"properties": []string{"edit"}},
				},
			},
		},
	}
	if len(expanded) != 0 {
		params["initializationOptions"] = expanded
	}
	return params, nil
}

// expandWorkspaceFolder replaces ${workspaceFolder} in every string of a JSON
// initialization option value with root. It returns raw unchanged when the
// placeholder does not occur.
func expandWorkspaceFolder(raw json.RawMessage, root string) (json.RawMessage, error) {
	if len(raw) == 0 || !bytes.Contains(raw, []byte(workspaceFolderPlaceholder)) {
		return raw, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("lsp: decode initialization options: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return nil, errors.New("lsp: initialization options must be a single JSON value")
	}
	expanded, err := json.Marshal(expandWorkspaceFolderValue(value, root))
	if err != nil {
		return nil, fmt.Errorf("lsp: encode initialization options: %w", err)
	}
	return expanded, nil
}

func expandWorkspaceFolderValue(value any, root string) any {
	switch value := value.(type) {
	case string:
		return strings.ReplaceAll(value, workspaceFolderPlaceholder, root)
	case []any:
		for i, item := range value {
			value[i] = expandWorkspaceFolderValue(item, root)
		}
	case map[string]any:
		for key, item := range value {
			value[key] = expandWorkspaceFolderValue(item, root)
		}
	}
	return value
}

func (m *Manager) initialize(ctx context.Context, s *server, session *serverSession, root string) error {
	params, err := initializeParamsForRuntimeWithFolders(session.runtime, root, m.workspaceFoldersSnapshot(), s.spec.InitOptions)
	if err != nil {
		return err
	}
	var result initializeResult
	if err := session.rpc.call(ctx, "initialize", params, &result); err != nil {
		return err
	}
	return m.activate(ctx, s, session, result)
}

func (m *Manager) activate(ctx context.Context, s *server, session *serverSession, result initializeResult) error {
	session.enc = result.Capabilities.PositionEncoding
	switch session.enc {
	case "":
		session.enc = PositionUTF16
	case PositionUTF8, PositionUTF16, PositionUTF32:
	default:
		return fmt.Errorf("lsp: unsupported position encoding %q", session.enc)
	}
	var err error
	session.sync, err = decodeTextSync(result.Capabilities.TextDocumentSync)
	if err != nil {
		return err
	}
	session.documentSymbols = providerEnabled(result.Capabilities.DocumentSymbolProvider)
	session.documentFormatting = providerEnabled(result.Capabilities.DocumentFormattingProvider)
	session.rangeFormatting = providerEnabled(result.Capabilities.DocumentRangeFormattingProvider)
	session.rename, session.prepareRename, err = decodeRenameProvider(result.Capabilities.RenameProvider)
	if err != nil {
		return err
	}
	session.references = providerEnabled(result.Capabilities.ReferencesProvider)
	session.implementation = providerEnabled(result.Capabilities.ImplementationProvider)
	session.diagnosticProvider, session.diagnosticIdentifier, session.diagnosticInterFile, err = decodeDiagnosticProvider(result.Capabilities.DiagnosticProvider)
	if err != nil {
		return err
	}
	session.codeAction, session.codeActionResolve, session.codeActionKinds, err = decodeCodeActionCapabilities(result.Capabilities.CodeActionProvider)
	if err != nil {
		return err
	}
	session.semantic, err = decodeSemanticProvider(result.Capabilities.SemanticTokensProvider)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := session.rpc.notify("initialized", struct{}{}); err != nil {
		return err
	}
	s.run.initialized = true
	if m.closing {
		return nil
	}
	if s.settings != nil {
		if err := session.notifyConfiguration(s.effectiveConfiguration(m.configuration)); err != nil {
			return err
		}
	}
	for _, event := range s.pending {
		if err := session.send(event); err != nil {
			return err
		}
	}
	s.session, s.pending = session, nil
	m.setStatus(s, Ready, session.redact(result.ServerInfo.displayVersion()), nil)
	if session.diagnosticProvider {
		m.pullServerDiagnosticsLocked(s, session)
	}
	return nil
}

func providerEnabled(raw json.RawMessage) bool {
	provider := bytes.TrimSpace(raw)
	return len(provider) > 0 && (provider[0] == '{' || bytes.Equal(provider, []byte("true")))
}

func decodeDiagnosticProvider(raw json.RawMessage) (enabled bool, identifier string, interFile bool, err error) {
	raw = bytes.TrimSpace(raw)
	switch {
	case len(raw) == 0 || bytes.Equal(raw, []byte("null")) || bytes.Equal(raw, []byte("false")):
		return false, "", false, nil
	case bytes.Equal(raw, []byte("true")):
		return true, "", false, nil
	case raw[0] == '{':
		var opts struct {
			Identifier            string `json:"identifier"`
			InterFileDependencies bool   `json:"interFileDependencies"`
		}
		if err := json.Unmarshal(raw, &opts); err != nil {
			return false, "", false, fmt.Errorf("lsp: decode diagnosticProvider: %w", err)
		}
		return true, opts.Identifier, opts.InterFileDependencies, nil
	default:
		return false, "", false, fmt.Errorf("lsp: decode diagnosticProvider: unexpected value %s", raw)
	}
}

func decodeCodeActionProvider(raw json.RawMessage) (enabled, resolve bool, err error) {
	enabled, resolve, _, err = decodeCodeActionCapabilities(raw)
	return enabled, resolve, err
}

func decodeCodeActionCapabilities(raw json.RawMessage) (enabled, resolve bool, kinds []string, err error) {
	raw = bytes.TrimSpace(raw)
	switch {
	case len(raw) == 0 || bytes.Equal(raw, []byte("null")) || bytes.Equal(raw, []byte("false")):
		return false, false, nil, nil
	case bytes.Equal(raw, []byte("true")):
		return true, false, nil, nil
	case raw[0] == '{':
		var opts struct {
			CodeActionKinds []string `json:"codeActionKinds"`
			ResolveProvider bool     `json:"resolveProvider"`
		}
		if err := json.Unmarshal(raw, &opts); err != nil {
			return false, false, nil, fmt.Errorf("lsp: decode codeActionProvider: %w", err)
		}
		return true, opts.ResolveProvider, opts.CodeActionKinds, nil
	default:
		return false, false, nil, fmt.Errorf("lsp: decode codeActionProvider: unexpected value %s", raw)
	}
}

type textSync struct {
	OpenClose bool            `json:"openClose"`
	Change    int             `json:"change"`
	Save      json.RawMessage `json:"save"`
	didSave   bool
	saveText  bool
}

func decodeTextSync(raw json.RawMessage) (textSync, error) {
	var options textSync
	switch raw = bytes.TrimSpace(raw); {
	case len(raw) == 0 || bytes.Equal(raw, []byte("null")):
		return options, nil
	case raw[0] == '{':
		if err := json.Unmarshal(raw, &options); err != nil {
			return options, fmt.Errorf("lsp: decode textDocumentSync: %w", err)
		}
	default:
		if err := json.Unmarshal(raw, &options.Change); err != nil {
			return options, fmt.Errorf("lsp: decode textDocumentSync: %w", err)
		}
		options.OpenClose = options.Change != 0
	}
	switch save := strings.TrimSpace(string(options.Save)); save {
	case "", "null", "false":
	case "true":
		options.didSave = true
	default:
		var value struct {
			IncludeText bool `json:"includeText"`
		}
		if err := json.Unmarshal(options.Save, &value); err != nil {
			return options, fmt.Errorf("lsp: decode textDocumentSync.save: %w", err)
		}
		options.didSave, options.saveText = true, value.IncludeText
	}
	return options, nil
}
