// Package theme holds Huncrow's design tokens: the colors of the light and
// dark palettes, the sizes of the workbench's regions and components, radii,
// font sizes and shadows. Views take every color and metric from here.
package theme

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/colortheme"
	"github.com/Licoy/huncrow/internal/fonts"
)

// Mode is the appearance the user chose.
type Mode int

// Modes.
const (
	// ModeSystem follows the system's light or dark appearance.
	ModeSystem Mode = iota
	ModeLight
	ModeDark
)

// RailSize selects the size preset of the left activity rail.
type RailSize int

// Rail sizes. The zero value is RailSmall (the default).
const (
	RailSmall RailSize = iota
	RailMedium
	RailLarge
)

// RailMetrics holds the DIP dimensions of the left activity rail for one preset.
type RailMetrics struct {
	Width      float32
	Button     float32
	Icon       float32
	Gap        float32
	PadY       float32
	Radius     float32
	BadgeTop   float32
	BadgeRight float32
}

// RailMetricsFor returns the token-backed DIP metrics for a left activity rail preset.
func RailMetricsFor(size RailSize) RailMetrics {
	switch size {
	case RailMedium:
		return RailMetrics{
			Width:      RailWidth,
			Button:     RailButton,
			Icon:       RailIconSize,
			Gap:        RailGap,
			PadY:       RailPadY,
			Radius:     RadiusM,
			BadgeTop:   Space1,
			BadgeRight: Space1,
		}
	case RailLarge:
		return RailMetrics{
			Width:      RailWidthLarge,
			Button:     RailButtonLarge,
			Icon:       RailIconLarge,
			Gap:        RailGapLarge,
			PadY:       RailPadYLarge,
			Radius:     RadiusM,
			BadgeTop:   Space1,
			BadgeRight: Space1,
		}
	default:
		return RailMetrics{
			Width:      RailWidthSmall,
			Button:     RailButtonSmall,
			Icon:       RailIconSmall,
			Gap:        RailGapSmall,
			PadY:       RailPadYSmall,
			Radius:     RadiusS,
			BadgeTop:   0,
			BadgeRight: 0,
		}
	}
}

// Palette is one appearance's colors.
type Palette struct {
	Dark bool

	// Base fills the editor and the docks; Chrome the title bar, rail, tab
	// bar and status bar; Elev popovers, inputs and cards.
	Base, Chrome, Elev ui.Color
	// Line is the hairline between regions; Guide the indent guides of trees.
	Line, Guide ui.Color
	// Text is primary text, Text2 secondary, Text3 tertiary (hints,
	// placeholders, idle icons).
	Text, Text2, Text3 ui.Color
	// Hover is the translucent gray behind what the pointer is over.
	Hover ui.Color
	// Select is the translucent accent behind selected rows and text.
	Select ui.Color
	// CurLine tints the editor's current line.
	CurLine ui.Color
	// Accent is the brand amber: carets, focus, primary buttons, badges.
	Accent ui.Color
	// AccentText is the accent dark or light enough for text and icons, as
	// a selected rail icon.
	AccentText ui.Color
	// OnAccent is text on the accent.
	OnAccent ui.Color
	// Added, Modified and Deleted are Git's colors; Deleted is also danger.
	Added, Modified, Deleted ui.Color
	// ErrSoft is the faint fill behind inline errors.
	ErrSoft ui.Color
	// Warning colors warnings; WarnSoft is the faint fill behind inline warnings.
	Warning, WarnSoft ui.Color
	// Info colors informational diagnostics; InfoSoft is their faint fill.
	Info, InfoSoft ui.Color
	// Hint colors hint diagnostics; HintSoft is their faint fill.
	Hint, HintSoft ui.Color
	// Shadow tints shadows.
	Shadow ui.Color
	// Syntax colors code.
	Syntax Syntax
	// ANSI holds the 16 terminal colors for this palette.
	ANSI ANSI
	// Graph holds the lane colors for the Git commit history graph.
	Graph [6]ui.Color
	// Backdrop is how much of what lies behind the regions they let through.
	Backdrop Backdrop
}

// Backdrop is the opacity of the window's regions while something shows
// behind them: a background image or the system's material. The zero value is
// a window with neither, whose regions are opaque.
type Backdrop struct {
	On bool
	// Frame is the opacity in percent of what surrounds the content (title
	// bar, rail, tab bar, status bar); Canvas that of the editor and the docks.
	Frame, Canvas uint8
}

// FrameFill fills the regions around the content.
func (p *Palette) FrameFill() ui.Color {
	if !p.Backdrop.On {
		return p.Chrome
	}
	return p.Chrome.Alpha(float32(p.Backdrop.Frame) / 100)
}

// CanvasFill fills the editor and the docks. Each spot of the window takes
// one CanvasFill or FrameFill only: a second would hide the backdrop twice.
// What fills a part of a region again takes an inset fill.
func (p *Palette) CanvasFill() ui.Color {
	if !p.Backdrop.On {
		return p.Base
	}
	return p.Base.Alpha(float32(p.Backdrop.Canvas) / 100)
}

// InsetFill is Base within a region filled with CanvasFill: clear over a
// backdrop, where the region tints it already.
func (p *Palette) InsetFill() ui.Color {
	if !p.Backdrop.On {
		return p.Base
	}
	// Clear, yet not the zero color, which MyGo's themes take as unset.
	c := p.Base
	c.R, c.A = max(c.R, 1), 0
	return c
}

// DiffFill fills the code of a diff within a region filled with CanvasFill.
// The lines changed are tints of it, which show no stronger than it does: over
// a backdrop it covers the region again rather than leave them out.
func (p *Palette) DiffFill() ui.Color {
	if !p.Backdrop.On {
		return p.Base
	}
	return p.Base.Alpha(max(float32(p.Backdrop.Canvas)/100, backdropDiffAlpha))
}

// InsetHover is InsetFill under the pointer.
func (p *Palette) InsetHover() ui.Color {
	if !p.Backdrop.On {
		return p.Hover.Over(p.Base)
	}
	return p.Hover
}

// InsetChrome is Chrome within a region filled with CanvasFill, as toolbars,
// banners and code blocks: a tint that lets the backdrop through.
func (p *Palette) InsetChrome() ui.Color {
	if !p.Backdrop.On {
		return p.Chrome
	}
	return p.Chrome.Alpha(backdropInsetAlpha)
}

// GraphColor returns the commit graph color for lane index i, wrapping around
// the palette and falling back to Light/Dark defaults when unset.
func (p *Palette) GraphColor(i int) ui.Color {
	colors := p.Graph
	if colors[0].A == 0 {
		if p.Dark {
			colors = Dark.Graph
		} else {
			colors = Light.Graph
		}
	}
	if i < 0 {
		i = -i
	}
	return colors[i%len(colors)]
}

// Syntax is the colors of code, by the kind of token.
type Syntax struct {
	Keyword, Function, Type, String, Number, Comment, Punct, Field ui.Color
}

// backdropInsetAlpha keeps toolbars and blocks apart from the region they are
// in without hiding the backdrop.
const backdropInsetAlpha = 0.5

// backdropDiffAlpha is the least opacity of a diff's code, for the tints of its
// changes to show.
const backdropDiffAlpha = 0.6

// Brand is the brand color, the accent of both palettes.
var Brand = ui.Hex("#F2A93B")

// Light is the light palette.
var Light = Palette{
	Base:       ui.Hex("#fcfbf8"),
	Chrome:     ui.Hex("#f4f2ed"),
	Elev:       ui.Hex("#ffffff"),
	Line:       ui.Hex("#e6e3dc"),
	Guide:      ui.Hex("#ebe8e1"),
	Text:       ui.Hex("#1d1c1a"),
	Text2:      ui.Hex("#5d5a54"),
	Text3:      ui.Hex("#8f8b83"),
	Hover:      ui.RGBA(60, 50, 30, 0.055),
	Select:     ui.RGBA(242, 169, 59, 0.20),
	CurLine:    ui.RGBA(60, 50, 30, 0.03),
	Accent:     Brand,
	AccentText: ui.Hex("#9a5c07"),
	OnAccent:   ui.Hex("#1d1305"),
	Added:      ui.Hex("#2f9e44"),
	Modified:   ui.Hex("#2f7fd6"),
	Deleted:    ui.Hex("#d9443a"),
	ErrSoft:    ui.RGBA(217, 68, 58, 0.08),
	Warning:    ui.Hex("#b26a00"),
	WarnSoft:   ui.RGBA(178, 106, 0, 0.10),
	Info:       ui.Hex("#2f7fd6"),
	InfoSoft:   ui.RGBA(47, 127, 214, 0.09),
	Hint:       ui.Hex("#8f8b83"),
	HintSoft:   ui.RGBA(143, 139, 131, 0.08),
	Shadow:     ui.RGB(0, 0, 0),
	Syntax: Syntax{
		Keyword:  ui.Hex("#b5650b"),
		Function: ui.Hex("#1f6fd1"),
		Type:     ui.Hex("#0e8a7e"),
		String:   ui.Hex("#3c7f2a"),
		Number:   ui.Hex("#c2412d"),
		Comment:  ui.Hex("#8a8d93"),
		Punct:    ui.Hex("#5a5c61"),
		Field:    ui.Hex("#1c1d1f"),
	},
	ANSI: LightANSI,
	Graph: [6]ui.Color{
		ui.Hex("#1d6ce0"),
		ui.Hex("#9333ea"),
		ui.Hex("#d97706"),
		ui.Hex("#db2777"),
		ui.Hex("#0d9488"),
		ui.Hex("#ea580c"),
	},
}

// Dark is the dark palette.
var Dark = Palette{
	Dark:       true,
	Base:       ui.Hex("#141517"),
	Chrome:     ui.Hex("#0f1012"),
	Elev:       ui.Hex("#1d1f22"),
	Line:       ui.Hex("#25282c"),
	Guide:      ui.Hex("#212428"),
	Text:       ui.Hex("#e5e3de"),
	Text2:      ui.Hex("#a4a19a"),
	Text3:      ui.Hex("#6f6c66"),
	Hover:      ui.RGBA(255, 255, 255, 0.05),
	Select:     ui.RGBA(242, 169, 59, 0.20),
	CurLine:    ui.RGBA(255, 255, 255, 0.03),
	Accent:     Brand,
	AccentText: ui.Hex("#f5b957"),
	OnAccent:   ui.Hex("#1d1305"),
	Added:      ui.Hex("#4cbb5c"),
	Modified:   ui.Hex("#5a9ff0"),
	Deleted:    ui.Hex("#ef5f55"),
	ErrSoft:    ui.RGBA(239, 95, 85, 0.10),
	Warning:    ui.Hex("#f0b24a"),
	WarnSoft:   ui.RGBA(240, 178, 74, 0.12),
	Info:       ui.Hex("#5a9ff0"),
	InfoSoft:   ui.RGBA(90, 159, 240, 0.12),
	Hint:       ui.Hex("#6f6c66"),
	HintSoft:   ui.RGBA(111, 108, 102, 0.10),
	Shadow:     ui.RGB(0, 0, 0),
	Syntax: Syntax{
		Keyword:  ui.Hex("#f0a848"),
		Function: ui.Hex("#7cb7ff"),
		Type:     ui.Hex("#5fd0c0"),
		String:   ui.Hex("#a5d68a"),
		Number:   ui.Hex("#f38b7a"),
		Comment:  ui.Hex("#6b6e75"),
		Punct:    ui.Hex("#a1a3a8"),
		Field:    ui.Hex("#e3e3e5"),
	},
	ANSI: DarkANSI,
	Graph: [6]ui.Color{
		ui.Hex("#5a9ff0"),
		ui.Hex("#b784f7"),
		ui.Hex("#f2a93b"),
		ui.Hex("#f46aa6"),
		ui.Hex("#38c9b8"),
		ui.Hex("#f58a54"),
	},
}

// Sizes of the workbench's regions, in DIPs.
const (
	WindowWidth     = 1280
	WindowHeight    = 800
	WindowMinWidth  = 720
	WindowMinHeight = 480
	WindowOffset    = 24

	TitleBarHeight         float32 = 40
	TabBarHeight           float32 = 40
	GitDiffActionHeight    float32 = 18
	GitGutterOffset        float32 = 62
	GitGutterPreviewHeight float32 = 112
	MergeLineHeight        float32 = 1.5
	MergeGutterWidth       float32 = 2 * TabCloseSize
	MergeBlockAlpha        float32 = 0.15
	MergeHandledAlpha      float32 = 0.06
	PathBarHeight          float32 = 28
	StatusBarHeight        float32 = 26
	VimCommandBarHeight    float32 = 26
	DockHeadHeight         float32 = 40
	PanelHeadHeight        float32 = 36
	TreeRowHeight          float32 = 24
	BannerHeight           float32 = 34

	RailWidth       float32 = 42
	RailButton      float32 = 32
	RailIconSize    float32 = 18
	RailGap         float32 = Space4
	RailPadY        float32 = Space4
	RailWidthSmall  float32 = 39
	RailButtonSmall float32 = 29
	RailIconSmall   float32 = 15
	RailGapSmall    float32 = Space3
	RailPadYSmall   float32 = Space5
	RailWidthLarge  float32 = 46
	RailButtonLarge float32 = 36
	RailIconLarge   float32 = 22
	RailGapLarge    float32 = Space6
	RailPadYLarge   float32 = Space4

	LeftPanelWidth float32 = 280
	LeftPanelMin   float32 = 200
	LeftPanelMax   float32 = 600

	StructurePanelWidth     float32 = 260
	StructurePanelMin       float32 = 180
	StructurePanelMax       float32 = 480
	StructurePanelEditorMin float32 = 240

	AIPanelWidth     float32 = 380
	AIPanelMin       float32 = 300
	AIPanelMax       float32 = 720
	AIPanelEditorMin float32 = 240

	// AI chat view metrics, in DIPs.
	AIInputMaxHeight        float32 = 180
	AIInputMinLines                 = 2
	AIInputMaxLines                 = 8
	AIUserBubbleMaxPercent  float32 = 88
	AIUserBubbleMarginStart float32 = 32
	AIUserBubbleAlphaLight  float32 = 0.12
	AIUserBubbleAlphaDark   float32 = 0.22
	AIAgentTriggerMaxWidth  float32 = 200
	AISelectorHeight        float32 = 24
	AISelectorMaxWidth      float32 = 148
	AIOptionMenuMaxHeight   float32 = 300
	AIRefChipMaxWidth       float32 = 180
	AITableMinColumn        float32 = 6 // ems
	AIDiffMaxHeight         float32 = 220
	AIToolOutputMaxHeight   float32 = 240
	AIPlanListMaxHeight     float32 = 160
	AICardMaxWidth          float32 = 320
	AIScrollBottomOffset    float32 = 12
	AIScrollBottomMargin    float32 = 24
	AISpinnerSize           float32 = 13
	AIDiffLineHeight        float32 = 1.4
	AIPermissionBgAlpha     float32 = 0.12
	AIPermissionBorderAlpha float32 = 0.22
	AIBannerBgAlpha         float32 = 0.12
	AIBannerBorderAlpha     float32 = 0.22
	AIApprovalCmdMaxHeight  float32 = 96
	AIApprovalDiffMaxHeight float32 = 180
	AIFillAlphaLight        float32 = 0.045
	AIFillAlphaDark         float32 = 0.06
	AIFocusBorderAlpha      float32 = 0.55
	AIDisabledAlpha         float32 = 0.45
	AIChipIconSize          float32 = 14
	AIChipChevronSize       float32 = 12
	AIChipLabelMaxWidth     float32 = 150
	AIChipModelFullWidth    float32 = 120
	AIChipModelCompactWidth float32 = 90
	AIChipModelShortWidth   float32 = 100
	AIChipModeFullWidth     float32 = 80
	AIChipModeCompactWidth  float32 = 56
	AIChipEffortFullWidth   float32 = 56
	AIChipTintAlpha         float32 = 0.12
	AIChipMutedAlpha        float32 = 0.10
	AIChipHoverScale        float32 = 1.7
	AIChipPressScale        float32 = 2.4
	AIChipMeterBars                 = 4
	AIChipMeterBarW         float32 = 2
	AIChipMeterBarBase      float32 = 3
	AIChipMeterBarStep      float32 = 3
	AIChipMeterDimAlpha     float32 = 0.30
	AIComposerFullWidth     float32 = 468
	AIComposerCompactWidth  float32 = 380
	AIComposerShortWidth    float32 = 324
	AISendButtonSize        float32 = 24
	AISendIconSize          float32 = 13
	AIPillMinWidth          float32 = 72
	AIPillHoverAlpha        float32 = 0.10
	AIPillPressAlpha        float32 = 0.14
	AIAttachCardSide        float32 = 38
	AIAttachCardMaxWidth    float32 = 216
	AIAttachTextMaxWidth    float32 = 136
	AIEmptyTileSize         float32 = 44
	AIEmptyTileBgAlpha      float32 = 0.15
	AIEmptyIconSize         float32 = 26
	AIRecentChatsMaxWidth   float32 = 300
	AIRecentRowHeight       float32 = 30
	AICompletionWidth       float32 = 340
	AICompletionMinWidth    float32 = 240
	AICompletionMaxHeight   float32 = 240
	AICompletionRowHeight   float32 = 28
	AIHistoryWidth          float32 = 320
	AIHistoryMaxHeight      float32 = 340
	AIHistoryRowHeight      float32 = 34
	AIBackgroundRowHeight   float32 = 42
	AIBackgroundMaxHeight   float32 = 176
	AIQueueRowHeight        float32 = 28
	AIQueueMaxHeight        float32 = 112

	BottomPanelHeight float32 = 200
	BottomPanelMin    float32 = 100
	// BottomPanelEditorMin is the room the editor keeps above the bottom
	// panel.
	BottomPanelEditorMin float32 = 120

	// Minimap and diff overview strip metrics, in DIPs.
	MinimapWidth            float32 = 84
	MinimapPadX             float32 = 4
	MinimapRowHeight        float32 = 2
	MinimapBlockHeight      float32 = 1.5
	MinimapColWidth         float32 = 1
	MinimapMaxCols                  = 80
	MinimapTokenAlpha       float32 = 0.55
	MinimapSliderMin        float32 = 20
	MinimapMarkWidth        float32 = 3
	MinimapMarkMinHeight    float32 = 2
	MinimapPreviewWidth     float32 = 460
	MinimapPreviewGap       float32 = 8
	MinimapPreviewPad       float32 = 6
	MinimapSliderAlpha      float32 = 0.14
	MinimapSliderHoverAlpha float32 = 0.24
	MinimapSliderDragAlpha  float32 = 0.34

	DiffOverviewWidth     float32 = 16
	DiffOverviewMarkMin   float32 = 2
	DiffOverviewGap       float32 = 1
	DiffOverviewMarkAlpha float32 = 0.85
	DiffPreviewTintLight  float32 = 0.12
	DiffPreviewTintDark   float32 = 0.20
)

// Sizes of components, in DIPs.
const (
	IconSize          float32 = 15
	IconSmall         float32 = 13
	IconButtonSmall   float32 = 24
	IconButtonRegular float32 = RailButton
	SwitchSmallW      float32 = 28
	SwitchSmallH      float32 = 16
	FileIconSize      float32 = 16
	TabIconSize       float32 = 15
	EmptyIconSize     float32 = 28
	WelcomeLogoSize   float32 = 64

	BadgeHeight  float32 = 13
	BadgeRing    float32 = 2
	BadgeDotSize float32 = 6

	SwitcherHeight float32 = 26
	SwitcherIcon   float32 = 14
	// SwitcherNameMin is how much of a long project or branch name still
	// shows where the title bar is short of room.
	SwitcherNameMin float32 = 80
	// The omnibar's entry is OmniWidth wide, and gives up room to the title
	// bar's other items down to OmniMinWidth.
	OmniWidth    float32 = 420
	OmniMinWidth float32 = 96
	OmniHeight   float32 = 26
	// TitleBarMenuMinWidth is the narrowest window on Windows and Linux
	// whose title bar shows the menu bar as text buttons.
	TitleBarMenuMinWidth float32 = 1136

	TabHeight      float32 = 28
	TabCloseSize   float32 = 18
	TabCloseOffset         = (TabHeight - TabCloseSize) / 2
	SeparatorH     float32 = 16
	PillHeight     float32 = 22
	StatusItemH    float32 = 20
	SplitterGrip   float32 = 7
	Hairline       float32 = 1
	KbdBottomWidth float32 = 2
	DotSize        float32 = 7

	// Tooltip metrics, matching MyGo's default tooltip proportions.
	TooltipMaxWidth     float32 = 320
	TooltipTopClearance float32 = 40

	// TabMinWidth is the narrowest a capsule tab shrinks to when the bar
	// is full; TabTitleMax the widest its title grows; TabBarPadY is the
	// vertical padding of the tab bar when multi-row wrapping is enabled.
	TabMinWidth float32 = 72
	TabTitleMax float32 = 200
	TabBarPadY  float32 = 6

	// Markdown preview reading container and split defaults.
	MarkdownMaxWidth           float32 = 820
	MarkdownAutoMaxWidth       float32 = 1200
	MarkdownAutoWidthRatio     float32 = 0.78
	MarkdownPadX               float32 = 32
	MarkdownPadY               float32 = 24
	MarkdownWidthPopoverWidth  float32 = 288
	MarkdownWidthInputWidth    float32 = 148
	MarkdownSplitDefault       float32 = 50
	MarkdownLineHeight         float32 = 1.6
	MarkdownCodeLineHeight     float32 = 1.45
	MarkdownCodeSize           float32 = 0.875
	MarkdownBlockSpacing       float32 = 0.85
	MarkdownItemSpacing        float32 = 0.3
	MarkdownListIndent         float32 = 1.6
	MarkdownQuoteBarWidth      float32 = 3
	MarkdownCodeBlockPad       float32 = 0.85
	MarkdownTablePadX          float32 = 0.65
	MarkdownTablePadY          float32 = 0.45
	MarkdownTableMaxCol        float32 = 24
	MarkdownFrontMatterKeyMax  float32 = 14 // ems
	MarkdownImageRadius        float32 = RadiusM
	MarkdownImagePlaceholderW  float32 = 140
	MarkdownImagePlaceholderH  float32 = 38
	MarkdownImagePlaceholderMH float32 = 360
	MarkdownImageErrorMaxW     float32 = 460
	MarkdownTableImageMaxW     float32 = 360
	MarkdownDetailsIndent      float32 = 14
	MarkdownRuleHeight         float32 = 1
	MarkdownSubScriptScale     float32 = 0.75
	MarkdownSmallTextScale     float32 = 0.875
	MarkdownLightboxMargin     float32 = 36
	MarkdownLightboxMaxW       float32 = 1280
	MarkdownLightboxMaxH       float32 = 860
	MarkdownLightboxMinW       float32 = 360
	MarkdownLightboxMinH       float32 = 240
	MarkdownLightboxScrimAlpha float32 = 0.72
	MermaidFontSize            float32 = 14
	MermaidMinScale            float32 = 0.5
	MermaidWidthBucket         float32 = 64
	MermaidStrokeWidth         float64 = 1

	// SVGPreviewMaxZoom is the most the SVG preview enlarges a picture past
	// its own size to fill the pane.
	SVGPreviewMaxZoom float32 = 8

	// CSV table preview: the height of its rows, the narrowest and the
	// widest a column starts as it fits its widest cell, and the room the
	// padding of a cell takes beside its text.
	CSVRowHeight      float32 = 24
	CSVColumnMinWidth float32 = 40
	CSVColumnMaxWidth float32 = 320
	CSVCellPadX       float32 = 24

	// Overflow and status bar popup menus.
	TabOverflowMenuWidth float32 = 300
	TabOverflowMaxHeight float32 = 380
	StatusMenuMaxHeight  float32 = 320

	// A tree row: the inset before its first level, each level's indent,
	// the chevron's box and where the guide of a level runs in it.
	TreeInset   float32 = 6
	TreeIndent  float32 = 16
	TreeChevron float32 = 14
	TreeGuideX  float32 = 7
	// TreeInputHeight is the inline input of a tree row.
	TreeInputHeight float32 = 20
	// TreeStickyMaxLines caps how many ancestor directory rows pin at the top
	// of the file tree; TreeStickyMaxHeightRatio further caps the sticky stack
	// to a fraction of the viewport height so rows below stay visible.
	TreeStickyMaxLines               = 7
	TreeStickyMaxHeightRatio float32 = 0.40

	PathIconSize float32 = 12

	ButtonHeight      float32 = 28
	ButtonSmallHeight float32 = 22
	// ScrimAlpha dims the window behind a dialog, in the shadow color.
	ScrimAlpha float32 = 0.28
	// TreeDotAlpha fades the dot of a folder of the tree with changes.
	TreeDotAlpha float32 = 0.6
	// TreeIgnoredIconAlpha dims file and folder icons for Git-ignored entries in the file tree.
	TreeIgnoredIconAlpha float32 = 0.55
	// EditorUnnecessaryAlpha dims unused or unnecessary code (LSP
	// DiagnosticTag.Unnecessary) while preserving syntax hues in light and dark
	// palettes.
	EditorUnnecessaryAlpha  float32 = 0.55
	DialogWidth             float32 = 420
	BackdropThumbW          float32 = 64
	BackdropThumbH          float32 = 36
	BackdropSliderWidth     float32 = 160
	BackdropValueWidth      float32 = 36
	GitWideDialogWidth      float32 = 760
	GitPushListHeight       float32 = 200
	GitMultiPushListMax     float32 = 380
	GitMultiPushRemoteWidth float32 = 120
	GitMultiPushTargetMin   float32 = 110
	GitMultiPushNameMax     float32 = 140
	LSPFormAreaHeight       float32 = 72
	LSPStderrMaxHeight      float32 = 144
	// DialogListMax is the height the list of files in a dialog scrolls
	// past.
	DialogListMax              float32 = 160
	WelcomeWidth               float32 = 340
	MediaControlsMaxWidth      float32 = 640
	SetupDialogWidth           float32 = 600
	SetupDialogMaxWidthPercent float32 = 90
	// DialogMaxHeightPercent caps a form dialog's height; its body scrolls.
	DialogMaxHeightPercent float32 = 85
	SetupDialogBodyMax     float32 = 252
	// OnboardingBodyHeight fits the tallest built-in step and scrolls excess content.
	OnboardingBodyHeight float32 = 160
	SetupProgressDot     float32 = 6

	// The omnibar's panel, which opens over its entry: its width, the
	// height of its input and its rows, and the height its list scrolls
	// past.
	OmniPanelWidth  float32 = 560
	OmniInputHeight float32 = 38
	OmniRowHeight   float32 = 30
	OmniListMax     float32 = 360
	// OmniPrefixWidth is the column of the prefixes the help lists.
	OmniPrefixWidth float32 = 28

	// The search view: the rows of the query box, its toggles (Aa, ab,
	// .*), the include and exclude chips, a file's row and a match's, the
	// column of line numbers, and the count of a file's matches.
	SearchBoxRow     float32 = 30
	SearchToggleH    float32 = 20
	SearchToggleW    float32 = 22
	ChipHeight       float32 = 22
	SearchFileRow    float32 = 26
	SearchHitRow     float32 = 22
	SearchLineNo     float32 = 36
	CountHeight      float32 = 16
	SearchInputIcon  float32 = 14
	SearchFilterRowH float32 = 26

	// The settings page: the width of its categories, the widest its
	// content grows, and the width of an item's control.
	SettingsNavWidth   float32 = 184
	SettingsContentMax float32 = 720
	SettingControl     float32 = 240
	SettingLabelMin    float32 = 180
	SettingControlMin  float32 = 160
	SettingsSearchH    float32 = 30
	// The settings search in the path bar, which is PathBarHeight tall.
	SettingsBarSearchH       float32 = 22
	SettingsBarSearchW       float32 = 240
	SettingsNavItemH         float32 = 28
	WorkbenchZoomInputWidth  float32 = 148
	DefaultAppRowHeight      float32 = 26
	KeyActionWidth           float32 = 260
	KeyRecorderDialogWidth   float32 = 480
	KeyRecorderHeight        float32 = 72
	AIAgentStatusMaxPercent  float32 = 45
	AICommitControlWidth     float32 = 300
	GitCommitPromptHeight    float32 = 108
	FormatDefaultKeyWidth    float32 = 148
	FormatDefaultSelectWidth float32 = 208

	// The color theme gallery in Settings > Appearance.
	ThemeCardWidth        float32 = 216
	ThemePreviewHeight    float32 = 64
	ThemePreviewBarH      float32 = 12
	ThemePreviewRailW     float32 = 16
	ThemePreviewLineH     float32 = 4
	ThemePreviewLineShort float32 = 18
	ThemePreviewLineMed   float32 = 32
	ThemePreviewLineLong  float32 = 44
	ThemeSwatchSize       float32 = 8
	ThemeBadgeHeight      float32 = 16
	ThemeImportInputMin   float32 = 260

	// The Git view: the branch card and its sync button, the rows of its
	// groups and files, a file's check box and status letter, the commit
	// box, its buttons, and the last commit's row.
	GitCardPad     float32 = 5
	GitGroupHeight float32 = 26
	GitRowHeight   float32 = 24
	CheckSize      float32 = 14
	CheckBorder    float32 = 1.5
	CheckIcon      float32 = 11
	GitLetterWidth float32 = 12
	CommitBoxMin   float32 = 74
	CommitBoxMax   float32 = 180
	CommitButtonH  float32 = 30

	GitCommitOptionsWidth float32 = 332
	GitCommitHistoryWidth float32 = 440
	GitCommitInfoWidth    float32 = 380
	// GitCommitInfoBodyMax is the height a long commit message scrolls past.
	GitCommitInfoBodyMax float32 = 260
	// GitSectionMin is the smallest height each expanded Git change section
	// keeps when Tracked and Untracked share the panel.
	GitSectionMin  float32 = 76
	GitConflictMax float32 = 132
	// Git commit history graph metrics.
	GitLogMaxGraphWidth   float32 = 126
	GitLogRepoBarWidth    float32 = 3
	GitLogRepoWidth       float32 = 92
	GitLogSubjectMinWidth float32 = 112
	// Wide enough for a short name, a relative date, and a 7-character
	// hash. The title column keeps the rest of the row.
	GitLogAuthorWidth float32 = 80
	GitLogDateWidth   float32 = 84
	GitLogHashWidth   float32 = 64
	GitLogPathWidth   float32 = 120
	// GitLogColumnMinWidth is the narrowest a dragged log column stays.
	// GitLogColumnMaxWidth is the widest, past which further dragging waits.
	GitLogColumnMinWidth   float32 = 48
	GitLogColumnMaxWidth   float32 = 960
	GitLogBranchRatio      float32 = 20
	GitLogDetailRatio      float32 = 65
	GitLogMessageRatio     float32 = 40
	GitSelectionListRatio  float32 = 35
	GitLogPanelHeight      float32 = 370
	GitLogPathPickerHeight float32 = 180
	GitRevisionListHeight          = 9 * GitRowHeight
	BlameMinWidth          float32 = 104
	BlameMaxWidth          float32 = 216
	BlameLoadingLines              = 2000
	BlameWorkingAlpha      float32 = 0.13
	BlameInlayGap                  = "  "
	GitLogMetadataHeight   float32 = 120
	GitRebaseListHeight    float32 = 300
	GitRebaseActionWidth   float32 = 180
	GitRebaseSubjectIndent float32 = 14
	GitGraphRowHeight      float32 = 26
	GitGraphLaneWidth      float32 = 12
	GitGraphPadLeft        float32 = 10
	GitGraphStroke         float32 = 1.6
	GitGraphDotRadius      float32 = 3.5
	GitGraphRingRadius     float32 = 4.5
	GitGraphInnerRadius    float32 = 1.8
	GitGraphHaloExtra      float32 = 1.6
	GitGraphCornerRatio    float32 = 0.65
	GitGraphMin            float32 = 96
	GitRefMaxWidth         float32 = 84
	GitRefHeight           float32 = 16
	GitLogRefMinWidth      float32 = 32
	// TreeDotSize is the dot after a folder of the tree with changes.
	TreeDotSize float32 = 6

	// Custom-drawn popup and context menus, and the system font picker.
	MenuMinWidth     float32 = 200
	MenuMaxWidth     float32 = 340
	MenuRowHeight    float32 = 28
	MenuHeaderHeight float32 = 24
	MenuIconCol      float32 = 16
	MenuSearchHeight float32 = 30
	MenuMaxHeight    float32 = 360
	// ContextMenuMaxHeight lets right-click menus show their first level
	// without scrolling; the window still limits them.
	ContextMenuMaxHeight float32 = 560
	ContextMenuFadeIn            = 90 * time.Millisecond
	FontPickerWidth      float32 = 280
	FontPickerMax        float32 = 320

	// Scrollbar metrics and trailing content gutter, in DIPs.
	// ScrollbarGutter reserves room along the trailing edge of vertically
	// scrollable containers so right-aligned shortcuts, badges, icons, and
	// action buttons never collide with the overlay scrollbar thumb.
	ScrollbarTrackWidth float32 = 10
	ScrollbarThumbWidth float32 = 5
	ScrollbarMinLength  float32 = 24
	ScrollbarGutter     float32 = 14

	// The branch picker, which opens under the branch switcher: its width
	// and the height its list scrolls past.
	BranchPickerWidth float32 = 380
	BranchListMax     float32 = 320

	// Completion, hover, definition picker, and problems panel metrics.
	CompletionListWidth       float32 = 360
	CompletionDocWidth        float32 = 300
	CompletionRowHeight       float32 = 24
	CompletionListMax         float32 = 224
	CompletionDocMax          float32 = 260
	CompletionIconSize        float32 = 14
	HoverMaxWidth             float32 = 460
	HoverMaxHeight            float32 = 300
	HoverDiagBarWidth         float32 = 3
	DefPickerWidth            float32 = 440
	DefPickerListMax          float32 = 240
	DefPickerRowHeight        float32 = 28
	PeekWidth                 float32 = 680
	PeekHeight                float32 = 300
	DefFeedbackMaxWidth       float32 = 360
	StatusLSPProgressMaxWidth float32 = 280
	ProblemFileRow            float32 = 26
	ProblemItemRow            float32 = 24
	ProblemLocWidth           float32 = 52
)

// Spacing, on a 4 DIP grid with the half and odd steps the workbench uses.
const (
	Space1  float32 = 1
	Space2  float32 = 2
	Space3  float32 = 3
	Space4  float32 = 4
	Space5  float32 = 5
	Space6  float32 = 6
	Space7  float32 = 7
	Space8  float32 = 8
	Space10 float32 = 10
	Space12 float32 = 12
	Space14 float32 = 14
	Space16 float32 = 16
	Space20 float32 = 20
	Space24 float32 = 24
)

// Radii.
const (
	RadiusXS float32 = 3 // highlights of matches in text
	// RadiusCheck rounds check boxes.
	RadiusCheck float32 = 4
	RadiusS     float32 = 5 // tree rows, small buttons
	RadiusM     float32 = 7 // capsule tabs, buttons, inputs
	RadiusL     float32 = 9 // cards, popovers
	RadiusXL    float32 = 12
	// RadiusFull rounds a box into a pill.
	RadiusFull float32 = 999
)

// Font sizes.
const (
	FontTitle        float32 = 15 // empty states and welcome headings
	FontBody         float32 = 13 // dock titles, MyGo's controls
	FontUI           float32 = 12.5
	FontSmall        float32 = 12
	FontCaption      float32 = 11.5
	FontKbd          float32 = 11
	FontKeyRecorder  float32 = 16
	FontCount        float32 = 10.5
	FontBadge        float32 = 8.5
	FontCode         float32 = 13
	FontMarkdownBody float32 = 14.5
	FontHero         float32 = 22
	// FontHit is a search match's preview, FontLineNo its line number.
	FontHit    float32 = 12
	FontLineNo float32 = 11
	FontToggle float32 = 11
	// FontLetter is the status letter of a changed file, in the code
	// font.
	FontLetter float32 = 11
)

// Font weights.
const (
	WeightMedium   = 500
	WeightSemibold = 600
	WeightBold     = 700
)

// CodeFont is the family of code, terminals and key caps: the embedded
// JetBrains Mono, then the system's monospaced font.
const CodeFont = fonts.Family + ", monospace"

// Shadow is a box shadow.
type Shadow struct {
	X, Y, Blur, Spread float32
	Alpha              float32
}

// The three shadows of the design system, and the pill's lift.
var (
	ShadowTab        = Shadow{Y: 1, Blur: 2, Alpha: 0.05}
	ShadowPill       = Shadow{Y: 1, Blur: 2, Alpha: 0.08}
	ShadowTreeSticky = Shadow{Y: 2, Blur: 6, Alpha: 0.08}
	ShadowTooltip    = Shadow{Y: 2, Blur: 8, Alpha: 0.20}
	ShadowPopover    = Shadow{Y: 10, Blur: 26, Alpha: 0.15}
	ShadowDialog     = Shadow{Y: 12, Blur: 32, Alpha: 0.20}
)

// On casts s on e in p's shadow color.
func (s Shadow) On(e ui.Element, p *Palette) ui.Element {
	return e.Shadow(s.X, s.Y, s.Blur, s.Spread, p.Shadow.Alpha(s.Alpha))
}

// activePalette holds the palette applied most recently by ApplyPalette so
// widgets calling Of(c) inherit the active custom or built-in color theme.
var activePalette atomic.Pointer[Palette]

func fromColor(c colortheme.Color) ui.Color {
	return ui.Color{R: c.R, G: c.G, B: c.B, A: c.A}
}

// FromScheme converts a toolkit-independent colortheme.Scheme into a Palette.
func FromScheme(s colortheme.Scheme) Palette {
	var ansi ANSI
	for i, c := range s.ANSI {
		ansi[i] = fromColor(c)
	}
	graph := Light.Graph
	if s.Dark {
		graph = Dark.Graph
	}
	return Palette{
		Dark:       s.Dark,
		Base:       fromColor(s.Base),
		Chrome:     fromColor(s.Chrome),
		Elev:       fromColor(s.Elev),
		Line:       fromColor(s.Line),
		Guide:      fromColor(s.Guide),
		Text:       fromColor(s.Text),
		Text2:      fromColor(s.Text2),
		Text3:      fromColor(s.Text3),
		Hover:      fromColor(s.Hover),
		Select:     fromColor(s.Select),
		CurLine:    fromColor(s.CurLine),
		Accent:     fromColor(s.Accent),
		AccentText: fromColor(s.AccentText),
		OnAccent:   fromColor(s.OnAccent),
		Added:      fromColor(s.Added),
		Modified:   fromColor(s.Modified),
		Deleted:    fromColor(s.Deleted),
		ErrSoft:    fromColor(s.ErrSoft),
		Warning:    fromColor(s.Warning),
		WarnSoft:   fromColor(s.WarnSoft),
		Info:       fromColor(s.Info),
		InfoSoft:   fromColor(s.InfoSoft),
		Hint:       fromColor(s.Hint),
		HintSoft:   fromColor(s.HintSoft),
		Shadow:     fromColor(s.Shadow),
		Syntax: Syntax{
			Keyword:  fromColor(s.Syntax.Keyword),
			Function: fromColor(s.Syntax.Function),
			Type:     fromColor(s.Syntax.Type),
			String:   fromColor(s.Syntax.String),
			Number:   fromColor(s.Syntax.Number),
			Comment:  fromColor(s.Syntax.Comment),
			Punct:    fromColor(s.Syntax.Punct),
			Field:    fromColor(s.Syntax.Field),
		},
		ANSI:  ansi,
		Graph: graph,
	}
}

// For returns the palette of the dark or the light appearance.
func For(dark bool) *Palette {
	if dark {
		return &Dark
	}
	return &Light
}

// Of returns the palette of the theme c builds with, preferring the active
// custom palette when its dark polarity matches c's theme.
func Of(c *ui.Context) *Palette {
	dark := c.Theme().Dark
	if p := activePalette.Load(); p != nil && p.Dark == dark {
		return p
	}
	return For(dark)
}

// UIFontFamily formats a user-configured interface font family with a
// system-ui fallback so missing glyphs (for example CJK) still render cleanly.
// An empty or whitespace-only input returns "" to keep MyGo's default UI font.
func UIFontFamily(family string) string {
	f := strings.TrimSpace(family)
	if f == "" {
		return ""
	}
	return f + ", system-ui"
}

// ApplyPalette themes the window with p, stores it as the active palette for
// Of(c), and returns the applied palette copy.
func ApplyPalette(c *ui.Context, p *Palette) *Palette {
	return ApplyPaletteWithFont(c, p, "")
}

// ApplyPaletteWithFont themes the window with p and optional interface font
// family, stores p as the active palette for Of(c), and returns the applied
// palette copy.
func ApplyPaletteWithFont(c *ui.Context, p *Palette, fontFamily string) *Palette {
	if p == nil {
		p = For(c.Theme().Dark)
	}
	cp := *p
	activePalette.Store(&cp)
	t := MyGo(&cp, c.Preferences())
	t.Font = UIFontFamily(fontFamily)
	c.SetTheme(t)
	return &cp
}

// Apply themes the window for mode and returns the palette it chose. Call
// it first in the view: in ModeSystem it reads the system's appearance from
// the default theme MyGo gives the frame.
func Apply(c *ui.Context, mode Mode) *Palette {
	dark := c.Theme().Dark
	switch mode {
	case ModeLight:
		dark = false
	case ModeDark:
		dark = true
	}
	return ApplyPalette(c, For(dark))
}

// MyGo returns a MyGo theme in p's colors, so that MyGo's own controls
// (menus, tooltips, inputs, scroll bars, focus rings) match the workbench.
// It follows the desktop's contrast preference, keeps the design system's
// FontBody size (interface scaling is handled via Context.SetZoom), and keeps
// the brand accent over the desktop's.
func MyGo(p *Palette, prefs ui.Preferences) *ui.Theme {
	base := ui.LightTheme()
	if p.Dark {
		base = ui.DarkTheme()
	}
	prefs.Accent = ui.Color{}
	t := base.WithPreferences(prefs).WithAccent(p.Accent)
	t.Background = p.Base
	t.Surface = p.Elev
	t.SurfaceHover = p.Hover.Over(p.Elev)
	t.SurfacePressed = p.Hover.Over(t.SurfaceHover)
	t.Border = p.Line
	t.Text = p.Text
	t.TextMuted = p.Text2
	t.AccentText = p.OnAccent
	t.Danger = p.Deleted
	t.Success = p.Added
	t.Warning = p.Warning
	t.Selection = p.Select
	t.Focus = p.Accent.Alpha(0.55)
	t.Inverse, t.InverseText = p.Text, p.Base
	t.Scrollbar = p.Text3.Alpha(0.45)
	t.ScrollbarWidth = ScrollbarThumbWidth
	t.ScrollbarStyle = ui.ScrollbarStyle{
		TrackWidth: ScrollbarTrackWidth,
		ThumbWidth: ScrollbarThumbWidth,
		MinLength:  ScrollbarMinLength,
		Thumb:      p.Text3.Alpha(0.45),
		Hover:      p.Text3.Alpha(0.70),
		Active:     p.Text3.Alpha(0.90),
	}
	t.Radius = RadiusM
	t.FontSize = FontBody
	return t
}

// WindowBackground is the window's fill until the first frame paints, in
// the syntax of mygo.WindowOptions.BackgroundColor: the base of the
// appearance the window opens in.
func WindowBackground() string {
	return "light-dark(" + hex(Light.Base) + ", " + hex(Dark.Base) + ")"
}

func hex(c ui.Color) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

// BlameAgeAlpha grades annotation backgrounds from newest to oldest.
var BlameAgeAlpha = [...]float32{0.14, 0.09, 0.05}

// TreeIgnored returns the muted text color for Git-ignored files and folders
// in the file tree.
func (p *Palette) TreeIgnored() ui.Color { return p.Text3 }

// MinimapSlider returns the resting viewport slider color for minimap and diff overview.
func (p *Palette) MinimapSlider() ui.Color { return p.Text3.Alpha(MinimapSliderAlpha) }

// MinimapSliderHover returns the hovered viewport slider color.
func (p *Palette) MinimapSliderHover() ui.Color { return p.Text3.Alpha(MinimapSliderHoverAlpha) }

// MinimapSliderDrag returns the active/dragged viewport slider color.
func (p *Palette) MinimapSliderDrag() ui.Color { return p.Text3.Alpha(MinimapSliderDragAlpha) }

// DiffAddedTint returns the faint background fill for added lines in diff previews.
func (p *Palette) DiffAddedTint() ui.Color {
	if p.Dark {
		return p.Added.Alpha(DiffPreviewTintDark)
	}
	return p.Added.Alpha(DiffPreviewTintLight)
}

// DiffDeletedTint returns the faint background fill for deleted lines in diff previews.
func (p *Palette) DiffDeletedTint() ui.Color {
	if p.Dark {
		return p.Deleted.Alpha(DiffPreviewTintDark)
	}
	return p.Deleted.Alpha(DiffPreviewTintLight)
}

// AIFill returns the quiet surface fill used for the AI composer, tool cards,
// and pill controls at rest across light, dark, and custom themes.
func (p *Palette) AIFill() ui.Color {
	if p.Dark {
		return p.Text.Alpha(AIFillAlphaDark)
	}
	return p.Text.Alpha(AIFillAlphaLight)
}

// Focus returns the accent-tinted focus border color.
func (p *Palette) Focus() ui.Color {
	return p.Accent.Alpha(AIFocusBorderAlpha)
}

// AIMessageBg returns the accent-tinted background behind user chat bubbles.
func (p *Palette) AIMessageBg() ui.Color {
	if p.Dark {
		return p.Accent.Alpha(AIUserBubbleAlphaDark)
	}
	return p.Accent.Alpha(AIUserBubbleAlphaLight)
}

// AIPermissionBg returns the accent-tinted background for permission cards.
func (p *Palette) AIPermissionBg() ui.Color {
	return p.Accent.Alpha(AIPermissionBgAlpha)
}

// AIPermissionBorder returns the accent-tinted hairline border for permission cards.
func (p *Palette) AIPermissionBorder() ui.Color {
	return p.Accent.Alpha(AIPermissionBorderAlpha)
}
