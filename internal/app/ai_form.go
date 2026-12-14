package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type aiAgentForm struct {
	dialog *formDialog
	draft  *aiAgentDraft
	oldID  string
	preset *agents.Preset
}

func (w *Workbench) openAIAgentForm(oldID string) {
	var preset *agents.Preset
	var entry settings.AIAgent
	displayName := oldID
	if oldID != "" {
		preset = aiAgentPreset(oldID)
		if preset != nil {
			displayName = preset.Name
		}
		entry = w.set.AIAgents[oldID]
		if entry.Name != "" {
			displayName = entry.Name
		}
	}
	draft := newAIAgentDraft(oldID, entry)
	d := &formDialog{
		id: "ai-agent-form", title: locales.AiAgentAdd(), primary: locales.ActionSave(), wide: true, noEnterSubmit: true,
	}
	if oldID != "" {
		d.title = locales.AiAgentEdit(displayName)
	}
	f := &aiAgentForm{
		dialog: d,
		draft:  draft,
		oldID:  oldID,
		preset: preset,
	}
	d.body = func(c *ui.Context, p *theme.Palette, _ *formDialog) { f.body(c, p, w) }
	d.available = func() bool {
		return draft.validate(oldID, preset, w.set.AIAgents).valid()
	}
	d.submit = func() {
		v := draft.validate(oldID, preset, w.set.AIAgents)
		if !v.valid() {
			return
		}
		w.dismissForm(d)
		v.agent.Options = w.set.AIAgents[oldID].Clone().Options
		prevGen := w.aiAgents.gen
		w.saveAIAgent(v.id, v.agent)
		if w.aiAgents.gen == prevGen {
			w.detectAIAgents()
		}
	}
	w.showForm(d)
}

func (f *aiAgentForm) body(c *ui.Context, p *theme.Palette, w *Workbench) {
	d, draft := f.dialog, f.draft
	isNew := f.oldID == ""
	v := draft.validate(f.oldID, f.preset, w.set.AIAgents)

	setupDialogScroll(c.Key("ai-form-scroll")).Shrink(1).Gap(theme.Space8).Children(func() {
		idHint := locales.AiAgentIDReadOnlyHint()
		if isNew {
			idHint = locales.AiAgentIDHint()
		}
		lspFormField(c.Key("ai-id-field"), p, locales.AiAgentID(), idHint, func() {
			if isNew {
				d.input(c.Key("ai-form-id"), p, locales.AiAgentID(), &draft.id, true).
					Font(theme.CodeFont).Placeholder(locales.AiAgentIDPlaceholder()).
					OnChange(func() { d.edit(&draft.id) })
			} else {
				ui.TextInputBase(c.Key("ai-form-id"), &draft.id).Height(theme.ButtonHeight).MinWidth(0).Grow(1).
					Padding(0, theme.Space8).Radius(theme.RadiusM).Background(p.Chrome).Border(theme.Hairline, p.Line).
					Font(theme.CodeFont).FontSize(theme.FontUI).TextColor(p.Text2).ReadOnly(true).Label(locales.AiAgentID())
			}
			if v.idErr != "" && (d.attempted || d.edited[&draft.id]) {
				ui.Text(c, v.idErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
			}
		})

		namePlaceholder := locales.AiAgentNamePlaceholder()
		if f.preset != nil {
			namePlaceholder = f.preset.Name
		}
		lspFormField(c.Key("ai-name-field"), p, locales.AiAgentName(), locales.AiAgentNameHint(), func() {
			d.input(c.Key("ai-form-name"), p, locales.AiAgentName(), &draft.name, !isNew).
				Placeholder(namePlaceholder).OnChange(func() { d.edit(&draft.name) })
		})

		cmdPlaceholder := f.commandPlaceholder(w)
		cmdHint := locales.AiAgentCommandCustomHint()
		if f.preset != nil {
			cmdHint = locales.AiAgentCommandPresetHint()
			if f.preset.Kind == agents.KindAdapter && !w.isRemote() {
				cmdHint = locales.AiAdapterCommandHint()
			}
		}
		lspFormField(c.Key("ai-command-field"), p, locales.AiAgentCommand(), cmdHint, func() {
			d.input(c.Key("ai-form-command"), p, locales.AiAgentCommand(), &draft.command, false).
				Font(theme.CodeFont).Placeholder(cmdPlaceholder).
				OnChange(func() { d.edit(&draft.command) })
			if v.commandErr != "" && (d.attempted || d.edited[&draft.command]) {
				ui.Text(c, v.commandErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
			}
		})

		envHint := locales.LspServerEnvHint()
		if draft.legacyEnv != nil {
			envHint = locales.LspServerEnvLegacy()
		}
		lspFormField(c.Key("ai-env-field"), p, locales.LspServerEnv(), envHint, func() {
			ta := ui.TextAreaBase(c.Key("ai-form-env"), &draft.env).Height(theme.LSPFormAreaHeight).
				Font(theme.CodeFont).FontSize(theme.FontUI).TextColor(p.Text).CaretColor(p.Accent).
				Padding(theme.Space6, theme.Space8).Radius(theme.RadiusM).Background(p.Base).Border(theme.Hairline, p.Line).
				ReadOnly(draft.legacyEnv != nil).Label(locales.LspServerEnv())
			if ta.Changed() {
				d.edit(&draft.env)
			}
			ta.OnChange(func() { d.edit(&draft.env) })
			if v.envErr != "" && (d.attempted || d.edited[&draft.env]) {
				ui.Text(c, v.envErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
			}
		})
	})
}

func (f *aiAgentForm) commandPlaceholder(w *Workbench) string {
	if f.preset == nil {
		return locales.AiAgentCommandPlaceholder()
	}
	if f.preset.Kind == agents.KindNative {
		return shellenv.JoinCommandLine(append([]string{f.preset.CLI}, f.preset.Args...))
	}
	if s := w.lsp.install; s != nil && f.preset.Adapter != "" {
		if cmd := s.snapshot.adapters[f.preset.Adapter].installed.Command; len(cmd) > 0 {
			return shellenv.JoinCommandLine(cmd)
		}
	}
	return f.preset.Adapter
}
