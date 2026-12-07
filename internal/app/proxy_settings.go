package app

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

type proxyService interface {
	Current() netproxy.Snapshot
	Test(context.Context, netproxy.Draft) (netproxy.ProbeResult, error)
	Save(context.Context, netproxy.Draft) (netproxy.Snapshot, error)
}

var proxyModes = [...]string{
	settings.ProxyModeSystem,
	settings.ProxyModeDirect,
	settings.ProxyModeHTTP,
	settings.ProxyModeSOCKS5,
}

type proxyForm struct {
	modeIndex int
	mode      string
	host      string
	port      string
	auth      bool
	username  string
	password  string
	noProxy   string
	terminal  bool
	testURL   string
}

type proxyAuthIdentity struct {
	valid    bool
	mode     string
	host     string
	port     int
	username string
	rawHost  string
	rawPort  string
}

type proxyStatusKind uint8

const (
	proxyStatusNone proxyStatusKind = iota
	proxyStatusTesting
	proxyStatusTestSuccess
	proxyStatusTestError
	proxyStatusSaving
	proxyStatusSaved
	proxyStatusSaveError
	proxyStatusWarning
	proxyStatusConflict
)

type proxyStatus struct {
	kind proxyStatusKind
	text func() string
}

// proxySettingsState holds the per-window draft, probe, and save lifecycle for
// the Proxy settings form. All fields are mutated only on the main UI thread.
type proxySettingsState struct {
	service proxyService // optional test override; production uses w.opts.Proxy

	initialized    bool
	base           netproxy.Snapshot
	baseForm       proxyForm
	form           proxyForm
	latestRevision uint64
	conflict       bool

	// passwordKeyGen monotonically increments whenever the password input must
	// drop its undo history across all split settings views.
	passwordKeyGen   uint64
	passwordBound    bool
	passwordTouched  bool
	passwordIdentity proxyAuthIdentity

	fieldErrors map[string]bool
	status      proxyStatus

	probeGen    uint64
	probeCancel context.CancelFunc
	probing     bool

	saveGen         uint64
	saving          bool
	pendingSnapshot *netproxy.Snapshot
}

func (w *Workbench) proxySvc() proxyService {
	if w.proxySettings.service != nil {
		return w.proxySettings.service
	}
	if w.opts.Proxy != nil {
		return w.opts.Proxy
	}
	return nil
}

func (w *Workbench) currentProxySnapshot() netproxy.Snapshot {
	if svc := w.proxySvc(); svc != nil {
		return svc.Current()
	}
	cfg := w.set.Proxy
	cfg.NoProxy = slices.Clone(cfg.NoProxy)
	return netproxy.Snapshot{
		Config:   cfg,
		Revision: w.proxyRevision,
	}
}

func (w *Workbench) ensureProxySettingsDraft() {
	s := &w.proxySettings
	if s.initialized {
		return
	}
	s.loadSnapshot(w.currentProxySnapshot())
}

func (s *proxySettingsState) loadSnapshot(snap netproxy.Snapshot) {
	snap.Config.NoProxy = slices.Clone(snap.Config.NoProxy)
	s.initialized = true
	s.base = snap
	s.latestRevision = snap.Revision
	s.conflict = false
	s.form = proxyFormFromConfig(snap.Config)
	s.baseForm = s.form
	// Preserve an invalid disk mode on the baseline so saving can repair it.
	s.baseForm.mode = snap.Config.Mode
	s.clearDraftPassword()
	if s.fieldErrors != nil {
		clear(s.fieldErrors)
	}
	s.status = proxyStatus{}
}

// resetProxySettings discards the proxy draft, clears any in-memory password,
// and invalidates in-flight probe and save callbacks for the closed form.
func (w *Workbench) resetProxySettings() {
	s := &w.proxySettings
	w.cancelProxyProbe()
	s.saveGen++
	s.saving = false
	s.pendingSnapshot = nil
	s.initialized = false
	s.conflict = false
	s.base = netproxy.Snapshot{}
	s.baseForm = proxyForm{}
	s.form = proxyForm{}
	s.latestRevision = 0
	s.clearDraftPassword()
	if s.fieldErrors != nil {
		clear(s.fieldErrors)
	}
	s.status = proxyStatus{}
}

func (s *proxySettingsState) clearDraftPassword() {
	s.form.password = ""
	s.passwordBound = false
	s.passwordTouched = false
	s.passwordIdentity = proxyAuthIdentity{}
	s.passwordKeyGen++
}

func (s *proxySettingsState) currentAuthIdentity() proxyAuthIdentity {
	mode := s.form.mode
	if !isManualProxyMode(mode) {
		return proxyAuthIdentity{mode: mode}
	}
	if port, ok := parseProxyPort(s.form.port); ok {
		if norm, err := settings.NormalizeProxy(settings.ProxyConfig{
			Mode:     mode,
			Host:     s.form.host,
			Port:     port,
			Auth:     true,
			Username: s.form.username,
			TestURL:  "https://github.com",
		}); err == nil {
			return proxyAuthIdentity{
				valid:    true,
				mode:     norm.Mode,
				host:     norm.Host,
				port:     norm.Port,
				username: norm.Username,
			}
		}
	}
	return proxyAuthIdentity{
		mode:     mode,
		rawHost:  strings.TrimSpace(s.form.host),
		rawPort:  strings.TrimSpace(s.form.port),
		username: s.form.username,
	}
}

func (s *proxySettingsState) syncPasswordIdentity() {
	if s.form.password == "" && !s.passwordBound && !s.passwordTouched {
		return
	}
	if !isManualProxyMode(s.form.mode) || !s.form.auth ||
		(!s.passwordBound && !s.passwordTouched) ||
		s.passwordIdentity != s.currentAuthIdentity() {
		s.clearDraftPassword()
	}
}

func (w *Workbench) cancelProxyProbe() {
	s := &w.proxySettings
	s.probeGen++
	if s.probeCancel != nil {
		s.probeCancel()
		s.probeCancel = nil
	}
	s.probing = false
}

func (w *Workbench) onProxySnapshot(snapshot netproxy.Snapshot) {
	w.applyEffectiveProxySnapshot(snapshot)
	s := &w.proxySettings
	if !s.initialized {
		return
	}
	if s.saving {
		cp := snapshot
		cp.Config.NoProxy = slices.Clone(snapshot.Config.NoProxy)
		s.pendingSnapshot = &cp
		return
	}
	if snapshot.Revision <= s.base.Revision {
		return
	}
	w.cancelProxyProbe()
	if !s.dirty() && !s.conflict && s.latestRevision == s.base.Revision {
		s.loadSnapshot(snapshot)
		return
	}
	s.latestRevision = snapshot.Revision
	s.conflict = true
	s.setStatus(proxyStatusConflict, locales.SettingsProxySaveConflict)
}

func (w *Workbench) applyEffectiveProxySnapshot(snapshot netproxy.Snapshot) {
	if snapshot.Revision <= w.proxyRevision {
		return
	}
	w.proxyRevision = snapshot.Revision
	w.set.Proxy = snapshot.Config
	w.onMarkdownImageProxyChanged()
	w.set.Proxy.NoProxy = slices.Clone(snapshot.Config.NoProxy)
	w.applied.Proxy = snapshot.Config
	w.applied.Proxy.NoProxy = slices.Clone(snapshot.Config.NoProxy)
}

func (s *proxySettingsState) setStatus(kind proxyStatusKind, text func() string) {
	s.status = proxyStatus{kind: kind, text: text}
}

func (s *proxySettingsState) clearFieldError(field string) {
	if s.fieldErrors != nil {
		delete(s.fieldErrors, field)
	}
}

func (s *proxySettingsState) setFieldError(field string) {
	if s.fieldErrors == nil {
		s.fieldErrors = make(map[string]bool)
	}
	s.fieldErrors[field] = true
}

func (s *proxySettingsState) hasFieldError(field string) bool {
	return s.fieldErrors != nil && s.fieldErrors[field]
}

func (s *proxySettingsState) dirty() bool {
	if !s.initialized {
		return false
	}
	a, b := s.form, s.baseForm
	if a.mode != b.mode || a.terminal != b.terminal || a.testURL != b.testURL {
		return true
	}
	if a.mode != settings.ProxyModeDirect && a.noProxy != b.noProxy {
		return true
	}
	manualA, manualB := isManualProxyMode(a.mode), isManualProxyMode(b.mode)
	if manualA && (a.host != b.host || a.port != b.port) {
		return true
	}
	authA, authB := manualA && a.auth, manualB && b.auth
	if authA != authB {
		return true
	}
	if authA && (a.username != b.username || a.password != "") {
		return true
	}
	return false
}

func (s *proxySettingsState) hasStoredPassword() bool {
	if !s.initialized {
		return false
	}
	base := s.base.Config
	if !base.Auth || base.CredentialRef == "" {
		return false
	}
	if !isManualProxyMode(s.form.mode) || !s.form.auth {
		return false
	}
	port, ok := parseProxyPort(s.form.port)
	if !ok {
		return false
	}
	candidate, err := settings.NormalizeProxy(settings.ProxyConfig{
		Mode:     s.form.mode,
		Host:     s.form.host,
		Port:     port,
		Auth:     true,
		Username: s.form.username,
		TestURL:  "https://github.com",
	})
	if err != nil {
		return false
	}
	return candidate.Auth &&
		candidate.Mode == base.Mode &&
		candidate.Host == base.Host &&
		candidate.Port == base.Port &&
		candidate.Username == base.Username
}

func (s *proxySettingsState) buildDraft() netproxy.Draft {
	manual := isManualProxyMode(s.form.mode)
	showNoProxy := s.form.mode != settings.ProxyModeDirect

	host := s.base.Config.Host
	port := s.base.Config.Port
	if manual {
		host = s.form.host
		if parsed, ok := parseProxyPort(s.form.port); ok {
			port = parsed
		} else {
			port = 0
		}
	}

	var noProxy []string
	if showNoProxy {
		noProxy = splitNoProxyInput(s.form.noProxy)
	} else {
		noProxy = slices.Clone(s.base.Config.NoProxy)
	}

	cfg := settings.ProxyConfig{
		Mode:     s.form.mode,
		Host:     host,
		Port:     port,
		Auth:     manual && s.form.auth,
		NoProxy:  noProxy,
		TestURL:  s.form.testURL,
		Terminal: s.form.terminal,
	}
	var password []byte
	if cfg.Auth {
		cfg.Username = s.form.username
		if s.form.password != "" && (!s.passwordBound || s.passwordIdentity == s.currentAuthIdentity()) {
			password = []byte(s.form.password)
		}
	}
	return netproxy.Draft{
		Config:       cfg,
		BaseRevision: s.base.Revision,
		Password:     password,
	}
}

func (w *Workbench) onProxyModeChanged() {
	s := &w.proxySettings
	if s.form.modeIndex < 0 || s.form.modeIndex >= len(proxyModes) {
		s.form.modeIndex = 0
	}
	s.form.mode = proxyModes[s.form.modeIndex]
	s.syncPasswordIdentity()
	s.clearFieldError("mode")
	if !isManualProxyMode(s.form.mode) {
		s.clearFieldError("host")
		s.clearFieldError("port")
		s.clearFieldError("username")
		s.clearFieldError("password")
	}
	if s.form.mode == settings.ProxyModeDirect {
		s.clearFieldError("noProxy")
	}
	w.onProxyDraftEdited()
}

func (w *Workbench) onProxyAuthChanged() {
	s := &w.proxySettings
	if !s.form.auth {
		s.clearDraftPassword()
		s.clearFieldError("username")
		s.clearFieldError("password")
	}
	w.onProxyDraftEdited()
}

func (w *Workbench) onProxyFieldEdited(field string) {
	s := &w.proxySettings
	switch field {
	case "password":
		s.passwordTouched = true
		s.passwordIdentity = s.currentAuthIdentity()
		s.passwordBound = s.form.password != ""
	case "host", "port", "username":
		s.syncPasswordIdentity()
	}
	if field != "" {
		s.clearFieldError(field)
	}
	w.onProxyDraftEdited()
}

func (w *Workbench) onProxyDraftEdited() {
	s := &w.proxySettings
	w.cancelProxyProbe()
	if s.conflict {
		s.setStatus(proxyStatusConflict, locales.SettingsProxySaveConflict)
		return
	}
	s.status = proxyStatus{}
}

func (w *Workbench) testProxySettings() {
	w.ensureProxySettingsDraft()
	s := &w.proxySettings
	svc := w.proxySvc()
	if svc == nil || s.probing || s.saving {
		return
	}
	w.cancelProxyProbe()
	if s.fieldErrors != nil {
		clear(s.fieldErrors)
	}
	draft := s.buildDraft()
	s.probeGen++
	gen := s.probeGen
	ctx, cancel := context.WithCancel(w.ctx)
	s.probeCancel = cancel
	s.probing = true
	s.setStatus(proxyStatusTesting, locales.SettingsProxyTesting)
	go func() {
		defer cancel()
		defer clear(draft.Password)
		result, err := svc.Test(ctx, draft)
		if ctx.Err() == context.Canceled && errors.Is(err, context.Canceled) {
			return
		}
		w.updateLive(func() {
			if !s.initialized || s.probeGen != gen {
				return
			}
			s.probing = false
			s.probeCancel = nil
			w.applyProxyProbeResult(result, err)
		})
	}()
}

func (w *Workbench) applyProxyProbeResult(result netproxy.ProbeResult, err error) {
	s := &w.proxySettings
	if err == nil {
		route := result.Route
		code := result.StatusCode
		ms := max(0, int(result.Elapsed.Round(time.Millisecond)/time.Millisecond))
		s.setStatus(proxyStatusTestSuccess, func() string {
			return locales.SettingsProxyTestSucceeded(proxyRouteLabel(route), code, ms)
		})
		return
	}
	if errors.Is(err, context.Canceled) || hasProxyErrorKind(err, netproxy.KindCanceled) {
		if s.conflict {
			s.setStatus(proxyStatusConflict, locales.SettingsProxySaveConflict)
		} else {
			s.status = proxyStatus{}
		}
		return
	}
	var proxyErr *netproxy.Error
	if errors.As(err, &proxyErr) {
		switch proxyErr.Kind {
		case netproxy.KindConfig:
			if w.applyProxyFieldError(proxyErr.Field, proxyStatusTestError) {
				return
			}
			s.setStatus(proxyStatusTestError, locales.SettingsProxyTestFailed)
			return
		case netproxy.KindConflict:
			s.conflict = true
			s.setStatus(proxyStatusConflict, locales.SettingsProxySaveConflict)
			return
		case netproxy.KindCredentialUnavailable:
			s.setStatus(proxyStatusTestError, locales.SettingsProxyCredentialUnavailable)
			return
		case netproxy.KindCredentialMissing:
			s.setStatus(proxyStatusTestError, locales.SettingsProxyCredentialMissing)
			return
		case netproxy.KindTimeout:
			s.setStatus(proxyStatusTestError, locales.SettingsProxyTestTimeout)
			return
		case netproxy.KindAuth:
			s.setStatus(proxyStatusTestError, locales.SettingsProxyTestAuthFailed)
			return
		case netproxy.KindHTTPStatus:
			code := proxyErr.StatusCode
			s.setStatus(proxyStatusTestError, func() string {
				return locales.SettingsProxyTestHTTPStatus(code)
			})
			return
		case netproxy.KindDNS:
			s.setStatus(proxyStatusTestError, locales.SettingsProxyTestDNSFailed)
			return
		case netproxy.KindTCP:
			s.setStatus(proxyStatusTestError, locales.SettingsProxyTestTCPFailed)
			return
		case netproxy.KindTLS:
			s.setStatus(proxyStatusTestError, locales.SettingsProxyTestTLSFailed)
			return
		case netproxy.KindNetwork:
			s.setStatus(proxyStatusTestError, locales.SettingsProxyTestFailed)
			return
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		s.setStatus(proxyStatusTestError, locales.SettingsProxyTestTimeout)
		return
	}
	s.setStatus(proxyStatusTestError, locales.SettingsProxyTestFailed)
}

func (w *Workbench) saveProxySettings() {
	w.ensureProxySettingsDraft()
	s := &w.proxySettings
	svc := w.proxySvc()
	if svc == nil || s.saving || !s.dirty() {
		return
	}
	w.cancelProxyProbe()
	if s.fieldErrors != nil {
		clear(s.fieldErrors)
	}
	draft := s.buildDraft()
	s.saveGen++
	gen := s.saveGen
	s.saving = true
	s.pendingSnapshot = nil
	s.setStatus(proxyStatusSaving, locales.SettingsProxySaving)
	ctx := w.ctx
	go func() {
		defer clear(draft.Password)
		snap, err := svc.Save(ctx, draft)
		w.updateLive(func() {
			if !s.initialized || s.saveGen != gen {
				return
			}
			s.saving = false
			w.applyProxySaveResult(snap, err)
		})
	}()
}

func (w *Workbench) applyProxySaveResult(snap netproxy.Snapshot, err error) {
	s := &w.proxySettings
	pending := s.pendingSnapshot
	s.pendingSnapshot = nil

	committed := err == nil ||
		hasProxyErrorKind(err, netproxy.KindCleanup) ||
		hasProxyErrorKind(err, netproxy.KindCommitWarning)
	if committed {
		effective := snap
		if pending != nil && pending.Revision > effective.Revision {
			effective = *pending
		}
		w.applyEffectiveProxySnapshot(effective)
		s.loadSnapshot(effective)
		if hasProxyErrorKind(err, netproxy.KindCleanup) {
			s.setStatus(proxyStatusWarning, locales.SettingsProxyCredentialCleanupFailed)
		} else {
			s.setStatus(proxyStatusSaved, locales.SettingsProxySaved)
		}
		return
	}

	if pending != nil && pending.Revision > s.base.Revision {
		s.latestRevision = pending.Revision
	}
	if errors.Is(err, context.Canceled) {
		if s.conflict {
			s.setStatus(proxyStatusConflict, locales.SettingsProxySaveConflict)
		} else {
			s.status = proxyStatus{}
		}
		return
	}
	var proxyErr *netproxy.Error
	if errors.As(err, &proxyErr) {
		switch proxyErr.Kind {
		case netproxy.KindConfig:
			if w.applyProxyFieldError(proxyErr.Field, proxyStatusSaveError) {
				return
			}
			s.setStatus(proxyStatusSaveError, locales.SettingsProxySaveFailed)
			return
		case netproxy.KindConflict:
			s.conflict = true
			s.setStatus(proxyStatusConflict, locales.SettingsProxySaveConflict)
			return
		case netproxy.KindCredentialUnavailable:
			s.setStatus(proxyStatusSaveError, locales.SettingsProxyCredentialUnavailable)
			return
		case netproxy.KindCredentialMissing:
			s.setStatus(proxyStatusSaveError, locales.SettingsProxyCredentialMissing)
			return
		case netproxy.KindSave:
			s.setStatus(proxyStatusSaveError, locales.SettingsProxySaveFailed)
			return
		}
	}
	s.setStatus(proxyStatusSaveError, locales.SettingsProxySaveFailed)
}

func (w *Workbench) applyProxyFieldError(field string, fallbackStatus proxyStatusKind) bool {
	msgFn := proxyFieldErrorText(field)
	if msgFn == nil {
		return false
	}
	s := &w.proxySettings
	if proxyFieldVisible(s.form.mode, s.form.auth, field) {
		s.setFieldError(field)
		if s.conflict {
			s.setStatus(proxyStatusConflict, locales.SettingsProxySaveConflict)
		} else {
			s.status = proxyStatus{}
		}
		return true
	}
	s.setStatus(fallbackStatus, msgFn)
	return true
}

func proxyFormFromConfig(cfg settings.ProxyConfig) proxyForm {
	mode := cfg.Mode
	idx := slices.Index(proxyModes[:], mode)
	if idx < 0 {
		idx = 0
		mode = proxyModes[0]
	}
	port := ""
	if cfg.Port != 0 {
		port = strconv.Itoa(cfg.Port)
	}
	return proxyForm{
		modeIndex: idx,
		mode:      mode,
		host:      cfg.Host,
		port:      port,
		auth:      cfg.Auth,
		username:  cfg.Username,
		noProxy:   formatNoProxyInput(cfg.NoProxy),
		terminal:  cfg.Terminal,
		testURL:   cfg.TestURL,
	}
}

func isManualProxyMode(mode string) bool {
	return mode == settings.ProxyModeHTTP || mode == settings.ProxyModeSOCKS5
}

func proxyFieldVisible(mode string, auth bool, field string) bool {
	manual := isManualProxyMode(mode)
	switch field {
	case "mode", "testURL":
		return true
	case "host", "port":
		return manual
	case "username", "password":
		return manual && auth
	case "noProxy":
		return mode != settings.ProxyModeDirect
	default:
		return false
	}
}

func parseProxyPort(raw string) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	for i := range len(trimmed) {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, false
		}
	}
	port, err := strconv.Atoi(trimmed)
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

func splitNoProxyInput(raw string) []string {
	var items []string
	for part := range strings.SplitSeq(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			items = append(items, part)
		}
	}
	if items == nil {
		return []string{}
	}
	return items
}

func formatNoProxyInput(items []string) string {
	return strings.Join(items, ",")
}

func proxyRouteLabel(route netproxy.Route) string {
	switch route {
	case netproxy.RouteBypass:
		return locales.SettingsProxyRouteBypass()
	case netproxy.RouteSystem:
		return locales.SettingsProxyRouteSystem()
	case netproxy.RouteManual:
		return locales.SettingsProxyRouteManual()
	default:
		return locales.SettingsProxyRouteDirect()
	}
}

func proxyFieldErrorText(field string) func() string {
	switch field {
	case "mode":
		return locales.SettingsProxyInvalidMode
	case "host":
		return locales.SettingsProxyInvalidHost
	case "port":
		return locales.SettingsProxyInvalidPort
	case "username":
		return locales.SettingsProxyInvalidUsername
	case "password":
		return locales.SettingsProxyInvalidPassword
	case "noProxy":
		return locales.SettingsProxyInvalidNoProxy
	case "testURL":
		return locales.SettingsProxyInvalidTestURL
	default:
		return nil
	}
}

func hasProxyErrorKind(err error, kind string) bool {
	if err == nil {
		return false
	}
	var target *netproxy.Error
	if errors.As(err, &target) && target.Kind == kind {
		return true
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		for _, sub := range multi.Unwrap() {
			if hasProxyErrorKind(sub, kind) {
				return true
			}
		}
	} else if wrapped := errors.Unwrap(err); wrapped != nil {
		return hasProxyErrorKind(wrapped, kind)
	}
	return false
}

func proxySettingsMatch(matches func(...string) bool) bool {
	return matches(
		locales.SettingsCatProxy(),
		locales.SettingsProxyNetwork(),
		locales.SettingsProxyMode(),
		locales.SettingsProxyModeSystem(),
		locales.SettingsProxyModeDirect(),
		locales.SettingsProxyModeHTTP(),
		locales.SettingsProxyModeSOCKS5(),
		locales.SettingsProxyHost(),
		locales.SettingsProxyPort(),
		locales.SettingsProxyAuth(),
		locales.SettingsProxyUsername(),
		locales.SettingsProxyPassword(),
		locales.SettingsProxyNoProxy(),
		locales.SettingsProxyApplyToTerminal(),
		locales.SettingsProxyTestURL(),
	)
}
