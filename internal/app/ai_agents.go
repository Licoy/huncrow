package app

import (
	"context"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/aibrands"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	aiTestTimeout     = 60 * time.Second
	aiTestStderrLines = 5
	aiSuccessMaxRunes = 40
)

type aiAgentsState struct {
	started     bool
	loaded      bool
	detecting   bool
	waitingEnv  bool
	remoteScope string
	gen         uint64
	cancel      context.CancelFunc
	agents      []agents.Agent
	tests       map[string]*aiAgentTestState
}

type aiAgentTestState struct {
	gen       uint64
	launchKey string
	running   bool
	cancel    context.CancelFunc
	info      *acp.AgentInfo
	errText   string
}

type aiStatusKind int

const (
	aiStatusNone aiStatusKind = iota
	aiStatusDetecting
	aiStatusProgress
	aiStatusInstallError
	aiStatusTesting
	aiStatusTestSuccess
	aiStatusTestFailed
	aiStatusReady
	aiStatusMissingCLI
	aiStatusMissingAdapter
	aiStatusNeedsNode
	aiStatusDisabled
	aiStatusInvalid
)

type aiAgentStatusInfo struct {
	kind    aiStatusKind
	text    string
	tooltip string
	spinner bool
}

type aiMenuAction int

const (
	aiMenuTest aiMenuAction = iota
	aiMenuHomepage
	aiMenuEdit
	aiMenuOutput
	aiMenuReset
	aiMenuSep
	aiMenuUninstall
	aiMenuDelete
)

type aiAgentMenuItem struct {
	action   aiMenuAction
	disabled bool
	danger   bool
}

type aiDefaultAgentOption struct {
	id          string
	label       string
	unavailable bool
}

func aiAdapterNames() []string {
	var names []string
	for _, p := range agents.Presets() {
		if p.Adapter != "" {
			names = append(names, p.Adapter)
		}
	}
	return names
}

func isAIAdapter(name string) bool {
	for _, p := range agents.Presets() {
		if p.Adapter != "" && p.Adapter == name {
			return true
		}
	}
	return false
}

func isAIAgentPresetID(id string) bool {
	return aiAgentPreset(id) != nil
}

func aiAgentPreset(id string) *agents.Preset {
	for _, p := range agents.Presets() {
		if p.ID == id {
			cp := p
			return &cp
		}
	}
	return nil
}

// aiEmptyAgentEntry reports whether a overrides nothing about how the agent
// is listed or launched; its chat option defaults do not count.
func aiEmptyAgentEntry(a settings.AIAgent) bool {
	return !a.Disabled && strings.TrimSpace(a.Name) == "" && len(a.Command) == 0 && len(a.Env) == 0
}

// aiAgentLaunchesEqual reports whether a and b configure the same agents,
// ignoring chat option defaults, which need no new detection.
func aiAgentLaunchesEqual(a, b map[string]settings.AIAgent) bool {
	strip := func(m map[string]settings.AIAgent) map[string]settings.AIAgent {
		out := make(map[string]settings.AIAgent, len(m))
		for id, agent := range m {
			agent.Options = nil
			if !aiEmptyAgentEntry(agent) || !isAIAgentPresetID(id) {
				out[id] = agent
			}
		}
		return out
	}
	return reflect.DeepEqual(strip(a), strip(b))
}

func aiLaunchKey(cmd agents.LaunchCommand) string {
	var b strings.Builder
	b.WriteString(cmd.Command)
	for _, arg := range cmd.Args {
		b.WriteByte(0)
		b.WriteString(arg)
	}
	b.WriteByte(1)
	for _, env := range cmd.Env {
		b.WriteByte(0)
		b.WriteString(env)
	}
	return b.String()
}

func (s *aiAgentsState) beginDetect() uint64 {
	s.started = true
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.gen++
	s.detecting = true
	return s.gen
}

func (s *aiAgentsState) applyDetected(gen uint64, resolved []agents.Agent) bool {
	if gen != s.gen {
		return false
	}
	s.detecting = false
	s.loaded = true
	s.cancel = nil
	s.agents = resolved
	s.pruneTestsForAgents(resolved)
	return true
}

func (s *aiAgentsState) clearTest(id string) {
	test := s.tests[id]
	if test == nil {
		return
	}
	test.gen++
	test.running = false
	if test.cancel != nil {
		test.cancel()
		test.cancel = nil
	}
	delete(s.tests, id)
}

func (s *aiAgentsState) clearIdleTests() {
	for id, test := range s.tests {
		if !test.running {
			delete(s.tests, id)
		}
	}
}

func (s *aiAgentsState) pruneTestsForSettings(user map[string]settings.AIAgent) {
	for id := range s.tests {
		if !isAIAgentPresetID(id) {
			if _, exists := user[id]; !exists {
				s.clearTest(id)
				continue
			}
		}
		if cfg, ok := user[id]; ok && cfg.Disabled {
			s.clearTest(id)
		}
	}
}

func (s *aiAgentsState) pruneTestsForAgents(resolved []agents.Agent) {
	byID := make(map[string]agents.Agent, len(resolved))
	for _, agent := range resolved {
		byID[agent.ID] = agent
	}
	for id, test := range s.tests {
		agent, ok := byID[id]
		if !ok || agent.Status != agents.Ready || test.launchKey != aiLaunchKey(agent.Launch) {
			s.clearTest(id)
		}
	}
}

func (s *aiAgentsState) beginTest(id string, launch agents.LaunchCommand, cancel context.CancelFunc) uint64 {
	if s.tests == nil {
		s.tests = make(map[string]*aiAgentTestState)
	}
	test := s.tests[id]
	if test == nil {
		test = &aiAgentTestState{}
		s.tests[id] = test
	} else if test.cancel != nil {
		test.cancel()
	}
	test.gen++
	test.launchKey = aiLaunchKey(launch)
	test.running = true
	test.cancel = cancel
	test.info = nil
	test.errText = ""
	return test.gen
}

func (s *aiAgentsState) applyTestResult(id string, gen uint64, info acp.AgentInfo, err error) bool {
	test := s.tests[id]
	if test == nil || !test.running || test.gen != gen {
		return false
	}
	test.running = false
	test.cancel = nil
	if err == nil {
		cp := info
		test.info = &cp
		test.errText = ""
	} else {
		test.info = nil
		test.errText = aiTestErrorTooltip(err)
	}
	return true
}

func (w *Workbench) stopAIAgents() {
	w.aiAgents.gen++
	w.aiAgents.detecting = false
	w.aiAgents.waitingEnv = false
	if w.aiAgents.cancel != nil {
		w.aiAgents.cancel()
		w.aiAgents.cancel = nil
	}
	for id := range w.aiAgents.tests {
		w.aiAgents.clearTest(id)
	}
}

func (w *Workbench) resetAIAgentsCache() {
	w.stopAIAgents()
	w.aiAgents.started = false
	w.aiAgents.loaded = false
	w.aiAgents.remoteScope = ""
	w.aiAgents.agents = nil
}

func (w *Workbench) ensureAIAgentsDetected() {
	if w.isRemote() {
		wantScope := w.remoteWorkspaceHandleID()
		if w.aiAgents.started && w.aiAgents.remoteScope == wantScope && wantScope != "" {
			return
		}
		w.detectAIAgents()
		return
	}
	if w.aiAgents.remoteScope != "" {
		w.resetAIAgentsCache()
	}
	if w.aiAgents.started {
		return
	}
	w.detectAIAgents()
}

func (w *Workbench) refreshAIAgents() {
	w.aiAgents.clearIdleTests()
	w.detectAIAgents()
}

func (w *Workbench) detectAIAgents() {
	if w.shutDown {
		return
	}
	if w.isRemote() {
		w.detectRemoteAIAgents()
		return
	}
	w.aiAgents.remoteScope = ""
	gen := w.aiAgents.beginDetect()
	var (
		env            []string
		inst           agents.Installer
		needResolveEnv bool
	)
	if w.opts.UserData != "" {
		w.beginLSPInstaller()
		s := w.lsp.install
		if s == nil || s.epoch == nil || s.epoch.installer == nil {
			w.aiAgents.waitingEnv = true
			return
		}
		w.aiAgents.waitingEnv = false
		env = slices.Clone(s.epoch.env)
		inst = s.epoch.installer
	} else {
		w.aiAgents.waitingEnv = false
		switch {
		case len(w.gitEnv.env) != 0:
			env = slices.Clone(w.gitEnv.env)
		case w.opts.Environ != nil:
			env = slices.Clone(w.processEnv())
		case w.win == nil && w.updateFn == nil:
			// Headless widget tests without an update callback cannot deliver async results;
			// avoid spawning a login shell subprocess during unrelated UI tests.
			w.aiAgents.detecting = false
			return
		default:
			needResolveEnv = true
		}
	}

	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	w.aiAgents.cancel = cancel
	snap := w.set.Clone()
	go func() {
		defer cancel()
		if needResolveEnv {
			env = w.resolveLoginEnvironment(ctx)
		}
		if ctx.Err() != nil {
			return
		}
		resolved := agents.Resolve(ctx, snap, env, inst)
		if ctx.Err() != nil {
			return
		}
		w.updateLive(func() {
			if w.aiAgents.applyDetected(gen, resolved) {
				w.aiOnAgentsResolved()
			}
		})
	}()
}

// detectRemoteAIAgents detects ACP agents installed on the connected remote SSH
// host using remotessh.ACPDetector without passing the local lspinstall installer.
// Detection is blocked while the remote workspace is untrusted/restricted.
func (w *Workbench) detectRemoteAIAgents() {
	sess := w.remote.session
	wsBackend := w.remote.wsBackend
	if w.ws == nil || !w.ws.IsRemote() || sess == nil || wsBackend == nil ||
		w.trust.ctx == nil || wsBackend.Restricted() || w.remote.disconnected {
		w.resetAIAgentsCache()
		return
	}
	wsHandleID := wsBackend.HandleID()
	gen := w.aiAgents.beginDetect()
	w.aiAgents.waitingEnv = false
	w.aiAgents.remoteScope = wsHandleID

	_, detector, _ := sess.ACPRuntime(wsHandleID, wsBackend)
	parent := w.trust.ctx
	if parent == nil {
		parent = w.ctx
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	w.aiAgents.cancel = cancel
	snap := w.set.Clone()
	remoteEnv := slices.Clone(w.remote.acpEnv)
	go func() {
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		resolved := agents.ResolveWithDetector(ctx, snap, remoteEnv, nil, detector)
		if ctx.Err() != nil {
			return
		}
		w.updateLive(func() {
			if w.remote.session != sess || w.remote.wsBackend != wsBackend {
				return
			}
			if w.aiAgents.applyDetected(gen, resolved) {
				w.aiOnAgentsResolved()
			}
		})
	}()
}

func aiInitialAgents(user map[string]settings.AIAgent) []agents.Agent {
	presets := agents.Presets()
	out := make([]agents.Agent, 0, len(presets)+len(user))
	presetIDs := make(map[string]bool, len(presets))
	for i := range presets {
		preset := &presets[i]
		presetIDs[preset.ID] = true
		cfg := user[preset.ID]
		name := preset.Name
		if cfg.Name != "" {
			name = cfg.Name
		}
		status := agents.MissingCLI
		if cfg.Disabled {
			status = agents.Disabled
		}
		out = append(out, agents.Agent{
			ID:     preset.ID,
			Name:   name,
			Preset: preset,
			Status: status,
		})
	}
	for _, id := range slices.Sorted(maps.Keys(user)) {
		if presetIDs[id] {
			continue
		}
		cfg := user[id]
		name := id
		if cfg.Name != "" {
			name = cfg.Name
		}
		status := agents.Invalid
		if cfg.Disabled {
			status = agents.Disabled
		}
		out = append(out, agents.Agent{
			ID:     id,
			Name:   name,
			Status: status,
		})
	}
	return out
}

func (w *Workbench) aiAgentsList() []agents.Agent {
	if w.aiAgents.loaded {
		return w.aiAgents.agents
	}
	return aiInitialAgents(w.set.AIAgents)
}

func aiAgentsMatch(list []agents.Agent, user map[string]settings.AIAgent, matches func(...string) bool) bool {
	if len(list) == 0 {
		list = aiInitialAgents(user)
	}
	for _, agent := range list {
		cfg := user[agent.ID]
		if matches(agent.ID, agent.Name, agent.Launch.Command) || matches(cfg.Command...) {
			return true
		}
		if agent.Preset != nil && matches(agent.Preset.CLI, agent.Preset.Adapter) {
			return true
		}
	}
	return false
}

func aiDefaultAgentOptions(list []agents.Agent, configured string) []aiDefaultAgentOption {
	options := []aiDefaultAgentOption{{
		id:    "",
		label: locales.SettingAIDefaultAgentAuto(),
	}}
	var configuredAgent *agents.Agent
	for i := range list {
		agent := &list[i]
		if agent.ID == configured {
			configuredAgent = agent
		}
		if agent.Status == agents.Ready {
			options = append(options, aiDefaultAgentOption{
				id:    agent.ID,
				label: agent.Name,
			})
		}
	}
	if configured != "" && (configuredAgent == nil || configuredAgent.Status != agents.Ready) {
		name := configured
		if configuredAgent != nil && configuredAgent.Name != "" {
			name = configuredAgent.Name
		}
		options = append(options, aiDefaultAgentOption{
			id:          configured,
			label:       locales.SettingAIDefaultAgentUnavailable(name),
			unavailable: true,
		})
	}
	return options
}

func (w *Workbench) aiDefaultAgentControl(c *ui.Context, p *theme.Palette) {
	list := w.aiAgentsList()
	options := aiDefaultAgentOptions(list, w.set.AIDefaultAgent)
	labels := make(map[string]string, len(options))
	unavailable := make(map[string]bool, len(options))
	for _, opt := range options {
		labels[opt.id] = opt.label
		if opt.unavailable {
			unavailable[opt.id] = true
		}
	}
	display := func(id string) string {
		if label, ok := labels[id]; ok {
			return label
		}
		if id == "" {
			return locales.SettingAIDefaultAgentAuto()
		}
		return locales.SettingAIDefaultAgentUnavailable(id)
	}
	sel := ui.SelectBase(c, &w.set.AIDefaultAgent)
	sel.Trigger.Width(theme.SettingControl).Height(theme.ButtonHeight).Padding(0, theme.Space10).Gap(theme.Space6).
		Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).
		Label(settingName("ai.defaultAgent")).Cursor(ui.CursorPointer)
	if sel.Trigger.Hovered() {
		sel.Trigger.Background(p.Hover.Over(p.Elev))
	}
	sel.Trigger.Children(func() {
		cur := w.set.AIDefaultAgent
		color := p.Text
		if unavailable[cur] {
			color = p.Text2
		}
		if brand := aibrands.Agent(cur); brand != nil {
			aiBrandImage(c, p, brand, theme.SwitcherIcon)
		}
		ui.Text(c, display(cur)).FontSize(theme.FontUI).TextColor(color).Grow(1).MinWidth(0).SingleLine()
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3)
	})
	sel.Popup(func(panel ui.Element) {
		theme.ShadowPopover.On(panel, p).Width(theme.SettingControl).Margin(theme.Space4, 0, 0, 0).
			Padding(theme.Space4).Radius(theme.RadiusL).Background(p.Elev).Border(theme.Hairline, p.Line)
		cur := w.set.AIDefaultAgent
		for _, opt := range options {
			item := sel.Item(opt.id).Height(theme.OmniRowHeight).Padding(0, theme.Space10).Gap(theme.Space6).Radius(theme.RadiusS)
			if opt.unavailable {
				item.Disabled(true).Cursor(ui.CursorDefault)
			} else {
				item.Cursor(ui.CursorPointer)
			}
			color := p.Text
			if opt.unavailable {
				color = p.Text3
			}
			if item.Highlighted() {
				item.Background(p.Hover)
			}
			if opt.id == cur {
				item.Background(p.Select)
				if !opt.unavailable {
					color = p.AccentText
				}
			}
			brand := aibrands.Agent(opt.id)
			item.Children(func() {
				if brand != nil {
					aiBrandImage(c, p, brand, theme.SwitcherIcon)
				}
				ui.Text(c, opt.label).FontSize(theme.FontUI).TextColor(color).SingleLine()
			})
		}
	})
	if sel.Trigger.Changed() {
		w.saveAIDefaultAgent(w.set.AIDefaultAgent)
	}
}

func (w *Workbench) aiAgentsHeaderActions(c *ui.Context) {
	refreshLabel := locales.AiAgentRefresh()
	refreshTip := refreshLabel
	if w.aiAgents.detecting {
		refreshTip = locales.AiAgentDetecting()
	}
	IconButton{
		Icon:     icons.Refresh,
		Label:    refreshLabel,
		Tooltip:  refreshTip,
		Disabled: w.aiAgents.detecting,
	}.Build(c.Key("ai-agents-refresh")).OnClick(w.refreshAIAgents)
	IconButton{
		Icon:  icons.Add,
		Label: locales.AiAgentAdd(),
	}.Build(c.Key("ai-agents-add")).OnClick(func() { w.openAIAgentForm("") })
}

func (w *Workbench) aiAgentsControl(c *ui.Context, p *theme.Palette) {
	w.ensureLSPInstallDetails()
	list := w.aiAgentsList()
	ui.Column(c).AlignItems(ui.Stretch).Background(p.InsetFill()).Border(theme.Hairline, p.Line).
		Radius(theme.RadiusM).Clip().Children(func() {
		for i, agent := range list {
			if i > 0 {
				ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
			}
			w.aiAgentRow(c, p, agent)
		}
	})
}

func (w *Workbench) aiAgentRow(c *ui.Context, p *theme.Palette, agent agents.Agent) {
	key := "ai-agent-" + agent.ID
	cfg, overridden := w.set.AIAgents[agent.ID]
	overridden = overridden && !aiEmptyAgentEntry(cfg)
	var (
		adapterInfo lspInstallServer
		job         lspInstallJob
		failure     lspInstallFailure
	)
	isRemote := w.isRemote()
	if !isRemote {
		if s := w.lsp.install; s != nil && agent.Preset != nil && agent.Preset.Adapter != "" {
			adapterInfo = s.snapshot.adapters[agent.Preset.Adapter]
			job = s.jobs[agent.Preset.Adapter]
			if len(cfg.Command) == 0 && !cfg.Disabled {
				failure = s.failures[agent.Preset.Adapter]
			}
		}
	}
	busy := job.action != 0
	test := w.aiAgents.tests[agent.ID]
	statusInfo := aiAgentStatusFor(agent, w.aiAgents.detecting, w.aiAgents.loaded, adapterInfo, job, failure, test)
	if isRemote && (agent.Status == agents.MissingCLI || agent.Status == agents.MissingAdapter) && w.remoteAuthority() != "" {
		statusInfo.tooltip = locales.AiRemoteACPUnavailable(agent.Name, w.remoteAuthority())
	}

	rowBox := ui.Row(c.Key(key + "-row")).AlignItems(ui.Stretch)
	if !busy {
		rowBox.Cursor(ui.CursorPointer)
	}
	rowBox.Children(func() {
		rowBtn := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).Justify(ui.Start).Gap(theme.Space10).
			AlignItems(ui.Center).Padding(theme.Space8, theme.Space8, theme.Space8, theme.Space12).
			Clip().Role(ui.RoleButton).Label(locales.AiAgentEdit(agent.Name))
		setButtonDisabled(rowBtn, busy).DimDisabled(false)
		rowBtn.Children(func() {
			if brand := aibrands.Agent(agent.ID); brand != nil {
				img := aiBrandImage(c, p, brand, theme.FileIconSize)
				if agent.Status == agents.Disabled {
					img.Opacity(theme.AIDisabledAlpha)
				}
			} else {
				iconColor := p.Text2
				if agent.Status == agents.Disabled {
					iconColor = p.Text3
				}
				ui.Icon(c, icons.AI).FontSize(theme.FileIconSize).TextColor(iconColor).Shrink(0)
			}
			aiAgentSummary(c.Key("summary"), p, agent, cfg, overridden, adapterInfo)
			if statusInfo.kind != aiStatusNone {
				aiAgentStatusView(c, p, key, statusInfo)
			}
		})
		rowBtn.OnClick(func() { w.openAIAgentForm(agent.ID) })

		var actionBtn, moreBtn, sw ui.Element
		controls := ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(theme.Space6).
			Padding(0, theme.Space12, 0, 0)
		controls.Children(func() {
			actionBtn = w.aiAgentPrimaryAction(c, agent, adapterInfo, job, test, key)
			moreBtn = IconButton{Icon: icons.More, Label: locales.ActionMore()}.Build(c.Key(key + "-more"))
			w.popupMenu(c, p, moreBtn, popupMenuOptions{
				ID:        w.settingsMenuID("ai-agent:" + agent.ID),
				At:        ui.AnchorBottomEnd,
				Self:      ui.AnchorTopEnd,
				MarginTop: theme.Space4,
			}, func() []menuEntry {
				return w.aiAgentMenuEntries(agent, overridden, len(adapterInfo.installed.Command) > 0, busy, test != nil && test.running)
			})
			enabled := !cfg.Disabled
			sw = setButtonDisabled(ui.Switch(c.Key(key+"-enabled"), &enabled).
				Size(theme.SwitchSmallW, theme.SwitchSmallH).Radius(theme.RadiusFull).
				Label(locales.AiAgentEnable(agent.Name)), busy)
			sw.OnClick(func() {
				entry := w.set.AIAgents[agent.ID].Clone()
				entry.Disabled = !enabled
				w.saveAIAgent(agent.ID, entry)
			})
		})

		hovered := (!busy && (rowBox.Hovered() || controls.Hovered() || rowBtn.Hovered() || rowBtn.Pressed() || sw.Hovered() || sw.Pressed())) ||
			moreBtn.Hovered() || moreBtn.Pressed() ||
			(actionBtn.Valid() && (actionBtn.Hovered() || actionBtn.Pressed()))
		if hovered {
			rowBox.Background(p.Hover)
		}
	})
}

func aiAgentSummary(c *ui.Context, p *theme.Palette, agent agents.Agent, cfg settings.AIAgent, overridden bool, adapter lspInstallServer) {
	nameColor := p.Text
	if agent.Status == agents.Disabled {
		nameColor = p.Text3
	}
	ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Clip().Children(func() {
		ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).MinWidth(0).Children(func() {
			ui.Text(c, agent.Name).FontSize(theme.FontUI).FontWeight(theme.WeightMedium).
				TextColor(nameColor).SingleLine().MinWidth(0).Shrink(1)
			if tag := aiAgentTag(agent, cfg, overridden, adapter); tag != "" {
				ui.Text(c, tag).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
			}
		})
		idText, cmdText := aiAgentMeta(agent, cfg)
		if idText != "" || cmdText != "" {
			meta := ui.Row(c).Gap(theme.Space4).AlignItems(ui.Center).MinWidth(0)
			if tip := aiAgentMetaTooltip(agent, cfg); tip != "" {
				meta.Tooltip(tip)
			}
			meta.Children(func() {
				if idText != "" {
					ui.Text(c, idText).Font(theme.CodeFont).FontSize(theme.FontSmall).
						TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
				}
				if idText != "" && cmdText != "" {
					ui.Text(c, "·").FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
				}
				if cmdText != "" {
					ui.Text(c, cmdText).Font(theme.CodeFont).FontSize(theme.FontSmall).
						TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
				}
			})
		}
	})
}

func aiAgentTag(agent agents.Agent, cfg settings.AIAgent, overridden bool, adapter lspInstallServer) string {
	if agent.Preset == nil {
		return locales.LspServerCustom()
	}
	var parts []string
	if agent.Preset.Kind == agents.KindAdapter && len(cfg.Command) == 0 && adapter.installed.Version != "" {
		parts = append(parts, locales.LspInstallManaged(adapter.installed.Version))
	}
	if overridden {
		parts = append(parts, locales.LspServerModified())
	}
	return strings.Join(parts, " · ")
}

func aiAgentMeta(agent agents.Agent, cfg settings.AIAgent) (idText, cmdText string) {
	idText = agent.ID
	switch {
	case agent.Status == agents.Ready && agent.Launch.Command != "":
		cmdText = shellenv.JoinCommandLine(append([]string{agent.Launch.Command}, agent.Launch.Args...))
	case len(cfg.Command) > 0:
		cmdText = shellenv.JoinCommandLine(cfg.Command)
	case agent.Preset != nil && agent.Preset.Kind == agents.KindNative:
		cmdText = shellenv.JoinCommandLine(append([]string{agent.Preset.CLI}, agent.Preset.Args...))
	case agent.Preset != nil && agent.Preset.Kind == agents.KindAdapter:
		cmdText = agent.Preset.Adapter
	}
	return idText, cmdText
}

func aiAgentMetaTooltip(agent agents.Agent, cfg settings.AIAgent) string {
	var parts []string
	if agent.ID != "" {
		parts = append(parts, locales.AiAgentTipID(agent.ID))
	}
	_, cmdText := aiAgentMeta(agent, cfg)
	if cmdText != "" {
		parts = append(parts, locales.AiAgentTipCommand(cmdText))
	}
	if agent.Preset != nil && agent.Preset.Adapter != "" {
		parts = append(parts, locales.AiAgentTipAdapter(agent.Preset.Adapter))
	}
	return strings.Join(parts, "\n")
}

func aiAgentStatusView(c *ui.Context, p *theme.Palette, key string, info aiAgentStatusInfo) {
	color := aiStatusColor(p, info.kind)
	row := ui.Row(c.Key(key + "-status")).MinWidth(0).MaxWidthPercent(theme.AIAgentStatusMaxPercent).Shrink(1).AlignItems(ui.Center).Gap(theme.Space5)
	if info.tooltip != "" {
		row.Tooltip(info.tooltip)
	}
	row.Children(func() {
		if info.spinner {
			ui.Spinner(c).FontSize(theme.IconSmall).TextColor(color).Shrink(0)
		} else {
			ui.Box(c).Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).
				Background(color).Shrink(0)
		}
		tc := c
		if info.kind == aiStatusProgress {
			tc = c.Key(key + "-progress")
		}
		ui.Text(tc, info.text).FontSize(theme.FontSmall).TextColor(color).SingleLine().MinWidth(0).Shrink(1)
	})
}

func aiAgentStatusFor(agent agents.Agent, detecting, loaded bool, adapter lspInstallServer, job lspInstallJob, failure lspInstallFailure, test *aiAgentTestState) aiAgentStatusInfo {
	if job.action != 0 {
		text := job.text()
		return aiAgentStatusInfo{kind: aiStatusProgress, text: text, tooltip: text, spinner: true}
	}
	if test != nil && test.running {
		text := locales.AiAgentTesting()
		return aiAgentStatusInfo{kind: aiStatusTesting, text: text, tooltip: text, spinner: true}
	}
	if failure.err != nil {
		if text := lspInstallFailureText(failure); text != "" {
			return aiAgentStatusInfo{kind: aiStatusInstallError, text: text, tooltip: failure.err.Error()}
		}
	}
	if !loaded && detecting && agent.Status != agents.Disabled {
		return aiAgentStatusInfo{kind: aiStatusDetecting, text: locales.AiAgentDetecting(), spinner: true}
	}
	if agent.Status == agents.Ready && test != nil && !test.running && test.launchKey == aiLaunchKey(agent.Launch) {
		if test.info != nil {
			return aiAgentStatusInfo{
				kind:    aiStatusTestSuccess,
				text:    aiTestSuccessText(*test.info),
				tooltip: aiTestSuccessTooltip(*test.info),
			}
		}
		if test.errText != "" {
			return aiAgentStatusInfo{
				kind:    aiStatusTestFailed,
				text:    locales.AiAgentTestFailed(),
				tooltip: test.errText,
			}
		}
	}
	switch agent.Status {
	case agents.Ready:
		return aiAgentStatusInfo{kind: aiStatusReady, text: locales.AiAgentReady()}
	case agents.MissingCLI:
		cli := agent.ID
		if agent.Preset != nil && agent.Preset.CLI != "" {
			cli = agent.Preset.CLI
		}
		return aiAgentStatusInfo{kind: aiStatusMissingCLI, text: locales.AiAgentMissingCLI(cli), tooltip: agent.Detail}
	case agents.MissingAdapter:
		tip := ""
		if agent.Preset != nil {
			tip = locales.AiAdapterMissingHint(agent.Preset.Adapter)
		}
		if !adapter.available.Supported {
			if reason := lspInstallReasonText(adapter.available.Reason); reason != "" {
				tip = reason
			}
		}
		return aiAgentStatusInfo{kind: aiStatusMissingAdapter, text: locales.AiAgentMissingAdapter(), tooltip: tip}
	case agents.NeedsNode:
		return aiAgentStatusInfo{kind: aiStatusNeedsNode, text: locales.AiAgentNeedsNode(), tooltip: locales.LspInstallNeedsNode()}
	case agents.Disabled:
		return aiAgentStatusInfo{kind: aiStatusDisabled, text: locales.AiAgentDisabled()}
	case agents.Invalid:
		return aiAgentStatusInfo{kind: aiStatusInvalid, text: locales.AiAgentInvalid(), tooltip: agent.Detail}
	default:
		return aiAgentStatusInfo{}
	}
}

func aiStatusColor(p *theme.Palette, kind aiStatusKind) ui.Color {
	switch kind {
	case aiStatusReady, aiStatusTestSuccess:
		return p.Added
	case aiStatusProgress, aiStatusTesting, aiStatusDetecting:
		return p.AccentText
	case aiStatusMissingCLI, aiStatusMissingAdapter, aiStatusNeedsNode:
		return p.Warning
	case aiStatusInvalid, aiStatusTestFailed, aiStatusInstallError:
		return p.Deleted
	case aiStatusDisabled:
		return p.Text3
	default:
		return p.Text3
	}
}

func (w *Workbench) aiAgentPrimaryAction(c *ui.Context, agent agents.Agent, adapter lspInstallServer, job lspInstallJob, test *aiAgentTestState, key string) ui.Element {
	busy := job.action != 0
	if job.action != 0 && !job.finished && job.action != lspInstallRemove && agent.Preset != nil && agent.Preset.Adapter != "" {
		adapterName := agent.Preset.Adapter
		return IconButton{Icon: icons.Close, Label: locales.LspInstallCancel(), Disabled: job.cancel == nil}.
			Build(c.Key(key + "-cancel-install")).OnClick(func() { w.cancelLSPInstall(adapterName) })
	}
	if !w.isRemote() && agent.Status == agents.MissingAdapter && agent.Preset != nil && agent.Preset.Adapter != "" {
		adapterName := agent.Preset.Adapter
		s := w.lsp.install
		instReady := s != nil && s.epoch != nil && s.epoch.installer != nil
		if !instReady {
			tip := locales.LspInstallUnsupportedPlatform()
			if w.opts.UserData != "" {
				tip = locales.AiAgentInstallerPending()
			}
			return IconButton{
				Icon:     icons.Pull,
				Label:    locales.AiAgentInstallAdapter(adapterName),
				Tooltip:  tip,
				Disabled: true,
			}.Build(c.Key(key + "-install"))
		}
		if adapter.available.Supported {
			return IconButton{
				Icon:     icons.Pull,
				Label:    lspInstallButtonLabel(adapterName, adapter.available),
				Disabled: busy,
			}.Build(c.Key(key + "-install")).OnClick(func() { w.startLSPInstallAction(adapterName, lspInstallRun) })
		}
		return IconButton{
			Icon:     icons.Pull,
			Label:    locales.AiAgentInstallAdapter(adapterName),
			Tooltip:  lspInstallReasonText(adapter.available.Reason),
			Disabled: true,
		}.Build(c.Key(key + "-install"))
	}
	if agent.Status == agents.Ready {
		testing := test != nil && test.running
		label := locales.AiAgentTestConnection()
		tip := label
		if testing {
			tip = locales.AiAgentTesting()
		}
		return IconButton{
			Icon:     icons.Play,
			Label:    label,
			Tooltip:  tip,
			Disabled: testing || busy,
		}.Build(c.Key(key + "-test")).OnClick(func() { w.startAITestConnection(agent) })
	}
	ui.Box(c).Width(theme.IconButtonSmall).Shrink(0)
	return ui.Element{}
}

func aiAgentMenuItems(agent agents.Agent, overridden, adapterInstalled, busy, testing bool) []aiAgentMenuItem {
	rowBusy := busy || testing
	items := []aiAgentMenuItem{
		{action: aiMenuTest, disabled: agent.Status != agents.Ready || rowBusy},
	}
	if agent.Status == agents.MissingCLI && agent.Preset != nil && agent.Preset.Homepage != "" {
		items = append(items, aiAgentMenuItem{action: aiMenuHomepage})
	}
	items = append(items, aiAgentMenuItem{action: aiMenuEdit, disabled: rowBusy})
	if agent.Preset != nil && agent.Preset.Adapter != "" {
		items = append(items, aiAgentMenuItem{action: aiMenuOutput})
	}
	if agent.Preset != nil && overridden {
		items = append(items, aiAgentMenuItem{action: aiMenuReset, disabled: rowBusy})
	}

	var danger []aiAgentMenuItem
	if agent.Preset != nil && agent.Preset.Adapter != "" && adapterInstalled {
		danger = append(danger, aiAgentMenuItem{action: aiMenuUninstall, disabled: rowBusy, danger: true})
	}
	if agent.Preset == nil {
		danger = append(danger, aiAgentMenuItem{action: aiMenuDelete, disabled: rowBusy, danger: true})
	}
	if len(danger) > 0 {
		items = append(items, aiAgentMenuItem{action: aiMenuSep})
		items = append(items, danger...)
	}
	return items
}

func (w *Workbench) aiAgentMenuEntries(agent agents.Agent, overridden, adapterInstalled, busy, testing bool) []menuEntry {
	id, name := agent.ID, agent.Name
	key := "ai-agent-" + id
	items := aiAgentMenuItems(agent, overridden, adapterInstalled, busy, testing)
	entries := make([]menuEntry, 0, len(items))
	for _, item := range items {
		switch item.action {
		case aiMenuTest:
			entries = append(entries, menuEntry{
				Key:      key + "-test",
				Icon:     icons.Play,
				Label:    locales.AiAgentTestConnection(),
				Disabled: item.disabled,
				Do:       func() { w.startAITestConnection(agent) },
			})
		case aiMenuHomepage:
			url := agent.Preset.Homepage
			entries = append(entries, menuEntry{
				Key:   key + "-homepage",
				Icon:  icons.ExternalLink,
				Label: locales.AiAgentOpenHomepage(),
				Do:    func() { w.services.OpenURL(url) },
			})
		case aiMenuEdit:
			entries = append(entries, menuEntry{
				Key:      key + "-edit",
				Icon:     icons.Edit,
				Label:    locales.LspServerMenuEdit(),
				Disabled: item.disabled,
				Do:       func() { w.openAIAgentForm(id) },
			})
		case aiMenuOutput:
			if !w.isRemote() {
				entries = append(entries, menuEntry{
					Key:   key + "-output",
					Icon:  icons.OpenFile,
					Label: locales.AiAdapterOutput(),
					Do:    w.openAIAdapterOutput,
				})
			}
		case aiMenuReset:
			entries = append(entries, menuEntry{
				Key:      key + "-reset",
				Icon:     icons.Discard,
				Label:    locales.LspServerReset(),
				Disabled: item.disabled,
				Do:       func() { w.resetAIAgent(id) },
			})
		case aiMenuSep:
			entries = append(entries, menuEntry{Sep: true})
		case aiMenuUninstall:
			adapter := agent.Preset.Adapter
			entries = append(entries, menuEntry{
				Key:      key + "-uninstall",
				Icon:     icons.Delete,
				Label:    locales.AiAgentMenuUninstall(),
				Danger:   item.danger,
				Disabled: item.disabled,
				Do:       func() { w.confirmAIAdapterUninstall(name, adapter) },
			})
		case aiMenuDelete:
			entries = append(entries, menuEntry{
				Key:      key + "-delete",
				Icon:     icons.Delete,
				Label:    locales.ActionDelete(),
				Danger:   item.danger,
				Disabled: item.disabled,
				Do:       func() { w.confirmDeleteAIAgent(id, name) },
			})
		}
	}
	return entries
}

func (w *Workbench) confirmDeleteAIAgent(id, name string) {
	w.ask = &askRequest{
		title: locales.AiAgentDeleteConfirm(name), confirm: locales.ActionDelete(), danger: true, open: true,
		do: func() { w.removeAIAgent(id) },
	}
}

func (w *Workbench) confirmAIAdapterUninstall(name, adapter string) {
	w.ask = &askRequest{
		title: locales.AiAgentUninstallConfirm(name, adapter), confirm: locales.LspInstallUninstall(), danger: true, open: true,
		do: func() { w.startLSPInstallAction(adapter, lspInstallRemove) },
	}
}

type aiTestClient struct{}

func (aiTestClient) ReadTextFile(context.Context, acp.ReadTextFileRequest) (string, error) {
	return "", errors.New("file access is disabled during connection test")
}

func (aiTestClient) WriteTextFile(context.Context, acp.WriteTextFileRequest) error {
	return errors.New("file access is disabled during connection test")
}

func (aiTestClient) RequestPermission(context.Context, acp.PermissionRequest) (acp.PermissionOutcome, error) {
	return acp.PermissionOutcome{Cancelled: true}, nil
}

func (aiTestClient) SessionUpdate(acp.SessionNotification) {}

func (w *Workbench) aiTestTarget(parent context.Context) (string, context.Context, func() error, error) {
	if w.ws != nil && w.trust.ctx != nil {
		if w.ws.IsRemote() {
			if w.remote.session == nil || w.remote.wsBackend == nil || w.remote.wsBackend.Restricted() {
				return "", parent, nil, errors.New(locales.RemoteSSHErrRestricted())
			}
			return w.ws.Root(), w.trust.ctx, w.trustGuard(), nil
		}
		return w.ws.Root(), w.trust.ctx, w.trustGuard(), nil
	}
	if w.isRemote() {
		return "", parent, nil, errors.New(locales.RemoteSSHErrRestricted())
	}
	if w.opts.HomeDir != "" {
		return w.opts.HomeDir, parent, nil, nil
	}
	home, err := os.UserHomeDir()
	return home, parent, nil, err
}

func (w *Workbench) startAITestConnection(agent agents.Agent) {
	if w.shutDown || agent.Status != agents.Ready || agent.Launch.Command == "" {
		return
	}
	if existing := w.aiAgents.tests[agent.ID]; existing != nil && existing.running {
		return
	}
	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	dir, lifetime, guard, dirErr := w.aiTestTarget(parent)
	ctx, cancel := context.WithTimeout(lifetime, aiTestTimeout)
	gen := w.aiAgents.beginTest(agent.ID, agent.Launch, cancel)
	spec := acp.LaunchSpec{
		Command: agent.Launch.Command,
		Args:    slices.Clone(agent.Launch.Args),
		Env:     slices.Clone(agent.Launch.Env),
		Dir:     dir,
	}
	clientInfo := acp.ClientInfo{
		Name:    "huncrow",
		Title:   "Huncrow",
		Version: w.opts.AppVersion,
	}
	agentID := agent.ID
	proxy := w.opts.Proxy
	var startOpts []acp.Option
	startOpts = append(startOpts, acp.WithProxy(proxy))
	if w.isRemote() && w.remote.session != nil && w.remote.wsBackend != nil {
		starter, _, _ := w.remote.session.ACPRuntime(w.remote.wsBackend.HandleID(), w.remote.wsBackend)
		startOpts = append(startOpts, acp.WithProcessStarter(starter), acp.WithRemotePathStyle(fsutil.POSIXStyle()))
	}
	stopWindowCancel := context.AfterFunc(parent, cancel)
	go func() {
		defer cancel()
		defer stopWindowCancel()
		var info acp.AgentInfo
		err := dirErr
		if err == nil && guard != nil {
			err = guard()
		}
		if err == nil {
			var conn *acp.Conn
			conn, err = acp.Start(ctx, spec, clientInfo, aiTestClient{}, startOpts...)
			if err == nil {
				info = aiTestAgentInfo(conn)
				_ = conn.Close()
			}
		}
		if errors.Is(err, context.Canceled) && parent.Err() != nil {
			return
		}
		w.updateLive(func() {
			w.aiAgents.applyTestResult(agentID, gen, info, err)
		})
	}()
}

func aiTestAgentInfo(conn *acp.Conn) acp.AgentInfo {
	info := conn.Agent()
	if display := info.AgentInfo; display != nil {
		display.Name = conn.RedactDiagnostic(display.Name)
		display.Title = conn.RedactDiagnostic(display.Title)
		display.Version = conn.RedactDiagnostic(display.Version)
	}
	for i, method := range info.AuthMethods {
		label := strings.TrimSpace(method.Name)
		if label == "" {
			label = strings.TrimSpace(method.ID)
		}
		info.AuthMethods[i] = acp.AuthMethod{ID: method.ID, Name: conn.RedactDiagnostic(label)}
	}
	return info
}

func aiTestSuccessText(info acp.AgentInfo) string {
	var name, version string
	if info.AgentInfo != nil {
		name = strings.TrimSpace(info.AgentInfo.Title)
		if name == "" {
			name = strings.TrimSpace(info.AgentInfo.Name)
		}
		version = strings.TrimSpace(info.AgentInfo.Version)
	}
	label := name
	if version != "" {
		if label != "" {
			label += " " + version
		} else {
			label = version
		}
	}
	if label == "" {
		return locales.AiAgentTestSuccessNoInfo()
	}
	return locales.AiAgentTestSuccess(truncateRunes(label, aiSuccessMaxRunes))
}

func aiTestSuccessTooltip(info acp.AgentInfo) string {
	yesNo := func(ok bool) string {
		if ok {
			return locales.AiAgentSupported()
		}
		return locales.AiAgentNotSupported()
	}
	var methods []string
	for _, m := range info.AuthMethods {
		label := strings.TrimSpace(m.Name)
		if label == "" {
			label = strings.TrimSpace(m.ID)
		}
		if label != "" {
			methods = append(methods, label)
		}
	}
	authText := locales.AiAgentNone()
	if len(methods) > 0 {
		authText = strings.Join(methods, locales.ListSeparator())
	}
	lines := []string{
		locales.AiAgentTipProtocol(strconv.Itoa(info.ProtocolVersion)),
		locales.AiAgentTipLoadSession(yesNo(info.AgentCapabilities.LoadSession)),
		locales.AiAgentTipPromptImage(yesNo(info.AgentCapabilities.PromptCapabilities.Image)),
		locales.AiAgentTipPromptEmbedded(yesNo(info.AgentCapabilities.PromptCapabilities.EmbeddedContext)),
		locales.AiAgentTipAuthMethods(authText),
	}
	return strings.Join(lines, "\n")
}

func aiTestErrorTooltip(err error) string {
	if err == nil {
		return ""
	}
	raw := err.Error()
	errPart, stderrPart, hasStderr := strings.Cut(raw, "\nstderr: ")
	if errors.Is(err, context.DeadlineExceeded) {
		errPart = locales.AiAgentTestTimeout()
	}
	if hasStderr {
		return formatStderrTooltip(errPart, stderrPart, aiTestStderrLines)
	}
	return strings.TrimSpace(errPart)
}
