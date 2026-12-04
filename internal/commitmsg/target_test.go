package commitmsg

import (
	"errors"
	"testing"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/settings"
)

func TestResolveTarget(t *testing.T) {
	t.Run("ACP", testResolveACP)
	t.Run("provider", testResolveProvider)
	t.Run("provider options", testResolveProviderOptions)
	t.Run("unknown backend", func(t *testing.T) {
		_, err := ResolveTarget(ResolveInput{AIEnabled: true, Config: settings.AICommitMessage{Backend: "unknown"}})
		if !errors.Is(err, ErrNotConfigured) {
			t.Fatal(err)
		}
	})
}

func testResolveProviderOptions(t *testing.T) {
	for _, tc := range []struct {
		name, format, thoughtLevel, detail string
		wantErr                            error
	}{
		{name: "defaults"},
		{name: "chat", format: settings.AIProviderFormatChat, thoughtLevel: settings.AIEffortNone},
		{name: "responses", format: settings.AIProviderFormatResponses, thoughtLevel: settings.AIEffortXHigh},
		{name: "anthropic", format: settings.AIProviderFormatAnthropic, thoughtLevel: settings.AIEffortMedium},
		{name: "unknown format", format: "completions", wantErr: ErrProviderFormat, detail: "The provider API format is invalid"},
		{name: "whitespace format", format: " ", wantErr: ErrProviderFormat, detail: "The provider API format is invalid"},
		{name: "ACP thought level", thoughtLevel: "agent-defined", wantErr: ErrProviderThoughtLevel, detail: "The provider thought level is invalid"},
		{name: "whitespace thought level", thoughtLevel: " ", wantErr: ErrProviderThoughtLevel, detail: "The provider thought level is invalid"},
		{name: "padded thought level", thoughtLevel: " low ", wantErr: ErrProviderThoughtLevel, detail: "The provider thought level is invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := settings.AIProvider{BaseURL: "http://localhost:11434/v1", Model: "test", Format: tc.format}
			cfg := settings.AICommitMessage{
				Backend: settings.AICommitBackendProvider, Provider: "local", ThoughtLevel: tc.thoughtLevel,
			}
			target, err := ResolveTarget(ResolveInput{
				AIEnabled: true, Providers: map[string]settings.AIProvider{"local": provider}, Config: cfg,
			})
			if tc.detail != "" {
				if !errors.Is(err, tc.wantErr) || !errors.Is(err, ErrNotConfigured) || ClassifyError(err) != ErrKindNotConfigured || ErrorDetail(err) != tc.detail {
					t.Fatalf("error = %v, want %v, kind = %d, detail = %q", err, tc.wantErr, ClassifyError(err), ErrorDetail(err))
				}
				return
			}
			if err != nil || target.Kind != BackendProvider || target.Provider.Format != tc.format || target.ThoughtLevel != tc.thoughtLevel {
				t.Fatalf("target = %+v, error = %v", target, err)
			}
		})
	}
}

func testResolveACP(t *testing.T) {
	list := []agents.Agent{
		{ID: "first", Name: "First", Status: agents.Ready},
		{ID: "panel", Name: "Panel", Status: agents.Ready},
		{ID: "default", Name: "Default", Status: agents.Ready},
		{ID: "missing", Status: agents.MissingCLI},
		{ID: "disabled", Status: agents.Disabled},
	}
	for _, tc := range []struct {
		name, fixed, panel, defaultID, want string
		noReady, disabled                   bool
		err                                 error
		status                              agents.Status
	}{
		{name: "AI disabled", fixed: "panel", disabled: true, err: ErrAIDisabled},
		{name: "fixed", fixed: "first", panel: "panel", want: "first"},
		{name: "fixed unavailable", fixed: "missing", panel: "panel", want: "missing", status: agents.MissingCLI},
		{name: "fixed unknown", fixed: "unknown", panel: "panel", err: ErrNotConfigured},
		{name: "use panel", panel: "panel", defaultID: "default", want: "panel"},
		{name: "use default", panel: "missing", defaultID: "default", want: "default"},
		{name: "use first ready", panel: "missing", defaultID: "unknown", want: "first"},
		{name: "known panel unavailable", panel: "missing", defaultID: "disabled", noReady: true, want: "missing", status: agents.MissingCLI},
		{name: "known default unavailable", panel: "unknown", defaultID: "disabled", noReady: true, want: "disabled", status: agents.Disabled},
		{name: "none ready", noReady: true, err: ErrNotConfigured},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := ResolveInput{AIEnabled: !tc.disabled, Agents: list, PanelAgentID: tc.panel, DefaultAgentID: tc.defaultID,
				Config: settings.AICommitMessage{Agent: tc.fixed, Model: "chosen", ThoughtLevel: "high"}}
			if tc.noReady {
				in.Agents = list[3:]
			}
			got, err := ResolveTarget(in)
			if tc.status != agents.Ready {
				var unavailable *UnavailableAgentError
				if !errors.As(err, &unavailable) || unavailable.AgentID != tc.want || unavailable.Status != tc.status {
					t.Fatalf("unavailable error = %v", err)
				}
				return
			}
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("error = %v, want %v", err, tc.err)
				}
				return
			}
			if err != nil || got.Kind != BackendACP || got.Agent.ID != tc.want || got.DisplayName != got.Agent.Name {
				t.Fatalf("target = %+v, error = %v", got, err)
			}
			model, thought := "", ""
			if tc.fixed != "" {
				model, thought = in.Config.Model, in.Config.ThoughtLevel
			}
			if got.Model != model || got.ThoughtLevel != thought {
				t.Fatalf("model and effort = %q, %q, want %q, %q", got.Model, got.ThoughtLevel, model, thought)
			}
		})
	}
}

func testResolveProvider(t *testing.T) {
	for _, tc := range []struct {
		name, id, override, model, base, want string
		err                                   error
	}{
		{name: "override", id: "local", override: "manual", model: "default", want: "manual"},
		{name: "provider model", id: "local", model: "default", want: "default"},
		{name: "missing choice", err: ErrNotConfigured},
		{name: "deleted", id: "deleted", err: ErrProviderMissing},
		{name: "missing model", id: "local", override: " ", err: ErrModelMissing},
		{name: "invalid URL", id: "local", model: "default", base: "ftp://localhost", err: llm.ErrBaseURL},
		{name: "URL userinfo", id: "local", model: "default", base: "https://user@localhost", err: llm.ErrBaseURL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := settings.AIProvider{Name: "Local", Model: tc.model, BaseURL: tc.base,
				CredentialRef: "abc", Headers: map[string]string{"X-Test": "original"}, Models: []string{"original"}}
			if provider.BaseURL == "" {
				provider.BaseURL = "http://localhost:11434/v1"
			}
			got, err := ResolveTarget(ResolveInput{
				AIEnabled: true, Providers: map[string]settings.AIProvider{"local": provider},
				Config: settings.AICommitMessage{
					Backend: settings.AICommitBackendProvider, Provider: tc.id, Model: tc.override, ThoughtLevel: "low",
				},
			})
			if !errors.Is(err, tc.err) {
				t.Fatalf("error = %v, want %v", err, tc.err)
			}
			if err != nil {
				return
			}
			provider.Headers["X-Test"], provider.Models[0] = "changed", "changed"
			if got.Kind != BackendProvider || got.ProviderID != tc.id || got.Model != tc.want ||
				got.ThoughtLevel != "low" || got.DisplayName != "Local" || got.Provider.CredentialRef != "abc" ||
				got.Provider.Headers["X-Test"] != "original" || got.Provider.Models[0] != "original" {
				t.Fatalf("target = %+v", got)
			}
		})
	}
}
