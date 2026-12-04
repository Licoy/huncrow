package settings

import (
	"encoding/json"
	"fmt"
)

// SaveAIProvider writes one provider's metadata without changing other providers.
func SaveAIProvider(path, id string, provider AIProvider) error {
	if field, err := provider.Validate(id); err != nil {
		return fmt.Errorf("%s.%q.%s: %w", aiProvidersKey, id, field, err)
	}
	entry, err := json.Marshal(provider.normalized())
	if err != nil {
		return err
	}
	return updateAIEntry(path, aiProvidersKey, id, entry)
}

// RemoveAIProvider deletes the provider's settings entry.
func RemoveAIProvider(path, id string) error {
	if err := validateAIProviderID(id); err != nil {
		return fmt.Errorf("%s.%q: %w", aiProvidersKey, id, err)
	}
	return updateAIEntry(path, aiProvidersKey, id, nil)
}

// SaveAICommitMessage writes the commit message generation target.
func SaveAICommitMessage(path string, cfg AICommitMessage) error {
	if field, err := cfg.Validate(); err != nil {
		return fmt.Errorf("%s.%s: %w", aiCommitMessageKey, field, err)
	}
	cfg.Backend = cfg.EffectiveBackend()
	return updateAISetting(path, aiCommitMessageKey, func(previous json.RawMessage) (json.RawMessage, error) {
		if previous == nil && cfg == (AICommitMessage{Backend: AICommitBackendACP}) {
			return nil, nil
		}
		return json.Marshal(cfg)
	})
}

func (file document) editAIProviders(setting property, value json.RawMessage) ([]textEdit, bool) {
	if value == nil {
		return file.removePropertyKeepingComments(setting), true
	}
	if setting.value[0] != '{' {
		return []textEdit{file.keepComments(textEdit{setting.valueStart, setting.end, value})}, true
	}
	nested, warning := parseDocument(file.source[setting.valueStart:setting.end])
	var entries map[string]json.RawMessage
	if warning != nil || json.Unmarshal(value, &entries) != nil {
		return nil, false
	}
	edited, ok := nested.editMapEntriesWith(entries, false, func(property property, entry json.RawMessage) ([]textEdit, bool) {
		if equivalentJSON(property.value, entry) {
			return nil, true
		}
		return nested.editAIObject(property, entry, aiProviderFields)
	})
	return []textEdit{{setting.valueStart, setting.end, edited}}, ok
}

func (file document) editAIObject(property property, value json.RawMessage, fields []string) ([]textEdit, bool) {
	if value == nil {
		return file.removePropertyKeepingComments(property), true
	}
	if property.value[0] != '{' {
		return []textEdit{file.keepComments(textEdit{property.valueStart, property.end, value})}, true
	}
	nested, warning := parseDocument(file.source[property.valueStart:property.end])
	entries := make(map[string]json.RawMessage)
	if warning != nil || json.Unmarshal(value, &entries) != nil {
		return nil, false
	}
	for _, previous := range nested.properties {
		if _, present := entries[previous.key]; !present && isAIObjectField(previous.key, fields) {
			entries[previous.key] = nil
		}
	}
	edited, ok := nested.editMapEntries(entries, equivalentJSON, true)
	return []textEdit{{property.valueStart, property.end, edited}}, ok
}
