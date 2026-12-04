package app

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitmulti"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type commitTarget struct {
	repo *repoState
	name string
	head string
	gen  uint64
}

type commitPlan struct {
	targets     []commitTarget
	commitAll   bool
	fileCount   int
	amend       bool
	canAmend    bool
	amendReason string
	canPush     bool
}

func (p commitPlan) anyBusy() bool {
	for _, t := range p.targets {
		if t.repo != nil && t.repo.busy {
			return true
		}
	}
	return false
}

type multiCommitRequest struct {
	targets []commitTarget
	message string
	options gitx.CommitOptions
	mode    commitMode
}

func repoRootPath(rs *repoState) string {
	if rs == nil {
		return ""
	}
	if rs.target.Root != "" {
		return rs.target.Root
	}
	if rs.real != "" {
		return rs.real
	}
	if rs.repo != nil {
		return rs.repo.Root()
	}
	return ""
}

// orderCommitRepos orders repositories so submodules always appear strictly
// before their parent repository while preserving relative discovery order for
// independent repositories.
func orderCommitRepos(repos []*repoState) []*repoState {
	if len(repos) <= 1 {
		return repos
	}
	n := len(repos)
	roots := make([]string, n)
	for i, rs := range repos {
		roots[i] = repoRootPath(rs)
	}
	children := make([][]int, n)
	hasParent := make([]bool, n)
	for j, rs := range repos {
		if rs == nil || rs.target.Kind != gitx.RepoSubmodule {
			continue
		}
		parentIdx := -1
		style := rs.pathStyle()
		if rs.target.Parent != "" {
			for i := range repos {
				if i != j && roots[i] != "" && style.Equal(roots[i], rs.target.Parent) {
					parentIdx = i
					break
				}
			}
		}
		if parentIdx < 0 && roots[j] != "" {
			bestLen := -1
			for i := range repos {
				if i == j || roots[i] == "" {
					continue
				}
				if rel, ok := relWithinWithStyle(style, roots[i], roots[j]); ok && rel != "." && len(roots[i]) > bestLen {
					parentIdx = i
					bestLen = len(roots[i])
				}
			}
		}
		if parentIdx >= 0 {
			children[parentIdx] = append(children[parentIdx], j)
			hasParent[j] = true
		}
	}
	visited := make([]bool, n)
	out := make([]*repoState, 0, n)
	var walk func(i int)
	walk = func(i int) {
		if visited[i] {
			return
		}
		visited[i] = true
		for _, child := range children[i] {
			walk(child)
		}
		out = append(out, repos[i])
	}
	for i := range repos {
		if !hasParent[i] {
			walk(i)
		}
	}
	for i := range repos {
		if !visited[i] {
			walk(i)
		}
	}
	return out
}

// computeCommitPlan determines which repositories participate in a commit,
// whether commit-all mode applies, the aggregated file count, and whether
// single-repository-only options (amend, commit-and-push) are available.
func computeCommitPlan(repos []*repoState, active *repoState, amendRequested bool) commitPlan {
	var stagedRepos, trackedRepos []*repoState
	stagedCount, trackedCount := 0, 0
	for _, rs := range repos {
		if rs == nil {
			continue
		}
		if rs.staged > 0 {
			stagedRepos = append(stagedRepos, rs)
			stagedCount += rs.staged
		}
		if rs.tracked > 0 {
			trackedRepos = append(trackedRepos, rs)
			trackedCount += rs.tracked
		}
	}
	var chosen []*repoState
	plan := commitPlan{}
	switch {
	case len(stagedRepos) > 0:
		chosen = stagedRepos
		plan.fileCount = stagedCount
	case len(trackedRepos) > 0:
		chosen = trackedRepos
		plan.commitAll = true
		plan.fileCount = trackedCount
	case amendRequested && active != nil && active.hasLast:
		chosen = []*repoState{active}
	}
	chosen = orderCommitRepos(chosen)
	plan.targets = make([]commitTarget, len(chosen))
	for i, rs := range chosen {
		plan.targets[i] = commitTarget{
			repo: rs,
			name: rs.displayName(),
			head: rs.status.Head,
			gen:  rs.gen,
		}
	}
	switch len(plan.targets) {
	case 0:
		plan.canAmend = active != nil && active.hasLast
		plan.amend = amendRequested && plan.canAmend
		plan.canPush = false
	case 1:
		target := plan.targets[0].repo
		plan.canAmend = target != nil && target.hasLast
		plan.amend = amendRequested && plan.canAmend
		plan.canPush = true
	default:
		plan.canAmend = false
		plan.amend = false
		plan.amendReason = locales.GitCommitAmendSingleRepoOnly()
		plan.canPush = true
	}
	return plan
}

func (g *gitState) commitPlan() commitPlan {
	return computeCommitPlan(g.changeViewRepos(), g.repoState, g.commitOptions.Amend)
}

// preflightCommitTargets verifies that none of the participating repositories
// has conflicts, an active operation, an in-flight write, or a changed HEAD.
func preflightCommitTargets(targets []commitTarget) string {
	if len(targets) == 0 {
		return ""
	}
	var conflicted, operating, writing []string
	for _, t := range targets {
		if t.repo == nil {
			continue
		}
		name := t.name
		if name == "" {
			name = t.repo.displayName()
		}
		if t.repo.conflicts > 0 {
			conflicted = append(conflicted, name)
		}
		if t.repo.integrationBlocked() {
			operating = append(operating, name)
		}
		if t.repo.writeBlocked() {
			writing = append(writing, name)
		}
	}
	if len(conflicted) > 0 {
		if len(targets) == 1 {
			return locales.GitCommitConflicted()
		}
		return locales.GitCommitRepoConflicted(strings.Join(conflicted, ", "))
	}
	if len(operating) > 0 {
		if len(targets) == 1 {
			return locales.GitOperationInProgress()
		}
		return locales.GitCommitRepoOperationInProgress(strings.Join(operating, ", "))
	}
	if len(writing) > 0 {
		if len(targets) == 1 {
			return locales.GitSubmoduleWriteInProgress()
		}
		return locales.GitCommitRepoWriteInProgress(strings.Join(writing, ", "))
	}
	for _, t := range targets {
		if t.repo == nil || t.repo.closed || t.repo.repo == nil || t.repo.gen != t.gen || t.repo.status.Head != t.head {
			return locales.GitCommitHeadChanged()
		}
	}
	return ""
}

func failedRepoNames(results gitmulti.Results) []string {
	failed := results.Failed()
	if len(failed) == 0 {
		return nil
	}
	names := make([]string, 0, len(failed))
	for _, r := range failed {
		if errors.Is(r.Err, context.Canceled) {
			continue
		}
		names = append(names, r.Target.Name)
	}
	return names
}

type commitRequest struct {
	message, head string
	options       gitx.CommitOptions
	mode          commitMode
}

type commitOutcome struct {
	message    string
	messageErr error
}

func (req commitRequest) execute(ctx context.Context, repo *gitx.Repo) (commitOutcome, error) {
	if err := repo.Commit(ctx, req.message, req.options); err != nil {
		return commitOutcome{}, err
	}
	detail, err := repo.CommitDetails(ctx, "HEAD")
	return commitOutcome{message: gitCommitMessage(detail), messageErr: err}, nil
}

func (w *Workbench) runCommit(req commitRequest) {
	w.runCommitFor(w.git.repoState, req)
}

func (w *Workbench) runCommitFor(rs *repoState, req commitRequest) {
	g := &w.git
	if rs == nil || rs.repo == nil || rs.status.Head != req.head {
		w.toast(locales.GitCommitHeadChanged())
		return
	}
	if rs.conflicts > 0 {
		w.toast(locales.GitCommitConflicted())
		return
	}
	if rs.integrationBlocked() {
		w.toast(locales.GitOperationInProgress())
		return
	}
	if rs.writeBlocked() {
		w.toast(locales.GitSubmoduleWriteInProgress())
		return
	}
	var outcome commitOutcome
	if w.startGitMutationFor(rs, "commit", true, func(ctx context.Context, repo *gitx.Repo) error {
		var err error
		outcome, err = req.execute(ctx, repo)
		return err
	}, func(err error) {
		w.finishCommitFor(rs, req, outcome, err)
	}) {
		g.commitAttemptStarted()
	}
}

func (w *Workbench) finishCommit(req commitRequest, outcome commitOutcome, err error) {
	w.finishCommitFor(w.git.repoState, req, outcome, err)
}

func (w *Workbench) finishCommitFor(rs *repoState, req commitRequest, outcome commitOutcome, err error) {
	g := &w.git
	if err != nil {
		if errors.Is(err, gitx.ErrNoIdentity) && w.openGitIdentityFor(rs, func() { w.runCommitFor(rs, req) }) {
			w.logf(outputGit, true, locales.OutputGitCommandFailed("commit", gitMessage(err)))
			return
		}
		w.gitFailed(err, "commit")
		if !req.options.NoVerify && mayBeCommitHookFailure(err) {
			w.openCommitHookErrorFor(rs, req, commitHookOutput(err))
		}
		return
	}
	editor := &g.commitEditor
	if outcome.messageErr == nil {
		editor.rememberMessage(outcome.message)
	} else if !errors.Is(outcome.messageErr, context.Canceled) {
		w.logf(outputGit, true, locales.OutputGitCommandFailed("show", gitMessage(outcome.messageErr)))
	}
	editor.cycle = nil
	if g.msg == req.message {
		g.msg, editor.edited = editor.template, false
	}
	editor.amendDraft = ""
	w.invalidateCommitEditor()
	subject, _, _ := strings.Cut(strings.TrimSpace(req.message), "\n")
	w.toast(locales.GitCommitDone(subject))
	if req.mode == commitAndPush {
		if len(w.git.multiPushEligibleRepos()) >= 2 {
			w.openMultiPushForm([]*repoState{rs})
			return
		}
		if rs != nil && !w.git.isActiveRepoState(rs) && rs.repo != nil && !rs.closed {
			w.openDiscoveredRepo(rs.target, false)
		}
		w.openPushFormFor(rs, "", false)
	}
}

func (w *Workbench) runMultiCommit(req multiCommitRequest) {
	if len(req.targets) == 0 {
		return
	}
	if len(req.targets) == 1 {
		t := req.targets[0]
		w.runCommitFor(t.repo, commitRequest{message: req.message, head: t.head, options: req.options, mode: req.mode})
		return
	}
	if reason := preflightCommitTargets(req.targets); reason != "" {
		w.toast(reason)
		return
	}
	targets := make([]commitTarget, len(req.targets))
	copy(targets, req.targets)
	req.targets = targets
	gitTargets := make([]gitmulti.Target, len(targets))
	resumes := make([]func(), len(targets))
	// The goroutine must not read repoState fields, which the main thread
	// changes as repositories close: take what it needs now.
	gitRepos := make([]*gitx.Repo, len(targets))
	repoCtxs := make([]context.Context, len(targets))
	for i, t := range targets {
		gitRepos[i], repoCtxs[i] = t.repo.repo, t.repo.ctx
		t.repo.busy = true
		resumes[i] = t.repo.autoFetch.pauseWrite()
		gitTargets[i] = gitmulti.Target{Repo: t.repo.repo, Name: t.name}
	}
	w.git.commitAttemptStarted()
	w.logf(outputGit, false, locales.OutputGitCommand("commit"))
	parentCtx := w.trust.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	go func() {
		defer func() {
			for _, resume := range resumes {
				resume()
			}
		}()
		headChanged := false
		for i, t := range targets {
			if t.head != "" && gitRepos[i] != nil {
				if actual, err := gitRepos[i].ResolveRev(parentCtx, "HEAD"); err == nil && actual != t.head {
					headChanged = true
					break
				}
			}
		}
		if headChanged {
			statuses := make([]statusResult, len(targets))
			for i, t := range targets {
				if gitRepos[i] != nil && repoCtxs[i] != nil && repoCtxs[i].Err() == nil {
					statuses[i] = t.repo.read(repoCtxs[i], gitRepos[i])
				}
			}
			w.update(func() {
				for i, t := range targets {
					if w.git.repoValid(t.repo, t.gen) {
						t.repo.busy = false
						if statuses[i].seq != 0 {
							w.applyStatus(t.repo, statuses[i])
						}
					}
				}
				w.toast(locales.GitCommitHeadChanged())
			})
			return
		}
		results := gitmulti.Commit(parentCtx, gitTargets, req.message, req.options)
		var outcome commitOutcome
		if len(results.Failed()) == 0 && len(gitTargets) > 0 && gitTargets[0].Repo != nil {
			detail, err := gitTargets[0].Repo.CommitDetails(parentCtx, "HEAD")
			outcome = commitOutcome{message: gitCommitMessage(detail), messageErr: err}
		}
		statuses := make([]statusResult, len(targets))
		for i, t := range targets {
			if gitRepos[i] != nil && repoCtxs[i] != nil && repoCtxs[i].Err() == nil {
				statuses[i] = t.repo.read(repoCtxs[i], gitRepos[i])
			}
		}
		w.update(func() {
			for i, t := range targets {
				if w.git.repoValid(t.repo, t.gen) {
					t.repo.busy = false
					t.repo.historyDirty.Store(true)
					if statuses[i].seq != 0 {
						w.applyStatus(t.repo, statuses[i])
					}
				}
			}
			w.finishMultiCommit(req, results, outcome)
		})
	}()
}

func (w *Workbench) finishMultiCommit(req multiCommitRequest, results gitmulti.Results, outcome commitOutcome) {
	g := &w.git
	if failed := results.Failed(); len(failed) > 0 {
		names := failedRepoNames(results)
		for _, r := range failed {
			if errors.Is(r.Err, context.Canceled) {
				continue
			}
			w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(r.Target.Name, "commit", gitMessage(r.Err)))
		}
		if len(names) > 0 {
			w.toast(locales.GitCommitPartialFailed(strings.Join(names, ", ")))
		}
		return
	}
	editor := &g.commitEditor
	if outcome.messageErr == nil {
		if outcome.message != "" {
			editor.rememberMessage(outcome.message)
		} else if strings.TrimSpace(req.message) != "" {
			editor.rememberMessage(req.message)
		}
	} else if !errors.Is(outcome.messageErr, context.Canceled) {
		w.logf(outputGit, true, locales.OutputGitCommandFailed("show", gitMessage(outcome.messageErr)))
	}
	editor.cycle = nil
	if g.msg == req.message {
		g.msg, editor.edited = editor.template, false
	}
	editor.amendDraft = ""
	w.invalidateCommitEditor()
	subject, _, _ := strings.Cut(strings.TrimSpace(req.message), "\n")
	if len(results) > 1 {
		w.toast(locales.GitCommitDoneMulti(len(results), subject))
	} else {
		w.toast(locales.GitCommitDone(subject))
	}
	if req.mode == commitAndPush {
		committed := make([]*repoState, 0, len(req.targets))
		for _, t := range req.targets {
			if w.git.repoValid(t.repo, t.gen) {
				committed = append(committed, t.repo)
			}
		}
		w.openMultiPushForm(committed)
	}
}

// Git exposes hook rejection as exit status 1, also used for known commit errors.
func mayBeCommitHookFailure(err error) bool {
	var exit interface {
		error
		ExitCode() int
	}
	if errors.Is(err, context.Canceled) || !errors.As(err, &exit) || exit.ExitCode() != 1 ||
		errors.Is(err, gitx.ErrLocked) || errors.Is(err, gitx.ErrConflicts) {
		return false
	}
	message := strings.ToLower(commitHookOutput(err))
	for _, known := range []string{"nothing to commit", "no changes added to commit", "empty commit message", "would make it empty", "failed to sign", "could not write", "fatal:"} {
		if strings.Contains(message, known) {
			return false
		}
	}
	return true
}

func commitHookOutput(err error) string {
	var exit interface {
		error
		ExitCode() int
	}
	if !errors.As(err, &exit) {
		return gitMessage(err)
	}
	message := strings.TrimPrefix(err.Error(), "gitx: ")
	before, after, found := strings.Cut(message, exit.Error())
	if !found {
		return strings.TrimSpace(message)
	}
	return strings.TrimSpace(strings.TrimSuffix(before, ": ") + after)
}

func (w *Workbench) openCommitHookError(req commitRequest, output string) {
	w.openCommitHookErrorFor(w.git.repoState, req, output)
}

func (w *Workbench) openCommitHookErrorFor(rs *repoState, req commitRequest, output string) {
	d := &formDialog{id: "commit-hook-error", title: locales.GitCommitHookFailed(), primary: locales.GitCommitSkipHooks(),
		cancelLabel: locales.ActionClose(), wide: true, danger: true}
	d.body = func(c *ui.Context, p *theme.Palette, _ *formDialog) {
		ui.Text(c, locales.GitCommitHookHint()).FontSize(theme.FontUI).TextColor(p.Text2)
		if output != "" {
			ui.Scroll(c.Key("commit-hook-output")).MaxHeight(theme.GitRevisionListHeight).AlignItems(ui.Stretch).
				Padding(theme.Space8).Background(p.Base).Radius(theme.RadiusM).Children(func() {
				ui.Text(c, output).Font(theme.CodeFont).FontSize(theme.FontSmall).TextColor(p.Text).MinWidth(0)
			})
		}
	}
	d.submit = func() {
		w.form = nil
		req.options.NoVerify = true
		w.runCommitFor(rs, req)
	}
	w.showGitFormFor(rs, d)
}

func (w *Workbench) setGitIdentity() { w.openGitIdentity(nil) }

func (w *Workbench) openGitIdentity(retry func()) bool {
	if retry == nil {
		return w.openGitIdentityWith(w.defaultGitRepo(), nil, true)
	}
	return w.openGitIdentityWith(w.git.repoState, retry, false)
}

func (w *Workbench) openGitIdentityFor(rs *repoState, retry func()) bool {
	return w.openGitIdentityWith(rs, retry, false)
}

func (w *Workbench) openGitIdentityWith(rs *repoState, retry func(), allowRepoSwitch bool) bool {
	if rs == nil {
		rs = w.defaultGitRepo()
	}
	if rs == nil || rs.repo == nil {
		return false
	}
	d, fill, resetFields := w.gitIdentityFormWith(retry, allowRepoSwitch, func(d *formDialog, id gitx.Identity, global bool, saved func()) {
		w.submitGitForm(d, "config", false, func(ctx context.Context, repo *gitx.Repo) error {
			return repo.SetIdentity(ctx, id, global)
		}, saved)
	})
	loadIdentity := func() {
		gitFormRead(w, d, func(repo *gitx.Repo, ctx context.Context) (gitx.Identity, error) { return repo.Identity(ctx) },
			func(id gitx.Identity, err error) {
				if err != nil {
					d.err = gitMessage(err)
					return
				}
				fill(id)
			})
	}
	d.onRepoSwitch = func(_ *repoState) {
		resetFields()
		d.err = ""
		loadIdentity()
	}
	w.showGitFormFor(rs, d)
	if w.form != d {
		return false
	}
	loadIdentity()
	return true
}

func (w *Workbench) gitIdentityForm(retry func(), save func(*formDialog, gitx.Identity, bool, func())) (*formDialog, func(gitx.Identity)) {
	d, fill, _ := w.gitIdentityFormWith(retry, false, save)
	return d, fill
}

func (w *Workbench) gitIdentityFormWith(retry func(), allowRepoSwitch bool, save func(*formDialog, gitx.Identity, bool, func())) (*formDialog, func(gitx.Identity), func()) {
	editor := &w.git.commitEditor
	name, email := editor.identity.Name, editor.identity.Email
	scope := 0
	d := &formDialog{id: "identity-dialog", title: locales.GitIdentityTitle(), primary: locales.GitIdentitySave(), repoSelectable: allowRepoSwitch}
	d.rules = []formRule{requiredField(&name), {&email, func() string {
		value := strings.TrimSpace(email)
		parsed, err := mail.ParseAddress(value)
		if err != nil || parsed.Address != value {
			return locales.GitIdentityEmailInvalid()
		}
		return ""
	}}}
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		w.gitFormRepoField(c, p, d)
		d.field(c, p, "identity-name", locales.GitIdentityName(), &name, true)
		d.field(c, p, "identity-email", locales.GitIdentityEmail(), &email, false)
		Pills(c.Key("identity-scope"), locales.GitIdentityScope(), &scope, []Pill{
			{Text: locales.GitIdentityLocal()},
			{Text: locales.GitIdentityGlobal()},
		})
	}
	d.submit = func() {
		id := gitx.Identity{Name: strings.TrimSpace(name), Email: strings.TrimSpace(email)}
		global := scope == 1
		save(d, id, global, func() {
			editor.identity, editor.identityKnown = id, true
			w.invalidateCommitEditor()
			if retry != nil {
				retry()
			}
		})
	}
	fill := func(id gitx.Identity) {
		if !d.edited[&name] {
			name = id.Name
		}
		if !d.edited[&email] {
			email = id.Email
		}
	}
	reset := func() {
		name, email = "", ""
		d.edited = nil
	}
	return d, fill, reset
}

func (w *Workbench) gitIdentityNotice(c *ui.Context, p *theme.Palette) {
	s := &w.git.commitEditor
	if !s.identityKnown || s.identity != (gitx.Identity{}) {
		return
	}
	ui.Row(c.Key("git-identity-notice")).MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
		ui.Text(c, locales.GitIdentityMissing()).FontSize(theme.FontSmall).TextColor(p.Text2).Grow(1).MinWidth(0)
		IconButton{Icon: icons.Edit, Label: locales.GitIdentityTitle(), Disabled: w.git.writeBlocked()}.
			Build(c.Key("git-set-identity")).OnClick(w.setGitIdentity)
	})
}
