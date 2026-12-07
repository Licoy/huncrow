package lspinstall

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestInstallerUnsupportedPlatform(t *testing.T) {
	root := t.TempDir()
	in := New(Options{Root: root, Platform: Platform{GOOS: "linux", GOARCH: "riscv64", Libc: "gnu"}})
	for _, name := range []string{"clangd", "unknown"} {
		if got := in.Available(name); got.Supported || got.Reason != ReasonUnsupportedPlatform {
			t.Errorf("availability for %s = %+v", name, got)
		}
		if _, err := in.Install(t.Context(), name, nil); !errors.Is(err, ErrUnsupported) {
			t.Errorf("install %s = %v, want ErrUnsupported", name, err)
		}
	}
}

func TestInstallArchiveStateAndRollback(t *testing.T) {
	first, second := installerGzip(t, "old version"), installerGzip(t, "new version")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			_, _ = w.Write(first)
		} else {
			_, _ = w.Write(second)
		}
	}))
	t.Cleanup(srv.Close)
	root := t.TempDir()
	platform := installerTestPlatform()
	executable := testExecutable("server")
	oldAsset := installerTestAsset(first, srv.URL+"/old", executable)
	newAsset := installerTestAsset(second, srv.URL+"/new", executable)
	makeInstaller := func(a asset, version string) *Installer {
		in := New(Options{Root: root, Client: srv.Client(), Platform: platform})
		in.packages = map[string]packageSpec{"server": installerArchive(platform, version, a)}
		return in
	}
	old, err := makeInstaller(oldAsset, "v1").Install(t.Context(), "server", nil)
	if err != nil {
		t.Fatal(err)
	}
	assertInstallContents(t, old.Command[0], "old version")

	in := makeInstaller(newAsset, "v2")
	if !in.UpdateAvailable("server") {
		t.Fatal("persisted old version should have an update")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = in.Install(ctx, "server", func(progress Progress) {
		if progress.Stage == StageExtract {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled update returned %v", err)
	}
	unchanged, ok := in.Installed("server")
	if !ok || unchanged.Version != old.Version || !slices.Equal(unchanged.Command, old.Command) {
		t.Fatalf("installed after cancellation = %+v, %v", unchanged, ok)
	}
	assertInstallContents(t, old.Command[0], "old version")
	assertAbsentInstallPath(t, filepath.Join(root, "server", "v2"))
	assertEmptyInstallTemp(t, root)

	publishCtx, cancelPublish := context.WithCancel(t.Context())
	defer cancelPublish()
	_, err = in.Install(cancelWhenVersionMoved{publishCtx, cancelPublish, filepath.Join(root, "server", "v2")}, "server", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled state publication returned %v", err)
	}
	unchanged, ok = in.Installed("server")
	if !ok || unchanged.Version != old.Version {
		t.Fatalf("installed after canceled publication = %+v, %v", unchanged, ok)
	}
	assertInstallContents(t, old.Command[0], "old version")
	assertAbsentInstallPath(t, filepath.Join(root, "server", "v2"))
	assertEmptyInstallTemp(t, root)

	newAsset.sha256 = oldAsset.sha256
	if _, err := makeInstaller(newAsset, "v2").Install(t.Context(), "server", nil); !errors.Is(err, ErrChecksum) {
		t.Fatalf("checksum failure = %v", err)
	}
	assertInstallContents(t, old.Command[0], "old version")
	assertAbsentInstallPath(t, filepath.Join(root, "server", "v2"))
	assertEmptyInstallTemp(t, root)

	current, err := in.Install(t.Context(), "server", nil)
	if err != nil {
		t.Fatal(err)
	}
	assertInstallContents(t, current.Command[0], "new version")
	assertAbsentInstallPath(t, filepath.Dir(old.Command[0]))
	if got := in.UpdateAvailable("server"); got {
		t.Fatal("current version should not have an update")
	}
	all := in.InstalledAll()
	if got, ok := all["server"]; !ok || got.Version != current.Version || !slices.Equal(got.Command, current.Command) {
		t.Fatalf("InstalledAll()[server] = %+v, %v, want %+v", got, ok, current)
	}
	if in.HasUpdate("server", current.Version) || !in.HasUpdate("server", old.Version) || in.HasUpdate("unknown", "v1") {
		t.Fatal("HasUpdate did not match installed version comparison")
	}
	if err := os.Remove(current.Command[0]); err != nil {
		t.Fatal(err)
	}
	if _, ok := in.Installed("server"); ok {
		t.Fatal("deleted executable was reported installed")
	}
	repaired, err := in.Install(t.Context(), "server", nil)
	if err != nil {
		t.Fatal(err)
	}
	assertInstallContents(t, repaired.Command[0], "new version")
	if err := in.Uninstall("server"); err != nil {
		t.Fatal(err)
	}
	if _, ok := in.Installed("server"); ok {
		t.Fatal("uninstalled version still recorded")
	}
	assertAbsentInstallPath(t, filepath.Dir(current.Command[0]))
	assertEmptyInstallTemp(t, root)
}

type cancelWhenVersionMoved struct {
	context.Context
	cancel context.CancelFunc
	target string
}

func (ctx cancelWhenVersionMoved) Err() error {
	if _, err := os.Stat(ctx.target); err == nil {
		ctx.cancel()
	}
	return ctx.Context.Err()
}

func TestCleanupCorruptState(t *testing.T) {
	root := t.TempDir()
	in := New(Options{Root: root})
	in.packages = map[string]packageSpec{"server": {version: "v1", kind: kindArchive}}
	name, version := "server", "v1"
	for _, path := range []string{filepath.Join(root, name, version), filepath.Join(root, ".tmp", "orphan")} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	state := filepath.Join(root, stateFile)
	if err := os.WriteFile(state, []byte("{ broken JSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := in.Installed(name); ok || in.UpdateAvailable(name) {
		t.Fatal("corrupt state was reported installed")
	}
	if err := in.Cleanup(); err != nil {
		t.Fatal(err)
	}
	assertAbsentInstallPath(t, filepath.Join(root, name, version))
	assertEmptyInstallTemp(t, root)
}

func TestInstallConcurrencyAndCleanup(t *testing.T) {
	body := installerGzip(t, "language server")
	started := make(chan string, 4)
	release := make(chan struct{})
	releaseDownloads := sync.OnceFunc(func() { close(release) })
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		started <- r.URL.Path
		<-release
		_, _ = w.Write(body)
	}))
	defer server.Close()
	defer releaseDownloads()
	root, platform := t.TempDir(), installerTestPlatform()
	in := New(Options{Root: root, Client: server.Client(), Platform: platform})
	in.packages = map[string]packageSpec{
		"first":  installerArchive(platform, "v1", installerTestAsset(body, server.URL+"/first", testExecutable("server"))),
		"second": installerArchive(platform, "v1", installerTestAsset(body, server.URL+"/second", testExecutable("server"))),
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 3)
	install := func(name string) {
		_, err := in.Install(ctx, name, nil)
		result <- err
	}
	await := func(path string) {
		t.Helper()
		select {
		case got := <-started:
			if got != path {
				t.Fatalf("download started for %s, expected %s", got, path)
			}
		case <-ctx.Done():
			t.Fatalf("download did not start for %s: %v", path, ctx.Err())
		}
	}
	go install("first")
	await("/first")
	go install("first")
	go install("second")
	await("/second")

	waiting, stopWaiting := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stopWaiting()
	if _, err := in.Install(waiting, "first", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled wait for same server = %v", err)
	}
	if err := in.Cleanup(); err != nil {
		t.Fatal(err)
	}
	releaseDownloads()
	for range 3 {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("download requests = %d, want two", got)
	}
	assertEmptyInstallTemp(t, root)
}

func TestInstallerProgressThrottling(t *testing.T) {
	var events []Progress
	report := limitProgress(func(p Progress) {
		events = append(events, p)
	})
	total := int64(100_000)
	report(Progress{Stage: StageDownload, Total: total})
	for done := int64(1); done <= total; done++ {
		report(Progress{Stage: StageDownload, Done: done, Total: total})
	}
	report(Progress{Stage: StageVerify})
	report(Progress{Stage: StageExtract})
	report(Progress{Stage: StageInstall})
	report(Progress{Stage: StageInstall})
	if len(events) < 5 || len(events) > 8 {
		t.Fatalf("unthrottled or missing progress events: %+v", events)
	}
	if got := events[len(events)-4:]; !slices.Equal(got, []Progress{
		{Stage: StageDownload, Done: total, Total: total}, {Stage: StageVerify}, {Stage: StageExtract}, {Stage: StageInstall},
	}) {
		t.Fatalf("final progress = %+v", got)
	}
	for i := 1; i < len(events)-3; i++ {
		if events[i].Stage != StageDownload || events[i].Done <= events[i-1].Done {
			t.Fatalf("download progress out of order: %+v", events)
		}
	}
}

func installerTestPlatform() Platform {
	return detectPlatform(runtime.GOOS, runtime.GOARCH, hasMuslLoader)
}

func installerArchive(platform Platform, version string, a asset) packageSpec {
	return packageSpec{version: version, kind: kindArchive, assets: map[string]asset{platform.key(): a}}
}

func installerTestAsset(body []byte, url, executable string) asset {
	return asset{url: url, sha256: fmt.Sprintf("%x", sha256.Sum256(body)), format: "gz", executable: executable, size: int64(len(body))}
}

func installerGzip(t *testing.T, content string) []byte {
	t.Helper()
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

func assertInstallContents(t *testing.T, path, want string) {
	t.Helper()
	if data, err := os.ReadFile(path); err != nil || string(data) != want {
		t.Fatalf("file %s contains %q, %v, want %q", path, data, err, want)
	}
}

func assertEmptyInstallTemp(t *testing.T, root string) {
	t.Helper()
	if entries, err := os.ReadDir(filepath.Join(root, ".tmp")); err != nil || len(entries) != 0 {
		t.Fatalf("temporary files remain: %v, %v", entries, err)
	}
}

func assertAbsentInstallPath(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s still exists: %v", path, err)
	}
}

func testExecutable(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}
