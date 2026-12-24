package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/minimap"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type diffMarkKind uint8

const (
	diffMarkDeleted diffMarkKind = iota
	diffMarkAdded
)

type diffMarkColumn uint8

const (
	diffMarkFull  diffMarkColumn = iota // unified layout
	diffMarkLeft                        // split layout: old side (deletions)
	diffMarkRight                       // split layout: new side (additions)
)

type diffOverviewMark struct {
	Top, Height float64
	Kind        diffMarkKind
	Column      diffMarkColumn
}

func diffOverviewGeometry(st *editor.DiffState, height float64) minimap.Geometry {
	if st == nil || st.New == nil || height <= 0 {
		return minimap.Geometry{}
	}
	contentH := st.LineTop(editor.DiffNew, st.New.LineCount())
	return minimap.Geometry{
		ContentHeight:  contentH,
		ViewportHeight: st.ViewportHeight(),
		ScrollY:        st.ScrollY(),
		Height:         height,
		Fit:            true,
		MinSlider:      float64(theme.MinimapSliderMin),
	}
}

func diffOverviewMarks(st *editor.DiffState, layout minimap.Layout, minH float64) []diffOverviewMark {
	if st == nil || layout.Scale <= 0 {
		return nil
	}
	hunks := st.Hunks()
	if len(hunks) == 0 {
		return nil
	}
	split := st.Layout == editor.DiffSplit
	marks := make([]diffOverviewMark, 0, len(hunks)*2)
	for _, h := range hunks {
		if h.OldEnd > h.OldStart {
			y0 := st.LineTop(editor.DiffOld, h.OldStart)*layout.Scale - layout.Offset
			y1 := st.LineTop(editor.DiffOld, h.OldEnd)*layout.Scale - layout.Offset
			col := diffMarkFull
			if split {
				col = diffMarkLeft
			}
			marks = append(marks, diffOverviewMark{
				Top:    y0,
				Height: max(y1-y0, minH),
				Kind:   diffMarkDeleted,
				Column: col,
			})
		}
		if h.NewEnd > h.NewStart {
			y0 := st.LineTop(editor.DiffNew, h.NewStart)*layout.Scale - layout.Offset
			y1 := st.LineTop(editor.DiffNew, h.NewEnd)*layout.Scale - layout.Offset
			col := diffMarkFull
			if split {
				col = diffMarkRight
			}
			marks = append(marks, diffOverviewMark{
				Top:    y0,
				Height: max(y1-y0, minH),
				Kind:   diffMarkAdded,
				Column: col,
			})
		}
	}
	return marks
}

func diffOverviewPreviewTarget(st *editor.DiffState, geom minimap.Geometry, hoverX, hoverY, width float64) (editor.DiffSide, int) {
	contentY := geom.ContentY(hoverY)
	if st.Layout == editor.DiffSplit {
		if hoverX < width/2 {
			line := minimap.LineAt(st.Old.LineCount(), func(i int) float64 {
				return st.LineTop(editor.DiffOld, i)
			}, contentY)
			return editor.DiffOld, line
		}
		line := minimap.LineAt(st.New.LineCount(), func(i int) float64 {
			return st.LineTop(editor.DiffNew, i)
		}, contentY)
		return editor.DiffNew, line
	}
	// Unified layout: preview old side when pointing at a deleted block, else new side.
	for _, h := range st.Hunks() {
		if h.OldEnd <= h.OldStart {
			continue
		}
		dTop := st.LineTop(editor.DiffOld, h.OldStart)
		dBot := st.LineTop(editor.DiffOld, h.OldEnd)
		if contentY >= dTop && contentY < dBot {
			line := minimap.LineAt(st.Old.LineCount(), func(i int) float64 {
				return st.LineTop(editor.DiffOld, i)
			}, contentY)
			line = max(h.OldStart, min(line, h.OldEnd-1))
			return editor.DiffOld, line
		}
	}
	line := minimap.LineAt(st.New.LineCount(), func(i int) float64 {
		return st.LineTop(editor.DiffNew, i)
	}, contentY)
	return editor.DiffNew, line
}

func diffPreviewBackgrounds(st *editor.DiffState, side editor.DiffSide, startLine, count int, p *theme.Palette) []editor.LineBackground {
	if st == nil || count <= 0 {
		return nil
	}
	endLine := startLine + count
	var bgs []editor.LineBackground
	for _, h := range st.Hunks() {
		var from, to int
		var col ui.Color
		if side == editor.DiffOld {
			from, to, col = h.OldStart, h.OldEnd, p.DiffDeletedTint()
		} else {
			from, to, col = h.NewStart, h.NewEnd, p.DiffAddedTint()
		}
		a, b := max(from, startLine), min(to, endLine)
		if a < b {
			bgs = append(bgs, editor.LineBackground{First: a, Last: b - 1, Color: col})
		}
	}
	return bgs
}

func (w *Workbench) diffOverviewStrip(c *ui.Context, p *theme.Palette, st *editor.DiffState, tr *minimapTrack, key string) {
	if !w.set.EditorDiffOverview {
		tr.resetHover()
		tr.dragging = false
		return
	}
	if st == nil || st.Comparing() || st.Old == nil || st.New == nil {
		tr.resetHover()
		tr.dragging = false
		ui.Box(c.Key(key)).
			Width(theme.DiffOverviewWidth).FillHeight().Shrink(0).
			Background(p.DiffFill()).
			Draw(func(painter *ui.Painter, r ui.Rect) {
				painter.Fill(ui.Rect{X: r.X, Y: r.Y, W: theme.Hairline, H: r.H}, p.Line, 0)
			})
		return
	}
	box := ui.Box(c.Key(key)).
		Bind(&tr.handle).
		Width(theme.DiffOverviewWidth).FillHeight().Shrink(0).
		Background(p.DiffFill()).
		Cursor(ui.CursorPointer).KeepFocus().
		Role(ui.RoleSlider).Label(locales.DiffOverviewLabel())

	hovered := box.Hovered()
	px, py, over := box.PointerPosition()
	tr.trackPointer(px, py, over, c.Now())
	bounds := tr.handle.Bounds(c)
	if bounds.H > 0 {
		tr.geom = diffOverviewGeometry(st, float64(bounds.H))
	}
	ver := st.Old.Version() ^ (st.New.Version() << 1)
	tr.syncHover(c, hovered, st.ScrollY(), ver)

	now := c.Now()
	box.HandleInput(func(ev ui.InputEvent) bool {
		return tr.handleInput(ev, now, st.ScrollY, st.SetScrollY)
	})

	box.Draw(func(painter *ui.Painter, r ui.Rect) {
		painter.Fill(ui.Rect{X: r.X, Y: r.Y, W: theme.Hairline, H: r.H}, p.Line, 0)
		geom := diffOverviewGeometry(st, float64(r.H))
		tr.geom = geom
		layout := geom.Layout()
		if layout.Scale <= 0 {
			return
		}
		innerX := r.X + theme.Hairline
		innerW := max(0, r.W-theme.Hairline)
		halfW := max(0, (innerW-theme.DiffOverviewGap)/2)
		for _, mk := range diffOverviewMarks(st, layout, float64(theme.DiffOverviewMarkMin)) {
			col := p.Added.Alpha(theme.DiffOverviewMarkAlpha)
			if mk.Kind == diffMarkDeleted {
				col = p.Deleted.Alpha(theme.DiffOverviewMarkAlpha)
			}
			mx, mw := innerX, innerW
			switch mk.Column {
			case diffMarkLeft:
				mx, mw = innerX, halfW
			case diffMarkRight:
				mx, mw = innerX+halfW+theme.DiffOverviewGap, innerW-halfW-theme.DiffOverviewGap
			}
			painter.Fill(ui.Rect{
				X: mx,
				Y: r.Y + float32(mk.Top),
				W: mw,
				H: float32(mk.Height),
			}, col, 0)
		}
		showSlider := geom.ContentHeight > geom.ViewportHeight
		tr.drawSlider(painter, r, p, layout, hovered, showSlider)
	})

	if tr.previewOpen && bounds.H > 0 {
		geom := diffOverviewGeometry(st, float64(bounds.H))
		side, target := diffOverviewPreviewTarget(st, geom, tr.hoverX, tr.hoverY, float64(bounds.W))
		buf := st.New
		if side == editor.DiffOld {
			buf = st.Old
		}
		if buf != nil && buf.LineCount() > 0 {
			startLine, count := previewWindowLines(target, buf.LineCount(), minimapPreviewLines)
			bgs := diffPreviewBackgrounds(st, side, startLine, count, p)
			tabSize := st.TabSize
			if tabSize <= 0 {
				tabSize = 4
			}
			w.minimapPreview = &minimapPreviewSpec{
				anchorBounds:    bounds,
				hoverY:          tr.hoverY,
				buf:             buf,
				targetLine:      target,
				tabSize:         tabSize,
				lineBackgrounds: bgs,
			}
		}
	}
}
