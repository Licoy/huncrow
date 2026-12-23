package app

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/idemcp"
	"github.com/Licoy/huncrow/locales"
)

// aiCurrentEditorTab returns the active tab of the currently active editor group.
func (w *Workbench) aiCurrentEditorTab() *docTab {
	return w.activeTabIn(w.activeGroup)
}

// aiEditorRefWithOptions extracts a RefSelection (when tab has a non-empty
// selection) or RefFile for a named text editor tab. When includeText is false,
// selected text is omitted so per-frame UI rendering avoids slicing the buffer.
// When implicit is true and there is no selection, StartLine records the
// 1-based primary caret line.
func aiEditorRefWithOptions(t *docTab, includeText, implicit bool) (agents.Ref, bool) {
	if t == nil || t.kind != kindText || t.path == "" || t.isUntitled() || t.st == nil || t.st.Buffer == nil {
		return agents.Ref{}, false
	}
	buf := t.st.Buffer
	var parts []string
	minLine := buf.LineCount()
	maxLine := 0
	hasSel := false
	for _, sel := range t.st.Selections() {
		if sel.Anchor == sel.Head {
			continue
		}
		startOff, endOff := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
		lo, hi := buf.Pos(startOff), buf.Pos(endOff)
		endLine := hi.Line + 1
		if hi.Col == 0 && hi.Line > lo.Line {
			endLine--
		}
		minLine = min(minLine, lo.Line+1)
		maxLine = max(maxLine, endLine)
		if includeText {
			parts = append(parts, buf.Slice(startOff, endOff))
		}
		hasSel = true
	}
	cleanPath := filepath.Clean(t.path)
	if hasSel {
		if maxLine < minLine {
			maxLine = minLine
		}
		var text string
		if includeText {
			text = strings.Join(parts, "\n")
		}
		return agents.Ref{
			Kind:      agents.RefSelection,
			Path:      cleanPath,
			StartLine: minLine,
			EndLine:   maxLine,
			Text:      text,
			Implicit:  implicit,
		}, true
	}
	ref := agents.Ref{
		Kind:     agents.RefFile,
		Path:     cleanPath,
		Implicit: implicit,
	}
	if implicit {
		ref.StartLine = max(1, t.st.CursorPos().Line+1)
	}
	return ref, true
}

// aiExplicitRefsCover reports whether refs already contain an explicit
// reference covering the same file or selection line range as implicit.
func aiExplicitRefsCover(refs []agents.Ref, implicit agents.Ref) bool {
	for _, ref := range refs {
		if sameAIRef(ref, implicit) {
			return true
		}
	}
	return false
}

// aiEditorContextUsesTools reports whether the current workspace provides
// live editor context to agents via the built-in IDE MCP tools rather than
// attaching implicit <ide_context> prompt blocks on every message.
func (w *Workbench) aiEditorContextUsesTools() bool {
	return w.ws != nil && !w.isRemote() && !w.ai.chat.isProvider()
}

// aiComposerContextStatus describes the editor context indicator shown in the
// composer strip. When HasRef is true, Ref identifies the active text file or
// selection (clickable to pin as an explicit reference); OpenTabs is the count
// of workspace file tabs exposed to IDE tools.
type aiComposerContextStatus struct {
	Ref      agents.Ref
	HasRef   bool
	OpenTabs int
	Excluded bool
}

// aiComposerContext returns the composer's live editor context status and
// whether a context chip should be displayed.
func (w *Workbench) aiComposerContext() (aiComposerContextStatus, bool) {
	if !w.set.AIIncludeEditorContext || !w.aiCanConnect() {
		return aiComposerContextStatus{}, false
	}
	excluded := w.ai.chat != nil && w.ai.chat.excludeEditorContext
	openCount := 0
	if w.aiEditorContextUsesTools() {
		openCount = w.aiWorkspaceOpenTabCount()
	}
	ref, hasRef := aiEditorRefWithOptions(w.aiCurrentEditorTab(), false, true)
	if hasRef && (w.aiEditorContextUsesTools() || w.ai.chat.isProvider()) {
		root := w.aiRootPath()
		style := w.pathStyle()
		cleanRoot := ""
		if root != "" {
			cleanRoot = style.Clean(root)
		}
		if _, _, ok := aiTabWorkspaceEntry(w.aiCurrentEditorTab(), cleanRoot, style); !ok {
			hasRef = false
			ref = agents.Ref{}
		}
	}
	if hasRef && aiExplicitRefsCover(w.ai.refs, ref) {
		hasRef = false
		ref = agents.Ref{}
	}
	if !hasRef && openCount == 0 {
		return aiComposerContextStatus{}, false
	}
	return aiComposerContextStatus{
		Ref:      ref,
		HasRef:   hasRef,
		OpenTabs: openCount,
		Excluded: excluded,
	}, true
}

// aiComposerImplicitContext returns the lightweight implicit editor context
// to show in the composer and whether the current session excludes sending it.
func (w *Workbench) aiComposerImplicitContext() (ref agents.Ref, excluded bool, ok bool) {
	st, ok := w.aiComposerContext()
	if !ok || !st.HasRef {
		return agents.Ref{}, false, false
	}
	return st.Ref, st.Excluded, true
}

// aiSendImplicitRef constructs the full implicit editor context ref to attach
// when sending from the composer. Local ACP agents use IDE MCP tools, while
// API providers and remote agents receive prompt context.
func (w *Workbench) aiSendImplicitRef(chat *aiChatSession, explicitRefs []agents.Ref) (agents.Ref, bool) {
	if !w.set.AIIncludeEditorContext || !w.aiCanConnect() {
		return agents.Ref{}, false
	}
	if w.aiEditorContextUsesTools() {
		return agents.Ref{}, false
	}
	if chat != nil && chat.excludeEditorContext {
		return agents.Ref{}, false
	}
	if chat.isProvider() {
		if _, _, ok := aiTabWorkspaceEntry(w.aiCurrentEditorTab(), w.aiRootPath(), w.pathStyle()); !ok {
			return agents.Ref{}, false
		}
	}
	ref, ok := aiEditorRefWithOptions(w.aiCurrentEditorTab(), true, true)
	if !ok || aiExplicitRefsCover(explicitRefs, ref) {
		return agents.Ref{}, false
	}
	return ref, true
}

// aiEditorContextSnapshot builds a point-in-time read-only snapshot of the
// active editor and open workspace tabs for Huncrow's IDE MCP server.
// Must run on the main UI thread.
func (w *Workbench) aiEditorContextSnapshot(chatID agents.ChatID) idemcp.Snapshot {
	if !w.set.AIIncludeEditorContext || !w.aiCanConnect() {
		return idemcp.Snapshot{Available: false, Reason: idemcp.ReasonDisabledInSettings}
	}
	// A conversation in the background still reads the editor, under its own
	// choice to share it. One connecting does not know its ID yet.
	chat := w.ai.chat
	if chatID != "" {
		if known := w.ai.find(chatID); known != nil {
			chat = known
		} else if chat != nil && chat.info.ID != "" {
			return idemcp.Snapshot{Available: false, Reason: idemcp.ReasonInactiveChat}
		}
	}
	if chat != nil && chat.excludeEditorContext {
		return idemcp.Snapshot{Available: false, Reason: idemcp.ReasonDisabledForSession}
	}

	root := w.aiRootPath()
	style := w.pathStyle()
	cleanRoot := ""
	if root != "" {
		cleanRoot = style.Clean(root)
	}

	cur := w.aiCurrentEditorTab()
	snap := idemcp.Snapshot{
		Available:     true,
		WorkspaceRoot: cleanRoot,
		ActiveGroup:   w.activeGroup,
	}

	if cur != nil {
		if path, kind, ok := aiTabWorkspaceEntry(cur, cleanRoot, style); ok {
			snap.ActiveEditor = buildIDEMCPActiveEditor(cur, path, kind, cleanRoot)
		}
	}

	tabs := make([]idemcp.OpenTab, 0, len(w.tabs))
	for _, t := range w.tabs {
		path, kind, ok := aiTabWorkspaceEntry(t, cleanRoot, style)
		if !ok {
			continue
		}
		entry := idemcp.OpenTab{
			Path:            path,
			RelativePath:    aiRelDisplayPath(path, cleanRoot),
			Kind:            kind,
			Group:           t.group,
			IsActive:        t == cur,
			IsActiveInGroup: w.activeTabIDIn(t.group) == t.id,
			IsDirty:         aiTabSafeDirty(t),
			IsPreview:       t.preview,
		}
		if t.kind == kindText && t.st != nil && t.st.Buffer != nil {
			entry.CursorLine = max(1, t.st.CursorPos().Line+1)
			entry.HasSelection = aiTabHasSelection(t)
		}
		tabs = append(tabs, entry)
	}
	snap.OpenTabs = tabs
	return snap
}

func (w *Workbench) aiWorkspaceOpenTabCount() int {
	root := w.aiRootPath()
	if root == "" {
		return 0
	}
	style := w.pathStyle()
	cleanRoot := style.Clean(root)
	count := 0
	for _, t := range w.tabs {
		if _, _, ok := aiTabWorkspaceEntry(t, cleanRoot, style); ok {
			count++
		}
	}
	return count
}

func aiTabWorkspaceEntry(t *docTab, cleanRoot string, style fsutil.PathStyle) (cleanPath, kind string, ok bool) {
	if t == nil || t.isUntitled() || t.access != workspaceDocument || cleanRoot == "" {
		return "", "", false
	}
	var raw string
	switch t.kind {
	case kindSettings, kindSnippets, kindRevision, kindSelectionHistory, kindLoading, kindFailed:
		return "", "", false
	case kindText:
		if t.st == nil || t.st.Buffer == nil {
			return "", "", false
		}
		raw, kind = t.path, "text"
	case kindDiff:
		if t.diff != nil && t.diff.file != "" {
			raw = t.diff.file
		} else {
			raw = t.path
		}
		kind = "diff"
	case kindMerge:
		if t.merge != nil && t.merge.file != "" {
			raw = t.merge.file
		} else {
			raw = t.path
		}
		kind = "merge"
	case kindImage:
		raw, kind = t.path, "image"
	case kindVideo:
		raw, kind = t.path, "video"
	case kindAudio:
		raw, kind = t.path, "audio"
	case kindBinary:
		raw, kind = t.path, "binary"
	case kindTooLarge:
		raw, kind = t.path, "too_large"
	default:
		return "", "", false
	}
	if raw == "" {
		return "", "", false
	}
	cleanPath = style.Clean(raw)
	if style.Within(cleanRoot, cleanPath) {
		return cleanPath, kind, true
	}
	if !style.IsPOSIX() {
		if resolved, within := aiResolvePathWithin(cleanRoot, cleanPath); within {
			return resolved, kind, true
		}
	}
	return "", "", false
}

// aiResolvePathWithin checks symlink containment for local workspace paths
// (for example /var vs /private/var on macOS) and returns the canonicalized
// path when it lies within cleanRoot.
func aiResolvePathWithin(cleanRoot, cleanPath string) (string, bool) {
	within, err := fsutil.Within(cleanRoot, cleanPath)
	if err != nil || !within {
		return "", false
	}
	// Resolve the deepest existing ancestor so relativePath matches cleanRoot.
	cur := cleanPath
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved), true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cleanPath, true
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func aiTabSafeDirty(t *docTab) bool {
	if t == nil {
		return false
	}
	if t.kind == kindText && (t.st == nil || t.st.Buffer == nil) {
		return t.metaDirty || t.recovered
	}
	return t.dirty()
}

func aiTabHasSelection(t *docTab) bool {
	if t == nil || t.kind != kindText || t.st == nil || t.st.Buffer == nil {
		return false
	}
	for _, sel := range t.st.Selections() {
		if sel.Anchor != sel.Head {
			return true
		}
	}
	return false
}

func buildIDEMCPActiveEditor(t *docTab, cleanPath, kind, cleanRoot string) *idemcp.ActiveEditor {
	ae := &idemcp.ActiveEditor{
		Path:         cleanPath,
		RelativePath: aiRelDisplayPath(cleanPath, cleanRoot),
		Kind:         kind,
		Group:        t.group,
		IsDirty:      aiTabSafeDirty(t),
		IsPreview:    t.preview,
	}
	if t.kind != kindText || t.st == nil || t.st.Buffer == nil {
		return ae
	}
	buf := t.st.Buffer
	ae.IsReadOnly = t.st.ReadOnly
	ae.LineCount = buf.LineCount()
	pos := t.st.CursorPos()
	ae.Cursor = &idemcp.CursorPos{
		Line:   max(1, pos.Line+1),
		Column: max(1, pos.Col+1),
	}

	var selections []idemcp.Selection
	totalBytes := 0
	for _, sel := range t.st.Selections() {
		if sel.Anchor == sel.Head {
			continue
		}
		startOff, endOff := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
		lo, hi := buf.Pos(startOff), buf.Pos(endOff)
		byteLen := endOff - startOff
		totalBytes += byteLen
		item := idemcp.Selection{
			StartLine:   max(1, lo.Line+1),
			StartColumn: max(1, lo.Col+1),
			EndLine:     max(1, hi.Line+1),
			EndColumn:   max(1, hi.Col+1),
			ByteLength:  byteLen,
		}
		if totalBytes <= idemcp.MaxSelectionBytes {
			item.Text = buf.Slice(startOff, endOff)
		} else {
			item.Truncated = true
		}
		selections = append(selections, item)
	}
	if totalBytes > idemcp.MaxSelectionBytes {
		for i := range selections {
			selections[i].Text = ""
			selections[i].Truncated = true
		}
	}
	ae.Selections = selections
	return ae
}

// aiToggleSessionEditorContext toggles whether the current conversation session
// skips attaching the implicit editor context on send, without touching settings.
func (w *Workbench) aiToggleSessionEditorContext() {
	if w.ai.chat == nil {
		return
	}
	w.ai.chat.excludeEditorContext = !w.ai.chat.excludeEditorContext
}

// aiPinImplicitEditorContext promotes the current editor context into an
// explicit reference in the composer so switching tabs no longer changes it.
func (w *Workbench) aiPinImplicitEditorContext() {
	if !w.set.AIIncludeEditorContext || !w.aiCanConnect() {
		return
	}
	ref, ok := aiEditorRef(w.aiCurrentEditorTab())
	if !ok {
		return
	}
	w.aiAddRefs(ref)
}

func aiPathBase(path string) string {
	base := filepath.Base(path)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return path
	}
	return base
}

func aiRelDisplayPath(path, root string) string {
	if path != "" && root != "" {
		if rel, err := filepath.Rel(root, path); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return path
}

func aiLineRangeNumbers(startLine, endLine int) string {
	if startLine <= 0 {
		return ""
	}
	if endLine > startLine {
		return strconv.Itoa(startLine) + "-" + strconv.Itoa(endLine)
	}
	return strconv.Itoa(startLine)
}

func aiSelectionChipName(base string, startLine, endLine int) string {
	if rng := aiLineRangeNumbers(startLine, endLine); rng != "" {
		return base + ":" + rng
	}
	return base
}

func aiRefFileURI(ref agents.Ref) string {
	if ref.Path == "" {
		return ""
	}
	uri := acp.ResourceLinkBlock(ref.Path).URI
	if uri == "" || ref.StartLine <= 0 {
		return uri
	}
	uri += "#L" + strconv.Itoa(ref.StartLine)
	if ref.Kind == agents.RefSelection && ref.EndLine > ref.StartLine {
		uri += ":" + strconv.Itoa(ref.EndLine)
	}
	return uri
}

func aiMoreTabsSuffix(extra int) string {
	if extra <= 0 {
		return ""
	}
	if extra == 1 {
		return locales.AiContextMoreTabsOne()
	}
	return locales.AiContextMoreTabs(extra)
}

func aiOpenTabsLabel(count int) string {
	if count == 1 {
		return locales.AiContextOpenTabsOne()
	}
	return locales.AiContextOpenTabsLabel(count)
}

func (w *Workbench) aiComposerContextItem(st aiComposerContextStatus, root string) aiAttachItem {
	if !st.HasRef {
		tip := locales.AiContextOpenTabsTip(st.OpenTabs)
		if st.Excluded {
			tip = locales.AiContextOpenTabsExcludedTip(st.OpenTabs)
		}
		it := aiAttachItem{
			Key:     "implicit-tabs",
			Name:    aiOpenTabsLabel(st.OpenTabs),
			Icon:    icons.OpenFile,
			Badge:   locales.AiContextAutoBadge(),
			Muted:   st.Excluded,
			Tooltip: tip,
		}
		it.Action = w.aiSessionEditorContextAction(st.Excluded)
		return it
	}
	it := w.aiImplicitComposerItem(st.Ref, st.Excluded, root)
	if extra := st.OpenTabs - 1; extra > 0 {
		suffix := aiMoreTabsSuffix(extra)
		if st.Ref.Kind == agents.RefFile && st.Ref.StartLine > 0 {
			it.Subtitle = aiLineRangeText(st.Ref.StartLine, 0) + " · " + suffix
		} else {
			it.Subtitle = suffix
		}
	}
	return it
}

func (w *Workbench) aiSessionEditorContextAction(excluded bool) *aiAttachAction {
	if excluded {
		return &aiAttachAction{
			Icon:    icons.EyeOff,
			Label:   locales.AiContextIncludeSession(),
			Quiet:   true,
			OnClick: w.aiToggleSessionEditorContext,
		}
	}
	return &aiAttachAction{
		Icon:    icons.Eye,
		Label:   locales.AiContextExcludeSession(),
		OnClick: w.aiToggleSessionEditorContext,
	}
}

func (w *Workbench) aiImplicitComposerItem(ref agents.Ref, excluded bool, root string) aiAttachItem {
	base := aiPathBase(ref.Path)
	relDir := aiRelParentDir(ref.Path, root)
	relDisplay := aiRelDisplayPath(ref.Path, root)

	it := aiAttachItem{
		Key:     "implicit",
		Badge:   locales.AiContextAutoBadge(),
		Muted:   excluded,
		OnClick: w.aiPinImplicitEditorContext,
	}
	if ref.Kind == agents.RefSelection {
		rng := aiLineRangeNumbers(ref.StartLine, ref.EndLine)
		it.Name = aiSelectionChipName(base, ref.StartLine, ref.EndLine)
		it.Subtitle = relDir
		it.Icon = icons.CodeFile
		if rng != "" {
			relDisplay += ":" + rng
		}
		if excluded {
			it.Tooltip = locales.AiContextExcludedTip(relDisplay)
		} else {
			it.Tooltip = locales.AiContextSelectionTip(relDisplay)
		}
	} else {
		it.Name = base
		it.FileIconName = base
		if ref.StartLine > 0 {
			it.Subtitle = aiLineRangeText(ref.StartLine, 0)
			if relDir != "" {
				it.Subtitle += " · " + relDir
			}
			relDisplay += ":" + strconv.Itoa(ref.StartLine)
		} else {
			it.Subtitle = relDir
		}
		if excluded {
			it.Tooltip = locales.AiContextExcludedTip(relDisplay)
		} else {
			it.Tooltip = locales.AiContextFileTip(relDisplay)
		}
	}
	if w.ai.chat.isProvider() && !excluded {
		it.Tooltip = locales.AiChatProviderContextTip(relDisplay)
	}
	it.Tooltip += "\n" + locales.AiContextPinTip()
	it.Action = w.aiSessionEditorContextAction(excluded)
	return it
}

// aiAttachItemForContextRef converts a parsed <ide_context> reference from a
// user transcript entry into a clickable attachment chip.
func aiAttachItemForContextRef(ref agents.Ref, root string) (aiAttachItem, bool) {
	if ref.Path == "" {
		return aiAttachItem{}, false
	}
	base := aiPathBase(ref.Path)
	relDir := aiRelParentDir(ref.Path, root)
	relDisplay := aiRelDisplayPath(ref.Path, root)
	badge := ""
	if ref.Implicit {
		badge = locales.AiContextAutoBadge()
	}
	uri := aiRefFileURI(ref)

	switch ref.Kind {
	case agents.RefSelection:
		tip := relDisplay
		if rng := aiLineRangeNumbers(ref.StartLine, ref.EndLine); rng != "" {
			tip += ":" + rng
		}
		return aiAttachItem{
			Name:     aiSelectionChipName(base, ref.StartLine, ref.EndLine),
			Subtitle: relDir,
			Tooltip:  tip,
			Icon:     icons.CodeFile,
			URI:      uri,
			Badge:    badge,
		}, true
	case agents.RefFile:
		sub := relDir
		tip := relDisplay
		if ref.StartLine > 0 {
			sub = aiLineRangeText(ref.StartLine, 0)
			if relDir != "" {
				sub += " · " + relDir
			}
			tip += ":" + strconv.Itoa(ref.StartLine)
		} else if sub == "" {
			if ext := strings.TrimPrefix(filepath.Ext(base), "."); ext != "" {
				sub = strings.ToUpper(ext)
			}
		}
		return aiAttachItem{
			Name:         base,
			Subtitle:     sub,
			Tooltip:      tip,
			FileIconName: base,
			URI:          uri,
			Badge:        badge,
		}, true
	case agents.RefDiff:
		sub := locales.AiContextDiff()
		if relDir != "" {
			sub += " · " + relDir
		}
		return aiAttachItem{
			Name:     base,
			Subtitle: sub,
			Tooltip:  relDisplay,
			Icon:     icons.Diff,
			URI:      uri,
		}, true
	default:
		return aiAttachItem{}, false
	}
}
