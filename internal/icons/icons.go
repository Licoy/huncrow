// Package icons embeds the action icons: Lucide 1.84.0 (ISC / MIT, see
// resources/licenses/lucide-LICENSE), as the npm package lucide-static@1.84.0
// ships them (with github.svg retained from lucide-static@0.577.0, ISC, before
// Lucide 1.x removed brand icons). Only the icons the workbench uses are
// embedded, under semantic names.
//
// The SVGs stroke with currentColor, so ui.Icon draws them in the text color
// it inherits, or the one TextColor gives it, as high as its FontSize.
//
// Logo is the exception: the app icon (resources/icon.png) as a bitmap,
// cropped to its tile and rounded, drawn in its own colors with ui.Image.
package icons

import (
	"embed"

	"github.com/egoist/mygo/ui"
)

//go:embed svg/*.svg
var files embed.FS

//go:embed logo.png
var logoPNG []byte

// Logo is the app icon, for the welcome and About pages.
var Logo = func() ui.ImageSource {
	src, err := ui.DecodeImage(logoPNG)
	if err != nil {
		panic("icons: logo: " + err.Error())
	}
	return src
}()

func load(name string) *ui.SVG {
	data, err := files.ReadFile("svg/" + name + ".svg")
	if err != nil {
		panic("icons: " + err.Error())
	}
	return ui.MustParseSVG(data)
}

// Rail and panels.
var (
	Files    = load("files")
	Search   = load("search")
	Git      = load("git-branch")
	AI       = load("bot-message-square")
	Terminal = load("terminal")
	Settings = load("settings")
)

// Settings categories (the others reuse icons above and below).
var (
	Palette  = load("palette")
	Keyboard = load("keyboard")
)

// Title bar.
var (
	Project  = load("folder")
	Branch   = load("git-branch")
	Update   = load("cloud-download")
	GitHub   = load("github")
	Feedback = load("messages-square")
	QQGroup  = load("users")
	Menu     = load("menu")
)

// The window controls the title bar draws on Windows.
var (
	WindowMinimize = load("minus")
	WindowMaximize = load("square")
	WindowRestore  = load("copy")
	WindowClose    = load("x")
)

// Chevrons and arrows.
var (
	ChevronDown  = load("chevron-down")
	ChevronRight = load("chevron-right")
	ChevronUp    = load("chevron-up")
	ArrowLeft    = load("arrow-left")
	ArrowRight   = load("arrow-right")
)

// Actions.
var (
	NewFile     = load("file-plus")
	NewFolder   = load("folder-plus")
	NewWindow   = load("app-window")
	CollapseAll = load("chevrons-down-up")
	Refresh     = load("refresh-cw")
	Clear       = load("circle-x")
	More        = load("ellipsis")
	SplitEditor = load("columns-2")
	WordWrap    = load("text-wrap")
	Blame       = load("git-commit-horizontal")
	Close       = load("x")
	Add         = load("plus")
	Maximize    = load("maximize-2")
	Restore     = load("minimize-2")
	Edit        = load("pencil")
	Delete      = load("trash-2")
	Copy        = load("copy")
	CodeFile    = load("file-code")
	Pin         = load("pin")
	PinOff      = load("pin-off")
	Focus       = load("crosshair")
	Sun         = load("sun")
	Moon        = load("moon")
	Computer    = load("monitor")
	Translate   = load("languages")
	FontFamily  = load("type")
	Preview     = load("eye")
	Code        = load("code-xml")
	WidthAdjust = load("move-horizontal")
	Indent      = load("list-indent-increase")
	Newline     = load("corner-down-left")
	Save        = load("save")

	Bug          = load("bug")
	License      = load("file-text")
	ExternalLink = load("external-link")
)

// Status and placeholders.
var (
	Error      = load("circle-x")
	Warning    = load("triangle-alert")
	Session    = load("square-terminal")
	FolderOpen = load("folder-open")
	Info       = load("info")
	// ShieldAlert marks the restricted mode banner.
	ShieldAlert = load("shield-alert")
	Recent      = load("history")
)

// Notices of the editor, for files it does not edit.
var (
	Image    = load("image")
	Binary   = load("file-x")
	TooLarge = load("file-exclamation-point")
)

// Media preview controls and placeholders.
var (
	Play        = load("play")
	Pause       = load("pause")
	Volume      = load("volume-2")
	VolumeMuted = load("volume-x")
	Repeat      = load("repeat")
	Music       = load("music")
	Film        = load("film")
)

// Search.
var (
	Replace       = load("replace")
	ReplaceInFile = load("replace")
	ReplaceAll    = load("replace-all")
	Exclude       = load("minus")
)

// Git.
var (
	Push             = load("upload")
	Pull             = load("download")
	Sync             = load("refresh-cw")
	Check            = load("check")
	Inbox            = load("inbox")
	Minus            = load("minus")
	Discard          = load("undo-2")
	OpenFile         = load("file-text")
	Commit           = load("git-commit-horizontal")
	Signoff          = load("feather")
	Remote           = load("cloud")
	Repo             = load("folder-git-2")
	Submodule        = load("box")
	NewBranch        = load("plus")
	Diff             = load("file-diff")
	List             = load("list")
	ListTree         = load("list-tree")
	StageBoxes       = load("square-check")
	MergeApplyOurs   = load("chevrons-right")
	MergeApplyTheirs = load("chevrons-left")
	MergeMagic       = load("wand-sparkles")
	AIGenerate       = MergeMagic
	Skip             = load("skip-forward")
)

// LSP and completion kinds.
var (
	LSPReady      = load("circle-check")
	KindFunction  = load("square-function")
	KindVariable  = load("brackets")
	KindField     = load("tag")
	KindKeyword   = load("key-round")
	KindSnippet   = load("square-code")
	KindModule    = load("box")
	KindType      = load("braces")
	KindInterface = load("network")
	KindConstant  = load("hash")
	KindText      = load("text-align-start")
)

// AI chat.
var (
	NewChat   = load("square-pen")
	History   = load("history")
	Send      = load("arrow-up")
	Stop      = load("square")
	ArrowDown = load("arrow-down")
	Attach    = load("paperclip")
	Options   = load("sliders-horizontal")
	Brain     = load("brain")
	Thinking  = load("lightbulb")
	Model     = load("box")
	Shield    = load("shield")
	Move      = load("move")
	Globe     = load("globe")
	Wrench    = load("wrench")
	Circle    = load("circle")
	Eye       = Preview
	EyeOff    = load("eye-off")
)

// Remote SSH.
var (
	Server       = load("monitor")
	RemoteSSH    = load("globe")
	PortForward  = load("network")
	Reconnect    = load("refresh-cw")
	Disconnect   = load("circle-x")
	HostKey      = load("key-round")
	RemoteUpload = load("upload")
)
