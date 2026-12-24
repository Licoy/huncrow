package app

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	mygomd "github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/Licoy/huncrow/internal/csvtable"
	"github.com/Licoy/huncrow/internal/icons"
	mdpkg "github.com/Licoy/huncrow/internal/markdown"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// markdownMode selects how a Markdown-capable text tab is displayed.
type markdownMode int

const (
	mdModeEdit markdownMode = iota
	mdModeSplit
	mdModePreview
)

var markdownPreviewWidthModes = [...]string{
	settings.MarkdownPreviewWidthAuto,
	settings.MarkdownPreviewWidthFull,
	settings.MarkdownPreviewWidthCustom,
}

type mdWidthPopoverState struct {
	open      bool
	dragging  bool
	dirty     bool
	modeIdx   int
	seenMode  string
	sliderVal float64
	inputVal  float64
	seenWidth int
}

// defaultMarkdownOpenMode maps the markdown.openMode setting to a markdownMode.
func defaultMarkdownOpenMode(setting string) markdownMode {
	switch setting {
	case settings.MarkdownOpenModePreview:
		return mdModePreview
	case settings.MarkdownOpenModeSplit:
		return mdModeSplit
	default:
		return mdModeEdit
	}
}

func (w *Workbench) initialMarkdownMode(path string) markdownMode {
	if isSVGPath(path) {
		return mdModePreview
	}
	if !mdpkg.IsMarkdownPath(path) {
		return mdModeEdit
	}
	return defaultMarkdownOpenMode(w.set.MarkdownOpenMode)
}

// Snapshot the default when creating the tab. Reloading or refreshing headings
// must keep the tab's choice, even if the setting has changed in the meantime.
func (w *Workbench) initialMarkdownOutline(path string) *bool {
	if w.set.MarkdownOpenOutline && mdpkg.IsMarkdownPath(path) {
		return new(true)
	}
	return nil
}

// markdownModeName is the session name of the mode of a tab of path. An SVG
// names its source edit, because it opens in preview.
func markdownModeName(path string, mode markdownMode) string {
	switch mode {
	case mdModePreview:
		return settings.MarkdownOpenModePreview
	case mdModeSplit:
		return settings.MarkdownOpenModeSplit
	default:
		if isSVGPath(path) {
			return settings.MarkdownOpenModeEdit
		}
		return ""
	}
}

func parseMarkdownModeForPath(path, name string) markdownMode {
	if isSVGPath(path) && name == "" {
		return mdModePreview
	}
	if !mdpkg.IsMarkdownPath(path) && !isSVGPath(path) && !csvtable.IsTablePath(path) {
		return mdModeEdit
	}
	return defaultMarkdownOpenMode(name)
}

// ensureMarkdownSourceVisible switches t out of fullscreen preview so source
// editing or caret positioning is visible, while keeping split preview intact.
func ensureMarkdownSourceVisible(t *docTab) {
	if t != nil && t.mdMode == mdModePreview {
		t.mdMode = mdModeEdit
	}
}

func normalizeMarkdownPreviewWidthMode(mode string) string {
	switch mode {
	case settings.MarkdownPreviewWidthFull, settings.MarkdownPreviewWidthCustom:
		return mode
	default:
		return settings.MarkdownPreviewWidthAuto
	}
}

func markdownPreviewWidthModeIndex(mode string) int {
	switch normalizeMarkdownPreviewWidthMode(mode) {
	case settings.MarkdownPreviewWidthFull:
		return 1
	case settings.MarkdownPreviewWidthCustom:
		return 2
	default:
		return 0
	}
}

func clampMarkdownPreviewWidth(width int) int {
	if width <= 0 {
		return settings.DefaultMarkdownPreviewWidth
	}
	return min(max(width, settings.MinMarkdownPreviewWidth), settings.MaxMarkdownPreviewWidth)
}

// resolveMarkdownPreviewMaxWidth returns the maximum content width in DIPs
// for fullscreen Markdown preview, or 0 for full-width layout.
func resolveMarkdownPreviewMaxWidth(mode string, customWidth int, paneWidth float32) float32 {
	switch normalizeMarkdownPreviewWidthMode(mode) {
	case settings.MarkdownPreviewWidthFull:
		return 0
	case settings.MarkdownPreviewWidthCustom:
		return float32(clampMarkdownPreviewWidth(customWidth))
	default:
		avail := paneWidth - 2*theme.MarkdownPadX - theme.ScrollbarGutter
		if avail <= 0 {
			return theme.MarkdownMaxWidth
		}
		return min(max(avail*theme.MarkdownAutoWidthRatio, theme.MarkdownMaxWidth), theme.MarkdownAutoMaxWidth)
	}
}

func (w *Workbench) bumpMarkdownPreviewWidth() {
	w.mdWidthVer++
	if w.win != nil {
		w.win.Invalidate()
	}
}

func (w *Workbench) setMarkdownPreviewWidthMode(mode string) {
	next := normalizeMarkdownPreviewWidthMode(mode)
	if w.set.MarkdownPreviewWidthMode == next {
		return
	}
	w.set.MarkdownPreviewWidthMode = next
	if next == settings.MarkdownPreviewWidthCustom {
		w.set.MarkdownPreviewWidth = clampMarkdownPreviewWidth(w.set.MarkdownPreviewWidth)
	}
	w.bumpMarkdownPreviewWidth()
	w.commitSettings()
}

func (w *Workbench) setMarkdownPreviewWidth(width int, commit bool) {
	next := clampMarkdownPreviewWidth(width)
	if w.set.MarkdownPreviewWidth != next {
		w.set.MarkdownPreviewWidth = next
		w.bumpMarkdownPreviewWidth()
	}
	if commit {
		w.commitSettings()
	}
}

func markdownWidthSummary(mode string, width int) string {
	switch normalizeMarkdownPreviewWidthMode(mode) {
	case settings.MarkdownPreviewWidthFull:
		return locales.SettingMarkdownWidthFull()
	case settings.MarkdownPreviewWidthCustom:
		return strconv.Itoa(clampMarkdownPreviewWidth(width)) + " " + locales.MarkdownWidthUnitPx()
	default:
		return locales.SettingMarkdownWidthAuto()
	}
}

// isMarkdownTab reports whether t can use Markdown preview (by file extension
// or by manually selecting the Markdown language mode).
func isMarkdownTab(t *docTab) bool {
	if t == nil || t.kind != kindText || t.st == nil {
		return false
	}
	if mdpkg.IsMarkdownPath(t.path) {
		return true
	}
	if l := t.st.Buffer.Language(); l != nil && strings.EqualFold(l.Name, "Markdown") {
		return true
	}
	return false
}

// setMarkdownMode switches t to mode when t supports Markdown or SVG preview.
func (w *Workbench) setMarkdownMode(t *docTab, mode markdownMode) {
	if !isPreviewTab(t) {
		return
	}
	if t.mdMode != mode {
		t.mdMode = mode
		t.mdSyncInit = false
		t.mdSyncSuppress = false
		t.mdLastAutoPaneW = 0
	}
}

// toggleMarkdownSplit toggles t between side-by-side split preview and source edit.
func (w *Workbench) toggleMarkdownSplit(t *docTab) {
	if !isPreviewTab(t) {
		return
	}
	if t.mdMode == mdModeSplit {
		w.setMarkdownMode(t, mdModeEdit)
	} else {
		w.setMarkdownMode(t, mdModeSplit)
	}
}

// toggleMarkdownPreview toggles t between fullscreen preview and source edit.
func (w *Workbench) toggleMarkdownPreview(t *docTab) {
	if !isPreviewTab(t) {
		return
	}
	if t.mdMode == mdModePreview {
		w.setMarkdownMode(t, mdModeEdit)
	} else {
		w.setMarkdownMode(t, mdModePreview)
	}
}

// markdownTheme returns a cached MyGo Markdown theme built from palette p and
// the user's editor font settings.
func (w *Workbench) markdownTheme(p *theme.Palette) *mygomd.Theme {
	cf := w.codeFont()
	bodySize := theme.FontMarkdownBody
	if w.set.EditorFontSize > 0 {
		bodySize = max(theme.FontUI, w.set.EditorFontSize+1.5)
	}
	if w.mdThemeCached != nil && w.mdThemeDark == p.Dark && w.mdThemeFont == cf.Family &&
		w.mdThemeSize == bodySize && w.themes.mdThemeVer == w.themes.version && w.themes.mdThemePal == *p {
		return w.mdThemeCached
	}
	w.mdThemeDark = p.Dark
	w.mdThemeFont = cf.Family
	w.mdThemeSize = bodySize
	w.themes.mdThemeVer = w.themes.version
	w.themes.mdThemePal = *p
	w.mdThemeCached = theme.Markdown(p, bodySize, cf.Family)
	return w.mdThemeCached
}

// markdownOptions returns the persistent MyGo markdown.Options for t, keeping
// the image cache alive across frames while refreshing theme and callbacks.
func (w *Workbench) markdownOptions(p *theme.Palette, t *docTab) *mygomd.Options {
	dir := ""
	if t.path != "" {
		dir = t.pathStyle().Dir(t.path)
	}
	if t.mdOpts == nil || t.mdDir != dir || t.mdImageRoot != w.ws || t.mdImageVer != w.mdImageVer {
		t.mdOpts = &mygomd.Options{}
		t.mdDir, t.mdImageRoot, t.mdImageVer = dir, w.ws, w.mdImageVer
	}
	w.populateMarkdownOptions(t.mdOpts, p, t, 1, 0, mdpkg.HTMLAlignNone, 0, "")
	return t.mdOpts
}

func (w *Workbench) populateMarkdownOptions(
	opts *mygomd.Options,
	p *theme.Palette,
	t *docTab,
	startLine, endLine int,
	align mdpkg.HTMLAlign,
	anchorLine int,
	scopeSuffix string,
) {
	th := w.markdownTheme(p)
	opts.Theme = th

	pal := p
	tab := t
	ws := w.ws
	docPath := ""
	if tab != nil {
		docPath = tab.path
	}
	opts.LoadImage = func(source string) (ui.ImageSource, error) {
		return w.mdImages.loadSync(w, ws, docPath, pal, source)
	}

	if scopeSuffix == "" {
		opts.Anchor = t.mdAnchor
		opts.AnchorVersion = t.mdAnchorVer
		opts.AnchorBlock = func(d *parser.Document, name string) int {
			return w.resolveMarkdownAnchorBlock(tab, d, name)
		}
	} else if anchorLine > 0 && anchorLine >= startLine && (endLine == 0 || anchorLine <= endLine) {
		relLine := anchorLine - startLine + 1
		opts.Anchor = formatMarkdownLineAnchor(relLine)
		opts.AnchorVersion = t.mdAnchorVer
		opts.AnchorBlock = func(d *parser.Document, name string) int {
			if line, ok := parseMarkdownLineAnchor(name); ok {
				return findHeadingBlockAtLine(d, line)
			}
			return -1
		}
	} else {
		opts.Anchor = ""
		opts.AnchorVersion = t.mdAnchorVer
		opts.AnchorBlock = nil
	}

	opts.OnLink = func(rawURL string) {
		w.handleMarkdownLink(tab, rawURL)
	}
	lineOffset := max(0, startLine-1)
	opts.OnTask = func(line int, checked bool) {
		w.applyMarkdownTask(tab, lineOffset+line, checked)
	}
	scope := "tab:" + strconv.Itoa(t.id) + ":" + t.path
	if scopeSuffix != "" {
		scope += ":" + scopeSuffix
	}
	opts.Code = w.mermaidCodeBlocks(p, scope)
	opts.HTML = func(c *ui.Context, raw string) {
		w.renderMarkdownHTMLBlock(c, pal, tab, th, raw, align)
	}
	opts.Block = func(c *ui.Context, d *parser.Document, i int) bool {
		return w.renderMarkdownCustomBlock(c, pal, tab, th, d, i, align)
	}
}

// setMarkdownAnchor requests scrolling t's Markdown preview to anchor on the
// next build of mygomd.View.
func (w *Workbench) setMarkdownAnchor(t *docTab, anchor string) {
	if t == nil || anchor == "" {
		return
	}
	t.mdAnchor = anchor
	t.mdAnchorVer++
	// MyGo reveals the anchor with ScrollNearest, which leaves a heading
	// already on screen where it is. Starting from the end puts every
	// heading above the view, so it lines up with the top (or the view stays
	// at the end when the heading is in the last screen).
	t.mdScroll.Y = t.mdScroll.MaxY
	if t.mdOpts != nil {
		t.mdOpts.Anchor = t.mdAnchor
		t.mdOpts.AnchorVersion = t.mdAnchorVer
	}
}

// scrollMarkdownPreviewToLine scrolls t's Markdown preview to the heading on
// 1-based line. When suppressSplitSync is true, split scroll synchronization
// aligns to the editor's post-jump scroll instead of overriding the preview.
func (w *Workbench) scrollMarkdownPreviewToLine(t *docTab, line int, suppressSplitSync bool) {
	if t == nil || line < 1 {
		return
	}
	if suppressSplitSync {
		t.mdSyncSuppress = true
	}
	w.setMarkdownAnchor(t, formatMarkdownLineAnchor(line))
}

func markdownSVGParser(p *theme.Palette) func([]byte) (mdpkg.SVGPreview, error) {
	dark, text := p.Dark, p.Text.SRGB()
	current := color.NRGBA{R: text.R, G: text.G, B: text.B, A: text.A}
	return func(data []byte) (mdpkg.SVGPreview, error) {
		svg, err := ui.ParseSVG(data)
		if err != nil {
			return mdpkg.SVGPreview{}, err
		}
		svg = svg.WithDark(dark)
		w, h := svg.Size()
		return mdpkg.SVGPreview{
			Width: w, Height: h,
			Rasterize: func(w, h int) image.Image { return svg.Image(w, h, current) },
		}, nil
	}
}

// handleMarkdownLink classifies and dispatches clicks on Markdown preview links
// via internal/markdown.ResolveAsset.
func (w *Workbench) handleMarkdownLink(t *docTab, rawURL string) {
	if t == nil || rawURL == "" {
		return
	}
	kind, resolved := mdpkg.ResolveAsset(t.path, rawURL)
	switch kind {
	case mdpkg.AssetAnchor:
		w.setMarkdownAnchor(t, resolved)
	case mdpkg.AssetRemote:
		if ui.SafeToOpen(resolved) {
			w.services.OpenURL(resolved)
		}
	case mdpkg.AssetLocal:
		if t.path == "" {
			return
		}
		if resolved != "" {
			if w.ws == nil {
				w.toast(locales.WorkspacePathOutside())
				return
			}
			w.openFile(resolved, false)
		}
	}
}

// applyMarkdownTask toggles the GFM task checkbox on 1-based line in t's buffer.
func (w *Workbench) applyMarkdownTask(t *docTab, line int, checked bool) {
	if t == nil || t.kind != kindText || t.st == nil || t.st.ReadOnly {
		return
	}
	old := t.st.Buffer.String()
	updated, ok := toggleMarkdownTask(old, line, checked)
	if !ok || updated == old {
		return
	}
	t.st.Buffer.Edit(textEdit(old, updated))
	t.preview = false
}

// toggleMarkdownTask updates the GFM task list checkbox on 1-based line in src.
// It returns the updated source and true if a task checkbox was found on that line.
func toggleMarkdownTask(src string, line int, checked bool) (string, bool) {
	if line < 1 || src == "" {
		return src, false
	}
	lines := strings.SplitAfter(src, "\n")
	if line > len(lines) {
		return src, false
	}
	l := lines[line-1]
	idx := findTaskCheckboxOffset(l)
	if idx < 0 {
		return src, false
	}
	mark := "[ ]"
	if checked {
		mark = "[x]"
	}
	if l[idx:idx+3] == mark {
		return src, false
	}
	lines[line-1] = l[:idx] + mark + l[idx+3:]
	return strings.Join(lines, ""), true
}

// findTaskCheckboxOffset locates the byte offset of a GFM task checkbox
// ("[ ]", "[x]", "[X]") after list markers (and optional blockquote prefixes) on line.
func findTaskCheckboxOffset(line string) int {
	i, n := 0, len(line)
	for {
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i < n && line[i] == '>' {
			i++
			continue
		}
		break
	}
	if i >= n {
		return -1
	}
	switch line[i] {
	case '-', '*', '+':
		i++
	default:
		if line[i] < '0' || line[i] > '9' {
			return -1
		}
		for i < n && line[i] >= '0' && line[i] <= '9' {
			i++
		}
		if i >= n || (line[i] != '.' && line[i] != ')') {
			return -1
		}
		i++
	}
	if i >= n || (line[i] != ' ' && line[i] != '\t') {
		return -1
	}
	for i < n && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i+2 >= n || line[i] != '[' || line[i+2] != ']' {
		return -1
	}
	switch line[i+1] {
	case ' ', 'x', 'X':
		return i
	default:
		return -1
	}
}

// syncScrollTarget maps an editor vertical scroll position onto the preview
// scroll range [0, previewMax] proportionally.
func syncScrollTarget(editorY, editorMax float64, previewMax float32) float32 {
	if editorMax <= 0 || previewMax <= 0 {
		return 0
	}
	ratio := min(max(editorY/editorMax, 0), 1)
	return float32(ratio) * previewMax
}

// syncMarkdownSplitScroll drives the preview pane scroll position when the
// editor's vertical scroll changes, without feeding back into the editor.
func (w *Workbench) syncMarkdownSplitScroll(t *docTab) {
	if t == nil || t.st == nil {
		return
	}
	edY := t.st.ScrollY()
	if t.mdSyncSuppress {
		t.mdLastEditorScroll = edY
		t.mdSyncInit = true
		if t.mdAnchor == "" && t.st.ViewportHeight() > 0 {
			t.mdSyncSuppress = false
		}
		return
	}
	if !t.mdSyncInit {
		t.mdSyncInit = true
		t.mdLastEditorScroll = edY
		return
	}
	if math.Abs(edY-t.mdLastEditorScroll) <= 0.5 {
		return
	}
	t.mdLastEditorScroll = edY
	totalH := t.st.LineTop(t.st.Buffer.LineCount())
	viewH := t.st.ViewportHeight()
	edMax := max(0.0, totalH-viewH)
	if edMax <= 0 || t.mdScroll.MaxY <= 0 {
		return
	}
	t.mdScroll.Y = syncScrollTarget(edY, edMax, t.mdScroll.MaxY)
}

// markdownSplitView renders side-by-side source editing and live rendered
// Markdown preview using MyGo's native ui.SplitPercent.
func (w *Workbench) markdownSplitView(c *ui.Context, p *theme.Palette, t *docTab) {
	if w.mdSplitPct <= 0 || w.mdSplitPct >= 100 {
		w.mdSplitPct = theme.MarkdownSplitDefault
	}
	ui.SplitPercent(
		c.Key("md-split-"+strconv.Itoa(t.id)),
		&w.mdSplitPct,
		func() {
			w.codeEditorView(c, p, t, "editor-"+strconv.Itoa(t.id))
		},
		func() {
			w.syncMarkdownSplitScroll(t)
			w.markdownPreviewPane(c, p, t, false)
		},
	).SplitReset(theme.MarkdownSplitDefault).Grow(1).MinHeight(0)
}

// markdownPreviewPane renders the scrollable native MyGo Markdown view for t.
// In fullscreen mode it applies the configured preview width policy (auto, full,
// or custom) while keeping the Markdown view subtree identity stable.
func (w *Workbench) markdownPreviewPane(c *ui.Context, p *theme.Palette, t *docTab, fullscreen bool) {
	appliedAnchor, appliedVer := t.mdAnchor, t.mdAnchorVer
	opts := w.markdownOptions(p, t)
	src := t.st.Buffer.String()
	scroll := ui.Scroll(c.Key("md-scroll-"+strconv.Itoa(t.id))).Bind(&t.mdScrollHandle).TrackScroll(&t.mdScroll).
		Grow(1).MinHeight(0).MinWidth(0).Padding(0, theme.ScrollbarGutter, 0, 0).Background(p.InsetFill())
	scroll.Children(func() {
		if fullscreen {
			paneW := t.mdScrollHandle.Bounds(c).W
			mode := normalizeMarkdownPreviewWidthMode(w.set.MarkdownPreviewWidthMode)
			if mode == settings.MarkdownPreviewWidthAuto {
				if paneW <= 0 && t.mdLastAutoPaneW == 0 {
					t.mdLastAutoPaneW = -1
					c.Services().Invalidate()
				} else if paneW > 0 {
					if t.mdLastAutoPaneW > 0 && math.Abs(float64(paneW-t.mdLastAutoPaneW)) > 0.5 {
						prevMax := resolveMarkdownPreviewMaxWidth(mode, w.set.MarkdownPreviewWidth, t.mdLastAutoPaneW)
						nextMax := resolveMarkdownPreviewMaxWidth(mode, w.set.MarkdownPreviewWidth, paneW)
						if math.Abs(float64(nextMax-prevMax)) > 0.5 {
							w.mdWidthVer++
							c.Services().Invalidate()
						}
					}
					t.mdLastAutoPaneW = paneW
				}
			}
			maxW := resolveMarkdownPreviewMaxWidth(mode, w.set.MarkdownPreviewWidth, paneW)
			ui.Column(c).WidthPercent(100).AlignItems(ui.Center).
				Padding(theme.MarkdownPadY, theme.MarkdownPadX).Children(func() {
				content := ui.Column(c).WidthPercent(100).AlignItems(ui.Stretch)
				if maxW > 0 {
					content.MaxWidth(maxW)
				}
				content.Children(func() {
					w.renderMarkdownDocument(c, p, t, src, opts)
				})
			})
			return
		}
		ui.Column(c).WidthPercent(100).AlignItems(ui.Stretch).
			Padding(theme.Space20, theme.Space24).Children(func() {
			w.renderMarkdownDocument(c, p, t, src, opts)
		})
	})
	if appliedAnchor != "" && t.mdAnchorVer == appliedVer {
		t.mdAnchor = ""
		opts.Anchor = ""
		if t.mdSyncSuppress {
			c.Services().Invalidate()
		}
	}
}

func (w *Workbench) closeMarkdownWidthPopover(gi int) {
	if gi < 0 || gi >= len(w.mdWidthPop) {
		return
	}
	st := &w.mdWidthPop[gi]
	st.open = false
	st.dragging = false
	if st.dirty {
		st.dirty = false
		w.commitSettings()
	}
}

func (w *Workbench) markdownWidthButton(c *ui.Context, p *theme.Palette, gi int) {
	gs := strconv.Itoa(gi)
	st := &w.mdWidthPop[gi]
	curMode := normalizeMarkdownPreviewWidthMode(w.set.MarkdownPreviewWidthMode)
	curWidth := clampMarkdownPreviewWidth(w.set.MarkdownPreviewWidth)
	summary := markdownWidthSummary(curMode, curWidth)
	anchor := IconButton{
		Icon:    icons.WidthAdjust,
		Label:   locales.ActionMarkdownPreviewWidth(),
		Tooltip: locales.ActionMarkdownPreviewWidth() + " (" + summary + ")",
		On:      st.open,
	}.Build(c.Key("md-width-btn-" + gs)).OnClick(func() {
		w.setActiveGroup(gi)
		nextOpen := !st.open
		if nextOpen {
			w.closeMarkdownWidthPopover(1 - gi)
			st.seenMode = ""
			st.seenWidth = 0
		}
		st.open = nextOpen
		if !nextOpen {
			w.closeMarkdownWidthPopover(gi)
		}
	})
	w.markdownWidthPopover(c.Key("md-width-popover-"+gs), p, anchor, st)
	if !st.open {
		st.dragging = false
		if st.dirty {
			st.dirty = false
			w.commitSettings()
		}
	}
}

func (w *Workbench) markdownWidthPopover(c *ui.Context, p *theme.Palette, anchor ui.Element, st *mdWidthPopoverState) {
	ui.PopoverBase(c, anchor, &st.open, func(panel ui.Element) {
		winW, _ := c.Size()
		panelW := theme.MarkdownWidthPopoverWidth
		if winW > 2*theme.Space8 {
			panelW = min(panelW, winW-2*theme.Space8)
		}
		theme.ShadowPopover.On(panel, p).
			AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd).
			Width(panelW).Margin(theme.Space4, 0, 0, 0).
			Column().Padding(theme.Space12).Gap(theme.Space10).AlignItems(ui.Stretch).
			Radius(theme.RadiusL).Background(p.Elev).Border(theme.Hairline, p.Line).
			Label(locales.ActionMarkdownPreviewWidth())
		panel.Children(func() {
			w.markdownWidthPopoverContent(c, p, st)
		})
	})
}

func (w *Workbench) markdownWidthPopoverContent(c *ui.Context, p *theme.Palette, st *mdWidthPopoverState) {
	curMode := normalizeMarkdownPreviewWidthMode(w.set.MarkdownPreviewWidthMode)
	curWidth := clampMarkdownPreviewWidth(w.set.MarkdownPreviewWidth)
	if st.seenMode != curMode {
		st.modeIdx = markdownPreviewWidthModeIndex(curMode)
		st.seenMode = curMode
	}
	if !st.dragging && st.seenWidth != curWidth {
		st.sliderVal = float64(curWidth)
		st.inputVal = float64(curWidth)
		st.seenWidth = curWidth
	}
	ui.Row(c).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
		ui.Text(c, locales.ActionMarkdownPreviewWidth()).
			FontSize(theme.FontSmall).FontWeight(theme.WeightSemibold).TextColor(p.Text).SingleLine()
		ui.Spacer(c)
		ui.Text(c, markdownWidthSummary(curMode, curWidth)).
			FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine()
	})
	Pills(c.Key("mode"), locales.ActionMarkdownPreviewWidth(), &st.modeIdx, []Pill{
		{Text: locales.SettingMarkdownWidthAuto()},
		{Text: locales.SettingMarkdownWidthFull()},
		{Text: locales.SettingMarkdownWidthCustom()},
	}).AlignSelf(ui.Start).OnChange(func() {
		if st.modeIdx >= 0 && st.modeIdx < len(markdownPreviewWidthModes) {
			next := markdownPreviewWidthModes[st.modeIdx]
			st.seenMode = next
			st.dirty = false
			w.setMarkdownPreviewWidthMode(next)
		}
	})
	switch curMode {
	case settings.MarkdownPreviewWidthAuto:
		ui.Text(c, locales.MarkdownWidthAutoHint()).FontSize(theme.FontCaption).TextColor(p.Text3)
	case settings.MarkdownPreviewWidthFull:
		ui.Text(c, locales.MarkdownWidthFullHint()).FontSize(theme.FontCaption).TextColor(p.Text3)
	case settings.MarkdownPreviewWidthCustom:
		slider := ui.Slider(c.Key("slider"), &st.sliderVal,
			float64(settings.MinMarkdownPreviewWidth),
			float64(settings.MaxMarkdownPreviewWidth)).
			Step(float64(settings.StepMarkdownPreviewWidth)).
			AlignSelf(ui.Stretch).Cursor(ui.CursorPointer).
			Label(locales.SettingMarkdownPreviewWidth())
		btn, pressed := slider.PressedButton()
		dragging := pressed && btn == 0
		slider.OnChange(func() {
			next := clampMarkdownPreviewWidth(int(math.Round(st.sliderVal)))
			st.sliderVal = float64(next)
			st.inputVal = float64(next)
			st.seenWidth = next
			if st.dragging {
				if w.set.MarkdownPreviewWidth != next {
					st.dirty = true
					w.setMarkdownPreviewWidth(next, false)
				}
				return
			}
			st.dirty = false
			w.setMarkdownPreviewWidth(next, true)
		})
		wasDragging := st.dragging
		st.dragging = dragging
		if wasDragging && !dragging && st.dirty {
			st.dirty = false
			w.commitSettings()
		}
		ui.Row(c).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
			ui.NumberInput(c.Key("input"), &st.inputVal,
				float64(settings.MinMarkdownPreviewWidth),
				float64(settings.MaxMarkdownPreviewWidth),
				float64(settings.StepMarkdownPreviewWidth)).
				Width(theme.MarkdownWidthInputWidth).
				Label(locales.SettingMarkdownPreviewWidth()).
				OnChange(func() {
					next := clampMarkdownPreviewWidth(int(math.Round(st.inputVal)))
					st.inputVal = float64(next)
					st.sliderVal = float64(next)
					st.seenWidth = next
					st.dirty = false
					w.setMarkdownPreviewWidth(next, true)
				})
			ui.Text(c, locales.MarkdownWidthUnitPx()).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine()
			ui.Spacer(c)
			IconButton{
				Icon:     icons.Discard,
				Label:    locales.ActionMarkdownPreviewWidthReset(),
				Disabled: curWidth == settings.DefaultMarkdownPreviewWidth,
			}.Build(c.Key("reset")).OnClick(func() {
				def := settings.DefaultMarkdownPreviewWidth
				st.inputVal = float64(def)
				st.sliderVal = float64(def)
				st.seenWidth = def
				st.dirty = false
				w.setMarkdownPreviewWidth(def, true)
			})
		})
	}
}
