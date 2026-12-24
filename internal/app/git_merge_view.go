package app

import (
	"math"
	"sort"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// mergeAlignment adds virtual rows below each shorter span. The annotation
// anchored at -1 precedes line zero in the pinned MyGo version.
func (m *gitMergeTab) mergeAlignment() (tops []int, anns [3][]editor.DiffAnnotation) {
	tops = make([]int, len(m.model.blocks)+1)
	pad := func(side, end, rows int) {
		if rows > 0 {
			anns[side] = append(anns[side], editor.DiffAnnotation{
				Side: editor.DiffNew, Line: end - 1, Height: float32(rows) * m.linePx,
			})
		}
	}
	for i, b := range m.model.blocks {
		rows := max(b.lines[0].count(), b.lines[1].count(), b.lines[2].count())
		tops[i+1] = tops[i] + rows
		for side, r := range b.lines {
			pad(side, r.end, rows-r.count())
		}
	}
	// The editable trailing line and the placeholder in an empty pane
	// each occupy one row beyond the logical, Git-aligned contents.
	ends, display := m.displayRows()
	if common := max(display[0]-ends[0], display[1]-ends[1], display[2]-ends[2]); common > 0 {
		for side, end := range ends {
			pad(side, end, common-(display[side]-end))
		}
	}
	return tops, anns
}

func (m *gitMergeTab) displayRows() (ends, display [3]int) {
	for side, st := range m.views {
		ends[side] = len(m.model.offsets[side]) - 1
		display[side] = max(1, ends[side])
		if st.Editable {
			display[side] = st.New.LineCount()
		}
	}
	return ends, display
}

func (m *gitMergeTab) configureViews(w *Workbench, t *docTab, p *theme.Palette) {
	font := w.codeFont()
	if m.linePx == 0 || m.views[mergeResult].Font.Size != font.Size {
		m.linePx = mergeLinePixels(font.Size, max(1, m.scale))
	}
	tabSize, indent := w.indentOf(t)
	if m.buffer().Language() == nil || m.indent != indent {
		m.setResultLanguage(indent)
		m.indent = indent
	}
	for side, st := range m.views {
		st.Font, st.TabSize, st.Theme = font, tabSize, w.editorTheme(p)
		st.LineHeight = theme.MergeLineHeight
		st.Editable = side == mergeResult && !m.saving
		st.KeepScrollbars = true
		st.Bindings = mergeEditorBindings
	}
}

var mergeEditorBindings = func() []editor.Binding {
	var bindings []editor.Binding
	for _, b := range editor.DefaultBindings() {
		if b.Command == editor.ToggleSoftWrap {
			b.Command = editor.NoCommand
			bindings = append(bindings, b)
		}
	}
	return bindings
}()

func (w *Workbench) gitMergeView(c *ui.Context, p *theme.Palette, t *docTab) {
	m := t.merge
	m.syncResultEdits()
	m.configureViews(w, t, p)
	tops, anns := m.mergeAlignment()
	m.syncScroll(tops)
	w.gitMergeToolbar(c, p, t)
	w.gitMergeHeadings(c, p, t)
	ui.Row(c.Key("merge-body")).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		for side, st := range m.views {
			if side == mergeResult {
				w.mergeBlockGutter(c.Key("merge-left-gutter"), p, t, tops, mergeOurs)
			} else if side == mergeTheirs {
				w.mergeBlockGutter(c.Key("merge-right-gutter"), p, t, tops, mergeTheirs)
			}
			st.Annotations = anns[side]
			editor.DiffView(c.Key("merge-editor-"+strconv.Itoa(side)), st).Grow(1).Basis(0).MinWidth(0).MinHeight(0).
				DrawOver(func(painter *ui.Painter, r ui.Rect) {
					if side == mergeResult && painter.Scale() != m.scale {
						scale := painter.Scale()
						w.updateLive(func() {
							m.scale = scale
							m.linePx = mergeLinePixels(m.views[mergeResult].Font.Size, scale)
						})
					}
					m.drawMergeBlocks(painter, r, p, tops, st.ScrollY())
				})
		}
	})
	if m.outdated || m.gen != w.git.gen || !w.git.byRel[m.rel].Conflict {
		banner(c.Key("merge-outdated"), p, icons.Warning, p.Warning, locales.GitMergeOutdated(), nil)
	}
	w.gitMergeFooter(c, p, t)
}

func mergeLinePixels(fontSize, scale float32) float32 {
	return float32(math.Round(float64(fontSize*theme.MergeLineHeight*scale))) / scale
}

func (m *gitMergeTab) syncScroll(tops []int) {
	if m.jump {
		m.scroll = float64(float32(tops[m.active]) * m.linePx)
		m.jump = false
	} else {
		for side, st := range m.views {
			if scroll := st.ScrollY(); scroll != m.scrollSeen[side] {
				m.scroll = scroll
			}
		}
	}
	for side, st := range m.views {
		if st.ViewportHeight() > 0 && st.ScrollY() != m.scroll {
			st.SetScrollY(m.scroll)
		}
		m.scrollSeen[side] = st.ScrollY()
	}
}

func (m *gitMergeTab) drawMergeBlocks(painter *ui.Painter, r ui.Rect, p *theme.Palette, tops []int, scroll float64) {
	top := float32(scroll)
	start := sort.Search(len(tops)-1, func(i int) bool { return float32(tops[i+1])*m.linePx > top })
	for i := start; i < len(m.model.blocks); i++ {
		y1 := max(0, float32(tops[i])*m.linePx-top)
		if y1 >= r.H {
			break
		}
		b := m.model.blocks[i]
		if b.kind == gitx.ChunkSame {
			continue
		}
		color := p.Added
		switch b.kind {
		case gitx.ChunkConflict:
			color = p.Deleted
		case gitx.ChunkBoth:
			color = p.Info
		case gitx.ChunkTheirs:
			color = p.Warning
		}
		alpha := theme.MergeBlockAlpha
		if !b.remaining() {
			alpha = theme.MergeHandledAlpha
		}
		y2 := min(r.H, float32(tops[i+1])*m.linePx-top)
		if y1 < y2 {
			painter.Fill(ui.Rect{X: r.X, Y: r.Y + y1, W: r.W, H: y2 - y1}, color.Alpha(alpha), 0)
		}
	}
}

func (w *Workbench) mergeBlockGutter(c *ui.Context, p *theme.Palette, t *docTab, tops []int, side int) {
	m := t.merge
	st := m.views[side]
	scroll, viewport := float32(st.ScrollY()), float32(st.ViewportHeight())
	ui.Column(c).Width(theme.MergeGutterWidth).Shrink(0).Background(p.InsetChrome()).Clip().Children(func() {
		if viewport == 0 {
			return
		}
		start := sort.Search(len(tops)-1, func(i int) bool { return float32(tops[i+1])*m.linePx >= scroll })
		for i := start; i < len(m.model.blocks); i++ {
			y := float32(tops[i])*m.linePx - scroll
			if y > viewport {
				break
			}
			if y+theme.TabCloseSize > 0 && m.model.blocks[i].pending(side) {
				w.mergeBlockButtons(c.Key("merge-block-"+strconv.Itoa(i)), p, t, i, side, y)
			}
		}
	})
}

func (w *Workbench) mergeBlockButtons(c *ui.Context, p *theme.Palette, t *docTab, index, side int, top float32) {
	icon, label := icons.MergeApplyOurs, locales.GitMergeApplyOurs()
	if side == mergeTheirs {
		icon, label = icons.MergeApplyTheirs, locales.GitMergeApplyTheirs()
	}
	ui.Row(c).Absolute().Top(top).Left(0).Right(0).Height(theme.TabCloseSize).AlignItems(ui.Center).Children(func() {
		blocked := t.merge.saving
		IconButton{Icon: icon, Label: label, Size: Compact, Disabled: blocked}.Build(c.Key("merge-block-apply")).
			OnClick(func() {
				if t.merge.model.choose(index, side, mergeTake) {
					t.metaVer++
				}
			})
		IconButton{Icon: icons.Close, Label: locales.GitMergeIgnore(), Size: Compact, Disabled: blocked}.Build(c.Key("merge-block-ignore")).
			OnClick(func() {
				if t.merge.model.choose(index, side, mergeIgnore) {
					t.metaVer++
				}
			})
	})
}
