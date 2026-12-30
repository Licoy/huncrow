package app

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/pythonenv"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/termsvc"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/vscodeimport"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/internal/wsl"
	"github.com/Licoy/huncrow/locales"
)

// termSession is a terminal session of the bottom panel: a shell, and its
// capsule beside the panel's sections.
type termSession struct {
	id int
	// term is the terminal, nil while it starts.
	term *terminal.Terminal
	// theme is the palette theme last applied to term so SetTheme runs only on change.
	theme *terminal.Theme
	// shell is the shell's name; title the title the program set, ""
	// until it sets one; name the user's, "" until they rename it.
	shell, title, name string
	// shellID and shellPath identify the resolved shell dialect for quoting.
	shellID, shellPath string
	// dir is the folder the shell started in.
	dir string
	// pythonEnv records the Python interpreter path this session was configured
	// for (empty for generic sessions); pythonRunEnv carries optional activation
	// metadata applied on startup.
	pythonEnv    string
	pythonRunEnv *pythonenv.Env
	// remote is true when this session runs over a remote SSH PTY.
	remote    bool
	remotePTY *remotessh.RemotePTYConn
	// wslDistro identifies an explicitly targeted WSL distribution.
	wslDistro string
	// shellOverride starts the session with the given terminal.shell value,
	// such as "wsl:<distro>", instead of the setting.
	shellOverride string
	autoRoot      string // Set only for a session restored automatically.
	// exited tells that the program ended, with code; closed that the
	// session closed.
	exited, closed bool
	code           int
	// send is typed into the terminal once it starts; sendForShell formats a
	// shell-specific command once the terminal's actual shell is known.
	send         []byte
	sendForShell func(shellID, shellPath string) ([]byte, error)
	// startCancel aborts in-flight startup work (shell env, proxy, remote PTY)
	// if the session closes before its terminal attaches.
	startCancel context.CancelFunc
	view        ui.Handle
	controls    *conPTYControls
}

func (s *termSession) cancelStart() {
	if s.startCancel != nil {
		s.startCancel()
		s.startCancel = nil
	}
}

func (s *termSession) closeHandle(syncClose bool) {
	s.closed = true
	s.cancelStart()
	term, pty := s.term, s.remotePTY
	s.term, s.remotePTY = nil, nil
	if term != nil {
		if syncClose {
			_ = term.Close()
		} else {
			go func() { _ = term.Close() }()
		}
	} else if pty != nil {
		if syncClose {
			_ = pty.Close()
		} else {
			go func() { _ = pty.Close() }()
		}
	}
}

// label is the session's capsule's text: the user's name, else the
// program's title, else the shell's name.
func (s *termSession) label() string {
	switch {
	case s.name != "":
		return s.name
	case s.title != "":
		return s.title
	case s.shell != "":
		return s.shell
	}
	return locales.PanelTerminal()
}

// termState is the terminal sessions of the bottom panel.
type termState struct {
	sessions []*termSession
	// active is the id of the session the panel shows, 0 for none.
	active int
	nextID int
	// focus gives the active session's view the focus as it shows next.
	focus bool
	// rename is the capsule being renamed, nil for none.
	rename *termRename
	// envIgnored tracks the roots already reported while restricted.
	envIgnored map[string]bool

	shells        []termsvc.Shell
	defaultShell  termsvc.Shell
	shellsLoaded  bool
	shellsLoading bool
	shellsGen     uint64
	// startFn overrides startTerminal in tests without spawning a PTY.
	startFn func(*termSession, func() error)
	// newRemoteTermFn overrides terminal.New for remote PTY tests.
	newRemoteTermFn func(terminal.Options) (*terminal.Terminal, error)
	// viewFn overrides terminal.View in tests without loading libghostty-vt.
	viewFn func(*ui.Context, *theme.Palette, *termSession, string) ui.Element
}

// termRename is a capsule's name being typed.
type termRename struct {
	id       int
	text     string
	input    ui.Handle
	focused  bool
	selected bool
}

func (t *termState) session(id int) *termSession {
	for _, s := range t.sessions {
		if s.id == id {
			return s
		}
	}
	return nil
}

func (t *termState) current() *termSession { return t.session(t.active) }

// termFocused tells whether the active session's terminal has the focus.
func (w *Workbench) termFocused(c *ui.Context) bool {
	s := w.term.current()
	return s != nil && w.bottomOpen && w.section == sectionTerminal && s.view.Focused(c)
}

// toggleTerminal shows the terminal in the bottom panel with the focus, a
// session started if none is; or hides the panel when the terminal already
// has the focus.
func (w *Workbench) toggleTerminal() {
	if w.bottomOpen && w.section == sectionTerminal && len(w.term.sessions) > 0 && w.termHasFocus {
		w.bottomOpen, w.bottomMax = false, false
		return
	}
	w.showTerminal()
}

// toggleTerminalButton handles clicks on the rail's terminal button: hides
// the panel if the terminal is already open with a session, else shows it.
func (w *Workbench) toggleTerminalButton() {
	if w.bottomOpen && w.section == sectionTerminal && len(w.term.sessions) > 0 {
		w.bottomOpen, w.bottomMax = false, false
		return
	}
	w.showTerminal()
}

// showTerminal shows the terminal in the bottom panel and gives it the
// focus, starting a session if none is.
func (w *Workbench) showTerminal() {
	w.bottomOpen, w.section = true, sectionTerminal
	if len(w.term.sessions) == 0 {
		w.newTerminal("")
		return
	}
	w.term.focus = true
}

// termDir is where a session starts by default: the active tab's workspace
// folder root (when inside a multi-root workspace), else the primary workspace
// root, else the home folder injected by main.
func (w *Workbench) termDir() string {
	if w.ws != nil {
		if t := w.activeTab(); t != nil && t.path != "" {
			if root := w.ws.RootFor(t.path); root != "" {
				return root
			}
		}
		return w.ws.Root()
	}
	if w.isRemote() && w.remote.session != nil {
		return w.defaultRemotePickerDir()
	}
	return w.opts.HomeDir
}

// processEnv returns the process environment, preferring the injected hook.
func (w *Workbench) processEnv() []string {
	if w.opts.Environ != nil {
		return w.opts.Environ()
	}
	return os.Environ()
}

// newTerminal starts a session in dir, the default folder when "", and
// shows it with the focus.
func (w *Workbench) newTerminal(dir string) *termSession {
	return w.newTerminalSession(dir, false)
}

// newTerminalWithShell starts a session in dir (the default folder when "")
// using override as its terminal.shell setting and shows it with the focus.
func (w *Workbench) newTerminalWithShell(dir, override string) *termSession {
	return w.startNewTerminalSession(dir, override, false)
}

// newTerminalCommand starts a new terminal session executing command directly
// in dir with env (falling back to the login shell environment when env is nil).
func (w *Workbench) newTerminalCommand(dir, title string, command, env []string) *termSession {
	if dir == "" {
		dir = w.termDir()
	}
	t := &w.term
	t.nextID++
	s := &termSession{id: t.nextID, dir: dir, name: title}
	t.sessions = append(t.sessions, s)
	t.active, t.focus = s.id, true
	w.bottomOpen, w.section = true, sectionTerminal

	cmd := slices.Clone(command)
	customEnv := slices.Clone(env)
	inherited := w.processEnv()
	resolveLoginEnv := w.loginEnvFunc()
	goos := w.goos
	windowCtx := w.ctx
	if windowCtx == nil {
		windowCtx = context.Background()
	}
	startCtx, cancelStart := context.WithCancel(windowCtx)
	s.startCancel = cancelStart
	proxy := w.opts.Proxy
	initTheme := w.terminalTheme(w.currentPalette())
	o := terminal.Options{
		Dir:              dir,
		Font:             w.termFont(),
		Theme:            initTheme,
		DarkTheme:        initTheme,
		Transparent:      true, // The panel fills it.
		NoExitMessage:    true,
		NoClipboardWrite: true,
		OpenLink:         func(link string) bool { return w.openTerminalLink(s, link) },
		MinimumContrast:  theme.TerminalMinContrast,
		Padding:          terminal.Padding{X: theme.TerminalPadX, Y: theme.TerminalPadY},
		OnTitle: func(title string) {
			w.updateLive(func() {
				if !s.closed {
					s.title = title
				}
			})
		},
		OnExit: func(code int) { w.updateLive(func() { w.termExited(s, code) }) },
		OnKey:  func(mods ui.Modifiers, key ui.Key) bool { return w.termKey(s, mods, key) },
	}
	if needsConPTYControls() {
		o = w.withConPTYControls(s, o)
	}
	go func() {
		defer cancelStart()
		if len(customEnv) == 0 {
			customEnv, _ = resolveLoginEnv(startCtx)
			if len(customEnv) == 0 {
				customEnv = inherited
			}
		}
		o.Command = cmd
		effective, err := terminalProxyEnvironment(startCtx, terminalProxySnapshot(proxy), customEnv)
		var term *terminal.Terminal
		if err == nil {
			o.Env = blankInherited(effective, inherited, goos)
			term, err = terminal.New(o)
		}
		w.update(func() {
			s.startCancel = nil
			if s.closed {
				if term != nil {
					go func() { _ = term.Close() }()
				}
				w.dropSession(s)
				return
			}
			if err != nil {
				msg := locales.TerminalStartFailed(err.Error())
				w.logf(outputApp, true, msg)
				w.toast(msg)
				w.dropSession(s)
				return
			}
			shellName := title
			if shellName == "" && len(cmd) > 0 {
				shellName = filepath.Base(cmd[0])
			}
			s.term, s.shell, s.theme = term, shellName, initTheme
			if cur := w.terminalTheme(w.currentPalette()); cur != s.theme {
				s.theme = cur
				term.SetTheme(cur, cur)
			}
			w.logf(outputApp, false, locales.OutputTerminalStarted(s.shell, s.dir))
		})
	}()
	return s
}

func (w *Workbench) newTerminalSession(dir string, automatic bool) *termSession {
	return w.startNewTerminalSession(dir, "", automatic)
}

func (w *Workbench) startNewTerminalSession(dir, override string, automatic bool) *termSession {
	if dir == "" {
		dir = w.termDir()
	}
	t := &w.term
	t.nextID++
	s := &termSession{id: t.nextID, dir: dir, shellOverride: override}
	t.sessions = append(t.sessions, s)
	t.active, t.focus = s.id, true
	w.bottomOpen, w.section = true, sectionTerminal
	var check func() error
	if automatic {
		s.autoRoot = dir
		check = w.trustGuard()
	}
	if t.startFn != nil {
		t.startFn(s, check)
	} else {
		w.startTerminal(s, check)
	}
	return s
}

// termFont is the terminal's font as the settings size it.
func (w *Workbench) termFont() terminal.Font {
	size := w.set.TerminalFontSize
	if size <= 0 {
		size = theme.FontCode
	}
	return terminal.Font{Family: theme.TerminalFont, Size: size}
}

type terminalEnvironment struct {
	dir, version, goos string
	inherited          []string
	user, project      map[string]string
	pythonEnv          *pythonenv.Env
	proxy              netproxy.Snapshot
}

func (e terminalEnvironment) resolve(base []string, project map[string]string) []string {
	cwd := e.dir
	if target, ok := wsl.ParsePath(cwd); ok {
		cwd = target.LinuxPath
	}
	return termsvc.SessionEnv(base, cwd, e.version, e.user, project)
}

type terminalLaunch struct {
	command, env []string
	cleanup      func() error
}

func (e terminalEnvironment) prepare(ctx context.Context, shell termsvc.Shell, base []string) (terminalLaunch, error) {
	launch := terminalLaunch{command: append([]string{shell.Path}, shell.Args...)}
	effective := e.resolve(base, e.project)
	if e.pythonEnv != nil {
		effective = pythonenv.ApplyActivationEnv(effective, *e.pythonEnv, e.goos)
	}
	namedWSL := strings.HasPrefix(shell.ID, "wsl:")
	if shell.ID == "wsl" || namedWSL {
		if e.proxy.Config.Terminal {
			return e.prepareWSL(ctx, launch, effective)
		}
		launch.env = blankInherited(effective, e.inherited, e.goos)
		if namedWSL {
			launch.env = termsvc.ForwardToWSL(launch.env, e.wslKeys(launch.env))
		}
		return launch, nil
	}

	var err error
	effective, err = terminalProxyEnvironment(ctx, e.proxy, effective)
	if err != nil {
		return terminalLaunch{}, err
	}
	if e.goos != "windows" && filepath.Base(shell.Path) == "zsh" {
		effective, launch.cleanup, err = termsvc.PrepareZshIntegration(ctx, effective)
		if err != nil {
			return terminalLaunch{}, err
		}
	}
	launch.env = blankInherited(effective, e.inherited, e.goos)
	return launch, nil
}

func (e terminalEnvironment) prepareWSL(ctx context.Context, launch terminalLaunch, base []string) (terminalLaunch, error) {
	effective, err := e.proxy.ChildEnv(ctx, base, netproxy.Terminal)
	if err != nil {
		return terminalLaunch{}, err
	}
	// Preserve the host spelling for the non-proxy variables shared with WSL.
	base = blankInherited(base, e.inherited, e.goos)
	base = termsvc.ForwardToWSL(base, e.wslKeys(base))
	// WSL sets SHELL from the selected guest user after importing WSLENV.
	login := []string{"/bin/sh", "-c", `exec "${SHELL:-/bin/sh}" -l`}
	env, guest := (wsl.ProxyEnvironment{Base: base, Effective: effective, Mode: e.proxy.Config.Mode}).Command(login)
	launch.command = slices.Concat(launch.command, wsl.CommandArgs("", "", guest...))
	launch.env = blankInherited(env, e.inherited, e.goos)
	// WSL looks up WSLENV and its listed variables by exact name. Keep the
	// canonical bridge entries as well as any aliases needed by MyGo's merge.
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "WSLENV", "HUNCROW_WSL_HTTP_PROXY", "HUNCROW_WSL_HTTPS_PROXY", "HUNCROW_WSL_ALL_PROXY", "HUNCROW_WSL_NO_PROXY":
			if !slices.Contains(launch.env, entry) {
				launch.env = append(launch.env, entry)
			}
		}
	}
	return launch, nil
}

func terminalProxySnapshot(proxy *netproxy.Service) netproxy.Snapshot {
	if proxy != nil {
		return proxy.Current()
	}
	return netproxy.Snapshot{}
}

func terminalProxyEnvironment(ctx context.Context, snapshot netproxy.Snapshot, base []string) ([]string, error) {
	if snapshot.Config.Terminal {
		return snapshot.ChildEnv(ctx, base, netproxy.Terminal)
	}
	return base, nil
}

func (e terminalEnvironment) wslKeys(env []string) []string {
	wanted := map[string]bool{"TERM_PROGRAM": true, "TERM_PROGRAM_VERSION": true, "COLORTERM": true}
	for name := range e.user {
		wanted[strings.ToUpper(name)] = true
	}
	for name := range e.project {
		wanted[strings.ToUpper(name)] = true
	}
	keys := make([]string, 0, len(wanted))
	for _, entry := range env {
		name, key := envEntryKey(entry, true)
		if wanted[key] {
			keys = append(keys, name)
		}
	}
	return keys
}

// openRemoteTerminal starts a remote SSH PTY terminal in dir (defaulting to
// the active remote workspace root or remote home directory).
func (w *Workbench) openRemoteTerminal(dir string) *termSession {
	if !w.isRemote() || w.remote.session == nil {
		return nil
	}
	return w.newTerminal(dir)
}

// startTerminal starts s's shell in the background: the shell of the
// settings, in the login shell's environment.
func (w *Workbench) startTerminal(s *termSession, check func() error) {
	if s.remote || (w.isRemote() && s.shellOverride == "" && s.pythonEnv == "") {
		w.startRemoteTerminal(s, check)
		return
	}
	setting := w.set.TerminalShell
	if s.shellOverride != "" {
		setting = s.shellOverride
	}
	var pyEnvCopy *pythonenv.Env
	if s.pythonRunEnv != nil {
		cp := *s.pythonRunEnv
		pyEnvCopy = &cp
	}
	env := terminalEnvironment{
		dir: s.dir, version: mygo.App.Version(), goos: w.goos,
		inherited: w.processEnv(), user: maps.Clone(w.set.TerminalEnv),
		pythonEnv: pyEnvCopy,
	}
	proxy := w.opts.Proxy
	base := w.gitEnv.env
	resolveLoginEnv := w.loginEnvFunc()
	windowCtx := w.ctx
	if windowCtx == nil {
		windowCtx = context.Background()
	}
	startCtx, cancelStart := context.WithCancel(windowCtx)
	s.startCancel = cancelStart
	ws, trust := w.ws, w.trust.ctx
	var root string
	if ws != nil {
		if r := ws.RootFor(env.dir); r != "" {
			root = r
		} else {
			root = ws.Root()
		}
	}
	guard := w.trustGuard()

	initTheme := w.terminalTheme(w.currentPalette())
	o := terminal.Options{
		Dir:              env.dir,
		Font:             w.termFont(),
		Theme:            initTheme,
		DarkTheme:        initTheme,
		Transparent:      true, // The panel fills it.
		ShellIntegration: true,
		NoExitMessage:    true,
		NoClipboardWrite: true,
		OpenLink:         func(link string) bool { return w.openTerminalLink(s, link) },
		MinimumContrast:  theme.TerminalMinContrast,
		Padding:          terminal.Padding{X: theme.TerminalPadX, Y: theme.TerminalPadY},
		OnTitle: func(title string) {
			w.updateLive(func() {
				if !s.closed {
					s.title = title
				}
			})
		},
		OnExit: func(code int) { w.updateLive(func() { w.termExited(s, code) }) },
		OnKey:  func(mods ui.Modifiers, key ui.Key) bool { return w.termKey(s, mods, key) },
	}
	if needsConPTYControls() {
		o = w.withConPTYControls(s, o)
	}
	go func() {
		defer cancelStart()
		if len(base) == 0 {
			base, _ = resolveLoginEnv(startCtx)
			if len(base) == 0 {
				base = env.inherited
			}
		}
		workspaceEnv, ignored, readErr := readTerminalWorkspaceEnv(root, env.goos, trust != nil)
		shell, workDir := termsvc.ForDir(setting, base, env.dir)
		if check != nil {
			if err := check(); err != nil {
				w.update(func() {
					s.startCancel = nil
					if !s.closed {
						w.dropSession(s)
						w.logf(outputApp, true, locales.TerminalStartFailed(err.Error()))
					}
				})
				return
			}
		} else if len(workspaceEnv) > 0 && guard() != nil {
			workspaceEnv, ignored = nil, true
		}
		launchCheck := check
		if launchCheck == nil && len(workspaceEnv) > 0 {
			launchCheck = guard
		}
		o.Dir = workDir
		env.proxy, env.project = terminalProxySnapshot(proxy), workspaceEnv
		launch, err := env.prepare(startCtx, shell, base)
		var term *terminal.Terminal
		if err == nil {
			o.Env, o.Command = launch.env, launch.command
			term, err = startPreparedTerminal(o, launch.cleanup, launchCheck)
		}
		var stopWindow, stopTrust func() bool
		if term != nil && (launch.cleanup != nil || len(workspaceEnv) > 0) {
			// The plugin can start a terminal that has no view yet.
			closePending := func() {
				if err := term.Close(); err != nil {
					slog.Error("close pending terminal", "error", err)
				}
			}
			if launch.cleanup != nil {
				stopWindow = context.AfterFunc(windowCtx, closePending)
			}
			if len(workspaceEnv) > 0 {
				stopTrust = context.AfterFunc(trust, closePending)
			}
		}
		w.update(func() {
			s.startCancel = nil
			if stopWindow != nil {
				stopWindow()
			}
			if stopTrust != nil {
				stopTrust()
			}
			if !w.shutDown && !s.closed && ws == w.ws {
				w.reportTerminalWorkspaceEnv(root, ignored, readErr)
			}
			if s.closed || len(workspaceEnv) > 0 && trust.Err() != nil &&
				(err == nil || !env.proxy.Config.Terminal && errors.Is(err, context.Canceled)) {
				if term != nil {
					go func() { _ = term.Close() }()
				}
				w.dropSession(s)
				return
			}
			if err != nil {
				msg := locales.TerminalStartFailed(err.Error())
				w.logf(outputApp, true, msg)
				w.toast(msg)
				w.dropSession(s)
				return
			}
			s.term, s.shell, s.shellID, s.shellPath, s.theme = term, termsvc.Title(shell), shell.ID, shell.Path, initTheme
			if distro, ok := strings.CutPrefix(shell.ID, "wsl:"); ok {
				s.wslDistro = distro
			}
			if cur := w.terminalTheme(w.currentPalette()); cur != s.theme {
				s.theme = cur
				term.SetTheme(cur, cur)
			}
			if len(s.send) > 0 {
				term.Send(s.send)
				s.send = nil
			}
			if s.sendForShell != nil {
				fn := s.sendForShell
				s.sendForShell = nil
				if data, fmtErr := fn(s.shellID, s.shellPath); fmtErr != nil {
					msg := locales.PythonRunFailed(fmtErr.Error())
					w.logf(outputApp, true, msg)
					w.toast(msg)
				} else if len(data) > 0 {
					term.Send(data)
				}
			}
			w.logf(outputApp, false, locales.OutputTerminalStarted(s.shell, s.dir))
		})
	}()
}

func startPreparedTerminal(o terminal.Options, cleanup func() error, check func() error) (*terminal.Terminal, error) {
	var term *terminal.Terminal
	var err error
	if check != nil {
		err = check()
	}
	if err == nil {
		term, err = terminal.New(o)
	}
	if cleanup != nil {
		if err != nil {
			cleanupZshIntegration(cleanup)
		} else {
			// New may defer starting zsh until its view appears. Keep .zshenv
			// available until the process exits or its pending start is closed.
			go func() {
				<-term.Done()
				cleanupZshIntegration(cleanup)
			}()
		}
	}
	return term, err
}

// startRemoteTerminal opens a remote PTY over the active remotessh.Session and
// attaches it to MyGo's native terminal view via terminal.Options.Conn.
// Automatic restored terminals enforce check (workspace trust); explicit
// user-initiated remote terminals pass WorkspaceID only when trusted so users
// can still open an interactive shell on an untrusted remote workspace without
// reading untrusted workspace settings.
func (w *Workbench) startRemoteTerminal(s *termSession, check func() error) {
	sess := w.remote.session
	if sess == nil {
		w.dropSession(s)
		return
	}
	if check != nil {
		if err := check(); err != nil {
			w.dropSession(s)
			w.logf(outputApp, true, locales.TerminalStartFailed(err.Error()))
			return
		}
	}
	s.remote = true
	dir := s.dir
	if dir == "" {
		dir = w.defaultRemotePickerDir()
		s.dir = dir
	}
	wsHandleID := ""
	trusted := w.trust.ctx != nil
	if trusted {
		wsHandleID = w.remoteWorkspaceHandleID()
	}
	ws := w.ws
	remoteOS := w.remoteOS()
	guard := w.trustGuard()
	userEnv := maps.Clone(w.set.TerminalEnv)
	var pyEnvCopy *pythonenv.Env
	if s.pythonRunEnv != nil {
		cp := *s.pythonRunEnv
		pyEnvCopy = &cp
	}
	version := w.opts.AppVersion
	if version == "" {
		version = mygo.App.Version()
	}
	windowCtx := w.ctx
	if windowCtx == nil {
		windowCtx = context.Background()
	}
	startCtx, cancelStart := context.WithCancel(windowCtx)
	s.startCancel = cancelStart
	initTheme := w.terminalTheme(w.currentPalette())
	newTerm := w.term.newRemoteTermFn
	if newTerm == nil {
		newTerm = terminal.New
	}
	o := terminal.Options{
		Font:             w.termFont(),
		Theme:            initTheme,
		DarkTheme:        initTheme,
		Transparent:      true, // The panel fills it.
		NoExitMessage:    true,
		NoClipboardWrite: true,
		OpenLink:         func(link string) bool { return w.openTerminalLink(s, link) },
		MinimumContrast:  theme.TerminalMinContrast,
		Padding:          terminal.Padding{X: theme.TerminalPadX, Y: theme.TerminalPadY},
		OnTitle: func(title string) {
			w.updateLive(func() {
				if !s.closed {
					s.title = title
				}
			})
		},
		OnExit: func(code int) { w.updateLive(func() { w.termExited(s, code) }) },
		OnKey:  func(mods ui.Modifiers, key ui.Key) bool { return w.termKey(s, mods, key) },
	}
	go func() {
		defer cancelStart()
		var wsEnv map[string]string
		var envIgnored bool
		var envReadErr error
		wsRoot := ""
		if ws != nil && ws.IsRemote() {
			wsRoot = ws.Root()
			wsEnv, envIgnored, envReadErr = readRemoteTerminalWorkspaceEnv(startCtx, ws, remoteOS, trusted)
			if check == nil && len(wsEnv) > 0 && guard() != nil {
				wsEnv, envIgnored = nil, true
			}
		}
		ptyEnv := userEnv
		if len(wsEnv) > 0 {
			if ptyEnv == nil {
				ptyEnv = make(map[string]string, len(wsEnv))
			}
			maps.Copy(ptyEnv, wsEnv)
		}
		if pyEnvCopy != nil && pyEnvCopy.Root != "" {
			if act := pythonenv.ActivationEnv(*pyEnvCopy, nil, remoteOS); len(act) > 0 {
				if ptyEnv == nil {
					ptyEnv = make(map[string]string, len(act))
				}
				maps.Copy(ptyEnv, act)
			}
		}
		ptyConn, err := sess.OpenPTY(startCtx, remotessh.PTYOptions{
			WorkspaceID: wsHandleID,
			Dir:         dir,
			Env:         ptyEnv,
			Version:     version,
		})
		var term *terminal.Terminal
		if err == nil {
			ptyConn.OnExit(func(code int) {
				w.updateLive(func() { w.termExited(s, code) })
			})
			o.Conn = ptyConn
			term, err = newTerm(o)
			if err != nil {
				_ = ptyConn.Close()
				ptyConn = nil
			}
		}
		w.update(func() {
			s.startCancel = nil
			if !w.shutDown && !s.closed && ws == w.ws && wsRoot != "" {
				w.reportTerminalWorkspaceEnv(wsRoot, envIgnored, envReadErr)
			}
			if s.closed {
				if term != nil {
					go func() { _ = term.Close() }()
				} else if ptyConn != nil {
					go func() { _ = ptyConn.Close() }()
				}
				w.dropSession(s)
				return
			}
			if err != nil {
				msg := locales.TerminalStartFailed(err.Error())
				w.logf(outputRemote, true, msg)
				w.logf(outputApp, true, msg)
				w.toast(msg)
				w.dropSession(s)
				return
			}
			shellName := fsutil.POSIXStyle().Base(ptyConn.Shell())
			if shellName == "" || shellName == "." || shellName == "/" {
				shellName = "ssh"
			}
			s.term, s.remotePTY, s.shell, s.shellID, s.shellPath, s.theme = term, ptyConn, shellName, shellName, ptyConn.Shell(), initTheme
			if term != nil {
				if cur := w.terminalTheme(w.currentPalette()); cur != s.theme {
					s.theme = cur
					term.SetTheme(cur, cur)
				}
				if len(s.send) > 0 {
					term.Send(s.send)
					s.send = nil
				}
				if s.sendForShell != nil {
					fn := s.sendForShell
					s.sendForShell = nil
					if data, fmtErr := fn(s.shellID, s.shellPath); fmtErr != nil {
						msg := locales.PythonRunFailed(fmtErr.Error())
						w.logf(outputApp, true, msg)
						w.toast(msg)
					} else if len(data) > 0 {
						term.Send(data)
					}
				}
			} else {
				if len(s.send) > 0 {
					data := slices.Clone(s.send)
					s.send = nil
					go func() { _, _ = ptyConn.Write(data) }()
				}
				if s.sendForShell != nil {
					fn := s.sendForShell
					s.sendForShell = nil
					if data, fmtErr := fn(s.shellID, s.shellPath); fmtErr != nil {
						msg := locales.PythonRunFailed(fmtErr.Error())
						w.logf(outputApp, true, msg)
						w.toast(msg)
					} else if len(data) > 0 {
						go func() { _, _ = ptyConn.Write(data) }()
					}
				}
			}
			w.logf(outputApp, false, locales.OutputTerminalStarted(s.shell, s.dir))
		})
	}()
}

func cleanupZshIntegration(cleanup func() error) {
	if err := cleanup(); err != nil {
		slog.Error("remove zsh integration directory", "error", err)
	}
}

func readTerminalWorkspaceEnv(root, goos string, trusted bool) (env map[string]string, ignored bool, err error) {
	if root == "" {
		return nil, false, nil
	}
	workspace, err := vscodeimport.ReadWorkspace(root, goos)
	if err != nil {
		return nil, false, err
	}
	if !trusted {
		return nil, len(workspace.TerminalEnv) > 0, nil
	}
	return workspace.TerminalEnv, false, nil
}

func readRemoteTerminalWorkspaceEnv(ctx context.Context, ws *workspace.Workspace, targetOS string, trusted bool) (env map[string]string, ignored bool, err error) {
	if ws == nil || !ws.IsRemote() {
		return nil, false, nil
	}
	imported, err := vscodeimport.ReadWorkspaceFrom(ctx, ws, targetOS)
	if err != nil {
		return nil, false, err
	}
	if !trusted {
		return nil, len(imported.TerminalEnv) > 0, nil
	}
	return imported.TerminalEnv, false, nil
}

func (w *Workbench) reportTerminalWorkspaceEnv(root string, ignored bool, err error) {
	if err != nil {
		w.logWorkspaceSettingsReadError(root, err)
	}
	if ignored && !w.term.envIgnored[root] {
		if w.term.envIgnored == nil {
			w.term.envIgnored = make(map[string]bool)
		}
		w.term.envIgnored[root] = true
		w.logf(outputApp, false, locales.TerminalWorkspaceEnvIgnored())
	}
}

// openTerminalLink always consumes the event, including disallowed URLs.
func (w *Workbench) openTerminalLink(s *termSession, link string) bool {
	if termsvc.IsLinkURL(link) {
		if ui.SafeToOpen(link) {
			w.services.OpenURL(link)
		}
		return true
	}
	if (s != nil && s.remote) || w.isRemote() {
		return w.openRemoteTerminalLink(s, link)
	}
	cwd, home, gen := s.linkDir(), w.opts.HomeDir, w.wsGen
	roots := w.terminalLinkRoots()
	ctx := w.ctx
	if w.wsCtx != nil {
		ctx = w.wsCtx
	}
	go func() {
		if ctx.Err() != nil {
			return
		}
		target, ok := termsvc.ResolveLink(link, cwd, home, roots)
		if !ok {
			return
		}
		if target.IsDir {
			if len(roots) == 0 {
				return
			}
			target.Path = canonicalFolder(target.Path)
			if root := roots[0]; target.Path != root {
				target.Path = cliWorkspacePath(root, target.Path)
				if target.Path == "" {
					return
				}
			}
		}
		w.updateLive(func() {
			if gen != w.wsGen || s.closed {
				return
			}
			if target.IsDir {
				w.revealTerminalDirectory(target.Path)
				return
			}
			w.openCLIFiles([]cli.Target{{Path: target.Path, Line: target.Line, Column: target.Column}})
		})
	}()
	return true
}

func (w *Workbench) openRemoteTerminalLink(s *termSession, link string) bool {
	sess := w.remote.session
	ws := w.ws
	if sess == nil && (ws == nil || !ws.IsRemote()) {
		return true
	}
	cwd := ""
	if s != nil {
		cwd = s.linkDir()
	}
	home := ""
	if sess != nil {
		home = sess.HomeDir()
	}
	roots := w.terminalLinkRoots()
	wsHandleID := w.remoteWorkspaceHandleID()
	gen := w.wsGen
	ctx := w.ctx
	if w.wsCtx != nil {
		ctx = w.wsCtx
	}
	go func() {
		if ctx.Err() != nil {
			return
		}
		posix := fsutil.POSIXStyle()
		remoteStat := func(p string) (bool, bool) {
			if ws != nil && ws.IsRemote() {
				if posix.Within(ws.Root(), p) {
					if st, err := ws.StatFile(ctx, p); err == nil {
						return st.IsDir, true
					}
					return false, false
				}
				if st, err := ws.StatExternal(ctx, p); err == nil {
					return st.IsDir, true
				}
				return false, false
			}
			if sess != nil {
				res, err := sess.ResolveLink(ctx, remoteproto.ResolveLinkParams{
					WorkspaceID: wsHandleID,
					Link:        p,
					Cwd:         cwd,
					Roots:       roots,
				})
				if err == nil && res.Found {
					return res.IsDir, true
				}
			}
			return false, false
		}
		target, ok := termsvc.ResolveLinkWithStat(link, cwd, home, roots, posix, remoteStat)
		if !ok && sess != nil {
			res, err := sess.ResolveLink(ctx, remoteproto.ResolveLinkParams{
				WorkspaceID: wsHandleID,
				Link:        link,
				Cwd:         cwd,
				Roots:       roots,
			})
			if err == nil && res.Found {
				target = termsvc.LinkTarget{
					Path:   res.Path,
					Line:   res.Line,
					Column: res.Column,
					IsDir:  res.IsDir,
				}
				ok = true
			}
		}
		if !ok {
			return
		}
		w.updateLive(func() {
			if gen != w.wsGen || (s != nil && s.closed) {
				return
			}
			if target.IsDir {
				if w.ws != nil && w.ws.IsRemote() && posix.Within(w.ws.Root(), target.Path) {
					w.revealTerminalDirectory(target.Path)
				}
				return
			}
			if tab := w.openRemoteExternalFile(target.Path, false); tab != nil {
				positionCLI(tab, cli.Target{Path: target.Path, Line: target.Line, Column: target.Column})
			}
		})
	}()
	return true
}

func (s *termSession) linkDir() string {
	if s.term != nil {
		if dir := s.term.Dir(); dir != "" {
			// OSC 7 reports a Linux path without the distribution identifier.
			if s.wslDistro != "" && strings.HasPrefix(dir, "/") && !strings.HasPrefix(dir, "//") {
				return wsl.WindowsPath(s.wslDistro, dir)
			}
			return dir
		}
	}
	return s.dir
}

func (w *Workbench) terminalLinkRoots() []string {
	if w.ws == nil {
		return nil
	}
	roots := slices.Clone(w.ws.Roots())
	for _, repo := range w.git.discovery.Repos {
		if repo.Root != "" && !slices.Contains(roots, repo.Root) {
			roots = append(roots, repo.Root)
		}
	}
	for _, repo := range w.git.orderedOpenRepos() {
		if repo.real != "" && !slices.Contains(roots, repo.real) {
			roots = append(roots, repo.real)
		}
	}
	return roots
}

func (w *Workbench) revealTerminalDirectory(path string) {
	if w.ws != nil && w.ws.IsRoot(path) {
		w.showView(viewFiles)
		if !w.ws.IsMultiRoot() {
			w.tree.reveal = ""
			w.tree.selectRoot()
			return
		}
		w.tree.state.Open.Add(path)
		w.tree.reveal = path
		w.tree.revealExtra = nil
		return
	}
	w.revealPath(path)
	w.tree.state.Open.Add(path)
}

// blankInherited returns env with the variables of inherited (which MyGo's
// terminal plugin starts from) that env leaves out set to empty, so parent
// variables stripped by termsvc.SessionEnv are neutralized. On Windows,
// inherited casing lets MyGo's case-sensitive merge replace the right entry.
func blankInherited(env, inherited []string, goos string) []string {
	windows := goos == "windows"
	positions := make(map[string]int, len(env))
	for i, kv := range env {
		if _, norm := envEntryKey(kv, windows); norm != "" {
			positions[norm] = i
		}
	}
	out := slices.Clone(env)
	for _, kv := range inherited {
		raw, norm := envEntryKey(kv, windows)
		if norm == "" {
			continue
		}
		if i, ok := positions[norm]; !ok {
			positions[norm] = len(out)
			out = append(out, raw+"=")
		} else if windows {
			name, _ := envEntryKey(out[i], true)
			if raw != name {
				out[i] = raw + out[i][len(name):]
			}
		}
	}
	return out
}

func envEntryKey(entry string, windows bool) (raw, norm string) {
	start := 0
	if windows && strings.HasPrefix(entry, "=") {
		// Windows per-drive working-directory entries start with '=' (e.g. "=C:").
		start = 1
	}
	end := strings.IndexByte(entry[start:], '=')
	if end <= 0 {
		return "", ""
	}
	raw = entry[:start+end]
	if windows {
		return raw, strings.ToUpper(raw)
	}
	return raw, raw
}

// termExited marks s's program ended: the capsule grays, and the
// terminal says so and that a key closes it.
func (w *Workbench) termExited(s *termSession, code int) {
	if s.closed || s.exited {
		return
	}
	s.exited, s.code = true, code
	if s.term != nil {
		s.term.Feed([]byte("\r\n\x1b[0;2m" + locales.TerminalExited(strconv.Itoa(code)) + "\x1b[0m"))
	}
	w.logf(outputApp, code != 0, locales.OutputTerminalExited(s.label(), strconv.Itoa(code)))
}

// termKey sees a key press of s's terminal before the terminal on the main
// thread: the keymap's keys allowed over the terminal run their actions, and
// once the program has ended any other key closes the session. The rest go
// to the terminal, Ctrl+C and the editing keys among them.
func (w *Workbench) termKey(s *termSession, mods ui.Modifiers, key ui.Key) bool {
	if k, ok := chordKey(mods, key); ok && w.keys.PassToApp(keymap.Chord{k}) {
		return w.pressContext(k, false, !w.omni.open)
	}
	if s.exited {
		if mods&ui.Super != 0 {
			return false
		}
		if _, ok := keyCodes[key]; ok {
			w.closeSession(s.id)
		}
		return true
	}
	return false
}

// closeSession closes session id, ending its program, and shows the one
// beside it.
func (w *Workbench) closeSession(id int) {
	s := w.term.session(id)
	if s == nil {
		return
	}
	s.closeHandle(false)
	w.dropSession(s)
}

// closeRemoteSessions closes all remote SSH terminal sessions (used when
// tearing down or switching away from a remote SSH session, not on reconnect).
func (w *Workbench) closeRemoteSessions() {
	for _, s := range slices.Clone(w.term.sessions) {
		if !s.remote {
			continue
		}
		w.closeSession(s.id)
	}
}

// dropSession forgets s, the one beside it becoming active.
func (w *Workbench) dropSession(s *termSession) {
	t := &w.term
	s.closed = true
	i := slices.Index(t.sessions, s)
	if i < 0 {
		return
	}
	t.sessions = slices.Delete(t.sessions, i, i+1)
	if t.rename != nil && t.rename.id == s.id {
		t.rename = nil
	}
	if t.active != s.id {
		return
	}
	t.active = 0
	if n := len(t.sessions); n > 0 {
		t.active = t.sessions[min(i, n-1)].id
		t.focus = true
	} else {
		t.focus = false
		w.termHasFocus = false
	}
}

// closeAllSessions ends every session synchronously, as the window closes.
func (w *Workbench) closeAllSessions() {
	for _, s := range slices.Clone(w.term.sessions) {
		s.closeHandle(true)
	}
	w.term.sessions, w.term.active, w.term.focus, w.term.rename = nil, 0, false, nil
	w.termHasFocus = false
}

// resetTerminalsOnWorkspaceChange closes every open terminal session
// asynchronously and resets terminal session state when switching to a
// different workspace or closing the current workspace.
func (w *Workbench) resetTerminalsOnWorkspaceChange() {
	for _, s := range slices.Clone(w.term.sessions) {
		s.closeHandle(false)
	}
	w.term.sessions, w.term.active, w.term.focus, w.term.rename = nil, 0, false, nil
	w.termHasFocus = false
}

// maybeAutoStartTerminal starts a clean default terminal in the active
// workspace root when the terminal panel is visible, empty, and the workspace
// is trusted.
func (w *Workbench) maybeAutoStartTerminal() {
	if w.ws == nil || !w.bottomOpen || w.section != sectionTerminal || len(w.term.sessions) > 0 || w.trust.ctx == nil {
		return
	}
	w.newTerminalSession(w.ws.Root(), true)
	w.term.focus = false
}

// clearSession clears session id's screen.
func (w *Workbench) clearSession(id int) {
	if s := w.term.session(id); s != nil && s.term != nil && !s.exited {
		s.term.ClearScreen()
	}
}

// startRenameSession types a new name for session id in its capsule.
func (w *Workbench) startRenameSession(id int) {
	if s := w.term.session(id); s != nil {
		w.term.rename = &termRename{id: id, text: s.label()}
	}
}

// commitRename names the session being renamed; an empty name gives it
// its title back.
func (w *Workbench) commitRename() {
	r := w.term.rename
	if r == nil {
		return
	}
	w.term.rename = nil
	if s := w.term.session(r.id); s != nil {
		s.name = strings.TrimSpace(r.text)
	}
}

// openInTerminal starts a session in the folder of path, path itself when
// it is a folder.
func (w *Workbench) openInTerminal(path string) {
	if !w.isDir(path) {
		path = w.pathStyle().Dir(path)
	}
	w.newTerminal(path)
}

// runInTerminal types line into a session in dir, without pressing Enter:
// reuses the active session when its working directory matches dir, else
// starts a new session there.
func (w *Workbench) runInTerminal(dir, line string) {
	s := w.term.current()
	reuse := false
	if s != nil && !s.exited && s.term != nil && s.remote == w.isRemote() {
		curDir := s.term.Dir()
		if curDir == "" {
			curDir = s.dir
		}
		reuse = curDir != "" && w.pathStyle().Equal(curDir, dir)
	}
	if !reuse {
		s = w.newTerminal(dir)
	}
	if s.term != nil {
		s.term.Send([]byte(line))
	} else {
		s.send = append(s.send, line...)
	}
	w.bottomOpen, w.section, w.term.focus, w.term.active = true, sectionTerminal, true, s.id
}

// executePythonInTerminal runs filePath with env in the integrated terminal,
// reusing an existing compatible live shell in cwd or starting a new session
// with env's virtual/Conda activation variables applied.
func (w *Workbench) executePythonInTerminal(cwd, filePath string, isRemote bool, env pythonenv.Env) {
	style := fsutil.LocalStyle()
	if isRemote {
		style = fsutil.POSIXStyle()
	}
	if cwd == "" {
		cwd = w.termDir()
	}

	canReuse := func(s *termSession) bool {
		if s == nil || s.exited || s.closed || (s.term == nil && s.remotePTY == nil) || s.remote != isRemote {
			return false
		}
		if s.pythonEnv == "" || !w.pythonPathMatches(s.pythonEnv, env.Path) {
			return false
		}
		curDir := ""
		if s.term != nil {
			curDir = s.term.Dir()
		}
		if curDir == "" {
			curDir = s.dir
		}
		return curDir != "" && style.Equal(curDir, cwd)
	}

	var reusable *termSession
	if cur := w.term.current(); canReuse(cur) {
		reusable = cur
	} else {
		for _, cand := range w.term.sessions {
			if canReuse(cand) {
				reusable = cand
				break
			}
		}
	}

	goos := w.goos
	formatFor := func(shellID, shellPath string) ([]byte, error) {
		cmd, err := formatPythonTerminalCommand(shellID, shellPath, goos, isRemote, env.Path, filePath)
		if err != nil {
			return nil, err
		}
		return []byte(cmd), nil
	}

	if reusable != nil {
		data, err := formatFor(reusable.shellID, reusable.shellPath)
		if err != nil {
			msg := locales.PythonRunFailed(err.Error())
			w.logf(outputApp, true, msg)
			w.toast(msg)
			return
		}
		if reusable.term != nil {
			reusable.term.Send(data)
		} else if reusable.remotePTY != nil {
			payload := slices.Clone(data)
			ptyConn := reusable.remotePTY
			go func() { _, _ = ptyConn.Write(payload) }()
		}
		w.bottomOpen, w.section, w.term.focus, w.term.active = true, sectionTerminal, true, reusable.id
		w.logf(outputApp, false, locales.PythonRunStarted(style.Base(filePath), env.DisplayName()))
		return
	}

	s := w.newPythonTerminalSession(cwd, isRemote, env, formatFor)
	if s != nil {
		w.logf(outputApp, false, locales.PythonRunStarted(style.Base(filePath), env.DisplayName()))
	}
}

func (w *Workbench) newPythonTerminalSession(dir string, isRemote bool, env pythonenv.Env, sendForShell func(shellID, shellPath string) ([]byte, error)) *termSession {
	if dir == "" {
		dir = w.termDir()
	}
	t := &w.term
	t.nextID++
	envCopy := env
	s := &termSession{
		id:           t.nextID,
		dir:          dir,
		remote:       isRemote,
		pythonEnv:    env.Path,
		pythonRunEnv: &envCopy,
		sendForShell: sendForShell,
	}
	t.sessions = append(t.sessions, s)
	t.active, t.focus = s.id, true
	w.bottomOpen, w.section = true, sectionTerminal
	if t.startFn != nil {
		t.startFn(s, nil)
	} else {
		w.startTerminal(s, nil)
	}
	return s
}

// setTerminalFont sizes the text of every session as the settings say.
func (w *Workbench) setTerminalFont() {
	f := w.termFont()
	for _, s := range w.term.sessions {
		if s.term != nil {
			s.term.SetFont(f)
		}
	}
}

const termShellMenuID = "term-shell-menu"

// switchTerminal cycles the active terminal session by delta steps, ensuring
// the terminal panel section is visible and focused.
func (w *Workbench) switchTerminal(delta int) {
	t := &w.term
	n := len(t.sessions)
	if n == 0 {
		return
	}
	idx := slices.IndexFunc(t.sessions, func(s *termSession) bool { return s.id == t.active })
	var next int
	if idx < 0 {
		if delta < 0 {
			next = n - 1
		}
	} else {
		next = (idx + delta%n + n) % n
	}
	t.active = t.sessions[next].id
	t.focus = true
	w.bottomOpen = true
	w.section = sectionTerminal
}

func (w *Workbench) openTerminalSettings() {
	w.page.cat = catTerminal
	w.page.filter = ""
	w.openSettingsPage()
}

func (w *Workbench) detectTermShells() {
	w.term.shellsGen++
	gen := w.term.shellsGen
	w.term.shellsLoading = true
	if w.win == nil && w.updateFn == nil {
		return
	}
	env := slices.Clone(w.processEnv())
	setting := w.set.TerminalShell
	go func() {
		shells := termsvc.Detect(env)
		def := termsvc.Default(setting, env)
		w.updateLive(func() {
			if gen != w.term.shellsGen {
				return
			}
			w.term.shells = shells
			w.term.defaultShell = def
			w.term.shellsLoaded = true
			w.term.shellsLoading = false
		})
	}()
}

func shellPathsEqual(goos, a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if goos == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func (w *Workbench) termShellMenuEntries() []menuEntry {
	var entries []menuEntry
	switch {
	case w.term.shellsLoading && !w.term.shellsLoaded:
		entries = append(entries, menuEntry{
			Key:      "term-shell-loading",
			Label:    locales.TerminalShellsDetecting(),
			Disabled: true,
		})
	case len(w.term.shells) == 0:
		entries = append(entries, menuEntry{
			Key:      "term-shell-empty",
			Label:    locales.TerminalShellsEmpty(),
			Disabled: true,
		})
	default:
		for i, sh := range w.term.shells {
			shell := sh
			displayPath := formatDisplayPath(shell.Path, w.opts.HomeDir)
			checked := shellPathsEqual(w.goos, shell.Path, w.term.defaultShell.Path)
			if w.isWindows() && shell.ID == "wsl" {
				entries = append(entries, menuEntry{
					Key:      "term-shell-wsl",
					Icon:     icons.Session,
					Label:    locales.TerminalWSLDistros(),
					Subtitle: displayPath,
					Tooltip:  displayPath,
					Checked:  checked,
					Do:       func() { w.openWSLPicker(wslPickNewTerminal) },
				})
				continue
			}
			override := termsvc.SettingValue(shell)
			entries = append(entries, menuEntry{
				Key:      "term-shell-" + strconv.Itoa(i) + "-" + shell.Path,
				Icon:     icons.Session,
				Label:    shell.Name,
				Subtitle: displayPath,
				Tooltip:  displayPath,
				Checked:  checked,
				Do:       func() { w.newTerminalWithShell("", override) },
			})
		}
	}
	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{
			Key:   "term-shell-settings",
			Icon:  icons.Settings,
			Label: locales.TerminalSettings(),
			Do:    w.openTerminalSettings,
		},
	)
	return entries
}

// numberedSessionLabels formats capsule display names, preserving the first
// occurrence of each label and suffixing subsequent duplicates from 2.
func numberedSessionLabels(labels []string) []string {
	if len(labels) == 0 {
		return nil
	}
	counts := make(map[string]int, len(labels))
	out := make([]string, len(labels))
	for i, label := range labels {
		counts[label]++
		if counts[label] == 1 {
			out[i] = label
		} else {
			out[i] = locales.TerminalSessionNumbered(label, counts[label])
		}
	}
	return out
}

func (t *termState) displayLabels() []string {
	raw := make([]string, len(t.sessions))
	for i, s := range t.sessions {
		raw[i] = s.label()
	}
	return numberedSessionLabels(raw)
}

func (t *termState) displayLabel(id int) string {
	labels := t.displayLabels()
	for i, s := range t.sessions {
		if s.id == id {
			return labels[i]
		}
	}
	return ""
}

// termCapsules are the sessions' capsules, beside the panel's sections,
// and the buttons starting another.
func (w *Workbench) termCapsules(c *ui.Context, p *theme.Palette) {
	labels := w.term.displayLabels()
	ui.Row(c).MinWidth(0).Shrink(1).Gap(theme.Space4).Clip().Role(ui.RoleTabList).
		Label(locales.TerminalSessions()).FocusGroup(ui.Horizontal).Children(func() {
		for i, s := range w.term.sessions {
			w.termCapsule(c.Key("term-cap-"+strconv.Itoa(s.id)), p, s, labels[i])
		}
	})
	open := !w.menu.ctx && w.menu.id == termShellMenuID
	var shellBtn ui.Element
	ui.Row(c).Shrink(0).Gap(theme.Space2).AlignItems(ui.Center).Children(func() {
		IconButton{Icon: icons.Add, Label: locales.ActionTerminalNew(), Keys: w.shortcut("terminal.new")}.
			Build(c.Key("term-new")).Cursor(ui.CursorPointer).OnClick(func() { w.newTerminal("") })
		shellBtn = IconButton{Icon: icons.ChevronDown, Label: locales.TerminalNewWithShell(), On: open}.
			Build(c.Key("term-shell-picker"))
	})
	if !open && shellBtn.Clicked() {
		w.detectTermShells()
	}
	w.popupMenu(c, p, shellBtn, popupMenuOptions{
		ID:        termShellMenuID,
		At:        ui.AnchorBottomStart,
		Self:      ui.AnchorTopStart,
		MarginTop: theme.Space4,
		MaxHeight: theme.MenuMaxHeight,
	}, w.termShellMenuEntries)
}

// termCapsule is session s's capsule: its name, grayed with its exit code
// once its program ended; a click shows it, a middle click closes it,
// double-click renames it, and its menu renames, clears or closes it.
func (w *Workbench) termCapsule(c *ui.Context, p *theme.Palette, s *termSession, label string) {
	if r := w.term.rename; r != nil && r.id == s.id {
		w.termRenameInput(c, p, r)
		return
	}
	on := s.id == w.term.active
	tip := label
	if s.dir != "" {
		tip = label + " — " + formatDisplayPath(s.dir, w.opts.HomeDir)
	}
	b := ui.ButtonBase(c).Height(theme.PillHeight).MinWidth(0).Shrink(1).MaxWidth(theme.TermCapsuleMax).
		Padding(0, theme.Space8).Gap(theme.Space5).Radius(theme.RadiusS).Border(theme.Hairline, ui.Transparent).
		Cursor(ui.CursorPointer).Role(ui.RoleTab).Label(label).Tooltip(tip)
	b.Selected(on).Background(ui.Transparent)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
	}
	color := p.Text2
	if on {
		b.Background(p.Select)
		color = p.Text
	}
	if s.exited {
		color = p.Text3
		if !on {
			b.Opacity(theme.ExitedCapsuleAlpha)
		}
		b.Description(locales.TerminalExitCode(strconv.Itoa(s.code)))
	}
	b.Children(func() {
		iconColor := color
		if on {
			iconColor = p.AccentText
		}
		ui.Icon(c, icons.Session).FontSize(theme.IconSmall).TextColor(iconColor).Shrink(0)
		ui.Text(c, label).FontSize(theme.FontSmall).TextColor(color).SingleLine().MinWidth(0).Shrink(1)
		if s.exited {
			ui.Text(c, strconv.Itoa(s.code)).Font(theme.CodeFont).FontSize(theme.FontCount).TextColor(color).
				SingleLine().Shrink(0)
		}
	})
	sid := s.id
	w.contextMenu(b, func() []menuEntry { return w.termMenuEntries(sid) })
	if btn, ok := b.PressedButton(); ok && btn == 2 {
		w.closeSession(s.id)
		return
	}
	if b.DoubleClicked() {
		w.startRenameSession(s.id)
		return
	}
	if b.Clicked() {
		w.term.active, w.term.focus = s.id, true
	}
}

// termRenameInput is the input of a capsule's new name: Enter, or leaving
// it, names the session, Escape keeps its name.
func (w *Workbench) termRenameInput(c *ui.Context, p *theme.Palette, r *termRename) {
	in := w.textInputBase(c, &r.text).Bind(&r.input).Width(theme.TermRenameWidth).Height(theme.PillHeight).
		Padding(0, theme.Space4).Radius(theme.RadiusS).Background(p.Elev).Border(theme.Hairline, p.Accent).
		FontSize(theme.FontSmall).TextColor(p.Text).Label(locales.ActionRename()).AutoFocus()
	if !r.selected {
		r.selected = true
		in.SetTextSelection(0, utf8.RuneCountInString(r.text))
	}
	switch {
	case in.Shortcut(0, ui.KeyEscape):
		w.term.rename = nil
		w.term.focus = true
	case in.Submitted():
		w.commitRename()
		w.term.focus = true
	case in.Focused() || w.editMenu.open():
		r.focused = true
	case r.focused:
		w.commitRename()
	}
}

// termMenuEntries builds the context menu of session id's capsule.
func (w *Workbench) termMenuEntries(id int) []menuEntry {
	s := w.term.session(id)
	return []menuEntry{
		{
			Icon:  icons.Edit,
			Label: locales.ActionRename(),
			Do:    func() { w.startRenameSession(id) },
		},
		{
			Icon:     icons.Clear,
			Label:    locales.ActionTerminalClear(),
			Disabled: s == nil || s.term == nil || s.exited,
			Do:       func() { w.clearSession(id) },
		},
		{
			Icon:     icons.SplitEditor,
			Label:    locales.ActionTerminalSplit(),
			Disabled: true,
		},
		{Sep: true},
		{
			Icon:   icons.Close,
			Label:  locales.ActionTerminalClose(),
			Danger: true,
			Do:     func() { w.closeSession(id) },
		},
	}
}

// terminalView is the active session's terminal, or how to start one.
func (w *Workbench) terminalView(c *ui.Context, p *theme.Palette) {
	s := w.term.current()
	if s == nil {
		emptyState(c, p, icons.Terminal, locales.TerminalEmptyTitle(),
			locales.TerminalEmpty(w.withKeys(locales.ActionTerminalNew(), "terminal.new")))
		return
	}
	if s.term == nil && w.term.viewFn == nil {
		// Starting: the base the terminal will show on.
		ui.Box(c.Key("term-" + strconv.Itoa(s.id))).Grow(1).MinHeight(0).Background(p.InsetFill())
		return
	}
	label := w.term.displayLabel(s.id)
	if label == "" {
		label = s.label()
	}
	if w.term.viewFn != nil {
		el := w.term.viewFn(c, p, s, label)
		if !el.Valid() {
			ui.Box(c.Key("term-" + strconv.Itoa(s.id))).Grow(1).MinHeight(0).Background(p.InsetFill())
			return
		}
		el.Bind(&s.view)
	} else {
		if tt := w.terminalTheme(p); s.theme != tt {
			s.theme = tt
			s.term.SetTheme(tt, tt)
		}
		view := terminal.View(c.Key("term-"+strconv.Itoa(s.id)), s.term).Bind(&s.view).Grow(1).MinHeight(0).
			Label(locales.TerminalLabel(label))
		if s.controls != nil {
			view.ObserveInput(s.controls.observe)
		}
	}
	if w.term.focus {
		w.term.focus = false
		w.focusControl(c, &s.view)
	}
}

// tildePath is path with home replaced by ~, as shells show it.
func tildePath(path, home string) string {
	if home == "" {
		return path
	}
	if fsutil.EqualPath(path, home) {
		return "~"
	}
	prefix := strings.TrimRight(home, `/\`) + string(filepath.Separator)
	if len(path) > len(prefix) && fsutil.EqualPath(path[:len(prefix)-1], strings.TrimRight(home, `/\`)) &&
		(path[len(prefix)-1] == '/' || path[len(prefix)-1] == '\\') {
		return "~" + string(filepath.Separator) + path[len(prefix):]
	}
	return path
}
