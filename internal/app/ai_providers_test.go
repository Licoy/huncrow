package app

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

type fakeSecretStore struct {
	mu        sync.Mutex
	items     map[string][]byte
	calls     int
	deleteErr error
}

func (s *fakeSecretStore) Get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	v, ok := s.items[key]
	if !ok {
		return nil, llm.ErrSecretNotFound
	}
	return slices.Clone(v), nil
}

func (s *fakeSecretStore) Set(key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.items == nil {
		s.items = make(map[string][]byte)
	}
	s.items[key] = slices.Clone(value)
	return nil
}

func (s *fakeSecretStore) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.deleteErr != nil {
		return s.deleteErr
	}
	delete(s.items, key)
	return nil
}

func (s *fakeSecretStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.items)
}

func (s *fakeSecretStore) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func TestAIProviderHeadersParse(t *testing.T) {
	if h, err := parseAIProviderHeaders("  \n\t\n "); err != nil || h != nil {
		t.Fatalf("blank headers = (%v, %v), want (nil, nil)", h, err)
	}

	raw := "X-Org: acme\nX-Endpoint: https://example.com:8443/path\r\n\nX-Empty:\n"
	got, err := parseAIProviderHeaders(raw)
	if err != nil {
		t.Fatalf("parseAIProviderHeaders(valid): %v", err)
	}
	want := map[string]string{
		"X-Org":      "acme",
		"X-Endpoint": "https://example.com:8443/path",
		"X-Empty":    "",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("headers = %v, want %v", got, want)
	}

	formatted := formatAIProviderHeaders(got)
	roundTrip, err := parseAIProviderHeaders(formatted)
	if err != nil || !maps.Equal(roundTrip, want) {
		t.Fatalf("roundTrip(%q) = (%v, %v), want %v", formatted, roundTrip, err, want)
	}

	badCases := []struct {
		name string
		raw  string
		want error
	}{
		{"missing colon", "X-Only-Name", errAIHeaderSyntax},
		{"empty name", ": value", errAIHeaderName},
		{"space in name", "Bad Header: ok", errAIHeaderName},
		{"forbidden Authorization", "Authorization: Bearer secret", errAIHeaderForbidden},
		{"forbidden authorization lowercase", "authorization: Bearer secret", errAIHeaderForbidden},
		{"forbidden X-Api-Key", "X-Api-Key: sk-123", errAIHeaderForbidden},
		{"forbidden x-api-key", "x-api-key: sk-123", errAIHeaderForbidden},
		{"nul in value", "X-Test: foo\x00bar", errAIHeaderValue},
		{"cr in value", "X-Test: foo\rbar", errAIHeaderValue},
		{"duplicate case-insensitive", "X-Org: one\nx-org: two", errAIHeaderDuplicate},
	}
	for _, tc := range badCases {
		_, err := parseAIProviderHeaders(tc.raw)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: parseAIProviderHeaders(%q) err = %v, want %v", tc.name, tc.raw, err, tc.want)
		}
	}

	models := []string{"gpt-4o-mini", "claude-3-5-sonnet", "my-gpt-custom", "gpt-4.1"}
	gotModels := filterAIProviderModels(models, "gpt")
	wantModels := []string{"gpt-4o-mini", "gpt-4.1", "my-gpt-custom"}
	if !slices.Equal(gotModels, wantModels) {
		t.Errorf("filterAIProviderModels = %v, want %v", gotModels, wantModels)
	}
}

func TestAIProviderIDGen(t *testing.T) {
	if got := generateAIProviderID("OpenAI", "https://api.openai.com/v1", nil); got != "openai" {
		t.Errorf("generateAIProviderID(OpenAI) = %q, want openai", got)
	}
	if got := generateAIProviderID("My DeepSeek API!", "https://api.deepseek.com/v1", nil); got != "my-deepseek-api" {
		t.Errorf("generateAIProviderID(My DeepSeek API!) = %q, want my-deepseek-api", got)
	}
	if got := generateAIProviderID("硅基流动", "https://api.siliconflow.cn/v1", nil); got != "siliconflow.cn" {
		t.Errorf("generateAIProviderID(CJK) = %q, want siliconflow.cn", got)
	}
	if got := generateAIProviderID("中文名称", "", nil); got != "provider" {
		t.Errorf("generateAIProviderID(CJK no url) = %q, want provider", got)
	}

	existing := map[string]settings.AIProvider{
		"openai": {BaseURL: "https://api.openai.com/v1"},
	}
	got := generateAIProviderID("OpenAI", "https://api.openai.com/v1", existing)
	if got == "openai" || !strings.HasPrefix(got, "openai-") {
		t.Fatalf("collision ID = %q, want openai-<suffix>", got)
	}
	prov := settings.AIProvider{BaseURL: "https://api.openai.com/v1"}
	if field, err := prov.Validate(got); err != nil {
		t.Fatalf("generated ID %q failed settings validation (%s): %v", got, field, err)
	}
}

func TestAIProviderDraft(t *testing.T) {
	// Format switch placeholder and default URL synchronization.
	d := newAIProviderDraft("", settings.AIProvider{})
	if d.format != settings.AIProviderFormatChat || aiProviderDefaultURL(d.format) != aiProviderDefaultOpenAIURL {
		t.Fatalf("initial format=%q defaultURL=%q", d.format, aiProviderDefaultURL(d.format))
	}
	// Empty baseURL stays empty when switching protocol; placeholder updates.
	if !d.setFormat(settings.AIProviderFormatAnthropic) {
		t.Fatal("setFormat(anthropic) returned false")
	}
	if d.baseURL != "" || aiProviderDefaultURL(d.format) != aiProviderDefaultAnthropicURL {
		t.Fatalf("after switch to anthropic: baseURL=%q placeholder=%q", d.baseURL, aiProviderDefaultURL(d.format))
	}
	// Default URL follows protocol switch.
	d.baseURL = aiProviderDefaultAnthropicURL
	d.setFormat(settings.AIProviderFormatResponses)
	if d.baseURL != aiProviderDefaultOpenAIURL {
		t.Fatalf("default URL did not update to OpenAI: got %q", d.baseURL)
	}
	// Custom URL is preserved across protocol switch.
	d.baseURL = "http://127.0.0.1:11434/v1"
	d.setFormat(settings.AIProviderFormatAnthropic)
	if d.baseURL != "http://127.0.0.1:11434/v1" {
		t.Fatalf("custom URL was overwritten: got %q", d.baseURL)
	}

	// Validation rules.
	d = newAIProviderDraft("", settings.AIProvider{})
	v := d.validate()
	if v.valid() || v.nameErr == "" || v.baseURLErr == "" {
		t.Fatalf("empty draft validation = %+v, expected name and baseURL errors", v)
	}

	d.name = "Local Mock"
	d.baseURL = "ftp://example.com/v1"
	if v := d.validate(); v.valid() || v.baseURLErr == "" {
		t.Fatalf("ftp URL should fail: %+v", v)
	}

	d.baseURL = "https://user:pass@api.openai.com/v1"
	if v := d.validate(); v.valid() || v.baseURLErr != locales.AiProviderURLUserinfo() {
		t.Fatalf("userinfo URL err = %q, want %q", v.baseURLErr, locales.AiProviderURLUserinfo())
	}

	for _, badQueryURL := range []string{
		"https://api.example.com/v1?api_key=sk-123",
		"https://api.example.com/v1?APIKEY=sk-123",
		"https://api.example.com/v1?version=1&Key=sk-123",
		"https://api.example.com/v1?access_token=abc",
		"https://api.example.com/v1?Token=abc",
		"https://api.example.com/v1?api%5Fkey=sk-123",
	} {
		d.baseURL = badQueryURL
		if v := d.validate(); v.valid() || v.baseURLErr != locales.AiProviderURLQueryCredential() {
			t.Fatalf("credential query URL %q err = %q, want %q", badQueryURL, v.baseURLErr, locales.AiProviderURLQueryCredential())
		}
	}
	// Non-credential query parameter (e.g. Azure api-version) remains valid.
	d.baseURL = "https://my-res.openai.azure.com/openai/v1?api-version=2024-02-01"
	if v := d.validate(); v.baseURLErr != "" {
		t.Fatalf("benign query URL failed: %q", v.baseURLErr)
	}
	// Tooltip URL must strip userinfo, query, and fragment.
	if got := aiProviderSafeURL("https://user:pass@api.example.com:8443/v1/chat?api_key=secret#frag"); got != "https://api.example.com:8443/v1/chat" {
		t.Fatalf("aiProviderSafeURL = %q, want scheme://host/path only", got)
	}
	tip := aiProviderMetaTooltip("p1", settings.AIProvider{BaseURL: "https://api.example.com/v1?api_key=secret#frag"})
	if strings.Contains(tip, "api_key") || strings.Contains(tip, "secret") || strings.Contains(tip, "frag") {
		t.Fatalf("tooltip leaked query/fragment: %q", tip)
	}

	// Leaked secret filtering in fetched model IDs (raw, URL-encoded, JSON-escaped, base64).
	const leakSecret = "sk-key+1/2=abc"
	rawModels := []string{
		"gpt-4o-mini",
		"echo-" + leakSecret,
		"url-upper-" + url.QueryEscape(leakSecret),
		"url-lower-" + strings.ToLower(url.PathEscape(leakSecret)),
		"b64-std-" + base64.StdEncoding.EncodeToString([]byte(leakSecret)),
		"b64-raw-" + base64.RawStdEncoding.EncodeToString([]byte(leakSecret)),
		"b64-url-" + base64.URLEncoding.EncodeToString([]byte(leakSecret)),
		"b64-rawurl-" + base64.RawURLEncoding.EncodeToString([]byte(leakSecret)),
		"claude-sonnet-4-5",
	}
	filteredModels := filterLeakedModelIDs(rawModels, leakSecret)
	if !slices.Equal(filteredModels, []string{"gpt-4o-mini", "claude-sonnet-4-5"}) {
		t.Fatalf("filterLeakedModelIDs = %v, want [gpt-4o-mini claude-sonnet-4-5]", filteredModels)
	}
	const quoteSecret = `sk-"quoted"\secret`
	if got := filterLeakedModelIDs([]string{"ok-model", `prefix-sk-\"quoted\"\\secret-suffix`}, quoteSecret); !slices.Equal(got, []string{"ok-model"}) {
		t.Fatalf("filterLeakedModelIDs(json-escaped) = %v, want [ok-model]", got)
	}

	d.baseURL = "https://api.openai.com/v1"
	d.headers = "Authorization: Bearer sk-leak"
	if v := d.validate(); v.valid() || v.headersErr != locales.AiProviderHeadersForbidden() {
		t.Fatalf("Authorization header err = %q, want %q", v.headersErr, locales.AiProviderHeadersForbidden())
	}

	d.headers = "X-Trace: ok"
	d.apiKey = strings.Repeat("a", llm.MaxAPIKeyBytes+1)
	if v := d.validate(); v.valid() || v.apiKeyErr == "" {
		t.Fatalf("oversized apiKey should fail: %+v", v)
	}

	d.apiKey = "sk-valid-key"
	d.model = "gpt-4o-mini"
	d.legacyMaxTokens = true
	d.setFormat(settings.AIProviderFormatResponses)
	v = d.validate()
	if !v.valid() {
		t.Fatalf("valid draft failed: %+v", v)
	}
	if v.provider.LegacyMaxTokens {
		t.Fatal("LegacyMaxTokens should be normalized false for responses format")
	}

	// Error mapping & secret scrubbing.
	const secret = "sk-super-secret-value-999"
	short, detail := aiProviderErrorInfo(&llm.APIError{Status: 401, Message: "bad key " + secret}, secret)
	if short != locales.AiProviderErrAuth(401) {
		t.Errorf("401 short = %q, want %q", short, locales.AiProviderErrAuth(401))
	}
	if strings.Contains(short+detail, secret) || !strings.Contains(detail, "[redacted]") {
		t.Errorf("401 error leaked secret or did not redact: short=%q detail=%q", short, detail)
	}

	short, _ = aiProviderErrorInfo(llm.ErrTimeout, secret)
	if short != locales.AiProviderErrTimeout() {
		t.Errorf("timeout short = %q, want %q", short, locales.AiProviderErrTimeout())
	}

	short, _ = aiProviderErrorInfo(&netproxy.Error{Kind: netproxy.KindAuth}, secret)
	if short != locales.SettingsProxyTestAuthFailed() {
		t.Errorf("proxy auth short = %q, want %q", short, locales.SettingsProxyTestAuthFailed())
	}

	// Lazy KeyStore initialization & PrivateSessionDir wiring & save/keep/clear/delete round-trip.
	userData := t.TempDir()
	secrets := &fakeSecretStore{}
	doneCh := make(chan func(), 16)
	w := New(Options{
		UserData:       userData,
		AISecrets:      secrets,
		SkipOnboarding: true,
	})
	w.updateFn = func(fn func()) { doneCh <- fn }
	t.Cleanup(w.shutdown)

	if secrets.callCount() != 0 {
		t.Fatalf("startup touched secret store (%d calls)", secrets.callCount())
	}

	// Verify concurrent lazy KeyStore initialization is race-free and never touches secrets.
	var ksWG sync.WaitGroup
	for range 4 {
		ksWG.Add(1)
		go func() {
			defer ksWG.Done()
			ks, err := w.aiProviderKeyStore()
			if err != nil || ks == nil {
				t.Errorf("concurrent aiProviderKeyStore() = (%v, %v)", ks, err)
			}
		}()
	}
	ksWG.Wait()
	if secrets.callCount() != 0 {
		t.Fatalf("NewKeyStore touched secret store (%d calls)", secrets.callCount())
	}

	// Verify monotonic list-level sequence for row connection tests (never reuses cleared seq).
	var rowState aiProvidersState
	rowProv := settings.AIProvider{BaseURL: "http://127.0.0.1:18080/v1", Model: "gpt-4o-mini"}
	seq1 := rowState.beginTest("p1", rowProv, nil)
	rowState.clearTest("p1")
	seq2 := rowState.beginTest("p1", rowProv, nil)
	if seq2 <= seq1 {
		t.Fatalf("row test seq did not monotonically increase: seq1=%d seq2=%d", seq1, seq2)
	}
	if rowState.applyTestResult("p1", seq1, "stale err", "", false) {
		t.Fatal("stale row test result applied to newer request")
	}
	rowState.clearTestIfSeq("p1", seq1)
	if rowState.tests["p1"] == nil || rowState.tests["p1"].seq != seq2 || !rowState.tests["p1"].running {
		t.Fatal("stale cancel cleared newer row test")
	}
	if !rowState.applyTestResult("p1", seq2, "", "", true) || !rowState.tests["p1"].ok {
		t.Fatal("current row test result failed to apply")
	}

	// Verify startFetchModels strips model IDs echoing the request API key before entering draft.
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"data":[{"id":"gpt-4o-mini"},{"id":"leaked-` + secret + `"}]}`))
	}))
	defer srv.Close()
	w.openAIProviderForm("")
	f := w.aiProviders.activeForm
	f.draft.name = "Fetch Test"
	f.draft.baseURL = srv.URL + "/v1"
	f.draft.apiKey = secret
	f.startFetchModels(w)
	(<-doneCh)()
	if !slices.Equal(f.draft.models, []string{"gpt-4o-mini"}) || f.modelsCount != 1 {
		t.Fatalf("fetched models = %v (count=%d), want [gpt-4o-mini]", f.draft.models, f.modelsCount)
	}
	w.dismissForm(f.dialog)

	// Verify save writes credentialRef only, never plaintext key, and survives a later full save.
	w.openAIProviderForm("")
	f = w.aiProviders.activeForm
	f.draft.name = "Local Provider"
	f.draft.baseURL = "http://127.0.0.1:18080/v1"
	f.draft.apiKey = secret
	f.draft.model = "gpt-4o-mini"
	f.startSave(w)
	(<-doneCh)()

	if w.form != nil {
		t.Fatalf("form stayed open after save, err=%q", f.dialog.err)
	}
	prov, ok := w.set.AIProviders["local-provider"]
	if !ok || prov.CredentialRef == "" {
		t.Fatalf("saved provider missing or empty ref: %+v", w.set.AIProviders)
	}
	if secrets.count() != 1 {
		t.Fatalf("secret store count = %d, want 1", secrets.count())
	}
	rawSettings, err := os.ReadFile(filepath.Join(userData, settingsFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawSettings), secret) {
		t.Fatal("settings.json contains plaintext API key")
	}
	if !strings.Contains(string(rawSettings), prov.CredentialRef) {
		t.Fatal("settings.json missing credentialRef")
	}

	// Subsequent full settings save must preserve the saved provider.
	w.set.EditorWordWrap = !w.set.EditorWordWrap
	w.commitSettings()
	(<-doneCh)()
	reloaded, _, err := settings.Load(w.settingsPath())
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.AIProviders["local-provider"].CredentialRef != prov.CredentialRef {
		t.Fatalf("full save overwrote provider ref: got %+v", reloaded.AIProviders)
	}

	// Editing with blank API key preserves existing ref and secret.
	oldRef := prov.CredentialRef
	w.openAIProviderForm("local-provider")
	f = w.aiProviders.activeForm
	f.draft.model = "gpt-4.1-mini"
	f.startSave(w)
	(<-doneCh)()
	if got := w.set.AIProviders["local-provider"]; got.CredentialRef != oldRef || got.Model != "gpt-4.1-mini" {
		t.Fatalf("edit keeping key got %+v, want ref=%q model=gpt-4.1-mini", got, oldRef)
	}
	if secrets.count() != 1 {
		t.Fatalf("secret count after keep = %d, want 1", secrets.count())
	}

	// Clearing key removes credentialRef and secret.
	w.openAIProviderForm("local-provider")
	f = w.aiProviders.activeForm
	f.draft.clearKey = true
	f.startSave(w)
	(<-doneCh)()
	if got := w.set.AIProviders["local-provider"]; got.CredentialRef != "" {
		t.Fatalf("clearKey left ref %q", got.CredentialRef)
	}
	if secrets.count() != 0 {
		t.Fatalf("secret count after clear = %d, want 0", secrets.count())
	}

	// Deleting removes provider from settings and memory.
	w.deleteAIProvider("local-provider")
	(<-doneCh)()
	if _, exists := w.set.AIProviders["local-provider"]; exists {
		t.Fatal("provider still present after delete")
	}

	// Deleting a provider with a saved key removes both settings and keychain entry.
	w.openAIProviderForm("")
	f = w.aiProviders.activeForm
	f.draft.name = "Keyed Provider"
	f.draft.baseURL = "http://127.0.0.1:18080/v1"
	f.draft.apiKey = secret
	f.startSave(w)
	(<-doneCh)()
	if secrets.count() != 1 {
		t.Fatalf("secret count after keyed save = %d, want 1", secrets.count())
	}
	w.deleteAIProvider("keyed-provider")
	(<-doneCh)()
	if _, exists := w.set.AIProviders["keyed-provider"]; exists {
		t.Fatal("keyed provider still present after delete")
	}
	if secrets.count() != 0 {
		t.Fatalf("secret count after keyed delete = %d, want 0", secrets.count())
	}

	// External conflict detection: changed CredentialRef or deleted provider blocks save and preserves draft.
	w.openAIProviderForm("")
	f = w.aiProviders.activeForm
	f.draft.name = "Conflict Target"
	f.draft.baseURL = "http://127.0.0.1:18080/v1"
	f.draft.apiKey = secret
	f.startSave(w)
	(<-doneCh)()

	w.openAIProviderForm("conflict-target")
	f = w.aiProviders.activeForm
	f.draft.model = "unsaved-draft-model"
	// Simulate another window rotating CredentialRef and file watcher updating w.set.
	updated := w.set.AIProviders["conflict-target"].Clone()
	updated.CredentialRef = "deadbeef"
	w.set.AIProviders["conflict-target"] = updated
	f.startSave(w)
	if w.form == nil || f.dialog.err != locales.AiProviderModifiedElsewhere() || f.draft.model != "unsaved-draft-model" {
		t.Fatalf("credentialRef conflict: form=%v err=%q model=%q", w.form, f.dialog.err, f.draft.model)
	}
	// Simulate another window deleting the provider.
	delete(w.set.AIProviders, "conflict-target")
	f.dialog.err = ""
	f.startSave(w)
	if w.form == nil || f.dialog.err != locales.AiProviderModifiedElsewhere() || f.draft.model != "unsaved-draft-model" {
		t.Fatalf("deleted provider conflict: form=%v err=%q model=%q", w.form, f.dialog.err, f.draft.model)
	}
	w.dismissForm(f.dialog)

	// Keychain cleanup failure on clear-key save and delete still commits config and emits non-blocking toast.
	w.openAIProviderForm("")
	f = w.aiProviders.activeForm
	f.draft.name = "Cleanup Warn"
	f.draft.baseURL = "http://127.0.0.1:18080/v1"
	f.draft.apiKey = secret
	f.startSave(w)
	(<-doneCh)()

	secrets.deleteErr = fs.ErrPermission
	w.toasts = nil
	w.openAIProviderForm("cleanup-warn")
	f = w.aiProviders.activeForm
	f.draft.clearKey = true
	f.startSave(w)
	(<-doneCh)()
	if w.form != nil || w.set.AIProviders["cleanup-warn"].CredentialRef != "" {
		t.Fatalf("clearKey with cleanup failure should still commit and close: form=%v ref=%q", w.form, w.set.AIProviders["cleanup-warn"].CredentialRef)
	}
	if len(w.toasts) == 0 || w.toasts[len(w.toasts)-1].Title != locales.AiProviderClearKeyCleanupFailed() {
		t.Fatalf("clearKey cleanup warning toast = %+v, want %q", w.toasts, locales.AiProviderClearKeyCleanupFailed())
	}

	secrets.deleteErr = nil
	w.openAIProviderForm("cleanup-warn")
	f = w.aiProviders.activeForm
	f.draft.apiKey = secret
	f.startSave(w)
	(<-doneCh)()

	secrets.deleteErr = fs.ErrPermission
	w.toasts = nil
	w.deleteAIProvider("cleanup-warn")
	(<-doneCh)()
	if _, exists := w.set.AIProviders["cleanup-warn"]; exists {
		t.Fatal("delete with cleanup failure should still remove provider from settings")
	}
	if len(w.toasts) == 0 || w.toasts[len(w.toasts)-1].Title != locales.AiProviderDeleteKeyCleanupFailed() {
		t.Fatalf("delete cleanup warning toast = %+v, want %q", w.toasts, locales.AiProviderDeleteKeyCleanupFailed())
	}
	secrets.deleteErr = nil

	// Ensure PrivateSessionDir is wired into agents.Service without crashing.
	svc := w.aiService()
	if svc == nil {
		t.Fatal("aiService() returned nil")
	}
	// ResetTextAgent on idle service is safe and non-blocking via resetAITextAgent.
	w.resetAITextAgent()
	_ = context.Background()
}
