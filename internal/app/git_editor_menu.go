package app

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/locales"
)

type gitFileTarget struct {
	repo              *repoState
	file, rel, reason string
	directory         bool
	tab               *docTab
}

func (w *Workbench) gitFileTarget(file string, directory bool, t *docTab) gitFileTarget {
	out := gitFileTarget{file: file, directory: directory, tab: t}
	if file == "" {
		out.reason = locales.GitFileUnavailable()
		return out
	}
	rs := w.git.repoFor(file)
	if rs == nil {
		out.reason = locales.GitFileOutsideRepo()
		return out
	}
	rel, ok := rs.relPath(w.git.discovery.Repos, file)
	out.repo, out.rel = rs, rel
	if !ok || rel == "." && !directory {
		out.reason = locales.GitFileOutsideRepo()
		return out
	}
	if directory {
		return out
	}
	f := rs.byRel[rel]
	id := blameIdentity{repo: rs, repoGen: rs.gen, rel: rel, head: rs.status.Head, status: f}
	tracking := rs.treeTracking
	if t != nil && t.gitTracking.identity == id {
		tracking = t.gitTracking
	}
	out.reason = gitFileTrackingReason(rs.loaded, id, tracking)

	return out
}

func gitFileTrackingReason(loaded bool, id blameIdentity, tracking gitTracking) string {
	switch {
	case !loaded:
		return locales.GitLoading()
	case id.status.Index == '?':
		return locales.GitFileUntracked()
	case tracking.identity != id:
		return ""
	case tracking.pending:
		return locales.GitLoading()
	case tracking.err != nil:
		return locales.GitFailed(gitMessage(tracking.err))
	case tracking.known && !tracking.tracked:
		return locales.GitFileUntracked()
	}
	return ""
}

// Files absent from porcelain may be either clean or ignored. Verify the path
// when opening its menu and let the live menu update when the Git read returns.
func (w *Workbench) liveTreeRowMenu(file string) []menuEntry {
	target := w.gitFileTarget(file, w.isDir(file), w.tabFor(file))
	rs := target.repo
	if rs != nil && rs.repo != nil && !target.directory && target.reason == "" {
		id := blameIdentity{repo: rs, repoGen: rs.gen, rel: target.rel, head: rs.status.Head, status: rs.byRel[target.rel]}
		if id.status.Path == "" && rs.treeTracking.identity != id &&
			(target.tab == nil || target.tab.gitTracking.identity != id || !target.tab.gitTracking.known) {
			rs.treeTracking = gitTracking{identity: id, pending: true}
			repo, ctx := rs.repo, rs.ctx
			if ctx == nil {
				ctx = context.Background()
			}
			go func() {
				tracked, committed, err := readGitTracking(ctx, repo, id)
				w.updateRepo(rs, id.repoGen, func() {
					if rs.treeTracking.identity == id {
						rs.treeTracking = gitTracking{identity: id, known: true, tracked: tracked, committed: committed, err: err}
					}
				})
			}()
		}
	}
	// Only the Git submenu needs live updates. Build Paste on open: querying
	// clipboard formats during a GTK draw can stall the Wayland event loop.
	return w.treeRowMenuEntries(file)
}

func unavailableGitText(target gitFileTarget) string {
	if target.reason != "" {
		return target.reason
	}
	return locales.GitBlameTextOnly()
}

func (w *Workbench) annotateEntry(t *docTab) menuEntry {
	label := locales.GitAnnotate()
	if t != nil && t.blame.open {
		label = locales.GitAnnotateHide()
	}
	return w.gitFileMenuItem("git.annotate", label, icons.Blame, w.annotateDisabled(t), func() {
		w.toggleAnnotate(t)
	})
}

func (w *Workbench) gitFileMenuItem(id, label string, icon *ui.SVG, reason string, action func()) menuEntry {
	return menuEntry{Action: id, Label: label, Icon: icon, Shortcut: w.shortcut(id).Text,
		Disabled: reason != "", Note: reason, Do: action}
}

// gitHistoryEntry returns the top-level Git History context menu entry for t,
// or false when t has no associated file or shows a historical revision.
func (w *Workbench) gitHistoryEntry(t *docTab) (menuEntry, bool) {
	if t == nil || t.revision != nil || t.file() == "" {
		return menuEntry{}, false
	}
	target := w.gitFileTarget(t.file(), false, t)
	return w.gitFileMenuItem("git.fileHistory", locales.GitHistoryMenu(), icons.Recent, target.reason, func() {
		w.openFileHistory(target)
	}), true
}

func (w *Workbench) editorGitMenu(t *docTab) menuEntry {
	if t.revision != nil {
		return menuEntry{Icon: icons.Git, Label: locales.GitMenu(), Sub: []menuEntry{w.annotateEntry(t)}}
	}
	target := w.gitFileTarget(t.path, false, t)
	selectionReason := target.reason
	if selectionReason == "" && !editorHasNonEmptySelection(t.st) {
		selectionReason = locales.GitSelectionHistorySelectLines()
	}
	entries := []menuEntry{
		w.annotateEntry(t),
		w.gitFileMenuItem("git.fileHistory", locales.GitFileHistory(), icons.Recent, target.reason,
			func() { w.openFileHistory(target) }),
		w.gitFileMenuItem("git.selectionHistory", locales.GitSelectionHistoryMenu(), icons.Recent, selectionReason,
			func() { w.openSelectionHistory(t) }),
		{Sep: true},
	}
	entries = append(entries, w.gitFileCompareEntries(target)...)
	entries = append(entries, menuEntry{Sep: true})
	entries = append(entries, w.gitFileEditEntries(t, target)...)
	w.loadEditorGitHostingFor(target.repo)
	entries = append(entries, menuEntry{Dynamic: func() []menuEntry {
		links := w.editorHostingLinks(t, target)
		if len(links) == 0 {
			return nil
		}
		return []menuEntry{
			{Sep: true},
			w.gitFileMenuItem("git.openOnHosting", hostingOpenLabel(links, locales.GitOpenOnHosting()), icons.ExternalLink, "",
				func() { w.chooseHostingLinkFor(target.repo, links, false) }),
			w.gitFileMenuItem("git.copyHostingLink", locales.GitCopyHostingLink(), icons.Copy, "",
				func() { w.chooseHostingLinkFor(target.repo, links, true) }),
		}
	}})
	return menuEntry{Icon: icons.Git, Label: locales.GitMenu(), Sub: entries}
}

func (w *Workbench) gitFileEditEntries(t *docTab, target gitFileTarget) []menuEntry {
	stage, revert := target.reason, target.reason
	rs := target.repo
	var f gitx.FileStatus
	if rs != nil {
		f = rs.byRel[target.rel]
	}
	switch {
	case stage != "":
	case rs == nil || rs.writeBlocked() || f.Conflict:
		stage, revert = locales.GitOperationInProgress(), locales.GitOperationInProgress()
	case stage == "" && t.dirty():
		stage = locales.GitFileSaveBeforeStage()
	case f.Path == "" || f.Worktree == '.':
		stage = locales.GitNoUnstagedLines()
	}
	if revert == "" && (t.st.ReadOnly || t.st.DiffBase == nil) {
		revert = locales.GitNoUnstagedLines()
	}
	discard, discardReason := w.discardFileItem(t)
	discardEntry := w.gitFileMenuItem(actionGitDiscardFile, locales.GitDiscardFile(), icons.Discard, discardReason,
		func() { w.askDiscardItems([]gitChangeItem{discard}) })
	discardEntry.Danger = true
	return []menuEntry{
		{Icon: icons.Discard, Label: locales.GitRollbackMenu(), Danger: true, Disabled: revert != "", Note: revert,
			Shortcut: w.shortcut("git.rollback").Text, Do: func() {
				w.readGutterChange(t, t.st.CursorPos().Line, func(change *gitGutterPopup) {
					if change != nil && w.activeTab() == t {
						w.revertGutterChange(change)
					}
				})
			}},
		discardEntry,
		{Icon: icons.Add, Label: locales.GitStageWholeFile(), Disabled: stage != "", Note: stage,
			Do: func() { w.stageDiffFileFor(rs, t.path) }},
	}
}

func (w *Workbench) treeGitMenu(file string, directory bool) menuEntry {
	build := func() []menuEntry {
		target := w.gitFileTarget(file, directory, w.tabFor(file))
		entries := []menuEntry{
			w.gitFileMenuItem("git.fileHistory", locales.GitFileHistory(), icons.Recent, target.reason,
				func() { w.openFileHistory(target) }),
			{Sep: true},
		}
		return append(entries, w.gitFileCompareEntries(target)...)
	}
	return menuEntry{Icon: icons.Git, Label: locales.GitMenu(), Sub: []menuEntry{{Dynamic: build}}}
}

func (w *Workbench) activeGitFileTarget() gitFileTarget {
	if t := w.activeTab(); t != nil && t.file() != "" {
		return w.gitFileTarget(t.file(), false, w.tabFor(t.file()))
	}
	path := w.selectedPath()
	return w.gitFileTarget(path, w.isDir(path), w.tabFor(path))
}

func (w *Workbench) gitFileAction(action string) {
	t := w.activeTab()
	target := w.activeGitFileTarget()
	switch action {
	case "git.annotate":
		w.toggleAnnotate(t)
	case "git.fileHistory":
		w.openFileHistory(target)
	case "git.selectionHistory":
		w.openSelectionHistory(t)
	case "git.compareWithRevision":
		w.openGitRevisionPicker(target, false)
	case "git.compareWithBranch":
		w.openGitRevisionPicker(target, true)
	case "git.compareWithStaged":
		w.compareGitFile(target, "", locales.GitLogIndex())
	case "git.compareWithHead":
		w.compareGitFile(target, "HEAD", "HEAD")
	case "git.openOnHosting", "git.copyHostingLink":
		if target.reason != "" {
			w.toast(target.reason)
			return
		}
		w.chooseHostingLinkFor(target.repo, w.editorHostingLinks(t, target), action == "git.copyHostingLink")
	}
}

type editorGitHosting struct {
	generation     uint64
	pending, ready bool
	remotes        []gitx.Remote
}

func (w *Workbench) invalidateEditorGitHosting() {
	w.invalidateEditorGitHostingFor(w.git.repoState)
}

func (w *Workbench) invalidateEditorGitHostingFor(rs *repoState) {
	if rs == nil {
		return
	}
	rs.fileHosting = editorGitHosting{generation: rs.fileHosting.generation + 1, remotes: rs.fileHosting.remotes}
	w.loadEditorGitHostingFor(rs)
}

func (w *Workbench) loadEditorGitHosting() {
	w.loadEditorGitHostingFor(w.git.repoState)
}

func (w *Workbench) loadEditorGitHostingFor(rs *repoState) {
	if rs == nil || rs.repo == nil || rs.fileHosting.ready || rs.fileHosting.pending {
		return
	}
	rs.fileHosting.pending = true
	repo, ctx, gen, seq := rs.repo, rs.ctx, rs.gen, rs.fileHosting.generation
	go func() {
		remotes, err := repo.Remotes(ctx)
		w.updateRepo(rs, gen, func() {
			if rs.fileHosting.generation != seq {
				return
			}
			rs.fileHosting = editorGitHosting{generation: seq, ready: true, remotes: remotes}
			if err != nil && !errors.Is(err, context.Canceled) {
				w.logf(outputGit, true, locales.OutputGitCommandFailed("remote", gitMessage(err)))
			}
		})
	}()
}

func hostingCurrentRef(status gitx.Status) string {
	if status.Detached || strings.TrimSpace(status.Branch) == "" {
		return status.Head
	}
	return status.Branch
}

func (w *Workbench) editorHostingLinks(t *docTab, target gitFileTarget) []hostingLink {
	rs := target.repo
	if rs == nil || t == nil || t.kind != kindText || t.st == nil || t.path != target.file || target.reason != "" {
		return nil
	}
	start, end, selected := editorLineRange(t.st)
	if !selected {
		start, end = 0, 0
	}
	if rs.status.Head == "" {
		return nil
	}
	id := w.blameIdentity(t)
	if id.status.Index == 'A' || t.gitTracking.identity == id && t.gitTracking.known && !t.gitTracking.committed {
		return nil
	}
	status, remotes := rs.status, rs.fileHosting.remotes
	upstreamRemote, upstreamBranch := splitRemoteBranch(status.Upstream, remotes)
	return hostingLinks(remotes, status.Upstream, w.set.GitHostingKind, func(remote string, h gitx.Hosting) string {
		ref := hostingCurrentRef(status)
		if !status.Detached && remote == upstreamRemote && upstreamBranch != "" {
			ref = upstreamBranch
		}
		return h.FileURL(ref, id.headPath(), start, end)
	})
}
