package app

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

type fakeSSHSecretStore struct {
	mu    sync.Mutex
	items map[string][]byte
}

func newFakeSSHSecretStore() *fakeSSHSecretStore {
	return &fakeSSHSecretStore{items: make(map[string][]byte)}
}

func (f *fakeSSHSecretStore) Get(key string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.items[key]
	if !ok {
		return nil, remotessh.ErrSecretNotFound
	}
	return bytes.Clone(v), nil
}

func (f *fakeSSHSecretStore) Set(key string, value []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[key] = bytes.Clone(value)
	return nil
}

func (f *fakeSSHSecretStore) Delete(key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.items[key]; !ok {
		return remotessh.ErrSecretNotFound
	}
	delete(f.items, key)
	return nil
}

func (f *fakeSSHSecretStore) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.items)
}

func TestRemoteSSHHostAuthFormSaveEditSwitchAndDelete(t *testing.T) {
	home := t.TempDir()
	userData := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(sshDir, "config")
	secrets := newFakeSSHSecretStore()

	w, drain := newSyncWorkbench(t, Options{
		HomeDir:    home,
		UserData:   userData,
		SSHSecrets: secrets,
	})
	w.remote.pickIdentityFileFn = func(mygo.OpenDialogOptions) ([]string, error) {
		return []string{filepath.Join(sshDir, "id_work")}, nil
	}

	// 1. Add a password-authenticated host with a persisted password.
	w.openRemoteAddHostDialogWithOptions("", false)
	dlg := w.remote.addHost
	dlg.alias = "prod-api"
	dlg.address = "10.1.2.3"
	dlg.user = "deploy"
	dlg.port = "2222"
	dlg.authMode = 1 // Password
	dlg.password = "s3cr3t-pass"
	dlg.proxyJump = "bastion"
	w.submitRemoteAddHost(dlg)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return w.remote.addHost == nil }, "save password host")

	if secrets.count() != 1 {
		t.Fatalf("secrets count = %d, want 1 persisted password", secrets.count())
	}
	auth, ok := w.remoteSSHHostAuthFor("prod-api")
	if !ok || auth.AuthType != settings.RemoteSSHAuthPassword || auth.CredentialRef == "" {
		t.Fatalf("saved hostAuth = %+v (ok=%v), want password with ref", auth, ok)
	}
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawCfg), "Host prod-api") || !strings.Contains(string(rawCfg), "ProxyJump bastion") {
		t.Fatalf("ssh config missing host or ProxyJump:\n%s", rawCfg)
	}
	if strings.Contains(string(rawCfg), "s3cr3t-pass") {
		t.Fatalf("ssh config leaked plaintext password:\n%s", rawCfg)
	}
	// Verify settings.json never stores plaintext password.
	rawSet, err := os.ReadFile(SettingsPath(userData))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawSet), "s3cr3t-pass") {
		t.Fatalf("settings.json leaked plaintext password:\n%s", rawSet)
	}

	// 2. Rename alias while keeping existing saved password (migrates credential to new host key).
	w.openRemoteEditHostDialog(remotessh.HostConfig{
		Alias:      "prod-api",
		HostName:   "10.1.2.3",
		User:       "deploy",
		Port:       2222,
		ProxyJump:  "bastion",
		SourceFile: cfgPath,
	}, false)
	dlg = w.remote.addHost
	if !dlg.editing || dlg.authMode != 1 || !dlg.hasSavedPassword {
		t.Fatalf("edit dialog state = %+v, want editing password host with saved secret", dlg)
	}
	dlg.alias = "prod-v2"
	w.submitRemoteAddHost(dlg)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return w.remote.addHost == nil }, "rename password host")

	if _, oldExists := w.remoteSSHHostAuthFor("prod-api"); oldExists {
		t.Fatal("old alias hostAuth was not removed on rename")
	}
	renamedAuth, ok := w.remoteSSHHostAuthFor("prod-v2")
	if !ok || renamedAuth.AuthType != settings.RemoteSSHAuthPassword || renamedAuth.CredentialRef == "" {
		t.Fatalf("renamed hostAuth = %+v (ok=%v), want password with migrated ref", renamedAuth, ok)
	}
	cs, err := w.sshCredentialStore()
	if err != nil {
		t.Fatal(err)
	}
	migratedPw, err := cs.Load(context.Background(), "prod-v2", renamedAuth.CredentialRef)
	if err != nil || string(migratedPw) != "s3cr3t-pass" {
		t.Fatalf("migrated password = %q err=%v, want s3cr3t-pass", migratedPw, err)
	}
	clear(migratedPw)
	if secrets.count() != 1 {
		t.Fatalf("secrets count after rename = %d, want 1 (old retired)", secrets.count())
	}

	// 3. Switch to SSH key authentication and pick identity file: old saved password must be deleted.
	w.openRemoteEditHostDialog(remotessh.HostConfig{
		Alias:      "prod-v2",
		HostName:   "10.1.2.3",
		User:       "deploy",
		Port:       2222,
		SourceFile: cfgPath,
	}, false)
	dlg = w.remote.addHost
	dlg.authMode = 0 // SSH Key
	w.browseRemoteIdentityFile(dlg)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return !dlg.pickingKey && dlg.identity != "" }, "browse identity")
	if dlg.identity != "~/.ssh/id_work" {
		t.Fatalf("browsed identity = %q, want ~/.ssh/id_work", dlg.identity)
	}
	w.submitRemoteAddHost(dlg)
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return w.remote.addHost == nil }, "switch host to key")

	keyAuth, ok := w.remoteSSHHostAuthFor("prod-v2")
	if !ok || keyAuth.AuthType != settings.RemoteSSHAuthKey || keyAuth.CredentialRef != "" {
		t.Fatalf("switched key hostAuth = %+v (ok=%v), want key with empty ref", keyAuth, ok)
	}
	if secrets.count() != 0 {
		t.Fatalf("old password was not removed when switching to key auth: count=%d", secrets.count())
	}
	rawCfg, _ = os.ReadFile(cfgPath)
	if !strings.Contains(string(rawCfg), "IdentityFile ~/.ssh/id_work") {
		t.Fatalf("ssh config missing IdentityFile after switching to key:\n%s", rawCfg)
	}

	// 4. Delete host removes both ~/.ssh/config entry and settings metadata.
	w.deleteRemoteSSHHost(remotessh.HostConfig{Alias: "prod-v2", SourceFile: cfgPath})
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return !w.remote.deletingHosts["prod-v2"] }, "delete host")
	if _, exists := w.remoteSSHHostAuthFor("prod-v2"); exists {
		t.Fatalf("deleted host still present in RemoteSSHHostAuth; toasts: %+v", w.toasts)
	}
	rawCfg, _ = os.ReadFile(cfgPath)
	if strings.Contains(string(rawCfg), "Host prod-v2") {
		t.Fatalf("deleted host still in ssh config:\n%s", rawCfg)
	}
}

func TestRemoteSSHConnectAppliesAuthPersistedAndSessionCache(t *testing.T) {
	userData := t.TempDir()
	secrets := newFakeSSHSecretStore()
	cs, err := remotessh.NewCredentialStore(userData, secrets)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := cs.ReplacePassword(context.Background(), "saved-box", "", []byte("persisted-pw"), false, func(r string) error {
		return settings.SaveRemoteSSHHostAuth(SettingsPath(userData), "saved-box", settings.RemoteSSHHostAuth{
			AuthType:      settings.RemoteSSHAuthPassword,
			CredentialRef: r,
		})
	})
	if err != nil || ref == "" {
		t.Fatalf("seed persisted password failed: ref=%q err=%v", ref, err)
	}

	w, drain := newSyncWorkbench(t, Options{
		UserData:   userData,
		SSHSecrets: secrets,
	})
	w.set.RemoteSSHHostAuth["saved-box"] = settings.RemoteSSHHostAuth{
		AuthType:      settings.RemoteSSHAuthPassword,
		CredentialRef: ref,
	}

	var gotTarget remotessh.HostTarget
	var gotResp remotessh.PromptResponse
	w.remote.connectFn = func(ctx context.Context, opts remotessh.ConnectOptions) (*remotessh.Session, error) {
		gotTarget = opts.Bootstrap.SSH.Target
		resp, err := opts.Bootstrap.SSH.Prompter.Prompt(ctx, remotessh.PromptRequest{
			Kind:    remotessh.PromptPassword,
			Attempt: 1,
		})
		if err != nil {
			return nil, err
		}
		gotResp = resp
		return nil, remotessh.ErrCanceled
	}

	w.connectSSHHost(remotessh.HostTarget{Host: "saved-box"}, "")
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return !w.remote.connecting }, "persisted connect finished")

	if gotTarget.AuthType != remotessh.AuthPassword {
		t.Fatalf("connectSSHHost AuthType = %q, want %q", gotTarget.AuthType, remotessh.AuthPassword)
	}
	if !gotResp.Approved || string(gotResp.Value) != "persisted-pw" {
		t.Fatalf("persisted prompt response = %+v, want persisted-pw without UI", gotResp)
	}
	if w.remote.askPass != nil {
		t.Fatal("AskPass modal unexpectedly remained open for persisted password")
	}

	// Temporary password with default "Remember for this session" survives multiple
	// steps and is cleared on teardownRemoteSession.
	tt := ui.NewTester(w.View, 1100, 720)
	var step1, step2 string
	w.remote.connectFn = func(ctx context.Context, opts remotessh.ConnectOptions) (*remotessh.Session, error) {
		r1, err := opts.Bootstrap.SSH.Prompter.Prompt(ctx, remotessh.PromptRequest{
			Kind:           remotessh.PromptPassword,
			Host:           "adhoc-host",
			Attempt:        1,
			CanSaveSession: true,
		})
		if err != nil {
			return nil, err
		}
		step1 = string(r1.Value)
		r2, err := opts.Bootstrap.SSH.Prompter.Prompt(ctx, remotessh.PromptRequest{
			Kind:           remotessh.PromptPassword,
			Host:           "adhoc-host",
			Attempt:        1,
			CanSaveSession: true,
		})
		if err != nil {
			return nil, err
		}
		step2 = string(r2.Value)
		return nil, remotessh.ErrCanceled
	}

	w.connectSSHHost(remotessh.HostTarget{Host: "adhoc-host"}, "")
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return w.remote.askPass != nil }, "askpass modal open")
	if !w.remote.askPass.rememberSession {
		t.Fatal("AskPass rememberSession should default to true")
	}
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleCheckBox, locales.RemoteSSHAskPassRememberSession()); !ok {
		t.Fatalf("missing checkbox %q in AskPass dialog", locales.RemoteSSHAskPassRememberSession())
	}
	w.remote.askPass.input = "session-pw"
	submitBtn, ok := tt.AccessByRole(ui.RoleButton, locales.RemoteSSHAskPassSubmit())
	if !ok {
		t.Fatal("missing AskPass submit button")
	}
	tt.ClickAt(submitBtn.Bounds.X+submitBtn.Bounds.W/2, submitBtn.Bounds.Y+submitBtn.Bounds.H/2)
	tt.Frame()
	waitRemoteUntil(t, drain, 5*time.Second, func() bool { return !w.remote.connecting }, "session-cached connect finished")

	if step1 != "session-pw" || step2 != "session-pw" {
		t.Fatalf("step1=%q step2=%q, want both session-pw", step1, step2)
	}
	if _, ok := w.sshSessionSecrets().Get(remotessh.CacheKey{HostKey: "adhoc-host", Kind: remotessh.PromptPassword}); !ok {
		t.Fatal("session secret was not saved in SessionSecretCache")
	}

	w.teardownRemoteSession(true)
	if _, ok := w.sshSessionSecrets().Get(remotessh.CacheKey{HostKey: "adhoc-host", Kind: remotessh.PromptPassword}); ok {
		t.Fatal("teardownRemoteSession did not clear SessionSecretCache")
	}
}

func TestRemoteSSHAutoReconnectStopsOnCanceledOrAuthFailed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX huncrow-remote stdio integration test requires Unix host")
	}
	bin := buildTestRemoteServerBinary(t)

	for _, tc := range []struct {
		name string
		err  error
	}{
		{"canceled", remotessh.ErrCanceled},
		{"auth_failed", remotessh.ErrAuthFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dials atomic.Int32
			var firstTr *phase3StdioTransport
			sess, err := remotessh.Connect(t.Context(), remotessh.ConnectOptions{
				Authority:         "auth-stop-box",
				AppVersion:        "0.0.0-test",
				KeepAliveInterval: -1,
				DialTransport: func(context.Context) (io.ReadWriteCloser, error) {
					if dials.Add(1) == 1 {
						firstTr = startPhase3StdioTransport(t, bin)
						return firstTr, nil
					}
					return nil, tc.err
				},
			})
			if err != nil {
				t.Fatalf("Connect err = %v", err)
			}
			t.Cleanup(func() { _ = sess.Close() })

			w, drain := newSyncWorkbench(t, Options{StateDir: t.TempDir()})
			w.remote.reconnectBackoffs = []time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond}
			w.attachRemoteSession(sess, "auth-stop-box", "")
			w.closeRemotePathPicker(false)
			drain()

			_ = firstTr.Close()
			waitRemoteUntil(t, drain, 5*time.Second, func() bool {
				return !w.remote.reconnecting && w.remote.disconnected
			}, "auto reconnect stopped")

			if got := dials.Load(); got != 2 {
				t.Fatalf("reconnect dial attempts = %d (total dials=%d), want exactly 1 reconnect attempt before stopping", got-1, got)
			}
		})
	}
}
