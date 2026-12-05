package remotessh

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

type memorySecretStore struct {
	mu        sync.Mutex
	items     map[string][]byte
	setErr    error
	getErr    error
	deleteErr error
}

func newMemorySecretStore() *memorySecretStore {
	return &memorySecretStore{items: make(map[string][]byte)}
}

func (m *memorySecretStore) Get(key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.getErr != nil {
		return nil, m.getErr
	}
	v, ok := m.items[key]
	if !ok {
		return nil, ErrSecretNotFound
	}
	return bytes.Clone(v), nil
}

func (m *memorySecretStore) Set(key string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.setErr != nil {
		return m.setErr
	}
	m.items[key] = bytes.Clone(value)
	return nil
}

func (m *memorySecretStore) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deleteErr != nil {
		return m.deleteErr
	}
	if _, ok := m.items[key]; !ok {
		return ErrSecretNotFound
	}
	delete(m.items, key)
	return nil
}

func (m *memorySecretStore) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.items)
}

func TestBuildSSHArgsAuthModes(t *testing.T) {
	t.Run("password mode disables pubkey and omits identity file", func(t *testing.T) {
		args, err := BuildSSHArgs(CommandOptions{
			Target: HostTarget{
				Host:         "prod",
				IdentityFile: "~/.ssh/id_ed25519",
				AuthType:     AuthPassword,
			},
		}, "")
		if err != nil {
			t.Fatalf("BuildSSHArgs err = %v", err)
		}
		if !slices.Contains(args, "PubkeyAuthentication=no") {
			t.Fatalf("missing PubkeyAuthentication=no in %v", args)
		}
		if !slices.Contains(args, "PreferredAuthentications=password,keyboard-interactive") {
			t.Fatalf("missing PreferredAuthentications in %v", args)
		}
		if slices.Contains(args, "-i") {
			t.Fatalf("password mode must not pass -i: %v", args)
		}
	})

	t.Run("key mode with identity file sets IdentitiesOnly=yes", func(t *testing.T) {
		args, err := BuildSSHArgs(CommandOptions{
			Target: HostTarget{
				Host:         "prod",
				IdentityFile: "~/.ssh/custom_key",
				AuthType:     AuthKey,
			},
		}, "")
		if err != nil {
			t.Fatalf("BuildSSHArgs err = %v", err)
		}
		if !slices.Contains(args, "-i") || !slices.Contains(args, "~/.ssh/custom_key") {
			t.Fatalf("missing -i identity file in %v", args)
		}
		if !slices.Contains(args, "IdentitiesOnly=yes") {
			t.Fatalf("missing IdentitiesOnly=yes in %v", args)
		}
	})

	t.Run("key mode without identity file omits IdentitiesOnly", func(t *testing.T) {
		args, err := BuildSSHArgs(CommandOptions{
			Target: HostTarget{
				Host:     "prod",
				AuthType: AuthKey,
			},
		}, "")
		if err != nil {
			t.Fatalf("BuildSSHArgs err = %v", err)
		}
		if slices.Contains(args, "IdentitiesOnly=yes") || slices.Contains(args, "-i") {
			t.Fatalf("unexpected identity flags in %v", args)
		}
	})

	t.Run("invalid auth type rejected", func(t *testing.T) {
		if _, err := BuildSSHArgs(CommandOptions{
			Target: HostTarget{Host: "prod", AuthType: AuthType("kerberos")},
		}, ""); !errors.Is(err, ErrInvalidHostInput) {
			t.Fatalf("err = %v, want ErrInvalidHostInput", err)
		}
	})
}

func TestUpdateAndRemoveHostConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	initial := strings.Join([]string{
		"# Global comment",
		"Host dev",
		"    HostName 10.0.0.1",
		"    User alice",
		"    IdentityFile ~/.ssh/id_dev",
		"",
		"# Prod comment",
		"Host prod",
		"    HostName 10.0.0.2",
		"    User root",
		"    Port 2222",
		"",
		"Host web1 web2",
		"    User deploy",
		"",
	}, "\n")
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	// Update dev in-place, switching to password (clearing IdentityFile) and adding ProxyJump.
	if err := UpdateHostConfig(cfgPath, "dev", HostConfig{
		Alias:     "dev-new",
		HostName:  "10.0.0.10",
		User:      "bob",
		Port:      2200,
		ProxyJump: "bastion",
	}); err != nil {
		t.Fatalf("UpdateHostConfig err = %v", err)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{"# Global comment", "# Prod comment", "Host dev-new", "HostName 10.0.0.10", "User bob", "Port 2200", "ProxyJump bastion", "Host prod", "Host web1 web2"} {
		if !strings.Contains(text, want) {
			t.Fatalf("updated config missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "IdentityFile ~/.ssh/id_dev") {
		t.Fatalf("updated config still contains old IdentityFile:\n%s", text)
	}

	// Renaming to existing alias fails with ErrHostExists.
	if err := UpdateHostConfig(cfgPath, "dev-new", HostConfig{Alias: "prod", HostName: "10.0.0.99"}); !errors.Is(err, ErrHostExists) {
		t.Fatalf("duplicate rename err = %v, want ErrHostExists", err)
	}

	// Multi-pattern Host refuses automatic edit/delete.
	if err := UpdateHostConfig(cfgPath, "web1", HostConfig{Alias: "web1", HostName: "10.0.0.3"}); !errors.Is(err, ErrMultiPatternHost) {
		t.Fatalf("multi-pattern update err = %v, want ErrMultiPatternHost", err)
	}
	if err := RemoveHostConfig(cfgPath, "web2"); !errors.Is(err, ErrMultiPatternHost) {
		t.Fatalf("multi-pattern remove err = %v, want ErrMultiPatternHost", err)
	}

	// Remove prod cleanly while preserving comments and remaining entries.
	if err := RemoveHostConfig(cfgPath, "prod"); err != nil {
		t.Fatalf("RemoveHostConfig err = %v", err)
	}
	raw, _ = os.ReadFile(cfgPath)
	text = string(raw)
	if strings.Contains(text, "Host prod") || strings.Contains(text, "10.0.0.2") {
		t.Fatalf("removed host still present:\n%s", text)
	}
	if !strings.Contains(text, "Host dev-new") || !strings.Contains(text, "Host web1 web2") {
		t.Fatalf("remaining hosts damaged:\n%s", text)
	}

	// Removing missing host returns ErrHostNotFound.
	if err := RemoveHostConfig(cfgPath, "prod"); !errors.Is(err, ErrHostNotFound) {
		t.Fatalf("missing host err = %v, want ErrHostNotFound", err)
	}
}

func TestCredentialStoreReplaceLoadAndRollback(t *testing.T) {
	secrets := newMemorySecretStore()
	cs, err := NewCredentialStore(t.TempDir(), secrets)
	if err != nil {
		t.Fatalf("NewCredentialStore err = %v", err)
	}

	ctx := context.Background()
	var committedRef string
	ref1, err := cs.ReplacePassword(ctx, "Alice@Prod-Box", "", []byte("pass-1"), false, func(ref string) error {
		committedRef = ref
		return nil
	})
	if err != nil || ref1 == "" || ref1 != committedRef {
		t.Fatalf("ReplacePassword(1) ref=%q committed=%q err=%v", ref1, committedRef, err)
	}
	loaded, err := cs.Load(ctx, "Alice@prod-box", ref1)
	if err != nil || string(loaded) != "pass-1" {
		t.Fatalf("Load(1) = %q, err=%v; want pass-1", loaded, err)
	}
	clear(loaded)

	// Failed commit rolls back newly stored password without retiring old one.
	commitBoom := errors.New("disk full")
	if _, err := cs.ReplacePassword(ctx, "Alice@Prod-Box", ref1, []byte("pass-2"), false, func(string) error {
		return commitBoom
	}); !errors.Is(err, commitBoom) {
		t.Fatalf("ReplacePassword rollback err = %v, want %v", err, commitBoom)
	}
	if secrets.count() != 1 {
		t.Fatalf("secret store leaked rolled-back entry: count=%d", secrets.count())
	}
	if got, err := cs.Load(ctx, "Alice@prod-box", ref1); err != nil || string(got) != "pass-1" {
		t.Fatalf("old secret damaged after rollback: %q err=%v", got, err)
	}

	// Successful replace retires old secret.
	ref2, err := cs.ReplacePassword(ctx, "Alice@Prod-Box", ref1, []byte("pass-2"), false, func(ref string) error {
		committedRef = ref
		return nil
	})
	if err != nil || ref2 == "" || ref2 == ref1 {
		t.Fatalf("ReplacePassword(2) ref=%q err=%v", ref2, err)
	}
	if secrets.count() != 1 {
		t.Fatalf("old secret was not retired: count=%d", secrets.count())
	}

	// DeleteWithCommit reports ErrSecretCleanupFailed if store delete fails after commit.
	secrets.deleteErr = errors.New("keychain locked")
	if err := cs.DeleteWithCommit(ctx, "Alice@Prod-Box", ref2, func() error { return nil }); !errors.Is(err, ErrSecretCleanupFailed) {
		t.Fatalf("DeleteWithCommit err = %v, want ErrSecretCleanupFailed", err)
	}
	secrets.deleteErr = nil

	// Nil SecretStore returns ErrSecretStoreUnavailable.
	nilCS, err := NewCredentialStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nilCS.ReplacePassword(ctx, "prod", "", []byte("pw"), false, func(string) error { return nil }); !errors.Is(err, ErrSecretStoreUnavailable) {
		t.Fatalf("nil store err = %v, want ErrSecretStoreUnavailable", err)
	}
}

func TestSessionSecretCacheLifecycle(t *testing.T) {
	cache := NewSessionSecretCache()
	pwKey := CacheKey{HostKey: "Alice@Prod", Kind: PromptPassword}
	passKey := CacheKey{HostKey: "Alice@Prod", Kind: PromptPassphrase, KeyPath: "~/.ssh/id_ed25519"}
	otherKey := CacheKey{HostKey: "other", Kind: PromptPassword}

	cache.Set(pwKey, []byte("secret-pw\n"))
	cache.Set(passKey, []byte("key-pass"))
	cache.Set(otherKey, []byte("other-pw"))

	got, ok := cache.Get(CacheKey{HostKey: "Alice@prod", Kind: PromptPassword})
	if !ok || string(got) != "secret-pw" {
		t.Fatalf("Get(pw) = %q, %v; want secret-pw", got, ok)
	}
	got[0] = 'X' // Mutating caller slice must not mutate cache.
	got2, _ := cache.Get(pwKey)
	if string(got2) != "secret-pw" {
		t.Fatalf("cache was mutated through returned slice: %q", got2)
	}

	if gotPass, ok := cache.Get(passKey); !ok || string(gotPass) != "key-pass" {
		t.Fatalf("Get(passphrase) = %q, %v; want key-pass", gotPass, ok)
	}

	cache.ClearHost("Alice@PROD")
	if _, ok := cache.Get(pwKey); ok {
		t.Fatal("pwKey survived ClearHost")
	}
	if _, ok := cache.Get(passKey); ok {
		t.Fatal("passKey survived ClearHost")
	}
	if _, ok := cache.Get(otherKey); !ok {
		t.Fatal("otherKey unexpectedly removed by ClearHost")
	}
	cache.ClearAll()
	if _, ok := cache.Get(otherKey); ok {
		t.Fatal("otherKey survived ClearAll")
	}
}

func TestCachingPrompterSessionHandshakePersistedAndRetryLoop(t *testing.T) {
	ctx := context.Background()

	t.Run("persisted password succeeds without UI, retries via UI on rejection, updates only on success", func(t *testing.T) {
		persisted := []byte("old-pw")
		var uiCalls []PromptRequest
		var updated []byte

		p := NewCachingPrompter(CachingPrompterOptions{
			HostKey:        "prod",
			SessionCache:   NewSessionSecretCache(),
			HandshakeCache: NewSessionSecretCache(),
			HasPersisted:   func() bool { return len(persisted) > 0 },
			LoadPersisted:  func(context.Context) ([]byte, error) { return bytes.Clone(persisted), nil },
			UpdatePersisted: func(_ context.Context, pw []byte) error {
				updated = bytes.Clone(pw)
				persisted = bytes.Clone(pw)
				return nil
			},
			UI: PrompterFunc(func(_ context.Context, req PromptRequest) (PromptResponse, error) {
				uiCalls = append(uiCalls, req)
				return PromptResponse{
					Approved:        true,
					Value:           []byte("new-pw"),
					RememberSession: true,
					UpdatePersisted: true,
				}, nil
			}),
		})

		// Attempt 1 uses persisted password silently.
		resp1, err := p.Prompt(ctx, PromptRequest{Kind: PromptPassword, Attempt: 1})
		if err != nil || !resp1.Approved || string(resp1.Value) != "old-pw" {
			t.Fatalf("attempt 1 = %+v, err=%v; want old-pw", resp1, err)
		}
		if len(uiCalls) != 0 {
			t.Fatalf("attempt 1 unexpectedly prompted UI: %d", len(uiCalls))
		}

		// Attempt 2 (same ssh process rejected old-pw) must NOT loop old-pw: it prompts UI with retry flags.
		resp2, err := p.Prompt(ctx, PromptRequest{Kind: PromptPassword, Attempt: 2})
		if err != nil || !resp2.Approved || string(resp2.Value) != "new-pw" {
			t.Fatalf("attempt 2 = %+v, err=%v; want new-pw", resp2, err)
		}
		if len(uiCalls) != 1 || !uiCalls[0].AuthRetry || !uiCalls[0].HasPersisted || !uiCalls[0].CanSaveSession {
			t.Fatalf("attempt 2 UI request = %+v, want AuthRetry+HasPersisted+CanSaveSession", uiCalls)
		}

		// Auth failure must discard pending persist and clear cached secret.
		p.OnSSHAuthOutcome(ErrAuthFailed)
		if updated != nil {
			t.Fatalf("failed auth unexpectedly persisted password %q", updated)
		}

		// Next attempt still skips stale persisted password and prompts UI.
		resp3, err := p.Prompt(ctx, PromptRequest{Kind: PromptPassword, Attempt: 1})
		if err != nil || !resp3.Approved || string(resp3.Value) != "new-pw" || len(uiCalls) != 2 || !uiCalls[1].AuthRetry {
			t.Fatalf("attempt after failed auth = %+v, uiCalls=%+v, err=%v", resp3, uiCalls, err)
		}

		// Auth success commits the updated persisted password.
		p.OnSSHAuthOutcome(nil)
		if string(updated) != "new-pw" {
			t.Fatalf("updated persisted password = %q, want new-pw", updated)
		}
	})

	t.Run("non-session temporary password reuses handshake cache only during Connect, session checkbox survives ClearHandshake", func(t *testing.T) {
		sessionCache := NewSessionSecretCache()
		handshakeCache := NewSessionSecretCache()
		uiCount := 0
		remember := false

		p := NewCachingPrompter(CachingPrompterOptions{
			HostKey:        "temp-host",
			SessionCache:   sessionCache,
			HandshakeCache: handshakeCache,
			UI: PrompterFunc(func(_ context.Context, req PromptRequest) (PromptResponse, error) {
				uiCount++
				return PromptResponse{
					Approved:        true,
					Value:           []byte("temp-pw"),
					RememberSession: remember,
				}, nil
			}),
		})

		// First SSH step prompts UI; second step inside same Connect reuses handshakeCache.
		for step := 1; step <= 2; step++ {
			resp, err := p.Prompt(ctx, PromptRequest{Kind: PromptPassword, Attempt: 1})
			if err != nil || !resp.Approved || string(resp.Value) != "temp-pw" {
				t.Fatalf("step %d = %+v, err=%v", step, resp, err)
			}
		}
		if uiCount != 1 {
			t.Fatalf("uiCount during handshake = %d, want 1", uiCount)
		}

		// After handshake completes, non-session password is wiped; next reconnect prompts again.
		p.ClearHandshake()
		remember = true
		resp, err := p.Prompt(ctx, PromptRequest{Kind: PromptPassword, Attempt: 1})
		if err != nil || !resp.Approved || uiCount != 2 {
			t.Fatalf("after ClearHandshake resp=%+v uiCount=%d err=%v, want uiCount=2", resp, uiCount, err)
		}

		// Now remember=true stored it in sessionCache, so it survives ClearHandshake().
		p.ClearHandshake()
		resp, err = p.Prompt(ctx, PromptRequest{Kind: PromptPassword, Attempt: 1})
		if err != nil || !resp.Approved || string(resp.Value) != "temp-pw" || uiCount != 2 {
			t.Fatalf("session-cached prompt resp=%+v uiCount=%d err=%v, want cached without UI", resp, uiCount, err)
		}
	})

	t.Run("OTP and host key are never cached", func(t *testing.T) {
		uiCount := 0
		p := NewCachingPrompter(CachingPrompterOptions{
			HostKey:        "otp-host",
			SessionCache:   NewSessionSecretCache(),
			HandshakeCache: NewSessionSecretCache(),
			UI: PrompterFunc(func(_ context.Context, req PromptRequest) (PromptResponse, error) {
				uiCount++
				return PromptResponse{Approved: true, Value: []byte("123456"), RememberSession: true}, nil
			}),
		})
		for range 2 {
			if _, err := p.Prompt(ctx, PromptRequest{Kind: PromptOTP, Attempt: 1}); err != nil {
				t.Fatal(err)
			}
			if _, err := p.Prompt(ctx, PromptRequest{Kind: PromptHostKey, Attempt: 1}); err != nil {
				t.Fatal(err)
			}
		}
		if uiCount != 4 {
			t.Fatalf("OTP/HostKey should never be cached: uiCount=%d, want 4", uiCount)
		}
	})
}
