package gitx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/wsl"
)

var ErrWorkspaceChanged = errors.New("gitx: workspace or Git directories changed")

// DirectoryIdentity binds a resolved path to the directory currently there.
type DirectoryIdentity struct {
	Path string
	File [2]uint64
}

// WorkspaceIdentity captures the scope of an explicit workspace trust decision.
type WorkspaceIdentity struct {
	Workspace, Worktree, GitDir, CommonDir DirectoryIdentity
	RemoteAuthority                        string `json:",omitempty"`
}

// IsRemote reports whether this workspace identity belongs to a remote SSH host.
func (id WorkspaceIdentity) IsRemote() bool { return id.RemoteAuthority != "" }

// InspectWorkspace delegates workspace inspection to the remote backend when g
// is remote, or calls local InspectWorkspace otherwise.
func (g Git) InspectWorkspace(ctx context.Context, workspacePath string) (WorkspaceIdentity, error) {
	if err := ctx.Err(); err != nil {
		return WorkspaceIdentity{}, err
	}
	if !g.IsRemote() {
		return InspectWorkspace(workspacePath)
	}
	id, err := g.remote.InspectWorkspace(ctx, workspacePath)
	if err != nil {
		return WorkspaceIdentity{}, err
	}
	if id.RemoteAuthority == "" {
		id.RemoteAuthority = g.remoteAuthority
	}
	return id, nil
}

// ValidateIdentity rechecks id against the local filesystem or remote backend.
func (g Git) ValidateIdentity(ctx context.Context, id WorkspaceIdentity) error {
	if !g.IsRemote() {
		return id.Validate()
	}
	if id.Workspace.Path == "" || id.RemoteAuthority != g.remoteAuthority {
		return ErrWorkspaceChanged
	}
	got, err := g.InspectWorkspace(ctx, id.Workspace.Path)
	if err != nil || got != id {
		return errors.Join(ErrWorkspaceChanged, err)
	}
	return nil
}

// InspectWorkspace finds the Git worktree and metadata without executing Git.
func InspectWorkspace(path string) (WorkspaceIdentity, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return WorkspaceIdentity{}, err
	}
	root, err := identifyDirectory(abs)
	if err != nil {
		return WorkspaceIdentity{}, err
	}
	id := WorkspaceIdentity{Workspace: root}
	for dir := root.Path; ; dir = filepath.Dir(dir) {
		gitPath := filepath.Join(dir, ".git")
		if _, err := os.Lstat(gitPath); err == nil {
			return inspectRepository(id, dir, gitPath)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return id, err
		}
		if filepath.Dir(dir) == dir {
			return id, nil
		}
	}
}

func inspectRepository(id WorkspaceIdentity, tree, gitPath string) (WorkspaceIdentity, error) {
	var err error
	id.Worktree, err = identifyDirectory(tree)
	if err != nil {
		return id, err
	}
	gitPath, err = filepath.EvalSymlinks(gitPath)
	if err != nil {
		return id, err
	}
	info, err := os.Stat(gitPath)
	if err != nil {
		return id, err
	}
	if !info.IsDir() {
		target, err := readGitPointer(gitPath, "gitdir: ")
		if err != nil {
			return id, err
		}
		gitPath, err = pointerPath(tree, target)
		if err != nil {
			return id, err
		}
	}
	id.GitDir, err = identifyDirectory(gitPath)
	if err != nil {
		return id, err
	}
	id.CommonDir = id.GitDir
	common, err := readGitPointer(filepath.Join(id.GitDir.Path, "commondir"), "")
	if errors.Is(err, fs.ErrNotExist) {
		return id, nil
	}
	if err != nil {
		return id, err
	}
	commonPath, err := pointerPath(id.GitDir.Path, common)
	if err != nil {
		return id, err
	}
	id.CommonDir, err = identifyDirectory(commonPath)
	return id, err
}

func identifyDirectory(path string) (DirectoryIdentity, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return DirectoryIdentity{}, err
	}
	root, err := os.OpenRoot(real)
	if err != nil {
		return DirectoryIdentity{}, err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return DirectoryIdentity{}, err
	}
	defer dir.Close()
	file, err := directoryID(dir)
	return DirectoryIdentity{Path: real, File: file}, err
}

func readGitPointer(path, prefix string) (string, error) {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer parent.Close()
	file, _, err := fsutil.OpenRegular(parent, filepath.Base(path))
	if err != nil {
		return "", err
	}
	defer file.Close()
	const limit = 16 << 10
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return "", err
	}
	target, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), prefix)
	if !ok || len(data) > limit || target == "" || strings.ContainsAny(target, "\r\n\x00") {
		return "", fmt.Errorf("gitx: invalid metadata pointer %q", path)
	}
	return target, nil
}

func pointerPath(dir, target string) (string, error) {
	// Workspace inspection can precede Git selection. A UNC workspace may
	// contain native Git metadata, including pointers using Windows syntax.
	if base, ok := parseWSLHostPath(dir); ok && path.IsAbs(target) && !strings.HasPrefix(target, "//") {
		return wslPointerPath(base.Distro, dir, target)
	}
	return nativePointerPath(dir, target), nil
}

func wslPointerPath(distro, dir, target string) (string, error) {
	if err := checkWSLHostPath(target); err != nil {
		return "", err
	}
	// Preserve parent components until the filesystem resolves symlinks.
	if path.IsAbs(target) {
		return wsl.WindowsPath(distro, "/") + strings.ReplaceAll(strings.TrimLeft(target, "/"), "/", `\`), nil
	}
	return nativePointerPath(dir, filepath.FromSlash(target)), nil
}

func nativePointerPath(dir, target string) string {
	if filepath.IsAbs(target) {
		return target
	}
	return dir + string(filepath.Separator) + target
}

// Validate rechecks the trusted scope immediately before using it.
// For remote identities (RemoteAuthority != ""), local OS filesystem checks are
// skipped; callers with a remote Git handle should use Git.ValidateIdentity.
func (id WorkspaceIdentity) Validate() error {
	if id.Workspace.Path == "" {
		return ErrWorkspaceChanged
	}
	if id.RemoteAuthority != "" {
		if !fsutil.POSIXStyle().IsAbs(id.Workspace.Path) {
			return ErrWorkspaceChanged
		}
		return nil
	}
	got, err := InspectWorkspace(id.Workspace.Path)
	if got != id || err != nil {
		return errors.Join(ErrWorkspaceChanged, err)
	}
	return nil
}

// Covers reports whether approving id, in this or an earlier session, approves
// current too. The workspace must be the same directory, and each of its Git
// directories must be either the one approved or inside the workspace, which
// the approval includes, as for the repositories DiscoverRepositories finds.
//
// Directories compare by path and file number only. The device number is left
// out, as btrfs, FUSE, network and removable volumes may get another one each
// time they are mounted.
func (id WorkspaceIdentity) Covers(current WorkspaceIdentity) bool {
	if id.RemoteAuthority != current.RemoteAuthority || !id.Workspace.sameAs(current.Workspace) {
		return false
	}
	style := fsutil.LocalStyle()
	if id.IsRemote() {
		style = fsutil.POSIXStyle()
	}
	for _, dir := range [][2]DirectoryIdentity{
		{id.Worktree, current.Worktree}, {id.GitDir, current.GitDir}, {id.CommonDir, current.CommonDir},
	} {
		if dir[1].Path != "" && !dir[0].sameAs(dir[1]) && !style.Within(current.Workspace.Path, dir[1].Path) {
			return false
		}
	}
	return true
}

func (d DirectoryIdentity) sameAs(other DirectoryIdentity) bool {
	return d.Path != "" && d.Path == other.Path && d.File[1] == other.File[1]
}

// OpenTrusted uses only explicitly approved Git directories.
func (g Git) OpenTrusted(ctx context.Context, id WorkspaceIdentity) (*Repo, error) {
	if err := g.ValidateIdentity(ctx, id); err != nil {
		return nil, err
	}
	if id.Worktree.Path == "" {
		return nil, ErrNotRepo
	}
	r := &Repo{git: g, root: id.Worktree.Path, gitDir: id.GitDir.Path, commonDir: id.CommonDir.Path, trust: &id}
	if _, err := r.run(ctx, "rev-parse", "--is-inside-work-tree"); err != nil {
		return nil, err
	}
	return r, nil
}

// InitTrusted initializes the approved non-repository workspace itself.
func (g Git) InitTrusted(ctx context.Context, id WorkspaceIdentity) (WorkspaceIdentity, error) {
	if err := g.ValidateIdentity(ctx, id); err != nil {
		return WorkspaceIdentity{}, err
	}
	if id.Worktree.Path != "" {
		return WorkspaceIdentity{}, ErrWorkspaceChanged
	}
	g = g.withoutRepoOverrides()
	if _, err := g.run(ctx, id.Workspace.Path, commandOptions{}, "init", "--", "."); err != nil {
		return WorkspaceIdentity{}, err
	}
	next, err := g.InspectWorkspace(ctx, id.Workspace.Path)
	expected := filepath.Join(id.Workspace.Path, ".git")
	if g.IsRemote() {
		expected = fsutil.POSIXStyle().Join(id.Workspace.Path, ".git")
	}
	if err != nil || next.Workspace != id.Workspace || next.Worktree != id.Workspace ||
		next.GitDir.Path != expected || next.CommonDir != next.GitDir {
		return WorkspaceIdentity{}, errors.Join(ErrWorkspaceChanged, err)
	}
	return next, nil
}

// ListWorkspaceFiles asks Git to list paths relative to the approved workspace.
func (g Git) ListWorkspaceFiles(ctx context.Context, id WorkspaceIdentity) ([]byte, error) {
	return g.runTrusted(ctx, id, id.Workspace.Path, commandOptions{env: []string{"GIT_OPTIONAL_LOCKS=0"}},
		"ls-files", "-co", "--exclude-standard", "-z")
}

func (g Git) runTrusted(ctx context.Context, id WorkspaceIdentity, dir string, o commandOptions, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := g.ValidateIdentity(ctx, id); err != nil {
		return nil, err
	}
	gitDir, err := g.execHostPath(id.GitDir.Path)
	if err != nil {
		return nil, err
	}
	worktree, err := g.execHostPath(id.Worktree.Path)
	if err != nil {
		return nil, err
	}
	common, err := g.execHostPath(id.CommonDir.Path)
	if err != nil {
		return nil, err
	}
	g = g.withoutRepoOverrides()
	g.extraEnv = slices.Concat(g.extraEnv, []string{"GIT_COMMON_DIR=" + common})
	args = append([]string{"--git-dir=" + gitDir, "--work-tree=" + worktree}, args...)
	o.trust = &id
	return g.run(ctx, dir, o, args...)
}

func (g Git) withoutRepoOverrides() Git {
	env := make([]string, 0, len(g.Env))
	for _, item := range g.Env {
		key, _, _ := strings.Cut(item, "=")
		switch strings.ToUpper(key) {
		case "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
			"GIT_NAMESPACE", "GIT_IMPLICIT_WORK_TREE", "GIT_QUARANTINE_PATH", "GIT_GRAFT_FILE",
			"GIT_SHALLOW_FILE":
			continue
		}
		env = append(env, item)
	}
	g.Env = env
	return g
}
