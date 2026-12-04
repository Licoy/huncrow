package app

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) selectedGitChanges() []gitx.FileStatus {
	return changeItemFiles(w.selectedGitChangeItems())
}

func (w *Workbench) selectedGitChangeItems() []gitChangeItem {
	g := &w.git
	repos := g.changeViewRepos()
	multi := len(repos) >= 2
	var items []gitChangeItem
	for _, rs := range repos {
		var files []gitx.FileStatus
		for _, f := range rs.status.Files {
			if g.changesSelection.paths[gitChangeKey(rs, f.Path, multi)] {
				files = append(files, f)
			}
		}
		slices.SortFunc(files, func(a, b gitx.FileStatus) int { return strings.Compare(a.Path, b.Path) })
		for _, f := range files {
			items = append(items, gitChangeItem{repo: rs, file: f})
		}
	}
	return items
}

func allItemReposBusy(items []gitChangeItem) bool {
	if len(items) == 0 {
		return false
	}
	for _, it := range items {
		if it.repo != nil && !it.repo.busy {
			return false
		}
	}
	return true
}

func allMatchingReposBusy(items []gitChangeItem, match func(gitx.FileStatus) bool) bool {
	matched := false
	for _, it := range items {
		if !match(it.file) {
			continue
		}
		matched = true
		if it.repo != nil && !it.repo.busy {
			return false
		}
	}
	return matched
}

func (w *Workbench) changeRowMenu(row gitChangeRow) []menuEntry {
	if row.repoHeader() || row.directory() {
		items := row.items
		if len(items) == 0 {
			items = wrapChangeItems(w.git.rowRepo(row), row.files)
		}
		return w.gitChangeItemsMenu(items)
	}
	key := row.rowKey()
	selection := &w.git.changesSelection
	if !selection.paths[key] {
		selection.choose([]string{key}, 0, false, false)
	}
	return w.gitChangeItemsMenu(w.selectedGitChangeItems())
}

func (w *Workbench) gitChangeMenu(files []gitx.FileStatus) []menuEntry {
	return w.gitChangeItemsMenu(wrapChangeItems(w.git.repoState, files))
}

func (w *Workbench) gitChangeItemsMenu(items []gitChangeItem) []menuEntry {
	files := changeItemFiles(items)
	cap := gitCapabilities(files)
	groups := groupChangesByRepo(items, w.git.orderedOpenRepos())
	var entries []menuEntry
	var subItems []gitChangeItem
	for _, it := range items {
		if it.file.Submodule {
			subItems = append(subItems, it)
		}
	}
	if len(subItems) > 0 {
		if len(items) == 1 && items[0].file.Submodule {
			sub := items[0]
			entries = append(entries, menuEntry{
				Icon:  icons.Repo,
				Label: locales.GitSubmoduleOpenRepo(),
				Do:    func() { w.openSubmoduleRepoFor(sub.repo, sub.file) },
			})
			if cmpEntry, ok := w.submoduleCompareMenuEntry(sub.repo, sub.file); ok {
				entries = append(entries, cmpEntry)
			}
		}
		subGroups := groupChangesByRepo(subItems, w.git.orderedOpenRepos())
		subBlocked := true
		for _, grp := range subGroups {
			if !grp.repo.writeBlocked() {
				subBlocked = false
				break
			}
		}
		entries = append(entries,
			menuEntry{
				Icon:     icons.Pull,
				Label:    locales.GitSubmoduleUpdateOne(),
				Disabled: subBlocked,
				Do: func() {
					for _, grp := range subGroups {
						if paths := submodulePathsFromFiles(grp.files); len(paths) > 0 {
							w.runSubmoduleUpdateFor(grp.repo, gitx.SubmoduleUpdateOptions{Paths: paths, Init: true, Recursive: true})
						}
					}
				},
			},
			menuEntry{
				Icon:     icons.Sync,
				Label:    locales.GitSubmoduleSyncURL(),
				Disabled: subBlocked,
				Do: func() {
					for _, grp := range subGroups {
						if paths := submodulePathsFromFiles(grp.files); len(paths) > 0 {
							w.runSubmoduleSyncFor(grp.repo, paths, true)
						}
					}
				},
			},
			menuEntry{Sep: true},
		)
	}
	if conflicts := w.gitConflictMenuForItems(items); len(conflicts) > 0 {
		entries = append(entries, conflicts...)
		entries = append(entries, menuEntry{Sep: true})
	}
	stageBusy := allMatchingReposBusy(items, func(f gitx.FileStatus) bool { return !f.Conflict && checkOf(f) != ui.CheckOn })
	unstageBusy := allMatchingReposBusy(items, func(f gitx.FileStatus) bool { return !f.Conflict && f.Index != '?' && f.Index != '.' })
	rollbackBusy := allMatchingReposBusy(items, func(f gitx.FileStatus) bool { return !f.Conflict })
	untrackedBusy := allMatchingReposBusy(items, func(f gitx.FileStatus) bool { return f.Index == '?' })
	stashDisabled := len(groups) != 1 || len(items) == 0 || groups[0].repo.writeBlocked()
	return append(entries,
		menuEntry{Icon: icons.Add, Label: locales.GitStage(), Disabled: stageBusy || !cap.stage, Do: func() { w.stageChangeItems(items, false) }},
		menuEntry{Icon: icons.Minus, Label: locales.GitUnstage(), Disabled: unstageBusy || !cap.unstage, Do: func() { w.stageChangeItems(items, true) }},
		menuEntry{Icon: icons.Diff, Label: locales.GitShowDiff(), Shortcut: w.shortcut("git.showChangesDiff").Text, Disabled: !cap.diff, Do: func() { w.showGitChangeItemDiffs(items) }},
		menuEntry{Icon: icons.OpenFile, Label: locales.GitOpenFile(), Shortcut: w.shortcut("git.openChangesFile").Text, Disabled: !cap.open, Do: func() { w.openGitChangeItemFiles(items) }},
		menuEntry{Icon: icons.Recent, Label: locales.GitStashSelected(), Disabled: stashDisabled, Do: func() {
			if len(groups) == 1 {
				w.openStashFormFor(groups[0].repo, stashChangePaths(groups[0].files))
			}
		}},
		menuEntry{Icon: icons.Discard, Label: locales.GitRollbackMenu(), Shortcut: w.shortcut("git.rollbackChanges").Text, Danger: true, Disabled: rollbackBusy || !cap.rollback, Do: func() { w.rollbackGitChangeItems(items) }},
		menuEntry{Sep: true},
		w.aiGitChangesMenuEntry(items),
		menuEntry{Sep: true},
		menuEntry{Icon: icons.Copy, Label: locales.ActionCopyPath(), Disabled: len(items) == 0, Do: func() { w.copyGitChangeItemPaths(items, true) }},
		menuEntry{Icon: icons.Copy, Label: locales.ActionCopyRelativePath(), Disabled: len(items) == 0, Do: func() { w.copyGitChangeItemPaths(items, false) }},
		menuEntry{Icon: icons.Files, Label: locales.ActionRevealInFiles(), Disabled: !cap.reveal, Do: func() { w.revealGitChangeItems(items) }},
		menuEntry{Label: locales.GitIgnore(), Disabled: untrackedBusy || !cap.ignore, Sub: []menuEntry{
			{Label: locales.GitIgnoreFile(), Do: func() { w.ignoreGitChangeItems(items, false) }},
			{Label: locales.GitIgnoreExtension(), Disabled: !cap.extension, Do: func() { w.ignoreGitChangeItems(items, true) }},
		}},
		menuEntry{Icon: icons.Delete, Label: locales.ActionDelete(), Disabled: untrackedBusy || !cap.delete, Danger: true, Do: func() { w.deleteGitChangeItems(items) }},
	)
}

func stashChangePaths(files []gitx.FileStatus) []string {
	var paths []string
	for _, file := range files {
		paths = append(paths, file.Path)
		if file.OrigPath != "" {
			paths = append(paths, file.OrigPath)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func (w *Workbench) stageChanges(files []gitx.FileStatus, unstage bool) {
	w.stageChangeItems(wrapChangeItems(w.git.repoState, files), unstage)
}

func (w *Workbench) stageChangeItems(items []gitChangeItem, unstage bool) {
	groups := groupChangesByRepo(items, w.git.orderedOpenRepos())
	type stageJob struct {
		rs    *repoState
		name  string
		paths []string
	}
	var jobs []stageJob
	for _, grp := range groups {
		rs := grp.repo
		if rs == nil || rs.busy || rs.repo == nil {
			continue
		}
		var paths []string
		for _, f := range grp.files {
			cap := gitCapabilities([]gitx.FileStatus{f})
			if rs.pending[f.Path] || (unstage && !cap.unstage) || (!unstage && !cap.stage) {
				continue
			}
			paths = append(paths, f.Path)
			if unstage && f.OrigPath != "" {
				paths = append(paths, f.OrigPath)
			}
		}
		if len(paths) > 0 {
			jobs = append(jobs, stageJob{rs: rs, name: rs.displayName(), paths: paths})
		}
	}
	if len(jobs) == 0 {
		return
	}
	op := "stage"
	if unstage {
		op = "unstage"
	}
	if len(jobs) == 1 {
		job := jobs[0]
		job.rs.busy = true
		w.gitWriteFor(job.rs, func(ctx context.Context, r *gitx.Repo) error {
			if unstage {
				return r.Unstage(ctx, job.paths...)
			}
			return r.Stage(ctx, job.paths...)
		}, func(err error) {
			job.rs.busy = false
			w.gitFailed(err, op)
		})
		return
	}
	w.bumpCommitAIScope()
	remaining := len(jobs)
	var failed []string
	for _, job := range jobs {
		rs, paths, name := job.rs, job.paths, job.name
		rs.busy = true
		gen, repo, ctx := rs.gen, rs.repo, rs.ctx
		resume := rs.autoFetch.pauseWrite()
		go func() {
			defer resume()
			var err error
			if unstage {
				err = repo.Unstage(ctx, paths...)
			} else {
				err = repo.Stage(ctx, paths...)
			}
			res := rs.read(ctx, repo)
			w.update(func() {
				if w.git.repoValid(rs, gen) {
					rs.busy = false
					if err == nil {
						w.bumpCommitAIScope()
					}
					w.applyStatus(rs, res)
				}
				if err != nil && !errors.Is(err, context.Canceled) {
					w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(name, op, gitMessage(err)))
					failed = append(failed, name)
				}
				remaining--
				if remaining == 0 && len(failed) > 0 {
					w.toast(locales.GitMultiRepoActionFailed(strings.Join(failed, ", ")))
				}
			})
		}()
	}
}

func (w *Workbench) toggleSelectedGitChanges() {
	items := w.selectedGitChangeItems()
	cap := gitCapabilities(changeItemFiles(items))
	w.stageChangeItems(items, !cap.stage)
}

func (w *Workbench) showGitChangeDiffs(files []gitx.FileStatus) {
	w.showGitChangeItemDiffs(wrapChangeItems(w.git.repoState, files))
}

func (w *Workbench) showGitChangeItemDiffs(items []gitChangeItem) {
	if len(items) == 1 && items[0].file.Submodule {
		if items[0].file.Conflict {
			w.openMergeConflictFor(items[0].repo, items[0].file.Path)
		} else {
			w.openSubmoduleRepoFor(items[0].repo, items[0].file)
		}
		return
	}
	for _, it := range items {
		if it.file.Submodule {
			continue
		}
		w.openGitFileDiffFor(it.repo, it.file)
		if len(items) > 1 {
			w.pinGitFileDiffFor(it.repo, it.file)
		}
	}
}

func (w *Workbench) openGitChangeFiles(files []gitx.FileStatus) {
	w.openGitChangeItemFiles(wrapChangeItems(w.git.repoState, files))
}

func (w *Workbench) openGitChangeItemFiles(items []gitChangeItem) {
	if len(items) == 1 && items[0].file.Submodule {
		if items[0].file.Conflict {
			w.openMergeConflictFor(items[0].repo, items[0].file.Path)
		} else {
			w.openSubmoduleRepoFor(items[0].repo, items[0].file)
		}
		return
	}
	for _, it := range items {
		if it.file.Submodule {
			continue
		}
		w.openGitChangeFileFor(it.repo, it.file)
	}
}

func (w *Workbench) rollbackGitChanges(files []gitx.FileStatus) {
	w.rollbackGitChangeItems(wrapChangeItems(w.git.repoState, files))
}

func (w *Workbench) rollbackGitChangeItems(items []gitChangeItem) {
	w.askDiscardItems(items)
}

func (w *Workbench) copyGitChangePaths(files []gitx.FileStatus, absolute bool) {
	w.copyGitChangeItemPaths(wrapChangeItems(w.git.repoState, files), absolute)
}

func (w *Workbench) copyGitChangeItemPaths(items []gitChangeItem, absolute bool) {
	paths := make([]string, 0, len(items))
	for _, it := range items {
		rs := it.repo
		if rs == nil {
			rs = w.git.repoState
		}
		p := it.file.Path
		if absolute {
			p = rs.absPath(it.file.Path)
		}
		paths = append(paths, p)
	}
	w.services.WriteClipboard(strings.Join(paths, "\n"))
}

func (w *Workbench) revealGitChanges(files []gitx.FileStatus) {
	w.revealGitChangeItems(wrapChangeItems(w.git.repoState, files))
}

func (w *Workbench) revealGitChangeItems(items []gitChangeItem) {
	if w.ws == nil {
		return
	}
	for i := len(items) - 1; i >= 0; i-- {
		if gitChangeHasWorktree(items[i].file) {
			rs := items[i].repo
			if rs == nil {
				rs = w.git.repoState
			}
			w.revealPath(rs.absPath(items[i].file.Path))
		}
	}
}

var gitIgnoreEscapes = strings.NewReplacer("\\", "\\\\", "*", "\\*", "?", "\\?", "[", "\\[", " ", "\\ ")

func gitIgnorePatterns(files []gitx.FileStatus, extension bool) []string {
	var patterns []string
	for _, f := range files {
		if f.Index != '?' {
			continue
		}
		pattern := "/" + gitIgnoreEscapes.Replace(f.Path)
		if extension {
			ext := path.Ext(f.Path)
			if ext == "" || ext == "." {
				continue
			}
			pattern = "*" + gitIgnoreEscapes.Replace(ext)
		}
		patterns = append(patterns, pattern)
	}
	slices.Sort(patterns)
	return slices.Compact(patterns)
}

func (w *Workbench) ignoreGitChanges(files []gitx.FileStatus, extension bool) {
	w.ignoreGitChangeItems(wrapChangeItems(w.git.repoState, files), extension)
}

func (w *Workbench) ignoreGitChangeItems(items []gitChangeItem, extension bool) {
	groups := groupChangesByRepo(items, w.git.orderedOpenRepos())
	type ignoreJob struct {
		rs       *repoState
		name     string
		patterns []string
	}
	var jobs []ignoreJob
	for _, grp := range groups {
		rs := grp.repo
		patterns := gitIgnorePatterns(grp.files, extension)
		if rs == nil || rs.busy || rs.repo == nil || len(patterns) == 0 {
			continue
		}
		jobs = append(jobs, ignoreJob{rs: rs, name: rs.displayName(), patterns: patterns})
	}
	if len(jobs) == 0 {
		return
	}
	if len(jobs) == 1 {
		job := jobs[0]
		job.rs.busy = true
		w.gitWriteFor(job.rs, func(ctx context.Context, r *gitx.Repo) error {
			return r.Ignore(ctx, job.patterns...)
		}, func(err error) {
			job.rs.busy = false
			w.gitFailed(err, "ignore")
		})
		return
	}
	remaining := len(jobs)
	var failed []string
	for _, job := range jobs {
		rs, patterns, name := job.rs, job.patterns, job.name
		rs.busy = true
		gen, repo, ctx := rs.gen, rs.repo, rs.ctx
		resume := rs.autoFetch.pauseWrite()
		go func() {
			defer resume()
			err := repo.Ignore(ctx, patterns...)
			res := rs.read(ctx, repo)
			w.update(func() {
				if w.git.repoValid(rs, gen) {
					rs.busy = false
					w.applyStatus(rs, res)
				}
				if err != nil && !errors.Is(err, context.Canceled) {
					w.logf(outputGit, true, locales.OutputGitRepoCommandFailed(name, "ignore", gitMessage(err)))
					failed = append(failed, name)
				}
				remaining--
				if remaining == 0 && len(failed) > 0 {
					w.toast(locales.GitMultiRepoActionFailed(strings.Join(failed, ", ")))
				}
			})
		}()
	}
}

func (w *Workbench) deleteGitChanges(files []gitx.FileStatus) {
	w.deleteGitChangeItems(wrapChangeItems(w.git.repoState, files))
}

func (w *Workbench) deleteGitChangeItems(items []gitChangeItem) {
	var paths []string
	for _, it := range items {
		if it.file.Index == '?' {
			rs := it.repo
			if rs == nil {
				rs = w.git.repoState
			}
			paths = append(paths, rs.absPath(it.file.Path))
		}
	}
	if len(paths) == 1 {
		w.trash(paths[0])
	} else if len(paths) > 1 && w.ws != nil {
		gen := w.wsGen
		w.ask = &askRequest{
			title: locales.ConfirmTrashTitle(strings.Join(gitChangeBaseNames(paths), ", ")),
			body:  locales.ConfirmTrashBody(), confirm: locales.ActionDelete(), danger: true, open: true,
			do: func() {
				if gen == w.wsGen {
					w.movePathsToTrash(paths)
				}
			},
		}
	}
}

func gitChangeBaseNames(paths []string) []string {
	names := make([]string, 0, len(paths))
	for _, file := range paths {
		names = append(names, filepath.Base(file))
	}
	return names
}

type gitLineCount struct{ added, deleted int }

func (w *Workbench) loadGitLineCounts() {
	g := &w.git
	if g.changesCancel != nil {
		g.changesCancel()
		g.changesCancel = nil
	}
	g.changesCountSeq++
	seq := g.changesCountSeq
	repos := g.changeViewRepos()
	multi := len(repos) >= 2
	type countTask struct {
		rs   *repoState
		repo *gitx.Repo
		gen  uint64
		path string
		key  string
	}
	var tasks []countTask
	var parentCtx context.Context
	for _, rs := range repos {
		if rs == nil || rs.repo == nil || rs.ctx == nil {
			continue
		}
		if parentCtx == nil {
			parentCtx = rs.ctx
		}
		for _, f := range rs.trackedFiles {
			if checkOf(f) == ui.CheckMixed {
				tasks = append(tasks, countTask{
					rs:   rs,
					repo: rs.repo,
					gen:  rs.gen,
					path: f.Path,
					key:  gitChangeKey(rs, f.Path, multi),
				})
			}
		}
	}
	if len(tasks) == 0 {
		g.changesCounts = nil
		return
	}
	if w.trust.ctx != nil {
		parentCtx = w.trust.ctx
	}
	ctx, cancel := context.WithCancel(parentCtx)
	g.changesCancel = cancel
	enc := w.fallbackEncoding()
	go func() {
		defer cancel()
		counts := map[string]gitLineCount{}
		var failures []error
		for _, task := range tasks {
			if ctx.Err() != nil {
				return
			}
			from, err := task.repo.FileVersions(ctx, task.path)
			if err != nil {
				if !errors.Is(err, context.Canceled) && !errors.Is(err, gitx.ErrChanged) {
					failures = append(failures, err)
				}
				continue
			}
			old, a := blobText(task.path, from.Head, enc)
			new, b := blobText(task.path, from.Worktree, enc)
			if !a || !b {
				continue
			}
			var count gitLineCount
			for _, h := range gitx.LineChanges(old, new) {
				count.added += h.Count
				count.deleted += h.BaseCount
			}
			counts[task.key] = count
		}
		w.update(func() {
			if seq != g.changesCountSeq {
				return
			}
			valid := make(map[string]gitLineCount, len(counts))
			for _, task := range tasks {
				if !w.git.repoValid(task.rs, task.gen) {
					continue
				}
				if c, ok := counts[task.key]; ok {
					valid[task.key] = c
				}
			}
			g.changesCounts = valid
			for _, err := range failures {
				w.logf(outputGit, true, locales.OutputGitCommandFailed("diff", gitMessage(err)))
			}
		})
	}()
}
