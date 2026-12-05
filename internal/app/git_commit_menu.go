package app

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type gitCommitCheck struct {
	headHash   string
	details    map[string]gitx.CommitDetail
	head       []gitx.LogCommit
	onHead     map[string]int
	mergeRange bool
	resetErr   error
	err        error
}

func gitCommitHashes(commits []gitx.LogCommit, oldestFirst bool) []string {
	hashes := make([]string, len(commits))
	for i, cm := range commits {
		hashes[i] = cm.Hash
	}
	if oldestFirst {
		slices.Reverse(hashes)
	}
	return hashes
}

func (w *Workbench) gitCommitMenu(commits []gitx.LogCommit) []menuEntry {
	rs := w.gitLogSingleRepo()
	if rs == nil {
		rs = w.git.repoState
	}
	entries := make([]gitLogEntry, len(commits))
	for i, cm := range commits {
		entries[i] = gitLogEntry{repo: rs, commit: cm}
	}
	return w.gitCommitMenuForEntries(entries)
}

func (w *Workbench) gitCommitMenuForEntries(entries []gitLogEntry) []menuEntry {
	if len(entries) == 0 {
		return nil
	}
	fallback := w.gitLogSingleRepo()
	if fallback == nil {
		fallback = w.git.repoState
	}
	rs, sameRepo := commonEntryRepo(entries, fallback)
	if !sameRepo {
		return w.gitMixedRepoCommitEntries(entries)
	}
	commits := gitLogEntryCommits(entries)
	w.loadEditorGitHostingFor(rs)
	check := w.requestGitCommitCheckFor(rs, commits)
	gen := rs.gen
	return []menuEntry{{Dynamic: func() []menuEntry {
		if !w.git.repoValid(rs, gen) || rs.closed {
			return nil
		}
		return w.gitCommitEntriesFor(rs, commits, check)
	}}}
}

func (w *Workbench) gitMixedRepoCommitEntries(entries []gitLogEntry) []menuEntry {
	commits := gitLogEntryCommits(entries)
	reason := locales.GitLogMixedRepos()
	disabled := func(id, label string, icon *ui.SVG, danger bool) menuEntry {
		return menuEntry{Icon: icon, Label: label, Shortcut: w.shortcut(id).Text, Action: id, Disabled: true, Note: reason, Danger: danger}
	}
	return []menuEntry{
		{Icon: icons.Copy, Label: locales.GitCopyHash(), Do: func() { w.copyGitLogHashes(commits) }},
		{Icon: icons.Copy, Label: locales.GitCopyMessage(), Do: func() { w.copyGitLogEntryMessages(entries) }},
		{Sep: true},
		disabled("git.cherryPick", locales.GitLogCherryPick(), icons.Add, false),
		disabled("git.revertCommit", locales.GitLogRevert(), icons.Discard, false),
		{Sep: true},
		disabled("git.resetToCommit", locales.GitLogReset(), icons.Discard, false),
		disabled("git.rewordCommit", locales.GitLogReword(), icons.Edit, false),
		disabled("git.fixupCommit", locales.GitLogFixupTo(), icons.MergeApplyOurs, false),
		disabled("git.squashCommit", locales.GitLogSquashTo(), icons.MergeApplyTheirs, false),
		disabled("git.dropCommit", locales.GitLogDrop(), icons.Delete, true),
		disabled("git.interactiveRebase", locales.GitLogInteractive(), icons.Branch, false),
	}
}

func (w *Workbench) requestGitCommitCheck(commits []gitx.LogCommit) *gitCommitCheck {
	rs := w.gitLogSingleRepo()
	if rs == nil {
		rs = w.git.repoState
	}
	return w.requestGitCommitCheckFor(rs, commits)
}

func (w *Workbench) requestGitCommitCheckFor(rs *repoState, commits []gitx.LogCommit) *gitCommitCheck {
	s := &w.git.log
	if len(commits) == 0 || rs == nil || rs.closed || rs.repo == nil {
		return nil
	}
	hashes := gitCommitHashes(commits, false)
	key := gitLogRepoKey(rs) + "\x00" + rs.status.Head + ":" + strings.Join(hashes, ":")
	if s.menuKey == key && s.menuRepo == rs {
		return s.menuCheck
	}
	c := &gitCommitCheck{}
	s.menuKey, s.menuCheck, s.menuAction, s.menuRepo = key, c, "", rs
	repo, ctx, gen, head := rs.repo, rs.ctx, rs.gen, rs.status.Head
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		result := readGitCommitCheck(ctx, repo, hashes)
		result.headHash = head
		w.updateRepo(rs, gen, func() {
			if key != s.menuKey || s.menuCheck != c || s.menuRepo != rs {
				return
			}
			*c = result
			if c.err != nil {
				w.logf(outputGit, true, locales.OutputGitCommandFailed("log", gitMessage(c.err)))
			}
			if action := s.menuAction; action != "" {
				s.menuAction = ""
				curEntries := w.gitActionEntries()
				curRepo, ok := commonEntryRepo(curEntries, w.git.repoState)
				if ok && curRepo == rs && slices.Equal(hashes, gitCommitHashes(gitLogEntryCommits(curEntries), false)) {
					w.runCheckedGitLogActionFor(rs, action, commits, c)
				}
			}
		})
	}()
	return c
}

func readGitCommitCheck(ctx context.Context, repo *gitx.Repo, hashes []string) gitCommitCheck {
	r := gitCommitCheck{details: make(map[string]gitx.CommitDetail), onHead: make(map[string]int)}
	for _, hash := range hashes {
		d, err := repo.CommitDetails(ctx, hash)
		if err != nil {
			r.err = err
			return r
		}
		r.details[hash] = d
	}
	pending := make(map[string]bool, len(hashes))
	for _, hash := range hashes {
		pending[hash] = true
	}
	for skip := 0; len(pending) > 0; {
		page, err := repo.Log(ctx, gitx.LogOptions{Scope: gitx.LogHead, Skip: skip, Limit: gitHistoryPageSize})
		if err != nil {
			r.err = err
			return r
		}
		for _, cm := range page.Commits {
			if len(cm.Parents) > 1 {
				r.mergeRange = true
			}
			if pending[cm.Hash] {
				r.onHead[cm.Hash] = len(r.head)
				delete(pending, cm.Hash)
			}
			r.head = append(r.head, cm)
			if len(pending) == 0 {
				break
			}
		}
		if !page.HasMore {
			break
		}
		skip += len(page.Commits)
	}
	if len(hashes) == 1 {
		_, r.resetErr = repo.RebasePlan(ctx, hashes[0])
	}
	return r
}

func gitCommitDisable(g *gitState, check *gitCommitCheck, commits []gitx.LogCommit, action string) string {
	return gitCommitDisableFor(g.repoState, check, commits, action)
}

func gitCommitDisableFor(rs *repoState, check *gitCommitCheck, commits []gitx.LogCommit, action string) string {
	if rs == nil {
		return locales.GitNotRepoTitle()
	}
	if rs.conflicts > 0 {
		return locales.GitConflictNotice()
	}
	if rs.integrationBlocked() || rs.writeBlocked() {
		return locales.GitOperationInProgress()
	}
	if check == nil || check.details == nil {
		return locales.GitLogCheckingCommit()
	}
	if check.err != nil {
		return shortMessage(check.err)
	}
	for _, cm := range commits {
		d := check.details[cm.Hash]
		if action == "git.cherryPick" || action == "git.revertCommit" {
			if len(d.Parents) > 1 {
				return locales.GitLogMergeRange()
			}
			continue
		}
		if action == "git.resetToCommit" {
			if rs.status.Detached || rs.status.Head == "" {
				return locales.GitLogOutsideBranch()
			}
			if errors.Is(check.resetErr, gitx.ErrMergesInRange) {
				return locales.GitLogMergeRange()
			}
			if check.resetErr != nil {
				return shortMessage(check.resetErr)
			}
			continue
		}
		if _, ok := check.onHead[cm.Hash]; !ok || rs.status.Detached {
			return locales.GitLogOutsideBranch()
		}
		if len(d.Parents) == 0 && (action == "git.interactiveRebase" || action == "git.squashCommit") {
			return locales.GitLogRootRebase()
		}
	}
	if action != "git.cherryPick" && action != "git.revertCommit" && action != "git.resetToCommit" && check.mergeRange {
		return locales.GitLogMergeRange()
	}
	return ""
}

func (w *Workbench) gitCommitEntries(commits []gitx.LogCommit, check *gitCommitCheck) []menuEntry {
	rs := w.gitLogSingleRepo()
	if rs == nil {
		rs = w.git.repoState
	}
	return w.gitCommitEntriesFor(rs, commits, check)
}

func (w *Workbench) gitCommitEntriesFor(rs *repoState, commits []gitx.LogCommit, check *gitCommitCheck) []menuEntry {
	if len(commits) == 0 {
		return nil
	}
	if rs == nil {
		rs = w.git.repoState
	}
	cm := commits[0]
	entries := []menuEntry{
		{Icon: icons.Copy, Label: locales.GitCopyHash(), Do: func() { w.copyGitLogHashes(commits) }},
		{Icon: icons.Copy, Label: locales.GitCopyMessage(), Do: func() { w.copyGitLogMessagesFor(rs, commits) }},
	}
	single := len(commits) == 1
	if single {
		entries = append(entries, w.gitFileHistoryMenuFor(rs, cm)...)
	}
	if single {
		entries = append(entries, w.hostingCommitEntriesFor(rs, cm.Hash)...)
	}
	add := func(id string, label string, icon *ui.SVG, available, danger bool, run func()) {
		reason := gitCommitDisableFor(rs, check, commits, id)
		entries = append(entries, menuEntry{Icon: icon, Label: label, Shortcut: w.shortcut(id).Text, Action: id, Disabled: !available || reason != "", Note: reason, Danger: danger, Do: run})
	}
	entries = append(entries, menuEntry{Sep: true})
	add("git.cherryPick", locales.GitLogCherryPick(), icons.Add, true, false, func() { w.replayGitLogCommitsFor(rs, commits, true) })
	add("git.revertCommit", locales.GitLogRevert(), icons.Discard, true, false, func() { w.replayGitLogCommitsFor(rs, commits, false) })
	var legacy []menuEntry
	if single {
		legacy = w.commitRefMenuEntriesFor(rs, cm)
		entries = append(entries, menuEntry{Sep: true}, legacy[3], legacy[2], legacy[1])
	}
	entries = append(entries, menuEntry{Sep: true})
	add("git.resetToCommit", locales.GitLogReset(), icons.Discard, single, false, func() { w.openGitLogResetFor(rs, cm, check.headHash) })
	add("git.rewordCommit", locales.GitLogReword(), icons.Edit, single, false, func() { w.rewordGitLogCommitFor(rs, cm, check) })
	add("git.fixupCommit", locales.GitLogFixupTo(), icons.MergeApplyOurs, !single, false, func() { w.openGitLogCombineFor(rs, commits, check, false) })
	add("git.squashCommit", locales.GitLogSquashTo(), icons.MergeApplyTheirs, !single, false, func() { w.openGitLogCombineFor(rs, commits, check, true) })
	add("git.dropCommit", locales.GitLogDrop(), icons.Delete, true, true, func() { w.askDropGitLogCommitsFor(rs, commits, check) })
	add("git.interactiveRebase", locales.GitLogInteractive(), icons.Branch, single, false, func() { w.openGitRebaseEditorFor(rs, cm, check) })
	if single {
		entries = append(entries, legacy[4], menuEntry{Sep: true}, menuEntry{Icon: icons.Diff, Label: locales.GitLogCompareLocal(), Do: func() {
			w.openGitComparisonFor(rs, cm.Hash, "", cm.Short, locales.GitLogWorkingTree())
		}})
		if check != nil && check.err == nil && check.details != nil && rs != nil {
			if _, ok := check.onHead[cm.Hash]; !ok && rs.status.Head != "" {
				entries = append(entries, menuEntry{Icon: icons.Diff, Label: locales.GitLogCompareCurrent(), Do: func() {
					w.openGitComparisonFor(rs, "HEAD", cm.Hash, branchLabel(rs.status), cm.Short)
				}})
			}
		}
		if cm.IsHead && rs != nil && rs.hasLast && !rs.writeBlocked() {
			entries = append(entries, menuEntry{Sep: true}, menuEntry{Icon: icons.Discard, Label: locales.GitUndoCommitLabel(), Do: func() { w.undoCommitFor(rs) }})
		}
		if len(legacy) > 5 {
			entries = append(entries, menuEntry{Sep: true})
			entries = append(entries, legacy[5:]...)
		}
	}
	return entries
}

func (w *Workbench) copyGitLogHashes(commits []gitx.LogCommit) {
	if len(commits) == 0 {
		return
	}
	w.services.WriteClipboard(strings.Join(gitCommitHashes(commits, false), "\n"))
	if len(commits) == 1 {
		w.toast(locales.GitHashCopied(commits[0].Short))
	}
}

func (w *Workbench) copyGitLogMessages(commits []gitx.LogCommit) {
	rs := w.gitLogSingleRepo()
	if rs == nil {
		rs = w.git.repoState
	}
	w.copyGitLogMessagesFor(rs, commits)
}

func (w *Workbench) copyGitLogMessagesFor(rs *repoState, commits []gitx.LogCommit) {
	if rs == nil || rs.closed || rs.repo == nil {
		return
	}
	repo, ctx, gen := rs.repo, rs.ctx, rs.gen
	if ctx == nil {
		ctx = context.Background()
	}
	hashes := gitCommitHashes(commits, false)
	go func() {
		messages := make([]string, 0, len(hashes))
		for _, hash := range hashes {
			d, err := repo.CommitDetails(ctx, hash)
			if err != nil {
				w.updateRepo(rs, gen, func() {
					w.gitFailed(err, "show")
				})
				return
			}
			messages = append(messages, gitCommitMessage(d))
		}
		w.updateRepo(rs, gen, func() {
			w.services.WriteClipboard(strings.Join(messages, "\n\n"))
		})
	}()
}

func (w *Workbench) copyGitLogEntryMessages(entries []gitLogEntry) {
	type msgTask struct {
		rs   *repoState
		repo *gitx.Repo
		gen  uint64
		hash string
	}
	tasks := make([]msgTask, 0, len(entries))
	for _, e := range entries {
		rs := e.repo
		if rs == nil {
			rs = w.gitLogSingleRepo()
		}
		if rs == nil || rs.closed || rs.repo == nil {
			continue
		}
		tasks = append(tasks, msgTask{rs: rs, repo: rs.repo, gen: rs.gen, hash: e.commit.Hash})
	}
	if len(tasks) == 0 {
		return
	}
	ctx := w.trust.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		messages := make([]string, 0, len(tasks))
		for _, t := range tasks {
			d, err := t.repo.CommitDetails(ctx, t.hash)
			if err != nil {
				w.update(func() { w.gitFailed(err, "show") })
				return
			}
			messages = append(messages, gitCommitMessage(d))
		}
		w.update(func() {
			for _, t := range tasks {
				if !w.git.repoValid(t.rs, t.gen) {
					return
				}
			}
			w.services.WriteClipboard(strings.Join(messages, "\n\n"))
		})
	}()
}

func gitCommitMessage(d gitx.CommitDetail) string {
	if d.Body == "" {
		return d.Subject
	}
	return d.Subject + "\n\n" + d.Body
}

func (w *Workbench) replayGitLogCommits(commits []gitx.LogCommit, cherry bool) {
	w.replayGitLogCommitsFor(w.git.repoState, commits, cherry)
}

func (w *Workbench) replayGitLogCommitsFor(rs *repoState, commits []gitx.LogCommit, cherry bool) {
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil {
		return
	}
	gen := rs.gen
	command := "revert"
	if cherry {
		command = "cherry-pick"
	}
	hashes := gitCommitHashes(commits, cherry)
	w.startGitLogMutationFor(rs, command, func(ctx context.Context, repo *gitx.Repo) error {
		if cherry {
			return repo.CherryPick(ctx, hashes...)
		}
		return repo.Revert(ctx, hashes...)
	}, func(err error) {
		if w.git.repoValid(rs, gen) {
			w.gitIntegrationDoneFor(rs, err, command, locales.GitLogRewriteDone())
		}
	})
}

func (w *Workbench) startGitLogMutation(command string, run gitMutation, done func(error)) bool {
	return w.startGitLogMutationFor(w.git.repoState, command, run, done)
}

func (w *Workbench) startGitLogMutationFor(rs *repoState, command string, run gitMutation, done func(error)) bool {
	if rs == nil {
		return false
	}
	if rs.conflicts > 0 {
		w.toast(locales.GitConflictNotice())
		return false
	}
	return w.startGitMutationFor(rs, command, true, run, done)
}

func (w *Workbench) gitLogToolbar(c *ui.Context, p *theme.Palette) {
	w.gitLogActionButton(c, p, "git.log.focusFilter", icons.Search)
	w.gitLogActionButton(c, p, "git.log.copyHash", icons.Copy)
	entries := w.git.log.selectedEntries(w.gitLogSingleRepo())
	more := IconButton{Icon: icons.More, Label: locales.ActionMore(), Disabled: len(entries) == 0}.
		Build(c.Key("git-log-actions"))
	w.popupMenu(c, p, more, popupMenuOptions{
		ID:        "git-log-actions",
		At:        ui.AnchorBottomEnd,
		Self:      ui.AnchorTopEnd,
		MarginTop: theme.Space4,
		MaxHeight: theme.MenuMaxHeight,
	}, func() []menuEntry {
		return w.gitCommitMenuForEntries(w.git.log.selectedEntries(w.gitLogSingleRepo()))
	})
}

func (w *Workbench) gitLogActionButton(c *ui.Context, p *theme.Palette, id string, icon *ui.SVG) {
	disabled, _ := w.gitActionDisabled(id)
	IconButton{Icon: icon, Label: actionName(id), Keys: w.shortcut(id), Disabled: disabled}.Build(c.Key(id)).OnClick(func() { w.run(id) })
}
