package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/workspace"
)

func normalizeWorkspaceRoot(root string) (string, error) {
	if workspace.IsUntitledID(root) {
		return root, nil
	}
	if target, ok := remoteuri.Parse(root); ok {
		return target.URI(), nil
	}
	if strings.HasPrefix(strings.ToLower(root), "ssh://") {
		return "", fmt.Errorf("session: invalid SSH workspace URI %q", root)
	}
	return fsutil.Abs(root)
}

func equalWorkspaceRoot(a, b string) bool {
	if workspace.IsUntitledID(a) || workspace.IsUntitledID(b) {
		return a == b
	}
	if remoteuri.IsSSH(a) || remoteuri.IsSSH(b) {
		return remoteuri.Equal(a, b)
	}
	return fsutil.EqualPath(a, b)
}

// RecentLimit is the maximum number of workspaces kept in the recent list.
const RecentLimit = 20

// ponytail: serialize updates within this process. Multiple processes sharing
// a directory would need an interprocess lock around read-modify-write.
var recentMu sync.Mutex

// RecentEntry records an opened workspace. Mutation must be confined to one goroutine.
// It remains comparable so callers and tests can compare entries directly.
type RecentEntry struct {
	Path       string
	Missing    bool
	Opened     time.Time
	foldersKey string // NUL-separated folder paths for untitled multi-root workspaces.
}

type recentEntryJSON struct {
	Path    string    `json:"path"`
	Folders []string  `json:"folders,omitempty"`
	Opened  time.Time `json:"opened"`
}

// Folders returns the ordered folder roots for an untitled multi-root workspace
// entry, or nil for single-folder, remote SSH, and .code-workspace entries.
func (e RecentEntry) Folders() []string {
	if e.foldersKey == "" {
		return nil
	}
	return strings.Split(e.foldersKey, "\x00")
}

// WithFolders returns a copy of e with its untitled multi-root folder list set.
func (e RecentEntry) WithFolders(folders []string) RecentEntry {
	if len(folders) == 0 {
		e.foldersKey = ""
	} else {
		e.foldersKey = strings.Join(folders, "\x00")
	}
	return e
}

func (e RecentEntry) MarshalJSON() ([]byte, error) {
	return json.Marshal(recentEntryJSON{
		Path:    e.Path,
		Folders: e.Folders(),
		Opened:  e.Opened,
	})
}

func (e *RecentEntry) UnmarshalJSON(data []byte) error {
	var raw recentEntryJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	e.Path = raw.Path
	e.Opened = raw.Opened
	e.Missing = false
	if len(raw.Folders) > 0 {
		e.foldersKey = strings.Join(raw.Folders, "\x00")
	} else {
		e.foldersKey = ""
	}
	return nil
}

// Recent returns recently opened workspaces in most-recently-opened order.
// An unreadable or invalid list yields no entries.
func Recent(dir string) []RecentEntry {
	entries, err := readRecent(dir)
	if err != nil {
		return nil
	}
	for i := range entries {
		if remoteuri.IsSSH(entries[i].Path) {
			entries[i].Missing = false
			continue
		}
		if folders := entries[i].Folders(); len(folders) > 0 {
			allMissing := true
			for _, f := range folders {
				if info, err := os.Stat(f); err == nil && info.IsDir() {
					allMissing = false
					break
				}
			}
			entries[i].Missing = allMissing
			continue
		}
		entries[i].Missing = pathMissing(entries[i].Path)
	}
	return entries
}

// AddRecent moves a workspace to the front of the recent list.
func AddRecent(dir, root string) error {
	return AddRecentWorkspace(dir, root, nil)
}

// AddRecentWorkspace moves a folder, .code-workspace file, or untitled
// multi-root workspace (with non-empty folders) to the front of the recent list.
func AddRecentWorkspace(dir, root string, folders []string) error {
	return ReplaceRecentWorkspace(dir, "", root, folders)
}

// ReplaceRecentWorkspace optionally removes oldRoot (for example when mutating
// or saving an untitled multi-root workspace) and moves root to the front of
// the recent list in one atomic update.
func ReplaceRecentWorkspace(dir, oldRoot, root string, folders []string) error {
	path, err := normalizeWorkspaceRoot(root)
	if err != nil {
		return err
	}
	var normFolders []string
	if len(folders) > 0 {
		normFolders = make([]string, 0, len(folders))
		for _, f := range folders {
			abs, ferr := fsutil.Abs(f)
			if ferr != nil {
				return ferr
			}
			if !slices.ContainsFunc(normFolders, func(existing string) bool {
				return fsutil.EqualPath(existing, abs)
			}) {
				normFolders = append(normFolders, abs)
			}
		}
	}
	var normOld string
	if oldRoot != "" {
		normOld, _ = normalizeWorkspaceRoot(oldRoot)
	}

	recentMu.Lock()
	defer recentMu.Unlock()
	entries, err := readRecent(dir)
	if err != nil {
		return err
	}
	if normOld != "" {
		entries = withoutRecent(entries, normOld)
	}
	entries = withoutRecent(entries, path)
	entry := RecentEntry{Path: path, Opened: time.Now().UTC()}.WithFolders(normFolders)
	entries = append([]RecentEntry{entry}, entries...)
	if len(entries) > RecentLimit {
		entries = entries[:RecentLimit]
	}
	if err := writeJSON(recentFilePath(dir), entries); err != nil {
		return err
	}
	return removeFile(folderClosedPath(dir))
}

// FolderClosed reports whether the last workspace was closed by the user
// rather than left open, so that the next launch starts without a folder.
// Opening a workspace ([AddRecent]) clears it.
func FolderClosed(dir string) bool {
	_, err := os.Stat(folderClosedPath(dir))
	return err == nil
}

// MarkFolderClosed records that the user closed the workspace; see
// [FolderClosed].
func MarkFolderClosed(dir string) error {
	recentMu.Lock()
	defer recentMu.Unlock()
	return writeJSON(folderClosedPath(dir), struct {
		ClosedAt time.Time `json:"closedAt"`
	}{time.Now().UTC().Truncate(time.Second)})
}

func folderClosedPath(dir string) string {
	return filepath.Join(dir, "folder-closed.json")
}

// MergeRecent keeps the newest opening for each path, up to [RecentLimit]
// entries, and returns the number of new paths retained in the recent list.
func MergeRecent(dir string, entries []RecentEntry) (int, error) {
	recentMu.Lock()
	defer recentMu.Unlock()
	current, err := readRecent(dir)
	if err != nil || len(entries) == 0 {
		return 0, err
	}
	candidates := slices.Concat(current, entries)
	for i := range candidates {
		if candidates[i].Path == "" {
			return 0, errors.New("session: recent entry has no path")
		}
		absolute, err := normalizeWorkspaceRoot(candidates[i].Path)
		if err != nil {
			return 0, err
		}
		candidates[i].Path = absolute
	}
	original := slices.Clone(candidates[:len(current)])
	slices.SortStableFunc(candidates, func(a, b RecentEntry) int {
		return b.Opened.Compare(a.Opened)
	})
	merged := make([]RecentEntry, 0, min(len(candidates), RecentLimit))
	added := 0
	for _, entry := range candidates {
		if containsRecent(merged, entry.Path) {
			continue
		}
		merged = append(merged, entry)
		if !containsRecent(original, entry.Path) {
			added++
		}
		if len(merged) == RecentLimit {
			break
		}
	}
	if err := writeJSON(recentFilePath(dir), merged); err != nil {
		return 0, err
	}
	return added, nil
}

func containsRecent(entries []RecentEntry, path string) bool {
	return slices.ContainsFunc(entries, func(entry RecentEntry) bool {
		return equalWorkspaceRoot(entry.Path, path)
	})
}

// RemoveRecent removes a workspace from the recent list if it is present.
func RemoveRecent(dir, root string) error {
	path, err := normalizeWorkspaceRoot(root)
	if err != nil {
		return err
	}

	recentMu.Lock()
	defer recentMu.Unlock()
	entries, err := readRecent(dir)
	if err != nil {
		return err
	}
	count := len(entries)
	entries = withoutRecent(entries, path)
	if len(entries) == count {
		return nil
	}
	return writeJSON(recentFilePath(dir), entries)
}

// ClearRecent removes the recent list, including any invalid list on disk.
func ClearRecent(dir string) error {
	recentMu.Lock()
	defer recentMu.Unlock()
	return removeFile(recentFilePath(dir))
}

func recentFilePath(dir string) string {
	return filepath.Join(dir, "recent.json")
}

func readRecent(dir string) ([]RecentEntry, error) {
	path := recentFilePath(dir)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []RecentEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	for index, entry := range entries {
		if entry.Path == "" {
			return nil, fmt.Errorf("decode %s: recent entry %d has no path", path, index)
		}
	}
	return entries, nil
}

func withoutRecent(entries []RecentEntry, absolutePath string) []RecentEntry {
	return slices.DeleteFunc(entries, func(entry RecentEntry) bool {
		return equalWorkspaceRoot(entry.Path, absolutePath)
	})
}
