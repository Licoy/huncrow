package app

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitmulti"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type gitMultiPushRow struct {
	key         string
	repo        *repoState
	repoGen     uint64
	name        string
	parentIdx   int
	subPath     string
	depth       int
	source      string
	sourceLabel string
	branch      string
	isCommit    bool
	noCommits   bool

	checked     bool
	userToggled bool

	remotes     []string
	noRemotes   bool
	hasUpstream bool
	remote      string
	target      string

	preview    gitx.PushPreview
	previewFor gitx.RemoteOptions
	previewOK  bool
	loading    bool
	err        string
	previewGen uint64

	needsChild []string
	unpushed   []string

	input         ui.Handle
	focus         bool
	targetMissing bool

	commitsList   ui.ListState
	filesList     ui.ListState
	hash          string
	detail        gitx.CommitDetail
	detailLoading bool
	detailErr     string
	detailGen     uint64
}

type gitMultiPushForm struct {
	form       *formDialog
	rows       []*gitMultiPushRow
	prechecked map[*repoState]bool
	expanded   int

	tags     string
	force    bool
	upstream bool
	loading  bool
}

func parseTagsMode(tags string) gitx.TagsMode {
	switch tags {
	case "follow":
		return gitx.TagsFollow
	case "all":
		return gitx.TagsAll
	default:
		return gitx.TagsNone
	}
}

func (s *gitMultiPushForm) tagsMode() gitx.TagsMode {
	return parseTagsMode(s.tags)
}

func (r *gitMultiPushRow) blockedReason() string {
	if r.repo == nil || r.repo.closed || r.repo.repo == nil {
		return locales.GitNotRepoTitle()
	}
	if r.repo.integrationBlocked() {
		return locales.GitOperationInProgress()
	}
	if r.repo.writeBlocked() {
		return locales.GitSubmoduleWriteInProgress()
	}
	return ""
}

func (r *gitMultiPushRow) previewOptions() gitx.RemoteOptions {
	return gitx.RemoteOptions{
		Remote: r.remote,
		Source: r.source,
		Branch: strings.TrimSpace(r.target),
	}
}

func (r *gitMultiPushRow) pushOptions(tags gitx.TagsMode, force, setUpstream bool) gitx.RemoteOptions {
	return gitx.RemoteOptions{
		Remote:      r.remote,
		Source:      r.source,
		Branch:      strings.TrimSpace(r.target),
		Force:       force,
		TagsMode:    tags,
		SetUpstream: setUpstream && !r.isCommit,
	}
}

func (r *gitMultiPushRow) canCheck(tags gitx.TagsMode) bool {
	if r == nil || r.loading || r.noRemotes || !r.previewOK || r.err != "" {
		return false
	}
	if r.blockedReason() != "" || len(r.unpushed) > 0 {
		return false
	}
	opts := r.previewOptions()
	if opts.Remote == "" || opts.Branch == "" {
		return false
	}
	if opts.Remote != r.previewFor.Remote || opts.Branch != r.previewFor.Branch {
		return false
	}
	return len(r.preview.Commits) > 0 || tags != gitx.TagsNone
}

func (r *gitMultiPushRow) disabledCheckTip(tags gitx.TagsMode) string {
	if len(r.unpushed) > 0 {
		return locales.GitMultiPushSubmoduleUnpushed(strings.Join(r.unpushed, ", "))
	}
	if reason := r.blockedReason(); reason != "" {
		return reason
	}
	if r.noRemotes {
		return locales.GitNoRemotes()
	}
	if r.err != "" {
		return r.err
	}
	if r.isCommit && strings.TrimSpace(r.target) == "" {
		return locales.GitFieldRequired()
	}
	if r.previewOK && len(r.preview.Commits) == 0 && tags == gitx.TagsNone {
		return locales.GitPushNoCommits()
	}
	return ""
}

func (s *gitMultiPushForm) childRowIndex(parentIdx int, subPath string) int {
	for i, row := range s.rows {
		if row.parentIdx == parentIdx && row.subPath == subPath {
			return i
		}
	}
	return -1
}

// missingRequiredChildren returns the submodule paths and row indices that
// rowIdx needs pushed together, which are not currently checked.
func (s *gitMultiPushForm) missingRequiredChildren(rowIdx int) (indices []int, paths []string) {
	if rowIdx < 0 || rowIdx >= len(s.rows) {
		return nil, nil
	}
	row := s.rows[rowIdx]
	for _, path := range row.needsChild {
		childIdx := s.childRowIndex(rowIdx, path)
		if childIdx < 0 || !s.rows[childIdx].checked {
			indices = append(indices, childIdx)
			paths = append(paths, path)
		}
	}
	return indices, paths
}

// canCheckRequiredChildren reports whether all missing required children of
// rowIdx exist in the dialog and can currently be checked.
func (s *gitMultiPushForm) canCheckRequiredChildren(rowIdx int) bool {
	indices, _ := s.missingRequiredChildren(rowIdx)
	if len(indices) == 0 {
		return false
	}
	tags := s.tagsMode()
	visited := make(map[int]bool)
	var ok func(idx int) bool
	ok = func(idx int) bool {
		if idx < 0 || idx >= len(s.rows) {
			return false
		}
		if visited[idx] {
			return true
		}
		visited[idx] = true
		if !s.rows[idx].checked && !s.rows[idx].canCheck(tags) {
			return false
		}
		subIdx, _ := s.missingRequiredChildren(idx)
		for _, sub := range subIdx {
			if !ok(sub) {
				return false
			}
		}
		return true
	}
	for _, idx := range indices {
		if !ok(idx) {
			return false
		}
	}
	return true
}

// checkRequiredChildren checks all missing required child rows (recursively)
// that are currently checkable.
func (s *gitMultiPushForm) checkRequiredChildren(rowIdx int) {
	tags := s.tagsMode()
	visited := make(map[int]bool)
	var mark func(idx int)
	mark = func(idx int) {
		if idx < 0 || idx >= len(s.rows) || visited[idx] {
			return
		}
		visited[idx] = true
		childIndices, _ := s.missingRequiredChildren(idx)
		for _, childIdx := range childIndices {
			if childIdx < 0 || childIdx >= len(s.rows) {
				continue
			}
			child := s.rows[childIdx]
			if child.canCheck(tags) {
				child.checked = true
				child.userToggled = true
				mark(childIdx)
			}
		}
	}
	mark(rowIdx)
}

func (s *gitMultiPushForm) normalizeChecks() {
	tags := s.tagsMode()
	for _, row := range s.rows {
		if row.checked && !row.canCheck(tags) {
			row.checked = false
		}
	}
}

func (s *gitMultiPushForm) checkedIndices() []int {
	var out []int
	for i, row := range s.rows {
		if row.checked {
			out = append(out, i)
		}
	}
	return out
}

func (s *gitMultiPushForm) canPush() bool {
	if s == nil || s.loading {
		return false
	}
	tags := s.tagsMode()
	checked := 0
	for i, row := range s.rows {
		if !row.checked {
			continue
		}
		if !row.canCheck(tags) {
			return false
		}
		if _, missing := s.missingRequiredChildren(i); len(missing) > 0 {
			return false
		}
		checked++
	}
	return checked > 0
}

func (s *gitMultiPushForm) hasNonDetachedRow() bool {
	for _, row := range s.rows {
		if !row.isCommit {
			return true
		}
	}
	return false
}

// submoduleParentRoot resolves the registering parent repository's root path
// for a submodule repoState, consulting rs.target and discovery metadata.
func submoduleParentRoot(rs *repoState, discovered []gitx.DiscoveredRepo) (isSubmodule bool, parentRoot string) {
	if rs == nil {
		return false, ""
	}
	if rs.target.Kind == gitx.RepoSubmodule {
		isSubmodule = true
		parentRoot = rs.target.Parent
	}
	root := repoRootPath(rs)
	style := rs.pathStyle()
	if (!isSubmodule || parentRoot == "") && root != "" {
		for _, d := range discovered {
			if d.Kind == gitx.RepoSubmodule && style.Equal(d.Root, root) {
				isSubmodule = true
				if parentRoot == "" {
					parentRoot = d.Parent
				}
				break
			}
		}
	}
	return isSubmodule, parentRoot
}

// submodulePathInParent computes the slash-separated path of child inside parent.
func submodulePathInParent(parent, child *repoState) (string, bool) {
	if parent == nil || child == nil {
		return "", false
	}
	style := parent.pathStyle()
	parentRoot := repoRootPath(parent)
	childRoot := repoRootPath(child)
	if parentRoot != "" && childRoot != "" {
		if rel, ok := relWithinWithStyle(style, parentRoot, childRoot); ok && rel != "" && rel != "." {
			return rel, true
		}
	}
	if parent.repo != nil && childRoot != "" {
		if rel, err := parent.repo.Rel(childRoot); err == nil && rel != "" && rel != "." {
			return rel, true
		}
	}
	if child.target.Rel != "" && child.target.Rel != "." {
		if parent.target.Rel == "" || parent.target.Rel == "." {
			if parent.sub == "" || parent.sub == "." {
				return child.target.Rel, true
			}
			return parent.sub + "/" + child.target.Rel, true
		}
		if rest, ok := cutRelPrefixWithStyle(style, child.target.Rel, parent.target.Rel); ok && rest != "" && rest != "." {
			return rest, true
		}
	}
	return "", false
}

// buildMultiPushRows constructs ordered push rows for open, loaded repositories,
// placing submodules immediately after their parent with computed Parent indices,
// submodule paths, and indentation depth.
func buildMultiPushRows(repos []*repoState, discovered []gitx.DiscoveredRepo) []*gitMultiPushRow {
	var valid []*repoState
	for _, rs := range repos {
		if rs == nil || rs.closed || rs.repo == nil || !rs.loaded {
			continue
		}
		valid = append(valid, rs)
	}
	if len(valid) == 0 {
		return nil
	}
	n := len(valid)
	roots := make([]string, n)
	for i, rs := range valid {
		roots[i] = repoRootPath(rs)
	}
	parentOf := make([]int, n)
	subPathOf := make([]string, n)
	childrenOf := make([][]int, n)
	for i := range valid {
		parentOf[i] = -1
	}
	for i, rs := range valid {
		isSub, parentRoot := submoduleParentRoot(rs, discovered)
		if !isSub {
			continue
		}
		pIdx := -1
		style := rs.pathStyle()
		if parentRoot != "" {
			for j := range valid {
				if i != j && roots[j] != "" && style.Equal(roots[j], parentRoot) {
					pIdx = j
					break
				}
			}
		} else if roots[i] != "" {
			bestLen := -1
			for j := range valid {
				if i == j || roots[j] == "" {
					continue
				}
				if rel, ok := relWithinWithStyle(style, roots[j], roots[i]); ok && rel != "." && len(roots[j]) > bestLen {
					pIdx = j
					bestLen = len(roots[j])
				}
			}
		}
		if pIdx < 0 {
			continue
		}
		subPath, ok := submodulePathInParent(valid[pIdx], rs)
		if !ok {
			continue
		}
		parentOf[i] = pIdx
		subPathOf[i] = subPath
		childrenOf[pIdx] = append(childrenOf[pIdx], i)
	}

	type orderedNode struct {
		origIdx int
		depth   int
	}
	visited := make([]bool, n)
	order := make([]orderedNode, 0, n)
	var walk func(idx, depth int)
	walk = func(idx, depth int) {
		if visited[idx] {
			return
		}
		visited[idx] = true
		order = append(order, orderedNode{origIdx: idx, depth: depth})
		for _, child := range childrenOf[idx] {
			walk(child, depth+1)
		}
	}
	for i := range valid {
		if parentOf[i] == -1 {
			walk(i, 0)
		}
	}
	for i := range valid {
		if !visited[i] {
			walk(i, 0)
		}
	}

	newIndex := make([]int, n)
	for pos, node := range order {
		newIndex[node.origIdx] = pos
	}

	rows := make([]*gitMultiPushRow, len(order))
	for pos, node := range order {
		orig := node.origIdx
		rs := valid[orig]
		pIdx := -1
		subPath := ""
		if parentOf[orig] >= 0 {
			pIdx = newIndex[parentOf[orig]]
			subPath = subPathOf[orig]
		}
		row := newMultiPushRow(rs, pos, pIdx, subPath, node.depth)
		rows[pos] = row
	}
	return rows
}

func newMultiPushRow(rs *repoState, idx, parentIdx int, subPath string, depth int) *gitMultiPushRow {
	key := rs.key()
	if key == "" {
		key = rs.displayName()
	}
	if key == "" {
		key = "repo-" + strconv.Itoa(idx)
	}
	name := rs.displayName()
	isCommit := rs.status.Detached
	branch := rs.status.Branch
	source := "refs/heads/" + branch
	sourceLabel := branch
	noCommits := false
	if isCommit {
		source = rs.status.Head
		sourceLabel = rs.status.Head[:min(7, len(rs.status.Head))]
		if source == "" {
			noCommits = true
		}
	} else if branch == "" || rs.status.Head == "" {
		noCommits = true
	}
	return &gitMultiPushRow{
		key:         key,
		repo:        rs,
		repoGen:     rs.gen,
		name:        name,
		parentIdx:   parentIdx,
		subPath:     subPath,
		depth:       depth,
		source:      source,
		sourceLabel: sourceLabel,
		branch:      branch,
		isCommit:    isCommit,
		noCommits:   noCommits,
		loading:     true,
	}
}

func (s *gitMultiPushForm) applyInitialPreviews(previews []gitmulti.PushPreviewResult) {
	s.loading = false
	tags := s.tagsMode()
	for i, row := range s.rows {
		if i >= len(previews) {
			row.loading = false
			continue
		}
		res := previews[i]
		row.loading = false
		row.needsChild = slices.Clone(res.NeedsChild)
		row.unpushed = slices.Clone(res.Unpushed)
		switch {
		case row.noRemotes:
			row.previewOK = false
			row.preview = gitx.PushPreview{}
			row.err = ""
		case row.noCommits:
			row.previewOK = true
			row.preview = gitx.PushPreview{}
			row.err = ""
		case row.isCommit && strings.TrimSpace(row.target) == "":
			row.previewOK = false
			row.preview = gitx.PushPreview{}
			row.err = ""
		case res.Err != nil:
			if errors.Is(res.Err, gitx.ErrNoCommits) {
				row.noCommits = true
				row.previewOK = true
				row.preview = gitx.PushPreview{}
				row.err = ""
			} else {
				row.previewOK = false
				row.preview = gitx.PushPreview{}
				row.err = gitMessage(res.Err)
			}
		default:
			row.previewOK = true
			row.preview = res.Preview
			row.err = ""
		}
	}
	// If a submodule has no configured remote, it cannot be pushed in this
	// batch; move its path from the parent's NeedsChild into Unpushed.
	for _, row := range s.rows {
		if row.parentIdx < 0 || !row.noRemotes {
			continue
		}
		parent := s.rows[row.parentIdx]
		if idx := slices.Index(parent.needsChild, row.subPath); idx >= 0 {
			parent.needsChild = slices.Delete(parent.needsChild, idx, idx+1)
			if !slices.Contains(parent.unpushed, row.subPath) {
				parent.unpushed = append(parent.unpushed, row.subPath)
			}
		}
	}
	for _, row := range s.rows {
		if row.userToggled {
			if row.checked && !row.canCheck(tags) {
				row.checked = false
			}
			continue
		}
		if s.prechecked != nil {
			row.checked = s.prechecked[row.repo] && row.canCheck(tags)
		} else {
			row.checked = len(row.preview.Commits) > 0 && row.canCheck(tags)
		}
	}
}

func (s *gitMultiPushForm) applySingleRowPreview(idx int, preview gitx.PushPreview, err error, needsChild, unpushed []string, updateSubmoduleMeta bool) {
	if idx < 0 || idx >= len(s.rows) {
		return
	}
	row := s.rows[idx]
	row.loading = false
	if updateSubmoduleMeta {
		row.needsChild = slices.Clone(needsChild)
		row.unpushed = slices.Clone(unpushed)
	}
	switch {
	case row.noRemotes:
		row.previewOK = false
		row.preview = gitx.PushPreview{}
		row.err = ""
	case errors.Is(err, gitx.ErrNoCommits):
		row.noCommits = true
		row.previewOK = true
		row.preview = gitx.PushPreview{}
		row.err = ""
	case err != nil:
		row.previewOK = false
		row.preview = gitx.PushPreview{}
		row.err = gitMessage(err)
	default:
		row.previewOK = true
		row.preview = preview
		row.err = ""
	}
	tags := s.tagsMode()
	if !row.canCheck(tags) {
		row.checked = false
	} else if !row.userToggled {
		if s.prechecked != nil {
			row.checked = s.prechecked[row.repo]
		} else {
			row.checked = len(row.preview.Commits) > 0
		}
	}
}

func (w *Workbench) openMultiPushForm(precheckRepos []*repoState) {
	eligible := w.git.multiPushEligibleRepos()
	if len(eligible) < 2 {
		if len(precheckRepos) == 1 && precheckRepos[0] != nil {
			w.openPushFormFor(precheckRepos[0], "", false)
		} else {
			w.openPushFormFor(w.git.repoState, "", false)
		}
		return
	}
	rows := buildMultiPushRows(eligible, w.git.discovery.Repos)
	if len(rows) < 2 {
		w.openPushFormFor(w.git.repoState, "", false)
		return
	}
	var prechecked map[*repoState]bool
	if precheckRepos != nil {
		prechecked = make(map[*repoState]bool, len(precheckRepos))
		for _, rs := range precheckRepos {
			if rs != nil {
				prechecked[rs] = true
			}
		}
	}
	s := &gitMultiPushForm{
		rows:       rows,
		prechecked: prechecked,
		expanded:   -1,
		tags:       "none",
		loading:    true,
	}
	d := &formDialog{
		id:        "multi-push-dialog",
		title:     locales.GitPushTitle(),
		primary:   locales.GitPush(),
		wide:      true,
		disabled:  true,
		modSubmit: true,
		submitKey: "push-confirm",
	}
	s.form = d
	for _, row := range rows {
		r := row
		d.rules = append(d.rules, formRule{&r.target, func() string {
			if (r.checked || r.targetMissing) && len(r.remotes) != 0 && strings.TrimSpace(r.target) == "" {
				return locales.GitFieldRequired()
			}
			return ""
		}})
	}
	d.available = func() bool {
		for _, r := range s.rows {
			if w.git.repoValid(r.repo, r.repoGen) {
				return true
			}
		}
		return false
	}
	d.body = func(c *ui.Context, p *theme.Palette, _ *formDialog) {
		w.multiPushFormBody(c, p, s)
		d.disabled = !s.canPush()
	}
	d.submit = func() { w.confirmMultiGitPush(s) }
	d.cancel = func() {
		if w.git.multiPush == s {
			w.git.multiPush = nil
		}
	}
	w.git.multiPush = s
	w.showForm(d)
	w.prepareMultiGitPush(s)
}

type multiPushPrepareEntry struct {
	repo      *gitx.Repo
	repoCtx   context.Context
	name      string
	source    string
	branch    string
	isCommit  bool
	noCommits bool
	parentIdx int
	subPath   string
	edited    bool
	target    string
	remote    string
}

type multiPushPreparedRow struct {
	remotes     []string
	noRemotes   bool
	hasUpstream bool
	remote      string
	target      string
	refsErr     error
}

func (w *Workbench) prepareMultiGitPush(s *gitMultiPushForm) {
	s.form.generation++
	formGen := s.form.generation
	s.loading = true
	entries := make([]multiPushPrepareEntry, len(s.rows))
	for i, row := range s.rows {
		row.loading = true
		row.previewGen++
		entries[i] = multiPushPrepareEntry{
			repo:      row.repo.repo,
			repoCtx:   row.repo.ctx,
			name:      row.name,
			source:    row.source,
			branch:    row.branch,
			isCommit:  row.isCommit,
			noCommits: row.noCommits,
			parentIdx: row.parentIdx,
			subPath:   row.subPath,
			edited:    s.form.edited[&row.target],
			target:    row.target,
			remote:    row.remote,
		}
	}
	parentCtx := w.trust.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	go func() {
		prepared := make([]multiPushPreparedRow, len(entries))
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for i, e := range entries {
			wg.Go(func() {
				if e.repo == nil {
					prepared[i].refsErr = gitmulti.ErrNoRepo
					return
				}
				ctx := e.repoCtx
				if ctx == nil {
					ctx = parentCtx
				}
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					prepared[i].refsErr = ctx.Err()
					return
				}
				remotes, err := e.repo.Remotes(ctx)
				if err != nil {
					prepared[i].refsErr = err
					return
				}
				if len(remotes) == 0 {
					prepared[i].noRemotes = true
					return
				}
				branches, err := e.repo.Branches(ctx)
				if err != nil {
					prepared[i].refsErr = err
					return
				}
				names := make([]string, len(remotes))
				for j, r := range remotes {
					names[j] = r.Name
				}
				upstream := ""
				for _, b := range branches {
					if !b.Remote && b.Name == e.branch {
						upstream = b.Upstream
						break
					}
				}
				remote, target := pushDestination(e.source, upstream, e.isCommit, remotes)
				if e.remote != "" && slices.Contains(names, e.remote) {
					remote = e.remote
				}
				if e.edited {
					target = e.target
				}
				prepared[i] = multiPushPreparedRow{
					remotes:     names,
					hasUpstream: upstream != "",
					remote:      remote,
					target:      target,
				}
			})
		}
		wg.Wait()

		targets := make([]gitmulti.PushTarget, len(entries))
		for i, e := range entries {
			targets[i] = gitmulti.PushTarget{
				Target: gitmulti.Target{Repo: e.repo, Name: e.name},
				Options: gitx.RemoteOptions{
					Remote: prepared[i].remote,
					Source: e.source,
					Branch: strings.TrimSpace(prepared[i].target),
				},
				Parent: e.parentIdx,
				Path:   e.subPath,
			}
		}
		previews := gitmulti.PushPreviewAll(parentCtx, targets, gitHistoryPageSize)
		w.update(func() {
			if w.form != s.form || !s.form.open || s.form.generation != formGen {
				return
			}
			for i, row := range s.rows {
				if !w.git.repoValid(row.repo, row.repoGen) {
					row.loading = false
					continue
				}
				prep := prepared[i]
				if prep.refsErr != nil {
					row.loading = false
					row.previewOK = false
					row.err = gitMessage(prep.refsErr)
					previews[i].Err = prep.refsErr
					continue
				}
				row.remotes = prep.remotes
				row.noRemotes = prep.noRemotes
				row.hasUpstream = prep.hasUpstream
				row.remote = prep.remote
				if !s.form.edited[&row.target] {
					row.target = prep.target
				}
				row.previewFor = row.previewOptions()
			}
			s.applyInitialPreviews(previews)
		})
	}()
}

func (s *gitMultiPushForm) hasSubmoduleRelation(idx int) bool {
	if idx < 0 || idx >= len(s.rows) {
		return false
	}
	if s.rows[idx].parentIdx >= 0 {
		return true
	}
	for _, row := range s.rows {
		if row.parentIdx == idx {
			return true
		}
	}
	return false
}

// submoduleFamily returns the row indices belonging to the connected submodule
// tree containing idx, preserving dialog order.
func (s *gitMultiPushForm) submoduleFamily(idx int) []int {
	root := idx
	seen := map[int]bool{root: true}
	for s.rows[root].parentIdx >= 0 && !seen[s.rows[root].parentIdx] {
		root = s.rows[root].parentIdx
		seen[root] = true
	}
	inFamily := map[int]bool{root: true}
	changed := true
	for changed {
		changed = false
		for i, row := range s.rows {
			if !inFamily[i] && row.parentIdx >= 0 && inFamily[row.parentIdx] {
				inFamily[i] = true
				changed = true
			}
		}
	}
	var out []int
	for i := range s.rows {
		if inFamily[i] {
			out = append(out, i)
		}
	}
	return out
}

func (w *Workbench) refreshMultiPushRowPreview(s *gitMultiPushForm, idx int) {
	if idx < 0 || idx >= len(s.rows) {
		return
	}
	row := s.rows[idx]
	if !w.git.repoValid(row.repo, row.repoGen) || row.repo.repo == nil {
		return
	}
	row.previewGen++
	rowGen := row.previewGen
	formGen := s.form.generation

	opts := row.previewOptions()
	row.previewFor = opts
	row.previewOK = false
	row.preview = gitx.PushPreview{}
	row.err = ""
	row.hash = ""
	row.detail = gitx.CommitDetail{}
	row.detailErr = ""
	row.detailLoading = false
	row.targetMissing = opts.Branch == "" && len(row.remotes) > 0

	if row.noRemotes || opts.Remote == "" || opts.Branch == "" {
		row.loading = false
		row.checked = false
		if s.hasSubmoduleRelation(idx) {
			w.refreshMultiPushSubmoduleFamily(s, idx, formGen, rowGen, false)
		}
		return
	}
	row.loading = true
	if s.hasSubmoduleRelation(idx) {
		w.refreshMultiPushSubmoduleFamily(s, idx, formGen, rowGen, true)
		return
	}
	repo, ctx, repoGen := row.repo.repo, row.repo.ctx, row.repoGen
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		preview, err := repo.PushPreview(ctx, opts, gitHistoryPageSize)
		w.update(func() {
			if w.form != s.form || !s.form.open || s.form.generation != formGen ||
				row.previewGen != rowGen || !w.git.repoValid(row.repo, repoGen) {
				return
			}
			s.applySingleRowPreview(idx, preview, err, nil, nil, false)
			if s.expanded == idx && row.previewOK && len(row.preview.Commits) > 0 {
				w.selectMultiPushCommit(s, idx, row.preview.Commits[0].Hash)
			}
		})
	}()
}

func (w *Workbench) refreshMultiPushSubmoduleFamily(s *gitMultiPushForm, editedIdx int, formGen, rowGen uint64, applyEditedPreview bool) {
	family := s.submoduleFamily(editedIdx)
	posOf := make(map[int]int, len(family))
	for pos, rIdx := range family {
		posOf[rIdx] = pos
	}
	targets := make([]gitmulti.PushTarget, len(family))
	for pos, rIdx := range family {
		r := s.rows[rIdx]
		p := -1
		if r.parentIdx >= 0 {
			if mapped, ok := posOf[r.parentIdx]; ok {
				p = mapped
			}
		}
		targets[pos] = gitmulti.PushTarget{
			Target:  gitmulti.Target{Repo: r.repo.repo, Name: r.name},
			Options: r.previewOptions(),
			Parent:  p,
			Path:    r.subPath,
		}
	}
	parentCtx := w.trust.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	editedRow := s.rows[editedIdx]
	editedRepoGen := editedRow.repoGen
	go func() {
		previews := gitmulti.PushPreviewAll(parentCtx, targets, gitHistoryPageSize)
		w.update(func() {
			if w.form != s.form || !s.form.open || s.form.generation != formGen ||
				editedRow.previewGen != rowGen || !w.git.repoValid(editedRow.repo, editedRepoGen) {
				return
			}
			for pos, rIdx := range family {
				r := s.rows[rIdx]
				res := previews[pos]
				if rIdx == editedIdx && applyEditedPreview {
					s.applySingleRowPreview(rIdx, res.Preview, res.Err, res.NeedsChild, res.Unpushed, true)
					if s.expanded == editedIdx && r.previewOK && len(r.preview.Commits) > 0 {
						w.selectMultiPushCommit(s, editedIdx, r.preview.Commits[0].Hash)
					}
					continue
				}
				// For non-edited relatives, only update submodule constraint metadata.
				if res.Err == nil || len(res.NeedsChild) > 0 || len(res.Unpushed) > 0 {
					r.needsChild = slices.Clone(res.NeedsChild)
					r.unpushed = slices.Clone(res.Unpushed)
					if len(r.unpushed) > 0 {
						r.checked = false
					}
				}
			}
			for _, rIdx := range family {
				r := s.rows[rIdx]
				if r.parentIdx < 0 || !r.noRemotes {
					continue
				}
				parent := s.rows[r.parentIdx]
				if j := slices.Index(parent.needsChild, r.subPath); j >= 0 {
					parent.needsChild = slices.Delete(parent.needsChild, j, j+1)
					if !slices.Contains(parent.unpushed, r.subPath) {
						parent.unpushed = append(parent.unpushed, r.subPath)
					}
					parent.checked = false
				}
			}
		})
	}()
}

func (w *Workbench) selectMultiPushCommit(s *gitMultiPushForm, idx int, hash string) {
	if idx < 0 || idx >= len(s.rows) || hash == "" {
		return
	}
	row := s.rows[idx]
	if !w.git.repoValid(row.repo, row.repoGen) || row.repo.repo == nil {
		return
	}
	row.detailGen++
	dGen := row.detailGen
	formGen := s.form.generation
	row.hash = hash
	row.detail = gitx.CommitDetail{}
	row.detailErr = ""
	row.detailLoading = true
	repo, ctx, repoGen := row.repo.repo, row.repo.ctx, row.repoGen
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		detail, err := repo.CommitDetails(ctx, hash)
		w.update(func() {
			if w.form != s.form || !s.form.open || s.form.generation != formGen ||
				row.detailGen != dGen || row.hash != hash || !w.git.repoValid(row.repo, repoGen) {
				return
			}
			row.detail, row.detailLoading = detail, false
			if err != nil && !errors.Is(err, context.Canceled) {
				row.detailErr = gitMessage(err)
			}
		})
	}()
}

func (w *Workbench) multiPushFormBody(c *ui.Context, p *theme.Palette, s *gitMultiPushForm) {
	d := s.form
	ui.Scroll(c.Key("multi-push-repos")).MaxHeight(theme.GitMultiPushListMax).AlignItems(ui.Stretch).
		Gap(theme.Space6).Padding(0, theme.ScrollbarGutter, 0, 0).Children(func() {
		focusedFirst := false
		for i, row := range s.rows {
			wantFocus := false
			if !focusedFirst && !d.danger && row.canCheck(s.tagsMode()) {
				wantFocus = true
				focusedFirst = true
			}
			w.multiPushRowView(c.Key(row.key), p, s, i, wantFocus)
		}
	})
	ui.Row(c.Key("multi-push-options")).Gap(theme.Space10).AlignItems(ui.Center).Children(func() {
		selectControl(c.Key("push-tags"), p, locales.GitPushTagsLabel(), &s.tags, []string{"none", "follow", "all"},
			func(choice string) string {
				switch choice {
				case "follow":
					return locales.GitPushTagsFollow()
				case "all":
					return locales.GitPushTagsAll()
				default:
					return locales.GitPushTagsNone()
				}
			}, d.running).OnChange(func() { s.normalizeChecks() })
		d.check(c.Key("push-force"), p, locales.GitPushForce(), &s.force, false)
	})
	d.check(c.Key("push-upstream"), p, locales.GitPushSetUpstream(), &s.upstream, !s.hasNonDetachedRow())
	d.danger = s.force
}

func (w *Workbench) multiPushRowView(c *ui.Context, p *theme.Palette, s *gitMultiPushForm, idx int, focusCheck bool) {
	d := s.form
	row := s.rows[idx]
	tags := s.tagsMode()
	checkable := row.canCheck(tags)
	dimmed := !row.loading && !checkable
	indent := float32(min(row.depth, repoPickerMaxIndentDepth)) * theme.TreeIndent

	card := ui.Column(c).Margin(0, 0, 0, indent).Padding(theme.Space8, theme.Space10).Gap(theme.Space6).
		AlignItems(ui.Stretch).Radius(theme.RadiusM).Background(p.Base).Border(theme.Hairline, p.Line)
	card.Children(func() {
		ui.Row(c.Key("header")).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			expanded := s.expanded == idx
			canExpand := !row.loading && row.previewOK && len(row.preview.Commits) > 0
			chevIcon := icons.ChevronRight
			chevLabel := locales.GitMultiPushExpandCommits(row.name)
			if expanded {
				chevIcon = icons.ChevronDown
				chevLabel = locales.GitMultiPushCollapseCommits(row.name)
			}
			IconButton{
				Icon:     chevIcon,
				Label:    chevLabel,
				Size:     Compact,
				Disabled: !canExpand,
			}.Build(c.Key("expand")).OnClick(func() {
				if s.expanded == idx {
					s.expanded = -1
					return
				}
				s.expanded = idx
				if len(row.preview.Commits) > 0 && row.hash == "" {
					w.selectMultiPushCommit(s, idx, row.preview.Commits[0].Hash)
				}
			})

			box := ui.CheckboxBase(c.Key("check"), &row.checked).Row().AlignItems(ui.Center).Label(row.name)
			setButtonDisabled(box, !checkable || d.running)
			if focusCheck && checkable && !d.running {
				box.AutoFocus()
			}
			if !checkable {
				if tip := row.disabledCheckTip(tags); tip != "" {
					box.Tooltip(tip)
				}
			}
			box.Children(func() {
				mark := ui.Box(c).Size(theme.CheckSize, theme.CheckSize).Center().Radius(theme.RadiusS).
					Background(p.Elev).Border(theme.Hairline, p.Line)
				if box.Hovered() && checkable && !d.running {
					mark.Background(p.Hover)
				}
				if row.checked {
					mark.Background(p.Select).BorderColor(p.Accent)
					mark.Children(func() {
						ui.Icon(c, icons.Check).FontSize(theme.IconSmall).TextColor(p.AccentText)
					})
				}
			})
			box.OnClick(func() { row.userToggled = true })

			nameColor, iconColor := p.Text, p.Text2
			if dimmed {
				nameColor, iconColor = p.Text3, p.Text3
			}
			icon := icons.Repo
			if row.repo != nil {
				icon = repoIcon(row.repo.target)
			}
			ui.Icon(c, icon).FontSize(theme.IconSmall).TextColor(iconColor).Shrink(0)
			ui.Text(c, row.name).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).TextColor(nameColor).
				SingleLine().MaxWidth(theme.GitMultiPushNameMax).Shrink(0)

			if row.sourceLabel != "" {
				ui.Text(c, locales.GitPushTo(row.sourceLabel)).FontSize(theme.FontSmall).TextColor(p.Text2).
					SingleLine().MaxWidth(theme.GitMultiPushNameMax).Shrink(1)
			}

			if len(row.remotes) > 0 {
				selectControlWidth(c.Key("remote"), p, theme.GitMultiPushRemoteWidth, locales.GitRemoteLabel(),
					&row.remote, row.remotes, func(v string) string { return v }, d.running).
					Shrink(0).OnChange(func() { w.refreshMultiPushRowPreview(s, idx) })
				ui.Text(c, "/").FontSize(theme.FontSmall).TextColor(p.Text3).Shrink(0)
				focused := row.input.Focused(c)
				if row.focus && !focused && row.previewFor.Branch != strings.TrimSpace(row.target) {
					w.refreshMultiPushRowPreview(s, idx)
				}
				row.focus = focused
				in := d.input(c.Key("target"), p, locales.GitPushTarget(), &row.target, false).
					Bind(&row.input).MinWidth(theme.GitMultiPushTargetMin).Placeholder(locales.GitPushTarget())
				in.OnSubmit(func() {
					d.attempted = true
					w.refreshMultiPushRowPreview(s, idx)
				})
			} else {
				ui.Spacer(c)
			}

			w.multiPushRowBadges(c, p, row)
		})

		w.multiPushRowWarnings(c, p, s, idx)

		if s.expanded == idx && row.previewOK && len(row.preview.Commits) > 0 {
			w.multiPushCommitsDrawer(c.Key("drawer"), p, s, idx)
		}
	})
}

func (w *Workbench) multiPushRowBadges(c *ui.Context, p *theme.Palette, row *gitMultiPushRow) {
	switch {
	case row.loading:
		ui.Text(c, locales.GitLoading()).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
	case row.noRemotes:
		ui.Text(c, locales.GitNoRemotes()).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
	case row.err != "":
	case row.previewOK && len(row.preview.Commits) == 0:
		ui.Text(c, locales.GitPushNoCommits()).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine().Shrink(0)
	case row.previewOK:
		countText := locales.GitMultiPushCommitsCount(len(row.preview.Commits))
		if row.preview.HasMore {
			countText = locales.GitMultiPushCommitsCountMore(len(row.preview.Commits))
		}
		ui.Text(c, countText).FontSize(theme.FontSmall).TextColor(p.Text2).SingleLine().Shrink(0)
		if row.preview.NewBranch && strings.TrimSpace(row.target) == row.previewFor.Branch {
			ui.Text(c, locales.GitPushNewBranch()).FontSize(theme.FontSmall).TextColor(p.AccentText).
				Padding(theme.Space3, theme.Space5).Radius(theme.RadiusS).Background(p.Select).SingleLine().Shrink(0)
		}
		if row.preview.Diverged && strings.TrimSpace(row.target) == row.previewFor.Branch {
			ui.Text(c, locales.GitMultiPushDivergedBadge()).FontSize(theme.FontSmall).TextColor(p.Deleted).
				Padding(theme.Space3, theme.Space5).Radius(theme.RadiusS).Background(p.ErrSoft).SingleLine().Shrink(0)
		}
	}
}

func (w *Workbench) multiPushRowWarnings(c *ui.Context, p *theme.Palette, s *gitMultiPushForm, idx int) {
	row := s.rows[idx]
	if reason := row.blockedReason(); reason != "" {
		ui.Text(c, reason).FontSize(theme.FontSmall).TextColor(p.Deleted)
	}
	if row.err != "" {
		ui.Text(c, row.err).FontSize(theme.FontSmall).TextColor(p.Deleted)
	}
	if len(row.unpushed) > 0 {
		ui.Row(c.Key("unpushed-warn")).Padding(theme.Space4, theme.Space8).Gap(theme.Space6).
			AlignItems(ui.Center).Background(p.ErrSoft).Radius(theme.RadiusS).Children(func() {
			ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Deleted).Shrink(0)
			ui.Text(c, locales.GitMultiPushSubmoduleUnpushed(strings.Join(row.unpushed, ", "))).
				FontSize(theme.FontSmall).TextColor(p.Text).Grow(1).MinWidth(0)
		})
		return
	}
	if row.checked {
		if _, missing := s.missingRequiredChildren(idx); len(missing) > 0 {
			ui.Row(c.Key("needs-child-warn")).Padding(theme.Space4, theme.Space8).Gap(theme.Space8).
				AlignItems(ui.Center).Background(p.WarnSoft).Radius(theme.RadiusS).Children(func() {
				ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
				ui.Text(c, locales.GitMultiPushNeedsSubmodule(strings.Join(missing, ", "))).
					FontSize(theme.FontSmall).TextColor(p.Text).Grow(1).MinWidth(0)
				setButtonDisabled(
					textButton(c.Key("check-together"), p, locales.GitMultiPushCheckTogether(), buttonSmall),
					!s.canCheckRequiredChildren(idx) || s.form.running,
				).OnClick(func() { s.checkRequiredChildren(idx) })
			})
		}
	}
}

func (w *Workbench) multiPushCommitsDrawer(c *ui.Context, p *theme.Palette, s *gitMultiPushForm, idx int) {
	row := s.rows[idx]
	ui.Column(c).Gap(theme.Space4).Padding(theme.Space6, 0, 0, 0).
		BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(p.Line).AlignItems(ui.Stretch).Children(func() {
		ui.Row(c.Key("preview")).Height(theme.GitPushListHeight).Gap(theme.Space12).AlignItems(ui.Stretch).Children(func() {
			ui.List(c.Key("commits"), &row.commitsList, len(row.preview.Commits)).Grow(1).MinWidth(0).
				ItemKey(func(i int) any { return row.preview.Commits[i].Hash }).Rows(func(lr ui.ListRow) {
				cm := row.preview.Commits[lr.Index]
				branchMenuButton(lr.Context, p, menuEntry{
					Label:   cm.Short + "  " + cm.Subject,
					Icon:    icons.Commit,
					Checked: cm.Hash == row.hash,
				}).OnClick(func() { w.selectMultiPushCommit(s, idx, cm.Hash) })
			})
			w.multiPushCommitFiles(c, p, s, idx)
		})
		if row.preview.HasMore {
			ui.Text(c, locales.GitPushHasMore()).FontSize(theme.FontSmall).TextColor(p.Text3)
		}
	})
}

func (w *Workbench) multiPushCommitFiles(c *ui.Context, p *theme.Palette, s *gitMultiPushForm, idx int) {
	row := s.rows[idx]
	if row.detailLoading && row.hash != "" || row.detailErr != "" {
		msg := row.detailErr
		if msg == "" {
			msg = locales.GitLoading()
		}
		ui.Text(c, msg).Grow(1).FontSize(theme.FontSmall).TextColor(p.Text2)
		return
	}
	ui.List(c.Key("files"), &row.filesList, len(row.detail.Files)).Grow(1).MinWidth(0).
		Label(locales.GitPushOpenChangedFile()).ItemKey(func(i int) any { return row.detail.Files[i].Path }).
		Rows(func(lr ui.ListRow) {
			file := row.detail.Files[lr.Index]
			branchMenuButton(lr.Context, p, menuEntry{Label: file.Path, Icon: icons.Diff}).OnClick(func() {
				rs := row.repo
				gen := row.repoGen
				w.form = nil
				w.openCommitDiffFor(rs, row.detail, file)
				w.toastAction(locales.GitPushFileOpened(), locales.GitPushBack(), func() {
					if w.git.repoValid(rs, gen) && w.form == nil {
						w.showForm(s.form)
						w.prepareMultiGitPush(s)
					}
				})
			})
		})
}
