package app

import (
	"math"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// treeStickySource reads flattened visible outline rows without allocating a
// full copy per frame. Parameterizing on row count, item path, and nesting
// depth keeps sticky scroll independent of single-root vs multi-root layout.
type treeStickySource struct {
	Count func() int
	Item  func(i int) string
	Depth func(i int) int
}

// treeStickyEntry identifies one ancestor directory pinned at the top of the
// file tree viewport.
type treeStickyEntry struct {
	RowIndex int
	Path     string
	Depth    int
}

// treeStickyState describes the active sticky ancestor stack for the current
// scroll offset. LastNodeOffset lies in (-rowHeight, 0] to smoothly push the
// innermost sticky folder upward as its last child leaves the viewport.
type treeStickyState struct {
	Entries        []treeStickyEntry
	LastNodeOffset float32
	TotalHeight    float32
}

// maxStickyRows returns the effective maximum number of sticky ancestor rows
// for the given viewport height, row height, line cap, and viewport-height
// ratio cap.
func maxStickyRows(viewportHeight, rowHeight float32, maxLines int, maxHeightRatio float32) int {
	if viewportHeight <= 0 || rowHeight <= 0 || maxLines <= 0 || maxHeightRatio <= 0 {
		return 0
	}
	byViewport := int(math.Floor(float64(viewportHeight) * float64(maxHeightRatio) / float64(rowHeight)))
	if byViewport <= 0 {
		return 0
	}
	return min(maxLines, byViewport)
}

// computeTreeSticky computes the sticky ancestor directory stack for a
// uniformly-sized flattened tree scrolled by scrollY DIPs.
//
// Each sticky slot k covers content coordinates [scrollY+k*rowH, scrollY+(k+1)*rowH).
// An open folder with visible children sticks once its top scrolls strictly
// above its slot boundary, stays pinned while its descendants extend past its
// slot bottom, and smoothly pushes upward once its final descendant reaches the
// bottom of its slot.
func computeTreeSticky(src treeStickySource, scrollY, rowHeight, viewportHeight float32, maxLines int, maxHeightRatio float32) treeStickyState {
	if src.Count == nil || src.Item == nil || src.Depth == nil {
		return treeStickyState{}
	}
	n := src.Count()
	if n <= 0 || rowHeight <= 0 || scrollY <= 0 {
		return treeStickyState{}
	}
	maxSticky := maxStickyRows(viewportHeight, rowHeight, maxLines, maxHeightRatio)
	if maxSticky <= 0 {
		return treeStickyState{}
	}

	rowH := float64(rowHeight)
	scroll := float64(scrollY)
	totalH := float64(n) * rowH
	if scroll >= totalH {
		return treeStickyState{}
	}

	var entries []treeStickyEntry
	var lastOffset float32

	for len(entries) < maxSticky {
		slot := len(entries)
		y := scroll + float64(slot)*rowH
		if y >= totalH {
			break
		}
		idx := int(math.Floor(y / rowH))
		if idx < 0 || idx >= n {
			break
		}

		parentRow, parentDepth := -1, -1
		if slot > 0 {
			parent := entries[slot-1]
			parentRow, parentDepth = parent.RowIndex, parent.Depth
		}
		candidate, ok := stickyCandidateAtSlot(src, n, idx, parentRow, parentDepth, y, rowH)
		if !ok {
			break
		}

		nextY := scroll + float64(slot+1)*rowH
		endY, foundEnd := stickyScopeEndWithin(src, n, idx, candidate.Depth, nextY, rowH)
		if foundEnd && endY <= y {
			break
		}

		entries = append(entries, candidate)
		if foundEnd && endY <= nextY {
			if endY < nextY {
				lastOffset = float32(endY - nextY)
			}
			break
		}
	}

	if len(entries) == 0 {
		return treeStickyState{}
	}
	totalStickyH := float32(len(entries))*rowHeight + lastOffset
	if totalStickyH <= 0 {
		return treeStickyState{}
	}
	return treeStickyState{
		Entries:        entries,
		LastNodeOffset: lastOffset,
		TotalHeight:    totalStickyH,
	}
}

// stickyCandidateAtSlot finds the next direct child below parentRow (at
// parentDepth) along the ancestor chain of row idx. Row idx itself qualifies
// only when it is scrolled strictly past y and has visible descendants.
func stickyCandidateAtSlot(src treeStickySource, n, idx, parentRow, parentDepth int, y, rowH float64) (treeStickyEntry, bool) {
	curDepth := src.Depth(idx)
	if curDepth <= parentDepth {
		return treeStickyEntry{}, false
	}
	bestRow, bestDepth := -1, curDepth
	if float64(idx)*rowH < y && idx+1 < n && src.Depth(idx+1) > curDepth {
		bestRow, bestDepth = idx, curDepth
	}
	for j := idx - 1; j > parentRow; j-- {
		dj := src.Depth(j)
		if dj <= parentDepth {
			return treeStickyEntry{}, false
		}
		if dj < curDepth {
			curDepth = dj
			bestRow, bestDepth = j, dj
		}
	}
	if bestRow < 0 {
		return treeStickyEntry{}, false
	}
	return treeStickyEntry{
		RowIndex: bestRow,
		Path:     src.Item(bestRow),
		Depth:    bestDepth,
	}, true
}

// stickyScopeEndWithin reports the content Y where the scope of an ancestor at
// depth candDepth (covering row idx) ends, scanning only far enough to know
// whether that end falls at or before nextY.
func stickyScopeEndWithin(src treeStickySource, n, idx, candDepth int, nextY, rowH float64) (endY float64, found bool) {
	limitRow := int(math.Ceil(nextY / rowH))
	j := idx + 1
	for ; j < n && j <= limitRow; j++ {
		if src.Depth(j) <= candDepth {
			return float64(j) * rowH, true
		}
	}
	if j == n {
		return float64(n) * rowH, true
	}
	return 0, false
}

// stickyScrollTopRow returns the outline row index to align at the top of the
// viewport so rowIndex appears cleanly below its slot sticky parent rows.
func stickyScrollTopRow(rowIndex, slot int) int {
	return max(0, rowIndex-slot)
}

func (t *fileTree) stickySource() treeStickySource {
	return treeStickySource{
		Count: t.state.Rows,
		Item:  t.state.Item,
		Depth: t.state.Depth,
	}
}

func (w *Workbench) effectiveTreeScrollY(viewportH float32) float32 {
	t := &w.tree
	n := t.state.Rows()
	if n == 0 || t.scroll.Y <= 0 {
		return 0
	}
	scrollY := t.scroll.Y
	if viewportH > 0 {
		maxY := max(0, float32(n)*theme.TreeRowHeight+theme.Space6-viewportH)
		if scrollY > maxY {
			scrollY = maxY
		}
	}
	return scrollY
}

func (w *Workbench) currentTreeSticky(viewportH float32) treeStickyState {
	t := &w.tree
	if t.state.Rows() == 0 || viewportH <= 0 {
		return treeStickyState{}
	}
	return computeTreeSticky(
		t.stickySource(),
		w.effectiveTreeScrollY(viewportH),
		theme.TreeRowHeight,
		viewportH,
		theme.TreeStickyMaxLines,
		theme.TreeStickyMaxHeightRatio,
	)
}

// scrollTreeToTopRow aligns topRow at the top of the file tree viewport and
// updates the tracked scroll offset so the sticky overlay reconciles immediately.
func (w *Workbench) scrollTreeToTopRow(topRow int, viewportH float32, clampToCurrentRows bool) {
	t := &w.tree
	if topRow < 0 {
		topRow = 0
	}
	n := t.state.Rows()
	if n == 0 {
		t.state.List.ScrollTo(0, ui.Start)
		t.scroll.Y = 0
		w.services.Invalidate()
		return
	}
	if topRow >= n {
		topRow = n - 1
	}
	t.state.List.ScrollTo(topRow, ui.Start)
	wantY := float32(topRow) * theme.TreeRowHeight
	if clampToCurrentRows && viewportH > 0 {
		maxY := max(0, float32(n)*theme.TreeRowHeight+theme.Space6-viewportH)
		wantY = min(wantY, maxY)
	}
	t.scroll.Y = wantY
	w.services.Invalidate()
}

// scrollTreeRowIntoView reveals row idx while keeping it below any sticky
// ancestor rows covering the top of the viewport.
func (w *Workbench) scrollTreeRowIntoView(idx int, viewportH float32) {
	t := &w.tree
	if idx < 0 || idx >= t.state.Rows() {
		return
	}
	if viewportH <= 0 {
		t.state.List.ScrollIntoView(idx)
		w.services.Invalidate()
		return
	}
	scrollY := w.effectiveTreeScrollY(viewportH)
	sticky := w.currentTreeSticky(viewportH)
	rowTop := float32(idx) * theme.TreeRowHeight
	rowBottom := rowTop + theme.TreeRowHeight
	if rowTop < scrollY+sticky.TotalHeight {
		maxSticky := maxStickyRows(viewportH, theme.TreeRowHeight, theme.TreeStickyMaxLines, theme.TreeStickyMaxHeightRatio)
		ancestors := min(t.state.Depth(idx), maxSticky)
		w.scrollTreeToTopRow(stickyScrollTopRow(idx, ancestors), viewportH, true)
		return
	}
	if rowBottom > scrollY+viewportH {
		t.state.List.ScrollIntoView(idx)
		w.services.Invalidate()
	}
}

// ensureSelectedClearsSticky scrolls the tree upward when keyboard navigation
// moves selection to a row obscured by the sticky ancestor overlay. Tracking
// the selected path (rather than row index) avoids scrolling when background
// tree updates merely shift the active item's index.
func (w *Workbench) ensureSelectedClearsSticky(viewportH float32) {
	t := &w.tree
	sel := t.selected
	if sel < 0 || sel >= t.state.Rows() {
		t.lastSelectedPath = ""
		return
	}
	selPath := t.state.Item(sel)
	if selPath == t.lastSelectedPath {
		return
	}
	t.lastSelectedPath = selPath
	if viewportH <= 0 {
		return
	}
	scrollY := w.effectiveTreeScrollY(viewportH)
	if scrollY <= 0 {
		return
	}
	sticky := w.currentTreeSticky(viewportH)
	rowTop := float32(sel) * theme.TreeRowHeight
	if rowTop < scrollY+sticky.TotalHeight {
		maxSticky := maxStickyRows(viewportH, theme.TreeRowHeight, theme.TreeStickyMaxLines, theme.TreeStickyMaxHeightRatio)
		ancestors := min(t.state.Depth(sel), maxSticky)
		w.scrollTreeToTopRow(stickyScrollTopRow(sel, ancestors), viewportH, true)
	}
}

// collapseTreeDir collapses dir in the outline, optionally collapsing all open
// descendant directories when recursive is true.
func (w *Workbench) collapseTreeDir(dir string, recursive bool) {
	if !w.tree.state.Open.Has(dir) {
		return
	}
	w.tree.state.Open.Remove(dir)
	if !recursive {
		return
	}
	for _, kid := range w.treeChildren(dir) {
		if w.tree.state.Open.Has(kid) {
			w.collapseTreeDir(kid, true)
		}
	}
}

// treeStickyOverlay renders the sticky ancestor directory hierarchy pinned at
// the top of outline whenever scrolled inside nested folders.
func (w *Workbench) treeStickyOverlay(c *ui.Context, p *theme.Palette, outline ui.Element) {
	t := &w.tree
	// Register a read dependency on the list's visible range so programmatic
	// scroll changes schedule a rebuild pass for the sticky overlay.
	_, _ = t.state.List.Visible()
	viewportH := outline.Bounds().H
	sticky := w.currentTreeSticky(viewportH)
	if len(sticky.Entries) == 0 {
		return
	}
	outline.Children(func() {
		outer := ui.Column(c.Key("tree-sticky-overlay")).
			Absolute().Top(0).Left(0).Right(0).
			Height(sticky.TotalHeight+theme.Hairline).
			BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).
			AlignItems(ui.Stretch).
			HandleInput(func(ui.InputEvent) bool { return false })
		w.coverRegion(c, outer, p)
		theme.ShadowTreeSticky.On(outer, p)
		outer.Children(func() {
			lastIdx := len(sticky.Entries) - 1
			for i, entry := range sticky.Entries {
				offsetY := float32(0)
				if i == lastIdx {
					offsetY = sticky.LastNodeOffset
				}
				slotH := max(0, theme.TreeRowHeight+offsetY)
				slot := ui.Box(c.Key("tree-sticky-slot-" + entry.Path)).
					Height(slotH).Shrink(0).Clip()
				slot.Children(func() {
					wrap := ui.Row(c).
						Absolute().Left(0).Right(0).Top(offsetY).
						Height(theme.TreeRowHeight).
						Padding(0, theme.ScrollbarGutter, 0, theme.Space6).
						AlignItems(ui.Center)
					wrap.Children(func() {
						w.treeStickyRow(c, p, entry, i, viewportH)
					})
				})
			}
		})
	})
}

// treeStickyRow renders a single pinned ancestor directory row, matching the
// geometry, indent guides, folder icon, git status dot, selection/hover look,
// drag-and-drop target, and context menu of a regular tree row.
func (w *Workbench) treeStickyRow(c *ui.Context, p *theme.Palette, entry treeStickyEntry, slot int, viewportH float32) {
	t := &w.tree
	path := entry.Path
	isRoot := w.ws != nil && w.ws.IsMultiRoot() && w.ws.IsRoot(path)
	name := t.info[path].Name
	if name == "" {
		name = w.pathStyle().Base(path)
	}
	if name == "" {
		name = path
	}
	iconName := name
	if isRoot {
		if f, ok := w.ws.FolderFor(path); ok && f.Name != "" {
			name = f.Name
			iconName = f.Name
		}
		if labels := w.ws.DisambiguatedFolderLabels(); labels[path] != "" {
			name = labels[path]
		}
	}

	selected := t.selection.Has(path)
	row := ui.Row(c.Key("tree-sticky-row-" + path)).
		Grow(1).MinWidth(0).Height(theme.TreeRowHeight).
		AlignItems(ui.Center).Radius(theme.RadiusS).
		Cursor(ui.CursorPointer).Label(name).Selected(selected).
		Background(ui.Transparent)

	if row.Hovered() || row.Pressed() {
		row.Background(p.Hover)
	}
	if selected {
		row.Background(p.Select)
	}
	if _, ok := ui.DragOver[treeDrag](row); ok {
		row.Background(p.Hover)
	}
	if d, ok := ui.Drop[treeDrag](row); ok {
		w.dropOn(d, path, c.Modifiers()&ui.Alt != 0)
	}
	if w.isRemote() {
		if row.FileDragOver() {
			row.Background(p.Select)
		}
		if paths := row.DroppedFiles(); len(paths) > 0 {
			w.uploadDroppedLocalPaths(paths, path)
		}
	}

	var arrow ui.Element
	row.Children(func() {
		indent := theme.TreeInset + float32(entry.Depth)*theme.TreeIndent
		ui.Row(c).Height(theme.TreeRowHeight).Shrink(0).Cursor(ui.CursorPointer).Children(func() {
			for i := range entry.Depth {
				ui.Box(c).Absolute().
					Left(theme.TreeInset + float32(i)*theme.TreeIndent + theme.TreeGuideX).
					Top(0).Bottom(0).Width(theme.Hairline).
					Background(p.Guide).PassThrough()
			}
			ui.Box(c).Width(indent).Shrink(0)
			arrow = ui.Box(c.Key("tree-sticky-arrow-"+path)).
				Size(theme.TreeChevron, theme.TreeRowHeight).Center().Shrink(0).
				Role(ui.RoleNone).Cursor(ui.CursorPointer)
			arrow.Children(func() {
				ui.Icon(c, icons.ChevronDown).FontSize(theme.TreeChevron).TextColor(p.Text3)
			})
		})

		kind := w.git.treeDirMark(path)
		rowKind := kind
		if rowKind == markNone {
			rowKind = w.git.treeFileMark(path).kind
		}
		style := resolveTreeRowStyle(p, true, rowKind, w.git.treeIsIgnored(path), selected, false)
		ui.Row(c).Grow(1).MinWidth(0).Height(theme.TreeRowHeight).
			Gap(theme.Space6).Padding(0, theme.Space8, 0, theme.Space6).
			AlignItems(ui.Center).FontSize(theme.FontBody).TextColor(p.Text).Children(func() {
			var icon *ui.SVG
			if isRoot {
				icon = w.fileIcons(p).Root(iconName, true)
			} else {
				icon = w.fileIcons(p).Lookup(iconName, true, true)
			}
			img := fileIconImage(c, icon, style.textColor)
			if style.dimIcon {
				img.Opacity(theme.TreeIgnoredIconAlpha)
			}
			label := ui.Text(c, name).SingleLine().MinWidth(0).Shrink(1).TextColor(style.textColor)
			if isRoot || style.bold {
				label.FontWeight(theme.WeightSemibold)
			}
			if kind != markNone {
				ui.Spacer(c)
				ui.Box(c).Size(theme.TreeDotSize, theme.TreeDotSize).Shrink(0).
					Radius(theme.RadiusFull).
					Background(markColor(p, kind).Alpha(theme.TreeDotAlpha)).
					Label(locales.TreeHasChanges())
			}
		})
	})

	entryPath := path
	entryRow := entry.RowIndex
	entrySlot := slot
	arrowAlt := arrow.ClickModifiers()&ui.Alt != 0
	arrow.OnClick(func() {
		w.collapseTreeDir(entryPath, arrowAlt)
		t.selectOnly(entryPath)
		t.lastSelectedPath = entryPath
		t.focusOutline = true
		w.scrollTreeToTopRow(stickyScrollTopRow(entryRow, entrySlot), viewportH, false)
	})
	row.OnClick(func() {
		t.selectOnly(entryPath)
		t.lastSelectedPath = entryPath
		t.focusOutline = true
		w.scrollTreeToTopRow(stickyScrollTopRow(entryRow, entrySlot), viewportH, true)
	})
	w.contextMenu(row, func() []menuEntry {
		w.prepareTreeContextSelection(entryPath)
		t.lastSelectedPath = entryPath
		return w.liveTreeRowMenu(entryPath)
	})
}
