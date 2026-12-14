package snippets

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

func snippetExtension(name string) string {
	switch ext := filepath.Ext(name); ext {
	case ".json", ".code-snippets":
		if len(filepath.Base(name)) > len(ext) {
			return ext
		}
	}
	return ""
}

func decodeSnippet(name string, raw json.RawMessage, level Level, path string) (Snippet, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return Snippet{}, errors.New("expected a snippet object")
	}
	prefixes, err := decodeStringList(fields["prefix"])
	if err != nil || len(prefixes) == 0 {
		return Snippet{}, errors.New("prefix must be a string or a nonempty array of strings")
	}
	body, err := decodeStringList(fields["body"])
	if err != nil {
		return Snippet{}, fmt.Errorf("body: %w", err)
	}
	var description string
	if raw := fields["description"]; raw != nil {
		lines, err := decodeStringList(raw)
		if err != nil {
			return Snippet{}, fmt.Errorf("description: %w", err)
		}
		description = strings.Join(lines, "\n")
	}
	var languages []string
	if snippetExtension(path) == ".json" {
		languages = []string{strings.TrimSuffix(filepath.Base(path), ".json")}
	} else {
		scope, err := optionalString(fields["scope"])
		if err != nil {
			return Snippet{}, fmt.Errorf("scope: %w", err)
		}
		languages = splitScope(scope)
	}
	return Snippet{name, prefixes, strings.Join(body, "\n"), description, languages, level, path}, nil
}

func decodeStringList(raw json.RawMessage) ([]string, error) {
	if len(raw) > 0 && raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, err
		}
		return []string{text}, nil
	}
	var items []*string
	if err := json.Unmarshal(raw, &items); err != nil || items == nil {
		return nil, errors.New("expected a string or an array of strings")
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		if item == nil {
			return nil, errors.New("expected an array of strings")
		}
		values = append(values, *item)
	}
	return values, nil
}

func optionalString(raw json.RawMessage) (string, error) {
	if raw == nil {
		return "", nil
	}
	var value *string
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return "", errors.New("expected a string")
	}
	return *value, nil
}

func splitScope(scope string) []string {
	var languages []string
	for language := range strings.SplitSeq(scope, ",") {
		if language = strings.TrimSpace(language); language != "" {
			languages = append(languages, language)
		}
	}
	return languages
}

func encodeSnippet(s Snippet, indent string) ([]byte, error) {
	var entry struct {
		Prefix      any    `json:"prefix"`
		Scope       string `json:"scope,omitempty"`
		Body        any    `json:"body"`
		Description string `json:"description,omitempty"`
	}
	entry.Prefix = s.Prefixes
	if len(s.Prefixes) == 1 {
		entry.Prefix = s.Prefixes[0]
	}
	if snippetExtension(s.File) != ".json" {
		entry.Scope = strings.Join(s.Languages, ",")
	}
	entry.Body = s.Body
	if strings.Contains(s.Body, "\n") {
		entry.Body = strings.Split(s.Body, "\n")
	}
	entry.Description = s.Description
	return json.MarshalIndent(entry, indent, "  ")
}
