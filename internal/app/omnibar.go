package app

import (
	"cmp"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/outline"
	"github.com/Licoy/huncrow/internal/search"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// The prefixes of the omnibar's modes; without one it finds files.
const (
	prefixCommands = ">"
	prefixSymbols  = "@"
	prefixLine     = ":"
	prefixSearch   = "#"
	prefixHelp     = "?"
)

// Limits of the omnibar's lists.
const (
	omniFileLimit       = 60
	omniRecentLimit     = 8
	maxOmniSymbolIndent = 6
)

// omniPicker is a list of choices a command opened in the omnibar.
type omniPicker int

const (
	pickNone omniPicker = iota
	pickTheme
	pickLocale
	pickProject
	pickRecentFile
	pickWSL
	pickSSH
	pickFormatter
	pickPythonEnv
)

// omniState is the omnibar: open over its entry, the text typed, and the
// rows it shows for it.
type omniState struct {
	open  bool
	text  string
	input ui.Handle
	// placed tells that the caret went to the end of the text given as
	// the omnibar opened; focusInput requests focus on the text input even
	// when the omnibar was already open; filesMode lists workspace files on
	// an empty query after choosing the "Go to File" help item.
	placed     bool
	focusInput bool
	filesMode  bool
	picker     omniPicker
	sel        int
	list       ui.ListState
	items      []omniItem
	// formatChoices captures the tab and formatter identities when the picker opens.
	formatChoices []omniItem
	// built is the text and picker the items were made for; gen orders
	// the lookups of files in the background.
	built string
	stale bool
	gen   uint64
}

// omniItem is a row of the omnibar.
type omniItem struct {
	title string
	// hl and dhl are the byte offsets in title and detail of the
	// characters the text typed matched.
	hl     []int
	detail string
	dhl    []int
	// file is the name of the file the row opens, for its icon; icon the
	// icon of other rows; hasKind/kind color a symbol row via
	// outlineKindColor; indent indents nested symbol rows; prefix the prefix
	// a row of the help shows.
	file    string
	icon    *ui.SVG
	hasKind bool
	kind    outline.Kind
	indent  int
	loading bool
	tooltip string
	prefix  string
	help    bool
	keys    string
	// on marks the choice in effect, as the theme or enclosing symbol;
	// disabled a row that only tells something.
	on, disabled bool
	// run does what the row does; split asks for the side of the editor.
	run func(split bool)
}

// openOmni opens the omnibar with text, the prefix of a mode.
func (w *Workbench) openOmni(text string) {
	w.closePopupMenu()
	w.branches.open = false
	w.repoPicker.open = false
	w.projects.open = false
	w.lsp.defPicker.open = false
	o := &w.omni
	o.open, o.text, o.placed, o.picker, o.sel = true, text, false, pickNone, 0
	o.formatChoices = nil
	o.filesMode = false
	o.focusInput = true
	o.stale = true
}

// openOmniFiles opens the omnibar in file-browsing mode, listing workspace
// files immediately before any query is typed.
func (w *Workbench) openOmniFiles() {
	w.openOmni("")
	w.omni.filesMode = true
}

// openPicker opens the omnibar on a list of choices.
func (w *Workbench) openPicker(p omniPicker) {
	w.openOmni("")
	w.omni.picker = p
}

func (w *Workbench) closeOmni() {
	if w.omni.picker == pickFormatter {
		w.omni.items, w.omni.formatChoices = nil, nil
	}
	w.omni.open = false
	w.omni.filesMode = false
	w.omni.focusInput = false
}

// omniIndexed follows the file index as it changes: the files the omnibar
// shows are found again.
func (w *Workbench) omniIndexed() {
	if w.omni.open {
		w.omni.stale = true
	}
}

// omniKey is what the omnibar's rows depend on.
func (o *omniState) key() string {
	files := "0"
	if o.filesMode {
		files = "1"
	}
	return strconv.Itoa(int(o.picker)) + "\x00" + files + "\x00" + o.text
}

// omniBuildKey returns the key that the omnibar's rows depend on, including
// active tab structure metadata while in "@" symbol mode.
func (w *Workbench) omniBuildKey() string {
	base := w.omni.key()
	if w.omni.picker != pickNone || !strings.HasPrefix(w.omni.text, prefixSymbols) {
		return base
	}
	t := w.activeTab()
	if t == nil {
		return base + "\x00nil"
	}
	if t.kind != kindText || t.st == nil || t.st.Buffer == nil {
		return base + "\x00tab:" + strconv.Itoa(t.id) + ":" + strconv.Itoa(int(t.kind))
	}
	snap := w.tabStructure(t)
	return base + "\x00tab:" + strconv.Itoa(t.id) + ":" + strconv.Itoa(int(t.kind)) + ":" +
		strconv.Itoa(int(t.mdMode)) + ":" + strconv.Itoa(int(snap.Source)) + ":" +
		strconv.Itoa(int(snap.Status)) + ":" + strconv.FormatBool(snap.Loading) + ":" +
		strconv.FormatUint(snap.Version, 10) + ":" + strconv.FormatUint(t.structure.treeVer, 10)
}

// refreshOmni makes the rows of the text typed, as it changes.
func (w *Workbench) refreshOmni() {
	o := &w.omni
	key := w.omniBuildKey()
	if !o.stale && o.built == key {
		return
	}
	o.stale, o.built = false, key
	o.gen++
	text := o.text
	var items []omniItem
	switch {
	case o.picker == pickFormatter:
		items := w.formatPickerItems(text)
		w.setOmniItemsAt(items, slices.IndexFunc(items, func(it omniItem) bool { return it.on }))
		return
	case o.picker == pickPythonEnv:
		o.filesMode = false
		items := w.pythonEnvPickerItems(text)
		w.setOmniItemsAt(items, slices.IndexFunc(items, func(it omniItem) bool { return it.on }))
		return
	case o.picker != pickNone:
		o.filesMode = false
		items = w.pickerItems(text)
	case strings.HasPrefix(text, prefixCommands):
		o.filesMode = false
		items = w.commandItems(strings.TrimSpace(text[len(prefixCommands):]))
	case strings.HasPrefix(text, prefixSymbols):
		o.filesMode = false
		items, sel := w.symbolItems(strings.TrimSpace(text[len(prefixSymbols):]))
		w.setOmniItemsAt(items, sel)
		return
	case strings.HasPrefix(text, prefixLine):
		o.filesMode = false
		items = w.lineItems(strings.TrimSpace(text[len(prefixLine):]))
	case strings.HasPrefix(text, prefixSearch):
		o.filesMode = false
		items = w.searchItems(strings.TrimSpace(text[len(prefixSearch):]))
	case strings.HasPrefix(text, prefixHelp):
		o.filesMode = false
		items = w.helpItems()
	case strings.TrimSpace(text) == "":
		if o.filesMode {
			w.findFiles("")
			return
		}
		items = append(w.recentItems(), w.helpItems()...)
	default:
		w.findFiles(strings.TrimSpace(text))
		return
	}
	w.setOmniItems(items)
}

func (w *Workbench) setOmniItems(items []omniItem) {
	w.setOmniItemsAt(items, 0)
}

func (w *Workbench) setOmniItemsAt(items []omniItem, sel int) {
	o := &w.omni
	o.items = items
	if sel >= 0 && sel < len(items) && !items[sel].disabled {
		o.sel = sel
		o.list.ScrollIntoView(o.sel)
		return
	}
	o.sel = 0
	for o.sel < len(items) && items[o.sel].disabled {
		o.sel++
	}
	if o.sel == len(items) {
		o.sel = 0
	}
	o.list.ScrollIntoView(o.sel)
}

// findFiles finds the files matching pattern in the index, in the
// background.
func (w *Workbench) findFiles(pattern string) {
	o := &w.omni
	switch {
	case w.ws == nil:
		if len(w.recentFiles) > 0 {
			w.setOmniItems(w.recentFilePickerItems(pattern))
			return
		}
		w.setOmniItems([]omniItem{{title: locales.OmniNoFolder(), icon: icons.FolderOpen, disabled: true}})
		return
	case w.index == nil || !w.index.ready:
		if w.index == nil {
			w.startIndex()
		}
		w.setOmniItems([]omniItem{{title: locales.OmniIndexing(), icon: icons.Recent, disabled: true}})
		return
	}
	fi, gen := w.index, o.gen
	apply := func(matches []search.FileMatch) {
		if gen != w.omni.gen || !w.omni.open {
			return
		}
		items := make([]omniItem, 0, len(matches))
		for _, m := range matches {
			items = append(items, w.fileItemForMatch(m))
		}
		if len(items) == 0 && fi.err == nil {
			items = append(items, omniItem{title: locales.OmniNoFiles(), icon: icons.Info, disabled: true})
		}
		w.setOmniItems(append(items, fileIndexNotices(fi)...))
	}
	if w.win == nil {
		apply(fi.find(pattern, omniFileLimit))
		return
	}
	go func() {
		matches := fi.find(pattern, omniFileLimit)
		w.update(func() { apply(matches) })
	}()
}

// fileIndexNotices are the omnibar's rows telling why fi may not hold
// every file of the folder.
func fileIndexNotices(fi *fileIndex) []omniItem {
	var rows []omniItem
	if fi.err != nil {
		rows = append(rows, omniItem{title: locales.OmniIndexFailed(fi.err.Error()), icon: icons.Warning, disabled: true})
	}
	if fi.truncated() {
		rows = append(rows, omniItem{title: locales.OmniIndexTruncated(fi.len()), icon: icons.Warning, disabled: true})
	}
	if count, _ := fi.skipped(); count > 0 {
		rows = append(rows, omniItem{title: locales.OmniIndexSkipped(count), icon: icons.Info, disabled: true})
	}
	return rows
}

// fileItemForMatch builds an omnibar file row from a search.FileMatch,
// honoring m.Root and m.Rel in multi-root workspaces.
func (w *Workbench) fileItemForMatch(m search.FileMatch) omniItem {
	abs := ""
	if m.Root != "" && m.Rel != "" {
		style := w.pathStyle()
		abs = style.Join(m.Root, style.FromSlash(m.Rel))
	} else {
		abs = w.resolveRelPath(m.Path)
	}
	return w.fileItemWithAbs(m.Path, abs, m.Positions)
}

// fileItem is the row of the file at rel, relative to the folder, with
// the characters at positions in rel matched.
func (w *Workbench) fileItem(rel string, positions []int) omniItem {
	return w.fileItemWithAbs(rel, w.resolveRelPath(rel), positions)
}

func (w *Workbench) fileItemWithAbs(rel, abs string, positions []int) omniItem {
	cut := strings.LastIndexByte(rel, '/') + 1
	it := omniItem{title: rel[cut:], file: rel[cut:]}
	if cut > 0 {
		it.detail = rel[:cut-1]
	}
	for _, p := range positions {
		if p >= cut {
			it.hl = append(it.hl, p-cut)
		} else {
			it.dhl = append(it.dhl, p)
		}
	}
	it.run = func(split bool) {
		if abs == "" {
			return
		}
		if split {
			w.openDocumentToSide(abs, true, workspaceDocument)
			return
		}
		w.openFile(abs, true)
	}
	return it
}

// resolveRelPath maps a workspace display-relative path (including
// "<folderLabel>/<rel>" in multi-root workspaces) back to an absolute path.
func (w *Workbench) resolveRelPath(rel string) string {
	if w.ws == nil || rel == "" {
		return ""
	}
	style := w.pathStyle()
	if style.IsAbs(rel) {
		return rel
	}
	if len(w.ws.Roots()) > 1 {
		labels := w.ws.DisambiguatedFolderLabels()
		if head, tail, ok := strings.Cut(rel, "/"); ok && tail != "" {
			for _, f := range w.ws.Folders() {
				if labels[f.Root] == head || f.Name == head {
					return style.Join(f.Root, style.FromSlash(tail))
				}
			}
		}
	}
	return filepath.Join(w.ws.Root(), filepath.FromSlash(rel))
}

// recentItems are the files opened lately, first the latest.
func (w *Workbench) recentItems() []omniItem {
	if w.ws == nil {
		var items []omniItem
		for _, entry := range w.recentFiles {
			if entry.Missing {
				continue
			}
			e := entry
			name := projectBaseName(e.Path)
			items = append(items, omniItem{
				title:  name,
				detail: formatParentPath(e.Path, w.opts.HomeDir),
				file:   name,
				run: func(split bool) {
					w.openRecentFile(e, split)
				},
			})
			if len(items) == omniRecentLimit {
				break
			}
		}
		return items
	}
	var items []omniItem
	for _, rel := range w.recent {
		if len(items) == omniRecentLimit {
			break
		}
		items = append(items, w.fileItem(rel, nil))
	}
	return items
}

// omniCommand is a command of the omnibar: an action of the keymap, or
// one of its own.
type omniCommand struct {
	name, action string
	detail       string
	run          func()
	disabled     bool
}

// omniCommands are the commands of the omnibar: every action of the
// keymap, and the choosers of the appearance and the language.
func (w *Workbench) omniCommands() []omniCommand {
	var cmds []omniCommand
	for _, a := range keymap.Actions() {
		if !w.supportsAction(a) || a == "git.submitPush" || a == "ai.send" || a == "ai.newline" || a == "ai.cancel" {
			continue
		}
		disabled, note := w.gitActionDisabled(a)
		switch a {
		case actionSnippetsInsert:
			disabled = !canInsertSnippetTab(w.activeTab())
		case actionSnippetsSurround:
			disabled = !tabHasNonEmptySelection(w.activeTab())
		case actionDiffEditSource:
			disabled = !w.canEditDiffSource(w.activeTab())
		case actionFileReload:
			disabled = !w.canReloadTab(w.activeTab())
		case actionTabReopenClosed:
			disabled = !w.canReopenClosedTab()
		case actionTabPin:
			disabled = w.activeTabIn(w.activeGroup) == nil
		case actionTreeRefresh:
			disabled = w.ws == nil
		case actionTreeRevealActive:
			disabled = w.activeTreeFile() == ""
		case actionTreeCopy:
			disabled = !w.canCopyTree()
		case actionTreePaste:
			disabled = !w.canPasteTree()
		case actionPythonRunFile:
			disabled = w.pythonRunDisabled(w.activeTab())
		case actionPythonSelectEnv:
			disabled = w.ws == nil
		case actionWorkspaceAddFolder:
			disabled = w.isRemote()
		case actionWorkspaceSaveAs:
			disabled = w.ws == nil || w.isRemote()
		case actionWorkspaceOpenConfig:
			disabled = w.ws == nil || w.ws.WorkspaceFile() == ""
		}
		cmds = append(cmds, omniCommand{name: actionName(a), action: a, detail: note, disabled: disabled, run: func() { w.run(a) }})
	}
	if w.ws != nil {
		cmds = append(cmds, omniCommand{name: w.closeWorkspaceLabel(), run: w.closeFolder})
	}
	if t := w.activeTab(); isMarkdownTab(t) {
		tab := t
		cmds = append(cmds,
			omniCommand{name: locales.CommandMarkdownPreview(), run: func() { w.setMarkdownMode(tab, mdModePreview) }},
			omniCommand{name: locales.CommandMarkdownSplit(), run: func() { w.setMarkdownMode(tab, mdModeSplit) }},
			omniCommand{name: locales.CommandMarkdownEdit(), run: func() { w.setMarkdownMode(tab, mdModeEdit) }},
			omniCommand{name: locales.CommandMarkdownWidthAuto(), run: func() { w.setMarkdownPreviewWidthMode(settings.MarkdownPreviewWidthAuto) }},
			omniCommand{name: locales.CommandMarkdownWidthFull(), run: func() { w.setMarkdownPreviewWidthMode(settings.MarkdownPreviewWidthFull) }},
			omniCommand{name: locales.CommandMarkdownWidthCustom(), run: func() { w.setMarkdownPreviewWidthMode(settings.MarkdownPreviewWidthCustom) }},
		)
	}
	if t := w.activeTab(); isSVGTab(t) {
		tab := t
		cmds = append(cmds,
			omniCommand{name: locales.CommandSvgPreview(), run: func() { w.setMarkdownMode(tab, mdModePreview) }},
			omniCommand{name: locales.CommandSvgSplit(), run: func() { w.setMarkdownMode(tab, mdModeSplit) }},
			omniCommand{name: locales.CommandSvgEdit(), run: func() { w.setMarkdownMode(tab, mdModeEdit) }},
		)
	}
	if t := w.activeTab(); isCSVTab(t) {
		tab := t
		cmds = append(cmds,
			omniCommand{name: locales.CommandCsvPreview(), run: func() { w.setMarkdownMode(tab, mdModePreview) }},
			omniCommand{name: locales.CommandCsvSplit(), run: func() { w.setMarkdownMode(tab, mdModeSplit) }},
			omniCommand{name: locales.CommandCsvEdit(), run: func() { w.setMarkdownMode(tab, mdModeEdit) }},
		)
	}
	if w.isWindows() {
		cmds = append(cmds,
			omniCommand{name: actionName(actionWSLOpenFolder), action: actionWSLOpenFolder, run: func() { w.run(actionWSLOpenFolder) }},
			omniCommand{name: actionName(actionWSLNewTerminal), action: actionWSLNewTerminal, run: func() { w.run(actionWSLNewTerminal) }},
		)
	}
	return append(cmds,
		omniCommand{name: actionName(actionCheckUpdates), action: actionCheckUpdates, run: func() { w.run(actionCheckUpdates) }, disabled: w.opts.Updates == nil},
		omniCommand{name: locales.CommandPickTheme(), run: func() { w.openPicker(pickTheme) }},
		omniCommand{name: locales.CommandPickLocale(), run: func() { w.openPicker(pickLocale) }},
		omniCommand{name: locales.ActionOpenSettingsJSON(), run: w.openSettings},
		omniCommand{name: locales.ActionOpenKeybindingsJSON(), run: w.openKeybindings},
	)
}

// commandItems are the commands matching query, the best first.
func (w *Workbench) commandItems(query string) []omniItem {
	type scored struct {
		it    omniItem
		score int
	}
	var found []scored
	for i, cmd := range w.omniCommands() {
		pos, score, ok := fuzzy(query, cmd.name)
		if !ok {
			continue
		}
		it := omniItem{title: cmd.name, hl: pos, detail: cmd.detail, disabled: cmd.disabled, run: func(bool) { cmd.run() }}
		if cmd.action != "" {
			it.keys = w.shortcut(cmd.action).Text
		}
		if query == "" {
			score = -i
		}
		found = append(found, scored{it, score})
	}
	slices.SortStableFunc(found, func(a, b scored) int { return b.score - a.score })
	items := make([]omniItem, 0, len(found))
	for _, f := range found {
		items = append(items, f.it)
	}
	if len(items) == 0 {
		items = append(items, omniItem{title: locales.OmniNoCommands(), icon: icons.Info, disabled: true})
	}
	return items
}

// pickerItems are the choices of the picker open matching query.
func (w *Workbench) pickerItems(query string) []omniItem {
	var items []omniItem
	switch w.omni.picker {
	case pickTheme:
		return w.themePickerOmniItems(query)
	case pickProject:
		return w.projectPickerItems(query)
	case pickRecentFile:
		return w.recentFilePickerItems(query)
	case pickWSL:
		return w.wslPickerItems(query)
	case pickSSH:
		return w.sshHostPickerItems(query)
	case pickPythonEnv:
		return w.pythonEnvPickerItems(query)
	case pickLocale:
		for _, choice := range w.localeChoices() {
			title := choice.label()
			if pos, _, ok := fuzzy(query, title); ok {
				items = append(items, omniItem{
					title: title, hl: pos, on: choice.selected, disabled: choice.unavailable,
					run: func(bool) { w.setLocaleSetting(choice.tag) },
				})
			}
		}
	}
	return items
}

// omniSymbolEntry is one flattened symbol from the active document's structure
// along with its tree depth, structure key, and display detail.
type omniSymbolEntry struct {
	sym    *outline.Symbol
	depth  int
	key    string
	detail string
}

type omniSymbolMatch struct {
	entry omniSymbolEntry
	hl    []int
	score int
}

type omniSymbolFrame struct {
	key      string
	childOcc map[string]int
}

func flattenOmniSymbols(symbols []outline.Symbol) []omniSymbolEntry {
	flat := outline.Flatten(symbols)
	if len(flat) == 0 {
		return nil
	}
	entries := make([]omniSymbolEntry, 0, len(flat))
	rootOcc := make(map[string]int)
	var stack []omniSymbolFrame
	var parents []string
	for _, item := range flat {
		sym := item.Symbol
		depth := min(max(item.Depth, 0), len(stack))
		stack = stack[:depth]
		parents = parents[:depth]

		var parentKey string
		occMap := rootOcc
		if depth > 0 {
			parent := &stack[depth-1]
			parentKey = parent.key
			if parent.childOcc == nil {
				parent.childOcc = make(map[string]int)
			}
			occMap = parent.childOcc
		}
		sig := structureSymbolSig(sym.Kind, sym.Name)
		occ := occMap[sig]
		occMap[sig] = occ + 1
		key := structureNodeKey(parentKey, sig, occ)

		parentPath := strings.Join(parents, " › ")
		entries = append(entries, omniSymbolEntry{
			sym:    sym,
			depth:  depth,
			key:    key,
			detail: formatOmniSymbolDetail(parentPath, sym.Detail),
		})

		stack = append(stack, omniSymbolFrame{key: key})
		parents = append(parents, sym.Name)
	}
	return entries
}

func formatOmniSymbolDetail(parentPath, rawDetail string) string {
	detail := singleLineText(rawDetail)
	switch {
	case parentPath != "" && detail != "":
		return parentPath + " · " + detail
	case parentPath != "":
		return parentPath
	default:
		return detail
	}
}

func symbolAtPath(symbols []outline.Symbol, path []int) *outline.Symbol {
	if len(path) == 0 {
		return nil
	}
	level := symbols
	var cur *outline.Symbol
	for _, idx := range path {
		if idx < 0 || idx >= len(level) {
			return nil
		}
		cur = &level[idx]
		level = cur.Children
	}
	return cur
}

func rankOmniSymbols(entries []omniSymbolEntry, query string) []omniSymbolMatch {
	if query == "" {
		out := make([]omniSymbolMatch, len(entries))
		for i, e := range entries {
			out[i] = omniSymbolMatch{entry: e}
		}
		return out
	}
	var found []omniSymbolMatch
	for _, e := range entries {
		pos, score, ok := fuzzy(query, e.sym.Name)
		if !ok {
			continue
		}
		found = append(found, omniSymbolMatch{entry: e, hl: pos, score: score})
	}
	slices.SortStableFunc(found, func(a, b omniSymbolMatch) int {
		return cmp.Compare(b.score, a.score)
	})
	return found
}

func structureEmptyOmniItem(t *docTab, snap structureSnapshot) omniItem {
	switch snap.Status {
	case structureLoading:
		return omniItem{title: locales.StructureLoading(), loading: true, disabled: true}
	case structureNoLSP:
		return omniItem{title: locales.StructureNoLSP(), icon: icons.Info, disabled: true}
	case structureUnsupported:
		return omniItem{title: locales.StructureUnsupported(), icon: icons.Info, disabled: true}
	case structureError:
		return omniItem{
			title:    locales.StructureError(snap.Err),
			icon:     icons.Warning,
			tooltip:  t.structure.errFull,
			disabled: true,
		}
	default:
		if snap.Loading {
			return omniItem{title: locales.StructureLoading(), loading: true, disabled: true}
		}
		if snap.Source == structureSourceMarkdown || isMarkdownTab(t) {
			return omniItem{title: locales.StructureEmptyMarkdown(), icon: icons.Info, disabled: true}
		}
		return omniItem{title: locales.StructureEmptySymbols(), icon: icons.Info, disabled: true}
	}
}

func (w *Workbench) symbolItems(query string) ([]omniItem, int) {
	t := w.activeTab()
	if t == nil {
		return []omniItem{{title: locales.StructureEmptyNoFile(), icon: icons.Info, disabled: true}}, 0
	}
	if t.kind == kindLoading {
		return []omniItem{{title: locales.StructureLoading(), loading: true, disabled: true}}, 0
	}
	if t.kind != kindText || t.st == nil || t.st.Buffer == nil {
		return []omniItem{{title: locales.StructureEmptyNoFile(), icon: icons.Info, disabled: true}}, 0
	}
	snap := w.tabStructure(t)
	if len(snap.Symbols) == 0 {
		return []omniItem{structureEmptyOmniItem(t, snap)}, 0
	}

	entries := flattenOmniSymbols(snap.Symbols)
	var enclosingSym *outline.Symbol
	var enclosingKey string
	if t.mdMode == mdModePreview && t.structure.previewKey != "" {
		enclosingKey = t.structure.previewKey
	} else {
		enclosingSym = symbolAtPath(snap.Symbols, outline.Enclosing(snap.Symbols, t.st.Cursor()))
	}

	matches := rankOmniSymbols(entries, query)
	if len(matches) == 0 {
		return []omniItem{{title: locales.OmniNoSymbols(), icon: icons.Info, disabled: true}}, 0
	}

	items := make([]omniItem, 0, len(matches))
	sel := 0
	for i, m := range matches {
		e := m.entry
		sym := *e.sym
		key := e.key
		current := (enclosingKey != "" && key == enclosingKey) || (enclosingKey == "" && enclosingSym != nil && e.sym == enclosingSym)
		indent := 0
		if query == "" {
			indent = min(e.depth, maxOmniSymbolIndent)
			if current {
				sel = i
			}
		}
		items = append(items, omniItem{
			title:   sym.Name,
			hl:      m.hl,
			detail:  e.detail,
			tooltip: symbolTooltip(sym.Name, e.detail),
			icon:    outlineKindIcon(sym.Kind),
			hasKind: true,
			kind:    sym.Kind,
			indent:  indent,
			on:      current,
			run: func(bool) {
				if w.hasTab(t) {
					t.structure.previewKey = key
				}
				w.jumpToOutlineSymbol(t, sym)
			},
		})
	}
	return items, sel
}

// lineItems is the row going to the line, and column, of arg, as "120" or
// "120:5", in the active editor.
func (w *Workbench) lineItems(arg string) []omniItem {
	t := w.activeTab()
	if t == nil || t.kind != kindText || t.st == nil {
		return []omniItem{{title: locales.OmniNoEditor(), icon: icons.Info, disabled: true}}
	}
	lines := t.st.Buffer.LineCount()
	line, col, ok := parseLineCol(arg)
	if !ok {
		return []omniItem{{title: locales.OmniLineHint(lines), icon: icons.Info, disabled: true}}
	}
	line = min(max(line, 1), lines)
	title := locales.OmniGoToLine(line)
	if col > 0 {
		title = locales.OmniGoToLineCol(line, col)
	}
	return []omniItem{{title: title, detail: t.name(), run: func(bool) { w.goToLine(t, line, col) }}}
}

// parseLineCol reads "120" or "120:5", a line and a column from 1; the
// column is 0 when not given.
func parseLineCol(arg string) (line, col int, ok bool) {
	l, c, hasCol := strings.Cut(arg, ":")
	line, err := strconv.Atoi(strings.TrimSpace(l))
	if err != nil || line < 1 {
		return 0, 0, false
	}
	if hasCol {
		if col, err = strconv.Atoi(strings.TrimSpace(c)); err != nil || col < 1 {
			return 0, 0, false
		}
	}
	return line, col, true
}

// goToLine puts t's caret at line and col, from 1, the line's first
// character when col is 0.
func (w *Workbench) goToLine(t *docTab, line, col int) {
	if !w.hasTab(t) || t.st == nil {
		return
	}
	w.activate(t.id, true)
	if t.mdMode == mdModePreview {
		t.mdMode = mdModeEdit
	}
	t.st.GoTo(caretAtLine(t.st, line, col))
}

func caretAtLine(st *editor.State, line, col int) editor.Pos {
	n := max(st.Buffer.LineCount(), 1)
	line = min(max(line, 1), n) - 1
	text := st.Buffer.Line(line)
	off := 0
	if col > 0 {
		off = len(text)
		for i := range text {
			if col--; col == 0 {
				off = i
				break
			}
		}
	} else {
		off = len(text) - len(strings.TrimLeft(text, " \t"))
	}
	return editor.Pos{Line: line, Col: off}
}

// searchItems is the row searching the folder's text for query.
func (w *Workbench) searchItems(query string) []omniItem {
	if query == "" {
		return []omniItem{{title: locales.OmniSearchHint(), icon: icons.Info, disabled: true}}
	}
	return []omniItem{{title: locales.OmniSearchFor(query), icon: icons.Search, run: func(bool) { w.searchFor(query) }}}
}

// helpItems tell what each prefix does; choosing one types it.
func (w *Workbench) helpItems() []omniItem {
	var items []omniItem
	for _, h := range []struct{ prefix, text string }{
		{"", locales.OmniHelpFiles()},
		{prefixCommands, locales.OmniHelpCommands()},
		{prefixSymbols, locales.OmniHelpSymbols()},
		{prefixLine, locales.OmniHelpLine()},
		{prefixSearch, locales.OmniHelpSearch()},
		{prefixHelp, locales.OmniHelpHelp()},
	} {
		prefix := h.prefix
		run := func(bool) { w.openOmni(prefix) }
		if prefix == "" {
			run = func(bool) { w.openOmniFiles() }
		}
		items = append(items, omniItem{title: h.text, prefix: prefix, help: true, run: run})
	}
	return items
}

// fuzzy matches the characters of query, in order and ignoring case, in
// text: the byte offsets of those it matched in text, and a score, higher
// for matches running together and at the starts of words.
func fuzzy(query, text string) ([]int, int, bool) {
	if query == "" {
		return nil, 0, true
	}
	q := []rune(strings.ToLower(query))
	var pos []int
	score, last, qi := 0, -2, 0
	prev := ' '
	for i, r := range text {
		if qi < len(q) && foldRune(r) == q[qi] {
			pos = append(pos, i)
			switch {
			case last == i-utf8.RuneLen(prev) && last >= 0:
				score += 3
			case prev == ' ' || prev == '.' || prev == '/' || prev == '_' || prev == '-' ||
				(unicode.IsUpper(r) && (unicode.IsLower(prev) || unicode.IsDigit(prev))):
				score += 2
			}
			last = i
			qi++
		}
		prev = r
	}
	if qi < len(q) {
		return nil, 0, false
	}
	return pos, score*8 - len(text), true
}

func foldRune(r rune) rune { return []rune(strings.ToLower(string(r)))[0] }

// omniPanel is the omnibar open over its entry: the input, the rows and
// the keys that choose them. It is built in the title bar, and stays in the
// middle of the window where the entry had to move aside.
func (w *Workbench) omniPanel(c *ui.Context, p *theme.Palette, entry ui.Element) {
	o := &w.omni
	if !o.open {
		return
	}
	w.refreshOmni()
	winW, _ := c.Size()
	panelW := theme.OmniPanelWidth
	if winW > theme.Space24 {
		panelW = min(panelW, winW-theme.Space24)
	}
	middle := ui.Box(c).Attach(ui.AnchorCenter, ui.AnchorCenter).Size(0, theme.OmniHeight)
	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("omni-panel")).AttachTo(middle, ui.AnchorTop, ui.AnchorTop).
			Width(panelW).AlignItems(ui.Stretch).Background(p.Elev).Border(theme.Hairline, p.Line).
			Radius(theme.RadiusXL).Clip().Role(ui.RoleDialog).Label(w.omniPlaceholder())
		theme.ShadowPopover.On(panel, p)
		panel.Children(func() {
			w.omniInput(c, p)
			ui.Box(c).Height(theme.Hairline).Background(p.Line)
			w.omniList(c, p)
			w.omniFooter(c, p)
		})
		// The entry may show beside the panel: it opens the omnibar anew.
		if panel.PressedOutside() && !entry.PressedInside() || panel.OverlayShortcut(0, ui.KeyEscape) {
			w.closeOmni()
		}
	})
}

func (w *Workbench) omniPlaceholder() string {
	switch w.omni.picker {
	case pickTheme:
		return locales.CommandPickTheme()
	case pickLocale:
		return locales.CommandPickLocale()
	case pickProject:
		return locales.OmniProjectPlaceholder()
	case pickRecentFile:
		return locales.OmniRecentFilePlaceholder()
	case pickSSH:
		return locales.RemoteSSHPickPlaceholder()
	case pickFormatter:
		return locales.FormatPickerTitle()
	case pickPythonEnv:
		return locales.PythonEnvSearchPlaceholder()
	default:
		return locales.OmnibarPlaceholder()
	}
}

func (w *Workbench) omniInput(c *ui.Context, p *theme.Palette) {
	o := &w.omni
	placeholder := w.omniPlaceholder()
	ui.Row(c).Height(theme.OmniInputHeight).Padding(0, theme.Space12).Gap(theme.Space8).Children(func() {
		ui.Icon(c, icons.Search).FontSize(theme.IconSize).TextColor(p.Text3)
		in := w.textInputBase(c.Key("omni-input"), &o.text).Bind(&o.input).Grow(1).MinWidth(0).
			FontSize(theme.FontBody).TextColor(p.Text).Placeholder(placeholder).PlaceholderColor(p.Text3).
			Label(placeholder)
		if o.focusInput {
			o.focusInput = false
			o.input.Focus(c)
		}
		if !o.placed {
			o.placed = true
			n := utf8.RuneCountInString(o.text)
			in.SetTextSelection(n, n)
		}
		mod := ui.Ctrl
		if w.goos == "darwin" {
			mod = ui.Super
		}
		switch {
		case in.Shortcut(0, ui.KeyDown):
			w.moveOmni(1)
		case in.Shortcut(0, ui.KeyUp):
			w.moveOmni(-1)
		case in.Shortcut(mod, ui.KeyEnter):
			w.chooseOmni(o.sel, true)
		case in.Submitted():
			w.chooseOmni(o.sel, false)
		case in.Shortcut(0, ui.KeyEscape):
			w.closeOmni()
		}
	})
}

// moveOmni moves the row chosen by step, past rows that only tell.
func (w *Workbench) moveOmni(step int) {
	o := &w.omni
	n := len(o.items)
	for i := 1; i <= n; i++ {
		next := ((o.sel+step*i)%n + n) % n
		if !o.items[next].disabled {
			o.sel = next
			o.list.ScrollIntoView(next)
			return
		}
	}
}

// chooseOmni does what row i does, closing the omnibar first.
func (w *Workbench) chooseOmni(i int, split bool) {
	o := &w.omni
	if i < 0 || i >= len(o.items) || o.items[i].disabled || o.items[i].run == nil {
		return
	}
	run := o.items[i].run
	w.closeOmni()
	run(split)
}

func (w *Workbench) omniList(c *ui.Context, p *theme.Palette) {
	o := &w.omni
	items := o.items
	ui.List(c.Key("omni-list"), &o.list, len(items)).MaxHeight(theme.OmniListMax).
		Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space4).
		KeepFocus().Label(w.omniPlaceholder()).Rows(func(row ui.ListRow) {
		c := row.Context
		idx := row.Index
		it := items[idx]
		padLeft := theme.Space10
		if it.indent > 0 {
			padLeft += float32(it.indent) * theme.TreeIndent
		}
		b := ui.ButtonBase(c.Key(idx)).FillWidth().Height(theme.OmniRowHeight).
			Justify(ui.Start).AlignItems(ui.Center).
			Padding(0, theme.Space10, 0, padLeft).Gap(theme.Space8).Radius(theme.RadiusM).
			FontSize(theme.FontUI).TextColor(p.Text).FocusRing(false).KeepFocus().
			Disabled(it.disabled).Label(it.title)
		if it.tooltip != "" {
			b.Tooltip(it.tooltip)
		}
		if (o.picker == pickFormatter || o.picker == pickPythonEnv) && it.on {
			b.Current(ui.CurrentItem)
		}
		if !it.disabled {
			b.Cursor(ui.CursorPointer)
		}
		if b.Hovered() && !it.disabled {
			b.Background(p.Hover)
		}
		color, iconColor := p.Text, p.Text3
		if it.disabled {
			color = p.Text3
		} else if idx == o.sel || (o.picker == pickFormatter && it.on) {
			b.Background(p.Select)
			color, iconColor = p.AccentText, p.AccentText
		}
		if it.hasKind && !it.disabled && idx != o.sel {
			iconColor = outlineKindColor(it.kind, p)
		}
		b.Children(func() {
			switch {
			case it.loading:
				ui.Spinner(c).FontSize(theme.IconSize).TextColor(iconColor)
			case it.file != "":
				fileIconImage(c, w.fileIcons(p).File(it.file), color)
			case it.icon != nil:
				size := theme.IconSize
				if it.hasKind {
					size = theme.CompletionIconSize
				}
				ui.Icon(c, it.icon).FontSize(size).TextColor(iconColor).Shrink(0)
			}
			if it.help {
				ui.Row(c).Width(theme.OmniPrefixWidth).Shrink(0).Children(func() {
					prefix := it.prefix
					if prefix == "" {
						prefix = locales.OmniHelpNoPrefix()
					}
					kbd(c, p, prefix)
				})
			}
			if it.hasKind {
				symbolText(c, p, it.title, it.hl, it.detail, theme.FontSmall).TextColor(color)
			} else {
				titleShrink := float32(0)
				if it.detail == "" {
					titleShrink = 1
				}
				ui.RichText(c, highlight(it.title, it.hl, p)...).TextColor(color).SingleLine().MinWidth(0).Shrink(titleShrink)
				if it.detail != "" {
					ui.RichText(c, highlight(it.detail, it.dhl, p)...).FontSize(theme.FontSmall).TextColor(p.Text3).
						SingleLine().MinWidth(0).Shrink(1)
				}
				ui.Spacer(c)
			}
			if it.on {
				ui.Text(c, locales.OmniCurrent()).FontSize(theme.FontSmall).TextColor(p.AccentText).SingleLine()
			}
			if it.keys != "" {
				kbd(c, p, it.keys)
			}
		})
		if !it.disabled {
			b.OnClick(func() { w.chooseOmni(idx, false) })
		}
	})
}

// symbolText fills a row with a symbol's name, the characters at the byte
// offsets of hl in the accent, and its detail in what room the name leaves.
// A name wider than the row is cut, a Go method's at the start, where its
// receiver is. It returns the name.
func symbolText(c *ui.Context, p *theme.Palette, name string, hl []int, detail string, detailSize float32) ui.Element {
	var title ui.Element
	ui.Row(c).Grow(1).Basis(0).MinWidth(0).Gap(theme.Space8).Clip().Children(func() {
		title = ui.RichText(c, highlight(name, hl, p)...).SingleLine().MinWidth(0).MaxWidthPercent(100).Shrink(0)
		if strings.HasPrefix(name, "(") {
			title.TruncateStart()
		}
		if detail != "" {
			ui.Text(c, detail).FontSize(detailSize).TextColor(p.Text3).SingleLine().MinWidth(0).Shrink(1)
		}
	})
	return title
}

// symbolTooltip is a symbol's whole name and detail, which its row may cut.
func symbolTooltip(name, detail string) string {
	if detail == "" {
		return name
	}
	return name + "\n" + detail
}

// highlight splits text into spans, those of the characters at the byte
// offsets of hl in the accent.
func highlight(text string, hl []int, p *theme.Palette) []ui.Span {
	if len(hl) == 0 {
		return []ui.Span{{Text: text}}
	}
	var spans []ui.Span
	start, on := 0, false
	for i := range text {
		m := slices.Contains(hl, i)
		if i > start && m != on {
			spans = append(spans, span(text[start:i], on, p))
			start = i
		}
		on = m
	}
	return append(spans, span(text[start:], on, p))
}

func span(s string, on bool, p *theme.Palette) ui.Span {
	if on {
		return ui.Span{Text: s, Color: p.AccentText, Weight: theme.WeightSemibold}
	}
	return ui.Span{Text: s}
}

// omniFooter tells the keys of the omnibar.
func (w *Workbench) omniFooter(c *ui.Context, p *theme.Palette) {
	keys := func(s string) string {
		chord, err := keymap.Parse(s, w.goos)
		if err != nil {
			return s
		}
		return keymap.Format(chord, w.goos)
	}
	ui.Row(c).Height(theme.SearchFilterRowH).Padding(0, theme.Space12).Gap(theme.Space12).
		BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(p.Line).FontSize(theme.FontCaption).TextColor(p.Text3).
		KeepFocus().Children(func() {
		ui.Text(c, locales.OmniFooterChoose(keys("up")+keys("down"))).SingleLine()
		if w.omni.picker == pickFormatter || w.omni.picker == pickPythonEnv {
			ui.Text(c, locales.FormatPickerConfirm(keys("enter"))).SingleLine()
		} else {
			ui.Text(c, locales.OmniFooterOpen(keys("enter"))).SingleLine()
			side := locales.OmniFooterSide(keys("mod+enter"))
			if w.omni.picker == pickProject {
				side = locales.OmniFooterNewWindow(keys("mod+enter"))
			}
			ui.Text(c, side).SingleLine()
		}
		ui.Spacer(c)
		ui.Text(c, locales.OmniFooterClose(keys("escape"))).SingleLine()
	})
}

// modeName names an appearance.
func modeName(m theme.Mode) string {
	switch m {
	case theme.ModeLight:
		return locales.ThemeLight()
	case theme.ModeDark:
		return locales.ThemeDark()
	}
	return locales.ThemeSystem()
}
