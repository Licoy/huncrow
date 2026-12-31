package app

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// closeRequest is tabs to close, some with unsaved changes: the dialog
// asks about those, then closes them all, and then runs what waited for
// them, as closing the window.
type closeRequest struct {
	ids, dirty        []int
	saveSession       bool
	then              func()
	cancel            func()
	valid             func() bool
	approve           func(quitApproval)
	open              bool
	waitSnippetsOpGen uint64
}

func (req *closeRequest) cancelClose() {
	if req != nil && req.cancel != nil {
		req.cancel()
	}
}

func (req *closeRequest) canProceed() bool { return req.valid == nil || req.valid() }

// askClose closes the tabs of ids and runs then, asking first when some
// have unsaved changes.
func (w *Workbench) askClose(ids []int, then func()) {
	w.askCloseWithSave(ids, false, then)
}

// dirtyTabsForClose returns one representative tab ID per dirty buffer that
// would lose unsaved changes if all tabs in ids were closed. When another view
// of the same shared *editor.Buffer remains open outside ids, closing this tab
// does not prompt.
func (w *Workbench) dirtyTabsForClose(ids []int, saveSession bool) []int {
	w.vim.active.flushVimInsert()
	closing := make(map[int]bool, len(ids))
	for _, id := range ids {
		closing[id] = true
	}
	survivingBuf := make(map[*editor.Buffer]bool)
	survivingMetaDirty := make(map[*editor.Buffer]bool)
	survivingSnippets := false
	for _, t := range w.tabs {
		if !closing[t.id] {
			if t.kind == kindSnippets {
				survivingSnippets = true
			}
			if t.st != nil && t.st.Buffer != nil {
				survivingBuf[t.st.Buffer] = true
				if t.metaDirty {
					survivingMetaDirty[t.st.Buffer] = true
				}
			}
		}
	}
	seenBuf := make(map[*editor.Buffer]bool)
	seenSnippets := false
	var dirty []int
	for _, id := range ids {
		t := w.tab(id)
		if t == nil || !t.needsClosePrompt() || saveSession && w.untitledDraftStore(t) != nil {
			continue
		}
		if t.kind == kindSnippets {
			if survivingSnippets || seenSnippets {
				continue
			}
			seenSnippets = true
		}
		if t.st != nil && t.st.Buffer != nil {
			if survivingBuf[t.st.Buffer] && (!t.metaDirty || survivingMetaDirty[t.st.Buffer]) {
				continue
			}
			if seenBuf[t.st.Buffer] {
				continue
			}
			seenBuf[t.st.Buffer] = true
		}
		dirty = append(dirty, id)
	}
	return dirty
}

// askCloseWithSave closes the tabs of ids and runs then; when saveSession is
// true, the workspace session is flushed before tabs are dropped (used when
// switching folders or closing the window).
func (w *Workbench) askCloseWithSave(ids []int, saveSession bool, then func()) {
	w.requestClose(&closeRequest{ids: ids, saveSession: saveSession, then: then})
}

func (w *Workbench) pendingClose() *closeRequest {
	if w.confirm != nil {
		return w.confirm
	}
	if w.draftClosing != nil {
		return w.draftClosing.closeRequest
	}
	return w.closing
}

func (w *Workbench) requestClose(req *closeRequest) {
	if w.pendingClose() != nil {
		req.cancelClose()
		return
	}
	w.closing = req
	w.continueClose()
}

func (w *Workbench) finalizeClose(req *draftClose) {
	if req.saveSession {
		w.flushSession()
		w.sessionReady = false
		for _, s := range w.draftStates() {
			if s != nil {
				s.retain(req.keep)
			}
		}
	} else {
		w.rememberClosedTabs(req.ids)
	}
	w.dropTabs(req.ids)
	if req.then != nil {
		req.then()
	}
}

// saveAndClose saves the tabs the request asks about, and closes them
// once saved.
func (w *Workbench) saveAndClose(req *closeRequest) {
	if !req.canProceed() {
		w.confirm = nil
		req.cancelClose()
		return
	}
	w.confirm, w.closing = nil, req
	for _, id := range req.dirty {
		if w.closing != req {
			return
		}
		if t := w.tab(id); t != nil {
			if t.kind == kindSnippets {
				w.saveSnippetsPageForClose(t)
			} else if t.isUntitled() {
				w.saveUntitled(t, true, nil)
			} else {
				w.save(t)
			}
		}
	}
	w.continueClose()
}

// continueClose closes the tabs of the request waiting for its saves,
// once they are all done.
func (w *Workbench) continueClose() {
	req := w.closing
	if req == nil {
		return
	}
	if !req.canProceed() {
		w.closing = nil
		req.cancelClose()
		return
	}
	if req.saveSession {
		req.ids = w.tabIDs()
	}
	if w.closeBlocked(req) {
		return
	}
	w.closing = nil
	if req.dirty = w.dirtyTabsForClose(req.ids, req.saveSession); len(req.dirty) != 0 {
		req.open = true
		w.confirm = req
		return
	}
	w.closeAfterDrafts(req)
}

func (w *Workbench) closeBlocked(req *closeRequest) bool {
	if req.waitSnippetsOpGen != 0 {
		if w.snippets.page.saving && w.snippets.page.opGen == req.waitSnippetsOpGen {
			return true
		}
		req.waitSnippetsOpGen = 0
	}
	if w.closeBlockedByIO(req.ids) {
		if w.snippets.page.saving && w.closeRequestHasSnippets(req) {
			req.waitSnippetsOpGen = w.snippets.page.opGen
		}
		return true
	}
	return req.saveSession && w.standaloneLoad != nil && !w.standaloneBusy && w.draftStore(true) == nil &&
		slices.ContainsFunc(w.tabs, func(t *docTab) bool {
			return t.access == standaloneDocument && t.isUntitled() && t.dirty()
		})
}

func (w *Workbench) closeRequestHasSnippets(req *closeRequest) bool {
	if req == nil {
		return false
	}
	for _, id := range req.ids {
		if t := w.tab(id); t != nil && t.kind == kindSnippets {
			return true
		}
	}
	return false
}

func (w *Workbench) closeBlockedByIO(ids []int) bool {
	for _, id := range ids {
		if t := w.tab(id); t != nil && (w.savingTab(t) != nil || w.isQueuedForSaveAs(t) || t.merge != nil && t.merge.saving || t.kind == kindSnippets && w.snippets.page.saving || w.tree.changingPath(t.path)) {
			return true
		}
	}
	return false
}

func (w *Workbench) canCloseImmediately() bool {
	ids := w.tabIDs()
	return w.pendingClose() == nil && len(w.dirtyTabsForClose(ids, false)) == 0 &&
		!w.closeBlockedByIO(ids) && !w.draftsNeedClose()
}

func (w *Workbench) discardClose(req *closeRequest) {
	if !req.canProceed() {
		w.confirm = nil
		req.cancelClose()
		return
	}
	if req.saveSession {
		req.ids = w.tabIDs()
		dirty := w.dirtyTabsForClose(req.ids, true)
		if w.closeBlocked(req) || slices.ContainsFunc(dirty, func(id int) bool { return !slices.Contains(req.dirty, id) }) {
			w.confirm = nil
			w.requestClose(req)
			return
		}
	}
	w.confirm = nil
	w.closeAfterDrafts(req)
}

// abortClose gives up the request waiting for t's save, which failed.
func (w *Workbench) abortClose(t *docTab) {
	if req := w.closing; req != nil {
		for _, peer := range append(w.peerTabs(t), t) {
			if slices.Contains(req.ids, peer.id) {
				w.closing = nil
				req.cancelClose()
				return
			}
		}
	}
}

// quitWindow and quitApp close the window and quit, once the tabs closed.
func (w *Workbench) quitWindow() {
	w.allowClose = true
	if w.win != nil {
		w.win.Close()
	}
}

func (w *Workbench) quitApp() {
	if w.host != nil {
		w.host.requestQuit()
	}
}

// confirmDialog asks whether to save the unsaved changes of tabs closing:
// Save, Don't Save, or Cancel, which has the focus.
func (w *Workbench) confirmDialog(c *ui.Context, p *theme.Palette) {
	req := w.confirm
	if req == nil {
		return
	}
	var names []string
	canSave := true
	onlySnippets := len(req.dirty) == 1
	for _, id := range req.dirty {
		if t := w.tab(id); t != nil {
			names = append(names, t.name())
			if t.kind == kindSnippets {
				canSave = canSave && w.canSaveSnippetsPage()
			} else {
				onlySnippets = false
				canSave = canSave && t.canSaveOriginal() && (!t.conflict || t.deleted)
			}
		}
	}
	saveDefault := canSave && onlySnippets
	ui.DialogBase(c.Key("confirm-close"), &req.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.DialogWidth).MaxWidthPercent(theme.SetupDialogMaxWidthPercent).
			Padding(theme.Space20).Gap(theme.Space8).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(ui.RoleAlertDialog).Label(locales.ConfirmCloseLabel())
		panel.Children(func() {
			title := locales.ConfirmCloseOne(firstOr(names, ""))
			if len(names) > 1 {
				title = locales.ConfirmCloseMany(len(names))
			}
			ui.Text(c, title).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).TextColor(p.Text)
			ui.Text(c, locales.ConfirmCloseHint()).FontSize(theme.FontUI).TextColor(p.Text2)
			if len(names) > 1 {
				ui.Scroll(c).MaxHeight(theme.DialogListMax).Margin(theme.Space4, 0).
					Padding(theme.Space6, theme.ScrollbarGutter, theme.Space6, theme.Space10).
					Radius(theme.RadiusM).Background(p.Base).Border(theme.Hairline, p.Line).Gap(theme.Space3).
					Children(func() {
						for _, n := range names {
							ui.Text(c, n).FontSize(theme.FontUI).TextColor(p.Text).SingleLine()
						}
					})
			}
			ui.Row(c).Gap(theme.Space8).Margin(theme.Space12, 0, 0, 0).Children(func() {
				textButton(c.Key("confirm-discard"), p, locales.ActionDontSave(), buttonDanger).OnClick(func() {
					w.discardClose(req)
				})
				ui.Spacer(c)
				cancelBtn := textButton(c.Key("confirm-cancel"), p, locales.ActionCancel(), buttonNormal)
				if !saveDefault {
					cancelBtn.AutoFocus()
				}
				cancelBtn.OnClick(func() {
					w.confirm = nil
					req.cancelClose()
				})
				save := locales.ActionSave()
				if len(names) > 1 {
					save = locales.ActionSaveAll()
				}
				saveBtn := setButtonDisabled(textButton(c.Key("confirm-save"), p, save, buttonPrimary), !canSave)
				if saveDefault {
					saveBtn.AutoFocus()
				}
				saveBtn.OnClick(func() { w.saveAndClose(req) })
			})
		})
	})
	if !req.open && w.confirm == req {
		w.confirm = nil
		req.cancelClose()
	}
}

// askRequest is a dialog asking to confirm an action, or, without do,
// telling of a failure.
type askRequest struct {
	title, body string
	// confirm names the action's button, danger colors it as
	// destructive, normal keeps it unaccented; Cancel has the focus.
	// alt and altDo add an optional secondary normal button before confirm.
	confirm string
	danger  bool
	normal  bool
	do      func()
	alt     string
	altDo   func()
	open    bool
}

// askDialog shows the dialog of w.ask.
func (w *Workbench) askDialog(c *ui.Context, p *theme.Palette) {
	req := w.ask
	if req == nil {
		return
	}
	ui.DialogBase(c.Key("ask"), &req.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.ScrimAlpha))
		theme.ShadowDialog.On(panel, p).Width(theme.DialogWidth).MaxWidthPercent(theme.SetupDialogMaxWidthPercent).
			Padding(theme.Space20).Gap(theme.Space8).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).AlignItems(ui.Stretch).
			Role(ui.RoleAlertDialog).Label(req.title)
		panel.Children(func() {
			ui.Text(c, req.title).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).TextColor(p.Text)
			if req.body != "" {
				ui.Text(c, req.body).FontSize(theme.FontUI).TextColor(p.Text2)
			}
			ui.Row(c).Gap(theme.Space8).Margin(theme.Space12, 0, 0, 0).Children(func() {
				ui.Spacer(c)
				if req.do == nil {
					textButton(c.Key("ask-ok"), p, locales.ActionOK(), buttonPrimary).AutoFocus().
						OnClick(func() { w.ask = nil })
					return
				}
				textButton(c.Key("ask-cancel"), p, locales.ActionCancel(), buttonNormal).AutoFocus().
					OnClick(func() { w.ask = nil })
				if req.alt != "" && req.altDo != nil {
					textButton(c.Key("ask-alt"), p, req.alt, buttonNormal).OnClick(func() {
						w.ask = nil
						req.altDo()
					})
				}
				kind := buttonPrimary
				switch {
				case req.danger:
					kind = buttonDanger
				case req.normal:
					kind = buttonNormal
				}
				textButton(c.Key("ask-confirm"), p, req.confirm, kind).OnClick(func() {
					w.ask = nil
					req.do()
				})
			})
		})
	})
	if !req.open && w.ask == req {
		w.ask = nil
	}
}

func firstOr(s []string, def string) string {
	if len(s) == 0 {
		return def
	}
	return s[0]
}

// buttonKind is the look of a text button.
type buttonKind int

const (
	buttonNormal buttonKind = iota
	buttonPrimary
	buttonDanger
	// buttonSmall and buttonSmallPrimary sit in banners.
	buttonSmall
	buttonSmallPrimary
	buttonSmallDisabled
)

// textButton is a button of text, for the main actions of dialogs, pages
// and banners.
func textButton(c *ui.Context, p *theme.Palette, label string, kind buttonKind) ui.Element {
	b := ui.ButtonBase(c).Height(theme.ButtonHeight).Padding(0, theme.Space12).Radius(theme.RadiusM).
		Border(theme.Hairline, p.Line).Background(p.Elev).Label(label)
	if kind >= buttonSmall {
		b.Height(theme.ButtonSmallHeight).Padding(0, theme.Space8).Radius(theme.RadiusS)
	}
	hover := b.Hovered() || b.Pressed()
	color := p.Text
	switch kind {
	case buttonPrimary, buttonSmallPrimary:
		b.Background(p.Accent).BorderColor(p.Accent)
		color = p.OnAccent
		if hover {
			b.Background(p.Hover.Over(p.Accent))
		}
	case buttonSmallDisabled:
		b.Disabled(true)
		color = p.Text3
		hover = false
	case buttonDanger:
		color = p.Deleted
		if hover {
			b.Background(p.ErrSoft.Over(p.Elev))
		}
	default:
		if hover {
			b.Background(p.Hover.Over(p.Elev))
		}
	}
	if kind != buttonSmallDisabled {
		b.Cursor(ui.CursorPointer)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).TextColor(color).SingleLine()
	})
	return b
}

// setButtonDisabled sets disabled on a clickable control and keeps its hover
// cursor aligned with its interactive state: CursorDefault when disabled and
// CursorPointer when enabled.
func setButtonDisabled(el ui.Element, disabled bool) ui.Element {
	el.Disabled(disabled)
	if disabled {
		el.Cursor(ui.CursorDefault)
	} else {
		el.Cursor(ui.CursorPointer)
	}
	return el
}
