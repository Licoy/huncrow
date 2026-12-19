package app

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fileicons"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func (g *gitState) rebuildChangeRows() {
	previous := g.conflictRows
	repos := g.changeViewRepos()
	rows := func(section int) []gitChangeRow {
		return gitMergedChangeRows(repos, section, !g.changesFlat, g.changesTree, g.changesCollapsed)
	}
	g.conflictRows = rows(0)
	g.changesRows = nil
	for _, section := range g.changeSections() {
		header := gitChangeRow{kind: changeRowSection, key: "section\x00" + strconv.Itoa(section), section: section}
		g.changesRows = append(g.changesRows, header)
		if !*g.sectionCollapsed(section) {
			g.changesRows = append(g.changesRows, rows(section)...)
		}
	}
	firstFile := func(row gitChangeRow) bool { return row.isFile() }
	current := g.conflictRows
	first := slices.IndexFunc(current, firstFile)
	if first >= gitConflictViewportRows {
		old := slices.IndexFunc(previous, firstFile)
		if first != old || previous[old].rowKey() != current[first].rowKey() {
			g.conflictList.ScrollIntoView(first)
		}
	}
}

// changeSections are the change groups the list shows: tracked and untracked,
// each only while it holds files.
func (g *gitState) changeSections() []int {
	var sections []int
	for _, section := range []int{1, 2} {
		if g.sectionFileCount(section) > 0 {
			sections = append(sections, section)
		}
	}
	return sections
}

func (g *gitState) sectionCollapsed(section int) *bool {
	switch section {
	case 0:
		return &g.conflictCollapsed
	case 2:
		return &g.untrackedCollapsed
	default:
		return &g.trackedCollapsed
	}
}

// sectionItems are the files of a change group across the shown repositories.
func (g *gitState) sectionItems(section int) []gitChangeItem {
	var items []gitChangeItem
	for _, rs := range g.changeViewRepos() {
		items = append(items, wrapChangeItems(rs, repoSectionFiles(rs, section))...)
	}
	return items
}

func (w *Workbench) gitChangesFocused(c *ui.Context) bool {
	if w.view != viewGit || !w.leftOpen {
		return false
	}
	g := &w.git
	return g.conflictList.Handle.FocusWithin(c) || g.changesList.Handle.FocusWithin(c)
}

func (g *gitState) visibleChangePaths() []string {
	var paths []string
	for _, rows := range [][]gitChangeRow{g.conflictRows, g.changesRows} {
		for _, row := range rows {
			if row.isFile() && !(row.section == 0 && g.conflictCollapsed) {
				paths = append(paths, row.rowKey())
			}
		}
	}
	return paths
}

// A collapsed folder or group cannot remain part of a later selection action.
// Keep selected files in the other groups, including the separate conflict pane.
func (g *gitState) changeGroupToggled(collapsed bool) {
	g.rebuildChangeRows()
	if !collapsed || len(g.changesSelection.paths) == 0 {
		return
	}
	visible := make(map[string]bool)
	for _, key := range g.visibleChangePaths() {
		visible[key] = true
	}
	g.changesSelection.retainKeys(visible)
}

func (w *Workbench) gitFileList(c *ui.Context, p *theme.Palette, rows []gitChangeRow, list *ui.ListState, label string) {
	listTheme(c, p).Children(func() {
		// The left padding is Space6. changeRowInset gives it back when the
		// section header is outside this list, so the first row still steps
		// one TreeIndent past that header.
		el := ui.List(c, list, len(rows)).ItemKey(func(i int) any { return rows[i].rowKey() }).
			Focusable().Grow(1).MinHeight(0).Padding(0, theme.ScrollbarGutter, theme.Space4, theme.Space6).Label(label)
		for _, key := range w.keyIdx.gitChanges {
			if el.Shortcut(key.mods, key.key) {
				w.pressGitChanges(key.km)
			}
		}
		for _, mods := range []ui.Modifiers{0, ui.Shift} {
			el.OnShortcut(mods, ui.KeyUp, func() { w.moveGitChange(c, -1, mods == ui.Shift) })
			el.OnShortcut(mods, ui.KeyDown, func() { w.moveGitChange(c, 1, mods == ui.Shift) })
		}
		// Rows reserve a chevron slot when the list can hold folders or
		// repository headers, so each level steps its checkbox by one indent.
		slot := w.git.changesTree || slices.ContainsFunc(rows, gitChangeRow.repoHeader)
		// A section header drawn in this list shares its left padding. The
		// conflict header sits outside the list, so that padding is already
		// part of the step down to the first row.
		headerInList := slices.ContainsFunc(rows, func(row gitChangeRow) bool {
			return row.kind == changeRowSection
		})
		el.Rows(func(row ui.ListRow) {
			change := rows[row.Index]
			switch change.kind {
			case changeRowSection:
				w.gitSectionHeader(row.Context, p, change.section, true)
			default:
				w.gitFileRow(row, p, change, list, slot, headerInList)
			}
		})
	})
}

func (w *Workbench) moveGitChange(c *ui.Context, step int, extend bool) {
	g := &w.git
	paths := g.visibleChangePaths()
	if len(paths) == 0 {
		return
	}
	i := slices.Index(paths, g.changesSelection.cursor)
	if i < 0 && step < 0 {
		i = len(paths)
	}
	i = max(0, min(len(paths)-1, i+step))
	g.changesSelection.choose(paths, i, false, extend)
	lists := [2]*ui.ListState{&g.conflictList, &g.changesList}
	for j, rows := range [][]gitChangeRow{g.conflictRows, g.changesRows} {
		at := slices.IndexFunc(rows, func(row gitChangeRow) bool { return row.isFile() && row.rowKey() == paths[i] })
		if at >= 0 {
			lists[j].ScrollIntoView(at)
			lists[j].Handle.Focus(c)
			break
		}
	}
}

type gitChangeClick struct {
	mods   ui.Modifiers
	opened bool
}

func (w *Workbench) gitFileRow(row ui.ListRow, p *theme.Palette, change gitChangeRow, list *ui.ListState, slot, headerInList bool) {
	c := row.Context
	g := &w.git
	key := change.rowKey()
	selected := change.isFile() && g.changesSelection.paths[key]
	inset := changeRowInset(change.depth, headerInList, slot)
	e := ui.ButtonBase(c).Row().Justify(ui.Start).Height(theme.GitRowHeight).Padding(0, theme.Space6, 0, inset).Gap(theme.Space6).
		Radius(theme.RadiusS).FontSize(theme.FontUI).Cursor(ui.CursorPointer).Label(change.name).Selected(selected)
	switch {
	case change.repoHeader():
		e.Expanded(!g.changesCollapsed[key]).Description(locales.GitChanges(len(change.items)))
	case change.directory():
		e.Expanded(!g.changesCollapsed[key])
		if strings.Contains(change.name, "/") {
			e.Tooltip(change.path)
		}
	default:
		if g.changesTree && path.Dir(change.file.Path) != "." {
			e.Tooltip(change.file.Path)
		}
		if change.file.Submodule {
			if tags := submoduleStateTags(change.file.SubmoduleState); len(tags) > 0 {
				e.Description(strings.Join(tags, ", "))
			}
		}
	}
	if row.Hovered() || row.Pressed() {
		e.Background(p.Hover)
	}
	if selected {
		e.Background(p.Select)
	}
	e.Children(func() {
		for i := range change.depth {
			ui.Box(c).Absolute().Left(changeRowInset(i, headerInList, slot) + theme.TreeGuideX).
				Top(0).Bottom(0).Width(theme.Hairline).Background(p.Guide).PassThrough()
		}
		if slot {
			w.gitChangeChevron(c, p, change)
		}
		switch {
		case change.repoHeader():
			w.gitChangeRepoHeader(c, p, change)
		case change.directory():
			w.gitChangeDirectory(c, p, change)
		default:
			w.gitChangeFile(c, p, change, selected)
		}
	})
	w.contextMenu(e, func() []menuEntry { return w.changeRowMenu(change) })
	click := ui.Local(e, "git-change-click", func() gitChangeClick { return gitChangeClick{} })
	e.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			click.mods, click.opened = ev.Mods, false
		}
	})
	if e.DoubleClicked() && change.isFile() && click.mods == 0 {
		click.opened = true
		rs := g.rowRepo(change)
		switch {
		case change.file.Conflict:
			w.openMergeConflictFor(rs, change.file.Path)
		case change.file.Submodule:
			w.openSubmoduleRepoFor(rs, change.file)
		default:
			w.pinGitFileDiffFor(rs, change.file)
			w.openGitChangeFileFor(rs, change.file)
		}
	}
	if e.Clicked() {
		if !click.opened {
			list.Handle.Focus(c)
			w.clickGitChange(change, e.ClickModifiers())
		}
		click.opened = false
	}
}

func (w *Workbench) clickGitChange(change gitChangeRow, mods ui.Modifiers) {
	g := &w.git
	key := change.rowKey()
	if change.repoHeader() || change.directory() {
		if g.changesCollapsed == nil {
			g.changesCollapsed = make(map[string]bool)
		}
		g.changesCollapsed[key] = !g.changesCollapsed[key]
		g.changeGroupToggled(g.changesCollapsed[key])
		return
	}
	paths := g.visibleChangePaths()
	i := slices.Index(paths, key)
	if i < 0 {
		return
	}
	mod := ui.Ctrl
	if w.goos == "darwin" {
		mod = ui.Super
	}
	toggle, extend := mods&mod != 0, mods&ui.Shift != 0
	g.changesSelection.choose(paths, i, toggle, extend)
	if !toggle && !extend {
		rs := g.rowRepo(change)
		switch {
		case change.file.Conflict:
			w.openMergeConflictFor(rs, change.file.Path)
		case !change.file.Submodule:
			w.openGitFileDiffFor(rs, change.file)
		}
	}
}

// changeRowInset is the left padding of a file, directory, or repository
// row. With a chevron slot, the first row steps one TreeIndent past the
// section header's chevron and each deeper level steps again. Without one
// (the flat list), the row starts where that header's checkbox starts:
// Space8, then the chevron, then the gap.
//
// Headers in the changes list share that list's left padding (Space6). The
// conflict header is outside its list, so the list padding already supplies
// that much of the step and the row gives it back.
func changeRowInset(depth int, headerInList, slot bool) float32 {
	inset := theme.Space8 + theme.TreeChevron + theme.Space6
	if slot {
		inset = theme.Space8 + float32(depth+1)*theme.TreeIndent
	} else {
		inset += float32(depth) * theme.TreeIndent
	}
	if !headerInList {
		inset -= theme.Space6
	}
	return inset
}

// gitChangeChevron fills a row's chevron slot: the chevron of a folder or a
// repository header, and an empty slot of the same width for a file.
func (w *Workbench) gitChangeChevron(c *ui.Context, p *theme.Palette, row gitChangeRow) {
	if row.isFile() {
		ui.Box(c).Width(theme.TreeChevron).Shrink(0)
		return
	}
	chevron := icons.ChevronDown
	if w.git.changesCollapsed[row.rowKey()] {
		chevron = icons.ChevronRight
	}
	ui.Box(c).Size(theme.TreeChevron, theme.TreeChevron).Shrink(0).Center().Children(func() {
		ui.Icon(c, chevron).FontSize(theme.TreeChevron).TextColor(p.Text3)
	})
}

func (w *Workbench) gitChangeRepoHeader(c *ui.Context, p *theme.Palette, row gitChangeRow) {
	g := &w.git
	rs := g.rowRepo(row)
	icon := icons.Repo
	if rs != nil {
		icon = repoIcon(rs.target)
	}
	ui.Icon(c, icon).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
	ui.Text(c, row.name).FontWeight(theme.WeightSemibold).TextColor(p.Text).SingleLine().MinWidth(0).Shrink(1)
	if row.branch != "" {
		ui.Text(c, row.branch).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(2)
	}
	ui.Spacer(c)
	count := len(row.items)
	if count == 0 {
		count = len(row.files)
	}
	gitChangeCount(c, count, p.Text3)
}

func (w *Workbench) gitChangeDirectory(c *ui.Context, p *theme.Palette, row gitChangeRow) {
	g := &w.git
	collapsed := g.changesCollapsed[row.rowKey()]
	items := row.items
	if len(items) == 0 {
		items = wrapChangeItems(g.rowRepo(row), row.files)
	}
	state := gitDirectoryCheck(row.files)
	cap := gitCapabilities(row.files)
	pending := (!cap.stage && !cap.unstage) || allItemReposBusy(items)
	if w.set.GitStageCheckboxes {
		w.gitStageBox(c, p, row.name, state, pending, func() {
			w.stageChangeItems(items, state == ui.CheckOn)
		})
	}
	ui.Image(c, fileicons.Lookup(row.name, true, !collapsed)).Size(theme.FileIconSize, theme.FileIconSize).Shrink(0)
	ui.Text(c, row.name).TextColor(p.Text2).SingleLine().MinWidth(0).Shrink(1)
	ui.Spacer(c)
	gitChangeCount(c, len(row.files), p.Text3)
}

// gitChangeCount draws how many files a repository or directory holds, in
// the same trailing column as a file's status letter and centered on it.
func gitChangeCount(c *ui.Context, count int, color ui.Color) {
	ui.Text(c, strconv.Itoa(count)).FontSize(theme.FontCaption).TextColor(color).SingleLine().
		MinWidth(theme.GitLetterWidth).TextAlign(ui.Center).Shrink(0).
		Label(locales.GitChanges(count))
}

func (w *Workbench) gitChangeFile(c *ui.Context, p *theme.Palette, row gitChangeRow, selected bool) {
	f := row.file
	g := &w.git
	rs := g.rowRepo(row)
	mark := markOf(f)
	if f.Conflict {
		ui.Icon(c, icons.Warning).FontSize(theme.IconSize).TextColor(p.Warning).Label(conflictKindLabel(f.ConflictKind))
	} else if w.set.GitStageCheckboxes {
		disabled := rs == nil || rs.busy || rs.pending[f.Path]
		w.gitStageBox(c, p, row.name, checkOf(f), disabled, func() { w.toggleStageFor(rs, f) })
	}
	icon := fileicons.Lookup(row.name, false, false)
	if f.Submodule {
		icon = fileicons.Lookup("git", true, false)
	}
	ui.Image(c, icon).Size(theme.FileIconSize, theme.FileIconSize).Shrink(0)
	color, secondary := markColor(p, mark.kind), p.Text3
	if selected {
		color, secondary = p.AccentText, p.AccentText
	}
	title := ui.Text(c, row.name).TextColor(color).SingleLine().MinWidth(0).Shrink(1).MaxWidth(theme.TabTitleMax)
	if !gitChangeHasWorktree(f) {
		title.Strikethrough()
	}
	if f.Submodule {
		submoduleTags(c, p, submoduleStateTags(f.SubmoduleState), selected)
	}
	if row.repoLabel != "" {
		ui.Text(c, row.repoLabel).FontSize(theme.FontCaption).TextColor(secondary).SingleLine().MinWidth(0).Shrink(1)
	}
	if dir := path.Dir(f.Path); !g.changesTree && dir != "." {
		shrink := float32(1)
		if row.repoLabel != "" {
			shrink = 2
		}
		ui.Text(c, dir).FontSize(theme.FontCaption).TextColor(secondary).SingleLine().MinWidth(0).Shrink(shrink)
	}
	ui.Spacer(c)
	if f.Conflict {
		label := conflictKindLabel(f.ConflictKind)
		ui.Text(c, label).FontSize(theme.FontCaption).TextColor(secondary).SingleLine().MinWidth(0).Tooltip(label)
		return
	}
	if count, ok := g.changesCounts[row.rowKey()]; ok {
		ui.Text(c, fmt.Sprintf("+%d −%d", count.added, count.deleted)).FontSize(theme.FontCaption).TextColor(secondary).SingleLine().Shrink(0)
	}
	ui.Text(c, mark.letter).Font(theme.CodeFont).FontSize(theme.FontLetter).TextColor(color).
		Width(theme.GitLetterWidth).TextAlign(ui.Center).Shrink(0).Label(markName(mark)).Tooltip(markName(mark))
}

func (w *Workbench) gitStageBox(c *ui.Context, p *theme.Palette, name string, state ui.CheckState, disabled bool, toggle func()) {
	value := state
	label := locales.GitStageFile(name)
	b := ui.CheckboxStateBase(c.Key("stage"), &value).Size(theme.CheckSize, theme.CheckSize).Shrink(0).Center().
		Radius(theme.RadiusCheck).Border(theme.CheckBorder, p.Text3).Label(label).Tooltip(label)
	setButtonDisabled(b, disabled)
	if state != ui.CheckOff {
		b.Background(p.Accent).BorderColor(p.Accent)
	}
	b.Children(func() {
		switch state {
		case ui.CheckOn:
			ui.Icon(c, icons.Check).FontSize(theme.CheckIcon).TextColor(p.OnAccent)
		case ui.CheckMixed:
			ui.Icon(c, icons.Minus).FontSize(theme.CheckIcon).TextColor(p.OnAccent)
		}
	})
	b.OnClick(toggle)
}

func (w *Workbench) openGitFileDiff(f gitx.FileStatus) {
	w.openGitFileDiffFor(w.git.repoState, f)
}

func (w *Workbench) openGitFileDiffFor(rs *repoState, f gitx.FileStatus) {
	if rs == nil {
		rs = w.git.repoState
	}
	w.openDiffFor(rs, changeDiffMode(f), rs.absPath(f.Path), -1)
}

func changeDiffMode(f gitx.FileStatus) diffMode {
	if checkOf(f) == ui.CheckOn {
		return diffStaged
	}
	return diffWorking
}

func (w *Workbench) pinGitFileDiff(f gitx.FileStatus) {
	w.pinGitFileDiffFor(w.git.repoState, f)
}

func (w *Workbench) pinGitFileDiffFor(rs *repoState, f gitx.FileStatus) {
	if rs == nil {
		rs = w.git.repoState
	}
	file := rs.absPath(f.Path)
	if t := w.tabForInGroup(diffPath(diffWorking, file), w.activeGroup); t != nil {
		t.preview = false
	}
}

func (w *Workbench) openGitChangeFile(f gitx.FileStatus) {
	w.openGitChangeFileFor(w.git.repoState, f)
}

func (w *Workbench) openGitChangeFileFor(rs *repoState, f gitx.FileStatus) {
	if rs == nil {
		rs = w.git.repoState
	}
	if f.Conflict || gitChangeHasWorktree(f) {
		w.openFile(rs.absPath(f.Path), false)
	}
}
