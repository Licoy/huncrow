package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const (
	gitLogColRepo    = "repo"
	gitLogColSubject = "subject"
	gitLogColAuthor  = "author"
	gitLogColDate    = "date"
	gitLogColHash    = "hash"
	gitLogColPath    = "path"
)

// gitLogColumn is one resizable field of the Git log table.
// The flexible column (the subject) always takes the width the others
// leave, so the row fills the pane. Dragging its edge resizes the next
// column instead of pinning the subject.
type gitLogColumn struct {
	id       string
	min, def float32
	flex     bool
}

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

func gitLogSubjectMin() float32 {
	return theme.GitLogSubjectMinWidth + theme.BadgeDotSize + 2*theme.Space4
}

func gitLogShowsPath(state session.GitLog) bool {
	return gitLogCanFollow(state.Paths) && state.Follow || historyFolder(state) != ""
}

func gitLogColumnSpec(id string) gitLogColumn {
	switch id {
	case gitLogColRepo:
		return gitLogColumn{id: id, min: theme.GitLogColumnMinWidth, def: theme.GitLogRepoWidth}
	case gitLogColSubject:
		return gitLogColumn{id: id, min: gitLogSubjectMin(), flex: true}
	case gitLogColAuthor:
		return gitLogColumn{id: id, min: theme.GitLogColumnMinWidth, def: theme.GitLogAuthorWidth}
	case gitLogColDate:
		return gitLogColumn{id: id, min: theme.GitLogColumnMinWidth, def: theme.GitLogDateWidth}
	case gitLogColHash:
		return gitLogColumn{id: id, min: theme.GitLogColumnMinWidth, def: theme.GitLogHashWidth}
	default:
		return gitLogColumn{id: gitLogColPath, min: theme.GitLogColumnMinWidth, def: theme.GitLogPathWidth}
	}
}

func gitLogColumns(multi, path bool) []gitLogColumn {
	cols := make([]gitLogColumn, 0, 6)
	if multi {
		cols = append(cols, gitLogColumnSpec(gitLogColRepo))
	}
	cols = append(cols,
		gitLogColumnSpec(gitLogColSubject),
		gitLogColumnSpec(gitLogColAuthor),
		gitLogColumnSpec(gitLogColDate),
		gitLogColumnSpec(gitLogColHash),
	)
	if path {
		cols = append(cols, gitLogColumnSpec(gitLogColPath))
	}
	return cols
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

// gitLogUserWidth reports the width the user gave col, clamped into range.
// The flexible column has none: it fills whatever room remains.
func gitLogUserWidth(col gitLogColumn, widths map[string]float32) (float32, bool) {
	if col.flex {
		return 0, false
	}
	w, ok := widths[col.id]
	if !ok || w <= 0 {
		return 0, false
	}
	return gitLogClampColumn(col, w), true
}

func gitLogClampColumn(col gitLogColumn, w float32) float32 {
	return min(max(w, col.min), theme.GitLogColumnMaxWidth)
}

// gitLogColumnFloor is the width col will not shrink below: the user's
// width, or its minimum while it still uses the default.
func gitLogColumnFloor(col gitLogColumn, widths map[string]float32) float32 {
	if w, ok := gitLogUserWidth(col, widths); ok {
		return w
	}
	return col.min
}

// gitLogRowMinWidth is the narrowest the commit rows can be before the
// table scrolls sideways: the left inset, the graph or repository color,
// and each column's floor, with the gaps between them.
func gitLogRowMinWidth(graph float32, multi, path bool, widths map[string]float32) float32 {
	w := theme.Space6
	items := 0
	add := func(v float32) {
		if items > 0 {
			w += theme.Space6
		}
		items++
		w += v
	}
	if multi {
		add(theme.GitLogRepoBarWidth)
	} else {
		add(graph)
	}
	for _, col := range gitLogColumns(multi, path) {
		add(gitLogColumnFloor(col, widths))
	}
	return w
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

func gitLogSetColumnWidth(state *session.GitLog, col gitLogColumn, w float32) {
	if col.flex {
		return
	}
	if state.Columns == nil {
		state.Columns = map[string]float32{}
	}
	state.Columns[col.id] = gitLogClampColumn(col, w)
}

// gitLogColumnAfter is the column to the right of id.
func gitLogColumnAfter(multi, path bool, id string) (gitLogColumn, bool) {
	cols := gitLogColumns(multi, path)
	for i, col := range cols {
		if col.id == id && i+1 < len(cols) {
			return cols[i+1], true
		}
	}
	return gitLogColumn{}, false
}

// gitLogTransfer moves the divider between two columns by dx. Positive dx
// moves it to the right: the left column grows and the right column
// shrinks, so dragging either end of a column outward widens it. A
// flexible column keeps no width of its own; the fixed side takes the
// room, and the flexible side is not pushed below its minimum. The
// unapplied distance is overshoot.
func gitLogTransfer(leftW, rightW, dx, over float32, left, right gitLogColumn) (newLeft, newRight, overshoot float32, setLeft, setRight bool) {
	want := dx + over
	minMove, maxMove := float32(-1e9), float32(1e9)
	if !left.flex {
		minMove = max(minMove, left.min-leftW)
		maxMove = min(maxMove, theme.GitLogColumnMaxWidth-leftW)
	} else {
		minMove = max(minMove, left.min-leftW)
	}
	if !right.flex {
		maxMove = min(maxMove, rightW-right.min)
		minMove = max(minMove, rightW-theme.GitLogColumnMaxWidth)
	} else {
		maxMove = min(maxMove, rightW-right.min)
	}
	if minMove > maxMove {
		return leftW, rightW, want, false, false
	}
	applied := min(max(want, minMove), maxMove)
	if !left.flex {
		newLeft = leftW + applied
		setLeft = true
	}
	if !right.flex {
		newRight = rightW - applied
		setRight = true
	}
	return newLeft, newRight, want - applied, setLeft, setRight
}

func gitLogClearColumnWidth(state *session.GitLog, id string) {
	delete(state.Columns, id)
}

// gitLogResizeWidth moves a column from current by delta, keeping the
// distance the pointer traveled past minW or maxW in overshoot.
func gitLogResizeWidth(current, delta, over, minW, maxW float32) (width, overshoot float32) {
	want := current + delta + over
	width = min(max(want, minW), maxW)
	return width, want - width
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
	edge.OnShortcut(0, ui.KeyLeft, func() { w.gitLogNudgeColumn(c, box, col, -theme.Space10) })
	edge.OnShortcut(0, ui.KeyRight, func() { w.gitLogNudgeColumn(c, box, col, theme.Space10) })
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

func (w *Workbench) gitLogNudgeColumn(c *ui.Context, box *ui.Handle, col gitLogColumn, delta float32) {
	s := &w.git.log
	right, ok := gitLogColumnAfter(s.multi, gitLogShowsPath(s.state), col.id)
	if !ok {
		return
	}
	var over float32
	w.gitLogMoveDivider(c, box, col, right, delta, &over)
}
