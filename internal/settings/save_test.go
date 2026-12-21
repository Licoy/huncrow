package settings

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestSaveNewFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.jsonc")
	settings := Defaults()
	settings.EditorLineNumbers = false
	settings.GitAutoFetch = true
	settings.LSPServers["go"] = LSPServer{Command: []string{"gopls", "serve"}}
	settings.Theme = ThemeDark
	settings.WorkbenchTabsWrap = true
	saveAndCheck(t, path, settings, `{
  "editor.lineNumbers": false,
  "git.autofetch": true,
  "lsp.servers": {
    "go": [
      "gopls",
      "serve"
    ]
  },
  "workbench.theme": "dark",
  "workbench.tabsWrap": true
}
`)
	assertLoadedSettings(t, path, settings, nil)
}

func TestSaveThemeRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.jsonc")
	settings := Defaults()
	for _, step := range []struct {
		theme Theme
		want  string
	}{
		{ThemeSystem, "{}\n"},
		{ThemeLight, "{\n  \"workbench.theme\": \"light\"\n}\n"},
		{ThemeDark, "{\n  \"workbench.theme\": \"dark\"\n}\n"},
		{ThemeSystem, "{\n}\n"},
	} {
		settings.Theme = step.theme
		saveAndCheck(t, path, settings, step.want)
		assertLoadedSettings(t, path, settings, nil)
	}
}

func TestSaveWorkbenchTabsWrapRoundTrip(t *testing.T) {
	const source = `// Workbench settings
{
  "workbench.theme": "dark", // keep theme
  "editor.fontSize": 18 // keep font size
}
`
	path := writeSettings(t, source)
	settings := Defaults()
	settings.Theme = ThemeDark
	settings.EditorFontSize = 18
	settings.WorkbenchTabsWrap = true
	saveAndCheck(t, path, settings, `// Workbench settings
{
  "workbench.theme": "dark", // keep theme
  "editor.fontSize": 18, // keep font size
  "workbench.tabsWrap": true
}
`)
	assertLoadedSettings(t, path, settings, nil)
	settings.WorkbenchTabsWrap = false
	saveAndCheck(t, path, settings, source)
	assertLoadedSettings(t, path, settings, nil)
}

func TestFileIconThemeRoundTrip(t *testing.T) {
	path := writeSettings(t, `{"workbench.fileIconTheme":"invalid"}`)
	assertLoadedSettings(t, path, Defaults(), []string{"workbench.fileIconTheme"})
	s := Defaults()
	for _, value := range []string{FileIconCatppuccin, FileIconLucide, FileIconMaterial} {
		s.FileIconTheme = value
		if err := Save(path, s); err != nil {
			t.Fatal(err)
		}
		assertLoadedSettings(t, path, s, nil)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "workbench.fileIconTheme") {
		t.Errorf("reset kept the default folder icon setting: %s", data)
	}
}

func TestFileIconThemeReadsFolderSelection(t *testing.T) {
	path := writeSettings(t, `{"workbench.folderIconTheme":"catppuccin"}`)
	s := Defaults()
	s.FileIconTheme = FileIconCatppuccin
	assertLoadedSettings(t, path, s, nil)
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "workbench.folderIconTheme") || !strings.Contains(string(data), "workbench.fileIconTheme") {
		t.Fatalf("unified icon setting not persisted: %s", data)
	}
	assertLoadedSettings(t, path, s, nil)
	both := writeSettings(t, `{"workbench.fileIconTheme":"lucide","workbench.folderIconTheme":"catppuccin"}`)
	s.FileIconTheme = FileIconLucide
	assertLoadedSettings(t, both, s, nil)
}

func TestSaveWorkbenchRailIconSizeRoundTrip(t *testing.T) {
	const source = `// Workbench settings
{
  "workbench.tabsWrap": true // keep tabs
}
`
	path := writeSettings(t, source)
	settings := Defaults()
	settings.WorkbenchTabsWrap = true
	settings.WorkbenchRailIconSize = RailIconSizeLarge
	saveAndCheck(t, path, settings, `// Workbench settings
{
  "workbench.tabsWrap": true, // keep tabs
  "workbench.railIconSize": "large"
}
`)
	assertLoadedSettings(t, path, settings, nil)
	settings.WorkbenchRailIconSize = RailIconSizeMedium
	saveAndCheck(t, path, settings, `// Workbench settings
{
  "workbench.tabsWrap": true, // keep tabs
  "workbench.railIconSize": "medium"
}
`)
	assertLoadedSettings(t, path, settings, nil)
	settings.WorkbenchRailIconSize = RailIconSizeSmall
	saveAndCheck(t, path, settings, source)
	assertLoadedSettings(t, path, settings, nil)
}

func TestSaveWorkbenchLeftPanelStartupRoundTrip(t *testing.T) {
	const source = `// Workbench settings
{
  "workbench.tabsWrap": true // keep tabs
}
`
	path := writeSettings(t, source)
	settings := Defaults()
	settings.WorkbenchTabsWrap = true
	settings.WorkbenchLeftPanelStartup = LeftPanelStartupClosed
	saveAndCheck(t, path, settings, `// Workbench settings
{
  "workbench.tabsWrap": true, // keep tabs
  "workbench.leftPanelStartup": "closed"
}
`)
	assertLoadedSettings(t, path, settings, nil)
	settings.WorkbenchLeftPanelStartup = LeftPanelStartupOpen
	saveAndCheck(t, path, settings, `// Workbench settings
{
  "workbench.tabsWrap": true, // keep tabs
  "workbench.leftPanelStartup": "open"
}
`)
	assertLoadedSettings(t, path, settings, nil)
	settings.WorkbenchLeftPanelStartup = LeftPanelStartupRemember
	saveAndCheck(t, path, settings, source)
	assertLoadedSettings(t, path, settings, nil)
}

func TestSaveRecentProjectWindowRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.jsonc")
	s := Defaults()
	for _, step := range []struct {
		mode string
		want string
	}{
		{RecentProjectWindowAuto, "{}\n"},
		{RecentProjectWindowCurrent, "{\n  \"workbench.recentProjectWindow\": \"current\"\n}\n"},
		{RecentProjectWindowNew, "{\n  \"workbench.recentProjectWindow\": \"new\"\n}\n"},
		{RecentProjectWindowAuto, "{\n}\n"},
	} {
		s.WorkbenchRecentProjectWindow = step.mode
		saveAndCheck(t, path, s, step.want)
		assertLoadedSettings(t, path, s, nil)
	}
}

func TestSaveWorkbenchZoomAndFontRoundTrip(t *testing.T) {
	const source = `// Workbench settings
{
  "workbench.tabsWrap": true // keep tabs
}
`
	path := writeSettings(t, source)
	settings := Defaults()
	settings.WorkbenchTabsWrap = true
	settings.WorkbenchZoom = 125
	settings.WorkbenchFontFamily = "Inter"
	saveAndCheck(t, path, settings, `// Workbench settings
{
  "workbench.tabsWrap": true, // keep tabs
  "workbench.zoom": 125,
  "workbench.fontFamily": "Inter"
}
`)
	assertLoadedSettings(t, path, settings, nil)
	settings.WorkbenchZoom = DefaultWorkbenchZoom
	settings.WorkbenchFontFamily = ""
	saveAndCheck(t, path, settings, source)
	assertLoadedSettings(t, path, settings, nil)
}

func TestSaveWorkbenchKeymapRoundTrip(t *testing.T) {
	const source = `// Workbench settings
{
  "workbench.tabsWrap": true // keep tabs
}
`
	path := writeSettings(t, source)
	settings := Defaults()
	settings.WorkbenchTabsWrap = true
	settings.WorkbenchKeymap = "jetbrains"
	saveAndCheck(t, path, settings, `// Workbench settings
{
  "workbench.tabsWrap": true, // keep tabs
  "workbench.keymap": "jetbrains"
}
`)
	assertLoadedSettings(t, path, settings, nil)
	settings.WorkbenchKeymap = "vscode"
	saveAndCheck(t, path, settings, source)
	assertLoadedSettings(t, path, settings, nil)
}

func TestSaveAIPanelSideRoundTrip(t *testing.T) {
	const source = `// Workbench settings
{
  "workbench.tabsWrap": true // keep tabs
}
`

	path := writeSettings(t, source)
	settings := Defaults()
	settings.WorkbenchTabsWrap = true
	settings.AIPanelSide = "left"
	saveAndCheck(t, path, settings, `// Workbench settings
{
  "workbench.tabsWrap": true, // keep tabs
  "ai.panelSide": "left"
}
`)
	assertLoadedSettings(t, path, settings, nil)
	settings.AIPanelSide = "right"
	saveAndCheck(t, path, settings, source)
	assertLoadedSettings(t, path, settings, nil)
}

func TestSavePreservesCommentsAndUnknownKeys(t *testing.T) {
	path := writeSettings(t, `/* file note */
{
  /* theme */ "workbench.theme" : "light" /* theme suffix */,
  "editor.wordWrap": true, // remove this setting
  "external.option": {"x": [1, 2,],}, // preserve this setting
  "terminal.shell": "/bin/zsh" // shell note
  // closing note
}
`)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	settings := Defaults()
	settings.Theme = "dark"
	settings.TerminalShell = "/bin/zsh"
	settings.SearchUseIgnore = false
	settings.LSPEnabled = false
	saveAndCheck(t, path, settings, `/* file note */
{
  /* theme */ "workbench.theme" : "dark" /* theme suffix */,
  "external.option": {"x": [1, 2,],}, // preserve this setting
  "terminal.shell": "/bin/zsh", // shell note
  // closing note
  "search.useIgnoreFiles": false,
  "lsp.enabled": false
}
`)
	assertLoadedSettings(t, path, settings, []string{"external.option"})
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o640 {
			t.Errorf("Save changed existing permissions to %o", info.Mode().Perm())
		}
	}
}

func TestSaveCommaAndLineBoundaries(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
		change func(*Settings)
	}{
		{
			name:   "remove last entry without a trailing comma",
			source: "{\n  \"git.autofetch\": true, // keep\n  \"editor.wordWrap\": true\n}\n",
			want:   "{\n  \"git.autofetch\": true // keep\n}\n",
			change: func(s *Settings) { s.GitAutoFetch = true },
		},
		{
			name:   "remove last entry with a trailing comma",
			source: "{\n  \"git.autofetch\": true, // keep\n  \"editor.wordWrap\": true,\n}\n",
			want:   "{\n  \"git.autofetch\": true, // keep\n}\n",
			change: func(s *Settings) { s.GitAutoFetch = true },
		},
		{
			name:   "remove all entries and add a new entry",
			source: "{\n  // note\n  \"git.autofetch\": true,\n  \"editor.wordWrap\": true\n}\n",
			want:   "{\n  // note\n  \"editor.tabSize\": 8\n}\n",
			change: func(s *Settings) { s.EditorTabSize = 8 },
		},
		{
			name:   "delete manual default",
			source: "{\n  \"editor.tabSize\": 4,\n  // note\n}\n",
			want:   "{\n  // note\n}\n",
		},
		{
			name:   "separate line comma",
			source: "{\n  \"git.autofetch\": true\n  , // keep\n  \"editor.wordWrap\": true\n}\n",
			want:   "{\n   // keep\n  \"editor.wordWrap\": true\n}\n",
			change: func(s *Settings) { s.EditorWordWrap = true },
		},
		{
			name:   "compact object with inline comment",
			source: `{ /* before */ "workbench.theme": "dark" /* after */}`,
			want:   "{ /* before */ \"workbench.theme\": \"light\", /* after */\n  \"editor.wordWrap\": true\n}",
			change: func(s *Settings) { s.Theme, s.EditorWordWrap = "light", true },
		},
		{
			name:   "compact object with end offset shared by two insertions",
			source: `{"workbench.theme":"dark"}`,
			want:   "{\"workbench.theme\":\"dark\",\n  \"editor.wordWrap\": true\n}",
			change: func(s *Settings) { s.Theme, s.EditorWordWrap = "dark", true },
		},
		{
			name:   "empty object with CRLF and indentation",
			source: "{\r\n\t// note\r\n\t}\r\n",
			want:   "{\r\n\t// note\r\n  \"editor.tabSize\": 8\r\n\t}\r\n",
			change: func(s *Settings) { s.EditorTabSize = 8 },
		},
		{
			name:   "remove and append entries with CR line breaks",
			source: "{\r  // note\r  \"workbench.theme\": \"dark\"\r}\r",
			want:   "{\r  // note\r  \"editor.tabSize\": 8\r}\r",
			change: func(s *Settings) { s.EditorTabSize = 8 },
		},
		{
			name:   "append after trailing comma",
			source: "{\n  \"git.autofetch\": true,\n}\n",
			want:   "{\n  \"git.autofetch\": true,\n  \"lsp.enabled\": false,\n}\n",
			change: func(s *Settings) { s.GitAutoFetch, s.LSPEnabled = true, false },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := writeSettings(t, test.source)
			settings := Defaults()
			if test.change != nil {
				test.change(&settings)
			}
			saveAndCheck(t, path, settings, test.want)
			assertLoadedSettings(t, path, settings, nil)
		})
	}
}

func TestSaveMultilineValues(t *testing.T) {
	const source = `{
  "lsp.servers": {
    "ts": ["typescript-language-server"], // keep server note
    "go": ["gopls"],
  },
  "future.option": [ "preserved", ],
}
`
	path := writeSettings(t, source)
	settings := Defaults()
	settings.LSPServers["go"] = LSPServer{Command: []string{"gopls"}}
	settings.LSPServers["ts"] = LSPServer{Command: []string{"typescript-language-server"}}
	saveAndCheck(t, path, settings, source)
	settings.LSPServers = map[string]LSPServer{"go": {Command: []string{"gopls", "serve"}}}
	saveAndCheck(t, path, settings, `{
  "lsp.servers": {
     // keep server note
    "go": ["gopls","serve"],
  },
  "future.option": [ "preserved", ],
}
`)
	assertLoadedSettings(t, path, settings, []string{"future.option"})
}

func TestSaveRejectsMalformedDocument(t *testing.T) {
	const source = "{ invalid JSONC\n"
	path := writeSettings(t, source)
	settings := Defaults()
	settings.Locale = "en-US"
	settings.Theme = ThemeLight
	settings.WorkbenchTabsWrap = true
	if err := Save(path, settings); err == nil {
		t.Fatal("Save succeeded with a malformed source")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != source {
		t.Fatalf("malformed source changed to %q, error = %v", data, err)
	}
}

func TestSaveRemovalDoesNotExposeCommentedSettings(t *testing.T) {
	path := writeSettings(t, `{
  "editor.tabSize": 4, /* note
  "commented.option": true,
  // */
  "future.option": true,
  "workbench.theme": "dark"
}
`)
	settings := Defaults()
	settings.Theme = "dark"
	saveAndCheck(t, path, settings, "{\n   /* note\n  \"commented.option\": true,\n  // */\n  \"future.option\": true,\n  \"workbench.theme\": \"dark\"\n}\n")
	assertLoadedSettings(t, path, settings, []string{"future.option"})
}

func TestSaveValidatesValuesBeforeWriting(t *testing.T) {
	const source = "{\n  // note\n  \"workbench.theme\": \"dark\"\n}\n"
	path := writeSettings(t, source)
	tests := map[string]func(*Settings){
		"editor.tabSize":          func(s *Settings) { s.EditorTabSize = 30 },
		"editor.fontSize":         func(s *Settings) { s.EditorFontSize = float32(math.NaN()) },
		"workbench.theme":         func(s *Settings) { s.Theme = "pink" },
		"workbench.colorTheme":    func(s *Settings) { s.ColorTheme = " \t" },
		"workbench.fileIconTheme": func(s *Settings) { s.FileIconTheme = "invalid" },
		"workbench.railIconSize":  func(s *Settings) { s.WorkbenchRailIconSize = "huge" },
		"workbench.keymap":        func(s *Settings) { s.WorkbenchKeymap = "unknown" },
		"editor.selectionMode":    func(s *Settings) { s.EditorSelectionMode = "block" },
		"editor.wordWrapColumn":   func(s *Settings) { s.EditorWordWrapColumn = 20 },
		"editor.renderWhitespace": func(s *Settings) { s.EditorRenderWhitespace = "invalid" },
		"editor.cursorShape":      func(s *Settings) { s.EditorCursorShape = "beam" },
		"git.autofetchPeriod":     func(s *Settings) { s.GitAutoFetchPeriod = 59 },
		"git.updateMethod":        func(s *Settings) { s.GitUpdateMethod = "ff-only" },
		"git.submoduleUpdate":     func(s *Settings) { s.GitSubmoduleUpdate = "invalid" },
		"git.hostingKind":         func(s *Settings) { s.GitHostingKind["git.example"] = "unknown" },
		"terminal.env":            func(s *Settings) { s.TerminalEnv["BAD=NAME"] = "value" },
		"lsp.servers": func(s *Settings) {
			s.LSPServers["go"] = LSPServer{InitializationOptions: []byte(`{`)}
		},

		"git.repositoryScanMaxDepth":    func(s *Settings) { s.GitRepositoryScanMaxDepth = 9 },
		"ai.panelSide":                  func(s *Settings) { s.AIPanelSide = "bottom" },
		"workbench.leftPanelStartup":    func(s *Settings) { s.WorkbenchLeftPanelStartup = "hidden" },
		"workbench.recentProjectWindow": func(s *Settings) { s.WorkbenchRecentProjectWindow = "popup" },
	}
	for key, change := range tests {
		t.Run(key, func(t *testing.T) {
			settings := Defaults()
			change(&settings)
			if err := Save(path, settings); err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("Save error = %v, want error for %s", err, key)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != source {
				t.Fatalf("file changed after failed Save: %s, %v", data, err)
			}
		})
	}
}

func TestSaveNilCollections(t *testing.T) {
	settings := Defaults()
	settings.FilesExclude = nil
	settings.TerminalEnv = nil
	settings.LSPServers["go"] = LSPServer{}
	path := filepath.Join(t.TempDir(), "settings.jsonc")
	saveAndCheck(t, path, settings, "{\n  \"files.exclude\": [],\n  \"lsp.servers\": {\n    \"go\": {}\n  }\n}\n")
	if settings.FilesExclude != nil || settings.TerminalEnv != nil || settings.LSPServers["go"].Command != nil {
		t.Fatal("Save mutated input collections")
	}
	settings.FilesExclude = []string{}
	settings.TerminalEnv = map[string]string{}
	assertLoadedSettings(t, path, settings, nil)
}

func saveAndCheck(t *testing.T, path string, settings Settings, want string) {
	t.Helper()
	if err := Save(path, settings); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("Save wrote:\n%s\nwant:\n%s", data, want)
	}
}

func assertLoadedSettings(t *testing.T, path string, want Settings, warningKeys []string) {
	t.Helper()
	got, warnings, err := Load(path)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load = %+v, error = %v, want %+v", got, err, want)
	}
	if len(warnings) != len(warningKeys) {
		t.Fatalf("Load warnings = %v, want keys %v", warnings, warningKeys)
	}
	for i, key := range warningKeys {
		if warnings[i].Key != key {
			t.Errorf("warning %d = %+v, want key %s", i, warnings[i], key)
		}
	}
}
