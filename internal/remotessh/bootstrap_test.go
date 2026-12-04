package remotessh

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/netproxy"
)

func hostPlatform(t *testing.T) Platform {
	t.Helper()
	p := Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	if !p.Valid() {
		t.Skipf("host platform %s unsupported for POSIX remote shell tests", p)
	}
	return p
}

func makeTarGzWithBinary(t *testing.T, binContent []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name:     remoteBinaryName,
		Mode:     0o755,
		Size:     int64(len(binContent)),
		Typeflag: tar.TypeReg,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(binContent); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type mockReleaseServer struct {
	server         *httptest.Server
	pubKey         ed25519.PublicKey
	privKey        ed25519.PrivateKey
	archiveBytes   []byte
	archiveSHA     string
	binaryBytes    []byte
	binarySHA      string
	archiveHits    atomic.Int32
	checksumsHits  atomic.Int32
	corruptArchive bool
	corruptSig     bool
	delayArchive   time.Duration
}

func newMockReleaseServer(t *testing.T, version string, target Platform, binContent []byte) *mockReleaseServer {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	archive := makeTarGzWithBinary(t, binContent)
	m := &mockReleaseServer{
		pubKey:       pub,
		privKey:      priv,
		archiveBytes: archive,
		archiveSHA:   sha256Hex(archive),
		binaryBytes:  binContent,
		binarySHA:    sha256Hex(binContent),
	}
	assetName := ArchiveAssetName(version, target)
	sumsContent := []byte(fmt.Sprintf("%s  %s\n", m.archiveSHA, assetName))
	sig := ed25519.Sign(priv, sumsContent)
	sigBase64 := []byte(base64.StdEncoding.EncodeToString(sig) + "\n")

	mux := http.NewServeMux()
	mux.HandleFunc("/SHA256SUMS", func(w http.ResponseWriter, r *http.Request) {
		m.checksumsHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(sumsContent)
	})
	mux.HandleFunc("/SHA256SUMS.sig", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if m.corruptSig {
			bad := make([]byte, ed25519.SignatureSize)
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(bad)))
			return
		}
		_, _ = w.Write(sigBase64)
	})
	mux.HandleFunc("/"+assetName, func(w http.ResponseWriter, r *http.Request) {
		m.archiveHits.Add(1)
		if m.delayArchive > 0 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(m.delayArchive):
			}
		}
		data := m.archiveBytes
		if m.corruptArchive {
			data = append(slices.Clone(m.archiveBytes), 0x00)
		}
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	})
	m.server = httptest.NewServer(mux)
	t.Cleanup(m.server.Close)
	return m
}

func newTestNetProxy(t *testing.T) *netproxy.Service {
	t.Helper()
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	svc, err := netproxy.New(netproxy.Options{Path: settingsPath})
	if err != nil {
		t.Fatalf("netproxy.New() = %v", err)
	}
	return svc
}

func TestBootstrapFreshDownloadUploadPruneCacheHitAndFastPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh mock remote host test requires Unix")
	}
	target := hostPlatform(t)
	version := "0.2.0"
	binPayload := []byte("#!/bin/sh\necho huncrow-remote-mock\n")

	rel := newMockReleaseServer(t, version, target, binPayload)
	remoteHome := t.TempDir()
	userDataDir := t.TempDir()
	proxySvc := newTestNetProxy(t)

	// Pre-populate 3 older remote versions to verify pruning keeps latest 2 (including newly installed).
	remoteBinBase := filepath.Join(remoteHome, ".huncrow-server", "bin")
	oldDirs := []string{"0.1.0-" + target.String(), "0.1.1-" + target.String(), "0.1.2-" + target.String()}
	now := time.Now()
	for i, d := range oldDirs {
		full := filepath.Join(remoteBinBase, d)
		if err := os.MkdirAll(full, 0o700); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(time.Duration(i-5) * time.Hour)
		if err := os.Chtimes(full, ts, ts); err != nil {
			t.Fatal(err)
		}
	}

	var stages []BootstrapStage
	recordStage := func(p BootstrapProgress) {
		if len(stages) == 0 || stages[len(stages)-1] != p.Stage {
			stages = append(stages, p.Stage)
		}
	}

	sshOpts := mockSSHCommandOptions(t, "MOCK_SSH_MODE=exec_sh", "MOCK_REMOTE_HOME="+remoteHome)
	opts := BootstrapOptions{
		SSH:         sshOpts,
		Version:     version,
		UserDataDir: userDataDir,
		Proxy:       proxySvc,
		Release: ReleaseConfig{
			BaseURL:   rel.server.URL,
			PublicKey: rel.pubKey,
		},
		OnProgress: recordStage,
	}

	// 1. Fresh download + Ed25519 + SHA-256 verification + SSH upload + remote verify + prune.
	res, err := EnsureServer(t.Context(), opts)
	if err != nil {
		t.Fatalf("EnsureServer(fresh) error = %v", err)
	}
	if !res.Installed || res.FromCache {
		t.Errorf("fresh result flags: Installed=%v FromCache=%v, want true/false", res.Installed, res.FromCache)
	}
	if res.BinarySHA256 != rel.binarySHA {
		t.Errorf("BinarySHA256 = %q, want %q", res.BinarySHA256, rel.binarySHA)
	}
	if rel.archiveHits.Load() != 1 || rel.checksumsHits.Load() != 1 {
		t.Errorf("HTTP hits = archive:%d checksums:%d, want 1/1", rel.archiveHits.Load(), rel.checksumsHits.Load())
	}
	wantStages := []BootstrapStage{StageConnecting, StageProbing, StageDownloading, StageUploading}
	if !slices.Equal(stages, wantStages) {
		t.Errorf("fresh stages = %v, want %v", stages, wantStages)
	}

	// Verify installed remote file permissions (0700) and content.
	info, err := os.Stat(res.BinaryPath)
	if err != nil {
		t.Fatalf("stat installed remote binary: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("remote binary perm = %o, want 0700", perm)
	}
	gotBytes, err := os.ReadFile(res.BinaryPath)
	if err != nil || !bytes.Equal(gotBytes, binPayload) {
		t.Fatalf("remote binary content mismatch: err=%v len=%d", err, len(gotBytes))
	}

	// Verify pruning kept only latest 2 directories (0.2.0 + 0.1.2).
	entries, err := os.ReadDir(remoteBinBase)
	if err != nil {
		t.Fatal(err)
	}
	var remaining []string
	for _, e := range entries {
		remaining = append(remaining, e.Name())
	}
	slices.Sort(remaining)
	wantRemaining := []string{"0.1.2-" + target.String(), "0.2.0-" + target.String()}
	if !slices.Equal(remaining, wantRemaining) {
		t.Errorf("remaining version dirs = %v, want %v", remaining, wantRemaining)
	}

	// 2. Already-installed fast path: ZERO downloads, ZERO uploads!
	stages = nil
	res2, err := EnsureServer(t.Context(), opts)
	if err != nil {
		t.Fatalf("EnsureServer(fast path) error = %v", err)
	}
	if res2.Installed || !res2.FromCache {
		t.Errorf("fast path flags: Installed=%v FromCache=%v, want false/true", res2.Installed, res2.FromCache)
	}
	if rel.archiveHits.Load() != 1 || rel.checksumsHits.Load() != 1 {
		t.Errorf("fast path should not hit HTTP: archive:%d checksums:%d", rel.archiveHits.Load(), rel.checksumsHits.Load())
	}
	if !slices.Equal(stages, []BootstrapStage{StageConnecting, StageProbing}) {
		t.Errorf("fast path stages = %v, want [connecting probing]", stages)
	}

	// 3. Cache hit against a brand-new remote host: ZERO HTTP requests, uploads from local cache!
	remoteHome2 := t.TempDir()
	opts2 := opts
	opts2.SSH = mockSSHCommandOptions(t, "MOCK_SSH_MODE=exec_sh", "MOCK_REMOTE_HOME="+remoteHome2)
	stages = nil
	res3, err := EnsureServer(t.Context(), opts2)
	if err != nil {
		t.Fatalf("EnsureServer(cache hit) error = %v", err)
	}
	if !res3.Installed || !res3.FromCache {
		t.Errorf("cache hit flags: Installed=%v FromCache=%v, want true/true", res3.Installed, res3.FromCache)
	}
	if rel.archiveHits.Load() != 1 || rel.checksumsHits.Load() != 1 {
		t.Errorf("cache hit must not hit HTTP: archive:%d checksums:%d", rel.archiveHits.Load(), rel.checksumsHits.Load())
	}
	if !slices.Equal(stages, []BootstrapStage{StageConnecting, StageProbing, StageUploading}) {
		t.Errorf("cache hit stages = %v, want [connecting probing uploading]", stages)
	}
}

func TestBootstrapRejectsChecksumsAndSignatures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh mock remote host test requires Unix")
	}
	target := hostPlatform(t)
	version := "0.2.0"
	binPayload := []byte("#!/bin/sh\necho ok\n")

	// 1. Local archive SHA-256 mismatch rejected before upload.
	t.Run("local archive sha256 mismatch", func(t *testing.T) {
		rel := newMockReleaseServer(t, version, target, binPayload)
		rel.corruptArchive = true
		remoteHome := t.TempDir()
		_, err := EnsureServer(t.Context(), BootstrapOptions{
			SSH:         mockSSHCommandOptions(t, "MOCK_SSH_MODE=exec_sh", "MOCK_REMOTE_HOME="+remoteHome),
			Version:     version,
			UserDataDir: t.TempDir(),
			Release:     ReleaseConfig{BaseURL: rel.server.URL, PublicKey: rel.pubKey},
		})
		if !errors.Is(err, ErrChecksumMismatch) {
			t.Fatalf("corrupt archive err = %v, want ErrChecksumMismatch", err)
		}
	})

	// 2. Invalid Ed25519 signature rejected before downloading archive.
	t.Run("invalid ed25519 signature", func(t *testing.T) {
		rel := newMockReleaseServer(t, version, target, binPayload)
		rel.corruptSig = true
		remoteHome := t.TempDir()
		_, err := EnsureServer(t.Context(), BootstrapOptions{
			SSH:         mockSSHCommandOptions(t, "MOCK_SSH_MODE=exec_sh", "MOCK_REMOTE_HOME="+remoteHome),
			Version:     version,
			UserDataDir: t.TempDir(),
			Release:     ReleaseConfig{BaseURL: rel.server.URL, PublicKey: rel.pubKey},
		})
		if !errors.Is(err, ErrSignatureInvalid) {
			t.Fatalf("bad sig err = %v, want ErrSignatureInvalid", err)
		}
		if rel.archiveHits.Load() != 0 {
			t.Fatalf("archive must not be downloaded after signature failure, hits=%d", rel.archiveHits.Load())
		}
	})

	// 3. Remote upload corruption detected by remote sha256 check and cleaned up.
	t.Run("remote upload sha256 mismatch", func(t *testing.T) {
		rel := newMockReleaseServer(t, version, target, binPayload)
		remoteHome := t.TempDir()
		_, err := EnsureServer(t.Context(), BootstrapOptions{
			SSH: mockSSHCommandOptions(t,
				"MOCK_SSH_MODE=exec_sh",
				"MOCK_REMOTE_HOME="+remoteHome,
				"MOCK_SSH_CORRUPT_UPLOAD=1",
			),
			Version:     version,
			UserDataDir: t.TempDir(),
			Release:     ReleaseConfig{BaseURL: rel.server.URL, PublicKey: rel.pubKey},
		})
		if !errors.Is(err, ErrChecksumMismatch) {
			t.Fatalf("remote upload corrupt err = %v, want ErrChecksumMismatch", err)
		}
		// Final binary must not exist and temp file must be cleaned up.
		finalBin := filepath.Join(remoteHome, ".huncrow-server", "bin", version+"-"+target.String(), remoteBinaryName)
		if _, statErr := os.Stat(finalBin); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("corrupt remote binary must not be installed: %v", statErr)
		}
	})
}

func TestBootstrapRemoteDownloadMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh mock remote host test requires Unix")
	}
	target := hostPlatform(t)
	version := "0.2.0"
	binPayload := []byte("#!/bin/sh\necho remote-downloaded\n")

	rel := newMockReleaseServer(t, version, target, binPayload)
	remoteHome := t.TempDir()

	sshOpts := mockSSHCommandOptions(t, "MOCK_SSH_MODE=exec_sh", "MOCK_REMOTE_HOME="+remoteHome, "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	sshOpts.Env = mergeEnv(sshOpts.Env, nil, []string{"http_proxy", "https_proxy", "all_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"})

	res, err := EnsureServer(t.Context(), BootstrapOptions{
		SSH:         sshOpts,
		Version:     version,
		InstallMode: InstallModeRemoteDownload,
		Release:     ReleaseConfig{BaseURL: rel.server.URL, PublicKey: rel.pubKey},
	})
	if err != nil {
		t.Fatalf("EnsureServer(remoteDownload) error = %v", err)
	}
	if !res.Installed || res.BinarySHA256 != rel.binarySHA {
		t.Fatalf("remoteDownload result = %+v, want Installed=true SHA=%s", res, rel.binarySHA)
	}

	// Mismatched expected archive SHA-256 must fail on remote.
	remoteHomeBad := t.TempDir()
	sshOptsBad := mockSSHCommandOptions(t, "MOCK_SSH_MODE=exec_sh", "MOCK_REMOTE_HOME="+remoteHomeBad, "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	sshOptsBad.Env = mergeEnv(sshOptsBad.Env, nil, []string{"http_proxy", "https_proxy", "all_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"})
	_, err = EnsureServer(t.Context(), BootstrapOptions{
		SSH:                   sshOptsBad,
		Version:               version,
		InstallMode:           InstallModeRemoteDownload,
		Release:               ReleaseConfig{BaseURL: rel.server.URL},
		ExpectedArchiveSHA256: strings.Repeat("a", 64),
	})
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("remoteDownload mismatch err = %v, want ErrChecksumMismatch", err)
	}
}

func TestBootstrapDevProviderAndStartProxy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh mock remote host test requires Unix")
	}
	target := hostPlatform(t)
	version := "0.2.0-dev"

	// Build a tiny real Go program via GoBuildProvider to exercise cross-build provider end-to-end.
	srcRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcRepo, "go.mod"), []byte("module example.com/testremote\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmdDir := filepath.Join(srcRepo, "cmd", "huncrow-remote")
	if err := os.MkdirAll(cmdDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mainSrc := `package main
import (
	"fmt"
	"os"
	"strings"
)
func main() {
	fmt.Println("args:" + strings.Join(os.Args[1:], "|"))
}
`
	if err := os.WriteFile(filepath.Join(cmdDir, "main.go"), []byte(mainSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	remoteHome := t.TempDir()
	provider := &GoBuildProvider{
		RepoDir:  srcRepo,
		CacheDir: t.TempDir(),
	}
	sshOpts := mockSSHCommandOptions(t, "MOCK_SSH_MODE=exec_sh", "MOCK_REMOTE_HOME="+remoteHome)
	res, err := EnsureServer(t.Context(), BootstrapOptions{
		SSH:         sshOpts,
		Version:     version,
		DevProvider: provider,
	})
	if err != nil {
		t.Fatalf("EnsureServer(GoBuildProvider) error = %v", err)
	}
	if !res.Installed || res.Platform != target {
		t.Fatalf("expected Installed=true and Platform=%s, got Installed=%v Platform=%s", target, res.Installed, res.Platform)
	}

	// StartProxy executes the deployed binary with safe quoted proxy args and emits StartingDaemon -> Ready.
	var stages []BootstrapStage
	proc, err := StartProxy(t.Context(), ProxyOptions{
		SSH:        sshOpts,
		BinaryPath: res.BinaryPath,
		HomeDir:    res.HomeDir,
		OnProgress: func(p BootstrapProgress) { stages = append(stages, p.Stage) },
	})
	if err != nil {
		t.Fatalf("StartProxy() error = %v", err)
	}
	defer proc.Close()

	var out bytes.Buffer
	_, _ = out.ReadFrom(proc)
	if err := proc.Wait(); err != nil {
		t.Fatalf("proxy Wait() = %v (stderr=%q)", err, proc.StderrTail())
	}
	if !slices.Equal(stages, []BootstrapStage{StageStartingDaemon, StageReady}) {
		t.Errorf("StartProxy stages = %v, want [starting_daemon ready]", stages)
	}
	wantLine := fmt.Sprintf("args:proxy|--socket|%s/.huncrow-server/daemon.sock|--token-file|%s/.huncrow-server/daemon.token",
		remoteHome, remoteHome)
	if strings.TrimSpace(out.String()) != wantLine {
		t.Errorf("proxy output = %q, want %q", strings.TrimSpace(out.String()), wantLine)
	}
}

func TestBootstrapHostKeyChangedAskPassAndCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh mock remote host test requires Unix")
	}
	target := hostPlatform(t)
	version := "0.2.0"

	// 1. Host key changed surfaces ErrHostKeyChanged during probe.
	_, err := EnsureServer(t.Context(), BootstrapOptions{
		SSH:         mockSSHCommandOptions(t, "MOCK_SSH_MODE=host_key_changed"),
		Version:     version,
		UserDataDir: t.TempDir(),
		Release:     ReleaseConfig{BaseURL: "https://example.invalid"},
	})
	if !errors.Is(err, ErrHostKeyChanged) {
		t.Fatalf("host key changed err = %v, want ErrHostKeyChanged", err)
	}

	// 2. AskPass roundtrip during Probe (already-installed fast path).
	remoteHome := t.TempDir()
	binDir := filepath.Join(remoteHome, ".huncrow-server", "bin", version+"-"+target.String())
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	binData := []byte("#!/bin/sh\necho ok\n")
	if err := os.WriteFile(filepath.Join(binDir, remoteBinaryName), binData, 0o700); err != nil {
		t.Fatal(err)
	}
	expectedBinSHA := sha256Hex(binData)

	sshOpts := mockSSHCommandOptions(t,
		"MOCK_SSH_MODE=exec_sh",
		"MOCK_REMOTE_HOME="+remoteHome,
		"MOCK_SSH_ASKPASS_PROMPTS=alice@dev's password: ",
	)
	prompted := false
	sshOpts.Prompter = PrompterFunc(func(ctx context.Context, req PromptRequest) (PromptResponse, error) {
		prompted = true
		if req.Kind != PromptPassword {
			return PromptResponse{Approved: false}, nil
		}
		return PromptResponse{Approved: true, Value: []byte("pw123")}, nil
	})
	res, err := EnsureServer(t.Context(), BootstrapOptions{
		SSH:                  sshOpts,
		Version:              version,
		ExpectedBinarySHA256: expectedBinSHA,
	})
	if err != nil {
		t.Fatalf("EnsureServer with askpass err = %v", err)
	}
	if !prompted || res.Installed || res.BinarySHA256 != expectedBinSHA {
		t.Fatalf("prompted=%v res=%+v", prompted, res)
	}

	// 3. Cancellation mid-download aborts cleanly with context.Canceled.
	rel := newMockReleaseServer(t, version, target, binData)
	rel.delayArchive = 5 * time.Second
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	_, err = EnsureServer(ctx, BootstrapOptions{
		SSH:         mockSSHCommandOptions(t, "MOCK_SSH_MODE=exec_sh", "MOCK_REMOTE_HOME="+t.TempDir()),
		Version:     version,
		UserDataDir: t.TempDir(),
		Release:     ReleaseConfig{BaseURL: rel.server.URL, PublicKey: rel.pubKey},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled download err = %v, want context.Canceled", err)
	}
}

func TestReleaseConfigFromAppConfig(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf(`{"version":"0.2.0","updates":{"github":"Licoy/huncrow","publicKey":%q}}`,
		base64.StdEncoding.EncodeToString(pub))
	cfg, err := ReleaseConfigFromAppConfig([]byte(raw))
	if err != nil {
		t.Fatalf("ReleaseConfigFromAppConfig() = %v", err)
	}
	if cfg.Version != "0.2.0" || cfg.GitHub != "Licoy/huncrow" || !bytes.Equal(cfg.PublicKey, pub) {
		t.Fatalf("cfg = %+v", cfg)
	}
	baseURL, allowHTTP, err := cfg.resolveBaseURL(cfg.Version)
	if err != nil || allowHTTP || baseURL != "https://github.com/Licoy/huncrow/releases/download/v0.2.0" {
		t.Fatalf("resolveBaseURL = (%q, %v, %v)", baseURL, allowHTTP, err)
	}
}

func TestExtractRemoteBinaryFromTarGzEdgeCases(t *testing.T) {
	makeTar := func(entries []struct {
		name string
		typ  byte
		body []byte
	}) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		for _, e := range entries {
			hdr := &tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body)), Typeflag: e.typ}
			if err := tw.WriteHeader(hdr); err != nil {
				t.Fatal(err)
			}
			if len(e.body) > 0 {
				if _, err := tw.Write(e.body); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	// Standard tar packed with `tar -czf ... -C dist .` includes "./" dir entry and "./huncrow-remote".
	validArchive := makeTar([]struct {
		name string
		typ  byte
		body []byte
	}{
		{name: "./", typ: tar.TypeDir},
		{name: "./" + remoteBinaryName, typ: tar.TypeReg, body: []byte("binary-payload")},
	})
	var dst bytes.Buffer
	sum, size, err := extractRemoteBinaryFromTarGz(t.Context(), bytes.NewReader(validArchive), &dst)
	if err != nil {
		t.Fatalf("valid ./ archive failed: %v", err)
	}
	if size != int64(len("binary-payload")) || sum != sha256Hex([]byte("binary-payload")) || dst.String() != "binary-payload" {
		t.Fatalf("unexpected extraction result: sum=%s size=%d body=%q", sum, size, dst.String())
	}

	// Path traversal entry must be rejected.
	traversalArchive := makeTar([]struct {
		name string
		typ  byte
		body []byte
	}{
		{name: "../evil", typ: tar.TypeReg, body: []byte("x")},
		{name: remoteBinaryName, typ: tar.TypeReg, body: []byte("y")},
	})
	dst.Reset()
	if _, _, err := extractRemoteBinaryFromTarGz(t.Context(), bytes.NewReader(traversalArchive), &dst); err == nil {
		t.Fatal("expected error for path traversal tar entry")
	}
}
