package app

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// statusBar shows diagnostics and LSP status at the start, and interactive
// editor indicators (cursor, indentation, encoding, EOL, language) at the end.
func (w *Workbench) statusBar(c *ui.Context, p *theme.Palette) {
	ui.Row(c).Height(theme.StatusBarHeight).Shrink(0).Padding(0, theme.Space5).Gap(theme.Space1).
		Background(p.FrameFill()).BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(p.Line).
		FontSize(theme.FontCaption).TextColor(p.Text2).Role(ui.RoleStatus).Children(func() {
		w.statusRemote(c, p)
		diag := statusButton(c.Key("status-diagnostics"), p,
			locales.StatusDiagnosticCounts(locales.StatusErrors(w.problems.errors), locales.StatusWarnings(w.problems.warnings)),
			locales.PanelProblems(), func() {
				ui.Icon(c, icons.Error).FontSize(theme.IconSmall).TextColor(p.Deleted)
				ui.Text(c, strconv.Itoa(w.problems.errors))
				warnIcon := ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).Margin(0, 0, 0, theme.Space4)
				if w.problems.warnings > 0 {
					warnIcon.TextColor(p.Warning)
				}
				ui.Text(c, strconv.Itoa(w.problems.warnings))
			})
		diag.OnClick(func() { w.bottomOpen, w.section = true, sectionProblems })
		w.statusLSPItem(c, p)
		w.statusDefinitionItem(c, p)
		w.statusLSPInstall(c, p)
		w.statusTrust(c, p)
		w.statusGit(c, p)
		if len(w.pending) > 0 && !w.chordExpired() {
			statusItem(c.Key("status-chord"), p, "", func() {
				ui.Text(c, locales.StatusChordPending(keymap.Format(w.pending, w.goos))).TextColor(p.Text)
			})
		}
		ui.Spacer(c)
		w.statusVimMode(c, p)
		w.statusColumnMode(c, p)
		t := w.activeTab()
		if t == nil || t.kind != kindText || t.st == nil {
			w.statusPythonEnv(c, p, t)
			return
		}
		w.statusRightItems(c, p, t)
	})
}

func (w *Workbench) statusRightItems(c *ui.Context, p *theme.Palette, t *docTab) {
	tab := t
	if count := len(tab.st.Selections()); count >= 2 {
		label := locales.StatusCarets(count)
		statusItem(c.Key("status-carets"), p, label, func() {
			ui.Text(c, label)
		})
	}
	pos := tab.st.CursorPos()
	line := tab.st.Buffer.Line(pos.Line)
	col := utf8.RuneCountInString(line[:min(pos.Col, len(line))]) + 1

	cursorText := locales.StatusCursor(pos.Line+1, col)
	cursorBtn := statusButton(c.Key("status-cursor"), p, cursorText, locales.StatusTooltipCursor(), func() {
		ui.Text(c, cursorText)
	})
	cursorBtn.OnClick(func() { w.openOmni(prefixLine) })

	size, style := w.indentOf(tab)
	indentText := locales.StatusIndentSpaces(size)
	if style == editor.IndentTabs {
		indentText = locales.StatusIndent(size)
	}
	indentBtn := statusButton(c.Key("status-indent"), p, indentText, locales.StatusTooltipIndent(), func() {
		ui.Text(c, indentText)
	})
	w.popupMenu(c, p, indentBtn, popupMenuOptions{
		ID:           "status-indent",
		At:           ui.AnchorTopEnd,
		Self:         ui.AnchorBottomEnd,
		MarginBottom: theme.Space4,
	}, func() []menuEntry { return w.statusIndentMenuEntries(tab) })

	encText := encodingName(tab.enc)
	encBtn := statusButton(c.Key("status-encoding"), p, encText, locales.StatusTooltipEncoding(), func() {
		ui.Text(c, encText)
	})
	w.popupMenu(c, p, encBtn, popupMenuOptions{
		ID:           "status-encoding",
		At:           ui.AnchorTopEnd,
		Self:         ui.AnchorBottomEnd,
		MarginBottom: theme.Space4,
	}, func() []menuEntry { return w.statusEncodingMenuEntries(tab) })

	eolText := eolName(tab.eol)
	eolBtn := statusButton(c.Key("status-eol"), p, eolText, locales.StatusTooltipEOL(), func() {
		ui.Text(c, eolText)
	})
	w.popupMenu(c, p, eolBtn, popupMenuOptions{
		ID:           "status-eol",
		At:           ui.AnchorTopEnd,
		Self:         ui.AnchorBottomEnd,
		MarginBottom: theme.Space4,
	}, func() []menuEntry { return w.statusEOLMenuEntries(tab) })

	w.statusPythonEnv(c, p, tab)

	langText := locales.StatusPlainText()
	if l := w.bufferBaseLanguage(tab.st.Buffer); l != nil {
		langText = l.Name
	}
	langBtn := statusButton(c.Key("status-language"), p, langText, locales.StatusTooltipLanguage(), func() {
		ui.Text(c, langText)
	})
	w.popupMenu(c, p, langBtn, popupMenuOptions{
		ID:           "status-language",
		At:           ui.AnchorTopEnd,
		Self:         ui.AnchorBottomEnd,
		MarginBottom: theme.Space4,
		MinWidth:     theme.MenuMinWidth,
		MaxHeight:    theme.StatusMenuMaxHeight,
		OnClose:      func() { w.statusLangSearch = "" },
	}, func() []menuEntry { return w.statusLanguageMenuEntries(tab) })
}

func (w *Workbench) statusColumnMode(c *ui.Context, p *theme.Palette) {
	if editorSelectionModeIsColumn(w.set.EditorSelectionMode) {
		label := locales.StatusColumnMode()
		tip := actionName(actionToggleColumnSelection)
		if shortcut := w.shortcut(actionToggleColumnSelection); !shortcut.IsZero() {
			tip = locales.TooltipWithShortcut(tip, shortcut.Text)
		}
		btn := statusButton(c.Key("status-column-mode"), p, label, tip, func() {
			ui.Text(c, label)
		})
		if !btn.Hovered() && !btn.Pressed() {
			btn.Background(p.Select).TextColor(p.AccentText)
		}
		btn.OnClick(w.toggleColumnSelectionMode)
	}
}

func eolName(eol document.EOL) string {
	if eol == document.CRLF {
		return locales.StatusEOLCRLF()
	}
	return locales.StatusEOLLF()
}

func effectiveEncoding(e document.Encoding) document.Encoding {
	if e == "" {
		return document.UTF8
	}
	return e
}

func (w *Workbench) statusIndentMenuEntries(t *docTab) []menuEntry {
	if t == nil || t.st == nil {
		return nil
	}
	size, style := w.indentOf(t)
	useTabs := style == editor.IndentTabs
	var sizeSub []menuEntry
	for _, n := range []int{2, 4, 8} {
		width := n
		sizeSub = append(sizeSub, menuEntry{
			Label:   strconv.Itoa(width),
			Checked: size == width,
			Do:      func() { w.setTabIndent(t, useTabs, width) },
		})
	}
	return []menuEntry{
		{
			Icon:    icons.Indent,
			Label:   locales.StatusIndentUseSpaces(),
			Checked: !useTabs,
			Do:      func() { w.setTabIndent(t, false, size) },
		},
		{
			Icon:    icons.Indent,
			Label:   locales.StatusIndentUseTabs(),
			Checked: useTabs,
			Do:      func() { w.setTabIndent(t, true, size) },
		},
		{
			Icon:  icons.Indent,
			Label: locales.StatusIndentSize(),
			Note:  strconv.Itoa(size),
			Sub:   sizeSub,
		},
		{Sep: true},
		{
			Icon:     icons.Indent,
			Label:    locales.StatusIndentConvertSpaces(),
			Disabled: t.st.ReadOnly,
			Do:       func() { w.convertTabIndent(t, false) },
		},
		{
			Icon:     icons.Indent,
			Label:    locales.StatusIndentConvertTabs(),
			Disabled: t.st.ReadOnly,
			Do:       func() { w.convertTabIndent(t, true) },
		},
	}
}

func (w *Workbench) statusEncodingMenuEntries(t *docTab) []menuEntry {
	if t == nil || t.st == nil {
		return nil
	}
	cur := effectiveEncoding(t.enc)
	encs := document.Encodings()
	reopenSub := make([]menuEntry, 0, len(encs))
	saveSub := make([]menuEntry, 0, len(encs))
	for _, e := range encs {
		enc := e
		name := encodingName(enc)
		reopenSub = append(reopenSub, menuEntry{
			Label:   name,
			Checked: cur == enc,
			Do:      func() { w.requestReopenWithEncoding(t, enc) },
		})
		saveSub = append(saveSub, menuEntry{
			Label:   name,
			Checked: cur == enc,
			Do:      func() { w.saveTabWithEncoding(t, enc) },
		})
	}
	return []menuEntry{
		{
			Icon:     icons.Refresh,
			Label:    locales.StatusEncodingReopen(),
			Disabled: t.path == "",
			Sub:      reopenSub,
		},
		{
			Icon:     icons.Save,
			Label:    locales.StatusEncodingSave(),
			Disabled: !t.canSaveOriginal(),
			Sub:      saveSub,
		},
	}
}

func (w *Workbench) statusEOLMenuEntries(t *docTab) []menuEntry {
	if t == nil || t.st == nil {
		return nil
	}
	isCRLF := t.eol == document.CRLF
	return []menuEntry{
		{
			Icon:     icons.Newline,
			Label:    locales.StatusEOLLF(),
			Checked:  !isCRLF,
			Disabled: t.st.ReadOnly,
			Do:       func() { w.setTabEOL(t, document.LF) },
		},
		{
			Icon:     icons.Newline,
			Label:    locales.StatusEOLCRLF(),
			Checked:  isCRLF,
			Disabled: t.st.ReadOnly,
			Do:       func() { w.setTabEOL(t, document.CRLF) },
		},
	}
}

func sortedLanguages() []*editor.Language {
	langs := allLanguages()
	slices.SortFunc(langs, func(a, b *editor.Language) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return langs
}

func (w *Workbench) statusLanguageMenuEntries(t *docTab) []menuEntry {
	if t == nil || t.st == nil {
		return nil
	}
	cur := w.bufferBaseLanguage(t.st.Buffer)
	langs := sortedLanguages()
	entries := make([]menuEntry, 0, len(langs)+3)
	entries = append(entries,
		menuEntry{Search: &w.statusLangSearch, Label: locales.StatusSearchLanguage()},
		menuEntry{
			Icon:    icons.OpenFile,
			Label:   locales.StatusPlainText(),
			Checked: cur == nil,
			Do:      func() { w.setTabLanguage(t, nil) },
		},
		menuEntry{Sep: true},
	)
	for _, l := range langs {
		lang := l
		entries = append(entries, menuEntry{
			Icon:    icons.Code,
			Label:   lang.Name,
			Checked: cur != nil && cur.Name == lang.Name,
			Do:      func() { w.setTabLanguage(t, lang) },
		})
	}
	return entries
}

// setTabIndent overrides t's indentation style and width and updates its editor state.
func (w *Workbench) setTabIndent(t *docTab, useTabs bool, size int) {
	if t == nil || t.kind != kindText || t.st == nil {
		return
	}
	if size <= 0 {
		size = 4
	}
	t.indentOverride = true
	t.indent = document.Indent{Tabs: useTabs, Size: size}
	t.st.TabSize, t.st.Indent = w.indentOf(t)
}

// convertTabIndent rewrites leading indentation in t's buffer via document.ConvertIndent
// using a single undoable edit, then updates t's indentation mode.
func (w *Workbench) convertTabIndent(t *docTab, toTabs bool) {
	if t == nil || t.kind != kindText || t.st == nil || t.st.ReadOnly {
		return
	}
	size, style := w.indentOf(t)
	from := document.Indent{Tabs: style == editor.IndentTabs, Size: size}
	to := document.Indent{Tabs: toTabs, Size: size}
	old := t.st.Buffer.String()
	converted := document.ConvertIndent(old, from, to)
	if converted != old {
		t.st.Buffer.Edit(textEdit(old, converted))
		t.preview = false
	}
	w.setTabIndent(t, toTabs, size)
}

// requestReopenWithEncoding reloads t from disk using enc, prompting first if t has unsaved edits.
func (w *Workbench) requestReopenWithEncoding(t *docTab, enc document.Encoding) {
	if t == nil || t.kind != kindText || t.path == "" {
		return
	}
	if t.dirty() {
		tab := t
		w.ask = &askRequest{
			title:   locales.ConfirmReopenEncodingTitle(tab.name(), encodingName(enc)),
			body:    locales.ConfirmReopenEncodingBody(),
			confirm: locales.ActionReopen(),
			danger:  true,
			do:      func() { w.loadWithEncoding(tab, true, enc) },
			open:    true,
		}
		return
	}
	w.loadWithEncoding(t, true, enc)
}

// saveTabWithEncoding switches t's target encoding and writes the file immediately.
func (w *Workbench) saveTabWithEncoding(t *docTab, enc document.Encoding) {
	if t == nil || !t.canSaveOriginal() {
		return
	}
	w.setTabMetadata(t, enc, t.eol)
	w.saveTab(t, true)
}

// setTabEOL switches t's target line ending sequence and marks metadata dirty
// so the next save persists the new line endings to disk.
func (w *Workbench) setTabEOL(t *docTab, eol document.EOL) {
	if t == nil || t.kind != kindText || t.st == nil || t.st.ReadOnly {
		return
	}
	if t.eol == eol {
		return
	}
	w.setTabMetadata(t, t.enc, eol)
	w.toast(locales.StatusEOLChanged(eolName(eol)))
}

func (w *Workbench) setTabMetadata(t *docTab, enc document.Encoding, eol document.EOL) {
	version := t.metaVer + 1
	for _, tab := range append(w.peerTabs(t), t) {
		if tab.st == nil || tab.st.Buffer != t.st.Buffer {
			continue
		}
		tab.enc, tab.eol, tab.metaVer = enc, eol, version
		tab.preview = false
		tab.updateMetaDirty()
	}
}

// setTabLanguage sets the syntax highlighting language of t's buffer and records
// the override so reloads preserve it.
func (w *Workbench) setTabLanguage(t *docTab, lang *editor.Language) {
	if t == nil || t.kind != kindText || t.st == nil {
		return
	}
	w.setBufferBaseLanguage(t.st.Buffer, lang)
	for _, tab := range append(w.peerTabs(t), t) {
		if tab.st == nil || tab.st.Buffer != t.st.Buffer {
			continue
		}
		tab.langOverride = true
		tab.customLang = lang
		if !isPreviewTab(tab) {
			tab.mdMode = mdModeEdit
		}
	}
}

// encodingName names an encoding in the status bar.
func encodingName(e document.Encoding) string {
	names := map[document.Encoding]string{
		document.UTF8BOM: "utf8bom", document.UTF16LE: "utf16le", document.UTF16BE: "utf16be",
		document.GBK: "gbk", document.GB18030: "gb18030", document.Big5: "big5",
		document.ShiftJIS: "shiftjis", document.Latin1: "latin1",
	}
	key, ok := names[e]
	if !ok {
		key = "utf8"
	}
	return locales.StatusEncoding(key)
}

// statusLSPItem renders the active file's language server status in the status bar.
func (w *Workbench) statusLSPItem(c *ui.Context, p *theme.Palette) {
	st, ok := w.activeLSPStatus()
	if !ok {
		return
	}
	warn := w.lspWarningFor(st.Name)
	tip := formatLSPTooltip(st.Name, st.Progress, warn)
	ver := shortLSPVersion(st.Version)
	switch st.State {
	case lsp.Starting:
		label := locales.StatusLSPStarting(st.Name)
		if st.Restarts > 0 {
			label = locales.StatusLSPRestarting(st.Name, st.Restarts)
		}
		btn := statusButton(c.Key("status-lsp"), p, label, tip, func() {
			ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.Text2).Label(label)
			ui.Text(c, label).TextColor(p.Text2)
		})
		w.popupMenu(c, p, btn, popupMenuOptions{
			ID:           "status-lsp",
			At:           ui.AnchorTopStart,
			Self:         ui.AnchorBottomStart,
			MarginBottom: theme.Space4,
		}, func() []menuEntry { return w.lspStatusMenuEntries(st, ver) })
	case lsp.Ready:
		var btn ui.Element
		if len(st.Progress) > 0 {
			label := formatLSPStatusProgress(st.Name, st.Progress)
			btn = statusButton(c.Key("status-lsp"), p, label, tip, func() {
				ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.Text2).Label(label)
				ui.Text(c, label).SingleLine().MaxWidth(theme.StatusLSPProgressMaxWidth)
			})
		} else {
			label := st.Name
			if ver != "" {
				label = locales.StatusLSPReadyVersion(st.Name, ver)
			}
			btn = statusButton(c.Key("status-lsp"), p, label, tip, func() {
				if warn != "" {
					ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning)
				} else {
					ui.Icon(c, icons.LSPReady).FontSize(theme.IconSmall).TextColor(p.Added)
				}
				ui.Text(c, label)
			})
		}
		w.popupMenu(c, p, btn, popupMenuOptions{
			ID:           "status-lsp",
			At:           ui.AnchorTopStart,
			Self:         ui.AnchorBottomStart,
			MarginBottom: theme.Space4,
		}, func() []menuEntry { return w.lspStatusMenuEntries(st, ver) })
	case lsp.Crashed:
		label := locales.StatusLSPCrashed(st.Name)
		if st.Restarts == 0 {
			label = locales.StatusLSPStartFailed(st.Name)
		}
		btn := statusButton(c.Key("status-lsp"), p, label, tip, func() {
			ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Deleted)
			ui.Text(c, label).TextColor(p.Deleted)
		})
		btn.OnClick(func() { w.restartLSPServer(st.Name) })
	case lsp.Missing:
		label := locales.StatusLSPMissing(st.Name)
		target, isWSL := w.currentWSLTarget()
		isRemote := w.isRemote()
		if isWSL {
			tip = locales.LspMissingInWSL(st.Name, target.Distro)
		} else if isRemote {
			tip = locales.LspMissingInRemoteSSH(st.Name, w.remoteAuthority())
		}
		btn := statusButton(c.Key("status-lsp"), p, label, tip, func() {
			ui.Icon(c, icons.Info).FontSize(theme.IconSmall).TextColor(p.Text3)
			ui.Text(c, label).TextColor(p.Text3)
		})
		switch {
		case isWSL:
			btn.OnClick(func() { w.restartLSPServer(st.Name) })
		case isRemote:
			services := c.Services()
			w.popupMenu(c, p, btn, popupMenuOptions{
				ID:           "status-lsp-missing-remote",
				At:           ui.AnchorTopStart,
				Self:         ui.AnchorBottomStart,
				MarginBottom: theme.Space4,
			}, func() []menuEntry { return w.remoteMissingLSPMenuEntries(st, services) })
		default:
			btn.OnClick(func() { w.openLSPInstallDialog(st) })
		}
	}
}

func (w *Workbench) statusDefinitionItem(c *ui.Context, p *theme.Palette) {
	if !w.lsp.def.showStatus() {
		return
	}
	label := w.lsp.def.message
	statusItem(c.Key("status-definition"), p, label, func() {
		ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.Text2).Label(label)
		ui.Text(c, label).TextColor(p.Text2).SingleLine()
	})
}

func (w *Workbench) lspStatusMenuEntries(st lsp.ServerStatus, ver string) []menuEntry {
	var entries []menuEntry
	if ver != "" {
		entries = append(entries, menuEntry{Icon: icons.Info, Label: locales.LspStatusVersion(ver), Disabled: true})
	}
	for _, prog := range st.Progress {
		if text := formatLSPProgressItem(prog); text != "" {
			entries = append(entries, menuEntry{Label: text, Disabled: true})
		}
	}
	if len(entries) > 0 {
		entries = append(entries, menuEntry{Sep: true})
	}
	name := st.Name
	entries = append(entries,
		menuEntry{
			Icon:  icons.Refresh,
			Label: locales.ActionRestartLSP(),
			Do:    func() { w.restartLSPServer(name) },
		},
		menuEntry{
			Icon:  icons.OpenFile,
			Label: locales.ActionOpenLSPOutput(),
			Do:    w.openLSPOutput,
		},
	)
	return entries
}

// statusButton is a clickable entry of the status bar.
func statusButton(c *ui.Context, p *theme.Palette, label, tooltip string, content func()) ui.Element {
	e := ui.ButtonBase(c).Height(theme.StatusItemH).Padding(0, theme.Space7).Gap(theme.Space4).Radius(theme.RadiusS).
		Label(label).Tooltip(tooltip).Cursor(ui.CursorPointer)
	if e.Hovered() || e.Pressed() {
		e.Background(p.Hover).TextColor(p.Text)
	}
	e.Children(func() {
		content()
	})
	return e
}

// statusItem is an entry of the status bar; label names it for assistive
// technology when its text does not.
func statusItem(c *ui.Context, p *theme.Palette, label string, content func()) {
	e := ui.Row(c).Height(theme.StatusItemH).Padding(0, theme.Space7).Gap(theme.Space4).Radius(theme.RadiusS)
	if label != "" {
		e.Label(label)
	}
	if e.Hovered() {
		e.Background(p.Hover).TextColor(p.Text)
	}
	e.Children(func() {
		content()
	})
}
