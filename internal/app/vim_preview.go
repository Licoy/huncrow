package app

import (
	"errors"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/vim"
	"github.com/Licoy/huncrow/locales"
)

// Preview through a text background and vertical scrolling. Changing the
// selection would also change selection history, unfold the target and scroll
// horizontally, none of which MyGo v0.10.0 can restore on Escape.
type vimSearchPreview struct {
	origin       vimSelectionStamp
	scroll       float64
	hit          *vim.Match
	line, column int
	failure      vim.Message
}

func (v *vimView) beginSearchPreview() {
	if v.preview == nil && v.session.IncrementalSearch() {
		v.preview = &vimSearchPreview{origin: v.selectionStamp(), scroll: v.state.ScrollY()}
	}
}

func (v *vimView) updateSearchPreview() {
	v.beginSearchPreview()
	p := v.preview
	if p == nil {
		return
	}
	frame := v.Read()
	compute := v.session.PreviewSearch(frame)
	if compute == nil {
		v.cancelSearchPreview()
		return
	}
	v.cancelWork()
	p.hit, p.failure = nil, vim.Message{}
	ctx, publish := v.w.startVimJob(v, frame)
	go func() {
		hit, err := compute(ctx)
		var line, column int
		if err == nil {
			line = frame.Text.LineOf(hit.Start)
			column = utf8.RuneCountInString(frame.Text.Slice(frame.Text.LineStart(line), hit.Start))
		}
		publish(func() {
			if err != nil {
				p.failure = previewFailure(err)
				v.state.SetScrollY(p.scroll)
				return
			}
			p.hit, p.line, p.column = &hit, line, column
			p.scrollToHit(v.state)
		})
	}()
}

func previewFailure(err error) vim.Message {
	var command *vim.CommandError
	if errors.As(err, &command) {
		return command.Message
	}
	return vim.Message{Code: vim.ActionFailed, Args: []string{err.Error()}, Severity: vim.SeverityError}
}

func (p *vimSearchPreview) scrollToHit(st *editor.State) {
	top, bottom := st.LineTop(p.line), st.LineTop(p.line+1)
	height := st.ViewportHeight()
	if top >= p.scroll && bottom <= p.scroll+height {
		st.SetScrollY(p.scroll)
		return
	}
	st.SetScrollY(top - max(0, height-(bottom-top))/2)
}

func (v *vimView) showPreviewHighlight() {
	v.state.TextBackgrounds = nil
	if hit := v.preview.hit; hit != nil {
		v.state.TextBackgrounds = []editor.TextBackground{{
			Start: hit.Start, End: hit.End, Color: v.w.currentPalette().Select,
		}}
	}
}

// Always show the destination, even for a folded or horizontally clipped hit.
func (v *vimView) previewHint() string {
	p := v.preview
	if p == nil {
		return ""
	}
	if p.hit != nil {
		return locales.StatusCursor(p.line+1, p.column+1)
	}
	if p.failure.Code == vim.NotFound {
		return locales.VimMsgNotFound()
	}
	return vimMessageText(p.failure)
}

func (v *vimView) cancelSearchPreview() {
	if p := v.preview; p != nil {
		v.cancelWork()
		v.preview = nil
		v.state.TextBackgrounds = nil
		if v.current() && p.origin == v.selectionStamp() {
			v.state.SetScrollY(p.scroll)
		}
	}
}
