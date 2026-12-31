package app

import (
	"path"
	"slices"
	"strconv"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	mygomd "github.com/egoist/mygo/ui/markdown"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// tabKind is what a tab shows of its file.
type tabKind int

const (
	kindLoading tabKind = iota
	kindText
	kindImage
	kindVideo
	kindAudio
	kindBinary
	kindTooLarge
	kindFailed
	// kindSettings is the settings page's tab, of no file.
	kindSettings
	// kindSnippets is the visual snippets manager tab, of no file.
	kindSnippets
	// kindDiff is a diff of a file, whose path diffPath makes.
	kindDiff
	kindMerge
	kindRevision
	kindSelectionHistory
)

// tabInfo is a note on how a text file opened, which the info banner
// shows.
type tabInfo int

const (
	infoNone tabInfo = iota
	// infoLongLine: a line too long to lay out, read-only in plain text.
	infoLongLine
	// infoLarge: read-only and without highlighting for its size.
	infoLarge
	// infoNoHighlight: without highlighting for its size.
	infoNoHighlight
	// infoReadOnly: a file the user cannot write.
	infoReadOnly
	// infoLibrary: a file outside the workspace, read-only.
	infoLibrary
)

type documentAccess uint8

const (
	workspaceDocument documentAccess = iota
	externalDocument
	standaloneDocument
	// libraryDocument is a file outside the workspace that language
	// navigation reached, such as a dependency's or the standard library's
	// source. It opens read-only and stays open to its language server.
	libraryDocument
)

func storedDocumentAccess(external bool) documentAccess {
	if external {
		return externalDocument
	}
	return workspaceDocument
}

func untitledDocumentAccess(standalone bool) documentAccess {
	if standalone {
		return standaloneDocument
	}
	return externalDocument
}

// docTab is a tab of the editor: a file and what shows it.
type docTab struct {
	id    int
	group int // 0 = left/primary, 1 = right/secondary
	path  string
	// untitled is a positive index (Untitled-N) for an unsaved new file tab.
	untitled       int
	scope          *workspace.Workspace
	access         documentAccess
	externalRemote bool
	// preview is the tab a single click opens, which the next one
	// replaces, until it is edited or double-clicked.
	preview bool
	// sticky is a tab the user pinned: it leads its group, shows a pin in
	// place of the close button, and Close Tab, the middle click and bulk
	// closes skip it. It implies !preview. (session.Tab.Pinned means
	// !preview; session.Tab.Sticky stores this.)
	sticky           bool
	kind             tabKind
	merge            *gitMergeTab
	snippetsPage     *snippetsPageState
	snippetsView     *snippetsViewState
	markerBuf        *editor.Buffer
	markerVersion    uint64
	hasMarkers       bool
	err              error
	st               *editor.State
	vim              *vimView
	tabHandle        ui.Handle
	editorHandle     ui.Handle
	editorBounds     ui.Rect
	gutterGen        uint64
	blame            blameViewState
	minimap          editorMinimapState
	gitTracking      gitTracking
	revision         *gitRevisionFile
	afterGitTextLoad func(*docTab)
	selectionHistory *gitSelectionHistory
	img              ui.ImageSource
	animated         bool
	media            tabMedia
	// imgW and imgH are the image's size in pixels, 0 when unknown.
	imgW, imgH int
	info       tabInfo
	lossy      bool

	// The file as loaded or last saved.
	enc    document.Encoding
	eol    document.EOL
	indent document.Indent
	stamp  document.Stamp
	size   int64

	// savedEnc and savedEOL record the metadata last read from or written to
	// disk; metaDirty and metaVer track pending metadata-only changes (e.g. EOL).
	savedEnc  document.Encoding
	savedEOL  document.EOL
	metaDirty bool
	metaVer   uint64
	// savedText supplies the actual disk baseline when the buffer advanced
	// during a save, since MyGo can only mark its current text as saved.
	savedText *string
	recovered bool

	// Status-bar manual overrides for indentation and syntax language.
	indentOverride bool
	langOverride   bool
	customLang     *editor.Language

	// Per-tab native Markdown preview state.
	mdMode             markdownMode
	mdOutlineOpen      *bool // nil follows the workspace Structure panel setting.
	mdOpts             *mygomd.Options
	mdDir              string
	mdImageRoot        *workspace.Workspace
	mdImageVer         uint64
	mdSplitValid       bool
	mdSplitVer         uint64
	mdSplitLen         int
	mdSplitRes         markdownPreviewDoc
	mdSegOpts          map[string]*mygomd.Options
	mdSegImageVer      uint64
	mdDetailsOpen      map[string]*bool
	mdScroll           ui.ScrollState
	mdScrollHandle     ui.Handle
	mdLastAutoPaneW    float32
	mdLastEditorScroll float64
	mdSyncInit         bool
	mdAnchor           string
	mdAnchorVer        uint64
	mdSyncSuppress     bool
	svg                svgPreview
	csv                csvPreview
	focusEditor        bool
	findBarHandle      ui.Handle
	findBarSeen        bool
	findBarWasOpen     bool

	// Per-tab cached document structure (Markdown headings or LSP symbols).
	structure tabStructureState

	// loadGen is the generation of the load under way or last done.
	loadGen         uint64
	checkGen        uint64
	pathGen         uint64
	manualReloadGen uint64
	// saving spans formatting and writing; recheck records a disk change
	// notification received while saving.
	saving, recheck, saveAgain bool
	saveErr                    error
	afterSave                  func(bool)
	formatting                 tabFormatting
	// deleted tells the file is gone from disk; conflict that it changed
	// there while edited, which the banner asks about; force that the
	// user keeps their version, which the next save writes over the disk's.
	deleted, conflict, force bool
	// goTo is where the caret goes once the file is loaded.
	goTo *editor.Pos
	// cliLocation is a one-based line and column to resolve after loading.
	cliLocation [2]int
	// goLen is how many bytes after goTo get selected, as a match of the
	// search opens.
	goLen int
	// goRange selects a byte range once the file finishes loading (e.g. LSP definition).
	goRange *lsp.Range
	// goScroll is the vertical scroll position restored from a session, applied
	// after the editor's first layout frame when hasScroll is true.
	goScroll  float32
	hasScroll bool
	// baseGen is the generation of the read of the gutter's base, the
	// file's version in HEAD; baseRepo and baseRepoGen record which repository
	// supplied it.
	baseGen     uint64
	baseRepo    *repoState
	baseRepoGen uint64
	baseHead    string
	// diff is what a diff tab compares.
	diff *diffDoc

	// LSP document sync, word indexing, diagnostic backgrounds, and request state.
	lspOpen    bool
	lspLang    string
	lspVer     uint64
	lspText    string
	diagVer    int
	diagBgVer  uint64
	diagBgDark bool
	wordsReady bool
	wordsVer   uint64
	comp       completionTabState
	hover      hoverTabState
	colSel     columnSelState
	multiBlock multiBlockDrag
	textDrag   *editorTextDrag
}

func (t *docTab) isUntitled() bool {
	return t != nil && t.untitled > 0
}

func (t *docTab) dirty() bool {
	if t.kind == kindSnippets {
		return t.snippetsPage != nil && t.snippetsPage.dirty()
	}
	if t.merge != nil {
		return t.merge.model.changed || t.merge.buffer().Modified()
	}
	if t.recovered {
		return true
	}
	if t.isUntitled() {
		return t.st != nil && t.st.Buffer.Len() > 0
	}
	if t.metaDirty || t.st == nil {
		return t.metaDirty
	}
	if t.savedText == nil {
		return t.st.Buffer.Modified()
	}
	return !matchesSavedText(t.st.Buffer, *t.savedText)
}

func matchesSavedText(buffer *editor.Buffer, saved string) bool {
	if buffer.Len() != len(saved) {
		return false
	}
	match := true
	buffer.Snapshot().Chunks(0, len(saved), func(chunk string) bool {
		match = saved[:len(chunk)] == chunk
		saved = saved[len(chunk):]
		return match
	})
	return match
}

func (t *docTab) canSaveOriginal() bool {
	return t.kind == kindText && t.st != nil && !t.st.ReadOnly && !t.lossy
}

func (t *docTab) addSaveCallback(done func(bool)) {
	if done == nil {
		return
	}
	if earlier := t.afterSave; earlier != nil {
		t.afterSave = func(saved bool) {
			earlier(saved)
			done(saved)
		}
	} else {
		t.afterSave = done
	}
}

func (t *docTab) finishSave() func(bool) {
	done := t.afterSave
	t.afterSave = nil
	t.saving, t.recheck, t.saveAgain = false, false, false
	return done
}

func (t *docTab) needsClosePrompt() bool { return t.dirty() || t.deleted || t.conflict || t.force }

func (t *docTab) updateMetaDirty() {
	t.metaDirty = t.eol != t.savedEOL || effectiveEncoding(t.enc) != effectiveEncoding(t.savedEnc)
}

func (t *docTab) savedMetadata(version uint64, enc document.Encoding, eol document.EOL) {
	t.savedEnc, t.savedEOL = enc, eol
	if t.metaVer == version {
		t.enc, t.eol = enc, eol
	}
	t.updateMetaDirty()
}

func (t *docTab) pathStyle() fsutil.PathStyle {
	if t != nil {
		if t.scope != nil {
			return t.scope.Style()
		}
		if t.externalRemote {
			return fsutil.POSIXStyle()
		}
	}
	return fsutil.LocalStyle()
}

func (t *docTab) isRemoteTab() bool {
	return t != nil && (t.externalRemote || (t.scope != nil && t.scope.IsRemote()))
}

func (t *docTab) name() string {
	switch t.kind {
	case kindSettings:
		return locales.SettingsTitle()
	case kindSnippets:
		return locales.SnippetsPageTitle()
	case kindRevision:
		return locales.GitRevisionTitle(path.Base(t.revision.rel), gitLogShort(t.revision.hash))
	case kindSelectionHistory:
		return locales.GitSelectionHistory()
	case kindDiff:
		return diffTabName(t.diff)
	case kindMerge:
		return mergeTabName(t)
	}
	if t.isUntitled() {
		return locales.UntitledTitle(t.untitled)
	}
	return t.pathStyle().Base(t.path)
}

// file is the file t shows, or compares; "" for none.
func (t *docTab) file() string {
	switch t.kind {
	case kindSettings, kindSnippets, kindRevision, kindSelectionHistory:
		return ""
	case kindDiff:
		return t.diff.file
	case kindMerge:
		return t.merge.file
	}
	return t.path
}

func (w *Workbench) tab(id int) *docTab {
	for _, t := range w.tabs {
		if t.id == id {
			return t
		}
	}
	return nil
}

func (w *Workbench) hasTab(t *docTab) bool { return slices.Contains(w.tabs, t) }

func (w *Workbench) activeTab() *docTab { return w.tab(w.active) }

func (w *Workbench) tabFor(path string) *docTab {
	if path == "" {
		return nil
	}
	if t := w.tabForInGroup(path, w.activeGroup); t != nil {
		return t
	}
	for _, t := range w.tabs {
		if t.path == path {
			return t
		}
	}
	return nil
}

func (w *Workbench) tabForPath(path string) *docTab {
	if path == "" {
		return nil
	}
	if t := w.tabForPathInGroup(path, w.activeGroup); t != nil {
		return t
	}
	style := w.pathStyle()
	for _, t := range w.tabs {
		if t.path != "" && style.Equal(t.path, path) {
			return t
		}
	}
	return nil
}

func (w *Workbench) tabIDs() []int {
	ids := make([]int, len(w.tabs))
	for i, t := range w.tabs {
		ids[i] = t.id
	}
	return ids
}

func (w *Workbench) dirtyTabs() []*docTab {
	var dirty []*docTab
	seenBuf := make(map[*editor.Buffer]bool)
	seenSnippets := false
	for _, t := range w.tabs {
		if !t.dirty() {
			continue
		}
		if t.kind == kindSnippets {
			if seenSnippets {
				continue
			}
			seenSnippets = true
		}
		if t.st != nil && t.st.Buffer != nil {
			if seenBuf[t.st.Buffer] {
				continue
			}
			seenBuf[t.st.Buffer] = true
		}
		dirty = append(dirty, t)
	}
	return dirty
}

// place is where the editor is: the active tab's file and caret.
func (w *Workbench) place() navEntry {
	t := w.activeTab()
	if t == nil {
		return navEntry{}
	}
	if t.kind == kindDiff || t.kind == kindMerge || t.kind == kindRevision || t.kind == kindSelectionHistory {
		return navEntry{}
	}
	e := navEntry{Path: t.path, access: t.access}
	if t.st != nil {
		pos := t.st.CursorPos()
		e.Line, e.Col = pos.Line, pos.Col
	}
	return e
}

// openFile shows path in a tab of the active editor group: the tab showing it
// already in that group, else the group's preview tab in its place, or a new
// tab after the active one.
func (w *Workbench) openFile(path string, preview bool) *docTab {
	return w.openFileInGroup(path, preview, w.activeGroup)
}

// openExternalFile is reserved for paths chosen in a native file picker
// and files belonging to the application's own configuration.
func (w *Workbench) openExternalFile(path string, preview bool) *docTab {
	if w.ws == nil || w.scopedTab(path, -1, standaloneDocument) != nil {
		return w.openStandaloneFile(path, preview)
	}
	return w.openDocument(path, preview, w.activeGroup, externalDocument)
}

// openRemoteExternalFile opens a POSIX path on the active remote host. When
// path lies inside the open remote workspace root, it opens as a regular
// workspace document; otherwise it opens with ExternalRemote=true backed by
// the remote workspace so it reads from the remote host and never touches
// local disk.
func (w *Workbench) openRemoteExternalFile(path string, preview bool) *docTab {
	if path == "" || w.ws == nil || !w.ws.IsRemote() {
		return nil
	}
	posix := fsutil.POSIXStyle()
	path = posix.Clean(path)
	if posix.Within(w.ws.Root(), path) && !posix.Equal(w.ws.Root(), path) {
		return w.openFile(path, preview)
	}
	return w.openRemoteDocument(path, preview, w.activeGroup, externalDocument)
}

// openRemoteDocument opens path on the active remote host with access, either
// externalDocument or libraryDocument.
func (w *Workbench) openRemoteDocument(path string, preview bool, gi int, access documentAccess) *docTab {
	if path == "" || w.ws == nil || !w.ws.IsRemote() {
		return nil
	}
	if gi < 0 || gi > 1 {
		gi = 0
	}
	if gi == 1 && !w.splitOpen {
		w.splitOpen = true
	}
	w.bottomMax = false
	w.noteRecent(path)
	if access != libraryDocument {
		w.noteRecentFile(path, true)
	}
	preview = preview && w.previewEnabled()
	key := tabFileKey{path: path, access: access, externalRemote: true}
	if t := w.fileTab(key, gi); t != nil {
		if !preview {
			t.preview = false
		}
		w.activate(t.id, true)
		return t
	}
	w.nav.Visit(w.place())
	peer := w.fileTab(key, 1-gi)
	sharePeer := canSharePeer(peer)
	t := &docTab{
		id:             w.nextID,
		group:          gi,
		path:           path,
		scope:          w.ws,
		access:         access,
		externalRemote: true,
		preview:        preview,
		mdMode:         w.initialMarkdownMode(path),
		mdOutlineOpen:  w.initialMarkdownOutline(path),
	}
	w.nextID++
	at := w.insertIndexForGroup(gi)
	w.tabs = slices.Insert(w.tabs, at, t)
	w.activeGroup = gi
	w.groupActive[gi] = t.id
	w.active = t.id
	if sharePeer {
		w.populatePeerTab(t, peer)
	} else {
		w.load(t, false)
	}
	w.noteActiveEditorChanged()
	w.syncAICommitSettingsVisibility()
	return t
}

func (t *docTab) documentFile() document.File {
	return document.File{
		Path:           t.path,
		Workspace:      t.scope,
		ExternalRemote: t.externalRemote,
	}
}

// A local and a remote external file can share an absolute path in one window.
type tabFileKey struct {
	path           string
	access         documentAccess
	externalRemote bool
}

func (t *docTab) fileKey() tabFileKey {
	return tabFileKey{t.path, t.access, t.externalRemote}
}

func (w *Workbench) scopedTab(path string, group int, access documentAccess) *docTab {
	if path == "" {
		return nil
	}
	for _, t := range w.tabs {
		if (group < 0 || t.group == group) && t.path == path && t.access == access {
			return t
		}
	}
	return nil
}

func (w *Workbench) fileTab(key tabFileKey, group int) *docTab {
	for _, t := range w.tabs {
		if t.group == group && t.fileKey() == key {
			return t
		}
	}
	return nil
}

// nextUntitledNumber returns the smallest positive integer not currently used
// by any open or retained untitled draft, skipping reserved recovery numbers.
func (w *Workbench) nextUntitledNumber(reserved map[int]bool) int {
	used := make(map[int]bool)
	for _, t := range w.tabs {
		if t.untitled > 0 {
			used[t.untitled] = true
		}
	}
	for _, s := range w.draftStates() {
		if s != nil {
			for _, view := range s.retained {
				used[view.data.Untitled] = true
			}
		}
	}
	for n := 1; ; n++ {
		if !used[n] && !reserved[n] {
			return n
		}
	}
}

// newUntitledTab opens and focuses a fresh unsaved text tab while standalone
// draft ownership is acquired in the background.
func (w *Workbench) newUntitledTab() *docTab {
	gi := w.activeGroup
	if gi < 0 || gi > 1 || (gi == 1 && !w.splitOpen) {
		gi = 0
	}
	access := untitledDocumentAccess(w.ws == nil)
	eol := w.newEOL()
	n := w.nextUntitledNumber(nil)
	w.bottomMax = false
	w.nav.Visit(w.place())
	t := &docTab{
		id:          w.nextID,
		group:       gi,
		untitled:    n,
		access:      access,
		kind:        kindText,
		enc:         document.UTF8,
		eol:         eol,
		savedEnc:    document.UTF8,
		savedEOL:    eol,
		focusEditor: true,
	}
	w.nextID++
	buf := editor.NewBuffer("")
	t.st = &editor.State{
		Buffer:  buf,
		OnInput: func(ev ui.InputEvent) bool { return w.editorInputFor(t, ev) },
		Label:   t.name(),
	}
	w.attachEditorLSP(t)
	at := w.insertIndexForGroup(gi)
	w.tabs = slices.Insert(w.tabs, at, t)
	w.activeGroup = gi
	w.groupActive[gi] = t.id
	w.active = t.id
	w.tabGroup[gi].tabRevealID = t.id
	w.noteActiveEditorChanged()
	w.syncAICommitSettingsVisibility()
	if access == standaloneDocument {
		w.ensureStandaloneDrafts(nil, nil)
	}
	return t
}

// openFileInGroup opens path in editor group gi, reusing an existing tab in gi
// or sharing *editor.Buffer with a peer tab open in the other group.
func (w *Workbench) openFileInGroup(path string, preview bool, gi int) *docTab {
	return w.openDocument(path, preview, gi, workspaceDocument)
}

func (w *Workbench) openDocument(path string, preview bool, gi int, access documentAccess) *docTab {
	if path == "" {
		return nil
	}
	if access == libraryDocument && w.ws != nil && w.ws.IsRemote() {
		return w.openRemoteDocument(path, preview, gi, access)
	}
	scope := w.ws
	if access != workspaceDocument {
		scope = nil
	} else if scope == nil {
		return nil
	}
	if gi < 0 || gi > 1 {
		gi = 0
	}
	if gi == 1 && !w.splitOpen {
		w.splitOpen = true
	}
	preview = preview && w.previewEnabled()
	w.bottomMax = false
	w.noteRecent(path)
	if access != libraryDocument {
		w.noteRecentFile(path, scope != nil && scope.IsRemote())
	}
	key := tabFileKey{path: path, access: access}
	if t := w.fileTab(key, gi); t != nil {
		if !preview {
			t.preview = false
		}
		w.activate(t.id, true)
		return t
	}
	w.nav.Visit(w.place())
	peer := w.fileTab(key, 1-gi)
	sharePeer := canSharePeer(peer)
	if preview {
		for _, t := range w.tabs {
			t.pinEditedDiff()
			if t.group == gi && t.preview && !t.sticky && !t.needsClosePrompt() && w.savingTab(t) == nil && !w.tree.changingPath(t.path) {
				t.resetVim()
				releaseMedia(t)
				w.cancelTabStructure(t)
				if w.hasSurvivingPeer(t, map[int]bool{t.id: true}) {
					w.cancelTabRequests(t)
					t.lspOpen = false
				} else {
					w.lspCloseTab(t)
				}
				structureGen := t.structure.gen
				*t = docTab{id: t.id, group: gi, path: path, scope: scope, access: access, preview: true, mdMode: w.initialMarkdownMode(path)}
				t.structure.gen = structureGen // late results of the last file stay stale
				t.mdOutlineOpen = w.initialMarkdownOutline(path)
				w.activeGroup = gi
				w.groupActive[gi] = t.id
				w.active = t.id
				if sharePeer {
					w.populatePeerTab(t, peer)
				} else {
					w.load(t, false)
				}
				w.noteActiveEditorChanged()
				w.syncAICommitSettingsVisibility()
				return t
			}
		}
	}
	t := &docTab{id: w.nextID, group: gi, path: path, scope: scope, access: access, preview: preview, mdMode: w.initialMarkdownMode(path)}
	t.mdOutlineOpen = w.initialMarkdownOutline(path)
	w.nextID++
	at := w.insertIndexForGroup(gi)
	w.tabs = slices.Insert(w.tabs, at, t)
	w.activeGroup = gi
	w.groupActive[gi] = t.id
	w.active = t.id
	if sharePeer {
		w.populatePeerTab(t, peer)
	} else {
		w.load(t, false)
	}
	w.noteActiveEditorChanged()
	w.syncAICommitSettingsVisibility()
	return t
}

// activate makes tab id the active one (and activates its editor group);
// record notes the place left in the history.
func (w *Workbench) activate(id int, record bool) {
	w.bottomMax = false
	t := w.tab(id)
	if t == nil {
		return
	}
	if t.group != 0 && t.group != 1 {
		t.group = 0
	}
	if t.group == 1 && !w.splitOpen {
		t.group = 0
	}
	if id == w.active && w.activeGroup == t.group && w.groupActive[t.group] == id {
		return
	}
	if record && id != w.active {
		w.nav.Visit(w.place())
	}
	w.activeGroup = t.group
	w.groupActive[t.group] = id
	w.active = id
	w.noteActiveEditorChanged()
	w.syncAICommitSettingsVisibility()
	w.checkTabOnActivate(t)
}

// goBack and goForward go to the places of the history.
func (w *Workbench) goBack() {
	if e, ok := w.nav.Back(w.place()); ok {
		w.goPlace(e)
	}
}

func (w *Workbench) goForward() {
	if e, ok := w.nav.Forward(w.place()); ok {
		w.goPlace(e)
	}
}

// goPlace shows a place of the history, opening its file again when its
// tab closed.
func (w *Workbench) goPlace(e navEntry) {
	if e.Path == "" {
		return
	}
	if e.Path == settingsPagePath {
		w.openSettingsPage()
		return
	}
	if e.Path == snippetsPagePath {
		w.openSnippetsPageWithRecord(false)
		return
	}
	pos := editor.Pos{Line: e.Line, Col: e.Col}
	t := w.scopedTab(e.Path, -1, e.access)
	if t == nil {
		scope := w.ws
		if e.access != workspaceDocument {
			scope = nil
		} else if scope == nil {
			return
		}
		gi := w.activeGroup
		if gi == 1 && !w.splitOpen {
			gi = 0
		}
		t = &docTab{id: w.nextID, group: gi, path: e.Path, scope: scope, access: e.access, goTo: &pos}
		t.mdOutlineOpen = w.initialMarkdownOutline(e.Path)
		if e.access == libraryDocument && w.ws != nil && w.ws.IsRemote() {
			t.scope, t.externalRemote = w.ws, true
		}
		w.nextID++
		w.tabs = append(w.tabs, t)
		w.activeGroup = gi
		w.groupActive[gi] = t.id
		w.active = t.id
		w.load(t, false)
		w.noteActiveEditorChanged()
		w.syncAICommitSettingsVisibility()
		return
	}
	w.activate(t.id, false)
	if t.st != nil {
		t.st.GoTo(pos)
	} else {
		t.goTo = &pos
	}
}

// closeTabs closes the tabs of ids, asking first about their unsaved
// changes.
func (w *Workbench) closeTabs(ids []int) { w.askClose(ids, nil) }

// closeActive closes the active group's active tab unless it is pinned,
// which only an explicit Close of its menu closes.
func (w *Workbench) closeActive() {
	if t := w.activeTabIn(w.activeGroup); t != nil && !t.sticky {
		w.closeTabs([]int{t.id})
	}
}

// dropTabs closes the tabs of ids, unsaved changes and all; each group picks
// the neighbor of its closed active tab, and empty groups auto-collapse.
func (w *Workbench) dropTabs(ids []int) {
	if len(ids) == 0 {
		return
	}
	closing := make(map[int]bool, len(ids))
	for _, id := range ids {
		closing[id] = true
	}
	prevActive := [2]int{w.activeTabIDIn(0), w.activeTabIDIn(1)}
	prevIdx := [2]int{-1, -1}
	for gi := range 2 {
		if prevActive[gi] != 0 {
			for i, t := range w.groupTabs(gi) {
				if t.id == prevActive[gi] {
					prevIdx[gi] = i
					break
				}
			}
		}
	}
	closedSettings := false
	droppedSnippets := false
	for _, t := range w.tabs {
		if !closing[t.id] {
			continue
		}
		if t.kind == kindSettings {
			closedSettings = true
		}
		if t.kind == kindSnippets {
			droppedSnippets = true
		}
		t.resetVim()
		releaseMedia(t)
		w.cancelTabStructure(t)
		if w.hasSurvivingPeer(t, closing) {
			w.cancelTabRequests(t)
			t.lspOpen = false
		} else {
			w.lspCloseTab(t)
		}
	}
	w.tabs = slices.DeleteFunc(w.tabs, func(t *docTab) bool { return closing[t.id] })
	for id := range closing {
		delete(w.tabLastCheck, id)
	}
	w.syncFileWatches()
	if closedSettings && !slices.ContainsFunc(w.tabs, func(t *docTab) bool { return t.kind == kindSettings }) {
		w.resetProxySettings()
	}
	if droppedSnippets && !slices.ContainsFunc(w.tabs, func(t *docTab) bool { return t.kind == kindSnippets }) {
		w.onSnippetsTabClosed()
	}
	for gi := range 2 {
		if prevActive[gi] != 0 && w.tab(prevActive[gi]) != nil && w.tab(prevActive[gi]).group == gi {
			w.groupActive[gi] = prevActive[gi]
			continue
		}
		gt := w.groupTabs(gi)
		if len(gt) > 0 {
			w.groupActive[gi] = gt[min(max(prevIdx[gi], 0), len(gt)-1)].id
		} else {
			w.groupActive[gi] = 0
		}
	}
	w.reconcileGroups()
}

// clampTabScrollX clamps x within the horizontal scroll range [0, maxX].
func clampTabScrollX(x, maxX float32) float32 {
	if maxX <= 0 {
		return 0
	}
	return min(max(x, 0), maxX)
}

// tabBar renders group 0's tab bar.
func (w *Workbench) tabBar(c *ui.Context, p *theme.Palette) {
	w.tabBarFor(c, p, 0)
}

// tabBarFor renders the capsule tab bar for editor group gi: back and forward
// buttons (group 0), scrollable or wrapped capsule tabs, overflow dropdown,
// split editor button, and more actions menu.
func (w *Workbench) tabBarFor(c *ui.Context, p *theme.Palette, gi int) {
	gs := strconv.Itoa(gi)
	gu := &w.tabGroup[gi]
	gt := w.groupTabs(gi)
	activeID := w.activeTabIDIn(gi)
	if activeID != gu.tabLastActive {
		gu.tabLastActive = activeID
		if activeID != 0 {
			gu.tabRevealID = activeID
		}
	}
	wrap := w.set.WorkbenchTabsWrap
	bar := ui.Row(c).Shrink(0).Gap(theme.Space4).
		Background(p.FrameFill()).BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line)
	if wrap {
		bar.MinHeight(theme.TabBarHeight).AlignItems(ui.Start).
			Padding(theme.TabBarPadY, theme.Space8, theme.TabBarPadY, theme.Space6)
	} else {
		bar.Height(theme.TabBarHeight).
			Padding(0, theme.Space8, 0, theme.Space6)
	}
	bar.Children(func() {
		if gi == 0 {
			ui.Row(c).Height(theme.TabHeight).Shrink(0).Gap(theme.Space4).Children(func() {
				IconButton{Icon: icons.ArrowLeft, Label: locales.ActionGoBack(), Keys: w.shortcut("nav.back"),
					Disabled: !w.nav.CanBack()}.Build(c.Key("nav-back-0")).OnClick(w.goBack)
				IconButton{Icon: icons.ArrowRight, Label: locales.ActionGoForward(), Keys: w.shortcut("nav.forward"),
					Disabled: !w.nav.CanForward()}.Build(c.Key("nav-forward-0")).OnClick(w.goForward)
				separator(c, p)
			})
		}
		if wrap {
			tabsWrap := ui.Row(c.Key("tabs-wrap-" + gs)).Grow(1).MinWidth(0).Wrap().Gap(theme.Space4).
				Role(ui.RoleTabList)
			w.newFileOnDoubleClick(tabsWrap)
			tabsWrap.Children(func() {
				if len(gt) == 0 {
					welcomeTab(c.Key("tab-welcome-"+gs), p)
				}
				for _, t := range gt {
					w.tabButton(c.Key("tab-"+strconv.Itoa(t.id)), p, t, gi, activeID)
				}
			})
		} else {
			tabsScroll := ui.ScrollHorizontal(c.Key("tabs-scroll-" + gs)).TrackScroll(&gu.tabScroll).
				Scrollbars(false).Grow(1).MinWidth(0).Height(theme.TabBarHeight).
				AlignItems(ui.Center).Gap(theme.Space4).Role(ui.RoleTabList)
			tabsScroll.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputScroll && ev.DX == 0 && ev.DY != 0 && gu.tabScroll.MaxX > 0 {
					gu.tabScroll.X = clampTabScrollX(gu.tabScroll.X+ev.DY, gu.tabScroll.MaxX)
					return true
				}
				return false
			})
			w.newFileOnDoubleClick(tabsScroll)
			tabsScroll.Children(func() {
				if len(gt) == 0 {
					welcomeTab(c.Key("tab-welcome-"+gs), p)
				}
				for _, t := range gt {
					w.tabButton(c.Key("tab-"+strconv.Itoa(t.id)), p, t, gi, activeID)
				}
			})
		}
		ui.Row(c).Height(theme.TabHeight).Shrink(0).Gap(theme.Space4).Children(func() {
			if !wrap && gu.tabScroll.MaxX > 1 {
				overflowBtn := IconButton{
					Icon:  icons.ChevronDown,
					Label: locales.ActionOpenTabs(),
					Badge: strconv.Itoa(len(gt)),
				}.Build(c.Key("tabs-overflow-" + gs))
				w.popupMenu(c, p, overflowBtn, popupMenuOptions{
					ID:        "tabs-overflow-" + gs,
					At:        ui.AnchorBottomEnd,
					Self:      ui.AnchorTopEnd,
					MarginTop: theme.Space4,
					MinWidth:  theme.TabOverflowMenuWidth,
					MaxWidth:  theme.MenuMaxWidth,
					MaxHeight: theme.TabOverflowMaxHeight,
					OnClose:   func() { gu.tabOverflowSearch = "" },
				}, func() []menuEntry { return w.tabOverflowMenuEntriesFor(p, gi) })
			}
			splitBtn := IconButton{
				Icon:     icons.SplitEditor,
				Label:    locales.ActionSplitEditor(),
				Keys:     w.shortcut("editor.split"),
				Disabled: activeID == 0,
			}.Build(c.Key("split-editor-" + gs))
			splitBtn.OnClick(func() {
				if id := w.activeTabIDIn(gi); id != 0 {
					w.setActiveGroup(gi)
					w.splitTab(id)
				}
			})
			moreBtn := IconButton{Icon: icons.More, Label: locales.ActionMore()}.Build(c.Key("editor-more-" + gs))
			w.popupMenu(c, p, moreBtn, popupMenuOptions{
				ID:        "tabs-more-" + gs,
				At:        ui.AnchorBottomEnd,
				Self:      ui.AnchorTopEnd,
				MarginTop: theme.Space4,
			}, func() []menuEntry { return w.tabsMenuEntriesFor(gi) })
		})
	})
	gu.tabRevealID = 0
}

// newFileOnDoubleClick starts a new file when the empty part of a tab
// bar, e, is double-clicked; the tabs in it take their own double clicks.
func (w *Workbench) newFileOnDoubleClick(e ui.Element) {
	if e.DoubleClicked() {
		w.run("file.new")
	}
}

// tabOverflowMenuEntries builds the searchable dropdown menu for the active
// editor group.
func (w *Workbench) tabOverflowMenuEntries() []menuEntry {
	gi := w.activeGroup
	entries := w.tabOverflowMenuEntriesFor(w.currentPalette(), gi)
	if len(entries) > 0 && entries[0].Search != nil {
		entries[0].Search = &w.tabOverflowSearch
	}
	for i := 1; i < len(entries); i++ {
		orig := entries[i].Do
		entries[i].Do = func() {
			orig()
			w.tabRevealID = w.tabGroup[gi].tabRevealID
		}
	}
	return entries
}

// tabOverflowMenuEntriesFor builds the searchable dropdown menu listing all
// open tabs in editor group gi.
func (w *Workbench) tabOverflowMenuEntriesFor(p *theme.Palette, gi int) []menuEntry {
	if p == nil {
		p = w.currentPalette()
	}
	gu := &w.tabGroup[gi]
	gt := w.groupTabs(gi)
	activeID := w.activeTabIDIn(gi)
	entries := make([]menuEntry, 0, len(gt)+1)
	entries = append(entries, menuEntry{
		Search: &gu.tabOverflowSearch,
		Label:  locales.TabsSearchPlaceholder(),
	})
	for _, t := range gt {
		id := t.id
		name := t.name()
		style := w.tabVisualStyle(p, t, true)
		entry := menuEntry{
			Label:         name,
			Checked:       id == activeID,
			DimImage:      style.dimIcon,
			Strikethrough: style.strikethrough,
			Do: func() {
				w.activate(id, true)
				gu.tabRevealID = id
			},
		}
		if style.textColor != p.Text {
			entry.LabelColor = style.textColor
		}
		switch t.kind {
		case kindSettings:
			entry.Icon = icons.Settings
		case kindSnippets:
			entry.Icon = icons.KindSnippet
		case kindDiff, kindMerge:
			entry.Icon = icons.Diff
		default:
			iconName := name
			if t.isUntitled() {
				iconName = ""
			}
			entry.Image = w.fileIcons(p).File(iconName)
		}
		if file := t.file(); file != "" {
			if dir := path.Dir(w.relPath(file)); dir != "." && dir != "/" {
				entry.InlineNote = dir
			}
		}
		if t.dirty() {
			entry.Note = locales.TabUnsaved()
		}
		entries = append(entries, entry)
	}
	return entries
}

// tabsMenuEntries builds the menu of the active group's tab bar More button.
func (w *Workbench) tabsMenuEntries() []menuEntry {
	return w.tabsMenuEntriesFor(w.activeGroup)
}

// tabsMenuEntriesFor builds the menu of editor group gi's tab bar More button.
func (w *Workbench) tabsMenuEntriesFor(gi int) []menuEntry {
	gt := w.groupTabs(gi)
	activeID := w.activeTabIDIn(gi)
	otherIDs := tabCloseOtherIDs(gt, activeID)
	savedIDs := tabCloseSavedIDs(gt)
	allIDs := tabCloseAllIDs(gt)
	activeCloseKeys := w.shortcut("tab.close").Text
	if t := w.activeTabIn(gi); t != nil && t.sticky {
		activeCloseKeys = ""
	}
	entries := []menuEntry{
		{
			Icon:     icons.SplitEditor,
			Label:    splitLabelSplitRight(),
			Shortcut: w.shortcut("editor.split").Text,
			Disabled: activeID == 0 || !w.activeTabIn(gi).canSplit(),
			Do: func() {
				if id := w.activeTabIDIn(gi); id != 0 {
					w.setActiveGroup(gi)
					w.splitTab(id)
				}
			},
		},
		{Sep: true},
		{
			Icon:     icons.Close,
			Label:    locales.ActionCloseTab(),
			Shortcut: activeCloseKeys,
			Disabled: activeID == 0,
			Do: func() {
				if id := w.activeTabIDIn(gi); id != 0 {
					w.closeTabs([]int{id})
				}
			},
		},
		{
			Icon:     icons.Clear,
			Label:    locales.ActionCloseOtherTabs(),
			Disabled: len(otherIDs) == 0,
			Do:       func() { w.closeTabs(otherIDs) },
		},
		{
			Icon:     icons.Check,
			Label:    locales.ActionCloseSavedTabs(),
			Disabled: len(savedIDs) == 0,
			Do:       func() { w.closeTabs(savedIDs) },
		},
		{
			Icon:     icons.Clear,
			Label:    locales.ActionCloseAllTabs(),
			Disabled: len(allIDs) == 0,
			Do:       func() { w.closeTabs(allIDs) },
		},
	}
	if t := w.activeTabIn(gi); t != nil && (t.file() != "" || t.kind == kindRevision) {
		entries = append(entries, menuEntry{Sep: true}, w.annotateEntry(t))
	}
	if w.splitOpen {
		entries = append(entries,
			menuEntry{Sep: true},
			menuEntry{
				Icon:  icons.Close,
				Label: splitLabelCloseGroup(),
				Do:    func() { w.closeGroup(gi) },
			},
		)
	}
	return entries
}

// tabCloseOtherIDs returns the IDs of all unpinned tabs other than targetID.
func tabCloseOtherIDs(tabs []*docTab, targetID int) []int {
	if targetID == 0 || len(tabs) < 2 {
		return nil
	}
	var ids []int
	for _, t := range tabs {
		if t.id != targetID && !t.sticky {
			ids = append(ids, t.id)
		}
	}
	return ids
}

// tabCloseRightIDs returns the IDs of all unpinned tabs to the right of
// targetID.
func tabCloseRightIDs(tabs []*docTab, targetID int) []int {
	found := false
	var ids []int
	for _, t := range tabs {
		if found {
			if !t.sticky {
				ids = append(ids, t.id)
			}
			continue
		}
		if t.id == targetID {
			found = true
		}
	}
	return ids
}

// tabCloseSavedIDs returns unpinned tabs whose contents do not need close
// confirmation.
func tabCloseSavedIDs(tabs []*docTab) []int {
	var ids []int
	for _, t := range tabs {
		if !t.sticky && !t.needsClosePrompt() {
			ids = append(ids, t.id)
		}
	}
	return ids
}

// tabContextMenuEntries builds the right-click context menu for tab id. What
// closes tabs is on the first level, as the most used; what is used less is
// grouped in submenus, so that the menu needs no scrolling.
func (w *Workbench) tabContextMenuEntries(id int) []menuEntry {
	t := w.tab(id)
	if t == nil {
		return nil
	}
	gi := t.group
	gt := w.groupTabs(gi)
	otherIDs := tabCloseOtherIDs(gt, id)
	rightIDs := tabCloseRightIDs(gt, id)
	savedIDs := tabCloseSavedIDs(gt)
	allIDs := tabCloseAllIDs(gt)
	var entries []menuEntry
	if isPythonTab(t) {
		entries = append(entries,
			menuEntry{
				Icon:     icons.Play,
				Label:    locales.ActionPythonRunFile(),
				Shortcut: w.shortcut(actionPythonRunFile).Text,
				Disabled: w.pythonRunDisabled(t),
				Do: func() {
					if tab := w.tab(id); tab != nil {
						w.activate(id, true)
						w.runPythonTab(tab)
					}
				},
			},
			menuEntry{Sep: true},
		)
	}
	if isPreviewTab(t) {
		mode := func(icon *ui.SVG, label string, mode markdownMode) menuEntry {
			return menuEntry{Icon: icon, Label: label, Checked: t.mdMode == mode, Do: func() {
				if tab := w.tab(id); tab != nil {
					w.activate(id, true)
					w.setMarkdownMode(tab, mode)
				}
			}}
		}
		entries = append(entries,
			menuEntry{Icon: icons.Preview, Label: locales.TabMenuPreviewMode(), Sub: []menuEntry{
				mode(icons.Preview, locales.ActionMarkdownPreview(), mdModePreview),
				mode(icons.SplitEditor, locales.ActionMarkdownSplit(), mdModeSplit),
				mode(icons.Code, locales.ActionMarkdownEdit(), mdModeEdit),
			}},
			menuEntry{Sep: true},
		)
	}
	// Close closes a pinned tab too, which tab.close leaves open: show its
	// keys only where they would close this tab.
	closeKeys := w.shortcut("tab.close").Text
	if t.sticky {
		closeKeys = ""
	}
	entries = append(entries,
		menuEntry{
			Icon:     icons.Close,
			Label:    locales.ActionCloseTab(),
			Shortcut: closeKeys,
			Do:       func() { w.closeTabs([]int{id}) },
		},
		menuEntry{
			Icon:     icons.Clear,
			Label:    locales.ActionCloseOtherTabs(),
			Disabled: len(otherIDs) == 0,
			Do:       func() { w.closeTabs(otherIDs) },
		},
		menuEntry{
			Icon:     icons.ArrowRight,
			Label:    locales.ActionCloseTabsToRight(),
			Disabled: len(rightIDs) == 0,
			Do:       func() { w.closeTabs(rightIDs) },
		},
		menuEntry{
			Icon:     icons.Check,
			Label:    locales.ActionCloseSavedTabs(),
			Disabled: len(savedIDs) == 0,
			Do:       func() { w.closeTabs(savedIDs) },
		},
		menuEntry{
			Icon:     icons.Clear,
			Label:    locales.ActionCloseAllTabs(),
			Disabled: len(allIDs) == 0,
			Do:       func() { w.closeTabs(allIDs) },
		},
	)
	if w.splitOpen {
		entries = append(entries, menuEntry{
			Icon:  icons.Close,
			Label: splitLabelCloseGroup(),
			Do:    func() { w.closeGroup(gi) },
		})
	}
	moveIcon := icons.ArrowRight
	if gi == 1 {
		moveIcon = icons.ArrowLeft
	}
	entries = append(entries, menuEntry{Sep: true}, w.tabStickyMenuEntry(t))
	if t.preview {
		entries = append(entries, menuEntry{
			Icon:    icons.Check,
			Label:   locales.ActionKeepOpen(),
			Tooltip: locales.ActionKeepOpenHint(),
			Do: func() {
				if tab := w.tab(id); tab != nil {
					tab.preview = false
				}
			},
		})
	}
	entries = append(entries, menuEntry{Icon: icons.SplitEditor, Label: locales.ActionSplitEditor(), Sub: []menuEntry{
		{
			Icon:     icons.SplitEditor,
			Label:    splitLabelSplitRight(),
			Shortcut: w.shortcut("editor.split").Text,
			Disabled: !t.canSplit(),
			Do:       func() { w.splitTab(id) },
		},
		{
			Icon:     moveIcon,
			Label:    splitLabelMoveOtherGroup(),
			Disabled: !w.splitOpen && len(gt) <= 1,
			Do:       func() { w.moveTabToOtherGroup(id) },
		},
	}})
	if w.canReloadTab(t) {
		entries = append(entries, menuEntry{
			Icon:     icons.Refresh,
			Label:    actionName(actionFileReload),
			Shortcut: w.shortcut(actionFileReload).Text,
			Do: func() {
				if tab := w.tab(id); tab != nil {
					w.requestReloadTab(tab)
				}
			},
		})
	}
	if ref, ok := aiTabRef(t); ok {
		entries = append(entries, menuEntry{Sep: true}, w.aiRefsMenuEntry([]agents.Ref{ref}))
	}
	if file := t.file(); file != "" {
		reveal := menuEntry{
			Icon:     icons.Focus,
			Label:    locales.ActionRevealInFiles(),
			Disabled: w.ws == nil || !w.ws.Contains(file),
			Do:       func() { w.revealPath(file) },
		}
		copyLabel, openIn := locales.ActionCopyPath(), reveal
		if t.isRemoteTab() {
			copyLabel = locales.ActionCopyRemotePath()
		} else {
			openIn = menuEntry{Icon: icons.ExternalLink, Label: locales.MenuOpenIn(), Sub: []menuEntry{
				reveal,
				{
					Icon:  icons.FolderOpen,
					Label: w.revealLabel(),
					Do:    func() { mygo.Shell.ShowItemInFolder(file) },
				},
			}}
		}
		entries = append(entries,
			menuEntry{Sep: true},
			menuEntry{Icon: icons.Copy, Label: copyLabel, Sub: []menuEntry{
				{Label: locales.MenuPathAbsolute(), Do: func() { w.services.WriteClipboard(file) }},
				{Label: locales.MenuPathRelative(), Do: func() { w.services.WriteClipboard(w.relPath(file)) }},
			}},
			openIn,
		)
	}
	if hist, ok := w.gitHistoryEntry(t); ok {
		open := hist.Do
		hist.Do = func() {
			if w.tab(id) == nil {
				return
			}
			w.activate(id, true)
			if open != nil {
				open()
			}
		}
		entries = append(entries, menuEntry{Sep: true}, hist)
	}
	return entries
}

// welcomeTab is the tab of the welcome page, while no file is open.
func welcomeTab(c *ui.Context, p *theme.Palette) {
	t := ui.Row(c).Height(theme.TabHeight).Padding(0, theme.Space10).Gap(theme.Space6).
		Radius(theme.RadiusM).Border(theme.Hairline, p.Line).Background(p.Base).Role(ui.RoleTab).
		Label(locales.TabWelcome())
	theme.ShadowTab.On(t, p)
	t.Children(func() {
		ui.Image(c, icons.Logo).Size(theme.TabIconSize, theme.TabIconSize).Shrink(0)
		ui.Text(c, locales.TabWelcome()).FontSize(theme.FontUI).TextColor(p.Text).SingleLine()
	})
}

// tabStyle holds the resolved visual presentation of a tab title and icon.
type tabStyle struct {
	textColor     ui.Color
	errorCount    int
	bold          bool
	dimIcon       bool
	strikethrough bool
}

// resolveTabStyle computes a tab's text color, weight, icon dimming, and
// strikethrough with clear, non-conflicting precedence (lowest to highest):
//  1. Default text: p.Text2 when inactive, p.Text + semibold when active.
//  2. Git-ignored (ignored && kind == markNone): muted text (p.TreeIgnored())
//     and dimmed file icon; active tabs keep semibold weight.
//  3. Git status (kind != markNone): overrides ignored; text takes
//     markColor(p, kind) matching the file tree sidebar, and icons stay full
//     opacity.
//  4. Deleted on disk (deleted): p.Deleted + strikethrough with full-opacity
//     icon, regardless of Git repository status.
func resolveTabStyle(p *theme.Palette, kind markKind, ignored, active, deleted bool) tabStyle {
	st := tabStyle{textColor: p.Text2}
	if active {
		st.textColor = p.Text
		st.bold = true
	}
	if ignored && kind == markNone {
		st.textColor = p.TreeIgnored()
		st.dimIcon = true
	}
	if kind != markNone {
		st.textColor = markColor(p, kind)
		st.dimIcon = false
	}
	if deleted {
		st.textColor = p.Deleted
		st.dimIcon = false
		st.strikethrough = true
	}
	return st
}

// tabStatusPath returns the filesystem path whose Git and ignore status should
// style tab t, or "" for non-file tabs, untitled drafts, and tabs whose
// local/remote environment does not match the active Git state.
func (w *Workbench) tabStatusPath(t *docTab) string {
	if t == nil || t.path == "" || t.isUntitled() {
		return ""
	}
	switch t.kind {
	case kindSettings, kindSnippets, kindDiff, kindMerge, kindRevision, kindSelectionHistory:
		return ""
	}
	if w.isRemote() != t.isRemoteTab() {
		return ""
	}
	return t.path
}

// tabVisualStyle resolves the title and file-icon style of tab t for palette p.
func (w *Workbench) tabVisualStyle(p *theme.Palette, t *docTab, active bool) tabStyle {
	var kind markKind
	var ignored bool
	filePath := w.tabStatusPath(t)
	if filePath != "" {
		kind = w.git.treeFileMark(filePath).kind
		ignored = w.git.treeIsIgnored(filePath)
	}
	style := resolveTabStyle(p, kind, ignored, active, t != nil && t.deleted)
	if !style.strikethrough {
		style.errorCount = w.fileErrorCount(filePath)
		if style.errorCount > 0 {
			style.textColor = p.Deleted
		}
	}
	return style
}

// tabButton is the capsule tab of t: its file's icon and name colored by Git
// and ignore state to match the file tree sidebar, italic while it previews,
// red and struck through once the file is deleted on disk, and the dot of
// unsaved changes, which turns into the close button under the pointer.
func (w *Workbench) tabButton(c *ui.Context, p *theme.Palette, t *docTab, gi, activeID int) {
	on := t.id == activeID
	gu := &w.tabGroup[gi]
	name := t.name()
	group := ui.Row(c).Height(theme.TabHeight).MinWidth(theme.TabMinWidth).Shrink(0).Role(ui.RoleGroup)
	group.Children(func() { w.tabContents(c, p, t, group, gu, name, on) })
}

func (w *Workbench) tabContents(c *ui.Context, p *theme.Palette, t *docTab, group ui.Element, gu *tabGroupUI, name string, on bool) {
	b := ui.ButtonBase(c.Key("tab-select")).Height(theme.TabHeight).Grow(1).
		Padding(0, theme.Space5, 0, theme.Space10).Gap(theme.Space6).Radius(theme.RadiusM).
		Border(theme.Hairline, ui.Transparent).Role(ui.RoleTab).Label(name).Cursor(ui.CursorPointer).
		Bind(&t.tabHandle)
	b.OnShortcut(0, ui.KeyLeft, func() { w.focusAdjacentTab(c, t, -1) })
	b.OnShortcut(0, ui.KeyRight, func() { w.focusAdjacentTab(c, t, 1) })
	if !w.set.WorkbenchTabsWrap && gu.tabRevealID != 0 && gu.tabRevealID == t.id {
		b.ScrollIntoView()
		gu.tabRevealID = 0
	}
	var tip string
	switch t.kind {
	case kindSettings, kindSnippets, kindRevision, kindSelectionHistory:
		tip = name
	case kindMerge:
		tip = w.relPath(t.merge.file)
	case kindDiff:
		if t.diff.mode == diffCompare {
			tip = name
		} else {
			tip = w.relPath(t.diff.file)
		}
	default:
		if t.path == "" {
			tip = name
		} else {
			tip = w.relPath(t.path)
		}
	}
	style := w.tabVisualStyle(p, t, on)
	if style.errorCount > 0 {
		tip += " · " + locales.StatusErrors(style.errorCount)
		if on {
			style.textColor = p.AccentText
		}
	}
	attachTooltip(c, p, b, tip, TooltipAuto)
	b.Selected(on).Background(ui.Transparent)
	if on {
		b.BorderColor(p.Line)
	}
	switch {
	case t.deleted && t.dirty():
		b.Description(locales.TabUnsavedDeleted())
	case t.deleted:
		b.Description(locales.BannerDeletedOnDisk())
	case t.dirty():
		b.Description(locales.TabUnsaved())
	case t.sticky:
		b.Description(locales.TabPinned())
	}
	hovered := group.Hovered() || b.Hovered()
	// The close button, or a pinned tab's pin, always shows; an unsaved tab
	// shows its dot instead until it is hovered or focused.
	showClose := hovered || group.FocusWithin() || !t.dirty()
	if hovered {
		b.Background(p.Hover)
	}
	// Tabs reorder by dragging within their group; pinned tabs stay ahead
	// of the others (reorderTab).
	tabID := t.id
	// The drop target is the whole tab, group, so that a drop on its pin or
	// close button, which overlay b, still lands on it.
	b.Drag(tabDrag{id: tabID})
	if d, ok := ui.DragOver[tabDrag](group); ok && d.id != tabID && w.tab(d.id) != nil && w.tab(d.id).group == t.group {
		b.BorderColor(p.Accent)
	}
	if d, ok := ui.Drop[tabDrag](group); ok {
		w.moveTabOnto(d.id, tabID)
	}
	iconColor := p.Text2
	if on {
		iconColor = p.AccentText
	}
	b.Children(func() {
		switch t.kind {
		case kindSettings:
			ui.Icon(c, icons.Settings).FontSize(theme.TabIconSize).TextColor(iconColor).Shrink(0)
		case kindSnippets:
			ui.Icon(c, icons.KindSnippet).FontSize(theme.TabIconSize).TextColor(iconColor).Shrink(0)
		case kindDiff, kindMerge:
			ui.Icon(c, icons.Diff).FontSize(theme.TabIconSize).TextColor(iconColor).Shrink(0)
		default:
			iconName := name
			if t.isUntitled() {
				iconName = ""
			}
			img := ui.Image(c, w.fileIcons(p).File(iconName)).Size(theme.TabIconSize, theme.TabIconSize).TextColor(iconColor).Shrink(0)
			if style.dimIcon {
				img.Opacity(theme.TreeIgnoredIconAlpha)
			}
		}
		title := ui.Text(c, name).FontSize(theme.FontUI).TextColor(style.textColor).SingleLine().
			MaxWidth(theme.TabTitleMax)
		if style.bold {
			title.FontWeight(theme.WeightSemibold)
		}
		if t.preview {
			title.Italic()
		}
		if style.strikethrough {
			title.Strikethrough()
		}
		if on && style.errorCount > 0 {
			fileErrorIndicator(c, p, style.errorCount)
		}
		slot := ui.Row(c).Size(theme.TabCloseSize, theme.TabCloseSize).Shrink(0).Center().PassThrough()
		if !showClose {
			slot.Children(func() {
				ui.Box(c).Size(theme.DotSize, theme.DotSize).Radius(theme.RadiusFull).Background(p.Accent)
			})
		}
	})
	switch {
	case showClose && t.sticky:
		// The pin lights in the accent; under the pointer it turns into
		// the unpin it does.
		pin := IconButton{Icon: icons.Pin, Label: locales.ActionUnpinTab(), Keys: w.shortcut(actionTabPin), Size: Compact, On: !hovered}
		if hovered {
			pin.Icon = icons.PinOff
		}
		pin.Build(c.Key("pin-" + strconv.Itoa(t.id))).Absolute().Right(theme.Space5).
			Top(theme.TabCloseOffset).OnClick(func() { w.setTabSticky(w.tab(tabID), false) })
	case showClose:
		IconButton{Icon: icons.Close, Label: locales.ActionCloseTab(), Keys: w.shortcut("tab.close"), Size: Compact}.
			Build(c.Key("close-" + strconv.Itoa(t.id))).Absolute().Right(theme.Space5).
			Top(theme.TabCloseOffset).OnClick(func() { w.closeTabs([]int{tabID}) })
	}
	w.contextMenu(b, func() []menuEntry { return w.tabContextMenuEntries(tabID) })
	if btn, ok := b.PressedButton(); ok && btn == 2 {
		// The middle click leaves pinned tabs open.
		if !t.sticky {
			w.closeTabs([]int{t.id})
		}
		return
	}
	if b.DoubleClicked() {
		t.preview = false
	}
	if b.Clicked() {
		w.activate(t.id, true)
	}
}

func (w *Workbench) focusAdjacentTab(c *ui.Context, current *docTab, step int) {
	tabs := w.groupTabs(current.group)
	if i := slices.Index(tabs, current); i >= 0 {
		next := tabs[(i+step+len(tabs))%len(tabs)]
		next.tabHandle.Focus(c)
		w.tabGroup[current.group].tabRevealID = next.id
	}
}

// withKeys is a tooltip naming a control and the keys of its action.
func (w *Workbench) withKeys(label, action string) string {
	if s := w.shortcut(action); !s.IsZero() {
		return locales.TooltipWithShortcut(label, s.Text)
	}
	return label
}
