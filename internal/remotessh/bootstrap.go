package remotessh

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
)

const (
	probeBeginMarker        = "__HUNCROW_PROBE_BEGIN__"
	probeEndMarker          = "__HUNCROW_PROBE_END__"
	remoteDownloadSHAPrefix = "__HUNCROW_REMOTE_DL_SHA256__="
)

// BootstrapStage identifies the current phase of connecting and deploying the
// remote huncrow-remote server.
type BootstrapStage string

const (
	StageConnecting     BootstrapStage = "connecting"
	StageProbing        BootstrapStage = "probing"
	StageDownloading    BootstrapStage = "downloading"
	StageUploading      BootstrapStage = "uploading"
	StageStartingDaemon BootstrapStage = "starting_daemon"
	StageReady          BootstrapStage = "ready"
)

// BootstrapProgress carries progress updates during remote bootstrap.
// It is a plain value type; mutate on a single goroutine.
type BootstrapProgress struct {
	Stage BootstrapStage
	Done  int64 // bytes transferred for downloading/uploading when known
	Total int64 // total bytes when known (<=0 if unknown)
}

// ProbeResult describes the remote host environment and existing huncrow-remote binary.
// It is a plain value type; mutate on a single goroutine.
type ProbeResult struct {
	Platform        Platform
	HomeDir         string
	BinaryPath      string
	BinaryExists    bool
	BinarySHA256    string
	MatchesExpected bool
}

// BootstrapOptions configures remote probing and verified huncrow-remote deployment.
// It is a plain value type; mutate on a single goroutine.
type BootstrapOptions struct {
	SSH     CommandOptions
	Version string // required; caller reads from mygo.json without hardcoding

	InstallMode InstallMode   // defaults to InstallModeLocalUpload
	Release     ReleaseConfig // release download source & optional Ed25519 public key

	// CacheDir overrides <UserDataDir>/remote-cache when non-empty.
	CacheDir    string
	UserDataDir string

	// Proxy provides Huncrow's proxy-aware HTTP client for release downloads.
	Proxy *netproxy.Service
	// HTTPClient optionally supplies the base HTTP client (e.g. for custom TLS in tests).
	HTTPClient *http.Client

	// DevProvider, when non-nil, supplies locally cross-compiled binaries instead
	// of downloading GitHub Release archives.
	DevProvider DevBinaryProvider

	// ExpectedBinarySHA256 optionally asserts the installed binary's SHA-256 directly
	// (enabling fast-path skip without network access when already installed).
	ExpectedBinarySHA256 string
	// ExpectedArchiveSHA256 optionally supplies the archive SHA-256 directly
	// (skipping SHA256SUMS fetch, e.g. in remoteDownload air-gapped setups).
	ExpectedArchiveSHA256 string

	// OnProgress receives bootstrap lifecycle and byte transfer updates.
	OnProgress func(BootstrapProgress)
}

// BootstrapResult reports the deployed and verified remote huncrow-remote server.
// It is a plain value type; mutate on a single goroutine.
type BootstrapResult struct {
	Platform     Platform
	HomeDir      string
	BinaryPath   string
	BinarySHA256 string
	Installed    bool // true when binary was uploaded or downloaded to remote
	FromCache    bool // true when verified binary came from local cache
}

// ProxyOptions configures starting the remote huncrow-remote proxy over SSH.
// It is a plain value type; mutate on a single goroutine.
type ProxyOptions struct {
	SSH         CommandOptions
	BinaryPath  string // required: BootstrapResult.BinaryPath
	HomeDir     string // used to derive default socket/token paths under ~/.huncrow-server/
	SocketPath  string // optional; defaults to <HomeDir>/.huncrow-server/daemon.sock
	TokenFile   string // optional; defaults to <HomeDir>/.huncrow-server/daemon.token
	IdleTimeout time.Duration
	DirectStdio bool     // when true, runs "<binary> stdio" instead of "proxy"
	ExtraArgs   []string // optional additional flags
	OnProgress  func(BootstrapProgress)
}

// Probe queries the remote host's OS, CPU architecture, HOME directory, and
// whether ~/.huncrow-server/bin/<version>-<os>-<arch>/huncrow-remote exists
// along with its SHA-256 checksum in a single POSIX sh SSH roundtrip.
func Probe(ctx context.Context, sshOpts CommandOptions, version string, expectedSHA256 string) (ProbeResult, error) {
	ver, err := validateVersion(version)
	if err != nil {
		return ProbeResult{}, err
	}
	if expectedSHA256 != "" && !reHexSHA256.MatchString(expectedSHA256) {
		return ProbeResult{}, fmt.Errorf("%w: invalid expected sha256", ErrInvalidConfig)
	}

	cmd := buildProbeCommand(ver)
	res, err := RunSSH(ctx, sshOpts, cmd, nil)
	if err != nil {
		return ProbeResult{}, err
	}
	probe, err := parseProbeOutput(string(res.Stdout))
	if err != nil {
		return ProbeResult{}, err
	}
	if !probe.Platform.Valid() {
		return probe, fmt.Errorf("%w: %s/%s", ErrUnsupportedPlatform, probe.Platform.OS, probe.Platform.Arch)
	}
	if expectedSHA256 != "" && probe.BinaryExists && strings.EqualFold(probe.BinarySHA256, expectedSHA256) {
		probe.MatchesExpected = true
	}
	return probe, nil
}

// EnsureServer probes the remote host and ensures a SHA-256 verified
// huncrow-remote binary for opts.Version is installed at
// ~/.huncrow-server/bin/<version>-<os>-<arch>/huncrow-remote.
func EnsureServer(ctx context.Context, opts BootstrapOptions) (BootstrapResult, error) {
	ver, err := validateVersion(opts.Version)
	if err != nil {
		return BootstrapResult{}, err
	}
	mode := opts.InstallMode
	if mode == "" {
		mode = InstallModeLocalUpload
	}
	if mode != InstallModeLocalUpload && mode != InstallModeRemoteDownload {
		return BootstrapResult{}, fmt.Errorf("%w: unsupported install mode %q", ErrInvalidConfig, mode)
	}
	if opts.ExpectedBinarySHA256 != "" && !reHexSHA256.MatchString(opts.ExpectedBinarySHA256) {
		return BootstrapResult{}, fmt.Errorf("%w: invalid ExpectedBinarySHA256", ErrInvalidConfig)
	}
	if opts.ExpectedArchiveSHA256 != "" && !reHexSHA256.MatchString(opts.ExpectedArchiveSHA256) {
		return BootstrapResult{}, fmt.Errorf("%w: invalid ExpectedArchiveSHA256", ErrInvalidConfig)
	}

	emit := func(stage BootstrapStage) {
		if opts.OnProgress != nil {
			opts.OnProgress(BootstrapProgress{Stage: stage})
		}
	}

	emit(StageConnecting)
	emit(StageProbing)
	probe, err := Probe(ctx, opts.SSH, ver, opts.ExpectedBinarySHA256)
	if err != nil {
		return BootstrapResult{}, err
	}

	// Fast path 1: caller already supplied expected binary SHA-256 and remote matches.
	if probe.MatchesExpected {
		return BootstrapResult{
			Platform:     probe.Platform,
			HomeDir:      probe.HomeDir,
			BinaryPath:   probe.BinaryPath,
			BinarySHA256: probe.BinarySHA256,
			Installed:    false,
		}, nil
	}

	// Dev-mode local cross-build provider path.
	if opts.DevProvider != nil {
		artifact, err := opts.DevProvider.BuildBinary(ctx, probe.Platform, ver)
		if err != nil {
			return BootstrapResult{}, err
		}
		if opts.ExpectedBinarySHA256 != "" && !strings.EqualFold(artifact.SHA256, opts.ExpectedBinarySHA256) {
			return BootstrapResult{}, fmt.Errorf("%w: dev binary sha256 mismatch", ErrChecksumMismatch)
		}
		if probe.BinaryExists && strings.EqualFold(probe.BinarySHA256, artifact.SHA256) {
			return BootstrapResult{
				Platform:     probe.Platform,
				HomeDir:      probe.HomeDir,
				BinaryPath:   probe.BinaryPath,
				BinarySHA256: probe.BinarySHA256,
				Installed:    false,
				FromCache:    artifact.FromCache,
			}, nil
		}
		if err := uploadAndInstallBinary(ctx, opts.SSH, ver, probe.Platform, artifact, opts.OnProgress); err != nil {
			return BootstrapResult{}, err
		}
		return BootstrapResult{
			Platform:     probe.Platform,
			HomeDir:      probe.HomeDir,
			BinaryPath:   probe.BinaryPath,
			BinarySHA256: artifact.SHA256,
			Installed:    true,
			FromCache:    artifact.FromCache,
		}, nil
	}

	// Remote download mode: obtain expected archive SHA-256 locally, then let remote fetch & verify.
	if mode == InstallModeRemoteDownload {
		return ensureServerRemoteDownload(ctx, opts, ver, probe)
	}

	// Default mode: local-download-then-SSH-upload with local cache verification.
	cacheDir, err := resolveCacheDir(opts)
	if err != nil {
		return BootstrapResult{}, err
	}

	// Fast path 2: verified local cache hit.
	if cached, ok, err := loadCachedBinary(ctx, cacheDir, ver, probe.Platform, opts.ExpectedBinarySHA256); err != nil {
		return BootstrapResult{}, err
	} else if ok {
		if probe.BinaryExists && strings.EqualFold(probe.BinarySHA256, cached.SHA256) {
			return BootstrapResult{
				Platform:     probe.Platform,
				HomeDir:      probe.HomeDir,
				BinaryPath:   probe.BinaryPath,
				BinarySHA256: probe.BinarySHA256,
				Installed:    false,
				FromCache:    true,
			}, nil
		}
		if err := uploadAndInstallBinary(ctx, opts.SSH, ver, probe.Platform, cached, opts.OnProgress); err != nil {
			return BootstrapResult{}, err
		}
		return BootstrapResult{
			Platform:     probe.Platform,
			HomeDir:      probe.HomeDir,
			BinaryPath:   probe.BinaryPath,
			BinarySHA256: cached.SHA256,
			Installed:    true,
			FromCache:    true,
		}, nil
	}

	// Cache miss: download SHA256SUMS (+ optional Ed25519 signature) and archive via netproxy.
	baseURL, allowHTTP, err := opts.Release.resolveBaseURL(ver)
	if err != nil {
		return BootstrapResult{}, err
	}
	client, closeIdle, err := newReleaseHTTPClient(ctx, opts.Proxy, opts.HTTPClient, allowHTTP)
	if err != nil {
		return BootstrapResult{}, err
	}
	defer closeIdle()

	emit(StageDownloading)
	expectedArchiveSHA := strings.ToLower(strings.TrimSpace(opts.ExpectedArchiveSHA256))
	if expectedArchiveSHA == "" {
		sums, err := fetchReleaseChecksums(ctx, client, baseURL, opts.Release.PublicKey)
		if err != nil {
			return BootstrapResult{}, err
		}
		// If SHA256SUMS includes the raw binary digest and the remote binary already matches, skip tarball download.
		binAsset := BinaryAssetName(ver, probe.Platform)
		if binDigest, ok := sums[binAsset]; ok && probe.BinaryExists && strings.EqualFold(probe.BinarySHA256, binDigest) {
			return BootstrapResult{
				Platform:     probe.Platform,
				HomeDir:      probe.HomeDir,
				BinaryPath:   probe.BinaryPath,
				BinarySHA256: probe.BinarySHA256,
				Installed:    false,
			}, nil
		}
		archiveAsset := ArchiveAssetName(ver, probe.Platform)
		var ok bool
		expectedArchiveSHA, ok = sums[archiveAsset]
		if !ok {
			return BootstrapResult{}, fmt.Errorf("%w: %s not listed in SHA256SUMS", ErrChecksumMismatch, archiveAsset)
		}
	}

	artifact, err := downloadAndCacheBinary(ctx, client, baseURL, ver, probe.Platform, expectedArchiveSHA, cacheDir, opts.OnProgress)
	if err != nil {
		return BootstrapResult{}, err
	}
	if opts.ExpectedBinarySHA256 != "" && !strings.EqualFold(artifact.SHA256, opts.ExpectedBinarySHA256) {
		return BootstrapResult{}, fmt.Errorf("%w: extracted binary sha256 mismatch", ErrChecksumMismatch)
	}
	// If the remote already had this exact binary, skip upload.
	if probe.BinaryExists && strings.EqualFold(probe.BinarySHA256, artifact.SHA256) {
		return BootstrapResult{
			Platform:     probe.Platform,
			HomeDir:      probe.HomeDir,
			BinaryPath:   probe.BinaryPath,
			BinarySHA256: probe.BinarySHA256,
			Installed:    false,
			FromCache:    false,
		}, nil
	}

	if err := uploadAndInstallBinary(ctx, opts.SSH, ver, probe.Platform, artifact, opts.OnProgress); err != nil {
		return BootstrapResult{}, err
	}
	return BootstrapResult{
		Platform:     probe.Platform,
		HomeDir:      probe.HomeDir,
		BinaryPath:   probe.BinaryPath,
		BinarySHA256: artifact.SHA256,
		Installed:    true,
		FromCache:    false,
	}, nil
}

func ensureServerRemoteDownload(ctx context.Context, opts BootstrapOptions, ver string, probe ProbeResult) (BootstrapResult, error) {
	baseURL, allowHTTP, err := opts.Release.resolveBaseURL(ver)
	if err != nil {
		return BootstrapResult{}, err
	}
	expectedArchiveSHA := strings.ToLower(strings.TrimSpace(opts.ExpectedArchiveSHA256))
	if expectedArchiveSHA == "" {
		client, closeIdle, err := newReleaseHTTPClient(ctx, opts.Proxy, opts.HTTPClient, allowHTTP)
		if err != nil {
			return BootstrapResult{}, err
		}
		defer closeIdle()

		sums, err := fetchReleaseChecksums(ctx, client, baseURL, opts.Release.PublicKey)
		if err != nil {
			return BootstrapResult{}, err
		}
		binAsset := BinaryAssetName(ver, probe.Platform)
		if binDigest, ok := sums[binAsset]; ok && probe.BinaryExists && strings.EqualFold(probe.BinarySHA256, binDigest) {
			return BootstrapResult{
				Platform:     probe.Platform,
				HomeDir:      probe.HomeDir,
				BinaryPath:   probe.BinaryPath,
				BinarySHA256: probe.BinarySHA256,
				Installed:    false,
			}, nil
		}
		archiveAsset := ArchiveAssetName(ver, probe.Platform)
		var ok bool
		expectedArchiveSHA, ok = sums[archiveAsset]
		if !ok {
			return BootstrapResult{}, fmt.Errorf("%w: %s not listed in SHA256SUMS", ErrChecksumMismatch, archiveAsset)
		}
	}

	if opts.OnProgress != nil {
		opts.OnProgress(BootstrapProgress{Stage: StageDownloading})
	}
	randSuffix, err := randomHexToken(8)
	if err != nil {
		return BootstrapResult{}, err
	}
	archiveURL := baseURL + "/" + ArchiveAssetName(ver, probe.Platform)
	dirName := ver + "-" + probe.Platform.String()
	cmd := buildRemoteDownloadCommand(dirName, randSuffix, archiveURL, expectedArchiveSHA)
	res, err := RunSSH(ctx, opts.SSH, cmd, nil)
	if err != nil {
		return BootstrapResult{}, classifyDeployError(res.Stderr, err)
	}
	binSHA := parseRemoteDownloadSHA(string(res.Stdout))
	if binSHA == "" {
		return BootstrapResult{}, fmt.Errorf("%w: remote download did not report installed binary sha256", ErrDownloadFailed)
	}
	if opts.ExpectedBinarySHA256 != "" && !strings.EqualFold(binSHA, opts.ExpectedBinarySHA256) {
		return BootstrapResult{}, fmt.Errorf("%w: remote downloaded binary sha256 mismatch", ErrChecksumMismatch)
	}
	return BootstrapResult{
		Platform:     probe.Platform,
		HomeDir:      probe.HomeDir,
		BinaryPath:   probe.BinaryPath,
		BinarySHA256: binSHA,
		Installed:    true,
	}, nil
}

func uploadAndInstallBinary(
	ctx context.Context,
	sshOpts CommandOptions,
	version string,
	target Platform,
	artifact BinaryArtifact,
	report func(BootstrapProgress),
) error {
	f, err := os.Open(artifact.Path)
	if err != nil {
		return fmt.Errorf("remotessh: open binary for upload: %w", err)
	}
	defer f.Close()

	size := artifact.Size
	if size <= 0 {
		if info, statErr := f.Stat(); statErr == nil {
			size = info.Size()
		}
	}
	if report != nil {
		report(BootstrapProgress{Stage: StageUploading, Done: 0, Total: size})
	}
	randSuffix, err := randomHexToken(8)
	if err != nil {
		return err
	}
	dirName := version + "-" + target.String()
	uploadCmd := buildUploadCommand(dirName, randSuffix, strings.ToLower(artifact.SHA256))
	reader := &progressReader{
		ctx:    ctx,
		r:      f,
		stage:  StageUploading,
		total:  size,
		report: report,
	}
	res, err := RunSSH(ctx, sshOpts, uploadCmd, reader)
	if err != nil {
		return classifyDeployError(res.Stderr, err)
	}
	return nil
}

func classifyDeployError(stderr string, err error) error {
	if strings.Contains(stderr, "SHA256_MISMATCH") {
		return fmt.Errorf("%w: %v", ErrChecksumMismatch, err)
	}
	if strings.Contains(stderr, "NO_SHA256_TOOL") {
		return fmt.Errorf("%w: %v", ErrRemoteSHA256Unavailable, err)
	}
	return err
}

// StartProxy launches the deployed remote huncrow-remote proxy (or direct stdio
// server when DirectStdio is true) over a streaming SSH Process.
// It emits StageStartingDaemon before spawning and StageReady once the SSH
// process has started.
func StartProxy(ctx context.Context, opts ProxyOptions) (*Process, error) {
	if opts.BinaryPath == "" || hasControlChars(opts.BinaryPath) {
		return nil, fmt.Errorf("%w: invalid BinaryPath", ErrInvalidConfig)
	}
	emit := func(stage BootstrapStage) {
		if opts.OnProgress != nil {
			opts.OnProgress(BootstrapProgress{Stage: stage})
		}
	}

	var args []string
	if opts.DirectStdio {
		args = append(args, opts.BinaryPath, "stdio")
	} else {
		socketPath := opts.SocketPath
		tokenFile := opts.TokenFile
		if socketPath == "" || tokenFile == "" {
			if opts.HomeDir == "" {
				return nil, fmt.Errorf("%w: HomeDir or explicit SocketPath and TokenFile required", ErrInvalidConfig)
			}
			base := path.Join(opts.HomeDir, ".huncrow-server")
			if socketPath == "" {
				socketPath = path.Join(base, "daemon.sock")
			}
			if tokenFile == "" {
				tokenFile = path.Join(base, "daemon.token")
			}
		}
		if hasControlChars(socketPath) || hasControlChars(tokenFile) {
			return nil, fmt.Errorf("%w: invalid socket or token path", ErrInvalidConfig)
		}
		args = append(args, opts.BinaryPath, "proxy", "--socket", socketPath, "--token-file", tokenFile)
		if opts.IdleTimeout > 0 {
			args = append(args, "--idle-timeout", opts.IdleTimeout.String())
		}
	}
	args = append(args, opts.ExtraArgs...)

	emit(StageStartingDaemon)
	proc, err := StartSSH(ctx, opts.SSH, ShellJoin(args...))
	if err != nil {
		return nil, err
	}
	emit(StageReady)
	return proc, nil
}

// sha256HelperSnippet computes SHA-256 of "$1" into variable `got` using pure
// POSIX sh parameter expansion (no awk/sed required).
const sha256ComputeSnippet = `compute_sha256() { ` +
	`if command -v sha256sum >/dev/null 2>&1; then ` +
	`out=$(sha256sum "$1") || return 1; got=${out%% *}; got=${got#\\}; ` +
	`elif command -v shasum >/dev/null 2>&1; then ` +
	`out=$(shasum -a 256 "$1") || return 1; got=${out%% *}; ` +
	`elif command -v openssl >/dev/null 2>&1; then ` +
	`out=$(openssl dgst -sha256 "$1") || return 1; got=${out##* }; ` +
	`else return 42; fi; }`

func buildProbeCommand(version string) string {
	// Single-line POSIX sh script wrapped in `sh -c '...'` so it works cleanly
	// even if the remote account's login shell is fish, csh, or tcsh.
	script := sha256ComputeSnippet + `; ` +
		`raw_os=$(uname -s 2>/dev/null || echo unknown); ` +
		`raw_arch=$(uname -m 2>/dev/null || echo unknown); ` +
		`case "$raw_os" in Linux) os=linux;; Darwin) os=darwin;; *) os="$raw_os";; esac; ` +
		`case "$raw_arch" in x86_64|amd64) arch=amd64;; aarch64|arm64) arch=arm64;; *) arch="$raw_arch";; esac; ` +
		`bin="$HOME/.huncrow-server/bin/` + version + `-${os}-${arch}/` + remoteBinaryName + `"; ` +
		`exists=0; got=""; ` +
		`if [ -f "$bin" ] && [ -x "$bin" ]; then exists=1; compute_sha256 "$bin" 2>/dev/null || got=""; fi; ` +
		`printf '` + probeBeginMarker + `\nOS=%s\nARCH=%s\nHOME=%s\nBIN=%s\nEXISTS=%s\nSHA256=%s\n` + probeEndMarker + `\n' "$os" "$arch" "$HOME" "$bin" "$exists" "$got"`
	return "sh -c " + ShellQuote(script)
}

func parseProbeOutput(stdout string) (ProbeResult, error) {
	start := strings.Index(stdout, probeBeginMarker)
	if start < 0 {
		return ProbeResult{}, errors.New("remotessh: invalid probe output (missing begin marker)")
	}
	rest := stdout[start+len(probeBeginMarker):]
	end := strings.Index(rest, probeEndMarker)
	if end < 0 {
		return ProbeResult{}, errors.New("remotessh: invalid probe output (missing end marker)")
	}
	block := rest[:end]
	var res ProbeResult
	for _, rawLine := range strings.Split(block, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "OS":
			res.Platform.OS = strings.TrimSpace(v)
		case "ARCH":
			res.Platform.Arch = strings.TrimSpace(v)
		case "HOME":
			res.HomeDir = strings.TrimSpace(v)
		case "BIN":
			res.BinaryPath = strings.TrimSpace(v)
		case "EXISTS":
			res.BinaryExists = strings.TrimSpace(v) == "1"
		case "SHA256":
			sha := strings.ToLower(strings.TrimSpace(v))
			if reHexSHA256.MatchString(sha) {
				res.BinarySHA256 = sha
			}
		}
	}
	if res.HomeDir == "" || res.BinaryPath == "" {
		return ProbeResult{}, errors.New("remotessh: incomplete probe output")
	}
	return res, nil
}

func buildPruneSnippet(dirName string) string {
	// Keeps the 2 most recently modified version directories under $base (always keeping dirName).
	return `( cd "$base" && touch -- "` + dirName + `" 2>/dev/null || true; ` +
		`keep=0; ` +
		`for d in $(ls -1dt -- *-* 2>/dev/null); do ` +
		`[ -d "$d" ] || continue; ` +
		`case "$d" in .tmp-*) continue;; esac; ` +
		`keep=$((keep + 1)); ` +
		`if [ "$keep" -gt 2 ] && [ "$d" != "` + dirName + `" ]; then rm -rf -- "$d"; fi; ` +
		`done ) || true`
}

func buildUploadCommand(dirName, randSuffix, expectedSHA string) string {
	script := `set -eu; umask 077; ` +
		sha256ComputeSnippet + `; ` +
		`srv="$HOME/.huncrow-server"; base="$srv/bin"; final_dir="$base/` + dirName + `"; final_bin="$final_dir/` + remoteBinaryName + `"; tmp="$base/.tmp-` + randSuffix + `"; ` +
		`mkdir -p "$base" "$final_dir"; chmod 0700 "$srv" "$base" "$final_dir"; ` +
		`trap 'rm -f "$tmp"' EXIT; ` +
		`cat > "$tmp"; ` +
		`if ! compute_sha256 "$tmp"; then echo "NO_SHA256_TOOL" >&2; exit 42; fi; ` +
		`if [ "$got" != "` + expectedSHA + `" ]; then echo "SHA256_MISMATCH:$got" >&2; exit 43; fi; ` +
		`chmod 0700 "$tmp"; mv -f "$tmp" "$final_bin"; ` +
		`trap - EXIT; ` +
		buildPruneSnippet(dirName)
	return "sh -c " + ShellQuote(script)
}

func buildRemoteDownloadCommand(dirName, randSuffix, archiveURL, expectedArchiveSHA string) string {
	// Pass URL via positional parameter ($1) to avoid any double-quoting hazards.
	script := `set -eu; umask 077; url="$1"; ` +
		sha256ComputeSnippet + `; ` +
		`srv="$HOME/.huncrow-server"; base="$srv/bin"; final_dir="$base/` + dirName + `"; final_bin="$final_dir/` + remoteBinaryName + `"; ` +
		`tmp_tgz="$base/.tmp-` + randSuffix + `.tar.gz"; tmp_dir="$base/.tmp-` + randSuffix + `-dir"; ` +
		`mkdir -p "$base" "$final_dir" "$tmp_dir"; chmod 0700 "$srv" "$base" "$final_dir" "$tmp_dir"; ` +
		`trap 'rm -rf "$tmp_tgz" "$tmp_dir"' EXIT; ` +
		`if command -v curl >/dev/null 2>&1; then curl -fsSL -o "$tmp_tgz" -- "$url"; ` +
		`elif command -v wget >/dev/null 2>&1; then wget -qO "$tmp_tgz" -- "$url"; ` +
		`else echo "NO_DOWNLOAD_TOOL" >&2; exit 44; fi; ` +
		`if ! compute_sha256 "$tmp_tgz"; then echo "NO_SHA256_TOOL" >&2; exit 42; fi; ` +
		`if [ "$got" != "` + expectedArchiveSHA + `" ]; then echo "SHA256_MISMATCH:$got" >&2; exit 43; fi; ` +
		`tar -xzf "$tmp_tgz" -C "$tmp_dir"; ` +
		`src=$(find "$tmp_dir" -type f -name "` + remoteBinaryName + `" | head -n 1); ` +
		`if [ -z "$src" ]; then echo "BINARY_NOT_FOUND" >&2; exit 45; fi; ` +
		`compute_sha256 "$src"; bin_sha="$got"; ` +
		`chmod 0700 "$src"; mv -f "$src" "$final_bin"; ` +
		`rm -rf "$tmp_tgz" "$tmp_dir"; trap - EXIT; ` +
		buildPruneSnippet(dirName) + `; ` +
		`printf '` + remoteDownloadSHAPrefix + `%s\n' "$bin_sha"`
	return "sh -c " + ShellQuote(script) + " _ " + ShellQuote(archiveURL)
}

func parseRemoteDownloadSHA(stdout string) string {
	for _, line := range strings.Split(stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(trimmed, remoteDownloadSHAPrefix); ok {
			sha := strings.ToLower(strings.TrimSpace(rest))
			if reHexSHA256.MatchString(sha) {
				return sha
			}
		}
	}
	return ""
}
