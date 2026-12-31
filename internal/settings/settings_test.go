package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestDefaultsAndKeys(t *testing.T) {
	keys := Keys()
	want := []string{
		`workbench.locale=""`, `workbench.theme="system"`, `workbench.fileIconTheme="material"`, `workbench.colorTheme="huncrow"`,
		`workbench.colorCustomizations={}`,
		`workbench.background.image=""`, `workbench.background.fit="cover"`, `workbench.background.blur=0`,
		`workbench.background.translucent=false`, `workbench.background.chromeOpacity=70`, `workbench.background.contentOpacity=80`,
		`workbench.tabsWrap=false`, `workbench.enablePreview=true`, `workbench.railIconSize="small"`,
		`workbench.leftPanelStartup="remember"`, `workbench.recentProjectWindow="auto"`,
		`workbench.zoom=100`, `workbench.fontFamily=""`, `workbench.keymap="vscode"`,
		`editor.fontSize=13`, `editor.fontFamily=""`, `editor.tabSize=4`, `editor.insertSpaces=true`,
		`editor.detectIndentation=true`, `editor.wordWrap=false`, `editor.vimMode=false`, `editor.vimMappings=[]`,
		`editor.lineNumbers=true`, `editor.selectionMode="line"`, `editor.wordWrapColumn=0`,
		`editor.renderWhitespace="selection"`, `editor.cursorShape="bar"`, `editor.indentGuides=true`, `editor.scrollPastEnd=true`,
		`editor.semanticHighlighting=true`, `editor.minimap=true`, `editor.diffOverview=true`, `editor.mouseWheelZoom=true`,
		`editor.formatOnSave=false`, `editor.builtinSnippets=true`,
		`markdown.openMode="edit"`, `markdown.openOutlineByDefault=false`,
		`markdown.previewWidthMode="auto"`, `markdown.previewWidth=960`, `markdown.remoteImages="all"`,
		`format.formatters={}`, `format.default={}`,
		`files.encoding="utf-8"`, `files.eol="auto"`, `files.trimTrailingWhitespace=false`,
		`files.insertFinalNewline=false`, `files.autoSave="off"`, `files.autoSaveDelay=1000`,
		`files.exclude=[".git",".svn",".hg",".DS_Store","Thumbs.db"]`, `search.exclude=["**/node_modules","**/dist","**/build"]`,
		`search.useIgnoreFiles=true`, `git.path=""`, `git.autofetch=false`, `git.autofetchPeriod=180`,
		`git.repositoryScanMaxDepth=1`, `git.detectSubmodules=true`, `git.ignoredRepositories=[]`,
		`git.updateMethod="merge"`, `git.syncBranchOperations=true`, `git.submoduleUpdate="prompt"`,
		`git.autoStash=true`, `git.confirmForcePush=true`, `git.signoff=false`,
		`git.commitSign=false`, `git.blameInline=true`, `git.stageCheckboxes=false`, `git.hostingKind={}`,
		`git.commitMessagePrompt=""`, `git.commitMessageIncludeHistory=true`, `terminal.shell=""`,
		`terminal.fontSize=13`, `terminal.env={}`,
		`network.proxy={"mode":"system","host":"127.0.0.1","port":7894,"auth":false,"username":"","noProxy":["localhost","127.0.0.1","::1"],"testURL":"https://github.com","terminal":false}`,
		`lsp.servers={}`, `lsp.enabled=true`, `python.runWorkingDirectory="workspaceRoot"`,
		`ai.enabled=true`, `ai.includeEditorContext=true`, `ai.defaultAgent=""`, `ai.agents={}`,
		`ai.providers={}`, `ai.commitMessage={"backend":"acp"}`,
		`update.autoCheck=true`, `update.checkInterval="6h"`,
		`ai.panelSide="right"`,
		`remote.ssh.path=""`, `remote.ssh.configFile=""`,
		`remote.ssh.connectTimeout=15`, `remote.ssh.keepAliveInterval=15`,
		`remote.ssh.serverInstallMode="localUpload"`, `remote.ssh.serverDownloadURL=""`,
		`remote.ssh.daemonIdleTimeout=30`, `remote.ssh.hostAuth={}`,
	}
	enums := map[string][]string{
		"workbench.background.fit":      {"cover", "contain"},
		"workbench.theme":               {"system", "light", "dark"},
		"workbench.fileIconTheme":       {"material", "catppuccin", "lucide"},
		"workbench.railIconSize":        {"small", "medium", "large"},
		"workbench.leftPanelStartup":    {"remember", "open", "closed"},
		"workbench.recentProjectWindow": {"auto", "current", "new"},
		"workbench.keymap":              {"vscode", "jetbrains"},

		"editor.selectionMode":         {"line", "column"},
		"editor.renderWhitespace":      {"selection", "none", "all", "trailing", "boundary"},
		"editor.cursorShape":           {"bar", "block", "underline"},
		"markdown.openMode":            {"edit", "preview", "split"},
		"markdown.previewWidthMode":    {"auto", "full", "custom"},
		"markdown.remoteImages":        {"all", "https", "off"},
		"files.encoding":               {"utf-8", "utf-8-bom", "utf-16le", "utf-16be", "gbk", "gb18030", "big5", "shift_jis", "latin1"},
		"files.eol":                    {"auto", "lf", "crlf"},
		"files.autoSave":               {"off", "afterDelay", "onFocusChange"},
		"git.updateMethod":             {"merge", "rebase", "ffOnly"},
		"git.submoduleUpdate":          {"prompt", "always", "never"},
		"python.runWorkingDirectory":   {"workspaceRoot", "fileDir"},
		"update.checkInterval":         {"1h", "6h", "12h", "24h", "168h"},
		"ai.panelSide":                 {"right", "left"},
		"remote.ssh.serverInstallMode": {"localUpload", "remoteDownload"},
	}
	var got []string
	for _, key := range keys {
		got = append(got, key.Key+"="+key.Default)
		if !slices.Equal(enums[key.Key], key.Enum) {
			t.Errorf("%s enum = %v, want %v", key.Key, key.Enum, enums[key.Key])
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Keys defaults = %v, want %v", got, want)
	}
	keys[1].Enum[0] = "mutated"
	if Keys()[1].Enum[0] != "system" {
		t.Fatal("Keys returned a shared enum")
	}
	settings := Defaults()
	if settings.ColorTheme != "huncrow" || settings.ColorCustomizations == nil || len(settings.ColorCustomizations) != 0 {
		t.Fatalf("unexpected color theme defaults: %q, %v", settings.ColorTheme, settings.ColorCustomizations)
	}
	if settings.WorkbenchTabsWrap {
		t.Fatal("Defaults enabled tabs wrap")
	}
	if settings.WorkbenchRailIconSize != RailIconSizeSmall {
		t.Fatalf("default workbench rail icon size = %q, want %q", settings.WorkbenchRailIconSize, RailIconSizeSmall)
	}
	if settings.WorkbenchLeftPanelStartup != LeftPanelStartupRemember {
		t.Fatalf("default workbench left panel startup = %q, want %q", settings.WorkbenchLeftPanelStartup, LeftPanelStartupRemember)
	}
	if settings.WorkbenchZoom != DefaultWorkbenchZoom {
		t.Fatalf("default workbench zoom = %d, want %d", settings.WorkbenchZoom, DefaultWorkbenchZoom)
	}
	if settings.WorkbenchFontFamily != "" {
		t.Fatalf("default workbench font family = %q, want empty", settings.WorkbenchFontFamily)
	}
	if settings.WorkbenchKeymap != "vscode" {
		t.Fatalf("default workbench keymap = %q, want vscode", settings.WorkbenchKeymap)
	}
	if settings.GitIgnoredRepositories == nil || len(settings.GitIgnoredRepositories) != 0 {
		t.Fatalf("default ignored repositories = %#v, want empty slice", settings.GitIgnoredRepositories)
	}
	settings.FilesExclude[0] = "mutated"
	settings.SearchExclude[0] = "mutated"
	settings.LSPServers["go"] = LSPServer{Command: []string{"gopls"}}
	settings.FormatFormatters["fmt"] = Formatter{Command: []string{"fmt"}}
	settings.FormatDefault["go"] = "fmt"
	settings.ColorCustomizations["editor.background"] = "#123456"
	settings.TerminalEnv["PATH"] = "changed"
	settings.GitHostingKind["git.example"] = "gitea"
	if defaults := Defaults(); defaults.FilesExclude[0] != ".git" || defaults.SearchExclude[0] != "**/node_modules" || len(defaults.LSPServers) != 0 || len(defaults.ColorCustomizations) != 0 || len(defaults.TerminalEnv) != 0 || len(defaults.GitHostingKind) != 0 {
		t.Fatalf("Defaults returned shared data: %+v", defaults)
	}
	if defaults := Defaults(); len(defaults.FormatFormatters) != 0 || len(defaults.FormatDefault) != 0 {
		t.Fatalf("Defaults returned shared formatter maps: %v, %v", defaults.FormatFormatters, defaults.FormatDefault)
	}
}

func TestPythonRunWorkingDirectory(t *testing.T) {
	const key = "python.runWorkingDirectory"
	assertLoadedSettings(t, writeSettings(t, `{"python.runWorkingDirectory": "workspaceRoot"}`), Defaults(), nil)
	for _, value := range []string{`"cwd"`, `true`, `null`} {
		source := `{"python.runWorkingDirectory": "fileDir", "python.runWorkingDirectory": ` + value + `}`
		assertLoadedSettings(t, writeSettings(t, source), Defaults(), []string{key})
	}

	path := writeSettings(t, "{\n}\n")
	s := Defaults()
	s.PythonRunWorkingDir = PythonRunFileDir
	saveAndCheck(t, path, s, "{\n  \"python.runWorkingDirectory\": \"fileDir\"\n}\n")
	assertLoadedSettings(t, path, s, nil)
	saveAndCheck(t, path, Defaults(), "{\n}\n")
	assertLoadedSettings(t, path, Defaults(), nil)
}

func TestLoadJSONC(t *testing.T) {
	path := writeSettings(t, `// heading
{
  /* block
     comment */
  "workbench.locale": "zh-Hant-TW",
  "workbench.theme": "dark", // inline
  "workbench.colorTheme": "user:my-theme",
  "workbench.colorCustomizations": {
    // Do not interpret comment delimiters in strings.
    "editor.background": "#123456", /* color note */
    "custom.color": "literal null // /* */",
  },
  "editor.fontFamily": "https://example.test/\"/*mono*/",
  "editor.fontSize": 14.5,
  "files.exclude": ["**/out", "literal null",],
  "lsp.servers": { "go": ["gopls",], },
}
`)
	got, warnings, err := Load(path)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("Load warnings = %v, error = %v", warnings, err)
	}
	want := Defaults()
	want.Locale = "zh-Hant-TW"
	want.Theme = "dark"
	want.ColorTheme = "user:my-theme"
	want.ColorCustomizations["editor.background"] = "#123456"
	want.ColorCustomizations["custom.color"] = "literal null // /* */"
	want.EditorFontFamily = `https://example.test/"/*mono*/`
	want.EditorFontSize = 14.5
	want.FilesExclude = []string{"**/out", "literal null"}
	want.LSPServers["go"] = LSPServer{Command: []string{"gopls"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Load = %+v, want %+v", got, want)
	}
	got.FilesExclude[0] = "changed"
	got.LSPServers["go"].Command[0] = "changed"
	got.ColorCustomizations["editor.background"] = "changed"
	if again, _, _ := Load(path); !reflect.DeepEqual(again, want) {
		t.Fatalf("Load returned shared data: %+v", again)
	}
}

func TestLoadInvalidColorThemeSettings(t *testing.T) {
	const theme = "workbench.colorTheme"
	const customizations = "workbench.colorCustomizations"
	for _, test := range []struct {
		key, valid, invalid string
	}{
		{theme, `"user:my-theme"`, `""`},
		{theme, `"user:my-theme"`, `" \t\u2003"`},
		{theme, `"user:my-theme"`, `123`},
		{theme, `"user:my-theme"`, `null`},
		{customizations, `{"editor.background":"#123456"}`, `null`},
		{customizations, `{"editor.background":"#123456"}`, `"#abcdef"`},
		{customizations, `{"editor.background":"#123456"}`, `[]`},
		{customizations, `{"editor.background":"#123456"}`, `{"editor.background":"#abcdef","bad":23}`},
		{customizations, `{"editor.background":"#123456"}`, `{"editor.background":"#abcdef","bad":null}`},
	} {
		t.Run(test.key+"/"+test.invalid, func(t *testing.T) {
			source := "{\n  \"" + test.key + "\": " + test.valid + ",\n  \"" + test.key + "\": " + test.invalid + "\n}\n"
			got, warnings, err := Load(writeSettings(t, source))
			if err != nil || !reflect.DeepEqual(got, Defaults()) {
				t.Fatalf("Load = %+v, error = %v, want defaults", got, err)
			}
			if len(warnings) != 1 || warnings[0].Key != test.key || warnings[0].Line != 3 || warnings[0].Msg == "" {
				t.Fatalf("Load warnings = %v, want %s on line 3", warnings, test.key)
			}
		})
	}
}

func TestLoadWorkbenchTabsWrap(t *testing.T) {
	tests := []struct {
		value       string
		want        bool
		warningLine int
	}{
		{"true", true, 0},
		{"false", false, 0},
		{`"yes"`, false, 3},
		{"123", false, 3},
	}
	for _, test := range tests {
		t.Run(test.value, func(t *testing.T) {
			const source = "{\n  \"workbench.tabsWrap\": true,\n  \"workbench.tabsWrap\": "
			got, warnings, err := Load(writeSettings(t, source+test.value+"\n}\n"))
			if err != nil || got.WorkbenchTabsWrap != test.want {
				t.Fatalf("Load WorkbenchTabsWrap = %v, error = %v, want %v", got.WorkbenchTabsWrap, err, test.want)
			}
			if test.warningLine == 0 {
				if len(warnings) != 0 {
					t.Fatalf("Load warnings = %v, want none", warnings)
				}
			} else if len(warnings) != 1 || warnings[0].Key != "workbench.tabsWrap" || warnings[0].Line != test.warningLine || warnings[0].Msg == "" {
				t.Fatalf("Load warnings = %v, want workbench.tabsWrap on line %d", warnings, test.warningLine)
			}
		})
	}
}

func TestLoadWorkbenchEnablePreview(t *testing.T) {
	if !Defaults().WorkbenchEnablePreview {
		t.Fatal("Defaults().WorkbenchEnablePreview = false, want true")
	}
	got, warnings, err := Load(writeSettings(t, "{\n  \"workbench.enablePreview\": false\n}\n"))
	if err != nil || len(warnings) != 0 || got.WorkbenchEnablePreview {
		t.Fatalf("Load WorkbenchEnablePreview = %v, warnings %v, error %v; want false", got.WorkbenchEnablePreview, warnings, err)
	}
	got, warnings, err = Load(writeSettings(t, "{\n  \"workbench.enablePreview\": \"no\"\n}\n"))
	if err != nil || !got.WorkbenchEnablePreview || len(warnings) != 1 || warnings[0].Key != "workbench.enablePreview" {
		t.Fatalf("Load invalid WorkbenchEnablePreview = %v, warnings %v, error %v; want default true with one warning", got.WorkbenchEnablePreview, warnings, err)
	}
}

func TestLoadWorkbenchRailIconSize(t *testing.T) {
	tests := []struct {
		value       string
		want        string
		wantWarning bool
	}{
		{`"small"`, RailIconSizeSmall, false},
		{`"medium"`, RailIconSizeMedium, false},
		{`"large"`, RailIconSizeLarge, false},
		{`"huge"`, RailIconSizeSmall, true},
		{`123`, RailIconSizeSmall, true},
		{`null`, RailIconSizeSmall, true},
	}
	for _, test := range tests {
		t.Run(test.value, func(t *testing.T) {
			const source = "{\n  \"workbench.railIconSize\": \"large\",\n  \"workbench.railIconSize\": "
			got, warnings, err := Load(writeSettings(t, source+test.value+"\n}\n"))
			if err != nil || got.WorkbenchRailIconSize != test.want {
				t.Fatalf("Load WorkbenchRailIconSize = %q, error = %v, want %q", got.WorkbenchRailIconSize, err, test.want)
			}
			if test.wantWarning {
				if len(warnings) != 1 || warnings[0].Key != "workbench.railIconSize" || warnings[0].Line != 3 || warnings[0].Msg == "" {
					t.Fatalf("Load warnings = %v, want workbench.railIconSize on line 3", warnings)
				}
			} else if len(warnings) != 0 {
				t.Fatalf("Load warnings = %v, want none", warnings)
			}
		})
	}
}

func TestLoadWorkbenchLeftPanelStartup(t *testing.T) {
	tests := []struct {
		value       string
		want        string
		wantWarning bool
	}{
		{`"remember"`, LeftPanelStartupRemember, false},
		{`"open"`, LeftPanelStartupOpen, false},
		{`"closed"`, LeftPanelStartupClosed, false},
		{`"collapsed"`, LeftPanelStartupRemember, true},
		{`false`, LeftPanelStartupRemember, true},
		{`null`, LeftPanelStartupRemember, true},
	}
	for _, test := range tests {
		t.Run(test.value, func(t *testing.T) {
			const source = "{\n  \"workbench.leftPanelStartup\": \"closed\",\n  \"workbench.leftPanelStartup\": "
			got, warnings, err := Load(writeSettings(t, source+test.value+"\n}\n"))
			if err != nil || got.WorkbenchLeftPanelStartup != test.want {
				t.Fatalf("Load WorkbenchLeftPanelStartup = %q, error = %v, want %q", got.WorkbenchLeftPanelStartup, err, test.want)
			}
			if test.wantWarning {
				if len(warnings) != 1 || warnings[0].Key != "workbench.leftPanelStartup" || warnings[0].Line != 3 || warnings[0].Msg == "" {
					t.Fatalf("Load warnings = %v, want workbench.leftPanelStartup on line 3", warnings)
				}
			} else if len(warnings) != 0 {
				t.Fatalf("Load warnings = %v, want none", warnings)
			}
		})
	}
}

func TestLoadWorkbenchKeymap(t *testing.T) {
	tests := []struct {
		value       string
		want        string
		wantWarning bool
	}{
		{`"jetbrains"`, "jetbrains", false},
		{`"vscode"`, "vscode", false},
		{`"unknown"`, "vscode", true},
		{`123`, "vscode", true},
		{`null`, "vscode", true},
	}
	for _, test := range tests {
		t.Run(test.value, func(t *testing.T) {
			const source = "{\n  \"workbench.keymap\": \"jetbrains\",\n  \"workbench.keymap\": "
			got, warnings, err := Load(writeSettings(t, source+test.value+"\n}\n"))
			if err != nil || got.WorkbenchKeymap != test.want {
				t.Fatalf("Load WorkbenchKeymap = %q, error = %v, want %q", got.WorkbenchKeymap, err, test.want)
			}
			if test.wantWarning {
				if len(warnings) != 1 || warnings[0].Key != "workbench.keymap" || warnings[0].Line != 3 || warnings[0].Msg == "" {
					t.Fatalf("Load warnings = %v, want workbench.keymap on line 3", warnings)
				}
			} else if len(warnings) != 0 {
				t.Fatalf("Load warnings = %v, want none", warnings)
			}
		})
	}
}

func TestLoadAIIncludeEditorContext(t *testing.T) {
	want := Defaults()
	want.AIIncludeEditorContext = false
	assertLoadedSettings(t, writeSettings(t, `{"ai.includeEditorContext": false}`), want, nil)
	assertLoadedSettings(t, writeSettings(t, `{"ai.includeEditorContext": "false"}`), Defaults(), []string{"ai.includeEditorContext"})
}

func TestLoadAIPanelSide(t *testing.T) {
	tests := []struct {
		value       string
		want        string
		wantWarning bool
	}{
		{`"left"`, "left", false},
		{`"right"`, "right", false},
		{`"top"`, "right", true},
		{`123`, "right", true},
		{`null`, "right", true},
	}
	for _, test := range tests {
		t.Run(test.value, func(t *testing.T) {
			const source = "{\n  \"ai.panelSide\": \"left\",\n  \"ai.panelSide\": "
			got, warnings, err := Load(writeSettings(t, source+test.value+"\n}\n"))
			if err != nil || got.AIPanelSide != test.want {
				t.Fatalf("Load AIPanelSide = %q, error = %v, want %q", got.AIPanelSide, err, test.want)
			}
			if test.wantWarning {
				if len(warnings) != 1 || warnings[0].Key != "ai.panelSide" || warnings[0].Line != 3 || warnings[0].Msg == "" {
					t.Fatalf("Load warnings = %v, want ai.panelSide on line 3", warnings)
				}
			} else if len(warnings) != 0 {
				t.Fatalf("Load warnings = %v, want none", warnings)
			}
		})
	}
}

func TestLoadMissingAndIOError(t *testing.T) {
	dir := t.TempDir()
	got, warnings, err := Load(filepath.Join(dir, "settings.jsonc"))
	if err != nil || len(warnings) != 0 || !reflect.DeepEqual(got, Defaults()) {
		t.Fatalf("Load missing file = %+v, %v, %v", got, warnings, err)
	}
	if _, warnings, err := Load(dir); err == nil || len(warnings) != 0 {
		t.Fatalf("Load directory warnings = %v, error = %v", warnings, err)
	}
}

func TestLoadInvalidValues(t *testing.T) {
	path := writeSettings(t, `{
  "editor.tabSize": 16,
  "editor.tabSize": 17,
  "workbench.locale": "zh_Hans",
  "files.autoSaveDelay": 99,
  "editor.fontSize": 40.0000001,
  "terminal.fontSize": 7.9999999,
  "editor.insertSpaces": null,
  "files.exclude": [null],
  "search.exclude": "**/out",
  "lsp.servers": {"go": ["gopls", null]},
  "lsp.servers": {"go": null},
  "workbench.theme": "purple",
  "files.encoding": "utf8",
  "files.eol": "windows",
  "files.autoSave": "always",
  "files.insertFinalNewline": "on",
  "editor.minimap": "yes",
  "workbench.recentProjectWindow": "popup",
  "git.autofetch": true,
  "lsp.enabled": false
}`)
	got, warnings, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := Defaults()
	want.GitAutoFetch = true
	want.LSPEnabled = false
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Load = %+v, want %+v", got, want)
	}
	keys := []string{
		"editor.tabSize", "workbench.locale", "files.autoSaveDelay", "editor.fontSize", "terminal.fontSize",
		"editor.insertSpaces", "files.exclude", "search.exclude", "lsp.servers", "lsp.servers", "workbench.theme",
		"files.encoding", "files.eol", "files.autoSave", "files.insertFinalNewline", "editor.minimap",
		"workbench.recentProjectWindow",
	}
	if len(warnings) != len(keys) {
		t.Fatalf("warnings = %v, want %d", warnings, len(keys))
	}
	for i, key := range keys {
		if warning := warnings[i]; warning.Key != key || warning.Line != i+3 || warning.Msg == "" {
			t.Errorf("warning %d = %+v, want key %s on line %d", i, warning, key, i+3)
		}
	}
}

func TestLoadSyntaxWarnings(t *testing.T) {
	tests := []struct {
		name   string
		source string
		line   int
	}{
		{"invalid value", "{\n\"git.autofetch\": true,\n\"lsp.enabled\": )\n}", 3},
		{"unclosed block comment", "{\n// heading\n/* closing marker missing\n}", 3},
		{"CR line breaks", "{\r// heading\r\"workbench.theme\": )\r}", 3},
		{"object leading comma", "{\n,\n}", 2},
		{"array leading comma", "{\n\"files.exclude\": [, ]\n}", 2},
		{"object double comma", "{\n\"editor.tabSize\": 8,,\n}", 2},
		{"nested double comma", "{\n\"files.exclude\": [\"a\",,]\n}", 2},
		{"non-object", "// heading\n[1,2,]", 2},
		{"trailing data", "{\"editor.tabSize\": 8}\n{}", 2},
		{"empty", "", 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, warnings, err := Load(writeSettings(t, test.source))
			if err != nil || !reflect.DeepEqual(got, Defaults()) {
				t.Fatalf("Load = %+v, error = %v", got, err)
			}
			if len(warnings) != 1 || warnings[0].Key != "" || warnings[0].Line != test.line || warnings[0].Msg == "" {
				t.Fatalf("warnings = %v, want one syntax warning on line %d", warnings, test.line)
			}
		})
	}
}

func TestLanguageTag(t *testing.T) {
	for _, valid := range []string{"", "en", "zh-Hans-CN", "es-419", "de-CH-1901", "en-US-u-ca-buddhist-x-custom", "x-private-a", "i-Klingon", "sgn-BE-FR", "zh-min-nan"} {
		if err := validateLocale(valid, nil); err != nil {
			t.Errorf("valid tag %q rejected: %v", valid, err)
		}
	}
	for _, invalid := range []string{"x", "e", "en_US", "en--US", "englishhh", " en", "en-ÜS", "en-u", "en-x", "en-US-Latn", "en-a-abc-a-def", "de-1901-1901", "en-a-x-private"} {
		if err := validateLocale(invalid, nil); err == nil {
			t.Errorf("invalid tag %q accepted", invalid)
		}
	}
}

func writeSettings(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.jsonc")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStepFontSize(t *testing.T) {
	for _, tt := range []struct {
		size  float32
		steps int
		want  float32
	}{
		{13, 1, 14}, {13, -2, 11}, {13.5, 1, 14.5}, {13, 0, 13},
		{9, -3, MinFontSize}, {39, 5, MaxFontSize}, {MinFontSize, -1, MinFontSize}, {MaxFontSize, 1, MaxFontSize},
	} {
		if got := StepFontSize(tt.size, tt.steps); got != tt.want {
			t.Errorf("StepFontSize(%v, %d) = %v, want %v", tt.size, tt.steps, got, tt.want)
		}
	}
}

func TestWorkbenchZoomAndFontSettings(t *testing.T) {
	path := writeSettings(t, `{
  "workbench.zoom": 125,
  "workbench.fontFamily": "Inter"
}`)
	got, warnings, err := Load(path)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("Load valid zoom/font = warnings:%v err:%v", warnings, err)
	}
	if got.WorkbenchZoom != 125 || got.WorkbenchFontFamily != "Inter" {
		t.Fatalf("Load zoom=%d font=%q, want 125, Inter", got.WorkbenchZoom, got.WorkbenchFontFamily)
	}

	for _, invalid := range []string{
		`{"workbench.zoom": 74}`,
		`{"workbench.zoom": 201}`,
		`{"workbench.zoom": 0}`,
		`{"workbench.zoom": -100}`,
		`{"workbench.zoom": 112.5}`,
		`{"workbench.zoom": "125"}`,
		`{"workbench.zoom": null}`,
	} {
		loaded, w, err := Load(writeSettings(t, invalid))
		if err != nil {
			t.Fatalf("Load(%s) error = %v", invalid, err)
		}
		if len(w) != 1 || w[0].Key != "workbench.zoom" {
			t.Fatalf("Load(%s) warnings = %v, want 1 workbench.zoom warning", invalid, w)
		}
		if loaded.WorkbenchZoom != DefaultWorkbenchZoom {
			t.Fatalf("Load(%s) reset zoom = %d, want %d", invalid, loaded.WorkbenchZoom, DefaultWorkbenchZoom)
		}
	}

	for _, invalid := range []string{
		`{"workbench.fontFamily": 123}`,
		`{"workbench.fontFamily": null}`,
	} {
		loaded, w, err := Load(writeSettings(t, invalid))
		if err != nil {
			t.Fatalf("Load(%s) error = %v", invalid, err)
		}
		if len(w) != 1 || w[0].Key != "workbench.fontFamily" {
			t.Fatalf("Load(%s) warnings = %v, want 1 workbench.fontFamily warning", invalid, w)
		}
		if loaded.WorkbenchFontFamily != "" {
			t.Fatalf("Load(%s) reset font = %q, want empty", invalid, loaded.WorkbenchFontFamily)
		}
	}
}

func TestClampAndStepWorkbenchZoom(t *testing.T) {
	for _, tt := range []struct {
		in, want int
	}{
		{0, DefaultWorkbenchZoom},
		{-50, DefaultWorkbenchZoom},
		{50, MinWorkbenchZoom},
		{75, 75},
		{115, 115},
		{250, MaxWorkbenchZoom},
	} {
		if got := ClampWorkbenchZoom(tt.in); got != tt.want {
			t.Errorf("ClampWorkbenchZoom(%d) = %d, want %d", tt.in, got, tt.want)
		}
	}

	for _, tt := range []struct {
		cur, delta, want int
	}{
		{100, 1, 110},
		{110, 1, 125},
		{125, 1, 150},
		{150, 1, 175},
		{175, 1, 200},
		{200, 1, 200},
		{100, -1, 90},
		{90, -1, 80},
		{80, -1, 75},
		{75, -1, 75},
		{115, 1, 125},
		{115, -1, 110},
		{100, 2, 125},
		{100, -2, 80},
		{0, 1, 110},
		{115, 0, 115},
	} {
		if got := StepWorkbenchZoom(tt.cur, tt.delta); got != tt.want {
			t.Errorf("StepWorkbenchZoom(%d, %d) = %d, want %d", tt.cur, tt.delta, got, tt.want)
		}
	}
}
