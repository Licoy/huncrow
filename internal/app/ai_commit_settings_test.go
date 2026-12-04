package app

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

func TestAICommitSettingsValidation(t *testing.T) {
	// Switching backends resets incompatible model and thoughtLevel while preserving agent/provider IDs.
	base := settings.AICommitMessage{
		Backend:      settings.AICommitBackendACP,
		Agent:        settings.AIAgentCodex,
		Provider:     "openai",
		Model:        "gpt-5.3-codex",
		ThoughtLevel: "high",
	}
	toProvider := aiCommitSwitchBackend(base, settings.AICommitBackendProvider)
	if toProvider.Backend != settings.AICommitBackendProvider ||
		toProvider.Agent != settings.AIAgentCodex ||
		toProvider.Provider != "openai" ||
		toProvider.Model != "" ||
		toProvider.ThoughtLevel != "" {
		t.Fatalf("switch to provider = %+v", toProvider)
	}

	withProviderModel := toProvider
	withProviderModel.Model = "gpt-4o-mini"
	withProviderModel.ThoughtLevel = settings.AIEffortLow
	toACP := aiCommitSwitchBackend(withProviderModel, settings.AICommitBackendACP)
	if toACP.Backend != settings.AICommitBackendACP ||
		toACP.Agent != settings.AIAgentCodex ||
		toACP.Provider != "openai" ||
		toACP.Model != "" ||
		toACP.ThoughtLevel != "" {
		t.Fatalf("switch back to acp = %+v", toACP)
	}

	// Same backend switch preserves fields.
	same := aiCommitSwitchBackend(base, settings.AICommitBackendACP)
	if same != base {
		t.Fatalf("same backend switch = %+v, want %+v", same, base)
	}

	// Selecting another agent resets model and thoughtLevel.
	switchedAgent := aiCommitSelectAgent(base, settings.AIAgentClaudeCode)
	if switchedAgent.Agent != settings.AIAgentClaudeCode || switchedAgent.Model != "" || switchedAgent.ThoughtLevel != "" {
		t.Fatalf("select agent = %+v", switchedAgent)
	}
	if sameAgent := aiCommitSelectAgent(base, settings.AIAgentCodex); sameAgent != base {
		t.Fatalf("select same agent = %+v, want %+v", sameAgent, base)
	}

	// Selecting another provider resets model and thoughtLevel.
	switchedProv := aiCommitSelectProvider(withProviderModel, "anthropic")
	if switchedProv.Provider != "anthropic" || switchedProv.Model != "" || switchedProv.ThoughtLevel != "" {
		t.Fatalf("select provider = %+v", switchedProv)
	}

	// Provider model input validation trims whitespace and rejects control characters.
	if m, err := validateAICommitProviderModel("  gpt-4o-mini \t "); err != "" || m != "gpt-4o-mini" {
		t.Fatalf("valid model = (%q, %q), want (gpt-4o-mini, '')", m, err)
	}
	if m, err := validateAICommitProviderModel("   "); err != "" || m != "" {
		t.Fatalf("blank model = (%q, %q), want ('', '')", m, err)
	}
	if _, err := validateAICommitProviderModel("gpt-4o\x00mini"); err == "" {
		t.Fatal("expected control character model to fail validation")
	}
	if _, err := validateAICommitProviderModel("gpt-4o\nmini"); err == "" {
		t.Fatal("expected newline model to fail validation")
	}

	// All custom API effort options must be accepted by settings.AICommitMessage.Validate.
	for _, eff := range aiCommitProviderEfforts {
		cfg := settings.AICommitMessage{
			Backend:      settings.AICommitBackendProvider,
			Provider:     "openai",
			ThoughtLevel: eff,
		}
		if field, err := cfg.Validate(); err != nil {
			t.Fatalf("effort %q failed Validate (%s): %v", eff, field, err)
		}
		if label := aiCommitProviderEffortLabel(eff); label == "" {
			t.Fatalf("effort %q returned empty label", eff)
		}
	}

	// ACP agent options list Auto first, Ready agents next, and unavailable configured agents with exact status.
	codexPreset := &agents.Preset{ID: "codex", Name: "Codex", CLI: "codex", Adapter: "codex-acp"}
	claudePreset := &agents.Preset{ID: "claude-code", Name: "Claude Code", CLI: "claude"}
	agentList := []agents.Agent{
		{ID: "codex", Name: "Codex", Preset: codexPreset, Status: agents.MissingAdapter},
		{ID: "claude-code", Name: "Claude Code", Preset: claudePreset, Status: agents.Ready},
		{ID: "disabled-one", Name: "Disabled Agent", Status: agents.Disabled},
		{ID: "missing-cli", Name: "Missing CLI", Preset: &agents.Preset{CLI: "foo"}, Status: agents.MissingCLI},
		{ID: "needs-node", Name: "Needs Node", Status: agents.NeedsNode},
		{ID: "invalid-one", Name: "Broken", Status: agents.Invalid},
	}

	opts := aiCommitAgentOptions(agentList, "codex", false, true)
	if len(opts) != 3 || opts[0].id != "" || opts[1].id != "claude-code" || opts[2].id != "codex" || !opts[2].unavailable {
		t.Fatalf("agent options = %+v", opts)
	}
	if !strings.Contains(opts[2].label, locales.AiAgentMissingAdapter()) {
		t.Fatalf("codex unavailable label = %q, want missing adapter status %q", opts[2].label, locales.AiAgentMissingAdapter())
	}

	for _, tc := range []struct {
		id   string
		want string
	}{
		{"disabled-one", locales.AiAgentDisabled()},
		{"missing-cli", locales.AiAgentMissingCLI("foo")},
		{"needs-node", locales.AiAgentNeedsNode()},
		{"invalid-one", locales.AiAgentInvalid()},
		{"unknown-id", locales.AiCommitAgentUnknown()},
	} {
		got := aiCommitAgentOptions(agentList, tc.id, false, true)
		last := got[len(got)-1]
		if last.id != tc.id || !last.unavailable || !strings.Contains(last.label, tc.want) {
			t.Fatalf("agent %q option = %+v, want unavailable containing %q", tc.id, last, tc.want)
		}
	}

	// Detecting state before loaded shows detecting rather than false missing-CLI.
	detectOpts := aiCommitAgentOptions(agentList, "missing-cli", true, false)
	if last := detectOpts[len(detectOpts)-1]; !last.unavailable || !strings.Contains(last.label, locales.AiAgentDetecting()) {
		t.Fatalf("detecting option = %+v, want detecting status", last)
	}

	// Provider options include deleted provider as disabled item.
	providers := map[string]settings.AIProvider{
		"openai":    {Name: "OpenAI", Format: settings.AIProviderFormatResponses, BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini"},
		"anthropic": {Name: "Anthropic", Format: settings.AIProviderFormatAnthropic, BaseURL: "https://api.anthropic.com/v1"},
	}
	provOpts := aiCommitProviderOptions(providers, "removed-id")
	if len(provOpts) != 3 || provOpts[0].id != "anthropic" || provOpts[1].id != "openai" || !provOpts[2].deleted || provOpts[2].id != "removed-id" {
		t.Fatalf("provider options = %+v", provOpts)
	}

	// Persistence through SaveAICommitMessage + settingsWriteOp + coalescing.
	dir := t.TempDir()
	doneCh := make(chan func(), 8)
	w := New(Options{UserData: dir})
	w.updateFn = func(fn func()) { doneCh <- fn }
	defer func() { w.shutDown = true }()

	first := settings.AICommitMessage{
		Backend:      settings.AICommitBackendProvider,
		Provider:     "openai",
		Model:        "gpt-4o-mini",
		ThoughtLevel: settings.AIEffortLow,
	}
	second := settings.AICommitMessage{
		Backend:      settings.AICommitBackendProvider,
		Provider:     "openai",
		Model:        "o4-mini",
		ThoughtLevel: settings.AIEffortHigh,
	}
	w.saveAICommitMessage(first)
	// Rapid second save while first is in flight must coalesce and keep effective view up to date.
	w.saveAICommitMessage(second)
	if got := w.effectiveAICommitMessage(); got != second {
		t.Fatalf("effective during coalesced save = %+v, want %+v", got, second)
	}
	for w.settingsSaving || w.page.aiCommit.pendingOps > 0 {
		(<-doneCh)()
	}

	if w.set.AICommitMessage != second || w.applied.AICommitMessage != second {
		t.Fatalf("in-memory settings after save = set:%+v applied:%+v, want %+v", w.set.AICommitMessage, w.applied.AICommitMessage, second)
	}
	loaded, warnings, err := settings.Load(SettingsPath(dir))
	if err != nil || len(warnings) > 0 {
		t.Fatalf("reload settings: err=%v warnings=%v", err, warnings)
	}
	if loaded.AICommitMessage != second {
		t.Fatalf("persisted AICommitMessage = %+v, want %+v", loaded.AICommitMessage, second)
	}

	// Git key sorting places commitMessageIncludeHistory then commitMessagePrompt right after git.commitSign.
	gitKeys := make([]settings.KeyInfo, 0)
	for _, k := range settings.Keys() {
		if categoryOf(k.Key) == catGit {
			gitKeys = append(gitKeys, k)
		}
	}
	sortedGit := sortGitSettingKeys(gitKeys)
	idxSign := slices.IndexFunc(sortedGit, func(k settings.KeyInfo) bool { return k.Key == "git.commitSign" })
	idxHist := slices.IndexFunc(sortedGit, func(k settings.KeyInfo) bool { return k.Key == "git.commitMessageIncludeHistory" })
	idxPrompt := slices.IndexFunc(sortedGit, func(k settings.KeyInfo) bool { return k.Key == "git.commitMessagePrompt" })
	if idxSign < 0 || idxHist != idxSign+1 || idxPrompt != idxSign+2 {
		t.Fatalf("git key order: sign=%d history=%d prompt=%d", idxSign, idxHist, idxPrompt)
	}

	// Search matching for required queries ("提交信息", "commit", "prompt", "provider").
	w.set.AIProviders = providers
	for _, q := range []string{"提交信息", "commit", "prompt", "provider"} {
		query := strings.ToLower(q)
		matches := func(texts ...string) bool {
			for _, s := range texts {
				if strings.Contains(strings.ToLower(s), query) {
					return true
				}
			}
			return false
		}
		if !w.settingMatches("ai.commitMessage", matches) {
			t.Errorf("query %q did not match ai.commitMessage", q)
		}
	}
	for _, q := range []string{"提交信息", "commit", "prompt"} {
		query := strings.ToLower(q)
		matches := func(texts ...string) bool {
			for _, s := range texts {
				if strings.Contains(strings.ToLower(s), query) {
					return true
				}
			}
			return false
		}
		if !w.settingMatches("git.commitMessagePrompt", matches) {
			t.Errorf("query %q did not match git.commitMessagePrompt", q)
		}
	}
	for _, q := range []string{"提交信息", "commit"} {
		query := strings.ToLower(q)
		matches := func(texts ...string) bool {
			for _, s := range texts {
				if strings.Contains(strings.ToLower(s), query) {
					return true
				}
			}
			return false
		}
		if !w.settingMatches("git.commitMessageIncludeHistory", matches) {
			t.Errorf("query %q did not match git.commitMessageIncludeHistory", q)
		}
	}
}

func TestAICommitProbeCache(t *testing.T) {
	launchA := agents.LaunchCommand{Command: "/usr/bin/codex-acp", Args: []string{"--stdio"}}
	launchB := agents.LaunchCommand{Command: "/usr/bin/codex-acp", Args: []string{"--stdio", "--v2"}}
	keyDefault := aiCommitProbeKey{agentID: "codex", launchKey: aiLaunchKey(launchA), model: ""}
	keyModelB := aiCommitProbeKey{agentID: "codex", launchKey: aiLaunchKey(launchA), model: "o3"}

	panelOpts := []acp.ConfigOption{
		{
			ID:           "model",
			Category:     "model",
			Type:         "select",
			CurrentValue: "gpt-5",
			Groups: []acp.ConfigSelectGroup{
				{
					Group: "openai",
					Name:  "OpenAI",
					Options: []acp.ConfigSelectOption{
						{Value: "gpt-5", Name: "GPT-5"},
						{Value: "o3", Name: "o3"},
					},
				},
			},
		},
		{
			ID:           "thought",
			Category:     "thought_level",
			Type:         "select",
			CurrentValue: "medium",
			Options: []acp.ConfigSelectOption{
				{Value: "low", Name: "Low"},
				{Value: "medium", Name: "Medium"},
			},
		},
	}

	var cache aiCommitProbeCache

	// Empty cache without panel needs probe.
	if exact, fb, _, need := cache.resolveOptions(keyDefault, "", "", nil); exact != nil || fb != nil || !need {
		t.Fatalf("empty resolve = (%v, %v, %v), want (nil, nil, true)", exact, fb, need)
	}

	// Matching connected AI panel session with a model selector only provides modelFallback for
	// default ("") model so a fresh-session probe verifies the true default-model options.
	exact, fbDefault, entry, need := cache.resolveOptions(keyDefault, "codex", aiLaunchKey(launchA), panelOpts)
	if exact != nil || len(fbDefault) != 2 || entry.probed || !need {
		t.Fatalf("panel with model selector for default = (exact=%v, fb=%d, probed=%v, need=%v), want (nil, 2, false, true)", exact, len(fbDefault), entry.probed, need)
	}

	// Connected AI panel session without a model selector can reuse options directly for default model.
	panelOptsNoModel := []acp.ConfigOption{panelOpts[1]}
	exact, _, entry, need = cache.resolveOptions(keyDefault, "codex", aiLaunchKey(launchA), panelOptsNoModel)
	if need || !entry.probed || len(exact) != 1 {
		t.Fatalf("panel without model selector for default = (len=%d, probed=%v, need=%v), want (1, true, false)", len(exact), entry.probed, need)
	}

	// Different model on the same panel agent reuses model list as fallback while requesting a probe for thought_level.
	var fb []acp.ConfigOption
	exact, fb, _, need = cache.resolveOptions(keyModelB, "codex", aiLaunchKey(launchA), panelOpts)
	if exact != nil || len(fb) != 2 || !need {
		t.Fatalf("panel different model = (exact=%v, fb=%d, need=%v), want (nil, 2, true)", exact, len(fb), need)
	}

	// Panel with matching current model reuses immediately.
	keyPanelModel := aiCommitProbeKey{agentID: "codex", launchKey: aiLaunchKey(launchA), model: "gpt-5"}
	exact, _, _, need = cache.resolveOptions(keyPanelModel, "codex", aiLaunchKey(launchA), panelOpts)
	if need || len(exact) != 2 {
		t.Fatalf("panel matching model = (len=%d, need=%v), want (2, false)", len(exact), need)
	}

	// Cache setSuccess clones options and satisfies resolve without probing.
	cache.setSuccess(keyModelB, panelOpts)
	exact, _, entry, need = cache.resolveOptions(keyModelB, "", "", nil)
	if need || !entry.probed || len(exact) != 2 {
		t.Fatalf("cache hit = (len=%d, probed=%v, need=%v)", len(exact), entry.probed, need)
	}
	// Anti-loop: authRequired and error entries mark attempted so render never loops.
	keyErr := aiCommitProbeKey{agentID: "claude-code", launchKey: "k1", model: ""}
	cache.setAuthRequired(keyErr)
	if _, _, e, need := cache.resolveOptions(keyErr, "", "", nil); need || !e.authRequired || !e.attempted {
		t.Fatalf("authRequired resolve = (%+v, need=%v), want authRequired without re-probe", e, need)
	}
	cache.setError(keyErr, "boom")
	if _, _, e, need := cache.resolveOptions(keyErr, "", "", nil); need || e.errText != "boom" || !e.attempted {
		t.Fatalf("error resolve = (%+v, need=%v), want error without re-probe", e, need)
	}
	cache.clearFailuresForAgent("claude-code")
	if _, _, _, need := cache.resolveOptions(keyErr, "", "", nil); !need {
		t.Fatal("clearFailuresForAgent should allow probing again")
	}

	// Prune evicts entries whose launchKey changed or agent is no longer Ready.
	cache.pruneForAgents([]agents.Agent{
		{ID: "codex", Status: agents.Ready, Launch: launchB},
	})
	if _, ok := cache.get(keyModelB); ok {
		t.Fatal("pruneForAgents should evict stale launchKey entry")
	}

	// Async probe: ErrOptionUnavailable fallback, generation discard, AuthRequiredError, and dynamic thought_level.
	doneCh := make(chan func(), 8)
	w := New(Options{})
	w.updateFn = func(fn func()) { doneCh <- fn }
	defer func() { w.shutDown = true }()

	readyCodex := agents.Agent{ID: "codex", Name: "Codex", Status: agents.Ready, Launch: launchA}

	// 1. Stale generation is discarded when a newer probe supersedes it.
	gate1 := make(chan struct{})
	var mu sync.Mutex
	var calls []string
	w.page.aiCommit.probeFn = func(ctx context.Context, agent agents.Agent, model string) ([]acp.ConfigOption, error) {
		mu.Lock()
		calls = append(calls, model)
		mu.Unlock()
		if model == "slow-model" {
			<-gate1
			return []acp.ConfigOption{{ID: "m", Category: "model", Type: "select", Options: []acp.ConfigSelectOption{{Value: "stale"}}}}, nil
		}
		return []acp.ConfigOption{
			{ID: "m", Category: "model", Type: "select", CurrentValue: model, Options: []acp.ConfigSelectOption{{Value: "o3", Name: "o3"}}},
			{ID: "t", Category: "thought_level", Type: "select", CurrentValue: "xhigh", Options: []acp.ConfigSelectOption{{Value: "high", Name: "High"}, {Value: "xhigh", Name: "Extra High"}}},
		}, nil
	}

	w.startAICommitProbe(readyCodex, "slow-model", true)
	w.startAICommitProbe(readyCodex, "o3", true)
	(<-doneCh)() // o3 finishes
	close(gate1)
	(<-doneCh)() // slow-model finishes late, must be discarded

	if _, ok := w.page.aiCommit.probeCache.get(aiCommitProbeKey{agentID: "codex", launchKey: aiLaunchKey(launchA), model: "slow-model"}); ok {
		t.Fatal("stale probe result should have been discarded")
	}
	gotO3, ok := w.page.aiCommit.probeCache.get(keyModelB)
	if !ok || !gotO3.probed {
		t.Fatalf("o3 probe entry = (%+v, %v), want probed", gotO3, ok)
	}
	o3Model := buildAIOptionsModel(gotO3.options)
	if o3Model.ThoughtLevel == nil || len(o3Model.ThoughtLevel.Values()) != 2 {
		t.Fatalf("o3 thought level options = %+v, want 2 levels", o3Model.ThoughtLevel)
	}

	// 2. ErrOptionUnavailable for stale saved model falls back to default probe.
	w.page.aiCommit.probeFn = func(ctx context.Context, agent agents.Agent, model string) ([]acp.ConfigOption, error) {
		if model == "deleted-model" {
			return nil, agents.ErrOptionUnavailable
		}
		return panelOpts, nil
	}
	w.startAICommitProbe(readyCodex, "deleted-model", true)
	(<-doneCh)()
	staleKey := aiCommitProbeKey{agentID: "codex", launchKey: aiLaunchKey(launchA), model: "deleted-model"}
	gotFallback, ok := w.page.aiCommit.probeCache.get(staleKey)
	if !ok || !gotFallback.probed || len(gotFallback.options) != 2 {
		t.Fatalf("fallback probe entry = (%+v, %v), want probed default options", gotFallback, ok)
	}

	// 3. AuthRequiredError is classified as authRequired without generic error string.
	w.page.aiCommit.probeFn = func(ctx context.Context, agent agents.Agent, model string) ([]acp.ConfigOption, error) {
		return nil, &agents.AuthRequiredError{AgentID: agent.ID}
	}
	w.startAICommitProbe(readyCodex, "", true)
	(<-doneCh)()
	gotAuth, ok := w.page.aiCommit.probeCache.get(keyDefault)
	if !ok || !gotAuth.authRequired || !gotAuth.attempted || gotAuth.errText != "" {
		t.Fatalf("auth probe entry = (%+v, %v), want authRequired", gotAuth, ok)
	}
}

func TestGitCommitPromptDraft(t *testing.T) {
	// Empty prompt.
	c := validateGitCommitPrompt("")
	if !c.valid || c.bytes != 0 || c.nearLimit || c.overLimit || c.hasNUL {
		t.Fatalf("empty check = %+v", c)
	}

	// Near-limit boundary.
	belowWarn := strings.Repeat("a", gitCommitPromptWarnBytes-1)
	if chk := validateGitCommitPrompt(belowWarn); !chk.valid || chk.nearLimit || chk.overLimit {
		t.Fatalf("below warn check = %+v", chk)
	}
	atWarn := strings.Repeat("a", gitCommitPromptWarnBytes)
	if chk := validateGitCommitPrompt(atWarn); !chk.valid || !chk.nearLimit || chk.overLimit {
		t.Fatalf("at warn check = %+v", chk)
	}

	// Exact 2048 UTF-8 bytes with multi-byte Chinese characters + 2-byte character.
	exact2048 := strings.Repeat("中", (settings.GitCommitMessagePromptMaxBytes-2)/3) + "é"
	if len(exact2048) != settings.GitCommitMessagePromptMaxBytes {
		t.Fatalf("test setup: len = %d, want %d", len(exact2048), settings.GitCommitMessagePromptMaxBytes)
	}
	if chk := validateGitCommitPrompt(exact2048); !chk.valid || !chk.nearLimit || chk.overLimit || chk.bytes != settings.GitCommitMessagePromptMaxBytes {
		t.Fatalf("exact 2048 check = %+v", chk)
	}

	// Over-limit by 1 byte (ASCII) and 3 bytes (Chinese character).
	overASCII := exact2048 + "!"
	if chk := validateGitCommitPrompt(overASCII); chk.valid || !chk.overLimit || chk.overBytes != 1 || chk.bytes != settings.GitCommitMessagePromptMaxBytes+1 {
		t.Fatalf("over ASCII check = %+v", chk)
	}
	overCJK := exact2048 + "文"
	if chk := validateGitCommitPrompt(overCJK); chk.valid || !chk.overLimit || chk.overBytes != 3 {
		t.Fatalf("over CJK check = %+v", chk)
	}

	// NUL character rejected even when short.
	if chk := validateGitCommitPrompt("hello\x00world"); chk.valid || !chk.hasNUL || chk.overLimit {
		t.Fatalf("NUL check = %+v", chk)
	}

	// Draft state protects settings.Settings from invalid writes and preserves user draft across frames.
	var st gitCommitPromptState
	settingVal := "Use Conventional Commits"
	st.syncFromSetting(settingVal)
	if st.draft != settingVal {
		t.Fatalf("initial draft = %q, want %q", st.draft, settingVal)
	}

	// Valid edit writes back to settingVal.
	st.draft = "Use Chinese Conventional Commits"
	if chk := st.applyDraft(&settingVal); !chk.valid {
		t.Fatalf("valid edit check = %+v", chk)
	}
	if settingVal != "Use Chinese Conventional Commits" {
		t.Fatalf("settingVal after valid edit = %q", settingVal)
	}

	// Over-limit edit does NOT mutate settingVal, and syncFromSetting on next frame keeps user's draft intact.
	st.draft = overCJK
	if chk := st.applyDraft(&settingVal); chk.valid || !chk.overLimit {
		t.Fatalf("over-limit edit check = %+v", chk)
	}
	if settingVal != "Use Chinese Conventional Commits" {
		t.Fatalf("settingVal was mutated by over-limit draft: %q", settingVal)
	}
	st.syncFromSetting(settingVal)
	if st.draft != overCJK {
		t.Fatalf("syncFromSetting wiped user's over-limit draft: got len=%d, want len=%d", len(st.draft), len(overCJK))
	}

	// Verify commitSettings sees no dirty invalid value and emits no save-failed toast.
	w := New(Options{UserData: t.TempDir()})
	w.set.GitCommitMessagePrompt = settingVal
	w.applied.GitCommitMessagePrompt = settingVal
	w.page.gitCommitPrompt = st
	w.commitSettings()
	if len(w.toasts) > 0 || w.settingsSaving {
		t.Fatalf("commitSettings should not save or toast for invalid draft: toasts=%+v saving=%v", w.toasts, w.settingsSaving)
	}

	// Trimming draft back within limit immediately writes back to settingVal.
	st.draft = exact2048
	if chk := st.applyDraft(&settingVal); !chk.valid {
		t.Fatalf("trimmed valid check = %+v", chk)
	}
	if settingVal != exact2048 {
		t.Fatal("settingVal not updated after trimming draft within limit")
	}

	// External setting reload overwrites draft when settingVal changes outside the editor.
	st.syncFromSetting("Reloaded from settings.json")
	if st.draft != "Reloaded from settings.json" {
		t.Fatalf("external reload draft = %q", st.draft)
	}
}

func TestAICommitSettingsWriteQueue(t *testing.T) {
	dir := t.TempDir()
	doneCh := make(chan func(), 16)
	w := New(Options{UserData: dir})
	w.updateFn = func(fn func()) { doneCh <- fn }
	defer func() { w.shutDown = true }()

	// Block the queue with a sentinel op so rapid commit-message edits coalesce inside a single queued op.
	gate0 := make(chan struct{})
	var mu sync.Mutex
	var order []string
	w.enqueueSettingsWriteOp(settingsWriteOp{
		run: func(string) error {
			<-gate0
			mu.Lock()
			order = append(order, "op0")
			mu.Unlock()
			return nil
		},
	})

	first := settings.AICommitMessage{
		Backend:      settings.AICommitBackendProvider,
		Provider:     "openai",
		Model:        "gpt-4o-mini",
		ThoughtLevel: settings.AIEffortLow,
	}
	second := settings.AICommitMessage{
		Backend:      settings.AICommitBackendProvider,
		Provider:     "openai",
		Model:        "o4-mini",
		ThoughtLevel: settings.AIEffortHigh,
	}
	w.saveAICommitMessage(first)
	if len(w.settingsWrites) != 1 || w.page.aiCommit.pendingOps != 1 {
		t.Fatalf("after first save: queued=%d pendingOps=%d, want 1/1", len(w.settingsWrites), w.page.aiCommit.pendingOps)
	}
	w.saveAICommitMessage(second)
	if len(w.settingsWrites) != 1 || w.page.aiCommit.pendingOps != 1 {
		t.Fatalf("second save should coalesce into queued op: queued=%d pendingOps=%d, want 1/1", len(w.settingsWrites), w.page.aiCommit.pendingOps)
	}
	w.enqueueSettingsWriteOp(settingsWriteOp{
		run: func(path string) error {
			loaded, _, err := settings.Load(path)
			if err != nil {
				return err
			}
			mu.Lock()
			if loaded.AICommitMessage == second {
				order = append(order, "after-saw-second")
			} else {
				order = append(order, "after-saw-stale")
			}
			mu.Unlock()
			return nil
		},
	})
	if len(w.settingsWrites) != 2 {
		t.Fatalf("queued ops after trailing op = %d, want 2", len(w.settingsWrites))
	}

	close(gate0)
	for w.settingsSaving || len(w.settingsWrites) > 0 || w.page.aiCommit.pendingOps > 0 {
		(<-doneCh)()
	}

	if !slices.Equal(order, []string{"op0", "after-saw-second"}) {
		t.Fatalf("queue execution order = %v, want [op0 after-saw-second]", order)
	}
	if w.set.AICommitMessage != second || w.applied.AICommitMessage != second {
		t.Fatalf("in-memory state = set:%+v applied:%+v, want %+v", w.set.AICommitMessage, w.applied.AICommitMessage, second)
	}
	if w.page.aiCommit.pendingCfg != nil || w.page.aiCommit.pendingOps != 0 {
		t.Fatalf("pending state not cleared: pendingCfg=%v pendingOps=%d", w.page.aiCommit.pendingCfg, w.page.aiCommit.pendingOps)
	}

	// External reload from another window refreshes draft/synced without triggering a write-back.
	ext := cloneSettings(w.set)
	ext.AICommitMessage = settings.AICommitMessage{
		Backend:      settings.AICommitBackendACP,
		Agent:        settings.AIAgentClaudeCode,
		Model:        "claude-sonnet-4-5",
		ThoughtLevel: "high",
	}
	w.applySettings(ext)
	if got := w.effectiveAICommitMessage(); got != ext.AICommitMessage {
		t.Fatalf("effective after external reload = %+v, want %+v", got, ext.AICommitMessage)
	}
	if w.page.aiCommit.draft != ext.AICommitMessage || w.page.aiCommit.synced != ext.AICommitMessage || w.page.aiCommit.backendIndex != 0 {
		t.Fatalf("UI state after external reload = draft:%+v synced:%+v idx:%d", w.page.aiCommit.draft, w.page.aiCommit.synced, w.page.aiCommit.backendIndex)
	}
	if w.settingsSaving || len(w.settingsWrites) > 0 || w.page.aiCommit.pendingOps != 0 {
		t.Fatalf("external reload unexpectedly triggered save: saving=%v queued=%d pending=%d", w.settingsSaving, len(w.settingsWrites), w.page.aiCommit.pendingOps)
	}

	// Shutdown before queued coalesced edit starts must still flush the latest edit via the queue.
	gate1 := make(chan struct{})
	w.enqueueSettingsWriteOp(settingsWriteOp{
		run: func(string) error {
			<-gate1
			return nil
		},
	})
	third := settings.AICommitMessage{
		Backend:      settings.AICommitBackendProvider,
		Provider:     "openai",
		Model:        "gpt-4.1",
		ThoughtLevel: settings.AIEffortMedium,
	}
	fourth := settings.AICommitMessage{
		Backend:      settings.AICommitBackendProvider,
		Provider:     "openai",
		Model:        "gpt-5",
		ThoughtLevel: settings.AIEffortXHigh,
	}
	w.saveAICommitMessage(third)
	w.saveAICommitMessage(fourth)
	w.shutDown = true
	close(gate1)
	for w.settingsSaving || len(w.settingsWrites) > 0 {
		(<-doneCh)()
	}

	loaded, warnings, err := settings.Load(SettingsPath(dir))
	if err != nil || len(warnings) > 0 {
		t.Fatalf("reload after shutdown: err=%v warnings=%v", err, warnings)
	}
	if loaded.AICommitMessage != fourth {
		t.Fatalf("persisted after shutdown = %+v, want %+v", loaded.AICommitMessage, fourth)
	}
}

func TestAICommitCancelOnSettingsHidden(t *testing.T) {
	doneCh := make(chan func(), 16)
	w := New(Options{})
	w.updateFn = func(fn func()) { doneCh <- fn }
	defer func() { w.shutDown = true }()

	prov := settings.AIProvider{
		Name:    "Local",
		Format:  settings.AIProviderFormatChat,
		BaseURL: "http://127.0.0.1:9999/v1",
	}
	w.set.AIProviders = map[string]settings.AIProvider{"local": prov}
	w.set.AICommitMessage = settings.AICommitMessage{
		Backend:  settings.AICommitBackendProvider,
		Provider: "local",
	}
	readyCodex := agents.Agent{
		ID:     "codex",
		Name:   "Codex",
		Status: agents.Ready,
		Launch: agents.LaunchCommand{Command: "/usr/bin/codex-acp"},
	}

	settingsTab := &docTab{id: 1, group: 0, path: settingsPagePath, kind: kindSettings}
	fileA := &docTab{id: 2, group: 0, path: "/tmp/a.go"}
	fileB := &docTab{id: 3, group: 0, path: "/tmp/b.go"}
	w.tabs = []*docTab{settingsTab, fileA, fileB}
	w.groupActive = [2]int{settingsTab.id, 0}
	w.activeGroup = 0
	w.active = settingsTab.id

	startBoth := func() (probeCanceled, modelsCanceled chan struct{}, releaseLate chan struct{}) {
		probeCanceled = make(chan struct{})
		modelsCanceled = make(chan struct{})
		releaseLate = make(chan struct{})
		w.page.aiCommit.probeFn = func(ctx context.Context, agent agents.Agent, model string) ([]acp.ConfigOption, error) {
			<-ctx.Done()
			close(probeCanceled)
			<-releaseLate
			// Return non-canceled result to verify generation guard discards late replies too.
			return []acp.ConfigOption{{ID: "m", Category: "model", Type: "select", Options: []acp.ConfigSelectOption{{Value: "late"}}}}, nil
		}
		w.page.aiCommit.listModelsFn = func(ctx context.Context, p settings.AIProvider, apiKey string) ([]string, error) {
			<-ctx.Done()
			close(modelsCanceled)
			<-releaseLate
			return []string{"late-model"}, nil
		}
		w.startAICommitProbe(readyCodex, "", true)
		w.startAICommitFetchProviderModels("local", prov)
		return
	}

	// 1. Switching active tab away from Settings cancels both tasks and discards late results.
	probeGenBefore := w.page.aiCommit.probeGen
	modelsGenBefore := w.page.aiCommit.providerModelsGen
	probeCanceled, modelsCanceled, releaseLate := startBoth()
	w.activate(fileA.id, false)
	<-probeCanceled
	<-modelsCanceled
	if w.page.aiCommit.probeRunning || w.page.aiCommit.providerModelsFetching {
		t.Fatal("tasks should stop when switching away from settings tab")
	}
	if w.page.aiCommit.probeGen <= probeGenBefore+1 || w.page.aiCommit.providerModelsGen <= modelsGenBefore+1 {
		t.Fatalf("generations should increment on cancel: probe=%d models=%d", w.page.aiCommit.probeGen, w.page.aiCommit.providerModelsGen)
	}
	close(releaseLate)
	(<-doneCh)()
	(<-doneCh)()
	if len(w.page.aiCommit.probeCache.entries) != 0 || len(w.page.aiCommit.providerModelsCache) != 0 || w.page.aiCommit.providerModelsFetched {
		t.Fatalf("late results after switch-away must be discarded: probeCache=%+v modelsCache=%+v fetched=%v",
			w.page.aiCommit.probeCache.entries, w.page.aiCommit.providerModelsCache, w.page.aiCommit.providerModelsFetched)
	}

	// 2. Split mode: Settings stays visible in group 1 while group 0 switches tabs -> keep tasks running.
	settingsTab.group = 1
	w.splitOpen = true
	w.groupActive = [2]int{fileA.id, settingsTab.id}
	w.activeGroup = 0
	w.active = fileA.id
	probeCanceled, modelsCanceled, releaseLate = startBoth()
	w.activate(fileB.id, false)
	if !w.page.aiCommit.probeRunning || !w.page.aiCommit.providerModelsFetching {
		t.Fatal("tasks should remain running while settings tab is still visible in split group 1")
	}

	// Maximizing bottom panel hides split panes -> cancels both tasks.
	w.bottomOpen = true
	w.bottomMax = true
	w.syncAICommitSettingsVisibility()
	<-probeCanceled
	<-modelsCanceled
	close(releaseLate)
	(<-doneCh)()
	(<-doneCh)()

	// 3. Closing the Settings tab cancels both tasks immediately.
	w.bottomOpen = false
	w.bottomMax = false
	probeCanceled, modelsCanceled, releaseLate = startBoth()
	w.dropTabs([]int{settingsTab.id})
	<-probeCanceled
	<-modelsCanceled
	if w.page.aiCommit.probeRunning || w.page.aiCommit.providerModelsFetching {
		t.Fatal("tasks should stop when settings tab is closed")
	}
	close(releaseLate)
	(<-doneCh)()
	(<-doneCh)()
	if len(w.page.aiCommit.probeCache.entries) != 0 || len(w.page.aiCommit.providerModelsCache) != 0 {
		t.Fatal("late results after closing settings tab must be discarded")
	}
}

func TestAICommitACPModelSwitchThoughtLevel(t *testing.T) {
	base := settings.AICommitMessage{
		Backend:      settings.AICommitBackendACP,
		Agent:        settings.AIAgentCodex,
		Model:        "o3",
		ThoughtLevel: "xhigh",
	}
	optsLowMed := []acp.ConfigOption{
		{
			ID:       "thought",
			Category: "thought_level",
			Type:     "select",
			Options: []acp.ConfigSelectOption{
				{Value: "low", Name: "Low"},
				{Value: "medium", Name: "Medium"},
			},
		},
	}
	optsWithXHigh := []acp.ConfigOption{
		{
			ID:       "thought",
			Category: "thought_level",
			Type:     "select",
			Options: []acp.ConfigSelectOption{
				{Value: "high", Name: "High"},
				{Value: "xhigh", Name: "Extra High"},
			},
		},
	}
	optsNoThought := []acp.ConfigOption{
		{ID: "model", Category: "model", Type: "select", Options: []acp.ConfigSelectOption{{Value: "fast", Name: "Fast"}}},
	}

	// Unprobed new model clears unverified ThoughtLevel.
	if got := aiCommitSelectACPModel(base, "gpt-5", nil); got.Model != "gpt-5" || got.ThoughtLevel != "" {
		t.Fatalf("unprobed switch = %+v, want ThoughtLevel cleared", got)
	}
	// Probed model without old ThoughtLevel clears ThoughtLevel.
	if got := aiCommitSelectACPModel(base, "gpt-5", optsLowMed); got.Model != "gpt-5" || got.ThoughtLevel != "" {
		t.Fatalf("incompatible switch = %+v, want ThoughtLevel cleared", got)
	}
	// Probed model without thought_level option clears ThoughtLevel.
	if got := aiCommitSelectACPModel(base, "fast", optsNoThought); got.Model != "fast" || got.ThoughtLevel != "" {
		t.Fatalf("unsupported thought_level switch = %+v, want ThoughtLevel cleared", got)
	}
	// Probed model confirming old ThoughtLevel preserves it.
	if got := aiCommitSelectACPModel(base, "o4-mini", optsWithXHigh); got.Model != "o4-mini" || got.ThoughtLevel != "xhigh" {
		t.Fatalf("compatible switch = %+v, want ThoughtLevel preserved", got)
	}
	// Switching to default ("") clears ThoughtLevel when default options are unprobed, preserves when verified.
	if got := aiCommitSelectACPModel(base, "", nil); got.Model != "" || got.ThoughtLevel != "" {
		t.Fatalf("switch to unprobed default = %+v, want ThoughtLevel cleared", got)
	}
	if got := aiCommitSelectACPModel(base, "", optsWithXHigh); got.Model != "" || got.ThoughtLevel != "xhigh" {
		t.Fatalf("switch to verified default = %+v, want ThoughtLevel preserved", got)
	}
}

func TestAICommitProviderModelsInvalidation(t *testing.T) {
	doneCh := make(chan func(), 16)
	w := New(Options{})
	w.updateFn = func(fn func()) { doneCh <- fn }
	defer func() { w.shutDown = true }()

	provA := settings.AIProvider{
		Name:    "Gateway",
		Format:  settings.AIProviderFormatChat,
		BaseURL: "http://127.0.0.1:8001/v1",
	}
	provB := provA.Clone()
	provB.BaseURL = "http://127.0.0.1:8002/v1"

	cfg := settings.AICommitMessage{
		Backend:  settings.AICommitBackendProvider,
		Provider: "gw",
	}
	w.set.AIProviders = map[string]settings.AIProvider{"gw": provA}
	w.set.AICommitMessage = cfg

	// 1. Editing provider BaseURL cancels in-flight fetch and clears state.
	canceled := make(chan struct{})
	release := make(chan struct{})
	w.page.aiCommit.listModelsFn = func(ctx context.Context, prov settings.AIProvider, apiKey string) ([]string, error) {
		<-ctx.Done()
		close(canceled)
		<-release
		return []string{"stale-a"}, nil
	}
	w.startAICommitFetchProviderModels("gw", provA)
	w.set.AIProviders["gw"] = provB
	w.reconcileAICommitProviderModelsState(cfg)
	<-canceled
	if w.page.aiCommit.providerModelsFetching || w.page.aiCommit.providerModelsFetched || w.page.aiCommit.providerModelsErr != "" {
		t.Fatalf("status should be cleared on provider edit: %+v", w.page.aiCommit)
	}
	close(release)
	(<-doneCh)()
	if len(w.page.aiCommit.providerModelsCache) != 0 || w.page.aiCommit.providerModelsFetched {
		t.Fatal("stale fetch after provider edit must be discarded")
	}

	// 2. Completion callback re-checks current config signature (including CredentialRef) even if reconcile hasn't run yet.
	provC := provB.Clone()
	provC.CredentialRef = "ref-c"
	ready := make(chan struct{})
	w.page.aiCommit.listModelsFn = func(ctx context.Context, prov settings.AIProvider, apiKey string) ([]string, error) {
		<-ready
		return []string{"from-b"}, nil
	}
	w.startAICommitFetchProviderModels("gw", provB)
	w.set.AIProviders["gw"] = provC
	close(ready)
	(<-doneCh)()
	if len(w.page.aiCommit.providerModelsCache) != 0 || w.page.aiCommit.providerModelsFetched || w.page.aiCommit.providerModelsFetching {
		t.Fatalf("completion callback must discard mismatched configKey: cache=%+v fetched=%v fetching=%v",
			w.page.aiCommit.providerModelsCache, w.page.aiCommit.providerModelsFetched, w.page.aiCommit.providerModelsFetching)
	}

	// 3. Deleting the last provider cancels in-flight fetch and clears cached/success/error state.
	provD := provB.Clone()
	provD.Format = settings.AIProviderFormatResponses
	w.set.AIProviders["gw"] = provD
	w.page.aiCommit.providerModelsCache = map[string]aiCommitProviderModelsEntry{
		"gw": {configKey: aiCommitProviderModelsKey(provD), models: []string{"m1"}},
	}
	canceled2 := make(chan struct{})
	w.page.aiCommit.listModelsFn = func(ctx context.Context, prov settings.AIProvider, apiKey string) ([]string, error) {
		<-ctx.Done()
		close(canceled2)
		return nil, ctx.Err()
	}
	w.startAICommitFetchProviderModels("gw", provD)
	delete(w.set.AIProviders, "gw")
	w.reconcileAICommitProviderModelsState(cfg)
	<-canceled2
	if len(w.page.aiCommit.providerModelsCache) != 0 || w.page.aiCommit.providerModelsFetching ||
		w.page.aiCommit.providerModelsFetched || w.page.aiCommit.providerModelsErr != "" {
		t.Fatalf("deleting last provider should clear all models state: %+v", w.page.aiCommit)
	}

	// 4. Updating only prov.Models invalidates both cached list, completed status, and racing completion callbacks.
	provM1 := provA.Clone()
	provM1.Models = []string{"old-1", "old-2"}
	provM2 := provA.Clone()
	provM2.Models = []string{"new-1"}
	w.set.AIProviders["gw"] = provM1
	w.page.aiCommit.listModelsFn = func(ctx context.Context, prov settings.AIProvider, apiKey string) ([]string, error) {
		return []string{"old-1", "old-2"}, nil
	}
	w.startAICommitFetchProviderModels("gw", provM1)
	(<-doneCh)()
	if !w.page.aiCommit.providerModelsFetched || w.page.aiCommit.providerModelsCount != 2 {
		t.Fatalf("expected fetched=true count=2, got fetched=%v count=%d", w.page.aiCommit.providerModelsFetched, w.page.aiCommit.providerModelsCount)
	}
	w.set.AIProviders["gw"] = provM2
	w.reconcileAICommitProviderModelsState(cfg)
	if len(w.page.aiCommit.providerModelsCache) != 0 || w.page.aiCommit.providerModelsFetched || w.page.aiCommit.providerModelsCount != 0 {
		t.Fatalf("Models-only change must clear cache and status: cache=%+v fetched=%v count=%d",
			w.page.aiCommit.providerModelsCache, w.page.aiCommit.providerModelsFetched, w.page.aiCommit.providerModelsCount)
	}

	// Racing completion callback when only Models changed before callback runs must also be discarded.
	readyM := make(chan struct{})
	w.page.aiCommit.listModelsFn = func(ctx context.Context, prov settings.AIProvider, apiKey string) ([]string, error) {
		<-readyM
		return []string{"stale-from-m2"}, nil
	}
	w.startAICommitFetchProviderModels("gw", provM2)
	provM3 := provA.Clone()
	provM3.Models = []string{"newer-1", "newer-2", "newer-3"}
	w.set.AIProviders["gw"] = provM3
	close(readyM)
	(<-doneCh)()
	if len(w.page.aiCommit.providerModelsCache) != 0 || w.page.aiCommit.providerModelsFetched || w.page.aiCommit.providerModelsFetching {
		t.Fatalf("Models-only change before completion callback must discard stale result: cache=%+v fetched=%v fetching=%v",
			w.page.aiCommit.providerModelsCache, w.page.aiCommit.providerModelsFetched, w.page.aiCommit.providerModelsFetching)
	}
}

func TestAICommitScrubProviderTextSecretForms(t *testing.T) {
	secret := "sk-live-Secret+Key/123=="
	forms := []struct {
		name string
		val  string
	}{
		{"plain", secret},
		{"b64-std", base64.StdEncoding.EncodeToString([]byte(secret))},
		{"b64-raw", base64.RawStdEncoding.EncodeToString([]byte(secret))},
		{"b64-url", base64.URLEncoding.EncodeToString([]byte(secret))},
		{"b64-rawurl", base64.RawURLEncoding.EncodeToString([]byte(secret))},
		{"url-query-upper", url.QueryEscape(secret)},
		{"url-query-lower", strings.ToLower(url.QueryEscape(secret))},
		{"url-path", url.PathEscape(secret)},
	}
	for _, tc := range forms {
		got := scrubProviderText("auth rejected token="+tc.val+" please retry", secret)
		if strings.Contains(got, tc.val) || strings.Contains(strings.ToLower(got), strings.ToLower(tc.val)) {
			t.Errorf("%s leaked in scrubbed text: %q", tc.name, got)
		}
		if !strings.Contains(got, "[redacted]") {
			t.Errorf("%s missing [redacted] marker: %q", tc.name, got)
		}
	}

	// Secret spanning the truncation boundary must be redacted before truncation.
	b64 := base64.StdEncoding.EncodeToString([]byte(secret))
	boundaryMsg := strings.Repeat("x", aiProviderErrorMaxRunes-5) + b64 + " tail"
	gotBoundary := scrubProviderText(boundaryMsg, secret)
	if strings.Contains(gotBoundary, b64[:8]) {
		t.Fatalf("secret prefix leaked across truncation boundary: %q", gotBoundary)
	}
	if !strings.HasSuffix(gotBoundary, "[reda") && !strings.Contains(gotBoundary, "[redacted]") {
		t.Fatalf("expected redaction marker at truncation boundary: %q", gotBoundary)
	}

	// End-to-end via fetchAIProviderModels + llm.APIError detail scrubbing (short and across 300-rune boundary).
	prov := settings.AIProvider{
		Name:    "GW",
		Format:  settings.AIProviderFormatChat,
		BaseURL: "http://127.0.0.1:9999/v1",
	}
	for _, tc := range []struct {
		name         string
		msg          string
		wantContains string
	}{
		{"short-b64", "invalid credentials: " + b64, "[redacted]"},
		{"boundary-exact-redacted", strings.Repeat("x", aiProviderErrorMaxRunes-12) + b64 + " tail", "[redacted]"},
		{"boundary-prefix-cut", strings.Repeat("x", aiProviderErrorMaxRunes-5) + b64 + " tail", "[reda"},
	} {
		_, _, detail, canceled, err := fetchAIProviderModels(
			context.Background(), prov, "gw", "", secret, false,
			nil, "", nil, nil,
			func(context.Context, settings.AIProvider, string) ([]string, error) {
				return nil, &llm.APIError{Status: 401, Message: tc.msg}
			},
		)
		if err == nil || canceled {
			t.Fatalf("%s: expected non-canceled APIError, got err=%v canceled=%v", tc.name, err, canceled)
		}
		if strings.Contains(detail, b64[:8]) || strings.Contains(detail, secret[:8]) {
			t.Fatalf("%s: APIError detail leaked secret prefix across truncation: %q", tc.name, detail)
		}
		if !strings.Contains(detail, tc.wantContains) {
			t.Fatalf("%s: APIError detail missing redaction marker %q: %q", tc.name, tc.wantContains, detail)
		}
	}
}

func TestAICommitReloadDeferredWhileSettingsSaving(t *testing.T) {
	dir := t.TempDir()
	path := SettingsPath(dir)
	doneCh := make(chan func(), 16)
	w := New(Options{UserData: dir})
	w.updateFn = func(fn func()) { doneCh <- fn }
	defer func() { w.shutDown = true }()

	// Seed initial settings on disk.
	initial := settings.AICommitMessage{
		Backend:      settings.AICommitBackendACP,
		Agent:        settings.AIAgentCodex,
		Model:        "gpt-5",
		ThoughtLevel: "medium",
	}
	if err := settings.SaveAICommitMessage(path, initial); err != nil {
		t.Fatalf("seed settings: %v", err)
	}
	w.set.AICommitMessage = initial
	w.applied.AICommitMessage = initial
	w.page.aiCommit.syncFromEffective(initial)

	// 1. External change arrives while an unrelated write op (e.g. F54-1 provider save) fails without touching disk.
	gateFail := make(chan struct{})
	w.enqueueSettingsWriteOp(settingsWriteOp{
		run: func(string) error {
			<-gateFail
			return errors.New("canceled")
		},
		done: func(error) {},
	})
	extCfg := settings.AICommitMessage{
		Backend:      settings.AICommitBackendProvider,
		Provider:     "openai",
		Model:        "gpt-4.1-mini",
		ThoughtLevel: settings.AIEffortLow,
	}
	if err := settings.SaveAICommitMessage(path, extCfg); err != nil {
		t.Fatalf("external save: %v", err)
	}
	w.reloadSettings()
	if !w.settingsReloadPending {
		t.Fatal("reloadSettings while settingsSaving must mark settingsReloadPending")
	}
	close(gateFail)
	// First callback finishes failed write op and starts the deferred reload; second applies reloaded settings.
	(<-doneCh)()
	(<-doneCh)()

	if w.set.AICommitMessage != extCfg || w.applied.AICommitMessage != extCfg {
		t.Fatalf("after deferred reload: set=%+v applied=%+v, want %+v", w.set.AICommitMessage, w.applied.AICommitMessage, extCfg)
	}
	if w.page.aiCommit.draft != extCfg || w.page.aiCommit.synced != extCfg || w.page.aiCommit.backendIndex != 1 {
		t.Fatalf("UI state after deferred reload: draft=%+v synced=%+v idx=%d", w.page.aiCommit.draft, w.page.aiCommit.synced, w.page.aiCommit.backendIndex)
	}
	if w.settingsSaving || len(w.settingsWrites) > 0 || w.settingsReloadPending || w.page.aiCommit.pendingOps != 0 {
		t.Fatalf("deferred reload should not re-trigger write or leave pending state: saving=%v writes=%d reloadPending=%v pendingOps=%d",
			w.settingsSaving, len(w.settingsWrites), w.settingsReloadPending, w.page.aiCommit.pendingOps)
	}

	// 2. Self write followed by a reload triggered during settingsSaving must keep the self-written value with no write-back.
	selfCfg := settings.AICommitMessage{
		Backend:      settings.AICommitBackendProvider,
		Provider:     "openai",
		Model:        "o4-mini",
		ThoughtLevel: settings.AIEffortHigh,
	}
	w.saveAICommitMessage(selfCfg)
	w.reloadSettings()
	(<-doneCh)() // saveAICommitMessage finishes and schedules deferred reload
	(<-doneCh)() // deferred reload reads disk and applies selfCfg as no-op
	if w.set.AICommitMessage != selfCfg || w.applied.AICommitMessage != selfCfg || w.page.aiCommit.draft != selfCfg {
		t.Fatalf("self write + deferred reload: set=%+v applied=%+v draft=%+v, want %+v",
			w.set.AICommitMessage, w.applied.AICommitMessage, w.page.aiCommit.draft, selfCfg)
	}
	if w.settingsSaving || len(w.settingsWrites) > 0 || w.settingsReloadPending || w.page.aiCommit.pendingOps != 0 {
		t.Fatalf("self write + deferred reload unexpectedly wrote back: saving=%v writes=%d reloadPending=%v pendingOps=%d",
			w.settingsSaving, len(w.settingsWrites), w.settingsReloadPending, w.page.aiCommit.pendingOps)
	}

	// 3. Reload that started before a write and lands while settingsSaving is true defers instead of applying stale data.
	w.reloadSettings()
	staleReloadFn := <-doneCh // goroutine finished reading selfCfg before the write started
	newerCfg := settings.AICommitMessage{
		Backend:      settings.AICommitBackendACP,
		Agent:        settings.AIAgentClaudeCode,
		Model:        "claude-sonnet-4-5",
		ThoughtLevel: "high",
	}
	w.saveAICommitMessage(newerCfg)
	// Deliver the pre-write reload callback while newerCfg's save is still in flight.
	staleReloadFn()
	if !w.settingsReloadPending {
		t.Fatal("in-flight reload landing during settingsSaving must defer via settingsReloadPending")
	}
	if got := w.effectiveAICommitMessage(); got != newerCfg {
		t.Fatalf("stale reload overwrote effective newerCfg: got %+v, want %+v", got, newerCfg)
	}
	(<-doneCh)() // newerCfg save finishes and triggers deferred reload
	(<-doneCh)() // deferred reload reads newerCfg from disk
	if w.set.AICommitMessage != newerCfg || w.applied.AICommitMessage != newerCfg || w.page.aiCommit.draft != newerCfg {
		t.Fatalf("after in-flight reload deferral: set=%+v applied=%+v draft=%+v, want %+v",
			w.set.AICommitMessage, w.applied.AICommitMessage, w.page.aiCommit.draft, newerCfg)
	}
}

func TestAICommitProviderModelCommitUnified(t *testing.T) {
	w := New(Options{})
	w.set.AICommitMessage = settings.AICommitMessage{
		Backend:  settings.AICommitBackendProvider,
		Provider: "openai",
	}
	w.applied = cloneSettings(w.set)

	// Valid manual typing trims and saves.
	w.page.aiCommit.draft.Model = "  gpt-4o-mini  "
	w.commitAICommitProviderModel(w.page.aiCommit.draft.Model, false)
	if w.page.aiCommit.providerModelErr != "" || w.set.AICommitMessage.Model != "gpt-4o-mini" {
		t.Fatalf("manual commit = err:%q saved:%q", w.page.aiCommit.providerModelErr, w.set.AICommitMessage.Model)
	}

	// Control character rejected identically for manual input and dropdown pick.
	for _, fromPick := range []bool{false, true} {
		w.commitAICommitProviderModel("bad\nmodel", fromPick)
		if w.page.aiCommit.providerModelErr == "" {
			t.Fatalf("fromPick=%v expected inline error for control char", fromPick)
		}
		if w.set.AICommitMessage.Model != "gpt-4o-mini" {
			t.Fatalf("fromPick=%v should not save invalid model: got %q", fromPick, w.set.AICommitMessage.Model)
		}
	}

	// Picking a valid model updates draft, clears error, and saves.
	w.commitAICommitProviderModel(" o4-mini ", true)
	if w.page.aiCommit.providerModelErr != "" || w.page.aiCommit.draft.Model != "o4-mini" || w.set.AICommitMessage.Model != "o4-mini" {
		t.Fatalf("pick valid = err:%q draft:%q saved:%q", w.page.aiCommit.providerModelErr, w.page.aiCommit.draft.Model, w.set.AICommitMessage.Model)
	}

	// Clearing ("Follow provider default") sets empty model and clears error.
	w.commitAICommitProviderModel("", true)
	if w.page.aiCommit.providerModelErr != "" || w.page.aiCommit.draft.Model != "" || w.set.AICommitMessage.Model != "" {
		t.Fatalf("clear = err:%q draft:%q saved:%q", w.page.aiCommit.providerModelErr, w.page.aiCommit.draft.Model, w.set.AICommitMessage.Model)
	}
}
