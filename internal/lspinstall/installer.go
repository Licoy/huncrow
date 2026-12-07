// Package lspinstall installs language servers and ACP adapters into the application's data directory.
package lspinstall

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
)

var (
	ErrUnsupported = errors.New("language server installation is unsupported")
	ErrChecksum    = errors.New("download checksum mismatch")
	ErrNeedsGo     = errors.New("Go executable is required")
	ErrNeedsNode   = errors.New("Node.js and npm are required")
)

// Options describes the installation directory, login-shell environment, and
// optional overrides for downloads and platform detection.
type Options struct {
	Root     string
	Env      []string
	Client   *http.Client
	Platform Platform
}

// InstallOptions applies to one install and its dependencies. Keep Proxy
// unchanged while passing it to InstallWithOptions.
type InstallOptions struct {
	Proxy    *netproxy.Snapshot
	Progress func(Progress)
}

// Reason explains why an installation is unavailable. The zero value indicates
// support.
type Reason int

const (
	ReasonUnsupportedPlatform Reason = iota + 1
	ReasonNeedsGo
	ReasonNeedsNode
)

type Availability struct {
	Supported bool
	Reason    Reason
	Version   string
	Size      int64
}

type Installed struct {
	Version string   `json:"version"`
	Command []string `json:"command"` // Executable and script paths are absolute.
}

type Stage int

const (
	StageDownload Stage = iota
	StageVerify
	StageExtract
	StageInstall
)

type Progress struct {
	Stage       Stage
	Done, Total int64
}

// Installer installs packages under Root. Its methods are safe for
// concurrent use, and operations on the same package are serialized. Use one
// Installer per root.
type Installer struct {
	root     string
	rootErr  error
	env      []string
	client   *http.Client
	platform Platform
	packages map[string]packageSpec
	archive  func(context.Context, *http.Client, asset, string, func(Progress)) error

	mu      sync.Mutex // Protects state.json, directory publication and cleanup.
	locks   map[string]chan struct{}
	staging map[string]struct{}
	nodeUse map[string]int

	nodeMu      sync.Mutex // Serializes and caches system Node.js probing for this immutable env.
	nodeProbed  bool
	nodePath    string
	nodeVersion string
	nodeNPMCLI  string
}

func New(opts Options) *Installer {
	root, err := filepath.Abs(opts.Root)
	if opts.Root == "" {
		err = errors.New("language server installation root is required")
	}
	platform := opts.Platform
	if platform == (Platform{}) {
		platform = detectPlatform(runtime.GOOS, runtime.GOARCH, hasMuslLoader)
	}
	client := opts.Client
	if client == nil {
		client = newHTTPClient(opts.Env)
	}
	return &Installer{
		root: root, rootErr: err, env: append([]string{}, opts.Env...), client: client,
		platform: platform, packages: manifest, archive: installArchive,
		locks: make(map[string]chan struct{}), staging: make(map[string]struct{}), nodeUse: make(map[string]int),
	}
}

// Handles reports whether the built-in manifest has a recipe for name.
func Handles(name string) bool {
	_, ok := manifest[name]
	return ok
}

// Handles reports whether the installer has a recipe for name.
func (in *Installer) Handles(name string) bool {
	_, ok := in.packages[name]
	return ok
}

// NPM reports whether name is installed from npm. Its availability size then
// only counts a possible portable Node download.
func (in *Installer) NPM(name string) bool {
	spec, ok := in.packages[name]
	return ok && spec.kind == kindNPM
}

// Available reports support and known download size. npm availability may
// briefly run Node to check its version.
func (in *Installer) Available(name string) Availability {
	spec, ok := in.packages[name]
	if !ok {
		return Availability{Reason: ReasonUnsupportedPlatform}
	}
	a := Availability{Supported: true, Version: spec.version}
	switch spec.kind {
	case kindArchive:
		entry, ok := spec.assets[in.platform.key()]
		a.Size = entry.size
		if !ok {
			a.Reason = ReasonUnsupportedPlatform
		}
	case kindGo:
		if _, err := in.lookPath("go"); err != nil {
			a.Reason = ReasonNeedsGo
		}
	case kindNPM:
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		node, cli := in.systemNodeAndNPM(ctx, spec.minNode)
		if node == "" || cli == "" {
			a.Size, a.Reason = in.portableNodeAvailability(spec.minNode)
		}
	}
	a.Supported = a.Reason == 0
	return a
}

func (in *Installer) portableNodeAvailability(minimum string) (int64, Reason) {
	spec := in.packages["node"]
	if !nodeAtLeast(spec.version, minimum) {
		return 0, ReasonNeedsNode
	}
	if node, ok := in.Installed("node"); ok && node.Version == spec.version && npmCLI(node.Command[0]) != "" {
		return 0, 0
	}
	if entry, ok := spec.assets[in.platform.key()]; ok {
		return entry.size, 0
	}
	return 0, ReasonNeedsNode
}

// Install installs or updates name and its dependencies with the default
// client and environment. See InstallWithOptions for progress semantics.
func (in *Installer) Install(ctx context.Context, name string, progress func(Progress)) (Installed, error) {
	return in.InstallWithOptions(ctx, name, InstallOptions{Progress: progress})
}

// InstallWithOptions installs or updates name and its dependencies. Progress
// runs on the installing goroutine. It may query status and must not start a
// conflicting install or uninstall synchronously.
func (in *Installer) InstallWithOptions(ctx context.Context, name string, opts InstallOptions) (Installed, error) {
	if opts.Proxy != nil {
		proxy := *opts.Proxy
		opts.Proxy = &proxy
	}
	opts.Progress = limitProgress(opts.Progress)
	version, err := in.install(ctx, name, opts)
	if err != nil {
		return Installed{}, fmt.Errorf("install %s: %w", name, err)
	}
	return version, nil
}

func (in *Installer) install(ctx context.Context, name string, opts InstallOptions) (Installed, error) {
	spec, ok := in.packages[name]
	if !ok {
		return Installed{}, ErrUnsupported
	}
	if in.rootErr != nil {
		return Installed{}, in.rootErr
	}
	unlock, err := in.lock(ctx, name)
	if err != nil {
		return Installed{}, err
	}
	defer unlock()
	return in.installLocked(ctx, name, spec, opts)
}

func (in *Installer) installLocked(ctx context.Context, name string, spec packageSpec, opts InstallOptions) (_ Installed, err error) {
	if !validComponent(name) || !validComponent(spec.version) {
		return Installed{}, fmt.Errorf("invalid package name or version: %q %q", name, spec.version)
	}
	if current, ok := in.Installed(name); ok && current.Version == spec.version {
		return current, nil
	}
	job, err := in.newStaging()
	if err != nil {
		return Installed{}, err
	}
	defer func() { err = errors.Join(err, in.removeStaging(job)) }()
	staging := filepath.Join(job, "content")
	if err := os.Mkdir(staging, 0o700); err != nil {
		return Installed{}, err
	}
	staged, release, err := in.populate(ctx, stageInput{name, spec, staging}, opts)
	if err != nil {
		return Installed{}, err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return Installed{}, err
	}
	if err := removeQuarantine(staging); err != nil {
		return Installed{}, fmt.Errorf("clear quarantine: %w", err)
	}
	return in.publish(ctx, staging, staged)
}

type stageInput struct {
	name string
	spec packageSpec
	path string
}

func (in *Installer) populate(ctx context.Context, input stageInput, opts InstallOptions) (pendingInstall, func(), error) {
	name, spec, path := input.name, input.spec, input.path
	pending := pendingInstall{name: name, version: spec.version}
	release := func() {}
	switch spec.kind {
	case kindArchive:
		entry, ok := spec.assets[in.platform.key()]
		if !ok {
			return pendingInstall{}, nil, ErrUnsupported
		}
		pending.entry = filepath.FromSlash(entry.executable)
		if err := in.installArchive(ctx, entry, path, opts); err != nil {
			return pendingInstall{}, nil, err
		}
	case kindGo:
		executable, err := in.installGo(ctx, path, spec.version, opts)
		if err != nil {
			return pendingInstall{}, nil, err
		}
		pending.entry = executable
	case kindNPM:
		node, unpin, err := in.installNPM(ctx, path, spec, opts)
		if err != nil {
			return pendingInstall{}, nil, err
		}
		pending.entry, pending.node, release = filepath.FromSlash(spec.entry), node, unpin
		pending.args = spec.args
	}
	return pending, release, nil
}

func (in *Installer) lock(ctx context.Context, name string) (func(), error) {
	in.mu.Lock()
	lock, ok := in.locks[name]
	if !ok {
		lock = make(chan struct{}, 1)
		in.locks[name] = lock
	}
	in.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case lock <- struct{}{}:
		unlock := func() { <-lock }
		if err := ctx.Err(); err != nil {
			unlock()
			return nil, err
		}
		return unlock, nil
	}
}

func (in *Installer) newStaging() (string, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	dir := filepath.Join(in.root, ".tmp")
	if err := makeManagedDir(dir); err != nil {
		return "", err
	}
	path, err := os.MkdirTemp(dir, "install-")
	if err == nil {
		in.staging[path] = struct{}{}
	}
	return path, err
}

func (in *Installer) removeStaging(path string) error {
	in.mu.Lock()
	defer in.mu.Unlock()
	delete(in.staging, path)
	return os.RemoveAll(path)
}

func limitProgress(report func(Progress)) func(Progress) {
	var previous Progress
	var last time.Time
	return func(p Progress) {
		if report == nil {
			return
		}
		now := time.Now()
		newStage := last.IsZero() || p.Stage != previous.Stage
		finished := p.Stage == StageDownload && p.Total > 0 && p.Done == p.Total && p != previous
		if newStage || finished || p != previous && now.Sub(last) >= 250*time.Millisecond {
			previous, last = p, now
			report(p)
		}
	}
}
