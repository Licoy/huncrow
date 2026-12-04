package session

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

// ErrDraftsInUse means a writer already owns the requested drafts.
var ErrDraftsInUse = errors.New("session: drafts are in use")

// DraftOwner reserves one draft store in one state directory. Its methods are
// safe for concurrent use. The caller must Close it after its final Save.
type DraftOwner struct {
	mu         sync.Mutex
	file       *os.File
	path, root string
	style      fsutil.PathStyle
	saved      uint64
}

// ClaimDrafts acquires the workspace's draft ownership without waiting.
// Both absolute local paths and canonical ssh:// URIs are accepted for root.
func ClaimDrafts(dir, root string) (*DraftOwner, error) {
	path, canonRoot, style, err := resolveDraftTarget(dir, root)
	if err != nil {
		return nil, err
	}
	return claimDrafts(path, canonRoot, style)
}

// ClaimWorkspaceDrafts acquires draft ownership for a local or remote workspace,
// using ws.ID() as the store key and ws.Style() to validate draft paths.
func ClaimWorkspaceDrafts(dir string, ws *workspace.Workspace) (*DraftOwner, error) {
	if ws == nil {
		return nil, errors.New("session: drafts require a workspace")
	}
	path, canonRoot, _, err := resolveDraftTarget(dir, ws.ID())
	if err != nil {
		return nil, err
	}
	return claimDrafts(path, canonRoot, ws.Style())
}

// ClaimStandaloneDrafts acquires drafts for files and untitled buffers with no
// workspace. With recoverOnly it returns nil when there is nothing to restore.
func ClaimStandaloneDrafts(dir string, recoverOnly bool) (*DraftOwner, error) {
	if dir == "" {
		return nil, errors.New("session: standalone drafts require a state directory")
	}
	path := filepath.Join(dir, "standalone-drafts", "snapshot.json")
	if recoverOnly {
		snapshot, err := readDrafts(path, "", fsutil.LocalStyle())
		if err != nil || len(snapshot.Drafts) == 0 {
			return nil, err
		}
	}
	return claimDrafts(path, "", fsutil.LocalStyle())
}

func claimDrafts(path, root string, style fsutil.PathStyle) (*DraftOwner, error) {
	draftDir := filepath.Dir(path)
	if err := os.MkdirAll(draftDir, 0o700); err != nil {
		return nil, err
	}
	if err := checkPrivateDraftPath(draftDir, true); err != nil {
		return nil, err
	}
	file, err := openDraftLock(path + ".lock")
	if err != nil {
		return nil, err
	}
	if err := lockDraftFile(file); err != nil {
		return nil, errors.Join(fmt.Errorf("lock drafts at %q: %w", path, err), file.Close())
	}
	return &DraftOwner{file: file, path: path, root: root, style: style}, nil
}

func openDraftLock(path string) (*os.File, error) {
	if err := checkPrivateDraftPath(path, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := checkPrivateDraftPath(path, false); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

// Load reads the last committed snapshot while holding ownership.
func (d *DraftOwner) Load() (DraftSnapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.file == nil {
		return DraftSnapshot{}, fs.ErrClosed
	}
	return readDrafts(d.path, d.root, d.style)
}

// Save atomically replaces the snapshot if its sequence is higher, including
// when an empty snapshot clears all drafts.
func (d *DraftOwner) Save(snapshot DraftSnapshot) error {
	return d.save(snapshot, false)
}

// Flush synchronously saves snapshot and accepts a sequence already saved by
// this owner. Each sequence identifies one immutable snapshot for the owner.
func (d *DraftOwner) Flush(snapshot DraftSnapshot) error {
	return d.save(snapshot, true)
}

func (d *DraftOwner) save(snapshot DraftSnapshot, flush bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.file == nil {
		return fs.ErrClosed
	}
	if flush && d.saved != 0 && d.saved == snapshot.Sequence {
		return nil
	}
	if err := saveDrafts(d.path, d.root, d.style, snapshot); err != nil {
		return err
	}
	d.saved = snapshot.Sequence
	return nil
}

// Close releases ownership. The private lock file stays in place so that
// successive owners always lock the same file.
func (d *DraftOwner) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.file == nil {
		return nil
	}
	err := errors.Join(unlockDraftFile(d.file), d.file.Close())
	d.file = nil
	return err
}
