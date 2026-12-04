// Package commitmsg generates a commit message from a frozen Git commit plan.
package commitmsg

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/settings"
)

// BackendKind identifies the resolved text generation backend.
type BackendKind int

const (
	BackendACP BackendKind = iota + 1
	BackendProvider
)

// TargetSpec is a resolved target snapshot. Treat Agent and Provider as
// read-only once shared across goroutines.
type TargetSpec struct {
	Kind         BackendKind
	DisplayName  string
	Agent        agents.Agent
	ProviderID   string
	Provider     settings.AIProvider
	Model        string
	ThoughtLevel string
}

// ResolveInput holds the settings and detected agents. The caller keeps its
// maps and slices read-only during resolution.
type ResolveInput struct {
	AIEnabled      bool
	Config         settings.AICommitMessage
	Providers      map[string]settings.AIProvider
	Agents         []agents.Agent
	PanelAgentID   string
	DefaultAgentID string
}

// UnavailableAgentError identifies a configured agent that is not ready.
// Treat its fields as read-only when sharing the error.
type UnavailableAgentError struct {
	AgentID string
	Status  agents.Status
}

func (e *UnavailableAgentError) Error() string { return "commitmsg: selected ACP agent is unavailable" }

// ResolveTarget resolves a target without I/O or loading any credentials.
func ResolveTarget(in ResolveInput) (TargetSpec, error) {
	if !in.AIEnabled {
		return TargetSpec{}, ErrAIDisabled
	}
	switch in.Config.EffectiveBackend() {
	case settings.AICommitBackendACP:
		return resolveACP(in)
	case settings.AICommitBackendProvider:
		return resolveProvider(in.Config, in.Providers)
	default:
		return TargetSpec{}, ErrNotConfigured
	}
}

func resolveACP(in ResolveInput) (TargetSpec, error) {
	cfg := in.Config
	if cfg.Agent != "" {
		target, err := resolveAgent(in.Agents, cfg.Agent)
		if err != nil {
			return TargetSpec{}, err
		}
		target.Model, target.ThoughtLevel = cfg.Model, cfg.ThoughtLevel
		return target, nil
	}
	panel, panelErr := resolveAgent(in.Agents, in.PanelAgentID)
	if panelErr == nil {
		return panel, nil
	}
	if id, ok := agents.DefaultAgent(in.Agents, in.DefaultAgentID); ok {
		return resolveAgent(in.Agents, id)
	}
	if !errors.Is(panelErr, ErrNotConfigured) {
		return TargetSpec{}, panelErr
	}
	return resolveAgent(in.Agents, in.DefaultAgentID)
}

func resolveAgent(list []agents.Agent, id string) (TargetSpec, error) {
	for _, agent := range list {
		if id == "" || agent.ID != id {
			continue
		}
		if agent.Status != agents.Ready {
			return TargetSpec{}, &UnavailableAgentError{AgentID: id, Status: agent.Status}
		}
		return TargetSpec{
			Kind: BackendACP, DisplayName: cmp.Or(agent.Name, id), Agent: cloneAgent(agent),
		}, nil
	}
	return TargetSpec{}, ErrNotConfigured
}

func cloneAgent(agent agents.Agent) agents.Agent {
	agent.Launch.Args = slices.Clone(agent.Launch.Args)
	agent.Launch.Env = slices.Clone(agent.Launch.Env)
	if agent.Preset != nil {
		preset := *agent.Preset
		preset.Args = slices.Clone(preset.Args)
		preset.LoginHint = slices.Clone(preset.LoginHint)
		agent.Preset = &preset
	}
	return agent
}

func resolveProvider(cfg settings.AICommitMessage, providers map[string]settings.AIProvider) (TargetSpec, error) {
	if cfg.Provider == "" {
		return TargetSpec{}, ErrNotConfigured
	}
	provider, ok := providers[cfg.Provider]
	if !ok {
		return TargetSpec{}, ErrProviderMissing
	}
	if err := llm.ValidateBaseURL(provider.BaseURL); err != nil {
		return TargetSpec{}, err
	}
	if err := validateProviderOptions(provider.Format, cfg.ThoughtLevel); err != nil {
		return TargetSpec{}, err
	}
	model := cmp.Or(strings.TrimSpace(cfg.Model), strings.TrimSpace(provider.Model))
	if model == "" {
		return TargetSpec{}, ErrModelMissing
	}
	return TargetSpec{
		Kind: BackendProvider, DisplayName: cmp.Or(strings.TrimSpace(provider.Name), cfg.Provider),
		ProviderID: cfg.Provider, Provider: provider.Clone(), Model: model, ThoughtLevel: cfg.ThoughtLevel,
	}, nil
}

func validateProviderOptions(format, thoughtLevel string) error {
	switch format {
	case "", settings.AIProviderFormatChat, settings.AIProviderFormatResponses, settings.AIProviderFormatAnthropic:
	default:
		return errProviderFormat
	}
	cfg := settings.AICommitMessage{Backend: settings.AICommitBackendProvider, ThoughtLevel: thoughtLevel}
	if _, err := cfg.Validate(); err != nil {
		return errProviderThoughtLevel
	}
	return nil
}
