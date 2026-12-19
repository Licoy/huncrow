package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// gitLogHeaderHandles bind the header cells so a key press can read the
// width they were laid out at.
type gitLogHeaderHandles struct {
	repo, subject, author, date, hash, path ui.Handle
}

func (h *gitLogHeaderHandles) of(id string) *ui.Handle {
	switch id {
	case gitLogColRepo:
		return &h.repo
	case gitLogColSubject:
		return &h.subject
	case gitLogColAuthor:
		return &h.author
	case gitLogColDate:
		return &h.date
	case gitLogColHash:
		return &h.hash
	default:
		return &h.path
	}
}

// gitLogColResize remembers how far a drag went past the column's limits,
// so the edge moves again only once the pointer is back over it.
type gitLogColResize struct {
	id   string
	over float32
}

func gitLogColumnLabel(id string) string {
	switch id {
	case gitLogColRepo:
		return locales.GitLogRepo()
	case gitLogColSubject:
		return locales.GitLogSubject()
	case gitLogColAuthor:
		return locales.GitLogAuthor()
	case gitLogColDate:
		return locales.GitLogDate()
	case gitLogColHash:
		return locales.GitLogHash()
	default:
		return locales.GitLogPath()
	}
}

func gitLogSizeColumn(e ui.Element, col gitLogColumn, widths map[string]float32) {
	if col.flex {
		e.Grow(1).Shrink(1).Basis(col.min).MinWidth(col.min)
		return
	}
	if w, ok := gitLogUserWidth(col, widths); ok {
		e.Width(w).Shrink(0).MinWidth(w)
		return
	}
	e.Width(col.def).Shrink(1).MinWidth(col.min)
}

func (w *Workbench) gitLogHeaderColumn(c *ui.Context, p *theme.Palette, col gitLogColumn, last bool) {
	s := &w.git.log
	box := ui.Row(c.Key("col-" + col.id)).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Clip()
	gitLogSizeColumn(box, col, s.state.Columns)
	h := s.headerCols.of(col.id)
	box.Bind(h)
	box.Children(func() {
		ui.Text(c, gitLogColumnLabel(col.id)).FontSize(theme.FontCaption).TextColor(p.Text2).SingleLine().MinWidth(0)
		// The last column ends at the pane. An edge there only resizes
		// into empty space, so the dividers stop at the column before it.
		if !last {
			w.gitLogColumnGrip(c, p, col, h)
		}
	})
}

func (w *Workbench) gitLogDataColumn(c *ui.Context, col gitLogColumn) ui.Element {
	box := ui.Row(c.Key("col-" + col.id)).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Clip()
	gitLogSizeColumn(box, col, w.git.log.state.Columns)
	return box
}

// gitLogColumnGrip is the divider after a header cell. Dragging it outward
// from either column widens that column and narrows the neighbor. A double
// click restores both columns, and the arrow keys move the divider while
// it has the focus.
func (w *Workbench) gitLogColumnGrip(c *ui.Context, p *theme.Palette, col gitLogColumn, box *ui.Handle) {
	s := &w.git.log
	line := p.Line
	edge := ui.Column(c.Key("grip-" + col.id)).Absolute().Top(0).Bottom(0).End(0).Width(theme.SplitterGrip).
		AlignItems(ui.End).ZIndex(1).Cursor(ui.CursorResizeEW).Focusable().FocusRing(false).
		Role(ui.RoleSplitter).Label(locales.ResizeGitLogColumn(gitLogColumnLabel(col.id)))
	dx, _, held := edge.Dragged()
	right, hasRight := gitLogColumnAfter(s.multi, gitLogShowsPath(s.state), col.id)
	switch {
	case edge.DoubleClicked():
		if !col.flex {
			gitLogClearColumnWidth(&s.state, col.id)
		}
		if hasRight && !right.flex {
			gitLogClearColumnWidth(&s.state, right.id)
		}
		if s.colResize.id == col.id {
			s.colResize = gitLogColResize{}
		}
	case held && dx != 0 && hasRight:
		if s.colResize.id != col.id {
			s.colResize = gitLogColResize{id: col.id}
		}
		w.gitLogMoveDivider(c, box, col, right, dx, &s.colResize.over)
	case !held && s.colResize.id == col.id:
		s.colResize = gitLogColResize{}
	}
	if held || edge.Hovered() || edge.FocusVisible() {
		line = p.Accent
	}
	if hasRight {
		Splitter{}.bindKeys(edge, func(delta float32) {
			var over float32
			w.gitLogMoveDivider(c, box, col, right, delta, &over)
		})
	}
	edge.Children(func() {
		ui.Box(c).Width(theme.Hairline).Grow(1).Background(line)
	})
}

// gitLogShownWidth is the width a divider starts from. A fixed column uses
// the width the user stored; otherwise the width on screen.
func gitLogShownWidth(c *ui.Context, s *gitLogState, col gitLogColumn, own *ui.Handle) float32 {
	if !col.flex {
		if current, ok := gitLogUserWidth(col, s.state.Columns); ok {
			return current
		}
	}
	handle := own
	if handle == nil {
		handle = s.headerCols.of(col.id)
	}
	if current := handle.Bounds(c).W; current > 0 {
		return current
	}
	if !col.flex && col.def > 0 {
		return col.def
	}
	return col.min
}

func (w *Workbench) gitLogMoveDivider(c *ui.Context, box *ui.Handle, left, right gitLogColumn, dx float32, over *float32) {
	s := &w.git.log
	leftW := gitLogShownWidth(c, s, left, box)
	rightW := gitLogShownWidth(c, s, right, nil)
	if leftW <= 0 || rightW <= 0 {
		return
	}
	newLeft, newRight, nextOver, setLeft, setRight := gitLogTransfer(leftW, rightW, dx, *over, left, right)
	*over = nextOver
	if setLeft {
		gitLogSetColumnWidth(&s.state, left, newLeft)
	}
	if setRight {
		gitLogSetColumnWidth(&s.state, right, newRight)
	}
}
