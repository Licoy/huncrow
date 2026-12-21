package app

import (
	"cmp"
	"math"
	"slices"
	"sort"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/locales"
)

const (
	actionNextProblem     = "editor.nextProblem"
	actionPreviousProblem = "editor.previousProblem"
)

type problemGroup struct {
	path, rel string
	entries   []problemEntry
}

// The panel and navigation share file order. Collapsing a group only hides
// its rows, and never removes its locations from keyboard navigation.
func sortedProblemGroups(byFile map[string][]problemEntry, rel func(string) string) []problemGroup {
	groups := make([]problemGroup, 0, len(byFile))
	for path, entries := range byFile {
		if len(entries) != 0 {
			groups = append(groups, problemGroup{path: path, rel: rel(path), entries: entries})
		}
	}
	slices.SortFunc(groups, compareProblemGroup)
	return groups
}

func compareProblemGroup(a, b problemGroup) int {
	return cmp.Or(cmp.Compare(a.rel, b.rel), cmp.Compare(a.path, b.path))
}

func (w *Workbench) currentProblemGroup(t *docTab) problemGroup {
	if t == nil || t.path == "" || (t.goRange == nil && (t.kind != kindText || t.st == nil)) {
		return problemGroup{}
	}
	path := w.problemFileKey(t.path)
	return problemGroup{path: path, rel: w.relPath(path)}
}

func (w *Workbench) navigateProblem(step int) {
	groups := sortedProblemGroups(w.problems.byFile, w.relPath)
	if len(groups) == 0 {
		w.toast(locales.ProblemsEmptyTitle())
		return
	}
	t := w.activeTab()
	current := w.currentProblemGroup(t)

	// A clean file still has a place between the preceding and following
	// groups. With no editor, begin at the first or last group.
	i, found := slices.BinarySearchFunc(groups, current, compareProblemGroup)
	if found {
		entries := groups[i].entries
		j := adjacentProblemIndex(entries, t, step)
		if j >= 0 && j < len(entries) {
			w.openProblem(entries[j])
			return
		}
		if step > 0 {
			i++
		}
	}
	if step < 0 {
		entries := groups[(i+len(groups)-1)%len(groups)].entries
		w.openProblem(entries[len(entries)-1])
	} else {
		w.openProblem(groups[i%len(groups)].entries[0])
	}
}

// A jump selects the entire range, leaving the caret at its end. Match the
// selection first so moving back doesn't revisit it or skip nested ranges.
func adjacentProblemIndex(entries []problemEntry, t *docTab, step int) int {
	var sel editor.Selection
	limit := math.MaxInt
	if t.goRange != nil {
		sel = editor.Selection{Anchor: t.goRange.Start, Head: t.goRange.End}
	} else {
		sel = t.st.Selection()
		limit = t.st.Buffer.Len()
	}
	matches := func(e problemEntry) bool {
		return min(e.start, limit) == sel.Start() && min(e.end, limit) == sel.End()
	}
	if i := slices.IndexFunc(entries, matches); i >= 0 {
		if step < 0 {
			return i - 1
		}
		for i < len(entries) && matches(entries[i]) {
			i++
		}
		return i
	}
	if step < 0 {
		return sort.Search(len(entries), func(i int) bool { return entries[i].start >= sel.Head }) - 1
	}
	return sort.Search(len(entries), func(i int) bool { return entries[i].start > sel.Head })
}
