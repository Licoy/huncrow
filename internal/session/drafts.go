package session

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/workspace"
)

const draftVersion = 1

// ErrStaleDrafts means that the sequence has already been superseded or saved.
var ErrStaleDrafts = errors.New("session: stale draft snapshot")

// Draft is a dirty buffer, including the last known version of its original file if it has one.
type Draft struct {
	// Untitled is the positive number of an untitled buffer (Untitled-N).
	// Such drafts have no Path or Stamp and must not be External.
	Untitled      int               `json:"untitled,omitempty"`
	External      bool              `json:"external,omitempty"`
	Path          string            `json:"path"`
	Text          string            `json:"text"`
	Encoding      document.Encoding `json:"encoding"`
	EOL           document.EOL      `json:"eol"`
	Stamp         document.Stamp    `json:"stamp"`
	SavedEncoding document.Encoding `json:"savedEncoding,omitempty"`
	SavedEOL      document.EOL      `json:"savedEol,omitempty"`
}

// DraftSnapshot holds all dirty buffers for one draft store. The caller owns Drafts
// and must keep it immutable during SaveDrafts.
type DraftSnapshot struct {
	Sequence uint64  `json:"sequence"`
	Drafts   []Draft `json:"drafts"`
}

type draftFile struct {
	Version int    `json:"version"`
	Root    string `json:"root"`
	DraftSnapshot
}

// LoadDrafts loads a workspace's last committed snapshot without opening any
// of its original files. An uninitialized workspace has sequence zero.
// Both absolute local paths and canonical ssh:// URIs are accepted for root.
func LoadDrafts(dir, root string) (DraftSnapshot, error) {
	path, canonRoot, style, err := resolveDraftTarget(dir, root)
	if err != nil {
		return DraftSnapshot{}, err
	}
	return readDrafts(path, canonRoot, style)
}

// LoadWorkspaceDrafts loads a workspace's last committed draft snapshot using
// ws.ID() as the store key and ws.Style() to validate draft paths.
func LoadWorkspaceDrafts(dir string, ws *workspace.Workspace) (DraftSnapshot, error) {
	if ws == nil {
		return DraftSnapshot{}, errors.New("session: drafts require a workspace")
	}
	path, canonRoot, _, err := resolveDraftTarget(dir, ws.ID())
	if err != nil {
		return DraftSnapshot{}, err
	}
	return readDrafts(path, canonRoot, ws.Style())
}

// SaveDrafts is a one-off write. A live editor holds a DraftOwner from before
// loading drafts until it has stopped allocating and writing snapshots.
func SaveDrafts(dir, root string, snapshot DraftSnapshot) (err error) {
	owner, err := ClaimDrafts(dir, root)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, owner.Close()) }()
	return owner.Save(snapshot)
}

// SaveWorkspaceDrafts is a one-off write for a local or remote workspace using
// ws.ID() as the store key and ws.Style() to validate draft paths.
func SaveWorkspaceDrafts(dir string, ws *workspace.Workspace, snapshot DraftSnapshot) (err error) {
	owner, err := ClaimWorkspaceDrafts(dir, ws)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, owner.Close()) }()
	return owner.Save(snapshot)
}

func saveDrafts(path, root string, style fsutil.PathStyle, snapshot DraftSnapshot) error {
	if err := validateDraftsWithStyle(root, snapshot.Drafts, style); err != nil {
		return err
	}
	current, err := readDrafts(path, root, style)
	if err != nil {
		return err
	}
	if snapshot.Sequence <= current.Sequence {
		return fmt.Errorf("%w: have %d, received %d", ErrStaleDrafts, current.Sequence, snapshot.Sequence)
	}
	return writeJSON(path, draftFile{Version: draftVersion, Root: root, DraftSnapshot: snapshot})
}

func draftFilePath(dir, root string) (string, error) {
	path, _, _, err := resolveDraftTarget(dir, root)
	return path, err
}

func resolveDraftTarget(dir, root string) (filePath, canonRoot string, style fsutil.PathStyle, err error) {
	if dir == "" {
		return "", "", fsutil.LocalStyle(), errors.New("session: drafts require a state directory and an absolute workspace root")
	}
	if workspace.IsUntitledID(root) {
		sum := sha256.Sum256([]byte(root))
		return filepath.Join(dir, "drafts", fmt.Sprintf("%x.json", sum)), root, fsutil.LocalStyle(), nil
	}
	if target, ok := remoteuri.Parse(root); ok {
		canon := target.URI()
		sum := sha256.Sum256([]byte(canon))
		return filepath.Join(dir, "drafts", fmt.Sprintf("%x.json", sum)), canon, fsutil.POSIXStyle(), nil
	}
	if strings.HasPrefix(strings.ToLower(root), "ssh://") || !validDraftPathWithStyle(root, fsutil.LocalStyle()) {
		return "", "", fsutil.LocalStyle(), errors.New("session: drafts require a state directory and an absolute workspace root")
	}
	canon := filepath.Clean(root)
	sum := sha256.Sum256([]byte(canon))
	return filepath.Join(dir, "drafts", fmt.Sprintf("%x.json", sum)), canon, fsutil.LocalStyle(), nil
}

func readDrafts(path, root string, style fsutil.PathStyle) (DraftSnapshot, error) {
	if err := checkPrivateDraftPath(filepath.Dir(path), true); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return DraftSnapshot{}, nil
		}
		return DraftSnapshot{}, err
	}
	if err := checkPrivateDraftPath(path, false); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return DraftSnapshot{}, nil
		}
		return DraftSnapshot{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return DraftSnapshot{}, err
	}
	var file draftFile
	if err := json.Unmarshal(data, &file); err != nil {
		return DraftSnapshot{}, fmt.Errorf("%w: %s: %w", ErrCorrupt, path, err)
	}
	if file.Version != draftVersion || file.Root != root || file.Sequence == 0 {
		return DraftSnapshot{}, fmt.Errorf("%w: invalid draft header in %s", ErrCorrupt, path)
	}
	if err := validateDraftsWithStyle(root, file.Drafts, style); err != nil {
		return DraftSnapshot{}, fmt.Errorf("%w: %s: %w", ErrCorrupt, path, err)
	}
	return file.DraftSnapshot, nil
}

func checkPrivateDraftPath(path string, directory bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	mode := info.Mode()
	if (directory && !mode.IsDir()) || (!directory && !mode.IsRegular()) ||
		(runtime.GOOS != "windows" && mode.Perm()&0o077 != 0) {
		return fmt.Errorf("session: draft path is not private: %s", path)
	}
	return nil
}

func validateDraftsWithStyle(root string, drafts []Draft, style fsutil.PathStyle) error {
	seenPaths := make(map[string]bool, len(drafts))
	seenUntitled := make(map[int]bool)
	for _, d := range drafts {
		if d.Untitled != 0 {
			if d.Untitled < 0 || d.Path != "" || d.Stamp != (document.Stamp{}) || d.External ||
				!utf8.ValidString(d.Text) || seenUntitled[d.Untitled] {
				return fmt.Errorf("session: invalid or duplicate untitled draft %d", d.Untitled)
			}
			seenUntitled[d.Untitled] = true
			continue
		}
		if !validDraftPathWithStyle(d.Path, style) || style.Clean(d.Path) != d.Path || !utf8.ValidString(d.Text) || seenPaths[d.Path] {
			return fmt.Errorf("session: invalid or duplicate draft for %q", d.Path)
		}
		if root == "" && (!d.External || d.Stamp.WorkspaceTarget != "") {
			return fmt.Errorf("session: invalid standalone source for %q", d.Path)
		}
		seenPaths[d.Path] = true
	}
	return nil
}

func validDraftPathWithStyle(path string, style fsutil.PathStyle) bool {
	return style.IsAbs(path) && utf8.ValidString(path) && !strings.ContainsRune(path, 0)
}
