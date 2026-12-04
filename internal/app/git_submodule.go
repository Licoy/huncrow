package app

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitmulti"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

const (
	actionGitUpdateSubmodules = "git.updateSubmodules"
	actionGitSyncSubmodules   = "git.syncSubmodules"
)

type submoduleBannerAction int

const (
	submoduleBannerUpdate submoduleBannerAction = iota
	submoduleBannerStage
)

type submoduleBanner struct {
	id            string
	show          bool
	warning       bool
	confirmDanger bool
	kind          submoduleBannerAction
	allowAlways   bool
	message       string
	action        string
	paths         []string
	options       gitx.SubmoduleUpdateOptions
}

func submoduleStateTags(s gitx.SubmoduleState) []string {
	var tags []string
	if s.CommitChanged {
		tags = append(tags, locales.GitSubmoduleTagCommitChanged())
	}
	if s.Modified {
		tags = append(tags, locales.GitSubmoduleTagModified())
	}
	if s.Untracked {
		tags = append(tags, locales.GitSubmoduleTagUntracked())
	}
	return tags
}

func submoduleTags(c *ui.Context, p *theme.Palette, tags []string, selected bool) {
	if len(tags) == 0 {
		return
	}
	ui.Row(c).Gap(theme.Space4).AlignItems(ui.Center).MinWidth(0).Shrink(2).Clip().Children(func() {
		for _, tag := range tags {
			bg, fg := p.Chrome, p.Text2
			if selected {
				bg, fg = p.Elev, p.Text
			}
			ui.Row(c).Height(theme.ThemeBadgeHeight).Padding(0, theme.Space5).AlignItems(ui.Center).
				Radius(theme.RadiusFull).Background(bg).Border(theme.Hairline, p.Line).Shrink(0).
				Label(tag).Tooltip(tag).Children(func() {
				ui.Text(c, tag).FontSize(theme.FontCount).TextColor(fg).SingleLine()
			})
		}
	})
}

func submoduleBannerSpec(modules []gitx.Submodule) submoduleBanner {
	var uninitPaths, outOfDatePaths []string
	for _, m := range modules {
		switch m.Status {
		case gitx.SubmoduleUninitialized:
			uninitPaths = append(uninitPaths, m.Path)
		case gitx.SubmoduleOutOfDate:
			outOfDatePaths = append(outOfDatePaths, m.Path)
		}
	}
	uninitCount, outCount := len(uninitPaths), len(outOfDatePaths)
	switch {
	case uninitCount > 0 && outCount > 0:
		return submoduleBanner{
			show:    true,
			warning: true,
			message: locales.GitSubmoduleBothHint(uninitCount, outCount),
			action:  locales.GitSubmoduleInitAndUpdate(),
			options: gitx.SubmoduleUpdateOptions{Init: true, Recursive: true},
		}
	case uninitCount > 0:
		return submoduleBanner{
			show:    true,
			message: locales.GitSubmoduleUninitializedHint(uninitCount),
			action:  locales.GitSubmoduleInitAndUpdate(),
			options: gitx.SubmoduleUpdateOptions{Paths: uninitPaths, Init: true, Recursive: true},
		}
	case outCount > 0:
		return submoduleBanner{
			show:    true,
			warning: true,
			message: locales.GitSubmoduleOutOfDateHint(outCount),
			action:  locales.GitSubmoduleUpdateAction(),
			options: gitx.SubmoduleUpdateOptions{Paths: outOfDatePaths, Recursive: true},
		}
	default:
		return submoduleBanner{}
	}
}

func submoduleBannerSpecs(modules []gitx.Submodule, drifts map[string]gitmulti.Drift) []submoduleBanner {
	var uninitPaths, divergedPaths, behindPaths, aheadPaths []string
	for _, m := range modules {
		switch m.Status {
		case gitx.SubmoduleUninitialized:
			uninitPaths = append(uninitPaths, m.Path)
		case gitx.SubmoduleOutOfDate:
			drift := gitmulti.DriftUnknown
			if d, ok := drifts[m.Path]; ok {
				drift = d
			}
			switch drift {
			case gitmulti.DriftAhead:
				aheadPaths = append(aheadPaths, m.Path)
			case gitmulti.DriftDiverged:
				divergedPaths = append(divergedPaths, m.Path)
			case gitmulti.DriftBehind, gitmulti.DriftUnknown:
				behindPaths = append(behindPaths, m.Path)
			case gitmulti.DriftNone:
			}
		}
	}
	var banners []submoduleBanner
	if len(uninitPaths) > 0 {
		banners = append(banners, submoduleBanner{
			id:          "uninit",
			show:        true,
			kind:        submoduleBannerUpdate,
			allowAlways: true,
			message:     locales.GitSubmoduleUninitializedHint(len(uninitPaths)),
			action:      locales.GitSubmoduleInitAndUpdate(),
			paths:       uninitPaths,
			options:     gitx.SubmoduleUpdateOptions{Paths: uninitPaths, Init: true, Recursive: true},
		})
	}
	if len(divergedPaths) > 0 {
		banners = append(banners, submoduleBanner{
			id:            "diverged",
			show:          true,
			warning:       true,
			confirmDanger: true,
			kind:          submoduleBannerUpdate,
			message:       locales.GitSubmoduleDivergedHint(len(divergedPaths)),
			action:        locales.GitSubmoduleUpdateAction(),
			paths:         divergedPaths,
			options:       gitx.SubmoduleUpdateOptions{Paths: divergedPaths, Recursive: true},
		})
	}
	if len(behindPaths) > 0 {
		banners = append(banners, submoduleBanner{
			id:          "behind",
			show:        true,
			warning:     true,
			kind:        submoduleBannerUpdate,
			allowAlways: true,
			message:     locales.GitSubmoduleOutOfDateHint(len(behindPaths)),
			action:      locales.GitSubmoduleUpdateAction(),
			paths:       behindPaths,
			options:     gitx.SubmoduleUpdateOptions{Paths: behindPaths, Recursive: true},
		})
	}
	if len(aheadPaths) > 0 {
		banners = append(banners, submoduleBanner{
			id:      "ahead",
			show:    true,
			kind:    submoduleBannerStage,
			message: locales.GitSubmoduleAheadHint(len(aheadPaths)),
			action:  locales.GitSubmoduleStagePointer(),
			paths:   aheadPaths,
		})
	}
	return banners
}

func (w *Workbench) gitSubmoduleHintBar(c *ui.Context, p *theme.Palette) {
	g := &w.git
	rs := g.repoState
	if rs == nil {
		return
	}
	specs := submoduleBannerSpecs(rs.submodules, rs.submoduleDrifts)
	if len(specs) == 0 {
		return
	}
	disabled, disabledReason := rs.submoduleActionDisabled()
	promptMode := w.set.GitSubmoduleUpdate == "" || w.set.GitSubmoduleUpdate == "prompt"
	for _, spec := range specs {
		if !spec.show {
			continue
		}
		item := spec
		bg, icon, iconColor := p.InfoSoft, icons.Info, p.Info
		if item.warning {
			bg, icon, iconColor = p.WarnSoft, icons.Warning, p.Warning
		}
		ui.Column(c.Key("git-submodule-hint-"+item.id)).
			Shrink(0).Margin(0, theme.Space10, theme.Space6, theme.Space10).
			Padding(theme.Space6, theme.Space8).Gap(theme.Space6).AlignItems(ui.Stretch).
			Background(bg).Border(theme.Hairline, p.Line).Radius(theme.RadiusL).
			Role(ui.RoleStatus).Children(func() {
			ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icon).FontSize(theme.IconSmall).TextColor(iconColor).Shrink(0)
				ui.Text(c, item.message).FontSize(theme.FontSmall).TextColor(p.Text).
					Grow(1).MinWidth(0)
			})
			ui.Row(c).Gap(theme.Space6).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if item.allowAlways && promptMode {
					alwaysKind := buttonSmall
					if disabled {
						alwaysKind = buttonSmallDisabled
					}
					alwaysWrap := ui.Row(c.Key("git-submodule-hint-always-tip"))
					if disabled && disabledReason != "" {
						alwaysWrap.Tooltip(disabledReason)
					}
					alwaysWrap.Children(func() {
						btn := setButtonDisabled(textButton(c.Key("git-submodule-hint-always"), p, locales.GitSubmoduleAlwaysUpdate(), alwaysKind), disabled)
						if disabledReason != "" {
							btn.Description(disabledReason)
						}
						btn.OnClick(func() { w.enableAlwaysUpdateSubmodules(rs, item.options) })
					})
				}
				kind := buttonSmallPrimary
				if disabled {
					kind = buttonSmallDisabled
				}
				// A disabled button does not receive tooltip hover in MyGo, so attach
				// the reason tooltip to its non-disabled wrapper while keeping CursorDefault on the button.
				wrap := ui.Row(c.Key("git-submodule-hint-btn-tip"))
				if disabled && disabledReason != "" {
					wrap.Tooltip(disabledReason)
				}
				wrap.Children(func() {
					btn := setButtonDisabled(textButton(c.Key("git-submodule-hint-action"), p, item.action, kind), disabled)
					if disabledReason != "" {
						btn.Description(disabledReason)
					}
					btn.OnClick(func() {
						switch {
						case item.kind == submoduleBannerStage:
							w.stageSubmodulePointersFor(rs, item.paths)
						case item.confirmDanger:
							w.confirmDivergedSubmoduleUpdateFor(rs, item.options)
						default:
							w.runSubmoduleUpdateFor(rs, item.options)
						}
					})
				})
			})
		})
	}
}

func (w *Workbench) enableAlwaysUpdateSubmodules(rs *repoState, opts gitx.SubmoduleUpdateOptions) {
	w.set.GitSubmoduleUpdate = "always"
	w.commitSettings()
	if w.git.submoduleUpdateHook != nil {
		w.git.submoduleUpdateHook(rs, gitx.SubmoduleUpdateOptions{
			Paths:     slices.Clone(opts.Paths),
			Init:      opts.Init,
			Recursive: opts.Recursive,
		})
		return
	}
	w.runSubmoduleUpdateFor(rs, opts)
}

func (w *Workbench) stageSubmodulePointersFor(rs *repoState, paths []string) {
	if rs == nil || rs.repo == nil || len(paths) == 0 || rs.writeBlocked() {
		return
	}
	items := make([]gitChangeItem, 0, len(paths))
	for _, p := range paths {
		f, ok := rs.byRel[p]
		if !ok {
			f = gitx.FileStatus{Path: p, Index: '.', Worktree: 'M', Submodule: true}
		} else if f.Worktree == '.' && f.Index != '?' {
			f.Worktree = 'M'
		}
		items = append(items, gitChangeItem{repo: rs, file: f})
	}
	rs.submodulesDirty = true
	w.stageChangeItems(items, false)
}

func (w *Workbench) confirmDivergedSubmoduleUpdateFor(rs *repoState, opts gitx.SubmoduleUpdateOptions) {
	if rs == nil || rs.repo == nil || rs.writeBlocked() {
		return
	}
	gen := rs.gen
	cloned := gitx.SubmoduleUpdateOptions{
		Paths:     slices.Clone(opts.Paths),
		Init:      opts.Init,
		Recursive: opts.Recursive,
	}
	count := len(cloned.Paths)
	if count == 0 {
		count = 1
	}
	w.ask = &askRequest{
		title:   locales.GitSubmoduleDivergedConfirmTitle(count),
		body:    locales.GitSubmoduleDivergedConfirmBody(),
		confirm: locales.GitSubmoduleUpdateAction(),
		danger:  true,
		open:    true,
		do: func() {
			if w.git.repoValid(rs, gen) {
				w.runSubmoduleUpdateFor(rs, cloned)
			}
		},
	}
}

func (w *Workbench) loadSubmodules() {
	w.loadSubmodulesFor(w.git.repoState)
}

func (w *Workbench) loadSubmodulesFor(rs *repoState) {
	if rs == nil {
		return
	}
	if rs.submodulesCancel != nil {
		rs.submodulesCancel()
		rs.submodulesCancel = nil
	}
	repo, gen, ctx := rs.repo, rs.gen, rs.ctx
	if repo == nil || ctx == nil {
		return
	}
	rs.submodulesGen++
	sGen := rs.submodulesGen
	subCtx, cancel := context.WithCancel(ctx)
	rs.submodulesCancel = cancel
	go func() {
		defer cancel()
		modules, err := repo.Submodules(subCtx)
		w.updateRepo(rs, gen, func() {
			w.applySubmodulesFor(rs, gen, sGen, modules, err)
		})
	}()
}

func (w *Workbench) applySubmodules(gen, sGen uint64, modules []gitx.Submodule, err error) {
	w.applySubmodulesFor(w.git.repoState, gen, sGen, modules, err)
}

func (w *Workbench) applySubmodulesFor(rs *repoState, gen, sGen uint64, modules []gitx.Submodule, err error) {
	if rs == nil || gen != rs.gen || sGen != rs.submodulesGen {
		return
	}
	rs.submodulesCancel = nil
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		w.logf(outputGit, true, locales.OutputGitCommandFailed("submodule status", gitMessage(err)))
		return
	}
	prevModules := rs.submodules
	prevLoaded := rs.submodulesLoaded
	prevHead := rs.submodulesAppliedHead
	prevHasHead := rs.submodulesHasAppliedHead

	rs.submodules = modules
	rs.submodulesLoaded = true

	curHead := rs.status.Head
	if curHead != "" {
		rs.submodulesAppliedHead = curHead
		rs.submodulesHasAppliedHead = true
	}

	w.loadSubmoduleDriftsFor(rs)

	// Initial read or unchanged parent HEAD does not trigger pointer alignment.
	if !prevLoaded || !prevHasHead || curHead == "" || prevHead == curHead {
		return
	}
	exclude := w.submoduleAlignExclude(rs)
	moved := gitmulti.MovedSubmodules(prevModules, modules, exclude)
	if len(moved) == 0 {
		return
	}
	w.handleMovedSubmodulesFor(rs, moved)
}

func (w *Workbench) submoduleAlignExclude(rs *repoState) []string {
	if rs == nil || len(w.git.batchSubmoduleExcludes) == 0 {
		return nil
	}
	return w.git.batchSubmoduleExcludes[rs]
}

func (w *Workbench) handleMovedSubmodulesFor(rs *repoState, moved []string) {
	if rs == nil || len(moved) == 0 {
		return
	}
	paths := slices.Clone(moved)
	switch w.set.GitSubmoduleUpdate {
	case "never":
		return
	case "always":
		w.scheduleSubmoduleAlignUpdate(rs, paths)
	default: // "prompt"
		gen := rs.gen
		w.toastAction(locales.GitSubmodulePointerMoved(len(paths)), locales.GitSubmoduleUpdateAction(), func() {
			if w.git.repoValid(rs, gen) {
				w.scheduleSubmoduleAlignUpdate(rs, paths)
			}
		})
	}
}

func (w *Workbench) scheduleSubmoduleAlignUpdate(rs *repoState, paths []string) {
	opts := gitx.SubmoduleUpdateOptions{
		Paths:     slices.Clone(paths),
		Init:      true,
		Recursive: true,
	}
	if w.git.submoduleUpdateHook != nil {
		w.git.submoduleUpdateHook(rs, opts)
		return
	}
	w.runSubmoduleUpdateForCount(rs, opts, len(paths))
}

func (w *Workbench) openSubmoduleRepoState(parent *repoState, relPath string) *repoState {
	if parent == nil || relPath == "" {
		return nil
	}
	var candidates []string
	if abs := parent.absPath(relPath); abs != "" {
		candidates = append(candidates, abs)
	}
	if parent.repo != nil {
		if realAbs, err := parent.repo.Abs(relPath); err == nil && realAbs != "" {
			candidates = append(candidates, realAbs)
		}
	}
	style := parent.pathStyle()
	for _, c := range candidates {
		if sub := w.git.repos[repoStateKeyWithStyle(style, c)]; sub != nil && !sub.closed && sub.repo != nil {
			return sub
		}
	}
	for _, sub := range w.git.openRepoStates() {
		if sub == nil || sub.closed || sub.repo == nil || sub == parent {
			continue
		}
		subRoot := repoRootPath(sub)
		for _, c := range candidates {
			if style.Equal(subRoot, c) {
				return sub
			}
		}
	}
	return nil
}

func (w *Workbench) refreshParentSubmoduleDrifts(subRS *repoState) {
	if subRS == nil || subRS.closed || subRS.repo == nil {
		return
	}
	for _, parent := range w.git.openRepoStates() {
		if parent == nil || parent == subRS || parent.closed || parent.repo == nil || !parent.submodulesLoaded {
			continue
		}
		if slices.ContainsFunc(parent.submodules, func(m gitx.Submodule) bool {
			return m.Status == gitx.SubmoduleOutOfDate
		}) {
			w.loadSubmoduleDriftsFor(parent)
		}
	}
}

func (w *Workbench) loadSubmoduleDriftsFor(rs *repoState) {
	if rs == nil {
		return
	}
	if rs.submoduleDriftCancel != nil {
		rs.submoduleDriftCancel()
		rs.submoduleDriftCancel = nil
	}
	rs.submoduleDriftGen++
	dGen := rs.submoduleDriftGen
	rGen := rs.gen

	type driftJob struct {
		path     string
		subRepo  *gitx.Repo
		recorded string
		checked  string
	}

	var jobs []driftJob
	nextDrifts := map[string]gitmulti.Drift{}
	nextSigs := map[string]string{}
	for _, m := range rs.submodules {
		if m.Status != gitx.SubmoduleOutOfDate {
			continue
		}
		sig := m.Recorded + "\x00" + m.Checked
		nextSigs[m.Path] = sig
		subRS := w.openSubmoduleRepoState(rs, m.Path)
		if subRS == nil || subRS.repo == nil {
			nextDrifts[m.Path] = gitmulti.DriftUnknown
			continue
		}
		if rs.submoduleDriftSigs != nil && rs.submoduleDriftSigs[m.Path] == sig {
			if cached, ok := rs.submoduleDrifts[m.Path]; ok {
				nextDrifts[m.Path] = cached
			}
		}
		jobs = append(jobs, driftJob{
			path:     m.Path,
			subRepo:  subRS.repo,
			recorded: m.Recorded,
			checked:  m.Checked,
		})
	}
	if len(nextSigs) == 0 {
		rs.submoduleDrifts = nil
		rs.submoduleDriftSigs = nil
		return
	}
	rs.submoduleDrifts = nextDrifts
	rs.submoduleDriftSigs = nextSigs
	if len(jobs) == 0 {
		return
	}
	baseCtx := rs.ctx
	if baseCtx == nil {
		baseCtx = w.trust.ctx
	}
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	driftCtx, cancel := context.WithCancel(baseCtx)
	rs.submoduleDriftCancel = cancel
	initial := maps.Clone(nextDrifts)
	go func() {
		defer cancel()
		computed := maps.Clone(initial)
		for _, job := range jobs {
			if driftCtx.Err() != nil {
				return
			}
			drift, err := gitmulti.SubmoduleDrift(driftCtx, job.subRepo, job.recorded, job.checked)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				drift = gitmulti.DriftUnknown
			}
			computed[job.path] = drift
		}
		w.updateRepo(rs, rGen, func() {
			w.applySubmoduleDriftsFor(rs, rGen, dGen, computed)
		})
	}()
}

func (w *Workbench) applySubmoduleDriftsFor(rs *repoState, gen, dGen uint64, drifts map[string]gitmulti.Drift) {
	if rs == nil || gen != rs.gen || dGen != rs.submoduleDriftGen {
		return
	}
	rs.submoduleDriftCancel = nil
	rs.submoduleDrifts = drifts
}

func gitmodulesStatusSig(files []gitx.FileStatus) string {
	for _, f := range files {
		if f.Path == ".gitmodules" {
			return string([]byte{f.Index, f.Worktree})
		}
	}
	return ""
}

func submoduleStatusSig(files []gitx.FileStatus) string {
	var entries []string
	for _, f := range files {
		if !f.Submodule {
			continue
		}
		flags := [2]byte{'0', '0'}
		if f.SubmoduleState.CommitChanged {
			flags[0] = '1'
		}
		if f.Conflict {
			flags[1] = '1'
		}
		entries = append(entries, f.Path+"\x00"+string(flags[:]))
	}
	if len(entries) == 0 {
		return ""
	}
	slices.Sort(entries)
	return strings.Join(entries, "\x01")
}

func changesAffectGitmodules(g *gitState, changes []workspace.Change) bool {
	return g.repoState.changesAffectGitmodules(g.discovery.Repos, changes)
}

func discoverySubmodulesChanged(prev, next gitx.Discovery) bool {
	extract := func(d gitx.Discovery) []gitx.DiscoveredRepo {
		var out []gitx.DiscoveredRepo
		for _, r := range d.Repos {
			if r.Kind == gitx.RepoSubmodule {
				out = append(out, r)
			}
		}
		return out
	}
	a, b := extract(prev), extract(next)
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i].Rel != b[i].Rel || a[i].Initialized != b[i].Initialized ||
			a[i].NeedsConsent != b[i].NeedsConsent || !discoveredRepoStyle(a[i]).Equal(a[i].Root, b[i].Root) {
			return true
		}
	}
	return false
}

func (w *Workbench) findSubmoduleRepo(relPath string) (gitx.DiscoveredRepo, bool) {
	return w.findSubmoduleRepoFor(w.git.repoState, relPath)
}

func (w *Workbench) findSubmoduleRepoFor(rs *repoState, relPath string) (gitx.DiscoveredRepo, bool) {
	g := &w.git
	if rs == nil {
		return gitx.DiscoveredRepo{}, false
	}
	style := rs.pathStyle()
	abs := rs.absPath(relPath)
	for _, r := range g.discovery.Repos {
		if style.Equal(r.Root, abs) {
			return r, true
		}
	}
	if rs.repo != nil {
		if realAbs, err := rs.repo.Abs(relPath); err == nil && !style.Equal(realAbs, abs) {
			for _, r := range g.discovery.Repos {
				if style.Equal(r.Root, realAbs) {
					return r, true
				}
			}
		}
	}
	return gitx.DiscoveredRepo{}, false
}

func (w *Workbench) openSubmoduleRepo(f gitx.FileStatus) {
	w.openSubmoduleRepoFor(w.git.repoState, f)
}

func (w *Workbench) openSubmoduleRepoFor(rs *repoState, f gitx.FileStatus) {
	if rs == nil {
		rs = w.git.repoState
	}
	if r, ok := w.findSubmoduleRepoFor(rs, f.Path); ok {
		w.chooseRepoEntry(r)
		return
	}
	for _, m := range rs.submodules {
		if m.Path == f.Path && m.Status == gitx.SubmoduleUninitialized {
			w.toast(locales.GitRepoSubmoduleInitFirst())
			return
		}
	}
	w.toast(locales.GitSubmoduleRepoUnavailable())
}

func submodulePathsFromFiles(files []gitx.FileStatus) []string {
	var paths []string
	for _, f := range files {
		if f.Submodule {
			paths = append(paths, f.Path)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func submoduleCommandName(argv []string, shell string) string {
	if len(argv) == 0 {
		return "submodule update"
	}
	return strings.TrimPrefix(shellLine(argv, shell), "git ")
}

func submoduleSyncCommandName(paths []string, recursive bool, shell string) string {
	args := []string{"submodule", "sync"}
	if recursive {
		args = append(args, "--recursive")
	}
	if len(paths) > 0 {
		args = append(args, "--")
		args = append(args, paths...)
	}
	return shellLine(args, shell)
}

func (w *Workbench) runSubmoduleUpdate(o gitx.SubmoduleUpdateOptions) {
	w.runSubmoduleUpdateFor(w.git.repoState, o)
}

func (w *Workbench) runSubmoduleUpdateFor(rs *repoState, o gitx.SubmoduleUpdateOptions) {
	w.runSubmoduleUpdateForCount(rs, o, 0)
}

func (w *Workbench) runSubmoduleUpdateForCount(rs *repoState, o gitx.SubmoduleUpdateOptions, alignedCount int) {
	if rs == nil || rs.repo == nil || rs.writeBlocked() {
		return
	}
	opts := gitx.SubmoduleUpdateOptions{
		Paths:     slices.Clone(o.Paths),
		Init:      o.Init,
		Recursive: o.Recursive,
	}
	root, shell := rs.repo.Root(), w.goos
	argv := rs.repo.SubmoduleUpdateCommandLine(opts)
	command := submoduleCommandName(argv, shell)
	authLine := shellLine(argv, shell)
	w.startGitRemoteFor(rs, remoteSubmoduleUpdate, command, false, func(ctx context.Context, repo *gitx.Repo, progress func(string)) error {
		return repo.SubmoduleUpdate(ctx, opts, progress)
	}, func(err error) {
		w.finishSubmoduleUpdateForCount(rs, root, command, authLine, alignedCount, err)
	})
}

func (w *Workbench) finishSubmoduleUpdate(root, command, authLine string, err error) {
	w.finishSubmoduleUpdateForCount(w.git.repoState, root, command, authLine, 0, err)
}

func (w *Workbench) finishSubmoduleUpdateFor(rs *repoState, root, command, authLine string, err error) {
	w.finishSubmoduleUpdateForCount(rs, root, command, authLine, 0, err)
}

func (w *Workbench) finishSubmoduleUpdateForCount(rs *repoState, root, command, authLine string, alignedCount int, err error) {
	w.loadSubmodulesFor(rs)
	w.scheduleDiscoverRepos()
	if rs == nil {
		return
	}
	switch {
	case err == nil:
		if alignedCount > 0 {
			w.toast(locales.GitSubmoduleUpdatedCount(alignedCount))
		} else {
			w.toast(locales.GitSubmoduleUpdated())
		}
	case errors.Is(err, gitx.ErrAuthRequired):
		w.logf(outputGit, true, locales.OutputGitCommandFailed(command, gitMessage(err)))
		w.offerGitTerminal(root, authLine)
	default:
		w.gitFailed(err, command)
	}
}

func (w *Workbench) runSubmoduleSync(paths []string, recursive bool) {
	w.runSubmoduleSyncFor(w.git.repoState, paths, recursive)
}

func (w *Workbench) runSubmoduleSyncFor(rs *repoState, paths []string, recursive bool) {
	if rs == nil || rs.repo == nil || rs.writeBlocked() {
		return
	}
	cloned := slices.Clone(paths)
	command := submoduleSyncCommandName(cloned, recursive, w.goos)
	w.startGitMutationFor(rs, command, false, func(ctx context.Context, repo *gitx.Repo) error {
		return repo.SubmoduleSync(ctx, cloned, recursive)
	}, func(err error) {
		w.loadSubmodulesFor(rs)
		if err != nil {
			w.gitFailed(err, command)
			return
		}
		w.toast(locales.GitSubmoduleSynced())
	})
}
