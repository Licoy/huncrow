package remotessh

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

	"github.com/Licoy/huncrow/internal/remoteuri"
)

const (
	// MaxPasswordBytes matches mygo.Secrets.MaxSecretSize.
	MaxPasswordBytes = 2560

	sshSecretAccountPrefix = "remote.ssh."
	sshSecretRefBytes      = 16
)

var (
	// ErrSecretNotFound indicates no stored SSH password exists for the reference.
	ErrSecretNotFound = errors.New("remotessh: secret not found")
	// ErrSecretStoreUnavailable indicates the system credential store cannot be accessed.
	ErrSecretStoreUnavailable = errors.New("remotessh: secret store unavailable")
	// ErrSecretCleanupFailed indicates removing a retired secret from the store failed.
	ErrSecretCleanupFailed = errors.New("remotessh: failed to remove retired secret")
)

// SecretStore abstracts the platform credential store (macOS Keychain,
// Windows Credential Manager, Linux Secret Service). Implementations must be
// safe for concurrent use. Get returns caller-owned bytes and reports missing
// entries with ErrSecretNotFound.
type SecretStore interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

// CredentialStore persists SSH host passwords in the system credential store,
// keyed by resolved user data directory, canonical host key, and opaque ref.
// CredentialStore is safe for concurrent use.
type CredentialStore struct {
	dir   string
	store SecretStore
	mu    sync.Mutex
}

// NewCredentialStore resolves userDataDir without touching the secret store.
// A nil store is permitted so hosts without saved passwords continue to work.
func NewCredentialStore(userDataDir string, store SecretStore) (*CredentialStore, error) {
	if userDataDir == "" {
		return nil, fs.ErrInvalid
	}
	abs, err := filepath.Abs(userDataDir)
	if err != nil {
		return nil, err
	}
	dir, err := resolveCredentialDataDir(abs)
	if err != nil {
		return nil, err
	}
	return &CredentialStore{dir: dir, store: store}, nil
}

func resolveCredentialDataDir(dir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	if _, statErr := os.Lstat(dir); !errors.Is(statErr, fs.ErrNotExist) {
		return "", err
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return "", err
	}
	resolved, err = resolveCredentialDataDir(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(dir)), nil
}

// NormalizeHostKey canonicalizes an SSH host alias or authority for credential
// lookups, matching settings.NormalizeRemoteSSHHostKey.
func NormalizeHostKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if canon, ok := remoteuri.NormalizeAuthority(trimmed); ok {
		return canon
	}
	if at := strings.LastIndexByte(trimmed, '@'); at > 0 && at+1 < len(trimmed) {
		return trimmed[:at] + "@" + strings.ToLower(trimmed[at+1:])
	}
	return strings.ToLower(trimmed)
}

func (c *CredentialStore) account(hostKey, ref string) (string, error) {
	if ref == "" {
		return "", nil
	}
	norm := NormalizeHostKey(hostKey)
	const maxRefBytes = 256 - len(sshSecretAccountPrefix) - sha256.Size*2 - 1
	if norm == "" || strings.ContainsRune(norm, 0) || len(ref) > maxRefBytes || strings.ContainsRune(ref, 0) {
		return "", fs.ErrInvalid
	}
	digest := sha256.Sum256([]byte(c.dir + "\x00" + norm))
	return fmt.Sprintf("%s%x.%s", sshSecretAccountPrefix, digest, ref), nil
}

// Load reads the persisted password referenced by ref for hostKey. Callers
// should clear the returned slice after use. An empty ref returns nil, nil.
func (c *CredentialStore) Load(ctx context.Context, hostKey, ref string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	account, err := c.account(hostKey, ref)
	if err != nil || account == "" {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.store == nil {
		return nil, secretStoreError(errors.ErrUnsupported)
	}
	value, err := c.store.Get(account)
	if canceled := ctx.Err(); canceled != nil {
		clear(value)
		return nil, canceled
	}
	if errors.Is(err, ErrSecretNotFound) {
		clear(value)
		return nil, ErrSecretNotFound
	}
	if err != nil {
		clear(value)
		return nil, secretStoreError(err)
	}
	if len(value) == 0 || !validPasswordBytes(value) {
		clear(value)
		return nil, fmt.Errorf("%w: invalid stored SSH password", ErrSecretStoreUnavailable)
	}
	return value, nil
}

// ReplacePassword writes a new password before publishing its ref via commit.
// A failed commit rolls back the newly stored secret. A successful commit
// retires oldRef when the password was replaced or explicitly cleared.
func (c *CredentialStore) ReplacePassword(
	ctx context.Context,
	hostKey, oldRef string,
	newPassword []byte,
	clearOld bool,
	commit func(newRef string) error,
) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if commit == nil || !validPasswordBytes(newPassword) {
		return "", fs.ErrInvalid
	}
	oldAccount, err := c.account(hostKey, oldRef)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(newPassword) == 0 {
		if !clearOld {
			if err := commit(oldRef); err != nil {
				return "", err
			}
			return oldRef, nil
		}
		return "", c.commitRemoval(oldAccount, func() error { return commit("") })
	}
	ref, newAccount, err := c.writePassword(hostKey, newPassword)
	if err != nil {
		return "", err
	}
	if err = ctx.Err(); err == nil {
		err = commit(ref)
	}
	if err != nil {
		if rollbackErr := c.deleteSecret(newAccount); rollbackErr != nil {
			err = errors.Join(err, fmt.Errorf("rollback of new SSH password: %w", rollbackErr))
		}
		return "", err
	}
	c.retireSecret(oldAccount)
	return ref, nil
}

// DeleteWithCommit commits the configuration removal first, then deletes the
// retired secret from the system store. If commit succeeds but secret cleanup
// fails, it returns an error wrapping ErrSecretCleanupFailed.
func (c *CredentialStore) DeleteWithCommit(ctx context.Context, hostKey, oldRef string, commit func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if commit == nil {
		return fs.ErrInvalid
	}
	account, err := c.account(hostKey, oldRef)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.commitRemoval(account, commit)
}

func (c *CredentialStore) writePassword(hostKey string, password []byte) (ref, account string, err error) {
	var random [sshSecretRefBytes]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", "", err
	}
	ref = hex.EncodeToString(random[:])
	account, err = c.account(hostKey, ref)
	if err != nil {
		return "", "", err
	}
	if c.store == nil {
		return "", "", secretStoreError(errors.ErrUnsupported)
	}
	value := bytes.Clone(password)
	defer clear(value)
	if err := c.store.Set(account, value); err != nil {
		if bytes.Contains([]byte(err.Error()), value) {
			return "", "", ErrSecretStoreUnavailable
		}
		return "", "", secretStoreError(err)
	}
	return ref, account, nil
}

func (c *CredentialStore) commitRemoval(account string, commit func() error) error {
	if err := commit(); err != nil {
		return err
	}
	if err := c.deleteSecret(account); err != nil {
		slog.Warn("remotessh: could not remove retired SSH password from the secret store")
		return fmt.Errorf("%w: %w", ErrSecretCleanupFailed, err)
	}
	return nil
}

func (c *CredentialStore) retireSecret(account string) {
	if c.deleteSecret(account) != nil {
		slog.Warn("remotessh: could not remove retired SSH password from the secret store")
	}
}

func (c *CredentialStore) deleteSecret(account string) error {
	if account == "" {
		return nil
	}
	if c.store == nil {
		return secretStoreError(errors.ErrUnsupported)
	}
	err := c.store.Delete(account)
	if err != nil && !errors.Is(err, ErrSecretNotFound) {
		return secretStoreError(err)
	}
	return nil
}

func secretStoreError(err error) error {
	return fmt.Errorf("%w: %w", ErrSecretStoreUnavailable, err)
}

func validPasswordBytes(password []byte) bool {
	return len(password) <= MaxPasswordBytes && bytes.IndexByte(password, 0) < 0 && bytes.IndexAny(password, "\r\n") < 0
}

// CacheKey identifies a cached SSH secret within a SessionSecretCache.
// It is a plain comparable value type.
type CacheKey struct {
	HostKey string
	Kind    PromptKind
	KeyPath string
}

func normalizeCacheKey(k CacheKey) CacheKey {
	k.HostKey = NormalizeHostKey(k.HostKey)
	if k.Kind != PromptPassphrase {
		k.KeyPath = ""
	}
	return k
}

// SessionSecretCache keeps temporary SSH passwords and key passphrases in
// memory for the lifetime of a session or connection handshake. All entries
// are wiped with clear() on overwrite, delete, or clear.
// SessionSecretCache is safe for concurrent use.
type SessionSecretCache struct {
	mu      sync.Mutex
	entries map[CacheKey][]byte
}

// NewSessionSecretCache returns an empty in-memory SSH secret cache.
func NewSessionSecretCache() *SessionSecretCache {
	return &SessionSecretCache{
		entries: make(map[CacheKey][]byte),
	}
}

// Get returns a caller-owned copy of the cached secret for key.
func (c *SessionSecretCache) Get(key CacheKey) ([]byte, bool) {
	if c == nil {
		return nil, false
	}
	key = normalizeCacheKey(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	val, ok := c.entries[key]
	if !ok || len(val) == 0 {
		return nil, false
	}
	return bytes.Clone(val), true
}

// Set stores a copy of secret under key, wiping any previous value first.
func (c *SessionSecretCache) Set(key CacheKey, secret []byte) {
	if c == nil {
		return
	}
	key = normalizeCacheKey(key)
	clean := sanitizeAskPassValue(bytes.Clone(secret))
	if len(clean) == 0 {
		clear(clean)
		c.Delete(key)
		return
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[CacheKey][]byte)
	}
	if prev, ok := c.entries[key]; ok {
		clear(prev)
	}
	c.entries[key] = clean
	c.mu.Unlock()
}

// Delete removes and wipes the secret stored under key.
func (c *SessionSecretCache) Delete(key CacheKey) {
	if c == nil {
		return
	}
	key = normalizeCacheKey(key)
	c.mu.Lock()
	if prev, ok := c.entries[key]; ok {
		clear(prev)
		delete(c.entries, key)
	}
	c.mu.Unlock()
}

// ClearHost removes and wipes all secrets associated with hostKey.
func (c *SessionSecretCache) ClearHost(hostKey string) {
	if c == nil {
		return
	}
	norm := NormalizeHostKey(hostKey)
	c.mu.Lock()
	for k, v := range c.entries {
		if k.HostKey == norm {
			clear(v)
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
}

// ClearAll removes and wipes all cached secrets.
func (c *SessionSecretCache) ClearAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	for k, v := range c.entries {
		clear(v)
		delete(c.entries, k)
	}
	c.mu.Unlock()
}

type promptSource uint8

const (
	sourceNone promptSource = iota
	sourceSession
	sourceHandshake
	sourcePersisted
	sourceUser
)

// CachingPrompterOptions configures a CachingPrompter.
// It is a plain value type; mutate on a single goroutine.
type CachingPrompterOptions struct {
	HostKey         string
	SessionCache    *SessionSecretCache
	HandshakeCache  *SessionSecretCache
	HasPersisted    func() bool
	LoadPersisted   func(ctx context.Context) ([]byte, error)
	UpdatePersisted func(ctx context.Context, newPassword []byte) error
	OnPersistError  func(err error)
	UI              Prompter
}

// CachingPrompter wraps an interactive UI Prompter with persisted password
// lookup, per-session and per-handshake in-memory caching, and retry-loop
// protection when a cached or persisted secret is rejected by the server.
// CachingPrompter is safe for concurrent use.
type CachingPrompter struct {
	hostKey         string
	sessionCache    *SessionSecretCache
	handshakeCache  *SessionSecretCache
	hasPersisted    func() bool
	loadPersisted   func(ctx context.Context) ([]byte, error)
	updatePersisted func(ctx context.Context, newPassword []byte) error
	onPersistError  func(err error)
	ui              Prompter

	mu             sync.Mutex
	skipPersisted  bool
	lastSource     promptSource
	lastKey        CacheKey
	pendingPersist []byte
}

// NewCachingPrompter constructs a CachingPrompter with the given options.
func NewCachingPrompter(opts CachingPrompterOptions) *CachingPrompter {
	return &CachingPrompter{
		hostKey:         NormalizeHostKey(opts.HostKey),
		sessionCache:    opts.SessionCache,
		handshakeCache:  opts.HandshakeCache,
		hasPersisted:    opts.HasPersisted,
		loadPersisted:   opts.LoadPersisted,
		updatePersisted: opts.UpdatePersisted,
		onPersistError:  opts.OnPersistError,
		ui:              opts.UI,
	}
}

// ClearHandshake wipes any single-connection handshake cache and uncommitted
// persisted-password updates without affecting SessionCache.
func (p *CachingPrompter) ClearHandshake() {
	if p == nil {
		return
	}
	if p.handshakeCache != nil {
		p.handshakeCache.ClearAll()
	}
	p.mu.Lock()
	clear(p.pendingPersist)
	p.pendingPersist = nil
	p.mu.Unlock()
}

// Prompt resolves req from session cache, handshake cache, or persisted
// storage when eligible; otherwise it falls back to the interactive UI.
func (p *CachingPrompter) Prompt(ctx context.Context, req PromptRequest) (PromptResponse, error) {
	if p == nil {
		return PromptResponse{Approved: false}, ErrCanceled
	}
	if req.Kind != PromptPassword && req.Kind != PromptPassphrase {
		if p.ui == nil {
			return PromptResponse{Approved: false}, ErrCanceled
		}
		return p.ui.Prompt(ctx, req)
	}

	key := normalizeCacheKey(CacheKey{
		HostKey: p.hostKey,
		Kind:    req.Kind,
		KeyPath: req.KeyPath,
	})
	attempt := req.Attempt
	if attempt <= 0 {
		attempt = 1
	}

	p.mu.Lock()
	if attempt >= 2 {
		// OpenSSH asked again within the same process: invalidate the previous
		// cached/persisted secret so we fall through to the interactive prompt.
		if p.sessionCache != nil {
			p.sessionCache.Delete(key)
		}
		if p.handshakeCache != nil {
			p.handshakeCache.Delete(key)
		}
		clear(p.pendingPersist)
		p.pendingPersist = nil
		if p.lastSource == sourcePersisted && p.lastKey == key {
			p.skipPersisted = true
		}
		p.lastSource = sourceNone
		req.AuthRetry = true
	} else {
		if val, ok := p.sessionCache.Get(key); ok {
			p.lastSource = sourceSession
			p.lastKey = key
			p.mu.Unlock()
			return PromptResponse{Approved: true, Value: val}, nil
		}
		if val, ok := p.handshakeCache.Get(key); ok {
			p.lastSource = sourceHandshake
			p.lastKey = key
			p.mu.Unlock()
			return PromptResponse{Approved: true, Value: val}, nil
		}
		tryPersisted := req.Kind == PromptPassword && !p.skipPersisted && p.loadPersisted != nil && p.persistedConfigured()
		if tryPersisted {
			p.mu.Unlock()
			val, err := p.loadPersisted(ctx)
			if err == nil && len(val) > 0 {
				p.mu.Lock()
				p.lastSource = sourcePersisted
				p.lastKey = key
				p.mu.Unlock()
				return PromptResponse{Approved: true, Value: val}, nil
			}
			clear(val)
			if ctx != nil && ctx.Err() != nil {
				return PromptResponse{Approved: false}, ctx.Err()
			}
			p.mu.Lock()
		}
	}

	req.CanSaveSession = true
	if req.Kind == PromptPassword && p.persistedConfigured() {
		req.HasPersisted = true
		if p.skipPersisted {
			req.AuthRetry = true
		}
	}
	ui := p.ui
	p.mu.Unlock()

	if ui == nil {
		return PromptResponse{Approved: false}, ErrCanceled
	}
	resp, err := ui.Prompt(ctx, req)
	if err != nil || !resp.Approved {
		clear(resp.Value)
		return resp, err
	}

	p.mu.Lock()
	p.lastSource = sourceUser
	p.lastKey = key
	if p.handshakeCache != nil {
		p.handshakeCache.Set(key, resp.Value)
	}
	if resp.RememberSession && p.sessionCache != nil {
		p.sessionCache.Set(key, resp.Value)
	}
	clear(p.pendingPersist)
	p.pendingPersist = nil
	if resp.UpdatePersisted && req.Kind == PromptPassword && p.updatePersisted != nil {
		p.pendingPersist = bytes.Clone(resp.Value)
	}
	p.mu.Unlock()

	return resp, nil
}

// OnSSHAuthOutcome updates caches and commits any pending persisted password
// update once an SSH process or session handshake succeeds or fails auth.
func (p *CachingPrompter) OnSSHAuthOutcome(err error) {
	if p == nil {
		return
	}
	if err == nil {
		p.mu.Lock()
		pending := p.pendingPersist
		p.pendingPersist = nil
		update := p.updatePersisted
		onErr := p.onPersistError
		p.mu.Unlock()
		if len(pending) > 0 && update != nil {
			defer clear(pending)
			if updateErr := update(context.Background(), pending); updateErr != nil {
				if onErr != nil {
					onErr(updateErr)
				}
				return
			}
			p.mu.Lock()
			p.skipPersisted = false
			p.mu.Unlock()
		}
		return
	}
	if errors.Is(err, ErrAuthFailed) {
		p.mu.Lock()
		clear(p.pendingPersist)
		p.pendingPersist = nil
		if p.lastKey.Kind != "" {
			if p.sessionCache != nil {
				p.sessionCache.Delete(p.lastKey)
			}
			if p.handshakeCache != nil {
				p.handshakeCache.Delete(p.lastKey)
			}
			if p.lastSource == sourcePersisted {
				p.skipPersisted = true
			}
		}
		p.lastSource = sourceNone
		p.mu.Unlock()
	}
}

func (p *CachingPrompter) persistedConfigured() bool {
	if p.hasPersisted != nil {
		return p.hasPersisted()
	}
	return p.loadPersisted != nil
}
