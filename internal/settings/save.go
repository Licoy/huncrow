package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Save validates settings and atomically persists values that differ from the defaults.
func Save(path string, settings Settings) error {
	values, err := nonDefaultValues(&settings)
	if err != nil {
		return err
	}
	settingsWriteMu.Lock()
	defer settingsWriteMu.Unlock()
	file, missing, err := readSettingsDocument(path)
	if err != nil {
		return err
	}
	var edited []byte
	if missing {
		encoded, err := marshalSettings(values)
		if err != nil {
			return err
		}
		edited = append(encoded, '\n')
	} else {
		var ok bool
		edited, ok = file.editDocument(values)
		if !ok {
			return fmt.Errorf("%s: could not edit settings document", path)
		}
	}
	_, err = writeSettingsDocument(context.Background(), path, file, missing, edited)
	return err
}

func marshalSettings(values map[string]json.RawMessage) ([]byte, error) {
	const theme = "workbench.theme"
	const tabsWrap = "workbench.tabsWrap"
	if values[theme] == nil || values[tabsWrap] == nil {
		return json.MarshalIndent(values, "", "  ")
	}
	keys := slices.Sorted(maps.Keys(values))
	themeIndex, _ := slices.BinarySearch(keys, theme)
	tabsWrapIndex, _ := slices.BinarySearch(keys, tabsWrap)
	copy(keys[tabsWrapIndex:themeIndex], keys[tabsWrapIndex+1:themeIndex+1])
	keys[themeIndex] = tabsWrap

	encoded := []byte{'{'}
	for i, key := range keys {
		if i > 0 {
			encoded = append(encoded, ',')
		}
		encodedKey, err := json.Marshal(key)
		if err != nil {
			return nil, err
		}
		encoded = append(encoded, encodedKey...)
		encoded = append(encoded, ':')
		encoded = append(encoded, values[key]...)
	}
	return json.MarshalIndent(json.RawMessage(append(encoded, '}')), "", "  ")
}

func isLocallySavedSetting(key string) bool {
	return key == proxyKey || key == aiProvidersKey || key == aiCommitMessageKey || key == remoteSSHHostAuthKey
}

func nonDefaultValues(settings *Settings) (map[string]json.RawMessage, error) {
	defaults := Defaults()
	values := make(map[string]json.RawMessage)
	var validated Settings
	for _, field := range fields {
		if isLocallySavedSetting(field.key) {
			continue
		}
		encoded, err := field.encode(settings)
		if err != nil {
			return nil, fmt.Errorf("encode %s: %w", field.key, err)
		}
		if bytes.Equal(encoded, defaultJSON(field, &defaults)) {
			continue
		}
		if err := field.decode(&validated, encoded); err != nil {
			return nil, fmt.Errorf("validate %s: %w", field.key, err)
		}
		values[field.key] = encoded
	}
	return values, nil
}

type textEdit struct {
	start, end int
	text       []byte
}

func (file document) editDocument(values map[string]json.RawMessage) ([]byte, bool) {
	var edits []textEdit
	var lastRemaining *property
	seen := make(map[string]bool, len(values))
	defaults := Defaults()
	keepDefaults := file.hasColorSettings(values) || values[lspServersKey] != nil || slices.ContainsFunc(file.properties, func(property property) bool {
		return property.key == lspServersKey
	})
	for i := range file.properties {
		property := &file.properties[i]
		field, known := fieldsByKey[property.key]
		known = known && !isLocallySavedSetting(property.key)
		value := values[property.key]
		keepDefault := isFormatSetting(property.key) || keepDefaults && !isColorSetting(property.key)
		if known && value == nil && keepDefault && equivalentValue(property.value, field, defaultJSON(field, &defaults)) {
			lastRemaining = property
			continue
		}
		if known {
			edit, ok := file.editProperty(*property, field, value)
			if !ok {
				return nil, false
			}
			edits = append(edits, edit...)
		}
		if !known || value != nil {
			lastRemaining = property
		}
		seen[property.key] = true
	}
	additions := newProperties(values, seen)
	hadTrailing := file.hasTrailingComma()
	if lastRemaining != nil {
		edits = append(edits, editComma(*lastRemaining, len(additions) > 0 || hadTrailing)...)
	}
	if len(additions) > 0 {
		edits = append(edits, insertProperties(file.source, file.close, additions, hadTrailing))
	}
	if len(edits) == 0 {
		return file.source, true
	}
	edited, ok := applyEdits(file.source, edits)
	if !ok {
		return nil, false
	}
	_, warning := parseDocument(edited)
	return edited, warning == nil
}

func (file document) editProperty(property property, field settingField, value json.RawMessage) ([]textEdit, bool) {
	if value != nil && equivalentValue(property.value, field, value) {
		return nil, true
	}
	if isFormatSetting(property.key) || isRemoteSSHSetting(property.key) {
		return file.editCommentedSetting(property, value)
	}
	switch property.key {
	case aiProvidersKey:
		return file.editAIProviders(property, value)
	case aiCommitMessageKey:
		return file.editAIObject(property, value, aiCommitMessageFields)
	case remoteSSHHostAuthKey:
		return file.editRemoteSSHHostAuth(property, value)
	case colorThemeKey, colorCustomizationsKey, gitHostingKindKey, lspServersKey, aiEnabledKey, aiDefaultAgentKey, aiAgentsKey,
		gitCommitMessagePromptKey, gitCommitMessageHistoryKey:
		return file.editCommentedSetting(property, value)
	}
	if value != nil {
		return []textEdit{file.keepComments(textEdit{property.valueStart, property.end, value})}, true
	}
	if edits, ok := removeProperty(file, property); ok {
		return edits, true
	}
	return file.removePropertyTokens(property), true
}

func (file document) addProperty(key string, value []byte) []textEdit {
	var edits []textEdit
	if len(file.properties) > 0 {
		edits = editComma(file.properties[len(file.properties)-1], true)
	}
	addition := "  " + strconv.Quote(key) + ": " + string(value)
	return append(edits, insertProperties(file.source, file.close, []string{addition}, file.hasTrailingComma()))
}

func equivalentValue(raw []byte, field settingField, value []byte) bool {
	if bytes.Equal(raw, value) {
		return true
	}
	var parsed Settings
	if err := field.decode(&parsed, raw); err != nil {
		return false
	}
	encoded, err := field.encode(&parsed)
	return err == nil && (bytes.Equal(value, encoded) || field.key == lspServersKey && equivalentJSON(value, encoded))
}

func removeProperty(file document, property property) ([]textEdit, bool) {
	masked := file.masked
	start := lineStart(masked, property.start)
	end := len(masked)
	if nextLine := bytes.IndexAny(masked[property.end:], lineBreaks); nextLine >= 0 {
		end = afterLineBreak(masked, property.end+nextLine)
	}
	for _, comment := range file.comments {
		if start < comment.end && end > comment.start && bytes.HasPrefix(file.source[comment.start:comment.end], []byte("/*")) {
			return nil, false
		}
	}
	lastToken := property.end
	if property.comma >= 0 && property.comma < end {
		lastToken = property.comma + 1
	}
	if skipSpace(masked, start) != property.start || skipSpace(masked, lastToken) < end {
		return nil, false
	}
	edits := []textEdit{{start: start, end: end}}
	if property.comma >= end {
		edits = append(edits, textEdit{start: property.comma, end: property.comma + 1})
	}
	return edits, true
}

func (file document) hasTrailingComma() bool {
	return len(file.properties) > 0 && file.properties[len(file.properties)-1].comma >= 0
}

func editComma(property property, wanted bool) []textEdit {
	switch {
	case wanted && property.comma < 0:
		return []textEdit{{property.end, property.end, []byte{','}}}
	case !wanted && property.comma >= 0:
		return []textEdit{{start: property.comma, end: property.comma + 1}}
	default:
		return nil
	}
}

func newProperties(values map[string]json.RawMessage, seen map[string]bool) []string {
	var properties []string
	for _, field := range fields {
		if value := values[field.key]; value != nil && !seen[field.key] {
			properties = append(properties, "  "+strconv.Quote(field.key)+": "+string(value))
		}
	}
	return properties
}

func insertProperties(source []byte, close int, properties []string, trailing bool) textEdit {
	newline := "\n"
	if firstBreak := bytes.IndexAny(source, lineBreaks); firstBreak >= 0 {
		newline = string(source[firstBreak:afterLineBreak(source, firstBreak)])
	}
	pos := lineStart(source, close)
	content := strings.Join(properties, ","+newline)
	if trailing {
		content += ","
	}
	if skipSpace(source, pos) < close {
		pos = close
		content = newline + content
	}
	return textEdit{pos, pos, []byte(content + newline)}
}

func lineStart(source []byte, offset int) int {
	return bytes.LastIndexAny(source[:offset], lineBreaks) + 1
}

func afterLineBreak(source []byte, offset int) int {
	if source[offset] == '\r' && offset+1 < len(source) && source[offset+1] == '\n' {
		return offset + 2
	}
	return offset + 1
}

func applyEdits(source []byte, edits []textEdit) ([]byte, bool) {
	slices.SortStableFunc(edits, func(a, b textEdit) int {
		return a.start - b.start
	})
	var result []byte
	offset := 0
	for _, edit := range edits {
		if edit.start < offset {
			return nil, false
		}
		result = append(result, source[offset:edit.start]...)
		result = append(result, edit.text...)
		offset = edit.end
	}
	return append(result, source[offset:]...), true
}
