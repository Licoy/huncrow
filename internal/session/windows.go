package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/workspace"
)

const openWindowsVersion = 1

// OpenWindow describes one open workspace window saved at quit.
// For single-root folders, remote SSH workspaces, and .code-workspace files,
// Path identifies the workspace and Folders is empty. For untitled multi-root
// workspaces, Folders holds the ordered local folder roots.
type OpenWindow struct {
	Path    string   `json:"path"`
	Folders []string `json:"folders,omitempty"`
}

// openWindows is the record of the workspace windows left open at quit.
type openWindows struct {
	Version int          `json:"version"`
	Folders []string     `json:"folders"` // From the least to the most recently active.
	Windows []OpenWindow `json:"windows,omitempty"`
}

// OpenWindows returns the workspace roots of the windows left open at the
// last quit, from the least to the most recently active. Relative, duplicate
// and vanished local roots are skipped, canonical ssh:// URIs and valid
// .code-workspace files are preserved, and at most [RecentLimit] are returned.
// A missing or invalid record yields none.
func OpenWindows(dir string) []string {
	entries := OpenWindowEntries(dir)
	if len(entries) == 0 {
		return nil
	}
	roots := make([]string, 0, len(entries))
	for _, e := range entries {
		if len(e.Folders) == 0 && e.Path != "" {
			roots = append(roots, e.Path)
		}
	}
	return roots
}

// OpenWindowEntries returns the workspace windows left open at the last quit,
// including untitled multi-root windows, from least to most recently active.
func OpenWindowEntries(dir string) []OpenWindow {
	data, err := os.ReadFile(openWindowsPath(dir))
	if err != nil {
		return nil
	}
	var rec openWindows
	if json.Unmarshal(data, &rec) != nil || rec.Version != openWindowsVersion {
		return nil
	}
	raw := rec.Windows
	if len(raw) == 0 {
		raw = make([]OpenWindow, len(rec.Folders))
		for i, f := range rec.Folders {
			raw[i] = OpenWindow{Path: f}
		}
	}
	out := make([]OpenWindow, 0, min(len(raw), RecentLimit))
	for _, entry := range raw {
		if len(out) == RecentLimit {
			break
		}
		if len(entry.Folders) > 0 {
			valid := make([]string, 0, len(entry.Folders))
			for _, f := range entry.Folders {
				if f == "" || !filepath.IsAbs(f) {
					continue
				}
				f = filepath.Clean(f)
				if slices.ContainsFunc(valid, func(r string) bool { return fsutil.EqualPath(r, f) }) {
					continue
				}
				if info, err := os.Stat(f); err != nil || !info.IsDir() {
					continue
				}
				valid = append(valid, f)
			}
			if len(valid) == 0 {
				continue
			}
			var normalized OpenWindow
			if len(valid) == 1 {
				normalized = OpenWindow{Path: valid[0]}
			} else {
				normalized = OpenWindow{Path: workspace.UntitledID(valid), Folders: valid}
			}
			if slices.ContainsFunc(out, func(e OpenWindow) bool { return equalWorkspaceRoot(e.Path, normalized.Path) }) {
				continue
			}
			out = append(out, normalized)
			continue
		}
		root := entry.Path
		if root == "" {
			continue
		}
		if target, ok := remoteuri.Parse(root); ok {
			canon := target.URI()
			if slices.ContainsFunc(out, func(e OpenWindow) bool { return equalWorkspaceRoot(e.Path, canon) }) {
				continue
			}
			out = append(out, OpenWindow{Path: canon})
			continue
		}
		if strings.HasPrefix(strings.ToLower(root), "ssh://") || workspace.IsUntitledID(root) {
			continue
		}
		if !filepath.IsAbs(root) {
			continue
		}
		root = filepath.Clean(root)
		if slices.ContainsFunc(out, func(e OpenWindow) bool { return equalWorkspaceRoot(e.Path, root) }) {
			continue
		}
		info, err := os.Stat(root)
		if err != nil {
			continue
		}
		if !info.IsDir() && !(info.Mode().IsRegular() && workspace.IsWorkspaceFile(root)) {
			continue
		}
		out = append(out, OpenWindow{Path: root})
	}
	return out
}

// SaveOpenWindows records the workspace roots of the open windows, from the
// least to the most recently active, for [OpenWindows]. No roots removes the
// record.
func SaveOpenWindows(dir string, roots []string) error {
	if len(roots) == 0 {
		return removeFile(openWindowsPath(dir))
	}
	return writeJSON(openWindowsPath(dir), openWindows{Version: openWindowsVersion, Folders: roots})
}

// SaveOpenWindowEntries records the open workspace windows, including untitled
// multi-root windows, for [OpenWindowEntries]. No entries removes the record.
func SaveOpenWindowEntries(dir string, entries []OpenWindow) error {
	if len(entries) == 0 {
		return removeFile(openWindowsPath(dir))
	}
	hasMulti := false
	folders := make([]string, 0, len(entries))
	for _, e := range entries {
		if len(e.Folders) > 0 {
			hasMulti = true
		} else if e.Path != "" {
			folders = append(folders, e.Path)
		}
	}
	rec := openWindows{Version: openWindowsVersion, Folders: folders}
	if hasMulti {
		rec.Windows = entries
	}
	return writeJSON(openWindowsPath(dir), rec)
}

func openWindowsPath(dir string) string {
	return filepath.Join(dir, "open-windows.json")
}
