// Package settings reads and writes the workbench settings file.
package settings

import (
	"errors"
	"io/fs"
	"maps"
	"math"
	"os"
	"slices"
	"time"

	"github.com/Licoy/huncrow/internal/vim"
)

// Theme selects the workbench color scheme.
type Theme string

const (
	// ThemeSystem follows the system color scheme.
	ThemeSystem Theme = "system"
	// ThemeLight selects the light color scheme.
	ThemeLight Theme = "light"
	// ThemeDark selects the dark color scheme.
	ThemeDark Theme = "dark"
)

// File icon themes apply to both files and folders.
const (
	FileIconMaterial   = "material"
	FileIconCatppuccin = "catppuccin"
	FileIconLucide     = "lucide"
)

// Left activity rail icon size presets.
const (
	RailIconSizeSmall  = "small"
	RailIconSizeMedium = "medium"
	RailIconSizeLarge  = "large"
)

// How the background image fits the window.
const (
	BackgroundFitCover   = "cover"
	BackgroundFitContain = "contain"
)

// Bounds and defaults of the background's blur, in pixels of an image 1920
// pixels wide, and of the opacities of what lies over it, in percent.
const (
	MaxBackgroundBlur               = 60
	MaxBackgroundOpacity            = 100
	DefaultBackgroundChromeOpacity  = 70
	DefaultBackgroundContentOpacity = 80
)

// Left panel startup visibility presets.
const (
	LeftPanelStartupRemember = "remember"
	LeftPanelStartupOpen     = "open"
	LeftPanelStartupClosed   = "closed"
)

// Window choices for opening a recent project.
const (
	RecentProjectWindowAuto    = "auto"
	RecentProjectWindowCurrent = "current"
	RecentProjectWindowNew     = "new"
)

// Workbench UI zoom bounds and input step, in percent (100 is 100%).
const (
	MinWorkbenchZoom     = 75
	MaxWorkbenchZoom     = 200
	DefaultWorkbenchZoom = 100
	WorkbenchZoomStep    = 5
)

var workbenchZoomStops = [...]int{75, 80, 90, 100, 110, 125, 150, 175, 200}

const (
	// MinGitAutoFetchPeriod is the shortest auto-fetch period in seconds.
	MinGitAutoFetchPeriod = 60
	// MaxGitAutoFetchPeriod is the largest period in seconds that fits both an int and a time.Duration.
	MaxGitAutoFetchPeriod = int(min(math.MaxInt, math.MaxInt64/int64(time.Second)))
	// MinGitRepositoryScanMaxDepth represents unlimited directory depth.
	MinGitRepositoryScanMaxDepth = -1
	// MaxGitRepositoryScanMaxDepth is the largest bounded directory depth.
	MaxGitRepositoryScanMaxDepth = 8
)

// Markdown default open modes.
const (
	MarkdownOpenModeEdit    = "edit"
	MarkdownOpenModePreview = "preview"
	MarkdownOpenModeSplit   = "split"
)

// Markdown fullscreen preview width modes.
const (
	MarkdownPreviewWidthAuto   = "auto"
	MarkdownPreviewWidthFull   = "full"
	MarkdownPreviewWidthCustom = "custom"
)

// Markdown remote image loading policies.
const (
	MarkdownRemoteImagesAll   = "all"
	MarkdownRemoteImagesHTTPS = "https"
	MarkdownRemoteImagesOff   = "off"
)

// Markdown preview custom width bounds in DIPs.
const (
	MinMarkdownPreviewWidth     = 560
	MaxMarkdownPreviewWidth     = 2400
	DefaultMarkdownPreviewWidth = 960
	StepMarkdownPreviewWidth    = 20
)

// Working directories for Run Python File.
const (
	PythonRunWorkspaceRoot = "workspaceRoot"
	PythonRunFileDir       = "fileDir"
)

// Remote SSH server installation modes.
const (
	RemoteSSHServerInstallLocalUpload    = "localUpload"
	RemoteSSHServerInstallRemoteDownload = "remoteDownload"
)

// Remote SSH timeout and keep-alive bounds.
const (
	MinRemoteSSHConnectTimeout        = 3
	MaxRemoteSSHConnectTimeout        = 300
	DefaultRemoteSSHConnectTimeout    = 15
	MinRemoteSSHKeepAliveInterval     = 0
	MaxRemoteSSHKeepAliveInterval     = 300
	DefaultRemoteSSHKeepAliveInterval = 15
	MinRemoteSSHDaemonIdleTimeout     = 0
	MaxRemoteSSHDaemonIdleTimeout     = 1440
	DefaultRemoteSSHDaemonIdleTimeout = 30
)

// Settings is a mutable snapshot for use by one goroutine unless callers synchronize shared access.
type Settings struct {
	Locale                   string
	Theme                    Theme
	FileIconTheme            string
	ColorTheme               string
	ColorCustomizations      map[string]string
	WorkbenchTabsWrap        bool
	WorkbenchEnablePreview   bool
	WorkbenchRailIconSize    string
	WorkbenchZoom            int
	WorkbenchFontFamily      string
	WorkbenchKeymap          string
	EditorFontSize           float32
	EditorFontFamily         string
	EditorTabSize            int
	EditorInsertSpaces       bool
	EditorDetectIndent       bool
	EditorWordWrap           bool
	EditorVimMode            bool
	EditorVimMappings        []vim.Mapping
	EditorLineNumbers        bool
	EditorSelectionMode      string
	EditorWordWrapColumn     int // Zero follows the viewport width.
	EditorRenderWhitespace   string
	EditorCursorShape        string
	EditorIndentGuides       bool
	EditorScrollPastEnd      bool
	EditorSemanticTokens     bool
	EditorMinimap            bool
	EditorDiffOverview       bool
	EditorMouseWheelZoom     bool
	EditorFormatOnSave       bool
	EditorBuiltinSnippets    bool
	MarkdownOpenMode         string
	MarkdownOpenOutline      bool
	MarkdownPreviewWidthMode string
	MarkdownPreviewWidth     int
	MarkdownRemoteImages     string
	FormatFormatters         map[string]Formatter
	FormatDefault            map[string]string
	FilesEncoding            string
	FilesEOL                 string
	FilesTrimTrailing        bool
	FilesFinalNewline        bool
	FilesAutoSave            string
	FilesAutoSaveDelay       int
	FilesExclude             []string
	SearchExclude            []string
	SearchUseIgnore          bool
	GitPath                  string
	GitAutoFetch             bool
	GitAutoFetchPeriod       int // Seconds.
	GitUpdateMethod          string
	GitAutoStash             bool
	GitConfirmForcePush      bool
	GitSignoff               bool
	GitCommitSign            bool
	GitBlameInline           bool
	GitStageCheckboxes       bool // Shows the stage check boxes in the Git changes list.
	GitHostingKind           map[string]string
	TerminalShell            string
	TerminalFontSize         float32
	TerminalEnv              map[string]string
	Proxy                    ProxyConfig
	LSPServers               map[string]LSPServer
	LSPEnabled               bool
	PythonRunWorkingDir      string
	AIEnabled                bool
	AIDefaultAgent           string
	AIAgents                 map[string]AIAgent
	UpdateAutoCheck          bool
	UpdateCheckInterval      string

	GitRepositoryScanMaxDepth int
	GitDetectSubmodules       bool
	GitIgnoredRepositories    []string
	GitSyncBranchOperations   bool
	GitSubmoduleUpdate        string

	GitCommitMessagePrompt         string
	GitCommitMessageIncludeHistory bool

	AIPanelSide            string
	AIIncludeEditorContext bool
	AIProviders            map[string]AIProvider
	AICommitMessage        AICommitMessage

	RemoteSSHPath              string
	RemoteSSHConfigFile        string
	RemoteSSHConnectTimeout    int // Seconds.
	RemoteSSHKeepAliveInterval int // Seconds; zero disables keep-alive.
	RemoteSSHServerInstallMode string
	RemoteSSHServerDownloadURL string
	RemoteSSHDaemonIdleTimeout int // Minutes; zero exits immediately on disconnect.
	RemoteSSHHostAuth          map[string]RemoteSSHHostAuth

	WorkbenchLeftPanelStartup    string
	WorkbenchRecentProjectWindow string

	BackgroundImage          string // A stored image's name or an absolute path; empty for none.
	BackgroundFit            string
	BackgroundBlur           int
	BackgroundTranslucent    bool // Shows the system's blurred material behind the window.
	BackgroundChromeOpacity  int
	BackgroundContentOpacity int
}

// Defaults returns a fresh snapshot with the application's default settings.
func Defaults() Settings {
	return Settings{
		Theme:                    ThemeSystem,
		FileIconTheme:            FileIconMaterial,
		ColorTheme:               "huncrow",
		ColorCustomizations:      map[string]string{},
		WorkbenchEnablePreview:   true,
		WorkbenchRailIconSize:    RailIconSizeSmall,
		WorkbenchZoom:            DefaultWorkbenchZoom,
		WorkbenchKeymap:          "vscode",
		EditorFontSize:           13,
		EditorTabSize:            4,
		EditorInsertSpaces:       true,
		EditorDetectIndent:       true,
		EditorVimMappings:        []vim.Mapping{},
		EditorLineNumbers:        true,
		EditorSelectionMode:      "line",
		EditorWordWrapColumn:     0,
		EditorRenderWhitespace:   "selection",
		EditorCursorShape:        "bar",
		EditorIndentGuides:       true,
		EditorScrollPastEnd:      true,
		EditorSemanticTokens:     true,
		EditorMinimap:            true,
		EditorDiffOverview:       true,
		EditorMouseWheelZoom:     true,
		EditorBuiltinSnippets:    true,
		MarkdownOpenMode:         MarkdownOpenModeEdit,
		MarkdownPreviewWidthMode: MarkdownPreviewWidthAuto,
		MarkdownPreviewWidth:     DefaultMarkdownPreviewWidth,
		MarkdownRemoteImages:     MarkdownRemoteImagesAll,
		FormatFormatters:         map[string]Formatter{},
		FormatDefault:            map[string]string{},
		FilesEncoding:            "utf-8",
		FilesEOL:                 "auto",
		FilesAutoSave:            "off",
		FilesAutoSaveDelay:       1000,
		FilesExclude:             []string{".git", ".svn", ".hg", ".DS_Store", "Thumbs.db"},
		SearchExclude:            []string{"**/node_modules", "**/dist", "**/build"},
		SearchUseIgnore:          true,
		GitAutoFetchPeriod:       180,
		GitUpdateMethod:          "merge",
		GitAutoStash:             true,
		GitConfirmForcePush:      true,
		GitBlameInline:           true,
		GitHostingKind:           map[string]string{},
		TerminalFontSize:         13,
		TerminalEnv:              map[string]string{},
		Proxy:                    defaultProxy(),
		LSPServers:               map[string]LSPServer{},
		LSPEnabled:               true,
		PythonRunWorkingDir:      PythonRunWorkspaceRoot,
		AIEnabled:                true,
		AIAgents:                 map[string]AIAgent{},
		UpdateAutoCheck:          true,
		UpdateCheckInterval:      defaultUpdateCheckInterval,

		GitRepositoryScanMaxDepth: 1,
		GitDetectSubmodules:       true,
		GitIgnoredRepositories:    []string{},
		GitSyncBranchOperations:   true,
		GitSubmoduleUpdate:        "prompt",

		GitCommitMessageIncludeHistory: true,

		AIPanelSide:            "right",
		AIIncludeEditorContext: true,
		AIProviders:            map[string]AIProvider{},
		AICommitMessage:        AICommitMessage{Backend: AICommitBackendACP},

		RemoteSSHConnectTimeout:    DefaultRemoteSSHConnectTimeout,
		RemoteSSHKeepAliveInterval: DefaultRemoteSSHKeepAliveInterval,
		RemoteSSHServerInstallMode: RemoteSSHServerInstallLocalUpload,
		RemoteSSHDaemonIdleTimeout: DefaultRemoteSSHDaemonIdleTimeout,
		RemoteSSHHostAuth:          map[string]RemoteSSHHostAuth{},

		WorkbenchLeftPanelStartup:    LeftPanelStartupRemember,
		WorkbenchRecentProjectWindow: RecentProjectWindowAuto,

		BackgroundFit:            BackgroundFitCover,
		BackgroundChromeOpacity:  DefaultBackgroundChromeOpacity,
		BackgroundContentOpacity: DefaultBackgroundContentOpacity,
	}
}

// Clone returns an independent copy of the snapshot and its mutable fields.
func (s Settings) Clone() Settings {
	s.ColorCustomizations = maps.Clone(s.ColorCustomizations)
	s.FormatDefault = maps.Clone(s.FormatDefault)
	s.FormatFormatters = maps.Clone(s.FormatFormatters)
	for name, formatter := range s.FormatFormatters {
		s.FormatFormatters[name] = formatter.Clone()
	}
	s.EditorVimMappings = slices.Clone(s.EditorVimMappings)
	s.FilesExclude = slices.Clone(s.FilesExclude)
	s.SearchExclude = slices.Clone(s.SearchExclude)
	s.GitIgnoredRepositories = slices.Clone(s.GitIgnoredRepositories)
	s.GitHostingKind = maps.Clone(s.GitHostingKind)
	s.TerminalEnv = maps.Clone(s.TerminalEnv)
	s.Proxy.NoProxy = slices.Clone(s.Proxy.NoProxy)
	s.LSPServers = maps.Clone(s.LSPServers)
	for name, server := range s.LSPServers {
		s.LSPServers[name] = server.Clone()
	}
	s.AIAgents = maps.Clone(s.AIAgents)
	for id, agent := range s.AIAgents {
		s.AIAgents[id] = agent.Clone()
	}
	s.AIProviders = maps.Clone(s.AIProviders)
	for id, provider := range s.AIProviders {
		s.AIProviders[id] = provider.Clone()
	}
	s.RemoteSSHHostAuth = maps.Clone(s.RemoteSSHHostAuth)
	return s
}

// UpdateInterval returns the configured update check interval, or six hours if unsupported.
func (s Settings) UpdateInterval() time.Duration {
	interval := s.UpdateCheckInterval
	if !slices.Contains(updateCheckIntervals, interval) {
		interval = defaultUpdateCheckInterval
	}
	duration, err := time.ParseDuration(interval)
	if err != nil {
		panic(err) // Only package-defined intervals reach the parser.
	}
	return duration
}

// Warning describes an ignored setting or a syntax error. Line is one-based,
// or zero if the source location is unavailable.
type Warning struct {
	Key  string
	Line int
	Msg  string
}

// Load reads settings from path, applying defaults for missing or invalid values.
func Load(path string) (Settings, []Warning, error) {
	defaults := Defaults()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return defaults, nil, nil
	}
	if err != nil {
		return defaults, nil, err
	}
	file, warning := parseDocument(data)
	if warning != nil {
		return defaults, []Warning{*warning}, nil
	}

	settings := defaults
	var warnings []Warning
	for _, prop := range file.properties {
		field, ok := fieldsByKey[prop.key]
		message := "unknown setting"
		if ok {
			if field.key != prop.key && slices.ContainsFunc(file.properties, func(p property) bool { return p.key == field.key }) {
				continue
			}
			if err := field.decode(&settings, prop.value); err == nil {
				continue
			} else {
				if field.reset != nil {
					field.reset(&settings, &defaults)
				}
				message = err.Error()
			}
		}
		warnings = append(warnings, Warning{prop.key, sourceLine(data, prop.start), message})
	}
	return settings, warnings, nil
}

// KeyInfo describes a setting's dotted key, JSON default and supported enum values.
// Callers must synchronize shared access to Enum.
type KeyInfo struct {
	Key     string
	Default string
	Enum    []string
}

// Keys returns metadata for the settings page in a stable order.
func Keys() []KeyInfo {
	defaults := Defaults()
	keys := make([]KeyInfo, 0, len(fields))
	for _, field := range fields {
		keys = append(keys, KeyInfo{field.key, string(defaultJSON(field, &defaults)), slices.Clone(field.enum)})
	}
	return keys
}

func defaultJSON(field settingField, defaults *Settings) []byte {
	data, err := field.encode(defaults)
	if err != nil {
		panic(err)
	}
	return data
}

// MinFontSize and MaxFontSize bound editor.fontSize and terminal.fontSize.
const (
	MinFontSize = 8
	MaxFontSize = 40
)

// StepFontSize is size moved by steps points, kept within MinFontSize and
// MaxFontSize.
func StepFontSize(size float32, steps int) float32 {
	return min(max(size+float32(steps), MinFontSize), MaxFontSize)
}

// ClampWorkbenchZoom keeps percent within [MinWorkbenchZoom, MaxWorkbenchZoom],
// falling back to DefaultWorkbenchZoom when percent is not positive.
func ClampWorkbenchZoom(percent int) int {
	if percent <= 0 {
		return DefaultWorkbenchZoom
	}
	return min(max(percent, MinWorkbenchZoom), MaxWorkbenchZoom)
}

// StepWorkbenchZoom moves percent across the built-in zoom stops. Positive
// delta zooms in, negative delta zooms out, and zero returns the clamped value.
func StepWorkbenchZoom(percent, delta int) int {
	cur := ClampWorkbenchZoom(percent)
	for ; delta > 0; delta-- {
		next := MaxWorkbenchZoom
		for _, stop := range workbenchZoomStops {
			if stop > cur {
				next = stop
				break
			}
		}
		cur = next
	}
	for ; delta < 0; delta++ {
		prev := MinWorkbenchZoom
		for i := len(workbenchZoomStops) - 1; i >= 0; i-- {
			if workbenchZoomStops[i] < cur {
				prev = workbenchZoomStops[i]
				break
			}
		}
		cur = prev
	}
	return cur
}
