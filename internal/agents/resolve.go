// Package agents manages ACP agents and local conversations with API providers.
package agents

import (
	"context"
	"maps"
	"path/filepath"
	"slices"

	"github.com/Licoy/huncrow/internal/lspinstall"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
)

// Status describes whether an agent has a usable local command.
type Status int

const (
	Ready Status = iota
	MissingCLI
	MissingAdapter
	NeedsNode
	Disabled
	Invalid
)

// Agent describes a resolved agent. Use its mutable fields from one
// goroutine at a time unless access is synchronized.
type Agent struct {
	ID, Name string
	Preset   *Preset
	Status   Status
	Detail   string
	Launch   LaunchCommand // Ready ACP agents only.

	// ProviderID selects a direct conversation. Provider contains only metadata
	// and an opaque credential reference, never the key itself.
	ProviderID string
	Provider   settings.AIProvider
}

// LaunchCommand contains an absolute executable path, its arguments and a
// process environment. Use the slices from one goroutine at a time unless
// access is synchronized.
type LaunchCommand struct {
	Command string
	Args    []string
	Env     []string
}

// Installer reports availability and installation state of managed adapters.
// A successful Installed call returns a usable command with an absolute executable.
type Installer interface {
	Available(name string) lspinstall.Availability
	Installed(name string) (lspinstall.Installed, bool)
}

// Detector finds a command using the supplied environment.
type Detector interface {
	LookPath(env []string, name string) (string, error)
}

type pathLookup func(env []string, name string) (string, error)

func (lookup pathLookup) LookPath(env []string, name string) (string, error) {
	return lookup(env, name)
}

// Resolve detects the built-in agents in display order, followed by custom IDs
// in lexical order. A nil installer reports missing adapters. A canceled
// context yields nil. Callers apply the global AIEnabled feature switch.
func Resolve(ctx context.Context, set settings.Settings, env []string, inst Installer) []Agent {
	return ResolveWithDetector(ctx, set, env, inst, pathLookup(shellenv.LookPath))
}

// ResolveWithDetector resolves agents with a caller-provided executable lookup.
func ResolveWithDetector(ctx context.Context, set settings.Settings, env []string, inst Installer, detector Detector) []Agent {
	presets := Presets()
	agents := make([]Agent, 0, len(presets)+len(set.AIAgents))
	presetIDs := make(map[string]bool, len(presets))
	for i := range presets {
		preset := &presets[i]
		presetIDs[preset.ID] = true
		agents = append(agents, Agent{ID: preset.ID, Name: preset.Name, Preset: preset})
	}
	for _, id := range slices.Sorted(maps.Keys(set.AIAgents)) {
		if !presetIDs[id] {
			agents = append(agents, Agent{ID: id, Name: id})
		}
	}

	check := detection{env: env, inst: inst, detector: detector}
	for i, agent := range agents {
		if ctx.Err() != nil {
			return nil
		}
		agents[i] = check.agent(agent, set.AIAgents[agent.ID])
	}
	if ctx.Err() != nil {
		return nil
	}
	return agents
}

type detection struct {
	env      []string
	inst     Installer
	detector Detector
}

func (d detection) agent(agent Agent, cfg settings.AIAgent) Agent {
	if cfg.Name != "" {
		agent.Name = cfg.Name
	}
	if cfg.Disabled {
		return agent.withStatus(Disabled, "")
	}

	env := launchEnv(d.env, cfg.Env)
	if agent.Preset != nil && len(cfg.Command) == 0 {
		return d.preset(agent, env)
	}
	if len(cfg.Command) == 0 {
		return agent.withStatus(Invalid, "empty command")
	}
	path, err := d.executable(env, cfg.Command[0])
	if err != nil {
		return agent.withStatus(Invalid, err.Error())
	}
	return agent.withStatus(Ready, path).withLaunch(path, cfg.Command[1:], env)
}

func (d detection) preset(agent Agent, env []string) Agent {
	preset := agent.Preset
	cli, err := d.executable(env, preset.CLI)
	if err != nil {
		return agent.withStatus(MissingCLI, err.Error())
	}
	if preset.Kind == KindNative {
		return agent.withStatus(Ready, cli).withLaunch(cli, preset.Args, env)
	}
	if d.inst != nil {
		if installed, ok := d.inst.Installed(preset.Adapter); ok {
			return agent.withStatus(Ready, cli).withLaunch(installed.Command[0], installed.Command[1:], env)
		}
		if d.inst.Available(preset.Adapter).Reason == lspinstall.ReasonNeedsNode {
			return agent.withStatus(NeedsNode, lspinstall.ErrNeedsNode.Error())
		}
	}
	return agent.withStatus(MissingAdapter, preset.Adapter)
}

func (d detection) executable(env []string, name string) (string, error) {
	path, err := d.detector.LookPath(env, name)
	if err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

func (a Agent) withStatus(status Status, detail string) Agent {
	a.Status, a.Detail = status, detail
	return a
}

func (a Agent) withLaunch(command string, args, env []string) Agent {
	a.Launch = LaunchCommand{Command: command, Args: slices.Clone(args), Env: env}
	return a
}

func launchEnv(base []string, overlay map[string]string) []string {
	// LookPath and os/exec use the last entry for a key, folding case on Windows.
	// Keep an explicit empty environment when neither source supplies entries.
	env := make([]string, 0, len(base)+len(overlay))
	env = append(env, base...)
	for _, key := range slices.Sorted(maps.Keys(overlay)) {
		env = append(env, key+"="+overlay[key])
	}
	return env
}

// DefaultAgent returns the configured agent if ready, otherwise the first ready agent.
func DefaultAgent(agents []Agent, configured string) (id string, ok bool) {
	for _, agent := range agents {
		if agent.Status != Ready {
			continue
		}
		if agent.ID == configured {
			return agent.ID, true
		}
		if !ok {
			id, ok = agent.ID, true
		}
	}
	return id, ok
}
