package vscodeimport

import (
	"encoding/json"
	"reflect"
	"strconv"
	"testing"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestMapSettingsFields(t *testing.T) {
	raw := decodeImportSettings(t, `{
		"editor.fontSize": 14.5,
		"editor.fontFamily": "Mono",
		"editor.tabSize": 2,
		"editor.insertSpaces": false,
		"editor.detectIndentation": false,
		"editor.wordWrap": "bounded",
		"editor.lineNumbers": "off",
		"editor.wordWrapColumn": 88,
		"editor.renderWhitespace": "boundary",
		"editor.cursorStyle": "block-outline",
		"editor.guides.indentation": false,
		"editor.scrollBeyondLastLine": false,
		"editor.formatOnSave": true,
		"files.encoding": "utf8bom",
		"files.eol": "\r\n",
		"files.trimTrailingWhitespace": true,
		"files.insertFinalNewline": true,
		"files.autoSave": "onWindowChange",
		"files.autoSaveDelay": 800,
		"files.exclude": { "**/z": true, "**/a": true, ".dup": true, "false": false, "condition": { "when": "other" }, "null": null, "string": "true" },
		"search.exclude": { "**/project": true, "**/dist": true },
		"search.useIgnoreFiles": false,
		"git.path": ["/one/git", null, 3],
		"git.autofetch": "all",
		"git.autofetchPeriod": 60,
		"git.alwaysSignOff": true,
		"terminal.integrated.fontSize": 16
	}`)
	current := settings.Defaults()
	current.FilesExclude = []string{".user", ".dup", ".dup"}
	mapped := mapSettings(raw, "linux")
	if len(mapped) != 27 {
		t.Fatalf("mapped %d values, want 27", len(mapped))
	}
	for _, entry := range mapped {
		if !entry.apply(&current) || entry.apply(&current) {
			t.Errorf("%s must change only on first apply", entry.key)
		}
	}
	want := settings.Defaults()
	want.EditorFontSize = 14.5
	want.EditorFontFamily = "Mono"
	want.EditorTabSize = 2
	want.EditorInsertSpaces = false
	want.EditorDetectIndent = false
	want.EditorWordWrap = true
	want.EditorLineNumbers = false
	want.EditorWordWrapColumn = 88
	want.EditorRenderWhitespace = "boundary"
	want.EditorCursorShape = "block"
	want.EditorIndentGuides = false
	want.EditorScrollPastEnd = false
	want.EditorFormatOnSave = true
	want.FilesEncoding = "utf-8-bom"
	want.FilesEOL = "crlf"
	want.FilesTrimTrailing = true
	want.FilesFinalNewline = true
	want.FilesAutoSave = "onFocusChange"
	want.FilesAutoSaveDelay = 800
	want.FilesExclude = []string{".user", ".dup", "**/a", "**/z"}
	want.SearchExclude = append(want.SearchExclude, "**/project")
	want.SearchUseIgnore = false
	want.GitPath = "/one/git"
	want.GitAutoFetch = true
	want.GitAutoFetchPeriod = 60
	want.GitSignoff = true
	want.TerminalFontSize = 16
	if !reflect.DeepEqual(current, want) {
		t.Errorf("settings = %+v, want %+v", current, want)
	}
}

func TestMapSettingsModes(t *testing.T) {
	wrapper := func(s settings.Settings) any { return s.EditorWordWrap }
	line := func(s settings.Settings) any { return s.EditorLineNumbers }
	cursor := func(s settings.Settings) any { return s.EditorCursorShape }
	encoding := func(s settings.Settings) any { return s.FilesEncoding }
	eol := func(s settings.Settings) any { return s.FilesEOL }
	autoSave := func(s settings.Settings) any { return s.FilesAutoSave }
	for _, tc := range []struct {
		key, raw string
		get      func(settings.Settings) any
		want     any
	}{
		{"editor.wordWrap", `"off"`, wrapper, false},
		{"editor.wordWrap", `"on"`, wrapper, true},
		{"editor.wordWrap", `"wordWrapColumn"`, wrapper, true},
		{"editor.lineNumbers", `"on"`, line, true},
		{"editor.lineNumbers", `"relative"`, line, true},
		{"editor.lineNumbers", `"interval"`, line, true},
		{"editor.cursorStyle", `"line"`, cursor, "bar"},
		{"editor.cursorStyle", `"line-thin"`, cursor, "bar"},
		{"editor.cursorStyle", `"block"`, cursor, "block"},
		{"editor.cursorStyle", `"underline"`, cursor, "underline"},
		{"editor.cursorStyle", `"underline-thin"`, cursor, "underline"},
		{"files.encoding", `"utf8"`, encoding, "utf-8"},
		{"files.encoding", `"utf16le"`, encoding, "utf-16le"},
		{"files.encoding", `"utf16be"`, encoding, "utf-16be"},
		{"files.encoding", `"gbk"`, encoding, "gbk"},
		{"files.encoding", `"gb18030"`, encoding, "gb18030"},
		{"files.encoding", `"big5hkscs"`, encoding, "big5"},
		{"files.encoding", `"shiftjis"`, encoding, "shift_jis"},
		{"files.encoding", `"iso88591"`, encoding, "latin1"},
		{"files.eol", `"\n"`, eol, "lf"},
		{"files.eol", `"auto"`, eol, "auto"},
		{"files.autoSave", `"off"`, autoSave, "off"},
		{"files.autoSave", `"afterDelay"`, autoSave, "afterDelay"},
		{"files.autoSave", `"onFocusChange"`, autoSave, "onFocusChange"},
		{"git.autofetch", `false`, func(s settings.Settings) any { return s.GitAutoFetch }, false},
		{"git.autofetch", `true`, func(s settings.Settings) any { return s.GitAutoFetch }, true},
		{"git.repositoryScanMaxDepth", `-1`, func(s settings.Settings) any { return s.GitRepositoryScanMaxDepth }, -1},
		{"git.repositoryScanMaxDepth", `8`, func(s settings.Settings) any { return s.GitRepositoryScanMaxDepth }, 8},
		{"git.detectSubmodules", `true`, func(s settings.Settings) any { return s.GitDetectSubmodules }, true},
		{"git.path", `"/git"`, func(s settings.Settings) any { return s.GitPath }, "/git"},
		{"editor.wordWrapColumn", `0`, func(s settings.Settings) any { return s.EditorWordWrapColumn }, 0},
		{"window.zoomLevel", `0`, func(s settings.Settings) any { return s.WorkbenchZoom }, 100},
		{"window.zoomLevel", `1`, func(s settings.Settings) any { return s.WorkbenchZoom }, 120},
		{"window.zoomLevel", `2`, func(s settings.Settings) any { return s.WorkbenchZoom }, 144},
		{"window.zoomLevel", `5`, func(s settings.Settings) any { return s.WorkbenchZoom }, settings.MaxWorkbenchZoom},
		{"window.zoomLevel", `-1`, func(s settings.Settings) any { return s.WorkbenchZoom }, 83},
		{"window.zoomLevel", `-3`, func(s settings.Settings) any { return s.WorkbenchZoom }, settings.MinWorkbenchZoom},
		{"window.zoomLevel", `0.5`, func(s settings.Settings) any { return s.WorkbenchZoom }, 110},
	} {
		t.Run(tc.key+"/"+tc.raw, func(t *testing.T) {
			mapped := mapSettings(map[string]json.RawMessage{tc.key: json.RawMessage(tc.raw)}, "linux")
			if len(mapped) != 1 {
				t.Fatalf("mapped %d values, want 1", len(mapped))
			}
			var s settings.Settings
			mapped[0].apply(&s)
			if got := tc.get(s); got != tc.want {
				t.Errorf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestMapSettingsInvalid(t *testing.T) {
	for _, tc := range []struct{ key, raw string }{
		{"editor.fontSize", `40.0000001`},
		{"window.zoomLevel", `"1"`},
		{"window.zoomLevel", `null`},
		{"window.zoomLevel", `9`},
		{"window.zoomLevel", `-9`},
		{"terminal.integrated.fontSize", `7.9999999`},
		{"editor.fontSize", `"24"`},
		{"editor.fontFamily", `null`},
		{"editor.tabSize", `17`},
		{"editor.tabSize", `2.5`},
		{"editor.insertSpaces", `"false"`},
		{"editor.detectIndentation", `null`},
		{"editor.wordWrap", `true`},
		{"editor.lineNumbers", `"auto"`},
		{"editor.wordWrapColumn", `39`},
		{"editor.wordWrapColumn", `241`},
		{"editor.renderWhitespace", `"allExceptLeading"`},
		{"editor.cursorStyle", `"circle"`},
		{"editor.guides.indentation", `[]`},
		{"editor.scrollBeyondLastLine", `1`},
		{"editor.formatOnSave", `"true"`},
		{"editor.formatOnSave", `null`},
		{"files.encoding", `"windows1252"`},
		{"files.eol", `"\r"`},
		{"files.trimTrailingWhitespace", `0`},
		{"files.insertFinalNewline", `"true"`},
		{"files.autoSave", `"always"`},
		{"files.autoSaveDelay", `99`},
		{"files.autoSaveDelay", `60001`},
		{"files.exclude", `[".git"]`},
		{"files.exclude", `{"false": false, "conditional": {"when": "file"}}`},
		{"search.exclude", `null`},
		{"search.exclude", `{}`},
		{"search.useIgnoreFiles", `1`},
		{"git.path", `[]`},
		{"git.path", `[null, "git"]`},
		{"git.path", `[1, "git"]`},
		{"git.autofetch", `"true"`},
		{"git.autofetchPeriod", `59`},
		{"git.autofetchPeriod", `60.5`},
		{"git.autofetchPeriod", `"60"`},
		{"git.autofetchPeriod", strconv.FormatInt(int64(settings.MaxGitAutoFetchPeriod)+1, 10)},
		{"git.repositoryScanMaxDepth", `-2`},
		{"git.repositoryScanMaxDepth", `9`},
		{"git.repositoryScanMaxDepth", `1.5`},
		{"git.repositoryScanMaxDepth", `"1"`},
		{"git.repositoryScanMaxDepth", `null`},
		{"git.detectSubmodules", `"true"`},
		{"git.detectSubmodules", `null`},
		{"git.ignoredRepositories", `null`},
		{"git.ignoredRepositories", `{}`},
		{"git.ignoredRepositories", `["a", 1]`},
		{"git.ignoredRepositories", `["a", null]`},
		{"git.alwaysSignOff", `"true"`},
		{"git.alwaysSignOff", `null`},
		{"terminal.integrated.env.osx", `{"TEST":"mac"}`},
		{"terminal.integrated.env.linux", `{"NULL":null,"NUMBER":1,"NUL":"\u0000","BAD=NAME":"value"}`},
		{"terminal.integrated.env.linux", `["A=1"]`},
		{"workbench.locale", `"zh-Hans"`},
		{"workbench.theme", `"light"`},
		{"workbench.keymap", `"vscode"`},
		{"workbench.colorTheme", `"Nord"`},
		{"unknown.key", `true`},
	} {
		t.Run(tc.key+"/"+tc.raw, func(t *testing.T) {
			if got := mapSettings(map[string]json.RawMessage{tc.key: json.RawMessage(tc.raw)}, "linux"); len(got) != 0 {
				t.Errorf("mapped %s: %s", tc.key, tc.raw)
			}
		})
	}
}

func TestMapSettingsDisablesFormatOnSave(t *testing.T) {
	raw := decodeImportSettings(t, `{"editor.formatOnSave": false}`)
	mapped := mapSettings(raw, "linux")
	if len(mapped) != 1 || mapped[0].key != "editor.formatOnSave" {
		t.Fatalf("mapped %v, want editor.formatOnSave", mapped)
	}
	current := settings.Settings{EditorFormatOnSave: true}
	if !mapped[0].apply(&current) || current.EditorFormatOnSave || mapped[0].apply(&current) {
		t.Fatal("editor.formatOnSave must be disabled on first apply only")
	}
}

func TestMapSettingsEmptyIgnoredRepositories(t *testing.T) {
	raw := decodeImportSettings(t, `{"git.ignoredRepositories": []}`)
	mapped := mapSettings(raw, "linux")
	if len(mapped) != 1 {
		t.Fatalf("mapped %d values, want 1", len(mapped))
	}
	current := settings.Defaults()
	current.GitIgnoredRepositories = []string{"old"}
	if !mapped[0].apply(&current) || !reflect.DeepEqual(current.GitIgnoredRepositories, []string{}) {
		t.Fatalf("ignored repositories = %#v, want empty slice", current.GitIgnoredRepositories)
	}
	if mapped[0].apply(&current) {
		t.Error("repeated import reported a change")
	}
}

func decodeImportSettings(t *testing.T, raw string) map[string]json.RawMessage {
	t.Helper()
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		t.Fatal(err)
	}
	return values
}
