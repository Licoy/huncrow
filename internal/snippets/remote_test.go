package snippets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

type fakeRemoteBackend struct {
	mu    sync.Mutex
	root  string
	files map[string][]byte
	dirs  map[string]bool
}

func newFakeRemoteBackend(root string) *fakeRemoteBackend {
	return &fakeRemoteBackend{
		root:  path.Clean(root),
		files: make(map[string][]byte),
		dirs:  map[string]bool{path.Clean(root): true},
	}
}

func (b *fakeRemoteBackend) List(_ context.Context, dir string) ([]workspace.Entry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := path.Clean(dir)
	if !b.dirs[clean] {
		return nil, fs.ErrNotExist
	}
	var out []workspace.Entry
	for fpath, data := range b.files {
		if path.Dir(fpath) == clean {
			out = append(out, workspace.Entry{
				Name:    path.Base(fpath),
				Path:    fpath,
				Size:    int64(len(data)),
				ModTime: time.Unix(1700000000, 0).UTC(),
			})
		}
	}
	for dpath := range b.dirs {
		if dpath != clean && path.Dir(dpath) == clean {
			out = append(out, workspace.Entry{
				Name:  path.Base(dpath),
				Path:  dpath,
				IsDir: true,
			})
		}
	}
	slices.SortFunc(out, func(a, c workspace.Entry) int { return strings.Compare(a.Name, c.Name) })
	return out, nil
}

func (b *fakeRemoteBackend) CreateFile(_ context.Context, p string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := path.Clean(p)
	if _, exists := b.files[clean]; exists {
		return workspace.ErrExists
	}
	b.mkdirAllLocked(path.Dir(clean))
	b.files[clean] = nil
	return nil
}

func (b *fakeRemoteBackend) CreateDir(_ context.Context, p string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := path.Clean(p)
	if b.dirs[clean] {
		return workspace.ErrExists
	}
	b.mkdirAllLocked(clean)
	return nil
}

func (b *fakeRemoteBackend) mkdirAllLocked(dir string) {
	cur := path.Clean(dir)
	for !b.dirs[cur] {
		b.dirs[cur] = true
		parent := path.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
}

func (b *fakeRemoteBackend) Rename(context.Context, string, string) error {
	return errors.New("unused")
}
func (b *fakeRemoteBackend) Move(context.Context, []string, string) ([]string, error) {
	return nil, errors.New("unused")
}
func (b *fakeRemoteBackend) Copy(context.Context, []string, string) ([]string, error) {
	return nil, errors.New("unused")
}
func (b *fakeRemoteBackend) Trash(context.Context, []string) error { return errors.New("unused") }
func (b *fakeRemoteBackend) Readme(context.Context) string         { return "" }

func (b *fakeRemoteBackend) ReadFile(_ context.Context, p string, _ workspace.ReadFileOptions) (workspace.FileReadResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := path.Clean(p)
	data, ok := b.files[clean]
	if !ok {
		return workspace.FileReadResult{}, fs.ErrNotExist
	}
	cp := bytes.Clone(data)
	rel := strings.TrimPrefix(clean, b.root+"/")
	return workspace.FileReadResult{
		Data:    cp,
		Size:    int64(len(cp)),
		ModTime: time.Unix(1700000000, 0).UTC(),
		Sum:     sha256.Sum256(cp),
		Target:  rel,
		Mode:    0o644,
	}, nil
}

func (b *fakeRemoteBackend) StatFile(_ context.Context, p string) (workspace.FileStat, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := path.Clean(p)
	if b.dirs[clean] {
		return workspace.FileStat{Path: clean, IsDir: true, Exists: true, Mode: fs.ModeDir | 0o755}, nil
	}
	if data, ok := b.files[clean]; ok {
		return workspace.FileStat{Path: clean, Size: int64(len(data)), IsRegular: true, Exists: true, Mode: 0o644}, nil
	}
	return workspace.FileStat{}, fs.ErrNotExist
}

func (b *fakeRemoteBackend) StatBatch(context.Context, []string) (map[string]workspace.FileStat, error) {
	return nil, nil
}
func (b *fakeRemoteBackend) CheckFile(context.Context, string, workspace.FileStamp) (workspace.FileCheckResult, error) {
	return workspace.FileCheckResult{}, nil
}

func (b *fakeRemoteBackend) WriteFile(_ context.Context, p string, data []byte, expect *workspace.FileStamp, opts workspace.WriteFileOptions) (workspace.FileStamp, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	clean := path.Clean(p)
	existing, exists := b.files[clean]
	if opts.CreateOnly && exists {
		return workspace.FileStamp{}, workspace.ErrConflict
	}
	if !opts.CreateOnly && expect != nil {
		if !exists || sha256.Sum256(existing) != expect.Sum {
			return workspace.FileStamp{}, workspace.ErrConflict
		}
	}
	b.mkdirAllLocked(path.Dir(clean))
	b.files[clean] = bytes.Clone(data)
	return workspace.FileStamp{
		Size:    int64(len(data)),
		ModTime: time.Unix(1700000000, 0).UTC(),
		Sum:     sha256.Sum256(data),
		Target:  strings.TrimPrefix(clean, b.root+"/"),
	}, nil
}

func (b *fakeRemoteBackend) Watch(context.Context, func([]workspace.Change)) error { return nil }
func (b *fakeRemoteBackend) WatchDirs([]string)                                    {}
func (b *fakeRemoteBackend) Close() error                                          { return nil }

func TestRemoteProjectSnippetsLoadSaveDeleteAndVars(t *testing.T) {
	backend := newFakeRemoteBackend("/home/alice/project")
	ws, err := workspace.OpenRemote("ssh://dev/home/alice/project", "/home/alice/project", fsutil.POSIXStyle(), backend, workspace.Options{})
	if err != nil {
		t.Fatalf("OpenRemote: %v", err)
	}
	defer ws.Close()

	dirs := Dirs{
		User:      t.TempDir(),
		Workspace: ws,
	}

	// Initially empty project snippets directory.
	lib, problems := Load(t.Context(), dirs)
	if len(problems) != 0 {
		t.Fatalf("initial Load problems: %+v", problems)
	}
	if got := dirs.ProjectDir(); got != "/home/alice/project/.huncrow/snippets" {
		t.Fatalf("ProjectDir() = %q", got)
	}

	// Save a new project snippet on the remote workspace.
	saved, err := Save(t.Context(), dirs, nil, Snippet{
		Name:      "Remote Hello",
		Prefixes:  []string{"rhello"},
		Body:      "fmt.Println(${1:hi})",
		Languages: []string{"go"},
		Level:     LevelProject,
	})
	if err != nil {
		t.Fatalf("Save remote project snippet: %v", err)
	}
	if saved.File != "/home/alice/project/.huncrow/snippets/default.code-snippets" {
		t.Fatalf("saved.File = %q", saved.File)
	}

	// WatchDir / ProjectParent work via remote StatFile without local OS paths.
	if wd, ok, err := WatchDir(dirs, LevelProject); err != nil || !ok || wd != "/home/alice/project/.huncrow/snippets" {
		t.Fatalf("WatchDir = (%q, %v, %v)", wd, ok, err)
	}
	if pp, ok, err := ProjectParent(dirs); err != nil || !ok || pp != "/home/alice/project/.huncrow" {
		t.Fatalf("ProjectParent = (%q, %v, %v)", pp, ok, err)
	}

	// Load back and verify.
	lib, problems = Load(t.Context(), dirs)
	if len(problems) != 0 {
		t.Fatalf("reload problems: %+v", problems)
	}
	goSnippets := lib.For("go", false)
	if len(goSnippets) != 1 || goSnippets[0].Name != "Remote Hello" {
		t.Fatalf("expected 1 remote go snippet, got %+v", goSnippets)
	}

	// Edit existing remote snippet.
	updated, err := Save(t.Context(), dirs, &saved, Snippet{
		Name:      "Remote Hello",
		Prefixes:  []string{"rhello"},
		Body:      "fmt.Println(${1:updated})",
		Languages: []string{"go"},
		Level:     LevelProject,
	})
	if err != nil {
		t.Fatalf("update remote snippet: %v", err)
	}

	// Delete remote snippet.
	if err := Delete(t.Context(), dirs, updated); err != nil {
		t.Fatalf("Delete remote snippet: %v", err)
	}
	lib, problems = Load(t.Context(), dirs)
	if len(problems) != 0 || len(lib.For("go", false)) != 0 {
		t.Fatalf("expected empty project snippets after delete, got %+v (problems=%+v)", lib.For("go", false), problems)
	}

	// POSIX PathStyle variable expansion & LanguageForPathWithStyle.
	expanded := Expand("$TM_FILENAME|$TM_FILENAME_BASE|$TM_DIRECTORY|$RELATIVE_FILEPATH|$WORKSPACE_NAME", Vars{
		FilePath:      "/home/alice/project/cmd/main.go",
		WorkspaceRoot: "/home/alice/project",
		PathStyle:     fsutil.POSIXStyle(),
	})
	if expanded != "main.go|main|/home/alice/project/cmd|cmd/main.go|project" {
		t.Fatalf("POSIX Expand = %q", expanded)
	}
	if lang := LanguageForPathWithStyle("/home/alice/project/Dockerfile", fsutil.POSIXStyle()); lang != "dockerfile" {
		t.Fatalf("LanguageForPathWithStyle = %q, want dockerfile", lang)
	}
}
