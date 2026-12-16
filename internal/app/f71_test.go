package app

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/fonts"
	"github.com/Licoy/huncrow/internal/gitx"
)

func makeTestTab(id int, dirty bool) *docTab {
	t := &docTab{id: id, kind: kindText}
	if dirty {
		buf := editor.NewBuffer("initial")
		buf.Edit(textEdit("initial", "edited initial"))
		t.st = &editor.State{Buffer: buf}
	}
	return t
}

func TestTabCloseScopes(t *testing.T) {
	tabs := []*docTab{
		makeTestTab(1, false),
		makeTestTab(2, true),
		makeTestTab(3, false),
		makeTestTab(4, true),
	}

	if got := tabCloseOtherIDs(tabs, 2); !slices.Equal(got, []int{1, 3, 4}) {
		t.Errorf("tabCloseOtherIDs(2) = %v; want [1 3 4]", got)
	}
	if got := tabCloseOtherIDs(tabs[:1], 1); len(got) != 0 {
		t.Errorf("tabCloseOtherIDs(single) = %v; want empty", got)
	}
	if got := tabCloseOtherIDs(tabs, 0); len(got) != 0 {
		t.Errorf("tabCloseOtherIDs(0) = %v; want empty", got)
	}

	if got := tabCloseRightIDs(tabs, 2); !slices.Equal(got, []int{3, 4}) {
		t.Errorf("tabCloseRightIDs(2) = %v; want [3 4]", got)
	}
	if got := tabCloseRightIDs(tabs, 4); len(got) != 0 {
		t.Errorf("tabCloseRightIDs(last) = %v; want empty", got)
	}
	if got := tabCloseRightIDs(tabs, 99); len(got) != 0 {
		t.Errorf("tabCloseRightIDs(missing) = %v; want empty", got)
	}

	if got := tabCloseSavedIDs(tabs); !slices.Equal(got, []int{1, 3}) {
		t.Errorf("tabCloseSavedIDs = %v; want [1 3]", got)
	}
	allDirty := []*docTab{makeTestTab(1, true), makeTestTab(2, true)}
	if got := tabCloseSavedIDs(allDirty); len(got) != 0 {
		t.Errorf("tabCloseSavedIDs(allDirty) = %v; want empty", got)
	}
}

func TestGroupFontFamiliesAndMenu(t *testing.T) {
	fams := []ui.FontFamily{
		{Name: "Helvetica", Monospaced: false},
		{Name: "Menlo", Monospaced: true},
		{Name: "fira code", Monospaced: true},
		{Name: "Menlo", Monospaced: true}, // duplicate
		{Name: fonts.Family, Monospaced: true, Registered: true},
		{Name: "Arial", Monospaced: false},
		{Name: "   ", Monospaced: false},
	}

	mono, other := groupFontFamilies(fams, fonts.Family)
	var monoNames, otherNames []string
	for _, f := range mono {
		monoNames = append(monoNames, f.Name)
	}
	for _, f := range other {
		otherNames = append(otherNames, f.Name)
	}
	if !slices.Equal(monoNames, []string{"fira code", "Menlo"}) {
		t.Errorf("mono = %v; want [fira code Menlo]", monoNames)
	}
	if !slices.Equal(otherNames, []string{"Arial", "Helvetica"}) {
		t.Errorf("other = %v; want [Arial Helvetica]", otherNames)
	}

	search := ""
	loadingEntries := buildFontMenuEntries(&search, "", nil, false, func(string) {})
	searchPtr, _, rest := extractMenuSearch(loadingEntries)
	if searchPtr != &search {
		t.Fatalf("expected search pointer in font picker entries")
	}
	if len(rest) < 2 || !rest[len(rest)-1].Disabled {
		t.Errorf("expected disabled loading row when fonts not yet loaded, got %+v", rest)
	}

	var picked string
	loadedEntries := buildFontMenuEntries(&search, "CustomFont", fams, true, func(s string) { picked = s })
	_, _, rest = extractMenuSearch(loadedEntries)
	filtered := filterMenuEntries(rest, "menlo")
	if len(filtered) != 2 || !filtered[0].Header || filtered[1].Label != "Menlo" {
		t.Fatalf("filtered(menlo) = %+v; want [Header, Menlo]", filtered)
	}
	filtered[1].Do()
	if picked != "Menlo" {
		t.Errorf("picked = %q; want Menlo", picked)
	}

	customFiltered := filterMenuEntries(rest, "customfont")
	if len(customFiltered) != 1 || customFiltered[0].Label != "CustomFont" || !customFiltered[0].Checked {
		t.Errorf("expected custom font entry to remain selectable and checked, got %+v", customFiltered)
	}
}

func TestMenuFilterAndNavigation(t *testing.T) {
	entries := []menuEntry{
		{Sep: true},
		{Header: true, Label: "Group A"},
		{Label: "Alpha"},
		{Label: "Beta", Disabled: true},
		{Sep: true},
		{Sep: true},
		{Header: true, Label: "Group B"},
		{Label: "Gamma", Note: "extra"},
		{Sep: true},
	}

	cleaned := filterMenuEntries(entries, "")
	if cleaned[0].Sep || cleaned[len(cleaned)-1].Sep {
		t.Fatalf("leading/trailing separators were not stripped: %+v", cleaned)
	}
	for i := 1; i < len(cleaned); i++ {
		if cleaned[i].Sep && cleaned[i-1].Sep {
			t.Fatalf("duplicate separator remained at %d", i)
		}
	}

	if first := firstMenuHighlight(cleaned); first < 0 || cleaned[first].Label != "Alpha" {
		t.Fatalf("firstMenuHighlight = %d; want Alpha", first)
	}
	first := firstMenuHighlight(cleaned)
	next := nextMenuHighlight(cleaned, first, 1)
	if next < 0 || cleaned[next].Label != "Gamma" {
		t.Errorf("nextMenuHighlight(+1) = %d (%+v); want Gamma (skipping disabled Beta)", next, cleaned[next])
	}
	wrapped := nextMenuHighlight(cleaned, next, 1)
	if wrapped != first {
		t.Errorf("nextMenuHighlight wrap = %d; want %d", wrapped, first)
	}
	back := nextMenuHighlight(cleaned, first, -1)
	if back != next {
		t.Errorf("nextMenuHighlight(-1) = %d; want %d", back, next)
	}

	byNote := filterMenuEntries(entries, "EXTRA")
	if len(byNote) != 2 || !byNote[0].Header || byNote[0].Label != "Group B" || byNote[1].Label != "Gamma" {
		t.Errorf("filter by note = %+v; want [Group B, Gamma]", byNote)
	}
}

func TestGitChangeSectionRows(t *testing.T) {
	w := &Workbench{git: newTestGitState()}
	g := &w.git
	g.status.Files = []gitx.FileStatus{
		{Path: "src/old.go", Index: '.', Worktree: 'M'},
		{Path: "src/new.go", Index: '?', Worktree: '?'},
		{Path: "conflict.go", Index: 'U', Worktree: 'U', Conflict: true},
	}
	w.indexStatus()
	if len(g.conflictRows) != 1 || g.conflictRows[0].path != "conflict.go" {
		t.Fatalf("conflicts must remain separate: %+v", g.conflictRows)
	}
	for _, tc := range []struct {
		tracked, untracked bool
		want               []string
	}{
		{false, false, []string{"tracked", "src/old.go", "untracked", "src/new.go"}},
		{true, false, []string{"tracked", "untracked", "src/new.go"}},
		{false, true, []string{"tracked", "src/old.go", "untracked"}},
		{true, true, []string{"tracked", "untracked"}},
	} {
		g.trackedCollapsed, g.untrackedCollapsed = tc.tracked, tc.untracked
		g.rebuildChangeRows()
		var got []string
		for _, row := range g.changesRows {
			switch {
			case row.kind == changeRowSection && row.section == 1:
				got = append(got, "tracked")
			case row.kind == changeRowSection && row.section == 2:
				got = append(got, "untracked")
			case row.isFile():
				got = append(got, row.path)
			default:
				t.Fatalf("unexpected change row: %+v", row)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("collapsed=(%t,%t): rows=%v; want %v", tc.tracked, tc.untracked, got, tc.want)
		}
	}
	// Empty groups are hidden and keep their collapsed state for when they
	// hold files again (#105).
	g.trackedCollapsed, g.untrackedCollapsed = false, true
	g.status.Files = []gitx.FileStatus{{Path: "src/old.go", Index: '.', Worktree: 'M'}}
	w.indexStatus()
	if got := g.changeSections(); !slices.Equal(got, []int{1}) || len(g.changesRows) != 2 || g.changesRows[0].section != 1 {
		t.Fatalf("untracked group shown while empty: sections=%v rows=%+v", got, g.changesRows)
	}
	if items := g.sectionItems(1); len(items) != 1 || items[0].file.Path != "src/old.go" || len(g.sectionItems(2)) != 0 {
		t.Fatalf("section items = %+v / %+v", items, g.sectionItems(2))
	}
	g.status.Files = []gitx.FileStatus{{Path: "src/new.go", Index: '?', Worktree: '?'}}
	w.indexStatus()
	if got := g.changeSections(); !slices.Equal(got, []int{2}) || len(g.changesRows) != 1 || !g.untrackedCollapsed {
		t.Fatalf("untracked group lost its collapsed state: sections=%v rows=%+v", got, g.changesRows)
	}
	g.status.Files = nil
	w.indexStatus()
	if len(g.changeSections()) != 0 || len(g.changesRows) != 0 || len(g.visibleChangePaths()) != 0 {
		t.Fatalf("a clean tree still lists groups: %+v", g.changesRows)
	}
}

func TestGitIndexStatusPopulatesSectionSlices(t *testing.T) {
	w := &Workbench{git: newTestGitState()}
	g := &w.git
	g.wsRoot, g.real, g.sub = "/tmp/repo", "/tmp/repo", "."
	g.status.Files = []gitx.FileStatus{
		{Path: "untracked.txt", Index: '?', Worktree: '?'},
		{Path: "tracked.go", Index: '.', Worktree: 'M'},
		{Path: "conflict.go", Index: 'U', Worktree: 'U', Conflict: true},
	}
	w.indexStatus()
	if len(g.conflictFiles) != 1 || g.conflictFiles[0].Path != "conflict.go" {
		t.Errorf("conflictFiles = %+v", g.conflictFiles)
	}
	if len(g.trackedFiles) != 1 || g.trackedFiles[0].Path != "tracked.go" {
		t.Errorf("trackedFiles = %+v", g.trackedFiles)
	}
	if len(g.untrackedFiles) != 1 || g.untrackedFiles[0].Path != "untracked.txt" {
		t.Errorf("untrackedFiles = %+v", g.untrackedFiles)
	}
}

func TestFileTreeSelectRoot(t *testing.T) {
	var ft fileTree
	ft.selected = 3
	ft.state.List.Selected = &ft.selected
	ft.selectRoot()
	if ft.selected != -1 {
		t.Errorf("selectRoot left selected = %d; want -1", ft.selected)
	}
}
