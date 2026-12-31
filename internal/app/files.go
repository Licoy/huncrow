package app

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/fileicons"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// newItemKey is the tree's row of the input naming a new file or folder.
const newItemKey = "\x00new"

// springDelay is how long a dragged entry rests over a closed folder
// before it opens.
const springDelay = 600 * time.Millisecond

type editKind int

const (
	editNewFile editKind = iota + 1
	editNewFolder
	editRename
)

// treeEdit is a name being typed in a row of the tree: a new file's or
// folder's, or an entry's new name.
type treeEdit struct {
	kind editKind
	// dir is the folder a new entry goes in, after the row of after, at
	// its top when "".
	dir, after string
	// target is the entry renamed.
	target string
	text   string
	input  ui.Handle
	// focused tells that the input had the focus, which leaving commits;
	// selected that the name's stem was selected as it showed.
	focused, selected bool
}

// treeDrag is the entries dragged in the tree, by their paths.
type treeDrag []string

// treeClipboard holds file tree entries copied within a single remote
// workspace, whose paths the system clipboard cannot carry. Local entries
// go on the system clipboard instead.
type treeClipboard struct {
	wsID  string
	paths []string
}

// fileTree is the state of the files view: the folders listed, by their
// paths, and the rows.
type fileTree struct {
	paneHandle       ui.Handle
	state            ui.OutlineState[string]
	scroll           ui.ScrollState
	selected         int
	lastSelectedPath string
	selection        ui.Selection[string]
	// anchorOverride tracks a programmatically chosen single-selection anchor
	// (such as right-clicking an unselected row or revealing a path) because
	// ListState.Choose does not move the list's internal Shift pivot.
	anchorOverride     string
	shiftExtendPending bool
	shiftExtend        bool
	clearedByToggle    bool
	clipboard          treeClipboard
	// entries are the folders listed; kids their entries' paths; info the
	// entries by path.
	entries map[string][]workspace.Entry
	kids    map[string][]string
	info    map[string]workspace.Entry
	// tokens order the listings of each folder; loading are those under
	// way.
	tokens  map[string]uint64
	loading map[string]bool
	gen     uint64
	// opened are the folders open in the last frame; watched the
	// signature of those given to WatchDirs.
	opened   map[string]bool
	watched  string
	edit     *treeEdit
	changing map[string]bool
	// reveal is an entry to choose and scroll to once its row shows;
	// revealExtra holds companion entries (for example, after multi-file paste).
	reveal       string
	revealExtra  []string
	focusOutline bool
	// rootClosed hides the rows below the root of a single-folder workspace.
	// The roots of a multi-root workspace are rows, folded in state.Open.
	rootClosed bool
	// rootPress is how many quick clicks the press on the root row makes.
	rootPress int
	// spring is the folder a drag rests over, since springAt; springSeen
	// tells that a drag was over it in this frame.
	spring     string
	springAt   time.Time
	springSeen bool
	// doubled tells that a row was double-clicked in this frame, which
	// the outline reports as Enter is.
	doubled bool
	// repeatPress is the folder pressed by the third or a later of several
	// quick clicks, until the press ends.
	repeatPress string
}

// forgetAll empties the tree for another folder. Its outline state is
// kept in place, and not replaced by value, as the framework may still
// hold it from the last frame.
func (t *fileTree) forgetAll() {
	t.reset()
	t.state.Open.Clear()
	t.state.List.ScrollTo(0, ui.Start)
	t.scroll.X, t.scroll.Y = 0, 0
	t.clipboard = treeClipboard{}
	t.reveal, t.revealExtra = "", nil
	t.focusOutline, t.rootClosed = false, false
	t.spring, t.springSeen, t.doubled = "", false, false
	t.repeatPress = ""
	t.springAt = time.Time{}
}

// reset forgets the folders listed, keeping those open, as the folder
// opens again.
func (t *fileTree) reset() {
	t.entries = map[string][]workspace.Entry{}
	t.kids = map[string][]string{}
	t.info = map[string]workspace.Entry{}
	t.tokens = map[string]uint64{}
	t.loading = map[string]bool{}
	t.opened = map[string]bool{}
	t.watched = ""
	t.edit = nil
	t.selected = -1
	t.lastSelectedPath = ""
	t.selection.Clear()
	t.anchorOverride = ""
	t.shiftExtendPending, t.shiftExtend, t.clearedByToggle = false, false, false
	t.gen++
}

func (t *fileTree) loaded(dir string) bool {
	_, ok := t.entries[dir]
	return ok
}

// setEntries keeps the listing of dir.
func (t *fileTree) setEntries(dir string, entries []workspace.Entry) {
	for _, old := range t.kids[dir] {
		delete(t.info, old)
	}
	t.entries[dir] = entries
	kids := make([]string, len(entries))
	for i, e := range entries {
		kids[i] = e.Path
		t.info[e.Path] = e
	}
	t.kids[dir] = kids
	t.gen++
}

// forget drops what the tree knows of path and what is in it, as it is
// removed.
func (t *fileTree) forget(path string) {
	t.forgetWithStyle(fsutil.LocalStyle(), path)
}

func (t *fileTree) forgetWithStyle(style fsutil.PathStyle, path string) {
	for dir := range t.entries {
		if insideWithStyle(style, dir, path) {
			delete(t.entries, dir)
			delete(t.kids, dir)
		}
	}
	var drop []string
	for k := range t.selection.All() {
		if insideWithStyle(style, k, path) {
			drop = append(drop, k)
		}
	}
	for _, k := range drop {
		t.selection.Remove(k)
	}
	if t.anchorOverride != "" && insideWithStyle(style, t.anchorOverride, path) {
		t.anchorOverride = ""
		t.shiftExtendPending, t.shiftExtend = false, false
	}
	t.gen++
}

// children returns the rows under dir: its entries, with the input of a
// new entry among them, an empty list until it is listed, and nil for a
// file.
func (w *Workbench) treeChildren(dir string) []string {
	t := &w.tree
	if dir == newItemKey {
		return nil
	}
	if w.ws == nil || !w.ws.IsRoot(dir) {
		if e, ok := t.info[dir]; !ok || !e.IsDir {
			return nil
		}
	}
	kids := t.kids[dir]
	if kids == nil {
		kids = []string{}
	}
	ed := t.edit
	if ed == nil || ed.kind == editRename || ed.dir != dir {
		return kids
	}
	at := 0
	if i := slices.Index(kids, ed.after); i >= 0 {
		at = i + 1
	}
	return slices.Insert(slices.Clone(kids), at, newItemKey)
}

// listDir lists dir in the background.
func (w *Workbench) listDir(dir string) {
	ws, gen := w.ws, w.wsGen
	if ws == nil {
		return
	}
	t := &w.tree
	t.tokens[dir]++
	tok := t.tokens[dir]
	t.loading[dir] = true
	go func() {
		entries, err := ws.List(dir)
		w.update(func() {
			t := &w.tree
			if gen != w.wsGen || t.tokens[dir] != tok {
				return
			}
			delete(t.loading, dir)
			if err != nil {
				t.forget(dir)
				if ws.IsRoot(dir) {
					w.toast(locales.ListFailed(err.Error()))
				}
				return
			}
			t.setEntries(dir, entries)
		})
	}()
}

// revealRow has path, and extra with it, chosen and scrolled to once its row
// shows, opening the workspace root over it.
func (t *fileTree) revealRow(path string, extra []string) {
	t.reveal, t.revealExtra, t.rootClosed = path, extra, false
}

// toggleRoot folds or opens the root of a single-folder workspace. A row
// waiting to be revealed no longer is, as it would open the root again.
func (t *fileTree) toggleRoot() {
	t.rootClosed = !t.rootClosed
	t.reveal, t.revealExtra = "", nil
}

// selectRoot clears any child selection so creation and paste actions target
// the workspace root directory.
func (t *fileTree) selectRoot() {
	t.selected = -1
	t.lastSelectedPath = ""
	t.selection.Clear()
	t.anchorOverride = ""
	t.shiftExtendPending, t.shiftExtend, t.clearedByToggle = false, false, false
	t.state.List.Choose(-1)
}

func (t *fileTree) rowIndex(path string) int {
	if path == "" || path == newItemKey {
		return -1
	}
	for i := range t.state.Rows() {
		if t.state.Item(i) == path {
			return i
		}
	}
	return -1
}

// selectOnly replaces the tree selection with path and records it as the
// programmatic Shift-extension anchor.
func (t *fileTree) selectOnly(path string) {
	t.selection.Clear()
	t.shiftExtendPending, t.shiftExtend, t.clearedByToggle = false, false, false
	if path == "" || path == newItemKey {
		t.selected = -1
		t.anchorOverride = ""
		t.state.List.Choose(-1)
		return
	}
	t.selection.Add(path)
	t.anchorOverride = path
	if idx := t.rowIndex(path); idx >= 0 {
		t.state.List.Choose(idx)
	} else {
		t.selected = -1
		t.state.List.Choose(-1)
	}
}

// selectVisible selects the visible subset of paths and positions the cursor
// on active (falling back to the last visible selected path).
func (t *fileTree) selectVisible(paths []string, active string) {
	t.selection.Clear()
	t.shiftExtendPending, t.shiftExtend, t.clearedByToggle = false, false, false
	want := make(map[string]bool, len(paths))
	for _, p := range paths {
		if p != "" && p != newItemKey {
			want[p] = true
		}
	}
	lastIdx, lastPath, activeIdx := -1, "", -1
	for i := range t.state.Rows() {
		p := t.state.Item(i)
		if !want[p] {
			continue
		}
		t.selection.Add(p)
		lastIdx, lastPath = i, p
		if p == active {
			activeIdx = i
		}
	}
	switch {
	case activeIdx >= 0:
		t.state.List.Choose(activeIdx)
		t.anchorOverride = active
	case lastIdx >= 0:
		t.state.List.Choose(lastIdx)
		t.anchorOverride = lastPath
	default:
		t.selected = -1
		t.anchorOverride = ""
		t.state.List.Choose(-1)
	}
}

func (t *fileTree) applyAnchorOverride(c *ui.Context) {
	if !t.shiftExtend || t.anchorOverride == "" {
		return
	}
	t.shiftExtend = false
	anchorIdx := t.rowIndex(t.anchorOverride)
	if anchorIdx < 0 || t.selected < 0 || t.selected >= t.state.Rows() {
		t.anchorOverride = ""
		return
	}
	lo, hi := min(anchorIdx, t.selected), max(anchorIdx, t.selected)
	want := make(map[string]bool, hi-lo+1)
	for i := lo; i <= hi; i++ {
		if p := t.state.Item(i); p != "" && p != newItemKey {
			want[p] = true
		}
	}
	changed := t.selection.Len() != len(want)
	if !changed {
		for p := range want {
			if !t.selection.Has(p) {
				changed = true
				break
			}
		}
	}
	if changed {
		t.selection.Clear()
		for i := lo; i <= hi; i++ {
			if p := t.state.Item(i); p != "" && p != newItemKey {
				t.selection.Add(p)
			}
		}
		c.Invalidate()
	}
}

// prepareTreeContextSelection preserves an existing multi-selection when
// right-clicking one of its items, or switches to single-selecting path when
// right-clicking an unselected item.
func (w *Workbench) prepareTreeContextSelection(path string) {
	if path == "" || path == newItemKey {
		return
	}
	if !w.tree.selection.Has(path) {
		w.tree.selectOnly(path)
	}
}

// treeSelectedPaths returns all currently selected valid workspace entries
// in visible tree order.
func (w *Workbench) treeSelectedPaths() []string {
	t := &w.tree
	if w.ws == nil || t.selection.Len() == 0 {
		return nil
	}
	var paths []string
	for i := range t.state.Rows() {
		p := t.state.Item(i)
		if p == "" || p == newItemKey || t.info[p].Outside {
			continue
		}
		if t.selection.Has(p) {
			paths = append(paths, p)
		}
	}
	return paths
}

// treeContextPaths returns the paths targeted by a context menu opened on
// path: all selected tree entries in visible order when path is part of the
// selection, or path alone otherwise.
func (w *Workbench) treeContextPaths(path string) []string {
	if w.ws == nil || path == "" || path == newItemKey || w.tree.info[path].Outside {
		return nil
	}
	if w.tree.selection.Has(path) {
		if paths := w.treeSelectedPaths(); len(paths) > 0 {
			if !slices.Contains(paths, path) {
				paths = append(paths, path)
			}
			return paths
		}
	}
	return []string{path}
}

// selectedPath is the path of the active selected row, "" for none.
func (w *Workbench) selectedPath() string {
	t := &w.tree
	if t.selected >= 0 && t.selected < t.state.Rows() {
		if p := t.state.Item(t.selected); p != "" && p != newItemKey {
			if t.selection.Has(p) || (t.selection.Len() == 0 && !t.clearedByToggle) {
				return p
			}
		}
	}
	if paths := w.treeSelectedPaths(); len(paths) > 0 {
		return paths[len(paths)-1]
	}
	return ""
}

func (w *Workbench) isDir(path string) bool {
	if w.ws != nil && w.ws.IsRoot(path) {
		return true
	}
	e, ok := w.tree.info[path]
	return ok && e.IsDir
}

// filesView is the files view: the folder's tree, or a way to open one.
func (w *Workbench) filesView(c *ui.Context, p *theme.Palette) {
	if w.ws == nil {
		ui.Column(c).Grow(1).MinHeight(0).Center().Gap(theme.Space6).Padding(theme.Space24).Children(func() {
			ui.Icon(c, icons.FolderOpen).FontSize(theme.EmptyIconSize).TextColor(p.Text3).Margin(0, 0, theme.Space4, 0)
			ui.Text(c, locales.FilesEmptyTitle()).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).
				TextColor(p.Text2).TextAlign(ui.Center)
			ui.Text(c, locales.FilesEmptyHint()).FontSize(theme.FontSmall).TextColor(p.Text3).TextAlign(ui.Center)
			textButton(c.Key("files-open-folder"), p, locales.ActionOpenFolder(), buttonPrimary).
				Cursor(ui.CursorPointer).Margin(theme.Space8, 0, 0, 0).OnClick(w.chooseFolder)
		})
		return
	}
	t := &w.tree
	root := w.ws.Root()
	multi := w.ws.IsMultiRoot()
	t.state.List.Selected = &t.selected
	t.state.List.Selection = &t.selection
	t.state.Generation = t.gen
	style := w.pathStyle()
	t.state.List.Label = func(i int) string {
		item := t.state.Item(i)
		if multi && w.ws.IsRoot(item) {
			if f, ok := w.ws.FolderFor(item); ok {
				return f.Name
			}
		}
		return style.Base(item)
	}
	t.state.List.DragRows = func(rows []int) any {
		t.repeatPress = "" // the press drags, and clicks nothing
		var d treeDrag
		for _, r := range rows {
			if it := t.state.Item(r); it != newItemKey && !w.ws.IsRoot(it) {
				d = append(d, it)
			}
		}
		if len(d) == 0 {
			return nil
		}
		return d
	}
	t.state.Prefix = func(r ui.OutlineRow) { treePrefix(c, p, r) }
	t.springSeen, t.doubled = false, false
	var outline ui.Element
	pane := ui.Column(c.Key("files-pane")).Bind(&t.paneHandle).Grow(1).MinHeight(0).AlignItems(ui.Stretch)
	pane.Children(func() {
		var topItems []string
		if multi {
			w.treeWorkspaceHeader(c, p)
			topItems = w.ws.Roots()
		} else {
			w.treeRootRow(c, p, root)
			var children []string
			if !t.rootClosed {
				children = w.treeChildren(root)
			}
			topItems = children
			if !t.rootClosed && t.loaded(root) && !t.loading[root] && len(children) == 0 {
				ui.Column(c).Shrink(0).Gap(theme.Space6).Padding(theme.Space12).Children(func() {
					ui.Text(c, locales.FilesFolderEmpty()).FontSize(theme.FontSmall).TextColor(p.Text3)
					textButton(c.Key("files-empty-create"), p, locales.ActionNewFile(), buttonNormal).
						Tooltip(w.withKeys(locales.ActionNewFile(), "tree.newFile")).
						OnClick(func() { w.startCreateAt(root, false) })
				})
			}
		}
		themed := ui.Themed(c, theme.Tree(c.Theme(), p)).Grow(1).MinHeight(0).AlignItems(ui.Stretch).
			Background(ui.Transparent)
		themed.ObserveInput(func(ev ui.InputEvent) {
			switch ev.Kind {
			case ui.InputPointerDown:
				t.repeatPress = ""
				if ev.Button == 0 {
					if ev.Mods&ui.Shift != 0 {
						if t.anchorOverride != "" {
							t.shiftExtendPending = true
						}
					} else {
						t.anchorOverride = ""
						t.shiftExtendPending, t.shiftExtend = false, false
					}
				}
			case ui.InputPointerUp:
				if ev.Button == 0 && t.shiftExtendPending {
					t.shiftExtendPending = false
					if t.anchorOverride != "" {
						t.shiftExtend = true
					}
				}
			case ui.InputKeyDown:
				switch ev.Key {
				case ui.KeyUp, ui.KeyDown, ui.KeyHome, ui.KeyEnd, ui.KeyPageUp, ui.KeyPageDown:
					if ev.Mods&ui.Shift != 0 {
						if t.anchorOverride != "" {
							t.shiftExtend = true
						}
					} else if ev.Mods == 0 {
						t.anchorOverride = ""
						t.shiftExtendPending, t.shiftExtend = false, false
					}
				case ui.KeyLeft, ui.KeyRight:
					t.anchorOverride = ""
					t.shiftExtendPending, t.shiftExtend = false, false
				case ui.KeyA:
					if ev.Mods&ui.Cmd != 0 {
						t.anchorOverride = ""
						t.shiftExtendPending, t.shiftExtend = false, false
					}
				}
			}
		})
		themed.Children(func() {
			outline = ui.Outline(c, &t.state, topItems, w.treeChildren, func(path string) {
				w.treeRow(c, p, path)
			}).Grow(1).TrackScroll(&t.scroll).Padding(0, theme.ScrollbarGutter, theme.Space6, theme.Space6).Label(locales.ViewFiles())
			w.treeStickyOverlay(c, p, outline)
			if w.isRemote() {
				if paths := outline.DroppedFiles(); len(paths) > 0 {
					w.uploadDroppedLocalPaths(paths, root)
				}
			}
			w.treeOutlineContextMenu(c, outline, root)
		})
	})
	t.applyAnchorOverride(c)
	w.ensureSelectedClearsSticky(outline.Bounds().H)
	if t.selection.Len() > 0 || t.selected < 0 {
		t.clearedByToggle = false
	} else if t.selected >= 0 {
		t.clearedByToggle = true
	}
	if !t.springSeen {
		t.spring = ""
	}
	w.treeKeys(c, pane, outline)
	w.afterTree(c, root)
}

func (w *Workbench) treeOutlineContextMenu(c *ui.Context, outline ui.Element, root string) {
	bounds := outline.Bounds()
	isDarwin := w.goos == "darwin"
	outline.HandleInput(func(ev ui.InputEvent) bool {
		// The field of a name being typed has an editing menu of its own.
		if ed := w.tree.edit; ed != nil && (ev.Kind == ui.InputKeyDown ||
			ev.Kind == ui.InputPointerDown && ed.input.Bounds(c).Contains(bounds.X+ev.X, bounds.Y+ev.Y)) {
			return false
		}
		if ev.Kind == ui.InputPointerDown {
			if ev.Button == 1 || (isDarwin && ev.Button == 0 && ev.Mods&ui.Ctrl != 0) {
				w.tree.selectRoot()
				if w.isMultiRoot() {
					w.openPointerContextMenu(bounds.X+ev.X, bounds.Y+ev.Y, w.treeWorkspaceMenuEntries())
				} else {
					w.openPointerContextMenu(bounds.X+ev.X, bounds.Y+ev.Y, w.treeRootMenuEntries(root))
				}
				return true
			}
			if ev.Button == 0 {
				w.tree.selectRoot()
			}
		}
		if ev.Kind == ui.InputKeyDown && (ev.Key == ui.KeyContextMenu || (ev.Key == ui.KeyF10 && ev.Mods == ui.Shift)) {
			w.openTreeKeyboardContextMenu(bounds, root)
			return true
		}
		return false
	})
	if w.tree.edit == nil && (outline.Shortcut(ui.Shift, ui.KeyF10) || outline.Shortcut(0, ui.KeyContextMenu)) {
		w.openTreeKeyboardContextMenu(bounds, root)
	}
}

func (w *Workbench) openTreeKeyboardContextMenu(bounds ui.Rect, root string) {
	if sel := w.selectedPath(); sel != "" {
		w.openKeyboardContextMenu(bounds, w.liveTreeRowMenu(sel))
		return
	}
	if w.isMultiRoot() {
		w.openKeyboardContextMenu(bounds, w.treeWorkspaceMenuEntries())
		return
	}
	w.openKeyboardContextMenu(bounds, w.treeRootMenuEntries(root))
}

// treeWorkspaceHeader renders the multi-root workspace banner above the
// Explorer outline, showing the workspace name, folder count, and quick add
// button.
func (w *Workbench) treeWorkspaceHeader(c *ui.Context, p *theme.Palette) {
	row := ui.Row(c.Key("tree-workspace-header")).Height(theme.TreeRowHeight).Shrink(0).
		Margin(0, theme.Space6, theme.Space2, theme.Space6).
		Padding(0, theme.Space4, 0, theme.Space8).Gap(theme.Space6).
		Radius(theme.RadiusS).AlignItems(ui.Center)
	row.Children(func() {
		ui.Icon(c, icons.Files).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
		ui.Text(c, w.projectName()).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).
			TextColor(p.Text2).SingleLine().MinWidth(0).Shrink(1)
		ui.Spacer(c)
		ui.Text(c, locales.WorkspaceHeaderFolders(len(w.ws.Folders()))).FontSize(theme.FontCaption).
			TextColor(p.Text3).SingleLine().Shrink(0)
		IconButton{Icon: icons.NewFolder, Label: locales.ActionWorkspaceAddFolder()}.
			Build(c.Key("tree-ws-add-folder")).OnClick(w.chooseAddFolders)
	})
	w.contextMenu(row, func() []menuEntry {
		return w.treeWorkspaceMenuEntries()
	})
}

func (w *Workbench) treeWorkspaceMenuEntries() []menuEntry {
	entries := []menuEntry{
		{
			Icon:     icons.NewFolder,
			Label:    locales.ActionWorkspaceAddFolder(),
			Disabled: w.isRemote(),
			Do:       w.chooseAddFolders,
		},
		{
			Icon:     icons.Save,
			Label:    locales.ActionWorkspaceSaveAs(),
			Disabled: w.ws == nil || w.isRemote(),
			Do:       w.saveWorkspaceAs,
		},
	}
	if w.ws != nil && w.ws.WorkspaceFile() != "" {
		entries = append(entries, menuEntry{
			Icon:  icons.CodeFile,
			Label: locales.ActionWorkspaceOpenConfig(),
			Do:    w.openWorkspaceConfigFile,
		})
	}
	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{
			Icon:  icons.CollapseAll,
			Label: locales.ActionCollapseAll(),
			Do:    w.collapseAll,
		},
	)
	return entries
}

func (w *Workbench) fileIcons(p *theme.Palette) fileicons.Theme {
	return fileicons.Theme{Name: w.set.FileIconTheme, Dark: p.Dark}
}

// Image uses the row color for Lucide's currentColor and keeps the other
// themes' original SVG colors.
func fileIconImage(c *ui.Context, icon *ui.SVG, color ui.Color) ui.Element {
	return ui.Image(c, icon).Size(theme.FileIconSize, theme.FileIconSize).TextColor(color).Shrink(0)
}

// treeRootRow renders the clickable workspace root header above the file tree.
// Clicking it folds or opens the tree, as a click on any folder does, and
// clears child selection so new files, folders, and paste actions target the
// workspace root.
func (w *Workbench) treeRootRow(c *ui.Context, p *theme.Palette, root string) {
	t := &w.tree
	name := w.projectName()
	selected := t.selected < 0 && t.selection.Len() == 0
	row := ui.ButtonBase(c.Key("tree-root")).Height(theme.TreeRowHeight).Shrink(0).
		Margin(0, theme.Space6, theme.Space2, theme.Space6).
		Padding(0, theme.Space8, 0, theme.TreeInset).Gap(theme.Space6).
		Radius(theme.RadiusS).Justify(ui.Start).Cursor(ui.CursorPointer).
		Label(name).Tooltip(locales.TreeRootSelect()).Selected(selected).Expanded(!t.rootClosed).
		Background(ui.Transparent)
	color := p.Text2
	if row.Hovered() || row.Pressed() {
		row.Background(p.Hover)
		color = p.Text
	}
	if selected {
		row.Background(p.Select)
		color = p.AccentText
	}
	if _, ok := ui.DragOver[treeDrag](row); ok {
		row.Background(p.Hover)
	}
	if d, ok := ui.Drop[treeDrag](row); ok {
		w.dropOn(d, root, c.Modifiers()&ui.Alt != 0)
	}
	if w.isRemote() {
		if row.FileDragOver() {
			row.Background(p.Select)
			color = p.AccentText
		}
		if paths := row.DroppedFiles(); len(paths) > 0 {
			w.uploadDroppedLocalPaths(paths, root)
		}
	}
	row.Children(func() {
		chevron := icons.ChevronDown
		if t.rootClosed {
			chevron = icons.ChevronRight
		}
		ui.Icon(c, chevron).FontSize(theme.TreeChevron).TextColor(p.Text3).Shrink(0)
		fileIconImage(c, w.fileIcons(p).Root(name, !t.rootClosed), color)
		ui.Text(c, name).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).TextColor(color).
			SingleLine().MinWidth(0).Shrink(1)
	})
	w.contextMenu(row, func() []menuEntry {
		t.selectRoot()
		return w.treeRootMenuEntries(root)
	})
	row.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			t.rootPress = ev.Clicks
		}
	})
	if row.Clicked() {
		t.selectRoot()
		t.focusOutline = true
		// As with the folders below, the second click of a double click and
		// clicks with a modifier leave it as it is.
		if t.rootPress != 2 && row.ClickModifiers() == 0 {
			t.toggleRoot()
		}
		t.rootPress = 0 // Enter and Space press nothing
	}
}

// treePrefix is the start of a row: the guides of the levels above it,
// and the chevron of a folder.
func treePrefix(c *ui.Context, p *theme.Palette, r ui.OutlineRow) {
	indent := theme.TreeInset + float32(r.Depth)*theme.TreeIndent
	ui.Row(c).Height(theme.TreeRowHeight).Shrink(0).Cursor(ui.CursorPointer).
		HandleInput(func(ui.InputEvent) bool { return false }).Children(func() {
		for i := range r.Depth {
			ui.Box(c).Absolute().Left(theme.TreeInset + float32(i)*theme.TreeIndent + theme.TreeGuideX).
				Top(0).Bottom(0).Width(theme.Hairline).Background(p.Guide).PassThrough()
		}
		ui.Box(c).Width(indent).Shrink(0)
		a := r.Arrow().Size(theme.TreeChevron, theme.TreeRowHeight).Center().Cursor(ui.CursorPointer)
		if r.Branch {
			a.Children(func() {
				icon := icons.ChevronRight
				if r.Open {
					icon = icons.ChevronDown
				}
				ui.Icon(c, icon).FontSize(theme.TreeChevron).TextColor(p.Text3)
			})
		}
	})
}

// treeRow is the content of the row of path: its icon and name, or the
// input of its new name.
func (w *Workbench) treeRow(c *ui.Context, p *theme.Palette, path string) {
	t := &w.tree
	if path == newItemKey {
		ed := t.edit
		ui.Row(c).Grow(1).Height(theme.TreeRowHeight).Gap(theme.Space6).Padding(0, theme.Space8, 0, theme.Space6).
			Children(func() {
				fileIconImage(c, w.fileIcons(p).Lookup(ed.text, ed.kind == editNewFolder, false), p.Text)
				w.treeInput(c, p, ed)
			})
		return
	}
	if w.ws != nil && w.ws.IsMultiRoot() && w.ws.IsRoot(path) {
		w.treeMultiRootRow(c, p, path)
		return
	}
	e := t.info[path]
	open := e.IsDir && t.state.Open.Has(path)
	row := ui.Row(c).Grow(1).MinWidth(0).Height(theme.TreeRowHeight).Gap(theme.Space6).
		Padding(0, theme.Space8, 0, theme.Space6).FontSize(theme.FontBody).TextColor(p.Text)
	if ed := t.edit; ed != nil && ed.kind == editRename && ed.target == path {
		row.Children(func() {
			fileIconImage(c, w.fileIcons(p).Lookup(e.Name, e.IsDir, open), p.Text)
			w.treeInput(c, p, ed)
		})
		return
	}
	if e.Outside {
		row.Tooltip(locales.WorkspacePathOutside()).Cursor(ui.CursorDefault)
		row.Children(func() {
			ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning)
			ui.Text(c, e.Name).SingleLine().MinWidth(0).Shrink(1)
		})
		return
	}
	row.Cursor(ui.CursorPointer)
	row.Children(func() {
		mark, kind := w.git.treeFileMark(path), markNone
		if e.IsDir {
			kind = w.git.treeDirMark(path)
		} else {
			kind = mark.kind
		}
		rowKind := kind
		if e.IsDir && rowKind == markNone {
			rowKind = mark.kind
		}
		dirty := false
		if tab := w.tabFor(path); tab != nil && tab.dirty() {
			dirty = true
		}
		selected := t.selection.Has(path)
		style := resolveTreeRowStyle(p, e.IsDir, rowKind, w.git.treeIsIgnored(path), selected, dirty)
		errors := w.fileErrorCount(path)
		if !e.IsDir && errors > 0 && !selected {
			style.textColor = p.Deleted
		}
		img := fileIconImage(c, w.fileIcons(p).Lookup(e.Name, e.IsDir, open), style.textColor)
		if style.dimIcon {
			img.Opacity(theme.TreeIgnoredIconAlpha)
		}
		name := ui.Text(c, e.Name).SingleLine().MinWidth(0).Shrink(1).TextColor(style.textColor)
		if style.bold {
			name.FontWeight(theme.WeightSemibold)
		}
		if !e.IsDir && errors > 0 {
			name.Description(locales.StatusErrors(errors))
			if selected {
				fileErrorIndicator(c, p, errors)
			} else if dirty {
				ui.Box(c).Size(theme.DotSize, theme.DotSize).Shrink(0).Radius(theme.RadiusFull).
					Background(p.Accent).Label(locales.TabUnsaved())
			}
		}
		switch {
		case e.IsDir && kind != markNone:
			ui.Spacer(c)
			ui.Box(c).Size(theme.TreeDotSize, theme.TreeDotSize).Shrink(0).Radius(theme.RadiusFull).
				Background(markColor(p, kind).Alpha(theme.TreeDotAlpha)).Label(locales.TreeHasChanges())
		case mark.letter != "":
			ui.Spacer(c)
			ui.Text(c, mark.letter).Font(theme.CodeFont).FontSize(theme.FontLetter).TextColor(markColor(p, kind)).
				Width(theme.GitLetterWidth).TextAlign(ui.Center).Shrink(0).Label(markName(mark))
		}
	})
	dir := path
	if !e.IsDir {
		dir = w.pathStyle().Dir(path)
	}
	if d, ok := ui.Drop[treeDrag](row); ok {
		w.dropOn(d, dir, c.Modifiers()&ui.Alt != 0)
	}
	if _, ok := ui.DragOver[treeDrag](row); ok {
		row.Background(p.Hover)
		if e.IsDir && !open {
			t.springSeen = true
			if t.spring != path {
				t.spring, t.springAt = path, time.Now()
			}
			if wait := springDelay - time.Since(t.springAt); wait > 0 {
				c.After(wait)
			} else {
				t.state.Open.Add(path)
				t.spring = ""
			}
		}
	}
	if w.isRemote() {
		if row.FileDragOver() {
			row.Background(p.Select)
			if e.IsDir && !open {
				t.springSeen = true
				if t.spring != path {
					t.spring, t.springAt = path, time.Now()
				}
				if wait := springDelay - time.Since(t.springAt); wait > 0 {
					c.After(wait)
				} else {
					t.state.Open.Add(path)
					t.spring = ""
				}
			}
		}
		if paths := row.DroppedFiles(); len(paths) > 0 {
			w.uploadDroppedLocalPaths(paths, dir)
		}
	}
	itemPath := path
	menu := func() []menuEntry {
		w.prepareTreeContextSelection(itemPath)
		return w.liveTreeRowMenu(itemPath)
	}
	if e.IsDir {
		w.folderRowInput(row, path, menu)
		return
	}
	switch {
	case row.RowDoubleClicked() && c.Modifiers()&(ui.Cmd|ui.Shift) == 0:
		t.doubled = true
		w.openFile(path, false)
	case row.RowClicked():
		w.openFile(path, true)
	}
	w.contextMenu(row, menu)
}

// folderRowInput has the clicks of a folder's row open and close it, and
// attaches its context menu. Every quick click counts but the second, so
// that a double click leaves the folder as one click does. The list reports
// no click after a double click (RowClicked), so those are taken from the
// pointer: from the count of the press to its release on the same row.
func (w *Workbench) folderRowInput(row ui.Element, path string, menu func() []menuEntry) {
	t := &w.tree
	if row.RowDoubleClicked() {
		t.doubled = true
	}
	if row.RowClicked() {
		t.toggleDir(path)
	}
	w.contextMenuWith(row, func(ev ui.InputEvent) {
		if ev.Clicks > 2 && ev.Mods == 0 {
			t.repeatPress = path
		}
	}, menu)
	row.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind != ui.InputPointerUp || ev.Button != 0 || t.repeatPress != path {
			return
		}
		t.repeatPress = ""
		if !ev.Canceled {
			t.toggleDir(path)
		}
	})
}

func (t *fileTree) toggleDir(path string) {
	if t.state.Open.Has(path) {
		t.state.Open.Remove(path)
	} else {
		t.state.Open.Add(path)
	}
}

type treeRowStyle struct {
	textColor ui.Color
	bold      bool
	dimIcon   bool
}

// resolveTreeRowStyle computes a file-tree row's text color, weight, and icon
// dimming with clear, non-conflicting precedence (lowest to highest):
//  1. Default text (p.Text) and full-opacity icon.
//  2. Git-ignored (ignored && kind == markNone): muted text (p.TreeIgnored())
//     and dimmed icon.
//  3. Git status (kind != markNone): overrides ignored; files take their Git
//     status color, directories keep p.Text (with a trailing status dot), and
//     icons stay full opacity.
//  4. Selected row: p.AccentText + semibold; icon stays dimmed when ignored
//     without a Git status mark.
//  5. Dirty unsaved editor tab: p.AccentText.
func resolveTreeRowStyle(p *theme.Palette, isDir bool, kind markKind, ignored, selected, dirty bool) treeRowStyle {
	st := treeRowStyle{textColor: p.Text}
	if ignored && kind == markNone {
		st.textColor = p.TreeIgnored()
		st.dimIcon = true
	}
	if kind != markNone && !isDir {
		st.textColor = markColor(p, kind)
	}
	if selected {
		st.textColor = p.AccentText
		st.bold = true
	}
	if dirty {
		st.textColor = p.AccentText
	}
	return st
}

// treeInput is the input of a name typed in a row: Enter, or leaving it,
// commits it, Escape forgets it.
func (w *Workbench) treeInput(c *ui.Context, p *theme.Palette, ed *treeEdit) {
	in := w.textInputBase(c, &ed.text).Bind(&ed.input).Grow(1).MinWidth(0).Height(theme.TreeInputHeight).
		Padding(0, theme.Space4).Radius(theme.RadiusS).Background(p.Elev).Border(theme.Hairline, p.Accent).
		FontSize(theme.FontBody).TextColor(p.Text).CaretColor(p.Accent).Label(editLabel(ed.kind)).AutoFocus()
	if !ed.selected {
		ed.selected = true
		stem := ed.text
		if ed.kind == editRename && !w.isDir(ed.target) {
			if ext := w.pathStyle().Ext(stem); ext != stem {
				stem = strings.TrimSuffix(stem, ext)
			}
		}
		in.SetTextSelection(0, utf8.RuneCountInString(stem))
	}
	switch {
	case in.Shortcut(0, ui.KeyEscape):
		w.tree.edit = nil
		w.tree.gen++
	case in.Submitted():
		w.commitEdit()
	case in.Focused() || w.editMenu.open():
		ed.focused = true
	case ed.focused:
		w.commitEdit()
	}
}

func editLabel(k editKind) string {
	switch k {
	case editNewFolder:
		return locales.ActionNewFolder()
	case editRename:
		return locales.ActionRename()
	}
	return locales.ActionNewFile()
}

// treeMultiRootRow renders one top-level folder root inside a multi-root
// workspace outline.
func (w *Workbench) treeMultiRootRow(c *ui.Context, p *theme.Palette, root string) {
	t := &w.tree
	open := t.state.Open.Has(root)
	iconName := w.pathStyle().Base(root)
	name := iconName
	if f, ok := w.ws.FolderFor(root); ok && f.Name != "" {
		name = f.Name
		iconName = f.Name
	}
	if labels := w.ws.DisambiguatedFolderLabels(); labels[root] != "" {
		name = labels[root]
	}
	row := ui.Row(c).Grow(1).MinWidth(0).Height(theme.TreeRowHeight).Gap(theme.Space6).
		Padding(0, theme.Space8, 0, theme.Space6).FontSize(theme.FontBody).
		Cursor(ui.CursorPointer).Tooltip(formatDisplayPath(root, w.opts.HomeDir))
	row.Children(func() {
		kind := w.git.treeDirMark(root)
		color := p.Text
		if t.selection.Has(root) {
			color = p.AccentText
		}
		fileIconImage(c, w.fileIcons(p).Root(iconName, open), color)
		ui.Text(c, name).FontWeight(theme.WeightSemibold).SingleLine().MinWidth(0).Shrink(1).TextColor(color)
		if kind != markNone {
			ui.Spacer(c)
			ui.Box(c).Size(theme.TreeDotSize, theme.TreeDotSize).Shrink(0).Radius(theme.RadiusFull).
				Background(markColor(p, kind).Alpha(theme.TreeDotAlpha)).Label(locales.TreeHasChanges())
		}
	})
	if d, ok := ui.Drop[treeDrag](row); ok {
		w.dropOn(d, root, c.Modifiers()&ui.Alt != 0)
	}
	if _, ok := ui.DragOver[treeDrag](row); ok {
		row.Background(p.Hover)
		if !open {
			t.springSeen = true
			if t.spring != root {
				t.spring, t.springAt = root, time.Now()
			}
			if wait := springDelay - time.Since(t.springAt); wait > 0 {
				c.After(wait)
			} else {
				t.state.Open.Add(root)
				t.spring = ""
			}
		}
	}
	itemRoot := root
	w.folderRowInput(row, root, func() []menuEntry {
		w.prepareTreeContextSelection(itemRoot)
		return w.liveTreeRowMenu(itemRoot)
	})
}

// treeRowMenuEntries builds the context menu for a file or subfolder row.
func (w *Workbench) treeRowMenuEntries(path string) []menuEntry {
	if w.ws != nil && w.ws.IsRoot(path) {
		if w.ws.IsMultiRoot() {
			return w.treeMultiRootMenuEntries(path)
		}
		return w.treeRootMenuEntries(path)
	}
	targets := w.treeContextPaths(path)
	multi := len(targets) > 1
	pasteDir := w.resolvePasteDir(path)
	entries := []menuEntry{
		w.treeGitMenu(path, w.isDir(path)),
		w.aiTreeRowMenuEntry(path),
		w.treeOpenInMenu(path),
		{Sep: true},
		{
			Icon:  icons.NewFile,
			Label: locales.ActionNewFile(),
			Do:    func() { w.startCreateAt(path, false) },
		},
		{
			Icon:  icons.NewFolder,
			Label: locales.ActionNewFolder(),
			Do:    func() { w.startCreateAt(path, true) },
		},
	}
	if w.isRemote() {
		if w.isDir(path) {
			entries = append(entries, menuEntry{
				Icon:  icons.RemoteUpload,
				Label: locales.ActionUploadLocalFile(),
				Do:    func() { w.pickUploadLocalFiles(path) },
			})
		} else {
			entries = append(entries, menuEntry{
				Icon:  icons.Pull,
				Label: locales.ActionDownloadRemoteFile(),
				Do:    func() { w.downloadRemoteFile(path) },
			})
		}
	}
	return append(entries,
		menuEntry{Sep: true},
		menuEntry{
			Icon:     icons.Copy,
			Label:    locales.ActionCopy(),
			Shortcut: w.shortcut(actionTreeCopy).Text,
			Disabled: len(targets) == 0,
			Do:       func() { w.copyTreePaths(targets) },
		},
		menuEntry{
			Icon:     icons.OpenFile,
			Label:    locales.ActionPaste(),
			Shortcut: w.shortcut(actionTreePaste).Text,
			Disabled: !w.canPasteTree() || pasteDir == "",
			Do:       func() { w.pasteTreeInto(pasteDir) },
		},
		w.treeCopyPathMenu(targets),
		menuEntry{Sep: true},
		menuEntry{
			Icon:     icons.Edit,
			Label:    locales.ActionRename(),
			Shortcut: w.shortcut("tree.rename").Text,
			Disabled: multi,
			Do:       func() { w.startRename(path) },
		},
		menuEntry{
			Icon:     icons.Delete,
			Label:    locales.ActionDelete(),
			Shortcut: w.shortcut("tree.delete").Text,
			Danger:   true,
			Do:       func() { w.trashPaths(targets) },
		},
	)
}

// treeRootMenuEntries builds the context menu for the workspace root row and
// empty space below the file tree.
func (w *Workbench) treeRootMenuEntries(root string) []menuEntry {
	entries := []menuEntry{
		w.treeGitMenu(root, true),
		w.aiTreeRootMenuEntry(root),
		w.treeOpenInMenu(root),
		{Sep: true},
		{
			Icon:  icons.NewFile,
			Label: locales.ActionNewFile(),
			Do:    func() { w.startCreateAt(root, false) },
		},
		{
			Icon:  icons.NewFolder,
			Label: locales.ActionNewFolder(),
			Do:    func() { w.startCreateAt(root, true) },
		},
	}
	if w.isRemote() {
		entries = append(entries, menuEntry{
			Icon:  icons.RemoteUpload,
			Label: locales.ActionUploadLocalFile(),
			Do:    func() { w.pickUploadLocalFiles(root) },
		})
	}
	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{
			Icon:     icons.OpenFile,
			Label:    locales.ActionPaste(),
			Shortcut: w.shortcut(actionTreePaste).Text,
			Disabled: !w.canPasteTree(),
			Do:       func() { w.pasteTreeInto(root) },
		},
		w.treeCopyPathMenu([]string{root}),
		menuEntry{Sep: true},
	)
	if !w.isRemote() && !w.isMultiRoot() {
		entries = append(entries, menuEntry{
			Icon:  icons.NewFolder,
			Label: locales.ActionWorkspaceAddFolder(),
			Do:    w.chooseAddFolders,
		})
	}
	return append(entries, menuEntry{
		Icon:  icons.CollapseAll,
		Label: locales.ActionCollapseAll(),
		Do:    w.collapseAll,
	})
}

// treeMultiRootMenuEntries builds the context menu for one root folder row in
// a multi-root workspace.
func (w *Workbench) treeMultiRootMenuEntries(root string) []menuEntry {
	canRemove := w.ws != nil && len(w.ws.Folders()) > 1
	return append(w.treeRootMenuEntries(root),
		menuEntry{
			Icon:  icons.NewFolder,
			Label: locales.ActionWorkspaceAddFolder(),
			Do:    w.chooseAddFolders,
		},
		menuEntry{
			Icon:     icons.Close,
			Label:    locales.ActionWorkspaceRemoveFolder(),
			Disabled: !canRemove,
			Do:       func() { w.removeFolderFromWorkspace(root) },
		},
	)
}

// treeOpenInMenu is the submenu opening path in the system's file manager or
// a terminal, or its only item where there is but one, as on a remote host.
func (w *Workbench) treeOpenInMenu(path string) menuEntry {
	terminal := menuEntry{
		Icon:  icons.Terminal,
		Label: w.openInTerminalLabel(),
		Do:    func() { w.openPathInTerminal(path) },
	}
	if w.isRemote() {
		return terminal
	}
	return menuEntry{Icon: icons.ExternalLink, Label: locales.MenuOpenIn(), Sub: []menuEntry{
		{
			Icon:  icons.FolderOpen,
			Label: w.revealLabel(),
			Do:    func() { mygo.Shell.ShowItemInFolder(path) },
		},
		terminal,
	}}
}

// treeCopyPathMenu is the submenu copying the absolute or relative paths of
// targets as text.
func (w *Workbench) treeCopyPathMenu(targets []string) menuEntry {
	return menuEntry{Icon: icons.Copy, Label: w.copyPathLabel(), Sub: []menuEntry{
		{
			Label: locales.MenuPathAbsolute(),
			Do:    func() { w.copyTreePathText(targets, false) },
		},
		{
			Label: locales.MenuPathRelative(),
			Do:    func() { w.copyTreePathText(targets, true) },
		},
	}}
}

func (w *Workbench) copyPathLabel() string {
	if w.isRemote() {
		return locales.ActionCopyRemotePath()
	}
	return locales.ActionCopyPath()
}

func (w *Workbench) openInTerminalLabel() string {
	if w.isRemote() {
		return locales.ActionOpenInRemoteTerminal()
	}
	return locales.ActionOpenInTerminal()
}

func (w *Workbench) openPathInTerminal(path string) {
	if w.isRemote() {
		dir := path
		if dir != "" && !w.isDir(dir) {
			dir = w.pathStyle().Dir(dir)
		}
		w.openRemoteTerminal(dir)
		return
	}
	w.openInTerminal(path)
}

// revealLabel names showing a file in the system's file manager.
func (w *Workbench) revealLabel() string {
	switch w.goos {
	case "darwin":
		return locales.ActionRevealFinder()
	case "windows":
		return locales.ActionRevealExplorer()
	}
	return locales.ActionRevealFileManager()
}

// treeKeys are the tree's own keys, while it has the focus: those the
// keymap binds while the tree has the focus (treeFocus), as renaming,
// opening, copying, pasting and moving chosen entries to the trash.
//
// The outline takes Enter itself, which it reports as Submitted, as it
// does a double click.
func (w *Workbench) treeKeys(c *ui.Context, pane, outline ui.Element) {
	if w.tree.edit != nil {
		return
	}
	enter := outline.Submitted() && !w.tree.doubled
	for _, p := range w.keyIdx.tree {
		pressed := false
		if p.mods == 0 && p.key == ui.KeyEnter {
			pressed = enter
		} else {
			pressed = pane.Shortcut(p.mods, p.key)
		}
		if pressed {
			w.pressTree(p.km)
		}
	}
}

// openSelected opens the entry chosen in the tree: a file in a tab, a
// folder in the tree.
func (w *Workbench) openSelected() {
	path := w.selectedPath()
	switch {
	case path == "":
	case w.tree.info[path].Outside:
		w.toast(locales.WorkspacePathOutside())
	case w.isDir(path):
		w.tree.toggleDir(path)
	default:
		w.openFile(path, false)
	}
}

// afterTree follows the folders open once the tree is built: those opened
// list again, those not listed yet list, the watch hears of them, hidden
// selections are pruned, and an entry to reveal is chosen once its row shows.
func (w *Workbench) afterTree(c *ui.Context, root string) {
	t := &w.tree
	now := map[string]bool{}
	for dir := range t.state.Open.All() {
		now[dir] = true
		if (!t.opened[dir] || !t.loaded(dir)) && !t.loading[dir] && w.isDir(dir) {
			w.listDir(dir)
		}
	}
	t.opened = now
	roots := w.ws.Roots()
	dirs := slices.Clone(roots)
	for dir := range now {
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	if len(dirs) > len(roots) {
		slices.Sort(dirs[len(roots):])
	}
	if sig := strings.Join(dirs, "\x00"); sig != t.watched {
		t.watched = sig
		w.watchDirs(dirs)
	}
	rootsLoaded := true
	for _, r := range roots {
		if !t.loaded(r) {
			rootsLoaded = false
			break
		}
	}
	if rootsLoaded && (t.selection.Len() > 0 || t.anchorOverride != "") {
		w.pruneHiddenSelection(root)
	}
	if t.reveal != "" {
		if idx := t.rowIndex(t.reveal); idx >= 0 {
			if len(t.revealExtra) > 0 {
				t.selectVisible(append(slices.Clone(t.revealExtra), t.reveal), t.reveal)
			} else {
				t.selectOnly(t.reveal)
			}
			w.scrollTreeRowIntoView(idx, t.state.List.Bounds(c).H)
			t.lastSelectedPath = t.reveal
			t.reveal = ""
			t.revealExtra = nil
		}
	}
	if t.focusOutline {
		t.focusOutline = false
		t.state.List.Focus(c)
	}
}

func (w *Workbench) pruneHiddenSelection(root string) {
	t := &w.tree
	style := w.pathStyle()
	visible := make(map[string]bool, t.state.Rows())
	for i := range t.state.Rows() {
		visible[t.state.Item(i)] = true
	}
	loadingAncestor := func(path string) bool {
		if w.ws != nil && w.ws.IsRoot(path) {
			return false
		}
		loading := false
		for d := style.Dir(path); ; d = style.Dir(d) {
			if w.ws != nil && w.ws.IsRoot(d) {
				if w.ws.IsMultiRoot() && !t.state.Open.Has(d) {
					return false
				}
				return loading || t.loading[d]
			}
			if !t.state.Open.Has(d) {
				return false
			}
			if t.loading[d] {
				loading = true
			}
			if d == style.Dir(d) {
				return false
			}
		}
	}
	var drop []string
	for k := range t.selection.All() {
		if !visible[k] && !loadingAncestor(k) {
			drop = append(drop, k)
		}
	}
	for _, k := range drop {
		t.selection.Remove(k)
	}
	if t.anchorOverride != "" && !visible[t.anchorOverride] && !loadingAncestor(t.anchorOverride) {
		t.anchorOverride = ""
		t.shiftExtendPending, t.shiftExtend = false, false
	}
}

// watchDirs gives the watch the folders open, for when it degrades, in
// the order the tree opened them.
func (w *Workbench) watchDirs(dirs []string) {
	ws := w.ws
	seq := w.watchSeq.Add(1)
	go func() {
		w.watchMu.Lock()
		defer w.watchMu.Unlock()
		if w.watchSeq.Load() == seq {
			ws.WatchDirs(dirs)
		}
	}()
}

// revealPath shows path in the tree: the folders down to it open, and its
// row is chosen.
func (w *Workbench) revealPath(path string) {
	if w.ws == nil {
		return
	}
	style := w.pathStyle()
	ownerRoot := w.ws.RootFor(path)
	if ownerRoot == "" {
		return
	}
	if !w.ws.IsMultiRoot() && style.Equal(path, ownerRoot) {
		return
	}
	w.showView(viewFiles)
	if w.ws.IsMultiRoot() {
		w.tree.state.Open.Add(ownerRoot)
	}
	for d := style.Dir(path); !style.Equal(d, ownerRoot) && insideWithStyle(style, d, ownerRoot); d = style.Dir(d) {
		w.tree.state.Open.Add(d)
	}
	w.tree.revealRow(path, nil)
}

// activeTreeFile is the file of the active tab if the files view can show
// it, else empty.
func (w *Workbench) activeTreeFile() string {
	t := w.activeTab()
	if t == nil || w.ws == nil {
		return ""
	}
	if file := t.file(); file != "" && w.ws.Contains(file) {
		return file
	}
	return ""
}

// revealActiveFile shows the file of the active tab in the files view.
func (w *Workbench) revealActiveFile() {
	if file := w.activeTreeFile(); file != "" {
		w.revealPath(file)
	}
}

// startCreate shows the input of a new file or folder below the row
// chosen: in the folder chosen, else beside the file.
func (w *Workbench) startCreate(folder bool) {
	if w.ws == nil {
		return
	}
	path := w.selectedPath()
	if path == "" {
		if t := w.activeTab(); t != nil && t.path != "" {
			if r := w.ws.RootFor(t.path); r != "" {
				path = r
			}
		}
	}
	if path == "" {
		path = w.ws.Root()
	}
	w.startCreateAt(path, folder)
}

func (w *Workbench) startCreateAt(path string, folder bool) {
	if w.ws == nil {
		return
	}
	style := w.pathStyle()
	ed := &treeEdit{kind: editNewFile, dir: path}
	if folder {
		ed.kind = editNewFolder
	}
	if !w.isDir(path) {
		ed.dir, ed.after = style.Dir(path), path
	} else if w.ws.IsMultiRoot() || !w.ws.IsRoot(path) {
		w.tree.state.Open.Add(path)
	}
	w.showView(viewFiles)
	w.tree.rootClosed = false
	w.tree.edit = ed
	w.tree.gen++
}

// startRename shows the input of path's new name in its row.
func (w *Workbench) startRename(path string) {
	style := w.pathStyle()
	if w.ws == nil || path == "" || w.ws.IsRoot(path) {
		return
	}
	w.tree.edit = &treeEdit{kind: editRename, target: path, text: style.Base(path)}
	w.tree.gen++
}

func (t *fileTree) changingPath(path string) bool {
	if path == "" {
		return false
	}
	for dir := range t.changing {
		if inside(path, dir) {
			return true
		}
	}
	return false
}

// beginFileChange reserves paths until the operation and its UI update finish.
func (w *Workbench) beginFileChange(paths []string) func() {
	style := w.pathStyle()
	for _, path := range paths {
		busy := false
		for dir := range w.tree.changing {
			if insideWithStyle(style, path, dir) || insideWithStyle(style, dir, path) {
				busy = true
				break
			}
		}
		for _, tab := range w.tabs {
			busy = busy || tab.saving && insideWithStyle(style, tab.path, path)
		}
		if busy {
			w.toast(locales.FileOperationBusy())
			return nil
		}
	}
	if w.tree.changing == nil {
		w.tree.changing = make(map[string]bool)
	}
	for _, path := range paths {
		w.tree.changing[path] = true
	}
	return func() {
		for _, path := range paths {
			delete(w.tree.changing, path)
		}
		w.continueClose()
	}
}

// commitEdit creates or renames the entry of the name typed, in the
// background.
func (w *Workbench) commitEdit() {
	ed := w.tree.edit
	if ed == nil {
		return
	}
	w.tree.edit = nil
	w.tree.gen++
	style := w.pathStyle()
	name := strings.TrimSpace(ed.text)
	if w.ws == nil || name == "" || ed.kind == editRename && name == style.Base(ed.target) {
		return
	}
	ws, gen := w.ws, w.wsGen
	switch ed.kind {
	case editRename:
		from := ed.target
		to := style.Join(style.Dir(from), style.FromSlash(name))
		finish := w.beginFileChange([]string{from, to})
		if finish == nil {
			return
		}
		go func() {
			err := ws.Rename(from, to)
			w.update(func() {
				defer finish()
				if gen != w.wsGen {
					return
				}
				if err != nil {
					w.toast(locales.RenameFailed(opError(err)))
					return
				}
				w.moved(from, to)
				w.listDir(style.Dir(from))
				if !style.Equal(style.Dir(to), style.Dir(from)) {
					w.listDir(style.Dir(to))
				}
				w.tree.revealRow(to, nil)
			})
		}()
	default:
		folder := ed.kind == editNewFolder
		target := style.Join(ed.dir, style.FromSlash(name))
		go func() {
			var err error
			if folder {
				err = ws.CreateDir(target)
			} else {
				err = ws.CreateFile(target)
			}
			w.update(func() {
				if gen != w.wsGen {
					return
				}
				if err != nil {
					w.toast(locales.CreateFailed(opError(err)))
					return
				}
				// a/b/c.go made a and b too: open them.
				w.listDir(ed.dir)
				for d := style.Dir(target); !style.Equal(d, ed.dir) && insideWithStyle(style, d, ed.dir); d = style.Dir(d) {
					w.tree.state.Open.Add(d)
				}
				w.revealPath(target)
				if !folder {
					ensureMarkdownSourceVisible(w.openFile(target, false))
				}
			})
		}()
	}
}

// copyTreePathText writes the absolute or workspace-relative paths of targets
// to the system clipboard, one per line when multiple entries are selected.
func (w *Workbench) copyTreePathText(targets []string, relative bool) {
	if len(targets) == 0 {
		return
	}
	lines := make([]string, len(targets))
	for i, p := range targets {
		if relative {
			lines[i] = w.relPath(p)
		} else {
			lines[i] = p
		}
	}
	w.services.WriteClipboard(strings.Join(lines, "\n"))
}

// pruneNestedPaths deduplicates paths while preserving order and removes any
// path strictly inside another selected directory so recursive copy or delete
// does not operate on descendants twice.
func pruneNestedPaths(style fsutil.PathStyle, paths []string) []string {
	clean := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		cp := style.Clean(p)
		if slices.ContainsFunc(clean, func(other string) bool { return style.Equal(other, cp) }) {
			continue
		}
		clean = append(clean, cp)
	}
	out := make([]string, 0, len(clean))
	for _, p := range clean {
		nested := false
		for _, other := range clean {
			if !style.Equal(p, other) && insideWithStyle(style, p, other) {
				nested = true
				break
			}
		}
		if !nested {
			out = append(out, p)
		}
	}
	return out
}

func (w *Workbench) workspaceOpContext() context.Context {
	if w.wsCtx != nil {
		return w.wsCtx
	}
	if w.ctx != nil {
		return w.ctx
	}
	return context.Background()
}

func (w *Workbench) canCopyTree() bool {
	if w.ws == nil {
		return false
	}
	for _, p := range w.treeSelectedPaths() {
		if !w.ws.IsRoot(p) {
			return true
		}
	}
	return false
}

// canPasteTree reports whether the tree has something to paste: files on
// the system clipboard, as a file manager or the tree copies them, or
// entries copied within the open remote workspace.
func (w *Workbench) canPasteTree() bool {
	if w.ws == nil {
		return false
	}
	if w.ws.IsRemote() && w.hasRemoteTreeClipboard() {
		return true
	}
	_, ok := transfer.PreferredFormat(w.services.ClipboardFormats(), transfer.FileList, transfer.URIList)
	return ok
}

func (w *Workbench) hasRemoteTreeClipboard() bool {
	return len(w.tree.clipboard.paths) > 0 && w.tree.clipboard.wsID == w.ws.ID()
}

// clipboardFiles returns the local paths of the files on the system
// clipboard; other URLs are left out.
func (w *Workbench) clipboardFiles() []string {
	data := w.services.ReadClipboardData(transfer.FileList, transfer.URIList)
	files, err := data.Files()
	if err != nil {
		return nil
	}
	return files
}

// treeClipboardData offers local entries to other apps as files, with their
// paths, one per line, as text. Nautilus pastes only its own format.
func treeClipboardData(paths []string) (transfer.Data, error) {
	files, err := transfer.FileData(paths...)
	if err != nil {
		return transfer.Data{}, err
	}
	uris := make([]string, len(paths))
	for i, item := range files.Items() {
		uri, err := item.Read(transfer.URIList)
		if err != nil {
			return transfer.Data{}, err
		}
		uris[i] = string(uri)
	}
	items := make([]transfer.Item, len(paths))
	for i, uri := range uris {
		reps := []transfer.Representation{
			transfer.Bytes(transfer.FileList, []byte(uri)),
			transfer.Bytes(transfer.URIList, []byte(uri)),
			transfer.Bytes(transfer.Text, []byte(paths[i])),
		}
		if i == 0 && runtime.GOOS == "linux" {
			reps = append(reps, transfer.Bytes(gnomeCopiedFiles, []byte("copy\n"+strings.Join(uris, "\n"))))
		}
		items[i] = transfer.NewItem(reps...)
	}
	return transfer.New(items...), nil
}

// gnomeCopiedFiles is the format GNOME Files and other GTK file managers copy
// and paste files in.
const gnomeCopiedFiles transfer.Format = "x-special/gnome-copied-files"

// resolvePasteDir resolves the destination directory for pasting onto target:
// a directory (including the workspace root) receives the pasted entries
// directly, while a regular file resolves to its parent directory.
func (w *Workbench) resolvePasteDir(target string) string {
	if w.ws == nil {
		return ""
	}
	root := w.ws.Root()
	if target == "" {
		return root
	}
	if w.tree.info[target].Outside {
		return ""
	}
	if w.isDir(target) {
		return target
	}
	return w.pathStyle().Dir(target)
}

func (w *Workbench) copySelectedTree() {
	paths := w.treeSelectedPaths()
	if len(paths) == 0 {
		if p := w.selectedPath(); p != "" {
			paths = []string{p}
		}
	}
	w.copyTreePaths(paths)
}

func (w *Workbench) copyTreePaths(paths []string) bool {
	if w.ws == nil || len(paths) == 0 {
		return false
	}
	style := w.pathStyle()
	valid := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" || p == newItemKey || w.ws.IsRoot(p) || w.tree.info[p].Outside {
			continue
		}
		if !w.ws.Contains(p) {
			continue
		}
		valid = append(valid, p)
	}
	normalized := pruneNestedPaths(style, valid)
	if len(normalized) == 0 {
		return false
	}
	if w.ws.IsRemote() {
		w.tree.clipboard = treeClipboard{
			wsID:  w.ws.ID(),
			paths: normalized,
		}
		w.services.WriteClipboard(strings.Join(normalized, "\n"))
		return true
	}
	data, err := treeClipboardData(normalized)
	if err != nil {
		w.toast(locales.CopyFailed(opError(err)))
		return false
	}
	w.tree.clipboard = treeClipboard{}
	w.services.WriteClipboardData(data)
	return true
}

func (w *Workbench) pasteTree() {
	if !w.canPasteTree() {
		return
	}
	dir := w.resolvePasteDir(w.selectedPath())
	if dir == "" {
		return
	}
	w.pasteTreeInto(dir)
}

func (w *Workbench) pasteTreeInto(dir string) {
	if w.ws == nil || dir == "" || w.tree.info[dir].Outside {
		return
	}
	remote := w.ws.IsRemote()
	srcs := w.clipboardFiles()
	switch {
	case remote && len(srcs) > 0:
		w.uploadDroppedLocalPaths(srcs, dir)
		return
	case remote && w.hasRemoteTreeClipboard():
		srcs = slices.Clone(w.tree.clipboard.paths)
	case len(srcs) == 0:
		return
	}
	style := w.pathStyle()
	changing := make([]string, 0, len(srcs)*2)
	for _, src := range srcs {
		changing = append(changing, src)
		dst := style.Join(dir, style.Base(src))
		if !style.Equal(dst, src) {
			changing = append(changing, dst)
		}
	}
	plan := w.ws.PlanImport
	if remote {
		plan = w.ws.PlanCopy
	}
	w.copyInto(srcs, dir, changing, plan, func(copied []string, err error) {
		if err != nil {
			w.toast(locales.CopyFailed(opError(err)))
		}
		if len(copied) > 0 && w.ws != nil && (w.ws.IsMultiRoot() || !w.ws.IsRoot(dir)) {
			w.tree.state.Open.Add(dir)
		}
		w.listDir(dir)
		if len(copied) > 0 {
			last := len(copied) - 1
			w.tree.revealRow(copied[last], slices.Clone(copied[:last]))
		}
	})
}

func (w *Workbench) trashSelected() {
	paths := w.treeSelectedPaths()
	if len(paths) == 0 {
		if p := w.selectedPath(); p != "" {
			paths = []string{p}
		}
	}
	w.trashPaths(paths)
}

func (w *Workbench) trashPaths(paths []string) {
	if w.ws == nil || len(paths) == 0 {
		return
	}
	style := w.pathStyle()
	valid := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" || p == newItemKey || w.ws.IsRoot(p) || w.tree.info[p].Outside {
			continue
		}
		valid = append(valid, p)
	}
	targets := pruneNestedPaths(style, valid)
	if len(targets) == 0 {
		return
	}
	if len(targets) == 1 {
		w.trash(targets[0])
		return
	}
	if w.ws.IsRemote() {
		w.confirmRemotePermanentDelete(targets)
		return
	}
	names := make([]string, len(targets))
	for i, p := range targets {
		names[i] = style.Base(p)
	}
	gen := w.wsGen
	w.ask = &askRequest{
		title:   locales.ConfirmTrashTitle(strings.Join(names, ", ")),
		body:    locales.ConfirmTrashBody(),
		confirm: locales.ActionDelete(),
		danger:  true,
		open:    true,
		do: func() {
			if gen == w.wsGen {
				w.movePathsToTrash(targets)
			}
		},
	}
}

// trash asks before moving path to the system trash (or permanently deleting
// on remote SSH workspaces).
func (w *Workbench) trash(path string) {
	style := w.pathStyle()
	if w.ws == nil || path == "" || w.ws.IsRoot(path) {
		return
	}
	if w.ws.IsRemote() {
		w.confirmRemotePermanentDelete([]string{path})
		return
	}
	gen := w.wsGen
	w.ask = &askRequest{
		title: locales.ConfirmTrashTitle(style.Base(path)), body: locales.ConfirmTrashBody(),
		confirm: locales.ActionDelete(), danger: true, open: true,
		do: func() {
			if gen == w.wsGen {
				w.moveToTrash(path)
			}
		},
	}
}

func (w *Workbench) moveToTrash(path string) {
	w.movePathsToTrash([]string{path})
}

func (w *Workbench) movePathsToTrash(paths []string) {
	finish := w.beginFileChange(paths)
	if finish == nil {
		return
	}
	ws, gen := w.ws, w.wsGen
	style := w.pathStyle()
	go func() {
		err := ws.Trash(paths)
		w.update(func() {
			defer finish()
			if gen != w.wsGen {
				return
			}
			if err != nil {
				w.toast(locales.TrashFailed(opError(err)))
				return
			}
			if !ws.IsRemote() {
				w.toast(locales.MovedToTrash())
			}
			for _, path := range paths {
				w.clearProblemsUnder(path)
				w.tree.forgetWithStyle(style, path)
				w.listDir(style.Dir(path))
				for _, t := range w.tabs {
					if insideWithStyle(style, t.path, path) {
						w.markDiskDeleted(t, true)
						w.check(t)
					}
				}
			}
		})
	}()
}

// dropOn moves the entries dragged into dir, or copies them with Option
// (Alt) held, in the background.
func (w *Workbench) dropOn(paths treeDrag, dir string, copying bool) {
	if w.ws == nil {
		return
	}
	style := w.pathStyle()
	var srcs []string
	for _, p := range paths {
		if copying || !style.Equal(style.Dir(p), dir) && !style.Equal(p, dir) {
			srcs = append(srcs, p)
		}
	}
	if len(srcs) == 0 {
		return
	}
	var targets []string
	for _, src := range srcs {
		targets = append(targets, style.Join(dir, style.Base(src)))
	}
	openDir := func() {
		if w.ws != nil && (w.ws.IsMultiRoot() || !w.ws.IsRoot(dir)) {
			w.tree.state.Open.Add(dir)
		}
		w.listDir(dir)
	}
	if copying {
		w.copyInto(srcs, dir, targets, w.ws.PlanCopy, func(_ []string, err error) {
			if err != nil {
				w.toast(locales.CopyFailed(opError(err)))
			}
			openDir()
		})
		return
	}
	finish := w.beginFileChange(append(targets, srcs...))
	if finish == nil {
		return
	}
	ws, gen := w.ws, w.wsGen
	go func() {
		_, err := ws.Move(srcs, dir)
		w.update(func() {
			defer finish()
			if gen != w.wsGen || w.shutDown {
				return
			}
			if err != nil {
				w.toast(locales.MoveFailed(opError(err)))
			} else {
				for _, src := range srcs {
					w.moved(src, style.Join(dir, style.Base(src)))
				}
			}
			for _, src := range srcs {
				w.tree.forgetWithStyle(style, src)
				w.listDir(style.Dir(src))
			}
			openDir()
		})
	}()
}

// moved follows an entry moved from old to new: the tabs and the places of
// the history in it, and the folders open in it.
func (w *Workbench) moved(old, new string) {
	w.clearProblemsUnder(old)
	style := w.pathStyle()
	type movedTab struct {
		tab        *docTab
		nextPath   string
		wasDeleted bool
	}
	var movedTabs []movedTab
	var textGroups [][]*docTab
	groupByBuf := make(map[*editor.Buffer]int)
	for _, t := range w.tabs {
		p, ok := movedPathWithStyle(style, t.path, old, new)
		if !ok {
			continue
		}
		movedTabs = append(movedTabs, movedTab{
			tab:        t,
			nextPath:   p,
			wasDeleted: t.deleted,
		})
		if t.kind == kindText && t.st != nil && t.st.Buffer != nil {
			if idx, exists := groupByBuf[t.st.Buffer]; exists {
				textGroups[idx] = append(textGroups[idx], t)
			} else {
				groupByBuf[t.st.Buffer] = len(textGroups)
				textGroups = append(textGroups, []*docTab{t})
			}
		}
	}

	// 1. Before mutating paths, detach old-path LSP documents, diagnostics,
	// word index entries, completion popups, and cached outlines.
	for _, group := range textGroups {
		primary := group[0]
		for _, tab := range group {
			w.clearTabCompletionState(tab)
			if tab.st != nil {
				tab.st.ShowCompletions(-1, nil)
			}
			w.invalidateTabStructure(tab)
		}
		w.lspCloseTab(primary)
		for _, peer := range group[1:] {
			w.cancelTabRequests(peer)
			peer.lspOpen = false
			peer.lspLang = ""
			peer.lspText = ""
			peer.diagVer = 0
			peer.wordsReady = false
		}
	}

	// 2. Apply the new path to all matching tabs.
	activeMoved := false
	for _, mt := range movedTabs {
		t := mt.tab
		if t.scope != nil && t.stamp.WorkspaceTarget != "" {
			ts := t.scope.Style()
			base := t.scope.RootFor(t.path)
			if base == "" {
				base = t.scope.Root()
			}
			if target, ok := movedPathWithStyle(ts, ts.Join(base, t.stamp.WorkspaceTarget), old, new); ok {
				if nextBase := t.scope.RootFor(target); nextBase != "" {
					base = nextBase
				}
				t.stamp.WorkspaceTarget, _ = ts.Rel(base, target)
			}
		}
		t.path = mt.nextPath
		t.pathGen++
		if mt.wasDeleted {
			w.markDiskDeleted(t, false)
		}
		if t.id == w.active || t.id == w.activeTabIDIn(0) || t.id == w.activeTabIDIn(1) {
			activeMoved = true
		}
		if t.kind == kindLoading || t.isPlaybackMedia() {
			w.load(t, false)
			continue
		}
		if t.kind == kindText && t.st != nil && t.st.Buffer != nil {
			t.st.Label = t.name()
			t.st.SetDiagnostics(t.st.Buffer.Version(), nil)
			t.syncGitEditorInlays()
			t.st.LineBackgrounds = nil
			t.mdDir = ""
		}
	}

	// 3. Refresh syntax highlighting, Markdown mode, LSP registration, word
	// index, and Git gutter base for the renamed text buffers.
	for _, group := range textGroups {
		primary := group[0]
		if !primary.langOverride && primary.info != infoLongLine && primary.info != infoLarge && primary.info != infoNoHighlight {
			primary.st.Buffer.SetLanguage(languageFor(primary.path))
		}
		for _, tab := range group {
			if !isPreviewTab(tab) {
				tab.mdMode = mdModeEdit
			}
		}
		if lspEligible(primary) {
			w.lspOpenTab(primary)
			for _, peer := range group[1:] {
				peer.lspOpen = primary.lspOpen
				peer.lspLang = primary.lspLang
				peer.lspVer = primary.lspVer
				peer.lspText = primary.lspText
				peer.wordsReady = primary.wordsReady
				peer.wordsVer = primary.wordsVer
			}
		}
		for _, tab := range group {
			w.loadBase(tab)
		}
	}

	// Re-check any tab that was optimistically marked deleted by an early
	// remote watch event before the rename RPC completed.
	for _, mt := range movedTabs {
		if mt.wasDeleted && mt.tab.kind != kindLoading && !mt.tab.isPlaybackMedia() {
			w.check(mt.tab)
		}
	}
	if activeMoved {
		w.noteActiveEditorChanged()
	}

	w.nav.MovedWithStyle(style, old, new)
	var reopen []string
	for dir := range w.tree.state.Open.All() {
		if p, ok := movedPathWithStyle(style, dir, old, new); ok {
			reopen = append(reopen, dir, p)
		}
	}
	for i := 0; i < len(reopen); i += 2 {
		w.tree.state.Open.Remove(reopen[i])
		w.tree.state.Open.Add(reopen[i+1])
	}
	w.tree.forgetWithStyle(style, old)
}

// collapseAll closes every folder of the tree.
func (w *Workbench) collapseAll() {
	w.tree.state.Open.Clear()
	w.tree.gen++
}
