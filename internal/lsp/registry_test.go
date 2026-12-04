package lsp

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestBuiltinRegistry(t *testing.T) {
	specs := Builtin()
	if len(specs) != 5 {
		t.Fatalf("Builtin returned %d specifications, want 5", len(specs))
	}
	wantCommands := [][]string{{"gopls"}, {"typescript-language-server", "--stdio"}, {"pyright-langserver", "--stdio"}, {"rust-analyzer"}, {"clangd"}}
	wantMarkers := [][]string{{"go.mod"}, {"package.json", "tsconfig.json"}, {"pyproject.toml", "setup.py"}, {"Cargo.toml"}, {"compile_commands.json", ".clangd"}}
	for i, s := range specs {
		if !slices.Equal(s.Command, wantCommands[i]) || !slices.Equal(s.RootMarkers, wantMarkers[i]) || !s.Builtin || s.Overridden || s.Source != SourcePath {
			t.Errorf("incomplete specification for %q: %+v", s.Name, s)
		}
		if s.Name != "clangd" && s.InstallHint == "" {
			t.Errorf("missing install hint for %q", s.Name)
		}
	}
	if hint := specs[1].InstallHint; hint != "npm install -g typescript@6 typescript-language-server" {
		t.Errorf("TypeScript install hint = %q", hint)
	}
	specs[0].Languages[0] = "modified"
	specs[0].FileTypes[".go"] = "modified"
	if current := Builtin()[0]; current.Languages[0] != "go" || current.FileTypes[".go"] != "go" {
		t.Fatal("Builtin shares mutable storage")
	}
}

func TestBuiltinClangdInstallHint(t *testing.T) {
	wantHints := map[string]string{
		"darwin":  "brew install llvm",
		"linux":   "sudo apt install clangd",
		"windows": "winget install LLVM.LLVM",
		"freebsd": "",
	}
	for _, goos := range slices.Sorted(maps.Keys(wantHints)) {
		t.Run(goos, func(t *testing.T) {
			if got, want := clangdInstallHint(goos), wantHints[goos]; got != want {
				t.Errorf("clangd install hint = %q, want %q", got, want)
			}
		})
	}
	want := wantHints[runtime.GOOS]
	specs := Builtin()
	i := slices.IndexFunc(specs, func(s ServerSpec) bool { return s.Name == "clangd" })
	if i < 0 || specs[i].InstallHint != want {
		t.Fatalf("Builtin clangd install hint must be %q on %s", want, runtime.GOOS)
	}
	m := NewManager(t.TempDir(), nil, nil)
	cleanupManager(t, m)
	statuses := m.Status()
	i = slices.IndexFunc(statuses, func(s ServerStatus) bool { return s.Name == "clangd" })
	if i < 0 || statuses[i].InstallHint != want {
		t.Errorf("default Manager clangd install hint must be %q on %s", want, runtime.GOOS)
	}
}

func TestSpecsOverridesAndCustomServers(t *testing.T) {
	user := map[string]settings.LSPServer{
		"go": {Command: []string{"ignored-alias"}},
		"gopls": {
			Command: []string{"custom-go", "serve"}, Languages: []string{"custom-go", "go"},
			RootMarkers: []string{"workspace"}, FileTypes: []string{".GSH", ".go"},
			InitializationOptions: json.RawMessage(`{"init":true}`), Settings: json.RawMessage(`{"go":null}`),
			Env: map[string]string{"Z": "last", "A": "first"}, Disabled: true,
		},
		"javascript": {Command: []string{"custom-ts", "--stdio"}, FileTypes: []string{".es"}},
		"zulu":       {Languages: []string{"custom-zulu"}, FileTypes: []string{"ZuluFile"}},
		"alpha":      {Command: []string{"alpha-server"}, FileTypes: []string{".alpha"}},
	}
	specs := Specs(user, "linux")
	var names []string
	for _, spec := range specs {
		names = append(names, spec.Name)
	}
	if want := []string{"gopls", "typescript-language-server", "pyright", "rust-analyzer", "clangd", "alpha", "zulu"}; !slices.Equal(names, want) {
		t.Fatalf("spec names = %v, want %v", names, want)
	}
	goServer := specs[0]
	if !goServer.Builtin || !goServer.Overridden || !goServer.Disabled || goServer.Source != SourceUser || !slices.Equal(goServer.Command, []string{"custom-go", "serve"}) ||
		!slices.Equal(goServer.Languages, []string{"custom-go", "go"}) || !slices.Equal(goServer.RootMarkers, []string{"workspace"}) ||
		!maps.Equal(goServer.FileTypes, map[string]string{".go": "go", ".gsh": "custom-go"}) ||
		!slices.Equal(goServer.Env, []string{"A=first", "Z=last"}) ||
		string(goServer.InitOptions) != `{"init":true}` || string(goServer.Settings) != `{"go":null}` {
		t.Errorf("unexpected gopls override: %+v", goServer)
	}
	tsServer := specs[1]
	if !tsServer.Builtin || !tsServer.Overridden || tsServer.Source != SourceUser || !slices.Equal(tsServer.Command, []string{"custom-ts", "--stdio"}) ||
		!slices.Equal(tsServer.RootMarkers, []string{"package.json", "tsconfig.json"}) ||
		tsServer.FileTypes[".es"] != "typescript" || tsServer.FileTypes[".js"] != "javascript" {
		t.Errorf("unexpected language ID override: %+v", tsServer)
	}
	if alpha := specs[5]; alpha.Builtin || alpha.Overridden || alpha.Source != SourceUser || !slices.Equal(alpha.Languages, []string{"alpha"}) || alpha.FileTypes[".alpha"] != "alpha" {
		t.Errorf("unexpected custom server: %+v", alpha)
	}
	if zulu := specs[6]; zulu.Builtin || zulu.Overridden || zulu.Source != SourcePath || len(zulu.Command) != 0 || zulu.FileTypes["ZuluFile"] != "custom-zulu" {
		t.Errorf("unexpected incomplete server: %+v", zulu)
	}
	entry := user["gopls"]
	entry.Command[0], entry.Languages[0], entry.RootMarkers[0], entry.FileTypes[0] = "edited", "edited", "edited", ".edited"
	entry.Env["A"] = "edited"
	clear(entry.InitializationOptions)
	clear(entry.Settings)
	if goServer.Command[0] != "custom-go" || goServer.Languages[0] != "custom-go" || goServer.RootMarkers[0] != "workspace" ||
		goServer.FileTypes[".gsh"] != "custom-go" || goServer.Env[0] != "A=first" ||
		string(goServer.InitOptions) != `{"init":true}` || string(goServer.Settings) != `{"go":null}` {
		t.Errorf("spec was changed by the caller's settings: %+v", goServer)
	}
}

func TestUseInstalled(t *testing.T) {
	specs := Specs(map[string]settings.LSPServer{
		"gopls":         {Command: []string{"custom-go", "serve"}},
		"rust-analyzer": {FileTypes: []string{".ron"}},
	}, "linux")
	installed := map[string][]string{
		"gopls":         {"/managed/gopls"},
		"rust-analyzer": {"/managed/rust-analyzer", "--arg"},
		"clangd":        {},
	}
	result := UseInstalled(specs, installed)
	if got := result[0]; got.Source != SourceUser || !slices.Equal(got.Command, []string{"custom-go", "serve"}) {
		t.Errorf("user command was overwritten: %+v", got)
	}
	if got := result[3]; got.Source != SourceInstalled || !slices.Equal(got.Command, installed["rust-analyzer"]) || got.FileTypes[".ron"] != "rust" {
		t.Errorf("installed rust-analyzer was not applied: %+v", got)
	}
	if got := result[4]; got.Source != SourcePath || !slices.Equal(got.Command, []string{"clangd"}) {
		t.Errorf("clangd PATH command was overwritten with an empty command: %+v", got)
	}
	installed["rust-analyzer"][0] = "changed"
	result[0].Command[0] = "changed"
	result[3].FileTypes[".ron"] = "changed"
	if result[3].Command[0] != "/managed/rust-analyzer" || specs[0].Command[0] != "custom-go" ||
		specs[3].Command[0] != "rust-analyzer" || specs[3].Source != SourcePath || specs[3].FileTypes[".ron"] != "rust" {
		t.Fatal("result shares mutable storage with the inputs")
	}
}

func TestLanguageForConfiguredMappings(t *testing.T) {
	specs := Specs(map[string]settings.LSPServer{
		"pyright": {FileTypes: []string{".GO"}},
		"alpha":   {FileTypes: []string{".lua", "Dockerfile", ".rs"}, Disabled: true},
		"zulu":    {FileTypes: []string{".LUA", "Build.Lua", ".md"}},
	}, "linux")
	for path, want := range map[string]string{
		"Dockerfile": "alpha", "dockerfile": "", "example.LUA": "alpha", "Build.Lua": "zulu", "build.lua": "alpha",
		"example.go": "python", "example.rs": "alpha", "example.md": "zulu", "example.test.ts": "typescript", "example": "",
	} {
		if got := LanguageFor(specs, filepath.Join("nested", path)); got != want {
			t.Errorf("LanguageFor(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestLanguageForPath(t *testing.T) {
	for ext, want := range map[string]string{
		".go": "go", ".ts": "typescript", ".mts": "typescript", ".cts": "typescript",
		".tsx": "typescriptreact", ".js": "javascript", ".jsx": "javascriptreact",
		".mjs": "javascript", ".cjs": "javascript", ".py": "python", ".rs": "rust", ".c": "c", ".h": "c",
		".cc": "cpp", ".cpp": "cpp", ".cxx": "cpp", ".hpp": "cpp", ".hh": "cpp", ".CPP": "cpp",
		".unhandled": "", "": "",
	} {
		if got := LanguageForPath(filepath.Join("nested", "example"+ext)); got != want {
			t.Errorf("extension %q: got %q, want %q", ext, got, want)
		}
	}
}

func TestSpecsMultiLanguageFileTypes(t *testing.T) {
	specs := Specs(map[string]settings.LSPServer{
		"typescript-language-server": {Disabled: true},
		"tsgo": {
			Command:   []string{"tsgo", "--lsp", "--stdio"},
			Languages: []string{"typescript", "typescriptreact", "javascript", "javascriptreact"},
			FileTypes: []string{".ts", ".mts", ".cts", ".TSX", ".js", ".mjs", ".cjs", ".JSX", ".es"},
		},
		"custom-cpp": {
			Command:   []string{"my-clangd"},
			Languages: []string{"cpp", "c"},
			FileTypes: []string{".c", ".h", ".cpp", ".ino"},
		},
		"web": {
			Command:   []string{"web-ls"},
			Languages: []string{"html", "css"},
			FileTypes: []string{".html", ".htm", ".css", ".tpl"},
		},
		"gopls": {
			Languages: []string{"custom-go"},
			FileTypes: []string{".go"},
		},
	}, "linux")
	byName := make(map[string]ServerSpec, len(specs))
	for _, spec := range specs {
		byName[spec.Name] = spec
	}

	wantTsgo := map[string]string{
		".ts": "typescript", ".mts": "typescript", ".cts": "typescript",
		".tsx": "typescriptreact",
		".js":  "javascript", ".mjs": "javascript", ".cjs": "javascript",
		".jsx": "javascriptreact",
		".es":  "typescript",
	}
	if got := byName["tsgo"].FileTypes; !maps.Equal(got, wantTsgo) {
		t.Errorf("tsgo FileTypes = %v, want %v", got, wantTsgo)
	}
	for file, want := range map[string]string{
		"index.ts": "typescript", "mod.mts": "typescript", "cjs.cts": "typescript",
		"App.tsx": "typescriptreact", "index.js": "javascript", "mod.mjs": "javascript",
		"cjs.cjs": "javascript", "App.jsx": "javascriptreact", "legacy.es": "typescript",
	} {
		if got := LanguageFor(specs, filepath.Join("src", file)); got != want {
			t.Errorf("LanguageFor(%q) = %q, want %q", file, got, want)
		}
	}

	wantCPP := map[string]string{".c": "c", ".h": "c", ".cpp": "cpp", ".ino": "cpp"}
	if got := byName["custom-cpp"].FileTypes; !maps.Equal(got, wantCPP) {
		t.Errorf("custom-cpp FileTypes = %v, want %v", got, wantCPP)
	}

	wantWeb := map[string]string{".html": "html", ".htm": "html", ".css": "css", ".tpl": "html"}
	if got := byName["web"].FileTypes; !maps.Equal(got, wantWeb) {
		t.Errorf("web FileTypes = %v, want %v", got, wantWeb)
	}

	// Single-language override must still remap known extensions to that language.
	if got := byName["gopls"].FileTypes[".go"]; got != "custom-go" {
		t.Errorf("single-language gopls .go = %q, want custom-go", got)
	}

	// Overriding FileTypes on a multi-language built-in server preserves existing language mappings.
	builtinOverride := Specs(map[string]settings.LSPServer{
		"typescript-language-server": {
			FileTypes: []string{".ts", ".tsx", ".js", ".jsx", ".es"},
		},
	}, "linux")
	tsSpec := builtinOverride[slices.IndexFunc(builtinOverride, func(s ServerSpec) bool {
		return s.Name == "typescript-language-server"
	})]
	for ext, want := range map[string]string{
		".ts": "typescript", ".tsx": "typescriptreact",
		".js": "javascript", ".jsx": "javascriptreact",
		".es": "typescript",
	} {
		if got := tsSpec.FileTypes[ext]; got != want {
			t.Errorf("builtin override FileTypes[%q] = %q, want %q", ext, got, want)
		}
	}
}
