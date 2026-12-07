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
	"syscall"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remoteuri"
)

// RecentFilesLimit is the maximum number of files kept in the recent files list.
const RecentFilesLimit = 30

var recentFilesMu sync.Mutex

// RecentFileEntry records a recently opened file. Mutation must be confined to one goroutine.
type RecentFileEntry struct {
	Path      string    `json:"path"`
	Workspace string    `json:"workspace,omitempty"`
	Missing   bool      `json:"-"` // Computed when RecentFiles reads the list.
	Opened    time.Time `json:"opened"`
}

func normalizeRecentFilePath(path string) (string, error) {
	if target, ok := remoteuri.Parse(path); ok {
		return target.URI(), nil
	}
	if strings.HasPrefix(strings.ToLower(path), "ssh://") {
		return "", fmt.Errorf("session: invalid SSH file URI %q", path)
	}
	return fsutil.Abs(path)
}

func equalRecentFilePath(a, b string) bool {
	if remoteuri.IsSSH(a) || remoteuri.IsSSH(b) {
		return remoteuri.Equal(a, b)
	}
	return fsutil.EqualPath(a, b)
}

func filePathMissing(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
	}
	return info.IsDir()
}

// RecentFiles returns recently opened files in most-recently-opened order.
// An unreadable or invalid list yields no entries.
func RecentFiles(dir string) []RecentFileEntry {
	entries, err := readRecentFiles(dir)
	if err != nil {
		return nil
	}
	for i := range entries {
		if remoteuri.IsSSH(entries[i].Path) {
			entries[i].Missing = false
			continue
		}
		entries[i].Missing = filePathMissing(entries[i].Path)
	}
	return entries
}

// AddRecentFile moves filePath to the front of the recent files list.
func AddRecentFile(dir, filePath, workspaceID string) error {
	path, err := normalizeRecentFilePath(filePath)
	if err != nil {
		return err
	}
	ws := ""
	if workspaceID != "" {
		if normalized, err := normalizeWorkspaceRoot(workspaceID); err == nil {
			ws = normalized
		}
	}

	recentFilesMu.Lock()
	defer recentFilesMu.Unlock()
	entries, err := readRecentFiles(dir)
	if err != nil {
		return err
	}
	entries = withoutRecentFile(entries, path)
	entries = append([]RecentFileEntry{{Path: path, Workspace: ws, Opened: time.Now().UTC()}}, entries...)
	if len(entries) > RecentFilesLimit {
		entries = entries[:RecentFilesLimit]
	}
	return writeJSON(recentFilesFilePath(dir), entries)
}

// RemoveRecentFile removes filePath from the recent files list if it is present.
func RemoveRecentFile(dir, filePath string) error {
	path, err := normalizeRecentFilePath(filePath)
	if err != nil {
		return err
	}

	recentFilesMu.Lock()
	defer recentFilesMu.Unlock()
	entries, err := readRecentFiles(dir)
	if err != nil {
		return err
	}
	count := len(entries)
	entries = withoutRecentFile(entries, path)
	if len(entries) == count {
		return nil
	}
	return writeJSON(recentFilesFilePath(dir), entries)
}

// ClearRecentFiles removes the recent files list, including any invalid list on disk.
func ClearRecentFiles(dir string) error {
	recentFilesMu.Lock()
	defer recentFilesMu.Unlock()
	return removeFile(recentFilesFilePath(dir))
}

func recentFilesFilePath(dir string) string {
	return filepath.Join(dir, "recent-files.json")
}

func readRecentFiles(dir string) ([]RecentFileEntry, error) {
	path := recentFilesFilePath(dir)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []RecentFileEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	for index, entry := range entries {
		if entry.Path == "" {
			return nil, fmt.Errorf("decode %s: recent file entry %d has no path", path, index)
		}
	}
	return entries, nil
}

func withoutRecentFile(entries []RecentFileEntry, target string) []RecentFileEntry {
	return slices.DeleteFunc(entries, func(entry RecentFileEntry) bool {
		return equalRecentFilePath(entry.Path, target)
	})
}
