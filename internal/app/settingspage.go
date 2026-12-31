package app

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fileicons"
	"github.com/Licoy/huncrow/internal/fonts"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// settingsPagePath is the path of the settings page's tab, which no file
// has.
const settingsPagePath = "\x00settings"

const keybindingsFile = "keybindings.json"

func (w *Workbench) keybindingsPath() string {
	if w.opts.UserData == "" {
		return ""
	}
	return filepath.Join(w.opts.UserData, keybindingsFile)
}

// settingsCategory is a category of the settings page.
type settingsCategory int

const (
	catGeneral settingsCategory = iota
	catAppearance
	catEditor
	catFiles
	catSearch
	catGit
	catTerminal
	catProxy
	catRemote
	catLSP
	catAI
	catKeys
	catUpdate
	catAbout
	catCount
)

// categoryOf groups settings by prefix, with exceptions for individual keys.
func categoryOf(key string) settingsCategory {
	switch key {
	case "workbench.keymap":
		return catKeys
	case "network.proxy":
		return catProxy
	case "workbench.locale", "workbench.leftPanelStartup", "workbench.recentProjectWindow":
		return catGeneral
	}
	switch strings.SplitN(key, ".", 2)[0] {
	case "workbench":
		return catAppearance
	case "editor", "markdown":
		return catEditor
	case "files":
		return catFiles
	case "search":
		return catSearch
	case "git":
		return catGit
	case "terminal":
		return catTerminal
	case "remote":
		return catRemote
	case "lsp", "format", "python":
		return catLSP
	case "ai":
		return catAI
	case "update":
		return catUpdate
	}
	return catGeneral
}

func categoryName(cat settingsCategory) string {
	switch cat {
	case catAppearance:
		return locales.SettingsCatAppearance()
	case catEditor:
		return locales.SettingsCatEditor()
	case catFiles:
		return locales.SettingsCatFiles()
	case catSearch:
		return locales.SettingsCatSearch()
	case catGit:
		return locales.SettingsCatGit()
	case catTerminal:
		return locales.SettingsCatTerminal()
	case catProxy:
		return locales.SettingsCatProxy()
	case catRemote:
		return locales.SettingsCatRemote()
	case catLSP:
		return locales.SettingsCatLSP()
	case catAI:
		return locales.SettingsCatAI()
	case catKeys:
		return locales.SettingsCatKeys()
	case catUpdate:
		return locales.SettingsCatUpdate()
	case catAbout:
		return locales.SettingsCatAbout()
	}
	return locales.SettingsCatGeneral()
}

// categoryIcon is the icon beside a category's name in the settings
// navigation.
func categoryIcon(cat settingsCategory) *ui.SVG {
	switch cat {
	case catAppearance:
		return icons.Palette
	case catEditor:
		return icons.Code
	case catFiles:
		return icons.Files
	case catSearch:
		return icons.Search
	case catGit:
		return icons.Git
	case catTerminal:
		return icons.Terminal
	case catProxy:
		return icons.PortForward
	case catRemote:
		return icons.Server
	case catLSP:
		return icons.KindType
	case catAI:
		return icons.AI
	case catKeys:
		return icons.Keyboard
	case catUpdate:
		return icons.Update
	case catAbout:
		return icons.Info
	}
	return icons.Settings
}

// settingTexts are the names and descriptions of the settings, by key.
var settingTexts = map[string][2]func() string{
	"workbench.keymap":              {locales.SettingWorkbenchKeymap, locales.SettingWorkbenchKeymapHint},
	"workbench.locale":              {locales.SettingWorkbenchLocale, locales.SettingWorkbenchLocaleHint},
	"workbench.theme":               {locales.SettingWorkbenchTheme, locales.SettingWorkbenchThemeHint},
	"workbench.fileIconTheme":       {locales.SettingWorkbenchFileIconTheme, locales.SettingWorkbenchFileIconThemeHint},
	"workbench.colorTheme":          {themeStrSettingColorTheme, themeStrSettingColorThemeHint},
	"workbench.colorCustomizations": {themeStrSettingCustomizations, themeStrSettingCustomizationsHint},
	"workbench.tabsWrap":            {locales.SettingWorkbenchTabsWrap, locales.SettingWorkbenchTabsWrapHint},
	"workbench.enablePreview":       {locales.SettingWorkbenchEnablePreview, locales.SettingWorkbenchEnablePreviewHint},
	"workbench.railIconSize":        {locales.SettingWorkbenchRailIconSize, locales.SettingWorkbenchRailIconSizeHint},
	"workbench.leftPanelStartup":    {locales.SettingWorkbenchLeftPanelStartup, locales.SettingWorkbenchLeftPanelStartupHint},
	"workbench.recentProjectWindow": {locales.SettingWorkbenchRecentProjectWindow, locales.SettingWorkbenchRecentProjectWindowHint},
	"workbench.zoom":                {locales.SettingWorkbenchZoom, locales.SettingWorkbenchZoomHint},
	"workbench.fontFamily":          {locales.SettingWorkbenchFontFamily, locales.SettingWorkbenchFontFamilyHint},
	"editor.fontSize":               {locales.SettingEditorFontSize, locales.SettingEditorFontSizeHint},
	"editor.fontFamily":             {locales.SettingEditorFontFamily, locales.SettingEditorFontFamilyHint},
	"editor.tabSize":                {locales.SettingEditorTabSize, locales.SettingEditorTabSizeHint},
	"editor.insertSpaces":           {locales.SettingEditorInsertSpaces, locales.SettingEditorInsertSpacesHint},
	"editor.detectIndentation":      {locales.SettingEditorDetectIndentation, locales.SettingEditorDetectIndentationHint},
	"editor.wordWrap":               {locales.SettingEditorWordWrap, locales.SettingEditorWordWrapHint},
	"editor.lineNumbers":            {locales.SettingEditorLineNumbers, locales.SettingEditorLineNumbersHint},
	"editor.selectionMode":          {locales.SettingEditorSelectionMode, locales.SettingEditorSelectionModeHint},
	"editor.wordWrapColumn":         {locales.SettingEditorWordWrapColumn, locales.SettingEditorWordWrapColumnHint},
	"editor.renderWhitespace":       {locales.SettingEditorRenderWhitespace, locales.SettingEditorRenderWhitespaceHint},
	"editor.cursorShape":            {locales.SettingEditorCursorShape, locales.SettingEditorCursorShapeHint},
	"editor.indentGuides":           {locales.SettingEditorIndentGuides, locales.SettingEditorIndentGuidesHint},
	"editor.scrollPastEnd":          {locales.SettingEditorScrollPastEnd, locales.SettingEditorScrollPastEndHint},
	"editor.minimap":                {locales.SettingEditorMinimap, locales.SettingEditorMinimapHint},
	"editor.semanticHighlighting":   {locales.SettingEditorSemanticHighlighting, locales.SettingEditorSemanticHighlightingHint},
	"editor.vimMode":                {locales.SettingEditorVimMode, locales.SettingEditorVimModeHint},
	"editor.vimMappings":            {locales.SettingEditorVimMappings, locales.SettingEditorVimMappingsHint},
	"editor.diffOverview":           {locales.SettingEditorDiffOverview, locales.SettingEditorDiffOverviewHint},
	"editor.mouseWheelZoom":         {locales.SettingEditorMouseWheelZoom, locales.SettingEditorMouseWheelZoomHint},
	"editor.formatOnSave":           {locales.SettingEditorFormatOnSave, locales.SettingEditorFormatOnSaveHint},
	"editor.builtinSnippets":        {locales.SettingEditorBuiltinSnippets, locales.SettingEditorBuiltinSnippetsHint},
	"markdown.openMode":             {locales.SettingMarkdownOpenMode, locales.SettingMarkdownOpenModeHint},
	"markdown.openOutlineByDefault": {locales.SettingMarkdownOpenOutlineByDefault, locales.SettingMarkdownOpenOutlineByDefaultHint},
	"markdown.previewWidthMode":     {locales.SettingMarkdownPreviewWidthMode, locales.SettingMarkdownPreviewWidthModeHint},
	"markdown.previewWidth":         {locales.SettingMarkdownPreviewWidth, locales.SettingMarkdownPreviewWidthHint},
	"markdown.remoteImages":         {locales.SettingMarkdownRemoteImages, locales.SettingMarkdownRemoteImagesHint},
	"format.formatters":             {locales.SettingFormatFormatters, locales.SettingFormatFormattersHint},
	"format.default":                {locales.SettingFormatDefault, locales.SettingFormatDefaultHint},
	"files.encoding":                {locales.SettingFilesEncoding, locales.SettingFilesEncodingHint},
	"files.eol":                     {locales.SettingFilesEol, locales.SettingFilesEolHint},
	"files.trimTrailingWhitespace":  {locales.SettingFilesTrimTrailingWhitespace, locales.SettingFilesTrimTrailingWhitespaceHint},
	"files.insertFinalNewline":      {locales.SettingFilesInsertFinalNewline, locales.SettingFilesInsertFinalNewlineHint},
	"files.autoSave":                {locales.SettingFilesAutoSave, locales.SettingFilesAutoSaveHint},
	"files.autoSaveDelay":           {locales.SettingFilesAutoSaveDelay, locales.SettingFilesAutoSaveDelayHint},
	"files.exclude":                 {locales.SettingFilesExclude, locales.SettingFilesExcludeHint},
	"search.exclude":                {locales.SettingSearchExclude, locales.SettingSearchExcludeHint},
	"search.useIgnoreFiles":         {locales.SettingSearchUseIgnoreFiles, locales.SettingSearchUseIgnoreFilesHint},
	"git.path":                      {locales.SettingGitPath, locales.SettingGitPathHint},
	"git.autofetch":                 {locales.SettingGitAutofetch, locales.SettingGitAutofetchHint},
	"git.autofetchPeriod":           {locales.SettingGitAutofetchPeriod, locales.SettingGitAutofetchPeriodHint},
	"git.repositoryScanMaxDepth":    {locales.SettingGitRepositoryScanMaxDepth, locales.SettingGitRepositoryScanMaxDepthHint},
	"git.detectSubmodules":          {locales.SettingGitDetectSubmodules, locales.SettingGitDetectSubmodulesHint},
	"git.ignoredRepositories":       {locales.SettingGitIgnoredRepositories, locales.SettingGitIgnoredRepositoriesHint},
	"git.updateMethod":              {locales.SettingGitUpdateMethod, locales.SettingGitUpdateMethodHint},
	"git.syncBranchOperations":      {locales.SettingGitSyncBranchOperations, locales.SettingGitSyncBranchOperationsHint},
	"git.submoduleUpdate":           {locales.SettingGitSubmoduleUpdate, locales.SettingGitSubmoduleUpdateHint},
	"git.autoStash":                 {locales.SettingGitAutoStash, locales.SettingGitAutoStashHint},
	"git.confirmForcePush":          {locales.SettingGitConfirmForcePush, locales.SettingGitConfirmForcePushHint},
	"git.signoff":                   {locales.SettingGitSignoff, locales.SettingGitSignoffHint},
	"git.commitSign":                {locales.SettingGitCommitSign, locales.SettingGitCommitSignHint},
	"git.blameInline":               {locales.SettingGitBlameInline, locales.SettingGitBlameInlineHint},
	"git.stageCheckboxes":           {locales.SettingGitStageCheckboxes, locales.SettingGitStageCheckboxesHint},
	"git.hostingKind":               {locales.SettingGitHostingKind, locales.SettingGitHostingKindHint},
	"terminal.shell":                {locales.SettingTerminalShell, locales.SettingTerminalShellHint},
	"terminal.fontSize":             {locales.SettingTerminalFontSize, locales.SettingTerminalFontSizeHint},
	"terminal.env":                  {locales.SettingTerminalEnv, locales.SettingTerminalEnvHint},
	"network.proxy":                 {locales.SettingNetworkProxy, locales.SettingNetworkProxyHint},
	"lsp.servers":                   {locales.SettingLspServers, locales.SettingLspServersHint},
	"lsp.enabled":                   {locales.SettingLspEnabled, locales.SettingLspEnabledHint},
	"python.runWorkingDirectory":    {locales.SettingPythonRunWorkingDirectory, locales.SettingPythonRunWorkingDirectoryHint},
	"ai.enabled":                    {locales.SettingAIEnabled, locales.SettingAIEnabledHint},
	"ai.includeEditorContext":       {locales.SettingAIIncludeEditorContext, locales.SettingAIIncludeEditorContextHint},
	"ai.defaultAgent":               {locales.SettingAIDefaultAgent, locales.SettingAIDefaultAgentHint},
	"ai.agents":                     {locales.SettingAIAgents, locales.SettingAIAgentsHint},
	"update.autoCheck":              {locales.SettingUpdateAutoCheck, locales.SettingUpdateAutoCheckHint},
	"update.checkInterval":          {locales.SettingUpdateCheckInterval, locales.SettingUpdateCheckIntervalHint},
	"ai.panelSide":                  {locales.SettingAIPanelSide, locales.SettingAIPanelSideHint},

	"workbench.background.image":          {locales.SettingWorkbenchBackgroundImage, locales.SettingWorkbenchBackgroundImageHint},
	"workbench.background.fit":            {locales.SettingWorkbenchBackgroundFit, locales.SettingWorkbenchBackgroundFitHint},
	"workbench.background.blur":           {locales.SettingWorkbenchBackgroundBlur, locales.SettingWorkbenchBackgroundBlurHint},
	"workbench.background.translucent":    {locales.SettingWorkbenchBackgroundTranslucent, locales.SettingWorkbenchBackgroundTranslucentHint},
	"workbench.background.chromeOpacity":  {locales.SettingWorkbenchBackgroundChromeOpacity, locales.SettingWorkbenchBackgroundChromeOpacityHint},
	"workbench.background.contentOpacity": {locales.SettingWorkbenchBackgroundContentOpacity, locales.SettingWorkbenchBackgroundContentOpacityHint},

	"ai.providers":                    {locales.SettingAIProviders, locales.SettingAIProvidersHint},
	"ai.commitMessage":                {locales.SettingAICommitMessage, locales.SettingAICommitMessageHint},
	"git.commitMessagePrompt":         {locales.SettingGitCommitMessagePrompt, locales.SettingGitCommitMessagePromptHint},
	"git.commitMessageIncludeHistory": {locales.SettingGitCommitMessageIncludeHistory, locales.SettingGitCommitMessageIncludeHistoryHint},

	"remote.ssh.path":              {locales.SettingRemoteSSHPath, locales.SettingRemoteSSHPathHint},
	"remote.ssh.configFile":        {locales.SettingRemoteSSHConfigFile, locales.SettingRemoteSSHConfigFileHint},
	"remote.ssh.connectTimeout":    {locales.SettingRemoteSSHConnectTimeout, locales.SettingRemoteSSHConnectTimeoutHint},
	"remote.ssh.keepAliveInterval": {locales.SettingRemoteSSHKeepAliveInterval, locales.SettingRemoteSSHKeepAliveIntervalHint},
	"remote.ssh.serverInstallMode": {locales.SettingRemoteSSHServerInstallMode, locales.SettingRemoteSSHServerInstallModeHint},
	"remote.ssh.serverDownloadURL": {locales.SettingRemoteSSHServerDownloadURL, locales.SettingRemoteSSHServerDownloadURLHint},
	"remote.ssh.daemonIdleTimeout": {locales.SettingRemoteSSHDaemonIdleTimeout, locales.SettingRemoteSSHDaemonIdleTimeoutHint},
	"remote.ssh.hostAuth":          {locales.SettingRemoteSSHHostAuth, locales.SettingRemoteSSHHostAuthHint},
}

func settingName(key string) string {
	if t, ok := settingTexts[key]; ok {
		return t[0]()
	}
	return key
}

func settingHint(key string) string {
	if t, ok := settingTexts[key]; ok {
		return t[1]()
	}
	return ""
}

// enumLabels name the values of the settings of a few choices.
func enumLabel(key, value string) string {
	switch key + "=" + value {
	case "workbench.keymap=vscode":
		return locales.KeymapVSCode()
	case "workbench.keymap=jetbrains":
		return locales.KeymapJetBrains()
	case "workbench.fileIconTheme=" + settings.FileIconMaterial:
		return locales.FileIconMaterial()
	case "workbench.fileIconTheme=" + settings.FileIconCatppuccin:
		return locales.FileIconCatppuccin()
	case "workbench.fileIconTheme=" + settings.FileIconLucide:
		return locales.FileIconLucide()
	case "workbench.background.fit=" + settings.BackgroundFitCover:
		return locales.SettingWorkbenchBackgroundFitCover()
	case "workbench.background.fit=" + settings.BackgroundFitContain:
		return locales.SettingWorkbenchBackgroundFitContain()
	case "workbench.railIconSize=small":
		return locales.SettingWorkbenchRailIconSizeSmall()
	case "workbench.railIconSize=medium":
		return locales.SettingWorkbenchRailIconSizeMedium()
	case "workbench.railIconSize=large":
		return locales.SettingWorkbenchRailIconSizeLarge()
	case "workbench.leftPanelStartup=" + settings.LeftPanelStartupRemember:
		return locales.SettingWorkbenchLeftPanelStartupRemember()
	case "workbench.leftPanelStartup=" + settings.LeftPanelStartupOpen:
		return locales.SettingWorkbenchLeftPanelStartupOpen()
	case "workbench.leftPanelStartup=" + settings.LeftPanelStartupClosed:
		return locales.SettingWorkbenchLeftPanelStartupClosed()
	case "workbench.recentProjectWindow=" + settings.RecentProjectWindowAuto:
		return locales.SettingWorkbenchRecentProjectWindowAuto()
	case "workbench.recentProjectWindow=" + settings.RecentProjectWindowCurrent:
		return locales.SettingWorkbenchRecentProjectWindowCurrent()
	case "workbench.recentProjectWindow=" + settings.RecentProjectWindowNew:
		return locales.SettingWorkbenchRecentProjectWindowNew()
	case "files.eol=auto":
		return locales.SettingValueAuto()
	case "files.eol=lf":
		return locales.StatusEOLLF()
	case "files.eol=crlf":
		return locales.StatusEOLCRLF()
	case "files.autoSave=off":
		return locales.SettingValueOff()
	case "files.autoSave=afterDelay":
		return locales.SettingValueAfterDelay()
	case "files.autoSave=onFocusChange":
		return locales.SettingValueOnFocusChange()
	case "editor.selectionMode=line":
		return locales.SettingEditorSelectionLine()
	case "editor.selectionMode=column":
		return locales.SettingEditorSelectionColumn()
	case "editor.renderWhitespace=selection":
		return locales.SettingEditorWhitespaceSelection()
	case "editor.renderWhitespace=none":
		return locales.SettingEditorWhitespaceNone()
	case "editor.renderWhitespace=all":
		return locales.SettingEditorWhitespaceAll()
	case "editor.renderWhitespace=trailing":
		return locales.SettingEditorWhitespaceTrailing()
	case "editor.renderWhitespace=boundary":
		return locales.SettingEditorWhitespaceBoundary()
	case "editor.cursorShape=bar":
		return locales.SettingEditorCursorBar()
	case "editor.cursorShape=block":
		return locales.SettingEditorCursorBlock()
	case "editor.cursorShape=underline":
		return locales.SettingEditorCursorUnderline()
	case "markdown.openMode=edit":
		return locales.ActionMarkdownEdit()
	case "markdown.openMode=preview":
		return locales.ActionMarkdownPreview()
	case "markdown.openMode=split":
		return locales.ActionMarkdownSplit()
	case "markdown.previewWidthMode=auto":
		return locales.SettingMarkdownWidthAuto()
	case "markdown.previewWidthMode=full":
		return locales.SettingMarkdownWidthFull()
	case "markdown.previewWidthMode=custom":
		return locales.SettingMarkdownWidthCustom()
	case "markdown.remoteImages=all":
		return locales.SettingMarkdownRemoteImagesAll()
	case "markdown.remoteImages=https":
		return locales.SettingMarkdownRemoteImagesHTTPS()
	case "markdown.remoteImages=off":
		return locales.SettingMarkdownRemoteImagesOff()
	case "git.updateMethod=merge":
		return locales.SettingGitUpdateMerge()
	case "git.updateMethod=rebase":
		return locales.SettingGitUpdateRebase()
	case "git.updateMethod=ffOnly":
		return locales.SettingGitUpdateFastForwardOnly()
	case "git.submoduleUpdate=prompt":
		return locales.SettingGitSubmoduleUpdatePrompt()
	case "git.submoduleUpdate=always":
		return locales.SettingGitSubmoduleUpdateAlways()
	case "git.submoduleUpdate=never":
		return locales.SettingGitSubmoduleUpdateNever()
	case "python.runWorkingDirectory=" + settings.PythonRunWorkspaceRoot:
		return locales.SettingPythonRunWorkspaceRoot()
	case "python.runWorkingDirectory=" + settings.PythonRunFileDir:
		return locales.SettingPythonRunFileDir()
	case "update.checkInterval=1h":
		return locales.SettingUpdateEveryHour()
	case "update.checkInterval=6h":
		return locales.SettingUpdateEvery6Hours()
	case "update.checkInterval=12h":
		return locales.SettingUpdateEvery12Hours()
	case "update.checkInterval=24h":
		return locales.SettingUpdateEveryDay()
	case "update.checkInterval=168h":
		return locales.SettingUpdateEveryWeek()
	case "ai.panelSide=right":
		return locales.SettingAIPanelSideRight()
	case "ai.panelSide=left":
		return locales.SettingAIPanelSideLeft()
	case "remote.ssh.serverInstallMode=" + settings.RemoteSSHServerInstallLocalUpload:
		return locales.SettingRemoteSSHServerInstallLocalUpload()
	case "remote.ssh.serverInstallMode=" + settings.RemoteSSHServerInstallRemoteDownload:
		return locales.SettingRemoteSSHServerInstallRemoteDownload()
	}
	if key == "files.encoding" {
		return encodingName(encodingOf(value))
	}
	return value
}

// encodingOf is the document's encoding of the settings' name of one.
func encodingOf(name string) document.Encoding {
	names := map[string]document.Encoding{
		"utf-8-bom": document.UTF8BOM, "utf-16le": document.UTF16LE, "utf-16be": document.UTF16BE,
		"gbk": document.GBK, "gb18030": document.GB18030, "big5": document.Big5,
		"shift_jis": document.ShiftJIS, "latin1": document.Latin1,
	}
	if e, ok := names[name]; ok {
		return e
	}
	return document.UTF8
}

// settingsPage is the state of the settings page.
type settingsPage struct {
	cat                   settingsCategory
	filter                string
	fontSearch            string
	uiFontSearch          string
	doubleShiftSearch     string
	doubleShiftLastAction string
	menuScope             string
	revealKey             string
	// nums are the values of the inputs of numbers, seen the settings'
	// values as last synchronized.
	nums map[string]*float64
	seen map[string]float64

	aiCommit        aiCommitSettingsState
	gitCommitPrompt gitCommitPromptState
}

func (w *Workbench) settingsMenuID(base string) string {
	if w.page.menuScope == "" {
		return base
	}
	return base + "-" + w.page.menuScope
}

func (w *Workbench) settingsViewFor(c *ui.Context, p *theme.Palette, t *docTab) {
	prev := w.page.menuScope
	if t != nil {
		w.page.menuScope = strconv.Itoa(t.id)
	} else {
		w.page.menuScope = ""
	}
	defer func() { w.page.menuScope = prev }()
	w.settingsView(c, p)
}

// openSettingsPage shows the settings page in its tab.
func (w *Workbench) openSettingsPage() {
	if w.page.cat == catKeys {
		w.loadKeymapProfiles()
	}
	w.forgetTrustedFolders() // other windows may have changed them
	if t := w.tabFor(settingsPagePath); t != nil {
		w.activate(t.id, true)
		return
	}
	w.nav.Visit(w.place())
	t := &docTab{id: w.nextID, path: settingsPagePath, kind: kindSettings}
	w.nextID++
	at := len(w.tabs)
	if i := slices.Index(w.tabIDs(), w.active); i >= 0 {
		at = i + 1
	}
	w.tabs = slices.Insert(w.tabs, w.afterStickyTabs(at, t.group), t)
	w.active = t.id
	w.syncVimActivity()
}

// openKeybindings opens keybindings.json in a tab, writing an empty list
// there first when it is not there yet.
func (w *Workbench) openKeybindings() {
	path := w.keybindingsPath()
	if path == "" {
		return
	}
	if t := w.tabFor(path); t != nil {
		w.activate(t.id, true)
		return
	}
	if w.ws == nil && !w.ensureStandaloneDrafts(w.openKeybindings, nil) {
		return
	}
	go func() {
		var err error
		if _, statErr := document.Stat(path); errors.Is(statErr, fs.ErrNotExist) {
			_, err = document.Save(path, "[]\n", document.UTF8, document.LF, document.Stamp{}, document.SaveOptions{})
		}
		w.update(func() {
			if err != nil {
				w.toast(locales.SaveFailed(keybindingsFile, err.Error()))
				return
			}
			w.watchSettings()
			w.openExternalFile(path, false)
		})
	}()
}

// settingsView is the settings page: its categories at the start, and the
// settings of the one chosen, or of all matching the filter.
func (w *Workbench) settingsView(c *ui.Context, p *theme.Palette) {
	w.loadFonts()
	pg := &w.page
	if pg.nums == nil {
		pg.nums, pg.seen = map[string]*float64{}, map[string]float64{}
	}
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Width(theme.SettingsNavWidth).Shrink(0).Padding(theme.Space16, theme.Space8).Gap(theme.Space2).
			AlignItems(ui.Stretch).BorderWidth(0, theme.Hairline, 0, 0).BorderColor(p.Line).Role(ui.RoleNavigation).
			Label(locales.SettingsTitle()).Children(func() {
			for cat := range catCount {
				on := pg.filter == "" && pg.cat == cat
				b := ui.ButtonBase(c.Key(cat)).Row().Height(theme.SettingsNavItemH).Padding(0, theme.Space8).
					Gap(theme.Space8).Radius(theme.RadiusS).Justify(ui.Start).Label(categoryName(cat)).Selected(on).
					Background(ui.Transparent).Cursor(ui.CursorPointer)
				color := p.Text2
				if b.Hovered() || b.Pressed() {
					b.Background(p.Hover)
					color = p.Text
				}
				if on {
					b.Background(p.Select)
					color = p.AccentText
				}
				b.Children(func() {
					ui.Icon(c, categoryIcon(cat)).FontSize(theme.IconSize).TextColor(color).Shrink(0)
					t := ui.Text(c, categoryName(cat)).FontSize(theme.FontUI).TextColor(color).SingleLine()
					if on {
						t.FontWeight(theme.WeightSemibold)
					}
				})
				b.OnClick(func() {
					pg.cat, pg.filter = cat, ""
					pg.revealKey = ""
					pg.gitCommitPrompt.wantFocus = false
					if cat != catAI {
						w.cancelAICommitWork()
					}
					if cat == catKeys {
						w.loadKeymapProfiles()
					}
					if cat == catGeneral {
						w.forgetTrustedFolders()
					}
				})
			}
		})
		ui.Column(c).Grow(1).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
			ui.Scroll(c.Key("settings-scroll")).Grow(1).MinHeight(0).
				Padding(0, theme.ScrollbarGutter, 0, 0).Children(func() {
				ui.Column(c).MaxWidth(theme.SettingsContentMax).Padding(theme.Space16, theme.Space24, theme.Space24, theme.Space24).
					AlignItems(ui.Stretch).Children(func() { w.settingsContent(c, p) })
			})
		})
	})
	w.commitSettings()
}

// settingsBarTools are what the path bar shows at its end over the settings
// page in place of the editor's tools: the filter of the settings and a way
// to open settings.json.
func (w *Workbench) settingsBarTools(c *ui.Context, p *theme.Palette) {
	ui.Row(c).Width(theme.SettingsBarSearchW).MinWidth(0).Shrink(1).Height(theme.SettingsBarSearchH).
		Padding(0, theme.Space8).Gap(theme.Space6).Radius(theme.RadiusS).Background(p.Elev).
		Border(theme.Hairline, p.Line).Children(func() {
		ui.Icon(c, icons.Search).FontSize(theme.SearchInputIcon).TextColor(p.Text3)
		w.textInputBase(c.Key("settings-filter"), &w.page.filter).Grow(1).MinWidth(0).FontSize(theme.FontSmall).
			TextColor(p.Text).Placeholder(locales.SettingsFilter()).PlaceholderColor(p.Text3).
			Label(locales.SettingsFilter())
	})
	IconButton{Icon: icons.CodeFile, Label: locales.ActionOpenSettingsJSON(), Disabled: w.opts.UserData == ""}.
		Build(c.Key("settings-open-json")).OnClick(w.openSettings)
}

// settingsContent is the settings of the category chosen, or those of
// every category matching the filter, under their categories' names.
func (w *Workbench) settingsContent(c *ui.Context, p *theme.Palette) {
	pg := &w.page
	filter := strings.ToLower(strings.TrimSpace(pg.filter))
	matches := func(texts ...string) bool {
		if filter == "" {
			return true
		}
		for _, t := range texts {
			if strings.Contains(strings.ToLower(t), filter) {
				return true
			}
		}
		return false
	}
	found := false
	renderedAICommit := false
	for cat := range catCount {
		if filter == "" && cat != pg.cat {
			continue
		}
		var keys []settings.KeyInfo
		for _, k := range settings.Keys() {
			if categoryOf(k.Key) != cat {
				continue
			}
			if w.settingMatches(k.Key, matches) {
				keys = append(keys, k)
			}
		}
		var actions []string
		if cat == catKeys {
			for _, a := range keymap.Actions() {
				if w.supportsAction(a) && w.keyActionMatches(a, matches) {
					actions = append(actions, a)
				}
			}
		}
		var guides []guideSetting
		if cat == catGeneral {
			guides = w.guideSettings(matches)
		}
		about := cat == catAbout && matches(categoryName(cat), locales.AppName(), locales.SettingsAboutVersion(w.opts.AppVersion),
			locales.SettingsAboutDescription(), menuActionGitHubRepo(), locales.SettingsReportIssue(), locales.SettingsLicense())
		if cat == catFiles && w.opts.FileAssoc != nil && filter != "" {
			w.ensureDefaultAppLoaded()
		}
		if cat == catKeys && w.opts.UserData != "" && (filter != "" || pg.cat == catKeys) {
			w.ensureKeymapProfilesLoaded()
		}
		defaultApp := cat == catFiles && w.opts.FileAssoc != nil && matches(w.defaultAppSearchTexts(cat)...)
		manageSnippets := cat == catEditor && matches(snippetsSettingsSearchTexts(cat)...)
		doubleShift := cat == catKeys && w.doubleShiftSettingMatches(matches)
		pythonEnv := w.pythonSettingsMatches(cat, matches)
		trusted := cat == catGeneral && w.trustedFoldersMatch(matches)
		if !about && !trusted && !defaultApp && !manageSnippets && !doubleShift && !pythonEnv && len(keys) == 0 && len(actions) == 0 && len(guides) == 0 {
			continue
		}
		found = true
		ui.Text(c, categoryName(cat)).FontSize(theme.FontTitle).FontWeight(theme.WeightSemibold).TextColor(p.Text).
			Padding(theme.Space16, 0, theme.Space8, 0)
		if cat == catUpdate && filter == "" {
			w.updateSettingsStatus(c.Key("update-status"), p)
		}
		if defaultApp {
			w.defaultAppSettings(c.Key("default-app"), p)
		}
		if cat == catEditor {
			keys = sortEditorSettingKeys(keys)
		}
		if cat == catGit {
			keys = sortGitSettingKeys(keys)
		}
		if cat == catRemote {
			w.ensureRemoteSSHHostsLoaded()
			keys = sortRemoteSettingKeys(keys)
		}
		if cat == catLSP {
			w.ensureFormattersLookedUp()
			keys = sortLSPSettingKeys(keys)
		}
		if pythonEnv {
			w.pythonSettingsSection(c.Key("python-env"), p)
		}
		if cat == catAI {
			w.ensureAIAgentsDetected()
			keys = sortAISettingKeys(keys)
		}
		if about {
			w.aboutSettings(c.Key("about"), p)
		}
		if len(guides) > 0 {
			guideSettingsSection(c.Key("guide-import"), p, guides)
		}
		snippetsRowRendered := false
		for _, k := range keys {
			if k.Key == "workbench.keymap" {
				w.keymapProfilesSection(c.Key("keymap-profiles"), p)
				continue
			}
			if k.Key == "network.proxy" {
				w.proxySettingsSection(c.Key("network-proxy"), p)
				continue
			}
			if k.Key == "ai.commitMessage" {
				renderedAICommit = true
			}
			w.settingItem(c.Key(k.Key), p, k)
			if k.Key == "workbench.locale" {
				w.languagePacksSection(c.Key("language-packs"), p)
			}
			if k.Key == "editor.builtinSnippets" && manageSnippets {
				w.snippetsSettingsRow(c.Key("editor-snippets-manage"), p)
				snippetsRowRendered = true
			}
		}
		if trusted {
			w.trustedFoldersSection(c.Key("trusted-folders"), p)
		}
		if manageSnippets && !snippetsRowRendered {
			w.snippetsSettingsRow(c.Key("editor-snippets-manage"), p)
		}
		if doubleShift {
			w.doubleShiftSection(c.Key("double-shift"), p)
		}
		if cat == catKeys && (filter == "" || len(actions) > 0) {
			w.keybindingsSection(c, p, actions)
		}
	}
	if !renderedAICommit {
		w.cancelAICommitWork()
	}
	if !found {
		ui.Text(c, locales.SettingsNoMatch()).FontSize(theme.FontUI).TextColor(p.Text3).Padding(theme.Space16, 0)
	}
}

func (w *Workbench) settingMatches(key string, matches func(...string) bool) bool {
	if matches(key, settingName(key), settingHint(key)) {
		return true
	}
	switch key {
	case "workbench.keymap":
		return w.keymapProfilesMatch(matches)
	case "workbench.fileIconTheme":
		return matches(locales.FileIconMaterial(), locales.FileIconCatppuccin(), locales.FileIconLucide())
	case "workbench.locale":
		return matches(locales.LangPacksTitle())
	case "network.proxy":
		return proxySettingsMatch(matches)
	case "lsp.servers":
		return lspServersMatch(w.set.LSPServers, w.goos, matches)
	case "format.formatters":
		return formattersMatch(w.set.FormatFormatters, matches)
	case "format.default":
		return formatDefaultMatch(w.lspSpecs(), w.set.FormatFormatters, w.set.FormatDefault, w.formatSettings.addedKeys, matches)
	case "ai.agents":
		return aiAgentsMatch(w.aiAgents.agents, w.set.AIAgents, matches)
	case "ai.providers":
		return aiProvidersMatch(w.set.AIProviders, matches)
	case "ai.commitMessage":
		return w.aiCommitSettingsMatch(matches)
	case "git.commitMessageIncludeHistory":
		return gitCommitIncludeHistoryMatch(matches)
	case "git.commitMessagePrompt":
		return gitCommitPromptMatch(w.set.GitCommitMessagePrompt, matches)
	case "remote.ssh.hostAuth", "remote.ssh.serverInstallMode", "remote.ssh.configFile":
		return w.remoteSSHSettingMatches(key, matches)
	}
	return false
}

// settingItem is a setting: its name, key and description, and the
// control changing it, which applies at once.
func (w *Workbench) settingItem(c *ui.Context, p *theme.Palette, k settings.KeyInfo) {
	wide := strings.HasPrefix(k.Default, "[") || k.Key == "workbench.colorTheme" || k.Key == "lsp.servers" || k.Key == "format.formatters" || k.Key == "format.default" || k.Key == "ai.agents" || k.Key == "ai.providers" || k.Key == "ai.commitMessage" || k.Key == "git.commitMessagePrompt" || k.Key == "remote.ssh.hostAuth"
	item := ui.Column(c).Padding(theme.Space12, 0).Gap(theme.Space8).AlignItems(ui.Stretch).
		BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line)
	if w.page.revealKey == k.Key {
		w.page.revealKey = ""
		item.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
	}
	item.Children(func() {
		label := func() {
			ui.Text(c, settingName(k.Key)).FontSize(theme.FontBody).FontWeight(theme.WeightSemibold).TextColor(p.Text)
			ui.Text(c, k.Key).Font(theme.CodeFont).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine()
			if hint := settingHint(k.Key); hint != "" {
				ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(p.Text2)
			}
		}
		if k.Key == "python.runWorkingDirectory" {
			pythonSettingsRow(c, label, func() { w.settingControl(c, p, k) })
			return
		}
		ui.Row(c).Gap(theme.Space16).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space3).Children(label)
			if !wide {
				ui.Row(c).Shrink(0).Justify(ui.End).Children(func() { w.settingControl(c, p, k) })
			} else {
				w.settingHeaderActions(c, p, k.Key)
			}
		})
		if wide {
			w.settingControl(c, p, k)
		}
	})
}

func (w *Workbench) settingHeaderActions(c *ui.Context, p *theme.Palette, key string) {
	switch key {
	case "lsp.servers":
		ui.Row(c.Key("actions")).Shrink(0).Gap(theme.Space4).AlignItems(ui.Center).AlignSelf(ui.Start).Children(func() {
			w.lspServersHeaderActions(c)
		})
	case "format.formatters":
		ui.Row(c.Key("actions")).Shrink(0).Gap(theme.Space6).AlignItems(ui.Center).AlignSelf(ui.Start).Children(func() {
			w.formattersHeaderActions(c, p)
		})
	case "ai.agents":
		ui.Row(c.Key("actions")).Shrink(0).Gap(theme.Space4).AlignItems(ui.Center).AlignSelf(ui.Start).Children(func() {
			w.aiAgentsHeaderActions(c)
		})
	case "ai.providers":
		ui.Row(c.Key("actions")).Shrink(0).Gap(theme.Space4).AlignItems(ui.Center).AlignSelf(ui.Start).Children(func() {
			w.aiProvidersHeaderActions(c)
		})
	case "ai.commitMessage":
		ui.Row(c.Key("actions")).Shrink(0).Gap(theme.Space4).AlignItems(ui.Center).AlignSelf(ui.Start).Children(func() {
			w.aiCommitHeaderActions(c, p)
		})
	case "git.commitMessagePrompt":
		ui.Row(c.Key("actions")).Shrink(0).Gap(theme.Space4).AlignItems(ui.Center).AlignSelf(ui.Start).Children(func() {
			w.gitCommitPromptHeaderActions(c, p)
		})
	case "remote.ssh.hostAuth":
		ui.Row(c.Key("actions")).Shrink(0).Gap(theme.Space4).AlignItems(ui.Center).AlignSelf(ui.Start).Children(func() {
			w.remoteSSHHostsHeaderActions(c)
		})
	}
}

func sortLSPSettingKeys(keys []settings.KeyInfo) []settings.KeyInfo {
	order := func(key string) int {
		switch key {
		case "python.runWorkingDirectory":
			return -1 // Immediately after the Python environment section.
		case "lsp.servers":
			return 0
		case "format.formatters":
			return 2
		case "format.default":
			return 3
		default:
			return 1
		}
	}
	slices.SortStableFunc(keys, func(a, b settings.KeyInfo) int {
		return order(a.Key) - order(b.Key)
	})
	return keys
}

func sortEditorSettingKeys(keys []settings.KeyInfo) []settings.KeyInfo {
	vimIdx := slices.IndexFunc(keys, func(k settings.KeyInfo) bool { return k.Key == "editor.vimMode" })
	cursorIdx := slices.IndexFunc(keys, func(k settings.KeyInfo) bool { return k.Key == "editor.cursorShape" })
	if vimIdx < 0 || cursorIdx < 0 {
		return keys
	}
	vimKey := keys[vimIdx]
	out := make([]settings.KeyInfo, 0, len(keys))
	for i, k := range keys {
		if i == vimIdx {
			continue
		}
		out = append(out, k)
		if i == cursorIdx {
			out = append(out, vimKey)
		}
	}
	return out
}

func sortGitSettingKeys(keys []settings.KeyInfo) []settings.KeyInfo {
	var (
		historyKey, promptKey settings.KeyInfo
		hasHistory, hasPrompt bool
	)
	for _, k := range keys {
		switch k.Key {
		case "git.commitMessageIncludeHistory":
			historyKey, hasHistory = k, true
		case "git.commitMessagePrompt":
			promptKey, hasPrompt = k, true
		}
	}
	if !hasHistory && !hasPrompt {
		return keys
	}
	anchor := "git.commitSign"
	if !slices.ContainsFunc(keys, func(k settings.KeyInfo) bool { return k.Key == anchor }) {
		anchor = "git.signoff"
	}
	hasAnchor := slices.ContainsFunc(keys, func(k settings.KeyInfo) bool { return k.Key == anchor })
	out := make([]settings.KeyInfo, 0, len(keys))
	inserted := false
	insertCommit := func() {
		if inserted {
			return
		}
		inserted = true
		if hasHistory {
			out = append(out, historyKey)
		}
		if hasPrompt {
			out = append(out, promptKey)
		}
	}
	for _, k := range keys {
		if k.Key == "git.commitMessageIncludeHistory" || k.Key == "git.commitMessagePrompt" {
			if !hasAnchor {
				insertCommit()
			}
			continue
		}
		out = append(out, k)
		if hasAnchor && k.Key == anchor {
			insertCommit()
		}
	}
	insertCommit()
	return out
}

func sortAISettingKeys(keys []settings.KeyInfo) []settings.KeyInfo {
	order := func(key string) int {
		switch key {
		case "ai.enabled":
			return 0
		case "ai.panelSide":
			return 1
		case "ai.includeEditorContext":
			return 2
		case "ai.defaultAgent":
			return 3
		case "ai.agents":
			return 4
		case "ai.providers":
			return 5
		case "ai.commitMessage":
			return 6
		default:
			return 7
		}
	}
	slices.SortStableFunc(keys, func(a, b settings.KeyInfo) int {
		return order(a.Key) - order(b.Key)
	})
	return keys
}

// settingControl is the control of a setting, by its kind: a switch, a
// choice, a number, a text or a list; settings it cannot edit open
// settings.json.
func (w *Workbench) settingControl(c *ui.Context, p *theme.Palette, k settings.KeyInfo) {
	if w.remoteSSHSettingControl(c, p, k) || w.backdropSettingControl(c.Key("ctl"), p, k) {
		return
	}
	s := &w.set
	switch k.Key {
	case "lsp.servers":
		w.lspServersControl(c.Key("ctl"), p)
		return
	case "format.formatters":
		w.formattersControl(c.Key("ctl"), p)
		return
	case "format.default":
		w.formatDefaultControl(c.Key("ctl"), p)
		return
	case "ai.defaultAgent":
		w.aiDefaultAgentControl(c.Key("ctl"), p)
		return
	case "ai.agents":
		w.aiAgentsControl(c.Key("ctl"), p)
		return
	case "ai.providers":
		w.aiProvidersControl(c.Key("ctl"), p)
		return
	case "ai.commitMessage":
		w.aiCommitControl(c.Key("ctl"), p)
		return
	case "git.commitMessagePrompt":
		w.gitCommitPromptControl(c.Key("ctl"), p)
		return
	case "python.runWorkingDirectory":
		enumSelect(c.Key("ctl"), p, k, stringSetting(s, k.Key), false).MinWidth(0).Shrink(1)
		return
	case "workbench.recentProjectWindow", "git.updateMethod", "git.submoduleUpdate", "ai.panelSide":
		enumSelect(c.Key("ctl"), p, k, stringSetting(s, k.Key), false)
		return
	case "workbench.theme":
		modes := []theme.Mode{theme.ModeSystem, theme.ModeLight, theme.ModeDark}
		sel := slices.Index(modes, w.mode)
		var pills []Pill
		for _, m := range modes {
			pills = append(pills, Pill{Text: modeName(m)})
		}
		Pills(c.Key("ctl"), settingName(k.Key), &sel, pills)
		if sel >= 0 && modes[sel] != w.mode {
			w.setMode(modes[sel])
		}
		return
	case "workbench.colorTheme":
		w.themePickerSection(c.Key("ctl"), p)
		return
	case "workbench.locale":
		w.localeSelect(c.Key("ctl"), p)
		return
	case "workbench.zoom":
		cur := w.zoomPercent()
		ui.Row(c.Key("ctl")).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
			w.numberControlStyled(c.Key("num"), k,
				settings.MinWorkbenchZoom,
				settings.MaxWorkbenchZoom,
				settings.WorkbenchZoomStep,
				theme.WorkbenchZoomInputWidth,
				false,
			)
			ui.Text(c, locales.SettingWorkbenchZoomUnit()).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine()
			IconButton{
				Icon:     icons.Discard,
				Label:    locales.ActionViewZoomReset(),
				Size:     Compact,
				Disabled: cur == settings.DefaultWorkbenchZoom,
			}.Build(c.Key("reset")).OnClick(func() {
				w.setWorkbenchZoom(settings.DefaultWorkbenchZoom, false)
			})
		})
		return
	case "workbench.fontFamily":
		w.uiFontFamilySelect(c.Key("ctl"), p, k)
		return
	case "editor.fontFamily":
		w.fontFamilySelect(c.Key("ctl"), p, k)
		return
	case "editor.wordWrap":
		sel := 0
		if s.EditorWordWrap {
			sel = 1
		}
		Pills(c.Key("ctl"), settingName(k.Key), &sel, []Pill{
			{Text: locales.SettingEditorWordWrapOff()},
			{Text: locales.SettingEditorWordWrapOn()},
		})
		s.EditorWordWrap = sel == 1
		return
	case "editor.wordWrapColumn":
		sel := 0
		if s.EditorWordWrapColumn > 0 {
			sel = 1
		}
		ui.Row(c.Key("ctl")).Wrap().Justify(ui.End).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
			Pills(c.Key("mode"), settingName(k.Key), &sel, []Pill{
				{Text: locales.SettingEditorWordWrapViewport()},
				{Text: locales.SettingEditorWordWrapAtColumn()},
			})
			if sel == 0 {
				s.EditorWordWrapColumn = 0
			} else {
				if s.EditorWordWrapColumn < 40 || s.EditorWordWrapColumn > 240 {
					s.EditorWordWrapColumn = 80
				}
				w.numberControl(c.Key("col"), k, 40, 240, 4)
			}
		})
		return
	case "markdown.previewWidth":
		disabled := normalizeMarkdownPreviewWidthMode(s.MarkdownPreviewWidthMode) != settings.MarkdownPreviewWidthCustom
		ui.Row(c.Key("ctl")).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
			w.numberControlStyled(c.Key("num"), k,
				settings.MinMarkdownPreviewWidth,
				settings.MaxMarkdownPreviewWidth,
				settings.StepMarkdownPreviewWidth,
				theme.MarkdownWidthInputWidth,
				disabled,
			)
			ui.Text(c, locales.MarkdownWidthUnitPx()).FontSize(theme.FontSmall).TextColor(p.Text3).SingleLine()
		})
		return
	}
	if b := boolSetting(s, k.Key); b != nil {
		ui.Switch(c.Key("ctl"), b).Label(settingName(k.Key)).Cursor(ui.CursorPointer)
		return
	}
	if str := stringSetting(s, k.Key); str != nil {
		if len(k.Enum) > 0 && len(k.Enum) <= 3 {
			sel := max(slices.Index(k.Enum, *str), 0)
			var pills []Pill
			for _, v := range k.Enum {
				pill := Pill{Text: enumLabel(k.Key, v)}
				if k.Key == "workbench.fileIconTheme" {
					style := fileicons.Theme{Name: v, Dark: p.Dark}
					pill.Images = []*ui.SVG{style.Lookup("src", true, false), style.File("index.ts")}
				}
				pills = append(pills, pill)
			}
			Pills(c.Key("ctl"), settingName(k.Key), &sel, pills)
			*str = k.Enum[sel]
			return
		}
		if len(k.Enum) > 0 {
			disabled := k.Key == "update.checkInterval" && !s.UpdateAutoCheck
			enumSelect(c.Key("ctl"), p, k, str, disabled)
			return
		}
		w.textInput(c.Key("ctl"), str).Width(theme.SettingControl).Placeholder(defaultText(k)).
			Label(settingName(k.Key))
		return
	}
	if lo, hi, step, ok := numberRange(k.Key); ok {
		w.numberControl(c.Key("ctl"), k, lo, hi, step)
		return
	}
	if list := listSetting(s, k.Key); list != nil {
		ui.TokenField(c.Key("ctl"), list, nil).Placeholder(locales.SettingsAddGlob()).Label(settingName(k.Key))
		return
	}
	setButtonDisabled(textButton(c.Key("ctl"), p, locales.ActionEditInSettingsJSON(), buttonNormal),
		w.opts.UserData == "").OnClick(w.openSettings)
}

// defaultText is a setting's default, as a placeholder: its JSON string's
// text.
func defaultText(k settings.KeyInfo) string {
	var s string
	if json.Unmarshal([]byte(k.Default), &s) == nil {
		return s
	}
	return ""
}

// fontFamilySelect renders the searchable system font picker for editor.fontFamily.
func (w *Workbench) fontFamilySelect(c *ui.Context, p *theme.Palette, k settings.KeyInfo) {
	cur := strings.TrimSpace(w.set.EditorFontFamily)
	display := cur
	if display == "" {
		display = locales.SettingFontDefault()
	}
	b := ui.ButtonBase(c).Width(theme.SettingControl).Height(theme.ButtonHeight).Padding(0, theme.Space10).
		Gap(theme.Space6).Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).
		Label(settingName(k.Key)).Cursor(ui.CursorPointer)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover.Over(p.Elev))
	}
	b.Children(func() {
		ui.Icon(c, icons.FontFamily).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
		ui.Text(c, display).FontSize(theme.FontUI).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
	})
	w.popupMenu(c, p, b, popupMenuOptions{
		ID:        w.settingsMenuID("settings-font-family"),
		At:        ui.AnchorBottomEnd,
		Self:      ui.AnchorTopEnd,
		MarginTop: theme.Space4,
		MinWidth:  theme.FontPickerWidth,
		MaxWidth:  theme.MenuMaxWidth,
		MaxHeight: theme.FontPickerMax,
		OnClose:   func() { w.page.fontSearch = "" },
	}, func() []menuEntry {
		return buildFontMenuEntries(&w.page.fontSearch, cur, w.fonts, w.fontsLoaded, w.setEditorFontFamily)
	})
}

// uiFontFamilySelect renders the searchable system font picker for workbench.fontFamily.
func (w *Workbench) uiFontFamilySelect(c *ui.Context, p *theme.Palette, k settings.KeyInfo) {
	cur := strings.TrimSpace(w.set.WorkbenchFontFamily)
	display := cur
	if display == "" {
		display = locales.SettingUIFontDefault()
	}
	b := ui.ButtonBase(c).Width(theme.SettingControl).Height(theme.ButtonHeight).Padding(0, theme.Space10).
		Gap(theme.Space6).Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).
		Label(settingName(k.Key)).Cursor(ui.CursorPointer)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover.Over(p.Elev))
	}
	b.Children(func() {
		ui.Icon(c, icons.FontFamily).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
		ui.Text(c, display).FontSize(theme.FontUI).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
	})
	w.popupMenu(c, p, b, popupMenuOptions{
		ID:        w.settingsMenuID("settings-ui-font-family"),
		At:        ui.AnchorBottomEnd,
		Self:      ui.AnchorTopEnd,
		MarginTop: theme.Space4,
		MinWidth:  theme.FontPickerWidth,
		MaxWidth:  theme.MenuMaxWidth,
		MaxHeight: theme.FontPickerMax,
		OnClose:   func() { w.page.uiFontSearch = "" },
	}, func() []menuEntry {
		return buildUIFontMenuEntries(&w.page.uiFontSearch, cur, w.fonts, w.fontsLoaded, w.setWorkbenchFontFamily)
	})
}

// groupFontFamilies partitions installed fonts into sorted, deduplicated
// monospaced and non-monospaced slices, omitting exclude (case-insensitively).
func groupFontFamilies(families []ui.FontFamily, exclude string) (mono, other []ui.FontFamily) {
	seen := make(map[string]bool, len(families))
	exLower := strings.ToLower(strings.TrimSpace(exclude))
	for _, f := range families {
		name := strings.TrimSpace(f.Name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if key == exLower || seen[key] {
			continue
		}
		seen[key] = true
		f.Name = name
		if f.Monospaced {
			mono = append(mono, f)
		} else {
			other = append(other, f)
		}
	}
	cmpName := func(a, b ui.FontFamily) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	}
	slices.SortFunc(mono, cmpName)
	slices.SortFunc(other, cmpName)
	return mono, other
}

// buildFontMenuEntries builds the searchable menu entries for the editor font picker.
func buildFontMenuEntries(search *string, current string, families []ui.FontFamily, loaded bool, onSelect func(string)) []menuEntry {
	entries := []menuEntry{
		{Search: search, Label: locales.SettingFontSearchPlaceholder()},
		{
			Icon:    icons.FontFamily,
			Label:   locales.SettingFontDefault(),
			Checked: current == "",
			Do:      func() { onSelect("") },
		},
	}
	if !loaded {
		entries = append(entries, menuEntry{Sep: true}, menuEntry{
			Label:    locales.SettingFontLoading(),
			Disabled: true,
		})
		return entries
	}
	mono, other := groupFontFamilies(families, fonts.Family)
	foundCurrent := current == "" || strings.EqualFold(current, fonts.Family)
	if len(mono) > 0 {
		entries = append(entries, menuEntry{Sep: true}, menuEntry{
			Header: true,
			Label:  locales.SettingFontMonospaced(),
		})
		for _, f := range mono {
			name := f.Name
			if name == current {
				foundCurrent = true
			}
			entries = append(entries, menuEntry{
				Icon:    icons.FontFamily,
				Label:   name,
				Checked: name == current,
				Do:      func() { onSelect(name) },
			})
		}
	}
	if len(other) > 0 {
		entries = append(entries, menuEntry{Sep: true}, menuEntry{
			Header: true,
			Label:  locales.SettingFontOther(),
		})
		for _, f := range other {
			name := f.Name
			if name == current {
				foundCurrent = true
			}
			entries = append(entries, menuEntry{
				Label:   name,
				Checked: name == current,
				Do:      func() { onSelect(name) },
			})
		}
	}
	if !foundCurrent && current != "" {
		name := current
		entries = append(entries, menuEntry{Sep: true}, menuEntry{
			Icon:    icons.FontFamily,
			Label:   name,
			Checked: true,
			Do:      func() { onSelect(name) },
		})
	}
	return entries
}

// buildUIFontMenuEntries builds the searchable menu entries for the interface
// font picker, placing proportional system fonts before monospaced fonts.
func buildUIFontMenuEntries(search *string, current string, families []ui.FontFamily, loaded bool, onSelect func(string)) []menuEntry {
	entries := []menuEntry{
		{Search: search, Label: locales.SettingFontSearchPlaceholder()},
		{
			Icon:    icons.FontFamily,
			Label:   locales.SettingUIFontDefault(),
			Checked: current == "",
			Do:      func() { onSelect("") },
		},
	}
	if !loaded {
		entries = append(entries, menuEntry{Sep: true}, menuEntry{
			Label:    locales.SettingFontLoading(),
			Disabled: true,
		})
		return entries
	}
	mono, other := groupFontFamilies(families, "")
	foundCurrent := current == ""
	if len(other) > 0 {
		entries = append(entries, menuEntry{Sep: true}, menuEntry{
			Header: true,
			Label:  locales.SettingFontStandard(),
		})
		for _, f := range other {
			name := f.Name
			if name == current {
				foundCurrent = true
			}
			entries = append(entries, menuEntry{
				Label:   name,
				Checked: name == current,
				Do:      func() { onSelect(name) },
			})
		}
	}
	if len(mono) > 0 {
		entries = append(entries, menuEntry{Sep: true}, menuEntry{
			Header: true,
			Label:  locales.SettingFontMonospaced(),
		})
		for _, f := range mono {
			name := f.Name
			if name == current {
				foundCurrent = true
			}
			entries = append(entries, menuEntry{
				Icon:    icons.FontFamily,
				Label:   name,
				Checked: name == current,
				Do:      func() { onSelect(name) },
			})
		}
	}
	if !foundCurrent && current != "" {
		name := current
		entries = append(entries, menuEntry{Sep: true}, menuEntry{
			Icon:    icons.FontFamily,
			Label:   name,
			Checked: true,
			Do:      func() { onSelect(name) },
		})
	}
	return entries
}

// enumSelect chooses a setting among many values.
func enumSelect(c *ui.Context, p *theme.Palette, k settings.KeyInfo, value *string, disabled bool) ui.Element {
	return selectControl(c, p, settingName(k.Key), value, k.Enum, func(choice string) string {
		return enumLabel(k.Key, choice)
	}, disabled)
}

func selectControl(c *ui.Context, p *theme.Palette, label string, value *string, choices []string, display func(string) string, disabled bool) ui.Element {
	return selectControlWidth(c, p, theme.SettingControl, label, value, choices, display, disabled)
}

func selectControlWidth(c *ui.Context, p *theme.Palette, width float32, label string, value *string, choices []string, display func(string) string, disabled bool) ui.Element {
	sel := ui.SelectBase(c, value)
	sel.Trigger.Width(width).Height(theme.ButtonHeight).Padding(0, theme.Space10).Gap(theme.Space6).
		Radius(theme.RadiusM).Background(p.Elev).Border(theme.Hairline, p.Line).Label(label)
	setButtonDisabled(sel.Trigger, disabled)
	if disabled {
		sel.SetOpen(false)
	} else if sel.Trigger.Hovered() {
		sel.Trigger.Background(p.Hover.Over(p.Elev))
	}
	sel.Trigger.Children(func() {
		ui.Text(c, display(*value)).FontSize(theme.FontUI).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
		ui.Icon(c, icons.ChevronDown).FontSize(theme.IconSmall).TextColor(p.Text3)
	})
	sel.Popup(func(panel ui.Element) {
		theme.ShadowPopover.On(panel, p).Width(width).Margin(theme.Space4, 0, 0, 0).
			Padding(theme.Space4).Radius(theme.RadiusL).Background(p.Elev).Border(theme.Hairline, p.Line)
		for _, v := range choices {
			item := sel.Item(v).Height(theme.OmniRowHeight).Padding(0, theme.Space10).Radius(theme.RadiusS).
				Cursor(ui.CursorPointer)
			color := p.Text
			if item.Highlighted() {
				item.Background(p.Hover)
			}
			if v == *value {
				item.Background(p.Select)
				color = p.AccentText
			}
			item.Children(func() { ui.Text(c, display(v)).FontSize(theme.FontUI).TextColor(color) })
		}
	})
	return sel.Trigger
}

// numberControl is the input of a number setting, between lo and hi.
func (w *Workbench) numberControl(c *ui.Context, k settings.KeyInfo, lo, hi, step float64) {
	w.numberControlStyled(c, k, lo, hi, step, theme.SettingControl, false)
}

func (w *Workbench) numberControlStyled(c *ui.Context, k settings.KeyInfo, lo, hi, step float64, width float32, disabled bool) {
	pg := &w.page
	cur := numberSetting(&w.set, k.Key)
	v := pg.nums[k.Key]
	if v == nil {
		v = new(float64)
		pg.nums[k.Key] = v
	}
	if seen, ok := pg.seen[k.Key]; !ok || seen != cur {
		*v, pg.seen[k.Key] = cur, cur
	}
	in := ui.NumberInput(c, v, lo, hi, step).Width(width).Label(settingName(k.Key))
	if disabled {
		in.Disabled(true).Cursor(ui.CursorDefault)
	}
	if !disabled && *v != cur {
		setNumberSetting(&w.set, k.Key, *v)
		pg.seen[k.Key] = numberSetting(&w.set, k.Key)
	}
}

// boolSetting, stringSetting and listSetting are the fields of the
// settings of a key of their kind, nil for a key of another kind.
func boolSetting(s *settings.Settings, key string) *bool {
	switch key {
	case "workbench.tabsWrap":
		return &s.WorkbenchTabsWrap
	case "workbench.enablePreview":
		return &s.WorkbenchEnablePreview
	case "editor.insertSpaces":
		return &s.EditorInsertSpaces
	case "editor.detectIndentation":
		return &s.EditorDetectIndent
	case "editor.wordWrap":
		return &s.EditorWordWrap
	case "editor.lineNumbers":
		return &s.EditorLineNumbers
	case "editor.indentGuides":
		return &s.EditorIndentGuides
	case "editor.scrollPastEnd":
		return &s.EditorScrollPastEnd
	case "editor.minimap":
		return &s.EditorMinimap
	case "editor.semanticHighlighting":
		return &s.EditorSemanticTokens
	case "editor.vimMode":
		return &s.EditorVimMode
	case "editor.diffOverview":
		return &s.EditorDiffOverview
	case "editor.mouseWheelZoom":
		return &s.EditorMouseWheelZoom
	case "editor.formatOnSave":
		return &s.EditorFormatOnSave
	case "editor.builtinSnippets":
		return &s.EditorBuiltinSnippets
	case "markdown.openOutlineByDefault":
		return &s.MarkdownOpenOutline
	case "files.trimTrailingWhitespace":
		return &s.FilesTrimTrailing
	case "files.insertFinalNewline":
		return &s.FilesFinalNewline
	case "search.useIgnoreFiles":
		return &s.SearchUseIgnore
	case "git.autofetch":
		return &s.GitAutoFetch
	case "git.autoStash":
		return &s.GitAutoStash
	case "git.detectSubmodules":
		return &s.GitDetectSubmodules
	case "git.syncBranchOperations":
		return &s.GitSyncBranchOperations
	case "git.confirmForcePush":
		return &s.GitConfirmForcePush
	case "git.signoff":
		return &s.GitSignoff
	case "git.commitSign":
		return &s.GitCommitSign
	case "git.commitMessageIncludeHistory":
		return &s.GitCommitMessageIncludeHistory
	case "git.blameInline":
		return &s.GitBlameInline
	case "git.stageCheckboxes":
		return &s.GitStageCheckboxes
	case "lsp.enabled":
		return &s.LSPEnabled
	case "ai.enabled":
		return &s.AIEnabled
	case "ai.includeEditorContext":
		return &s.AIIncludeEditorContext
	case "update.autoCheck":
		return &s.UpdateAutoCheck
	}
	return nil
}

func stringSetting(s *settings.Settings, key string) *string {
	switch key {
	case "workbench.keymap":
		return &s.WorkbenchKeymap
	case "workbench.fileIconTheme":
		return &s.FileIconTheme
	case "workbench.background.fit":
		return &s.BackgroundFit
	case "workbench.railIconSize":
		return &s.WorkbenchRailIconSize
	case "workbench.leftPanelStartup":
		return &s.WorkbenchLeftPanelStartup
	case "workbench.recentProjectWindow":
		return &s.WorkbenchRecentProjectWindow
	case "workbench.fontFamily":
		return &s.WorkbenchFontFamily
	case "editor.fontFamily":
		return &s.EditorFontFamily
	case "editor.selectionMode":
		return &s.EditorSelectionMode
	case "editor.renderWhitespace":
		return &s.EditorRenderWhitespace
	case "editor.cursorShape":
		return &s.EditorCursorShape
	case "markdown.openMode":
		return &s.MarkdownOpenMode
	case "markdown.previewWidthMode":
		return &s.MarkdownPreviewWidthMode
	case "markdown.remoteImages":
		return &s.MarkdownRemoteImages
	case "files.encoding":
		return &s.FilesEncoding
	case "files.eol":
		return &s.FilesEOL
	case "files.autoSave":
		return &s.FilesAutoSave
	case "git.path":
		return &s.GitPath
	case "git.updateMethod":
		return &s.GitUpdateMethod
	case "git.submoduleUpdate":
		return &s.GitSubmoduleUpdate
	case "terminal.shell":
		return &s.TerminalShell
	case "python.runWorkingDirectory":
		return &s.PythonRunWorkingDir
	case "update.checkInterval":
		return &s.UpdateCheckInterval
	case "ai.panelSide":
		return &s.AIPanelSide
	case "remote.ssh.path":
		return &s.RemoteSSHPath
	case "remote.ssh.configFile":
		return &s.RemoteSSHConfigFile
	case "remote.ssh.serverInstallMode":
		return &s.RemoteSSHServerInstallMode
	case "remote.ssh.serverDownloadURL":
		return &s.RemoteSSHServerDownloadURL
	}
	return nil
}

func listSetting(s *settings.Settings, key string) *[]string {
	switch key {
	case "files.exclude":
		return &s.FilesExclude
	case "search.exclude":
		return &s.SearchExclude
	case "git.ignoredRepositories":
		return &s.GitIgnoredRepositories
	}
	return nil
}

// numberRange is the bounds and step of a number setting, as the
// settings check them.
func numberRange(key string) (lo, hi, step float64, ok bool) {
	switch key {
	case "workbench.zoom":
		return settings.MinWorkbenchZoom, settings.MaxWorkbenchZoom, settings.WorkbenchZoomStep, true
	case "editor.fontSize", "terminal.fontSize":
		return 8, 40, 1, true
	case "editor.tabSize":
		return 1, 16, 1, true
	case "markdown.previewWidth":
		return settings.MinMarkdownPreviewWidth, settings.MaxMarkdownPreviewWidth, settings.StepMarkdownPreviewWidth, true
	case "files.autoSaveDelay":
		return 100, 60000, 100, true
	case "git.autofetchPeriod":
		return settings.MinGitAutoFetchPeriod, float64(settings.MaxGitAutoFetchPeriod), 1, true
	case "git.repositoryScanMaxDepth":
		return settings.MinGitRepositoryScanMaxDepth, settings.MaxGitRepositoryScanMaxDepth, 1, true
	case "remote.ssh.connectTimeout":
		return settings.MinRemoteSSHConnectTimeout, settings.MaxRemoteSSHConnectTimeout, 1, true
	case "remote.ssh.keepAliveInterval":
		return settings.MinRemoteSSHKeepAliveInterval, settings.MaxRemoteSSHKeepAliveInterval, 1, true
	case "remote.ssh.daemonIdleTimeout":
		return settings.MinRemoteSSHDaemonIdleTimeout, settings.MaxRemoteSSHDaemonIdleTimeout, 1, true
	}
	return 0, 0, 0, false
}

func numberSetting(s *settings.Settings, key string) float64 {
	switch key {
	case "workbench.zoom":
		return float64(settings.ClampWorkbenchZoom(s.WorkbenchZoom))
	case "editor.fontSize":
		return float64(s.EditorFontSize)
	case "terminal.fontSize":
		return float64(s.TerminalFontSize)
	case "editor.tabSize":
		return float64(s.EditorTabSize)
	case "editor.wordWrapColumn":
		return float64(s.EditorWordWrapColumn)
	case "markdown.previewWidth":
		return float64(clampMarkdownPreviewWidth(s.MarkdownPreviewWidth))
	case "files.autoSaveDelay":
		return float64(s.FilesAutoSaveDelay)
	case "git.autofetchPeriod":
		return float64(s.GitAutoFetchPeriod)
	case "git.repositoryScanMaxDepth":
		return float64(s.GitRepositoryScanMaxDepth)
	case "remote.ssh.connectTimeout":
		return float64(s.RemoteSSHConnectTimeout)
	case "remote.ssh.keepAliveInterval":
		return float64(s.RemoteSSHKeepAliveInterval)
	case "remote.ssh.daemonIdleTimeout":
		return float64(s.RemoteSSHDaemonIdleTimeout)
	}
	return 0
}

func setNumberSetting(s *settings.Settings, key string, v float64) {
	switch key {
	case "workbench.zoom":
		s.WorkbenchZoom = settings.ClampWorkbenchZoom(int(v))
	case "editor.fontSize":
		s.EditorFontSize = float32(v)
	case "terminal.fontSize":
		s.TerminalFontSize = float32(v)
	case "editor.tabSize":
		s.EditorTabSize = int(v)
	case "editor.wordWrapColumn":
		s.EditorWordWrapColumn = int(v)
	case "markdown.previewWidth":
		s.MarkdownPreviewWidth = clampMarkdownPreviewWidth(int(v))
	case "files.autoSaveDelay":
		s.FilesAutoSaveDelay = int(v)
	case "git.autofetchPeriod":
		s.GitAutoFetchPeriod = int(v)
	case "git.repositoryScanMaxDepth":
		s.GitRepositoryScanMaxDepth = int(v)
	case "remote.ssh.connectTimeout":
		s.RemoteSSHConnectTimeout = int(v)
	case "remote.ssh.keepAliveInterval":
		s.RemoteSSHKeepAliveInterval = int(v)
	case "remote.ssh.daemonIdleTimeout":
		s.RemoteSSHDaemonIdleTimeout = int(v)
	}
}

func (w *Workbench) keyActionMatches(action string, matches func(...string) bool) bool {
	if matches(action, actionName(action), categoryName(catKeys)) {
		return true
	}
	for _, chord := range w.keys.KeysFor(action) {
		if matches(keymap.Format(chord, w.goos), keymap.FormatConfig(chord, w.goos)) {
			return true
		}
	}
	return false
}

// keybindingsSection lists the actions of the keymap: their keys, whether
// the user's keybindings.json gives them, and those sharing keys with
// another. Clicking a row opens the shortcut recorder to edit keybindings.json.
func (w *Workbench) keybindingsSection(c *ui.Context, p *theme.Palette, actions []string) {
	defaults := map[string][]string{}
	for _, b := range keymap.PresetDefaults(keymap.Preset(w.set.WorkbenchKeymap), w.goos) {
		if chord, err := keymap.Parse(b.Keys, w.goos); err == nil && len(chord) > 0 {
			defaults[b.Action] = append(defaults[b.Action], keymap.Format(chord, w.goos))
		}
	}
	conflicts := map[string][]string{}
	for _, group := range w.keys.Conflicts() {
		for _, b := range group {
			for _, o := range group {
				if o.Action != b.Action && !slices.Contains(conflicts[b.Action], o.Action) {
					conflicts[b.Action] = append(conflicts[b.Action], o.Action)
				}
			}
		}
	}
	disabled := w.opts.UserData == "" || w.keymapProfiles.busy
	ui.Row(c).Gap(theme.Space12).Padding(theme.Space4, 0, theme.Space12, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, locales.SettingsKeysHint()).FontSize(theme.FontSmall).TextColor(p.Text2).Grow(1).MinWidth(0)
		setButtonDisabled(textButton(c.Key("open-keybindings"), p, locales.ActionOpenKeybindingsJSON(), buttonNormal),
			w.opts.UserData == "").OnClick(w.openKeybindings)
	})
	for _, action := range actions {
		a := action
		name := actionName(a)
		var keys []string
		for _, chord := range w.keys.KeysFor(a) {
			keys = append(keys, keymap.Format(chord, w.goos))
		}
		isCustom := !slices.Equal(keys, defaults[a])
		source := locales.KeySourceDefault()
		if isCustom {
			source = locales.KeySourceUser()
		}

		rowBox := ui.Row(c.Key("key-"+a)).Height(theme.OmniRowHeight).AlignItems(ui.Stretch).
			BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line)
		if !disabled {
			rowBox.Cursor(ui.CursorPointer)
		} else {
			rowBox.Cursor(ui.CursorDefault)
		}
		rowBox.Children(func() {
			rowBtn := ui.ButtonBase(c.Key("key-row-"+a)).Grow(1).MinWidth(0).Justify(ui.Start).
				AlignItems(ui.Center).Gap(theme.Space12).Padding(0, theme.Space6, 0, theme.Space4).
				Background(ui.Transparent).Role(ui.RoleButton).Label(locales.KeyEditAction(name))
			setButtonDisabled(rowBtn, disabled).DimDisabled(false)
			rowBtn.Children(func() {
				ui.Text(c, name).FontSize(theme.FontUI).TextColor(p.Text).Width(theme.KeyActionWidth).
					Shrink(1).MinWidth(0).SingleLine()
				ui.Row(c).Grow(1).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
					if len(keys) == 0 {
						ui.Text(c, locales.KeyNone()).FontSize(theme.FontSmall).TextColor(p.Text3)
					}
					for _, k := range keys {
						kbd(c, p, k)
					}
					if others := conflicts[a]; len(others) > 0 {
						names := make([]string, len(others))
						for i, o := range others {
							names[i] = actionName(o)
						}
						msg := locales.KeyConflict(strings.Join(names, locales.ListSeparator()))
						ui.Row(c).Gap(theme.Space3).Label(msg).Tooltip(msg).Children(func() {
							ui.Icon(c, icons.Warning).FontSize(theme.IconSmall).TextColor(p.Warning)
							ui.Text(c, locales.KeyConflictShort()).FontSize(theme.FontCaption).TextColor(p.Warning)
						})
					}
				})
				color := p.Text3
				if isCustom {
					color = p.AccentText
				}
				ui.Text(c, source).FontSize(theme.FontCaption).TextColor(color).SingleLine().Shrink(0)
			})
			rowBtn.OnClick(func() { w.openKeyRecorder(a) })

			var resetBtn, editBtn ui.Element
			controls := ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(theme.Space2).
				Padding(0, theme.Space4, 0, 0)
			controls.Children(func() {
				if isCustom {
					resetBtn = IconButton{
						Icon:     icons.Discard,
						Label:    locales.KeyResetAction(name),
						Size:     Compact,
						Disabled: disabled,
					}.Build(c.Key("key-reset-" + a))
					resetBtn.OnClick(func() { w.restoreActionShortcut(a) })
				}
				editBtn = IconButton{
					Icon:     icons.Edit,
					Label:    locales.KeyEditAction(name),
					Size:     Compact,
					Disabled: disabled,
				}.Build(c.Key("key-edit-" + a))
				editBtn.OnClick(func() { w.openKeyRecorder(a) })
			})

			hovered := !disabled && (rowBox.Hovered() || controls.Hovered() || rowBtn.Hovered() || rowBtn.Pressed() ||
				editBtn.Hovered() || editBtn.Pressed() ||
				(resetBtn.Valid() && (resetBtn.Hovered() || resetBtn.Pressed())))
			if hovered {
				rowBox.Background(p.Hover)
			}
		})
	}
}
