// Package gitx runs Git commands for local working trees.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/recovery"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/wsl"
)

var (
	ErrGitMissing   = errors.New("gitx: git is not installed")
	ErrGitTooOld    = errors.New("gitx: git 2.25 or newer is required")
	ErrNotRepo      = errors.New("gitx: not a git repository")
	ErrLocked       = errors.New("gitx: the repository is locked by another git process")
	ErrAuthRequired = errors.New("gitx: authentication required")
	ErrPushed       = errors.New("gitx: the last commit has been pushed")
	ErrNoCommits    = errors.New("gitx: the repository has no commits")
	// ErrPushRejected reports that a push was rejected and the remote should be fetched first.
	ErrPushRejected = errors.New("gitx: the push was rejected; update first")
	// ErrConflicts reports that an operation stopped with conflicts to resolve.
	ErrConflicts = errors.New("gitx: the operation stopped with conflicts")
	// ErrNotFastForward reports that an update could not fast-forward the branch.
	ErrNotFastForward = errors.New("gitx: the branch cannot be fast-forwarded")
)

// Git describes an executable and the environment in which it runs. Treat its
// fields as immutable while its methods are in use.
type Git struct {
	Path, Version   string
	Env             []string
	WSLDistro       string
	WSLPath         string
	extraEnv        []string // Git-specific overrides, also passed to Git inside WSL.
	proxy           *netproxy.Service
	remoteAuthority string
	remote          RemoteBackend
}

// WithProxy returns a copy that reads the shared service before each explicit
// network command. A nil service keeps the original environment policy.
func (g Git) WithProxy(service *netproxy.Service) Git {
	g.proxy = service
	return g
}

// Detect finds Git and checks that it meets the minimum supported version.
func Detect(env []string, path string) (Git, error) {
	return DetectContext(context.Background(), env, path)
}

// DetectContext finds Git and checks its version within ctx.
func DetectContext(ctx context.Context, env []string, path string) (Git, error) {
	var err error
	if path == "" {
		path, err = shellenv.LookPath(env, "git")
		if err != nil {
			return Git{}, fmt.Errorf("%w: %w", ErrGitMissing, err)
		}
	} else if path, err = fsutil.Abs(path); err != nil {
		return Git{}, err
	}
	git := Git{Path: path, Env: slices.Clone(env)}
	out, err := git.run(ctx, "", commandOptions{}, "--version")
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
		return Git{}, fmt.Errorf("%w: %w", ErrGitMissing, err)
	}
	if err != nil {
		return git, err
	}
	git.Version, err = parseVersion(string(out))
	return git, err
}

// DetectWSLContext locates Git inside a WSL distribution via wsl.exe and
// checks that it meets the minimum supported version.
func DetectWSLContext(ctx context.Context, env []string, distro string) (Git, error) {
	wslPath := wsl.FindExecutable(env)
	if wslPath == "" {
		return Git{}, fmt.Errorf("%w: %w", ErrGitMissing, wsl.ErrNotInstalled)
	}
	return detectWSLWith(ctx, env, wslPath, distro)
}

func detectWSLWith(ctx context.Context, env []string, wslPath, distro string) (Git, error) {
	git := Git{
		Path:      "git",
		Env:       slices.Clone(env),
		WSLDistro: distro,
		WSLPath:   wslPath,
	}
	out, err := git.run(ctx, "", commandOptions{}, "--version")
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
		return Git{}, fmt.Errorf("%w: %w", ErrGitMissing, err)
	}
	if err != nil {
		return git, err
	}
	git.Version, err = parseVersion(string(out))
	return git, err
}

func parseVersion(output string) (string, error) {
	fields := strings.Fields(output)
	if len(fields) < 3 || fields[0] != "git" || fields[1] != "version" {
		return "", fmt.Errorf("gitx: unexpected version output %q", output)
	}
	version := fields[2]
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return "", fmt.Errorf("gitx: invalid Git version %q", version)
	}
	major, majorErr := strconv.ParseUint(parts[0], 10, 32)
	minor, minorErr := strconv.ParseUint(parts[1], 10, 32)
	if majorErr != nil || minorErr != nil {
		return "", fmt.Errorf("gitx: invalid Git version %q", version)
	}
	if major < 2 || major == 2 && minor < 25 {
		return version, ErrGitTooOld
	}
	return version, nil
}

// Trasher moves a local file to the platform's trash.
type Trasher interface {
	Trash(path string) error
}

// Repo represents a Git working tree and is safe for concurrent use.
type Repo struct {
	git       Git
	root      string
	gitDir    string
	commonDir string
	trust     *WorkspaceIdentity

	settingsMu sync.RWMutex
	trasher    Trasher
	quarantine recovery.QuarantineFunc
	backupDir  string
}

// Open finds the working tree containing dir.
func (g Git) Open(dir string) (*Repo, error) {
	return g.OpenContext(context.Background(), dir)
}

// OpenContext finds the working tree containing dir within ctx.
func (g Git) OpenContext(ctx context.Context, dir string) (*Repo, error) {
	if g.IsRemote() {
		style := fsutil.POSIXStyle()
		if !style.IsAbs(dir) {
			return nil, outsideRepo(dir)
		}
		resolvedDir, err := g.remote.ResolvePath(ctx, style.Clean(dir))
		if err != nil {
			return nil, err
		}
		root, err := g.revParsePathContext(ctx, resolvedDir, "--show-toplevel")
		if err != nil {
			return nil, err
		}
		gitDir, err := g.revParsePathContext(ctx, resolvedDir, "--absolute-git-dir")
		if err != nil {
			return nil, err
		}
		commonDir, err := g.revParsePathContext(ctx, resolvedDir, "--git-common-dir")
		if err != nil {
			return nil, err
		}
		commonDir, err = g.remote.ResolvePath(ctx, commonDir)
		if err != nil {
			return nil, err
		}
		g.Env = slices.Clone(g.Env)
		return &Repo{git: g, root: root, gitDir: gitDir, commonDir: commonDir}, nil
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	dir, err = fsutil.Abs(dir)
	if err != nil {
		return nil, err
	}
	root, err := g.revParsePathContext(ctx, dir, "--show-toplevel")
	if err != nil {
		return nil, err
	}
	gitDir, err := g.revParsePathContext(ctx, dir, "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	commonDir, err := g.revParsePathContext(ctx, dir, "--git-common-dir")
	if err != nil {
		return nil, err
	}
	commonDir, err = filepath.EvalSymlinks(commonDir)
	if err != nil {
		return nil, err
	}
	g.Env = slices.Clone(g.Env)
	return &Repo{git: g, root: root, gitDir: gitDir, commonDir: commonDir}, nil
}

func (g Git) revParsePath(dir, arg string) (string, error) {
	return g.revParsePathContext(context.Background(), dir, arg)
}

func (g Git) revParsePathContext(ctx context.Context, dir, arg string) (string, error) {
	out, err := g.run(ctx, dir, commandOptions{}, "rev-parse", arg)
	if err != nil {
		return "", err
	}
	raw := strings.TrimSuffix(string(out), "\n")
	if raw == "" {
		return "", fmt.Errorf("gitx: rev-parse %s returned an empty path", arg)
	}
	return g.hostPath(dir, raw)
}

// Init initializes a working tree at dir.
func (g Git) Init(dir string) error {
	return g.InitContext(context.Background(), dir)
}

// InitContext initializes a working tree at dir within ctx.
func (g Git) InitContext(ctx context.Context, dir string) error {
	target, err := g.execHostPath(dir)
	if err != nil {
		return err
	}
	_, err = g.run(ctx, "", commandOptions{}, "init", "--", target)
	return err
}

// Root returns the absolute working-tree path.
func (r *Repo) Root() string { return r.root }

// GitDir returns the absolute directory holding per-worktree metadata.
func (r *Repo) GitDir() string { return r.gitDir }

// CommonDir returns the absolute directory holding shared Git refs and objects.
func (r *Repo) CommonDir() string { return r.commonDir }

// Keys exist only while a writer owns a lock. Closing its channel wakes callers
// which have been waiting for the same repository's shared Git directory.
var repoWriters sync.Map // map[string]chan struct{}

func (r *Repo) write(ctx context.Context, fn func() error) error {
	key := r.commonDir
	if r.IsRemote() {
		key = "ssh://" + r.git.remoteAuthority + r.commonDir
	} else if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	done := make(chan struct{})
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		previous, loaded := repoWriters.LoadOrStore(key, done)
		if !loaded {
			defer func() {
				repoWriters.Delete(key)
				close(done)
			}()
			return fn()
		}
		select {
		case <-previous.(chan struct{}):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

type commandOptions struct {
	stdin       io.Reader
	stdout      io.Writer
	progress    func(string)
	env         []string
	trust       *WorkspaceIdentity
	network     bool
	isPush      bool
	upstreamRef string
}

func (r *Repo) run(ctx context.Context, args ...string) ([]byte, error) {
	return r.runWith(ctx, commandOptions{}, args...)
}

func (r *Repo) runWith(ctx context.Context, opts commandOptions, args ...string) ([]byte, error) {
	if r.trust != nil {
		return r.git.runTrusted(ctx, *r.trust, r.root, opts, args...)
	}
	return r.git.run(ctx, r.root, opts, args...)
}

func parseWSLHostPath(p string) (wsl.Target, bool) {
	const extendedUNC = "//?/UNC/"
	if len(p) > len(extendedUNC) && strings.EqualFold(strings.ReplaceAll(p[:len(extendedUNC)], `\`, "/"), extendedUNC) {
		p = "//" + p[len(extendedUNC):]
	}
	return wsl.ParsePath(p)
}

func (g Git) execPath(p string) string {
	if g.WSLDistro == "" {
		return p
	}
	if target, ok := parseWSLHostPath(p); ok && strings.EqualFold(target.Distro, g.WSLDistro) {
		return target.LinuxPath
	}
	return p
}

func (g Git) execHostPath(p string) (string, error) {
	if g.IsRemote() {
		style := fsutil.POSIXStyle()
		if !style.IsAbs(p) {
			return "", fmt.Errorf("gitx: remote path %q must be an absolute POSIX path", p)
		}
		return style.Clean(p), nil
	}
	if g.WSLDistro == "" {
		return p, nil
	}
	linuxPath := g.execPath(p)
	if strings.HasPrefix(linuxPath, "//") || strings.ContainsRune(linuxPath, '\\') ||
		len(linuxPath) > 1 && linuxPath[1] == ':' {
		return "", fmt.Errorf("gitx: path %q is not accessible in WSL distribution %q", p, g.WSLDistro)
	}
	return linuxPath, nil
}

func checkWSLHostPath(raw string) error {
	if strings.ContainsRune(raw, '\\') {
		return fmt.Errorf("gitx: Linux path %q cannot be represented as a Windows path", raw)
	}
	return nil
}

func (g Git) hostPath(dir, raw string) (string, error) {
	if g.IsRemote() {
		style := fsutil.POSIXStyle()
		if !style.IsAbs(raw) {
			return style.Join(dir, raw), nil
		}
		return style.Clean(raw), nil
	}
	if g.WSLDistro != "" {
		if err := checkWSLHostPath(raw); err != nil {
			return "", err
		}
		if !path.IsAbs(raw) {
			raw = path.Join(g.execPath(dir), raw)
		}
		return wsl.WindowsPath(g.WSLDistro, raw), nil
	}
	name := filepath.FromSlash(raw)
	if !filepath.IsAbs(name) {
		name = filepath.Join(dir, name)
	}
	return name, nil
}

func (g Git) nullDevice() string {
	if g.IsRemote() || g.WSLDistro != "" {
		return "/dev/null"
	}
	return os.DevNull
}

func (g Git) run(ctx context.Context, dir string, opts commandOptions, args ...string) ([]byte, error) {
	if g.IsRemote() {
		return g.runRemote(ctx, dir, opts, args)
	}
	cmd, proxyEnv, err := g.command(ctx, dir, opts, args)
	if err != nil {
		return nil, err
	}
	cmd.Stdin = opts.stdin
	// Descendants may retain the Git process's stdout and stderr pipes.
	cmd.WaitDelay = 250 * time.Millisecond
	configureProcess(cmd)

	var stdout bytes.Buffer
	stderr := progressWriter{progress: opts.progress, proxyEnv: proxyEnv}
	cmd.Stderr = &stderr
	if opts.stdout != nil {
		cmd.Stdout = opts.stdout
	} else if !opts.network {
		cmd.Stdout = &stdout
	}
	if proxyEnv != nil && opts.trust != nil {
		// A system credential prompt can delay launch after the first check.
		if err := opts.trust.Validate(); err != nil {
			return nil, err
		}
	}
	err = cmd.Run()
	stderr.finish(ctx.Err() != nil)
	if err != nil {
		return stdout.Bytes(), commandFailure(ctx, err, &stderr, opts)
	}
	return stdout.Bytes(), nil
}

func commandFailure(ctx context.Context, err error, stderr *progressWriter, opts commandOptions) error {
	raw := stderr.raw.String()
	kind := gitErrorKind(raw, opts.isPush)
	exit, exited := err.(*exec.ExitError)
	remoteExit, isRemoteExit := err.(*RemoteExitError)
	if (exited || isRemoteExit) && opts.upstreamRef != "" && ctx.Err() == nil && kind != ErrAuthRequired && missingFetchUpstreamRef(raw, opts.upstreamRef) {
		return ErrNoUpstream
	}
	diagnostic := raw
	if stderr.proxyEnv != nil {
		diagnostic = stderr.safe.String()
		if submodules, ok := kind.(*SubmoduleNotPushedError); ok {
			submodules.Paths = unchangedSubmodulePaths(submodules.Paths, diagnostic)
		}
	}
	if exited {
		exit.Stderr = []byte(diagnostic)
	} else if isRemoteExit {
		remoteExit.Stderr = []byte(diagnostic)
	}
	if kind != nil {
		err = fmt.Errorf("%w: %w", kind, err)
	}
	if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
		err = fmt.Errorf("%w: %w", ctxErr, err)
	}
	if message := strings.TrimSpace(diagnostic); message != "" {
		return fmt.Errorf("gitx: %s: %w", message, err)
	}
	return fmt.Errorf("gitx: %w", err)
}

func unchangedSubmodulePaths(paths []string, diagnostic string) []string {
	safe := submodulePushError(diagnostic)
	if safe == nil {
		return nil
	}
	var unchanged []string
	for _, name := range paths {
		if slices.Contains(safe.Paths, name) {
			unchanged = append(unchanged, strings.Clone(name))
		}
	}
	return unchanged
}

func gitErrorKind(stderr string, isPush bool) error {
	if isPush {
		if err := submodulePushError(stderr); err != nil {
			return err
		}
	}
	message := strings.ToLower(stderr)
	switch {
	case strings.Contains(message, "fatal: not a git repository"),
		strings.Contains(message, "fatal: this operation must be run in a work tree"):
		return ErrNotRepo
	case strings.Contains(message, "index.lock"),
		strings.Contains(message, "unable to create ") && strings.Contains(message, ".lock"):
		return ErrLocked
	case strings.Contains(message, "could not read username"),
		strings.Contains(message, "authentication failed"),
		strings.Contains(message, "terminal prompts disabled"),
		strings.Contains(message, "permission denied (publickey"):
		return ErrAuthRequired
	case isPush && (strings.Contains(message, "[rejected]") ||
		strings.Contains(message, "non-fast-forward") || strings.Contains(message, "fetch first")):
		return ErrPushRejected
	case strings.HasPrefix(stderr, "CONFLICT"), strings.Contains(stderr, "\nCONFLICT"),
		strings.Contains(message, "conflict ("),
		strings.Contains(message, "automatic merge failed"), strings.Contains(message, "could not apply"):
		return ErrConflicts
	case strings.Contains(message, "not possible to fast-forward"):
		return ErrNotFastForward
	default:
		return nil
	}
}

type progressWriter struct {
	raw       bytes.Buffer
	safe      strings.Builder
	lineStart int
	progress  func(string)
	proxyEnv  []string
	eof       bool
}

func (w *progressWriter) ReadFrom(reader io.Reader) (int64, error) {
	// os/exec copies the pipe with io.Copy, but a nonzero exit can hide its
	// read error from Cmd.Wait. Keep track of whether stderr reached EOF.
	n, err := io.Copy(struct{ io.Writer }{w}, reader)
	w.eof = err == nil
	return n, err
}

func (w *progressWriter) Write(data []byte) (int, error) {
	start := w.raw.Len()
	n, err := w.raw.Write(data)
	if w.progress == nil && w.proxyEnv == nil {
		return n, err
	}
	raw := w.raw.Bytes()
	for i, separator := range data {
		if separator != '\r' && separator != '\n' {
			continue
		}
		end := start + i
		w.emit(raw[w.lineStart:end], false)
		w.lineStart = end + 1
		if w.proxyEnv != nil {
			w.safe.WriteByte(separator)
		}
	}
	return n, err
}

func (w *progressWriter) emit(line []byte, truncated bool) {
	if len(line) == 0 {
		return
	}
	safe := string(line)
	if w.proxyEnv != nil {
		const marker = "[redacted]"
		if truncated {
			safe = marker
		} else {
			safe = netproxy.Redact(safe, w.proxyEnv)
		}
		// Preserve the indentation Git uses to separate submodule paths.
		if safe == marker && bytes.HasPrefix(line, []byte("  ")) {
			safe = "  " + marker
		}
		w.safe.WriteString(safe)
	}
	if w.progress != nil && !truncated {
		w.progress(safe)
	}
}

func (w *progressWriter) finish(canceled bool) {
	if w.progress == nil && w.proxyEnv == nil {
		return
	}
	truncated := w.proxyEnv != nil && (!w.eof || canceled)
	w.emit(w.raw.Bytes()[w.lineStart:], truncated)
}
