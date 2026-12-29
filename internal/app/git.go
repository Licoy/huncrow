package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// gitDownloadURL is Git's download page, which the Git view offers when
// Git is not installed.
const gitDownloadURL = "https://git-scm.com/downloads"

// progressInterval is how often the progress of a push, pull or fetch
// shows anew.
const progressInterval = 80 * time.Millisecond

// gitHistoryPageSize is how many commits each page of the Git graph loads.
const gitHistoryPageSize = 100

// gitGraphRowKind identifies the kind of flattened row in the Git graph list.
type gitGraphRowKind uint8

const (
	graphRowCommit gitGraphRowKind = iota
	graphRowDetailLoading
	graphRowDetailError
	graphRowDetailEmpty
	graphRowDetailFile
	graphRowLoadMore
)

// gitGraphRow is one row in the virtualized Git history graph list.
type gitGraphRow struct {
	kind      gitGraphRowKind
	commitIdx int
	hash      string
	file      gitx.CommitFile
}

// gitFailure is why the Git view shows no repository.
type gitFailure int

const (
	gitOK gitFailure = iota
	// gitMissing: Git is not installed, or not at the path the settings
	// give.
	gitMissing
	// gitTooOld: Git is older than 2.25.
	gitTooOld
	// gitNotRepo: the folder is no Git repository.
	gitNotRepo
	// gitBroken: Git failed to open the repository otherwise.
	gitBroken
)

// remoteKind is an exchange with the remote.
type remoteKind int

const (
	remotePush remoteKind = iota
	remotePull
	remoteFetch
	// remoteSync fetches, then pulls (fast-forward only).
	remoteSync
	remoteUpdate
	remoteSubmoduleUpdate
)

// remoteOp is an exchange with the remote under way: its last line of
// progress, and how to stop it.
type remoteOp struct {
	kind     remoteKind
	progress string
	cancel   context.CancelFunc
}

// markKind is how a file changed, as the tree and the Git view color it.
type markKind int

const (
	markNone markKind = iota
	// markAdded is a file added, or new and untracked.
	markAdded
	// markModified is a file modified or renamed, and a folder of
	// several kinds of changes.
	markModified
	markDeleted
	markConflict
)

// gitMark is how a file changed: its kind and its letter.
type gitMark struct {
	kind   markKind
	letter string
}

// gitRow is a row of the Git view's list: a group's title, or a file.
type gitRow struct {
	// group is the title of a group, "" for a file's row.
	group    string
	conflict bool
	file     gitx.FileStatus
}

// statusResult is the status read in the background: seq orders the
// reads, which apply only when newer than the last applied.
type statusResult struct {
	seq           uint64
	st            gitx.Status
	err           error
	last          gitx.Commit
	lastErr       error
	rebaseOnto    string
	rebaseRefsErr error
}

// gitState is the Git view's state: the active repository embedded as
// *repoState, the set of open repositories, and view-shared state. Its methods
// run on the main thread.
type gitState struct {
	*repoState
	repos           map[string]*repoState
	remoteWorkspace bool
	nextGen         uint64
	commitAINextReq uint64

	// File-to-repository lookup cache (main thread only), invalidated whenever
	// the open repository set, discovery results, or ignored list changes.
	repoForCache           map[string]*repoState
	repoForCacheRepos      int
	repoForCacheDisc       int
	repoForCacheActive     *repoState
	repoForCacheActiveRepo *gitx.Repo
	ignoredRepos           []string

	// Merged file-tree marks and ignored paths across all open repositories (main thread only).
	treeMarks     map[string]gitMark
	treeDirs      map[string]markKind
	treeIgnored   map[string]bool
	treeRepoRoots map[string]bool

	// Synchronized branch divergence state across participating repositories (main thread only).
	branchSync branchSyncSummary
	// Optional hook used by tests to observe submodule alignment updates.
	submoduleUpdateHook func(*repoState, gitx.SubmoduleUpdateOptions)
	// Submodule paths excluded from pointer alignment while participating in a batch.
	batchSubmoduleExcludes map[*repoState][]string

	// Concurrency limiter shared across all open repositories' auto-fetchers.
	autoFetchSem chan struct{}

	blame session.GitBlame
	// failure tells why there is no repository, failMsg in Git's words.
	failure gitFailure
	failMsg string
	opening bool

	// Multi-repository discovery and selection state. These fields persist
	// across closeRepo and are cleared when the workspace closes or trust is
	// revoked.
	discovery          gitx.Discovery
	discoverGen        uint64
	discovering        bool
	discoverCancel     context.CancelFunc
	discoverTimer      *time.Timer
	activeRepo         gitx.DiscoveredRepo
	hasActiveRepo      bool
	savedRepo          string
	repoPinned         bool
	reposHintDismissed bool
	openingRepos       map[string]uint64
	activeOpenGen      uint64
	consentedRepos     map[string]gitx.WorkspaceIdentity

	// Debounced active-editor repository following (main thread only).
	followGen       uint64
	followTimer     *time.Timer
	followDelay     time.Duration
	followAfterFunc func(time.Duration, func()) *time.Timer
	followObserved  bool
	followTabID     int
	followGroup     int
	followPath      string

	rows           []gitRow
	conflictDialog *gitConflictDialog
	multiPush      *gitMultiPushForm
	mergeRead      uint64
	mergeLoading   string

	// msg is the commit message; focusMsg asks for its box's focus.
	msg           string
	opMsg         string
	msgInput      ui.Handle
	focusMsg      bool
	commitOptions session.GitCommit
	commitEditor  commitEditorState

	// Section viewports and resizable split state.
	changesTree        bool
	changesFlat        bool
	changesKeyMulti    bool
	changesCollapsed   map[string]bool
	changesRows        []gitChangeRow
	conflictRows       []gitChangeRow
	changesSelection   gitChangeSelection
	changesFocused     bool
	changesCounts      map[string]gitLineCount
	changesCountSeq    uint64
	changesCancel      context.CancelFunc
	conflictList       ui.ListState
	changesList        ui.ListState
	conflictCollapsed  bool
	trackedCollapsed   bool
	untrackedCollapsed bool
	commitHeight       float32
	commitField        ui.Handle
	commitScroll       ui.ScrollState

	// Commit history graph state.
	historyScope      gitx.LogScope
	historyShownScope gitx.LogScope
	history           []gitx.LogCommit
	historyGraph      []gitx.GraphRow
	historyMore       bool
	historyLoaded     bool
	historyLoading    bool
	historyMoreBusy   bool
	historyDirty      bool
	historyErr        string
	historyKey        string
	log               gitLogState
	historyGen        uint64
	historyList       ui.ListState
	historyScroll     ui.ScrollState
	historyLocateHead bool
	locateHash        string
	skipUpdateDialog  bool

	// Expanded commit inspection state.
	expandedHash  string
	detailLoading bool
	detailErr     string
	detailGen     uint64
	details       map[string]gitx.CommitDetail
	commitInfo    gitCommitInfo
	graphRows     []gitGraphRow
	graphShown    []gitGraphRow // the rows that the graph's selection counts in

	// Graph section collapse and split state.
	graphCollapsed bool
	graphRatio     float32
	graphPx        float32
	graphArea      ui.Handle
	graphSplitInit bool
}

func equalRelWithStyle(style fsutil.PathStyle, a, b string) bool {
	if !style.CaseSensitive() {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func equalRel(a, b string) bool {
	return equalRelWithStyle(fsutil.LocalStyle(), a, b)
}

func cutRelPrefixWithStyle(style fsutil.PathStyle, rel, dir string) (string, bool) {
	if dir == "" || dir == "." {
		return rel, true
	}
	if equalRelWithStyle(style, rel, dir) {
		return ".", true
	}
	prefix := dir + "/"
	if len(rel) > len(prefix) && equalRelWithStyle(style, rel[:len(prefix)], prefix) {
		return rel[len(prefix):], true
	}
	return "", false
}

func cutRelPrefix(rel, dir string) (string, bool) {
	return cutRelPrefixWithStyle(fsutil.LocalStyle(), rel, dir)
}

func relWithinWithStyle(style fsutil.PathStyle, base, target string) (string, bool) {
	if base == "" || target == "" {
		return "", false
	}
	base = style.Clean(base)
	target = style.Clean(target)
	if style.Equal(base, target) {
		return ".", true
	}
	if rel, err := style.Rel(base, target); err == nil && style.IsLocal(rel) {
		return style.ToSlash(rel), true
	}
	if !style.CaseSensitive() {
		sep := string(style.Separator())
		prefix := base
		if !strings.HasSuffix(prefix, sep) {
			prefix += sep
		}
		if len(target) > len(prefix) && strings.EqualFold(target[:len(prefix)], prefix) {
			return style.ToSlash(target[len(prefix):]), true
		}
	}
	return "", false
}

// relWithin reports whether target is base or lexically inside base (ignoring
// case on macOS and Windows), returning the slash-separated relative path.
func relWithin(base, target string) (string, bool) {
	return relWithinWithStyle(fsutil.LocalStyle(), base, target)
}

// failureOf is the failure of err, as Detect or Open give it.
func failureOf(err error) gitFailure {
	switch {
	case errors.Is(err, gitx.ErrGitMissing):
		return gitMissing
	case errors.Is(err, gitx.ErrGitTooOld):
		return gitTooOld
	case errors.Is(err, gitx.ErrNotRepo):
		return gitNotRepo
	}
	return gitBroken
}

// gitMessage formats proxy errors for display and strips gitx wrappers and
// exit status from Git's own messages.
func gitMessage(err error) string {
	var proxyErr *netproxy.Error
	if errors.As(err, &proxyErr) {
		switch proxyErr.Kind {
		case netproxy.KindConfig:
			return locales.ProxyErrConfig()
		case netproxy.KindCredentialMissing:
			return locales.ProxyErrCredentialMissing()
		case netproxy.KindCredentialUnavailable:
			return locales.ProxyErrCredentialUnavailable()
		default:
			return locales.ProxyErrPrepare()
		}
	}
	s := strings.TrimPrefix(err.Error(), "gitx: ")
	if i := strings.Index(s, ": gitx: "); i > 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, ": exit status"); i > 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// shortMessage is a toast's line of err in Git's words, without its
// hints.
func shortMessage(err error) string {
	var lines []string
	for line := range strings.SplitSeq(gitMessage(err), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "hint:") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, " ")
}

// openDiscoveredRepo activates target if it is already open, or opens it in
// the background as the active repository without closing other open
// repositories, revalidating workspace trust before opening target.Identity.
func (w *Workbench) openDiscoveredRepo(target gitx.DiscoveredRepo, userSwitch bool) {
	g := &w.git
	g.init()
	if rs := g.openRepoForTarget(target); rs != nil {
		g.failure, g.failMsg = gitOK, ""
		g.opening = false
		g.activeOpenGen++
		if rs == g.repoState {
			rs.target = target
			g.activeRepo, g.hasActiveRepo = target, true
			return
		}
		if w.form != nil && w.form.repoBound && !w.form.repoSelectable && w.form.repo != rs {
			w.form = nil
		}
		g.commitEditor.closeRepo()
		w.clearActiveRepoViewState()
		rs.target = target
		w.activateRepoState(rs)
		g.activeRepo, g.hasActiveRepo = target, true
		if userSwitch {
			w.logf(outputGit, false, locales.OutputGitRepoSwitched(repoDisplayName(target)))
		}
		w.activateExistingRepo(rs)
		return
	}
	if len(g.repos) > 0 {
		if w.form != nil && w.form.repoBound {
			w.form = nil
		}
		g.commitEditor.closeRepo()
		g.repoState = newPlaceholderRepoState(g.allocGen(), 0)
		g.invalidateRepoForCache()
		w.clearActiveRepoViewState()
	} else {
		w.closeRepo()
	}
	g.failure, g.failMsg = gitOK, ""
	if w.ws == nil || w.trust.ctx == nil || !w.gitReady {
		return
	}
	if err := w.gitEnv.err; err != nil {
		g.failure, g.failMsg = failureOf(err), gitMessage(err)
		if g.failure == gitTooOld {
			g.failMsg = w.gitEnv.bin.Version
		}
		return
	}
	g.activeRepo, g.hasActiveRepo = target, true
	g.opening = true
	g.activeOpenGen++
	openGen := g.activeOpenGen
	if key := repoStateKeyWithStyle(g.pathStyle(), target.Root); key != "" && g.openingRepos != nil {
		delete(g.openingRepos, key)
	}
	w.startOpenRepo(target, true, openGen, userSwitch)
}

// openBackgroundRepo opens target in the background as a non-active repoState
// when it is initialized and permitted without extra consent (or already
// consented in this session).
func (w *Workbench) openBackgroundRepo(target gitx.DiscoveredRepo) {
	g := &w.git
	g.init()
	if w.ws == nil || w.trust.ctx == nil || !w.gitReady || w.gitEnv.err != nil {
		return
	}
	if !target.Initialized || (target.NeedsConsent && !g.isRepoConsented(target)) {
		return
	}
	key := repoStateKeyWithStyle(g.pathStyle(), target.Root)
	if key == "" || g.openRepoForTarget(target) != nil || g.openingRepos[key] != 0 {
		return
	}
	if g.openingRepos == nil {
		g.openingRepos = map[string]uint64{}
	}
	openGen := g.allocGen()
	g.openingRepos[key] = openGen
	w.startOpenRepo(target, false, openGen, false)
}

func (w *Workbench) startOpenRepo(target gitx.DiscoveredRepo, makeActive bool, openGen uint64, userSwitch bool) {
	bin, root := w.gitEnv.bin, w.ws.Root()
	// In a multi-root workspace the repository belongs to the folder that
	// discovered it, and its Rel is qualified with that folder's label.
	folder, targetRel := "", target.Rel
	if f, rel, ok := gitRepoFolderFor(w.gitRepoFolders(), target.Rel); ok {
		root, folder, targetRel = f.root, f.label, rel
	}
	ctx, check, id := w.trust.ctx, w.trustGuard(), target.Identity
	trasher, quarantine, stateDir := w.opts.Trasher, w.opts.Quarantine, w.stateDir()
	key := repoStateKeyWithStyle(w.git.pathStyle(), target.Root)
	go func() {
		var repo *gitx.Repo
		err := check()
		if err == nil {
			repo, err = bin.OpenTrusted(ctx, id)
		}
		real, sub, repoRel := "", ".", targetRel
		if err == nil {
			if !repo.IsRemote() {
				if trasher != nil {
					repo.SetTrasher(trasher)
				}
				if quarantine != nil {
					repo.SetQuarantine(quarantine)
				}
				if stateDir != "" {
					repo.SetBackupDir(filepath.Join(stateDir, "discard"))
				}
			}
			real = repo.Root()
			if target.Kind == gitx.RepoEnclosing {
				repoRel = "."
				if rel, relErr := repo.Rel(root); relErr == nil {
					sub = rel
				}
			} else {
				sub = "."
			}
		}
		w.update(func() {
			g := &w.git
			if makeActive {
				if g.activeOpenGen != openGen || w.ws == nil || w.trust.ctx == nil || !w.gitReady {
					return
				}
				g.opening = false
				if err != nil {
					g.failure, g.failMsg = failureOf(err), gitMessage(err)
					if g.failure == gitNotRepo {
						g.activeRepo, g.hasActiveRepo = gitx.DiscoveredRepo{}, false
					} else {
						w.logf(outputGit, true, locales.OutputGitCommandFailed("open", g.failMsg))
					}
					return
				}
				if userSwitch {
					w.logf(outputGit, false, locales.OutputGitRepoSwitched(repoDisplayName(target)))
				} else {
					w.logf(outputGit, false, locales.OutputGitRepoOpened(real))
				}
				rs := w.openFolderRepoState(target, repo, folder, root, real, sub, repoRel)
				w.activateRepoState(rs)
				g.rebuildMergedChangesView()
				w.setRepo(rs)
				return
			}
			if g.openingRepos[key] != openGen || w.ws == nil || w.trust.ctx == nil || !w.gitReady {
				return
			}
			delete(g.openingRepos, key)
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					w.logf(outputGit, true, locales.OutputGitCommandFailed("open", gitMessage(err)))
				}
				return
			}
			if g.openRepoForTarget(target) != nil {
				return
			}
			w.logf(outputGit, false, locales.OutputGitRepoOpened(real))
			rs := w.openFolderRepoState(target, repo, folder, root, real, sub, repoRel)
			g.rebuildMergedChangesView()
			w.syncGitAutoFetch()
			w.loadEditorGitHostingFor(rs)
			if rs.sched != nil {
				rs.sched.Focused()
			}
		})
	}()
}

// activateExistingRepo attaches active-repository pipelines and refreshes
// active-only views when switching to an already-open repoState.
func (w *Workbench) activateExistingRepo(rs *repoState) {
	w.syncGitAutoFetch()
	w.loadEditorGitHostingFor(rs)
	w.loadSubmodulesFor(rs)
	if rs.loaded {
		w.git.rebuildActiveRows()
		w.fillAmendMessage()
		if !rs.headRead {
			rs.headRead, rs.head = true, rs.status.Head
			w.reloadBasesForRepo(rs)
		}
		w.git.historyKey = historyStatusKey(rs.status)
		w.invalidateGitHistory()
	} else if rs.sched == nil {
		w.invalidateGitHistory()
	}
	if rs.sched != nil {
		rs.refreshPending.Store(false)
		rs.sched.Focused()
	}
	w.invalidateGitLog()
	if w.branches.open {
		w.loadBranches()
	}
}

// setRepo starts the background pipelines for rs, which is now the active
// repository.
func (w *Workbench) setRepo(rs *repoState) {
	w.syncGitAutoFetch()
	w.loadEditorGitHostingFor(rs)
	w.loadSubmodulesFor(rs)
	if rs.sched != nil {
		rs.sched.Focused()
	} else {
		w.invalidateGitHistory()
	}
	if w.branches.open {
		w.loadBranches()
	}
}

// closeRepo forgets the repository open, stopping what runs on it and clearing
// view state bound to the active repository.
func (w *Workbench) closeRepo() {
	g := &w.git
	g.init()
	defer w.continueClose()
	old := g.repoState
	w.closeRepoState(old)
	g.repoState = newPlaceholderRepoState(old.gen, old.submodulesGen)
	g.invalidateRepoForCache()
	w.clearGitViewState()
}

// watchGitDir refreshes the status as the Git directory changes: HEAD,
// the index and the other files at the top of the worktree's own (GitDir),
// the refs, packed-refs, and info/exclude of the shared one (CommonDir), which
// differ in a linked worktree.
func (w *Workbench) watchGitDir(rs *repoState) {
	if rs == nil || rs.repo == nil || rs.sched == nil || rs.repo.GitDir() == "" {
		return
	}
	if rs.repo.IsRemote() {
		w.watchRemoteGitDir(rs)
		return
	}
	watch := w.opts.Watcher
	if watch == nil {
		return
	}
	ctx, repo, s := rs.ctx, rs.repo, rs.sched
	type dirWatch struct {
		dir       string
		recursive bool
		history   bool
	}
	dirs := []dirWatch{{repo.GitDir(), false, true}}
	if common := repo.CommonDir(); common != "" {
		dirs = append(dirs,
			dirWatch{filepath.Join(common, "refs"), true, true},
			dirWatch{filepath.Join(common, "info"), false, false},
		)
		if common != repo.GitDir() {
			dirs = append(dirs, dirWatch{common, false, true})
		}
	}
	for _, o := range dirs {
		go func() {
			wt, err := watch(ctx, o.dir, workspace.WatchOptions{Recursive: o.recursive})
			if err != nil {
				return
			}
			defer wt.Close()
			for {
				events, err := wt.Next(ctx)
				if err != nil {
					return
				}
				if slices.ContainsFunc(events, func(e workspace.WatchEvent) bool {
					return !strings.HasSuffix(e.Path, ".lock")
				}) {
					if o.history && slices.ContainsFunc(events, func(e workspace.WatchEvent) bool {
						if strings.HasSuffix(e.Path, ".lock") {
							return false
						}
						return filepath.Base(e.Path) != "index"
					}) {
						rs.historyDirty.Store(true)
					}
					s.GitDirChanged()
				}
			}
		}()
	}
}

func (w *Workbench) watchRemoteGitDir(rs *repoState) {
	ctx, repo, s := rs.ctx, rs.repo, rs.sched
	backend := w.gitEnv.bin.Remote()
	if backend == nil && w.remote.session != nil {
		backend = w.remote.session.GitBackend(w.remoteWorkspaceHandleID())
	}
	if backend == nil {
		return
	}
	type remoteDirWatcher interface {
		WatchDir(ctx context.Context, gitDir string, onChange func(paths []string)) error
	}
	posix := fsutil.POSIXStyle()
	dirs := []string{repo.GitDir()}
	if common := repo.CommonDir(); common != "" && !posix.Equal(common, repo.GitDir()) {
		dirs = append(dirs, common)
	}
	if rw, ok := backend.(remoteDirWatcher); ok {
		for _, dir := range dirs {
			dir := dir
			go func() {
				_ = rw.WatchDir(ctx, dir, func(paths []string) {
					if len(paths) == 0 || slices.ContainsFunc(paths, func(p string) bool {
						return !strings.HasSuffix(p, ".lock") && posix.Base(p) != "index"
					}) {
						rs.historyDirty.Store(true)
					}
					s.GitDirChanged()
				})
			}()
		}
		return
	}
	if rw, ok := backend.(gitx.RemoteWatcher); ok {
		for _, dir := range dirs {
			dir := dir
			go func() {
				_ = rw.WatchGitDir(ctx, dir, func() {
					rs.historyDirty.Store(true)
					s.GitDirChanged()
				})
			}()
		}
	}
}

// shouldRefreshRepoImmediately reports whether rs is refreshed right away on
// working-tree changes: true for the active repository and any repository that
// owns a currently open tab's file.
func (w *Workbench) shouldRefreshRepoImmediately(rs *repoState) bool {
	if rs == nil {
		return false
	}
	if w.git.isActiveRepoState(rs) {
		return true
	}
	discovered := w.git.discovery.Repos
	for _, t := range w.tabs {
		switch {
		case t.diff != nil:
			if t.diff.repo == rs {
				return true
			}
			if t.diff.repo == nil && t.diff.file != "" {
				if _, ok := rs.relPath(discovered, t.diff.file); ok {
					return true
				}
			}
		case t.merge != nil:
			if t.merge.repo == rs {
				return true
			}
			if t.merge.file != "" {
				if _, ok := rs.relPath(discovered, t.merge.file); ok {
					return true
				}
			}
		case t.path != "":
			if _, ok := rs.relPath(discovered, t.path); ok {
				return true
			}
		}
	}
	return false
}

// gitWorkspaceChanged refreshes repository discovery when .git or .gitmodules
// entries change, and refreshes status for affected open repositories using
// tiered refresh: the active repository and repositories with open tabs
// schedule immediately, while other repositories record a pending flag until
// window focus, a .git change, or manual refresh.
func (w *Workbench) gitWorkspaceChanged(changes []workspace.Change) {
	if w.ws != nil {
		style := w.pathStyle()
		for _, root := range w.ws.Roots() {
			if changesAffectDiscoveryWithStyle(style, root, changes) {
				w.scheduleDiscoverRepos()
				break
			}
		}
	}
	discovered := w.git.discovery.Repos
	for _, rs := range w.git.openRepoStates() {
		if rs.changesAffectGitmodules(discovered, changes) {
			rs.submodulesDirty = true
		}
		if !rs.changesAffectRepo(discovered, changes) {
			continue
		}
		if w.shouldRefreshRepoImmediately(rs) {
			rs.refreshPending.Store(false)
			if rs.sched != nil {
				rs.sched.WorkspaceChanged()
			}
		} else {
			rs.refreshPending.Store(true)
		}
	}
}

func changesAffectDiscovery(wsRoot string, changes []workspace.Change) bool {
	return changesAffectDiscoveryWithStyle(fsutil.LocalStyle(), wsRoot, changes)
}

func changesAffectDiscoveryWithStyle(style fsutil.PathStyle, wsRoot string, changes []workspace.Change) bool {
	if wsRoot == "" {
		return false
	}
	for _, ch := range changes {
		if ch.Op == workspace.Degraded {
			continue
		}
		for _, p := range []string{ch.Path, ch.OldPath} {
			if p == "" {
				continue
			}
			if rel, ok := relWithinWithStyle(style, wsRoot, p); ok && gitx.DiscoveryAffected(rel) {
				return true
			}
		}
	}
	return false
}

// gitFocused refreshes the status as the window gets the focus.
func (w *Workbench) gitFocused() {
	for _, rs := range w.git.openRepoStates() {
		if rs.loaded {
			w.loadGitWorktreesFor(rs)
		}
		if rs.sched != nil {
			rs.refreshPending.Store(false)
			rs.sched.Focused()
		}
	}
}

// refreshGit reads the status and commit history again now.
func (w *Workbench) refreshGit() {
	w.scheduleDiscoverRepos()
	for _, rs := range w.git.openRepoStates() {
		rs.refreshPending.Store(false)
		if rs.sched != nil {
			rs.historyDirty.Store(true)
			rs.sched.GitDirChanged()
		}
		w.loadSubmodulesFor(rs)
	}
	if rs := w.git.repoState; rs == nil || rs.sched == nil {
		w.invalidateGitHistory()
	}
	w.invalidateGitLog()
}

// historyStatusKey identifies branch/head/upstream changes that invalidate
// the displayed commit graph.
func historyStatusKey(st gitx.Status) string {
	return st.Head + "\x00" + st.Branch + "\x00" + strconv.Itoa(st.Ahead) + "\x00" + strconv.Itoa(st.Behind)
}

// applyStatus shows a status read, unless a newer one shows already.
func (w *Workbench) applyStatus(rs *repoState, res statusResult) {
	if rs == nil || rs.closed {
		return
	}
	g := &w.git
	if res.seq < rs.applied {
		return
	}
	rs.applied = res.seq
	active := rs == g.repoState
	if res.err != nil {
		switch {
		case errors.Is(res.err, context.Canceled):
		case errors.Is(res.err, gitx.ErrNotRepo):
			if active {
				w.closeRepo()
				g.failure = gitNotRepo
				if w.ws != nil && w.trust.ctx != nil && w.gitReady {
					w.discoverRepos()
				}
			} else {
				w.closeRepoState(rs)
				g.rebuildMergedChangesView()
				w.reconcileCommitAIScope()
				w.loadGitLineCounts()
			}
		default:
			rs.readErr = gitMessage(res.err)
			w.logf(outputGit, true, locales.OutputGitCommandFailed("status", rs.readErr))
		}
		return
	}
	rs.readErr = ""
	if active {
		g.updateOperationDraft(res.st)
	}
	if rs.status.Operation != res.st.Operation || rs.status.Head != res.st.Head {
		rs.conflictUnavailable = nil
	}
	changedFiles := !slices.Equal(rs.status.Files, res.st.Files)
	rs.status, rs.loaded, rs.rebaseOnto = res.st, true, res.rebaseOnto
	if res.rebaseRefsErr != nil && !errors.Is(res.rebaseRefsErr, context.Canceled) {
		w.logf(outputGit, true, locales.OutputGitCommandFailed("for-each-ref", gitMessage(res.rebaseRefsErr)))
	}
	rs.last, rs.hasLast = res.last, res.lastErr == nil
	rs.indexStatusData()
	g.rebuildTreeMarks()
	w.recomputeBranchSync()
	for rel := range rs.conflictUnavailable {
		if !rs.byRel[rel].Conflict {
			delete(rs.conflictUnavailable, rel)
		}
	}
	w.loadGitStashFor(rs)
	if rs.submodulesLoaded && !rs.submodulesHasAppliedHead && res.st.Head != "" {
		rs.submodulesAppliedHead = res.st.Head
		rs.submodulesHasAppliedHead = true
	}
	gitModSig := gitmodulesStatusSig(res.st.Files)
	subSig := submoduleStatusSig(res.st.Files)
	needSubmodules := rs.submodulesDirty
	if rs.submodulesHasHead {
		needSubmodules = needSubmodules || rs.submodulesHead != res.st.Head ||
			rs.submodulesGitMod != gitModSig || rs.submodulesEntrySig != subSig
	}
	rs.submodulesHasHead = true
	rs.submodulesHead = res.st.Head
	rs.submodulesGitMod = gitModSig
	rs.submodulesEntrySig = subSig
	if needSubmodules {
		rs.submodulesDirty = false
		w.loadSubmodulesFor(rs)
	}
	dirty := rs.historyDirty.Swap(false)
	if dirty || rs.worktreesGen == 0 || rs.head != res.st.Head {
		w.loadGitWorktreesFor(rs)
	}
	if dirty {
		w.invalidateEditorGitHostingFor(rs)
	}
	if !rs.headRead || rs.head != res.st.Head {
		rs.headRead, rs.head = true, res.st.Head
		w.reloadBasesForRepo(rs)
	}
	if !active {
		g.rebuildMergedChangesView()
		w.reconcileCommitAIScope()
		if d := g.conflictDialog; d != nil && w.conflictDialogRepo(d) == rs {
			w.refreshConflictDialog(d)
		}
		w.loadGitLineCounts()
		w.refreshDiffsFor(rs)
		if dirty && w.gitLogIncludesRepo(rs) {
			w.invalidateGitLog()
		}
		if changedFiles {
			if tab := w.tabFor(gitComparisonPath); tab != nil && tab.diff != nil && tab.diff.comparison != nil && tab.diff.comparison.rightRef == "" {
				w.refreshGitComparisonFor(rs)
			}
		}
		return
	}
	w.fillAmendMessage()
	g.rebuildStatusView()
	w.reconcileCommitAIScope()
	if d := g.conflictDialog; d != nil && w.conflictDialogRepo(d) == rs {
		w.refreshConflictDialog(d)
	}
	w.loadGitLineCounts()
	w.gitRebaseStashReminder()
	key := historyStatusKey(res.st)
	if g.historyKey != key || dirty {
		g.historyKey = key
		w.invalidateGitHistory()
		if w.gitLogIncludesRepo(rs) {
			w.invalidateGitLog()
		}
	} else if !g.historyLoaded && !g.historyLoading && !g.historyDirty && w.gitHistoryVisible() {
		w.loadGitHistory(true)
	}
	w.refreshDiffs()
	if changedFiles {
		if tab := w.tabFor(gitComparisonPath); tab != nil && tab.diff != nil && tab.diff.comparison != nil && tab.diff.comparison.rightRef == "" {
			w.refreshGitComparisonFor(rs)
		}
	}
}

// gitHistoryVisible reports whether the sidebar commit graph pane is currently
// displayed to the user.
func (w *Workbench) gitHistoryVisible() bool {
	g := &w.git
	if !w.leftOpen || w.view != viewGit || g.graphCollapsed {
		return false
	}
	return !(len(g.stash.items) > 0 && g.stash.tab == gitStashTab)
}

// invalidateGitHistory marks the sidebar commit graph stale, reloading it
// immediately only when the graph is visible or a commit lookup is active.
func (w *Workbench) invalidateGitHistory() {
	g := &w.git
	g.historyDirty = true
	if w.gitHistoryVisible() || g.locateHash != "" || g.historyLocateHead {
		w.loadGitHistory(true)
		return
	}
	w.refreshGitComparison()
}

// loadGitHistory reads a page of commits in the background. When reset is
// true, it reloads from the top; otherwise it appends the next page.
func (w *Workbench) loadGitHistory(reset bool) {
	g := &w.git
	rs := g.repoState
	repo, gen, ctx := rs.repo, rs.gen, rs.ctx
	if repo == nil || ctx == nil {
		return
	}
	if !reset && (g.historyLoading || g.historyMoreBusy || !g.historyMore) {
		return
	}
	g.historyGen++
	hGen := g.historyGen
	scope := g.historyScope
	skip, limit := 0, gitHistoryPageSize
	sameScope := g.historyLoaded && scope == g.historyShownScope
	if reset {
		if sameScope {
			limit = max(limit, len(g.history))
		}
		g.historyDirty = false
		g.historyLoading = true
		g.historyMoreBusy = false
		g.historyErr = ""
		w.refreshGitComparison()
	} else {
		g.historyMoreBusy = true
		skip = len(g.history)
	}
	go func() {
		res, err := repo.Log(ctx, gitx.LogOptions{
			Scope: scope,
			Skip:  skip,
			Limit: limit,
		})
		w.updateCurrentRepo(rs, gen, func() {
			g := &w.git
			if hGen != g.historyGen {
				return
			}
			g.historyLoading = false
			g.historyMoreBusy = false
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				g.historyErr = shortMessage(err)
				g.historyLocateHead = false
				if g.locateHash != "" {
					g.locateHash = ""
					w.toast(locales.GitComparisonCommitMissing())
				}
				w.logf(outputGit, true, locales.OutputGitCommandFailed("log", gitMessage(err)))
				return
			}
			g.historyErr = ""
			g.historyLoaded = true
			g.historyShownScope = scope
			if reset {
				g.history = res.Commits
			} else {
				seen := make(map[string]struct{}, len(g.history))
				for _, c := range g.history {
					seen[c.Hash] = struct{}{}
				}
				for _, c := range res.Commits {
					if _, dup := seen[c.Hash]; !dup {
						g.history = append(g.history, c)
						seen[c.Hash] = struct{}{}
					}
				}
			}
			g.historyMore = res.HasMore
			g.historyGraph = gitx.BuildGraph(g.history)
			if g.expandedHash != "" && !slices.ContainsFunc(g.history, func(c gitx.LogCommit) bool {
				return c.Hash == g.expandedHash
			}) {
				g.expandedHash = ""
				g.detailLoading = false
				g.detailErr = ""
			}
			previousRows := g.graphRows
			w.rebuildGraphRows()
			if reset {
				if sameScope {
					g.restoreGraphView(previousRows)
				} else {
					g.historyList.ScrollTo(0, ui.Start)
				}
			}
			if g.historyLocateHead {
				w.locateHeadCommit()
			}
			w.continueGitCommitLocation()
		})
	}()
}

// toggleHistoryScope switches between showing all branches and only HEAD.
func (w *Workbench) toggleHistoryScope() {
	g := &w.git
	if g.historyScope == gitx.LogAll {
		g.historyScope = gitx.LogHead
	} else {
		g.historyScope = gitx.LogAll
	}
	g.historyScroll.Y = 0
	g.historyLocateHead = false
	g.historyList.ScrollTo(0, ui.Start)
	w.loadGitHistory(true)
}

// locateHeadCommit scrolls the history graph to the current HEAD commit.
func (w *Workbench) locateHeadCommit() {
	g := &w.git
	g.historyLocateHead = g.historyLoading
	for i, r := range g.graphRows {
		if r.kind == graphRowCommit && r.commitIdx < len(g.history) && g.history[r.commitIdx].IsHead {
			g.historyList.ScrollTo(i, ui.Start)
			return
		}
	}
	if len(g.graphRows) > 0 {
		g.historyList.ScrollTo(0, ui.Start)
	}
}

// toggleCommitExpand expands or collapses the commit's inline detail drawer,
// fetching changed files in the background on first expansion.
func (w *Workbench) toggleCommitExpand(hash string) {
	g := &w.git
	if hash == "" {
		return
	}
	if g.expandedHash == hash {
		g.expandedHash = ""
		g.detailLoading = false
		g.detailErr = ""
		w.rebuildGraphRows()
		return
	}
	g.expandedHash = hash
	g.detailErr = ""
	if g.details != nil {
		if _, ok := g.details[hash]; ok {
			g.detailLoading = false
			w.rebuildGraphRows()
			return
		}
	}
	if g.repoState.repo == nil || g.repoState.ctx == nil {
		w.rebuildGraphRows()
		return
	}
	g.detailLoading = true
	g.detailGen++
	dGen := g.detailGen
	w.rebuildGraphRows()
	w.readCommitDetail(hash, func(err error) {
		g := &w.git
		if dGen != g.detailGen || g.expandedHash != hash {
			return
		}
		g.detailLoading = false
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			g.detailErr = shortMessage(err)
			w.rebuildGraphRows()
			return
		}
		g.detailErr = ""
		w.rebuildGraphRows()
	})
}

// readCommitDetail reads the commit's detail into details in the background,
// then calls done while the repository is still the current one.
func (w *Workbench) readCommitDetail(hash string, done func(error)) {
	rs := w.git.repoState
	repo, gen, ctx := rs.repo, rs.gen, rs.ctx
	if repo == nil || ctx == nil {
		return
	}
	go func() {
		detail, err := repo.CommitDetails(ctx, hash)
		w.updateCurrentRepo(rs, gen, func() {
			g := &w.git
			if err == nil {
				if g.details == nil {
					g.details = make(map[string]gitx.CommitDetail)
				}
				g.details[hash] = detail
			}
			done(err)
		})
	}()
}

// rebuildGraphRows builds the flattened row slice for the Git history list,
// interleaving the changed files right beneath the expanded commit row.
func (w *Workbench) rebuildGraphRows() {
	g := &w.git
	rows := make([]gitGraphRow, 0, len(g.history)+1)
	for i, c := range g.history {
		rows = append(rows, gitGraphRow{
			kind:      graphRowCommit,
			commitIdx: i,
			hash:      c.Hash,
		})
		if g.expandedHash == c.Hash {
			switch {
			case g.detailLoading:
				rows = append(rows, gitGraphRow{kind: graphRowDetailLoading, commitIdx: i, hash: c.Hash})
			case g.detailErr != "":
				rows = append(rows, gitGraphRow{kind: graphRowDetailError, commitIdx: i, hash: c.Hash})
			case g.details != nil:
				if d, ok := g.details[c.Hash]; ok {
					if len(d.Files) == 0 {
						rows = append(rows, gitGraphRow{kind: graphRowDetailEmpty, commitIdx: i, hash: c.Hash})
					}
					for _, f := range d.Files {
						rows = append(rows, gitGraphRow{
							kind:      graphRowDetailFile,
							commitIdx: i,
							hash:      c.Hash,
							file:      f,
						})
					}
				}
			}
		}
	}
	if g.historyMore {
		rows = append(rows, gitGraphRow{kind: graphRowLoadMore})
	}
	g.graphRows = rows
}

// markOf is how f changed, by its letter: M, A, D, R, U (untracked) or !
// (conflicting).
func markOf(f gitx.FileStatus) gitMark {
	switch {
	case f.Conflict:
		return gitMark{markConflict, "!"}
	case f.Index == '?':
		return gitMark{markAdded, "U"}
	}
	code := f.Worktree
	if code == '.' || f.Index == 'A' || f.Index == 'R' || f.Index == 'C' {
		code = f.Index
	}
	switch code {
	case 'A':
		return gitMark{markAdded, "A"}
	case 'D':
		return gitMark{markDeleted, "D"}
	case 'R', 'C':
		return gitMark{markModified, "R"}
	}
	return gitMark{markModified, "M"}
}

// checkOf is the check box of f: checked once staged, mixed while some of
// its changes are, unchecked for an untracked or conflicting file.
func checkOf(f gitx.FileStatus) ui.CheckState {
	if f.Conflict || f.Index == '?' {
		return ui.CheckOff
	}
	staged, unstaged := f.Index != '.', f.Worktree != '.'
	switch {
	case staged && unstaged:
		return ui.CheckMixed
	case staged:
		return ui.CheckOn
	}
	return ui.CheckOff
}

// indexStatus makes what the views show of the status: the marks of the
// files and folders, and the rows of the Git view.
func (w *Workbench) indexStatus() {
	w.git.repoState.indexStatusData()
	w.git.rebuildTreeMarks()
	w.git.rebuildStatusView()
}

// gitWrite runs op on the active repository in the background, then reads the
// status again and applies it, done having seen op's error first.
func (w *Workbench) gitWrite(op gitMutation, done func(error)) {
	w.gitWriteFor(w.git.repoState, op, done)
}

func (w *Workbench) gitWriteFor(rs *repoState, op gitMutation, done func(error)) {
	w.gitWriteStatusFor(rs, op, func(err error, status statusResult) {
		if done != nil {
			done(err)
		}
		w.applyStatus(rs, status)
	})
}

func (w *Workbench) gitWriteStatus(op gitMutation, done func(error, statusResult)) {
	w.gitWriteStatusFor(w.git.repoState, op, done)
}

func (w *Workbench) gitWriteStatusFor(rs *repoState, op gitMutation, done func(error, statusResult)) {
	if rs == nil || rs.repo == nil {
		return
	}
	w.bumpCommitAIScope()
	repo, gen, ctx := rs.repo, rs.gen, rs.ctx
	resume := rs.autoFetch.pauseWrite()
	go func() {
		defer resume()
		err := op(ctx, repo)
		res := rs.read(ctx, repo)
		w.updateRepo(rs, gen, func() {
			if err == nil {
				w.bumpCommitAIScope()
			}
			done(err, res)
		})
	}()
}

// gitFailed tells of a Git command's failure: op, "push", "pull" or
// "fetch", names a command that may need credentials, which the user can
// run in a terminal.
func (w *Workbench) gitFailed(err error, op string) {
	if err != nil && !errors.Is(err, context.Canceled) {
		cmd := op
		if cmd == "" {
			cmd = "command"
		}
		w.logf(outputGit, true, locales.OutputGitCommandFailed(cmd, gitMessage(err)))
	}
	switch {
	case err == nil, errors.Is(err, context.Canceled):
	case errors.Is(err, gitx.ErrLocked):
		w.toast(locales.GitLocked())
	case errors.Is(err, gitx.ErrAuthRequired) && (op == "push" || op == "pull" || op == "fetch"):
		w.authNeeded(op)
	case errors.Is(err, gitx.ErrPushed):
		w.toast(locales.GitUndoPushed())
	default:
		w.toast(locales.GitFailed(shortMessage(err)))
	}
}

// authNeeded offers to run a remote command needing credentials in an
// integrated terminal: writes the command without pressing Enter so the
// user can inspect and confirm it.
func (w *Workbench) authNeeded(op string) {
	rs := w.git.repoState
	repo := rs.repo
	if repo == nil {
		return
	}
	gen, dir, goos := rs.gen, repo.Root(), w.goos
	go func() {
		line := shellLine(repo.CommandLine(op, gitx.RemoteOptions{}), goos)
		w.updateCurrentRepo(rs, gen, func() {
			if line == "" {
				w.toast(locales.GitAuthRequired())
				return
			}
			w.toastAction(locales.GitAuthRequired(), locales.GitRunInTerminal(), func() {
				w.runInTerminal(dir, line)
			})
		})
	}()
}

// shellLine is argv as a line of a shell of goos, quoted where needed.
func shellLine(argv []string, goos string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		switch {
		case a != "" && !strings.ContainsAny(a, " \t\n\"'\\$`&|;<>()*?[]{}!#~"):
			parts[i] = a
		case goos == "windows":
			parts[i] = `"` + strings.ReplaceAll(a, `"`, `\"`) + `"`
		default:
			parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(parts, " ")
}

// toggleStage stages f in the active repository, or unstages it once staged:
// its check box's click.
func (w *Workbench) toggleStage(f gitx.FileStatus) {
	w.toggleStageFor(w.git.repoState, f)
}

// toggleStageFor stages or unstages f in rs.
func (w *Workbench) toggleStageFor(rs *repoState, f gitx.FileStatus) {
	if rs == nil || rs.repo == nil || rs.busy || rs.pending[f.Path] {
		return
	}
	unstage := checkOf(f) == ui.CheckOn
	paths := []string{f.Path}
	if unstage && f.OrigPath != "" {
		paths = append(paths, f.OrigPath)
	}
	if rs.pending == nil {
		rs.pending = map[string]bool{}
	}
	rs.pending[f.Path] = true
	if unstage {
		w.logf(outputGit, false, locales.OutputGitCommand("reset HEAD -- "+f.Path))
	} else {
		w.logf(outputGit, false, locales.OutputGitCommand("add -- "+f.Path))
	}
	w.gitWriteFor(rs, func(ctx context.Context, r *gitx.Repo) error {
		if unstage {
			return r.Unstage(ctx, paths...)
		}
		return r.Stage(ctx, paths...)
	}, func(err error) {
		delete(rs.pending, f.Path)
		op := "stage"
		if unstage {
			op = "unstage"
		}
		w.gitFailed(err, op)
	})
}

// stageAll stages every change but the conflicts across all open repositories,
// or unstages them all once every change is staged.
func (w *Workbench) stageAll() {
	repos := w.git.orderedOpenRepos()
	if len(repos) <= 1 {
		rs := w.git.repoState
		if rs == nil || rs.repo == nil || rs.busy {
			return
		}
		unstage := rs.allStaged()
		var paths []string
		for _, f := range rs.status.Files {
			if f.Conflict {
				continue
			}
			paths = append(paths, f.Path)
			if unstage && f.OrigPath != "" {
				paths = append(paths, f.OrigPath)
			}
		}
		if len(paths) == 0 {
			return
		}
		rs.busy = true
		if unstage {
			w.logf(outputGit, false, locales.OutputGitCommand("reset HEAD -- ."))
		} else {
			w.logf(outputGit, false, locales.OutputGitCommand("add --all"))
		}
		w.gitWriteFor(rs, func(ctx context.Context, r *gitx.Repo) error {
			if unstage {
				return r.Unstage(ctx, paths...)
			}
			return r.Stage(ctx, paths...)
		}, func(err error) {
			rs.busy = false
			op := "stage"
			if unstage {
				op = "unstage"
			}
			w.gitFailed(err, op)
		})
		return
	}
	unstage := w.git.allReposStaged()
	var items []gitChangeItem
	for _, rs := range repos {
		if rs.repo == nil || rs.busy {
			continue
		}
		for _, f := range rs.status.Files {
			if !f.Conflict {
				items = append(items, gitChangeItem{repo: rs, file: f})
			}
		}
	}
	w.stageChangeItems(items, unstage)
}

// askDiscard asks whether to discard the changes of files in the active
// repository, by their paths in the repository.
func (w *Workbench) askDiscard(files []string) {
	rs := w.git.repoState
	if len(files) == 0 || rs.repo == nil {
		return
	}
	items := make([]gitChangeItem, len(files))
	for i, p := range files {
		items[i] = gitChangeItem{repo: rs, file: gitx.FileStatus{Path: p}}
	}
	w.askDiscardItems(items)
}

// askDiscardItems asks whether to discard the changes of items across one or
// more repositories.
func (w *Workbench) askDiscardItems(items []gitChangeItem) {
	groups := groupChangesByRepo(items, w.git.orderedOpenRepos())
	type target struct {
		rs    *repoState
		gen   uint64
		name  string
		paths []string
	}
	var targets []target
	total := 0
	var onlyPath string
	remote, unsaved := false, false
	for _, grp := range groups {
		rs := grp.repo
		if rs == nil || rs.repo == nil || rs.busy {
			continue
		}
		paths := make([]string, 0, len(grp.files))
		for _, f := range grp.files {
			if !f.Conflict {
				paths = append(paths, f.Path)
			}
		}
		if len(paths) == 0 {
			continue
		}
		if total == 0 {
			onlyPath = paths[0]
		}
		total += len(paths)
		targets = append(targets, target{rs: rs, gen: rs.gen, name: rs.displayName(), paths: paths})
		if rs.repo.IsRemote() {
			remote = true
			unsaved = unsaved || len(w.unsavedTabs(rs, paths)) > 0
		}
	}
	if total == 0 {
		return
	}
	hint := locales.GitDiscardHint()
	switch {
	case unsaved:
		hint = locales.GitDiscardRemoteUnsavedHint()
	case remote:
		hint = locales.GitDiscardRemoteHint()
	}
	title := locales.GitDiscardMany(total)
	if total == 1 {
		title = locales.GitDiscardOne(w.pathStyle().Base(onlyPath))
	}
	w.ask = &askRequest{
		title: title, body: hint, confirm: locales.GitDiscardConfirm(), danger: true,
		do: func() {
			var batch []gitRepoDiscard
			for _, t := range targets {
				if w.git.repoValid(t.rs, t.gen) && !t.rs.busy {
					batch = append(batch, gitRepoDiscard{rs: t.rs, name: t.name, paths: t.paths})
				}
			}
			w.saveAndDiscard(batch)
		}, open: true,
	}
}

// unsavedTabs returns the open tabs of files whose text is not on disk yet.
func (w *Workbench) unsavedTabs(rs *repoState, files []string) []*docTab {
	var tabs []*docTab
	for _, f := range files {
		t := w.tabFor(rs.absPath(f))
		if t != nil && t.kind == kindText && (t.dirty() || t.force || w.savingTab(t) != nil) {
			tabs = append(tabs, t)
		}
	}
	return tabs
}

// saveAndDiscard saves the unsaved changes of the targets' open files before
// discarding them, so that the backup holds what the editor showed and the
// editor follows the restored files instead of reporting a conflict. Remote
// repositories have no backup, which askDiscardItems warns about. Nothing is
// discarded when a save fails.
func (w *Workbench) saveAndDiscard(targets []gitRepoDiscard) {
	var unsaved []*docTab
	for _, target := range targets {
		unsaved = append(unsaved, w.unsavedTabs(target.rs, target.paths)...)
	}
	if len(unsaved) == 0 {
		w.discardMultiRepo(targets)
		return
	}
	gens := make([]uint64, len(targets))
	for i, target := range targets {
		gens[i], target.rs.busy = target.rs.gen, true
	}
	remaining, failed := len(unsaved), false
	for _, t := range unsaved {
		// A forced write skips formatting, which the backup must not contain.
		w.saveTabAfter(t, true, func(saved bool) {
			failed = failed || !saved
			remaining--
			if remaining > 0 {
				return
			}
			var valid []gitRepoDiscard
			for i, target := range targets {
				if w.git.repoValid(target.rs, gens[i]) {
					target.rs.busy = false
					valid = append(valid, target)
				}
			}
			if failed {
				w.toast(locales.GitSaveBeforeLinesFailed())
				return
			}
			w.discardMultiRepo(valid)
		})
	}
}

// checkDiscarded reloads the open tabs of files from disk. A discard brings a
// deleted file back, which leaves nothing to ask about in an unedited tab.
func (w *Workbench) checkDiscarded(rs *repoState, files []string, discarded bool) {
	for _, f := range files {
		t := w.tabFor(rs.absPath(f))
		if t == nil {
			continue
		}
		if discarded && !t.dirty() && !t.isPlaybackMedia() {
			w.clearTabConflictAndForce(t)
			w.markDiskDeleted(t, false)
		}
		w.check(t)
	}
}

type gitRepoDiscard struct {
	rs    *repoState
	name  string
	paths []string
}

func (w *Workbench) discardMultiRepo(targets []gitRepoDiscard) {
	if len(targets) == 0 {
		return
	}
	if len(targets) == 1 {
		w.discardFor(targets[0].rs, targets[0].paths)
		return
	}
	type undoEntry struct {
		rs   *repoState
		gen  uint64
		undo gitx.Undo
	}
	remaining := len(targets)
	total := 0
	var failed []string
	var undos []undoEntry
	for _, t := range targets {
		rs, paths, name := t.rs, slices.Clone(t.paths), t.name
		if rs.repo == nil || rs.busy {
			remaining--
			continue
		}
		total += len(paths)
		rs.busy = true
		w.bumpCommitAIScope()
		gen, repo, ctx := rs.gen, rs.repo, rs.ctx
		w.logf(outputGit, false, locales.OutputGitDiscard(strings.Join(paths, ", ")))
		resume := rs.autoFetch.pauseWrite()
		go func() {
			defer resume()
			u, err := repo.Discard(ctx, paths...)
			res := rs.read(ctx, repo)
			w.update(func() {
				if w.git.repoValid(rs, gen) {
					rs.busy = false
					if err == nil {
						w.bumpCommitAIScope()
					}
					w.checkDiscarded(rs, paths, err == nil)
					w.applyStatus(rs, res)
				}
				if err != nil && !errors.Is(err, context.Canceled) {
					w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(name, "discard", gitMessage(err)))
					failed = append(failed, name)
				} else if err == nil && !u.Empty() {
					undos = append(undos, undoEntry{rs: rs, gen: gen, undo: u})
				}
				remaining--
				if remaining > 0 {
					return
				}
				if len(failed) > 0 {
					w.toast(locales.GitMultiRepoActionFailed(strings.Join(failed, ", ")))
					return
				}
				if len(undos) == 0 {
					w.toast(locales.GitDiscarded(total))
					return
				}
				savedUndos := slices.Clone(undos)
				w.toastAction(locales.GitDiscarded(total), locales.ActionUndo(), func() {
					for _, e := range savedUndos {
						if w.git.repoValid(e.rs, e.gen) {
							w.restoreFor(e.rs, e.undo)
						}
					}
				})
			})
		}()
	}
}

// discard discards the changes of files, backed up first, and offers to
// undo it for a while.
func (w *Workbench) discard(files []string) {
	w.discardFor(w.git.repoState, files)
}

func (w *Workbench) discardFor(rs *repoState, files []string) {
	if rs == nil || rs.repo == nil || rs.busy {
		return
	}
	rs.busy = true
	w.logf(outputGit, false, locales.OutputGitDiscard(strings.Join(files, ", ")))
	var undo gitx.Undo
	w.gitWriteFor(rs, func(ctx context.Context, r *gitx.Repo) error {
		u, err := r.Discard(ctx, files...)
		undo = u
		return err
	}, func(err error) {
		rs.busy = false
		w.checkDiscarded(rs, files, err == nil)
		if err != nil {
			if !undo.Empty() {
				w.logf(outputGit, true, locales.OutputGitCommandFailed("discard", gitMessage(err)))
				w.toastAction(locales.GitDiscardPartial(shortMessage(err)), locales.GitRecoveryTitle(), w.gitRecoveryAction())
			} else {
				w.gitFailed(err, "discard")
			}
			return
		}
		if undo.Empty() {
			// Only untracked files, which went to the trash.
			w.toast(locales.GitDiscarded(len(files)))
			return
		}
		gen := rs.gen
		w.toastAction(locales.GitDiscarded(len(files)), locales.ActionUndo(), func() {
			if w.git.repoValid(rs, gen) {
				w.restoreFor(rs, undo)
			}
		})
	})
}

// restore undoes a discard in the background.
func (w *Workbench) restore(undo gitx.Undo) {
	w.restoreFor(w.git.repoState, undo)
}

func (w *Workbench) restoreFor(rs *repoState, undo gitx.Undo) {
	if rs == nil {
		return
	}
	w.bumpCommitAIScope()
	gen, ctx := rs.gen, rs.ctx
	go func() {
		err := undo.RestoreContext(ctx)
		w.updateRepo(rs, gen, func() {
			if err != nil {
				w.logf(outputGit, true, locales.OutputGitCommandFailed("restore", gitMessage(err)))
				w.toastAction(locales.GitRestoreFailed(shortMessage(err)), locales.GitRecoveryTitle(), w.gitRecoveryAction())
			} else {
				w.bumpCommitAIScope()
				w.logf(outputGit, false, locales.OutputGitCommand("restore"))
				w.toast(locales.GitRestored())
			}
			if w.git.isActiveRepoState(rs) {
				w.refreshGit()
			} else if rs.sched != nil {
				rs.historyDirty.Store(true)
				rs.sched.GitDirChanged()
			}
		})
	}()
}

// commitMode is how the commit box commits.
type commitMode int

const (
	commitPlain commitMode = iota
	commitAndPush
)

// commit commits the staged changes across involved repositories with the
// message typed, or every tracked change when no repository has staged files.
func (w *Workbench) commit(mode commitMode) {
	w.invalidateCommitAI()
	g := &w.git
	if len(g.openRepoStates()) == 0 && g.repo == nil {
		w.showView(viewGit)
		return
	}
	if g.integrationBlocked() {
		if mode == commitPlain {
			if g.conflicts > 0 {
				w.toast(locales.GitCommitConflicted())
				return
			}
			if g.writeBlocked() {
				w.showView(viewGit)
				return
			}
			w.continueGitOperation()
		} else {
			w.toast(locales.GitOperationInProgress())
		}
		return
	}
	plan := g.commitPlan()
	if len(plan.targets) == 0 {
		if g.conflicts > 0 {
			w.toast(locales.GitCommitConflicted())
			return
		}
		if g.writeBlocked() {
			w.showView(viewGit)
			return
		}
		if !g.commitEditor.loaded {
			w.showView(viewGit)
			w.loadCommitEditor()
			return
		}
		if strings.TrimSpace(g.msg) == "" {
			w.showView(viewGit)
			g.focusMsg = true
			w.toast(locales.GitCommitNeedsMessage())
			return
		}
		if g.commitOptions.Amend && !g.hasLast {
			return
		}
		w.toast(locales.GitNothingToCommit())
		return
	}
	if reason := preflightCommitTargets(plan.targets); reason != "" {
		w.toast(reason)
		return
	}
	if !g.commitEditor.loaded {
		w.showView(viewGit)
		w.loadCommitEditor()
		return
	}
	msg := g.msg
	if strings.TrimSpace(msg) == "" {
		w.showView(viewGit)
		g.focusMsg = true
		w.toast(locales.GitCommitNeedsMessage())
		return
	}
	if len(plan.targets) == 1 && g.commitOptions.Amend && !plan.targets[0].repo.hasLast {
		return
	}
	if !validCommitAuthor(g.commitOptions.Author) {
		g.commitEditor.optionsForm.attempted = true
		w.openCommitOptions()
		return
	}
	o := g.commitRequestOptionsFor(plan, w.set, time.Now())
	if len(plan.targets) == 1 {
		t := plan.targets[0]
		w.runCommitFor(t.repo, commitRequest{message: msg, options: o, mode: mode, head: t.head})
		return
	}
	w.runMultiCommit(multiCommitRequest{targets: plan.targets, message: msg, options: o, mode: mode})
}

// undoCommit undoes the last commit, keeping its changes staged, unless
// it is pushed.
func (w *Workbench) undoCommit() {
	w.undoCommitFor(w.git.repoState)
}

func (w *Workbench) undoCommitFor(rs *repoState) {
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil || rs.repo == nil || rs.busy || !rs.hasLast || rs.integrationBlocked() || rs.conflicts > 0 {
		return
	}
	gen := rs.gen
	subject := rs.last.Subject
	rs.busy = true
	w.logf(outputGit, false, locales.OutputGitCommand("reset --soft HEAD~1"))
	w.gitWriteFor(rs, func(ctx context.Context, r *gitx.Repo) error {
		return r.UndoLastCommit(ctx)
	}, func(err error) {
		rs.busy = false
		if !w.git.repoValid(rs, gen) {
			return
		}
		if err != nil {
			w.gitFailed(err, "reset")
			return
		}
		if w.git.isActiveRepoState(rs) && strings.TrimSpace(w.git.msg) == "" {
			w.git.msg = subject
		}
		w.toast(locales.GitUndoDone())
	})
}

// runRemote pushes, pulls, fetches or syncs in the background, showing
// its progress in the branch card until it is done or canceled.
func (w *Workbench) runRemote(kind remoteKind) {
	rs := w.git.repoState
	command := "push"
	switch kind {
	case remotePull:
		command = "pull"
	case remoteFetch:
		command = "fetch"
	case remoteSync:
		command = "fetch && pull"
	}
	w.startGitRemoteFor(rs, kind, command, kind != remoteFetch, func(ctx context.Context, r *gitx.Repo, progress func(string)) error {
		o := gitx.RemoteOptions{}
		switch kind {
		case remotePush:
			return r.Push(ctx, o, progress)
		case remotePull:
			return r.Pull(ctx, o, progress)
		case remoteFetch:
			return r.Fetch(ctx, o, progress)
		}
		if err := r.Fetch(ctx, o, progress); err != nil {
			command = "fetch"
			return err
		}
		command = "pull"
		return r.Pull(ctx, o, progress)
	}, func(err error) {
		if !w.git.isActiveRepoState(rs) {
			return
		}
		if err != nil {
			w.gitFailed(err, command)
			return
		}
		w.toast(remoteDone(kind))
	})
}

// remoteDone is the toast of an exchange with the remote done.
func remoteDone(kind remoteKind) string {
	switch kind {
	case remotePull:
		return locales.GitPullDone()
	case remoteFetch:
		return locales.GitFetchDone()
	case remoteSync:
		return locales.GitSyncDone()
	}
	return locales.GitPushDone()
}

// remoteRunning is the branch card's text while an exchange starts.
func remoteRunning(kind remoteKind) string {
	switch kind {
	case remoteUpdate:
		return locales.GitUpdating()
	case remoteSubmoduleUpdate:
		return locales.GitSubmoduleUpdating()
	case remotePull:
		return locales.GitPulling()
	case remoteFetch:
		return locales.GitFetching()
	case remoteSync:
		return locales.GitSyncing()
	}
	return locales.GitPushing()
}

// cancelRemote stops the exchange with the remote under way.
func (w *Workbench) cancelRemote() {
	if op := w.git.activeRemoteOp(); op != nil {
		op.cancel()
	}
}

// initRepo makes the folder open a Git repository.
func (w *Workbench) initRepo() {
	rs := w.git.repoState
	if w.ws == nil || w.trust.ctx == nil || !w.gitReady || rs.busy || w.gitEnv.err != nil {
		return
	}
	rs.busy = true
	w.logf(outputGit, false, locales.OutputGitCommand("init"))
	bin, gen := w.gitEnv.bin, rs.gen
	ctx, id := w.trust.ctx, w.trust.id
	go func() {
		next, err := bin.InitTrusted(ctx, id)
		w.updateCurrentRepo(rs, gen, func() {
			rs.busy = false
			if err != nil {
				w.gitFailed(err, "init")
				return
			}
			w.saveWorkspaceTrust(next)
		})
	}()
}

// openGitDownload opens Git's download page in the browser.
func (w *Workbench) openGitDownload() {
	go func() { _ = mygo.Shell.OpenExternal(gitDownloadURL) }()
}

// openGitPathSetting opens the settings page at Git's path.
func (w *Workbench) openGitPathSetting() {
	w.openSettingsPage()
	w.page.cat, w.page.filter = catGit, ""
}
