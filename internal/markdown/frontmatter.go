package markdown

import (
	"strconv"
	"strings"
)

// FrontMatterFormat is the syntax of a front matter block.
type FrontMatterFormat uint8

const (
	FrontMatterYAML FrontMatterFormat = iota
	FrontMatterTOML
)

// FrontMatter is the metadata block at the very start of a Markdown file:
// YAML between "---" and "---" or "...", or TOML between "+++" lines. It spans
// source lines 1 to EndLine, and End is the byte offset just past it. Raw is
// its body without the delimiters, with LF line endings. Fields holds its
// top-level keys in source order, or is nil when the body cannot be split into
// them, in which case it is best shown as Raw.
type FrontMatter struct {
	Format  FrontMatterFormat
	EndLine int
	End     int
	Raw     string
	Fields  []FrontMatterField
}

// FrontMatterField is one top-level key. A Multiline value (a nested map, a
// list, a block scalar or a multi-line TOML string or array) keeps its source
// lines with their common indentation removed. Other values are unquoted and
// have trailing comments removed.
type FrontMatterField struct {
	Key, Value string
	Multiline  bool
}

// ParseFrontMatter finds the front matter that starts on src's first line,
// after an optional byte order mark. Delimiter lines may end in spaces or tabs.
// A block without a closing delimiter is not front matter.
func ParseFrontMatter(src string) (FrontMatter, bool) {
	start := len(src) - len(strings.TrimPrefix(src, "\uFEFF"))
	end, next := frontMatterLine(src, start)
	opener := strings.TrimRight(src[start:end], " \t")
	var format FrontMatterFormat
	switch opener {
	case "---":
		format = FrontMatterYAML
	case "+++":
		format = FrontMatterTOML
	default:
		return FrontMatter{}, false
	}
	bodyStart := next
	for line := 2; next < len(src); line++ {
		lineStart := next
		end, next = frontMatterLine(src, lineStart)
		closer := strings.TrimRight(src[lineStart:end], " \t")
		if closer != opener && (format != FrontMatterYAML || closer != "...") {
			continue
		}
		raw := strings.ReplaceAll(src[bodyStart:lineStart], "\r\n", "\n")
		raw = strings.TrimSuffix(strings.ReplaceAll(raw, "\r", "\n"), "\n")
		fm := FrontMatter{Format: format, EndLine: line, End: next, Raw: raw}
		if format == FrontMatterYAML {
			fm.Fields = yamlFields(raw)
		} else {
			fm.Fields = tomlFields(raw)
		}
		return fm, true
	}
	return FrontMatter{}, false
}

// Blank returns src with fm's lines replaced by empty lines, so a Markdown
// parser skips them while every later line keeps its number.
func (fm FrontMatter) Blank(src string) string {
	return strings.Repeat("\n", fm.EndLine) + src[fm.End:]
}

// frontMatterLine finds the end of the line's content and skips its terminator.
func frontMatterLine(src string, start int) (end, next int) {
	index := strings.IndexAny(src[start:], "\r\n")
	if index < 0 {
		return len(src), len(src)
	}
	end, next = start+index, start+index+1
	if strings.HasPrefix(src[end:], "\r\n") {
		next++
	}
	return end, next
}

// fieldBuilder collects a field's inline value and continuation lines.
type fieldBuilder struct {
	fields []FrontMatterField
	open   bool
	key    string
	inline string
	block  bool // inline is a YAML block scalar indicator or an opened TOML value.
	lines  []string
}

func (b *fieldBuilder) start(key, inline string, block bool) {
	b.flush()
	b.open, b.key, b.inline, b.block = true, key, inline, block
}

func (b *fieldBuilder) flush() {
	if !b.open {
		return
	}
	field := FrontMatterField{Key: b.key, Value: b.inline}
	lines := b.lines
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > 0 || b.block {
		body := dedent(lines)
		switch {
		case b.block && body == "":
			// A block that ended without content shows as written.
		case b.block || b.inline == "":
			field.Value = body
		default:
			field.Value = b.inline + "\n" + body
		}
		field.Multiline = true
	}
	b.fields = append(b.fields, field)
	b.open, b.lines = false, nil
}

func dedent(lines []string) string {
	indent := -1
	for _, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" {
			continue
		}
		if n := len(line) - len(trimmed); indent < 0 || n < indent {
			indent = n
		}
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		if len(line) >= indent && indent > 0 {
			line = line[indent:]
		}
		out[i] = strings.TrimRight(line, " \t")
	}
	return strings.Join(out, "\n")
}

func yamlFields(raw string) []FrontMatterField {
	b := fieldBuilder{fields: []FrontMatterField{}}
	if raw == "" {
		return b.fields
	}
	for line := range strings.SplitSeq(raw, "\n") {
		switch {
		case strings.TrimSpace(line) == "":
			if b.open {
				b.lines = append(b.lines, "")
			}
		case line[0] == '#':
		case line[0] == ' ' || line[0] == '\t' || line == "-" || strings.HasPrefix(line, "- "):
			if !b.open {
				return nil
			}
			b.lines = append(b.lines, line)
		default:
			key, value, ok := yamlKeyValue(line)
			if !ok {
				return nil
			}
			block := value != "" && (value[0] == '|' || value[0] == '>')
			if !block {
				value = plainValue(value)
			}
			b.start(key, value, block)
		}
	}
	b.flush()
	return b.fields
}

// yamlKeyValue splits a top-level "key: value" line.
func yamlKeyValue(line string) (key, value string, ok bool) {
	if line[0] == '"' || line[0] == '\'' {
		text, rest, ok := cutQuoted(line)
		if !ok || !strings.HasPrefix(rest, ":") {
			return "", "", false
		}
		rest = rest[1:]
		if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
			return "", "", false
		}
		return text, strings.TrimSpace(rest), text != ""
	}
	for i := 0; i < len(line); i++ {
		if line[i] == ':' && (i+1 == len(line) || line[i+1] == ' ' || line[i+1] == '\t') {
			key = strings.TrimSpace(line[:i])
			return key, strings.TrimSpace(line[i+1:]), key != "" && !strings.ContainsAny(key[:1], "[{%&*!|>?@`")
		}
	}
	return "", "", false
}

func tomlFields(raw string) []FrontMatterField {
	b := fieldBuilder{fields: []FrontMatterField{}}
	if raw == "" {
		return b.fields
	}
	closer := "" // The delimiter ending an open multi-line string.
	depth := 0   // The bracket depth of an open array or inline table.
	for line := range strings.SplitSeq(raw, "\n") {
		if closer != "" {
			if before, _, found := strings.Cut(line, closer); found {
				line, closer = before, ""
			}
			b.lines = append(b.lines, line)
			continue
		}
		if depth > 0 {
			depth += bracketDepth(line)
			b.lines = append(b.lines, line)
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed[0] == '#' {
			continue
		}
		key, value, ok := tomlKeyValue(trimmed)
		if !ok {
			return nil
		}
		switch {
		case strings.HasPrefix(value, `"""`) || strings.HasPrefix(value, "'''"):
			delim := value[:3]
			if inner, _, found := strings.Cut(value[3:], delim); found {
				b.start(key, inner, false)
			} else {
				b.start(key, "", true)
				closer = delim
				if rest := value[3:]; rest != "" {
					b.lines = append(b.lines, rest)
				}
			}
		case value[0] == '[' || value[0] == '{':
			if depth = bracketDepth(value); depth > 0 {
				b.start(key, "", true)
				b.lines = append(b.lines, value)
			} else {
				b.start(key, plainValue(value), false)
			}
		default:
			b.start(key, plainValue(value), false)
		}
	}
	if closer != "" || depth > 0 {
		return nil
	}
	b.flush()
	return b.fields
}

// tomlKeyValue splits a "key = value" line; table headers do not split.
func tomlKeyValue(line string) (key, value string, ok bool) {
	rest := line
	if line[0] == '"' || line[0] == '\'' {
		text, after, ok := cutQuoted(line)
		if !ok {
			return "", "", false
		}
		key, rest = text, strings.TrimLeft(after, " \t")
		if !strings.HasPrefix(rest, "=") {
			return "", "", false
		}
		rest = rest[1:]
	} else {
		before, after, found := strings.Cut(line, "=")
		key = strings.TrimSpace(before)
		if !found || key == "" || strings.ContainsAny(key, `[]"'#`) {
			return "", "", false
		}
		rest = after
	}
	value = strings.TrimSpace(rest)
	return key, value, value != ""
}

// plainValue unquotes a one-line value or removes its trailing comment.
func plainValue(value string) string {
	if value == "" {
		return ""
	}
	if value[0] == '"' || value[0] == '\'' {
		if text, _, ok := cutQuoted(value); ok {
			return text
		}
		return value
	}
	if value[0] == '#' {
		return ""
	}
	if i := strings.Index(value, " #"); i >= 0 {
		value = value[:i]
	}
	if i := strings.Index(value, "\t#"); i >= 0 {
		value = value[:i]
	}
	return strings.TrimRight(value, " \t")
}

// cutQuoted returns the text of the quoted string that starts s and what
// follows it. Double-quoted strings take Go escapes, which cover the common
// YAML and TOML ones; single-quoted strings take YAML's doubled quote.
func cutQuoted(s string) (text, rest string, ok bool) {
	q := s[0]
	for i := 1; i < len(s); i++ {
		switch {
		case q == '"' && s[i] == '\\':
			i++
		case s[i] != q:
		case q == '\'' && i+1 < len(s) && s[i+1] == '\'':
			i++
		case q == '"':
			if text, err := strconv.Unquote(s[:i+1]); err == nil {
				return text, s[i+1:], true
			}
			return s[1:i], s[i+1:], true
		default:
			return strings.ReplaceAll(s[1:i], "''", "'"), s[i+1:], true
		}
	}
	return "", s, false
}

// bracketDepth returns how many more brackets and braces line opens than it
// closes, outside strings and comments.
func bracketDepth(line string) int {
	depth := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		case '#':
			return depth
		case '"', '\'':
			_, rest, ok := cutQuoted(line[i:])
			if !ok {
				return depth
			}
			i = len(line) - len(rest) - 1
		}
	}
	return depth
}
