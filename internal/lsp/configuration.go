package lsp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"strings"
)

const didChangeConfiguration = "workspace/didChangeConfiguration"

// builtinConfiguration holds, by server name, the settings a server needs for
// features the editor has and the server leaves off. The workspace's and the
// user's settings override it.
var builtinConfiguration = map[string]map[string]any{
	"gopls": {"gopls": map[string]any{"semanticTokens": true}},
}

// effectiveConfiguration is the tree s sees under the workspace's global one.
func (s *server) effectiveConfiguration(global map[string]any) map[string]any {
	return mergeConfiguration(mergeConfiguration(builtinConfiguration[s.spec.Name], global), s.settings)
}

// SetConfiguration replaces the settings tree that answers
// workspace/configuration. settings must be a JSON object such as
// {"python":{"pythonPath":"/x/bin/python"}}; nil clears it. Running servers
// receive workspace/didChangeConfiguration with their own settings applied.
// Safe for concurrent use before or after servers start.
func (m *Manager) SetConfiguration(settings json.RawMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return nil
	}
	object, err := decodeConfiguration(settings)
	if err != nil {
		return err
	}
	if reflect.DeepEqual(m.configuration, object) {
		return nil
	}
	m.configuration = object
	for _, s := range m.servers {
		if s.session == nil {
			continue
		}
		if err := s.session.notifyConfiguration(s.effectiveConfiguration(object)); err != nil {
			m.enqueueEvent(func() { m.report(fmt.Errorf("lsp: %s: %w", didChangeConfiguration, err)) })
		}
	}
	return nil
}

func (s *serverSession) notifyConfiguration(settings map[string]any) error {
	return s.rpc.notify(didChangeConfiguration, map[string]any{"settings": settings})
}

// configurationSnapshot returns an immutable effective tree for one request.
func (m *Manager) configurationSnapshot(s *server) map[string]any {
	m.mu.Lock()
	object := m.configuration
	m.mu.Unlock()
	return s.effectiveConfiguration(object)
}

func decodeConfiguration(settings json.RawMessage) (map[string]any, error) {
	if settings == nil {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(settings))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil {
		return nil, fmt.Errorf("lsp: decode configuration: %w", err)
	}
	if object == nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return nil, errors.New("lsp: configuration must be a single JSON object")
	}
	return object, nil
}

func mergeConfiguration(global, overlay map[string]any) map[string]any {
	if global == nil {
		return overlay
	}
	if len(overlay) == 0 {
		return global
	}
	merged := maps.Clone(global)
	for key, value := range overlay {
		base, baseObject := global[key].(map[string]any)
		patch, overlayObject := value.(map[string]any)
		if baseObject && overlayObject {
			value = mergeConfiguration(base, patch)
		}
		merged[key] = value
	}
	return merged
}

func configurationSection(settings map[string]any, section string) any {
	if section == "" {
		return settings
	}
	var value any = settings
	for key := range strings.SplitSeq(section, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[key]
	}
	return value
}
