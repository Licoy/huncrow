package app

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	splitRatioDefault float32 = 0.5
	splitRatioMin     float32 = 0.2
	splitRatioMax     float32 = 0.8
)

// tabGroupUI holds per-group tab bar UI state for one editor group.
type tabGroupUI struct {
	tabScroll         ui.ScrollState
	tabRevealID       int
	tabLastActive     int
	tabOverflowSearch string
}

// Split-editor localized label accessors.
func splitLabelSplitRight() string     { return locales.ActionSplitRight() }
func splitLabelMoveOtherGroup() string { return locales.ActionMoveToOtherGroup() }
func splitLabelCloseGroup() string     { return locales.ActionCloseGroup() }
func splitLabelResizeEditors() string  { return locales.ResizeSplitEditors() }

// clampSplitRatio normalizes a split ratio into [splitRatioMin, splitRatioMax],
// falling back to splitRatioDefault for non-positive or >= 1 values.
func clampSplitRatio(r float32) float32 {
	if r <= 0 || r >= 1 {
		return splitRatioDefault
	}
	return max(splitRatioMin, min(r, splitRatioMax))
}

// editorSplitSpec describes the pixel metrics for the two-group horizontal split.
type editorSplitSpec struct {
	leftW  float32
	minW   float32
	maxW   float32
	resetW float32
}

// computeEditorSplitLayout converts total center width and splitRatio into pixel
// widths for Splitter clamping and reset.
func computeEditorSplitLayout(availW, ratio float32) editorSplitSpec {
	ratio = clampSplitRatio(ratio)
	if availW <= 0 {
		return editorSplitSpec{}
	}
	minW := availW * splitRatioMin
	maxW := availW * splitRatioMax
	resetW := availW * splitRatioDefault
	leftW := max(minW, min(availW*ratio, maxW))
	return editorSplitSpec{
		leftW:  leftW,
		minW:   minW,
		maxW:   maxW,
		resetW: resetW,
	}
}

// groupTabs returns all tabs belonging to editor group gi in slice order.
func (w *Workbench) groupTabs(gi int) []*docTab {
	var out []*docTab
	for _, t := range w.tabs {
		if t.group == gi {
			out = append(out, t)
		}
	}
	return out
}

// groupTabIDs returns the IDs of all tabs belonging to editor group gi.
func (w *Workbench) groupTabIDs(gi int) []int {
	var ids []int
	for _, t := range w.tabs {
		if t.group == gi {
			ids = append(ids, t.id)
		}
	}
	return ids
}

// tabForInGroup returns the tab showing path in editor group gi, or nil.
func (w *Workbench) tabForInGroup(path string, gi int) *docTab {
	if path == "" {
		return nil
	}
	for _, t := range w.tabs {
		if t.group == gi && t.path == path {
			return t
		}
	}
	return nil
}

// tabForPathInGroup returns the tab matching path (using w.pathStyle()) in
// editor group gi, or nil.
func (w *Workbench) tabForPathInGroup(path string, gi int) *docTab {
	if path == "" {
		return nil
	}
	style := w.pathStyle()
	for _, t := range w.tabs {
		if t.group == gi && t.path != "" && style.Equal(t.path, path) {
			return t
		}
	}
	return nil
}

// activeTabIDIn returns the active tab ID in editor group gi, or 0 for none.
func (w *Workbench) activeTabIDIn(gi int) int {
	if gi < 0 || gi > 1 {
		return 0
	}
	if id := w.groupActive[gi]; id != 0 {
		if t := w.tab(id); t != nil && t.group == gi {
			return id
		}
	}
	if gi == w.activeGroup && w.active != 0 {
		if t := w.tab(w.active); t != nil && t.group == gi {
			return t.id
		}
	}
	return 0
}

// activeTabIn returns the active tab in editor group gi, or nil.
func (w *Workbench) activeTabIn(gi int) *docTab {
	return w.tab(w.activeTabIDIn(gi))
}

// setActiveGroup switches focus to editor group gi and synchronizes w.active.
func (w *Workbench) setActiveGroup(gi int) {
	if gi < 0 || gi > 1 {
		return
	}
	if gi == 1 && !w.splitOpen {
		return
	}
	w.activeGroup = gi
	if id := w.activeTabIDIn(gi); id != 0 {
		w.groupActive[gi] = id
		w.active = id
		w.noteActiveEditorChanged()
		return
	}
	if gt := w.groupTabs(gi); len(gt) > 0 {
		w.groupActive[gi] = gt[0].id
		w.active = gt[0].id
		w.noteActiveEditorChanged()
		return
	}
	w.groupActive[gi] = 0
	w.active = 0
	w.noteActiveEditorChanged()
}

// syncGroupState reconciles groupActive/activeGroup if external code updated
// w.active directly (for example openSettingsPage, openDiff, or tests).
func (w *Workbench) syncGroupState() {
	if t := w.tab(w.active); t != nil {
		if t.group != 0 && t.group != 1 {
			t.group = 0
		}
		if t.group == 1 && !w.splitOpen {
			t.group = 0
		}
		if w.activeGroup != t.group || w.groupActive[t.group] != t.id {
			w.activeGroup = t.group
			w.groupActive[t.group] = t.id
		}
	}
}

// reconcileGroups enforces the split-editor invariants:
//   - Group 1 becoming empty collapses split mode back to Group 0.
//   - Group 0 becoming empty while Group 1 has tabs promotes Group 1 to Group 0
//     and collapses split mode.
//   - Each non-empty group has a valid groupActive[gi].
//   - w.active == w.groupActive[w.activeGroup].
func (w *Workbench) reconcileGroups() {
	for _, t := range w.tabs {
		if t.group != 0 && t.group != 1 {
			t.group = 0
		}
	}
	g0 := w.groupTabs(0)
	g1 := w.groupTabs(1)

	switch {
	case len(g1) == 0:
		w.splitOpen = false
		w.activeGroup = 0
		w.groupActive[1] = 0
		w.tabGroup[1] = tabGroupUI{}
	case len(g0) == 0:
		for _, t := range g1 {
			t.group = 0
		}
		w.groupActive[0] = w.groupActive[1]
		w.groupActive[1] = 0
		w.splitOpen = false
		w.activeGroup = 0
		w.tabGroup[0] = w.tabGroup[1]
		w.tabGroup[1] = tabGroupUI{}
		g0 = g1
		g1 = nil
	default:
		w.splitOpen = true
	}

	groups := [2][]*docTab{g0, g1}
	for gi := range 2 {
		gt := groups[gi]
		if len(gt) == 0 {
			w.groupActive[gi] = 0
			continue
		}
		if t := w.tab(w.groupActive[gi]); t == nil || t.group != gi {
			if gi == w.activeGroup {
				if at := w.tab(w.active); at != nil && at.group == gi {
					w.groupActive[gi] = at.id
					continue
				}
			}
			w.groupActive[gi] = gt[0].id
		}
	}

	if !w.splitOpen || w.activeGroup < 0 || w.activeGroup > 1 {
		w.activeGroup = 0
	}
	w.active = w.groupActive[w.activeGroup]
	w.noteActiveEditorChanged()
	w.syncAICommitSettingsVisibility()
}

// peerTabs returns all other tabs in w.tabs that represent the same file path
// (or share the same text buffer) as t.
func (w *Workbench) peerTabs(t *docTab) []*docTab {
	if t == nil {
		return nil
	}
	var peers []*docTab
	for _, o := range w.tabs {
		if o == t {
			continue
		}
		sameBuf := t.st != nil && t.st.Buffer != nil && o.st != nil && o.st.Buffer == t.st.Buffer
		samePath := t.path != "" && o.path == t.path && o.access == t.access
		if sameBuf || samePath {
			peers = append(peers, o)
		}
	}
	return peers
}

// textPeerTab returns an already-loaded text peer tab for t (same path, kindText,
// non-nil editor state), or nil if none exists.
func (w *Workbench) textPeerTab(t *docTab) *docTab {
	if t == nil || t.path == "" {
		return nil
	}
	for _, o := range w.tabs {
		if o != t && o.path == t.path && o.access == t.access && o.kind == kindText && o.st != nil && o.st.Buffer != nil {
			return o
		}
	}
	return nil
}

// hasSurvivingPeer reports whether another tab outside closingIDs represents
// the same file path as t and is an open text document.
func (w *Workbench) hasSurvivingPeer(t *docTab, closing map[int]bool) bool {
	if t == nil || t.path == "" {
		return false
	}
	for _, o := range w.tabs {
		if o == t || closing[o.id] {
			continue
		}
		if o.path == t.path && o.access == t.access && o.kind == kindText && o.st != nil {
			return true
		}
	}
	return false
}

func (dst *docTab) copyFileState(src *docTab) {
	dst.enc, dst.eol, dst.indent = src.enc, src.eol, src.indent
	dst.stamp, dst.size = src.stamp, src.size
	dst.savedEnc, dst.savedEOL = src.savedEnc, src.savedEOL
	dst.savedText, dst.lossy, dst.recovered = src.savedText, src.lossy, src.recovered
	dst.metaDirty, dst.metaVer = src.metaDirty, src.metaVer
	dst.deleted, dst.conflict, dst.force = src.deleted, src.conflict, src.force
	dst.info, dst.err, dst.saveErr = src.info, src.err, src.saveErr
}

func canSharePeer(t *docTab) bool {
	return t != nil && (t.kind == kindText && t.st != nil && t.st.Buffer != nil ||
		t.kind == kindImage && !t.animated)
}

// peerTabInGroup returns an existing peer of src in editor group gi (matching
// by scoped path when src has a path, or by shared buffer when src is untitled).
func (w *Workbench) peerTabInGroup(src *docTab, gi int) *docTab {
	if src == nil {
		return nil
	}
	if src.path != "" {
		return w.scopedTab(src.path, gi, src.access)
	}
	if src.st != nil && src.st.Buffer != nil {
		for _, t := range w.tabs {
			if t != src && t.group == gi && t.st != nil && t.st.Buffer == src.st.Buffer {
				return t
			}
		}
	}
	return nil
}

// populatePeerTab copies the document into a separate editor view with its own
// caret, selection and scroll position.
func (w *Workbench) populatePeerTab(dst, src *docTab) {
	releaseMedia(dst)
	dst.path, dst.untitled, dst.scope, dst.access = src.path, src.untitled, src.scope, src.access
	dst.copyFileState(src)
	dst.indentOverride = src.indentOverride
	dst.langOverride = src.langOverride
	dst.customLang = src.customLang
	dst.loadGen = src.loadGen

	switch src.kind {
	case kindText:
		if src.st != nil && src.st.Buffer != nil {
			dst.kind = kindText
			dst.baseRepo = src.baseRepo
			dst.baseRepoGen = src.baseRepoGen
			dst.baseHead = src.baseHead
			dst.st = &editor.State{
				Buffer:   src.st.Buffer,
				OnInput:  func(ev ui.InputEvent) bool { return w.editorInputFor(dst, ev) },
				Label:    src.name(),
				ReadOnly: src.st.ReadOnly,
			}
			dst.st.GoTo(src.st.CursorPos())
			dst.st.SetScrollY(src.st.ScrollY())
			if src.st.DiffBase != nil {
				w.setBase(dst, src.st.DiffBase)
			}
			w.attachEditorLSP(dst)
			dst.lspOpen = src.lspOpen
			dst.lspLang = src.lspLang
			dst.lspVer = src.lspVer
			dst.lspText = src.lspText
			dst.wordsReady = src.wordsReady
			dst.wordsVer = src.wordsVer
		} else {
			dst.kind = kindLoading
			w.load(dst, false)
		}
	case kindImage:
		if src.animated {
			w.load(dst, false)
			return
		}
		dst.kind = kindImage
		dst.animated = false
		dst.img = src.img
		dst.imgW = src.imgW
		dst.imgH = src.imgH
	case kindVideo, kindAudio:
		w.load(dst, false)
	case kindBinary, kindTooLarge, kindFailed:
		dst.kind = src.kind
		dst.err = src.err
	case kindSettings:
		dst.kind = kindSettings
	case kindSnippets:
		dst.kind = kindSnippets
		dst.snippetsPage = &w.snippets.page
		dst.snippetsView = &snippetsViewState{}
	case kindDiff:
		dst.kind = kindDiff
		if src.diff != nil {
			dst.diff = &diffDoc{
				mode:          src.diff.mode,
				modeChoice:    int(src.diff.mode),
				file:          src.diff.file,
				commitHash:    src.diff.commitHash,
				commitShort:   src.diff.commitShort,
				parentHash:    src.diff.parentHash,
				relPath:       src.diff.relPath,
				origPath:      src.diff.origPath,
				fileStatus:    src.diff.fileStatus,
				repo:          src.diff.repo,
				repoGen:       src.diff.repoGen,
				revisionLabel: src.diff.revisionLabel,
				findRename:    src.diff.findRename,
				goLine:        -1,
			}
			w.loadDiff(dst)
		}
	default:
		dst.kind = kindLoading
		w.load(dst, false)
	}
}

// syncPeerAfterSave updates the disk baseline without losing newer metadata.
func (w *Workbench) syncPeerAfterSave(t *docTab, path string, metaVer uint64, enc document.Encoding, eol document.EOL, stamp document.Stamp) {
	for _, peer := range w.peerTabs(t) {
		if peer.path == path {
			peer.stamp = stamp
		}
		peer.deleted, peer.conflict, peer.force = false, false, false
		peer.saveErr = nil
		peer.savedText, peer.recovered = t.savedText, t.recovered
		peer.savedMetadata(metaVer, enc, eol)
	}
}

// syncPeerAfterLoad propagates reloaded document metadata and clamps peer
// selections to the refreshed shared buffer length.
func (w *Workbench) syncPeerAfterLoad(t *docTab) {
	for _, peer := range w.peerTabs(t) {
		peer.copyFileState(t)
		if t.kind == kindText && t.st != nil {
			if peer.st != nil {
				peer.st.ReadOnly = t.st.ReadOnly
				if peer.st.Buffer == t.st.Buffer {
					n := peer.st.Buffer.Len()
					sels := peer.st.Selections()
					for i := range sels {
						sels[i].Anchor = min(sels[i].Anchor, n)
						sels[i].Head = min(sels[i].Head, n)
					}
					if len(sels) > 0 {
						peer.st.SetSelections(sels...)
					}
				}
			}
		}
	}
}

// insertIndexForGroup returns the insertion index in w.tabs of a new
// unpinned tab of group gi: right after the group's active tab, or
// len(w.tabs) if group gi has no active tab, but never among its pinned tabs.
func (w *Workbench) insertIndexForGroup(gi int) int {
	at := len(w.tabs)
	if activeID := w.activeTabIDIn(gi); activeID != 0 {
		for i, t := range w.tabs {
			if t.id == activeID {
				at = i + 1
				break
			}
		}
	}
	return w.afterStickyTabs(at, gi)
}

// afterStickyTabs moves insertion index at past the pinned tabs of group gi.
func (w *Workbench) afterStickyTabs(at, gi int) int {
	for i, t := range w.tabs {
		if t.group == gi && t.sticky && i >= at {
			at = i + 1
		}
	}
	return at
}

// splitActiveEditor splits the active tab of the active group into the other group.
func (w *Workbench) splitActiveEditor() {
	if tab := w.activeTabIn(w.activeGroup); tab != nil && tab.canSplit() {
		w.splitTab(tab.id)
	}
}

// splitTab opens tab id in the opposite editor group, opening split mode if
// closed, sharing *editor.Buffer for text files, and activating the other group.
func (t *docTab) canSplit() bool {
	return t != nil && t.merge == nil && (t.diff == nil || t.diff.mode != diffCompare) &&
		t.kind != kindRevision && t.kind != kindSelectionHistory
}

func (w *Workbench) splitTab(id int) {
	src := w.tab(id)
	if !src.canSplit() {
		return
	}
	w.cancelActiveVimPrompt()
	dst := 1 - src.group
	w.bottomMax = false
	w.nav.Visit(w.place())
	w.splitOpen = true

	if existing := w.peerTabInGroup(src, dst); existing != nil {
		// A pinned source pins the tab it opens beside, ending its preview.
		if src.sticky {
			w.setTabSticky(existing, true)
		}
		w.activeGroup = dst
		w.groupActive[dst] = existing.id
		w.active = existing.id
		w.tabGroup[dst].tabRevealID = existing.id
		w.focusGroupPending = dst + 1
		w.noteActiveEditorChanged()
		w.syncAICommitSettingsVisibility()
		return
	}

	nt := &docTab{id: w.nextID, group: dst, path: src.path, preview: false}
	nt.mdOutlineOpen = w.initialMarkdownOutline(src.path)
	w.nextID++
	at := w.insertIndexForGroup(dst)
	w.tabs = slices.Insert(w.tabs, at, nt)
	if src.sticky {
		w.setTabSticky(nt, true)
	}
	w.populatePeerTab(nt, src)

	w.activeGroup = dst
	w.groupActive[dst] = nt.id
	w.active = nt.id
	w.tabGroup[dst].tabRevealID = nt.id
	w.focusGroupPending = dst + 1
	w.noteActiveEditorChanged()
	w.syncAICommitSettingsVisibility()
}

// openFileToSide opens path in the opposite editor group, opening split mode if
// closed, and activates that group. When no tabs are open yet, it opens in
// group 0 to avoid leaving an empty primary pane.
func (w *Workbench) openFileToSide(path string, preview bool) {
	if path == "" {
		return
	}
	tab := w.activeTabIn(w.activeGroup)
	if tab == nil || tab.path != path {
		tab = w.tabFor(path)
	}
	if tab != nil && tab.group == w.activeGroup && !preview {
		w.splitTab(tab.id)
		return
	}
	access := workspaceDocument
	if tab != nil {
		access = tab.access
	}
	w.openDocumentToSide(path, preview, access)
}

func (w *Workbench) openDocumentToSide(path string, preview bool, access documentAccess) {
	dst := 0
	if len(w.tabs) != 0 {
		dst = 1 - w.activeGroup
	}
	if tab := w.openDocument(path, preview, dst, access); tab != nil {
		w.cancelActiveVimPrompt()
		w.focusGroupPending = tab.group + 1
	}
}

// moveActiveToOtherGroup moves the active tab of the active group to the other group.
func (w *Workbench) moveActiveToOtherGroup() {
	if id := w.activeTabIDIn(w.activeGroup); id != 0 {
		w.moveTabToOtherGroup(id)
	}
}

// moveTabToOtherGroup moves tab id to the opposite editor group. If the target
// group already has a tab for the same path, that tab is activated and the moved
// duplicate is dropped without losing unsaved edits.
func (w *Workbench) moveTabToOtherGroup(id int) {
	t := w.tab(id)
	if t == nil {
		return
	}
	srcGroup := t.group
	srcTabs := w.groupTabs(srcGroup)
	if !w.splitOpen && len(srcTabs) <= 1 {
		return
	}
	w.cancelVimPromptForTab(t)
	w.cancelActiveVimPrompt()
	dstGroup := 1 - srcGroup
	w.bottomMax = false

	if existing := w.peerTabInGroup(t, dstGroup); existing != nil {
		if !t.preview {
			existing.preview = false
		}
		if t.sticky {
			existing.sticky, existing.preview = true, false
			w.normalizeTabOrder()
		}
		w.activeGroup = dstGroup
		w.groupActive[dstGroup] = existing.id
		w.active = existing.id
		w.dropTabs([]int{t.id})
		if w.hasTab(existing) {
			w.activate(existing.id, false)
			w.tabGroup[existing.group].tabRevealID = existing.id
			w.focusGroupPending = existing.group + 1
		}
		return
	}

	srcIdx := slices.Index(srcTabs, t)
	t.group = dstGroup
	w.splitOpen = true
	// A pinned tab joins the end of the group's pinned tabs; another its
	// unpinned ones, after them.
	w.normalizeTabOrder()

	if w.groupActive[srcGroup] == t.id {
		rem := w.groupTabs(srcGroup)
		if len(rem) > 0 {
			w.groupActive[srcGroup] = rem[min(max(srcIdx, 0), len(rem)-1)].id
		} else {
			w.groupActive[srcGroup] = 0
		}
	}

	w.activeGroup = dstGroup
	w.groupActive[dstGroup] = t.id
	w.active = t.id
	w.reconcileGroups()
	w.tabGroup[w.activeGroup].tabRevealID = t.id
	w.focusGroupPending = w.activeGroup + 1
}

// focusOtherGroup switches active focus to the other editor group when split.
func (w *Workbench) focusOtherGroup() {
	if !w.splitOpen {
		return
	}
	w.cancelActiveVimPrompt()
	other := 1 - w.activeGroup
	w.setActiveGroup(other)
	w.focusGroupPending = other + 1
}

// closeGroup closes all tabs in editor group gi, prompting for unsaved changes
// whose buffer has no surviving view in the other group.
func (w *Workbench) closeGroup(gi int) {
	ids := w.groupTabIDs(gi)
	if len(ids) == 0 {
		w.reconcileGroups()
		return
	}
	w.closeTabs(ids)
}

// editorGroupPane renders one complete editor group (optional active indicator
// hairline when split, tab bar, path bar, and editor area).
func (w *Workbench) editorGroupPane(c *ui.Context, p *theme.Palette, gi int, width float32, grow bool) {
	gs := strconv.Itoa(gi)
	maxed := w.bottomOpen && w.bottomMax
	pane := ui.Column(c.Key("editor-group-" + gs)).Bind(&w.paneHandles[gi]).
		MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Background(p.InsetFill())
	switch {
	case grow:
		pane.Grow(1)
	default:
		pane.Width(width).Shrink(0)
	}
	pane.ObserveInput(func(ev ui.InputEvent) {
		w.observeVimCommandInput(gi, ev)
	})
	pane.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown && w.splitOpen && w.activeGroup != gi {
			w.setActiveGroup(gi)
		}
		return false
	})
	pane.Children(func() {
		if w.splitOpen {
			barColor := p.FrameFill()
			if gi == w.activeGroup {
				barColor = p.Accent
			}
			ui.Box(c).Height(theme.Space2).Shrink(0).Background(barColor)
		}
		w.tabBarFor(c, p, gi)
		w.gitOperationStrip(c, p, false)
		w.pathBarFor(c, p, gi)
		if !maxed {
			area := ui.Column(c.Key("editor-pane-" + gs)).Bind(&w.editorHandles[gi]).Grow(1).MinHeight(0).AlignItems(ui.Stretch).
				Background(p.CanvasFill()).Children(func() { w.editorAreaFor(c, p, gi) })
			w.vimCommandBarFor(c, p, gi)
			if !w.splitOpen || gi == w.activeGroup {
				w.defPickerView(c, p, area)
				w.codeActionPickerView(c, p, area)
			}
		}
	})
}

// editorSplitArea renders either single group 0 or side-by-side Group 0 +
// draggable vertical Splitter + Group 1 when w.splitOpen is true.
func (w *Workbench) editorSplitArea(c *ui.Context, p *theme.Palette) {
	w.syncGroupState()
	w.syncMediaVisibility()
	w.syncAICommitSettingsVisibility()
	if !w.splitOpen {
		w.paneFocused[0], w.paneFocused[1] = false, false
		w.editorGroupPane(c, p, 0, 0, true)
		return
	}

	// Track keyboard focus transitions into either split pane so clicking or
	// tabbing into an inactive pane activates that group automatically.
	for gi := range 2 {
		focused := w.paneHandles[gi].FocusWithin(c)
		if w.focusGroupPending == 0 && focused && !w.paneFocused[gi] && w.activeGroup != gi {
			w.setActiveGroup(gi)
		}
		w.paneFocused[gi] = focused
	}

	w.splitRatio = clampSplitRatio(w.splitRatio)
	availW := w.splitArea.Bounds(c).W
	if availW > 0 {
		w.splitCenterWidth = availW
	} else {
		// Before the split container commits its first bounds, estimate width
		// from window size and request one follow-up frame to snap cleanly.
		winW, _ := c.Size()
		est := winW - w.railMetrics().Width
		if w.leftOpen {
			est -= w.leftSplitSizeFor(winW)
		}
		if w.structureVisible() {
			est -= w.structureWidth
		}
		if w.aiOpen {
			est -= w.aiSplitter(winW, false).Size()
		}
		if est > 0 {
			availW = est
		}
		if !w.splitInit {
			w.splitInit = true
			c.Services().Invalidate()
		}
	}

	spec := computeEditorSplitLayout(availW, w.splitRatio)
	row := ui.Row(c.Key("editor-split-area")).Bind(&w.splitArea).Grow(1).MinWidth(0).MinHeight(0).
		AlignItems(ui.Stretch)
	row.Children(func() {
		if spec.leftW > 0 {
			w.splitLeftPx = spec.leftW
			split := Splitter{
				Value: &w.splitLeftPx,
				Min:   spec.minW,
				Max:   spec.maxW,
				Reset: spec.resetW,
				Label: splitLabelResizeEditors(),
			}
			w.editorGroupPane(c, p, 0, split.Size(), false)
			split.Build(c.Key("split-editors"))
			if availW > 0 {
				w.splitRatio = clampSplitRatio(w.splitLeftPx / availW)
			}
			w.editorGroupPane(c, p, 1, 0, true)
		} else {
			w.editorGroupPane(c, p, 0, 0, true)
			ui.Box(c).Width(theme.Hairline).Shrink(0).Background(p.Line)
			w.editorGroupPane(c, p, 1, 0, true)
		}
	})
}
