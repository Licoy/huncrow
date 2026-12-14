package app

import (
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/locales"
)

// Keep both operands visible even for deep ref paths. The original, unabridged
// action is also the tooltip and accessible name of the menu item.
func branchActionLabel(format func(string, string) string, source, target string) (string, string) {
	short := func(ref string) string {
		const side = 9
		runes := []rune(ref)
		if len(runes) <= 2*side+1 {
			return ref
		}
		return string(runes[:side]) + "…" + string(runes[len(runes)-side:])
	}
	return format(short(source), short(target)), format(source, target)
}

// HEAD names the actual operand when no status has been read yet. A detached
// checkout has a revision, but no branch that can be used by RebaseBranch.
func branchActionHead(rs *repoState) string {
	if rs == nil {
		return "HEAD"
	}
	if rs.status.Detached && rs.status.Head != "" {
		return "HEAD (" + branchLabel(rs.status) + ")"
	}
	return nonempty(branchLabel(rs.status), "HEAD")
}

func (w *Workbench) commonBranchEntries(it branchItem) []menuEntry {
	repos := w.git.syncBranchRepos()
	blocked, reason := branchSyncBlockedReason(repos)
	name := it.name()
	checkout := menuEntry{
		Icon: icons.Check, Label: locales.GitCheckout(), Disabled: blocked || it.branch.Current,
		Note: reason, Do: func() { w.checkoutBranchAll(name) },
	}
	source := w.mergeRefForCommonBranch(it)
	merge := menuEntry{
		Icon: icons.Branch, Disabled: blocked || it.branch.Current, Note: reason,
		Do: func() { w.mergeBranchAll(source) },
	}
	var targets, details []string
	for _, rs := range repos {
		head := branchActionHead(rs)
		if !slices.Contains(targets, head) {
			targets = append(targets, head)
		}
		details = append(details, locales.GitBranchDivergedItem(rs.displayName(), head))
	}
	merge.Label, merge.Tooltip = branchActionLabel(locales.GitBranchMergeCurrent, source, nonempty(joinGitNames(targets), "HEAD"))
	if len(targets) > 1 {
		merge.Tooltip += "\n" + strings.Join(details, "\n")
	}

	// Comparison operates on the panel repository alone, even in sync mode.
	rs := w.git.repoState
	rev := w.compareRefForRepo(rs, name)
	right := name
	if remote, ok := strings.CutPrefix(rev, "refs/remotes/"); ok && rev != name {
		right = remote
	}
	left := branchActionHead(rs)
	compare := menuEntry{
		Icon: icons.Diff, Disabled: rs == nil || rs.repo == nil || rs.status.Head == "",
		Do: func() { w.openGitComparisonFor(rs, "HEAD", rev, left, right) },
	}
	compare.Label, compare.Tooltip = branchActionLabel(locales.GitBranchCompareRefs, left, right)
	if repo := rs.displayName(); repo != "" {
		compare.Tooltip = locales.GitRepoBranchLabel(repo, compare.Tooltip)
	}
	return []menuEntry{checkout, merge, compare}
}
