package app

import (
	"context"
	"slices"
	"sort"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/vim"
	"github.com/Licoy/huncrow/locales"
)

type vimSearchState struct {
	preview         *vimSearchPreview
	searchOutcome   VimSearchOutcome
	matchVersion    uint64
	highlights      vimHighlightKey
	highlightGen    uint64
	highlightCancel context.CancelFunc
	backgrounds     []editor.TextBackground
	highlightScroll float64
}

type vimHighlightKey struct {
	query   vim.HighlightQuery
	version uint64
	color   ui.Color
	lines   vim.LineRange
}

func (v *vimView) clearHighlights() {
	v.highlightGen++
	if v.highlightCancel != nil {
		v.highlightCancel()
		v.highlightCancel = nil
	}
	v.highlights = vimHighlightKey{}
	v.backgrounds = nil
	v.state.TextBackgrounds = nil
}

// Keep the scan independent of navigation. Only the final overlay moves for
// n and N, and the underlying matches survive a change of caret or direction.
func (v *vimView) configureSearchHighlights() {
	if v.preview != nil {
		if v.preview.origin != v.selectionStamp() {
			v.cancelPrompt()
		} else if v.session.Status().PromptText != "" {
			v.showPreviewHighlight()
			return
		}
	}
	query := v.session.HighlightQuery()
	if query == (vim.HighlightQuery{}) {
		if v.highlights != (vimHighlightKey{}) {
			v.clearHighlights()
		}
		return
	}
	p := v.w.currentPalette()
	v.highlightScroll = v.state.ScrollY()
	key := vimHighlightKey{query: query, version: v.buffer.Version(), color: p.InfoSoft, lines: v.highlightLines()}
	if key != v.highlights {
		if v.session.Status().Searching {
			return
		}
		v.clearHighlights()
		v.scanHighlights(key)
	}
	v.state.TextBackgrounds = v.backgrounds
	if match := v.session.Status().Match; match != nil && v.matchVersion == key.version && v.highlightContains(match) {
		v.state.TextBackgrounds = append(v.backgrounds, editor.TextBackground{
			Start: match.Start, End: match.End, Color: p.Select,
		})
	}
}

// MyGo walks every supplied range each frame. Cache a screen on either side
// of the viewport and rescan only when the visible lines leave that interval.
// ScrollY accounts for a jump in this frame, before VisibleLines is repainted.
func (v *vimView) highlightLines() vim.LineRange {
	st := v.state
	n := v.buffer.LineCount()
	lineAt := func(y float64) int {
		return min(n-1, sort.Search(n, func(i int) bool { return st.LineTop(i+1) > y }))
	}
	top, height := st.ScrollY(), st.ViewportHeight()
	first, last := lineAt(top), lineAt(top+height)
	cached := v.highlights.lines
	if v.highlights.version == v.buffer.Version() && first >= cached.First && last <= cached.Last {
		return cached
	}
	return vim.LineRange{First: lineAt(top - height), Last: lineAt(top + height + height)}
}

// A case option may change without a new search or buffer edit. Do not
// keep the previous hit active when it no longer matches the query.
func (v *vimView) highlightContains(match *vim.Match) bool {
	ranges := v.backgrounds
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i].End > match.Start })
	return i < len(ranges) && ranges[i].Start <= match.Start && match.End <= ranges[i].End
}

func (v *vimView) scanHighlights(key vimHighlightKey) {
	ctx, cancel := v.w.vimJobContext()
	v.highlights, v.highlightCancel = key, cancel
	generation, snapshot, w := v.highlightGen, v.buffer.Snapshot(), v.w
	go func() {
		ranges, err := key.backgrounds(ctx, snapshot)
		w.updateLive(func() {
			if generation != v.highlightGen {
				return
			}
			cancel()
			v.highlightCancel = nil
			if !w.ownsVimView(v) || w.activeTabIn(v.tab.group) != v.tab ||
				key.version != v.buffer.Version() || key.query != v.session.HighlightQuery() {
				v.highlights = vimHighlightKey{}
				return
			}
			if err != nil {
				w.logf(outputApp, true, locales.VimMsgActionFailedArg(err.Error()))
				return
			}
			v.backgrounds = ranges
		})
	}()
}

func (key vimHighlightKey) backgrounds(ctx context.Context, snapshot vim.Text) ([]editor.TextBackground, error) {
	var ranges []editor.TextBackground
	for hit, err := range key.query.Matches(ctx, snapshot, key.lines) {
		if err != nil {
			return nil, err
		}
		// Paint adjacent or overlapping matches once, including dense repeats.
		if i := len(ranges) - 1; i >= 0 && ranges[i].End >= hit.Start {
			ranges[i].End = max(ranges[i].End, hit.End)
			continue
		}
		ranges = append(ranges, editor.TextBackground{Start: hit.Start, End: hit.End, Color: key.color})
	}
	// Reserve room for the current match without copying the entire list on UI.
	return slices.Grow(ranges, 1), nil
}
