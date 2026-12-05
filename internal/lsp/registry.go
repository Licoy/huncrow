package lsp

import (
	"encoding/json"
	"errors"
	"maps"
	stdpath "path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
)

// Source tells where a spec's command comes from.
type Source int

const (
	SourcePath      Source = iota // Default command looked up on PATH.
	SourceUser                    // Command set in lsp.servers.
	SourceInstalled               // Command installed by Huncrow.
)

// ServerSpec describes a language server and how to launch it. Callers must
// synchronize changes to a spec shared across goroutines.
type ServerSpec struct {
	Name        string
	Languages   []string
	Command     []string
	Source      Source
	RootMarkers []string
	InitOptions json.RawMessage
	InstallHint string
	// FileTypes maps lowercase extensions and exact base names to language IDs.
	FileTypes  map[string]string
	Settings   json.RawMessage // Overlay on the workspace configuration for this server.
	Env        []string        // KEY=VALUE entries applied over the manager's env.
	Disabled   bool
	Builtin    bool // Defined by Builtin.
	Overridden bool // A built-in server changed by the user's settings.
	// PresetDefault reports that Command still equals the preset catalog's
	// command for this platform, so Huncrow may use its managed installation.
	PresetDefault bool
	// ProbeCommand detects availability on PATH when Command is a wrapper,
	// such as a Windows cmd.exe batch shim. Empty means Command.
	ProbeCommand []string

	configuredFileTypes map[string]struct{}
}

var builtinSpecs = [...]ServerSpec{
	{
		Name: "gopls", Languages: []string{"go"}, Command: []string{"gopls"},
		RootMarkers: []string{"go.mod"}, InstallHint: "go install golang.org/x/tools/gopls@latest",
		FileTypes: map[string]string{".go": "go"}, Builtin: true,
	},
	{
		Name: "typescript-language-server", Languages: []string{"typescript", "typescriptreact", "javascript", "javascriptreact"},
		Command: []string{"typescript-language-server", "--stdio"}, RootMarkers: []string{"package.json", "tsconfig.json"},
		InstallHint: "npm install -g typescript@6 typescript-language-server", Builtin: true,
		FileTypes: map[string]string{
			".ts": "typescript", ".mts": "typescript", ".cts": "typescript",
			".tsx": "typescriptreact", ".jsx": "javascriptreact",
			".js": "javascript", ".mjs": "javascript", ".cjs": "javascript",
		},
	},
	{
		Name: "pyright", Languages: []string{"python"}, Command: []string{"pyright-langserver", "--stdio"},
		RootMarkers: []string{"pyproject.toml", "setup.py"}, InstallHint: "npm install -g pyright",
		FileTypes: map[string]string{".py": "python"}, Builtin: true,
	},
	{
		Name: "rust-analyzer", Languages: []string{"rust"}, Command: []string{"rust-analyzer"},
		RootMarkers: []string{"Cargo.toml"}, InstallHint: "rustup component add rust-analyzer",
		FileTypes: map[string]string{".rs": "rust"}, Builtin: true,
	},
	{
		Name: "clangd", Languages: []string{"c", "cpp"}, Command: []string{"clangd"},
		RootMarkers: []string{"compile_commands.json", ".clangd"}, InstallHint: clangdInstallHint(runtime.GOOS), Builtin: true,
		FileTypes: map[string]string{
			".c": "c", ".h": "c", ".cc": "cpp", ".cpp": "cpp", ".cxx": "cpp", ".hpp": "cpp", ".hh": "cpp",
		},
	},
}

func clangdInstallHint(goos string) string {
	switch goos {
	case "darwin":
		return "brew install llvm"
	case "linux":
		return "sudo apt install clangd"
	case "windows":
		return "winget install LLVM.LLVM"
	default:
		return ""
	}
}

func (s ServerSpec) clone() ServerSpec {
	s.Languages = slices.Clone(s.Languages)
	s.Command = slices.Clone(s.Command)
	s.RootMarkers = slices.Clone(s.RootMarkers)
	s.InitOptions = slices.Clone(s.InitOptions)
	s.FileTypes = maps.Clone(s.FileTypes)
	s.Settings = slices.Clone(s.Settings)
	s.Env = slices.Clone(s.Env)
	s.ProbeCommand = slices.Clone(s.ProbeCommand)
	s.configuredFileTypes = maps.Clone(s.configuredFileTypes)
	return s
}

// Builtin returns independent copies of the default language server specifications.
func Builtin() []ServerSpec {
	return Specs(nil, runtime.GOOS)
}

// Specs returns the built-in servers with user overrides, followed by custom
// servers in name order. Disabled and incomplete servers are included. Custom
// servers whose command equals the preset default for goos are marked
// PresetDefault; an empty goos uses the current platform.
func Specs(user map[string]settings.LSPServer, goos string) []ServerSpec {
	if goos == "" {
		goos = runtime.GOOS
	}
	specs := make([]ServerSpec, len(builtinSpecs))
	for i, spec := range builtinSpecs {
		if entry, ok := builtinOverride(spec, user); ok {
			spec.Overridden = true
			specs[i] = applyServerSettings(spec, entry)
		} else {
			specs[i] = spec.clone()
		}
	}
	for _, name := range slices.Sorted(maps.Keys(user)) {
		if !isBuiltinKey(name) {
			spec := ServerSpec{Name: name, Languages: []string{name}}
			spec = applyServerSettings(spec, user[name])
			applyPresetDefaults(&spec, goos)
			specs = append(specs, spec)
		}
	}
	return specs
}

// applyPresetDefaults recognizes a custom server that still uses the preset
// catalog's command verbatim. Modified commands keep the user's settings.
func applyPresetDefaults(spec *ServerSpec, goos string) {
	preset, ok := presetByName(spec.Name, goos)
	if !ok || spec.Source != SourceUser || !slices.Equal(spec.Command, preset.Command) {
		return
	}
	spec.PresetDefault = true
	spec.InstallHint = preset.InstallHint
	spec.ProbeCommand = preset.ProbeCommand
}

// UseInstalled copies specs and applies installed commands to specs that use
// the default command from PATH or an unchanged preset default.
func UseInstalled(specs []ServerSpec, installed map[string][]string) []ServerSpec {
	result := slices.Clone(specs)
	for i, spec := range result {
		spec = spec.clone()
		if command := installed[spec.Name]; len(command) != 0 && (spec.Source == SourcePath || spec.PresetDefault) {
			spec.Command = slices.Clone(command)
			spec.Source = SourceInstalled
			spec.ProbeCommand = nil
		}
		result[i] = spec
	}
	return result
}

func builtinOverride(spec ServerSpec, user map[string]settings.LSPServer) (settings.LSPServer, bool) {
	if entry, ok := user[spec.Name]; ok {
		return entry, true
	}
	for _, lang := range spec.Languages {
		if entry, ok := user[lang]; ok {
			return entry, true
		}
	}
	return settings.LSPServer{}, false
}

func isBuiltinKey(name string) bool {
	return slices.ContainsFunc(builtinSpecs[:], func(spec ServerSpec) bool {
		return spec.Name == name || slices.Contains(spec.Languages, name)
	})
}

func applyServerSettings(spec ServerSpec, entry settings.LSPServer) ServerSpec {
	spec = spec.clone()
	if len(entry.Command) != 0 {
		spec.Command = slices.Clone(entry.Command)
		spec.Source = SourceUser
	}
	if len(entry.Languages) != 0 {
		spec.Languages = slices.Clone(entry.Languages)
	}
	if len(entry.RootMarkers) != 0 {
		spec.RootMarkers = slices.Clone(entry.RootMarkers)
	}
	if len(entry.InitializationOptions) != 0 {
		spec.InitOptions = slices.Clone(entry.InitializationOptions)
	}
	if len(entry.Settings) != 0 {
		spec.Settings = slices.Clone(entry.Settings)
	}
	spec.Disabled = entry.Disabled
	for _, key := range slices.Sorted(maps.Keys(entry.Env)) {
		spec.Env = append(spec.Env, key+"="+entry.Env[key])
	}
	if len(entry.FileTypes) != 0 {
		if spec.FileTypes == nil {
			spec.FileTypes = make(map[string]string, len(entry.FileTypes))
		}
		spec.configuredFileTypes = make(map[string]struct{}, len(entry.FileTypes))
		for _, name := range entry.FileTypes {
			if strings.HasPrefix(name, ".") {
				name = strings.ToLower(name)
			}
			spec.FileTypes[name] = configuredFileTypeLanguage(spec, name)
			spec.configuredFileTypes[name] = struct{}{}
		}
	}
	return spec
}

var presetKnownFileTypes = sync.OnceValue(func() map[string][]string {
	entries := presetCatalog()
	result := make(map[string][]string, len(entries)*2)
	for _, entry := range entries {
		for fileType, lang := range entry.FileTypes {
			if !slices.Contains(result[fileType], lang) {
				result[fileType] = append(result[fileType], lang)
			}
		}
	}
	return result
})

func configuredFileTypeLanguage(spec ServerSpec, name string) string {
	if len(spec.Languages) > 1 {
		if lang := spec.FileTypes[name]; lang != "" && slices.Contains(spec.Languages, lang) {
			return lang
		}
		if lang := knownFileTypeLanguage(name, spec.Languages); lang != "" {
			return lang
		}
	}
	return spec.Languages[0]
}

func knownFileTypeLanguage(name string, languages []string) string {
	for _, builtin := range builtinSpecs {
		if lang := builtin.FileTypes[name]; lang != "" && slices.Contains(languages, lang) {
			return lang
		}
	}
	for _, lang := range presetKnownFileTypes()[name] {
		if slices.Contains(languages, lang) {
			return lang
		}
	}
	return ""
}

// LanguageFor returns the language ID for path under specs. Exact base names
// precede extensions, and configured mappings precede built-in mappings.
func LanguageFor(specs []ServerSpec, path string) string {
	slash := strings.ReplaceAll(path, `\`, "/")
	base := stdpath.Base(slash)
	if base != "" && base != "." && base != "/" && !strings.HasPrefix(base, ".") {
		if lang := languageForFileType(specs, base); lang != "" {
			return lang
		}
	}
	if ext := stdpath.Ext(base); ext != "" {
		return languageForFileType(specs, strings.ToLower(ext))
	}
	return ""
}

func languageForFileType(specs []ServerSpec, name string) string {
	var builtin string
	for _, spec := range specs {
		lang := spec.FileTypes[name]
		if lang == "" {
			continue
		}
		if _, configured := spec.configuredFileTypes[name]; configured || !spec.Builtin {
			return lang
		}
		if builtin == "" {
			builtin = lang
		}
	}
	return builtin
}

// LanguageForPath returns the language ID for path under the built-in mappings.
func LanguageForPath(path string) string {
	return LanguageFor(builtinSpecs[:], path)
}

// LookCommand resolves spec's executable against env with spec.Env applied.
func LookCommand(env []string, spec ServerSpec) (string, error) {
	return lookCommand(serverEnv(env, spec.Env), spec.Command)
}

func serverEnv(base, overlay []string) []string {
	// LookPath and os/exec both use the last entry for a key, folding case on Windows.
	return append(slices.Clip(base), overlay...)
}

func lookCommand(env, command []string) (string, error) {
	if len(command) == 0 {
		return "", errors.New("lsp: empty server command")
	}
	executable, err := shellenv.LookPath(env, command[0])
	if err != nil {
		return "", err
	}
	return filepath.Abs(executable)
}
