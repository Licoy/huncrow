package vscodeimport

import (
	"context"
	"crypto/sha256"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

type fakeWorkspaceBackend struct {
	files map[string][]byte
}

func (b fakeWorkspaceBackend) List(context.Context, string) ([]workspace.Entry, error) {
	return nil, nil
}
func (b fakeWorkspaceBackend) CreateFile(context.Context, string) error { return nil }
func (b fakeWorkspaceBackend) CreateDir(context.Context, string) error  { return nil }
func (b fakeWorkspaceBackend) Rename(context.Context, string, string) error {
	return nil
}
func (b fakeWorkspaceBackend) Move(context.Context, []string, string) ([]string, error) {
	return nil, nil
}
func (b fakeWorkspaceBackend) Copy(context.Context, []string, string) ([]string, error) {
	return nil, nil
}
func (b fakeWorkspaceBackend) Trash(context.Context, []string) error { return nil }
func (b fakeWorkspaceBackend) Readme(context.Context) string         { return "" }
func (b fakeWorkspaceBackend) ReadFile(_ context.Context, p string, opts workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	data, ok := b.files[path.Clean(p)]
	if !ok {
		return workspace.FileReadResult{}, fs.ErrNotExist
	}
	if opts.MaxSize > 0 && int64(len(data)) > opts.MaxSize {
		return workspace.FileReadResult{Size: int64(len(data)), TooLarge: true, ReadOnly: true}, nil
	}
	return workspace.FileReadResult{
		Data:    data,
		Size:    int64(len(data)),
		ModTime: time.Unix(1700000000, 0).UTC(),
		Sum:     sha256.Sum256(data),
	}, nil
}
func (b fakeWorkspaceBackend) StatFile(context.Context, string) (workspace.FileStat, error) {
	return workspace.FileStat{}, fs.ErrNotExist
}
func (b fakeWorkspaceBackend) StatBatch(context.Context, []string) (map[string]workspace.FileStat, error) {
	return nil, nil
}
func (b fakeWorkspaceBackend) CheckFile(context.Context, string, workspace.FileStamp) (workspace.FileCheckResult, error) {
	return workspace.FileCheckResult{}, nil
}
func (b fakeWorkspaceBackend) WriteFile(context.Context, string, []byte, *workspace.FileStamp, workspace.WriteFileOptions) (workspace.FileStamp, error) {
	return workspace.FileStamp{}, nil
}
func (b fakeWorkspaceBackend) Watch(context.Context, func([]workspace.Change)) error { return nil }
func (b fakeWorkspaceBackend) WatchDirs([]string)                                    {}
func (b fakeWorkspaceBackend) Close() error                                          { return nil }

func TestReadWorkspaceFromRemote(t *testing.T) {
	ws, err := workspace.OpenRemote("ssh://dev/home/alice/app", "/home/alice/app", fsutil.POSIXStyle(), fakeWorkspaceBackend{
		files: map[string][]byte{
			"/home/alice/app/.vscode/settings.json": []byte(`{
				// JSONC comment
				"python.defaultInterpreterPath": "${workspaceFolder}/.venv/bin/python",
				"terminal.integrated.env.linux": {
					"APP_ROOT": "${workspaceFolder}"
				}
			}`),
		},
	}, workspace.Options{})
	if err != nil {
		t.Fatalf("OpenRemote: %v", err)
	}
	defer ws.Close()

	got, err := ReadWorkspaceFrom(t.Context(), ws, "linux")
	if err != nil {
		t.Fatalf("ReadWorkspaceFrom: %v", err)
	}
	if got.PythonInterpreter != "/home/alice/app/.venv/bin/python" {
		t.Fatalf("PythonInterpreter = %q", got.PythonInterpreter)
	}
	if got.TerminalEnv["APP_ROOT"] != "/home/alice/app" {
		t.Fatalf("TerminalEnv = %+v", got.TerminalEnv)
	}

	// Missing .vscode/settings.json returns zero Workspace and nil error.
	emptyWS, err := workspace.OpenRemote("ssh://dev/home/alice/empty", "/home/alice/empty", fsutil.POSIXStyle(), fakeWorkspaceBackend{}, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer emptyWS.Close()
	empty, err := ReadWorkspaceFrom(t.Context(), emptyWS, "linux")
	if err != nil || empty.PythonInterpreter != "" || len(empty.TerminalEnv) != 0 {
		t.Fatalf("expected empty workspace settings, got %+v err=%v", empty, err)
	}
}

func TestFolderURIPathVSCodeRemoteSSH(t *testing.T) {
	cases := []struct {
		raw      string
		want     string
		isRemote bool
		ok       bool
	}{
		{
			raw:      "vscode-remote://ssh-remote+dev-box/home/alice/repo",
			want:     "ssh://dev-box/home/alice/repo",
			isRemote: true,
			ok:       true,
		},
		{
			raw:      "vscode-remote://ssh-remote%2Balice%40DevBox%3A2222/srv/My%20App",
			want:     "ssh://alice@devbox:2222/srv/My%20App",
			isRemote: true,
			ok:       true,
		},
		{
			raw:      "vscode-remote://wsl+Ubuntu/home/alice/repo",
			isRemote: false,
			ok:       false,
		},
		{
			raw:      "file:///tmp/local-project",
			want:     "/tmp/local-project",
			isRemote: false,
			ok:       true,
		},
	}

	for _, tc := range cases {
		got, isRemote, ok := folderURIPath(tc.raw, "linux")
		if ok != tc.ok || isRemote != tc.isRemote || got != tc.want {
			t.Errorf("folderURIPath(%q) = (%q, %v, %v), want (%q, %v, %v)",
				tc.raw, got, isRemote, ok, tc.want, tc.isRemote, tc.ok)
		}
	}

	// End-to-end readRecent skips local os.Stat for vscode-remote SSH entries.
	userDir := t.TempDir()
	wsStorage := filepath.Join(userDir, workspaceStorage, "abc123")
	if err := os.MkdirAll(wsStorage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsStorage, "workspace.json"), []byte(`{"folder":"vscode-remote://ssh-remote+dev/home/alice/Repo"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var src Source
	readRecent(t.Context(), &src, userDir, "linux")
	if len(src.recent) != 1 || src.recent[0].Path != "ssh://dev/home/alice/Repo" {
		t.Fatalf("readRecent SSH entry got %+v (problems=%+v)", src.recent, src.problems)
	}
}
