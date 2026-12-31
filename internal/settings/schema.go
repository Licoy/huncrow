package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/Licoy/huncrow/internal/vim"
)

const (
	colorThemeKey                 = "workbench.colorTheme"
	colorCustomizationsKey        = "workbench.colorCustomizations"
	gitHostingKindKey             = "git.hostingKind"
	gitCommitMessagePromptKey     = "git.commitMessagePrompt"
	gitCommitMessageHistoryKey    = "git.commitMessageIncludeHistory"
	editorFormatOnSaveKey         = "editor.formatOnSave"
	formatFormattersKey           = "format.formatters"
	formatDefaultKey              = "format.default"
	lspServersKey                 = "lsp.servers"
	aiEnabledKey                  = "ai.enabled"
	aiDefaultAgentKey             = "ai.defaultAgent"
	aiAgentsKey                   = "ai.agents"
	aiProvidersKey                = "ai.providers"
	aiCommitMessageKey            = "ai.commitMessage"
	proxyKey                      = "network.proxy"
	remoteSSHPathKey              = "remote.ssh.path"
	remoteSSHConfigFileKey        = "remote.ssh.configFile"
	remoteSSHConnectTimeoutKey    = "remote.ssh.connectTimeout"
	remoteSSHKeepAliveIntervalKey = "remote.ssh.keepAliveInterval"
	remoteSSHServerInstallModeKey = "remote.ssh.serverInstallMode"
	remoteSSHServerDownloadURLKey = "remote.ssh.serverDownloadURL"
	remoteSSHDaemonIdleTimeoutKey = "remote.ssh.daemonIdleTimeout"
	remoteSSHHostAuthKey          = "remote.ssh.hostAuth"
	defaultUpdateCheckInterval    = "6h"
)

var updateCheckIntervals = []string{"1h", defaultUpdateCheckInterval, "12h", "24h", "168h"}

type settingField struct {
	key    string
	enum   []string
	decode func(*Settings, []byte) error
	encode func(*Settings) ([]byte, error)
	reset  func(*Settings, *Settings)
}

var fields = [...]settingField{
	field("workbench.locale", func(s *Settings) *string { return &s.Locale }, validateLocale),
	enumField("workbench.theme", func(s *Settings) *Theme { return &s.Theme }, string(ThemeSystem), string(ThemeLight), string(ThemeDark)),
	enumField("workbench.fileIconTheme", func(s *Settings) *string { return &s.FileIconTheme }, FileIconMaterial, FileIconCatppuccin, FileIconLucide),
	field(colorThemeKey, func(s *Settings) *string { return &s.ColorTheme }, validateColorTheme),
	field(colorCustomizationsKey, func(s *Settings) *map[string]string { return &s.ColorCustomizations }, nil),
	field("workbench.background.image", func(s *Settings) *string { return &s.BackgroundImage }, nil),
	enumField("workbench.background.fit", func(s *Settings) *string { return &s.BackgroundFit }, BackgroundFitCover, BackgroundFitContain),
	field("workbench.background.blur", func(s *Settings) *int { return &s.BackgroundBlur }, intRange(0, MaxBackgroundBlur)),
	field("workbench.background.translucent", func(s *Settings) *bool { return &s.BackgroundTranslucent }, nil),
	field("workbench.background.chromeOpacity", func(s *Settings) *int { return &s.BackgroundChromeOpacity }, intRange(0, MaxBackgroundOpacity)),
	field("workbench.background.contentOpacity", func(s *Settings) *int { return &s.BackgroundContentOpacity }, intRange(0, MaxBackgroundOpacity)),
	field("workbench.tabsWrap", func(s *Settings) *bool { return &s.WorkbenchTabsWrap }, nil),
	field("workbench.enablePreview", func(s *Settings) *bool { return &s.WorkbenchEnablePreview }, nil),
	enumField("workbench.railIconSize", func(s *Settings) *string { return &s.WorkbenchRailIconSize }, RailIconSizeSmall, RailIconSizeMedium, RailIconSizeLarge),
	enumField("workbench.leftPanelStartup", func(s *Settings) *string { return &s.WorkbenchLeftPanelStartup }, LeftPanelStartupRemember, LeftPanelStartupOpen, LeftPanelStartupClosed),
	enumField("workbench.recentProjectWindow", func(s *Settings) *string { return &s.WorkbenchRecentProjectWindow }, RecentProjectWindowAuto, RecentProjectWindowCurrent, RecentProjectWindowNew),
	field("workbench.zoom", func(s *Settings) *int { return &s.WorkbenchZoom }, intRange(MinWorkbenchZoom, MaxWorkbenchZoom)),
	field("workbench.fontFamily", func(s *Settings) *string { return &s.WorkbenchFontFamily }, nil),
	enumField("workbench.keymap", func(s *Settings) *string { return &s.WorkbenchKeymap }, "vscode", "jetbrains"),
	field("editor.fontSize", func(s *Settings) *float32 { return &s.EditorFontSize }, validateFontSize),
	field("editor.fontFamily", func(s *Settings) *string { return &s.EditorFontFamily }, nil),
	field("editor.tabSize", func(s *Settings) *int { return &s.EditorTabSize }, intRange(1, 16)),
	field("editor.insertSpaces", func(s *Settings) *bool { return &s.EditorInsertSpaces }, nil),
	field("editor.detectIndentation", func(s *Settings) *bool { return &s.EditorDetectIndent }, nil),
	field("editor.wordWrap", func(s *Settings) *bool { return &s.EditorWordWrap }, nil),
	field("editor.vimMode", func(s *Settings) *bool { return &s.EditorVimMode }, nil),
	field("editor.vimMappings", func(s *Settings) *[]vim.Mapping { return &s.EditorVimMappings }, validateVimMappings),
	field("editor.lineNumbers", func(s *Settings) *bool { return &s.EditorLineNumbers }, nil),
	enumField("editor.selectionMode", func(s *Settings) *string { return &s.EditorSelectionMode }, "line", "column"),
	field("editor.wordWrapColumn", func(s *Settings) *int { return &s.EditorWordWrapColumn }, validateWordWrapColumn),
	enumField("editor.renderWhitespace", func(s *Settings) *string { return &s.EditorRenderWhitespace }, "selection", "none", "all", "trailing", "boundary"),
	enumField("editor.cursorShape", func(s *Settings) *string { return &s.EditorCursorShape }, "bar", "block", "underline"),
	field("editor.indentGuides", func(s *Settings) *bool { return &s.EditorIndentGuides }, nil),
	field("editor.scrollPastEnd", func(s *Settings) *bool { return &s.EditorScrollPastEnd }, nil),
	field("editor.semanticHighlighting", func(s *Settings) *bool { return &s.EditorSemanticTokens }, nil),
	field("editor.minimap", func(s *Settings) *bool { return &s.EditorMinimap }, nil),
	field("editor.diffOverview", func(s *Settings) *bool { return &s.EditorDiffOverview }, nil),
	field("editor.mouseWheelZoom", func(s *Settings) *bool { return &s.EditorMouseWheelZoom }, nil),
	field(editorFormatOnSaveKey, func(s *Settings) *bool { return &s.EditorFormatOnSave }, nil),
	field("editor.builtinSnippets", func(s *Settings) *bool { return &s.EditorBuiltinSnippets }, nil),
	enumField("markdown.openMode", func(s *Settings) *string { return &s.MarkdownOpenMode }, MarkdownOpenModeEdit, MarkdownOpenModePreview, MarkdownOpenModeSplit),
	field("markdown.openOutlineByDefault", func(s *Settings) *bool { return &s.MarkdownOpenOutline }, nil),
	enumField("markdown.previewWidthMode", func(s *Settings) *string { return &s.MarkdownPreviewWidthMode }, MarkdownPreviewWidthAuto, MarkdownPreviewWidthFull, MarkdownPreviewWidthCustom),
	field("markdown.previewWidth", func(s *Settings) *int { return &s.MarkdownPreviewWidth }, intRange(MinMarkdownPreviewWidth, MaxMarkdownPreviewWidth)),
	enumField("markdown.remoteImages", func(s *Settings) *string { return &s.MarkdownRemoteImages }, MarkdownRemoteImagesAll, MarkdownRemoteImagesHTTPS, MarkdownRemoteImagesOff),
	field(formatFormattersKey, func(s *Settings) *map[string]Formatter { return &s.FormatFormatters }, validateFormatters),
	field(formatDefaultKey, func(s *Settings) *map[string]string { return &s.FormatDefault }, validateFormatDefault),
	enumField("files.encoding", func(s *Settings) *string { return &s.FilesEncoding }, "utf-8", "utf-8-bom", "utf-16le", "utf-16be", "gbk", "gb18030", "big5", "shift_jis", "latin1"),
	enumField("files.eol", func(s *Settings) *string { return &s.FilesEOL }, "auto", "lf", "crlf"),
	field("files.trimTrailingWhitespace", func(s *Settings) *bool { return &s.FilesTrimTrailing }, nil),
	field("files.insertFinalNewline", func(s *Settings) *bool { return &s.FilesFinalNewline }, nil),
	enumField("files.autoSave", func(s *Settings) *string { return &s.FilesAutoSave }, "off", "afterDelay", "onFocusChange"),
	field("files.autoSaveDelay", func(s *Settings) *int { return &s.FilesAutoSaveDelay }, intRange(100, 60000)),
	field("files.exclude", func(s *Settings) *[]string { return &s.FilesExclude }, nil),
	field("search.exclude", func(s *Settings) *[]string { return &s.SearchExclude }, nil),
	field("search.useIgnoreFiles", func(s *Settings) *bool { return &s.SearchUseIgnore }, nil),
	field("git.path", func(s *Settings) *string { return &s.GitPath }, nil),
	field("git.autofetch", func(s *Settings) *bool { return &s.GitAutoFetch }, nil),
	field("git.autofetchPeriod", func(s *Settings) *int { return &s.GitAutoFetchPeriod }, intRange(MinGitAutoFetchPeriod, MaxGitAutoFetchPeriod)),
	field("git.repositoryScanMaxDepth", func(s *Settings) *int { return &s.GitRepositoryScanMaxDepth }, intRange(MinGitRepositoryScanMaxDepth, MaxGitRepositoryScanMaxDepth)),
	field("git.detectSubmodules", func(s *Settings) *bool { return &s.GitDetectSubmodules }, nil),
	field("git.ignoredRepositories", func(s *Settings) *[]string { return &s.GitIgnoredRepositories }, nil),
	enumField("git.updateMethod", func(s *Settings) *string { return &s.GitUpdateMethod }, "merge", "rebase", "ffOnly"),
	field("git.syncBranchOperations", func(s *Settings) *bool { return &s.GitSyncBranchOperations }, nil),
	enumField("git.submoduleUpdate", func(s *Settings) *string { return &s.GitSubmoduleUpdate }, "prompt", "always", "never"),
	field("git.autoStash", func(s *Settings) *bool { return &s.GitAutoStash }, nil),
	field("git.confirmForcePush", func(s *Settings) *bool { return &s.GitConfirmForcePush }, nil),
	field("git.signoff", func(s *Settings) *bool { return &s.GitSignoff }, nil),
	field("git.commitSign", func(s *Settings) *bool { return &s.GitCommitSign }, nil),
	field("git.blameInline", func(s *Settings) *bool { return &s.GitBlameInline }, nil),
	field("git.stageCheckboxes", func(s *Settings) *bool { return &s.GitStageCheckboxes }, nil),
	field(gitHostingKindKey, func(s *Settings) *map[string]string { return &s.GitHostingKind }, validateGitHostingKind),
	field(gitCommitMessagePromptKey, func(s *Settings) *string { return &s.GitCommitMessagePrompt }, validateGitCommitMessagePrompt),
	field(gitCommitMessageHistoryKey, func(s *Settings) *bool { return &s.GitCommitMessageIncludeHistory }, nil),
	field("terminal.shell", func(s *Settings) *string { return &s.TerminalShell }, nil),
	field("terminal.fontSize", func(s *Settings) *float32 { return &s.TerminalFontSize }, validateFontSize),
	field("terminal.env", func(s *Settings) *map[string]string { return &s.TerminalEnv }, validateTerminalEnv),
	{
		key: proxyKey,
		decode: func(s *Settings, raw []byte) error {
			source := decodeProxy(raw)
			s.Proxy = source.Config
			return source.Err
		},
		encode: func(s *Settings) ([]byte, error) { return json.Marshal(s.Proxy) },
	},
	field(lspServersKey, func(s *Settings) *map[string]LSPServer { return &s.LSPServers }, validateLSPServers),
	field("lsp.enabled", func(s *Settings) *bool { return &s.LSPEnabled }, nil),
	enumField("python.runWorkingDirectory", func(s *Settings) *string { return &s.PythonRunWorkingDir }, PythonRunWorkspaceRoot, PythonRunFileDir),
	field(aiEnabledKey, func(s *Settings) *bool { return &s.AIEnabled }, nil),
	field("ai.includeEditorContext", func(s *Settings) *bool { return &s.AIIncludeEditorContext }, nil),
	field(aiDefaultAgentKey, func(s *Settings) *string { return &s.AIDefaultAgent }, validateAIDefaultAgent),
	field(aiAgentsKey, func(s *Settings) *map[string]AIAgent { return &s.AIAgents }, validateAIAgents),
	aiProvidersField(),
	aiCommitMessageField(),
	field("update.autoCheck", func(s *Settings) *bool { return &s.UpdateAutoCheck }, nil),
	enumField("update.checkInterval", func(s *Settings) *string { return &s.UpdateCheckInterval }, updateCheckIntervals...),
	enumField("ai.panelSide", func(s *Settings) *string { return &s.AIPanelSide }, "right", "left"),
	field(remoteSSHPathKey, func(s *Settings) *string { return &s.RemoteSSHPath }, validateRemoteSSHPath),
	field(remoteSSHConfigFileKey, func(s *Settings) *string { return &s.RemoteSSHConfigFile }, validateRemoteSSHPath),
	field(remoteSSHConnectTimeoutKey, func(s *Settings) *int { return &s.RemoteSSHConnectTimeout }, intRange(MinRemoteSSHConnectTimeout, MaxRemoteSSHConnectTimeout)),
	field(remoteSSHKeepAliveIntervalKey, func(s *Settings) *int { return &s.RemoteSSHKeepAliveInterval }, intRange(MinRemoteSSHKeepAliveInterval, MaxRemoteSSHKeepAliveInterval)),
	enumField(remoteSSHServerInstallModeKey, func(s *Settings) *string { return &s.RemoteSSHServerInstallMode }, RemoteSSHServerInstallLocalUpload, RemoteSSHServerInstallRemoteDownload),
	field(remoteSSHServerDownloadURLKey, func(s *Settings) *string { return &s.RemoteSSHServerDownloadURL }, validateRemoteSSHServerDownloadURL),
	field(remoteSSHDaemonIdleTimeoutKey, func(s *Settings) *int { return &s.RemoteSSHDaemonIdleTimeout }, intRange(MinRemoteSSHDaemonIdleTimeout, MaxRemoteSSHDaemonIdleTimeout)),
	remoteSSHHostAuthField(),
}

var fieldsByKey = func() map[string]settingField {
	byKey := make(map[string]settingField, len(fields))
	for _, field := range fields {
		byKey[field.key] = field
	}
	// Read the earlier folder-only preference. Save writes the unified key.
	byKey["workbench.folderIconTheme"] = byKey["workbench.fileIconTheme"]
	return byKey
}()

func field[T any](key string, access func(*Settings) *T, validate func(T, []byte) error) settingField {
	return settingField{
		key: key,
		decode: func(settings *Settings, raw []byte) error {
			if key != lspServersKey && containsNull(raw) {
				return errors.New("null is not supported")
			}
			var value T
			if err := json.Unmarshal(raw, &value); err != nil {
				return err
			}
			if validate != nil {
				if err := validate(value, raw); err != nil {
					return err
				}
			}
			*access(settings) = value
			return nil
		},
		encode: func(settings *Settings) ([]byte, error) {
			return json.Marshal(normalizeCollections(*access(settings)))
		},
		reset: func(settings, defaults *Settings) {
			*access(settings) = *access(defaults)
		},
	}
}

func enumField[T ~string](key string, access func(*Settings) *T, values ...string) settingField {
	entry := field(key, access, func(value T, _ []byte) error {
		if !slices.Contains(values, string(value)) {
			return fmt.Errorf("expected one of %v", values)
		}
		return nil
	})
	entry.enum = values
	return entry
}

func containsNull(raw []byte) bool {
	for at := 0; at < len(raw); at++ {
		switch raw[at] {
		case '"':
			at = quotedEnd(raw, at) - 1
		case 'n': // The only valid JSON token outside a string that starts with n.
			return true
		}
	}
	return false
}

func normalizeCollections(value any) any {
	switch value := value.(type) {
	case []vim.Mapping:
		if value == nil {
			return []vim.Mapping{}
		}
	case []string:
		if value == nil {
			return []string{}
		}
	case map[string]string:
		if value == nil {
			return map[string]string{}
		}
	case map[string]Formatter:
		if value == nil {
			return map[string]Formatter{}
		}
	case map[string]LSPServer:
		if value == nil {
			return map[string]LSPServer{}
		}
	case map[string]AIAgent:
		if value == nil {
			return map[string]AIAgent{}
		}
	}
	return value
}

func validateColorTheme(value string, _ []byte) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("expected a non-blank color theme")
	}
	return nil
}

func validateGitHostingKind(value map[string]string, _ []byte) error {
	kinds := [...]string{"github", "gitlab", "bitbucket", "gitee", "azure", "gitea"}
	for host, kind := range value {
		authority, err := url.Parse("https://" + host)
		if err != nil || authority.Host != host || authority.Hostname() == "" {
			return fmt.Errorf("expected a hostname, got %q", host)
		}
		if !slices.Contains(kinds[:], kind) {
			return fmt.Errorf("expected one of %v for %q", kinds, host)
		}
	}
	return nil
}

func validateTerminalEnv(value map[string]string, _ []byte) error {
	for key, entry := range value {
		if key == "" || strings.ContainsAny(key, "=\x00") {
			return errors.New("expected non-empty environment variable names without '=' or NUL")
		}
		if strings.ContainsRune(entry, '\x00') {
			return errors.New("expected environment variable values without NUL")
		}
	}
	return nil
}

func intRange(minimum, maximum int) func(int, []byte) error {
	return func(value int, _ []byte) error {
		if value < minimum || value > maximum {
			return fmt.Errorf("expected a value between %d and %d", minimum, maximum)
		}
		return nil
	}
}

func validateWordWrapColumn(value int, _ []byte) error {
	if value != 0 && (value < 40 || value > 240) {
		return errors.New("expected 0 or a value between 40 and 240")
	}
	return nil
}

func validateFontSize(_ float32, raw []byte) error {
	value, err := strconv.ParseFloat(string(raw), 64)
	if err != nil {
		return err
	}
	if value < MinFontSize || value > MaxFontSize {
		return fmt.Errorf("expected a value between %d and %d", MinFontSize, MaxFontSize)
	}
	return nil
}

func isRemoteSSHSetting(key string) bool {
	switch key {
	case remoteSSHPathKey, remoteSSHConfigFileKey, remoteSSHConnectTimeoutKey,
		remoteSSHKeepAliveIntervalKey, remoteSSHServerInstallModeKey,
		remoteSSHServerDownloadURLKey, remoteSSHDaemonIdleTimeoutKey:
		return true
	default:
		return false
	}
}

func validateRemoteSSHPath(value string, _ []byte) error {
	if strings.ContainsAny(value, "\x00\r\n") {
		return errors.New("expected a path without NUL, CR or LF")
	}
	return nil
}

func validateRemoteSSHServerDownloadURL(value string, _ []byte) error {
	if value == "" {
		return nil
	}
	if strings.ContainsFunc(value, unicode.IsControl) || strings.TrimSpace(value) != value || strings.ContainsAny(value, " \t#") {
		return errors.New("expected an empty string or an HTTP/HTTPS URL without whitespace, fragment or control characters")
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return errors.New("expected an empty string or an HTTP/HTTPS URL with a host and without userinfo")
	}
	if strings.HasSuffix(u.Host, ":") {
		return errors.New("expected a valid URL port")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return errors.New("expected a valid URL port between 1 and 65535")
		}
	}
	return nil
}
