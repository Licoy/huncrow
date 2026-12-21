package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func conflictSideLabel(ours bool, label string) string {
	if ours {
		if label == "" {
			return locales.GitConflictOurs()
		}
		return locales.GitConflictOursLabel(label)
	}
	if label == "" {
		return locales.GitConflictTheirs()
	}
	return locales.GitConflictTheirsLabel(label)
}

func conflictSideStatuses(kind gitx.ConflictKind) (ours, theirs string) {
	modified := locales.GitConflictSideModified()
	deleted := locales.GitConflictSideDeleted()
	added := locales.GitConflictSideAdded()
	switch kind {
	case gitx.BothAdded:
		return added, added
	case gitx.DeletedByUs:
		return deleted, modified
	case gitx.DeletedByThem:
		return modified, deleted
	case gitx.AddedByUs:
		return added, locales.GitConflictSideAbsent()
	case gitx.AddedByThem:
		return locales.GitConflictSideAbsent(), added
	case gitx.BothDeleted:
		return deleted, deleted
	default:
		return modified, modified
	}
}

// conflictOursBranch names the ours side; ontoName is the branch whose tip
// matches a rebase's onto commit, when one does.
func conflictOursBranch(status gitx.Status, ours, ontoName string) string {
	if status.Operation.Kind == gitx.OpRebase && ontoName != "" && ours == status.Operation.Onto {
		return ontoName
	}
	if status.Operation.Kind == gitx.OpMerge && !status.Detached && (ours == "" || ours == "HEAD") {
		return nonempty(status.Branch, ours)
	}
	return ours
}

func (w *Workbench) gitConflictHeader(c *ui.Context, p *theme.Palette, labels [2]string) {
	ours := conflictOursBranch(w.git.status, labels[0], w.git.rebaseOnto)
	theirs := labels[1]
	ourTitle, theirTitle := locales.GitConflictOurs(), locales.GitConflictTheirs()
	if ours != "" {
		ourTitle = locales.GitConflictOursColumn(ours)
	}
	if theirs != "" {
		theirTitle = locales.GitConflictTheirsColumn(theirs)
	}
	ui.Row(c.Key("conflict-columns")).Gap(theme.Space8).Shrink(0).
		Padding(0, theme.Space8+theme.ScrollbarGutter, 0, theme.Space8).
		Children(func() {
			gitConflictColumns(c, p.Text2, [3]string{locales.GitConflictNameColumn(), ourTitle, theirTitle}, nil)
		})
}

// The header and file rows share flex proportions and horizontal insets
// so both side columns keep their starts as the dialog resizes.
func gitConflictColumns(c *ui.Context, color ui.Color, text [3]string, icon *ui.SVG) {
	ui.Row(c).Grow(2).Basis(0).MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
		if icon != nil {
			fileIconImage(c, icon, color)
		}
		ui.Text(c, text[0]).TextColor(color).SingleLine().MinWidth(0).Shrink(1)
	})
	for _, label := range text[1:] {
		cell := ui.Text(c, label).TextColor(color).Grow(1).Basis(0).MinWidth(0).SingleLine().FontSize(theme.FontCaption)
		if icon == nil {
			cell.FontWeight(theme.WeightSemibold).Tooltip(label)
		}
	}
}
