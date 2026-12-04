package remotessh

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/shellenv"
)

const (
	remoteBinaryName       = "huncrow-remote"
	maxChecksumsFileBytes  = 1 << 20   // 1 MiB
	maxSignatureFileBytes  = 4 << 10   // 4 KiB
	maxRemoteArchiveBytes  = 256 << 20 // 256 MiB
	maxRemoteBinaryBytes   = 256 << 20 // 256 MiB
	defaultMaxRedirects    = 10
	defaultRemoteCacheLeaf = "remote-cache"
)

var (
	// ErrUnsupportedPlatform indicates the remote OS/architecture is unsupported.
	ErrUnsupportedPlatform = errors.New("remotessh: unsupported remote platform")
	// ErrChecksumMismatch indicates a downloaded or uploaded artifact failed SHA-256 verification.
	ErrChecksumMismatch = errors.New("remotessh: sha256 checksum mismatch")
	// ErrSignatureInvalid indicates SHA256SUMS failed Ed25519 signature verification.
	ErrSignatureInvalid = errors.New("remotessh: invalid release signature")
	// ErrDownloadFailed indicates a release artifact download failed.
	ErrDownloadFailed = errors.New("remotessh: release download failed")
	// ErrInvalidConfig indicates invalid bootstrap or release configuration.
	ErrInvalidConfig = errors.New("remotessh: invalid bootstrap configuration")
	// ErrRemoteSHA256Unavailable indicates the remote host lacks sha256sum, shasum, and openssl.
	ErrRemoteSHA256Unavailable = errors.New("remotessh: remote host lacks sha256 verification tool")

	reSafeVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	reGitHubRepo  = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9_.-]+$`)
	reHexSHA256   = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

// Platform identifies a supported remote target OS and CPU architecture.
// It is a plain value type; mutate on a single goroutine.
type Platform struct {
	OS   string // "linux" or "darwin"
	Arch string // "amd64" or "arm64"
}

// String returns "<os>-<arch>".
func (p Platform) String() string {
	return p.OS + "-" + p.Arch
}

// Valid reports whether p is a supported remote server platform.
func (p Platform) Valid() bool {
	switch p.OS {
	case "linux", "darwin":
	default:
		return false
	}
	switch p.Arch {
	case "amd64", "arm64":
		return true
	default:
		return false
	}
}

// InstallMode controls how huncrow-remote is transferred to the remote host.
type InstallMode string

const (
	// InstallModeLocalUpload downloads and verifies the archive locally, then
	// streams the verified binary over SSH stdin (default).
	InstallModeLocalUpload InstallMode = "localUpload"
	// InstallModeRemoteDownload passes the expected SHA-256 to the remote host,
	// which downloads and verifies the archive directly.
	InstallModeRemoteDownload InstallMode = "remoteDownload"
)

// BinaryArtifact describes a verified local huncrow-remote binary ready for upload.
// It is a plain value type; mutate on a single goroutine.
type BinaryArtifact struct {
	Path      string
	SHA256    string
	Size      int64
	FromCache bool
}

// DevBinaryProvider supplies a locally built huncrow-remote binary for a target
// platform during local development. Implementations must be safe for concurrent use.
type DevBinaryProvider interface {
	BuildBinary(ctx context.Context, target Platform, version string) (BinaryArtifact, error)
}

// GoBuildProvider implements DevBinaryProvider by cross-compiling
// cmd/huncrow-remote locally with CGO_ENABLED=0.
// GoBuildProvider is safe for concurrent use once configured.
type GoBuildProvider struct {
	RepoDir  string   // repository root containing go.mod
	Package  string   // package path to build; defaults to "./cmd/huncrow-remote"
	CacheDir string   // output cache directory (required)
	GoBin    string   // go executable; defaults to "go"
	Env      []string // optional base environment; nil uses os.Environ()
	LDFlags  string   // optional -ldflags value
}

// BuildBinary cross-compiles cmd/huncrow-remote for target and caches the result.
func (p *GoBuildProvider) BuildBinary(ctx context.Context, target Platform, version string) (BinaryArtifact, error) {
	if !target.Valid() {
		return BinaryArtifact{}, fmt.Errorf("%w: %s", ErrUnsupportedPlatform, target)
	}
	ver, err := validateVersion(version)
	if err != nil {
		return BinaryArtifact{}, err
	}
	if p.RepoDir == "" || p.CacheDir == "" {
		return BinaryArtifact{}, fmt.Errorf("%w: GoBuildProvider requires RepoDir and CacheDir", ErrInvalidConfig)
	}
	pkg := p.Package
	if pkg == "" {
		pkg = "./cmd/huncrow-remote"
	}
	baseEnv := p.Env
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	goBin := p.GoBin
	if goBin == "" {
		if found, err := shellenv.LookPath(baseEnv, "go"); err == nil && found != "" {
			goBin = found
		} else if loginEnv, err := shellenv.Resolve(ctx, 5*time.Second); err == nil && len(loginEnv) > 0 {
			baseEnv = loginEnv
			if found, err := shellenv.LookPath(baseEnv, "go"); err == nil && found != "" {
				goBin = found
			}
		}
		if goBin == "" {
			goBin = "go"
		}
	}

	destDir := filepath.Join(p.CacheDir, "dev-"+ver+"-"+target.String())
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return BinaryArtifact{}, fmt.Errorf("remotessh: create dev build cache dir: %w", err)
	}
	tmpFile, err := os.CreateTemp(destDir, ".build-*")
	if err != nil {
		return BinaryArtifact{}, fmt.Errorf("remotessh: create dev build temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	args := []string{"build", "-trimpath"}
	if p.LDFlags != "" {
		args = append(args, "-ldflags", p.LDFlags)
	}
	args = append(args, "-o", tmpPath, pkg)

	buildEnv := mergeEnv(baseEnv, []string{
		"CGO_ENABLED=0",
		"GOOS=" + target.OS,
		"GOARCH=" + target.Arch,
	}, nil)

	cmd := exec.Command(goBin, args...)
	cmd.Dir = p.RepoDir
	cmd.Env = buildEnv
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	hideConsole(cmd)

	killGroup, err := startProcessGroup(cmd)
	if err != nil {
		return BinaryArtifact{}, fmt.Errorf("remotessh: start go build: %w", err)
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = killGroup()
		case <-done:
		}
	}()
	waitErr := cmd.Wait()
	_ = killGroup()
	close(done)
	if ctx.Err() != nil {
		return BinaryArtifact{}, ctx.Err()
	}
	if waitErr != nil {
		return BinaryArtifact{}, fmt.Errorf("remotessh: go build %s (%s): %w: %s", pkg, target, waitErr, strings.TrimSpace(stderr.String()))
	}

	sum, size, err := fileSHA256(ctx, tmpPath)
	if err != nil {
		return BinaryArtifact{}, err
	}
	if err := os.Chmod(tmpPath, 0o700); err != nil {
		return BinaryArtifact{}, fmt.Errorf("remotessh: chmod dev binary: %w", err)
	}
	finalPath := filepath.Join(destDir, remoteBinaryName)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return BinaryArtifact{}, fmt.Errorf("remotessh: commit dev binary: %w", err)
	}
	cleanup = false
	return BinaryArtifact{
		Path:   finalPath,
		SHA256: sum,
		Size:   size,
	}, nil
}

// ReleaseConfig describes where release archives, SHA256SUMS, and optional
// Ed25519 signatures are fetched from.
// It is a plain value type; mutate on a single goroutine.
type ReleaseConfig struct {
	Version   string
	GitHub    string            // "owner/repo"
	BaseURL   string            // custom release directory URL (optional "{version}" placeholder)
	PublicKey ed25519.PublicKey // optional 32-byte Ed25519 public key for SHA256SUMS.sig
}

// ReleaseConfigFromAppConfig derives ReleaseConfig from embedded mygo.json bytes
// without hardcoding versions or repository names.
func ReleaseConfigFromAppConfig(appConfig []byte) (ReleaseConfig, error) {
	var cfg struct {
		Version string `json:"version"`
		Updates struct {
			GitHub    string `json:"github"`
			URL       string `json:"url"`
			PublicKey string `json:"publicKey"`
		} `json:"updates"`
	}
	if err := json.Unmarshal(appConfig, &cfg); err != nil {
		return ReleaseConfig{}, fmt.Errorf("%w: invalid app config json", ErrInvalidConfig)
	}
	var pubKey ed25519.PublicKey
	if rawKey := strings.TrimSpace(cfg.Updates.PublicKey); rawKey != "" {
		decoded, err := base64.StdEncoding.DecodeString(rawKey)
		if err != nil || len(decoded) != ed25519.PublicKeySize {
			return ReleaseConfig{}, fmt.Errorf("%w: invalid Ed25519 publicKey", ErrSignatureInvalid)
		}
		pubKey = ed25519.PublicKey(decoded)
	}
	return ReleaseConfig{
		Version:   strings.TrimSpace(cfg.Version),
		GitHub:    strings.TrimSpace(cfg.Updates.GitHub),
		BaseURL:   strings.TrimSpace(cfg.Updates.URL),
		PublicKey: pubKey,
	}, nil
}

// ArchiveAssetName returns the canonical release tarball filename for version and target.
func ArchiveAssetName(version string, target Platform) string {
	ver := strings.TrimPrefix(strings.TrimSpace(version), "v")
	return fmt.Sprintf("%s-%s-%s-%s.tar.gz", remoteBinaryName, ver, target.OS, target.Arch)
}

// BinaryAssetName returns the canonical raw binary asset name used if present in SHA256SUMS.
func BinaryAssetName(version string, target Platform) string {
	ver := strings.TrimPrefix(strings.TrimSpace(version), "v")
	return fmt.Sprintf("%s-%s-%s-%s", remoteBinaryName, ver, target.OS, target.Arch)
}

func (c ReleaseConfig) resolveBaseURL(version string) (string, bool, error) {
	ver, err := validateVersion(version)
	if err != nil {
		return "", false, err
	}
	if base := strings.TrimSpace(c.BaseURL); base != "" {
		expanded := strings.ReplaceAll(base, "{version}", ver)
		u, err := url.Parse(expanded)
		if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(expanded, "?#") {
			return "", false, fmt.Errorf("%w: invalid release BaseURL", ErrInvalidConfig)
		}
		if u.Scheme != "https" && u.Scheme != "http" {
			return "", false, fmt.Errorf("%w: release BaseURL must use http or https", ErrInvalidConfig)
		}
		return strings.TrimRight(expanded, "/"), u.Scheme == "http", nil
	}
	repo := strings.TrimSpace(c.GitHub)
	_, name, _ := strings.Cut(repo, "/")
	if !reGitHubRepo.MatchString(repo) || name == "." || name == ".." {
		return "", false, fmt.Errorf("%w: release requires BaseURL or valid GitHub owner/repo", ErrInvalidConfig)
	}
	tag := ver
	if !strings.HasPrefix(tag, "v") {
		tag = "v" + tag
	}
	return "https://github.com/" + repo + "/releases/download/" + tag, false, nil
}

// ParseSHA256Sums parses a GNU sha256sum / shasum -a 256 manifest into a
// filename -> lowercase hex digest map.
func ParseSHA256Sums(data []byte) (map[string]string, error) {
	sums := make(map[string]string)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), 64<<10)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.SplitN(line, " ", 2)
		if len(fields) != 2 {
			// Also tolerate tab separation.
			fields = strings.SplitN(line, "\t", 2)
		}
		if len(fields) != 2 {
			return nil, fmt.Errorf("%w: malformed SHA256SUMS line %d", ErrChecksumMismatch, lineNo)
		}
		digest := strings.TrimSpace(fields[0])
		if !reHexSHA256.MatchString(digest) {
			return nil, fmt.Errorf("%w: invalid sha256 hex on line %d", ErrChecksumMismatch, lineNo)
		}
		name := strings.TrimSpace(fields[1])
		name = strings.TrimPrefix(name, "*")
		name = strings.TrimPrefix(name, "./")
		if name == "" {
			return nil, fmt.Errorf("%w: missing filename on line %d", ErrChecksumMismatch, lineNo)
		}
		sums[name] = strings.ToLower(digest)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(sums) == 0 {
		return nil, fmt.Errorf("%w: empty SHA256SUMS", ErrChecksumMismatch)
	}
	return sums, nil
}

// VerifyEd25519Signature verifies sig (either raw 64-byte signature or
// base64-encoded 64-byte signature) against message using pubKey.
func VerifyEd25519Signature(pubKey ed25519.PublicKey, message, sig []byte) error {
	if len(pubKey) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: invalid public key length", ErrSignatureInvalid)
	}
	rawSig := sig
	if len(rawSig) != ed25519.SignatureSize {
		trimmed := strings.TrimSpace(string(sig))
		decoded, err := base64.StdEncoding.DecodeString(trimmed)
		if err != nil || len(decoded) != ed25519.SignatureSize {
			return fmt.Errorf("%w: malformed signature encoding", ErrSignatureInvalid)
		}
		rawSig = decoded
	}
	if !ed25519.Verify(pubKey, message, rawSig) {
		return ErrSignatureInvalid
	}
	return nil
}

// HTTPStatusError reports a non-200 HTTP response without echoing upstream body or proxy details.
type HTTPStatusError int

// Error formats the HTTP status code safely.
func (e HTTPStatusError) Error() string {
	return fmt.Sprintf("remotessh: release server returned HTTP %d", int(e))
}

func resolveCacheDir(opts BootstrapOptions) (string, error) {
	if opts.CacheDir != "" {
		return opts.CacheDir, nil
	}
	if opts.UserDataDir != "" {
		return filepath.Join(opts.UserDataDir, defaultRemoteCacheLeaf), nil
	}
	return "", fmt.Errorf("%w: CacheDir or UserDataDir is required", ErrInvalidConfig)
}

func cacheEntryDir(cacheDir, version string, target Platform) string {
	return filepath.Join(cacheDir, version+"-"+target.String())
}

// loadCachedBinary returns a verified cached binary if present and intact.
// Corrupt cache entries are removed so the caller falls back to a fresh download.
func loadCachedBinary(ctx context.Context, cacheDir, version string, target Platform, expectedBinSHA string) (BinaryArtifact, bool, error) {
	dir := cacheEntryDir(cacheDir, version, target)
	binPath := filepath.Join(dir, remoteBinaryName)
	shaPath := filepath.Join(dir, remoteBinaryName+".sha256")

	recordedBytes, err := os.ReadFile(shaPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return BinaryArtifact{}, false, nil
		}
		return BinaryArtifact{}, false, err
	}
	recorded := strings.ToLower(strings.TrimSpace(string(recordedBytes)))
	if !reHexSHA256.MatchString(recorded) {
		_ = os.RemoveAll(dir)
		return BinaryArtifact{}, false, nil
	}
	if expectedBinSHA != "" && !strings.EqualFold(recorded, expectedBinSHA) {
		_ = os.RemoveAll(dir)
		return BinaryArtifact{}, false, nil
	}

	actual, size, err := fileSHA256(ctx, binPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			_ = os.RemoveAll(dir)
			return BinaryArtifact{}, false, nil
		}
		if ctx.Err() != nil {
			return BinaryArtifact{}, false, ctx.Err()
		}
		_ = os.RemoveAll(dir)
		return BinaryArtifact{}, false, nil
	}
	if actual != recorded {
		_ = os.RemoveAll(dir)
		return BinaryArtifact{}, false, nil
	}
	return BinaryArtifact{
		Path:      binPath,
		SHA256:    actual,
		Size:      size,
		FromCache: true,
	}, true, nil
}

func newReleaseHTTPClient(ctx context.Context, proxy *netproxy.Service, base *http.Client, allowHTTP bool) (*http.Client, func(), error) {
	var baseClient http.Client
	if base != nil {
		baseClient = *base
	}
	if baseClient.Transport == nil {
		defaultTransport, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			return nil, nil, fmt.Errorf("%w: standard HTTP transport unavailable", ErrDownloadFailed)
		}
		clone := defaultTransport.Clone()
		clone.ResponseHeaderTimeout = 30 * time.Second
		baseClient.Transport = clone
	}
	baseClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= defaultMaxRedirects {
			return fmt.Errorf("%w: stopped after %d redirects", ErrDownloadFailed, defaultMaxRedirects)
		}
		if req.URL.User != nil {
			return fmt.Errorf("%w: redirect URL must not contain credentials", ErrDownloadFailed)
		}
		if req.URL.Scheme == "https" {
			return nil
		}
		if req.URL.Scheme == "http" && allowHTTP {
			// Never allow an HTTPS initial request to downgrade to HTTP.
			if len(via) > 0 && via[0].URL.Scheme == "https" {
				return fmt.Errorf("%w: refused HTTPS-to-HTTP redirect downgrade", ErrDownloadFailed)
			}
			return nil
		}
		return fmt.Errorf("%w: unsupported redirect scheme %q", ErrDownloadFailed, req.URL.Scheme)
	}

	if proxy != nil {
		client, err := proxy.Current().Client(ctx, &baseClient)
		if err != nil {
			return nil, nil, err
		}
		return client, client.CloseIdleConnections, nil
	}
	return &baseClient, baseClient.CloseIdleConnections, nil
}

func fetchReleaseChecksums(ctx context.Context, client *http.Client, baseURL string, pubKey ed25519.PublicKey) (map[string]string, error) {
	sumsData, err := httpGetBytes(ctx, client, baseURL+"/SHA256SUMS", maxChecksumsFileBytes)
	if err != nil {
		return nil, fmt.Errorf("fetch SHA256SUMS: %w", err)
	}
	if len(pubKey) > 0 {
		sigData, err := httpGetBytes(ctx, client, baseURL+"/SHA256SUMS.sig", maxSignatureFileBytes)
		if err != nil {
			return nil, fmt.Errorf("%w: fetch SHA256SUMS.sig: %v", ErrSignatureInvalid, err)
		}
		if err := VerifyEd25519Signature(pubKey, sumsData, sigData); err != nil {
			return nil, err
		}
	}
	return ParseSHA256Sums(sumsData)
}

func downloadAndCacheBinary(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	version string,
	target Platform,
	expectedArchiveSHA string,
	cacheDir string,
	report func(BootstrapProgress),
) (BinaryArtifact, error) {
	if !reHexSHA256.MatchString(expectedArchiveSHA) {
		return BinaryArtifact{}, fmt.Errorf("%w: missing expected archive sha256", ErrChecksumMismatch)
	}
	expectedArchiveSHA = strings.ToLower(expectedArchiveSHA)

	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return BinaryArtifact{}, fmt.Errorf("remotessh: create remote cache dir: %w", err)
	}

	archiveName := ArchiveAssetName(version, target)
	archiveURL := baseURL + "/" + archiveName

	tmpArchive, err := os.CreateTemp(cacheDir, ".archive-*.tar.gz")
	if err != nil {
		return BinaryArtifact{}, fmt.Errorf("remotessh: create temp archive: %w", err)
	}
	tmpArchivePath := tmpArchive.Name()
	defer func() {
		_ = tmpArchive.Close()
		_ = os.Remove(tmpArchivePath)
	}()

	actualArchiveSHA, err := httpDownloadToFile(ctx, client, archiveURL, tmpArchive, maxRemoteArchiveBytes, report)
	if err != nil {
		return BinaryArtifact{}, fmt.Errorf("download %s: %w", archiveName, err)
	}
	if !strings.EqualFold(actualArchiveSHA, expectedArchiveSHA) {
		return BinaryArtifact{}, fmt.Errorf("%w: archive %s expected %s, got %s", ErrChecksumMismatch, archiveName, expectedArchiveSHA, actualArchiveSHA)
	}

	if _, err := tmpArchive.Seek(0, io.SeekStart); err != nil {
		return BinaryArtifact{}, err
	}

	destDir := cacheEntryDir(cacheDir, version, target)
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return BinaryArtifact{}, fmt.Errorf("remotessh: create cache target dir: %w", err)
	}
	tmpBin, err := os.CreateTemp(destDir, ".bin-*")
	if err != nil {
		return BinaryArtifact{}, fmt.Errorf("remotessh: create temp extracted binary: %w", err)
	}
	tmpBinPath := tmpBin.Name()
	cleanupBin := true
	defer func() {
		_ = tmpBin.Close()
		if cleanupBin {
			_ = os.Remove(tmpBinPath)
		}
	}()

	binSHA, binSize, err := extractRemoteBinaryFromTarGz(ctx, tmpArchive, tmpBin)
	if err != nil {
		return BinaryArtifact{}, fmt.Errorf("extract %s: %w", archiveName, err)
	}
	if err := tmpBin.Chmod(0o700); err != nil {
		return BinaryArtifact{}, err
	}
	if err := tmpBin.Sync(); err != nil {
		return BinaryArtifact{}, err
	}
	if err := tmpBin.Close(); err != nil {
		return BinaryArtifact{}, err
	}

	finalBinPath := filepath.Join(destDir, remoteBinaryName)
	if err := os.Rename(tmpBinPath, finalBinPath); err != nil {
		return BinaryArtifact{}, fmt.Errorf("remotessh: commit cached binary: %w", err)
	}
	cleanupBin = false

	if err := writeAtomicFile(filepath.Join(destDir, remoteBinaryName+".sha256"), []byte(binSHA+"\n"), 0o600); err != nil {
		return BinaryArtifact{}, err
	}
	if err := writeAtomicFile(filepath.Join(destDir, "archive.sha256"), []byte(expectedArchiveSHA+"\n"), 0o600); err != nil {
		return BinaryArtifact{}, err
	}

	return BinaryArtifact{
		Path:      finalBinPath,
		SHA256:    binSHA,
		Size:      binSize,
		FromCache: false,
	}, nil
}

func extractRemoteBinaryFromTarGz(ctx context.Context, archive io.Reader, dst io.Writer) (string, int64, error) {
	gz, err := gzip.NewReader(ctxReader{ctx: ctx, r: archive})
	if err != nil {
		return "", 0, fmt.Errorf("open gzip stream: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(ctxReader{ctx: ctx, r: gz})
	found := false
	var sum string
	var size int64

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", 0, fmt.Errorf("read tar header: %w", err)
		}
		cleanName, ok := safeTarEntryPath(hdr.Name, hdr.Typeflag == tar.TypeDir)
		if !ok {
			return "", 0, fmt.Errorf("unsafe tar entry path %q", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if path.Base(cleanName) != remoteBinaryName {
			continue
		}
		if found {
			return "", 0, errors.New("archive contains multiple huncrow-remote binaries")
		}
		h := sha256.New()
		written, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(ctxReader{ctx: ctx, r: tr}, maxRemoteBinaryBytes+1))
		if err != nil {
			return "", 0, err
		}
		if written > maxRemoteBinaryBytes {
			return "", 0, errors.New("extracted huncrow-remote binary exceeds size limit")
		}
		if written == 0 {
			return "", 0, errors.New("extracted huncrow-remote binary is empty")
		}
		found = true
		size = written
		sum = hex.EncodeToString(h.Sum(nil))
	}
	if !found {
		return "", 0, errors.New("huncrow-remote binary not found in archive")
	}
	// Drain remaining stream so gzip verifies CRC32 and ISIZE trailers.
	if _, err := io.Copy(io.Discard, ctxReader{ctx: ctx, r: gz}); err != nil {
		return "", 0, fmt.Errorf("verify gzip trailer: %w", err)
	}
	if err := gz.Close(); err != nil {
		return "", 0, fmt.Errorf("close gzip stream: %w", err)
	}
	return sum, size, nil
}

func safeTarEntryPath(name string, isDir bool) (string, bool) {
	if name == "" || strings.ContainsAny(name, "\\:\x00") || strings.HasPrefix(name, "/") {
		return "", false
	}
	cleaned := path.Clean(name)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	if cleaned == "." && !isDir {
		return "", false
	}
	return cleaned, true
}

func httpGetBytes(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) ([]byte, error) {
	var out []byte
	err := httpDoWithRetry(ctx, client, rawURL, func(resp *http.Response) error {
		data, err := io.ReadAll(io.LimitReader(ctxReader{ctx: ctx, r: resp.Body}, maxBytes+1))
		if err != nil {
			return classifyHTTPDownloadError(err)
		}
		if int64(len(data)) > maxBytes {
			return fmt.Errorf("%w: response exceeded limit", ErrDownloadFailed)
		}
		out = data
		return nil
	})
	return out, err
}

func httpDownloadToFile(
	ctx context.Context,
	client *http.Client,
	rawURL string,
	file *os.File,
	maxBytes int64,
	report func(BootstrapProgress),
) (string, error) {
	var digest string
	err := httpDoWithRetry(ctx, client, rawURL, func(resp *http.Response) error {
		if err := file.Truncate(0); err != nil {
			return err
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		total := resp.ContentLength
		h := sha256.New()
		pw := &progressWriter{
			w:      io.MultiWriter(file, h),
			stage:  StageDownloading,
			total:  total,
			report: report,
		}
		pw.notify()
		n, err := io.Copy(pw, io.LimitReader(ctxReader{ctx: ctx, r: resp.Body}, maxBytes+1))
		if err != nil {
			return classifyHTTPDownloadError(err)
		}
		if n > maxBytes {
			return fmt.Errorf("%w: archive exceeded size limit", ErrDownloadFailed)
		}
		digest = hex.EncodeToString(h.Sum(nil))
		return nil
	})
	return digest, err
}

func httpDoWithRetry(ctx context.Context, client *http.Client, rawURL string, consume func(*http.Response) error) error {
	retries := [2]time.Duration{500 * time.Millisecond, 1500 * time.Millisecond}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return fmt.Errorf("%w: invalid request URL", ErrDownloadFailed)
		}
		req.Header.Set("User-Agent", "Huncrow")
		req.Header.Set("Accept-Encoding", "identity")

		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			dlErr, retryable := classifyHTTPRequestFailure(err)
			if !retryable || attempt == len(retries) {
				return dlErr
			}
			if waitErr := sleepWithContext(ctx, retries[attempt]); waitErr != nil {
				return waitErr
			}
			continue
		}

		if resp.StatusCode == http.StatusOK {
			err := consume(resp)
			_ = resp.Body.Close()
			return err
		}
		status := resp.StatusCode
		retryAfter := resp.Header.Get("Retry-After")
		_ = resp.Body.Close()

		delay, retryable := httpStatusRetryDelay(status, retryAfter)
		if !retryable || attempt == len(retries) {
			return HTTPStatusError(status)
		}
		if waitErr := sleepWithContext(ctx, max(delay, retries[attempt])); waitErr != nil {
			return waitErr
		}
	}
}

func classifyHTTPRequestFailure(err error) (error, bool) {
	if urlErr, ok := errors.AsType[*url.Error](err); ok {
		err = urlErr.Err
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled, false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded, true
	}
	if errors.Is(err, ErrDownloadFailed) {
		return err, false
	}
	if proxyErr, ok := errors.AsType[*netproxy.Error](err); ok {
		switch proxyErr.Kind {
		case netproxy.KindCredentialMissing, netproxy.KindCredentialUnavailable, netproxy.KindAuth:
			return proxyErr, false
		default:
			return proxyErr, true
		}
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return fmt.Errorf("%w: TLS certificate verification failed", ErrDownloadFailed), false
	}
	if netErr, ok := errors.AsType[net.Error](err); ok && netErr.Timeout() {
		return fmt.Errorf("%w: request timed out", ErrDownloadFailed), true
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return fmt.Errorf("%w: host lookup failed", ErrDownloadFailed), true
	}
	return ErrDownloadFailed, true
}

func classifyHTTPDownloadError(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, io.ErrUnexpectedEOF} {
		if errors.Is(err, cause) {
			return cause
		}
	}
	if proxyErr, ok := errors.AsType[*netproxy.Error](err); ok {
		return proxyErr
	}
	return ErrDownloadFailed
}

func httpStatusRetryDelay(status int, header string) (time.Duration, bool) {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		seconds, err := strconv.Atoi(strings.TrimSpace(header))
		if err != nil || seconds <= 0 {
			return 0, true
		}
		return time.Duration(min(seconds, 30)) * time.Second, true
	default:
		return 0, false
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func validateVersion(version string) (string, error) {
	v := strings.TrimSpace(version)
	if !reSafeVersion.MatchString(v) || strings.Contains(v, "..") {
		return "", fmt.Errorf("%w: invalid version %q", ErrInvalidConfig, version)
	}
	return v, nil
}

func fileSHA256(ctx context.Context, path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, ctxReader{ctx: ctx, r: f})
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func writeAtomicFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

type progressWriter struct {
	w      io.Writer
	stage  BootstrapStage
	done   int64
	total  int64
	report func(BootstrapProgress)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.done += int64(n)
	p.notify()
	return n, err
}

func (p *progressWriter) notify() {
	if p.report != nil {
		p.report(BootstrapProgress{Stage: p.stage, Done: p.done, Total: p.total})
	}
}

type progressReader struct {
	ctx    context.Context
	r      io.Reader
	stage  BootstrapStage
	done   int64
	total  int64
	report func(BootstrapProgress)
}

func (p *progressReader) Read(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.r.Read(b)
	if n > 0 {
		p.done += int64(n)
		if p.report != nil {
			p.report(BootstrapProgress{Stage: p.stage, Done: p.done, Total: p.total})
		}
	}
	return n, err
}
