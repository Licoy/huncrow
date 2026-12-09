// Package csvtable reads delimiter-separated text, as CSV and TSV files:
// it finds the delimiter, splits lines into fields for coloring columns,
// and parses the text into rows for a table preview. Its parsing is lenient,
// as spreadsheets are: rows may have any number of fields, and a stray quote
// never fails it. All functions are pure and safe for concurrent use.
package csvtable

import (
	"context"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/textcol"
)

// Delimiters a table may have.
const (
	Comma     byte = ','
	Semicolon byte = ';'
	Tab       byte = '\t'
	Pipe      byte = '|'
)

// candidates are the delimiters Detect chooses from, the first winning ties.
var candidates = [...]byte{Comma, Semicolon, Tab, Pipe}

const (
	// detectBytes and detectRecords bound the sample Detect reads.
	detectBytes   = 64 << 10
	detectRecords = 64
	// checkEvery is how many rows Parse reads between looks at its context.
	checkEvery = 1024
)

const bom = "\ufeff"

// IsTablePath reports whether name is a CSV or TSV file by its extension:
// .csv, .tsv or .tab.
func IsTablePath(name string) bool {
	switch ext(name) {
	case ".csv", ".tsv", ".tab":
		return true
	}
	return false
}

// IsTSVPath reports whether name is a tab-separated file: .tsv or .tab.
func IsTSVPath(name string) bool {
	switch ext(name) {
	case ".tsv", ".tab":
		return true
	}
	return false
}

func ext(name string) string {
	return strings.ToLower(path.Ext(strings.ReplaceAll(name, `\`, "/")))
}

// Delimiter returns the delimiter of the file name holding text: a tab for
// .tsv and .tab files, else the one Detect finds.
func Delimiter(name, text string) byte {
	if IsTSVPath(name) {
		return Tab
	}
	return Detect(text)
}

// Detect finds the delimiter of text among the comma, the semicolon, the tab
// and the pipe from its first records: the one splitting the most of them
// into the same number of fields, outside quotes, the earlier in that order
// winning ties. It returns the comma when none splits any.
func Detect(text string) byte {
	text = strings.TrimPrefix(text, bom)
	if len(text) > detectBytes {
		text = text[:detectBytes]
	}
	best, bestScore := Comma, 0
	for _, d := range candidates {
		var counts []int
		for i := 0; i < len(text) && len(counts) < detectRecords; {
			if n := lineBreak(text, i); n > 0 {
				i += n
				continue
			}
			delims := 0
			for {
				_, i = readField(text, i, d)
				if i < len(text) && text[i] == d {
					i++
					delims++
					continue
				}
				i += lineBreak(text, i)
				break
			}
			counts = append(counts, delims)
		}
		if _, score := mode(counts); score > bestScore {
			best, bestScore = d, score
		}
	}
	return best
}

// mode returns the most frequent nonzero value of counts, the larger among
// equally frequent ones, and how many times it occurs.
func mode(counts []int) (value, n int) {
	seen := map[int]int{}
	for _, c := range counts {
		if c == 0 {
			continue
		}
		seen[c]++
		if k := seen[c]; k > n || k == n && c > value {
			value, n = c, k
		}
	}
	return value, n
}

// State is where a line of a table starts: in which field, and whether
// inside quotes, a quoted field going on from the line before. Its zero
// value is the start of a record.
type State uint64

// Quoted reports whether the line starts inside a quoted field.
func (s State) Quoted() bool { return s&1 != 0 }

// Column returns the field, from 0, the line starts in.
func (s State) Column() int { return int(s >> 1) }

func state(col int, quoted bool) State {
	s := State(col) << 1
	if quoted {
		s |= 1
	}
	return s
}

// Span is a run of a line, from the end of the span before it, or the start
// of the line, to End, a byte offset: part of field Column, from 0, or a
// delimiter when Column is -1.
type Span struct {
	End    int
	Column int
}

// ScanLine appends the spans of line, which has no line break, to dst,
// starting in st, and returns them with the state the next line starts in:
// the zero State, unless the line ends inside a quoted field. A quote opens
// a quoted field only at its start; inside it, two quotes are one, and
// delimiters and line breaks are part of the field.
func ScanLine(line string, delim byte, st State, dst []Span) ([]Span, State) {
	col, quoted := st.Column(), st.Quoted()
	atStart := !quoted && st == 0
	last := 0 // where the latest span ends
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case quoted:
			if ch == '"' {
				if i+1 < len(line) && line[i+1] == '"' {
					i++
				} else {
					quoted = false
				}
			}
		case ch == delim:
			if last < i {
				dst = append(dst, Span{End: i, Column: col})
			}
			dst = append(dst, Span{End: i + 1, Column: -1})
			last = i + 1
			col++
			atStart = true
			continue
		case ch == '"' && atStart:
			quoted = true
		}
		atStart = false
	}
	if n := len(line); last < n {
		dst = append(dst, Span{End: n, Column: col})
	}
	if quoted {
		return dst, state(col, true)
	}
	return dst, 0
}

// Limits bound what Parse reads of a table: at most Rows rows, the header
// among them, and Columns fields of each. Zero means no limit.
type Limits struct {
	Rows, Columns int
}

// DefaultLimits are the limits of a preview.
var DefaultLimits = Limits{Rows: 100_000, Columns: 256}

// Table is a parsed table.
type Table struct {
	// Rows are the records of the table, the header first, each with the
	// fields it has, which may be fewer or more than the header's. Blank
	// lines are left out.
	Rows [][]string
	// Columns is the number of fields of the longest row.
	Columns int
	// Widest holds the field of each column, from 0, that is widest in
	// display columns (Width), for sizing the column.
	Widest []string
	// MoreRows and MoreColumns report that rows or fields past the limits
	// were left out.
	MoreRows, MoreColumns bool
}

// Parse parses text, separated by delim, into a table within lim. A byte
// order mark at its start is skipped; lines end in LF, CRLF or CR; quoted
// fields hold delimiters, line breaks (as LF) and doubled quotes, and text
// after the closing quote of a field joins it. It returns ctx's error when
// ctx is done before it finishes.
func Parse(ctx context.Context, text string, delim byte, lim Limits) (*Table, error) {
	text = strings.TrimPrefix(text, bom)
	t := &Table{}
	var widths []int
	var row []string
	i := 0
	for i < len(text) {
		if len(t.Rows)%checkEvery == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		// A blank line holds no record.
		if n := lineBreak(text, i); n > 0 {
			i += n
			continue
		}
		if lim.Rows > 0 && len(t.Rows) >= lim.Rows {
			t.MoreRows = true
			break
		}
		row = row[:0]
		for {
			var field string
			field, i = readField(text, i, delim)
			if lim.Columns <= 0 || len(row) < lim.Columns {
				row = append(row, field)
			} else {
				t.MoreColumns = true
			}
			if i < len(text) && text[i] == delim {
				i++
				continue
			}
			i += lineBreak(text, i)
			break
		}
		rec := append([]string(nil), row...)
		t.Rows = append(t.Rows, rec)
		for len(widths) < len(rec) {
			widths = append(widths, -1)
			t.Widest = append(t.Widest, "")
		}
		for j, f := range rec {
			if w := Width(f, maxWidest); w > widths[j] {
				widths[j], t.Widest[j] = w, f
			}
		}
	}
	t.Columns = len(t.Widest)
	return t, nil
}

// maxWidest is the most display columns Parse counts of a field when it
// finds the widest of a column: wider fields are cut in the preview.
const maxWidest = 2 * MaxCellWidth

// lineBreak returns the length of the line break at text[i]: 2 for CRLF, 1
// for LF or CR, else 0.
func lineBreak(text string, i int) int {
	if i >= len(text) {
		return 0
	}
	switch text[i] {
	case '\n':
		return 1
	case '\r':
		if i+1 < len(text) && text[i+1] == '\n' {
			return 2
		}
		return 1
	}
	return 0
}

// readField reads the field at text[i] up to the delimiter or the line
// break after it, which it leaves, and returns it and where it ends.
func readField(text string, i int, delim byte) (string, int) {
	if i >= len(text) || text[i] != '"' {
		start := i
		for i < len(text) && text[i] != delim && text[i] != '\n' && text[i] != '\r' {
			i++
		}
		return text[start:i], i
	}
	// A quoted field, and what follows its closing quote up to the
	// delimiter. Without doubled quotes, CRs or text after it, the field is
	// part of text.
	i++
	start := i
	var b *strings.Builder
	for i < len(text) {
		ch := text[i]
		if ch == '"' {
			if i+1 < len(text) && text[i+1] == '"' {
				if b == nil {
					b = &strings.Builder{}
				}
				b.WriteString(text[start : i+1])
				i += 2
				start = i
				continue
			}
			break
		}
		if ch == '\r' && i+1 < len(text) && text[i+1] == '\n' {
			if b == nil {
				b = &strings.Builder{}
			}
			b.WriteString(text[start:i])
			i++
			start = i
			continue
		}
		i++
	}
	end := i
	if i < len(text) {
		i++ // the closing quote
	}
	rest := i
	for i < len(text) && text[i] != delim && text[i] != '\n' && text[i] != '\r' {
		i++
	}
	if b == nil && rest == i {
		return text[start:end], i
	}
	if b == nil {
		b = &strings.Builder{}
	}
	b.WriteString(text[start:end])
	b.WriteString(text[rest:i])
	return b.String(), i
}

// MaxCellWidth is the most display columns Cell shows of a field.
const MaxCellWidth = 120

// Width returns the display width of s as Cell shows it, counting no
// further than limit when it is above 0.
func Width(s string, limit int) int {
	w := 0
	for _, r := range s {
		switch r {
		case '\n', '\r', '\t':
			w++
		default:
			w += textcol.RuneWidth(r)
		}
		if limit > 0 && w >= limit {
			return limit
		}
	}
	return w
}

// Cell returns field s as a table shows it, on one line: each line break as
// ↵, each tab as a space, and cut at limit display columns with an ellipsis
// when it is above 0 and s is wider.
func Cell(s string, limit int) string {
	cut := limit > 0 && Width(s, limit+1) > limit
	if !cut && !strings.ContainsAny(s, "\n\r\t") {
		return s
	}
	var b strings.Builder
	w := 0
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		out, rw := s[i:i+n], textcol.RuneWidth(r)
		switch r {
		case '\r':
			if i+1 < len(s) && s[i+1] == '\n' {
				n = 2
			}
			out, rw = "↵", 1
		case '\n':
			out, rw = "↵", 1
		case '\t':
			out, rw = " ", 1
		}
		if cut && w+rw > limit-1 {
			b.WriteString("…")
			break
		}
		b.WriteString(out)
		w += rw
		i += n
	}
	return b.String()
}
