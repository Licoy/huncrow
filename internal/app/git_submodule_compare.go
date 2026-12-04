package app

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const submoduleCompareLimit = 200

type submoduleCompareStatus int

const (
	submoduleCompareOK submoduleCompareStatus = iota
	submoduleCompareRecordedMissing
)

type submoduleCompareResult struct {
	status      submoduleCompareStatus
	added       []gitx.LogCommit // Commits in checked-out HEAD not in parent's recorded commit.
	addedMore   bool
	missing     []gitx.LogCommit // Commits in parent's recorded commit not in checked-out HEAD.
	missingMore bool
	err         error
}

// readSubmoduleComparison reads the commit differences between the parent's
// recorded commit and the submodule's checked-out commit. Runs in a background
// goroutine using only *gitx.Repo (never reading repoState).
func readSubmoduleComparison(ctx context.Context, repo *gitx.Repo, recorded, checked string, limit int) submoduleCompareResult {
	if limit <= 0 {
		limit = submoduleCompareLimit
	}
	if _, err := repo.ResolveRev(ctx, recorded); err != nil {
		if errors.Is(err, gitx.ErrUnknownRev) {
			return submoduleCompareResult{status: submoduleCompareRecordedMissing}
		}
		return submoduleCompareResult{err: err}
	}
	comp, err := repo.CompareRefs(ctx, recorded, checked, limit+1)
	if err != nil {
		return submoduleCompareResult{err: err}
	}
	added, addedMore := comp.OnlyB, false
	if len(added) > limit {
		added, addedMore = added[:limit], true
	}
	missing, missingMore := comp.OnlyA, false
	if len(missing) > limit {
		missing, missingMore = missing[:limit], true
	}
	return submoduleCompareResult{
		status:      submoduleCompareOK,
		added:       added,
		addedMore:   addedMore,
		missing:     missing,
		missingMore: missingMore,
	}
}

func findSubmoduleRecord(rs *repoState, relPath string) (gitx.Submodule, bool) {
	if rs == nil {
		return gitx.Submodule{}, false
	}
	style := rs.pathStyle()
	for _, m := range rs.submodules {
		if equalRelWithStyle(style, m.Path, relPath) {
			return m, true
		}
	}
	return gitx.Submodule{}, false
}

func isIgnoredRepoTarget(wsRoot string, ignored []string, candidates ...string) bool {
	return isIgnoredRepoTargetWithStyle(fsutil.LocalStyle(), wsRoot, ignored, candidates...)
}

func isIgnoredRepoTargetWithStyle(style fsutil.PathStyle, wsRoot string, ignored []string, candidates ...string) bool {
	if len(ignored) == 0 {
		return false
	}
	for _, raw := range ignored {
		ign := strings.TrimSpace(raw)
		if ign == "" {
			continue
		}
		ignPath := style.FromSlash(ign)
		if !style.IsAbs(ignPath) {
			if wsRoot == "" {
				continue
			}
			ignPath = style.Join(wsRoot, ignPath)
		}
		ignPath = style.Clean(ignPath)
		for _, cand := range candidates {
			if cand != "" && style.Equal(ignPath, style.Clean(cand)) {
				return true
			}
		}
	}
	return false
}

// resolveOpenSubmoduleRepo returns the open repoState of relPath inside
// parentRS, or (nil, reason) explaining why the submodule repository is not
// currently open.
func (w *Workbench) resolveOpenSubmoduleRepo(parentRS *repoState, relPath string) (*repoState, string) {
	if parentRS == nil {
		return nil, locales.GitSubmoduleCompareNotOpen()
	}
	style := parentRS.pathStyle()
	abs := parentRS.absPath(relPath)
	realAbs := ""
	if parentRS.repo != nil {
		if p, err := parentRS.repo.Abs(relPath); err == nil {
			realAbs = p
		}
	}
	matchOpen := func(path string) *repoState {
		if path == "" {
			return nil
		}
		if rs := w.git.repos[repoStateKeyWithStyle(style, path)]; rs != nil && !rs.closed && rs.repo != nil {
			return rs
		}
		return nil
	}
	if rs := matchOpen(abs); rs != nil {
		return rs, ""
	}
	if rs := matchOpen(realAbs); rs != nil {
		return rs, ""
	}
	disc, found := w.findSubmoduleRepoFor(parentRS, relPath)
	if found {
		if rs := w.git.openRepoForTarget(disc); rs != nil {
			return rs, ""
		}
	}
	if owner := w.git.repoFor(abs); owner != nil && owner != parentRS && !owner.closed && owner.repo != nil {
		if style.Equal(owner.real, abs) || (realAbs != "" && style.Equal(owner.real, realAbs)) || style.Equal(owner.target.Root, abs) {
			return owner, ""
		}
	}
	if cur := w.git.repoState; cur != nil && cur != parentRS && !cur.closed && cur.repo != nil {
		if style.Equal(cur.real, abs) || (realAbs != "" && style.Equal(cur.real, realAbs)) {
			return cur, ""
		}
	}

	if found {
		if !disc.Initialized {
			return nil, locales.GitRepoSubmoduleInitFirst()
		}
		if disc.NeedsConsent {
			return nil, locales.GitSubmoduleCompareNeedsConsent()
		}
		if w.git.openingRepos[repoStateKeyWithStyle(style, disc.Root)] != 0 {
			return nil, locales.GitLoading()
		}
	}
	wsRoot := parentRS.wsRoot
	if wsRoot == "" && w.ws != nil {
		wsRoot = w.ws.Root()
	}
	if isIgnoredRepoTargetWithStyle(style, wsRoot, w.git.ignoredRepos, abs, realAbs) || isIgnoredRepoTargetWithStyle(style, wsRoot, w.set.GitIgnoredRepositories, abs, realAbs) {
		return nil, locales.GitSubmoduleCompareIgnored()
	}
	return nil, locales.GitSubmoduleCompareNotOpen()
}

func (w *Workbench) submoduleCompareMenuEntry(parentRS *repoState, f gitx.FileStatus) (menuEntry, bool) {
	if !f.Submodule || !f.SubmoduleState.CommitChanged {
		return menuEntry{}, false
	}
	sub, ok := findSubmoduleRecord(parentRS, f.Path)
	if !ok || sub.Recorded == "" || sub.Checked == "" {
		return menuEntry{}, false
	}
	subRS, reason := w.resolveOpenSubmoduleRepo(parentRS, f.Path)
	if subRS == nil {
		return menuEntry{
			Icon:     icons.Diff,
			Label:    locales.GitSubmoduleCompareCommits(),
			Disabled: true,
			Tooltip:  reason,
		}, true
	}
	return menuEntry{
		Icon:  icons.Diff,
		Label: locales.GitSubmoduleCompareCommits(),
		Do:    func() { w.openSubmoduleCompareDialog(subRS, sub) },
	}, true
}

func submoduleCompareCountLabel(count int, hasMore bool) string {
	s := strconv.Itoa(count)
	if hasMore {
		return s + "+"
	}
	return s
}

func (w *Workbench) openSubmoduleCompareDialog(subRS *repoState, sub gitx.Submodule) {
	if subRS == nil || subRS.closed || subRS.repo == nil {
		return
	}
	subGen := subRS.gen
	title := locales.GitSubmoduleCompareTitle(sub.Path, gitLogShort(sub.Recorded), gitLogShort(sub.Checked))
	d := &formDialog{
		id:          "submodule-compare-dialog",
		title:       title,
		wide:        true,
		cancelLabel: locales.ActionCloseTab(),
	}
	loading := true
	var result submoduleCompareResult
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		if loading {
			ui.Text(c, locales.GitGraphLoading()).FontSize(theme.FontUI).TextColor(p.Text2)
			return
		}
		if result.status == submoduleCompareRecordedMissing {
			ui.Row(c.Key("submodule-recorded-missing")).Gap(theme.Space6).Padding(theme.Space8).
				AlignItems(ui.Center).Background(p.WarnSoft).Border(theme.Hairline, p.Line).Radius(theme.RadiusM).Children(func() {
				ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
				ui.Text(c, locales.GitSubmoduleCompareRecordedMissing()).FontSize(theme.FontUI).TextColor(p.Text).Grow(1).MinWidth(0)
			})
			return
		}
		if result.err != nil {
			return
		}
		canOpen := w.git.repoValid(subRS, subGen) && !subRS.closed && subRS.repo != nil
		now := time.Now()
		firstClickable := true
		ui.Scroll(c.Key("submodule-compare-scroll")).MaxHeight(theme.GitRebaseListHeight).
			Column().Gap(theme.Space10).AlignItems(ui.Stretch).Padding(0, theme.ScrollbarGutter, 0, 0).Children(func() {
			w.submoduleCompareSection(c.Key("added"), p, d, subRS, canOpen, now,
				locales.GitSubmoduleCompareAdded(submoduleCompareCountLabel(len(result.added), result.addedMore)),
				result.added, result.addedMore, &firstClickable)
			w.submoduleCompareSection(c.Key("missing"), p, d, subRS, canOpen, now,
				locales.GitSubmoduleCompareMissing(submoduleCompareCountLabel(len(result.missing), result.missingMore)),
				result.missing, result.missingMore, &firstClickable)
		})
	}
	w.showGitFormFor(subRS, d)
	recorded, checked := sub.Recorded, sub.Checked
	gitFormRead(w, d, func(repo *gitx.Repo, ctx context.Context) (submoduleCompareResult, error) {
		res := readSubmoduleComparison(ctx, repo, recorded, checked, submoduleCompareLimit)
		return res, res.err
	}, func(res submoduleCompareResult, err error) {
		loading = false
		result = res
		if err != nil {
			d.err = gitMessage(err)
		}
	})
}

func (w *Workbench) submoduleCompareSection(
	c *ui.Context, p *theme.Palette, d *formDialog, subRS *repoState, canOpen bool, now time.Time,
	heading string, commits []gitx.LogCommit, hasMore bool, firstClickable *bool,
) {
	ui.Column(c).Gap(theme.Space4).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c, heading).FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).TextColor(p.Text2)
		if len(commits) == 0 {
			ui.Text(c, locales.GitSubmoduleCompareNone()).FontSize(theme.FontUI).TextColor(p.Text3).
				Padding(theme.Space4, theme.Space6)
			return
		}
		for _, commit := range commits {
			cm := commit
			btn := ui.ButtonBase(c.Key("cm-"+cm.Hash)).Row().Height(theme.GitGraphRowHeight).
				Padding(0, theme.Space6).Gap(theme.Space6).Justify(ui.Start).AlignItems(ui.Center).
				Radius(theme.RadiusS).Label(cm.Short + " " + cm.Subject).Tooltip(commitTooltip(cm, now))
			setButtonDisabled(btn, !canOpen)
			if canOpen {
				if *firstClickable {
					btn.AutoFocus()
					*firstClickable = false
				}
				if btn.Hovered() || btn.Pressed() {
					btn.Background(p.Hover)
				}
				btn.OnClick(func() {
					w.dismissForm(d)
					w.openSubmoduleCommitInLog(subRS, cm)
				})
			}
			hashColor, subjColor, metaColor := p.Text2, p.Text, p.Text2
			if !canOpen {
				hashColor, subjColor, metaColor = p.Text3, p.Text3, p.Text3
			}
			btn.Children(func() {
				gitLogCell(c, hashColor, cm.Short, theme.GitLogHashWidth).Font(theme.CodeFont).Shrink(0)
				ui.Text(c, cm.Subject).FontSize(theme.FontCaption).TextColor(subjColor).SingleLine().MinWidth(0).Grow(1)
				gitLogCell(c, metaColor, cm.Author, theme.GitLogAuthorWidth)
				gitLogCell(c, metaColor, relTime(cm.When, now), theme.GitLogDateWidth).Tooltip(historyDisplayDate(cm.When))
			})
		}
		if hasMore {
			ui.Text(c, locales.GitSubmoduleCompareMore()).FontSize(theme.FontCaption).TextColor(p.Text3).
				Padding(theme.Space4, theme.Space6)
		}
	})
}

func (w *Workbench) openSubmoduleCommitInLog(subRS *repoState, cm gitx.LogCommit) {
	if subRS == nil || subRS.closed || subRS.repo == nil {
		return
	}
	w.bindGitLogRepo(subRS)
	w.showGitLog()
	entry := gitLogEntry{repo: subRS, commit: cm}
	w.selectGitLogEntry(entry)
	cp := entry
	w.git.log.pendingJumpEntry = &cp
	w.loadGitLog(true, false)
	w.loadGitLogMetadata()
}
