package pythonenv

import (
	"context"
	"runtime"
	"slices"
	"strings"
)

// DiscoverOptions configures automatic Python environment discovery.
type DiscoverOptions struct {
	WorkspaceRoot string
	HomeDir       string
	GOOS          string
	Env           []string
	// AllowWorkspaceAuto controls whether ResolveEffective may automatically
	// select a workspace-local virtual environment when no explicit environment
	// is configured. Set to false for untrusted workspaces.
	AllowWorkspaceAuto bool
}

const maxDirScanEntries = 128

// Discover scans standard locations for Python environments in priority order
// (workspace virtual environments, active env vars, Poetry, Conda, Pyenv, uv,
// virtualenvwrapper, and system interpreters). It never spawns Python processes.
func Discover(ctx context.Context, opts DiscoverOptions) []Env {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	return nativeProbe(goos).discover(ctx, opts)
}

// DiscoverRemoteWorkspace checks standard workspace-local virtual environment
// directories on a remote workspace using caller-supplied stat checks.
func DiscoverRemoteWorkspace(ctx context.Context, workspaceRoot string, statFn func(string) (exists, isDir, isRegular bool)) []Env {
	if workspaceRoot == "" || statFn == nil {
		return nil
	}
	p := probe{
		goos: "linux",
		stat: func(name string) fileStat {
			exists, isDir, isRegular := statFn(name)
			return fileStat{exists: exists, isDir: isDir, isRegular: isRegular, executable: isRegular}
		},
	}
	var envs []Env
	seen := make(map[string]bool)
	for _, name := range commonWorkspaceEnvDirs {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		dir := p.join(workspaceRoot, name)
		if !p.stat(dir).isDir {
			continue
		}
		if interpreter, ok := p.findInterpreterInDir(dir); ok {
			key := p.pathKey(interpreter)
			if !seen[key] {
				seen[key] = true
				env := p.inspectInterpreter(interpreter, SourceWorkspace)
				if env.Root == "" {
					env.Root = dir
				}
				if env.Name == "" || isGenericBinaryName(env.Name) {
					env.Name = name
				}
				envs = append(envs, env)
			}
		}
	}
	return envs
}

var commonWorkspaceEnvDirs = []string{
	".venv",
	"venv",
	".virtualenv",
	"virtualenv",
	"env",
	".env",
	".conda",
}

var workspaceScanSkip = map[string]bool{
	".git":         true,
	"node_modules": true,
	"dist":         true,
	"build":        true,
	"target":       true,
	"__pycache__":  true,
	".next":        true,
	".nuxt":        true,
	"vendor":       true,
}

func (p probe) autoDetectBest(ctx context.Context, opts DiscoverOptions) (Env, bool) {
	if opts.AllowWorkspaceAuto && opts.WorkspaceRoot != "" {
		var local []Env
		seen := make(map[string]bool)
		p.discoverWorkspace(ctx, opts.WorkspaceRoot, &local, seen)
		if len(local) > 0 {
			return local[0], true
		}
	}
	var active []Env
	seen := make(map[string]bool)
	p.discoverActiveEnvVars(opts.Env, &active, seen)
	if len(active) > 0 {
		return active[0], true
	}
	var sys []Env
	p.discoverSystem(ctx, opts.Env, opts.HomeDir, &sys, seen)
	if len(sys) > 0 {
		return sys[0], true
	}
	return Env{}, false
}

func (p probe) discover(ctx context.Context, opts DiscoverOptions) []Env {
	var found []Env
	seen := make(map[string]bool)
	cancelled := func() bool { return ctx != nil && ctx.Err() != nil }

	if opts.WorkspaceRoot != "" && !cancelled() {
		p.discoverWorkspace(ctx, opts.WorkspaceRoot, &found, seen)
	}
	if !cancelled() {
		p.discoverActiveEnvVars(opts.Env, &found, seen)
	}
	if !cancelled() {
		p.discoverPoetry(ctx, opts.WorkspaceRoot, opts.HomeDir, opts.Env, &found, seen)
	}
	if !cancelled() {
		p.discoverConda(ctx, opts.HomeDir, opts.Env, &found, seen)
	}
	if !cancelled() {
		p.discoverPyenv(ctx, opts.HomeDir, opts.Env, &found, seen)
	}
	if !cancelled() {
		p.discoverUV(ctx, opts.HomeDir, opts.Env, &found, seen)
	}
	if !cancelled() {
		p.discoverVirtualenvwrapper(ctx, opts.HomeDir, opts.Env, &found, seen)
	}
	if !cancelled() {
		p.discoverSystem(ctx, opts.Env, opts.HomeDir, &found, seen)
	}
	return found
}

func (p probe) addDirEnv(dir string, source Source, out *[]Env, seen map[string]bool) bool {
	if dir == "" {
		return false
	}
	cleaned := p.clean(dir)
	if !p.stat(cleaned).isDir {
		return false
	}
	interpreter, ok := p.findInterpreterInDir(cleaned)
	if !ok {
		return false
	}
	env := p.inspectInterpreter(interpreter, source)
	if env.Root == "" {
		env.Root = cleaned
	}
	if env.Name == "" || isGenericBinaryName(env.Name) {
		env.Name = p.base(cleaned)
	}
	return p.addEnv(env, out, seen, nil)
}

func (p probe) addEnv(env Env, out *[]Env, seen map[string]bool, seenReal map[string]bool) bool {
	if env.Path == "" {
		return false
	}
	key := p.pathKey(env.Path)
	if seen[key] {
		return false
	}
	// Deduplicate system binaries that symlink to the exact same real executable,
	// while never collapsing distinct virtual/conda environments (PEP 405).
	if seenReal != nil && env.Root == "" && p.realPath != nil {
		if real, err := p.realPath(env.Path); err == nil && real != "" {
			rk := p.pathKey(real)
			if seenReal[rk] {
				return false
			}
			seenReal[rk] = true
		}
	}
	seen[key] = true
	*out = append(*out, env)
	return true
}

func (p probe) discoverWorkspace(ctx context.Context, root string, out *[]Env, seen map[string]bool) {
	for _, name := range commonWorkspaceEnvDirs {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		p.addDirEnv(p.join(root, name), SourceWorkspace, out, seen)
	}
	if p.readDir == nil {
		return
	}
	entries, err := p.readDir(root)
	if err != nil {
		return
	}
	scanned := 0
	for _, entry := range entries {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		if !entry.isDir || workspaceScanSkip[entry.name] || slices.Contains(commonWorkspaceEnvDirs, entry.name) {
			continue
		}
		scanned++
		if scanned > maxDirScanEntries {
			break
		}
		child := p.join(root, entry.name)
		if p.stat(p.join(child, "pyvenv.cfg")).isRegular || p.stat(p.join(child, "conda-meta")).isDir {
			p.addDirEnv(child, SourceWorkspace, out, seen)
		}
	}
}

func (p probe) discoverActiveEnvVars(env []string, out *[]Env, seen map[string]bool) {
	if venv := strings.TrimSpace(p.envValue(env, "VIRTUAL_ENV")); venv != "" {
		p.addDirEnv(venv, SourceVirtualEnv, out, seen)
	}
	if conda := strings.TrimSpace(p.envValue(env, "CONDA_PREFIX")); conda != "" {
		p.addDirEnv(conda, SourceConda, out, seen)
	}
}

func (p probe) discoverPoetry(ctx context.Context, workspaceRoot, home string, env []string, out *[]Env, seen map[string]bool) {
	if p.readDir == nil {
		return
	}
	var dirs []string
	if custom := strings.TrimSpace(p.envValue(env, "POETRY_VIRTUALENVS_PATH")); custom != "" {
		dirs = append(dirs, custom)
	}
	switch p.goos {
	case "darwin":
		if home != "" {
			dirs = append(dirs, p.join(home, "Library", "Caches", "pypoetry", "virtualenvs"))
		}
	case "windows":
		if localApp := p.envValue(env, "LOCALAPPDATA"); localApp != "" {
			dirs = append(dirs, p.join(localApp, "pypoetry", "Cache", "virtualenvs"))
		}
	default:
		if xdg := p.envValue(env, "XDG_CACHE_HOME"); xdg != "" {
			dirs = append(dirs, p.join(xdg, "pypoetry", "virtualenvs"))
		} else if home != "" {
			dirs = append(dirs, p.join(home, ".cache", "pypoetry", "virtualenvs"))
		}
	}

	wsPrefix := ""
	if workspaceRoot != "" {
		wsPrefix = strings.ToLower(p.base(workspaceRoot)) + "-"
	}
	var matched, others []string
	for _, baseDir := range dirs {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		entries, err := p.readDir(baseDir)
		if err != nil {
			continue
		}
		for i, entry := range entries {
			if i >= maxDirScanEntries {
				break
			}
			if !entry.isDir {
				continue
			}
			full := p.join(baseDir, entry.name)
			if wsPrefix != "" && strings.HasPrefix(strings.ToLower(entry.name), wsPrefix) {
				matched = append(matched, full)
			} else {
				others = append(others, full)
			}
		}
	}
	for _, dir := range append(matched, others...) {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		p.addDirEnv(dir, SourcePoetry, out, seen)
	}
}

func (p probe) discoverConda(ctx context.Context, home string, env []string, out *[]Env, seen map[string]bool) {
	// 1. ~/.conda/environments.txt lists exact paths to every registered Conda environment.
	if home != "" && p.readFile != nil {
		if data, err := p.readFile(p.join(home, ".conda", "environments.txt")); err == nil {
			for line := range strings.SplitSeq(string(data), "\n") {
				if ctx != nil && ctx.Err() != nil {
					return
				}
				dir := strings.TrimSpace(line)
				if dir != "" {
					p.addDirEnv(dir, SourceConda, out, seen)
				}
			}
		}
	}

	// 2. CONDA_ENVS_PATH directories.
	for _, envsDir := range p.splitList(p.envValue(env, "CONDA_ENVS_PATH")) {
		p.scanEnvChildren(ctx, envsDir, SourceConda, out, seen)
	}

	// 3. Standard Conda installation roots and their envs/ subdirectories.
	var roots []string
	if condaExe := strings.TrimSpace(p.envValue(env, "CONDA_EXE")); condaExe != "" {
		// Typically <root>/bin/conda or <root>\Scripts\conda.exe.
		if binDir := p.dir(condaExe); binDir != "" {
			if root := p.dir(binDir); root != "" && root != binDir {
				roots = append(roots, root)
			}
		}
	}
	if p.isWindows() {
		userProfile := home
		if userProfile == "" {
			userProfile = p.envValue(env, "USERPROFILE")
		}
		localApp := p.envValue(env, "LOCALAPPDATA")
		programData := p.envValue(env, "PROGRAMDATA")
		for _, base := range []string{userProfile, localApp, programData} {
			if base == "" {
				continue
			}
			for _, name := range []string{"miniconda3", "anaconda3", "miniforge3", "mambaforge", "micromamba"} {
				roots = append(roots, p.join(base, name))
			}
		}
		if localApp != "" {
			roots = append(roots, p.join(localApp, "Continuum", "anaconda3"))
		}
		if userProfile != "" {
			p.scanEnvChildren(ctx, p.join(userProfile, ".conda", "envs"), SourceConda, out, seen)
		}
		roots = append(roots, `C:\miniconda3`, `C:\anaconda3`, `C:\miniforge3`)
	} else {
		if home != "" {
			for _, name := range []string{"miniconda3", "anaconda3", "miniforge3", "mambaforge", "micromamba"} {
				roots = append(roots, p.join(home, name))
			}
			roots = append(roots,
				p.join(home, "opt", "miniconda3"),
				p.join(home, "opt", "anaconda3"),
			)
			p.scanEnvChildren(ctx, p.join(home, ".conda", "envs"), SourceConda, out, seen)
		}
		roots = append(roots,
			"/opt/homebrew/Caskroom/miniconda/base",
			"/opt/homebrew/Caskroom/miniforge/base",
			"/opt/homebrew/Caskroom/anaconda/base",
			"/opt/conda",
		)
	}

	for _, root := range roots {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		p.addDirEnv(root, SourceConda, out, seen)
		p.scanEnvChildren(ctx, p.join(root, "envs"), SourceConda, out, seen)
	}
}

func (p probe) discoverPyenv(ctx context.Context, home string, env []string, out *[]Env, seen map[string]bool) {
	if p.readDir == nil {
		return
	}
	var versionsDirs []string
	if root := strings.TrimSpace(p.envValue(env, "PYENV_ROOT")); root != "" {
		versionsDirs = append(versionsDirs, p.join(root, "versions"))
	}
	if home != "" {
		if p.isWindows() {
			versionsDirs = append(versionsDirs,
				p.join(home, ".pyenv", "pyenv-win", "versions"),
				p.join(home, ".pyenv", "versions"),
			)
		} else {
			versionsDirs = append(versionsDirs, p.join(home, ".pyenv", "versions"))
		}
	}
	for _, vdir := range versionsDirs {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		entries, err := p.readDir(vdir)
		if err != nil {
			continue
		}
		for i, entry := range entries {
			if i >= maxDirScanEntries || (ctx != nil && ctx.Err() != nil) {
				break
			}
			if !entry.isDir {
				continue
			}
			verDir := p.join(vdir, entry.name)
			p.addDirEnv(verDir, SourcePyenv, out, seen)
			// pyenv-virtualenv stores virtualenvs under versions/<ver>/envs/<name>.
			p.scanEnvChildren(ctx, p.join(verDir, "envs"), SourcePyenv, out, seen)
		}
	}
}

func (p probe) discoverUV(ctx context.Context, home string, env []string, out *[]Env, seen map[string]bool) {
	var dirs []string
	if custom := strings.TrimSpace(p.envValue(env, "UV_PYTHON_INSTALL_DIR")); custom != "" {
		dirs = append(dirs, custom)
	}
	if p.isWindows() {
		if appData := p.envValue(env, "APPDATA"); appData != "" {
			dirs = append(dirs, p.join(appData, "uv", "python"))
		}
	} else {
		if xdg := p.envValue(env, "XDG_DATA_HOME"); xdg != "" {
			dirs = append(dirs, p.join(xdg, "uv", "python"))
		} else if home != "" {
			dirs = append(dirs, p.join(home, ".local", "share", "uv", "python"))
		}
	}
	for _, dir := range dirs {
		p.scanEnvChildren(ctx, dir, SourceUV, out, seen)
	}
}

func (p probe) discoverVirtualenvwrapper(ctx context.Context, home string, env []string, out *[]Env, seen map[string]bool) {
	if workon := strings.TrimSpace(p.envValue(env, "WORKON_HOME")); workon != "" {
		p.scanEnvChildren(ctx, workon, SourceVirtualEnv, out, seen)
		return
	}
	if home != "" {
		p.scanEnvChildren(ctx, p.join(home, ".virtualenvs"), SourceVirtualEnv, out, seen)
	}
}

func (p probe) scanEnvChildren(ctx context.Context, parent string, source Source, out *[]Env, seen map[string]bool) {
	if parent == "" || p.readDir == nil {
		return
	}
	entries, err := p.readDir(parent)
	if err != nil {
		return
	}
	for i, entry := range entries {
		if i >= maxDirScanEntries || (ctx != nil && ctx.Err() != nil) {
			break
		}
		if !entry.isDir {
			continue
		}
		p.addDirEnv(p.join(parent, entry.name), source, out, seen)
	}
}

func (p probe) discoverSystem(ctx context.Context, env []string, home string, out *[]Env, seen map[string]bool) {
	seenReal := make(map[string]bool)
	addSystemBin := func(candidate string) {
		if candidate == "" || p.isWindowsStoreStub(candidate) {
			return
		}
		st := p.stat(candidate)
		if !st.isRegular || !st.executable {
			return
		}
		info := p.inspectInterpreter(candidate, SourceSystem)
		p.addEnv(info, out, seen, seenReal)
	}

	names := []string{"python3", "python"}
	if p.isWindows() {
		names = []string{"python.exe", "python3.exe"}
	}
	for _, dir := range p.splitList(p.envValue(env, "PATH")) {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		for _, name := range names {
			addSystemBin(p.join(dir, name))
		}
	}

	if p.isWindows() {
		var installRoots []string
		if localApp := p.envValue(env, "LOCALAPPDATA"); localApp != "" {
			installRoots = append(installRoots, p.join(localApp, "Programs", "Python"))
		}
		if programFiles := p.envValue(env, "ProgramFiles"); programFiles != "" {
			installRoots = append(installRoots, programFiles)
		}
		if p.readDir != nil {
			for _, root := range installRoots {
				if ctx != nil && ctx.Err() != nil {
					return
				}
				entries, err := p.readDir(root)
				if err != nil {
					continue
				}
				for i, entry := range entries {
					if i >= maxDirScanEntries {
						break
					}
					if entry.isDir && strings.HasPrefix(strings.ToLower(entry.name), "python") {
						addSystemBin(p.join(root, entry.name, "python.exe"))
					}
				}
			}
		}
		return
	}

	if p.goos == "darwin" {
		for _, candidate := range []string{
			"/opt/homebrew/bin/python3",
			"/usr/local/bin/python3",
		} {
			addSystemBin(candidate)
		}
		if p.readDir != nil {
			fwRoot := "/Library/Frameworks/Python.framework/Versions"
			if entries, err := p.readDir(fwRoot); err == nil {
				for _, entry := range entries {
					if entry.isDir && entry.name != "Current" {
						addSystemBin(p.join(fwRoot, entry.name, "bin", "python3"))
					}
				}
			}
		}
	}
	_ = home
}
