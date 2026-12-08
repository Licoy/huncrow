package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

const (
	// FileExt is the VS Code-compatible multi-root workspace file extension.
	FileExt = ".code-workspace"
	// UntitledIDPrefix identifies an unsaved multi-root workspace session.
	UntitledIDPrefix = "workspace://untitled/"

	maxWorkspaceFileSize = 1 << 20
)

// FolderSpec describes one folder entry in a workspace specification or file.
type FolderSpec struct {
	Path string
	Name string
}

// Folder describes a resolved root folder within an open workspace.
type Folder struct {
	Name string
	Root string
}

// WorkspaceFile represents a parsed .code-workspace JSON/JSONC document.
// Raw retains all top-level keys (such as "settings") so saving updates to
// "folders" preserves user configuration.
type WorkspaceFile struct {
	Path    string
	Folders []FolderSpec
	Raw     map[string]json.RawMessage
}

// IsWorkspaceFile reports whether path has the .code-workspace extension.
func IsWorkspaceFile(path string) bool {
	return path != "" && strings.EqualFold(filepath.Ext(path), FileExt)
}

// IsUntitledID reports whether id identifies an unsaved multi-root workspace.
func IsUntitledID(id string) bool {
	return strings.HasPrefix(id, UntitledIDPrefix) && len(id) > len(UntitledIDPrefix)
}

// UntitledID returns a deterministic canonical identifier for an ordered list
// of local workspace folder roots.
func UntitledID(roots []string) string {
	return untitledIDForOS(roots, runtime.GOOS)
}

func untitledIDForOS(roots []string, goos string) string {
	h := sha256.New()
	for i, root := range roots {
		if i > 0 {
			h.Write([]byte{0})
		}
		clean := filepath.Clean(root)
		if goos == "darwin" || goos == "windows" {
			clean = strings.ToLower(clean)
		}
		h.Write([]byte(clean))
	}
	sum := h.Sum(nil)
	return UntitledIDPrefix + hex.EncodeToString(sum[:12])
}

// WorkspaceFileName returns the base name of a .code-workspace file without
// its extension.
func WorkspaceFileName(path string) string {
	base := filepath.Base(path)
	if strings.EqualFold(filepath.Ext(base), FileExt) {
		return base[:len(base)-len(FileExt)]
	}
	return base
}

type rawWorkspaceFolder struct {
	Path string `json:"path"`
	Name string `json:"name,omitempty"`
}

// ReadWorkspaceFile reads and parses a VS Code-compatible .code-workspace
// JSON/JSONC file.
func ReadWorkspaceFile(path string) (WorkspaceFile, error) {
	if strings.TrimSpace(path) == "" {
		return WorkspaceFile{}, errors.New("workspace: empty workspace file path")
	}
	abs, err := fsutil.Abs(path)
	if err != nil {
		return WorkspaceFile{}, err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	info, err := os.Stat(abs)
	if err != nil {
		return WorkspaceFile{}, err
	}
	if !info.Mode().IsRegular() {
		return WorkspaceFile{}, &fs.PathError{Op: "read workspace file", Path: abs, Err: fsutil.ErrNotRegular}
	}
	if info.Size() > maxWorkspaceFileSize {
		return WorkspaceFile{}, fmt.Errorf("workspace: workspace file %q exceeds 1 MiB", abs)
	}
	f, err := os.Open(abs)
	if err != nil {
		return WorkspaceFile{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxWorkspaceFileSize+1))
	if err != nil {
		return WorkspaceFile{}, err
	}
	if len(data) > maxWorkspaceFileSize {
		return WorkspaceFile{}, fmt.Errorf("workspace: workspace file %q exceeds 1 MiB", abs)
	}
	clean, err := stripJSONC(data)
	if err != nil {
		return WorkspaceFile{}, fmt.Errorf("workspace: parse %q: %w", abs, err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(clean, &raw); err != nil {
		return WorkspaceFile{}, fmt.Errorf("workspace: parse %q: %w", abs, err)
	}
	if raw == nil {
		return WorkspaceFile{}, fmt.Errorf("workspace: parse %q: expected JSON object", abs)
	}
	rawFolders, ok := raw["folders"]
	if !ok {
		return WorkspaceFile{}, fmt.Errorf("workspace: parse %q: missing \"folders\" array", abs)
	}
	var parsed []rawWorkspaceFolder
	if err := json.Unmarshal(rawFolders, &parsed); err != nil {
		return WorkspaceFile{}, fmt.Errorf("workspace: parse %q: invalid \"folders\": %w", abs, err)
	}
	folders := make([]FolderSpec, 0, len(parsed))
	for i, entry := range parsed {
		p := strings.TrimSpace(entry.Path)
		if p == "" {
			return WorkspaceFile{}, fmt.Errorf("workspace: parse %q: folder %d has empty path", abs, i)
		}
		folders = append(folders, FolderSpec{
			Path: p,
			Name: strings.TrimSpace(entry.Name),
		})
	}
	return WorkspaceFile{
		Path:    abs,
		Folders: folders,
		Raw:     raw,
	}, nil
}

// ResolveWorkspaceFolders resolves each FolderSpec.Path in wf relative to the
// directory containing wf.Path, expanding a leading ~/ against the user's home
// directory when present.
func ResolveWorkspaceFolders(wf WorkspaceFile) ([]FolderSpec, error) {
	if wf.Path == "" {
		return nil, errors.New("workspace: workspace file path is empty")
	}
	baseDir := filepath.Dir(wf.Path)
	resolved := make([]FolderSpec, 0, len(wf.Folders))
	for _, spec := range wf.Folders {
		p := strings.TrimSpace(spec.Path)
		if p == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(p, "~/"); ok {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, fmt.Errorf("workspace: resolve home for %q: %w", p, err)
			}
			p = filepath.Join(home, filepath.FromSlash(rest))
		} else if p == "~" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, fmt.Errorf("workspace: resolve home for %q: %w", p, err)
			}
			p = home
		} else if !filepath.IsAbs(p) {
			p = filepath.Join(baseDir, filepath.FromSlash(p))
		}
		resolved = append(resolved, FolderSpec{
			Path: filepath.Clean(p),
			Name: strings.TrimSpace(spec.Name),
		})
	}
	return resolved, nil
}

// WriteWorkspaceFile atomically writes a VS Code-compatible .code-workspace
// file, encoding folder paths relative to path's directory when possible and
// preserving any additional top-level keys from existingRaw (such as "settings").
func WriteWorkspaceFile(path string, folders []FolderSpec, existingRaw map[string]json.RawMessage) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("workspace: empty workspace file path")
	}
	abs, err := fsutil.Abs(path)
	if err != nil {
		return err
	}
	baseDir := filepath.Dir(abs)
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return err
	}
	// Resolve symlinks on baseDir if it exists so relative paths match
	// symlink-resolved folder roots (e.g., /var vs /private/var on macOS).
	relBase := baseDir
	if resolvedBase, err := filepath.EvalSymlinks(baseDir); err == nil {
		relBase = resolvedBase
	}

	encodedFolders := make([]rawWorkspaceFolder, 0, len(folders))
	for _, spec := range folders {
		p := strings.TrimSpace(spec.Path)
		if p == "" {
			continue
		}
		stored := p
		if filepath.IsAbs(p) {
			target := p
			if resolvedTarget, err := filepath.EvalSymlinks(p); err == nil {
				target = resolvedTarget
			}
			if rel, err := filepath.Rel(relBase, target); err == nil {
				stored = filepath.ToSlash(rel)
			}
		}
		entry := rawWorkspaceFolder{Path: stored}
		name := strings.TrimSpace(spec.Name)
		if name != "" && name != filepath.Base(p) {
			entry.Name = name
		}
		encodedFolders = append(encodedFolders, entry)
	}

	foldersJSON, err := json.Marshal(encodedFolders)
	if err != nil {
		return err
	}

	// Build a deterministic JSON object with "folders" first, followed by any
	// preserved top-level keys sorted alphabetically.
	var buf bytes.Buffer
	buf.WriteString("{\n  \"folders\": ")
	if err := writeIndentedJSON(&buf, foldersJSON, "  "); err != nil {
		return err
	}

	extraKeys := make([]string, 0, len(existingRaw))
	for k := range existingRaw {
		if k == "folders" {
			continue
		}
		extraKeys = append(extraKeys, k)
	}
	slices.Sort(extraKeys)
	for _, k := range extraKeys {
		val := bytes.TrimSpace(existingRaw[k])
		if len(val) == 0 {
			continue
		}
		buf.WriteString(",\n  ")
		keyJSON, err := json.Marshal(k)
		if err != nil {
			return err
		}
		buf.Write(keyJSON)
		buf.WriteString(": ")
		if err := writeIndentedJSON(&buf, val, "  "); err != nil {
			return err
		}
	}
	buf.WriteString("\n}\n")

	return fsutil.WriteFileAtomic(abs, buf.Bytes(), 0o644)
}

func writeIndentedJSON(buf *bytes.Buffer, raw []byte, prefix string) error {
	var indented bytes.Buffer
	if err := json.Indent(&indented, raw, prefix, "  "); err != nil {
		return err
	}
	buf.Write(indented.Bytes())
	return nil
}

// stripJSONC strips UTF-8 BOM, // and /* */ comments, and trailing commas from
// JSONC input so encoding/json can parse it.
func stripJSONC(data []byte) ([]byte, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	noComments := make([]byte, 0, len(data))
	inString := false
	escaped := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			noComments = append(noComments, c)
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			noComments = append(noComments, c)
			continue
		}
		if c == '/' && i+1 < len(data) {
			if data[i+1] == '/' {
				i += 2
				for i < len(data) && data[i] != '\n' {
					i++
				}
				if i < len(data) {
					noComments = append(noComments, '\n')
				}
				continue
			}
			if data[i+1] == '*' {
				i += 2
				closed := false
				for i+1 < len(data) {
					if data[i] == '*' && data[i+1] == '/' {
						i++
						closed = true
						break
					}
					if data[i] == '\n' {
						noComments = append(noComments, '\n')
					}
					i++
				}
				if !closed {
					return nil, errors.New("unterminated block comment")
				}
				continue
			}
		}
		noComments = append(noComments, c)
	}

	// Remove trailing commas before } or ].
	out := make([]byte, 0, len(noComments))
	inString = false
	escaped = false
	for i := 0; i < len(noComments); i++ {
		c := noComments[i]
		if inString {
			out = append(out, c)
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(noComments) && (noComments[j] == ' ' || noComments[j] == '\t' || noComments[j] == '\n' || noComments[j] == '\r') {
				j++
			}
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out, nil
}
