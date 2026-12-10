package outline

import (
	"strings"

	"github.com/Licoy/huncrow/internal/markdown"
)

// Markdown returns src's headings as a tree in document order.
func Markdown(src string) []Symbol {
	out := markdownOutline{src: src, line: 1}
	if fm, ok := markdown.ParseFrontMatter(src); ok {
		out.offset, out.skipped = fm.End, fm.EndLine
	}
	out.addBlocks(markdown.Parse(src[out.offset:]).Blocks)
	return out.roots
}

type markdownOutline struct {
	src          string
	offset, line int // Original byte offset and one-based parser line of the next source line.
	skipped      int // Original lines removed before parsing.
	roots        []Symbol
	parents      []*Symbol
}

func (out *markdownOutline) addBlocks(blocks []markdown.Block) {
	for _, block := range blocks {
		switch block.Kind {
		case markdown.BlockHeading:
			out.addHeading(block)
		case markdown.BlockQuote:
			out.addBlocks(block.Children)
		case markdown.BlockList:
			for _, item := range block.Items {
				out.addBlocks(item.Blocks)
			}
		}
	}
}

func (out *markdownOutline) addHeading(block markdown.Block) {
	var text strings.Builder
	writeHeadingText(&text, block.Inlines)
	name := strings.Join(strings.Fields(text.String()), " ")
	if name == "" {
		return
	}

	for out.line < block.StartLine {
		_, out.offset = sourceLine(out.src, out.offset)
		out.line++
	}
	start := out.offset
	end, next := sourceLine(out.src, start)
	out.offset, out.line = next, out.line+1
	selectStart := start
	if block.StartLine == block.EndLine {
		selectStart = end - len(strings.TrimLeft(out.src[start:end], " \t"))
	}
	for len(out.parents) > 0 && out.parents[len(out.parents)-1].Level >= block.Level {
		last := len(out.parents) - 1
		out.parents[last].Range.End = start
		out.parents = out.parents[:last]
	}
	// Only the deepest open heading gains children. Every pointer into a
	// sibling slice is popped before another symbol can be appended to it.
	siblings := &out.roots
	if n := len(out.parents); n > 0 {
		siblings = &out.parents[n-1].Children
	}
	*siblings = append(*siblings, Symbol{
		Name:   name,
		Kind:   KindHeading,
		Level:  block.Level,
		Range:  Range{Start: start, End: len(out.src)},
		Select: Range{Start: selectStart, End: end},
		Line:   block.StartLine + out.skipped,
		Anchor: block.Slug,
	})
	out.parents = append(out.parents, &(*siblings)[len(*siblings)-1])
}

func writeHeadingText(text *strings.Builder, inlines []markdown.Inline) {
	for _, inline := range inlines {
		switch inline.Kind {
		case markdown.InlineText, markdown.InlineCode, markdown.InlineImage:
			text.WriteString(inline.Text)
		case markdown.InlineLineBreak:
			text.WriteByte(' ')
		default:
			writeHeadingText(text, inline.Children)
		}
	}
}

// sourceLine finds the end of the line's content and skips its terminator.
func sourceLine(src string, start int) (end, next int) {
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
