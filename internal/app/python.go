package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/pythonenv"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/vscodeimport"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/internal/wsl"
	"github.com/Licoy/huncrow/locales"
)

const (
	actionPythonRunFile   = "python.runFile"
	actionPythonSelectEnv = "python.selectEnv"
)

// pythonEnvState holds workspace-scoped Python environment configuration,
// async resolution/discovery state, and transient picker/settings UI state.
// Mutated on the UI thread; background jobs synchronize via w.updateLive and
// generation counters.
type pythonEnvState struct {
	// configured is the raw workspace Python env path persisted in session.State.
	// Empty means automatic detection.
	configured string

	// vscodePath is the interpreter from trusted .vscode/settings.json.
	vscodePath string

	// resolved holds the effective Python environment for the open workspace.
	resolved    pythonenv.Env
	hasResolved bool
	resolveErr  error

	// autoResolved caches what automatic detection resolves to when an explicit
	// override is active, so pickers can display the auto fallback.
	autoResolved    pythonenv.Env
	hasAutoResolved bool

	discovered       []pythonenv.Env
	discoveredLoaded bool
	discoverLoading  bool

	resolveGen     uint64
	discoverGen    uint64
	runGen         uint64
	applyGen       uint64
	discoverCancel context.CancelFunc
	resolveCancel  context.CancelFunc
	applyCancel    context.CancelFunc
	jobs           sync.WaitGroup

	// Settings UI & picker transient state.
	settingsInput    string
	settingsInputSet bool
	settingsErr      string
	settingsApplying bool
	menuSearch       string
	browsing         bool
}

func isPythonTab(t *docTab) bool {
	return t != nil && t.kind == kindText && !t.isUntitled() && t.path != "" && pythonenv.IsPythonFile(t.path)
}

func isPythonLanguageTab(t *docTab) bool {
	if isPythonTab(t) {
		return true
	}
	if t == nil || t.kind != kindText || t.st == nil || t.st.Buffer == nil {
		return false
	}
	lang := t.st.Buffer.Language()
	return lang != nil && strings.EqualFold(lang.Name, "python")
}

func (w *Workbench) pythonEnvHomeDir() string {
	if w.isRemote() && w.remote.session != nil {
		return w.remote.session.HomeDir()
	}
	return w.opts.HomeDir
}

func (w *Workbench) pythonEnvTargetOS() string {
	if w.isRemote() {
		if osName := w.remoteOS(); osName != "" {
			return osName
		}
		return "linux"
	}
	return w.goos
}

func (w *Workbench) cancelPythonWork() {
	p := &w.python
	p.resolveGen++
	p.discoverGen++
	p.runGen++
	p.applyGen++
	if p.discoverCancel != nil {
		p.discoverCancel()
		p.discoverCancel = nil
	}
	if p.resolveCancel != nil {
		p.resolveCancel()
		p.resolveCancel = nil
	}
	if p.applyCancel != nil {
		p.applyCancel()
		p.applyCancel = nil
	}
	p.discoverLoading = false
	p.settingsApplying = false
}

func (w *Workbench) resetPythonEnvState() {
	w.cancelPythonWork()
	p := &w.python
	p.configured = ""
	p.vscodePath = ""
	p.resolved = pythonenv.Env{}
	p.hasResolved = false
	p.resolveErr = nil
	p.autoResolved = pythonenv.Env{}
	p.hasAutoResolved = false
	p.discovered = nil
	p.discoveredLoaded = false
	p.settingsInput = ""
	p.settingsInputSet = false
	p.settingsErr = ""
	p.menuSearch = ""
	p.browsing = false
}

func (w *Workbench) stopPythonEnv() {
	w.cancelPythonWork()
	w.python.jobs.Wait()
}

func (w *Workbench) pythonParentCtx() context.Context {
	if w.wsCtx != nil {
		return w.wsCtx
	}
	if w.ctx != nil {
		return w.ctx
	}
	return context.Background()
}

func (w *Workbench) resolvePythonEnvInBackground(ctx context.Context, ws *workspace.Workspace, configured, homeDir, targetOS string, trusted bool, gitEnv, inherited []string, resolveLoginEnv func(context.Context) ([]string, error)) (env pythonenv.Env, hasEnv bool, resolveErr error, vscodePath string, autoEnv pythonenv.Env, hasAuto bool) {
	wsRoot := ""
	isRemote := false
	if ws != nil {
		wsRoot = ws.Root()
		isRemote = ws.IsRemote()
	}

	if trusted && ws != nil {
		var imported vscodeimport.Workspace
		var err error
		if isRemote {
			imported, err = vscodeimport.ReadWorkspaceFrom(ctx, ws, targetOS)
		} else {
			imported, err = vscodeimport.ReadWorkspace(wsRoot, targetOS)
		}
		if err == nil {
			vscodePath = strings.TrimSpace(imported.PythonInterpreter)
		}
	}

	if isRemote {
		env, resolveErr = resolveRemotePythonEffective(ctx, ws, configured, vscodePath, homeDir, targetOS, trusted)
		if resolveErr == nil {
			hasEnv = true
		}
		if configured != "" || vscodePath != "" {
			if a, err := resolveRemotePythonEffective(ctx, ws, "", "", homeDir, targetOS, trusted); err == nil {
				autoEnv, hasAuto = a, true
			}
		} else if hasEnv {
			autoEnv, hasAuto = env, true
		}
		return env, hasEnv, resolveErr, vscodePath, autoEnv, hasAuto
	}

	baseEnv := gitEnv
	if len(baseEnv) == 0 && resolveLoginEnv != nil {
		baseEnv, _ = resolveLoginEnv(ctx)
	}
	if len(baseEnv) == 0 {
		baseEnv = inherited
	}
	opts := pythonenv.DiscoverOptions{
		WorkspaceRoot:      wsRoot,
		HomeDir:            homeDir,
		GOOS:               targetOS,
		Env:                baseEnv,
		AllowWorkspaceAuto: trusted || ws == nil,
	}
	env, resolveErr = pythonenv.ResolveEffective(ctx, configured, vscodePath, opts)
	if resolveErr == nil {
		hasEnv = true
	}
	if configured != "" || vscodePath != "" {
		if a, err := pythonenv.ResolveEffective(ctx, "", "", opts); err == nil {
			autoEnv, hasAuto = a, true
		}
	} else if hasEnv {
		autoEnv, hasAuto = env, true
	}
	return env, hasEnv, resolveErr, vscodePath, autoEnv, hasAuto
}

func remoteWorkspaceStatFunc(ctx context.Context, ws *workspace.Workspace) func(string) (exists, isDir, isRegular bool) {
	posix := fsutil.POSIXStyle()
	root := ""
	if ws != nil {
		root = ws.Root()
	}
	return func(p string) (exists, isDir, isRegular bool) {
		if ws == nil || p == "" || ctx.Err() != nil {
			return false, false, false
		}
		var st workspace.FileStat
		var err error
		if root != "" && posix.Within(root, p) {
			st, err = ws.StatFile(ctx, p)
		} else {
			st, err = ws.StatExternal(ctx, p)
		}
		if err != nil || !st.Exists {
			return false, false, false
		}
		return true, st.IsDir, st.IsRegular
	}
}

func resolveRemotePythonEffective(ctx context.Context, ws *workspace.Workspace, configured, vscodePath, homeDir, targetOS string, trusted bool) (pythonenv.Env, error) {
	wsRoot := ""
	if ws != nil {
		wsRoot = ws.Root()
	}
	statFn := remoteWorkspaceStatFunc(ctx, ws)
	resOpts := pythonenv.ResolveOptions{
		WorkspaceRoot: wsRoot,
		HomeDir:       homeDir,
		GOOS:          targetOS,
	}

	resolveExplicit := func(raw string, source pythonenv.Source) (pythonenv.Env, error) {
		trimmed := strings.TrimSpace(raw)
		if err := pythonenv.ValidatePath(trimmed); err != nil {
			return pythonenv.Env{}, &pythonenv.ResolveError{Path: trimmed, Err: err}
		}
		// Allow bare command names (e.g. "python3") on remote hosts when not a
		// workspace directory/file, because remote PATH lookup runs in the remote shell.
		if !strings.ContainsRune(trimmed, '/') && !strings.HasPrefix(trimmed, "~") && !strings.Contains(trimmed, "${workspaceFolder}") {
			if wsRoot != "" {
				candidate := fsutil.POSIXStyle().Join(wsRoot, trimmed)
				if exists, _, _ := statFn(candidate); exists {
					env, err := pythonenv.ResolveWithStat(trimmed, resOpts, statFn)
					if err == nil {
						env.Source = source
					}
					return env, err
				}
			}
			return pythonenv.Env{Path: trimmed, Name: trimmed, Source: source}, nil
		}
		env, err := pythonenv.ResolveWithStat(trimmed, resOpts, statFn)
		if err != nil {
			return pythonenv.Env{}, err
		}
		env.Source = source
		return env, nil
	}

	if strings.TrimSpace(configured) != "" {
		return resolveExplicit(configured, pythonenv.SourceConfigured)
	}
	if strings.TrimSpace(vscodePath) != "" {
		return resolveExplicit(vscodePath, pythonenv.SourceVSCode)
	}
	if trusted && wsRoot != "" {
		if local := pythonenv.DiscoverRemoteWorkspace(ctx, wsRoot, statFn); len(local) > 0 {
			return local[0], nil
		}
	}
	for _, candidate := range []string{"/usr/bin/python3", "/usr/local/bin/python3", "/opt/homebrew/bin/python3", "/usr/bin/python"} {
		if exists, _, isReg := statFn(candidate); exists && isReg {
			return pythonenv.Env{Path: candidate, Name: fsutil.POSIXStyle().Base(candidate), Source: pythonenv.SourceSystem}, nil
		}
	}
	return pythonenv.Env{Path: "python3", Name: "python3", Source: pythonenv.SourceSystem}, nil
}

// refreshPythonEnv resolves the open workspace's effective Python environment
// off the UI thread and updates cached status.
func (w *Workbench) refreshPythonEnv() {
	p := &w.python
	p.resolveGen++
	if p.resolveCancel != nil {
		p.resolveCancel()
		p.resolveCancel = nil
	}
	ws := w.ws
	if ws == nil {
		p.vscodePath = ""
		p.resolved = pythonenv.Env{}
		p.hasResolved = false
		p.resolveErr = nil
		p.autoResolved = pythonenv.Env{}
		p.hasAutoResolved = false
		return
	}
	if w.shutDown || (w.win == nil && w.updateFn == nil) {
		return
	}
	gen, wsGen := p.resolveGen, w.wsGen
	configured := strings.TrimSpace(p.configured)
	trusted := w.trust.ctx != nil
	homeDir := w.pythonEnvHomeDir()
	targetOS := w.pythonEnvTargetOS()
	gitEnv := slices.Clone(w.gitEnv.env)
	inherited := slices.Clone(w.processEnv())
	resolveLoginEnv := w.loginEnvFunc()
	ctx, cancel := context.WithCancel(w.pythonParentCtx())
	p.resolveCancel = cancel

	p.jobs.Go(func() {
		defer cancel()
		env, hasEnv, resolveErr, vscodePath, autoEnv, hasAuto := w.resolvePythonEnvInBackground(
			ctx, ws, configured, homeDir, targetOS, trusted, gitEnv, inherited, resolveLoginEnv,
		)
		w.updateLive(func() {
			if gen != w.python.resolveGen || wsGen != w.wsGen || w.ws != ws {
				return
			}
			w.python.resolveCancel = nil
			w.python.vscodePath = vscodePath
			w.python.resolved = env
			w.python.hasResolved = hasEnv
			w.python.resolveErr = resolveErr
			w.python.autoResolved = autoEnv
			w.python.hasAutoResolved = hasAuto
			if w.omni.open && w.omni.picker == pickPythonEnv {
				w.omni.stale = true
			}
		})
	})
}

func (w *Workbench) ensurePythonEnvsDiscovered() {
	if w.python.discoveredLoaded || w.python.discoverLoading {
		return
	}
	w.discoverPythonEnvs(false)
}

func (w *Workbench) discoverPythonEnvs(force bool) {
	p := &w.python
	if !force && p.discoverLoading {
		return
	}
	p.discoverGen++
	if p.discoverCancel != nil {
		p.discoverCancel()
		p.discoverCancel = nil
	}
	if w.shutDown || (w.win == nil && w.updateFn == nil) {
		return
	}
	gen, wsGen := p.discoverGen, w.wsGen
	ws := w.ws
	wsRoot := ""
	isRemote := false
	if ws != nil {
		wsRoot = ws.Root()
		isRemote = ws.IsRemote()
	}
	homeDir := w.pythonEnvHomeDir()
	targetOS := w.pythonEnvTargetOS()
	gitEnv := slices.Clone(w.gitEnv.env)
	inherited := slices.Clone(w.processEnv())
	resolveLoginEnv := w.loginEnvFunc()
	ctx, cancel := context.WithCancel(w.pythonParentCtx())
	p.discoverCancel = cancel
	p.discoverLoading = true

	p.jobs.Go(func() {
		defer cancel()
		var envs []pythonenv.Env
		if isRemote {
			statFn := remoteWorkspaceStatFunc(ctx, ws)
			envs = pythonenv.DiscoverRemoteWorkspace(ctx, wsRoot, statFn)
			for _, candidate := range []string{"/usr/bin/python3", "/usr/local/bin/python3", "/opt/homebrew/bin/python3", "/usr/bin/python"} {
				if ctx.Err() != nil {
					break
				}
				if exists, _, isReg := statFn(candidate); exists && isReg {
					envs = append(envs, pythonenv.Env{
						Path:   candidate,
						Name:   fsutil.POSIXStyle().Base(candidate),
						Source: pythonenv.SourceSystem,
					})
				}
			}
		} else {
			baseEnv := gitEnv
			if len(baseEnv) == 0 && resolveLoginEnv != nil {
				baseEnv, _ = resolveLoginEnv(ctx)
			}
			if len(baseEnv) == 0 {
				baseEnv = inherited
			}
			envs = pythonenv.Discover(ctx, pythonenv.DiscoverOptions{
				WorkspaceRoot: wsRoot,
				HomeDir:       homeDir,
				GOOS:          targetOS,
				Env:           baseEnv,
			})
		}
		w.updateLive(func() {
			if gen != w.python.discoverGen || wsGen != w.wsGen || w.ws != ws {
				return
			}
			w.python.discoverCancel = nil
			w.python.discovered = envs
			w.python.discoveredLoaded = true
			w.python.discoverLoading = false
			if w.omni.open && w.omni.picker == pickPythonEnv {
				w.omni.stale = true
			}
		})
	})
}

// setWorkspacePythonEnv persists rawPath as the active workspace's Python
// environment ("" resets to Auto-detect), re-resolves it, and updates Python LSP.
func (w *Workbench) setWorkspacePythonEnv(rawPath string, notify bool) {
	if w.ws == nil {
		return
	}
	trimmed := strings.TrimSpace(rawPath)
	if err := pythonenv.ValidatePath(trimmed); err != nil {
		msg := formatPythonResolveError(err)
		w.python.settingsErr = msg
		w.toast(msg)
		return
	}
	w.python.applyGen++
	if w.python.applyCancel != nil {
		w.python.applyCancel()
		w.python.applyCancel = nil
	}
	w.python.settingsApplying = false
	w.python.configured = trimmed
	w.python.settingsInput = trimmed
	w.python.settingsInputSet = true
	w.python.settingsErr = ""
	w.syncSession()
	w.refreshPythonEnv()
	if w.lsp.mgr != nil && w.trust.ctx != nil {
		w.loadLSPWorkspaceSettings()
	}
	if notify {
		if trimmed == "" {
			w.toast(locales.PythonEnvResetDone())
		} else {
			display := formatDisplayPath(trimmed, w.pythonEnvHomeDir())
			w.toast(locales.PythonEnvSaved(display))
		}
	}
}

func (w *Workbench) pythonRunDisabled(t *docTab) bool {
	if !isPythonTab(t) {
		return true
	}
	return t.conflict && !t.deleted
}

func (w *Workbench) pythonRunTooltip() string {
	base := w.withKeys(locales.ActionPythonRunFile(), actionPythonRunFile)
	if w.ws != nil && w.python.hasResolved {
		return locales.PythonRunTooltipEnv(base, w.python.resolved.ShortLabel())
	}
	return base
}

func (w *Workbench) runActivePythonFile() {
	t := w.activeTab()
	if !isPythonTab(t) {
		return
	}
	w.runPythonTab(t)
}

// runPythonTab saves modified Python buffers when possible and runs the file
// in the integrated terminal using the workspace's configured Python environment.
func (w *Workbench) runPythonTab(t *docTab) {
	if !isPythonTab(t) {
		return
	}
	if t.conflict && !t.deleted {
		w.toast(locales.PythonRunSaveConflict())
		return
	}
	if t.lossy {
		w.toast(locales.BannerLossyDecode())
		return
	}
	filePath := t.path
	isRemote := t.isRemoteTab()
	tabWS := t.scope
	wsGen := w.wsGen

	if w.savingTab(t) != nil || t.dirty() || t.deleted || t.force {
		if !t.canSaveOriginal() {
			w.toast(locales.PythonRunCannotSave())
			return
		}
		w.saveTabAfter(t, false, func(saved bool) {
			if !saved || w.shutDown || wsGen != w.wsGen {
				return
			}
			w.launchPythonFile(filePath, isRemote, tabWS)
		})
		return
	}
	w.launchPythonFile(filePath, isRemote, tabWS)
}

func (w *Workbench) launchPythonFile(filePath string, isRemote bool, tabWS *workspace.Workspace) {
	if filePath == "" || w.shutDown {
		return
	}
	w.python.runGen++
	runGen := w.python.runGen
	wsGen := w.wsGen

	var ws *workspace.Workspace
	runRoot := ""
	configured := ""
	trusted := false
	if w.ws != nil && (tabWS == w.ws || isRemote == w.ws.IsRemote()) {
		ws = w.ws
		// Interpreter discovery always uses ws, even when the terminal runs beside the script.
		if w.set.PythonRunWorkingDir == settings.PythonRunWorkspaceRoot {
			runRoot = ws.Root()
		}
		configured = strings.TrimSpace(w.python.configured)
		trusted = w.trust.ctx != nil
	}

	style := fsutil.LocalStyle()
	if isRemote {
		style = fsutil.POSIXStyle()
	}
	cwd := pythonenv.WorkingDir(filePath, runRoot, style)
	homeDir := w.pythonEnvHomeDir()
	targetOS := w.pythonEnvTargetOS()
	gitEnv := slices.Clone(w.gitEnv.env)
	inherited := slices.Clone(w.processEnv())
	resolveLoginEnv := w.loginEnvFunc()
	ctx := w.pythonParentCtx()

	apply := func(env pythonenv.Env, hasEnv bool, resolveErr error, vscodePath string, autoEnv pythonenv.Env, hasAuto bool) {
		if runGen != w.python.runGen || wsGen != w.wsGen {
			return
		}
		if ws != nil && ws == w.ws {
			w.python.vscodePath = vscodePath
			w.python.resolved = env
			w.python.hasResolved = hasEnv
			w.python.resolveErr = resolveErr
			w.python.autoResolved = autoEnv
			w.python.hasAutoResolved = hasAuto
		}
		if resolveErr != nil {
			msg := formatPythonResolveError(resolveErr)
			w.logf(outputApp, true, locales.PythonRunFailed(msg))
			if w.ws != nil {
				w.toastAction(msg, locales.PythonEnvConfigure(), w.openPythonEnvSettings)
			} else {
				w.toast(msg)
			}
			return
		}
		w.executePythonInTerminal(cwd, filePath, isRemote, env)
	}

	if w.win == nil && w.updateFn == nil {
		env, hasEnv, resolveErr, vscodePath, autoEnv, hasAuto := w.resolvePythonEnvInBackground(
			ctx, ws, configured, homeDir, targetOS, trusted, gitEnv, inherited, resolveLoginEnv,
		)
		apply(env, hasEnv, resolveErr, vscodePath, autoEnv, hasAuto)
		return
	}

	w.python.jobs.Go(func() {
		env, hasEnv, resolveErr, vscodePath, autoEnv, hasAuto := w.resolvePythonEnvInBackground(
			ctx, ws, configured, homeDir, targetOS, trusted, gitEnv, inherited, resolveLoginEnv,
		)
		w.updateLive(func() {
			apply(env, hasEnv, resolveErr, vscodePath, autoEnv, hasAuto)
		})
	})
}

func formatPythonTerminalCommand(shellID, shellPath, goos string, isRemote bool, interpreterPath, scriptPath string) (string, error) {
	interp := interpreterPath
	script := scriptPath
	if !isRemote && goos == "windows" && (shellID == "wsl" || strings.HasPrefix(strings.ToLower(shellID), "wsl:")) {
		if t, ok := wsl.ParsePath(interp); ok {
			interp = t.LinuxPath
		}
		if t, ok := wsl.ParsePath(script); ok {
			script = t.LinuxPath
		}
	}
	kind := pythonenv.ShellKindFor(shellID, shellPath, goos)
	if isRemote {
		kind = pythonenv.ShellKindFor(shellID, shellPath, "linux")
	}
	cmd, err := pythonenv.FormatRunCommand(kind, interp, script)
	if err != nil {
		return "", err
	}
	return cmd + "\r", nil
}

func formatPythonResolveError(err error) string {
	if err == nil {
		return ""
	}
	var resErr *pythonenv.ResolveError
	path := ""
	if errors.As(err, &resErr) {
		path = resErr.Path
	}
	switch {
	case errors.Is(err, pythonenv.ErrNotFound):
		return locales.PythonEnvErrNotFound(path)
	case errors.Is(err, pythonenv.ErrNoInterpreterInDir):
		return locales.PythonEnvErrNoInterpreterInDir(path)
	case errors.Is(err, pythonenv.ErrNotExecutable):
		return locales.PythonEnvErrNotExecutable(path)
	case errors.Is(err, pythonenv.ErrNoInterpreter):
		return locales.PythonEnvErrNoInterpreter()
	case errors.Is(err, pythonenv.ErrInvalidPath):
		return locales.PythonEnvErrInvalidPath()
	default:
		return err.Error()
	}
}

func readLSPWorkspaceConfigurationWithPython(ctx context.Context, ws *workspace.Workspace, root, targetOS, configuredPython, homeDir string, baseEnv []string) (json.RawMessage, error) {
	if trimmed := strings.TrimSpace(configuredPython); trimmed != "" {
		resOpts := pythonenv.ResolveOptions{
			WorkspaceRoot: root,
			HomeDir:       homeDir,
			GOOS:          targetOS,
			Env:           baseEnv,
		}
		var env pythonenv.Env
		var err error
		if ws != nil && ws.IsRemote() {
			env, err = resolveRemotePythonEffective(ctx, ws, trimmed, "", homeDir, targetOS, true)
		} else {
			env, err = pythonenv.Resolve(trimmed, resOpts)
		}
		if err == nil && env.Path != "" {
			return json.Marshal(map[string]map[string]string{"python": {
				"pythonPath":             env.Path,
				"defaultInterpreterPath": env.Path,
			}})
		}
		return nil, nil
	}
	return readLSPWorkspaceConfigurationFrom(ctx, ws, root, targetOS)
}

func (w *Workbench) pythonPathMatches(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if w.isRemote() {
		return fsutil.POSIXStyle().Equal(a, b)
	}
	if w.goos == "windows" || w.goos == "darwin" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
