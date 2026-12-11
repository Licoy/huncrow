package theme

import (
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/fonts"
)

// TerminalFont is the family of the terminal's text, the embedded
// monospaced face, without the fallback the views' CodeFont names.
const TerminalFont = fonts.Family

// ANSI is the 16 colors programs print in, in a terminal: black, red,
// green, yellow, blue, magenta, cyan and white, then their bright kinds.
type ANSI [16]ui.Color

// LightANSI is the terminal's palette on the light base: dark enough to
// read on it, as the light Git and syntax colors are.
var LightANSI = ANSI{
	ui.Hex("#1d1c1a"), ui.Hex("#c4372c"), ui.Hex("#2f8a3c"), ui.Hex("#9a6a00"),
	ui.Hex("#2b6fc2"), ui.Hex("#9c3fa6"), ui.Hex("#13858a"), ui.Hex("#5d5a54"),
	ui.Hex("#6f6c66"), ui.Hex("#d9443a"), ui.Hex("#3a9e4a"), ui.Hex("#b27b00"),
	ui.Hex("#3a82dd"), ui.Hex("#b450bd"), ui.Hex("#1a9ba0"), ui.Hex("#8f8b83"),
}

// DarkANSI is the terminal's palette on the dark base.
var DarkANSI = ANSI{
	ui.Hex("#3a3d42"), ui.Hex("#ef5f55"), ui.Hex("#4cbb5c"), ui.Hex("#e0a63e"),
	ui.Hex("#5a9ff0"), ui.Hex("#c678dd"), ui.Hex("#4fc1c1"), ui.Hex("#c9c6bf"),
	ui.Hex("#6f6c66"), ui.Hex("#ff7b70"), ui.Hex("#6fd47c"), ui.Hex("#f5c066"),
	ui.Hex("#7cb7ff"), ui.Hex("#d99aea"), ui.Hex("#6fd6d6"), ui.Hex("#f2f0eb"),
}

// Sizes of the terminal, output log, and recent project lists.
const (
	TerminalPadX        float32 = 10
	TerminalPadY        float32 = 4
	TerminalMinContrast float32 = 4.5
	TermCapsuleMax      float32 = 160
	TermRenameWidth     float32 = 120
	OutputTimeWidth     float32 = 64
	OutputRowHeight     float32 = 20
	OutputLineHeight            = OutputRowHeight / FontSmall
	OutputChannelWidth  float32 = 104
	RecentRowHeight     float32 = 28
	RecentListMax       int     = 8
	ProjectPickerWidth  float32 = 360
	ProjectListMax      float32 = 280
	ExitedCapsuleAlpha  float32 = 0.65
)

// Terminal returns the terminal's colors in p: its text on the base of the
// panels, the caret in the accent, the selection in the select tint laid
// over the base, and the palette of the appearance.
func Terminal(p *Palette) *terminal.Theme {
	ansi := p.ANSI
	if ansi == (ANSI{}) {
		ansi = LightANSI
		if p.Dark {
			ansi = DarkANSI
		}
	}
	return &terminal.Theme{
		Foreground: p.Text,
		Background: p.Base,
		Cursor:     p.Accent,
		CursorText: p.OnAccent,
		Selection:  p.Select.Over(p.Base),
		Palette:    [16]ui.Color(ansi),
	}
}
