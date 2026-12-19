package app

import (
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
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
	minMove, maxMove := left.min-leftW, rightW-right.min
	if !left.flex {
		maxMove = min(maxMove, theme.GitLogColumnMaxWidth-leftW)
	}
	if !right.flex {
		minMove = max(minMove, rightW-theme.GitLogColumnMaxWidth)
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
