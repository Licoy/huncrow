package lsp

import (
	"encoding/json"
	"slices"
	"strings"
)

// Preset describes a non-builtin language server that the user can install
// and add to their settings. Synchronize shared access to the mutable fields.
type Preset struct {
	ID          string // Stable preset identifier.
	Language    string // Display name of the language.
	Name        string // Server key in lsp.servers.
	Command     []string
	Languages   []string
	FileTypes   map[string]string
	RootMarkers []string
	// InitOptions may contain ${workspaceFolder}, which is replaced with the
	// open workspace root when the server starts.
	InitOptions json.RawMessage
	Settings    json.RawMessage // Overlay on the workspace configuration.
	InstallHint string
	Homepage    string
}

type presetEntry struct {
	Preset
	macOS, linux, windows string
	macOSCommand          []string
	windowsCommand        []string
}

// Presets returns independent presets for goos, sorted by Language.
func Presets(goos string) []Preset {
	entries := presetCatalog()
	presets := make([]Preset, 0, len(entries))
	for _, entry := range entries {
		preset := entry.forGOOS(goos)
		preset.InitOptions = slices.Clone(preset.InitOptions)
		preset.Settings = slices.Clone(preset.Settings)
		presets = append(presets, preset)
	}
	return presets
}

func (entry presetEntry) forGOOS(goos string) Preset {
	preset := entry.Preset
	preset.Name = preset.ID
	switch goos {
	case "darwin":
		preset.InstallHint = entry.macOS
		if len(entry.macOSCommand) != 0 {
			preset.Command = entry.macOSCommand
		}
	case "linux":
		preset.InstallHint = entry.linux
	case "windows":
		preset.InstallHint = entry.windows
		if len(entry.windowsCommand) != 0 {
			preset.Command = entry.windowsCommand
		}
	}
	return preset
}

const presetBatchShellPrefix = "NoDefaultCurrentDirectoryInExePath=1&"

// cmd.exe can run batch shims. Set its executable lookup to PATH only so
// a workspace file cannot shadow the installed launcher.
func presetBatchCommand(launcher string, args ...string) []string {
	return append([]string{"cmd.exe", "/d", "/v:off", "/c", "set", presetBatchShellPrefix + launcher}, args...)
}

// presetBatchLauncher returns the command inside a presetBatchCommand
// wrapper. cmd.exe itself always resolves on Windows, so availability must
// probe the wrapped launcher instead.
func presetBatchLauncher(command []string) []string {
	if len(command) < 6 || command[0] != "cmd.exe" || command[4] != "set" {
		return nil
	}
	launcher, ok := strings.CutPrefix(command[5], presetBatchShellPrefix)
	if !ok || launcher == "" {
		return nil
	}
	return append([]string{launcher}, command[6:]...)
}

// presetIndex looks presets up by ID without cloning the catalog. Its values
// share catalog storage and must not be mutated.
var presetIndex = func() map[string]presetEntry {
	entries := presetCatalog()
	index := make(map[string]presetEntry, len(entries))
	for _, entry := range entries {
		index[entry.ID] = entry
	}
	return index
}()

// presetByName returns the preset for goos and the command to probe for its
// availability, which differs from Command on Windows batch wrappers. The
// preset shares catalog storage and must not be mutated.
func presetByName(name, goos string) (Preset, []string, bool) {
	entry, ok := presetIndex[name]
	if !ok {
		return Preset{}, nil, false
	}
	var probe []string
	if goos == "windows" && len(entry.windowsCommand) != 0 {
		probe = presetBatchLauncher(entry.windowsCommand)
	}
	return entry.forGOOS(goos), probe, true
}

// Keep the catalog in Language order. Each call owns all slices and maps.
func presetCatalog() []presetEntry {
	const (
		vscodeURL  = "https://github.com/hrsh7th/vscode-langservers-extracted"
		vscodeBrew = "brew install vscode-langservers-extracted"
		vscodeNPM  = "npm install -g vscode-langservers-extracted"
		csharpTool = "dotnet tool install --global csharp-ls"
		tsgoNPM    = "npm install -g @typescript/native-preview"
	)
	return []presetEntry{
		{
			Preset: Preset{
				ID: "astro-language-server", Language: "Astro",
				Command: []string{"astro-ls", "--stdio"}, Languages: []string{"astro"},
				FileTypes: map[string]string{".astro": "astro"},
				RootMarkers: []string{
					"astro.config.mjs", "astro.config.ts", "astro.config.js", "astro.config.cjs",
					"package.json", "tsconfig.json", "jsconfig.json",
				},
				// The server refuses to initialize without a TypeScript
				// library, and only type-checks when validation is enabled.
				InitOptions: json.RawMessage(`{"typescript":{"tsdk":"${workspaceFolder}/node_modules/typescript/lib"}}`),
				Settings:    json.RawMessage(`{"typescript":{"validate":{"enable":true}}}`),
				Homepage:    "https://github.com/withastro/language-tools",
			},
			macOS: "npm install -g @astrojs/language-server", linux: "npm install -g @astrojs/language-server", windows: "npm install -g @astrojs/language-server",
			windowsCommand: presetBatchCommand("astro-ls.cmd", "--stdio"),
		},
		{
			Preset: Preset{
				ID: "bash-language-server", Language: "Bash",
				Command: []string{"bash-language-server", "start"}, Languages: []string{"shellscript"},
				FileTypes: map[string]string{".sh": "shellscript", ".bash": "shellscript", ".bashrc": "shellscript", ".bash_profile": "shellscript"},
				Homepage:  "https://github.com/bash-lsp/bash-language-server",
			},
			macOS: "brew install bash-language-server", linux: "npm install -g bash-language-server", windows: "npm install -g bash-language-server",
			windowsCommand: presetBatchCommand("bash-language-server.cmd", "start"),
		},
		{
			Preset: Preset{
				ID: "csharp-ls", Language: "C#",
				Command: []string{"csharp-ls"}, Languages: []string{"csharp"},
				FileTypes:   map[string]string{".cs": "csharp"},
				RootMarkers: []string{"Directory.Build.props", "global.json"},
				Homepage:    "https://github.com/razzmatazz/csharp-language-server",
			},
			macOS: csharpTool, linux: csharpTool, windows: csharpTool,
		},
		{
			Preset: Preset{
				ID: "vscode-css-language-server", Language: "CSS",
				Command: []string{"vscode-css-language-server", "--stdio"}, Languages: []string{"css"},
				FileTypes: map[string]string{".css": "css"}, Homepage: vscodeURL,
			},
			macOS: vscodeBrew, linux: vscodeNPM, windows: vscodeNPM,
			windowsCommand: presetBatchCommand("vscode-css-language-server.cmd", "--stdio"),
		},
		{
			Preset: Preset{
				ID: "dart", Language: "Dart",
				Command: []string{"dart", "language-server", "--protocol=lsp"}, Languages: []string{"dart"},
				FileTypes:   map[string]string{".dart": "dart"},
				RootMarkers: []string{"pubspec.yaml"},
				Homepage:    "https://dart.dev/get-dart",
			},
			macOS: "brew tap dart-lang/dart && brew trust dart-lang/dart && brew install dart",
			linux: "sudo apt-get install dart", windows: "winget install --id=Google.DartSDK -e",
		},
		{
			Preset: Preset{
				ID: "docker-langserver", Language: "Dockerfile",
				Command: []string{"docker-langserver", "--stdio"}, Languages: []string{"dockerfile"},
				FileTypes: map[string]string{"Dockerfile": "dockerfile", "Containerfile": "dockerfile", ".dockerfile": "dockerfile", ".containerfile": "dockerfile"},
				Homepage:  "https://github.com/rcjsuen/dockerfile-language-server",
			},
			macOS: "brew install dockerfile-language-server", linux: "npm install -g dockerfile-language-server-nodejs", windows: "npm install -g dockerfile-language-server-nodejs",
			windowsCommand: presetBatchCommand("docker-langserver.cmd", "--stdio"),
		},
		{
			Preset: Preset{
				ID: "elixir-ls", Language: "Elixir",
				Command: []string{"elixir-ls"}, Languages: []string{"elixir"},
				FileTypes:   map[string]string{".ex": "elixir", ".exs": "elixir"},
				RootMarkers: []string{"mix.exs"},
				Homepage:    "https://github.com/elixir-lsp/elixir-ls#standalone-lsp-clients",
			},
			macOS: "brew install elixir-ls", linux: "brew install elixir-ls",
			windowsCommand: presetBatchCommand("language_server.bat"),
		},
		{
			Preset: Preset{
				ID: "vscode-html-language-server", Language: "HTML",
				Command: []string{"vscode-html-language-server", "--stdio"}, Languages: []string{"html"},
				FileTypes: map[string]string{".html": "html", ".htm": "html"}, Homepage: vscodeURL,
			},
			macOS: vscodeBrew, linux: vscodeNPM, windows: vscodeNPM,
			windowsCommand: presetBatchCommand("vscode-html-language-server.cmd", "--stdio"),
		},
		{
			Preset: Preset{
				ID: "haskell-language-server", Language: "Haskell",
				Command: []string{"haskell-language-server-wrapper", "--lsp"}, Languages: []string{"haskell"},
				FileTypes:   map[string]string{".hs": "haskell"},
				RootMarkers: []string{"hie.yaml", "cabal.project", "stack.yaml"},
				Homepage:    "https://haskell-language-server.readthedocs.io/en/latest/installation.html",
			},
			macOS: "brew install haskell-language-server", linux: "ghcup install hls", windows: "ghcup install hls",
		},
		{
			Preset: Preset{
				ID: "vscode-json-language-server", Language: "JSON",
				Command: []string{"vscode-json-language-server", "--stdio"}, Languages: []string{"json"},
				FileTypes: map[string]string{".json": "json"}, Homepage: vscodeURL,
			},
			macOS: vscodeBrew, linux: vscodeNPM, windows: vscodeNPM,
			windowsCommand: presetBatchCommand("vscode-json-language-server.cmd", "--stdio"),
		},
		{
			Preset: Preset{
				ID: "jdtls", Language: "Java",
				Command: []string{"jdtls"}, Languages: []string{"java"},
				FileTypes:   map[string]string{".java": "java"},
				RootMarkers: []string{"pom.xml", "settings.gradle", "settings.gradle.kts", "build.gradle", "build.gradle.kts"},
				Homepage:    "https://github.com/eclipse-jdtls/eclipse.jdt.ls#installation",
			},
			macOS: "brew install jdtls", linux: "brew install jdtls", windows: "scoop install python jdtls",
		},
		{
			Preset: Preset{
				ID: "kotlin-lsp", Language: "Kotlin",
				Command: []string{"kotlin-lsp", "--stdio"}, Languages: []string{"kotlin"},
				FileTypes:   map[string]string{".kt": "kotlin", ".kts": "kotlin"},
				RootMarkers: []string{"settings.gradle", "settings.gradle.kts", "pom.xml", "build.gradle", "build.gradle.kts", "workspace.json"},
				Homepage:    "https://github.com/Kotlin/kotlin-lsp#install-kotlin-lsp-cli",
			},
			macOS: "brew install JetBrains/utils/kotlin-lsp", windows: "scoop install kotlin-lsp",
		},
		{
			Preset: Preset{
				ID: "lua-language-server", Language: "Lua",
				Command: []string{"lua-language-server"}, Languages: []string{"lua"},
				FileTypes:   map[string]string{".lua": "lua"},
				RootMarkers: []string{".luarc.json", ".luarc.jsonc"},
				Homepage:    "https://github.com/LuaLS/lua-language-server#install",
			},
			macOS: "brew install lua-language-server", linux: "brew install lua-language-server", windows: "scoop install lua-language-server",
		},
		{
			Preset: Preset{
				ID: "marksman", Language: "Markdown",
				Command: []string{"marksman", "server"}, Languages: []string{"markdown"},
				FileTypes:   map[string]string{".md": "markdown", ".markdown": "markdown"},
				RootMarkers: []string{".marksman.toml"},
				Homepage:    "https://github.com/artempyanykh/marksman/blob/main/docs/install.md",
			},
			macOS: "brew install marksman", linux: "sudo snap install marksman", windows: "scoop install marksman",
		},
		{
			Preset: Preset{
				ID: "ocamllsp", Language: "OCaml",
				Command: []string{"ocamllsp"}, Languages: []string{"ocaml"},
				FileTypes:   map[string]string{".ml": "ocaml", ".mli": "ocaml"},
				RootMarkers: []string{"dune-project", "dune-workspace"},
				Homepage:    "https://github.com/ocaml/ocaml-lsp#installation",
			},
			macOS: "opam install ocaml-lsp-server", linux: "opam install ocaml-lsp-server", windows: "opam install ocaml-lsp-server",
		},
		{
			Preset: Preset{
				ID: "intelephense", Language: "PHP",
				Command: []string{"intelephense", "--stdio"}, Languages: []string{"php"},
				FileTypes:   map[string]string{".php": "php", ".phtml": "php"},
				RootMarkers: []string{"composer.json"},
				Homepage:    "https://intelephense.com/docs",
			},
			macOS: "npm install -g intelephense", linux: "npm install -g intelephense", windows: "npm install -g intelephense",
			windowsCommand: presetBatchCommand("intelephense.cmd", "--stdio"),
		},
		{
			Preset: Preset{
				ID: "ruby-lsp", Language: "Ruby",
				Command: []string{"ruby-lsp"}, Languages: []string{"ruby"},
				FileTypes:   map[string]string{".rb": "ruby", ".gemspec": "ruby", "Gemfile": "ruby", "Rakefile": "ruby"},
				RootMarkers: []string{"Gemfile"},
				Homepage:    "https://shopify.github.io/ruby-lsp/editors.html",
			},
			macOS: "brew install ruby-lsp", linux: "gem install ruby-lsp", windows: "gem install ruby-lsp",
			windowsCommand: presetBatchCommand("ruby-lsp.bat"),
		},
		{
			Preset: Preset{
				ID: "metals", Language: "Scala",
				Command: []string{"metals"}, Languages: []string{"scala"},
				FileTypes:   map[string]string{".scala": "scala", ".sc": "scala"},
				RootMarkers: []string{"build.sbt", "build.sc", "build.mill", "project.scala", "pom.xml"},
				Homepage:    "https://scalameta.org/metals/docs/integrations/new-editor/",
			},
			macOS: "brew install metals", linux: "cs install metals", windows: "cs install metals",
			windowsCommand: presetBatchCommand("metals"),
		},
		{
			Preset: Preset{
				ID: "svelte-language-server", Language: "Svelte",
				Command: []string{"svelteserver", "--stdio"}, Languages: []string{"svelte"},
				FileTypes:   map[string]string{".svelte": "svelte"},
				RootMarkers: []string{"svelte.config.js", "package.json"},
				Homepage:    "https://github.com/sveltejs/language-tools/tree/master/packages/language-server",
			},
			macOS: "npm install -g svelte-language-server", linux: "npm install -g svelte-language-server", windows: "npm install -g svelte-language-server",
			windowsCommand: presetBatchCommand("svelteserver.cmd", "--stdio"),
		},
		{
			Preset: Preset{
				ID: "sourcekit-lsp", Language: "Swift",
				Command: []string{"sourcekit-lsp"}, Languages: []string{"swift"},
				FileTypes:   map[string]string{".swift": "swift"},
				RootMarkers: []string{"Package.swift", "compile_commands.json"},
				Homepage:    "https://www.swift.org/install/",
			},
			macOS: "xcode-select --install", linux: "swiftly install latest", windows: "winget install --id Swift.Toolchain -e --source winget",
			macOSCommand: []string{"xcrun", "sourcekit-lsp"},
		},
		{
			Preset: Preset{
				ID: "taplo", Language: "TOML",
				Command: []string{"taplo", "lsp", "stdio"}, Languages: []string{"toml"},
				FileTypes:   map[string]string{".toml": "toml"},
				RootMarkers: []string{".taplo.toml", "taplo.toml"},
				Homepage:    "https://taplo.tamasfe.dev/cli/usage/language-server.html",
			},
			macOS: "brew install taplo", linux: "cargo install taplo-cli --locked --features lsp", windows: "scoop install taplo",
		},
		{
			Preset: Preset{
				ID: "terraform-ls", Language: "Terraform",
				Command: []string{"terraform-ls", "serve"}, Languages: []string{"terraform"},
				// .tfvars requires a different language ID, which the custom settings cannot map.
				FileTypes:   map[string]string{".tf": "terraform"},
				RootMarkers: []string{".terraform", ".terraform.lock.hcl"},
				Homepage:    "https://github.com/hashicorp/terraform-ls/blob/main/docs/installation.md",
			},
			macOS: "brew install hashicorp/tap/terraform-ls", linux: "sudo apt install terraform-ls", windows: "scoop install terraform-ls",
		},
		{
			Preset: Preset{
				ID: "tsgo", Language: "TypeScript 7",
				Command:   []string{"tsgo", "--lsp", "--stdio"},
				Languages: []string{"typescript", "typescriptreact", "javascript", "javascriptreact"},
				FileTypes: map[string]string{
					".ts": "typescript", ".mts": "typescript", ".cts": "typescript",
					".tsx": "typescriptreact",
					".js":  "javascript", ".mjs": "javascript", ".cjs": "javascript",
					".jsx": "javascriptreact",
				},
				RootMarkers: []string{"tsconfig.json", "jsconfig.json", "package.json"},
				Homepage:    "https://github.com/microsoft/typescript-go",
			},
			macOS: tsgoNPM, linux: tsgoNPM, windows: tsgoNPM,
			windowsCommand: presetBatchCommand("tsgo.cmd", "--lsp", "--stdio"),
		},
		{
			Preset: Preset{
				ID: "vue-language-server", Language: "Vue",
				Command: []string{"vue-language-server", "--stdio"}, Languages: []string{"vue"},
				FileTypes:   map[string]string{".vue": "vue"},
				RootMarkers: []string{"package.json", "tsconfig.json"},
				Homepage:    "https://github.com/vuejs/language-tools/wiki/Neovim",
			},
			macOS: "brew install vue-language-server", linux: "npm install -g @vue/language-server", windows: "npm install -g @vue/language-server",
			windowsCommand: presetBatchCommand("vue-language-server.cmd", "--stdio"),
		},
		{
			Preset: Preset{
				ID: "yaml-language-server", Language: "YAML",
				Command: []string{"yaml-language-server", "--stdio"}, Languages: []string{"yaml"},
				FileTypes:   map[string]string{".yaml": "yaml", ".yml": "yaml"},
				RootMarkers: []string{".yamllint"},
				Homepage:    "https://github.com/redhat-developer/yaml-language-server#building-a-custom-integration",
			},
			macOS: "brew install yaml-language-server", linux: "npm install -g yaml-language-server", windows: "npm install -g yaml-language-server",
			windowsCommand: presetBatchCommand("yaml-language-server.cmd", "--stdio"),
		},
		{
			Preset: Preset{
				ID: "zls", Language: "Zig",
				Command: []string{"zls"}, Languages: []string{"zig"},
				FileTypes:   map[string]string{".zig": "zig", ".zon": "zig"},
				RootMarkers: []string{"build.zig", "build.zig.zon"},
				Homepage:    "https://zigtools.org/zls/install/",
			},
			macOS: "brew install zls", linux: "brew install zls", windows: "scoop install zls",
		},
	}
}
