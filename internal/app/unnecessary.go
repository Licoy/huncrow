package app

import (
	"cmp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/theme"
)

// unnecessaryState tracks active dimmed byte ranges for one wrapped language
// instance as the buffer's highlighter follows edits on the main thread.
type unnecessaryState struct {
	ranges  []editor.Range
	version uint64
}

// unnecessaryOverlay records a buffer's unwrapped base language alongside its
// active dimming wrapper. Accessed on the UI thread only.
type unnecessaryOverlay struct {
	base    *editor.Language
	mode    theme.UnnecessaryTokenMode
	wrapped *editor.Language
	state   *unnecessaryState
}

// unnecessaryHighlighter wraps a language highlighter and remaps tokens inside
// LSP DiagnosticTag.Unnecessary ranges to dimmed token kinds while keeping
// edits synchronized with the buffer.
type unnecessaryHighlighter struct {
	base    editor.Highlighter
	text    editor.Snapshot
	mode    theme.UnnecessaryTokenMode
	state   *unnecessaryState
	ranges  []editor.Range
	scratch []editor.Token
}

func (h *unnecessaryHighlighter) Edit(old, next editor.Snapshot, changes []editor.Change) {
	if h.base != nil {
		h.base.Edit(old, next, changes)
	}
	h.text = next
	h.ranges = mapUnnecessaryRanges(h.ranges, changes, next.Len())
	if h.state != nil {
		h.state.ranges = h.ranges
		h.state.version = next.Version()
	}
}

func (h *unnecessaryHighlighter) Highlight(last int, budget time.Duration) bool {
	if h.base == nil {
		return true
	}
	return h.base.Highlight(last, budget)
}

func (h *unnecessaryHighlighter) Tokens(i int, text string, dst []editor.Token) ([]editor.Token, bool) {
	var exact bool
	if h.base != nil {
		h.scratch, exact = h.base.Tokens(i, text, h.scratch[:0])
	} else {
		h.scratch = h.scratch[:0]
		if len(text) > 0 {
			h.scratch = append(h.scratch, editor.Token{End: len(text), Kind: editor.TokenText})
		}
		exact = true
	}
	if len(text) == 0 || len(h.ranges) == 0 || i < 0 || i >= h.text.LineCount() {
		return append(dst, h.scratch...), exact
	}
	return applyUnnecessaryDimming(dst, h.scratch, len(text), h.text.LineStart(i), h.ranges, h.mode), exact
}

// unnecessaryTokenModeFor chooses the safe dimming slot allocation for base.
// Markdown and Diff lexers emit heading/emphasis/strong/code/inserted/deleted
// tokens, so they only use TokenInvalid; code languages get full hue-preserving
// dimmed slots.
func unnecessaryTokenModeFor(base *editor.Language) theme.UnnecessaryTokenMode {
	if base == nil {
		return theme.UnnecessaryTokensMinimal
	}
	switch strings.ToLower(base.Name) {
	case "markdown", "diff":
		return theme.UnnecessaryTokensMinimal
	default:
		return theme.UnnecessaryTokensFull
	}
}

// wrapUnnecessaryLanguage returns a shallow copy of base whose Highlighter
// dims tokens inside state.ranges using mode.
func wrapUnnecessaryLanguage(base *editor.Language, mode theme.UnnecessaryTokenMode, state *unnecessaryState) *editor.Language {
	var lang editor.Language
	var baseHighlighter func(editor.Snapshot, func()) editor.Highlighter
	var baseTokenizer editor.Tokenizer
	if base != nil {
		lang = *base
		baseHighlighter = base.Highlighter
		baseTokenizer = base.Tokenizer
	}
	lang.Highlighter = func(text editor.Snapshot, invalidate func()) editor.Highlighter {
		var inner editor.Highlighter
		switch {
		case baseHighlighter != nil:
			inner = baseHighlighter(text, invalidate)
		case baseTokenizer != nil:
			inner = editor.NewTokenHighlighter(baseTokenizer, text)
		}
		var ranges []editor.Range
		if text.Version() == state.version {
			ranges = slices.Clone(state.ranges)
		} else {
			ranges = normalizeUnnecessaryRanges(state.ranges, text.Len())
		}
		return &unnecessaryHighlighter{
			base:   inner,
			text:   text,
			mode:   mode,
			state:  state,
			ranges: ranges,
		}
	}
	return &lang
}

// bufferBaseLanguage returns buf's underlying syntax language, unwrapping any
// active unnecessary-code dimming overlay.
func (w *Workbench) bufferBaseLanguage(buf *editor.Buffer) *editor.Language {
	if buf == nil {
		return nil
	}
	cur := buf.Language()
	if ov := w.unnecessary[buf]; ov != nil && cur == ov.wrapped {
		return ov.base
	}
	return cur
}

// bufferUnnecessaryMode returns the dimmed token mode active on buf, or
// UnnecessaryTokensNone when buf has no active dimming wrapper.
func (w *Workbench) bufferUnnecessaryMode(buf *editor.Buffer) theme.UnnecessaryTokenMode {
	if buf == nil || w.unnecessary == nil {
		return theme.UnnecessaryTokensNone
	}
	ov := w.unnecessary[buf]
	if ov == nil || buf.Language() != ov.wrapped {
		return theme.UnnecessaryTokensNone
	}
	return ov.mode
}

// setBufferBaseLanguage updates buf's underlying syntax language, preserving
// active unnecessary-code dimming when ranges are valid for the current buffer
// version.
func (w *Workbench) setBufferBaseLanguage(buf *editor.Buffer, base *editor.Language) {
	if buf == nil {
		return
	}
	ov := w.unnecessary[buf]
	if ov == nil || buf.Language() != ov.wrapped || ov.state == nil || len(ov.state.ranges) == 0 || ov.state.version != buf.Version() {
		if ov != nil {
			delete(w.unnecessary, buf)
		}
		buf.SetLanguage(base)
		return
	}
	mode := unnecessaryTokenModeFor(base)
	state := &unnecessaryState{
		ranges:  slices.Clone(ov.state.ranges),
		version: ov.state.version,
	}
	wrapped := wrapUnnecessaryLanguage(base, mode, state)
	w.unnecessary[buf] = &unnecessaryOverlay{
		base:    base,
		mode:    mode,
		wrapped: wrapped,
		state:   state,
	}
	buf.SetLanguage(wrapped)
}

// setBufferUnnecessary applies ranges as dimmed unnecessary regions on buf, or
// restores the unwrapped base language when ranges is empty.
func (w *Workbench) setBufferUnnecessary(buf *editor.Buffer, ranges []editor.Range) {
	if buf == nil {
		return
	}
	ver := buf.Version()
	norm := normalizeUnnecessaryRanges(ranges, buf.Len())
	if len(norm) == 0 {
		w.clearBufferUnnecessary(buf)
		return
	}
	base := w.bufferBaseLanguage(buf)
	mode := unnecessaryTokenModeFor(base)
	if ov := w.unnecessary[buf]; ov != nil && buf.Language() == ov.wrapped && ov.base == base && ov.mode == mode &&
		ov.state != nil && ov.state.version == ver && slices.Equal(ov.state.ranges, norm) {
		return
	}
	if w.unnecessary == nil {
		w.unnecessary = make(map[*editor.Buffer]*unnecessaryOverlay)
	}
	state := &unnecessaryState{
		ranges:  norm,
		version: ver,
	}
	wrapped := wrapUnnecessaryLanguage(base, mode, state)
	w.unnecessary[buf] = &unnecessaryOverlay{
		base:    base,
		mode:    mode,
		wrapped: wrapped,
		state:   state,
	}
	buf.SetLanguage(wrapped)
}

// clearBufferUnnecessary removes any active dimming overlay from buf and
// restores its base language if buf still holds the wrapped language.
func (w *Workbench) clearBufferUnnecessary(buf *editor.Buffer) {
	if buf == nil || w.unnecessary == nil {
		return
	}
	ov := w.unnecessary[buf]
	if ov == nil {
		return
	}
	delete(w.unnecessary, buf)
	if buf.Language() == ov.wrapped {
		buf.SetLanguage(ov.base)
	}
}

// unnecessaryRangesFromDiagnostics extracts normalized byte ranges for
// DiagnosticTagUnnecessary items from ordered LSP diagnostics aligned with
// SetDiagnostics' moved output. It returns ok=false if SetDiagnostics dropped a
// too-stale update so callers keep existing dimmed ranges intact.
func unnecessaryRangesFromDiagnostics(ordered []lsp.Diagnostic, submitted, moved []editor.Diagnostic, bufLen int) ([]editor.Range, bool) {
	if len(ordered) == 0 {
		return nil, len(moved) == 0
	}
	if len(moved) != len(submitted) || len(ordered) != len(submitted) {
		return nil, false
	}
	for i := range submitted {
		if moved[i].Message != submitted[i].Message ||
			moved[i].Source != submitted[i].Source ||
			moved[i].Severity != submitted[i].Severity {
			return nil, false
		}
	}
	var ranges []editor.Range
	for i, d := range ordered {
		if !d.HasTag(lsp.DiagnosticTagUnnecessary) {
			continue
		}
		start := max(0, min(moved[i].Start, bufLen))
		end := max(start, min(moved[i].End, bufLen))
		if end > start {
			ranges = append(ranges, editor.Range{Start: start, End: end})
		}
	}
	return normalizeUnnecessaryRanges(ranges, bufLen), true
}

// normalizeUnnecessaryRanges clamps, drops empty ranges, sorts, and merges
// overlapping or adjacent ranges within [0, bufLen].
func normalizeUnnecessaryRanges(ranges []editor.Range, bufLen int) []editor.Range {
	if len(ranges) == 0 || bufLen <= 0 {
		return nil
	}
	out := make([]editor.Range, 0, len(ranges))
	for _, r := range ranges {
		start := max(0, min(r.Start, bufLen))
		end := max(start, min(r.End, bufLen))
		if end > start {
			out = append(out, editor.Range{Start: start, End: end})
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, func(a, b editor.Range) int {
		if c := cmp.Compare(a.Start, b.Start); c != 0 {
			return c
		}
		return cmp.Compare(a.End, b.End)
	})
	merged := out[:1]
	for _, r := range out[1:] {
		last := &merged[len(merged)-1]
		if r.Start <= last.End {
			last.End = max(last.End, r.End)
			continue
		}
		merged = append(merged, r)
	}
	return merged
}

// mapUnnecessaryRanges moves ranges through an edit's ordered changes using
// the same boundary bias as editor diagnostics (Start right, End left).
func mapUnnecessaryRanges(ranges []editor.Range, changes []editor.Change, bufLen int) []editor.Range {
	if len(ranges) == 0 || bufLen <= 0 {
		return nil
	}
	if len(changes) == 0 {
		return normalizeUnnecessaryRanges(ranges, bufLen)
	}
	mapped := make([]editor.Range, 0, len(ranges))
	for _, r := range ranges {
		start := mapChangeOffset(r.Start, changes, true)
		end := mapChangeOffset(r.End, changes, false)
		if end > start {
			mapped = append(mapped, editor.Range{Start: start, End: end})
		}
	}
	return normalizeUnnecessaryRanges(mapped, bufLen)
}

func mapChangeOffset(off int, changes []editor.Change, biasRight bool) int {
	i, _ := slices.BinarySearchFunc(changes, off, func(c editor.Change, o int) int {
		if c.OldStart <= o {
			return -1
		}
		return 1
	})
	if i == 0 {
		return off
	}
	if !biasRight {
		for i > 1 && changes[i-2].OldStart == off {
			i--
		}
	}
	c := changes[i-1]
	switch {
	case off > c.OldEnd || off == c.OldEnd && c.OldEnd > c.OldStart:
		return off + c.NewEnd - c.OldEnd
	case off == c.OldStart && !biasRight:
		return c.NewStart
	case off == c.OldStart && c.OldStart == c.OldEnd:
		return c.NewEnd
	case !biasRight:
		return c.NewStart
	default:
		return c.NewEnd
	}
}

// applyUnnecessaryDimming splits tokens on a line of length lineLen starting at
// document offset lineStart so sub-spans overlapping ranges use dimmed token
// kinds under mode.
func applyUnnecessaryDimming(dst, toks []editor.Token, lineLen, lineStart int, ranges []editor.Range, mode theme.UnnecessaryTokenMode) []editor.Token {
	if lineLen <= 0 || len(ranges) == 0 || mode == theme.UnnecessaryTokensNone {
		return append(dst, toks...)
	}
	lineEnd := lineStart + lineLen
	ri := sort.Search(len(ranges), func(k int) bool { return ranges[k].End > lineStart })
	if ri >= len(ranges) || ranges[ri].Start >= lineEnd {
		return append(dst, toks...)
	}

	baseLen := len(dst)
	prevEnd := 0
	emit := func(end int, kind editor.TokenKind) {
		if end <= prevEnd {
			return
		}
		prevEnd = end
		if len(dst) > baseLen && dst[len(dst)-1].Kind == kind {
			dst[len(dst)-1].End = end
			return
		}
		dst = append(dst, editor.Token{End: end, Kind: kind})
	}

	emitSpan := func(from, to int, kind editor.TokenKind) {
		pos := from
		for ri < len(ranges) && ranges[ri].End <= lineStart+pos {
			ri++
		}
		for pos < to {
			if ri >= len(ranges) {
				emit(to, kind)
				return
			}
			rStart := max(ranges[ri].Start-lineStart, 0)
			rEnd := min(ranges[ri].End-lineStart, lineLen)
			if rEnd <= pos {
				ri++
				continue
			}
			if rStart >= to {
				emit(to, kind)
				return
			}
			if pos < rStart {
				next := min(rStart, to)
				emit(next, kind)
				pos = next
			}
			if pos < to && pos < rEnd {
				dimEnd := min(rEnd, to)
				emit(dimEnd, theme.DimTokenKind(kind, mode))
				pos = dimEnd
			}
			if rEnd <= pos {
				ri++
			}
		}
	}

	tokPos := 0
	for _, tk := range toks {
		end := min(tk.End, lineLen)
		if end <= tokPos {
			continue
		}
		emitSpan(tokPos, end, tk.Kind)
		tokPos = end
	}
	if tokPos < lineLen {
		emitSpan(tokPos, lineLen, editor.TokenText)
	}
	return dst
}
