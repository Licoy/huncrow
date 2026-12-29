package app

import (
	"log/slog"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

const settingsFile = "settings.json"

// SettingsPath returns the path of the settings file in the user data directory.
func SettingsPath(userData string) string { return filepath.Join(userData, settingsFile) }

func (w *Workbench) settingsPath() string { return SettingsPath(w.opts.UserData) }

// modeOf returns the appearance a theme setting asks for.
func modeOf(t settings.Theme) theme.Mode {
	switch t {
	case settings.ThemeLight:
		return theme.ModeLight
	case settings.ThemeDark:
		return theme.ModeDark
	}
	return theme.ModeSystem
}

// themeSetting returns the theme setting of an appearance.
func themeSetting(m theme.Mode) settings.Theme {
	switch m {
	case theme.ModeLight:
		return settings.ThemeLight
	case theme.ModeDark:
		return settings.ThemeDark
	}
	return settings.ThemeSystem
}

// railSizeOf returns the left activity rail size preset a setting asks for.
func railSizeOf(v string) theme.RailSize {
	switch v {
	case settings.RailIconSizeMedium:
		return theme.RailMedium
	case settings.RailIconSizeLarge:
		return theme.RailLarge
	}
	return theme.RailSmall
}

func (w *Workbench) railSize() theme.RailSize {
	return railSizeOf(w.set.WorkbenchRailIconSize)
}

func (w *Workbench) railMetrics() theme.RailMetrics {
	return theme.RailMetricsFor(w.railSize())
}

// initialLeftOpenFor reports whether a new window or workspace without a saved
// session starts with the left panel open under mode.
func initialLeftOpenFor(mode string) bool {
	return mode != settings.LeftPanelStartupClosed
}

// restoredLeftOpenFor resolves the left panel visibility when restoring a
// saved workspace session under mode.
func restoredLeftOpenFor(mode string, saved bool) bool {
	switch mode {
	case settings.LeftPanelStartupOpen:
		return true
	case settings.LeftPanelStartupClosed:
		return false
	default:
		return saved
	}
}

func (w *Workbench) initialLeftOpen() bool {
	return initialLeftOpenFor(w.set.WorkbenchLeftPanelStartup)
}

func (w *Workbench) restoredLeftOpen(saved bool) bool {
	return restoredLeftOpenFor(w.set.WorkbenchLeftPanelStartup, saved)
}

// setLocale shows the app in the language of tag, which the user wrote in
// settings.json: a tag MyGo knows no language of changes nothing.
func setLocale(tag string) {
	if mygo.App.IsReady() && mygo.App.ChosenLocale() == i18n.Normalize(tag) {
		return
	}
	defer func() { _ = recover() }()
	mygo.App.SetLocale(tag)
}

// cloneSettings is a copy of s sharing none of its lists and maps.
func cloneSettings(s settings.Settings) settings.Settings {
	return s.Clone()
}

// commitSettings applies the changes made to w.set since the settings
// were applied last, as the settings page or a command changes them, and
// writes them to settings.json.
func (w *Workbench) commitSettings() {
	if reflect.DeepEqual(w.set, w.applied) {
		return
	}
	old := w.applied
	w.applied = cloneSettings(w.set)
	w.settingsChanged(old, w.set)
	w.saveSettings()
}

type settingsWriteOp struct {
	run  func(path string) error
	done func(err error)
}

// saveSettings writes the settings to settings.json in the background, one
// write at a time: a change made during a write is written after it.
func (w *Workbench) saveSettings() {
	if w.opts.UserData == "" {
		return
	}
	if w.settingsSaving {
		w.settingsResave = true
		return
	}
	s := cloneSettings(w.set)
	w.runSettingsWriteOp(settingsWriteOp{
		run: func(path string) error {
			return settings.Save(path, s)
		},
	})
}

func (w *Workbench) enqueueSettingsWrite(fn func(path string) error) {
	w.enqueueSettingsWriteOp(settingsWriteOp{run: fn})
}

func (w *Workbench) enqueueSettingsWriteOp(op settingsWriteOp) {
	if w.opts.UserData == "" {
		return
	}
	if w.settingsSaving {
		w.settingsWrites = append(w.settingsWrites, op)
		return
	}
	w.runSettingsWriteOp(op)
}

func (w *Workbench) runSettingsWriteOp(op settingsWriteOp) {
	w.settingsSaving = true
	path := w.settingsPath()
	w.settingsJobs.Add(1)
	go func() {
		var err error
		func() {
			defer w.settingsJobs.Done()
			err = op.run(path)
		}()
		w.update(func() {
			w.settingsSaving = false
			if op.done != nil {
				if !w.shutDown {
					if err == nil {
						w.watchSettings()
					}
					op.done(err)
				}
			} else if err != nil && !w.shutDown {
				w.toast(locales.SettingsSaveFailed())
			} else if !w.shutDown {
				// The first save may have made the directory to watch.
				w.watchSettings()
			}
			if len(w.settingsWrites) > 0 {
				next := w.settingsWrites[0]
				w.settingsWrites = w.settingsWrites[1:]
				w.runSettingsWriteOp(next)
				return
			}
			if w.settingsResave {
				w.settingsResave = false
				w.saveSettings()
				if w.settingsSaving {
					return
				}
			}
			if w.settingsReloadPending && !w.shutDown {
				w.settingsReloadPending = false
				afters := w.settingsReloadAfter
				w.settingsReloadAfter = nil
				if len(afters) == 0 {
					w.reloadSettings()
				} else {
					w.reloadSettingsAfter(func() {
						for _, fn := range afters {
							fn()
						}
					})
				}
			}
		})
	}()
}

// flushSettingsWrites waits for any in-flight settings I/O and synchronously
// drains queued writes during shutdown so no background file operations outlive
// Workbench.shutdown.
func (w *Workbench) flushSettingsWrites() {
	w.settingsGen++
	w.settingsJobs.Wait()
	if w.opts.UserData == "" {
		w.settingsWrites = nil
		w.settingsResave = false
		return
	}
	path := w.settingsPath()
	for len(w.settingsWrites) > 0 {
		op := w.settingsWrites[0]
		w.settingsWrites = w.settingsWrites[1:]
		if err := op.run(path); err != nil {
			slog.Error("flush settings write on shutdown", "error", err)
		}
	}
	if w.settingsResave {
		w.settingsResave = false
		if err := settings.Save(path, cloneSettings(w.set)); err != nil {
			slog.Error("flush settings save on shutdown", "error", err)
		}
	}
}

func (w *Workbench) saveAIAgent(id string, agent settings.AIAgent) {
	if isAIAgentPresetID(id) && aiEmptyAgentEntry(agent) && len(agent.Options) == 0 {
		w.removeAIAgent(id)
		return
	}
	old := w.applied
	if w.set.AIAgents == nil {
		w.set.AIAgents = make(map[string]settings.AIAgent)
	}
	w.set.AIAgents[id] = agent.Clone()
	w.applied = cloneSettings(w.set)
	w.aiAgents.clearTest(id)
	w.settingsChanged(old, w.set)
	copied := agent.Clone()
	w.enqueueSettingsWrite(func(path string) error {
		return settings.SaveAIAgent(path, id, copied)
	})
}

// saveAIAgentOption saves an ACP session config choice as the default for
// the agent's new chats.
func (w *Workbench) saveAIAgentOption(id, optionID, value string) {
	entry, exists := w.set.AIAgents[id]
	if optionID == "" || value == "" || !exists && !isAIAgentPresetID(id) || entry.Options[optionID] == value {
		return
	}
	entry = entry.Clone()
	if entry.Options == nil {
		entry.Options = make(map[string]string)
	}
	entry.Options[optionID] = value
	old := w.applied
	if w.set.AIAgents == nil {
		w.set.AIAgents = make(map[string]settings.AIAgent)
	}
	w.set.AIAgents[id] = entry
	w.applied = cloneSettings(w.set)
	w.settingsChanged(old, w.set)
	copied := entry.Clone()
	w.enqueueSettingsWrite(func(path string) error {
		return settings.SaveAIAgent(path, id, copied)
	})
}

// resetAIAgent restores a preset's launch settings, keeping its chat option defaults.
func (w *Workbench) resetAIAgent(id string) {
	w.saveAIAgent(id, settings.AIAgent{Options: w.set.AIAgents[id].Clone().Options})
}

func (w *Workbench) removeAIAgent(id string) {
	old := w.applied
	delete(w.set.AIAgents, id)
	w.applied = cloneSettings(w.set)
	w.aiAgents.clearTest(id)
	w.settingsChanged(old, w.set)
	w.enqueueSettingsWrite(func(path string) error {
		return settings.RemoveAIAgent(path, id)
	})
}

func (w *Workbench) saveAIDefaultAgent(id string) {
	old := w.applied
	w.set.AIDefaultAgent = id
	w.applied = cloneSettings(w.set)
	w.settingsChanged(old, w.set)
	w.enqueueSettingsWrite(func(path string) error {
		return settings.SaveAIDefaultAgent(path, id)
	})
}

// watchSettings follows settings.json, keybindings.json, and top-level
// creation/removal/replacement of the snippets directory non-recursively. It
// does nothing while the directory is watched already, or is not there yet.
func (w *Workbench) watchSettings() {
	if w.opts.UserData == "" || w.watchingSettings || w.shutDown || w.opts.Watcher == nil {
		return
	}
	w.watchingSettings = true
	w.startDirWatch(dirWatchSpec{
		slot:      &w.snippets.userRootWatch,
		parentCtx: w.ctx,
		dir:       w.opts.UserData,
		ignore:    watchUserDataRootIgnored,
		onReady: func() {
			w.onUserDataRootWatchReady()
			// Writes before the watcher is ready do not produce an event.
			if w.opts.Proxy != nil {
				w.reloadSettings()
			}
		},
		onBatch: func(events []workspace.WatchEvent) func() {
			var settingsChanged, keybindingsChanged bool
			for _, ev := range events {
				if watchEventMatchesFile(ev, settingsFile) {
					settingsChanged = true
				}
				if watchEventMatchesFile(ev, keybindingsFile) {
					keybindingsChanged = true
				}
			}
			snipAction, snipReload := classifyChildWatchBatch("snippets", events)
			if !settingsChanged && !keybindingsChanged && snipAction == dirChildNone && !snipReload {
				return nil
			}
			return func() {
				if settingsChanged {
					w.reloadSettings()
				}
				if keybindingsChanged {
					w.reloadKeybindings()
				}
				if snipAction != dirChildNone || snipReload {
					w.handleUserSnippetsRootEvent(snipAction, snipReload)
				}
			}
		},
		onStop: func() {
			w.watchingSettings = false
		},
	})
}

func (w *Workbench) watchProxy() {
	if w.opts.Proxy == nil {
		return
	}
	w.stopProxy = w.opts.Proxy.OnChange(func(snapshot netproxy.Snapshot) {
		w.updateLive(func() {
			w.onProxySnapshot(snapshot)
		})
	})
}

// reloadSettings loads settings.json again in the background and applies
// it, unless a later load overtook it.
func (w *Workbench) reloadSettings() {
	if !w.vscode.running {
		w.reloadSettingsAfter(nil)
	}
}

func (w *Workbench) reloadSettingsAfter(after func()) {
	if w.shutDown {
		return
	}
	w.settingsGen++
	if w.settingsSaving {
		w.settingsReloadPending = true
		if after != nil {
			w.settingsReloadAfter = append(w.settingsReloadAfter, after)
		}
		return
	}
	gen := w.settingsGen
	path, ctx, proxy := w.settingsPath(), w.ctx, w.opts.Proxy
	w.settingsJobs.Add(1)
	go func() {
		var (
			s        settings.Settings
			warnings []settings.Warning
			err      error
			proxyErr error
		)
		func() {
			defer w.settingsJobs.Done()
			s, warnings, err = settings.Load(path)
			if proxy != nil {
				proxyErr = proxy.Reload(ctx)
			}
		}()
		w.update(func() {
			// A write of the settings changes the file again as it ends,
			// which loads it again.
			if gen != w.settingsGen || w.shutDown {
				return
			}
			if w.settingsSaving {
				w.settingsReloadPending = true
				if after != nil {
					w.settingsReloadAfter = append(w.settingsReloadAfter, after)
				}
				return
			}
			if after != nil {
				defer after()
			}
			if err != nil {
				w.toast(locales.SettingsInvalid())
				return
			}
			if len(warnings) > 0 || proxyErr != nil {
				w.toast(locales.SettingsInvalid())
			}
			w.applySettings(s)
		})
	}()
}

// applySettings makes s, which settings.json gives, the settings.
func (w *Workbench) applySettings(s settings.Settings) {
	// The service publishes the effective proxy independently of disk reads.
	if w.opts.Proxy != nil {
		s.Proxy = w.set.Proxy
	}
	old := w.applied
	w.set, w.applied = s, cloneSettings(s)
	w.settingsChanged(old, s)
}

// settingsChanged follows the settings changing from old to s: the
// appearance, the language, the editors' options, which the editors read
// as they build, Git, automatic updates, and the files the tree, the index and search hide,
// which open the folder again.
func (w *Workbench) settingsChanged(old, s settings.Settings) {
	if !slices.Equal(s.EditorVimMappings, old.EditorVimMappings) {
		for _, tab := range w.tabs {
			if v := tab.vim; v != nil {
				v.flushVimInsert()
				v.session.CancelPending()
			}
		}
	}
	if s.EditorVimMode != old.EditorVimMode {
		w.resetVimViews()
		w.vim = vimWindow{}
		w.pending = nil
		if s.EditorVimMode {
			w.configureVimInput(w.activeTab())
			for gi := range w.editorHandles {
				w.configureVimInput(w.activeTabIn(gi))
			}
		}
		if w.win != nil {
			w.win.Invalidate()
		}
	} else if s.EditorVimMode && editorSelectionModeIsColumn(s.EditorSelectionMode) != editorSelectionModeIsColumn(old.EditorSelectionMode) {
		w.resetVimViews()
		w.pending = nil
	}
	if !s.WorkbenchEnablePreview {
		w.endPreviewTabs()
	}
	themeDirty := false
	if m := modeOf(s.Theme); m != w.mode {
		w.mode = m
		themeDirty = true
	}
	if s.ColorTheme != old.ColorTheme || !maps.Equal(s.ColorCustomizations, old.ColorCustomizations) {
		themeDirty = true
	}
	if themeDirty {
		w.invalidateThemeCache()
		w.syncThemeSource()
		// The frame building now reads the system's appearance before the
		// app's switches to the new source: build again once it has.
		if w.win != nil {
			w.win.Invalidate()
		}
	}
	if backgroundOf(s) != backgroundOf(old) {
		w.syncBackdropMaterial()
		if w.win != nil {
			w.win.Invalidate()
		}
	}
	if (s.WorkbenchRailIconSize != old.WorkbenchRailIconSize || s.FileIconTheme != old.FileIconTheme) && w.win != nil {
		w.win.Invalidate()
	}
	if (s.WorkbenchZoom != old.WorkbenchZoom || s.WorkbenchFontFamily != old.WorkbenchFontFamily) && w.win != nil {
		w.win.Invalidate()
	}
	if s.MarkdownPreviewWidthMode != old.MarkdownPreviewWidthMode || s.MarkdownPreviewWidth != old.MarkdownPreviewWidth {
		w.mdWidthVer++
		if w.win != nil {
			w.win.Invalidate()
		}
	}
	if s.MarkdownRemoteImages != old.MarkdownRemoteImages {
		w.onMarkdownImagePolicyChanged()
	}
	if s.GitBlameInline != old.GitBlameInline {
		for _, t := range w.tabs {
			t.setBlameInlay(nil)
		}
		if w.win != nil {
			w.win.Invalidate()
		}
	}
	if s.Locale != old.Locale {
		setLocale(s.Locale)
	}
	if s.WorkbenchKeymap != old.WorkbenchKeymap {
		w.rebuildKeymap()
		w.recomputeKeymapProfileState()
	}
	if s.EditorWordWrap != old.EditorWordWrap {
		w.wrap = s.EditorWordWrap
	}
	if s.EditorBuiltinSnippets != old.EditorBuiltinSnippets {
		w.snippets.stateGen++
		w.invalidateCompletionsForSnippetChange()
	}
	if s.EditorFontFamily != old.EditorFontFamily || s.EditorFontSize != old.EditorFontSize {
		f := w.codeFont()
		for _, t := range w.tabs {
			if t.st != nil {
				t.st.Font = f
			}
		}
		if w.win != nil {
			w.win.Invalidate()
		}
	}
	if s.TerminalFontSize != old.TerminalFontSize {
		w.setTerminalFont()
	}
	if s.TerminalShell != old.TerminalShell && (w.term.shellsLoaded || w.term.shellsLoading) {
		w.detectTermShells()
	}
	if s.GitAutoFetch != old.GitAutoFetch || s.GitAutoFetchPeriod != old.GitAutoFetchPeriod {
		w.syncGitAutoFetch()
	}
	if s.GitSyncBranchOperations != old.GitSyncBranchOperations {
		w.recomputeBranchSync()
	}
	if s.GitPath != old.GitPath {
		w.detectGit()
	} else if s.GitRepositoryScanMaxDepth != old.GitRepositoryScanMaxDepth ||
		s.GitDetectSubmodules != old.GitDetectSubmodules ||
		!slices.Equal(s.GitIgnoredRepositories, old.GitIgnoredRepositories) {
		w.git.ignoredRepos = slices.Clone(s.GitIgnoredRepositories)
		w.git.invalidateRepoForCache()
		w.scheduleDiscoverRepos()
	}
	if s.UpdateAutoCheck != old.UpdateAutoCheck && w.opts.Updates != nil {
		w.opts.Updates.SetAutomaticChecks(s.UpdateAutoCheck)
	}
	if s.AIEnabled != old.AIEnabled || !aiAgentLaunchesEqual(s.AIAgents, old.AIAgents) {
		if !s.AIEnabled {
			w.closeAllAIChats()
			w.invalidateCommitAI()
		}
		if !s.AIEnabled || !aiAgentLaunchesEqual(s.AIAgents, old.AIAgents) {
			w.resetAITextAgent()
		}
		w.aiAgents.pruneTestsForSettings(s.AIAgents)
		w.detectAIAgents()
	}
	if !reflect.DeepEqual(s.AIProviders, old.AIProviders) {
		for id, before := range old.AIProviders {
			w.aiChatProviderChanged(id, before)
		}
		w.aiProviders.pruneTestsForSettings(s.AIProviders)
		w.reconcileAICommitProviderModelsState(w.effectiveAICommitMessage())
	}
	if s.AICommitMessage != old.AICommitMessage {
		eff := w.effectiveAICommitMessage()
		w.page.aiCommit.syncFromEffective(eff)
		w.reconcileAICommitProviderModelsState(eff)
	}
	if !reflect.DeepEqual(s.FormatFormatters, old.FormatFormatters) {
		w.formattersSettingsChanged(old.FormatFormatters, s.FormatFormatters)
	}
	if !reflect.DeepEqual(s.LSPServers, old.LSPServers) {
		// Added or edited custom servers change which installations the
		// snapshot covers, so its install buttons must follow the new settings
		// even when no workspace is open.
		if s := w.lsp.install; s != nil && s.epoch != nil {
			w.refreshLSPInstall(nil, s.wantDetails || s.detailsLoaded)
		}
	}
	if w.ws == nil {
		return
	}
	if !slices.Equal(s.FilesExclude, old.FilesExclude) {
		w.reloadCurrentWorkspace()
		return
	}
	if !slices.Equal(s.SearchExclude, old.SearchExclude) || s.SearchUseIgnore != old.SearchUseIgnore {
		w.startIndex()
		if w.search.query != "" {
			w.runSearch()
		}
	}
	if s.LSPEnabled != old.LSPEnabled || !reflect.DeepEqual(s.LSPServers, old.LSPServers) {
		if s.LSPEnabled {
			w.startLSP()
		} else {
			w.stopLSP()
		}
	}
}

// setLocaleSetting shows the app in the language of tag, "" for the
// system's, and keeps it in settings.json.
func (w *Workbench) setLocaleSetting(tag string) {
	w.set.Locale = tag
	w.commitSettings()
}

// setEditorFontFamily updates editor.fontFamily and persists it immediately.
func (w *Workbench) setEditorFontFamily(family string) {
	w.set.EditorFontFamily = family
	w.commitSettings()
}

// setWorkbenchFontFamily updates workbench.fontFamily and persists it immediately.
func (w *Workbench) setWorkbenchFontFamily(family string) {
	w.set.WorkbenchFontFamily = family
	w.commitSettings()
}

var systemFontFamilies struct {
	once     sync.Once
	families []ui.FontFamily
}

func loadSystemFontFamilies() []ui.FontFamily {
	systemFontFamilies.once.Do(func() {
		systemFontFamilies.families = ui.FontFamilies()
	})
	return slices.Clone(systemFontFamilies.families)
}

// loadFonts loads installed system font families off the UI thread and caches
// them on the workbench.
func (w *Workbench) loadFonts() {
	if w.fontsLoaded || w.fontsLoading {
		return
	}
	w.fontsLoading = true
	go func() {
		fams := loadSystemFontFamilies()
		w.updateLive(func() {
			w.fonts = fams
			w.fontsLoaded = true
			w.fontsLoading = false
		})
	}()
}
