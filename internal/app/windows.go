package app

import (
	"context"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

// App owns the workbench windows and their shared platform options. It must
// only be used on the main thread.
type App struct {
	opts       Options
	makeWindow func(windowHost, Options, mygo.WindowOptions) *appWindow
	activate   func()
	quit       func()
	displays   func() []mygo.Display
	// relaunch quits and starts the app again; relaunching reports whether
	// the quit under way is one.
	relaunch    func()
	relaunching func() bool
	// launchArgs are the arguments the app started with, which a relaunch
	// passes on.
	launchArgs []string

	started    bool
	pending    []cli.Request
	windows    []*appWindow // oldest to most recently active
	opened     bool
	quitting   *quitPlan
	lspInstall lspInstallState
	// lastClosed is the workspace root of the window whose closing left
	// none open, recorded at the quit that follows.
	lastClosed      string
	lastClosedEntry session.OpenWindow
}

type multiRootWindowHost interface {
	reopenWindowEntries(windowWorkbench, []session.OpenWindow)
	openMultiRootInNewWindow([]string)
}

type multiRootWindowWorkbench interface {
	openWindowEntry() session.OpenWindow
	openMultiRootFolders([]string)
}

type windowHost interface {
	newWindow()
	openFolderInNewWindow(string)
	folderOpenElsewhere(*Workbench, string) bool
	trustHolders(string) []*Workbench
	isOnlyWindow() bool
	hasOtherWorkspace(*Workbench) bool
	isActive(*Workbench) bool
	reopenWindows(windowWorkbench, []string)
	requestQuit()
}

type windowSurface interface {
	Bounds() mygo.Rectangle
	Show()
	IsMinimized() bool
	Restore()
	Focus()
	OnFocus(func()) func()
	OnClosed(func()) func()
	Invalidate()
}

type windowWorkbench interface {
	startWindow(windowStartup)
	becameActive()
	hasWorkspace() bool
	hasFolder(string) bool
	workspaceRoot() string
	remoteAuthority() string
	openFolderWithFiles(string, []cli.Target, bool)
	openRemoteAuthority(string, []cli.Target)
	openCLIFiles([]cli.Target)
	showMissingPaths([]string)
	showSkippedFolders([]string)
	canCloseImmediately() bool
	askQuitApproval(func(quitApproval), func())
	shutdown()
}

type appWindow struct {
	win windowSurface
	wb  windowWorkbench
}

type windowStartup struct {
	first, restoreRecent, skipStandaloneRecovery bool
}

// NewApp creates the window manager without creating any native windows.
func NewApp(opts Options) *App {
	if opts.LoginEnv == nil {
		loginEnv := &shellenv.Cache{}
		opts.LoginEnv = func(ctx context.Context) ([]string, error) {
			return loginEnv.Resolve(ctx, shellEnvTimeout)
		}
	}
	a := &App{
		opts:       opts,
		makeWindow: makeWorkbenchWindow,
		activate:   mygo.App.Focus,
		quit:       mygo.App.Quit,
		displays:   mygo.Screen.Displays,
		relaunch:   func() { mygo.App.Relaunch() },
		// A relaunch is only requested by the updater once an update is
		// installed.
		relaunching: quitFromRelaunch,
		launchArgs:  os.Args[1:],
	}
	if runtime.GOOS != "darwin" {
		// On Linux (GTK) and Windows, App.Focus activates an arbitrary or
		// topmost window rather than the requested target; Window.Focus
		// already presents the specific window.
		a.activate = func() {}
	}
	mygo.App.OnBeforeQuit(a.beforeQuit)
	mygo.App.OnQuit(a.lspInstall.stop)
	mygo.App.OnQuit(a.stopUpdates)
	return a
}

// Start opens the first window, handles any commands received during launch,
// and starts background update checks when configured.
func (a *App) Start(req cli.Request) {
	a.started = true
	if dir := stateDirFor(a.opts); dir != "" && session.TakeRelaunch(dir, a.launchArgs, time.Now()) {
		// The arguments are those of the instance that quit to relaunch:
		// restore the windows it left open instead.
		req = cli.Request{}
	}
	switch {
	case req.Empty() && req.NewWindow:
		a.focus(a.addWindow(windowStartup{skipStandaloneRecovery: true}))
	case req.Empty():
		if a.opts.Open == "" {
			a.addWindow(windowStartup{restoreRecent: true})
		} else {
			req.Folders = []string{a.opts.Open}
			a.route(req)
		}
	default:
		a.route(req)
	}
	for _, queued := range a.pending {
		a.route(queued)
	}
	a.pending = nil
	a.startUpdates()
}

func (a *App) startUpdates() {
	if a.opts.Updates != nil {
		a.opts.Updates.Start()
	}
}

func (a *App) stopUpdates() {
	if a.opts.Updates != nil {
		a.opts.Updates.Close()
	}
}

// Open routes a command sent to the already running application.
func (a *App) Open(req cli.Request) {
	if !a.started {
		a.pending = append(a.pending, req)
		return
	}
	a.route(req)
}

func (a *App) route(req cli.Request) {
	var target *appWindow
	if !req.NewWindow && (req.ReuseWindow || len(req.Folders) == 0) {
		target = a.active()
	}
	switch {
	case len(req.Folders) > 0:
		target = a.routeFolders(req, target)
	case req.RemoteAuthority != "":
		target = a.routeRemoteAuthority(req, target)
	default:
		if target == nil {
			target = a.addWindow(windowStartup{})
		}
		target.wb.openCLIFiles(req.Files)
	}
	target.wb.showMissingPaths(req.Missing)
	target.win.Invalidate()
	a.focus(target)
}

func (a *App) routeRemoteAuthority(req cli.Request, target *appWindow) *appWindow {
	if !req.NewWindow && !req.ReuseWindow {
		if existing := a.findRemoteAuthority(req.RemoteAuthority); existing != nil {
			target = existing
		} else if target != nil && (target.wb.hasWorkspace() || target.wb.remoteAuthority() != "") {
			target = nil
		}
	}
	if target == nil {
		target = a.addWindow(windowStartup{})
	}
	target.wb.openRemoteAuthority(req.RemoteAuthority, req.Files)
	return target
}

func (a *App) findRemoteAuthority(authority string) *appWindow {
	for i := len(a.windows) - 1; i >= 0; i-- {
		if w := a.windows[i]; sameRemoteAuthority(w.wb.remoteAuthority(), authority) {
			return w
		}
	}
	return nil
}

func (a *App) routeFolders(req cli.Request, target *appWindow) *appWindow {
	reuse := req.ReuseWindow && !req.NewWindow
	for i, dir := range req.Folders {
		dir = canonicalFolder(dir)
		win := a.findFolder(dir)
		switchWorkspace := win == nil && target != nil && i == 0
		if win == nil {
			if i == 0 {
				win = target
			}
			if win == nil {
				win = a.addWindow(windowStartup{})
			}
		}
		if i == 0 {
			target = win
			win.wb.openFolderWithFiles(dir, req.Files, switchWorkspace)
			if reuse {
				win.wb.showSkippedFolders(req.Folders[1:])
				break
			}
		} else {
			win.wb.openFolderWithFiles(dir, nil, false)
		}
	}
	return target
}

func (a *App) findFolder(dir string) *appWindow {
	for i := len(a.windows) - 1; i >= 0; i-- {
		if w := a.windows[i]; w.wb.hasFolder(dir) {
			return w
		}
	}
	return nil
}

func (a *App) folderOpenElsewhere(w *Workbench, dir string) bool {
	other := a.findFolder(dir)
	return other != nil && other.wb != w
}

func (a *App) trustHolders(root string) []*Workbench {
	var holders []*Workbench
	for _, win := range a.windows {
		if w, ok := win.wb.(*Workbench); ok && w.holdsTrust(root) {
			holders = append(holders, w)
		}
	}
	return holders
}

func (a *App) newWindow() { a.focus(a.addWindow(windowStartup{})) }

// reopenWindows opens the workspace roots left open at the last quit, from
// the least to the most recently active, the first in first's window while
// it has no folder and each other in a new window, then focuses the last.
func (a *App) reopenWindows(first windowWorkbench, roots []string) {
	entries := make([]session.OpenWindow, len(roots))
	for i, root := range roots {
		entries[i] = session.OpenWindow{Path: root}
	}
	a.reopenWindowEntries(first, entries)
}

func (a *App) reopenWindowEntries(first windowWorkbench, entries []session.OpenWindow) {
	var last *appWindow
	for _, entry := range entries {
		if len(entry.Folders) > 1 {
			id := workspace.UntitledID(entry.Folders)
			if a.findFolder(id) != nil {
				continue
			}
			target := a.windowOf(first)
			if target == nil || target.wb.hasWorkspace() {
				target = a.addWindow(windowStartup{})
			}
			if mw, ok := target.wb.(multiRootWindowWorkbench); ok {
				mw.openMultiRootFolders(entry.Folders)
			} else {
				target.wb.openFolderWithFiles(entry.Folders[0], nil, false)
			}
			last = target
			continue
		}
		root := entry.Path
		if len(entry.Folders) == 1 {
			root = entry.Folders[0]
		}
		root = canonicalFolder(root)
		if root == "" || a.findFolder(root) != nil {
			continue
		}
		target := a.windowOf(first)
		if target == nil || target.wb.hasWorkspace() {
			target = a.addWindow(windowStartup{})
		}
		target.wb.openFolderWithFiles(root, nil, false)
		last = target
	}
	if last != nil {
		a.focus(last)
	}
}

func (a *App) openMultiRootInNewWindow(dirs []string) {
	if len(dirs) == 0 {
		return
	}
	if len(dirs) == 1 {
		a.openFolderInNewWindow(dirs[0])
		return
	}
	id := workspace.UntitledID(dirs)
	if existing := a.findFolder(id); existing != nil {
		a.focus(existing)
		return
	}
	target := a.addWindow(windowStartup{})
	if mw, ok := target.wb.(multiRootWindowWorkbench); ok {
		mw.openMultiRootFolders(dirs)
	} else {
		target.wb.openFolderWithFiles(dirs[0], nil, false)
	}
	a.focus(target)
}

func (a *App) windowOf(wb windowWorkbench) *appWindow {
	for _, w := range a.windows {
		if w.wb == wb {
			return w
		}
	}
	return nil
}

// openRoots returns the workspace roots of the open windows, from the least
// to the most recently active; once the last window closed, its root.
func (a *App) openRoots() []string {
	if len(a.windows) == 0 {
		if a.lastClosed == "" {
			return nil
		}
		return []string{a.lastClosed}
	}
	roots := make([]string, 0, len(a.windows))
	for _, w := range a.windows {
		if root := w.wb.workspaceRoot(); root != "" {
			roots = append(roots, root)
		}
	}
	return roots
}

// openWindowEntries returns the workspace windows currently open, including
// untitled multi-root windows, from least to most recently active.
func (a *App) openWindowEntries() []session.OpenWindow {
	if len(a.windows) == 0 {
		if a.lastClosedEntry.Path != "" || len(a.lastClosedEntry.Folders) > 0 {
			return []session.OpenWindow{a.lastClosedEntry}
		}
		if a.lastClosed == "" {
			return nil
		}
		return []session.OpenWindow{{Path: a.lastClosed}}
	}
	entries := make([]session.OpenWindow, 0, len(a.windows))
	for _, w := range a.windows {
		if mw, ok := w.wb.(multiRootWindowWorkbench); ok {
			if e := mw.openWindowEntry(); e.Path != "" || len(e.Folders) > 0 {
				entries = append(entries, e)
			}
			continue
		}
		if root := w.wb.workspaceRoot(); root != "" {
			entries = append(entries, session.OpenWindow{Path: root})
		}
	}
	return entries
}

// rememberWindows records the open workspace windows for the next launch,
// and that it is a relaunch when it is one.
func (a *App) rememberWindows(relaunch bool) {
	dir := stateDirFor(a.opts)
	if dir == "" {
		return
	}
	if err := session.SaveOpenWindowEntries(dir, a.openWindowEntries()); err != nil {
		slog.Error("save open windows", "error", err)
	}
	if relaunch {
		if err := session.SaveRelaunch(dir, a.launchArgs, time.Now()); err != nil {
			slog.Error("save relaunch", "error", err)
		}
	}
}

func (a *App) openFolderInNewWindow(dir string) {
	a.route(cli.Request{Folders: []string{dir}, NewWindow: true})
}

func (a *App) isOnlyWindow() bool { return len(a.windows) == 1 }

func (a *App) hasOtherWorkspace(w *Workbench) bool {
	return slices.ContainsFunc(a.windows, func(other *appWindow) bool {
		return other.wb != w && other.wb.hasWorkspace()
	})
}

func (a *App) isActive(w *Workbench) bool {
	active := a.active()
	return active != nil && active.wb == w
}

func (a *App) active() *appWindow {
	if len(a.windows) == 0 {
		return nil
	}
	return a.windows[len(a.windows)-1]
}

func (a *App) didFocus(w *appWindow) {
	i := slices.Index(a.windows, w)
	if i < 0 || w == a.active() {
		return
	}
	copy(a.windows[i:], a.windows[i+1:])
	a.windows[len(a.windows)-1] = w
	w.wb.becameActive()
}

func (a *App) focus(w *appWindow) {
	if w.win.IsMinimized() {
		w.win.Restore()
	}
	w.win.Focus()
	a.didFocus(w)
	a.activate()
}

func (a *App) addWindow(startup windowStartup) *appWindow {
	startup.first = !a.opened
	a.opened = true
	opts := windowOptions(a.opts.DevTools)
	if startup.first {
		opts.StateKey = "main"
	} else {
		a.placeNewWindow(&opts)
	}
	w := a.makeWindow(a, a.opts, opts)
	a.windows = append(a.windows, w)
	w.win.OnFocus(func() { a.didFocus(w) })
	w.win.OnClosed(func() {
		root := w.wb.workspaceRoot()
		var closedEntry session.OpenWindow
		if mw, ok := w.wb.(multiRootWindowWorkbench); ok {
			closedEntry = mw.openWindowEntry()
		} else if root != "" {
			closedEntry = session.OpenWindow{Path: root}
		}
		w.wb.shutdown()
		wasActive := w == a.active()
		a.windows = slices.DeleteFunc(a.windows, func(candidate *appWindow) bool { return candidate == w })
		if len(a.windows) == 0 {
			a.lastClosed = root
			a.lastClosedEntry = closedEntry
		}
		if active := a.active(); wasActive && active != nil {
			active.wb.becameActive()
		}
		if plan := a.quitting; plan != nil {
			delete(plan.approvals, w)
			if plan.waiting == w {
				plan.waiting = nil
				a.advanceQuit(plan)
			}
		}
	})
	w.wb.startWindow(startup)
	w.wb.becameActive()
	w.win.Show()
	return w
}

// placeNewWindow cascades a secondary window from the most recently active
// visible window, skipping minimized or off-screen windows (on Windows a
// minimized window's bounds are parked around -32000,-32000) and clamping the
// result into the target display's work area.
func (a *App) placeNewWindow(opts *mygo.WindowOptions) {
	var displays []mygo.Display
	if a.displays != nil {
		displays = a.displays()
	}
	for i := len(a.windows) - 1; i >= 0; i-- {
		ref := a.windows[i]
		if ref.win.IsMinimized() {
			continue
		}
		b := ref.win.Bounds()
		if len(displays) == 0 {
			opts.X, opts.Y = b.X+theme.WindowOffset, b.Y+theme.WindowOffset
			return
		}
		work, ok := displayWorkAreaFor(b, displays)
		if !ok {
			continue
		}
		fitWindowSize(opts, work)
		maxX := work.X + max(0, work.Width-opts.Width)
		maxY := work.Y + max(0, work.Height-opts.Height)
		opts.X = min(max(b.X+theme.WindowOffset, work.X), maxX)
		opts.Y = min(max(b.Y+theme.WindowOffset, work.Y), maxY)
		return
	}
	if work, ok := primaryWorkArea(displays); ok {
		fitWindowSize(opts, work)
	}
}

func displayWorkArea(d mygo.Display) mygo.Rectangle {
	if d.WorkArea.Width > 0 && d.WorkArea.Height > 0 {
		return d.WorkArea
	}
	return d.Bounds
}

func displayBounds(d mygo.Display) mygo.Rectangle {
	if d.Bounds.Width > 0 && d.Bounds.Height > 0 {
		return d.Bounds
	}
	return d.WorkArea
}

func displayWorkAreaFor(b mygo.Rectangle, displays []mygo.Display) (mygo.Rectangle, bool) {
	probe := b
	probe.Width = max(probe.Width, 1)
	probe.Height = max(probe.Height, 1)
	var best mygo.Rectangle
	var bestArea int64
	for _, d := range displays {
		bounds := displayBounds(d)
		if area := rectOverlapArea(probe, bounds); area > bestArea {
			work := displayWorkArea(d)
			if work.Width > 0 && work.Height > 0 {
				best, bestArea = work, area
			}
		}
	}
	return best, bestArea > 0
}

func primaryWorkArea(displays []mygo.Display) (mygo.Rectangle, bool) {
	for _, d := range displays {
		if d.Primary {
			if work := displayWorkArea(d); work.Width > 0 && work.Height > 0 {
				return work, true
			}
		}
	}
	for _, d := range displays {
		if work := displayWorkArea(d); work.Width > 0 && work.Height > 0 {
			return work, true
		}
	}
	return mygo.Rectangle{}, false
}

func rectOverlapArea(a, b mygo.Rectangle) int64 {
	w := min(a.X+a.Width, b.X+b.Width) - max(a.X, b.X)
	h := min(a.Y+a.Height, b.Y+b.Height) - max(a.Y, b.Y)
	if w <= 0 || h <= 0 {
		return 0
	}
	return int64(w) * int64(h)
}

func fitWindowSize(opts *mygo.WindowOptions, work mygo.Rectangle) {
	if work.Width > 0 && opts.Width > work.Width {
		opts.Width = max(opts.MinWidth, work.Width)
	}
	if work.Height > 0 && opts.Height > work.Height {
		opts.Height = max(opts.MinHeight, work.Height)
	}
}

// windowOptions sizes the window controls on Linux to the workbench's own
// title bar, so their glyphs line up with its icons. On Windows the title bar
// draws the controls itself (titleBarWindowControls), as the icon buttons
// beside them.
func windowOptions(devTools mygo.DevTools) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:                locales.AppName(),
		Width:                theme.WindowWidth,
		Height:               theme.WindowHeight,
		MinWidth:             theme.WindowMinWidth,
		MinHeight:            theme.WindowMinHeight,
		TitleBarStyle:        mygo.TitleBarHidden,
		TitleBarHeight:       int(theme.TitleBarHeight),
		HideWindowButtons:    runtime.GOOS == "windows",
		TrafficLightPosition: &mygo.Point{X: int(theme.Space14), Y: int(theme.Space14)},
		BackgroundColor:      theme.WindowBackground(),
		Page:                 mygo.PageOptions{DevTools: devTools},
	}
}

func makeWorkbenchWindow(host windowHost, opts Options, windowOpts mygo.WindowOptions) *appWindow {
	w := New(opts)
	w.host = host
	if app, ok := host.(*App); ok && opts.UserData != "" {
		w.lsp.install = &app.lspInstall
	}
	windowOpts.Content = ui.View(w.View)
	win := mygo.NewWindow(windowOpts)
	installMacCommandPeriodHook()
	w.Attach(win)
	return &appWindow{win: win, wb: w}
}
