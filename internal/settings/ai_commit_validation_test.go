package settings

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestAIProvidersValidation(t *testing.T) {
	const baseURL = "https://api.example.test/v1"
	tooManyModels := make([]string, AIModelsMax+1)
	for i := range tooManyModels {
		tooManyModels[i] = "model"
	}
	for _, tc := range []struct {
		name  string
		id    string
		field string
		entry AIProvider
	}{
		{"id", "Bad ID", "id", AIProvider{}},
		{"format", "p", "format", AIProvider{Format: "other"}},
		{"ftp", "p", "baseUrl", AIProvider{BaseURL: "ftp://api.example.test"}},
		{"userinfo", "p", "baseUrl", AIProvider{BaseURL: "https://user:pass@api.example.test"}},
		{"empty host", "p", "baseUrl", AIProvider{BaseURL: "http://:8080"}},
		{"url control", "p", "baseUrl", AIProvider{BaseURL: baseURL + "/\u0085"}},
		{"url NUL", "p", "baseUrl", AIProvider{BaseURL: baseURL + "\x00"}},
		{"authorization", "p", "headers", AIProvider{Headers: map[string]string{"aUtHoRiZaTiOn": "value"}}},
		{"api key header", "p", "headers", AIProvider{Headers: map[string]string{"x-api-key": "value"}}},
		{"empty header name", "p", "headers", AIProvider{Headers: map[string]string{"": "value"}}},
		{"blank header name", "p", "headers", AIProvider{Headers: map[string]string{" \t": "value"}}},
		{"padded authorization", "p", "headers", AIProvider{Headers: map[string]string{"Authorization ": "value"}}},
		{"padded api key header", "p", "headers", AIProvider{Headers: map[string]string{" x-api-key": "value"}}},
		{"space in header name", "p", "headers", AIProvider{Headers: map[string]string{"X Client": "value"}}},
		{"colon in header name", "p", "headers", AIProvider{Headers: map[string]string{"X:Client": "value"}}},
		{"control in header name", "p", "headers", AIProvider{Headers: map[string]string{"X-Client\x7f": "value"}}},
		{"non-ASCII header name", "p", "headers", AIProvider{Headers: map[string]string{"X-客户端": "value"}}},
		{"separator in header name", "p", "headers", AIProvider{Headers: map[string]string{"X/Client": "value"}}},
		{"header CR", "p", "headers", AIProvider{Headers: map[string]string{"X-Client": "before\rafter"}}},
		{"header LF", "p", "headers", AIProvider{Headers: map[string]string{"X-Client\n": "value"}}},
		{"header NUL", "p", "headers", AIProvider{Headers: map[string]string{"X-Client": "before\x00after"}}},
		{"too many models", "p", "models", AIProvider{Models: tooManyModels}},
		{"empty model", "p", "models", AIProvider{Models: []string{""}}},
		{"model NUL", "p", "models", AIProvider{Models: []string{"a\x00b"}}},
		{"default model NUL", "p", "model", AIProvider{Model: "x\x00y"}},
		{"reference syntax", "p", "credentialRef", AIProvider{CredentialRef: "abcd-efgh"}},
		{"reference length", "p", "credentialRef", AIProvider{CredentialRef: strings.Repeat("b", 65)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := tc.entry
			if provider.BaseURL == "" {
				provider.BaseURL = baseURL
			}
			if field, err := provider.Validate(tc.id); field != tc.field || err == nil {
				t.Fatalf("Validate = (%q, %v), want %q with error", field, err, tc.field)
			}
			assertCommitSettingWarning(t, aiProvidersKey,
				marshalCommitSetting(t, map[string]AIProvider{tc.id: provider}), tc.field)
			path := writeSettings(t, "{}")
			assertCommitSaveError(t, SaveAIProvider(path, tc.id, provider), aiProvidersKey+"."+marshalCommitSetting(t, tc.id)+"."+tc.field)
			next := Defaults()
			next.AIProviders[tc.id] = provider
			if err := Save(path, next); err != nil {
				t.Fatalf("full Save should ignore ai.providers: %v", err)
			}
			assertLoadedSettings(t, path, Defaults(), nil)
		})
	}

	t.Run("null settings", func(t *testing.T) {
		assertCommitSettingWarning(t, aiProvidersKey, "null", "expected an object")
		assertCommitSettingWarning(t, aiProvidersKey, `{"p":null}`, `"p": expected an object`)
		assertCommitSettingWarning(t, aiProvidersKey, `{"p":{"models":null}}`, "models: null is not supported")
		assertCommitSettingWarning(t, aiProvidersKey, `{"p":{"headers":{"X-Client":null}}}`, "headers: null is not supported")

		const source = `{"ai.providers":null}`
		path := writeSettings(t, source)
		assertCommitSaveError(t, SaveAIProvider(path, "p", AIProvider{BaseURL: baseURL}), aiProvidersKey+": expected an object")
		data, err := os.ReadFile(path)
		if err != nil || string(data) != source {
			t.Fatalf("failed save changed the settings file, read error = %v", err)
		}
	})

	t.Run("plaintext field", func(t *testing.T) {
		for _, key := range []string{"apiKey", "APIKEY"} {
			raw := `{"p":{"baseUrl":"` + baseURL + `","` + key + `":"plain-placeholder","future":true}}`
			assertCommitSettingWarning(t, aiProvidersKey, raw, "apiKey")
			path := writeSettings(t, `{"ai.providers":`+raw+`}`)
			if err := SaveAIProvider(path, "p", AIProvider{BaseURL: baseURL}); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil || strings.Contains(string(data), "plain-placeholder") || !strings.Contains(string(data), `"future":true`) {
				t.Fatalf("provider replacement failed to remove plaintext and preserve unknown metadata, read error = %v", err)
			}
		}
	})

	t.Run("supported protocols and upper bounds", func(t *testing.T) {
		raw := `{"ai.providers":{"p":{"baseUrl":"` + baseURL + `","format":"anthropic","legacyMaxTokens":true}}}`
		fromFile := Defaults()
		fromFile.AIProviders["p"] = AIProvider{BaseURL: baseURL, Format: AIProviderFormatAnthropic}
		assertLoadedSettings(t, writeSettings(t, raw), fromFile, nil)

		path := writeSettings(t, "{}")
		want := Defaults()
		for i, format := range []string{"", AIProviderFormatChat, AIProviderFormatResponses, AIProviderFormatAnthropic} {
			id := string(rune('a' + i))
			provider := AIProvider{
				BaseURL: "http://[::1]:8080", Format: format, Models: make([]string, AIModelsMax),
				Headers:       map[string]string{"X-Test.123!#$%&'*+^_`|~": "value"},
				CredentialRef: strings.Repeat("AB", 32), LegacyMaxTokens: true,
			}
			for j := range provider.Models {
				provider.Models[j] = "model"
			}
			if err := SaveAIProvider(path, id, provider); err != nil {
				t.Fatal(err)
			}
			want.AIProviders[id] = provider
		}
		if err := Save(path, Defaults()); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"c", "d"} {
			provider := want.AIProviders[id]
			provider.LegacyMaxTokens = false
			want.AIProviders[id] = provider
		}
		assertLoadedSettings(t, path, want, nil)
		assertCommitSaveError(t, RemoveAIProvider(path, "Bad ID"), aiProvidersKey)
		assertLoadedSettings(t, path, want, nil)
	})
}

func TestAICommitMessageValidation(t *testing.T) {
	t.Run("null settings", func(t *testing.T) {
		assertCommitSettingWarning(t, aiCommitMessageKey, "null", "expected an object")
		assertCommitSettingWarning(t, aiCommitMessageKey, `{"backend":null}`, "backend: null is not supported")
	})

	for _, tc := range []struct {
		name  string
		field string
		cfg   AICommitMessage
	}{
		{"backend", "backend", AICommitMessage{Backend: "unknown"}},
		{"agent", "agent", AICommitMessage{Agent: "Agent ID"}},
		{"provider", "provider", AICommitMessage{Provider: "Provider ID"}},
		{"model NUL", "model", AICommitMessage{Model: "m\x00"}},
		{"model control", "model", AICommitMessage{Model: "m\u0085"}},
		{"thought NUL", "thoughtLevel", AICommitMessage{ThoughtLevel: "level\x00"}},
		{"thought control", "thoughtLevel", AICommitMessage{ThoughtLevel: "level\n"}},
		{"provider thought", "thoughtLevel", AICommitMessage{Backend: AICommitBackendProvider, ThoughtLevel: "max"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if field, err := tc.cfg.Validate(); field != tc.field || err == nil {
				t.Fatalf("Validate = (%q, %v), want %q with error", field, err, tc.field)
			}
			path := writeSettings(t, "{}")
			assertCommitSaveError(t, SaveAICommitMessage(path, tc.cfg), aiCommitMessageKey+"."+tc.field)
			next := Defaults()
			next.AICommitMessage = tc.cfg
			if err := Save(path, next); err != nil {
				t.Fatalf("full Save should ignore ai.commitMessage: %v", err)
			}
			assertLoadedSettings(t, path, Defaults(), nil)
			assertCommitSettingWarning(t, aiCommitMessageKey, marshalCommitSetting(t, tc.cfg), tc.field)
		})
	}
	for _, level := range []string{"", AIEffortNone, AIEffortLow, AIEffortMedium, AIEffortHigh, AIEffortXHigh} {
		cfg := AICommitMessage{Backend: AICommitBackendProvider, Provider: "not-configured", ThoughtLevel: level}
		if field, err := cfg.Validate(); err != nil {
			t.Errorf("Validate level %q = (%q, %v)", level, field, err)
		}
	}
}

func marshalCommitSetting(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func assertCommitSettingWarning(t *testing.T, key, raw, field string) {
	t.Helper()
	path := writeSettings(t, `{"`+key+`":`+raw+`}`)
	set, warnings, err := Load(path)
	if err != nil || !reflect.DeepEqual(set, Defaults()) {
		t.Fatalf("Load invalid %s: expected defaults, error = %v", key, err)
	}
	if len(warnings) != 1 || warnings[0].Key != key || warnings[0].Line != 1 ||
		!strings.Contains(warnings[0].Msg, field) || strings.Contains(warnings[0].Msg, "plain-placeholder") {
		t.Fatalf("Load warnings = %v, want a warning for %q with field %q", warnings, key, field)
	}
}

func assertCommitSaveError(t *testing.T, err error, field string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), field) {
		t.Fatalf("save error = %v, want field %q", err, field)
	}
}
