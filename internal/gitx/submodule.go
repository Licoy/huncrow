package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// SubmoduleState is what Git reports about a submodule entry in its parent.
type SubmoduleState struct {
	CommitChanged bool // The checked-out commit differs from the recorded one.
	Modified      bool // Tracked content is modified.
	Untracked     bool // Untracked files are present.
}

// SubmoduleStatus describes the checkout relative to its parent's index.
type SubmoduleStatus int

const (
	SubmoduleCurrent       SubmoduleStatus = iota // Checked out at the recorded commit.
	SubmoduleUninitialized                        // Registered but not checked out.
	SubmoduleOutOfDate                            // Checked out at another commit.
	SubmoduleConflict                             // The gitlink is unmerged.
)

// Submodule is one direct submodule. It can be shared by value between goroutines.
type Submodule struct {
	Name     string // Name in .gitmodules, if present.
	Path     string // Slash path relative to the repository root.
	URL      string // URL as written in .gitmodules.
	Recorded string // Full commit recorded in the index, empty during a conflict.
	Checked  string // Full commit checked out, empty when uninitialized.
	Status   SubmoduleStatus
}

const submoduleReadOnly = "GIT_OPTIONAL_LOCKS=0"

// SubmoduleCommitAt returns the gitlink commit at a repository-relative slash
// path in rev. It returns fs.ErrNotExist for missing paths and other entry
// types, and is safe to call concurrently.
func (r *Repo) SubmoduleCommitAt(ctx context.Context, rev, path string) (string, error) {
	if err := validateRefArgument(rev); err != nil {
		return "", err
	}
	if !validSubmodulePath(path) {
		return "", outsideRepo(path)
	}
	o := commandOptions{env: submodulePathspecEnv}
	out, err := r.runWith(ctx, o, "--literal-pathspecs", "ls-tree", "-z", "--full-tree", rev, "--", path)
	if err != nil {
		return "", err
	}
	for entry := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		meta, name, found := strings.Cut(entry, "\t")
		if !found || name != path {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 3 || !validObjectID(fields[2]) {
			return "", fmt.Errorf("gitx: invalid tree entry %q", entry)
		}
		if fields[0] == "160000" && fields[1] == "commit" {
			return fields[2], nil
		}
	}
	return "", fmt.Errorf("gitx: submodule %q: %w", path, fs.ErrNotExist)
}

// Submodules lists the repository's direct submodules in path order. A
// repository without .gitmodules returns nil, nil.
func (r *Repo) Submodules(ctx context.Context) ([]Submodule, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.IsRemote() {
		return r.remoteSubmodules(ctx)
	}
	if r.trust != nil {
		if err := r.trust.Validate(); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(r.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	config, err := r.readSubmoduleConfig(ctx, root)
	if err != nil || config == nil {
		return nil, err
	}
	out, err := r.runWith(ctx, commandOptions{env: []string{submoduleReadOnly}}, "-c", noFileMonitor, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	modules, err := parseSubmoduleIndex(out, config)
	if err != nil {
		return nil, err
	}
	for i := range modules {
		module := &modules[i]
		module.Checked, err = r.submoduleHead(ctx, root, module.Path)
		if err != nil {
			return nil, fmt.Errorf("gitx: read submodule %q: %w", module.Path, err)
		}
		switch {
		case module.Status == SubmoduleConflict:
		case module.Checked == "":
			module.Status = SubmoduleUninitialized
		case module.Checked != module.Recorded:
			module.Status = SubmoduleOutOfDate
		}
	}
	return modules, nil
}

func (r *Repo) remoteSubmodules(ctx context.Context) ([]Submodule, error) {
	if r.trust != nil {
		if err := r.git.ValidateIdentity(ctx, *r.trust); err != nil {
			return nil, err
		}
	}
	config, err := r.remoteReadSubmoduleConfig(ctx)
	if err != nil || config == nil {
		return nil, err
	}
	out, err := r.runWith(ctx, commandOptions{env: []string{submoduleReadOnly}}, "-c", noFileMonitor, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	modules, err := parseSubmoduleIndex(out, config)
	if err != nil {
		return nil, err
	}
	for i := range modules {
		module := &modules[i]
		module.Checked, err = r.remoteSubmoduleHead(ctx, module.Path)
		if err != nil {
			return nil, fmt.Errorf("gitx: read submodule %q: %w", module.Path, err)
		}
		switch {
		case module.Status == SubmoduleConflict:
		case module.Checked == "":
			module.Status = SubmoduleUninitialized
		case module.Checked != module.Recorded:
			module.Status = SubmoduleOutOfDate
		}
	}
	return modules, nil
}

func (r *Repo) remoteReadSubmoduleConfig(ctx context.Context) (map[string]Submodule, error) {
	gmPath := r.Style().Join(r.root, ".gitmodules")
	st, err := r.git.remote.Stat(ctx, gmPath)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !st.Exists) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.IsRegular {
		return nil, fmt.Errorf("%w: .gitmodules", fsutil.ErrNotRegular)
	}
	data, err := r.git.remote.ReadFile(ctx, gmPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	opts := commandOptions{stdin: bytes.NewReader(data), env: []string{submoduleReadOnly}}
	out, err := r.runWith(ctx, opts, "config", "--no-includes", "--file", "-", "--null", "--list")
	if err != nil {
		return nil, err
	}
	return parseSubmoduleConfig(out), nil
}

func (r *Repo) remoteSubmoduleHead(ctx context.Context, modPath string) (string, error) {
	if !validSubmodulePath(modPath) {
		return "", outsideRepo(modPath)
	}
	style := r.Style()
	dotGit := style.Join(r.root, modPath, ".git")
	st, err := r.git.remote.Stat(ctx, dotGit)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || (err == nil && !st.Exists) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	dir := style.Join(r.root, modPath)
	id, err := r.git.InspectWorkspace(ctx, dir)
	if err != nil {
		return "", err
	}
	if id.Worktree != id.Workspace || !style.Equal(id.Worktree.Path, dir) ||
		style.Equal(id.GitDir.Path, r.gitDir) || style.Equal(id.GitDir.Path, r.commonDir) {
		return "", ErrWorkspaceChanged
	}
	if r.trust != nil && !r.approvedRemoteSubmoduleMetadata(id) {
		return "", ErrWorkspaceChanged
	}
	g := r.git
	g.extraEnv = slices.Concat(g.extraEnv, []string{submoduleReadOnly})
	child := Repo{git: g, root: id.Worktree.Path, gitDir: id.GitDir.Path, commonDir: id.CommonDir.Path, trust: &id}
	head, err := child.head(ctx)
	if errors.Is(err, ErrNoCommits) {
		return "", nil
	}
	return head, err
}

func (r *Repo) approvedRemoteSubmoduleMetadata(id WorkspaceIdentity) bool {
	style := r.Style()
	for _, dir := range []string{id.GitDir.Path, id.CommonDir.Path} {
		within := slices.ContainsFunc([]string{r.root, r.gitDir, r.commonDir}, func(root string) bool {
			return style.Within(root, dir)
		})
		if !within {
			return false
		}
	}
	return true
}

func (r *Repo) readSubmoduleConfig(ctx context.Context, root *os.Root) (map[string]Submodule, error) {
	file, _, err := fsutil.OpenRegular(root, ".gitmodules")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	// Parse only the file opened within the worktree, without resolving includes.
	opts := commandOptions{stdin: file, env: []string{submoduleReadOnly}}
	out, err := r.runWith(ctx, opts, "config", "--no-includes", "--file", "-", "--null", "--list")
	if err != nil {
		return nil, err
	}
	return parseSubmoduleConfig(out), nil
}

func parseSubmoduleConfig(out []byte) map[string]Submodule {
	byName := make(map[string]Submodule)
	var names []string
	for entry := range strings.SplitSeq(string(out), "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		key, match := strings.CutPrefix(key, "submodule.")
		end := strings.LastIndexByte(key, '.')
		if !match || end <= 0 || key[end:] != ".path" && key[end:] != ".url" {
			continue
		}
		name := key[:end]
		module, found := byName[name]
		if !found {
			names = append(names, name)
			module.Name = name
		}
		if key[end:] == ".path" {
			module.Path = value
		} else {
			module.URL = value
		}
		byName[name] = module
	}
	byPath := make(map[string]Submodule, len(names))
	for _, name := range names {
		module := byName[name]
		if _, exists := byPath[module.Path]; module.Path != "" && !exists {
			byPath[module.Path] = module
		}
	}
	return byPath
}

func parseSubmoduleIndex(out []byte, config map[string]Submodule) ([]Submodule, error) {
	byPath := make(map[string]Submodule)
	for entry := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		if entry == "" {
			continue
		}
		meta, path, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || path == "" || len(fields) != 3 {
			return nil, fmt.Errorf("gitx: invalid index record %q", entry)
		}
		if fields[0] != "160000" {
			continue
		}
		module, found := byPath[path]
		if !found {
			module = config[path]
			module.Path = path
		}
		if fields[2] == "0" && module.Status != SubmoduleConflict {
			module.Recorded = fields[1]
		} else {
			module.Recorded = ""
			module.Status = SubmoduleConflict
		}
		byPath[path] = module
	}
	modules := make([]Submodule, 0, len(byPath))
	for _, module := range byPath {
		modules = append(modules, module)
	}
	slices.SortFunc(modules, func(a, b Submodule) int { return strings.Compare(a.Path, b.Path) })
	return modules, nil
}

func (r *Repo) submoduleHead(ctx context.Context, root *os.Root, path string) (string, error) {
	if !validSubmodulePath(path) {
		return "", outsideRepo(path)
	}
	name := filepath.FromSlash(path)
	// Check for a .git entry in the submodule itself before inspecting Git metadata.
	_, err := root.Lstat(filepath.Join(name, ".git"))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	dir := filepath.Join(r.root, name)
	id, err := InspectWorkspace(dir)
	if err != nil {
		return "", err
	}
	if id.Worktree != id.Workspace || !fsutil.EqualPath(id.Worktree.Path, dir) ||
		fsutil.EqualPath(id.GitDir.Path, r.gitDir) || fsutil.EqualPath(id.GitDir.Path, r.commonDir) {
		return "", ErrWorkspaceChanged
	}
	if r.trust != nil && !r.approvedSubmoduleMetadata(id) {
		return "", ErrWorkspaceChanged
	}
	g := r.git
	g.extraEnv = slices.Concat(g.extraEnv, []string{submoduleReadOnly})
	child := Repo{git: g, root: id.Worktree.Path, trust: &id}
	head, err := child.head(ctx)
	if errors.Is(err, ErrNoCommits) {
		return "", nil
	}
	return head, err
}

func (r *Repo) approvedSubmoduleMetadata(id WorkspaceIdentity) bool {
	for _, dir := range []string{id.GitDir.Path, id.CommonDir.Path} {
		within := slices.ContainsFunc([]string{r.root, r.gitDir, r.commonDir}, func(root string) bool {
			rel, err := filepath.Rel(root, dir)
			return err == nil && filepath.IsLocal(rel)
		})
		if !within {
			return false
		}
	}
	return true
}

// SubmoduleUpdateOptions selects submodules to check out. Paths are slash
// paths relative to the repository root, with an empty slice selecting all.
// Treat Paths as immutable while sharing the options.
type SubmoduleUpdateOptions struct {
	Paths     []string
	Init      bool
	Recursive bool
}

// SubmoduleUpdate checks submodules out at their recorded commits, fetching as
// needed. Progress runs under the repository write lock and must not write to
// the same repository.
func (r *Repo) SubmoduleUpdate(ctx context.Context, o SubmoduleUpdateOptions, progress func(string)) error {
	args, err := submoduleUpdateArgs(o, true)
	if err != nil {
		return err
	}
	return r.write(ctx, func() error {
		// Unlike fetch/pull/push, progress is an option of the update subcommand.
		_, err := r.runWith(ctx, commandOptions{progress: progress, env: submodulePathspecEnv, network: true}, args...)
		return err
	})
}

// SubmoduleSync copies submodule URLs from .gitmodules into the configuration.
func (r *Repo) SubmoduleSync(ctx context.Context, paths []string, recursive bool) error {
	args := []string{"submodule", "sync"}
	if recursive {
		args = append(args, "--recursive")
	}
	args, err := appendSubmodulePaths(args, paths)
	if err != nil {
		return err
	}
	return r.write(ctx, func() error {
		_, err := r.runWith(ctx, commandOptions{env: submodulePathspecEnv}, args...)
		return err
	})
}

// SubmoduleUpdateCommandLine returns the argv for an interactive terminal, or
// nil if o is invalid. Git controls progress output in the terminal.
func (r *Repo) SubmoduleUpdateCommandLine(o SubmoduleUpdateOptions) []string {
	args, err := submoduleUpdateArgs(o, false)
	if err != nil {
		return nil
	}
	return append([]string{"git"}, args...)
}

var submodulePathspecEnv = []string{
	"GIT_LITERAL_PATHSPECS=0", "GIT_GLOB_PATHSPECS=0", "GIT_NOGLOB_PATHSPECS=0", "GIT_ICASE_PATHSPECS=0",
}

func submoduleUpdateArgs(o SubmoduleUpdateOptions, progress bool) ([]string, error) {
	args := []string{"submodule", "update"}
	if o.Init {
		args = append(args, "--init")
	}
	if o.Recursive {
		args = append(args, "--recursive")
	}
	if progress {
		args = append(args, "--progress")
	}
	return appendSubmodulePaths(args, o.Paths)
}

func appendSubmodulePaths(args, paths []string) ([]string, error) {
	args = append(args, "--")
	for _, name := range paths {
		if !validSubmodulePath(name) || strings.HasPrefix(name, "-") {
			return nil, fmt.Errorf("gitx: invalid submodule path %q", name)
		}
		// Global literal mode would also change Git's own submodule.active patterns.
		if strings.HasPrefix(name, ":") || strings.ContainsAny(name, `*?[\`) {
			name = ":(top,literal)" + name
		}
		args = append(args, name)
	}
	return args, nil
}

func validSubmodulePath(name string) bool {
	if !filepath.IsLocal(name) || strings.ContainsRune(name, 0) ||
		runtime.GOOS == "windows" && strings.ContainsAny(name, `\:`) {
		return false
	}
	if len(name) > 2 && name[1] == ':' && strings.ContainsRune(`/\`, rune(name[2])) &&
		strings.Contains("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", name[:1]) {
		return false
	}
	for component := range strings.SplitSeq(name, "/") {
		if component == ".." || strings.EqualFold(component, ".git") ||
			runtime.GOOS == "windows" && windowsRepoAlias(component) {
			return false
		}
	}
	return true
}
