// Package snippets loads and manages custom code snippets.
package snippets

import (
	"path/filepath"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

// Level identifies the source and visibility of a snippet.
type Level int

const (
	LevelBuiltin Level = iota
	LevelUser
	LevelProject
)

// Snippet is a code template with its original VS Code body. Callers own the
// slices and must synchronize shared mutations.
type Snippet struct {
	Name        string
	Prefixes    []string // At least one.
	Body        string
	Description string
	Languages   []string // Empty applies to all languages.
	Level       Level
	File        string // Absolute source path, empty for built-ins.
}

// Problem identifies a load failure. An empty Name identifies a file or
// directory rather than an individual snippet.
type Problem struct {
	File string
	Name string
	Err  error
}

// Dirs locates the user snippet directory and the optional workspace root.
// When Workspace is set and remote, project-level snippet I/O uses Workspace
// methods instead of local os.OpenRoot.
type Dirs struct {
	User        string
	ProjectRoot string
	Workspace   *workspace.Workspace
}

func (d Dirs) isRemoteProject() bool {
	return d.Workspace != nil && d.Workspace.IsRemote()
}

func (d Dirs) levelStyle(level Level) fsutil.PathStyle {
	if level == LevelProject && d.Workspace != nil {
		return d.Workspace.Style()
	}
	return fsutil.LocalStyle()
}

// ProjectDir returns the project's snippet directory, or empty without a workspace.
func (d Dirs) ProjectDir() string {
	if d.Workspace != nil {
		root := d.Workspace.Root()
		if root == "" {
			return ""
		}
		return d.Workspace.Style().Join(root, ".huncrow", "snippets")
	}
	if d.ProjectRoot == "" {
		return ""
	}
	return filepath.Join(d.ProjectRoot, ".huncrow", "snippets")
}

// LevelDir returns the directory for level, or empty if unavailable.
func (d Dirs) LevelDir(level Level) string {
	switch level {
	case LevelUser:
		return d.User
	case LevelProject:
		return d.ProjectDir()
	default:
		return ""
	}
}
