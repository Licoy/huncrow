package app

import (
	"errors"
	"io/fs"
	"reflect"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/aibrands"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) aiProviderChatAvailable() bool {
	return w.aiCanConnect() && w.trust.ctx.Err() == nil && !w.ws.IsRemote() && !w.ws.IsMultiRoot()
}

func (w *Workbench) aiSwitchBlocked(next agents.Agent) bool {
	return w.ai.chat.running() && (w.ai.chat.isProvider() || next.ProviderID != "")
}

func (w *Workbench) aiChatAgentEntry(a agents.Agent, current, dark bool) menuEntry {
	id := a.ID
	entry := menuEntry{
		Key: "ai-agent-" + id, Label: a.Name, Checked: current, Selected: current,
		Disabled: w.aiSwitchBlocked(a), Do: func() { w.aiSelectAgent(id) },
	}
	brand := aibrands.Agent(id)
	if a.ProviderID != "" {
		brand = aiProviderBrand(a.Provider)
		entry.Subtitle = a.Provider.Model
		if current && w.ai.chat.isProvider() {
			entry.Subtitle = w.ai.chat.agent.Provider.Model
		}
		if a.Status != agents.Ready {
			entry.Subtitle = locales.AiChatProviderModelRequired()
			entry.Do = func() { w.openAIProviderForm(a.ProviderID) }
		}
	}
	if brand != nil {
		entry.Image = brand.For(dark)
	} else {
		entry.Icon = icons.AI
	}
	return entry
}

func (w *Workbench) aiSwitchChat(agent agents.Agent) {
	w.aiCloseHistory()
	w.aiCloseCompletion()
	w.aiRestorePendingSendToDraft()
	w.ai.selectedAgentID = agent.ID
	w.aiStartChat(agent)
	w.ai.focusInput = true
}

// Keep the model choice in this window's chat. It never changes ACP defaults
// or the provider's model for other consumers, such as commit generation.
func (w *Workbench) aiProviderChatModelEntries(chat *aiChatSession, dark bool) []menuEntry {
	a := chat.agent
	cfg := w.set.AIProviders[a.ProviderID]
	models := sanitizeAIProviderModels(cfg.Models)
	if model := strings.TrimSpace(cfg.Model); model != "" && !slices.Contains(models, model) {
		models = append([]string{model}, models...)
	}
	entries := make([]menuEntry, 0, len(models)+1)
	if len(models) > 1 {
		entries = append(entries, menuEntry{Header: true, Label: locales.AiChatSwitchHint()})
	}
	for _, model := range models {
		selected := a.Provider.Model == model
		entry := menuEntry{
			Key: "provider-model-" + model, Label: model, Checked: selected, Selected: selected,
			Disabled: chat.status != aiChatReady,
			Do: func() {
				if w.ai.chat != chat || chat.status != aiChatReady || selected || !w.aiProviderChatAvailable() {
					return
				}
				next := a
				next.Provider.Model = model
				w.aiSwitchChat(next)
			},
		}
		if brand := aiModelBrand(a.ID, model, model); brand != nil {
			entry.Image = brand.For(dark)
		} else {
			entry.Icon = icons.Model
		}
		entries = append(entries, entry)
	}
	return entries
}

// Close only the conversation bound to the changed endpoint. Clear the
// pending auto-send before a newly detected agent can take over.
func (w *Workbench) aiChatProviderChanged(id string, before settings.AIProvider) {
	after, exists := w.set.AIProviders[id]
	if !exists && w.ai.selectedAgentID == "provider:"+id {
		w.ai.selectedAgentID = ""
	}
	chat := w.ai.chat
	if !chat.isProvider() || chat.agent.ProviderID != id || exists && reflect.DeepEqual(before, after) {
		return
	}
	if p := chat.preparing; p != nil {
		w.aiRestorePromptToDraft(p.text, p.refs)
	}
	w.aiRestorePendingSendToDraft()
	w.aiCloseCompletion()
	w.closeActiveAIChat()
	w.toast(locales.AiChatProviderUpdated())
}

func aiChatProviderError(err error) string {
	switch {
	case errors.Is(err, agents.ErrProviderWorkspace):
		return locales.AiChatProviderWorkspace()
	case errors.Is(err, agents.ErrProviderBusy):
		return locales.AiChatProviderBusy()
	case errors.Is(err, agents.ErrProviderContextLimit):
		return locales.AiChatProviderContextLimit()
	case errors.Is(err, agents.ErrProviderToolLimit):
		return locales.AiChatProviderToolLimit()
	case errors.Is(err, agents.ErrProviderFileTooLarge):
		return locales.AiChatProviderFileTooLarge()
	case errors.Is(err, agents.ErrProviderInvalidText), errors.Is(err, fsutil.ErrNotRegular):
		return locales.AiChatProviderInvalidText()
	case errors.Is(err, agents.ErrProviderFileChanged):
		return locales.AiChatProviderFileChanged()
	case errors.Is(err, agents.ErrProviderPermissionDenied):
		return locales.AiChatProviderDenied()
	case errors.Is(err, errProviderEditorUnavailable):
		return locales.AiChatProviderEditorUnavailable()
	case errors.Is(err, errProviderEditorReadOnly):
		return locales.AiFileReadOnly()
	case errors.Is(err, fsutil.ErrOutside):
		return locales.AiAttachOutsideWorkspace()
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, fs.ErrPermission):
		return locales.AiChatProviderFileAccess()
	case errors.Is(err, llm.ErrModelRequired):
		return locales.AiChatProviderModelRequired()
	case errors.Is(err, acp.ErrNotSupported), errors.Is(err, llm.ErrTextTooLarge):
		return locales.AiProviderErrProtocol()
	}
	short, _ := aiProviderErrorInfo(err, "")
	return short
}
