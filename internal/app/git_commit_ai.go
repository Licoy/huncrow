package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/aibrands"
	"github.com/Licoy/huncrow/internal/commitmsg"
	"github.com/Licoy/huncrow/internal/gitmulti"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type commitAIPendingResult struct {
	reqID         uint64
	scopeFP       string
	startDraftRev uint64
	draft         commitmsg.Draft
	err           error
}

// commitAIState tracks in-flight AI commit message generation, race-protection
// tokens, and post-generation feedback banners. Main thread only.
type commitAIState struct {
	activeReqID   uint64
	running       bool
	cancel        context.CancelFunc
	pending       *commitAIPendingResult
	scopeFP       string
	scopeSeq      uint64
	startDraftRev uint64
	draftRev      uint64
	targetName    string
	targetTooltip string
	targetBrand   *aibrands.Icon
	hasErr        bool
	errKind       commitmsg.ErrorKind
	errDetail     string
	errShowProxy  bool
	prevDraft     string
	coverage      []commitmsg.Coverage

	lastBannerSig   string
	lastGraphAvailH float32
	lastSplitAvailH float32

	// Test seams for logic tests.
	generateFn func(ctx context.Context, req commitmsg.Request, target commitmsg.TargetSpec) (commitmsg.Draft, error)
	keyStoreFn func() (*llm.KeyStore, error)
}

func (s *commitAIState) matchesRequest(reqID uint64) bool {
	return reqID != 0 && s.running && s.activeReqID == reqID
}

func (s *commitAIState) invalidate() {
	s.activeReqID = 0
	s.running = false
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.pending = nil
	s.scopeFP = ""
	s.targetName = ""
	s.targetTooltip = ""
	s.targetBrand = nil
	s.hasErr = false
	s.errKind = commitmsg.ErrKindUnknown
	s.errDetail = ""
	s.errShowProxy = false
	s.prevDraft = ""
	s.coverage = nil
}

func (s *commitAIState) clearSuccess() {
	s.prevDraft = ""
	s.coverage = nil
}

func (s *commitAIState) clearError() {
	s.hasErr = false
	s.errKind = commitmsg.ErrKindUnknown
	s.errDetail = ""
	s.errShowProxy = false
}

func (s *commitAIState) noteDraftEdited() {
	s.draftRev++
	s.pending = nil
	s.clearSuccess()
}

func (s *commitAIState) bumpScopeSeq() {
	s.scopeSeq++
}

func (s *commitAIState) hasSuccessBanner() bool {
	return s.prevDraft != "" || commitAIHasOmissions(s.coverage)
}

func (s *commitAIState) hasErrorBanner() bool {
	return s.hasErr && s.errKind != commitmsg.ErrKindCanceled
}

type commitAIAvail struct {
	ok      bool
	reason  string
	target  commitmsg.TargetSpec
	plan    commitPlan
	options gitx.CommitOptions
}

type commitAIErrorView struct {
	headline         string
	detail           string
	showAISettings   bool
	showRetry        bool
	showProxySetting bool
}

func commitAIErrorShowsProxy(kind commitmsg.ErrorKind, err error) bool {
	if kind != commitmsg.ErrKindNetwork {
		return false
	}
	var apiErr *llm.APIError
	return !errors.As(err, &apiErr)
}

func commitAIErrorViewFor(kind commitmsg.ErrorKind, detail string, showProxy bool) commitAIErrorView {
	if kind == commitmsg.ErrKindCanceled {
		return commitAIErrorView{}
	}
	v := commitAIErrorView{detail: strings.TrimSpace(detail)}
	switch kind {
	case commitmsg.ErrKindNotConfigured:
		v.headline = locales.GitCommitAIErrNotConfigured()
		v.showAISettings = true
	case commitmsg.ErrKindAuthRequired:
		v.headline = locales.GitCommitAIErrAuthRequired()
		v.showAISettings = true
	case commitmsg.ErrKindNetwork:
		v.headline = locales.GitCommitAIErrNetwork()
		v.showRetry = true
		v.showProxySetting = showProxy
	case commitmsg.ErrKindTimeout:
		v.headline = locales.GitCommitAIErrTimeout()
		v.showRetry = true
	case commitmsg.ErrKindNoChanges:
		v.headline = locales.GitCommitAINoChanges()
	case commitmsg.ErrKindGit:
		v.headline = locales.GitCommitAIErrGit()
	case commitmsg.ErrKindBadOutput:
		v.headline = locales.GitCommitAIErrBadOutput()
		v.showRetry = true
	default:
		v.headline = locales.GitCommitAIErrUnknown()
		v.showRetry = true
	}
	return v
}

func commitAIConfigErrorReason(err error) (string, bool) {
	return commitAIConfigErrorReasonIn(locales.In(i18n.Locale()), err)
}

func commitAIConfigErrorReasonIn(msgs locales.Messages, err error) (string, bool) {
	var unavailable *commitmsg.UnavailableAgentError
	switch {
	case errors.Is(err, commitmsg.ErrAIDisabled):
		return msgs.GitCommitAIDisabled(), true
	case errors.Is(err, commitmsg.ErrProviderMissing):
		return msgs.GitCommitAIErrProviderMissing(), true
	case errors.Is(err, commitmsg.ErrModelMissing), errors.Is(err, llm.ErrModelRequired):
		return msgs.GitCommitAIErrModelMissing(), true
	case errors.Is(err, commitmsg.ErrProviderFormat):
		return msgs.GitCommitAIErrProviderFormat(), true
	case errors.Is(err, commitmsg.ErrProviderThoughtLevel):
		return msgs.GitCommitAIErrProviderThoughtLevel(), true
	case errors.Is(err, llm.ErrBaseURL):
		return msgs.GitCommitAIErrBaseURL(), true
	case errors.Is(err, llm.ErrSecretNotFound):
		return msgs.GitCommitAIErrSecretMissing(), true
	case errors.Is(err, llm.ErrKeyStoreUnavailable):
		return msgs.GitCommitAIErrKeyStoreUnavailable(), true
	case errors.Is(err, agents.ErrOptionUnavailable):
		return msgs.GitCommitAIErrOptionUnavailable(), true
	case errors.Is(err, acp.ErrUnsupportedVersion):
		return msgs.GitCommitAIErrACPUnsupported(), true
	case errors.As(err, &unavailable):
		switch unavailable.Status {
		case agents.MissingCLI:
			return msgs.GitCommitAIErrAgentMissingCLI(), true
		case agents.MissingAdapter:
			return msgs.GitCommitAIErrAgentMissingAdapter(), true
		case agents.NeedsNode:
			return msgs.GitCommitAIErrAgentNeedsNode(), true
		case agents.Disabled:
			return msgs.GitCommitAIErrAgentDisabled(), true
		case agents.Invalid:
			return msgs.GitCommitAIErrAgentInvalid(), true
		default:
			return msgs.GitCommitAIErrAgentUnavailable(), true
		}
	}
	return "", false
}

func commitAIResolveErrorReason(err error) string {
	return commitAIResolveErrorReasonIn(locales.In(i18n.Locale()), err)
}

func commitAIResolveErrorReasonIn(msgs locales.Messages, err error) string {
	if reason, ok := commitAIConfigErrorReasonIn(msgs, err); ok {
		return reason
	}
	return msgs.GitCommitAIErrNotConfigured()
}

// commitAIErrorDetail maps controlled sentinel/typed errors to localized UI
// copy while preserving safe remote HTTP details from commitmsg.ErrorDetail.
func commitAIErrorDetail(err error) string {
	return commitAIErrorDetailIn(locales.In(i18n.Locale()), err)
}

func commitAIErrorDetailIn(msgs locales.Messages, err error) string {
	switch commitmsg.ClassifyError(err) {
	case commitmsg.ErrKindNotConfigured:
		if reason, ok := commitAIConfigErrorReasonIn(msgs, err); ok {
			return reason
		}
		return ""
	case commitmsg.ErrKindGit:
		if errors.Is(err, commitmsg.ErrInputTooLarge) {
			return msgs.GitCommitAIErrInputTooLarge()
		}
		return ""
	case commitmsg.ErrKindAuthRequired:
		var apiErr *llm.APIError
		if errors.As(err, &apiErr) {
			return commitmsg.ErrorDetail(err)
		}
		var authErr *agents.AuthRequiredError
		if errors.As(err, &authErr) || acp.IsAuthRequired(err) {
			return msgs.GitCommitAIErrACPAuthRequired()
		}
		return ""
	case commitmsg.ErrKindNetwork:
		var apiErr *llm.APIError
		if errors.As(err, &apiErr) {
			return commitmsg.ErrorDetail(err)
		}
		var proxyErr *netproxy.Error
		if errors.As(err, &proxyErr) {
			if proxyErr.StatusCode != 0 {
				return msgs.GitCommitAIErrProxyHTTP(proxyErr.StatusCode)
			}
			return msgs.GitCommitAIErrProxyFailed()
		}
		return ""
	default:
		return ""
	}
}

func commitAIScopeFingerprint(plan commitPlan, amend bool, scopeSeq uint64) string {
	var b strings.Builder
	if plan.commitAll {
		b.WriteString("all=1")
	} else {
		b.WriteString("all=0")
	}
	if amend {
		b.WriteString("|amend=1")
	} else {
		b.WriteString("|amend=0")
	}
	b.WriteString("|seq=")
	b.WriteString(strconv.FormatUint(scopeSeq, 10))
	for _, t := range plan.targets {
		b.WriteByte('\n')
		b.WriteString(repoRootPath(t.repo))
		b.WriteByte('\x00')
		b.WriteString(t.head)
		b.WriteByte('\x00')
		b.WriteString(strconv.FormatUint(t.gen, 10))
		if t.repo == nil {
			continue
		}
		b.WriteByte('\x00')
		b.WriteString(strconv.Itoa(int(t.repo.status.Operation.Kind)))
		b.WriteByte('\x00')
		b.WriteString(strconv.Itoa(t.repo.conflicts))
		b.WriteByte('\x00')
		b.WriteString(strconv.Itoa(t.repo.staged))
		b.WriteByte('\x00')
		b.WriteString(strconv.Itoa(t.repo.tracked))
		for _, f := range t.repo.status.Files {
			b.WriteByte('\x1f')
			b.WriteString(f.Path)
			b.WriteByte('\x00')
			b.WriteString(f.OrigPath)
			b.WriteByte('\x00')
			b.WriteByte(f.Index)
			b.WriteByte(f.Worktree)
			if f.Conflict {
				b.WriteByte('!')
			} else {
				b.WriteByte('.')
			}
		}
	}
	return b.String()
}

func commitAIHasOmissions(coverage []commitmsg.Coverage) bool {
	for _, c := range coverage {
		if c.SummaryOnly > 0 || c.Partial > 0 || c.Unlisted > 0 {
			return true
		}
	}
	return false
}

func commitAICoverageTooltip(coverage []commitmsg.Coverage) string {
	if len(coverage) == 0 {
		return ""
	}
	lines := make([]string, 0, len(coverage))
	for _, c := range coverage {
		repo := cmp.Or(strings.TrimSpace(c.RepoName), ".")
		lines = append(lines, locales.GitCommitAICoverageLine(repo, c.Files, c.SummaryOnly, c.Partial, c.Unlisted))
	}
	return strings.Join(lines, "\n")
}

func commitAITargetBrand(target commitmsg.TargetSpec) *aibrands.Icon {
	switch target.Kind {
	case commitmsg.BackendACP:
		if icon := aibrands.Agent(target.Agent.ID); icon != nil {
			return icon
		}
		return aibrands.Model(target.Model, target.DisplayName)
	case commitmsg.BackendProvider:
		if icon := aibrands.Model(target.Model, target.DisplayName); icon != nil {
			return icon
		}
		return aiProviderBrand(target.Provider)
	default:
		return nil
	}
}

func commitAITargetDisplay(target commitmsg.TargetSpec) (shortName, fullTip string, brand *aibrands.Icon) {
	shortName = strings.TrimSpace(target.DisplayName)
	if shortName == "" {
		switch target.Kind {
		case commitmsg.BackendACP:
			shortName = target.Agent.ID
		case commitmsg.BackendProvider:
			shortName = target.ProviderID
		}
	}
	fullTip = shortName
	if m := strings.TrimSpace(target.Model); m != "" && !strings.EqualFold(m, shortName) {
		fullTip = shortName + " · " + m
	}
	brand = commitAITargetBrand(target)
	return shortName, fullTip, brand
}

func (w *Workbench) commitAIPanelAgentID() string {
	if w.ai.chat != nil && w.ai.chat.agent.ID != "" {
		return w.ai.chat.agent.ID
	}
	return w.ai.selectedAgentID
}

func (w *Workbench) currentCommitAIScopeFingerprint() string {
	g := &w.git
	plan := g.commitPlan()
	opts := g.commitRequestOptionsFor(plan, w.set, time.Time{})
	return commitAIScopeFingerprint(plan, opts.Amend, g.commitEditor.ai.scopeSeq)
}

// commitAIGitStateReason checks Git preconditions across the active repository
// and every participating commit target. Shared by availability checks,
// in-flight scope reconciliation, and final result acceptance.
func (w *Workbench) commitAIGitStateReason(plan commitPlan) string {
	g := &w.git
	if g.conflicts > 0 {
		return locales.GitCommitConflicted()
	}
	if g.integrationBlocked() {
		return locales.GitOperationInProgress()
	}
	if preflight := preflightCommitTargets(plan.targets); preflight != "" {
		return preflight
	}
	amendMissingLast := len(plan.targets) == 1 && g.commitOptions.Amend && (plan.targets[0].repo == nil || !plan.targets[0].repo.hasLast)
	if len(plan.targets) == 0 || amendMissingLast {
		return locales.GitCommitAINoChanges()
	}
	return ""
}

// hasCommitAIEscBlocker reports whether a modal dialog, global overlay, or
// commit panel popover should take Escape before commit AI cancellation.
func (w *Workbench) hasCommitAIEscBlocker() bool {
	return w.hasModalOrOverlay() || w.git.commitEditor.optionsOpen || w.git.commitEditor.messagePicker != nil
}

func (w *Workbench) nextCommitAIReqID() uint64 {
	w.git.commitAINextReq++
	return w.git.commitAINextReq
}

func resolveCommitAIKeyStore(target commitmsg.TargetSpec, openStore func() (*llm.KeyStore, error)) (*llm.KeyStore, error) {
	if target.Kind != commitmsg.BackendProvider || target.Provider.CredentialRef == "" {
		return nil, nil
	}
	ks, err := openStore()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", llm.ErrKeyStoreUnavailable, err)
	}
	return ks, nil
}

// commitAIAvailability computes whether AI commit message generation can start
// right now on the main thread without touching any credential store.
func (w *Workbench) commitAIAvailability() commitAIAvail {
	if w.ws == nil || w.trust.ctx == nil {
		return commitAIAvail{reason: locales.GitCommitAIRestricted()}
	}
	if !w.set.AIEnabled {
		return commitAIAvail{reason: locales.GitCommitAIDisabled()}
	}
	g := &w.git
	plan := g.commitPlan()
	if reason := w.commitAIGitStateReason(plan); reason != "" {
		return commitAIAvail{reason: reason}
	}
	cfg := w.effectiveAICommitMessage()
	if cfg.EffectiveBackend() == settings.AICommitBackendACP && !w.aiAgents.loaded {
		w.ensureAIAgentsDetected()
		return commitAIAvail{reason: locales.GitCommitAIDetectingAgents()}
	}
	target, err := commitmsg.ResolveTarget(commitmsg.ResolveInput{
		AIEnabled:      w.set.AIEnabled,
		Config:         cfg,
		Providers:      w.set.AIProviders,
		Agents:         w.aiAgents.agents,
		PanelAgentID:   w.commitAIPanelAgentID(),
		DefaultAgentID: w.set.AIDefaultAgent,
	})
	if err != nil {
		return commitAIAvail{reason: commitAIResolveErrorReason(err)}
	}
	opts := g.commitRequestOptionsFor(plan, w.set, time.Now())
	return commitAIAvail{
		ok:      true,
		target:  target,
		plan:    plan,
		options: opts,
	}
}

func (w *Workbench) invalidateCommitAI() {
	w.git.commitEditor.ai.invalidate()
}

func (w *Workbench) cancelCommitAIGeneration() {
	st := &w.git.commitEditor.ai
	if !st.running {
		return
	}
	st.invalidate()
}

func (w *Workbench) bumpCommitAIScope() {
	st := &w.git.commitEditor.ai
	st.bumpScopeSeq()
	if st.running {
		st.invalidate()
	} else {
		st.pending = nil
	}
}

func (w *Workbench) reconcileCommitAIScope() {
	st := &w.git.commitEditor.ai
	if !st.running && st.pending == nil {
		return
	}
	plan := w.git.commitPlan()
	if w.commitAIGitStateReason(plan) != "" {
		if st.running {
			st.invalidate()
		} else {
			st.pending = nil
		}
		return
	}
	opts := w.git.commitRequestOptionsFor(plan, w.set, time.Time{})
	fp := commitAIScopeFingerprint(plan, opts.Amend, st.scopeSeq)
	if st.running && fp != st.scopeFP {
		st.invalidate()
		return
	}
	if st.pending != nil && fp != st.pending.scopeFP {
		st.pending = nil
	}
}

func (w *Workbench) runGenerateCommitMessage() {
	w.showView(viewGit)
	avail := w.commitAIAvailability()
	if !avail.ok {
		if avail.reason != "" {
			w.toast(avail.reason)
		}
		return
	}
	w.startCommitAIGenerateWith(avail)
}

func (w *Workbench) startCommitAIGenerate() {
	avail := w.commitAIAvailability()
	if !avail.ok {
		return
	}
	w.startCommitAIGenerateWith(avail)
}

func (w *Workbench) startCommitAIGenerateWith(avail commitAIAvail) {
	if w.shutDown || !avail.ok {
		return
	}
	g := &w.git
	st := &g.commitEditor.ai

	gitTargets := make([]gitmulti.Target, 0, len(avail.plan.targets))
	for _, t := range avail.plan.targets {
		if t.repo == nil || t.repo.repo == nil {
			return
		}
		gitTargets = append(gitTargets, gitmulti.Target{Repo: t.repo.repo, Name: t.name})
	}
	if len(gitTargets) == 0 {
		return
	}

	parentCtx := w.trust.ctx
	if parentCtx == nil {
		parentCtx = w.ctx
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)

	scopeFP := commitAIScopeFingerprint(avail.plan, avail.options.Amend, st.scopeSeq)
	shortName, fullTip, brand := commitAITargetDisplay(avail.target)

	st.invalidate()
	reqID := w.nextCommitAIReqID()
	startDraftRev := st.draftRev
	st.activeReqID = reqID
	st.running = true
	st.cancel = cancel
	st.scopeFP = scopeFP
	st.startDraftRev = startDraftRev
	st.targetName = shortName
	st.targetTooltip = fullTip
	st.targetBrand = brand

	req := commitmsg.Request{
		Targets:        gitTargets,
		Options:        avail.options,
		CustomPrompt:   w.set.GitCommitMessagePrompt,
		IncludeHistory: w.set.GitCommitMessageIncludeHistory,
	}
	target := avail.target
	var agentsSvc *agents.Service
	if target.Kind == commitmsg.BackendACP && st.generateFn == nil {
		agentsSvc = w.aiService()
	}
	proxy := w.opts.Proxy
	genFn := st.generateFn
	hasCustomKeyStore := st.keyStoreFn != nil
	openStore := st.keyStoreFn
	if openStore == nil {
		openStore = w.aiProviderKeyStore
	}

	go func() {
		defer cancel()
		var (
			draft commitmsg.Draft
			err   error
		)
		if genFn != nil {
			if target.Kind == commitmsg.BackendProvider && target.Provider.CredentialRef != "" && hasCustomKeyStore {
				_, err = resolveCommitAIKeyStore(target, openStore)
			}
			if err == nil {
				draft, err = genFn(ctx, req, target)
			}
		} else {
			var keyStore *llm.KeyStore
			keyStore, err = resolveCommitAIKeyStore(target, openStore)
			if err == nil {
				backend := commitmsg.NewBackend(target, agentsSvc, keyStore, proxy)
				draft, err = commitmsg.Generate(ctx, req, backend)
			}
		}
		w.updateLive(func() {
			w.deliverCommitAIResult(reqID, scopeFP, startDraftRev, draft, err)
		})
	}()
}

// deliverCommitAIResult receives a finished generation on the main thread.
// It ends the in-flight running state immediately so the UI is never stuck
// generating while hidden, and always defers applying the result into pending
// until commitBox runs right after TextAreaBase syncs any unsynced native
// input into g.msg.
func (w *Workbench) deliverCommitAIResult(reqID uint64, scopeFP string, startDraftRev uint64, draft commitmsg.Draft, err error) bool {
	st := &w.git.commitEditor.ai
	if !st.matchesRequest(reqID) {
		return false
	}
	st.activeReqID = 0
	st.running = false
	st.cancel = nil
	st.scopeFP = ""
	st.targetName = ""
	st.targetTooltip = ""
	st.targetBrand = nil
	if err != nil && commitmsg.ClassifyError(err) == commitmsg.ErrKindCanceled {
		st.pending = nil
		return false
	}
	st.pending = &commitAIPendingResult{
		reqID:         reqID,
		scopeFP:       scopeFP,
		startDraftRev: startDraftRev,
		draft:         draft,
		err:           err,
	}
	return true
}

// flushPendingCommitAI validates and consumes a deferred generation result
// after commit-msg has synchronized any unsynced native input. Returns true
// when g.msg was updated with a generated draft.
func (w *Workbench) flushPendingCommitAI() bool {
	st := &w.git.commitEditor.ai
	pending := st.pending
	if pending == nil {
		return false
	}
	st.pending = nil
	return w.applyPendingCommitAI(*pending)
}

func (w *Workbench) applyPendingCommitAI(pending commitAIPendingResult) bool {
	g := &w.git
	st := &g.commitEditor.ai
	if st.running || pending.reqID == 0 || pending.reqID != g.commitAINextReq {
		return false
	}
	plan := g.commitPlan()
	if w.ws == nil || w.trust.ctx == nil || !w.set.AIEnabled || w.commitAIGitStateReason(plan) != "" {
		return false
	}
	if st.draftRev != pending.startDraftRev {
		return false
	}
	opts := g.commitRequestOptionsFor(plan, w.set, time.Time{})
	if commitAIScopeFingerprint(plan, opts.Amend, st.scopeSeq) != pending.scopeFP {
		return false
	}
	if pending.err != nil {
		kind := commitmsg.ClassifyError(pending.err)
		if kind == commitmsg.ErrKindCanceled {
			return false
		}
		st.hasErr = true
		st.errKind = kind
		st.errDetail = commitAIErrorDetail(pending.err)
		st.errShowProxy = commitAIErrorShowsProxy(kind, pending.err)
		st.prevDraft = ""
		st.coverage = nil
		return false
	}
	prev := g.msg
	if strings.TrimSpace(prev) != "" {
		g.commitEditor.rememberMessage(prev)
		st.prevDraft = prev
	} else {
		st.prevDraft = ""
	}
	g.msg = pending.draft.Message
	g.commitEditor.edited = true
	g.commitEditor.cycle = nil
	g.commitEditor.amendSeq++
	g.commitEditor.amendReading, g.commitEditor.amendTried = false, true
	g.focusMsg = true
	st.hasErr = false
	st.errKind = commitmsg.ErrKindUnknown
	st.errDetail = ""
	st.errShowProxy = false
	st.coverage = slices.Clone(pending.draft.Coverage)
	return true
}

func (w *Workbench) restoreCommitAIDraft() {
	g := &w.git
	st := &g.commitEditor.ai
	if st.prevDraft == "" {
		return
	}
	prev := st.prevDraft
	g.msg = prev
	g.commitEditor.edited = true
	g.commitEditor.cycle = nil
	g.commitEditor.amendSeq++
	g.commitEditor.amendReading, g.commitEditor.amendTried = false, true
	g.focusMsg = true
	st.draftRev++
	st.prevDraft = ""
	st.coverage = nil
}

func (w *Workbench) openAICommitSettings() {
	w.openSettingsPage()
	w.jumpToAICommitSettings()
}

func (w *Workbench) openProxySettings() {
	w.openSettingsPage()
	w.page.filter = ""
	w.page.cat = catProxy
}

func (w *Workbench) commitAIBar(c *ui.Context, p *theme.Palette) {
	st := &w.git.commitEditor.ai
	ui.Row(c.Key("commit-ai-bar")).FillWidth().Gap(theme.Space6).AlignItems(ui.Center).
		Padding(theme.Space4, theme.Space4, 0, 0).Children(func() {
		if st.running {
			statusTip := locales.GitCommitAIGenerating()
			if st.targetTooltip != "" {
				statusTip += " (" + st.targetTooltip + ")"
			}
			ui.Row(c.Key("commit-ai-status")).Grow(1).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Center).
				Role(ui.RoleStatus).Tooltip(statusTip).Children(func() {
				ui.Spinner(c.Key("commit-ai-spinner")).Size(theme.AISpinnerSize, theme.AISpinnerSize).
					TextColor(p.AccentText).Label(locales.GitCommitAIGenerating()).Shrink(0)
				ui.Text(c, locales.GitCommitAIGenerating()).FontSize(theme.FontCaption).
					TextColor(p.Text2).SingleLine().MinWidth(0).Shrink(1)
				if st.targetBrand != nil {
					aiBrandImage(c, p, st.targetBrand, theme.AISpinnerSize)
				}
				if st.targetName != "" {
					ui.Text(c, st.targetName).FontSize(theme.FontCaption).
						TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(2)
				}
			})
			IconButton{
				Icon:  icons.Stop,
				Label: locales.GitCommitAICancel(),
				Size:  Small,
			}.Build(c.Key("commit-ai-stop")).OnClick(w.cancelCommitAIGeneration)
			return
		}
		ui.Spacer(c)
		avail := w.commitAIAvailability()
		tipWrap := ui.Box(c.Key("commit-ai-tip")).Shrink(0)
		if !avail.ok {
			tipWrap.Tooltip(avail.reason)
		}
		tipWrap.Children(func() {
			btn := IconButton{
				Icon:     icons.AIGenerate,
				Label:    locales.GitCommitAIGenerate(),
				Keys:     w.shortcut("git.generateCommitMessage"),
				Size:     Small,
				Disabled: !avail.ok,
			}
			if !avail.ok {
				btn.Tooltip = avail.reason
			}
			btn.Build(c.Key("commit-ai-generate")).OnClick(w.startCommitAIGenerate)
		})
	})
}

func (w *Workbench) commitAIBanner(c *ui.Context, p *theme.Palette) {
	st := &w.git.commitEditor.ai
	sig := ""
	switch {
	case st.hasErrorBanner():
		sig = "err:" + strconv.Itoa(int(st.errKind)) + ":" + strconv.FormatBool(st.errShowProxy) + ":" + strconv.Itoa(len(st.errDetail))
		w.commitAIErrorBanner(c, p, st)
	case st.hasSuccessBanner():
		sig = "ok:" + strconv.FormatBool(st.prevDraft != "") + ":" + strconv.FormatBool(commitAIHasOmissions(st.coverage))
		w.commitAISuccessBanner(c, p, st)
	}
	if sig != st.lastBannerSig {
		st.lastBannerSig = sig
		c.Services().Invalidate()
	}
}

func (w *Workbench) commitAIErrorBanner(c *ui.Context, p *theme.Palette, st *commitAIState) {
	view := commitAIErrorViewFor(st.errKind, st.errDetail, st.errShowProxy)
	if view.headline == "" {
		return
	}
	ui.Column(c.Key("commit-ai-error")).FillWidth().
		Padding(theme.Space6, theme.Space4, theme.Space6, theme.Space10).
		Gap(theme.Space4).AlignItems(ui.Stretch).Radius(theme.RadiusM).
		Background(p.Deleted.Alpha(theme.AIBannerBgAlpha)).
		Border(theme.Hairline, p.Deleted.Alpha(theme.AIBannerBorderAlpha)).
		Role(ui.RoleAlert).Children(func() {
		ui.Row(c).FillWidth().Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Warning).FontSize(theme.AIChipIconSize).Shrink(0).TextColor(p.Deleted)
			ui.Text(c, view.headline).FontSize(theme.FontSmall).TextColor(p.Text).
				Grow(1).Shrink(1).MinWidth(0)
			IconButton{
				Icon:  icons.Close,
				Label: locales.AiDismissBanner(),
				Size:  Compact,
			}.Build(c.Key("commit-ai-err-dismiss")).OnClick(st.clearError)
		})
		if view.detail != "" {
			ui.Text(c.Key("commit-ai-err-detail"), view.detail).FontSize(theme.FontCaption).
				TextColor(p.Text2).Padding(0, theme.Space6, 0, theme.Space20).MinWidth(0)
		}
		if view.showAISettings || view.showRetry || view.showProxySetting {
			ui.Row(c.Key("commit-ai-err-actions")).FillWidth().Wrap().Gap(theme.Space6).
				Padding(theme.Space2, theme.Space6, 0, theme.Space20).Children(func() {
				if view.showRetry {
					textButton(c.Key("commit-ai-retry"), p, locales.ActionRetry(), buttonSmall).
						OnClick(w.runGenerateCommitMessage)
				}
				if view.showAISettings {
					textButton(c.Key("commit-ai-open-settings"), p, locales.GitCommitAIOpenAISettings(), buttonSmall).
						OnClick(w.openAICommitSettings)
				}
				if view.showProxySetting {
					textButton(c.Key("commit-ai-open-proxy"), p, locales.GitCommitAIOpenProxySettings(), buttonSmall).
						OnClick(w.openProxySettings)
				}
			})
		}
	})
}

func (w *Workbench) commitAISuccessBanner(c *ui.Context, p *theme.Palette, st *commitAIState) {
	ui.Column(c.Key("commit-ai-success")).FillWidth().
		Padding(theme.Space6, theme.Space4, theme.Space6, theme.Space10).
		Gap(theme.Space4).AlignItems(ui.Stretch).Radius(theme.RadiusM).
		Background(p.Info.Alpha(theme.AIBannerBgAlpha)).
		Border(theme.Hairline, p.Info.Alpha(theme.AIBannerBorderAlpha)).
		Role(ui.RoleStatus).Children(func() {
		ui.Row(c).FillWidth().Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.AIGenerate).FontSize(theme.AIChipIconSize).Shrink(0).TextColor(p.Info)
			ui.Text(c, locales.GitCommitAIGenerated()).FontSize(theme.FontSmall).TextColor(p.Text).
				Grow(1).Shrink(1).MinWidth(0)
			IconButton{
				Icon:  icons.Close,
				Label: locales.AiDismissBanner(),
				Size:  Compact,
			}.Build(c.Key("commit-ai-ok-dismiss")).OnClick(st.clearSuccess)
		})
		if commitAIHasOmissions(st.coverage) {
			tip := commitAICoverageTooltip(st.coverage)
			ui.Row(c.Key("commit-ai-coverage")).FillWidth().Gap(theme.Space4).AlignItems(ui.Center).
				Padding(0, theme.Space6, 0, theme.Space20).Tooltip(tip).Children(func() {
				ui.Icon(c, icons.Info).FontSize(theme.IconSmall).TextColor(p.Text2).Shrink(0)
				ui.Text(c, locales.GitCommitAIOmitted()).FontSize(theme.FontCaption).
					TextColor(p.Text2).MinWidth(0).Grow(1)
			})
		}
		if st.prevDraft != "" {
			ui.Row(c.Key("commit-ai-restore-row")).FillWidth().
				Padding(theme.Space2, theme.Space6, 0, theme.Space20).Children(func() {
				commitAIRestoreButton(c.Key("commit-ai-restore"), p, locales.GitCommitAIRestore()).
					OnClick(w.restoreCommitAIDraft)
			})
		}
	})
}

func commitAIRestoreButton(c *ui.Context, p *theme.Palette, label string) ui.Element {
	b := ui.ButtonBase(c).Height(theme.ButtonSmallHeight).Padding(0, theme.Space8).Gap(theme.Space4).
		Radius(theme.RadiusS).Border(theme.Hairline, p.Line).Background(p.Elev).
		AlignItems(ui.Center).Label(label).Cursor(ui.CursorPointer)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover.Over(p.Elev))
	}
	b.Children(func() {
		ui.Icon(c, icons.Discard).FontSize(theme.IconSmall).TextColor(p.Text2).Shrink(0)
		ui.Text(c, label).FontSize(theme.FontSmall).FontWeight(theme.WeightMedium).TextColor(p.Text).SingleLine()
	})
	return b
}

func absFloat32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
