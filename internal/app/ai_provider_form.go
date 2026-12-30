package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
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
	aiProviderDefaultOpenAIURL    = "https://api.openai.com/v1"
	aiProviderDefaultAnthropicURL = "https://api.anthropic.com/v1"
	aiProviderIDMaxBaseLen        = 40
)

var aiProviderFormats = [...]string{
	settings.AIProviderFormatChat,
	settings.AIProviderFormatResponses,
	settings.AIProviderFormatAnthropic,
}

var (
	errAIHeaderSyntax    = errors.New("header syntax")
	errAIHeaderName      = errors.New("header name")
	errAIHeaderForbidden = errors.New("header forbidden")
	errAIHeaderValue     = errors.New("header value")
	errAIHeaderDuplicate = errors.New("header duplicate")
)

type aiProviderDraft struct {
	name            string
	format          string
	formatIndex     int
	baseURL         string
	apiKey          string
	clearKey        bool
	model           string
	models          []string
	headers         string
	legacyMaxTokens bool
}

type aiProviderValidation struct {
	provider   settings.AIProvider
	apiKey     string
	nameErr    string
	baseURLErr string
	apiKeyErr  string
	modelErr   string
	headersErr string
}

func (v aiProviderValidation) valid() bool {
	return v.nameErr == "" && v.baseURLErr == "" && v.apiKeyErr == "" && v.modelErr == "" && v.headersErr == ""
}

func aiProviderDefaultURL(format string) string {
	if aiProviderEffectiveFormat(format) == settings.AIProviderFormatAnthropic {
		return aiProviderDefaultAnthropicURL
	}
	return aiProviderDefaultOpenAIURL
}

func aiProviderFormatIndex(format string) int {
	switch aiProviderEffectiveFormat(format) {
	case settings.AIProviderFormatResponses:
		return 1
	case settings.AIProviderFormatAnthropic:
		return 2
	default:
		return 0
	}
}

func newAIProviderDraft(id string, entry settings.AIProvider) *aiProviderDraft {
	entry = entry.Clone()
	format := aiProviderEffectiveFormat(entry.Format)
	name := strings.TrimSpace(entry.Name)
	if name == "" && id != "" {
		name = id
	}
	return &aiProviderDraft{
		name:            name,
		format:          format,
		formatIndex:     aiProviderFormatIndex(format),
		baseURL:         strings.TrimSpace(entry.BaseURL),
		model:           strings.TrimSpace(entry.Model),
		models:          slices.Clone(entry.Models),
		headers:         formatAIProviderHeaders(entry.Headers),
		legacyMaxTokens: entry.LegacyMaxTokens && format == settings.AIProviderFormatChat,
	}
}

func (d *aiProviderDraft) setFormat(next string) bool {
	next = aiProviderEffectiveFormat(next)
	if d.format == next {
		d.formatIndex = aiProviderFormatIndex(next)
		return false
	}
	oldDefault := aiProviderDefaultURL(d.format)
	newDefault := aiProviderDefaultURL(next)
	if strings.TrimSpace(d.baseURL) == oldDefault && newDefault != oldDefault {
		d.baseURL = newDefault
	}
	d.format = next
	d.formatIndex = aiProviderFormatIndex(next)
	return true
}

func (d *aiProviderDraft) setFormatIndex(idx int) bool {
	if idx < 0 || idx >= len(aiProviderFormats) {
		idx = 0
	}
	return d.setFormat(aiProviderFormats[idx])
}

func formatAIProviderHeaders(headers map[string]string) string {
	if len(headers) == 0 {
		return ""
	}
	keys := slices.Sorted(maps.Keys(headers))
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+": "+headers[k])
	}
	return strings.Join(lines, "\n")
}

func parseAIProviderHeaders(raw string) (map[string]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	const tokenChars = "!#$%&'*+-.^_`|~0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	lines := strings.Split(raw, "\n")
	out := make(map[string]string)
	seen := make(map[string]bool)
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.ContainsAny(line, "\r\x00") {
			return nil, errAIHeaderValue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, errAIHeaderSyntax
		}
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if name == "" || strings.Trim(name, tokenChars) != "" {
			return nil, errAIHeaderName
		}
		if strings.EqualFold(name, "Authorization") || strings.EqualFold(name, "X-Api-Key") {
			return nil, errAIHeaderForbidden
		}
		if strings.ContainsAny(value, "\r\n\x00") {
			return nil, errAIHeaderValue
		}
		lower := strings.ToLower(name)
		if seen[lower] {
			return nil, errAIHeaderDuplicate
		}
		seen[lower] = true
		out[name] = value
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func aiProviderHeadersErrorText(err error) string {
	switch {
	case errors.Is(err, errAIHeaderSyntax):
		return locales.AiProviderHeadersSyntaxErr()
	case errors.Is(err, errAIHeaderName):
		return locales.AiProviderHeadersInvalidName()
	case errors.Is(err, errAIHeaderForbidden):
		return locales.AiProviderHeadersForbidden()
	case errors.Is(err, errAIHeaderValue):
		return locales.AiProviderHeadersInvalidValue()
	case errors.Is(err, errAIHeaderDuplicate):
		return locales.AiProviderHeadersDuplicate()
	default:
		return locales.AiProviderHeadersSyntaxErr()
	}
}

func (d *aiProviderDraft) validate() aiProviderValidation {
	var res aiProviderValidation
	name := strings.TrimSpace(d.name)
	if name == "" {
		res.nameErr = locales.AiProviderNameRequired()
	}

	rawURL := strings.TrimSpace(d.baseURL)
	if rawURL == "" {
		res.baseURLErr = locales.AiProviderURLRequired()
	} else {
		u, err := url.Parse(rawURL)
		switch {
		case err != nil || strings.ContainsFunc(rawURL, unicode.IsControl):
			res.baseURLErr = locales.AiProviderURLInvalid()
		case u.User != nil:
			res.baseURLErr = locales.AiProviderURLUserinfo()
		case (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "":
			res.baseURLErr = locales.AiProviderURLInvalid()
		case hasCredentialQueryParam(u):
			res.baseURLErr = locales.AiProviderURLQueryCredential()
		case llm.ValidateBaseURL(rawURL) != nil:
			res.baseURLErr = locales.AiProviderURLInvalid()
		}
	}

	apiKey := strings.TrimSpace(d.apiKey)
	if apiKey != "" {
		if len(apiKey) > llm.MaxAPIKeyBytes || strings.ContainsAny(apiKey, "\r\n\x00") {
			res.apiKeyErr = locales.AiProviderKeyInvalid()
		}
	}
	res.apiKey = apiKey

	model := strings.TrimSpace(d.model)
	if strings.ContainsFunc(model, unicode.IsControl) {
		res.modelErr = locales.AiProviderModelInvalid()
	}

	headers, hdrErr := parseAIProviderHeaders(d.headers)
	if hdrErr != nil {
		res.headersErr = aiProviderHeadersErrorText(hdrErr)
	}

	format := aiProviderEffectiveFormat(d.format)
	models := sanitizeAIProviderModels(d.models)
	prov := settings.AIProvider{
		Name:            name,
		Format:          format,
		BaseURL:         rawURL,
		Model:           model,
		Models:          models,
		Headers:         headers,
		LegacyMaxTokens: d.legacyMaxTokens && format == settings.AIProviderFormatChat,
	}
	if res.valid() {
		if field, err := prov.Validate("probe"); err != nil {
			switch field {
			case "baseUrl":
				res.baseURLErr = locales.AiProviderURLInvalid()
			case "headers":
				res.headersErr = locales.AiProviderHeadersSyntaxErr()
			case "model":
				res.modelErr = locales.AiProviderModelInvalid()
			}
		}
	}
	res.provider = prov
	return res
}

func hasCredentialQueryParam(u *url.URL) bool {
	if u == nil || u.RawQuery == "" {
		return false
	}
	isSensitive := func(name string) bool {
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "api_key", "apikey", "key", "access_token", "token":
			return true
		default:
			return false
		}
	}
	for _, part := range strings.FieldsFunc(u.RawQuery, func(r rune) bool { return r == '&' || r == ';' }) {
		rawKey, _, _ := strings.Cut(part, "=")
		if isSensitive(rawKey) {
			return true
		}
		if decoded, err := url.QueryUnescape(rawKey); err == nil && isSensitive(decoded) {
			return true
		}
	}
	return false
}

func filterLeakedModelIDs(models []string, secret string) []string {
	if len(models) == 0 || secret == "" {
		return models
	}
	exact, lower := secretLeakForms(secret)
	out := make([]string, 0, len(models))
	for _, m := range models {
		if modelContainsSecret(m, exact, lower) {
			continue
		}
		out = append(out, m)
	}
	return out
}

func secretLeakForms(secret string) (exact, lower []string) {
	if secret == "" {
		return nil, nil
	}
	addUnique := func(dst *[]string, s string) {
		if s == "" || slices.Contains(*dst, s) {
			return
		}
		*dst = append(*dst, s)
	}
	addUnique(&exact, secret)
	if encoded, err := json.Marshal(secret); err == nil && len(encoded) >= 2 {
		addUnique(&exact, string(encoded[1:len(encoded)-1]))
	}
	raw := []byte(secret)
	addUnique(&exact, base64.StdEncoding.EncodeToString(raw))
	addUnique(&exact, base64.RawStdEncoding.EncodeToString(raw))
	addUnique(&exact, base64.URLEncoding.EncodeToString(raw))
	addUnique(&exact, base64.RawURLEncoding.EncodeToString(raw))
	addUnique(&lower, strings.ToLower(url.QueryEscape(secret)))
	addUnique(&lower, strings.ToLower(url.PathEscape(secret)))
	return exact, lower
}

func modelContainsSecret(model string, exact, lower []string) bool {
	for _, tok := range exact {
		if strings.Contains(model, tok) {
			return true
		}
	}
	if len(lower) > 0 {
		mLower := strings.ToLower(model)
		for _, tok := range lower {
			if strings.Contains(mLower, tok) {
				return true
			}
		}
	}
	return false
}

func sanitizeAIProviderModels(models []string) []string {
	if len(models) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(models), settings.AIModelsMax))
	seen := make(map[string]bool, len(models))
	for _, m := range models {
		m = strings.TrimSpace(m)
		if m == "" || strings.ContainsRune(m, '\x00') || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
		if len(out) >= settings.AIModelsMax {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func aiProviderSlug(name, baseURL string) string {
	slug := normalizeProviderSlug(name)
	if slug == "" {
		if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && u != nil && u.Hostname() != "" {
			host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "api.")
			slug = normalizeProviderSlug(host)
		}
	}
	if slug == "" {
		slug = "provider"
	}
	return slug
}

func normalizeProviderSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case r == '.' || r == '_' || r == '-':
			if b.Len() > 0 && !prevDash {
				b.WriteRune(r)
				prevDash = r == '-'
			}
		default:
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= aiProviderIDMaxBaseLen {
			break
		}
	}
	return strings.Trim(b.String(), "-._")
}

func generateAIProviderID(name, baseURL string, existing map[string]settings.AIProvider) string {
	base := aiProviderSlug(name, baseURL)
	if _, taken := existing[base]; !taken {
		return base
	}
	for range 32 {
		var buf [2]byte
		if _, err := rand.Read(buf[:]); err == nil {
			cand := base + "-" + hex.EncodeToString(buf[:])
			if _, taken := existing[cand]; !taken {
				return cand
			}
		}
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if _, taken := existing[cand]; !taken {
			return cand
		}
	}
}

func filterAIProviderModels(models []string, query string) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return models
	}
	var prefix, contains []string
	for _, m := range models {
		lower := strings.ToLower(m)
		switch {
		case strings.HasPrefix(lower, q):
			prefix = append(prefix, m)
		case strings.Contains(lower, q):
			contains = append(contains, m)
		}
	}
	return append(prefix, contains...)
}

type aiProviderForm struct {
	dialog           *formDialog
	draft            *aiProviderDraft
	oldID            string
	oldCredentialRef string
	showKey          bool
	advancedOpen     bool
	modelSearch      string

	modelsGen       uint64
	modelsFetching  bool
	modelsCancel    context.CancelFunc
	modelsFetched   bool
	modelsCount     int
	modelsErr       string
	modelsErrDetail string

	testGen       uint64
	testing       bool
	testCancel    context.CancelFunc
	testOK        bool
	testErr       string
	testErrDetail string

	saveGen    uint64
	saveCancel context.CancelFunc
}

func (f *aiProviderForm) hasStoredKey() bool {
	return f.oldID != "" && f.oldCredentialRef != ""
}

func (f *aiProviderForm) hasExternalConflict(providers map[string]settings.AIProvider) bool {
	if f.oldID == "" {
		return false
	}
	cur, exists := providers[f.oldID]
	return !exists || cur.CredentialRef != f.oldCredentialRef
}

func (f *aiProviderForm) cancelModelsFetch() {
	f.modelsGen++
	f.modelsFetching = false
	if f.modelsCancel != nil {
		f.modelsCancel()
		f.modelsCancel = nil
	}
}

func (f *aiProviderForm) clearModelsStatus() {
	f.cancelModelsFetch()
	f.modelsFetched = false
	f.modelsCount = 0
	f.modelsErr = ""
	f.modelsErrDetail = ""
}

func (f *aiProviderForm) cancelTest() {
	f.testGen++
	f.testing = false
	if f.testCancel != nil {
		f.testCancel()
		f.testCancel = nil
	}
}

func (f *aiProviderForm) clearTestStatus() {
	f.cancelTest()
	f.testOK = false
	f.testErr = ""
	f.testErrDetail = ""
}

func (f *aiProviderForm) cancelSave() {
	f.saveGen++
	if f.saveCancel != nil {
		f.saveCancel()
		f.saveCancel = nil
	}
}

func (f *aiProviderForm) cleanup() {
	f.cancelModelsFetch()
	f.cancelTest()
	f.cancelSave()
	f.draft.apiKey = ""
	f.showKey = false
	f.modelSearch = ""
}

func (f *aiProviderForm) onConnectionConfigEdited() {
	f.clearTestStatus()
	f.clearModelsStatus()
	f.dialog.err = ""
}

// openAIProviderForm opens the modal dialog to add a custom API provider (oldID == "")
// or edit an existing one.
func (w *Workbench) openAIProviderForm(oldID string) {
	var entry settings.AIProvider
	if oldID != "" {
		existing, ok := w.set.AIProviders[oldID]
		if !ok {
			return
		}
		entry = existing.Clone()
	}
	draft := newAIProviderDraft(oldID, entry)
	d := &formDialog{
		id:            "ai-provider-form",
		title:         locales.AiProviderAdd(),
		primary:       locales.ActionSave(),
		wide:          true,
		noEnterSubmit: true,
	}
	if oldID != "" {
		d.title = locales.AiProviderEdit(aiProviderDisplayName(oldID, entry))
	}
	f := &aiProviderForm{
		dialog:           d,
		draft:            draft,
		oldID:            oldID,
		oldCredentialRef: entry.CredentialRef,
	}
	d.body = func(c *ui.Context, p *theme.Palette, _ *formDialog) { f.body(c, p, w) }
	d.footerLeft = func(c *ui.Context, p *theme.Palette, _ *formDialog) { f.testBar(c, p, w) }
	d.available = func() bool {
		return draft.validate().valid()
	}
	d.submit = func() {
		f.startSave(w)
	}
	d.cancel = func() {
		f.cleanup()
		if !w.menu.ctx && w.menu.id == "ai-provider-models" {
			w.closePopupMenu()
		}
		if w.aiProviders.activeForm == f {
			w.aiProviders.activeForm = nil
		}
	}
	w.aiProviders.activeForm = f
	w.showForm(d)
}

func (f *aiProviderForm) body(c *ui.Context, p *theme.Palette, w *Workbench) {
	d, draft := f.dialog, f.draft
	v := draft.validate()

	setupDialogScroll(c.Key("ai-provider-form-scroll")).Shrink(1).Gap(theme.Space8).Children(func() {
		lspFormField(c.Key("ai-provider-name-field"), p, locales.AiProviderName(), "", func() {
			d.input(c.Key("ai-provider-name"), p, locales.AiProviderName(), &draft.name, true).
				Placeholder(locales.AiProviderNamePlaceholder()).
				OnChange(func() {
					d.edit(&draft.name)
					d.err = ""
				})
			if v.nameErr != "" && (d.attempted || d.edited[&draft.name]) {
				ui.Text(c, v.nameErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
			}
		})

		lspFormField(c.Key("ai-provider-format-field"), p, locales.AiProviderFormat(), "", func() {
			items := []Pill{
				{Text: locales.AiProviderFormatChat()},
				{Text: locales.AiProviderFormatResponses()},
				{Text: locales.AiProviderFormatAnthropic()},
			}
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				PillsDisabled(c.Key("ai-provider-format"), locales.AiProviderFormat(), &draft.formatIndex, items, d.running).
					Wrap().Shrink(1).MinWidth(0).
					OnChange(func() {
						if draft.setFormatIndex(draft.formatIndex) {
							f.onConnectionConfigEdited()
						}
					})
			})
		})

		lspFormField(c.Key("ai-provider-url-field"), p, locales.AiProviderBaseURL(), "", func() {
			d.input(c.Key("ai-provider-url"), p, locales.AiProviderBaseURL(), &draft.baseURL, false).
				Font(theme.CodeFont).Placeholder(aiProviderDefaultURL(draft.format)).
				OnChange(func() {
					d.edit(&draft.baseURL)
					f.onConnectionConfigEdited()
				})
			if v.baseURLErr != "" && (d.attempted || d.edited[&draft.baseURL]) {
				ui.Text(c, v.baseURLErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
			}
		})

		f.apiKeyField(c, p, v)
		f.modelField(c, p, w, v)
		f.advancedSection(c, p, v)
	})
}

func (f *aiProviderForm) apiKeyField(c *ui.Context, p *theme.Palette, v aiProviderValidation) {
	d, draft := f.dialog, f.draft
	hasStored := f.hasStoredKey()
	placeholder := locales.AiProviderKeyPlaceholder()
	if hasStored && !draft.clearKey {
		placeholder = locales.AiProviderKeyStoredPlaceholder()
	}

	lspFormField(c.Key("ai-provider-key-field"), p, locales.AiProviderAPIKey(), locales.AiProviderKeyHint(), func() {
		ui.Row(c).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
			in := d.input(c.Key("ai-provider-key"), p, locales.AiProviderAPIKey(), &draft.apiKey, false).
				Font(theme.CodeFont).Placeholder(placeholder)
			if !f.showKey {
				in.Password()
			}
			in.OnChange(func() {
				d.edit(&draft.apiKey)
				if strings.TrimSpace(draft.apiKey) != "" {
					draft.clearKey = false
				}
				f.onConnectionConfigEdited()
			})

			eyeIcon, eyeLabel := icons.Eye, locales.AiProviderShowKey()
			if f.showKey {
				eyeIcon, eyeLabel = icons.EyeOff, locales.AiProviderHideKey()
			}
			IconButton{
				Icon:     eyeIcon,
				Label:    eyeLabel,
				Disabled: d.running,
			}.Build(c.Key("ai-provider-key-visibility")).OnClick(func() {
				f.showKey = !f.showKey
			})

			if hasStored && !draft.clearKey {
				setButtonDisabled(
					textButton(c.Key("ai-provider-key-clear"), p, locales.AiProviderClearKey(), buttonSmall).Shrink(0),
					d.running,
				).OnClick(func() {
					draft.clearKey = true
					draft.apiKey = ""
					f.onConnectionConfigEdited()
				})
			}
		})
		if hasStored && draft.clearKey {
			ui.Row(c.Key("ai-provider-key-cleared")).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
				ui.Text(c, locales.AiProviderKeyClearedHint()).FontSize(theme.FontSmall).TextColor(p.Warning).Grow(1).MinWidth(0)
				setButtonDisabled(
					textButton(c.Key("ai-provider-key-undo-clear"), p, locales.AiProviderKeepKey(), buttonSmall).Shrink(0),
					d.running,
				).OnClick(func() {
					draft.clearKey = false
					f.onConnectionConfigEdited()
				})
			})
		}
		if v.apiKeyErr != "" && (d.attempted || d.edited[&draft.apiKey]) {
			ui.Text(c, v.apiKeyErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
		}
	})
}

type aiModelComboboxSpec struct {
	keyPrefix     string
	menuID        string
	value         *string
	inputHandle   *ui.Handle
	brandModel    string
	brandHint     string
	iconSize      float32
	inputBg       ui.Color
	inputBorder   ui.Color
	label         string
	placeholder   string
	disabled      bool
	models        []string
	search        *string
	emptyLabel    string
	onCommit      func(value string, fromPick bool)
	fetchDisabled bool
	fetchTooltip  string
	onFetch       func()
}

func (w *Workbench) aiModelCombobox(c *ui.Context, p *theme.Palette, spec aiModelComboboxSpec) {
	if brand := aibrands.Model(spec.brandModel, spec.brandHint); brand != nil {
		aiBrandImage(c, p, brand, spec.iconSize)
	} else {
		ui.Icon(c, icons.Model).FontSize(spec.iconSize).TextColor(p.Text3).Shrink(0)
	}

	cb := ui.ComboboxBase(c.Key(spec.keyPrefix+"-model"), spec.value)
	in := withEditMenu(c, cb.Input, &w.editMenu)
	if spec.inputHandle != nil {
		in.Bind(spec.inputHandle)
	}
	in.Height(theme.ButtonHeight).MinWidth(0).Grow(1).
		Padding(0, theme.Space8).Radius(theme.RadiusM).Background(spec.inputBg).Border(theme.Hairline, spec.inputBorder).
		Font(theme.CodeFont).FontSize(theme.FontUI).TextColor(p.Text).CaretColor(p.Accent).
		PlaceholderColor(p.Text3).Placeholder(spec.placeholder).
		Label(spec.label).Disabled(spec.disabled)
	menuOpen := !w.menu.ctx && w.menu.id == spec.menuID
	if spec.disabled {
		cb.SetOpen(false)
		if menuOpen {
			w.closePopupMenu()
			menuOpen = false
		}
	} else if menuOpen {
		cb.SetOpen(false)
	}
	if cb.Input.Changed() && !spec.disabled && spec.onCommit != nil {
		spec.onCommit(*spec.value, false)
	}

	if len(spec.models) > 0 {
		toggleBtn := IconButton{
			Icon:     icons.ChevronDown,
			Label:    locales.AiProviderChooseModel(),
			On:       menuOpen,
			Disabled: spec.disabled,
		}.Build(c.Key(spec.keyPrefix + "-model-toggle"))
		if !spec.disabled {
			w.popupMenu(c, p, toggleBtn, popupMenuOptions{
				ID:        spec.menuID,
				At:        ui.AnchorBottomEnd,
				Self:      ui.AnchorTopEnd,
				MarginTop: theme.Space4,
				MinWidth:  theme.FontPickerWidth,
				MaxWidth:  theme.MenuMaxWidth,
				MaxHeight: theme.FontPickerMax,
				OnClose: func() {
					if spec.search != nil {
						*spec.search = ""
					}
				},
			}, func() []menuEntry {
				return aiModelMenuEntries(p, spec)
			})
			cb.Popup(func(panel ui.Element) {
				shown := spec.models
				if cb.Filtering() {
					shown = filterAIProviderModels(spec.models, *spec.value)
				}
				if len(shown) == 0 {
					return
				}
				theme.ShadowPopover.On(panel, p).Margin(theme.Space4, 0, 0, 0).
					Padding(theme.Space4).AlignItems(ui.Stretch).
					Radius(theme.RadiusL).Background(p.Elev).Border(theme.Hairline, p.Line)
				cur := strings.TrimSpace(*spec.value)
				ui.Scroll(c).MaxHeight(theme.DialogListMax).AlignItems(ui.Stretch).Children(func() {
					for _, m := range shown {
						selected := m == cur
						item := cb.Item(m).Height(theme.MenuRowHeight).Padding(0, theme.Space8).Gap(theme.Space6).
							Radius(theme.RadiusS).Cursor(ui.CursorPointer)
						color := p.Text
						switch {
						case selected && item.Highlighted():
							item.Background(p.Hover.Over(p.Select))
							color = p.AccentText
						case selected:
							item.Background(p.Select)
							color = p.AccentText
						case item.Highlighted():
							item.Background(p.Hover)
						}
						item.Children(func() {
							if brand := aibrands.Model(m, ""); brand != nil {
								aiBrandImage(c, p, brand, theme.SwitcherIcon)
							}
							ui.Text(c, m).Font(theme.CodeFont).FontSize(theme.FontUI).TextColor(color).SingleLine().MinWidth(0).Shrink(1)
						})
					}
				})
			})
			if selected, ok := cb.Chosen(); ok && spec.onCommit != nil {
				spec.onCommit(selected, true)
			}
		}
	}

	IconButton{
		Icon:     icons.Refresh,
		Label:    locales.AiProviderFetchModels(),
		Tooltip:  spec.fetchTooltip,
		Disabled: spec.fetchDisabled,
	}.Build(c.Key(spec.keyPrefix + "-fetch-models")).OnClick(spec.onFetch)
}

func aiModelMenuEntries(p *theme.Palette, spec aiModelComboboxSpec) []menuEntry {
	cur := strings.TrimSpace(*spec.value)
	entries := make([]menuEntry, 0, len(spec.models)+3)
	if len(spec.models) > 8 && spec.search != nil {
		entries = append(entries, menuEntry{
			Search: spec.search,
			Label:  locales.AiProviderChooseModel(),
		})
	}
	if spec.emptyLabel != "" {
		entries = append(entries, menuEntry{
			Key:      spec.keyPrefix + "-model-default",
			Label:    spec.emptyLabel,
			Selected: cur == "",
			Checked:  cur == "",
			Do: func() {
				if spec.onCommit != nil {
					spec.onCommit("", true)
				}
			},
		}, menuEntry{Sep: true})
	}
	for _, m := range spec.models {
		modelID := m
		var img ui.ImageSource
		if brand := aibrands.Model(modelID, ""); brand != nil {
			img = brand.For(p.Dark)
		}
		selected := modelID == cur
		entries = append(entries, menuEntry{
			Key:      spec.keyPrefix + "-model-opt-" + modelID,
			Image:    img,
			Label:    modelID,
			Selected: selected,
			Checked:  selected,
			Do: func() {
				if spec.onCommit != nil {
					spec.onCommit(modelID, true)
				}
			},
		})
	}
	return entries
}

type aiModelsStatusSpec struct {
	keyPrefix string
	fetching  bool
	fetched   bool
	count     int
	errShort  string
	errDetail string
	onCancel  func()
}

func aiModelsStatusView(c *ui.Context, p *theme.Palette, spec aiModelsStatusSpec) {
	switch {
	case spec.fetching:
		ui.Row(c.Key(spec.keyPrefix + "-models-status")).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
			ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.AccentText).Shrink(0)
			ui.Text(c, locales.AiProviderFetchingModels()).FontSize(theme.FontSmall).TextColor(p.AccentText).SingleLine().MinWidth(0).Shrink(1)
			IconButton{
				Icon:  icons.Close,
				Label: locales.ActionCancel(),
				Size:  Compact,
			}.Build(c.Key(spec.keyPrefix + "-models-cancel")).OnClick(spec.onCancel)
		})
	case spec.errShort != "":
		full := aiProviderInlineError(spec.errShort, spec.errDetail)
		row := ui.Row(c.Key(spec.keyPrefix + "-models-status")).AlignItems(ui.Center).Gap(theme.Space5).MinWidth(0).Tooltip(full)
		row.Children(func() {
			ui.Box(c).Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).Background(p.Deleted).Shrink(0)
			ui.Text(c, full).FontSize(theme.FontSmall).TextColor(p.Deleted).SingleLine().MinWidth(0).Shrink(1).Role(ui.RoleAlert)
		})
	case spec.fetched:
		msg := locales.AiProviderFetchedModelsEmpty()
		color := p.Text2
		if spec.count > 0 {
			msg = locales.AiProviderFetchedModels(spec.count)
			color = p.Added
		}
		ui.Row(c.Key(spec.keyPrefix + "-models-status")).AlignItems(ui.Center).Gap(theme.Space5).MinWidth(0).Children(func() {
			ui.Box(c).Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).Background(color).Shrink(0)
			ui.Text(c, msg).FontSize(theme.FontSmall).TextColor(color).SingleLine().MinWidth(0).Shrink(1).Role(ui.RoleStatus)
		})
	}
}

func (f *aiProviderForm) modelField(c *ui.Context, p *theme.Palette, w *Workbench, v aiProviderValidation) {
	d, draft := f.dialog, f.draft
	lspFormField(c.Key("ai-provider-model-field"), p, locales.AiProviderModel(), locales.AiProviderModelHint(), func() {
		fetchDisabled := d.running || f.modelsFetching || v.baseURLErr != "" || v.headersErr != "" || v.apiKeyErr != ""
		fetchTip := locales.AiProviderFetchModels()
		if f.modelsFetching {
			fetchTip = locales.AiProviderFetchingModels()
		} else if v.baseURLErr != "" {
			fetchTip = v.baseURLErr
		} else if v.headersErr != "" {
			fetchTip = v.headersErr
		} else if v.apiKeyErr != "" {
			fetchTip = v.apiKeyErr
		}
		ui.Row(c).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
			w.aiModelCombobox(c, p, aiModelComboboxSpec{
				keyPrefix:   "ai-provider",
				menuID:      "ai-provider-models",
				value:       &draft.model,
				brandModel:  draft.model,
				iconSize:    theme.FileIconSize,
				inputBg:     p.Base,
				inputBorder: p.Line,
				label:       locales.AiProviderModel(),
				placeholder: locales.AiProviderModelPlaceholder(),
				disabled:    d.running,
				models:      draft.models,
				search:      &f.modelSearch,
				onCommit: func(val string, fromPick bool) {
					if fromPick {
						draft.model = val
					}
					d.edit(&draft.model)
					f.clearTestStatus()
					d.err = ""
				},
				fetchDisabled: fetchDisabled,
				fetchTooltip:  fetchTip,
				onFetch:       func() { f.startFetchModels(w) },
			})
		})

		if v.modelErr != "" && (d.attempted || d.edited[&draft.model]) {
			ui.Text(c, v.modelErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
		}
		aiModelsStatusView(c, p, aiModelsStatusSpec{
			keyPrefix: "ai-provider",
			fetching:  f.modelsFetching,
			fetched:   f.modelsFetched,
			count:     f.modelsCount,
			errShort:  f.modelsErr,
			errDetail: f.modelsErrDetail,
			onCancel:  f.cancelModelsFetch,
		})
	})
}

func (f *aiProviderForm) advancedSection(c *ui.Context, p *theme.Palette, v aiProviderValidation) {
	d, draft := f.dialog, f.draft
	ui.Column(c.Key("ai-provider-advanced-wrap")).AlignItems(ui.Stretch).Gap(theme.Space6).Children(func() {
		col := ui.CollapsibleBase(c.Key("ai-provider-advanced"), &f.advancedOpen)
		tr := col.Trigger.AlignSelf(ui.Start).AlignItems(ui.Center).
			Padding(theme.Space3, theme.Space8, theme.Space3, theme.Space4).Gap(theme.Space6).
			Radius(theme.RadiusS).Label(locales.AiProviderAdvanced())
		setButtonDisabled(tr, d.running)
		if !d.running && (tr.Hovered() || tr.Pressed()) {
			tr.Background(p.Hover)
		}
		tr.Children(func() {
			chev := icons.ChevronRight
			if f.advancedOpen {
				chev = icons.ChevronDown
			}
			ui.Icon(c, chev).FontSize(theme.PathIconSize).TextColor(p.Text3).Shrink(0)
			ui.Text(c, locales.AiProviderAdvanced()).FontSize(theme.FontSmall).FontWeight(theme.WeightMedium).
				TextColor(p.Text2).SingleLine()
			if !f.advancedOpen && v.headersErr != "" && (d.attempted || d.edited[&draft.headers]) {
				ui.Box(c).Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).Background(p.Deleted).Shrink(0)
			}
		})
		if panel := col.Panel(func() {
			ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space8).Padding(theme.Space4, 0, 0, theme.Space12).Children(func() {
				lspFormField(c.Key("ai-provider-headers-field"), p, locales.AiProviderHeaders(), locales.AiProviderHeadersHint(), func() {
					ta := withEditMenu(c, ui.TextAreaBase(c.Key("ai-provider-headers"), &draft.headers), nil).Height(theme.LSPFormAreaHeight).
						Font(theme.CodeFont).FontSize(theme.FontUI).TextColor(p.Text).CaretColor(p.Accent).
						PlaceholderColor(p.Text3).Placeholder(locales.AiProviderHeadersPlaceholder()).
						Padding(theme.Space6, theme.Space8).Radius(theme.RadiusM).Background(p.Base).
						Border(theme.Hairline, p.Line).Disabled(d.running).Label(locales.AiProviderHeaders())
					ta.OnChange(func() {
						d.edit(&draft.headers)
						f.onConnectionConfigEdited()
					})
					if v.headersErr != "" && (d.attempted || d.edited[&draft.headers]) {
						ui.Text(c, v.headersErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
					}
				})

				if draft.format == settings.AIProviderFormatChat {
					ui.Column(c.Key("ai-provider-legacy-field")).AlignItems(ui.Stretch).Gap(theme.Space2).Children(func() {
						d.check(c.Key("ai-provider-legacy-max-tokens"), p, locales.AiProviderLegacyMaxTokens(), &draft.legacyMaxTokens, false).
							OnClick(func() {
								f.clearTestStatus()
								d.err = ""
							})
						ui.Text(c, locales.AiProviderLegacyMaxTokensHint()).FontSize(theme.FontSmall).TextColor(p.Text3)
					})
				}
			})
		}); panel.Valid() {
			panel.AlignItems(ui.Stretch)
		}
	})
}

func (f *aiProviderForm) testBar(c *ui.Context, p *theme.Palette, w *Workbench) {
	d := f.dialog
	if f.testing {
		textButton(c.Key("ai-provider-test-cancel"), p, locales.AiProviderCancelTest(), buttonNormal).
			Shrink(0).OnClick(f.cancelTest)
		ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.AccentText).Shrink(0)
		ui.Text(c, locales.AiProviderTesting()).FontSize(theme.FontSmall).TextColor(p.AccentText).SingleLine().MinWidth(0).Shrink(1)
		return
	}
	setButtonDisabled(
		textButton(c.Key("ai-provider-test"), p, locales.AiProviderTestConnection(), buttonNormal).Shrink(0),
		d.running,
	).OnClick(func() { f.startTest(w) })

	switch {
	case f.testOK:
		ui.Row(c.Key("ai-provider-test-status")).AlignItems(ui.Center).Gap(theme.Space5).MinWidth(0).Grow(1).Children(func() {
			ui.Box(c).Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).Background(p.Added).Shrink(0)
			ui.Text(c, locales.AiProviderTestSuccess()).FontSize(theme.FontSmall).TextColor(p.Added).SingleLine().MinWidth(0).Shrink(1)
		})
	case f.testErr != "":
		full := aiProviderInlineError(f.testErr, f.testErrDetail)
		row := ui.Row(c.Key("ai-provider-test-status")).AlignItems(ui.Center).Gap(theme.Space5).MinWidth(0).Grow(1)
		row.Tooltip(full)
		row.Children(func() {
			ui.Box(c).Size(theme.BadgeDotSize, theme.BadgeDotSize).Radius(theme.RadiusFull).Background(p.Deleted).Shrink(0)
			ui.Text(c, full).FontSize(theme.FontSmall).TextColor(p.Deleted).SingleLine().MinWidth(0).Shrink(1)
		})
	}
}

func (f *aiProviderForm) resolveRequestAuth(submittedKey string) (directKey string, loadOld bool) {
	if submittedKey != "" {
		return submittedKey, false
	}
	if f.draft.clearKey || !f.hasStoredKey() {
		return "", false
	}
	return "", true
}

// fetchAIProviderModels loads the stored credential when needed, queries
// /models via listFn (or llm.Client.ListModels when nil), filters leaked secret
// forms from returned model IDs, and scrubs any error detail before returning.
func fetchAIProviderModels(
	ctx context.Context,
	prov settings.AIProvider,
	providerID, credRef, directKey string,
	loadStored bool,
	keyStore *lazyAIKeyStore,
	userData string,
	secrets llm.SecretStore,
	proxy *netproxy.Service,
	listFn func(context.Context, settings.AIProvider, string) ([]string, error),
) (models []string, short, detail string, canceled bool, err error) {
	apiKey := directKey
	if loadStored {
		var ks *llm.KeyStore
		ks, err = keyStore.get(userData, secrets)
		if err == nil {
			apiKey, err = ks.Load(ctx, providerID, credRef)
		}
	}
	if err == nil {
		if listFn != nil {
			models, err = listFn(ctx, prov, apiKey)
		} else {
			client := &llm.Client{
				Format:      aiProviderEffectiveFormat(prov.Format),
				BaseURL:     prov.BaseURL,
				APIKey:      apiKey,
				Headers:     maps.Clone(prov.Headers),
				IdleTimeout: aiProviderModelsTimeout,
				Proxy:       proxy,
			}
			models, err = client.ListModels(ctx)
		}
		if err == nil {
			models = sanitizeAIProviderModels(filterLeakedModelIDs(models, apiKey))
		}
	}
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return nil, "", "", true, err
	}
	if err != nil {
		short, detail = aiProviderErrorInfo(err, apiKey)
	}
	return models, short, detail, false, err
}

func (f *aiProviderForm) startFetchModels(w *Workbench) {
	d := f.dialog
	if w.shutDown || d.running || f.modelsFetching {
		return
	}
	v := f.draft.validate()
	if v.baseURLErr != "" || v.headersErr != "" || v.apiKeyErr != "" {
		d.attempted = true
		return
	}
	directKey, loadOld := f.resolveRequestAuth(v.apiKey)
	f.clearModelsStatus()

	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, aiProviderModelsTimeout)
	f.modelsGen++
	gen := f.modelsGen
	f.modelsFetching = true
	f.modelsCancel = cancel

	prov := v.provider.Clone()
	oldID, oldRef := f.oldID, f.oldCredentialRef
	proxy := w.opts.Proxy
	keyStore := &w.aiKeyStore
	userData := w.opts.UserData
	secrets := w.opts.AISecrets
	go func() {
		defer cancel()
		models, short, detail, canceled, err := fetchAIProviderModels(
			ctx, prov, oldID, oldRef, directKey, loadOld, keyStore, userData, secrets, proxy, nil,
		)
		if canceled {
			return
		}
		w.updateLive(func() {
			if w.form != d || f.modelsGen != gen {
				return
			}
			f.modelsFetching = false
			f.modelsCancel = nil
			if err != nil {
				f.modelsFetched = false
				f.modelsErr = short
				f.modelsErrDetail = detail
				return
			}
			f.draft.models = models
			f.modelsFetched = true
			f.modelsCount = len(f.draft.models)
			f.modelsErr = ""
			f.modelsErrDetail = ""
		})
	}()
}

func (f *aiProviderForm) startTest(w *Workbench) {
	d := f.dialog
	if w.shutDown || d.running || f.testing {
		return
	}
	v := f.draft.validate()
	if v.baseURLErr != "" || v.headersErr != "" || v.apiKeyErr != "" || v.modelErr != "" {
		d.attempted = true
		f.clearTestStatus()
		return
	}
	if strings.TrimSpace(v.provider.Model) == "" {
		f.clearTestStatus()
		f.testErr = locales.AiProviderErrModelRequired()
		return
	}
	directKey, loadOld := f.resolveRequestAuth(v.apiKey)
	f.clearTestStatus()

	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, aiProviderTestTimeout)
	f.testGen++
	gen := f.testGen
	f.testing = true
	f.testCancel = cancel

	prov := v.provider.Clone()
	oldID, oldRef := f.oldID, f.oldCredentialRef
	proxy := w.opts.Proxy
	keyStore := &w.aiKeyStore
	userData := w.opts.UserData
	secrets := w.opts.AISecrets
	go func() {
		defer cancel()
		apiKey := directKey
		var err error
		if loadOld {
			var ks *llm.KeyStore
			ks, err = keyStore.get(userData, secrets)
			if err == nil {
				apiKey, err = ks.Load(ctx, oldID, oldRef)
			}
		}
		if err == nil {
			client := &llm.Client{
				Format:          aiProviderEffectiveFormat(prov.Format),
				BaseURL:         prov.BaseURL,
				APIKey:          apiKey,
				Model:           prov.Model,
				Headers:         maps.Clone(prov.Headers),
				LegacyMaxTokens: prov.LegacyMaxTokens,
				IdleTimeout:     aiProviderTestTimeout,
				Proxy:           proxy,
			}
			err = client.Test(ctx)
		}
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			return
		}
		short, detail := "", ""
		if err != nil {
			short, detail = aiProviderErrorInfo(err, apiKey)
		}
		w.updateLive(func() {
			if w.form != d || f.testGen != gen {
				return
			}
			f.testing = false
			f.testCancel = nil
			if err != nil {
				f.testOK = false
				f.testErr = short
				f.testErrDetail = detail
				return
			}
			f.testOK = true
			f.testErr = ""
			f.testErrDetail = ""
		})
	}()
}

func (f *aiProviderForm) startSave(w *Workbench) {
	d := f.dialog
	if w.shutDown || d.running {
		return
	}
	v := f.draft.validate()
	if !v.valid() {
		d.attempted = true
		return
	}
	if f.hasExternalConflict(w.set.AIProviders) {
		d.err = locales.AiProviderModifiedElsewhere()
		return
	}
	if w.opts.UserData == "" {
		d.err = locales.AiProviderSaveFailed(locales.AiProviderErrUserDataUnavailable())
		return
	}

	f.cancelModelsFetch()
	f.cancelTest()

	targetID := f.oldID
	if targetID == "" {
		targetID = generateAIProviderID(v.provider.Name, v.provider.BaseURL, w.set.AIProviders)
	}
	oldRef := f.oldCredentialRef
	clearOld := f.draft.clearKey && v.apiKey == ""
	newKey := []byte(v.apiKey)
	submittedKey := v.apiKey
	baseProv := v.provider.Clone()

	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	saveCtx, saveCancel := context.WithCancel(parent)
	f.saveGen++
	gen := f.saveGen
	f.saveCancel = saveCancel

	d.running = true
	d.err = ""
	d.progress = locales.AiProviderSaving()
	d.cancelRunning = func() {
		f.cancelSave()
	}

	keyStore := &w.aiKeyStore
	userData := w.opts.UserData
	secrets := w.opts.AISecrets
	var saved settings.AIProvider
	w.enqueueSettingsWriteOp(settingsWriteOp{
		run: func(path string) error {
			defer saveCancel()
			defer clear(newKey)
			ks, err := keyStore.get(userData, secrets)
			if err != nil {
				return err
			}
			_, err = ks.ReplaceKey(saveCtx, targetID, oldRef, newKey, clearOld, func(newRef string) error {
				candidate := baseProv.Clone()
				candidate.CredentialRef = newRef
				if err := settings.SaveAIProvider(path, targetID, candidate); err != nil {
					return err
				}
				saved = candidate
				return nil
			})
			return err
		},
		done: func(err error) {
			cleanupWarn := errors.Is(err, llm.ErrKeyCleanupFailed)
			committed := err == nil || cleanupWarn
			if committed {
				if w.set.AIProviders == nil {
					w.set.AIProviders = make(map[string]settings.AIProvider)
				}
				if w.applied.AIProviders == nil {
					w.applied.AIProviders = make(map[string]settings.AIProvider)
				}
				before := w.set.AIProviders[targetID]
				w.set.AIProviders[targetID] = saved.Clone()
				w.applied.AIProviders[targetID] = saved.Clone()
				w.aiChatProviderChanged(targetID, before)
				w.aiProviders.clearTest(targetID)
				w.reconcileAICommitProviderModelsState(w.effectiveAICommitMessage())
				if cleanupWarn {
					w.toast(locales.AiProviderClearKeyCleanupFailed())
				}
			}
			if w.form != d {
				return
			}
			if f.saveGen == gen {
				f.saveCancel = nil
			}
			d.running = false
			d.progress = ""
			d.cancelRunning = nil
			if committed {
				f.cleanup()
				if !w.menu.ctx && w.menu.id == "ai-provider-models" {
					w.closePopupMenu()
				}
				if w.aiProviders.activeForm == f {
					w.aiProviders.activeForm = nil
				}
				w.form = nil
				return
			}
			if errors.Is(err, context.Canceled) {
				return
			}
			short, detail := aiProviderErrorInfo(err, submittedKey)
			d.err = locales.AiProviderSaveFailed(aiProviderInlineError(short, detail))
		},
	})
}
