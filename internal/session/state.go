// Package session persists workspace state and recently opened workspaces.
package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/workspace"
)

const stateVersion = 1

// ErrCorrupt indicates that a workspace state file could not be decoded.
var ErrCorrupt = errors.New("session: state file is corrupt")

// Tab describes an open editor. Mutation must be confined to one goroutine.
type Tab struct {
	External bool `json:"external,omitempty"`
	// Library marks an External tab as a read-only file outside the
	// workspace that language navigation reached.
	Library bool   `json:"library,omitempty"`
	Path    string `json:"path"`   // Absolute file path.
	Pinned  bool   `json:"pinned"` // False for a preview tab.
	// Sticky marks a tab the user pinned to the front of its group, which
	// bulk closes skip; it implies Pinned.
	Sticky       bool    `json:"sticky,omitempty"`
	Group        int     `json:"group"` // Editor group 0 or 1.
	Line         int     `json:"line"`  // Zero-based cursor line.
	Col          int     `json:"col"`   // Zero-based cursor column.
	Scroll       float32 `json:"scroll"`
	MarkdownMode string  `json:"markdownMode,omitempty"` // "", "edit", "split", or "preview".
}

// State holds a workspace snapshot. Mutation must be confined to one goroutine.
type State struct {
	GitBlame    GitBlame `json:"gitBlame,omitzero"`
	GitLog      GitLog   `json:"gitLog,omitzero"`
	Version     int      `json:"version"`
	Root        string   `json:"root"` // Absolute workspace root.
	Tabs        []Tab    `json:"tabs"`
	Active      [2]int   `json:"active"` // Index into Tabs for each editor group, or -1.
	Split       bool     `json:"split"`
	SplitRatio  float32  `json:"splitRatio"` // Zero uses the default of 0.5.
	SidebarW    float32  `json:"sidebarW"`   // Zero uses the default width.
	SidebarOpen bool     `json:"sidebarOpen"`

	StructureW    float32 `json:"structureW"` // Zero uses the default width.
	StructureOpen bool    `json:"structureOpen"`

	AIW    float32 `json:"aiW"` // Zero uses the default width.
	AIOpen bool    `json:"aiOpen"`

	PanelH        float32  `json:"panelH"`
	PanelOpen     bool     `json:"panelOpen"`
	PanelView     string   `json:"panelView"`
	View          string   `json:"view"`
	Expanded      []string `json:"expanded"`                // Slash-separated paths relative to Root.
	ExpandedPaths []string `json:"expandedPaths,omitempty"` // Absolute expanded directory paths for multi-root workspaces.
	RecentFiles   []string `json:"recentFiles,omitempty"`   // Slash-separated paths relative to Root, newest first.
	SearchQuery   string   `json:"searchQuery"`
	// GitChangesTree shows the Git changes grouped by folder.
	GitChangesTree bool `json:"gitChangesTree,omitempty"`
	// GitChangesFlat lists the changes of several repositories together
	// instead of under a heading for each repository.
	GitChangesFlat bool `json:"gitChangesFlat,omitempty"`
	// GitRepo is the Rel of the repository last chosen in the workspace;
	// empty chooses the default.
	GitRepo string `json:"gitRepo,omitempty"`
	// GitRepoPinned keeps the Git view on GitRepo instead of following the
	// repository of the file being edited.
	GitRepoPinned bool `json:"gitRepoPinned,omitempty"`
	// GitReposHintDismissed hides the notice that the workspace holds
	// several repositories.
	GitReposHintDismissed bool      `json:"gitReposHintDismissed,omitempty"`
	GitCommit             GitCommit `json:"gitCommit,omitempty,omitzero"`
	// Legacy update preferences are read for compatibility with old snapshots.
	GitUpdateMethod     string `json:"gitUpdateMethod,omitempty"`
	GitUpdateAutoStash  bool   `json:"gitUpdateAutoStash,omitempty"`
	GitUpdateSkipDialog bool   `json:"gitUpdateSkipDialog,omitempty"`
	// PythonEnv is the workspace's configured Python interpreter or virtual
	// environment path; empty selects automatic detection.
	PythonEnv string `json:"pythonEnv,omitempty"`
}

// GitCommit stores workspace commit options. The zero preference inherits settings.
type GitCommit struct {
	Amend     bool            `json:"amend,omitempty"`
	Signoff   GitCommitChoice `json:"signoff,omitempty"`
	Sign      GitCommitChoice `json:"sign,omitempty"`
	NoVerify  bool            `json:"noVerify,omitempty"`
	Author    string          `json:"author,omitempty"`
	AuthorNow bool            `json:"authorNow,omitempty"`
}

type GitCommitChoice uint8

const (
	GitCommitInherit GitCommitChoice = iota
	GitCommitOff
	GitCommitOn
)

// GitBlame stores the annotation display and matching preferences for a workspace.
type GitBlame struct {
	IgnoreWhitespace bool `json:"ignoreWhitespace,omitempty"`
	DetectMoves      bool `json:"detectMoves,omitempty"`
	HideAuthor       bool `json:"hideAuthor,omitempty"`
	HideDate         bool `json:"hideDate,omitempty"`
	ShowHash         bool `json:"showHash,omitempty"`
	// EveryLine repeats the annotation on each line of a commit's run.
	EveryLine bool `json:"everyLine,omitempty"`
}

// GitLog stores the Git log filters and splitter ratios for one workspace.
type GitLog struct {
	Refs         []string           `json:"refs,omitempty"`
	Authors      []string           `json:"authors,omitempty"`
	Paths        []string           `json:"paths,omitempty"`
	Text         string             `json:"text,omitempty"`
	Date         string             `json:"date,omitempty"`
	Since        string             `json:"since,omitempty"`
	Until        string             `json:"until,omitempty"`
	Head         bool               `json:"head,omitempty"`
	Regex        bool               `json:"regex,omitempty"`
	MatchCase    bool               `json:"matchCase,omitempty"`
	Follow       bool               `json:"follow,omitempty"`
	FileTree     bool               `json:"fileTree,omitempty"`
	BranchRatio  float32            `json:"branchRatio,omitempty"`  // Percent; values ≤ 1 use the default.
	DetailRatio  float32            `json:"detailRatio,omitempty"`  // Percent; values ≤ 1 use the default.
	MessageRatio float32            `json:"messageRatio,omitempty"` // Percent of the detail pane used by the commit message.
	Columns      map[string]float32 `json:"columns,omitempty"`      // Column widths in DIPs; missing or non-positive uses the default.
}

// Load reads a workspace snapshot, dropping tabs whose files have disappeared.
// Missing and corrupt snapshots return an empty state for root.
func Load(dir, root string) (State, error) {
	if remoteuri.IsSSH(root) {
		return loadState(dir, root, func([]Tab) func(Tab) bool {
			return func(Tab) bool { return false }
		})
	}
	return loadState(dir, root, func([]Tab) func(Tab) bool {
		return func(t Tab) bool { return pathMissing(t.Path) }
	})
}

// LoadWorkspace checks restored paths only within the original workspace scope.
func LoadWorkspace(dir string, ws *workspace.Workspace) (State, error) {
	return LoadWorkspaceContext(context.Background(), dir, ws)
}

// LoadWorkspaceContext checks restored paths within the workspace scope using
// StatBatch (and StatExternal for remote external tabs) without calling FileRoot.
func LoadWorkspaceContext(ctx context.Context, dir string, ws *workspace.Workspace) (State, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return loadState(dir, ws.ID(), func(tabs []Tab) func(Tab) bool {
		var wsPaths []string
		for _, t := range tabs {
			if !t.External {
				wsPaths = append(wsPaths, t.Path)
			}
		}
		var stats map[string]workspace.FileStat
		var batchErr error
		if len(wsPaths) > 0 {
			stats, batchErr = ws.StatBatch(ctx, wsPaths)
		}
		style := ws.Style()
		return func(t Tab) bool {
			if t.External {
				if ws.IsRemote() {
					if !style.IsAbs(t.Path) {
						return true
					}
					st, err := ws.StatExternal(ctx, t.Path)
					return err != nil || !st.Exists || !st.IsRegular
				}
				return pathMissing(t.Path)
			}
			if batchErr != nil {
				return true
			}
			st, ok := stats[t.Path]
			return !ok || !st.Exists || !st.IsRegular
		}
	})
}

func loadState(dir, root string, missingFor func([]Tab) func(Tab) bool) (State, error) {
	empty := State{Root: root, Version: stateVersion, Active: [2]int{-1, -1}}
	path, err := stateFilePath(dir, root, runtime.GOOS)
	if err != nil {
		return empty, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	state := empty
	loaded := &state
	if err := json.Unmarshal(data, &loaded); err != nil {
		return empty, fmt.Errorf("%w: %s: %w", ErrCorrupt, path, err)
	}
	if loaded == nil {
		return empty, fmt.Errorf("%w: %s: expected a JSON object", ErrCorrupt, path)
	}
	state.dropMissingTabs(missingFor(state.Tabs))
	state.deduplicateExpanded()
	state.deduplicateRecentFiles()
	return state, nil
}

// Save atomically persists a workspace snapshot under dir.
func Save(dir string, s State) error {
	path, err := stateFilePath(dir, s.Root, runtime.GOOS)
	if err != nil {
		return err
	}
	return writeJSON(path, s)
}

// Delete removes the workspace snapshot if it exists.
func Delete(dir, root string) error {
	path, err := stateFilePath(dir, root, runtime.GOOS)
	if err != nil {
		return err
	}
	return removeFile(path)
}

func stateFilePath(dir, root, goos string) (string, error) {
	if workspace.IsUntitledID(root) {
		sum := sha256.Sum256([]byte(root))
		return filepath.Join(dir, "workspaces", hex.EncodeToString(sum[:8])+".json"), nil
	}
	if target, ok := remoteuri.Parse(root); ok {
		sum := sha256.Sum256([]byte(target.URI()))
		return filepath.Join(dir, "workspaces", hex.EncodeToString(sum[:8])+".json"), nil
	}
	if strings.HasPrefix(strings.ToLower(root), "ssh://") {
		return "", fmt.Errorf("session: invalid SSH workspace URI %q", root)
	}
	root, err := fsutil.Abs(root)
	if err != nil {
		return "", err
	}
	if goos == "darwin" || goos == "windows" {
		root = strings.ToLower(root)
	}
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(dir, "workspaces", hex.EncodeToString(sum[:8])+".json"), nil
}

func (s *State) dropMissingTabs(missing func(Tab) bool) {
	tabs := s.Tabs[:0]
	active := [2]int{-1, -1}
	for i, tab := range s.Tabs {
		if missing(tab) {
			continue
		}
		group := tab.Group
		if group >= 0 && group < len(active) && s.Active[group] == i {
			active[group] = len(tabs)
		}
		tabs = append(tabs, tab)
	}
	s.Tabs, s.Active = tabs, active
}

func (s *State) deduplicateExpanded() {
	seen := make(map[string]bool, len(s.Expanded))
	expanded := s.Expanded[:0]
	for _, path := range s.Expanded {
		if !seen[path] {
			seen[path] = true
			expanded = append(expanded, path)
		}
	}
	s.Expanded = expanded
	if len(s.ExpandedPaths) > 0 {
		seenAbs := make(map[string]bool, len(s.ExpandedPaths))
		expandedAbs := s.ExpandedPaths[:0]
		for _, path := range s.ExpandedPaths {
			if path != "" && !seenAbs[path] {
				seenAbs[path] = true
				expandedAbs = append(expandedAbs, path)
			}
		}
		s.ExpandedPaths = expandedAbs
	}
}

func (s *State) deduplicateRecentFiles() {
	if len(s.RecentFiles) == 0 {
		return
	}
	seen := make(map[string]bool, len(s.RecentFiles))
	recent := s.RecentFiles[:0]
	for _, path := range s.RecentFiles {
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		recent = append(recent, path)
	}
	s.RecentFiles = recent
}

func pathMissing(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func writeJSON(path string, value any) error {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, append(encoded, '\n'), 0o600)
}

func removeFile(path string) error {
	err := os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
