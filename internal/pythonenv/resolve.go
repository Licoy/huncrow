package pythonenv

import (
	"context"
	"runtime"
	"strings"
)

// ResolveOptions controls how a configured Python path is resolved.
type ResolveOptions struct {
	WorkspaceRoot string
	HomeDir       string
	GOOS          string
	Env           []string
}

// Resolve resolves rawPath (an interpreter binary, virtual/conda environment
// directory, bin/Scripts directory, workspace-relative path, ${workspaceFolder}
// template, ~/ path, or bare executable on PATH) into a validated Env.
// It never falls back to another interpreter if rawPath is invalid or missing.
func Resolve(rawPath string, opts ResolveOptions) (Env, error) {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	return nativeProbe(goos).resolve(rawPath, opts, SourceConfigured)
}

// ResolveWithStat resolves rawPath using caller-supplied stat checks (for
// example, over a remote SSH workspace) without touching the local filesystem.
func ResolveWithStat(rawPath string, opts ResolveOptions, statFn func(string) (exists, isDir, isRegular bool)) (Env, error) {
	goos := opts.GOOS
	if goos == "" {
		goos = "linux"
	}
	p := probe{
		goos: goos,
		stat: func(name string) fileStat {
			if statFn == nil {
				return fileStat{}
			}
			exists, isDir, isRegular := statFn(name)
			return fileStat{
				exists:     exists,
				isDir:      isDir,
				isRegular:  isRegular,
				executable: isRegular,
			}
		},
	}
	return p.resolve(rawPath, opts, SourceConfigured)
}

// ResolveEffective selects the active Python environment for a workspace:
//  1. configured (Huncrow workspace setting) — strictly validated, no fallback on error.
//  2. vscodePath (trusted .vscode/settings.json) — strictly validated, no fallback on error.
//  3. Auto-discovery — workspace envs (when AllowWorkspaceAuto is true), active
//     env vars, then system PATH interpreters. Returns ErrNoInterpreter if none exist.
func ResolveEffective(ctx context.Context, configured, vscodePath string, opts DiscoverOptions) (Env, error) {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	return nativeProbe(goos).resolveEffective(ctx, configured, vscodePath, opts)
}

func (p probe) resolveEffective(ctx context.Context, configured, vscodePath string, opts DiscoverOptions) (Env, error) {
	resOpts := ResolveOptions{
		WorkspaceRoot: opts.WorkspaceRoot,
		HomeDir:       opts.HomeDir,
		GOOS:          p.goos,
		Env:           opts.Env,
	}
	if strings.TrimSpace(configured) != "" {
		return p.resolve(configured, resOpts, SourceConfigured)
	}
	if strings.TrimSpace(vscodePath) != "" {
		return p.resolve(vscodePath, resOpts, SourceVSCode)
	}
	if env, ok := p.autoDetectBest(ctx, opts); ok {
		return env, nil
	}
	return Env{}, &ResolveError{Err: ErrNoInterpreter}
}

func (p probe) resolve(rawPath string, opts ResolveOptions, source Source) (Env, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return Env{}, &ResolveError{Err: ErrEmptyPath}
	}
	if err := ValidatePath(trimmed); err != nil {
		return Env{}, &ResolveError{Path: trimmed, Err: err}
	}

	expanded, err := p.expandPath(trimmed, opts.WorkspaceRoot, opts.HomeDir)
	if err != nil {
		return Env{}, err
	}

	// Bare command name without path separators (e.g. ".venv" or "python3"):
	// prefer an existing workspace-relative directory/file first, else PATH lookup.
	if !p.hasPathSep(expanded) {
		if opts.WorkspaceRoot != "" {
			candidate := p.join(opts.WorkspaceRoot, expanded)
			if st := p.stat(candidate); st.exists {
				return p.resolveExisting(candidate, st, source)
			}
		}
		if p.lookPath != nil {
			if found, lookErr := p.lookPath(opts.Env, expanded); lookErr == nil && found != "" {
				st := p.stat(found)
				if st.exists {
					return p.resolveExisting(found, st, source)
				}
			}
		}
		return Env{}, &ResolveError{Path: expanded, Err: ErrNotFound}
	}

	target := expanded
	if !p.isAbs(target) {
		if opts.WorkspaceRoot != "" {
			target = p.join(opts.WorkspaceRoot, target)
		} else {
			target = p.clean(target)
		}
	} else {
		target = p.clean(target)
	}

	st := p.stat(target)
	if !st.exists && p.isWindows() && !strings.HasSuffix(strings.ToLower(target), ".exe") {
		if exeTarget := target + ".exe"; p.stat(exeTarget).exists {
			target = exeTarget
			st = p.stat(exeTarget)
		}
	}
	if !st.exists {
		return Env{}, &ResolveError{Path: target, Err: ErrNotFound}
	}
	return p.resolveExisting(target, st, source)
}

func (p probe) expandPath(raw, workspaceRoot, homeDir string) (string, error) {
	out := raw
	if workspaceRoot != "" {
		out = strings.ReplaceAll(out, "${workspaceFolder}", workspaceRoot)
	}
	if out == "~" {
		if homeDir == "" {
			return "", &ResolveError{Path: raw, Err: ErrNotFound}
		}
		return p.clean(homeDir), nil
	}
	if rest, ok := strings.CutPrefix(out, "~/"); ok {
		if homeDir == "" {
			return "", &ResolveError{Path: raw, Err: ErrNotFound}
		}
		return p.join(homeDir, rest), nil
	}
	if p.isWindows() {
		if rest, ok := strings.CutPrefix(out, `~\`); ok {
			if homeDir == "" {
				return "", &ResolveError{Path: raw, Err: ErrNotFound}
			}
			return p.join(homeDir, rest), nil
		}
	}
	return out, nil
}

func (p probe) resolveExisting(target string, st fileStat, source Source) (Env, error) {
	if st.isDir {
		interpreter, ok := p.findInterpreterInDir(target)
		if !ok {
			return Env{}, &ResolveError{Path: target, Err: ErrNoInterpreterInDir}
		}
		return p.inspectInterpreter(interpreter, source), nil
	}
	if !st.isRegular || !st.executable {
		return Env{}, &ResolveError{Path: target, Err: ErrNotExecutable}
	}
	return p.inspectInterpreter(target, source), nil
}

func (p probe) findInterpreterInDir(dir string) (string, bool) {
	var candidates []string
	if p.isWindows() {
		candidates = []string{
			p.join(dir, "Scripts", "python.exe"),
			p.join(dir, "python.exe"),
			p.join(dir, "bin", "python.exe"),
			p.join(dir, "Scripts", "python3.exe"),
			p.join(dir, "python3.exe"),
		}
	} else {
		candidates = []string{
			p.join(dir, "bin", "python"),
			p.join(dir, "bin", "python3"),
			p.join(dir, "python"),
			p.join(dir, "python3"),
		}
	}
	for _, candidate := range candidates {
		st := p.stat(candidate)
		if st.isRegular && st.executable {
			return candidate, true
		}
	}
	return "", false
}
