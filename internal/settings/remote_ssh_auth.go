package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/Licoy/huncrow/internal/remoteuri"
)

// Supported per-host Remote SSH authentication modes. An empty mode lets
// OpenSSH use its default authentication order.
const (
	RemoteSSHAuthAuto     = ""
	RemoteSSHAuthKey      = "key"
	RemoteSSHAuthPassword = "password"
)

// RemoteSSHHostAuth stores per-host SSH authentication metadata and an opaque
// system credential reference. Plaintext passwords are never stored here.
// It is a plain value type; mutate on a single goroutine.
type RemoteSSHHostAuth struct {
	AuthType      string `json:"authType,omitempty"`
	CredentialRef string `json:"credentialRef,omitempty"`
}

// NormalizeRemoteSSHHostKey canonicalizes an SSH host alias or authority key,
// normalizing the host portion to lowercase while preserving username case.
func NormalizeRemoteSSHHostKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if canon, ok := remoteuri.NormalizeAuthority(trimmed); ok {
		return canon
	}
	if at := strings.LastIndexByte(trimmed, '@'); at > 0 && at+1 < len(trimmed) {
		return trimmed[:at] + "@" + strings.ToLower(trimmed[at+1:])
	}
	return strings.ToLower(trimmed)
}

// Validate returns the field name and error for the first invalid value.
func (a RemoteSSHHostAuth) Validate(hostKey string) (field string, err error) {
	if err := validateRemoteSSHHostKey(hostKey); err != nil {
		return "host", err
	}
	switch a.AuthType {
	case RemoteSSHAuthAuto, RemoteSSHAuthKey, RemoteSSHAuthPassword:
	default:
		return "authType", errors.New("expected key or password")
	}
	if len(a.CredentialRef) > 64 || strings.Trim(a.CredentialRef, "0123456789abcdefABCDEF") != "" {
		return "credentialRef", errors.New("expected a hexadecimal reference of at most 64 characters")
	}
	return "", nil
}

func (a RemoteSSHHostAuth) normalized() RemoteSSHHostAuth {
	if a.AuthType == RemoteSSHAuthKey {
		a.CredentialRef = ""
	}
	return a
}

func (a RemoteSSHHostAuth) isZero() bool {
	return a.AuthType == RemoteSSHAuthAuto && a.CredentialRef == ""
}

func validateRemoteSSHHostKey(hostKey string) error {
	if hostKey == "" || len(hostKey) > 256 || strings.TrimSpace(hostKey) != hostKey ||
		strings.ContainsFunc(hostKey, unicode.IsControl) || strings.ContainsAny(hostKey, " \t") {
		return errors.New("expected a non-empty host key without whitespace or control characters")
	}
	return nil
}

var remoteSSHHostAuthFields = []string{"authType", "credentialRef", "password"}

func decodeRemoteSSHHostAuthObject(raw []byte, target *RemoteSSHHostAuth) error {
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	if entries == nil {
		return errors.New("expected an object")
	}
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		if !isAIObjectField(key, remoteSSHHostAuthFields) {
			continue
		}
		if strings.EqualFold(key, "password") {
			return errors.New("password: plaintext passwords are forbidden")
		}
		if containsNull(entries[key]) {
			return fmt.Errorf("%s: null is not supported", key)
		}
	}
	return json.Unmarshal(raw, target)
}

func remoteSSHHostAuthField() settingField {
	entry := field(remoteSSHHostAuthKey, func(s *Settings) *map[string]RemoteSSHHostAuth { return &s.RemoteSSHHostAuth }, nil)
	entry.decode = func(s *Settings, raw []byte) error {
		var entries map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil {
			return err
		}
		if entries == nil {
			return errors.New("expected an object")
		}
		hosts := make(map[string]RemoteSSHHostAuth, len(entries))
		for _, hostKey := range slices.Sorted(maps.Keys(entries)) {
			var auth RemoteSSHHostAuth
			if err := decodeRemoteSSHHostAuthObject(entries[hostKey], &auth); err != nil {
				return fmt.Errorf("%q: %w", hostKey, err)
			}
			if fieldName, err := auth.Validate(hostKey); err != nil {
				return fmt.Errorf("%q.%s: %w", hostKey, fieldName, err)
			}
			canon := NormalizeRemoteSSHHostKey(hostKey)
			norm := auth.normalized()
			if !norm.isZero() {
				hosts[canon] = norm
			}
		}
		s.RemoteSSHHostAuth = hosts
		return nil
	}
	entry.encode = func(s *Settings) ([]byte, error) {
		hosts := make(map[string]RemoteSSHHostAuth, len(s.RemoteSSHHostAuth))
		for hostKey, auth := range s.RemoteSSHHostAuth {
			canon := NormalizeRemoteSSHHostKey(hostKey)
			if canon == "" {
				continue
			}
			norm := auth.normalized()
			if !norm.isZero() {
				hosts[canon] = norm
			}
		}
		return json.Marshal(hosts)
	}
	return entry
}

// SaveRemoteSSHHostAuth writes one host's SSH authentication metadata without
// changing other hosts or stripping JSONC comments. Passing a zero-value auth
// removes the host entry.
func SaveRemoteSSHHostAuth(path, hostKey string, auth RemoteSSHHostAuth) error {
	canon := NormalizeRemoteSSHHostKey(hostKey)
	if fieldName, err := auth.Validate(canon); err != nil {
		return fmt.Errorf("%s.%q.%s: %w", remoteSSHHostAuthKey, hostKey, fieldName, err)
	}
	norm := auth.normalized()
	if norm.isZero() {
		return RemoveRemoteSSHHostAuth(path, canon)
	}
	encoded, err := json.Marshal(norm)
	if err != nil {
		return err
	}
	return updateRemoteSSHHostAuthEntry(path, canon, encoded)
}

// RemoveRemoteSSHHostAuth removes the authentication metadata for hostKey.
func RemoveRemoteSSHHostAuth(path, hostKey string) error {
	canon := NormalizeRemoteSSHHostKey(hostKey)
	if err := validateRemoteSSHHostKey(canon); err != nil {
		return fmt.Errorf("%s.%q: %w", remoteSSHHostAuthKey, hostKey, err)
	}
	return updateRemoteSSHHostAuthEntry(path, canon, nil)
}

func updateRemoteSSHHostAuthEntry(path, canonKey string, entry json.RawMessage) error {
	return updateAISetting(path, remoteSSHHostAuthKey, func(previous json.RawMessage) (json.RawMessage, error) {
		entries := make(map[string]json.RawMessage)
		if previous != nil {
			if err := json.Unmarshal(previous, &entries); err != nil {
				return nil, fmt.Errorf("%s: %w", remoteSSHHostAuthKey, err)
			}
			if entries == nil {
				return nil, fmt.Errorf("%s: expected an object", remoteSSHHostAuthKey)
			}
		}
		// Remove any existing key that canonicalizes to the same hostKey to avoid duplicates.
		existed := false
		for k := range entries {
			if NormalizeRemoteSSHHostKey(k) == canonKey {
				delete(entries, k)
				existed = true
			}
		}
		if entry == nil {
			if !existed {
				return nil, nil
			}
			if len(entries) == 0 {
				return json.RawMessage("{}"), nil
			}
		} else {
			entries[canonKey] = entry
		}
		return json.Marshal(entries)
	})
}

func (file document) editRemoteSSHHostAuth(setting property, value json.RawMessage) ([]textEdit, bool) {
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
		return nested.editAIObject(property, entry, remoteSSHHostAuthFields)
	})
	return []textEdit{{setting.valueStart, setting.end, edited}}, ok
}
