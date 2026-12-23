package app

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	mygomd "github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/Licoy/huncrow/internal/theme"
)

// aiTableState is what an AI chat table keeps from frame to frame.
type aiTableState struct {
	scroll  ui.ScrollState
	opts    mygomd.Options
	theme   mygomd.Theme
	source  string
	base    mygomd.Theme
	natural []float32
}

// aiTableBlock returns a markdown.Options.Block hook that fits tables into
// avail DIPs. MyGo's own table wraps cells only beyond a fixed column width
// that is wider than a narrow AI panel, and shows its scroll bar only on
// hover, so its right-hand columns look cut off. This one caps the columns so
// that they wrap to fit, and keeps the scroll bar showing when they cannot.
func (w *Workbench) aiTableBlock(base *mygomd.Theme, avail float32) func(*ui.Context, *parser.Document, int) bool {
	return func(c *ui.Context, d *parser.Document, i int) bool {
		b := d.Block(i)
		if b.Kind != parser.Table || avail <= 0 || aiTableNeedsDocument(d, i) {
			return false
		}
		box := ui.ScrollHorizontal(c.Key("ai-table")).AlignSelf(ui.Stretch).KeepScrollbars(true)
		st := ui.Local(box, "ai-table", func() aiTableState { return aiTableState{} })
		source := aiTableSource(d, i)
		if st.natural == nil || st.source != source || st.base != *base {
			st.source, st.base = source, *base
			st.natural = aiTableNaturalWidths(c, base, d, i)
		}
		room := avail
		for parent := b.Parent; parent > 0; parent = d.Block(parent).Parent {
			if k := d.Block(parent).Kind; k == parser.List || k == parser.Quote {
				room -= base.ListIndent * base.FontSize
			}
		}
		maxCol := aiTableColumnCap(st.natural, room, base)
		st.theme = *base
		st.theme.TableMaxColumn = maxCol / base.FontSize
		st.opts = mygomd.Options{Theme: &st.theme, Reveal: &aiStreamReveal, OnLink: w.aiHandleMarkdownLink, ShareSelection: true}

		box.TrackScroll(&st.scroll)
		if st.scroll.MaxX > 0 {
			// Keep the bar off the last row.
			box.Padding(0, 0, theme.ScrollbarGutter, 0)
		}
		box.Children(func() {
			// An open table never narrows its columns, so a new cap starts afresh.
			key := c.Key("ai-table-md-" + strconv.Itoa(int(maxCol)))
			if d.Streaming() {
				mygomd.Stream(key, source, &st.opts).Shrink(0)
			} else {
				mygomd.View(key, source, &st.opts).Shrink(0)
			}
		})
		return true
	}
}

// aiTableNeedsDocument reports whether a cell refers to something defined
// outside the table, which a table shown on its own cannot resolve.
func aiTableNeedsDocument(d *parser.Document, table int) bool {
	src := d.Source()
	for i := table + 1; i < d.Block(table).Next; i++ {
		if d.Block(i).Kind != parser.TableCell {
			continue
		}
		for _, in := range d.Inlines(i) {
			if in.Kind == parser.FootnoteRef {
				return true
			}
			if (in.Kind == parser.Link || in.Kind == parser.Image) && !in.Auto && !in.Pending &&
				in.End <= len(src) && strings.HasSuffix(src[in.Start:in.End], "]") {
				return true
			}
		}
	}
	return false
}

// aiTableSource returns the Markdown of a table without the indentation and
// quote markers of the blocks around it.
func aiTableSource(d *parser.Document, table int) string {
	b := d.Block(table)
	src := d.Source()[b.Start:b.End]
	if b.Parent <= 0 {
		return src
	}
	lines := strings.Split(src, "\n")
	for k := range lines {
		lines[k] = strings.TrimLeft(lines[k], " \t>")
	}
	return strings.Join(lines, "\n")
}

// aiTableNaturalWidths measures the widest cell text of each column on one
// line, all in the strong weight so that a bold cell never outgrows it.
func aiTableNaturalWidths(c *ui.Context, th *mygomd.Theme, d *parser.Document, table int) []float32 {
	widths := make([]float32, len(d.Block(table).Align))
	for row := table + 1; row < d.Block(table).Next; row = d.Block(row).Next {
		col := 0
		for cell := row + 1; cell < d.Block(row).Next && col < len(widths); cell = d.Block(cell).Next {
			var spans []ui.Span
			for _, in := range d.Inlines(cell) {
				span := ui.Span{Text: in.Text, Font: th.Font, Size: th.FontSize, Weight: th.StrongWeight}
				if in.Kind == parser.Code {
					span.Font, span.Size = th.CodeFont, th.FontSize*th.CodeSize
				}
				if in.Text != "" {
					spans = append(spans, span)
				}
			}
			if len(spans) > 0 {
				width, _ := c.MeasureText(0, spans...)
				widths[col] = max(widths[col], width)
			}
			col++
		}
	}
	return widths
}

// aiTableColumnCap returns the widest text column, in whole DIPs, with which
// columns of these natural widths fit in avail: short columns keep their
// width, and long ones share what is left. It stays between a readable
// minimum and the theme's own cap.
func aiTableColumnCap(natural []float32, avail float32, th *mygomd.Theme) float32 {
	em := th.FontSize
	limit := th.TableMaxColumn * em
	if len(natural) == 0 {
		return limit
	}
	// Each column adds its padding and a divider; the table adds its border.
	room := avail - 2*theme.Hairline - float32(len(natural))*(2*th.TableCellPadding[0]*em+theme.Hairline)
	sorted := slices.Sorted(slices.Values(natural))
	fit := limit
	for i, width := range sorted {
		share := room / float32(len(sorted)-i)
		if width > share {
			fit = share
			break
		}
		room -= width
	}
	return float32(math.Floor(float64(max(theme.AITableMinColumn*em, min(fit, limit)))))
}
