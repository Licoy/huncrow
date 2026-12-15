package app

import (
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/locales"
)

// Append API providers only to the chat picker. ACP detection, the default
// agent setting and commit generation keep their original list and ordering.
func (w *Workbench) aiChatAgents() []agents.Agent {
	w.ensureAIAgentsDetected()
	var list []agents.Agent
	if w.aiAgents.loaded {
		list = w.aiAgents.agents
	}
	if !w.aiProviderChatAvailable() || len(w.set.AIProviders) == 0 {
		return list
	}
	list = slices.Clip(list)
	for _, entry := range sortedAIProviders(w.set.AIProviders) {
		prov := entry.provider
		prov.Model = strings.TrimSpace(prov.Model)
		if prov.Model == "" {
			for _, model := range prov.Models {
				if prov.Model = strings.TrimSpace(model); prov.Model != "" {
					break
				}
			}
		}
		a := agents.Agent{
			ID: "provider:" + entry.id, ProviderID: entry.id, Provider: prov,
			Name: locales.AiChatProviderName(aiProviderDisplayName(entry.id, prov)), Status: agents.Ready,
		}
		if prov.Model == "" {
			a.Status = agents.Invalid
		}
		list = append(list, a)
	}
	return list
}

// aiChatAgentsLoading reports whether the first agent detection is still pending.
func (w *Workbench) aiChatAgentsLoading() bool {
	return !w.aiAgents.loaded && !w.ai.chat.isProvider()
}

// aiReadyAgents returns agents from list whose status is agents.Ready.
func aiReadyAgents(list []agents.Agent) []agents.Agent {
	ready := make([]agents.Agent, 0, len(list))
	for _, agent := range list {
		if agent.Status == agents.Ready {
			ready = append(ready, agent)
		}
	}
	return ready
}

// aiFindAgent returns the agent with the given ID from list.
func aiFindAgent(list []agents.Agent, id string) (agents.Agent, bool) {
	for _, agent := range list {
		if agent.ID == id {
			return agent, true
		}
	}
	return agents.Agent{}, false
}

// aiPickAgent selects the agent to use for a new chat: the user's header
// selection if still ready, otherwise agents.DefaultAgent.
func aiPickAgent(list []agents.Agent, selectedID, defaultID string) (agents.Agent, bool) {
	if selectedID != "" {
		if a, ok := aiFindAgent(list, selectedID); ok && a.Status == agents.Ready {
			return a, true
		}
	}
	id, ok := agents.DefaultAgent(list, defaultID)
	if !ok {
		return agents.Agent{}, false
	}
	return aiFindAgent(list, id)
}
