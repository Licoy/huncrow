package document

import (
	"bytes"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

const binaryProbeSize = 8 * 1024

func detectKind(path string, data []byte) Kind {
	return detectKindWithStyle(path, data, fsutil.LocalStyle())
}

func detectKindWithStyle(path string, data []byte, style fsutil.PathStyle) Kind {
	if matchesImage(strings.ToLower(style.Ext(path)), data) {
		return Image
	}
	// Logs often hold NUL runs, such as the zero-filled gap a copytruncate
	// rotation leaves behind, so a NUL does not make them binary.
	if bytes.IndexByte(data[:min(len(data), binaryProbeSize)], 0) >= 0 && !IsLogName(style.Base(path)) {
		enc, _ := detectBOM(data)
		if enc != UTF16LE && enc != UTF16BE {
			return Binary
		}
	}
	return Text
}

// IsLogName reports whether the file name names a log: one ending in .log,
// or a rotated log such as app.log.1 or app.log.2026-12-09.
// Compressed rotations such as app.log.gz are not logs.
func IsLogName(name string) bool {
	name = strings.ToLower(name)
	i := strings.LastIndex(name, ".log")
	if i <= 0 {
		return false
	}
	suffix := name[i+len(".log"):]
	if suffix == "" {
		return true
	}
	if suffix[0] != '.' || len(suffix) == 1 {
		return false
	}
	return strings.Trim(suffix[1:], "0123456789-_.") == ""
}

func matchesImage(ext string, data []byte) bool {
	switch ext {
	case ".png", ".apng":
		return bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n"))
	case ".jpg", ".jpeg", ".jfif", ".pjpeg", ".pjp":
		return bytes.HasPrefix(data, []byte("\xff\xd8\xff"))
	case ".gif":
		return bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))
	case ".webp":
		return len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
	case ".ico":
		return bytes.HasPrefix(data, []byte("\x00\x00\x01\x00"))
	case ".cur":
		return bytes.HasPrefix(data, []byte("\x00\x00\x02\x00"))
	case ".bmp":
		return bytes.HasPrefix(data, []byte("BM"))
	case ".tif", ".tiff":
		return bytes.HasPrefix(data, []byte("II*\x00")) || bytes.HasPrefix(data, []byte("MM\x00*"))
	default:
		return false
	}
}

func normalizeEOL(text string) (string, EOL, LineBreaks) {
	crlfCount := strings.Count(text, "\r\n")
	lfCount := strings.Count(text, "\n") - crlfCount
	eol := LF
	if crlfCount > lfCount {
		eol = CRLF
	}
	return strings.ReplaceAll(text, "\r\n", "\n"), eol, lineBreaks(crlfCount, lfCount)
}

func detectIndent(text string) Indent {
	frequencies := make(map[int]int)
	tabLines, spaceLines := 0, 0
	previous := -1
	for line := range strings.SplitSeq(text, "\n") {
		content := strings.TrimLeft(line, " \t")
		if strings.TrimSpace(content) == "" {
			continue
		}
		width := len(line) - len(content)
		if strings.Contains(line[:width], "\t") {
			tabLines++
			previous = -1
			continue
		}
		if width > 0 {
			spaceLines++
		}
		if previous >= 0 && previous != width {
			difference := max(previous, width) - min(previous, width)
			frequencies[difference]++
		}
		previous = width
	}
	if tabLines > spaceLines {
		return Indent{Tabs: true}
	}
	size, count := 0, 0
	for difference, frequency := range frequencies {
		if frequency > count || (frequency == count && difference < size) {
			size, count = difference, frequency
		}
	}
	return Indent{Size: size}
}

// ConvertIndent converts each line's leading ASCII spaces and tabs, preserving
// the rest of the line and its ending. Tabs advance to the next source tab stop.
// When converting an all-space prefix to spaces, complete source indent levels
// are resized and any remaining spaces are kept.
// A nonpositive source size uses the target size. A nonpositive target size
// leaves the text unchanged.
func ConvertIndent(text string, from, to Indent) string {
	if text == "" || to.Size <= 0 {
		return text
	}
	fromSize := from.Size
	if fromSize <= 0 {
		fromSize = to.Size
	}
	var converted strings.Builder
	converted.Grow(len(text))
	for line := range strings.Lines(text) {
		content := strings.TrimLeft(line, " \t")
		width := len(line) - len(content)
		columns, hasTab := 0, false
		for i := range width {
			if line[i] == '\t' {
				columns += fromSize - columns%fromSize
				hasTab = true
			} else {
				columns++
			}
		}
		if to.Tabs {
			converted.WriteString(strings.Repeat("\t", columns/to.Size))
			columns %= to.Size
		} else if !hasTab {
			columns = columns/fromSize*to.Size + columns%fromSize
		}
		converted.WriteString(strings.Repeat(" ", columns))
		converted.WriteString(content)
	}
	return converted.String()
}

// PrepareText normalizes CRLF to LF and applies the requested text cleanup.
// Save uses the returned text before converting line endings and encoding it.
func PrepareText(text string, o SaveOptions) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if o.TrimTrailingSpace {
		text = trimTrailingSpace(text)
	}
	if o.FinalNewline && text != "" {
		text = strings.TrimRight(text, "\n") + "\n"
	}
	return text
}

func trimTrailingSpace(text string) string {
	var trimmed strings.Builder
	trimmed.Grow(len(text))
	for line := range strings.Lines(text) {
		content, newline := strings.CutSuffix(line, "\n")
		trimmed.WriteString(strings.TrimRight(content, " \t"))
		if newline {
			trimmed.WriteByte('\n')
		}
	}
	return trimmed.String()
}
