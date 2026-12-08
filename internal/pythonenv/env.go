// Package pythonenv discovers, resolves, validates, and builds terminal
// execution commands for Python environments across macOS, Linux, and Windows.
package pythonenv

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// Source classifies where a Python environment came from.
type Source string

const (
	SourceConfigured Source = "configured"
	SourceVSCode     Source = "vscode"
	SourceWorkspace  Source = "workspace"
	SourceVirtualEnv Source = "venv"
	SourceConda      Source = "conda"
	SourcePyenv      Source = "pyenv"
	SourcePoetry     Source = "poetry"
	SourceUV         Source = "uv"
	SourceSystem     Source = "system"
)

// Env describes a resolved or discovered Python interpreter environment.
// Values are immutable snapshots safe to read across goroutines.
type Env struct {
	// Path is the cleaned path to the Python executable. Symlinks are not
	// dereferenced so PEP 405 virtual environments remain active.
	Path string
	// Root is the virtual or Conda environment root directory, or empty for
	// standalone/system interpreters.
	Root string
	// Name is a concise identifier such as ".venv", "ml", or "3.12.4".
	Name string
	// Version is the detected Python version (e.g. "3.12.4"), or empty if unknown.
	Version string
	// Source identifies how the environment was configured or discovered.
	Source Source
	// IsConda reports whether the environment has Conda metadata.
	IsConda bool
}

// DisplayName returns a human-readable label suitable for pickers and tooltips.
func (e Env) DisplayName() string {
	name := strings.TrimSpace(e.Name)
	ver := strings.TrimSpace(e.Version)
	distinctName := name != "" && !isGenericBinaryName(name)
	switch {
	case ver != "" && distinctName && !strings.Contains(name, ver):
		return fmt.Sprintf("Python %s (%s)", ver, name)
	case ver != "" && distinctName:
		return "Python " + name
	case ver != "":
		return "Python " + ver
	case distinctName:
		return name
	case name != "":
		return name
	default:
		return baseName(e.Path)
	}
}

// ShortLabel returns a compact label suitable for the status bar.
func (e Env) ShortLabel() string {
	name := strings.TrimSpace(e.Name)
	ver := strings.TrimSpace(e.Version)
	distinctName := name != "" && !isGenericBinaryName(name)
	shortVer := shortVersion(ver)
	switch {
	case shortVer != "" && distinctName && !strings.Contains(name, shortVer):
		return fmt.Sprintf("Python %s (%s)", shortVer, name)
	case shortVer != "":
		return "Python " + shortVer
	case distinctName:
		return fmt.Sprintf("Python (%s)", name)
	default:
		return "Python"
	}
}

func isGenericBinaryName(name string) bool {
	lower := strings.ToLower(strings.TrimSuffix(name, ".exe"))
	return lower == "python" || lower == "python3" || lower == "py"
}

func shortVersion(ver string) string {
	parts := strings.Split(ver, ".")
	if len(parts) >= 2 && isDigits(parts[0]) && isDigits(parts[1]) {
		return parts[0] + "." + parts[1]
	}
	return ver
}

func baseName(p string) string {
	slash := strings.ReplaceAll(strings.TrimRight(p, `/\`), `\`, "/")
	if slash == "" {
		return ""
	}
	return path.Base(slash)
}

// IsPythonFile reports whether filePath has a Python script extension (.py).
func IsPythonFile(filePath string) bool {
	if filePath == "" {
		return false
	}
	base := path.Base(strings.ReplaceAll(filePath, `\`, "/"))
	if len(base) <= len(".py") {
		return false
	}
	return strings.EqualFold(path.Ext(base), ".py")
}

// ValidatePath rejects control characters that are unsafe in interpreter paths
// or terminal command lines.
func ValidatePath(raw string) error {
	if strings.ContainsAny(raw, "\x00\r\n") {
		return ErrInvalidPath
	}
	return nil
}

// Sentinel errors returned by Resolve and ResolveEffective.
var (
	ErrEmptyPath          = errors.New("pythonenv: empty interpreter path")
	ErrInvalidPath        = errors.New("pythonenv: path contains invalid control characters")
	ErrNotFound           = errors.New("pythonenv: interpreter or environment path not found")
	ErrNoInterpreterInDir = errors.New("pythonenv: no Python executable found in directory")
	ErrNotExecutable      = errors.New("pythonenv: path is not an executable file")
	ErrNoInterpreter      = errors.New("pythonenv: no Python interpreter found")
)

// ResolveError describes a failure resolving a specific Python path.
type ResolveError struct {
	Path string
	Err  error
}

func (e *ResolveError) Error() string {
	if e.Path == "" {
		return e.Err.Error()
	}
	return fmt.Sprintf("%s: %s", e.Err.Error(), e.Path)
}

func (e *ResolveError) Unwrap() error { return e.Err }
