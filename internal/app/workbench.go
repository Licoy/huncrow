// Package app is Huncrow's native UI: the workbench and its components.
package app

import (
	"context"
	"encoding/json"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	mygomd "github.com/egoist/mygo/ui/markdown"

	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/langpack"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/recovery"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// leftView is the view the left panel shows.
type leftView int

const (
	viewFiles leftView = iota
	viewSearch
	viewGit
)

// Sections of the bottom panel, the indexes of its pills.
const (
	sectionTerminal = iota
	sectionProblems
	sectionOutput
	sectionGitLog
)

// Options are what the workbench needs from the platform, which main
// injects.
type Options struct {
	// UserData is the directory of settings.json and keybindings.json.
	UserData string
	// StateDir is the directory of workspace state and recent folders.
	// When empty and UserData is set, defaults to UserData/state.
	StateDir string
	// HomeDir is the user's home directory, used as default terminal directory
	// and for ~ display in paths.
	HomeDir string
	// Environ returns the process environment; defaults to os.Environ.
	Environ func() []string
	// LoginEnv resolves the user's login shell environment; when nil, a shared
	// process- or window-local shellenv.Cache is used.
	LoginEnv func(context.Context) ([]string, error)
	// Trasher and Watcher are the workspace's adapters.
	Trasher    workspace.Trasher
	Quarantine recovery.QuarantineFunc
	Watcher    workspace.WatchFunc
	// Proxy is the effective configuration shared by all workbench windows.
	Proxy *netproxy.Service
	// AISecrets stores custom AI provider API keys in the system credential store.
	AISecrets llm.SecretStore
	// SSHSecrets stores persisted Remote SSH passwords in the system credential store.
	SSHSecrets remotessh.SecretStore
	// Open is a folder to open as the window opens, "" for none.
	Open string
	// SkipOnboarding suppresses the automatic first-run walkthrough.
	SkipOnboarding bool
	DevTools       mygo.DevTools
	// AppVersion is the running application's version.
	AppVersion string
	// AppConfig is the embedded mygo.json configuration for release lookups.
	AppConfig []byte
	// Executable locates the running application binary (used for SSH_ASKPASS);
	// defaults to os.Executable when nil.
	Executable func() (string, error)
	// RemoteDevProvider optionally cross-compiles huncrow-remote locally in
	// development builds instead of fetching release assets from GitHub.
	RemoteDevProvider remotessh.DevBinaryProvider
	// Updates provides the native update window and its availability state.
	Updates Updates
	// FileAssoc reads and changes default file associations in Settings.
	FileAssoc FileAssoc
	// LangPacks contains the registered external catalogs and validation problems.
	LangPacks   langpack.Result
	LangPackDir string
	LangPackErr error
}

// Workbench is the state of one window. Its methods run on the main
// thread; goroutines change it through Window.Update.
type Workbench struct {
	win          *mygo.Window
	updateFn     func(func())
	goos         string
	opts         Options
	loginEnv     shellenv.Cache
	host         windowHost
	ctx          context.Context
	stop         context.CancelFunc
	stopUpdates  func()
	stopLocale   func()
	stopProxy    func()
	menuSnapshot nativeMenuSnapshot
	menuSynced   bool
	// title is the native window title set last.
	title string

	// set is the user's settings; keys the keymap, keyIdx its key
	// presses, cmds the actions they run, pending the first key of a chord
	// waiting for its second.
	set          settings.Settings
	keys         *keymap.Keymap
	keyIdx       keyIndex
	keymapGen    uint64
	cmds         map[string]func()
	pending      keymap.Chord
	pendingAt    time.Time
	rootHandle   ui.Handle
	pendingFocus ui.Handle
	doubleShift  doubleShiftState
	onboarding   onboardingState
	vscode       vsCodeImportState

	modifierChord      modifierChordState
	modifierChordTab   *docTab
	windowShortcutKeys map[keymap.Key]bool
	suppressEditorText *docTab // The editor whose handled key may still produce text.
	blockClipboard     blockClipboard
	vim                vimWindow

	// settingsGen orders reloads of settings.json; watchingSettings tells
	// that its directory is watched.
	settingsGen      uint64
	watchingSettings bool
	proxyRevision    uint64
	// applied is the settings as they were applied last; settingsSaving
	// tells that a write of them runs, settingsResave that they changed
	// since it began.
	applied               settings.Settings
	settingsSaving        bool
	settingsResave        bool
	settingsReloadPending bool
	settingsReloadAfter   []func()
	settingsWrites        []settingsWriteOp
	// page is the state of the settings page.
	page           settingsPage
	proxySettings  proxySettingsState
	defaultApp     defaultAppState
	keymapProfiles keymapProfilesState
	formatSettings formatSettingsState
	snippets       snippetState

	autoSaveJobs    map[*editor.Buffer]*autoSaveJob
	autoSaveFocused *editor.Buffer
	autoSaveBlurred bool

	mode     theme.Mode
	themes   themeState
	backdrop backdropState

	view     leftView
	leftOpen bool
	// leftWidth, structureWidth, aiWidth and bottomHeight are the panels' sizes, kept
	// while they are hidden.
	leftWidth float32

	structureOpen  bool
	structureWidth float32
	structure      structurePanelState

	aiOpen       bool
	aiWidth      float32
	aiAgents     aiAgentsState
	aiProviders  aiProvidersState
	aiKeyStore   lazyAIKeyStore
	sshCredStore lazySSHCredStore
	ai           aiChatState

	bottomOpen   bool
	bottomMax    bool
	bottomHeight float32
	section      int

	// term holds the bottom panel's terminal sessions; termHasFocus reports
	// whether the active terminal view had focus at the start of the frame.
	term         termState
	termHasFocus bool
	output       outputState
	problems     problemsState
	lsp          lspState
	unnecessary  map[*editor.Buffer]*unnecessaryOverlay
	semantic     map[*editor.Buffer]*semanticBuffer
	python       pythonEnvState
	wsl          wslState
	remote       remoteSSHState

	// saver debounces workspace state writes; sessionReady guards against
	// saving before a workspace's initial session has been restored.
	saver                    *session.Saver
	drafts                   *draftState
	standaloneDrafts         *draftState
	draftClosing             *draftClose
	standaloneLoad           chan loadedDrafts
	standaloneBusy           bool
	standalonePending        []standaloneOpen
	restoreRecent            bool
	sessionReady             bool
	lastSession              session.State
	recentFolders            []session.RecentEntry
	recentGen                uint64
	recentFiles              []session.RecentFileEntry
	recentFilesGen           uint64
	welcomeRecentTab         int
	suppressRecentFileRecord bool
	recentJobs               sync.WaitGroup
	settingsJobs             sync.WaitGroup
	projects                 projectPicker
	shutDown                 bool

	openingWorkspace        bool
	folderLoad              uint64
	folderResult            chan folderResult
	openingRoot             string
	folderFiles             []cli.Target
	closeStandaloneOnSwitch bool
	folderQueue             []cliFolder

	// ws is the folder open, nil for none; wsGen orders the folders
	// opened, and stops the results of one closed since; wsStop stops its
	// watch.
	ws               *workspace.Workspace
	wsFileRaw        map[string]json.RawMessage
	draftReleaseDone chan struct{}
	wsGen            uint64
	wsStop           context.CancelFunc
	wsCtx            context.Context
	wsCancel         context.CancelFunc
	trust            workspaceTrust
	revokedTrust     map[string]bool
	trustedFolders   trustedFolders
	// trustBannerClosed holds the workspace roots whose restricted mode
	// banner the user closed in this run.
	trustBannerClosed map[string]bool
	opening           bool
	// degraded tells that the watch fell back to the folders open in the
	// tree, which the user has heard.
	degraded bool
	tree     fileTree
	// watchSeq and watchMu keep the folders given to WatchDirs in order.
	watchSeq atomic.Uint64
	watchMu  sync.Mutex

	// fileWatches tracks per-file watchers for standalone, external, and
	// workspace-watch-ignored open tabs.
	fileWatches    map[string]*fileWatchSlot
	fileWatchJobs  sync.WaitGroup
	lastFocusCheck time.Time
	tabLastCheck   map[int]time.Time

	tabs   []*docTab
	active int // the id of the active tab, 0 for none
	nextID int
	gen    uint64 // orders loads and saves
	nav    navHistory
	wrap   bool
	// wheelZoom gathers Mod+wheel scrolling over editors into font sizes.
	wheelZoom wheelZoom
	// openWait is how long opening a file into view waits for its read
	// on the UI thread, 0 to show the loading state at once.
	openWait time.Duration

	// Tab bar horizontal scroll and overflow dropdown state.
	tabScroll         ui.ScrollState
	tabRevealID       int
	tabLastActive     int
	tabOverflowSearch string

	// Split editor state (2 groups: 0 = left/primary, 1 = right/secondary).
	activeGroup       int
	groupActive       [2]int
	splitOpen         bool
	splitRatio        float32
	tabGroup          [2]tabGroupUI
	splitCenterWidth  float32
	splitLeftPx       float32
	splitArea         ui.Handle
	splitInit         bool
	paneHandles       [2]ui.Handle
	editorHandles     [2]ui.Handle
	paneFocused       [2]bool
	focusGroupPending int

	// Minimap hover preview requested by this frame's build, and the
	// read-only editor that renders it.
	minimapPreview   *minimapPreviewSpec
	minimapPreviewSt *editor.State

	// Markdown split preview ratio, width popover state, and cached theme.
	mdSplitPct    float32
	mdWidthPop    [2]mdWidthPopoverState
	mdWidthVer    uint64
	mdThemeDark   bool
	mdThemeFont   string
	mdThemeSize   float32
	mdThemeCached *mygomd.Theme
	mdMermaid     mermaidState
	mdImages      markdownImageStore
	mdImageVer    uint64
	mdHTMLCache   mdHTMLParseCache
	mdLightbox    *markdownLightboxState

	// Status bar language picker search query.
	statusLangSearch string

	// confirm asks about unsaved changes before tabs close; closing
	// follows the saves it asked for. allowClose lets the window close.
	confirm    *closeRequest
	closing    *closeRequest
	allowClose bool

	// saveDialogFn overrides mygo.Dialog.Save in tests; readClipboardFn overrides
	// services.ReadClipboard in tests; saveAsCurrent and
	// saveAsQueue serialize Save / Save As dialogs so only one opens at a time.
	saveDialogFn    func(mygo.SaveDialogOptions) (string, error)
	readClipboardFn func() string
	saveAsCurrent   *saveAsJob
	saveAsQueue     []saveAsJob

	// search is the search panel's state, omni the omnibar's.
	search            searchState
	omni              omniState
	hadModalOrOverlay bool
	editMenu          editMenuState
	// index is the index of the folder's files, nil before Git is found;
	// indexGen orders the indexes made. recent is the folder's files
	// opened lately, relative to it, the latest first.
	index    *fileIndex
	indexGen uint64
	recent   []string
	// gitEnv is Git as search runs it, once gitReady; gitGen orders its
	// detections.
	gitEnv   gitEnv
	gitReady bool
	gitGen   uint64
	// git is the Git view's state: the folder's repository and its
	// status.
	git              gitState
	gitGutter        *gitGutterPopup
	gitMenuAnchor    ui.Rect
	gitQuickMenuOpen bool
	recoveryDialog   *gitRecoveryState
	// branches is the branch picker's state; repoPicker is the Git repository
	// switcher's state.
	branches            branchPicker
	repoPicker          gitRepoPicker
	cloneSkipSubmodules bool

	// ask is a dialog asking to confirm an action, or telling of a
	// failure.
	ask         *askRequest
	copyAsk     *copyAsk
	form        *formDialog
	keyRecorder *keyRecorderDialog

	// menu is the active custom-drawn popup or context menu.
	menu popupMenuState

	// fonts caches installed system font families loaded asynchronously.
	fonts        []ui.FontFamily
	fontsLoaded  bool
	fontsLoading bool

	// toasts wait for the next frame, which has a context to show them;
	// services are the window's, for the actions of toasts.
	toasts   []ui.Toast
	services ui.Services
}

// New returns the workbench as a new window opens it, with the user's
// settings and keymap.
func New(o Options) *Workbench {
	w := &Workbench{
		goos:           runtime.GOOS,
		opts:           o,
		leftWidth:      theme.LeftPanelWidth,
		structureWidth: theme.StructurePanelWidth,
		aiWidth:        theme.AIPanelWidth,
		bottomOpen:     false,
		bottomHeight:   theme.BottomPanelHeight,
		nextID:         1,
		mdSplitPct:     theme.MarkdownSplitDefault,
		splitRatio:     splitRatioDefault,
		openWait:       openLoadWait,
	}
	w.ctx, w.stop = context.WithCancel(context.Background())
	w.git.init()
	w.lsp.words = completion.NewWords()
	w.lsp.wordIdx = newWordIndexer(w.lsp.words)
	if dir := w.stateDir(); dir != "" {
		w.saver = session.NewSaver(dir, 0)
	}
	w.cmds = w.commands()
	w.set = settings.Defaults()
	if o.UserData != "" {
		s, warnings, err := settings.Load(w.settingsPath())
		w.set = s
		if err != nil || len(warnings) > 0 {
			w.toast(locales.SettingsInvalid())
		}
	}
	if o.Proxy != nil {
		snapshot := o.Proxy.Current()
		w.set.Proxy, w.proxyRevision = snapshot.Config, snapshot.Revision
	}
	w.applied = cloneSettings(w.set)
	w.mode = modeOf(w.set.Theme)
	w.initThemes()
	w.wrap = w.set.EditorWordWrap
	w.leftOpen = w.initialLeftOpen()
	w.rebuildKeymap()
	return w
}

// Attach binds the workbench to its native window, including its close
// confirmation and per-window subscriptions.
func (w *Workbench) Attach(win *mygo.Window) {
	w.win = win
	w.syncBackdropMaterial()
	w.watchUpdates(win.Invalidate)
	w.watchProxy()
	w.stopLocale = mygo.App.OnLocaleChanged(func(string) {
		w.updateLive(func() {
			w.title = ""
			w.syncWindowTitle()
			w.rebuildAppMenu()
		})
	})
	win.OnFocus(func() {
		w.updateLive(func() {
			w.autoSaveBlurred = false
			w.gitFocused()
			w.defaultAppFocused()
			w.snippetsPageFocused()
			w.checkOpenTabsOnFocus()
		})
	})
	win.OnBlur(func() {
		w.suppressEditorText = nil
		if v := w.vim.active; v != nil {
			w.leaveVimFocus(v)
		}
		w.updateLive(func() {
			w.autoSaveBlurred = true
			w.autoSaveFocusChanged(nil)
		})
	})
	win.OnClose(func(e *mygo.CloseEvent) {
		if w.shutDown || w.allowClose || w.canCloseImmediately() {
			w.shutdown()
			return
		}
		e.PreventDefault()
		w.updateLive(func() { w.askCloseWithSave(w.tabIDs(), true, w.quitWindow) })
	})
	w.watchSettings()
	w.reloadSnippets()
	w.loadUserThemes()
	w.watchThemes()
	w.watchFileDrops(win)
}

func (w *Workbench) startWindow(startup windowStartup) {
	w.beginLSPInstaller()
	w.restoreRecent = startup.restoreRecent
	if startup.first {
		setLocale(w.set.Locale)
		w.checkOnboarding()
		if !startup.skipStandaloneRecovery {
			w.loadStandaloneDrafts(true)
			return
		}
	}
	w.startWorkspace()
}

func (w *Workbench) isActiveWindow() bool {
	return !w.shutDown && (w.host == nil || w.host.isActive(w))
}

func (w *Workbench) becameActive() {
	w.themes.sourceSynced = false
	w.syncThemeSource()
	w.rebuildAppMenu()
}

func (w *Workbench) stopWindowCallbacks() {
	if d := w.form; d != nil && !d.repoBound && d.running && d.cancelRunning != nil {
		d.cancelRunning()
	}
	if w.stop != nil {
		w.stop()
	}
	if w.stopLocale != nil {
		w.stopLocale()
		w.stopLocale = nil
	}
	if w.stopUpdates != nil {
		w.stopUpdates()
		w.stopUpdates = nil
	}
	if w.stopProxy != nil {
		w.stopProxy()
		w.stopProxy = nil
	}
	w.resetProxySettings()
	w.stopAIProviders()
	w.clearRemoteSessionSecrets()
}

type lazyAIKeyStore struct {
	once  sync.Once
	store *llm.KeyStore
	err   error
}

func (l *lazyAIKeyStore) get(userData string, secrets llm.SecretStore) (*llm.KeyStore, error) {
	l.once.Do(func() {
		l.store, l.err = llm.NewKeyStore(userData, secrets)
	})
	return l.store, l.err
}

// aiProviderKeyStore returns the lazily initialized llm.KeyStore without
// touching the system credential store during startup. Call from background
// goroutines because NewKeyStore resolves paths on the filesystem.
func (w *Workbench) aiProviderKeyStore() (*llm.KeyStore, error) {
	return w.aiKeyStore.get(w.opts.UserData, w.opts.AISecrets)
}

type lazySSHCredStore struct {
	once  sync.Once
	store *remotessh.CredentialStore
	err   error
}

func (l *lazySSHCredStore) get(userData string, secrets remotessh.SecretStore) (*remotessh.CredentialStore, error) {
	l.once.Do(func() {
		l.store, l.err = remotessh.NewCredentialStore(userData, secrets)
	})
	return l.store, l.err
}

func (w *Workbench) sshCredentialStore() (*remotessh.CredentialStore, error) {
	return w.sshCredStore.get(w.opts.UserData, w.opts.SSHSecrets)
}

// focusControl requests focus for a control inside rootHandle and tracks its
// handle until the frame commits. On any rebuild pass before commit, a newly
// built element's state.parent is still 0, so rootHandle.FocusWithin(c) returns
// false even after applyFocusRequests focuses it.
func (w *Workbench) focusControl(c *ui.Context, h *ui.Handle) {
	w.requestControlFocus(c, h, false)
}

// selectAllControl requests focus with full selection for a text control inside
// rootHandle and tracks its handle until the frame commits.
func (w *Workbench) selectAllControl(c *ui.Context, h *ui.Handle) {
	w.requestControlFocus(c, h, true)
}

func (w *Workbench) requestControlFocus(c *ui.Context, h *ui.Handle, selectAll bool) {
	if h == nil {
		return
	}
	w.cancelVimPromptUnless(h)
	if selectAll {
		h.SelectAll(c)
	} else {
		h.Focus(c)
	}
	w.pendingFocus = *h
}

// rootFocusWithin reports whether focus is inside rootHandle, including a
// newly built child focused by focusControl earlier in the same uncommitted
// frame.
func (w *Workbench) rootFocusWithin(c *ui.Context) bool {
	if w.rootHandle.FocusWithin(c) {
		w.pendingFocus = ui.Handle{}
		return true
	}
	if w.pendingFocus.FocusWithin(c) {
		return true
	}
	w.pendingFocus = ui.Handle{}
	return false
}

// View builds the window's content.
func (w *Workbench) View(c *ui.Context) {
	w.editMenu.beginPass(c, w.rootHandle.FocusWithin(c))
	c.SetZoom(w.zoomFactor())
	p := w.applyTheme(c)
	w.drawBackdrop(c, p)
	w.minimapPreview = nil
	w.services = c.Services()
	w.syncWindowTitle()
	w.maybeOpenOnboarding()
	for _, t := range w.toasts {
		c.AddToast(t)
	}
	w.toasts = w.toasts[:0]
	w.termHasFocus = w.termFocused(c)
	w.git.changesFocused = w.gitChangesFocused(c)
	w.syncDoubleShiftMods(c)
	w.syncModifierChord(c)
	w.syncDefinitionFeedback(c)
	w.declareKeys(c)
	root := ui.Column(c).Fill().AlignItems(ui.Stretch).
		Bind(&w.rootHandle).Focusable().FocusRing(false).ObserveInput(func(ev ui.InputEvent) { w.observeWindowInput(c, ev) })
	wasModalOrOverlay := w.hadModalOrOverlay
	w.hadModalOrOverlay = w.hasModalOrOverlay()
	if !w.hadModalOrOverlay && !wasModalOrOverlay && !w.rootFocusWithin(c) && !w.hoverFocusWithin(c) {
		root.Focus(ui.FocusOptions{PreventScroll: true})
	}
	if wasModalOrOverlay && !w.hadModalOrOverlay {
		c.Services().Invalidate()
	}
	root.Children(func() {
		w.titleBar(c, p)
		w.trustBanner(c, p)
		w.remoteBanner(c, p)
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			w.rail(c, p)
			winW, _ := c.Size()
			if w.leftOpen {
				split := w.leftSplitter(winW)
				w.leftPanel(c, p, split.Size())
				split.Build(c.Key("split-left"))
			}
			leftSide := w.aiPanelSide() == aiPanelSideLeft
			if w.aiOpen && leftSide {
				split := w.aiSplitter(winW, false)
				w.aiPanel(c, p, split.Size())
				split.Build(c.Key("split-ai-left"))
			}
			w.center(c, p)
			if w.aiOpen && !leftSide {
				split := w.aiSplitter(winW, true)
				split.Build(c.Key("split-ai-right"))
				w.aiPanel(c, p, split.Size())
			}
		})
		w.statusBar(c, p)
	})
	w.gitMenuAnchor = w.rootHandle.Bounds(c)
	w.minimapPreviewView(c, p)
	w.peekView(c, p)
	w.gitGutterView(c, p)
	w.repoPickerView(c, p)
	w.lspPresetPickerView(c, p)
	w.formatPresetPickerView(c, p)
	w.snippetPickerView(c, p)
	w.snippetsPageDialogsView(c, p)
	w.formView(c, p)
	w.gitConflictDialogView(c, p)
	w.confirmDialog(c, p)
	w.askDialog(c, p)
	w.copyConflictDialog(c, p)
	w.markdownLightboxView(c, p)
	w.keyRecorderView(c, p)
	w.gitRecoveryView(c, p)
	w.lspInstallDialogView(c, p)
	w.remoteSSHDialogsView(c, p)
	hadContextMenu := w.menu.ctx
	w.git.endCommitInfoPass()
	w.contextMenuView(c, p)
	w.finishProjectPanel(c, hadContextMenu)
	w.finishAIHistoryPanel(c, hadContextMenu)
	w.onboardingView(c, p)
	w.vsCodeImportDialog(c, p)
	w.syncOpenDocuments()
	w.syncFileWatches()
	w.syncVimFocus(c)
	w.syncDrafts()
	w.syncAutoSave(c)
	w.syncSession()
}

// toastActionTime is how long a toast with an action shows, as MyGo's
// own: long enough to take it.
const toastActionTime = 8 * time.Second

// toast shows msg in the next frame.
func (w *Workbench) toast(msg string) { w.toasts = append(w.toasts, ui.Toast{ID: msg, Title: msg}) }

// toastAction shows msg in the next frame with a button of label, which
// runs action, for longer than toast.
func (w *Workbench) toastAction(msg, label string, action func()) {
	w.toasts = append(w.toasts, ui.Toast{ID: msg, Title: msg, Timeout: toastActionTime, Action: label, OnAction: action})
}

// update runs fn on the main thread and builds the window again, as
// results of background work come back.
func (w *Workbench) update(fn func()) {
	if w.updateFn != nil {
		w.updateFn(fn)
		return
	}
	if w.win == nil {
		return
	}
	w.win.Update(fn)
}

// updateLive drops results for closed windows. Jobs owning native or file
// resources use update and release those resources in their own completion.
func (w *Workbench) updateLive(fn func()) {
	w.update(func() {
		if !w.shutDown {
			fn()
		}
	})
}

// pickView is a click on a view's rail button: it shows the view in the
// left panel, or hides the panel when it shows it already. Opening search via
// the rail focuses its query input just like the Search shortcut.
func (w *Workbench) pickView(v leftView) {
	if w.leftOpen && w.view == v {
		w.leftOpen = false
		return
	}
	if v == viewSearch {
		w.focusSearch()
		return
	}
	w.showView(v)
}

func (w *Workbench) showView(v leftView) { w.view, w.leftOpen = v, true }

// setMode switches the appearance, and the app's with it, so that the
// window's controls and menus follow too, and keeps it in settings.json.
func (w *Workbench) setMode(m theme.Mode) {
	w.set.Theme = themeSetting(m)
	w.commitSettings()
}

func (w *Workbench) zoomPercent() int {
	return settings.ClampWorkbenchZoom(w.set.WorkbenchZoom)
}

func (w *Workbench) zoomFactor() float32 {
	return float32(w.zoomPercent()) / 100
}

func (w *Workbench) setWorkbenchZoom(percent int, notify bool) {
	next := settings.ClampWorkbenchZoom(percent)
	if next == w.zoomPercent() {
		return
	}
	w.set.WorkbenchZoom = next
	w.commitSettings()
	if notify {
		w.toast(locales.ToastWorkbenchZoom(next))
	}
}

func (w *Workbench) zoomIn() {
	w.setWorkbenchZoom(settings.StepWorkbenchZoom(w.zoomPercent(), 1), true)
}

func (w *Workbench) zoomOut() {
	w.setWorkbenchZoom(settings.StepWorkbenchZoom(w.zoomPercent(), -1), true)
}

func (w *Workbench) zoomReset() {
	w.setWorkbenchZoom(settings.DefaultWorkbenchZoom, true)
}

func themeSource(m theme.Mode) mygo.ThemeSource {
	switch m {
	case theme.ModeLight:
		return mygo.ThemeLight
	case theme.ModeDark:
		return mygo.ThemeDark
	}
	return mygo.ThemeSystem
}
