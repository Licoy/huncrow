package vscodeimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

const (
	workspaceSettingsDir  = ".vscode"
	workspaceSettingsFile = "settings.json"
	maxWorkspaceSettings  = 1 << 20
)

// Workspace is the subset of a folder's .vscode/settings.json that Huncrow
// honors when the folder is trusted. Callers own TerminalEnv and must
// synchronize shared mutations.
type Workspace struct {
	TerminalEnv       map[string]string // terminal.integrated.env.<os>; nil when absent
	PythonInterpreter string            // absolute path; "" when absent
}

// ReadWorkspace reads root/.vscode/settings.json. A missing file returns the
// zero Workspace and nil. It never writes.
func ReadWorkspace(root, goos string) (Workspace, error) {
	path := filepath.Join(root, workspaceSettingsDir, workspaceSettingsFile)
	raw, err := readWorkspaceSettings(root)
	if err != nil {
		return Workspace{}, &fs.PathError{Op: "read workspace settings", Path: path, Err: err}
	}
	interpreter, err := workspaceInterpreter(raw, root)
	if err != nil {
		return Workspace{}, &fs.PathError{Op: "read workspace settings", Path: path, Err: err}
	}
	env := decodeTerminalEnv(raw, goos)
	for name, value := range env {
		env[name] = strings.ReplaceAll(value, "${workspaceFolder}", root)
	}
	return Workspace{TerminalEnv: env, PythonInterpreter: interpreter}, nil
}

// ReadWorkspaceFrom reads <root>/.vscode/settings.json from ws. For remote
// workspaces it uses ws.ReadFile and ws.Style() instead of local os.OpenRoot;
// for local workspaces it delegates to ReadWorkspace.
func ReadWorkspaceFrom(ctx context.Context, ws *workspace.Workspace, targetOS string) (Workspace, error) {
	if ws == nil {
		return Workspace{}, nil
	}
	if !ws.IsRemote() {
		return ReadWorkspace(ws.Root(), targetOS)
	}
	style := ws.Style()
	root := ws.Root()
	settingsPath := style.Join(root, workspaceSettingsDir, workspaceSettingsFile)
	res, err := ws.ReadFile(ctx, settingsPath, workspace.ReadFileOptions{MaxSize: maxWorkspaceSettings})
	if errors.Is(err, fs.ErrNotExist) {
		return Workspace{}, nil
	}
	if err != nil {
		return Workspace{}, &fs.PathError{Op: "read workspace settings", Path: settingsPath, Err: err}
	}
	if res.TooLarge {
		return Workspace{}, &fs.PathError{Op: "read workspace settings", Path: settingsPath, Err: errors.New("settings file exceeds 1 MiB")}
	}
	var raw map[string]json.RawMessage
	if err := decodeJSONC(res.Data, '{', &raw); err != nil {
		return Workspace{}, &fs.PathError{Op: "read workspace settings", Path: settingsPath, Err: err}
	}
	interpreter := remoteWorkspaceInterpreter(raw, root, style)
	env := decodeTerminalEnv(raw, targetOS)
	for name, value := range env {
		env[name] = strings.ReplaceAll(value, "${workspaceFolder}", root)
	}
	return Workspace{TerminalEnv: env, PythonInterpreter: interpreter}, nil
}

func remoteWorkspaceInterpreter(raw map[string]json.RawMessage, root string, style fsutil.PathStyle) string {
	p, _ := decodeSetting[string](raw["python.defaultInterpreterPath"])
	if p == "" {
		p, _ = decodeSetting[string](raw["python.pythonPath"])
	}
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, "${workspaceFolder}", root)
	if strings.HasPrefix(p, "~/") {
		return p
	}
	if !style.IsAbs(p) {
		return style.Join(root, p)
	}
	return style.Clean(p)
}

func readWorkspaceSettings(root string) (map[string]json.RawMessage, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("workspace root must be absolute")
	}
	file, err := openWorkspaceSettings(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxWorkspaceSettings+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxWorkspaceSettings {
		return nil, errors.New("settings file exceeds 1 MiB")
	}
	var raw map[string]json.RawMessage
	if err := decodeJSONC(data, '{', &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// openWorkspaceSettings opens the settings file inside root without
// following a symbolic link at either path component.
func openWorkspaceSettings(root string) (*os.File, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	name := filepath.Join(workspaceSettingsDir, workspaceSettingsFile)
	parent, err := dir.Lstat(workspaceSettingsDir)
	if err != nil {
		return nil, err
	}
	if !parent.IsDir() {
		return nil, fmt.Errorf("%w: %s", fsutil.ErrNotRegular, workspaceSettingsDir)
	}
	info, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", fsutil.ErrNotRegular, name)
	}
	file, opened, err := fsutil.OpenRegular(dir, name)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, errors.Join(fmt.Errorf("%w: %s", fsutil.ErrNotRegular, name), file.Close())
	}
	return file, nil
}

func workspaceInterpreter(raw map[string]json.RawMessage, root string) (string, error) {
	path, _ := decodeSetting[string](raw["python.defaultInterpreterPath"])
	if path == "" {
		path, _ = decodeSetting[string](raw["python.pythonPath"])
	}
	if path == "" {
		return "", nil
	}
	path = strings.ReplaceAll(path, "${workspaceFolder}", root)
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve Python interpreter home: %w", err)
		}
		path = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(path) {
		return filepath.Join(root, path), nil
	}
	return filepath.Clean(path), nil
}
