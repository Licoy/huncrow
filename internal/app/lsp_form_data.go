package app

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/locales"
)

type lspServerDraft struct {
	name, command, env, initOptions, settings string
	languages, fileTypes, rootMarkers         lspTokenDraft
	enabled, advanced                         bool
	legacyEnv                                 map[string]string
}

type lspTokenDraft struct {
	tokens []string
	query  string
}

func newLSPTokenDraft(values []string) lspTokenDraft {
	var d lspTokenDraft
	// TokenField uses the token text as its chip key.
	for _, value := range values {
		if !slices.Contains(d.tokens, value) {
			d.tokens = append(d.tokens, value)
		}
	}
	return d
}

func (d lspTokenDraft) values() []string {
	query := strings.TrimSpace(d.query)
	if query == "" || slices.Contains(d.tokens, query) {
		return d.tokens
	}
	return append(slices.Clip(d.tokens), query)
}

func lspServerDefaults(name string) lsp.ServerSpec {
	for _, defaults := range lsp.Builtin() {
		if defaults.Name == name {
			return defaults
		}
	}
	return lsp.ServerSpec{}
}

func lspUserServer(user map[string]settings.LSPServer, defaults lsp.ServerSpec, name string) settings.LSPServer {
	if entry, ok := user[name]; ok {
		return entry
	}
	for _, lang := range defaults.Languages {
		if entry, ok := user[lang]; ok {
			return entry
		}
	}
	return settings.LSPServer{}
}

func newLSPServerDraft(name string, entry settings.LSPServer) *lspServerDraft {
	entry = entry.Clone()
	env := strings.Join(lspEnvEntries(entry.Env), "\n")
	d := &lspServerDraft{
		name: name, command: shellenv.JoinCommandLine(entry.Command), env: env,
		initOptions: string(entry.InitializationOptions), settings: string(entry.Settings),
		languages: newLSPTokenDraft(entry.Languages), fileTypes: newLSPTokenDraft(entry.FileTypes),
		rootMarkers: newLSPTokenDraft(entry.RootMarkers), enabled: !entry.Disabled,
		advanced: len(entry.RootMarkers) != 0 || env != "" || len(entry.InitializationOptions) != 0 || len(entry.Settings) != 0,
	}
	// Existing JSON can contain values that cannot be represented as one entry per line.
	if parsed, ok := parseLSPEnv(env); !ok || !maps.Equal(parsed, entry.Env) {
		d.legacyEnv = entry.Env
	}
	return d
}

func newLSPPresetDraft(preset lsp.Preset) *lspServerDraft {
	return &lspServerDraft{
		name:        preset.Name,
		command:     shellenv.JoinCommandLine(preset.Command),
		initOptions: string(preset.InitOptions),
		settings:    string(preset.Settings),
		languages:   newLSPTokenDraft(preset.Languages),
		fileTypes:   newLSPTokenDraft(slices.Sorted(maps.Keys(preset.FileTypes))),
		rootMarkers: newLSPTokenDraft(preset.RootMarkers),
		enabled:     true,
		advanced:    len(preset.InitOptions) != 0 || len(preset.Settings) != 0,
	}
}

// applyPreset fills the preset's fields while preserving the name and any
// advanced settings the user already entered.
func (d *lspServerDraft) applyPreset(preset lsp.Preset) {
	if strings.TrimSpace(d.name) == "" {
		d.name = preset.Name
	}
	d.command = shellenv.JoinCommandLine(preset.Command)
	d.languages = newLSPTokenDraft(preset.Languages)
	d.fileTypes = newLSPTokenDraft(slices.Sorted(maps.Keys(preset.FileTypes)))
	d.rootMarkers = newLSPTokenDraft(preset.RootMarkers)
	if strings.TrimSpace(d.initOptions) == "" {
		d.initOptions = string(preset.InitOptions)
	}
	if strings.TrimSpace(d.settings) == "" {
		d.settings = string(preset.Settings)
	}
}

func (d *lspServerDraft) environment() (map[string]string, bool) {
	if d.legacyEnv != nil {
		return d.legacyEnv, true
	}
	return parseLSPEnv(d.env)
}

func (d *lspServerDraft) validate(oldName string, user map[string]settings.LSPServer) (string, settings.LSPServer, string) {
	name := d.name
	if name != oldName {
		name = strings.TrimSpace(name)
	}
	command, err := shellenv.SplitCommandLine(d.command)
	if err != nil {
		return name, settings.LSPServer{}, locales.LspInvalidCommandLine()
	}
	env, ok := d.environment()
	if !ok {
		return name, settings.LSPServer{}, locales.LspInvalidEnv()
	}
	entry := settings.LSPServer{
		Command: command, Languages: d.languages.values(), FileTypes: d.fileTypes.values(),
		RootMarkers: d.rootMarkers.values(), Env: env, Disabled: !d.enabled,
	}
	if raw := strings.TrimSpace(d.initOptions); raw != "" {
		entry.InitializationOptions = json.RawMessage(raw)
	}
	if raw := strings.TrimSpace(d.settings); raw != "" {
		entry.Settings = json.RawMessage(raw)
	}
	code := lsp.ValidateServer(name, oldName, entry, user)
	if code == lsp.ValidOK && !lspServerDefaults(name).Builtin && len(entry.FileTypes) == 0 {
		code = lsp.FileTypesRequired
	}
	return name, entry, lspValidationMessage(code)
}

func parseLSPEnv(text string) (map[string]string, bool) {
	var env map[string]string
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !found || key == "" || strings.ContainsRune(line, '\x00') {
			return nil, false
		}
		if env == nil {
			env = make(map[string]string)
		}
		env[key] = value
	}
	return env, true
}

func lspEnvEntries(env map[string]string) []string {
	var lines []string
	for _, key := range slices.Sorted(maps.Keys(env)) {
		lines = append(lines, key+"="+env[key])
	}
	return lines
}

// lspServerSettings stores the effective override under the name used by the
// registry, retiring every legacy key for that built-in server.
func lspServerSettings(user map[string]settings.LSPServer, defaults lsp.ServerSpec, oldName, name string, value *settings.LSPServer) map[string]settings.LSPServer {
	next := maps.Clone(user)
	if oldName != name || value == nil {
		delete(next, oldName)
	}
	if defaults.Builtin {
		delete(next, name)
		for _, alias := range defaults.Languages {
			delete(next, alias)
		}
	}
	if value != nil {
		entry := lspServerDifference(defaults, name, *value)
		if !defaults.Builtin || !lspEmptyEntry(entry) {
			if next == nil {
				next = make(map[string]settings.LSPServer)
			}
			next[name] = entry.Clone()
		}
	}
	return next
}

func lspServerDifference(defaults lsp.ServerSpec, name string, entry settings.LSPServer) settings.LSPServer {
	if defaults.Builtin {
		if slices.Equal(entry.Command, defaults.Command) {
			entry.Command = nil
		}
		if slices.Equal(entry.Languages, defaults.Languages) {
			entry.Languages = nil
		}
		if slices.Equal(entry.RootMarkers, defaults.RootMarkers) {
			entry.RootMarkers = nil
		}
	} else if len(entry.Languages) == 1 && entry.Languages[0] == name {
		entry.Languages = nil
	}
	return entry
}

func lspEmptyEntry(s settings.LSPServer) bool {
	return !s.Disabled && len(s.Command)+len(s.Languages)+len(s.FileTypes)+len(s.RootMarkers)+
		len(s.Env)+len(s.InitializationOptions)+len(s.Settings) == 0
}

func lspValidationMessage(code lsp.ValidationCode) string {
	switch code {
	case lsp.ValidOK:
		return ""
	case lsp.InvalidName:
		return locales.LspInvalidName()
	case lsp.NameTaken:
		return locales.LspNameTaken()
	case lsp.CommandRequired:
		return locales.LspCommandRequired()
	case lsp.FileTypesRequired:
		return locales.LspFileTypesRequired()
	case lsp.InvalidFileType:
		return locales.LspInvalidFileType()
	case lsp.InvalidEnv:
		return locales.LspInvalidEnv()
	case lsp.InvalidSettingsJSON:
		return locales.LspInvalidSettingsJson()
	case lsp.InvalidInitOptionsJSON:
		return locales.LspInvalidInitJson()
	default:
		return locales.LspInvalidServer()
	}
}

type lspRuntimeAdvice struct {
	runtime     string
	preset      *lsp.Preset
	builtinName string
}

func lspRuntimeMisuseAdvice(command string, languages, fileTypes []string, presets []lsp.Preset, builtins []lsp.ServerSpec) lspRuntimeAdvice {
	cmd, err := shellenv.SplitCommandLine(command)
	if err != nil {
		return lspRuntimeAdvice{}
	}
	rt, ok := lsp.RuntimeMisuse(cmd)
	if !ok {
		return lspRuntimeAdvice{}
	}
	advice := lspRuntimeAdvice{runtime: rt}
	if preset := matchPresetForRuntime(rt, languages, fileTypes, presets); preset != nil {
		cp := *preset
		advice.preset = &cp
		return advice
	}
	if name := matchBuiltinForRuntime(rt, languages, fileTypes, builtins); name != "" {
		advice.builtinName = name
	}
	return advice
}

func runtimeLanguageAlias(rt string) string {
	switch rt {
	case "LuaJIT":
		return "lua"
	case "Node.js", "Deno", "Bun":
		return "javascript"
	case "GCC", "G++", "Clang":
		return "cpp"
	case ".NET":
		return "csharp"
	default:
		return strings.ToLower(rt)
	}
}

func matchPresetForRuntime(rt string, languages, fileTypes []string, presets []lsp.Preset) *lsp.Preset {
	alias := runtimeLanguageAlias(rt)
	for i := range presets {
		p := &presets[i]
		if strings.EqualFold(p.Language, rt) || slices.ContainsFunc(p.Languages, func(l string) bool {
			return strings.EqualFold(l, alias)
		}) {
			return p
		}
	}
	for i := range presets {
		p := &presets[i]
		for _, lang := range languages {
			if slices.ContainsFunc(p.Languages, func(l string) bool { return strings.EqualFold(l, lang) }) {
				return p
			}
		}
		for _, ft := range fileTypes {
			for pft := range p.FileTypes {
				if strings.EqualFold(pft, ft) {
					return p
				}
			}
		}
	}
	return nil
}

func matchBuiltinForRuntime(rt string, languages, fileTypes []string, builtins []lsp.ServerSpec) string {
	alias := runtimeLanguageAlias(rt)
	for _, b := range builtins {
		if slices.ContainsFunc(b.Languages, func(l string) bool { return strings.EqualFold(l, alias) }) {
			return b.Name
		}
	}
	for _, b := range builtins {
		for _, lang := range languages {
			if slices.ContainsFunc(b.Languages, func(l string) bool { return strings.EqualFold(l, lang) }) {
				return b.Name
			}
		}
		for _, ft := range fileTypes {
			for bft := range b.FileTypes {
				if strings.EqualFold(bft, ft) {
					return b.Name
				}
			}
		}
	}
	return ""
}

func lspProbeSuccessText(res lsp.ProbeResult) string {
	secs := fmt.Sprintf("%.1f", res.Elapsed.Seconds())
	server := strings.TrimSpace(res.ServerName)
	if ver := strings.TrimSpace(res.Version); ver != "" {
		if server != "" {
			server += " " + ver
		} else {
			server = ver
		}
	}
	if server == "" {
		return locales.LspProbeSuccessNoName(secs)
	}
	return locales.LspProbeSuccess(server, secs)
}

func lspProbeFeatureLabel(id string) string {
	switch id {
	case "completion":
		return locales.LspFeatureCompletion()
	case "hover":
		return locales.LspFeatureHover()
	case "definition":
		return locales.LspFeatureDefinition()
	case "implementation":
		return locales.LspFeatureImplementation()
	case "references":
		return locales.LspFeatureReferences()
	case "rename":
		return locales.LspFeatureRename()
	case "formatting":
		return locales.LspFeatureFormatting()
	case "codeAction":
		return locales.LspFeatureCodeAction()
	case "signatureHelp":
		return locales.LspFeatureSignatureHelp()
	case "documentSymbol":
		return locales.LspFeatureDocumentSymbol()
	case "semanticTokens":
		return locales.LspFeatureSemanticTokens()
	case "inlayHint":
		return locales.LspFeatureInlayHint()
	case "diagnostics":
		return locales.LspFeatureDiagnostics()
	default:
		return id
	}
}

func lspProbeFeaturesText(features []string) string {
	if len(features) == 0 {
		return ""
	}
	names := make([]string, 0, len(features))
	for _, id := range features {
		if label := lspProbeFeatureLabel(id); label != "" {
			names = append(names, label)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return locales.LspProbeFeatures(strings.Join(names, locales.LspFeatureSeparator()))
}

func lspProbeErrorText(command string, err *lsp.ProbeError) string {
	if err == nil {
		return ""
	}
	errText := ""
	if err.Err != nil {
		errText = err.Err.Error()
	}
	switch err.Kind {
	case lsp.ProbeNotFound:
		return locales.LspCommandNotFound(command)
	case lsp.ProbeStartFailed:
		return locales.LspProbeStartFailed(errText)
	case lsp.ProbeExited:
		return locales.LspProbeExited(err.ExitCode)
	case lsp.ProbeNotLSP:
		return locales.LspProbeNotLSP()
	case lsp.ProbeTimeout:
		return locales.LspProbeTimeout()
	case lsp.ProbeRejected:
		return locales.LspProbeRejected(errText)
	default:
		return locales.LspProbeStartFailed(errText)
	}
}
