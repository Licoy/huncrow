package llm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

func TestKeyStore(t *testing.T) {
	t.Run("transactions", testKeyTransactions)
	t.Run("rollback and cleanup failures", testKeyCleanupErrors)
	t.Run("namespace", testKeyNamespace)
	t.Run("validation and missing store", testKeyValidation)
	t.Run("concurrent operations", testConcurrentKeyStore)
}

func testKeyTransactions(t *testing.T) {
	k, store := fakeKeyStore(t)
	ctx := t.Context()
	var saved string
	commit := func(ref string) error {
		saved = ref
		return nil
	}
	key := []byte("original-fake-key")
	first, err := k.ReplaceKey(ctx, "provider", "", key, false, func(ref string) error {
		if len(store.values) != 1 || string(store.values[accountFor(t, k, ref)]) != "original-fake-key" {
			t.Fatal("new key was not written before publishing the reference")
		}
		return commit(ref)
	})
	if err != nil || first != saved || len(first) != 32 || string(key) != "original-fake-key" || !allZero(store.setBytes) {
		t.Fatalf("initial write: read ref %q, published %q, error %v", first, saved, err)
	}
	assertKey(t, k, first, "original-fake-key")
	if !allZero(store.getBytes) {
		t.Fatal("temporary result from the secret store was not cleared")
	}

	second, err := k.ReplaceKey(ctx, "provider", first, []byte("replacement-fake-key"), false, func(ref string) error {
		if len(store.values) != 2 || store.values[accountFor(t, k, first)] == nil || store.values[accountFor(t, k, ref)] == nil {
			t.Fatal("replacement must retain the old key until commit succeeds")
		}
		return commit(ref)
	})
	if err != nil || second != saved || first == second || len(store.values) != 1 {
		t.Fatalf("replacement: old ref %q, new ref %q, published %q, error %v", first, second, saved, err)
	}
	assertMissingKey(t, k, first)
	assertKey(t, k, second, "replacement-fake-key")
	checkKeyRollback(t, k, store, second)

	before := store.calls
	kept, err := k.ReplaceKey(ctx, "provider", second, nil, false, commit)
	if err != nil || kept != second || saved != second || store.calls != before {
		t.Fatalf("keep key: ref %q, published %q, calls %d, error %v", kept, saved, store.calls-before, err)
	}
	cleared, err := k.ReplaceKey(ctx, "provider", second, nil, true, func(ref string) error {
		if ref != "" || len(store.values) != 1 {
			t.Fatal("clear must commit an empty reference before retiring the key")
		}
		return commit(ref)
	})
	if err != nil || cleared != "" || saved != "" || len(store.values) != 0 {
		t.Fatalf("clear key: ref %q, published %q, error %v", cleared, saved, err)
	}

	ref, err := k.ReplaceKey(ctx, "provider", "", []byte("delete-fake-key"), false, commit)
	if err != nil {
		t.Fatal(err)
	}
	err = k.DeleteWithCommit(ctx, "provider", ref, func() error {
		if saved != ref || len(store.values) != 1 {
			t.Fatal("delete must commit the removal before deleting the key")
		}
		return commit("")
	})
	if err != nil || saved != "" || len(store.values) != 0 {
		t.Fatalf("delete: published %q, error %v", saved, err)
	}
}

func checkKeyRollback(t *testing.T, k *KeyStore, store *fakeSecrets, oldRef string) {
	t.Helper()
	ctx := t.Context()
	writeErr := errors.New("configuration write failed")
	var rejected string
	_, err := k.ReplaceKey(ctx, "provider", oldRef, []byte("unpublished-fake-key"), false, func(ref string) error {
		rejected = ref
		return writeErr
	})
	if !errors.Is(err, writeErr) || rejected == "" || len(store.values) != 1 {
		t.Fatalf("failed configuration write: rejected ref %q, error %v", rejected, err)
	}
	assertMissingKey(t, k, rejected)
	assertKey(t, k, oldRef, "replacement-fake-key")

	before := store.calls
	_, err = k.ReplaceKey(ctx, "provider", oldRef, nil, true, func(string) error { return writeErr })
	if !errors.Is(err, writeErr) || store.calls != before {
		t.Fatalf("failed clear accessed the old key: %v", err)
	}
	err = k.DeleteWithCommit(ctx, "provider", oldRef, func() error { return writeErr })
	if !errors.Is(err, writeErr) || store.calls != before {
		t.Fatalf("failed delete accessed the old key: %v", err)
	}
}

func testKeyCleanupErrors(t *testing.T) {
	k, store := fakeKeyStore(t)
	ctx := t.Context()
	commit := func(string) error { return nil }
	first, err := k.ReplaceKey(ctx, "provider", "", []byte("prior-fake-key"), false, commit)
	if err != nil {
		t.Fatal(err)
	}
	store.deleteError = fs.ErrPermission
	second, err := k.ReplaceKey(ctx, "provider", first, []byte("new-fake-key"), false, commit)
	if err != nil || second == "" || second == first {
		t.Fatalf("successful commit with cleanup error: new ref %q, error %v", second, err)
	}
	assertKey(t, k, second, "new-fake-key")
	commitErr := errors.New("configuration write failed")
	_, err = k.ReplaceKey(ctx, "provider", second, []byte("rollback-fake-key"), false, func(string) error { return commitErr })
	if !errors.Is(err, commitErr) || !errors.Is(err, ErrKeyStoreUnavailable) || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("failed commit with rollback failure: %v", err)
	}
	var clearedCommitted bool
	clearedRef, err := k.ReplaceKey(ctx, "provider", second, nil, true, func(ref string) error {
		clearedCommitted = ref == ""
		return nil
	})
	if !clearedCommitted || clearedRef != "" || !errors.Is(err, ErrKeyCleanupFailed) || !errors.Is(err, ErrKeyStoreUnavailable) || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("clear with cleanup failure: committed=%t ref=%q err=%v", clearedCommitted, clearedRef, err)
	}
	var deleteCommitted bool
	err = k.DeleteWithCommit(ctx, "provider", second, func() error {
		deleteCommitted = true
		return nil
	})
	if !deleteCommitted || !errors.Is(err, ErrKeyCleanupFailed) || !errors.Is(err, ErrKeyStoreUnavailable) || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("delete with cleanup failure: committed=%t err=%v", deleteCommitted, err)
	}
	store.deleteError = ErrSecretNotFound
	if err := k.DeleteWithCommit(ctx, "provider", second, func() error { return nil }); err != nil {
		t.Fatalf("delete with missing secret should succeed, got %v", err)
	}
	store.deleteError = nil
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	store.onSet = cancel
	before := len(store.values)
	_, err = k.ReplaceKey(ctx, "provider", second, []byte("canceled-fake-key"), false, func(string) error {
		t.Error("commit called after cancellation")
		return nil
	})
	if !errors.Is(err, context.Canceled) || len(store.values) != before {
		t.Fatalf("canceled key write was not rolled back: %v", err)
	}
}

func testKeyNamespace(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	store := &fakeSecrets{values: make(map[string][]byte)}
	a, err := NewKeyStore(filepath.Join(link, "future", "userdata"), store)
	if err != nil {
		t.Fatal(err)
	}
	if store.calls != 0 {
		t.Fatal("NewKeyStore accessed secrets")
	}
	ref, err := a.ReplaceKey(t.Context(), "provider", "", []byte("namespaced-fake-key"), false, func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for account := range store.values {
		if matched := regexp.MustCompile(`^ai\.provider\.[0-9a-f]{64}\.[0-9a-f]{32}$`).MatchString(account); !matched || len(account) > 256 {
			t.Errorf("invalid account name: %q", account)
		}
	}
	canonical := filepath.Join(root, "future", "userdata")
	if err := os.MkdirAll(canonical, 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := NewKeyStore(canonical, store)
	if err != nil {
		t.Fatal(err)
	}
	assertKey(t, b, ref, "namespaced-fake-key")
	if _, err := b.Load(t.Context(), "different-provider", ref); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("other provider shared the namespace: %v", err)
	}
	c, err := NewKeyStore(filepath.Join(root, "other-data"), store)
	if err != nil {
		t.Fatal(err)
	}
	assertMissingKey(t, c, ref)
}

func testKeyValidation(t *testing.T) {
	k, store := fakeKeyStore(t)
	ctx := t.Context()
	noCommit := func(string) error { t.Error("unexpected commit"); return nil }
	for _, key := range [][]byte{make([]byte, MaxAPIKeyBytes+1), []byte("bad\x00key")} {
		if _, err := k.ReplaceKey(ctx, "provider", "", key, false, noCommit); !errors.Is(err, fs.ErrInvalid) || store.calls != 0 {
			t.Errorf("invalid key accessed the store: %v", err)
		}
	}
	key := strings.Repeat("k", MaxAPIKeyBytes)
	ref, err := k.ReplaceKey(ctx, "provider", "", []byte(key), false, func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	assertKey(t, k, ref, key)
	if _, err := k.Load(ctx, "provider", strings.Repeat("r", 256)); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("overlong ref error: %v", err)
	}
	for _, systemErr := range []error{errors.ErrUnsupported, fs.ErrPermission} {
		store.getError = systemErr
		if _, err := k.Load(ctx, "provider", ref); !errors.Is(err, ErrKeyStoreUnavailable) || !errors.Is(err, systemErr) {
			t.Errorf("Get(%v) error = %v", systemErr, err)
		}
	}
	store.setError = errors.New("write error contains fake-write-key")
	if _, err := k.ReplaceKey(ctx, "provider", ref, []byte("fake-write-key"), false, noCommit); !errors.Is(err, ErrKeyStoreUnavailable) || strings.Contains(err.Error(), "fake-write-key") {
		t.Fatalf("unredacted store error: %v", err)
	}
	withoutStore, err := NewKeyStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	assertKey(t, withoutStore, "", "")
	if _, err := withoutStore.Load(ctx, "provider", ref); !errors.Is(err, ErrKeyStoreUnavailable) || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("missing store error = %v", err)
	}
}

type fakeSecrets struct {
	mu                              sync.Mutex
	values                          map[string][]byte
	calls                           int
	getBytes, setBytes              []byte
	getError, setError, deleteError error
	onSet                           func()
}

func (f *fakeSecrets) Get(account string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.getError != nil {
		return nil, f.getError
	}
	value, ok := f.values[account]
	if !ok {
		return nil, fmt.Errorf("missing entry: %w", ErrSecretNotFound)
	}
	f.getBytes = bytes.Clone(value)
	return f.getBytes, nil
}

func (f *fakeSecrets) Set(account string, value []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.setError != nil {
		return f.setError
	}
	f.setBytes = value // Observe the call buffer after return without using it as stored data.
	f.values[account] = bytes.Clone(value)
	if f.onSet != nil {
		f.onSet()
	}
	return nil
}

func (f *fakeSecrets) Delete(account string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.deleteError != nil {
		return f.deleteError
	}
	delete(f.values, account)
	return nil
}

func fakeKeyStore(t *testing.T) (*KeyStore, *fakeSecrets) {
	t.Helper()
	store := &fakeSecrets{values: make(map[string][]byte)}
	k, err := NewKeyStore(t.TempDir(), store)
	if err != nil || store.calls != 0 {
		t.Fatalf("initialize key store: %v, %d calls", err, store.calls)
	}
	return k, store
}

func accountFor(t *testing.T, k *KeyStore, ref string) string {
	t.Helper()
	account, err := k.account("provider", ref)
	if err != nil {
		t.Fatal(err)
	}
	return account
}

func assertKey(t *testing.T, k *KeyStore, ref, want string) {
	t.Helper()
	if got, err := k.Load(t.Context(), "provider", ref); err != nil || got != want {
		t.Fatalf("could not load expected test key: %v", err)
	}
}

func assertMissingKey(t *testing.T, k *KeyStore, ref string) {
	t.Helper()
	if _, err := k.Load(t.Context(), "provider", ref); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("Load() error = %v, want ErrSecretNotFound", err)
	}
}

func allZero(value []byte) bool {
	return len(value) > 0 && bytes.Equal(value, make([]byte, len(value)))
}
