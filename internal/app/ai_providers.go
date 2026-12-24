package app

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/aibrands"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	aiProviderTestTimeout   = 30 * time.Second
	aiProviderModelsTimeout = 30 * time.Second
	aiProviderErrorMaxRunes = 300
)

type aiProvidersState struct {
	nextTestSeq uint64
	tests       map[string]*aiProviderTestState
	deleting    map[string]bool
	activeForm  *aiProviderForm
}

type aiProviderTestState struct {
	seq       uint64
	configKey string
	running   bool
	cancel    context.CancelFunc
	ok        bool
	errShort  string
	errDetail string
}

type aiProviderEntry struct {
	id       string
	provider settings.AIProvider
}

func (s *aiProvidersState) clearTest(id string) {
	test := s.tests[id]
	if test == nil {
		return
	}
	test.running = false
	if test.cancel != nil {
		test.cancel()
		test.cancel = nil
	}
	delete(s.tests, id)
}

func (s *aiProvidersState) clearTestIfSeq(id string, seq uint64) {
	if test := s.tests[id]; test != nil && test.seq == seq {
		s.clearTest(id)
	}
}

func (s *aiProvidersState) pruneTestsForSettings(providers map[string]settings.AIProvider) {
	for id, test := range s.tests {
		prov, ok := providers[id]
		if !ok || test.configKey != aiProviderConfigKey(prov) {
			s.clearTest(id)
		}
	}
}

func (s *aiProvidersState) beginTest(id string, prov settings.AIProvider, cancel context.CancelFunc) uint64 {
	if s.tests == nil {
		s.tests = make(map[string]*aiProviderTestState)
	}
	if prev := s.tests[id]; prev != nil && prev.cancel != nil {
		prev.cancel()
	}
	s.nextTestSeq++
	test := &aiProviderTestState{
		seq:       s.nextTestSeq,
		configKey: aiProviderConfigKey(prov),
		running:   true,
		cancel:    cancel,
	}
	s.tests[id] = test
	return test.seq
}

func (s *aiProvidersState) applyTestResult(id string, seq uint64, errShort, errDetail string, ok bool) bool {
	test := s.tests[id]
	if test == nil || !test.running || test.seq != seq {
		return false
	}
	test.running = false
	test.cancel = nil
	test.ok = ok
	test.errShort = errShort
	test.errDetail = errDetail
	return true
}

func (w *Workbench) stopAIProviders() {
	for id := range w.aiProviders.tests {
		w.aiProviders.clearTest(id)
	}
	if w.aiProviders.activeForm != nil {
		w.aiProviders.activeForm.cleanup()
		w.aiProviders.activeForm = nil
	}
}

func aiProviderConfigKey(prov settings.AIProvider) string {
	var b strings.Builder
	b.WriteString(aiProviderEffectiveFormat(prov.Format))
	b.WriteByte(0)
	b.WriteString(prov.BaseURL)
	b.WriteByte(0)
	b.WriteString(prov.Model)
	b.WriteByte(0)
	b.WriteString(prov.CredentialRef)
	b.WriteByte(0)
	if prov.LegacyMaxTokens {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	for _, k := range slices.Sorted(maps.Keys(prov.Headers)) {
		b.WriteByte(0)
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(prov.Headers[k])
	}
	return b.String()
}

func aiProviderEffectiveFormat(format string) string {
	switch format {
	case settings.AIProviderFormatResponses:
		return settings.AIProviderFormatResponses
	case settings.AIProviderFormatAnthropic:
		return settings.AIProviderFormatAnthropic
	default:
		return settings.AIProviderFormatChat
	}
}

func aiProviderFormatLabel(format string) string {
	switch aiProviderEffectiveFormat(format) {
	case settings.AIProviderFormatResponses:
		return locales.AiProviderFormatResponses()
	case settings.AIProviderFormatAnthropic:
		return locales.AiProviderFormatAnthropic()
	default:
		return locales.AiProviderFormatChat()
	}
}

func aiProviderDisplayName(id string, prov settings.AIProvider) string {
	if name := strings.TrimSpace(prov.Name); name != "" {
		return name
	}
	return id
}

func aiProviderHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err == nil && u != nil && u.Host != "" {
		return u.Host
	}
	return strings.TrimSpace(rawURL)
}

func aiProviderBrand(prov settings.AIProvider) *aibrands.Icon {
	if icon := aibrands.Model(prov.Model, prov.Name); icon != nil {
		return icon
	}
	return aibrands.Provider(prov.BaseURL, prov.Name)
}

func sortedAIProviders(providers map[string]settings.AIProvider) []aiProviderEntry {
	out := make([]aiProviderEntry, 0, len(providers))
	for id, prov := range providers {
		out = append(out, aiProviderEntry{id: id, provider: prov})
	}
	slices.SortFunc(out, func(a, b aiProviderEntry) int {
		na := strings.ToLower(aiProviderDisplayName(a.id, a.provider))
		nb := strings.ToLower(aiProviderDisplayName(b.id, b.provider))
		if c := strings.Compare(na, nb); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

func aiProvidersMatch(providers map[string]settings.AIProvider, matches func(...string) bool) bool {
	if matches("openai", "anthropic", "api", "provider", "llm", "model") {
		return true
	}
	for id, prov := range providers {
		if matches(id, prov.Name, prov.BaseURL, prov.Model, prov.Format, aiProviderFormatLabel(prov.Format)) {
			return true
		}
		if matches(prov.Models...) {
			return true
		}
	}
	return false
}

func (w *Workbench) aiProvidersHeaderActions(c *ui.Context) {
	IconButton{
		Icon:  icons.Add,
		Label: locales.AiProviderAdd(),
	}.Build(c.Key("ai-providers-add")).OnClick(func() { w.openAIProviderForm("") })
}

func (w *Workbench) aiProvidersControl(c *ui.Context, p *theme.Palette) {
	list := sortedAIProviders(w.set.AIProviders)
	ui.Column(c).AlignItems(ui.Stretch).Background(p.InsetFill()).Border(theme.Hairline, p.Line).
		Radius(theme.RadiusM).Clip().Children(func() {
		if len(list) == 0 {
			ui.Row(c.Key("ai-providers-empty")).AlignItems(ui.Center).Gap(theme.Space12).
				Padding(theme.Space12).Children(func() {
				ui.Text(c, locales.AiProviderEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3).Grow(1).MinWidth(0)
				textButton(c.Key("ai-providers-empty-add"), p, locales.AiProviderAdd(), buttonNormal).
					Shrink(0).OnClick(func() { w.openAIProviderForm("") })
			})
			return
		}
		for i, entry := range list {
			if i > 0 {
				ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0)
			}
			w.aiProviderRow(c, p, entry.id, entry.provider)
		}
	})
}

func (w *Workbench) aiProviderRow(c *ui.Context, p *theme.Palette, id string, prov settings.AIProvider) {
	key := "ai-provider-" + id
	name := aiProviderDisplayName(id, prov)
	deleting := w.aiProviders.deleting[id]
	test := w.aiProviders.tests[id]
	if test != nil && !test.running && test.configKey != aiProviderConfigKey(prov) {
		test = nil
	}
	testing := test != nil && test.running

	rowBox := ui.Row(c.Key(key + "-row")).AlignItems(ui.Stretch)
	if !deleting {
		rowBox.Cursor(ui.CursorPointer)
	}
	rowBox.Children(func() {
		rowBtn := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).Justify(ui.Start).Gap(theme.Space10).
			AlignItems(ui.Center).Padding(theme.Space8, theme.Space8, theme.Space8, theme.Space12).
			Clip().Role(ui.RoleButton).Label(locales.AiProviderEdit(name))
		setButtonDisabled(rowBtn, deleting).DimDisabled(false)
		rowBtn.Children(func() {
			if brand := aiProviderBrand(prov); brand != nil {
				aiBrandImage(c, p, brand, theme.FileIconSize)
			} else {
				ui.Icon(c, icons.Globe).FontSize(theme.FileIconSize).TextColor(p.Text2).Shrink(0)
			}
			aiProviderSummary(c.Key("summary"), p, id, prov)
			if test != nil {
				aiProviderStatusView(c, p, key, test)
			}
		})
		rowBtn.OnClick(func() { w.openAIProviderForm(id) })

		var moreBtn ui.Element
		controls := ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(theme.Space6).
			Padding(0, theme.Space12, 0, 0)
		controls.Children(func() {
			moreBtn = IconButton{
				Icon:     icons.More,
				Label:    locales.ActionMore(),
				Disabled: deleting,
			}.Build(c.Key(key + "-more"))
			w.popupMenu(c, p, moreBtn, popupMenuOptions{
				ID:        w.settingsMenuID("ai-provider:" + id),
				At:        ui.AnchorBottomEnd,
				Self:      ui.AnchorTopEnd,
				MarginTop: theme.Space4,
			}, func() []menuEntry {
				return w.aiProviderMenuEntries(id, prov, deleting, testing)
			})
		})

		hovered := !deleting && (rowBox.Hovered() || controls.Hovered() || rowBtn.Hovered() || rowBtn.Pressed() ||
			moreBtn.Hovered() || moreBtn.Pressed())
		if hovered {
			rowBox.Background(p.Hover)
		}
	})
}

func aiProviderSummary(c *ui.Context, p *theme.Palette, id string, prov settings.AIProvider) {
	name := aiProviderDisplayName(id, prov)
	formatLabel := aiProviderFormatLabel(prov.Format)
	modelText := strings.TrimSpace(prov.Model)
	hostText := aiProviderHost(prov.BaseURL)
	keyText := locales.AiProviderKeyNone()
	if prov.CredentialRef != "" {
		keyText = locales.AiProviderKeySaved()
	}

	ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Clip().Children(func() {
		ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).MinWidth(0).Children(func() {
			ui.Text(c, name).FontSize(theme.FontUI).FontWeight(theme.WeightMedium).
				TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1)
			ui.Text(c, formatLabel).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
		})
		meta := ui.Row(c).Gap(theme.Space4).AlignItems(ui.Center).MinWidth(0)
		if tip := aiProviderMetaTooltip(id, prov); tip != "" {
			meta.Tooltip(tip)
		}
		meta.Children(func() {
			if modelText != "" {
				ui.Text(c, modelText).Font(theme.CodeFont).FontSize(theme.FontSmall).
					TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
			} else {
				ui.Text(c, locales.AiProviderNoModel()).FontSize(theme.FontSmall).
					TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
			}
			if hostText != "" {
				ui.Text(c, "·").FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
				ui.Text(c, hostText).Font(theme.CodeFont).FontSize(theme.FontSmall).
					TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
			}
			ui.Text(c, "·").FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
			ui.Text(c, keyText).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
		})
	})
}

func aiProviderSafeURL(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil || u == nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	clean := url.URL{
		Scheme: u.Scheme,
		Host:   u.Host,
		Path:   u.Path,
	}
	return clean.String()
}

func aiProviderMetaTooltip(id string, prov settings.AIProvider) string {
	var parts []string
	if id != "" {
		parts = append(parts, locales.AiProviderTipID(id))
	}
	if u := aiProviderSafeURL(prov.BaseURL); u != "" {
		parts = append(parts, locales.AiProviderTipURL(u))
	}
	return strings.Join(parts, "\n")
}

func aiProviderStatusView(c *ui.Context, p *theme.Palette, key string, test *aiProviderTestState) {
	var (
		color   ui.Color
		text    string
		tooltip string
		spinner bool
	)
	switch {
	case test.running:
		color = p.AccentText
		text = locales.AiProviderTesting()
		tooltip = text
		spinner = true
	case test.ok:
		color = p.Added
		text = locales.AiProviderTestSuccess()
		tooltip = text
	case test.errShort != "":
		color = p.Deleted
		text = locales.AiProviderTestFailed()
		tooltip = test.errShort
		if test.errDetail != "" && test.errDetail != test.errShort {
			tooltip = test.errShort + "\n" + test.errDetail
		}
	default:
		return
	}

	row := ui.Row(c.Key(key + "-status")).MinWidth(0).MaxWidthPercent(theme.AIAgentStatusMaxPercent).
		Shrink(1).AlignItems(ui.Center).Gap(theme.Space5)
	if tooltip != "" {
		row.Tooltip(tooltip)
	}
	row.Children(func() {
		if spinner {
			ui.Spinner(c).FontSize(theme.IconSmall).TextColor(color).Shrink(0)
		} else {
			ui.Box(c).Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).
				Background(color).Shrink(0)
		}
		ui.Text(c, text).FontSize(theme.FontSmall).TextColor(color).SingleLine().MinWidth(0).Shrink(1)
	})
}

func (w *Workbench) aiProviderMenuEntries(id string, prov settings.AIProvider, deleting, testing bool) []menuEntry {
	key := "ai-provider-" + id
	name := aiProviderDisplayName(id, prov)
	return []menuEntry{
		{
			Key:      key + "-test",
			Icon:     icons.Play,
			Label:    locales.AiProviderTestConnection(),
			Disabled: deleting || testing,
			Do:       func() { w.startAIProviderRowTest(id, prov) },
		},
		{
			Key:      key + "-edit",
			Icon:     icons.Edit,
			Label:    locales.LspServerMenuEdit(),
			Disabled: deleting,
			Do:       func() { w.openAIProviderForm(id) },
		},
		{Sep: true},
		{
			Key:      key + "-delete",
			Icon:     icons.Delete,
			Label:    locales.ActionDelete(),
			Danger:   true,
			Disabled: deleting,
			Do:       func() { w.confirmDeleteAIProvider(id, name) },
		},
	}
}

func (w *Workbench) startAIProviderRowTest(id string, prov settings.AIProvider) {
	if w.shutDown || w.aiProviders.deleting[id] {
		return
	}
	if existing := w.aiProviders.tests[id]; existing != nil && existing.running {
		return
	}
	copied := prov.Clone()
	if strings.TrimSpace(copied.Model) == "" {
		seq := w.aiProviders.beginTest(id, copied, nil)
		w.aiProviders.applyTestResult(id, seq, locales.AiProviderErrModelRequired(), "", false)
		return
	}
	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, aiProviderTestTimeout)
	seq := w.aiProviders.beginTest(id, copied, cancel)
	proxy := w.opts.Proxy
	keyStore := &w.aiKeyStore
	userData := w.opts.UserData
	secrets := w.opts.AISecrets
	go func() {
		defer cancel()
		var (
			apiKey string
			err    error
		)
		if copied.CredentialRef != "" {
			var ks *llm.KeyStore
			ks, err = keyStore.get(userData, secrets)
			if err == nil {
				apiKey, err = ks.Load(ctx, id, copied.CredentialRef)
			}
		}
		if err == nil {
			client := &llm.Client{
				Format:          aiProviderEffectiveFormat(copied.Format),
				BaseURL:         copied.BaseURL,
				APIKey:          apiKey,
				Model:           copied.Model,
				Headers:         maps.Clone(copied.Headers),
				LegacyMaxTokens: copied.LegacyMaxTokens,
				IdleTimeout:     aiProviderTestTimeout,
				Proxy:           proxy,
			}
			err = client.Test(ctx)
		}
		if errors.Is(err, context.Canceled) && (parent.Err() != nil || ctx.Err() != nil) {
			w.updateLive(func() {
				w.aiProviders.clearTestIfSeq(id, seq)
			})
			return
		}
		short, detail := "", ""
		if err != nil {
			short, detail = aiProviderErrorInfo(err, apiKey)
		}
		w.updateLive(func() {
			w.aiProviders.applyTestResult(id, seq, short, detail, err == nil)
		})
	}()
}

func (w *Workbench) confirmDeleteAIProvider(id, name string) {
	w.ask = &askRequest{
		title:   locales.AiProviderDeleteConfirm(name),
		body:    locales.AiProviderDeleteConfirmBody(),
		confirm: locales.ActionDelete(),
		danger:  true,
		open:    true,
		do:      func() { w.deleteAIProvider(id) },
	}
}

func (w *Workbench) deleteAIProvider(id string) {
	if w.shutDown || w.aiProviders.deleting[id] {
		return
	}
	prov, exists := w.set.AIProviders[id]
	if !exists {
		return
	}
	if w.opts.UserData == "" {
		w.toast(locales.AiProviderDeleteFailed(locales.AiProviderErrUserDataUnavailable()))
		return
	}
	if w.aiProviders.deleting == nil {
		w.aiProviders.deleting = make(map[string]bool)
	}
	w.aiProviders.deleting[id] = true
	w.aiProviders.clearTest(id)
	oldRef := prov.CredentialRef
	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	keyStore := &w.aiKeyStore
	userData := w.opts.UserData
	secrets := w.opts.AISecrets
	w.enqueueSettingsWriteOp(settingsWriteOp{
		run: func(path string) error {
			ks, err := keyStore.get(userData, secrets)
			if err != nil {
				return err
			}
			return ks.DeleteWithCommit(parent, id, oldRef, func() error {
				return settings.RemoveAIProvider(path, id)
			})
		},
		done: func(err error) {
			delete(w.aiProviders.deleting, id)
			cleanupWarn := errors.Is(err, llm.ErrKeyCleanupFailed)
			if err != nil && !cleanupWarn {
				short, _ := aiProviderErrorInfo(err, "")
				w.toast(locales.AiProviderDeleteFailed(short))
				return
			}
			delete(w.set.AIProviders, id)
			delete(w.applied.AIProviders, id)
			w.aiChatProviderChanged(id, prov)
			w.aiProviders.clearTest(id)
			w.reconcileAICommitProviderModelsState(w.effectiveAICommitMessage())
			if cleanupWarn {
				w.toast(locales.AiProviderDeleteKeyCleanupFailed())
			}
		},
	})
}

func aiProviderErrorInfo(err error, secret string) (short, detail string) {
	if err == nil {
		return "", ""
	}
	var apiErr *llm.APIError
	if errors.As(err, &apiErr) && apiErr != nil {
		detail = scrubProviderText(apiErr.Message, secret)
		switch {
		case apiErr.Status == 401 || apiErr.Status == 403:
			return locales.AiProviderErrAuth(apiErr.Status), detail
		case apiErr.Status != 0:
			return locales.AiProviderErrHTTP(apiErr.Status), detail
		default:
			return locales.AiProviderErrServer(), detail
		}
	}
	var proxyErr *netproxy.Error
	if errors.As(err, &proxyErr) && proxyErr != nil {
		switch proxyErr.Kind {
		case netproxy.KindCredentialMissing:
			return locales.SettingsProxyCredentialMissing(), ""
		case netproxy.KindCredentialUnavailable:
			return locales.SettingsProxyCredentialUnavailable(), ""
		case netproxy.KindAuth:
			return locales.SettingsProxyTestAuthFailed(), ""
		default:
			return locales.AiProviderErrProxy(), scrubProviderText(proxyErr.Error(), secret)
		}
	}
	switch {
	case errors.Is(err, llm.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return locales.AiProviderErrTimeout(), ""
	case errors.Is(err, llm.ErrSecretNotFound):
		return locales.AiProviderErrSecretNotFound(), ""
	case errors.Is(err, llm.ErrKeyStoreUnavailable):
		return locales.AiProviderErrKeyStoreUnavailable(), ""
	case errors.Is(err, fs.ErrInvalid):
		return locales.AiProviderErrUserDataUnavailable(), ""
	case errors.Is(err, llm.ErrBaseURL):
		return locales.AiProviderURLInvalid(), ""
	case errors.Is(err, llm.ErrModelRequired):
		return locales.AiProviderErrModelRequired(), ""
	case errors.Is(err, llm.ErrProtocol), errors.Is(err, llm.ErrIncompleteResponse),
		errors.Is(err, llm.ErrEmptyText), errors.Is(err, llm.ErrResponseTooLarge),
		errors.Is(err, llm.ErrRefused):
		return locales.AiProviderErrProtocol(), scrubProviderText(err.Error(), secret)
	default:
		return locales.AiProviderErrNetwork(), scrubProviderText(err.Error(), secret)
	}
}

func aiProviderInlineError(short, detail string) string {
	if detail == "" || detail == short {
		return short
	}
	return short + ": " + detail
}

func scrubProviderText(msg, secret string) string {
	if msg == "" {
		return ""
	}
	if secret != "" {
		exact, lower := secretLeakForms(secret)
		if len(exact) > 0 {
			slices.SortFunc(exact, func(a, b string) int { return len(b) - len(a) })
			pairs := make([]string, 0, len(exact)*2)
			for _, f := range exact {
				pairs = append(pairs, f, "[redacted]")
			}
			msg = strings.NewReplacer(pairs...).Replace(msg)
		}
		if len(lower) > 0 {
			slices.SortFunc(lower, func(a, b string) int { return len(b) - len(a) })
			for _, f := range lower {
				msg = replaceASCIIFold(msg, f, "[redacted]")
			}
		}
	}
	normalized := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, msg)
	cleaned := strings.Join(strings.Fields(normalized), " ")
	count := 0
	for offset := range cleaned {
		if count == aiProviderErrorMaxRunes {
			return cleaned[:offset]
		}
		count++
	}
	return cleaned
}

// replaceASCIIFold replaces every ASCII case-insensitive occurrence of
// lowerNeedle (which must be lowercase ASCII, as URL escapes are) in s with
// repl without disturbing non-ASCII UTF-8 bytes.
func replaceASCIIFold(s, lowerNeedle, repl string) string {
	if s == "" || lowerNeedle == "" {
		return s
	}
	buf := []byte(s)
	for i, b := range buf {
		if b >= 'A' && b <= 'Z' {
			buf[i] = b + ('a' - 'A')
		}
	}
	folded := string(buf)
	idx := strings.Index(folded, lowerNeedle)
	if idx < 0 {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	pos := 0
	for idx >= 0 {
		out.WriteString(s[pos : pos+idx])
		out.WriteString(repl)
		pos += idx + len(lowerNeedle)
		idx = strings.Index(folded[pos:], lowerNeedle)
	}
	out.WriteString(s[pos:])
	return out.String()
}
