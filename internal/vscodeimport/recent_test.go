package vscodeimport

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSourceFileURIPath(t *testing.T) {
	for _, tt := range []struct{ goos, uri, want string }{
		{"linux", "file:///tmp/A%20B/%E4%B8%AD%E6%96%87", "/tmp/A B/中文"},
		{"darwin", "file://localhost/tmp/A%23B", "/tmp/A#B"},
		{"darwin", "file://remote/tmp/a", ""},
		{"linux", "file:///tmp/a%00b", ""},
		{"linux", "file:///tmp/a?param=1", ""},
		{"linux", "file:///tmp/a#fragment", ""},
		{"linux", "vscode-remote://ssh-remote+machine/app", ""},
		{"windows", "file:///c%3A/Users/A%20B/%E4%B8%AD", `c:\Users\A B\中`},
		{"windows", "file:///c%3A", `c:\`},
		{"windows", "file://localhost/C:/Users/user", `C:\Users\user`},
		{"windows", "file://host/share/a%20b", `\\host\share\a b`},
		{"windows", "file://host/share", `\\host\share`},
		{"windows", "file://host:12/share", ""},
		{"windows", "file://./share", ""},
		{"windows", "file://host/../share", ""},
		{"windows", "file:///c%3Adrive-relative", ""},
		{"windows", "file:///rooted-without-drive", ""},
	} {
		t.Run(tt.goos+" "+tt.uri, func(t *testing.T) {
			got, ok := fileURIPath(tt.uri, tt.goos)
			if got != tt.want || ok != (tt.want != "") {
				t.Errorf("fileURIPath = %q, %v, want %q", got, ok, tt.want)
			}
		})
	}
}

func TestSourceReadRecent(t *testing.T) {
	userDir, workRoot := t.TempDir(), t.TempDir()
	first := filepath.Join(workRoot, "带 空格")
	second := filepath.Join(workRoot, "other")
	makeSourceDir(t, first)
	makeSourceDir(t, second)
	writeSourceWorkspace(t, userDir, "old", sourceFileURI(first), 30)
	writeSourceWorkspace(t, userDir, "second", sourceFileURI(second), 40)
	latestDir := writeSourceWorkspace(t, userDir, "new", sourceFileURI(first), 10)
	latest := filepath.Join(latestDir, "publisher.extension", "state")
	writeSourceFixture(t, latest, "example state")
	setSourceMtime(t, latest, 50)
	writeSourceWorkspace(t, userDir, "remote-ssh", "vscode-remote://ssh-remote+machine/app", 100)
	writeSourceWorkspace(t, userDir, "remote-unsupported", "vscode-remote://dev-container+abc/app", 105)
	writeSourceWorkspace(t, userDir, "absent", sourceFileURI(filepath.Join(workRoot, "missing")), 110)
	writeSourceWorkspace(t, userDir, "not-directory", sourceFileURI(latest), 120)
	writeSourceFixture(t, filepath.Join(userDir, workspaceStorage, "workspace", "workspace.json"), `{"workspace":"file:///example.code-workspace"}`)
	writeSourceFixture(t, filepath.Join(userDir, workspaceStorage, "bad", "workspace.json"), `{"folder":false}`)
	makeSourceDir(t, filepath.Join(userDir, workspaceStorage, "empty-window"))

	s, err := Read(t.Context(), Install{UserDir: userDir}, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.recent) != 3 || s.recentSkipped != 5 || s.Preview().Recent != 3 {
		t.Fatalf("recent = %+v, skipped = %d", s.recent, s.recentSkipped)
	}
	if got := s.recent[0]; got.Path != "ssh://machine/app" || !got.Opened.Equal(time.Unix(100, 0)) || got.Missing {
		t.Errorf("newest recent = %+v, want ssh://machine/app at 100", got)
	}
	if got := s.recent[1]; got.Path != first || !got.Opened.Equal(time.Unix(50, 0)) || got.Missing {
		t.Errorf("second recent = %+v, want %s at 50", got, first)
	}
	if got := s.recent[2]; got.Path != second || !got.Opened.Equal(time.Unix(40, 0)) || got.Missing {
		t.Errorf("third recent = %+v, want %s at 40", got, second)
	}
	if got := s.Preview().Problems; len(got) != 1 || !strings.HasPrefix(got[0], "workspaceStorage/bad/workspace.json: ") {
		t.Errorf("Problems = %v", got)
	}
}

func TestSourceWorkspaceMtimeWithoutRegularFiles(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	file := filepath.Join(outside, "newer")
	writeSourceFixture(t, file, "outside")
	setSourceMtime(t, file, 40)
	for name, target := range map[string]string{"file-link": file, "dir-link": outside} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("cannot create symlinks: %v", err)
			}
			t.Fatal(err)
		}
	}
	setSourceMtime(t, dir, 30)
	got, err := workspaceMtime(t.Context(), dir)
	if err != nil || !got.Equal(time.Unix(30, 0)) {
		t.Errorf("workspaceMtime = %v, %v, want directory mtime", got, err)
	}
}

func writeSourceWorkspace(t *testing.T, userDir, name, uri string, mtime int64) string {
	t.Helper()
	dir := filepath.Join(userDir, workspaceStorage, name)
	file := filepath.Join(dir, "workspace.json")
	data, err := json.Marshal(map[string]string{"folder": uri})
	if err != nil {
		t.Fatal(err)
	}
	writeSourceFixture(t, file, string(data))
	setSourceMtime(t, file, mtime)
	return dir
}

func setSourceMtime(t *testing.T, file string, seconds int64) {
	t.Helper()
	mtime := time.Unix(seconds, 0)
	if err := os.Chtimes(file, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func sourceFileURI(file string) string {
	file = filepath.ToSlash(file)
	if !strings.HasPrefix(file, "/") {
		file = "/" + file
	}
	return (&url.URL{Scheme: "file", Path: file}).String()
}
