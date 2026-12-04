package llm

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// SecretStore abstracts the system key store. Implementations shared by
// multiple KeyStores must be concurrent-safe. Get returns caller-owned bytes
// and reports missing entries with ErrSecretNotFound. Set copies any bytes it
// retains after returning.
type SecretStore interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

// KeyStore serializes operations in one user data directory. Commit callbacks
// must not call back into the same KeyStore. They own the configuration write
// and must return an error only if the write did not take effect.
type KeyStore struct {
	dir   string
	store SecretStore
	mu    sync.Mutex
}

// NewKeyStore resolves the data directory without touching the secret store.
// A nil store is allowed for startup and endpoints that use no key.
func NewKeyStore(userDataDir string, store SecretStore) (*KeyStore, error) {
	if userDataDir == "" {
		return nil, fs.ErrInvalid
	}
	abs, err := filepath.Abs(userDataDir)
	if err != nil {
		return nil, err
	}
	dir, err := resolveDataDir(abs)
	if err != nil {
		return nil, err
	}
	return &KeyStore{dir: dir, store: store}, nil
}

func resolveDataDir(dir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	// Resolve a missing path through its nearest existing ancestor, as netproxy does.
	if _, statErr := os.Lstat(dir); !errors.Is(statErr, fs.ErrNotExist) {
		return "", err
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return "", err
	}
	resolved, err = resolveDataDir(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(dir)), nil
}

func (k *KeyStore) account(providerID, ref string) (string, error) {
	if ref == "" {
		return "", nil
	}
	const prefix = "ai.provider."
	const maxRefBytes = 256 - len(prefix) - sha256.Size*2 - 1
	if providerID == "" || strings.ContainsRune(providerID, 0) || len(ref) > maxRefBytes || strings.ContainsRune(ref, 0) {
		return "", fs.ErrInvalid
	}
	digest := sha256.Sum256([]byte(k.dir + "\x00" + providerID))
	return fmt.Sprintf("%s%x.%s", prefix, digest, ref), nil
}

// Load reads the referenced API key. An empty ref denotes no authentication.
func (k *KeyStore) Load(ctx context.Context, providerID, ref string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	account, err := k.account(providerID, ref)
	if err != nil || account == "" {
		return "", err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if k.store == nil {
		return "", keyStoreError(errors.ErrUnsupported)
	}
	value, err := k.store.Get(account)
	defer clear(value)
	if canceled := ctx.Err(); canceled != nil {
		return "", canceled
	}
	if errors.Is(err, ErrSecretNotFound) {
		return "", ErrSecretNotFound
	}
	if err != nil {
		return "", keyStoreError(err)
	}
	if len(value) == 0 || !validKey(value) {
		return "", fmt.Errorf("%w: invalid stored API key", ErrKeyStoreUnavailable)
	}
	return string(value), nil
}

// ReplaceKey writes a new key before publishing its ref via commit. A failed
// commit rolls back the new entry. A successful commit retires the old entry
// when the key was replaced or explicitly cleared.
func (k *KeyStore) ReplaceKey(ctx context.Context, providerID, oldRef string, newKey []byte, clearOld bool, commit func(string) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if commit == nil || !validKey(newKey) {
		return "", fs.ErrInvalid
	}
	oldAccount, err := k.account(providerID, oldRef)
	if err != nil {
		return "", err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(newKey) == 0 {
		if !clearOld {
			if err := commit(oldRef); err != nil {
				return "", err
			}
			return oldRef, nil
		}
		return "", k.commitRemoval(oldAccount, func() error { return commit("") })
	}
	ref, newAccount, err := k.writeKey(providerID, newKey)
	if err != nil {
		return "", err
	}
	if err = ctx.Err(); err == nil {
		err = commit(ref)
	}
	if err != nil {
		if rollbackErr := k.deleteKey(newAccount); rollbackErr != nil {
			err = errors.Join(err, fmt.Errorf("rollback of new API key: %w", rollbackErr))
		}
		return "", err
	}
	k.retireKey(oldAccount)
	return ref, nil
}

func (k *KeyStore) writeKey(providerID string, newKey []byte) (ref, account string, err error) {
	var random [16]byte
	rand.Read(random[:])
	ref = hex.EncodeToString(random[:])
	account, err = k.account(providerID, ref)
	if err != nil {
		return "", "", err
	}
	if k.store == nil {
		return "", "", keyStoreError(errors.ErrUnsupported)
	}
	value := bytes.Clone(newKey)
	defer clear(value)
	if err := k.store.Set(account, value); err != nil {
		// Avoid exposing the submitted key in a diagnostic from the adapter.
		if bytes.Contains([]byte(err.Error()), value) {
			return "", "", ErrKeyStoreUnavailable
		}
		return "", "", keyStoreError(err)
	}
	return ref, account, nil
}

// DeleteWithCommit deletes the configuration first, then retires the key.
// If the configuration commit succeeds but removing the key from the secret
// store fails, it returns an error wrapping ErrKeyCleanupFailed.
func (k *KeyStore) DeleteWithCommit(ctx context.Context, providerID, oldRef string, commit func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if commit == nil {
		return fs.ErrInvalid
	}
	account, err := k.account(providerID, oldRef)
	if err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return k.commitRemoval(account, commit)
}

func (k *KeyStore) commitRemoval(account string, commit func() error) error {
	if err := commit(); err != nil {
		return err
	}
	if err := k.deleteKey(account); err != nil {
		slog.Warn("llm: could not remove retired API key from the secret store")
		return fmt.Errorf("%w: %w", ErrKeyCleanupFailed, err)
	}
	return nil
}

func (k *KeyStore) retireKey(account string) {
	if k.deleteKey(account) != nil {
		slog.Warn("llm: could not remove retired API key from the secret store")
	}
}

func (k *KeyStore) deleteKey(account string) error {
	if account == "" {
		return nil
	}
	if k.store == nil {
		return keyStoreError(errors.ErrUnsupported)
	}
	err := k.store.Delete(account)
	if err != nil && !errors.Is(err, ErrSecretNotFound) {
		return keyStoreError(err)
	}
	return nil
}

func keyStoreError(err error) error {
	return fmt.Errorf("%w: %w", ErrKeyStoreUnavailable, err)
}

func validKey(key []byte) bool {
	return len(key) <= MaxAPIKeyBytes && bytes.IndexByte(key, 0) < 0
}
