package gitx

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// RepoKind tells how a discovered repository relates to the workspace.
type RepoKind int

const (
	RepoEnclosing RepoKind = iota // contains the workspace root
	RepoNested                    // an independent repository below the workspace root
	RepoSubmodule                 // registered in a parent repository's .gitmodules
)

// DefaultRepoLimit caps how many repositories one discovery returns by default.
const DefaultRepoLimit = 32

// DiscoverOptions controls discovery. Its zero value scans only the enclosing
// repository. Options may be shared between concurrent discoveries if immutable.
type DiscoverOptions struct {
	// MaxDepth is how many directory levels below the workspace root are
	// scanned for nested repositories: 0 none, 1 direct children, -1 unlimited.
	MaxDepth int
	// Submodules adds registered submodules recursively, independent of MaxDepth.
	Submodules bool
	// Ignored lists absolute or workspace-relative paths to skip, using slash
	// or OS separators.
	Ignored []string
	// Limit caps the number of repositories; 0 means DefaultRepoLimit.
	Limit int
}

// DiscoveredRepo is a repository found inside a trusted workspace. It can be
// shared by value between goroutines.
type DiscoveredRepo struct {
	Kind RepoKind
	// Root is the absolute, symlink-resolved worktree path.
	Root string
	// Rel is Root relative to the workspace in slash form; "." for the enclosing repo.
	Rel string
	// Parent is the registering repository for a submodule or the nearest
	// discovered ancestor for a nested repository.
	Parent string
	// Name is the .gitmodules name for a submodule.
	Name string
	// Initialized is false for a registered submodule with no .git at its path.
	Initialized bool
	// NeedsConsent indicates that GitDir or CommonDir lies outside both the
	// workspace and the trusted CommonDir.
	NeedsConsent bool
	// Identity opens the repository with Git.OpenTrusted. It is zero for an
	// uninitialized submodule. For nested repositories and submodules, its
	// Workspace equals its Worktree.
	Identity WorkspaceIdentity
}

// Discovery is the result of DiscoverRepositories. It may be shared between
// goroutines if its Repos slice is treated as immutable.
type Discovery struct {
	Repos     []DiscoveredRepo // enclosing first, then by Rel in natural order
	Truncated bool             // more repositories existed than Limit
}

type repoDiscovery struct {
	trusted WorkspaceIdentity
	ignored []string
	repos   []DiscoveredRepo
	indices map[string][]int
}

// DiscoverRepositories lists repositories of the trusted workspace. It
// revalidates trusted before and after discovery and returns ErrWorkspaceChanged
// if it no longer matches. It is safe to call concurrently with immutable options.
func (g Git) DiscoverRepositories(ctx context.Context, trusted WorkspaceIdentity, o DiscoverOptions) (Discovery, error) {
	if err := ctx.Err(); err != nil {
		return Discovery{}, err
	}
	if g.IsRemote() {
		if err := g.ValidateIdentity(ctx, trusted); err != nil {
			return Discovery{}, err
		}
		res, err := g.remote.DiscoverRepositories(ctx, trusted, o)
		if err != nil {
			return Discovery{}, err
		}
		for i := range res.Repos {
			if (res.Repos[i].Initialized || res.Repos[i].Identity.Workspace.Path != "") && res.Repos[i].Identity.RemoteAuthority == "" {
				res.Repos[i].Identity.RemoteAuthority = g.remoteAuthority
			}
		}
		if err := ctx.Err(); err != nil {
			return Discovery{}, err
		}
		if err := g.ValidateIdentity(ctx, trusted); err != nil {
			return Discovery{}, err
		}
		return res, nil
	}
	if err := trusted.Validate(); err != nil {
		return Discovery{}, err
	}
	d := repoDiscovery{
		trusted: trusted,
		ignored: discoveryIgnored(trusted.Workspace.Path, o.Ignored),
		indices: make(map[string][]int),
	}
	if root := trusted.Worktree.Path; root != "" {
		d.add(DiscoveredRepo{Kind: RepoEnclosing, Root: root, Rel: ".", Initialized: true, Identity: trusted})
	}
	if o.MaxDepth != 0 && !d.isIgnored(trusted.Workspace.Path) {
		if err := d.scan(ctx, o.MaxDepth); err != nil {
			return Discovery{}, err
		}
	}
	if o.Submodules {
		if err := d.addSubmodules(ctx, g.withoutRepoOverrides()); err != nil {
			return Discovery{}, err
		}
	}
	result := d.result(o.Limit)
	if err := ctx.Err(); err != nil {
		return Discovery{}, err
	}
	err := trusted.Validate()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return Discovery{}, ctxErr
	}
	if err != nil {
		return Discovery{}, err
	}
	return result, nil
}

func (d *repoDiscovery) scan(ctx context.Context, maxDepth int) error {
	root, err := openDiscoveryRoot(d.trusted.Workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	return d.scanDirectory(ctx, root, ".", maxDepth)
}

func (d *repoDiscovery) scanDirectory(ctx context.Context, root *os.Root, name string, remaining int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := readDiscoveryDir(root, name, remaining != 0)
	if err != nil {
		return nil // Unreadable directories are skipped.
	}
	if name != "." {
		if repo, ok := d.inspect(root, name, filepath.ToSlash(name)); ok && repo.Initialized {
			repo.Kind = RepoNested
			d.add(repo)
		}
	}
	if remaining > 0 {
		remaining--
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.IsDir() || fsutil.EqualPath(entry.Name(), ".git") || fsutil.EqualPath(entry.Name(), "node_modules") {
			continue
		}
		child := filepath.Join(name, entry.Name())
		if d.isIgnored(filepath.Join(root.Name(), child)) {
			continue
		}
		if err := d.scanDirectory(ctx, root, child, remaining); err != nil {
			return err
		}
	}
	return nil
}

func readDiscoveryDir(root *os.Root, name string, descend bool) ([]fs.DirEntry, error) {
	subdir, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	defer subdir.Close()
	if !descend {
		return nil, nil
	}
	dir, err := subdir.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.ReadDir(-1)
}

// inspect checks the exact directory, so an enclosing repository never stands
// in for an absent or invalid .git at a candidate path.
func (d *repoDiscovery) inspect(root *os.Root, name, rel string) (DiscoveredRepo, bool) {
	dir := filepath.Join(root.Name(), name)
	repo := DiscoveredRepo{Root: dir, Rel: rel}
	marker, err := root.Lstat(filepath.Join(name, ".git"))
	if errors.Is(err, fs.ErrNotExist) {
		return repo, true
	}
	if err != nil || !marker.IsDir() && !marker.Mode().IsRegular() {
		return repo, false
	}
	id, err := InspectWorkspace(dir)
	if err != nil || id.Workspace != id.Worktree || !fsutil.EqualPath(id.Worktree.Path, dir) {
		return repo, false
	}
	if id.Worktree.Path != dir {
		resolvedRel, ok := discoveryRelative(d.trusted.Workspace.Path, id.Worktree.Path)
		if !ok {
			return DiscoveredRepo{}, false
		}
		repo.Root, repo.Rel = id.Worktree.Path, resolvedRel
	}
	repo.Initialized, repo.Identity = true, id
	repo.NeedsConsent = !d.trustsDirectory(id.GitDir.Path) || !d.trustsDirectory(id.CommonDir.Path)
	return repo, true
}

func (d *repoDiscovery) trustsDirectory(dir string) bool {
	_, inWorkspace := discoveryRelative(d.trusted.Workspace.Path, dir)
	_, inCommon := discoveryRelative(d.trusted.CommonDir.Path, dir)
	return inWorkspace || inCommon
}

func (d *repoDiscovery) addSubmodules(ctx context.Context, g Git) error {
	for i := 0; i < len(d.repos); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if repo := d.repos[i]; repo.Initialized {
			if err := d.readSubmodules(ctx, g, repo); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *repoDiscovery) readSubmodules(ctx context.Context, g Git, parent DiscoveredRepo) error {
	root, err := openDiscoveryRoot(parent.Identity.Worktree)
	if err != nil {
		return err
	}
	defer root.Close()
	out, err := readDiscoveryGitmodules(ctx, g, root)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return fmt.Errorf("gitx: read %q: %w", filepath.Join(parent.Root, ".gitmodules"), err)
	}
	for entry := range strings.SplitSeq(string(out), "\x00") {
		if err := ctx.Err(); err != nil {
			return err
		}
		key, value, ok := strings.Cut(entry, "\n")
		if !ok || !filepath.IsLocal(value) {
			continue
		}
		name := filepath.Clean(value)
		dir := filepath.Join(parent.Root, name)
		rel, inside := discoveryRelative(d.trusted.Workspace.Path, dir)
		if !inside || d.isIgnored(dir) || !canDiscoverSubmodule(root, name) {
			continue
		}
		if repo, ok := d.inspect(root, name, rel); ok {
			repo.Kind, repo.Parent = RepoSubmodule, parent.Root
			repo.Name = strings.TrimSuffix(strings.TrimPrefix(key, "submodule."), ".path")
			d.add(repo)
		}
	}
	return nil
}

// Bind a traversal to the directory that discovery already identified.
func openDiscoveryRoot(id DirectoryIdentity) (*os.Root, error) {
	root, err := os.OpenRoot(id.Path)
	if err != nil {
		return nil, errors.Join(ErrWorkspaceChanged, err)
	}
	dir, err := root.Open(".")
	if err == nil {
		var file [2]uint64
		file, err = directoryID(dir)
		dir.Close()
		if err == nil && file == id.File {
			return root, nil
		}
	}
	root.Close()
	return nil, errors.Join(ErrWorkspaceChanged, err)
}

func readDiscoveryGitmodules(ctx context.Context, g Git, root *os.Root) ([]byte, error) {
	info, err := root.Lstat(".gitmodules")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	file, opened, err := fsutil.OpenRegular(root, ".gitmodules")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if !os.SameFile(info, opened) {
		return nil, ErrWorkspaceChanged
	}
	// Read the open file and disable repository setup and config includes.
	opts := commandOptions{
		stdin: file,
		env:   []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + g.nullDevice()},
	}
	out, err := g.run(ctx, root.Name(), opts, "--git-dir=", "config", "--file", "-", "--no-includes", "-z",
		"--get-regexp", `^submodule\..*\.path$`)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && len(exit.Stderr) == 0 && len(out) == 0 {
		return nil, nil // The file has no matching keys.
	}
	return out, err
}

func canDiscoverSubmodule(root *os.Root, rel string) bool {
	if rel == "." {
		return false
	}
	dir := ""
	for part := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		if strings.EqualFold(part, ".git") || runtime.GOOS == "windows" && windowsRepoAlias(part) {
			return false
		}
		dir = filepath.Join(dir, part)
		info, err := root.Lstat(dir)
		if !errors.Is(err, fs.ErrNotExist) && (err != nil || !info.IsDir()) {
			return false
		}
	}
	return true
}

func discoveryIgnored(workspace string, paths []string) []string {
	ignored := make([]string, 0, len(paths))
	for _, dir := range paths {
		dir = filepath.FromSlash(dir)
		if !filepath.IsAbs(dir) {
			if !filepath.IsLocal(dir) {
				continue
			}
			dir = filepath.Join(workspace, dir)
		}
		if resolved, err := resolveRepoPath(filepath.Clean(dir)); err == nil {
			dir = resolved
		}
		ignored = append(ignored, dir)
	}
	return ignored
}

func (d *repoDiscovery) isIgnored(dir string) bool {
	for _, root := range d.ignored {
		if _, within := discoveryRelative(root, dir); within {
			return true
		}
	}
	return false
}

func discoveryRelative(root, dir string) (string, bool) {
	if root == "" {
		return "", false
	}
	for ancestor := dir; ; ancestor = filepath.Dir(ancestor) {
		if same, err := sameRepoPath(root, ancestor); err == nil && same {
			rel, err := filepath.Rel(ancestor, dir)
			return filepath.ToSlash(rel), err == nil
		}
		if filepath.Dir(ancestor) == ancestor {
			return "", false
		}
	}
}

func discoveryPathKey(dir string) string {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(dir)
	}
	return dir
}

func (d *repoDiscovery) index(dir string) (int, bool) {
	for _, i := range d.indices[discoveryPathKey(dir)] {
		if same, err := sameRepoPath(d.repos[i].Root, dir); err == nil && same {
			return i, true
		}
	}
	return 0, false
}

func (d *repoDiscovery) add(repo DiscoveredRepo) {
	if i, exists := d.index(repo.Root); exists {
		prev := &d.repos[i]
		if prev.Kind == RepoNested && repo.Kind == RepoSubmodule {
			prev.Kind, prev.Parent, prev.Name = repo.Kind, repo.Parent, repo.Name
		}
		return
	}
	key := discoveryPathKey(repo.Root)
	d.indices[key] = append(d.indices[key], len(d.repos))
	d.repos = append(d.repos, repo)
}

func (d *repoDiscovery) nearestParent(dir string) string {
	for parent := filepath.Dir(dir); parent != dir; parent = filepath.Dir(dir) {
		if i, found := d.index(parent); found {
			return d.repos[i].Root
		}
		dir = parent
	}
	return ""
}

func (d *repoDiscovery) result(limit int) Discovery {
	for i := range d.repos {
		if repo := &d.repos[i]; repo.Kind == RepoNested {
			repo.Parent = d.nearestParent(repo.Root)
		}
	}
	first := 0
	if len(d.repos) > 0 && d.repos[0].Kind == RepoEnclosing {
		first = 1
	}
	slices.SortFunc(d.repos[first:], func(a, b DiscoveredRepo) int {
		if order := compareDiscoveryNatural(strings.ToLower(a.Rel), strings.ToLower(b.Rel)); order != 0 {
			return order
		}
		return strings.Compare(a.Rel, b.Rel)
	})
	if limit <= 0 {
		limit = DefaultRepoLimit
	}
	if len(d.repos) > limit {
		return Discovery{Repos: slices.Clone(d.repos[:limit]), Truncated: true}
	}
	return Discovery{Repos: d.repos}
}

func compareDiscoveryNatural(a, b string) int {
	for a != "" && b != "" {
		if isDiscoveryDigit(a[0]) && isDiscoveryDigit(b[0]) {
			i, j := discoveryDigitRun(a), discoveryDigitRun(b)
			x, y := strings.TrimLeft(a[:i], "0"), strings.TrimLeft(b[:j], "0")
			if order := cmp.Compare(len(x), len(y)); order != 0 {
				return order
			}
			if order := strings.Compare(x, y); order != 0 {
				return order
			}
			a, b = a[i:], b[j:]
			continue
		}
		if order := cmp.Compare(a[0], b[0]); order != 0 {
			return order
		}
		a, b = a[1:], b[1:]
	}
	return cmp.Compare(len(a), len(b))
}

func isDiscoveryDigit(b byte) bool { return '0' <= b && b <= '9' }

func discoveryDigitRun(s string) int {
	i := 0
	for i < len(s) && isDiscoveryDigit(s[i]) {
		i++
	}
	return i
}

// DiscoveryAffected reports whether the slash path rel ends in .git or
// .gitmodules. It is safe to call concurrently.
func DiscoveryAffected(rel string) bool {
	base := path.Base(rel)
	return base == ".git" || base == ".gitmodules"
}
