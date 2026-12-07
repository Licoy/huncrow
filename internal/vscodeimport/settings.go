package vscodeimport

import (
	"bytes"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/settings"
)

type mappedSetting struct {
	key   string
	apply func(*settings.Settings) bool
}

type settingMapping struct {
	source string
	target string
	mapTo  func(json.RawMessage, string) func(*settings.Settings) bool
}

var settingMappings = [...]settingMapping{
	{"window.zoomLevel", "workbench.zoom", replaceSetting(func(s *settings.Settings) *int { return &s.WorkbenchZoom }, zoomLevel)},
	{"editor.fontSize", "editor.fontSize", replaceSetting(func(s *settings.Settings) *float32 { return &s.EditorFontSize }, fontSize)},
	{"editor.fontFamily", "editor.fontFamily", replaceSetting(func(s *settings.Settings) *string { return &s.EditorFontFamily }, decodeSetting[string])},
	{"editor.tabSize", "editor.tabSize", replaceSetting(func(s *settings.Settings) *int { return &s.EditorTabSize }, allowedInt(1, 16))},
	{"editor.insertSpaces", "editor.insertSpaces", replaceSetting(func(s *settings.Settings) *bool { return &s.EditorInsertSpaces }, decodeSetting[bool])},
	{"editor.detectIndentation", "editor.detectIndentation", replaceSetting(func(s *settings.Settings) *bool { return &s.EditorDetectIndent }, decodeSetting[bool])},
	{"editor.wordWrap", "editor.wordWrap", replaceSetting(func(s *settings.Settings) *bool { return &s.EditorWordWrap }, enabledMode("on", "wordWrapColumn", "bounded"))},
	{"editor.lineNumbers", "editor.lineNumbers", replaceSetting(func(s *settings.Settings) *bool { return &s.EditorLineNumbers }, enabledMode("on", "relative", "interval"))},
	{"editor.wordWrapColumn", "editor.wordWrapColumn", replaceSetting(func(s *settings.Settings) *int { return &s.EditorWordWrapColumn }, wordWrapColumn)},
	{"editor.renderWhitespace", "editor.renderWhitespace", replaceSetting(func(s *settings.Settings) *string { return &s.EditorRenderWhitespace }, decodeSetting[string])},
	{"editor.cursorStyle", "editor.cursorShape", replaceSetting(func(s *settings.Settings) *string { return &s.EditorCursorShape }, translatedString(map[string]string{
		"line": "bar", "line-thin": "bar", "block": "block", "block-outline": "block", "underline": "underline", "underline-thin": "underline",
	}))},
	{"editor.guides.indentation", "editor.indentGuides", replaceSetting(func(s *settings.Settings) *bool { return &s.EditorIndentGuides }, decodeSetting[bool])},
	{"editor.scrollBeyondLastLine", "editor.scrollPastEnd", replaceSetting(func(s *settings.Settings) *bool { return &s.EditorScrollPastEnd }, decodeSetting[bool])},
	{"editor.minimap.enabled", "editor.minimap", replaceSetting(func(s *settings.Settings) *bool { return &s.EditorMinimap }, decodeSetting[bool])},
	{"diffEditor.renderOverviewRuler", "editor.diffOverview", replaceSetting(func(s *settings.Settings) *bool { return &s.EditorDiffOverview }, decodeSetting[bool])},
	{"editor.mouseWheelZoom", "editor.mouseWheelZoom", replaceSetting(func(s *settings.Settings) *bool { return &s.EditorMouseWheelZoom }, decodeSetting[bool])},
	{"editor.formatOnSave", "editor.formatOnSave", replaceSetting(func(s *settings.Settings) *bool { return &s.EditorFormatOnSave }, decodeSetting[bool])},
	{"files.encoding", "files.encoding", replaceSetting(func(s *settings.Settings) *string { return &s.FilesEncoding }, translatedString(map[string]string{
		"utf8": "utf-8", "utf8bom": "utf-8-bom", "utf16le": "utf-16le", "utf16be": "utf-16be",
		"gbk": "gbk", "gb18030": "gb18030", "big5hkscs": "big5", "big5": "big5", "shiftjis": "shift_jis", "iso88591": "latin1",
	}))},
	{"files.eol", "files.eol", replaceSetting(func(s *settings.Settings) *string { return &s.FilesEOL }, translatedString(map[string]string{
		"\n": "lf", "\r\n": "crlf", "auto": "auto",
	}))},
	{"files.trimTrailingWhitespace", "files.trimTrailingWhitespace", replaceSetting(func(s *settings.Settings) *bool { return &s.FilesTrimTrailing }, decodeSetting[bool])},
	{"files.insertFinalNewline", "files.insertFinalNewline", replaceSetting(func(s *settings.Settings) *bool { return &s.FilesFinalNewline }, decodeSetting[bool])},
	{"files.autoSave", "files.autoSave", replaceSetting(func(s *settings.Settings) *string { return &s.FilesAutoSave }, autoSaveMode)},
	{"files.autoSaveDelay", "files.autoSaveDelay", replaceSetting(func(s *settings.Settings) *int { return &s.FilesAutoSaveDelay }, allowedInt(100, 60000))},
	{"files.exclude", "files.exclude", mergeExclude(func(s *settings.Settings) *[]string { return &s.FilesExclude })},
	{"search.exclude", "search.exclude", mergeExclude(func(s *settings.Settings) *[]string { return &s.SearchExclude })},
	{"search.useIgnoreFiles", "search.useIgnoreFiles", replaceSetting(func(s *settings.Settings) *bool { return &s.SearchUseIgnore }, decodeSetting[bool])},
	{"git.path", "git.path", replaceSetting(func(s *settings.Settings) *string { return &s.GitPath }, gitPath)},
	{"git.autofetch", "git.autofetch", replaceSetting(func(s *settings.Settings) *bool { return &s.GitAutoFetch }, gitAutoFetch)},
	{"git.autofetchPeriod", "git.autofetchPeriod", replaceSetting(func(s *settings.Settings) *int { return &s.GitAutoFetchPeriod }, allowedInt(settings.MinGitAutoFetchPeriod, settings.MaxGitAutoFetchPeriod))},
	{"git.repositoryScanMaxDepth", "git.repositoryScanMaxDepth", replaceSetting(func(s *settings.Settings) *int { return &s.GitRepositoryScanMaxDepth }, allowedInt(settings.MinGitRepositoryScanMaxDepth, settings.MaxGitRepositoryScanMaxDepth))},
	{"git.detectSubmodules", "git.detectSubmodules", replaceSetting(func(s *settings.Settings) *bool { return &s.GitDetectSubmodules }, decodeSetting[bool])},
	{"git.ignoredRepositories", "git.ignoredRepositories", replaceIgnoredRepositories},
	{"git.alwaysSignOff", "git.signoff", replaceSetting(func(s *settings.Settings) *bool { return &s.GitSignoff }, decodeSetting[bool])},
	{"terminal.integrated.fontSize", "terminal.fontSize", replaceSetting(func(s *settings.Settings) *float32 { return &s.TerminalFontSize }, fontSize)},
}

var settingEnums = func() map[string][]string {
	enums := make(map[string][]string)
	for _, key := range settings.Keys() {
		if len(key.Enum) != 0 {
			enums[key.Key] = key.Enum
		}
	}
	return enums
}()

func mapSettings(raw map[string]json.RawMessage, goos string) []mappedSetting {
	var mapped []mappedSetting
	for _, rule := range settingMappings {
		if input, ok := raw[rule.source]; ok {
			if apply := rule.mapTo(input, rule.target); apply != nil {
				mapped = append(mapped, mappedSetting{rule.target, apply})
			}
		}
	}
	if env := decodeTerminalEnv(raw, goos); len(env) > 0 {
		mapped = append(mapped, mappedSetting{"terminal.env", mergeTerminalEnv(env)})
	}
	return mapped
}

func decodeTerminalEnv(raw map[string]json.RawMessage, goos string) map[string]string {
	const prefix = "terminal.integrated.env."
	var key string
	switch goos {
	case "darwin":
		key = prefix + "osx"
	case "linux", "windows":
		key = prefix + goos
	default:
		return nil
	}
	values, ok := decodeSetting[map[string]json.RawMessage](raw[key])
	if !ok {
		return nil
	}
	var env map[string]string
	for name, value := range values {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			continue
		}
		entry, ok := decodeSetting[string](value)
		if !ok || strings.ContainsRune(entry, '\x00') {
			continue
		}
		if env == nil {
			env = make(map[string]string)
		}
		env[name] = entry
	}
	return env
}

func mergeTerminalEnv(incoming map[string]string) func(*settings.Settings) bool {
	return func(s *settings.Settings) bool {
		merged := make(map[string]string, len(s.TerminalEnv)+len(incoming))
		maps.Copy(merged, s.TerminalEnv)
		maps.Copy(merged, incoming)
		if maps.Equal(s.TerminalEnv, merged) {
			return false
		}
		s.TerminalEnv = merged
		return true
	}
}

func replaceSetting[T comparable](field func(*settings.Settings) *T, convert func(json.RawMessage) (T, bool)) func(json.RawMessage, string) func(*settings.Settings) bool {
	return func(raw json.RawMessage, key string) func(*settings.Settings) bool {
		value, ok := convert(raw)
		if !ok {
			return nil
		}
		if allowed, exists := settingEnums[key]; exists {
			name, _ := any(value).(string)
			if !slices.Contains(allowed, name) {
				return nil
			}
		}
		return func(s *settings.Settings) bool {
			current := field(s)
			if *current == value {
				return false
			}
			*current = value
			return true
		}
	}
}

func decodeSetting[T any](raw json.RawMessage) (T, bool) {
	var value *T
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		var zero T
		return zero, false
	}
	return *value, true
}

func fontSize(raw json.RawMessage) (float32, bool) {
	value, ok := decodeSetting[float64](raw)
	return float32(value), ok && value >= 8 && value <= 40
}

func zoomLevel(raw json.RawMessage) (int, bool) {
	level, ok := decodeSetting[float64](raw)
	if !ok || math.IsNaN(level) || math.IsInf(level, 0) || level < -8 || level > 8 {
		return 0, false
	}
	percent := int(math.Round(100 * math.Pow(1.2, level)))
	return settings.ClampWorkbenchZoom(percent), true
}

func allowedInt(minimum, maximum int) func(json.RawMessage) (int, bool) {
	return func(raw json.RawMessage) (int, bool) {
		value, ok := decodeSetting[int](raw)
		return value, ok && value >= minimum && value <= maximum
	}
}

func wordWrapColumn(raw json.RawMessage) (int, bool) {
	value, ok := decodeSetting[int](raw)
	return value, ok && (value == 0 || value >= 40 && value <= 240)
}

func enabledMode(modes ...string) func(json.RawMessage) (bool, bool) {
	return func(raw json.RawMessage) (bool, bool) {
		value, ok := decodeSetting[string](raw)
		if enabled := slices.Contains(modes, value); enabled {
			return true, ok
		}
		return false, ok && value == "off"
	}
}

func translatedString(translations map[string]string) func(json.RawMessage) (string, bool) {
	return func(raw json.RawMessage) (string, bool) {
		value, ok := decodeSetting[string](raw)
		mapped, exists := translations[value]
		return mapped, ok && exists
	}
}

func autoSaveMode(raw json.RawMessage) (string, bool) {
	value, ok := decodeSetting[string](raw)
	if value == "onWindowChange" {
		value = "onFocusChange"
	}
	return value, ok
}

func mergeExclude(field func(*settings.Settings) *[]string) func(json.RawMessage, string) func(*settings.Settings) bool {
	return func(raw json.RawMessage, _ string) func(*settings.Settings) bool {
		values, ok := decodeSetting[map[string]json.RawMessage](raw)
		if !ok {
			return nil
		}
		var patterns []string
		for pattern, enabled := range values {
			if bytes.Equal(bytes.TrimSpace(enabled), []byte("true")) {
				patterns = append(patterns, pattern)
			}
		}
		if len(patterns) == 0 {
			return nil
		}
		slices.Sort(patterns)
		return func(s *settings.Settings) bool {
			current := field(s)
			merged := mergePatterns(*current, patterns)
			if slices.Equal(*current, merged) {
				return false
			}
			*current = merged
			return true
		}
	}
}

func mergePatterns(current, incoming []string) []string {
	var merged []string
	seen := make(map[string]bool, len(current)+len(incoming))
	for _, list := range [][]string{current, incoming} {
		for _, pattern := range list {
			if !seen[pattern] {
				seen[pattern] = true
				merged = append(merged, pattern)
			}
		}
	}
	return merged
}

func gitPath(raw json.RawMessage) (string, bool) {
	if path, ok := decodeSetting[string](raw); ok {
		return path, true
	}
	paths, ok := decodeSetting[[]json.RawMessage](raw)
	if !ok || len(paths) == 0 {
		return "", false
	}
	return decodeSetting[string](paths[0])
}

func gitAutoFetch(raw json.RawMessage) (bool, bool) {
	if enabled, ok := decodeSetting[bool](raw); ok {
		return enabled, true
	}
	mode, ok := decodeSetting[string](raw)
	return mode == "all", ok && mode == "all"
}

func replaceIgnoredRepositories(raw json.RawMessage, _ string) func(*settings.Settings) bool {
	// Decode pointers so a null element cannot become an empty string.
	entries, ok := decodeSetting[[]*string](raw)
	if !ok {
		return nil
	}
	repos := make([]string, len(entries))
	for i, entry := range entries {
		if entry == nil {
			return nil
		}
		repos[i] = *entry
	}
	return func(s *settings.Settings) bool {
		if slices.Equal(s.GitIgnoredRepositories, repos) {
			return false
		}
		s.GitIgnoredRepositories = slices.Clone(repos)
		return true
	}
}
