package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/aibrands"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const aiCommitProbeTimeout = 60 * time.Second

var aiCommitBackends = [...]string{
	settings.AICommitBackendACP,
	settings.AICommitBackendProvider,
}

var aiCommitProviderEfforts = [...]string{
	"",
	settings.AIEffortNone,
	settings.AIEffortLow,
	settings.AIEffortMedium,
	settings.AIEffortHigh,
	settings.AIEffortXHigh,
}

type aiCommitProbeKey struct {
	agentID   string
	launchKey string
	model     string
}

type aiCommitProbeEntry struct {
	options      []acp.ConfigOption
	probed       bool
	authRequired bool
	errText      string
	attempted    bool
}

type aiCommitProbeCache struct {
	entries map[aiCommitProbeKey]aiCommitProbeEntry
}

func cloneACPOptions(opts []acp.ConfigOption) []acp.ConfigOption {
	if len(opts) == 0 {
		return nil
	}
	out := make([]acp.ConfigOption, len(opts))
	for i, opt := range opts {
		opt.Options = slices.Clone(opt.Options)
		if len(opt.Groups) > 0 {
			groups := make([]acp.ConfigSelectGroup, len(opt.Groups))
			for j, g := range opt.Groups {
				g.Options = slices.Clone(g.Options)
				groups[j] = g
			}
			opt.Groups = groups
		}
		out[i] = opt
	}
	return out
}

func (c *aiCommitProbeCache) get(key aiCommitProbeKey) (aiCommitProbeEntry, bool) {
	if c == nil || c.entries == nil {
		return aiCommitProbeEntry{}, false
	}
	entry, ok := c.entries[key]
	return entry, ok
}

func (c *aiCommitProbeCache) set(key aiCommitProbeKey, entry aiCommitProbeEntry) {
	if c.entries == nil {
		c.entries = make(map[aiCommitProbeKey]aiCommitProbeEntry)
	}
	entry.attempted = true
	c.entries[key] = entry
}

func (c *aiCommitProbeCache) setSuccess(key aiCommitProbeKey, opts []acp.ConfigOption) {
	c.set(key, aiCommitProbeEntry{options: cloneACPOptions(opts), probed: true})
}

func (c *aiCommitProbeCache) setAuthRequired(key aiCommitProbeKey) {
	c.set(key, aiCommitProbeEntry{authRequired: true})
}

func (c *aiCommitProbeCache) setError(key aiCommitProbeKey, errText string) {
	c.set(key, aiCommitProbeEntry{errText: errText})
}

func (c *aiCommitProbeCache) clearKey(key aiCommitProbeKey) {
	if c != nil && c.entries != nil {
		delete(c.entries, key)
	}
}

func (c *aiCommitProbeCache) clearFailuresForAgent(agentID string) {
	if c == nil || c.entries == nil || agentID == "" {
		return
	}
	for k, e := range c.entries {
		if k.agentID == agentID && !e.probed {
			delete(c.entries, k)
		}
	}
}

func (c *aiCommitProbeCache) fallbackOptions(agentID, launchKey string) ([]acp.ConfigOption, bool) {
	if c == nil || c.entries == nil || agentID == "" {
		return nil, false
	}
	if def, ok := c.entries[aiCommitProbeKey{agentID: agentID, launchKey: launchKey}]; ok && def.probed {
		return def.options, true
	}
	for k, e := range c.entries {
		if k.agentID == agentID && k.launchKey == launchKey && e.probed {
			return e.options, true
		}
	}
	return nil, false
}

func (c *aiCommitProbeCache) pruneForAgents(list []agents.Agent) {
	if c == nil || len(c.entries) == 0 {
		return
	}
	byID := make(map[string]agents.Agent, len(list))
	for _, agent := range list {
		byID[agent.ID] = agent
	}
	for k := range c.entries {
		agent, ok := byID[k.agentID]
		if !ok || agent.Status != agents.Ready || aiLaunchKey(agent.Launch) != k.launchKey {
			delete(c.entries, k)
		}
	}
}

// resolveOptions returns the effective ACP option snapshot for key, reusing
// cached probe results or a matching connected AI panel session before
// requesting a lazy ProbeTextOptions call.
//
// When key.model == "" ("Default (follow agent)"), an AI panel session that
// exposes a model selector may have switched away from the agent's fresh-session
// default model, so panelOptions are only reused as modelFallback while a probe
// fetches the true default-model options.
func (c *aiCommitProbeCache) resolveOptions(
	key aiCommitProbeKey,
	panelAgentID, panelLaunchKey string,
	panelOptions []acp.ConfigOption,
) (exact, modelFallback []acp.ConfigOption, entry aiCommitProbeEntry, needProbe bool) {
	panelMatchesAgent := len(panelOptions) > 0 && panelAgentID == key.agentID && panelLaunchKey == key.launchKey
	if e, ok := c.get(key); ok {
		if e.probed {
			return e.options, e.options, e, false
		}
		if e.attempted {
			fb, _ := c.fallbackOptions(key.agentID, key.launchKey)
			if len(fb) == 0 && panelMatchesAgent {
				fb = panelOptions
			}
			return nil, fb, e, false
		}
	}
	if panelMatchesAgent {
		pm := buildAIOptionsModel(panelOptions)
		if key.model == "" {
			if pm.Model == nil {
				return panelOptions, panelOptions, aiCommitProbeEntry{probed: true, attempted: true}, false
			}
			return nil, panelOptions, aiCommitProbeEntry{}, true
		}
		if pm.Model != nil && aiOptionCurrentValue(*pm.Model) == key.model {
			return panelOptions, panelOptions, aiCommitProbeEntry{probed: true, attempted: true}, false
		}
		return nil, panelOptions, aiCommitProbeEntry{}, true
	}
	fb, _ := c.fallbackOptions(key.agentID, key.launchKey)
	return nil, fb, aiCommitProbeEntry{}, true
}

// aiCommitPendingWrite holds the latest desired AICommitMessage for one queued
// settingsWriteOp so rapid edits coalesce inside the queue without bypassing
// enqueueSettingsWriteOp ordering.
type aiCommitPendingWrite struct {
	mu      sync.Mutex
	started bool
	cfg     settings.AICommitMessage
}

type aiCommitProviderModelsEntry struct {
	configKey string
	models    []string
}

type aiCommitSettingsState struct {
	initialized  bool
	synced       settings.AICommitMessage
	draft        settings.AICommitMessage
	backendIndex int

	// Queue-backed async save state for settings.SaveAICommitMessage.
	pendingOps  int
	pendingCfg  *settings.AICommitMessage
	queuedWrite *aiCommitPendingWrite

	// ACP option lazy probing state & cache.
	probeCache   aiCommitProbeCache
	probeGen     uint64
	probeRunning bool
	probeKey     aiCommitProbeKey
	probeCancel  context.CancelFunc
	probeFn      func(ctx context.Context, agent agents.Agent, model string) ([]acp.ConfigOption, error)

	// Custom API model input/refresh state.
	providerModelHandle     ui.Handle
	providerModelErr        string
	providerModelSearch     string
	providerModelsGen       uint64
	providerModelsFetching  bool
	providerModelsProvider  string
	providerModelsConfigKey string
	providerModelsCancel    context.CancelFunc
	providerModelsFetched   bool
	providerModelsCount     int
	providerModelsErr       string
	providerModelsDetail    string
	providerModelsCache     map[string]aiCommitProviderModelsEntry
	listModelsFn            func(ctx context.Context, prov settings.AIProvider, apiKey string) ([]string, error)
}

type aiCommitAgentOption struct {
	id          string
	label       string
	unavailable bool
}

type aiCommitProviderOption struct {
	id      string
	name    string
	format  string
	brand   *aibrands.Icon
	deleted bool
}

func aiCommitNormalize(cfg settings.AICommitMessage) settings.AICommitMessage {
	cfg.Backend = cfg.EffectiveBackend()
	return cfg
}

func aiCommitBackendIndex(backend string) int {
	if backend == settings.AICommitBackendProvider {
		return 1
	}
	return 0
}

func aiCommitSwitchBackend(cur settings.AICommitMessage, backend string) settings.AICommitMessage {
	cur = aiCommitNormalize(cur)
	if backend != settings.AICommitBackendProvider {
		backend = settings.AICommitBackendACP
	}
	if cur.Backend == backend {
		return cur
	}
	cur.Backend = backend
	cur.Model = ""
	cur.ThoughtLevel = ""
	return cur
}

func aiCommitSelectAgent(cur settings.AICommitMessage, agentID string) settings.AICommitMessage {
	cur = aiCommitNormalize(cur)
	cur.Backend = settings.AICommitBackendACP
	if cur.Agent != agentID {
		cur.Agent = agentID
		cur.Model = ""
		cur.ThoughtLevel = ""
	}
	return cur
}

func aiCommitThoughtLevelSupported(opts []acp.ConfigOption, level string) bool {
	if level == "" {
		return true
	}
	opt, ok := acp.FindOption(opts, "thought_level")
	if !ok || opt.Type != "select" {
		return false
	}
	return slices.ContainsFunc(opt.Values(), func(v acp.ConfigSelectOption) bool {
		return v.Value == level
	})
}

// aiCommitSelectACPModel updates the selected ACP model and resets ThoughtLevel
// to default whenever the old value is not confirmed present in the new model's
// probed options (including when the new model has not been probed yet).
func aiCommitSelectACPModel(cur settings.AICommitMessage, newModel string, probedNewModelOptions []acp.ConfigOption) settings.AICommitMessage {
	cur = aiCommitNormalize(cur)
	cur.Backend = settings.AICommitBackendACP
	if cur.Model == newModel {
		return cur
	}
	cur.Model = newModel
	if cur.ThoughtLevel != "" && !aiCommitThoughtLevelSupported(probedNewModelOptions, cur.ThoughtLevel) {
		cur.ThoughtLevel = ""
	}
	return cur
}

func aiCommitSelectProvider(cur settings.AICommitMessage, providerID string) settings.AICommitMessage {
	cur = aiCommitNormalize(cur)
	cur.Backend = settings.AICommitBackendProvider
	if cur.Provider != providerID {
		cur.Provider = providerID
		cur.Model = ""
		cur.ThoughtLevel = ""
	}
	return cur
}

func validateAICommitProviderModel(raw string) (trimmed, errText string) {
	trimmed = strings.TrimSpace(raw)
	if strings.ContainsFunc(trimmed, unicode.IsControl) {
		return "", locales.AiProviderModelInvalid()
	}
	return trimmed, ""
}

func aiCommitAgentUnavailableStatus(agent *agents.Agent, detecting, loaded bool) string {
	if agent == nil {
		if !loaded && detecting {
			return locales.AiAgentDetecting()
		}
		return locales.AiCommitAgentUnknown()
	}
	if !loaded && detecting && agent.Status != agents.Disabled {
		return locales.AiAgentDetecting()
	}
	switch agent.Status {
	case agents.Disabled:
		return locales.AiAgentDisabled()
	case agents.MissingCLI:
		cli := agent.ID
		if agent.Preset != nil && agent.Preset.CLI != "" {
			cli = agent.Preset.CLI
		}
		return locales.AiAgentMissingCLI(cli)
	case agents.MissingAdapter:
		return locales.AiAgentMissingAdapter()
	case agents.NeedsNode:
		return locales.AiAgentNeedsNode()
	case agents.Invalid:
		return locales.AiAgentInvalid()
	default:
		return locales.AiCommitAgentUnknown()
	}
}

func aiCommitAgentOptions(list []agents.Agent, configured string, detecting, loaded bool) []aiCommitAgentOption {
	options := []aiCommitAgentOption{{id: "", label: locales.AiCommitAgentAuto()}}
	var configuredAgent *agents.Agent
	for i := range list {
		agent := &list[i]
		if agent.ID == configured {
			configuredAgent = agent
		}
		if agent.Status == agents.Ready {
			options = append(options, aiCommitAgentOption{id: agent.ID, label: agent.Name})
		}
	}
	if configured != "" && (configuredAgent == nil || configuredAgent.Status != agents.Ready) {
		name := configured
		if configuredAgent != nil && configuredAgent.Name != "" {
			name = configuredAgent.Name
		}
		status := aiCommitAgentUnavailableStatus(configuredAgent, detecting, loaded)
		options = append(options, aiCommitAgentOption{
			id:          configured,
			label:       locales.AiCommitAgentWithStatus(name, status),
			unavailable: true,
		})
	}
	return options
}

func aiCommitProviderOptions(providers map[string]settings.AIProvider, configured string) []aiCommitProviderOption {
	sorted := sortedAIProviders(providers)
	options := make([]aiCommitProviderOption, 0, len(sorted)+1)
	found := false
	for _, entry := range sorted {
		if entry.id == configured {
			found = true
		}
		options = append(options, aiCommitProviderOption{
			id:     entry.id,
			name:   aiProviderDisplayName(entry.id, entry.provider),
			format: aiProviderFormatLabel(entry.provider.Format),
			brand:  aiProviderBrand(entry.provider),
		})
	}
	if configured != "" && !found {
		options = append(options, aiCommitProviderOption{
			id:      configured,
			name:    locales.AiCommitProviderDeleted(configured),
			deleted: true,
		})
	}
	return options
}

func aiCommitProviderEffortLabel(level string) string {
	switch level {
	case settings.AIEffortNone:
		return locales.AiCommitEffortNone()
	case settings.AIEffortLow:
		return locales.AiCommitEffortLow()
	case settings.AIEffortMedium:
		return locales.AiCommitEffortMedium()
	case settings.AIEffortHigh:
		return locales.AiCommitEffortHigh()
	case settings.AIEffortXHigh:
		return locales.AiCommitEffortXHigh()
	default:
		return locales.AiCommitEffortDefault()
	}
}

func aiCommitProviderModelsKey(prov settings.AIProvider) string {
	var b strings.Builder
	b.WriteString(aiProviderConfigKey(prov))
	for _, m := range prov.Models {
		b.WriteByte(0)
		b.WriteString(m)
	}
	return b.String()
}

func (w *Workbench) aiCommitSettingsMatch(matches func(...string) bool) bool {
	if matches(
		"commit", "commit message", "acp", "provider", "api", "model", "thought", "reasoning", "effort", "prompt",
		"提交信息", "提交訊息", "提供商", "供應商", "代理", "模型", "思考强度", "思考強度", "自定义", "自訂",
		locales.AiCommitBackend(), locales.AiCommitBackendACP(), locales.AiCommitBackendProvider(),
		locales.AiCommitAgent(), locales.AiCommitProvider(), locales.AiOptionModel(), locales.AiOptionThoughtLevel(),
	) {
		return true
	}
	cfg := w.effectiveAICommitMessage()
	if matches(cfg.Backend, cfg.Agent, cfg.Provider, cfg.Model, cfg.ThoughtLevel) {
		return true
	}
	if prov, ok := w.set.AIProviders[cfg.Provider]; ok && matches(prov.Name, prov.Model) {
		return true
	}
	return false
}

func (w *Workbench) effectiveAICommitMessage() settings.AICommitMessage {
	if w.page.aiCommit.pendingCfg != nil {
		return aiCommitNormalize(*w.page.aiCommit.pendingCfg)
	}
	return aiCommitNormalize(w.set.AICommitMessage)
}

func (s *aiCommitSettingsState) syncFromEffective(eff settings.AICommitMessage) {
	eff = aiCommitNormalize(eff)
	if !s.initialized || eff != s.synced {
		s.draft = eff
		s.synced = eff
		s.backendIndex = aiCommitBackendIndex(eff.Backend)
		s.providerModelErr = ""
		s.initialized = true
	}
}

func (w *Workbench) saveAICommitMessage(next settings.AICommitMessage) {
	st := &w.page.aiCommit
	next = aiCommitNormalize(next)
	if _, err := next.Validate(); err != nil {
		w.toast(locales.SettingsSaveFailed())
		return
	}
	if next == w.effectiveAICommitMessage() {
		return
	}
	preserveModelText := next.Backend == settings.AICommitBackendProvider &&
		st.draft.Backend == next.Backend &&
		st.draft.Provider == next.Provider &&
		strings.TrimSpace(st.draft.Model) == next.Model
	keptModel := st.draft.Model
	st.synced = next
	st.draft = next
	if preserveModelText {
		st.draft.Model = keptModel
	}
	st.backendIndex = aiCommitBackendIndex(next.Backend)

	if w.opts.UserData == "" {
		w.set.AICommitMessage = next
		w.applied.AICommitMessage = next
		st.pendingCfg = nil
		st.pendingOps = 0
		st.queuedWrite = nil
		return
	}

	cp := next
	st.pendingCfg = &cp
	if st.queuedWrite != nil {
		st.queuedWrite.mu.Lock()
		coalesced := !st.queuedWrite.started
		if coalesced {
			st.queuedWrite.cfg = next
		}
		st.queuedWrite.mu.Unlock()
		if coalesced {
			return
		}
		st.queuedWrite = nil
	}

	slot := &aiCommitPendingWrite{cfg: next}
	st.queuedWrite = slot
	st.pendingOps++
	var written settings.AICommitMessage
	w.enqueueSettingsWriteOp(settingsWriteOp{
		run: func(path string) error {
			slot.mu.Lock()
			slot.started = true
			toWrite := slot.cfg
			slot.mu.Unlock()
			written = toWrite
			return settings.SaveAICommitMessage(path, toWrite)
		},
		done: func(err error) {
			if st.queuedWrite == slot {
				st.queuedWrite = nil
			}
			if st.pendingOps > 0 {
				st.pendingOps--
			}
			if err == nil {
				w.set.AICommitMessage = written
				w.applied.AICommitMessage = written
			} else {
				w.toast(locales.SettingsSaveFailed())
			}
			if st.pendingOps == 0 {
				st.pendingCfg = nil
			}
		},
	})
}

func (w *Workbench) settingsTabVisible() bool {
	if w.bottomOpen && w.bottomMax {
		return false
	}
	if t := w.activeTabIn(0); t != nil && t.kind == kindSettings {
		return true
	}
	if w.splitOpen {
		if t := w.activeTabIn(1); t != nil && t.kind == kindSettings {
			return true
		}
	}
	return false
}

func (w *Workbench) syncAICommitSettingsVisibility() {
	st := &w.page.aiCommit
	if !w.settingsTabVisible() && (st.probeRunning || st.providerModelsFetching) {
		w.cancelAICommitWork()
	}
}

func (w *Workbench) cancelAICommitProbe() {
	st := &w.page.aiCommit
	st.probeGen++
	st.probeRunning = false
	if st.probeCancel != nil {
		st.probeCancel()
		st.probeCancel = nil
	}
}

func (w *Workbench) cancelAICommitProviderModels() {
	st := &w.page.aiCommit
	st.providerModelsGen++
	st.providerModelsFetching = false
	st.providerModelsProvider = ""
	st.providerModelsConfigKey = ""
	if st.providerModelsCancel != nil {
		st.providerModelsCancel()
		st.providerModelsCancel = nil
	}
}

func (w *Workbench) clearAICommitProviderModelsStatus() {
	w.cancelAICommitProviderModels()
	st := &w.page.aiCommit
	st.providerModelsFetched = false
	st.providerModelsCount = 0
	st.providerModelsErr = ""
	st.providerModelsDetail = ""
}

func (w *Workbench) cancelAICommitWork() {
	w.cancelAICommitProbe()
	w.cancelAICommitProviderModels()
}

func (w *Workbench) jumpToGitCommitPrompt() {
	w.cancelAICommitWork()
	w.page.filter = ""
	w.page.cat = catGit
	w.page.revealKey = "git.commitMessagePrompt"
	w.page.gitCommitPrompt.wantFocus = true
}

func (w *Workbench) jumpToAICommitSettings() {
	w.page.filter = ""
	w.page.cat = catAI
	w.page.revealKey = "ai.commitMessage"
	w.page.gitCommitPrompt.wantFocus = false
}

func (w *Workbench) aiCommitHeaderActions(c *ui.Context, p *theme.Palette) {
	settingsJumpLink(c.Key("ai-commit-goto-prompt"), p, locales.AiCommitEditPrompt()).
		OnClick(w.jumpToGitCommitPrompt)
}

func settingsJumpLink(c *ui.Context, p *theme.Palette, label string) ui.Element {
	b := ui.ButtonBase(c).Height(theme.ButtonSmallHeight).Padding(0, theme.Space6).Gap(theme.Space4).
		Radius(theme.RadiusS).AlignItems(ui.Center).Background(ui.Transparent).
		Role(ui.RoleLink).Label(label).Cursor(ui.CursorPointer)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(theme.FontSmall).FontWeight(theme.WeightMedium).TextColor(p.AccentText).SingleLine()
		ui.Icon(c, icons.ArrowRight).FontSize(theme.PathIconSize).TextColor(p.AccentText).Shrink(0)
	})
	return b
}

func (w *Workbench) aiCommitPanelOptions() (agentID, launchKey string, opts []acp.ConfigOption) {
	chat := w.ai.chat
	if chat == nil || chat.transcript == nil || len(chat.transcript.Options) == 0 {
		return "", "", nil
	}
	if chat.status != aiChatReady && chat.status != aiChatRunning {
		return "", "", nil
	}
	return chat.agent.ID, aiLaunchKey(chat.agent.Launch), chat.transcript.Options
}

func (w *Workbench) startAICommitProbe(agent agents.Agent, model string, force bool) {
	st := &w.page.aiCommit
	if w.shutDown || agent.Status != agents.Ready || agent.ID == "" || agent.Launch.Command == "" {
		return
	}
	if st.probeFn == nil && (w.opts.UserData == "" || w.isRemote()) {
		return
	}
	key := aiCommitProbeKey{agentID: agent.ID, launchKey: aiLaunchKey(agent.Launch), model: model}
	if !force && st.probeRunning && st.probeKey == key {
		return
	}
	if force {
		st.probeCache.clearKey(key)
	}
	w.cancelAICommitProbe()

	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, aiCommitProbeTimeout)
	st.probeGen++
	gen := st.probeGen
	st.probeRunning = true
	st.probeKey = key
	st.probeCancel = cancel

	agentCopy := agent
	agentCopy.Launch.Args = slices.Clone(agent.Launch.Args)
	agentCopy.Launch.Env = slices.Clone(agent.Launch.Env)
	probeFn := st.probeFn
	if probeFn == nil {
		probeFn = w.aiService().ProbeTextOptions
	}

	go func() {
		defer cancel()
		opts, err := probeFn(ctx, agentCopy, model)
		fallbackDefault := false
		if err != nil && model != "" && errors.Is(err, agents.ErrOptionUnavailable) {
			opts, err = probeFn(ctx, agentCopy, "")
			fallbackDefault = err == nil
		}
		if errors.Is(err, context.Canceled) && (parent.Err() != nil || ctx.Err() != nil) {
			w.updateLive(func() {
				if st.probeGen == gen {
					st.probeRunning = false
					st.probeCancel = nil
				}
			})
			return
		}
		var authErr *agents.AuthRequiredError
		isAuth := errors.As(err, &authErr) || acp.IsAuthRequired(err)
		errText := ""
		if err != nil && !isAuth {
			errText = sanitizeAICommitProbeError(err)
		}
		w.updateLive(func() {
			if st.probeGen != gen {
				return
			}
			st.probeRunning = false
			st.probeCancel = nil
			switch {
			case err == nil:
				st.probeCache.setSuccess(key, opts)
				if fallbackDefault {
					defKey := aiCommitProbeKey{agentID: key.agentID, launchKey: key.launchKey}
					if _, exists := st.probeCache.get(defKey); !exists {
						st.probeCache.setSuccess(defKey, opts)
					}
				}
			case isAuth:
				st.probeCache.setAuthRequired(key)
			default:
				st.probeCache.setError(key, errText)
			}
		})
	}()
}

func sanitizeAICommitProbeError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return locales.AiAgentTestTimeout()
	}
	raw := aiTestErrorTooltip(err)
	if line, _, ok := strings.Cut(raw, "\n"); ok {
		raw = line
	}
	return scrubProviderText(raw, "")
}

func (w *Workbench) aiCommitProviderModels(providerID string, prov settings.AIProvider) []string {
	if cached, ok := w.page.aiCommit.providerModelsCache[providerID]; ok && cached.configKey == aiCommitProviderModelsKey(prov) {
		return cached.models
	}
	return prov.Models
}

func (w *Workbench) reconcileAICommitProviderModelsState(cfg settings.AICommitMessage) {
	st := &w.page.aiCommit
	for id, cached := range st.providerModelsCache {
		p, ok := w.set.AIProviders[id]
		if !ok || cached.configKey != aiCommitProviderModelsKey(p) {
			delete(st.providerModelsCache, id)
		}
	}
	if !st.providerModelsFetching && !st.providerModelsFetched && st.providerModelsErr == "" {
		return
	}
	prov, ok := w.set.AIProviders[cfg.Provider]
	if cfg.Provider == "" || !ok ||
		st.providerModelsProvider != cfg.Provider ||
		st.providerModelsConfigKey != aiCommitProviderModelsKey(prov) {
		w.clearAICommitProviderModelsStatus()
	}
}

func (w *Workbench) startAICommitFetchProviderModels(providerID string, prov settings.AIProvider) {
	st := &w.page.aiCommit
	if w.shutDown || st.providerModelsFetching || providerID == "" {
		return
	}
	if _, err := prov.Validate(providerID); err != nil {
		return
	}
	w.clearAICommitProviderModelsStatus()

	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, aiProviderModelsTimeout)
	st.providerModelsGen++
	gen := st.providerModelsGen
	copied := prov.Clone()
	cfgKey := aiCommitProviderModelsKey(copied)
	st.providerModelsFetching = true
	st.providerModelsProvider = providerID
	st.providerModelsConfigKey = cfgKey
	st.providerModelsCancel = cancel

	proxy := w.opts.Proxy
	keyStore := &w.aiKeyStore
	userData := w.opts.UserData
	secrets := w.opts.AISecrets
	listFn := st.listModelsFn

	go func() {
		defer cancel()
		models, short, detail, canceled, err := fetchAIProviderModels(
			ctx, copied, providerID, copied.CredentialRef, "", copied.CredentialRef != "",
			keyStore, userData, secrets, proxy, listFn,
		)
		if canceled {
			return
		}
		w.updateLive(func() {
			if st.providerModelsGen != gen {
				return
			}
			st.providerModelsFetching = false
			st.providerModelsCancel = nil
			curProv, exists := w.set.AIProviders[providerID]
			if !exists || aiCommitProviderModelsKey(curProv) != cfgKey || w.effectiveAICommitMessage().Provider != providerID {
				w.clearAICommitProviderModelsStatus()
				return
			}
			if err != nil {
				st.providerModelsFetched = false
				st.providerModelsErr = short
				st.providerModelsDetail = detail
				return
			}
			if st.providerModelsCache == nil {
				st.providerModelsCache = make(map[string]aiCommitProviderModelsEntry)
			}
			st.providerModelsCache[providerID] = aiCommitProviderModelsEntry{
				configKey: cfgKey,
				models:    models,
			}
			st.providerModelsFetched = true
			st.providerModelsCount = len(models)
			st.providerModelsErr = ""
			st.providerModelsDetail = ""
		})
	}()
}

func (w *Workbench) commitAICommitProviderModel(raw string, fromPick bool) {
	st := &w.page.aiCommit
	trimmed, errText := validateAICommitProviderModel(raw)
	if fromPick {
		if errText == "" {
			st.draft.Model = trimmed
		} else {
			st.draft.Model = raw
		}
	}
	st.providerModelErr = errText
	if errText != "" {
		return
	}
	curCfg := w.effectiveAICommitMessage()
	next := curCfg
	next.Backend = settings.AICommitBackendProvider
	next.Model = trimmed
	if next != curCfg {
		w.saveAICommitMessage(next)
	}
}

func (w *Workbench) aiCommitControl(c *ui.Context, p *theme.Palette) {
	st := &w.page.aiCommit
	eff := w.effectiveAICommitMessage()
	st.syncFromEffective(eff)

	if w.aiAgents.loaded {
		st.probeCache.pruneForAgents(w.aiAgents.agents)
	}

	ui.Column(c).AlignItems(ui.Stretch).Background(p.InsetFill()).Border(theme.Hairline, p.Line).
		Radius(theme.RadiusM).Children(func() {
		w.aiCommitBackendRow(c.Key("row-backend"), p)
		if eff.Backend == settings.AICommitBackendProvider {
			if st.probeRunning {
				w.cancelAICommitProbe()
			}
			w.aiCommitProviderRows(c, p, eff)
		} else {
			if st.providerModelsFetching || st.providerModelsFetched || st.providerModelsErr != "" {
				w.clearAICommitProviderModelsStatus()
			}
			w.aiCommitACPRows(c, p, eff)
		}
	})
}

func aiCommitCardRow(c *ui.Context, p *theme.Palette, label, hint string, control func(), below ...func()) {
	ui.Column(c).Padding(theme.Space10, theme.Space12).Gap(theme.Space6).AlignItems(ui.Stretch).Children(func() {
		ui.Row(c).Wrap().GapX(theme.Space16).GapY(theme.Space8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Basis(theme.SettingLabelMin).MinWidth(0).Gap(theme.Space2).Children(func() {
				ui.Text(c, label).FontSize(theme.FontUI).FontWeight(theme.WeightMedium).TextColor(p.Text)
				if hint != "" {
					ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(p.Text3)
				}
			})
			control()
		})
		for _, fn := range below {
			if fn != nil {
				fn()
			}
		}
	})
}

func aiCommitDivider(c *ui.Context, p *theme.Palette) {
	ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
}

func styleAICommitSelectTrigger(sel ui.SelectParts[string], p *theme.Palette, width float32, label string, disabled bool) {
	tr := sel.Trigger.Height(theme.ButtonHeight).Padding(0, theme.Space10).Gap(theme.Space6).
		Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).Label(label)
	if width > 0 {
		tr.Width(width)
	} else {
		tr.Grow(1).MinWidth(0)
	}
	setButtonDisabled(tr, disabled)
	if disabled {
		sel.SetOpen(false)
	} else if tr.Hovered() {
		tr.Background(p.Hover.Over(p.Elev))
	}
}

func styleAICommitSelectPopup(panel ui.Element, p *theme.Palette) {
	theme.ShadowPopover.On(panel, p).MinWidth(theme.AICommitControlWidth).MaxWidth(theme.MenuMaxWidth).
		Margin(theme.Space4, 0, 0, 0).Padding(theme.Space4).Radius(theme.RadiusL).
		Background(p.Elev).Border(theme.Hairline, p.Line)
}

func styleAICommitSelectItem(item ui.Element, p *theme.Palette, selected, disabled bool) ui.Color {
	item.Height(theme.OmniRowHeight).Padding(0, theme.Space10).Gap(theme.Space6).Radius(theme.RadiusS)
	if disabled {
		item.Disabled(true).Cursor(ui.CursorDefault)
		if selected {
			item.Background(p.Select)
		}
		return p.Text3
	}
	item.Cursor(ui.CursorPointer)
	switch {
	case selected && item.Highlighted():
		item.Background(p.Hover.Over(p.Select))
		return p.AccentText
	case selected:
		item.Background(p.Select)
		return p.AccentText
	case item.Highlighted():
		item.Background(p.Hover)
	}
	return p.Text
}

func (w *Workbench) aiCommitBackendRow(c *ui.Context, p *theme.Palette) {
	st := &w.page.aiCommit
	aiCommitCardRow(c, p, locales.AiCommitBackend(), "", func() {
		items := []Pill{{Text: locales.AiCommitBackendACP()}, {Text: locales.AiCommitBackendProvider()}}
		Pills(c.Key("ai-commit-backend"), locales.AiCommitBackend(), &st.backendIndex, items).
			Wrap().Shrink(1).MinWidth(0).OnChange(func() {
			idx := st.backendIndex
			if idx < 0 || idx >= len(aiCommitBackends) {
				idx = 0
			}
			cur := w.effectiveAICommitMessage()
			next := aiCommitSwitchBackend(cur, aiCommitBackends[idx])
			if next != cur {
				w.cancelAICommitWork()
				w.clearAICommitProviderModelsStatus()
				st.providerModelErr = ""
				w.saveAICommitMessage(next)
			}
		})
	})
}

func (w *Workbench) aiCommitACPRows(c *ui.Context, p *theme.Palette, cfg settings.AICommitMessage) {
	st := &w.page.aiCommit
	list := w.aiAgentsList()
	agentOptions := aiCommitAgentOptions(list, cfg.Agent, w.aiAgents.detecting, w.aiAgents.loaded)

	aiCommitDivider(c, p)
	aiCommitCardRow(c.Key("row-acp-agent"), p, locales.AiCommitAgent(), "", func() {
		w.aiCommitACPAgentSelect(c.Key("ai-commit-agent"), p, agentOptions)
	})

	if cfg.Agent == "" {
		if st.probeRunning {
			w.cancelAICommitProbe()
		}
		aiCommitDivider(c, p)
		aiCommitCardRow(c.Key("row-acp-model-auto"), p, locales.AiOptionModel(), "", func() {
			ui.Text(c.Key("ai-commit-model-auto-note"), locales.AiCommitModelFollowAgentAuto()).
				FontSize(theme.FontSmall).TextColor(p.Text3).Shrink(1).MinWidth(0)
		})
		return
	}

	agent, found := aiFindAgent(list, cfg.Agent)
	agentReady := w.aiAgents.loaded && found && agent.Status == agents.Ready
	canProbe := agentReady && (st.probeFn != nil || (!w.isRemote() && w.opts.UserData != ""))

	var (
		exactOpts, modelFallback []acp.ConfigOption
		probeEntry               aiCommitProbeEntry
		probing                  bool
		key                      aiCommitProbeKey
		panelID, panelLaunch     string
		panelOpts                []acp.ConfigOption
	)
	if agentReady {
		key = aiCommitProbeKey{agentID: agent.ID, launchKey: aiLaunchKey(agent.Launch), model: cfg.Model}
		if st.probeRunning && st.probeKey != key {
			w.cancelAICommitProbe()
		}
		panelID, panelLaunch, panelOpts = w.aiCommitPanelOptions()
		var needProbe bool
		exactOpts, modelFallback, probeEntry, needProbe = st.probeCache.resolveOptions(key, panelID, panelLaunch, panelOpts)
		if needProbe && canProbe && w.set.AIEnabled && !st.probeRunning && (st.probeFn != nil || w.win != nil || w.updateFn != nil) {
			w.startAICommitProbe(agent, cfg.Model, false)
		}
		probing = st.probeRunning && st.probeKey == key
	} else if st.probeRunning {
		w.cancelAICommitProbe()
	}

	modelSource := exactOpts
	if len(modelSource) == 0 {
		modelSource = modelFallback
	}
	modelView := buildAIOptionsModel(modelSource)
	exactView := buildAIOptionsModel(exactOpts)

	modelIcon := func(ic *ui.Context, pal *theme.Palette, val, name string) {
		if brand := aiModelBrand(cfg.Agent, val, name); brand != nil {
			aiBrandImage(ic, pal, brand, theme.SwitcherIcon)
		} else {
			ui.Icon(ic, icons.Model).FontSize(theme.SwitcherIcon).TextColor(pal.Text3).Shrink(0)
		}
	}
	onModelChange := func(newModel string) {
		curCfg := w.effectiveAICommitMessage()
		var probedForNew []acp.ConfigOption
		if agentReady {
			newKey := aiCommitProbeKey{agentID: agent.ID, launchKey: aiLaunchKey(agent.Launch), model: newModel}
			probedForNew, _, _, _ = st.probeCache.resolveOptions(newKey, panelID, panelLaunch, panelOpts)
		}
		next := aiCommitSelectACPModel(curCfg, newModel, probedForNew)
		if next != curCfg {
			w.saveAICommitMessage(next)
		}
	}
	onThoughtChange := func(newThought string) {
		curCfg := w.effectiveAICommitMessage()
		next := curCfg
		next.Backend = settings.AICommitBackendACP
		next.ThoughtLevel = newThought
		if next != curCfg {
			w.saveAICommitMessage(next)
		}
	}

	// Row 3: ACP Model
	aiCommitDivider(c, p)
	aiCommitCardRow(c.Key("row-acp-model"), p, locales.AiOptionModel(), "", func() {
		ui.Row(c).Width(theme.AICommitControlWidth).Shrink(0).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
			if agentReady && modelView.Model == nil && probeEntry.probed && cfg.Model == "" {
				ui.Text(c.Key("ai-commit-acp-model-unsupported"), locales.AiCommitModelUnsupported()).
					FontSize(theme.FontSmall).TextColor(p.Text3).Grow(1).MinWidth(0)
			} else {
				spec := aiCommitACPOptionSelectSpec{
					label: locales.AiOptionModel(), value: &st.draft.Model, icon: modelIcon,
					probed:   agentReady && probeEntry.probed,
					disabled: !agentReady || (modelView.Model == nil && !probeEntry.probed && cfg.Model == ""),
				}
				if agentReady {
					spec.opt = modelView.Model
					spec.onChange = onModelChange
				}
				w.aiCommitACPOptionSelect(c.Key("ai-commit-acp-model"), p, spec)
			}
			IconButton{
				Icon:     icons.Refresh,
				Label:    locales.AiCommitProbeOptions(),
				Tooltip:  w.aiCommitProbeTooltip(agentReady, probing),
				Disabled: probing || !canProbe,
			}.Build(c.Key("ai-commit-acp-probe")).OnClick(func() {
				w.startAICommitProbe(agent, cfg.Model, true)
			})
		})
	}, func() {
		w.aiCommitACPProbeStatusLine(c, p, agent, cfg.Model, agentReady, canProbe, probing, len(modelFallback) > 0, probeEntry)
	})

	// Row 4: ACP Thought Level
	aiCommitDivider(c, p)
	aiCommitCardRow(c.Key("row-acp-thought"), p, locales.AiOptionThoughtLevel(), "", func() {
		thoughtSpec := aiCommitACPOptionSelectSpec{
			label: locales.AiOptionThoughtLevel(), width: theme.AICommitControlWidth,
			value: &st.draft.ThoughtLevel, probed: agentReady && probeEntry.probed, onChange: onThoughtChange,
		}
		switch {
		case !agentReady && cfg.ThoughtLevel == "":
			note := locales.AiCommitProbeUnavailable()
			if !w.aiAgents.loaded && w.aiAgents.detecting {
				note = locales.AiAgentDetecting()
			}
			ui.Text(c, note).FontSize(theme.FontSmall).TextColor(p.Text3).Shrink(1).MinWidth(0)
		case agentReady && probing && exactView.ThoughtLevel == nil:
			if len(modelFallback) > 0 {
				ui.Row(c.Key("ai-commit-acp-thought-loading")).AlignItems(ui.Center).Gap(theme.Space6).Shrink(0).Children(func() {
					ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.AccentText).Shrink(0)
					ui.Text(c, locales.AiCommitProbingThoughtLevel()).FontSize(theme.FontSmall).TextColor(p.AccentText).SingleLine()
				})
			} else {
				ui.Text(c.Key("ai-commit-acp-thought-loading"), locales.AiCommitProbingModels()).
					FontSize(theme.FontSmall).TextColor(p.Text3).Shrink(1).MinWidth(0)
			}
		case agentReady && exactView.ThoughtLevel == nil && probeEntry.probed && cfg.ThoughtLevel == "":
			ui.Text(c.Key("ai-commit-acp-thought-unsupported"), locales.AiCommitThoughtUnsupported()).
				FontSize(theme.FontSmall).TextColor(p.Text3).Shrink(1).MinWidth(0)
		case agentReady && exactView.ThoughtLevel == nil && !probeEntry.probed && cfg.ThoughtLevel == "" && !w.set.AIEnabled:
			ui.Text(c, locales.AiCommitProbeAIDisabled()).FontSize(theme.FontSmall).TextColor(p.Text3).Shrink(1).MinWidth(0)
		default:
			thoughtSpec.opt = exactView.ThoughtLevel
			thoughtSpec.disabled = !agentReady || (exactView.ThoughtLevel == nil && cfg.ThoughtLevel == "")
			if agentReady && exactView.ThoughtLevel == nil && probeEntry.probed && cfg.ThoughtLevel != "" {
				ui.Column(c).AlignItems(ui.End).Gap(theme.Space4).Children(func() {
					w.aiCommitACPOptionSelect(c.Key("ai-commit-acp-thought"), p, thoughtSpec)
					ui.Text(c, locales.AiCommitThoughtUnsupported()).FontSize(theme.FontSmall).TextColor(p.Text3)
				})
			} else {
				w.aiCommitACPOptionSelect(c.Key("ai-commit-acp-thought"), p, thoughtSpec)
			}
		}
	})
}

func (w *Workbench) aiCommitProbeTooltip(agentReady, probing bool) string {
	switch {
	case probing:
		return locales.AiCommitProbingModels()
	case !agentReady:
		if !w.aiAgents.loaded && w.aiAgents.detecting {
			return locales.AiAgentDetecting()
		}
		return locales.AiCommitProbeUnavailable()
	case w.page.aiCommit.probeFn == nil && w.isRemote():
		return locales.AiCommitProbeUnavailable()
	case w.page.aiCommit.probeFn == nil && w.opts.UserData == "":
		return locales.AiProviderErrUserDataUnavailable()
	default:
		return locales.AiCommitProbeOptions()
	}
}

func (w *Workbench) aiCommitACPProbeStatusLine(
	c *ui.Context,
	p *theme.Palette,
	agent agents.Agent,
	model string,
	agentReady, canProbe, probing, hasModelList bool,
	entry aiCommitProbeEntry,
) {
	switch {
	case probing:
		if hasModelList {
			return
		}
		ui.Row(c.Key("ai-commit-probe-status")).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
			ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.AccentText).Shrink(0)
			ui.Text(c, locales.AiCommitProbingModels()).FontSize(theme.FontSmall).TextColor(p.AccentText).SingleLine().MinWidth(0).Shrink(1)
		})
	case agentReady && entry.authRequired:
		ui.Row(c.Key("ai-commit-probe-status")).AlignItems(ui.Center).Gap(theme.Space8).MinWidth(0).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(theme.Space5).Grow(1).MinWidth(0).Children(func() {
				ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
				ui.Text(c, locales.AiCommitProbeAuthRequired()).FontSize(theme.FontSmall).TextColor(p.Warning).
					MinWidth(0).Shrink(1).Role(ui.RoleStatus)
			})
			if canProbe {
				textButton(c.Key("ai-commit-probe-retry"), p, locales.ActionRetry(), buttonSmall).Shrink(0).
					OnClick(func() { w.startAICommitProbe(agent, model, true) })
			}
		})
	case agentReady && entry.errText != "":
		full := locales.AiCommitProbeFailed(entry.errText)
		ui.Row(c.Key("ai-commit-probe-status")).AlignItems(ui.Center).Gap(theme.Space8).MinWidth(0).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(theme.Space5).Grow(1).MinWidth(0).Tooltip(full).Children(func() {
				ui.Box(c).Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).Background(p.Deleted).Shrink(0)
				ui.Text(c, full).FontSize(theme.FontSmall).TextColor(p.Deleted).SingleLine().MinWidth(0).Shrink(1).Role(ui.RoleAlert)
			})
			if canProbe {
				textButton(c.Key("ai-commit-probe-retry"), p, locales.ActionRetry(), buttonSmall).Shrink(0).
					OnClick(func() { w.startAICommitProbe(agent, model, true) })
			}
		})
	case agentReady && !entry.probed && !w.set.AIEnabled:
		ui.Text(c.Key("ai-commit-probe-status"), locales.AiCommitProbeAIDisabled()).FontSize(theme.FontSmall).TextColor(p.Text3)
	}
}

func (w *Workbench) aiCommitACPAgentSelect(c *ui.Context, p *theme.Palette, options []aiCommitAgentOption) {
	st := &w.page.aiCommit
	labels := make(map[string]string, len(options))
	unavailable := make(map[string]bool, len(options))
	for _, opt := range options {
		labels[opt.id] = opt.label
		unavailable[opt.id] = opt.unavailable
	}
	display := func(id string) string {
		if label, ok := labels[id]; ok {
			return label
		}
		if id == "" {
			return locales.AiCommitAgentAuto()
		}
		return locales.AiCommitAgentWithStatus(id, locales.AiCommitAgentUnknown())
	}

	sel := ui.SelectBase(c, &st.draft.Agent)
	styleAICommitSelectTrigger(sel, p, theme.AICommitControlWidth, locales.AiCommitAgent(), false)
	sel.Trigger.Children(func() {
		cur := st.draft.Agent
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
		styleAICommitSelectPopup(panel, p)
		cur := st.draft.Agent
		ui.Scroll(c).MaxHeight(theme.AIOptionMenuMaxHeight).AlignItems(ui.Stretch).Children(func() {
			for _, opt := range options {
				item := sel.Item(opt.id)
				color := styleAICommitSelectItem(item, p, opt.id == cur, opt.unavailable)
				brand := aibrands.Agent(opt.id)
				item.Children(func() {
					if brand != nil {
						aiBrandImage(c, p, brand, theme.SwitcherIcon)
					}
					ui.Text(c, opt.label).FontSize(theme.FontUI).TextColor(color).SingleLine().MinWidth(0).Shrink(1)
				})
			}
		})
	})
	if sel.Trigger.Changed() {
		cur := w.effectiveAICommitMessage()
		next := aiCommitSelectAgent(cur, st.draft.Agent)
		if next != cur {
			w.cancelAICommitProbe()
			st.probeCache.clearFailuresForAgent(cur.Agent)
			w.saveAICommitMessage(next)
		}
	}
}

type aiCommitACPOptionSelectSpec struct {
	label    string
	width    float32
	value    *string
	opt      *acp.ConfigOption
	probed   bool
	disabled bool
	icon     func(c *ui.Context, p *theme.Palette, val, name string)
	onChange func(newValue string)
}

func (w *Workbench) aiCommitACPOptionSelect(c *ui.Context, p *theme.Palette, spec aiCommitACPOptionSelectSpec) {
	var rows []aiOptionRow
	names := make(map[string]string)
	if spec.opt != nil {
		rows = flattenAIOptionRows(*spec.opt)
		for _, r := range rows {
			if !r.IsHeader {
				names[r.Choice.Value] = r.Choice.Name
			}
		}
	}
	cur := *spec.value
	knownOptions := spec.opt != nil || spec.probed
	curUnavailable := cur != "" && knownOptions && names[cur] == ""
	display := func(val string) string {
		if val == "" {
			return locales.AiCommitDefaultFollowAgent()
		}
		if name := names[val]; name != "" {
			return name
		}
		if knownOptions {
			return locales.AiCommitOptionUnavailable(val)
		}
		return val
	}

	sel := ui.SelectBase(c, spec.value)
	styleAICommitSelectTrigger(sel, p, spec.width, spec.label, spec.disabled)
	sel.Trigger.Children(func() {
		color := p.Text
		if curUnavailable || spec.disabled {
			color = p.Text2
		}
		if cur != "" && spec.icon != nil {
			spec.icon(c, p, cur, names[cur])
		}
		ui.Text(c, display(cur)).FontSize(theme.FontUI).TextColor(color).Grow(1).MinWidth(0).SingleLine()
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3)
	})
	sel.Popup(func(panel ui.Element) {
		styleAICommitSelectPopup(panel, p)
		curVal := *spec.value
		ui.Scroll(c).MaxHeight(theme.AIOptionMenuMaxHeight).AlignItems(ui.Stretch).Children(func() {
			defItem := sel.Item("")
			defColor := styleAICommitSelectItem(defItem, p, curVal == "", false)
			defItem.Children(func() {
				ui.Text(c, locales.AiCommitDefaultFollowAgent()).FontSize(theme.FontUI).TextColor(defColor).SingleLine().MinWidth(0).Shrink(1)
			})
			for _, row := range rows {
				if row.IsHeader {
					ui.Text(c, row.Header).FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).
						TextColor(p.Text3).Padding(theme.Space6, theme.Space10, theme.Space2, theme.Space10).SingleLine()
					continue
				}
				ch := row.Choice
				item := sel.Item(ch.Value)
				if ch.Description != "" {
					item.Tooltip(ch.Description)
				}
				color := styleAICommitSelectItem(item, p, ch.Value == curVal, false)
				item.Children(func() {
					if spec.icon != nil {
						spec.icon(c, p, ch.Value, ch.Name)
					}
					ui.Text(c, ch.Name).FontSize(theme.FontUI).TextColor(color).SingleLine().MinWidth(0).Shrink(1)
				})
			}
			if curVal != "" && names[curVal] == "" {
				unavail := sel.Item(curVal)
				unavailColor := styleAICommitSelectItem(unavail, p, true, true)
				unavail.Children(func() {
					ui.Text(c, display(curVal)).FontSize(theme.FontUI).
						TextColor(unavailColor).SingleLine().MinWidth(0).Shrink(1)
				})
			}
		})
	})
	if sel.Trigger.Changed() && spec.onChange != nil {
		spec.onChange(*spec.value)
	}
}

func (w *Workbench) aiCommitProviderRows(c *ui.Context, p *theme.Palette, cfg settings.AICommitMessage) {
	w.reconcileAICommitProviderModelsState(cfg)
	if len(w.set.AIProviders) == 0 {
		aiCommitDivider(c, p)
		ui.Row(c.Key("ai-commit-provider-empty")).AlignItems(ui.Center).Gap(theme.Space12).
			Padding(theme.Space12).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
				ui.Text(c, locales.AiCommitProviderEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3)
				if cfg.Provider != "" {
					ui.Text(c, locales.AiCommitProviderDeleted(cfg.Provider)).FontSize(theme.FontSmall).TextColor(p.Warning)
				}
			})
			textButton(c.Key("ai-commit-add-provider"), p, locales.AiProviderAdd(), buttonNormal).
				Shrink(0).OnClick(func() { w.openAIProviderForm("") })
		})
		return
	}

	prov, provOK := w.set.AIProviders[cfg.Provider]

	aiCommitDivider(c, p)
	aiCommitCardRow(c.Key("row-provider"), p, locales.AiCommitProvider(), "", func() {
		w.aiCommitProviderSelect(c.Key("ai-commit-provider"), p, aiCommitProviderOptions(w.set.AIProviders, cfg.Provider))
	})

	aiCommitDivider(c, p)
	w.aiCommitProviderModelRow(c.Key("row-provider-model"), p, cfg, prov, provOK)

	aiCommitDivider(c, p)
	aiCommitCardRow(c.Key("row-provider-thought"), p, locales.AiOptionThoughtLevel(), locales.AiCommitEffortCompatHint(), func() {
		w.aiCommitProviderEffortSelect(c.Key("ai-commit-provider-thought"), p, !provOK)
	})
}

func (w *Workbench) aiCommitProviderSelect(c *ui.Context, p *theme.Palette, options []aiCommitProviderOption) {
	st := &w.page.aiCommit
	byID := make(map[string]aiCommitProviderOption, len(options))
	for _, opt := range options {
		byID[opt.id] = opt
	}

	sel := ui.SelectBase(c, &st.draft.Provider)
	styleAICommitSelectTrigger(sel, p, theme.AICommitControlWidth, locales.AiCommitProvider(), false)
	sel.Trigger.Children(func() {
		cur := st.draft.Provider
		if cur == "" {
			ui.Text(c, locales.AiCommitProviderPlaceholder()).FontSize(theme.FontUI).TextColor(p.Text3).Grow(1).MinWidth(0).SingleLine()
		} else if opt, ok := byID[cur]; ok {
			color := p.Text
			if opt.deleted {
				color = p.Text2
			} else if opt.brand != nil {
				aiBrandImage(c, p, opt.brand, theme.SwitcherIcon)
			} else {
				ui.Icon(c, icons.Globe).FontSize(theme.SwitcherIcon).TextColor(p.Text3).Shrink(0)
			}
			ui.Text(c, opt.name).FontSize(theme.FontUI).TextColor(color).Grow(1).MinWidth(0).SingleLine()
			if opt.format != "" {
				ui.Text(c, opt.format).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().Shrink(0)
			}
		} else {
			ui.Text(c, locales.AiCommitProviderDeleted(cur)).FontSize(theme.FontUI).TextColor(p.Text2).Grow(1).MinWidth(0).SingleLine()
		}
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3)
	})
	sel.Popup(func(panel ui.Element) {
		styleAICommitSelectPopup(panel, p)
		cur := st.draft.Provider
		ui.Scroll(c).MaxHeight(theme.AIOptionMenuMaxHeight).AlignItems(ui.Stretch).Children(func() {
			for _, opt := range options {
				item := sel.Item(opt.id)
				color := styleAICommitSelectItem(item, p, opt.id == cur, opt.deleted)
				item.Children(func() {
					if !opt.deleted {
						if opt.brand != nil {
							aiBrandImage(c, p, opt.brand, theme.SwitcherIcon)
						} else {
							ui.Icon(c, icons.Globe).FontSize(theme.SwitcherIcon).TextColor(p.Text3).Shrink(0)
						}
					}
					ui.Text(c, opt.name).FontSize(theme.FontUI).TextColor(color).Grow(1).MinWidth(0).SingleLine()
					if opt.format != "" {
						ui.Text(c, opt.format).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().Shrink(0)
					}
				})
			}
		})
	})
	if sel.Trigger.Changed() {
		cur := w.effectiveAICommitMessage()
		next := aiCommitSelectProvider(cur, st.draft.Provider)
		if next != cur {
			w.clearAICommitProviderModelsStatus()
			st.providerModelErr = ""
			w.saveAICommitMessage(next)
		}
	}
}

func (w *Workbench) aiCommitProviderModelRow(
	c *ui.Context,
	p *theme.Palette,
	cfg settings.AICommitMessage,
	prov settings.AIProvider,
	provOK bool,
) {
	st := &w.page.aiCommit
	models := w.aiCommitProviderModels(cfg.Provider, prov)
	defaultModel := strings.TrimSpace(prov.Model)
	placeholder := locales.AiCommitModelPlaceholder()
	emptyLabel := locales.AiCommitModelFollowProviderEmpty()
	if defaultModel != "" {
		placeholder = locales.AiCommitModelFollowProvider(defaultModel)
		emptyLabel = placeholder
	}
	if !provOK {
		placeholder = locales.AiCommitProviderSelectFirst()
	}

	effectiveModel := strings.TrimSpace(st.draft.Model)
	if effectiveModel == "" {
		effectiveModel = defaultModel
	}
	border := p.Line
	if st.providerModelErr != "" {
		border = p.Deleted
	} else if st.providerModelHandle.Focused(c) {
		border = p.Accent
	}
	fetchTip := locales.AiProviderFetchModels()
	if !provOK {
		fetchTip = locales.AiCommitProviderSelectFirst()
	} else if st.providerModelsFetching {
		fetchTip = locales.AiProviderFetchingModels()
	}

	aiCommitCardRow(c, p, locales.AiOptionModel(), "", func() {
		ui.Row(c).Width(theme.AICommitControlWidth).Shrink(0).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
			w.aiModelCombobox(c, p, aiModelComboboxSpec{
				keyPrefix:     "ai-commit-provider",
				menuID:        w.settingsMenuID("ai-commit-provider-models"),
				value:         &st.draft.Model,
				inputHandle:   &st.providerModelHandle,
				brandModel:    effectiveModel,
				brandHint:     prov.Name,
				iconSize:      theme.SwitcherIcon,
				inputBg:       p.Elev,
				inputBorder:   border,
				label:         locales.AiOptionModel(),
				placeholder:   placeholder,
				disabled:      !provOK,
				models:        models,
				search:        &st.providerModelSearch,
				emptyLabel:    emptyLabel,
				onCommit:      w.commitAICommitProviderModel,
				fetchDisabled: !provOK || st.providerModelsFetching,
				fetchTooltip:  fetchTip,
				onFetch:       func() { w.startAICommitFetchProviderModels(cfg.Provider, prov) },
			})
		})
	}, func() {
		if st.providerModelErr != "" {
			ui.Text(c.Key("ai-commit-provider-model-err"), st.providerModelErr).
				FontSize(theme.FontSmall).TextColor(p.Deleted).Role(ui.RoleAlert)
		}
		aiModelsStatusView(c, p, aiModelsStatusSpec{
			keyPrefix: "ai-commit-provider",
			fetching:  st.providerModelsFetching,
			fetched:   st.providerModelsFetched,
			count:     st.providerModelsCount,
			errShort:  st.providerModelsErr,
			errDetail: st.providerModelsDetail,
			onCancel:  w.cancelAICommitProviderModels,
		})
	})
}

func (w *Workbench) aiCommitProviderEffortSelect(c *ui.Context, p *theme.Palette, disabled bool) {
	st := &w.page.aiCommit
	sel := ui.SelectBase(c, &st.draft.ThoughtLevel)
	styleAICommitSelectTrigger(sel, p, theme.AICommitControlWidth, locales.AiOptionThoughtLevel(), disabled)
	sel.Trigger.Children(func() {
		color := p.Text
		if disabled {
			color = p.Text2
		}
		ui.Text(c, aiCommitProviderEffortLabel(st.draft.ThoughtLevel)).FontSize(theme.FontUI).TextColor(color).Grow(1).MinWidth(0).SingleLine()
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3)
	})
	sel.Popup(func(panel ui.Element) {
		styleAICommitSelectPopup(panel, p)
		cur := st.draft.ThoughtLevel
		for _, v := range aiCommitProviderEfforts {
			item := sel.Item(v)
			color := styleAICommitSelectItem(item, p, v == cur, false)
			item.Children(func() {
				ui.Text(c, aiCommitProviderEffortLabel(v)).FontSize(theme.FontUI).TextColor(color).SingleLine()
			})
		}
	})
	if sel.Trigger.Changed() {
		curCfg := w.effectiveAICommitMessage()
		next := curCfg
		next.Backend = settings.AICommitBackendProvider
		next.ThoughtLevel = st.draft.ThoughtLevel
		if next != curCfg {
			w.saveAICommitMessage(next)
		}
	}
}
