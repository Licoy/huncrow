package app

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// menuEntry describes one item, separator, section header, or search box
// in a custom-drawn popup or context menu.
type menuEntry struct {
	Key           string
	Action        string
	Icon          *ui.SVG
	Image         ui.ImageSource
	Label         string
	Subtitle      string
	Shortcut      string
	Note          string
	InlineNote    string
	Tooltip       string
	Tint          ui.Color
	LabelColor    ui.Color
	DimImage      bool
	Strikethrough bool
	Disabled      bool
	Checked       bool
	Selected      bool
	KeepOpen      bool
	Dynamic       func() []menuEntry
	Danger        bool
	Sep           bool
	Header        bool
	Sub           []menuEntry
	Search        *string
	Do            func()
}

// popupMenuOptions configures placement and sizing of an anchored popup menu.
type popupMenuOptions struct {
	ID           string
	At, Self     ui.Anchor
	MarginTop    float32
	MarginRight  float32
	MarginBottom float32
	MarginLeft   float32
	MinWidth     float32
	MaxWidth     float32
	MaxHeight    float32
	OnClose      func()
}

// menuVirtualListThreshold bounds when scrollable popup menus switch from
// synchronous ui.Scroll (which measures all items immediately on frame 1 and
// after dynamic updates) to virtualized ui.List. Menus above this count exceed
// MenuMaxHeight anyway, while smaller dynamic/async menus re-measure cleanly.
const menuVirtualListThreshold = 32

// popupMenuState holds the active custom-drawn popup or context menu of the
// workbench. Only one menu is open at a time.
type popupMenuState struct {
	id              string
	ctx             bool
	pointerContext  bool
	openGen         uint64
	passActivated   bool
	x, y            float32
	entries         []menuEntry
	onClose         func()
	subIdx          int
	hi              int
	subHi           int
	inSub           bool
	kbNav           bool
	kbPtrSet        bool
	kbPtrOver       bool
	kbPtrX, kbPtrY  float32
	subKbPtrSet     bool
	subKbPtrOver    bool
	subKbPtrX       float32
	subKbPtrY       float32
	lastPtrHover    int
	lastSubPtrHover int
	listState       ui.ListState
	scrollState     ui.ScrollState
	scrollReveal    bool
	subScrollState  ui.ScrollState
	subScrollReveal bool
	listSig         string
	listMinW        float32
	searchLast      string
	justOpened      bool
	panelHandle     ui.Handle
	searchHandle    ui.Handle
}

type popupMenuSession struct {
	gen uint64
	id  string
	ctx bool
}

func (w *Workbench) popupMenuSession() popupMenuSession {
	return popupMenuSession{gen: w.menu.openGen, id: w.menu.id, ctx: w.menu.ctx}
}

func (w *Workbench) popupMenuSessionOpen(s popupMenuSession) bool {
	return w.menu.openGen == s.gen && w.menu.ctx == s.ctx && (s.ctx || (s.id != "" && w.menu.id == s.id))
}

func (w *Workbench) openAnchoredMenu(id string, onClose func()) {
	if w.menu.onClose != nil && (w.menu.id != id || w.menu.ctx) {
		prev := w.menu.onClose
		w.menu.onClose = nil
		prev()
	}
	w.menu.openGen++
	w.menu.passActivated = false
	w.menu.id = id
	w.menu.ctx = false
	w.menu.entries = nil
	w.menu.onClose = onClose
	w.menu.subIdx = -1
	w.menu.hi = -1
	w.menu.subHi = -1
	w.menu.inSub = false
	w.menu.kbNav = false
	w.menu.kbPtrSet = false
	w.menu.kbPtrOver = false
	w.menu.kbPtrX, w.menu.kbPtrY = 0, 0
	w.menu.subKbPtrSet = false
	w.menu.subKbPtrOver = false
	w.menu.subKbPtrX, w.menu.subKbPtrY = 0, 0
	w.menu.lastPtrHover = -1
	w.menu.lastSubPtrHover = -1
	w.menu.listState = ui.ListState{}
	w.menu.scrollState = ui.ScrollState{}
	w.menu.scrollReveal = false
	w.menu.subScrollState = ui.ScrollState{}
	w.menu.subScrollReveal = false
	w.menu.listSig = ""
	w.menu.listMinW = 0
	w.menu.searchLast = ""
	w.menu.justOpened = true
}

func (w *Workbench) openPointerContextMenu(x, y float32, entries []menuEntry) {
	if len(entries) > 0 {
		w.openContextMenu(x, y, entries)
		w.menu.pointerContext = true
	}
}

func (w *Workbench) openContextMenu(x, y float32, entries []menuEntry) {
	if len(entries) == 0 {
		return
	}
	if w.menu.onClose != nil {
		prev := w.menu.onClose
		w.menu.onClose = nil
		prev()
	}
	w.menu.openGen++
	w.menu.passActivated = false
	w.menu.id = ""
	w.menu.ctx = true
	w.menu.pointerContext = false
	w.menu.x, w.menu.y = x, y
	w.menu.entries = entries
	w.menu.onClose = nil
	w.menu.subIdx = -1
	w.menu.hi = -1
	w.menu.subHi = -1
	w.menu.inSub = false
	w.menu.kbNav = false
	w.menu.kbPtrSet = false
	w.menu.kbPtrOver = false
	w.menu.kbPtrX, w.menu.kbPtrY = 0, 0
	w.menu.subKbPtrSet = false
	w.menu.subKbPtrOver = false
	w.menu.subKbPtrX, w.menu.subKbPtrY = 0, 0
	w.menu.lastPtrHover = -1
	w.menu.lastSubPtrHover = -1
	w.menu.listState = ui.ListState{}
	w.menu.scrollState = ui.ScrollState{}
	w.menu.scrollReveal = false
	w.menu.subScrollState = ui.ScrollState{}
	w.menu.subScrollReveal = false
	w.menu.listSig = ""
	w.menu.listMinW = 0
	w.menu.searchLast = ""
	w.menu.justOpened = true
}

func (w *Workbench) closePopupMenu() {
	onClose := w.menu.onClose
	w.menu.openGen++
	w.menu.passActivated = false
	w.menu.id = ""
	w.menu.ctx = false
	w.menu.entries = nil
	w.menu.onClose = nil
	w.menu.subIdx = -1
	w.menu.hi = -1
	w.menu.subHi = -1
	w.menu.inSub = false
	w.menu.kbNav = false
	w.menu.kbPtrSet = false
	w.menu.kbPtrOver = false
	w.menu.kbPtrX, w.menu.kbPtrY = 0, 0
	w.menu.subKbPtrSet = false
	w.menu.subKbPtrOver = false
	w.menu.subKbPtrX, w.menu.subKbPtrY = 0, 0
	w.menu.lastPtrHover = -1
	w.menu.lastSubPtrHover = -1
	w.menu.listState = ui.ListState{}
	w.menu.scrollState = ui.ScrollState{}
	w.menu.scrollReveal = false
	w.menu.subScrollState = ui.ScrollState{}
	w.menu.subScrollReveal = false
	w.menu.listSig = ""
	w.menu.listMinW = 0
	w.menu.searchLast = ""
	w.menu.justOpened = false
	if onClose != nil {
		onClose()
	}
}

// popupMenu attaches an anchored custom-drawn menu to trigger. Clicking
// trigger toggles the menu; while open, it renders in an overlay anchored to
// trigger.
func (w *Workbench) popupMenu(c *ui.Context, p *theme.Palette, trigger ui.Element, opts popupMenuOptions, build func() []menuEntry) {
	open := !w.menu.ctx && w.menu.id == opts.ID && opts.ID != ""
	trigger.Expanded(open)
	if trigger.IsDisabled() {
		if open {
			w.closePopupMenu()
		}
		return
	}
	if trigger.Clicked() {
		if open {
			w.closePopupMenu()
			return
		}
		w.openAnchoredMenu(opts.ID, opts.OnClose)
		open = true
	}
	if !open {
		return
	}
	if c.Resolve(w.menu.panelHandle).Valid() {
		c.Invalidate()
		return
	}
	entries := build()
	if len(entries) == 0 {
		trigger.Expanded(false)
		w.closePopupMenu()
		return
	}
	ui.Overlay(c, func() {
		w.renderMenuOverlay(c, p, trigger, opts, entries)
	})
}

// contextMenu attaches a custom-drawn context menu to el on right-click
// (or Ctrl-click on macOS) and Shift+F10 / Menu key.
func (w *Workbench) contextMenu(el ui.Element, build func() []menuEntry) {
	w.contextMenuWith(el, nil, build)
}

// contextMenuWith attaches a custom-drawn context menu to el and optionally
// invokes onLeftDown on primary pointer presses directly hitting el.
// Committed bounds are read synchronously during the build pass so no
// ui.Element or *ui.Context is retained by the input callback.
func (w *Workbench) contextMenuWith(el ui.Element, onLeftDown func(ui.InputEvent), build func() []menuEntry) {
	bounds := el.Bounds()
	isDarwin := w.goos == "darwin"
	el.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown {
			if ev.Button == 1 || (isDarwin && ev.Button == 0 && ev.Mods&ui.Ctrl != 0) {
				w.openPointerContextMenu(bounds.X+ev.X, bounds.Y+ev.Y, build())
				return true
			}
			if ev.Button == 0 && onLeftDown != nil {
				onLeftDown(ev)
			}
		}
		if ev.Kind == ui.InputKeyDown && (ev.Key == ui.KeyContextMenu || (ev.Key == ui.KeyF10 && ev.Mods == ui.Shift)) {
			w.openKeyboardContextMenu(bounds, build())
			return true
		}
		return false
	})
	if el.Shortcut(ui.Shift, ui.KeyF10) || el.Shortcut(0, ui.KeyContextMenu) {
		w.openKeyboardContextMenu(bounds, build())
	}
}

func (w *Workbench) openKeyboardContextMenu(bounds ui.Rect, entries []menuEntry) {
	w.openContextMenu(bounds.X+min(bounds.W/2, theme.Space24), bounds.Y+bounds.H, entries)
}

// contextMenuView renders the active window-level context menu overlay, if any.
func (w *Workbench) contextMenuView(c *ui.Context, p *theme.Palette) {
	if !w.menu.ctx || len(w.menu.entries) == 0 {
		return
	}
	if c.Resolve(w.menu.panelHandle).Valid() {
		c.Invalidate()
		return
	}
	opts := popupMenuOptions{
		ID:        "context-menu",
		At:        ui.AnchorTopStart,
		Self:      ui.AnchorTopStart,
		MaxHeight: theme.ContextMenuMaxHeight,
	}
	if w.menu.pointerContext {
		// A second right-click can replace the panel without a closed frame.
		opts.ID += "-" + strconv.FormatUint(w.menu.openGen, 10)
	}
	ui.Overlay(c, func() {
		anchor := ui.Box(c.Key("ctx-menu-anchor")).Absolute().Left(w.menu.x).Top(w.menu.y).
			Size(0, 0).PassThrough()
		w.renderMenuOverlay(c, p, anchor, opts, w.menu.entries)
	})
}

func resolvedMenuEntries(entries []menuEntry) []menuEntry {
	resolved := make([]menuEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Dynamic != nil {
			resolved = append(resolved, resolvedMenuEntries(entry.Dynamic())...)
		} else {
			if len(entry.Sub) != 0 {
				entry.Sub = resolvedMenuEntries(entry.Sub)
			}
			resolved = append(resolved, entry)
		}
	}
	return resolved
}

func (w *Workbench) revealMenuHighlight(useVirtualList, scrollable bool) {
	m := &w.menu
	if m.hi < 0 {
		return
	}
	if useVirtualList {
		m.listState.ScrollIntoView(m.hi)
	} else if scrollable {
		m.scrollReveal = true
	}
}

func (w *Workbench) resetMenuSubScroll() {
	w.menu.subScrollState = ui.ScrollState{}
	w.menu.subScrollReveal = false
	w.menu.subKbPtrSet = false
}

func effectiveMenuMaxHeight(opts popupMenuOptions, winH float32, hasSearch bool) float32 {
	maxH := opts.MaxHeight
	if maxH <= 0 {
		maxH = theme.MenuMaxHeight
	}
	if winH > 0 {
		// Reserve the panel's vertical padding/border, caller margins, window
		// edge clearances, and optional search bar so the menu stays within the
		// viewport even on small windows. MyGo's AttachTo further clamps the
		// panel to the actual space above or below the anchor.
		chrome := 2*theme.Space4 + 2*theme.Hairline + opts.MarginTop + opts.MarginBottom + 2*theme.Space4
		if hasSearch {
			chrome += theme.MenuSearchHeight + theme.Hairline + 4*theme.Space2
		}
		if avail := winH - chrome; avail > 0 && maxH > avail {
			maxH = max(theme.MenuRowHeight, avail)
		}
	}
	return maxH
}

func menuContentHeight(items []menuEntry) float32 {
	if len(items) == 0 {
		return 0
	}
	var total float32
	for i, e := range items {
		if i > 0 {
			total += theme.Space2
		}
		switch {
		case e.Sep:
			total += theme.Hairline + 2*theme.Space3
		case e.Header:
			total += theme.MenuHeaderHeight
		case e.Subtitle != "":
			total += theme.MenuRowHeight + theme.FontCaption + theme.Space4
		default:
			total += theme.MenuRowHeight
		}
	}
	return total
}

func measureVirtualMenuWidth(c *ui.Context, items []menuEntry, hasIcons bool, trailingPad, minW, maxW float32) float32 {
	outer := theme.Space4 + trailingPad + 2*theme.Hairline
	best := minW
	for _, e := range items {
		if e.Sep {
			continue
		}
		var rowW float32
		if e.Header {
			w, _ := c.MeasureText(0, ui.Span{Text: e.Label, Size: theme.FontCaption, Weight: theme.WeightSemibold})
			rowW = outer + 2*theme.Space8 + w
		} else {
			hasSub := len(e.Sub) > 0
			hasTrailing := e.Note != "" || e.Shortcut != "" || hasSub || e.Checked
			children := 2 // label + spacer
			var contentW float32
			if hasIcons || e.Icon != nil || e.Image != nil {
				children++
				contentW += theme.MenuIconCol
			}
			labelW, _ := c.MeasureText(0, ui.Span{Text: e.Label, Size: theme.FontUI})
			if e.Subtitle != "" {
				subW, _ := c.MeasureText(0, ui.Span{Text: e.Subtitle, Size: theme.FontCaption})
				labelW = max(labelW, subW)
			}
			contentW += labelW
			if e.InlineNote != "" {
				children++
				w, _ := c.MeasureText(0, ui.Span{Text: e.InlineNote, Size: theme.FontCaption})
				contentW += w
			}
			if hasTrailing {
				contentW += theme.Space4
			}
			if e.Note != "" {
				children++
				w, _ := c.MeasureText(0, ui.Span{Text: e.Note, Size: theme.FontCaption})
				contentW += w
			}
			if e.Shortcut != "" {
				children++
				w, _ := c.MeasureText(0, ui.Span{Text: formatMenuShortcut(e.Shortcut), Size: theme.FontKbd})
				contentW += w
			}
			if hasSub || e.Checked {
				children++
				contentW += theme.IconSmall
			}
			rowW = outer + 2*theme.Space8 + contentW + float32(children-1)*theme.Space8
		}
		if rowW > best {
			best = rowW
			if best >= maxW {
				return maxW
			}
		}
	}
	return min(best, maxW)
}

func menuItemsLayoutSig(items []menuEntry) string {
	var b strings.Builder
	b.WriteString(strconv.Itoa(len(items)))
	for _, e := range items {
		b.WriteByte('\n')
		b.WriteString(e.Key)
		b.WriteByte('\x00')
		b.WriteString(e.Label)
		b.WriteByte('\x00')
		if e.Subtitle != "" {
			b.WriteByte('s')
		}
		if e.Sep {
			b.WriteByte('-')
		}
		if e.Header {
			b.WriteByte('h')
		}
	}
	return b.String()
}

func (w *Workbench) renderMenuOverlay(c *ui.Context, p *theme.Palette, anchor ui.Element, opts popupMenuOptions, raw []menuEntry) {
	m := &w.menu
	m.passActivated = false
	session := w.popupMenuSession()
	justOpened := m.justOpened
	m.justOpened = false

	searchPtr, searchPlaceholder, rest := extractMenuSearch(resolvedMenuEntries(raw))
	query := ""
	if searchPtr != nil {
		query = *searchPtr
	}
	items := filterMenuEntries(rest, query)
	searchChanged := searchPtr != nil && m.searchLast != query
	if searchChanged {
		m.searchLast = query
		m.hi = firstMenuHighlight(items)
		m.kbNav = m.hi >= 0
		m.kbPtrSet = false
		m.subIdx, m.subHi, m.inSub = -1, -1, false
		w.resetMenuSubScroll()
		m.listState = ui.ListState{}
		m.scrollState = ui.ScrollState{}
		m.scrollReveal = false
		m.listSig = ""
		m.listMinW = 0
	}
	if m.hi >= len(items) || (m.hi >= 0 && !menuEntrySelectable(items[m.hi])) {
		m.hi = -1
	}
	if m.subIdx >= len(items) || (m.subIdx >= 0 && (len(items[m.subIdx].Sub) == 0 || items[m.subIdx].Disabled)) {
		m.subIdx, m.subHi, m.inSub = -1, -1, false
		w.resetMenuSubScroll()
	}

	at, self := opts.At, opts.Self
	if at == 0 && self == 0 {
		at, self = ui.AnchorBottomStart, ui.AnchorTopStart
	}
	minW := opts.MinWidth
	if minW <= 0 {
		minW = theme.MenuMinWidth
	}
	maxW := opts.MaxWidth
	if maxW <= 0 {
		maxW = max(theme.MenuMaxWidth, minW)
	}
	_, winH := c.Size()
	maxH := effectiveMenuMaxHeight(opts, winH, searchPtr != nil)
	hasIcons := menuHasIcons(items)
	useVirtualList := !menuHasSubmenus(items) && len(items) > menuVirtualListThreshold
	trailingPad := theme.Space4
	if useVirtualList || m.scrollState.MaxY > 0 || menuContentHeight(items) > maxH {
		trailingPad = theme.ScrollbarGutter
	}
	if useVirtualList {
		sig := menuItemsLayoutSig(items)
		if m.listSig != sig {
			m.listSig = sig
			m.listState = ui.ListState{}
			m.listMinW = measureVirtualMenuWidth(c, items, hasIcons, trailingPad, minW, maxW)
			c.Invalidate()
		}
		if m.listMinW > minW {
			minW = min(m.listMinW, maxW)
		}
	} else {
		m.listSig = ""
		m.listMinW = 0
	}

	panel := ui.Column(c.Key("popup-menu-panel-"+opts.ID)).Bind(&m.panelHandle).
		AttachTo(anchor, at, self).
		Margin(opts.MarginTop, opts.MarginRight, opts.MarginBottom, opts.MarginLeft).
		MinWidth(minW).MaxWidth(maxW).Padding(theme.Space4, 0, theme.Space4, theme.Space4).
		Gap(theme.Space2).AlignItems(ui.Stretch).
		Background(p.Elev).Border(theme.Hairline, p.Line).Radius(theme.RadiusL).
		Focusable().FocusRing(false).Role(ui.RoleMenu)
	theme.ShadowPopover.On(panel, p)
	if session.ctx && m.pointerContext && !c.Preferences().ReduceMotion {
		panel.Transition(ui.ElementTransition{
			Duration: theme.ContextMenuFadeIn,
			Enter:    &ui.Motion{},
			Shadows:  true, // An empty property set also animates position and size.
		})
	}
	ptrX, ptrY, ptrOver := panel.PointerPosition()
	if m.kbNav && !m.kbPtrSet {
		m.kbPtrSet = true
		m.kbPtrOver, m.kbPtrX, m.kbPtrY = ptrOver, ptrX, ptrY
	}
	ptrMoved := !m.kbNav || (ptrOver && (!m.kbPtrOver || ptrX != m.kbPtrX || ptrY != m.kbPtrY))

	var subAnchor ui.Element
	var subEntries []menuEntry
	var subTriggerIdx int
	curPtrHover := -1
	curSubPtrHover := -1

	panel.Children(func() {
		if searchPtr != nil {
			w.menuSearchBar(c, p, session, searchPtr, searchPlaceholder, items, useVirtualList, ptrOver, ptrX, ptrY)
			ui.Box(c).Height(theme.Hairline).Background(p.Line).Shrink(0).
				Margin(theme.Space2, theme.Space8, theme.Space2, theme.Space4)
		}
		if len(items) == 0 {
			ui.Row(c).Height(theme.MenuRowHeight).Padding(0, theme.Space8).Margin(0, theme.Space4, 0, 0).Children(func() {
				ui.Text(c, locales.MenuNoMatch()).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine()
			})
			return
		}
		if useVirtualList {
			ui.List(c.Key("popup-menu-list-"+opts.ID), &m.listState, len(items)).
				MaxHeight(maxH).MinHeight(0).Shrink(1).Padding(0, trailingPad, 0, 0).Rows(func(row ui.ListRow) {
				idx := row.Index
				ui.Column(row.Context).Padding(theme.Space1, 0).AlignItems(ui.Stretch).Children(func() {
					rc := row.Context
					if items[idx].Key != "" {
						rc = rc.Key(items[idx].Key)
					}
					r := w.menuItemRow(rc, p, session, items[idx], idx, false, hasIcons, row.Hovered(), ptrMoved, &curPtrHover)
					if idx == m.hi && !items[idx].Disabled && !m.inSub {
						panel.ActiveDescendant(r)
					}
				})
			})
			return
		}
		ui.Scroll(c.Key("popup-menu-scroll-"+opts.ID)).TrackScroll(&m.scrollState).
			MaxHeight(maxH).MinHeight(0).Shrink(1).Padding(0, trailingPad, 0, 0).Children(func() {
			ui.Column(c).Gap(theme.Space2).AlignItems(ui.Stretch).Children(func() {
				for i, e := range items {
					rc := c.Key(i)
					if e.Key != "" {
						rc = c.Key(e.Key)
					}
					r := w.menuItemRow(rc, p, session, e, i, false, hasIcons, false, ptrMoved, &curPtrHover)
					if i == m.hi && !e.Disabled && !m.inSub {
						panel.ActiveDescendant(r)
						if m.scrollReveal {
							m.scrollReveal = false
							r.ScrollIntoView()
						}
					}
					if i == m.subIdx && len(e.Sub) > 0 && !e.Disabled {
						subAnchor = r
						subEntries = e.Sub
						subTriggerIdx = i
					}
				}
			})
		})
	})

	if justOpened && searchPtr == nil {
		m.panelHandle.Focus(c)
	}

	// Render level-1 submenu if still active after building all main rows.
	var subPtrOver bool
	var subPtrX, subPtrY float32
	if m.subIdx == subTriggerIdx && subAnchor.Valid() && len(subEntries) > 0 {
		subPtrOver, subPtrX, subPtrY = w.renderSubmenuPanel(c, p, session, subAnchor, subTriggerIdx, subEntries, trailingPad, maxH, &curSubPtrHover)
	} else {
		subEntries = nil
	}

	m.lastPtrHover = curPtrHover
	m.lastSubPtrHover = curSubPtrHover
	if !m.kbNav && curPtrHover < 0 && curSubPtrHover < 0 && m.subIdx < 0 {
		m.hi = -1
		m.subHi = -1
		m.inSub = false
	}

	// Keyboard navigation when the panel (not a search input) has focus.
	if searchPtr == nil {
		w.handleMenuKeys(c, panel, items, subEntries, useVirtualList, ptrOver, ptrX, ptrY, subPtrOver, subPtrX, subPtrY)
	}

	if panel.OverlayShortcut(0, ui.KeyEscape) || (!justOpened && panel.PressedOutside()) {
		w.closePopupMenu()
	}
}

func (w *Workbench) menuSearchBar(c *ui.Context, p *theme.Palette, session popupMenuSession, query *string, placeholder string, items []menuEntry, useVirtualList, ptrOver bool, ptrX, ptrY float32) {
	m := &w.menu
	box := ui.Row(c).Height(theme.MenuSearchHeight).Padding(0, theme.Space8).Gap(theme.Space6).
		Margin(0, theme.Space4, 0, 0).Radius(theme.RadiusS).Background(p.Base).Border(theme.Hairline, p.Line).Shrink(0)
	if m.searchHandle.Focused(c) {
		box.BorderColor(p.Accent)
	}
	box.Children(func() {
		ui.Icon(c, icons.Search).FontSize(theme.SearchInputIcon).TextColor(p.Text3).Shrink(0)
		in := w.textInputBase(c.Key("menu-search-input"), query).Bind(&m.searchHandle).
			Grow(1).MinWidth(0).FontSize(theme.FontUI).TextColor(p.Text).
			Placeholder(placeholder).PlaceholderColor(p.Text3).Label(placeholder).AutoFocus()
		if *query != "" {
			clearBtn := IconButton{Icon: icons.Close, Label: locales.ActionClearResults(), Size: Compact, Quiet: true}.
				Build(c.Key("menu-search-clear"))
			clearBtn.OnClick(func() {
				if !w.popupMenuSessionOpen(session) {
					return
				}
				*query = ""
				m.searchHandle.Focus(c)
			})
		}
		switch {
		case in.Shortcut(0, ui.KeyDown):
			m.kbNav = true
			m.kbPtrSet = true
			m.kbPtrOver, m.kbPtrX, m.kbPtrY = ptrOver, ptrX, ptrY
			m.hi = nextMenuHighlight(items, m.hi, 1)
			w.revealMenuHighlight(useVirtualList, true)
			c.Invalidate()
		case in.Shortcut(0, ui.KeyUp):
			m.kbNav = true
			m.kbPtrSet = true
			m.kbPtrOver, m.kbPtrX, m.kbPtrY = ptrOver, ptrX, ptrY
			m.hi = nextMenuHighlight(items, m.hi, -1)
			w.revealMenuHighlight(useVirtualList, true)
			c.Invalidate()
		case in.Submitted():
			if m.hi >= 0 && m.hi < len(items) && menuEntrySelectable(items[m.hi]) {
				m.passActivated = true
				item := items[m.hi]
				do := item.Do
				if !item.KeepOpen {
					w.closePopupMenu()
				}
				if do != nil {
					do()
				}
			}
		case in.Shortcut(0, ui.KeyEscape):
			w.closePopupMenu()
		}
	})
}

func (w *Workbench) renderSubmenuPanel(c *ui.Context, p *theme.Palette, session popupMenuSession, anchor ui.Element, parentIdx int, entries []menuEntry, parentTrailingPad, maxH float32, ptrHover *int) (ptrOver bool, ptrX, ptrY float32) {
	m := &w.menu
	hasIcons := menuHasIcons(entries)
	trailingPad := theme.Space4
	if m.subScrollState.MaxY > 0 || menuContentHeight(entries) > maxH {
		trailingPad = theme.ScrollbarGutter
	}
	subPanel := ui.Column(c.Key("popup-submenu-"+strconv.Itoa(parentIdx))).
		AttachTo(anchor, ui.AnchorTopEnd, ui.AnchorTopStart).
		Margin(0, 0, 0, parentTrailingPad+theme.Space2).
		MinWidth(theme.MenuMinWidth).MaxWidth(theme.MenuMaxWidth).
		Padding(theme.Space4, 0, theme.Space4, theme.Space4).Gap(theme.Space2).
		AlignItems(ui.Stretch).Background(p.Elev).Border(theme.Hairline, p.Line).Radius(theme.RadiusL).
		Role(ui.RoleMenu)
	theme.ShadowPopover.On(subPanel, p)
	ptrX, ptrY, ptrOver = subPanel.PointerPosition()
	if m.kbNav && !m.subKbPtrSet {
		m.subKbPtrSet = true
		m.subKbPtrOver, m.subKbPtrX, m.subKbPtrY = ptrOver, ptrX, ptrY
	}
	ptrMoved := !m.kbNav || (ptrOver && (!m.subKbPtrOver || ptrX != m.subKbPtrX || ptrY != m.subKbPtrY))
	subPanel.Children(func() {
		ui.Scroll(c.Key("popup-submenu-scroll-"+strconv.Itoa(parentIdx))).TrackScroll(&m.subScrollState).
			MaxHeight(maxH).MinHeight(0).Shrink(1).Padding(0, trailingPad, 0, 0).Children(func() {
			ui.Column(c).Gap(theme.Space2).AlignItems(ui.Stretch).Children(func() {
				for i, e := range entries {
					rc := c.Key(i)
					if e.Key != "" {
						rc = c.Key(e.Key)
					}
					r := w.menuItemRow(rc, p, session, e, i, true, hasIcons, false, ptrMoved, ptrHover)
					if i == m.subHi && !e.Disabled && m.inSub {
						subPanel.ActiveDescendant(r)
						if m.subScrollReveal {
							m.subScrollReveal = false
							r.ScrollIntoView()
						}
					}
				}
			})
		})
	})
	return ptrOver, ptrX, ptrY
}

func (w *Workbench) menuItemRow(c *ui.Context, p *theme.Palette, session popupMenuSession, e menuEntry, idx int, isSub bool, reserveIcon bool, rowHovered bool, ptrMoved bool, ptrHover *int) ui.Element {
	if e.Sep {
		return ui.Box(c).Height(theme.Hairline).Margin(theme.Space3, theme.Space6).Background(p.Line).Shrink(0)
	}
	if e.Header {
		return ui.Row(c).Height(theme.MenuHeaderHeight).Padding(theme.Space4, theme.Space8, 0, theme.Space8).
			Role(ui.RoleHeading).Shrink(0).Children(func() {
			ui.Text(c, e.Label).FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).
				TextColor(p.Text3).SingleLine()
		})
	}
	m := &w.menu
	hasSub := len(e.Sub) > 0
	disabledTip := ""
	if e.Disabled {
		disabledTip = e.Tooltip
		if disabledTip == "" {
			disabledTip = e.InlineNote
		}
		if disabledTip == "" {
			disabledTip = e.Note
		}
	}
	buildRow := func(c *ui.Context) ui.Element {
		row := ui.ButtonBase(c).Padding(0, theme.Space8).Gap(theme.Space8).
			Radius(theme.RadiusS).Justify(ui.Start).Role(ui.RoleMenuItem).Label(e.Label).Disabled(e.Disabled)
		if e.Subtitle != "" {
			row.MinHeight(theme.MenuRowHeight).Padding(theme.Space4, theme.Space8)
		} else {
			row.Height(theme.MenuRowHeight)
		}
		if disabledTip != "" {
			row.Description(disabledTip)
		} else if e.Tooltip != "" {
			row.Tooltip(e.Tooltip)
		}
		if !e.Disabled {
			row.Cursor(ui.CursorPointer)
		} else {
			row.Cursor(ui.CursorDefault)
		}
		if e.Checked {
			row.Role(ui.RoleMenuItemCheckBox).Checked(true)
		}
		if e.Selected {
			row.Selected(true)
		}
		hovered := !e.Disabled && (row.Hovered() || rowHovered)
		if hovered {
			*ptrHover = idx
			if ptrMoved {
				wasKb := m.kbNav
				prevSubIdx := m.subIdx
				m.kbNav = false
				m.kbPtrSet = false
				m.subKbPtrSet = false
				if isSub {
					m.inSub = true
					m.subHi = idx
				} else {
					m.inSub = false
					m.hi = idx
					if hasSub {
						if m.subIdx != idx {
							w.resetMenuSubScroll()
						}
						m.subIdx = idx
						m.subHi = -1
					} else if m.subIdx >= 0 {
						m.subIdx = -1
						m.subHi = -1
						w.resetMenuSubScroll()
					}
				}
				if wasKb || prevSubIdx != m.subIdx {
					c.Invalidate()
				}
			}
		}
		if hasSub {
			row.Expanded(!isSub && m.subIdx == idx)
		}
		active := menuItemActive(m, idx, isSub, hasSub, e.Disabled, hovered)

		iconColor := p.Text2
		labelColor := p.Text
		noteColor := p.Text3
		switch {
		case e.Disabled:
			iconColor, labelColor, noteColor = p.Text3, p.Text3, p.Text3
		case e.Danger:
			iconColor, labelColor = p.Deleted, p.Deleted
		case e.Selected:
			iconColor, labelColor = p.AccentText, p.AccentText
		default:
			if e.Tint.A > 0 {
				iconColor = e.Tint
			}
			if e.LabelColor.A > 0 {
				labelColor = e.LabelColor
			}
		}
		switch {
		case e.Selected && !e.Disabled && active:
			row.Background(p.Hover.Over(p.Select))
		case e.Selected && !e.Disabled:
			row.Background(p.Select)
		case active:
			row.Background(p.Hover)
		case e.Selected:
			row.Background(ui.Transparent)
		}

		hasTrailing := e.Note != "" || e.Shortcut != "" || hasSub || e.Checked
		row.Children(func() {
			if reserveIcon || e.Icon != nil || e.Image != nil {
				ui.Row(c).Size(theme.MenuIconCol, theme.MenuIconCol).Center().Shrink(0).Children(func() {
					switch {
					case e.Image != nil:
						img := ui.Image(c, e.Image).Size(theme.MenuIconCol, theme.MenuIconCol).TextColor(iconColor)
						if e.DimImage {
							img.Opacity(theme.TreeIgnoredIconAlpha)
						}
					case e.Icon != nil:
						ui.Icon(c, e.Icon).FontSize(theme.IconSize).TextColor(iconColor)
					}
				})
			}
			if e.Subtitle != "" {
				ui.Column(c).MinWidth(0).Shrink(1).Gap(theme.Space1).AlignItems(ui.Start).Children(func() {
					lbl := ui.Text(c, e.Label).FontSize(theme.FontUI).TextColor(labelColor).SingleLine().MinWidth(0)
					if e.Strikethrough {
						lbl.Strikethrough()
					}
					ui.Text(c, e.Subtitle).FontSize(theme.FontCaption).TextColor(noteColor).SingleLine().MinWidth(0)
				})
			} else {
				lbl := ui.Text(c, e.Label).FontSize(theme.FontUI).TextColor(labelColor).SingleLine().MinWidth(0).Shrink(1)
				if e.Strikethrough {
					lbl.Strikethrough()
				}
			}
			if e.InlineNote != "" {
				ui.Text(c, e.InlineNote).FontSize(theme.FontCaption).TextColor(noteColor).SingleLine().MinWidth(0).Shrink(1)
			}
			spacer := ui.Spacer(c)
			if hasTrailing {
				spacer.MinWidth(theme.Space4)
			}
			if e.Note != "" {
				ui.Text(c, e.Note).FontSize(theme.FontCaption).TextColor(noteColor).SingleLine().Shrink(0)
			}
			if e.Shortcut != "" {
				ui.Text(c, formatMenuShortcut(e.Shortcut)).FontSize(theme.FontKbd).TextColor(noteColor).SingleLine().Shrink(0)
			}
			switch {
			case hasSub:
				ui.Icon(c, icons.ChevronRight).FontSize(theme.IconSmall).TextColor(noteColor).Shrink(0)
			case e.Checked:
				ui.Icon(c, icons.Check).FontSize(theme.IconSmall).TextColor(p.AccentText).Shrink(0)
			}
		})

		if !e.Disabled {
			row.OnClick(func() {
				if m.passActivated || !w.popupMenuSessionOpen(session) {
					return
				}
				if hasSub && !isSub {
					if m.subIdx != idx {
						w.resetMenuSubScroll()
					}
					m.subIdx = idx
					m.hi = idx
					m.inSub = true
					m.subHi = firstMenuHighlight(e.Sub)
					m.subScrollReveal = m.subHi >= 0
				} else {
					do := e.Do
					if !e.KeepOpen {
						w.closePopupMenu()
					}
					if do != nil {
						do()
					}
				}
			})
		}
		return row
	}
	if disabledTip != "" {
		var row ui.Element
		wrap := ui.Row(c).FillWidth().AlignItems(ui.Stretch).Tooltip(disabledTip)
		wrap.Children(func() {
			row = buildRow(c.Key("item")).Grow(1).MinWidth(0)
		})
		return row
	}
	return buildRow(c)
}

func (w *Workbench) handleMenuKeys(c *ui.Context, panel ui.Element, items, subItems []menuEntry, useVirtualList, ptrOver bool, ptrX, ptrY float32, subPtrOver bool, subPtrX, subPtrY float32) {
	m := &w.menu
	capturePtr := func() {
		m.kbNav = true
		m.kbPtrSet = true
		m.kbPtrOver, m.kbPtrX, m.kbPtrY = ptrOver, ptrX, ptrY
		if len(subItems) > 0 {
			m.subKbPtrSet = true
			m.subKbPtrOver, m.subKbPtrX, m.subKbPtrY = subPtrOver, subPtrX, subPtrY
		} else {
			m.subKbPtrSet = false
		}
	}
	switch {
	case panel.Shortcut(0, ui.KeyDown):
		capturePtr()
		if m.inSub && len(subItems) > 0 {
			m.subHi = nextMenuHighlight(subItems, m.subHi, 1)
			m.subScrollReveal = m.subHi >= 0
		} else {
			m.hi = nextMenuHighlight(items, m.hi, 1)
			m.subIdx, m.subHi, m.inSub = -1, -1, false
			w.resetMenuSubScroll()
			w.revealMenuHighlight(useVirtualList, true)
		}
		c.Invalidate()
	case panel.Shortcut(0, ui.KeyUp):
		capturePtr()
		if m.inSub && len(subItems) > 0 {
			m.subHi = nextMenuHighlight(subItems, m.subHi, -1)
			m.subScrollReveal = m.subHi >= 0
		} else {
			m.hi = nextMenuHighlight(items, m.hi, -1)
			m.subIdx, m.subHi, m.inSub = -1, -1, false
			w.resetMenuSubScroll()
			w.revealMenuHighlight(useVirtualList, true)
		}
		c.Invalidate()
	case panel.Shortcut(0, ui.KeyRight):
		if !m.inSub && m.hi >= 0 && m.hi < len(items) && len(items[m.hi].Sub) > 0 && !items[m.hi].Disabled {
			capturePtr()
			if m.subIdx != m.hi {
				w.resetMenuSubScroll()
			}
			m.subIdx = m.hi
			m.inSub = true
			m.subHi = firstMenuHighlight(items[m.hi].Sub)
			m.subScrollReveal = m.subHi >= 0
			c.Invalidate()
		}
	case panel.Shortcut(0, ui.KeyLeft):
		if m.inSub || m.subIdx >= 0 {
			capturePtr()
			m.inSub = false
			m.subIdx = -1
			m.subHi = -1
			w.resetMenuSubScroll()
			c.Invalidate()
		}
	case panel.Shortcut(0, ui.KeyEnter), panel.Shortcut(0, ui.KeySpace):
		w.activateHighlightedMenuItem(c, items, subItems)
	}
}

func (w *Workbench) activateHighlightedMenuItem(c *ui.Context, items, subItems []menuEntry) {
	m := &w.menu
	if m.inSub && m.subHi >= 0 && m.subHi < len(subItems) && menuEntrySelectable(subItems[m.subHi]) {
		m.passActivated = true
		item := subItems[m.subHi]
		do := item.Do
		if !item.KeepOpen {
			w.closePopupMenu()
		}
		if do != nil {
			do()
		}
	} else if m.hi >= 0 && m.hi < len(items) && menuEntrySelectable(items[m.hi]) {
		if len(items[m.hi].Sub) > 0 {
			m.passActivated = true
			m.kbNav = true
			if m.subIdx != m.hi {
				w.resetMenuSubScroll()
			}
			m.subIdx = m.hi
			m.inSub = true
			m.subHi = firstMenuHighlight(items[m.hi].Sub)
			m.subScrollReveal = m.subHi >= 0
			c.Invalidate()
		} else {
			m.passActivated = true
			item := items[m.hi]
			do := item.Do
			if !item.KeepOpen {
				w.closePopupMenu()
			}
			if do != nil {
				do()
			}
		}
	}
}

// formatMenuShortcut inserts a thin space after macOS modifier symbols
// (⌃, ⌥, ⇧, ⌘) before the following glyph so symbols like "⌘⌫" or "⇧⌘P"
// never visually collide in proportional UI fonts. Non-macOS strings such
// as "Ctrl+K S" are returned unchanged.
func formatMenuShortcut(s string) string {
	if !strings.ContainsAny(s, "⌃⌥⇧⌘") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 6)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		b.WriteRune(r)
		i += size
		if isMacModSymbol(r) && i < len(s) {
			next, _ := utf8.DecodeRuneInString(s[i:])
			if !unicode.IsSpace(next) {
				b.WriteRune('\u2009')
			}
		}
	}
	return b.String()
}

func isMacModSymbol(r rune) bool {
	switch r {
	case '⌃', '⌥', '⇧', '⌘':
		return true
	}
	return false
}

// menuItemActive reports whether menu row idx should paint in its active/hover
// state. In pointer mode (!m.kbNav), only the currently hovered item (or the
// parent item of an open submenu) is active, so moving off an item clears its
// highlight immediately with zero retention. In keyboard mode (m.kbNav), only
// the keyboard-focused index (and open submenu parent) is active.
func menuItemActive(m *popupMenuState, idx int, isSub, hasSub, disabled, hovered bool) bool {
	if disabled {
		return false
	}
	if m.kbNav {
		return (!isSub && (m.hi == idx || (hasSub && m.subIdx == idx))) ||
			(isSub && m.inSub && m.subHi == idx)
	}
	return hovered || (!isSub && hasSub && m.subIdx == idx)
}

func menuEntrySelectable(e menuEntry) bool {
	return !e.Sep && !e.Header && e.Search == nil && !e.Disabled
}

func firstMenuHighlight(entries []menuEntry) int {
	for i, e := range entries {
		if menuEntrySelectable(e) {
			return i
		}
	}
	return -1
}

func nextMenuHighlight(entries []menuEntry, cur, step int) int {
	n := len(entries)
	if n == 0 {
		return -1
	}
	if cur < 0 || cur >= n {
		if step >= 0 {
			return firstMenuHighlight(entries)
		}
		for i := n - 1; i >= 0; i-- {
			if menuEntrySelectable(entries[i]) {
				return i
			}
		}
		return -1
	}
	for i := 1; i <= n; i++ {
		next := ((cur+step*i)%n + n) % n
		if menuEntrySelectable(entries[next]) {
			return next
		}
	}
	return -1
}

func extractMenuSearch(entries []menuEntry) (search *string, placeholder string, rest []menuEntry) {
	rest = make([]menuEntry, 0, len(entries))
	for _, e := range entries {
		if e.Search != nil && search == nil {
			search = e.Search
			placeholder = e.Label
			continue
		}
		rest = append(rest, e)
	}
	return search, placeholder, rest
}

func menuHasIcons(entries []menuEntry) bool {
	for _, e := range entries {
		if e.Icon != nil || e.Image != nil {
			return true
		}
	}
	return false
}

func menuHasSubmenus(entries []menuEntry) bool {
	for _, e := range entries {
		if len(e.Sub) > 0 {
			return true
		}
	}
	return false
}

// filterMenuEntries filters entries by query (case-insensitive substring match
// on Label, Note, InlineNote), keeping only section headers that still have
// matching entries beneath them and removing redundant separators.
func filterMenuEntries(entries []menuEntry, query string) []menuEntry {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return cleanMenuSeparators(entries)
	}
	var out []menuEntry
	var pendingHeader *menuEntry
	for _, e := range entries {
		switch {
		case e.Sep:
			pendingHeader = nil
		case e.Header:
			h := e
			pendingHeader = &h
		default:
			if strings.Contains(strings.ToLower(e.Label), q) ||
				strings.Contains(strings.ToLower(e.Note), q) ||
				strings.Contains(strings.ToLower(e.InlineNote), q) {
				if pendingHeader != nil {
					if len(out) > 0 {
						out = append(out, menuEntry{Sep: true})
					}
					out = append(out, *pendingHeader)
					pendingHeader = nil
				}
				out = append(out, e)
			}
		}
	}
	return cleanMenuSeparators(out)
}

func cleanMenuSeparators(entries []menuEntry) []menuEntry {
	var out []menuEntry
	for _, e := range entries {
		if e.Sep {
			if len(out) == 0 || out[len(out)-1].Sep {
				continue
			}
		}
		out = append(out, e)
	}
	for len(out) > 0 && out[len(out)-1].Sep {
		out = out[:len(out)-1]
	}
	return out
}
