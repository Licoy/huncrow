package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"

	"github.com/Licoy/huncrow/internal/app"
	"github.com/Licoy/huncrow/internal/appupdate"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

func TestUpdateSourceInitializationFailure(t *testing.T) {
	for _, tc := range []struct{ name, dataDir string }{
		{"missing data directory", ""},
		{"invalid data directory", filepath.Join(t.TempDir(), "\x00")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxy, proxyErr := configureProxy(tc.dataDir)
			if proxy != nil || proxyErr == nil {
				t.Fatal("expected a proxy initialization failure")
			}
			var source mygo.UpdateSource
			stop := configureUpdateSource(proxy, proxyErr, func(published mygo.UpdateSource) { source = published })
			if stop != nil || source == nil {
				t.Fatal("initialization failure did not publish a failing source")
			}
			body, err := source.Manifest(t.Context(), false)
			if body != nil || !errors.Is(err, proxyErr) || err.Error() != locales.UpdateSourceUnavailable() {
				t.Fatalf("failed manifest source returned %v", err)
			}
			body, err = source.Open(t.Context(), "https://example.com/archive")
			if body != nil || !errors.Is(err, proxyErr) || err.Error() != locales.UpdateSourceUnavailable() {
				t.Fatalf("failed archive source returned %v", err)
			}
		})
	}
}

func TestUpdateSourceRepairPublishesSnapshot(t *testing.T) {
	dataDir := t.TempDir()
	path := app.SettingsPath(dataDir)
	if err := os.WriteFile(path, []byte(`{"network.proxy":{"mode":"bad-mode"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	proxy, proxyErr := configureProxy(dataDir)
	if proxy == nil || proxyErr == nil {
		t.Fatal("expected a repairable service and its startup error")
	}
	var sources []mygo.UpdateSource
	stop := configureUpdateSource(proxy, proxyErr, func(source mygo.UpdateSource) { sources = append(sources, source) })
	if stop == nil || len(sources) != 1 {
		t.Fatal("repairable service did not publish its initial source")
	}
	defer stop()
	if err := os.WriteFile(path, []byte(`{"network.proxy":{"mode":"direct"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := proxy.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 || sources[0] == sources[1] {
		t.Fatal("reload did not publish a new update source")
	}
	body, err := sources[0].Open(t.Context(), "https://example.com/archive")
	diagnostic, ok := errors.AsType[*netproxy.Error](err)
	if body != nil || !ok || diagnostic.Kind != netproxy.KindConfig || err.Error() != locales.UpdateProxyConfigurationFailed() {
		t.Fatalf("original source no longer retains its snapshot: %v", err)
	}
	client, err := proxy.Current().Client(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	client.CloseIdleConnections()
}

func TestUpdateSourceLocalizesErrors(t *testing.T) {
	t.Cleanup(func() { i18n.SetLocaleFunc(mygo.App.Locale) })
	missing := &netproxy.Error{Kind: netproxy.KindCredentialMissing}
	for _, tc := range []struct{ language, missing, stall string }{
		{"en", "The proxy credentials are no longer available. Check for updates again.", "The update download stopped receiving data."},
		{"zh-Hans", "代理凭据已不可用，请重新检查更新。", "更新下载已停止接收数据。"},
		{"zh-Hant", "代理伺服器的憑證已無法使用，請重新檢查更新。", "更新下載已停止接收資料。"},
	} {
		t.Run(tc.language, func(t *testing.T) {
			i18n.SetLocaleFunc(func() string { return tc.language })
			_, err := localizedUpdateResponse(nil, missing)
			if !errors.Is(err, missing) || err.Error() != tc.missing {
				t.Fatalf("localized credential diagnostic = %v", err)
			}
			body, err := localizedUpdateResponse(updateTestBody{appupdate.ErrStalled}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := body.Read(make([]byte, 1)); !errors.Is(err, appupdate.ErrStalled) || err.Error() != tc.stall {
				t.Fatalf("localized read diagnostic = %v", err)
			}
			if err := body.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
	body := localizedUpdateBody{updateTestBody{io.EOF}}
	if _, err := body.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("body EOF = %v", err)
	}
}

type updateTestBody struct{ err error }

func (b updateTestBody) Read([]byte) (int, error) { return 0, b.err }
func (updateTestBody) Close() error               { return nil }

func TestNewAppUpdatesLifecycleAndExternalSync(t *testing.T) {
	dataDir := t.TempDir()
	appStateDir := filepath.Join(dataDir, "state")

	var (
		mu                                                sync.Mutex
		pluginAvail                                       string
		pluginLast                                        time.Time
		pluginOnChange, pluginOnInstalled, powerOnResume  func()
		offChangeCalls, offInstalledCalls, offResumeCalls int
		stopSourceCalls                                   int
		manualChecks, backgroundChecks                    atomic.Int32
		cleanupOrder                                      []string
	)
	s := settings.Defaults()
	s.UpdateAutoCheck = true
	s.UpdateCheckInterval = "6h"

	u := newAppUpdates(appStateDir, s, nativeUpdaterHooks{
		enabled: func() bool { return true },
		check: func(context.Context) (string, error) {
			backgroundChecks.Add(1)
			return "0.5.0", nil
		},
		manualCheck: func() { manualChecks.Add(1) },
		available: func() string {
			mu.Lock()
			defer mu.Unlock()
			return pluginAvail
		},
		lastCheck: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return pluginLast
		},
		onChange: func(fn func()) func() {
			pluginOnChange = fn
			return func() {
				offChangeCalls++
				cleanupOrder = append(cleanupOrder, "change")
			}
		},
		onInstalled: func(fn func()) func() {
			pluginOnInstalled = fn
			return func() {
				offInstalledCalls++
				cleanupOrder = append(cleanupOrder, "installed")
			}
		},
		onPowerResume: func(fn func()) func() {
			powerOnResume = fn
			return func() {
				offResumeCalls++
				cleanupOrder = append(cleanupOrder, "resume")
			}
		},
		skippedVersion: func() string { return readPluginSkippedVersion(dataDir, nil) },
		stopSource: func() {
			stopSourceCalls++
			cleanupOrder = append(cleanupOrder, "source")
		},
		logf: func(string, ...any) {},
	})

	changed := make(chan string, 4)
	off := u.OnChange(func() { changed <- u.Available() })
	defer off()

	u.Start()
	select {
	case got := <-changed:
		if got != "0.5.0" {
			t.Fatalf("startup available = %q, want 0.5.0", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("startup check did not deliver update availability")
	}
	if backgroundChecks.Load() != 1 || manualChecks.Load() != 0 {
		t.Fatalf("checks: background=%d manual=%d", backgroundChecks.Load(), manualChecks.Load())
	}

	// Simulate user skipping 0.5.0 in the native updater window.
	if err := os.WriteFile(filepath.Join(dataDir, "updater.json"), []byte(`{"skippedVersion":"0.5.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	pluginAvail = ""
	mu.Unlock()
	pluginOnChange()
	select {
	case got := <-changed:
		if got != "" {
			t.Fatalf("available after skip = %q, want empty", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("skip did not clear available version")
	}

	// Simulate native plugin installing 0.6.0.
	mu.Lock()
	pluginAvail = "0.6.0"
	pluginLast = time.Now()
	mu.Unlock()
	pluginOnInstalled()
	select {
	case got := <-changed:
		if got != "0.6.0" {
			t.Fatalf("available after install = %q, want 0.6.0", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("install did not retain available version")
	}

	if powerOnResume == nil {
		t.Fatal("power resume listener was not registered")
	}
	u.Close()
	u.Close() // idempotent
	if offResumeCalls != 1 || offChangeCalls != 1 || offInstalledCalls != 1 || stopSourceCalls != 1 {
		t.Fatalf("cleanup counts: resume=%d change=%d installed=%d source=%d",
			offResumeCalls, offChangeCalls, offInstalledCalls, stopSourceCalls)
	}
	if len(cleanupOrder) != 4 || cleanupOrder[len(cleanupOrder)-1] != "source" {
		t.Fatalf("cleanup order = %v, want source stopped last", cleanupOrder)
	}
}

func TestReadPluginSkippedVersion(t *testing.T) {
	dir := t.TempDir()
	var logged int
	logf := func(string, ...any) { logged++ }

	if got := readPluginSkippedVersion("", logf); got != "" || logged != 0 {
		t.Fatalf("empty dir: got=%q logged=%d", got, logged)
	}
	if got := readPluginSkippedVersion(dir, logf); got != "" || logged != 0 {
		t.Fatalf("missing file: got=%q logged=%d", got, logged)
	}
	path := filepath.Join(dir, "updater.json")
	if err := os.WriteFile(path, []byte(`{"skippedVersion":"1.4.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readPluginSkippedVersion(dir, logf); got != "1.4.0" || logged != 0 {
		t.Fatalf("valid file: got=%q logged=%d", got, logged)
	}
	if err := os.WriteFile(path, []byte(`{bad json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readPluginSkippedVersion(dir, logf); got != "" || logged != 1 {
		t.Fatalf("corrupt file: got=%q logged=%d", got, logged)
	}
}

func TestIsExternallyManagedInstall(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "Huncrow.exe")
	for name, body := range map[string]string{
		"Huncrow.exe":         "exe",
		"scoop-install.json":  `{"bucket":"licoy","architecture":"64bit"}`,
		"scoop-manifest.json": `{"version":"0.4.2"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	execFn := func() (string, error) { return exe, nil }
	if !isExternallyManagedInstall("windows", execFn) {
		t.Fatal("expected Scoop-managed Windows executable to disable in-app updates")
	}
	if isExternallyManagedInstall("darwin", execFn) || isExternallyManagedInstall("linux", execFn) {
		t.Fatal("expected non-Windows platforms not to be treated as Scoop-managed")
	}
	if isExternallyManagedInstall("windows", func() (string, error) { return "", errors.New("boom") }) {
		t.Fatal("expected executable lookup error to return false")
	}
}
