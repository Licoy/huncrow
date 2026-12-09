package app

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo"

	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
)

type windowTestApp struct {
	App
	created []*windowTestWindow
	events  []string
}

type windowTestWindow struct {
	opts    mygo.WindowOptions
	events  []string
	focused func()
	closed  func()
	min     bool

	root, opening    string
	remoteAuth       string
	missing, skipped []string
	files            []cli.Target
	first, restore   bool
	skipRecovery     bool
	switched, dirty  bool
	shutDown         bool
	approved         func(quitApproval)
	canceled         func()
	asked, commits   int
	active, redraws  int
	revision         int
}

func makeWindowTestApp(opts Options) *windowTestApp {
	a := &windowTestApp{}
	a.opts = opts
	a.activate = func() { a.events = append(a.events, "activate") }
	a.quit = func() { a.events = append(a.events, "quit") }
	a.relaunch = func() { a.events = append(a.events, "relaunch") }
	a.makeWindow = func(_ windowHost, _ Options, options mygo.WindowOptions) *appWindow {
		w := &windowTestWindow{opts: options}
		a.created = append(a.created, w)
		return &appWindow{win: w, wb: w}
	}
	return a
}

func (w *windowTestWindow) Bounds() mygo.Rectangle {
	return mygo.Rectangle{X: w.opts.X, Y: w.opts.Y, Width: w.opts.Width, Height: w.opts.Height}
}
func (w *windowTestWindow) Show()             {}
func (w *windowTestWindow) IsMinimized() bool { return w.min }
func (w *windowTestWindow) Invalidate()       { w.redraws++ }

func (w *windowTestWindow) Restore() {
	w.min = false
	w.events = append(w.events, "restore")
}

func (w *windowTestWindow) Focus() {
	w.events = append(w.events, "focus")
	w.focused()
}

func (w *windowTestWindow) OnFocus(fn func()) func()  { w.focused = fn; return func() {} }
func (w *windowTestWindow) OnClosed(fn func()) func() { w.closed = fn; return func() {} }

func (w *windowTestWindow) startWindow(startup windowStartup) {
	w.first, w.restore, w.skipRecovery = startup.first, startup.restoreRecent, startup.skipStandaloneRecovery
}
func (w *windowTestWindow) becameActive()      { w.active++ }
func (w *windowTestWindow) hasWorkspace() bool { return w.root != "" || w.opening != "" }
func (w *windowTestWindow) workspaceRoot() string {
	if w.opening != "" {
		return w.opening
	}
	return w.root
}
func (w *windowTestWindow) hasFolder(root string) bool {
	return sameFolder(w.root, root) || sameFolder(w.opening, root)
}

func (w *windowTestWindow) remoteAuthority() string { return w.remoteAuth }

func (w *windowTestWindow) openRemoteAuthority(authority string, files []cli.Target) {
	w.remoteAuth = authority
	w.openCLIFiles(files)
}

func (w *windowTestWindow) openFolderWithFiles(root string, files []cli.Target, switched bool) {
	w.opening, w.switched = root, switched
	w.openCLIFiles(files)
}

func (w *windowTestWindow) openCLIFiles(files []cli.Target) { w.files = append(w.files, files...) }
func (w *windowTestWindow) showMissingPaths(paths []string) {
	w.missing = append(w.missing, paths...)
}
func (w *windowTestWindow) showSkippedFolders(paths []string) {
	w.skipped = append(w.skipped, paths...)
}

func (w *windowTestWindow) canCloseImmediately() bool { return !w.dirty }
func (w *windowTestWindow) shutdown()                 { w.shutDown = true }

func (w *windowTestWindow) askQuitApproval(approved func(quitApproval), canceled func()) {
	w.asked++
	w.approved, w.canceled = approved, canceled
}

func (w *windowTestWindow) approve() {
	revision := w.revision
	w.approved(quitApproval{
		valid: func() bool { return revision == w.revision },
		commit: func() {
			w.commits++
			w.dirty = false
		},
	})
}

func TestAppRoutesFoldersFilesAndDuplicates(t *testing.T) {
	first, second := appTestFolder(t), appTestFolder(t)
	file := cli.Target{Path: filepath.Join(first, "file"), Line: 2, Column: 3}
	a := makeWindowTestApp(Options{Open: appTestFolder(t)})
	a.Start(cli.Request{Folders: []string{first, second}, Files: []cli.Target{file}})
	if len(a.created) != 2 {
		t.Fatalf("created %d windows for two startup targets", len(a.created))
	}
	w1, w2 := a.created[0], a.created[1]
	if w1.opening != first || w2.opening != second || !slices.Equal(w1.files, []cli.Target{file}) || len(w2.files) != 0 {
		t.Fatalf("folders or mixed files reached the wrong window: %+v, %+v", w1, w2)
	}
	if w1.restore || !w1.first || w2.first || w1.opts.StateKey != "main" || w2.opts.StateKey != "" ||
		w2.opts.X-w1.opts.X != theme.WindowOffset || w2.opts.Y-w1.opts.Y != theme.WindowOffset {
		t.Fatal("startup paths must reuse the first window and only that window owns startup state")
	}
	w2.min = true
	a.Open(cli.Request{Folders: []string{second}, Files: []cli.Target{file}})
	if len(a.created) != 2 || a.active().wb != w2 || !slices.Equal(w2.events, []string{"restore", "focus"}) ||
		!slices.Equal(w2.files, []cli.Target{file}) {
		t.Fatal("an in-flight workspace should receive the later request and restore before focus")
	}
	w1.root, w1.opening = first, ""
	a.Open(cli.Request{Folders: []string{first}})
	if len(a.created) != 2 || a.active().wb != w1 {
		t.Fatal("an open workspace should receive focus without creating a window")
	}
	other := cli.Target{Path: filepath.Join(first, "other")}
	third := cli.Target{Path: filepath.Join(first, "third")}
	a.Open(cli.Request{Files: []cli.Target{other, third}})
	if len(a.created) != 2 || a.active().wb != w1 || !slices.Equal(w1.files, []cli.Target{file, other, third}) ||
		!slices.Equal(w2.files, []cli.Target{file}) {
		t.Fatal("a files-only request should open both files in the most recently active window")
	}
}

func TestAppRoutesFilesWithNoWindow(t *testing.T) {
	a := makeWindowTestApp(Options{})
	a.Start(cli.Request{})
	a.created[0].closed()

	file := cli.Target{Path: filepath.Join(appTestFolder(t), "file")}
	a.Open(cli.Request{Files: []cli.Target{file}})
	if len(a.created) != 2 || a.active().wb != a.created[1] || !slices.Equal(a.created[1].files, []cli.Target{file}) {
		t.Fatal("a files-only request without an active window should open the file in a new window")
	}
}

func TestAppRoutesReuseEmptyAndMissing(t *testing.T) {
	a := makeWindowTestApp(Options{})
	a.Start(cli.Request{})
	w1 := a.created[0]
	if !w1.first || !w1.restore {
		t.Fatal("argument-free startup must restore the last workspace")
	}
	a.Open(cli.Request{NewWindow: true})
	if len(a.created) != 2 || a.created[1].first || a.created[1].restore {
		t.Fatal("new empty windows must skip first-window setup and restoration")
	}
	w2 := a.created[1]
	w1.Focus()
	dir, skipped, missing := appTestFolder(t), appTestFolder(t), "/missing"
	file := cli.Target{Path: filepath.Join(dir, "file")}
	a.Open(cli.Request{ReuseWindow: true, Folders: []string{dir, skipped}, Files: []cli.Target{file}, Missing: []string{missing}})
	if len(a.created) != 2 || !w1.switched || w1.opening != dir || !slices.Equal(w1.files, []cli.Target{file}) ||
		!slices.Equal(w1.skipped, []string{skipped}) || !slices.Equal(w1.missing, []string{missing}) {
		t.Fatal("reuse must keep all changes in the most recently active window")
	}
	a.Open(cli.Request{ReuseWindow: true, Files: []cli.Target{file}})
	if len(a.created) != 2 || len(w1.files) != 2 {
		t.Fatal("reuse should open files as tabs in the same window")
	}
	a.Open(cli.Request{})
	if len(a.created) != 2 || a.active().wb != w1 {
		t.Fatal("an empty request should focus the most recently active window")
	}
	w1.closed()
	if !w1.shutDown || a.active().wb != w2 || w2.active != 2 {
		t.Fatal("closing the active window should restore the next most recent window and menu")
	}
	w2.closed()
	a.Open(cli.Request{})
	if len(a.created) != 3 || a.created[2].first || a.created[2].opts.StateKey != "" {
		t.Fatal("an empty request with no remaining window should create an ordinary new window")
	}
}

func TestAppOpenFolderInNewWindow(t *testing.T) {
	a := makeWindowTestApp(Options{})
	a.Start(cli.Request{})
	initial := a.created[0]
	dir := appTestFolder(t)

	a.openFolderInNewWindow(dir)
	if len(a.created) != 2 {
		t.Fatalf("created %d windows, want 2", len(a.created))
	}
	opened := a.created[1]
	if initial.hasWorkspace() || opened.opening != dir || opened.switched ||
		a.active().wb != opened || !slices.Equal(opened.events, []string{"focus"}) {
		t.Fatal("a new window should open the requested folder and receive focus")
	}

	opened.root, opened.opening = dir, ""
	initial.Focus()
	a.openFolderInNewWindow(dir)
	if len(a.created) != 2 || a.active().wb != opened || !slices.Equal(opened.events, []string{"focus", "focus"}) {
		t.Fatal("the window that already has the folder should receive focus")
	}
}

func TestAppStartupOverridesAndQueuedRequest(t *testing.T) {
	folder := appTestFolder(t)
	for _, tc := range []struct {
		name         string
		req          cli.Request
		folder       string
		missing      int
		skipRecovery bool
	}{
		{name: "environment opens first", folder: folder},
		{name: "new opens empty", req: cli.Request{NewWindow: true}, skipRecovery: true},
		{name: "missing skips environment and recent", req: cli.Request{Missing: []string{"/missing"}}, missing: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := makeWindowTestApp(Options{Open: folder})
			a.Open(cli.Request{NewWindow: true})
			if len(a.created) != 0 {
				t.Fatal("a request during launch must wait for the first window")
			}
			a.Start(tc.req)
			if len(a.created) != 2 {
				t.Fatalf("created %d windows after startup and queued request", len(a.created))
			}
			w := a.created[0]
			if !w.first || w.restore || w.opening != tc.folder || len(w.missing) != tc.missing ||
				w.skipRecovery != tc.skipRecovery {
				t.Fatal("startup override was not applied to the first window")
			}
		})
	}
}

func TestAppCoordinatesQuitAcrossWindows(t *testing.T) {
	a := makeWindowTestApp(Options{})
	a.Start(cli.Request{})
	a.newWindow()
	a.newWindow()
	w1, w2, w3 := a.created[0], a.created[1], a.created[2]
	w1.dirty, w2.dirty, w3.dirty = true, true, true
	a.beforeQuit(&mygo.QuitEvent{})
	if w1.asked != 1 || w2.asked != 0 || w3.asked != 0 || a.active().wb != w1 {
		t.Fatal("quit must focus and ask just the first dirty window")
	}
	w1.approve()
	if w1.commits != 0 || w2.asked != 1 || w3.asked != 0 {
		t.Fatal("quit must wait for every window before applying any discard")
	}
	w2.canceled()
	if a.quitting != nil || slices.Contains(a.events, "quit") || w1.commits != 0 || w3.asked != 0 {
		t.Fatal("a cancel must abort quit and preserve all windows and uncommitted edits")
	}
	a.beforeQuit(&mygo.QuitEvent{})
	for a.quitting != nil && a.quitting.waiting != nil {
		a.quitting.waiting.wb.(*windowTestWindow).approve()
	}
	if !slices.Contains(a.events, "quit") || w1.commits != 0 || w2.commits != 0 || w3.commits != 0 {
		t.Fatal("the final native quit should be requested only after every approval")
	}
	a.beforeQuit(&mygo.QuitEvent{})
	if w1.commits != 1 || w2.commits != 1 || w3.commits != 1 {
		t.Fatal("approving every window must commit all changes and invoke quit once")
	}
}

func TestQuitRechecksEditsBeforeCommittingAnyWindow(t *testing.T) {
	a := makeWindowTestApp(Options{})
	a.Start(cli.Request{})
	a.newWindow()
	w1, w2 := a.created[0], a.created[1]
	w1.dirty, w2.dirty = true, true
	a.beforeQuit(&mygo.QuitEvent{})
	w1.approve()
	w2.approve()
	w2.revision++
	a.beforeQuit(&mygo.QuitEvent{})
	if w1.asked != 1 || w2.asked != 2 || w1.commits != 0 || w2.commits != 0 {
		t.Fatal("editing after approval must ask again without discarding any edits")
	}
	w2.canceled()
	if a.quitting != nil || w1.commits != 0 || w2.commits != 0 {
		t.Fatal("canceling the second confirmation must preserve all windows")
	}
}

func TestAppSessionEndingShutsDownEveryWindow(t *testing.T) {
	a := makeWindowTestApp(Options{})
	a.Start(cli.Request{})
	a.newWindow()
	for _, w := range a.created {
		w.dirty = true
	}
	a.beforeQuit(&mygo.QuitEvent{SessionEnding: true})
	for _, w := range a.created {
		if !w.shutDown || w.asked != 0 {
			t.Fatal("OS session ending must synchronously close even dirty windows")
		}
	}
}

func TestWindowShutdownUnsubscribes(t *testing.T) {
	updates := &fakeUpdates{}
	w := New(Options{Updates: updates})
	var localeOff, invalidations int
	w.stopLocale = func() { localeOff++ }
	w.watchUpdates(func() { invalidations++ })
	scheduled := updates.change
	scheduled()
	w.shutdown()
	w.shutdown()
	scheduled()
	if localeOff != 1 || updates.change != nil || w.ctx.Err() == nil || invalidations != 1 {
		t.Fatal("a closed window should cancel its watchers, unregister listeners and ignore an already queued notification")
	}
}

func TestAppPlaceNewWindow(t *testing.T) {
	primary := mygo.Display{
		Primary:  true,
		Bounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		WorkArea: mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1032},
	}
	left := mygo.Display{
		Bounds:   mygo.Rectangle{X: -1920, Y: 0, Width: 1920, Height: 1080},
		WorkArea: mygo.Rectangle{X: -1920, Y: 0, Width: 1920, Height: 1032},
	}

	t.Run("minimized active window centers second window instead of cascading off-screen", func(t *testing.T) {
		a := makeWindowTestApp(Options{})
		a.displays = func() []mygo.Display { return []mygo.Display{primary} }
		a.Start(cli.Request{Files: []cli.Target{{Path: "/a.txt"}}})
		w1 := a.created[0]
		w1.min = true
		w1.opts.X, w1.opts.Y, w1.opts.Width, w1.opts.Height = -32000, -32000, 160, 28

		file := cli.Target{Path: "/b.txt"}
		a.Open(cli.Request{NewWindow: true, Files: []cli.Target{file}})
		if len(a.created) != 2 {
			t.Fatalf("created %d windows, want 2", len(a.created))
		}
		w2 := a.created[1]
		if a.active().wb != w2 || !slices.Equal(w2.files, []cli.Target{file}) {
			t.Fatal("a new-window files request should open the file in the focused new window")
		}
		if w2.opts.X != 0 || w2.opts.Y != 0 {
			t.Fatalf("second window placed at (%d, %d), want centered (0, 0)", w2.opts.X, w2.opts.Y)
		}
	})

	t.Run("minimized active falls back to older visible window", func(t *testing.T) {
		a := makeWindowTestApp(Options{})
		a.displays = func() []mygo.Display { return []mygo.Display{primary} }
		a.Start(cli.Request{})
		w1 := a.created[0]
		w1.opts.X, w1.opts.Y = 100, 80

		a.newWindow()
		w2 := a.created[1]
		w2.min = true
		w2.opts.X, w2.opts.Y, w2.opts.Width, w2.opts.Height = -32000, -32000, 160, 28

		a.newWindow()
		w3 := a.created[2]
		if w3.opts.X != 100+theme.WindowOffset || w3.opts.Y != 80+theme.WindowOffset {
			t.Fatalf("third window placed at (%d, %d), want (%d, %d)",
				w3.opts.X, w3.opts.Y, 100+theme.WindowOffset, 80+theme.WindowOffset)
		}
	})

	t.Run("off-screen non-minimized window is skipped", func(t *testing.T) {
		a := makeWindowTestApp(Options{})
		a.displays = func() []mygo.Display { return []mygo.Display{primary} }
		a.Start(cli.Request{})
		w1 := a.created[0]
		w1.opts.X, w1.opts.Y = -32000, -32000

		a.newWindow()
		w2 := a.created[1]
		if w2.opts.X != 0 || w2.opts.Y != 0 {
			t.Fatalf("second window placed at (%d, %d), want centered (0, 0)", w2.opts.X, w2.opts.Y)
		}
	})

	t.Run("maximized windows border overhang cascades inside display work area", func(t *testing.T) {
		a := makeWindowTestApp(Options{})
		a.displays = func() []mygo.Display { return []mygo.Display{primary} }
		a.Start(cli.Request{})
		w1 := a.created[0]
		w1.opts.X, w1.opts.Y, w1.opts.Width, w1.opts.Height = -8, -8, 1936, 1048

		a.newWindow()
		w2 := a.created[1]
		wantX, wantY := -8+theme.WindowOffset, -8+theme.WindowOffset
		if w2.opts.X != wantX || w2.opts.Y != wantY {
			t.Fatalf("second window placed at (%d, %d), want (%d, %d)", w2.opts.X, w2.opts.Y, wantX, wantY)
		}
	})

	t.Run("bottom-right cascade clamps into display work area", func(t *testing.T) {
		a := makeWindowTestApp(Options{})
		a.displays = func() []mygo.Display { return []mygo.Display{primary} }
		a.Start(cli.Request{})
		w1 := a.created[0]
		w1.opts.X, w1.opts.Y = 700, 300

		a.newWindow()
		w2 := a.created[1]
		wantX := primary.WorkArea.Width - theme.WindowWidth
		wantY := primary.WorkArea.Height - theme.WindowHeight
		if w2.opts.X != wantX || w2.opts.Y != wantY {
			t.Fatalf("clamped window placed at (%d, %d), want (%d, %d)", w2.opts.X, w2.opts.Y, wantX, wantY)
		}
	})

	t.Run("secondary negative-coordinate display keeps cascade on that display", func(t *testing.T) {
		a := makeWindowTestApp(Options{})
		a.displays = func() []mygo.Display { return []mygo.Display{primary, left} }
		a.Start(cli.Request{})
		w1 := a.created[0]
		w1.opts.X, w1.opts.Y = -1800, 100

		a.newWindow()
		w2 := a.created[1]
		wantX, wantY := -1800+theme.WindowOffset, 100+theme.WindowOffset
		if w2.opts.X != wantX || w2.opts.Y != wantY {
			t.Fatalf("secondary-display window placed at (%d, %d), want (%d, %d)", w2.opts.X, w2.opts.Y, wantX, wantY)
		}
	})

	t.Run("high-dpi compact work area fits window height", func(t *testing.T) {
		compact := mygo.Display{
			Primary:  true,
			Bounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 720},
			WorkArea: mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 672},
		}
		a := makeWindowTestApp(Options{})
		a.displays = func() []mygo.Display { return []mygo.Display{compact} }
		a.Start(cli.Request{})
		w1 := a.created[0]
		w1.min = true
		w1.opts.X, w1.opts.Y = -21333, -21333

		a.newWindow()
		w2 := a.created[1]
		if w2.opts.X != 0 || w2.opts.Y != 0 || w2.opts.Width != 1280 || w2.opts.Height != 672 {
			t.Fatalf("compact window opts = (%d,%d %dx%d), want (0,0 1280x672)",
				w2.opts.X, w2.opts.Y, w2.opts.Width, w2.opts.Height)
		}
	})
}

func TestAppRemembersOpenWindowsAtQuit(t *testing.T) {
	dir := t.TempDir()
	a := makeWindowTestApp(Options{StateDir: dir})
	a.Start(cli.Request{})
	a.newWindow()
	a.newWindow()
	w1, w2, w3 := a.created[0], a.created[1], a.created[2]
	first, second := appTestFolder(t), appTestFolder(t)
	w1.root, w3.opening = first, second
	w1.Focus()
	a.beforeQuit(&mygo.QuitEvent{})
	if got := session.OpenWindows(dir); !slices.Equal(got, []string{second, first}) {
		t.Fatalf("remembered windows = %v; want workspace windows from least to most recently active", got)
	}

	w2.root = appTestFolder(t)
	w2.dirty = true
	a.beforeQuit(&mygo.QuitEvent{})
	if got := session.OpenWindows(dir); len(got) != 2 {
		t.Fatalf("a quit waiting for approval must not record windows, got %v", got)
	}
	a.quitting.waiting.wb.(*windowTestWindow).approve()
	a.beforeQuit(&mygo.QuitEvent{})
	if got := session.OpenWindows(dir); !slices.Equal(got, []string{second, first, w2.root}) {
		t.Fatalf("remembered windows after approval = %v", got)
	}

	w1.root, w2.root, w3.opening = "", "", ""
	a.beforeQuit(&mygo.QuitEvent{SessionEnding: true})
	if got := session.OpenWindows(dir); len(got) != 0 {
		t.Fatalf("windows without a folder must clear the record, got %v", got)
	}
}

func TestAppRemembersLastClosedWindow(t *testing.T) {
	dir := t.TempDir()
	a := makeWindowTestApp(Options{StateDir: dir})
	a.Start(cli.Request{})
	a.newWindow()
	w1, w2 := a.created[0], a.created[1]
	first, second := appTestFolder(t), appTestFolder(t)
	w1.root, w2.root = first, second
	w1.closed()
	w2.closed()
	a.beforeQuit(&mygo.QuitEvent{})
	if got := session.OpenWindows(dir); !slices.Equal(got, []string{second}) {
		t.Fatalf("remembered windows = %v; want the window whose closing quit the app", got)
	}

	a.newWindow()
	a.created[2].closed()
	a.beforeQuit(&mygo.QuitEvent{})
	if got := session.OpenWindows(dir); len(got) != 0 {
		t.Fatalf("closing a last window without a folder must clear the record, got %v", got)
	}
}

func TestAppReopenWindows(t *testing.T) {
	a := makeWindowTestApp(Options{})
	a.Start(cli.Request{})
	a.Open(cli.Request{NewWindow: true})
	first, second, third := appTestFolder(t), appTestFolder(t), appTestFolder(t)
	w1, w2 := a.created[0], a.created[1]
	w2.root = second

	a.reopenWindows(w1, []string{first, second, third})
	if len(a.created) != 3 {
		t.Fatalf("created %d windows; want one more for the folder not yet open", len(a.created))
	}
	w3 := a.created[2]
	if w1.opening != first || w1.switched || w3.opening != third || w3.first || w3.restore {
		t.Fatal("the first folder must open in the empty startup window and each other in a new window")
	}
	if a.active().wb != w3 {
		t.Fatal("the most recently active folder must end up focused")
	}

	a.reopenWindows(w1, []string{appTestFolder(t)})
	if len(a.created) != 4 || a.created[3].opening == "" || w1.opening != first {
		t.Fatal("a startup window that already has a folder must keep it")
	}
}

func appTestFolder(t *testing.T) string {
	t.Helper()
	return canonicalFolder(t.TempDir())
}
