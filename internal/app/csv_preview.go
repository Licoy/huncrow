package app

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/csvtable"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// csvParseDelay is how long edits settle before the table preview parses
// the source again.
const csvParseDelay = 300 * time.Millisecond

var (
	csvLangOnce sync.Once
	csvLangs    map[byte]*editor.Language
)

// csvTokenizer colors the columns of delimited text in turn, and its
// delimiters as punctuation. A quoted field going on to the next line keeps
// its column there.
type csvTokenizer struct{ delim byte }

func (t csvTokenizer) Tokenize(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	spans, next := csvtable.ScanLine(line, t.delim, csvtable.State(state), nil)
	for _, s := range spans {
		kind := editor.TokenPunctuation
		if s.Column >= 0 {
			kind = theme.CSVColumnTokens[s.Column%len(theme.CSVColumnTokens)]
		}
		tokens = append(tokens, editor.Token{End: s.End, Kind: kind})
	}
	return tokens, uint64(next)
}

// csvLanguage returns the language of a table separated by delim: TSV for a
// tab, which the Tab key types, and CSV for the comma, the semicolon or the
// pipe.
func csvLanguage(delim byte) *editor.Language {
	csvLangOnce.Do(func() {
		csvLangs = map[byte]*editor.Language{}
		for _, d := range []byte{csvtable.Comma, csvtable.Semicolon, csvtable.Pipe, csvtable.Tab} {
			l := &editor.Language{Name: "CSV", Tokenizer: csvTokenizer{delim: d}}
			switch d {
			case csvtable.Comma:
				l.Extensions = []string{".csv"}
			case csvtable.Tab:
				l.Name, l.Extensions, l.HardTabs = "TSV", []string{".tsv", ".tab"}, true
			}
			csvLangs[d] = l
		}
	})
	if l := csvLangs[delim]; l != nil {
		return l
	}
	return csvLangs[csvtable.Comma]
}

// csvLanguageDelimiter returns the delimiter of l when it is a CSV or TSV
// language.
func csvLanguageDelimiter(l *editor.Language) (byte, bool) {
	if l == nil {
		return 0, false
	}
	t, ok := l.Tokenizer.(csvTokenizer)
	return t.delim, ok
}

// isCSVTab reports whether t is a CSV or TSV text tab, which previews as a
// table: by its language, or by its name when it has no highlighting.
func isCSVTab(t *docTab) bool {
	if t == nil || t.kind != kindText || t.st == nil {
		return false
	}
	l := t.st.Buffer.Language()
	if _, ok := csvLanguageDelimiter(l); ok {
		return true
	}
	return l == nil && csvtable.IsTablePath(t.path)
}

// csvPreview is the table preview of a CSV text tab, parsed off the UI
// thread.
type csvPreview struct {
	ver     uint64 // buffer version of the latest parse
	parsed  bool   // a parse has finished
	parsing bool
	gen     uint64 // of the parse in flight
	cancel  context.CancelFunc

	table *csvtable.Table
	rows  ui.ListState

	// widths are the columns' widths for table, the row numbers' first.
	widths   []float32
	widthsOf *csvtable.Table
}

// reset drops the preview and stops its parse, as its tab closes or loads
// another document.
func (s *csvPreview) reset() {
	if s.cancel != nil {
		s.cancel()
	}
	*s = csvPreview{gen: s.gen + 1}
}

// syncCSVPreview parses t's source again once edits settle, when it
// changed since the latest parse. The first parse starts at once.
func (w *Workbench) syncCSVPreview(t *docTab) {
	s := &t.csv
	if s.parsing || s.parsed && s.ver == t.st.Buffer.Version() {
		return
	}
	s.parsing = true
	s.gen++
	gen := s.gen
	start := func() {
		if t.csv.gen != gen {
			return
		}
		if !w.hasTab(t) || !isCSVTab(t) {
			t.csv.parsing = false
			return
		}
		if t.csv.cancel != nil {
			t.csv.cancel()
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.csv.cancel = cancel
		snap, path := t.st.Buffer.Snapshot(), t.path
		delim, known := csvLanguageDelimiter(t.st.Buffer.Language())
		go func() {
			text := snap.String()
			if !known {
				delim = csvtable.Delimiter(path, text)
			}
			tb, err := csvtable.Parse(ctx, text, delim, csvtable.DefaultLimits)
			cancel()
			w.updateLive(func() {
				if t.csv.gen != gen {
					return
				}
				t.csv.parsing, t.csv.cancel = false, nil
				if err != nil {
					return
				}
				t.csv.parsed, t.csv.ver, t.csv.table = true, snap.Version(), tb
			})
		}()
	}
	if !s.parsed {
		start()
		return
	}
	time.AfterFunc(csvParseDelay, func() { w.updateLive(start) })
}

// csvColumnWidths returns the widths the columns of tb start at: the row
// numbers', then each column's, fitting its widest cell within
// theme.CSVColumnMinWidth and theme.CSVColumnMaxWidth.
func csvColumnWidths(c *ui.Context, tb *csvtable.Table) []float32 {
	fit := func(text string) float32 {
		w, _ := c.MeasureText(0, ui.Span{Text: text, Size: theme.FontUI})
		return min(max(w+theme.CSVCellPadX, theme.CSVColumnMinWidth), theme.CSVColumnMaxWidth)
	}
	widths := make([]float32, 0, tb.Columns+1)
	widths = append(widths, fit(strconv.Itoa(max(len(tb.Rows)-1, 1))))
	for _, s := range tb.Widest {
		widths = append(widths, fit(csvtable.Cell(s, csvtable.MaxCellWidth)))
	}
	return widths
}

// csvPreviewPane shows t's source as a table, its first row the header, in
// place of, or beside, the source.
func (w *Workbench) csvPreviewPane(c *ui.Context, p *theme.Palette, t *docTab) {
	s := &t.csv
	w.syncCSVPreview(t)
	tb := s.table
	if tb == nil {
		ui.Box(c).Grow(1).MinHeight(0).MinWidth(0).Background(p.InsetFill())
		return
	}
	if len(tb.Rows) == 0 {
		ui.Column(c).Grow(1).MinHeight(0).MinWidth(0).Background(p.InsetFill()).Children(func() {
			notice(c, p, icons.List, locales.CsvPreviewEmpty(), "", nil)
		})
		return
	}
	if s.widthsOf != tb {
		s.widths, s.widthsOf = csvColumnWidths(c, tb), tb
	}
	header := tb.Rows[0]
	cols := make([]ui.TableColumn, 0, tb.Columns+1)
	cols = append(cols, ui.TableColumn{Title: locales.CsvPreviewRowNumber(), ID: "#", Width: s.widths[0],
		Align: ui.End, Fixed: true, RowHeader: true})
	for j := range tb.Columns {
		title := ""
		if j < len(header) {
			title = csvtable.Cell(header[j], csvtable.MaxCellWidth)
		}
		cols = append(cols, ui.TableColumn{Title: title, ID: strconv.Itoa(j), Width: s.widths[j+1],
			MinWidth: theme.CSVColumnMinWidth})
	}
	s.rows.RowHeight = theme.CSVRowHeight
	id := strconv.Itoa(t.id)
	ui.Column(c).Grow(1).MinHeight(0).MinWidth(0).Background(p.InsetFill()).Children(func() {
		if msg := csvLimitText(tb); msg != "" {
			banner(c.Key("csv-limit-"+id), p, icons.Info, p.Info, msg, nil)
		}
		ui.Table(c.Key("csv-table-"+id), &s.rows, cols, len(tb.Rows)-1, func(row, col int) {
			if col == 0 {
				ui.Text(c, strconv.Itoa(row+1)).FontSize(theme.FontUI).TextColor(p.Text3).SingleLine()
				return
			}
			text := ""
			if r := tb.Rows[row+1]; col-1 < len(r) {
				text = csvtable.Cell(r[col-1], csvtable.MaxCellWidth)
			}
			ui.Text(c, text).FontSize(theme.FontUI).TextColor(p.Text).SingleLine()
		}).Grow(1).MinHeight(0).Label(t.name())
	})
}

// csvLimitText tells what of tb the preview leaves out, or is empty.
func csvLimitText(tb *csvtable.Table) string {
	switch {
	case tb.MoreRows && tb.MoreColumns:
		return locales.CsvPreviewRowsLimited(len(tb.Rows)) + " " + locales.CsvPreviewColumnsLimited(tb.Columns)
	case tb.MoreRows:
		return locales.CsvPreviewRowsLimited(len(tb.Rows))
	case tb.MoreColumns:
		return locales.CsvPreviewColumnsLimited(tb.Columns)
	}
	return ""
}

// csvSplitView shows t's source beside its table preview.
func (w *Workbench) csvSplitView(c *ui.Context, p *theme.Palette, t *docTab) {
	if w.mdSplitPct <= 0 || w.mdSplitPct >= 100 {
		w.mdSplitPct = theme.MarkdownSplitDefault
	}
	ui.SplitPercent(
		c.Key("csv-split-"+strconv.Itoa(t.id)),
		&w.mdSplitPct,
		func() { w.codeEditorView(c, p, t, "editor-"+strconv.Itoa(t.id)) },
		func() { w.csvPreviewPane(c, p, t) },
	).SplitReset(theme.MarkdownSplitDefault).Grow(1).MinHeight(0)
}
