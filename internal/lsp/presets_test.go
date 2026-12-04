package lsp

import (
	"encoding/json"
	"maps"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
)

func TestPresets(t *testing.T) {
	wantLanguages := map[string][]string{
		"Astro": {"astro"}, "Bash": {"shellscript"}, "C#": {"csharp"}, "CSS": {"css"}, "Dart": {"dart"},
		"Dockerfile": {"dockerfile"}, "Elixir": {"elixir"}, "HTML": {"html"}, "Haskell": {"haskell"},
		"JSON": {"json"}, "Java": {"java"}, "Kotlin": {"kotlin"}, "Lua": {"lua"},
		"Markdown": {"markdown"}, "OCaml": {"ocaml"}, "PHP": {"php"}, "Ruby": {"ruby"},
		"Scala": {"scala"}, "Svelte": {"svelte"}, "Swift": {"swift"}, "TOML": {"toml"},
		"Terraform":    {"terraform"},
		"TypeScript 7": {"typescript", "typescriptreact", "javascript", "javascriptreact"},
		"Vue":          {"vue"}, "YAML": {"yaml"}, "Zig": {"zig"},
	}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		t.Run(goos, func(t *testing.T) {
			presets := Presets(goos)
			if !slices.IsSortedFunc(presets, func(a, b Preset) int { return strings.Compare(a.Language, b.Language) }) {
				t.Error("presets are not sorted by Language")
			}
			seenIDs := map[string]bool{}
			seenLanguages := map[string]bool{}
			entries := map[string]settings.LSPServer{}
			for _, preset := range presets {
				t.Run(preset.ID, func(t *testing.T) {
					if preset.ID == "" || seenIDs[preset.ID] {
						t.Errorf("empty or duplicate preset ID %q", preset.ID)
					}
					seenIDs[preset.ID] = true
					if seenLanguages[preset.Language] {
						t.Errorf("duplicate display language %q", preset.Language)
					}
					seenLanguages[preset.Language] = true
					if want, ok := wantLanguages[preset.Language]; ok && !slices.Equal(preset.Languages, want) {
						t.Errorf("%s language IDs = %q; want %q", preset.Language, preset.Languages, want)
					}
					entries[preset.Name] = checkPreset(t, goos, preset, entries)
				})
			}
			for language := range wantLanguages {
				if !seenLanguages[language] {
					t.Errorf("missing preset for %s", language)
				}
			}
		})
	}
}

func checkPreset(t *testing.T, goos string, preset Preset, entries map[string]settings.LSPServer) settings.LSPServer {
	t.Helper()
	homepage, err := url.Parse(preset.Homepage)
	if err != nil || homepage.Scheme != "https" || homepage.Hostname() == "" {
		t.Errorf("invalid HTTPS homepage %q", preset.Homepage)
	}
	// tsgo is an alternative server for built-in TypeScript/JavaScript languages.
	if preset.ID != "tsgo" {
		for _, language := range preset.Languages {
			if isBuiltinLanguage(language) {
				t.Errorf("%q duplicates a built-in language", language)
			}
		}
	}
	command, err := shellenv.SplitCommandLine(shellenv.JoinCommandLine(preset.Command))
	if err != nil || !slices.Equal(command, preset.Command) {
		t.Errorf("command %q did not round-trip: %q, %v", preset.Command, command, err)
	}
	entry := settings.LSPServer{
		Command: preset.Command, Languages: preset.Languages, FileTypes: slices.Sorted(maps.Keys(preset.FileTypes)),
		RootMarkers: preset.RootMarkers, InitializationOptions: preset.InitOptions, Settings: preset.Settings,
	}
	if status := ValidateServer(preset.Name, "", entry, entries); status != ValidOK {
		t.Errorf("ValidateServer(%q) = %v; want ValidOK", preset.Name, status)
	}
	specs := Specs(map[string]settings.LSPServer{preset.Name: entry}, goos)
	for fileType, want := range preset.FileTypes {
		file := fileType
		if strings.HasPrefix(fileType, ".") && fileType != ".bashrc" && fileType != ".bash_profile" {
			file = "example" + fileType
		}
		if got := LanguageFor(specs, filepath.Join("project", file)); got != want || want == "" {
			t.Errorf("LanguageFor(%q) = %q; want %q", file, got, want)
		}
	}
	return entry
}

func TestPresetsPlatformCommands(t *testing.T) {
	for _, tt := range []struct {
		goos, id, hint string
		command        []string
	}{
		{"darwin", "jdtls", "brew install jdtls", []string{"jdtls"}},
		{"darwin", "astro-language-server", "npm install -g @astrojs/language-server", []string{"astro-ls", "--stdio"}},
		{"darwin", "sourcekit-lsp", "xcode-select --install", []string{"xcrun", "sourcekit-lsp"}},
		{"darwin", "tsgo", "npm install -g @typescript/native-preview", []string{"tsgo", "--lsp", "--stdio"}},
		{"linux", "kotlin-lsp", "", []string{"kotlin-lsp", "--stdio"}},
		{"linux", "terraform-ls", "sudo apt install terraform-ls", []string{"terraform-ls", "serve"}},
		{"linux", "taplo", "cargo install taplo-cli --locked --features lsp", []string{"taplo", "lsp", "stdio"}},
		{"linux", "tsgo", "npm install -g @typescript/native-preview", []string{"tsgo", "--lsp", "--stdio"}},
		{"windows", "kotlin-lsp", "scoop install kotlin-lsp", []string{"kotlin-lsp", "--stdio"}},
		{"windows", "astro-language-server", "npm install -g @astrojs/language-server", []string{"cmd.exe", "/d", "/v:off", "/c", "set", "NoDefaultCurrentDirectoryInExePath=1&astro-ls.cmd", "--stdio"}},
		{"windows", "tsgo", "npm install -g @typescript/native-preview", []string{"cmd.exe", "/d", "/v:off", "/c", "set", "NoDefaultCurrentDirectoryInExePath=1&tsgo.cmd", "--lsp", "--stdio"}},
		{"windows", "yaml-language-server", "npm install -g yaml-language-server", []string{"cmd.exe", "/d", "/v:off", "/c", "set", "NoDefaultCurrentDirectoryInExePath=1&yaml-language-server.cmd", "--stdio"}},
		{"windows", "elixir-ls", "", []string{"cmd.exe", "/d", "/v:off", "/c", "set", "NoDefaultCurrentDirectoryInExePath=1&language_server.bat"}},
		{"windows", "taplo", "scoop install taplo", []string{"taplo", "lsp", "stdio"}},
	} {
		t.Run(tt.goos+"/"+tt.id, func(t *testing.T) {
			presets := Presets(tt.goos)
			i := slices.IndexFunc(presets, func(p Preset) bool { return p.ID == tt.id })
			if i < 0 {
				t.Fatalf("missing %s preset", tt.id)
			}
			if p := presets[i]; p.InstallHint != tt.hint || !slices.Equal(p.Command, tt.command) {
				t.Errorf("hint %q and command %q; want %q and %q", p.InstallHint, p.Command, tt.hint, tt.command)
			}
		})
	}
}

func TestAstroPresetInitialization(t *testing.T) {
	presets := Presets("linux")
	i := slices.IndexFunc(presets, func(p Preset) bool { return p.ID == "astro-language-server" })
	if i < 0 {
		t.Fatal("missing astro preset")
	}
	preset := presets[i]

	// The server refuses to initialize unless initializationOptions carry the
	// TypeScript library of the workspace.
	root := t.TempDir()
	options, err := expandWorkspaceFolder(preset.InitOptions, root)
	if err != nil {
		t.Fatal(err)
	}
	var init struct {
		TypeScript struct {
			TSDK string `json:"tsdk"`
		} `json:"typescript"`
	}
	if err := json.Unmarshal(options, &init); err != nil {
		t.Fatalf("initialization options %s: %v", options, err)
	}
	if want := root + "/node_modules/typescript/lib"; init.TypeScript.TSDK != want {
		t.Errorf("typescript.tsdk = %q, want %q", init.TypeScript.TSDK, want)
	}

	// TypeScript diagnostics stay off unless the server answers true to this
	// configuration section.
	settings, err := decodeConfiguration(preset.Settings)
	if err != nil {
		t.Fatal(err)
	}
	if got := configurationSection(settings, "typescript.validate.enable"); got != true {
		t.Errorf("typescript.validate.enable = %v, want true", got)
	}
}

func TestPresetTsgoMetadata(t *testing.T) {
	presets := Presets("linux")
	i := slices.IndexFunc(presets, func(p Preset) bool { return p.ID == "tsgo" })
	if i < 0 {
		t.Fatal("missing tsgo preset")
	}
	preset := presets[i]
	wantFileTypes := map[string]string{
		".ts": "typescript", ".mts": "typescript", ".cts": "typescript",
		".tsx": "typescriptreact",
		".js":  "javascript", ".mjs": "javascript", ".cjs": "javascript",
		".jsx": "javascriptreact",
	}
	if preset.Name != "tsgo" || preset.Language != "TypeScript 7" ||
		!slices.Equal(preset.Languages, []string{"typescript", "typescriptreact", "javascript", "javascriptreact"}) ||
		!maps.Equal(preset.FileTypes, wantFileTypes) ||
		!slices.Equal(preset.RootMarkers, []string{"tsconfig.json", "jsconfig.json", "package.json"}) ||
		preset.Homepage != "https://github.com/microsoft/typescript-go" {
		t.Errorf("unexpected tsgo preset: %+v", preset)
	}
}

func TestPresetsReturnIndependentData(t *testing.T) {
	want := slices.Clone(Presets("windows"))
	for i := range want {
		want[i].Command = slices.Clone(want[i].Command)
		want[i].ProbeCommand = slices.Clone(want[i].ProbeCommand)
		want[i].Languages = slices.Clone(want[i].Languages)
		want[i].RootMarkers = slices.Clone(want[i].RootMarkers)
		want[i].FileTypes = maps.Clone(want[i].FileTypes)
		want[i].InitOptions = slices.Clone(want[i].InitOptions)
		want[i].Settings = slices.Clone(want[i].Settings)
	}
	other := Presets("windows")
	for i := range other {
		other[i].Name = "mutated"
		clear(other[i].Command)
		clear(other[i].ProbeCommand)
		clear(other[i].Languages)
		clear(other[i].RootMarkers)
		clear(other[i].FileTypes)
		clear(other[i].InitOptions)
		clear(other[i].Settings)
	}
	if got := Presets("windows"); !reflect.DeepEqual(got, want) {
		t.Error("mutating one result changed the preset catalog")
	}
}
