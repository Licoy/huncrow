package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAIProvidersDefaultsAndRoundTrip(t *testing.T) {
	defaults := Defaults()
	if defaults.AIProviders == nil || len(defaults.AIProviders) != 0 ||
		defaults.AICommitMessage.EffectiveBackend() != AICommitBackendACP ||
		defaults.GitCommitMessagePrompt != "" || !defaults.GitCommitMessageIncludeHistory {
		t.Fatalf("unexpected defaults for commit message settings")
	}
	assertLoadedSettings(t, filepath.Join(t.TempDir(), "missing.jsonc"), defaults, nil)
	assertLoadedSettings(t, writeSettings(t, "{}"), defaults, nil)
	legacy := defaults.Clone()
	legacy.AIEnabled = false
	legacy.GitSignoff = true
	assertLoadedSettings(t, writeSettings(t, `{"ai.enabled":false,"git.signoff":true}`), legacy, nil)

	const source = `{
  "ai.enabled": false,
  "ai.defaultAgent": "codex",
  "ai.agents": {"codex":{"options":{"model":"m2"}}},
  "git.autofetch": true,
  "ai.providers": {
    "old": {
      "name": "Before",
      "baseUrl": "https://api.example.test/v1", // keep base URL comment
      "models": ["one"],
      "headers": {"X-Client": "test"},
      "credentialRef": "beef",
      "future": {"value":null},
    }, // keep old provider comment
  },
  "future.option": ["opaque",],
}
`
	path := writeSettings(t, source)
	want := Defaults()
	want.AIEnabled = false
	want.AIDefaultAgent = AIAgentCodex
	want.AIAgents[AIAgentCodex] = AIAgent{Options: map[string]string{"model": "m2"}}
	want.GitAutoFetch = true
	old := AIProvider{
		Name: "Before", BaseURL: "https://api.example.test/v1", Models: []string{"one"},
		Headers: map[string]string{"X-Client": "test"}, CredentialRef: "beef",
	}
	want.AIProviders["old"] = old
	warningKeys := []string{"future.option"}
	assertLoadedSettings(t, path, want, warningKeys)

	t.Run("clone", func(t *testing.T) {
		clone := want.Clone()
		clone.AIProviders["old"].Models[0] = "two"
		clone.AIProviders["old"].Headers["X-Client"] = "changed"
		clone.AIProviders["new"] = AIProvider{}
		if len(want.AIProviders) != 1 || want.AIProviders["old"].Models[0] != "one" ||
			want.AIProviders["old"].Headers["X-Client"] != "test" {
			t.Fatal("provider clone shares mutable data with its source")
		}
	})

	old.Name = "After"
	old.Model = "one"
	if err := SaveAIProvider(path, "old", old); err != nil {
		t.Fatal(err)
	}
	want.AIProviders["old"] = old
	added := AIProvider{Format: AIProviderFormatResponses, BaseURL: "http://localhost:8080/v1", LegacyMaxTokens: true}
	if err := SaveAIProvider(path, "local", added); err != nil {
		t.Fatal(err)
	}
	added.LegacyMaxTokens = false
	want.AIProviders["local"] = added
	assertLoadedSettings(t, path, want, warningKeys)
	assertCommitSettingsText(t, path, `"future": {"value":null}`, "// keep base URL comment",
		"// keep old provider comment", `"future.option": ["opaque",]`)

	if err := RemoveAIProvider(path, "old"); err != nil {
		t.Fatal(err)
	}
	delete(want.AIProviders, "old")
	assertLoadedSettings(t, path, want, warningKeys)
	assertCommitSettingsText(t, path, "// keep base URL comment", "// keep old provider comment", `"future.option": ["opaque",]`)
}

func TestAICommitMessageRoundTrip(t *testing.T) {
	const source = `{
  "ai.commitMessage": {
    "agent": "codex", // keep target comment
    "futureTarget": [null, 1],
  },
  "ai.providers": {"p":{"baseUrl":"https://api.example.test","credentialRef":"aa"}},
  "git.commitMessagePrompt": "style",
  "git.commitMessageIncludeHistory": false,
}
`
	path := writeSettings(t, source)
	want := Defaults()
	want.AIProviders["p"] = AIProvider{BaseURL: "https://api.example.test", CredentialRef: "aa"}
	want.AICommitMessage = AICommitMessage{Agent: AIAgentCodex}
	want.GitCommitMessagePrompt = "style"
	want.GitCommitMessageIncludeHistory = false
	assertLoadedSettings(t, path, want, nil)
	if want.AICommitMessage.EffectiveBackend() != AICommitBackendACP {
		t.Fatal("empty backend does not select ACP")
	}

	want.AICommitMessage = AICommitMessage{Backend: AICommitBackendProvider, Provider: "p", Model: "m", ThoughtLevel: AIEffortXHigh}
	if err := SaveAICommitMessage(path, want.AICommitMessage); err != nil {
		t.Fatal(err)
	}
	assertLoadedSettings(t, path, want, nil)
	want.AICommitMessage = AICommitMessage{Backend: AICommitBackendACP, Agent: "codex", ThoughtLevel: "agent-defined"}
	if err := SaveAICommitMessage(path, want.AICommitMessage); err != nil {
		t.Fatal(err)
	}
	assertLoadedSettings(t, path, want, nil)

	want.AICommitMessage = AICommitMessage{Backend: AICommitBackendACP}
	if err := SaveAICommitMessage(path, AICommitMessage{}); err != nil {
		t.Fatal(err)
	}
	assertLoadedSettings(t, path, want, nil)
	assertCommitSettingsText(t, path, "// keep target comment", `"futureTarget": [null, 1]`)

	t.Run("full Save preserves existing ai.providers and ai.commitMessage", func(t *testing.T) {
		path := writeSettings(t, "{}")
		windowBStale := Defaults()

		prov := AIProvider{Name: "OpenAI", Format: AIProviderFormatChat, BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini", CredentialRef: "aabb"}
		if err := SaveAIProvider(path, "openai", prov); err != nil {
			t.Fatal(err)
		}
		target := AICommitMessage{Backend: AICommitBackendProvider, Provider: "openai", Model: "gpt-4o-mini", ThoughtLevel: AIEffortLow}
		if err := SaveAICommitMessage(path, target); err != nil {
			t.Fatal(err)
		}

		// Window B saves an unrelated setting using its stale snapshot (missing provider and commit target).
		windowBStale.EditorWordWrap = true
		if err := Save(path, windowBStale); err != nil {
			t.Fatal(err)
		}
		want := Defaults()
		want.EditorWordWrap = true
		want.AIProviders["openai"] = prov
		want.AICommitMessage = target
		assertLoadedSettings(t, path, want, nil)

		// Window B captures a snapshot that includes "openai", then Window A removes "openai".
		windowBWithOld := want.Clone()
		if err := RemoveAIProvider(path, "openai"); err != nil {
			t.Fatal(err)
		}
		// Window B saves an unrelated setting using the stale snapshot; removed provider must not resurrect.
		windowBWithOld.GitSignoff = true
		if err := Save(path, windowBWithOld); err != nil {
			t.Fatal(err)
		}
		delete(want.AIProviders, "openai")
		want.GitSignoff = true
		assertLoadedSettings(t, path, want, nil)
	})

	t.Run("retain unknown fields when adding another key", func(t *testing.T) {
		path := writeSettings(t, `{"ai.commitMessage":{"futureTarget":null,"backend":"provider"}}`)
		set := Defaults()
		set.GitSignoff = true
		if err := Save(path, set); err != nil {
			t.Fatal(err)
		}
		set.AICommitMessage = AICommitMessage{Backend: AICommitBackendProvider}
		assertLoadedSettings(t, path, set, nil)
		assertCommitSettingsText(t, path, `"futureTarget":null`)
	})
}

func TestGitCommitMessageSettings(t *testing.T) {
	const source = `{
  "git.commitMessagePrompt": "old", // keep prompt comment
  "git.commitMessageIncludeHistory": true, // keep history comment
  "git.signoff": true,
  "ai.defaultAgent": "codex",
  "ai.commitMessage": {"backend":"acp","thoughtLevel":"agent-defined"},
}
`
	path := writeSettings(t, source)
	want := Defaults()
	want.GitSignoff = true
	want.AIDefaultAgent = AIAgentCodex
	want.AICommitMessage = AICommitMessage{Backend: AICommitBackendACP, ThoughtLevel: "agent-defined"}
	want.GitCommitMessagePrompt = "首行\n\n正文"
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	assertLoadedSettings(t, path, want, nil)

	want.GitCommitMessageIncludeHistory = false
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	assertLoadedSettings(t, path, want, nil)
	assertCommitSettingsText(t, path, "// keep prompt comment", "// keep history comment",
		`"git.commitMessageIncludeHistory": false`)

	limit := strings.Repeat("中", (GitCommitMessagePromptMaxBytes-2)/3) + "é"
	want.GitCommitMessagePrompt = limit
	if len(limit) != 2048 {
		t.Fatalf("test prompt = %d bytes, want 2048", len(limit))
	}
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	assertLoadedSettings(t, path, want, nil)

	for _, invalid := range []string{strings.Repeat("中", 683), "valid\x00suffix"} {
		next := want.Clone()
		next.GitCommitMessagePrompt = invalid
		assertCommitSaveError(t, Save(path, next), gitCommitMessagePromptKey)
		assertLoadedSettings(t, path, want, nil)
		assertCommitSettingWarning(t, gitCommitMessagePromptKey, marshalCommitSetting(t, invalid), "")
	}
	assertCommitSettingWarning(t, gitCommitMessagePromptKey, "7", "")
	assertCommitSettingWarning(t, gitCommitMessageHistoryKey, `"false"`, "")
}

func assertCommitSettingsText(t *testing.T, path string, snippets ...string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, snippet := range snippets {
		if !strings.Contains(string(data), snippet) {
			t.Errorf("settings lost %q", snippet)
		}
	}
}
