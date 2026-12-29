package app

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitmulti"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// repoState holds the state and background pipeline of one open Git
// repository. Its methods run on the main thread, except seq and historyDirty,
// which background workers update atomically.
type repoState struct {
	target gitx.DiscoveredRepo
	repo   *gitx.Repo
	// gen orders repository lifetimes and invalidates stale results when a
	// repository closes; ctx is canceled as it closes.
	gen     uint64
	ctx     context.Context
	cancel  context.CancelFunc
	sched   *gitx.Scheduler
	seq     atomic.Uint64
	applied uint64
	closed  bool

	// wsRoot is the folder open, as the workbench names its files; real
	// the repository's root, as Git names it; sub where wsRoot is in the
	// repository ("." when wsRoot is the repo root or contains the repo);
	// repoRel where the repository is in wsRoot in slash form ("" or "."
	// when the repository contains or equals wsRoot).
	wsRoot, real, sub, repoRel string
	// folder is the label that qualifies the Rel of discovered repositories
	// in a multi-root workspace, where wsRoot is the root of the folder the
	// repository was discovered in; "" when Rel is relative to wsRoot.
	folder string

	fileHosting  editorGitHosting
	treeTracking gitTracking
	stash        gitStashViewState
	status       gitx.Status
	loaded       bool
	rebaseOnto   string
	last         gitx.Commit
	hasLast      bool
	// readErr is why the status last failed to read.
	readErr string
	// marks are the changed files by their paths; dirs the folders with
	// changes in them; byRel the files by their paths in the repository.
	marks               map[string]gitMark
	dirs                map[string]markKind
	byRel               map[string]gitx.FileStatus
	conflictFiles       []gitx.FileStatus
	conflictUnavailable map[string]string
	trackedFiles        []gitx.FileStatus
	untrackedFiles      []gitx.FileStatus
	// staged counts the files staged, tracked those of the changes that
	// Git tracks (which committing all takes), conflicts those
	// conflicting.
	staged, tracked, conflicts int
	// headRead tells that the gutters' bases are of the HEAD of the
	// status, head.
	headRead bool
	head     string

	worktrees     []gitx.Worktree
	worktreesGen  uint64
	worktreesRead *gitWorktreeRead

	submodules               []gitx.Submodule
	submodulesGen            uint64
	submodulesCancel         context.CancelFunc
	submodulesLoaded         bool
	submodulesDirty          bool
	submodulesHead           string
	submodulesHasHead        bool
	submodulesAppliedHead    string
	submodulesHasAppliedHead bool
	submodulesGitMod         string
	submodulesEntrySig       string
	submoduleDrifts          map[string]gitmulti.Drift
	submoduleDriftSigs       map[string]string
	submoduleDriftGen        uint64
	submoduleDriftCancel     context.CancelFunc

	// pending are the files whose staging runs; busy tells that a
	// commit, a discard, an undo or a checkout runs; remote is an
	// exchange with the remote under way.
	pending   map[string]bool
	busy      bool
	remote    *remoteOp
	autoFetch *gitAutoFetchState

	// historyDirty signals that non-index Git metadata changed for this
	// repository since its last applied status.
	historyDirty atomic.Bool
	// refreshPending marks a non-immediate repository whose working tree
	// changed and awaits window focus, a .git change, or manual refresh.
	refreshPending atomic.Bool
}

// repoStateKeyWithStyle normalizes a repository root path according to style
// (POSIX case-sensitive for remote hosts; local OS semantics otherwise).
func repoStateKeyWithStyle(style fsutil.PathStyle, root string) string {
	if root == "" {
		return ""
	}
	clean := style.Clean(root)
	if !style.CaseSensitive() {
		return strings.ToLower(clean)
	}
	return clean
}

// repoStateKey normalizes a repository root path according to fsutil.EqualPath
// semantics so repos map keys match case-insensitively on macOS and Windows.
func repoStateKey(root string) string {
	return repoStateKeyWithStyle(fsutil.LocalStyle(), root)
}

func (rs *repoState) pathStyle() fsutil.PathStyle {
	if rs != nil && rs.repo != nil {
		return rs.repo.Style()
	}
	if rs != nil && rs.target.Identity.IsRemote() {
		return fsutil.POSIXStyle()
	}
	return fsutil.LocalStyle()
}

func (g *gitState) pathStyle() fsutil.PathStyle {
	if g == nil {
		return fsutil.LocalStyle()
	}
	if g.remoteWorkspace {
		return fsutil.POSIXStyle()
	}
	if g.repoState != nil && ((g.repoState.repo != nil && g.repoState.repo.IsRemote()) || g.repoState.target.Identity.IsRemote()) {
		return fsutil.POSIXStyle()
	}
	if g.hasActiveRepo && g.activeRepo.Identity.IsRemote() {
		return fsutil.POSIXStyle()
	}
	for _, r := range g.discovery.Repos {
		if r.Identity.IsRemote() {
			return fsutil.POSIXStyle()
		}
	}
	for _, rs := range g.repos {
		if rs != nil && !rs.closed && rs.pathStyle().IsPOSIX() {
			return fsutil.POSIXStyle()
		}
	}
	return fsutil.LocalStyle()
}

func newPlaceholderRepoState(gen, submodulesGen uint64) *repoState {
	return &repoState{
		gen:           gen,
		submodulesGen: submodulesGen,
		closed:        true,
		pending:       map[string]bool{},
	}
}

func (g *gitState) init() {
	if g.repoState == nil {
		g.repoState = newPlaceholderRepoState(0, 0)
	}
	if g.repos == nil {
		g.repos = map[string]*repoState{}
	}
}

func (g *gitState) allocGen() uint64 {
	if g.repoState != nil && g.nextGen < g.repoState.gen {
		g.nextGen = g.repoState.gen
	}
	g.nextGen++
	return g.nextGen
}

func (g *gitState) isActiveRepoState(rs *repoState) bool {
	return rs != nil && g.repoState == rs
}

func (g *gitState) repoValid(rs *repoState, gen uint64) bool {
	return rs != nil && rs.gen == gen
}

func (g *gitState) repoIsCurrent(rs *repoState, gen uint64) bool {
	return rs != nil && g.repoState == rs && rs.gen == gen
}

func (g *gitState) openRepoStates() []*repoState {
	out := make([]*repoState, 0, len(g.repos)+1)
	seenCurrent := false
	for _, rs := range g.repos {
		if rs == nil || rs.closed {
			continue
		}
		if rs == g.repoState {
			seenCurrent = true
		}
		out = append(out, rs)
	}
	if !seenCurrent && g.repoState != nil && (g.repoState.repo != nil || g.repoState.sched != nil) {
		out = append(out, g.repoState)
	}
	return out
}

func (rs *repoState) key() string {
	root := rs.real
	if root == "" && rs.repo != nil {
		root = rs.repo.Root()
	}
	if root == "" {
		root = rs.target.Root
	}
	return repoStateKeyWithStyle(rs.pathStyle(), root)
}

func (rs *repoState) displayName() string {
	if rs == nil {
		return ""
	}
	if name := repoDisplayName(rs.target); name != "" {
		return name
	}
	style := rs.pathStyle()
	if rs.real != "" {
		return style.Base(rs.real)
	}
	if rs.repo != nil && rs.repo.Root() != "" {
		return style.Base(rs.repo.Root())
	}
	return ""
}

func (g *gitState) openRepoForTarget(r gitx.DiscoveredRepo) *repoState {
	key := repoStateKeyWithStyle(g.pathStyle(), r.Root)
	if key == "" {
		return nil
	}
	if rs := g.repos[key]; rs != nil && !rs.closed && rs.repo != nil {
		if r.Identity == (gitx.WorkspaceIdentity{}) || rs.target.Identity == (gitx.WorkspaceIdentity{}) || rs.target.Identity == r.Identity {
			return rs
		}
	}
	return nil
}

func (g *gitState) isMultiRepoOpen() bool {
	return len(g.openRepoStates()) >= 2
}

// multiPushEligibleRepos returns all open, non-placeholder, loaded repositories
// in discovery order with submodules following their parent.
func (g *gitState) multiPushEligibleRepos() []*repoState {
	var out []*repoState
	for _, rs := range g.orderedOpenRepos() {
		if rs != nil && !rs.closed && rs.repo != nil && rs.loaded {
			out = append(out, rs)
		}
	}
	return out
}

// activeRemoteOp returns the active repository's in-flight remote operation,
// falling back to any other open repository's remote operation during a batch.
func (g *gitState) activeRemoteOp() *remoteOp {
	if g.repoState != nil && g.repoState.remote != nil {
		return g.repoState.remote
	}
	for _, rs := range g.openRepoStates() {
		if rs.remote != nil {
			return rs.remote
		}
	}
	return nil
}

// orderedOpenRepos returns all open repositories in discovery order with
// submodules immediately following their parent repository.
func (g *gitState) orderedOpenRepos() []*repoState {
	open := g.openRepoStates()
	if len(open) <= 1 {
		return open
	}
	byKey := make(map[string]*repoState, len(open))
	var unkeyed []*repoState
	for _, rs := range open {
		if k := rs.key(); k != "" {
			byKey[k] = rs
		} else {
			unkeyed = append(unkeyed, rs)
		}
	}
	style := g.pathStyle()
	ordered := make([]*repoState, 0, len(open))
	seen := make(map[*repoState]bool, len(open))
	for _, it := range orderRepoPickerItems(g.discovery.Repos, "") {
		if rs := byKey[repoStateKeyWithStyle(style, it.repo.Root)]; rs != nil && !seen[rs] {
			seen[rs] = true
			ordered = append(ordered, rs)
		}
	}
	if len(ordered) < len(open) {
		var extra []*repoState
		for _, rs := range open {
			if !seen[rs] {
				extra = append(extra, rs)
			}
		}
		slices.SortFunc(extra, func(a, b *repoState) int {
			if c := strings.Compare(a.target.Rel, b.target.Rel); c != 0 {
				return c
			}
			return strings.Compare(a.key(), b.key())
		})
		targets := make([]gitx.DiscoveredRepo, len(extra))
		extraByKey := make(map[string]*repoState, len(extra))
		for i, rs := range extra {
			t := rs.target
			if t.Root == "" {
				t.Root = rs.real
			}
			targets[i] = t
			if k := repoStateKeyWithStyle(style, t.Root); k != "" {
				extraByKey[k] = rs
			}
		}
		for _, it := range orderRepoPickerItems(targets, "") {
			if rs := extraByKey[repoStateKeyWithStyle(style, it.repo.Root)]; rs != nil && !seen[rs] {
				seen[rs] = true
				ordered = append(ordered, rs)
			}
		}
		for _, rs := range unkeyed {
			if !seen[rs] {
				seen[rs] = true
				ordered = append(ordered, rs)
			}
		}
	}
	return ordered
}

// read reads the status (including ignored paths for the file tree) and the
// last commit of repo. It runs in the background.
func (rs *repoState) read(ctx context.Context, repo *gitx.Repo) statusResult {
	rs.refreshPending.Store(false)
	r := statusResult{seq: rs.seq.Add(1)}
	r.st, r.err = repo.StatusWithOptions(ctx, gitx.StatusOptions{IncludeIgnored: true})
	if r.err == nil {
		r.last, r.lastErr = repo.LastCommit(ctx)
		if op := r.st.Operation; op.Kind == gitx.OpRebase && op.Onto != "" {
			branches, err := repo.Branches(ctx)
			r.rebaseOnto, r.rebaseRefsErr = rebaseOntoLabel(op.Onto, branches), err
		}
	}
	return r
}

// pathAnchor returns the matching workbench-space directory wsBase and
// repository-relative slash prefix repoBase that denote the same directory on
// disk, unifying both containment relationships:
//   - workspace inside or equal to repository: (wsRoot, sub)
//   - repository strictly inside workspace:    (wsRoot/repoRel, ".")
func (rs *repoState) pathAnchor() (wsBase, repoBase string) {
	if rs.wsRoot == "" {
		return "", "."
	}
	style := rs.pathStyle()
	if rs.repoRel != "" && rs.repoRel != "." {
		return style.Join(rs.wsRoot, style.FromSlash(rs.repoRel)), "."
	}
	sub := rs.sub
	if sub == "" {
		sub = "."
	}
	return rs.wsRoot, sub
}

// discoveryRel is where rs is as discovery names it in its Rel.
func (rs *repoState) discoveryRel() string {
	if rs.folder == "" {
		return rs.repoRel
	}
	if rs.repoRel == "" || rs.repoRel == "." {
		return rs.folder
	}
	return rs.folder + "/" + rs.repoRel
}

// forEachChildRepo calls fn for each initialized discovered repository whose
// root lies strictly inside rs.
func (rs *repoState) forEachChildRepo(discovered []gitx.DiscoveredRepo, fn func(wsRoot, realRoot, relInCurrent string) bool) {
	rs.forEachDiscoveredChildRepo(discovered, false, fn)
}

func (rs *repoState) forEachDiscoveredChildRepo(discovered []gitx.DiscoveredRepo, includeUninit bool, fn func(wsRoot, realRoot, relInCurrent string) bool) {
	if len(discovered) == 0 {
		return
	}
	style := rs.pathStyle()
	currentRel := rs.repoRel
	sub := rs.sub
	if sub == "" {
		sub = "."
	}
	for _, r := range discovered {
		if !includeUninit && !r.Initialized {
			continue
		}
		rel, inFolder := folderRelOf(rs.folder, r.Rel)
		if !inFolder || rel == "" || rel == "." {
			continue
		}
		var relInCurrent string
		if currentRel == "" || currentRel == "." {
			if sub == "." {
				relInCurrent = rel
			} else {
				relInCurrent = sub + "/" + rel
			}
		} else {
			rest, ok := cutRelPrefixWithStyle(style, rel, currentRel)
			if !ok || rest == "." {
				continue
			}
			relInCurrent = rest
		}
		childWS := ""
		if rs.wsRoot != "" {
			childWS = style.Join(rs.wsRoot, style.FromSlash(rel))
		}
		if !fn(childWS, r.Root, relInCurrent) {
			return
		}
	}
}

func (rs *repoState) inChildRepo(discovered []gitx.DiscoveredRepo, path string, includeRoot bool) bool {
	style := rs.pathStyle()
	matched := false
	rs.forEachChildRepo(discovered, func(childWS, childReal, _ string) bool {
		if rel, ok := relWithinWithStyle(style, childWS, path); ok && (includeRoot || rel != ".") {
			matched = true
			return false
		}
		if rel, ok := relWithinWithStyle(style, childReal, path); ok && (includeRoot || rel != ".") {
			matched = true
			return false
		}
		return true
	})
	return matched
}

func (rs *repoState) relInChildRepo(discovered []gitx.DiscoveredRepo, rel string, includeRoot bool) bool {
	style := rs.pathStyle()
	matched := false
	rs.forEachChildRepo(discovered, func(_, _, childRel string) bool {
		if rest, ok := cutRelPrefixWithStyle(style, rel, childRel); ok && (includeRoot || rest != ".") {
			matched = true
			return false
		}
		return true
	})
	return matched
}

// absPath is the path of rel, a path in the repository, as the workbench
// names it: in the folder open when it is in it, else in the repository.
func (rs *repoState) absPath(rel string) string {
	style := rs.pathStyle()
	wsBase, repoBase := rs.pathAnchor()
	if wsBase != "" {
		if rest, ok := cutRelPrefixWithStyle(style, rel, repoBase); ok {
			if rest == "." || rest == "" {
				return wsBase
			}
			return style.Join(wsBase, style.FromSlash(rest))
		}
	}
	if rs.repo != nil {
		if abs, err := rs.repo.Abs(rel); err == nil {
			return abs
		}
	}
	return style.Join(rs.real, style.FromSlash(rel))
}

// relPath is the path in rs of path, which the workbench names; false for one
// outside rs or inside a nested repository/submodule of rs.
func (rs *repoState) relPath(discovered []gitx.DiscoveredRepo, path string) (string, bool) {
	if rs.repo == nil {
		return "", false
	}
	if rs.inChildRepo(discovered, path, false) {
		return "", false
	}
	style := rs.pathStyle()
	wsBase, repoBase := rs.pathAnchor()
	if rel, ok := relWithinWithStyle(style, wsBase, path); ok {
		if repoBase == "." {
			return rel, true
		}
		if rel == "." {
			return repoBase, true
		}
		return repoBase + "/" + rel, true
	}
	if rel, err := rs.repo.Rel(path); err == nil && rel != "." {
		if rs.relInChildRepo(discovered, rel, false) {
			return "", false
		}
		return rel, true
	}
	if rs.repo.Root() == "" && rs.real != "" {
		if rel, ok := relWithinWithStyle(style, rs.real, path); ok && rel != "." {
			if rs.relInChildRepo(discovered, rel, false) {
				return "", false
			}
			return rel, true
		}
	}
	return "", false
}

func (g *gitState) relPath(path string) (string, bool) {
	return g.repoState.relPath(g.discovery.Repos, path)
}

const repoForCacheLimit = 512

func (g *gitState) invalidateRepoForCache() {
	if g == nil {
		return
	}
	g.repoForCache = nil
	g.repoForCacheRepos = 0
	g.repoForCacheDisc = 0
	g.repoForCacheActive = nil
	g.repoForCacheActiveRepo = nil
}

func (rs *repoState) inUninitializedChildRepo(discovered []gitx.DiscoveredRepo, path, rel string) bool {
	style := rs.pathStyle()
	matched := false
	rs.forEachDiscoveredChildRepo(discovered, true, func(childWS, childReal, childRel string) bool {
		if r, ok := relWithinWithStyle(style, childWS, path); ok && r != "." {
			matched = true
			return false
		}
		if r, ok := relWithinWithStyle(style, childReal, path); ok && r != "." {
			matched = true
			return false
		}
		if rel != "" {
			if rest, ok := cutRelPrefixWithStyle(style, rel, childRel); ok && rest != "." {
				matched = true
				return false
			}
		}
		return true
	})
	return matched
}

func (rs *repoState) inIgnoredChildRepo(ignored []string, path string) bool {
	if len(ignored) == 0 {
		return false
	}
	style := rs.pathStyle()
	wsBase, repoBase := rs.pathAnchor()
	for _, raw := range ignored {
		ign := strings.TrimSpace(raw)
		if ign == "" {
			continue
		}
		ignPath := style.FromSlash(ign)
		if !style.IsAbs(ignPath) {
			if rs.wsRoot == "" {
				continue
			}
			ignPath = style.Join(rs.wsRoot, ignPath)
		}
		ignPath = style.Clean(ignPath)
		childRel := ""
		isChild := false
		if r, ok := relWithinWithStyle(style, wsBase, ignPath); ok && r != "." {
			isChild = true
			if repoBase == "." {
				childRel = r
			} else {
				childRel = repoBase + "/" + r
			}
		}
		if !isChild && rs.real != "" {
			if r, ok := relWithinWithStyle(style, rs.real, ignPath); ok && r != "." {
				isChild = true
				childRel = r
			}
		}
		if !isChild {
			continue
		}
		if r, ok := relWithinWithStyle(style, ignPath, path); ok && r != "." {
			return true
		}
		if rs.real != "" && childRel != "" {
			realIgn := style.Join(rs.real, style.FromSlash(childRel))
			if r, ok := relWithinWithStyle(style, realIgn, path); ok && r != "." {
				return true
			}
		}
	}
	return false
}

func (rs *repoState) matchPath(discovered []gitx.DiscoveredRepo, ignored []string, path string) (string, int, bool) {
	if rs == nil || rs.repo == nil {
		return "", 0, false
	}
	rel, ok := rs.relPath(discovered, path)
	if !ok {
		return "", 0, false
	}
	if rs.inUninitializedChildRepo(discovered, path, rel) || rs.inIgnoredChildRepo(ignored, path) {
		return "", 0, false
	}
	root := rs.real
	if root == "" && rs.repo != nil {
		root = rs.repo.Root()
	}
	if root == "" {
		root, _ = rs.pathAnchor()
	}
	return rel, len(rs.pathStyle().Clean(root)), true
}

// repoFor returns the open repository that owns path, choosing the innermost
// (longest root) repository when repositories are nested. It returns nil if
// path lies outside all open repositories or inside an unopened child
// repository. Must be called on the main thread.
func (g *gitState) repoFor(path string) *repoState {
	if g == nil || path == "" {
		return nil
	}
	key := repoStateKeyWithStyle(g.pathStyle(), path)
	if key == "" {
		return nil
	}
	var activeRepo *gitx.Repo
	if g.repoState != nil {
		activeRepo = g.repoState.repo
	}
	if g.repoForCache != nil &&
		g.repoForCacheRepos == len(g.repos) &&
		g.repoForCacheDisc == len(g.discovery.Repos) &&
		g.repoForCacheActive == g.repoState &&
		g.repoForCacheActiveRepo == activeRepo {
		if cached, ok := g.repoForCache[key]; ok {
			if cached == nil || (cached.repo != nil && (!cached.closed || cached == g.repoState)) {
				return cached
			}
		}
	} else {
		g.repoForCache = nil
	}
	var best *repoState
	bestLen := -1
	for _, rs := range g.openRepoStates() {
		_, baseLen, ok := rs.matchPath(g.discovery.Repos, g.ignoredRepos, path)
		if !ok {
			continue
		}
		if best == nil || baseLen > bestLen ||
			(baseLen == bestLen && (rs == g.repoState || (best != g.repoState && rs.key() < best.key()))) {
			best = rs
			bestLen = baseLen
		}
	}
	if g.repoForCache == nil || len(g.repoForCache) >= repoForCacheLimit {
		g.repoForCache = make(map[string]*repoState)
		g.repoForCacheRepos = len(g.repos)
		g.repoForCacheDisc = len(g.discovery.Repos)
		g.repoForCacheActive = g.repoState
		g.repoForCacheActiveRepo = activeRepo
	}
	g.repoForCache[key] = best
	return best
}

func (rs *repoState) changesAffectRepo(discovered []gitx.DiscoveredRepo, changes []workspace.Change) bool {
	style := rs.pathStyle()
	gitDir := rs.absPath(".git")
	if rs.repo != nil {
		if rel, err := style.Rel(rs.real, rs.repo.GitDir()); err == nil && style.IsLocal(rel) {
			gitDir = rs.absPath(style.ToSlash(rel))
		}
	}
	wsBase, _ := rs.pathAnchor()
	for _, ch := range changes {
		if ch.Op == workspace.Degraded {
			continue
		}
		if ch.Op == workspace.Hint {
			if rs.hintAffectsRepo(discovered, ch.Path, wsBase, gitDir) {
				return true
			}
			continue
		}
		for _, p := range []string{ch.Path, ch.OldPath} {
			if p == "" {
				continue
			}
			if rs.pathChangeAffectsRepo(discovered, p, wsBase, gitDir) {
				return true
			}
		}
	}
	return false
}

func (g *gitState) changesAffectRepo(changes []workspace.Change) bool {
	return g.repoState.changesAffectRepo(g.discovery.Repos, changes)
}

func (rs *repoState) pathChangeAffectsRepo(discovered []gitx.DiscoveredRepo, p, wsBase, gitDir string) bool {
	style := rs.pathStyle()
	if _, inGit := relWithinWithStyle(style, gitDir, p); inGit {
		return false
	}
	inCurrent := false
	if wsBase != "" {
		_, inCurrent = relWithinWithStyle(style, wsBase, p)
	}
	if !inCurrent && rs.real != "" {
		_, inCurrent = relWithinWithStyle(style, rs.real, p)
	}
	if !inCurrent {
		return false
	}
	return !rs.inChildRepo(discovered, p, true)
}

func (rs *repoState) hintAffectsRepo(discovered []gitx.DiscoveredRepo, dir, wsBase, gitDir string) bool {
	if dir == "" {
		return false
	}
	style := rs.pathStyle()
	if _, inGit := relWithinWithStyle(style, gitDir, dir); inGit {
		return false
	}
	for _, base := range []string{wsBase, rs.real} {
		if base == "" {
			continue
		}
		if _, anc := relWithinWithStyle(style, dir, base); anc {
			return true
		}
		if _, sub := relWithinWithStyle(style, base, dir); sub {
			return !rs.inChildRepo(discovered, dir, true)
		}
	}
	return false
}

func (rs *repoState) changesAffectGitmodules(discovered []gitx.DiscoveredRepo, changes []workspace.Change) bool {
	if rs.repo == nil {
		return false
	}
	style := rs.pathStyle()
	gitDir := rs.absPath(".git")
	if rel, err := style.Rel(rs.real, rs.repo.GitDir()); err == nil && style.IsLocal(rel) {
		gitDir = rs.absPath(style.ToSlash(rel))
	}
	wsBase, _ := rs.pathAnchor()
	for _, ch := range changes {
		if ch.Op == workspace.Degraded {
			continue
		}
		for _, p := range []string{ch.Path, ch.OldPath} {
			if p != "" && style.Base(p) == ".gitmodules" && rs.pathChangeAffectsRepo(discovered, p, wsBase, gitDir) {
				return true
			}
		}
	}
	return false
}

func (rs *repoState) writeBlocked() bool {
	return rs.busy || rs.remote != nil || len(rs.pending) != 0
}

func (rs *repoState) integrationBlocked() bool {
	return rs.status.Operation.Kind != gitx.OpNone
}

func (rs *repoState) submoduleActionDisabled() (bool, string) {
	if rs.remote != nil && rs.remote.kind == remoteSubmoduleUpdate {
		return true, locales.GitSubmoduleUpdating()
	}
	if rs.writeBlocked() {
		return true, locales.GitSubmoduleWriteInProgress()
	}
	return false, ""
}

func (rs *repoState) operationStatus() (title, subject string) {
	status := rs.status
	if status.Operation.Kind == gitx.OpRebase && rs.rebaseOnto != "" {
		status.Operation.Onto = rs.rebaseOnto
	}
	return operationStatus(status)
}

// allStaged tells whether every change but the conflicts is staged, which
// makes the summary's button unstage them all.
func (rs *repoState) allStaged() bool {
	for _, f := range rs.status.Files {
		if !f.Conflict && checkOf(f) != ui.CheckOn {
			return false
		}
	}
	return len(rs.status.Files) > rs.conflicts
}

func mergeDirMark(old markKind, hasOld bool, next markKind) markKind {
	switch {
	case !hasOld, old == next:
		return next
	case old == markConflict, next == markConflict:
		return markConflict
	default:
		return markModified
	}
}

func bubbleDirMarkWithStyle(style fsutil.PathStyle, dirs map[string]markKind, startDir, wsRoot string, kind markKind) {
	if wsRoot == "" || kind == markNone {
		return
	}
	for d := startDir; insideWithStyle(style, d, wsRoot) && !style.Equal(d, wsRoot); {
		old, ok := dirs[d]
		dirs[d] = mergeDirMark(old, ok, kind)
		parent := style.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
}

// indexStatusData updates rs's marks, directory marks, lookup table, counts,
// and categorized file slices from rs.status.Files.
func (rs *repoState) indexStatusData() {
	style := rs.pathStyle()
	files := slices.Clone(rs.status.Files)
	slices.SortFunc(files, func(a, b gitx.FileStatus) int { return strings.Compare(a.Path, b.Path) })
	rs.marks = make(map[string]gitMark, len(files))
	rs.dirs = map[string]markKind{}
	rs.byRel = make(map[string]gitx.FileStatus, len(files))
	rs.staged, rs.tracked, rs.conflicts = 0, 0, 0
	rs.conflictFiles = rs.conflictFiles[:0]
	rs.trackedFiles = rs.trackedFiles[:0]
	rs.untrackedFiles = rs.untrackedFiles[:0]
	wsRoot := ""
	if rs.wsRoot != "" {
		wsRoot = style.Clean(rs.wsRoot)
	}
	for _, f := range files {
		m := markOf(f)
		abs := rs.absPath(f.Path)
		rs.marks[abs] = m
		rs.byRel[f.Path] = f
		bubbleDirMarkWithStyle(style, rs.dirs, style.Dir(abs), wsRoot, m.kind)
		switch {
		case f.Conflict:
			rs.conflicts++
			rs.conflictFiles = append(rs.conflictFiles, f)
		case f.Index == '?':
			rs.untrackedFiles = append(rs.untrackedFiles, f)
		default:
			rs.tracked++
			if f.Index != '.' {
				rs.staged++
			}
			rs.trackedFiles = append(rs.trackedFiles, f)
		}
	}
}

// rebuildTreeMarks merges file marks, directory marks, and Git-ignored paths
// across all open repositories for the file tree view. For an open submodule,
// the parent repository's submodule entry only marks the submodule directory
// when its recorded commit changed (or conflicted); working-tree edits inside
// the submodule bubble up from the submodule's own status.
func (g *gitState) rebuildTreeMarks() {
	open := g.openRepoStates()
	repos := open
	if len(repos) == 0 && g.repoState != nil && (len(g.repoState.status.Files) > 0 || len(g.repoState.status.Ignored) > 0) {
		repos = []*repoState{g.repoState}
	}
	if len(repos) == 0 {
		g.treeMarks = nil
		g.treeDirs = nil
		g.treeIgnored = nil
		g.treeRepoRoots = nil
		return
	}
	style := g.pathStyle()
	openRoots := make(map[string]bool, len(open)*2)
	for _, rs := range open {
		wsBase, _ := rs.pathAnchor()
		for _, root := range []string{wsBase, rs.real, rs.target.Root} {
			if k := repoStateKeyWithStyle(style, root); k != "" {
				openRoots[k] = true
			}
		}
		if rs.repo != nil {
			if k := repoStateKeyWithStyle(style, rs.repo.Root()); k != "" {
				openRoots[k] = true
			}
		}
	}
	repoOwners := make(map[string]*repoState, len(repos)*2)
	repoRoots := make(map[string]bool, len(repos)*2)
	recordRepoRoot := func(root string, rs *repoState) {
		if k := repoStateKeyWithStyle(style, root); k != "" {
			repoOwners[k] = rs
			repoRoots[k] = true
		}
	}
	for _, rs := range repos {
		if wsBase, repoBase := rs.pathAnchor(); wsBase != "" && repoBase == "." {
			recordRepoRoot(wsBase, rs)
		}
		recordRepoRoot(rs.real, rs)
		recordRepoRoot(rs.target.Root, rs)
		if rs.repo != nil {
			recordRepoRoot(rs.repo.Root(), rs)
		}
	}
	marks := map[string]gitMark{}
	dirs := map[string]markKind{}
	ignored := map[string]bool{}
	for _, rs := range repos {
		rsStyle := rs.pathStyle()
		wsRoot := ""
		if rs.wsRoot != "" {
			wsRoot = rsStyle.Clean(rs.wsRoot)
		}
		for _, f := range rs.status.Files {
			abs := rs.absPath(f.Path)
			m := markOf(f)
			markKey := repoStateKeyWithStyle(style, abs)
			if f.Submodule {
				subOpen := openRoots[markKey]
				if !subOpen && rs.repo != nil {
					if realAbs, err := rs.repo.Abs(f.Path); err == nil {
						subOpen = openRoots[repoStateKeyWithStyle(style, realAbs)]
					}
				}
				if subOpen {
					if !f.SubmoduleState.CommitChanged && !f.Conflict {
						continue
					}
					if markKey != "" {
						marks[markKey] = m
					}
					if wsRoot != "" && insideWithStyle(rsStyle, abs, wsRoot) && !rsStyle.Equal(abs, wsRoot) {
						old, ok := dirs[abs]
						dirs[abs] = mergeDirMark(old, ok, m.kind)
					}
					bubbleDirMarkWithStyle(rsStyle, dirs, rsStyle.Dir(abs), wsRoot, m.kind)
					continue
				}
			}
			if markKey != "" {
				marks[markKey] = m
			}
			bubbleDirMarkWithStyle(rsStyle, dirs, rsStyle.Dir(abs), wsRoot, m.kind)
		}
		for _, raw := range rs.status.Ignored {
			rel := strings.TrimSuffix(raw, "/")
			if rel == "" || rel == "." {
				continue
			}
			var abs string
			if wsRoot != "" && rs.sub != "" && rs.sub != "." {
				if _, ok := cutRelPrefixWithStyle(rsStyle, rs.sub, rel); ok {
					abs = wsRoot
				} else {
					abs = rs.absPath(rel)
					if _, ok := relWithinWithStyle(rsStyle, wsRoot, abs); !ok {
						continue
					}
				}
			} else {
				abs = rs.absPath(rel)
				if wsRoot != "" {
					if _, ok := relWithinWithStyle(rsStyle, wsRoot, abs); !ok {
						continue
					}
				}
			}
			if claimedByOtherRepoWithStyle(style, abs, rs, repoOwners) {
				continue
			}
			if k := repoStateKeyWithStyle(style, abs); k != "" {
				ignored[k] = true
			}
		}
	}
	g.treeMarks = marks
	g.treeDirs = dirs
	if len(ignored) > 0 {
		g.treeIgnored = ignored
	} else {
		g.treeIgnored = nil
	}
	g.treeRepoRoots = repoRoots
}

func claimedByOtherRepoWithStyle(style fsutil.PathStyle, abs string, owner *repoState, repoOwners map[string]*repoState) bool {
	if abs == "" || len(repoOwners) == 0 {
		return false
	}
	for d := style.Clean(abs); ; {
		if found, ok := repoOwners[repoStateKeyWithStyle(style, d)]; ok {
			return found != owner
		}
		parent := style.Dir(d)
		if parent == d {
			return false
		}
		d = parent
	}
}

func (g *gitState) treeFileMark(path string) gitMark {
	if path == "" {
		return gitMark{}
	}
	if g.treeMarks != nil {
		return g.treeMarks[repoStateKeyWithStyle(g.pathStyle(), path)]
	}
	if g.repoState == nil || len(g.marks) == 0 {
		return gitMark{}
	}
	if m, ok := g.marks[path]; ok {
		return m
	}
	style := g.pathStyle()
	clean := style.Clean(path)
	if m, ok := g.marks[clean]; ok {
		return m
	}
	if !style.CaseSensitive() {
		for k, m := range g.marks {
			if style.Equal(k, clean) {
				return m
			}
		}
	}
	return gitMark{}
}

func (g *gitState) treeDirMark(path string) markKind {
	if g.treeDirs != nil {
		return g.treeDirs[path]
	}
	return g.dirs[path]
}

// treeIsIgnored reports whether path or any ancestor directory within its
// owning open repository is matched by Git ignore rules. Ancestor lookup stops
// at open repository roots so a parent repository's ignore rule never bleeds
// into an open nested repository or dims that nested repository's root.
func (g *gitState) treeIsIgnored(path string) bool {
	if path == "" || len(g.treeIgnored) == 0 {
		return false
	}
	style := g.pathStyle()
	for cur := style.Clean(path); ; {
		key := repoStateKeyWithStyle(style, cur)
		if g.treeRepoRoots[key] {
			return false
		}
		if g.treeIgnored[key] {
			return true
		}
		parent := style.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

// rebuildActiveRows rebuilds the active repository's flat row list.
func (g *gitState) rebuildActiveRows() {
	g.rows = g.rows[:0]
	for _, grp := range []struct {
		title    string
		conflict bool
		files    []gitx.FileStatus
	}{
		{locales.GitGroupConflicts(), true, g.conflictFiles},
		{locales.GitGroupTracked(), false, g.trackedFiles},
		{locales.GitGroupUntracked(), false, g.untrackedFiles},
	} {
		if len(grp.files) > 0 {
			g.rows = append(g.rows, gitRow{group: grp.title, conflict: grp.conflict})
			for _, f := range grp.files {
				g.rows = append(g.rows, gitRow{file: f})
			}
		}
	}
}

func (g *gitState) changeViewRepos() []*repoState {
	if open := g.orderedOpenRepos(); len(open) > 0 {
		return open
	}
	if g.repoState != nil {
		return []*repoState{g.repoState}
	}
	return nil
}

func (g *gitState) rowRepo(row gitChangeRow) *repoState {
	if row.repo != nil {
		return row.repo
	}
	return g.repoState
}

func (g *gitState) sectionFileCount(section int) int {
	n := 0
	for _, rs := range g.changeViewRepos() {
		n += len(repoSectionFiles(rs, section))
	}
	return n
}

func (g *gitState) totalChangeCount() int {
	n := 0
	for _, rs := range g.changeViewRepos() {
		n += len(rs.status.Files)
	}
	return n
}

func (g *gitState) totalConflictCount() int {
	n := 0
	for _, rs := range g.changeViewRepos() {
		n += rs.conflicts
	}
	return n
}

func (g *gitState) allReposStaged() bool {
	total, conflicts := 0, 0
	for _, rs := range g.changeViewRepos() {
		for _, f := range rs.status.Files {
			if !f.Conflict && checkOf(f) != ui.CheckOn {
				return false
			}
		}
		total += len(rs.status.Files)
		conflicts += rs.conflicts
	}
	return total > conflicts
}

func (g *gitState) allStageableReposBusy() bool {
	anyStageable := false
	for _, rs := range g.changeViewRepos() {
		if len(rs.status.Files) > rs.conflicts {
			anyStageable = true
			if !rs.busy {
				return false
			}
		}
	}
	return anyStageable
}

func (g *gitState) validChangeKeys() map[string]bool {
	repos := g.changeViewRepos()
	multi := len(repos) >= 2
	valid := make(map[string]bool)
	for _, rs := range repos {
		for _, f := range rs.status.Files {
			valid[gitChangeKey(rs, f.Path, multi)] = true
		}
	}
	return valid
}

// rebuildMergedChangesView updates the merged changes selection and section
// rows across all open repositories without modifying the active repository's
// flat g.rows list.
func (g *gitState) rebuildMergedChangesView() {
	repos := g.changeViewRepos()
	multi := len(repos) >= 2
	if multi != g.changesKeyMulti {
		var single *repoState
		if multi {
			single = g.repoState
		} else if len(repos) == 1 {
			single = repos[0]
		}
		g.changesSelection.migrateKeys(single, multi)
		g.changesKeyMulti = multi
	}
	g.changesSelection.retainKeys(g.validChangeKeys())
	g.rebuildChangeRows()
}

// rebuildStatusView rebuilds the active repository's flat row list and the
// merged changes rows.
func (g *gitState) rebuildStatusView() {
	g.rebuildActiveRows()
	g.rebuildMergedChangesView()
}

// updateRepo runs fn on the main thread only if rs still holds gen.
func (w *Workbench) updateRepo(rs *repoState, gen uint64, fn func()) {
	w.update(func() {
		if w.git.repoValid(rs, gen) {
			fn()
		}
	})
}

// updateCurrentRepo runs fn on the main thread only if rs is still the active
// repository and still holds gen.
func (w *Workbench) updateCurrentRepo(rs *repoState, gen uint64, fn func()) {
	w.update(func() {
		if w.git.repoIsCurrent(rs, gen) {
			fn()
		}
	})
}

// openRepoState allocates a new repoState with its own generation, context,
// scheduler, and Git-directory watcher, and registers it in w.git.repos.
func (w *Workbench) openRepoState(target gitx.DiscoveredRepo, repo *gitx.Repo, root, real, sub, repoRel string) *repoState {
	return w.openFolderRepoState(target, repo, "", root, real, sub, repoRel)
}

// openFolderRepoState is openRepoState for a repository discovered in the
// multi-root workspace folder labeled folder, rooted at root.
func (w *Workbench) openFolderRepoState(target gitx.DiscoveredRepo, repo *gitx.Repo, folder, root, real, sub, repoRel string) *repoState {
	g := &w.git
	g.init()
	parentCtx := w.trust.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	rs := &repoState{
		target:  target,
		repo:    repo,
		gen:     g.allocGen(),
		ctx:     ctx,
		cancel:  cancel,
		wsRoot:  root,
		real:    real,
		sub:     sub,
		repoRel: repoRel,
		folder:  folder,
		pending: map[string]bool{},
	}
	gen := rs.gen
	if repo != nil {
		rs.sched = gitx.NewScheduler(func(sctx context.Context) {
			res := rs.read(sctx, repo)
			if sctx.Err() != nil {
				return
			}
			w.updateRepo(rs, gen, func() {
				w.applyStatus(rs, res)
			})
		})
		w.watchGitDir(rs)
	}
	if key := rs.key(); key != "" {
		if old := g.repos[key]; old != nil && old != rs {
			w.closeRepoState(old)
		}
		g.repos[key] = rs
	}
	g.invalidateRepoForCache()
	g.rebuildTreeMarks()
	w.recomputeBranchSync()
	if target.Kind == gitx.RepoSubmodule && repo != nil {
		w.refreshParentSubmoduleDrifts(rs)
	}
	return rs
}

// closeRepoState stops all background activity belonging to rs, invalidates
// its generation, marks it closed, and removes it from w.git.repos.
func (w *Workbench) closeRepoState(rs *repoState) {
	if rs == nil {
		return
	}
	g := &w.git
	key := rs.key()
	oldGen := rs.gen
	wasActive := g.repoState == rs
	rs.closed = true
	rs.gen = g.allocGen()
	rs.autoFetch.stop()
	rs.autoFetch = nil
	if g.commitEditor.repo == rs || g.repoState == rs {
		g.commitEditor.closeRepo()
	}
	if rs.sched != nil {
		rs.sched.Close()
		rs.sched = nil
	}
	if rs.cancel != nil {
		rs.cancel()
		rs.cancel = nil
	}
	rs.repo, rs.loaded, rs.hasLast = nil, false, false
	rs.fileHosting = editorGitHosting{}
	rs.treeTracking = gitTracking{}
	rs.stash = gitStashViewState{}
	rs.worktrees, rs.worktreesRead = nil, nil
	rs.status, rs.last, rs.readErr, rs.rebaseOnto = gitx.Status{}, gitx.Commit{}, "", ""
	rs.conflictUnavailable = nil
	rs.marks, rs.dirs, rs.byRel = nil, nil, nil
	rs.conflictFiles, rs.trackedFiles, rs.untrackedFiles = nil, nil, nil
	rs.staged, rs.tracked, rs.conflicts = 0, 0, 0
	rs.headRead, rs.head = false, ""
	rs.submodulesGen++
	if rs.submodulesCancel != nil {
		rs.submodulesCancel()
		rs.submodulesCancel = nil
	}
	rs.submodules = nil
	rs.submodulesLoaded = false
	rs.submodulesDirty = false
	rs.submodulesHead = ""
	rs.submodulesHasHead = false
	rs.submodulesAppliedHead = ""
	rs.submodulesHasAppliedHead = false
	rs.submodulesGitMod = ""
	rs.submodulesEntrySig = ""
	rs.submoduleDriftGen++
	if rs.submoduleDriftCancel != nil {
		rs.submoduleDriftCancel()
		rs.submoduleDriftCancel = nil
	}
	rs.submoduleDrifts = nil
	rs.submoduleDriftSigs = nil
	rs.pending = map[string]bool{}
	rs.busy, rs.remote = false, nil
	rs.historyDirty.Store(false)
	rs.refreshPending.Store(false)
	if key != "" && g.repos[key] == rs {
		delete(g.repos, key)
	}
	g.invalidateRepoForCache()
	g.rebuildTreeMarks()
	w.recomputeBranchSync()
	if w.form != nil && w.form.repoBound && (w.form.repo == rs || (w.form.repo == nil && g.repoState == rs)) {
		w.form = nil
	}
	if g.conflictDialog != nil && g.conflictDialog.repo == rs {
		g.conflictDialog = nil
	}
	w.removeClosedGitLogRepo(rs)
	if w.branches.repo == rs || w.branches.originRepo == rs || (w.branches.open && (w.branches.view == branchViewAll || w.branches.view == branchViewRepos)) {
		w.branches = branchPicker{}
	}
	if w.gitGutter != nil && (w.gitGutter.repo == rs || (w.gitGutter.tab != nil && (w.gitGutter.tab.baseRepo == rs || (w.gitGutter.tab.baseRepo == nil && wasActive)))) {
		w.gitGutter = nil
	}
	for _, t := range w.tabs {
		if t.merge != nil && (t.merge.repo == rs || (t.merge.repo == nil && wasActive)) {
			t.merge.saving = false
		}
		if t.st != nil {
			if t.baseRepo == rs || (t.baseRepo == nil && t.st.DiffBase != nil && wasActive) {
				w.clearTabBase(t)
			}
			blameMatches := t.blame.key.repo == rs || (t.blame.key.repo == nil && oldGen != 0 && t.blame.key.repoGen == oldGen)
			trackingMatches := t.gitTracking.identity.repo == rs || (t.gitTracking.identity.repo == nil && oldGen != 0 && t.gitTracking.identity.repoGen == oldGen)
			if blameMatches || trackingMatches || (wasActive && t.blame.key.repo == nil && t.gitTracking.identity.repo == nil && t.blame.open) {
				t.blame.open = false
				t.blame.reset(blameKey{})
				t.setBlameInlay(nil)
				if trackingMatches {
					t.gitTracking = gitTracking{}
				}
			}
		}
		if d := t.diff; d != nil {
			if d.mode == diffCompare && d.comparison != nil && (d.comparison.repo == rs || (d.comparison.repo == nil && wasActive)) {
				if compare := d.comparison; compare.loading {
					compare.loading = false
					if compare.result.left == "" {
						compare.result.err = gitx.ErrNotRepo
					}
				}
			} else if d.repo == rs || (d.repo == nil && wasActive && (d.mode == diffCompareFile || d.mode == diffRevisionWorking)) {
				if d.loading {
					d.loading, d.blocking = false, false
					d.err = locales.GitNotRepoTitle()
				}
			}
		}
	}
}

// activateRepoState makes rs the active repository embedded in w.git.
func (w *Workbench) activateRepoState(rs *repoState) {
	g := &w.git
	g.init()
	if rs == nil {
		g.repoState = newPlaceholderRepoState(g.allocGen(), 0)
		g.invalidateRepoForCache()
		return
	}
	g.repoState = rs
	g.invalidateRepoForCache()
}

// clearActiveRepoViewState resets Git view state bound exclusively to the
// active repository (history, log, commit details, branch picker) without
// disturbing the merged changes list or per-tab base/blame state owned by open
// repositories.
func (w *Workbench) clearActiveRepoViewState() {
	g := &w.git
	g.opening = false
	g.activeRepo, g.hasActiveRepo = gitx.DiscoveredRepo{}, false
	g.opMsg, g.conflictDialog = "", nil
	g.mergeLoading = ""
	g.rows = nil
	g.historyGen++
	g.history, g.historyGraph, g.graphRows = nil, nil, nil
	g.historyMore, g.historyLoaded, g.historyLoading, g.historyMoreBusy, g.historyDirty = false, false, false, false, false
	g.historyErr, g.historyKey = "", ""
	if len(g.openRepoStates()) <= 1 || len(g.log.repoFilter) == 0 {
		if g.log.cancel != nil {
			g.log.cancel()
		}
		g.log = gitLogState{state: g.log.state}
	}
	g.historyScroll.X, g.historyScroll.Y = 0, 0
	g.historyList.Key = nil
	g.historyList.ScrollTo(0, ui.Start)
	g.historyLocateHead = false
	g.locateHash = ""
	g.detailGen++
	g.expandedHash, g.detailLoading, g.detailErr = "", false, ""
	g.details = nil
	g.commitInfo = gitCommitInfo{gen: g.commitInfo.gen + 1}
	g.graphSplitInit = false
	w.branches = branchPicker{}
}

// clearChangesViewState resets the shared changes list state (rows, selection,
// line counts, and scroll positions).
func (w *Workbench) clearChangesViewState() {
	g := &w.git
	g.conflictRows, g.changesRows = nil, nil
	g.changesSelection = gitChangeSelection{}
	g.changesFocused = false
	g.changesCounts = nil
	g.changesCountSeq++
	if g.changesCancel != nil {
		g.changesCancel()
		g.changesCancel = nil
	}
	g.conflictList.ScrollTo(0, ui.Start)
	g.changesList.ScrollTo(0, ui.Start)
	g.changesKeyMulti = false
}

// clearGitViewState resets all shared Git view state when closing the last or
// sole repository.
func (w *Workbench) clearGitViewState() {
	w.clearActiveRepoViewState()
	w.clearChangesViewState()
	w.git.rebuildTreeMarks()
}

func (w *Workbench) closeAllRepos() {
	g := &w.git
	w.cancelFollowRepoTimer()
	g.activeOpenGen++
	g.openingRepos = nil
	g.consentedRepos = nil
	for _, rs := range slices.Clone(g.openRepoStates()) {
		if rs != g.repoState {
			w.closeRepoState(rs)
		}
	}
	if w.form != nil && (w.form.id == "multi-push-dialog" || w.form.id == "multi-push-result-dialog" || w.form.id == "multi-update-dialog") {
		w.form = nil
	}
	g.multiPush = nil
	w.closeRepo()
}
