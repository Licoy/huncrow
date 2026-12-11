package app

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// outputChannel selects which log stream the Output section shows.
type outputChannel int

const (
	outputApp outputChannel = iota
	outputGit
	outputLSP
	outputRemote
	outputChannelCount
)

// outputLogLimit caps stored entries per channel to bound memory usage.
const outputLogLimit = 1000

// outputLine is one timestamped entry in an output log channel.
type outputLine struct {
	at   time.Time
	text string
	err  bool
}

// outputState holds the Output section's channels and scroll state.
type outputState struct {
	channel outputChannel
	entries [outputChannelCount][]outputLine
	scroll  ui.ScrollState
	// tail asks the next build to scroll to the newest entry.
	tail bool
	// timeIDs are the element IDs of the timestamp paragraphs built last,
	// so a copied selection can keep each timestamp on its entry's line.
	timeIDs map[uint64]bool
}

// atEnd reports whether the view shows its last entry, so new entries keep
// it following the end without pulling away a reader who scrolled up.
func (o *outputState) atEnd() bool {
	return o.scroll.Y >= o.scroll.MaxY-theme.OutputRowHeight
}

func (o *outputState) lines(ch outputChannel) []outputLine {
	if ch < 0 || ch >= outputChannelCount {
		return nil
	}
	return o.entries[ch]
}

func (o *outputState) append(ch outputChannel, at time.Time, isErr bool, text string) {
	if ch < 0 || ch >= outputChannelCount || text == "" {
		return
	}
	lines := append(o.entries[ch], outputLine{at: at, text: text, err: isErr})
	if len(lines) > outputLogLimit {
		lines = append([]outputLine(nil), lines[len(lines)-outputLogLimit:]...)
	}
	o.entries[ch] = lines
	if ch == o.channel && o.atEnd() {
		o.tail = true
	}
}

func (o *outputState) clear(ch outputChannel) {
	if ch < 0 || ch >= outputChannelCount {
		return
	}
	o.entries[ch] = nil
	if ch == o.channel {
		o.tail = false
		o.scroll.Y = 0
	}
}

func outputChannelName(ch outputChannel) string {
	switch ch {
	case outputGit:
		return locales.OutputChannelGit()
	case outputLSP:
		return locales.OutputChannelLSP()
	case outputRemote:
		return locales.RemoteSSHOutputChannel()
	default:
		return locales.OutputChannelApp()
	}
}

// logf records a log entry in ch's output channel.
func (w *Workbench) logf(ch outputChannel, isErr bool, msg string) {
	w.output.append(ch, time.Now(), isErr, msg)
}

// clearOutput clears the active output channel.
func (w *Workbench) clearOutput() {
	w.output.clear(w.output.channel)
}

// outputControls are the channel selector and clear button in the bottom
// panel's header while the Output section is active.
func (w *Workbench) outputControls(c *ui.Context, p *theme.Palette) {
	o := &w.output
	b := ui.ButtonBase(c.Key("output-channel")).Height(theme.PillHeight).MinWidth(theme.OutputChannelWidth).
		Padding(0, theme.Space8).Gap(theme.Space6).Radius(theme.RadiusS).
		Background(p.Elev).Border(theme.Hairline, p.Line).Cursor(ui.CursorPointer).Label(locales.OutputChannel()).
		Tooltip(locales.OutputChannel())
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover.Over(p.Elev))
	}
	b.Children(func() {
		ui.Text(c, outputChannelName(o.channel)).FontSize(theme.FontSmall).TextColor(p.Text).Grow(1).SingleLine()
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3)
	})
	w.popupMenu(c, p, b, popupMenuOptions{
		ID:        "output-channel",
		At:        ui.AnchorBottomStart,
		Self:      ui.AnchorTopStart,
		MarginTop: theme.Space4,
	}, func() []menuEntry {
		chIcons := [outputChannelCount]*ui.SVG{icons.Info, icons.Git, icons.LSPReady, icons.RemoteSSH}
		entries := make([]menuEntry, 0, outputChannelCount)
		for ch := range outputChannelCount {
			target := ch
			entries = append(entries, menuEntry{
				Icon:    chIcons[target],
				Label:   outputChannelName(target),
				Checked: o.channel == target,
				Do: func() {
					o.channel = target
					o.tail = true
					if target == outputLSP {
						w.clearAllLSPWarnings()
					}
				},
			})
		}
		return entries
	})

	clearDisabled := len(o.lines(o.channel)) == 0
	clearBtn := IconButton{
		Icon: icons.Clear, Label: locales.ActionClearOutput(),
		Disabled: clearDisabled,
	}.Build(c.Key("output-clear"))
	if !clearDisabled {
		clearBtn.Cursor(ui.CursorPointer)
	}
	clearBtn.OnClick(w.clearOutput)
}

// outputView renders the entries of the active output channel. The entries
// share one text selection, so a drag across lines copies them together.
func (w *Workbench) outputView(c *ui.Context, p *theme.Palette) {
	o := &w.output
	lines := o.lines(o.channel)
	if len(lines) == 0 {
		emptyState(c, p, icons.Info, locales.OutputEmptyTitle(), locales.OutputEmpty())
		return
	}
	if o.tail {
		o.tail = false
		o.scroll.Y = math.MaxFloat32
	}
	timeIDs := make(map[uint64]bool, len(lines))
	o.timeIDs = timeIDs
	ui.Scroll(c.Key("output-scroll")).TrackScroll(&o.scroll).Grow(1).MinHeight(0).
		Label(locales.PanelOutput()).Children(func() {
		ui.Column(c).WidthPercent(100).Shrink(0).AlignItems(ui.Stretch).
			Padding(theme.Space4, theme.ScrollbarGutter, theme.Space4, theme.Space12).
			Font(theme.CodeFont).FontSize(theme.FontSmall).Selectable().
			CopyData(func(parts []ui.SelectedText) transfer.Data {
				return transfer.TextData(outputCopyText(parts, timeIDs))
			}).Children(func() {
			for _, l := range lines {
				color := p.Text
				if l.err {
					color = p.Deleted
				}
				ui.Row(c).AlignItems(ui.Start).Gap(theme.Space8).Children(func() {
					t := ui.Text(c, l.at.Format("15:04:05")).Width(theme.OutputTimeWidth).Shrink(0).
						LineHeight(theme.OutputLineHeight).TextColor(p.Text3).SingleLine()
					timeIDs[t.ID()] = true
					ui.Text(c, l.text).Grow(1).MinWidth(0).LineHeight(theme.OutputLineHeight).TextColor(color)
				})
			}
		})
	})
}

// outputCopyText joins the selected parts of the output entries as lines:
// a timestamp stays on its entry's line, separated by a space.
func outputCopyText(parts []ui.SelectedText, timeIDs map[uint64]bool) string {
	var b strings.Builder
	prevTime := false
	for i, part := range parts {
		r := []rune(part.Text)
		start, end := max(part.Start, 0), min(part.End, len(r))
		if start > end {
			start = end
		}
		if i > 0 {
			if prevTime {
				b.WriteByte(' ')
			} else {
				b.WriteByte('\n')
			}
		}
		b.WriteString(string(r[start:end]))
		prevTime = timeIDs[part.ID]
	}
	return b.String()
}
