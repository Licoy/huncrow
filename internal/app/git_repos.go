package app

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	actionGitSwitchRepo       = "git.switchRepo"
	gitDiscoverDebounce       = 250 * time.Millisecond
	gitFollowRepoDebounce     = 200 * time.Millisecond
	repoPickerFilterThreshold = 8
	repoPickerMaxIndentDepth  = 4
)

type gitRepoPicker struct {
	open         bool
	anchorToRow  bool
	text, built  string
	sel          int
	input        ui.Handle
	anchorHandle ui.Handle
	list         ui.ListState
}

type repoPickerItem struct {
	repo   gitx.DiscoveredRepo
	depth  int
	nameHL []int
	relHL  []int
}

func discoveredRepoStyle(r gitx.DiscoveredRepo) fsutil.PathStyle {
	if r.Identity.IsRemote() {
		return fsutil.POSIXStyle()
	}
	return fsutil.LocalStyle()
}

// repoDisplayName returns the short display name of a discovered repository.
func repoDisplayName(r gitx.DiscoveredRepo) string {
	if r.Root != "" {
		return discoveredRepoStyle(r).Base(r.Root)
	}
	if r.Name != "" {
		return r.Name
	}
	return r.Rel
}

func repoRelLabel(r gitx.DiscoveredRepo) string {
	if r.Kind == gitx.RepoEnclosing || r.Rel == "" || r.Rel == "." || r.Rel == repoDisplayName(r) {
		return ""
	}
	return r.Rel
}

func repoIcon(r gitx.DiscoveredRepo) *ui.SVG {
	if r.Kind == gitx.RepoSubmodule {
		return icons.Submodule
	}
	return icons.Repo
}

func (g *gitState) hasMultipleRepos() bool {
	return len(g.discovery.Repos) >= 2
}

// hasInitializedRepo reports whether discovery found a repository to open.
func (g *gitState) hasInitializedRepo() bool {
	return slices.ContainsFunc(g.discovery.Repos, func(r gitx.DiscoveredRepo) bool { return r.Initialized })
}

func (g *gitState) activeRepoName() string {
	if g.hasActiveRepo {
		return repoDisplayName(g.activeRepo)
	}
	if g.real != "" {
		return g.pathStyle().Base(g.real)
	}
	return ""
}

func (g *gitState) isCurrentRepo(r gitx.DiscoveredRepo) bool {
	if !g.hasActiveRepo {
		return false
	}
	return r.Rel == g.activeRepo.Rel && g.pathStyle().Equal(r.Root, g.activeRepo.Root)
}

func (g *gitState) showReposHint() bool {
	return !g.reposHintDismissed &&
		g.hasActiveRepo &&
		g.activeRepo.Kind == gitx.RepoEnclosing &&
		len(g.discovery.Repos) >= 2
}

func canAutoOpenRepo(r gitx.DiscoveredRepo) bool {
	return r.Initialized && !r.NeedsConsent
}

func (g *gitState) recordRepoConsent(r gitx.DiscoveredRepo) {
	key := repoStateKeyWithStyle(g.pathStyle(), r.Root)
	if key == "" {
		return
	}
	if g.consentedRepos == nil {
		g.consentedRepos = map[string]gitx.WorkspaceIdentity{}
	}
	g.consentedRepos[key] = r.Identity
}

func (g *gitState) isRepoConsented(r gitx.DiscoveredRepo) bool {
	if len(g.consentedRepos) == 0 {
		return false
	}
	id, ok := g.consentedRepos[repoStateKeyWithStyle(g.pathStyle(), r.Root)]
	return ok && id == r.Identity
}

type discoverySyncPlan struct {
	keepActive    bool
	matchedActive gitx.DiscoveredRepo
	nextActive    gitx.DiscoveredRepo
	hasNextActive bool
	toClose       []*repoState
	toOpen        []gitx.DiscoveredRepo
	keepKeys      map[string]bool
	byKey         map[string]gitx.DiscoveredRepo
}

func discoveryStyle(discovered []gitx.DiscoveredRepo, active gitx.DiscoveredRepo, open []*repoState) fsutil.PathStyle {
	if active.Identity.IsRemote() {
		return fsutil.POSIXStyle()
	}
	for _, r := range discovered {
		if r.Identity.IsRemote() {
			return fsutil.POSIXStyle()
		}
	}
	for _, rs := range open {
		if rs != nil && rs.pathStyle().IsPOSIX() {
			return fsutil.POSIXStyle()
		}
	}
	return fsutil.LocalStyle()
}

// planDiscoverySync reconciles newly discovered repositories against the
// currently open repoStates and active selection.
func planDiscoverySync(
	discovered []gitx.DiscoveredRepo,
	open []*repoState,
	activeState *repoState,
	active gitx.DiscoveredRepo,
	hasActive, activePresent bool,
	savedRel string,
	consented map[string]gitx.WorkspaceIdentity,
) discoverySyncPlan {
	style := discoveryStyle(discovered, active, open)
	plan := discoverySyncPlan{
		keepKeys: make(map[string]bool, len(discovered)),
		byKey:    make(map[string]gitx.DiscoveredRepo, len(discovered)),
	}
	for _, r := range discovered {
		if !r.Initialized {
			continue
		}
		if key := repoStateKeyWithStyle(style, r.Root); key != "" {
			plan.byKey[key] = r
			plan.keepKeys[key] = true
		}
	}
	plan.matchedActive, plan.keepActive = keepCurrentRepo(discovered, active, hasActive && activePresent)

	openAlive := make(map[string]bool, len(open))
	for _, rs := range open {
		if rs == nil {
			continue
		}
		if plan.keepActive && rs == activeState {
			if k := repoStateKeyWithStyle(style, plan.matchedActive.Root); k != "" {
				openAlive[k] = true
			}
			continue
		}
		key := rs.key()
		cand, ok := plan.byKey[key]
		if !ok || !cand.Initialized || (rs.target.Identity != (gitx.WorkspaceIdentity{}) && cand.Identity != rs.target.Identity) {
			plan.toClose = append(plan.toClose, rs)
			continue
		}
		openAlive[key] = true
	}

	if !plan.keepActive {
		plan.nextActive, plan.hasNextActive = selectDiscoveredRepo(discovered, savedRel)
		if !plan.hasNextActive {
			for _, r := range discovered {
				if r.Initialized && openAlive[repoStateKeyWithStyle(style, r.Root)] {
					plan.nextActive, plan.hasNextActive = r, true
					break
				}
			}
		}
	}

	activeKey := ""
	if plan.keepActive {
		activeKey = repoStateKeyWithStyle(style, plan.matchedActive.Root)
	} else if plan.hasNextActive {
		activeKey = repoStateKeyWithStyle(style, plan.nextActive.Root)
	}

	for _, r := range discovered {
		if !r.Initialized {
			continue
		}
		key := repoStateKeyWithStyle(style, r.Root)
		if key == "" || key == activeKey || openAlive[key] {
			continue
		}
		permitted := !r.NeedsConsent
		if !permitted && consented != nil {
			if id, ok := consented[key]; ok && id == r.Identity {
				permitted = true
			}
		}
		if permitted {
			plan.toOpen = append(plan.toOpen, r)
		}
	}
	return plan
}

// selectDiscoveredRepo chooses the active repository according to priority:
//  1. Saved session GitRepo (Rel), if initialized and requiring no consent;
//  2. Enclosing repository;
//  3. First initialized repository requiring no consent;
//  4. None available.
func selectDiscoveredRepo(repos []gitx.DiscoveredRepo, savedRel string) (gitx.DiscoveredRepo, bool) {
	if savedRel != "" {
		for _, r := range repos {
			if r.Rel == savedRel && canAutoOpenRepo(r) {
				return r, true
			}
		}
	}
	for _, r := range repos {
		if r.Kind == gitx.RepoEnclosing && canAutoOpenRepo(r) {
			return r, true
		}
	}
	for _, r := range repos {
		if canAutoOpenRepo(r) {
			return r, true
		}
	}
	return gitx.DiscoveredRepo{}, false
}

// keepCurrentRepo reports whether current is still present and unchanged in
// repos after re-discovery.
func keepCurrentRepo(repos []gitx.DiscoveredRepo, current gitx.DiscoveredRepo, hasCurrent bool) (gitx.DiscoveredRepo, bool) {
	if !hasCurrent {
		return gitx.DiscoveredRepo{}, false
	}
	style := discoveredRepoStyle(current)
	for _, r := range repos {
		if !r.Initialized {
			continue
		}
		if r.Rel == current.Rel && style.Equal(r.Root, current.Root) && r.Identity == current.Identity {
			return r, true
		}
	}
	return gitx.DiscoveredRepo{}, false
}

func findParentRepo(repos []gitx.DiscoveredRepo, child gitx.DiscoveredRepo) (gitx.DiscoveredRepo, bool) {
	if child.Parent == "" {
		return gitx.DiscoveredRepo{}, false
	}
	style := discoveredRepoStyle(child)
	for _, r := range repos {
		if style.Equal(r.Root, child.Parent) {
			return r, true
		}
	}
	return gitx.DiscoveredRepo{}, false
}

// resetRepoGitLogFilters clears repository-specific Git log filters (branches,
// refs, HEAD scope, and paths) while keeping author, text, date, and layout
// settings intact.
func resetRepoGitLogFilters(st *session.GitLog) {
	st.Refs = nil
	st.Head = false
	st.Paths = nil
	st.Follow = false
}

// discoverRepos scans the trusted workspace for Git repositories in the
// background using the current settings, discarding stale results via
// discoverGen.
func (w *Workbench) discoverRepos() {
	g := &w.git
	if g.discoverTimer != nil {
		g.discoverTimer.Stop()
		g.discoverTimer = nil
	}
	if g.discoverCancel != nil {
		g.discoverCancel()
		g.discoverCancel = nil
	}
	if w.ws == nil || w.trust.ctx == nil || !w.gitReady {
		return
	}
	if err := w.gitEnv.err; err != nil {
		w.closeAllRepos()
		g.discovery = gitx.Discovery{}
		g.discovering = false
		g.failure, g.failMsg = failureOf(err), gitMessage(err)
		if g.failure == gitTooOld {
			g.failMsg = w.gitEnv.bin.Version
		}
		return
	}
	g.discoverGen++
	gen := g.discoverGen
	ctx, cancel := context.WithCancel(w.trust.ctx)
	g.discoverCancel = cancel
	g.discovering = true

	bin, id, ids, check := w.gitEnv.bin, w.trust.id, slices.Clone(w.trustIdentities()), w.trustGuard()
	isRemote := w.ws.IsRemote()
	var labels map[string]string
	if !isRemote && len(ids) > 1 {
		labels = w.ws.DisambiguatedFolderLabels()
	}
	ignored := slices.Clone(w.set.GitIgnoredRepositories)
	g.ignoredRepos = ignored
	g.invalidateRepoForCache()
	opts := gitx.DiscoverOptions{
		MaxDepth:   w.set.GitRepositoryScanMaxDepth,
		Submodules: w.set.GitDetectSubmodules,
		Ignored:    ignored,
	}
	go func() {
		var disc gitx.Discovery
		err := check()
		if err == nil {
			if isRemote || len(ids) <= 1 {
				disc, err = bin.DiscoverRepositories(ctx, id, opts)
			} else {
				disc, err = discoverMultiRootRepositories(ctx, bin, ids, labels, opts)
			}
		}
		// The result is judged by gen alone: ctx is canceled by a newer discovery,
		// which advances gen, or by trust ending, which clears w.trust.
		w.updateLive(func() {
			defer cancel()
			if gen != w.git.discoverGen || w.trust.ctx == nil || w.trust.ctx.Err() != nil {
				return
			}
			w.git.discovering = false
			w.git.discoverCancel = nil
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				w.logf(outputGit, true, locales.OutputGitCommandFailed("discover", gitMessage(err)))
				if w.git.repo == nil && !w.git.opening {
					w.git.failure, w.git.failMsg = failureOf(err), gitMessage(err)
				}
				return
			}
			w.applyDiscovery(disc)
		})
	}()
}

// discoverMultiRootRepositories discovers repositories across all trusted
// folders in a multi-root workspace, qualifying Rel paths with each folder's
// disambiguated label and deduplicating shared repositories.
func discoverMultiRootRepositories(
	ctx context.Context,
	bin gitx.Git,
	ids []gitx.WorkspaceIdentity,
	labels map[string]string,
	opts gitx.DiscoverOptions,
) (gitx.Discovery, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = gitx.DefaultRepoLimit
	}
	var combined gitx.Discovery
	seen := make([]string, 0, len(ids))
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return gitx.Discovery{}, err
		}
		part, err := bin.DiscoverRepositories(ctx, id, opts)
		if err != nil {
			return gitx.Discovery{}, err
		}
		if part.Truncated {
			combined.Truncated = true
		}
		label := multiRootFolderLabel(labels, id)
		for _, r := range part.Repos {
			if r.Root != "" && slices.ContainsFunc(seen, func(existing string) bool {
				return fsutil.EqualPath(existing, r.Root)
			}) {
				continue
			}
			if r.Root != "" {
				seen = append(seen, r.Root)
			}
			if r.Rel == "" || r.Rel == "." {
				r.Rel = label
			} else {
				r.Rel = label + "/" + r.Rel
			}
			if len(combined.Repos) >= limit {
				combined.Truncated = true
				break
			}
			combined.Repos = append(combined.Repos, r)
		}
	}
	return combined, nil
}

// multiRootFolderLabel is the label that qualifies the Rel of repositories
// discovered in the workspace folder of id.
func multiRootFolderLabel(labels map[string]string, id gitx.WorkspaceIdentity) string {
	if label := labels[id.Workspace.Path]; label != "" {
		return label
	}
	return fsutil.LocalStyle().Base(id.Workspace.Path)
}

// gitRepoFolder is a folder of a multi-root workspace: its root, and the
// label that qualifies the Rel of each repository discovered in it.
type gitRepoFolder struct {
	root, label string
}

// gitRepoFolders lists the workspace folders whose labels qualify discovered
// Rel paths, as discoverMultiRootRepositories names them; nil when Rel paths
// are relative to the single workspace root.
func (w *Workbench) gitRepoFolders() []gitRepoFolder {
	ids := w.trustIdentities()
	if w.ws == nil || w.ws.IsRemote() || len(ids) <= 1 {
		return nil
	}
	labels := w.ws.DisambiguatedFolderLabels()
	folders := make([]gitRepoFolder, len(ids))
	for i, id := range ids {
		folders[i] = gitRepoFolder{root: id.Workspace.Path, label: multiRootFolderLabel(labels, id)}
	}
	return folders
}

// gitRepoFolderFor returns the folder whose label qualifies rel, a discovered
// Rel, and rel relative to that folder's root ("." for the folder itself).
func gitRepoFolderFor(folders []gitRepoFolder, rel string) (gitRepoFolder, string, bool) {
	var best gitRepoFolder
	local, found := "", false
	for _, f := range folders {
		rest, ok := folderRelOf(f.label, rel)
		if ok && (!found || len(f.label) > len(best.label)) {
			best, local, found = f, rest, true
		}
	}
	return best, local, found
}

// folderRelOf cuts label, the label of a workspace folder, from rel, a
// discovered Rel; "" label leaves rel unchanged.
func folderRelOf(label, rel string) (string, bool) {
	if label == "" {
		return rel, true
	}
	if rel == label {
		return ".", true
	}
	return strings.CutPrefix(rel, label+"/")
}

// scheduleDiscoverRepos debounces a repository re-discovery triggered by
// workspace file changes or settings edits.
func (w *Workbench) scheduleDiscoverRepos() {
	if w.ws == nil || w.trust.ctx == nil || !w.gitReady || w.shutDown {
		return
	}
	g := &w.git
	if g.discoverTimer != nil {
		g.discoverTimer.Stop()
	}
	g.discoverGen++
	gen := g.discoverGen
	g.discoverTimer = time.AfterFunc(gitDiscoverDebounce, func() {
		w.updateLive(func() {
			if gen == w.git.discoverGen {
				w.git.discoverTimer = nil
				w.discoverRepos()
			}
		})
	})
}

// stopRepoDiscovery cancels pending discovery work and clears discovered
// repositories when the workspace closes or trust is revoked.
func (w *Workbench) stopRepoDiscovery() {
	g := &w.git
	w.cancelFollowRepoTimer()
	g.discoverGen++
	g.activeOpenGen++
	g.openingRepos = nil
	g.consentedRepos = nil
	if g.discoverTimer != nil {
		g.discoverTimer.Stop()
		g.discoverTimer = nil
	}
	if g.discoverCancel != nil {
		g.discoverCancel()
		g.discoverCancel = nil
	}
	g.discovery = gitx.Discovery{}
	g.ignoredRepos = nil
	g.invalidateRepoForCache()
	g.discovering = false
	g.activeRepo, g.hasActiveRepo = gitx.DiscoveredRepo{}, false
	w.repoPicker = gitRepoPicker{}
}

// applyDiscovery updates the discovered repository list, closes repositories
// that disappeared, keeps or selects the active repository, and opens all
// other eligible repositories in the background.
func (w *Workbench) applyDiscovery(disc gitx.Discovery) {
	g := &w.git
	g.init()
	prev := g.discovery
	g.discovery = disc
	g.invalidateRepoForCache()
	if len(disc.Repos) == 0 {
		w.repoPicker.open = false
	}
	plan := planDiscoverySync(
		disc.Repos,
		g.openRepoStates(),
		g.repoState,
		g.activeRepo,
		g.hasActiveRepo,
		g.repo != nil || g.opening,
		g.savedRepo,
		g.consentedRepos,
	)
	for key := range g.openingRepos {
		if !plan.keepKeys[key] {
			delete(g.openingRepos, key)
		}
	}
	activeClosing := false
	closedAny := false
	for _, rs := range plan.toClose {
		if rs == g.repoState {
			activeClosing = true
			continue
		}
		w.closeRepoState(rs)
		closedAny = true
	}
	for _, rs := range g.openRepoStates() {
		if matched, ok := plan.byKey[rs.key()]; ok {
			rs.target = matched
		}
	}
	w.recomputeBranchSync()
	if plan.keepActive {
		g.activeRepo = plan.matchedActive
		if g.repoState != nil && !g.repoState.closed {
			g.repoState.target = plan.matchedActive
		}
		for _, t := range w.tabs {
			if t.kind != kindText || t.st == nil {
				continue
			}
			owner := g.repoFor(t.path)
			if owner == nil {
				if t.st.DiffBase != nil || t.baseRepo != nil {
					w.clearTabBase(t)
				}
			} else if owner.loaded && (t.baseRepo != owner || t.baseRepoGen != owner.gen) {
				w.loadBase(t)
			}
		}
		if discoverySubmodulesChanged(prev, disc) {
			for _, rs := range g.openRepoStates() {
				if rs.repo != nil && rs.ctx != nil {
					w.loadSubmodulesFor(rs)
				}
			}
		}
		for _, r := range plan.toOpen {
			w.openBackgroundRepo(r)
		}
		if closedAny {
			g.rebuildStatusView()
			w.loadGitLineCounts()
		}
		w.reconcileCommitAIScope()
		return
	}
	if !plan.hasNextActive {
		w.closeAllRepos()
		g.failure, g.failMsg = gitNotRepo, ""
		return
	}
	if activeClosing && g.repoState != nil && !g.repoState.closed {
		w.closeRepoState(g.repoState)
		closedAny = true
	}
	w.openDiscoveredRepo(plan.nextActive, false)
	for _, r := range plan.toOpen {
		w.openBackgroundRepo(r)
	}
	if closedAny {
		g.rebuildStatusView()
		w.loadGitLineCounts()
	}
	w.reconcileCommitAIScope()
}

func (w *Workbench) toggleRepoPickerFromRow() {
	if w.repoPicker.open {
		w.repoPicker.open = false
		return
	}
	w.openRepoPicker(true)
}

func (w *Workbench) openRepoPicker(anchorToRow bool) {
	if len(w.git.discovery.Repos) == 0 {
		return
	}
	w.closePopupMenu()
	w.branches.open = false
	w.projects.open = false
	w.lsp.defPicker.open = false
	rp := &w.repoPicker
	rp.open = true
	rp.anchorToRow = anchorToRow
	rp.text, rp.built = "", ""
	items := orderRepoPickerItems(w.git.discovery.Repos, "")
	rp.sel = 0
	for i, it := range items {
		if w.git.isCurrentRepo(it.repo) {
			rp.sel = i
			break
		}
	}
	if len(items) == 0 {
		rp.sel = -1
	} else {
		rp.list.ScrollIntoView(rp.sel)
	}
}

// chooseRepoEntry handles selecting a repository from the repository picker.
func (w *Workbench) chooseRepoEntry(r gitx.DiscoveredRepo) {
	w.repoPicker.open = false
	if !r.Initialized {
		w.toast(locales.GitRepoSubmoduleInitFirst())
		if parent, ok := findParentRepo(w.git.discovery.Repos, r); ok && parent.Initialized {
			w.activatePickedRepo(parent)
		}
		return
	}
	w.activatePickedRepo(r)
}

func (w *Workbench) activatePickedRepo(r gitx.DiscoveredRepo) {
	if w.git.isCurrentRepo(r) && (w.git.repo != nil || w.git.opening) {
		if w.git.hasMultipleRepos() || w.git.isMultiRepoOpen() {
			w.setGitRepoPinned(true)
		}
		return
	}
	if r.NeedsConsent && w.git.openRepoForTarget(r) == nil && !w.git.isRepoConsented(r) {
		w.askRepoConsent(r)
		return
	}
	w.switchToRepo(r)
}

func (w *Workbench) switchToRepo(r gitx.DiscoveredRepo) {
	w.cancelFollowRepoTimer()
	if w.git.hasMultipleRepos() || w.git.isMultiRepoOpen() {
		w.git.repoPinned = true
	}
	w.git.savedRepo = r.Rel
	if len(w.git.log.repoFilter) == 0 {
		resetRepoGitLogFilters(&w.git.log.state)
	}
	w.openDiscoveredRepo(r, true)
}

func (w *Workbench) askRepoConsent(r gitx.DiscoveredRepo) {
	ws := w.ws
	target := r
	w.ask = &askRequest{
		title:   locales.GitRepoConsentTitle(),
		body:    repoConsentDescription(r),
		confirm: locales.GitRepoConsentConfirm(),
		normal:  true,
		open:    true,
		do: func() {
			if ws == w.ws && w.trust.ctx != nil {
				w.git.recordRepoConsent(target)
				w.switchToRepo(target)
			}
		},
	}
}

func repoConsentDescription(r gitx.DiscoveredRepo) string {
	lines := []string{
		locales.GitRepoConsentHint(),
		"",
		locales.WorkspaceTrustWorktree(r.Identity.Worktree.Path),
		locales.WorkspaceTrustMetadata(r.Identity.GitDir.Path),
	}
	if r.Identity.CommonDir != r.Identity.GitDir && r.Identity.CommonDir.Path != "" {
		lines = append(lines, locales.WorkspaceTrustSharedMetadata(r.Identity.CommonDir.Path))
	}
	return strings.Join(lines, "\n")
}

// orderRepoPickerItems orders repositories with submodules indented under
// their parent repository, then optionally filters by query.
func orderRepoPickerItems(repos []gitx.DiscoveredRepo, query string) []repoPickerItem {
	if len(repos) == 0 {
		return nil
	}
	parentOf := make([]int, len(repos))
	childrenOf := make([][]int, len(repos))
	for i := range repos {
		parentOf[i] = -1
	}
	for i, r := range repos {
		if r.Kind != gitx.RepoSubmodule || r.Parent == "" {
			continue
		}
		for j, cand := range repos {
			if i != j && discoveredRepoStyle(r).Equal(cand.Root, r.Parent) {
				parentOf[i] = j
				childrenOf[j] = append(childrenOf[j], i)
				break
			}
		}
	}
	visited := make([]bool, len(repos))
	ordered := make([]repoPickerItem, 0, len(repos))
	var walk func(idx, depth int)
	walk = func(idx, depth int) {
		if visited[idx] {
			return
		}
		visited[idx] = true
		ordered = append(ordered, repoPickerItem{repo: repos[idx], depth: depth})
		for _, child := range childrenOf[idx] {
			walk(child, depth+1)
		}
	}
	for i := range repos {
		if parentOf[i] == -1 {
			walk(i, 0)
		}
	}
	for i := range repos {
		if !visited[i] {
			walk(i, 0)
		}
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return ordered
	}
	filtered := make([]repoPickerItem, 0, len(ordered))
	depths := make([]struct {
		root  string
		depth int
	}, 0, len(ordered))
	for _, it := range ordered {
		name := repoDisplayName(it.repo)
		rel := repoRelLabel(it.repo)
		nameHL, _, nameOK := fuzzy(q, name)
		var relHL []int
		relOK := false
		if rel != "" {
			relHL, _, relOK = fuzzy(q, rel)
		}
		subNameOK := false
		if it.repo.Name != "" {
			_, _, subNameOK = fuzzy(q, it.repo.Name)
		}
		if !nameOK && !relOK && !subNameOK {
			continue
		}
		depth := 0
		if it.repo.Kind == gitx.RepoSubmodule && it.repo.Parent != "" {
			style := discoveredRepoStyle(it.repo)
			for _, d := range depths {
				if style.Equal(d.root, it.repo.Parent) {
					depth = d.depth + 1
					break
				}
			}
		}
		it.depth = depth
		if nameOK {
			it.nameHL = nameHL
		}
		if relOK {
			it.relHL = relHL
		}
		depths = append(depths, struct {
			root  string
			depth int
		}{root: it.repo.Root, depth: depth})
		filtered = append(filtered, it)
	}
	return filtered
}

func (w *Workbench) gitReposHintBar(c *ui.Context, p *theme.Palette) {
	if !w.git.showReposHint() {
		return
	}
	ui.Column(c.Key("git-repos-hint")).Shrink(0).Margin(0, theme.Space10, theme.Space6, theme.Space10).
		Padding(theme.Space6, theme.Space8).Gap(theme.Space6).AlignItems(ui.Stretch).
		Background(p.InfoSoft).Border(theme.Hairline, p.Line).Radius(theme.RadiusL).
		Role(ui.RoleStatus).Children(func() {
		ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Info).FontSize(theme.IconSmall).TextColor(p.Info).Shrink(0)
			ui.Text(c, locales.GitReposHint(len(w.git.discovery.Repos))).FontSize(theme.FontSmall).TextColor(p.Text).
				Grow(1).MinWidth(0)
		})
		ui.Row(c).Gap(theme.Space6).Justify(ui.End).AlignItems(ui.Center).Children(func() {
			textButton(c.Key("git-repos-hint-dismiss"), p, locales.GitReposHintDismiss(), buttonSmall).
				Cursor(ui.CursorPointer).OnClick(func() { w.git.reposHintDismissed = true })
			textButton(c.Key("git-repos-hint-switch"), p, locales.GitReposHintSwitch(), buttonSmallPrimary).
				Cursor(ui.CursorPointer).OnClick(func() { w.openRepoPicker(true) })
		})
	})
}

func (w *Workbench) gitRepoRow(c *ui.Context, p *theme.Palette) {
	g := &w.git
	if !g.hasMultipleRepos() {
		return
	}
	name := g.activeRepoName()
	if name == "" {
		name = locales.GitSwitchRepo()
	}
	rel := ""
	if g.hasActiveRepo {
		rel = repoRelLabel(g.activeRepo)
	}
	icon := icons.Repo
	if g.hasActiveRepo {
		icon = repoIcon(g.activeRepo)
	}
	tip := locales.GitSwitchRepo()
	if rel != "" {
		tip = name + " (" + rel + ")"
	}
	pinLabel := locales.GitRepoPin()
	if g.repoPinned {
		pinLabel = locales.GitRepoUnpin()
	}
	ui.Row(c.Key("git-repo-row")).Shrink(0).Margin(0, theme.Space10, theme.Space6, theme.Space10).
		Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
		btn := ui.ButtonBase(c.Key("git-repo-switcher")).Bind(&w.repoPicker.anchorHandle).Row().Grow(1).MinWidth(0).
			Padding(theme.GitCardPad, theme.Space8, theme.GitCardPad, theme.Space10).Gap(theme.Space6).
			Justify(ui.Start).AlignItems(ui.Center).
			Border(theme.Hairline, p.Line).Radius(theme.RadiusL).Background(p.Elev).
			FontSize(theme.FontUI).TextColor(p.Text).Cursor(ui.CursorPointer).
			Role(ui.RoleMenuButton).Label(locales.GitSwitchRepo()).Tooltip(tip).Expanded(w.repoPicker.open)
		if btn.Hovered() || btn.Pressed() {
			btn.Background(p.Hover.Over(p.Elev))
		}
		btn.Children(func() {
			ui.Icon(c, icon).FontSize(theme.IconSize).TextColor(p.Text3).Shrink(0)
			if rel != "" {
				ui.Text(c, name).FontWeight(theme.WeightSemibold).SingleLine().MinWidth(0).Shrink(1)
				ui.Text(c, rel).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(2)
			} else {
				ui.Text(c, name).FontWeight(theme.WeightSemibold).SingleLine().MinWidth(0).Shrink(1)
			}
			ui.Spacer(c)
			ui.Icon(c, icons.ChevronDown).FontSize(theme.SwitcherIcon).TextColor(p.Text3).Shrink(0)
		})
		btn.OnClick(w.toggleRepoPickerFromRow)
		IconButton{
			Icon:  icons.Pin,
			Label: pinLabel,
			On:    g.repoPinned,
		}.Build(c.Key("git-repo-pin")).OnClick(w.toggleGitRepoPinned)
	})
}

func (w *Workbench) repoPickerView(c *ui.Context, p *theme.Palette) {
	rp := &w.repoPicker
	if !rp.open || len(w.git.discovery.Repos) == 0 {
		return
	}
	showFilter := len(w.git.discovery.Repos) > repoPickerFilterThreshold
	query := ""
	if showFilter {
		query = rp.text
	}
	items := orderRepoPickerItems(w.git.discovery.Repos, query)
	if rp.built != query {
		rp.built = query
		if len(items) > 0 {
			rp.sel = 0
			rp.list.ScrollTo(0, ui.Start)
		} else {
			rp.sel = -1
		}
	}
	if len(items) == 0 {
		rp.sel = -1
	} else if rp.sel < 0 || rp.sel >= len(items) {
		rp.sel = 0
	}

	move := func(step int) {
		n := len(items)
		if n == 0 {
			return
		}
		rp.sel = ((rp.sel+step)%n + n) % n
		rp.list.ScrollIntoView(rp.sel)
	}
	confirm := func() {
		if rp.sel >= 0 && rp.sel < len(items) {
			w.chooseRepoEntry(items[rp.sel].repo)
		}
	}

	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("git-repo-popup")).
			Width(theme.BranchPickerWidth).AlignItems(ui.Stretch).
			Background(p.Elev).Border(theme.Hairline, p.Line).
			Radius(theme.RadiusXL).Clip().Role(ui.RoleDialog).Label(locales.GitSwitchRepo())
		if rp.anchorToRow {
			if anchor := c.Resolve(rp.anchorHandle); anchor.Valid() {
				panel.AttachTo(anchor, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(theme.Space4, 0, 0, 0)
			} else {
				panel.AttachTo(c.Resolve(w.rootHandle), ui.AnchorTop, ui.AnchorTop).Margin(theme.TitleBarHeight+theme.Space8, 0, 0, 0)
			}
		} else {
			panel.AttachTo(c.Resolve(w.rootHandle), ui.AnchorTop, ui.AnchorTop).Margin(theme.TitleBarHeight+theme.Space8, 0, 0, 0)
		}
		if !showFilter {
			panel.Focusable().FocusRing(false).AutoFocus()
		}
		theme.ShadowPopover.On(panel, p)
		panel.Children(func() {
			if showFilter {
				ui.Row(c).Height(theme.OmniInputHeight).Padding(0, theme.Space12).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.Search).FontSize(theme.IconSize).TextColor(p.Text3).Shrink(0)
					ph := locales.GitRepoFilterPlaceholder()
					in := ui.TextInputBase(c.Key("repo-filter-input"), &rp.text).Bind(&rp.input).Grow(1).MinWidth(0).
						FontSize(theme.FontBody).TextColor(p.Text).Placeholder(ph).PlaceholderColor(p.Text3).
						Label(ph).AutoFocus()
					in.OnShortcut(0, ui.KeyDown, func() { move(1) }).
						OnShortcut(0, ui.KeyUp, func() { move(-1) }).
						OnSubmit(confirm)
				})
				ui.Box(c).Height(theme.Hairline).Background(p.Line)
			}
			if len(items) == 0 {
				ui.Text(c, locales.GitRepoNoMatch()).FontSize(theme.FontUI).TextColor(p.Text3).
					Padding(theme.Space10, theme.Space14)
			} else {
				list := ui.List(c.Key("git-repo-list"), &rp.list, len(items)).
					ItemKey(func(i int) any { return items[i].repo.Rel + "\x00" + items[i].repo.Root }).
					MaxHeight(theme.BranchListMax).
					Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
					Label(locales.GitSwitchRepo())
				if showFilter {
					list.KeepFocus()
				}
				list.Rows(func(row ui.ListRow) {
					w.repoPickerRow(row, p, items[row.Index], showFilter)
				})
			}
			if w.git.discovery.Truncated {
				ui.Box(c).Height(theme.Hairline).Background(p.Line)
				ui.Row(c).Padding(theme.Space6, theme.Space12).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.Info).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
					ui.Text(c, locales.GitRepoTruncatedHint(len(w.git.discovery.Repos))).
						FontSize(theme.FontCaption).TextColor(p.Text3).Grow(1).MinWidth(0)
				})
			}
		})
		switch {
		case panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape):
			rp.open = false
		case !showFilter && panel.OverlayShortcut(0, ui.KeyDown):
			move(1)
		case !showFilter && panel.OverlayShortcut(0, ui.KeyUp):
			move(-1)
		case !showFilter && panel.OverlayShortcut(0, ui.KeyEnter):
			confirm()
		}
	})
}

func (w *Workbench) repoPickerRow(row ui.ListRow, p *theme.Palette, it repoPickerItem, keepFocus bool) {
	c := row.Context
	g := &w.git
	r := it.repo
	name := repoDisplayName(r)
	rel := repoRelLabel(r)
	current := g.isCurrentRepo(r)
	selected := row.Index == w.repoPicker.sel
	indent := float32(min(it.depth, repoPickerMaxIndentDepth)) * theme.TreeIndent

	label := name
	if rel != "" {
		label += " " + rel
	}
	b := ui.ButtonBase(c.Key("repo-row")).FillWidth().Height(theme.OmniRowHeight).
		Justify(ui.Start).AlignItems(ui.Center).
		Padding(0, theme.Space10, 0, theme.Space10+indent).Gap(theme.Space6).
		Radius(theme.RadiusM).FontSize(theme.FontUI).TextColor(p.Text).
		FocusRing(false).Cursor(ui.CursorPointer).Selected(selected).Label(label)
	if keepFocus {
		b.KeepFocus()
	}
	if row.Hovered() || b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
	}
	textColor, iconColor, relColor := p.Text, p.Text3, p.Text3
	switch {
	case !r.Initialized:
		textColor, iconColor = p.Text3, p.Text3
	case selected:
		b.Background(p.Select)
		textColor, iconColor = p.AccentText, p.AccentText
	case current:
		iconColor = p.AccentText
	}
	if !r.Initialized && selected {
		b.Background(p.Select)
	}
	b.Children(func() {
		ui.Icon(c, repoIcon(r)).FontSize(theme.IconSize).TextColor(iconColor).Shrink(0)
		nameEl := ui.RichText(c, highlight(name, it.nameHL, p)...).TextColor(textColor).SingleLine().MinWidth(0)
		if current {
			nameEl.FontWeight(theme.WeightSemibold)
		}
		if rel != "" {
			nameEl.Shrink(1)
			ui.RichText(c, highlight(rel, it.relHL, p)...).FontSize(theme.FontCaption).TextColor(relColor).
				SingleLine().MinWidth(0).Shrink(2)
		} else {
			nameEl.Shrink(1)
		}
		ui.Spacer(c)
		if !r.Initialized {
			ui.Text(c, locales.GitRepoUninitialized()).FontSize(theme.FontCaption).TextColor(p.Text3).
				SingleLine().Shrink(0)
			return
		}
		if r.NeedsConsent {
			ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0).
				Tooltip(locales.GitRepoExternalMetadataTip())
		}
		rs := g.openRepoForTarget(r)
		if rs == nil && current && g.repo != nil {
			rs = g.repoState
		}
		if rs != nil && rs.repo != nil && rs.loaded {
			branch := branchDisplayLabel(rs.status)
			branchColor := p.Text2
			if selected {
				branchColor = p.AccentText
			}
			if branch != "" {
				ui.Icon(c, icons.Branch).FontSize(theme.IconSmall).TextColor(branchColor).Shrink(0)
				ui.Text(c, branch).FontSize(theme.FontCaption).TextColor(branchColor).
					SingleLine().MaxWidth(theme.GitRefMaxWidth).Shrink(0)
			}
			n := len(rs.status.Files)
			countColor := p.Text3
			if n > 0 {
				countColor = branchColor
			}
			ui.Row(c).MinWidth(theme.CountHeight).Height(theme.CountHeight).Padding(0, theme.Space5).
				Center().Radius(theme.RadiusFull).Background(p.Hover).Shrink(0).
				Label(locales.GitChanges(n)).Children(func() {
				ui.Text(c, strconv.Itoa(n)).FontSize(theme.FontCount).FontWeight(theme.WeightSemibold).
					TextColor(countColor).SingleLine()
			})
		}
	})
	b.OnClick(func() { w.chooseRepoEntry(r) })
}

func (w *Workbench) repoBranchEntryLabel(branch string) string {
	return w.repoBranchEntryLabelFor(w.git.repoState, branch)
}

func (w *Workbench) repoBranchEntryLabelFor(rs *repoState, branch string) string {
	g := &w.git
	if !g.hasMultipleRepos() {
		return branch
	}
	repoName := ""
	if rs != nil {
		repoName = rs.displayName()
	}
	if repoName == "" && (rs == nil || rs == g.repoState) {
		repoName = g.activeRepoName()
	}
	if repoName == "" {
		return branch
	}
	if branch == "" {
		return repoName
	}
	return locales.GitRepoBranchLabel(repoName, branch)
}

// activeEditorRepo returns the open repository owning the active editor tab,
// or nil when no editor tab is active or its file is outside all open repos.
func (w *Workbench) activeEditorRepo() *repoState {
	t := w.activeTab()
	if t == nil {
		return nil
	}
	g := &w.git
	switch t.kind {
	case kindRevision:
		if t.revision != nil && g.repoValid(t.revision.repo, t.revision.repoGen) {
			return t.revision.repo
		}
		return nil
	case kindSelectionHistory:
		if t.selectionHistory != nil && g.repoValid(t.selectionHistory.repo, t.selectionHistory.repoGen) {
			return t.selectionHistory.repo
		}
		return nil
	case kindDiff:
		if t.diff != nil {
			if t.diff.repo != nil && g.repoValid(t.diff.repo, t.diff.repoGen) {
				return t.diff.repo
			}
			if t.diff.comparison != nil && t.diff.comparison.repo != nil && g.repoValid(t.diff.comparison.repo, t.diff.comparison.repoGen) {
				return t.diff.comparison.repo
			}
			if t.diff.file != "" {
				return g.repoFor(t.diff.file)
			}
		}
		return nil
	case kindMerge:
		if t.merge != nil {
			if t.merge.repo != nil && g.repoValid(t.merge.repo, t.merge.gen) {
				return t.merge.repo
			}
			if t.merge.file != "" {
				return g.repoFor(t.merge.file)
			}
		}
		return nil
	}
	if file := t.file(); file != "" {
		return g.repoFor(file)
	}
	return nil
}

// statusRepo returns the repository displayed in the status bar and title bar
// branch entries: the active editor file's repository, falling back to the
// Git panel's active repository.
func (w *Workbench) statusRepo() *repoState {
	if rs := w.activeEditorRepo(); rs != nil {
		return rs
	}
	return w.git.repoState
}

func (w *Workbench) cancelFollowRepoTimer() {
	g := &w.git
	g.followGen++
	if g.followTimer != nil {
		g.followTimer.Stop()
		g.followTimer = nil
	}
}

func (w *Workbench) setGitRepoPinned(pinned bool) {
	w.git.repoPinned = pinned
	if pinned {
		w.cancelFollowRepoTimer()
	}
}

func (w *Workbench) toggleGitRepoPinned() {
	if w.git.repoPinned {
		w.setGitRepoPinned(false)
		w.scheduleFollowActiveEditorRepo()
		return
	}
	w.setGitRepoPinned(true)
}

// noteActiveEditorChanged records changes to the active editor tab, group, or
// file path and schedules a debounced Git panel repository switch when needed.
func (w *Workbench) noteActiveEditorChanged() {
	if r := w.lsp.rename; r != nil && r.tab != w.activeTab() {
		w.cancelSymbolRename()
	}
	w.syncVimActivity()
	g := &w.git
	t := w.activeTab()
	tabID := 0
	path := ""
	if t != nil {
		tabID = t.id
		path = t.file()
		if path == "" {
			path = t.path
		}
	}
	if g.followObserved && g.followTabID == tabID && g.followGroup == w.activeGroup && g.followPath == path {
		return
	}
	g.followObserved = true
	g.followTabID = tabID
	g.followGroup = w.activeGroup
	g.followPath = path
	w.scheduleFollowActiveEditorRepo()
}

func (w *Workbench) scheduleFollowActiveEditorRepo() {
	g := &w.git
	if w.shutDown || g.repoPinned || !g.isMultiRepoOpen() {
		w.cancelFollowRepoTimer()
		return
	}
	targetRS := w.activeEditorRepo()
	if targetRS == nil || targetRS.closed || targetRS.repo == nil || targetRS == g.repoState {
		w.cancelFollowRepoTimer()
		return
	}
	if g.followTimer != nil {
		g.followTimer.Stop()
		g.followTimer = nil
	}
	g.followGen++
	gen := g.followGen
	delay := g.followDelay
	if delay <= 0 {
		delay = gitFollowRepoDebounce
	}
	after := g.followAfterFunc
	if after == nil {
		after = time.AfterFunc
	}
	g.followTimer = after(delay, func() {
		w.updateLive(func() {
			if gen != w.git.followGen {
				return
			}
			w.git.followTimer = nil
			w.followActiveEditorRepo()
		})
	})
}

// followActiveEditorRepo switches the Git panel's active repository to the
// repository owning the active editor tab when unpinned and multiple
// repositories are open.
func (w *Workbench) followActiveEditorRepo() {
	g := &w.git
	if w.shutDown || g.repoPinned || !g.isMultiRepoOpen() {
		return
	}
	targetRS := w.activeEditorRepo()
	if targetRS == nil || targetRS.closed || targetRS.repo == nil || targetRS == g.repoState {
		return
	}
	if w.form != nil && w.form.running {
		return
	}
	target := targetRS.target
	if target.Root == "" {
		target = gitx.DiscoveredRepo{
			Root:        targetRS.repo.Root(),
			Rel:         targetRS.discoveryRel(),
			Initialized: true,
		}
	}
	g.savedRepo = target.Rel
	if len(g.log.repoFilter) == 0 {
		resetRepoGitLogFilters(&g.log.state)
	}
	w.openDiscoveredRepo(target, false)
}
