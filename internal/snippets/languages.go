package snippets

import (
	"cmp"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// Language identifies a language by its snippet scope ID and display name.
type Language struct{ ID, Name string }

var languageDefinitions = []struct {
	Language
	patterns string
}{
	{Language{"arkts", "ArkTS"}, ".ets"},
	{Language{"astro", "Astro"}, ".astro"},
	{Language{"bat", "Batch"}, ".bat .cmd"},
	{Language{"c", "C"}, ".c .h"},
	{Language{"cpp", "C++"}, ".cc .cpp .cxx .hpp .hh .hxx .inl .ipp"},
	{Language{"csharp", "C#"}, ".cs .csx"},
	{Language{"clojure", "Clojure"}, ".clj .cljs .cljc .edn"},
	{Language{"css", "CSS"}, ".css"},
	{Language{"dart", "Dart"}, ".dart"},
	{Language{"dockerfile", "Dockerfile"}, "dockerfile containerfile .dockerfile .containerfile"},
	{Language{"elixir", "Elixir"}, ".ex .exs"},
	{Language{"erlang", "Erlang"}, ".erl .hrl"},
	{Language{"go", "Go"}, ".go"},
	{Language{"haskell", "Haskell"}, ".hs .lhs"},
	{Language{"html", "HTML"}, ".html .htm .xhtml"},
	{Language{"java", "Java"}, ".java"},
	{Language{"javascript", "JavaScript"}, ".js .mjs .cjs"},
	{Language{"javascriptreact", "JavaScript React"}, ".jsx"},
	{Language{"json", "JSON"}, ".json"},
	{Language{"jsonc", "JSON with Comments"}, ".jsonc"},
	{Language{"kotlin", "Kotlin"}, ".kt .kts"},
	{Language{"less", "Less"}, ".less"},
	{Language{"lua", "Lua"}, ".lua"},
	{Language{"makefile", "Makefile"}, "makefile gnumakefile ocamlmakefile .mk .mak"},
	{Language{"markdown", "Markdown"}, ".md .markdown"},
	{Language{"objective-c", "Objective-C"}, ".m"},
	{Language{"objective-cpp", "Objective-C++"}, ".mm"},
	{Language{"ocaml", "OCaml"}, ".ml .mli"},
	{Language{"perl", "Perl"}, ".pl .pm .pod"},
	{Language{"php", "PHP"}, ".php .phtml"},
	{Language{"plaintext", "Plain Text"}, ".txt"},
	{Language{"powershell", "PowerShell"}, ".ps1 .psm1 .psd1"},
	{Language{"python", "Python"}, ".py .pyi .pyw"},
	{Language{"r", "R"}, ".r"},
	{Language{"ruby", "Ruby"}, ".rb .gemspec gemfile rakefile"},
	{Language{"rust", "Rust"}, ".rs"},
	{Language{"scala", "Scala"}, ".scala .sc"},
	{Language{"scss", "SCSS"}, ".scss"},
	{Language{"shell", "Shell (Huncrow)"}, ""},
	{Language{"shellscript", "Shell Script"}, ".sh .bash .bashrc .bash_profile .profile .zsh .zshrc"},
	{Language{"snippets", "Code Snippets"}, ".code-snippets"},
	{Language{"sql", "SQL"}, ".sql"},
	{Language{"svelte", "Svelte"}, ".svelte"},
	{Language{"swift", "Swift"}, ".swift"},
	{Language{"terraform", "Terraform"}, ".tf"},
	{Language{"toml", "TOML"}, ".toml"},
	{Language{"typescript", "TypeScript"}, ".ts .mts .cts"},
	{Language{"typescriptreact", "TypeScript React"}, ".tsx"},
	{Language{"vue", "Vue"}, ".vue"},
	{Language{"xml", "XML"}, ".xml .xsd .svg"},
	{Language{"xsl", "XSL"}, ".xsl .xslt"},
	{Language{"yaml", "YAML"}, ".yaml .yml"},
	{Language{"zig", "Zig"}, ".zig .zon"},
}

var languages, languagesByFile = languageCatalog()

func languageCatalog() ([]Language, map[string]string) {
	langs := make([]Language, 0, len(languageDefinitions))
	byFile := make(map[string]string)
	for _, def := range languageDefinitions {
		langs = append(langs, def.Language)
		for _, pattern := range strings.Fields(def.patterns) {
			byFile[pattern] = def.ID
		}
	}
	slices.SortFunc(langs, func(a, b Language) int { return cmp.Compare(a.Name, b.Name) })
	return langs, byFile
}

// Languages returns independent language IDs and display names sorted by name.
func Languages() []Language { return slices.Clone(languages) }

// LanguageForPath finds a snippet scope ID by file name or extension using the
// host's local path style.
func LanguageForPath(path string) string {
	return LanguageForPathWithStyle(path, fsutil.LocalStyle())
}

// LanguageForPathWithStyle finds a snippet scope ID by file name or extension
// using style (zero value defaults to fsutil.LocalStyle()).
func LanguageForPathWithStyle(path string, style fsutil.PathStyle) string {
	base := strings.ToLower(style.Base(path))
	return cmp.Or(languagesByFile[base], languagesByFile[style.Ext(base)])
}
